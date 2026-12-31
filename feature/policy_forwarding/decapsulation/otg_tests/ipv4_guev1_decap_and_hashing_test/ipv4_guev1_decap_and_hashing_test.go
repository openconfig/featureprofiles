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

package ipv4_guev1_decap_and_hashing_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

// Constants for BGP ASNs
const (
	dutAS                = 100
	ate1AS               = 200   // EBGP with DUT Port1
	ate2AS               = dutAS // IBGP with DUT Port2 VLAN 10
	ate3AS               = dutAS // IBGP with DUT LAG1 VLAN 10
	ate4AS               = 200   // EBGP with DUT LAG1 VLAN 20
	ate5AS               = 200   // EBGP with DUT Port2 VLAN 20
	vlanID10             = 10
	vlanID20             = 20
	plenIPv4             = 30
	plenIPv6             = 126
	advertisedIPv4PfxLen = 24
	advertisedIPv6PfxLen = 64
	loopbackPfxLen       = 32
	isisInstance         = "DEFAULT"
	dutAreaAddress       = "49.0001"
	dutSysID             = "1920.0000.2001"
	ateSysID             = "64000000000"
	UDPSrcPort           = 5996
	outerSrcPortCount    = 1000
	UDPDstPort           = 6080
	UDPDstPortNeg        = 6085
	testSrcPort          = 14
	testDstPort          = 15
	flowCount            = 10 // Number of prefixes/routes per host group
	dcapIP               = "192.168.0.1"
	tolerance            = 5 // As per readme, Tolerance for delta: 5%
	fixedPackets         = 1000000
	trafficFrameSize     = 1500
	ratePercent          = 10
	lspV4Name            = "lsp-egress-v4"
	mplsLabel            = 1000
	decapType            = "udp"
	decapPort            = 6080
	ecmpMaxPath          = 4
	policyName           = "decap-policy"
	policyID             = 1
	trafficDuration      = 20
	dutLoopbackName      = "Loopback0"
	lagName              = "lag1"
)

