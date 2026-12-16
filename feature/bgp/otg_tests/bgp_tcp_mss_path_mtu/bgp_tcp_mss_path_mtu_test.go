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

// Package bgp_tcp_mss_path_mtu_test implements RT-1.21: neighbor-level BGP TCP
// MSS (RT-1.21.1, directly connected on DUT1) and neighbor-level BGP PMTUD
// (RT-1.21.2, across DUT1 acting as a stateless L3 MTU bottleneck to DUT2).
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
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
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
//	ATE port-1 <-> DUT1 port-1 [DUT1 port-2 <-> DUT2 port-1]
//
// RT-1.21.1 peers the emulated ATE devices directly with DUT1:port1 (1-hop
// eBGP and iBGP) to verify default TCP MSS telemetry and neighbor-level
// transport/{config,state}/tcp-mss = 4096 at MTU 5040.
//
// RT-1.21.2 tears down DUT1 BGP and peers the same ATE devices with DUT2:port1
// across stateless L3 transit router DUT1, shrinking DUT1:port1 IPv4/IPv6 L3
// MTU symmetrically to 1440 bytes to verify neighbor-level PMTUD.

const (
	bgpName    = "BGP"
	feederPG   = "FEEDER-PEERS"
	ibgpPG     = "IBGP-PEERS"
	ebgpPG     = "EBGP-PEERS"
	policyName = "ACCEPT-ALL"

	dutAS       = 64500
	ateEBGPAS   = 64501
	ateFeederAS = 64502

	ateSubnetV4 = "192.0.2.0/29"
	ateSubnetV6 = "2001:db8:1::/125"
	atePlenV4   = 29
	atePlenV6   = 125
	linkPlenV4  = 30
	linkPlenV6  = 126

	mtuDefault     uint16 = 1500
	jumboMTU       uint16 = 5040
	mtuBottleneck  uint16 = 1440
	mssNeighbor    uint16 = 4096
	ethernetHeader        = 14

	minDefaultMSSIPv4 = 536
	minDefaultMSSIPv6 = 1220
	headersIPv4       = 40
	headersIPv6       = 60

	// DUT2 packets with PMTUD enabled must exceed 1280 bytes so the DUT proves
	// it discovered the stepped-down path MTU rather than falling back to a
	// minimum default MSS (536 for IPv4, 1240/1220 for 1280-byte floor).
	minPMTUDPacket = 1280
	bgpPort        = 179
	ebgpHopTTL     = 2
	maxSnaplen     = 1 << 18

	routeCount   = 2000
	v4RouteStart = "100.64.0.0/24"
	v6RouteStart = "2001:db8:100::/64"
	v4RouteName  = "ateFeeder.v4.routes"
	v6RouteName  = "ateFeeder.v6.routes"

	stateTimeout    = time.Minute
	protocolTimeout = 3 * time.Minute
	holdTimeout     = 5 * time.Minute
	monitorTimeout  = 20 * time.Minute
	resetWindow     = 30 * time.Second

	// Some hardware ATEs record port captures only while their traffic engine
	// transmits, so the capture filler flow runs for the whole capture. Its
	// unowned unicast destination MAC makes DUT1 drop the frames on ingress, so
	// the BGP sessions under test are unaffected.
	fillerFlowName = "captureFiller"
	fillerSrcMAC   = "02:00:01:01:01:fe"
	fillerDstMAC   = "02:00:01:01:01:ff"
	fillerSrcIPv4  = "198.51.100.1"
	fillerDstIPv4  = "198.51.100.2"
	fillerPPS      = 10
)

type bgpNeighbor struct {
	address   string
	peerGroup string
	peerAS    uint32
	otgPeer   string
	isV4      bool
	isEBGP    bool
}

func (n bgpNeighbor) afiSafi() oc.E_BgpTypes_AFI_SAFI_TYPE {
	if n.isV4 {
		return oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST
	}
	return oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST
}

func (n bgpNeighbor) String() string {
	kind := "iBGP"
	if n.isEBGP {
		kind = "eBGP"
	}
	fam := "IPv6"
	if n.isV4 {
		fam = "IPv4"
	}
	return fmt.Sprintf("%s %s neighbor %s", kind, fam, n.address)
}

type ateDeviceSpec struct {
	attr   *attrs.Attributes
	asn    uint32
	isEBGP bool
	feeder bool
	v4Peer string
	v6Peer string
}

type synOption struct {
	kind   string
	mss    uint16
	hasMSS bool
	desc   string
}

type captureStats struct {
	maxPacketBytes  int
	maxPayloadBytes int
	v4Fragments     int
	v6Fragments     int
	v4MissingDF     int
	tcpPayloadBytes int
	payloadSegments int
	toDUTSegments   int
	toDUTMaxPayload int
	syns            []synOption
	oversized       []string
}

