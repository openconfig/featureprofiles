// Copyright 2026 Google LLC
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

package bgpdrainpolicy_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcap"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/iputil"
	otgconfighelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/netinstbgp"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	routeCount        = 10000
	routeV4Start      = "198.18.0.0"
	routeV6Start      = "2001:db8:1::1"
	routeV4Prefix     = 32
	routeV6Prefix     = 128
	importPolicyName  = "ALLOW_IMPORT"
	exportPolicyName  = "ALLOW_EXPORT"
	denyAllPolicy     = "DENY_ALL"
	v4FlowName        = "drain-v4"
	v6FlowName        = "drain-v6"
	trafficFrameSize  = 512
	trafficPPS        = uint64(1000)
	trafficTimeout    = 2 * time.Minute
	lossTolerancePct  = 0.01
	bgpPort           = 179
	nonExistentPolicy = "NON_EXISTENT_POLICY"
	queryWaitTime     = 60 * time.Second
	bgpHeaderLen      = 19
	bgpMinUpdateLen   = 23
	bgpMsgTypeUpdate  = 2
	bgpAttrMPUnreach  = 15
	afiIPv4           = 1
	afiIPv6           = 2
	safiUnicast       = 1
)

var bgpMarker = bytes.Repeat([]byte{0xff}, 16)

type routingPolicy struct {
	policyName string
	action     oc.E_RoutingPolicy_PolicyResultType
	statement  string
}

// otgPeerCounters is a snapshot of the BGP route counters of the ATE port2 peers.
type otgPeerCounters struct {
	v4InRoutes, v4Withdraws, v6InRoutes, v6Withdraws uint64
}

func bgpPath(dut *ondatra.DUTDevice) *netinstbgp.NetworkInstance_Protocol_BgpPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
}

func configureRoutingPolicy(t *testing.T, dut *ondatra.DUTDevice, params routingPolicy) {
	t.Helper()
	root := &oc.Root{}
	rp := root.GetOrCreateRoutingPolicy()
	pd := rp.GetOrCreatePolicyDefinition(params.policyName)
	stmt, err := pd.AppendNewStatement(params.statement)
	if err != nil {
		t.Fatalf("AppendNewStatement() failed: %v", err)
	}
	stmt.GetOrCreateActions().PolicyResult = params.action
	gnmi.Update(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)
	t.Cleanup(func() {
		gnmi.Delete(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(params.policyName).Config())
	})
}

func configureBaseBGPPolicies(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	configureRoutingPolicy(t, dut, routingPolicy{
		policyName: importPolicyName,
		statement:  "allow-import-statement",
		action:     oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE,
	})
	configureRoutingPolicy(t, dut, routingPolicy{
		policyName: exportPolicyName,
		statement:  "allow-export-statement",
		action:     oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE,
	})
}

func configureDUTBGP(t *testing.T, as uint32, routerID string, nbrs []*cfgplugins.BgpNeighbor, dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol {
	t.Helper()
	d := &oc.Root{}
	ni1 := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	niProto := ni1.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut))
	bgp := niProto.GetOrCreateBgp()

	globalOpts := []cfgplugins.GlobalOption{
		cfgplugins.WithAS(as),
		cfgplugins.WithRouterID(routerID),
		cfgplugins.WithGlobalAfiSafiEnabled(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, true),
		cfgplugins.WithGlobalAfiSafiEnabled(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, true),
	}
	cfgplugins.ConfigureGlobal(bgp, dut, globalOpts...)

	for _, pg := range []struct {
		name   string
		peerAS uint32
	}{
		{name: cfgplugins.BGPPeerGroup1, peerAS: cfgplugins.AteAS1},
		{name: cfgplugins.BGPPeerGroup2, peerAS: cfgplugins.AteAS2},
	} {
		peerGroup := bgp.GetOrCreatePeerGroup(pg.name)
		pgOpts := []cfgplugins.PeerGroupOption{
			cfgplugins.WithPeerAS(pg.peerAS),
			cfgplugins.WithPGDescription(pg.name),
		}
		for _, afiSafi := range []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST} {
			pgOpts = append(pgOpts, cfgplugins.WithPGAfiSafiEnabled(afiSafi, true, false))
		}
		cfgplugins.ConfigurePeerGroup(peerGroup, dut, pgOpts...)
	}

	for _, nbr := range nbrs {
		bgpNbr := bgp.GetOrCreateNeighbor(nbr.Neighborip)
		peerOpts := []cfgplugins.PeerOption{
			cfgplugins.WithPeerGroup(nbr.PeerGrp, nbr.PeerAS, "", "", false),
			cfgplugins.WithPeerAfiSafiEnabled(nbr.IsV4, importPolicyName, exportPolicyName, false),
			cfgplugins.ApplyPeerPerAfiSafiRoutingPolicy(nbr.IsV4, importPolicyName, exportPolicyName, false),
		}
		cfgplugins.ConfigurePeer(bgpNbr, dut, peerOpts...)
	}
	return niProto
}

