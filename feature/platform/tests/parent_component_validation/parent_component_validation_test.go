// Copyright 2025 Google LLC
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

// Package parent_component_validation_test implements PLT-1.2: Parent
// component validation test. See README.md in this directory.
//
//   - TestInterfaceParentComponent implements PLT-1.2.1.
//   - TestPortParentTelemetry implements PLT-1.2.2 to PLT-1.2.5, which build on
//     each other and share the baseline and the PLT-1.2 subscription.
package parent_component_validation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gnoi"
	"github.com/openconfig/featureprofiles/internal/telemetry/onchange"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func checkParentComponent(t *testing.T, dut *ondatra.DUTDevice, entity string) string {
	parent := gnmi.Lookup(t, dut, gnmi.OC().Component(entity).Parent().State())
	val, present := parent.Val()

	if !present {
		t.Errorf("Parent component NOT found for entify: %s", entity)
	}
	gotV := gnmi.Lookup(t, dut, gnmi.OC().Component(val).Name().State())
	got, present := gotV.Val()

	if present {
		t.Logf("Found parent component %s for entity %s", got, entity)
	}
	return got
}

// TestInterfaceParentComponent tests that the parent component of any given interface is a Switch Chip.
//
// PLT-1.2.1 - Validate parent component of an interface. The regular
// expression below (unchanged from the original test) accepts the switch chip
// component names reported by the platforms this test runs on. The README's
// post-reboot re-validation of DUT port1 and DUT port2 is performed by the
// bound port chain check in PLT-1.2.5 (TestPortParentTelemetry).
func TestInterfaceParentComponent(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	parentComponentRegex := regexp.MustCompile("^(SwitchChip(?:[0-9]+|[0-9]/[0-9])?|NPU[0-9]|[0-9]/(?:[0-9]|RP[0-9])/CPU[0-9]-NPU[0-9]|FPC[0-9]+:PIC[0-9]:NPU[0-9]+|CHASSIS0:FPC[0-9]+:PIC[0-9]:NPU[0-9]+)$")
	cases := []struct {
		desc string
		port string
	}{
		{
			desc: "Port1",
			port: "port1",
		},
		{
			desc: "Port2",
			port: "port2",
		},
	}

	for _, tc := range cases {
		// PLT-1.2.1: Validate that the correct parent component (switch chip) is
		// reported for DUT port1 and DUT port2.
		t.Run(tc.desc, func(t *testing.T) {
			dp := dut.Port(t, tc.port)
			hardwarePortName := gnmi.Lookup(t, dut, gnmi.OC().Interface(dp.Name()).HardwarePort().State())
			hVal, present := hardwarePortName.Val()
			if !present {
				t.Errorf("Hardware port NOT found for interface: %s", dp.Name())
			}
			parent := checkParentComponent(t, dut, hVal)
			t.Logf("Interface %s parent is %s", dp.Name(), parent)
			if !parentComponentRegex.MatchString(parent) {
				t.Errorf("Interface %s parent %q did not match pattern %s", dp.Name(), parent, parentComponentRegex.String())
			}
		})
	}
	// PLT-1.2.1: The README's "Reboot the DUT ... Re-validate" steps are covered
	// by PLT-1.2.5 in TestPortParentTelemetry.
	t.Log("PLT-1.2.1: post-reboot re-validation of DUT port1 and DUT port2 is performed in PLT-1.2.5")
}

// Timeouts for PLT-1.2.2 to PLT-1.2.5, as defined in the README steps.
const (
	// syncTimeout is the maximum wait for a sync_response (PLT-1.2.2 Step 3,
	// PLT-1.2.5 Step 3).
	syncTimeout = 5 * time.Minute
	// stateChangeTimeout is the maximum wait for an interface or transceiver
	// state change (PLT-1.2.3).
	stateChangeTimeout = 2 * time.Minute
	// rebootTimeout is the maximum wait for the DUT to accept gNMI requests
	// and report a newer /system/state/boot-time after the reboot RPC
	// (PLT-1.2.5 Step 2). It allows for modular chassis.
	rebootTimeout = 30 * time.Minute
	// telemetryWindow is the maximum time, from sending the post-reboot
	// SubscribeRequest, to receive the PORT telemetry (PLT-1.2.5 Step 3).
	telemetryWindow = 15 * time.Minute
	// recoveryTimeout is the residual controller card recovery wait (PLT-1.2.5
	// Cleanup).
	recoveryTimeout = 5 * time.Minute
	// rebootWatchRetry is the retry interval used while the gNMI server may be
	// unreachable during the chassis reboot.
	rebootWatchRetry = 30 * time.Second
	// rpcTimeout bounds each gNOI Reboot RPC.
	rpcTimeout = 2 * time.Minute

	// invalidComponent is the non-existent subcomponent used in PLT-1.2.4.
	invalidComponent = "PLT-1.2.4-NONEXISTENT-COMPONENT"
)

// subscriptionPaths are the ON_CHANGE paths of the PLT-1.2 subscription
// (PLT-1.2.2 Step 3) and of the post-reboot subscription (PLT-1.2.5 Step 3).
var subscriptionPaths = []*gpb.Path{
	onchange.MustPath("/components/component[name=*]/state/type"),
	onchange.MustPath("/components/component[name=*]/state/parent"),
	onchange.MustPath("/components/component[name=*]/state/oper-status"),
	onchange.MustPath("/components/component[name=*]/state/redundant-role"),
	onchange.MustPath("/components/component[name=*]/integrated-circuit/state/node-id"),
	onchange.MustPath("/interfaces/interface[name=*]/state/hardware-port"),
	onchange.MustPath("/interfaces/interface[name=*]/state/oper-status"),
}

// boundPortBaseline is the PLT-1.2.2 Step 1 baseline of DUT port1 or DUT port2.
type boundPortBaseline struct {
	intf      string // Interface name resolved from the testbed binding.
	port      string // /interfaces/interface/state/hardware-port
	ic        string // /components/component/state/parent of port
	nodeID    uint64 // /components/component/integrated-circuit/state/node-id of ic
	hasNodeID bool
	adminUp   bool // /interfaces/interface/state/admin-status was UP
	operUp    bool // /interfaces/interface/state/oper-status was UP
}

// cardBaseline is the PLT-1.2.2 Step 1 baseline of one CONTROLLER_CARD.
type cardBaseline struct {
	role            oc.E_Platform_ComponentRedundantRole
	active          bool // oper-status was ACTIVE.
	switchoverReady bool // switchover-ready was true.
	// rebootTime is /components/component/state/boot-time, or the deprecated
	// last-reboot-time if boot-time is not reported (useBootTime false).
	rebootTime  uint64
	useBootTime bool
	hasReboot   bool
}