var (
	dut1Port1 = attrs.Attributes{
		Desc:    "DUT1 port-1 to ATE port-1",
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
		Desc:    "DUT2 port-1 to DUT1 port-2",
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
		{attr: &ateIBGPRx, asn: dutAS, v4Peer: "ateIBGPRx.v4.bgp", v6Peer: "ateIBGPRx.v6.bgp"},
		{attr: &ateEBGPRx, asn: ateEBGPAS, isEBGP: true, v4Peer: "ateEBGPRx.v4.bgp", v6Peer: "ateEBGPRx.v6.bgp"},
	}

	feederV4 = bgpNeighbor{address: ateFeeder.IPv4, peerGroup: feederPG, peerAS: ateFeederAS, otgPeer: "ateFeeder.v4.bgp", isV4: true, isEBGP: true}
	feederV6 = bgpNeighbor{address: ateFeeder.IPv6, peerGroup: feederPG, peerAS: ateFeederAS, otgPeer: "ateFeeder.v6.bgp", isEBGP: true}
	ibgpV4   = bgpNeighbor{address: ateIBGPRx.IPv4, peerGroup: ibgpPG, peerAS: dutAS, otgPeer: "ateIBGPRx.v4.bgp", isV4: true}
	ibgpV6   = bgpNeighbor{address: ateIBGPRx.IPv6, peerGroup: ibgpPG, peerAS: dutAS, otgPeer: "ateIBGPRx.v6.bgp"}
	ebgpV4   = bgpNeighbor{address: ateEBGPRx.IPv4, peerGroup: ebgpPG, peerAS: ateEBGPAS, otgPeer: "ateEBGPRx.v4.bgp", isV4: true, isEBGP: true}
	ebgpV6   = bgpNeighbor{address: ateEBGPRx.IPv6, peerGroup: ebgpPG, peerAS: ateEBGPAS, otgPeer: "ateEBGPRx.v6.bgp", isEBGP: true}

	allNeighbors    = []bgpNeighbor{feederV4, feederV6, ibgpV4, ibgpV6, ebgpV4, ebgpV6}
	feederNeighbors = []bgpNeighbor{feederV4, feederV6}
	rxNeighbors     = []bgpNeighbor{ibgpV4, ibgpV6, ebgpV4, ebgpV6}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// TestBGPTCPMSSAndPMTUD validates neighbor-level BGP TCP MSS (RT-1.21.1) and
// neighbor-level BGP PMTUD (RT-1.21.2) on TESTBED_DUT_DUT_ATE_2LINKS.
func TestBGPTCPMSSAndPMTUD(t *testing.T) {
	dut1 := ondatra.DUT(t, "dut1")
	dut2 := ondatra.DUT(t, "dut2")
	ate := ondatra.ATE(t, "ate")

	t.Log("Initial Setup: configure DUT1 and DUT2 interfaces at default MTU")
	configureDUTInterfaces(t, dut1, []*attrs.Attributes{&dut1Port1, &dut1Port2})
	configureDUTInterfaces(t, dut2, []*attrs.Attributes{&dut2Port1})
	// Await the inter-DUT link after both DUTs are configured; dut1:port1 faces
	// the ATE and only comes up (and populates address state on hardware) after
	// OTG pushes config.
	awaitInterfaceReady(t, dut1, &dut1Port2)
	awaitInterfaceReady(t, dut2, &dut2Port1)

	t.Run("RT-1.21.1: Neighbor-level TCP MSS", func(t *testing.T) {
		testNeighborTCPMSS(t, dut1, ate)
	})
	t.Run("RT-1.21.2: Neighbor-level PMTUD", func(t *testing.T) {
		testNeighborPMTUD(t, dut1, dut2, ate)
	})
}

func testNeighborTCPMSS(t *testing.T, dut1 *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	o := ate.OTG()
	port1Name := dut1.Port(t, dut1Port1.Name).Name()

	t.Cleanup(func() {
		t.Logf("Cleanup: delete DUT1 routing policy %s", policyName)
		gnmi.Delete(t, dut1, gnmi.OC().RoutingPolicy().PolicyDefinition(policyName).Config())
	})
	configureRoutingPolicy(t, dut1)

	t.Cleanup(func() {
		t.Log("Cleanup: delete DUT1 BGP configuration")
		gnmi.Delete(t, dut1, bgpProtoPath(dut1).Config())
	})
	gnmi.Replace(t, dut1, bgpProtoPath(dut1).Config(), buildBGPConfig(dut1, dut1Port1.IPv4, false))

	var otgConfigured bool
	t.Cleanup(func() {
		if !otgConfigured {
			return
		}
		t.Log("Cleanup: stop OTG protocols after RT-1.21.1")
		o.StopProtocols(t)
	})
	cfg, eths := buildOTGConfig(t, ate, dut1Port1.IPv4, dut1Port1.IPv6, uint32(mtuDefault))
	o.PushConfig(t, cfg)
	otgConfigured = true
	o.StartProtocols(t)
	awaitInterfaceReady(t, dut1, &dut1Port1)
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
	awaitEstablished(t, dut1, o, allNeighbors)

	t.Run("Default TCP MSS", func(t *testing.T) {
		if deviations.SkipTCPNegotiatedMSSCheck(dut1) {
			t.Skip("DUT does not report valid default TCP MSS before configuration (deviation skip_tcp_negotiated_mss_check)")
		}
		verifyDefaultTCPMSS(t, dut1, port1Name, rxNeighbors)
	})

	t.Cleanup(func() {
		t.Logf("Cleanup: remove MTU %d from DUT1:%s", jumboMTU, port1Name)
		removeDUTJumboMTU(t, dut1, port1Name)
	})
	t.Logf("Set MTU of DUT1:%s and ATE:port1 to %d bytes", port1Name, jumboMTU)
	setDUTJumboMTU(t, dut1, port1Name)
	o.StopProtocols(t)
	otgConfigured = false
	for _, eth := range eths {
		eth.SetMtu(uint32(jumboMTU))
	}
	o.PushConfig(t, cfg)
	otgConfigured = true
	o.StartProtocols(t)
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
	awaitEstablished(t, dut1, o, allNeighbors)

	beforeApply := establishedTransitions(t, dut1, rxNeighbors)
	for _, n := range rxNeighbors {
		if c, ok := beforeApply[n.address]; ok {
			t.Logf("DUT1 %v: state/established-transitions before MSS config = %d", n, c)
		} else {
			t.Logf("DUT1 %v: state/established-transitions before MSS config not reported", n)
		}
	}

	t.Cleanup(func() {
		t.Log("Cleanup: remove transport/config/tcp-mss from DUT1 Rx neighbors")
		setNeighborTCPMSS(t, dut1, rxNeighbors, 0, true)
	})
	t.Logf("Configure transport/config/tcp-mss = %d on DUT1 Rx neighbors", mssNeighbor)
	setNeighborTCPMSS(t, dut1, rxNeighbors, mssNeighbor, false)
	reportSessionResets(t, dut1, rxNeighbors, beforeApply)

	bringDownPeers(t, dut1, rxNeighbors)
	awaitEstablished(t, dut1, o, feederNeighbors)

	t.Cleanup(func() {
		t.Log("Cleanup: withdraw Feeder prefixes")
		controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
	})
	t.Logf("Advertise %d IPv4 and %d IPv6 prefixes from Feeder peers", routeCount, routeCount)
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.ADVERTISE)
	awaitDUTReceivedPrefixes(t, dut1, feederNeighbors, routeCount)

	// OTG requires all BGP peers on a port to be either passive or active, so
	// the handshake roles are tested in two passes over all four Rx neighbors
	// rather than split across them.
	t.Cleanup(func() {
		t.Log("Cleanup: remove transport/config/passive-mode from DUT1 Rx neighbors")
		setNeighborPassive(t, dut1, rxNeighbors, nil)
	})
	t.Log("Pass 1: configure transport/config/passive-mode on DUT1 Rx neighbors; the ATE peers open the connections")
	setNeighborPassive(t, dut1, rxNeighbors, ygot.Bool(true))
	t.Run("DUT passive (SYN-ACK)", func(t *testing.T) {
		verifyMSSPass(t, dut1, ate, "SYN-ACK")
	})

	t.Run("DUT active (SYN)", func(t *testing.T) {
		t.Log("Pass 2: remove passive-mode from DUT1 Rx neighbors and set all ATE BGP peers passive; DUT1 opens the connections")
		bringDownPeers(t, dut1, rxNeighbors)
		setNeighborPassive(t, dut1, rxNeighbors, nil)
		o.StopProtocols(t)
		otgConfigured = false
		setOTGBGPPassive(cfg, true)
		o.PushConfig(t, cfg)
		otgConfigured = true
		o.StartProtocols(t)
		controlRoutes(t, o, gosnappi.StateProtocolRouteState.ADVERTISE)
		awaitEstablished(t, dut1, o, feederNeighbors)
		awaitDUTReceivedPrefixes(t, dut1, feederNeighbors, routeCount)
		verifyMSSPass(t, dut1, ate, "SYN")
	})
}

// verifyMSSPass re-enables the disabled Rx neighbors on DUT1 while capturing
// on ATE port1, then verifies tcp-mss state, prefix delivery without flaps,
// and that DUT1 sent wantKind ("SYN" or "SYN-ACK") with the configured MSS.
func verifyMSSPass(t *testing.T, dut1 *ondatra.DUTDevice, ate *ondatra.ATEDevice, wantKind string) {
	t.Helper()
	o := ate.OTG()
	before := establishedTransitions(t, dut1, allNeighbors)
	stopCapture := startCaptureWithFiller(t, o)

	stopMonitor := monitorSessions(t, dut1)
	setDUTBGPPeersEnabled(t, dut1, rxNeighbors, true)
	awaitEstablished(t, dut1, o, rxNeighbors)
	base := transitionsBaseline(t, dut1, before)

	t.Run("Neighbor TCP MSS state", func(t *testing.T) {
		verifyNeighborTCPMSS(t, dut1, rxNeighbors, mssNeighbor)
	})
	t.Run("Received prefixes", func(t *testing.T) {
		awaitReceivedPrefixes(t, dut1, o, rxNeighbors)
		verifyNoExtraFlaps(t, dut1, base, stopMonitor(t))
	})

	stopCapture(t)
	t.Run("Capture", func(t *testing.T) {
		pcap := o.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(ate.Port(t, "port1").ID()))
		stats, err := parseCapture(pcap, dut1Port1.IPv4, dut1Port1.IPv6, int(mssNeighbor))
		if err != nil {
			t.Fatalf("parseCapture(ate:port1) returned error %v, want nil", err)
		}
		verifyMSSCapture(t, stats, rxNeighbors, mssNeighbor, wantKind)
	})
}