func addPeers(dev gosnappi.Device, port *attrs.Attributes, as uint32, routes bool) {
	eth := dev.Ethernets().Items()[0]
	ip4, ip6 := eth.Ipv4Addresses().Items()[0], eth.Ipv6Addresses().Items()[0]

	v4 := otgconfighelpers.AddBGPV4Peer(dev, ip4.Name(),
		otgconfighelpers.WithBGPName(port.Name+".BGP4.peer"),
		otgconfighelpers.WithBGPPeerAddress(ip4.Gateway()),
		otgconfighelpers.WithBGPASNumber(as),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithBGPRouterID(port.IPv4),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV4Pfx(true))
	v6 := otgconfighelpers.AddBGPV6Peer(dev, ip6.Name(),
		otgconfighelpers.WithBGPName(port.Name+".BGP6.peer"),
		otgconfighelpers.WithBGPPeerAddress(ip6.Gateway()),
		otgconfighelpers.WithBGPASNumber(as),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV6Pfx(true))

	if routes {
		otgconfighelpers.AddBGPV4Routes(v4, port.Name+".BGP4.peer.route",
			[]string{fmt.Sprintf("%s/%d", routeV4Start, routeV4Prefix)},
			otgconfighelpers.WithBGPRouteAddressCount(routeCount))
		otgconfighelpers.AddBGPV6Routes(v6, port.Name+".BGP6.peer.route",
			[]string{fmt.Sprintf("%s/%d", routeV6Start, routeV6Prefix)},
			otgconfighelpers.WithBGPRouteAddressCount(routeCount))
	}
}

func configureOTG(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	// Sort a copy so the order of the ATE topology devices is left untouched.
	devices := slices.Clone(bs.ATETop.Devices().Items())
	sort.Slice(devices, func(i, j int) bool { return devices[i].Name() < devices[j].Name() })

	dev1 := devices[0]
	dev2 := devices[1]

	addPeers(dev1, bs.ATEPorts[0], cfgplugins.AteAS1, true)
	addPeers(dev2, bs.ATEPorts[1], cfgplugins.AteAS2, false)

	ip2v4 := dev2.Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	ip2v6 := dev2.Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	eth2 := dev2.Ethernets().Items()[0]

	flow4 := bs.ATETop.Flows().Add().SetName(v4FlowName)
	flow4.Metrics().SetEnable(true)
	flow4.TxRx().Device().SetTxNames([]string{ip2v4.Name()}).SetRxNames([]string{bs.ATEPorts[0].Name + ".BGP4.peer.route"})
	flow4.Duration().Continuous()
	flow4.Rate().SetPps(trafficPPS)
	flow4.Size().SetFixed(trafficFrameSize)
	e4 := flow4.Packet().Add().Ethernet()
	e4.Src().SetValue(eth2.Mac())
	v4 := flow4.Packet().Add().Ipv4()
	v4.Src().SetValue(ip2v4.Address())
	v4.Dst().Increment().SetStart(routeV4Start).SetCount(routeCount)

	flow6 := bs.ATETop.Flows().Add().SetName(v6FlowName)
	flow6.Metrics().SetEnable(true)
	flow6.TxRx().Device().SetTxNames([]string{ip2v6.Name()}).SetRxNames([]string{bs.ATEPorts[0].Name + ".BGP6.peer.route"})
	flow6.Duration().Continuous()
	flow6.Rate().SetPps(trafficPPS)
	flow6.Size().SetFixed(trafficFrameSize)
	e6 := flow6.Packet().Add().Ethernet()
	e6.Src().SetValue(eth2.Mac())
	v6 := flow6.Packet().Add().Ipv6()
	v6.Src().SetValue(ip2v6.Address())
	v6.Dst().Increment().SetStart(routeV6Start).SetCount(routeCount)
}

