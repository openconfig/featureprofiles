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

// Package interface_admin_drain_test implements RT-5.17: Physical Interface
// Drain via Admin Down. It validates that administratively disabling a
// physical interface tears down its eBGP sessions and IS-IS Level-2
// adjacencies, stops forwarding across that interface, leaves pass-through
// traffic on the other ports unaffected, and that re-enabling the interface
// restores the protocols and traffic. See README.md for the full test plan.
package interface_admin_drain_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	otgconfighelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

// TestMain runs featureprofiles environment setup for the package tests.
func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	dutArea                = "49.0001"
	dutSysID               = "0000.0000.0001"
	ateSysIDPort1          = "0000.0000.0002"
	ateSysIDPort3          = "0000.0000.0003"
	streamOneFlowV4        = "stream1-port1-v4"
	streamOneFlowV6        = "stream1-port1-v6"
	streamTwoFlowV4        = "stream2-port3-v4"
	streamTwoFlowV6        = "stream2-port3-v6"
	reverseSuffix          = "-reverse"
	port1V4Prefix          = "203.0.113.0/25"
	port1V6Prefix          = "2001:db8:2::/64"
	port3V4Prefix          = "203.0.113.128/25"
	port3V6Prefix          = "2001:db8:3::/64"
	streamOneDstV4         = "203.0.113.10"
	streamOneDstV6         = "2001:db8:2::10"
	streamTwoDstV4         = "203.0.113.130"
	streamTwoDstV6         = "2001:db8:3::10"
	bgpConvergeTimeout     = 90 * time.Second
	isisConvergeTimeout    = 60 * time.Second
	ifaceStatusTimeout     = 30 * time.Second
	ifaceUpTimeout         = 60 * time.Second
	outPktsSettleTimeout   = 90 * time.Second
	flowTxTimeout          = 60 * time.Second
	neighborResolveTimeout = 2 * time.Minute
	minFlowTxPkts          = 100
	flowFrameSize          = 512
	isisFlapToleranceNs    = uint64(time.Second)
	lossTolerancePct       = 0.01
	lossWindow             = 10 * time.Second
	counterSampleInterval  = time.Second
	minRateRatio           = float32(0.99)
	flowRatePercent        = 15
	lossConvergeTimeout    = 60 * time.Second
)

var (
	forwardFlows          = []string{streamOneFlowV4, streamOneFlowV6, streamTwoFlowV4, streamTwoFlowV6}
	streamTwoForwardFlows = []string{streamTwoFlowV4, streamTwoFlowV6}
	allFlows              = flowsWithReverse(forwardFlows)
	streamTwoFlows        = flowsWithReverse(streamTwoForwardFlows)
)

// flowsWithReverse returns the requested flow names plus their reverse flows.
func flowsWithReverse(forward []string) []string {
	flows := append([]string(nil), forward...)
	for _, name := range forward {
		flows = append(flows, name+reverseSuffix)
	}
	return flows
}

// configureATEISIS adds an IS-IS L2 P2P instance to the ATE device at
// bs.ATEIntfs[idx] via the shared otgconfighelpers.ConfigureISIS plugin.
func configureATEISIS(t *testing.T, bs *cfgplugins.BGPSession, idx int, sysID string) {
	t.Helper()
	dev := bs.ATEIntfs[idx]
	ethName := dev.Ethernets().Items()[0].Name()

	otgconfighelpers.ConfigureISIS(t, dev, &otgconfighelpers.ISISAttrs{
		Name:                "isis-" + dev.Name(),
		SystemID:            strings.ReplaceAll(sysID, ".", ""),
		Hostname:            dev.Name(),
		AreaAddresses:       []string{strings.ReplaceAll(dutArea, ".", "")},
		SetLearnedLspFilter: true,
		Interfaces: []*otgconfighelpers.ISISInterfaceAttrs{{
			Name:        "isisInt-" + dev.Name(),
			EthName:     ethName,
			NetworkType: gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT,
			LevelType:   gosnappi.IsisInterfaceLevelType.LEVEL_2,
			Metric:      10,
		}},
	})
}

// advertiseBGPRoutes attaches the given v4/v6 prefixes to the BGP peer
// that cfgplugins.WithEBGP already created on bs.ATEIntfs[idx], using
// otgconfighelpers.AddBGPV4Routes/AddBGPV6Routes.
func advertiseBGPRoutes(t *testing.T, bs *cfgplugins.BGPSession, idx int, v4Prefix, v6Prefix string) {
	t.Helper()
	dev := bs.ATEIntfs[idx]

	v4Peer := dev.Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]
	otgconfighelpers.AddBGPV4Routes(v4Peer, dev.Name()+"-v4-routes", []string{v4Prefix})

	v6Peer := dev.Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]
	otgconfighelpers.AddBGPV6Routes(v6Peer, dev.Name()+"-v6-routes", []string{v6Prefix})
}

