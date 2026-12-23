// Copyright 2026 Google LLC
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

// Package traceroute_packetin_ecmp_lag_test implements P4RT-5.4: Traceroute:
// PacketIn Egress Port Validation over ECMP and LAG (see README.md).
//
// The DUT traps IPv4 TTL 1 and IPv6 HopLimit 1 packets to the P4RT controller.
// For every probe flow, the test compares the target_egress_port metadata of
// the punted PacketIn messages with the physical port that the DUT selects for
// the identical flow with TTL/HopLimit 64, where the route is an ECMP split
// over two LACP bundles and one bundle has two members. It also checks the
// ingress_port metadata of probes that arrive on individual LAG members.
//
// Topology (TESTBED_DUT_ATE_4LINKS):
//
//	                                +--- [DUT port2 (ID 11)] <===> [ATE port2] ---+
//	                                |               (LAG-1)                       |
//	[ATE port1] <===> [DUT port1] --+--- [DUT port3 (ID 12)] <===> [ATE port3] ---+--> [ATE LAG-1]
//	                   (ID 10)      |
//	                                +--- [DUT port4 (ID 13)] <===> [ATE port4] ------> [ATE LAG-2]
//	                                                (LAG-2)
//
// The README calls the DUT aggregate interfaces Port-Channel1 (LAG-1) and
// Port-Channel2 (LAG-2); the test uses the vendor-specific names returned by
// netutil.NextAggregateInterface.
package traceroute_packetin_ecmp_lag_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/cisco-open/go-p4/utils"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/gribigo/chk"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	p4v1pb "github.com/p4lang/p4runtime/go/p4/v1"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	// dutAS is the AS number of the iBGP session between the DUT and ATE LAG-1.
	dutAS = 64500
	// IS-IS level 2 parameters of the DUT (NET 49.0001.1920.0000.2001.00).
	isisAreaAddress = "49.0001"
	isisDUTSystemID = "1920.0000.2001"
	isisMetric      = 10
	// isisMaxECMPPaths is the IS-IS max-ecmp-paths of the platforms that need
	// it (max_ecmp_paths): one path over each LAG.
	isisMaxECMPPaths = 2
	// IS-IS system IDs of the ATE LAG-1 and LAG-2 routers.
	ateLAG1ISISSystemID = "640000000001"
	ateLAG2ISISSystemID = "640000000002"
	// isisAnycastV4 and isisAnycastV6 are advertised with the same metric by
	// both ATE LAGs, so that the DUT IGP routes to them are ECMP across LAG-1
	// and LAG-2. They are the BGP next hops of the iBGP prefixes.
	isisAnycastV4 = "198.18.255.1"
	isisAnycastV6 = "2001:db8:18f::1"
	// iBGP prefixes advertised by ATE LAG-1 with the anycast addresses as BGP
	// next hop, so that the DUT resolves them recursively through IS-IS.
	bgpPrefixV4 = "198.18.0.0/24"
	bgpPrefixV6 = "2001:db8:180::/64"
	// Reverse-direction static routes toward ATE port 1 (used by P4RT-5.4.5).
	staticPrefixV4 = "198.18.2.0/24"
	staticPrefixV6 = "2001:db8:182::/64"
	// acceptAllPolicy is the BGP import policy used on devices that do not
	// support BGP default policies.
	acceptAllPolicy = "ACCEPT_ALL"
	// BGP peer groups of the IPv4 and IPv6 iBGP neighbors. They only carry the
	// peer AS: some platforms (e.g. Nokia SR Linux) require every BGP neighbor
	// to belong to a peer group.
	bgpPeerGroupV4 = "IBGP-PEER-GROUP-V4"
	bgpPeerGroupV6 = "IBGP-PEER-GROUP-V6"

	// Transit network instance and VRF selection policy of the tunneled transit
	// subtests (P4RT-5.4.3 and P4RT-5.4.4).
	teVRF111           = "TE_VRF_111"
	vrfSelectionPolicy = "vrf_selection_policy_transit"
	tunnelSrcIP        = "198.51.100.111"
	tunnelDstPrefix    = "203.0.113.0/24"
	ipProtocolIPv4inIP = 4
	ipProtocolIPv6inIP = 41

	// Hierarchical gRIBI chain (Tunneled transit prerequisites, step 2). The
	// ECMP split across the two LAGs happens in the NHG of the recursively
	// resolved address gribiResolvedIP.
	gribiResolvedIP     = "192.0.2.101"
	gribiResolvedPrefix = gribiResolvedIP + "/32"
	nhResolvedLAG1      = 11
	nhResolvedLAG2      = 12
	nhgResolved         = 11
	nhBackup            = 1000
	nhgBackup           = 1000
	nhTop               = 1
	nhgTop              = 1

	// P4RT.
	firstP4RTNodeID    = 1
	p4rtPipelineCookie = 159
	// PacketIn metadata IDs of the WBB P4 program (controller_packet_metadata
	// "packet_in" in wbb.p4info.pb.txt).
	metadataIngressPort      = 1
	metadataTargetEgressPort = 2
	// packetInQueueSize is the PacketIn queue size of every P4RT stream. It
	// must hold all PacketIn messages received between two collections.
	packetInQueueSize = 10000
	p4rtStreamFormat  = "p4rt_node_%d"

	// Probe flows (PacketIn validation rules and subtest Step 1 / Step 2).
	probeSrcMAC    = "00:01:00:02:00:03"
	phaseASrcMAC   = "00:01:00:02:00:12"
	phaseBSrcMAC   = "00:01:00:02:00:13"
	tcpDstPort     = 3896
	tcpSrcPortBase = 3888
	flowLabelBase  = 48800
	// innerTTL is the TTL/HopLimit of the inner header of tunneled probes.
	innerTTL = 64
	// probeTOS is DSCP 19 (TOS 0x4C), the traffic class of production
	// traceroute probes. tunnelOuterTOS is DSCP 18 and tunnelInnerIPv6TOS is the
	// inner IPv6 traffic class of the 6in4 probes.
	probeTOS           = 0x4C
	tunnelOuterTOS     = 18 << 2
	tunnelInnerIPv6TOS = 0x48
	normalFrameSize    = 256
	tunnelFrameSize    = 300
	// forwardedTTL is the TTL of a forwarded TTL 64 packet.
	forwardedTTL = 63

	// Packet counts and rates. A single OTG flow sends all probe flows of a
	// subtest (or of a phase), so the rates are the aggregate rates.
	groundTruthPacketsPerFlow = 10
	groundTruthPPS            = 100
	probePacketsPerFlow       = 5
	probePPS                  = 50
	// Per-member phases of P4RT-5.4.5 send an IPv4 and an IPv6 OTG flow at the
	// same time, each at half of the aggregate rate.
	phaseGroundTruthPPS = groundTruthPPS / 2
	phaseProbePPS       = probePPS / 2
	// counterGroundTruthPackets is the number of packets per flow sent one flow
	// at a time, at counterGroundTruthPPS, when the egress ground truth comes
	// from DUT counters (README: at least 100). 1000 packets keep LACP, IS-IS
	// and BGP packets well below the 10% limit, otherPortsMaxRatio, that the two
	// other egress ports may show.
	counterGroundTruthPackets = 1000
	counterGroundTruthPPS     = 1000
	otherPortsMaxRatio        = 0.1

	// Delivery tolerance (PacketIn validation rules).
	minProbeDeliveryRatio  = 0.9875 // 158 of 160 probes.
	minDeliveredPerFlowPkt = 3      // 3 of 5 probes of every flow.

	// maxReportedFailures limits the number of failures listed per check.
	maxReportedFailures = 20

	// Timeouts.
	operStatusTimeout = 3 * time.Minute
	lacpTimeout       = 3 * time.Minute
	// arpAttempts is the number of times the OTG protocols are started after a
	// configuration push until ARP and ND resolve the DUT gateways, each time
	// waiting arpAttemptTimeout once the ATE links and LAGs are up.
	arpAttempts           = 3
	arpAttemptTimeout     = time.Minute
	protocolTimeout       = 3 * time.Minute
	stateTimeout          = time.Minute
	aftConvergenceTimeout = 10 * time.Minute
	aftTimeout            = 2 * time.Minute
	p4rtTimeout           = 30 * time.Second
	packetInTimeout       = 30 * time.Second
	minPacketInWait       = 100 * time.Millisecond
	gribiTimeout          = 2 * time.Minute
	counterTimeout        = time.Minute
	// counterSampleInterval is the sample interval of the counter
	// subscriptions.
	counterSampleInterval = 10 * time.Second
	flowTimeout           = 2 * time.Minute
	flowStatsTimeout      = 30 * time.Second
)

var (
	p4InfoFile = flag.String("p4info_file_location", "../../data/wbb.p4info.pb.txt", "Path to the WBB P4Info file (wbb.p4info.pb.txt).")

	// Addressing (README: Addressing, LAG, and P4RT Port Mapping).
	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::1",
		IPv6Len: ipv6PrefixLen,
	}
	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::2",
		IPv6Len: ipv6PrefixLen,
	}
	dutLAG1 = attrs.Attributes{
		Desc:    "dutLag1",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::1",
		IPv6Len: ipv6PrefixLen,
	}
	ateLAG1 = attrs.Attributes{
		Name:    "lag1",
		MAC:     "02:00:01:01:01:02",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::2",
		IPv6Len: ipv6PrefixLen,
	}
	dutLAG2 = attrs.Attributes{
		Desc:    "dutLag2",
		IPv4:    "192.0.2.9",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::1",
		IPv6Len: ipv6PrefixLen,
	}
	ateLAG2 = attrs.Attributes{
		Name:    "lag2",
		MAC:     "02:00:01:01:01:03",
		IPv4:    "192.0.2.10",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::2",
		IPv6Len: ipv6PrefixLen,
	}
	// ateLAGMemberMACs are the MAC addresses of the ATE LAG member ports.
	ateLAGMemberMACs = map[string]string{
		"port2": "02:00:01:01:02:02",
		"port3": "02:00:01:01:02:03",
		"port4": "02:00:01:01:02:04",
	}

	// dutPortIDs are the ondatra IDs of the DUT and ATE ports. DUT port N is
	// connected to ATE port N.
	dutPortIDs = []string{"port1", "port2", "port3", "port4"}
	// p4rtPortIDs are the P4RT port IDs (/interfaces/interface/config/id) of the
	// DUT ports.
	p4rtPortIDs = map[string]uint32{"port1": 10, "port2": 11, "port3": 12, "port4": 13}
	// egressATEPorts are the ATE ports that receive the traffic forwarded over
	// LAG-1 (port2, port3) and LAG-2 (port4).
	egressATEPorts = []string{"port2", "port3", "port4"}
	// probeSrcMACs are the dedicated probe source MAC addresses. Only PacketIn
	// messages whose payload carries one of them are probe PacketIn messages.
	probeSrcMACs = map[string]bool{probeSrcMAC: true, phaseASrcMAC: true, phaseBSrcMAC: true}
)

// p4rtPortID returns the P4RT port ID of the DUT port portID as carried in
// PacketIn metadata.
func p4rtPortID(portID string) string {
	return fmt.Sprint(p4rtPortIDs[portID])
}

// probeKind identifies the header stack of a probe flow.
type probeKind int

const (
	// ipv4TCP is an IPv4 TCP flow (P4RT-5.4.1 and P4RT-5.4.5).
	ipv4TCP probeKind = iota
	// ipv6TCP is an IPv6 TCP flow (P4RT-5.4.2 and P4RT-5.4.5).
	ipv6TCP
	// ipv4InIPv4TCP is an IPv4-in-IPv4 (4in4) flow with an inner TCP header
	// (P4RT-5.4.3).
	ipv4InIPv4TCP
	// ipv6InIPv4TCP is an IPv6-in-IPv4 (6in4) flow with an inner TCP header
	// (P4RT-5.4.4).
	ipv6InIPv4TCP
)

// String returns the README name of the header stack: IPv4, IPv6, 4in4 or
// 6in4.
func (k probeKind) String() string {
	switch k {
	case ipv4TCP:
		return "IPv4"
	case ipv6TCP:
		return "IPv6"
	case ipv4InIPv4TCP:
		return "4in4"
	case ipv6InIPv4TCP:
		return "6in4"
	}
	return fmt.Sprintf("probeKind(%d)", int(k))
}

// ttlField returns the README name of the header field that the probes set to
// 1: TTL, HopLimit, or the outer TTL of tunneled probes.
func (k probeKind) ttlField() string {
	switch k {
	case ipv4TCP:
		return "TTL"
	case ipv6TCP:
		return "HopLimit"
	}
	return "outer TTL"
}

// flowKey identifies a probe flow from the headers of one of its packets: the
// destination IP (the outer destination IP of tunneled probes), the TCP source
// port and, for flows with an IPv6 payload, the (inner) IPv6 flow label.
type flowKey struct {
	dstIP     string
	srcPort   uint16
	flowLabel uint32
}

func (k flowKey) String() string {
	if k.flowLabel != 0 {
		return fmt.Sprintf("dst %s, TCP src port %d, flow label %d", k.dstIP, k.srcPort, k.flowLabel)
	}
	return fmt.Sprintf("dst %s, TCP src port %d", k.dstIP, k.srcPort)
}

// probeGroup describes count probe flows (indexes firstIndex to
// firstIndex+count-1) that differ only in their destination IP, TCP source
// port and IPv6 flow label. Flow i has destination IP dstBase+i, TCP source
// port 3888+i and flow label 48800+i. A single OTG flow sends all flows of a
// group: the three fields are value lists of the same length, which the OTG
// flow cycles through in lockstep, packet by packet.
type probeGroup struct {
	// otgName is the prefix of the names of the OTG flows of the group.
	otgName string
	// readmeName is the README name prefix of the flows, for example f for
	// f_1 .. f_32.
	readmeName string
	kind       probeKind
	srcMAC     string
	// txPort is the ATE port (or LAG) that transmits the flows, and rxPorts are
	// the ATE ports that receive them when forwarded or leaked.
	txPort  string
	rxPorts []string
	// ingressPort is the ondatra ID of the DUT port that receives the flows.
	ingressPort string
	// srcIP and dstBase are the source IP and the destination base address of
	// the (outer) IP header.
	srcIP      string
	dstBase    string
	firstIndex int
	count      int
	// tos is the TOS byte or traffic class of the (outer) IP header.
	tos uint8
	// Inner IP header of tunneled flows.
	innerSrcIP string
	innerDstIP string
	innerTOS   uint8
	// flowLabels is false if the ATE cannot set IPv6 flow labels.
	flowLabels bool
	frameSize  uint32
}

// indexes returns the flow indexes of the group.
func (g *probeGroup) indexes() []int {
	var idx []int
	for i := g.firstIndex; i < g.firstIndex+g.count; i++ {
		idx = append(idx, i)
	}
	return idx
}

// ipv6Payload reports whether the flows carry an IPv6 (inner) header.
func (g *probeGroup) ipv6Payload() bool {
	return g.kind == ipv6TCP || g.kind == ipv6InIPv4TCP
}

// tunneled reports whether the flows are IP-in-IP transit flows.
func (g *probeGroup) tunneled() bool {
	return g.kind == ipv4InIPv4TCP || g.kind == ipv6InIPv4TCP
}

// dstIP returns the (outer) destination IP of flow i.
func (g *probeGroup) dstIP(i int) string {
	addr := netip.MustParseAddr(g.dstBase)
	for n := 0; n < i; n++ {
		addr = addr.Next()
	}
	return addr.String()
}

// key returns the flow key of flow i.
func (g *probeGroup) key(i int) flowKey {
	k := flowKey{dstIP: g.dstIP(i), srcPort: uint16(tcpSrcPortBase + i)}
	if g.ipv6Payload() && g.flowLabels {
		k.flowLabel = uint32(flowLabelBase + i)
	}
	return k
}

// keys returns the flow keys of the group.
func (g *probeGroup) keys() map[flowKey]bool {
	keys := make(map[flowKey]bool)
	for _, i := range g.indexes() {
		keys[g.key(i)] = true
	}
	return keys
}

// label returns the README name of flow i, for example f_7.
func (g *probeGroup) label(i int) string {
	return fmt.Sprintf("%s_%d", g.readmeName, i)
}

// flowName returns the name of the OTG flow that sends all flows of the group
// with TTL/HopLimit ttl.
func (g *probeGroup) flowName(ttl uint8) string {
	return fmt.Sprintf("%s_ttl%d", g.otgName, ttl)
}

// singleFlowName returns the name of the OTG flow that sends only flow i with
// TTL/HopLimit 64. These flows are used when the egress ground truth comes from
// DUT counters.
func (g *probeGroup) singleFlowName(i int) string {
	return fmt.Sprintf("%s_ttl64_flow%d", g.otgName, i)
}

// probes returns the number of probes that the group sends with
// packetsPerFlow packets per flow.
func (g *probeGroup) probes(packetsPerFlow int) uint64 {
	return uint64(packetsPerFlow * g.count)
}

// addOTGFlow adds to cfg the OTG flow name that sends packetsPerFlow packets
// of each of the n flows of the group starting at index first, at pps packets
// per second, with TTL/HopLimit ttl (the outer TTL of tunneled flows). The
// destination IP, TCP source port and IPv6 flow label are value lists of the
// n flows, which the OTG flow cycles through in lockstep, packet by packet.
func (g *probeGroup) addOTGFlow(cfg gosnappi.Config, name, dstMAC string, ttl uint8, first, n, packetsPerFlow, pps int) {
	var dstIPs []string
	var srcPorts, flowLabels []uint32
	for i := first; i < first+n; i++ {
		dstIPs = append(dstIPs, g.dstIP(i))
		srcPorts = append(srcPorts, uint32(tcpSrcPortBase+i))
		flowLabels = append(flowLabels, uint32(flowLabelBase+i))
	}

	f := cfg.Flows().Add().SetName(name)
	f.Metrics().SetEnable(true)
	f.TxRx().Port().SetTxName(g.txPort).SetRxNames(g.rxPorts)
	f.Size().SetFixed(g.frameSize)
	f.Rate().SetPps(uint64(pps))
	f.Duration().FixedPackets().SetPackets(uint32(packetsPerFlow * n))

	eth := f.Packet().Add().Ethernet()
	eth.Src().SetValue(g.srcMAC)
	eth.Dst().SetValue(dstMAC)

	switch g.kind {
	case ipv4TCP:
		ip := f.Packet().Add().Ipv4()
		ip.Src().SetValue(g.srcIP)
		ip.Dst().SetValues(dstIPs)
		ip.TimeToLive().SetValue(uint32(ttl))
		setIPv4TOS(ip, g.tos)
	case ipv6TCP:
		ip := f.Packet().Add().Ipv6()
		ip.Src().SetValue(g.srcIP)
		ip.Dst().SetValues(dstIPs)
		ip.HopLimit().SetValue(uint32(ttl))
		ip.TrafficClass().SetValue(uint32(g.tos))
		if g.flowLabels {
			ip.FlowLabel().SetValues(flowLabels)
		}
	case ipv4InIPv4TCP, ipv6InIPv4TCP:
		outer := f.Packet().Add().Ipv4()
		outer.Src().SetValue(g.srcIP)
		outer.Dst().SetValues(dstIPs)
		outer.TimeToLive().SetValue(uint32(ttl))
		setIPv4TOS(outer, g.tos)
		if g.kind == ipv4InIPv4TCP {
			outer.Protocol().SetValue(ipProtocolIPv4inIP)
			inner := f.Packet().Add().Ipv4()
			inner.Src().SetValue(g.innerSrcIP)
			inner.Dst().SetValue(g.innerDstIP)
			inner.TimeToLive().SetValue(innerTTL)
		} else {
			outer.Protocol().SetValue(ipProtocolIPv6inIP)
			inner := f.Packet().Add().Ipv6()
			inner.Src().SetValue(g.innerSrcIP)
			inner.Dst().SetValue(g.innerDstIP)
			inner.HopLimit().SetValue(innerTTL)
			inner.TrafficClass().SetValue(uint32(g.innerTOS))
			if g.flowLabels {
				inner.FlowLabel().SetValues(flowLabels)
			}
		}
	}

	tcp := f.Packet().Add().Tcp()
	tcp.DstPort().SetValue(tcpDstPort)
	tcp.SrcPort().SetValues(srcPorts)
}