func verifyPrefixes(t *testing.T, dut *ondatra.DUTDevice, nbr string, afi oc.E_BgpTypes_AFI_SAFI_TYPE, prefixCount uint32, verifyPrefixesSent bool, verifyPrefixesReceived bool) {
	t.Helper()
	afiPath := bgpPath(dut).Neighbor(nbr).AfiSafi(afi).Prefixes()
	if verifyPrefixesSent {
		if _, ok := gnmi.Watch(t, dut, afiPath.Sent().State(), queryWaitTime, func(val *ygnmi.Value[uint32]) bool {
			v, present := val.Val()
			if present && v == prefixCount {
				t.Logf("peer %s: prefixes sent as expected, got: %d", nbr, v)
				return true
			}
			return false
		}).Await(t); !ok {
			t.Errorf("prefixes sent error: timeout waiting for %d prefixes on neighbor %s", prefixCount, nbr)
		}
	}
	if verifyPrefixesReceived {
		if _, ok := gnmi.Watch(t, dut, afiPath.Received().State(), queryWaitTime, func(val *ygnmi.Value[uint32]) bool {
			v, present := val.Val()
			if present && v == prefixCount {
				t.Logf("peer %s: prefixes received as expected, got: %d", nbr, v)
				return true
			}
			return false
		}).Await(t); !ok {
			t.Errorf("prefixes received error: timeout waiting for %d prefixes on neighbor %s", prefixCount, nbr)
		}
	}
}

func exportPolicyPath(dut *ondatra.DUTDevice, nbr string, afi oc.E_BgpTypes_AFI_SAFI_TYPE) ygnmi.ConfigQuery[[]string] {
	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		return bgpPath(dut).Neighbor(nbr).ApplyPolicy().ExportPolicy().Config()
	}
	return bgpPath(dut).Neighbor(nbr).AfiSafi(afi).ApplyPolicy().ExportPolicy().Config()
}

func applyExportPolicy(t *testing.T, dut *ondatra.DUTDevice, nbr string, afi oc.E_BgpTypes_AFI_SAFI_TYPE, policy string) {
	t.Helper()
	gnmi.Replace(t, dut, exportPolicyPath(dut, nbr, afi), []string{policy})
}

func deleteExportPolicy(t *testing.T, dut *ondatra.DUTDevice, nbr string, afi oc.E_BgpTypes_AFI_SAFI_TYPE, policy string) {
	t.Helper()
	gnmi.Delete(t, dut, exportPolicyPath(dut, nbr, afi))
}

func awaitDUTAFTPrefixes(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	lastV4 := iputil.NextIPMultiSteps(net.ParseIP(routeV4Start), routeCount-1).String()
	lastV6 := iputil.NextIPMultiSteps(net.ParseIP(routeV6Start), routeCount-1).String()
	for _, p := range []string{
		fmt.Sprintf("%s/%d", routeV4Start, routeV4Prefix),
		fmt.Sprintf("%s/%d", lastV4, routeV4Prefix),
	} {
		if _, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(p).State(), trafficTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			e, present := v.Val()
			return present && e.GetPrefix() == p
		}).Await(t); !ok {
			t.Errorf("IPv4 AFT entry %s not installed on DUT within %v", p, trafficTimeout)
		}
	}
	for _, p := range []string{
		fmt.Sprintf("%s/%d", routeV6Start, routeV6Prefix),
		fmt.Sprintf("%s/%d", lastV6, routeV6Prefix),
	} {
		if _, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(p).State(), trafficTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			e, present := v.Val()
			return present && e.GetPrefix() == p
		}).Await(t); !ok {
			t.Errorf("IPv6 AFT entry %s not installed on DUT within %v", p, trafficTimeout)
		}
	}
	t.Log("first and last advertised IPv4 and IPv6 prefixes are installed in the DUT AFT")
}

func startTrafficAndWait(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) {
	t.Helper()
	otg := ate.OTG()
	before := make(map[string]uint64)
	for _, flow := range top.Flows().Items() {
		if v, ok := gnmi.Lookup(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State()).Val(); ok {
			before[flow.Name()] = v
		}
	}
	otg.StartTraffic(t)
	for _, flow := range top.Flows().Items() {
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State(), time.Minute, func(v *ygnmi.Value[uint64]) bool {
			got, present := v.Val()
			return present && got > 0 && got != before[flow.Name()]
		}).Await(t); !ok {
			t.Fatalf("flow %q did not start transmitting", flow.Name())
		}
	}
}

// flowLossPct returns the loss percentage for c, or 0 if nothing was sent.
func flowLossPct(c *otgtelemetry.Flow_Counters) float64 {
	tx := float64(c.GetOutPkts())
	if tx == 0 {
		return 0
	}
	return (tx - float64(c.GetInPkts())) * 100 / tx
}