// addFlow creates one unidirectional OTG flow from ATE port index src to dst.
// Each flow carries the source port's own MAC and uses a rate that leaves
// headroom on ports carrying multiple flows.
func addFlow(t *testing.T, bs *cfgplugins.BGPSession, name string, src, dst int, srcIP, dstIP string, isV6 bool) {
	t.Helper()
	// OTG device flows bind to IPv4/IPv6 endpoint names, not bare device names.
	suffix := ".IPv4"
	if isV6 {
		suffix = ".IPv6"
	}
	f := &otgconfighelpers.Flow{
		FlowName:  name,
		TxNames:   []string{bs.ATEIntfs[src].Name() + suffix},
		RxNames:   []string{bs.ATEIntfs[dst].Name() + suffix},
		FrameSize: flowFrameSize,
		Flowrate:  flowRatePercent,
	}
	f.CreateFlow(bs.ATETop)
	f.EthFlow = &otgconfighelpers.EthFlowParams{SrcMAC: bs.ATEPorts[src].MAC}
	f.AddEthHeader()
	if isV6 {
		f.IPv6Flow = &otgconfighelpers.IPv6FlowParams{IPv6Src: srcIP, IPv6Dst: dstIP}
		f.AddIPv6Header()
	} else {
		f.IPv4Flow = &otgconfighelpers.IPv4FlowParams{IPv4Src: srcIP, IPv4Dst: dstIP}
		f.AddIPv4Header()
	}
}

// configureTrafficStreams creates eight uniquely named unidirectional flows
// (four forward from Port 2, four reverse back to Port 2).
func configureTrafficStreams(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	for _, spec := range []struct {
		name   string
		dstIdx int
		dst    string
		v6     bool
	}{
		{name: streamOneFlowV4, dstIdx: 0, dst: streamOneDstV4},
		{name: streamOneFlowV6, dstIdx: 0, dst: streamOneDstV6, v6: true},
		{name: streamTwoFlowV4, dstIdx: 2, dst: streamTwoDstV4},
		{name: streamTwoFlowV6, dstIdx: 2, dst: streamTwoDstV6, v6: true},
	} {
		port2IP := bs.ATEPorts[1].IPv4
		if spec.v6 {
			port2IP = bs.ATEPorts[1].IPv6
		}
		addFlow(t, bs, spec.name, 1, spec.dstIdx, port2IP, spec.dst, spec.v6)
		addFlow(t, bs, spec.name+reverseSuffix, spec.dstIdx, 1, spec.dst, port2IP, spec.v6)
	}
}

// waitForFlowTx blocks until the named OTG flow has transmitted at least
// minPkts packets, so loss is only measured once real traffic has flowed.
func waitForFlowTx(t *testing.T, ate *ondatra.ATEDevice, flowName string, minPkts uint64, timeout time.Duration) {
	t.Helper()
	_, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), timeout, func(val *ygnmi.Value[uint64]) bool {
		got, present := val.Val()
		return present && got >= minPkts
	}).Await(t)
	if !ok {
		t.Fatalf("Flow %s did not transmit at least %d packets within %v", flowName, minPkts, timeout)
	}
}

// verifyProtocolsUp confirms the pre-conditions from the README's "Test
// environment setup": both eBGP sessions ESTABLISHED and both IS-IS L2
// adjacencies UP.
func verifyProtocolsUp(t *testing.T, dut *ondatra.DUTDevice, bs *cfgplugins.BGPSession) {
	t.Helper()
	for _, neighbor := range []string{bs.ATEPorts[0].IPv4, bs.ATEPorts[0].IPv6, bs.ATEPorts[2].IPv4, bs.ATEPorts[2].IPv6} {
		verifyBGPNeighborSessionState(t, dut, neighbor, true, bgpConvergeTimeout)
	}
	cfgplugins.VerifyOTGBGPEstablished(t, bs.ATE, bgpConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), bs.OndatraDUTPorts[0].Name(), true, isisConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), bs.OndatraDUTPorts[2].Name(), true, isisConvergeTimeout)
}

// startTraffic resolves ARP/ND on the flow-bearing ATE ports and starts the flows.
func startTraffic(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	for _, index := range []int{0, 1, 2} {
		device := bs.ATEIntfs[index]
		ethernet := device.Ethernets().Items()[0]
		if len(ethernet.Ipv4Addresses().Items()) != 0 {
			last, ok := gnmi.WatchAll(t, bs.ATE.OTG(), gnmi.OTG().Interface(ethernet.Name()).Ipv4NeighborAny().LinkLayerAddress().State(), neighborResolveTimeout, func(value *ygnmi.Value[string]) bool {
				return value.IsPresent()
			}).Await(t)
			if !ok {
				t.Fatalf("Did not resolve an OTG IPv4 neighbor for interface %s: %v", ethernet.Name(), last)
			}
		}
		if len(ethernet.Ipv6Addresses().Items()) != 0 {
			last, ok := gnmi.WatchAll(t, bs.ATE.OTG(), gnmi.OTG().Interface(ethernet.Name()).Ipv6NeighborAny().LinkLayerAddress().State(), neighborResolveTimeout, func(value *ygnmi.Value[string]) bool {
				return value.IsPresent()
			}).Await(t)
			if !ok {
				t.Fatalf("Did not resolve an OTG IPv6 neighbor for interface %s: %v", ethernet.Name(), last)
			}
		}
	}
	bs.ATE.OTG().StartTraffic(t)
}

// verifyBaseline confirms baseline forwarding on all flows once
// traffic is running (README "Test environment setup" step 6).
func verifyBaseline(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	for _, flow := range allFlows {
		waitForFlowTx(t, bs.ATE, flow, minFlowTxPkts, flowTxTimeout)
	}
	verifyFlowsNoOngoingLoss(t, bs.ATE, allFlows, lossConvergeTimeout)
}

// flowCounters returns one flow's Tx/Rx counters or fails if they are absent.
func flowCounters(t *testing.T, ate *ondatra.ATEDevice, flowName string) *otg.Flow_Counters {
	t.Helper()
	c := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).Counters().State())
	if c == nil || c.OutPkts == nil || c.InPkts == nil {
		t.Fatalf("Flow %s missing Tx/Rx counters", flowName)
	}
	return c
}