// setIPv4TOS sets the DSCP of an IPv4 header from a TOS byte.
func setIPv4TOS(ip gosnappi.FlowIpv4, tos uint8) {
	if tos != 0 {
		ip.Priority().Dscp().Phb().SetValue(uint32(tos >> 2))
	}
}

// probeGroups holds the probe flows of all subtests.
type probeGroups struct {
	// ipv4Routed, ipv6Routed, tunnel4in4 and tunnel6in4 are sent from ATE port 1
	// (P4RT-5.4.1 to P4RT-5.4.4).
	ipv4Routed, ipv6Routed, tunnel4in4, tunnel6in4 *probeGroup
	// The phase groups are sent on the members of ATE LAG-1 (P4RT-5.4.5).
	phaseAIPv4, phaseAIPv6, phaseBIPv4, phaseBIPv6 *probeGroup
}

// newProbeGroups returns the probe flows of README Step 1 of P4RT-5.4.1 to
// P4RT-5.4.4 and Step 2 of P4RT-5.4.5.
func newProbeGroups(e *testEnv) probeGroups {
	// P4RT-5.4.5 probes are port-level flows on a single member of ATE LAG-1.
	// On ATEs that cannot transmit port-level flows on an active LAG member they
	// are LAG-level flows from ATE LAG-1, and the member is forced by disabling
	// the other DUT member.
	phaseATx, phaseBTx := "port2", "port3"
	if !e.lagMemberPortFlows {
		phaseATx, phaseBTx = ateLAG1.Name, ateLAG1.Name
	}
	port1 := []string{"port1"}
	return probeGroups{
		// P4RT-5.4.1 Step 1: f_1 .. f_32, dst 198.18.0.i, TCP src port 3888+i.
		ipv4Routed: &probeGroup{
			otgName: "p4rt_5_4_1_ipv4", readmeName: "f", kind: ipv4TCP, srcMAC: probeSrcMAC,
			txPort: "port1", rxPorts: egressATEPorts, ingressPort: "port1",
			srcIP: atePort1.IPv4, dstBase: "198.18.0.0", firstIndex: 1, count: 32,
			tos: probeTOS, frameSize: normalFrameSize,
		},
		// P4RT-5.4.2 Step 1: g_1 .. g_32, dst 2001:db8:180::<i>, TCP src port
		// 3888+i, flow label 48800+i.
		ipv6Routed: &probeGroup{
			otgName: "p4rt_5_4_2_ipv6", readmeName: "g", kind: ipv6TCP, srcMAC: probeSrcMAC,
			txPort: "port1", rxPorts: egressATEPorts, ingressPort: "port1",
			srcIP: atePort1.IPv6, dstBase: "2001:db8:180::", firstIndex: 1, count: 32,
			tos: probeTOS, flowLabels: e.ipv6FlowLabels, frameSize: normalFrameSize,
		},
		// P4RT-5.4.3 Step 2: t4_1 .. t4_32, outer dst 203.0.113.i, inner TCP src
		// port 3888+i.
		tunnel4in4: &probeGroup{
			otgName: "p4rt_5_4_3_4in4", readmeName: "t4", kind: ipv4InIPv4TCP, srcMAC: probeSrcMAC,
			txPort: "port1", rxPorts: egressATEPorts, ingressPort: "port1",
			srcIP: tunnelSrcIP, dstBase: "203.0.113.0", firstIndex: 1, count: 32,
			tos: tunnelOuterTOS, innerSrcIP: "198.51.100.20", innerDstIP: "198.51.100.10",
			frameSize: tunnelFrameSize,
		},
		// P4RT-5.4.4 Step 2: t6_1 .. t6_32, outer dst 203.0.113.i, inner TCP src
		// port 3888+i, inner flow label 48800+i.
		tunnel6in4: &probeGroup{
			otgName: "p4rt_5_4_4_6in4", readmeName: "t6", kind: ipv6InIPv4TCP, srcMAC: probeSrcMAC,
			txPort: "port1", rxPorts: egressATEPorts, ingressPort: "port1",
			srcIP: tunnelSrcIP, dstBase: "203.0.113.0", firstIndex: 1, count: 32,
			tos: tunnelOuterTOS, innerSrcIP: "2001:db8:200::20", innerDstIP: "2001:db8:200::10",
			innerTOS: tunnelInnerIPv6TOS, flowLabels: e.ipv6FlowLabels, frameSize: tunnelFrameSize,
		},
		// P4RT-5.4.5 Step 2, Phase A (ATE port 2): flows 1 .. 8.
		phaseAIPv4: &probeGroup{
			otgName: "p4rt_5_4_5_phase_a_ipv4", readmeName: "phaseA_ipv4", kind: ipv4TCP, srcMAC: phaseASrcMAC,
			txPort: phaseATx, rxPorts: port1, ingressPort: "port2",
			srcIP: ateLAG1.IPv4, dstBase: "198.18.2.0", firstIndex: 1, count: 8,
			frameSize: normalFrameSize,
		},
		phaseAIPv6: &probeGroup{
			otgName: "p4rt_5_4_5_phase_a_ipv6", readmeName: "phaseA_ipv6", kind: ipv6TCP, srcMAC: phaseASrcMAC,
			txPort: phaseATx, rxPorts: port1, ingressPort: "port2",
			srcIP: ateLAG1.IPv6, dstBase: "2001:db8:182::", firstIndex: 1, count: 8,
			flowLabels: e.ipv6FlowLabels, frameSize: normalFrameSize,
		},
		// P4RT-5.4.5 Step 2, Phase B (ATE port 3): flows 9 .. 16.
		phaseBIPv4: &probeGroup{
			otgName: "p4rt_5_4_5_phase_b_ipv4", readmeName: "phaseB_ipv4", kind: ipv4TCP, srcMAC: phaseBSrcMAC,
			txPort: phaseBTx, rxPorts: port1, ingressPort: "port3",
			srcIP: ateLAG1.IPv4, dstBase: "198.18.2.0", firstIndex: 9, count: 8,
			frameSize: normalFrameSize,
		},
		phaseBIPv6: &probeGroup{
			otgName: "p4rt_5_4_5_phase_b_ipv6", readmeName: "phaseB_ipv6", kind: ipv6TCP, srcMAC: phaseBSrcMAC,
			txPort: phaseBTx, rxPorts: port1, ingressPort: "port3",
			srcIP: ateLAG1.IPv6, dstBase: "2001:db8:182::", firstIndex: 9, count: 8,
			flowLabels: e.ipv6FlowLabels, frameSize: normalFrameSize,
		},
	}
}

// decodedProbe holds the probe fields of a packet, decoded from a PacketIn
// payload or from a capture.
type decodedProbe struct {
	srcMAC string
	key    flowKey
	// ttl is the IPv4 TTL, the IPv6 HopLimit, or the outer IPv4 TTL of a
	// tunneled packet.
	ttl uint8
	// tunneled reports whether the packet has an outer and an inner IP header.
	tunneled bool
	// hasKey is false if the packet does not carry the TCP header of a probe,
	// so that it cannot be attributed to a probe flow.
	hasKey bool
}

// decodeProbe decodes the probe fields of an Ethernet frame.
func decodeProbe(pkt gopacket.Packet) decodedProbe {
	var p decodedProbe
	eth, ok := pkt.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
	if !ok {
		return p
	}
	p.srcMAC = eth.SrcMAC.String()
	var ipLayers []gopacket.Layer
	for _, l := range pkt.Layers() {
		if lt := l.LayerType(); lt == layers.LayerTypeIPv4 || lt == layers.LayerTypeIPv6 {
			ipLayers = append(ipLayers, l)
		}
	}
	tcp, ok := pkt.Layer(layers.LayerTypeTCP).(*layers.TCP)
	if !ok || tcp.DstPort != tcpDstPort || len(ipLayers) == 0 || len(ipLayers) > 2 {
		return p
	}
	switch outer := ipLayers[0].(type) {
	case *layers.IPv4:
		p.key.dstIP, p.ttl = outer.DstIP.String(), outer.TTL
	case *layers.IPv6:
		p.key.dstIP, p.ttl = outer.DstIP.String(), outer.HopLimit
	}
	if inner, ok := ipLayers[len(ipLayers)-1].(*layers.IPv6); ok {
		p.key.flowLabel = inner.FlowLabel
	}
	p.key.srcPort = uint16(tcp.SrcPort)
	p.tunneled = len(ipLayers) == 2
	p.hasKey = true
	return p
}

// decodePacketIn decodes the probe fields of the payload of a PacketIn.
func decodePacketIn(pkt *p4v1pb.PacketIn) decodedProbe {
	return decodeProbe(gopacket.NewPacket(pkt.GetPayload(), layers.LayerTypeEthernet, gopacket.Default))
}

// expectedProbe holds the values that every probe PacketIn of a flow must
// carry.
type expectedProbe struct {
	// name is the README name of the flow, for example f_7.
	name   string
	srcMAC string
	// ingressPort and egressPort are the expected ingress_port and
	// target_egress_port metadata values (P4RT port IDs).
	ingressPort string
	egressPort  string
}

// failures accumulates the failures of a check, so that they are reported in
// a single error with a bounded length.
type failures struct {
	msgs []string
}

func (f *failures) addf(format string, args ...any) {
	f.msgs = append(f.msgs, fmt.Sprintf(format, args...))
}

// report reports the accumulated failures of check what, if any.
func (f *failures) report(t *testing.T, what string) {
	t.Helper()
	if len(f.msgs) == 0 {
		return
	}
	shown := f.msgs
	more := ""
	if len(shown) > maxReportedFailures {
		shown = shown[:maxReportedFailures]
		more = fmt.Sprintf("\n  ... and %d more", len(f.msgs)-maxReportedFailures)
	}
	t.Errorf("%s: %d failure(s):\n  %s%s", what, len(f.msgs), strings.Join(shown, "\n  "), more)
}

// testEnv holds the DUT and ATE state shared by the subtests.
type testEnv struct {
	dut *ondatra.DUTDevice
	ate *ondatra.ATEDevice
	// otgConfig is the OTG configuration, including all probe flows.
	otgConfig gosnappi.Config

	// dutPortNames maps the ondatra port IDs to the DUT interface names.
	dutPortNames map[string]string
	// lag1 and lag2 are the DUT aggregate interfaces (README: Port-Channel1 and
	// Port-Channel2).
	lag1, lag2 string

	// MAC addresses of DUT port1 and of LAG-1, learned from the OTG neighbor
	// tables of ATE port 1 and ATE LAG-1.
	dutPort1MACv4, dutPort1MACv6 string
	lag1MACv4, lag1MACv6         string

	// nodeIDByPort maps the ondatra port IDs to the P4RT node ID of the
	// integrated circuit that owns the port.
	nodeIDByPort map[string]uint64
	// streams holds the PacketIn stream of the primary P4RT client of every
	// node, keyed by node ID.
	streams map[uint64]*packetInStream

	gribi *gribi.Client
	// acceptAllPolicyConfigured reports whether the BGP accept-all import
	// policy was configured (on devices without BGP default policy support).
	acceptAllPolicyConfigured bool

	// ATE capabilities (ATE deviations).
	captureLAGMembers  bool
	lagMemberPortFlows bool
	ipv6FlowLabels     bool

	groups probeGroups
}

// TestTraceroutePacketInECMPLAG runs P4RT-5.4.
func TestTraceroutePacketInECMPLAG(t *testing.T) {
	e := setupEnvironment(t)

	tests := []struct {
		id   string
		desc string
		// group is the probe group whose flows are sent one at a time for the
		// egress ground truth when the ATE cannot capture on LAG members.
		group *probeGroup
		run   func(t *testing.T)
	}{{
		id:    "P4RT-5.4.1",
		desc:  "Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv4 ECMP over LAGs",
		group: e.groups.ipv4Routed,
		run:   func(t *testing.T) { e.testEgressPortPerFlow(t, e.groups.ipv4Routed) },
	}, {
		id:    "P4RT-5.4.2",
		desc:  "Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv6 ECMP over LAGs",
		group: e.groups.ipv6Routed,
		run:   func(t *testing.T) { e.testEgressPortPerFlow(t, e.groups.ipv6Routed) },
	}, {
		id:    "P4RT-5.4.3",
		desc:  "Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 4in4 Transit Traffic via gRIBI Recursive NHG over LAGs",
		group: e.groups.tunnel4in4,
		run:   func(t *testing.T) { e.testTunneledTransit(t, e.groups.tunnel4in4) },
	}, {
		id:    "P4RT-5.4.4",
		desc:  "Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 6in4 Transit Traffic via gRIBI Recursive NHG over LAGs",
		group: e.groups.tunnel6in4,
		run:   func(t *testing.T) { e.testTunneledTransit(t, e.groups.tunnel6in4) },
	}, {
		id:   "P4RT-5.4.5",
		desc: "Traceroute PacketIn Ingress Port Validation for Traffic Arriving on LAG Members",
		run:  e.testIngressPortOnLAGMembers,
	}}
	for _, tc := range tests {
		t.Run(tc.id+" "+tc.desc, func(t *testing.T) {
			if tc.group != nil && !e.captureLAGMembers {
				t.Logf("%s: configure the OTG flows that send the %s flows one at a time (egress ground truth without capture)", tc.id, tc.group.readmeName)
				e.configureSingleFlows(t, tc.group)
			}
			// Test environment setup, step 7: the trap rules must not disturb the
			// DUT control plane. Re-confirm it at the start of every subtest.
			t.Logf("%s: confirm that both BGP sessions are ESTABLISHED and both IS-IS adjacencies are UP", tc.id)
			e.verifyControlPlane(t)
			tc.run(t)
		})
	}
}

// setupEnvironment implements README "Test environment setup". Every step
// registers its cleanup with t.Cleanup, so that the cleanups run in the order
// of README "Cleanup" whether the test passes or fails.
func setupEnvironment(t *testing.T) *testEnv {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	e := &testEnv{
		dut:                dut,
		ate:                ate,
		dutPortNames:       make(map[string]string),
		captureLAGMembers:  !deviations.ATELAGMemberCaptureUnsupported(ate),
		lagMemberPortFlows: !deviations.ATELAGMemberPortFlowsUnsupported(ate),
		ipv6FlowLabels:     !deviations.ATEIPv6FlowLabelUnsupported(ate),
	}
	for _, id := range dutPortIDs {
		e.dutPortNames[id] = dut.Port(t, id).Name()
	}
	e.groups = newProbeGroups(e)

	t.Log("Test environment setup, step 1 - Configure interfaces, LACP bundles and P4RT port IDs on the DUT, and disable LLDP")
	// The VRF selection policy of P4RT-5.4.3 and P4RT-5.4.4 needs a hardware
	// (TCAM) profile on some platforms. It is pushed before any other
	// configuration, so that a profile change cannot disturb the setup.
	if hwInit := cfgplugins.NewDUTHardwareInit(t, dut, cfgplugins.FeatureVrfSelectionExtended); hwInit != "" {
		t.Log("Pushing the hardware init configuration for VRF selection policies")
		cfgplugins.PushDUTHardwareInitConfig(t, dut, hwInit)
	}
	e.disableLLDP(t)
	e.configureDUTInterfaces(t)

	t.Log("Test environment setup, step 2 - Configure the ATE interfaces, LACP LAGs, IS-IS and iBGP via OTG")
	e.configureATE(t)

	t.Log("Test environment setup, step 3 - Configure the P4RT integrated-circuit node IDs on the DUT")
	nodeIDs := e.configureP4RTNodeIDs(t)

	t.Log("Test environment setup, step 4 - Validate interface, LACP, and P4RT mapping readiness")
	e.verifyReadiness(t, nodeIDs)

	t.Log("Test environment setup, step 5 - Configure routing in the DEFAULT network instance")
	e.configureRouting(t)
	e.verifyRouting(t)

	t.Log("Test environment setup, step 6 - Configure the non-default transit network instance")
	e.configureTransitVRF(t)

	t.Log("Test environment setup, step 7 - Establish P4RT and gRIBI sessions")
	// The gRIBI session is established first, so that its cleanup runs after
	// the P4RT cleanup (README Cleanup steps 2 and 3).
	e.setupGRIBI(t)
	e.setupP4RT(t, nodeIDs)
	t.Log("Re-confirm that installing the trap rules did not disturb the DUT control plane")
	e.verifyControlPlane(t)

	// README Cleanup, step 1. Registered last, so it runs first.
	t.Cleanup(func() {
		t.Log("Cleanup, step 1 - Stop OTG traffic and port captures")
		ate.OTG().StopTraffic(t)
		cs := gosnappi.NewControlState()
		cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
		ate.OTG().SetControlState(t, cs)
	})
	return e
}

// disableLLDP disables LLDP globally (/lldp/config/enabled = false) to avoid
// extraneous control packets during capture (setup step 1). The cleanup
// restores the original setting, or enables LLDP if it was not configured
// (README Cleanup, step 4.7).
func (e *testEnv) disableLLDP(t *testing.T) {
	t.Helper()
	path := gnmi.OC().Lldp().Enabled().Config()
	orig := gnmi.LookupConfig(t, e.dut, path)
	gnmi.Replace(t, e.dut, path, false)
	t.Cleanup(func() {
		enabled := true
		if v, ok := orig.Val(); ok {
			enabled = v
		}
		t.Logf("Cleanup, step 4.7 - Restore LLDP (/lldp/config/enabled = %t)", enabled)
		gnmi.Replace(t, e.dut, path, enabled)
	})
}

