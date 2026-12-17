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

package telemetry_interface_packet_counters_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/interfaces"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func clearInterfaceCounters(t *testing.T, dut *ondatra.DUTDevice, intfName string) {
	t.Helper()
	var cmd string
	switch dut.Vendor() {
	case ondatra.ARISTA:
		cmd = fmt.Sprintf("clear counters %s", intfName)
	case ondatra.CISCO:
		cmd = fmt.Sprintf("clear counters interface %s", intfName)
	case ondatra.JUNIPER:
		cmd = fmt.Sprintf("clear interfaces statistics %s", intfName)
	case ondatra.NOKIA:
		cmd = fmt.Sprintf("tools interface %s statistics clear", intfName)
		helpers.ExecuteShowCLI(t, dut, cmd)
		t.Logf("Cleared interface counters with gNMI CLI origin %q", cmd)
		return
	default:
		t.Logf("No CLI counter clear command defined for vendor %v", dut.Vendor())
		return
	}
	res, err := dut.RawAPIs().CLI(t).RunCommand(context.Background(), cmd)
	if err != nil {
		t.Logf("Failed to run CLI command %q on %s: %v", cmd, dut.Name(), err)
		return
	}
	t.Logf("Cleared interface counters with %q: %s", cmd, res.Output())
}

func TestEthernetCounters(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dp := dut.Port(t, "port2")
	counters := gnmi.OC().Interface(dp.Name()).Ethernet().Counters()
	ethCounterPath := "/interfaces/interface/ethernet/state/counters/"

	cases := []struct {
		desc    string
		path    string
		counter *ygnmi.Value[uint64]
	}{{
		desc:    "InMacPauseFrames",
		path:    ethCounterPath + "out-mac-pause-frames",
		counter: gnmi.Lookup(t, dut, counters.InMacPauseFrames().State()),
	}, {
		desc:    "OutMacPauseFrames",
		path:    ethCounterPath + "in-mac-pause-frames",
		counter: gnmi.Lookup(t, dut, counters.OutMacPauseFrames().State()),
	}, {
		desc: "InMaxsizeExceeded",
		path: ethCounterPath + "in-maxsize-exceeded",
		// TODO: Uncomment counter in-maxsize-exceeded after the issue fixed.
		// counter: counters.InMaxsizeExceeded().Lookup(t),
	}, {
		desc:    "InFragmentFrames",
		path:    ethCounterPath + "in-fragment-frames",
		counter: gnmi.Lookup(t, dut, counters.InFragmentFrames().State()),
	}, {
		desc:    "InCrcErrors",
		path:    ethCounterPath + "in-crc-errors",
		counter: gnmi.Lookup(t, dut, counters.InCrcErrors().State()),
	}, {
		desc:    "InJabberFrames",
		path:    ethCounterPath + "in-jabber-frames",
		counter: gnmi.Lookup(t, dut, counters.InJabberFrames().State()),
	}, {
		desc:    "InOversizeFrames",
		path:    ethCounterPath + "in-oversize-frames",
		counter: gnmi.Lookup(t, dut, counters.InOversizeFrames().State()),
	}}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			// TODO: Enable the test for in-maxsize-exceeded after the issue fixed.
			if tc.desc == "InMaxsizeExceeded" {
				t.Skipf("Counter in-maxsize-exceeded is not supported yet.")
			}
			val, present := tc.counter.Val()
			if !present {
				t.Errorf("Get IsPresent status for path %q: got false, want true", tc.path)
			}
			t.Logf("Got path/value: %s:%d", tc.path, val)
		})
	}
}