func testNeighborPMTUD(t *testing.T, dut1, dut2 *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	o := ate.OTG()

	t.Cleanup(func() {
		b := &gnmi.SetBatch{}
		gnmi.BatchDelete(b, staticPath(dut2).Static(ateSubnetV4).Config())
		gnmi.BatchDelete(b, staticPath(dut2).Static(ateSubnetV6).Config())
		b.Set(t, dut2)
	})
	configureStaticRoutes(t, dut2)

	t.Cleanup(func() {
		gnmi.Delete(t, dut2, gnmi.OC().RoutingPolicy().PolicyDefinition(policyName).Config())
	})
	configureRoutingPolicy(t, dut2)

	t.Cleanup(func() {
		gnmi.Delete(t, dut2, bgpProtoPath(dut2).Config())
	})
	gnmi.Replace(t, dut2, bgpProtoPath(dut2).Config(), buildBGPConfig(dut2, dut2Port1.IPv4, true))

	var otgConfigured bool
	t.Cleanup(func() {
		if !otgConfigured {
			return
		}
		t.Log("Cleanup: stop OTG protocols after RT-1.21.2")
		o.StopProtocols(t)
	})
	cfg, _ := buildOTGConfig(t, ate, dut2Port1.IPv4, dut2Port1.IPv6, uint32(mtuDefault))
	o.PushConfig(t, cfg)
	otgConfigured = true
	o.StartProtocols(t)
	awaitInterfaceReady(t, dut1, &dut1Port1)
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
	awaitEstablished(t, dut2, o, allNeighbors)

	// Bring Rx peers down and pre-load Feeder prefixes while DUT1:port1 is at
	// default 1500B MTU so ingress 1500B UPDATEs from ATE are never dropped by
	// DUT1. LIFO cleanup restores default L3 MTU before withdrawing Feeder
	// routes.
	bringDownPeers(t, dut2, rxNeighbors)
	t.Cleanup(func() {
		controlRoutes(t, o, gosnappi.StateProtocolRouteState.WITHDRAW)
	})
	controlRoutes(t, o, gosnappi.StateProtocolRouteState.ADVERTISE)
	awaitDUTReceivedPrefixes(t, dut2, feederNeighbors, routeCount)

	t.Cleanup(func() {
		setPortL3MTU(t, dut1, dut1.Port(t, dut1Port1.Name), 0)
	})
	setPortL3MTU(t, dut1, dut1.Port(t, dut1Port1.Name), mtuBottleneck)

	enabled := true
	t.Cleanup(func() {
		setNeighborPMTUD(t, dut2, rxNeighbors, nil)
	})
	setNeighborPMTUD(t, dut2, rxNeighbors, &enabled)

	before := establishedTransitions(t, dut2, allNeighbors)
	stopCapture := startCaptureWithFiller(t, o)

	stopMonitor := monitorSessions(t, dut2)
	setDUTBGPPeersEnabled(t, dut2, rxNeighbors, true)
	awaitEstablished(t, dut2, o, rxNeighbors)
	base := transitionsBaseline(t, dut2, before)

	t.Run("Neighbor PMTUD state", func(t *testing.T) {
		verifyNeighborPMTUD(t, dut2, rxNeighbors)
	})
	t.Run("Received prefixes", func(t *testing.T) {
		awaitReceivedPrefixes(t, dut2, o, rxNeighbors)
		verifyNoExtraFlaps(t, dut2, base, stopMonitor(t))
	})

	stopCapture(t)
	t.Run("Capture", func(t *testing.T) {
		pcap := o.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(ate.Port(t, "port1").ID()))
		stats, err := parseCapture(pcap, dut2Port1.IPv4, dut2Port1.IPv6, 0)
		if err != nil {
			t.Fatalf("parseCapture(ate:port1) returned error %v, want nil", err)
		}
		verifyPMTUDCapture(t, stats, rxNeighbors, mtuBottleneck)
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

func onChange(dut *ondatra.DUTDevice) *gnmi.Opts {
	return dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
}

func applyFrBreakoutFix(dut *ondatra.DUTDevice, p *ondatra.Port, intf *oc.Interface) {
	if !deviations.FrBreakoutFix(dut) || p.PMD() != ondatra.PMD100GBASEFR || intf == nil {
		return
	}
	e := intf.GetOrCreateEthernet()
	e.SetAutoNegotiate(false)
	e.SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
	e.SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
}

func configureDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice, ports []*attrs.Attributes) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	names := make([]string, 0, len(ports))
	for _, a := range ports {
		names = append(names, dut.Port(t, a.Name).Name())
	}
	snapshot := cfgplugins.SnapshotInterfacesConfig(t, dut, names)
	for _, a := range ports {
		p := dut.Port(t, a.Name)
		if snap := snapshot[p.Name()]; snap != nil && snap.GetEthernet().GetPortSpeed() == oc.IfEthernet_ETHERNET_SPEED_UNSET {
			applyFrBreakoutFix(dut, p, snap)
		}
	}
	restore := cfgplugins.RestoreInterfacesConfig(t, dut, &gnmi.SetBatch{}, snapshot)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, name := range names {
			niIntf := gnmi.OC().NetworkInstance(ni).Interface(name + ".0")
			if _, ok := gnmi.Lookup(t, dut, niIntf.Config()).Val(); !ok {
				gnmi.BatchDelete(restore, niIntf.Config())
			}
		}
	}
	t.Cleanup(func() {
		t.Logf("Cleanup: restore pre-test interface config on %s", dut.Name())
		restore.Set(t, dut)
	})

	b := &gnmi.SetBatch{}
	for _, a := range ports {
		p := dut.Port(t, a.Name)
		intf := a.NewOCInterface(p.Name(), dut)
		applyFrBreakoutFix(dut, p, intf)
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
			fptest.AssignToNetworkInstance(t, dut, p.Name(), ni, 0)
		}
	}
}

func awaitInterfaceReady(t *testing.T, dut *ondatra.DUTDevice, a *attrs.Attributes) {
	t.Helper()
	p := dut.Port(t, a.Name)
	intf := gnmi.OC().Interface(p.Name())
	gnmi.Await(t, dut, intf.OperStatus().State(), stateTimeout, oc.Interface_OperStatus_UP)
	sub := intf.Subinterface(0)
	gnmi.Await(t, dut, sub.Ipv4().Address(a.IPv4).PrefixLength().State(), stateTimeout, a.IPv4Len)
	gnmi.Await(t, dut, sub.Ipv6().Address(a.IPv6).PrefixLength().State(), stateTimeout, a.IPv6Len)
}

func setDUTJumboMTU(t *testing.T, dut *ondatra.DUTDevice, port string) {
	t.Helper()
	b := &gnmi.SetBatch{}
	cfgplugins.AddInterfaceMTUOps(b, dut, port, jumboMTU, false)
	b.Set(t, dut)
	awaitDUTMTU(t, dut, port, fmt.Sprint(jumboMTU), true, func(mtu uint32, present bool) bool {
		return present && mtu == uint32(jumboMTU)
	})
}

func removeDUTJumboMTU(t *testing.T, dut *ondatra.DUTDevice, port string) {
	t.Helper()
	b := &gnmi.SetBatch{}
	cfgplugins.AddInterfaceMTUOps(b, dut, port, jumboMTU, true)
	b.Set(t, dut)
	awaitDUTMTU(t, dut, port, "the default MTU", false, func(mtu uint32, present bool) bool {
		return !present || mtu != uint32(jumboMTU)
	})
}

