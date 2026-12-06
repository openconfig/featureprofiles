// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package strict_fib_precedence_blackhole_test implements TE-1.22: Traffic Blackhole on
// gRIBI Invalid Next-Hop (Strict FIB Precedence).
package strict_fib_precedence_blackhole_test

import (
	"context"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	otgconfighelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	spb "github.com/openconfig/gribi/v1/proto/service"
)

const (
	numRoutes = 1000

	dutAS  = 65001
	ate1AS = 65002
	ate2AS = 65003

	// Traffic profile: every flow cycles through all 1000 destinations.
	trafficPkts = 20000
	trafficPPS  = 5000
	pktSize     = 128

	lossTolerancePct = 0.1
	// ctrlPlaneAllowance is the egress tolerance on DUT port1 during blackhole runs.
	// Interface out-pkts counters also count DUT-originated control-plane packets, so
	// requiring an exact zero would fail even when no data traffic leaks. Port2 is
	// administratively down and must have no egress at all.
	ctrlPlaneAllowance = 100

	bgpTimeout  = 2 * time.Minute
	aftTimeout  = 3 * time.Minute
	linkTimeout = time.Minute
	// Upper bounds for event-driven waits (subscriptions), not delays.
	rxSettleTimeout = 5 * time.Second
	neighTimeout    = 30 * time.Second
	counterTimeout  = 90 * time.Second
	// Upper bound for a fixed-packet flow to finish transmitting.
	flowTxTimeout = 2 * time.Minute
	// Overall test deadline.
	testTimeout = 20 * time.Minute

	gribiModifyBatchSize = 100
	aftPollInterval      = 5 * time.Second
	counterPollInterval  = time.Second

	nhIndexV4, nhgIDV4 = 1, 1
	nhIndexV6, nhgIDV6 = 2, 2
	// staticNHIndex is the IPv6 next-hop static route's next-hop index, unrelated to the gRIBI indices.
	staticNHIndex = "0"

	v4RoutesName = "ate1-v4-routes"
	v6RoutesName = "ate1-v6-routes"
)

var (
	dutPort1 = attrs.Attributes{Desc: "dutPort1", IPv4: "192.0.2.1", IPv4Len: 30, IPv6: "2001:db8:1::1", IPv6Len: 126}
	dutPort2 = attrs.Attributes{Desc: "dutPort2", IPv4: "192.0.2.5", IPv4Len: 30, IPv6: "2001:db8:2::1", IPv6Len: 126}
	dutPort3 = attrs.Attributes{Desc: "dutPort3", IPv4: "192.0.2.9", IPv4Len: 30, IPv6: "2001:db8:3::1", IPv6Len: 126}

	atePort1 = attrs.Attributes{Name: "atePort1", MAC: "02:00:01:01:01:01", IPv4: "192.0.2.2", IPv4Len: 30, IPv6: "2001:db8:1::2", IPv6Len: 126}
	atePort2 = attrs.Attributes{Name: "atePort2", MAC: "02:00:02:01:01:01", IPv4: "192.0.2.6", IPv4Len: 30, IPv6: "2001:db8:2::2", IPv6Len: 126}
	atePort3 = attrs.Attributes{Name: "atePort3", MAC: "02:00:03:01:01:01", IPv4: "192.0.2.10", IPv4Len: 30, IPv6: "2001:db8:3::2", IPv6Len: 126}

	// DUT BGP peers (address, peer AS, IPv6 flag).
	bgpPeers = []bgpPeer{
		{addr: atePort1.IPv4, as: ate1AS, v6: false},
		{addr: atePort1.IPv6, as: ate1AS, v6: true},
		{addr: atePort2.IPv4, as: ate2AS, v6: false},
		{addr: atePort2.IPv6, as: ate2AS, v6: true},
	}

	// Every traffic run gets its own fixed-packet flow so counters are absolute
	// and the OTG config never needs to be re-pushed (which would flap BGP).
	flowV4Base      = flowSpec{name: "v4-base", v6: false, rx: []string{"port1"}}
	flowV4Gribi     = flowSpec{name: "v4-gribi", v6: false, rx: []string{"port2"}}
	flowV4Blackhole = flowSpec{name: "v4-blackhole", v6: false, rx: []string{"port1", "port2"}}

	flowV6Base                  = flowSpec{name: "v6-base", v6: true, rx: []string{"port1"}}
	flowV6Gribi                 = flowSpec{name: "v6-gribi", v6: true, rx: []string{"port2"}}
	flowV6Blackhole             = flowSpec{name: "v6-blackhole", v6: true, rx: []string{"port1", "port2"}}
	flowV6Withdrawn             = flowSpec{name: "v6-gribi-withdrawn", v6: true, rx: []string{"port1"}}
	flowV6BlackholeReprogrammed = flowSpec{name: "v6-blackhole-reprogrammed", v6: true, rx: []string{"port1", "port2"}}
	flowV6BlackholeBGPWithdrawn = flowSpec{name: "v6-blackhole-bgp-withdrawn", v6: true, rx: []string{"port1", "port2"}}
	flowV6Recovered             = flowSpec{name: "v6-recovered", v6: true, rx: []string{"port2"}}
	allFlowSpecs                = []flowSpec{flowV4Base, flowV4Gribi, flowV4Blackhole, flowV6Base, flowV6Gribi, flowV6Blackhole, flowV6Withdrawn, flowV6BlackholeReprogrammed, flowV6BlackholeBGPWithdrawn, flowV6Recovered}
	ateDevByPort                = map[string]*attrs.Attributes{"port1": &atePort1, "port2": &atePort2}
)

type bgpPeer struct {
	addr string
	as   uint32
	v6   bool
}

type flowSpec struct {
	name string
	v6   bool
	rx   []string
}

type gribiCtx struct {
	c       *fluent.GRIBIClient
	dut     *ondatra.DUTDevice
	results int
	port2   string
}

// TestMain runs the featureprofiles test harness.
func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// v4BasePrefix returns the i-th BGP-advertised IPv4 /24 (100.64.0.0/24 upward, RFC 6598).
func v4BasePrefix(i int) string { return fmt.Sprintf("100.%d.%d.0/24", 64+i/256, i%256) }

