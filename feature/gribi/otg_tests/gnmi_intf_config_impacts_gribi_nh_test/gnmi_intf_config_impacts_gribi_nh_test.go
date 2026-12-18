// Copyright 2025 Google LLC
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

// Package gnmi_intf_config_impacts_gribi_nh_test implements TE-1.7 of the gRIBI
// test plan: verifying that gNMI interface configuration changes (admin
// state, MTU) to an interface used by an active gRIBI NextHop are handled
// gracefully.
package gnmi_intf_config_impacts_gribi_nh_test

import (
	"context"
	"fmt"
	"math"
	"net"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/iputil"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	gribiclient "github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	nh2ID  = 10
	nh3ID  = 11
	nh4ID  = 12
	nhg1ID = 100

	nhDownID  = 20
	nhgDownID = 20

	// Port2-only NHG for TE-1.7.4, kept separate so it doesn't depend on TE-1.7.3's outcome.
	nhgPort2OnlyID = 30

	numV4Routes = 1000
	numV6Routes = 1000

	ipv4BaseRoute = "203.0.113.1"
	ipv6BaseRoute = "2001:db8:a::1"
	ipv4NegRoute  = "203.0.113.255"
	ipv4MTURoute  = "203.0.113.254"

	flowECMPv4Name  = "flowECMPv4"
	flowECMPv6Name  = "flowECMPv6"
	flowNegDownName = "flowNegDown"
	flowMTUName     = "flowMTU"

	trafficPPS    = 1000
	monitorWindow = 30 * time.Second
	awaitTimeout  = time.Minute
	// ECMP/FIB reconvergence after an admin-state flap can take longer than awaitTimeout on some platforms.
	reconvergeTimeout = 3 * time.Minute
	// ASIC-level FIB reconvergence lag not reflected by oper-status.
	convergeSettle = 10 * time.Second

	mtuDefault   = 1500
	mtuJumbo     = 9000
	pktSizeLarge = 1500
	// Smallest MTU valid for IPv6 (RFC 8200); some targets require IPv4 and IPv6 MTU to match.
	mtuTooSmall            = 1280
	mtuCiscoDefault uint16 = 1514

	lossTolerancePct = 1.0

	// Loose bound: only catches gross ECMP imbalance, since real hashing is never even.
	ecmpHashTolerancePct = 40.0

	// Used only with the GRIBIMACOverrideStaticARPStaticRoute deviation.
	magicMac   = "02:00:00:00:00:01"
	magicMacXR = "0200.0000.0001"
)

type portPair struct {
	name string
	dut  attrs.Attributes
	ate  attrs.Attributes
}

var portPairs = []portPair{
	{
		name: "port1",
		dut:  attrs.Attributes{Desc: "DUT Port 1", IPv4: "192.0.2.1", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:1::1", IPv6Len: ipv6PrefixLen},
		ate:  attrs.Attributes{Name: "port1", MAC: "02:00:01:01:01:01", IPv4: "192.0.2.2", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:1::2", IPv6Len: ipv6PrefixLen},
	},
	{
		name: "port2",
		dut:  attrs.Attributes{Desc: "DUT Port 2", IPv4: "198.51.100.1", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:2::1", IPv6Len: ipv6PrefixLen},
		ate:  attrs.Attributes{Name: "port2", MAC: "02:00:02:01:01:01", IPv4: "198.51.100.2", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:2::2", IPv6Len: ipv6PrefixLen},
	},
	{
		name: "port3",
		dut:  attrs.Attributes{Desc: "DUT Port 3", IPv4: "198.51.100.5", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:3::1", IPv6Len: ipv6PrefixLen},
		ate:  attrs.Attributes{Name: "port3", MAC: "02:00:03:01:01:01", IPv4: "198.51.100.6", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:3::2", IPv6Len: ipv6PrefixLen},
	},
	{
		name: "port4",
		dut:  attrs.Attributes{Desc: "DUT Port 4", IPv4: "198.51.100.9", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:4::1", IPv6Len: ipv6PrefixLen},
		ate:  attrs.Attributes{Name: "port4", MAC: "02:00:04:01:01:01", IPv4: "198.51.100.10", IPv4Len: ipv4PrefixLen, IPv6: "2001:db8:4::2", IPv6Len: ipv6PrefixLen},
	},
}

// One destination per port so a down port leaves only its own NH unresolvable.
var magicIPByPort = map[string]string{
	"port2": "198.18.0.2",
	"port3": "198.18.0.3",
	"port4": "198.18.0.4",
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestGNMIIntfConfigImpactsGRIBINH(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	ni := deviations.DefaultNetworkInstance(dut)

	configureDUT(t, dut)
	top := configureATE(t, ate)
	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")

	dstMac := gnmi.Get(t, ate.OTG(), gnmi.OTG().Interface(portPairs[0].ate.Name+".Eth").Ipv4Neighbor(portPairs[0].dut.IPv4).LinkLayerAddress().State())
	configureFlows(t, ate, top, dstMac)
	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")

	client := &gribi.Client{DUT: dut, FIBACK: !deviations.GRIBIRIBAckOnly(dut), Persistence: true}
	if err := client.Start(t); err != nil {
		t.Fatalf("gRIBI client could not start: %v", err)
	}
	defer client.Close(t)
	defer client.FlushAll(t)
	client.BecomeLeader(t)
	client.FlushAll(t)

	programECMPBaseline(t, dut, client, ni)
	verifyAFTCoverage(t, dut, ni)

	defer ate.OTG().StopTraffic(t)
	// flowNegDown/flowMTU start in their own subtests; flowMTU would otherwise skew ECMP checks.
	setFlowTransmit(t, ate, gosnappi.StateTrafficFlowTransmitState.START, flowECMPv4Name, flowECMPv6Name)
	defer restorePort2State(t, dut)

	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")

	t.Run("TE-1.7.1: Port Admin State Bounce Impact on gRIBI NextHop", func(t *testing.T) {
		testPortAdminStateBounce(t, dut, ate, ni, p2, p3, p4)
	})

	t.Run("TE-1.7.2: MTU Change Impact on gRIBI NextHop", func(t *testing.T) {
		testMTUChange(t, dut, ate, p2, p3, p4)
	})

	t.Run("TE-1.7.3: Negative Test: Program gRIBI Route on Admin DOWN Interface", func(t *testing.T) {
		testNHOnDownInterface(t, dut, ate, ni, p2)
	})

	t.Run("TE-1.7.4: Negative Test: MTU Smaller Than Packet Size", func(t *testing.T) {
		testMTUSmallerThanPacket(t, dut, ate, p2)
	})
}

func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	d := gnmi.OC()
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	for _, pp := range portPairs {
		p := dut.Port(t, pp.name)
		// Update, not Replace, so non-OC baseline config such as "no switchport" survives.
		gnmi.Update(t, dut, d.Interface(p.Name()).Config(), pp.dut.NewOCInterface(p.Name(), dut))
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, p.Name(), deviations.DefaultNetworkInstance(dut), 0)
			t.Cleanup(func() {
				gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Interface(p.Name()+".0").Config())
			})
		}
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, p)
		}
	}
}

func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	for _, pp := range portPairs {
		ateAttr := pp.ate
		dutAttr := pp.dut
		ateAttr.AddToOTG(top, ate.Port(t, pp.name), &dutAttr)
	}
	return top
}

func setFlowTransmit(t *testing.T, ate *ondatra.ATEDevice, state gosnappi.StateTrafficFlowTransmitStateEnum, flowNames ...string) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetState(state).SetFlowNames(flowNames)
	ate.OTG().SetControlState(t, cs)
}

