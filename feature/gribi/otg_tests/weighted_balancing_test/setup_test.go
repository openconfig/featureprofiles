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
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"flag"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	netutil "github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

var (
	randomSrcIP = flag.Bool("random_src_ip", false,
		"Randomize source IP addresses of the generated traffic.")
	randomDstIP = flag.Bool("random_dst_ip", false,
		"Randomize destination IP address of the generated traffic.")
	randomSrcPort = flag.Bool("random_src_port", true,
		"Randomize source ports of the generated traffic.")
	randomDstPort = flag.Bool("random_dst_port", true,
		"Randomize destination ports of the generated traffic.")

	trafficPause = flag.Duration("traffic_pause", 0,
		"Amount of time to pause before sending traffic.")
	trafficDuration = flag.Duration("traffic_duration", 30*time.Second,
		"Duration for sending traffic.")
	trafficPPS = flag.Uint64("traffic_pps", 10000,
		"Packets per second for generated traffic.")
)

func init() {
	rand.Seed(time.Now().UnixNano())
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// Settings for configuring next hop group consisting of multiple next
// hops.  IxNetwork flow requires both source and destination networks
// be configured on the ATE.  It is not possible to send packets to
// the ether.
//
// The testbed consists of ate:port1 -> dut:port1 and dut:port{2-4} ->
// ate:port{2-4}.  The first pair is called the "source" pair, and the
// second the "destination" pairs.  The destination pairs form the
// "next hop group."
//
//   - Source (/30, untagged subinterface 0):
//     ate:port1 192.0.2.2/30 -> dut:port1 192.0.2.1/30
//   - Destination ports{2-4} (802.1Q VLAN subinterfaces, /30 each, hosting
//     7 distinct next-hop IPs and MACs across 3 physical egress ports):
//   - dut:port2.10 (VLAN 10) 192.0.2.5/30  -> ate:port2     192.0.2.6/30
//   - dut:port2.11 (VLAN 11) 192.0.2.9/30  -> ate:port2_nh2 192.0.2.10/30
//   - dut:port2.12 (VLAN 12) 192.0.2.13/30 -> ate:port2_nh3 192.0.2.14/30
//   - dut:port3.20 (VLAN 20) 192.0.2.17/30 -> ate:port3     192.0.2.18/30
//   - dut:port3.21 (VLAN 21) 192.0.2.21/30 -> ate:port3_nh2 192.0.2.22/30
//   - dut:port4.30 (VLAN 30) 192.0.2.25/30 -> ate:port4     192.0.2.26/30
//   - dut:port4.31 (VLAN 31) 192.0.2.29/30 -> ate:port4_nh2 192.0.2.30/30
//
// A traffic flow from a source network is configured to be sent from
// ate:port1, with a destination network expected to be received at
// ate:port{2-4}.
//
//   - Source network: 198.51.100.0/24 (TEST-NET-2)
//   - Destination network: 203.0.113.0/24 (TEST-NET-3)
//
// The DUT is configured via gRIBI to route TEST-NET-2 to TEST-NET-3
// via the next hop group configured in the topology.
const (
	plen = 30

	ateSrcPort       = "ate:port1"
	ateSrcPortMac    = "02:00:01:01:01:01"
	ateSrcNetName    = "srcnet"
	ateSrcNet        = "198.51.100.0"
	ateSrcNetCIDR    = "198.51.100.0/24"
	ateSrcNetFirstIP = "198.51.100.1"
	ateSrcNetCount   = 250

	ateDstFirstPort  = "ate:port2"
	ateDstNetName    = "dstnet"
	ateDstNet        = "203.0.113.0"
	ateDstNetCIDR    = "203.0.113.0/24"
	ateDstNetFirstIP = "203.0.113.1"
	ateDstNetCount   = 250

	flowName            = "flow"
	dstMACTagName       = "dstMAC"
	dstMACTagOffset     = 40
	dstMACTagLength     = 8
	egressMetricTimeout = 30 * time.Second

	nhgIndex       = 42
	ethernetCsmacd = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
)

type subifConfig struct {
	ateDevID string // OTG device name (e.g. "ate:port2", "ate:port2_nh2")
	index    uint32 // OC subinterface index (0 for untagged ingress port1)
	vlanID   uint16 // 0 for untagged ingress port1; 802.1Q VLAN ID on egress ports
	dutIP    string
	ateIP    string
}

var (
	// portSubifs defines the L3 subinterface layout per physical port so 7
	// distinct /30 next-hop subnets can be exercised on a 4-link testbed.
	portSubifs = map[string][]subifConfig{
		"port1": {
			{ateDevID: "ate:port1", index: 0, vlanID: 0, dutIP: "192.0.2.1", ateIP: "192.0.2.2"},
		},
		"port2": {
			{ateDevID: "ate:port2", index: 10, vlanID: 10, dutIP: "192.0.2.5", ateIP: "192.0.2.6"},
			{ateDevID: "ate:port2_nh2", index: 11, vlanID: 11, dutIP: "192.0.2.9", ateIP: "192.0.2.10"},
			{ateDevID: "ate:port2_nh3", index: 12, vlanID: 12, dutIP: "192.0.2.13", ateIP: "192.0.2.14"},
		},
		"port3": {
			{ateDevID: "ate:port3", index: 20, vlanID: 20, dutIP: "192.0.2.17", ateIP: "192.0.2.18"},
			{ateDevID: "ate:port3_nh2", index: 21, vlanID: 21, dutIP: "192.0.2.21", ateIP: "192.0.2.22"},
		},
		"port4": {
			{ateDevID: "ate:port4", index: 30, vlanID: 30, dutIP: "192.0.2.25", ateIP: "192.0.2.26"},
			{ateDevID: "ate:port4_nh2", index: 31, vlanID: 31, dutIP: "192.0.2.29", ateIP: "192.0.2.30"},
		},
	}

	portsIPv4 = map[string]string{
		"dut:port1": "192.0.2.1",
		"ate:port1": "192.0.2.2",

		"ate:port2":     "192.0.2.6",
		"ate:port2_nh2": "192.0.2.10",
		"ate:port2_nh3": "192.0.2.14",

		"ate:port3":     "192.0.2.18",
		"ate:port3_nh2": "192.0.2.22",

		"ate:port4":     "192.0.2.26",
		"ate:port4_nh2": "192.0.2.30",
	}
)

// physicalATEPort maps a next-hop endpoint name (e.g. "ate:port2_nh2") to its
// underlying physical ATE port key (e.g. "ate:port2").
func physicalATEPort(nhPort string) string {
	return strings.SplitN(nhPort, "_", 2)[0]
}

// nextHop describes the next hop configuration of a given test case.
type nextHop struct {
	Port string // port name in the portsIPv4 map.

	// gRIBI weight set for the next hop.  If 0, defaults to 1. See:
	// https://github.com/openconfig/autobahn/issues/10
	Weight uint64

	Want float64 // expected traffic distribution (approximate).
}

// dutInterface builds a DUT interface ygot struct for a given port
// according to portSubifs.  Returns nil if the port has no subinterface
// mapping.
func dutInterface(p *ondatra.Port, dut *ondatra.DUTDevice) *oc.Interface {
	subifs, ok := portSubifs[p.ID()]
	if !ok {
		return nil
	}
	i := &oc.Interface{
		Name:        ygot.String(p.Name()),
		Description: ygot.String(p.String()),
		Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
	}
	if deviations.InterfaceEnabled(dut) {
		i.Enabled = ygot.Bool(true)
	}

	hasTaggedSubifs := false
	for _, sub := range subifs {
		if sub.vlanID != 0 {
			hasTaggedSubifs = true
			break
		}
	}
	if hasTaggedSubifs && deviations.RequireRoutedSubinterface0(dut) {
		s0 := i.GetOrCreateSubinterface(0)
		s0.GetOrCreateIpv4().Enabled = ygot.Bool(true)
	}

	for _, sub := range subifs {
		s := i.GetOrCreateSubinterface(sub.index)
		if sub.vlanID != 0 {
			if deviations.InterfaceEnabled(dut) {
				s.Enabled = ygot.Bool(true)
			}
			if deviations.DeprecatedVlanID(dut) {
				s.GetOrCreateVlan().VlanId = oc.UnionUint16(sub.vlanID)
			} else {
				s.GetOrCreateVlan().GetOrCreateMatch().GetOrCreateSingleTagged().VlanId = ygot.Uint16(sub.vlanID)
			}
		}
		s4 := s.GetOrCreateIpv4()
		if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
			s4.Enabled = ygot.Bool(true)
		}
		a := s4.GetOrCreateAddress(sub.dutIP)
		a.PrefixLength = ygot.Uint8(plen)
	}
	return i
}