// IP Addresses and Attributes
var (
	// DUT Loopback0 (GUE Decap Address)
	dutLo0 = attrs.Attributes{Desc: "DUT Loopback0", IPv4: "192.168.3.2", IPv4Len: loopbackPfxLen, IPv6: "2001:db8:c000::1", IPv6Len: 128}

	// DUT Port1 <> ATE Port1 (ATE1)
	dutP1 = attrs.Attributes{Name: "dutP1", Desc: "DUT Port1", IPv4: "192.0.1.1", IPv6: "2001:db8:1::1", MAC: "02:00:01:02:02:02", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	ateP1 = attrs.Attributes{Name: "ateP1", IPv4: "192.0.1.2", IPv6: "2001:db8:1::2", MAC: "02:00:01:01:01:01", IPv4Len: plenIPv4, IPv6Len: plenIPv6}

	// DUT Port2.10 <> ATE Port2 VLAN 10 (ATE2)
	dutP2 = attrs.Attributes{Name: "dutP2", Desc: "DUT Port2.10", Subinterface: vlanID10, IPv4: "192.0.2.1", IPv6: "2001:db8:2::1", MAC: "02:00:02:02:02:02", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	ateP2 = attrs.Attributes{Name: "ateP2", Subinterface: vlanID10, IPv4: "192.0.2.2", IPv6: "2001:db8:2::2", MAC: "02:00:02:01:01:01", IPv4Len: plenIPv4, IPv6Len: plenIPv6}

	// DUT LAG1 (Port3, Port4) VLAN 10 <> ATE LAG1 VLAN 10 (ATE3)
	dutLag1 = attrs.Attributes{Name: "dutLag1", Desc: "DUTLag1.10", Subinterface: vlanID10, IPv4: "192.0.3.1", IPv6: "2001:db8:3::1", MAC: "02:00:03:02:02:02", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	ateLag1 = attrs.Attributes{Name: "ateLag1", Subinterface: vlanID10, IPv4: "192.0.3.2", IPv6: "2001:db8:3::2", MAC: "02:00:03:01:01:01", IPv4Len: plenIPv4, IPv6Len: plenIPv6}

	// DUT LAG1 (Port3, Port4) VLAN 20 <> ATE LAG1 VLAN 20 (ATE4)
	dutLag2 = attrs.Attributes{Name: "dutLag2", Desc: "DUTLag1.20", Subinterface: vlanID20, IPv4: "192.0.4.1", IPv6: "2001:db8:4::1", MAC: "02:00:04:02:02:02", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	ateLag2 = attrs.Attributes{Name: "ateLag2", Subinterface: vlanID20, IPv4: "192.0.4.2", IPv6: "2001:db8:4::2", MAC: "02:00:04:01:01:01", IPv4Len: plenIPv4, IPv6Len: plenIPv6}

	// ATE3 Loopback (for ISIS passive demo)
	ate3Lo = attrs.Attributes{Name: "ate3Lo0", IPv4: "192.168.3.1", IPv6: "2001:db8:10::1", IPv4Len: loopbackPfxLen, IPv6Len: 128}

	// DUT Port2.20 <> ATE Port2 VLAN 20 (Represents ATE5)
	dutP5 = attrs.Attributes{Name: "dutP5", Desc: "DUT Port2.20", Subinterface: vlanID20, IPv4: "192.0.7.1", IPv6: "2001:db8:7::1", MAC: "02:00:05:02:02:02", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	ateP5 = attrs.Attributes{Name: "ateP5", Subinterface: vlanID20, IPv4: "192.0.7.2", IPv6: "2001:db8:7::2", MAC: "02:00:05:01:01:01", IPv4Len: plenIPv4, IPv6Len: plenIPv6}
	// Advertised Prefixes (base addresses)
	host1IPv4Start         = "198.51.100.0"
	host1IPv6Start         = "2001:db8:100::"
	host2IPv4Start         = "198.51.110.0"
	host2IPv6Start         = "2001:db8:110::"
	host3IPv4Start         = "198.51.120.0"
	host4IPv4Start         = "198.51.130.0"
	host4IPv6Start         = "2001:db8:130::"
	ate1LoopbackIP         = "172.16.1.0"
	timeout                = 1 * time.Minute
	lagTrafficDistribution = []uint64{50, 50}
	constH1v4              = "198.51.100.1"
	constH1v6              = "2001:db8:100::1"
	constH2v4              = "198.51.110.1"
	constH2v6              = "2001:db8:110::1"
	constH3v4              = "198.51.120.1"
	constH3v6              = "2001:db8:120::1"
	constH4v4              = "198.51.130.1"
	constH4v6              = "2001:db8:130::1"
)

type Neighbor struct {
	IPv4 string
	IPv6 string
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestMultipathGUE(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	aggID := configureDUT(t, dut)
	otgConfig := configureATE(t, ate)
	sfBatch := &gnmi.SetBatch{}
	cfgplugins.MPLSStaticLSP(t, sfBatch, dut, lspV4Name, mplsLabel, ateLag1.IPv4, "", "ipv4")
	sfBatch.Set(t, dut)

	port2ID := ate.Port(t, "port2").ID()
	port3ID := ate.Port(t, "port3").ID()
	port4ID := ate.Port(t, "port4").ID()
	ateLagName := otgConfig.Lags().Items()[0].Name()
	lagMemberPorts := []string{port3ID, port4ID}
	rxPorts := []string{port2ID, port3ID, port4ID}
	macAddress := gnmi.Get(t, dut, gnmi.OC().Interface(dut.Port(t, "port1").Name()).Ethernet().MacAddress().State())

	// Pre-configure all subtest flows once so OTG config push and protocol convergence run a single time.
	pf1Destinations := [][]string{
		{ateLagName},          // Flow#1 to H3 via ATE3 LAG1 (VLAN 10)
		{port2ID, ateLagName}, // Flow#2 to H2 via ATE2 (Port2 VLAN 10) + ATE3 LAG1 (VLAN 10)
		{port2ID, ateLagName}, // Flow#3 same as Flow#2
		{port2ID, ateLagName}, // Flow#4 to H4 via ATE4 LAG1 (VLAN 20) + ATE5 (Port2 VLAN 20)
		{port2ID, ateLagName}, // Flow#5 same as Flow#4
		{ateLagName},          // Flow#6 to H3 via ATE3 LAG1 (VLAN 10)
		{port2ID, ateLagName}, // Flow#7 to H2 via ATE2 (Port2 VLAN 10) + ATE3 LAG1 (VLAN 10)
		{port2ID, ateLagName}, // Flow#8 same as Flow#7
		{port2ID, ateLagName}, // Flow#9 to H4 via ATE4 LAG1 (VLAN 20) + ATE5 (Port2 VLAN 20)
		{port2ID, ateLagName}, // Flow#10 same as Flow#9
	}
	pf1Flows := make([]gosnappi.Flow, 0, 10)
	for flowIndex := 1; flowIndex <= 10; flowIndex++ {
		pf1Flows = append(pf1Flows, configureFlows(t, otgConfig, "PF1-", macAddress, pf1Destinations[flowIndex-1], flowIndex, false))
	}
	pf2Flows := make([]gosnappi.Flow, 0, 2)
	for flowIndex := 11; flowIndex <= 12; flowIndex++ {
		pf2Flows = append(pf2Flows, configureFlows(t, otgConfig, "PF2-", macAddress, []string{port2ID}, flowIndex, false))
	}
	pf3Flows := make([]gosnappi.Flow, 0, 2)
	for flowIndex := 13; flowIndex <= 14; flowIndex++ {
		pf3Flows = append(pf3Flows, configureFlows(t, otgConfig, "PF3-", macAddress, []string{port2ID}, flowIndex, false))
	}
	pf4FlowNames := make([]string, 0, 10)
	for flowIndex := 1; flowIndex <= 10; flowIndex++ {
		pf4FlowNames = append(pf4FlowNames, configureFlows(t, otgConfig, "PF4-", macAddress, []string{port2ID}, flowIndex, true).Name())
	}
	pf5FlowNames := make([]string, 0, 10)
	for flowIndex := 1; flowIndex <= 10; flowIndex++ {
		pf5FlowNames = append(pf5FlowNames, configureFlows(t, otgConfig, "PF5-", macAddress, []string{port2ID}, flowIndex, true).Name())
	}

	ate.OTG().PushConfig(t, otgConfig)
	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), otgConfig, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), otgConfig, "IPv6")
	gnmi.Await(t, dut, gnmi.OC().Interface(aggID).OperStatus().State(), 60*time.Second, oc.Interface_OperStatus_UP)
	neighbors := []Neighbor{
		{IPv4: ateP1.IPv4, IPv6: ateP1.IPv6},
		{IPv4: ateP2.IPv4, IPv6: ateP2.IPv6},
		{IPv4: ateLag1.IPv4, IPv6: ateLag1.IPv6},
		{IPv4: ateLag2.IPv4, IPv6: ateLag2.IPv6},
		{IPv4: ateP5.IPv4, IPv6: ateP5.IPv6},
	}
	checkBgpStatus(t, dut, neighbors)

	var configuredPayloadType string
	t.Cleanup(func() {
		if configuredPayloadType != "" {
			cleanupAristaGueDecapCLI(t, dut, configuredPayloadType)
		}
	})

	t.Run("PF-1.22.1[Baseline]: GUE Decapsulation over ipv4 decap address and Load-balance test", func(t *testing.T) {
		for idx, flow := range pf1Flows {
			flowIndex := idx + 1
			t.Logf("Running test for flow index %d: %s", flowIndex, flow.Name())
			var payloadType, rxPort string

			switch flowIndex {
			case 1, 6:
				payloadType = "mpls"
				rxPort = ""
			case 2, 3, 4, 5:
				payloadType = "ipv4"
				rxPort = port2ID
			default:
				payloadType = "ipv6"
				rxPort = port2ID
			}
			// Clean stale Arista UDP port-to-payload mapping before switching payload types.
			if configuredPayloadType != payloadType {
				if configuredPayloadType != "" {
					cleanupAristaGueDecapCLI(t, dut, configuredPayloadType)
				}
				configureDutWithGueDecap(t, dut, payloadType)
				configuredPayloadType = payloadType
			}

			beforeRx := snapshotPortRxFrames(t, ate, rxPorts)
			flowNames := []string{flow.Name()}
			startFlows(t, ate, flowNames)
			time.Sleep(trafficDuration * time.Second)
			stopFlows(t, ate, flowNames)
			if ok := verifyFlowTraffic(t, ate, otgConfig, flow.Name()); !ok {
				t.Fatalf("Packet loss detected in flow: %s", flow.Name())
			}
			// Snapshot after counters only after verifyFlowTraffic confirms all flow packets arrived.
			deltaRx := computePortRxDelta(t, ate, rxPorts, beforeRx)
			weights := testLoadBalance(t, lagMemberPorts, deltaRx)
			countRxPkts(t, ate, flow, rxPort, deltaRx)
			for idx, weight := range lagTrafficDistribution {
				if got, want := weights[idx], weight; got < (want-tolerance) || got > (want+tolerance) {
					t.Errorf("ECMP Percentage for LAG1 member %s: got %d%%, want %d%% (+/-%d%%)", lagMemberPorts[idx], got, want, tolerance)
				}
			}
			t.Logf("Load balancing verified across LAG1 members %v: %v%%", lagMemberPorts, weights)
		}
	})
	t.Run("PF-1.22.2: GUE Decapsulation over non-matching ipv4 decap address [Negative] test", func(t *testing.T) {
		flowNames := []string{pf2Flows[0].Name(), pf2Flows[1].Name()}
		startFlows(t, ate, flowNames)
		time.Sleep(trafficDuration * time.Second)
		stopFlows(t, ate, flowNames)
		for _, flow := range pf2Flows {
			if ok := verifyFlowTraffic(t, ate, otgConfig, flow.Name()); !ok {
				t.Fatalf("Packet loss detected in flow: %s", flow.Name())
			} else {
				t.Logf("Flow %s: Traffic validation success", flow.Name())
			}
		}
	})
	t.Run("PF-1.22.3: GUE Decapsulation over non-matching UDP decap port [Negative] test", func(t *testing.T) {
		flowNames := []string{pf3Flows[0].Name(), pf3Flows[1].Name()}
		startFlows(t, ate, flowNames)
		time.Sleep(trafficDuration * time.Second)
		stopFlows(t, ate, flowNames)
		for _, flow := range pf3Flows {
			if ok := verifyTrafficFlowNegCase(t, ate, otgConfig, flow); !ok {
				t.Logf("Flow %s: Packets dropped, Test Passed", flow.Name())
			} else {
				t.Fatalf("Flow %s: Packets not dropped, Test Failed", flow.Name())
			}
		}
	})
	t.Run("PF-1.22.4: Verify the Immediate next header's L4 fields are not considered in Load-Balancing Algorithm test", func(t *testing.T) {
		t.Log("Starting test: Verify that immediate next header's L4 fields are NOT used in load-balancing")
		beforeRx := snapshotPortRxFrames(t, ate, rxPorts)
		startFlows(t, ate, pf4FlowNames)
		time.Sleep(trafficDuration * time.Second)
		stopFlows(t, ate, pf4FlowNames)
		time.Sleep(2 * time.Second)
		deltaRx := computePortRxDelta(t, ate, rxPorts, beforeRx)

		// Verify: Traffic should NOT be load-balanced -> All traffic should go to a single port.
		verifySinglePathTraffic(t, ate, otgConfig, pf4FlowNames, deltaRx)
	})
	t.Run("PF-1.22.5: Verify the Immediate next header's L3 fields are not considered in Load-Balancing Algorithm test", func(t *testing.T) {
		t.Log("Starting test: Verify that immediate next header's L3 fields are NOT used in load-balancing")
		beforeRx := snapshotPortRxFrames(t, ate, rxPorts)
		startFlows(t, ate, pf5FlowNames)
		time.Sleep(trafficDuration * time.Second)
		stopFlows(t, ate, pf5FlowNames)
		time.Sleep(2 * time.Second)
		deltaRx := computePortRxDelta(t, ate, rxPorts, beforeRx)

		// Verify: Traffic should NOT be load-balanced -> All traffic should go to a single port.
		verifySinglePathTraffic(t, ate, otgConfig, pf5FlowNames, deltaRx)
	})
}

func subinterfaceData(vlanID int, a attrs.Attributes) *cfgplugins.DUTSubInterfaceData {
	vlanEnable := true
	return &cfgplugins.DUTSubInterfaceData{
		VlanID:        vlanID,
		VlanEnable:    &vlanEnable,
		IPv4Address:   net.ParseIP(a.IPv4),
		IPv6Address:   net.ParseIP(a.IPv6),
		IPv4PrefixLen: int(a.IPv4Len),
		IPv6PrefixLen: int(a.IPv6Len),
	}
}

func enableSubinterfaceIP(dut *ondatra.DUTDevice, s *oc.Interface_Subinterface) {
	if s == nil || !deviations.InterfaceEnabled(dut) {
		return
	}
	if s4 := s.GetIpv4(); s4 != nil && !deviations.IPv4MissingEnabled(dut) {
		s4.Enabled = ygot.Bool(true)
	}
	if s6 := s.GetIpv6(); s6 != nil {
		s6.Enabled = ygot.Bool(true)
	}
}

func ensureRoutedSubinterface0(dut *ondatra.DUTDevice, intf *oc.Interface) {
	if !deviations.RequireRoutedSubinterface0(dut) {
		return
	}
	s0 := intf.GetOrCreateSubinterface(0)
	s0v4 := s0.GetOrCreateIpv4()
	s0v6 := s0.GetOrCreateIpv6()
	if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
		s0v4.Enabled = ygot.Bool(true)
	}
	if deviations.InterfaceEnabled(dut) {
		s0v6.Enabled = ygot.Bool(true)
	}
}

// configureDUT configures all DUT aspects on the 4-link topology.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	d := gnmi.OC()
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")
	aggID := netutil.NextAggregateInterface(t, dut)

	// Port1 (ATE1): untagged ingress interface.
	gnmi.Replace(t, dut, d.Interface(p1.Name()).Config(), dutP1.NewOCInterface(p1.Name(), dut))

	// Port2: shared physical interface with VLAN 10 (ATE2) and VLAN 20 (ATE5).
	p2Intf := &oc.Interface{
		Name:        ygot.String(p2.Name()),
		Description: ygot.String("DUT Port2"),
		Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
	}
	if deviations.InterfaceEnabled(dut) {
		p2Intf.Enabled = ygot.Bool(true)
	}
	ensureRoutedSubinterface0(dut, p2Intf)
	gnmi.Replace(t, dut, d.Interface(p2.Name()).Config(), p2Intf)

	batch := &gnmi.SetBatch{}
	for _, tc := range []struct {
		vlan int
		attr attrs.Attributes
	}{
		{vlan: vlanID10, attr: dutP2},
		{vlan: vlanID20, attr: dutP5},
	} {
		cfgplugins.AddSubInterface(t, dut, batch, p2Intf, subinterfaceData(tc.vlan, tc.attr))
		enableSubinterfaceIP(dut, p2Intf.GetSubinterface(uint32(tc.vlan)))
		// Re-batch after enableSubinterfaceIP so IPv4/IPv6 enabled leaves are pushed.
		gnmi.BatchReplace(batch, d.Interface(p2.Name()).Subinterface(uint32(tc.vlan)).Config(), p2Intf.GetSubinterface(uint32(tc.vlan)))
	}

	// Loopback0 for GUE Decap and Router ID
	loopbackIntfName := netutil.LoopbackInterface(t, dut, 0)
	lo0 := gnmi.OC().Interface(loopbackIntfName).Subinterface(0)
	ipv4Addrs := gnmi.LookupAll(t, dut, lo0.Ipv4().AddressAny().State())
	ipv6Addrs := gnmi.LookupAll(t, dut, lo0.Ipv6().AddressAny().State())
	if len(ipv4Addrs) == 0 && len(ipv6Addrs) == 0 {
		loop1 := dutLo0.NewOCInterface(loopbackIntfName, dut)
		loop1.Type = oc.IETFInterfaces_InterfaceType_softwareLoopback
		gnmi.Update(t, dut, d.Interface(loopbackIntfName).Config(), loop1)
	} else {
		if len(ipv4Addrs) > 0 {
			if v4, ok := ipv4Addrs[0].Val(); ok {
				dutLo0.IPv4 = v4.GetIp()
			}
		}
		if len(ipv6Addrs) > 0 {
			if v6, ok := ipv6Addrs[0].Val(); ok {
				dutLo0.IPv6 = v6.GetIp()
			}
		}
		t.Logf("Got DUT IPv4 loopback address: %v", dutLo0.IPv4)
		t.Logf("Got DUT IPv6 loopback address: %v", dutLo0.IPv6)
	}

	// LAG1 (Port3 and Port4): shared 2-member static LAG with VLAN 10 (ATE3) and VLAN 20 (ATE4).
	dutAggPorts := []*ondatra.Port{p3, p4}
	cfgplugins.DeleteAggregate(t, dut, aggID, dutAggPorts)
	aggData := &cfgplugins.DUTAggData{
		SubInterfaces: []*cfgplugins.DUTSubInterfaceData{
			subinterfaceData(vlanID10, dutLag1),
			subinterfaceData(vlanID20, dutLag2),
		},
		OndatraPorts: dutAggPorts,
		LagName:      aggID,
		AggType:      oc.IfAggregate_AggregationType_STATIC,
	}
	aggIntf := cfgplugins.NewAggregateInterface(t, dut, batch, aggData)
	for _, vlan := range []uint32{vlanID10, vlanID20} {
		sub := aggIntf.GetSubinterface(vlan)
		enableSubinterfaceIP(dut, sub)
		gnmi.BatchReplace(batch, d.Interface(aggID).Subinterface(vlan).Config(), sub)
	}
	if !deviations.RequireRoutedSubinterface0(dut) {
		aggIntf.DeleteSubinterface(0)
		gnmi.BatchDelete(batch, d.Interface(aggID).Subinterface(0).Config())
	}

	t.Cleanup(func() {
		cb := &gnmi.SetBatch{}
		defNI := deviations.DefaultNetworkInstance(dut)
		gnmi.BatchDelete(cb, d.NetworkInstance(defNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			ni := d.NetworkInstance(defNI)
			for _, vlan := range []uint32{vlanID10, vlanID20} {
				gnmi.BatchDelete(cb, ni.Interface(fmt.Sprintf("%s.%d", p2.Name(), vlan)).Config())
				gnmi.BatchDelete(cb, ni.Interface(fmt.Sprintf("%s.%d", aggID, vlan)).Config())
			}
		}
		for _, vlan := range []uint32{vlanID10, vlanID20} {
			gnmi.BatchDelete(cb, d.Interface(p2.Name()).Subinterface(vlan).Config())
		}
		for _, port := range dutAggPorts {
			gnmi.BatchDelete(cb, d.Interface(port.Name()).Ethernet().AggregateId().Config())
		}
		gnmi.BatchDelete(cb, d.Interface(aggID).Config())
		cb.Set(t, dut)
	})

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	cfgplugins.ConfigureLoadbalance(t, dut)

	// ISIS Configuration across Port1, Port2.10 (ATE2), LAG1.10 (ATE3), and passive Loopback0.
	p2SubIf := fmt.Sprintf("%s.%d", p2.Name(), vlanID10)
	aggSubIf := fmt.Sprintf("%s.%d", aggID, vlanID10)
	cfgISIS := cfgplugins.ISISConfigBasic{
		InstanceName: isisInstance,
		AreaAddress:  dutAreaAddress,
		SystemID:     dutSysID,
		AggID:        aggSubIf,
		Ports:        []*ondatra.Port{p1},
		LoopbackIntf: loopbackIntfName,
	}
	cfgplugins.NewISISBasic(t, batch, dut, cfgISIS)
	p2ISIS := &oc.NetworkInstance_Protocol_Isis_Interface{
		InterfaceId: ygot.String(p2SubIf),
		CircuitType: oc.Isis_CircuitType_POINT_TO_POINT,
		Enabled:     ygot.Bool(true),
	}
	gnmi.BatchUpdate(batch, d.NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis().Interface(p2SubIf).Config(), p2ISIS)

	cfgBGP := cfgplugins.BGPConfig{DutAS: dutAS, RouterID: dutP1.IPv4, ECMPMaxPath: ecmpMaxPath}
	dutBgpConf := cfgplugins.ConfigureDUTBGP(t, dut, batch, cfgBGP)
	if _, err := cfgplugins.ConfigureBGPRoutePolicy(t, batch, cfgplugins.BGPPolicyConfig{PolicyName: "ALLOW", StatementID: "10"}); err != nil {
		t.Fatalf("Failed to configure BGP Policy: %v", err)
	}
	configureDUTBGPNeighbors(t, dut, batch, dutBgpConf.Bgp)
	batch.Set(t, dut)

	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		defNI := deviations.DefaultNetworkInstance(dut)
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), defNI, 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), defNI, vlanID10)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), defNI, vlanID20)
		fptest.AssignToNetworkInstance(t, dut, aggID, defNI, vlanID10)
		fptest.AssignToNetworkInstance(t, dut, aggID, defNI, vlanID20)
		fptest.AssignToNetworkInstance(t, dut, loopbackIntfName, defNI, 0)
	}
	if deviations.ExplicitPortSpeed(dut) {
		for _, dp := range []*ondatra.Port{p1, p2, p3, p4} {
			fptest.SetPortSpeed(t, dp)
		}
	}

	return aggID
}

