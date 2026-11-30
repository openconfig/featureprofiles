// Copyright 2023 Google LLC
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

package bgp_tcp_mss_path_mtu_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/netinstbgp"
	"github.com/openconfig/ondatra/gnmi/oc/networkinstance"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

// The testbed is TESTBED_DUT_DUT_ATE_2LINKS:
//
//	ATE port-1 <-> DUT1 port-1 [L3 MTU 1400] DUT1 port-2 <-> DUT2 port-1
//
// DUT1 is a stateless L3 transit router whose port-1 L3 MTU (1400 bytes) forms
// the egress bottleneck; DUT1:port2 and DUT2:port1 stay at their default 1500B
// MTU. All BGP sessions run end-to-end between ATE port-1 and DUT2: an ATE
// Feeder device (MTU 1300) advertises prefixes safely through DUT1:port1 to
// DUT2, and DUT2 re-advertises them to receive-only iBGP and eBGP ATE peers
// (default MTU 1500), triggering IPv4/IPv6 PMTUD on DUT2.

const (
	bgpName    = "BGP"
	feederPG   = "FEEDER-PEERS"
	ibgpPG     = "IBGP-PEERS"
	ebgpPG     = "EBGP-PEERS"
	policyName = "ACCEPT-ALL"

	dut2AS      = 64500
	ateEBGPAS   = 64501
	ateFeederAS = 64502

	ateSubnetV4 = "192.0.2.0/29"
	ateSubnetV6 = "2001:db8:1::/125"
	atePlenV4   = 29
	atePlenV6   = 125
	linkPlenV4  = 30
	linkPlenV6  = 126

	mtuBottleneck = 1400
	// DUT2 packets in the capture must exceed 1280 bytes so the DUT proves it
	// discovered the ~1400-byte path MTU rather than falling back to a minimum
	// default MSS (536 for IPv4, 1220 for IPv6).
	minPMTUDPacket = 1280
	bgpPort        = 179
	ebgpHopTTL     = 2
	maxSnaplen     = 65535

	routeCount   = 2000
	v4RouteStart = "100.64.0.0/24"
	v6RouteStart = "2001:db8:100::/64"
	v4RouteName  = "ateFeeder.v4.routes"
	v6RouteName  = "ateFeeder.v6.routes"

	stateTimeout    = time.Minute
	protocolTimeout = 3 * time.Minute
)

type bgpNeighbor struct {
	address   string
	peerGroup string
	peerAS    uint32
	otgPeer   string
	isV4      bool
	isEBGP    bool
}

type ateDeviceSpec struct {
	attr   *attrs.Attributes
	asn    uint32
	isEBGP bool
	feeder bool
	v4Peer string
	v6Peer string
}

type captureStats struct {
	maxPacketBytes  int
	maxPayloadBytes int
	v4Fragments     int
	v6Fragments     int
	v4MissingDF     int
	tcpPayloadBytes int
	payloadSegments int
	synMSS          []string
}