// v4GribiPrefix returns the more-specific gRIBI IPv4 /25 for index i.
func v4GribiPrefix(i int) string { return fmt.Sprintf("100.%d.%d.0/25", 64+i/256, i%256) }

// v4Dst returns a traffic destination inside the i-th gRIBI IPv4 /25.
func v4Dst(i int) string { return fmt.Sprintf("100.%d.%d.1", 64+i/256, i%256) }

// v6BasePrefix returns the i-th BGP-advertised IPv6 /48 (2001:db8:1000::/48 upward).
func v6BasePrefix(i int) string { return fmt.Sprintf("2001:db8:%x::/48", 0x1000+i) }

// v6GribiPrefix returns the more-specific gRIBI IPv6 /64 for index i.
func v6GribiPrefix(i int) string { return fmt.Sprintf("2001:db8:%x:1::/64", 0x1000+i) }

// v6Dst returns a destination inside the i-th gRIBI IPv6 /64 (2001:db8:x:1::1); it is
// also covered by the i-th BGP /48.
func v6Dst(i int) string { return fmt.Sprintf("2001:db8:%x:1::1", 0x1000+i) }

// gen returns numRoutes strings produced by applying f to each index.
func gen(f func(int) string) []string {
	out := make([]string, numRoutes)
	for i := range out {
		out[i] = f(i)
	}
	return out
}

// configureDUT configures port1-3, the accept-all policy and BGP, registering a
// t.Cleanup for each item it adds.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	for _, p := range []struct {
		port string
		a    *attrs.Attributes
	}{{"port1", &dutPort1}, {"port2", &dutPort2}, {"port3", &dutPort3}} {
		dp := dut.Port(t, p.port)
		ifName := dp.Name()
		orig := gnmi.Lookup(t, dut, gnmi.OC().Interface(ifName).Config())
		t.Cleanup(func() {
			if cfg, ok := orig.Val(); ok {
				gnmi.Replace(t, dut, gnmi.OC().Interface(ifName).Config(), cfg)
			} else {
				gnmi.Delete(t, dut, gnmi.OC().Interface(ifName).Subinterface(0).Config())
			}
		})
		gnmi.Replace(t, dut, gnmi.OC().Interface(ifName).Config(), p.a.NewOCInterface(ifName, dut))
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, dp)
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			niInterfacePath := gnmi.OC().NetworkInstance(ni).Interface(ifName + ".0").Config()
			t.Cleanup(func() { gnmi.Delete(t, dut, niInterfacePath) })
			fptest.AssignToNetworkInstance(t, dut, dp.Name(), ni, 0)
		}
	}

	root := &oc.Root{}

	rp := root.GetOrCreateRoutingPolicy()
	pd := rp.GetOrCreatePolicyDefinition("PERMIT-ALL")
	st, err := pd.AppendNewStatement("10")
	if err != nil {
		t.Fatalf("AppendNewStatement: %v", err)
	}
	st.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
	t.Cleanup(func() { gnmi.Delete(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition("PERMIT-ALL").Config()) })
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition("PERMIT-ALL").Config(), pd)

	proto := root.GetOrCreateNetworkInstance(ni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut))
	bgp := proto.GetOrCreateBgp()
	g := bgp.GetOrCreateGlobal()
	g.As = ygot.Uint32(dutAS)
	g.RouterId = ygot.String(dutPort1.IPv4)
	for _, afi := range []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST} {
		g.GetOrCreateAfiSafi(afi).Enabled = ygot.Bool(true)
	}
	for _, p := range bgpPeers {
		n := bgp.GetOrCreateNeighbor(p.addr)
		n.PeerAs = ygot.Uint32(p.as)
		n.Enabled = ygot.Bool(true)
		afi := oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST
		if p.v6 {
			afi = oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST
		}
		af := n.GetOrCreateAfiSafi(afi)
		af.Enabled = ygot.Bool(true)
		if deviations.RoutePolicyUnderAFIUnsupported(dut) {
			ap := n.GetOrCreateApplyPolicy()
			ap.SetImportPolicy([]string{"PERMIT-ALL"})
			ap.SetExportPolicy([]string{"PERMIT-ALL"})
		} else {
			ap := af.GetOrCreateApplyPolicy()
			ap.SetImportPolicy([]string{"PERMIT-ALL"})
			ap.SetExportPolicy([]string{"PERMIT-ALL"})
		}
	}
	bgpCfg := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Config()
	t.Cleanup(func() { gnmi.Delete(t, dut, bgpCfg) })
	gnmi.Replace(t, dut, bgpCfg, proto)
}

// operStatus returns the DUT interface oper-status, or "<absent>" for diagnostics.
func operStatus(t *testing.T, dut *ondatra.DUTDevice, name string) string {
	t.Helper()
	if v, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(name).OperStatus().State()).Val(); ok {
		return v.String()
	}
	return "<absent>"
}

// awaitLinksUp waits via subscription for DUT port1-3 to be oper-up, so link
// problems are not misreported as BGP timeouts.
func awaitLinksUp(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	for _, pn := range []string{"port1", "port2", "port3"} {
		name := dut.Port(t, pn).Name()
		if _, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(name).OperStatus().State(), linkTimeout,
			func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
				s, present := v.Val()
				return present && s == oc.Interface_OperStatus_UP
			}).Await(t); !ok {
			t.Fatalf("DUT %s (%s) oper-status is %s after %v, want UP: check port speed / cabling", pn, name, operStatus(t, dut, name), linkTimeout)
		}
	}
}

// awaitBGP waits via subscriptions for all DUT BGP sessions to be ESTABLISHED and
// reports the last observed state on failure.
func awaitBGP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	bgpPath := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
	for _, p := range bgpPeers {
		val, ok := gnmi.Watch(t, dut, bgpPath.Neighbor(p.addr).SessionState().State(), bgpTimeout,
			func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
				s, present := v.Val()
				return present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED
			}).Await(t)
		if !ok {
			got := "<absent>"
			if val != nil {
				if state, present := val.Val(); present {
					got = state.String()
				}
			}
			for _, pn := range []string{"port1", "port2", "port3"} {
				name := dut.Port(t, pn).Name()
				t.Logf("DUT %s (%s): oper-status %s", pn, name, operStatus(t, dut, name))
			}
			t.Fatalf("BGP session to %s did not reach ESTABLISHED within %v (last state: %v)", p.addr, bgpTimeout, got)
		}
	}
}

