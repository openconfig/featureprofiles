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

package tescale

import (
	"testing"

	"github.com/openconfig/ondatra"
)

func TestBuildVRFConfigRepairGroups(t *testing.T) {
	for _, tt := range []struct {
		name         string
		tunnels      int
		groups       int
		wantPrefixes int
		wantGroups   int
	}{
		{name: "uneven distribution", tunnels: 20000, groups: 768, wantPrefixes: 20000, wantGroups: 768},
		{name: "more groups than tunnels", tunnels: 4, groups: 6, wantPrefixes: 4, wantGroups: 4},
		{name: "zero tunnels", groups: 2},
		{name: "negative tunnels", tunnels: -1, groups: 2},
		{name: "zero groups", tunnels: 4},
		{name: "negative groups", tunnels: 4, groups: -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configs := BuildVRFConfig(&ondatra.DUTDevice{}, nil, Param{
				V4TunnelCount:     tt.tunnels,
				V4TunnelNHGCount:  1,
				V4ReEncapNHGCount: tt.groups,
			})
			repair := configs[2]
			if got := len(repair.V4Entries); got != tt.wantPrefixes {
				t.Fatalf("repair prefix count: got %d, want %d", got, tt.wantPrefixes)
			}
			prefixesPerGroup := map[uint64]int{}
			for _, prefix := range repair.V4Entries {
				entry, err := prefix.EntryProto()
				if err != nil {
					t.Fatal(err)
				}
				prefixesPerGroup[entry.GetIpv4().GetIpv4Entry().GetNextHopGroup().GetValue()]++
			}
			if got := len(prefixesPerGroup); got != tt.wantGroups {
				t.Errorf("repair next-hop group count: got %d, want %d", got, tt.wantGroups)
			}
			for id, count := range prefixesPerGroup {
				if delta := count*tt.wantGroups - tt.wantPrefixes; delta <= -tt.wantGroups || delta >= tt.wantGroups {
					t.Errorf("next-hop group %d has %d prefixes, want an even distribution", id, count)
				}
			}
			for _, group := range configs[0].NHGs {
				entry, err := group.EntryProto()
				if err != nil {
					t.Fatal(err)
				}
				nhg := entry.GetNextHopGroup()
				if _, ok := prefixesPerGroup[nhg.GetId()]; ok {
					if got := len(nhg.GetNextHopGroup().GetNextHop()); got != 1 {
						t.Errorf("repair next-hop group %d has %d next hops, want 1", nhg.GetId(), got)
					}
					delete(prefixesPerGroup, nhg.GetId())
				}
			}
			if len(prefixesPerGroup) != 0 {
				t.Errorf("repair prefixes reference missing next-hop groups: %v", prefixesPerGroup)
			}
		})
	}
}
