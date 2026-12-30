// Copyright 2024 Google LLC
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

package admin_distance_test

import (
	"context"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/isissession"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/netinstbgp"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	prefixV4Len   = uint32(24)
	prefixV6Len   = uint32(64)
	v4Network     = "192.168.10.0"
	v6Network     = "2024:db8:64:64::"
	prefixesCount = 1
	bgpName       = "BGP"
	dutAS         = uint32(64656)
	ateAS         = uint32(64657)
	peerGrpNameV4 = "BGP-PEER-GROUP-V4"
	peerGrpNameV6 = "BGP-PEER-GROUP-V6"
	lossTolerance = 1
)

// Constants used by RT-1.34.5 and RT-1.34.6.
const (
	ebgpRouteDistance     = uint8(9)
	ibgpRouteDistance     = uint8(250)
	cliDefaultDistance    = uint8(200)
	staticRoutePreference = uint32(13)
	staticNextHopIndex    = "0"
	ibgpASPathASN         = uint32(64496)
	ibgpLocalPreference   = uint32(100)
	ibgpPeerGrpNameV4     = "IBGP-PEER-GROUP-V4"
	ibgpPeerGrpNameV6     = "IBGP-PEER-GROUP-V6"
	allowPolicyName       = "ALLOW"
	trafficDuration       = 30 * time.Second
	ebgpReEnableWait      = 10 * time.Second
	routeDistanceTimeout  = 30 * time.Second
	bgpTimeout            = 2 * time.Minute
	prefixReceivedTimeout = 30 * time.Second
	isisTimeout           = time.Minute
	counterSettleTimeout  = 30 * time.Second
)

var (
	// ebgpPrependASNs are added after the ATE local AS so that the eBGP AS-path
	// carries six ASNs in total.
	ebgpPrependASNs = []uint32{64497, 64498, 64499, 64500, 64501}
)

var (
	dutPort3 = &attrs.Attributes{
		Desc:    "DUT to ATE link",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::9",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	atePort3 = &attrs.Attributes{
		Name:    "port3",
		Desc:    "ATE to DUT link",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8::a",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	advertisedIPv4 = ipAddr{address: v4Network, prefix: prefixV4Len}
	advertisedIPv6 = ipAddr{address: v6Network, prefix: prefixV6Len}
)

type ipAddr struct {
	address string
	prefix  uint32
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// isis on port1 and eBGP on port2
func TestAdminDistance(t *testing.T) {
	ts := isissession.MustNew(t).WithISIS()
	otgStarted := false
	t.Cleanup(func() {
		defer func() {
			dutClient, err := ygnmi.NewClient(ts.DUT.RawAPIs().GNMI(t), ygnmi.WithTarget(ts.DUT.ID()))
			if err != nil {
				t.Logf("TestAdminDistance cleanup: unable to create gNMI client: %v", err)
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), snhGNMITimeout)
			defer cancel()
			ni := deviations.DefaultNetworkInstance(ts.DUT)
			if _, err := ygnmi.Delete(ctx, dutClient, gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT)).Config()); err != nil {
				t.Logf("TestAdminDistance cleanup: deleting BGP protocol returned: %v", err)
			}
			if _, err := ygnmi.Delete(ctx, dutClient, gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isissession.ISISName).Config()); err != nil {
				t.Logf("TestAdminDistance cleanup: deleting ISIS protocol returned: %v", err)
			}
		}()
		if otgStarted {
			ts.ATE.OTG().StopProtocols(t)
		}
	})
	configurePort3(t, ts)
	advertisePrefixFromISISPort(ts)
	t.Run("ISIS Setup", func(t *testing.T) {
		ts.PushAndStart(t)
		otgStarted = true
		ts.MustAdjacency(t)
	})

	setupEBGPAndAdvertise(t, ts)
	t.Run("BGP Setup", func(t *testing.T) {
		t.Log("Verify DUT BGP sessions up")
		if bgpInstanceName(ts.DUT) == bgpName {
			cfgplugins.VerifyDUTBGPEstablished(t, ts.DUT)
		} else {
			awaitDUTNeighborsEstablished(t, ts, []string{isissession.ATETrafficAttrs.IPv4, isissession.ATETrafficAttrs.IPv6})
		}

		t.Log("Verify OTG BGP sessions up")
		cfgplugins.VerifyOTGBGPEstablished(t, ts.ATE)
	})

	testCases := []struct {
		desc string
		rd   uint8
		port string
		bgp  string
	}{
		{
			desc: "EBGP RD value 5",
			rd:   5,
			port: "port2",
			bgp:  "eBGP",
		},
		{
			desc: "EBGP RD value 250",
			rd:   250,
			port: "port1",
			bgp:  "eBGP",
		},
		{
			desc: "IBGP RD value 5",
			rd:   5,
			port: "port2",
			bgp:  "iBGP",
		},
		{
			desc: "IBGP RD value 250",
			rd:   250,
			port: "port1",
			bgp:  "iBGP",
		},
	}

	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT)).Bgp()
	t.Run("Test Admin Distance", func(t *testing.T) {
		for _, tc := range testCases {
			t.Run(tc.desc, func(t *testing.T) {
				if tc.bgp == "iBGP" {
					changeProtocolToIBGP(t, ts)
					if deviations.BgpDistanceOcPathUnsupported(ts.DUT) {
						for _, af := range []string{"ipv4", "ipv6"} {
							helpers.GnmiCLIConfig(t, ts.DUT, fmt.Sprintf(`
							%s address-family %s unicast distance bgp 20 %d 200
							`, cliBGPRouter(ts.DUT), af, tc.rd))
						}
					} else {
						gnmi.Update(t, ts.DUT, bgpPath.Global().DefaultRouteDistance().InternalRouteDistance().Config(), tc.rd)
						gnmi.Await(t, ts.DUT, bgpPath.Global().DefaultRouteDistance().InternalRouteDistance().State(), 30*time.Second, tc.rd)
					}
				} else {
					if deviations.BgpDistanceOcPathUnsupported(ts.DUT) {
						for _, af := range []string{"ipv4", "ipv6"} {
							helpers.GnmiCLIConfig(t, ts.DUT, fmt.Sprintf(`
							%s address-family %s unicast distance bgp %d 200 200
							`, cliBGPRouter(ts.DUT), af, tc.rd))
						}
					} else {
						gnmi.Update(t, ts.DUT, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().Config(), tc.rd)
						gnmi.Await(t, ts.DUT, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().State(), 30*time.Second, tc.rd)
					}
				}

				ts.ATETop.Flows().Clear()
				createFlow(t, ts.ATETop, false)
				createFlow(t, ts.ATETop, true)
				ts.ATE.OTG().PushConfig(t, ts.ATETop)
				ts.ATE.OTG().StartProtocols(t)
				otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv4")
				otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv6")

				awaitOTGISISUp(t, ts)
				ts.MustAdjacency(t)
				port2Nbrs := []string{isissession.ATETrafficAttrs.IPv4, isissession.ATETrafficAttrs.IPv6}
				awaitOTGPeersEstablished(t, ts, otgBGPPeerNames(ts.ATEIntf2))
				awaitDUTNeighborsEstablished(t, ts, port2Nbrs)
				awaitPrefixesReceived(t, ts, port2Nbrs)
				verifyRouteNextHopsForPort(t, ts, tc.port)

				ts.ATE.OTG().StartTraffic(t)
				// added 30 seconds for sleep for traffic flow
				time.Sleep(30 * time.Second)
				ts.ATE.OTG().StopTraffic(t)

				otgutils.LogFlowMetrics(t, ts.ATE.OTG(), ts.ATETop)
				otgutils.LogPortMetrics(t, ts.ATE.OTG(), ts.ATETop)

				txPkts := gnmi.Get[uint64](t, ts.ATE.OTG(), gnmi.OTG().Port(ts.ATE.Port(t, "port3").ID()).Counters().OutFrames().State())
				rxPkts := gnmi.Get[uint64](t, ts.ATE.OTG(), gnmi.OTG().Port(ts.ATE.Port(t, tc.port).ID()).Counters().InFrames().State())
				if got := (math.Abs(float64(txPkts)-float64(rxPkts)) * 100) / float64(txPkts); got > lossTolerance {
					t.Errorf("Packet loss percentage for flow: got %v, want %v", got, lossTolerance)
				}
			})
		}
	})

	t.Run("RT-1.34.5: eBGP route-distance 9 vs floating static route preference 13", func(t *testing.T) {
		testEBGPVsFloatingStatic(t, ts)
	})
	t.Run("RT-1.34.6: eBGP route-distance 9 vs iBGP route-distance 250", func(t *testing.T) {
		testEBGPVsIBGP(t, ts)
	})
}

func configureRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, name string, pr oc.E_RoutingPolicy_PolicyResultType) {
	d := &oc.Root{}
	rp := d.GetOrCreateRoutingPolicy()
	pd := rp.GetOrCreatePolicyDefinition(name)
	st, err := pd.AppendNewStatement("id-1")
	if err != nil {
		t.Fatal(err)
	}
	st.GetOrCreateActions().PolicyResult = pr
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)
}

func changeProtocolToIBGP(t *testing.T, ts *isissession.TestSession) {
	root := &oc.Root{}
	dni := root.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT))
	bgpP := dni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT))
	bgpP.GetOrCreateBgp().GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv4).SetPeerAs(dutAS)
	bgpP.GetOrCreateBgp().GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv6).SetPeerAs(dutAS)
	gnmi.Update(t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).Config(), dni)

	bgp4Peer := ts.ATEIntf2.Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]
	bgp4Peer.SetAsNumber(dutAS).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	bgp6Peer := ts.ATEIntf2.Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]
	bgp6Peer.SetAsNumber(dutAS).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
}

func configurePort3(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	dc := gnmi.OC()

	dp3 := ts.DUT.Port(t, "port3")
	i3 := dutPort3.ConfigOCInterface(ts.DUTConf.GetOrCreateInterface(dp3.Name()), ts.DUT)
	gnmi.Replace(t, ts.DUT, dc.Interface(i3.GetName()).Config(), i3)
	if deviations.ExplicitInterfaceInDefaultVRF(ts.DUT) {
		fptest.AssignToNetworkInstance(t, ts.DUT, dp3.Name(), deviations.DefaultNetworkInstance(ts.DUT), 0)
	}
	if deviations.ExplicitPortSpeed(ts.DUT) {
		fptest.SetPortSpeed(t, dp3)
	}
	ap3 := ts.ATE.Port(t, "port3")
	atePort3.AddToOTG(ts.ATETop, ap3, dutPort3)
}

func createFlow(t *testing.T, config gosnappi.Config, isV6 bool) {
	t.Helper()

	flowName := "flowV4"
	if isV6 {
		flowName = "flowV6"
	}
	flow := config.Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	if isV6 {
		flow.TxRx().Device().
			SetTxNames([]string{"port3.IPv6"}).
			SetRxNames([]string{"port1.IPv6", "port2.IPv6"})
	} else {
		flow.TxRx().Device().
			SetTxNames([]string{"port3.IPv4"}).
			SetRxNames([]string{"port1.IPv4", "port2.IPv4"})
	}
	flow.Size().SetFixed(512)
	flow.Rate().SetPps(100)
	flow.Duration().Continuous()
	ethHeader := flow.Packet().Add().Ethernet()
	ethHeader.Src().SetValue(atePort3.MAC)
	if isV6 {
		ipHeader := flow.Packet().Add().Ipv6()
		ipHeader.Src().SetValue(atePort3.IPv6)
		ipHeader.Dst().SetValue(advertisedIPv6.address)
	} else {
		ipHeader := flow.Packet().Add().Ipv4()
		ipHeader.Src().SetValue(atePort3.IPv4)
		ipHeader.Dst().SetValue(advertisedIPv4.address)
	}
}

// setupEBGPAndAdvertise setups eBGP on DUT port1 and ATE port1
func setupEBGPAndAdvertise(t *testing.T, ts *isissession.TestSession) {
	t.Helper()

	// setup eBGP on DUT port1 and iBGP on port2
	root := &oc.Root{}
	dni := root.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT))
	dni.SetType(oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE)

	bgpP := dni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT))
	bgpP.SetEnabled(true)
	bgp := bgpP.GetOrCreateBgp()

	g := bgp.GetOrCreateGlobal()
	g.SetAs(dutAS)
	g.SetRouterId(isissession.DUTTrafficAttrs.IPv4)
	g.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	g.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)

	pgv4 := bgp.GetOrCreatePeerGroup(peerGrpNameV4)
	pgv4.PeerAs = ygot.Uint32(dutAS)
	pgv4.PeerGroupName = ygot.String(peerGrpNameV4)
	pgv6 := bgp.GetOrCreatePeerGroup(peerGrpNameV6)
	pgv6.PeerAs = ygot.Uint32(dutAS)
	pgv6.PeerGroupName = ygot.String(peerGrpNameV6)

	nV4 := bgp.GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv4)
	nV4.SetPeerAs(ateAS)
	nV4.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	nV4.PeerGroup = ygot.String(peerGrpNameV4)
	nV6 := bgp.GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv6)
	nV6.SetPeerAs(ateAS)
	nV6.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)
	nV6.PeerGroup = ygot.String(peerGrpNameV6)

	// Configure Import Allow-All policy
	configureRoutePolicy(t, ts.DUT, "ALLOW", oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	pg1af4 := pgv4.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	pg1af4.Enabled = ygot.Bool(true)

	pg1rpl4 := pg1af4.GetOrCreateApplyPolicy()
	pg1rpl4.SetImportPolicy([]string{"ALLOW"})

	pg1af6 := pgv6.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	pg1af6.Enabled = ygot.Bool(true)
	pg1rpl6 := pg1af6.GetOrCreateApplyPolicy()
	pg1rpl6.SetImportPolicy([]string{"ALLOW"})

	gnmi.Update(t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).Config(), dni)

	// setup eBGP on ATE port1
	devBGP := ts.ATEIntf2.Bgp().SetRouterId(isissession.ATETrafficAttrs.IPv4)

	ipv4 := ts.ATEIntf2.Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	bgp4Peer := devBGP.Ipv4Interfaces().Add().SetIpv4Name(ipv4.Name()).Peers().Add().SetName(ts.ATEIntf2.Name() + ".BGP4.peer")
	bgp4Peer.SetPeerAddress(isissession.DUTTrafficAttrs.IPv4).SetAsNumber(ateAS).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)

	ipv6 := ts.ATEIntf2.Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	bgp6Peer := devBGP.Ipv6Interfaces().Add().SetIpv6Name(ipv6.Name()).Peers().Add().SetName(ts.ATEIntf2.Name() + ".BGP6.peer")
	bgp6Peer.SetPeerAddress(isissession.DUTTrafficAttrs.IPv6).SetAsNumber(ateAS).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)

	// configure emulated IPv4 and IPv6 networks
	netV4 := bgp4Peer.V4Routes().Add().SetName("v4-bgpNet-dev")
	netV4.Addresses().Add().SetAddress(advertisedIPv4.address).SetPrefix(advertisedIPv4.prefix).SetCount(uint32(prefixesCount))

	netV6 := bgp6Peer.V6Routes().Add().SetName("v6-bgpNet-dev")
	netV6.Addresses().Add().SetAddress(advertisedIPv6.address).SetPrefix(advertisedIPv6.prefix).SetCount(uint32(prefixesCount))

	ts.ATE.OTG().PushConfig(t, ts.ATETop)
	ts.ATE.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv4")
	otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv6")
}

