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
	"time"

	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestNormalizeAFTPrefix(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "ipv4_canonical", in: "198.51.100.0/24", want: "198.51.100.0/24"},
		{name: "ipv4_host_bits_masked", in: "198.51.100.1/24", want: "198.51.100.0/24"},
		{name: "ipv4_default_route", in: "0.0.0.0/0", want: "0.0.0.0/0"},
		{name: "ipv6_trailing_zero", in: "2001:db8:128:128::0/126", want: "2001:db8:128:128::/126"},
		{name: "ipv6_uppercase_and_leading_zeros", in: "2001:0DB8:0000:0000::0001/128", want: "2001:db8::1/128"},
		{name: "ipv6_default_route", in: "::0/0", want: "::/0"},
		{name: "unparseable_passthrough", in: "not-a-prefix", want: "not-a-prefix"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeAFTPrefix(tc.in); got != tc.want {
				t.Errorf("normalizeAFTPrefix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestResolveVerifyOptions(t *testing.T) {
	tests := []struct {
		name        string
		opts        []VerifyRoutesOptions
		wantTimeout time.Duration
		wantFatal   bool
	}{
		{
			name:        "defaults",
			opts:        nil,
			wantTimeout: defaultAFTRouteTimeout,
			wantFatal:   false,
		},
		{
			name:        "custom_timeout_and_fatal",
			opts:        []VerifyRoutesOptions{{Timeout: 2 * time.Minute, Fatal: true}},
			wantTimeout: 2 * time.Minute,
			wantFatal:   true,
		},
		{
			name:        "zero_timeout_keeps_default",
			opts:        []VerifyRoutesOptions{{Fatal: true}},
			wantTimeout: defaultAFTRouteTimeout,
			wantFatal:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotTimeout, gotFatal := resolveVerifyOptions(tc.opts)
			if gotTimeout != tc.wantTimeout || gotFatal != tc.wantFatal {
				t.Errorf("resolveVerifyOptions(%+v) = (%v, %v), want (%v, %v)",
					tc.opts, gotTimeout, gotFatal, tc.wantTimeout, tc.wantFatal)
			}
		})
	}
}

func TestAbsenceStreamTimeout(t *testing.T) {
	tests := []struct {
		name  string
		total time.Duration
		want  time.Duration
	}{
		{name: "non_positive", total: 0, want: 0},
		{name: "short_timeout_splits_half", total: 4 * time.Second, want: 2 * time.Second},
		{name: "exact_cap_boundary", total: 20 * time.Second, want: absenceStreamMaxSlice},
		{name: "long_timeout_capped", total: 90 * time.Second, want: absenceStreamMaxSlice},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := absenceStreamTimeout(tc.total); got != tc.want {
				t.Errorf("absenceStreamTimeout(%v) = %v, want %v", tc.total, got, tc.want)
			}
		})
	}
}

func TestIsIPv4EntryAbsent(t *testing.T) {
	tests := []struct {
		name string
		val  *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]
		want bool
	}{
		{name: "nil_value", val: nil, want: true},
		{name: "not_present", val: &ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]{}, want: true},
		{name: "present_nil_entry", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]{}).SetVal(nil), want: true},
		{name: "present_empty_skeleton", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv4Entry{}), want: true},
		{name: "present_with_prefix", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv4Entry{Prefix: ygot.String("203.0.113.3/32")}), want: false},
		{name: "present_with_nhg", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv4Entry{NextHopGroup: ygot.Uint64(42)}), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isIPv4EntryAbsent(tc.val); got != tc.want {
				t.Errorf("isIPv4EntryAbsent(%v) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestIsIPv6EntryAbsent(t *testing.T) {
	tests := []struct {
		name string
		val  *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]
		want bool
	}{
		{name: "nil_value", val: nil, want: true},
		{name: "not_present", val: &ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]{}, want: true},
		{name: "present_nil_entry", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]{}).SetVal(nil), want: true},
		{name: "present_empty_skeleton", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv6Entry{}), want: true},
		{name: "present_with_prefix", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv6Entry{Prefix: ygot.String("2001:db8::/64")}), want: false},
		{name: "present_with_nhg", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]{}).SetVal(&oc.NetworkInstance_Afts_Ipv6Entry{NextHopGroup: ygot.Uint64(7)}), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isIPv6EntryAbsent(tc.val); got != tc.want {
				t.Errorf("isIPv6EntryAbsent(%v) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