func TestInterfaceCounters(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dp := dut.Port(t, "port1")

	// Configure DUT interfaces.
	ConfigureDUTIntf(t, dut)

	// TODO: Uncomment the code which is commented out after the issue fixed.
	intfCounters := gnmi.OC().Interface(dp.Name()).Counters()
	subint := gnmi.OC().Interface(dp.Name()).Subinterface(0)
	subinterfaceCounters := subint.Counters()
	ipv4Counters := subint.Ipv4().Counters()
	ipv6Counters := subint.Ipv6().Counters()
	intfCounterPath := "/interfaces/interface/state/counters/"
	subinterfaceCounterPath := "/interfaces/interface/subinterfaces/subinterface/state/counters/"
	ipv4CounterPath := "/interfaces/interface/subinterfaces/subinterface/ipv4/state/counters/"
	ipv6CounterPath := "/interfaces/interface/subinterfaces/subinterface/ipv6/state/counters/"

	skipSubinterfacePacketCountersMissing := deviations.SubinterfacePacketCountersMissing(dut)
	skipSubinterfaceStateCounters := skipSubinterfacePacketCountersMissing || deviations.DefaultSubinterfacePacketCountersMissing(dut)
	skipSubinterfaceInOctets := deviations.Subinterface0StateUnsupported(dut)
	skipIpv6DiscardedPkts := skipSubinterfacePacketCountersMissing || deviations.Ipv6DiscardedPktsUnsupported(dut)

	cases := []struct {
		desc    string
		path    string
		counter ygnmi.SingletonQuery[uint64]
		skip    bool
	}{{
		desc:    "CarrierTransitions",
		path:    intfCounterPath + "carrier-transitions",
		counter: intfCounters.CarrierTransitions().State(),
	}, {
		desc:    "InBroadcastPkts",
		path:    intfCounterPath + "in-broadcast-pkts",
		counter: intfCounters.InBroadcastPkts().State(),
	}, {
		desc:    "InDiscards",
		path:    intfCounterPath + "in-discards",
		counter: intfCounters.InDiscards().State(),
	}, {
		desc:    "InErrors",
		path:    intfCounterPath + "in-errors",
		counter: intfCounters.InErrors().State(),
	}, {
		desc:    "InFcsErrors",
		path:    intfCounterPath + "in-fcs-errors",
		counter: intfCounters.InFcsErrors().State(),
	}, {
		desc:    "InMulticastPkts",
		path:    intfCounterPath + "in-multicast-pkts",
		counter: intfCounters.InMulticastPkts().State(),
	}, {
		desc:    "InOctets",
		path:    intfCounterPath + "in-octets",
		counter: intfCounters.InOctets().State(),
	}, {
		desc:    "InPkts",
		path:    intfCounterPath + "in-pkts",
		counter: intfCounters.InPkts().State(),
	}, {
		desc:    "InUnicastPkts",
		path:    intfCounterPath + "in-unicast-pkts",
		counter: intfCounters.InUnicastPkts().State(),
	}, {
		desc:    "OutBroadcastPkts",
		path:    intfCounterPath + "out-broadcast-pkts",
		counter: intfCounters.OutBroadcastPkts().State(),
	}, {
		desc:    "OutDiscards",
		path:    intfCounterPath + "out-discards",
		counter: intfCounters.OutDiscards().State(),
	}, {
		desc:    "OutErrors",
		path:    intfCounterPath + "out-errors",
		counter: intfCounters.OutErrors().State(),
	}, {
		desc:    "OutMulticastPkts",
		path:    intfCounterPath + "out-multicast-pkts",
		counter: intfCounters.OutMulticastPkts().State(),
	}, {
		desc:    "OutOctets",
		path:    intfCounterPath + "out-octets",
		counter: intfCounters.OutOctets().State(),
	}, {
		desc:    "OutPkts",
		path:    intfCounterPath + "out-pkts",
		counter: intfCounters.OutPkts().State(),
	}, {
		desc:    "OutUnicastPkts",
		path:    intfCounterPath + "out-unicast-pkts",
		counter: intfCounters.OutUnicastPkts().State(),
	}, {
		desc:    "SubinterfaceInOctets",
		path:    subinterfaceCounterPath + "in-octets",
		counter: subinterfaceCounters.InOctets().State(),
		skip:    skipSubinterfaceInOctets,
	}, {
		desc:    "SubinterfaceOutBroadcastPkts",
		path:    subinterfaceCounterPath + "out-broadcast-pkts",
		counter: subinterfaceCounters.OutBroadcastPkts().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceCarrierTransitions",
		path:    subinterfaceCounterPath + "carrier-transitions",
		counter: subinterfaceCounters.CarrierTransitions().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceOutErrors",
		path:    subinterfaceCounterPath + "out-errors",
		counter: subinterfaceCounters.OutErrors().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceLastClear",
		path:    subinterfaceCounterPath + "last-clear",
		counter: subinterfaceCounters.LastClear().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceInErrors",
		path:    subinterfaceCounterPath + "in-errors",
		counter: subinterfaceCounters.InErrors().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceInUnknownProtos",
		path:    subinterfaceCounterPath + "in-unknown-protos",
		counter: subinterfaceCounters.InUnknownProtos().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceInBroadcastPkts",
		path:    subinterfaceCounterPath + "in-broadcast-pkts",
		counter: subinterfaceCounters.InBroadcastPkts().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceInUnicastPkts",
		path:    subinterfaceCounterPath + "in-unicast-pkts",
		counter: subinterfaceCounters.InUnicastPkts().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "SubinterfaceOutMulticastPkts",
		path:    subinterfaceCounterPath + "out-multicast-pkts",
		counter: subinterfaceCounters.OutMulticastPkts().State(),
		skip:    skipSubinterfaceStateCounters,
	}, {
		desc:    "IPv4InPkts",
		path:    ipv4CounterPath + "in-pkts",
		counter: ipv4Counters.InPkts().State(),
		skip:    skipSubinterfacePacketCountersMissing,
	}, {
		desc:    "IPv4OutPkts",
		path:    ipv4CounterPath + "out-pkts",
		counter: ipv4Counters.OutPkts().State(),
		skip:    skipSubinterfacePacketCountersMissing,
	}, {
		desc:    "IPv6InPkts",
		path:    ipv6CounterPath + "in-pkts",
		counter: ipv6Counters.InPkts().State(),
		skip:    skipSubinterfacePacketCountersMissing,
	}, {
		desc:    "IPv6OutPkts",
		path:    ipv6CounterPath + "out-pkts",
		counter: ipv6Counters.OutPkts().State(),
		skip:    skipSubinterfacePacketCountersMissing,
	}, {
		desc:    "IPv6InDiscardedPkts",
		path:    ipv6CounterPath + "in-discarded-pkts",
		counter: ipv6Counters.InDiscardedPkts().State(),
		skip:    skipIpv6DiscardedPkts,
	}, {
		desc:    "IPv6OutDiscardedPkts",
		path:    ipv6CounterPath + "out-discarded-pkts",
		counter: ipv6Counters.OutDiscardedPkts().State(),
		skip:    skipIpv6DiscardedPkts,
	}, {
		desc:    "LastClear",
		path:    intfCounterPath + "last-clear",
		counter: intfCounters.LastClear().State(),
		skip:    deviations.InterfaceLastClearUnsupported(dut),
	},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			if tc.skip {
				t.Skipf("Counter %v is not supported.", tc.desc)
			}
			if tc.desc == "LastClear" {
				clearInterfaceCounters(t, dut, dp.Name())
				val, ok := gnmi.Watch(t, dut, tc.counter, 35*time.Second, func(v *ygnmi.Value[uint64]) bool {
					return v.IsPresent()
				}).Await(t)
				if !ok {
					t.Errorf("Get IsPresent status for path %q: got false, want true", tc.path)
					return
				}
				v, _ := val.Val()
				t.Logf("Got path/value: %s:%d", tc.path, v)
				return
			}
			val, present := gnmi.Lookup(t, dut, tc.counter).Val()
			if !present {
				t.Errorf("Get IsPresent status for path %q: got false, want true", tc.path)
			}
			t.Logf("Got path/value: %s:%d", tc.path, val)
		})
	}
}