func configureFlows(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config, dstMac string) {
	t.Helper()
	srcPort := ate.Port(t, "port1")
	src := portPairs[0].ate
	p2 := ate.Port(t, "port2").ID()
	p3 := ate.Port(t, "port3").ID()
	p4 := ate.Port(t, "port4").ID()

	newFlow := func(name string, rxPorts ...string) gosnappi.Flow {
		f := top.Flows().Add().SetName(name)
		f.Metrics().SetEnable(true)
		f.Duration().Continuous()
		f.Rate().SetPps(trafficPPS)
		f.TxRx().Port().SetTxName(srcPort.ID()).SetRxNames(rxPorts)
		eth := f.Packet().Add().Ethernet()
		eth.Src().SetValue(src.MAC)
		eth.Dst().SetValue(dstMac)
		return f
	}

	v4 := newFlow(flowECMPv4Name, p2, p3, p4)
	ip4 := v4.Packet().Add().Ipv4()
	ip4.Src().SetValue(src.IPv4)
	ip4.Dst().Increment().SetStart(ipv4BaseRoute).SetStep("0.0.0.1").SetCount(numV4Routes)

	v6 := newFlow(flowECMPv6Name, p2, p3, p4)
	ip6 := v6.Packet().Add().Ipv6()
	ip6.Src().SetValue(src.IPv6)
	ip6.Dst().Increment().SetStart(ipv6BaseRoute).SetStep("::1").SetCount(numV6Routes)

	neg := newFlow(flowNegDownName, p2)
	ipNeg := neg.Packet().Add().Ipv4()
	ipNeg.Src().SetValue(src.IPv4)
	ipNeg.Dst().SetValue(ipv4NegRoute)

	mtu := newFlow(flowMTUName, p2)
	mtu.Size().SetFixed(pktSizeLarge)
	ipMTU := mtu.Packet().Add().Ipv4()
	ipMTU.Src().SetValue(src.IPv4)
	ipMTU.Dst().SetValue(ipv4MTURoute)
	// Without DF the DUT fragments the oversize packets instead of dropping them.
	ipMTU.DontFragment().SetValue(1)
}

func configStaticRouteAndARPForMagicIP(t *testing.T, dut *ondatra.DUTDevice, ni string) {
	t.Helper()

	if deviations.StaticArpOCUnsupported(dut) {
		var cfg strings.Builder

		// IOS XR global static ARP entries, using a unique IP per next hop.
		for _, pp := range portPairs[1:] {
			ip := magicIPForPort(t, pp.name)
			fmt.Fprintf(&cfg, "arp %s %s ARPA\n", ip, magicMacXR)
		}

		// Install a /32 route for each next-hop destination on its own interface.
		cfg.WriteString("router static\n")
		cfg.WriteString(" address-family ipv4 unicast\n")
		for _, pp := range portPairs[1:] {
			p := dut.Port(t, pp.name)
			ip := magicIPForPort(t, pp.name)
			fmt.Fprintf(&cfg, "  %s/32 %s\n", ip, p.Name())
		}
		cfg.WriteString(" !\n")
		cfg.WriteString("!\n")

		helpers.GnmiCLIConfig(t, dut, cfg.String())
		t.Log("Configured Cisco static ARP entries and per-next-hop /32 routes")
		t.Cleanup(func() {
			var rm strings.Builder
			for _, pp := range portPairs[1:] {
				fmt.Fprintf(&rm, "no arp %s %s ARPA\n", magicIPForPort(t, pp.name), magicMacXR)
			}
			rm.WriteString("router static\n")
			rm.WriteString(" address-family ipv4 unicast\n")
			for _, pp := range portPairs[1:] {
				fmt.Fprintf(&rm, "  no %s/32 %s\n", magicIPForPort(t, pp.name), dut.Port(t, pp.name).Name())
			}
			rm.WriteString(" !\n")
			rm.WriteString("!\n")
			helpers.GnmiCLIConfig(t, dut, rm.String())
		})

		// IOS XR static ARP is configured globally. Do not wait for the
		// unsupported per-interface OpenConfig neighbor state in this branch.
		time.Sleep(convergeSettle)
		return
	}

	entries := make([]cfgplugins.StaticARPEntry, 0, len(portPairs)-1)
	for _, pp := range portPairs[1:] {
		entries = append(entries, cfgplugins.StaticARPEntry{PortName: pp.name, MagicIP: magicIPForPort(t, pp.name), MagicMAC: magicMac})
	}
	t.Cleanup(func() {
		for _, e := range entries {
			gnmi.Delete(t, dut, gnmi.OC().Interface(dut.Port(t, e.PortName).Name()).Subinterface(0).Ipv4().Neighbor(e.MagicIP).Config())
		}
	})
	sp := gnmi.OC().NetworkInstance(ni).Protocol(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		deviations.StaticProtocolName(dut),
	)
	t.Cleanup(func() {
		for _, e := range entries {
			gnmi.Delete(t, dut, sp.Static(e.MagicIP+"/32").Config())
		}
	})
	cfgplugins.StaticARPWithMagicUniversalIP(t, dut, &gnmi.SetBatch{}, cfgplugins.StaticARPConfig{Entries: entries}).Set(t, dut)

	// Step 3: Verify ARP state after route configuration.
	// Missing state telemetry is logged but does not abort the test here.
	for _, pp := range portPairs[1:] {
		p := dut.Port(t, pp.name)
		ip := magicIPForPort(t, pp.name)
		q := gnmi.OC().
			Interface(p.Name()).
			Subinterface(0).
			Ipv4().
			Neighbor(ip).
			LinkLayerAddress().
			State()

		_, ok := gnmi.Watch(
			t,
			dut,
			q,
			convergeSettle,
			func(v *ygnmi.Value[string]) bool {
				got, present := v.Val()
				return present && got == magicMac
			},
		).Await(t)

		if !ok {
			t.Logf(
				"Static ARP state not observed on %s for %s within %v; continuing to subsequent checks",
				p.Name(),
				ip,
				convergeSettle,
			)
		}
	}
}