func verifyTrafficNoLoss(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) {
	t.Helper()
	otg := ate.OTG()
	for _, flow := range top.Flows().Items() {
		want := gnmi.Get(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State()) + routeCount
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State(), trafficTimeout, func(v *ygnmi.Value[uint64]) bool {
			got, present := v.Val()
			return present && got >= want
		}).Await(t); !ok {
			t.Errorf("flow %q did not transmit %d packets within %v; is traffic running?", flow.Name(), routeCount, trafficTimeout)
		}
	}

	otg.StopTraffic(t)
	for _, flow := range top.Flows().Items() {
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow.Name()).Transmit().State(), time.Minute, func(v *ygnmi.Value[bool]) bool {
			transmitting, present := v.Val()
			return present && !transmitting
		}).Await(t); !ok {
			t.Errorf("flow %q did not stop transmitting", flow.Name())
		}
	}
	for _, flow := range top.Flows().Items() {
		val, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().State(), time.Minute, func(v *ygnmi.Value[*otgtelemetry.Flow_Counters]) bool {
			c, present := v.Val()
			if !present || c.GetOutPkts() == 0 || c.GetInPkts() > c.GetOutPkts() {
				return false
			}
			return flowLossPct(c) <= lossTolerancePct
		}).Await(t)
		c, _ := val.Val()
		if !ok {
			t.Errorf("flow %q: got tx=%d rx=%d (loss %.4f%%), want tx > 0, rx <= tx and loss <= %.2f%%", flow.Name(), c.GetOutPkts(), c.GetInPkts(), flowLossPct(c), lossTolerancePct)
			continue
		}
		t.Logf("flow %q: tx=%d rx=%d, loss %.4f%% within %.2f%% tolerance", flow.Name(), c.GetOutPkts(), c.GetInPkts(), flowLossPct(c), lossTolerancePct)
	}
	otgutils.LogFlowMetrics(t, otg, top)

	t.Log("restart traffic for the subsequent subtests")
	startTrafficAndWait(t, ate, top)
}

func cleanupDUTBGPConfig(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	batch := &gnmi.SetBatch{}
	gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Config())
	if deviations.NetworkInstanceTableDeletionRequired(dut) {
		for _, table := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstance(ni).TableAny().Config()) {
			if val, ok := table.Val(); ok && val.GetProtocol() == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP {
				gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(ni).Table(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, val.GetAddressFamily()).Config())
			}
		}
	}
	batch.Set(t, dut)
}

func cleanupDefaultVRFInterfaces(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(bs.DUT)
	batch := &gnmi.SetBatch{}
	for _, p := range bs.OndatraDUTPorts {
		gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(ni).Interface(p.Name()+".0").Config())
	}
	batch.Set(t, bs.DUT)
}

type tcpStreamKey struct {
	srcIP, dstIP     string
	srcPort, dstPort layers.TCPPort
}

type tcpSegment struct {
	seq     uint32
	payload []byte
}

func countBGPWithdrawnRoutes(t *testing.T, ate *ondatra.ATEDevice, portName string, dutIPs ...string) (v4, v6 int) {
	t.Helper()
	packetBytes := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(portName))
	f, err := os.CreateTemp("", "*.pcap")
	if err != nil {
		t.Fatalf("Could not create temporary pcap file: %v", err)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(packetBytes); err != nil {
		t.Fatalf("Could not write packetBytes to pcap file: %v", err)
	}

	handle, err := pcap.OpenOffline(f.Name())
	if err != nil {
		t.Fatalf("Could not open pcap file: %v", err)
	}
	defer handle.Close()

	fromDUT := map[string]bool{}
	for _, ip := range dutIPs {
		if parsed := net.ParseIP(ip); parsed != nil {
			fromDUT[parsed.String()] = true
		}
	}

	streams := map[tcpStreamKey][]tcpSegment{}
	for packet := range gopacket.NewPacketSource(handle, handle.LinkType()).Packets() {
		var srcIP, dstIP net.IP
		if ip, ok := packet.Layer(layers.LayerTypeIPv4).(*layers.IPv4); ok {
			srcIP, dstIP = ip.SrcIP, ip.DstIP
		} else if ip6, ok := packet.Layer(layers.LayerTypeIPv6).(*layers.IPv6); ok {
			srcIP, dstIP = ip6.SrcIP, ip6.DstIP
		} else {
			continue
		}
		if !fromDUT[srcIP.String()] {
			continue
		}
		tcp, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok || (tcp.SrcPort != bgpPort && tcp.DstPort != bgpPort) || len(tcp.LayerPayload()) == 0 {
			continue
		}
		key := tcpStreamKey{srcIP: srcIP.String(), dstIP: dstIP.String(), srcPort: tcp.SrcPort, dstPort: tcp.DstPort}
		streams[key] = append(streams[key], tcpSegment{seq: tcp.Seq, payload: slices.Clone(tcp.LayerPayload())})
	}

	for _, segs := range streams {
		sv4, sv6 := countWithdrawnInBGPStream(reassembleTCPStream(segs))
		v4 += sv4
		v6 += sv6
	}
	t.Logf("withdrawn prefixes sent by DUT on %s: IPv4 = %d, IPv6 = %d", portName, v4, v6)
	return v4, v6
}