func advertisePrefixFromISISPort(ts *isissession.TestSession) {
	netV4 := ts.ATEIntf1.Isis().V4Routes().Add().SetName("netv4").SetLinkMetric(10).SetOriginType(gosnappi.IsisV4RouteRangeOriginType.EXTERNAL)
	netV4.Addresses().Add().SetAddress(advertisedIPv4.address).SetPrefix(advertisedIPv4.prefix).SetCount(uint32(prefixesCount))

	netV6 := ts.ATEIntf1.Isis().V6Routes().Add().SetName("netv6").SetLinkMetric(10).SetOriginType(gosnappi.IsisV6RouteRangeOriginType.EXTERNAL)
	netV6.Addresses().Add().SetAddress(advertisedIPv6.address).SetPrefix(advertisedIPv6.prefix).SetCount(uint32(prefixesCount))
}

// testEBGPVsFloatingStatic implements RT-1.34.5. An eBGP route with
// route-distance 9 must be preferred over a static route with preference 13,
// and the static route must forward traffic while the eBGP session is down.
func testEBGPVsFloatingStatic(t *testing.T, ts *isissession.TestSession) {
	port2Nbrs := []string{isissession.ATETrafficAttrs.IPv4, isissession.ATETrafficAttrs.IPv6}
	port2Peers := otgBGPPeerNames(ts.ATEIntf2)

	t.Log("Configure eBGP session between DUT port-2 and ATE port-2")
	changeProtocolToEBGP(t, ts)

	t.Logf("Configure eBGP route-distance %d on DUT and validate the reported state", ebgpRouteDistance)
	setBGPRouteDistance(t, ts, ebgpRouteDistance, 0)

	t.Logf("Configure static routes for the advertised prefixes with next-hop towards port-1 and preference %d", staticRoutePreference)
	configureStaticRoutes(t, ts)

	t.Log("Disable IS-IS on DUT port-1")
	disableISISOnPort1(t, ts)

	t.Log("Advertise the prefixes from ATE port-2 over eBGP")
	pushATEConfigAndStartProtocols(t, ts)
	awaitOTGPeersEstablished(t, ts, port2Peers)
	awaitDUTNeighborsEstablished(t, ts, port2Nbrs)
	awaitPrefixesReceived(t, ts, port2Nbrs)

	t.Log("Shut down the eBGP session from ATE port-2")
	restorePort2Peers := shutOTGBGPPeers(t, ts, port2Peers)
	awaitDUTNeighborsNotEstablished(t, ts, port2Nbrs)

	t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-1 (static route)")
	verifyTrafficOnPort(t, ts, "port1")

	t.Logf("Wait for %v", ebgpReEnableWait)
	time.Sleep(ebgpReEnableWait)

	t.Log("Enable the eBGP session back from ATE port-2")
	restorePort2Peers()
	awaitOTGPeersEstablished(t, ts, port2Peers)
	awaitDUTNeighborsEstablished(t, ts, port2Nbrs)
	awaitPrefixesReceived(t, ts, port2Nbrs)

	t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-2 (eBGP peer)")
	verifyTrafficOnPort(t, ts, "port2")
}

// testEBGPVsIBGP implements RT-1.34.6. Route-distance is applied only between
// protocols, so BGP best-path selection must still prefer the iBGP path with
// the shorter AS-path over the eBGP path, even though the iBGP route-distance
// (250) is higher than the eBGP route-distance (9). On DUTs with the
// BgpDistancePreemptsBgpBestPath deviation, route-distance is evaluated first
// in BGP best-path selection, so the eBGP path is expected to be preferred and
// the iBGP path is validated as the failover path instead.
func testEBGPVsIBGP(t *testing.T, ts *isissession.TestSession) {
	port1Nbrs := []string{isissession.ATEISISAttrs.IPv4, isissession.ATEISISAttrs.IPv6}
	port2Nbrs := []string{isissession.ATETrafficAttrs.IPv4, isissession.ATETrafficAttrs.IPv6}
	allNbrs := append(append([]string{}, port1Nbrs...), port2Nbrs...)

	t.Log("Remove static route configuration")
	deleteStaticRoutes(t, ts, false)

	t.Log("Keep IS-IS disabled on DUT port-1 so the iBGP path is the only route towards port-1")
	disableISISOnPort1(t, ts)

	t.Log("Configure eBGP session between DUT port-2 and ATE port-2")
	changeProtocolToEBGP(t, ts)

	t.Logf("Configure iBGP session between DUT port-1 and ATE port-1 and advertise the prefixes with AS-path [%d]", ibgpASPathASN)
	configureIBGPOnPort1(t, ts)

	t.Logf("Advertise the prefixes from ATE port-2 over eBGP with AS-path [%d %v]", ateAS, ebgpPrependASNs)
	setEBGPASPath(t, ts)

	t.Logf("Configure eBGP route-distance %d and iBGP route-distance %d on DUT and validate the reported state", ebgpRouteDistance, ibgpRouteDistance)
	setBGPRouteDistance(t, ts, ebgpRouteDistance, ibgpRouteDistance)

	pushATEConfigAndStartProtocols(t, ts)
	awaitOTGPeersEstablished(t, ts, append(otgBGPPeerNames(ts.ATEIntf1), otgBGPPeerNames(ts.ATEIntf2)...))
	awaitDUTNeighborsEstablished(t, ts, allNbrs)
	awaitPrefixesReceived(t, ts, allNbrs)

	if deviations.BgpDistancePreemptsBgpBestPath(ts.DUT) {
		// The DUT evaluates route-distance as the first BGP best-path
		// criterion, so the eBGP path (route-distance 9) is preferred over the
		// iBGP path (route-distance 250) before AS-path length is compared.
		t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-2 (eBGP peer, lower route-distance)")
		verifyTrafficOnPort(t, ts, "port2")

		t.Log("Shut down the eBGP session on port-2")
		shutOTGBGPPeers(t, ts, otgBGPPeerNames(ts.ATEIntf2))
		awaitDUTNeighborsNotEstablished(t, ts, port2Nbrs)

		t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-1 (iBGP peer)")
		verifyTrafficOnPort(t, ts, "port1")
		return
	}

	t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-1 (iBGP peer)")
	verifyTrafficOnPort(t, ts, "port1")

	t.Log("Shut down the iBGP session on port-1")
	shutOTGBGPPeers(t, ts, otgBGPPeerNames(ts.ATEIntf1))
	awaitDUTNeighborsNotEstablished(t, ts, port1Nbrs)

	t.Log("Generate traffic from ATE port-3 and validate it is received on ATE port-2 (eBGP peer)")
	verifyTrafficOnPort(t, ts, "port2")
}

// bgpProtocolPath returns the path to the DUT BGP protocol instance.
func bgpProtocolPath(dut *ondatra.DUTDevice) *netinstbgp.NetworkInstance_Protocol_BgpPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(dut)).Bgp()
}

// bgpInstanceName returns the name of the DUT BGP protocol instance: the
// default_bgp_instance_name deviation when it is set, otherwise bgpName.
// deviations.DefaultBgpInstanceName returns "DEFAULT" when the deviation is not
// set.
func bgpInstanceName(dut *ondatra.DUTDevice) string {
	if name := deviations.DefaultBgpInstanceName(dut); name != "DEFAULT" {
		return name
	}
	return bgpName
}

// cliBGPRouter returns the CLI command that enters the DUT BGP instance
// configuration, for devices that need CLI for BGP route-distance.
func cliBGPRouter(dut *ondatra.DUTDevice) string {
	if name := bgpInstanceName(dut); !strings.EqualFold(name, "DEFAULT") {
		return fmt.Sprintf("router bgp %d instance %s", dutAS, name)
	}
	return fmt.Sprintf("router bgp %d", dutAS)
}

// setBGPRouteDistance configures the BGP external and, when internal is
// non-zero, internal route-distance on the DUT and validates the reported
// state. The configuration is removed on test cleanup.
func setBGPRouteDistance(t *testing.T, ts *isissession.TestSession, external, internal uint8) {
	t.Helper()
	dut := ts.DUT
	afs := []string{"ipv4", "ipv6"}

	if deviations.BgpDistanceOcPathUnsupported(dut) {
		cliInternal := cliDefaultDistance
		if internal != 0 {
			cliInternal = internal
		}
		t.Cleanup(func() {
			for _, af := range afs {
				helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("%s\n address-family %s unicast\n  no distance bgp\n !\n!\n", cliBGPRouter(dut), af))
			}
		})
		for _, af := range afs {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("%s\n address-family %s unicast\n  distance bgp %d %d %d\n !\n!\n", cliBGPRouter(dut), af, external, cliInternal, cliDefaultDistance))
		}
		return
	}

	rd := bgpProtocolPath(dut).Global().DefaultRouteDistance()
	t.Cleanup(func() {
		batch := &gnmi.SetBatch{}
		gnmi.BatchDelete(batch, rd.ExternalRouteDistance().Config())
		if internal != 0 {
			gnmi.BatchDelete(batch, rd.InternalRouteDistance().Config())
		}
		batch.Set(t, dut)
	})
	batch := &gnmi.SetBatch{}
	gnmi.BatchUpdate(batch, rd.ExternalRouteDistance().Config(), external)
	if internal != 0 {
		gnmi.BatchUpdate(batch, rd.InternalRouteDistance().Config(), internal)
	}
	batch.Set(t, dut)

	// Wait for the state to converge, then validate it with a gNMI Subscribe
	// ONCE (gnmi.Get) as specified in the README.
	gnmi.Await(t, dut, rd.ExternalRouteDistance().State(), routeDistanceTimeout, external)
	if got := gnmi.Get(t, dut, rd.ExternalRouteDistance().State()); got != external {
		t.Errorf("external-route-distance state: got %d, want %d", got, external)
	}
	if internal != 0 {
		gnmi.Await(t, dut, rd.InternalRouteDistance().State(), routeDistanceTimeout, internal)
		if got := gnmi.Get(t, dut, rd.InternalRouteDistance().State()); got != internal {
			t.Errorf("internal-route-distance state: got %d, want %d", got, internal)
		}
	}
}

// changeProtocolToEBGP configures the BGP sessions between DUT port-2 and
// ATE port-2 as eBGP.
func changeProtocolToEBGP(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	root := &oc.Root{}
	dni := root.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT))
	dni.SetType(oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE)
	bgp := dni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT)).GetOrCreateBgp()
	bgp.GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv4).SetPeerAs(ateAS)
	bgp.GetOrCreateNeighbor(isissession.ATETrafficAttrs.IPv6).SetPeerAs(ateAS)
	gnmi.Update(t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).Config(), dni)

	bgp4Peer := ts.ATEIntf2.Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]
	bgp4Peer.SetAsNumber(ateAS).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)
	bgp6Peer := ts.ATEIntf2.Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]
	bgp6Peer.SetAsNumber(ateAS).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)
}

// staticRouteCfgs returns the static routes for the advertised prefixes with
// next-hop towards ATE port-1.
func staticRouteCfgs(dut *ondatra.DUTDevice, remove bool) []*cfgplugins.StaticRouteCfg {
	routes := []struct {
		prefix  ipAddr
		nextHop string
	}{
		{prefix: advertisedIPv4, nextHop: isissession.ATEISISAttrs.IPv4},
		{prefix: advertisedIPv6, nextHop: isissession.ATEISISAttrs.IPv6},
	}
	var cfgs []*cfgplugins.StaticRouteCfg
	for _, r := range routes {
		cfgs = append(cfgs, &cfgplugins.StaticRouteCfg{
			NetworkInstance: deviations.DefaultNetworkInstance(dut),
			Prefix:          fmt.Sprintf("%s/%d", r.prefix.address, r.prefix.prefix),
			NextHops: map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{
				staticNextHopIndex: oc.UnionString(r.nextHop),
			},
			Preference:        staticRoutePreference,
			RemoveStaticRoute: remove,
		})
	}
	return cfgs
}

// configureStaticRoutes configures the static routes on the DUT and removes
// them on test cleanup. Once the routes are configured, the cleanup fails the
// test if they cannot be found under the static protocol instance, so a
// protocol name mismatch cannot leave them on the DUT unnoticed.
func configureStaticRoutes(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	configured := false
	t.Cleanup(func() { deleteStaticRoutes(t, ts, configured) })
	batch := &gnmi.SetBatch{}
	for _, cfg := range staticRouteCfgs(ts.DUT, false) {
		if _, err := cfgplugins.NewStaticRouteCfg(batch, cfg, ts.DUT); err != nil {
			t.Fatalf("Failed to build static route config for %s: %v", cfg.Prefix, err)
		}
	}
	batch.Set(t, ts.DUT)
	configured = true
}

// deleteStaticRoutes removes the static routes from the DUT and verifies that
// they are no longer present in the DUT config. If requirePresent is true, the
// test fails when a route is not found under the static protocol instance
// before the delete. Otherwise, absent routes are skipped, so it is safe to call
// when the routes were never configured or were already removed.
func deleteStaticRoutes(t *testing.T, ts *isissession.TestSession, requirePresent bool) {
	t.Helper()
	dut := ts.DUT
	sp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	present := func() map[string]bool {
		got := map[string]bool{}
		proto, ok := gnmi.LookupConfig(t, dut, sp.Config()).Val()
		if !ok {
			return got
		}
		for _, cfg := range staticRouteCfgs(dut, true) {
			if proto.GetStatic(cfg.Prefix) != nil {
				got[cfg.Prefix] = true
			}
		}
		return got
	}

	before := present()
	batch := &gnmi.SetBatch{}
	deleted := 0
	for _, cfg := range staticRouteCfgs(dut, true) {
		if !before[cfg.Prefix] {
			if requirePresent {
				t.Errorf("Static route %s not found under static protocol %q; it cannot be removed", cfg.Prefix, deviations.StaticProtocolName(dut))
			}
			continue
		}
		if _, err := cfgplugins.NewStaticRouteCfg(batch, cfg, dut); err != nil {
			t.Fatalf("Failed to build static route delete for %s: %v", cfg.Prefix, err)
		}
		deleted++
	}
	if deleted == 0 {
		t.Log("No static routes to remove")
		return
	}
	batch.Set(t, dut)
	for prefix := range present() {
		t.Errorf("Static route %s is still present after removal", prefix)
	}
	t.Logf("Removed %d static routes", deleted)
}

// isisPort1IntfID returns the IS-IS interface ID used for DUT port-1 in the
// DUT baseline IS-IS config.
func isisPort1IntfID(ts *isissession.TestSession) string {
	isis := ts.DUTConf.GetNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).GetProtocol(isissession.PTISIS, isissession.ISISName).GetIsis()
	for _, id := range []string{ts.DUTPort1.Name(), ts.DUTPort1.Name() + ".0"} {
		if isis.GetInterface(id) != nil {
			return id
		}
	}
	if deviations.ExplicitInterfaceInDefaultVRF(ts.DUT) || deviations.InterfaceRefInterfaceIDFormat(ts.DUT) {
		return ts.DUTPort1.Name() + ".0"
	}
	return ts.DUTPort1.Name()
}

