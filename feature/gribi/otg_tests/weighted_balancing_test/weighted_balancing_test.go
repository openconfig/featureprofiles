// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package weighted_balancing_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/open-traffic-generator/snappi/gosnappi"

	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/gribigo/chk"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"

	spb "github.com/openconfig/gribi/v1/proto/service"
)

var (
	// The next hop group uses egress ports ate:port{2-4}, since ate:port1
	// is the traffic source.
	cases = []struct {
		TestName    string
		Description string
		NextHops    []nextHop
	}{
		{
			TestName:    "OneNextHop",
			Description: "With NHG 10 containing 1 next hop, 100% of traffic is forwarded to the installed next-hop.",
			NextHops:    []nextHop{{"ate:port2", 0, 1.0}},
		},
		{
			TestName:    "TwoNextHops",
			Description: "With NHG 10 containing 2 next hops with no associated weights assigned, 50% of traffic is forwarded to each next-hop.",
			NextHops:    []nextHop{{"ate:port2", 0, 0.5}, {"ate:port3", 0, 0.5}},
		},
		{
			TestName:    "ThreeNextHops",
			Description: "With NHG 10 containing 3 next hops with no associated weights assigned, 33.33% of traffic is forwarded to each next-hop.",
			NextHops:    []nextHop{{"ate:port2", 0, 1.0 / 3.0}, {"ate:port3", 0, 1.0 / 3.0}, {"ate:port4", 0, 1.0 / 3.0}},
		},
		{
			TestName:    "SevenNextHops",
			Description: "With NHG 10 containing 7 next hops across ports 2-4 with no associated weights assigned, 14.29% of traffic is forwarded to each next-hop.",
			NextHops: []nextHop{
				{"ate:port2", 0, 1.0 / 7.0}, {"ate:port2_nh2", 0, 1.0 / 7.0}, {"ate:port2_nh3", 0, 1.0 / 7.0},
				{"ate:port3", 0, 1.0 / 7.0}, {"ate:port3_nh2", 0, 1.0 / 7.0},
				{"ate:port4", 0, 1.0 / 7.0}, {"ate:port4_nh2", 0, 1.0 / 7.0},
			},
		},

		// With NHG 10 containing 2 next-hops, specify and validate the
		// following ratios:
		{
			TestName:    "Weight_1_1",
			Description: "Weight 1:1 - 50% per-NH.",
			NextHops:    []nextHop{{"ate:port2", 1, 0.5}, {"ate:port3", 1, 0.5}},
		},
		{
			TestName:    "Weight_2_1",
			Description: "Weight 2:1 - 66% traffic to NH1, 33% to NH2.",
			NextHops:    []nextHop{{"ate:port2", 2, 0.6667}, {"ate:port3", 1, 0.3333}},
		},
		{
			TestName:    "Weight_9_1",
			Description: "Weight 9:1 - 90% traffic to NH1, 10% to NH2.",
			NextHops:    []nextHop{{"ate:port2", 9, 0.9}, {"ate:port3", 1, 0.1}},
		},
		{
			TestName:    "Weight_31_1",
			Description: "Weight 31:1 - ~96.9% traffic to NH1, ~3.1% to NH2.",
			NextHops:    []nextHop{{"ate:port2", 31, 0.96875}, {"ate:port3", 1, 0.03125}},
		},
		{
			TestName:    "Weight_63_1",
			Description: "Weight 63:1 - ~98.4% traffic to NH1, ~1.6% to NH2.",
			NextHops:    []nextHop{{"ate:port2", 63, 0.984375}, {"ate:port3", 1, 0.015625}},
		},
	}

	scales = []struct {
		TestName string
		Scale    uint64
	}{
		{
			TestName: "Weights < 64K",
			Scale:    1,
		},
		{
			TestName: "Weights > 64K",
			Scale:    65536,
		},
	}
)

var approxOpt = cmpopts.EquateApprox(0 /* frac */, 0.01 /* absolute */)

