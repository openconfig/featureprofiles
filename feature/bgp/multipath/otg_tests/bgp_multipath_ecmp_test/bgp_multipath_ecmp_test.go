// Copyright 2023 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package bgp_multipath_ecmp_test

import (
	"math/rand"
	"net/netip"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	prefixesStart    = "198.51.100.0"
	prefixP4Len      = 32
	prefixesCount    = 4
	pathID           = 1
	maxPaths         = 2
	trafficPps       = 1000
	totalPackets     = 120000
	lossTolerancePct = 0
	lbToleranceFms   = 20
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func configureOTG(t *testing.T, bs *cfgplugins.BGPSession) {
	devices := bs.ATETop.Devices().Items()
	byName := func(i, j int) bool { return devices[i].Name() < devices[j].Name() }
	sort.Slice(devices, byName)
	for i, otgPort := range bs.ATEPorts {
		if i < 2 {
			continue
		}

		ipv4 := devices[i].Ethernets().Items()[0].Ipv4Addresses().Items()[0]
		bgp4Peer := devices[i].Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]
		bgp4PeerRoute := bgp4Peer.V4Routes().Add()
		bgp4PeerRoute.SetName(otgPort.Name + ".BGP4.peer.rr4")
		bgp4PeerRoute.SetNextHopIpv4Address(ipv4.Address())
		bgp4PeerRoute.SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4)
		bgp4PeerRoute.SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
		routeAddress := bgp4PeerRoute.Addresses().Add().SetAddress(prefixesStart)
		routeAddress.SetPrefix(prefixP4Len)
		routeAddress.SetCount(prefixesCount)
		bgp4PeerRoute.AddPath().SetPathId(pathID)
	}

	configureFlow(t, bs)
}

func randRange(t *testing.T, start, end uint32, count int) []uint32 {
	if count > int(end-start) {
		t.Fatal("randRange: count greater than end-start.")
	}
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	var result []uint32
	for len(result) < count {
		diff := end - start
		randomValue := r.Int31n(int32(diff)) + int32(start)
		result = append(result, uint32(randomValue))
	}
	return result
}

func configureFlow(t *testing.T, bs *cfgplugins.BGPSession) {
	bs.ATETop.Flows().Clear()

	var rxNames []string
	for i := 2; i < len(bs.ATEPorts); i++ {
		rxNames = append(rxNames, bs.ATEPorts[i].Name+".BGP4.peer.rr4")
	}
	flow := bs.ATETop.Flows().Add().SetName("flow")
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().
		SetTxNames([]string{bs.ATEPorts[0].Name + ".IPv4"}).
		SetRxNames(rxNames)
	flow.Duration().FixedPackets().SetPackets(totalPackets)
	flow.Size().SetFixed(1500)
	flow.Rate().SetPps(trafficPps)

	e := flow.Packet().Add().Ethernet()
	e.Src().SetValue(bs.ATEPorts[0].MAC)
	v4 := flow.Packet().Add().Ipv4()
	v4.Src().Increment().SetCount(1000).SetStep("0.0.0.1").SetStart(bs.ATEPorts[0].IPv4)
	v4.Dst().Increment().SetCount(4).SetStep("0.0.0.1").SetStart(prefixesStart)
	udp := flow.Packet().Add().Udp()
	udp.SrcPort().SetValues(randRange(t, 34525, 65535, 500))
	udp.DstPort().SetValues(randRange(t, 49152, 65535, 500))
}

func verifyECMPLoadBalance(t *testing.T, ate *ondatra.ATEDevice, pc int, expectedLinks int) {
	dut := ondatra.DUT(t, "dut")
	framesTx := gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(ate.Port(t, "port1").ID()).Counters().OutFrames().State())
	expectedPerLinkFms := framesTx / uint64(expectedLinks)
	t.Logf("Total packets %d flow through the %d links and expected per link packets %d", framesTx, expectedLinks, expectedPerLinkFms)
	min := expectedPerLinkFms - (expectedPerLinkFms * lbToleranceFms / 100)
	max := expectedPerLinkFms + (expectedPerLinkFms * lbToleranceFms / 100)

	got := 0
	for i := 3; i <= pc; i++ {
		framesRx := gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(ate.Port(t, "port"+strconv.Itoa(i)).ID()).Counters().InFrames().State())
		if framesRx <= lbToleranceFms {
			t.Logf("Skip: Traffic through port%d interface is %d", i, framesRx)
			continue
		}
		if int64(min) < int64(framesRx) && int64(framesRx) < int64(max) {
			t.Logf("Traffic %d is in expected range: %d - %d, Load balance Test Passed", framesRx, min, max)
			got++
		} else {
			if !deviations.BgpMaxMultipathPathsUnsupported(dut) {
				t.Errorf("Traffic is expected in range %d - %d but got %d. Load balance Test Failed", min, max, framesRx)
			}
		}
	}
	if !deviations.BgpMaxMultipathPathsUnsupported(dut) {
		if got != expectedLinks {
			t.Errorf("invalid number of load balancing interfaces, got: %d want %d", got, expectedLinks)
		}
	}
}

