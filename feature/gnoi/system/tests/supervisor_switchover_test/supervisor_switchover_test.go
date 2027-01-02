// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package supervisor_switchover_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/args"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	spb "github.com/openconfig/gnoi/system"
	"github.com/openconfig/gnoigo"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	maxSwitchoverTime = 30 * time.Minute
	gnoiDialTimeout   = 30 * time.Second
	// roleSettleTime is how long supervisor redundant-roles must stay unchanged before the
	// outcome of an accepted back-to-back SwitchControlProcessor request is classified.
	roleSettleTime = 5 * time.Minute
	// powerOnAttempts is how many times the gNOI-3.3.3 cleanup re-sends POWER_ENABLED to the
	// standby supervisor before reporting that it needs manual recovery.
	powerOnAttempts   = 2
	controlcardType   = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD
	activeController  = oc.Platform_ComponentRedundantRole_PRIMARY
	standbyController = oc.Platform_ComponentRedundantRole_SECONDARY
	ateLagName        = "Port-Channel1"
	flowName          = "Flow-LACP-Continuous"
	ipv4PrefixLen     = 30
	flowPPS           = 500
	flowPacketSize    = 512
)

var (
	dutSrc = attrs.Attributes{
		Desc:    "dutSrc",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
	}
	ateSrc = attrs.Attributes{
		Name:    "ateSrc",
		IPv4:    "192.0.2.2",
		MAC:     "02:00:01:01:01:01",
		IPv4Len: ipv4PrefixLen,
	}
	dutDst = attrs.Attributes{
		Desc:    "dutDst",
		IPv4:    "198.51.100.1",
		IPv4Len: ipv4PrefixLen,
	}
	ateDst = attrs.Attributes{
		Name:    "ateDst",
		IPv4:    "198.51.100.2",
		MAC:     "02:00:02:01:01:01",
		IPv4Len: ipv4PrefixLen,
	}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// configureDUT configures port1 in an LACP bundle (ingress) and port2 as a routed L3 egress port
// on the DUT per README "gNOI-3.3: Test environment setup".
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) ([]*ondatra.Port, string) {
	t.Helper()
	lagName := netutil.NextAggregateInterface(t, dut)
	t.Logf("INFO: [gNOI-3.3 Setup] Dynamically allocated aggregate interface %q on %s (%s)", lagName, dut.Name(), dut.Model())
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	allPorts := []*ondatra.Port{p1, p2}
	lagPorts := []*ondatra.Port{p1}

	t.Cleanup(func() {
		batch := &gnmi.SetBatch{}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			ni := deviations.DefaultNetworkInstance(dut)
			gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(ni).Interface(lagName+".0").Config())
			gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(ni).Interface(p2.Name()+".0").Config())
		}
		for _, port := range allPorts {
			gnmi.BatchDelete(batch, gnmi.OC().Interface(port.Name()).Config())
		}
		gnmi.BatchDelete(batch, gnmi.OC().Interface(lagName).Config())
		gnmi.BatchDelete(batch, gnmi.OC().Lacp().Interface(lagName).Config())
		batch.Set(t, dut)
	})

	if deviations.AggregateAtomicUpdate(dut) {
		t.Logf("WARNING: [gNOI-3.3 Setup] Deviation AggregateAtomicUpdate is enabled on %s (%s): performing atomic root update for aggregate %q.", dut.Name(), dut.Model(), lagName)
		gnmi.Delete(t, dut, gnmi.OC().Interface(lagName).Aggregation().MinLinks().Config())
		for _, port := range lagPorts {
			gnmi.Delete(t, dut, gnmi.OC().Interface(port.Name()).Ethernet().AggregateId().Config())
		}
		d := &oc.Root{}
		lacpIntf := d.GetOrCreateLacp().GetOrCreateInterface(lagName)
		lacpIntf.SetInterval(oc.Lacp_LacpPeriodType_FAST)
		lacpIntf.LacpMode = oc.Lacp_LacpActivityType_ACTIVE
		agg := d.GetOrCreateInterface(lagName)
		agg.GetOrCreateAggregation().LagType = oc.IfAggregate_AggregationType_LACP
		agg.Type = oc.IETFInterfaces_InterfaceType_ieee8023adLag
		for _, port := range lagPorts {
			i := d.GetOrCreateInterface(port.Name())
			i.GetOrCreateEthernet().AggregateId = ygot.String(lagName)
			i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
			if deviations.InterfaceEnabled(dut) {
				i.Enabled = ygot.Bool(true)
			}
		}
		gnmi.Update(t, dut, gnmi.OC().Config(), d)
	}

	batch := &gnmi.SetBatch{}

	t.Logf("INFO: [gNOI-3.3 Setup] Configuring aggregate LACP interface %q with LagType=LACP...", lagName)
	lagIntf := &oc.Interface{Name: ygot.String(lagName)}
	lagIntf.Type = oc.IETFInterfaces_InterfaceType_ieee8023adLag
	lagIntf.GetOrCreateAggregation().LagType = oc.IfAggregate_AggregationType_LACP
	lagIntf.Enabled = ygot.Bool(true)
	lagIntf.Description = ygot.String("LACP Port-Channel bundle for Supervisor Switchover test")
	sub := lagIntf.GetOrCreateSubinterface(0)
	s4 := sub.GetOrCreateIpv4()
	if !deviations.IPv4MissingEnabled(dut) {
		if deviations.InterfaceEnabled(dut) {
			t.Logf("WARNING: [gNOI-3.3 Setup] Deviation InterfaceEnabled is enabled on %s (%s): setting subinterface 0 IPv4 enabled=true on %q.", dut.Name(), dut.Model(), lagName)
		}
		s4.Enabled = ygot.Bool(true)
	}
	s4.GetOrCreateAddress(dutSrc.IPv4).PrefixLength = ygot.Uint8(dutSrc.IPv4Len)

	gnmi.BatchReplace(batch, gnmi.OC().Interface(lagName).Config(), lagIntf)

	t.Logf("INFO: [gNOI-3.3 Setup] Configuring LACP parameters (ACTIVE, FAST) on aggregate interface %q...", lagName)
	lacp := &oc.Lacp_Interface{Name: ygot.String(lagName)}
	lacp.LacpMode = oc.Lacp_LacpActivityType_ACTIVE
	lacp.Interval = oc.Lacp_LacpPeriodType_FAST
	gnmi.BatchReplace(batch, gnmi.OC().Lacp().Interface(lagName).Config(), lacp)

	for _, port := range lagPorts {
		t.Logf("INFO: [gNOI-3.3 Setup] Binding member interface %q to aggregate %q...", port.Name(), lagName)
		intf := &oc.Interface{Name: ygot.String(port.Name())}
		intf.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
		intf.Enabled = ygot.Bool(true)
		eth := intf.GetOrCreateEthernet()
		eth.AggregateId = ygot.String(lagName)
		gnmi.BatchReplace(batch, gnmi.OC().Interface(port.Name()).Config(), intf)
	}

	t.Logf("INFO: [gNOI-3.3 Setup] Configuring egress L3 interface %q with IPv4 %s/%d...", p2.Name(), dutDst.IPv4, dutDst.IPv4Len)
	dstIntf := &oc.Interface{Name: ygot.String(p2.Name())}
	dstIntf.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	dstIntf.Enabled = ygot.Bool(true)
	dstIntf.Description = ygot.String(dutDst.Desc)
	dstSub := dstIntf.GetOrCreateSubinterface(0)
	dstS4 := dstSub.GetOrCreateIpv4()
	if !deviations.IPv4MissingEnabled(dut) {
		dstS4.Enabled = ygot.Bool(true)
	}
	dstS4.GetOrCreateAddress(dutDst.IPv4).PrefixLength = ygot.Uint8(dutDst.IPv4Len)
	gnmi.BatchReplace(batch, gnmi.OC().Interface(p2.Name()).Config(), dstIntf)

	t.Logf("INFO: [gNOI-3.3 Setup] Applying batch configuration for aggregate, LACP, member %q, and egress %q...", p1.Name(), p2.Name())
	batch.Set(t, dut)

	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		ni := deviations.DefaultNetworkInstance(dut)
		t.Logf("WARNING: [gNOI-3.3 Setup] Deviation ExplicitInterfaceInDefaultVRF is enabled on %s (%s): assigning %q and %q subinterface 0 to default VRF %q.", dut.Name(), dut.Model(), lagName, p2.Name(), ni)
		fptest.AssignToNetworkInstance(t, dut, lagName, ni, 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), ni, 0)
	}

	return lagPorts, lagName
}