// setPortEnabled toggles a DUT port administratively and waits for oper-status.
func setPortEnabled(t *testing.T, dut *ondatra.DUTDevice, name string, enabled bool) {
	t.Helper()
	gnmi.Replace(t, dut, gnmi.OC().Interface(name).Enabled().Config(), enabled)
	want := oc.Interface_OperStatus_DOWN
	if enabled {
		want = oc.Interface_OperStatus_UP
	}
	if _, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(name).OperStatus().State(), linkTimeout,
		func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
			s, present := v.Val()
			return present && s == want
		}).Await(t); !ok {
		t.Fatalf("interface %s oper-status did not reach %v", name, want)
	}
}

// awaitNeighborResolved waits for the DUT to report a neighbor entry for addr on the port.
func awaitNeighborResolved(t *testing.T, dut *ondatra.DUTDevice, port, addr string, v6 bool) bool {
	t.Helper()
	sub := gnmi.OC().Interface(port).Subinterface(0)
	present := func(v *ygnmi.Value[string]) bool { _, ok := v.Val(); return ok }
	neigh := sub.Ipv4().Neighbor(addr).LinkLayerAddress().State()
	if v6 {
		neigh = sub.Ipv6().Neighbor(addr).LinkLayerAddress().State()
	}
	if _, ok := gnmi.Watch(t, dut, neigh, neighTimeout, present).Await(t); !ok {
		t.Logf("neighbor %s on %s not reported within %v; continuing", addr, port, neighTimeout)
		return false
	}
	return true
}

// configureAristaIPv6NextHop is a scoped Arista workaround. TE-1.22 specifies a plain
// IPv6 gRIBI next-hop (atePort2.IPv6); on Arista that next-hop does not resolve
// dynamically, so the test installs a static /128 route and a static IPv6 neighbor
// (with the real atePort2.MAC) on DUT port2 and programs the gRIBI next-hop with an
// explicit interface-ref and MAC. IPv4 and all other vendors use the plain next-hop.
// TODO: link the Arista bug here and move this to a dedicated deviation once the
// bug is filed; gribi_mac_override_static_arp_static_route is reused meanwhile.
func configureAristaIPv6NextHop(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if !deviations.GRIBIMACOverrideStaticARPStaticRoute(dut) {
		return
	}

	port := dut.Port(t, "port2")
	ni := deviations.DefaultNetworkInstance(dut)
	staticName := deviations.StaticProtocolName(dut)
	prefix := atePort2.IPv6 + "/128"
	nhIndex := staticNHIndex
	static := &oc.NetworkInstance_Protocol_Static{
		Prefix: ygot.String(prefix),
		NextHop: map[string]*oc.NetworkInstance_Protocol_Static_NextHop{
			nhIndex: {
				Index: ygot.String(nhIndex),
				InterfaceRef: &oc.NetworkInstance_Protocol_Static_NextHop_InterfaceRef{
					Interface: ygot.String(port.Name()),
				},
			},
		},
	}
	proto := &oc.NetworkInstance_Protocol{
		Identifier: oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		Name:       ygot.String(staticName),
		Static:     map[string]*oc.NetworkInstance_Protocol_Static{prefix: static},
	}
	staticPath := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)
	t.Cleanup(func() {
		gnmi.Delete(t, dut, staticPath.Static(prefix).Config())
		if !deviations.IPNeighborMissing(dut) {
			gnmi.Delete(t, dut, gnmi.OC().Interface(port.Name()).Subinterface(0).Ipv6().Neighbor(atePort2.IPv6).Config())
		}
	})
	gnmi.Update(t, dut, staticPath.Config(), proto)

	if !deviations.IPNeighborMissing(dut) {
		intf := &oc.Interface{Name: ygot.String(port.Name()), Type: oc.IETFInterfaces_InterfaceType_ethernetCsmacd}
		intf.GetOrCreateSubinterface(0).GetOrCreateIpv6().GetOrCreateNeighbor(atePort2.IPv6).LinkLayerAddress = ygot.String(atePort2.MAC)
		gnmi.Update(t, dut, gnmi.OC().Interface(port.Name()).Config(), intf)
	}
}

// addBGP adds eBGP peers to an ATE device, advertising the underlay routes when
// advertise is set.
func addBGP(dev gosnappi.Device, a, dutA *attrs.Attributes, as uint32, advertise bool) {
	peerOpts := func(name, addr string) []otgconfighelpers.BGPPeerOption {
		return []otgconfighelpers.BGPPeerOption{
			otgconfighelpers.WithBGPName(name),
			otgconfighelpers.WithBGPPeerAddress(addr),
			otgconfighelpers.WithBGPASNumber(as),
			otgconfighelpers.WithBGPEBGP(),
			otgconfighelpers.WithBGPRouterID(a.IPv4),
			otgconfighelpers.WithoutBGPGR(),
			otgconfighelpers.WithBGPTimers(90, 30),
		}
	}
	p4 := otgconfighelpers.AddBGPV4Peer(dev, a.Name+".IPv4", peerOpts(a.Name+".BGP4.peer", dutA.IPv4)...)
	p6 := otgconfighelpers.AddBGPV6Peer(dev, a.Name+".IPv6", peerOpts(a.Name+".BGP6.peer", dutA.IPv6)...)

	if !advertise {
		return
	}
	otgconfighelpers.AddBGPV4Routes(p4, v4RoutesName, []string{"100.64.0.0/24"},
		otgconfighelpers.WithBGPRouteAddressCount(numRoutes),
		otgconfighelpers.WithBGPRouteNextHopIPv4(a.IPv4),
		otgconfighelpers.WithBGPRouteNextHopMode("MANUAL"))
	otgconfighelpers.AddBGPV6Routes(p6, v6RoutesName, []string{"2001:db8:1000::/48"},
		otgconfighelpers.WithBGPRouteAddressCount(numRoutes),
		otgconfighelpers.WithBGPRouteNextHopIPv6(a.IPv6),
		otgconfighelpers.WithBGPRouteNextHopMode("MANUAL"))
}