// portParentState carries the PLT-1.2.2 baseline and the PLT-1.2 subscription
// through PLT-1.2.3 to PLT-1.2.5, which build on each other (see README).
type portParentState struct {
	comps       []*oc.Component         // All components from PLT-1.2.2 Step 1.
	portParents map[string]string       // Baseline PORT list: PORT -> parent.
	parentKeys  map[string]string       // PORT -> full path of its state/parent leaf.
	bound       []boundPortBaseline     // DUT port1 and DUT port2.
	cards       map[string]cardBaseline // CONTROLLER_CARD baseline.
	bootTime    uint64                  // /system/state/boot-time
	// xcvr is the transceiver of DUT port1 ("" if none), and xcvrEnabled its
	// /components/component/transceiver/state/enabled if hasXcvrEnabled.
	xcvr           string
	xcvrEnabled    bool
	hasXcvrEnabled bool
	yc             *ygnmi.Client       // For gNMI calls whose errors are not fatal.
	sub            *onchange.Collector // PLT-1.2 subscription.
	synced         bool                // The PLT-1.2 subscription reached sync_response.
	post           *onchange.Collector // Post-reboot subscription.
}

// Enumeration values compared with leaves received on the ON_CHANGE
// subscriptions, taken from the ygot-generated constants.
var (
	operStatusUp   = oc.Interface_OperStatus_UP.String()
	operStatusDown = oc.Interface_OperStatus_DOWN.String()
	compActive     = oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE.String()
	rolePrimary    = oc.Platform_ComponentRedundantRole_PRIMARY.String()
	roleSecondary  = oc.Platform_ComponentRedundantRole_SECONDARY.String()
)

// componentLeaf returns the full path string of a leaf of component name, as
// produced by onchange.FullPath.
func componentLeaf(name string, leaf ...string) string {
	elems := []*gpb.PathElem{onchange.E("components"), onchange.E("component", "name", name)}
	for _, l := range leaf {
		elems = append(elems, onchange.E(l))
	}
	return onchange.Key(elems...)
}

// interfaceLeaf returns the full path string of a state leaf of interface name.
func interfaceLeaf(name, leaf string) string {
	return onchange.Key(onchange.E("interfaces"), onchange.E("interface", "name", name), onchange.E("state"), onchange.E(leaf))
}

// leafString returns the string value of tv, decoding JSON encoded values.
func leafString(tv *gpb.TypedValue) (string, bool) {
	switch v := tv.GetValue().(type) {
	case *gpb.TypedValue_StringVal:
		return v.StringVal, true
	case *gpb.TypedValue_JsonIetfVal:
		var s string
		if err := json.Unmarshal(v.JsonIetfVal, &s); err == nil {
			return s, true
		}
	case *gpb.TypedValue_JsonVal:
		var s string
		if err := json.Unmarshal(v.JsonVal, &s); err == nil {
			return s, true
		}
	}
	return "", false
}

// leafEnum returns the value of an enumeration or identityref leaf without
// its optional YANG module prefix, for example "ACTIVE" for
// "openconfig-platform-types:ACTIVE".
func leafEnum(tv *gpb.TypedValue) (string, bool) {
	s, ok := leafString(tv)
	if !ok {
		return "", false
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		s = s[i+1:]
	}
	return s, true
}

// leafUint returns the value of a uint64 leaf.
func leafUint(tv *gpb.TypedValue) (uint64, bool) {
	switch v := tv.GetValue().(type) {
	case *gpb.TypedValue_UintVal:
		return v.UintVal, true
	case *gpb.TypedValue_IntVal:
		return uint64(v.IntVal), v.IntVal >= 0
	case *gpb.TypedValue_JsonIetfVal:
		// JSON_IETF encodes uint64 as a string, but accept a number too.
		var u uint64
		if err := json.Unmarshal(v.JsonIetfVal, &u); err == nil {
			return u, true
		}
	case *gpb.TypedValue_JsonVal:
		var u uint64
		if err := json.Unmarshal(v.JsonVal, &u); err == nil {
			return u, true
		}
	}
	if s, ok := leafString(tv); ok {
		u, err := strconv.ParseUint(s, 10, 64)
		return u, err == nil
	}
	return 0, false
}

// missingPortParents returns the sorted baseline PORT components that have no
// /components/component/state/parent value in values. parentKeys maps each
// baseline PORT to the full path of its parent leaf.
func missingPortParents(values map[string]*gpb.TypedValue, parentKeys map[string]string) []string {
	var missing []string
	for port, key := range parentKeys {
		if _, ok := leafString(values[key]); !ok {
			missing = append(missing, port)
		}
	}
	slices.Sort(missing)
	return missing
}

// portParentCheckErrors implements the README "PORT parent check": for every
// PORT component in the baseline PORT list, every received
// /components/component/state/parent value equals the baseline value, and no
// delete is received for that leaf or for one of its ancestors. history
// returns every value received for a full path. Missing values are not
// reported here.
func portParentCheckErrors(history func(key string) []*gpb.TypedValue, deletes []string, st *portParentState) []string {
	var errs []string
	for port, want := range st.portParents {
		key := st.parentKeys[port]
		for _, v := range history(key) {
			if got, ok := leafString(v); ok && got != want {
				errs = append(errs, fmt.Sprintf("PORT %s parent = %q, want baseline %q", port, got, want))
			}
		}
		for _, d := range deletes {
			if onchange.DeleteCovers(d, key) {
				errs = append(errs, fmt.Sprintf("PORT %s parent was deleted by a delete of %s", port, d))
			}
		}
	}
	slices.Sort(errs)
	return slices.Compact(errs)
}

// boundPortChainErrors implements the README "bound port chain check" for DUT
// port1 and DUT port2 against values. Missing leaves are reported as errors.
func boundPortChainErrors(values map[string]*gpb.TypedValue, bound []boundPortBaseline) []string {
	var errs []string
	for _, b := range bound {
		if got, ok := leafString(values[interfaceLeaf(b.intf, "hardware-port")]); !ok || got != b.port {
			errs = append(errs, fmt.Sprintf("interface %s hardware-port = %q (received %v), want %q", b.intf, got, ok, b.port))
		}
		if got, ok := leafString(values[componentLeaf(b.port, "state", "parent")]); !ok || got != b.ic {
			errs = append(errs, fmt.Sprintf("PORT %s parent = %q (received %v), want %q", b.port, got, ok, b.ic))
		}
		if b.hasNodeID {
			if got, ok := leafUint(values[componentLeaf(b.ic, "integrated-circuit", "state", "node-id")]); !ok || got != b.nodeID {
				errs = append(errs, fmt.Sprintf("INTEGRATED_CIRCUIT %s node-id = %d (received %v), want %d", b.ic, got, ok, b.nodeID))
			}
		}
		if b.operUp {
			if got, ok := leafEnum(values[interfaceLeaf(b.intf, "oper-status")]); !ok || got != operStatusUp {
				errs = append(errs, fmt.Sprintf("interface %s oper-status = %q (received %v), want UP", b.intf, got, ok))
			}
		}
	}
	return errs
}

// cardRecovery is the controller card state checked by PLT-1.2.5 Cleanup.
type cardRecovery struct {
	notActive              []string // Baseline-ACTIVE cards not reporting ACTIVE.
	primaries, secondaries int      // Cards reporting redundant-role PRIMARY / SECONDARY.
}

// ok reports whether every baseline-ACTIVE card is ACTIVE and the
// redundant-role counts are as required by rolesOK.
func (r cardRecovery) ok(cards map[string]cardBaseline) bool {
	return len(r.notActive) == 0 && rolesOK(r.primaries, r.secondaries, cards)
}

func (r cardRecovery) String() string {
	return fmt.Sprintf("not ACTIVE: %v, PRIMARY count: %d, SECONDARY count: %d", r.notActive, r.primaries, r.secondaries)
}

