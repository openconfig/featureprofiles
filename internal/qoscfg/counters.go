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

package qoscfg

import (
	"testing"
	"time"

	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ygnmi/ygnmi"
)

// OutputQueueCounters holds the counters of an egress QoS queue, read from
// /qos/interfaces/interface/output/queues/queue/state.
type OutputQueueCounters struct {
	TransmitPkts   uint64
	TransmitOctets uint64
	DroppedPkts    uint64
	DroppedOctets  uint64
}

// awaitPresentCounter watches q until it has a value, and returns the value.
// It reports a test error and returns 0 if no value arrives within timeout.
func awaitPresentCounter(t testing.TB, dut *ondatra.DUTDevice, q ygnmi.SingletonQuery[uint64], timeout time.Duration) uint64 {
	t.Helper()
	got, ok := gnmi.Watch(t, dut, q, timeout, func(v *ygnmi.Value[uint64]) bool {
		return v.IsPresent()
	}).Await(t)
	if !ok {
		t.Errorf("Counter %v not available within %v", q, timeout)
		return 0
	}
	val, _ := got.Val()
	return val
}

// AwaitOutputQueueCounters waits up to timeout for each counter of egress
// queue queue on QoS interface intfID to be present, and returns the values.
// Missing counters are reported as test errors and returned as 0.
func AwaitOutputQueueCounters(t testing.TB, dut *ondatra.DUTDevice, intfID, queue string, timeout time.Duration) OutputQueueCounters {
	t.Helper()
	qPath := gnmi.OC().Qos().Interface(intfID).Output().Queue(queue)
	return OutputQueueCounters{
		TransmitPkts:   awaitPresentCounter(t, dut, qPath.TransmitPkts().State(), timeout),
		TransmitOctets: awaitPresentCounter(t, dut, qPath.TransmitOctets().State(), timeout),
		DroppedPkts:    awaitPresentCounter(t, dut, qPath.DroppedPkts().State(), timeout),
		DroppedOctets:  awaitPresentCounter(t, dut, qPath.DroppedOctets().State(), timeout),
	}
}

// awaitCounterAtLeast watches q for up to timeout until it reaches at least
// minVal. It returns the last value received and whether minVal was reached.
func awaitCounterAtLeast(t testing.TB, dut *ondatra.DUTDevice, q ygnmi.SingletonQuery[uint64], minVal uint64, timeout time.Duration) (uint64, bool) {
	t.Helper()
	got, ok := gnmi.Watch(t, dut, q, timeout, func(v *ygnmi.Value[uint64]) bool {
		val, present := v.Val()
		return present && val >= minVal
	}).Await(t)
	var val uint64
	if got != nil {
		val, _ = got.Val()
	}
	return val, ok
}

// AwaitOutputQueueTransmitPkts waits up to timeout for transmit-pkts of egress
// queue queue on QoS interface intfID to reach at least minPkts. It returns the
// last value received and whether minPkts was reached. Use it after traffic
// stops, to wait for DUT queue counters to catch up instead of sleeping.
func AwaitOutputQueueTransmitPkts(t testing.TB, dut *ondatra.DUTDevice, intfID, queue string, minPkts uint64, timeout time.Duration) (uint64, bool) {
	t.Helper()
	q := gnmi.OC().Qos().Interface(intfID).Output().Queue(queue).TransmitPkts().State()
	return awaitCounterAtLeast(t, dut, q, minPkts, timeout)
}

// AwaitOutputQueueDroppedPkts waits up to timeout for dropped-pkts of egress
// queue queue on QoS interface intfID to reach at least minPkts. It returns the
// last value received and whether minPkts was reached. Use it after traffic
// stops when packet loss is expected, because drop counters can be updated
// later than transmit counters.
func AwaitOutputQueueDroppedPkts(t testing.TB, dut *ondatra.DUTDevice, intfID, queue string, minPkts uint64, timeout time.Duration) (uint64, bool) {
	t.Helper()
	q := gnmi.OC().Qos().Interface(intfID).Output().Queue(queue).DroppedPkts().State()
	return awaitCounterAtLeast(t, dut, q, minPkts, timeout)
}