func programECMPBaseline(t *testing.T, dut *ondatra.DUTDevice, client *gribi.Client, ni string) {
	t.Helper()
	if deviations.GRIBIMACOverrideStaticARPStaticRoute(dut) {
		configStaticRouteAndARPForMagicIP(t, dut, ni)
	}

	nh2Opts := nhOpts(t, dut, 1)
	wantResult := fluent.InstalledInFIB
	if deviations.GRIBIRIBAckOnly(dut) {
		wantResult = fluent.InstalledInRIB
	}
	client.AddNH(t, nh2ID, "MACwithInterface", ni, wantResult, nh2Opts)
	client.AddNH(t, nh3ID, "MACwithInterface", ni, wantResult, nhOpts(t, dut, 2))
	client.AddNH(t, nh4ID, "MACwithInterface", ni, wantResult, nhOpts(t, dut, 3))
	client.AddNHG(t, nhg1ID, map[uint64]uint64{nh2ID: 1, nh3ID: 1, nh4ID: 1}, ni, wantResult)
	client.AddNHG(t, nhgPort2OnlyID, map[uint64]uint64{nh2ID: 1}, ni, wantResult)

	v4Prefixes, err := iputil.GenerateIPsWithStep(ipv4BaseRoute, numV4Routes, "0.0.0.1")
	if err != nil {
		t.Fatalf("Could not generate IPv4 routes: %v", err)
	}
	v4Entries, v4Results := make([]fluent.GRIBIEntry, 0, len(v4Prefixes)), make([]*gribiclient.OpResult, 0, len(v4Prefixes))
	for _, ip := range v4Prefixes {
		v4Entries = append(v4Entries, fluent.IPv4Entry().WithPrefix(ip+"/32").WithNetworkInstance(ni).WithNextHopGroup(nhg1ID))
		v4Results = append(v4Results, fluent.OperationResult().WithIPv4Operation(ip+"/32").WithOperationType(constants.Add).WithProgrammingResult(wantResult).AsResult())
	}
	addEntriesBatched(t, client, v4Entries, v4Results)

	client.AddIPv4(t, ipv4MTURoute+"/32", nhgPort2OnlyID, ni, ni, wantResult)

	v6Prefixes, err := iputil.GenerateIPv6s(net.ParseIP(ipv6BaseRoute), numV6Routes)
	if err != nil {
		t.Fatalf("Could not generate IPv6 routes: %v", err)
	}
	v6Entries, v6Results := make([]fluent.GRIBIEntry, 0, len(v6Prefixes)), make([]*gribiclient.OpResult, 0, len(v6Prefixes))
	for _, ip := range v6Prefixes {
		v6Entries = append(v6Entries, fluent.IPv6Entry().WithPrefix(ip+"/128").WithNetworkInstance(ni).WithNextHopGroup(nhg1ID))
		v6Results = append(v6Results, fluent.OperationResult().WithIPv6Operation(ip+"/128").WithOperationType(constants.Add).WithProgrammingResult(wantResult).AsResult())
	}
	addEntriesBatched(t, client, v6Entries, v6Results)
}

// nhOpts uses real/ARP-bound MACs, not README placeholders, so forwarded frames reach the ATE.
func nhOpts(t *testing.T, dut *ondatra.DUTDevice, idx int) *gribi.NHOptions {
	t.Helper()
	intf := dut.Port(t, portPairs[idx].name).Name()
	switch {
	case deviations.GRIBIMACOverrideStaticARPStaticRoute(dut):
		dest := magicIPForPort(t, portPairs[idx].name)
		return &gribi.NHOptions{
			Interface: intf,
			Mac:       magicMac,
			Dest:      dest,
		}

	case deviations.GRIBIMACOverrideWithStaticARP(dut):
		return &gribi.NHOptions{Interface: intf, Mac: portPairs[idx].ate.MAC, Dest: portPairs[idx].ate.IPv4}
	default:
		return &gribi.NHOptions{Interface: intf, Mac: portPairs[idx].ate.MAC}
	}
}

// Smaller batches avoid gRPC deadlines on slow DUTs.
const ipRouteBatchSize = 100

func verifyAFTCoverage(t *testing.T, dut *ondatra.DUTDevice, ni string) {
	t.Helper()
	// Cisco IOS XR does not expose the required OpenConfig AFT entries.
	// Continue with the gRIBI and traffic checks instead.
	if deviations.GRIBIAFTUnsupported(dut) {
		t.Log("Skipping OpenConfig AFT coverage verification: unsupported on this DUT")
		return
	}

	v4Prefix := ipv4BaseRoute + "/32"
	v4NHGID := awaitEntryNHG(t, gnmi.OC().NetworkInstance(ni).Afts().Ipv4Entry(v4Prefix).State(), dut, "ipv4-entry "+v4Prefix, (*oc.NetworkInstance_Afts_Ipv4Entry).GetNextHopGroup)
	verifyNHGMembers(t, dut, ni, v4NHGID, "ipv4-entry "+v4Prefix)

	v6Prefix := ipv6BaseRoute + "/128"
	v6NHGID := awaitEntryNHG(t, gnmi.OC().NetworkInstance(ni).Afts().Ipv6Entry(v6Prefix).State(), dut, "ipv6-entry "+v6Prefix, (*oc.NetworkInstance_Afts_Ipv6Entry).GetNextHopGroup)
	verifyNHGMembers(t, dut, ni, v6NHGID, "ipv6-entry "+v6Prefix)
}