// disableISISOnPort1 removes DUT port-1 from IS-IS and waits until no IS-IS
// adjacency is up on it. The IS-IS interface is restored on test cleanup.
func disableISISOnPort1(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	intfID := isisPort1IntfID(ts)
	intfPath := isissession.ISISPath(ts.DUT).Interface(intfID)
	baseline := ts.DUTConf.GetNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).GetProtocol(isissession.PTISIS, isissession.ISISName).GetIsis().GetInterface(intfID)
	if baseline == nil {
		t.Fatalf("IS-IS interface %s not found in the DUT baseline config", intfID)
	}

	t.Cleanup(func() {
		t.Logf("Restore IS-IS on DUT port-1 interface %s", intfID)
		gnmi.Replace(t, ts.DUT, intfPath.Config(), baseline)
		if _, err := ts.AwaitAdjacency(); err != nil {
			t.Errorf("IS-IS adjacency not restored on DUT port-1: %v", err)
		}
	})

	gnmi.Delete(t, ts.DUT, intfPath.Config())
	_, ok := gnmi.Watch(t, ts.DUT, intfPath.State(), isisTimeout, func(val *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Interface]) bool {
		intf, present := val.Val()
		if !present {
			return true
		}
		for _, level := range intf.Level {
			for _, adj := range level.Adjacency {
				if adj.GetAdjacencyState() == oc.Isis_IsisInterfaceAdjState_UP {
					return false
				}
			}
		}
		return true
	}).Await(t)
	if !ok {
		t.Fatalf("IS-IS adjacency is still up on DUT port-1 interface %s after %v", intfID, isisTimeout)
	}
}

// configureIBGPOnPort1 configures iBGP sessions between DUT port-1 and ATE
// port-1. ATE port-1 advertises the prefixes with a single ASN in the AS-path.
// The DUT configuration is removed on test cleanup.
func configureIBGPOnPort1(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	dut := ts.DUT
	nbrs := []struct {
		peerGroup string
		afi       oc.E_BgpTypes_AFI_SAFI_TYPE
		addr      string
	}{
		{peerGroup: ibgpPeerGrpNameV4, afi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, addr: isissession.ATEISISAttrs.IPv4},
		{peerGroup: ibgpPeerGrpNameV6, afi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, addr: isissession.ATEISISAttrs.IPv6},
	}

	root := &oc.Root{}
	dni := root.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	dni.SetType(oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE)
	bgp := dni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(ts.DUT)).GetOrCreateBgp()
	for _, n := range nbrs {
		pg := bgp.GetOrCreatePeerGroup(n.peerGroup)
		pg.PeerAs = ygot.Uint32(dutAS)
		pg.PeerGroupName = ygot.String(n.peerGroup)
		pgAfiSafi := pg.GetOrCreateAfiSafi(n.afi)
		pgAfiSafi.Enabled = ygot.Bool(true)
		pgAfiSafi.GetOrCreateApplyPolicy().SetImportPolicy([]string{allowPolicyName})

		nbr := bgp.GetOrCreateNeighbor(n.addr)
		nbr.SetPeerAs(dutAS)
		nbr.PeerGroup = ygot.String(n.peerGroup)
		nbr.GetOrCreateAfiSafi(n.afi).Enabled = ygot.Bool(true)
	}

	t.Cleanup(func() {
		bgpPath := bgpProtocolPath(dut)
		nbrBatch := &gnmi.SetBatch{}
		for _, n := range nbrs {
			gnmi.BatchDelete(nbrBatch, bgpPath.Neighbor(n.addr).Config())
		}
		nbrBatch.Set(t, dut)
		// Some devices keep a deleted neighbor in operational state for a short
		// time and reject removing a peer group that it still references.
		for _, n := range nbrs {
			_, gone := gnmi.Watch(t, dut, bgpPath.Neighbor(n.addr).State(), bgpTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Protocol_Bgp_Neighbor]) bool {
				return !v.IsPresent()
			}).Await(t)
			if !gone {
				t.Logf("DUT BGP neighbor %s is still present in state after %v", n.addr, bgpTimeout)
			}
		}
		pgBatch := &gnmi.SetBatch{}
		for _, n := range nbrs {
			gnmi.BatchDelete(pgBatch, bgpPath.PeerGroup(n.peerGroup).Config())
		}
		pgBatch.Set(t, dut)
	})
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Config(), dni)

	// Configure the ATE port-1 iBGP peers only once, and remove them from the
	// ATE config on cleanup so that later subtests are not affected.
	if len(ts.ATEIntf1.Bgp().Ipv4Interfaces().Items()) > 0 {
		return
	}
	t.Cleanup(func() {
		ts.ATEIntf1.Bgp().Ipv4Interfaces().Clear()
		ts.ATEIntf1.Bgp().Ipv6Interfaces().Clear()
	})
	devBGP := ts.ATEIntf1.Bgp().SetRouterId(isissession.ATEISISAttrs.IPv4)

	ipv4 := ts.ATEIntf1.Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	bgp4Peer := devBGP.Ipv4Interfaces().Add().SetIpv4Name(ipv4.Name()).Peers().Add().SetName(ts.ATEIntf1.Name() + ".BGP4.peer")
	bgp4Peer.SetPeerAddress(isissession.DUTISISAttrs.IPv4).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	netV4 := bgp4Peer.V4Routes().Add().SetName("v4-ibgpNet-dev")
	netV4.Addresses().Add().SetAddress(advertisedIPv4.address).SetPrefix(advertisedIPv4.prefix).SetCount(uint32(prefixesCount))
	// Advertise an explicit LOCAL_PREF equal to the default, so the iBGP and
	// eBGP paths tie on local preference and are compared on AS-path length.
	netV4.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(ibgpLocalPreference)
	setIBGPASPath(netV4.AsPath())

	ipv6 := ts.ATEIntf1.Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	bgp6Peer := devBGP.Ipv6Interfaces().Add().SetIpv6Name(ipv6.Name()).Peers().Add().SetName(ts.ATEIntf1.Name() + ".BGP6.peer")
	bgp6Peer.SetPeerAddress(isissession.DUTISISAttrs.IPv6).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
	netV6 := bgp6Peer.V6Routes().Add().SetName("v6-ibgpNet-dev")
	netV6.Addresses().Add().SetAddress(advertisedIPv6.address).SetPrefix(advertisedIPv6.prefix).SetCount(uint32(prefixesCount))
	netV6.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(ibgpLocalPreference)
	setIBGPASPath(netV6.AsPath())
}

// setIBGPASPath sets a single-ASN AS-path on an iBGP route range. The local
// AS must not be included for iBGP sessions.
func setIBGPASPath(asPath gosnappi.BgpAsPath) {
	asPath.SetAsSetMode(gosnappi.BgpAsPathAsSetMode.DO_NOT_INCLUDE_LOCAL_AS)
	asPath.Segments().Clear()
	asPath.Segments().Add().SetType(gosnappi.BgpAsPathSegmentType.AS_SEQ).SetAsNumbers([]uint32{ibgpASPathASN})
}

// setEBGPASPath sets a six-ASN AS-path (ATE local AS plus ebgpPrependASNs) on
// the eBGP route ranges advertised from ATE port-2. On test cleanup, the
// AS-path segments are cleared and the eBGP AS-set mode INCLUDE_AS_SEQ is
// restored in the ATE config.
func setEBGPASPath(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	var asPaths []gosnappi.BgpAsPath
	for _, r := range ts.ATEIntf2.Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0].V4Routes().Items() {
		asPaths = append(asPaths, r.AsPath())
	}
	for _, r := range ts.ATEIntf2.Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0].V6Routes().Items() {
		asPaths = append(asPaths, r.AsPath())
	}
	t.Cleanup(func() {
		for _, asPath := range asPaths {
			asPath.SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_SEQ)
			asPath.Segments().Clear()
		}
	})
	for _, asPath := range asPaths {
		asPath.SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_SEQ)
		asPath.Segments().Clear()
		asPath.Segments().Add().SetType(gosnappi.BgpAsPathSegmentType.AS_SEQ).SetAsNumbers(ebgpPrependASNs)
	}
}

// pushATEConfigAndStartProtocols recreates the per-port traffic flows, pushes
// the ATE config and starts protocols.
func pushATEConfigAndStartProtocols(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	ts.ATETop.Flows().Clear()
	createPortFlows(ts.ATETop, "port1")
	createPortFlows(ts.ATETop, "port2")
	ts.ATE.OTG().PushConfig(t, ts.ATETop)
	ts.ATE.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv4")
	otgutils.WaitForARP(t, ts.ATE.OTG(), ts.ATETop, "IPv6")
}

// otgBGPPeerNames returns the IPv4 and IPv6 BGP peer names of an ATE device.
func otgBGPPeerNames(dev gosnappi.Device) []string {
	return []string{dev.Name() + ".BGP4.peer", dev.Name() + ".BGP6.peer"}
}

// setOTGBGPPeersState sets the state of the given ATE BGP peers.
func setOTGBGPPeersState(t testing.TB, ts *isissession.TestSession, peerNames []string, state gosnappi.StateProtocolBgpPeersStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Protocol().Bgp().Peers().SetPeerNames(peerNames).SetState(state)
	ts.ATE.OTG().SetControlState(t, cs)
}

// shutOTGBGPPeers brings the given ATE BGP peers down and returns a function
// that brings them back up. The peers are also brought back up on test
// cleanup if the returned function has not been called.
func shutOTGBGPPeers(t *testing.T, ts *isissession.TestSession, peerNames []string) func() {
	t.Helper()
	restored := false
	restore := func() {
		if restored {
			return
		}
		setOTGBGPPeersState(t, ts, peerNames, gosnappi.StateProtocolBgpPeersState.UP)
		restored = true
	}
	t.Cleanup(restore)
	setOTGBGPPeersState(t, ts, peerNames, gosnappi.StateProtocolBgpPeersState.DOWN)
	return restore
}