// waitForCounterWindow waits for a counter sample after the measurement interval.
func waitForCounterWindow(t *testing.T, dev gnmi.DeviceOrOpts, path ygnmi.SingletonQuery[uint64], timeout time.Duration) {
	t.Helper()
	start := time.Now()
	opts := dev.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(counterSampleInterval),
	)
	if _, ok := gnmi.Watch(t, opts, path, timeout, func(v *ygnmi.Value[uint64]) bool {
		return v.IsPresent() && time.Since(start) >= lossWindow
	}).Await(t); !ok {
		t.Fatalf("No counter sample after %v within %v", lossWindow, timeout)
	}
}

// flowDeltas computes counter deltas and rejects decremented or empty Tx samples.
func flowDeltas(start, end *otg.Flow_Counters) (uint64, uint64, error) {
	if end.GetOutPkts() < start.GetOutPkts() || end.GetInPkts() < start.GetInPkts() {
		return 0, 0, fmt.Errorf("flow counters decreased: start out-pkts=%d in-pkts=%d, end out-pkts=%d in-pkts=%d", start.GetOutPkts(), start.GetInPkts(), end.GetOutPkts(), end.GetInPkts())
	}
	tx, rx := end.GetOutPkts()-start.GetOutPkts(), end.GetInPkts()-start.GetInPkts()
	if tx == 0 {
		return 0, 0, fmt.Errorf("invalid flow counter deltas: tx=%d rx=%d, start out-pkts=%d in-pkts=%d, end out-pkts=%d in-pkts=%d", tx, rx, start.GetOutPkts(), start.GetInPkts(), end.GetOutPkts(), end.GetInPkts())
	}
	return tx, rx, nil
}

// flowMismatch measures the magnitude of the TX/RX delta difference, not
// just loss, because live counters may be sampled at slightly different times.
func flowMismatch(start, end *otg.Flow_Counters) (float64, error) {
	tx, rx, err := flowDeltas(start, end)
	if err != nil {
		return 0, err
	}
	if rx > tx {
		return 100 * float64(rx-tx) / float64(tx), nil
	}
	return 100 * float64(tx-rx) / float64(tx), nil
}

// verifyFlowsNoOngoingLoss measures all named flows over shared fresh windows.
func verifyFlowsNoOngoingLoss(t *testing.T, ate *ondatra.ATEDevice, flowNames []string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	lastMismatch := make(map[string]string, len(flowNames))
	for time.Until(deadline) >= lossWindow+counterSampleInterval {
		start := snapshotFlowCounters(t, ate, flowNames)
		waitForCounterWindow(t, ate.OTG(), gnmi.OTG().Flow(flowNames[0]).Counters().OutPkts().State(), time.Until(deadline))
		end := snapshotFlowCounters(t, ate, flowNames)
		allWithinTolerance := true
		for _, flowName := range flowNames {
			tx, rx, err := flowDeltas(start[flowName], end[flowName])
			if err != nil {
				t.Fatalf("Flow %s: %v", flowName, err)
			}
			mismatch, err := flowMismatch(start[flowName], end[flowName])
			if err != nil {
				t.Fatalf("Flow %s: %v", flowName, err)
			}
			lastMismatch[flowName] = fmt.Sprintf("mismatch %.8f%% tx=%d rx=%d start=(%d,%d) end=(%d,%d)", mismatch, tx, rx, start[flowName].GetOutPkts(), start[flowName].GetInPkts(), end[flowName].GetOutPkts(), end[flowName].GetInPkts())
			if mismatch > lossTolerancePct {
				allWithinTolerance = false
				continue
			}
			t.Logf("Flow %s steady-state TX/RX mismatch %.8f%% (tx=%d rx=%d), tolerance %.2f%%", flowName, mismatch, tx, rx, lossTolerancePct)
		}
		if allWithinTolerance {
			return
		}
	}
	t.Fatalf("Flow TX/RX mismatch did not settle within %v (last mismatches %v, want <= %.2f%%)", timeout, lastMismatch, lossTolerancePct)
}

// snapshotFlowCounters reads the requested OTG flow counters in one Get.
func snapshotFlowCounters(t *testing.T, ate *ondatra.ATEDevice, flowNames []string) map[string]*otg.Flow_Counters {
	t.Helper()
	wanted := make(map[string]bool, len(flowNames))
	for _, flowName := range flowNames {
		wanted[flowName] = true
	}
	counters := make(map[string]*otg.Flow_Counters, len(flowNames))
	for _, flow := range gnmi.GetAll(t, ate.OTG(), gnmi.OTG().FlowAny().State()) {
		name := flow.GetName()
		if wanted[name] {
			if flow.Counters == nil || flow.Counters.OutPkts == nil || flow.Counters.InPkts == nil {
				t.Fatalf("Flow %s missing Tx/Rx counters", name)
			}
			counters[name] = flow.Counters
		}
	}
	for _, flowName := range flowNames {
		if counters[flowName] == nil {
			t.Fatalf("Flow %s counters not present", flowName)
		}
	}
	return counters
}