func awaitDUTMTU(t *testing.T, dut *ondatra.DUTDevice, port, want string, fatal bool, match func(mtu uint32, present bool) bool) {
	t.Helper()
	failf := t.Errorf
	if fatal {
		failf = t.Fatalf
	}
	intf := gnmi.OC().Interface(port)
	if deviations.OmitL2MTU(dut) {
		v4 := gnmi.Watch(t, dut, intf.Subinterface(0).Ipv4().Mtu().State(), stateTimeout, func(v *ygnmi.Value[uint16]) bool {
			mtu, ok := v.Val()
			return match(uint32(mtu), ok)
		})
		v6 := gnmi.Watch(t, dut, intf.Subinterface(0).Ipv6().Mtu().State(), stateTimeout, func(v *ygnmi.Value[uint32]) bool {
			mtu, ok := v.Val()
			return match(mtu, ok)
		})
		if got, ok := v4.Await(t); !ok {
			failf("%s:%s subinterface 0 IPv4 MTU state = %s, want %s", dut.Name(), port, valueString(got), want)
		}
		if got, ok := v6.Await(t); !ok {
			failf("%s:%s subinterface 0 IPv6 MTU state = %s, want %s", dut.Name(), port, valueString(got), want)
		}
		return
	}
	w := gnmi.Watch(t, dut, intf.Mtu().State(), stateTimeout, func(v *ygnmi.Value[uint16]) bool {
		mtu, ok := v.Val()
		return match(uint32(mtu), ok)
	})
	if got, ok := w.Await(t); !ok {
		failf("%s:%s interface MTU state = %s, want %s", dut.Name(), port, valueString(got), want)
	}
}

// setPortL3MTU sets IPv4 and IPv6 L3 MTU symmetrically on subinterface 0. A
// value of 0 deletes both L3 MTU overrides so they return to default (>=1500).
// Both families are updated together because single-IP-MTU platforms (e.g.,
// Arista EOS, Nokia SR Linux) reject unequal IPv4 and IPv6 subinterface MTUs.
func setPortL3MTU(t *testing.T, dut *ondatra.DUTDevice, port *ondatra.Port, mtu uint16) {
	t.Helper()
	b := &gnmi.SetBatch{}
	sub := gnmi.OC().Interface(port.Name()).Subinterface(0)
	if mtu == 0 {
		gnmi.BatchDelete(b, sub.Ipv4().Mtu().Config())
		gnmi.BatchDelete(b, sub.Ipv6().Mtu().Config())
	} else {
		gnmi.BatchReplace(b, sub.Ipv4().Mtu().Config(), mtu)
		gnmi.BatchReplace(b, sub.Ipv6().Mtu().Config(), uint32(mtu))
	}
	b.Set(t, dut)

	if mtu == 0 {
		val4, ok := gnmi.Watch(t, dut, sub.Ipv4().Mtu().State(), stateTimeout, func(v *ygnmi.Value[uint16]) bool {
			m, present := v.Val()
			return !present || m >= mtuDefault
		}).Await(t)
		if !ok {
			t.Fatalf("%s:%s ipv4/state/mtu = %s after delete, want absent or >= %d", dut.Name(), port.Name(), valueString(val4), mtuDefault)
		}
		val6, ok := gnmi.Watch(t, dut, sub.Ipv6().Mtu().State(), stateTimeout, func(v *ygnmi.Value[uint32]) bool {
			m, present := v.Val()
			return !present || m >= uint32(mtuDefault)
		}).Await(t)
		if !ok {
			t.Fatalf("%s:%s ipv6/state/mtu = %s after delete, want absent or >= %d", dut.Name(), port.Name(), valueString(val6), mtuDefault)
		}
		return
	}
	gnmi.Await(t, dut, sub.Ipv4().Mtu().State(), stateTimeout, mtu)
	gnmi.Await(t, dut, sub.Ipv6().Mtu().State(), stateTimeout, uint32(mtu))
}

func dutPortMTU(t *testing.T, dut *ondatra.DUTDevice, port string, isV4 bool) uint32 {
	t.Helper()
	intf := gnmi.OC().Interface(port)
	if isV4 {
		if mtu, ok := gnmi.Lookup(t, dut, intf.Subinterface(0).Ipv4().Mtu().State()).Val(); ok && mtu > 0 {
			return uint32(mtu)
		}
	} else {
		if mtu, ok := gnmi.Lookup(t, dut, intf.Subinterface(0).Ipv6().Mtu().State()).Val(); ok && mtu > 0 {
			return mtu
		}
	}
	if mtu, ok := gnmi.Lookup(t, dut, intf.Mtu().State()).Val(); ok && mtu > 0 {
		ipMTU := uint32(mtu)
		if ipMTU > uint32(mtuDefault) {
			ipMTU = max(ipMTU-ethernetHeader, uint32(mtuDefault))
		}
		return ipMTU
	}
	return uint32(mtuDefault)
}

func verifyDefaultTCPMSS(t *testing.T, dut *ondatra.DUTDevice, port string, nbrs []bgpNeighbor) {
	t.Helper()
	for _, n := range nbrs {
		mss, ok := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(n.address).Transport().TcpMss().State()).Val()
		if !ok {
			t.Logf("%s %v: transport/state/tcp-mss absent before configuration, skipped", dut.Name(), n)
			continue
		}
		mtu := dutPortMTU(t, dut, port, n.isV4)
		minMSS, maxMSS := minDefaultMSSIPv6, int(mtu)-headersIPv6
		if n.isV4 {
			minMSS, maxMSS = minDefaultMSSIPv4, int(mtu)-headersIPv4
		}
		if int(mss) < minMSS || int(mss) > maxMSS {
			t.Errorf("%s %v: default transport/state/tcp-mss = %d, want in [%d, %d] (port %s MTU %d)", dut.Name(), n, mss, minMSS, maxMSS, port, mtu)
			continue
		}
		t.Logf("%s %v: default transport/state/tcp-mss = %d (in [%d, %d], port %s MTU %d)", dut.Name(), n, mss, minMSS, maxMSS, port, mtu)
	}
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

// buildBGPConfig constructs the DUT BGP config with per-neighbor AFI-SAFI and
// policy activation (avoiding dual-stack peer-group AFI leakage on IOS-XR).
func buildBGPConfig(dut *ondatra.DUTDevice, routerID string, multihop bool) *oc.NetworkInstance_Protocol {
	d := &oc.Root{}
	proto := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName)
	bgp := proto.GetOrCreateBgp()
	global := bgp.GetOrCreateGlobal()
	global.As = ygot.Uint32(dutAS)
	global.RouterId = ygot.String(routerID)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)

	for name, peerAS := range map[string]uint32{feederPG: ateFeederAS, ibgpPG: dutAS, ebgpPG: ateEBGPAS} {
		pg := bgp.GetOrCreatePeerGroup(name)
		pg.PeerAs = ygot.Uint32(peerAS)
		if deviations.RoutePolicyUnderAFIUnsupported(dut) {
			ap := pg.GetOrCreateApplyPolicy()
			ap.ImportPolicy = []string{policyName}
			ap.ExportPolicy = []string{policyName}
		}
	}

	for _, n := range allNeighbors {
		nbr := bgp.GetOrCreateNeighbor(n.address)
		nbr.PeerGroup = ygot.String(n.peerGroup)
		nbr.PeerAs = ygot.Uint32(n.peerAS)
		nbr.Enabled = ygot.Bool(true)
		af := nbr.GetOrCreateAfiSafi(n.afiSafi())
		af.Enabled = ygot.Bool(true)
		if !deviations.RoutePolicyUnderAFIUnsupported(dut) {
			ap := af.GetOrCreateApplyPolicy()
			ap.ImportPolicy = []string{policyName}
			ap.ExportPolicy = []string{policyName}
		}
		if multihop && n.isEBGP {
			mh := nbr.GetOrCreateEbgpMultihop()
			mh.Enabled = ygot.Bool(true)
			mh.MultihopTtl = ygot.Uint8(ebgpHopTTL)
		}
	}
	return proto
}

