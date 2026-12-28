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
	"fmt"
	"testing"

	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
)

// buildPrefixScaleCache returns a cache holding n IPv4 /32 prefixes (all
// pointing at NHG 10 -> NH 1) and the matching want set.
func buildPrefixScaleCache(tb testing.TB, n int) (*aftCache, map[string]bool) {
	tb.Helper()
	c := newAFTCache("dut", "DEFAULT")
	if err := c.addAFTNotification(nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true)); err != nil {
		tb.Fatalf("addAFTNotification(NH 1) unexpected error: %v", err)
	}
	if err := c.addAFTNotification(nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true)); err != nil {
		tb.Fatalf("addAFTNotification(NHG 10) unexpected error: %v", err)
	}
	want := make(map[string]bool, n)
	resp := prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "", 10, 100, true)
	prefixKey := resp.GetUpdate().GetPrefix().GetElem()[4].GetKey()
	prefixVal := resp.GetUpdate().GetUpdate()[0].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	statePrefixVal := resp.GetUpdate().GetUpdate()[1].GetVal().Value.(*gnmipb.TypedValue_StringVal)
	for i := 0; i < n; i++ {
		// 100.64.0.0/10 (RFC 6598 CGN shared address space), used only as unique keys.
		prefix := fmt.Sprintf("100.%d.%d.%d/32", 64+((i>>16)&0x3f), (i>>8)&0xff, i&0xff)
		want[prefix] = true
		prefixKey["prefix"], prefixVal.StringVal, statePrefixVal.StringVal = prefix, prefix, prefix
		if err := c.addAFTNotification(resp); err != nil {
			tb.Fatalf("addAFTNotification(%q) unexpected error: %v", prefix, err)
		}
	}
	return c, want
}

var benchmarkSink int

// BenchmarkPeriodicHookCost compares full ToAFT copy-then-lookup against
// aftCache.withView zero-copy lookups at 200k and 2M prefixes.
//
//	go test -run='^$' -bench=PeriodicHookCost -benchmem ./internal/telemetry/aftcache/
func BenchmarkPeriodicHookCost(b *testing.B) {
	for _, n := range []int{200_000, 2_000_000} {
		c, want := buildPrefixScaleCache(b, n)
		ss := &AFTStreamSession{Cache: c}
		countViaView := func() int {
			got := 0
			_ = c.withView(func(v4, v6 map[string]prefixRecord) error {
				for p := range want {
					if _, ok := v4[p]; ok {
						got++
					} else if _, ok := v6[p]; ok {
						got++
					}
				}
				return nil
			})
			return got
		}

		b.Run(fmt.Sprintf("ToAFT/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				a, err := ss.ToAFT(nil, nil)
				if err != nil {
					b.Fatalf("ToAFT() unexpected error: %v", err)
				}
				benchmarkSink = len(a.Prefixes)
			}
		})
		b.Run(fmt.Sprintf("DeletionCheck/copy/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				a, err := ss.ToAFT(nil, nil)
				if err != nil {
					b.Fatalf("ToAFT() unexpected error: %v", err)
				}
				remaining := 0
				for p := range a.Prefixes {
					if want[p] {
						remaining++
					}
				}
				benchmarkSink = remaining
			}
		})
		b.Run(fmt.Sprintf("DeletionCheck/view/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchmarkSink = countViaView()
			}
		})
		b.Run(fmt.Sprintf("PrefixPresence/copy/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				a, err := ss.ToAFT(nil, nil)
				if err != nil {
					b.Fatalf("ToAFT() unexpected error: %v", err)
				}
				got := 0
				for p := range want {
					if _, ok := a.Prefixes[p]; ok {
						got++
					}
				}
				benchmarkSink = got
			}
		})
		b.Run(fmt.Sprintf("PrefixPresence/view/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchmarkSink = countViaView()
			}
		})
	}
}

// BenchmarkMissingPrefixTracking compares building a fresh map[string]bool per
// check against reusing a []string slice (cleared for GC between checks).
//
//	go test -run='^$' -bench=MissingPrefixTracking -benchmem ./internal/telemetry/aftcache/
func BenchmarkMissingPrefixTracking(b *testing.B) {
	for _, n := range []int{200_000, 2_000_000} {
		_, want := buildPrefixScaleCache(b, n)
		got := map[string]uint64{} // nothing received yet

		b.Run(fmt.Sprintf("newMapEachCheck/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				missing := make(map[string]bool)
				for p := range want {
					if _, ok := got[p]; !ok {
						missing[p] = true
					}
				}
				benchmarkSink = len(missing)
			}
		})
		b.Run(fmt.Sprintf("reusedSlice/%d", n), func(b *testing.B) {
			b.ReportAllocs()
			var missing []string
			for i := 0; i < b.N; i++ {
				clear(missing)
				missing = missing[:0]
				for p := range want {
					if _, ok := got[p]; !ok {
						missing = append(missing, p)
					}
				}
				benchmarkSink = len(missing)
			}
		})
	}
}

// sparsePrefixMap returns a prefix map that grew to peak entries and then had
// all but live entries deleted, as after a mass route withdrawal.
func sparsePrefixMap(peak, live int) map[string]prefixRecord {
	m := make(map[string]prefixRecord)
	for i := 0; i < peak; i++ {
		// 100.64.0.0/10 (RFC 6598 CGN shared address space), used only as unique keys.
		m[fmt.Sprintf("100.%d.%d.%d/32", 64+((i>>16)&0x3f), (i>>8)&0xff, i&0xff)] = prefixRecord{nhgID: 10, hasNHG: true, hasStatePrefix: true}
	}
	kept := 0
	for p := range m {
		if kept < live {
			kept++
			continue
		}
		delete(m, p)
	}
	return m
}

// BenchmarkCompactPrefixMap measures one compactPrefixMap call on a map that
// grew to 200k or 2M entries and now holds 1,000. B/op is the size of the
// compacted map, so it should scale with the 1,000 live entries, not the peak.
//
//	go test -run='^$' -bench=CompactPrefixMap -benchmem ./internal/telemetry/aftcache/
func BenchmarkCompactPrefixMap(b *testing.B) {
	const live = 1000
	for _, peak := range []int{200_000, 2_000_000} {
		m := sparsePrefixMap(peak, live)
		b.Run(fmt.Sprintf("peak=%d/live=%d", peak, live), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				p := peak
				benchmarkSink = len(compactPrefixMap(m, &p))
			}
		})
	}
}