// configureOTG configures the IXIA/ATE LACP bundle on port1, egress L3 endpoint on port2,
// and continuous transit traffic flow per README "gNOI-3.3: Test environment setup".
func configureOTG(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	p1 := ate.Port(t, "port1")
	p2 := ate.Port(t, "port2")
	top.Ports().Add().SetName(p1.ID())
	top.Ports().Add().SetName(p2.ID())

	lag := top.Lags().Add().SetName(ateLagName)
	lag.Protocol().Lacp().SetActorKey(1).SetActorSystemPriority(1).SetActorSystemId(ateSrc.MAC)
	lp1 := lag.Ports().Add().SetPortName(p1.ID())
	lp1.Ethernet().SetMac("02:00:01:01:01:02").SetName(p1.ID() + ".mac")
	lp1.Lacp().SetActorActivity("active").SetActorPortNumber(1).SetActorPortPriority(1).SetLacpduTimeout(0)

	ateSrcDev := top.Devices().Add().SetName(ateSrc.Name)
	ethSrc := ateSrcDev.Ethernets().Add().SetName(ateSrc.Name + ".eth").SetMac(ateSrc.MAC)
	ethSrc.Connection().SetLagName(lag.Name())
	ethSrc.Ipv4Addresses().Add().SetName(ateSrc.Name + ".IPv4").SetAddress(ateSrc.IPv4).SetGateway(dutSrc.IPv4).SetPrefix(uint32(ateSrc.IPv4Len))

	ateDstDev := top.Devices().Add().SetName(ateDst.Name)
	ethDst := ateDstDev.Ethernets().Add().SetName(ateDst.Name + ".eth").SetMac(ateDst.MAC)
	ethDst.Connection().SetPortName(p2.ID())
	ethDst.Ipv4Addresses().Add().SetName(ateDst.Name + ".IPv4").SetAddress(ateDst.IPv4).SetGateway(dutDst.IPv4).SetPrefix(uint32(ateDst.IPv4Len))

	flow := top.Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().
		SetTxNames([]string{ateSrc.Name + ".IPv4"}).
		SetRxNames([]string{ateDst.Name + ".IPv4"})
	flow.Size().SetFixed(flowPacketSize)
	flow.Rate().SetPps(flowPPS)
	flow.Duration().Continuous()

	ethPkt := flow.Packet().Add().Ethernet()
	ethPkt.Src().SetValue(ateSrc.MAC)
	ipPkt := flow.Packet().Add().Ipv4()
	ipPkt.Src().SetValue(ateSrc.IPv4)
	ipPkt.Dst().SetValue(ateDst.IPv4)

	return top
}