// awaitEntryNHG waits for an AFT entry to be reported and returns its next-hop-group ID.
func awaitEntryNHG[T any](t *testing.T, q ygnmi.SingletonQuery[*T], dut *ondatra.DUTDevice, label string, nhg func(*T) uint64) uint64 {
	t.Helper()
	val, ok := gnmi.Watch(t, dut, q, awaitTimeout, func(v *ygnmi.Value[*T]) bool {
		_, present := v.Val()
		return present
	}).Await(t)
	if !ok {
		t.Fatalf("AFT %s: not reported within %v", label, awaitTimeout)
	}
	entry, _ := val.Val()
	return nhg(entry)
}

// Some vendors report AFT next-hop-groups and next-hop keys under internal IDs, not the gRIBI-assigned ones.
func verifyNHGMembers(t *testing.T, dut *ondatra.DUTDevice, ni string, nhgID uint64, label string) {
	t.Helper()
	const want = 3
	val, ok := gnmi.Watch(t, dut, gnmi.OC().NetworkInstance(ni).Afts().NextHopGroup(nhgID).State(), awaitTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHopGroup]) bool {
		nhg, present := v.Val()
		return present && len(nhg.NextHop) == want
	}).Await(t)
	if ok {
		return
	}
	got := 0
	if val != nil {
		if nhg, present := val.Val(); present {
			got = len(nhg.NextHop)
		}
	}
	t.Errorf("AFT next-hop-group (reported id %d) for %s: got %d next hops within %v, want %d", nhgID, label, got, awaitTimeout, want)
}

func addEntriesBatched(t *testing.T, client *gribi.Client, entries []fluent.GRIBIEntry, results []*gribiclient.OpResult) {
	t.Helper()
	for i := 0; i < len(entries); i += ipRouteBatchSize {
		end := i + ipRouteBatchSize
		if end > len(entries) {
			end = len(entries)
		}
		client.AddEntries(t, entries[i:end], results[i:end])
	}
}

func setPortEnabled(t *testing.T, dut *ondatra.DUTDevice, p *ondatra.Port, enabled bool) {
	t.Helper()
	gnmi.Replace(t, dut, gnmi.OC().Interface(p.Name()).Enabled().Config(), enabled)
	want := oc.Interface_OperStatus_DOWN
	timeout := awaitTimeout
	if enabled {
		want = oc.Interface_OperStatus_UP
		// 400G link training after an admin enable can take ~2 minutes.
		timeout = reconvergeTimeout
	}
	gnmi.Await(t, dut, gnmi.OC().Interface(p.Name()).OperStatus().State(), timeout, want)
}

func setMTU(t *testing.T, dut *ondatra.DUTDevice, intfName string, mtu uint16) {
	t.Helper()
	configMTU := mtuValueForDUT(dut, mtu)
	if configMTU != mtu {
		t.Logf("Translating requested default MTU %d to physical Ethernet MTU %d on %s", mtu, configMTU, intfName)
	}
	b := &gnmi.SetBatch{}
	cfgplugins.AddInterfaceMTUOps(b, dut, intfName, configMTU, false)
	b.Set(t, dut)
}

func awaitMTU(t *testing.T, dut *ondatra.DUTDevice, intfName string, want uint16, timeout time.Duration) {
	t.Helper()
	want = mtuValueForDUT(dut, want)
	path := gnmi.OC().Interface(intfName).Mtu().State()
	if deviations.OmitL2MTU(dut) {
		path = gnmi.OC().Interface(intfName).Subinterface(0).Ipv4().Mtu().State()
	}
	// Arista omits the leaf when it equals the default (partnerissuetracker.corp.google.com/258286131).
	absentOK := want == mtuDefault && deviations.MissingValueForDefaults(dut)
	val, ok := gnmi.Watch(t, dut, path, timeout, func(v *ygnmi.Value[uint16]) bool {
		got, present := v.Val()
		return (present && got == want) || (!present && absentOK)
	}).Await(t)
	if ok {
		return
	}
	switch {
	case val == nil:
		t.Errorf("Interface %s MTU: no state update received within %v, want %d", intfName, timeout, want)
	case !val.IsPresent():
		t.Errorf("Interface %s MTU: state leaf absent within %v, want %d", intfName, timeout, want)
	default:
		got, _ := val.Val()
		t.Errorf("Interface %s MTU: state is %d after %v, want %d", intfName, got, timeout, want)
	}
}

// logMTUState records the interface and subinterface MTU state leaves to diagnose MTU test failures.
func logMTUState(t *testing.T, dut *ondatra.DUTDevice, intfName string) {
	t.Helper()
	l2, l2Present := gnmi.Lookup(t, dut, gnmi.OC().Interface(intfName).Mtu().State()).Val()
	v4, v4Present := gnmi.Lookup(t, dut, gnmi.OC().Interface(intfName).Subinterface(0).Ipv4().Mtu().State()).Val()
	v6, v6Present := gnmi.Lookup(t, dut, gnmi.OC().Interface(intfName).Subinterface(0).Ipv6().Mtu().State()).Val()
	t.Logf("MTU state on %s: interface present=%v value=%d, ipv4 present=%v value=%d, ipv6 present=%v value=%d", intfName, l2Present, l2, v4Present, v4, v6Present, v6)
}

func restorePort2State(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	p2 := dut.Port(t, "port2")
	gnmi.Replace(t, dut, gnmi.OC().Interface(p2.Name()).Enabled().Config(), true)
	setMTU(t, dut, p2.Name(), mtuDefault)
}