// configuredPorts returns only the ports that have an entry in portSubifs.
// This allows the 4-link test to run on testbeds that reserve more than 4 links.
func configuredPorts(ports []*ondatra.Port) []*ondatra.Port {
	var filtered []*ondatra.Port
	for _, p := range ports {
		if _, ok := portSubifs[p.ID()]; ok {
			filtered = append(filtered, p)
		}
	}
	return filtered
}

// configureDUT configures all the interfaces on the DUT.
func configureDUT(t testing.TB, dut *ondatra.DUTDevice) {
	dc := gnmi.OC()
	dutPorts := configuredPorts(dut.Ports())
	if len(dutPorts) < 4 {
		t.Fatalf("Expected at least 4 configured DUT ports, got %d", len(dutPorts))
	}
	for _, dp := range dutPorts {
		if i := dutInterface(dp, dut); i != nil {
			if dp.PMD() == ondatra.PMD100GBASEFR {
				e := i.GetOrCreateEthernet()
				if deviations.FrBreakoutFix(dut) {
					e.AutoNegotiate = ygot.Bool(false)
					e.DuplexMode = oc.Ethernet_DuplexMode_FULL
					e.PortSpeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
				}
			}
			gnmi.Replace(t, dut, dc.Interface(dp.Name()).Config(), i)
		} else {
			t.Fatalf("No address found for port %v", dp)
		}
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, dp := range dutPorts {
			for _, sub := range portSubifs[dp.ID()] {
				fptest.AssignToNetworkInstance(t, dut, dp.Name(), deviations.DefaultNetworkInstance(dut), sub.index)
			}
		}
	}
	if deviations.ExplicitPortSpeed(dut) {
		for _, dp := range dutPorts {
			fptest.SetPortSpeed(t, dp)
		}
	}
}

