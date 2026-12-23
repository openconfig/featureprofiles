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

	"github.com/openconfig/ondatra/gnmi/oc"
)

func TestSchedulerWeight(t *testing.T) {
	q := NewQoSSchedulerPolicy(t, nil, &oc.Qos{}, []SchedulerPolicy{
		{InputID: "strict", QueueName: "high", SetWeight: true, Weight: 200},
		{InputID: "weight-unset", QueueName: "low", Weight: 10},
	})
	scheduler := q.GetSchedulerPolicy("scheduler").GetScheduler(0)
	if got := scheduler.GetInput("strict").GetWeight(); got != 200 {
		t.Errorf("strict input weight = %d, want 200", got)
	}
	if got := scheduler.GetInput("weight-unset").Weight; got != nil {
		t.Errorf("weight set to %d with SetWeight false", *got)
	}
}