// verifyCounters checks that in-pkts and out-pkts each strictly increment on
// every ~30s SAMPLE interval. Cross-port |inDelta-outDelta| is not compared
// per interval because the two Collect streams are independent subscriptions
// whose DUT stats-batching windows are not synchronized.
func verifyCounters(t *testing.T, dut *ondatra.DUTDevice, inPkts, outPkts []*ygnmi.Value[uint64]) bool {
	t.Helper()
	counterOK := true

	if len(inPkts) < 2 || len(outPkts) < 2 {
		t.Errorf("Need at least 2 SAMPLE values, got in=%d out=%d", len(inPkts), len(outPkts))
		return false
	}

	t.Logf("in-pkts: %d samples, out-pkts: %d samples", len(inPkts), len(outPkts))
	for i := 1; i < len(inPkts); i++ {
		inOld, okOld := inPkts[i-1].Val()
		inNew, okNew := inPkts[i].Val()
		if !okOld || !okNew {
			t.Errorf("in-pkts sample %d (present: %t) or %d (present: %t) is missing", i-1, okOld, i, okNew)
			counterOK = false
			continue
		}
		inDelta := inNew - inOld
		t.Logf("in-pkts sample %d: %d (delta %d)", i, inNew, inDelta)
		if inNew <= inOld {
			t.Errorf("in-pkts did not increment between sample %d and %d: %d -> %d", i-1, i, inOld, inNew)
			counterOK = false
		}
	}
	for i := 1; i < len(outPkts); i++ {
		outOld, okOld := outPkts[i-1].Val()
		outNew, okNew := outPkts[i].Val()
		if !okOld || !okNew {
			t.Errorf("out-pkts sample %d (present: %t) or %d (present: %t) is missing", i-1, okOld, i, okNew)
			counterOK = false
			continue
		}
		outDelta := outNew - outOld
		t.Logf("out-pkts sample %d: %d (delta %d)", i, outNew, outDelta)
		if outNew <= outOld {
			t.Errorf("out-pkts did not increment between sample %d and %d: %d -> %d", i-1, i, outOld, outNew)
			counterOK = false
		}
	}
	return counterOK
}