// configureDUTInterfaces configures port1, the LACP bundles LAG-1 (port2,
// port3) and LAG-2 (port4) and the P4RT port IDs, and binds port1.0, LAG-1.0
// and LAG-2.0 to the DEFAULT network instance (setup step 1).
func (e *testEnv) configureDUTInterfaces(t *testing.T) {
	t.Helper()
	dut := e.dut
	p := e.dutPortNames
	snapshot := cfgplugins.SnapshotInterfacesConfig(t, dut, []string{p["port1"], p["port2"], p["port3"], p["port4"]})
	t.Cleanup(func() {
		// Cleanup steps 4.5 and 4.6 are sent in one SetRequest. Devices that
		// validate min-links at commit (e.g. Junos) reject removing the last
		// member of an aggregate interface that still exists, so the members
		// cannot be restored before the aggregate interfaces are removed.
		sb := &gnmi.SetBatch{}
		t.Log("Cleanup, step 4.5 - Remove the aggregate-id from the LAG members and restore the DUT port configuration")
		cfgplugins.RestoreInterfacesConfig(t, dut, sb, snapshot)
		t.Log("Cleanup, step 4.6 - Remove the LACP configuration and the aggregate interfaces")
		for _, lag := range []string{e.lag1, e.lag2} {
			if lag == "" {
				continue
			}
			gnmi.BatchDelete(sb, gnmi.OC().Lacp().Interface(lag).Config())
			gnmi.BatchDelete(sb, gnmi.OC().Interface(lag).Config())
		}
		sb.Set(t, dut)
	})

	// port1, subinterface 0: 192.0.2.1/30, 2001:db8:1::1/126, P4RT port ID 10.
	i1 := dutPort1.NewOCInterface(p["port1"], dut)
	i1.Id = ygot.Uint32(p4rtPortIDs["port1"])
	gnmi.Replace(t, dut, gnmi.OC().Interface(p["port1"]).Config(), i1)

	// LAG-1 (port2 ID 11, port3 ID 12): 192.0.2.5/30, 2001:db8:2::1/126.
	// LAG-2 (port4 ID 13): 192.0.2.9/30, 2001:db8:3::1/126. Both use LACP
	// (ACTIVE, FAST) and min-links 1. NextAggregateInterface returns the first
	// unused aggregate interface name, so LAG-1 is configured before the name of
	// LAG-2 is requested.
	e.lag1 = e.configureLAG(t, dutLAG1, []string{"port2", "port3"})
	e.lag2 = e.configureLAG(t, dutLAG2, []string{"port4"})
	t.Logf("DUT LAG-1 (Port-Channel1) is %s, DUT LAG-2 (Port-Channel2) is %s", e.lag1, e.lag2)

	if deviations.ExplicitPortSpeed(dut) {
		for _, id := range dutPortIDs {
			fptest.SetPortSpeed(t, dut.Port(t, id))
		}
	}

	// Bind port1.0, LAG-1.0 and LAG-2.0 to the DEFAULT network instance.
	// OpenConfig places an interface that is not attached to another network
	// instance in DEFAULT implicitly, so the explicit binding is only configured
	// on devices that require it (explicit_interface_in_default_vrf); Cleanup
	// step 4.4 removes it.
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		bindings := cfgplugins.DefaultNetworkInstanceInterfacesConfig{Interfaces: []string{p["port1"], e.lag1, e.lag2}}
		sb := &gnmi.SetBatch{}
		cfgplugins.AssignInterfacesToDefaultNetworkInstance(t, dut, sb, bindings)
		sb.Set(t, dut)
		t.Cleanup(func() {
			t.Log("Cleanup, step 4.4 - Remove the DEFAULT network instance interface bindings")
			bindings.Delete = true
			db := &gnmi.SetBatch{}
			cfgplugins.AssignInterfacesToDefaultNetworkInstance(t, dut, db, bindings)
			db.Set(t, dut)
		})
	}
}

// configureLAG configures an LACP bundle with the attributes a and the DUT
// ports memberIDs, including the P4RT port IDs of the members, and returns the
// name of the aggregate interface.
func (e *testEnv) configureLAG(t *testing.T, a attrs.Attributes, memberIDs []string) string {
	t.Helper()
	dut := e.dut
	aggID := netutil.NextAggregateInterface(t, dut)
	var members []*ondatra.Port
	for _, id := range memberIDs {
		members = append(members, dut.Port(t, id))
	}
	if deviations.AggregateAtomicUpdate(dut) {
		cfgplugins.SetupAggregateAtomically(t, dut, aggID, members)
	}
	active, fast := oc.Lacp_LacpActivityType_ACTIVE, oc.Lacp_LacpPeriodType_FAST
	b := &gnmi.SetBatch{}
	cfgplugins.NewAggregateInterface(t, dut, b, &cfgplugins.DUTAggData{
		Attributes:   a,
		OndatraPorts: members,
		LagName:      aggID,
		LacpParams:   &cfgplugins.LACPParams{Activity: &active, Period: &fast},
		AggType:      oc.IfAggregate_AggregationType_LACP,
	})
	// min-links 1. NewAggregateInterface deletes min-links in the same
	// SetRequest, and gNMI applies updates after deletes and replaces.
	gnmi.BatchUpdate(b, gnmi.OC().Interface(aggID).Aggregation().MinLinks().Config(), uint16(1))
	// /interfaces/interface[name=<member>]/config/id. Updates are applied after
	// the replace of the member configuration in the same SetRequest.
	for _, m := range members {
		gnmi.BatchUpdate(b, gnmi.OC().Interface(m.Name()).Id().Config(), p4rtPortIDs[m.ID()])
	}
	b.Set(t, dut)
	return aggID
}

// configureATE configures ATE port 1, ATE LAG-1 (port2, port3) and ATE LAG-2
// (port4) with LACP, IS-IS on both LAGs and iBGP on LAG-1 (setup step 2), and
// adds the probe flows of all subtests.
//
// The probe flows need the MAC addresses that OTG resolves for DUT port1 and
// LAG-1, so the configuration is pushed twice: first without flows, to learn
// the MAC addresses after ARP and ND complete, and then with the flows. After
// each push, startProtocols waits for ATE port 1, both ATE LAGs and ARP and ND.
func (e *testEnv) configureATE(t *testing.T) {
	t.Helper()
	otg := e.ate.OTG()
	cfg := gosnappi.NewConfig()

	// ATE port 1: 192.0.2.2/30 (gateway 192.0.2.1), 2001:db8:1::2/126 (gateway
	// 2001:db8:1::1), MAC 02:00:01:01:01:01.
	atePort1.AddToOTG(cfg, e.ate.Port(t, "port1"), &dutPort1)

	// ATE LAG-1 (members port2 and port3, LACP active): 192.0.2.6/30,
	// 2001:db8:2::2/126, MAC 02:00:01:01:01:02.
	lag1Dev := addOTGLAG(cfg, ateLAG1, dutLAG1, []string{"port2", "port3"})
	// ATE LAG-2 (member port4, LACP active): 192.0.2.10/30, 2001:db8:3::2/126,
	// MAC 02:00:01:01:01:03.
	lag2Dev := addOTGLAG(cfg, ateLAG2, dutLAG2, []string{"port4"})

	// IS-IS level 2 on both LAGs, advertising the same anycast addresses with
	// metric 10, so that the DUT IGP routes to them are ECMP across both LAGs.
	addOTGISIS(lag1Dev, ateLAG1, ateLAG1ISISSystemID)
	addOTGISIS(lag2Dev, ateLAG2, ateLAG2ISISSystemID)

	// iBGP (AS 64500) on LAG-1, advertising the BGP prefixes with the anycast
	// addresses as manual next hop.
	addOTGBGP(lag1Dev)

	// Packet capture. Captures are part of the pushed configuration. ATE port 1
	// is captured in P4RT-5.4.5; the LAG member ports are captured for the
	// egress ground truth of P4RT-5.4.1 to P4RT-5.4.4 unless the ATE cannot
	// capture on LAG members.
	capturePorts := []string{"port1"}
	if e.captureLAGMembers {
		capturePorts = append(capturePorts, egressATEPorts...)
	}
	cfg.Captures().Add().SetName("probe_capture").SetPortNames(capturePorts).SetFormat(gosnappi.CaptureFormat.PCAP)

	otg.PushConfig(t, cfg)
	e.startProtocols(t, cfg)

	e.dutPort1MACv4 = neighborMAC(t, e.ate, atePort1.Name+".Eth", dutPort1.IPv4, false)
	e.dutPort1MACv6 = neighborMAC(t, e.ate, atePort1.Name+".Eth", dutPort1.IPv6, true)
	e.lag1MACv4 = neighborMAC(t, e.ate, ateLAG1.Name+".Eth", dutLAG1.IPv4, false)
	e.lag1MACv6 = neighborMAC(t, e.ate, ateLAG1.Name+".Eth", dutLAG1.IPv6, true)
	t.Logf("DUT port1 MAC: %s (IPv4), %s (IPv6); DUT LAG-1 MAC: %s (IPv4), %s (IPv6)", e.dutPort1MACv4, e.dutPort1MACv6, e.lag1MACv4, e.lag1MACv6)

	e.addProbeFlows(cfg)
	otg.PushConfig(t, cfg)
	e.startProtocols(t, cfg)
	e.otgConfig = cfg
}

// startProtocols starts the OTG protocols after a configuration push and waits
// until ATE port 1 and both ATE LAGs are UP and ARP and ND have resolved the
// DUT gateways on all ATE interfaces. An ATE LAG device can send its ARP and
// ND requests before LACP has converged and then not resolve the gateway, so
// if the gateways are not resolved within arpAttemptTimeout once the links are
// up, the protocols are stopped and started again, up to arpAttempts times.
func (e *testEnv) startProtocols(t *testing.T, cfg gosnappi.Config) {
	t.Helper()
	otg := e.ate.OTG()
	for attempt := 1; ; attempt++ {
		otg.StartProtocols(t)
		e.awaitATELinksUp(t, cfg)
		unresolved := unresolvedNeighbors(t, e.ate, cfg, arpAttemptTimeout)
		if len(unresolved) == 0 {
			return
		}
		if attempt == arpAttempts {
			t.Fatalf("ARP/ND did not resolve the DUT gateways on OTG interfaces %v in %d attempts", unresolved, arpAttempts)
		}
		t.Logf("ARP/ND did not resolve the DUT gateways on OTG interfaces %v within %v (attempt %d of %d); restarting the OTG protocols", unresolved, arpAttemptTimeout, attempt, arpAttempts)
		otg.StopProtocols(t)
	}
}

// unresolvedNeighbors waits until every OTG Ethernet interface of cfg has an
// IPv4 and an IPv6 neighbor entry, for at most timeout in total, and returns
// the interfaces and address families that have none.
func unresolvedNeighbors(t *testing.T, ate *ondatra.ATEDevice, cfg gosnappi.Config, timeout time.Duration) []string {
	t.Helper()
	otg := ate.OTG()
	deadline := time.Now().Add(timeout)
	var unresolved []string
	for _, d := range cfg.Devices().Items() {
		eth := d.Ethernets().Items()[0]
		queries := map[string]ygnmi.WildcardQuery[string]{
			"IPv4": gnmi.OTG().Interface(eth.Name()).Ipv4NeighborAny().LinkLayerAddress().State(),
			"IPv6": gnmi.OTG().Interface(eth.Name()).Ipv6NeighborAny().LinkLayerAddress().State(),
		}
		for _, family := range []string{"IPv4", "IPv6"} {
			wait := max(time.Until(deadline), time.Second)
			if _, ok := gnmi.WatchAll(t, otg, queries[family], wait, func(v *ygnmi.Value[string]) bool {
				return v.IsPresent()
			}).Await(t); !ok {
				unresolved = append(unresolved, fmt.Sprintf("%s (%s)", eth.Name(), family))
			}
		}
	}
	return unresolved
}

// awaitATELinksUp waits until the link of ATE port 1 is UP and ATE LAG-1 and
// LAG-2 are UP after an OTG configuration push (setup step 2). The ATE devices
// resolve the DUT gateways (ARP and ND) only over links that are up, and the
// LAG devices only after LACP has converged, so this wait runs before
// otgutils.WaitForARP. If a link or LAG does not come up, the OTG port, LAG and
// LACP metrics and the DUT port and LACP state are logged, to show which side
// did not come up.
func (e *testEnv) awaitATELinksUp(t *testing.T, cfg gosnappi.Config) {
	t.Helper()
	otg := e.ate.OTG()
	fail := func(format string, args ...any) {
		t.Helper()
		t.Errorf(format, args...)
		otgutils.LogPortMetrics(t, otg, cfg)
		otgutils.LogLAGMetrics(t, otg, cfg)
		otgutils.LogLACPMetrics(t, otg, cfg)
		e.logDUTLinkState(t)
		t.FailNow()
	}
	if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Port("port1").Link().State(), operStatusTimeout, func(v *ygnmi.Value[otgtelemetry.E_Port_Link]) bool {
		link, present := v.Val()
		return present && link == otgtelemetry.Port_Link_UP
	}).Await(t); !ok {
		fail("ATE port1 link is not UP within %v after the OTG configuration push", operStatusTimeout)
	}
	for _, lag := range []string{ateLAG1.Name, ateLAG2.Name} {
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Lag(lag).OperStatus().State(), lacpTimeout, func(v *ygnmi.Value[otgtelemetry.E_Lag_OperStatus]) bool {
			status, present := v.Val()
			return present && status == otgtelemetry.Lag_OperStatus_UP
		}).Await(t); !ok {
			fail("ATE %s is not UP within %v after the OTG configuration push", lag, lacpTimeout)
		}
	}
}

// logDUTLinkState logs the oper-status of the DUT ports and the LACP member
// state of the DUT LAGs, to diagnose an ATE link or LAG that does not come up.
func (e *testEnv) logDUTLinkState(t *testing.T) {
	t.Helper()
	for _, id := range dutPortIDs {
		name := e.dutPortNames[id]
		status, ok := gnmi.Lookup(t, e.dut, gnmi.OC().Interface(name).OperStatus().State()).Val()
		t.Logf("DUT %s (%s): oper-status %v (present: %t)", id, name, status, ok)
	}
	for _, lag := range []string{e.lag1, e.lag2} {
		lacp, ok := gnmi.Lookup(t, e.dut, gnmi.OC().Lacp().Interface(lag).State()).Val()
		if !ok {
			t.Logf("DUT %s: no LACP state", lag)
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(lacp.Member)) {
			m := lacp.Member[name]
			t.Logf("DUT %s LACP member %s: synchronization %v, collecting %t, distributing %t", lag, name, m.GetSynchronization(), m.GetCollecting(), m.GetDistributing())
		}
	}
}

// addOTGLAG adds to cfg an LACP LAG a with the member ports memberIDs and a
// device attached to it, with the IPv4 and IPv6 gateways of the DUT side peer.
func addOTGLAG(cfg gosnappi.Config, a, peer attrs.Attributes, memberIDs []string) gosnappi.Device {
	lag := cfg.Lags().Add().SetName(a.Name)
	lag.Protocol().Lacp().SetActorKey(1).SetActorSystemPriority(1).SetActorSystemId(a.MAC)
	for i, id := range memberIDs {
		cfg.Ports().Add().SetName(id)
		lp := lag.Ports().Add().SetPortName(id)
		lp.Ethernet().SetMac(ateLAGMemberMACs[id]).SetName(fmt.Sprintf("%s.%s.Eth", a.Name, id))
		lp.Lacp().SetActorActivity(gosnappi.LagPortLacpActorActivity.ACTIVE).
			SetActorPortNumber(uint32(i + 1)).SetActorPortPriority(1).SetLacpduTimeout(0)
	}
	dev := cfg.Devices().Add().SetName(a.Name + ".Dev")
	eth := dev.Ethernets().Add().SetName(a.Name + ".Eth").SetMac(a.MAC)
	eth.Connection().SetLagName(lag.Name())
	eth.Ipv4Addresses().Add().SetName(a.Name + ".IPv4").
		SetAddress(a.IPv4).SetGateway(peer.IPv4).SetPrefix(uint32(a.IPv4Len))
	eth.Ipv6Addresses().Add().SetName(a.Name + ".IPv6").
		SetAddress(a.IPv6).SetGateway(peer.IPv6).SetPrefix(uint32(a.IPv6Len))
	return dev
}

// addOTGISIS adds an IS-IS level 2 point-to-point router with wide metrics to
// the LAG device dev, advertising the anycast IPv4 and IPv6 addresses with
// metric 10.
func addOTGISIS(dev gosnappi.Device, a attrs.Attributes, systemID string) {
	isis := dev.Isis().SetSystemId(systemID).SetName(a.Name + ".ISIS")
	isis.Basic().SetHostname(isis.Name()).SetEnableWideMetric(true).SetLearnedLspFilter(true)
	isisIntf := isis.Interfaces().Add().SetEthName(a.Name + ".Eth").SetName(a.Name + ".ISIS.Intf").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).
		SetMetric(isisMetric)
	// Advertise the same supported protocols (IPv4 and IPv6) as the DUT hellos,
	// as the shared OTG IS-IS helpers do: a platform may not compute IP routes
	// through an IS-IS neighbor that does not list the address family.
	isisIntf.Advanced().SetAutoAdjustSupportedProtocols(true)
	v4 := isis.V4Routes().Add().SetName(a.Name + ".ISIS.AnycastV4").SetLinkMetric(isisMetric)
	v4.Addresses().Add().SetAddress(isisAnycastV4).SetPrefix(32)
	v6 := isis.V6Routes().Add().SetName(a.Name + ".ISIS.AnycastV6").SetLinkMetric(isisMetric)
	v6.Addresses().Add().SetAddress(isisAnycastV6).SetPrefix(128)
}

// addOTGBGP adds the iBGP sessions of ATE LAG-1 with the DUT over IPv4
// (192.0.2.6 to 192.0.2.5) and IPv6 (2001:db8:2::2 to 2001:db8:2::1). They
// advertise 198.18.0.0/24 with BGP next hop 198.18.255.1 and
// 2001:db8:180::/64 with BGP next hop 2001:db8:18f::1 (manual next-hop mode).
func addOTGBGP(dev gosnappi.Device) {
	bgp := dev.Bgp().SetRouterId(ateLAG1.IPv4)
	v4Peer := bgp.Ipv4Interfaces().Add().SetIpv4Name(ateLAG1.Name + ".IPv4").Peers().Add().SetName(ateLAG1.Name + ".BGP4.Peer")
	v4Peer.SetPeerAddress(dutLAG1.IPv4).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	v4Routes := v4Peer.V4Routes().Add().SetName(ateLAG1.Name + ".BGP4.Routes")
	v4Routes.SetNextHopIpv4Address(isisAnycastV4).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	v4Prefix := netip.MustParsePrefix(bgpPrefixV4)
	v4Routes.Addresses().Add().SetAddress(v4Prefix.Addr().String()).SetPrefix(uint32(v4Prefix.Bits())).SetCount(1)

	v6Peer := bgp.Ipv6Interfaces().Add().SetIpv6Name(ateLAG1.Name + ".IPv6").Peers().Add().SetName(ateLAG1.Name + ".BGP6.Peer")
	v6Peer.SetPeerAddress(dutLAG1.IPv6).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
	v6Routes := v6Peer.V6Routes().Add().SetName(ateLAG1.Name + ".BGP6.Routes")
	v6Routes.SetNextHopIpv6Address(isisAnycastV6).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	v6Prefix := netip.MustParsePrefix(bgpPrefixV6)
	v6Routes.Addresses().Add().SetAddress(v6Prefix.Addr().String()).SetPrefix(uint32(v6Prefix.Bits())).SetCount(1)
}

// addProbeFlows adds the OTG flows of all subtests to cfg: for every probe
// group, one OTG flow with TTL/HopLimit 64 (egress ground truth or forwarding
// check) and one with TTL/HopLimit 1 (traceroute probes). Each flow lists as
// receive ports the ATE ports that the forwarded or leaked packets reach, so
// that its receive counter serves the leak checks. The flows that send one
// flow at a time (egress ground truth without capture) are added per subtest
// by configureSingleFlows.
func (e *testEnv) addProbeFlows(cfg gosnappi.Config) {
	g := e.groups
	for _, grp := range []*probeGroup{g.ipv4Routed, g.ipv6Routed, g.tunnel4in4, g.tunnel6in4} {
		dstMAC := e.port1DstMAC(grp)
		grp.addOTGFlow(cfg, grp.flowName(64), dstMAC, 64, grp.firstIndex, grp.count, groundTruthPacketsPerFlow, groundTruthPPS)
		grp.addOTGFlow(cfg, grp.flowName(1), dstMAC, 1, grp.firstIndex, grp.count, probePacketsPerFlow, probePPS)
	}
	for _, grp := range []*probeGroup{g.phaseAIPv4, g.phaseAIPv6, g.phaseBIPv4, g.phaseBIPv6} {
		dstMAC := e.lag1MACv4
		if grp.kind == ipv6TCP {
			dstMAC = e.lag1MACv6
		}
		grp.addOTGFlow(cfg, grp.flowName(64), dstMAC, 64, grp.firstIndex, grp.count, groundTruthPacketsPerFlow, phaseGroundTruthPPS)
		grp.addOTGFlow(cfg, grp.flowName(1), dstMAC, 1, grp.firstIndex, grp.count, probePacketsPerFlow, phaseProbePPS)
	}
}

// port1DstMAC returns the destination MAC address of the flows of probe group
// g that ATE port 1 sends: the DUT port1 MAC address resolved by ND for IPv6
// flows, and by ARP for IPv4 flows (including the outer IPv4 header of
// tunneled flows).
func (e *testEnv) port1DstMAC(g *probeGroup) string {
	if g.kind == ipv6TCP {
		return e.dutPort1MACv6
	}
	return e.dutPort1MACv4
}