// aristaPayloadType maps OpenConfig payload type strings to Arista EOS CLI payload keywords.
func aristaPayloadType(dut *ondatra.DUTDevice, ipType string) string {
	if dut.Vendor() == ondatra.ARISTA && strings.EqualFold(ipType, "ipv4") {
		return "ip"
	}
	return ipType
}

// configureDutWithGueDecap configure DUT with decapsulation UDP port
func configureDutWithGueDecap(t *testing.T, dut *ondatra.DUTDevice, ipType string) {
	t.Logf("Configure DUT with decapsulation UDP port %v payload %s", decapPort, aristaPayloadType(dut, ipType))
	ocPFParams := defaultOcPolicyForwardingParams(t, dut, ipType)
	_, _, pf := cfgplugins.SetupPolicyForwardingInfraOC(ocPFParams.NetworkInstanceName)
	cfgplugins.DecapGroupConfigGue(t, dut, pf, ocPFParams)
	if !deviations.GueGreDecapUnsupported(dut) {
		// Update only PolicyForwarding so BGP, IS-IS, MPLS, and interfaces in the default network instance are preserved.
		gnmi.Update(t, dut, gnmi.OC().NetworkInstance(ocPFParams.NetworkInstanceName).PolicyForwarding().Config(), pf)
	}
}

