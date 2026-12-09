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

// Package encapfrr contains utility functions, gRIBI AFT baseline programming,
// 4-link layout topologies, table-driven test scenarios, and PCAP packet-distribution
// validators for gRIBI IP-in-IP encapsulation Fast Reroute (FRR) tests.
//
// Legacy 8-link helpers (StaticARPWithSpecificIP, StaticARPWithMagicUniversalIP,
// ConfigureBaseGribiRoutes, TestCases) remain exported for P4RT-5.3.
package encapfrr

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcap"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/gribigo/chk"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	plenIPv4  = 30
	plenIPv48 = 29
	magicIP   = "192.168.1.1"
	magicMAC  = "02:00:00:00:00:01"
	// MagicMAC1 is the first per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC1 = magicMAC
	// MagicMAC2 is the second per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC2 = "02:00:00:00:00:02"
	// MagicMAC3 is the third per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC3              = "02:00:00:00:00:03"
	maskLen32              = "32"
	gribiIPv4EntryDefVRF1  = "192.0.2.101"
	gribiIPv4EntryDefVRF2  = "192.0.2.102"
	gribiIPv4EntryDefVRF3  = "192.0.2.103"
	gribiIPv4EntryDefVRF4  = "192.0.2.104"
	gribiIPv4EntryDefVRF5  = "192.0.2.105"
	gribiIPv4EntryVRF1111  = "203.0.113.1"
	gribiIPv4EntryVRF1112  = "203.0.113.2"
	gribiIPv4EntryVRF2221  = "203.0.113.100"
	gribiIPv4EntryVRF2222  = "203.0.113.101"
	gribiIPv4EntryVRF2225  = "203.0.113.102"
	gribiIPv4EntryEncapVRF = "138.0.11.0"
	noMatchEncapDest       = "20.0.0.1"
)

// Layout identifies a next-hop-to-port assignment on TESTBED_DUT_ATE_4LINKS.
type Layout string

const (
	// LayoutToday assigns NH#11..13 to port2, NH#15 to port3, and backups NH#14, NH#16 to port4.
	LayoutToday Layout = "today"
	// LayoutPartial2of3 moves NH#11 to port3 so shutting port2 drops 2 of 3 T1 primary NHs.
	LayoutPartial2of3 Layout = "partial2of3"
	// LayoutPartial1of3 puts NH#11 and NH#16 on port3, NH#12..13 on port2, and NH#14..15 on port4
	// so shutting port3 drops 1 of 3 T1 primary NHs while T2 primary stays active on port4.
	LayoutPartial1of3 Layout = "partial1of3"
	// LayoutBackupIndepA puts NH#11 and NH#16 on port3, NH#12..13 and NH#15 on port2, and
	// NH#14 on port4 so shutting port2+port3 sends T1 to backup (port4) and T2 to decap (port1).
	LayoutBackupIndepA Layout = "backupIndepA"
	// LayoutBackupIndepB puts NH#11..13 on port2, NH#14..15 on port3, and NH#16 on port4 so
	// shutting port2+port3 sends T1 to decap (port1) and T2 to backup (port4).
	LayoutBackupIndepB Layout = "backupIndepB"
)

type staticNHSlot struct {
	portID  string
	mac     string
	dummyIP string // Secondary subnet IP for deviations.GRIBIMACOverrideWithStaticARP
	magicIP string // /32 RFC 2544 static-route IP for deviations.GRIBIMACOverrideStaticARPStaticRoute
}

var (
	slotP2M1 = staticNHSlot{portID: "port2", mac: MagicMAC1, dummyIP: "192.0.2.34", magicIP: "198.18.192.1"}
	slotP2M2 = staticNHSlot{portID: "port2", mac: MagicMAC2, dummyIP: "192.0.2.35", magicIP: "198.18.192.2"}
	slotP2M3 = staticNHSlot{portID: "port2", mac: MagicMAC3, dummyIP: "192.0.2.36", magicIP: "198.18.192.3"}
	slotP3M1 = staticNHSlot{portID: "port3", mac: MagicMAC1, dummyIP: "192.0.2.42", magicIP: "198.18.192.4"}
	slotP3M2 = staticNHSlot{portID: "port3", mac: MagicMAC2, dummyIP: "192.0.2.43", magicIP: "198.18.192.5"}
	slotP4M1 = staticNHSlot{portID: "port4", mac: MagicMAC1, dummyIP: "192.0.2.50", magicIP: "198.18.192.6"}
	slotP4M2 = staticNHSlot{portID: "port4", mac: MagicMAC2, dummyIP: "192.0.2.51", magicIP: "198.18.192.7"}

	all4LinkSlots = []staticNHSlot{
		slotP2M1, slotP2M2, slotP2M3,
		slotP3M1, slotP3M2,
		slotP4M1, slotP4M2,
	}

	dutPort2Sec4Links = attrs.Attributes{Desc: "dutPort2Sec", IPv4Sec: "192.0.2.33", IPv4LenSec: plenIPv48}
	dutPort3Sec4Links = attrs.Attributes{Desc: "dutPort3Sec", IPv4Sec: "192.0.2.41", IPv4LenSec: plenIPv48}
	dutPort4Sec4Links = attrs.Attributes{Desc: "dutPort4Sec", IPv4Sec: "192.0.2.49", IPv4LenSec: plenIPv48}

	// WantTunnel1MACWeights is [NH#11, NH#12, NH#13] = 1:3:12 on port2 in LayoutToday.
	WantTunnel1MACWeights = []float64{0.0625, 0.1875, 0.75}
	// WantBackupTunnelWeights is [Tunnel1_Bkp, Tunnel2_Bkp] = 1:3 on port4 in Test-4.
	WantBackupTunnelWeights = []float64{0.25, 0.75}

	layoutSlotMap = map[Layout]map[uint64]staticNHSlot{
		LayoutToday: {
			11: slotP2M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP3M1, 16: slotP4M2,
		},
		LayoutPartial2of3: {
			11: slotP3M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP3M2, 16: slotP4M2,
		},
		LayoutPartial1of3: {
			11: slotP3M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP4M2, 16: slotP3M2,
		},
		LayoutBackupIndepA: {
			11: slotP3M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP2M1, 16: slotP3M2,
		},
		LayoutBackupIndepB: {
			11: slotP2M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP3M2, 15: slotP3M1, 16: slotP4M2,
		},
	}

	dutPort2DummyIP = attrs.Attributes{
		Desc:       "dutPort2",
		IPv4Sec:    "192.0.2.33",
		IPv4LenSec: plenIPv4,
	}

	otgPort2DummyIP = attrs.Attributes{
		Desc:    "otgPort2",
		IPv4:    "192.0.2.34",
		IPv4Len: plenIPv4,
	}

	dutPort3DummyIP = attrs.Attributes{
		Desc:       "dutPort3",
		IPv4Sec:    "192.0.2.37",
		IPv4LenSec: plenIPv4,
	}

	otgPort3DummyIP = attrs.Attributes{
		Desc:    "otgPort3",
		IPv4:    "192.0.2.38",
		IPv4Len: plenIPv4,
	}

	dutPort4DummyIP = attrs.Attributes{
		Desc:       "dutPort4",
		IPv4Sec:    "192.0.2.41",
		IPv4LenSec: plenIPv4,
	}

	otgPort4DummyIP = attrs.Attributes{
		Desc:    "otgPort4",
		IPv4:    "192.0.2.42",
		IPv4Len: plenIPv4,
	}

	dutPort5DummyIP = attrs.Attributes{
		Desc:       "dutPort5",
		IPv4Sec:    "192.0.2.45",
		IPv4LenSec: plenIPv4,
	}

	otgPort5DummyIP = attrs.Attributes{
		Desc:    "otgPort5",
		IPv4:    "192.0.2.46",
		IPv4Len: plenIPv4,
	}
	dutPort6DummyIP = attrs.Attributes{
		Desc:       "dutPort5",
		IPv4Sec:    "192.0.2.49",
		IPv4LenSec: plenIPv4,
	}

	otgPort6DummyIP = attrs.Attributes{
		Desc:    "otgPort5",
		IPv4:    "192.0.2.50",
		IPv4Len: plenIPv4,
	}
	dutPort7DummyIP = attrs.Attributes{
		Desc:       "dutPort5",
		IPv4Sec:    "192.0.2.53",
		IPv4LenSec: plenIPv4,
	}

	otgPort7DummyIP = attrs.Attributes{
		Desc:    "otgPort5",
		IPv4:    "192.0.2.54",
		IPv4Len: plenIPv4,
	}
)