// drainPort1 administratively disables DUT Port 1 (config/enabled=false,
// preserving the rest of the interface config per the canonical OC) and waits
// for the interface to report oper DOWN and admin-status DOWN. It is shared by
// RT-5.17.1 (the drain under test) and RT-5.17.2 (its drained precondition)
// so each subtest can run independently.
func drainPort1(t *testing.T, dut *ondatra.DUTDevice, bs *cfgplugins.BGPSession) {
	t.Helper()
	p1 := bs.OndatraDUTPorts[0]

	gnmi.Update(t, dut, gnmi.OC().Interface(p1.Name()).Enabled().Config(), false)
	verifyEnabledConfig(t, dut, p1.Name(), false)
	enabled := gnmi.OC().Interface(p1.Name()).Enabled()
	opts := dut.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(counterSampleInterval),
	)
	if _, ok := gnmi.Watch(t, opts, gnmi.OC().Interface(p1.Name()).OperStatus().State(), ifaceStatusTimeout, func(value *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		if value == nil || !value.IsPresent() {
			return false
		}
		got, present := gnmi.Lookup(t, dut, enabled.State()).Val()
		return present && !got
	}).Await(t); !ok {
		got, present := gnmi.Lookup(t, dut, enabled.State()).Val()
		t.Fatalf("Interface %s enabled state: got %v (present=%t), want false within %v", p1.Name(), got, present, ifaceStatusTimeout)
	}
	waitForAdminStatus(t, dut, p1.Name(), oc.Interface_AdminStatus_DOWN, ifaceStatusTimeout)
	waitForOperStatus(t, dut, p1.Name(), oc.Interface_OperStatus_DOWN, ifaceStatusTimeout)
}

// verifyEnabledConfig checks the configured enabled value, allowing an omitted true default.
func verifyEnabledConfig(t *testing.T, dut *ondatra.DUTDevice, portName string, want bool) {
	t.Helper()
	got, present := gnmi.Lookup(t, dut, gnmi.OC().Interface(portName).Enabled().Config()).Val()
	absentIsWant := !present && deviations.MissingValueForDefaults(dut) && want
	if (present && got == want) || absentIsWant {
		return
	}
	t.Fatalf("Interface %s enabled config: got %v (present=%t), want %v", portName, got, present, want)
}

// waitForAdminStatus and waitForOperStatus are small, test-owned watches
// for this interface-drain orchestration.
func waitForAdminStatus(t *testing.T, dut *ondatra.DUTDevice, portName string, want oc.E_Interface_AdminStatus, timeout time.Duration) {
	t.Helper()
	if deviations.MissingValueForDefaults(dut) {
		t.Logf("Skipping interface %s admin-status check due to MissingValueForDefaults; oper-status is still checked", portName)
		return
	}
	watch := gnmi.Watch(t, dut, gnmi.OC().Interface(portName).AdminStatus().State(), timeout, func(val *ygnmi.Value[oc.E_Interface_AdminStatus]) bool {
		got, ok := val.Val()
		return ok && got == want
	})
	if val, ok := watch.Await(t); !ok {
		if val == nil {
			t.Fatalf("Interface %s admin-status: no status received, want %v within %v", portName, want, timeout)
		}
		got, present := val.Val()
		t.Fatalf("Interface %s admin-status: got %v (present=%t), want %v within %v", portName, got, present, want, timeout)
	}
}

// waitForOperStatus watches the operational status of the specified interface until it matches the desired state or
// the timeout is reached.
func waitForOperStatus(t *testing.T, dut *ondatra.DUTDevice, portName string, want oc.E_Interface_OperStatus, timeout time.Duration) {
	t.Helper()
	watch := gnmi.Watch(t, dut, gnmi.OC().Interface(portName).OperStatus().State(), timeout, func(val *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		got, ok := val.Val()
		return ok && got == want
	})
	if val, ok := watch.Await(t); !ok {
		if val == nil {
			t.Fatalf("Interface %s oper-status: no status received, want %v within %v", portName, want, timeout)
		}
		got, present := val.Val()
		t.Fatalf("Interface %s oper-status: got %v (present=%t), want %v within %v", portName, got, present, want, timeout)
	}
}

// verifyBGPNeighborSessionState waits for ESTABLISHED, IDLE, or ACTIVE BGP state.
func verifyBGPNeighborSessionState(t *testing.T, dut *ondatra.DUTDevice, neighborAddress string, wantEstablished bool, timeout time.Duration) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	path := gnmi.OC().NetworkInstance(dni).Protocol(cfgplugins.PTBGP, deviations.DefaultBgpInstanceName(dut)).Bgp().Neighbor(neighborAddress).SessionState().State()
	opts := dut.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(time.Second),
	)
	watch := gnmi.Watch(t, opts, path, timeout, func(value *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		if value == nil {
			return false
		}
		state, present := value.Val()
		if !present {
			return false
		}
		if wantEstablished {
			return state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}
		return state == oc.Bgp_Neighbor_SessionState_IDLE || state == oc.Bgp_Neighbor_SessionState_ACTIVE
	})
	if value, ok := watch.Await(t); !ok {
		wantDesc := "ESTABLISHED"
		if !wantEstablished {
			wantDesc = "present IDLE or ACTIVE"
		}
		if value == nil {
			t.Fatalf("BGP neighbor %s session-state: no value, want %s within %v", neighborAddress, wantDesc, timeout)
		}
		state, present := value.Val()
		t.Fatalf("BGP neighbor %s session-state: got %v (present=%t), want %s within %v", neighborAddress, state, present, wantDesc, timeout)
	}
}