func portOutPkts(t *testing.T, dut *ondatra.DUTDevice, p *ondatra.Port) uint64 {
	t.Helper()
	return gnmi.Get(t, dut, gnmi.OC().Interface(p.Name()).Counters().OutPkts().State())
}

func verifyECMPDistribution(t *testing.T, deltas map[*ondatra.Port]uint64, want map[*ondatra.Port]bool) {
	t.Helper()
	var active []*ondatra.Port
	var total uint64
	for p, wantTraffic := range want {
		if !wantTraffic {
			continue
		}
		active = append(active, p)
		total += deltas[p]
	}
	if len(active) < 2 || total == 0 {
		return
	}
	mean := float64(total) / float64(len(active))
	for _, p := range active {
		if diffPct := math.Abs(float64(deltas[p])-mean) / mean * 100; diffPct > ecmpHashTolerancePct {
			t.Errorf("Port %s: got %d egress packets (mean %.0f across %d active ports), deviates %.1f%% from even ECMP hash, want within %.0f%%", p.Name(), deltas[p], mean, len(active), diffPct, ecmpHashTolerancePct)
		}
	}
}

// counterDelta treats a backwards counter as a reset, so unsigned subtraction can't wrap.
func counterDelta(before, after uint64) uint64 {
	if after < before {
		return after
	}
	return after - before
}

// lostPkts is 0 when rx exceeds tx, which separate tx/rx reads can produce.
func lostPkts(tx, rx uint64) uint64 {
	if rx >= tx {
		return 0
	}
	return tx - rx
}

func lossPct(tx, rx uint64) float64 {
	return float64(lostPkts(tx, rx)) / float64(tx) * 100
}

func flowCounters(t *testing.T, ate *ondatra.ATEDevice, flowName string) (tx, rx uint64) {
	t.Helper()
	c := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).Counters().State())
	return c.GetOutPkts(), c.GetInPkts()
}

func verifyFlowLoss(t *testing.T, ate *ondatra.ATEDevice, flowName string, window time.Duration, wantLossPct float64) uint64 {
	t.Helper()
	txBefore, rxBefore := flowCounters(t, ate, flowName)
	time.Sleep(window)
	txAfter, rxAfter := flowCounters(t, ate, flowName)
	dtx := counterDelta(txBefore, txAfter)
	drx := counterDelta(rxBefore, rxAfter)
	if dtx == 0 {
		t.Fatalf("Flow %s: no packets transmitted during window, cannot compute loss", flowName)
	}
	gotLossPct := lossPct(dtx, drx)
	if diff := math.Abs(gotLossPct - wantLossPct); diff > lossTolerancePct {
		t.Errorf("Flow %s: got %.2f%% loss over %v, want %.2f%% (+/- %.2f%%)", flowName, gotLossPct, window, wantLossPct, lossTolerancePct)
	}
	return lostPkts(dtx, drx)
}

// verifyFlowLossSteady skips the deviation-defined settle period after an MTU change, then checks loss over the full window.
// The returned count includes the packets lost while settling.
func verifyFlowLossSteady(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, flowName string, window time.Duration, wantLossPct float64) uint64 {
	t.Helper()
	var settleLost uint64
	if settle := time.Duration(deviations.MTUChangeSettleSeconds(dut)) * time.Second; settle > 0 {
		txBefore, rxBefore := flowCounters(t, ate, flowName)
		time.Sleep(settle)
		txMid, rxMid := flowCounters(t, ate, flowName)
		dtx := counterDelta(txBefore, txMid)
		drx := counterDelta(rxBefore, rxMid)
		settleLost = lostPkts(dtx, drx)
		if dtx > 0 {
			t.Logf("Flow %s: %.2f%% loss during the first %v (includes the MTU transition)", flowName, lossPct(dtx, drx), settle)
		}
	}
	return settleLost + verifyFlowLoss(t, ate, flowName, window, wantLossPct)
}

func ecmpFlowTotals(t *testing.T, ate *ondatra.ATEDevice) (tx, rx uint64) {
	t.Helper()
	for _, name := range []string{flowECMPv4Name, flowECMPv6Name} {
		ftx, frx := flowCounters(t, ate, name)
		tx += ftx
		rx += frx
	}
	return tx, rx
}

func verifyECMPFlowsLoss(t *testing.T, ate *ondatra.ATEDevice, txBefore, rxBefore uint64) {
	t.Helper()
	txAfter, rxAfter := ecmpFlowTotals(t, ate)
	dtx := counterDelta(txBefore, txAfter)
	drx := counterDelta(rxBefore, rxAfter)
	if dtx == 0 {
		t.Errorf("ECMP flows: no packets transmitted during window, cannot compute loss")
		return
	}
	if got := lossPct(dtx, drx); got > lossTolerancePct {
		t.Errorf("ECMP flows: got %.2f%% loss, want <= %.2f%%", got, lossTolerancePct)
	}
}

// verifyFlowHealthy fails fast so carried-over failures are attributed to the earlier subtest.
func verifyFlowHealthy(t *testing.T, ate *ondatra.ATEDevice, flowName string, window time.Duration) {
	t.Helper()
	txBefore, rxBefore := flowCounters(t, ate, flowName)
	time.Sleep(window)
	txAfter, rxAfter := flowCounters(t, ate, flowName)
	dtx := counterDelta(txBefore, txAfter)
	drx := counterDelta(rxBefore, rxAfter)
	if dtx == 0 {
		t.Fatalf("Flow %s: no packets transmitted during precondition window, cannot verify traffic is flowing", flowName)
	}
	if gotLossPct := lossPct(dtx, drx); gotLossPct > lossTolerancePct {
		t.Fatalf("Flow %s: got %.2f%% loss before this subtest's fault injection, want ~0%%; traffic was not flowing steadily (likely carried over from an earlier subtest failure)", flowName, gotLossPct)
	}
}