func programAftWithDummyIP(t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient) {
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(11).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port2").Name()).
			WithIPAddress(otgPort2DummyIP.IPv4),
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(12).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port3").Name()).
			WithIPAddress(otgPort3DummyIP.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(11).AddNextHop(11, 1).AddNextHop(12, 3),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF1+"/"+maskLen32).WithNextHopGroup(11),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(13).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port4").Name()).
			WithIPAddress(otgPort4DummyIP.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(12).AddNextHop(13, 2),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF2+"/"+maskLen32).WithNextHopGroup(12),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(14).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port5").Name()).
			WithIPAddress(otgPort5DummyIP.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(13).AddNextHop(14, 1),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF3+"/"+maskLen32).WithNextHopGroup(13),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(15).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port6").Name()).
			WithIPAddress(otgPort6DummyIP.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(14).AddNextHop(15, 1),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF4+"/"+maskLen32).WithNextHopGroup(14),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(16).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port7").Name()).
			WithIPAddress(otgPort7DummyIP.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(15).AddNextHop(16, 1),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF5+"/"+maskLen32).WithNextHopGroup(15),
	)
}

// configStaticArps configures static ARP neighbor entries on an interface.
func configStaticArps(p string, ipToMAC map[string]string) *oc.Interface {
	i := &oc.Interface{Name: ygot.String(p)}
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	s := i.GetOrCreateSubinterface(0)
	s4 := s.GetOrCreateIpv4()
	for ipv4addr, macAddr := range ipToMAC {
		n4 := s4.GetOrCreateNeighbor(ipv4addr)
		n4.LinkLayerAddress = ygot.String(macAddr)
	}
	return i
}

// configStaticArp configures static arp entries
func configStaticArp(p string, ipv4addr string, macAddr string) *oc.Interface {
	return configStaticArps(p, map[string]string{ipv4addr: macAddr})
}

// StaticARPWithSpecificIP4Links configures secondary /29 subnets and static ARP entries
// for all pre-allocated 4-link (port, MAC) slots across port2, port3, and port4.
// Secondary IPv4 subnets are committed before static ARP entries to avoid duplicate path
// updates on Cisco IOS-XR.
func StaticARPWithSpecificIP4Links(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	secAddrs := map[string]*attrs.Attributes{
		"port2": &dutPort2Sec4Links,
		"port3": &dutPort3Sec4Links,
		"port4": &dutPort4Sec4Links,
	}
	arpsByPort := make(map[string]map[string]string)
	for _, slot := range all4LinkSlots {
		if arpsByPort[slot.portID] == nil {
			arpsByPort[slot.portID] = make(map[string]string)
		}
		arpsByPort[slot.portID][slot.dummyIP] = slot.mac
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.Update(t, dut, gnmi.OC().Interface(portName).Config(), secAddrs[portID].NewOCInterface(portName, dut))
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.Update(t, dut, gnmi.OC().Interface(portName).Config(), configStaticArps(portName, arpsByPort[portID]))
	}
}

