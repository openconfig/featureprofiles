// Copyright 2022 Google LLC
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

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"

	fperrorspb "github.com/openconfig/featureprofiles/internal/fperrors/fperrors_go_proto"
)

// StartCapture starts packet capture on all configured OTG capture ports and
// registers a t.Cleanup handler to ensure capture is stopped if the test exits
// early.
func StartCapture(t testing.TB, otg *otg.OTG) gosnappi.ControlState {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.START)
	otg.SetControlState(t, cs)
	t.Cleanup(func() {
		StopCapture(t, otg, cs)
	})
	return cs
}

// StopCapture stops packet capture on OTG ports using the provided
// ControlState. It is a no-op if cs is nil or already in the STOP state.
func StopCapture(t testing.TB, otg *otg.OTG, cs gosnappi.ControlState) {
	t.Helper()
	if cs == nil || cs.Port().Capture().State() == gosnappi.StatePortCaptureState.STOP {
		return
	}
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
	otg.SetControlState(t, cs)
}

// GetFlowStats checks to see if all the flows are completely stopped and returns tx and rx packets for the given flow
func GetFlowStats(t testing.TB, otg *otg.OTG, flowName string, timeout time.Duration) (txPackets, rxPackets uint64) {
	flow := gnmi.OTG().Flow(flowName)

	_, watcher := gnmi.Watch(t, otg, flow.Transmit().State(), timeout, func(val *ygnmi.Value[bool]) bool {
		transmitState, ok := val.Val()
		return ok && !transmitState
	}).Await(t)
	if !watcher {
		t.Logf("Flow still not stopped after %v. Stats may be inconsistent", timeout)
	}
	txPkts := gnmi.Get(t, otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State())

	rxPkts, _ := gnmi.Watch(t, otg, gnmi.OTG().Flow(flowName).Counters().InPkts().State(), timeout, func(val *ygnmi.Value[uint64]) bool {
		rxPackets, present := val.Val()
		return present && rxPackets == txPkts
	}).Await(t)
	if rxPkts == nil {
		return txPkts, 0
	}
	rx, _ := rxPkts.Val()

	return txPkts, rx

}

// GetFlowLossPct checks to see if all the flows are completely stopped and
// returns the loss percentage for the given flow
func GetFlowLossPct(t testing.TB, otg *otg.OTG, flowName string, timeout time.Duration) (lossPct float64) {
	t.Helper()
	tx, rx := GetFlowStats(t, otg, flowName, timeout)
	if tx == 0 {
		t.Fatalf("[%s] OTG traffic generation failed: TxPkts = 0 for flow %s", fperrorspb.ErrorCategory_ERROR_CATEGORY_TRAFFIC_GENERATION_FAILED.String(), flowName)
	}
	return (float64(tx) - float64(rx)) * 100 / float64(tx)
}