func buildOTGConfig(t *testing.T, ate *ondatra.ATEDevice, peerV4, peerV6 string, mtu uint32) (gosnappi.Config, []gosnappi.DeviceEthernet) {
	t.Helper()
	cfg := gosnappi.NewConfig()
	port1 := cfg.Ports().Add().SetName(ate.Port(t, "port1").ID())
	eths := make([]gosnappi.DeviceEthernet, 0, len(ateDevices))

	for _, d := range ateDevices {
		dev := cfg.Devices().Add().SetName(d.attr.Name)
		eth := dev.Ethernets().Add().SetName(d.attr.Name + ".Eth").SetMac(d.attr.MAC).SetMtu(mtu)
		eth.Connection().SetPortName(port1.Name())
		eths = append(eths, eth)
		ip4 := eth.Ipv4Addresses().Add().SetName(d.attr.Name + ".IPv4").SetAddress(d.attr.IPv4).SetGateway(dut1Port1.IPv4).SetPrefix(uint32(d.attr.IPv4Len))
		ip6 := eth.Ipv6Addresses().Add().SetName(d.attr.Name + ".IPv6").SetAddress(d.attr.IPv6).SetGateway(dut1Port1.IPv6).SetPrefix(uint32(d.attr.IPv6Len))

		bgp := dev.Bgp().SetRouterId(d.attr.IPv4)
		asType4 := gosnappi.BgpV4PeerAsType.IBGP
		asType6 := gosnappi.BgpV6PeerAsType.IBGP
		if d.isEBGP {
			asType4 = gosnappi.BgpV4PeerAsType.EBGP
			asType6 = gosnappi.BgpV6PeerAsType.EBGP
		}
		p4 := bgp.Ipv4Interfaces().Add().SetIpv4Name(ip4.Name()).Peers().Add().SetName(d.v4Peer)
		p4.SetPeerAddress(peerV4).SetAsNumber(d.asn).SetAsType(asType4)
		p4.Capability().SetIpv4Unicast(true).SetIpv6Unicast(false)

		p6 := bgp.Ipv6Interfaces().Add().SetIpv6Name(ip6.Name()).Peers().Add().SetName(d.v6Peer)
		p6.SetPeerAddress(peerV6).SetAsNumber(d.asn).SetAsType(asType6)
		p6.Capability().SetIpv4Unicast(false).SetIpv6Unicast(true)

		if !d.feeder {
			p4.LearnedInformationFilter().SetUnicastIpv4Prefix(true)
			p6.LearnedInformationFilter().SetUnicastIpv6Prefix(true)
			continue
		}
		v4Start := netip.MustParsePrefix(v4RouteStart)
		r4 := p4.V4Routes().Add().SetName(v4RouteName).SetNextHopIpv4Address(d.attr.IPv4).
			SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
			SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
		r4.Addresses().Add().SetAddress(v4Start.Addr().String()).SetPrefix(uint32(v4Start.Bits())).SetCount(routeCount)

		v6Start := netip.MustParsePrefix(v6RouteStart)
		r6 := p6.V6Routes().Add().SetName(v6RouteName).SetNextHopIpv6Address(d.attr.IPv6).
			SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
			SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
		r6.Addresses().Add().SetAddress(v6Start.Addr().String()).SetPrefix(uint32(v6Start.Bits())).SetCount(routeCount)
	}

	cfg.Captures().Add().SetName(port1.Name() + ".capture").SetPortNames([]string{port1.Name()}).SetFormat(gosnappi.CaptureFormat.PCAP)
	filler := cfg.Flows().Add().SetName(fillerFlowName)
	filler.TxRx().Port().SetTxName(port1.Name())
	filler.Rate().SetPps(fillerPPS)
	filler.Duration().Continuous()
	fillerEth := filler.Packet().Add().Ethernet()
	fillerEth.Src().SetValue(fillerSrcMAC)
	fillerEth.Dst().SetValue(fillerDstMAC)
	fillerIP := filler.Packet().Add().Ipv4()
	fillerIP.Src().SetValue(fillerSrcIPv4)
	fillerIP.Dst().SetValue(fillerDstIPv4)
	return cfg, eths
}

// startCaptureWithFiller starts the ATE port1 capture and then the capture
// filler flow. The returned function stops the filler flow before the capture;
// it is also registered as a cleanup and runs at most once.
func startCaptureWithFiller(t *testing.T, o *otg.OTG) func(*testing.T) {
	t.Helper()
	cs := otgutils.StartCapture(t, o)
	stopped := false
	stop := func(t *testing.T) {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		o.StopTraffic(t)
		otgutils.StopCapture(t, o, cs)
	}
	t.Cleanup(func() { stop(t) })
	o.StartTraffic(t)
	return stop
}

// setOTGBGPPassive sets passive mode on every BGP peer in cfg. OTG requires
// all BGP peers on a port to be either passive or active.
func setOTGBGPPassive(cfg gosnappi.Config, passive bool) {
	for _, dev := range cfg.Devices().Items() {
		for _, intf := range dev.Bgp().Ipv4Interfaces().Items() {
			for _, peer := range intf.Peers().Items() {
				peer.Advanced().SetPassiveMode(passive)
			}
		}
		for _, intf := range dev.Bgp().Ipv6Interfaces().Items() {
			for _, peer := range intf.Peers().Items() {
				peer.Advanced().SetPassiveMode(passive)
			}
		}
	}
}

// setNeighborPassive sets transport/config/passive-mode on nbrs, or deletes
// it when v is nil.
func setNeighborPassive(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, v *bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, n := range nbrs {
		p := bgpPath(dut).Neighbor(n.address).Transport().PassiveMode().Config()
		if v == nil {
			gnmi.BatchDelete(b, p)
		} else {
			gnmi.BatchReplace(b, p, *v)
		}
	}
	b.Set(t, dut)
}

func controlRoutes(t *testing.T, o *otg.OTG, state gosnappi.StateProtocolRouteStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Protocol().Route().SetNames([]string{v4RouteName, v6RouteName}).SetState(state)
	o.SetControlState(t, cs)
}

func setDUTBGPPeersEnabled(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, enabled bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, n := range nbrs {
		gnmi.BatchReplace(b, bgpPath(dut).Neighbor(n.address).Enabled().Config(), enabled)
	}
	b.Set(t, dut)
}