// StaticARPWithMagicUniversalIP4Links programs 7 dedicated /32 interface static routes
// and static ARP entries covering all pre-allocated 4-link (port, MAC) slots across
// port2, port3, and port4.
func StaticARPWithMagicUniversalIP4Links(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	sb := &gnmi.SetBatch{}
	sp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut),
	)
	arpsByPort := make(map[string]map[string]string)
	for _, slot := range all4LinkSlots {
		portName := dut.Port(t, slot.portID).Name()
		pfx := slot.magicIP + "/32"
		s := &oc.NetworkInstance_Protocol_Static{
			Prefix: ygot.String(pfx),
			NextHop: map[string]*oc.NetworkInstance_Protocol_Static_NextHop{
				"0": {
					Index: ygot.String("0"),
					InterfaceRef: &oc.NetworkInstance_Protocol_Static_NextHop_InterfaceRef{
						Interface: ygot.String(portName),
					},
				},
			},
		}
		gnmi.BatchUpdate(sb, sp.Static(pfx).Config(), s)
		if arpsByPort[portName] == nil {
			arpsByPort[portName] = make(map[string]string)
		}
		arpsByPort[portName][slot.magicIP] = slot.mac
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.BatchUpdate(sb, gnmi.OC().Interface(portName).Config(), configStaticArps(portName, arpsByPort[portName]))
	}
	sb.Set(t, dut)
}

func nextHopEntryForSlot(t *testing.T, dut *ondatra.DUTDevice, nhIndex uint64, slot staticNHSlot) fluent.GRIBIEntry {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	nh := fluent.NextHopEntry().WithNetworkInstance(defNI).
		WithIndex(nhIndex).
		WithMacAddress(slot.mac).
		WithInterfaceRef(dut.Port(t, slot.portID).Name())
	switch {
	case deviations.GRIBIMACOverrideStaticARPStaticRoute(dut):
		return nh.WithIPAddress(slot.magicIP)
	case deviations.GRIBIMACOverrideWithStaticARP(dut):
		return nh.WithIPAddress(slot.dummyIP)
	default:
		return nh
	}
}

// ConfigureBaseGribiRoutes4Links installs NH#11..NH#16, NHG#11..NHG#15, and
// 192.0.2.101..105/32 in DEFAULT VRF according to the specified 4-link layout.
func ConfigureBaseGribiRoutes4Links(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient, layout Layout) {
	t.Helper()
	if layout == "" {
		layout = LayoutToday
	}
	slots, ok := layoutSlotMap[layout]
	if !ok {
		t.Fatalf("Unknown 4-link FRR layout: %q", layout)
	}
	defNI := deviations.DefaultNetworkInstance(dut)
	client.Modify().AddEntry(t,
		nextHopEntryForSlot(t, dut, 11, slots[11]),
		nextHopEntryForSlot(t, dut, 12, slots[12]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(11).AddNextHop(11, 1).AddNextHop(12, 3),

		nextHopEntryForSlot(t, dut, 13, slots[13]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(12).AddNextHop(13, 2),

		nextHopEntryForSlot(t, dut, 14, slots[14]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(13).AddNextHop(14, 1),

		nextHopEntryForSlot(t, dut, 15, slots[15]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(14).AddNextHop(15, 1),

		nextHopEntryForSlot(t, dut, 16, slots[16]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(15).AddNextHop(16, 1),
	)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program NH/NHG entries via client, got err, check error codes: %v", err)
	}

	client.Modify().AddEntry(t,
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF1+"/"+maskLen32).WithNextHopGroup(11),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF2+"/"+maskLen32).WithNextHopGroup(12),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF3+"/"+maskLen32).WithNextHopGroup(13),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF4+"/"+maskLen32).WithNextHopGroup(14),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF5+"/"+maskLen32).WithNextHopGroup(15),
	)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program IPv4 entries via client, got err, check error codes: %v", err)
	}

	defaultVRFIPList := []string{gribiIPv4EntryDefVRF1, gribiIPv4EntryDefVRF2, gribiIPv4EntryDefVRF3, gribiIPv4EntryDefVRF4, gribiIPv4EntryDefVRF5}
	for _, ip := range defaultVRFIPList {
		chk.HasResult(t, client.Results(t),
			fluent.OperationResult().
				WithIPv4Operation(ip+"/32").
				WithOperationType(constants.Add).
				WithProgrammingResult(fluent.InstalledInFIB).
				AsResult(),
			chk.IgnoreOperationID(),
		)
	}
}

// BucketRule maps matching IP-in-IP (outerDstIP, dstMAC) packets to an expected traffic share.
type BucketRule struct {
	Label      string
	OuterIPs   []string
	DstMAC     string
	WantWeight float64
}

func normalizeCounts(xs []uint64) ([]float64, uint64) {
	var sum uint64
	for _, x := range xs {
		sum += x
	}
	ys := make([]float64, len(xs))
	if sum == 0 {
		return ys, 0
	}
	for i, x := range xs {
		ys[i] = float64(x) / float64(sum)
	}
	return ys, sum
}

func matchBucketRule(outerDst, dstMAC string, rules []BucketRule) (int, bool) {
	for i, rule := range rules {
		if rule.DstMAC != "" && !strings.EqualFold(dstMAC, rule.DstMAC) {
			continue
		}
		for _, wantIP := range rule.OuterIPs {
			if outerDst == wantIP {
				return i, true
			}
		}
	}
	return -1, false
}

func classifyEncapPacket(packet gopacket.Packet, innerDst string, rules []BucketRule) (int, bool, error) {
	ethLayer := packet.Layer(layers.LayerTypeEthernet)
	ipLayer := packet.Layer(layers.LayerTypeIPv4)
	if ethLayer == nil || ipLayer == nil {
		return -1, false, nil
	}
	outerIP, _ := ipLayer.(*layers.IPv4)
	if outerIP.DstIP.String() == innerDst {
		return -1, false, fmt.Errorf("unexpected unencapsulated packet to inner DstIP %s", innerDst)
	}
	if outerIP.Protocol != layers.IPProtocolIPv4 {
		return -1, false, nil
	}
	innerPkt := gopacket.NewPacket(outerIP.Payload, outerIP.NextLayerType(), gopacket.Default)
	innerLayer := innerPkt.Layer(layers.LayerTypeIPv4)
	if innerLayer == nil {
		return -1, false, nil
	}
	innerIP, _ := innerLayer.(*layers.IPv4)
	if innerIP.DstIP.String() != innerDst {
		return -1, false, nil
	}
	eth, _ := ethLayer.(*layers.Ethernet)
	outerDst := outerIP.DstIP.String()
	dstMAC := eth.DstMAC.String()
	idx, ok := matchBucketRule(outerDst, dstMAC, rules)
	if !ok {
		return -1, true, fmt.Errorf("unexpected IP-in-IP packet outerDst=%s dstMAC=%s", outerDst, dstMAC)
	}
	return idx, true, nil
}