// verifyLACPState validates that the LAG, LACP member port(s), and egress port are OperStatus=UP
// and LACP member(s) are IN_SYNC, Collecting, and Distributing per README "gNOI-3.3.1 Step 3".
func verifyLACPState(t *testing.T, dut *ondatra.DUTDevice, ports []*ondatra.Port, lagName string) {
	t.Helper()
	t.Logf("INFO: [gNOI-3.3.1 Step 3] Waiting for aggregate interface %q OperStatus=UP...", lagName)
	gnmi.Await(t, dut, gnmi.OC().Interface(lagName).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)

	if lagTypeVal := gnmi.Lookup(t, dut, gnmi.OC().Interface(lagName).Aggregation().LagType().State()); lagTypeVal.IsPresent() {
		val, _ := lagTypeVal.Val()
		t.Logf("INFO: [gNOI-3.3.1 Step 3] Verified aggregate interface %q LagType state: %v", lagName, val)
	} else {
		t.Logf("WARNING: [gNOI-3.3.1 Step 3] Aggregate interface %q LagType state not reported by device telemetry", lagName)
	}

	for _, port := range ports {
		t.Logf("INFO: [gNOI-3.3.1 Step 3] Waiting for member interface %q OperStatus=UP...", port.Name())
		gnmi.Await(t, dut, gnmi.OC().Interface(port.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
		t.Logf("INFO: [gNOI-3.3.1 Step 3] Waiting for member interface %q LACP synchronization=IN_SYNC, collecting=true, distributing=true...", port.Name())
		memberPath := gnmi.OC().Lacp().Interface(lagName).Member(port.Name())
		gnmi.Await(t, dut, memberPath.Synchronization().State(), 2*time.Minute, oc.Lacp_LacpSynchronizationType_IN_SYNC)
		gnmi.Await(t, dut, memberPath.Collecting().State(), 2*time.Minute, true)
		gnmi.Await(t, dut, memberPath.Distributing().State(), 2*time.Minute, true)
	}

	p2 := dut.Port(t, "port2")
	t.Logf("INFO: [gNOI-3.3.1 Step 3] Waiting for egress interface %q OperStatus=UP...", p2.Name())
	gnmi.Await(t, dut, gnmi.OC().Interface(p2.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
}

// verifyZeroTrafficLoss stops OTG traffic, verifies zero packet loss (txPkts > 0 && txPkts == rxPkts),
// and optionally restarts traffic for subsequent subtests per README "gNOI-3.3.1 Step 3",
// "gNOI-3.3.2 Step 3", and "gNOI-3.3.3 Step 4".
func verifyZeroTrafficLoss(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config, restartTraffic bool) {
	t.Helper()
	otg := ate.OTG()
	otg.StopTraffic(t)
	otgutils.LogFlowMetrics(t, otg, top)
	for _, f := range top.Flows().Items() {
		var txPkts, rxPkts uint64
		_, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(f.Name()).State(), 1*time.Minute, func(val *ygnmi.Value[*otgtelemetry.Flow]) bool {
			flowMetrics, present := val.Val()
			if !present || flowMetrics == nil || flowMetrics.GetCounters() == nil {
				return false
			}
			txPkts = flowMetrics.GetCounters().GetOutPkts()
			rxPkts = flowMetrics.GetCounters().GetInPkts()
			return txPkts > 0 && txPkts == rxPkts
		}).Await(t)
		if !ok {
			t.Errorf("Flow %s failed zero traffic loss check (Tx=%d, Rx=%d, want Tx > 0 && Tx == Rx)", f.Name(), txPkts, rxPkts)
			continue
		}
		t.Logf("INFO: [gNOI-3.3 Traffic] Flow %s verified zero packet loss (Tx=%d, Rx=%d)", f.Name(), txPkts, rxPkts)
	}
	if restartTraffic {
		otg.StartTraffic(t)
	}
}

// TestSupervisorSwitchover executes test plan gNOI-3.3 (gNOI-3.3.1, gNOI-3.3.2, gNOI-3.3.3).
func TestSupervisorSwitchover(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	controllerCards := components.FindComponentsByType(t, dut, controlcardType)
	t.Logf("INFO: [gNOI-3.3] Found controller card list: %v", controllerCards)

	if *args.NumControllerCards >= 0 && len(controllerCards) != *args.NumControllerCards {
		t.Errorf("Incorrect number of controller cards: got %v, want exactly %v (specified by flag)", len(controllerCards), *args.NumControllerCards)
	}
	if got, want := len(controllerCards), 2; got < want {
		t.Skipf("Not enough controller cards for the test on %v: got %v, want at least %v", dut.Model(), got, want)
	}

	// gNOI-3.3 Test environment setup: Configure LACP port-channel and start continuous OTG traffic.
	dutPorts, lagName := configureDUT(t, dut)
	otgTop := configureOTG(t, ate)
	otg := ate.OTG()
	otg.PushConfig(t, otgTop)
	otg.StartProtocols(t)

	verifyLACPState(t, dut, dutPorts, lagName)
	otgutils.WaitForARP(t, otg, otgTop, "IPv4")
	otg.StartTraffic(t)
	t.Cleanup(func() {
		otg.StopTraffic(t)
	})
	verifyZeroTrafficLoss(t, ate, otgTop, true)

	intfsOperStatusUPBeforeSwitch := helpers.FetchOperStatusUPIntfs(t, dut, *args.CheckInterfacesInBinding)

	// gNOI-3.3.1: Supervisor Switchover and Recovery Validation
	t.Run("RecoveryValidation", func(t *testing.T) {
		t.Log("INFO: [gNOI-3.3.1] Starting Supervisor Switchover and Recovery Validation subtest.")
		testRecoveryValidation(t, dut, ate, otgTop, controllerCards, dutPorts, lagName, intfsOperStatusUPBeforeSwitch)
	})

	// gNOI-3.3.2: Back-to-Back Switchover (Negative Case)
	t.Run("BackToBackSwitchover", func(t *testing.T) {
		t.Log("INFO: [gNOI-3.3.2] Starting Back-to-Back Switchover (Negative Case) subtest.")
		testBackToBackSwitchover(t, dut, ate, otgTop, controllerCards)
	})

	// gNOI-3.3.3: Switchover with Power-Disabled Standby (Negative Case)
	t.Run("PowerDisabledStandby", func(t *testing.T) {
		t.Log("INFO: [gNOI-3.3.3] Starting Switchover with Power-Disabled Standby (Negative Case) subtest.")
		if deviations.SkipControllerCardPowerAdmin(dut) {
			t.Logf("WARNING: [gNOI-3.3.3] Deviation SkipControllerCardPowerAdmin is enabled on %s (%s): controller card power-admin-state is unsupported. Skipping PowerDisabledStandby subtest.", dut.Name(), dut.Model())
			t.Skip("Skipping PowerDisabledStandby switchover test due to deviation SkipControllerCardPowerAdmin")
		}
		testPowerDisabledStandby(t, dut, ate, otgTop, controllerCards)
	})
}

// lookupWithGetFallback performs a ygnmi.Lookup and, if unary gNMI.Get (`ygnmi.WithUseGet()`)
// is rejected with Unimplemented/Unsupported 'type' (e.g. on Junos EVO where gNMI.Get only supports
// CONFIG paths), automatically falls back to one-shot gNMI.Subscribe (`mode: ONCE`) via `ygnmi.Lookup`.
func lookupWithGetFallback[T any](t *testing.T, dut *ondatra.DUTDevice, c *ygnmi.Client, q ygnmi.SingletonQuery[T], opts *[]ygnmi.Option, stepContext string) (*ygnmi.Value[T], error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	val, err := ygnmi.Lookup(ctx, c, q, (*opts)...)
	cancel()
	if err != nil && len(*opts) > 0 && (strings.Contains(err.Error(), "Unimplemented") || strings.Contains(err.Error(), "Unsupported 'type'")) {
		t.Logf("INFO: [%s] Device %s (%s) does not support unary gNMI.Get for STATE paths; switching polling to one-shot gNMI.Subscribe (mode: ONCE) via ygnmi.Lookup.", stepContext, dut.Name(), dut.Model())
		*opts = nil
		ctxRetry, cancelRetry := context.WithTimeout(context.Background(), 10*time.Second)
		val, err = ygnmi.Lookup(ctxRetry, c, q)
		cancelRetry()
	}
	return val, err
}

// findStandbyControllerCard gets a list of two components and finds out the active and standby controller_cards.
func findStandbyControllerCard(t *testing.T, dut *ondatra.DUTDevice, supervisors []string) (string, string) {
	t.Helper()
	var activeCC, standbyCC string
	for _, supervisor := range supervisors {
		// Use a robust polling loop with bound contexts to prevent zombie Subscribe hangs
		// when the control plane is actively flapping.
		start := time.Now()
		var role oc.E_Platform_ComponentRedundantRole

		c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
		if err != nil {
			t.Fatalf("Failed to create ygnmi client for findStandbyControllerCard: %v", err)
		}

		var opts []ygnmi.Option
		if deviations.SwitchoverSubscribeUnsupported(dut) {
			opts = append(opts, ygnmi.WithUseGet())
		}

		for time.Since(start) < 10*time.Minute {
			val, err := lookupWithGetFallback(t, dut, c, gnmi.OC().Component(supervisor).RedundantRole().State(), &opts, "findStandbyControllerCard")
			if err == nil {
				if r, present := val.Val(); present && r != oc.Platform_ComponentRedundantRole_UNSET {
					role = r
					break
				}
			}
			time.Sleep(10 * time.Second)
		}

		if role == oc.Platform_ComponentRedundantRole_UNSET {
			t.Fatalf("DUT did not reach target state within %v for %v", 10*time.Minute, supervisor)
		}

		t.Logf("Component(supervisor).RedundantRole().Get(t): %v, Role: %v", supervisor, role)
		if role == standbyController {
			standbyCC = supervisor
		} else if role == activeController {
			activeCC = supervisor
		} else {
			t.Fatalf("Expected controller %s to be active or standby, got %v", supervisor, role)
		}
	}
	if standbyCC == "" || activeCC == "" {
		t.Fatalf("Expected non-empty activeCC and standbyCC, got activeCC: %v, standbyCC: %v", activeCC, standbyCC)
	}
	t.Logf("Detected activeCC: %v, standbyCC: %v", activeCC, standbyCC)

	return standbyCC, activeCC
}

// awaitSupervisorRoles (gNOI-3.3.1 Step 2 / gNOI-3.3.2 Step 3) awaits the expected
// PRIMARY and SECONDARY redundant-role states across supervisor switchovers.
func awaitSupervisorRoles(t *testing.T, dut *ondatra.DUTDevice, expectedPrimary, expectedSecondary string, timeout time.Duration) error {
	t.Helper()

	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return fmt.Errorf("failed to create ygnmi client: %w", err)
	}

	qPrimary := gnmi.OC().Component(expectedPrimary).RedundantRole().State()
	qSecondary := gnmi.OC().Component(expectedSecondary).RedundantRole().State()

	primaryReady := false
	secondaryReady := false

	var opts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		t.Logf("WARNING: [awaitSupervisorRoles] Deviation SwitchoverSubscribeUnsupported on %s (%s): polling redundant-role via unary gNMI.Get for up to %v (awaiting %s=PRIMARY, %s=SECONDARY).", dut.Name(), dut.Model(), timeout, expectedPrimary, expectedSecondary)
		opts = append(opts, ygnmi.WithUseGet())
	} else {
		t.Logf("INFO: [awaitSupervisorRoles] Polling redundant-role via one-shot gNMI.Subscribe (mode: ONCE) on %s (%s) for up to %v (awaiting %s=PRIMARY, %s=SECONDARY)...", dut.Name(), dut.Model(), timeout, expectedPrimary, expectedSecondary)
	}

	start := time.Now()
	for time.Since(start) < timeout {
		if !primaryReady {
			val, err := lookupWithGetFallback(t, dut, c, qPrimary, &opts, "awaitSupervisorRoles")
			if err != nil {
				t.Logf("DEBUG: [%.1fs] Error fetching primary role: %v", time.Since(start).Seconds(), err)
			} else if role, present := val.Val(); present {
				t.Logf("DEBUG: [%.1fs] %s RedundantRole = %v", time.Since(start).Seconds(), expectedPrimary, role)
				if role == oc.Platform_ComponentRedundantRole_PRIMARY {
					primaryReady = true
					t.Logf("INFO: Supervisor %q reached PRIMARY role.", expectedPrimary)
				}
			}
		}

		if !secondaryReady {
			val, err := lookupWithGetFallback(t, dut, c, qSecondary, &opts, "awaitSupervisorRoles")
			if err != nil {
				t.Logf("DEBUG: [%.1fs] Error fetching secondary role: %v", time.Since(start).Seconds(), err)
			} else if role, present := val.Val(); present {
				t.Logf("DEBUG: [%.1fs] %s RedundantRole = %v", time.Since(start).Seconds(), expectedSecondary, role)
				if role == oc.Platform_ComponentRedundantRole_SECONDARY {
					secondaryReady = true
					t.Logf("INFO: Supervisor %q reached SECONDARY role.", expectedSecondary)
				}
			}
		}

		if primaryReady && secondaryReady {
			t.Logf("SUCCESS: Supervisors reached expected redundant roles.")
			return nil
		}

		time.Sleep(10 * time.Second)
	}

	var errMsgs []string
	if !primaryReady {
		errMsgs = append(errMsgs, fmt.Sprintf("supervisor %q failed to reach PRIMARY role within %v", expectedPrimary, timeout))
	}
	if !secondaryReady {
		errMsgs = append(errMsgs, fmt.Sprintf("supervisor %q failed to reach SECONDARY role within %v", expectedSecondary, timeout))
	}
	return fmt.Errorf("supervisor switchover validation failed due to timeout: %s", strings.Join(errMsgs, "; "))
}

// roleOutcome classifies the supervisor redundant-roles observed after an accepted
// back-to-back SwitchControlProcessor request (gNOI-3.3.2 Step 3).
type roleOutcome int

const (
	// roleOutcomeUnknown means neither role assignment stayed unchanged for the settle time.
	roleOutcomeUnknown roleOutcome = iota
	// roleOutcomeUnchanged means the roles set by the first switchover held: the second
	// request was a no-op.
	roleOutcomeUnchanged
	// roleOutcomeReverted means a second switchover restored the original roles.
	roleOutcomeReverted
)

func (o roleOutcome) String() string {
	switch o {
	case roleOutcomeUnchanged:
		return "UNCHANGED"
	case roleOutcomeReverted:
		return "REVERTED"
	default:
		return "UNKNOWN"
	}
}

// awaitStableRoleOutcome polls the redundant-role of postSwitchPrimary and postSwitchSecondary
// (the roles expected after the first gNOI-3.3.2 switchover) until one of the two possible role
// assignments stays unchanged for settle: postSwitchPrimary=PRIMARY/postSwitchSecondary=SECONDARY
// (roleOutcomeUnchanged) or the reverse (roleOutcomeReverted). It returns roleOutcomeUnknown if
// neither does within timeout. Read errors (e.g. while a supervisor restarts) restart the settle
// window. The returned string describes the last roles observed.
func awaitStableRoleOutcome(t *testing.T, dut *ondatra.DUTDevice, postSwitchPrimary, postSwitchSecondary string, settle, timeout time.Duration) (roleOutcome, string) {
	t.Helper()
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return roleOutcomeUnknown, fmt.Sprintf("failed to create ygnmi client: %v", err)
	}
	var opts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		opts = append(opts, ygnmi.WithUseGet())
	}
	readRole := func(name string) (oc.E_Platform_ComponentRedundantRole, error) {
		val, err := lookupWithGetFallback(t, dut, c, gnmi.OC().Component(name).RedundantRole().State(), &opts, "gNOI-3.3.2 Step 3")
		if err != nil {
			return oc.Platform_ComponentRedundantRole_UNSET, err
		}
		role, present := val.Val()
		if !present {
			return oc.Platform_ComponentRedundantRole_UNSET, fmt.Errorf("redundant-role not present")
		}
		return role, nil
	}

	start := time.Now()
	candidate := roleOutcomeUnknown
	candidateSince := start
	last := "no role reading yet"
	for time.Since(start) < timeout {
		primaryRole, primaryErr := readRole(postSwitchPrimary)
		secondaryRole, secondaryErr := readRole(postSwitchSecondary)
		observed := roleOutcomeUnknown
		if primaryErr != nil || secondaryErr != nil {
			last = fmt.Sprintf("%s=%v (err: %v), %s=%v (err: %v)", postSwitchPrimary, primaryRole, primaryErr, postSwitchSecondary, secondaryRole, secondaryErr)
		} else {
			last = fmt.Sprintf("%s=%v, %s=%v", postSwitchPrimary, primaryRole, postSwitchSecondary, secondaryRole)
			switch {
			case primaryRole == activeController && secondaryRole == standbyController:
				observed = roleOutcomeUnchanged
			case primaryRole == standbyController && secondaryRole == activeController:
				observed = roleOutcomeReverted
			}
		}
		if observed != candidate {
			t.Logf("DEBUG: [gNOI-3.3.2 Step 3] [%.1fs] Supervisor roles: %s (outcome so far: %v)", time.Since(start).Seconds(), last, observed)
			candidate = observed
			candidateSince = time.Now()
		}
		if candidate != roleOutcomeUnknown && time.Since(candidateSince) >= settle {
			t.Logf("INFO: [gNOI-3.3.2 Step 3] Supervisor roles stayed unchanged for %v (%s): outcome %v.", settle, last, candidate)
			return candidate, last
		}
		time.Sleep(10 * time.Second)
	}
	return roleOutcomeUnknown, last
}