var (
	dut1Port1 = attrs.Attributes{
		Desc:    "DUT1 port-1 to ATE port-1 (egress L3 MTU bottleneck)",
		Name:    "port1",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8:1::1",
		IPv4Len: atePlenV4,
		IPv6Len: atePlenV6,
	}
	dut1Port2 = attrs.Attributes{
		Desc:    "DUT1 port-2 to DUT2 port-1",
		Name:    "port2",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8:2::1",
		IPv4Len: linkPlenV4,
		IPv6Len: linkPlenV6,
	}
	dut2Port1 = attrs.Attributes{
		Desc:    "DUT2 port-1 to DUT1 port-2 (DUT under test)",
		Name:    "port1",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8:2::2",
		IPv4Len: linkPlenV4,
		IPv6Len: linkPlenV6,
	}

	ateFeeder = attrs.Attributes{
		Name:    "ateFeeder",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8:1::2",
		IPv4Len: atePlenV4,
		IPv6Len: atePlenV6,
	}
	ateIBGPRx = attrs.Attributes{
		Name:    "ateIBGPRx",
		MAC:     "02:00:01:01:01:02",
		IPv4:    "192.0.2.3",
		IPv6:    "2001:db8:1::3",
		IPv4Len: atePlenV4,
		IPv6Len: atePlenV6,
	}
	ateEBGPRx = attrs.Attributes{
		Name:    "ateEBGPRx",
		MAC:     "02:00:01:01:01:03",
		IPv4:    "192.0.2.4",
		IPv6:    "2001:db8:1::4",
		IPv4Len: atePlenV4,
		IPv6Len: atePlenV6,
	}

	ateDevices = []ateDeviceSpec{
		{attr: &ateFeeder, asn: ateFeederAS, isEBGP: true, feeder: true, v4Peer: "ateFeeder.v4.bgp", v6Peer: "ateFeeder.v6.bgp"},
		{attr: &ateIBGPRx, asn: dut2AS, v4Peer: "ateIBGPRx.v4.bgp", v6Peer: "ateIBGPRx.v6.bgp"},
		{attr: &ateEBGPRx, asn: ateEBGPAS, isEBGP: true, v4Peer: "ateEBGPRx.v4.bgp", v6Peer: "ateEBGPRx.v6.bgp"},
	}

	feederV4 = bgpNeighbor{address: ateFeeder.IPv4, peerGroup: feederPG, peerAS: ateFeederAS, otgPeer: "ateFeeder.v4.bgp", isV4: true, isEBGP: true}
	feederV6 = bgpNeighbor{address: ateFeeder.IPv6, peerGroup: feederPG, peerAS: ateFeederAS, otgPeer: "ateFeeder.v6.bgp", isEBGP: true}
	ibgpV4   = bgpNeighbor{address: ateIBGPRx.IPv4, peerGroup: ibgpPG, peerAS: dut2AS, otgPeer: "ateIBGPRx.v4.bgp", isV4: true}
	ibgpV6   = bgpNeighbor{address: ateIBGPRx.IPv6, peerGroup: ibgpPG, peerAS: dut2AS, otgPeer: "ateIBGPRx.v6.bgp"}
	ebgpV4   = bgpNeighbor{address: ateEBGPRx.IPv4, peerGroup: ebgpPG, peerAS: ateEBGPAS, otgPeer: "ateEBGPRx.v4.bgp", isV4: true, isEBGP: true}
	ebgpV6   = bgpNeighbor{address: ateEBGPRx.IPv6, peerGroup: ebgpPG, peerAS: ateEBGPAS, otgPeer: "ateEBGPRx.v6.bgp", isEBGP: true}

	allNeighbors      = []bgpNeighbor{feederV4, feederV6, ibgpV4, ibgpV6, ebgpV4, ebgpV6}
	rxNeighbors       = []bgpNeighbor{ibgpV4, ibgpV6, ebgpV4, ebgpV6}
	overrideNeighbors = []bgpNeighbor{ibgpV4, ebgpV4}
	inheritNeighbors  = []bgpNeighbor{ibgpV6, ebgpV6}
	rxPeerGroups      = []string{ibgpPG, ebgpPG}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// TestBGPPMTUD validates BGP path MTU discovery configuration, state, peer-group
// inheritance/override, and IPv4/IPv6 dataplane segment sizing across a 1400-byte
// transit bottleneck on DUT1.
func TestBGPPMTUD(t *testing.T) {
	dut1 := ondatra.DUT(t, "dut1")
	dut2 := ondatra.DUT(t, "dut2")
	ate := ondatra.ATE(t, "ate")
	o := ate.OTG()

	outerT := t
	if !t.Run("Initial setup", func(t *testing.T) {
		configureDUTInterfaces(t, dut1, []*attrs.Attributes{&dut1Port1, &dut1Port2}, map[string]uint16{dut1Port1.Name: mtuBottleneck})
		outerT.Cleanup(func() {
			restorePortL3MTU(outerT, dut1, dut1.Port(outerT, dut1Port1.Name))
		})
		configureDUTInterfaces(t, dut2, []*attrs.Attributes{&dut2Port1}, nil)
		configureStaticRoutes(t, dut2)
		outerT.Cleanup(func() {
			b := &gnmi.SetBatch{}
			gnmi.BatchDelete(b, staticPath(dut2).Static(ateSubnetV4).Config())
			gnmi.BatchDelete(b, staticPath(dut2).Static(ateSubnetV6).Config())
			b.Set(outerT, dut2)
		})
		configureRoutingPolicy(t, dut2)
		outerT.Cleanup(func() {
			gnmi.Delete(outerT, dut2, gnmi.OC().RoutingPolicy().PolicyDefinition(policyName).Config())
		})
		gnmi.Replace(t, dut2, bgpProtoPath(dut2).Config(), dut2BGPConfig(dut2))
		outerT.Cleanup(func() {
			gnmi.Delete(outerT, dut2, bgpProtoPath(dut2).Config())
		})

		logPortMTU(t, "DUT1", dut1, dut1Port1.Name)
		logPortMTU(t, "DUT1", dut1, dut1Port2.Name)
		logPortMTU(t, "DUT2", dut2, dut2Port1.Name)

		cfg := buildOTGConfig(t, ate)
		o.PushConfig(t, cfg)
		o.StartProtocols(t)
		outerT.Cleanup(func() {
			o.StopProtocols(outerT)
		})
		controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
		awaitEstablished(t, dut1, dut2, o, allNeighbors)
	}) {
		return
	}

	t.Run("RT-1.21.1: Neighbor-level PMTUD", func(t *testing.T) {
		enabled := true
		t.Cleanup(func() {
			controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
			setNeighborPMTUD(t, dut2, rxNeighbors, nil)
		})
		setNeighborPMTUD(t, dut2, rxNeighbors, &enabled)

		cs := otgutils.StartCapture(t, o)

		restartOTGBGPPeers(t, dut2, o, rxNeighbors)
		awaitEstablished(t, dut1, dut2, o, rxNeighbors)

		for _, n := range rxNeighbors {
			got, ok := lookupNeighborPMTUD(t, dut2, n.address)
			if !ok || !got {
				t.Errorf("DUT2 neighbor %q transport/state/mtu-discovery = (%t, present=%t), want (true, true)", n.address, got, ok)
			}
		}

		// Record transitions before advertising routes so any session flap
		// during bulk UPDATE transfer is caught.
		before := establishedTransitions(t, dut2)

		controlRoutes(t, o, gosnappi.StateProtocolRouteState.ADVERTISE)
		awaitReceivedPrefixes(t, dut2, o)

		after := establishedTransitions(t, dut2)
		for _, n := range allNeighbors {
			if after[n.address] != before[n.address] {
				t.Errorf("DUT2 neighbor %q established-transitions = %d, want %d (no flaps during route transfer)", n.address, after[n.address], before[n.address])
			}
			if got := gnmi.Get(t, dut2, bgpPath(dut2).Neighbor(n.address).SessionState().State()); got != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
				t.Errorf("DUT2 neighbor %q session-state = %v, want ESTABLISHED", n.address, got)
			}
		}

		otgutils.StopCapture(t, o, cs)
		pcap := o.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(ate.Port(t, "port1").ID()))
		stats, err := parseCapture(pcap)
		if err != nil {
			t.Fatalf("parseCapture(ate:port1) returned error %v, want nil", err)
		}

		for _, n := range rxNeighbors {
			s := stats[n.address]
			if s == nil {
				t.Errorf("parseCapture(%q) found 0 BGP TCP packets from DUT2, want packets carrying %d prefixes", n.address, routeCount)
				continue
			}
			t.Logf("Capture DUT2 -> %s (%s): segments=%d payloadBytes=%d maxPacket=%d maxPayload=%d synMSS=[%s] v4Fragments=%d v6Fragments=%d v4MissingDF=%d",
				n.address, n.peerGroup, s.payloadSegments, s.tcpPayloadBytes, s.maxPacketBytes, s.maxPayloadBytes, strings.Join(s.synMSS, ", "), s.v4Fragments, s.v6Fragments, s.v4MissingDF)
			wantNLRI := minNLRIBytes(n.isV4)
			if s.tcpPayloadBytes < wantNLRI {
				t.Errorf("parseCapture(%q) tcpPayloadBytes = %d, want at least %d (NLRI for %d prefixes)", n.address, s.tcpPayloadBytes, wantNLRI, routeCount)
			}
			if s.maxPacketBytes <= minPMTUDPacket {
				t.Errorf("parseCapture(%q) maxPacketBytes = %d, want > %d (discovered ~%d-byte path MTU)", n.address, s.maxPacketBytes, minPMTUDPacket, mtuBottleneck)
			}
			if s.maxPacketBytes > mtuBottleneck {
				t.Errorf("parseCapture(%q) maxPacketBytes = %d, want <= %d (DUT1:port1 bottleneck MTU)", n.address, s.maxPacketBytes, mtuBottleneck)
			}
			if s.v4Fragments != 0 {
				t.Errorf("parseCapture(%q) v4Fragments = %d, want 0", n.address, s.v4Fragments)
			}
			if s.v6Fragments != 0 {
				t.Errorf("parseCapture(%q) v6Fragments = %d, want 0", n.address, s.v6Fragments)
			}
			if n.isV4 && s.v4MissingDF != 0 {
				t.Errorf("parseCapture(%q) v4MissingDF = %d, want 0 (RFC 1191 requires DF=1 for IPv4 PMTUD)", n.address, s.v4MissingDF)
			}
		}
	})

	t.Run("RT-1.21.2: Peer-group-level PMTUD and neighbor override", func(t *testing.T) {
		enabled := true
		disabled := false
		t.Cleanup(func() {
			setPeerGroupPMTUD(t, dut2, nil)
		})
		setPeerGroupPMTUD(t, dut2, &enabled)
		restartOTGBGPPeers(t, dut2, o, rxNeighbors)
		awaitEstablished(t, dut1, dut2, o, rxNeighbors)

		for _, pg := range rxPeerGroups {
			got, ok := lookupPeerGroupPMTUD(t, dut2, pg)
			if !ok || !got {
				t.Errorf("DUT2 peer-group %q transport/state/mtu-discovery = (%t, present=%t), want (true, true)", pg, got, ok)
			}
		}
		for _, n := range rxNeighbors {
			got, ok := lookupNeighborPMTUD(t, dut2, n.address)
			if !ok || !got {
				t.Errorf("DUT2 neighbor %q inherited transport/state/mtu-discovery = (%t, present=%t), want (true, true)", n.address, got, ok)
			}
		}

		t.Run("Neighbor-level override", func(t *testing.T) {
			t.Cleanup(func() {
				controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
				setNeighborPMTUD(t, dut2, overrideNeighbors, nil)
			})
			setNeighborPMTUD(t, dut2, overrideNeighbors, &disabled)
			cs := otgutils.StartCapture(t, o)
			restartOTGBGPPeers(t, dut2, o, overrideNeighbors)
			awaitEstablished(t, dut1, dut2, o, overrideNeighbors)

			for _, n := range overrideNeighbors {
				got, ok := lookupNeighborPMTUD(t, dut2, n.address)
				if !ok && !deviations.MissingValueForDefaults(dut2) {
					t.Errorf("DUT2 overridden neighbor %q transport/state/mtu-discovery absent, want false", n.address)
					continue
				}
				if ok && got {
					t.Errorf("DUT2 overridden neighbor %q transport/state/mtu-discovery = true, want false", n.address)
				}
			}
			for _, n := range inheritNeighbors {
				got, ok := lookupNeighborPMTUD(t, dut2, n.address)
				if !ok || !got {
					t.Errorf("DUT2 inheriting neighbor %q transport/state/mtu-discovery = (%t, present=%t), want (true, true)", n.address, got, ok)
				}
			}
			for _, pg := range rxPeerGroups {
				got, ok := lookupPeerGroupPMTUD(t, dut2, pg)
				if !ok || !got {
					t.Errorf("DUT2 peer-group %q transport/state/mtu-discovery = (%t, present=%t), want (true, true)", pg, got, ok)
				}
			}
			observeOverrideCapture(t, ate, o, cs)
		})

		t.Run("Restore peer-group inheritance after removing override", func(t *testing.T) {
			restartOTGBGPPeers(t, dut2, o, overrideNeighbors)
			awaitEstablished(t, dut1, dut2, o, overrideNeighbors)
			for _, n := range overrideNeighbors {
				got, ok := lookupNeighborPMTUD(t, dut2, n.address)
				if !ok || !got {
					t.Errorf("DUT2 neighbor %q transport/state/mtu-discovery after override removal = (%t, present=%t), want (true, true)", n.address, got, ok)
				}
			}
		})
	})
}