// ValidateEncapBuckets verifies that every IP-in-IP packet matching innerDst in pcapPath
// falls into one of rules and matches each rule's expected relative share within tolerance.
func ValidateEncapBuckets(pcapPath, desc, innerDst string, rules []BucketRule, tolerance float64) error {
	handle, err := pcap.OpenOffline(pcapPath)
	if err != nil {
		return fmt.Errorf("%s: opening pcap %q: %v", desc, pcapPath, err)
	}
	defer handle.Close()

	counts := make([]uint64, len(rules))
	wantWeights := make([]float64, len(rules))
	for i, r := range rules {
		wantWeights[i] = r.WantWeight
	}

	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
	for packet := range packetSource.Packets() {
		idx, matched, err := classifyEncapPacket(packet, innerDst, rules)
		if err != nil {
			return fmt.Errorf("%s: %v", desc, err)
		}
		if matched {
			counts[idx]++
		}
	}

	gotWeights, total := normalizeCounts(counts)
	if total == 0 {
		return fmt.Errorf("%s: got 0 IP-in-IP packets for inner DstIP %s", desc, innerDst)
	}
	for i, r := range rules {
		if r.WantWeight == 0 && counts[i] > 0 {
			return fmt.Errorf("%s: bucket %q got %d packets, want 0", desc, r.Label, counts[i])
		}
		if r.WantWeight >= 0.05 && counts[i] == 0 {
			return fmt.Errorf("%s: bucket %q got 0 packets out of %d (want ~%.2f%%)", desc, r.Label, total, r.WantWeight*100)
		}
	}
	if diff := cmp.Diff(wantWeights, gotWeights, cmpopts.EquateApprox(0, tolerance)); diff != "" {
		return fmt.Errorf("%s: counts=%v ratios=%v, want %v (-want +got):\n%s",
			desc, counts, gotWeights, wantWeights, diff)
	}
	return nil
}

