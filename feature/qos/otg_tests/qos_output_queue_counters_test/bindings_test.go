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
	"fmt"

	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ygnmi/ygnmi"
)

// bindingChanges tracks only children added under a pre-existing QoS interface.
// Never replace or delete the parent: other services can own its siblings.
type bindingChanges struct {
	set   *gnmi.SetBatch
	undo  gnmi.SetBatch
	added int
}

func addBinding[T any](changes *bindingChanges, path ygnmi.ConfigQuery[T], value T) {
	gnmi.BatchReplace(changes.set, path, value)
	gnmi.BatchDelete(&changes.undo, path)
	changes.added++
}

// ensureBinding leaves matching settings untouched and rejects conflicts
// before any part of the Set is sent.
func ensureBinding[T comparable](changes *bindingChanges, path ygnmi.ConfigQuery[T], want, prior *T) error {
	if want == nil {
		return nil
	}
	if prior == nil {
		addBinding(changes, path, *want)
		return nil
	}
	if *want != *prior {
		return fmt.Errorf("QoS binding %v: configured %v, want %v", path, *prior, *want)
	}
	return nil
}

func (changes *bindingChanges) plan(key string, want, prior *oc.Qos_Interface) error {
	path := gnmi.OC().Qos().Interface(key)
	if ref := want.GetInterfaceRef(); ref != nil {
		old := prior.GetInterfaceRef()
		if old == nil {
			addBinding(changes, path.InterfaceRef().Config(), ref)
		} else {
			if err := ensureBinding(changes, path.InterfaceRef().Interface().Config(), ref.Interface, old.Interface); err != nil {
				return err
			}
			if ref.Subinterface == nil && old.GetSubinterface() != 0 {
				return fmt.Errorf("QoS interface %s: existing subinterface %d conflicts with physical binding", key, old.GetSubinterface())
			}
			if err := ensureBinding(changes, path.InterfaceRef().Subinterface().Config(), ref.Subinterface, old.Subinterface); err != nil {
				return err
			}
		}
	}
	if input := want.GetInput(); input != nil {
		for kind, classifier := range input.Classifier {
			binding := path.Input().Classifier(kind)
			old := prior.GetInput().GetClassifier(kind)
			if old == nil {
				addBinding(changes, binding.Config(), classifier)
				continue
			}
			if err := ensureBinding(changes, binding.Name().Config(), classifier.Name, old.Name); err != nil {
				return err
			}
		}
	}
	if output := want.GetOutput(); output != nil {
		for name, queue := range output.Queue {
			if prior.GetOutput().GetQueue(name) == nil {
				addBinding(changes, path.Output().Queue(name).Config(), queue)
			}
		}
		if policy := output.GetSchedulerPolicy(); policy != nil {
			var oldName *string
			if old := prior.GetOutput().GetSchedulerPolicy(); old != nil {
				oldName = old.Name
			}
			if err := ensureBinding(changes, path.Output().SchedulerPolicy().Name().Config(), policy.Name, oldName); err != nil {
				return err
			}
		}
	}
	return nil
}

// Absence is not equivalent to false in OTG telemetry.
func flowsStopped(root *otg.Root, names []string) bool {
	if root == nil || len(names) == 0 {
		return false
	}
	for _, name := range names {
		f := root.GetFlow(name)
		if f == nil || f.Transmit == nil || *f.Transmit {
			return false
		}
	}
	return true
}

// Extract from the response rather than scalar getters: a getter would turn
// a missing counter into zero, which would silently pass the drop checks.
func queueSnapshot(queue *oc.Qos_Interface_Output_Queue) (queueCounters[uint64], error) {
	if queue == nil {
		return queueCounters[uint64]{}, fmt.Errorf("missing queue")
	}
	var missing []string
	for _, leaf := range []struct {
		name  string
		value *uint64
	}{
		{"transmit-pkts", queue.TransmitPkts}, {"transmit-octets", queue.TransmitOctets},
		{"dropped-pkts", queue.DroppedPkts}, {"dropped-octets", queue.DroppedOctets},
	} {
		if leaf.value == nil {
			missing = append(missing, leaf.name)
		}
	}
	if len(missing) > 0 {
		return queueCounters[uint64]{}, fmt.Errorf("missing counters: %v", missing)
	}
	return queueCounters[uint64]{*queue.TransmitPkts, *queue.TransmitOctets, *queue.DroppedPkts, *queue.DroppedOctets}, nil
}