func bgpProtoPath(dut *ondatra.DUTDevice) *networkinstance.NetworkInstance_ProtocolPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName)
}

func bgpPath(dut *ondatra.DUTDevice) *netinstbgp.NetworkInstance_Protocol_BgpPath {
	return bgpProtoPath(dut).Bgp()
}

func staticPath(dut *ondatra.DUTDevice) *networkinstance.NetworkInstance_ProtocolPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
}

func lookupNeighborPMTUD(t *testing.T, dut *ondatra.DUTDevice, addr string) (bool, bool) {
	t.Helper()
	return gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(addr).Transport().MtuDiscovery().State()).Val()
}

func lookupPeerGroupPMTUD(t *testing.T, dut *ondatra.DUTDevice, pg string) (bool, bool) {
	t.Helper()
	return gnmi.Lookup(t, dut, bgpPath(dut).PeerGroup(pg).Transport().MtuDiscovery().State()).Val()
}

func configureDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice, ports []*attrs.Attributes, l3MTUs map[string]uint16) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, a := range ports {
		p := dut.Port(t, a.Name)
		intf := a.NewOCInterface(p.Name(), dut)
		if mtu := l3MTUs[a.Name]; mtu > 0 {
			sub := intf.GetOrCreateSubinterface(0)
			sub.GetOrCreateIpv4().Mtu = ygot.Uint16(mtu)
			sub.GetOrCreateIpv6().Mtu = ygot.Uint32(uint32(mtu))
		}
		if deviations.FrBreakoutFix(dut) && p.PMD() == ondatra.PMD100GBASEFR {
			e := intf.GetOrCreateEthernet()
			e.SetAutoNegotiate(false)
			e.SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
			e.SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
		}
		gnmi.BatchReplace(b, gnmi.OC().Interface(p.Name()).Config(), intf)
	}
	b.Set(t, dut)

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	for _, a := range ports {
		p := dut.Port(t, a.Name)
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, p)
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, p.Name(), deviations.DefaultNetworkInstance(dut), 0)
		}
	}
	for _, a := range ports {
		p := dut.Port(t, a.Name)
		intf := gnmi.OC().Interface(p.Name())
		gnmi.Await(t, dut, intf.OperStatus().State(), stateTimeout, oc.Interface_OperStatus_UP)
		sub := intf.Subinterface(0)
		gnmi.Await(t, dut, sub.Ipv4().Address(a.IPv4).PrefixLength().State(), stateTimeout, a.IPv4Len)
		gnmi.Await(t, dut, sub.Ipv6().Address(a.IPv6).PrefixLength().State(), stateTimeout, a.IPv6Len)
	}
}