// reassembleTCPStream orders segments by sequence number and drops
// retransmitted/overlapping bytes. Missing bytes are skipped; the BGP parser
// resynchronizes on the next marker.
func reassembleTCPStream(segs []tcpSegment) []byte {
	if len(segs) == 0 {
		return nil
	}
	base := segs[0].seq
	for _, s := range segs {
		if int32(s.seq-base) < 0 {
			base = s.seq
		}
	}
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].seq-base < segs[j].seq-base })

	var buf []byte
	var next uint32
	for _, s := range segs {
		off := s.seq - base
		end := off + uint32(len(s.payload))
		if end <= next {
			continue
		}
		if off > next {
			next = off
		}
		buf = append(buf, s.payload[next-off:]...)
		next = end
	}
	return buf
}

// countWithdrawnInBGPStream walks the BGP messages in buf and counts withdrawn
// IPv4 and IPv6 unicast prefixes in UPDATE messages.
func countWithdrawnInBGPStream(buf []byte) (v4, v6 int) {
	for len(buf) >= bgpHeaderLen {
		if !bytes.Equal(buf[:len(bgpMarker)], bgpMarker) {
			i := bytes.Index(buf[1:], bgpMarker)
			if i < 0 {
				return v4, v6
			}
			buf = buf[1+i:]
			continue
		}
		msgLen := int(binary.BigEndian.Uint16(buf[16:18]))
		if msgLen < bgpHeaderLen || msgLen > len(buf) {
			// Either a false marker match (e.g. stray 0xff bytes before the real
			// marker) or a message truncated at the end of the capture.
			if bytes.Index(buf[1:], bgpMarker) < 0 {
				return v4, v6
			}
			buf = buf[1:]
			continue
		}
		if buf[18] == bgpMsgTypeUpdate && msgLen >= bgpMinUpdateLen {
			uv4, uv6 := countWithdrawnInUpdate(buf[bgpHeaderLen:msgLen])
			v4 += uv4
			v6 += uv6
		}
		buf = buf[msgLen:]
	}
	return v4, v6
}

func countWithdrawnInUpdate(body []byte) (v4, v6 int) {
	if len(body) < 4 {
		return 0, 0
	}
	wLen := int(binary.BigEndian.Uint16(body[0:2]))
	if 2+wLen+2 > len(body) {
		return 0, 0
	}
	v4 = parsePrefixes(body[2:2+wLen], 32)
	rest := body[2+wLen:]
	attrLen := int(binary.BigEndian.Uint16(rest[0:2]))
	if 2+attrLen > len(rest) {
		return v4, 0
	}
	mpV4, mpV6 := parseMPUnreach(rest[2 : 2+attrLen])
	return v4 + mpV4, mpV6
}

// parseMPUnreach counts withdrawn unicast prefixes in MP_UNREACH_NLRI
// attributes, keyed by the attribute's AFI/SAFI.
func parseMPUnreach(b []byte) (v4, v6 int) {
	for len(b) >= 2 {
		flags, attrType := b[0], b[1]
		b = b[2:]

		var attrLen int
		if flags&0x10 != 0 { // Extended Length
			if len(b) < 2 {
				break
			}
			attrLen = int(binary.BigEndian.Uint16(b[0:2]))
			b = b[2:]
		} else {
			if len(b) < 1 {
				break
			}
			attrLen = int(b[0])
			b = b[1:]
		}
		if attrLen > len(b) {
			break
		}
		attrVal := b[:attrLen]
		b = b[attrLen:]

		if attrType != bgpAttrMPUnreach || len(attrVal) < 3 || attrVal[2] != safiUnicast {
			continue
		}
		switch binary.BigEndian.Uint16(attrVal[0:2]) {
		case afiIPv4:
			v4 += parsePrefixes(attrVal[3:], 32)
		case afiIPv6:
			v6 += parsePrefixes(attrVal[3:], 128)
		}
	}
	return v4, v6
}

func parsePrefixes(b []byte, maxBits int) (count int) {
	for len(b) > 0 {
		if int(b[0]) > maxBits {
			break
		}
		byteLen := (int(b[0]) + 7) / 8
		if 1+byteLen > len(b) {
			break
		}
		count++
		b = b[1+byteLen:]
	}
	return count
}

func otgInRoutesQuery(peer string) ygnmi.SingletonQuery[uint64] {
	return gnmi.OTG().BgpPeer(peer).Counters().InRoutes().State()
}

func otgWithdrawsQuery(peer string) ygnmi.SingletonQuery[uint64] {
	return gnmi.OTG().BgpPeer(peer).Counters().InRouteWithdraw().State()
}

