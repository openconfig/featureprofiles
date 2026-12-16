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
	"fmt"
	"math"
	"net"
	"strings"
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
	configurePort3(t, ts)
	advertisePrefixFromISISPort(ts)
	t.Run("ISIS Setup", func(t *testing.T) {
		ts.PushAndStart(t)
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
	var v4NH, v6NH string
	switch wantPort {
	case "port1":
		v4NH = isissession.ATEISISAttrs.IPv4
		v6NH = isissession.ATEISISAttrs.IPv6
	case "port2":
		v4NH = isissession.ATETrafficAttrs.IPv4
		v6NH = isissession.ATETrafficAttrs.IPv6
	default:
		t.Fatalf("unexpected wantPort %q (want port1 or port2)", wantPort)
	}
	dni := deviations.DefaultNetworkInstance(ts.DUT)
	v4Prefix := fmt.Sprintf("%s/%d", advertisedIPv4.address, advertisedIPv4.prefix)
	v6Prefix := fmt.Sprintf("%s/%d", advertisedIPv6.address, advertisedIPv6.prefix)
	cfgplugins.VerifyRouteNextHops(t, ts.DUT, dni, v4Prefix, cfgplugins.IPv4, []string{v4NH}, cfgplugins.VerifyRoutesOptions{Fatal: true})
	cfgplugins.VerifyRouteNextHops(t, ts.DUT, dni, v6Prefix, cfgplugins.IPv6, []string{v6NH}, cfgplugins.VerifyRoutesOptions{Fatal: true})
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