// configureSingleFlows configures the OTG flows that send the flows of probe
// group g one at a time, each with counterGroundTruthPackets packets and
// TTL/HopLimit 64, for the egress ground truth without capture (README "Egress
// ground truth without capture"). An ATE port supports a limited number of OTG
// flows (64 on some ATEs), fewer than the single flows of all subtests, so the
// OTG configuration is rebuilt with the probe flows of all subtests and the
// single flows of g only, and pushed again. The push restarts the ATE protocols,
// so the ATE links, ARP and ND, the control plane and the DEFAULT network
// instance AFT are verified again, as in setup steps 2 and 5.
func (e *testEnv) configureSingleFlows(t *testing.T, g *probeGroup) {
	t.Helper()
	otg := e.ate.OTG()
	cfg := e.otgConfig
	cfg.Flows().Clear()
	e.addProbeFlows(cfg)
	dstMAC := e.port1DstMAC(g)
	for _, i := range g.indexes() {
		g.addOTGFlow(cfg, g.singleFlowName(i), dstMAC, 64, i, 1, counterGroundTruthPackets, counterGroundTruthPPS)
	}
	otg.PushConfig(t, cfg)
	e.startProtocols(t, cfg)
	e.verifyRouting(t)
}

// neighborMAC waits until the OTG Ethernet interface ethName has resolved the
// link-layer address of ip and returns it.
func neighborMAC(t *testing.T, ate *ondatra.ATEDevice, ethName, ip string, ipv6 bool) string {
	t.Helper()
	q := gnmi.OTG().Interface(ethName).Ipv4Neighbor(ip).LinkLayerAddress().State()
	if ipv6 {
		q = gnmi.OTG().Interface(ethName).Ipv6Neighbor(ip).LinkLayerAddress().State()
	}
	v, ok := gnmi.Watch(t, ate.OTG(), q, stateTimeout, func(v *ygnmi.Value[string]) bool {
		mac, present := v.Val()
		return present && mac != ""
	}).Await(t)
	if !ok {
		t.Fatalf("OTG interface %s did not resolve the link-layer address of %s within %v", ethName, ip, stateTimeout)
	}
	mac, _ := v.Val()
	return strings.ToLower(mac)
}

// configureP4RTNodeIDs finds the INTEGRATED_CIRCUIT component of every DUT
// port, assigns a unique node ID starting at 1 to every distinct component and
// configures it (setup step 3). It returns the node ID of every component.
func (e *testEnv) configureP4RTNodeIDs(t *testing.T) map[string]uint64 {
	t.Helper()
	dut := e.dut
	// P4RTNodesByPort keeps a port only if the immediate parent of its hardware
	// port is an INTEGRATED_CIRCUIT, so all four ports must be present.
	nodesByPort := p4rtutils.P4RTNodesByPort(t, dut)
	components := make(map[string]string)
	for _, id := range dutPortIDs {
		c, ok := nodesByPort[id]
		if !ok {
			t.Fatalf("No INTEGRATED_CIRCUIT component found for DUT %s (%s): the immediate parent of its hardware port must be an INTEGRATED_CIRCUIT (P4RTNodesByPort returned %v)", id, e.dutPortNames[id], nodesByPort)
		}
		components[id] = c
	}
	// Unique node IDs, assigned in component name order starting at 1.
	nodeIDs := make(map[string]uint64)
	for _, c := range slices.Sorted(maps.Values(components)) {
		if _, ok := nodeIDs[c]; !ok {
			nodeIDs[c] = firstP4RTNodeID + uint64(len(nodeIDs))
		}
	}
	e.nodeIDByPort = make(map[string]uint64)
	for _, id := range dutPortIDs {
		e.nodeIDByPort[id] = nodeIDs[components[id]]
		t.Logf("DUT %s (%s) belongs to %s, P4RT node ID %d", id, e.dutPortNames[id], components[id], e.nodeIDByPort[id])
	}
	if components["port2"] == components["port3"] {
		t.Logf("Both members of LAG-1 belong to %s. On modular DUTs, placing port2 and port3 on different linecards extends the coverage.", components["port2"])
	}

	// Remember the node IDs configured before the test, to restore them.
	orig := make(map[string]*ygnmi.Value[uint64])
	for c := range nodeIDs {
		orig[c] = gnmi.LookupConfig(t, dut, gnmi.OC().Component(c).IntegratedCircuit().NodeId().Config())
	}
	t.Cleanup(func() {
		t.Log("Cleanup - Restore the P4RT node IDs of the integrated circuits")
		sb := &gnmi.SetBatch{}
		for c, v := range orig {
			path := gnmi.OC().Component(c).IntegratedCircuit().NodeId().Config()
			if id, ok := v.Val(); ok {
				gnmi.BatchReplace(sb, path, id)
			} else {
				gnmi.BatchDelete(sb, path)
			}
		}
		sb.Set(t, dut)
	})
	// /components/component[name=<IC>]/integrated-circuit/config/node-id.
	sb := &gnmi.SetBatch{}
	for c, id := range nodeIDs {
		gnmi.BatchUpdate(sb, gnmi.OC().Component(c).Config(), &oc.Component{
			Name:              ygot.String(c),
			IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(id)},
		})
	}
	sb.Set(t, dut)
	return nodeIDs
}

// verifyReadiness waits until the interfaces are UP, the LACP members are
// collecting, distributing and IN_SYNC, and the node IDs and P4RT port IDs are
// reflected in the state (setup step 4). All waits are ON_CHANGE streaming
// watches, not sleeps.
func (e *testEnv) verifyReadiness(t *testing.T, nodeIDs map[string]uint64) {
	t.Helper()
	for _, intf := range []string{e.dutPortNames["port1"], e.dutPortNames["port2"], e.dutPortNames["port3"], e.dutPortNames["port4"], e.lag1, e.lag2} {
		gnmi.Await(t, e.onChange(), gnmi.OC().Interface(intf).OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP)
	}
	e.awaitDUTLACPMember(t, e.lag1, "port2", true)
	e.awaitDUTLACPMember(t, e.lag1, "port3", true)
	e.awaitDUTLACPMember(t, e.lag2, "port4", true)
	for c, id := range nodeIDs {
		gnmi.Await(t, e.onChange(), gnmi.OC().Component(c).IntegratedCircuit().NodeId().State(), stateTimeout, id)
	}
	for _, id := range dutPortIDs {
		gnmi.Await(t, e.onChange(), gnmi.OC().Interface(e.dutPortNames[id]).Id().State(), stateTimeout, p4rtPortIDs[id])
	}
}

// awaitDUTLACPMember waits until the DUT LACP member portID of lag is active
// (collecting, distributing and IN_SYNC) or, if active is false, until it is
// no longer collecting or distributing. Only the member state leaves of README
// setup step 4 are streamed (ON_CHANGE), not the member counters.
func (e *testEnv) awaitDUTLACPMember(t *testing.T, lag, portID string, active bool) {
	t.Helper()
	member := e.dutPortNames[portID]
	path := gnmi.OC().Lacp().Interface(lag).Member(member)
	batch := gnmi.OCBatch()
	batch.AddPaths(path.Collecting(), path.Distributing(), path.Synchronization())
	_, ok := gnmi.Watch(t, e.onChange(), batch.State(), lacpTimeout, func(v *ygnmi.Value[*oc.Root]) bool {
		root, present := v.Val()
		m := root.GetLacp().GetInterface(lag).GetMember(member)
		if !active {
			return !present || m == nil || (!m.GetCollecting() && !m.GetDistributing())
		}
		return present && m != nil && m.GetCollecting() && m.GetDistributing() && m.GetSynchronization() == oc.Lacp_LacpSynchronizationType_IN_SYNC
	}).Await(t)
	if !ok {
		want := "collecting, distributing and IN_SYNC"
		if !active {
			want = "not collecting and not distributing"
		}
		t.Fatalf("DUT LACP member %s (%s) of %s is not %s within %v", portID, member, lag, want, lacpTimeout)
	}
	// /lacp/interfaces/interface/members/member/state/interface is read with its
	// own state query: a batch of member leaves subscribes to it with a wildcard
	// for the config/state container, which some devices reject.
	if active && !deviations.LACPInterfaceMemberStateInterfaceUnsupported(e.dut) {
		gnmi.Await(t, e.onChange(), path.Interface().State(), lacpTimeout, member)
	}
}

// awaitOTGLACPMember waits until the OTG LACP member port is collecting and
// distributing or, if active is false, until it is neither.
func awaitOTGLACPMember(t *testing.T, ate *ondatra.ATEDevice, port string, active bool) {
	t.Helper()
	q := gnmi.OTG().Lacp().LagMember(port).State()
	_, ok := gnmi.Watch(t, ate.OTG(), q, lacpTimeout, func(v *ygnmi.Value[*otgtelemetry.Lacp_LagMember]) bool {
		m, present := v.Val()
		if !active {
			return !present || (!m.GetCollecting() && !m.GetDistributing())
		}
		return present && m.GetCollecting() && m.GetDistributing()
	}).Await(t)
	if !ok {
		t.Fatalf("OTG LACP member %s: collecting and distributing did not become %t within %v", port, active, lacpTimeout)
	}
}

// isisAdjacencyState returns the query of the state of the IS-IS level 2
// adjacencies on interface intf, as configured by cfgplugins.NewISIS.
func (e *testEnv) isisAdjacencyState(intf string) ygnmi.WildcardQuery[oc.E_Isis_IsisInterfaceAdjState] {
	dni := deviations.DefaultNetworkInstance(e.dut)
	return gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Isis().
		Interface(isisInterfaceID(e.dut, intf)).Level(2).AdjacencyAny().AdjacencyState().State()
}

// isisNeighborIPv6 returns the query of the neighbor-ipv6-address of the IS-IS
// level 2 adjacencies on interface intf.
func (e *testEnv) isisNeighborIPv6(intf string) ygnmi.WildcardQuery[string] {
	dni := deviations.DefaultNetworkInstance(e.dut)
	return gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Isis().
		Interface(isisInterfaceID(e.dut, intf)).Level(2).AdjacencyAny().NeighborIpv6Address().State()
}

// isisInterfaceID returns the IS-IS interface-id of interface intf, as
// configured by cfgplugins.NewISIS.
func isisInterfaceID(dut *ondatra.DUTDevice, intf string) string {
	if (deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut)) && !strings.Contains(intf, ".") {
		return intf + ".0"
	}
	return intf
}

// bgpNeighborConfig returns the configuration query of the BGP neighbor addr
// of the DEFAULT network instance, as configured by cfgplugins.ConfigureDUTBGP.
func (e *testEnv) bgpNeighborConfig(addr string) ygnmi.ConfigQuery[*oc.NetworkInstance_Protocol_Bgp_Neighbor] {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(e.dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp().Neighbor(addr).Config()
}

// bgpPeerGroupConfig returns the configuration query of the BGP peer group
// name of the DEFAULT network instance.
func (e *testEnv) bgpPeerGroupConfig(name string) ygnmi.ConfigQuery[*oc.NetworkInstance_Protocol_Bgp_PeerGroup] {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(e.dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp().PeerGroup(name).Config()
}

// bgpSessionState returns the query of the session state of the BGP neighbor
// addr of the DEFAULT network instance.
func (e *testEnv) bgpSessionState(addr string) ygnmi.SingletonQuery[oc.E_Bgp_Neighbor_SessionState] {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(e.dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp().Neighbor(addr).SessionState().State()
}

// configureRouting configures IS-IS level 2 on both LAGs, iBGP with ATE LAG-1
// and the reverse-direction static routes in the DEFAULT network instance
// (setup step 5).
func (e *testEnv) configureRouting(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	t.Cleanup(func() { e.removeRouting(t) })

	// IS-IS level 2 on both LAGs: point-to-point, wide metrics, IPv4 and IPv6
	// unicast, and the same metric 10 for both address families on both LAGs,
	// so that the bandwidth difference between the LAGs cannot remove the ECMP
	// split. cfgplugins.NewISIS handles the IS-IS deviations
	// (isis_instance_enabled_required, isis_level_enabled,
	// missing_isis_interface_afi_safi_enable, interface_ref_interface_id_format,
	// isis_single_topology_required). It sets the level 2 metric on every
	// platform: no platform of this test uses isis_interface_afi_unsupported,
	// with which the README lets a platform keep its default (equal) metric.
	isisBatch := &gnmi.SetBatch{}
	cfgplugins.NewISIS(t, dut, &cfgplugins.ISISGlobalParams{
		DUTArea:             isisAreaAddress,
		DUTSysID:            isisDUTSystemID,
		NetworkInstanceName: dni,
		ISISInterfaceNames:  []string{e.lag1, e.lag2},
	}, isisBatch)
	// Every IS-IS interface also gets an explicit interface-ref (the LAG,
	// subinterface 0), unless the platform does not support it.
	isis := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Isis()
	if !deviations.InterfaceRefConfigUnsupported(dut) {
		for _, lag := range []string{e.lag1, e.lag2} {
			gnmi.BatchUpdate(isisBatch, isis.Interface(isisInterfaceID(dut, lag)).InterfaceRef().Config(), &oc.NetworkInstance_Protocol_Isis_Interface_InterfaceRef{
				Interface:    ygot.String(lag),
				Subinterface: ygot.Uint32(0),
			})
		}
	}
	// Platforms that install a single IS-IS path by default set max-ecmp-paths,
	// so that the anycast routes are ECMP across both LAGs (max_ecmp_paths).
	if deviations.MaxEcmpPaths(dut) {
		gnmi.BatchUpdate(isisBatch, isis.Global().MaxEcmpPaths().Config(), isisMaxECMPPaths)
	}
	isisBatch.Set(t, dut)

	// iBGP: local AS 64500, router-id 192.0.2.1, neighbors 192.0.2.6
	// (IPV4_UNICAST) and 2001:db8:2::2 (IPV6_UNICAST) with peer AS 64500, and
	// default-import-policy ACCEPT_ROUTE on each neighbor's address family.
	// Each neighbor is also placed in a peer group of its address family that
	// only carries the peer AS, because some platforms (e.g. Nokia SR Linux)
	// reject a neighbor without a peer group. The peer group is configured in
	// the same SetRequest, since a neighbor cannot reference a peer group that
	// does not exist.
	bgpBatch := &gnmi.SetBatch{}
	if deviations.BgpDefaultPolicyUnsupported(dut) || deviations.DefaultImportExportPolicyUnsupported(dut) {
		if _, err := cfgplugins.ConfigureBGPRoutePolicy(t, bgpBatch, cfgplugins.BGPPolicyConfig{PolicyName: acceptAllPolicy, StatementID: "accept-all"}); err != nil {
			t.Fatalf("Could not configure BGP import policy %s: %v", acceptAllPolicy, err)
		}
		e.acceptAllPolicyConfigured = true
	}
	cfgplugins.ConfigureDUTBGP(t, dut, bgpBatch, cfgplugins.BGPConfig{DutAS: dutAS, RouterID: dutPort1.IPv4})
	for _, nbr := range []struct {
		addr      string
		peerGroup string
		isV4      bool
	}{{ateLAG1.IPv4, bgpPeerGroupV4, true}, {ateLAG1.IPv6, bgpPeerGroupV6, false}} {
		gnmi.BatchUpdate(bgpBatch, e.bgpPeerGroupConfig(nbr.peerGroup), &oc.NetworkInstance_Protocol_Bgp_PeerGroup{
			PeerGroupName: ygot.String(nbr.peerGroup),
			PeerAs:        ygot.Uint32(dutAS),
		})
		n := &oc.NetworkInstance_Protocol_Bgp_Neighbor{
			NeighborAddress: ygot.String(nbr.addr),
			PeerAs:          ygot.Uint32(dutAS),
			PeerGroup:       ygot.String(nbr.peerGroup),
			Enabled:         ygot.Bool(true),
		}
		cfgplugins.ConfigurePeer(n, dut,
			cfgplugins.WithPeerAfiSafiEnabled(nbr.isV4, "", "", false),
			acceptAllImport(nbr.isV4))
		gnmi.BatchUpdate(bgpBatch, e.bgpNeighborConfig(nbr.addr), n)
	}
	bgpBatch.Set(t, dut)

	// Reverse-direction static routes toward ATE port 1: 198.18.2.0/24 via
	// 192.0.2.2 and 2001:db8:182::/64 via 2001:db8:1::2. The next hops are
	// directly connected, so recurse is left at its default.
	staticBatch := &gnmi.SetBatch{}
	for _, r := range e.staticRoutes() {
		if _, err := cfgplugins.NewStaticRouteCfg(staticBatch, r, dut); err != nil {
			t.Fatalf("Could not configure static route %s: %v", r.Prefix, err)
		}
	}
	staticBatch.Set(t, dut)
}

// acceptAllImport makes a BGP neighbor accept all routes of its IPv4 (isV4) or
// IPv6 unicast AFI-SAFI with default-import-policy ACCEPT_ROUTE. Platforms
// without BGP default policies (bgp_default_policy_unsupported,
// default_import_export_policy_unsupported) use the accept-all import policy
// instead, and platforms with route_policy_under_afi_unsupported apply the
// policy to the neighbor instead of the AFI-SAFI.
func acceptAllImport(isV4 bool) cfgplugins.PeerOption {
	return func(n *oc.NetworkInstance_Protocol_Bgp_Neighbor, dut *ondatra.DUTDevice) {
		var applyPolicy interface {
			SetDefaultImportPolicy(oc.E_RoutingPolicy_DefaultPolicyType)
			SetImportPolicy([]string)
		}
		switch {
		case deviations.RoutePolicyUnderAFIUnsupported(dut):
			applyPolicy = n.GetOrCreateApplyPolicy()
		case isV4:
			applyPolicy = n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateApplyPolicy()
		default:
			applyPolicy = n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).GetOrCreateApplyPolicy()
		}
		if deviations.BgpDefaultPolicyUnsupported(dut) || deviations.DefaultImportExportPolicyUnsupported(dut) {
			applyPolicy.SetImportPolicy([]string{acceptAllPolicy})
			return
		}
		applyPolicy.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
	}
}

// staticRoutes returns the reverse-direction static routes toward ATE port 1.
func (e *testEnv) staticRoutes() []*cfgplugins.StaticRouteCfg {
	dni := deviations.DefaultNetworkInstance(e.dut)
	return []*cfgplugins.StaticRouteCfg{{
		NetworkInstance: dni,
		Prefix:          staticPrefixV4,
		NextHops:        map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{"0": oc.UnionString(atePort1.IPv4)},
	}, {
		NetworkInstance: dni,
		Prefix:          staticPrefixV6,
		NextHops:        map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{"0": oc.UnionString(atePort1.IPv6)},
	}}
}

// removeRouting removes the static routes, IS-IS and BGP configuration
// (README Cleanup, step 4.3).
func (e *testEnv) removeRouting(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	t.Log("Cleanup, step 4.3 - Remove the BGP, IS-IS and static route configuration")
	sb := &gnmi.SetBatch{}
	for _, r := range e.staticRoutes() {
		r.RemoveStaticRoute = true
		if _, err := cfgplugins.NewStaticRouteCfg(sb, r, dut); err != nil {
			t.Errorf("Could not remove static route %s: %v", r.Prefix, err)
		}
	}
	gnmi.BatchDelete(sb, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Config())
	sb.Set(t, dut)
	cfgplugins.BGPClearConfig(t, dut)
	if e.acceptAllPolicyConfigured {
		gnmi.Delete(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(acceptAllPolicy).Config())
	}
}

// verifyRouting waits for the IS-IS adjacencies and BGP sessions and validates
// the DEFAULT network instance AFT (setup step 5). The protocol state is
// streamed with ON_CHANGE subscriptions.
func (e *testEnv) verifyRouting(t *testing.T) {
	t.Helper()
	// OTG protocols were started in setup step 2; ARP and ND are resolved on
	// all ATE links before any traffic is sent.
	otgutils.WaitForARP(t, e.ate.OTG(), e.otgConfig, "IPv4")
	otgutils.WaitForARP(t, e.ate.OTG(), e.otgConfig, "IPv6")
	e.verifyControlPlane(t)

	// IS-IS uses link-local next hops for IPv6 (RFC 5308): the IPv6 next hops
	// of the anycast route are the neighbor-ipv6-address values of the IS-IS
	// adjacencies on LAG-1 and LAG-2.
	v6NHs := make(map[string]bool)
	for _, lag := range []string{e.lag1, e.lag2} {
		v, ok := gnmi.WatchAll(t, e.onChange(), e.isisNeighborIPv6(lag), protocolTimeout, func(v *ygnmi.Value[string]) bool {
			addr, present := v.Val()
			return present && addr != ""
		}).Await(t)
		if !ok {
			t.Fatalf("IS-IS adjacency on %s does not report a neighbor-ipv6-address within %v", lag, protocolTimeout)
		}
		raw, _ := v.Val()
		addr, err := netip.ParseAddr(raw)
		if err != nil || !addr.IsLinkLocalUnicast() {
			t.Fatalf("IS-IS adjacency on %s reports neighbor-ipv6-address %q, want an address in fe80::/10", lag, raw)
		}
		v6NHs[addr.String()] = true
	}
	if len(v6NHs) != 2 {
		t.Fatalf("IS-IS adjacencies on %s and %s report the same neighbor-ipv6-address %v, want two distinct addresses", e.lag1, e.lag2, v6NHs)
	}
	e.verifyDefaultAFT(t, v6NHs)
}

// verifyDefaultAFT validates through gNMI AFT telemetry (gNMI.Subscribe
// ON_CHANGE) that the iBGP prefixes are present in the DEFAULT AFT and that
// the next-hop-group of the IS-IS anycast routes contains exactly the two next
// hops over LAG-1 and LAG-2 (setup step 5). The next-hop-group IDs are read
// from the AFT. The AFT entries, next-hop-groups and next hops are watched in
// one batch, so that the check follows an anycast entry that moves to a new
// next-hop-group while IS-IS converges.
func (e *testEnv) verifyDefaultAFT(t *testing.T, v6NHs map[string]bool) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	afts := gnmi.OC().NetworkInstance(dni).Afts()
	anycastV4, anycastV6 := isisAnycastV4+"/32", isisAnycastV6+"/128"
	wantIPs := map[string]map[string]bool{
		anycastV4: {ateLAG1.IPv4: true, ateLAG2.IPv4: true},
		anycastV6: v6NHs,
	}
	wantIntfs := map[string]bool{e.lag1: true, e.lag2: true}
	// Platforms that do not report the next-hop interface name in AFT skip the
	// interface check (skip_interface_name_check); the IP checks still apply.
	checkIntf := !deviations.SkipInterfaceNameCheck(dut)

	batch := gnmi.OCBatch()
	batch.AddPaths(afts.Ipv4Entry(bgpPrefixV4), afts.Ipv6Entry(bgpPrefixV6), afts.Ipv4Entry(anycastV4), afts.Ipv6Entry(anycastV6), afts.NextHopGroupAny(), afts.NextHopAny())
	status := "no AFT data received" // What is still missing, for the failure message.
	_, ok := gnmi.Watch(t, e.onChange(), batch.State(), aftConvergenceTimeout, func(v *ygnmi.Value[*oc.Root]) bool {
		root, _ := v.Val()
		aft := root.GetNetworkInstance(dni).GetAfts()
		nhgIDs := map[string]uint64{
			bgpPrefixV4: aft.GetIpv4Entry(bgpPrefixV4).GetNextHopGroup(),
			bgpPrefixV6: aft.GetIpv6Entry(bgpPrefixV6).GetNextHopGroup(),
			anycastV4:   aft.GetIpv4Entry(anycastV4).GetNextHopGroup(),
			anycastV6:   aft.GetIpv6Entry(anycastV6).GetNextHopGroup(),
		}
		for _, p := range []string{bgpPrefixV4, bgpPrefixV6, anycastV4, anycastV6} {
			if nhgIDs[p] == 0 {
				status = fmt.Sprintf("AFT entry %s is missing or has no next-hop-group", p)
				return false
			}
		}
		for _, p := range []string{anycastV4, anycastV6} {
			nhg := aft.GetNextHopGroup(nhgIDs[p])
			if nhg == nil {
				status = fmt.Sprintf("AFT entry %s uses next-hop-group %d, which is missing", p, nhgIDs[p])
				return false
			}
			gotIPs, gotIntfs := make(map[string]bool), make(map[string]bool)
			for idx := range nhg.NextHop {
				nh := aft.GetNextHop(idx)
				ip := nh.GetIpAddress()
				if addr, err := netip.ParseAddr(ip); err == nil {
					ip = addr.String()
				}
				gotIPs[ip] = true
				gotIntfs[nh.GetInterfaceRef().GetInterface()] = true
			}
			if len(nhg.NextHop) != 2 || !maps.Equal(gotIPs, wantIPs[p]) || (checkIntf && !maps.Equal(gotIntfs, wantIntfs)) {
				status = fmt.Sprintf("AFT entry %s uses next-hop-group %d with %d next hops, IP addresses %v and interfaces %v; want 2 next hops, IP addresses %v and interfaces %v",
					p, nhgIDs[p], len(nhg.NextHop), slices.Sorted(maps.Keys(gotIPs)), slices.Sorted(maps.Keys(gotIntfs)), slices.Sorted(maps.Keys(wantIPs[p])), slices.Sorted(maps.Keys(wantIntfs)))
				return false
			}
		}
		return true
	}).Await(t)
	if !ok {
		t.Fatalf("DEFAULT AFT did not converge within %v: %s", aftConvergenceTimeout, status)
	}
}

// verifyControlPlane waits until both IS-IS adjacencies are UP and both BGP
// sessions are ESTABLISHED (ON_CHANGE streaming watches).
func (e *testEnv) verifyControlPlane(t *testing.T) {
	t.Helper()
	for _, lag := range []string{e.lag1, e.lag2} {
		if _, ok := gnmi.WatchAll(t, e.onChange(), e.isisAdjacencyState(lag), protocolTimeout, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			s, present := v.Val()
			return present && s == oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t); !ok {
			t.Fatalf("IS-IS adjacency on %s is not UP within %v", lag, protocolTimeout)
		}
	}
	for _, nbr := range []string{ateLAG1.IPv4, ateLAG1.IPv6} {
		if _, ok := gnmi.Watch(t, e.onChange(), e.bgpSessionState(nbr), protocolTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			s, present := v.Val()
			return present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t); !ok {
			t.Fatalf("BGP neighbor %s is not ESTABLISHED within %v", nbr, protocolTimeout)
		}
	}
}

// configureTransitVRF creates network instance TE_VRF_111 (L3VRF) (setup step
// 6). The VRF selection policy that steers tunneled transit traffic into it
// is only applied inside P4RT-5.4.3 and P4RT-5.4.4.
func (e *testEnv) configureTransitVRF(t *testing.T) {
	t.Helper()
	dut := e.dut
	sb := &gnmi.SetBatch{}
	cfgplugins.NewNetworkInstance(t, dut, sb, &cfgplugins.NetworkInstanceParams{Name: teVRF111})
	sb.Set(t, dut)
	t.Cleanup(func() {
		t.Logf("Cleanup, step 4.2 - Remove network instance %s", teVRF111)
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(teVRF111).Config())
	})
	// Registered after the network instance cleanup, so that it runs first:
	// nothing may be deleted while the policy still references TE_VRF_111.
	t.Cleanup(func() {
		t.Logf("Cleanup, step 4.1 - Remove any remaining %s binding and the policy", vrfSelectionPolicy)
		e.deleteVRFSelectionPolicy(t)
	})
}

