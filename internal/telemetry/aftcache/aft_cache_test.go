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

package aftcache

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/openconfig/gnmi/cache"
	"google.golang.org/protobuf/encoding/prototext"

	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
)

//go:embed testdata/aft_replay.textproto
var aftReplayGolden string

func pathElem(name string, kv ...string) *gnmipb.PathElem {
	e := &gnmipb.PathElem{Name: name}
	if len(kv) > 0 {
		e.Key = make(map[string]string, len(kv)/2)
		for i := 0; i+1 < len(kv); i += 2 {
			e.Key[kv[i]] = kv[i+1]
		}
	}
	return e
}

func aftPath(ni string, elems ...*gnmipb.PathElem) []*gnmipb.PathElem {
	p := []*gnmipb.PathElem{
		pathElem("network-instances"),
		pathElem("network-instance", "name", ni),
		pathElem("afts"),
	}
	return append(p, elems...)
}

func uintUpd(val uint64, elems ...*gnmipb.PathElem) *gnmipb.Update {
	return &gnmipb.Update{
		Path: &gnmipb.Path{Elem: elems},
		Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_UintVal{UintVal: val}},
	}
}

func strUpd(val string, elems ...*gnmipb.PathElem) *gnmipb.Update {
	return &gnmipb.Update{
		Path: &gnmipb.Path{Elem: elems},
		Val:  &gnmipb.TypedValue{Value: &gnmipb.TypedValue_StringVal{StringVal: val}},
	}
}

func notif(ts int64, atomic bool, prefix []*gnmipb.PathElem, upd []*gnmipb.Update, del ...*gnmipb.Path) *gnmipb.SubscribeResponse {
	var p *gnmipb.Path
	if prefix != nil {
		p = &gnmipb.Path{
			Origin: "openconfig",
			Target: "dut",
			Elem:   prefix,
		}
	}
	return &gnmipb.SubscribeResponse{
		Response: &gnmipb.SubscribeResponse_Update{
			Update: &gnmipb.Notification{
				Timestamp: ts,
				Atomic:    atomic,
				Prefix:    p,
				Update:    upd,
				Delete:    del,
			},
		},
	}
}

func prefixNotification(ni, table, entry, prefix string, nhgID uint64, ts int64, atomic bool) *gnmipb.SubscribeResponse {
	return notif(ts, atomic,
		aftPath(ni, pathElem(table), pathElem(entry, "prefix", prefix)),
		[]*gnmipb.Update{
			strUpd(prefix, pathElem("prefix")),
			strUpd(prefix, pathElem("state"), pathElem("prefix")),
			uintUpd(nhgID, pathElem("state"), pathElem("next-hop-group")),
			strUpd("BGP", pathElem("state"), pathElem("origin-protocol")),
		},
	)
}

func nhgNotification(ni string, nhgID uint64, nhWeights map[uint64]uint64, ts int64, atomic bool) *gnmipb.SubscribeResponse {
	updates := []*gnmipb.Update{
		uintUpd(nhgID, pathElem("id")),
		uintUpd(nhgID, pathElem("state"), pathElem("id")),
	}
	for nhID, w := range nhWeights {
		idStr := fmt.Sprintf("%d", nhID)
		updates = append(updates,
			uintUpd(nhID, pathElem("next-hops"), pathElem("next-hop", "index", idStr), pathElem("state"), pathElem("index")),
			uintUpd(w, pathElem("next-hops"), pathElem("next-hop", "index", idStr), pathElem("state"), pathElem("weight")),
		)
	}
	return notif(ts, atomic,
		aftPath(ni, pathElem("next-hop-groups"), pathElem("next-hop-group", "id", fmt.Sprintf("%d", nhgID))),
		updates,
	)
}

func nhNotification(ni string, nhID uint64, ip, intf string, ts int64, atomic bool) *gnmipb.SubscribeResponse {
	return notif(ts, atomic,
		aftPath(ni, pathElem("next-hops"), pathElem("next-hop", "index", fmt.Sprintf("%d", nhID))),
		[]*gnmipb.Update{
			uintUpd(nhID, pathElem("state"), pathElem("index")),
			strUpd(ip, pathElem("state"), pathElem("ip-address")),
			strUpd(intf, pathElem("interface-ref"), pathElem("state"), pathElem("interface")),
		},
	)
}