// isisLevelHasAdjacency treats unknown adjacency states as potentially UP when conservative.
func isisLevelHasAdjacency(level *oc.NetworkInstance_Protocol_Isis_Interface_Level, conservative bool) bool {
	for _, adjacency := range level.Adjacency {
		if adjacency == nil {
			if conservative {
				return true
			}
			continue
		}
		if adjacency.GetAdjacencyState() == oc.Isis_IsisInterfaceAdjState_UP ||
			(conservative && adjacency.GetAdjacencyState() == oc.Isis_IsisInterfaceAdjState_UNSET) {
			return true
		}
	}
	return false
}

// verifyISISAdjacencyState waits for the IS-IS L2 adjacency to reach the requested state.
func verifyISISAdjacencyState(t *testing.T, dut *ondatra.DUTDevice, instanceName, ifaceName string, wantUp bool, timeout time.Duration) {
	t.Helper()
	isisIfaceName := cfgplugins.ISISInterfaceName(dut, ifaceName)
	dni := deviations.DefaultNetworkInstance(dut)
	ifacePath := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, instanceName).Isis().Interface(isisIfaceName)
	opts := dut.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(counterSampleInterval),
	)
	watch := gnmi.Watch(t, opts, gnmi.OC().Interface(ifaceName).OperStatus().State(), timeout, func(value *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		if value == nil {
			return false
		}
		status, present := value.Val()
		if !present || (!wantUp && status != oc.Interface_OperStatus_DOWN) {
			return false
		}
		iface, ifacePresent := gnmi.Lookup(t, dut, ifacePath.Config()).Val()
		level, levelPresent := gnmi.Lookup(t, dut, ifacePath.Level(2).State()).Val()
		if !ifacePresent || iface == nil || !levelPresent || level == nil {
			return false
		}
		return isisLevelHasAdjacency(level, !wantUp) == wantUp
	})
	if _, ok := watch.Await(t); !ok {
		t.Fatalf("IS-IS L2 adjacency on %s: wantUp=%v not reached within %v", isisIfaceName, wantUp, timeout)
	}
}

// verifyOutPktsStopped requires the interface out-pkts counter to stay flat
// across a full lossWindow. The window is enforced by a SAMPLE-mode
// subscription (so it works whether or not the DUT supports ON_CHANGE), and
// the counter value is read with a fresh gnmi.Get at each window boundary.
// It retries until settle expires if the counter was still moving.
func verifyOutPktsStopped(t *testing.T, dut *ondatra.DUTDevice, portName string, settle time.Duration) {
	t.Helper()
	path := gnmi.OC().Interface(portName).Counters().OutPkts().State()
	deadline := time.Now().Add(settle)
	prev := gnmi.Get(t, dut, path)
	for time.Until(deadline) >= lossWindow+counterSampleInterval {
		waitForCounterWindow(t, dut, path, time.Until(deadline))
		got := gnmi.Get(t, dut, path)
		if got < prev {
			t.Fatalf("Interface %s out-pkts decreased from %d to %d", portName, prev, got)
		}
		if got == prev {
			t.Logf("Interface %s out-pkts stayed at %d for %v", portName, got, lossWindow)
			return
		}
		prev = got
	}
	t.Fatalf("Interface %s out-pkts did not settle within %v (last %d)", portName, settle, prev)
}

// verifyFIBInstalled confirms the un-drained port1 prefixes are re-installed
// into the DUT FIB via AFT telemetry (README RT-5.17.2 step 3).
func verifyFIBInstalled(t *testing.T, dut *ondatra.DUTDevice, v4Prefix, v6Prefix string, timeout time.Duration) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)

	v4Path := gnmi.OC().NetworkInstance(dni).Afts().Ipv4Entry(v4Prefix)
	if _, ok := gnmi.Watch(t, dut, v4Path.State(), timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		e, present := val.Val()
		return present && e != nil && e.GetPrefix() == v4Prefix
	}).Await(t); !ok {
		t.Fatalf("Prefix %s not re-installed into FIB within %v", v4Prefix, timeout)
	}
	t.Logf("Prefix %s re-installed into FIB", v4Prefix)

	v6Path := gnmi.OC().NetworkInstance(dni).Afts().Ipv6Entry(v6Prefix)
	if _, ok := gnmi.Watch(t, dut, v6Path.State(), timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		e, present := val.Val()
		return present && e != nil && e.GetPrefix() == v6Prefix
	}).Await(t); !ok {
		t.Fatalf("Prefix %s not re-installed into FIB within %v", v6Prefix, timeout)
	}
	t.Logf("Prefix %s re-installed into FIB", v6Prefix)
}

type flapBaseline struct {
	value     uint64
	timestamp bool
}

// captureBGPFlapBaseline records last-established or established-transitions telemetry.
func captureBGPFlapBaseline(t *testing.T, dut *ondatra.DUTDevice, neighbor string) flapBaseline {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	path := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp().Neighbor(neighbor)
	if ts, ok := gnmi.Lookup(t, dut, path.LastEstablished().State()).Val(); ok {
		return flapBaseline{value: ts, timestamp: true}
	}
	if count, ok := gnmi.Lookup(t, dut, path.EstablishedTransitions().State()).Val(); ok {
		return flapBaseline{value: uint64(count)}
	}
	t.Fatalf("BGP neighbor %s reports neither last-established nor established-transitions", neighbor)
	return flapBaseline{}
}