// awaitDUTNeighborsEstablished waits until the given DUT BGP neighbors are
// established.
func awaitDUTNeighborsEstablished(t *testing.T, ts *isissession.TestSession, nbrs []string) {
	t.Helper()
	for _, nbr := range nbrs {
		gnmi.Await(t, ts.DUT, bgpProtocolPath(ts.DUT).Neighbor(nbr).SessionState().State(), bgpTimeout, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
	}
	t.Logf("DUT BGP neighbors %v are established", nbrs)
}

// awaitDUTNeighborsNotEstablished waits until the given DUT BGP neighbors
// leave the established state.
func awaitDUTNeighborsNotEstablished(t *testing.T, ts *isissession.TestSession, nbrs []string) {
	t.Helper()
	for _, nbr := range nbrs {
		_, ok := gnmi.Watch(t, ts.DUT, bgpProtocolPath(ts.DUT).Neighbor(nbr).SessionState().State(), bgpTimeout, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return !present || state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			t.Fatalf("DUT BGP neighbor %s is still established after %v", nbr, bgpTimeout)
		}
	}
	t.Logf("DUT BGP neighbors %v are not established", nbrs)
}

// awaitPrefixesReceived waits until the given DUT BGP neighbors report at
// least one received prefix. Traffic validation determines the verdict, so a
// timeout is only logged.
func awaitPrefixesReceived(t *testing.T, ts *isissession.TestSession, nbrs []string) {
	t.Helper()
	for _, nbr := range nbrs {
		afi := oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST
		if ip := net.ParseIP(nbr); ip != nil && ip.To4() != nil {
			afi = oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST
		}
		_, ok := gnmi.Watch(t, ts.DUT, bgpProtocolPath(ts.DUT).Neighbor(nbr).AfiSafi(afi).Prefixes().Received().State(), prefixReceivedTimeout, func(val *ygnmi.Value[uint32]) bool {
			received, present := val.Val()
			return present && received >= uint32(prefixesCount)
		}).Await(t)
		if !ok {
			t.Logf("DUT BGP neighbor %s did not report received prefixes within %v", nbr, prefixReceivedTimeout)
		}
	}
}

// awaitOTGISISUp waits until the ATE OTG IS-IS router ("devIsis") brings up
// a fresh Level-2 adjacency and exchanges LSPs after PushConfig, so stale DUT
// IS-IS adjacency and AFT state from a prior subtest is not used.
func awaitOTGISISUp(t *testing.T, ts *isissession.TestSession) {
	t.Helper()
	l2 := gnmi.OTG().IsisRouter("devIsis").Counters().Level2()
	if _, ok := gnmi.Watch(t, ts.ATE.OTG(), l2.State(), isisTimeout, func(v *ygnmi.Value[*otgtelemetry.IsisRouter_Counters_Level2]) bool {
		c, present := v.Val()
		return present && c != nil && c.GetSessionsUp() >= 1 && c.GetInLsp() >= 1 && c.GetOutLsp() >= 1
	}).Await(t); !ok {
		t.Fatalf("OTG IS-IS router devIsis Level-2 did not establish session and exchange LSPs within %v", isisTimeout)
	}
	t.Log("OTG IS-IS router devIsis Level-2 session is up and LSPs exchanged")
}

// awaitOTGPeersEstablished waits until the given ATE BGP peers report the
// established state, so that DUT state from a previous session is not used.
func awaitOTGPeersEstablished(t *testing.T, ts *isissession.TestSession, peerNames []string) {
	t.Helper()
	for _, peer := range peerNames {
		gnmi.Await(t, ts.ATE.OTG(), gnmi.OTG().BgpPeer(peer).SessionState().State(), bgpTimeout, otgtelemetry.BgpPeer_SessionState_ESTABLISHED)
	}
	t.Logf("ATE BGP peers %v are established", peerNames)
}

// otgPortFlowNames returns the names of the IPv4 and IPv6 flows that send
// traffic from ATE port-3 and expect it to be received only on rxPort.
func otgPortFlowNames(rxPort string) []string {
	return []string{"flowV4-" + rxPort, "flowV6-" + rxPort}
}

// createPortFlows adds IPv4 and IPv6 flows from ATE port-3 towards the
// advertised prefixes that expect the traffic to be received only on rxPort.
// Traffic forwarded by the DUT to any other port is reported as flow loss.
func createPortFlows(config gosnappi.Config, rxPort string) {
	names := otgPortFlowNames(rxPort)
	for i, isV6 := range []bool{false, true} {
		flow := config.Flows().Add().SetName(names[i])
		flow.Metrics().SetEnable(true)
		if isV6 {
			flow.TxRx().Device().SetTxNames([]string{"port3.IPv6"}).SetRxNames([]string{rxPort + ".IPv6"})
		} else {
			flow.TxRx().Device().SetTxNames([]string{"port3.IPv4"}).SetRxNames([]string{rxPort + ".IPv4"})
		}
		flow.Size().SetFixed(512)
		flow.Rate().SetPps(100)
		flow.Duration().Continuous()
		flow.Packet().Add().Ethernet().Src().SetValue(atePort3.MAC)
		if isV6 {
			ipHeader := flow.Packet().Add().Ipv6()
			ipHeader.Src().SetValue(atePort3.IPv6)
			ipHeader.Dst().SetValue(advertisedIPv6.address)
		} else {
			ipHeader := flow.Packet().Add().Ipv4()
			ipHeader.Src().SetValue(atePort3.IPv4)
			ipHeader.Dst().SetValue(advertisedIPv4.address)
		}
	}
}

// setOTGFlowsTransmitState starts or stops the given ATE flows.
func setOTGFlowsTransmitState(t *testing.T, ts *isissession.TestSession, flowNames []string, state gosnappi.StateTrafficFlowTransmitStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(state)
	ts.ATE.OTG().SetControlState(t, cs)
}

func verifyRouteNextHopsForPort(t *testing.T, ts *isissession.TestSession, wantPort string) {
	t.Helper()
	var v4NH, v6NH, v6LL string
	switch wantPort {
	case "port1":
		v4NH = isissession.ATEISISAttrs.IPv4
		v6NH = isissession.ATEISISAttrs.IPv6
		v6LL = snhMACToLinkLocal(isissession.ATEISISAttrs.MAC)
	case "port2":
		v4NH = isissession.ATETrafficAttrs.IPv4
		v6NH = isissession.ATETrafficAttrs.IPv6
		v6LL = snhMACToLinkLocal(isissession.ATETrafficAttrs.MAC)
	default:
		t.Fatalf("unexpected wantPort %q (want port1 or port2)", wantPort)
	}
	if v6LL == "" {
		t.Fatalf("failed to derive EUI-64 link-local IPv6 next-hop for %s", wantPort)
	}
	dni := deviations.DefaultNetworkInstance(ts.DUT)
	v4Prefix := fmt.Sprintf("%s/%d", advertisedIPv4.address, advertisedIPv4.prefix)
	v6Prefix := fmt.Sprintf("%s/%d", advertisedIPv6.address, advertisedIPv6.prefix)
	cfgplugins.VerifyRouteNextHops(t, ts.DUT, dni, v4Prefix, cfgplugins.IPv4, []string{v4NH}, cfgplugins.VerifyRoutesOptions{Fatal: true})
	cfgplugins.VerifyRouteNextHops(t, ts.DUT, dni, v6Prefix, cfgplugins.IPv6, []string{v6NH}, cfgplugins.VerifyRoutesOptions{
		Fatal:             true,
		LinkLocalNextHops: map[string]string{v6NH: v6LL},
	})
}

// verifyTrafficOnPort runs only the flows that expect traffic on wantPort and
// verifies that the difference between transmitted and received packets is
// within lossTolerance. Since these flows only count frames received on
// wantPort, traffic forwarded towards any other port shows up as loss. Each
// per-port flow is run once per ATE config push.
func verifyTrafficOnPort(t *testing.T, ts *isissession.TestSession, wantPort string) {
	t.Helper()
	verifyRouteNextHopsForPort(t, ts, wantPort)
	otg := ts.ATE.OTG()
	flows := otgPortFlowNames(wantPort)
	defer func() {
		otgutils.LogFlowMetrics(t, otg, ts.ATETop)
		otgutils.LogPortMetrics(t, otg, ts.ATETop)
	}()

	setOTGFlowsTransmitState(t, ts, flows, gosnappi.StateTrafficFlowTransmitState.START)
	time.Sleep(trafficDuration)
	setOTGFlowsTransmitState(t, ts, flows, gosnappi.StateTrafficFlowTransmitState.STOP)

	for _, flow := range flows {
		txPkts, rxPkts := settledFlowStats(t, ts, flow)
		if txPkts == 0 {
			t.Fatalf("Flow %s did not transmit any packets", flow)
		}
		// Use the absolute difference so that excess (for example, duplicate)
		// received packets are reported as well as lost packets.
		diffPct := math.Abs(float64(txPkts)-float64(rxPkts)) * 100 / float64(txPkts)
		t.Logf("Flow %s: transmitted %d, received on %s %d, difference %.2f%%", flow, txPkts, wantPort, rxPkts, diffPct)
		if diffPct > lossTolerance {
			t.Errorf("Traffic mismatch for flow %s towards %s: transmitted %d, received %d (%.2f%%), want <= %d%%", flow, wantPort, txPkts, rxPkts, diffPct, lossTolerance)
		}
	}
}

// settledFlowStats waits until the flow has stopped transmitting and its
// transmit counter is stable with all transmitted packets received, then
// returns the final transmit and receive packet counters. If the counters do
// not converge (for example, because of real loss), the last reported values
// are returned.
func settledFlowStats(t *testing.T, ts *isissession.TestSession, flow string) (uint64, uint64) {
	t.Helper()
	otg := ts.ATE.OTG()
	flowPath := gnmi.OTG().Flow(flow)
	if _, ok := gnmi.Watch(t, otg, flowPath.Transmit().State(), counterSettleTimeout, func(val *ygnmi.Value[bool]) bool {
		transmitting, present := val.Val()
		return present && !transmitting
	}).Await(t); !ok {
		t.Logf("Flow %s still transmitting after %v", flow, counterSettleTimeout)
	}

	var lastTx uint64
	if _, ok := gnmi.Watch(t, otg, flowPath.Counters().State(), counterSettleTimeout, func(val *ygnmi.Value[*otgtelemetry.Flow_Counters]) bool {
		counters, present := val.Val()
		if !present {
			return false
		}
		tx, rx := counters.GetOutPkts(), counters.GetInPkts()
		settled := tx > 0 && tx == lastTx && rx >= tx
		lastTx = tx
		return settled
	}).Await(t); !ok {
		t.Logf("Flow %s counters did not converge within %v; using the last reported values", flow, counterSettleTimeout)
	}
	counters := gnmi.Get(t, otg, flowPath.Counters().State())
	return counters.GetOutPkts(), counters.GetInPkts()
}

// --- Shared Next-Hop Tests (RT-1.34.7 through RT-1.34.12) ---

const (
	snhPrefixV4Len          = uint32(24)
	snhPrefixV6Len          = uint32(64)
	snhAllowPolicyName      = "ALLOW"
	snhDutAS                = uint32(64500)
	snhAteAS                = uint32(64501)
	snhPeerGrpV4            = "BGP-PEER-GROUP-V4"
	snhPeerGrpV6            = "BGP-PEER-GROUP-V6"
	snhLossTolerance        = float64(1.0)
	snhUnselectedPortMaxPct = float64(5.0)
	snhECMPMinPct           = float64(40.0)
	snhECMPMaxPct           = float64(60.0)
	snhGNMITimeout          = 60 * time.Second
	snhMinTxPkts            = uint64(500)
	snhTrafficTimeout       = 30 * time.Second

	// Pre-configured named OTG flows covering all prefix groups.
	snhFlowSharedV4        = "sharedV4"
	snhFlowSharedV6        = "sharedV6"
	snhFlowEBGPOnlyV4      = "ebgpOnlyV4"
	snhFlowEBGPOnlyV6      = "ebgpOnlyV6"
	snhFlowStaticOnlyV4    = "staticOnlyV4"
	snhFlowStaticOnlyV6    = "staticOnlyV6"
	snhFlowSharedV4Port2   = "sharedV4Port2"
	snhFlowSharedV6Port2   = "sharedV6Port2"
	snhFlowEBGPOnlyV4Port2 = "ebgpOnlyV4Port2"
	snhFlowEBGPOnlyV6Port2 = "ebgpOnlyV6Port2"
)

var (
	snhDutPort1 = &attrs.Attributes{
		Desc:    "DUT to ATE port1 unused link",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhAtePort1 = &attrs.Attributes{
		Name:    "port1",
		Desc:    "ATE to DUT port1 unused link",
		MAC:     "02:11:01:00:00:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhDutPort2 = &attrs.Attributes{
		Desc:    "DUT to ATE port2 primary eBGP link",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhAtePort2 = &attrs.Attributes{
		Name:    "port2",
		Desc:    "ATE to DUT port2 primary eBGP link",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhDutPort3 = &attrs.Attributes{
		Desc:    "DUT to ATE port3 traffic source link",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::9",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhAtePort3 = &attrs.Attributes{
		Name:    "port3",
		Desc:    "ATE to DUT port3 traffic source link",
		MAC:     "02:13:01:00:00:01",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8::a",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhDutPort4 = &attrs.Attributes{
		Desc:    "DUT to ATE port4 secondary eBGP link",
		IPv4:    "192.0.2.13",
		IPv6:    "2001:db8::d",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	snhAtePort4 = &attrs.Attributes{
		Name:    "port4",
		Desc:    "ATE to DUT port4 secondary eBGP link",
		MAC:     "02:14:01:00:00:01",
		IPv4:    "192.0.2.14",
		IPv6:    "2001:db8::e",
		IPv4Len: 30,
		IPv6Len: 126,
	}

	// Shared prefix set (5 IPv4 + 5 IPv6).
	snhSharedV4Prefixes = []snhPrefix{
		{network: "198.51.100.0", host: "198.51.100.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.1.0", host: "198.18.1.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.2.0", host: "198.18.2.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.3.0", host: "198.18.3.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.4.0", host: "198.18.4.1", prefixLen: snhPrefixV4Len},
	}
	snhSharedV6Prefixes = []snhPrefix{
		{network: "2001:db8:64:64::", host: "2001:db8:64:64::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:1::", host: "2001:db8:64:1::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:2::", host: "2001:db8:64:2::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:3::", host: "2001:db8:64:3::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:4::", host: "2001:db8:64:4::1", prefixLen: snhPrefixV6Len},
	}

	// eBGP-only prefix set (3 IPv4 + 3 IPv6).
	snhEBGPOnlyV4Prefixes = []snhPrefix{
		{network: "198.18.5.0", host: "198.18.5.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.6.0", host: "198.18.6.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.7.0", host: "198.18.7.1", prefixLen: snhPrefixV4Len},
	}
	snhEBGPOnlyV6Prefixes = []snhPrefix{
		{network: "2001:db8:64:5::", host: "2001:db8:64:5::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:6::", host: "2001:db8:64:6::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:7::", host: "2001:db8:64:7::1", prefixLen: snhPrefixV6Len},
	}

	// Static-only prefix set (2 IPv4 + 2 IPv6).
	snhStaticOnlyV4Prefixes = []snhPrefix{
		{network: "198.18.8.0", host: "198.18.8.1", prefixLen: snhPrefixV4Len},
		{network: "198.18.9.0", host: "198.18.9.1", prefixLen: snhPrefixV4Len},
	}
	snhStaticOnlyV6Prefixes = []snhPrefix{
		{network: "2001:db8:64:8::", host: "2001:db8:64:8::1", prefixLen: snhPrefixV6Len},
		{network: "2001:db8:64:9::", host: "2001:db8:64:9::1", prefixLen: snhPrefixV6Len},
	}
)

type snhPrefix struct {
	network   string
	host      string
	prefixLen uint32
}

func (p snhPrefix) cidr() string {
	return fmt.Sprintf("%s/%d", p.network, p.prefixLen)
}

type snhRouteRangeSpec struct {
	suffix          string
	prefixes        []snhPrefix
	contiguousCount uint32
}

func snhAllFlowNames() []string {
	return []string{
		snhFlowSharedV4, snhFlowSharedV6,
		snhFlowEBGPOnlyV4, snhFlowEBGPOnlyV6,
		snhFlowStaticOnlyV4, snhFlowStaticOnlyV6,
	}
}

func snhAllV4Prefixes() []snhPrefix {
	out := make([]snhPrefix, 0, len(snhSharedV4Prefixes)+len(snhEBGPOnlyV4Prefixes)+len(snhStaticOnlyV4Prefixes))
	out = append(out, snhSharedV4Prefixes...)
	out = append(out, snhEBGPOnlyV4Prefixes...)
	out = append(out, snhStaticOnlyV4Prefixes...)
	return out
}

func snhAllV6Prefixes() []snhPrefix {
	out := make([]snhPrefix, 0, len(snhSharedV6Prefixes)+len(snhEBGPOnlyV6Prefixes)+len(snhStaticOnlyV6Prefixes))
	out = append(out, snhSharedV6Prefixes...)
	out = append(out, snhEBGPOnlyV6Prefixes...)
	out = append(out, snhStaticOnlyV6Prefixes...)
	return out
}

func snhAllStaticV4() []snhPrefix {
	out := make([]snhPrefix, 0, len(snhSharedV4Prefixes)+len(snhStaticOnlyV4Prefixes))
	out = append(out, snhSharedV4Prefixes...)
	out = append(out, snhStaticOnlyV4Prefixes...)
	return out
}

func snhAllStaticV6() []snhPrefix {
	out := make([]snhPrefix, 0, len(snhSharedV6Prefixes)+len(snhStaticOnlyV6Prefixes))
	out = append(out, snhSharedV6Prefixes...)
	out = append(out, snhStaticOnlyV6Prefixes...)
	return out
}

type snhEnv struct {
	dut           *ondatra.DUTDevice
	dutClient     *ygnmi.Client
	ate           *ondatra.ATEDevice
	ateTop        gosnappi.Config
	ateIntf1      gosnappi.Device
	ateIntf2      gosnappi.Device
	ateIntf3      gosnappi.Device
	ateIntf4      gosnappi.Device
	extRD         uint8
	intRD         uint8
	bgpConfigured bool
	otgPushed     bool
	setupComplete bool
}

// TestAdminDistanceSharedNextHop validates RT-1.34.7 through RT-1.34.12:
// eBGP route preference over floating static routes sharing identical next-hops
// across 2-peer ECMP, default static preference, dynamic preference inversion,
// selective BGP prefix withdrawal, physical link flap, and invalid route-distance rejection.
func TestAdminDistanceSharedNextHop(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	dutClient, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("unable to create gNMI client for %v: %v", dut, err)
	}

	env := &snhEnv{
		dut:       dut,
		dutClient: dutClient,
		ate:       ate,
		ateTop:    gosnappi.NewConfig(),
		extRD:     20,
		intRD:     200,
	}

	env.configureBaselineInterfacesAndFlows(t)
	snhConfigureRoutePolicy(t, dut, snhAllowPolicyName, oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	t.Cleanup(func() {
		env.cleanupAll(t)
	})

	v4SharedNHs := []string{snhAtePort2.IPv4, snhAtePort4.IPv4}
	v6SharedNHs := []string{snhAtePort2.IPv6, snhAtePort4.IPv6}
	allPeers := []string{snhAtePort2.IPv4, snhAtePort2.IPv6, snhAtePort4.IPv4, snhAtePort4.IPv6}

	// RT-1.34.7: eBGP RD 9 vs. static route (preference 13) with shared next-hops (2-peer ECMP on ports 2 & 4).
	t.Run("RT-1.34.7_EBGP_vs_SharedNH_Static_ECMP", func(t *testing.T) {
		t.Log("Step 1: Configuring dual eBGP peers on ports 2 & 4 with multipath (maximum-paths = 2) and external-route-distance = 9")
		env.configureDualEBGPSharedNH(t)
		env.setAndAwaitExternalRouteDistance(t, 9)

		t.Log("Step 2: Configuring floating static routes (preference 13) sharing exact eBGP next-hops on ports 2 & 4")
		snhConfigureStaticRoutesWithPreference(t, dut, snhAllStaticV4(), snhAllStaticV6(), v4SharedNHs, v6SharedNHs, 13)
		snhAwaitStaticRoutesState(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, v4SharedNHs, v6SharedNHs, 13, false)
		snhAwaitStaticRoutesState(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13, true)

		t.Log("Step 3: Validating steady-state AFT ownership (Shared=BGP, eBGP-Only=BGP, Static-Only=STATIC) and 2-way ECMP")
		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhEBGPOnlyV4Prefixes, snhEBGPOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")

		port4Down := false
		port2Down := false
		defer func() {
			if port2Down {
				env.setPort2BGPState(t, true)
			}
			if port4Down {
				env.setPort4BGPState(t, true)
			}
		}()

		t.Log("Step 4: Single-peer eBGP shutdown (port 4 down, port 2 up) — verifying Shared & eBGP-Only stay BGP on port 2 only")
		env.setPort4BGPState(t, false)
		port4Down = true
		snhAwaitBGPSessionState(t, dutClient, dut, []string{snhAtePort4.IPv4, snhAtePort4.IPv6}, false)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, []string{snhAtePort2.IPv4}, []string{snhAtePort2.IPv6})
		snhAwaitAFTOriginAndNextHops(t, dut, snhEBGPOnlyV4Prefixes, snhEBGPOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, []string{snhAtePort2.IPv4}, []string{snhAtePort2.IPv6})
		snhAwaitAFTOriginAndNextHops(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyMixedSingleAndECMP(t, []string{snhFlowSharedV4Port2, snhFlowSharedV6Port2, snhFlowEBGPOnlyV4Port2, snhFlowEBGPOnlyV6Port2}, []string{snhFlowStaticOnlyV4, snhFlowStaticOnlyV6}, "port2", "port4", "port1")

		t.Log("Step 5: Full eBGP shutdown (both port 2 & port 4 down) — verifying Shared failover to STATIC and eBGP-Only withdrawal")
		env.setPort2BGPState(t, false)
		port2Down = true
		snhAwaitBGPSessionState(t, dutClient, dut, []string{snhAtePort2.IPv4, snhAtePort2.IPv6}, false)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTPrefixesAbsent(t, dutClient, dut, snhEBGPOnlyV4Prefixes, snhEBGPOnlyV6Prefixes)
		snhAwaitAFTOriginAndNextHops(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMPAndDropped(t, []string{snhFlowSharedV4, snhFlowSharedV6, snhFlowStaticOnlyV4, snhFlowStaticOnlyV6}, []string{snhFlowEBGPOnlyV4, snhFlowEBGPOnlyV6}, "port2", "port4", "port1")

		t.Log("Step 6: Full eBGP recovery — verifying Shared prefixes revert to BGP and static is not preferred over eBGP")
		env.setPort2BGPState(t, true)
		port2Down = false
		env.setPort4BGPState(t, true)
		port4Down = false
		env.awaitARPForDevices(t, env.ateIntf2, env.ateIntf4)
		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhEBGPOnlyV4Prefixes, snhEBGPOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
		env.setupComplete = true
	})

	// RT-1.34.8: Default static preference vs. eBGP RD 9 (Negative).
	t.Run("RT-1.34.8_DefaultStaticPreference_vs_EBGP_RD_9", func(t *testing.T) {
		if !env.setupComplete {
			t.Skip("Skipping RT-1.34.8 because RT-1.34.7 setup did not complete")
		}
		if deviations.AFTOriginProtocolStaleOnSharedNHPrefChange(dut) {
			t.Skip("Skipping RT-1.34.8 due to AFTOriginProtocolStaleOnSharedNHPrefChange deviation (AFT origin-protocol stays BGP on shared next-hops)")
		}
		restored := false
		defer func() {
			if !restored {
				snhConfigureStaticRoutesWithPreference(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13)
			}
		}()

		t.Log("Deleting explicit static preference leaf on Shared prefixes in a single SetBatch to revert to default static preference")
		snhDeleteStaticPreferencesBatch(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, []string{"0", "1"})
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)

		t.Log("Re-applying static preference = 13 without bouncing BGP and verifying immediate reversion to BGP")
		snhConfigureStaticRoutesWithPreference(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13)
		restored = true
		snhAwaitStaticRoutesState(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
	})

	// RT-1.34.9: Dynamic shared next-hop static preference inversion (13 -> 5 -> 13).
	t.Run("RT-1.34.9_DynamicStaticPreferenceInversion", func(t *testing.T) {
		if !env.setupComplete {
			t.Skip("Skipping RT-1.34.9 because RT-1.34.7 setup did not complete")
		}
		if deviations.AFTOriginProtocolStaleOnSharedNHPrefChange(dut) {
			t.Skip("Skipping RT-1.34.9 due to AFTOriginProtocolStaleOnSharedNHPrefChange deviation (AFT origin-protocol stays BGP on shared next-hops)")
		}
		restored := false
		defer func() {
			if !restored {
				snhConfigureStaticRoutesWithPreference(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13)
			}
		}()

		t.Log("Updating Shared static preference from 13 to 5 and verifying AFT flips BGP -> STATIC")
		snhConfigureStaticRoutesWithPreference(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 5)
		snhAwaitStaticRoutesState(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 5, false)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")

		t.Log("Restoring Shared static preference from 5 to 13 and verifying AFT flips STATIC -> BGP")
		snhConfigureStaticRoutesWithPreference(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13)
		restored = true
		snhAwaitStaticRoutesState(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, v4SharedNHs, v6SharedNHs, 13, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
	})

	// RT-1.34.10: Selective eBGP prefix withdrawal on shared next-hop (session remains ESTABLISHED).
	t.Run("RT-1.34.10_SelectiveBGPPrefixWithdrawal", func(t *testing.T) {
		if !env.setupComplete {
			t.Skip("Skipping RT-1.34.10 because RT-1.34.7 setup did not complete")
		}
		keepV4 := snhSharedV4Prefixes[:2]
		withdrawV4 := snhSharedV4Prefixes[2:]
		keepV6 := snhSharedV6Prefixes[:2]
		withdrawV6 := snhSharedV6Prefixes[2:]
		var withdrawRouteNames []string
		for _, devName := range []string{env.ateIntf2.Name(), env.ateIntf4.Name()} {
			withdrawRouteNames = append(withdrawRouteNames,
				fmt.Sprintf("%s-v4-shared-withdraw", devName),
				fmt.Sprintf("%s-v6-shared-withdraw", devName),
			)
		}

		t.Log("Withdrawing 3 of 5 Shared prefixes via OTG route control while keeping eBGP sessions ESTABLISHED")
		snhSetOTGRoutesState(t, ate, withdrawRouteNames, gosnappi.StateProtocolRouteState.WITHDRAW)
		defer snhSetOTGRoutesState(t, ate, withdrawRouteNames, gosnappi.StateProtocolRouteState.ADVERTISE)

		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, true)
		snhAwaitAFTOriginAndNextHops(t, dut, withdrawV4, withdrawV6, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, keepV4, keepV6, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")

		t.Log("Re-advertising withdrawn Shared prefixes via OTG route control and verifying all 5 revert to BGP")
		snhSetOTGRoutesState(t, ate, withdrawRouteNames, gosnappi.StateProtocolRouteState.ADVERTISE)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
	})

	// RT-1.34.11: Physical link flap on shared next-hop interfaces (Negative).
	t.Run("RT-1.34.11_SharedNH_PhysicalLinkFlap", func(t *testing.T) {
		if !env.setupComplete {
			t.Skip("Skipping RT-1.34.11 because RT-1.34.7 setup did not complete")
		}
		dp2 := dut.Port(t, "port2").Name()
		dp4 := dut.Port(t, "port4").Name()

		t.Log("Administratively disabling DUT ports 2 and 4 and verifying all routes are removed from AFT and traffic is 100% dropped")
		snhSetDUTInterfacesEnabled(t, dut, []string{dp2, dp4}, false)
		defer snhSetDUTInterfacesEnabled(t, dut, []string{dp2, dp4}, true)

		snhAwaitDUTInterfacesOperStatus(t, dut, []string{dp2, dp4}, oc.Interface_OperStatus_DOWN)
		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, false)
		snhAwaitAFTPrefixesAbsent(t, dutClient, dut, snhAllV4Prefixes(), snhAllV6Prefixes())
		env.runAndVerifyDropped(t, snhAllFlowNames())

		t.Log("Re-enabling DUT ports 2 and 4 and verifying eBGP preempts static routes on recovery")
		snhSetDUTInterfacesEnabled(t, dut, []string{dp2, dp4}, true)
		snhAwaitDUTInterfacesOperStatus(t, dut, []string{dp2, dp4}, oc.Interface_OperStatus_UP)
		env.awaitARPForDevices(t, env.ateIntf2, env.ateIntf4)
		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhEBGPOnlyV4Prefixes, snhEBGPOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		snhAwaitAFTOriginAndNextHops(t, dut, snhStaticOnlyV4Prefixes, snhStaticOnlyV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
	})

	// RT-1.34.12: Invalid route-distance configuration rejection (Negative).
	t.Run("RT-1.34.12_InvalidRouteDistanceRejection", func(t *testing.T) {
		if !env.setupComplete {
			t.Skip("Skipping RT-1.34.12 because RT-1.34.7 setup did not complete")
		}
		if deviations.BgpDistanceOcPathUnsupported(dut) {
			t.Skip("Skipping OC invalid route-distance rejection check due to BgpDistanceOcPathUnsupported deviation")
		}
		bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(dut)).Bgp()
		t.Log("Attempting gNMI Set Replace with invalid external-route-distance = 0")
		if _, err := ygnmi.Replace(t.Context(), dutClient, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().Config(), uint8(0)); err == nil {
			t.Errorf("ygnmi.Replace(external-route-distance=0) unexpectedly succeeded; want gNMI error")
			env.setAndAwaitExternalRouteDistance(t, 9)
		} else {
			t.Logf("DUT properly rejected invalid external-route-distance=0: %v", err)
		}

		gnmi.Await(t, dut, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().State(), snhGNMITimeout, uint8(9))
		snhAwaitBGPSessionState(t, dutClient, dut, allPeers, true)
		snhAwaitAFTOriginAndNextHops(t, dut, snhSharedV4Prefixes, snhSharedV6Prefixes, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, v4SharedNHs, v6SharedNHs)
		env.runAndVerifyECMP(t, snhAllFlowNames(), "port2", "port4", "port1")
	})
}

func (env *snhEnv) configureBaselineInterfacesAndFlows(t *testing.T) {
	t.Helper()
	dut := env.dut
	ate := env.ate
	ni := deviations.DefaultNetworkInstance(dut)

	portSpecs := []struct {
		name    string
		dutAttr *attrs.Attributes
		ateAttr *attrs.Attributes
		ateDev  *gosnappi.Device
	}{
		{name: "port1", dutAttr: snhDutPort1, ateAttr: snhAtePort1, ateDev: &env.ateIntf1},
		{name: "port2", dutAttr: snhDutPort2, ateAttr: snhAtePort2, ateDev: &env.ateIntf2},
		{name: "port3", dutAttr: snhDutPort3, ateAttr: snhAtePort3, ateDev: &env.ateIntf3},
		{name: "port4", dutAttr: snhDutPort4, ateAttr: snhAtePort4, ateDev: &env.ateIntf4},
	}

	root := &oc.Root{}
	dutIntfNames := make([]string, 0, len(portSpecs))
	for _, ps := range portSpecs {
		dp := dut.Port(t, ps.name)
		dutIntfNames = append(dutIntfNames, dp.Name())
		intf := root.GetOrCreateInterface(dp.Name())
		if deviations.FrBreakoutFix(dut) && dp.PMD() == ondatra.PMD100GBASEFR {
			intf.GetOrCreateEthernet().SetAutoNegotiate(false)
			intf.GetOrCreateEthernet().SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
			intf.GetOrCreateEthernet().SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
		}
		ps.dutAttr.ConfigOCInterface(intf, dut)
		gnmi.Replace(t, dut, gnmi.OC().Interface(dp.Name()).Config(), intf)
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, dp.Name(), ni, 0)
		}
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, dp)
		}

		ap := ate.Port(t, ps.name)
		*ps.ateDev = ps.ateAttr.AddToOTG(env.ateTop, ap, ps.dutAttr)
	}
	snhAwaitDUTInterfacesOperStatus(t, dut, dutIntfNames, oc.Interface_OperStatus_UP)

	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(ni).Config(), &oc.NetworkInstance{
		Name: ygot.String(ni),
		Type: oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE,
	})

	env.configureAllTrafficFlows()
}

func (env *snhEnv) cleanupAll(t *testing.T) {
	t.Helper()
	t.Log("Cleanup: stopping OTG traffic/protocols and reverting DUT interface, static, BGP, policy, and CLI config")

	// Always run OC DUT restoration even if OTG teardown or CLI cleanup aborts early.
	// Run interface restore, static-route deletes, BGP delete, and policy delete as
	// separate bounded commits so a missing path or policy-reference error cannot
	// roll back the remaining cleanup steps, while avoiding slow per-prefix commits.
	defer func() {
		ni := deviations.DefaultNetworkInstance(env.dut)
		// t.Context() is already canceled during t.Cleanup(); use fresh bounded contexts.
		runStep := func(desc string, fn func(context.Context) error) {
			ctx, cancel := context.WithTimeout(context.Background(), snhGNMITimeout)
			defer cancel()
			if err := fn(ctx); err != nil {
				t.Logf("Cleanup: %s returned: %v", desc, err)
			}
		}

		runStep("restoring interfaces port2/port4 enabled state", func(ctx context.Context) error {
			sb := &ygnmi.SetBatch{}
			for _, p := range []string{"port2", "port4"} {
				ygnmi.BatchUpdate(sb, gnmi.OC().Interface(env.dut.Port(t, p).Name()).Enabled().Config(), true)
			}
			_, err := sb.Set(ctx, env.dutClient)
			return err
		})
		runStep("deleting static routes", func(ctx context.Context) error {
			sp := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(env.dut))
			sb := &ygnmi.SetBatch{}
			for _, p := range append(snhAllStaticV4(), snhAllStaticV6()...) {
				ygnmi.BatchDelete(sb, sp.Static(p.cidr()).Config())
			}
			_, err := sb.Set(ctx, env.dutClient)
			return err
		})
		if env.bgpConfigured {
			runStep("deleting BGP protocol", func(ctx context.Context) error {
				_, err := ygnmi.Delete(ctx, env.dutClient, gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(env.dut)).Config())
				return err
			})
		}
		runStep("deleting routing policy "+snhAllowPolicyName, func(ctx context.Context) error {
			_, err := ygnmi.Delete(ctx, env.dutClient, gnmi.OC().RoutingPolicy().PolicyDefinition(snhAllowPolicyName).Config())
			return err
		})
	}()

	if env.otgPushed {
		env.ate.OTG().StopTraffic(t)
		env.ate.OTG().StopProtocols(t)
	}

	if env.bgpConfigured && deviations.BgpDistanceOcPathUnsupported(env.dut) {
		for _, af := range []string{"ipv4", "ipv6"} {
			helpers.GnmiCLIConfig(t, env.dut, fmt.Sprintf("%s\n address-family %s unicast\n  no distance bgp\n !\n!\n", snhCLIBGPRouter(env.dut), af))
		}
	}
}