// cardRecoveryFromValues returns the controller card state in values, which
// holds leaves received on an ON_CHANGE subscription.
func cardRecoveryFromValues(values map[string]*gpb.TypedValue, cards map[string]cardBaseline) cardRecovery {
	var r cardRecovery
	for _, name := range slices.Sorted(maps.Keys(cards)) {
		if s, ok := leafEnum(values[componentLeaf(name, "state", "oper-status")]); cards[name].active && (!ok || s != compActive) {
			r.notActive = append(r.notActive, name)
		}
		switch role, _ := leafEnum(values[componentLeaf(name, "state", "redundant-role")]); role {
		case rolePrimary:
			r.primaries++
		case roleSecondary:
			r.secondaries++
		}
	}
	return r
}

// cardsRecovered reports whether every CONTROLLER_CARD that was ACTIVE in the
// baseline reports oper-status ACTIVE and the redundant-role counts are as
// required by rolesOK, in values (PLT-1.2.5 Cleanup). It is true for a device
// without CONTROLLER_CARD components.
func cardsRecovered(values map[string]*gpb.TypedValue, cards map[string]cardBaseline) bool {
	return cardRecoveryFromValues(values, cards).ok(cards)
}

// rolesOK reports whether primaries and secondaries, the number of
// CONTROLLER_CARD components currently reporting redundant-role PRIMARY and
// SECONDARY, are acceptable: exactly one of each role that existed in the
// baseline. Roles absent from the baseline are not checked.
func rolesOK(primaries, secondaries int, cards map[string]cardBaseline) bool {
	hadPrimary, hadSecondary := false, false
	for _, c := range cards {
		switch c.role {
		case oc.Platform_ComponentRedundantRole_PRIMARY:
			hadPrimary = true
		case oc.Platform_ComponentRedundantRole_SECONDARY:
			hadSecondary = true
		}
	}
	return (!hadPrimary || primaries == 1) && (!hadSecondary || secondaries == 1)
}

// reportErrors reports each error in errs with t.Errorf, prefixed by step.
func reportErrors(t *testing.T, step string, errs []string) {
	t.Helper()
	for _, e := range errs {
		t.Errorf("%s: %s", step, e)
	}
}

// warnDropped logs a warning, prefixed by step, if c received updates or
// deletes whose path could not be parsed and were therefore not recorded.
func warnDropped(t *testing.T, step string, c *onchange.Collector) {
	t.Helper()
	if n := c.Dropped(); n > 0 {
		t.Logf("%s: WARNING: %d updates or deletes with an unparsable path were not recorded", step, n)
	}
}

// enabledToggle disables one config/enabled leaf with a gNMI Set and restores
// that leaf to its baseline configuration (PLT-1.2.3 Steps 1 and 2, Cleanup).
type enabledToggle struct {
	t    *testing.T
	step string
	what string // For example "interface et-0/0/0".
	// set applies an enabled value with a gNMI Set UPDATE and fails the test
	// (runtime.Goexit) if the Set fails.
	set func(enabled bool)
	cfg ygnmi.ConfigQuery[bool] // The config/enabled leaf.
	yc  *ygnmi.Client
	// confirmEnabled waits until the device reports the leaf enabled again,
	// or is nil if there is nothing to wait on.
	confirmEnabled func() bool
	// The baseline configuration of the leaf: known reports whether it could
	// be read, configured whether it was set, and value its value.
	known, configured, value bool
	disabled                 bool // A Set to false succeeded and was not restored.
}

// newEnabledToggle records the baseline configuration of cfg and registers a
// t.Cleanup handler that restores it if the subtest ends while disabled.
func newEnabledToggle(t *testing.T, step, what string, yc *ygnmi.Client, cfg ygnmi.ConfigQuery[bool], set func(bool), confirmEnabled func() bool) *enabledToggle {
	t.Helper()
	e := &enabledToggle{t: t, step: step, what: what, set: set, cfg: cfg, yc: yc, confirmEnabled: confirmEnabled}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	v, err := ygnmi.Lookup(ctx, yc, cfg)
	cancel()
	if err != nil {
		t.Logf("%s: %s config/enabled baseline could not be read (%v); it is restored to true", step, what, err)
	} else {
		e.known = true
		e.value, e.configured = v.Val()
		t.Logf("%s: %s config/enabled baseline: configured %v, value %v", step, what, e.configured, e.value)
	}
	t.Cleanup(func() {
		if e.disabled {
			t.Logf("PLT-1.2.3 Cleanup: %s was left disabled; restoring its baseline configuration", what)
			e.restore()
		}
	})
	return e
}

// disable sets the leaf to false.
func (e *enabledToggle) disable() {
	e.t.Helper()
	e.set(false)
	e.disabled = true // Reached only after a successful Set.
}

// restore returns the leaf to its baseline configuration: its baseline value
// if it was configured, otherwise it deletes the leaf so that the YANG default
// (true) applies. If the delete fails or the device does not report the leaf
// enabled again, enabled is set to true instead.
func (e *enabledToggle) restore() {
	t := e.t
	t.Helper()
	switch {
	case e.known && e.configured:
		e.set(e.value)
	case e.known:
		t.Logf("%s: deleting %s config/enabled, which was not configured in the baseline", e.step, e.what)
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		_, err := ygnmi.Delete(ctx, e.yc, e.cfg)
		cancel()
		switch {
		case err != nil:
			t.Logf("%s: WARNING: deleting %s config/enabled failed (%v); setting enabled=true instead", e.step, e.what, err)
			e.set(true)
		case e.confirmEnabled != nil && !e.confirmEnabled():
			t.Logf("%s: WARNING: %s was not reported enabled after the delete; setting enabled=true instead", e.step, e.what)
			e.set(true)
		}
	default:
		e.set(true)
	}
	e.disabled = false
}

// TestPortParentTelemetry implements PLT-1.2.2 to PLT-1.2.5. The subtests run
// in order and share the PLT-1.2.2 baseline and the PLT-1.2 subscription.
func TestPortParentTelemetry(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	st := &portParentState{}
	t.Cleanup(func() {
		if st.sub != nil {
			st.sub.Close()
		}
		if st.post != nil {
			st.post.Close()
		}
	})

	t.Run("PLT-1.2.2 - Validate ON_CHANGE PORT parent telemetry in steady state", func(t *testing.T) {
		testSteadyState(t, dut, st)
	})
	t.Run("PLT-1.2.3 - Validate PORT parent is preserved across interface and transceiver state changes", func(t *testing.T) {
		requireSubscription(t, st, "PLT-1.2.3")
		testStateChanges(t, dut, st)
	})
	t.Run("PLT-1.2.4 - Validate that a reboot request for a non-existent component is rejected", func(t *testing.T) {
		requireSubscription(t, st, "PLT-1.2.4")
		testInvalidReboot(t, dut, st)
	})
	t.Run("PLT-1.2.5 - Validate ON_CHANGE PORT parent telemetry after a full chassis reboot", func(t *testing.T) {
		requireSubscription(t, st, "PLT-1.2.5")
		testChassisReboot(t, dut, st)
	})
}