func checkPacketLoss(t *testing.T, ate *ondatra.ATEDevice) {
	gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow("flow").State(), 45*time.Second, func(val *ygnmi.Value[*otgtelemetry.Flow]) bool {
		recvMetric, present := val.Val()
		if !present {
			return false
		}
		txPackets := float32(recvMetric.GetCounters().GetOutPkts())
		rxPackets := float32(recvMetric.GetCounters().GetInPkts())
		if txPackets == 0 {
			return false
		}
		if rxPackets > txPackets {
			return false
		}
		lossPct := float32(txPackets-rxPackets) * 100 / float32(txPackets)
		return int(lossPct) == int(lossTolerancePct)
	}).Await(t)

	countersPath := gnmi.OTG().Flow("flow").Counters()
	rxPackets := float32(gnmi.Get(t, ate.OTG(), countersPath.InPkts().State()))
	txPackets := float32(gnmi.Get(t, ate.OTG(), countersPath.OutPkts().State()))
	lostPackets := txPackets - rxPackets
	if txPackets == 0 {
		t.Fatalf("IXIA traffic generation failed: TxPkts = 0 for flow flow")
	}
	if rxPackets > txPackets {
		t.Fatalf("IXIA traffic validation anomaly: RxPkts (%v) > TxPkts (%v)", rxPackets, txPackets)
	}

	if got := float32(lostPackets) * 100 / float32(txPackets); int(got) != int(lossTolerancePct) {
		t.Errorf("Generic Test Assertion Failure: Flow flow: got %v, want == %v", got, lossTolerancePct)
	}
}

type testCase struct {
	desc            string
	enableMultipath bool
	enableMultiAS   bool
	expectedPaths   int
}