func TestAFTCacheAtomicLifecycleAndStoppingConditions(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}

	// Add NHs, NHGs, and V4/V6 prefixes.
	for i, n := range []*gnmipb.SubscribeResponse{
		nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet3/1", 100, true),
		nhNotification("DEFAULT", 2, "192.0.2.6", "Ethernet2/1", 100, true),
		nhNotification("DEFAULT", 3, "2001:db8::2", "Ethernet3/1", 100, true),
		nhNotification("DEFAULT", 4, "fe80::200:2ff:fe02:202", "Ethernet3/1", 100, true),
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1, 2: 1}, 100, true),
		nhgNotification("DEFAULT", 20, map[uint64]uint64{3: 1}, 100, true),
		nhgNotification("DEFAULT", 30, map[uint64]uint64{4: 1}, 100, true),
		nhgNotification("DEFAULT", 99, nil, 100, true), // empty NHG like startup state
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
		prefixNotification("DEFAULT", "ipv6-unicast", "ipv6-entry", "2001:db8:1::1/128", 20, 100, true),
		prefixNotification("DEFAULT", "ipv6-unicast", "ipv6-entry", "2001:db8:2::1/128", 30, 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	// Stale update must return cache.ErrStale and not overwrite.
	staleResp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 999, 50, true)
	if err := c.addAFTNotification(staleResp); !errors.Is(err, cache.ErrStale) {
		t.Fatalf("addAFTNotification(stale ts=50) = %v, want %v", err, cache.ErrStale)
	}

	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if got := aft.Prefixes["198.51.100.1/32"]; got != 10 {
		t.Errorf("ToAFT() Prefixes[%q] = %d, want 10", "198.51.100.1/32", got)
	}
	wantNH := &aftNextHop{IP: "192.0.2.2", IntfName: "Ethernet3/1"}
	if diff := cmp.Diff(wantNH, aft.NextHops[1]); diff != "" {
		t.Errorf("ToAFT() NextHops[1] diff (-want +got):\n%s", diff)
	}

	// Verify memoized InitialSyncStoppingCondition passes for BGP prefixes.
	want := map[string]bool{"198.51.100.1/32": true, "2001:db8:1::1/128": true}
	sc := InitialSyncStoppingCondition(t, nil, want, map[string]bool{"192.0.2.2": true, "192.0.2.6": true}, map[string]bool{"2001:db8::2": true})
	done, err := sc.PeriodicFunc(ss)
	if err != nil || !done {
		t.Fatalf("InitialSyncStoppingCondition() = (%v, %v), want (true, nil)", done, err)
	}

	// Verify AssertNextHopCount.
	nhCountHook := AssertNextHopCount(t, nil, map[string]bool{"198.51.100.1/32": true}, 2)
	done, err = nhCountHook.PeriodicFunc(ss)
	if err != nil || !done {
		t.Fatalf("AssertNextHopCount(wantNHCount=2) = (%v, %v), want (true, nil)", done, err)
	}

	// Delete individual prefix and verify DeletionStoppingCondition.
	delNotif := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.1/32")}},
	)
	if err := c.addAFTNotification(delNotif); err != nil {
		t.Fatalf("addAFTNotification(delete 198.51.100.1/32) unexpected error: %v", err)
	}
	delHook := DeletionStoppingCondition(t, nil, map[string]bool{"198.51.100.1/32": true})
	done, err = delHook.PeriodicFunc(ss)
	if err != nil || !done {
		t.Fatalf("DeletionStoppingCondition(198.51.100.1/32) = (%v, %v), want (true, nil)", done, err)
	}
}

func TestAddAFTNotificationNonAtomicRejected(t *testing.T) {
	tests := []struct {
		name  string
		notif *gnmipb.SubscribeResponse
	}{
		{
			name:  "ipv4_entry",
			notif: prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "203.0.113.1/32", 42, 100, false),
		},
		{
			name:  "ipv6_entry",
			notif: prefixNotification("DEFAULT", "ipv6-unicast", "ipv6-entry", "2001:db8:2::1/128", 42, 100, false),
		},
		{
			name:  "next_hop_group",
			notif: nhgNotification("DEFAULT", 42, map[uint64]uint64{1: 1}, 100, false),
		},
		{
			name:  "next_hop",
			notif: nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, false),
		},
		{
			name: "short_prefix_non_atomic",
			notif: notif(100, false, aftPath("DEFAULT"), []*gnmipb.Update{
				strUpd("203.0.113.1/32", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "203.0.113.1/32"), pathElem("state"), pathElem("prefix")),
			}),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAFTCache("dut", "DEFAULT")
			if err := c.addAFTNotification(tc.notif); !errors.Is(err, errNonAtomicUpdate) {
				t.Errorf("addAFTNotification(%s) = %v, want %v", tc.name, err, errNonAtomicUpdate)
			}
		})
	}

	// Non-atomic updates for a different network-instance are ignored.
	c := newAFTCache("dut", "DEFAULT")
	otherNI := prefixNotification("OTHER_VRF", "ipv4-unicast", "ipv4-entry", "203.0.113.1/32", 42, 100, false)
	if err := c.addAFTNotification(otherNI); err != nil {
		t.Errorf("addAFTNotification(OTHER_VRF non-atomic) = %v, want nil", err)
	}
}

func TestAddAFTNotificationShortPrefixAtomic(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}

	// Seed initial entries with 2 NHG members and IP+Intf on NH 1.
	for i, n := range []*gnmipb.SubscribeResponse{
		nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true),
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1, 2: 1}, 100, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "203.0.113.1/32", 10, 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	// Send one short-prefix atomic notification updating prefix, NHG 10 (only
	// NH 1), and NH 1 (only IP, dropping Ethernet1). Every touched entry must be
	// replaced as a whole.
	shortAtomic := notif(200, true, aftPath("DEFAULT"), []*gnmipb.Update{
		strUpd("203.0.113.1/32", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "203.0.113.1/32"), pathElem("state"), pathElem("prefix")),
		uintUpd(10, pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "203.0.113.1/32"), pathElem("state"), pathElem("next-hop-group")),
		uintUpd(10, pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10"), pathElem("state"), pathElem("id")),
		uintUpd(1, pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10"), pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("index")),
		uintUpd(1, pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10"), pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("weight")),
		uintUpd(1, pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("index")),
		strUpd("192.0.2.9", pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("ip-address")),
	})
	if err := c.addAFTNotification(shortAtomic); err != nil {
		t.Fatalf("addAFTNotification(shortAtomic) unexpected error: %v", err)
	}
	if c.shortPrefixAtomicCount != 1 {
		t.Errorf("shortPrefixAtomicCount = %d, want 1", c.shortPrefixAtomicCount)
	}
	c.logMetadata(t, ss.start, "[test]")

	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if got := aft.Prefixes["203.0.113.1/32"]; got != 10 {
		t.Errorf("ToAFT() Prefixes[%q] = %d, want 10", "203.0.113.1/32", got)
	}
	wantNHG := &aftNextHopGroup{NHIDs: []uint64{1}, NHWeights: map[uint64]uint64{1: 1}}
	if diff := cmp.Diff(wantNHG, aft.NextHopGroups[10]); diff != "" {
		t.Errorf("ToAFT() NextHopGroups[10] diff (-want +got):\n%s", diff)
	}
	wantNH := &aftNextHop{IP: "192.0.2.9"}
	if diff := cmp.Diff(wantNH, aft.NextHops[1]); diff != "" {
		t.Errorf("ToAFT() NextHops[1] diff (-want +got):\n%s", diff)
	}
}

