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
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestApplyConfig(t *testing.T) {
	var restored []string
	t.Run("interrupted setup", func(t *testing.T) {
		applyConfig(t, func() {}, func() { restored = append(restored, "ports") })
		applyConfig(t, func() {}, func() { restored = append(restored, "assignment") })
		// Simulate an aborted Set without calling Fatal on the real test.
		rejected := errors.New("rejected Set")
		defer func() {
			if got := recover(); got != rejected {
				t.Errorf("panic = %v, want %v", got, rejected)
			}
		}()
		applyConfig(t, func() { panic(rejected) }, func() { restored = append(restored, "rejected") })
	})
	if want := []string{"assignment", "ports"}; !slices.Equal(restored, want) {
		t.Errorf("restored %v, want %v", restored, want)
	}
}

func TestRunChecks(t *testing.T) {
	const count = 28
	var calls [count]atomic.Int32
	var active atomic.Int32
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	jobs := make([]func(context.Context) error, count)
	firstDone := make(chan struct{})
	for i := range jobs {
		index := i
		jobs[i] = func(ctx context.Context) error {
			calls[index].Add(1)
			n := active.Add(1)
			defer active.Add(-1)
			if n > maxQoSWatches {
				return fmt.Errorf("too many simultaneous checks: %d", n)
			}
			switch index {
			case 0:
				select {
				case <-firstDone:
				case <-ctx.Done():
					return ctx.Err()
				}
				return errors.New("missing queue name")
			case 1:
				close(firstDone)
				return errors.New("missing output queue")
			}
			return nil
		}
	}
	if got := fmt.Sprint(runChecks(ctx, jobs)); got != "[missing queue name missing output queue]" {
		t.Errorf("unexpected failures: %s", got)
	}
	for i := range calls {
		if n := calls[i].Load(); n != 1 {
			t.Errorf("job %d ran %d times, want once", i, n)
		}
	}
}

func TestCounterErrors(t *testing.T) {
	before := queueCounters[uint64]{txPkts: 10, txOctets: 100}
	for _, tc := range []struct {
		name  string
		after queueCounters[uint64]
		want  string
	}{
		{"exact", queueCounters[uint64]{txPkts: 12, txOctets: 300}, ""},
		{"extra control traffic", queueCounters[uint64]{txPkts: 13, txOctets: 400}, ""},
		{"one byte short", queueCounters[uint64]{txPkts: 12, txOctets: 299}, "transmit-octets delta 199"},
		{"reset", queueCounters[uint64]{txPkts: 12, txOctets: 99}, "transmit-octets decreased"},
		{"drop", queueCounters[uint64]{txPkts: 12, txOctets: 300, dropOctets: 1}, "dropped-octets delta 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := counterErrors(before, tc.after, 2, 100, false)
			if (len(errs) == 0) != (tc.want == "") || !strings.Contains(fmt.Sprint(errs), tc.want) {
				t.Errorf("got %v, want %q", errs, tc.want)
			}
		})
	}
}

func TestChecksReserveTimeForLaterWaves(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	end, _ := ctx.Deadline()
	jobs := make([]func(context.Context) error, 28)
	for i := range jobs {
		idx := i
		jobs[i] = func(job context.Context) error {
			limit, ok := job.Deadline()
			if !ok || limit.After(end) || (idx < len(jobs)-maxQoSWatches && !limit.Before(end)) {
				return fmt.Errorf("job %d: no reserved time, deadline %v, component deadline %v", idx, limit, end)
			}
			if idx < maxQoSWatches && time.Until(limit) > 15*time.Second {
				return fmt.Errorf("first wave can monopolize deadline: %v", limit)
			}
			return job.Err()
		}
	}
	if errs := runChecks(ctx, jobs); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestQueueCompatible(t *testing.T) {
	a, b := uint8(1), uint8(2)
	if !queueCompatible("q", "q", nil, &b) || !queueCompatible("q", "q", &a, &a) || queueCompatible("q", "q", &a, &b) || queueCompatible("q", "q", &a, nil) || queueCompatible("q", "other", nil, nil) {
		t.Error("reuse must respect the required queue name and any requested ID")
	}
}

func TestStablePackets(t *testing.T) {
	stable := stablePackets(10, 100)
	for i, v := range []uint64{9, 9, 109, 109, 110, 110} {
		if got := stable(v, true); got != (i == 5) {
			t.Errorf("sample %d = %d: stable=%t", i, v, got)
		}
	}
	if stable(0, false) || stable(110, true) {
		t.Error("missing sample did not interrupt consecutive values")
	}
}

func TestUntaggedOctetAccounting(t *testing.T) {
	before := queueCounters[uint64]{txPkts: 9, txOctets: 10}
	after := queueCounters[uint64]{txPkts: 11, txOctets: 10 + 2*986}
	if errs := counterErrors(before, after, 2, 1000, true); len(errs) != 0 {
		t.Errorf("header-excluded accounting: %v", errs)
	}
	if errs := counterErrors(before, after, 2, 1000, false); len(errs) != 1 {
		t.Errorf("full-frame device accepted short count: %v", errs)
	}
	after.txOctets--
	if errs := counterErrors(before, after, 2, 1000, true); len(errs) != 1 {
		t.Errorf("accepted one byte short: %v", errs)
	}
	if errs := counterErrors(before, after, 2, 14, true); len(errs) != 1 {
		t.Errorf("accepted invalid frame size: %v", errs)
	}
}