// verifyNoBGPFlap compares the last-established timestamp or established-
// transitions counter captured at baseline to detect a session flap.
func verifyNoBGPFlap(t *testing.T, dut *ondatra.DUTDevice, neighbor string, baseline flapBaseline) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	path := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp().Neighbor(neighbor)
	now, ok := uint64(0), false
	if baseline.timestamp {
		now, ok = gnmi.Lookup(t, dut, path.LastEstablished().State()).Val()
	} else {
		now, ok = gnmi.Lookup(t, dut, path.EstablishedTransitions().State()).Val()
	}
	if !ok {
		t.Errorf("BGP neighbor %s flap telemetry became unavailable", neighbor)
		return
	}
	if now != baseline.value {
		t.Errorf("BGP neighbor %s flapped during drain: %d -> %d", neighbor, baseline.value, now)
		return
	}
	t.Logf("BGP neighbor %s did not flap during drain", neighbor)
}

// captureISISFlapBaseline records the adjacency timestamp or circuit adj-changes counter.
func captureISISFlapBaseline(t *testing.T, dut *ondatra.DUTDevice, ifaceName string) flapBaseline {
	t.Helper()
	name := cfgplugins.ISISInterfaceName(dut, ifaceName)
	dni := deviations.DefaultNetworkInstance(dut)
	iface := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Isis().Interface(name)
	upPath := iface.Level(2).AdjacencyAny().UpTimestamp().State()
	for _, v := range gnmi.LookupAll(t, dut, upPath) {
		if ts, ok := v.Val(); ok {
			return flapBaseline{value: ts, timestamp: true}
		}
	}
	if count, ok := gnmi.Lookup(t, dut, iface.CircuitCounters().AdjChanges().State()).Val(); ok {
		return flapBaseline{value: uint64(count)}
	}
	t.Fatalf("IS-IS interface %s reports neither up-timestamp nor adj-changes", name)
	return flapBaseline{}
}

// verifyNoISISFlap compares the adjacency up-timestamp or circuit adj-changes
// counter captured at baseline to detect an adjacency flap.
func verifyNoISISFlap(t *testing.T, dut *ondatra.DUTDevice, ifaceName string, baseline flapBaseline) {
	t.Helper()
	name := cfgplugins.ISISInterfaceName(dut, ifaceName)
	dni := deviations.DefaultNetworkInstance(dut)
	iface := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Isis().Interface(name)
	now, ok := uint64(0), false
	if baseline.timestamp {
		for _, v := range gnmi.LookupAll(t, dut, iface.Level(2).AdjacencyAny().UpTimestamp().State()) {
			if now, ok = v.Val(); ok {
				break
			}
		}
	} else {
		count, present := gnmi.Lookup(t, dut, iface.CircuitCounters().AdjChanges().State()).Val()
		ok = present
		now = uint64(count)
	}
	if !ok {
		t.Errorf("IS-IS adjacency on %s flap telemetry became unavailable", name)
		return
	}
	lower, upper := now, baseline.value
	if lower > upper {
		lower, upper = upper, lower
	}
	delta := upper - lower
	if (!baseline.timestamp && delta != 0) || (baseline.timestamp && delta > isisFlapToleranceNs) {
		t.Errorf("IS-IS adjacency on %s flapped during drain: %d -> %d", name, baseline.value, now)
		return
	}
	t.Logf("IS-IS adjacency on %s did not flap during drain", name)
}

// flowRate validates and returns the current receive rate.
func flowRate(t *testing.T, ate *ondatra.ATEDevice, flowName string) float32 {
	t.Helper()
	m := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).State())
	if m == nil || len(m.GetOutFrameRate()) != 4 || len(m.GetInFrameRate()) != 4 {
		t.Fatalf("Flow %s missing or malformed frame rates", flowName)
	}
	txRate := ygot.BinaryToFloat32(m.GetOutFrameRate())
	rxRate := ygot.BinaryToFloat32(m.GetInFrameRate())
	if math.IsNaN(float64(txRate)) || math.IsInf(float64(txRate), 0) || math.IsNaN(float64(rxRate)) || math.IsInf(float64(rxRate), 0) || txRate <= 0 || rxRate <= 0 {
		t.Fatalf("Flow %s invalid frame rates: tx=%v rx=%v", flowName, txRate, rxRate)
	}
	if rxRate < txRate*minRateRatio {
		t.Errorf("Flow %s rate degraded: in-frame-rate %.0f < out-frame-rate %.0f", flowName, rxRate, txRate)
	}
	return rxRate
}

// verifyNoRateDegradation checks that a flow remains within tolerance of its baseline rate.
func verifyNoRateDegradation(t *testing.T, ate *ondatra.ATEDevice, flowName string, baseline float32) {
	t.Helper()
	rate := flowRate(t, ate, flowName)
	if rate < baseline*minRateRatio {
		t.Errorf("Flow %s receive rate degraded: %.0f vs baseline %.0f", flowName, rate, baseline)
	}
}

