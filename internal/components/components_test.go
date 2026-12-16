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
	"regexp"
	"slices"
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
