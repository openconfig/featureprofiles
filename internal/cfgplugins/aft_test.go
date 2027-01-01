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
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestIsLabelEntryAbsent(t *testing.T) {
	const testLabel uint32 = 100
	tests := []struct {
		name string
		val  *ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]
		want bool
	}{
		{name: "nil_value", val: nil, want: true},
		{name: "not_present", val: &ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]{}, want: true},
		{name: "present_nil_entry", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]{}).SetVal(nil), want: true},
		{name: "present_empty_skeleton", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]{}).SetVal(&oc.NetworkInstance_Afts_LabelEntry{}), want: true},
		{name: "present_with_label", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]{}).SetVal(&oc.NetworkInstance_Afts_LabelEntry{Label: oc.UnionUint32(testLabel)}), want: false},
		{name: "present_with_nhg", val: (&ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]{}).SetVal(&oc.NetworkInstance_Afts_LabelEntry{NextHopGroup: ygot.Uint64(9)}), want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isLabelEntryAbsent(tc.val); got != tc.want {
				t.Errorf("isLabelEntryAbsent(%v) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}

func TestClassifyAbsenceLookup(t *testing.T) {
	unavail := status.Error(codes.Unavailable, "transient")
	tests := []struct {
		name        string
		err         error
		ctxErr      error
		entryAbsent bool
		wantAbsent  bool
		wantRetry   bool
	}{
		{name: "present", entryAbsent: false, wantAbsent: false, wantRetry: false},
		{name: "absent", entryAbsent: true, wantAbsent: true, wantRetry: false},
		{name: "not_found_direct", err: status.Error(codes.NotFound, "missing"), entryAbsent: false, wantAbsent: true, wantRetry: false},
		{name: "not_found_wrapped", err: fmt.Errorf("failed to receive: %w", status.Error(codes.NotFound, "missing")), entryAbsent: true, wantAbsent: true, wantRetry: false},
		{name: "transient_unavailable", err: fmt.Errorf("failed to receive: %w", unavail), entryAbsent: true, wantAbsent: false, wantRetry: true},
		{name: "deadline_exceeded_err", err: context.DeadlineExceeded, entryAbsent: true, wantAbsent: false, wantRetry: true},
		{name: "swallowed_deadline_exceeded", ctxErr: context.DeadlineExceeded, entryAbsent: true, wantAbsent: false, wantRetry: true},
		{name: "swallowed_canceled", ctxErr: context.Canceled, entryAbsent: true, wantAbsent: false, wantRetry: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotAbsent, gotErr := classifyAbsenceLookup(tc.err, tc.ctxErr, tc.entryAbsent)
			if gotAbsent != tc.wantAbsent || (gotErr != nil) != tc.wantRetry {
				t.Errorf("classifyAbsenceLookup(%v, %v, %v) = (%v, %v), want (%v, retry=%v)",
					tc.err, tc.ctxErr, tc.entryAbsent, gotAbsent, gotErr, tc.wantAbsent, tc.wantRetry)
			}
		})
	}
}

func TestPollRoutesAbsentWithLookup(t *testing.T) {
	t.Run("not_found_and_transient_retry", func(t *testing.T) {
		attempts := map[string]int{}
		deadline := time.Now().Add(2 * time.Second)
		routes := []aftRouteWatch{
			{route: "198.51.100.1/32", vrf: "DEFAULT", isIPv4: true},
			{route: "198.51.100.2/32", vrf: "DEFAULT", isIPv4: true},
		}
		var sawUnbounded bool
		rem := pollRoutesAbsentWithLookup(t, routes, deadline, 10*time.Millisecond, func(ctx context.Context, w aftRouteWatch) (bool, error) {
			dl, ok := ctx.Deadline()
			if !ok || dl.After(deadline) {
				sawUnbounded = true
			}
			attempts[w.route]++
			if w.route == "198.51.100.1/32" {
				return false, fmt.Errorf("wrap: %w", status.Error(codes.NotFound, "no such route"))
			}
			if attempts[w.route] == 1 {
				return true, status.Error(codes.Unavailable, "busy")
			}
			return true, nil
		})
		if sawUnbounded {
			t.Errorf("lookup context deadline exceeded overall deadline")
		}
		if len(rem) != 0 {
			t.Errorf("remaining = %+v, want empty", rem)
		}
		if attempts["198.51.100.2/32"] < 2 {
			t.Errorf("expected retry after transient error, got %d attempts", attempts["198.51.100.2/32"])
		}
	})

	t.Run("persistent_error_does_not_fatal_and_records_lastErr", func(t *testing.T) {
		deadline := time.Now().Add(60 * time.Millisecond)
		routes := []aftRouteWatch{{route: "203.0.113.1/32", vrf: "DEFAULT", isIPv4: true}}
		rem := pollRoutesAbsentWithLookup(t, routes, deadline, 10*time.Millisecond, func(_ context.Context, _ aftRouteWatch) (bool, error) {
			return true, status.Error(codes.Unavailable, "down")
		})
		if len(rem) != 1 {
			t.Fatalf("len(remaining) = %d, want 1", len(rem))
		}
		if status.Code(rem[0].lastErr) != codes.Unavailable {
			t.Errorf("lastErr = %v, want Unavailable", rem[0].lastErr)
		}
	})

	t.Run("swallowed_deadline_not_treated_as_absent", func(t *testing.T) {
		deadline := time.Now().Add(40 * time.Millisecond)
		routes := []aftRouteWatch{{route: "203.0.113.2/32", vrf: "DEFAULT", isIPv4: true}}
		rem := pollRoutesAbsentWithLookup(t, routes, deadline, 10*time.Millisecond, func(ctx context.Context, _ aftRouteWatch) (bool, error) {
			<-ctx.Done()
			// Simulate ygnmi.Lookup returning an empty Value with nil error on DeadlineExceeded.
			return true, nil
		})
		if len(rem) != 1 {
			t.Fatalf("len(remaining) = %d, want 1 (timed-out lookup must not mark route absent)", len(rem))
		}
		if !errors.Is(rem[0].lastErr, context.DeadlineExceeded) {
			t.Errorf("lastErr = %v, want context.DeadlineExceeded", rem[0].lastErr)
		}
	})

	t.Run("clears_lastErr_when_later_confirmed_present", func(t *testing.T) {
		deadline := time.Now().Add(200 * time.Millisecond)
		routes := []aftRouteWatch{{route: "203.0.113.3/32", vrf: "DEFAULT", isIPv4: true}}
		calls := 0
		rem := pollRoutesAbsentWithLookup(t, routes, deadline, 10*time.Millisecond, func(_ context.Context, _ aftRouteWatch) (bool, error) {
			calls++
			if calls == 1 {
				return true, status.Error(codes.Unavailable, "blip")
			}
			return false, nil
		})
		if calls < 2 {
			t.Fatalf("calls = %d, want >= 2", calls)
		}
		if len(rem) != 1 {
			t.Fatalf("len(remaining) = %d, want 1", len(rem))
		}
		if rem[0].lastErr != nil {
			t.Errorf("lastErr = %v, want nil after subsequent successful lookup", rem[0].lastErr)
		}
	})

	t.Run("per_lookup_capped_and_expired_deadline_skips_lookup", func(t *testing.T) {
		farDeadline := time.Now().Add(time.Minute)
		var gotCap time.Duration
		_ = pollRoutesAbsentWithLookup(t, []aftRouteWatch{{route: "198.51.100.9/32", vrf: "DEFAULT", isIPv4: true}}, farDeadline, 10*time.Millisecond, func(ctx context.Context, _ aftRouteWatch) (bool, error) {
			dl, _ := ctx.Deadline()
			gotCap = time.Until(dl)
			return true, nil
		})
		if gotCap > aftLookupTimeout+100*time.Millisecond {
			t.Errorf("per-lookup timeout = %v, want <= %v", gotCap, aftLookupTimeout)
		}

		called := false
		rem := pollRoutesAbsentWithLookup(t, []aftRouteWatch{{route: "198.51.100.10/32", vrf: "DEFAULT", isIPv4: true}}, time.Now().Add(-time.Second), 10*time.Millisecond, func(_ context.Context, _ aftRouteWatch) (bool, error) {
			called = true
			return true, nil
		})
		if called || len(rem) != 1 {
			t.Errorf("expired deadline: called=%v len(rem)=%d, want false and 1", called, len(rem))
		}
	})
}

func TestBuildNextHopTargets(t *testing.T) {
	tests := []struct {
		name    string
		want    []string
		opt     VerifyRoutesOptions
		wantLen int
		wantErr bool
	}{
		{
			name:    "empty_want",
			want:    nil,
			wantErr: true,
		},
		{
			name:    "empty_entry",
			want:    []string{"192.0.2.2", ""},
			wantErr: true,
		},
		{
			name:    "dedup_and_normalize_with_shared_maps",
			want:    []string{"2001:0DB8::0002", "2001:db8::2"},
			opt:     VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:DB8::2": "FE80::0001", "2001:db8::6": "fe80::2"}, NextHopInterfaces: map[string]string{"2001:0db8::2": "Ethernet1/1"}},
			wantLen: 1,
		},
		{
			name:    "link_local_key_ipv4",
			want:    []string{"192.0.2.2"},
			opt:     VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"192.0.2.2": "fe80::1"}},
			wantErr: true,
		},
		{
			name:    "link_local_key_already_link_local",
			want:    []string{"fe80::1"},
			opt:     VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"fe80::1": "fe80::2"}},
			wantErr: true,
		},
		{
			name:    "link_local_value_not_link_local",
			want:    []string{"2001:db8::2"},
			opt:     VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:db8::2": "2001:db8::99"}},
			wantErr: true,
		},
		{
			name:    "empty_interface_value",
			want:    []string{"2001:db8::2"},
			opt:     VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::2": ""}},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildNextHopTargets(tc.want, tc.opt)
			if (err != nil) != tc.wantErr {
				t.Fatalf("buildNextHopTargets() err = %v, wantErr = %v", err, tc.wantErr)
			}
			if !tc.wantErr && len(got) != tc.wantLen {
				t.Errorf("len(targets) = %d, want %d (%+v)", len(got), tc.wantLen, got)
			}
			if tc.name == "dedup_and_normalize_with_shared_maps" && len(got) == 1 {
				if got[0].ip != "2001:db8::2" || got[0].linkLocal != "fe80::1" || got[0].intf != "Ethernet1/1" {
					t.Errorf("normalized target = %+v, want ip=2001:db8::2 linkLocal=fe80::1 intf=Ethernet1/1", got[0])
				}
			}
		})
	}
}