// testAdminDownDrain implements RT-5.17.1: administratively disable Port 1
// and validate that routing protocols tear down, forwarding on Port 1
// ceases, and Port 3 remains unaffected.
func testAdminDownDrain(t *testing.T, dut *ondatra.DUTDevice, bs *cfgplugins.BGPSession, baselineRates map[string]float32) {
	p1 := bs.OndatraDUTPorts[0]
	p3V4Est := captureBGPFlapBaseline(t, dut, bs.ATEPorts[2].IPv4)
	p3V6Est := captureBGPFlapBaseline(t, dut, bs.ATEPorts[2].IPv6)
	p3ISISUp := captureISISFlapBaseline(t, dut, bs.OndatraDUTPorts[2].Name())
	before := snapshotFlowCounters(t, bs.ATE, streamTwoFlows)
	drainPort1(t, dut, bs)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv4, false, bgpConvergeTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv6, false, bgpConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), p1.Name(), false, isisConvergeTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[2].IPv4, true, bgpConvergeTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[2].IPv6, true, bgpConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), bs.OndatraDUTPorts[2].Name(), true, isisConvergeTimeout)
	verifyNoBGPFlap(t, dut, bs.ATEPorts[2].IPv4, p3V4Est)
	verifyNoBGPFlap(t, dut, bs.ATEPorts[2].IPv6, p3V6Est)
	verifyNoISISFlap(t, dut, bs.OndatraDUTPorts[2].Name(), p3ISISUp)
	verifyOutPktsStopped(t, dut, p1.Name(), outPktsSettleTimeout)
	drained := snapshotFlowCounters(t, bs.ATE, []string{streamOneFlowV4, streamOneFlowV6})
	waitForCounterWindow(t, bs.ATE.OTG(), gnmi.OTG().Flow(streamOneFlowV4).Counters().OutPkts().State(), lossWindow+flowTxTimeout)
	for _, flow := range []string{streamOneFlowV4, streamOneFlowV6} {
		tx, rx, err := flowDeltas(drained[flow], flowCounters(t, bs.ATE, flow))
		if err != nil {
			t.Errorf("Flow %s: %v", flow, err)
		} else if rx != 0 {
			t.Errorf("Flow %s received %d packets after drain (tx=%d), want rx=0", flow, rx, tx)
		}
	}
	streamTwoEnd := snapshotFlowCounters(t, bs.ATE, streamTwoFlows)
	for _, flow := range streamTwoFlows {
		end := streamTwoEnd[flow]
		mismatch, err := flowMismatch(before[flow], end)
		if err != nil {
			t.Errorf("Flow %s: %v", flow, err)
		} else if mismatch > lossTolerancePct {
			t.Errorf("Flow %s TX/RX mismatch across drain %.8f%% (start=(%d,%d) end=(%d,%d)), want <= %.2f%%", flow, mismatch, before[flow].GetOutPkts(), before[flow].GetInPkts(), end.GetOutPkts(), end.GetInPkts(), lossTolerancePct)
		} else {
			t.Logf("Flow %s TX/RX mismatch across drain %.8f%%, within tolerance %.2f%%", flow, mismatch, lossTolerancePct)
		}
		verifyNoRateDegradation(t, bs.ATE, flow, baselineRates[flow])
	}
}

// testUnDrainRestore implements RT-5.17.2: re-enable Port 1 and validate
// full protocol and traffic restoration.
func testUnDrainRestore(t *testing.T, dut *ondatra.DUTDevice, bs *cfgplugins.BGPSession, baselineRates map[string]float32) {
	p1 := bs.OndatraDUTPorts[0]
	drainPort1(t, dut, bs)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv4, false, bgpConvergeTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv6, false, bgpConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), p1.Name(), false, isisConvergeTimeout)
	streamTwoStart := snapshotFlowCounters(t, bs.ATE, streamTwoFlows)
	gnmi.Update(t, dut, gnmi.OC().Interface(p1.Name()).Enabled().Config(), true)
	verifyEnabledConfig(t, dut, p1.Name(), true)
	if !deviations.MissingValueForDefaults(dut) {
		enabled := gnmi.OC().Interface(p1.Name()).Enabled()
		if got, ok := gnmi.Await(t, dut, enabled.State(), ifaceUpTimeout, true).Val(); !ok || !got {
			t.Fatalf("Interface %s enabled state did not reach true within %v", p1.Name(), ifaceUpTimeout)
		}
	}
	waitForAdminStatus(t, dut, p1.Name(), oc.Interface_AdminStatus_UP, ifaceUpTimeout)
	waitForOperStatus(t, dut, p1.Name(), oc.Interface_OperStatus_UP, ifaceUpTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv4, true, bgpConvergeTimeout)
	verifyBGPNeighborSessionState(t, dut, bs.ATEPorts[0].IPv6, true, bgpConvergeTimeout)
	verifyISISAdjacencyState(t, dut, deviations.DefaultNetworkInstance(dut), p1.Name(), true, isisConvergeTimeout)
	verifyFIBInstalled(t, dut, port1V4Prefix, port1V6Prefix, bgpConvergeTimeout)
	streamTwoEnd := snapshotFlowCounters(t, bs.ATE, streamTwoFlows)
	for _, flow := range streamTwoFlows {
		end := streamTwoEnd[flow]
		mismatch, err := flowMismatch(streamTwoStart[flow], end)
		if err != nil {
			t.Errorf("Flow %s: %v", flow, err)
		} else if mismatch > lossTolerancePct {
			t.Errorf("Flow %s TX/RX mismatch across un-drain %.8f%% (start=(%d,%d) end=(%d,%d)), want <= %.2f%%", flow, mismatch, streamTwoStart[flow].GetOutPkts(), streamTwoStart[flow].GetInPkts(), end.GetOutPkts(), end.GetInPkts(), lossTolerancePct)
		} else {
			t.Logf("Flow %s TX/RX mismatch across un-drain %.8f%%, within tolerance %.2f%%", flow, mismatch, lossTolerancePct)
		}
	}
	verifyFlowsNoOngoingLoss(t, bs.ATE, allFlows, lossConvergeTimeout)
	for _, flow := range allFlows {
		verifyNoRateDegradation(t, bs.ATE, flow, baselineRates[flow])
	}
}