// setControllerCardPowerState (gNOI-3.3.3 Step 1) updates the controller card
// power-admin-state (POWER_DISABLED / POWER_ENABLED) and verifies state and oper-status
// transition, failing the test via t.Fatal if any step does not complete.
func setControllerCardPowerState(t *testing.T, dut *ondatra.DUTDevice, cardName string, powerType oc.E_Platform_ComponentPowerType, timeout time.Duration) {
	t.Helper()
	if err := trySetControllerCardPowerState(t, dut, cardName, powerType, timeout); err != nil {
		t.Fatal(err)
	}
}

// trySetControllerCardPowerState updates the controller card power-admin-state and waits up to
// timeout each for power-admin-state and oper-status to reach the expected values. It returns an
// error instead of failing the test so that callers running in t.Cleanup can still restore and
// report DUT state. Read errors and observed values are logged whenever they change, so a
// timeout shows what the DUT actually reported.
func trySetControllerCardPowerState(t *testing.T, dut *ondatra.DUTDevice, cardName string, powerType oc.E_Platform_ComponentPowerType, timeout time.Duration) error {
	t.Helper()
	c := gnmi.OC().Component(cardName)
	yc, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return fmt.Errorf("failed to create ygnmi client in setControllerCardPowerState: %w", err)
	}
	if deviations.PowerDisableEnableLeafRefValidation(dut) {
		t.Logf("WARNING: [PowerAdminState] Deviation PowerDisableEnableLeafRefValidation is enabled for %s (%s): pre-creating /components/component[name=%s]/config leafref before updating power-admin-state.", dut.Name(), dut.Model(), cardName)
		if _, err := ygnmi.Update(context.Background(), yc, c.Config(), &oc.Component{Name: ygot.String(cardName)}); err != nil {
			return fmt.Errorf("Update(t) on dut(%s) at %v: %w", dut.Name(), c.Config(), err)
		}
	}

	start := time.Now()
	t.Logf("INFO: [PowerAdminState] Setting %s power-admin-state to %v...", cardName, powerType)
	for attempt := 1; attempt <= 6; attempt++ {
		_, err = ygnmi.Replace(context.Background(), yc, c.ControllerCard().PowerAdminState().Config(), powerType)
		if err == nil {
			break
		}
		if attempt < 6 && (strings.Contains(err.Error(), "remote commit-configuration failed") || strings.Contains(err.Error(), "configuration database modified")) {
			t.Logf("WARNING: [PowerAdminState] Transient commit error setting %s power-admin-state to %v (attempt %d/6): %v; retrying in 10s...", cardName, powerType, attempt, err)
			time.Sleep(10 * time.Second)
			continue
		}
		return fmt.Errorf("Replace(t) on dut(%s) at %v: %w", dut.Name(), c.ControllerCard().PowerAdminState().Config(), err)
	}

	var opts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		t.Logf("WARNING: [PowerAdminState] Deviation SwitchoverSubscribeUnsupported on %s (%s): gNMI Subscribe streams drop or stall during supervisor power toggles. Bypassing gNMI Subscribe stream via unary gNMI.Get (ygnmi.WithUseGet()) polling to prevent test/DUT hang.", dut.Name(), dut.Model())
		opts = append(opts, ygnmi.WithUseGet())
	}

	powerMatched := false
	lastPower := "no reading yet"
	for time.Since(start) < timeout {
		val, err := lookupWithGetFallback(t, dut, yc, c.ControllerCard().PowerAdminState().State(), &opts, "PowerAdminState")
		var observed string
		switch {
		case err != nil:
			observed = fmt.Sprintf("read error: %v", err)
		default:
			power, present := val.Val()
			if !present {
				observed = "not present"
				break
			}
			if power == powerType {
				powerMatched = true
				t.Logf("Component %s, power-admin-state reached %v after %.2f minutes", cardName, power, time.Since(start).Minutes())
			}
			observed = power.String()
		}
		if powerMatched {
			break
		}
		if observed != lastPower {
			t.Logf("DEBUG: [PowerAdminState] [%.1fm] %s power-admin-state: %s (want %v)", time.Since(start).Minutes(), cardName, observed, powerType)
			lastPower = observed
		}
		time.Sleep(10 * time.Second)
	}
	if !powerMatched {
		return fmt.Errorf("Component %s, power-admin-state did not reach %v within %v (last observed: %s)", cardName, powerType, timeout, lastPower)
	}

	wantOper := oc.PlatformTypes_COMPONENT_OPER_STATUS_DISABLED
	if powerType == oc.Platform_ComponentPowerType_POWER_ENABLED {
		wantOper = oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE
	}

	startOper := time.Now()
	operMatched := false
	lastOper := "no reading yet"
	for time.Since(startOper) < timeout {
		val, err := lookupWithGetFallback(t, dut, yc, c.OperStatus().State(), &opts, "PowerAdminState")
		var observed string
		switch {
		case err != nil:
			observed = fmt.Sprintf("read error: %v", err)
		default:
			oper, present := val.Val()
			if !present {
				observed = "not present"
				break
			}
			if oper == wantOper {
				operMatched = true
				t.Logf("Component %s, oper-status reached %v after %.2f minutes", cardName, oper, time.Since(startOper).Minutes())
			}
			observed = oper.String()
		}
		if operMatched {
			break
		}
		if observed != lastOper {
			t.Logf("DEBUG: [PowerAdminState] [%.1fm] %s oper-status: %s (want %v)", time.Since(startOper).Minutes(), cardName, observed, wantOper)
			lastOper = observed
		}
		time.Sleep(10 * time.Second)
	}
	if !operMatched {
		return fmt.Errorf("Component %s oper-status did not reach %v within %v (last observed: %s)", cardName, wantOper, timeout, lastOper)
	}
	return nil
}

