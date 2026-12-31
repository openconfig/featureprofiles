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

// Package fdb_mac_table_test checks dynamic MAC learning and moves by VLAN.
package fdb_mac_table_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/telemetry/onchange"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

const (
	// Locally administered unicast MACs using only digits 0-2, so list-key
	// path strings are unambiguous across hex-case encodings. If hex letters
	// a-f are ever used here, normalize MAC list keys when matching paths.
	accessMAC = "02:00:00:00:00:01"
	trunkMAC  = "02:00:00:00:00:02"
	dstMAC    = "02:00:00:00:00:03"
	// RFC 5737 TEST-NET-1 addresses carried in minimal IPv4 headers so OTG
	// sets explicit EtherTypes (0x0800 untagged, 0x8100 + 0x0800 tagged).
	srcIPv4 = "192.0.2.1"
	dstIPv4 = "192.0.2.2"
	timeout = time.Minute
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

type portSpec struct {
	id     string
	access uint16 // Zero for a trunk.
}

type entry struct {
	mac  string
	vlan uint16
	port string
	path string
}

type leafKind int

const (
	leafKindString leafKind = iota
	leafKindMAC
	leafKindEnum
	leafKindUint
)

func TestMACLearningByVLAN(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	ni := deviations.DefaultNetworkInstance(dut)

	t.Log("OC-1.3: configure access and trunk ports and wait for VLAN and interface state")
	setupEnvironment(t, dut, ate, ni)

	want := []entry{
		{mac: accessMAC, vlan: 100, port: dut.Port(t, "port1").Name()},
		{mac: trunkMAC, vlan: 100, port: dut.Port(t, "port2").Name()},
		{mac: trunkMAC, vlan: 200, port: dut.Port(t, "port2").Name()},
	}
	table := gnmi.OC().NetworkInstance(ni).Fdb().MacTable()
	for i, e := range want {
		p, _, err := ygnmi.ResolvePath(table.Entry(e.mac, e.vlan))
		if err != nil {
			t.Fatalf("ResolvePath for MAC %s VLAN %d: %v", e.mac, e.vlan, err)
		}
		want[i].path = onchange.Key(p.GetElem()...)
	}
	paths := fdbSubscriptionPaths(ni)

	t.Log("OC-1.3: synchronize the ON_CHANGE stream before sending any frames")
	stream := subscribe(t, dut, paths)
	warnDropped(t, "OC-1.3 initial sync", stream)
	if existing := unexpectedEntryPaths(stream.ValuesBeforeSync(), want); len(existing) > 0 {
		t.Fatalf("OC-1.3: initial FDB includes %v, want no pre-existing test entries", existing)
	}

	// A test filter can select any phase on its own. Establish each prerequisite
	// once on the same stream, including when its own subtest is filtered out.
	var accessLearned, trunkLearned bool
	learnAccess := func(t *testing.T) {
		if accessLearned {
			return
		}
		t.Log("OC-1.3.1: learn the untagged source on VLAN 100")
		setFlows(t, ate, gosnappi.StateTrafficFlowTransmitState.START, "access")
		if err := awaitEntries(stream, want[:1]); err != nil {
			t.Fatalf("OC-1.3.1: access learning failed: %v", err)
		}
		if extra := unexpectedEntryPaths(stream.Snapshot().Values, want[1:]); len(extra) > 0 {
			t.Fatalf("OC-1.3.1: unexpected FDB entries present before trunk traffic: %v", extra)
		}
		accessLearned = true
	}
	learnTrunk := func(t *testing.T) {
		if trunkLearned {
			return
		}
		learnAccess(t)
		t.Log("OC-1.3.2: learn the same trunk source on VLANs 100 and 200 simultaneously")
		setFlows(t, ate, gosnappi.StateTrafficFlowTransmitState.START, "trunk100", "trunk200")
		if err := awaitEntries(stream, want); err != nil {
			t.Fatalf("OC-1.3.2: trunk learning failed: %v", err)
		}
		trunkLearned = true
	}
	if !t.Run("OC-1.3.1 Learn an untagged source", learnAccess) {
		return
	}
	if !t.Run("OC-1.3.2 Learn a tagged source on two VLANs", learnTrunk) {
		return
	}
	t.Run("OC-1.3.3 Move only the VLAN 100 entry", func(t *testing.T) {
		learnTrunk(t)
		t.Log("OC-1.3.3: move only the VLAN 100 source from port2 to port3")
		setFlows(t, ate, gosnappi.StateTrafficFlowTransmitState.STOP, "trunk100")
		gnmi.Await(t, ate.OTG(), gnmi.OTG().Flow("trunk100").Transmit().State(), timeout, false)
		setFlows(t, ate, gosnappi.StateTrafficFlowTransmitState.START, "move100")
		want[1].port = dut.Port(t, "port3").Name()
		if err := awaitEntries(stream, want); err != nil {
			t.Fatalf("OC-1.3.3: VLAN 100 move failed: %v", err)
		}

		// A new initial sync cannot inherit stale values from the original stream.
		t.Log("OC-1.3.3: verify all three entries in an independent FDB snapshot")
		fresh := subscribe(t, dut, paths)
		warnDropped(t, "OC-1.3.3 fresh sync", fresh)
		if err := checkEntries(fresh.ValuesBeforeSync(), want); err != nil {
			t.Errorf("OC-1.3.3: post-move FDB snapshot failed: %v", err)
		}
		// The original stream could have diverged during the second sync.
		live := stream.Snapshot()
		warnDropped(t, "OC-1.3.3 stream", stream)
		if live.Ended {
			t.Errorf("OC-1.3.3: original subscription ended during fresh sync: %v", stream.Err())
		}
		if err := checkEntries(live.Values, want); err != nil {
			t.Errorf("OC-1.3.3: original stream after fresh sync: %v", err)
		}
	})
}

// fdbSubscriptionPaths returns wildcarded ON_CHANGE state leaf paths under
// fdb/mac-table/entries/entry, avoiding config subtrees and ticking state/age.
func fdbSubscriptionPaths(ni string) []*gpb.Path {
	prefix := []*gpb.PathElem{
		onchange.E("network-instances"),
		onchange.E("network-instance", "name", ni),
		onchange.E("fdb"),
		onchange.E("mac-table"),
		onchange.E("entries"),
		{Name: "entry", Key: map[string]string{"mac-address": "*", "vlan": "*"}},
	}
	leaves := [][]string{
		{"state", "mac-address"},
		{"state", "vlan"},
		{"state", "entry-type"},
		{"interface", "interface-ref", "state", "interface"},
		{"interface", "interface-ref", "state", "subinterface"},
	}
	paths := make([]*gpb.Path, 0, len(leaves))
	for _, leaf := range leaves {
		elems := make([]*gpb.PathElem, 0, len(prefix)+len(leaf))
		elems = append(elems, prefix...)
		for _, name := range leaf {
			elems = append(elems, onchange.E(name))
		}
		paths = append(paths, &gpb.Path{Elem: elems})
	}
	return paths
}

func setupEnvironment(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, ni string) {
	t.Helper()
	ports := []portSpec{
		{"port1", 100}, {"port2", 0}, {"port3", 0}, {"port4", 200},
	}
	vlans := []uint16{100, 200}
	network := gnmi.OC().NetworkInstance(ni)

	// Prepare all changes and their inverses before modifying the DUT. A Get
	// for multiple paths may return NOT_FOUND if just one of them is absent.
	vlanBatch := &gnmi.SetBatch{}
	restoreVLANs := make(map[uint16]*gnmi.SetBatch)
	state := gnmi.OCBatch()
	var allowed []oc.Interface_Ethernet_SwitchedVlan_TrunkVlans_Union
	for _, id := range vlans {
		restoreVLANs[id] = &gnmi.SetBatch{}
		saveConfig(t, dut, network.Vlan(id).Config(), restoreVLANs[id])
		cfgplugins.CreateVlanFromOC(t, dut, vlanBatch, ni, cfgplugins.DUTSubInterfaceData{VlanID: int(id)})
		state.AddPaths(network.Vlan(id).Name(), network.Vlan(id).Status())
		allowed = append(allowed, oc.UnionUint16(id))
	}

	var names []string
	prepare := &gnmi.SetBatch{}
	needsPrepare := false
	portBatch := &gnmi.SetBatch{}
	restorePorts := make(map[string]*gnmi.SetBatch)
	swCfgBatch := gnmi.OCBatch()
	top := gosnappi.NewConfig()
	for _, p := range ports {
		port := dut.Port(t, p.id)
		name := port.Name()
		names = append(names, name)
		top.Ports().Add().SetName(ate.Port(t, p.id).ID())
		restore := &gnmi.SetBatch{}
		restorePorts[name] = restore
		if preparePort(t, dut, port, prepare, portBatch, restore) {
			needsPrepare = true
		}
		intf := &oc.Interface{}
		if p.access != 0 {
			cfgplugins.ConfigureAccessVlan(cfgplugins.AccessVlanParams{Intf: intf, VlanID: p.access})
		} else {
			sw := intf.GetOrCreateEthernet().GetOrCreateSwitchedVlan()
			sw.SetInterfaceMode(oc.Vlan_VlanModeType_TRUNK)
			sw.SetTrunkVlans(allowed)
		}
		path := gnmi.OC().Interface(name)
		sw := path.Ethernet().SwitchedVlan()
		saveConfig(t, dut, sw.Config(), restore)
		gnmi.BatchReplace(portBatch, sw.Config(), intf.GetEthernet().GetSwitchedVlan())
		// Some platforms expose switched VLAN membership only under config.
		swCfgBatch.AddPaths(sw)
		state.AddPaths(path.OperStatus())
	}

	var niBindings []*oc.NetworkInstance_Interface
	for _, v := range gnmi.LookupAll(t, dut, network.InterfaceAny().Config()) {
		if v.ComplianceErrors != nil {
			t.Fatalf("Incomplete interface binding at %v: %v", v.Path, v.ComplianceErrors)
		}
		niIntf, present := v.Val()
		if !present || !slices.Contains(names, niIntf.GetInterface()) {
			continue
		}
		if niIntf.GetId() == "" {
			t.Fatalf("Cannot restore binding for %q without its ID", niIntf.GetInterface())
		}
		niBindings = append(niBindings, niIntf)
	}
	slices.SortFunc(niBindings, func(a, b *oc.NetworkInstance_Interface) int {
		return strings.Compare(a.GetId(), b.GetId())
	})

	// Register each cleanup before Set: the device may apply the request
	// even if the response is lost. Restore ports before removing VLANs.
	if len(niBindings) > 0 {
		detachBatch := &gnmi.SetBatch{}
		for _, niIntf := range niBindings {
			gnmi.BatchDelete(detachBatch, network.Interface(niIntf.GetId()).Config())
		}
		t.Cleanup(func() {
			for _, niIntf := range niBindings {
				b := &gnmi.SetBatch{}
				gnmi.BatchReplace(b, network.Interface(niIntf.GetId()).Config(), niIntf)
				setForCleanup(t, dut, b, fmt.Sprintf("restore network-instance interface %s", niIntf.GetId()))
			}
		})
		detachBatch.Set(t, dut)
	}

	// Leave spanning tree untouched. Continuous traffic lets the DUT learn
	// the test MACs once the ports transition to forwarding.
	t.Cleanup(func() {
		for _, id := range vlans {
			setForCleanup(t, dut, restoreVLANs[id], fmt.Sprintf("restore VLAN %d", id))
		}
	})
	vlanBatch.Set(t, dut)

	t.Cleanup(func() {
		for _, name := range names {
			setForCleanup(t, dut, restorePorts[name], "restore interface "+name)
		}
	})
	if needsPrepare {
		prepare.Set(t, dut)
	}
	portBatch.Set(t, dut)

	// Verify switched-vlan configuration readback immediately after Set.
	cfgRoot, _ := gnmi.Lookup(t, dut, swCfgBatch.Config()).Val()
	if errs := switchedVLANConfigErrors(cfgRoot, vlans, ports, names, allowed); len(errs) > 0 {
		t.Fatalf("Switched-VLAN config readback mismatch: %s", strings.Join(errs, "; "))
	}

	configureFlows(t, ate, top)
	ate.OTG().PushConfig(t, top)
	t.Cleanup(func() {
		runForCleanup(t, "stop ATE traffic", func(tb testing.TB) {
			ate.OTG().StopTraffic(tb)
		})
	})

	watch := gnmi.Watch(t, dut, state.State(), timeout, func(v *ygnmi.Value[*oc.Root]) bool {
		root, present := v.Val()
		return present && len(setupStateErrors(root, dut, ni, vlans, names)) == 0
	})
	if got, ok := watch.Await(t); !ok {
		var details string
		if got == nil {
			details = "no state value received"
		} else if root, present := got.Val(); !present {
			details = "state value absent"
		} else {
			errs := setupStateErrors(root, dut, ni, vlans, names)
			jsonState, err := ygot.EmitJSON(root, &ygot.EmitJSONConfig{
				Format:         ygot.RFC7951,
				Indent:         "  ",
				SkipValidation: true,
			})
			if err != nil {
				jsonState = fmt.Sprintf("<EmitJSON error: %v>", err)
			}
			details = fmt.Sprintf("%s\nstate:\n%s", strings.Join(errs, "; "), jsonState)
		}
		t.Fatalf("DUT state did not converge after %v: %s", timeout, details)
	}
}

// saveConfig records the inverse of a write to one path. A partial decode
// is not a usable backup, even if the returned value contains its list key.
func saveConfig[T any](t *testing.T, dut *ondatra.DUTDevice, path ygnmi.ConfigQuery[T], restore *gnmi.SetBatch) {
	t.Helper()
	v := gnmi.Lookup(t, dut, path)
	if v.ComplianceErrors != nil {
		t.Fatalf("Incomplete configuration at %v: %v", v.Path, v.ComplianceErrors)
	}
	if original, ok := v.Val(); ok {
		gnmi.BatchReplace(restore, path, original)
	} else {
		gnmi.BatchDelete(restore, path)
	}
}

// preparePort changes only the settings needed for bridging. Replacing an
// entire port would discard vendor settings not represented in OpenConfig.
// It returns whether the port needs a separate transition before VLAN setup.
func preparePort(t *testing.T, dut *ondatra.DUTDevice, port *ondatra.Port, prepare, config, restore *gnmi.SetBatch) bool {
	t.Helper()
	path := gnmi.OC().Interface(port.Name())
	enabled := path.Enabled().Config()
	if up, ok := gnmi.Lookup(t, dut, enabled).Val(); ok && !up {
		gnmi.BatchReplace(restore, enabled, false)
		gnmi.BatchUpdate(config, enabled, true)
	} else if !ok && deviations.InterfaceEnabled(dut) {
		gnmi.BatchDelete(restore, enabled)
		gnmi.BatchUpdate(config, enabled, true)
	}
	if deviations.ExplicitPortSpeed(dut) {
		speed := path.Ethernet().PortSpeed().Config()
		saveConfig(t, dut, speed, restore)
		gnmi.BatchUpdate(config, speed, fptest.GetIfSpeed(t, port))
	}

	changed := false
	aggregate := path.Ethernet().AggregateId().Config()
	if id, ok := gnmi.Lookup(t, dut, aggregate).Val(); ok && id != "" {
		gnmi.BatchReplace(restore, aggregate, id)
		gnmi.BatchDelete(prepare, aggregate)
		changed = true
	}
	for _, v := range gnmi.LookupAll(t, dut, path.SubinterfaceAny().Config()) {
		if v.ComplianceErrors != nil {
			t.Fatalf("Incomplete subinterface at %v: %v", v.Path, v.ComplianceErrors)
		}
		sub, ok := v.Val()
		if !ok {
			continue
		}
		if sub.Index == nil {
			t.Fatalf("Cannot restore subinterface at %v without its index", v.Path)
		}
		q := path.Subinterface(sub.GetIndex()).Config()
		gnmi.BatchReplace(restore, q, sub)
		if dut.Vendor() == ondatra.ARISTA && sub.GetIndex() == 0 {
			// EOS transitions a routed port to L2 via an unaddressed unit 0.
			gnmi.BatchReplace(prepare, q, &oc.Interface_Subinterface{Index: ygot.Uint32(0)})
		} else {
			gnmi.BatchDelete(prepare, q)
		}
		changed = true
	}
	return changed
}

func switchedVLANConfigErrors(root *oc.Root, vlans []uint16, ports []portSpec, names []string, allowed []oc.Interface_Ethernet_SwitchedVlan_TrunkVlans_Union) []string {
	var errs []string
	for i, p := range ports {
		sw := root.GetInterface(names[i]).GetEthernet().GetSwitchedVlan()
		if p.access != 0 {
			if sw.GetInterfaceMode() != oc.Vlan_VlanModeType_ACCESS || sw.GetAccessVlan() != p.access {
				errs = append(errs, fmt.Sprintf("%s switched-vlan = (%v, access %d), want (ACCESS, %d)", names[i], sw.GetInterfaceMode(), sw.GetAccessVlan(), p.access))
			}
			continue
		}
		trunk := sw.GetTrunkVlans()
		if sw.GetInterfaceMode() != oc.Vlan_VlanModeType_TRUNK {
			errs = append(errs, fmt.Sprintf("%s switched-vlan mode = %v, want TRUNK", names[i], sw.GetInterfaceMode()))
			continue
		}
		if len(trunk) != len(vlans) {
			errs = append(errs, fmt.Sprintf("%s trunk-vlans = %v, want %v", names[i], trunk, vlans))
			continue
		}
		for _, id := range allowed {
			if !slices.Contains(trunk, id) {
				errs = append(errs, fmt.Sprintf("%s trunk-vlans = %v, missing %v", names[i], trunk, id))
				break
			}
		}
	}
	return errs
}

func setupStateErrors(root *oc.Root, dut *ondatra.DUTDevice, ni string, vlans []uint16, names []string) []string {
	var errs []string
	for _, id := range vlans {
		vlan := root.GetNetworkInstance(ni).GetVlan(id)
		wantName := fmt.Sprintf("vlan%d", id)
		if vlan == nil || vlan.GetName() != wantName {
			errs = append(errs, fmt.Sprintf("VLAN %d name = %q, want %q", id, vlan.GetName(), wantName))
			continue
		}
		// Check vlan.Status directly because GetStatus() returns ACTIVE when unset.
		if vlan.Status != oc.Vlan_Status_ACTIVE &&
			!(vlan.Status == oc.Vlan_Status_UNSET && deviations.MissingValueForDefaults(dut)) {
			errs = append(errs, fmt.Sprintf("VLAN %d status = %v, want %v", id, vlan.Status, oc.Vlan_Status_ACTIVE))
		}
	}
	for _, name := range names {
		intf := root.GetInterface(name)
		if intf.GetOperStatus() != oc.Interface_OperStatus_UP {
			errs = append(errs, fmt.Sprintf("%s oper-status = %v, want %v", name, intf.GetOperStatus(), oc.Interface_OperStatus_UP))
		}
	}
	return errs
}

func setForCleanup(t *testing.T, dut *ondatra.DUTDevice, b *gnmi.SetBatch, step string) {
	t.Helper()
	runForCleanup(t, step, func(tb testing.TB) { b.Set(tb, dut) })
}

func runForCleanup(t *testing.T, step string, fn func(testing.TB)) {
	t.Helper()
	if msg := testt.CaptureFatal(t, fn); msg != nil {
		t.Errorf("Cleanup: %s failed: %s", step, *msg)
	}
}

func configureFlows(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) {
	t.Helper()
	for _, f := range []struct {
		name, tx, rx, mac string
		tag               uint32
	}{
		{"access", "port1", "port2", accessMAC, 0},
		{"trunk100", "port2", "port1", trunkMAC, 100},
		{"trunk200", "port2", "port4", trunkMAC, 200},
		{"move100", "port3", "port1", trunkMAC, 100},
	} {
		flow := top.Flows().Add().SetName(f.name)
		flow.TxRx().Port().SetTxName(ate.Port(t, f.tx).ID()).SetRxNames([]string{ate.Port(t, f.rx).ID()})
		flow.Metrics().SetEnable(true)
		flow.Rate().SetPps(10)
		flow.Size().SetFixed(128)
		flow.Duration().Continuous()
		eth := flow.Packet().Add().Ethernet()
		eth.Src().SetValue(f.mac)
		eth.Dst().SetValue(dstMAC)
		if f.tag != 0 {
			flow.Packet().Add().Vlan().Id().SetValue(f.tag)
		}
		v4 := flow.Packet().Add().Ipv4()
		v4.Src().SetValue(srcIPv4)
		v4.Dst().SetValue(dstIPv4)
	}
}

func setFlows(t *testing.T, ate *ondatra.ATEDevice, state gosnappi.StateTrafficFlowTransmitStateEnum, names ...string) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames(names).SetState(state)
	ate.OTG().SetControlState(t, cs)
}