func TestMatchNextHopMembers(t *testing.T) {
	tests := []struct {
		name string
		got  []observedNextHop
		want []string
		opt  VerifyRoutesOptions
		ok   bool
	}{
		{
			name: "ipv4_exact_set_match",
			got:  []observedNextHop{{ip: "192.0.2.6"}, {ip: "192.0.2.2"}},
			want: []string{"192.0.2.2", "192.0.2.6"},
			ok:   true,
		},
		{
			name: "duplicate_member_does_not_match_two_targets",
			got:  []observedNextHop{{ip: "192.0.2.2"}, {ip: "192.0.2.2"}},
			want: []string{"192.0.2.2", "192.0.2.6"},
			ok:   false,
		},
		{
			name: "duplicate_member_does_not_match_single_target",
			got:  []observedNextHop{{ip: "192.0.2.2"}, {ip: "192.0.2.2"}},
			want: []string{"192.0.2.2"},
			ok:   false,
		},
		{
			name: "extra_member_rejected",
			got:  []observedNextHop{{ip: "192.0.2.2"}, {ip: "192.0.2.6"}, {ip: "192.0.2.10"}},
			want: []string{"192.0.2.2", "192.0.2.6"},
			ok:   false,
		},
		{
			name: "missing_member_rejected",
			got:  []observedNextHop{{ip: "192.0.2.2"}},
			want: []string{"192.0.2.2", "192.0.2.6"},
			ok:   false,
		},
		{
			name: "unresolved_member_rejected",
			got:  []observedNextHop{{ip: "", intf: "Ethernet1/1"}},
			want: []string{"2001:db8::2"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::2": "Ethernet1/1"}},
			ok:   false,
		},
		{
			name: "stale_link_local_does_not_wildcard_global",
			got:  []observedNextHop{{ip: "fe80::11:1ff:fe00:1", intf: "Ethernet1/1"}},
			want: []string{"2001:db8::6"},
			ok:   false,
		},
		{
			name: "explicit_link_local_matches",
			got:  []observedNextHop{{ip: "fe80::11:1ff:fe00:1", intf: "Ethernet1/1"}},
			want: []string{"fe80::11:1ff:fe00:1"},
			ok:   true,
		},
		{
			name: "explicit_link_local_rejects_other_link_local_same_intf",
			got:  []observedNextHop{{ip: "fe80::2", intf: "Ethernet1/1"}},
			want: []string{"fe80::1"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"fe80::1": "Ethernet1/1"}},
			ok:   false,
		},
		{
			name: "mapped_link_local_matches",
			got:  []observedNextHop{{ip: "fe80::12:1ff:fe00:1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::12:1ff:fe00:1"}},
			ok:   true,
		},
		{
			name: "mapped_link_local_still_accepts_global",
			got:  []observedNextHop{{ip: "2001:db8::6"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::12:1ff:fe00:1"}},
			ok:   true,
		},
		{
			name: "mapped_link_local_rejects_stale_link_local",
			got:  []observedNextHop{{ip: "fe80::11:1ff:fe00:1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::12:1ff:fe00:1"}},
			ok:   false,
		},
		{
			name: "global_and_its_own_link_local_do_not_match_two_targets",
			got:  []observedNextHop{{ip: "2001:db8::6"}, {ip: "fe80::12:1ff:fe00:1"}},
			want: []string{"2001:db8::2", "2001:db8::6"},
			opt:  VerifyRoutesOptions{LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::12:1ff:fe00:1"}},
			ok:   false,
		},
		{
			name: "interface_ref_matches_link_local_on_expected_intf",
			got:  []observedNextHop{{ip: "fe80::12:1ff:fe00:1", intf: "Ethernet2/1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::6": "Ethernet2/1"}},
			ok:   true,
		},
		{
			name: "interface_ref_rejects_wrong_intf",
			got:  []observedNextHop{{ip: "fe80::11:1ff:fe00:1", intf: "Ethernet1/1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::6": "Ethernet2/1"}},
			ok:   false,
		},
		{
			name: "interface_ref_rejects_missing_intf",
			got:  []observedNextHop{{ip: "fe80::12:1ff:fe00:1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::6": "Ethernet2/1"}},
			ok:   false,
		},
		{
			name: "interface_ref_rejects_wrong_global_ip",
			got:  []observedNextHop{{ip: "2001:db8::99", intf: "Ethernet2/1"}},
			want: []string{"2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::6": "Ethernet2/1"}},
			ok:   false,
		},
		{
			name: "interface_ref_rejects_link_local_for_ipv4_target",
			got:  []observedNextHop{{ip: "fe80::1", intf: "Ethernet2/1"}},
			want: []string{"192.0.2.6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"192.0.2.6": "Ethernet2/1"}},
			ok:   false,
		},
		{
			name: "both_link_local_and_interface_enforced",
			got:  []observedNextHop{{ip: "fe80::99", intf: "Ethernet2/1"}},
			want: []string{"2001:db8::6"},
			opt: VerifyRoutesOptions{
				LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::12:1ff:fe00:1"},
				NextHopInterfaces: map[string]string{"2001:db8::6": "Ethernet2/1"},
			},
			ok: false,
		},
		{
			name: "same_link_local_on_distinct_interfaces_matches",
			got:  []observedNextHop{{ip: "fe80::1", intf: "Ethernet1/1"}, {ip: "fe80::1", intf: "Ethernet2/1"}},
			want: []string{"2001:db8::2", "2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::2": "Ethernet1/1", "2001:db8::6": "Ethernet2/1"}},
			ok:   true,
		},
		{
			name: "duplicate_link_local_on_shared_interface_rejected",
			got:  []observedNextHop{{ip: "fe80::1", intf: "Ethernet1/1"}, {ip: "fe80::1", intf: "Ethernet1/1"}},
			want: []string{"2001:db8::2", "2001:db8::6"},
			opt:  VerifyRoutesOptions{NextHopInterfaces: map[string]string{"2001:db8::2": "Ethernet1/1", "2001:db8::6": "Ethernet1/1"}},
			ok:   false,
		},
		{
			name: "bipartite_matching_order_independent",
			got:  []observedNextHop{{ip: "fe80::1", intf: "Ethernet1/1"}, {ip: "2001:db8::2", intf: "Ethernet1/1"}},
			want: []string{"2001:db8::2", "2001:db8::6"},
			opt: VerifyRoutesOptions{
				LinkLocalNextHops: map[string]string{"2001:db8::6": "fe80::1"},
				NextHopInterfaces: map[string]string{"2001:db8::2": "Ethernet1/1"},
			},
			ok: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			targets, err := buildNextHopTargets(tc.want, tc.opt)
			if err != nil {
				t.Fatalf("buildNextHopTargets() unexpected error: %v", err)
			}
			if got := matchNextHopMembers(tc.got, targets); got != tc.ok {
				t.Errorf("matchNextHopMembers(%v, %v) = %v, want %v", tc.got, tc.want, got, tc.ok)
			}
		})
	}
}

func TestResolveActiveNextHopGroup(t *testing.T) {
	deepChain := map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{}
	for i := uint64(1); i <= maxBackupNHGDepth+2; i++ {
		deepChain[i] = &oc.NetworkInstance_Afts_NextHopGroup{
			BackupActive:       ygot.Bool(true),
			BackupNextHopGroup: ygot.Uint64(i + 1),
		}
	}

	tests := []struct {
		name           string
		start          uint64
		table          map[uint64]*oc.NetworkInstance_Afts_NextHopGroup
		wantID         uint64
		wantNil        bool
		wantRootAbsent bool
		wantErr        bool
	}{
		{
			name:   "primary_when_backup_inactive",
			start:  10,
			table:  map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{10: {BackupActive: ygot.Bool(false), BackupNextHopGroup: ygot.Uint64(20)}, 20: {}},
			wantID: 10,
		},
		{
			name:   "follows_backup_when_active",
			start:  10,
			table:  map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{10: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(20)}, 20: {}},
			wantID: 20,
		},
		{
			name:  "follows_chained_backup",
			start: 10,
			table: map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{
				10: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(20)},
				20: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(30)},
				30: {},
			},
			wantID: 30,
		},
		{
			name:    "backup_active_without_backup_id",
			start:   10,
			table:   map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{10: {BackupActive: ygot.Bool(true)}},
			wantID:  10,
			wantNil: true,
			wantErr: true,
		},
		{
			name:  "backup_cycle_detected",
			start: 10,
			table: map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{
				10: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(20)},
				20: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(10)},
			},
			wantID:  20,
			wantNil: true,
			wantErr: true,
		},
		{
			name:    "exceeds_max_depth",
			start:   1,
			table:   deepChain,
			wantID:  maxBackupNHGDepth + 2,
			wantNil: true,
			wantErr: true,
		},
		{
			name:           "root_absent",
			start:          10,
			table:          map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{},
			wantID:         10,
			wantNil:        true,
			wantRootAbsent: true,
		},
		{
			name:    "backup_absent_not_root_absent",
			start:   10,
			table:   map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{10: {BackupActive: ygot.Bool(true), BackupNextHopGroup: ygot.Uint64(20)}},
			wantID:  20,
			wantNil: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nhg, activeID, rootAbsent, err := resolveActiveNextHopGroup(t.Context(), tc.start, func(_ context.Context, id uint64) (*oc.NetworkInstance_Afts_NextHopGroup, bool, error) {
				g, ok := tc.table[id]
				return g, ok, nil
			})
			if (err != nil) != tc.wantErr || (nhg == nil) != tc.wantNil || activeID != tc.wantID || rootAbsent != tc.wantRootAbsent {
				t.Errorf("got (nil=%v, id=%d, rootAbsent=%v, err=%v), want (nil=%v, id=%d, rootAbsent=%v, err=%v)",
					nhg == nil, activeID, rootAbsent, err, tc.wantNil, tc.wantID, tc.wantRootAbsent, tc.wantErr)
			}
		})
	}
}