func snhCLIBGPRouter(dut *ondatra.DUTDevice) string {
	if name := bgpInstanceName(dut); !strings.EqualFold(name, "DEFAULT") {
		return fmt.Sprintf("router bgp %d instance %s", snhDutAS, name)
	}
	return fmt.Sprintf("router bgp %d", snhDutAS)
}

func snhSetDUTInterfacesEnabled(t *testing.T, dut *ondatra.DUTDevice, intfNames []string, enabled bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, name := range intfNames {
		gnmi.BatchUpdate(b, gnmi.OC().Interface(name).Enabled().Config(), enabled)
	}
	b.Set(t, dut)
}

func snhAwaitDUTInterfacesOperStatus(t *testing.T, dut *ondatra.DUTDevice, intfNames []string, want oc.E_Interface_OperStatus) {
	t.Helper()
	batch := gnmi.OCBatch()
	for _, name := range intfNames {
		batch.AddPaths(gnmi.OC().Interface(name).OperStatus())
	}
	if _, ok := gnmi.Watch(t, dut, batch.State(), snhGNMITimeout, func(val *ygnmi.Value[*oc.Root]) bool {
		root, present := val.Val()
		if !present || root == nil {
			return false
		}
		for _, name := range intfNames {
			intf := root.GetInterface(name)
			if intf == nil || intf.GetOperStatus() != want {
				return false
			}
		}
		return true
	}).Await(t); !ok {
		t.Fatalf("DUT interfaces %v did not reach oper-status %v within %v", intfNames, want, snhGNMITimeout)
	}
}

func snhConfigureRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, name string, pr oc.E_RoutingPolicy_PolicyResultType) {
	t.Helper()
	d := &oc.Root{}
	rp := d.GetOrCreateRoutingPolicy()
	pd := rp.GetOrCreatePolicyDefinition(name)
	st, err := pd.AppendNewStatement("id-1")
	if err != nil {
		t.Fatalf("AppendNewStatement(%q) failed: %v", name, err)
	}
	st.GetOrCreateActions().PolicyResult = pr
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(name).Config(), pd)
}

func (env *snhEnv) setAndAwaitExternalRouteDistance(t *testing.T, rd uint8) {
	t.Helper()
	env.extRD = rd
	if deviations.BgpDistanceOcPathUnsupported(env.dut) {
		for _, af := range []string{"ipv4", "ipv6"} {
			helpers.GnmiCLIConfig(t, env.dut, fmt.Sprintf("%s\n address-family %s unicast\n  distance bgp %d %d 200\n !\n!\n", snhCLIBGPRouter(env.dut), af, env.extRD, env.intRD))
		}
		return
	}
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(env.dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(env.dut)).Bgp()
	gnmi.Update(t, env.dut, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().Config(), rd)
	gnmi.Await(t, env.dut, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().State(), snhGNMITimeout, rd)
}

func snhBuildPeerGroupPolicy(dut *ondatra.DUTDevice, bgp *oc.NetworkInstance_Protocol_Bgp, pgName string, afi oc.E_BgpTypes_AFI_SAFI_TYPE) {
	pg := bgp.GetOrCreatePeerGroup(pgName)
	pg.PeerGroupName = ygot.String(pgName)
	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		rpl := pg.GetOrCreateApplyPolicy()
		rpl.SetImportPolicy([]string{snhAllowPolicyName})
		rpl.SetExportPolicy([]string{snhAllowPolicyName})
		return
	}
	pgAF := pg.GetOrCreateAfiSafi(afi)
	pgAF.Enabled = ygot.Bool(true)
	rpl := pgAF.GetOrCreateApplyPolicy()
	rpl.SetImportPolicy([]string{snhAllowPolicyName})
	rpl.SetExportPolicy([]string{snhAllowPolicyName})
}

func (env *snhEnv) configureDualEBGPSharedNH(t *testing.T) {
	t.Helper()
	niName := deviations.DefaultNetworkInstance(env.dut)

	root := &oc.Root{}
	dni := root.GetOrCreateNetworkInstance(niName)
	dni.SetType(oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE)
	bgpP := dni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(env.dut))
	bgpP.SetEnabled(true)
	bgp := bgpP.GetOrCreateBgp()

	g := bgp.GetOrCreateGlobal()
	g.SetAs(snhDutAS)
	g.SetRouterId(snhDutPort2.IPv4)
	af4 := g.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	af4.Enabled = ygot.Bool(true)
	af6 := g.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	af6.Enabled = ygot.Bool(true)

	snhBuildPeerGroupPolicy(env.dut, bgp, snhPeerGrpV4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	snhBuildPeerGroupPolicy(env.dut, bgp, snhPeerGrpV6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)

	if deviations.MultipathUnsupportedNeighborOrAfisafi(env.dut) {
		bgp.GetOrCreatePeerGroup(snhPeerGrpV4).GetOrCreateUseMultiplePaths().SetEnabled(true)
		bgp.GetOrCreatePeerGroup(snhPeerGrpV6).GetOrCreateUseMultiplePaths().SetEnabled(true)
	} else {
		af4.GetOrCreateUseMultiplePaths().GetOrCreateEbgp().SetMaximumPaths(2)
		af6.GetOrCreateUseMultiplePaths().GetOrCreateEbgp().SetMaximumPaths(2)
		if !deviations.BgpMultipathPathsUnderPeerGroupUnsupported(env.dut) {
			bgp.GetOrCreatePeerGroup(snhPeerGrpV4).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateUseMultiplePaths().SetEnabled(true)
			bgp.GetOrCreatePeerGroup(snhPeerGrpV6).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).GetOrCreateUseMultiplePaths().SetEnabled(true)
		}
	}

	for _, nbr := range []struct {
		v4 string
		v6 string
	}{
		{v4: snhAtePort2.IPv4, v6: snhAtePort2.IPv6},
		{v4: snhAtePort4.IPv4, v6: snhAtePort4.IPv6},
	} {
		nV4 := bgp.GetOrCreateNeighbor(nbr.v4)
		nV4.SetPeerAs(snhAteAS)
		nV4.SetPeerGroup(snhPeerGrpV4)
		nV4.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)

		nV6 := bgp.GetOrCreateNeighbor(nbr.v6)
		nV6.SetPeerAs(snhAteAS)
		nV6.SetPeerGroup(snhPeerGrpV6)
		nV6.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)
	}
	gnmi.Replace(t, env.dut, gnmi.OC().NetworkInstance(niName).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(env.dut)).Config(), bgpP)
	env.bgpConfigured = true

	// Split shared prefixes into keep (first 2) and withdrawable (last 3 contiguous prefixes)
	// using a single contiguous address block on shared-withdraw so OTG SetControlState(WITHDRAW)
	// withdraws/re-advertises all 3 prefixes atomically without bouncing BGP sessions.
	v4Ranges := []snhRouteRangeSpec{
		{suffix: "shared-keep", prefixes: snhSharedV4Prefixes[:2]},
		{suffix: "shared-withdraw", prefixes: snhSharedV4Prefixes[2:3], contiguousCount: uint32(len(snhSharedV4Prefixes[2:]))},
		{suffix: "ebgp-only", prefixes: snhEBGPOnlyV4Prefixes},
	}
	v6Ranges := []snhRouteRangeSpec{
		{suffix: "shared-keep", prefixes: snhSharedV6Prefixes[:2]},
		{suffix: "shared-withdraw", prefixes: snhSharedV6Prefixes[2:3], contiguousCount: uint32(len(snhSharedV6Prefixes[2:]))},
		{suffix: "ebgp-only", prefixes: snhEBGPOnlyV6Prefixes},
	}

	snhConfigureOTGEBGPPeer(env.ateIntf2, snhAtePort2.IPv4, snhDutPort2.IPv4, snhDutPort2.IPv6, snhAteAS, v4Ranges, v6Ranges)
	snhConfigureOTGEBGPPeer(env.ateIntf4, snhAtePort4.IPv4, snhDutPort4.IPv4, snhDutPort4.IPv6, snhAteAS, v4Ranges, v6Ranges)
	env.pushAndStartOTG(t)
}

func (env *snhEnv) setPort2BGPState(t *testing.T, up bool) {
	t.Helper()
	snhSetOTGBGPPeersState(t, env.ate, []string{env.ateIntf2.Name() + ".BGP4.peer", env.ateIntf2.Name() + ".BGP6.peer"}, up)
}

func (env *snhEnv) setPort4BGPState(t *testing.T, up bool) {
	t.Helper()
	snhSetOTGBGPPeersState(t, env.ate, []string{env.ateIntf4.Name() + ".BGP4.peer", env.ateIntf4.Name() + ".BGP6.peer"}, up)
}

func snhSetOTGBGPPeersState(t *testing.T, ate *ondatra.ATEDevice, peerNames []string, up bool) {
	t.Helper()
	cs := gosnappi.NewControlState()
	if up {
		cs.Protocol().Bgp().Peers().SetPeerNames(peerNames).SetState(gosnappi.StateProtocolBgpPeersState.UP)
	} else {
		cs.Protocol().Bgp().Peers().SetPeerNames(peerNames).SetState(gosnappi.StateProtocolBgpPeersState.DOWN)
	}
	ate.OTG().SetControlState(t, cs)
}

func snhSetOTGRoutesState(t *testing.T, ate *ondatra.ATEDevice, routeNames []string, state gosnappi.StateProtocolRouteStateEnum) {
	t.Helper()
	for _, name := range routeNames {
		cs := gosnappi.NewControlState()
		cs.Protocol().Route().SetNames([]string{name}).SetState(state)
		ate.OTG().SetControlState(t, cs)
	}
}

func snhConfigureOTGEBGPPeer(dev gosnappi.Device, routerID, dutV4, dutV6 string, peerAS uint32, v4Ranges, v6Ranges []snhRouteRangeSpec) {
	devBGP := dev.Bgp().SetRouterId(routerID)
	devBGP.Ipv4Interfaces().Clear()
	devBGP.Ipv6Interfaces().Clear()

	ipv4 := dev.Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	bgp4Peer := devBGP.Ipv4Interfaces().Add().SetIpv4Name(ipv4.Name()).Peers().Add().SetName(dev.Name() + ".BGP4.peer")
	bgp4Peer.SetPeerAddress(dutV4).SetAsNumber(peerAS).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)
	for _, spec := range v4Ranges {
		r := bgp4Peer.V4Routes().Add().SetName(fmt.Sprintf("%s-v4-%s", dev.Name(), spec.suffix))
		if spec.contiguousCount > 0 {
			p := spec.prefixes[0]
			r.Addresses().Add().SetAddress(p.network).SetPrefix(p.prefixLen).SetCount(spec.contiguousCount).SetStep(1)
		} else {
			for _, p := range spec.prefixes {
				r.Addresses().Add().SetAddress(p.network).SetPrefix(p.prefixLen).SetCount(1)
			}
		}
	}

	ipv6 := dev.Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	bgp6Peer := devBGP.Ipv6Interfaces().Add().SetIpv6Name(ipv6.Name()).Peers().Add().SetName(dev.Name() + ".BGP6.peer")
	bgp6Peer.SetPeerAddress(dutV6).SetAsNumber(peerAS).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)
	for _, spec := range v6Ranges {
		r := bgp6Peer.V6Routes().Add().SetName(fmt.Sprintf("%s-v6-%s", dev.Name(), spec.suffix))
		if spec.contiguousCount > 0 {
			p := spec.prefixes[0]
			r.Addresses().Add().SetAddress(p.network).SetPrefix(p.prefixLen).SetCount(spec.contiguousCount).SetStep(1)
		} else {
			for _, p := range spec.prefixes {
				r.Addresses().Add().SetAddress(p.network).SetPrefix(p.prefixLen).SetCount(1)
			}
		}
	}
}

func (env *snhEnv) pushAndStartOTG(t *testing.T) {
	t.Helper()
	env.ate.OTG().PushConfig(t, env.ateTop)
	env.otgPushed = true
	env.ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, env.ate.OTG(), env.ateTop, "IPv4")
	otgutils.WaitForARP(t, env.ate.OTG(), env.ateTop, "IPv6")
}

// awaitARPForDevices waits for IPv4 ARP and IPv6 ND resolution on the specified
// OTG devices (e.g. active ports 2 and 4) without failing if an unused link's
// neighbor entry (such as port1) has aged out.
func (env *snhEnv) awaitARPForDevices(t *testing.T, devs ...gosnappi.Device) {
	t.Helper()
	otg := env.ate.OTG()
	for _, d := range devs {
		eth := d.Ethernets().Items()[0]
		if got, ok := gnmi.WatchAll(t, otg, gnmi.OTG().Interface(eth.Name()).Ipv4NeighborAny().LinkLayerAddress().State(), 2*time.Minute, func(val *ygnmi.Value[string]) bool {
			return val.IsPresent()
		}).Await(t); !ok {
			t.Fatalf("Did not receive OTG IPv4 Neighbor entry for interface %s, last got: %v", eth.Name(), got)
		}
		if got, ok := gnmi.WatchAll(t, otg, gnmi.OTG().Interface(eth.Name()).Ipv6NeighborAny().LinkLayerAddress().State(), 2*time.Minute, func(val *ygnmi.Value[string]) bool {
			return val.IsPresent()
		}).Await(t); !ok {
			t.Fatalf("Did not receive OTG IPv6 Neighbor entry for interface %s, last got: %v", eth.Name(), got)
		}
	}
}

func snhConfigureStaticRoutesWithPreference(t *testing.T, dut *ondatra.DUTDevice, v4Pfxs, v6Pfxs []snhPrefix, v4NHs, v6NHs []string, pref uint32) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	staticName := deviations.StaticProtocolName(dut)
	sp := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)
	b := &gnmi.SetBatch{}

	protoHeader := &oc.NetworkInstance_Protocol{
		Identifier: oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		Name:       ygot.String(staticName),
		Enabled:    ygot.Bool(true),
	}
	gnmi.BatchUpdate(b, sp.Config(), protoHeader)

	addGroup := func(pfxs []snhPrefix, nhs []string) {
		for _, p := range pfxs {
			s := &oc.NetworkInstance_Protocol_Static{
				Prefix: ygot.String(p.cidr()),
			}
			for i, nhAddr := range nhs {
				idx := fmt.Sprintf("%d", i)
				nh := s.GetOrCreateNextHop(idx)
				nh.SetIndex(idx)
				nh.NextHop = oc.UnionString(nhAddr)
				if deviations.SetMetricAsPreference(dut) {
					nh.SetMetric(pref)
				} else {
					nh.SetPreference(pref)
				}
			}
			gnmi.BatchReplace(b, sp.Static(p.cidr()).Config(), s)
		}
	}

	addGroup(v4Pfxs, v4NHs)
	addGroup(v6Pfxs, v6NHs)
	b.Set(t, dut)
}