func cleanupAristaGueDecapCLI(t *testing.T, dut *ondatra.DUTDevice, payloadType string) {
	t.Helper()
	if !deviations.GueGreDecapUnsupported(dut) || dut.Vendor() != ondatra.ARISTA {
		return
	}
	cfgplugins.RemoveDecapGroupGue(t, dut, defaultOcPolicyForwardingParams(t, dut, payloadType))
	helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("no ip decap-group type udp destination port %v payload %s\n", decapPort, aristaPayloadType(dut, payloadType)))
}

// configureDUTBGPNeighbors appends multiple BGP neighbor configurations to an existing BGP protocol on the DUT.
func configureDUTBGPNeighbors(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, bgp *oc.NetworkInstance_Protocol_Bgp) {
	t.Helper()
	neighbors := []cfgplugins.BGPNeighborConfig{
		{
			AteAS:        ate1AS,
			PortName:     dutP1.Name,
			NeighborIPv4: ateP1.IPv4,
			NeighborIPv6: ateP1.IPv6,
			IsLag:        false,
		},
		{
			AteAS:        ate5AS,
			PortName:     dutP5.Name,
			NeighborIPv4: ateP5.IPv4,
			NeighborIPv6: ateP5.IPv6,
			IsLag:        false,
		},
		{
			AteAS:        ate2AS,
			PortName:     dutP2.Name,
			NeighborIPv4: ateP2.IPv4,
			NeighborIPv6: ateP2.IPv6,
			IsLag:        false,
		},
		{
			AteAS:        ate3AS,
			PortName:     dutLag1.Name,
			NeighborIPv4: ateLag1.IPv4,
			NeighborIPv6: ateLag1.IPv6,
			IsLag:        true,
		},
		{
			AteAS:        ate4AS,
			PortName:     dutLag2.Name,
			NeighborIPv4: ateLag2.IPv4,
			NeighborIPv6: ateLag2.IPv6,
			IsLag:        true,
		},
	}
	for _, n := range neighbors {
		cfgplugins.AppendBGPNeighbor(t, dut, batch, bgp, n)
	}
}