// configureATE configures the topology of the ATE.
func configureATE(t testing.TB, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	config := gosnappi.NewConfig()
	pmd100GFRPorts := []string{}
	macOffset := 0
	atePorts := sortPorts(ate.Ports())
	if len(atePorts) < 4 {
		t.Fatalf("Expected at least 4 configured ATE ports, got %d", len(atePorts))
	}
	for _, ap := range atePorts {
		if ap.PMD() == ondatra.PMD100GBASEFR {
			pmd100GFRPorts = append(pmd100GFRPorts, ap.ID())
		}
		config.Ports().Add().SetName(ap.ID())
		for _, sub := range portSubifs[ap.ID()] {
			dev := config.Devices().Add().SetName(sub.ateDevID)
			macAddress, err := incrementMAC(ateSrcPortMac, macOffset)
			if err != nil {
				t.Fatalf("Failed to generate MAC address for %s: %v", sub.ateDevID, err)
			}
			macOffset++
			eth := dev.Ethernets().Add().SetName(sub.ateDevID + ".Eth").SetMac(macAddress)
			eth.Connection().SetPortName(ap.ID())
			if sub.vlanID != 0 {
				eth.Vlans().Add().SetName(sub.ateDevID + ".Vlan").SetId(uint32(sub.vlanID))
			}
			eth.Ipv4Addresses().Add().SetName(dev.Name() + ".IPv4").
				SetAddress(sub.ateIP).SetGateway(sub.dutIP).
				SetPrefix(uint32(plen))
		}
	}
	// Disable FEC for 100G-FR ports because Novus does not support it.
	if len(pmd100GFRPorts) > 0 {
		l1Settings := config.Layer1().Add().SetName("L1").SetPortNames(pmd100GFRPorts)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		autoNegotiate := l1Settings.AutoNegotiation()
		autoNegotiate.SetRsFec(false)
	}
	ate.OTG().PushConfig(t, config)
	return config
}