func subscribe(t *testing.T, dut *ondatra.DUTDevice, paths []*gpb.Path) *onchange.Collector {
	t.Helper()
	stream, err := onchange.Start(dut.RawAPIs().GNMI(t), dut.Name(), paths)
	if err != nil {
		t.Fatalf("Subscribe to FDB paths %v: %v", paths, err)
	}
	t.Cleanup(stream.Close)
	if err := stream.AwaitSync(timeout); err != nil {
		t.Fatalf("Initial FDB sync for %v: %v", paths, err)
	}
	return stream
}

func warnDropped(t *testing.T, step string, c *onchange.Collector) {
	t.Helper()
	if n := c.Dropped(); n > 0 {
		t.Logf("%s: WARNING: %d updates or deletes with an unparsable path were not recorded", step, n)
	}
}

func unexpectedEntryPaths(values map[string]*gpb.TypedValue, entries []entry) []string {
	var found []string
	for path := range values {
		for _, e := range entries {
			if onchange.DeleteCovers(e.path, path) {
				found = append(found, path)
				break
			}
		}
	}
	slices.Sort(found)
	return found
}

func awaitEntries(stream *onchange.Collector, want []entry) error {
	snapshot, ok := stream.AwaitCondition(timeout, func(s onchange.Snapshot) bool {
		return checkEntries(s.Values, want) == nil
	})
	if snapshot.Ended {
		return fmt.Errorf("FDB subscription ended (dropped=%d): %v", stream.Dropped(), stream.Err())
	}
	if !ok {
		return fmt.Errorf("after %v (dropped=%d): %v", timeout, stream.Dropped(), checkEntries(snapshot.Values, want))
	}
	return nil
}