// defaultOcPolicyForwardingParams provides default parameters for the generator, matching the values in the provided JSON example.
func defaultOcPolicyForwardingParams(t *testing.T, dut *ondatra.DUTDevice, ipType string) cfgplugins.OcPolicyForwardingParams {
	return cfgplugins.OcPolicyForwardingParams{
		NetworkInstanceName: deviations.DefaultNetworkInstance(dut),
		InterfaceID:         dut.Port(t, "port1").Name(),
		AppliedPolicyName:   policyName,
		TunnelIP:            dcapIP,
		GUEPort:             uint32(decapPort),
		IPType:              ipType,
		DecapProtocol:       aristaPayloadType(dut, ipType),
		Dynamic:             true,
	}
}

// configureATE builds and returns the OTG configuration for the 4-link ATE topology.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	ateConfig := gosnappi.NewConfig()

	ate1p1 := ate.Port(t, "port1")
	ate2p2 := ate.Port(t, "port2")
	ate3p3 := ate.Port(t, "port3")
	ate3p4 := ate.Port(t, "port4")

	ate1Port := ateConfig.Ports().Add().SetName(ate1p1.ID())
	ate2Port := ateConfig.Ports().Add().SetName(ate2p2.ID())

	// ATE Device 1 (Port1, EBGP + ISIS)
	configureATEDevice(t, ateConfig, ate1Port, ateP1, dutP1, ate1AS, loopbackPfxLen, true, true, true, 0, host1IPv4Start, host1IPv6Start, ate1LoopbackIP, ateSysID+"1")
	// ATE Device 2 (Port2 VLAN 10, IBGP + ISIS)
	configureATEDevice(t, ateConfig, ate2Port, ateP2, dutP2, ate2AS, loopbackPfxLen, false, false, true, vlanID10, host2IPv4Start, host2IPv6Start, ate1LoopbackIP, ateSysID+"2")
	// ATE Device 5 (Port2 VLAN 20, EBGP)
	configureATEDevice(t, ateConfig, ate2Port, ateP5, dutP5, ate5AS, loopbackPfxLen, true, false, false, vlanID20, host4IPv4Start, host4IPv6Start, ate1LoopbackIP, ateSysID+"4")

	// Single 2-member OTG Static LAG on Port3 and Port4 carrying VLAN 10 (ATE3) and VLAN 20 (ATE4).
	lag := ateConfig.Lags().Add().SetName(lagName)
	lag.Protocol().Static().SetLagId(1)
	for i, p := range []*ondatra.Port{ate3p3, ate3p4} {
		port := ateConfig.Ports().Add().SetName(p.ID())
		mac, err := incrementMAC(ateLag1.MAC, i+1)
		if err != nil {
			t.Fatal(err)
		}
		lag.Ports().Add().SetPortName(port.Name()).Ethernet().SetMac(mac).SetName("LAGMember" + strconv.Itoa(i+1))
	}

	// ATE3 (LAG1 VLAN 10, IBGP + ISIS + H2 + H3)
	configureLAGDevice(t, ateConfig, ateLag1, dutLag1, ate3AS, false, true, lagName, vlanID10, host2IPv4Start, host2IPv6Start, host3IPv4Start)
	// ATE4 (LAG1 VLAN 20, EBGP + H4)
	configureLAGDevice(t, ateConfig, ateLag2, dutLag2, ate4AS, true, false, lagName, vlanID20, host4IPv4Start, host4IPv6Start, "")
	return ateConfig
}

// configureATEDevice configures a standalone or VLAN-tagged OTG peer along with the associated protocols.
func configureATEDevice(t *testing.T, cfg gosnappi.Config, port gosnappi.Port, atePort, dutPort attrs.Attributes, asn, loopbackPrefixLen uint32, isEBGP, loopbacks, isisConfig bool, vlanID uint32, hostPrefixV4, hostPrefixV6, loopbackPrefix, sysID string) {
	t.Helper()
	var peerTypeV4 gosnappi.BgpV4PeerAsTypeEnum
	var peerTypeV6 gosnappi.BgpV6PeerAsTypeEnum

	dev := cfg.Devices().Add().SetName(atePort.Name)
	eth := dev.Ethernets().Add().SetName(atePort.Name + "Eth").SetMac(atePort.MAC)
	eth.Connection().SetPortName(port.Name())
	if vlanID != 0 {
		eth.Vlans().Add().SetName(fmt.Sprintf("%s.vlan%d", atePort.Name, vlanID)).SetId(vlanID)
	}

	ip4 := eth.Ipv4Addresses().Add().SetName(atePort.Name + ".IPv4")
	ip4.SetAddress(atePort.IPv4).SetGateway(dutPort.IPv4).SetPrefix(uint32(atePort.IPv4Len))

	ip6 := eth.Ipv6Addresses().Add().SetName(atePort.Name + ".IPv6")
	ip6.SetAddress(atePort.IPv6).SetGateway(dutPort.IPv6).SetPrefix(uint32(atePort.IPv6Len))

	bgp := dev.Bgp().SetRouterId(atePort.IPv4)
	if isEBGP {
		peerTypeV4 = gosnappi.BgpV4PeerAsType.EBGP
		peerTypeV6 = gosnappi.BgpV6PeerAsType.EBGP
	} else {
		peerTypeV4 = gosnappi.BgpV4PeerAsType.IBGP
		peerTypeV6 = gosnappi.BgpV6PeerAsType.IBGP
	}

	bgpV4 := bgp.Ipv4Interfaces().Add().SetIpv4Name(ip4.Name())
	v4Peer := bgpV4.Peers().Add().SetName(atePort.Name + ".BGPv4.Peer").SetPeerAddress(dutPort.IPv4).SetAsNumber(asn).SetAsType(peerTypeV4)

	bgpV6 := bgp.Ipv6Interfaces().Add().SetIpv6Name(ip6.Name())
	v6Peer := bgpV6.Peers().Add().SetName(atePort.Name + ".BGPv6.Peer").SetPeerAddress(dutPort.IPv6).SetAsNumber(asn).SetAsType(peerTypeV6)

	// Advertise host routes
	addBGPRoutes(v4Peer.V4Routes().Add(), atePort.Name+".Host.v4", hostPrefixV4, advertisedIPv4PfxLen, flowCount, ip4.Address())
	addBGPRoutes(v6Peer.V6Routes().Add(), atePort.Name+".Host.v6", hostPrefixV6, advertisedIPv6PfxLen, flowCount, ip6.Address())

	if loopbacks {
		addBGPRoutes(v4Peer.V4Routes().Add(), atePort.Name+".Loopbacks.v4", loopbackPrefix, loopbackPrefixLen, flowCount, ip4.Address())
	}
	if isisConfig {
		configureISIS(dev, ip4.Address(), eth.Name(), []string{atePort.IPv4 + "/" + strconv.Itoa(plenIPv4)}, []string{atePort.IPv6 + "/" + strconv.Itoa(plenIPv6)}, sysID)
	}
}