func TestAddAFTNotificationEmptyPrefixAtomic(t *testing.T) {
	tests := []struct {
		name         string
		resp         *gnmipb.SubscribeResponse
		wantPrefixes map[string]uint64
	}{
		{
			name: "single_entry_nil_prefix",
			resp: notif(100, true, nil, []*gnmipb.Update{
				strUpd("198.51.100.10/32", aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.10/32"), pathElem("state"), pathElem("prefix"))...),
				uintUpd(10, aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.10/32"), pathElem("state"), pathElem("next-hop-group"))...),
			}),
			wantPrefixes: map[string]uint64{"198.51.100.10/32": 10},
		},
		{
			name: "single_entry_empty_prefix_elems",
			resp: notif(100, true, []*gnmipb.PathElem{}, []*gnmipb.Update{
				strUpd("2001:db8:1::10/128", aftPath("DEFAULT", pathElem("ipv6-unicast"), pathElem("ipv6-entry", "prefix", "2001:db8:1::10/128"), pathElem("state"), pathElem("prefix"))...),
				uintUpd(20, aftPath("DEFAULT", pathElem("ipv6-unicast"), pathElem("ipv6-entry", "prefix", "2001:db8:1::10/128"), pathElem("state"), pathElem("next-hop-group"))...),
			}),
			wantPrefixes: map[string]uint64{"2001:db8:1::10/128": 20},
		},
		{
			name: "multi_entry_and_mixed_vrf_nil_prefix",
			resp: notif(100, true, nil, []*gnmipb.Update{
				strUpd("198.51.100.11/32", aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.11/32"), pathElem("state"), pathElem("prefix"))...),
				uintUpd(11, aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.11/32"), pathElem("state"), pathElem("next-hop-group"))...),
				strUpd("198.51.100.12/32", aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.12/32"), pathElem("state"), pathElem("prefix"))...),
				uintUpd(12, aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.12/32"), pathElem("state"), pathElem("next-hop-group"))...),
				strUpd("203.0.113.99/32", aftPath("OTHER_VRF", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "203.0.113.99/32"), pathElem("state"), pathElem("prefix"))...),
				uintUpd(99, aftPath("OTHER_VRF", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "203.0.113.99/32"), pathElem("state"), pathElem("next-hop-group"))...),
			}),
			wantPrefixes: map[string]uint64{
				"198.51.100.11/32": 11,
				"198.51.100.12/32": 12,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAFTCache("dut", "DEFAULT")
			ss := &AFTStreamSession{Cache: c, start: time.Now()}
			if err := c.addAFTNotification(tc.resp); err != nil {
				t.Fatalf("addAFTNotification(%s) unexpected error: %v", tc.name, err)
			}
			if c.shortPrefixAtomicCount != 1 {
				t.Errorf("shortPrefixAtomicCount = %d, want 1", c.shortPrefixAtomicCount)
			}
			aft, err := ss.ToAFT(t, nil)
			if err != nil {
				t.Fatalf("ToAFT() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tc.wantPrefixes, aft.Prefixes); diff != "" {
				t.Errorf("ToAFT() Prefixes diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAFTCacheAtomicReplaceAndDeleteSemantics(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}

	for i, n := range []*gnmipb.SubscribeResponse{
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.5/32", 10, 100, true),
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1, 2: 1}, 100, true),
		nhNotification("DEFAULT", 7, "192.0.2.7", "Ethernet7/1", 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	// 1. Atomic update replaces the entire NHG entry without retaining stale
	// members.
	if err := c.addAFTNotification(nhgNotification("DEFAULT", 10, map[uint64]uint64{3: 1}, 150, true)); err != nil {
		t.Fatalf("addAFTNotification(atomic NHG 10 replace) unexpected error: %v", err)
	}
	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	wantNHG := &aftNextHopGroup{NHIDs: []uint64{3}, NHWeights: map[uint64]uint64{3: 1}}
	if diff := cmp.Diff(wantNHG, aft.NextHopGroups[10]); diff != "" {
		t.Errorf("ToAFT() NextHopGroups[10] diff (-want +got):\n%s", diff)
	}

	// 2. Stale sub-entry delete (ts 50 < 100) must not remove entries.
	staleDel := notif(50, false,
		aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.5/32")),
		nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("state"), pathElem("origin-protocol")}},
	)
	if err := c.addAFTNotification(staleDel); err != nil {
		t.Fatalf("addAFTNotification(staleDel ts=50) unexpected error: %v", err)
	}
	aft, err = ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if got := aft.Prefixes["198.51.100.5/32"]; got != 10 {
		t.Errorf("ToAFT() after stale delete Prefixes[%q] = %d, want 10", "198.51.100.5/32", got)
	}

	// 3. Per gNMI spec Section 2.1.1, any delete below an atomic entry key
	// removes the whole entry.
	subEntryDels := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.5/32"), pathElem("state"), pathElem("origin-protocol")}},
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10"), pathElem("next-hops"), pathElem("next-hop", "index", "3"), pathElem("state"), pathElem("weight")}},
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("next-hops"), pathElem("next-hop", "index", "7"), pathElem("state"), pathElem("ip-address")}},
	)
	if err := c.addAFTNotification(subEntryDels); err != nil {
		t.Fatalf("addAFTNotification(subEntryDels) unexpected error: %v", err)
	}
	aft, err = ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if _, ok := aft.Prefixes["198.51.100.5/32"]; ok {
		t.Errorf("ToAFT() after sub-entry delete still contains prefix %q", "198.51.100.5/32")
	}
	if _, ok := aft.NextHopGroups[10]; ok {
		t.Errorf("ToAFT() after sub-entry delete still contains NHG 10")
	}
	if _, ok := aft.NextHops[7]; ok {
		t.Errorf("ToAFT() after sub-entry delete still contains NH 7")
	}

	// 4. Atomic delete is rejected.
	atomicDel := notif(400, true, nil, nil, &gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("afts")}})
	if err := c.addAFTNotification(atomicDel); err == nil {
		t.Errorf("addAFTNotification(atomic delete) = nil, want non-nil error")
	}
}

func TestApplyDeletesWildcardAndTableGuard(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	for _, p := range []string{"198.51.100.1/32", "198.51.100.2/32"} {
		if err := c.addAFTNotification(prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", p, 10, 100, true)); err != nil {
			t.Fatalf("addAFTNotification(%s) unexpected error: %v", p, err)
		}
	}

	// Non-entry child under ipv4-unicast must not wipe the table.
	nonEntryDel := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("state")}},
	)
	if err := c.addAFTNotification(nonEntryDel); err != nil {
		t.Fatalf("addAFTNotification(nonEntryDel) unexpected error: %v", err)
	}
	if len(c.prefixesV4) != 2 {
		t.Fatalf("len(prefixesV4) after non-entry delete = %d, want 2", len(c.prefixesV4))
	}

	// Wildcard key ipv4-entry[prefix=*] clears the table cleanly.
	wildcardKeyDel := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "*")}},
	)
	if err := c.addAFTNotification(wildcardKeyDel); err != nil {
		t.Fatalf("addAFTNotification(wildcardKeyDel) unexpected error: %v", err)
	}
	if len(c.prefixesV4) != 0 {
		t.Errorf("len(prefixesV4) after wildcard key delete = %d, want 0", len(c.prefixesV4))
	}

	// Wildcard network-instance[name=*] ancestor delete clears all tables.
	if err := c.addAFTNotification(prefixNotification("DEFAULT", "ipv6-unicast", "ipv6-entry", "2001:db8:1::1/128", 20, 300, true)); err != nil {
		t.Fatalf("addAFTNotification(v6) unexpected error: %v", err)
	}
	wildcardNIDel := notif(400, false, nil, nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("network-instances"), pathElem("network-instance", "name", "*")}},
	)
	if err := c.addAFTNotification(wildcardNIDel); err != nil {
		t.Fatalf("addAFTNotification(wildcardNIDel) unexpected error: %v", err)
	}
	if len(c.prefixesV6) != 0 {
		t.Errorf("len(prefixesV6) after wildcard NI delete = %d, want 0", len(c.prefixesV6))
	}
}

