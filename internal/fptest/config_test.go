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

package fptest

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/openconfig/ondatra/gnmi/oc"
)

func networkInstanceNames(root *oc.Root) []string {
	if root == nil {
		return nil
	}
	var names []string
	for name := range root.NetworkInstance {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func TestPruneUnpushableNetworkInstances(t *testing.T) {
	tests := []struct {
		name      string
		buildRoot func() *oc.Root
		wantNames []string
	}{
		{
			name:      "nil_root",
			buildRoot: func() *oc.Root { return nil },
			wantNames: nil,
		},
		{
			name:      "empty_root",
			buildRoot: func() *oc.Root { return &oc.Root{} },
			wantNames: nil,
		},
		{
			name: "removes_reserved_and_keeps_valid",
			buildRoot: func() *oc.Root {
				r := &oc.Root{}
				r.GetOrCreateNetworkInstance("DEFAULT")
				r.GetOrCreateNetworkInstance("VRF-1")
				r.GetOrCreateNetworkInstance("vrf-any")
				r.GetOrCreateNetworkInstance("**iid")
				return r
			},
			wantNames: []string{"DEFAULT", "VRF-1"},
		},
		{
			name: "keeps_all_when_none_reserved",
			buildRoot: func() *oc.Root {
				r := &oc.Root{}
				r.GetOrCreateNetworkInstance("DEFAULT")
				r.GetOrCreateNetworkInstance("VRF-A")
				return r
			},
			wantNames: []string{"DEFAULT", "VRF-A"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.buildRoot()
			pruneUnpushableNetworkInstances(root)
			got := networkInstanceNames(root)
			if diff := cmp.Diff(tc.wantNames, got); diff != "" {
				t.Errorf("pruneUnpushableNetworkInstances() remaining names mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPruneUnsupportedPathsPreservesReservedNetworkInstances(t *testing.T) {
	root := &oc.Root{}
	ni := root.GetOrCreateNetworkInstance("vrf-any")
	ni.GetOrCreateFdb().SetMacLearning(true)
	def := root.GetOrCreateNetworkInstance("DEFAULT")
	def.GetOrCreateFdb().SetMacLearning(true)

	pruneUnsupportedPaths(root)

	want := []string{"DEFAULT", "vrf-any"}
	if diff := cmp.Diff(want, networkInstanceNames(root)); diff != "" {
		t.Errorf("pruneUnsupportedPaths() changed network instances (-want +got):\n%s", diff)
	}
	if root.GetNetworkInstance("DEFAULT").Fdb != nil {
		t.Errorf("pruneUnsupportedPaths() did not clear DEFAULT Fdb")
	}
	if root.GetNetworkInstance("vrf-any").Fdb != nil {
		t.Errorf("pruneUnsupportedPaths() did not clear vrf-any Fdb")
	}
}