// setupGRIBI connects a primary gRIBI client (SINGLE_PRIMARY, PRESERVE,
// RIB_AND_FIB_ACK), makes it leader with an election ID one higher than the
// current one reported by the DUT, and flushes TE_VRF_111 and then DEFAULT
// (setup step 7).
func (e *testEnv) setupGRIBI(t *testing.T) {
	t.Helper()
	e.gribi = &gribi.Client{DUT: e.dut, FIBACK: true, Persistence: true}
	if err := e.gribi.Start(t); err != nil {
		t.Fatalf("Could not start the gRIBI client: %v", err)
	}
	t.Cleanup(func() {
		t.Logf("Cleanup, step 3 - Flush %s and then DEFAULT, and close the gRIBI session", teVRF111)
		e.flushGRIBI(t)
		e.gribi.Close(t)
	})
	e.gribi.BecomeLeader(t)
	// Entries in TE_VRF_111 reference next-hop-groups in DEFAULT, so TE_VRF_111
	// is flushed first.
	e.gribi.Flush(t, e.gribi.ElectionID(), teVRF111)
	e.gribi.Flush(t, e.gribi.ElectionID(), deviations.DefaultNetworkInstance(e.dut))
}

// flushGRIBI flushes the gRIBI entries of TE_VRF_111 and then of DEFAULT.
func (e *testEnv) flushGRIBI(t *testing.T) {
	t.Helper()
	for _, ni := range []string{teVRF111, deviations.DefaultNetworkInstance(e.dut)} {
		if _, err := gribi.Flush(e.gribi.Fluent(t), e.gribi.ElectionID(), ni); err != nil {
			t.Errorf("gRIBI Flush of network instance %s failed: %v", ni, err)
		}
	}
}

// setupP4RT connects a primary P4RT client to every node, pushes the WBB
// P4Info and installs the IPv4 and IPv6 traceroute trap rules (setup step 7).
func (e *testEnv) setupP4RT(t *testing.T, nodeIDs map[string]uint64) {
	t.Helper()
	p4Info, err := utils.P4InfoLoad(p4InfoFile)
	if err != nil {
		t.Fatalf("Could not load the P4Info file %s: %v", *p4InfoFile, err)
	}
	// The election ID must be higher than any election ID already used on the
	// devices. Other tests use small fixed election IDs and earlier runs of this
	// test used earlier timestamps, so the current time is used.
	electionID := &p4v1pb.Uint128{Low: uint64(time.Now().UnixNano())}
	e.streams = make(map[uint64]*packetInStream)
	for _, id := range slices.Sorted(maps.Values(nodeIDs)) {
		client := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
		if err := client.P4rtClientSet(e.dut.RawAPIs().P4RT(t)); err != nil {
			t.Fatalf("Could not initialize the P4RT client of node %d: %v", id, err)
		}
		name := fmt.Sprintf(p4rtStreamFormat, id)
		if err := p4rtutils.StreamArbitrate(client, &p4rt_client.P4RTStreamParameters{
			Name:        name,
			DeviceId:    id,
			ElectionIdL: electionID.GetLow(),
		}, p4rtTimeout); err != nil {
			t.Fatalf("P4RT client could not become primary of node %d with election ID %d: %v", id, electionID.GetLow(), err)
		}
		client.StreamChannelGet(&name).SetPacketQSize(packetInQueueSize)
		t.Cleanup(func() {
			t.Logf("Cleanup, step 2 - Delete the traceroute trap rules of node %d and close its P4RT stream", id)
			if err := writeTrapRules(client, id, electionID, p4v1pb.Update_DELETE); err != nil {
				t.Errorf("Could not delete the traceroute trap rules of node %d: %v", id, err)
			}
			client.StreamChannelDestroy(&name)
		})

		if err := client.SetForwardingPipelineConfig(p4rtutils.SetForwardingPipelineConfigGet(id, electionID, p4Info, p4rtPipelineCookie)); err != nil {
			t.Fatalf("SetForwardingPipelineConfig (VERIFY_AND_COMMIT) failed on node %d: %v", id, err)
		}
		// Remove trap rules that an aborted earlier run may have left behind, so
		// that the INSERT below does not fail with ALREADY_EXISTS.
		if err := writeTrapRules(client, id, electionID, p4v1pb.Update_DELETE); err != nil {
			t.Logf("No stale traceroute trap rules deleted on node %d: %v", id, err)
		}
		if err := writeTrapRules(client, id, electionID, p4v1pb.Update_INSERT); err != nil {
			t.Fatalf("Could not install the traceroute trap rules on node %d: %v", id, err)
		}
		e.streams[id] = &packetInStream{id: id, client: client, name: name}
	}
}

// writeTrapRules inserts or deletes the traceroute trap rules of
// acl_wbb_ingress_table on device id, both with action acl_wbb_ingress_trap:
//   - IPv4: is_ipv4 = 0x1, ttl = 0x1 (mask 0xFF), priority 1.
//   - IPv6: is_ipv6 = 0x1, ttl = 0x1 (mask 0xFF), priority 1.
func writeTrapRules(client *p4rt_client.P4RTClient, id uint64, electionID *p4v1pb.Uint128, updateType p4v1pb.Update_Type) error {
	return client.Write(&p4v1pb.WriteRequest{
		DeviceId:   id,
		ElectionId: electionID,
		Updates: p4rtutils.ACLWbbIngressTableEntryGet([]*p4rtutils.ACLWbbIngressTableEntryInfo{
			{Type: updateType, IsIpv4: 0x1, TTL: 0x1, TTLMask: 0xFF, Priority: 1},
			{Type: updateType, IsIpv6: 0x1, TTL: 0x1, TTLMask: 0xFF, Priority: 1},
		}),
		Atomicity: p4v1pb.WriteRequest_CONTINUE_ON_ERROR,
	})
}

// packetInStream is the P4RT stream on which node id sends PacketIn messages.
type packetInStream struct {
	id     uint64
	client *p4rt_client.P4RTClient
	name   string
	// received is the number of PacketIn messages that the stream had received
	// at the last read.
	received uint64
}

// read returns the PacketIn messages queued on the stream once the stream has
// received atLeast messages since it was created, or when timeout expires. A
// timeout is not an error.
func (s *packetInStream) read(atLeast uint64, timeout time.Duration) ([]*p4v1pb.PacketIn, error) {
	received, infos, err := s.client.StreamChannelGetPackets(&s.name, atLeast, timeout)
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, fmt.Errorf("P4RT stream of node %d: %v", s.id, err)
	}
	s.received = received
	var pkts []*p4v1pb.PacketIn
	for _, info := range infos {
		if info != nil && info.Pkt != nil {
			pkts = append(pkts, info.Pkt)
		}
	}
	return pkts, nil
}

// collect returns the PacketIn messages received since the last read. It waits
// until match has accepted want of them, or until timeout expires.
func (s *packetInStream) collect(want int, match func(*p4v1pb.PacketIn) bool, timeout time.Duration) ([]*p4v1pb.PacketIn, error) {
	deadline := time.Now().Add(timeout)
	var pkts []*p4v1pb.PacketIn
	for matched := 0; matched < want; {
		// Very short waits are skipped: the go-p4 client can miss the wakeup of
		// a timeout that expires right away and then wait for the next PacketIn.
		remaining := time.Until(deadline)
		if remaining < minPacketInWait {
			break
		}
		// At least want-matched more messages must arrive.
		more, err := s.read(s.received+uint64(want-matched), remaining)
		if err != nil {
			return nil, err
		}
		for _, pkt := range more {
			if match(pkt) {
				matched++
			}
		}
		pkts = append(pkts, more...)
	}
	// Also return the messages queued in the meantime. A minimum of 0 messages is
	// always reached, so read does not wait.
	more, err := s.read(0, time.Second)
	return append(pkts, more...), err
}

// packetInPorts returns the ingress_port and target_egress_port metadata of
// pkt, looked up by metadata ID. Both must be present.
func packetInPorts(pkt *p4v1pb.PacketIn) (ingress, egress string, err error) {
	var haveIngress, haveEgress bool
	for _, md := range pkt.GetMetadata() {
		switch md.GetMetadataId() {
		case metadataIngressPort:
			ingress, haveIngress = string(md.GetValue()), true
		case metadataTargetEgressPort:
			egress, haveEgress = string(md.GetValue()), true
		}
	}
	if !haveIngress || !haveEgress {
		return "", "", fmt.Errorf("PacketIn metadata missing: ingress_port (ID %d) present = %t, target_egress_port (ID %d) present = %t", metadataIngressPort, haveIngress, metadataTargetEgressPort, haveEgress)
	}
	return ingress, egress, nil
}

// drainPacketIns discards the stale PacketIn messages of all P4RT streams.
func (e *testEnv) drainPacketIns(t *testing.T) {
	t.Helper()
	for _, id := range slices.Sorted(maps.Keys(e.streams)) {
		pkts, err := e.streams[id].read(0, time.Second)
		if err != nil {
			t.Fatalf("Could not drain the PacketIn messages of node %d: %v", id, err)
		}
		if len(pkts) > 0 {
			t.Logf("Discarded %d stale PacketIn messages of node %d", len(pkts), id)
		}
	}
}

// collectPacketIns waits until want probe PacketIn messages accepted by match
// have been received from the P4RT node that owns ingressPort, or until
// packetInTimeout expires, and then collects the PacketIn messages received
// from all other nodes. It returns every PacketIn received since the last
// drain.
func (e *testEnv) collectPacketIns(t *testing.T, ingressPort string, want uint64, match func(*p4v1pb.PacketIn) bool) []*p4v1pb.PacketIn {
	t.Helper()
	ingressNode := e.nodeIDByPort[ingressPort]
	pkts, err := e.streams[ingressNode].collect(int(want), match, packetInTimeout)
	if err != nil {
		t.Fatalf("Could not collect the PacketIn messages of node %d: %v", ingressNode, err)
	}
	for _, id := range slices.Sorted(maps.Keys(e.streams)) {
		if id == ingressNode {
			continue
		}
		more, err := e.streams[id].collect(0, match, 0)
		if err != nil {
			t.Fatalf("Could not collect the PacketIn messages of node %d: %v", id, err)
		}
		pkts = append(pkts, more...)
	}
	t.Logf("Collected %d PacketIn messages", len(pkts))
	return pkts
}

// probeMatcher returns a function that accepts the probe PacketIn messages of
// the flows of expected.
func probeMatcher(expected map[flowKey]expectedProbe) func(*p4v1pb.PacketIn) bool {
	return func(pkt *p4v1pb.PacketIn) bool {
		p := decodePacketIn(pkt)
		_, ok := expected[p.key]
		return p.hasKey && ok && probeSrcMACs[p.srcMAC]
	}
}