// configureLAGDevice configures a VLAN-tagged OTG peer on an existing OTG LAG along with the associated protocols.
func configureLAGDevice(t *testing.T, ateConfig gosnappi.Config, lagAttrs attrs.Attributes, dutAttrs attrs.Attributes, asn uint32, isEBGP, isISIS bool, lagName string, vlanID uint32, hostPrefixV4, hostPrefixV6, host3PrefixV4 string) {
	t.Helper()
	devPrefix := fmt.Sprintf("%s.vlan%d", lagName, vlanID)
	dev := ateConfig.Devices().Add().SetName(devPrefix + ".Dev")
	eth := dev.Ethernets().Add().SetName(fmt.Sprintf("%sEth-%s", lagAttrs.Name, devPrefix)).SetMac(lagAttrs.MAC)
	eth.Connection().SetLagName(lagName)
	if vlanID != 0 {
		eth.Vlans().Add().SetName(devPrefix + ".Vlan").SetId(vlanID)
	}

	ipv4 := eth.Ipv4Addresses().Add().SetName(lagAttrs.Name + ".IPv4")
	ipv4.SetAddress(lagAttrs.IPv4).SetGateway(dutAttrs.IPv4).SetPrefix(uint32(lagAttrs.IPv4Len))

	ipv6 := eth.Ipv6Addresses().Add().SetName(lagAttrs.Name + ".IPv6")
	ipv6.SetAddress(lagAttrs.IPv6).SetGateway(dutAttrs.IPv6).SetPrefix(uint32(lagAttrs.IPv6Len))

	bgp := dev.Bgp().SetRouterId(lagAttrs.IPv4)
	peerTypeV4 := gosnappi.BgpV4PeerAsType.IBGP
	peerTypeV6 := gosnappi.BgpV6PeerAsType.IBGP
	if isEBGP {
		peerTypeV4 = gosnappi.BgpV4PeerAsType.EBGP
		peerTypeV6 = gosnappi.BgpV6PeerAsType.EBGP
	}

	bgpV4 := bgp.Ipv4Interfaces().Add().SetIpv4Name(ipv4.Name())
	v4Peer := bgpV4.Peers().Add().SetName(lagAttrs.Name + ".BGPv4.Peer").SetPeerAddress(dutAttrs.IPv4).SetAsNumber(asn).SetAsType(peerTypeV4)

	bgpV6 := bgp.Ipv6Interfaces().Add().SetIpv6Name(ipv6.Name())
	v6Peer := bgpV6.Peers().Add().SetName(lagAttrs.Name + ".BGPv6.Peer").SetPeerAddress(dutAttrs.IPv6).SetAsNumber(asn).SetAsType(peerTypeV6)

	if host3PrefixV4 != "" {
		addBGPRoutes(v4Peer.V4Routes().Add(), ateLag1.Name+".Host2.v4", hostPrefixV4, advertisedIPv4PfxLen, flowCount, ipv4.Address())
		addBGPRoutes(v6Peer.V6Routes().Add(), ateLag1.Name+".Host2.v6", hostPrefixV6, advertisedIPv6PfxLen, flowCount, ipv6.Address())
		addBGPRoutes(v4Peer.V4Routes().Add(), ateLag1.Name+".Host3.v4", host3PrefixV4, advertisedIPv4PfxLen, flowCount, ipv4.Address())
	} else {
		addBGPRoutes(v4Peer.V4Routes().Add(), ateLag2.Name+".Host4.v4", hostPrefixV4, advertisedIPv4PfxLen, flowCount, ipv4.Address())
		addBGPRoutes(v6Peer.V6Routes().Add(), ateLag2.Name+".Host4.v6", hostPrefixV6, advertisedIPv6PfxLen, flowCount, ipv6.Address())
	}
	if isISIS {
		isis3LoopbackV4Net := []string{ate3Lo.IPv4 + "/" + strconv.Itoa(int(ate3Lo.IPv4Len))}
		isis3LoopbackV6Net := []string{ate3Lo.IPv6 + "/" + strconv.Itoa(int(ate3Lo.IPv6Len))}
		configureISIS(dev, ipv4.Address(), eth.Name(), append(isis3LoopbackV4Net, ateLag1.IPv4+"/"+strconv.Itoa(int(plenIPv4))), append(isis3LoopbackV6Net, ateLag1.IPv6+"/"+strconv.Itoa(int(plenIPv6))), ateSysID+"3")
	}
}

// addBGPRoutes adds BGP route advertisements to an ATE device.
func addBGPRoutes[R any](routes R, name, startAddress string, prefixLen, count uint32, nextHop string) {
	switch r := any(routes).(type) {
	case gosnappi.BgpV4RouteRange:
		r.SetName(name).SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL).SetNextHopIpv4Address(nextHop)
		r.Addresses().Add().SetAddress(startAddress).SetPrefix(prefixLen).SetCount(count)
	case gosnappi.BgpV6RouteRange:
		r.SetName(name).SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL).SetNextHopIpv6Address(nextHop)
		r.Addresses().Add().SetAddress(startAddress).SetPrefix(prefixLen).SetCount(count)
	}
}

// configureISIS adds ISIS configuration to an ATE device.
func configureISIS(dev gosnappi.Device, routerID, ifName string, ipv4Nets, ipv6Nets []string, dutsysID string) {
	isis := dev.Isis().SetName(dev.Name() + ".ISIS").SetSystemId(dutsysID)
	isis.Basic().SetIpv4TeRouterId(routerID).SetHostname(dev.Name())

	// ISIS Interface Config
	isis.Interfaces().Add().SetEthName(ifName).SetName(dev.Name() + "IsisInt").SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT)

	// Advertise IPv4 routes
	for i, net := range ipv4Nets {
		parts := strings.Split(net, "/")
		addr := parts[0]
		prefix, _ := strconv.Atoi(parts[1])
		isis.V4Routes().Add().SetName(fmt.Sprintf("%s.isis.v4net%d", dev.Name(), i)).Addresses().Add().SetAddress(addr).SetPrefix(uint32(prefix))
	}

	// Advertise IPv6 routes
	for i, net := range ipv6Nets {
		parts := strings.Split(net, "/")
		addr := parts[0]
		prefix, _ := strconv.Atoi(parts[1])
		isis.V6Routes().Add().SetName(fmt.Sprintf("%s.isis.v6net%d", dev.Name(), i)).Addresses().Add().SetAddress(addr).SetPrefix(uint32(prefix))
	}
}

// Validate all BGP neighbors are in ESTABLISHED state
func checkBgpStatus(t *testing.T, dut *ondatra.DUTDevice, neighbors []Neighbor) {
	t.Helper()
	t.Log("Verifying BGP neighbor sessions (IPv4 and IPv6)")

	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()

	for idx, nbr := range neighbors {
		t.Logf("Checking BGP IPv4 neighbor %s (Neighbor %d)", nbr.IPv4, idx+1)
		nbrPath := bgpPath.Neighbor(nbr.IPv4)

		_, ok := gnmi.Watch(t, dut, nbrPath.SessionState().State(), 2*time.Minute,
			func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
				currState, present := val.Val()
				return present && currState == oc.Bgp_Neighbor_SessionState_ESTABLISHED
			}).Await(t)
		if !ok {
			fptest.LogQuery(t, "BGP IPv4 state", nbrPath.State(), gnmi.Get(t, dut, nbrPath.State()))
			t.Fatalf("BGP IPv4 session to neighbor %s not ESTABLISHED as expected", nbr.IPv4)
		}
		t.Logf("BGP IPv4 neighbor %s ESTABLISHED", nbr.IPv4)

		t.Logf("Checking BGP IPv6 neighbor %s (Neighbor %d)", nbr.IPv6, idx+1)
		nbrPathv6 := bgpPath.Neighbor(nbr.IPv6)

		_, ok = gnmi.Watch(t, dut, nbrPathv6.SessionState().State(), 2*time.Minute,
			func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
				currState, present := val.Val()
				return present && currState == oc.Bgp_Neighbor_SessionState_ESTABLISHED
			}).Await(t)
		if !ok {
			fptest.LogQuery(t, "BGP IPv6 state", nbrPathv6.State(), gnmi.Get(t, dut, nbrPathv6.State()))
			t.Fatalf("BGP IPv6 session to neighbor %s not ESTABLISHED as expected", nbr.IPv6)
		}
		t.Logf("BGP IPv6 neighbor %s ESTABLISHED", nbr.IPv6)
	}

	t.Log("All BGP IPv4 and IPv6 neighbors are ESTABLISHED.")
}