// restoreControllerCardPower (gNOI-3.3.3 Cleanup) re-enables power on a controller card,
// re-sending POWER_ENABLED up to powerOnAttempts times within maxSwitchoverTime in total.
func restoreControllerCardPower(t *testing.T, dut *ondatra.DUTDevice, cardName string) error {
	t.Helper()
	perAttempt := maxSwitchoverTime / powerOnAttempts
	var err error
	for attempt := 1; attempt <= powerOnAttempts; attempt++ {
		if err = trySetControllerCardPowerState(t, dut, cardName, oc.Platform_ComponentPowerType_POWER_ENABLED, perAttempt); err == nil {
			return nil
		}
		t.Logf("WARNING: [gNOI-3.3.3 Cleanup] Power-on attempt %d/%d for supervisor %s failed: %v", attempt, powerOnAttempts, cardName, err)
	}
	return fmt.Errorf("re-enabling power on supervisor %s failed after %d attempts: %w", cardName, powerOnAttempts, err)
}

// awaitSwitchoverReady waits for `/components/component[name=targetSupervisor]/state/switchover-ready`
// to report true (polling via one-shot gNMI.Subscribe mode: ONCE by default, or unary gNMI.Get when
// `deviations.SwitchoverSubscribeUnsupported(dut)` is set) and records any timeout or leaf
// mismatch via `t.Errorf` rather than aborting with `gnmi.Await`.
func awaitSwitchoverReady(t *testing.T, dut *ondatra.DUTDevice, targetSupervisor string, timeout time.Duration, stepContext string) bool {
	t.Helper()
	t.Logf("INFO: [%s] Waiting up to %v for /components/component[name=%s]/state/switchover-ready to report true...", stepContext, timeout, targetSupervisor)

	start := time.Now()
	var lastTargetReady bool
	var lastTargetPresent bool

	var opts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		t.Logf("WARNING: [%s] Deviation SwitchoverSubscribeUnsupported is enabled on %s (%s): bypassing gNMI Subscribe stream via unary gNMI.Get (ygnmi.WithUseGet()) polling to prevent stream stall/hang.", stepContext, dut.Name(), dut.Model())
		opts = append(opts, ygnmi.WithUseGet())
	}

	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Errorf("ERROR: [%s] Failed to create ygnmi client for switchover-ready check: %v", stepContext, err)
		return false
	}

	for time.Since(start) < timeout {
		val, err := lookupWithGetFallback(t, dut, c, gnmi.OC().Component(targetSupervisor).SwitchoverReady().State(), &opts, stepContext)
		if err == nil {
			if ready, present := val.Val(); present {
				lastTargetReady = ready
				lastTargetPresent = true
				if ready {
					t.Logf("INFO: [%s] Supervisor %q reported /components/component[name=%s]/state/switchover-ready=true after %.2fm.", stepContext, targetSupervisor, targetSupervisor, time.Since(start).Minutes())
					return true
				}
			}
		}

		time.Sleep(10 * time.Second)
	}

	t.Logf("WARNING: [%s] Vendor Bug / SSO Sync Timeout on %s (%s): /components/component[name=%s]/state/switchover-ready did not transition to true within %v (last value: %v, present: %v). Recording error via t.Errorf to recover DUT without hanging.", stepContext, dut.Name(), dut.Model(), targetSupervisor, timeout, lastTargetReady, lastTargetPresent)
	t.Errorf("[%s] Await(t) on dut(%s) at /components/component[name=%s]/state/switchover-ready timed out after %v: got %v (present=%v), want true", stepContext, dut.Name(), targetSupervisor, timeout, lastTargetReady, lastTargetPresent)
	return false
}