// validatePacketIns applies the README "PacketIn validation rules" to the
// PacketIn messages pkts of the probes sent, with expected holding the values
// of every flow of the subtest:
//   - Only PacketIn messages that carry a probe source MAC are probe PacketIn
//     messages; the others (IS-IS, BGP, neighbor discovery, ...) are ignored.
//   - Every probe PacketIn must match a flow of the subtest (flow correlation).
//   - Every probe PacketIn must carry TTL/HopLimit 1 (outer TTL for tunneled
//     probes), the source MAC of its flow, and both ingress_port and
//     target_egress_port metadata equal to the values of its flow (strict
//     metadata).
//   - At least 98.75% of the probes, and at least 3 of the 5 probes of every
//     flow, must be received (delivery tolerance).
func validatePacketIns(t *testing.T, pkts []*p4v1pb.PacketIn, expected map[flowKey]expectedProbe, sent uint64) {
	t.Helper()
	var mismatches, unmatched failures
	perFlow := make(map[flowKey]int)
	ignored := 0
	for _, pkt := range pkts {
		p := decodePacketIn(pkt)
		if !probeSrcMACs[p.srcMAC] {
			ignored++
			continue
		}
		exp, ok := expected[p.key]
		if !p.hasKey || !ok {
			unmatched.addf("probe PacketIn with source MAC %s and %s matches no flow of this subtest", p.srcMAC, p.key)
			continue
		}
		perFlow[p.key]++
		if p.srcMAC != exp.srcMAC {
			mismatches.addf("flow %s (%s): PacketIn carries source MAC %s, want %s", exp.name, p.key, p.srcMAC, exp.srcMAC)
		}
		if p.ttl != 1 {
			mismatches.addf("flow %s (%s): PacketIn carries TTL/HopLimit %d, want 1", exp.name, p.key, p.ttl)
		}
		ingress, egress, err := packetInPorts(pkt)
		if err != nil {
			mismatches.addf("flow %s (%s): %v", exp.name, p.key, err)
			continue
		}
		if ingress != exp.ingressPort {
			mismatches.addf("flow %s (%s): ingress_port = %q, want %q", exp.name, p.key, ingress, exp.ingressPort)
		}
		if egress != exp.egressPort {
			mismatches.addf("flow %s (%s): target_egress_port = %q, want %q", exp.name, p.key, egress, exp.egressPort)
		}
	}
	mismatches.report(t, "Strict metadata")
	unmatched.report(t, "Flow correlation")

	received := 0
	var lowFlows failures
	// Duplicate PacketIn messages of one flow must not hide losses of others.
	perFlowSent := int(sent) / len(expected)
	for k, exp := range expected {
		received += min(perFlow[k], perFlowSent)
		if perFlow[k] < minDeliveredPerFlowPkt {
			lowFlows.addf("flow %s (%s): %d probe PacketIn messages received, want at least %d", exp.name, k, perFlow[k], minDeliveredPerFlowPkt)
		}
	}
	lowFlows.report(t, "Delivery tolerance per flow")
	minReceived := int(math.Ceil(float64(sent) * minProbeDeliveryRatio))
	if received < minReceived {
		t.Errorf("Delivery tolerance: %d of %d probes received as probe PacketIn messages, want at least %d", received, sent, minReceived)
	}
	t.Logf("PacketIn validation: %d of %d probes received for %d flows, %d non-probe PacketIn messages ignored", received, sent, len(expected), ignored)
}

// runFlows starts the OTG flows of packets, which maps flow names to their
// fixed packet counts, waits until every flow has transmitted all its packets,
// stops the flows and waits until their OTG transmit state is stopped.
func runFlows(t *testing.T, ate *ondatra.ATEDevice, packets map[string]uint64) {
	t.Helper()
	otg := ate.OTG()
	names := slices.Sorted(maps.Keys(packets))
	setFlowTransmit(t, ate, names, gosnappi.StateTrafficFlowTransmitState.START)
	stopped := false
	defer func() {
		if !stopped {
			setFlowTransmit(t, ate, names, gosnappi.StateTrafficFlowTransmitState.STOP)
		}
	}()
	for _, name := range names {
		want := packets[name]
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(name).Counters().OutPkts().State(), flowTimeout, func(v *ygnmi.Value[uint64]) bool {
			n, present := v.Val()
			return present && n >= want
		}).Await(t); !ok {
			t.Fatalf("OTG flow %s did not transmit %d packets within %v", name, want, flowTimeout)
		}
	}
	setFlowTransmit(t, ate, names, gosnappi.StateTrafficFlowTransmitState.STOP)
	stopped = true
	for _, name := range names {
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(name).Transmit().State(), flowTimeout, func(v *ygnmi.Value[bool]) bool {
			transmitting, present := v.Val()
			return present && !transmitting
		}).Await(t); !ok {
			t.Fatalf("OTG flow %s did not stop transmitting within %v", name, flowTimeout)
		}
	}
}

// setFlowTransmit sets the transmit state of the OTG flows names.
func setFlowTransmit(t *testing.T, ate *ondatra.ATEDevice, names []string, state gosnappi.StateTrafficFlowTransmitStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames(names).SetState(state)
	ate.OTG().SetControlState(t, cs)
}

// verifyFlowNoLoss checks that the OTG flow name transmitted want packets and
// that all of them were received (0% loss).
func verifyFlowNoLoss(t *testing.T, ate *ondatra.ATEDevice, name string, want uint64) {
	t.Helper()
	tx, rx := otgutils.GetFlowStats(t, ate.OTG(), name, flowStatsTimeout)
	if tx != want || rx != tx {
		t.Errorf("OTG flow %s: transmitted %d and received %d packets, want %d and %d (0%% loss)", name, tx, rx, want, want)
	}
}

// flowInPkts returns the OTG receive counters of the flows names. Callers read
// them right after the flows have stopped and before any other flow starts, so
// that an ATE that clears the flow statistics when traffic starts cannot hide
// a leak.
func flowInPkts(t *testing.T, ate *ondatra.ATEDevice, names []string) map[string]uint64 {
	t.Helper()
	rx := make(map[string]uint64)
	for _, name := range names {
		rx[name] = gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(name).Counters().InPkts().State())
	}
	return rx
}

// verifyNoLeakedFlows checks that the OTG probe flows received no packets on
// their receive ports (README leak checks). rx holds the receive counters of
// the flows, as returned by flowInPkts.
func verifyNoLeakedFlows(t *testing.T, rx map[string]uint64) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(rx)) {
		if rx[name] != 0 {
			t.Errorf("OTG flow %s: %d probe packets leaked to its receive ports, want 0", name, rx[name])
		}
	}
}

// verifyNoProbesCaptured checks that the stopped OTG captures of ports contain
// no packet of the flows keys (README leak checks).
func (e *testEnv) verifyNoProbesCaptured(t *testing.T, ports []string, keys map[flowKey]bool) {
	t.Helper()
	counts := flowPortCounts(t, e.ate, ports, func(pkt gopacket.Packet) (string, bool) {
		p := decodeProbe(pkt)
		if !p.hasKey || !keys[p.key] {
			return "", false
		}
		return p.key.String(), true
	})
	var leaks failures
	for k, perPort := range counts {
		leaks.addf("probe flow %s: captured on %v", k, perPort)
	}
	leaks.report(t, fmt.Sprintf("Leak check: probe packets captured on ATE ports %v, want 0", ports))
}

// flowPortCounts reads the stopped OTG captures of the ATE ports and counts,
// for every flow, how many of its packets each port captured. flowKey returns
// the key of the flow of a captured packet, or false for packets of no flow of
// interest (LACP, IS-IS, BGP, neighbor discovery, ...).
func flowPortCounts(t *testing.T, ate *ondatra.ATEDevice, ports []string, flowKey func(gopacket.Packet) (string, bool)) map[string]map[string]int {
	t.Helper()
	counts := make(map[string]map[string]int)
	for _, port := range ports {
		capture := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(port))
		if len(capture) == 0 {
			// Some ATEs return an empty file, without a PCAP header, for a
			// capture that holds no packets.
			t.Logf("The capture of ATE %s holds no packets", port)
			continue
		}
		r, err := pcapgo.NewReader(bytes.NewReader(capture))
		if err != nil {
			t.Fatalf("Could not read the capture of ATE %s: %v", port, err)
		}
		for pkt := range gopacket.NewPacketSource(r, r.LinkType()).Packets() {
			key, ok := flowKey(pkt)
			if !ok {
				continue
			}
			if counts[key] == nil {
				counts[key] = make(map[string]int)
			}
			counts[key][port]++
		}
	}
	return counts
}

// readInPkts returns the in-pkts counter of the DUT port portID, read from a
// SAMPLE streaming subscription (PacketIn validation rules: DUT
// ingress counters).
func (e *testEnv) readInPkts(t *testing.T, portID string) uint64 {
	t.Helper()
	name := e.dutPortNames[portID]
	return readCounter(t, e.counterOpts(), gnmi.OC().Interface(name).Counters().InPkts().State(), fmt.Sprintf("in-pkts of DUT %s (%s)", portID, name))
}

// readCounter returns the first value of the counter query q streamed with the
// subscription options opts. desc describes the counter in errors.
func readCounter[T any](t *testing.T, opts *gnmi.Opts, q ygnmi.SingletonQuery[T], desc string) T {
	t.Helper()
	v, ok := gnmi.Watch(t, opts, q, counterTimeout, func(v *ygnmi.Value[T]) bool {
		return v.IsPresent()
	}).Await(t)
	if !ok {
		t.Fatalf("The %s was not streamed within %v", desc, counterTimeout)
	}
	val, _ := v.Val()
	return val
}

// counterOpts returns the gNMI options used to stream interface counters: a
// SAMPLE subscription every counterSampleInterval, not ON_CHANGE (PacketIn
// validation rules: DUT ingress counters).
func (e *testEnv) counterOpts() *gnmi.Opts {
	return e.dut.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(counterSampleInterval),
	)
}

// onChange returns the gNMI options used to stream DUT state that changes on
// events (oper-status, LACP, IS-IS, BGP, P4RT IDs and AFT entries) with an
// ON_CHANGE subscription (README Test environment setup, steps 4 and 5, and
// Tunneled transit prerequisites, step 3). Counters use counterOpts instead.
func (e *testEnv) onChange() *gnmi.Opts {
	return e.dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
}

// counterDelta returns the increase of a counter from before to after as a
// signed number, so that a counter that was not received (0) or was cleared is
// not reported as a huge increase.
func counterDelta(before, after uint64) int64 {
	return int64(after) - int64(before)
}

// awaitInPkts waits until the in-pkts counter of the DUT port portID reaches
// before+want. Background control traffic keeps the counter incrementing, so
// the test does not wait for it to stop changing; a timeout fails the check.
func (e *testEnv) awaitInPkts(t *testing.T, portID string, before, want uint64) {
	t.Helper()
	name := e.dutPortNames[portID]
	var last uint64
	if _, ok := gnmi.Watch(t, e.counterOpts(), gnmi.OC().Interface(name).Counters().InPkts().State(), counterTimeout, func(v *ygnmi.Value[uint64]) bool {
		n, present := v.Val()
		last = n
		return present && n >= before+want
	}).Await(t); !ok {
		t.Errorf("DUT %s (%s) in-pkts increased by %d within %v, want at least %d", portID, name, counterDelta(before, last), counterTimeout, want)
	}
}

// testEgressPortPerFlow runs Steps 1 to 4 of P4RT-5.4.1 and P4RT-5.4.2, and
// Steps 2 to 4 of P4RT-5.4.3 and P4RT-5.4.4, for the probe flows g.
func (e *testEnv) testEgressPortPerFlow(t *testing.T, g *probeGroup) {
	t.Helper()
	if g.tunneled() {
		// P4RT-5.4.3 / P4RT-5.4.4 Step 2 - Construct the tunneled transit flows
		// and establish the transit data-plane ground truth (outer TTL 64).
		t.Logf("Step 2 - Construct the %s transit flows and establish the %s transit data-plane ground truth (outer TTL = 64)", g.kind, g.kind)
		logProbeFlows(t, g)
	} else {
		// P4RT-5.4.1 / P4RT-5.4.2 Step 1 - Define deterministic probe flows.
		t.Logf("Step 1 - Define deterministic %s probe flows", g.kind)
		logProbeFlows(t, g)
		// Step 2 - Establish the data-plane egress port ground truth (TTL 64 /
		// HopLimit 64).
		t.Logf("Step 2 - Establish the data-plane egress port ground truth (%s = 64)", g.kind.ttlField())
	}
	egress := e.egressGroundTruth(t, g)

	expected := make(map[flowKey]expectedProbe)
	for _, i := range g.indexes() {
		expected[g.key(i)] = expectedProbe{
			name:        g.label(i),
			srcMAC:      g.srcMAC,
			ingressPort: p4rtPortID(g.ingressPort),
			egressPort:  p4rtPortID(egress[g.key(i)]),
		}
	}

	// Step 3 - Transmit identical traceroute probe flows (TTL 1 / HopLimit 1 /
	// outer TTL 1).
	t.Logf("Step 3 - Transmit identical %s traceroute probe flows (%s = 1): drain stale PacketIn messages, record the in-pkts counter of %s and transmit the flows", g.kind, g.kind.ttlField(), g.ingressPort)
	otg := e.ate.OTG()
	e.drainPacketIns(t)
	inBefore := e.readInPkts(t, g.ingressPort)
	var cs gosnappi.ControlState
	if e.captureLAGMembers {
		cs = otgutils.StartCapture(t, otg)
		defer otgutils.StopCapture(t, otg, cs)
	}
	sent := g.probes(probePacketsPerFlow)
	runFlows(t, e.ate, map[string]uint64{g.flowName(1): sent})
	if cs != nil {
		otgutils.StopCapture(t, otg, cs)
	}
	pkts := e.collectPacketIns(t, g.ingressPort, sent, probeMatcher(expected))

	// Step 4 - Validation with pass/fail criteria. No other flow runs before
	// the leak counters are read, after the in-pkts wait.
	t.Log("Step 4 - Validate the ingress counter, the delivery, the PacketIn payload and metadata of every flow, and the absence of leaks")
	e.awaitInPkts(t, g.ingressPort, inBefore, sent)
	validatePacketIns(t, pkts, expected, sent)
	verifyNoLeakedFlows(t, flowInPkts(t, e.ate, []string{g.flowName(1)}))
	if e.captureLAGMembers {
		e.verifyNoProbesCaptured(t, g.rxPorts, g.keys())
	}
}

// logProbeFlows logs the probe flows of g (Step 1 of P4RT-5.4.1 and
// P4RT-5.4.2, part of Step 2 of P4RT-5.4.3 and P4RT-5.4.4 and of P4RT-5.4.5).
func logProbeFlows(t *testing.T, g *probeGroup) {
	t.Helper()
	t.Logf("Probe flows %s_%d .. %s_%d from ATE %s with source MAC %s, sent by OTG flows %s and %s:", g.readmeName, g.firstIndex, g.readmeName, g.firstIndex+g.count-1, g.txPort, g.srcMAC, g.flowName(64), g.flowName(1))
	for _, i := range g.indexes() {
		t.Logf("  %s: %s", g.label(i), g.key(i))
	}
}

// egressGroundTruth returns the ATE port that receives every flow of g with
// TTL/HopLimit 64, P_actual (Step 2). It verifies 0% loss, that every packet
// of a flow egresses the same single port, and that the flows exercise all
// three egress ports.
func (e *testEnv) egressGroundTruth(t *testing.T, g *probeGroup) map[flowKey]string {
	t.Helper()
	if !e.captureLAGMembers {
		return e.egressGroundTruthFromCounters(t, g)
	}
	otg := e.ate.OTG()
	t.Logf("Enabling OTG packet capture on ATE ports %v", g.rxPorts)
	cs := otgutils.StartCapture(t, otg)
	defer otgutils.StopCapture(t, otg, cs)
	name := g.flowName(64)
	sent := g.probes(groundTruthPacketsPerFlow)
	runFlows(t, e.ate, map[string]uint64{name: sent})
	otgutils.StopCapture(t, otg, cs)
	verifyFlowNoLoss(t, e.ate, name, sent)

	keys := g.keys()
	var violations failures
	counts := flowPortCounts(t, e.ate, g.rxPorts, func(pkt gopacket.Packet) (string, bool) {
		p := decodeProbe(pkt)
		if !p.hasKey {
			// Control-plane or unrelated packet.
			return "", false
		}
		if !keys[p.key] {
			// Only the flows of g run during the capture.
			violations.addf("captured a probe packet of an undefined flow (%s)", p.key)
			return "", false
		}
		// Tunneled transit packets must keep their outer IPv4 header (no
		// decapsulation) with the outer TTL decremented to 63.
		if g.tunneled() && (!p.tunneled || p.ttl != forwardedTTL) {
			violations.addf("flow %s: captured packet with tunneled = %t and outer TTL %d, want tunneled = true and outer TTL %d", p.key, p.tunneled, p.ttl, forwardedTTL)
		}
		return p.key.String(), true
	})
	violations.report(t, "Captured TTL/HopLimit 64 packets")

	egress := make(map[flowKey]string)
	var flowFailures failures
	for _, i := range g.indexes() {
		k := g.key(i)
		perPort := counts[k.String()]
		switch len(perPort) {
		case 0:
			flowFailures.addf("flow %s (%s): no packet captured on ATE ports %v", g.label(i), k, g.rxPorts)
		case 1:
			for port, n := range perPort {
				if n != groundTruthPacketsPerFlow {
					flowFailures.addf("flow %s (%s): %d of %d packets captured on ATE %s, want 0%% loss", g.label(i), k, n, groundTruthPacketsPerFlow, port)
				}
				egress[k] = port
			}
		default:
			flowFailures.addf("flow %s (%s): packets captured on several ATE ports %v, want every packet of the flow on the same single port", g.label(i), k, perPort)
		}
	}
	flowFailures.report(t, "Egress ground truth")
	return checkEgressGroundTruth(t, g, egress)
}

// egressGroundTruthFromCounters determines P_actual from DUT counters on ATEs
// that cannot capture on LAG member ports: the flows are transmitted one at a
// time with counterGroundTruthPackets packets each, and P_actual is the DUT
// port whose out-pkts increased by at least that count while each of the
// other two increased by less than 10% of it.
func (e *testEnv) egressGroundTruthFromCounters(t *testing.T, g *probeGroup) map[flowKey]string {
	t.Helper()
	t.Logf("The ATE cannot capture on LAG member ports: transmitting the flows one at a time with %d packets each and deriving P_actual from the out-pkts counters of the DUT egress ports", counterGroundTruthPackets)
	if g.tunneled() {
		// The outer IPv4 header of a forwarded packet can only be inspected in a
		// capture on the LAG member ports.
		t.Logf("The %s outer IPv4 header preservation check (no decapsulation, outer TTL %d) of Step 2 needs a capture on the LAG member ports and is not performed (ate_lag_member_capture_unsupported); 0%% loss and P_actual are still checked", g.kind, forwardedTTL)
	}
	egress := make(map[flowKey]string)
	var flowFailures failures
	// Tunneled transit traffic that is not forwarded is diagnosed with the VRF
	// selection policy counters.
	var diag func(*testing.T)
	if g.tunneled() {
		diag = e.logTransitDiagnostics
	}
	for _, i := range g.indexes() {
		name := g.singleFlowName(i)
		before := e.outPkts(t, g.rxPorts)
		runFlows(t, e.ate, map[string]uint64{name: counterGroundTruthPackets})
		verifyFlowNoLoss(t, e.ate, name, counterGroundTruthPackets)
		after := e.awaitOutPktsIncrease(t, g.rxPorts, before, counterGroundTruthPackets, diag)
		var hit []string
		var others []string
		for _, p := range g.rxPorts {
			switch d := counterDelta(before[p], after[p]); {
			case d >= counterGroundTruthPackets:
				hit = append(hit, p)
			case float64(d) >= otherPortsMaxRatio*counterGroundTruthPackets:
				others = append(others, fmt.Sprintf("%s (+%d)", p, d))
			}
		}
		if len(hit) != 1 || len(others) != 0 {
			flowFailures.addf("flow %s (%s): out-pkts increased by %d on %v and by at least %d%% of it on %v, want a single port", g.label(i), g.key(i), counterGroundTruthPackets, hit, int(otherPortsMaxRatio*100), others)
			continue
		}
		egress[g.key(i)] = hit[0]
	}
	flowFailures.report(t, "Egress ground truth from DUT counters")
	return checkEgressGroundTruth(t, g, egress)
}