func validateInAndOutPktsPerSecond(t *testing.T, dut *ondatra.DUTDevice, i1, i2 *interfaces.InterfacePath) bool {
	if deviations.InterfaceCountersFromContainer(dut) {
		time.Sleep(10 * time.Second)
		return true
	}
	// Subscribe to input/output interface counters
	pktCounterOK := true
	inInterfaceCountersSamples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i1.Counters().InPkts().State(), 300*time.Second)
	outInterfaceCountersSamples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i2.Counters().OutPkts().State(), 300*time.Second)
	inInterfaceCountersPkts := inInterfaceCountersSamples.Await(t)
	outInterfaceCountersPkts := outInterfaceCountersSamples.Await(t)
	if got := verifyCounters(t, dut, inInterfaceCountersPkts, outInterfaceCountersPkts); got == false {
		pktCounterOK = false
		t.Fatalf("Interface Packet Counters are not updated every 30 second")
	}

	if deviations.SubinterfacePacketCountersMissing(dut) {
		t.Log("Skipping IPv4/IPv6 subinterface SAMPLE: SubinterfacePacketCountersMissing")
		return pktCounterOK
	}

	if !deviations.DefaultSubinterfaceIPCountersUnsupported(dut) {
		// Subscribe to sub-interface ipv4 counters
		inSubInterfaceSamples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i1.Subinterface(0).Ipv4().Counters().InPkts().State(), 300*time.Second)
		outSubInterfaceSamples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i2.Subinterface(0).Ipv4().Counters().OutPkts().State(), 300*time.Second)
		inSubInterfacePkts := inSubInterfaceSamples.Await(t)
		outSubInterfacePkts := outSubInterfaceSamples.Await(t)
		if got := verifyCounters(t, dut, inSubInterfacePkts, outSubInterfacePkts); got == false {
			pktCounterOK = false
			t.Fatalf("Sub-interface IPv4 Packet Counters are not updated every 30 second")
		}

		// Subscribe to sub-interface ipv6 counters
		inSubInterfaceIpv6Samples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i1.Subinterface(0).Ipv6().Counters().InPkts().State(), 300*time.Second)
		outSubInterfaceIpv6Samples := gnmi.Collect(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(30*time.Second)), i2.Subinterface(0).Ipv6().Counters().OutPkts().State(), 300*time.Second)
		inSubInterfaceIpv6Pkts := inSubInterfaceIpv6Samples.Await(t)
		outSubInterfaceIpv6Pkts := outSubInterfaceIpv6Samples.Await(t)
		if got := verifyCounters(t, dut, inSubInterfaceIpv6Pkts, outSubInterfaceIpv6Pkts); got == false {
			pktCounterOK = false
			t.Fatalf("Sub-interface IPv6 Packet Counters are not updated every 30 second")
		}
	}

	return pktCounterOK
}

func fetchInAndOutPkts(t *testing.T, dut *ondatra.DUTDevice, i1, i2 *interfaces.InterfacePath) (map[string]uint64, map[string]uint64) {
	// TODO: Replace InUnicastPkts with InPkts and OutUnicastPkts with OutPkts.
	if deviations.InterfaceCountersFromContainer(dut) {
		inPkts := map[string]uint64{
			"parent": *gnmi.Get(t, dut, i1.Counters().State()).InUnicastPkts,
		}
		outPkts := map[string]uint64{
			"parent": *gnmi.Get(t, dut, i2.Counters().State()).OutUnicastPkts,
		}
		return inPkts, outPkts
	}

	inPkts := map[string]uint64{
		"parent": gnmi.Get(t, dut, i1.Counters().InUnicastPkts().State()),
	}
	outPkts := map[string]uint64{
		"parent": gnmi.Get(t, dut, i2.Counters().OutUnicastPkts().State()),
	}
	return inPkts, outPkts
}