func testPortAdminStateBounce(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, ni string, p2, p3, p4 *ondatra.Port) {
	ateP2 := ate.Port(t, "port2").ID()
	ateP3 := ate.Port(t, "port3").ID()
	ateP4 := ate.Port(t, "port4").ID()

	verifyPortAndATETraffic(t, dut, ate, monitorWindow,
		map[*ondatra.Port]bool{p2: true, p3: true, p4: true},
		map[string]bool{ateP2: true, ateP3: true, ateP4: true}, true)

	// Resolved while the port is up, since AFT keys are device-assigned.
	nhKey, nhResolved := aftNextHopVia(t, dut, ni, ipv4BaseRoute+"/32", p2.Name(), 3)
	t.Cleanup(func() { setPortEnabled(t, dut, p2, true) })
	setPortEnabled(t, dut, p2, false)
	verifyNHViaAFT(t, dut, ni, nhKey, nhResolved)
	time.Sleep(convergeSettle)
	verifyPortAndATETraffic(t, dut, ate, monitorWindow,
		map[*ondatra.Port]bool{p2: false, p3: true, p4: true},
		map[string]bool{ateP2: false, ateP3: true, ateP4: true}, true)

	// Threshold exceeds link-up control frames so only recovered data-plane traffic satisfies it.
	p2FramesDown := ateInFrames(t, ate, ateP2)
	setPortEnabled(t, dut, p2, true)
	verifyNHViaAFT(t, dut, ni, nhKey, nhResolved)
	awaitCounterAbove(t, ate, gnmi.OTG().Port(ateP2).Counters().InFrames().State(), p2FramesDown+trafficPPS, reconvergeTimeout, "ATE port "+ateP2)
	// AFT keys are device-assigned, so check the next hop resolves again rather than reusing nhKey.
	if nhResolved {
		if _, ok := aftNextHopVia(t, dut, ni, ipv4BaseRoute+"/32", p2.Name(), 3); !ok {
			t.Errorf("AFT: no next hop via %s for %s after re-enabling the port, want one as before the flap", p2.Name(), ipv4BaseRoute+"/32")
		}
	}
	verifyPortAndATETraffic(t, dut, ate, monitorWindow,
		map[*ondatra.Port]bool{p2: true, p3: true, p4: true},
		map[string]bool{ateP2: true, ateP3: true, ateP4: true}, true)
}

func ateInFrames(t *testing.T, ate *ondatra.ATEDevice, portID string) uint64 {
	t.Helper()
	return gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(portID).Counters().InFrames().State())
}

func awaitCounterAbove(t *testing.T, ate *ondatra.ATEDevice, q ygnmi.SingletonQuery[uint64], threshold uint64, timeout time.Duration, what string) {
	t.Helper()
	if _, ok := gnmi.Watch(t, ate.OTG(), q, timeout, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got > threshold
	}).Await(t); !ok {
		t.Fatalf("%s: counter did not exceed %d within %v", what, threshold, timeout)
	}
}

// awaitFlowTransmitting waits for a just-started flow to begin sending, so the measurement
// window doesn't start before OTG has actually begun transmitting it.
func awaitFlowTransmitting(t *testing.T, ate *ondatra.ATEDevice, flowName string, txBefore uint64) {
	t.Helper()
	if _, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), awaitTimeout, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got > txBefore
	}).Await(t); !ok {
		t.Fatalf("Flow %s: did not start transmitting within %v", flowName, awaitTimeout)
	}
}

func verifyPortAndATETraffic(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, window time.Duration, dutWant map[*ondatra.Port]bool, ateWant map[string]bool, checkLoss bool) {
	t.Helper()
	// The DUT out-pkts counter may include packets that were never transmitted, so ATE counters decide forwarding.
	useATEForForwarding := deviations.InterfaceOutPktsCounterIncludesUnsent(dut)
	// Snapshot DUT egress counters.
	dutBefore := make(map[*ondatra.Port]uint64, len(dutWant))
	for p := range dutWant {
		dutBefore[p] = portOutPkts(t, dut, p)
	}
	// Snapshot ATE ingress counters.
	ateBefore := make(map[string]uint64, len(ateWant))
	for portID := range ateWant {
		ateBefore[portID] = ateInFrames(t, ate, portID)
	}
	txBefore, rxBefore := ecmpFlowTotals(t, ate)
	// Measure forwarding during the requested observation window.
	time.Sleep(window)
	if checkLoss {
		verifyECMPFlowsLoss(t, ate, txBefore, rxBefore)
	}
	// Calculate DUT egress deltas.
	dutDeltas := make(map[*ondatra.Port]uint64, len(dutWant))
	for p, wantTraffic := range dutWant {
		before := dutBefore[p]
		after := portOutPkts(t, dut, p)
		// Avoid uint64 underflow if a counter resets during the window.
		delta := uint64(0)
		if after >= before {
			delta = after - before
		} else {
			delta = after
		}
		dutDeltas[p] = delta
		if useATEForForwarding {
			continue
		}
		if wantTraffic && delta == 0 {
			t.Errorf(
				"DUT port %s: got 0 new egress packets over %v, want > 0 (traffic flowing)",
				p.Name(), window,
			)
		}
		if !wantTraffic && delta != 0 {
			t.Errorf(
				"DUT port %s: got %d new egress packets over %v, want 0 (port should not carry traffic)",
				p.Name(), delta, window,
			)
		}
	}
	// Calculate actual frames received by the ATE.
	ateDeltas := make(map[string]uint64, len(ateWant))
	for portID, wantTraffic := range ateWant {
		before := ateBefore[portID]
		after := ateInFrames(t, ate, portID)
		// Avoid uint64 underflow if a counter resets during the window.
		delta := uint64(0)
		if after >= before {
			delta = after - before
		} else {
			delta = after
		}
		ateDeltas[portID] = delta
		if wantTraffic && delta == 0 {
			t.Errorf(
				"ATE port %s: got 0 new ingress frames over %v, want > 0 (traffic received)",
				portID, window,
			)
		}
		if !wantTraffic && delta != 0 {
			t.Errorf(
				"ATE port %s: got %d new ingress frames over %v, want 0 (port should not receive traffic)",
				portID, delta, window,
			)
		}
	}
	// Convert the ATE ingress deltas to DUT-port keys for the existing
	// ECMP-distribution helper.
	ateDeltasByDUTPort := make(map[*ondatra.Port]uint64, len(dutWant))
	for _, pp := range portPairs {
		dutPort := dut.Port(t, pp.name)

		if _, wanted := dutWant[dutPort]; !wanted {
			continue
		}
		atePortID := ate.Port(t, pp.name).ID()
		if delta, found := ateDeltas[atePortID]; found {
			ateDeltasByDUTPort[dutPort] = delta
		}
	}
	// Preserve the same ECMP check, using the appropriate counter source.
	if useATEForForwarding {
		verifyECMPDistribution(t, ateDeltasByDUTPort, dutWant)
	} else {
		verifyECMPDistribution(t, dutDeltas, dutWant)
	}
}