// addFlow adds a fixed-packet flow from ATE port3 cycling through all destinations.
func addFlow(top gosnappi.Config, fs flowSpec) {
	suffix := ".IPv4"
	if fs.v6 {
		suffix = ".IPv6"
	}
	rx := make([]string, 0, len(fs.rx))
	for _, p := range fs.rx {
		rx = append(rx, ateDevByPort[p].Name+suffix)
	}
	f := top.Flows().Add().SetName(fs.name)
	f.Metrics().SetEnable(true)
	f.TxRx().Device().SetTxNames([]string{atePort3.Name + suffix}).SetRxNames(rx)
	f.Size().SetFixed(pktSize)
	f.Rate().SetPps(trafficPPS)
	f.Duration().FixedPackets().SetPackets(trafficPkts)

	eth := f.Packet().Add().Ethernet()
	eth.Src().SetValue(atePort3.MAC)
	eth.Dst().Auto()

	if fs.v6 {
		ip := f.Packet().Add().Ipv6()
		ip.Src().SetValue(atePort3.IPv6)
		ip.Dst().SetValues(gen(v6Dst))
	} else {
		ip := f.Packet().Add().Ipv4()
		ip.Src().SetValue(atePort3.IPv4)
		ip.Dst().SetValues(gen(v4Dst))
	}
}

// configureATE builds the OTG topology: three ports, BGP on ports 1-2 and all flows.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	ap1, ap2, ap3 := ate.Port(t, "port1"), ate.Port(t, "port2"), ate.Port(t, "port3")

	d1 := atePort1.AddToOTG(top, ap1, &dutPort1)
	d2 := atePort2.AddToOTG(top, ap2, &dutPort2)
	atePort3.AddToOTG(top, ap3, &dutPort3)

	addBGP(d1, &atePort1, &dutPort1, ate1AS, true)
	addBGP(d2, &atePort2, &dutPort2, ate2AS, false)

	for _, fs := range allFlowSpecs {
		addFlow(top, fs)
	}
	return top
}

// setRoutes advertises or withdraws the named ATE BGP route range.
func setRoutes(t *testing.T, ate *ondatra.ATEDevice, name string, advertise bool) {
	t.Helper()
	state := gosnappi.StateProtocolRouteState.WITHDRAW
	if advertise {
		state = gosnappi.StateProtocolRouteState.ADVERTISE
	}
	cs := gosnappi.NewControlState()
	cs.Protocol().Route().SetNames([]string{name}).SetState(state)
	ate.OTG().SetControlState(t, cs)
}

// runFlow transmits the flow's fixed packet count and returns the tx and rx counters.
func runFlow(t *testing.T, ate *ondatra.ATEDevice, fs flowSpec) (tx, rx uint64) {
	t.Helper()
	otg := ate.OTG()

	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames([]string{fs.name}).SetState(gosnappi.StateTrafficFlowTransmitState.START)
	otg.SetControlState(t, cs)
	defer func() {
		stop := gosnappi.NewControlState()
		stop.Traffic().FlowTransmit().SetFlowNames([]string{fs.name}).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
		otg.SetControlState(t, stop)
	}()

	txVal, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(fs.name).Counters().OutPkts().State(), flowTxTimeout,
		func(v *ygnmi.Value[uint64]) bool { n, ok := v.Val(); return ok && n >= trafficPkts }).Await(t)
	if txVal == nil {
		t.Fatalf("flow %s: transmitted packet counter was not reported within %v", fs.name, flowTxTimeout)
	}
	tx, _ = txVal.Val()
	if !ok {
		t.Fatalf("flow %s: transmitted %d of %d packets within %v", fs.name, tx, trafficPkts, flowTxTimeout)
	}

	rxVal, _ := gnmi.Watch(t, otg, gnmi.OTG().Flow(fs.name).Counters().InPkts().State(), rxSettleTimeout,
		func(v *ygnmi.Value[uint64]) bool { n, ok := v.Val(); return ok && n >= tx }).Await(t)
	if rxVal == nil || !rxVal.IsPresent() {
		t.Fatalf("flow %s: received packet counter was not reported within %v", fs.name, rxSettleTimeout)
	}
	rx, _ = rxVal.Val()

	if tx == 0 {
		t.Fatalf("flow %s: no packets transmitted", fs.name)
	}
	return tx, rx
}

// requireNoLoss runs the flow and fails if loss exceeds lossTolerancePct.
func requireNoLoss(t *testing.T, ate *ondatra.ATEDevice, fs flowSpec, sentPkts *uint64) {
	t.Helper()
	tx, rx := runFlow(t, ate, fs)
	if rx > tx {
		t.Fatalf("flow %s: received packet count %d exceeds transmitted count %d", fs.name, rx, tx)
	}
	loss := float64(int64(tx)-int64(rx)) / float64(tx) * 100
	t.Logf("flow %s (rx on %v): tx=%d rx=%d loss=%.3f%%", fs.name, fs.rx, tx, rx, loss)
	*sentPkts += tx
	if loss > lossTolerancePct {
		t.Errorf("flow %s: loss %.3f%% exceeds tolerance %.1f%%", fs.name, loss, lossTolerancePct)
	}
}

// aftPrefixes returns the normalized IPv4 or IPv6 prefixes currently in the DUT AFT.
func aftPrefixes(t *testing.T, dut *ondatra.DUTDevice, v6 bool) map[string]bool {
	t.Helper()
	ni := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut))
	list := make([]string, 0)
	if v6 {
		for _, entry := range gnmi.LookupAll(t, dut, ni.Afts().Ipv6EntryAny().State()) {
			if e, ok := entry.Val(); ok && e != nil {
				list = append(list, e.GetPrefix())
			}
		}
	} else {
		for _, entry := range gnmi.LookupAll(t, dut, ni.Afts().Ipv4EntryAny().State()) {
			if e, ok := entry.Val(); ok && e != nil {
				list = append(list, e.GetPrefix())
			}
		}
	}
	m := make(map[string]bool, len(list))
	for _, p := range list {
		if pf, err := netip.ParsePrefix(p); err == nil {
			m[pf.String()] = true
		}
	}
	return m
}

// aftEvent returns the prefix key and presence for an AFT entry notification, taking
// the key from the path for deletions.
func aftEvent[T interface{ GetPrefix() string }](v *ygnmi.Value[T]) (string, bool) {
	if e, ok := v.Val(); ok {
		return e.GetPrefix(), true
	}
	if v.Path != nil {
		for _, el := range v.Path.GetElem() {
			if p, ok := el.GetKey()["prefix"]; ok {
				return p, false
			}
		}
	}
	return "", false
}