func waitForCountersUpdate(t *testing.T, dut *ondatra.DUTDevice, i1, i2 *interfaces.InterfacePath,
	inTarget, outTarget uint64) (map[string]uint64, map[string]uint64) {
	const timeout = 60 * time.Second
	if deviations.InterfaceCountersFromContainer(dut) {
		inWatcher := gnmi.Watch(t, dut, i1.Counters().State(), timeout, func(v *ygnmi.Value[*oc.Interface_Counters]) bool {
			c, present := v.Val()
			return present && c != nil && c.InUnicastPkts != nil && *c.InUnicastPkts >= inTarget
		})
		outWatcher := gnmi.Watch(t, dut, i2.Counters().State(), timeout, func(v *ygnmi.Value[*oc.Interface_Counters]) bool {
			c, present := v.Val()
			return present && c != nil && c.OutUnicastPkts != nil && *c.OutUnicastPkts >= outTarget
		})
		inVal, inOK := inWatcher.Await(t)
		outVal, outOK := outWatcher.Await(t)
		var inGot, outGot uint64
		if inVal != nil && inVal.IsPresent() {
			if c, ok := inVal.Val(); ok && c != nil && c.InUnicastPkts != nil {
				inGot = *c.InUnicastPkts
			}
		}
		if !inOK {
			t.Logf("Warning: InUnicastPkts counter did not reach %d within %v (last got %d)", inTarget, timeout, inGot)
		}
		if outVal != nil && outVal.IsPresent() {
			if c, ok := outVal.Val(); ok && c != nil && c.OutUnicastPkts != nil {
				outGot = *c.OutUnicastPkts
			}
		}
		if !outOK {
			t.Logf("Warning: OutUnicastPkts counter did not reach %d within %v (last got %d)", outTarget, timeout, outGot)
		}
		return map[string]uint64{"parent": inGot}, map[string]uint64{"parent": outGot}
	}

	inWatcher := gnmi.Watch(t, dut, i1.Counters().InUnicastPkts().State(), timeout, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got >= inTarget
	})
	outWatcher := gnmi.Watch(t, dut, i2.Counters().OutUnicastPkts().State(), timeout, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got >= outTarget
	})

	inPktsV, inOK := inWatcher.Await(t)
	outPktsV, outOK := outWatcher.Await(t)
	var inPkts, outPkts uint64
	if inPktsV != nil && inPktsV.IsPresent() {
		inPkts, _ = inPktsV.Val()
	}
	if !inOK {
		t.Logf("Warning: InUnicastPkts counter did not reach %d within %v (last got %d)", inTarget, timeout, inPkts)
	}
	if outPktsV != nil && outPktsV.IsPresent() {
		outPkts, _ = outPktsV.Val()
	}
	if !outOK {
		t.Logf("Warning: OutUnicastPkts counter did not reach %d within %v (last got %d)", outTarget, timeout, outPkts)
	}
	return map[string]uint64{"parent": inPkts}, map[string]uint64{"parent": outPkts}
}

