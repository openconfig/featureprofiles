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

package qos_output_queue_counters_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/metadata"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
)

func TestBindingChanges(t *testing.T) {
	const port = "port1"
	const kind = oc.Input_Classifier_Type_IPV4
	for _, tc := range []struct {
		name, existing string
		added          int
		conflict       bool
	}{
		{"same binding plus unrelated output", "v4", 0, false},
		{"disjoint binding", "", 1, false},
		{"different classifier", "existing", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, old := &oc.Qos_Interface{}, &oc.Qos_Interface{}
			want.GetOrCreateInput().GetOrCreateClassifier(kind).SetName("v4")
			old.GetOrCreateOutput().GetOrCreateQueue("keep")
			if tc.existing != "" {
				old.GetOrCreateInput().GetOrCreateClassifier(kind).SetName(tc.existing)
			}
			changes := &bindingChanges{set: &gnmi.SetBatch{}}
			err := changes.plan(port, want, old)
			if (err != nil) != tc.conflict || changes.added != tc.added {
				t.Fatalf("plan: added=%d, err=%v; want %d, conflict=%v", changes.added, err, tc.added, tc.conflict)
			}
			if err != nil && !strings.Contains(err.Error(), tc.existing) {
				t.Errorf("missing conflict detail: %v", err)
			}
			if tc.added > 0 {
				for _, batch := range []*gnmi.SetBatch{changes.set, &changes.undo} {
					got := batch.String()
					if !strings.Contains(got, "/input/classifiers/classifier") || strings.Contains(got, "/output/") {
						t.Errorf("unexpected operation: %s", got)
					}
				}
			}
			if old.GetOutput().GetQueue("keep") == nil || old.GetInput().GetClassifier(kind).GetName() != tc.existing {
				t.Error("snapshot was mutated")
			}
		})
	}
}

func TestExistingOutputBindings(t *testing.T) {
	want, old := &oc.Qos_Interface{}, &oc.Qos_Interface{}
	want.GetOrCreateOutput().GetOrCreateQueue("existing")
	want.GetOrCreateOutput().GetOrCreateQueue("new")
	want.GetOrCreateOutput().GetOrCreateSchedulerPolicy().SetName("scheduler")
	old.GetOrCreateOutput().GetOrCreateQueue("existing").SetQueueManagementProfile("retain")
	changes := &bindingChanges{set: &gnmi.SetBatch{}}
	if err := changes.plan("port2", want, old); err != nil {
		t.Fatal(err)
	}
	undo := changes.undo.String()
	if changes.added != 2 || strings.Contains(undo, "existing") || !strings.Contains(undo, "scheduler-policy/config/name") || !strings.Contains(undo, "queue[name=new]") {
		t.Errorf("unexpected cleanup: %s", undo)
	}
	old.GetOrCreateOutput().GetOrCreateSchedulerPolicy().SetName("different")
	if err := (&bindingChanges{set: &gnmi.SetBatch{}}).plan("port2", want, old); err == nil {
		t.Error("accepted conflicting scheduler")
	}
}

func TestFlowStopped(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sample *ygnmi.Value[bool]
		want   bool
	}{
		{"no update", nil, false},
		{"missing leaf", new(ygnmi.Value[bool]), false},
		{"transmitting", new(ygnmi.Value[bool]).SetVal(true), false},
		{"explicitly stopped", new(ygnmi.Value[bool]).SetVal(false), true},
	} {
		if got := flowStopped(tc.sample); got != tc.want {
			t.Errorf("%s: flowStopped() = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestQueueSnapshot(t *testing.T) {
	q := &oc.Qos_Interface_Output_Queue{}
	q.SetTransmitPkts(12)
	q.SetTransmitOctets(1200)
	q.SetDroppedPkts(0)
	if _, err := queueSnapshot(nil); err == nil {
		t.Error("missing queue accepted")
	}
	if _, err := queueSnapshot(q); err == nil || !strings.Contains(err.Error(), "dropped-octets") {
		t.Errorf("missing counter: %v", err)
	}
	q.SetDroppedOctets(0)
	if got, err := queueSnapshot(q); err != nil || got != (queueCounters[uint64]{txPkts: 12, txOctets: 1200}) {
		t.Errorf("explicit zero counters: got %+v, err %v", got, err)
	}
}

func TestNokiaPlatformSelection(t *testing.T) {
	if metadata.Get() == nil {
		if err := metadata.Init(); err != nil {
			t.Fatalf("metadata.Init(): %v", err)
		}
	}
	md := metadata.Get()
	if got, err := deviations.QOSOctetsForChassis(ondatra.CISCO, "", func() string {
		t.Fatal(`deviations.QOSOctetsForChassis(CISCO, "", ...) requested chassis telemetry, want no query`)
		return ""
	}); err != nil || got {
		t.Errorf(`deviations.QOSOctetsForChassis(CISCO, "", ...) = (%t, %v), want (false, nil)`, got, err)
	}
	for _, tc := range []struct {
		name, model    string
		matches        int
		excludesHeader bool
	}{
		{name: "j2c_plus", model: "7250 IXR-10e-gen2cp", matches: 1, excludesHeader: true},
		{name: "mixed", model: "7250 IXR-10e-gen2cp-3"},
		{name: "j3_10e", model: "7250 IXR-10e-gen3"},
		{name: "j3_18e", model: "7250 IXR-18e-gen3", matches: 1},
		{name: "x3b", model: "7250 IXR-X3b", matches: 1},
		{name: "generic", model: "7250-IXR10E", matches: 1},
		{name: "unknown", model: "unknown"},
		{name: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := deviations.QOSOctetsForChassis(ondatra.NOKIA, "26.10.1", func() string { return tc.model })
			if err != nil || got != tc.excludesHeader {
				t.Errorf(`deviations.QOSOctetsForChassis(NOKIA, "26.10.1", chassis=%q) = (%t, %v), want (%t, nil)`, tc.model, got, err, tc.excludesHeader)
			}
			matches := 0
			for _, entry := range md.GetPlatformExceptions() {
				platform := entry.GetPlatform()
				if platform.GetVendor().String() != "NOKIA" {
					continue
				}
				match, err := regexp.MatchString(platform.GetHardwareModelRegex(), tc.model)
				if err != nil {
					t.Fatal(err)
				}
				if !match {
					continue
				}
				matches++
				d := entry.GetDeviations()
				if !d.GetExplicitInterfaceInDefaultVrf() || !d.GetInterfaceEnabled() || !d.GetQosQueueRequiresId() {
					t.Error("lost common setup flags")
				}
				if d.GetQosOctets() != tc.excludesHeader {
					t.Errorf("qos_octets=%t, want %t", d.GetQosOctets(), tc.excludesHeader)
				}
			}
			if matches != tc.matches {
				t.Errorf("matched %d platform exceptions, want %d", matches, tc.matches)
			}
		})
	}
}
