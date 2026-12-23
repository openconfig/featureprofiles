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
	"context"
	"fmt"
	"math/bits"
	"sync"
	"testing"
	"time"
)

// applyConfig registers rollback before a gNMI Set, but only arms it after
// the atomic operation succeeds. An interrupted later step still runs undo.
func applyConfig(t *testing.T, set, undo func()) {
	t.Helper()
	applied := false
	t.Cleanup(func() {
		if applied {
			undo()
		}
	})
	set()
	applied = true
}

// Opening every watch at once can exhaust subscription IDs. Six concurrent
// watches avoided exhaustion on PTX. Jobs own and release their own watches.
const maxQoSWatches = 6

// runChecks preserves each failure in submission order. Even after deadline,
// each remaining job reports its own path rather than silently disappearing.
func runChecks(ctx context.Context, jobs []func(context.Context) error) []error {
	deadline, bounded := ctx.Deadline()
	if !bounded {
		return []error{fmt.Errorf("QoS checks require a deadline")}
	}
	results := make([]error, len(jobs))
	work := make(chan int)
	var wg sync.WaitGroup
	for i := 0; i < min(maxQoSWatches, len(jobs)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range work {
				// Reserve an equal share for each remaining wave of workers.
				// Fast successes release their unused time to later jobs.
				waves := (len(jobs) - index + maxQoSWatches - 1) / maxQoSWatches
				budget := time.Until(deadline) / time.Duration(waves)
				jobCtx, cancel := context.WithTimeout(ctx, budget)
				results[index] = jobs[index](jobCtx)
				cancel()
			}
		}()
	}
	for i := range jobs {
		work <- i
	}
	close(work)
	wg.Wait()
	var errs []error
	for _, err := range results {
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

type queueCounters[T any] struct{ txPkts, txOctets, dropPkts, dropOctets T }

// counterErrors permits extra transmitted control traffic but no additional
// drops. A reset must never wrap into an apparently large transmit delta.
func counterErrors(start, end queueCounters[uint64], received, frameSize uint64, excludesHeader bool) []error {
	var errs []error
	check := func(leaf string, first, last, want uint64, exact bool) {
		if last < first {
			errs = append(errs, fmt.Errorf("%s decreased from %d to %d", leaf, first, last))
			return
		}
		delta := last - first
		if exact && delta != want {
			errs = append(errs, fmt.Errorf("%s delta %d, want %d", leaf, delta, want))
		} else if delta < want {
			errs = append(errs, fmt.Errorf("%s delta %d, want at least %d", leaf, delta, want))
		}
	}
	check("transmit-pkts", start.txPkts, end.txPkts, received, false)
	check("dropped-pkts", start.dropPkts, end.dropPkts, 0, true)
	check("dropped-octets", start.dropOctets, end.dropOctets, 0, true)
	// These flows are untagged Ethernet: two MAC addresses and EtherType.
	// Never infer the accounting convention from a measured shortfall.
	if excludesHeader {
		const ethernetHeader = 2*6 + 2
		if frameSize <= ethernetHeader {
			return append(errs, fmt.Errorf("invalid untagged frame size %d", frameSize))
		}
		frameSize -= ethernetHeader
	}
	if hi, octets := bits.Mul64(received, frameSize); hi != 0 {
		errs = append(errs, fmt.Errorf("transmit-octets minimum overflows: %d packets of %d bytes", received, frameSize))
	} else {
		check("transmit-octets", start.txOctets, end.txOctets, octets, false)
	}
	return errs
}

// queueCompatible checks the configured fields this test requires. Other
// fields of a pre-provisioned queue remain owned by the original configuration.
func queueCompatible(name, existing string, id, existingID *uint8) bool {
	return name == existing && (id == nil || (existingID != nil && *id == *existingID))
}

// stablePackets requires two consecutive reads that include the traffic seen
// at the receiver. Two equal cached readings below the minimum are not stable.
func stablePackets(baseline, received uint64) func(uint64, bool) bool {
	var last uint64
	var haveLast bool
	return func(value uint64, present bool) bool {
		stable := present && haveLast && value == last && value >= baseline && value-baseline >= received
		last, haveLast = value, present
		return stable
	}
}