func TestAFTCacheMassDeleteCompaction(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	const bgpCount = mapCompactMinPeak + 100
	const connectedCount = 5

	// Seed connected routes (kept) plus >4096 BGP routes (later withdrawn).
	for i := 0; i < connectedCount; i++ {
		p := fmt.Sprintf("192.0.2.%d/32", i+1)
		if err := c.addAFTNotification(prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", p, 1, 100, true)); err != nil {
			t.Fatalf("addAFTNotification(connected %s) unexpected error: %v", p, err)
		}
	}
	resp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "", 10, 100, true)
	prefixKey := resp.GetUpdate().GetPrefix().GetElem()[4].GetKey()
	prefixVal := resp.GetUpdate().GetUpdate()[0].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	statePrefixVal := resp.GetUpdate().GetUpdate()[1].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	for i := 0; i < bgpCount; i++ {
		p := fmt.Sprintf("100.64.%d.%d/32", (i>>8)&0xff, i&0xff)
		prefixKey["prefix"], prefixVal.StringVal, statePrefixVal.StringVal = p, p, p
		if err := c.addAFTNotification(resp); err != nil {
			t.Fatalf("addAFTNotification(%s) unexpected error: %v", p, err)
		}
	}
	if c.peakV4 != bgpCount+connectedCount {
		t.Fatalf("peakV4 = %d, want %d", c.peakV4, bgpCount+connectedCount)
	}

	// Withdraw all BGP routes individually while keeping the 5 connected routes
	// (matching real router Step 3 behavior).
	delResp := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "")}},
	)
	delKey := delResp.GetUpdate().GetDelete()[0].GetElem()[1].GetKey()
	for i := 0; i < bgpCount; i++ {
		delKey["prefix"] = fmt.Sprintf("100.64.%d.%d/32", (i>>8)&0xff, i&0xff)
		if err := c.addAFTNotification(delResp); err != nil {
			t.Fatalf("addAFTNotification(delete %d) unexpected error: %v", i, err)
		}
	}
	if len(c.prefixesV4) != connectedCount {
		t.Errorf("len(prefixesV4) = %d, want %d", len(c.prefixesV4), connectedCount)
	}
	if c.peakV4 > (bgpCount+connectedCount)/8 {
		t.Errorf("peakV4 = %d after mass delete, expected compaction to shrink peakV4 <= %d", c.peakV4, (bgpCount+connectedCount)/8)
	}
	for i := 0; i < connectedCount; i++ {
		p := fmt.Sprintf("192.0.2.%d/32", i+1)
		if _, ok := c.prefixesV4[p]; !ok {
			t.Errorf("connected prefix %s missing after compaction", p)
		}
	}
}

func TestToAFTDeepCopiesConditionals(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	c.nextHopGroups[10] = nhgRecord{
		ts: 100,
		data: &aftNextHopGroup{
			NHIDs:     []uint64{},
			NHWeights: map[uint64]uint64{},
			Conditionals: []*aftNextHopGroupConditional{
				{NHGID: 20, DSCP: []uint8{10, 18}},
			},
		},
	}
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	aft.NextHopGroups[10].Conditionals[0].NHGID = 999
	aft.NextHopGroups[10].Conditionals[0].DSCP[0] = 63

	if got := c.nextHopGroups[10].data.Conditionals[0].NHGID; got != 20 {
		t.Errorf("cache Conditionals[0].NHGID mutated to %d, want 20", got)
	}
	if got := c.nextHopGroups[10].data.Conditionals[0].DSCP[0]; got != 10 {
		t.Errorf("cache Conditionals[0].DSCP[0] mutated to %d, want 10", got)
	}
}