func restorePortL3MTU(t *testing.T, dut *ondatra.DUTDevice, port *ondatra.Port) {
	t.Helper()
	b := &gnmi.SetBatch{}
	sub := gnmi.OC().Interface(port.Name()).Subinterface(0)
	gnmi.BatchDelete(b, sub.Ipv4().Mtu().Config())
	gnmi.BatchDelete(b, sub.Ipv6().Mtu().Config())
	b.Set(t, dut)
}

func configureStaticRoutes(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	static := &oc.NetworkInstance_Protocol{
		Identifier: oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		Name:       ygot.String(deviations.StaticProtocolName(dut)),
	}
	for prefix, nh := range map[string]string{ateSubnetV4: dut1Port2.IPv4, ateSubnetV6: dut1Port2.IPv6} {
		static.GetOrCreateStatic(prefix).GetOrCreateNextHop("0").NextHop = oc.UnionString(nh)
	}
	gnmi.Update(t, dut, staticPath(dut).Config(), static)
}

func configureRoutingPolicy(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	rp := &oc.RoutingPolicy{}
	stmt, err := rp.GetOrCreatePolicyDefinition(policyName).AppendNewStatement("accept")
	if err != nil {
		t.Fatalf("AppendNewStatement(%q) returned error %v, want nil", "accept", err)
	}
	stmt.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(policyName).Config(), rp.GetPolicyDefinition(policyName))
}