// requireSubscription fails t, a subtest named by step, if PLT-1.2.2 did not
// record the baseline and receive the sync_response of the PLT-1.2
// subscription, which PLT-1.2.3 to PLT-1.2.5 build on.
func requireSubscription(t *testing.T, st *portParentState, step string) {
	t.Helper()
	if st.sub == nil || !st.synced || len(st.portParents) == 0 {
		t.Fatalf("%s: not run: PLT-1.2.2 did not record the baseline and synchronize the PLT-1.2 subscription", step)
	}
}

// testSteadyState implements PLT-1.2.2.
func testSteadyState(t *testing.T, dut *ondatra.DUTDevice, st *portParentState) {
	// PLT-1.2.2 Step 1: Record the baseline using one wildcard gNMI Get on
	// /components/component/state and one on /interfaces/interface/state.
	t.Log("PLT-1.2.2 Step 1: Record the baseline")
	st.comps = gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State())
	intfs := gnmi.GetAll(t, dut, gnmi.OC().InterfaceAny().State())
	byName := map[string]*oc.Component{}
	for _, c := range st.comps {
		byName[c.GetName()] = c
	}

	// Baseline PORT list: every PORT component with a non-empty parent.
	st.portParents = components.PortParents(st.comps)
	if len(st.portParents) == 0 {
		t.Fatal("PLT-1.2.2 Step 1: the baseline PORT list is empty")
	}
	t.Logf("PLT-1.2.2 Step 1: baseline PORT list has %d PORT components", len(st.portParents))
	st.parentKeys = map[string]string{}
	for port := range st.portParents {
		st.parentKeys[port] = componentLeaf(port, "state", "parent")
	}
	// st.yc is used for gNMI calls whose errors are logged instead of failing
	// the test, because the leaf may not be supported by every device.
	yc, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Fatalf("PLT-1.2.2 Step 1: creating ygnmi client: %v", err)
	}
	st.yc = yc

	// DUT port1 and DUT port2: hardware-port, parent INTEGRATED_CIRCUIT,
	// node-id (if present) and oper-status.
	for _, id := range []string{"port1", "port2"} {
		name := dut.Port(t, id).Name()
		idx := slices.IndexFunc(intfs, func(i *oc.Interface) bool { return i.GetName() == name })
		if idx < 0 {
			t.Fatalf("PLT-1.2.2 Step 1: interface %s (%s) not found in /interfaces/interface/state", name, id)
		}
		intf := intfs[idx]
		b := boundPortBaseline{
			intf:    name,
			port:    intf.GetHardwarePort(),
			adminUp: intf.GetAdminStatus() == oc.Interface_AdminStatus_UP,
			operUp:  intf.GetOperStatus() == oc.Interface_OperStatus_UP,
		}
		if b.port == "" {
			t.Fatalf("PLT-1.2.2 Step 1: interface %s has no hardware-port", name)
		}
		b.ic = st.portParents[b.port]
		if b.ic == "" {
			t.Fatalf("PLT-1.2.2 Step 1: PORT %s of interface %s is not in the baseline PORT list", b.port, name)
		}
		if ic := byName[b.ic].GetIntegratedCircuit(); ic != nil && ic.NodeId != nil {
			b.nodeID, b.hasNodeID = ic.GetNodeId(), true
		}
		t.Logf("PLT-1.2.2 Step 1: %s: interface %s -> PORT %s -> INTEGRATED_CIRCUIT %s (node-id %d present %v), oper-status UP %v",
			id, b.intf, b.port, b.ic, b.nodeID, b.hasNodeID, b.operUp)
		st.bound = append(st.bound, b)
	}

	// Transceiver of DUT port1: /interfaces/interface/state/transceiver, else
	// the populated TRANSCEIVER component whose parent is its PORT. Its
	// transceiver/state/enabled is fetched explicitly, unless the DUT cannot
	// set transceiver/config/enabled, in which case PLT-1.2.3 Step 2 is
	// skipped and the leaf is not needed.
	p1 := st.bound[0]
	src := "/interfaces/interface/state/transceiver"
	if v, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(p1.intf).Transceiver().State()).Val(); ok && v != "" {
		st.xcvr = v
	} else if x, ok := components.PortTransceiver(st.comps, p1.port); ok {
		st.xcvr, src = x, "the TRANSCEIVER component whose parent is "+p1.port
	}
	switch {
	case st.xcvr == "":
		t.Logf("PLT-1.2.2 Step 1: port1: no transceiver found for interface %s", p1.intf)
	case deviations.TransceiverConfigEnableUnsupported(dut):
		t.Logf("PLT-1.2.2 Step 1: port1: transceiver %s (from %s); transceiver/state/enabled not fetched: the DUT cannot set /components/component/transceiver/config/enabled",
			st.xcvr, src)
	default:
		// A device may still not return transceiver/state/enabled, so an
		// error is treated as "not reported" and logged instead of failing.
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		v, err := ygnmi.Lookup(ctx, st.yc, gnmi.OC().Component(st.xcvr).Transceiver().Enabled().State())
		cancel()
		if err != nil {
			t.Logf("PLT-1.2.2 Step 1: port1: WARNING: transceiver/state/enabled of %s is not available: %v", st.xcvr, err)
		} else {
			st.xcvrEnabled, st.hasXcvrEnabled = v.Val()
		}
		t.Logf("PLT-1.2.2 Step 1: port1: transceiver %s (from %s), transceiver/state/enabled %v (reported %v)",
			st.xcvr, src, st.xcvrEnabled, st.hasXcvrEnabled)
	}

	// CONTROLLER_CARD redundant-role, oper-status, switchover-ready and
	// boot-time (or the deprecated last-reboot-time), and
	// /system/state/boot-time.
	st.cards = map[string]cardBaseline{}
	for _, c := range st.comps {
		if c.GetType() == oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD {
			cb := cardBaseline{
				role:            c.GetRedundantRole(),
				active:          c.GetOperStatus() == oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE,
				switchoverReady: c.GetSwitchoverReady(),
			}
			switch {
			case c.BootTime != nil:
				cb.rebootTime, cb.useBootTime, cb.hasReboot = c.GetBootTime(), true, true
			case c.LastRebootTime != nil:
				cb.rebootTime, cb.hasReboot = c.GetLastRebootTime(), true
			}
			st.cards[c.GetName()] = cb
			t.Logf("PLT-1.2.2 Step 1: CONTROLLER_CARD %s redundant-role %v oper-status %v switchover-ready %v reboot time %d (boot-time %v, reported %v)",
				c.GetName(), c.GetRedundantRole(), c.GetOperStatus(), cb.switchoverReady, cb.rebootTime, cb.useBootTime, cb.hasReboot)
		}
	}
	st.bootTime = gnmi.Get(t, dut, gnmi.OC().System().BootTime().State())
	t.Logf("PLT-1.2.2 Step 1: /system/state/boot-time %d (%v)", st.bootTime, time.Unix(0, int64(st.bootTime)).UTC())

	// PLT-1.2.2 Step 2: Log scale information. Warnings only.
	t.Log("PLT-1.2.2 Step 2: Log scale information")
	linecards, populated := 0, 0
	for _, c := range st.comps {
		if c.GetType() == oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD {
			linecards++
		}
	}
	for port := range st.portParents {
		if _, ok := components.PortTransceiver(st.comps, port); ok {
			populated++
		}
	}
	maxFanout := 0
	for _, ports := range components.ParentFanout(st.portParents) {
		maxFanout = max(maxFanout, len(ports))
	}
	t.Logf("PLT-1.2.2 Step 2: LINECARD components: %d, baseline PORTs with a populated transceiver: %d, max PORTs per INTEGRATED_CIRCUIT: %d", linecards, populated, maxFanout)
	if linecards < 2 {
		t.Logf("PLT-1.2.2 Step 2: WARNING: fewer than 2 LINECARD components (%d)", linecards)
	}
	if populated < 16 {
		t.Logf("PLT-1.2.2 Step 2: WARNING: fewer than 16 baseline PORTs with a populated transceiver (%d)", populated)
	}
	if maxFanout < 2 {
		t.Logf("PLT-1.2.2 Step 2: WARNING: no INTEGRATED_CIRCUIT is the parent of at least 2 baseline PORTs")
	}

	// PLT-1.2.2 Step 3: Open the PLT-1.2 subscription and wait for the
	// sync_response.
	t.Log("PLT-1.2.2 Step 3: Open the PLT-1.2 subscription")
	sub, err := onchange.Start(dut.RawAPIs().GNMI(t), subscriptionPaths)
	if err != nil {
		t.Fatalf("PLT-1.2.2 Step 3: %v", err)
	}
	st.sub = sub
	if err := sub.AwaitSync(syncTimeout); err != nil {
		t.Fatalf("PLT-1.2.2 Step 3: %v", err)
	}
	st.synced = true
	t.Logf("PLT-1.2.2 Step 3: sync_response received with %d leaves", len(sub.ValuesBeforeSync()))

	// PLT-1.2.2 Step 4: Validate the steady-state telemetry using only the
	// notifications received before the sync_response.
	t.Log("PLT-1.2.2 Step 4: Validate the steady-state telemetry")
	before := sub.ValuesBeforeSync()
	missing := missingPortParents(before, st.parentKeys)
	if len(missing) > 0 {
		t.Errorf("PLT-1.2.2 Step 4: %d baseline PORT components have no parent in the initial synchronization: %v", len(missing), missing)
	}
	parentErrs := portParentCheckErrors(sub.HistoryBeforeSync, sub.DeletesBeforeSync(), st)
	reportErrors(t, "PLT-1.2.2 Step 4: PORT parent check", parentErrs)
	chainErrs := boundPortChainErrors(before, st.bound)
	reportErrors(t, "PLT-1.2.2 Step 4: bound port chain check", chainErrs)
	t.Logf("PLT-1.2.2 Step 4: %d/%d baseline PORT parents received in the initial synchronization; PORT parent check errors: %d; bound port chain check errors: %d",
		len(st.parentKeys)-len(missing), len(st.parentKeys), len(parentErrs), len(chainErrs))
	warnDropped(t, "PLT-1.2.2 Step 4", sub)

	// PLT-1.2.2 Cleanup: no configuration is changed; the PLT-1.2 subscription
	// stays open for PLT-1.2.3 to PLT-1.2.5.
}