func TestIntfCounterUpdate(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dp1 := dut.Port(t, "port1")
	dp2 := dut.Port(t, "port2")

	// TODO: Uncomment the code which is commented out after the issue fixed.
	// Configure DUT interfaces.
	ConfigureDUTIntf(t, dut)
	configureAristaHardwareCounterFeatures(t, dut)

	// Configure ATE interfaces.
	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()
	ap1 := ate.Port(t, "port1")
	ap2 := ate.Port(t, "port2")
	config := gosnappi.NewConfig()
	config.Ports().Add().SetName(ap1.ID())
	intf1 := config.Devices().Add().SetName(ap1.Name())
	eth1 := intf1.Ethernets().Add().SetName(ap1.Name() + ".Eth").SetMac("02:00:01:01:01:01")
	eth1.Connection().SetPortName(ap1.ID())
	ip4_1 := eth1.Ipv4Addresses().Add().SetName(intf1.Name() + ".IPv4").
		SetAddress("198.51.100.1").SetGateway("198.51.100.0").
		SetPrefix(31)
	ip6_1 := eth1.Ipv6Addresses().Add().SetName(intf1.Name() + ".IPv6").
		SetAddress("2001:DB8::2").SetGateway("2001:DB8::1").
		SetPrefix(126)
	config.Ports().Add().SetName(ap2.ID())
	intf2 := config.Devices().Add().SetName(ap2.Name())
	eth2 := intf2.Ethernets().Add().SetName(ap2.Name() + ".Eth").SetMac("02:00:01:02:01:01")
	eth2.Connection().SetPortName(ap2.ID())
	ip4_2 := eth2.Ipv4Addresses().Add().SetName(intf2.Name() + ".IPv4").
		SetAddress("198.51.100.3").SetGateway("198.51.100.2").
		SetPrefix(31)
	ip6_2 := eth2.Ipv6Addresses().Add().SetName(intf2.Name() + ".IPv6").
		SetAddress("2001:DB8::6").SetGateway("2001:DB8::5").
		SetPrefix(126)

	flowipv4 := config.Flows().Add().SetName("IPv4_test_flow")
	flowipv4.Metrics().SetEnable(true)
	flowipv4.TxRx().Device().
		SetTxNames([]string{intf1.Name() + ".IPv4"}).
		SetRxNames([]string{intf2.Name() + ".IPv4"})
	flowipv4.Size().SetFixed(100)
	flowipv4.Rate().SetPps(15)
	e1 := flowipv4.Packet().Add().Ethernet()
	e1.Src().SetValue(eth1.Mac())
	v4 := flowipv4.Packet().Add().Ipv4()
	v4.Src().SetValue(ip4_1.Address())
	v4.Dst().SetValue(ip4_2.Address())

	flowipv6 := config.Flows().Add().SetName("IPv6_test_flow")
	flowipv6.Metrics().SetEnable(true)
	flowipv6.TxRx().Device().
		SetTxNames([]string{intf1.Name() + ".IPv6"}).
		SetRxNames([]string{intf2.Name() + ".IPv6"})
	flowipv6.Size().SetFixed(100)
	flowipv6.Rate().SetPps(15)
	e2 := flowipv6.Packet().Add().Ethernet()
	e2.Src().SetValue(eth1.Mac())
	v6 := flowipv6.Packet().Add().Ipv6()
	v6.Src().SetValue(ip6_1.Address())
	v6.Dst().SetValue(ip6_2.Address())
	otg.PushConfig(t, config)
	otg.StartProtocols(t)

	i1 := gnmi.OC().Interface(dp1.Name())
	i2 := gnmi.OC().Interface(dp2.Name())

	t.Log("Running traffic on DUT interfaces: ", dp1, dp2)
	dutInPktsBeforeTraffic, dutOutPktsBeforeTraffic := fetchInAndOutPkts(t, dut, i1, i2)

	t.Logf("inPkts: %v and outPkts: %v before traffic: ", dutInPktsBeforeTraffic, dutOutPktsBeforeTraffic)
	waitOTGARPEntry(t)

	otg.StartTraffic(t)
	time.Sleep(2 * time.Second)

	// Check interface status before the long SAMPLE Collect; the 300s
	// subscription can leave Ondatra's cached gNMI client unusable.
	ds1 := gnmi.Get(t, dut, gnmi.OC().Interface(dp1.Name()).OperStatus().State())
	if want := oc.Interface_OperStatus_UP; ds1 != want {
		t.Errorf("Get(DUT port1 status): got %v, want %v", ds1, want)
	}
	ds2 := gnmi.Get(t, dut, gnmi.OC().Interface(dp2.Name()).OperStatus().State())
	if want := oc.Interface_OperStatus_UP; ds2 != want {
		t.Errorf("Get(DUT port2 status): got %v, want %v", ds2, want)
	}

	// Validate per second interface counters are updated
	t.Run("Check intf counters subscription", func(t *testing.T) {
		inAndOutPktsPerSecondCounterOK := validateInAndOutPktsPerSecond(t, dut, i1, i2)
		if !inAndOutPktsPerSecondCounterOK {
			t.Errorf("Interface Packet Counters are not updated per second")
		}
	})
	otg.StopTraffic(t)

	// Verifying the ate port link state
	for _, p := range config.Ports().Items() {
		portMetrics := gnmi.Get(t, otg, gnmi.OTG().Port(p.Name()).State())
		if portMetrics.GetLink() != otgtelemetry.Port_Link_UP {
			t.Errorf("Get(ATE %v status): got %v, want %v", p.Name(), portMetrics.GetLink(), otgtelemetry.Port_Link_UP)
		}
	}

	// Getting the otg flow metrics
	otgutils.LogFlowMetrics(t, otg, config)
	ateInPkts := map[string]uint64{}
	ateOutPkts := map[string]uint64{}
	for _, f := range config.Flows().Items() {
		recvMetric := gnmi.Get(t, otg, gnmi.OTG().Flow(f.Name()).State())
		if f.Name() == "IPv4_test_flow" {
			ateInPkts["IPv4"] = recvMetric.GetCounters().GetInPkts()
			ateOutPkts["IPv4"] = recvMetric.GetCounters().GetOutPkts()
		}
		if f.Name() == "IPv6_test_flow" {
			ateInPkts["IPv6"] = recvMetric.GetCounters().GetInPkts()
			ateOutPkts["IPv6"] = recvMetric.GetCounters().GetOutPkts()
		}
	}
	ateInPkts["parent"] = ateInPkts["IPv4"] + ateInPkts["IPv6"]
	ateOutPkts["parent"] = ateOutPkts["IPv4"] + ateOutPkts["IPv6"]

	for k, v := range ateOutPkts {
		if v == 0 {
			t.Errorf("gnmi.Get(t, ate.OTG(), gnmi.OC().Flow(%v).Counters().OutPkts().State()) = %v, want nonzero", k, v)
		}
	}
	for _, flow := range []string{flowipv4.Name(), flowipv6.Name()} {
		var lossPct float32
		if flow == "IPv4_test_flow" {
			lostPackets := float32(ateOutPkts["IPv4"] - ateInPkts["IPv4"])
			lossPct = lostPackets * 100 / float32(ateOutPkts["IPv4"])
		} else {
			lostPackets := float32(ateOutPkts["IPv6"] - ateInPkts["IPv6"])
			lossPct = lostPackets * 100 / float32(ateOutPkts["IPv6"])
		}
		if lossPct >= 1 {
			t.Errorf("LossPct per Flow(%v) = %f, want < 1", flow, lossPct)
		}
	}

	dutInPktsAfterTraffic, dutOutPktsAfterTraffic := waitForCountersUpdate(t, dut, i1, i2,
		dutInPktsBeforeTraffic["parent"]+ateOutPkts["parent"],
		dutOutPktsBeforeTraffic["parent"]+ateInPkts["parent"])

	t.Logf("inPkts: %v and outPkts: %v after traffic: ", dutInPktsAfterTraffic, dutOutPktsAfterTraffic)
	for k := range dutInPktsAfterTraffic {
		if dutInPktsAfterTraffic[k] < dutInPktsBeforeTraffic[k] {
			t.Errorf("inPkts decreased: got %v, want >= %v", dutInPktsAfterTraffic[k], dutInPktsBeforeTraffic[k])
		} else if got, want := dutInPktsAfterTraffic[k]-dutInPktsBeforeTraffic[k], ateOutPkts[k]; got < want {
			t.Errorf("Get less inPkts from telemetry: got %v, want >= %v", got, want)
		}
		if dutOutPktsAfterTraffic[k] < dutOutPktsBeforeTraffic[k] {
			t.Errorf("outPkts decreased: got %v, want >= %v", dutOutPktsAfterTraffic[k], dutOutPktsBeforeTraffic[k])
		} else if got, want := dutOutPktsAfterTraffic[k]-dutOutPktsBeforeTraffic[k], ateInPkts[k]; got < want {
			t.Errorf("Get less outPkts from telemetry: got %v, want >= %v", got, want)
		}
	}
}