// setCleanupBatch applies a cleanup batch without preventing later cleanup steps.
func setCleanupBatch(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, step string) {
	t.Helper()
	if msg := testt.CaptureFatal(t, func(t testing.TB) { batch.Set(t, dut) }); msg != nil {
		t.Errorf("Cleanup: %s failed: %s", step, *msg)
	}
}

// TestPhysicalInterfaceDrain implements RT-5.17.1 and RT-5.17.2.
func TestPhysicalInterfaceDrain(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	bs := cfgplugins.NewBGPSession(t, cfgplugins.PortCount4, nil).WithBGPInstanceName(deviations.DefaultBgpInstanceName(dut))
	bs.WithEBGP(
		t,
		[]oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
		[]string{bs.ATEPorts[0].Name, bs.ATEPorts[2].Name},
		false, false,
	)

	isisBatch := &gnmi.SetBatch{}
	cfgplugins.NewISIS(t, dut, &cfgplugins.ISISGlobalParams{
		DUTArea:             dutArea,
		DUTSysID:            dutSysID,
		NetworkInstanceName: deviations.DefaultNetworkInstance(dut),
		ISISInterfaceNames:  []string{bs.OndatraDUTPorts[0].Name(), bs.OndatraDUTPorts[2].Name()},
	}, isisBatch)

	configureATEISIS(t, bs, 0, ateSysIDPort1)
	configureATEISIS(t, bs, 2, ateSysIDPort3)

	advertiseBGPRoutes(t, bs, 0, port1V4Prefix, port1V6Prefix)
	advertiseBGPRoutes(t, bs, 2, port3V4Prefix, port3V6Prefix)

	configureTrafficStreams(t, bs)

	dni := deviations.DefaultNetworkInstance(dut)
	portNames := make([]string, 0, len(bs.OndatraDUTPorts))
	for _, port := range bs.OndatraDUTPorts {
		portNames = append(portNames, port.Name())
	}
	interfaceSnapshot := cfgplugins.SnapshotInterfacesConfig(t, dut, portNames)
	t.Cleanup(func() {
		batch := &gnmi.SetBatch{}
		cfgplugins.RestoreInterfacesConfig(t, dut, batch, interfaceSnapshot)
		setCleanupBatch(t, dut, batch, "restore DUT port configuration")
	})
	for _, p := range bs.OndatraDUTPorts {
		t.Cleanup(func() {
			gnmi.Delete(t, dut, gnmi.OC().Interface(p.Name()).Subinterface(0).Config())
		})
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, p := range bs.OndatraDUTPorts {
			t.Cleanup(func() {
				gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Interface(p.Name()+".0").Config())
			})
		}
	}
	t.Cleanup(func() {
		gnmi.Delete(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(cfgplugins.RPLPermitAll).Config())
	})
	t.Cleanup(func() {
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, dni).Config())
	})
	t.Cleanup(func() {
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Config())
	})
	t.Cleanup(func() {
		gnmi.Update(t, dut, gnmi.OC().Interface(bs.OndatraDUTPorts[0].Name()).Enabled().Config(), true)
	})
	if err := bs.PushDUT(t); err != nil {
		t.Fatalf("Failed to push DUT config: %v", err)
	}
	isisBatch.Set(t, dut)
	bs.ATE.OTG().PushConfig(t, bs.ATETop)
	bs.ATE.OTG().StartProtocols(t)
	t.Cleanup(func() {
		bs.ATE.OTG().StopProtocols(t)
	})

	verifyProtocolsUp(t, dut, bs)
	startTraffic(t, bs)
	t.Cleanup(func() {
		bs.ATE.OTG().StopTraffic(t)
	})
	verifyBaseline(t, bs)
	baselineRates := make(map[string]float32, len(allFlows))
	for _, flow := range allFlows {
		baselineRates[flow] = flowRate(t, bs.ATE, flow)
	}

	t.Run("RT-5.17.1_AdminDownDrain", func(t *testing.T) {
		testAdminDownDrain(t, dut, bs, baselineRates)
	})

	t.Run("RT-5.17.2_UnDrainTrafficRestoration", func(t *testing.T) {
		testUnDrainRestore(t, dut, bs, baselineRates)
	})
}

func TestFlowMismatchTolerance(t *testing.T) {
	for _, tc := range []struct {
		name        string
		startTx     uint64
		startRx     uint64
		endTx       uint64
		endRx       uint64
		wantWithin  bool
		wantFailure bool
	}{
		{name: "arista sample", startTx: 167570893, startRx: 167570790, endTx: 491819072, endRx: 491818946, wantWithin: true},
		{name: "at tolerance", endTx: 10000, endRx: 9999, wantWithin: true},
		{name: "above tolerance", endTx: 10000, endRx: 9998},
		{name: "excess receive", endTx: 10000, endRx: 10002},
		{name: "counter reset", startTx: 10, endTx: 9, wantFailure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := &otg.Flow_Counters{OutPkts: ygot.Uint64(tc.startTx), InPkts: ygot.Uint64(tc.startRx)}
			end := &otg.Flow_Counters{OutPkts: ygot.Uint64(tc.endTx), InPkts: ygot.Uint64(tc.endRx)}
			mismatch, err := flowMismatch(start, end)
			if (err != nil) != tc.wantFailure {
				t.Fatalf("flowMismatch() error = %v, want failure %t", err, tc.wantFailure)
			}
			if err == nil && (mismatch <= lossTolerancePct) != tc.wantWithin {
				t.Errorf("flowMismatch() = %.8f%%, want within %.2f%%: %t", mismatch, lossTolerancePct, tc.wantWithin)
			}
		})
	}
}