func dut2BGPConfig(dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol {
	d := &oc.Root{}
	proto := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName)
	bgp := proto.GetOrCreateBgp()
	global := bgp.GetOrCreateGlobal()
	global.As = ygot.Uint32(dut2AS)
	global.RouterId = ygot.String(dut2Port1.IPv4)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)

	for name, peerAS := range map[string]uint32{feederPG: ateFeederAS, ibgpPG: dut2AS, ebgpPG: ateEBGPAS} {
		pg := bgp.GetOrCreatePeerGroup(name)
		pg.PeerAs = ygot.Uint32(peerAS)
		if deviations.RoutePolicyUnderAFIUnsupported(dut) {
			ap := pg.GetOrCreateApplyPolicy()
			ap.ImportPolicy = []string{policyName}
			ap.ExportPolicy = []string{policyName}
			continue
		}
		for _, afi := range []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST} {
			af := pg.GetOrCreateAfiSafi(afi)
			af.Enabled = ygot.Bool(true)
			ap := af.GetOrCreateApplyPolicy()
			ap.ImportPolicy = []string{policyName}
			ap.ExportPolicy = []string{policyName}
		}
	}

	for _, n := range allNeighbors {
		nbr := bgp.GetOrCreateNeighbor(n.address)
		nbr.PeerGroup = ygot.String(n.peerGroup)
		nbr.PeerAs = ygot.Uint32(n.peerAS)
		nbr.Enabled = ygot.Bool(true)
		enableAFI := oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST
		disableAFI := oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST
		if n.isV4 {
			enableAFI = oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST
			disableAFI = oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST
		}
		nbr.GetOrCreateAfiSafi(enableAFI).Enabled = ygot.Bool(true)
		// Explicitly disable the opposite AFI so IPv4/IPv6 sessions do not
		// inherit dual-stack MP-BGP capabilities from the shared peer group.
		nbr.GetOrCreateAfiSafi(disableAFI).Enabled = ygot.Bool(false)
		if n.isEBGP {
			mh := nbr.GetOrCreateEbgpMultihop()
			mh.Enabled = ygot.Bool(true)
			mh.MultihopTtl = ygot.Uint8(ebgpHopTTL)
		}
	}
	return proto
}

func buildOTGConfig(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	cfg := gosnappi.NewConfig()
	port1 := cfg.Ports().Add().SetName(ate.Port(t, "port1").ID())

	for _, d := range ateDevices {
		dev := cfg.Devices().Add().SetName(d.attr.Name)
		eth := dev.Ethernets().Add().SetName(d.attr.Name + ".Eth").SetMac(d.attr.MAC)
		eth.Connection().SetPortName(port1.Name())
		ip4 := eth.Ipv4Addresses().Add().SetName(d.attr.Name + ".IPv4").SetAddress(d.attr.IPv4).SetGateway(dut1Port1.IPv4).SetPrefix(uint32(d.attr.IPv4Len))
		ip6 := eth.Ipv6Addresses().Add().SetName(d.attr.Name + ".IPv6").SetAddress(d.attr.IPv6).SetGateway(dut1Port1.IPv6).SetPrefix(uint32(d.attr.IPv6Len))

		bgp := dev.Bgp().SetRouterId(d.attr.IPv4)
		asType4 := gosnappi.BgpV4PeerAsType.IBGP
		asType6 := gosnappi.BgpV6PeerAsType.IBGP
		if d.isEBGP {
			asType4 = gosnappi.BgpV4PeerAsType.EBGP
			asType6 = gosnappi.BgpV6PeerAsType.EBGP
		}
		peer4 := bgp.Ipv4Interfaces().Add().SetIpv4Name(ip4.Name()).Peers().Add().SetName(d.v4Peer)
		peer4.SetPeerAddress(dut2Port1.IPv4).SetAsNumber(d.asn).SetAsType(asType4)
		peer4.Capability().SetIpv4Unicast(true).SetIpv6Unicast(false)

		peer6 := bgp.Ipv6Interfaces().Add().SetIpv6Name(ip6.Name()).Peers().Add().SetName(d.v6Peer)
		peer6.SetPeerAddress(dut2Port1.IPv6).SetAsNumber(d.asn).SetAsType(asType6)
		peer6.Capability().SetIpv4Unicast(false).SetIpv6Unicast(true)

		if !d.feeder {
			peer4.LearnedInformationFilter().SetUnicastIpv4Prefix(true)
			peer6.LearnedInformationFilter().SetUnicastIpv6Prefix(true)
		} else {
			v4Start := netip.MustParsePrefix(v4RouteStart)
			r4 := peer4.V4Routes().Add().SetName(v4RouteName).SetNextHopIpv4Address(d.attr.IPv4).
				SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
				SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
			r4.Addresses().Add().SetAddress(v4Start.Addr().String()).SetPrefix(uint32(v4Start.Bits())).SetCount(routeCount)

			v6Start := netip.MustParsePrefix(v6RouteStart)
			r6 := peer6.V6Routes().Add().SetName(v6RouteName).SetNextHopIpv6Address(d.attr.IPv6).
				SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
				SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
			r6.Addresses().Add().SetAddress(v6Start.Addr().String()).SetPrefix(uint32(v6Start.Bits())).SetCount(routeCount)
		}
	}

	cfg.Captures().Add().SetName(port1.Name() + ".capture").SetPortNames([]string{port1.Name()}).SetFormat(gosnappi.CaptureFormat.PCAP)
	// Hardware ATEs require at least one flow when packet capture is enabled.
	// This dummy flow is never started.
	flow := cfg.Flows().Add().SetName("dummy")
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().SetTxNames([]string{ateFeeder.Name + ".IPv4"}).SetRxNames([]string{ateIBGPRx.Name + ".IPv4"})
	flow.Size().SetFixed(512)
	flow.Rate().SetPps(1)
	flow.Packet().Add().Ethernet().Src().SetValue(ateFeeder.MAC)
	v4 := flow.Packet().Add().Ipv4()
	v4.Src().SetValue(ateFeeder.IPv4)
	v4.Dst().SetValue(ateIBGPRx.IPv4)
	return cfg
}

