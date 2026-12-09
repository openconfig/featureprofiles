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

package cfgplugins

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestIsAristaJ3Model(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "DCS-7808R4", want: true},
		{model: "DCS-7808R4-CH", want: true},
		{model: "DCS-7816R4", want: true},
		{model: "DCS-7816LR4", want: true},
		{model: "DCS-7280R4-36D", want: true},
		{model: "DCS-7280R4K-32PE", want: true},
		{model: "dcs-7808r4", want: true},
		{model: " DCS-7808R4 ", want: true},
		{model: "DCS-7808", want: false},
		{model: "DCS-7808-CH", want: false},
		{model: "DCS-7808R3", want: false},
		{model: "DCS-7816", want: false},
		{model: "DCS-7816-CH", want: false},
		{model: "DCS-7816L-CH", want: false},
		{model: "DCS-7280CR3K-32D4-F", want: false},
		{model: "DCS-7280DR3AK-36-F", want: false},
		{model: "DCS-7050CX3-32S", want: false},
		{model: "ceos", want: false},
		{model: "cEOSLab", want: false},
		{model: "", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.model, func(t *testing.T) {
			if got := isAristaJ3Model(tc.model); got != tc.want {
				t.Errorf("isAristaJ3Model(%q) = %v, want %v", tc.model, got, tc.want)
			}
		})
	}
}

func TestAristaStaticLSPConfigs(t *testing.T) {
	scaleParams := DecapMPLSParams{
		ScaleStaticLSP:          true,
		MplsStaticLabels:        []int{100001, 100002},
		MplsStaticLabelsForIPv6: []int{200001, 200002},
		NextHops:                []string{"169.254.0.12", "169.254.0.26"},
		NextHopsV6:              []string{"2600:2d00:0:1:8000:10:0:ca32", "2600:2d00:0:1:7000:10:0:ca32"},
	}

	tests := []struct {
		name   string
		model  string
		params DecapMPLSParams
		want   []string
	}{
		{
			name:   "non-scale J3 uses global PHP pipe mode and bare pop",
			model:  "DCS-7808R4",
			params: DecapMPLSParams{},
			want:   []string{staticLSPAristaJ3},
		},
		{
			name:   "non-scale J2C+ keeps payload-type and access-list bypass",
			model:  "DCS-7808-CH",
			params: DecapMPLSParams{},
			want:   []string{staticLSPArista},
		},
		{
			name:   "scale J3 uses global PHP pipe mode and bare pop",
			model:  "DCS-7816LR4",
			params: scaleParams,
			want: []string{
				"mpls tunnel termination php model ttl pipe dscp pipe\n" +
					"mpls static top-label 100001 169.254.0.12 pop\n" +
					"mpls static top-label 100002 169.254.0.26 pop\n",
				"mpls static top-label 200001 2600:2d00:0:1:8000:10:0:ca32 pop\n" +
					"mpls static top-label 200002 2600:2d00:0:1:7000:10:0:ca32 pop\n",
			},
		},
		{
			name:   "scale J2C+ keeps payload-type and access-list bypass",
			model:  "DCS-7280DR3AK-36-F",
			params: scaleParams,
			want: []string{
				"mpls static top-label 100001 169.254.0.12 pop payload-type ipv4 access-list bypass\n" +
					"mpls static top-label 100002 169.254.0.26 pop payload-type ipv4 access-list bypass\n",
				"mpls static top-label 200001 2600:2d00:0:1:8000:10:0:ca32 pop payload-type ipv6 access-list bypass\n" +
					"mpls static top-label 200002 2600:2d00:0:1:7000:10:0:ca32 pop payload-type ipv6 access-list bypass\n",
			},
		},
		{
			name:  "scale J3 IPv6 only prepends PHP pipe mode and omits empty IPv4 config",
			model: "DCS-7808R4",
			params: DecapMPLSParams{
				ScaleStaticLSP:          true,
				MplsStaticLabelsForIPv6: []int{200001},
				NextHopsV6:              []string{"2600:2d00:0:1:8000:10:0:ca32"},
			},
			want: []string{
				"mpls tunnel termination php model ttl pipe dscp pipe\n" +
					"mpls static top-label 200001 2600:2d00:0:1:8000:10:0:ca32 pop\n",
			},
		},
		{
			name:  "scale J2C+ IPv4 only omits empty IPv6 config",
			model: "DCS-7808-CH",
			params: DecapMPLSParams{
				ScaleStaticLSP:   true,
				MplsStaticLabels: []int{100001},
				NextHops:         []string{"169.254.0.12"},
			},
			want: []string{
				"mpls static top-label 100001 169.254.0.12 pop payload-type ipv4 access-list bypass\n",
			},
		},
		{
			name:   "scale J3 with no routes returns empty configs",
			model:  "DCS-7808R4",
			params: DecapMPLSParams{ScaleStaticLSP: true},
			want:   nil,
		},
		{
			name:  "scale mismatched label and nexthop lengths does not panic",
			model: "DCS-7808R4",
			params: DecapMPLSParams{
				ScaleStaticLSP:          true,
				MplsStaticLabels:        []int{100001},
				NextHops:                []string{"169.254.0.12", "169.254.0.26"},
				MplsStaticLabelsForIPv6: []int{200001},
				NextHopsV6:              []string{"2600:2d00:0:1:8000:10:0:ca32", "2600:2d00:0:1:7000:10:0:ca32"},
			},
			want: []string{
				"mpls tunnel termination php model ttl pipe dscp pipe\n" +
					"mpls static top-label 100001 169.254.0.12 pop\n",
				"mpls static top-label 200001 2600:2d00:0:1:8000:10:0:ca32 pop\n",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := aristaStaticLSPConfigs(tc.model, tc.params)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("aristaStaticLSPConfigs(%q, %+v) mismatch (-want +got):\n%s", tc.model, tc.params, diff)
			}
		})
	}
}