func snhDeleteStaticPreferencesBatch(t *testing.T, dut *ondatra.DUTDevice, v4Pfxs, v6Pfxs []snhPrefix, indexes []string) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	sp := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	b := &gnmi.SetBatch{}
	for _, p := range append(append([]snhPrefix{}, v4Pfxs...), v6Pfxs...) {
		for _, idx := range indexes {
			if deviations.SetMetricAsPreference(dut) {
				gnmi.BatchDelete(b, sp.Static(p.cidr()).NextHop(idx).Metric().Config())
			} else {
				gnmi.BatchDelete(b, sp.Static(p.cidr()).NextHop(idx).Preference().Config())
			}
		}
	}
	b.Set(t, dut)
}

func snhAwaitStaticRoutesState(t *testing.T, dut *ondatra.DUTDevice, v4Pfxs, v6Pfxs []snhPrefix, v4NHs, v6NHs []string, wantPref uint32, lowPriority bool) {
	t.Helper()
	if deviations.SetMetricAsPreference(dut) || (lowPriority && deviations.TelemetryNotSupportedForLowPriorityNh(dut)) {
		return
	}
	ni := deviations.DefaultNetworkInstance(dut)
	staticName := deviations.StaticProtocolName(dut)
	sp := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)

	batch := gnmi.OCBatch()
	for _, p := range v4Pfxs {
		batch.AddPaths(sp.Static(p.cidr()))
	}
	for _, p := range v6Pfxs {
		batch.AddPaths(sp.Static(p.cidr()))
	}

	staticMatches := func(st *oc.NetworkInstance_Protocol_Static, wantNHs []string) bool {
		if len(st.NextHop) != len(wantNHs) {
			return false
		}
		got := make(map[string]uint32, len(st.NextHop))
		for _, nh := range st.NextHop {
			if nh == nil {
				return false
			}
			nhAddr, ok := nh.GetNextHop().(oc.UnionString)
			if !ok {
				return false
			}
			got[string(nhAddr)] = nh.GetPreference()
		}
		for _, wantNH := range wantNHs {
			pref, ok := got[wantNH]
			if !ok || pref != wantPref {
				return false
			}
		}
		return true
	}

	groupReady := func(proto *oc.NetworkInstance_Protocol, pfxs []snhPrefix, wantNHs []string) bool {
		for _, p := range pfxs {
			st := proto.GetStatic(p.cidr())
			if st == nil || st.GetPrefix() != p.cidr() || !staticMatches(st, wantNHs) {
				return false
			}
		}
		return true
	}

	var lastRoot *oc.Root
	_, ok := gnmi.Watch(t, dut, batch.State(), snhGNMITimeout, func(val *ygnmi.Value[*oc.Root]) bool {
		root, present := val.Val()
		if !present || root == nil {
			return false
		}
		lastRoot = root
		niObj := root.GetNetworkInstance(ni)
		if niObj == nil {
			return false
		}
		proto := niObj.GetProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)
		if proto == nil {
			return false
		}
		return groupReady(proto, v4Pfxs, v4NHs) && groupReady(proto, v6Pfxs, v6NHs)
	}).Await(t)
	if ok {
		return
	}

	var proto *oc.NetworkInstance_Protocol
	if lastRoot != nil && lastRoot.GetNetworkInstance(ni) != nil {
		proto = lastRoot.GetNetworkInstance(ni).GetProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)
	}
	reported := false
	reportGroup := func(pfxs []snhPrefix, wantNHs []string) {
		for _, p := range pfxs {
			if proto == nil || proto.GetStatic(p.cidr()) == nil {
				t.Errorf("static route %s missing in state; want next-hops=%v preference=%d", p.cidr(), wantNHs, wantPref)
				reported = true
				continue
			}
			st := proto.GetStatic(p.cidr())
			if st.GetPrefix() != p.cidr() {
				t.Errorf("static route %s prefix state mismatch: got %q, want %q", p.cidr(), st.GetPrefix(), p.cidr())
				reported = true
			}
			if !staticMatches(st, wantNHs) {
				got := make(map[string]string, len(st.NextHop))
				for idx, nh := range st.NextHop {
					if nh != nil {
						got[idx] = fmt.Sprintf("(%v, pref=%d)", nh.GetNextHop(), nh.GetPreference())
					}
				}
				t.Errorf("static route %s next-hops mismatch: got %v, want next-hops=%v pref=%d", p.cidr(), got, wantNHs, wantPref)
				reported = true
			}
		}
	}
	reportGroup(v4Pfxs, v4NHs)
	reportGroup(v6Pfxs, v6NHs)
	if !reported {
		t.Errorf("timed out after %v waiting for static routes state (preference=%d)", snhGNMITimeout, wantPref)
	}
}

func snhAwaitBGPSessionState(t *testing.T, client *ygnmi.Client, dut *ondatra.DUTDevice, neighbors []string, wantEstablished bool) {
	t.Helper()
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpInstanceName(dut)).Bgp()
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, addr := range neighbors {
		addr := addr
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), snhGNMITimeout)
			defer cancel()
			_, err := ygnmi.Watch(ctx, client, bgpPath.Neighbor(addr).SessionState().State(), func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) error {
				state, present := val.Val()
				if !present {
					if !wantEstablished {
						return nil
					}
					return ygnmi.Continue
				}
				if wantEstablished && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED {
					return nil
				}
				if !wantEstablished && state != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
					return nil
				}
				return ygnmi.Continue
			}).Await()
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("BGP neighbor %s session state did not converge (wantEstablished=%v): %w", addr, wantEstablished, err))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		for _, err := range errs {
			t.Error(err)
		}
		t.FailNow()
	}
}

// snhMACToLinkLocal computes the RFC 4291 EUI-64 IPv6 link-local address for macStr.
func snhMACToLinkLocal(macStr string) string {
	hw, err := net.ParseMAC(macStr)
	if err != nil || len(hw) != 6 {
		return ""
	}
	ip := net.IP{
		0xfe, 0x80, 0, 0, 0, 0, 0, 0,
		hw[0] ^ 0x02, hw[1], hw[2], 0xff, 0xfe, hw[3], hw[4], hw[5],
	}
	return ip.String()
}

func snhNormalizeIP(addr string) string {
	if ip := net.ParseIP(addr); ip != nil {
		return ip.String()
	}
	return strings.ToLower(addr)
}

func snhAwaitAFTOriginAndNextHops(t *testing.T, dut *ondatra.DUTDevice, v4Pfxs, v6Pfxs []snhPrefix, wantProto oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE, wantV4NHs, wantV6NHs []string) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	afts := gnmi.OC().NetworkInstance(ni).Afts()

	batch := gnmi.OCBatch()
	for _, p := range v4Pfxs {
		batch.AddPaths(afts.Ipv4Entry(p.cidr()))
	}
	for _, p := range v6Pfxs {
		batch.AddPaths(afts.Ipv6Entry(p.cidr()))
	}
	if len(wantV4NHs) > 0 || len(wantV6NHs) > 0 {
		batch.AddPaths(afts.NextHopGroupAny(), afts.NextHopAny())
	}

	v6GlobalToLinkLocal := map[string]string{
		snhNormalizeIP(snhAtePort2.IPv6): snhMACToLinkLocal(snhAtePort2.MAC),
		snhNormalizeIP(snhAtePort4.IPv6): snhMACToLinkLocal(snhAtePort4.MAC),
	}

	resolveNHs := func(aft *oc.NetworkInstance_Afts, nhgID uint64) map[string]bool {
		gotIPs := make(map[string]bool)
		nhg := aft.GetNextHopGroup(nhgID)
		if nhg == nil {
			return gotIPs
		}
		for idx := range nhg.NextHop {
			if nh := aft.GetNextHop(idx); nh != nil && nh.GetIpAddress() != "" {
				gotIPs[snhNormalizeIP(nh.GetIpAddress())] = true
			}
		}
		return gotIPs
	}

	nhMatches := func(gotIPs map[string]bool, wantNHs []string, allowLinkLocal bool) bool {
		if len(wantNHs) == 0 {
			return true
		}
		if len(gotIPs) != len(wantNHs) {
			return false
		}
		for _, w := range wantNHs {
			nw := snhNormalizeIP(w)
			if gotIPs[nw] {
				continue
			}
			// Directly connected IPv6 BGP peers (RFC 2545) may resolve via the
			// neighbor's exact EUI-64 link-local next-hop.
			if allowLinkLocal {
				if ll := v6GlobalToLinkLocal[nw]; ll != "" && gotIPs[ll] {
					continue
				}
			}
			return false
		}
		return true
	}

	allowV6LinkLocal := wantProto == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP
	var lastRoot *oc.Root
	_, ok := gnmi.Watch(t, dut, batch.State(), snhGNMITimeout, func(val *ygnmi.Value[*oc.Root]) bool {
		root, present := val.Val()
		if !present || root == nil {
			return false
		}
		lastRoot = root
		niObj := root.GetNetworkInstance(ni)
		if niObj == nil || niObj.Afts == nil {
			return false
		}
		aft := niObj.Afts
		for _, p := range v4Pfxs {
			entry := aft.GetIpv4Entry(p.cidr())
			if entry == nil || entry.GetOriginProtocol() != wantProto {
				return false
			}
			if len(wantV4NHs) > 0 && entry.NextHopGroup == nil {
				return false
			}
			if !nhMatches(resolveNHs(aft, entry.GetNextHopGroup()), wantV4NHs, false) {
				return false
			}
		}
		for _, p := range v6Pfxs {
			entry := aft.GetIpv6Entry(p.cidr())
			if entry == nil || entry.GetOriginProtocol() != wantProto {
				return false
			}
			if len(wantV6NHs) > 0 && entry.NextHopGroup == nil {
				return false
			}
			if !nhMatches(resolveNHs(aft, entry.GetNextHopGroup()), wantV6NHs, allowV6LinkLocal) {
				return false
			}
		}
		return true
	}).Await(t)

	if ok {
		return
	}

	var aft *oc.NetworkInstance_Afts
	if lastRoot != nil && lastRoot.GetNetworkInstance(ni) != nil {
		aft = lastRoot.GetNetworkInstance(ni).Afts
	}
	for _, p := range v4Pfxs {
		if aft == nil || aft.GetIpv4Entry(p.cidr()) == nil {
			t.Errorf("IPv4 AFT entry %s missing; want origin-protocol=%v next-hops=%v", p.cidr(), wantProto, wantV4NHs)
			continue
		}
		entry := aft.GetIpv4Entry(p.cidr())
		if len(wantV4NHs) > 0 && entry.NextHopGroup == nil {
			t.Errorf("IPv4 AFT entry %s missing next-hop-group; got origin-protocol=%v, want origin-protocol=%v next-hops=%v", p.cidr(), entry.GetOriginProtocol(), wantProto, wantV4NHs)
			continue
		}
		gotNHs := resolveNHs(aft, entry.GetNextHopGroup())
		if entry.GetOriginProtocol() != wantProto || !nhMatches(gotNHs, wantV4NHs, false) {
			t.Errorf("IPv4 AFT entry %s mismatch: got origin-protocol=%v next-hops=%v, want origin-protocol=%v next-hops=%v", p.cidr(), entry.GetOriginProtocol(), gotNHs, wantProto, wantV4NHs)
		}
	}
	for _, p := range v6Pfxs {
		if aft == nil || aft.GetIpv6Entry(p.cidr()) == nil {
			t.Errorf("IPv6 AFT entry %s missing; want origin-protocol=%v next-hops=%v", p.cidr(), wantProto, wantV6NHs)
			continue
		}
		entry := aft.GetIpv6Entry(p.cidr())
		if len(wantV6NHs) > 0 && entry.NextHopGroup == nil {
			t.Errorf("IPv6 AFT entry %s missing next-hop-group; got origin-protocol=%v, want origin-protocol=%v next-hops=%v", p.cidr(), entry.GetOriginProtocol(), wantProto, wantV6NHs)
			continue
		}
		gotNHs := resolveNHs(aft, entry.GetNextHopGroup())
		if entry.GetOriginProtocol() != wantProto || !nhMatches(gotNHs, wantV6NHs, allowV6LinkLocal) {
			t.Errorf("IPv6 AFT entry %s mismatch: got origin-protocol=%v next-hops=%v, want origin-protocol=%v next-hops=%v", p.cidr(), entry.GetOriginProtocol(), gotNHs, wantProto, wantV6NHs)
		}
	}
}

func snhAwaitAFTPrefixesAbsent(t *testing.T, client *ygnmi.Client, dut *ondatra.DUTDevice, v4Pfxs, v6Pfxs []snhPrefix) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	for _, p := range v4Pfxs {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), snhGNMITimeout)
			defer cancel()
			_, err := ygnmi.Watch(ctx, client, afts.Ipv4Entry(p.cidr()).State(), func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) error {
				if !val.IsPresent() {
					return nil
				}
				return ygnmi.Continue
			}).Await()
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("IPv4 AFT entry %s was not withdrawn: %w", p.cidr(), err))
				mu.Unlock()
			}
		}()
	}
	for _, p := range v6Pfxs {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(t.Context(), snhGNMITimeout)
			defer cancel()
			_, err := ygnmi.Watch(ctx, client, afts.Ipv6Entry(p.cidr()).State(), func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) error {
				if !val.IsPresent() {
					return nil
				}
				return ygnmi.Continue
			}).Await()
			if err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("IPv6 AFT entry %s was not withdrawn: %w", p.cidr(), err))
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		t.Error(err)
	}
}

func (env *snhEnv) configureAllTrafficFlows() {
	env.ateTop.Flows().Clear()
	// Exclude port1 from flow RX targets so any traffic leaking onto unused port1 counts as flow loss.
	rxV4 := []string{env.ateIntf2.Name() + ".IPv4", env.ateIntf4.Name() + ".IPv4"}
	rxV6 := []string{env.ateIntf2.Name() + ".IPv6", env.ateIntf4.Name() + ".IPv6"}
	rxPort2V4 := []string{env.ateIntf2.Name() + ".IPv4"}
	rxPort2V6 := []string{env.ateIntf2.Name() + ".IPv6"}
	env.addTrackedFlow(snhFlowSharedV4, false, snhSharedV4Prefixes, rxV4)
	env.addTrackedFlow(snhFlowSharedV6, true, snhSharedV6Prefixes, rxV6)
	env.addTrackedFlow(snhFlowEBGPOnlyV4, false, snhEBGPOnlyV4Prefixes, rxV4)
	env.addTrackedFlow(snhFlowEBGPOnlyV6, true, snhEBGPOnlyV6Prefixes, rxV6)
	env.addTrackedFlow(snhFlowStaticOnlyV4, false, snhStaticOnlyV4Prefixes, rxV4)
	env.addTrackedFlow(snhFlowStaticOnlyV6, true, snhStaticOnlyV6Prefixes, rxV6)
	// Per-RX-port flows for Step 4 so Static-Only traffic on port4 cannot mask a Shared/eBGP-Only leak.
	env.addTrackedFlow(snhFlowSharedV4Port2, false, snhSharedV4Prefixes, rxPort2V4)
	env.addTrackedFlow(snhFlowSharedV6Port2, true, snhSharedV6Prefixes, rxPort2V6)
	env.addTrackedFlow(snhFlowEBGPOnlyV4Port2, false, snhEBGPOnlyV4Prefixes, rxPort2V4)
	env.addTrackedFlow(snhFlowEBGPOnlyV6Port2, true, snhEBGPOnlyV6Prefixes, rxPort2V6)
}