func TestAFTDataFilterByPrefixes(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	for i, n := range []*gnmipb.SubscribeResponse{
		nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true),
		nhNotification("DEFAULT", 2, "192.0.2.6", "Ethernet2", 100, true),
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true),
		nhgNotification("DEFAULT", 20, map[uint64]uint64{2: 1}, 100, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.2/32", 20, 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	got := aft.FilterByPrefixes(map[string]bool{
		"198.51.100.1/32":  true,
		"198.51.100.99/32": true, // absent prefix should be ignored
	})
	want := &AFTData{
		Prefixes: map[string]uint64{"198.51.100.1/32": 10},
		NextHopGroups: map[uint64]*aftNextHopGroup{
			10: {NHIDs: []uint64{1}, NHWeights: map[uint64]uint64{1: 1}},
		},
		NextHops: map[uint64]*aftNextHop{
			1: {IP: "192.0.2.2", IntfName: "Ethernet1"},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FilterByPrefixes() diff (-want +got):\n%s", diff)
	}
}

func TestCompareAFTs(t *testing.T) {
	base := func() *AFTData {
		prefixes := make(map[string]uint64, 15)
		for i := 0; i < 15; i++ {
			prefixes[fmt.Sprintf("198.51.100.%d/32", i+1)] = 10
		}
		return &AFTData{
			Prefixes: prefixes,
			NextHopGroups: map[uint64]*aftNextHopGroup{
				10: {NHIDs: []uint64{1, 2}, NHWeights: map[uint64]uint64{1: 1, 2: 1}},
			},
			NextHops: map[uint64]*aftNextHop{
				1: {IP: "192.0.2.2", IntfName: "Ethernet1"},
				2: {IP: "192.0.2.6", IntfName: "Ethernet2"},
			},
		}
	}
	want := make(map[string]bool, 15)
	for i := 0; i < 15; i++ {
		want[fmt.Sprintf("198.51.100.%d/32", i+1)] = true
	}

	// Equal AFTs with reversed NHIDs order must compare equal.
	a1, a2 := base(), base()
	a2.NextHopGroups[10].NHIDs = []uint64{2, 1}
	if err := CompareAFTs(a1, a2, want); err != nil {
		t.Fatalf("CompareAFTs(equal) unexpected error: %v", err)
	}

	// Differing >10 prefixes, NHG, and NH must summarize total counts with
	// bounded examples and include session2's divergent NHG/NH.
	b1, b2 := base(), base()
	for i := 0; i < 12; i++ {
		b2.Prefixes[fmt.Sprintf("198.51.100.%d/32", i+1)] = 20
	}
	b2.NextHopGroups[20] = &aftNextHopGroup{NHIDs: []uint64{3}, NHWeights: map[uint64]uint64{3: 1}}
	b2.NextHops[3] = &aftNextHop{IP: "192.0.2.9", IntfName: "Ethernet3"}

	err := CompareAFTs(b1, b2, want)
	if err == nil {
		t.Fatal("CompareAFTs(divergent) error = nil, want non-nil")
	}
	msg := err.Error()
	for _, substr := range []string{"12 prefix(es) differ", "1 NHG(s) differ", "1 NH(s) differ"} {
		if !strings.Contains(msg, substr) {
			t.Errorf("CompareAFTs error %q missing %q", msg, substr)
		}
	}
}

func TestVerifyAtomicFlagHook(t *testing.T) {
	hook := VerifyAtomicFlagHook(t)
	c := newAFTCache("dut", "DEFAULT")

	tests := []struct {
		name    string
		resp    *gnmipb.SubscribeResponse
		wantErr bool
	}{
		{
			name: "sync_response_ignored",
			resp: &gnmipb.SubscribeResponse{Response: &gnmipb.SubscribeResponse_SyncResponse{SyncResponse: true}},
		},
		{
			name: "atomic_update_passes",
			resp: prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
		},
		{
			name:    "non_atomic_update_fails",
			resp:    prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, false),
			wantErr: true,
		},
		{
			name: "non_atomic_delete_passes",
			resp: notif(200, false, nil, nil, &gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-entry", "prefix", "198.51.100.1/32")}}),
		},
		{
			name:    "atomic_delete_fails",
			resp:    notif(200, true, nil, nil, &gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-entry", "prefix", "198.51.100.1/32")}}),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := hook.NotificationFunc(c, tc.resp)
			if (err != nil) != tc.wantErr {
				t.Errorf("VerifyAtomicFlagHook(%s) = %v, wantErr=%v", tc.name, err, tc.wantErr)
			}
		})
	}
}