func setNeighborTCPMSS(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, mss uint16, isDelete bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	for _, n := range nbrs {
		p := bgpPath(dut).Neighbor(n.address).Transport().TcpMss().Config()
		if isDelete {
			gnmi.BatchDelete(b, p)
		} else {
			gnmi.BatchReplace(b, p, mss)
		}
	}
	b.Set(t, dut)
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

func verifyNeighborTCPMSS(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, want uint16) {
	t.Helper()
	watchers := make([]*gnmi.Watcher[uint16], len(nbrs))
	for i, n := range nbrs {
		watchers[i] = gnmi.Watch(t, onChange(dut), bgpPath(dut).Neighbor(n.address).Transport().TcpMss().State(), stateTimeout, func(v *ygnmi.Value[uint16]) bool {
			got, ok := v.Val()
			return ok && got == want
		})
	}
	for i, w := range watchers {
		if got, ok := w.Await(t); !ok {
			t.Errorf("%s %v: transport/state/tcp-mss = %s, want %d", dut.Name(), nbrs[i], valueString(got), want)
		}
	}
}

func verifyNeighborPMTUD(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor) {
	t.Helper()
	watchers := make([]*gnmi.Watcher[bool], len(nbrs))
	for i, n := range nbrs {
		watchers[i] = gnmi.Watch(t, dut, bgpPath(dut).Neighbor(n.address).Transport().MtuDiscovery().State(), stateTimeout, func(v *ygnmi.Value[bool]) bool {
			got, ok := v.Val()
			return ok && got
		})
	}
	for i, w := range watchers {
		if got, ok := w.Await(t); !ok {
			t.Errorf("%s %v: transport/state/mtu-discovery = %s, want true", dut.Name(), nbrs[i], valueString(got))
		}
	}
}

func neighborOfPath(p *gpb.Path, nbrs []bgpNeighbor) (bgpNeighbor, bool) {
	for _, e := range p.GetElem() {
		if e.GetName() != "neighbor" {
			continue
		}
		addr, err := netip.ParseAddr(e.GetKey()["neighbor-address"])
		if err != nil {
			return bgpNeighbor{}, false
		}
		for _, n := range nbrs {
			if netip.MustParseAddr(n.address) == addr {
				return n, true
			}
		}
	}
	return bgpNeighbor{}, false
}

func reportSessionResets(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, before map[string]uint64) {
	t.Helper()
	t.Logf("Record whether applying TCP MSS resets sessions within %v (informational only)", resetWindow)
	left := map[string]bool{}
	gnmi.WatchAll(t, onChange(dut), bgpPath(dut).NeighborAny().SessionState().State(), resetWindow, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		if s, ok := v.Val(); ok && s != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
			if n, ok := neighborOfPath(v.Path, nbrs); ok {
				left[n.address] = true
			}
		}
		return len(left) == len(nbrs)
	}).Await(t)
	after := establishedTransitions(t, dut, nbrs)
	for _, n := range nbrs {
		transitions, changed := "not reported", false
		if b, okB := before[n.address]; okB {
			if a, okA := after[n.address]; okA {
				transitions, changed = fmt.Sprintf("%d before, %d after", b, a), a != b
			}
		}
		result := "did not reset"
		if left[n.address] || changed {
			result = "reset"
		}
		t.Logf("%s %v: applying MSS %s the session (left ESTABLISHED: %t; established-transitions: %s)", dut.Name(), n, result, left[n.address], transitions)
	}
}

// monitorSessions records every neighbor whose session-state leaves
// ESTABLISHED after it has been seen ESTABLISHED. It can be started while some
// neighbors are still down: their initial non-ESTABLISHED states are not
// counted, so sessions are watched from the moment they first come up.
func monitorSessions(t *testing.T, dut *ondatra.DUTDevice) func(*testing.T) []bgpNeighbor {
	t.Helper()
	start := time.Now()
	up := map[string]bool{}
	left := map[string]bool{}
	w := gnmi.WatchAll(t, onChange(dut), bgpPath(dut).NeighborAny().SessionState().State(), monitorTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		n, ok := neighborOfPath(v.Path, allNeighbors)
		if !ok {
			return false
		}
		if s, present := v.Val(); present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED {
			up[n.address] = true
		} else if up[n.address] {
			left[n.address] = true
		}
		return false
	})
	t.Cleanup(w.Cancel)
	return func(t *testing.T) []bgpNeighbor {
		t.Helper()
		w.Cancel()
		w.Await(t)
		if elapsed := time.Since(start); elapsed >= monitorTimeout {
			t.Errorf("%s session-state monitor expired after %v (limit %v), flaps after expiry were not observed", dut.Name(), elapsed, monitorTimeout)
		}
		var out []bgpNeighbor
		for _, n := range allNeighbors {
			if left[n.address] {
				out = append(out, n)
			}
		}
		return out
	}
}

// transitionsBaseline returns the established-transitions baseline for all
// neighbors, given counters read before the Rx neighbors were re-enabled.
// Feeder neighbors stay up, so their earlier values are kept. Rx counters are
// read again once the Rx sessions are ESTABLISHED, waiting for each counter to
// be reported, because some targets do not report it while a neighbor is
// disabled. Where an Rx counter was reported before re-enable, it must have
// grown by exactly one, so a flap while the session was coming up is caught.
func transitionsBaseline(t *testing.T, dut *ondatra.DUTDevice, before map[string]uint64) map[string]uint64 {
	t.Helper()
	base := make(map[string]uint64, len(allNeighbors))
	for _, n := range feederNeighbors {
		if c, ok := before[n.address]; ok {
			base[n.address] = c
		}
	}
	for _, n := range rxNeighbors {
		b, hadBefore := before[n.address]
		got, ok := gnmi.Watch(t, dut, bgpPath(dut).Neighbor(n.address).EstablishedTransitions().State(), stateTimeout, func(v *ygnmi.Value[uint64]) bool {
			c, present := v.Val()
			return present && (!hadBefore || c > b)
		}).Await(t)
		if !ok || got == nil {
			t.Fatalf("%s %v: established-transitions = %s after session ESTABLISHED, want reported (before re-enable: present=%t, value=%d)", dut.Name(), n, valueString(got), hadBefore, b)
		}
		c, _ := got.Val()
		if hadBefore && c != b+1 {
			t.Errorf("%s %v: established-transitions = %d after re-enable, want %d (no flaps while the session came up)", dut.Name(), n, c, b+1)
		}
		base[n.address] = c
	}
	return base
}

func verifyNoExtraFlaps(t *testing.T, dut *ondatra.DUTDevice, before map[string]uint64, left []bgpNeighbor) {
	t.Helper()
	for _, n := range left {
		t.Errorf("%s %v: session-state left ESTABLISHED during prefix transfer, want no flaps", dut.Name(), n)
	}
	after := establishedTransitions(t, dut, allNeighbors)
	for _, n := range allNeighbors {
		b, okB := before[n.address]
		a, okA := after[n.address]
		if !okB || !okA {
			t.Errorf("%s %v: established-transitions presence (before=%t, after=%t), want (true, true)", dut.Name(), n, okB, okA)
		} else if a != b {
			t.Errorf("%s %v: established-transitions = %d, want %d (no extra flaps during route transfer)", dut.Name(), n, a, b)
		}
		if got, ok := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(n.address).SessionState().State()).Val(); !ok || got != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
			t.Errorf("%s %v: session-state = (%v, present=%t), want ESTABLISHED", dut.Name(), n, got, ok)
		}
	}
}

func bringDownPeers(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor) {
	t.Helper()
	if len(nbrs) > 0 {
		setDUTBGPPeersEnabled(t, dut, nbrs, false)
	}
	for _, n := range nbrs {
		path := bgpPath(dut).Neighbor(n.address).SessionState().State()
		_, ok := gnmi.Watch(t, onChange(dut), path, holdTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			s, present := v.Val()
			return !present || s != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			t.Fatalf("%s BGP neighbor %q stayed ESTABLISHED for %v after disabling neighbor", dut.Name(), n.address, holdTimeout)
		}
	}
}