// incrementMAC takes a MAC address in string form (e.g., "02:42:ac:11:00:02") and increments it by the given integer offset `i`.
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

// configureFlows configure traffic streams as per the provided input.
func configureFlows(t *testing.T, otgConfig gosnappi.Config, flowPrefix, macAddress string, dstPorts []string, incr int, immediateHeader bool) gosnappi.Flow {
	t.Helper()
	flowName := flowPrefix + "Flow-" + strconv.Itoa(incr)
	t.Logf("Adding Traffic Stream: %s", flowName)
	flow := otgConfig.Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	flow.TxRx().Port().SetTxName(otgConfig.Ports().Items()[0].Name()).SetRxNames(dstPorts)
	flow.Size().SetFixed(trafficFrameSize)
	flow.Duration().FixedPackets().SetPackets(fixedPackets)
	flow.Rate().SetPercentage(ratePercent)
	eth := flow.Packet().Add().Ethernet()
	eth.Src().SetValue(ateP1.MAC)
	eth.Dst().SetValue(macAddress)

	ipOuter := flow.Packet().Add().Ipv4()
	ipOuter.Src().SetValue(ateP1.IPv4)
	if incr == 11 || incr == 12 {
		ipOuter.Dst().SetValue(ateP2.IPv4)
	} else if immediateHeader {
		ipOuter.Dst().SetValue(ateP2.IPv4)
	} else {
		ipOuter.Dst().SetValue(dcapIP)
	}
	udpOuter := flow.Packet().Add().Udp()
	if immediateHeader {
		udpOuter.SrcPort().SetValue(UDPSrcPort)
	} else {
		udpOuter.SrcPort().Increment().SetStart(UDPSrcPort).SetStep(1).SetCount(outerSrcPortCount)
	}
	if incr == 13 || incr == 14 {
		udpOuter.DstPort().SetValue(UDPDstPortNeg)
	} else {
		udpOuter.DstPort().SetValue(UDPDstPort)
	}

	// Flow-specific configuration from image table
	switch incr {
	case 1, 6:
		// Middle MPLS + IPv4 UDP for GUE
		mpls := flow.Packet().Add().Mpls()
		mpls.Label().SetValue(mplsLabel) // Example label

		ipMiddle := flow.Packet().Add().Ipv4()
		ipMiddle.Src().SetValue(ate1LoopbackIP)
		ipMiddle.Dst().SetValue(ateLag1.IPv4)

		udpMiddle := flow.Packet().Add().Udp()
		if immediateHeader {
			udpMiddle.SrcPort().SetValue(UDPSrcPort - 1)
		} else {
			udpMiddle.SrcPort().Increment().SetStart(UDPSrcPort - 1).SetStep(1).SetCount(10)
		}
		udpMiddle.DstPort().SetValue(UDPDstPort)

		if incr == 1 {
			ipInner := flow.Packet().Add().Ipv4()
			ipInner.Src().SetValue(constH1v4)
			ipInner.Dst().SetValue(constH3v4)
		} else {
			ipInner := flow.Packet().Add().Ipv6()
			ipInner.Src().SetValue(constH1v6)
			ipInner.Dst().SetValue(constH3v6)
		}
		tcp := flow.Packet().Add().Tcp()
		tcp.SrcPort().SetValue(testSrcPort)
		tcp.DstPort().SetValue(testDstPort)
	case 2, 4:
		ipInner := flow.Packet().Add().Ipv4()
		ipInner.Src().SetValue(constH1v4)
		if incr == 2 {
			ipInner.Dst().SetValue(constH2v4)
		} else {
			ipInner.Dst().SetValue(constH4v4)
		}
		udp := flow.Packet().Add().Udp()
		udp.SrcPort().Increment().SetStart(testSrcPort).SetStep(1).SetCount(10)
		udp.DstPort().SetValue(testDstPort)
	case 3, 5:
		ipInner := flow.Packet().Add().Ipv4()
		ipInner.Src().SetValue(constH1v4)
		if incr == 3 {
			ipInner.Dst().SetValue(constH2v4)
		} else {
			ipInner.Dst().SetValue(constH4v4)
		}
		tcp := flow.Packet().Add().Tcp()
		tcp.SrcPort().Increment().SetStart(testSrcPort).SetStep(1).SetCount(10)
		tcp.DstPort().SetValue(testDstPort)
	case 7, 9:
		ipInner := flow.Packet().Add().Ipv6()
		ipInner.Src().SetValue(constH1v6)
		if incr == 7 {
			ipInner.Dst().SetValue(constH2v6)
		} else {
			ipInner.Dst().SetValue(constH4v6)
		}
		udp := flow.Packet().Add().Udp()
		udp.SrcPort().Increment().SetStart(UDPSrcPort - 1).SetStep(1).SetCount(10)
		udp.DstPort().SetValue(UDPSrcPort - 2)
	case 8, 10:
		ipInner := flow.Packet().Add().Ipv6()
		ipInner.Src().SetValue(constH1v6)
		if incr == 8 {
			ipInner.Dst().SetValue(constH2v6)
		} else {
			ipInner.Dst().SetValue(constH4v6)
		}
		tcp := flow.Packet().Add().Tcp()
		tcp.SrcPort().Increment().SetStart(testSrcPort).SetStep(1).SetCount(10)
		tcp.DstPort().SetValue(testDstPort)
	case 11, 12, 13, 14:
		ipInner := flow.Packet().Add().Ipv6()
		ipInner.Src().SetValue(constH1v6)
		ipInner.Dst().SetValue(constH4v6)
		tcp := flow.Packet().Add().Tcp()
		tcp.SrcPort().SetValue(testSrcPort)
		tcp.DstPort().SetValue(testDstPort)
	}
	return flow
}

func startFlows(t *testing.T, ate *ondatra.ATEDevice, flowNames []string) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(gosnappi.StateTrafficFlowTransmitState.START)
	ate.OTG().SetControlState(t, cs)
}

func stopFlows(t *testing.T, ate *ondatra.ATEDevice, flowNames []string) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames(flowNames).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
	ate.OTG().SetControlState(t, cs)

	for _, flowName := range flowNames {
		_, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flowName).Transmit().State(), 15*time.Second, func(val *ygnmi.Value[bool]) bool {
			txState, present := val.Val()
			return present && !txState
		}).Await(t)
		if !ok {
			t.Logf("Flow %s did not transition to stopped state within timeout", flowName)
		}
	}
}