func (env *snhEnv) addTrackedFlow(name string, isV6 bool, pfxs []snhPrefix, rxNames []string) {
	flow := env.ateTop.Flows().Add().SetName(name)
	flow.Metrics().SetEnable(true)
	if isV6 {
		flow.TxRx().Device().SetTxNames([]string{env.ateIntf3.Name() + ".IPv6"}).SetRxNames(rxNames)
	} else {
		flow.TxRx().Device().SetTxNames([]string{env.ateIntf3.Name() + ".IPv4"}).SetRxNames(rxNames)
	}
	flow.Size().SetFixed(512)
	flow.Rate().SetPps(100)
	flow.Duration().Continuous()

	eth := flow.Packet().Add().Ethernet()
	eth.Src().SetValue(snhAtePort3.MAC)
	dstHosts := make([]string, 0, len(pfxs))
	for _, p := range pfxs {
		dstHosts = append(dstHosts, p.host)
	}
	if isV6 {
		ip6 := flow.Packet().Add().Ipv6()
		ip6.Src().SetValue(snhAtePort3.IPv6)
		ip6.Dst().SetValues(dstHosts)
	} else {
		ip4 := flow.Packet().Add().Ipv4()
		ip4.Src().SetValue(snhAtePort3.IPv4)
		ip4.Dst().SetValues(dstHosts)
	}
	udp := flow.Packet().Add().Udp()
	udp.SrcPort().Increment().SetStart(10000).SetStep(1).SetCount(100)
	udp.DstPort().Increment().SetStart(20000).SetStep(1).SetCount(100)
}

type snhPortCount struct {
	in  uint64
	out uint64
}

func snhSnapshotPortCounts(t *testing.T, ate *ondatra.ATEDevice) map[string]snhPortCount {
	t.Helper()
	ports := []string{"port1", "port2", "port3", "port4"}
	// Query each OTG port individually to avoid multi-path OTGBatch timeouts on some ATEs (e.g. ixia-c).
	res := make(map[string]snhPortCount, len(ports))
	for _, p := range ports {
		portID := ate.Port(t, p).ID()
		val := gnmi.Lookup(t, ate.OTG(), gnmi.OTG().Port(portID).Counters().State())
		c, present := val.Val()
		if !present || c == nil {
			t.Fatalf("OTG port %s (%s) counters missing", p, portID)
		}
		res[p] = snhPortCount{in: c.GetInFrames(), out: c.GetOutFrames()}
	}
	return res
}

type snhFlowCount struct {
	tx uint64
	rx uint64
}

func (env *snhEnv) snapshotFlowCounts(t *testing.T, flowNames []string) map[string]snhFlowCount {
	t.Helper()
	otg := env.ate.OTG()
	// Query each OTG flow individually to avoid multi-path OTGBatch timeouts on some ATEs (e.g. ixia-c).
	res := make(map[string]snhFlowCount, len(flowNames))
	for _, flowName := range flowNames {
		if val := gnmi.Lookup(t, otg, gnmi.OTG().Flow(flowName).Counters().State()); val.IsPresent() {
			if c, _ := val.Val(); c != nil {
				res[flowName] = snhFlowCount{tx: c.GetOutPkts(), rx: c.GetInPkts()}
			}
		}
	}
	return res
}

func (env *snhEnv) runFlowsBurst(t *testing.T, flowNames []string) (map[string]uint64, map[string]snhFlowCount) {
	t.Helper()
	if len(flowNames) == 0 {
		t.Fatal("runFlowsBurst called with no flows")
	}
	otg := env.ate.OTG()
	beforePort := snhSnapshotPortCounts(t, env.ate)
	beforeFlow := env.snapshotFlowCounts(t, flowNames)

	startCS := gosnappi.NewControlState()
	startCS.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(gosnappi.StateTrafficFlowTransmitState.START)
	otg.SetControlState(t, startCS)

	stopped := false
	defer func() {
		if !stopped {
			stopCS := gosnappi.NewControlState()
			stopCS.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
			otg.SetControlState(t, stopCS)
		}
	}()

	leadFlow := flowNames[0]
	beforeLeadTx := beforeFlow[leadFlow].tx
	for _, fn := range flowNames[1:] {
		if beforeFlow[fn].tx > beforeLeadTx {
			leadFlow = fn
			beforeLeadTx = beforeFlow[fn].tx
		}
	}
	seenFlowReset := false
	_, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(leadFlow).Counters().OutPkts().State(), snhTrafficTimeout, func(val *ygnmi.Value[uint64]) bool {
		cur, present := val.Val()
		if !present {
			return false
		}
		if cur < beforeLeadTx {
			seenFlowReset = true
		}
		if seenFlowReset {
			return cur >= snhMinTxPkts
		}
		return cur >= beforeLeadTx+snhMinTxPkts
	}).Await(t)

	stopCS := gosnappi.NewControlState()
	stopCS.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
	otg.SetControlState(t, stopCS)
	stopped = true

	// Watch each OTG flow individually to avoid multi-path OTGBatch timeouts on some ATEs (e.g. ixia-c).
	for _, flowName := range flowNames {
		if _, stopOK := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Transmit().State(), counterSettleTimeout, func(val *ygnmi.Value[bool]) bool {
			transmitting, present := val.Val()
			return present && !transmitting
		}).Await(t); !stopOK {
			t.Fatalf("Flow %s did not stop transmitting within %v", flowName, counterSettleTimeout)
		}
	}
	if !ok {
		t.Fatalf("Lead flow %s did not reach %d transmitted packets within %v", leadFlow, snhMinTxPkts, snhTrafficTimeout)
	}

	// Wait for each flow's TX/RX counters to settle after stopping so in-flight frames are accounted for.
	for _, flowName := range flowNames {
		var lastTx, lastRx uint64
		var samples int
		if _, settled := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Counters().State(), counterSettleTimeout, func(val *ygnmi.Value[*otgtelemetry.Flow_Counters]) bool {
			c, present := val.Val()
			if !present || c == nil {
				return false
			}
			tx, rx := c.GetOutPkts(), c.GetInPkts()
			if tx == 0 {
				return false
			}
			if samples > 0 && tx == lastTx && rx == lastRx {
				return true
			}
			lastTx, lastRx = tx, rx
			samples++
			return false
		}).Await(t); !settled {
			t.Logf("Flow %s counters did not settle within %v; using last reported values", flowName, counterSettleTimeout)
		}
	}

	otgutils.LogFlowMetrics(t, otg, env.ateTop)
	otgutils.LogPortMetrics(t, otg, env.ateTop)

	afterFlow := env.snapshotFlowCounts(t, flowNames)
	flowReset := seenFlowReset
	if !flowReset {
		for _, flowName := range flowNames {
			af := afterFlow[flowName]
			bf := beforeFlow[flowName]
			if af.tx < bf.tx || af.rx < bf.rx {
				flowReset = true
				break
			}
		}
	}
	flowDelta := make(map[string]snhFlowCount, len(flowNames))
	var sumFlowTx uint64
	for _, flowName := range flowNames {
		af := afterFlow[flowName]
		bf := beforeFlow[flowName]
		if flowReset || af.tx < bf.tx || af.rx < bf.rx {
			flowDelta[flowName] = af
		} else {
			flowDelta[flowName] = snhFlowCount{tx: af.tx - bf.tx, rx: af.rx - bf.rx}
		}
		sumFlowTx += flowDelta[flowName].tx
	}

	afterPort := snhSnapshotPortCounts(t, env.ate)
	// On FlowTransmit(START), some OTG engines reset port counters (including pre-traffic
	// ARP/ND/BGP frames or prior bursts). Detect any counter reset from decreased port
	// counters or from port3 out-frames failing to grow by at least half the burst's TX.
	portReset := false
	for p, after := range afterPort {
		if after.in < beforePort[p].in || after.out < beforePort[p].out {
			portReset = true
			break
		}
	}
	if !portReset && afterPort["port3"].out < beforePort["port3"].out+sumFlowTx/2 {
		portReset = true
	}
	portDelta := make(map[string]uint64, 3)
	for _, p := range []string{"port1", "port2", "port4"} {
		after := afterPort[p].in
		if portReset || after < beforePort[p].in {
			portDelta[p] = after
		} else {
			portDelta[p] = after - beforePort[p].in
		}
	}
	return portDelta, flowDelta
}

func (env *snhEnv) verifyFlowsLowLoss(t *testing.T, flowNames []string, counts map[string]snhFlowCount) uint64 {
	t.Helper()
	var totalTx uint64
	for _, flowName := range flowNames {
		c := counts[flowName]
		if c.tx == 0 {
			t.Fatalf("Flow %s transmitted 0 packets", flowName)
		}
		totalTx += c.tx
		loss := math.Abs(float64(c.tx)-float64(c.rx)) * 100.0 / float64(c.tx)
		if loss > snhLossTolerance {
			t.Errorf("Flow %s packet loss: got %.2f%%, want <= %.2f%% (tx=%d, rx=%d)", flowName, loss, snhLossTolerance, c.tx, c.rx)
		}
	}
	return totalTx
}

func (env *snhEnv) verifyFlowsDropped(t *testing.T, flowNames []string, counts map[string]snhFlowCount) {
	t.Helper()
	for _, flowName := range flowNames {
		c := counts[flowName]
		if c.tx == 0 {
			t.Fatalf("Flow %s transmitted 0 packets", flowName)
		}
		if c.rx != 0 {
			t.Errorf("Flow %s expected 100%% drop (rx=0), got rx=%d (tx=%d)", flowName, c.rx, c.tx)
		}
	}
}

func (env *snhEnv) runAndVerifyECMP(t *testing.T, flowNames []string, portA, portB, zeroPort string) {
	t.Helper()
	portRx, flowCounts := env.runFlowsBurst(t, flowNames)
	totalTx := env.verifyFlowsLowLoss(t, flowNames, flowCounts)
	snhVerifyECMPPortSplit(t, portRx, totalTx, portA, portB, zeroPort)
}

func (env *snhEnv) runAndVerifyECMPAndDropped(t *testing.T, ecmpFlows, dropFlows []string, portA, portB, zeroPort string) {
	t.Helper()
	allFlows := append(append([]string{}, ecmpFlows...), dropFlows...)
	portRx, flowCounts := env.runFlowsBurst(t, allFlows)
	fwdTx := env.verifyFlowsLowLoss(t, ecmpFlows, flowCounts)
	env.verifyFlowsDropped(t, dropFlows, flowCounts)
	snhVerifyECMPPortSplit(t, portRx, fwdTx, portA, portB, zeroPort)
}

func (env *snhEnv) runAndVerifyMixedSingleAndECMP(t *testing.T, singlePortAFlows, ecmpFlows []string, portA, portB, zeroPort string) {
	t.Helper()
	allFlows := append(append([]string{}, singlePortAFlows...), ecmpFlows...)
	portRx, flowCounts := env.runFlowsBurst(t, allFlows)
	singleTx := env.verifyFlowsLowLoss(t, singlePortAFlows, flowCounts)
	ecmpTx := env.verifyFlowsLowLoss(t, ecmpFlows, flowCounts)
	totalTx := singleTx + ecmpTx
	if totalTx == 0 || ecmpTx == 0 {
		t.Fatalf("Transmitted packets invalid (singleTx=%d, ecmpTx=%d)", singleTx, ecmpTx)
	}

	zPct := float64(portRx[zeroPort]) * 100.0 / float64(totalTx)
	if zPct > snhUnselectedPortMaxPct {
		t.Errorf("Unselected egress port %s received %d frames (%.2f%% of totalTx=%d), want <= %.1f%% (portRx=%v)", zeroPort, portRx[zeroPort], zPct, totalTx, snhUnselectedPortMaxPct, portRx)
	}
	// singlePortAFlows track RX strictly on portA (so any leak onto portB fails verifyFlowsLowLoss above),
	// and portB must receive only the ECMP share (40%-60%) of ecmpFlows.
	portBShareOfECMP := float64(portRx[portB]) * 100.0 / float64(ecmpTx)
	if portBShareOfECMP < snhECMPMinPct || portBShareOfECMP > snhECMPMaxPct {
		t.Errorf("Port %s received %d frames (%.2f%% of ecmpTx=%d), want %.0f%%-%.0f%% (portRx=%v)", portB, portRx[portB], portBShareOfECMP, ecmpTx, snhECMPMinPct, snhECMPMaxPct, portRx)
	}
	minPortA := singleTx + uint64(float64(ecmpTx)*snhECMPMinPct/100.0) - uint64(float64(totalTx)*snhLossTolerance/100.0)
	if portRx[portA] < minPortA {
		t.Errorf("Port %s received %d frames, want >= %d (singleTx=%d, ecmpTx=%d, portRx=%v)", portA, portRx[portA], minPortA, singleTx, ecmpTx, portRx)
	}
}

func snhVerifyECMPPortSplit(t *testing.T, portRx map[string]uint64, totalTx uint64, portA, portB, zeroPort string) {
	t.Helper()
	if totalTx == 0 {
		t.Fatalf("Total transmitted packets is 0")
	}
	zPct := float64(portRx[zeroPort]) * 100.0 / float64(totalTx)
	if zPct > snhUnselectedPortMaxPct {
		t.Errorf("Unselected egress port %s received %d frames (%.2f%% of totalTx=%d), want <= %.1f%% (portRx=%v)", zeroPort, portRx[zeroPort], zPct, totalTx, snhUnselectedPortMaxPct, portRx)
	}
	ecmpTotal := portRx[portA] + portRx[portB]
	if ecmpTotal == 0 {
		t.Errorf("Received 0 frames across ECMP ports %s and %s (portRx=%v)", portA, portB, portRx)
		return
	}
	minWantRx := uint64(float64(totalTx) * (100.0 - snhLossTolerance) / 100.0)
	if ecmpTotal < minWantRx {
		t.Errorf("Combined ECMP RX across %s and %s: got %d frames, want >= %d (totalTx=%d, portRx=%v)", portA, portB, ecmpTotal, minWantRx, totalTx, portRx)
	}
	pctA := float64(portRx[portA]) * 100.0 / float64(ecmpTotal)
	pctB := float64(portRx[portB]) * 100.0 / float64(ecmpTotal)
	if pctA < snhECMPMinPct || pctA > snhECMPMaxPct {
		t.Errorf("ECMP share on %s: got %.2f%% (%d/%d frames), want %.0f%%-%.0f%%", portA, pctA, portRx[portA], ecmpTotal, snhECMPMinPct, snhECMPMaxPct)
	}
	if pctB < snhECMPMinPct || pctB > snhECMPMaxPct {
		t.Errorf("ECMP share on %s: got %.2f%% (%d/%d frames), want %.0f%%-%.0f%%", portB, pctB, portRx[portB], ecmpTotal, snhECMPMinPct, snhECMPMaxPct)
	}
}

func (env *snhEnv) runAndVerifyDropped(t *testing.T, flowNames []string) {
	t.Helper()
	_, flowCounts := env.runFlowsBurst(t, flowNames)
	env.verifyFlowsDropped(t, flowNames, flowCounts)
}
