// Copyright 2024 Google LLC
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

package otgutils

import (
	"testing"
	"time"

	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"

	fperrorspb "github.com/openconfig/featureprofiles/internal/fperrors/fperrors_go_proto"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
)

// ExpectedTrafficLoss checks if traffic loss for a given flow is within the expected range (minLossPct to maxLossPct).
// It waits up to 45 seconds for the traffic loss percentage to be within the expected range,
// then fails the test with a standard error message if the validation fails.
func ExpectedTrafficLoss(t testing.TB, otg *otg.OTG, flowName string, minLossPct, maxLossPct float64, waitTime ...time.Duration) {
	t.Helper()
	var waitT time.Duration = 45
	if len(waitTime) > 0 {
		waitT = waitTime[0]
	}
	_, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).State(), waitT*time.Second, func(val *ygnmi.Value[*otgtelemetry.Flow]) bool {
		recvMetric, present := val.Val()
		if !present || recvMetric == nil || recvMetric.GetCounters() == nil {
			return false
		}
		txPackets := float64(recvMetric.GetCounters().GetOutPkts())
		rxPackets := float64(recvMetric.GetCounters().GetInPkts())
		if txPackets == 0 || rxPackets > txPackets {
			return false
		}
		lossPct := (txPackets - rxPackets) * 100.0 / txPackets
		return lossPct >= minLossPct-0.01 && lossPct <= maxLossPct+0.01
	}).Await(t)

	if ok {
		t.Logf("Traffic validation successful for flow %s", flowName)
		return
	}

	recvMetric := gnmi.Get(t, otg, gnmi.OTG().Flow(flowName).State())
	if recvMetric == nil || recvMetric.GetCounters() == nil {
		t.Fatalf("[%s] OTG traffic generation failed: missing metrics for flow %s", fperrorspb.ErrorCategory_ERROR_CATEGORY_TRAFFIC_GENERATION_FAILED.String(), flowName)
	}

	txPackets := float64(recvMetric.GetCounters().GetOutPkts())
	rxPackets := float64(recvMetric.GetCounters().GetInPkts())
	if txPackets == 0 {
		t.Fatalf("[%s] OTG traffic generation failed: TxPkts = 0 for flow %s", fperrorspb.ErrorCategory_ERROR_CATEGORY_TRAFFIC_GENERATION_FAILED.String(), flowName)
	}
	if rxPackets > txPackets {
		t.Fatalf("[%s] OTG traffic validation anomaly: RxPkts (%v) > TxPkts (%v)", fperrorspb.ErrorCategory_ERROR_CATEGORY_TRAFFIC_VALIDATION_ANOMALY.String(), rxPackets, txPackets)
	}
	lossPct := (txPackets - rxPackets) * 100.0 / txPackets

	t.Fatalf("[%s] Generic Test Assertion Failure: Flow %s: got %v, want between %v and %v", fperrorspb.ErrorCategory_ERROR_CATEGORY_TEST_ASSERTION_FAILURE.String(), flowName, lossPct, minLossPct, maxLossPct)
}

// VerifyNoPacketLoss verifies that each of the given flows has a loss
// percentage below 5% and reports an error otherwise.
func VerifyNoPacketLoss(t testing.TB, otg *otg.OTG, allFlows []string) {
	t.Helper()
	LogFlowMetrics(t, otg, otg.FetchConfig(t))
	for _, flow := range allFlows {
		_, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow).State(), 15*time.Second, func(val *ygnmi.Value[*otgtelemetry.Flow]) bool {
			flowState, present := val.Val()
			if !present || flowState == nil || flowState.GetCounters() == nil {
				return false
			}
			txPackets := float64(flowState.GetCounters().GetOutPkts())
			if txPackets == 0 {
				return false
			}
			rxPackets := float64(flowState.GetCounters().GetInPkts())
			lossPct := (txPackets - rxPackets) * 100 / txPackets
			return lossPct < 5.0
		}).Await(t)
		if !ok {
			t.Errorf("Traffic Loss Pct for Flow %s: expected loss < 5%%", flow)
		} else {
			t.Logf("Traffic Test Passed for flow %s!", flow)
		}
	}
}