// checkEgressGroundTruth fails the subtest if P_actual is unknown for a flow
// of g, and checks that the flows exercise all three egress ports: both LAGs
// (inter-LAG ECMP) and both members of LAG-1 (intra-LAG hashing).
func checkEgressGroundTruth(t *testing.T, g *probeGroup, egress map[flowKey]string) map[flowKey]string {
	t.Helper()
	if len(egress) != g.count {
		t.Fatalf("Egress port ground truth is known for %d of %d flows; the PacketIn metadata cannot be validated", len(egress), g.count)
	}
	used := make(map[string]int)
	for _, i := range g.indexes() {
		used[egress[g.key(i)]]++
		t.Logf("P_actual(%s) = ATE %s (P4RT port ID %s)", g.label(i), egress[g.key(i)], p4rtPortID(egress[g.key(i)]))
	}
	for _, p := range g.rxPorts {
		if used[p] == 0 {
			t.Errorf("No flow egressed ATE %s (flows per port: %v); the flows must exercise all three egress ports, covering both inter-LAG ECMP and intra-LAG member hashing", p, used)
		}
	}
	return egress
}

// outPktsQuery returns a query of the out-pkts counters of the DUT ports
// portIDs.
func (e *testEnv) outPktsQuery(portIDs []string) ygnmi.SingletonQuery[*oc.Root] {
	batch := gnmi.OCBatch()
	for _, id := range portIDs {
		batch.AddPaths(gnmi.OC().Interface(e.dutPortNames[id]).Counters().OutPkts())
	}
	return batch.State()
}

// outPkts returns the out-pkts counters of the DUT ports portIDs, read from a
// SAMPLE streaming subscription.
func (e *testEnv) outPkts(t *testing.T, portIDs []string) map[string]uint64 {
	t.Helper()
	root := readCounter(t, e.counterOpts(), e.outPktsQuery(portIDs), fmt.Sprintf("out-pkts of DUT ports %v", portIDs))
	counters := make(map[string]uint64)
	for _, id := range portIDs {
		counters[id] = root.GetInterface(e.dutPortNames[id]).GetCounters().GetOutPkts()
	}
	return counters
}

// awaitOutPktsIncrease waits until the out-pkts counter of one of the DUT
// ports portIDs has increased by at least want, and returns the counters.
func (e *testEnv) awaitOutPktsIncrease(t *testing.T, portIDs []string, before map[string]uint64, want uint64, diag func(*testing.T)) map[string]uint64 {
	t.Helper()
	after := make(map[string]uint64)
	_, ok := gnmi.Watch(t, e.counterOpts(), e.outPktsQuery(portIDs), counterTimeout, func(v *ygnmi.Value[*oc.Root]) bool {
		root, present := v.Val()
		if !present {
			return false
		}
		done := false
		for _, id := range portIDs {
			after[id] = root.GetInterface(e.dutPortNames[id]).GetCounters().GetOutPkts()
			if after[id] >= before[id]+want {
				done = true
			}
		}
		return done
	}).Await(t)
	if !ok {
		t.Errorf("No DUT egress port among %v forwarded %d packets within %v (before: %v, after: %v)", portIDs, want, counterTimeout, before, after)
		if diag != nil {
			diag(t)
		}
		t.FailNow()
	}
	return after
}

// logTransitDiagnostics logs the in-pkts counter of DUT port1 and the
// matched-pkts counters of the rules of the VRF selection policy, to show
// whether tunneled transit traffic that was not forwarded reached the DUT and
// was classified into TE_VRF_111.
func (e *testEnv) logTransitDiagnostics(t *testing.T) {
	t.Helper()
	dut := e.dut
	port1 := e.dutPortNames["port1"]
	in, _ := gnmi.Lookup(t, dut, gnmi.OC().Interface(port1).Counters().InPkts().State()).Val()
	t.Logf("DUT port1 (%s) in-pkts: %d", port1, in)
	dni := deviations.DefaultNetworkInstance(dut)
	rules := gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstance(dni).PolicyForwarding().Policy(vrfSelectionPolicy).RuleAny().MatchedPkts().State())
	if len(rules) == 0 {
		t.Logf("%s: no rule matched-pkts counters reported", vrfSelectionPolicy)
	}
	for _, v := range rules {
		n, _ := v.Val()
		seq := "?"
		for _, elem := range v.Path.GetElem() {
			if elem.GetName() == "rule" {
				seq = elem.GetKey()["sequence-id"]
			}
		}
		t.Logf("%s rule %s: matched-pkts %d", vrfSelectionPolicy, seq, n)
	}
}

// testTunneledTransit runs P4RT-5.4.3 and P4RT-5.4.4 for the tunneled probe
// flows g.
func (e *testEnv) testTunneledTransit(t *testing.T, g *probeGroup) {
	t.Helper()
	// Step 1 - Apply the tunneled transit prerequisites and confirm that they
	// are installed. Every subtest installs them itself, so that either subtest
	// can run on its own.
	t.Log("Step 1 - Apply the tunneled transit prerequisites")
	e.applyTunneledTransitPrerequisites(t)
	// Steps 2 to 4. Step 5 (Tunneled transit teardown) is registered with
	// t.Cleanup by applyTunneledTransitPrerequisites, so that it runs whether
	// the subtest passes or fails.
	e.testEgressPortPerFlow(t, g)
}

// policyForwardingInterfaceID returns the interface-id of the policy-forwarding
// binding of port1.0: "<port1>.0" on platforms that need the
// <interface>.<subinterface> format, and "<port1>" otherwise.
func (e *testEnv) policyForwardingInterfaceID() string {
	if deviations.InterfaceRefInterfaceIDFormat(e.dut) || deviations.InterfaceIDFormatRequiredForPolicyForwarding(e.dut) {
		return e.dutPortNames["port1"] + ".0"
	}
	return e.dutPortNames["port1"]
}

// configureVRFSelectionPolicy configures vrf_selection_policy_transit in the
// DEFAULT network instance and applies it to port1.0 with an explicit
// interface-ref, both with gNMI.Set REPLACE:
//   - sequence-id 1: IPv4 protocol 4 and source 198.51.100.111/32 -> TE_VRF_111.
//   - sequence-id 2: IPv4 protocol 41 and source 198.51.100.111/32 -> TE_VRF_111.
//   - sequence-id 3: catch-all rule -> DEFAULT. Platforms with
//     pf_require_match_default_rule use IPv4 and IPv6 ethertype rules 3 and 4.
func (e *testEnv) configureVRFSelectionPolicy(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	pf := (&oc.Root{}).GetOrCreateNetworkInstance(dni).GetOrCreatePolicyForwarding()
	policy := pf.GetOrCreatePolicy(vrfSelectionPolicy)
	policy.SetType(oc.Policy_Type_VRF_SELECTION_POLICY)
	for seq, protocol := range map[uint32]uint8{1: ipProtocolIPv4inIP, 2: ipProtocolIPv6inIP} {
		rule := policy.GetOrCreateRule(seq)
		rule.GetOrCreateIpv4().Protocol = oc.UnionUint8(protocol)
		rule.GetOrCreateIpv4().SourceAddress = ygot.String(tunnelSrcIP + "/32")
		rule.GetOrCreateAction().SetNetworkInstance(teVRF111)
	}
	if deviations.PfRequireMatchDefaultRule(dut) {
		policy.GetOrCreateRule(3).GetOrCreateL2().SetEthertype(oc.PacketMatchTypes_ETHERTYPE_ETHERTYPE_IPV4)
		policy.GetOrCreateRule(3).GetOrCreateAction().SetNetworkInstance(dni)
		policy.GetOrCreateRule(4).GetOrCreateL2().SetEthertype(oc.PacketMatchTypes_ETHERTYPE_ETHERTYPE_IPV6)
		policy.GetOrCreateRule(4).GetOrCreateAction().SetNetworkInstance(dni)
	} else {
		policy.GetOrCreateRule(3).GetOrCreateAction().SetNetworkInstance(dni)
	}
	intfID := e.policyForwardingInterfaceID()
	intf := pf.GetOrCreateInterface(intfID)
	intf.SetApplyVrfSelectionPolicy(vrfSelectionPolicy)
	if !deviations.InterfaceRefConfigUnsupported(dut) {
		intf.GetOrCreateInterfaceRef().SetInterface(e.dutPortNames["port1"])
		intf.GetOrCreateInterfaceRef().SetSubinterface(0)
	}
	pfPath := gnmi.OC().NetworkInstance(dni).PolicyForwarding()
	sb := &gnmi.SetBatch{}
	gnmi.BatchReplace(sb, pfPath.Policy(vrfSelectionPolicy).Config(), policy)
	gnmi.BatchReplace(sb, pfPath.Interface(intfID).Config(), intf)
	sb.Set(t, dut)
}

// deleteVRFSelectionPolicy removes the binding of vrf_selection_policy_transit
// from port1.0 and then the policy.
func (e *testEnv) deleteVRFSelectionPolicy(t *testing.T) {
	t.Helper()
	pfPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(e.dut)).PolicyForwarding()
	sb := &gnmi.SetBatch{}
	gnmi.BatchDelete(sb, pfPath.Interface(e.policyForwardingInterfaceID()).Config())
	gnmi.BatchDelete(sb, pfPath.Policy(vrfSelectionPolicy).Config())
	sb.Set(t, e.dut)
}

// applyTunneledTransitPrerequisites implements README "Tunneled transit
// prerequisites" and registers README "Tunneled transit teardown".
func (e *testEnv) applyTunneledTransitPrerequisites(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	t.Cleanup(func() { e.tunneledTransitTeardown(t) })

	// 1. Configure vrf_selection_policy_transit and apply it to port1.0, then
	// verify the applied policy with a gNMI Get RPC.
	t.Logf("Prerequisite 1 - Configure %s and apply it to %s.0", vrfSelectionPolicy, e.dutPortNames["port1"])
	e.configureVRFSelectionPolicy(t)
	applied := gnmi.OC().NetworkInstance(dni).PolicyForwarding().Interface(e.policyForwardingInterfaceID()).ApplyVrfSelectionPolicy().State()
	getOpts := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithUseGet())
	if deviations.StatePathsUnsupported(dut) {
		// The device answers gNMI Get only for configuration data, so the
		// binding is verified with a gNMI Get of the config leaf.
		configured := gnmi.OC().NetworkInstance(dni).PolicyForwarding().Interface(e.policyForwardingInterfaceID()).ApplyVrfSelectionPolicy().Config()
		if got := gnmi.Get(t, getOpts, configured); got != vrfSelectionPolicy {
			t.Fatalf("Configured VRF selection policy: got %q, want %q", got, vrfSelectionPolicy)
		}
	} else {
		// The state is read with a gNMI Get first. Only if it has not
		// converged yet is it awaited with a target-defined subscription and
		// read again: some devices cannot stream this leaf with ON_CHANGE.
		got, _ := gnmi.Lookup(t, getOpts, applied).Val()
		if got != vrfSelectionPolicy {
			gnmi.Await(t, dut, applied, stateTimeout, vrfSelectionPolicy)
			got = gnmi.Get(t, getOpts, applied)
		}
		if got != vrfSelectionPolicy {
			t.Fatalf("Applied VRF selection policy: got %q, want %q", got, vrfSelectionPolicy)
		}
	}

	// 2. Program the hierarchical gRIBI chain bottom-up.
	t.Log("Prerequisite 2 - Program the hierarchical gRIBI chain")
	e.programTransitGRIBIChain(t)

	// 3. Validate the installation through gRIBI Get and AFT telemetry.
	t.Log("Prerequisite 3 - Validate the installation through gRIBI Get and gNMI AFT telemetry")
	e.verifyTransitGRIBIGet(t)
	e.verifyTransitAFT(t)
}

// tunneledTransitTeardown implements README "Tunneled transit teardown".
func (e *testEnv) tunneledTransitTeardown(t *testing.T) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(e.dut)
	t.Log("Step 5 - Tear down the tunneled transit prerequisites")
	t.Logf("Teardown 1 - Remove the %s binding from port1 and delete the policy", vrfSelectionPolicy)
	e.deleteVRFSelectionPolicy(t)
	t.Logf("Teardown 2 - Flush %s and then DEFAULT", teVRF111)
	e.flushGRIBI(t)
	t.Log("Teardown 3 - Confirm that the gRIBI AFT entries are removed")
	awaitIPv4EntryAbsent(t, e.onChange(), teVRF111, tunnelDstPrefix)
	awaitIPv4EntryAbsent(t, e.onChange(), dni, gribiResolvedPrefix)
}

// gribiIPv4Entry returns a gRIBI IPv4 entry of network instance ni and the
// expected FIB_PROGRAMMED result of its ADD operation.
func gribiIPv4Entry(ni, prefix string, nhg uint64, nhgNI string) (fluent.GRIBIEntry, *client.OpResult) {
	entry := fluent.IPv4Entry().WithNetworkInstance(ni).WithPrefix(prefix).WithNextHopGroup(nhg)
	if nhgNI != "" && nhgNI != ni {
		entry = entry.WithNextHopGroupNetworkInstance(nhgNI)
	}
	return entry, fluent.OperationResult().
		WithIPv4Operation(prefix).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.InstalledInFIB).
		AsResult()
}

// programTransitGRIBIChain programs the hierarchical gRIBI chain of
// Tunneled transit prerequisites step 2 with gRIBI.Modify ADD, bottom-up,
// expecting FIB_PROGRAMMED for every operation. All next hops are IP-only, so
// the DUT resolves the egress interface.
//
// P4RT-5.4.3 and P4RT-5.4.4 program the same chain on the same gRIBI session,
// so addGRIBIEntries checks only the results of its own Modify: a
// FIB_PROGRAMMED result left over from P4RT-5.4.3 cannot satisfy the check of
// P4RT-5.4.4.
func (e *testEnv) programTransitGRIBIChain(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	fib := fluent.InstalledInFIB

	// DEFAULT VRF, resolved level (ECMP across both LAGs): NH 11 -> 192.0.2.6
	// (ATE LAG-1), NH 12 -> 192.0.2.10 (ATE LAG-2), NHG 11 -> {NH 11, NH 12}
	// with weight 1 each, and 192.0.2.101/32 -> NHG 11.
	nh11, nh11Res := gribi.NHEntry(nhResolvedLAG1, ateLAG1.IPv4, dni, fib)
	nh12, nh12Res := gribi.NHEntry(nhResolvedLAG2, ateLAG2.IPv4, dni, fib)
	nhg11, nhg11Res := gribi.NHGEntry(nhgResolved, map[uint64]uint64{nhResolvedLAG1: 1, nhResolvedLAG2: 1}, dni, fib)
	resolved, resolvedRes := gribiIPv4Entry(dni, gribiResolvedPrefix, nhgResolved, "")

	// DEFAULT VRF, backup: NH 1000 looks the packet up in DEFAULT (and also
	// decapsulates on devices with backup_nhg_requires_vrf_with_decap), and
	// NHG 1000 -> {NH 1000}.
	backupNHType := "VRFOnly"
	if deviations.BackupNHGRequiresVrfWithDecap(dut) {
		backupNHType = "Decap"
	}
	nh1000, nh1000Res := gribi.NHEntry(nhBackup, backupNHType, dni, fib, &gribi.NHOptions{VrfName: dni})
	nhg1000, nhg1000Res := gribi.NHGEntry(nhgBackup, map[uint64]uint64{nhBackup: 1}, dni, fib)

	// DEFAULT VRF, top level: NH 1 -> 192.0.2.101 (recursive lookup in DEFAULT)
	// and NHG 1 -> {NH 1} with backup NHG 1000.
	nh1, nh1Res := gribi.NHEntry(nhTop, gribiResolvedIP, dni, fib)
	nhg1, nhg1Res := gribi.NHGEntry(nhgTop, map[uint64]uint64{nhTop: 1}, dni, fib, &gribi.NHGOptions{BackupNHG: nhgBackup})

	// TE_VRF_111: 203.0.113.0/24 -> NHG 1 in DEFAULT.
	tunnel, tunnelRes := gribiIPv4Entry(teVRF111, tunnelDstPrefix, nhgTop, dni)

	levels := []struct {
		desc    string
		entries []fluent.GRIBIEntry
		results []*client.OpResult
	}{
		{"DEFAULT VRF, resolved level", []fluent.GRIBIEntry{nh11, nh12, nhg11, resolved}, []*client.OpResult{nh11Res, nh12Res, nhg11Res, resolvedRes}},
		{"DEFAULT VRF, backup", []fluent.GRIBIEntry{nh1000, nhg1000}, []*client.OpResult{nh1000Res, nhg1000Res}},
		{"DEFAULT VRF, top level", []fluent.GRIBIEntry{nh1, nhg1}, []*client.OpResult{nh1Res, nhg1Res}},
		{teVRF111, []fluent.GRIBIEntry{tunnel}, []*client.OpResult{tunnelRes}},
	}
	if deviations.UnreferencedAftFibAckUnsupported(dut) {
		// The device does not acknowledge next hops and next-hop-groups until an
		// IPv4 entry references them: send the whole chain in one batched Modify
		// and check FIB_PROGRAMMED on the IPv4 entries only.
		var all []fluent.GRIBIEntry
		for _, l := range levels {
			all = append(all, l.entries...)
		}
		t.Log("Programming the whole gRIBI chain in one Modify (unreferenced_aft_fib_ack_unsupported)")
		e.addGRIBIEntries(t, all, []*client.OpResult{resolvedRes, tunnelRes})
		return
	}
	for _, l := range levels {
		t.Logf("Programming gRIBI entries: %s", l.desc)
		e.addGRIBIEntries(t, l.entries, l.results)
	}
}

// addGRIBIEntries adds entries with gRIBI.Modify and checks wantResults
// against the results of this Modify only. The gribigo client keeps all the
// results of a session, so earlier results for the same entries must not
// satisfy the check.
func (e *testEnv) addGRIBIEntries(t *testing.T, entries []fluent.GRIBIEntry, wantResults []*client.OpResult) {
	t.Helper()
	c := e.gribi.Fluent(t)
	before := len(c.Results(t))
	c.Modify().AddEntry(t, entries...)
	if err := e.gribi.AwaitTimeout(t.Context(), t, gribiTimeout); err != nil {
		t.Fatalf("gRIBI Modify did not complete within %v: %v", gribiTimeout, err)
	}
	results := c.Results(t)
	results = results[min(before, len(results)):]
	for _, want := range wantResults {
		chk.HasResult(t, results, want, chk.IgnoreOperationID())
	}
}

// verifyTransitGRIBIGet validates the gRIBI chain through gRIBI Get.
func (e *testEnv) verifyTransitGRIBIGet(t *testing.T) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(e.dut)
	teRes, err := e.gribi.Fluent(t).Get().WithNetworkInstance(teVRF111).WithAFT(fluent.IPv4).Send()
	if err != nil {
		t.Fatalf("gRIBI Get of %s failed: %v", teVRF111, err)
	}
	chk.GetResponseHasEntries(t, teRes,
		fluent.IPv4Entry().WithNetworkInstance(teVRF111).WithNextHopGroup(nhgTop).WithPrefix(tunnelDstPrefix),
	)
	defRes, err := e.gribi.Fluent(t).Get().WithNetworkInstance(dni).WithAFT(fluent.AllAFTs).Send()
	if err != nil {
		t.Fatalf("gRIBI Get of %s failed: %v", dni, err)
	}
	chk.GetResponseHasEntries(t, defRes,
		fluent.IPv4Entry().WithNetworkInstance(dni).WithNextHopGroup(nhgResolved).WithPrefix(gribiResolvedPrefix),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(nhgResolved),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(nhgBackup),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(nhgTop),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(nhResolvedLAG1),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(nhResolvedLAG2),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(nhBackup),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(nhTop),
	)
}