// ValidateTunnel1MACDistribution verifies the 1:3:12 hierarchical wECMP MAC split on port2.
func ValidateTunnel1MACDistribution(pcapPath, innerDst string, tolerance float64) error {
	rules := []BucketRule{
		{Label: "NH#11(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: WantTunnel1MACWeights[0]},
		{Label: "NH#12(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: WantTunnel1MACWeights[1]},
		{Label: "NH#13(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: WantTunnel1MACWeights[2]},
	}
	return ValidateEncapBuckets(pcapPath, "Tunnel1 port2 MAC distribution", innerDst, rules, tolerance)
}

// ValidateBackupTunnelDistribution verifies that shared backup port4 in Test-4 carries
// both Tunnel 1 Backup (203.0.113.100, MagicMAC1) and Tunnel 2 Backup
// (203.0.113.101[/.102], MagicMAC2) in the expected 25% : 75% ratio.
func ValidateBackupTunnelDistribution(pcapPath, innerDst string, allowSecondaryT2OuterIP bool, tolerance float64) error {
	t2Outers := []string{gribiIPv4EntryVRF2222}
	if allowSecondaryT2OuterIP {
		t2Outers = append(t2Outers, gribiIPv4EntryVRF2225)
	}
	rules := []BucketRule{
		{Label: "T1_Bkp(.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: WantBackupTunnelWeights[0]},
		{Label: "T2_Bkp(.101/.102,MagicMAC2)", OuterIPs: t2Outers, DstMAC: MagicMAC2, WantWeight: WantBackupTunnelWeights[1]},
	}
	return ValidateEncapBuckets(pcapPath, "Test-4 port4 shared backup distribution", innerDst, rules, tolerance)
}

// ValidateT2BackupPortDistribution verifies T2 backup packets on port4 in LayoutBackupIndepB.
func ValidateT2BackupPortDistribution(pcapPath, innerDst string, allowSecondaryT2OuterIP bool, tolerance float64) error {
	t2Outers := []string{gribiIPv4EntryVRF2222}
	if allowSecondaryT2OuterIP {
		t2Outers = append(t2Outers, gribiIPv4EntryVRF2225)
	}
	rules := []BucketRule{
		{Label: "T2_Bkp(.101/.102,MagicMAC2)", OuterIPs: t2Outers, DstMAC: MagicMAC2, WantWeight: 1.0},
	}
	return ValidateEncapBuckets(pcapPath, "BackupIndepB port4 T2 backup", innerDst, rules, tolerance)
}

// BaselineExpectation describes the pre-failure traffic checks for a 4-link layout.
type BaselineExpectation struct {
	PortWeights  []float64
	CapturePorts []string
	PortChecks   map[string]struct {
		Desc  string
		Rules []BucketRule
	}
}

// BaselineExpectation4Links returns pre-failure expected port weights and PCAP bucket
// rules for each 4-link layout.
func BaselineExpectation4Links(layout Layout, atePortNamelist []string) BaselineExpectation {
	exp := BaselineExpectation{
		PortChecks: make(map[string]struct {
			Desc  string
			Rules []BucketRule
		}),
	}
	p2, p3, p4 := atePortNamelist[1], atePortNamelist[2], atePortNamelist[3]
	switch layout {
	case LayoutPartial2of3:
		exp.PortWeights = []float64{0, 0.2344, 0.7656, 0}
		exp.CapturePorts = []string{p2, p3}
		exp.PortChecks[p2] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Partial2of3 baseline port2 (NH#12:NH#13 = 3:12)",
			Rules: []BucketRule{
				{Label: "NH#12(M2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 0.2},
				{Label: "NH#13(M3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.8},
			},
		}
		exp.PortChecks[p3] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Partial2of3 baseline port3 (NH#11:NH#15 = 1:48)",
			Rules: []BucketRule{
				{Label: "NH#11(T1,M1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0 / 49.0},
				{Label: "NH#15(T2,M2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 48.0 / 49.0},
			},
		}
	case LayoutPartial1of3:
		exp.PortWeights = []float64{0, 0.2344, 0.0156, 0.75}
		exp.CapturePorts = []string{p2, p3, p4}
		exp.PortChecks[p2] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Partial1of3 baseline port2 (NH#12:NH#13 = 3:12)",
			Rules: []BucketRule{
				{Label: "NH#12(M2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 0.2},
				{Label: "NH#13(M3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.8},
			},
		}
		exp.PortChecks[p3] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Partial1of3 baseline port3 (NH#11)",
			Rules: []BucketRule{
				{Label: "NH#11(T1,M1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
			},
		}
		exp.PortChecks[p4] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Partial1of3 baseline port4 (NH#15)",
			Rules: []BucketRule{
				{Label: "NH#15(T2,M2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 1.0},
			},
		}
	case LayoutBackupIndepA:
		exp.PortWeights = []float64{0, 0.9844, 0.0156, 0}
		exp.CapturePorts = []string{p2, p3}
		exp.PortChecks[p2] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "BackupIndepA baseline port2 (NH#12:NH#13:NH#15 = 3:12:48)",
			Rules: []BucketRule{
				{Label: "NH#12(T1,M2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 63.0},
				{Label: "NH#13(T1,M3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 63.0},
				{Label: "NH#15(T2,M1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 48.0 / 63.0},
			},
		}
		exp.PortChecks[p3] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "BackupIndepA baseline port3 (NH#11)",
			Rules: []BucketRule{
				{Label: "NH#11(T1,M1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
			},
		}
	default: // LayoutToday and LayoutBackupIndepB share port2=25% (1:3:12) and port3=75%.
		exp.PortWeights = []float64{0, 0.25, 0.75, 0}
		exp.CapturePorts = []string{p2, p3}
		exp.PortChecks[p2] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Baseline port2 T1 MAC distribution (1:3:12)",
			Rules: []BucketRule{
				{Label: "NH#11(M1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: WantTunnel1MACWeights[0]},
				{Label: "NH#12(M2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: WantTunnel1MACWeights[1]},
				{Label: "NH#13(M3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: WantTunnel1MACWeights[2]},
			},
		}
		exp.PortChecks[p3] = struct {
			Desc  string
			Rules []BucketRule
		}{
			Desc: "Baseline port3 T2 primary (203.0.113.2)",
			Rules: []BucketRule{
				{Label: "NH#15(T2,M1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
			},
		}
	}
	return exp
}

// ValidatePartial2of3Distribution verifies that when port2 goes down in LayoutPartial2of3,
// surviving T1 traffic converges onto NH#11 on port3 (25%) alongside T2 primary NH#15 (75%).
func ValidatePartial2of3Distribution(pcapPath, innerDst string, tolerance float64) error {
	rules := []BucketRule{
		{Label: "NH#11_T1(203.0.113.1,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 0.25},
		{Label: "NH#15_T2(203.0.113.2,MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.75},
	}
	return ValidateEncapBuckets(pcapPath, "Partial2of3 port3 (T1 surviving NH#11 + T2 NH#15)", innerDst, rules, tolerance)
}

// ValidatePartial1of3Port2Distribution verifies that when port3 (NH#11) goes down in
// LayoutPartial1of3, T1 rebalances onto NH#12 (MagicMAC2, 25%) and NH#13 (MagicMAC3, 75%).
func ValidatePartial1of3Port2Distribution(pcapPath, innerDst string, tolerance float64) error {
	rules := []BucketRule{
		{Label: "NH#11(MagicMAC1,must_be_0)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 0},
		{Label: "NH#12(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 0.25},
		{Label: "NH#13(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.75},
	}
	return ValidateEncapBuckets(pcapPath, "Partial1of3 port2 T1 rebalance (0:1:3)", innerDst, rules, tolerance)
}

// ValidatePartial1of3Port4Distribution verifies that when port3 (NH#11) goes down in
// LayoutPartial1of3, port4 carries only T2 primary (203.0.113.2, MagicMAC2) and 0 T1 backup packets.
func ValidatePartial1of3Port4Distribution(pcapPath, innerDst string, tolerance float64) error {
	rules := []BucketRule{
		{Label: "NH#14_T1Bkp(203.0.113.100,must_be_0)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
		{Label: "NH#15_T2Pri(203.0.113.2,MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 1.0},
	}
	return ValidateEncapBuckets(pcapPath, "Partial1of3 port4 T2-only (zero T1 backup leak)", innerDst, rules, tolerance)
}

// StaticARPWithSpecificIP configures secondary IPs and static ARP (retained for P4RT-5.3).
func StaticARPWithSpecificIP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")
	p5 := dut.Port(t, "port5")
	p6 := dut.Port(t, "port6")
	p7 := dut.Port(t, "port7")
	gnmi.Update(t, dut, gnmi.OC().Interface(p2.Name()).Config(), dutPort2DummyIP.NewOCInterface(p2.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p3.Name()).Config(), dutPort3DummyIP.NewOCInterface(p3.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p4.Name()).Config(), dutPort4DummyIP.NewOCInterface(p4.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p5.Name()).Config(), dutPort5DummyIP.NewOCInterface(p5.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p6.Name()).Config(), dutPort6DummyIP.NewOCInterface(p6.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p7.Name()).Config(), dutPort7DummyIP.NewOCInterface(p7.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p2.Name()).Config(), configStaticArp(p2.Name(), otgPort2DummyIP.IPv4, magicMAC))
	gnmi.Update(t, dut, gnmi.OC().Interface(p3.Name()).Config(), configStaticArp(p3.Name(), otgPort3DummyIP.IPv4, magicMAC))
	gnmi.Update(t, dut, gnmi.OC().Interface(p4.Name()).Config(), configStaticArp(p4.Name(), otgPort4DummyIP.IPv4, magicMAC))
	gnmi.Update(t, dut, gnmi.OC().Interface(p5.Name()).Config(), configStaticArp(p5.Name(), otgPort5DummyIP.IPv4, magicMAC))
	gnmi.Update(t, dut, gnmi.OC().Interface(p6.Name()).Config(), configStaticArp(p6.Name(), otgPort6DummyIP.IPv4, magicMAC))
	gnmi.Update(t, dut, gnmi.OC().Interface(p7.Name()).Config(), configStaticArp(p7.Name(), otgPort7DummyIP.IPv4, magicMAC))
}

// StaticARPWithMagicUniversalIP programs the static ARP with magic universal IP
func StaticARPWithMagicUniversalIP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	sb := &gnmi.SetBatch{}
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")
	p5 := dut.Port(t, "port5")
	p6 := dut.Port(t, "port6")
	p7 := dut.Port(t, "port7")
	portList := []*ondatra.Port{p2, p3, p4, p5, p6, p7}
	for idx, p := range portList {
		s := &oc.NetworkInstance_Protocol_Static{
			Prefix: ygot.String(magicIP + "/32"),
			NextHop: map[string]*oc.NetworkInstance_Protocol_Static_NextHop{
				strconv.Itoa(idx): {
					Index: ygot.String(strconv.Itoa(idx)),
					InterfaceRef: &oc.NetworkInstance_Protocol_Static_NextHop_InterfaceRef{
						Interface: ygot.String(p.Name()),
					},
				},
			},
		}
		sp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
		gnmi.BatchUpdate(sb, sp.Static(magicIP+"/32").Config(), s)
		gnmi.BatchUpdate(sb, gnmi.OC().Interface(p.Name()).Config(), configStaticArp(p.Name(), magicIP, magicMAC))
	}
	sb.Set(t, dut)
}

// ConfigureBaseGribiRoutes programs the base gribi routes for encap FRR using repair VRF
func ConfigureBaseGribiRoutes(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient) {
	t.Helper()

	// Programming AFT entries for prefixes in DEFAULT VRF
	if deviations.GRIBIMACOverrideStaticARPStaticRoute(dut) {
		client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(11).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port2").Name()).WithIPAddress(magicIP),
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(12).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port3").Name()).WithIPAddress(magicIP),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(11).AddNextHop(11, 1).AddNextHop(12, 3),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(13).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port4").Name()).WithIPAddress(magicIP),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(12).AddNextHop(13, 2),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(14).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port5").Name()).WithIPAddress(magicIP),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(13).AddNextHop(14, 1),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(15).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port6").Name()).WithIPAddress(magicIP),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(14).AddNextHop(15, 1),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(16).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port7").Name()).WithIPAddress(magicIP),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(15).AddNextHop(16, 1),
		)
	} else if deviations.GRIBIMACOverrideWithStaticARP(dut) {
		programAftWithDummyIP(t, dut, client)
	} else {
		client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(11).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port2").Name()),
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(12).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port3").Name()),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(11).AddNextHop(11, 1).AddNextHop(12, 3),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(13).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port4").Name()),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(12).AddNextHop(13, 2),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(14).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port5").Name()),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(13).AddNextHop(14, 1),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(15).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port6").Name()),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(14).AddNextHop(15, 1),

			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithIndex(16).WithMacAddress(magicMAC).WithInterfaceRef(dut.Port(t, "port7").Name()),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
				WithID(15).AddNextHop(16, 1),
		)
	}
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	client.Modify().AddEntry(t,
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF1+"/"+maskLen32).WithNextHopGroup(11),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF2+"/"+maskLen32).WithNextHopGroup(12),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF3+"/"+maskLen32).WithNextHopGroup(13),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF4+"/"+maskLen32).WithNextHopGroup(14),
		fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryDefVRF5+"/"+maskLen32).WithNextHopGroup(15),
	)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	defaultVRFIPList := []string{gribiIPv4EntryDefVRF1, gribiIPv4EntryDefVRF2, gribiIPv4EntryDefVRF3, gribiIPv4EntryDefVRF4, gribiIPv4EntryDefVRF5}
	for ip := range defaultVRFIPList {
		chk.HasResult(t, client.Results(t),
			fluent.OperationResult().
				WithIPv4Operation(defaultVRFIPList[ip]+"/32").
				WithOperationType(constants.Add).
				WithProgrammingResult(fluent.InstalledInFIB).
				AsResult(),
			chk.IgnoreOperationID(),
		)
	}
}

// TestCase is a struct to hold the parameters for FRR test cases.
type TestCase struct {
	Desc                   string
	DownPortList           []string
	CapturePortList        []string
	EncapHeaderOuterIPList []string
	EncapHeaderInnerIPList []string
	TrafficDestIP          string
	// LoadBalancePercent specifies the expected share across ports ([port1..port4] for
	// 4-link tests, or [port2..port8] for legacy 8-link tests).
	LoadBalancePercent []float64
	TestID             string
	Layout             Layout
}

// TestCases4Links returns the 4-link FRR test cases covering Test-1..Test-7 (LayoutToday),
// partial T1 primary failures (LayoutPartial2of3, LayoutPartial1of3), and independent
// backup failures (LayoutBackupIndepA, LayoutBackupIndepB).
func TestCases4Links(atePortNamelist []string, ipv4InnerDst string) []*TestCase {
	p1, p2, p3, p4 := atePortNamelist[0], atePortNamelist[1], atePortNamelist[2], atePortNamelist[3]
	return []*TestCase{
		{
			Desc:                   "Test-1: primary encap unviable but backup encap viable for single tunnel",
			DownPortList:           []string{"port2"},
			CapturePortList:        []string{p4, p3},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2221, gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0.75, 0.25},
			TestID:                 "primarySingle",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-2: primary and backup encap unviable for single tunnel",
			DownPortList:           []string{"port2", "port4"},
			CapturePortList:        []string{p3, p1},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0.25, 0, 0.75, 0},
			TestID:                 "primaryBackupSingle",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-3: primary encap unviable with backup to routing for single tunnel",
			DownPortList:           []string{"port2"},
			CapturePortList:        []string{p3, p1},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0.25, 0, 0.75, 0},
			TestID:                 "primaryBackupRoutingSingle",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-4: primary encap unviable but backup encap viable for all tunnels",
			DownPortList:           []string{"port2", "port3"},
			CapturePortList:        []string{p4},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2221},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 1},
			TestID:                 "primaryAll",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-5: primary and backup encap unviable for all tunnels",
			DownPortList:           []string{"port2", "port3", "port4"},
			CapturePortList:        []string{p1},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{1, 0, 0, 0},
			TestID:                 "primaryBackupAll",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-6: primary encap unviable with backup to routing for all tunnels",
			DownPortList:           []string{"port2", "port3"},
			CapturePortList:        []string{p1},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{1, 0, 0, 0},
			TestID:                 "primaryBackupRoutingAll",
			Layout:                 LayoutToday,
		},
		{
			Desc:                   "Test-7: no match in encap VRF",
			DownPortList:           []string{},
			CapturePortList:        []string{p1},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{noMatchEncapDest},
			TrafficDestIP:          noMatchEncapDest,
			LoadBalancePercent:     []float64{1, 0, 0, 0},
			TestID:                 "encapNoMatch",
			Layout:                 LayoutToday,
		},
		{
			Desc:               "Partial T1 primary unviable (2 of 3 NHs down) converges onto surviving primary NH",
			DownPortList:       []string{"port2"},
			CapturePortList:    []string{p3},
			TrafficDestIP:      ipv4InnerDst,
			LoadBalancePercent: []float64{0, 0, 1, 0},
			TestID:             "partialPrimary2of3",
			Layout:             LayoutPartial2of3,
		},
		{
			Desc:               "Partial T1 primary unviable (1 of 3 NHs down) rebalances T1 onto remaining primary NHs",
			DownPortList:       []string{"port3"},
			CapturePortList:    []string{p2, p4},
			TrafficDestIP:      ipv4InnerDst,
			LoadBalancePercent: []float64{0, 0.25, 0, 0.75},
			TestID:             "partialPrimary1of3",
			Layout:             LayoutPartial1of3,
		},
		{
			Desc:                   "Backup independence: T1 backup (port4) viable while T2 primary and backup unviable (decap port1)",
			DownPortList:           []string{"port2", "port3"},
			CapturePortList:        []string{p4, p1},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2221},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0.75, 0, 0, 0.25},
			TestID:                 "backupIndepT1BkpT2Decap",
			Layout:                 LayoutBackupIndepA,
		},
		{
			Desc:                   "Backup independence: T1 primary and backup unviable (decap port1) while T2 backup (port4) viable",
			DownPortList:           []string{"port2", "port3"},
			CapturePortList:        []string{p4, p1},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2222},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0.25, 0, 0, 0.75},
			TestID:                 "backupIndepT1DecapT2Bkp",
			Layout:                 LayoutBackupIndepB,
		},
	}
}