// RunTrafficAndWaitForTx starts OTG traffic, watches the flow's OutPkts counter until at least
// minTxPkts are transmitted, stops traffic, and waits for the flow transmit state to become false.
func RunTrafficAndWaitForTx(t testing.TB, otg *otg.OTG, flowName string, minTxPkts uint64, timeout time.Duration) {
	t.Helper()
	otg.StartTraffic(t)
	// Ensure traffic is always stopped even if the watch times out, fails, or panics.
	trafficStopped := false
	defer func() {
		if !trafficStopped {
			otg.StopTraffic(t)
		}
	}()
	if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), timeout, func(v *ygnmi.Value[uint64]) bool {
		gotPkts, present := v.Val()
		return present && gotPkts >= minTxPkts
	}).Await(t); !ok {
		t.Fatalf("Did not transmit expected number of packets for flow %s within %v: want >= %d", flowName, timeout, minTxPkts)
	}
	otg.StopTraffic(t)
	trafficStopped = true
	if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Transmit().State(), timeout, func(v *ygnmi.Value[bool]) bool {
		transmit, present := v.Val()
		return present && !transmit
	}).Await(t); !ok {
		t.Logf("Flow %s transmit state did not become false within %v after StopTraffic", flowName, timeout)
	}
}

// VerifyDUTInterfaceInPkts watches a DUT interface's InPkts counter and verifies that the packets
// received since beforeInPkts match the OTG flow's OutPkts within maxLossPct tolerance.
func VerifyDUTInterfaceInPkts(t testing.TB, dut *ondatra.DUTDevice, otg *otg.OTG, portName, flowName string, beforeInPkts uint64, maxLossPct float64, timeout time.Duration) {
	t.Helper()
	flowMetrics := gnmi.Get(t, otg, gnmi.OTG().Flow(flowName).Counters().State())
	otgTxPkts := flowMetrics.GetOutPkts()
	if otgTxPkts == 0 {
		t.Fatalf("OTG OutPkts for flow %s is 0", flowName)
	}

	dutCounterPath := gnmi.OC().Interface(portName).Counters().InPkts().State()
	lastLoss := 100.0
	_, watchOk := gnmi.Watch(t, dut, dutCounterPath, timeout, func(val *ygnmi.Value[uint64]) bool {
		currInPkts, present := val.Val()
		if !present || currInPkts < beforeInPkts {
			return false
		}
		recvDUTPkts := currInPkts - beforeInPkts
		if otgTxPkts > recvDUTPkts {
			lastLoss = 100.0 * float64(otgTxPkts-recvDUTPkts) / float64(otgTxPkts)
		} else {
			lastLoss = 0
		}
		return lastLoss <= maxLossPct
	}).Await(t)

	if !watchOk {
		t.Errorf("DUT interface %s traffic loss convergence failed for flow %s: final loss got %f%%, want <= %f%%", portName, flowName, lastLoss, maxLossPct)
	}
}

// WaitForFlowsToStop waits up to timeout for each of the given flows to
// start transmitting (out-pkts > 0) and then to stop transmitting, i.e. for
// /flows/flow/state/transmit to become false. Use it after StartTraffic with
// flows configured with a fixed duration (e.g. Duration().FixedSeconds())
// instead of sleeping for the traffic duration.
func WaitForFlowsToStop(t testing.TB, otg *otg.OTG, flowNames []string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	remaining := func() time.Duration {
		if r := time.Until(deadline); r > time.Second {
			return r
		}
		return time.Second
	}
	for _, flowName := range flowNames {
		flowPath := gnmi.OTG().Flow(flowName)
		// Wait for the flow to start first, so a stale transmit=false from before
		// StartTraffic is not mistaken for the end of the flow.
		if _, ok := gnmi.Watch(t, otg, flowPath.Counters().OutPkts().State(), remaining(), func(v *ygnmi.Value[uint64]) bool {
			pkts, present := v.Val()
			return present && pkts > 0
		}).Await(t); !ok {
			t.Errorf("Flow %s did not start transmitting within %v", flowName, timeout)
			continue
		}
		if _, ok := gnmi.Watch(t, otg, flowPath.Transmit().State(), remaining(), func(v *ygnmi.Value[bool]) bool {
			transmit, present := v.Val()
			return present && !transmit
		}).Await(t); !ok {
			t.Errorf("Flow %s did not stop transmitting within %v", flowName, timeout)
		}
	}
}