// testStateChanges implements PLT-1.2.3.
func testStateChanges(t *testing.T, dut *ondatra.DUTDevice, st *portParentState) {
	p1 := st.bound[0]
	// Step 3 validates only the notifications received from here on.
	mark := st.sub.Mark()
	operKey := interfaceLeaf(p1.intf, "oper-status")
	awaitOper := func(step string, want func(string) bool, desc string) {
		t.Helper()
		snap, ok := st.sub.AwaitCondition(stateChangeTimeout, func(s onchange.Snapshot) bool {
			v, ok := leafEnum(s.Values[operKey])
			return ok && want(v)
		})
		got, _ := leafEnum(snap.Values[operKey])
		if ok {
			t.Logf("%s: interface %s oper-status %s observed on the PLT-1.2 subscription", step, p1.intf, got)
			return
		}
		if snap.Ended {
			t.Fatalf("%s: the PLT-1.2 subscription ended while waiting for interface %s oper-status %s: %v", step, p1.intf, desc, st.sub.Err())
		}
		t.Errorf("%s: interface %s oper-status = %q, want %s within %v", step, p1.intf, got, desc, stateChangeTimeout)
	}
	isDown := func(v string) bool { return v == operStatusDown }
	isNotUp := func(v string) bool { return v != operStatusUp }
	isUp := func(v string) bool { return v == operStatusUp }
	// awaitAdmin waits for /interfaces/interface/state/admin-status of DUT
	// port1, so that the wait is meaningful even if the port is
	// operationally down.
	awaitAdmin := func(step string, want oc.E_Interface_AdminStatus) {
		t.Helper()
		v, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(p1.intf).AdminStatus().State(), stateChangeTimeout, func(v *ygnmi.Value[oc.E_Interface_AdminStatus]) bool {
			got, present := v.Val()
			return present && got == want
		}).Await(t)
		got, _ := v.Val()
		if !ok {
			t.Errorf("%s: interface %s admin-status = %v, want %v within %v", step, p1.intf, got, want, stateChangeTimeout)
			return
		}
		t.Logf("%s: interface %s admin-status %v observed", step, p1.intf, got)
	}
	// awaitXcvr waits for /components/component/transceiver/state/enabled of
	// the DUT port1 transceiver. It is used only if that leaf was reported in
	// the baseline. Waiting for false also accepts the leaf no longer being
	// reported, because some devices remove the transceiver state while the
	// transceiver is disabled.
	awaitXcvr := func(step string, want bool) {
		t.Helper()
		v, ok := gnmi.Watch(t, dut, gnmi.OC().Component(st.xcvr).Transceiver().Enabled().State(), stateChangeTimeout, func(v *ygnmi.Value[bool]) bool {
			got, present := v.Val()
			if want {
				return present && got
			}
			return !present || !got
		}).Await(t)
		got, present := v.Val()
		if !ok {
			t.Errorf("%s: transceiver %s transceiver/state/enabled = %v (reported %v), want %v within %v", step, st.xcvr, got, present, want, stateChangeTimeout)
			return
		}
		t.Logf("%s: transceiver %s transceiver/state/enabled %v (reported %v) observed", step, st.xcvr, got, present)
	}

	// PLT-1.2.3 Step 1: Flap the interface admin state of DUT port1 with gNMI
	// Set UPDATE. The step is skipped if DUT port1 was administratively down in
	// the baseline, so that the port is always left in its original state. The
	// update carries name and type with enabled, because some devices reject an
	// interface config without its mandatory type. admin-status is always
	// awaited; oper-status only if it was UP in the baseline. enabledToggle
	// records the baseline configuration of config/enabled, restores it
	// (deleting the leaf if it was not configured), and registers a cleanup
	// that does the same if the subtest ends while the interface is disabled.
	t.Log("PLT-1.2.3 Step 1: Flap the interface admin state")
	if !p1.adminUp {
		t.Logf("PLT-1.2.3 Step 1: skipped: interface %s was administratively down in the baseline", p1.intf)
	} else {
		intfEnabled := newEnabledToggle(t, "PLT-1.2.3 Step 1", "interface "+p1.intf, st.yc,
			gnmi.OC().Interface(p1.intf).Enabled().Config(),
			func(enabled bool) {
				t.Logf("PLT-1.2.3 Step 1: gNMI Set UPDATE interface %s enabled=%v", p1.intf, enabled)
				gnmi.Update(t, dut, gnmi.OC().Interface(p1.intf).Config(), &oc.Interface{
					Name:    ygot.String(p1.intf),
					Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
					Enabled: ygot.Bool(enabled),
				})
			},
			func() bool {
				_, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(p1.intf).AdminStatus().State(), stateChangeTimeout, func(v *ygnmi.Value[oc.E_Interface_AdminStatus]) bool {
					got, present := v.Val()
					return present && got == oc.Interface_AdminStatus_UP
				}).Await(t)
				return ok
			})
		intfEnabled.disable()
		awaitAdmin("PLT-1.2.3 Step 1", oc.Interface_AdminStatus_DOWN)
		if p1.operUp {
			awaitOper("PLT-1.2.3 Step 1", isDown, "DOWN")
		} else {
			t.Logf("PLT-1.2.3 Step 1: oper-status wait skipped: interface %s was not UP in the baseline", p1.intf)
		}
		intfEnabled.restore()
		awaitAdmin("PLT-1.2.3 Step 1", oc.Interface_AdminStatus_UP)
		if p1.operUp {
			awaitOper("PLT-1.2.3 Step 1", isUp, "UP")
		}
	}

	// PLT-1.2.3 Step 2: Power cycle the transceiver of DUT port1 recorded in
	// PLT-1.2.2 Step 1. The update carries the component name with
	// transceiver/config/enabled. The step is skipped if the transceiver
	// reported transceiver/state/enabled false in the baseline, so that it is
	// always left in its original state. transceiver/state/enabled is awaited
	// if it was reported in the baseline; oper-status only if it was UP.
	t.Log("PLT-1.2.3 Step 2: Power cycle the transceiver")
	switch {
	case deviations.TransceiverConfigEnableUnsupported(dut):
		t.Log("PLT-1.2.3 Step 2: skipped: the DUT cannot set /components/component/transceiver/config/enabled")
	case st.xcvr == "":
		t.Logf("PLT-1.2.3 Step 2: skipped: interface %s has no transceiver", p1.intf)
	case st.hasXcvrEnabled && !st.xcvrEnabled:
		t.Logf("PLT-1.2.3 Step 2: skipped: transceiver %s was disabled in the baseline", st.xcvr)
	default:
		var confirmXcvr func() bool
		if st.hasXcvrEnabled {
			confirmXcvr = func() bool {
				_, ok := gnmi.Watch(t, dut, gnmi.OC().Component(st.xcvr).Transceiver().Enabled().State(), stateChangeTimeout, func(v *ygnmi.Value[bool]) bool {
					got, present := v.Val()
					return present && got
				}).Await(t)
				return ok
			}
		}
		xcvrEnabled := newEnabledToggle(t, "PLT-1.2.3 Step 2", "transceiver "+st.xcvr, st.yc,
			gnmi.OC().Component(st.xcvr).Transceiver().Enabled().Config(),
			func(enabled bool) {
				t.Logf("PLT-1.2.3 Step 2: gNMI Set UPDATE transceiver %s enabled=%v", st.xcvr, enabled)
				gnmi.Update(t, dut, gnmi.OC().Component(st.xcvr).Config(), &oc.Component{
					Name:        ygot.String(st.xcvr),
					Transceiver: &oc.Component_Transceiver{Enabled: ygot.Bool(enabled)},
				})
			},
			confirmXcvr)
		xcvrEnabled.disable()
		if st.hasXcvrEnabled {
			awaitXcvr("PLT-1.2.3 Step 2", false)
		} else {
			t.Logf("PLT-1.2.3 Step 2: transceiver/state/enabled wait skipped: not reported for %s in the baseline", st.xcvr)
		}
		if p1.operUp {
			awaitOper("PLT-1.2.3 Step 2", isNotUp, "not UP")
		} else {
			t.Logf("PLT-1.2.3 Step 2: oper-status wait skipped: interface %s was not UP in the baseline", p1.intf)
		}
		xcvrEnabled.restore()
		if st.hasXcvrEnabled {
			awaitXcvr("PLT-1.2.3 Step 2", true)
		}
		if p1.operUp {
			awaitOper("PLT-1.2.3 Step 2", isUp, "UP")
		}
	}

	// PLT-1.2.3 Step 3: Validate the PORT parent telemetry received during
	// Steps 1 and 2.
	t.Log("PLT-1.2.3 Step 3: Validate the PORT parent telemetry")
	snap := st.sub.Snapshot()
	if snap.Ended {
		t.Errorf("PLT-1.2.3 Step 3: the PLT-1.2 subscription ended: %v", st.sub.Err())
	}
	stepDeletes := st.sub.DeletesSince(mark)
	parentErrs := portParentCheckErrors(func(key string) []*gpb.TypedValue { return st.sub.HistorySince(mark, key) }, stepDeletes, st)
	reportErrors(t, "PLT-1.2.3 Step 3: PORT parent check", parentErrs)
	hwPort := gnmi.Get(t, dut, gnmi.OC().Interface(p1.intf).HardwarePort().State())
	if hwPort != p1.port {
		t.Errorf("PLT-1.2.3 Step 3: interface %s hardware-port = %q, want %q", p1.intf, hwPort, p1.port)
	}
	parent := gnmi.Get(t, dut, gnmi.OC().Component(p1.port).Parent().State())
	if parent != p1.ic {
		t.Errorf("PLT-1.2.3 Step 3: PORT %s parent = %q, want %q", p1.port, parent, p1.ic)
	}
	t.Logf("PLT-1.2.3 Step 3: PORT parent check over %d baseline PORTs: %d errors (%d deletes received during Steps 1 and 2); gNMI Get: interface %s -> PORT %s -> parent %s",
		len(st.portParents), len(parentErrs), len(stepDeletes), p1.intf, hwPort, parent)
	warnDropped(t, "PLT-1.2.3 Step 3", st.sub)

	// PLT-1.2.3 Cleanup: each enabledToggle restores the baseline
	// configuration of its config/enabled leaf if the subtest ended while it
	// was disabled. Skipped steps and failed Sets change nothing.
}