// TestCases returns legacy 8-link FRR test cases (retained for P4RT-5.3 compatibility).
func TestCases(atePortNamelist []string, ipv4InnerDst string) []*TestCase {
	cases := []*TestCase{
		{
			Desc:                   "Test-1: primary encap unviable but backup encap viable for single tunnel",
			DownPortList:           []string{"port2", "port3", "port4"},
			CapturePortList:        []string{atePortNamelist[4], atePortNamelist[5]},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2221, gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0.25, 0.75, 0, 0},
			TestID:                 "primarySingle",
		}, {
			Desc:                   "Test-2: primary and backup encap unviable for single tunnel",
			DownPortList:           []string{"port2", "port3", "port4", "port5"},
			CapturePortList:        []string{atePortNamelist[5], atePortNamelist[7]},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0, 0.75, 0, 0.25},
			TestID:                 "primaryBackupSingle",
		}, {
			Desc:                   "Test-3: primary encap unviable with backup to routing for single tunnel",
			DownPortList:           []string{"port2", "port3", "port4"},
			CapturePortList:        []string{atePortNamelist[5], atePortNamelist[7]},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF1112},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0, 0.75, 0, 0.25},
			TestID:                 "primaryBackupRoutingSingle",
		}, {
			Desc:                   "Test-4: primary encap unviable but backup encap viable for all tunnels",
			DownPortList:           []string{"port2", "port3", "port4", "port6"},
			CapturePortList:        []string{atePortNamelist[4], atePortNamelist[6]},
			EncapHeaderOuterIPList: []string{gribiIPv4EntryVRF2221, gribiIPv4EntryVRF2222},
			EncapHeaderInnerIPList: []string{ipv4InnerDst, ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0.25, 0, 0.75, 0},
			TestID:                 "primaryAll",
		}, {
			Desc:                   "Test-5: primary and backup encap unviable for all tunnels",
			DownPortList:           []string{"port2", "port3", "port4", "port5", "port6", "port7"},
			CapturePortList:        []string{atePortNamelist[7]},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0, 0, 0, 1},
			TestID:                 "primaryBackupAll",
		}, {
			Desc:                   "Test-6: primary encap unviable with backup to routing for all tunnels",
			DownPortList:           []string{"port2", "port3", "port4", "port6"},
			CapturePortList:        []string{atePortNamelist[7]},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{ipv4InnerDst},
			TrafficDestIP:          ipv4InnerDst,
			LoadBalancePercent:     []float64{0, 0, 0, 0, 0, 0, 1},
			TestID:                 "primaryBackupRoutingAll",
		}, {
			Desc:                   "Test-7: no match in encap VRF",
			DownPortList:           []string{},
			CapturePortList:        []string{atePortNamelist[7]},
			EncapHeaderOuterIPList: []string{},
			EncapHeaderInnerIPList: []string{noMatchEncapDest},
			TrafficDestIP:          noMatchEncapDest,
			LoadBalancePercent:     []float64{0, 0, 0, 0, 0, 0, 1},
			TestID:                 "encapNoMatch",
		},
	}

	return cases
}