func TestBGPSetup(t *testing.T) {
	testCases := []testCase{
		{
			desc:            "ebgp setup test",
			enableMultipath: false,
			enableMultiAS:   false,
			expectedPaths:   1,
		},
		{
			desc:            "ebgp multipath same as",
			enableMultipath: true,
			enableMultiAS:   false,
			expectedPaths:   2,
		},
		{
			desc:            "ebgp multipath different as",
			enableMultipath: true,
			enableMultiAS:   true,
			expectedPaths:   2,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.desc, func(t *testing.T) {
			bs := cfgplugins.NewBGPSession(t, cfgplugins.PortCount4, nil)
			bs.WithEBGP(t, []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST}, []string{"port3", "port4"}, true, !tc.enableMultiAS)
			dni := deviations.DefaultNetworkInstance(bs.DUT)
			bgp := bs.DUTConf.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").GetOrCreateBgp()
			gEBGP := bgp.GetOrCreateGlobal().GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateUseMultiplePaths().GetOrCreateEbgp()
			if tc.enableMultipath {
				t.Logf("Enable Multipath")
				switch bs.DUT.Vendor() {
				case ondatra.NOKIA:
					//BGP multipath enable/disable at the peer-group level not required b/376799583
					t.Logf("BGP Multipath enable/disable not required under Peer-group by %s hence skipping", bs.DUT.Vendor())
				default:
					if deviations.MultipathUnsupportedNeighborOrAfisafi(bs.DUT) {
						bgp.GetOrCreatePeerGroup(cfgplugins.BGPPeerGroup1).GetOrCreateUseMultiplePaths().Enabled = ygot.Bool(true)
					} else {
						bgp.GetOrCreatePeerGroup(cfgplugins.BGPPeerGroup1).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateUseMultiplePaths().Enabled = ygot.Bool(true)
					}
				}
				t.Logf("Enable Maximum Paths")
				if deviations.EnableMultipathUnderAfiSafi(bs.DUT) {
					t.Logf("Enable Maximum Paths")
					gEBGP.MaximumPaths = ygot.Uint32(maxPaths)
				} else {
					if !deviations.BgpMaxMultipathPathsUnsupported(bs.DUT) {
						t.Logf("Enable Maximum Paths")
						bgp.GetOrCreateGlobal().GetOrCreateUseMultiplePaths().GetOrCreateEbgp().MaximumPaths = ygot.Uint32(maxPaths)
					}
				}
			}
			if tc.enableMultiAS && !deviations.SkipSettingAllowMultipleAS(bs.DUT) && deviations.SkipAfiSafiPathForBgpMultipleAs(bs.DUT) {
				t.Logf("Enable MultiAS ")
				gEBGP := bgp.GetOrCreateGlobal().GetOrCreateUseMultiplePaths().GetOrCreateEbgp()
				gEBGP.AllowMultipleAs = ygot.Bool(true)
			} else if tc.enableMultiAS && !deviations.SkipSettingAllowMultipleAS(bs.DUT) && !deviations.SkipAfiSafiPathForBgpMultipleAs(bs.DUT) {
				t.Logf("Enable MultiAS ")
				gEBGP.AllowMultipleAs = ygot.Bool(true)
			}

			configureOTG(t, bs)

			t.Logf("Waiting for all DUT ports to be operationally UP")
			for _, p := range bs.OndatraDUTPorts {
				gnmi.Await(t, bs.DUT, gnmi.OC().Interface(p.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
			}

			bs.PushAndStart(t)

			t.Logf("Verify DUT BGP sessions up")
			cfgplugins.VerifyDUTBGPEstablished(t, bs.DUT)

			t.Logf("Verify OTG BGP sessions up")
			cfgplugins.VerifyOTGBGPEstablished(t, bs.ATE)

			prefixes := make([]string, 0, prefixesCount)
			addr := netip.MustParseAddr(prefixesStart)
			for i := 0; i < prefixesCount; i++ {
				prefixes = append(prefixes, addr.String()+"/"+strconv.Itoa(prefixP4Len))
				addr = addr.Next()
			}

			if deviations.BgpMaxMultipathPathsUnsupported(bs.DUT) {
				tc.expectedPaths = 3
				wantMinPaths := 1
				if tc.enableMultipath && !tc.enableMultiAS {
					wantMinPaths = 2
				}
				for _, prefix := range prefixes {
					cfgplugins.VerifyRouteNextHopCount(t, bs.DUT, dni, prefix, cfgplugins.IPv4, wantMinPaths, cfgplugins.VerifyRoutesOptions{Fatal: true})
				}
			} else {
				for _, prefix := range prefixes {
					awaitExactNextHopCount(t, bs.DUT, dni, prefix, tc.expectedPaths, time.Minute)
				}
			}
			sleepTime := time.Duration(totalPackets/trafficPps) + 10
			bs.ATE.OTG().StartTraffic(t)
			time.Sleep(sleepTime * time.Second)
			bs.ATE.OTG().StopTraffic(t)

			otgutils.LogFlowMetrics(t, bs.ATE.OTG(), bs.ATETop)
			checkPacketLoss(t, bs.ATE)
			verifyECMPLoadBalance(t, bs.ATE, int(cfgplugins.PortCount4), tc.expectedPaths)
		})
	}
}

// awaitExactNextHopCount watches the DUT's AFT until prefix resolves to a
// NextHopGroup containing exactly wantCount next-hops, handling both in-place
// NextHopGroup updates and NextHopGroup ID reallocations.
func awaitExactNextHopCount(t *testing.T, dut *ondatra.DUTDevice, dni, prefix string, wantCount int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	entryPath := gnmi.OC().NetworkInstance(dni).Afts().Ipv4Entry(prefix).State()

	watchNHG := func(dur time.Duration, prevID uint64) (uint64, string, bool) {
		val, ok := gnmi.Watch(t, dut, entryPath, dur, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			if v == nil {
				return false
			}
			e, present := v.Val()
			if !present || e == nil {
				return false
			}
			id := e.GetNextHopGroup()
			return id != 0 && id != prevID
		}).Await(t)
		if !ok {
			return 0, "", false
		}
		e, _ := val.Val()
		nhgNI := e.GetNextHopGroupNetworkInstance()
		if nhgNI == "" {
			nhgNI = dni
		}
		return e.GetNextHopGroup(), nhgNI, true
	}

	nhgID, nhgNI, ok := watchNHG(timeout, 0)
	if !ok {
		t.Fatalf("prefix %s in VRF %q did not install with a non-zero NextHopGroup within %v", prefix, dni, timeout)
	}

	lastCount := -1
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		nhgPath := gnmi.OC().NetworkInstance(nhgNI).Afts().NextHopGroup(nhgID).State()
		_, matched := gnmi.Watch(t, dut, nhgPath, min(rem, 5*time.Second), func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHopGroup]) bool {
			if v == nil {
				return false
			}
			nhg, present := v.Val()
			if !present || nhg == nil {
				return false
			}
			lastCount = len(nhg.NextHop)
			return lastCount == wantCount
		}).Await(t)
		if matched {
			t.Logf("Prefix %s (VRF %q, NHG %d in %q) converged with %d next-hops (want %d)", prefix, dni, nhgID, nhgNI, lastCount, wantCount)
			return
		}
		rem = time.Until(deadline)
		if rem <= 0 {
			break
		}
		if nextID, nextNI, changed := watchNHG(min(rem, 5*time.Second), nhgID); changed {
			nhgID, nhgNI = nextID, nextNI
			lastCount = -1
		}
	}

	if lastCount < 0 {
		t.Fatalf("prefix %s (VRF %q, NHG %d in %q) NextHopGroup not populated within %v (want %d hops)", prefix, dni, nhgID, nhgNI, timeout, wantCount)
	}
	t.Fatalf("prefix %s (VRF %q, NHG %d in %q) found %d hops, want %d within %v", prefix, dni, nhgID, nhgNI, lastCount, wantCount, timeout)
}