func TestAwaitNextHopGroupMembersWithLookup(t *testing.T) {
	nhgs := map[uint64]*oc.NetworkInstance_Afts_NextHopGroup{
		10: {
			BackupActive:       ygot.Bool(true),
			BackupNextHopGroup: ygot.Uint64(20),
			NextHop:            map[uint64]*oc.NetworkInstance_Afts_NextHopGroup_NextHop{1: {}},
		},
		20: {
			NextHop: map[uint64]*oc.NetworkInstance_Afts_NextHopGroup_NextHop{2: {}},
		},
	}
	nhs := map[uint64]*oc.NetworkInstance_Afts_NextHop{
		1: {IpAddress: ygot.String("192.0.2.2")},
		2: {IpAddress: ygot.String("192.0.2.6"), InterfaceRef: &oc.NetworkInstance_Afts_NextHop_InterfaceRef{Interface: ygot.String("Ethernet2/1")}},
	}
	lookupNHG := func(_ context.Context, id uint64) (*oc.NetworkInstance_Afts_NextHopGroup, bool, error) {
		g, ok := nhgs[id]
		return g, ok, nil
	}
	lookupNH := func(_ context.Context, idx uint64) (*oc.NetworkInstance_Afts_NextHop, bool, error) {
		n, ok := nhs[idx]
		return n, ok, nil
	}

	backupTargets, err := buildNextHopTargets([]string{"192.0.2.6"}, VerifyRoutesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, activeID, populated, ok := awaitNextHopGroupMembersWithLookup(t, 10, backupTargets, 2*time.Second, 10*time.Millisecond, lookupNHG, lookupNH)
	if !ok || !populated || activeID != 20 {
		t.Errorf("backup match: got=(%v, activeID=%d, populated=%v, ok=%v), want activeID=20 populated=true ok=true", got, activeID, populated, ok)
	}

	primaryTargets, err := buildNextHopTargets([]string{"192.0.2.2"}, VerifyRoutesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, ok := awaitNextHopGroupMembersWithLookup(t, 10, primaryTargets, 60*time.Millisecond, 10*time.Millisecond, lookupNHG, lookupNH); ok {
		t.Errorf("expected inactive primary next-hop not to match while backup-active=true")
	}

	// Root NHG absent returns promptly without exhausting timeout.
	start := time.Now()
	if _, _, _, ok := awaitNextHopGroupMembersWithLookup(t, 99, backupTargets, 5*time.Second, 50*time.Millisecond, lookupNHG, lookupNH); ok {
		t.Errorf("expected absent NHG not to match")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("absent root NHG took %v, expected early return", elapsed)
	}
}

func aftEntryPath(elemName, prefix string) *gpb.Path {
	return &gpb.Path{
		Elem: []*gpb.PathElem{
			{Name: "network-instances"},
			{Name: "network-instance", Key: map[string]string{"name": "DEFAULT"}},
			{Name: "afts"},
			{Name: elemName, Key: map[string]string{"prefix": prefix}},
		},
	}
}

func TestUpdateSeenAFTPrefix(t *testing.T) {
	seen := map[string]struct{}{}
	bgp := oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP
	staticProto := oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC

	// Entry omitting state/prefix falls back to val.Path's "prefix" key and normalizes.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "2001:0DB8:1::0/64"), "ipv6-entry", "", false, bgp, bgp)
	if len(seen) != 1 {
		t.Fatalf("after path-key insert: seen = %v, want 1 entry", seen)
	}

	// Duplicate with canonical state/prefix does not inflate count.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "2001:db8:1::/64"), "ipv6-entry", "2001:db8:1::/64", false, bgp, bgp)
	if len(seen) != 1 {
		t.Fatalf("after duplicate insert: seen = %v, want 1 entry", seen)
	}

	// Second prefix added, then first changes origin-protocol from BGP to STATIC -> deleted.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "2001:db8:2::/64"), "ipv6-entry", "2001:db8:2::/64", false, bgp, bgp)
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "2001:db8:1::/64"), "ipv6-entry", "", false, staticProto, bgp)
	if _, ok := seen["2001:db8:1::/64"]; ok || len(seen) != 1 {
		t.Fatalf("after protocol change: seen = %v, want only 2001:db8:2::/64", seen)
	}

	// Withdrawal (absent=true, empty state/prefix) deletes using val.Path key.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "2001:0db8:2::/64"), "ipv6-entry", "", true, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET, bgp)
	if len(seen) != 0 {
		t.Fatalf("after withdrawal: seen = %v, want empty", seen)
	}

	// Wildcard or missing path key is ignored.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv6-entry", "*"), "ipv6-entry", "", false, bgp, bgp)
	updateSeenAFTPrefix(seen, nil, "ipv6-entry", "", false, bgp, bgp)
	if len(seen) != 0 {
		t.Fatalf("after wildcard/nil path: seen = %v, want empty", seen)
	}

	// UNSET wantProto counts any protocol.
	updateSeenAFTPrefix(seen, aftEntryPath("ipv4-entry", "198.51.100.0/24"), "ipv4-entry", "", false, staticProto, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET)
	if len(seen) != 1 {
		t.Fatalf("after UNSET insert: seen = %v, want 1 entry", seen)
	}
}