// awaitTimeout calls a fluent client Await, adding a timeout to the context.
func awaitTimeout(ctx context.Context, t testing.TB, c *fluent.GRIBIClient, timeout time.Duration) error {
	t.Helper()
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

func isValidLoopbackUnicastIP(raw string, wantV4 bool) bool {
	ip := net.ParseIP(raw)
	if ip == nil {
		return false
	}
	if (ip.To4() != nil) != wantV4 {
		return false
	}
	return !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified()
}

func firstValidLoopbackV4(addrs []*ygnmi.Value[*oc.Interface_Subinterface_Ipv4_Address]) string {
	for _, v := range addrs {
		if addr, ok := v.Val(); ok && isValidLoopbackUnicastIP(addr.GetIp(), true) {
			return addr.GetIp()
		}
	}
	return ""
}

func firstValidLoopbackV6(addrs []*ygnmi.Value[*oc.Interface_Subinterface_Ipv6_Address]) string {
	for _, v := range addrs {
		if addr, ok := v.Val(); ok && isValidLoopbackUnicastIP(addr.GetIp(), false) {
			return addr.GetIp()
		}
	}
	return ""
}

func nonDefaultNILoopbackSubifs(t *testing.T, dut *ondatra.DUTDevice, loopbackIntfName string) map[uint32]bool {
	t.Helper()
	excluded := make(map[uint32]bool)
	defNI := deviations.DefaultNetworkInstance(dut)
	for _, niVal := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstanceAny().Name().State()) {
		niName, ok := niVal.Val()
		if !ok || niName == "" || niName == defNI || niName == "**iid" {
			continue
		}
		for _, intfVal := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstance(niName).InterfaceAny().State()) {
			niIntf, ok := intfVal.Val()
			if !ok {
				continue
			}
			id := niIntf.GetId()
			if niIntf.GetInterface() == loopbackIntfName || strings.HasPrefix(id, loopbackIntfName+".") {
				if niIntf.Subinterface != nil {
					excluded[niIntf.GetSubinterface()] = true
				} else if idxStr, hasDot := strings.CutPrefix(id, loopbackIntfName+"."); hasDot {
					if idx, err := strconv.ParseUint(idxStr, 10, 32); err == nil {
						excluded[uint32(idx)] = true
					}
				}
			}
		}
	}
	return excluded
}