// aftNextHopVia returns the AFT key of the next hop that prefix uses to egress intf. AFT keys are
// device-assigned, so the gRIBI index can't be used; members keeps a wider ECMP group from matching.
func aftNextHopVia(t *testing.T, dut *ondatra.DUTDevice, ni, prefix, intf string, members int) (uint64, bool) {
	t.Helper()
	if deviations.GRIBIAFTUnsupported(dut) {
		return 0, false
	}
	afts := gnmi.OC().NetworkInstance(ni).Afts()
	entry, ok := gnmi.Lookup(t, dut, afts.Ipv4Entry(prefix).State()).Val()
	if !ok {
		return 0, false
	}
	nhg, ok := gnmi.Lookup(t, dut, afts.NextHopGroup(entry.GetNextHopGroup()).State()).Val()
	if !ok || len(nhg.NextHop) != members {
		return 0, false
	}
	for key := range nhg.NextHop {
		if nh, ok := gnmi.Lookup(t, dut, afts.NextHop(key).State()).Val(); ok && nh.GetInterfaceRef().GetInterface() == intf {
			return key, true
		}
	}
	return 0, false
}

// verifyNHViaAFT only logs next-hop telemetry; OC AFT has no vendor-neutral viability leaf, and absence is a valid rejection.
func verifyNHViaAFT(t *testing.T, dut *ondatra.DUTDevice, ni string, nhKey uint64, resolved bool) {
	t.Helper()
	if deviations.GRIBIAFTUnsupported(dut) {
		t.Log("Skipping OpenConfig AFT next-hop verification: unsupported on this DUT")
		return
	}
	if !resolved {
		t.Log("Skipping AFT next-hop verification: no next hop resolved for the prefix and interface (not installed or interface-ref not reported)")
		return
	}
	onChange := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
	val, ok := gnmi.Watch(
		t,
		onChange,
		gnmi.OC().NetworkInstance(ni).Afts().NextHop(nhKey).State(),
		convergeSettle,
		func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHop]) bool {
			_, present := v.Val()
			return present
		},
	).Await(t)
	if val == nil {
		t.Logf("AFT next-hop %d: no telemetry received within %v (not installed or rejected)", nhKey, convergeSettle)
		return
	}
	nh, present := val.Val()
	if !present {
		t.Logf(
			"AFT next-hop %d: not present within %v via ON_CHANGE (not installed or rejected)",
			nhKey, convergeSettle,
		)
		return
	}
	t.Logf("AFT next-hop %d telemetry via ON_CHANGE (stabilized=%v): %+v", nhKey, ok, nh)
}

func testMTUChange(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, p2, p3, p4 *ondatra.Port) {
	t.Cleanup(func() {
		setMTU(t, dut, p2.Name(), mtuDefault)
		awaitMTU(t, dut, p2.Name(), mtuDefault, awaitTimeout)
	})
	setMTU(t, dut, p2.Name(), mtuJumbo)
	awaitMTU(t, dut, p2.Name(), mtuJumbo, awaitTimeout)
	// A brief flap on port-2 is acceptable during the MTU change, so loss is checked once traffic is flowing again.
	ateP2 := ate.Port(t, "port2").ID()
	ateP3 := ate.Port(t, "port3").ID()
	ateP4 := ate.Port(t, "port4").ID()
	dutAll := map[*ondatra.Port]bool{p2: true, p3: true, p4: true}
	ateAll := map[string]bool{ateP2: true, ateP3: true, ateP4: true}
	awaitCounterAbove(t, ate, gnmi.OTG().Port(ateP2).Counters().InFrames().State(), ateInFrames(t, ate, ateP2)+trafficPPS, reconvergeTimeout, "ATE port "+ateP2)
	verifyPortAndATETraffic(t, dut, ate, monitorWindow, dutAll, ateAll, true)

	setMTU(t, dut, p2.Name(), mtuDefault)
	awaitMTU(t, dut, p2.Name(), mtuDefault, awaitTimeout)
	verifyPortAndATETraffic(t, dut, ate, monitorWindow, dutAll, ateAll, true)
}

func testNHOnDownInterface(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, ni string, p2 *ondatra.Port) {
	t.Cleanup(func() { setPortEnabled(t, dut, p2, true) })
	setPortEnabled(t, dut, p2, false)

	// A fresh client keeps a stream that timed out earlier from affecting this subtest.
	client := &gribi.Client{DUT: dut, FIBACK: !deviations.GRIBIRIBAckOnly(dut), Persistence: true}
	if err := client.Start(t); err != nil {
		t.Fatalf("gRIBI client could not start: %v", err)
	}
	t.Cleanup(func() { client.Close(t) })
	client.BecomeLeader(t)

	nh, _ := gribi.NHEntry(nhDownID, "MACwithInterface", ni, fluent.InstalledInFIB, nhOpts(t, dut, 1))
	nhg, _ := gribi.NHGEntry(nhgDownID, map[uint64]uint64{nhDownID: 1}, ni, fluent.InstalledInFIB)
	ipEntry := fluent.IPv4Entry().WithPrefix(ipv4NegRoute + "/32").WithNetworkInstance(ni).WithNextHopGroup(nhgDownID)

	client.Fluent(t).Modify().AddEntry(t, nh, nhg, ipEntry)
	ctx, cancel := context.WithTimeout(context.Background(), awaitTimeout)
	defer cancel()
	if err := client.Fluent(t).Await(ctx, t); err != nil {
		t.Logf("gRIBI programming on down port2 was not acknowledged within %v (vendor-variable, expected): %v", awaitTimeout, err)
	}
	// Results of this client only cover the operations above.
	for _, res := range client.Fluent(t).Results(t) {
		t.Logf("gRIBI result for down-port2 NH/NHG/IPv4 programming: %+v", res)
	}

	nhKey, nhResolved := aftNextHopVia(t, dut, ni, ipv4NegRoute+"/32", p2.Name(), 1)
	verifyNHViaAFT(t, dut, ni, nhKey, nhResolved)

	// Unviability is proven by the 100% loss below, since OC AFT has no vendor-neutral viability leaf.
	txBefore, _ := flowCounters(t, ate, flowNegDownName)
	setFlowTransmit(t, ate, gosnappi.StateTrafficFlowTransmitState.START, flowNegDownName)
	defer setFlowTransmit(t, ate, gosnappi.StateTrafficFlowTransmitState.STOP, flowNegDownName)
	awaitFlowTransmitting(t, ate, flowNegDownName, txBefore)
	verifyFlowLoss(t, ate, flowNegDownName, monitorWindow, 100)

	_, rxDown := flowCounters(t, ate, flowNegDownName)
	setPortEnabled(t, dut, p2, true)
	awaitCounterAbove(t, ate, gnmi.OTG().Flow(flowNegDownName).Counters().InPkts().State(), rxDown, reconvergeTimeout, "Flow "+flowNegDownName)
	ateP2 := ate.Port(t, "port2").ID()
	ateP2Before := ateInFrames(t, ate, ateP2)
	verifyFlowLoss(t, ate, flowNegDownName, monitorWindow, 0)
	if got := counterDelta(ateP2Before, ateInFrames(t, ate, ateP2)); got == 0 {
		t.Errorf("ATE port %s: got 0 new ingress frames over %v after re-enabling port2, want > 0 (recovered traffic arriving on port-2)", ateP2, monitorWindow)
	}
}