// dialFreshGNOI dials a new gNOI connection to the DUT, bounded by gnoiDialTimeout.
//
// dut.RawAPIs().GNOI(t) returns a client cached from the first call. After a supervisor
// switchover that cached connection can still point at a TCP session to the previous active
// supervisor, so the next RPC on it fails with "Unavailable ... connection reset by peer"
// without reaching the new active supervisor. Dialing a fresh client before each
// SwitchControlProcessor request avoids reusing such a stale connection.
func dialFreshGNOI(t *testing.T, dut *ondatra.DUTDevice, stepContext string) (gnoigo.Clients, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), gnoiDialTimeout)
	defer cancel()
	clients, err := dut.RawAPIs().BindingDUT().DialGNOI(ctx)
	if err != nil {
		return nil, fmt.Errorf("dialing a fresh gNOI client to %s within %v: %w", dut.Name(), gnoiDialTimeout, err)
	}
	t.Logf("INFO: [%s] Dialed a fresh gNOI client to %s (avoids reusing a gNOI connection that may predate a supervisor switchover).", stepContext, dut.Name())
	return clients, nil
}

// testRecoveryValidation implements README "gNOI-3.3.1: Supervisor Switchover and Recovery Validation".
func testRecoveryValidation(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, top gosnappi.Config, controllerCards []string, dutPorts []*ondatra.Port, lagName string, intfsOperStatusUPBeforeSwitch []string) {
	rpStandbyBeforeSwitch, rpActiveBeforeSwitch := findStandbyControllerCard(t, dut, controllerCards)
	t.Logf("INFO: [gNOI-3.3.1] Detected rpStandby: %v, rpActive: %v", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)

	awaitSwitchoverReady(t, dut, rpActiveBeforeSwitch, maxSwitchoverTime, "gNOI-3.3.1 Pre-Switchover Readiness")

	useNameOnly := deviations.GNOISubcomponentPath(dut)
	if useNameOnly {
		t.Logf("WARNING: [gNOI-3.3.1 Step 1] Deviation GNOISubcomponentPath is enabled on %s (%s): sending component name-only path %q in gNOI SwitchControlProcessorRequest.", dut.Name(), dut.Model(), rpStandbyBeforeSwitch)
	} else {
		t.Logf("INFO: [gNOI-3.3.1 Step 1] Using standard OpenConfig subcomponent path for %q in gNOI SwitchControlProcessorRequest.", rpStandbyBeforeSwitch)
	}

	// gNOI-3.3.1 Step 1: Issue gnoi.SwitchControlProcessor to the chassis.
	switchoverRequest := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(rpStandbyBeforeSwitch, useNameOnly),
	}
	t.Logf("INFO: [gNOI-3.3.1 Step 1] Issuing gnoi.SwitchControlProcessor request targeting standby supervisor %q...", rpStandbyBeforeSwitch)
	gnoiClient, err := dialFreshGNOI(t, dut, "gNOI-3.3.1 Step 1")
	if err != nil {
		t.Fatalf("Failed to dial gNOI client for supervisor switchover: %v", err)
	}
	if _, err := gnoiClient.System().SwitchControlProcessor(context.Background(), switchoverRequest); err != nil {
		t.Fatalf("Failed to initiate supervisor switchover: %v", err)
	}

	// gNOI-3.3.1 Step 2: Validate standby RE/SUP transitions to PRIMARY and old active transitions to SECONDARY/STANDBY.
	t.Logf("INFO: [gNOI-3.3.1 Step 2] Validating supervisor role transition: expecting %s=PRIMARY, %s=SECONDARY...", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)
	if err := awaitSupervisorRoles(t, dut, rpStandbyBeforeSwitch, rpActiveBeforeSwitch, maxSwitchoverTime); err != nil {
		t.Fatalf("Failed to verify supervisor roles after switchover: %v", err)
	}

	t.Logf("INFO: [gNOI-3.3.1 Step 2] Validating /components/component/state/oper-status of both controller cards (%s, %s) is ACTIVE...", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)
	gnmi.Await(t, dut, gnmi.OC().Component(rpStandbyBeforeSwitch).OperStatus().State(), maxSwitchoverTime, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)
	gnmi.Await(t, dut, gnmi.OC().Component(rpActiveBeforeSwitch).OperStatus().State(), maxSwitchoverTime, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)

	rpStandbyAfterSwitch, rpActiveAfterSwitch := findStandbyControllerCard(t, dut, controllerCards)
	t.Logf("INFO: [gNOI-3.3.1 Step 2] Found standbyRP after switchover: %v, activeRP: %v", rpStandbyAfterSwitch, rpActiveAfterSwitch)

	if got, want := rpActiveAfterSwitch, rpStandbyBeforeSwitch; got != want {
		t.Errorf("Get rpActiveAfterSwitch: got %v, want %v", got, want)
	}
	if got, want := rpStandbyAfterSwitch, rpActiveBeforeSwitch; got != want {
		t.Errorf("Get rpStandbyAfterSwitch: got %v, want %v", got, want)
	}

	// gNOI-3.3.1 Step 3: Validate LACP session, member port oper-status, and zero traffic loss.
	t.Log("INFO: [gNOI-3.3.1 Step 3] Validating LACP state, member port oper-status, and zero traffic loss post-switchover...")
	verifyLACPState(t, dut, dutPorts, lagName)
	helpers.ValidateOperStatusUPIntfs(t, dut, intfsOperStatusUPBeforeSwitch, 5*time.Minute)
	verifyZeroTrafficLoss(t, ate, top, true)

	// gNOI-3.3.1 Step 4: Validate management plane recovery (gNMI.Set/Get and OpenConfig state telemetry).
	t.Log("INFO: [gNOI-3.3.1 Step 4] Validating management plane recovery via gNMI.Set and gNMI.Get on interface description.")
	origDesc := "LACP Port-Channel bundle for Supervisor Switchover test"
	testDesc := fmt.Sprintf("Updated %s description post-switchover", lagName)
	t.Cleanup(func() {
		gnmi.Update(t, dut, gnmi.OC().Interface(lagName).Description().Config(), origDesc)
	})
	gnmi.Update(t, dut, gnmi.OC().Interface(lagName).Description().Config(), testDesc)
	if got, want := gnmi.Get(t, dut, gnmi.OC().Interface(lagName).Description().State()), testDesc; got != want {
		t.Errorf("Management plane recovery validation failed: got description %q, want %q", got, want)
	} else {
		t.Logf("INFO: [gNOI-3.3.1 Step 4] Successfully verified gNMI.Set and gNMI.Get management plane recovery on %q.", lagName)
	}

	t.Log("INFO: [gNOI-3.3.1 Step 4] Validating /system/state/current-datetime is retrievable post-switchover...")
	currentDatetime := gnmi.Get(t, dut, gnmi.OC().System().CurrentDatetime().State())
	if currentDatetime == "" {
		t.Errorf("System current-datetime is missing/empty post-switchover")
	} else {
		t.Logf("INFO: [gNOI-3.3.1 Step 4] Successfully retrieved system current-datetime: %s", currentDatetime)
	}

	activeRP := gnmi.OC().Component(rpActiveAfterSwitch)
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Fatalf("Failed to create ygnmi client: %v", err)
	}

	var swTime uint64
	var swTimePresent bool
	var lastSwitchoverReason oc.E_PlatformTypes_ComponentRedundantRoleSwitchoverReasonTrigger
	var reasonPresent bool

	var opts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		t.Logf("WARNING: [gNOI-3.3.1 Step 4] Deviation SwitchoverSubscribeUnsupported is enabled on %s (%s): using unary gNMI.Get (ygnmi.WithUseGet()) polling to query LastSwitchoverTime and LastSwitchoverReason.", dut.Name(), dut.Model())
		opts = append(opts, ygnmi.WithUseGet())
	}
	t.Logf("INFO: [gNOI-3.3.1 Step 4] Waiting for /components/component[name=%s]/state/last-switchover-time and last-switchover-reason to populate...", rpActiveAfterSwitch)
	start := time.Now()
	for time.Since(start) < 3*time.Minute {
		timeVal, timeErr := lookupWithGetFallback(t, dut, c, activeRP.LastSwitchoverTime().State(), &opts, "gNOI-3.3.1 Step 4")
		reasonVal, reasonErr := lookupWithGetFallback(t, dut, c, activeRP.LastSwitchoverReason().State(), &opts, "gNOI-3.3.1 Step 4")

		if timeErr == nil && !swTimePresent {
			if st, present := timeVal.Val(); present {
				swTime = st
				swTimePresent = true
			}
		}
		if reasonErr == nil && !reasonPresent {
			if rsn, present := reasonVal.Val(); present {
				lastSwitchoverReason = rsn.GetTrigger()
				reasonPresent = true
			}
		}
		if swTimePresent && reasonPresent {
			break
		}
		time.Sleep(5 * time.Second)
	}

	if !swTimePresent {
		t.Logf("WARNING: [gNOI-3.3.1 Step 4] /components/component[name=%s]/state/last-switchover-time was not populated within 3m.", rpActiveAfterSwitch)
		t.Errorf("activeRP.LastSwitchoverTime().Watch(t).IsPresent(): got %v, want %v", false, true)
	} else {
		t.Logf("INFO: [gNOI-3.3.1 Step 4] Found activeRP.LastSwitchoverTime(): %v", swTime)
	}

	if !reasonPresent {
		t.Logf("WARNING: [gNOI-3.3.1 Step 4] /components/component[name=%s]/state/last-switchover-reason was not populated within 3m.", rpActiveAfterSwitch)
		t.Errorf("activeRP.LastSwitchoverReason().Lookup(t).IsPresent(): got %v, want %v", false, true)
	} else {
		t.Logf("INFO: [gNOI-3.3.1 Step 4] Found lastSwitchoverReason trigger on %q: %v", rpActiveAfterSwitch, lastSwitchoverReason.String())
		wantReason := oc.PlatformTypes_ComponentRedundantRoleSwitchoverReasonTrigger_USER_INITIATED
		if deviations.GNOISwitchoverReasonMissingUserInitiated(dut) {
			wantReason = oc.PlatformTypes_ComponentRedundantRoleSwitchoverReasonTrigger_SYSTEM_INITIATED
		}
		if got, want := lastSwitchoverReason, wantReason; got != want {
			t.Errorf("lastSwitchoverReason.GetTrigger(): got %v, want %v", got, want)
		} else {
			t.Logf("INFO: [gNOI-3.3.1 Step 4] Verified lastSwitchoverReason.GetTrigger() == %v.", want)
		}
	}
}