func snapshotPortRxFrames(t *testing.T, ate *ondatra.ATEDevice, rxPorts []string) map[string]uint64 {
	t.Helper()
	beforeRx := make(map[string]uint64, len(rxPorts))
	for _, portName := range rxPorts {
		beforeRx[portName] = gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(portName).Counters().InFrames().State())
	}
	return beforeRx
}

func computePortRxDelta(t *testing.T, ate *ondatra.ATEDevice, rxPorts []string, beforeRx map[string]uint64) map[string]uint64 {
	t.Helper()
	deltaRx := make(map[string]uint64, len(rxPorts))
	for _, portName := range rxPorts {
		after := gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(portName).Counters().InFrames().State())
		if after >= beforeRx[portName] {
			deltaRx[portName] = after - beforeRx[portName]
		}
	}
	return deltaRx
}

// verifyFlowTraffic validate the traffic stream counts.
func verifyFlowTraffic(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, flowName string) bool {
	t.Helper()
	otgutils.LogFlowMetrics(t, ate.OTG(), config)
	otgutils.LogLAGMetrics(t, ate.OTG(), config)
	countersPath := gnmi.OTG().Flow(flowName).Counters()
	txRate := gnmi.Get(t, ate.OTG(), countersPath.OutPkts().State())
	if txRate == 0 {
		t.Errorf("Flow %q: TX packets is 0", flowName)
		return false
	}
	minTx := uint64(0)
	if txRate > tolerance {
		minTx = txRate - tolerance
	}
	isWithinTolerance := func(v uint64) bool {
		return v >= minTx && v <= txRate+tolerance
	}
	txVal, ok := gnmi.Watch(t, ate.OTG(), countersPath.OutPkts().State(), timeout,
		func(val *ygnmi.Value[uint64]) bool {
			v, present := val.Val()
			return val.IsPresent() && present && isWithinTolerance(v)
		}).Await(t)

	if !ok {
		t.Errorf("Flow %q: TX did not reach expected count (%d)", flowName, txRate)
		return false
	}

	// Wait for RX to match TX within tolerance
	rxVal, ok := gnmi.Watch(t, ate.OTG(), countersPath.InPkts().State(), timeout,
		func(val *ygnmi.Value[uint64]) bool {
			v, present := val.Val()
			return val.IsPresent() && present && isWithinTolerance(v)
		}).Await(t)

	if !ok {
		t.Errorf("Flow %q: RX packets did not match expected TX count (%d)", flowName, txRate)
		return false
	}

	txPkts, _ := txVal.Val()
	rxPkts, _ := rxVal.Val()
	t.Logf("Flow %q: TX=%d, RX=%d", flowName, txPkts, rxPkts)
	return true
}

// testLoadBalance verifies intra-LAG traffic split across the physical LAG member ports.
func testLoadBalance(t *testing.T, lagMemberPorts []string, deltaRx map[string]uint64) []uint64 {
	t.Helper()
	rxs := make([]uint64, len(lagMemberPorts))
	var total uint64
	for idx, portName := range lagMemberPorts {
		inFrames := deltaRx[portName]
		rxs[idx] = inFrames
		total += inFrames
	}
	if total == 0 {
		t.Fatalf("LAG1 member ports %v received 0 frames", lagMemberPorts)
	}
	for idx, rx := range rxs {
		rxs[idx] = (rx * 100) / total
	}
	return rxs
}

// countRxPkts validates whether the received packet count on a given Rx port is within the expected load-balancing range.
func countRxPkts(t *testing.T, ate *ondatra.ATEDevice, flow gosnappi.Flow, rxPort string, deltaRx map[string]uint64) {
	t.Helper()
	if rxPort != "" {
		// Constants for lower and upper bounds as percentage of total flow (e.g., 30% to 80%)
		const lowerPct = 30
		const upperPct = 81

		// Fetch flow-level InPkts
		flowMetrics := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flow.Name()).State())
		flowInFrames := flowMetrics.GetCounters().GetInPkts()

		portFrames := deltaRx[rxPort]

		// Calculate thresholds
		lowerBound := (flowInFrames * lowerPct) / 100
		upperBound := (flowInFrames * upperPct) / 100

		if portFrames >= lowerBound && portFrames <= upperBound {
			t.Logf("Port %s received %d delta frames (all rx ports: %v) within expected range [%d - %d] for flow %s: Load Balance Success", rxPort, portFrames, deltaRx, lowerBound, upperBound, flow.Name())
		} else {
			t.Errorf("Port %s received %d delta frames (all rx ports: %v) out of expected range [%d - %d] for flow %s: Load Balance Failed", rxPort, portFrames, deltaRx, lowerBound, upperBound, flow.Name())
		}
	}
}

// verifyTrafficFlowNegCase checks whether the observed packet loss for a flow is within acceptable tolerance.
func verifyTrafficFlowNegCase(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, flow gosnappi.Flow) bool {
	t.Helper()
	otgutils.LogFlowMetrics(t, ate.OTG(), config)
	rxPkts := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flow.Name()).Counters().InPkts().State())
	txPkts := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State())
	if txPkts == 0 {
		return true
	}
	lostPkt := txPkts - rxPkts
	if got := (lostPkt * 100 / txPkts); got >= tolerance {
		return false
	}
	return true
}

// verifySinglePathTraffic validates that traffic follows a single physical egress port without load balancing.
func verifySinglePathTraffic(t *testing.T, ate *ondatra.ATEDevice, otgConfig gosnappi.Config, flowNames []string, deltaRx map[string]uint64) {
	t.Helper()
	otgutils.LogFlowMetrics(t, ate.OTG(), otgConfig)
	otgutils.LogPortMetrics(t, ate.OTG(), otgConfig)
	port2Name := ate.Port(t, "port2").ID()
	port3Name := ate.Port(t, "port3").ID()
	port4Name := ate.Port(t, "port4").ID()

	var totalTx uint64
	for _, flowName := range flowNames {
		totalTx += gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).Counters().OutPkts().State())
	}
	if totalTx == 0 {
		t.Fatalf("Expected transmitted packets for flows %v, got 0", flowNames)
	}
	// Threshold of 0.01% (minimum 100 frames) ignores background BGP/IS-IS control frames on idle paths.
	activeThreshold := totalTx / 10000
	if activeThreshold < 100 {
		activeThreshold = 100
	}

	var totalRx uint64
	activePaths := 0
	for _, port := range []string{port2Name, port3Name, port4Name} {
		rxPkts := deltaRx[port]
		totalRx += rxPkts
		t.Logf("Port %s received %d delta frames (threshold %d)", port, rxPkts, activeThreshold)
		if rxPkts > activeThreshold {
			activePaths++
		}
	}
	// Allow up to 0.1% loss (minimum tolerance frames) to catch significant drops while ignoring minor transient loss.
	maxLoss := totalTx / 1000
	if maxLoss < tolerance {
		maxLoss = tolerance
	}
	if totalRx+maxLoss < totalTx {
		t.Fatalf("Significant packet loss detected: totalRx=%d, totalTx=%d (max allowed loss %d)", totalRx, totalTx, maxLoss)
	}
	if activePaths != 1 {
		t.Fatalf("Expected traffic to follow a single path (activePaths == 1), got %d active paths", activePaths)
	}
	t.Logf("PASS: All traffic followed a single path as expected (totalTx=%d, totalRx=%d)", totalTx, totalRx)
}