// ResolveOrCreateLoopback ensures a loopback interface is available for the test,
// populating loopAttrs with its active IPv4/IPv6 addresses and returning the
// interface name and subinterface index. If subinterface 0 has no global unicast
// addresses yet, another non-kernel (<16384) loopback subinterface not bound to
// a non-default network instance (such as lo0.100 in master on Juniper with
// --use_mgmt_vrf=false and --use_mtls=true) is reused instead of adding unit 0.
func ResolveOrCreateLoopback(t *testing.T, dut *ondatra.DUTDevice, loopAttrs *attrs.Attributes) (string, uint32) {
	t.Helper()
	loopbackIntfName := netutil.LoopbackInterface(t, dut, 0)
	if _, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(loopbackIntfName).State()).Val(); !ok {
		return helpers.GetOrCreateLoopback(t, dut, 0, 0, loopAttrs), 0
	}

	loSub0 := gnmi.OC().Interface(loopbackIntfName).Subinterface(0)
	if firstValidLoopbackV4(gnmi.LookupAll(t, dut, loSub0.Ipv4().AddressAny().State())) != "" ||
		firstValidLoopbackV6(gnmi.LookupAll(t, dut, loSub0.Ipv6().AddressAny().State())) != "" {
		return helpers.GetOrCreateLoopback(t, dut, 0, 0, loopAttrs), 0
	}

	excludedSubifs := nonDefaultNILoopbackSubifs(t, dut, loopbackIntfName)
	var candidateSubifs []uint32
	for _, idxVal := range gnmi.LookupAll(t, dut, gnmi.OC().Interface(loopbackIntfName).SubinterfaceAny().Index().State()) {
		idx, ok := idxVal.Val()
		// Skip unit 0 (already checked), kernel-internal subinterfaces (e.g. Junos lo0.16384),
		// and any subinterface assigned to a non-default / management network instance.
		if !ok || idx == 0 || idx >= 16384 || excludedSubifs[idx] {
			continue
		}
		candidateSubifs = append(candidateSubifs, idx)
	}
	sort.Slice(candidateSubifs, func(i, j int) bool { return candidateSubifs[i] < candidateSubifs[j] })

	var fallbackIdx uint32
	var fallbackV4 string
	for _, idx := range candidateSubifs {
		sub := gnmi.OC().Interface(loopbackIntfName).Subinterface(idx)
		v4 := firstValidLoopbackV4(gnmi.LookupAll(t, dut, sub.Ipv4().AddressAny().State()))
		if v4 == "" {
			continue
		}
		v6 := firstValidLoopbackV6(gnmi.LookupAll(t, dut, sub.Ipv6().AddressAny().State()))
		if v6 != "" {
			loopAttrs.IPv4 = v4
			loopAttrs.IPv6 = v6
			t.Logf("Reusing existing loopback %s.%d addresses IPv4=%s IPv6=%s", loopbackIntfName, idx, loopAttrs.IPv4, loopAttrs.IPv6)
			return loopbackIntfName, idx
		}
		if fallbackV4 == "" {
			fallbackIdx = idx
			fallbackV4 = v4
		}
	}
	if fallbackV4 != "" {
		loopAttrs.IPv4 = fallbackV4
		t.Logf("Reusing existing loopback %s.%d IPv4=%s", loopbackIntfName, fallbackIdx, loopAttrs.IPv4)
		return loopbackIntfName, fallbackIdx
	}

	return helpers.GetOrCreateLoopback(t, dut, 0, 0, loopAttrs), 0
}

// AwaitDefaultVRFIPv4Routes waits for each BGP-advertised prefix to appear in the
// default VRF AFT with a non-zero next-hop group and pauses briefly so hardware FIB
// programming settles after OTG StartProtocols / BGP session re-establishment.
func AwaitDefaultVRFIPv4Routes(t *testing.T, dut *ondatra.DUTDevice, prefixes []string) {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	for _, prefix := range prefixes {
		aft := gnmi.OC().NetworkInstance(defNI).Afts().Ipv4Entry(prefix)
		if _, ok := gnmi.Watch(t, dut, aft.State(), 20*time.Second, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			entry, present := val.Val()
			return present && entry.GetNextHopGroup() != 0
		}).Await(t); !ok {
			t.Logf("Route %s not yet reported with next-hop-group in %s AFT after wait; continuing", prefix, defNI)
		} else {
			t.Logf("Route %s installed in %s AFT", prefix, defNI)
		}
	}
	time.Sleep(5 * time.Second)
}