func TestWithDebugAndWaitForNotification(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := (&AFTStreamSession{Cache: c, start: time.Now()}).WithDebug()

	if !ss.debugMode {
		t.Fatalf("WithDebug() debugMode = false, want true")
	}

	syncResp := &gnmipb.SubscribeResponse{
		Response: &gnmipb.SubscribeResponse_SyncResponse{SyncResponse: true},
	}
	addResp := notif(100, false, nil, []*gnmipb.Update{
		uintUpd(10, pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.10/32"), pathElem("state"), pathElem("next-hop-group")),
	})
	delResp := notif(200, false, nil, nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.20/32")}},
	)
	ss.notifications = []*gnmipb.SubscribeResponse{syncResp, addResp, delResp}

	if got := len(ss.Notifications()); got != 3 {
		t.Errorf("len(Notifications()) = %d, want 3", got)
	}

	// Matches both update and delete while skipping SyncResponse.
	waitBoth := WaitForNotification(t, NotificationExpectation{
		AddPrefix:        "198.51.100.10/32",
		DeletePrefix:     "198.51.100.20/32",
		NotificationWait: time.Second,
	})
	done, err := waitBoth.PeriodicFunc(ss)
	if err != nil || !done {
		t.Errorf("WaitForNotification(add+delete) = (%v, %v), want (true, nil)", done, err)
	}

	// Times out deterministically without sleeping when NotificationWait < 0.
	waitMissing := WaitForNotification(t, NotificationExpectation{
		AddPrefix:        "203.0.113.99/32",
		NotificationWait: -time.Second,
	})
	done, err = waitMissing.PeriodicFunc(ss)
	if err == nil || done {
		t.Errorf("WaitForNotification(missing) = (%v, %v), want (false, non-nil timeout error)", done, err)
	}
}

func TestConcurrentIngestAndToAFT(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	if err := c.addAFTNotification(nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true)); err != nil {
		t.Fatalf("addAFTNotification(NH 1) unexpected error: %v", err)
	}
	if err := c.addAFTNotification(nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true)); err != nil {
		t.Fatalf("addAFTNotification(NHG 10) unexpected error: %v", err)
	}

	want := map[string]bool{"198.51.100.1/32": true}
	initHook := InitialSyncStoppingCondition(t, nil, want, map[string]bool{"192.0.2.2": true}, nil)
	delHook := DeletionStoppingCondition(t, nil, want)
	countHook := AssertNextHopCount(t, nil, want, 1)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		var ts int64 = 100
		for i := 0; i < 400; i++ {
			ts++
			p := fmt.Sprintf("198.51.100.%d/32", (i%20)+1)
			if err := c.addAFTNotification(prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", p, 10, ts, true)); err != nil {
				t.Errorf("addAFTNotification(%s) unexpected error: %v", p, err)
				return
			}
			if i%10 == 0 {
				ts++
				del := notif(ts, false, aftPath("DEFAULT"), nil,
					&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", p)}},
				)
				if err := c.addAFTNotification(del); err != nil {
					t.Errorf("addAFTNotification(delete %s) unexpected error: %v", p, err)
					return
				}
			}
		}
		close(stop)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				if _, err := ss.ToAFT(t, nil); err != nil {
					t.Errorf("ToAFT() unexpected error: %v", err)
					return
				}
				if _, err := initHook.PeriodicFunc(ss); err != nil {
					t.Errorf("InitialSyncStoppingCondition() unexpected error: %v", err)
					return
				}
				if _, err := delHook.PeriodicFunc(ss); err != nil {
					t.Errorf("DeletionStoppingCondition() unexpected error: %v", err)
					return
				}
				if _, err := countHook.PeriodicFunc(ss); err != nil {
					t.Errorf("AssertNextHopCount() unexpected error: %v", err)
					return
				}
			}
		}
	}()

	wg.Wait()
}

func TestAddAFTNotificationZeroAllocs(t *testing.T) {
	// Entry-level prefix fast path must incur 0 allocations on update.
	c := newAFTCache("dut", "DEFAULT")
	entryNotif := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true)
	if err := c.addAFTNotification(entryNotif); err != nil {
		t.Fatalf("seed entryNotif unexpected error: %v", err)
	}
	var ts int64 = 100
	if allocs := testing.AllocsPerRun(1000, func() {
		ts++
		entryNotif.GetUpdate().Timestamp = ts
		if err := c.addAFTNotification(entryNotif); err != nil {
			t.Fatalf("addAFTNotification(entryNotif) unexpected error: %v", err)
		}
	}); allocs != 0 {
		t.Errorf("entry-prefix addAFTNotification allocs/op = %v, want 0", allocs)
	}

	// Single-entry empty-prefix fast path must also incur 0 allocations.
	emptyNotif := notif(100, true, nil, []*gnmipb.Update{
		strUpd("198.51.100.2/32", aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.2/32"), pathElem("state"), pathElem("prefix"))...),
		uintUpd(10, aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.2/32"), pathElem("state"), pathElem("next-hop-group"))...),
	})
	if err := c.addAFTNotification(emptyNotif); err != nil {
		t.Fatalf("seed emptyNotif unexpected error: %v", err)
	}
	if allocs := testing.AllocsPerRun(1000, func() {
		ts++
		emptyNotif.GetUpdate().Timestamp = ts
		if err := c.addAFTNotification(emptyNotif); err != nil {
			t.Fatalf("addAFTNotification(emptyNotif) unexpected error: %v", err)
		}
	}); allocs != 0 {
		t.Errorf("empty-prefix single-entry addAFTNotification allocs/op = %v, want 0", allocs)
	}
}

func TestAFTCacheReplayGolden(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}

	records := strings.Split(aftReplayGolden, "\n---\n")
	for i, rec := range records {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		var resp gnmipb.SubscribeResponse
		if err := prototext.Unmarshal([]byte(rec), &resp); err != nil {
			t.Fatalf("prototext.Unmarshal(record %d) failed: %v", i, err)
		}
		err := c.addAFTNotification(&resp)
		if err != nil && !errors.Is(err, cache.ErrStale) {
			t.Fatalf("addAFTNotification(record %d) unexpected error: %v", i, err)
		}
	}

	got, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	want := &AFTData{
		Prefixes: map[string]uint64{
			"198.51.100.1/32":   10,
			"2001:db8:1::1/128": 20,
		},
		NextHopGroups: map[uint64]*aftNextHopGroup{
			10: {NHIDs: []uint64{1}, NHWeights: map[uint64]uint64{1: 1}},
			20: {NHIDs: []uint64{3}, NHWeights: map[uint64]uint64{3: 1}},
		},
		NextHops: map[uint64]*aftNextHop{
			1: {IP: "192.0.2.2", IntfName: "Ethernet1"},
			2: {IP: "192.0.2.6", IntfName: "Ethernet2"},
			3: {IP: "2001:db8::2", IntfName: "Ethernet1"},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("replay AFTData diff (-want +got):\n%s", diff)
	}
	if c.shortPrefixAtomicCount != 1 {
		t.Errorf("replay shortPrefixAtomicCount = %d, want 1", c.shortPrefixAtomicCount)
	}
	if c.deepPrefixAtomicCount != 1 {
		t.Errorf("replay deepPrefixAtomicCount = %d, want 1", c.deepPrefixAtomicCount)
	}
}

func TestAFTCacheScale(t *testing.T) {
	const routeCount = 200000
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	if err := c.addAFTNotification(nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet3/1", 100, true)); err != nil {
		t.Fatalf("addAFTNotification(NH 1) unexpected error: %v", err)
	}
	if err := c.addAFTNotification(nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true)); err != nil {
		t.Fatalf("addAFTNotification(NHG 10) unexpected error: %v", err)
	}

	want := make(map[string]bool, routeCount)
	resp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "", 10, 100, true)
	prefixKey := resp.GetUpdate().GetPrefix().GetElem()[4].GetKey()
	prefixVal := resp.GetUpdate().GetUpdate()[0].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	statePrefixVal := resp.GetUpdate().GetUpdate()[1].GetVal().Value.(*gnmipb.TypedValue_StringVal)

	for i := 0; i < routeCount; i++ {
		// 100.64.0.0/10 (RFC 6598 CGN shared address space), used only as unique in-memory map keys.
		prefix := fmt.Sprintf("100.%d.%d.%d/32", 64+((i>>16)&0x3f), (i>>8)&0xff, i&0xff)
		want[prefix] = true
		prefixKey["prefix"] = prefix
		prefixVal.StringVal = prefix
		statePrefixVal.StringVal = prefix
		if err := c.addAFTNotification(resp); err != nil {
			t.Fatalf("addAFTNotification(route %d %q) unexpected error: %v", i, prefix, err)
		}
	}

	sc := InitialSyncStoppingCondition(t, nil, want, map[string]bool{"192.0.2.2": true}, nil)
	done, err := sc.PeriodicFunc(ss)
	if err != nil || !done {
		t.Fatalf("InitialSyncStoppingCondition(%d routes) = (%v, %v), want (true, nil)", routeCount, done, err)
	}
}