// testBackToBackSwitchover implements README "gNOI-3.3.2: Back-to-Back Switchover (Negative Case)".
func testBackToBackSwitchover(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, top gosnappi.Config, controllerCards []string) {
	rpStandbyBeforeSwitch, rpActiveBeforeSwitch := findStandbyControllerCard(t, dut, controllerCards)
	t.Logf("INFO: [gNOI-3.3.2] Detected rpStandby for BackToBack: %v, rpActive: %v", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)

	ready := awaitSwitchoverReady(t, dut, rpActiveBeforeSwitch, maxSwitchoverTime, "gNOI-3.3.2 Pre-Switchover Readiness")
	if !ready {
		t.Logf("WARNING: [gNOI-3.3.2] Active supervisor %q did not report switchover-ready=true within %v after previous switchover. Proceeding to attempt gNOI-3.3.2 Step 1 SwitchControlProcessor with graceful error handling so the test does not hang.", rpActiveBeforeSwitch, maxSwitchoverTime)
	}

	useNameOnly := deviations.GNOISubcomponentPath(dut)
	if useNameOnly {
		t.Logf("WARNING: [gNOI-3.3.2 Step 1] Deviation GNOISubcomponentPath is enabled on %s (%s): using component name-only path in SwitchControlProcessorRequest.", dut.Name(), dut.Model())
	}

	// gNOI-3.3.2 Step 1: Trigger an SSO via gnoi.SwitchControlProcessor.
	firstRequest := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(rpStandbyBeforeSwitch, useNameOnly),
	}
	t.Logf("INFO: [gNOI-3.3.2 Step 1] Issuing first SwitchControlProcessor request targeting standby %q...", rpStandbyBeforeSwitch)
	firstClient, err := dialFreshGNOI(t, dut, "gNOI-3.3.2 Step 1")
	if err == nil {
		_, err = firstClient.System().SwitchControlProcessor(context.Background(), firstRequest)
	}
	if err != nil {
		t.Logf("WARNING: [gNOI-3.3.2 Step 1] First SwitchControlProcessor request to %q failed (err: %v). Recording error via t.Errorf and verifying traffic/DUT stability instead of crashing via t.Fatalf.", rpStandbyBeforeSwitch, err)
		t.Errorf("Failed to initiate first supervisor switchover in BackToBackSwitchover: %v", err)
		verifyZeroTrafficLoss(t, ate, top, true)
		return
	}

	safeClient, _ := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	var safeOpts []ygnmi.Option
	if deviations.SwitchoverSubscribeUnsupported(dut) {
		t.Logf("WARNING: [gNOI-3.3.2 Step 2] Deviation SwitchoverSubscribeUnsupported is enabled on %s (%s): using unary gNMI.Get (ygnmi.WithUseGet()) for immediate post-switchover readiness check.", dut.Name(), dut.Model())
		safeOpts = append(safeOpts, ygnmi.WithUseGet())
	}

	unreadyConfirmed := false
	for start := time.Now(); time.Since(start) < 1*time.Minute; time.Sleep(500 * time.Millisecond) {
		val, lookupErr := lookupWithGetFallback(t, dut, safeClient, gnmi.OC().Component(rpActiveBeforeSwitch).SwitchoverReady().State(), &safeOpts, "gNOI-3.3.2 Step 2")
		if lookupErr != nil {
			t.Logf("INFO: [gNOI-3.3.2 Step 2] Telemetry transient as expected (%v) after %v; supervisor %q is transitioning/unready.", lookupErr, time.Since(start), rpActiveBeforeSwitch)
			unreadyConfirmed = true
			break
		}
		if ready, present := val.Val(); !present || !ready {
			t.Logf("INFO: [gNOI-3.3.2 Step 2] Supervisor %q is correctly UNREADY (switchover-ready=%v, present=%v) after %v.", rpActiveBeforeSwitch, ready, present, time.Since(start))
			unreadyConfirmed = true
			break
		}
	}
	if !unreadyConfirmed {
		t.Logf("WARNING: [gNOI-3.3.2 Step 2] Supervisor %q continued reporting switchover-ready=true for 1m after switchover request.", rpActiveBeforeSwitch)
	}

	// gNOI-3.3.2 Step 2: Immediately issue a second gnoi.SwitchControlProcessor request while the new standby is unready.
	secondRequest := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(rpActiveBeforeSwitch, useNameOnly),
	}
	t.Logf("INFO: [gNOI-3.3.2 Step 2] Immediately sending second SwitchControlProcessor request targeting unready supervisor: %v", secondRequest)
	secondClient, dialErr := dialFreshGNOI(t, dut, "gNOI-3.3.2 Step 2")
	if dialErr != nil {
		// Without a gNOI client the back-to-back request was never sent, so don't treat this as
		// the DUT rejecting it; record the failure and still verify the post-switchover state below.
		t.Errorf("[gNOI-3.3.2 Step 2] Failed to send back-to-back SwitchControlProcessor request: %v", dialErr)
	} else {
		_, err = secondClient.System().SwitchControlProcessor(context.Background(), secondRequest)

		// gNOI-3.3.2 Step 3: Validate the system gracefully rejects the second request, active supervisor maintains control, and zero traffic loss occurs.
		if err == nil {
			t.Logf("WARNING: [gNOI-3.3.2 Step 3] [Vendor Bug] Back-to-back SwitchControlProcessor request unexpectedly succeeded while new standby %q was unready; expected rejection.", rpActiveBeforeSwitch)
			t.Errorf("Back-to-back switchover request unexpectedly succeeded while new standby was unready; expected rejection. This is a vendor bug and must be fixed.")

			// Check what the accepted request actually did before waiting on recovery: either a
			// second switchover restored the original roles, or the request was a no-op and the
			// first switchover's roles held.
			t.Logf("INFO: [gNOI-3.3.2 Step 3] Checking whether the accepted request triggered a second switchover: waiting up to %v for supervisor roles to stay unchanged for %v...", maxSwitchoverTime, roleSettleTime)
			outcome, lastRoles := awaitStableRoleOutcome(t, dut, rpStandbyBeforeSwitch, rpActiveBeforeSwitch, roleSettleTime, maxSwitchoverTime)
			switch outcome {
			case roleOutcomeReverted:
				t.Logf("WARNING: [gNOI-3.3.2 Step 3] Double switchover occurred: original roles restored (%s).", lastRoles)
				awaitSwitchoverReady(t, dut, rpActiveBeforeSwitch, maxSwitchoverTime, "gNOI-3.3.2 Double-Switchover Recovery")
			case roleOutcomeUnchanged:
				t.Logf("WARNING: [gNOI-3.3.2 Step 3] Accepted back-to-back request was a no-op: roles stayed %s=PRIMARY, %s=SECONDARY for %v (%s). Skipping the double-switchover recovery wait.", rpStandbyBeforeSwitch, rpActiveBeforeSwitch, roleSettleTime, lastRoles)
				awaitSwitchoverReady(t, dut, rpStandbyBeforeSwitch, maxSwitchoverTime, "gNOI-3.3.2 Post-Switchover Stabilization")
			default:
				t.Logf("WARNING: [gNOI-3.3.2 Step 3] Supervisor roles did not stay unchanged for %v within %v after the accepted back-to-back request (last: %s).", roleSettleTime, maxSwitchoverTime, lastRoles)
			}
			verifyZeroTrafficLoss(t, ate, top, true)
			return
		}
		t.Logf("INFO: [gNOI-3.3.2 Step 3] Back-to-back switchover request safely and correctly rejected with err: %v", err)
	}

	t.Logf("INFO: [gNOI-3.3.2 Step 3] Verifying new active supervisor %q maintains PRIMARY role and %q reaches SECONDARY role...", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)
	if err := awaitSupervisorRoles(t, dut, rpStandbyBeforeSwitch, rpActiveBeforeSwitch, maxSwitchoverTime); err != nil {
		t.Logf("WARNING: [gNOI-3.3.2 Step 3] Failed to verify supervisor roles after rejected back-to-back request (err: %v). Recording error via t.Errorf and continuing.", err)
		t.Errorf("Failed to verify supervisor roles after rejected back-to-back request: %v", err)
	}

	awaitSwitchoverReady(t, dut, rpStandbyBeforeSwitch, maxSwitchoverTime, "gNOI-3.3.2 Post-Switchover Stabilization")
	verifyZeroTrafficLoss(t, ate, top, true)
}