func controlRoutes(t *testing.T, o *otg.OTG, state gosnappi.StateProtocolRouteStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Protocol().Route().SetNames([]string{v4RouteName, v6RouteName}).SetState(state)
	o.SetControlState(t, cs)
}

func restartOTGBGPPeers(t *testing.T, dut *ondatra.DUTDevice, o *otg.OTG, nbrs []bgpNeighbor) {
	t.Helper()
	peers := make([]string, 0, len(nbrs))
	for _, n := range nbrs {
		peers = append(peers, n.otgPeer)
	}
	down := gosnappi.NewControlState()
	down.Protocol().Bgp().Peers().SetPeerNames(peers).SetState(gosnappi.StateProtocolBgpPeersState.DOWN)
	o.SetControlState(t, down)

	for _, n := range nbrs {
		_, ok := gnmi.Watch(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State(), protocolTimeout, func(v *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) bool {
			s, present := v.Val()
			return present && s != otgtelemetry.BgpPeer_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			t.Fatalf("OTG BGP peer %q stayed ESTABLISHED for %v after DOWN", n.otgPeer, protocolTimeout)
		}
		path := bgpPath(dut).Neighbor(n.address).SessionState().State()
		_, ok = gnmi.Watch(t, dut, path, protocolTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			s, present := v.Val()
			return present && s != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			t.Fatalf("DUT2 BGP neighbor %q stayed ESTABLISHED for %v after OTG peer DOWN", n.address, protocolTimeout)
		}
	}

	up := gosnappi.NewControlState()
	up.Protocol().Bgp().Peers().SetPeerNames(peers).SetState(gosnappi.StateProtocolBgpPeersState.UP)
	o.SetControlState(t, up)
}

func logPortMTU(t *testing.T, label string, dut *ondatra.DUTDevice, portID string) {
	t.Helper()
	p := dut.Port(t, portID).Name()
	intf := gnmi.OC().Interface(p)
	l2, l2OK := gnmi.Lookup(t, dut, intf.Mtu().State()).Val()
	v4, v4OK := gnmi.Lookup(t, dut, intf.Subinterface(0).Ipv4().Mtu().State()).Val()
	v6, v6OK := gnmi.Lookup(t, dut, intf.Subinterface(0).Ipv6().Mtu().State()).Val()
	t.Logf("%s %s (%s) MTU state: l2=(%d,%t) ipv4=(%d,%t) ipv6=(%d,%t)", label, portID, p, l2, l2OK, v4, v4OK, v6, v6OK)
}

func logEstablishmentDiagnostics(t *testing.T, dut1, dut2 *ondatra.DUTDevice, o *otg.OTG) {
	t.Helper()
	for _, n := range allNeighbors {
		os, ok := gnmi.Lookup(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State()).Val()
		ds, dok := gnmi.Lookup(t, dut2, bgpPath(dut2).Neighbor(n.address).SessionState().State()).Val()
		t.Logf("BGP diag %s (%s): otg=(%v,%t) dut2=(%v,%t)", n.address, n.peerGroup, os, ok, ds, dok)
	}
	ni := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut2))
	v4AFT, v4OK := gnmi.Lookup(t, dut2, ni.Afts().Ipv4Entry(ateSubnetV4).State()).Val()
	v6AFT, v6OK := gnmi.Lookup(t, dut2, ni.Afts().Ipv6Entry(ateSubnetV6).State()).Val()
	t.Logf("DUT2 AFT diag: %s present=%t nhg=%d, %s present=%t nhg=%d",
		ateSubnetV4, v4OK, v4AFT.GetNextHopGroup(), ateSubnetV6, v6OK, v6AFT.GetNextHopGroup())
	for _, target := range []struct {
		label string
		dut   *ondatra.DUTDevice
		port  string
	}{
		{"DUT1", dut1, dut1Port1.Name},
		{"DUT1", dut1, dut1Port2.Name},
		{"DUT2", dut2, dut2Port1.Name},
	} {
		p := target.dut.Port(t, target.port).Name()
		sub := gnmi.OC().Interface(p).Subinterface(0)
		v4n := gnmi.LookupAll(t, target.dut, sub.Ipv4().NeighborAny().State())
		v6n := gnmi.LookupAll(t, target.dut, sub.Ipv6().NeighborAny().State())
		t.Logf("%s %s (%s) neighbors: ipv4=%d ipv6=%d", target.label, target.port, p, len(v4n), len(v6n))
	}
}