// awaitAFT waits until all prefixes are present or absent in the DUT AFT.
func awaitAFT(t *testing.T, dut *ondatra.DUTDevice, prefixes []string, v6, present bool) {
	t.Helper()
	got := aftPrefixes(t, dut, v6)
	wrong := func() int {
		n := 0
		for _, p := range prefixes {
			if pf, err := netip.ParsePrefix(p); err == nil && got[pf.String()] != present {
				n++
			}
		}
		return n
	}
	if wrong() == 0 {
		return
	}
	if !present {
		deadline := time.NewTimer(aftTimeout)
		defer deadline.Stop()
		ticker := time.NewTicker(aftPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				got = aftPrefixes(t, dut, v6)
				if wrong() == 0 {
					return
				}
			case <-deadline.C:
				t.Fatalf("AFT: %d/%d prefixes not removed after %v", wrong(), len(prefixes), aftTimeout)
			}
		}
	}
	apply := func(pfx string, isPresent bool) bool {
		if pf, err := netip.ParsePrefix(pfx); err == nil {
			if isPresent {
				got[pf.String()] = true
			} else {
				delete(got, pf.String())
			}
		}
		return wrong() == 0
	}
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	if v6 {
		gnmi.WatchAll(t, dut, afts.Ipv6EntryAny().State(), aftTimeout,
			func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool { return apply(aftEvent(v)) }).Await(t)
	} else {
		gnmi.WatchAll(t, dut, afts.Ipv4EntryAny().State(), aftTimeout,
			func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool { return apply(aftEvent(v)) }).Await(t)
	}
	if n := wrong(); n != 0 {
		got = aftPrefixes(t, dut, v6)
		if n = wrong(); n != 0 {
			t.Fatalf("AFT: %d/%d prefixes not %s after %v", n, len(prefixes), map[bool]string{true: "present", false: "removed"}[present], aftTimeout)
		}
	}
}

// newGRIBI starts an elected gRIBI client and flushes stale entries.
func newGRIBI(t *testing.T, dut *ondatra.DUTDevice) *gribiCtx {
	t.Helper()
	c := &gribi.Client{DUT: dut, FIBACK: !deviations.GRIBIRIBAckOnly(dut), Persistence: true}
	t.Cleanup(func() { c.Close(t) })
	if err := c.Start(t); err != nil {
		t.Fatalf("gRIBI client did not become ready: %v", err)
	}
	c.BecomeLeader(t)
	c.FlushAll(t)
	fc := c.Fluent(t)
	return &gribiCtx{c: fc, dut: dut, port2: dut.Port(t, "port2").Name(), results: len(fc.Results(t))}
}

func (g *gribiCtx) checkStream(t *testing.T) {
	t.Helper()
	status := g.c.Status(t)
	if len(status.ReadErrs) != 0 || len(status.SendErrs) != 0 {
		t.Errorf("gRIBI Modify stream errors: read=%v send=%v", status.ReadErrs, status.SendErrs)
	}
}

// flush removes all gRIBI entries in all network instances using election override.
func (g *gribiCtx) flush(t *testing.T) {
	t.Helper()
	if err := gribi.FlushAll(g.c); err != nil {
		t.Errorf("gRIBI flush: %v", err)
	}
}

// nhEntries returns the next-hop and next-hop-group entries pointing at ATE port2.
func (g *gribiCtx) nhEntries(v6 bool) []fluent.GRIBIEntry {
	ni := deviations.DefaultNetworkInstance(g.dut)
	idx, id, ip := uint64(nhIndexV4), uint64(nhgIDV4), atePort2.IPv4
	if v6 {
		idx, id, ip = nhIndexV6, nhgIDV6, atePort2.IPv6
	}
	nh := fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(idx)
	if v6 && deviations.GRIBIMACOverrideStaticARPStaticRoute(g.dut) {
		// Arista workaround, see configureAristaIPv6NextHop.
		nh.WithInterfaceRef(g.port2).WithIPAddress(atePort2.IPv6).WithMacAddress(atePort2.MAC)
	} else {
		nh.WithIPAddress(ip)
	}
	return []fluent.GRIBIEntry{
		nh,
		fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(id).AddNextHop(idx, 1),
	}
}

// routeNHGRef returns the next-hop-group ID and network-instance referenced by the AFT entry for prefix.
func routeNHGRef(t *testing.T, dut *ondatra.DUTDevice, v6 bool, prefix string) (uint64, string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	if v6 {
		entry := gnmi.Get(t, dut, afts.Ipv6Entry(prefix).State())
		return entry.GetNextHopGroup(), entry.GetNextHopGroupNetworkInstance()
	}
	entry := gnmi.Get(t, dut, afts.Ipv4Entry(prefix).State())
	return entry.GetNextHopGroup(), entry.GetNextHopGroupNetworkInstance()
}