// verifyTransitAFT validates the gRIBI chain through gNMI AFT telemetry
// (gNMI.Subscribe ON_CHANGE). AFT next-hop-group IDs are assigned by the device
// and may differ from the gRIBI IDs, so the AFT is traversed dynamically and
// the gRIBI IDs are compared with programmed-id.
func (e *testEnv) verifyTransitAFT(t *testing.T) {
	t.Helper()
	dut := e.dut
	dni := deviations.DefaultNetworkInstance(dut)
	onChange := e.onChange()
	// Platforms that do not report the backup group in AFT telemetry skip the
	// backup-next-hop-group check (aft_next_hop_group_backup_nhg_unsupported).
	checkBackup := !deviations.AFTNextHopGroupBackupNHGUnsupported(dut)
	// Platforms that do not report the next-hop interface name in AFT skip the
	// interface check (skip_interface_name_check); the IP checks still apply.
	checkIntf := !deviations.SkipInterfaceNameCheck(dut)

	// Every wait below includes all the leaves that are read afterwards, so
	// that no leaf is read before the device has streamed it.

	// TE_VRF_111 203.0.113.0/24 -> X, with next-hop-group-network-instance
	// DEFAULT, and programmed-id(X) = 1.
	tunnel := awaitIPv4Entry(t, onChange, teVRF111, tunnelDstPrefix, dni)
	xDesc := fmt.Sprintf("programmed-id %d", nhgTop)
	if checkBackup {
		xDesc += " and a backup-next-hop-group"
	}
	x := awaitNHG(t, onChange, dni, tunnel.GetNextHopGroup(), xDesc, func(nhg *oc.NetworkInstance_Afts_NextHopGroup) bool {
		return nhg.GetProgrammedId() == nhgTop && (!checkBackup || nhg.GetBackupNextHopGroup() != 0)
	})

	// backup-next-hop-group(X) = Y and programmed-id(Y) = 1000.
	if checkBackup {
		awaitNHG(t, onChange, dni, x.GetBackupNextHopGroup(), fmt.Sprintf("programmed-id %d", nhgBackup), func(nhg *oc.NetworkInstance_Afts_NextHopGroup) bool {
			return nhg.GetProgrammedId() == nhgBackup
		})
	} else {
		t.Log("Skipping the AFT backup-next-hop-group check (aft_next_hop_group_backup_nhg_unsupported)")
	}

	// DEFAULT 192.0.2.101/32 -> Z, with programmed-id(Z) = 11 and exactly two
	// next hops: 192.0.2.6 over LAG-1 and 192.0.2.10 over LAG-2.
	resolved := awaitIPv4Entry(t, onChange, dni, gribiResolvedPrefix, "")
	z := awaitNHG(t, onChange, dni, resolved.GetNextHopGroup(), fmt.Sprintf("programmed-id %d with 2 next hops", nhgResolved), func(nhg *oc.NetworkInstance_Afts_NextHopGroup) bool {
		return nhg.GetProgrammedId() == nhgResolved && len(nhg.NextHop) == 2
	})
	gotIPs, gotIntfs := make(map[string]bool), make(map[string]bool)
	for idx := range z.NextHop {
		nh := awaitNH(t, onChange, dni, idx, checkIntf)
		gotIPs[nh.GetIpAddress()] = true
		gotIntfs[nh.GetInterfaceRef().GetInterface()] = true
	}
	if want := map[string]bool{ateLAG1.IPv4: true, ateLAG2.IPv4: true}; !maps.Equal(gotIPs, want) {
		t.Errorf("AFT next hops of %s: got IP addresses %v, want %v", gribiResolvedPrefix, slices.Sorted(maps.Keys(gotIPs)), slices.Sorted(maps.Keys(want)))
	}
	if want := map[string]bool{e.lag1: true, e.lag2: true}; checkIntf && !maps.Equal(gotIntfs, want) {
		t.Errorf("AFT next hops of %s: got interfaces %v, want %v", gribiResolvedPrefix, slices.Sorted(maps.Keys(gotIntfs)), slices.Sorted(maps.Keys(want)))
	}
}

// awaitIPv4Entry waits until the AFT IPv4 entry prefix of network instance ni
// points to a next-hop-group and, if wantNHGNI is not empty, reports
// next-hop-group-network-instance wantNHGNI. It returns the entry.
func awaitIPv4Entry(t *testing.T, dev gnmi.DeviceOrOpts, ni, prefix, wantNHGNI string) *oc.NetworkInstance_Afts_Ipv4Entry {
	t.Helper()
	var last *oc.NetworkInstance_Afts_Ipv4Entry
	v, ok := gnmi.Watch(t, dev, gnmi.OC().NetworkInstance(ni).Afts().Ipv4Entry(prefix).State(), aftTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		entry, present := v.Val()
		if !present {
			return false
		}
		last = entry
		return entry.GetNextHopGroup() != 0 && (wantNHGNI == "" || entry.GetNextHopGroupNetworkInstance() == wantNHGNI)
	}).Await(t)
	if !ok {
		want := "a next-hop-group"
		if wantNHGNI != "" {
			want = fmt.Sprintf("a next-hop-group with next-hop-group-network-instance %s", wantNHGNI)
		}
		got := "absent"
		if last != nil {
			got = fmt.Sprintf("next-hop-group %d, next-hop-group-network-instance %q", last.GetNextHopGroup(), last.GetNextHopGroupNetworkInstance())
		}
		t.Fatalf("AFT IPv4 entry %s of network instance %s does not point to %s within %v (got %s)", prefix, ni, want, aftTimeout, got)
	}
	entry, _ := v.Val()
	return entry
}

// awaitIPv4EntryAbsent waits until the AFT IPv4 entry prefix of network
// instance ni is removed.
func awaitIPv4EntryAbsent(t *testing.T, dev gnmi.DeviceOrOpts, ni, prefix string) {
	t.Helper()
	if _, ok := gnmi.Watch(t, dev, gnmi.OC().NetworkInstance(ni).Afts().Ipv4Entry(prefix).State(), aftTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		return !v.IsPresent()
	}).Await(t); !ok {
		t.Errorf("AFT IPv4 entry %s of network instance %s is still present after %v", prefix, ni, aftTimeout)
	}
}

// awaitNHG waits until the AFT next-hop-group id of network instance ni
// satisfies pred, described by desc, and returns it.
func awaitNHG(t *testing.T, dev gnmi.DeviceOrOpts, ni string, id uint64, desc string, pred func(*oc.NetworkInstance_Afts_NextHopGroup) bool) *oc.NetworkInstance_Afts_NextHopGroup {
	t.Helper()
	var last *oc.NetworkInstance_Afts_NextHopGroup
	v, ok := gnmi.Watch(t, dev, gnmi.OC().NetworkInstance(ni).Afts().NextHopGroup(id).State(), aftTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHopGroup]) bool {
		nhg, present := v.Val()
		if !present {
			return false
		}
		last = nhg
		return pred(nhg)
	}).Await(t)
	if !ok {
		got := "absent"
		if last != nil {
			got = fmt.Sprintf("programmed-id %d, backup-next-hop-group %d, next hops %v", last.GetProgrammedId(), last.GetBackupNextHopGroup(), slices.Sorted(maps.Keys(last.NextHop)))
		}
		t.Fatalf("AFT next-hop-group %d of network instance %s does not have %s within %v (got %s)", id, ni, desc, aftTimeout, got)
	}
	nhg, _ := v.Val()
	return nhg
}

// awaitNH waits until the AFT next-hop index of network instance ni reports
// an IP address and, if wantIntf is set, an interface-ref interface. It
// returns the next hop.
func awaitNH(t *testing.T, dev gnmi.DeviceOrOpts, ni string, index uint64, wantIntf bool) *oc.NetworkInstance_Afts_NextHop {
	t.Helper()
	var last *oc.NetworkInstance_Afts_NextHop
	v, ok := gnmi.Watch(t, dev, gnmi.OC().NetworkInstance(ni).Afts().NextHop(index).State(), aftTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHop]) bool {
		nh, present := v.Val()
		if !present {
			return false
		}
		last = nh
		return nh.GetIpAddress() != "" && (!wantIntf || nh.GetInterfaceRef().GetInterface() != "")
	}).Await(t)
	if !ok {
		want := "an IP address"
		if wantIntf {
			want = "an IP address and an interface"
		}
		got := "absent"
		if last != nil {
			got = fmt.Sprintf("ip-address %q, interface %q", last.GetIpAddress(), last.GetInterfaceRef().GetInterface())
		}
		t.Fatalf("AFT next-hop %d of network instance %s does not report %s within %v (got %s)", index, ni, want, aftTimeout, got)
	}
	nh, _ := v.Val()
	return nh
}

// lagMemberPhase is a phase of P4RT-5.4.5, in which the probes arrive on a
// single member of LAG-1.
type lagMemberPhase struct {
	name string
	// member is the ondatra ID of the LAG-1 member the probes are sent on, and
	// otherMember the ID of the other member.
	member      string
	otherMember string
	groups      []*probeGroup
}

// flows returns the OTG flows of the phase with TTL/HopLimit ttl and their
// packet counts.
func (ph lagMemberPhase) flows(ttl uint8, packetsPerFlow int) map[string]uint64 {
	flows := make(map[string]uint64)
	for _, g := range ph.groups {
		flows[g.flowName(ttl)] = g.probes(packetsPerFlow)
	}
	return flows
}

// expected returns the expected probe PacketIn values of the flows of the
// phase: the phase source MAC, ingress_port equal to the P4RT port ID of the
// member, and target_egress_port 10 (port1).
func (ph lagMemberPhase) expected() map[flowKey]expectedProbe {
	expected := make(map[flowKey]expectedProbe)
	for _, g := range ph.groups {
		for _, i := range g.indexes() {
			expected[g.key(i)] = expectedProbe{
				name:        g.label(i),
				srcMAC:      g.srcMAC,
				ingressPort: p4rtPortID(ph.member),
				egressPort:  p4rtPortID("port1"),
			}
		}
	}
	return expected
}

// testIngressPortOnLAGMembers runs P4RT-5.4.5.
func (e *testEnv) testIngressPortOnLAGMembers(t *testing.T) {
	otg := e.ate.OTG()
	g := e.groups
	phases := []lagMemberPhase{
		{name: "Phase A", member: "port2", otherMember: "port3", groups: []*probeGroup{g.phaseAIPv4, g.phaseAIPv6}},
		{name: "Phase B", member: "port3", otherMember: "port2", groups: []*probeGroup{g.phaseBIPv4, g.phaseBIPv6}},
	}

	// Step 1 - Confirm the LAG members can transmit.
	t.Log("Step 1 - Confirm that port2 and port3 are active members of LAG-1 on the DUT and on the ATE, and discover the destination MAC")
	for _, m := range []string{"port2", "port3"} {
		e.awaitDUTLACPMember(t, e.lag1, m, true)
		awaitOTGLACPMember(t, e.ate, m, true)
	}
	// The probes are sent to the MAC address of LAG-1, which ATE LAG-1 resolved
	// for 192.0.2.5 and 2001:db8:2::1. The OTG flows were built with the MAC
	// addresses learned during the setup, which must still be current.
	macV4 := neighborMAC(t, e.ate, ateLAG1.Name+".Eth", dutLAG1.IPv4, false)
	macV6 := neighborMAC(t, e.ate, ateLAG1.Name+".Eth", dutLAG1.IPv6, true)
	if macV4 != e.lag1MACv4 || macV6 != e.lag1MACv6 {
		t.Fatalf("LAG-1 MAC addresses changed: got %s (IPv4) and %s (IPv6), the probe flows use %s and %s", macV4, macV6, e.lag1MACv4, e.lag1MACv6)
	}
	t.Logf("Destination MAC of the probes (MAC address of LAG-1): %s (IPv4), %s (IPv6)", macV4, macV6)
	if e.lagMemberPortFlows {
		t.Log("The probes are port-level flows transmitted on a single member port, so that the ATE does not choose the member")
	} else {
		t.Log("The ATE cannot transmit port-level flows on an active LAG member: the probes are LAG-level flows from ATE LAG-1, and the other DUT member is disabled for the duration of each phase")
	}

	// Step 2 - Define per-member probe flows (disjoint flow keys).
	t.Log("Step 2 - Define per-member probe flows with disjoint flow keys and distinct source MACs")
	expected := make(map[flowKey]expectedProbe)
	for _, ph := range phases {
		t.Logf("%s: probes on ATE %s", ph.name, ph.member)
		for _, grp := range ph.groups {
			logProbeFlows(t, grp)
		}
		maps.Copy(expected, ph.expected())
	}

	// Step 3 - Confirm forwarding with TTL 64 / HopLimit 64. The OTG flow
	// statistics of a phase are checked right after the phase, before the next
	// phase starts traffic.
	t.Log("Step 3 - Confirm forwarding with TTL/HopLimit 64, capturing on ATE port 1")
	cs := otgutils.StartCapture(t, otg)
	defer otgutils.StopCapture(t, otg, cs)
	for _, ph := range phases {
		t.Logf("%s: transmit %d packets per flow from ATE %s with TTL/HopLimit 64", ph.name, groundTruthPacketsPerFlow, ph.member)
		flows := ph.flows(64, groundTruthPacketsPerFlow)
		e.runLAGMemberPhase(t, ph, flows)
		for _, name := range slices.Sorted(maps.Keys(flows)) {
			verifyFlowNoLoss(t, e.ate, name, flows[name])
		}
	}
	otgutils.StopCapture(t, otg, cs)
	e.verifyForwardedToPort1(t, phases)

	// Step 4 - Transmit traceroute probes (TTL 1 / HopLimit 1). The OTG
	// receive counters of the probe flows of a phase are read right after the
	// phase and checked in Step 5.
	t.Log("Step 4 - Transmit the traceroute probes with TTL/HopLimit 1, capturing on ATE port 1")
	cs = otgutils.StartCapture(t, otg)
	defer otgutils.StopCapture(t, otg, cs)
	var pkts []*p4v1pb.PacketIn
	var sent uint64
	leaked := make(map[string]uint64)
	for _, ph := range phases {
		t.Logf("%s: drain stale PacketIn messages, record the in-pkts counter of %s and transmit %d probes per flow", ph.name, ph.member, probePacketsPerFlow)
		e.drainPacketIns(t)
		flows := ph.flows(1, probePacketsPerFlow)
		e.runLAGMemberPhase(t, ph, flows)
		var phaseSent uint64
		for _, n := range flows {
			phaseSent += n
		}
		sent += phaseSent
		pkts = append(pkts, e.collectPacketIns(t, ph.member, phaseSent, probeMatcher(ph.expected()))...)
		maps.Copy(leaked, flowInPkts(t, e.ate, slices.Sorted(maps.Keys(flows))))
	}
	otgutils.StopCapture(t, otg, cs)

	// Step 5 - Validation with pass/fail criteria. The in-pkts counters of port2
	// (Phase A) and port3 (Phase B) were checked by runLAGMemberPhase.
	t.Log("Step 5 - Validate the delivery, the PacketIn payload and metadata of every flow, and the absence of leaks to ATE port 1")
	validatePacketIns(t, pkts, expected, sent)
	verifyNoLeakedFlows(t, leaked)
	keys := make(map[flowKey]bool)
	for k := range expected {
		keys[k] = true
	}
	e.verifyNoProbesCaptured(t, []string{"port1"}, keys)
}

// runLAGMemberPhase transmits the OTG flows of phase ph (flow names to packet
// counts) and stops them. It confirms that the OTG transmit counter of the
// sending ATE port and the in-pkts counter of the matching DUT member both
// increase by the number of packets sent, which proves that the probes used
// the intended member. On ATEs that cannot transmit port-level flows on LAG
// members, the other DUT member is disabled for the duration of the phase.
func (e *testEnv) runLAGMemberPhase(t *testing.T, ph lagMemberPhase, flows map[string]uint64) {
	t.Helper()
	if !e.lagMemberPortFlows {
		restore := e.forceLAG1Member(t, ph.member, ph.otherMember)
		defer restore()
	}
	var sent uint64
	for _, n := range flows {
		sent += n
	}
	otgTx := gnmi.OTG().Port(ph.member).Counters().OutFrames().State()
	otgTxBefore := gnmi.Get(t, e.ate.OTG(), otgTx)
	dutInBefore := e.readInPkts(t, ph.member)
	runFlows(t, e.ate, flows)
	var otgTxLast uint64
	if _, ok := gnmi.Watch(t, e.ate.OTG(), otgTx, counterTimeout, func(v *ygnmi.Value[uint64]) bool {
		n, present := v.Val()
		otgTxLast = n
		// ATEs that clear port counters when traffic starts restart below the
		// baseline.
		return present && (n >= otgTxBefore+sent || (n < otgTxBefore && n >= sent))
	}).Await(t); !ok {
		t.Errorf("%s: OTG out-frames of ATE %s increased by %d, want at least %d", ph.name, ph.member, counterDelta(otgTxBefore, otgTxLast), sent)
	}
	e.awaitInPkts(t, ph.member, dutInBefore, sent)
}

// forceLAG1Member disables the DUT LAG-1 member other with a leaf-level
// gNMI.Set UPDATE, so that ATE LAG-1 can only use the member sending, and waits
// on both sides of the LAG. It returns a function that re-enables the member
// and waits until it is active again on both sides. A t.Cleanup re-enables the
// member if the phase fails before it is restored.
func (e *testEnv) forceLAG1Member(t *testing.T, sending, other string) func() {
	t.Helper()
	dut := e.dut
	otherName := e.dutPortNames[other]
	enabled := gnmi.OC().Interface(otherName).Enabled().Config()
	t.Logf("Disabling DUT LAG-1 member %s (%s), so that ATE LAG-1 can only use %s", other, otherName, sending)
	gnmi.Update(t, dut, enabled, false)
	restored := false
	t.Cleanup(func() {
		if !restored {
			gnmi.Update(t, dut, enabled, true)
		}
	})
	gnmi.Await(t, e.onChange(), gnmi.OC().Interface(otherName).OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_DOWN)
	e.awaitDUTLACPMember(t, e.lag1, other, false)
	awaitOTGLACPMember(t, e.ate, other, false)
	awaitOTGLACPMember(t, e.ate, sending, true)
	return func() {
		t.Logf("Re-enabling DUT LAG-1 member %s (%s)", other, otherName)
		gnmi.Update(t, dut, enabled, true)
		restored = true
		gnmi.Await(t, e.onChange(), gnmi.OC().Interface(otherName).OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP)
		e.awaitDUTLACPMember(t, e.lag1, other, true)
		awaitOTGLACPMember(t, e.ate, other, true)
	}
}

// verifyForwardedToPort1 checks, from the ATE port 1 capture of P4RT-5.4.5
// Step 3, that all packets of every flow arrived (0% loss) with the source
// MAC rewritten by the DUT.
func (e *testEnv) verifyForwardedToPort1(t *testing.T, phases []lagMemberPhase) {
	t.Helper()
	wantSrcMAC := make(map[flowKey]string)
	labels := make(map[flowKey]string)
	for _, ph := range phases {
		for _, g := range ph.groups {
			mac := e.dutPort1MACv4
			if g.kind == ipv6TCP {
				mac = e.dutPort1MACv6
			}
			for _, i := range g.indexes() {
				wantSrcMAC[g.key(i)] = mac
				labels[g.key(i)] = g.label(i)
			}
		}
	}
	var macFailures failures
	counts := flowPortCounts(t, e.ate, []string{"port1"}, func(pkt gopacket.Packet) (string, bool) {
		p := decodeProbe(pkt)
		want, ok := wantSrcMAC[p.key]
		if !p.hasKey || !ok {
			return "", false
		}
		if p.srcMAC != want {
			macFailures.addf("flow %s (%s): source MAC %s, want %s (rewritten by the DUT)", labels[p.key], p.key, p.srcMAC, want)
		}
		return p.key.String(), true
	})
	macFailures.report(t, "Forwarded packets on ATE port 1")
	var lossFailures failures
	for k, label := range labels {
		if got := counts[k.String()]["port1"]; got != groundTruthPacketsPerFlow {
			lossFailures.addf("flow %s (%s): %d of %d packets captured on ATE port 1", label, k, got, groundTruthPacketsPerFlow)
		}
	}
	lossFailures.report(t, "Forwarding with TTL/HopLimit 64 (0% loss)")
}