// testPowerDisabledStandby implements README "gNOI-3.3.3: Switchover with Power-Disabled Standby (Negative Case)".
func testPowerDisabledStandby(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, top gosnappi.Config, controllerCards []string) {
	rpStandbyBeforeSwitch, rpActiveBeforeSwitch := findStandbyControllerCard(t, dut, controllerCards)
	t.Logf("INFO: [gNOI-3.3.3] Detected rpStandby for PowerDisabledStandby: %v, rpActive: %v", rpStandbyBeforeSwitch, rpActiveBeforeSwitch)

	t.Cleanup(func() {
		t.Logf("INFO: [gNOI-3.3.3 Cleanup] Re-enabling power on standby supervisor %s to restore chassis redundancy...", rpStandbyBeforeSwitch)
		if err := restoreControllerCardPower(t, dut, rpStandbyBeforeSwitch); err != nil {
			t.Errorf("[gNOI-3.3.3 Cleanup] %v. Supervisor %s may still be powered off: DUT %s has lost supervisor redundancy and needs manual recovery (power on %s and verify it returns as SECONDARY).", err, rpStandbyBeforeSwitch, dut.Name(), rpStandbyBeforeSwitch)
			// Still record the current supervisor roles for debugging, with a short timeout since
			// the standby is not expected to recover on its own.
			if err := awaitSupervisorRoles(t, dut, rpActiveBeforeSwitch, rpStandbyBeforeSwitch, roleSettleTime); err != nil {
				t.Logf("WARNING: [gNOI-3.3.3 Cleanup] Supervisor roles after failed power-on: %v", err)
			}
			return
		}
		if err := awaitSupervisorRoles(t, dut, rpActiveBeforeSwitch, rpStandbyBeforeSwitch, maxSwitchoverTime); err != nil {
			t.Errorf("[gNOI-3.3.3 Cleanup] Failed to verify supervisor roles (%s=PRIMARY, %s=SECONDARY) after re-enabling power: %v", rpActiveBeforeSwitch, rpStandbyBeforeSwitch, err)
		}
	})

	// gNOI-3.3.3 Step 1: Disable the standby supervisor.
	t.Logf("INFO: [gNOI-3.3.3 Step 1] Disabling power on standby supervisor %q (POWER_DISABLED)...", rpStandbyBeforeSwitch)
	setControllerCardPowerState(t, dut, rpStandbyBeforeSwitch, oc.Platform_ComponentPowerType_POWER_DISABLED, 8*time.Minute)

	useNameOnly := deviations.GNOISubcomponentPath(dut)
	if useNameOnly {
		t.Logf("WARNING: [gNOI-3.3.3 Step 2] Deviation GNOISubcomponentPath is enabled on %s (%s): using component name-only path in SwitchControlProcessorRequest.", dut.Name(), dut.Model())
	}

	// gNOI-3.3.3 Step 2: Attempt to trigger an SSO via gnoi.SwitchControlProcessor.
	switchoverRequest := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(rpStandbyBeforeSwitch, useNameOnly),
	}
	t.Logf("INFO: [gNOI-3.3.3 Step 2] Attempting SwitchControlProcessor request targeting power-disabled standby: %v", switchoverRequest)
	gnoiClient, err := dialFreshGNOI(t, dut, "gNOI-3.3.3 Step 2")
	if err != nil {
		t.Fatalf("Failed to dial gNOI client for SwitchControlProcessor request to power-disabled standby: %v", err)
	}

	// gNOI-3.3.3 Step 3: Verify the switchover request is rejected.
	_, err = gnoiClient.System().SwitchControlProcessor(context.Background(), switchoverRequest)
	if err == nil {
		t.Logf("WARNING: [gNOI-3.3.3 Step 3] [Vendor Bug] SwitchControlProcessor request to power-disabled standby %q unexpectedly succeeded; expected rejection.", rpStandbyBeforeSwitch)
		t.Errorf("SwitchControlProcessor request to power-disabled standby unexpectedly succeeded; expected rejection")
	} else {
		t.Logf("INFO: [gNOI-3.3.3 Step 3] SwitchControlProcessor request to power-disabled standby correctly rejected with err: %v", err)
	}

	// gNOI-3.3.3 Step 4: Verify the current active supervisor safely maintains control and there is zero traffic loss.
	t.Logf("INFO: [gNOI-3.3.3 Step 4] Verifying the current active supervisor %q maintained its PRIMARY role...", rpActiveBeforeSwitch)
	gnmi.Await(t, dut, gnmi.OC().Component(rpActiveBeforeSwitch).RedundantRole().State(), maxSwitchoverTime, oc.Platform_ComponentRedundantRole_PRIMARY)

	verifyZeroTrafficLoss(t, ate, top, false)
}