func testMTUSmallerThanPacket(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, p2 *ondatra.Port) {
	// Started before the MTU change: Step 1 checks all prefixes flow, and Step 4's "drops to 0" needs a live baseline.
	txBefore, _ := flowCounters(t, ate, flowMTUName)
	setFlowTransmit(t, ate, gosnappi.StateTrafficFlowTransmitState.START, flowMTUName)
	defer setFlowTransmit(t, ate, gosnappi.StateTrafficFlowTransmitState.STOP, flowMTUName)
	awaitFlowTransmitting(t, ate, flowMTUName, txBefore)

	verifyFlowHealthy(t, ate, flowMTUName, monitorWindow)

	// The ingress port or the IP layer may count the drop instead of port 2, so watch both ports.
	counterPorts := []string{p2.Name(), dut.Port(t, "port1").Name()}
	before := readDropCounters(t, dut, counterPorts)

	t.Cleanup(func() {
		setMTU(t, dut, p2.Name(), mtuDefault)
		awaitMTU(t, dut, p2.Name(), mtuDefault, awaitTimeout)
	})
	setMTU(t, dut, p2.Name(), mtuTooSmall)
	awaitMTU(t, dut, p2.Name(), mtuTooSmall, awaitTimeout)

	dropped := verifyFlowLossSteady(t, dut, ate, flowMTUName, monitorWindow, 100)
	logMTUState(t, dut, p2.Name())

	moved := incrementedCounters(before, readDropCounters(t, dut, counterPorts))
	t.Logf("Counters that incremented while %d oversized packets were dropped: %v", dropped, moved)
	// README Step 5: some drop counter must reflect the drops; which one moves is vendor-specific.
	if deviations.MTUExceededDropCountersUnsupported(dut) {
		t.Log("Skipping the drop-counter assertion: this DUT does not count MTU-exceeded drops; the ATE-measured loss above is the check")
	} else if len(moved) == 0 {
		t.Errorf("No interface or IPv4 drop counter incremented on %v, want > 0 for %d dropped oversized packets", counterPorts, dropped)
	}

	setMTU(t, dut, p2.Name(), mtuDefault)
	awaitMTU(t, dut, p2.Name(), mtuDefault, awaitTimeout)
	verifyFlowLossSteady(t, dut, ate, flowMTUName, monitorWindow, 0)
}

// readDropCounters snapshots the error and discard counters that may reflect oversize-packet drops.
// An unsupported counter container reads as zeros.
func readDropCounters(t *testing.T, dut *ondatra.DUTDevice, intfNames []string) map[string]uint64 {
	t.Helper()
	counters := make(map[string]uint64)
	for _, name := range intfNames {
		c, _ := gnmi.Lookup(t, dut, gnmi.OC().Interface(name).Counters().State()).Val()
		counters[name+" in-errors"] = c.GetInErrors()
		counters[name+" out-errors"] = c.GetOutErrors()
		counters[name+" in-discards"] = c.GetInDiscards()
		counters[name+" out-discards"] = c.GetOutDiscards()
		v4, _ := gnmi.Lookup(t, dut, gnmi.OC().Interface(name).Subinterface(0).Ipv4().Counters().State()).Val()
		counters[name+" ipv4 in-error-pkts"] = v4.GetInErrorPkts()
		counters[name+" ipv4 out-error-pkts"] = v4.GetOutErrorPkts()
		counters[name+" ipv4 in-discarded-pkts"] = v4.GetInDiscardedPkts()
		counters[name+" ipv4 out-discarded-pkts"] = v4.GetOutDiscardedPkts()
	}
	return counters
}

// incrementedCounters lists the counters that grew between two snapshots, sorted by name.
func incrementedCounters(before, after map[string]uint64) []string {
	var moved []string
	for name, b := range before {
		if a := after[name]; a > b {
			moved = append(moved, fmt.Sprintf("%s +%d", name, a-b))
		}
	}
	sort.Strings(moved)
	return moved
}

func magicIPForPort(t testing.TB, portName string) string {
	t.Helper()

	ip, ok := magicIPByPort[portName]
	if !ok {
		t.Fatalf("No static-ARP destination IP configured for port %q", portName)
	}
	return ip
}

// mtuValueForDUT translates the test's default MTU to the physical
// Ethernet MTU required by IOS XR. Other MTU values remain unchanged.
func mtuValueForDUT(dut *ondatra.DUTDevice, mtu uint16) uint16 {
	if deviations.InterfaceMTU1500MapsTo1514(dut) && mtu == mtuDefault {
		return mtuCiscoDefault
	}
	return mtu
}