// awaitTimeout calls a fluent client Await, adding a timeout to the context.
func awaitTimeout(ctx context.Context, c *fluent.GRIBIClient, t testing.TB, timeout time.Duration) error {
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

// buildNextHops converts the nextHop specification to gRIBI entries
// and wanted OpResult.  The entries are part of the Modify request,
// and the Modify response is verified against the wants.
func buildNextHops(t testing.TB, dut *ondatra.DUTDevice, nexthops []nextHop, scale uint64) (ents []fluent.GRIBIEntry, wants []*client.OpResult) {
	nhgent := fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
		WithID(nhgIndex)
	nhgwant := fluent.OperationResult().
		WithOperationID(uint64(len(nexthops) + 1)).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.InstalledInRIB).
		WithNextHopGroupOperation(nhgIndex).
		AsResult()

	for i, nh := range nexthops {
		index := uint64(i + 1)
		nhip := portsIPv4[nh.Port]
		t.Logf("Installing gRIBI next hop entry %d to %s (%s) of weight %d",
			index, nhip, nh.Port, nh.Weight*scale)

		ent := fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(index).WithIPAddress(nhip)
		ents = append(ents, ent)

		nhgent.AddNextHop(index, nh.Weight*scale)

		want := fluent.OperationResult().
			WithOperationID(index).
			WithOperationType(constants.Add).
			WithProgrammingResult(fluent.InstalledInRIB).
			WithNextHopOperation(index).
			AsResult()
		wants = append(wants, want)
	}

	ipv4ent := fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
		WithPrefix(ateDstNetCIDR).WithNextHopGroup(42)
	ipv4want := fluent.OperationResult().
		WithOperationID(uint64(len(nexthops) + 2)).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.InstalledInRIB).
		WithIPv4Operation(ateDstNetCIDR).
		AsResult()

	// OperationID must be i+1 where i is the position in the slice, but
	// gRIBI index doesn't have to be like that, only done so for the
	// sake of simplicity.
	ents = append(ents, nhgent, ipv4ent)
	wants = append(wants, nhgwant, ipv4want)
	return ents, wants
}

// sortPorts filters to configured ports and sorts them by the testbed port ID.
func sortPorts(ports []*ondatra.Port) []*ondatra.Port {
	filtered := configuredPorts(ports)
	sort.SliceStable(filtered, func(i, j int) bool {
		return filtered[i].ID() < filtered[j].ID()
	})
	return filtered
}

// egressPortIDs returns the sorted ATE egress port IDs (excluding ateSrcPort).
func egressPortIDs(atePorts []*ondatra.Port) []string {
	var rxPorts []string
	for _, ap := range atePorts {
		if "ate:"+ap.ID() == ateSrcPort {
			continue
		}
		rxPorts = append(rxPorts, ap.ID())
	}
	return rxPorts
}

// deviceMACLastByte maps each configured OTG device name (e.g. "ate:port2_nh2")
// to the last byte (bits 40..47) of its Ethernet MAC address.
func deviceMACLastByte(t testing.TB, config gosnappi.Config) map[string]uint64 {
	t.Helper()
	macByDev := make(map[string]uint64)
	for _, dev := range config.Devices().Items() {
		eths := dev.Ethernets().Items()
		if len(eths) == 0 {
			continue
		}
		hwAddr, err := net.ParseMAC(eths[0].Mac())
		if err != nil || len(hwAddr) != 6 {
			t.Fatalf("Invalid MAC %q for device %s: %v", eths[0].Mac(), dev.Name(), err)
		}
		macByDev[dev.Name()] = uint64(hwAddr[5])
	}
	return macByDev
}

// parseTaggedMACByte extracts the numeric value of the dstMACTagName tag
// from a Flow_TaggedMetric.
func parseTaggedMACByte(tm *otgtelemetry.Flow_TaggedMetric) (uint64, bool, error) {
	for _, tag := range tm.Tags {
		if tag.GetTagName() != dstMACTagName {
			continue
		}
		v := tag.GetTagValue()
		if v == nil {
			return 0, false, fmt.Errorf("egress tracking metric %q has nil tag value for %s", tm.GetNameValuePairs(), dstMACTagName)
		}
		if hexStr := v.GetValueAsHex(); hexStr != "" {
			val, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(hexStr), "0x"), 16, 64)
			if err != nil {
				return 0, false, fmt.Errorf("invalid hex value %q for tag %s: %v", hexStr, dstMACTagName, err)
			}
			return val, true, nil
		}
		if v.ValueAsCounter64 != nil {
			return v.GetValueAsCounter64(), true, nil
		}
		return 0, false, fmt.Errorf("egress tracking metric %q has unsupported tag value for %s", tm.GetNameValuePairs(), dstMACTagName)
	}
	return 0, false, nil
}