// Use the raw keyed paths because compressed structs can populate MAC and VLAN
// from the list keys alone, even if the corresponding state leaves are missing.
func checkEntries(values map[string]*gpb.TypedValue, want []entry) error {
	var errs []string
	for _, e := range want {
		for _, leaf := range []struct {
			path     string
			kind     leafKind
			wantStr  string
			wantUint uint64
			optional bool
		}{
			{path: "/state/mac-address", kind: leafKindMAC, wantStr: e.mac},
			{path: "/state/vlan", kind: leafKindUint, wantUint: uint64(e.vlan)},
			{path: "/state/entry-type", kind: leafKindEnum, wantStr: oc.Entry_EntryType_DYNAMIC.String()},
			{path: "/interface/interface-ref/state/interface", kind: leafKindString, wantStr: e.port},
			// Keys may only appear in the path. A physical switchport has no
			// logical subinterface, so an explicit index must be zero.
			{path: "/mac-address", kind: leafKindMAC, wantStr: e.mac, optional: true},
			{path: "/vlan", kind: leafKindUint, wantUint: uint64(e.vlan), optional: true},
			{path: "/interface/interface-ref/state/subinterface", kind: leafKindUint, wantUint: 0, optional: true},
		} {
			path := e.path + leaf.path
			tv, present := values[path]
			if !present && leaf.optional {
				continue
			}
			if tv == nil {
				if leaf.kind == leafKindUint {
					errs = append(errs, fmt.Sprintf("%s absent, want %d", path, leaf.wantUint))
				} else {
					errs = append(errs, fmt.Sprintf("%s absent, want %q", path, leaf.wantStr))
				}
				continue
			}
			switch leaf.kind {
			case leafKindString:
				got, ok := leafString(tv)
				if !ok || got != leaf.wantStr {
					errs = append(errs, fmt.Sprintf("%s = %T(%v), want %q", path, tv.GetValue(), tv, leaf.wantStr))
				}
			case leafKindMAC:
				got, ok := leafString(tv)
				if !ok || !strings.EqualFold(got, leaf.wantStr) {
					errs = append(errs, fmt.Sprintf("%s = %T(%v), want %q", path, tv.GetValue(), tv, leaf.wantStr))
				}
			case leafKindEnum:
				got, ok := leafEnum(tv)
				if !ok || got != leaf.wantStr {
					errs = append(errs, fmt.Sprintf("%s = %T(%v), want %q", path, tv.GetValue(), tv, leaf.wantStr))
				}
			case leafKindUint:
				got, ok := leafUint(tv)
				if !ok || got != leaf.wantUint {
					errs = append(errs, fmt.Sprintf("%s = %T(%v), want %d", path, tv.GetValue(), tv, leaf.wantUint))
				}
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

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

func leafUint(tv *gpb.TypedValue) (uint64, bool) {
	switch v := tv.GetValue().(type) {
	case *gpb.TypedValue_UintVal:
		return v.UintVal, true
	case *gpb.TypedValue_IntVal:
		return uint64(v.IntVal), v.IntVal >= 0
	case *gpb.TypedValue_JsonIetfVal:
		var s string
		if err := json.Unmarshal(v.JsonIetfVal, &s); err == nil {
			u, err := strconv.ParseUint(s, 10, 64)
			return u, err == nil
		}
		return jsonUint(v.JsonIetfVal)
	case *gpb.TypedValue_JsonVal:
		return jsonUint(v.JsonVal)
	}
	return 0, false
}

func jsonUint(data []byte) (uint64, bool) {
	// Unmarshaling null into a uint64 succeeds without setting a value.
	var u *uint64
	if err := json.Unmarshal(data, &u); err == nil && u != nil {
		return *u, true
	}
	return 0, false
}
