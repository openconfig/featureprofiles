// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package components

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

func TestFindMatchingStrings(t *testing.T) {
	args := []string{
		"LineCard1",
		"Supervisor1",
		"LineCard2",
		"Supervisor2",
		"Supervisor3",
		"LineCard2",
	}
	r := regexp.MustCompile(`^Supervisor[0-9]$`)
	want := []string{
		"Supervisor1",
		"Supervisor2",
		"Supervisor3",
	}
	got := FindMatchingStrings(args, r)
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FindMatchingStrings(%s) returned unexpected diff (-want +got):\n%s", args, diff)
	}
}

func TestWaitUntil(t *testing.T) {
	tests := []struct {
		desc    string
		offset  time.Duration
		wantMin time.Duration
		wantMax time.Duration
	}{
		{desc: "deadline passed", offset: -time.Minute, wantMin: minPerComponentWait, wantMax: minPerComponentWait},
		{desc: "deadline sooner than minimum", offset: 10 * time.Second, wantMin: minPerComponentWait, wantMax: minPerComponentWait},
		{desc: "deadline later than minimum", offset: 10 * time.Minute, wantMin: 9 * time.Minute, wantMax: 10 * time.Minute},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got := waitUntil(time.Now().Add(tc.offset))
			if got < tc.wantMin || got > tc.wantMax {
				t.Errorf("waitUntil(now%+v) = %v, want between %v and %v", tc.offset, got, tc.wantMin, tc.wantMax)
			}
		})
	}
}