// testInvalidReboot implements PLT-1.2.4.
func testInvalidReboot(t *testing.T, dut *ondatra.DUTDevice, st *portParentState) {
	mark := st.sub.Mark()
	// PLT-1.2.4 Step 1: Send an invalid reboot request.
	t.Log("PLT-1.2.4 Step 1: Send an invalid reboot request")
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	err := gnoi.RebootSubcomponent(ctx, dut.RawAPIs().GNOI(t).System(), invalidComponent, "PLT-1.2.4 invalid subcomponent reboot", deviations.GNOISubcomponentPath(dut))

	// PLT-1.2.4 Step 2: Validate the result. A successful RPC is reported as
	// an error, and the impact checks below still run.
	t.Log("PLT-1.2.4 Step 2: Validate the result")
	switch c := status.Code(err); {
	case err == nil:
		t.Errorf("PLT-1.2.4 Step 2: Reboot of %q succeeded, want INVALID_ARGUMENT or NOT_FOUND", invalidComponent)
	case c != codes.InvalidArgument && c != codes.NotFound:
		t.Errorf("PLT-1.2.4 Step 2: Reboot of %q returned %v, want INVALID_ARGUMENT or NOT_FOUND", invalidComponent, err)
	default:
		t.Logf("PLT-1.2.4 Step 2: Reboot of %q rejected with %v: %v", invalidComponent, c, status.Convert(err).Message())
	}
	bootTime := gnmi.Get(t, dut, gnmi.OC().System().BootTime().State())
	if bootTime != st.bootTime {
		t.Errorf("PLT-1.2.4 Step 2: /system/state/boot-time = %d, want baseline %d", bootTime, st.bootTime)
	}
	// One wildcard Get for all CONTROLLER_CARD reboot times.
	checked := 0
	if len(st.cards) > 0 {
		now := map[string]*oc.Component{}
		for _, c := range gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State()) {
			now[c.GetName()] = c
		}
		for _, name := range slices.Sorted(maps.Keys(st.cards)) {
			want := st.cards[name]
			if !want.hasReboot {
				continue
			}
			checked++
			leaf, got := "boot-time", now[name].GetBootTime()
			if !want.useBootTime {
				leaf, got = "last-reboot-time", now[name].GetLastRebootTime()
			}
			if got != want.rebootTime {
				t.Errorf("PLT-1.2.4 Step 2: CONTROLLER_CARD %s %s = %d, want baseline %d", name, leaf, got, want.rebootTime)
			}
		}
	}
	ended, subErr := st.sub.AwaitTermination(0)
	if ended {
		t.Errorf("PLT-1.2.4 Step 2: the PLT-1.2 subscription ended: %v", subErr)
	}
	stepDeletes := st.sub.DeletesSince(mark)
	parentErrs := portParentCheckErrors(func(key string) []*gpb.TypedValue { return st.sub.HistorySince(mark, key) }, stepDeletes, st)
	reportErrors(t, "PLT-1.2.4 Step 2: PORT parent check", parentErrs)
	t.Logf("PLT-1.2.4 Step 2: boot-time unchanged %v; %d CONTROLLER_CARD reboot times checked; PLT-1.2 subscription open %v; PORT parent check errors: %d (%d deletes received)",
		bootTime == st.bootTime, checked, !ended, len(parentErrs), len(stepDeletes))

	// PLT-1.2.4 Cleanup: no configuration is changed.
}

