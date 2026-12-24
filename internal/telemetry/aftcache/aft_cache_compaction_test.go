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

import "testing"

// TestCompactPrefixMapReleasesCapacity checks that compaction after a mass
// delete returns a map sized for its live entries. It measures the bytes that
// one compactPrefixMap call allocates (the size of the new map) instead of
// forcing GC: a right-sized map for 1,000 entries needs ~100 KB, while a copy
// that keeps the 64k-entry capacity needs several MB.
func TestCompactPrefixMapReleasesCapacity(t *testing.T) {
	const (
		peakEntries = 65536
		liveEntries = 1000
		maxBytes    = 1 << 20 // 1 MiB, ~10x headroom over a right-sized map
	)
	m := sparsePrefixMap(peakEntries, liveEntries)

	peak := peakEntries
	got := compactPrefixMap(m, &peak)
	if len(got) != liveEntries || peak != liveEntries {
		t.Fatalf("compactPrefixMap() = map with %d entries, peak %d; want %d entries, peak %d (compaction should trigger)", len(got), peak, liveEntries, liveEntries)
	}

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			p := peakEntries
			benchmarkSink = len(compactPrefixMap(m, &p))
		}
	})
	if gotBytes := res.AllocedBytesPerOp(); gotBytes > maxBytes {
		t.Errorf("compactPrefixMap() allocated %d bytes for %d live entries (peak %d), want <= %d: the compacted map keeps the old capacity, so no memory is released", gotBytes, liveEntries, peakEntries, maxBytes)
	}
}