// ARISTA strata hardware counter configuration
func configureAristaHardwareCounterFeatures(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if dut.Vendor() != ondatra.ARISTA || helpers.AristaPlatform(t, dut) != "strata" {
		return
	}

	helpers.GnmiCLIConfig(t, dut, "hardware counter feature ip in\n")
	helpers.GnmiCLIConfig(t, dut, "hardware counter feature ip out\n")
	t.Cleanup(func() {
		helpers.GnmiCLIConfig(t, dut, "default hardware counter feature ip in\n")
		helpers.GnmiCLIConfig(t, dut, "default hardware counter feature ip out\n")
	})
}

func ConfigureDUTIntf(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	dp1 := dut.Port(t, "port1")
	dp2 := dut.Port(t, "port2")

	dutIntfs := []struct {
		desc          string
		intfName      string
		ipv4Addr      string
		ipv4PrefixLen uint8
		ipv6Addr      string
		ipv6PrefixLen uint8
		loadInterval  uint16
	}{{
		desc:          "Input interface port1",
		intfName:      dp1.Name(),
		ipv4Addr:      "198.51.100.0",
		ipv4PrefixLen: 31,
		ipv6Addr:      "2001:DB8::1",
		ipv6PrefixLen: 126,
		loadInterval:  30,
	}, {
		desc:          "Output interface port2",
		intfName:      dp2.Name(),
		ipv4Addr:      "198.51.100.2",
		ipv4PrefixLen: 31,
		ipv6Addr:      "2001:DB8::5",
		ipv6PrefixLen: 126,
		loadInterval:  30,
	}}

	// Configure IPv4 and IPv6 addresses under subinterface.
	for _, intf := range dutIntfs {
		t.Logf("Configure DUT interface %s with attributes %v", intf.intfName, intf)
		i := &oc.Interface{
			Name:        ygot.String(intf.intfName),
			Description: ygot.String(intf.desc),
			Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
		}
		li := &oc.Interface_Rates{
			LoadInterval: ygot.Uint16(intf.loadInterval),
		}
		i.GetOrCreateEthernet()
		s := i.GetOrCreateSubinterface(0)
		v4 := s.GetOrCreateIpv4()
		a4 := v4.GetOrCreateAddress(intf.ipv4Addr)
		a4.PrefixLength = ygot.Uint8(intf.ipv4PrefixLen)
		v6 := s.GetOrCreateIpv6()
		a6 := v6.GetOrCreateAddress(intf.ipv6Addr)
		a6.PrefixLength = ygot.Uint8(intf.ipv6PrefixLen)

		// We are testing that "enabled" is accepted by device when explicitly set to true,
		// per: https://github.com/openconfig/featureprofiles/issues/253
		i.Enabled = ygot.Bool(true)
		s.Enabled = ygot.Bool(true)
		if !deviations.IPv4MissingEnabled(dut) {
			v4.Enabled = ygot.Bool(true)
		}
		v6.Enabled = ygot.Bool(true)

		gnmi.Replace(t, dut, gnmi.OC().Interface(intf.intfName).Config(), i)

		// Setting the load interval for the interface.
		if !deviations.LoadIntervalNotSupported(dut) {
			t.Logf("Setting load interval for Interface %s: %v", intf.intfName, intf.loadInterval)
			li.SetLoadInterval(intf.loadInterval)
			gnmi.Update(t, dut, gnmi.OC().Interface(intf.intfName).Config(), i)
		}
		t.Logf("Validate that subinterface and IPv4 and IPv6 addresses are enabled: %s", intf.intfName)
		subint := gnmi.OC().Interface(intf.intfName).Subinterface(0)

		if !deviations.Subinterface0StateUnsupported(dut) {
			if !gnmi.Get(t, dut, subint.Enabled().State()) {
				t.Errorf("Subinterface(0).Enabled().Get(t) for interface %v: got false, want true", intf.intfName)
			} else {
				t.Logf("Subinterface(0).Enabled().Get(t) for interface %v: got true, want true", intf.intfName)
			}
		}
		if !deviations.IPv4MissingEnabled(dut) {
			if !gnmi.Get(t, dut, subint.Ipv4().Enabled().State()) {
				t.Errorf("Ipv4().Enabled().Get(t) for interface %v: got false, want true", intf.intfName)
			} else {
				t.Logf("Ipv4().Enabled().Get(t) for interface %v: got true, want true", intf.intfName)
			}
		}
		if !gnmi.Get(t, dut, subint.Ipv6().Enabled().State()) {
			t.Errorf("Ipv6().Enabled().Get(t) for interface %v: got false, want true", intf.intfName)
		} else {
			t.Logf("Ipv6().Enabled().Get(t) for interface %v: got true, want true", intf.intfName)
		}

		// Validate that Load Interval are enabled.
		if !deviations.LoadIntervalNotSupported(dut) {
			t.Logf("Validate that Load Interval are enabled: %s", intf.intfName)
			intload := gnmi.Get(t, dut, gnmi.OC().Interface(intf.intfName).Rates().LoadInterval().State())
			if intload != intf.loadInterval {
				t.Errorf("Get(DUT port1 load interval): got %v, want %v", intload, intf.loadInterval)
			}
		}
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, dp1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, dp2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, dp1)
		fptest.SetPortSpeed(t, dp2)
	}
}