// collectTaggedDstMACPkts waits for the flow's egress-tracked metrics to settle
// after traffic stops and returns a map of destination MAC last-byte -> RX packets
// along with the total tracked RX packets across all tags.
func collectTaggedDstMACPkts(t *testing.T, ate *ondatra.ATEDevice) (map[uint64]uint64, uint64) {
	t.Helper()
	val, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flowName).State(), egressMetricTimeout, func(v *ygnmi.Value[*otgtelemetry.Flow]) bool {
		f, present := v.Val()
		if !present {
			return false
		}
		c := f.GetCounters()
		if f.GetTransmit() || c.GetOutPkts() == 0 || c.GetInPkts() == 0 {
			return false
		}
		var taggedSum uint64
		for _, tm := range f.TaggedMetric {
			taggedSum += tm.GetCounters().GetInPkts()
		}
		return taggedSum >= c.GetInPkts() && c.GetInPkts()*100 >= c.GetOutPkts()*99
	}).Await(t)
	f, present := val.Val()
	if !present {
		f = gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).State())
	}
	c := f.GetCounters()
	t.Logf("Flow %s counters: outPkts=%d, inPkts=%d, taggedMetricCount=%d",
		flowName, c.GetOutPkts(), c.GetInPkts(), len(f.TaggedMetric))

	pktsByMAC := make(map[uint64]uint64)
	var total uint64
	for _, tm := range f.TaggedMetric {
		macByte, found, err := parseTaggedMACByte(tm)
		if err != nil {
			t.Errorf("Failed to parse tagged metric: %v", err)
			continue
		}
		if !found {
			continue
		}
		pkts := tm.GetCounters().GetInPkts()
		pktsByMAC[macByte] += pkts
		total += pkts
	}
	if !ok {
		t.Fatalf("Flow %s tagged metrics did not settle within %v: outPkts=%d, inPkts=%d, taggedPkts=%d (want taggedPkts >= inPkts and inPkts >= 99%% of outPkts)",
			flowName, egressMetricTimeout, c.GetOutPkts(), c.GetInPkts(), total)
	}
	return pktsByMAC, total
}

func createTraffic(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, trackDstMAC bool) {
	re, _ := regexp.Compile(".+:([a-zA-Z0-9]+)")
	srcPortID := re.FindStringSubmatch(ateSrcPort)[1]
	dutString := "dut:" + srcPortID
	gwIp := portsIPv4[dutString]
	dstMac := gnmi.Get(t, ate.OTG(), gnmi.OTG().Interface(ateSrcPort+".Eth").Ipv4Neighbor(gwIp).LinkLayerAddress().State())
	config.Flows().Clear().Items()
	flow := config.Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	txRx := flow.TxRx().Port().SetTxName(srcPortID)
	if trackDstMAC {
		txRx.SetRxNames(egressPortIDs(sortPorts(ate.Ports())))
	}
	eth := flow.Packet().Add().Ethernet()
	eth.Src().SetValue(ateSrcPortMac)
	eth.Dst().SetValue(dstMac)
	ipv4 := flow.Packet().Add().Ipv4()
	if *randomSrcIP {
		ipv4.Src().SetValues(generateRandomIPList(t, ateSrcNetFirstIP+"/32", ateSrcNetCount))
	} else {
		ipv4.Src().Increment().SetStart(ateSrcNetFirstIP).SetCount(uint32(ateSrcNetCount))
	}
	if *randomDstIP {
		ipv4.Dst().SetValues(generateRandomIPList(t, ateDstNetFirstIP+"/32", ateDstNetCount))
	} else {
		ipv4.Dst().Increment().SetStart(ateDstNetFirstIP).SetCount(uint32(ateDstNetCount))
	}
	tcp := flow.Packet().Add().Tcp()
	if *randomSrcPort {
		tcp.SrcPort().SetValues((generateRandomPortList(65534)))
	} else {
		tcp.SrcPort().Increment().SetStart(1).SetCount(65534)
	}
	if *randomDstPort {
		tcp.DstPort().SetValues(generateRandomPortList(65534))
	} else {
		tcp.DstPort().Increment().SetStart(1).SetCount(65534)
	}

	flow.Size().SetFixed(200)
	flow.Rate().SetPps(*trafficPPS)
	if trackDstMAC {
		ethEgress := flow.EgressPacket().Add().Ethernet()
		ethTag := ethEgress.Dst().MetricTags().Add()
		ethTag.SetName(dstMACTagName).SetOffset(dstMACTagOffset).SetLength(dstMACTagLength)
	}
	ate.OTG().PushConfig(t, config)
	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), config, "IPv4")
}