func snapshotOTGPeerCounters(t *testing.T, ate *ondatra.ATEDevice, v4Peer, v6Peer string) otgPeerCounters {
	t.Helper()
	return otgPeerCounters{
		v4InRoutes:  gnmi.Get(t, ate.OTG(), otgInRoutesQuery(v4Peer)),
		v4Withdraws: gnmi.Get(t, ate.OTG(), otgWithdrawsQuery(v4Peer)),
		v6InRoutes:  gnmi.Get(t, ate.OTG(), otgInRoutesQuery(v6Peer)),
		v6Withdraws: gnmi.Get(t, ate.OTG(), otgWithdrawsQuery(v6Peer)),
	}
}

// awaitOTGCounterDelta waits until the counter has grown by at least wantDelta
// since base.
func awaitOTGCounterDelta(t *testing.T, ate *ondatra.ATEDevice, query ygnmi.SingletonQuery[uint64], desc string, base, wantDelta uint64) {
	t.Helper()
	var last uint64
	if _, ok := gnmi.Watch(t, ate.OTG(), query, queryWaitTime, func(val *ygnmi.Value[uint64]) bool {
		v, present := val.Val()
		if !present {
			return false
		}
		last = v
		return v >= base && v-base >= wantDelta
	}).Await(t); !ok {
		t.Errorf("%s: got %d, want at least %d", desc, last-base, wantDelta)
		return
	}
	t.Logf("%s: got %d, want at least %d", desc, last-base, wantDelta)
}

func awaitOTGInRoutes(t *testing.T, ate *ondatra.ATEDevice, peer string, base, wantDelta uint64) {
	t.Helper()
	awaitOTGCounterDelta(t, ate, otgInRoutesQuery(peer), fmt.Sprintf("OTG peer %s routes received", peer), base, wantDelta)
}

func awaitOTGRouteWithdraws(t *testing.T, ate *ondatra.ATEDevice, peer string, base, wantDelta uint64) {
	t.Helper()
	awaitOTGCounterDelta(t, ate, otgWithdrawsQuery(peer), fmt.Sprintf("OTG peer %s route withdraws", peer), base, wantDelta)
}

func verifyOTGCounterUnchanged(t *testing.T, ate *ondatra.ATEDevice, query ygnmi.SingletonQuery[uint64], desc string, base uint64) {
	t.Helper()
	if got := gnmi.Get(t, ate.OTG(), query); got != base {
		t.Errorf("%s: got %d, want unchanged %d", desc, got, base)
	} else {
		t.Logf("%s unchanged at %d, as expected", desc, got)
	}
}