// verifyAFTNextHops checks that the first gRIBI route references the programmed next-hop
// group and that the group's id and member next-hop indices are consistent in the AFT.
// The member count must be within [minMembers, maxMembers]: with port2 down, platforms
// differ on whether the member is kept (1) or pruned (0).
func verifyAFTNextHops(t *testing.T, dut *ondatra.DUTDevice, v6 bool, minMembers, maxMembers int) {
	t.Helper()
	niName := deviations.DefaultNetworkInstance(dut)
	ni := gnmi.OC().NetworkInstance(niName)
	prefix, nhgID := v4GribiPrefix(0), uint64(nhgIDV4)
	if v6 {
		prefix, nhgID = v6GribiPrefix(0), uint64(nhgIDV6)
	}

	routeNextHopGroup, routeNHGNetworkInstance := routeNHGRef(t, dut, v6, prefix)
	if routeNHGNetworkInstance != niName {
		t.Fatalf("AFT route %s references next-hop-group network-instance %q, want %q", prefix, routeNHGNetworkInstance, niName)
	}
	if routeNextHopGroup == 0 {
		t.Fatalf("AFT route %s does not reference a next-hop-group", prefix)
	}

	group := gnmi.Get(t, dut, ni.Afts().NextHopGroup(routeNextHopGroup).State())
	if got := group.GetId(); got != routeNextHopGroup {
		t.Fatalf("AFT next-hop-group state id = %d, want route reference %d", got, routeNextHopGroup)
	}
	// programmed-id is optional in the model: enforce it only when the DUT reports it.
	if group.ProgrammedId != nil {
		if got := group.GetProgrammedId(); got != nhgID {
			t.Fatalf("AFT next-hop-group %d programmed-id = %d, want gRIBI ID %d", routeNextHopGroup, got, nhgID)
		}
	} else {
		t.Logf("AFT next-hop-group %d does not report programmed-id; skipping that check", routeNextHopGroup)
	}
	if n := len(group.NextHop); n < minMembers || n > maxMembers {
		t.Fatalf("AFT next-hop-group %d has %d next-hop members, want %d..%d", routeNextHopGroup, n, minMembers, maxMembers)
	}
	t.Logf("AFT next-hop-group %d has %d next-hop member(s)", routeNextHopGroup, len(group.NextHop))
	for index, member := range group.NextHop {
		if got := member.GetIndex(); got != index {
			t.Fatalf("AFT next-hop-group %d member index = %d, want key %d", routeNextHopGroup, got, index)
		}
		nextHop := gnmi.Get(t, dut, ni.Afts().NextHop(index).State())
		if got := nextHop.GetIndex(); got != index {
			t.Fatalf("AFT next-hop state index = %d, want group reference %d", got, index)
		}
	}
}

// routeEntries returns the numRoutes more-specific gRIBI route entries.
func (g *gribiCtx) routeEntries(v6 bool) []fluent.GRIBIEntry {
	ni := deviations.DefaultNetworkInstance(g.dut)
	out := make([]fluent.GRIBIEntry, 0, numRoutes)
	for i := range numRoutes {
		if v6 {
			out = append(out, fluent.IPv6Entry().WithNetworkInstance(ni).WithPrefix(v6GribiPrefix(i)).
				WithNextHopGroup(nhgIDV6).WithNextHopGroupNetworkInstance(ni))
		} else {
			out = append(out, fluent.IPv4Entry().WithNetworkInstance(ni).WithPrefix(v4GribiPrefix(i)).
				WithNextHopGroup(nhgIDV4).WithNextHopGroupNetworkInstance(ni))
		}
	}
	return out
}

// await waits for pending gRIBI ops and validates the programming status. Every op
// must be FIB_PROGRAMMED; RIB_PROGRAMMED is accepted for next-hop/NHG ops and, on
// RIB-ack-only platforms, for routes. FIB_FAILED and UNSET always fail.
func (g *gribiCtx) await(ctx context.Context, t *testing.T) {
	t.Helper()
	if err := g.c.Await(ctx, t); err != nil {
		t.Fatalf("gRIBI Await: %v", err)
	}
	g.checkStream(t)
	res := g.c.Results(t)
	batch := res[g.results:]
	g.results = len(res)
	latest := map[string]spb.AFTResult_Status{}
	isRoute := map[string]bool{}
	for _, r := range batch {
		key := fmt.Sprintf("%d", r.OperationID)
		route := false
		if d := r.Details; d != nil {
			route = d.IPv4Prefix != "" || d.IPv6Prefix != ""
			key = fmt.Sprintf("%v/nh%d/nhg%d/%s/%s", d.Type, d.NextHopIndex, d.NextHopGroupID, d.IPv4Prefix, d.IPv6Prefix)
		}
		latest[key] = r.ProgrammingResult
		isRoute[key] = route
	}
	for k, st := range latest {
		fail := func(reason string) {
			for _, r := range batch {
				t.Logf("gRIBI result: %v", r)
			}
			t.Fatalf("gRIBI op %s: %s (status %v)", k, reason, st)
		}
		switch st {
		case spb.AFTResult_FIB_PROGRAMMED:
		case spb.AFTResult_RIB_PROGRAMMED:
			if isRoute[k] && !deviations.GRIBIRIBAckOnly(g.dut) {
				fail("route only RIB_PROGRAMMED, want FIB_PROGRAMMED")
			}
		case spb.AFTResult_FIB_FAILED:
			fail("FIB_FAILED")
		case spb.AFTResult_UNSET:
			fail("no programming status reported")
		default:
			fail("unexpected programming status")
		}
	}
}

func (g *gribiCtx) awaitRIBOK(t *testing.T, want int) {
	t.Helper()
	deadline := time.NewTimer(aftTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		status := g.c.Status(t)
		if len(status.ReadErrs) != 0 || len(status.SendErrs) != 0 {
			t.Fatalf("gRIBI Modify stream errors while waiting for RIB/FIB ACKs: read=%v send=%v", status.ReadErrs, status.SendErrs)
		}
		if g.results > len(status.Results) {
			t.Fatalf("gRIBI result count decreased from %d to %d", g.results, len(status.Results))
		}
		batch := status.Results[g.results:]
		latest := make(map[uint64]spb.AFTResult_Status, len(batch))
		for _, result := range batch {
			latest[result.OperationID] = result.ProgrammingResult
		}
		for id, result := range latest {
			if result != spb.AFTResult_FIB_PROGRAMMED && result != spb.AFTResult_RIB_PROGRAMMED {
				t.Fatalf("gRIBI op %d did not reach RIB_PROGRAMMED or FIB_PROGRAMMED: status %v", id, result)
			}
		}
		if len(latest) >= want {
			g.results = len(status.Results)
			return
		}

		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out after %v waiting for gRIBI RIB/FIB ACKs: got %d/%d operations; pending=%v", aftTimeout, len(latest), want, status.PendingTransactions)
		}
	}
}

// add sends the entries to the DUT and validates their programming results.
func (g *gribiCtx) add(ctx context.Context, t *testing.T, e []fluent.GRIBIEntry) {
	t.Helper()
	for start := 0; start < len(e); start += gribiModifyBatchSize {
		end := min(start+gribiModifyBatchSize, len(e))
		g.c.Modify().AddEntry(t, e[start:end]...)
		g.await(ctx, t)
	}
}