func awaitEstablished(t *testing.T, dut *ondatra.DUTDevice, o *otg.OTG, nbrs []bgpNeighbor) {
	t.Helper()
	for _, n := range nbrs {
		_, ok := gnmi.Watch(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State(), protocolTimeout, func(v *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) bool {
			s, present := v.Val()
			return present && s == otgtelemetry.BgpPeer_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			got, _ := gnmi.Lookup(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State()).Val()
			logEstablishmentDiagnostics(t, dut, o)
			t.Fatalf("OTG BGP peer %q session-state = %v after %v, want ESTABLISHED", n.otgPeer, got, protocolTimeout)
		}
	}
	for _, n := range nbrs {
		path := bgpPath(dut).Neighbor(n.address).SessionState().State()
		_, ok := gnmi.Watch(t, onChange(dut), path, protocolTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			s, present := v.Val()
			return present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			got, _ := gnmi.Lookup(t, dut, path).Val()
			logEstablishmentDiagnostics(t, dut, o)
			t.Fatalf("%s BGP neighbor %q session-state = %v after %v, want ESTABLISHED", dut.Name(), n.address, got, protocolTimeout)
		}
	}
}

func logEstablishmentDiagnostics(t *testing.T, dut *ondatra.DUTDevice, o *otg.OTG) {
	t.Helper()
	for _, n := range allNeighbors {
		os, ok := gnmi.Lookup(t, o, gnmi.OTG().BgpPeer(n.otgPeer).SessionState().State()).Val()
		ds, dok := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(n.address).SessionState().State()).Val()
		t.Logf("BGP diag %s (%s): otg=(%v,%t) %s=(%v,%t)", n.address, n.peerGroup, os, ok, dut.Name(), ds, dok)
	}
}

func establishedTransitions(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor) map[string]uint64 {
	t.Helper()
	m := make(map[string]uint64, len(nbrs))
	for _, n := range nbrs {
		if c, ok := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(n.address).EstablishedTransitions().State()).Val(); ok {
			m[n.address] = c
		}
	}
	return m
}

