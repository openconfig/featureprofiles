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

package qoscfg

import (
	"slices"
	"testing"
)

func TestCleanupQosObjectOrder(t *testing.T) {
	for _, policies := range [][]string{nil, {"sp", "wrr"}} {
		var got []string
		cleanupQosObjects(nil, []string{"in.0", "out"}, policies, []string{"v4"}, []string{"fg"}, []string{"q"}, func(desc string, _ func(testing.TB)) {
			got = append(got, desc)
		})
		want := []string{"delete QoS interface in.0", "delete QoS interface out"}
		if policies != nil {
			want = append(want, "delete QoS scheduler policy sp", "delete QoS scheduler policy wrr")
		}
		want = append(want, "delete QoS classifier v4", "delete QoS forwarding group fg", "delete QoS queue q")
		if !slices.Equal(got, want) {
			t.Errorf("cleanup with policies %v: got %q, want %q", policies, got, want)
		}
	}
}

func TestSameDSCPSet(t *testing.T) {
	want := []uint8{8, 10, 9}
	got := []uint8{10, 9, 8}
	if !SameDSCPSet(got, want) || SameDSCPSet([]uint8{8, 9}, want) || SameDSCPSet([]uint8{8, 9, 9}, want) {
		t.Error("DSCP comparison must ignore order but reject missing or different values")
	}
	if !slices.Equal(got, []uint8{10, 9, 8}) || !slices.Equal(want, []uint8{8, 10, 9}) {
		t.Error("DSCP comparison modified the telemetry or expected set")
	}
}