func TestUpdateProtocolSummaryCount(t *testing.T) {
	protoVal := func(protoKey string, count uint64, present bool) *ygnmi.Value[uint64] {
		v := &ygnmi.Value[uint64]{
			Path: &gpb.Path{
				Elem: []*gpb.PathElem{
					{Name: "protocols"},
					{Name: "protocol", Key: map[string]string{"origin-protocol": protoKey}},
					{Name: "state"},
					{Name: "counters"},
					{Name: "aft-entries"},
				},
			},
		}
		if present {
			v.SetVal(count)
		}
		return v
	}

	counts := map[string]uint64{}
	if got := updateProtocolSummaryCount(counts, protoVal("BGP", 100, true)); got != 100 {
		t.Errorf("got %d, want 100", got)
	}
	if got := updateProtocolSummaryCount(counts, protoVal("ISIS", 25, true)); got != 125 {
		t.Errorf("got %d, want 125", got)
	}
	// Module-prefixed update replaces existing BGP count rather than double-counting.
	if got := updateProtocolSummaryCount(counts, protoVal("openconfig-policy-types:BGP", 150, true)); got != 175 {
		t.Errorf("got %d, want 175", got)
	}
	// Deleted protocol counter is removed from the sum.
	if got := updateProtocolSummaryCount(counts, protoVal("ISIS", 0, false)); got != 150 {
		t.Errorf("got %d, want 150", got)
	}
	// Nil and wildcard keys are ignored.
	if got := updateProtocolSummaryCount(counts, nil); got != 150 {
		t.Errorf("nil val: got %d, want 150", got)
	}
	if got := updateProtocolSummaryCount(counts, protoVal("*", 999, true)); got != 150 {
		t.Errorf("wildcard key: got %d, want 150", got)
	}
}