// addRIBOK is add but also accepts RIB_PROGRAMMED for routes, for entries whose next-hop is down.
// It polls with a bounded timeout instead of Await: under FIB_ACK the client keeps
// RIB-only ops pending, so a later g.add/g.del on this client would block in Await.
// Callers must not issue further add/del on this client afterwards (flush is unary and safe).
func (g *gribiCtx) addRIBOK(t *testing.T, e []fluent.GRIBIEntry) {
	t.Helper()
	for start := 0; start < len(e); start += gribiModifyBatchSize {
		end := min(start+gribiModifyBatchSize, len(e))
		g.c.Modify().AddEntry(t, e[start:end]...)
		g.awaitRIBOK(t, end-start)
	}
}

// del deletes the entries from the DUT and validates the programming results.
func (g *gribiCtx) del(ctx context.Context, t *testing.T, e []fluent.GRIBIEntry) {
	t.Helper()
	for start := 0; start < len(e); start += gribiModifyBatchSize {
		end := min(start+gribiModifyBatchSize, len(e))
		g.c.Modify().DeleteEntry(t, e[start:end]...)
		g.await(ctx, t)
	}
}

// awaitInPkts waits up to counterTimeout for the DUT port in-pkts counter to reach want.
func awaitInPkts(t *testing.T, dut *ondatra.DUTDevice, port string, want uint64) {
	t.Helper()
	_, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(port).Counters().InPkts().State(), counterTimeout,
		func(v *ygnmi.Value[uint64]) bool {
			n, present := v.Val()
			return present && n >= want
		}).Await(t)
	if !ok {
		t.Logf("DUT %s in-pkts did not reach %d within %v", port, want, counterTimeout)
	}
}

func awaitStableOutPkts(t *testing.T, dut *ondatra.DUTDevice, ports ...string) {
	t.Helper()
	readCounters := func() map[string]uint64 {
		counters := make(map[string]uint64, len(ports))
		for _, port := range ports {
			value, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(port).Counters().OutPkts().State()).Val()
			if !ok {
				t.Fatalf("DUT %s out-pkts counter is absent", port)
			}
			counters[port] = value
		}
		return counters
	}
	equal := func(a, b map[string]uint64) bool {
		if len(a) != len(b) {
			return false
		}
		for port, count := range a {
			if b[port] != count {
				return false
			}
		}
		return true
	}

	deadline := time.NewTimer(counterTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(counterPollInterval)
	defer ticker.Stop()

	previous := readCounters()
	stableReads := 0
	for {
		select {
		case <-ticker.C:
			current := readCounters()
			if equal(previous, current) {
				stableReads++
				if stableReads == 2 {
					return
				}
			} else {
				stableReads = 0
			}
			previous = current
		case <-deadline.C:
			t.Fatalf("DUT out-pkts counters on %v did not stabilize within %v", ports, counterTimeout)
		}
	}
}

func counterDelta(t *testing.T, port, counter string, before, after uint64) uint64 {
	t.Helper()
	if after < before {
		t.Fatalf("DUT %s %s counter decreased from %d to %d", port, counter, before, after)
	}
	return after - before
}

// requireAFTPresent is a point-in-time check (a single gNMI read, no waiting) that all
// prefixes are still in the AFT, so a route withdrawn after the failure is not masked.
func requireAFTPresent(t *testing.T, dut *ondatra.DUTDevice, prefixes []string, v6 bool) {
	t.Helper()
	got := aftPrefixes(t, dut, v6)
	missing := 0
	for _, p := range prefixes {
		if pf, err := netip.ParsePrefix(p); err != nil || !got[pf.String()] {
			missing++
		}
	}
	if missing != 0 {
		t.Errorf("AFT: %d/%d gRIBI prefixes were withdrawn during the blackhole run, want all retained", missing, len(prefixes))
	}
}

// verifyBlackhole checks 100% loss, no port1/port2 egress, port3 ingress and that the gRIBI
// routes remain in the AFT; in3Start is the DUT port3 in-pkts counter before any traffic.
func verifyBlackhole(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, fs flowSpec, gribiPrefixes []string, v6 bool, in3Start uint64, sentPkts *uint64) {
	t.Helper()
	p1, p2, p3 := dut.Port(t, "port1").Name(), dut.Port(t, "port2").Name(), dut.Port(t, "port3").Name()
	counters := func() *oc.Root {
		b := gnmi.OCBatch()
		for _, n := range []string{p1, p2, p3} {
			b.AddPaths(gnmi.OC().Interface(n).Counters())
		}
		return gnmi.Get(t, dut, b.State())
	}
	out := func(r *oc.Root, n string) uint64 { return r.GetInterface(n).GetCounters().GetOutPkts() }
	in := func(r *oc.Root, n string) uint64 { return r.GetInterface(n).GetCounters().GetInPkts() }

	awaitInPkts(t, dut, p3, in3Start+*sentPkts)
	awaitStableOutPkts(t, dut, p1, p2)
	before := counters()
	tx, rx := runFlow(t, ate, fs)
	*sentPkts += tx
	awaitInPkts(t, dut, p3, in(before, p3)+tx)
	after := counters()

	t.Logf("flow %s: tx=%d rx=%d", fs.name, tx, rx)
	if rx != 0 {
		t.Errorf("flow %s: ATE received %d packets, want 0 (100%% blackhole)", fs.name, rx)
	}
	d1 := counterDelta(t, p1, "out-pkts", out(before, p1), out(after, p1))
	d2 := counterDelta(t, p2, "out-pkts", out(before, p2), out(after, p2))
	d3 := counterDelta(t, p3, "in-pkts", in(before, p3), in(after, p3))
	t.Logf("flow %s: DUT out-pkts delta %s=%d %s=%d, in-pkts delta %s=%d", fs.name, p1, d1, p2, d2, p3, d3)
	if d1 > ctrlPlaneAllowance {
		t.Errorf("DUT %s out-pkts grew by %d during blackhole run (>%d): traffic leaked to BGP underlay", p1, d1, ctrlPlaneAllowance)
	}
	if d2 != 0 {
		t.Errorf("DUT %s out-pkts grew by %d during blackhole run, want 0 while administratively down", p2, d2)
	}
	if d3 < tx {
		t.Errorf("DUT %s in-pkts grew by %d, want >= %d (traffic must enter the hardware)", p3, d3, tx)
	}
	requireAFTPresent(t, dut, gribiPrefixes, v6)
}