func awaitDUTReceivedPrefixes(t *testing.T, dut *ondatra.DUTDevice, nbrs []bgpNeighbor, want uint32) {
	t.Helper()
	for _, n := range nbrs {
		path := bgpPath(dut).Neighbor(n.address).AfiSafi(n.afiSafi()).Prefixes().Received().State()
		got, ok := gnmi.Watch(t, dut, path, protocolTimeout, func(v *ygnmi.Value[uint32]) bool {
			c, present := v.Val()
			return present && c == want
		}).Await(t)
		if !ok {
			t.Fatalf("%s neighbor %q (%v) prefixes/received = %s after %v, want %d", dut.Name(), n.address, n.afiSafi(), valueString(got), protocolTimeout, want)
		}
		t.Logf("%s neighbor %q (%v) received %d prefixes", dut.Name(), n.address, n.afiSafi(), want)
	}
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

func awaitReceivedPrefixes(t *testing.T, dut *ondatra.DUTDevice, o *otg.OTG, nbrs []bgpNeighbor) {
	t.Helper()
	wantV4 := expectedPrefixes(v4RouteStart, routeCount)
	wantV6 := expectedPrefixes(v6RouteStart, routeCount)
	for _, n := range nbrs {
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
			fV4, _ := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(feederV4.address).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Prefixes().Received().State()).Val()
			fV6, _ := gnmi.Lookup(t, dut, bgpPath(dut).Neighbor(feederV6.address).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Prefixes().Received().State()).Val()
			t.Errorf("OTG peer %q received %d of %d prefixes within %v, want %d (%s feeder received v4=%d v6=%d)", n.otgPeer, len(learned), routeCount, protocolTimeout, routeCount, dut.Name(), fV4, fV6)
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

// verifyMSSCapture checks the DUT1 side of the captured BGP sessions.
// wantKind is the TCP handshake segment DUT1 must send to every neighbor:
// "SYN" when DUT1 opens the connections, "SYN-ACK" when DUT1 is passive.
func verifyMSSCapture(t *testing.T, stats map[string]*captureStats, nbrs []bgpNeighbor, wantMSS uint16, wantKind string) {
	t.Helper()
	var totalToDUT int
	for _, n := range nbrs {
		s := stats[n.address]
		if s == nil {
			t.Errorf("Capture(%s): found 0 BGP TCP segments, want %s with MSS %d and bulk UPDATE payload", n, wantKind, wantMSS)
			continue
		}
		totalToDUT += s.toDUTSegments
		opts := make([]string, 0, len(s.syns))
		var gotWant int
		for _, syn := range s.syns {
			if syn.kind == wantKind {
				gotWant++
			} else {
				t.Errorf("Capture(%s): DUT1 sent TCP %s (%s), want only %s", n, syn.kind, syn.desc, wantKind)
			}
		}
		if gotWant == 0 {
			t.Errorf("Capture(%s): no TCP %s from DUT1, want %s with MSS option %d", n, wantKind, wantKind, wantMSS)
		}
		for _, syn := range s.syns {
			if !syn.hasMSS {
				opts = append(opts, syn.kind+":none")
				t.Errorf("Capture(%s): TCP %s (%s) has no MSS option, want %d", n, syn.kind, syn.desc, wantMSS)
				continue
			}
			opts = append(opts, fmt.Sprintf("%s:%d", syn.kind, syn.mss))
			if syn.mss != wantMSS {
				t.Errorf("Capture(%s): TCP %s (%s) MSS option = %d, want %d", n, syn.kind, syn.desc, syn.mss, wantMSS)
			}
		}
		t.Logf("Capture DUT1 -> %s (want %s): segments=%d payloadBytes=%d maxPayload=%d toDUTSegments=%d toDUTMaxPayload=%d synMSS=[%s] v4Fragments=%d v6Fragments=%d",
			n.address, wantKind, s.payloadSegments, s.tcpPayloadBytes, s.maxPayloadBytes, s.toDUTSegments, s.toDUTMaxPayload, strings.Join(opts, ", "), s.v4Fragments, s.v6Fragments)
		wantNLRI := minNLRIBytes(n.isV4)
		if s.tcpPayloadBytes < wantNLRI {
			t.Errorf("Capture(%s): tcpPayloadBytes = %d, want >= %d (NLRI for %d prefixes)", n, s.tcpPayloadBytes, wantNLRI, routeCount)
		}
		if len(s.oversized) > 0 {
			t.Errorf("Capture(%s): %d BGP TCP segments exceed %d bytes of payload, want 0; e.g. %s", n, len(s.oversized), wantMSS, strings.Join(s.oversized[:min(len(s.oversized), 5)], "; "))
		}
		if s.v4Fragments != 0 {
			t.Errorf("Capture(%s): v4Fragments = %d, want 0", n, s.v4Fragments)
		}
		if s.v6Fragments != 0 {
			t.Errorf("Capture(%s): v6Fragments = %d, want 0", n, s.v6Fragments)
		}
	}
	if totalToDUT == 0 {
		t.Log("Capture: 0 TCP payload segments observed in the ATE->DUT direction (ATE port captures hold received frames only)")
	}
}

func verifyPMTUDCapture(t *testing.T, stats map[string]*captureStats, nbrs []bgpNeighbor, bottleneckMTU uint16) {
	t.Helper()
	for _, n := range nbrs {
		s := stats[n.address]
		if s == nil {
			t.Errorf("Capture(%s): found 0 BGP TCP packets from DUT2, want packets carrying %d prefixes", n, routeCount)
			continue
		}
		opts := make([]string, 0, len(s.syns))
		for _, syn := range s.syns {
			if syn.hasMSS {
				opts = append(opts, fmt.Sprintf("%s:%d", syn.kind, syn.mss))
			} else {
				opts = append(opts, syn.kind+":none")
			}
		}
		t.Logf("Capture DUT2 -> %s (%s, bottleneck=%d): segments=%d payloadBytes=%d maxPacket=%d maxPayload=%d synMSS=[%s] v4Fragments=%d v6Fragments=%d v4MissingDF=%d",
			n.address, n.peerGroup, bottleneckMTU, s.payloadSegments, s.tcpPayloadBytes, s.maxPacketBytes, s.maxPayloadBytes, strings.Join(opts, ", "), s.v4Fragments, s.v6Fragments, s.v4MissingDF)
		wantNLRI := minNLRIBytes(n.isV4)
		if s.tcpPayloadBytes < wantNLRI {
			t.Errorf("Capture(%s): tcpPayloadBytes = %d, want >= %d (NLRI for %d prefixes)", n, s.tcpPayloadBytes, wantNLRI, routeCount)
		}
		if s.maxPacketBytes <= minPMTUDPacket {
			t.Errorf("Capture(%s): maxPacketBytes = %d, want > %d (discovered ~%d-byte path MTU)", n, s.maxPacketBytes, minPMTUDPacket, bottleneckMTU)
		}
		if s.maxPacketBytes > int(bottleneckMTU) {
			t.Errorf("Capture(%s): maxPacketBytes = %d, want <= %d (DUT1:port1 bottleneck MTU)", n, s.maxPacketBytes, bottleneckMTU)
		}
		if s.v4Fragments != 0 {
			t.Errorf("Capture(%s): v4Fragments = %d, want 0", n, s.v4Fragments)
		}
		if s.v6Fragments != 0 {
			t.Errorf("Capture(%s): v6Fragments = %d, want 0", n, s.v6Fragments)
		}
		if n.isV4 && s.v4MissingDF != 0 {
			t.Errorf("Capture(%s): v4MissingDF = %d, want 0 (RFC 1191 requires DF=1 for IPv4 PMTUD)", n, s.v4MissingDF)
		}
	}
}

// parseCapture decodes BGP TCP packets between (dutV4, dutV6) and rxNeighbors.
// When maxPayloadLimit > 0, segments in either direction exceeding it are
// recorded in stats.oversized.
func parseCapture(pcap []byte, dutV4Str, dutV6Str string, maxPayloadLimit int) (map[string]*captureStats, error) {
	r, err := pcapgo.NewReader(bytes.NewReader(pcap))
	if err != nil {
		return nil, err
	}
	r.SetSnaplen(maxSnaplen)

	dutV4 := netip.MustParseAddr(dutV4Str)
	dutV6 := netip.MustParseAddr(dutV6Str)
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
		var v4FragOffset uint16
		var v4Payload []byte
		var isV4, v4Frag, v4ProtoTCP, v6Frag, v4DF, v6DirectTCP bool

		switch nl := pkt.NetworkLayer().(type) {
		case *layers.IPv4:
			src, _ = netip.AddrFromSlice(nl.SrcIP)
			dst, _ = netip.AddrFromSlice(nl.DstIP)
			isV4 = true
			pktLen = int(nl.Length)
			ipHdrLen = int(nl.IHL) * 4
			v4FragOffset = nl.FragOffset
			v4Frag = nl.Flags&layers.IPv4MoreFragments != 0 || nl.FragOffset != 0
			v4ProtoTCP = nl.Protocol == layers.IPProtocolTCP
			v4Payload = nl.Payload
			v4DF = nl.Flags&layers.IPv4DontFragment != 0
		case *layers.IPv6:
			src, _ = netip.AddrFromSlice(nl.SrcIP)
			dst, _ = netip.AddrFromSlice(nl.DstIP)
			pktLen = int(nl.Length) + 40
			ipHdrLen = 40
			v6DirectTCP = nl.NextHeader == layers.IPProtocolTCP
			v6Frag = nl.NextHeader == layers.IPProtocolIPv6Fragment || pkt.Layer(layers.LayerTypeIPv6Fragment) != nil
		default:
			continue
		}
		src, dst = src.Unmap(), dst.Unmap()
		dutAddr := dutV6
		if isV4 {
			dutAddr = dutV4
		}
		fromDUT := src == dutAddr
		var rxKey string
		var ok bool
		if fromDUT {
			rxKey, ok = rxByAddr[dst]
		} else if dst == dutAddr {
			rxKey, ok = rxByAddr[src]
		}
		if !ok {
			continue
		}

		getStats := func() *captureStats {
			s := stats[rxKey]
			if s == nil {
				s = &captureStats{}
				stats[rxKey] = s
			}
			return s
		}
		if fromDUT && v4Frag {
			s := getStats()
			s.v4Fragments++
			if v4ProtoTCP && pktLen > ipHdrLen {
				if v4FragOffset == 0 {
					if len(v4Payload) >= 13 {
						srcPort := binary.BigEndian.Uint16(v4Payload[0:2])
						dstPort := binary.BigEndian.Uint16(v4Payload[2:4])
						tcpHdrLen := int(v4Payload[12]>>4) * 4
						if (srcPort == bgpPort || dstPort == bgpPort) && tcpHdrLen >= 20 {
							s.maxPacketBytes = max(s.maxPacketBytes, pktLen)
							if payload := pktLen - ipHdrLen - tcpHdrLen; payload > 0 {
								s.maxPayloadBytes = max(s.maxPayloadBytes, payload)
								s.tcpPayloadBytes += payload
								s.payloadSegments++
								if maxPayloadLimit > 0 && payload > maxPayloadLimit {
									s.oversized = append(s.oversized, fmt.Sprintf("%v:%d -> %v:%d (frag) payload=%d", src, srcPort, dst, dstPort, payload))
								}
								if !v4DF {
									s.v4MissingDF++
								}
							}
						}
					}
				} else {
					s.maxPacketBytes = max(s.maxPacketBytes, pktLen)
					s.tcpPayloadBytes += pktLen - ipHdrLen
				}
			}
			continue
		}
		if fromDUT && v6Frag {
			getStats().v6Fragments++
		}
		tcp, ok := pkt.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok || (tcp.SrcPort != bgpPort && tcp.DstPort != bgpPort) {
			continue
		}
		payload := len(tcp.Payload)
		if ci.CaptureLength < ci.Length && (isV4 || v6DirectTCP) {
			payload = pktLen - ipHdrLen - int(tcp.DataOffset)*4
		}
		desc := fmt.Sprintf("%v:%d -> %v:%d seq=%d", src, uint16(tcp.SrcPort), dst, uint16(tcp.DstPort), tcp.Seq)
		s := getStats()
		if maxPayloadLimit > 0 && payload > maxPayloadLimit {
			s.oversized = append(s.oversized, fmt.Sprintf("%s payload=%d", desc, payload))
		}
		if !fromDUT {
			if payload > 0 {
				s.toDUTSegments++
				s.toDUTMaxPayload = max(s.toDUTMaxPayload, payload)
			}
			continue
		}
		if tcp.SYN {
			kind := "SYN"
			if tcp.ACK {
				kind = "SYN-ACK"
			}
			opt := synOption{kind: kind, desc: desc}
			for _, o := range tcp.Options {
				if o.OptionType == layers.TCPOptionKindMSS && len(o.OptionData) == 2 {
					opt.mss, opt.hasMSS = binary.BigEndian.Uint16(o.OptionData), true
				}
			}
			s.syns = append(s.syns, opt)
		}
		s.maxPacketBytes = max(s.maxPacketBytes, pktLen)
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

func valueString[T any](v *ygnmi.Value[T]) string {
	if v == nil {
		return "no value"
	}
	if got, ok := v.Val(); ok {
		return fmt.Sprint(got)
	}
	return "no value"
}