func TestBGPDrainPolicy(t *testing.T) {
	bs := cfgplugins.NewBGPSession(t, cfgplugins.PortCount2, nil)
	dut := bs.DUT
	ate := bs.ATE
	ateP1 := bs.ATEPorts[0]
	ateP2 := bs.ATEPorts[1]
	bgpV4Peer2 := ateP2.Name + ".BGP4.peer"
	bgpV6Peer2 := ateP2.Name + ".BGP6.peer"

	t.Log("configure DUT interfaces")
	if err := bs.PushDUT(t); err != nil {
		t.Fatalf("PushDUT() failed: %v", err)
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		t.Cleanup(func() { cleanupDefaultVRFInterfaces(t, bs) })
	}

	t.Log("configure base import/export and deny-all routing policies on DUT")
	configureBaseBGPPolicies(t, dut)
	configureRoutingPolicy(t, dut, routingPolicy{
		policyName: denyAllPolicy,
		statement:  "deny-all-statement",
		action:     oc.RoutingPolicy_PolicyResultType_REJECT_ROUTE,
	})

	t.Log("configure BGP on DUT")
	nbrs := []*cfgplugins.BgpNeighbor{
		{LocalAS: cfgplugins.DutAS, PeerAS: cfgplugins.AteAS1, Neighborip: ateP1.IPv4, IsV4: true, PeerGrp: cfgplugins.BGPPeerGroup1},
		{LocalAS: cfgplugins.DutAS, PeerAS: cfgplugins.AteAS1, Neighborip: ateP1.IPv6, IsV4: false, PeerGrp: cfgplugins.BGPPeerGroup1},
		{LocalAS: cfgplugins.DutAS, PeerAS: cfgplugins.AteAS2, Neighborip: ateP2.IPv4, IsV4: true, PeerGrp: cfgplugins.BGPPeerGroup2},
		{LocalAS: cfgplugins.DutAS, PeerAS: cfgplugins.AteAS2, Neighborip: ateP2.IPv6, IsV4: false, PeerGrp: cfgplugins.BGPPeerGroup2},
	}
	niProto := configureDUTBGP(t, cfgplugins.DutAS, bs.DUTPorts[0].IPv4, nbrs, dut)
	batch := &gnmi.SetBatch{}
	gnmi.BatchUpdate(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Config(), niProto)
	batch.Set(t, dut)
	t.Cleanup(func() { cleanupDUTBGPConfig(t, dut) })

	t.Log("configure bgp on ATE")
	configureOTG(t, bs)
	bs.ATETop.Captures().Add().SetName("packetCapture").SetPortNames([]string{ateP2.Name}).SetFormat(gosnappi.CaptureFormat.PCAP)
	bs.PushAndStartATE(t)
	t.Cleanup(func() { ate.OTG().StopProtocols(t) })
	t.Cleanup(func() {
		ate.OTG().StopTraffic(t)
		otgutils.LogFlowMetrics(t, ate.OTG(), bs.ATETop)
	})

	otgutils.WaitForARP(t, ate.OTG(), bs.ATETop, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), bs.ATETop, "IPv6")

	t.Log("validate BGP session is established on DUT and ATE")
	cfgplugins.VerifyDUTBGPEstablished(t, dut, cfgplugins.VerifyBGPPeerOptions{ProtocolName: deviations.DefaultBgpInstanceName(dut)})
	cfgplugins.VerifyOTGBGPEstablished(t, ate)

	testCases := []struct {
		name string
		run  func(t *testing.T)
	}{
		{
			name: "RT-7.12.1 Verify baseline Prefix Advertisement and Traffic",
			run: func(t *testing.T) {
				t.Log("verify DUT received prefixes from port1 and sent to port2")
				verifyPrefixes(t, dut, ateP1.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, false, true)
				verifyPrefixes(t, dut, ateP1.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, false, true)
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, true, false)
				verifyPrefixes(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, true, false)
				awaitOTGInRoutes(t, ate, bgpV4Peer2, 0, routeCount)
				awaitOTGInRoutes(t, ate, bgpV6Peer2, 0, routeCount)

				t.Log("wait for the advertised prefixes to be installed in the DUT forwarding table")
				awaitDUTAFTPrefixes(t, dut)

				t.Log("start continuous IPv4 and IPv6 traffic from port2 to the prefixes announced by port1")
				startTrafficAndWait(t, ate, bs.ATETop)

				t.Log("verify no traffic loss; traffic is restarted for subsequent subtests")
				verifyTrafficNoLoss(t, ate, bs.ATETop)
			},
		},
		{
			name: "RT-7.12.2 Apply Deny All Export Policy",
			run: func(t *testing.T) {
				base := snapshotOTGPeerCounters(t, ate, bgpV4Peer2, bgpV6Peer2)

				cs := gosnappi.NewControlState()
				cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.START)
				ate.OTG().SetControlState(t, cs)
				captureStopped := false
				defer func() {
					if !captureStopped {
						csStop := gosnappi.NewControlState()
						csStop.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
						ate.OTG().SetControlState(t, csStop)
					}
				}()

				t.Log("apply DENY_ALL export policy toward ATE port2 for IPv4 and IPv6")
				applyExportPolicy(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, denyAllPolicy)
				applyExportPolicy(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, denyAllPolicy)

				t.Log("verify DUT sent prefixes to port2 drop to 0")
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, 0, true, false)
				verifyPrefixes(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, 0, true, false)

				t.Log("verify OTG port2 peers receive the withdrawals")
				awaitOTGRouteWithdraws(t, ate, bgpV4Peer2, base.v4Withdraws, routeCount)
				awaitOTGRouteWithdraws(t, ate, bgpV6Peer2, base.v6Withdraws, routeCount)

				cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
				ate.OTG().SetControlState(t, cs)
				captureStopped = true

				t.Log("verify the captured BGP UPDATE (withdraw) messages from the DUT")
				v4Withdrawn, v6Withdrawn := countBGPWithdrawnRoutes(t, ate, ateP2.Name, bs.DUTPorts[1].IPv4, bs.DUTPorts[1].IPv6)
				if v4Withdrawn != routeCount {
					t.Errorf("captured IPv4 withdrawn prefixes on port2 got %d, want %d", v4Withdrawn, routeCount)
				}
				if v6Withdrawn != routeCount {
					t.Errorf("captured IPv6 withdrawn prefixes on port2 got %d, want %d", v6Withdrawn, routeCount)
				}
			},
		},
		{
			name: "RT-7.12.3 Remove Policy and Restore",
			run: func(t *testing.T) {
				base := snapshotOTGPeerCounters(t, ate, bgpV4Peer2, bgpV6Peer2)

				t.Log("delete the policy toward ATE port2 for IPv4 and IPv6")
				deleteExportPolicy(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, denyAllPolicy)
				deleteExportPolicy(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, denyAllPolicy)

				applyExportPolicy(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, exportPolicyName)
				applyExportPolicy(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, exportPolicyName)

				t.Log("wait for convergence and verify re-advertisement of 10,000 prefixes")
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, true, false)
				verifyPrefixes(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, true, false)
				awaitOTGInRoutes(t, ate, bgpV4Peer2, base.v4InRoutes, routeCount)
				awaitOTGInRoutes(t, ate, bgpV6Peer2, base.v6InRoutes, routeCount)

				t.Log("verify traffic is forwarded with no loss")
				verifyTrafficNoLoss(t, ate, bs.ATETop)
			},
		},
		{
			name: "RT-7.12.4 Apply AFI/SAFI Specific Policy",
			run: func(t *testing.T) {
				base := snapshotOTGPeerCounters(t, ate, bgpV4Peer2, bgpV6Peer2)

				t.Log("apply DENY_ALL export policy only to IPv4 AFI/SAFI on ATE port2 neighbor")
				applyExportPolicy(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, denyAllPolicy)

				t.Log("verify IPv4 sent prefixes go to 0 while IPv6 remains at 10,000")
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, 0, true, false)
				verifyPrefixes(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, true, false)

				// Wait for the IPv4 withdrawals first, then confirm IPv6 was untouched.
				awaitOTGRouteWithdraws(t, ate, bgpV4Peer2, base.v4Withdraws, routeCount)
				verifyOTGCounterUnchanged(t, ate, otgWithdrawsQuery(bgpV6Peer2), fmt.Sprintf("OTG peer %s route withdraws", bgpV6Peer2), base.v6Withdraws)
				verifyOTGCounterUnchanged(t, ate, otgInRoutesQuery(bgpV6Peer2), fmt.Sprintf("OTG peer %s routes received", bgpV6Peer2), base.v6InRoutes)

				t.Log("restore the ALLOW_EXPORT policy for IPv4 and wait for re-advertisement")
				applyExportPolicy(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, exportPolicyName)
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, true, false)
				awaitOTGInRoutes(t, ate, bgpV4Peer2, base.v4InRoutes, routeCount)
			},
		},
		{
			name: "RT-7.12.5 Apply Non Existent Policy",
			run: func(t *testing.T) {
				for _, p := range gnmi.LookupAll(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinitionAny().Name().State()) {
					if name, ok := p.Val(); ok && name == nonExistentPolicy {
						t.Fatalf("precondition failed: policy %q unexpectedly exists", nonExistentPolicy)
					}
				}

				client, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
				if err != nil {
					t.Fatalf("ygnmi.NewClient() failed: %v", err)
				}
				for _, tc := range []struct {
					nbr string
					afi oc.E_BgpTypes_AFI_SAFI_TYPE
				}{
					{nbr: ateP2.IPv4, afi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
					{nbr: ateP2.IPv6, afi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
				} {
					t.Logf("attempt to apply %s to neighbor %s (%v) and verify gNMI Set fails", nonExistentPolicy, tc.nbr, tc.afi)
					_, err := ygnmi.Update(context.Background(), client, exportPolicyPath(dut, tc.nbr, tc.afi), []string{nonExistentPolicy})
					if err == nil {
						t.Errorf("gNMI Set applying %s to neighbor %s succeeded, want error", nonExistentPolicy, tc.nbr)
						applyExportPolicy(t, dut, tc.nbr, tc.afi, exportPolicyName)
						continue
					}
					st, _ := status.FromError(err)
					switch st.Code() {
					case codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.Unauthenticated, codes.PermissionDenied:
						t.Errorf("gNMI Set for neighbor %s got code %v, want a configuration rejection (e.g. InvalidArgument): %v", tc.nbr, st.Code(), err)
					default:
						t.Logf("gNMI Set for neighbor %s rejected as expected with code %v: %v", tc.nbr, st.Code(), st.Message())
					}
				}

				t.Log("verify BGP remains established and prefix advertisement is unchanged")
				cfgplugins.VerifyDUTBGPEstablished(t, dut, cfgplugins.VerifyBGPPeerOptions{ProtocolName: deviations.DefaultBgpInstanceName(dut)})
				cfgplugins.VerifyOTGBGPEstablished(t, ate)
				verifyPrefixes(t, dut, ateP1.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, false, true)
				verifyPrefixes(t, dut, ateP1.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, false, true)
				verifyPrefixes(t, dut, ateP2.IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, routeCount, true, false)
				verifyPrefixes(t, dut, ateP2.IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, routeCount, true, false)
			},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, tc.run)
	}
}