// AwaitFlowCountersStable waits up to timeout for the counters of flowName to
// stop changing, i.e. until two consecutive telemetry updates report the same
// out-pkts and in-pkts, and returns those counters. If the OTG only sends
// updates on change, no further update arrives once the counters are final;
// the last value received is then returned when timeout expires. Call it
// after the flow has stopped transmitting.
func AwaitFlowCountersStable(t testing.TB, otg *otg.OTG, flowName string, timeout time.Duration) (txPkts, rxPkts uint64) {
	t.Helper()
	var prevTx, prevRx uint64
	seen := false
	got, _ := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Counters().State(), timeout, func(v *ygnmi.Value[*otgtelemetry.Flow_Counters]) bool {
		c, present := v.Val()
		if !present || c == nil {
			return false
		}
		tx, rx := c.GetOutPkts(), c.GetInPkts()
		stable := seen && tx == prevTx && rx == prevRx
		prevTx, prevRx, seen = tx, rx, true
		return stable
	}).Await(t)
	if got != nil {
		if c, present := got.Val(); present && c != nil {
			return c.GetOutPkts(), c.GetInPkts()
		}
	}
	t.Fatalf("[%s] OTG traffic generation failed: no counters for flow %s within %v", fperrorspb.ErrorCategory_ERROR_CATEGORY_TRAFFIC_GENERATION_FAILED.String(), flowName, timeout)
	return 0, 0
}

// VerifyFlowMaxLatency checks that the maximum latency reported for flowName
// (/flows/flow/state/maximum-latency, in nanoseconds) is greater than 0 and
// less than maxNs. Latency metrics must be enabled on the flow
// (flow.Metrics().Latency()). It returns the maximum latency reported.
func VerifyFlowMaxLatency(t testing.TB, otg *otg.OTG, flowName string, maxNs uint64) uint64 {
	t.Helper()
	return verifyFlowLatency(t, otg, flowName, "maximum", gnmi.OTG().Flow(flowName).MaximumLatency().State(), maxNs)
}

// VerifyFlowAvgLatency checks that the average latency reported for flowName
// (/flows/flow/state/average-latency, in nanoseconds) is greater than 0 and
// less than maxNs. Latency metrics must be enabled on the flow
// (flow.Metrics().Latency()). It returns the average latency reported.
func VerifyFlowAvgLatency(t testing.TB, otg *otg.OTG, flowName string, maxNs uint64) uint64 {
	t.Helper()
	return verifyFlowLatency(t, otg, flowName, "average", gnmi.OTG().Flow(flowName).AverageLatency().State(), maxNs)
}

// verifyFlowLatency checks that the latency leaf q of flowName is reported and
// is in the range (0, maxNs). A latency of 0 means that latency was not
// measured, so it fails the check. kind names the leaf in messages.
func verifyFlowLatency(t testing.TB, otg *otg.OTG, flowName, kind string, q ygnmi.SingletonQuery[uint64], maxNs uint64) uint64 {
	t.Helper()
	gotNs, present := gnmi.Lookup(t, otg, q).Val()
	if !present {
		t.Errorf("Flow %s: %s-latency not reported; is latency measurement enabled?", flowName, kind)
		return 0
	}
	t.Logf("Flow %s: %s latency %d ns", flowName, kind, gotNs)
	if gotNs == 0 || gotNs >= maxNs {
		t.Errorf("Flow %s: %s latency got %d ns, want in (0, %d) ns", flowName, kind, gotNs, maxNs)
	}
	return gotNs
}