func TestPortParentHelpers(t *testing.T) {
	comps := []*oc.Component{
		{Name: ygot.String("P1"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT, Parent: ygot.String("IC1")},
		{Name: ygot.String("P2"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT, Parent: ygot.String("IC1")},
		{Name: ygot.String("P3"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT, Parent: ygot.String("IC2")},
		{Name: ygot.String("MGMT"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT},
		{Name: ygot.String("IC1"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT, Parent: ygot.String("LC1")},
		{Name: ygot.String("X1"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_TRANSCEIVER, Parent: ygot.String("P1"), Empty: ygot.Bool(false)},
		{Name: ygot.String("X2"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_TRANSCEIVER, Parent: ygot.String("P2"), Empty: ygot.Bool(true)},
		{Name: ygot.String("X3"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_TRANSCEIVER, Parent: ygot.String("P3")},
	}

	wantParents := map[string]string{"P1": "IC1", "P2": "IC1", "P3": "IC2"}
	gotParents := PortParents(comps)
	if diff := cmp.Diff(wantParents, gotParents); diff != "" {
		t.Errorf("PortParents() diff (-want +got):\n%s", diff)
	}

	wantFanout := map[string][]string{"IC1": {"P1", "P2"}, "IC2": {"P3"}}
	if diff := cmp.Diff(wantFanout, ParentFanout(gotParents)); diff != "" {
		t.Errorf("ParentFanout() diff (-want +got):\n%s", diff)
	}

	// PortParentsByParentType: P1 and P2 have an INTEGRATED_CIRCUIT parent;
	// P3's parent IC2 is not in comps and CPUPORT's parent is a CPU.
	typed := append(slices.Clone(comps),
		&oc.Component{Name: ygot.String("CPUPORT"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT, Parent: ygot.String("CPU0")},
		&oc.Component{Name: ygot.String("CPU0"), Type: oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CPU},
	)
	gotMatch, gotOther := PortParentsByParentType(typed, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT)
	if diff := cmp.Diff(map[string]string{"P1": "IC1", "P2": "IC1"}, gotMatch); diff != "" {
		t.Errorf("PortParentsByParentType() match diff (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]string{"P3": "IC2", "CPUPORT": "CPU0"}, gotOther); diff != "" {
		t.Errorf("PortParentsByParentType() other diff (-want +got):\n%s", diff)
	}

	tests := []struct {
		port     string
		wantName string
		wantOK   bool
	}{
		{port: "P1", wantName: "X1", wantOK: true},
		{port: "P2"}, // Transceiver slot is empty.
		{port: "P3", wantName: "X3", wantOK: true}, // Absent empty defaults to false.
		{port: "MGMT"}, // No transceiver.
	}
	for _, tc := range tests {
		if gotName, gotOK := PortTransceiver(comps, tc.port); gotName != tc.wantName || gotOK != tc.wantOK {
			t.Errorf("PortTransceiver(%q) = %q, %v, want %q, %v", tc.port, gotName, gotOK, tc.wantName, tc.wantOK)
		}
	}
}

func TestNormalizeGRPCNetworkInstances(t *testing.T) {
	lowerDefault := strings.ToLower("DEFAULT")
	tests := []struct {
		desc            string
		niByServer      map[string]string
		enabledByServer map[string]bool
		defaultNI       string
		want            []string
	}{
		{
			desc:            "juniper dedicated mgmt vrf",
			niByServer:      map[string]string{"gnmi_gnoi_gnsi": "mgmt_junos", "p4rt": "mgmt_junos"},
			enabledByServer: map[string]bool{"gnmi_gnoi_gnsi": true, "p4rt": true},
			defaultNI:       "DEFAULT",
			want:            []string{"mgmt_junos"},
		},
		{
			desc:            "cisco global-vrf alias expands to DEFAULT",
			niByServer:      map[string]string{"gnxi-default": "global-vrf", "gnxi-mgmt": "vrf-MGMT"},
			enabledByServer: map[string]bool{"gnxi-default": true, "gnxi-mgmt": true},
			defaultNI:       "DEFAULT",
			want:            []string{"DEFAULT", "global-vrf", "vrf-MGMT"},
		},
		{
			desc:            "arista lowercase default expands to default and DEFAULT",
			niByServer:      map[string]string{"default_9339": lowerDefault, "mgmt_9339": "MGMT"},
			enabledByServer: map[string]bool{"default_9339": true, "mgmt_9339": true},
			defaultNI:       lowerDefault,
			want:            []string{"DEFAULT", "MGMT", lowerDefault},
		},
		{
			desc:            "disabled server ignored",
			niByServer:      map[string]string{"active": "mgmtVrf", "disabled": "unusedVrf"},
			enabledByServer: map[string]bool{"active": true, "disabled": false},
			defaultNI:       "DEFAULT",
			want:            []string{"mgmtVrf"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got := normalizeGRPCNetworkInstances(tc.niByServer, tc.enabledByServer, tc.defaultNI)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("normalizeGRPCNetworkInstances() diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestExtractNetworkInstanceInterfaceName(t *testing.T) {
	tests := []struct {
		desc     string
		intf, id string
		want     string
	}{
		{desc: "explicit interface leaf", intf: "ae1", id: "ae1.0", want: "ae1"},
		{desc: "id fallback strips subinterface", intf: "", id: "lag1.1", want: "lag1"},
		{desc: "id fallback without dot", intf: "", id: "Bundle-Ether1", want: "Bundle-Ether1"},
		{desc: "both empty", intf: "", id: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			if got := extractNetworkInstanceInterfaceName(tc.intf, tc.id); got != tc.want {
				t.Errorf("extractNetworkInstanceInterfaceName(%q, %q) = %q, want %q", tc.intf, tc.id, got, tc.want)
			}
		})
	}
}

func TestFilterNetworkInstanceInterfaces(t *testing.T) {
	lowerDefault := strings.ToLower("DEFAULT")
	tests := []struct {
		desc      string
		entries   []networkInstanceInterfaceEntry
		wantNIs   []string
		testPorts map[string]bool
		want      map[string]bool
	}{
		{
			desc: "matches DEFAULT while ignoring absent aliases and unrelated VRFs",
			entries: []networkInstanceInterfaceEntry{
				{ni: "DEFAULT", intf: "Bundle-Ether1", id: "Bundle-Ether1", pathID: "Bundle-Ether1"},
				{ni: "DEFAULT", intf: "Loopback0", id: "Loopback0", pathID: "Loopback0"},
				{ni: "otherVrf", intf: "Bundle-Ether9", id: "Bundle-Ether9", pathID: "Bundle-Ether9"},
				{ni: "**iid", intf: "Null0", id: "Null0", pathID: "Null0"},
				{ni: "", intf: "Bundle-Ether8", id: "Bundle-Ether8", pathID: "Bundle-Ether8"},
			},
			wantNIs: []string{"DEFAULT", "global-vrf", "vrf-MGMT"},
			want:    map[string]bool{"Bundle-Ether1": true, "Loopback0": true},
		},
		{
			desc: "matches lowercase default alias when DEFAULT is absent",
			entries: []networkInstanceInterfaceEntry{
				{ni: lowerDefault, intf: "Port-Channel1", id: "Port-Channel1.0"},
				{ni: "MGMT", intf: "Management1", id: "Management1"},
				{ni: "custVrf", intf: "Ethernet5", id: "Ethernet5"},
			},
			wantNIs: []string{"DEFAULT", "MGMT", lowerDefault},
			want:    map[string]bool{"Port-Channel1": true, "Management1": true},
		},
		{
			desc: "prefers interface leaf over id and pathID and excludes test ports",
			entries: []networkInstanceInterfaceEntry{
				{ni: "mgmtVrf", intf: "ae1", id: "ae1.0", pathID: "ignored.0"},
				{ni: "mgmtVrf", id: "lag1.1", pathID: "ignored.1"},
				{ni: "mgmtVrf", pathID: "lag2.1"},
				{ni: "mgmtVrf"},
				{ni: "mgmtVrf", intf: "et-0/0/0", id: "et-0/0/0.0"},
				{ni: "mgmtVrf", id: "et-0/0/1.0"},
			},
			wantNIs:   []string{"mgmtVrf"},
			testPorts: map[string]bool{"et-0/0/0": true, "et-0/0/1": true},
			want:      map[string]bool{"ae1": true, "lag1": true, "lag2": true},
		},
		{
			desc: "empty wantNIs returns empty map",
			entries: []networkInstanceInterfaceEntry{
				{ni: "DEFAULT", intf: "ae1", id: "ae1.0"},
			},
			want: map[string]bool{},
		},
		{
			desc: "unmatched and empty NI names return empty map",
			entries: []networkInstanceInterfaceEntry{
				{ni: "", intf: "ae1", id: "ae1.0"},
				{ni: "otherVrf", intf: "ae2", id: "ae2.0"},
			},
			wantNIs: []string{"", "global-vrf"},
			want:    map[string]bool{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got := filterNetworkInstanceInterfaces(tc.entries, tc.wantNIs, tc.testPorts)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("filterNetworkInstanceInterfaces() diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestClassifyManagementLinecards(t *testing.T) {
	compTypes := map[string]oc.Component_Type_Union{
		"FPC0":             oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD,
		"FPC1":             oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD,
		"FPC3":             oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD,
		"RE0":              oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD,
		"FPC0:PIC0":        oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FRU,
		"FPC1:PIC0":        oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FRU,
		"FPC0:PIC0:NPU4":   oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT,
		"FPC1:PIC0:NPU4":   oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT,
		"FPC0:PIC0:PORT35": oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT,
		"FPC1:PIC0:PORT35": oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT,
		"Mgmt0-Port":       oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_PORT,
	}
	compParents := map[string]string{
		"FPC0:PIC0:PORT35": "FPC0:PIC0:NPU4",
		"FPC0:PIC0:NPU4":   "FPC0:PIC0",
		"FPC0:PIC0":        "FPC0",
		"FPC1:PIC0:PORT35": "FPC1:PIC0:NPU4",
		"FPC1:PIC0:NPU4":   "FPC1:PIC0",
		"FPC1:PIC0":        "FPC1",
		"Mgmt0-Port":       "RE0",
	}
	hwPortByIntf := map[string]string{
		"et-0/0/35": "FPC0:PIC0:PORT35",
		"et-1/0/35": "FPC1:PIC0:PORT35",
		"mgmt0":     "Mgmt0-Port",
	}

	t.Run("sole active uplink on FPC0 while FPC1 uplink is down", func(t *testing.T) {
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "et-1/0/35", parentAgg: "ae2"},
			{physPort: "mgmt0"},
			{physPort: "lo0"},
		}
		operStatus := map[string]oc.E_Interface_OperStatus{
			"ae1":       oc.Interface_OperStatus_UP,
			"et-0/0/35": oc.Interface_OperStatus_UP,
			"ae2":       oc.Interface_OperStatus_DOWN,
			"et-1/0/35": oc.Interface_OperStatus_DOWN,
			"mgmt0":     oc.Interface_OperStatus_UP,
		}
		got := classifyManagementLinecards(uplinks, operStatus, hwPortByIntf, compTypes, compParents)
		want := &ManagementLinecardState{
			Active:     map[string][]string{"FPC0": {"et-0/0/35"}},
			Configured: map[string][]string{"FPC0": {"et-0/0/35"}, "FPC1": {"et-1/0/35"}},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("classifyManagementLinecards() diff (-want +got):\n%s", diff)
		}
		if !got.IsSoleActiveLinecard("FPC0") {
			t.Error("IsSoleActiveLinecard(FPC0) = false, want true")
		}
		if _, safe := got.DisableSafetyRank("FPC0"); safe {
			t.Error("DisableSafetyRank(FPC0) safe = true, want false")
		}
		if rank, safe := got.DisableSafetyRank("FPC1"); !safe || rank != 1 {
			t.Errorf("DisableSafetyRank(FPC1) = (%d, %v), want (1, true)", rank, safe)
		}
		if rank, safe := got.DisableSafetyRank("FPC3"); !safe || rank != 0 {
			t.Errorf("DisableSafetyRank(FPC3) = (%d, %v), want (0, true)", rank, safe)
		}
	})

	t.Run("redundant uplinks on FPC0 and FPC1", func(t *testing.T) {
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "et-1/0/35", parentAgg: "ae2"},
		}
		operStatus := map[string]oc.E_Interface_OperStatus{
			"ae1":       oc.Interface_OperStatus_UP,
			"et-0/0/35": oc.Interface_OperStatus_UP,
			"ae2":       oc.Interface_OperStatus_UP,
			"et-1/0/35": oc.Interface_OperStatus_UP,
		}
		got := classifyManagementLinecards(uplinks, operStatus, hwPortByIntf, compTypes, compParents)
		if got.IsSoleActiveLinecard("FPC0") || got.IsSoleActiveLinecard("FPC1") {
			t.Errorf("IsSoleActiveLinecard should be false with redundant uplinks: %+v", got)
		}
		if rank, safe := got.DisableSafetyRank("FPC0"); !safe || rank != 2 {
			t.Errorf("DisableSafetyRank(FPC0) = (%d, %v), want (2, true)", rank, safe)
		}
		if rank, safe := got.DisableSafetyRank("FPC3"); !safe || rank != 0 {
			t.Errorf("DisableSafetyRank(FPC3) = (%d, %v), want (0, true)", rank, safe)
		}
	})

	t.Run("member physically UP but parent LAG DOWN is not active", func(t *testing.T) {
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "et-1/0/35", parentAgg: "ae2"},
		}
		operStatus := map[string]oc.E_Interface_OperStatus{
			"ae1":       oc.Interface_OperStatus_UP,
			"et-0/0/35": oc.Interface_OperStatus_UP,
			"ae2":       oc.Interface_OperStatus_DOWN,
			"et-1/0/35": oc.Interface_OperStatus_UP,
		}
		got := classifyManagementLinecards(uplinks, operStatus, hwPortByIntf, compTypes, compParents)
		if !got.IsSoleActiveLinecard("FPC0") {
			t.Errorf("IsSoleActiveLinecard(FPC0) = false, want true (ae2 is DOWN): %+v", got)
		}
	})

	t.Run("pure out-of-band management leaves all linecards rank 0", func(t *testing.T) {
		uplinks := []inBandUplink{{physPort: "mgmt0"}}
		operStatus := map[string]oc.E_Interface_OperStatus{"mgmt0": oc.Interface_OperStatus_UP}
		got := classifyManagementLinecards(uplinks, operStatus, hwPortByIntf, compTypes, compParents)
		if rank, safe := got.DisableSafetyRank("FPC0"); !safe || rank != 0 {
			t.Errorf("DisableSafetyRank(FPC0) = (%d, %v), want (0, true)", rank, safe)
		}
	})

	t.Run("configured uplinks with no active linecard fail closed", func(t *testing.T) {
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "et-1/0/35", parentAgg: "ae2"},
		}
		operStatus := map[string]oc.E_Interface_OperStatus{
			"ae1":       oc.Interface_OperStatus_DOWN,
			"et-0/0/35": oc.Interface_OperStatus_DOWN,
			"ae2":       oc.Interface_OperStatus_UNSET,
			"et-1/0/35": oc.Interface_OperStatus_UNSET,
		}
		got := classifyManagementLinecards(uplinks, operStatus, hwPortByIntf, compTypes, compParents)
		for _, lc := range []string{"FPC0", "FPC1"} {
			if _, safe := got.DisableSafetyRank(lc); safe {
				t.Errorf("DisableSafetyRank(%s) safe = true, want false when no other linecard is active: %+v", lc, got)
			}
		}
		if rank, safe := got.DisableSafetyRank("FPC3"); !safe || rank != 0 {
			t.Errorf("DisableSafetyRank(FPC3) = (%d, %v), want (0, true)", rank, safe)
		}
	})

	t.Run("single configured uplink with empty oper-status fails closed", func(t *testing.T) {
		uplinks := []inBandUplink{{physPort: "et-0/0/35", parentAgg: "ae1"}}
		got := classifyManagementLinecards(uplinks, nil, hwPortByIntf, compTypes, compParents)
		if _, safe := got.DisableSafetyRank("FPC0"); safe {
			t.Errorf("DisableSafetyRank(FPC0) safe = true, want false: %+v", got)
		}
	})

	t.Run("empty active slice does not count as another active linecard", func(t *testing.T) {
		state := &ManagementLinecardState{
			Active:     map[string][]string{"FPC0": {"et-0/0/35"}, "FPC1": {}},
			Configured: map[string][]string{"FPC0": {"et-0/0/35"}, "FPC1": {"et-1/0/35"}},
		}
		if !state.IsSoleActiveLinecard("FPC0") {
			t.Error("IsSoleActiveLinecard(FPC0) = false, want true")
		}
		if _, safe := state.DisableSafetyRank("FPC0"); safe {
			t.Error("DisableSafetyRank(FPC0) safe = true, want false")
		}
		if rank, safe := state.DisableSafetyRank("FPC1"); !safe || rank != 1 {
			t.Errorf("DisableSafetyRank(FPC1) = (%d, %v), want (1, true)", rank, safe)
		}
	})

	t.Run("nil state fails closed", func(t *testing.T) {
		var state *ManagementLinecardState
		if state.IsSoleActiveLinecard("FPC0") {
			t.Error("(*ManagementLinecardState)(nil).IsSoleActiveLinecard(FPC0) = true, want false")
		}
		if _, safe := state.DisableSafetyRank("FPC0"); safe {
			t.Error("(*ManagementLinecardState)(nil).DisableSafetyRank(FPC0) safe = true, want false")
		}
	})
}

func TestFetchUplinkStateWith(t *testing.T) {
	t.Run("empty uplinks performs no lookups", func(t *testing.T) {
		called := false
		oper, hw, err := fetchUplinkStateWith(t, []inBandUplink{{}}, uplinkStateFetcher{
			lookupBatch: func(_, _ []string) (*oc.Root, error) {
				called = true
				return nil, nil
			},
		})
		if err != nil {
			t.Fatalf("fetchUplinkStateWith() unexpected error: %v", err)
		}
		if called {
			t.Error("lookupBatch called for empty uplinks")
		}
		if len(oper) != 0 || len(hw) != 0 {
			t.Errorf("got oper=%v hw=%v, want empty maps", oper, hw)
		}
	})

	t.Run("batch success skips per-interface fallback", func(t *testing.T) {
		root := &oc.Root{}
		et0 := root.GetOrCreateInterface("et-0/0/35")
		et0.SetOperStatus(oc.Interface_OperStatus_UP)
		et0.SetHardwarePort("FPC0:PIC0:PORT35")
		root.GetOrCreateInterface("ae1").SetOperStatus(oc.Interface_OperStatus_UP)
		root.GetOrCreateInterface("lo0").SetOperStatus(oc.Interface_OperStatus_UP)

		fallbackCalled := false
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "lo0"},
		}
		oper, hw, err := fetchUplinkStateWith(t, uplinks, uplinkStateFetcher{
			lookupBatch: func(physNames, aggOnlyNames []string) (*oc.Root, error) {
				if diff := cmp.Diff([]string{"et-0/0/35", "lo0"}, physNames); diff != "" {
					t.Errorf("physNames diff (-want +got):\n%s", diff)
				}
				if diff := cmp.Diff([]string{"ae1"}, aggOnlyNames); diff != "" {
					t.Errorf("aggOnlyNames diff (-want +got):\n%s", diff)
				}
				return root, nil
			},
			lookupOperStatus: func(string) (oc.E_Interface_OperStatus, bool, error) {
				fallbackCalled = true
				return oc.Interface_OperStatus_UNSET, false, nil
			},
			lookupHWPort: func(string) (string, bool, error) {
				fallbackCalled = true
				return "", false, nil
			},
		})
		if err != nil {
			t.Fatalf("fetchUplinkStateWith() unexpected error: %v", err)
		}
		if fallbackCalled {
			t.Error("per-interface fallback called when batch succeeded")
		}
		wantOper := map[string]oc.E_Interface_OperStatus{
			"et-0/0/35": oc.Interface_OperStatus_UP,
			"ae1":       oc.Interface_OperStatus_UP,
			"lo0":       oc.Interface_OperStatus_UP,
		}
		wantHW := map[string]string{"et-0/0/35": "FPC0:PIC0:PORT35"}
		if diff := cmp.Diff(wantOper, oper); diff != "" {
			t.Errorf("operStatus diff (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(wantHW, hw); diff != "" {
			t.Errorf("hwPortByIntf diff (-want +got):\n%s", diff)
		}
	})

	t.Run("batch failure falls back to per-interface lookups and succeeds", func(t *testing.T) {
		operCalls := make(map[string]int)
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "ae1"},
			{physPort: "lo0"},
		}
		oper, hw, err := fetchUplinkStateWith(t, uplinks, uplinkStateFetcher{
			lookupBatch: func(_, _ []string) (*oc.Root, error) {
				return nil, errors.New("batch unsupported")
			},
			lookupOperStatus: func(name string) (oc.E_Interface_OperStatus, bool, error) {
				operCalls[name]++
				return oc.Interface_OperStatus_UP, true, nil
			},
			lookupHWPort: func(name string) (string, bool, error) {
				if name == "et-0/0/35" {
					return "FPC0:PIC0:PORT35", true, nil
				}
				return "", false, nil
			},
		})
		if err != nil {
			t.Fatalf("fetchUplinkStateWith() unexpected error: %v", err)
		}
		if operCalls["ae1"] != 1 {
			t.Errorf("ae1 oper-status queried %d times, want 1", operCalls["ae1"])
		}
		wantOper := map[string]oc.E_Interface_OperStatus{
			"et-0/0/35": oc.Interface_OperStatus_UP,
			"ae1":       oc.Interface_OperStatus_UP,
			"lo0":       oc.Interface_OperStatus_UP,
		}
		wantHW := map[string]string{"et-0/0/35": "FPC0:PIC0:PORT35"}
		if diff := cmp.Diff(wantOper, oper); diff != "" {
			t.Errorf("operStatus diff (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(wantHW, hw); diff != "" {
			t.Errorf("hwPortByIntf diff (-want +got):\n%s", diff)
		}
	})

	t.Run("batch failure surfaces per-interface lookup errors", func(t *testing.T) {
		errOper := errors.New("oper unavailable")
		errHW := errors.New("hw unavailable")
		errAgg := errors.New("agg unavailable")
		uplinks := []inBandUplink{
			{physPort: "et-0/0/35", parentAgg: "ae1"},
			{physPort: "et-1/0/35", parentAgg: "ae2"},
		}
		_, _, err := fetchUplinkStateWith(t, uplinks, uplinkStateFetcher{
			lookupBatch: func(_, _ []string) (*oc.Root, error) {
				return nil, errors.New("batch failed")
			},
			lookupOperStatus: func(name string) (oc.E_Interface_OperStatus, bool, error) {
				switch name {
				case "et-0/0/35":
					return oc.Interface_OperStatus_UNSET, false, errOper
				case "ae2":
					return oc.Interface_OperStatus_UNSET, false, errAgg
				default:
					return oc.Interface_OperStatus_UP, true, nil
				}
			},
			lookupHWPort: func(name string) (string, bool, error) {
				if name == "et-1/0/35" {
					return "", false, errHW
				}
				return "FPC0:PIC0:PORT35", true, nil
			},
		})
		for _, wantErr := range []error{errOper, errHW, errAgg} {
			if !errors.Is(err, wantErr) {
				t.Errorf("fetchUplinkStateWith() error = %v, want wrapped %v", err, wantErr)
			}
		}
	})
}