// testChassisReboot implements PLT-1.2.5.
func testChassisReboot(t *testing.T, dut *ondatra.DUTDevice, st *portParentState) {
	// PLT-1.2.5 Step 1: Reboot the whole chassis with gNOI System.Reboot COLD
	// and no subcomponents. The device may reset the connection or stop
	// responding before it replies, so UNAVAILABLE and DEADLINE_EXCEEDED are
	// tolerated; Step 2 verifies that the reboot occurred.
	t.Log("PLT-1.2.5 Step 1: Reboot the whole chassis")
	rebootDeadline := time.Now().Add(rebootTimeout)
	remaining := func() time.Duration { return max(time.Until(rebootDeadline), 0) }
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	if err := gnoi.RebootChassis(ctx, dut.RawAPIs().GNOI(t).System(), "PLT-1.2.5 full chassis reboot"); err != nil {
		if c := status.Code(err); c != codes.Unavailable && c != codes.DeadlineExceeded {
			t.Fatalf("PLT-1.2.5 Step 1: chassis Reboot returned %v, want OK, UNAVAILABLE or DEADLINE_EXCEEDED", err)
		}
		t.Logf("PLT-1.2.5 Step 1: no response while rebooting the chassis: %v", err)
	} else {
		t.Log("PLT-1.2.5 Step 1: chassis Reboot RPC accepted")
	}

	// PLT-1.2.5 Step 2: Confirm the restart within rebootTimeout of the reboot
	// RPC. The authoritative signal is /system/state/boot-time becoming newer
	// than the baseline; both waits below tolerate gNMI disconnects while the
	// device reboots.
	t.Log("PLT-1.2.5 Step 2: Confirm the restart")
	if !components.AwaitGNMIReachable(t, dut, remaining()) {
		t.Fatalf("PLT-1.2.5 Step 2: the DUT did not accept gNMI requests within %v of the reboot RPC", rebootTimeout)
	}
	t.Logf("PLT-1.2.5 Step 2: the DUT accepts gNMI requests (%v of the %v budget left)", remaining().Round(time.Second), rebootTimeout)
	newBoot, ok := components.WatchWithRetry(t, dut, gnmi.OC().System().BootTime().State(), remaining(), rebootWatchRetry,
		func(v *ygnmi.Value[uint64]) bool {
			got, present := v.Val()
			return present && got > st.bootTime
		})
	if !ok {
		t.Fatalf("PLT-1.2.5 Step 2: /system/state/boot-time did not become newer than baseline %d within %v of the reboot RPC", st.bootTime, rebootTimeout)
	}
	if bt, present := newBoot.Val(); present {
		t.Logf("PLT-1.2.5 Step 2: /system/state/boot-time advanced from %v to %v", time.Unix(0, int64(st.bootTime)).UTC(), time.Unix(0, int64(bt)).UTC())
	}
	// PLT-1.2.5 Cleanup runs regardless of the result once the chassis has
	// rebooted: if a later step ends the subtest early, confirm controller
	// card recovery with gNMI so that the next test starts on a recovered
	// system.
	recoveryChecked := false
	t.Cleanup(func() {
		if !recoveryChecked {
			t.Log("PLT-1.2.5 Cleanup: the subtest ended before Step 5 completed; confirming recovery with gNMI")
			confirmRecovery(t, dut, st, nil)
		}
	})
	// The PLT-1.2 subscription is a receive-only stream without gRPC keepalives,
	// so a client may not detect that the device rebooted. Its state is logged
	// for diagnosis only and the stream is closed; it is not a pass criterion.
	if ended, err := st.sub.AwaitTermination(0); ended {
		t.Logf("PLT-1.2.5 Step 2: the PLT-1.2 subscription terminated: %v", err)
	} else {
		t.Log("PLT-1.2.5 Step 2: the PLT-1.2 subscription did not report termination; closing it")
	}
	st.sub.Close()

	// PLT-1.2.5 Step 3: Open the post-reboot subscription on a new gNMI
	// connection and collect for up to telemetryWindow, stopping early once
	// every baseline PORT parent, the bound port chain leaves and controller
	// card recovery have been received.
	t.Log("PLT-1.2.5 Step 3: Open the post-reboot subscription")
	// The dial context only bounds connection setup; the subscription has its
	// own lifetime (onchange.Start) and its own sync and collection timeouts.
	dialCtx, dialCancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer dialCancel()
	client, err := dut.RawAPIs().BindingDUT().DialGNMI(dialCtx)
	if err != nil {
		t.Fatalf("PLT-1.2.5 Step 3: dialing gNMI within %v: %v", rpcTimeout, err)
	}
	sent := time.Now()
	post, err := onchange.Start(client, subscriptionPaths)
	if err != nil {
		t.Fatalf("PLT-1.2.5 Step 3: %v", err)
	}
	st.post = post
	if err := post.AwaitSync(syncTimeout); err != nil {
		t.Fatalf("PLT-1.2.5 Step 3: %v", err)
	}
	t.Logf("PLT-1.2.5 Step 3: post-reboot sync_response received after %v with %d leaves", time.Since(sent).Round(time.Second), len(post.ValuesBeforeSync()))
	snap, done := post.AwaitCondition(time.Until(sent.Add(telemetryWindow)), func(s onchange.Snapshot) bool {
		return len(missingPortParents(s.Values, st.parentKeys)) == 0 &&
			len(boundPortChainErrors(s.Values, st.bound)) == 0 &&
			cardsRecovered(s.Values, st.cards)
	})
	t.Logf("PLT-1.2.5 Step 3: collection finished after %v (all expected values received: %v)", time.Since(sent).Round(time.Second), done)
	if snap.Ended {
		// A failure below cannot be attributed to a lost ON_CHANGE update if
		// the stream itself ended.
		t.Errorf("PLT-1.2.5 Step 3: the post-reboot subscription ended before the collection window completed: %v", post.Err())
	}

	// PLT-1.2.5 Step 4: Validate the PORT parent telemetry. Each PORT without a
	// parent is classified with one wildcard gNMI Get.
	t.Log("PLT-1.2.5 Step 4: Validate the PORT parent telemetry")
	missing := missingPortParents(snap.Values, st.parentKeys)
	if len(missing) > 0 {
		inTree := components.PortParents(gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State()))
		byIC := map[string][]string{}
		for _, port := range missing {
			reason := "parent missing after reboot"
			if _, ok := inTree[port]; ok {
				reason = "parent present in the data tree, but the ON_CHANGE update was not streamed"
				if snap.Ended {
					reason = "parent present in the data tree; the post-reboot subscription ended before it was received"
				}
			}
			ic := st.portParents[port]
			byIC[ic] = append(byIC[ic], fmt.Sprintf("%s (%s)", port, reason))
		}
		for ic, ports := range byIC {
			t.Errorf("PLT-1.2.5 Step 4: INTEGRATED_CIRCUIT %s: %d PORT components did not stream a parent: %v", ic, len(ports), ports)
		}
	}
	parentErrs := portParentCheckErrors(post.History, snap.Deletes, st)
	reportErrors(t, "PLT-1.2.5 Step 4: PORT parent check", parentErrs)
	t.Logf("PLT-1.2.5 Step 4: %d/%d baseline PORT parents streamed on the post-reboot subscription; PORT parent check errors: %d",
		len(st.parentKeys)-len(missing), len(st.parentKeys), len(parentErrs))
	warnDropped(t, "PLT-1.2.5 Step 4", post)

	// PLT-1.2.5 Step 5: Validate the bound port chain.
	t.Log("PLT-1.2.5 Step 5: Validate the bound port chain")
	chainErrs := boundPortChainErrors(snap.Values, st.bound)
	reportErrors(t, "PLT-1.2.5 Step 5: bound port chain check", chainErrs)
	t.Logf("PLT-1.2.5 Step 5: bound port chain check of %d bound ports: %d errors", len(st.bound), len(chainErrs))

	// PLT-1.2.5 Cleanup: confirm controller card recovery on the post-reboot
	// subscription (or with gNMI if it has ended) and switchover-ready.
	recoveryChecked = true
	confirmRecovery(t, dut, st, post)
	post.Close()
}