func TestInterfaceCPU(t *testing.T) {
	// TODO: Enable interface CPU test case here after bug is fixed.
	t.Skipf("Telemetry path /interfaces/interface/state/cpu is not supported.")

	dut := ondatra.DUT(t, "dut")
	dp := dut.Port(t, "port2")
	path := "/interfaces/interface/state/cpu"
	cpu, present := gnmi.Lookup(t, dut, gnmi.OC().Interface(dp.Name()).Cpu().State()).Val()
	if !present {
		t.Errorf("cpu.IsPresent() for path: %q: got false, want true", path)
	} else {
		t.Logf("Got path/value: %s:%v", path, cpu)
	}
}

func TestInterfaceMgmt(t *testing.T) {
	// TODO: Enable interface management test case here after bug is fixed.
	t.Skipf("Telemetry path /interfaces/interface/state/management is not supported.")

	dut := ondatra.DUT(t, "dut")
	dp := dut.Port(t, "port2")
	path := "/interfaces/interface/state/management"
	mgmt, present := gnmi.Lookup(t, dut, gnmi.OC().Interface(dp.Name()).Management().State()).Val()
	if !present {
		t.Errorf("mgmt.IsPresent() for path: %q: got false, want true", path)
	} else {
		t.Logf("Got path/value: %s:%v", path, mgmt)
	}
}

// waitOtgArpEntry waits until ARP entries are present on OTG interfaces
func waitOTGARPEntry(t *testing.T) {
	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()

	gnmi.WatchAll(t, otg, gnmi.OTG().InterfaceAny().Ipv4NeighborAny().LinkLayerAddress().State(), time.Minute, func(val *ygnmi.Value[string]) bool {
		return val.IsPresent()
	}).Await(t)
	gnmi.WatchAll(t, otg, gnmi.OTG().InterfaceAny().Ipv6NeighborAny().LinkLayerAddress().State(), time.Minute, func(val *ygnmi.Value[string]) bool {
		return val.IsPresent()
	}).Await(t)

}