// testNextHop performs traffic test according to the next hop configuration.
func testNextHop(
	ctx context.Context,
	t *testing.T,
	nexthops []nextHop,
	scale uint64, // multiplies the weights in nexthops by this.
	gribic spb.GRIBIClient,
	ate *ondatra.ATEDevice,
	dut *ondatra.DUTDevice,
	top gosnappi.Config,
) {
	// Configure the gRIBI client.
	c := fluent.NewClient()
	c.Connection().
		WithStub(gribic).
		WithRedundancyMode(fluent.ElectedPrimaryClient).
		WithInitialElectionID(1 /* low */, 0 /* hi */). // ID must be > 0.
		WithPersistence()
	c.Start(ctx, t)
	defer c.Stop(t)

	defer func() {
		// Flush all entries after test.
		if err := gribi.FlushAll(c); err != nil {
			t.Errorf("Cannot flush: %v", err)
		}
	}()

	c.StartSending(ctx, t)
	if err := awaitTimeout(ctx, c, t, time.Minute); err != nil {
		t.Fatalf("Await got error during session negotiation: %v", err)
	}
	gribi.BecomeLeader(t, c)

	// Flush all entries before test.
	if err := gribi.FlushAll(c); err != nil {
		t.Errorf("Cannot flush: %v", err)
	}

	ents, wants := buildNextHops(t, dut, nexthops, scale)

	c.Modify().AddEntry(t, ents...)
	if err := awaitTimeout(ctx, c, t, time.Minute); err != nil {
		t.Fatalf("Await got error for entries: %v", err)
	}

	res := c.Results(t)

	for _, op := range res {
		if op.ProgrammingResult == spb.AFTResult_FAILED && scale >= 65536 {
			t.Skip("Okay for device to refuse AFT when weight >= 64K")
		}
	}

	for _, want := range wants {
		t.Logf("Checking for result: %+v", want)
		chk.HasResult(t, res, want)
	}

	// Generate and analyze traffic. Enable OTG destination-MAC egress tracking
	// whenever multiple next hops share a physical egress port.
	trackDstMAC := hasSharedPhysicalPorts(nexthops)
	atePorts, inPkts, outPkts, pktsByMAC, taggedTotal := generateTraffic(t, ate, top, trackDstMAC)
	t.Logf("atePorts = %v", atePorts)
	t.Logf("inPkts = %v", inPkts)
	t.Logf("outPkts = %v", outPkts)

	got, inSum := normalize(inPkts)
	want := portWants(nexthops, atePorts)
	t.Logf("inPkts normalized got: %v", got)
	t.Logf("weights want: %v", want)

	// Report diagnosis.
	t.Run("Ratio", func(t *testing.T) {
		if diff := cmp.Diff(want, got, approxOpt); diff != "" {
			t.Errorf("Packet distribution ratios -want,+got:\n%s", diff)
		}
	})
	if trackDstMAC {
		t.Run("NextHopRatio", func(t *testing.T) {
			macByDev := deviceMACLastByte(t, top)
			if taggedTotal == 0 {
				t.Fatalf("Egress tracking received 0 tagged packets for flow %q", flowName)
			}
			portIdxByKey := make(map[string]int, len(atePorts))
			for i, ap := range atePorts {
				portIdxByKey["ate:"+ap.ID()] = i
			}
			expectedMACs := make(map[uint64]string, len(nexthops))
			nhPkts := make([]uint64, len(nexthops))
			portTaggedSum := make(map[string]uint64, len(atePorts))
			for i, nh := range nexthops {
				macByte, ok := macByDev[nh.Port]
				if !ok {
					t.Fatalf("No configured OTG MAC found for next hop %q", nh.Port)
				}
				expectedMACs[macByte] = nh.Port
				nhPkts[i] = pktsByMAC[macByte]
				portTaggedSum[physicalATEPort(nh.Port)] += nhPkts[i]
			}
			for macByte, pkts := range pktsByMAC {
				if _, ok := expectedMACs[macByte]; !ok && pkts > 0 {
					t.Errorf("Received %d unexpected packets with dst MAC last byte 0x%02x (not in configured next hops)", pkts, macByte)
				}
			}
			// Combine hardware per-port traffic share with same-port tagged
			// destination-MAC proportions (P(port) * P(NH | port)) so cross-slot
			// ATE flow-tracker sampling skew does not distort per-next-hop ratios.
			gotNH := make([]float64, len(nexthops))
			wantNH := make([]float64, len(nexthops))
			for i, nh := range nexthops {
				wantNH[i] = nh.Want
				physPort := physicalATEPort(nh.Port)
				portIdx, ok := portIdxByKey[physPort]
				if !ok {
					t.Fatalf("No physical ATE port found for next hop %q", nh.Port)
				}
				pSum := portTaggedSum[physPort]
				if pSum == 0 {
					if nh.Want > 0 {
						t.Errorf("Received 0 tagged packets on physical port %s for next hop %q", physPort, nh.Port)
					}
					continue
				}
				gotNH[i] = got[portIdx] * (float64(nhPkts[i]) / float64(pSum))
			}
			t.Logf("Per-next-hop tagged packets (total=%d): %v", taggedTotal, nhPkts)
			t.Logf("Per-next-hop normalized got: %v", gotNH)
			t.Logf("Per-next-hop weights want: %v", wantNH)
			if diff := cmp.Diff(wantNH, gotNH, approxOpt); diff != "" {
				t.Errorf("Per-next-hop packet distribution ratios -want,+got:\n%s", diff)
			}
		})
	}
	t.Run("Loss", func(t *testing.T) {
		if outPkts[0] > inSum {
			t.Errorf("Traffic flow sent %d packets, received only %d",
				outPkts[0], inSum)
		}
	})
}

// hasSharedPhysicalPorts reports whether any two next hops share the same
// physical ATE egress port, requiring OTG egress destination-MAC tracking to
// verify per-next-hop traffic ratios.
func hasSharedPhysicalPorts(nexthops []nextHop) bool {
	seen := make(map[string]struct{}, len(nexthops))
	for _, nh := range nexthops {
		port := physicalATEPort(nh.Port)
		if _, exists := seen[port]; exists {
			return true
		}
		seen[port] = struct{}{}
	}
	return false
}

// requiredPorts returns the minimum number of physical ports needed (1 ingress + unique egress ports).
func requiredPorts(nexthops []nextHop) int {
	uniquePorts := make(map[string]struct{})
	for _, nh := range nexthops {
		uniquePorts[physicalATEPort(nh.Port)] = struct{}{}
	}
	return len(uniquePorts) + 1
}

func TestWeightedBalancing(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dutPorts := dut.Ports()

	// Dial gRIBI
	ctx := context.Background()
	gribic := dut.RawAPIs().GRIBI(t)

	// Configure the ATE
	ate := ondatra.ATE(t, "ate")
	top := configureATE(t, ate)

	// Configure the DUT
	configureDUT(t, dut)

	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")

	// Run through the test cases.
	for _, s := range scales {
		t.Run(s.TestName, func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.TestName, func(t *testing.T) {
					t.Logf("Description: %s", c.Description)
					t.Logf("NextHops: %+v", c.NextHops)
					if got, want := len(dutPorts), requiredPorts(c.NextHops); got < want {
						t.Skipf("Testbed provides only %d ports, but test case needs %d.", got, want)
					}
					testNextHop(ctx, t, c.NextHops, s.Scale, gribic, ate, dut, top)
					debugGRIBI(t, dut)
				})
			}
		})
	}
}