// confirmRecovery implements PLT-1.2.5 Cleanup. It waits up to
// recoveryTimeout for controller card recovery on post, or with gNMI if post
// is nil or has ended, and then up to recoveryTimeout for switchover-ready on
// every CONTROLLER_CARD that reported it true in the baseline. Devices
// without CONTROLLER_CARD components have nothing to recover.
func confirmRecovery(t *testing.T, dut *ondatra.DUTDevice, st *portParentState, post *onchange.Collector) {
	t.Helper()
	t.Log("PLT-1.2.5 Cleanup: Confirm controller card recovery")
	if len(st.cards) == 0 {
		t.Log("PLT-1.2.5 Cleanup: skipped: no CONTROLLER_CARD components in the baseline")
		return
	}
	deadline := time.Now().Add(recoveryTimeout)
	var r cardRecovery
	src, useGNMI := "the post-reboot subscription", post == nil
	if post != nil {
		last, ok := post.AwaitCondition(time.Until(deadline), func(s onchange.Snapshot) bool {
			return cardsRecovered(s.Values, st.cards)
		})
		r = cardRecoveryFromValues(last.Values, st.cards)
		useGNMI = !ok && last.Ended
	}
	if useGNMI {
		src = "gNMI"
		r = gnmiCardRecovery(t, dut, st.cards, deadline)
	}
	if !r.ok(st.cards) {
		t.Errorf("PLT-1.2.5 Cleanup: CONTROLLER_CARD components did not recover within %v (checked on %s): %v; want every baseline-ACTIVE card ACTIVE and exactly one PRIMARY and one SECONDARY where present in the baseline",
			recoveryTimeout, src, r)
	} else {
		t.Logf("PLT-1.2.5 Cleanup: %d CONTROLLER_CARD components recovered (checked on %s): %v", len(st.cards), src, r)
	}

	// Wait for switchover-ready on CONTROLLER_CARD components that reported
	// it true in the baseline, so that the next test starts with a redundant
	// system that is ready for switchover.
	var wantReady []string
	for _, name := range slices.Sorted(maps.Keys(st.cards)) {
		if st.cards[name].switchoverReady {
			wantReady = append(wantReady, name)
		}
	}
	if len(wantReady) == 0 {
		t.Log("PLT-1.2.5 Cleanup: switchover-ready wait skipped: no CONTROLLER_CARD reported switchover-ready true in the baseline")
		return
	}
	if notReady, ok := components.AwaitComponentsSwitchoverReady(t, dut, wantReady, recoveryTimeout); !ok {
		t.Errorf("PLT-1.2.5 Cleanup: CONTROLLER_CARD components %v did not report switchover-ready true within %v", notReady, recoveryTimeout)
	} else {
		t.Logf("PLT-1.2.5 Cleanup: CONTROLLER_CARD components %v report switchover-ready true", wantReady)
	}
}

// gnmiCardRecovery waits until deadline for every baseline-ACTIVE
// CONTROLLER_CARD to report oper-status ACTIVE with gNMI, tolerating
// disconnects, and then counts the redundant roles with one wildcard Get.
func gnmiCardRecovery(t *testing.T, dut *ondatra.DUTDevice, cards map[string]cardBaseline, deadline time.Time) cardRecovery {
	t.Helper()
	var r cardRecovery
	var wantActive []string
	for _, name := range slices.Sorted(maps.Keys(cards)) {
		if cards[name].active {
			wantActive = append(wantActive, name)
		}
	}
	if len(wantActive) > 0 {
		r.notActive, _ = components.AwaitComponentsOperStatus(t, dut, wantActive, max(time.Until(deadline), 0), oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)
	}
	for _, c := range gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State()) {
		if _, ok := cards[c.GetName()]; !ok {
			continue
		}
		switch c.GetRedundantRole() {
		case oc.Platform_ComponentRedundantRole_PRIMARY:
			r.primaries++
		case oc.Platform_ComponentRedundantRole_SECONDARY:
			r.secondaries++
		}
	}
	return r
}