func BenchmarkAFTCacheIngest(b *testing.B) {
	c := newAFTCache("dut", "DEFAULT")
	prefixes := make([]string, b.N)
	for i := 0; i < b.N; i++ {
		// 100.64.0.0/10 (RFC 6598 CGN shared address space), used only as unique in-memory map keys.
		prefixes[i] = fmt.Sprintf("100.%d.%d.%d/32", 64+((i>>16)&0x3f), (i>>8)&0xff, i&0xff)
	}
	resp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "", 10, 100, true)
	prefixKey := resp.GetUpdate().GetPrefix().GetElem()[4].GetKey()
	prefixVal := resp.GetUpdate().GetUpdate()[0].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	statePrefixVal := resp.GetUpdate().GetUpdate()[1].GetVal().Value.(*gnmipb.TypedValue_StringVal)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		prefix := prefixes[i]
		prefixKey["prefix"] = prefix
		prefixVal.StringVal = prefix
		statePrefixVal.StringVal = prefix
		if err := c.addAFTNotification(resp); err != nil {
			b.Fatalf("addAFTNotification(%d %q) unexpected error: %v", i, prefix, err)
		}
	}
}

func TestAddAFTNotificationStatePrefixMismatch(t *testing.T) {
	tests := []struct {
		name   string
		badVal string
	}{
		{name: "empty_state_prefix", badVal: ""},
		{name: "mismatched_state_prefix", badVal: "198.51.100.99/32"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAFTCache("dut", "DEFAULT")
			n := notif(100, true,
				aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.1/32")),
				[]*gnmipb.Update{
					strUpd(tc.badVal, pathElem("state"), pathElem("prefix")),
					uintUpd(10, pathElem("state"), pathElem("next-hop-group")),
				},
			)
			if err := c.addAFTNotification(n); err == nil {
				t.Errorf("addAFTNotification(state/prefix=%q) = nil, want non-nil error", tc.badVal)
			}
		})
	}
}

func TestAddAFTNotificationMissingEntryKeyError(t *testing.T) {
	tests := []struct {
		name string
		resp *gnmipb.SubscribeResponse
	}{
		{
			name: "entry_prefix_missing_key",
			resp: notif(100, true,
				aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry")),
				[]*gnmipb.Update{uintUpd(10, pathElem("state"), pathElem("next-hop-group"))},
			),
		},
		{
			name: "short_prefix_missing_key",
			resp: notif(100, true, aftPath("DEFAULT"), []*gnmipb.Update{
				uintUpd(10, pathElem("ipv4-unicast"), pathElem("ipv4-entry"), pathElem("state"), pathElem("next-hop-group")),
			}),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAFTCache("dut", "DEFAULT")
			if err := c.addAFTNotification(tc.resp); err == nil {
				t.Errorf("addAFTNotification(%s) = nil, want non-nil error", tc.name)
			}
		})
	}
}