func observeOverrideCapture(t *testing.T, ate *ondatra.ATEDevice, o *otg.OTG, cs gosnappi.ControlState) {
	t.Helper()
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.ADVERTISE)
	// Wait briefly for IPv4 override peers (mtu-discovery=false) to receive
	// routes or stall, then inspect captured wire behavior without failing.
	wantV4 := expectedPrefixes(v4RouteStart, routeCount)
	for _, n := range overrideNeighbors {
		learned := make(map[netip.Prefix]bool, routeCount)
		gnmi.WatchAll(t, o, gnmi.OTG().BgpPeer(n.otgPeer).UnicastIpv4PrefixAny().State(), 15*time.Second, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			p, present := v.Val()
			if !present {
				return false
			}
			pfx, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", p.GetAddress(), p.GetPrefixLength()))
			if err == nil && wantV4[pfx.Masked()] {
				learned[pfx.Masked()] = true
			}
			return len(learned) == routeCount
		}).Await(t)
		t.Logf("Override (mtu-discovery=false) OTG peer %q received %d/%d prefixes within 15s", n.otgPeer, len(learned), routeCount)
	}
	otgutils.StopCapture(t, o, cs)
	pcap := o.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(ate.Port(t, "port1").ID()))
	stats, err := parseCapture(pcap)
	if err != nil {
		t.Logf("Override capture parseCapture error: %v", err)
		return
	}
	for _, n := range rxNeighbors {
		if s := stats[n.address]; s != nil {
			t.Logf("Override capture DUT2 -> %s (%s): segments=%d payloadBytes=%d maxPacket=%d maxPayload=%d synMSS=[%s] v4Fragments=%d v6Fragments=%d v4MissingDF=%d",
				n.address, n.peerGroup, s.payloadSegments, s.tcpPayloadBytes, s.maxPacketBytes, s.maxPayloadBytes, strings.Join(s.synMSS, ", "), s.v4Fragments, s.v6Fragments, s.v4MissingDF)
		}
	}
}

func awaitEstablished(t *testing.T, dut1, dut2 *ondatra.DUTDevice, o *otg.OTG, nbrs []bgpNeighbor) {
	t.Helper()
	for _, n := range nbrs {
		_, ok := gnmi.Watch(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State(), protocolTimeout, func(v *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) bool {
			s, present := v.Val()
			return present && s == otgtelemetry.BgpPeer_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			got, _ := gnmi.Lookup(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State()).Val()
			logEstablishmentDiagnostics(t, dut1, dut2, o)
			t.Fatalf("OTG BGP peer %q session-state = %v after %v, want ESTABLISHED", n.otgPeer, got, protocolTimeout)
		}
	}
	for _, n := range nbrs {
		path := bgpPath(dut2).Neighbor(n.address).SessionState().State()
		_, ok := gnmi.Watch(t, dut2, path, protocolTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			s, present := v.Val()
			return present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			got, _ := gnmi.Lookup(t, dut2, path).Val()
			logEstablishmentDiagnostics(t, dut1, dut2, o)
			t.Fatalf("DUT2 BGP neighbor %q session-state = %v after %v, want ESTABLISHED", n.address, got, protocolTimeout)
		}
	}
}

func establishedTransitions(t *testing.T, dut *ondatra.DUTDevice) map[string]uint64 {
	t.Helper()
	m := make(map[string]uint64, len(allNeighbors))
	for _, n := range allNeighbors {
		m[n.address] = gnmi.Get(t, dut, bgpPath(dut).Neighbor(n.address).EstablishedTransitions().State())
	}
	return m
}

func setNeighborPMTUD(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, v *bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, n := range nbrs {
		p := bgpPath(dut).Neighbor(n.address).Transport().MtuDiscovery().Config()
		if v == nil {
			gnmi.BatchDelete(b, p)
		} else {
			gnmi.BatchReplace(b, p, *v)
		}
	}
	b.Set(t, dut)
}

func setPeerGroupPMTUD(t *testing.T, dut *ondatra.DUTDevice, v *bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, pg := range rxPeerGroups {
		p := bgpPath(dut).PeerGroup(pg).Transport().MtuDiscovery().Config()
		if v == nil {
			gnmi.BatchDelete(b, p)
		} else {
			gnmi.BatchReplace(b, p, *v)
		}
	}
	b.Set(t, dut)
}

func expectedPrefixes(startCIDR string, count int) map[netip.Prefix]bool {
	start := netip.MustParsePrefix(startCIDR)
	bits := start.Bits()
	out := make(map[netip.Prefix]bool, count)
	if start.Addr().Is4() {
		raw := start.Addr().As4()
		base := binary.BigEndian.Uint32(raw[:])
		step := uint32(1) << (32 - bits)
		for i := range count {
			var b [4]byte
			binary.BigEndian.PutUint32(b[:], base+uint32(i)*step)
			out[netip.PrefixFrom(netip.AddrFrom4(b), bits)] = true
		}
		return out
	}
	raw := start.Addr().As16()
	hi := binary.BigEndian.Uint64(raw[:8])
	for i := range count {
		var b [16]byte
		binary.BigEndian.PutUint64(b[:8], hi+uint64(i))
		out[netip.PrefixFrom(netip.AddrFrom16(b), bits)] = true
	}
	return out
}

func awaitReceivedPrefixes(t *testing.T, dut2 *ondatra.DUTDevice, o *otg.OTG) {
	t.Helper()
	wantV4 := expectedPrefixes(v4RouteStart, routeCount)
	wantV6 := expectedPrefixes(v6RouteStart, routeCount)
	for _, n := range rxNeighbors {
		want := wantV6
		if n.isV4 {
			want = wantV4
		}
		learned := make(map[netip.Prefix]bool, routeCount)
		record := func(addr string, plen uint32) bool {
			p, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", addr, plen))
			if err == nil && want[p.Masked()] {
				learned[p.Masked()] = true
			}
			return len(learned) == routeCount
		}
		peer := gnmi.OTG().BgpPeer(n.otgPeer)
		var ok bool
		if n.isV4 {
			_, ok = gnmi.WatchAll(t, o, peer.UnicastIpv4PrefixAny().State(), protocolTimeout, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
				p, present := v.Val()
				return present && record(p.GetAddress(), p.GetPrefixLength())
			}).Await(t)
		} else {
			_, ok = gnmi.WatchAll(t, o, peer.UnicastIpv6PrefixAny().State(), protocolTimeout, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
				p, present := v.Val()
				return present && record(p.GetAddress(), p.GetPrefixLength())
			}).Await(t)
		}
		if !ok {
			fV4, _ := gnmi.Lookup(t, dut2, bgpPath(dut2).Neighbor(feederV4.address).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Prefixes().Received().State()).Val()
			fV6, _ := gnmi.Lookup(t, dut2, bgpPath(dut2).Neighbor(feederV6.address).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Prefixes().Received().State()).Val()
			t.Errorf("OTG peer %q received %d of %d prefixes within %v, want %d (DUT2 feeder received v4=%d v6=%d)", n.otgPeer, len(learned), routeCount, protocolTimeout, routeCount, fV4, fV6)
			continue
		}
		t.Logf("OTG peer %q received all %d prefixes", n.otgPeer, len(learned))
	}
}