// resetState re-enables port2, flushes gRIBI and waits for BGP to restore the baseline.
func resetState(t *testing.T, dut *ondatra.DUTDevice, g *gribiCtx) {
	t.Helper()
	setPortEnabled(t, dut, dut.Port(t, "port2").Name(), true)
	g.flush(t)
	awaitBGP(t, dut)
}

// TestStrictFIBPrecedence implements TE-1.22.1 through TE-1.22.4.
func TestStrictFIBPrecedence(t *testing.T) {
	// t.Context() is cancelled before t.Cleanup functions run, which would break the
	// gRIBI flush in cleanup; WithoutCancel keeps its values but not its cancellation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), testTimeout)
	t.Cleanup(cancel)

	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	port2 := dut.Port(t, "port2").Name()

	top := configureATE(t, ate)
	ate.OTG().PushConfig(t, top)
	configureDUT(t, dut)
	t.Cleanup(func() { ate.OTG().StopProtocols(t) })
	ate.OTG().StartProtocols(t)
	awaitLinksUp(t, dut)
	awaitBGP(t, dut)
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")
	configureAristaIPv6NextHop(t, dut)

	in3Start := gnmi.Get(t, dut, gnmi.OC().Interface(dut.Port(t, "port3").Name()).Counters().InPkts().State())

	g := newGRIBI(t, dut)
	t.Cleanup(func() { setRoutes(t, ate, v6RoutesName, true) })
	t.Cleanup(func() { setPortEnabled(t, dut, port2, true) })
	t.Cleanup(func() { g.flush(t) })
	t.Cleanup(func() { g.checkStream(t) })

	sentPkts := uint64(0)
	v4Base, v4Gribi := gen(v4BasePrefix), gen(v4GribiPrefix)
	v6Base, v6Gribi := gen(v6BasePrefix), gen(v6GribiPrefix)

	t.Run("TE_1_22_1_IPv4_StrictFIBPrecedence", func(t *testing.T) {
		t.Cleanup(func() { resetState(t, dut, g) })

		t.Log("Step 1: base BGP routes + traffic to ATE port1")
		awaitAFT(t, dut, v4Base, false, true)
		requireNoLoss(t, ate, flowV4Base, &sentPkts)

		t.Log("Step 2: program gRIBI more-specific routes -> ATE port2")
		g.add(ctx, t, g.nhEntries(false))
		g.add(ctx, t, g.routeEntries(false))
		awaitAFT(t, dut, v4Gribi, false, true)
		verifyAFTNextHops(t, dut, false, 1, 1)

		t.Log("Step 3: traffic shifts to ATE port2")
		requireNoLoss(t, ate, flowV4Gribi, &sentPkts)

		t.Log("Step 4: take DUT port2 down")
		setPortEnabled(t, dut, port2, false)

		t.Log("Step 5: expect 100% blackhole")
		verifyBlackhole(t, dut, ate, flowV4Blackhole, v4Gribi, false, in3Start, &sentPkts)
	})

	ok := t.Run("TE_1_22_2_IPv6_StrictFIBPrecedence", func(t *testing.T) {
		t.Log("Step 1: base BGP routes + traffic to ATE port1")
		awaitAFT(t, dut, v6Base, true, true)
		if !deviations.IPNeighborMissing(dut) && !awaitNeighborResolved(t, dut, dut.Port(t, "port1").Name(), atePort1.IPv6, true) {
			t.Fatalf("IPv6 next-hop neighbor %s on port1 was not resolved", atePort1.IPv6)
		}
		requireNoLoss(t, ate, flowV6Base, &sentPkts)

		t.Log("Step 2: program gRIBI more-specific routes -> ATE port2")
		g.add(ctx, t, g.nhEntries(true))
		g.add(ctx, t, g.routeEntries(true))
		awaitAFT(t, dut, v6Gribi, true, true)
		verifyAFTNextHops(t, dut, true, 1, 1)

		t.Log("Step 3: traffic shifts to ATE port2")
		requireNoLoss(t, ate, flowV6Gribi, &sentPkts)

		t.Log("Step 4: take DUT port2 down")
		setPortEnabled(t, dut, port2, false)

		t.Log("Step 5: expect 100% blackhole")
		verifyBlackhole(t, dut, ate, flowV6Blackhole, v6Gribi, true, in3Start, &sentPkts)
	})
	if !ok {
		t.Fatal("TE-1.22.3/4 depend on the final state of TE-1.22.2, which failed")
	}

	t.Run("TE_1_22_3_WithdrawGRIBIDuringBlackhole", func(t *testing.T) {
		t.Log("Step 2: delete gRIBI IPv6 routes")
		g.del(ctx, t, g.routeEntries(true))
		awaitAFT(t, dut, v6Gribi, true, false)

		t.Log("Step 3: traffic resumes via BGP underlay on DUT port1")
		requireNoLoss(t, ate, flowV6Withdrawn, &sentPkts)
	})

	t.Run("TE_1_22_4_WithdrawBGPAndPortRecovery", func(t *testing.T) {
		t.Log("Step 1: re-program gRIBI routes with port2 still down")
		g.addRIBOK(t, g.routeEntries(true))
		awaitAFT(t, dut, v6Gribi, true, true)
		verifyAFTNextHops(t, dut, true, 0, 1)
		verifyBlackhole(t, dut, ate, flowV6BlackholeReprogrammed, v6Gribi, true, in3Start, &sentPkts)

		t.Log("Step 2: withdraw BGP underlay routes from ATE port1")
		setRoutes(t, ate, v6RoutesName, false)
		awaitAFT(t, dut, v6Base, true, false)

		t.Log("Step 3: traffic must still be blackholed by gRIBI routes")
		verifyBlackhole(t, dut, ate, flowV6BlackholeBGPWithdrawn, v6Gribi, true, in3Start, &sentPkts)

		t.Log("Step 4: bring DUT port2 back up")
		setPortEnabled(t, dut, port2, true)
		if !deviations.IPNeighborMissing(dut) {
			awaitNeighborResolved(t, dut, port2, atePort2.IPv6, true)
		}
		awaitBGP(t, dut)

		t.Log("Step 5: gRIBI routes recover independently of BGP underlay")
		awaitAFT(t, dut, v6Gribi, true, true)
		verifyAFTNextHops(t, dut, true, 1, 1)
		requireNoLoss(t, ate, flowV6Recovered, &sentPkts)
	})
}