func TestReplaceNHGMemberKeyMismatch(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	badNHG := notif(100, true,
		aftPath("DEFAULT", pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10")),
		[]*gnmipb.Update{
			uintUpd(10, pathElem("state"), pathElem("id")),
			uintUpd(2, pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("index")),
			uintUpd(1, pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("weight")),
		},
	)
	if err := c.addAFTNotification(badNHG); err == nil {
		t.Errorf("addAFTNotification(member key mismatch) = nil, want non-nil error")
	}
}

func TestToAFTMissingRequiredPrefixFields(t *testing.T) {
	tests := []struct {
		name    string
		updates []*gnmipb.Update
	}{
		{
			name:    "missing_nhg",
			updates: []*gnmipb.Update{strUpd("198.51.100.1/32", pathElem("state"), pathElem("prefix"))},
		},
		{
			name:    "missing_state_prefix",
			updates: []*gnmipb.Update{uintUpd(10, pathElem("state"), pathElem("next-hop-group"))},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newAFTCache("dut", "DEFAULT")
			ss := &AFTStreamSession{Cache: c, start: time.Now()}
			n := notif(100, true,
				aftPath("DEFAULT", pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.1/32")),
				tc.updates,
			)
			if err := c.addAFTNotification(n); err != nil {
				t.Fatalf("addAFTNotification(%s) unexpected error: %v", tc.name, err)
			}
			if _, err := ss.ToAFT(t, nil); err == nil {
				t.Errorf("ToAFT(%s) error = nil, want non-nil error", tc.name)
			}
			// Periodic hooks using withView must also enforce the same completeness check.
			sc := InitialSyncStoppingCondition(t, nil, map[string]bool{"198.51.100.1/32": true}, map[string]bool{"192.0.2.2": true}, nil)
			if _, err := sc.PeriodicFunc(ss); err == nil {
				t.Errorf("InitialSyncStoppingCondition(%s) error = nil, want non-nil error", tc.name)
			}
		})
	}
}

func TestToAFTOmitsEmptyNextHop(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	emptyNH := notif(100, true,
		aftPath("DEFAULT", pathElem("next-hops"), pathElem("next-hop", "index", "1")),
		[]*gnmipb.Update{uintUpd(1, pathElem("state"), pathElem("index"))},
	)
	for i, n := range []*gnmipb.SubscribeResponse{
		emptyNH,
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}
	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if got, ok := aft.NextHops[1]; ok {
		t.Errorf("ToAFT() NextHops[1] = %+v, want omitted", got)
	}
	hook := AssertNextHopCount(t, nil, map[string]bool{"198.51.100.1/32": true}, 1)
	if done, err := hook.PeriodicFunc(ss); err != nil || done {
		t.Errorf("AssertNextHopCount(empty NH) = (%v, %v), want (false, nil)", done, err)
	}
}

func TestToAFTNHGWeightCountMismatch(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	missingWeightNHG := notif(100, true,
		aftPath("DEFAULT", pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10")),
		[]*gnmipb.Update{
			uintUpd(10, pathElem("state"), pathElem("id")),
			uintUpd(1, pathElem("next-hops"), pathElem("next-hop", "index", "1"), pathElem("state"), pathElem("index")),
			uintUpd(2, pathElem("next-hops"), pathElem("next-hop", "index", "2"), pathElem("state"), pathElem("index")),
			uintUpd(1, pathElem("next-hops"), pathElem("next-hop", "index", "2"), pathElem("state"), pathElem("weight")),
		},
	)
	if err := c.addAFTNotification(missingWeightNHG); err != nil {
		t.Fatalf("addAFTNotification(missingWeightNHG) unexpected error: %v", err)
	}
	if _, err := ss.ToAFT(t, nil); err == nil {
		t.Errorf("ToAFT(NHG 10 missing weight) error = nil, want non-nil error")
	}
}

func TestAddAFTNotificationTimestampBoundaries(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	for i, n := range []*gnmipb.SubscribeResponse{
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 300, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.2/32", 10, 200, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	// Older atomic update (ts=250 < 300) is rejected as ErrStale without
	// modifying the cached entry.
	staleResp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 99, 250, true)
	if err := c.addAFTNotification(staleResp); !errors.Is(err, cache.ErrStale) {
		t.Errorf("addAFTNotification(ts=250 < 300) = %v, want %v", err, cache.ErrStale)
	}

	// Same-timestamp delete (ts=200 == 200) deletes .2 cleanly.
	sameTSDel := notif(200, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.2/32")}},
	)
	if err := c.addAFTNotification(sameTSDel); err != nil {
		t.Fatalf("addAFTNotification(sameTSDel ts=200) unexpected error: %v", err)
	}

	// Zero-timestamp delete must not override a positive-timestamp entry
	// (.1 has ts=300).
	zeroTSDel := notif(0, false, aftPath("DEFAULT"), nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.1/32")}},
	)
	if err := c.addAFTNotification(zeroTSDel); err != nil {
		t.Fatalf("addAFTNotification(zeroTSDel ts=0) unexpected error: %v", err)
	}

	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	wantPrefixes := map[string]uint64{"198.51.100.1/32": 10}
	if diff := cmp.Diff(wantPrefixes, aft.Prefixes); diff != "" {
		t.Errorf("ToAFT() Prefixes diff (-want +got):\n%s", diff)
	}
}

func TestAddAFTNotificationConditionalNHGAndAncestorDelete(t *testing.T) {
	c := newAFTCache("dut", "DEFAULT")
	ss := &AFTStreamSession{Cache: c, start: time.Now()}
	for i, n := range []*gnmipb.SubscribeResponse{
		nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true),
		prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
	} {
		if err := c.addAFTNotification(n); err != nil {
			t.Fatalf("addAFTNotification(seed[%d]) unexpected error: %v", i, err)
		}
	}

	// Conditional NHG replacing regular NHG 10 must evict the old entry.
	cnhgNotif := notif(200, true,
		aftPath("DEFAULT", pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10")),
		[]*gnmipb.Update{
			uintUpd(20, pathElem("conditional"), pathElem("condition", "id", "1"), pathElem("state"), pathElem("next-hop-group")),
		},
	)
	if err := c.addAFTNotification(cnhgNotif); err != nil {
		t.Fatalf("addAFTNotification(conditional NHG 10) unexpected error: %v", err)
	}
	aft, err := ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if got, ok := aft.NextHopGroups[10]; ok {
		t.Errorf("ToAFT() NextHopGroups[10] = %+v, want evicted", got)
	}

	// Ancestor delete at network-instance[name=DEFAULT] clears remaining
	// cached entries.
	ancestorDel := notif(300, false, nil, nil,
		&gnmipb.Path{Elem: []*gnmipb.PathElem{pathElem("network-instances"), pathElem("network-instance", "name", "DEFAULT")}},
	)
	if err := c.addAFTNotification(ancestorDel); err != nil {
		t.Fatalf("addAFTNotification(ancestorDel) unexpected error: %v", err)
	}
	aft, err = ss.ToAFT(t, nil)
	if err != nil {
		t.Fatalf("ToAFT() unexpected error: %v", err)
	}
	if len(aft.Prefixes) != 0 {
		t.Errorf("ToAFT() after ancestor delete Prefixes = %+v, want empty", aft.Prefixes)
	}
}