func minNLRIBytes(isV4 bool) int {
	if isV4 {
		// Each /24 NLRI encodes 1 length byte + 3 prefix bytes.
		return routeCount * 4
	}
	// Each /64 NLRI encodes 1 length byte + 8 prefix bytes.
	return routeCount * 9
}

func parseCapture(pcap []byte) (map[string]*captureStats, error) {
	r, err := pcapgo.NewReader(bytes.NewReader(pcap))
	if err != nil {
		return nil, err
	}
	r.SetSnaplen(maxSnaplen)

	dut2V4 := netip.MustParseAddr(dut2Port1.IPv4)
	dut2V6 := netip.MustParseAddr(dut2Port1.IPv6)
	rxByAddr := make(map[netip.Addr]string, len(rxNeighbors))
	for _, n := range rxNeighbors {
		rxByAddr[netip.MustParseAddr(n.address)] = n.address
	}
	stats := make(map[string]*captureStats, len(rxNeighbors))

	for {
		data, ci, err := r.ReadPacketData()
		if errors.Is(err, io.EOF) {
			return stats, nil
		}
		if err != nil {
			return stats, err
		}
		pkt := gopacket.NewPacket(data, r.LinkType(), gopacket.Default)
		var src, dst netip.Addr
		var pktLen, ipHdrLen int
		var isV4, v4Frag, v6Frag, v4DF, v6DirectTCP bool

		switch nl := pkt.NetworkLayer().(type) {
		case *layers.IPv4:
			src, _ = netip.AddrFromSlice(nl.SrcIP)
			dst, _ = netip.AddrFromSlice(nl.DstIP)
			isV4 = true
			pktLen = int(nl.Length)
			ipHdrLen = int(nl.IHL) * 4
			v4Frag = nl.Flags&layers.IPv4MoreFragments != 0 || nl.FragOffset != 0
			v4DF = nl.Flags&layers.IPv4DontFragment != 0
		case *layers.IPv6:
			src, _ = netip.AddrFromSlice(nl.SrcIP)
			dst, _ = netip.AddrFromSlice(nl.DstIP)
			pktLen = int(nl.Length) + 40
			ipHdrLen = 40
			v6DirectTCP = nl.NextHeader == layers.IPProtocolTCP
			v6Frag = pkt.Layer(layers.LayerTypeIPv6Fragment) != nil
		default:
			continue
		}
		src, dst = src.Unmap(), dst.Unmap()
		if (isV4 && src != dut2V4) || (!isV4 && src != dut2V6) {
			continue
		}
		rxKey, ok := rxByAddr[dst]
		if !ok {
			continue
		}

		// Record any IP fragments between DUT2 and an Rx peer even if a
		// non-initial fragment lacks a TCP header.
		s := stats[rxKey]
		if s == nil {
			s = &captureStats{}
			stats[rxKey] = s
		}
		if v4Frag {
			s.v4Fragments++
		}
		if v6Frag {
			s.v6Fragments++
		}
		tcp, ok := pkt.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok || (tcp.SrcPort != bgpPort && tcp.DstPort != bgpPort) {
			continue
		}
		if tcp.SYN {
			kind := "SYN"
			if tcp.ACK {
				kind = "SYN-ACK"
			}
			mss := "none"
			for _, opt := range tcp.Options {
				if opt.OptionType == layers.TCPOptionKindMSS && len(opt.OptionData) == 2 {
					mss = fmt.Sprintf("%d", binary.BigEndian.Uint16(opt.OptionData))
				}
			}
			s.synMSS = append(s.synMSS, fmt.Sprintf("%s:%s", kind, mss))
		}
		s.maxPacketBytes = max(s.maxPacketBytes, pktLen)
		payload := len(tcp.Payload)
		if ci.CaptureLength < ci.Length && (isV4 || v6DirectTCP) {
			payload = pktLen - ipHdrLen - int(tcp.DataOffset)*4
		}
		if payload > 0 {
			s.maxPayloadBytes = max(s.maxPayloadBytes, payload)
			s.tcpPayloadBytes += payload
			s.payloadSegments++
			if isV4 && !v4DF {
				s.v4MissingDF++
			}
		}
	}
}