func runTraffic(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config) (atePorts []*ondatra.Port, inPkts []uint64, outPkts []uint64) {
	if *trafficPause != 0 {
		t.Logf("Pausing before traffic at %v for %v", time.Now(), *trafficPause)
		time.Sleep(*trafficPause)
		t.Logf("Pausing ended at %v", time.Now())
	}

	ate.OTG().StartTraffic(t)
	t.Logf("Traffic starting at %v for %v", time.Now(), *trafficDuration)
	time.Sleep(*trafficDuration)
	t.Logf("Traffic stopping at %v", time.Now())
	ate.OTG().StopTraffic(t)

	atePorts = sortPorts(ate.Ports())
	inPkts = make([]uint64, len(atePorts))
	outPkts = make([]uint64, len(atePorts))

	otgutils.LogPortMetrics(t, ate.OTG(), config)
	for i, ap := range atePorts {
		for _, p := range config.Ports().Items() {
			portMetrics := gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(p.Name()).State())
			if ap.ID() == p.Name() {
				inPkts[i] = portMetrics.GetCounters().GetInFrames()
				outPkts[i] = portMetrics.GetCounters().GetOutFrames()
				continue
			}
		}
	}
	return atePorts, inPkts, outPkts
}

// generateTraffic generates traffic from ateSrcNetCIDR to
// ateDstNetCIDR, then returns the atePorts, the per-port received/sent packet
// counts (inPkts/outPkts), and—when trackDstMAC is true—the per-destination-MAC
// egress-tracked packet counts (pktsByMAC/taggedTotal).
func generateTraffic(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, trackDstMAC bool) (atePorts []*ondatra.Port, inPkts []uint64, outPkts []uint64, pktsByMAC map[uint64]uint64, taggedTotal uint64) {
	createTraffic(t, ate, config, trackDstMAC)
	atePorts, inPkts, outPkts = runTraffic(t, ate, config)
	if trackDstMAC {
		pktsByMAC, taggedTotal = collectTaggedDstMACPkts(t, ate)
	}
	return atePorts, inPkts, outPkts, pktsByMAC, taggedTotal
}

// normalize normalizes the input values so that the output values sum
// to 1.0 but reflect the proportions of the input.  For example,
// input [1, 2, 3, 4] is normalized to [0.1, 0.2, 0.3, 0.4].
func normalize(xs []uint64) (ys []float64, sum uint64) {
	for _, x := range xs {
		sum += x
	}
	ys = make([]float64, len(xs))
	if sum == 0 {
		return ys, 0
	}
	for i, x := range xs {
		ys[i] = float64(x) / float64(sum)
	}
	return ys, sum
}

// generates a list of random tcp ports values
func generateRandomPortList(count uint) []uint32 {
	a := make([]uint32, count)
	for index := range a {
		a[index] = uint32(rand.Intn(65535) + 1)
	}
	return a
}

// portWants converts the nextHop wanted weights to per-port wanted
// weights listed in the same order as atePorts.
func portWants(nexthops []nextHop, atePorts []*ondatra.Port) []float64 {
	indexOfPort := make(map[string]int)
	for i, ap := range atePorts {
		indexOfPort["ate:"+ap.ID()] = i
	}

	weights := make([]float64, len(atePorts))
	for _, nh := range nexthops {
		if i, ok := indexOfPort[physicalATEPort(nh.Port)]; ok {
			weights[i] += nh.Want
		}
	}

	return weights
}

func debugGRIBI(t testing.TB, dut *ondatra.DUTDevice) {
	// Debugging through OpenConfig.
	aftsPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	if q, present := gnmi.Lookup(t, dut, aftsPath.State()).Val(); present {
		fptest.LogQuery(t, "Afts", aftsPath.State(), q)
	} else {
		t.Log("afts value not present")
	}
}

// incrementMAC increments the MAC by i. Returns error if the mac cannot be parsed or overflows the mac address space
func incrementMAC(mac string, i int) (string, error) {
	macAddr, err := net.ParseMAC(mac)
	if err != nil {
		return "", err
	}
	convMac := binary.BigEndian.Uint64(append([]byte{0, 0}, macAddr...))
	convMac = convMac + uint64(i)
	buf := new(bytes.Buffer)
	err = binary.Write(buf, binary.BigEndian, convMac)
	if err != nil {
		return "", err
	}
	newMac := net.HardwareAddr(buf.Bytes()[2:8])
	return newMac.String(), nil
}

func generateRandomIPList(t testing.TB, cidr string, count int) []string {
	t.Helper()
	gotNets := make([]string, 0)
	for net := range netutil.GenCIDRs(t, cidr, count) {
		gotNets = append(gotNets, strings.ReplaceAll(net, "/32", ""))
	}

	// Make a copy of the input slice to avoid modifying the original
	randomized := make([]string, len(gotNets))
	copy(randomized, gotNets)

	// Shuffle the slice of elements
	for i := len(randomized) - 1; i > 0; i-- {
		j := rand.Intn(i + 1)
		randomized[i], randomized[j] = randomized[j], randomized[i]
	}

	return randomized

}
