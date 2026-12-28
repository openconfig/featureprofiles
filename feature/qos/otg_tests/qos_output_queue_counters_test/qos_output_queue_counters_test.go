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

package qos_output_queue_counters_test

import (
	"context"
	"fmt"
	"math/bits"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/qoscfg"
	"github.com/openconfig/featureprofiles/internal/samplestream"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	scheduler          = "scheduler"
	classifier4        = "dscp_based_classifier_ipv4"
	classifier6        = "dscp_based_classifier_ipv6"
	convergenceTimeout = time.Minute
	// Opening every watch at once can exhaust subscription IDs on some DUTs.
	maxQoSWatches = 6
	// OpenConfig chassis description of the Nokia J2C+ platform, whose queue
	// octet counters omit the Ethernet header.
	j2cPlusChassis = "7250 IXR-10e-gen2cp"
)

var (
	ingress = attrs.Attributes{Desc: "DUT port 1 to ATE port 1", IPv4: "198.51.100.0", IPv4Len: 31, IPv6: "2001:db8::1", IPv6Len: 126}
	egress  = attrs.Attributes{Desc: "DUT port 2 to ATE port 2", IPv4: "198.51.100.2", IPv4Len: 31, IPv6: "2001:db8::5", IPv6Len: 126}
	src     = attrs.Attributes{Name: "dev1", MAC: "02:00:01:01:01:01", IPv4: "198.51.100.1", IPv4Len: 31, IPv6: "2001:db8::2", IPv6Len: 126}
	dst     = attrs.Attributes{Name: "dev2", MAC: "02:00:01:01:01:02", IPv4: "198.51.100.3", IPv4Len: 31, IPv6: "2001:db8::6", IPv6Len: 126}
)

type trafficClass struct {
	name, queue string // Logical class and corresponding device queue name.
	dscp        uint8
	matches     []uint8
	frameSize   uint32
	sequence    uint32
	weight      uint64
}

func (c trafficClass) group() string             { return "target-group-" + c.name }
func (c trafficClass) flow(family string) string { return c.name + "-" + family }

// Classifier term IDs are the indices in this table, for both address families.
func trafficClasses(t *testing.T, dut *ondatra.DUTDevice) []trafficClass {
	q := netutil.CommonTrafficQueues(t, dut)
	nc, af := uint64(200), uint64(100)
	if deviations.SchedulerInputWeightLimit(dut) {
		nc, af = 100, 99
	}
	return []trafficClass{
		{"BE1", q.BE1, 0, []uint8{0, 1, 2, 3}, 1111, 1, 1},
		{"BE0", q.BE0, 4, []uint8{4, 5, 6, 7}, 1110, 1, 4},
		{"AF1", q.AF1, 8, []uint8{8, 9, 10, 11}, 1000, 1, 8},
		{"AF2", q.AF2, 16, []uint8{16, 17, 18, 19}, 1200, 1, 16},
		{"AF3", q.AF3, 24, []uint8{24, 25, 26, 27}, 1300, 1, 32},
		{"AF4", q.AF4, 32, []uint8{32, 33, 34, 35}, 400, 0, af},
		{"NC1", q.NC1, 56, []uint8{48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59}, 700, 0, nc},
	}
}

func TestMain(m *testing.M) { fptest.RunTests(m) }

// octetsExcludeHeader selects the octet accounting. A reservation model can
// cover several hardware generations, so the deviation alone is not enough.
// Any other or unidentified chassis keeps the full-frame requirement.
func octetsExcludeHeader(deviation bool, chassis string) bool {
	return deviation && chassis == j2cPlusChassis
}

// chassisModel returns no model when the chassis cannot be identified uniquely.
func chassisModel(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
	defer cancel()
	y := components.New(t, dut)
	ids, err := y.FindByType(ctx, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CHASSIS)
	if err != nil || len(ids) != 1 {
		t.Logf("cannot identify a unique chassis: components=%v, err=%v", ids, err)
		return ""
	}
	model, err := ygnmi.Get(ctx, y.Client, gnmi.OC().Component(ids[0]).Description().State())
	if err != nil {
		t.Logf("cannot read chassis %q description: %v", ids[0], err)
		return ""
	}
	return model
}

// TestQoSCounters uses a single uninterrupted dual-stack run for the increment
// and cadence checks. A separate baseline for each family would double-count
// DUT counters, which are per queue, not per flow.
func TestQoSCounters(t *testing.T) {
	dut, ate := ondatra.DUT(t, "dut"), ondatra.ATE(t, "ate")
	in, out := dut.Port(t, "port1"), dut.Port(t, "port2")
	classes := trafficClasses(t, dut)
	// Decide accounting before traffic, independently of the observed counters.
	var model string
	if deviations.QOSOctets(dut) {
		model = chassisModel(t, dut)
	}
	excludesHeader := octetsExcludeHeader(deviations.QOSOctets(dut), model)
	t.Logf("DP-1.4: reservation model=%q, chassis description=%q, excludes header=%t", dut.Model(), model, excludesHeader)
	// The scheduler binding may be configured on a subinterface, while
	// output queue telemetry belongs to the physical egress port.
	outStateID := out.Name()
	t.Log("DP-1.4: configure dual-stack interfaces and QoS")
	configureInterfaces(t, dut, in, out)
	configureQoS(t, dut, in, out, classes)
	verifyQoS(t, dut, in.Name(), outStateID, classes)
	top := configureTraffic(t, ate, classes, flowRate(t, dut, in, out))
	otg := ate.OTG()
	otg.PushConfig(t, top)
	t.Cleanup(func() { otg.StopProtocols(t) })
	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, top, "IPv4")
	otgutils.WaitForARP(t, otg, top, "IPv6")
	t.Log("DP-1.4.1/2: verify counter presence and read the pre-traffic baseline")
	counters := counterQueries(outStateID, classes)
	awaitCounterPresence(t, dut, counters)
	before := readCounters(t, dut, outStateID, classes)
	stopped := false
	defer func() {
		if !stopped {
			otg.StopTraffic(t)
		}
	}()
	otg.StartTraffic(t)
	for _, c := range classes {
		for _, family := range []string{"IPv4", "IPv6"} {
			name := c.flow(family)
			if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(name).Counters().OutPkts().State(), convergenceTimeout, func(v *ygnmi.Value[uint64]) bool {
				n, present := v.Val()
				return present && n > 0
			}).Await(t); !ok {
				t.Fatalf("DP-1.4: flow %s did not start", name)
			}
		}
	}
	t.Run("DP-1.4.1", func(t *testing.T) {
		t.Log("DP-1.4.1: verify increasing transmit-octets on every queue")
		checkStream(t, dut, counters, 30*time.Second, false)
	})
	t.Run("DP-1.4.2", func(t *testing.T) {
		for _, interval := range []time.Duration{10 * time.Second, 30 * time.Second} {
			t.Run(interval.String(), func(t *testing.T) {
				t.Logf("DP-1.4.2: verify SAMPLE cadence and freshness at %v", interval)
				checkStream(t, dut, counters, interval, true)
			})
		}
		t.Log("DP-1.4.2: stop traffic and wait for stable queue counters")
		otg.StopTraffic(t)
		// STOP acknowledges a request, not the final state. Leave the deferred
		// stop armed until every flow has explicitly stopped.
		awaitFlowStops(t, ate, top)
		stopped = true
		received := receivedPackets(t, ate, classes)
		waitStable(t, dut, counters, before, received)
		after := readCounters(t, dut, outStateID, classes)
		otgutils.LogFlowMetrics(t, otg, top)
		verifyTraffic(t, classes, before, after, received, excludesHeader)
	})
}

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

// configSnapshot reads one leaf or object that the test is about to change.
// Query only that scope, so that unrelated siblings the schema cannot decode
// do not fail the test. Partial data within the scope is still fatal, because
// rollback must never depend on an incomplete decode.
func configSnapshot[T any](t *testing.T, dut *ondatra.DUTDevice, query ygnmi.ConfigQuery[T]) (T, bool) {
	t.Helper()
	var got *ygnmi.Value[T]
	if msg := testt.CaptureFatal(t, func(t testing.TB) {
		got = gnmi.LookupConfig(t, dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithUseGet()), query)
	}); msg != nil {
		// Some DUTs answer a Get for an unset path with an update that has no
		// value. Only that response means absent.
		if !strings.Contains(*msg, "invalid nil Val in update") {
			t.Fatalf("cannot snapshot %v: %s", query, *msg)
		}
		got = &ygnmi.Value[T]{}
	}
	if got.ComplianceErrors != nil {
		t.Fatalf("cannot safely snapshot %v: %v", query, got.ComplianceErrors)
	}
	return got.Val()
}

// replaceField records the inverse operation before adding a scoped Replace.
// An explicitly configured false or zero is not an absent leaf.
func replaceField[T any](set, undo *gnmi.SetBatch, path ygnmi.ConfigQuery[T], value, previous T, present bool) {
	gnmi.BatchReplace(set, path, value)
	if present {
		gnmi.BatchReplace(undo, path, previous)
	} else {
		gnmi.BatchDelete(undo, path)
	}
}

// networkInstanceInterfaceID returns the ID that fptest.AssignToNetworkInstance
// writes. It is not the QoS interface ID, which depends on the platform.
func networkInstanceInterfaceID(name string, subinterface uint32) string {
	return fmt.Sprintf("%s.%d", name, subinterface)
}

func configureInterfaces(t *testing.T, dut *ondatra.DUTDevice, in, out *ondatra.Port) {
	t.Helper()
	batch := &gnmi.SetBatch{}
	applied := false
	for _, link := range []struct {
		p *ondatra.Port
		a *attrs.Attributes
	}{{in, &ingress}, {out, &egress}} {
		name, a := link.p.Name(), link.a
		path := gnmi.OC().Interface(name)
		undo := &gnmi.SetBatch{}
		intf := a.NewOCInterface(name, dut)
		// Name is the physical port key, never an object to delete on rollback.
		gnmi.BatchReplace(batch, path.Name().Config(), name)
		desc, hasDesc := configSnapshot(t, dut, path.Description().Config())
		replaceField(batch, undo, path.Description().Config(), a.Desc, desc, hasDesc)
		// Type is mandatory for an existing physical interface. An absent
		// config readback does not make it safe to delete this leaf.
		if kind, ok := configSnapshot(t, dut, path.Type().Config()); ok && kind != intf.Type {
			t.Fatalf("%s: incompatible existing interface type %v, want %v", name, kind, intf.Type)
		}
		gnmi.BatchReplace(batch, path.Type().Config(), intf.Type)
		enabled, hasEnabled := configSnapshot(t, dut, path.Enabled().Config())
		replaceField(batch, undo, path.Enabled().Config(), true, enabled, hasEnabled)
		if deviations.ExplicitPortSpeed(dut) {
			speed := fptest.GetIfSpeed(t, link.p)
			if speed == 0 {
				t.Fatalf("%s: explicit port speed is required, but the speed of port %s is unknown", name, link.p.ID())
			}
			priorSpeed, hasSpeed := configSnapshot(t, dut, path.Ethernet().PortSpeed().Config())
			replaceField(batch, undo, path.Ethernet().PortSpeed().Config(), speed, priorSpeed, hasSpeed)
		}
		sub := path.Subinterface(0)
		want := intf.GetSubinterface(0)
		if old, ok := configSnapshot(t, dut, sub.Config()); !ok {
			gnmi.BatchReplace(batch, sub.Config(), want)
			gnmi.BatchDelete(undo, sub.Config())
		} else {
			// Preserve all other addresses and subinterface settings.
			v4, v6 := old.GetOrCreateIpv4(), old.GetOrCreateIpv6()
			addr4, addr6 := v4.GetAddress(a.IPv4), v6.GetAddress(a.IPv6)
			replaceField(batch, undo, sub.Ipv4().Address(a.IPv4).Config(), want.GetIpv4().GetAddress(a.IPv4), addr4, addr4 != nil)
			replaceField(batch, undo, sub.Ipv6().Address(a.IPv6).Config(), want.GetIpv6().GetAddress(a.IPv6), addr6, addr6 != nil)
			if want.GetIpv4().Enabled != nil {
				replaceField(batch, undo, sub.Ipv4().Enabled().Config(), true, v4.GetEnabled(), v4.Enabled != nil)
			}
			if want.GetIpv6().Enabled != nil {
				replaceField(batch, undo, sub.Ipv6().Enabled().Config(), true, v6.GetEnabled(), v6.Enabled != nil)
			}
		}
		t.Cleanup(func() {
			if applied {
				t.Logf("DP-1.4: restore interface %s; check its original configuration if restoration fails", name)
				undo.Set(t, dut)
			}
		})
	}
	batch.Set(t, dut)
	applied = true
	for _, p := range []*ondatra.Port{in, out} {
		name := p.Name()
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			ni := deviations.DefaultNetworkInstance(dut)
			const subinterface = 0
			id := networkInstanceInterfaceID(name, subinterface)
			assignment := gnmi.OC().NetworkInstance(ni).Interface(id).Config()
			if _, ok := configSnapshot(t, dut, assignment); !ok {
				applyConfig(t, func() {
					fptest.AssignToNetworkInstance(t, dut, name, ni, subinterface)
				}, func() { gnmi.Delete(t, dut, assignment) })
			}
		}
		gnmi.Await(t, dut, gnmi.OC().Interface(name).OperStatus().State(), convergenceTimeout, oc.Interface_OperStatus_UP)
	}
}

// ownedObject is a QoS object that this test creates and must remove.
type ownedObject struct {
	desc   string
	remove func(testing.TB)
}

// qosChanges collects the QoS Set and the objects it creates.
type qosChanges struct {
	dut   *ondatra.DUTDevice
	set   *gnmi.SetBatch
	owned []ownedObject // In creation order, referenced objects first.
}

func createQoSObject[T any](changes *qosChanges, path ygnmi.ConfigQuery[T], value T) {
	gnmi.BatchReplace(changes.set, path, value)
	changes.owned = append(changes.owned, ownedObject{fmt.Sprint(path), func(t testing.TB) {
		gnmi.Delete(t, changes.dut, path)
	}})
}

// addQoSObject creates an absent object. Reuse an equivalent one without
// replacing or deleting it. Reject conflicts before applying the batch; a
// failed Set must leave the snapshot intact.
func addQoSObject[T any](t *testing.T, changes *qosChanges, path ygnmi.ConfigQuery[*T], value *T) {
	t.Helper()
	if prior, ok := configSnapshot(t, changes.dut, path); !ok {
		createQoSObject(changes, path, value)
	} else if !reflect.DeepEqual(value, prior) {
		t.Fatalf("conflicting existing QoS configuration at %v", path)
	}
}

// removeOwned deletes in reverse creation order, so that no object is removed
// while still referenced. A failure does not prevent the remaining deletes.
func removeOwned(t testing.TB, objects []ownedObject) {
	t.Helper()
	for _, object := range slices.Backward(objects) {
		if msg := testt.CaptureFatal(t, object.remove); msg != nil {
			t.Errorf("Cleanup: delete %s failed; check the DUT QoS configuration: %s", object.desc, *msg)
		}
	}
}

// queueCompatible checks the configured fields this test requires. Other
// fields of a pre-provisioned queue remain owned by the original configuration.
func queueCompatible(name, existing string, id, existingID *uint8) bool {
	return name == existing && (id == nil || (existingID != nil && *id == *existingID))
}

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

// buildScheduler adds the scheduler policy to q without pushing it.
// cfgplugins.NewQoSSchedulerPolicy does not set input weights.
func buildScheduler(t *testing.T, dut *ondatra.DUTDevice, q *oc.Qos, classes []trafficClass) {
	t.Helper()
	var policies []cfgplugins.SchedulerPolicy
	for _, c := range classes {
		policies = append(policies, cfgplugins.SchedulerPolicy{
			Sequence: c.sequence, SetPriority: c.sequence == 0, Priority: oc.Scheduler_Priority_STRICT,
			InputID: c.name, InputType: oc.Input_InputType_QUEUE, QueueName: c.queue,
		})
	}
	cfgplugins.NewQoSSchedulerPolicy(t, dut, q, policies)
	for _, c := range classes {
		q.GetSchedulerPolicy(scheduler).GetScheduler(c.sequence).GetInput(c.name).SetWeight(c.weight)
	}
}

func configureQoS(t *testing.T, dut *ondatra.DUTDevice, in, out *ondatra.Port, classes []trafficClass) {
	t.Helper()
	q := &oc.Qos{}
	var queues []string
	var terms []cfgplugins.QosClassifier
	id := qoscfg.QosInterfaceID(dut, out.Name())
	intf := q.GetOrCreateInterface(id)
	if !deviations.InterfaceRefConfigUnsupported(dut) {
		ref := intf.GetOrCreateInterfaceRef()
		ref.SetInterface(out.Name())
		if id != out.Name() {
			ref.SetSubinterface(0)
		}
	}
	output := intf.GetOrCreateOutput()
	output.GetOrCreateSchedulerPolicy().SetName(scheduler)
	for i, c := range classes {
		if c.queue == "" || slices.Contains(queues, c.queue) {
			t.Fatalf("%s: empty or duplicate queue %q", c.name, c.queue)
		}
		queues = append(queues, c.queue)
		queue := q.GetOrCreateQueue(c.queue)
		if deviations.QOSQueueRequiresID(dut) {
			queue.SetQueueId(uint8(i + 1))
		}
		q.GetOrCreateForwardingGroup(c.group()).SetOutputQueue(c.queue)
		output.GetOrCreateQueue(c.queue)
		term := cfgplugins.QosClassifier{TermID: strconv.Itoa(i), TargetGroup: c.group(), DscpSet: c.matches}
		term.Name, term.ClassType = classifier4, oc.Qos_Classifier_Type_IPV4
		terms = append(terms, term)
		term.Name, term.ClassType = classifier6, oc.Qos_Classifier_Type_IPV6
		terms = append(terms, term)
	}
	cfgplugins.NewQoSClassifierConfiguration(t, dut, q, terms)
	qoscfg.BuildInputClassifierAttachment(dut, q, in.Name(), oc.Input_Classifier_Type_IPV4, classifier4)
	qoscfg.BuildInputClassifierAttachment(dut, q, in.Name(), oc.Input_Classifier_Type_IPV6, classifier6)
	buildScheduler(t, dut, q, classes)
	// Only write the named list entries. Do not overwrite an existing object
	// that the teardown would then mistake for one created by this test.
	root := gnmi.OC().Qos()
	changes := &qosChanges{dut: dut, set: &gnmi.SetBatch{}}
	for _, name := range queues {
		path, want := root.Queue(name).Config(), q.GetQueue(name)
		old, ok := configSnapshot(t, dut, path)
		if !ok {
			createQoSObject(changes, path, want)
			continue
		}
		if !queueCompatible(name, old.GetName(), want.QueueId, old.QueueId) {
			t.Fatalf("queue %s conflicts with pre-existing queue name or ID", name)
		}
		t.Logf("DP-1.4: reuse existing queue %s without modifying it", name)
	}
	for _, c := range classes {
		addQoSObject(t, changes, root.ForwardingGroup(c.group()).Config(), q.GetForwardingGroup(c.group()))
	}
	for _, name := range []string{classifier4, classifier6} {
		addQoSObject(t, changes, root.Classifier(name).Config(), q.GetClassifier(name))
	}
	addQoSObject(t, changes, root.SchedulerPolicy(scheduler).Config(), q.GetSchedulerPolicy(scheduler))
	children := &bindingChanges{set: changes.set}
	for _, key := range []string{qoscfg.QosClassifierInterfaceID(dut, in.Name()), id} {
		path, want := root.Interface(key).Config(), q.GetInterface(key)
		old, ok := configSnapshot(t, dut, path)
		if !ok {
			createQoSObject(changes, path, want)
		} else if err := children.plan(key, want, old); err != nil {
			t.Fatalf("cannot reuse QoS interface %s: %v", key, err)
		}
	}
	if children.added+len(changes.owned) == 0 {
		return
	}
	applyConfig(t, func() { changes.set.Set(t, dut) }, func() {
		t.Log("DP-1.4: detach test-owned bindings before removing test-owned QoS objects")
		// Continue independent cleanup even if the child detach Set fails.
		defer removeOwned(t, changes.owned)
		if children.added != 0 {
			children.undo.Set(t, dut)
		}
	})
}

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
	for range min(maxQoSWatches, len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range work {
				// Reserve an equal share for each remaining wave of workers.
				// The first wave takes two shares, because it also waits for
				// the DUT to converge after the Set. Fast successes release
				// their unused time to later jobs.
				waves := (len(jobs) - index + maxQoSWatches - 1) / maxQoSWatches
				budget := time.Until(deadline) / time.Duration(waves)
				if index < maxQoSWatches {
					budget = 2 * time.Until(deadline) / time.Duration(waves+1)
				}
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

type qosChecks struct {
	client         *ygnmi.Client
	configReadback bool
	jobs           []func(context.Context) error
}

func newQoSChecks(t *testing.T, dut *ondatra.DUTDevice, configReadback bool) *qosChecks {
	t.Helper()
	client, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Fatalf("ygnmi.NewClient(%q) failed: %v", dut.Name(), err)
	}
	return &qosChecks{client: client, configReadback: configReadback}
}

// run starts a new watch only after a worker has released its previous one.
// Each job uses the same subtest deadline and reports its own path on failure.
func (checks *qosChecks) run(ctx context.Context, t *testing.T) bool {
	t.Helper()
	errs := runChecks(ctx, checks.jobs)
	for _, err := range errs {
		t.Error(err)
	}
	return len(errs) == 0
}

// checkStateOrConfig is only for leaves with a documented state gap on a
// platform with qos_get_state_path_unsupported. It selects the RPC before
// issuing any request. A failed state watch never falls back to configuration.
func checkStateOrConfig[T any](checks *qosChecks, state ygnmi.SingletonQuery[T], config ygnmi.ConfigQuery[T], want T, equal func(T, T) bool) {
	if !checks.configReadback {
		watchLeaf(checks, state, want, func(v T, present bool) bool { return present && equal(v, want) })
		return
	}
	checks.jobs = append(checks.jobs, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%v: config Get not started, want %v: %w", config, want, err)
		}
		value, err := ygnmi.Lookup[T](ctx, checks.client, config, ygnmi.WithUseGet())
		if err != nil {
			return fmt.Errorf("config Get(%v), want %v: %w", config, want, err)
		}
		if got, present := value.Val(); !present || !equal(got, want) {
			return fmt.Errorf("config Get(%v): got %v, want %v", config, value, want)
		}
		return nil
	})
}

func watchLeaf[T any](checks *qosChecks, query ygnmi.SingletonQuery[T], want any, done func(v T, present bool) bool, opts ...ygnmi.Option) {
	checks.jobs = append(checks.jobs, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%v: watch not started before deadline, want %v: %w", query, want, err)
		}
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		watcher := ygnmi.Watch(watchCtx, checks.client, query, func(v *ygnmi.Value[T]) error {
			if done(v.Val()) {
				return nil
			}
			return ygnmi.Continue
		}, opts...)
		if last, err := watcher.Await(); err != nil {
			return fmt.Errorf("ygnmi.Watch(%v): last value %v, want %v: %w", query, last, want, err)
		}
		return nil
	})
}

func equal[T comparable](a, b T) bool { return a == b }

// checkState verifies operational state on every platform.
func checkState[T comparable](checks *qosChecks, state ygnmi.SingletonQuery[T], want T) {
	watchLeaf(checks, state, want, func(v T, present bool) bool { return present && v == want })
}

// sameDSCPSet compares DSCP leaf-lists without modifying the inputs.
func sameDSCPSet(a, b []uint8) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// Each component has a shared deadline rather than one full timeout per leaf.
// Only the leaves passed to checkStateOrConfig may be read from configuration.
func verifyQoS(t *testing.T, dut *ondatra.DUTDevice, in, outStateID string, classes []trafficClass) {
	q := gnmi.OC().Qos()
	configReadback := deviations.QosGetStatePathUnsupported(dut)
	outputState := q.Interface(outStateID).Output()
	outputConfig := q.Interface(qoscfg.QosInterfaceID(dut, outStateID)).Output()
	t.Run("classifiers", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
		defer cancel()
		checks := newQoSChecks(t, dut, configReadback)
		for _, family := range []struct {
			name    string
			kind    oc.E_Qos_Classifier_Type
			binding oc.E_Input_Classifier_Type
		}{
			{classifier4, oc.Qos_Classifier_Type_IPV4, oc.Input_Classifier_Type_IPV4},
			{classifier6, oc.Qos_Classifier_Type_IPV6, oc.Input_Classifier_Type_IPV6},
		} {
			cl := q.Classifier(family.name)
			checkStateOrConfig(checks, cl.Name().State(), cl.Name().Config(), family.name, equal)
			checkState(checks, cl.Type().State(), family.kind)
			binding := q.Interface(qoscfg.QosClassifierInterfaceID(dut, in)).Input().Classifier(family.binding)
			checkStateOrConfig(checks, binding.Name().State(), binding.Name().Config(), family.name, equal)
			checkState(checks, binding.Type().State(), family.binding)
			for i, c := range classes {
				id := strconv.Itoa(i)
				term := cl.Term(id)
				checkState(checks, term.Id().State(), id)
				checkState(checks, term.Actions().TargetGroup().State(), c.group())
				if family.kind == oc.Qos_Classifier_Type_IPV6 {
					watchLeaf(checks, term.Conditions().Ipv6().DscpSet().State(), c.matches, func(v []uint8, present bool) bool {
						return present && sameDSCPSet(v, c.matches)
					})
				} else {
					dscp := term.Conditions().Ipv4().DscpSet()
					checkStateOrConfig(checks, dscp.State(), dscp.Config(), c.matches, sameDSCPSet)
				}
			}
		}
		checks.run(ctx, t)
	})
	t.Run("queues", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
		defer cancel()
		checks := newQoSChecks(t, dut, configReadback)
		for _, c := range classes {
			fg := q.ForwardingGroup(c.group())
			checkStateOrConfig(checks, fg.Name().State(), fg.Name().Config(), c.group(), equal)
			checkStateOrConfig(checks, fg.OutputQueue().State(), fg.OutputQueue().Config(), c.queue, equal)
			name := q.Queue(c.queue).Name()
			checkStateOrConfig(checks, name.State(), name.Config(), c.queue, equal)
			checkState(checks, outputState.Queue(c.queue).Name().State(), c.queue)
		}
		checks.run(ctx, t)
	})
	t.Run("scheduler", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
		defer cancel()
		checks := newQoSChecks(t, dut, configReadback)
		policy := q.SchedulerPolicy(scheduler)
		checkStateOrConfig(checks, policy.Name().State(), policy.Name().Config(), scheduler, equal)
		state := outputState.SchedulerPolicy().Name().State()
		config := outputConfig.SchedulerPolicy().Name().Config()
		checkStateOrConfig(checks, state, config, scheduler, equal)
		for _, seq := range []uint32{0, 1} {
			s := policy.Scheduler(seq)
			checkState(checks, s.Sequence().State(), seq)
			if seq == 0 {
				checkState(checks, s.Priority().State(), oc.Scheduler_Priority_STRICT)
			}
		}
		for _, c := range classes {
			input := policy.Scheduler(c.sequence).Input(c.name)
			checkState(checks, input.Id().State(), c.name)
			checkState(checks, input.InputType().State(), oc.Input_InputType_QUEUE)
			checkState(checks, input.Queue().State(), c.queue)
			checkState(checks, input.Weight().State(), c.weight)
		}
		checks.run(ctx, t)
	})
}

// OTG percentages refer to the source port. Scale down for slower egress links.
func flowRate(t *testing.T, dut *ondatra.DUTDevice, in, out *ondatra.Port) float32 {
	speed := func(p *ondatra.Port) uint64 {
		bps := fptest.EthernetSpeedToUint64(fptest.GetIfSpeed(t, p))
		if bps == 0 {
			bps = fptest.EthernetSpeedToUint64(gnmi.Get(t, dut, gnmi.OC().Interface(p.Name()).Ethernet().PortSpeed().State()))
		}
		if bps == 0 {
			t.Fatalf("unknown line rate for %s", p.Name())
		}
		return bps
	}
	source, sink := speed(in), speed(out)
	return 3 * float32(min(source, sink)) / float32(source)
}

func configureTraffic(t *testing.T, ate *ondatra.ATEDevice, classes []trafficClass, rate float32) gosnappi.Config {
	top := gosnappi.NewConfig()
	src.AddToOTG(top, ate.Port(t, "port1"), &ingress)
	dst.AddToOTG(top, ate.Port(t, "port2"), &egress)
	for _, c := range classes {
		for _, family := range []string{"IPv4", "IPv6"} {
			flow := top.Flows().Add().SetName(c.flow(family))
			flow.Metrics().SetEnable(true)
			flow.TxRx().Device().SetTxNames([]string{src.Name + "." + family}).SetRxNames([]string{dst.Name + "." + family})
			flow.Packet().Add().Ethernet().Src().SetValue(src.MAC)
			if family == "IPv4" {
				ip := flow.Packet().Add().Ipv4()
				ip.Src().SetValue(src.IPv4)
				ip.Dst().SetValue(dst.IPv4)
				ip.Priority().Dscp().Phb().SetValue(uint32(c.dscp))
			} else {
				ip := flow.Packet().Add().Ipv6()
				ip.Src().SetValue(src.IPv6)
				ip.Dst().SetValue(dst.IPv6)
				ip.TrafficClass().SetValue(uint32(c.dscp) << 2) // Low two bits are ECN.
			}
			flow.Size().SetFixed(c.frameSize)
			flow.Rate().SetPercentage(rate)
		}
	}
	return top
}

type queueCounters[T any] struct{ txPkts, txOctets, dropPkts, dropOctets T }

type queries = queueCounters[ygnmi.SingletonQuery[uint64]]
type snapshot = map[string]queueCounters[uint64]

func counterQueries(id string, classes []trafficClass) map[string]queries {
	counters := make(map[string]queries)
	for _, c := range classes {
		q := gnmi.OC().Qos().Interface(id).Output().Queue(c.queue)
		counters[c.queue] = queries{q.TransmitPkts().State(), q.TransmitOctets().State(), q.DroppedPkts().State(), q.DroppedOctets().State()}
	}
	return counters
}

// Wait for newly configured queues to publish all four leaves before the Get.
// An absent drop counter is not equivalent to an explicit zero.
func awaitCounterPresence(t *testing.T, dut *ondatra.DUTDevice, counters map[string]queries) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
	defer cancel()
	// Setup readback deviations do not apply to operational counters.
	checks := newQoSChecks(t, dut, false)
	for _, q := range counters {
		for _, leaf := range []ygnmi.SingletonQuery[uint64]{q.txPkts, q.txOctets, q.dropPkts, q.dropOctets} {
			watchLeaf(checks, leaf, "a present counter", func(_ uint64, present bool) bool { return present })
		}
	}
	if !checks.run(ctx, t) {
		t.Fatal("DP-1.4: incomplete counter presence; cannot establish the pre-traffic baseline")
	}
}

// queueSnapshot reads the response rather than scalar getters: a getter would
// turn a missing counter into zero, which would silently pass the drop checks.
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

// readCounters requests every required leaf in a single Get STATE. A missing
// path invalidates the snapshot, even when the expected value would be zero.
func readCounters(t *testing.T, dut *ondatra.DUTDevice, id string, classes []trafficClass) snapshot {
	t.Helper()
	batch := gnmi.OCBatch()
	for _, c := range classes {
		q := gnmi.OC().Qos().Interface(id).Output().Queue(c.queue)
		batch.AddPaths(q.TransmitPkts(), q.TransmitOctets(), q.DroppedPkts(), q.DroppedOctets())
	}
	dev := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithUseGet())
	result := gnmi.Lookup(t, dev, batch.State())
	root, present := result.Val()
	if !present || root == nil || result.ComplianceErrors != nil {
		t.Fatalf("invalid Get STATE snapshot on %s: present=%t, errors=%v", id, present, result.ComplianceErrors)
	}
	output := root.GetQos().GetInterface(id).GetOutput()
	values := make(snapshot, len(classes))
	for _, c := range classes {
		v, err := queueSnapshot(output.GetQueue(c.queue))
		if err != nil {
			t.Errorf("Get STATE %s queue %s: %v", id, c.queue, err)
			continue
		}
		values[c.queue] = v
	}
	if len(values) != len(classes) {
		t.Fatalf("incomplete Get STATE snapshot: %d/%d queues", len(values), len(classes))
	}
	return values
}

func checkStream(t *testing.T, dut *ondatra.DUTDevice, counters map[string]queries, interval time.Duration, cadence bool) {
	t.Helper()
	opts := samplestream.CadenceOptions{Interval: interval, Timeout: 16 * interval, MinUpdates: 10, TolerancePct: 50}
	// Enumerate the expected queue/leaf pairs independently of the sync response.
	// Otherwise an entirely missing leaf could silently disappear from the test.
	var paths []*gpb.Path
	for _, q := range counters {
		leaves := []ygnmi.SingletonQuery[uint64]{q.txOctets}
		if cadence {
			leaves = append(leaves, q.txPkts, q.dropPkts, q.dropOctets)
		}
		for _, leaf := range leaves {
			path, _, err := ygnmi.ResolvePath(leaf.PathStruct())
			if err != nil {
				t.Fatalf("resolve %v: %v", leaf, err)
			}
			paths = append(paths, path)
		}
	}
	samples, err := samplestream.CollectPostSync(t, dut, paths, opts)
	if err != nil {
		t.Errorf("collect %v SAMPLE: %v", interval, err)
	}
	allowUnchangedDropTS := deviations.QosDropCounterUnchangedTimestampAllowed(dut)
	for key, updates := range samples {
		t.Logf("%s: %d post-sync updates at %v", key, len(updates), interval)
		if cadence {
			leafOpts := opts
			if strings.HasSuffix(key, "/dropped-pkts") || strings.HasSuffix(key, "/dropped-octets") {
				leafOpts.AllowUnchangedZeroTimestamp = allowUnchangedDropTS
			}
			for _, err := range samplestream.VerifyCadence(key, updates, leafOpts) {
				t.Error(err)
			}
		} else if len(updates) < opts.MinUpdates {
			t.Errorf("%s: got %d updates, want at least %d", key, len(updates), opts.MinUpdates)
		}
		if strings.HasSuffix(key, "/transmit-pkts") || strings.HasSuffix(key, "/transmit-octets") {
			for _, err := range samplestream.VerifyStrictlyIncreasing(key, updates) {
				t.Error(err)
			}
		}
	}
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

// waitStable shares one deadline and the watch limit across all queues.
func waitStable(t *testing.T, dut *ondatra.DUTDevice, counters map[string]queries, before snapshot, received map[string]uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
	defer cancel()
	checks := newQoSChecks(t, dut, false)
	for name, q := range counters {
		want := fmt.Sprintf("two consecutive equal values covering %d packets after %d", received[name], before[name].txPkts)
		watchLeaf(checks, q.txPkts, want, stablePackets(before[name].txPkts, received[name]),
			ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(5*time.Second))
	}
	checks.run(ctx, t)
}

// Absence is not equivalent to false in OTG telemetry.
func flowStopped(v *ygnmi.Value[bool]) bool {
	if v == nil {
		return false
	}
	transmitting, present := v.Val()
	return present && !transmitting
}

// awaitFlowStops checks the same per-flow transmit leaf as GetFlowStats.
// A multi-path OTG subscription can time out without delivering any value.
// Start each watch before waiting, using a single deadline for all flows.
func awaitFlowStops(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) {
	t.Helper()
	flows := top.Flows().Items()
	if len(flows) == 0 {
		t.Fatal("DP-1.4.2: no configured flows to verify")
	}
	deadline := time.Now().Add(convergenceTimeout)
	watchers := make([]*gnmi.Watcher[bool], 0, len(flows))
	for _, flow := range flows {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("DP-1.4.2: deadline expired before starting stop watch for %s", flow.Name())
		}
		w := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flow.Name()).Transmit().State(), remaining, flowStopped)
		defer w.Cancel()
		watchers = append(watchers, w)
	}
	var unresolved []string
	for i, w := range watchers {
		if last, ok := w.Await(t); !ok {
			unresolved = append(unresolved, fmt.Sprintf("%s (last: %v)", flows[i].Name(), last))
		}
	}
	if len(unresolved) > 0 {
		t.Fatalf("DP-1.4.2: transmit=false not confirmed within %v for %d/%d flows: %s", convergenceTimeout, len(unresolved), len(flows), strings.Join(unresolved, ", "))
	}
}

func receivedPackets(t *testing.T, ate *ondatra.ATEDevice, classes []trafficClass) map[string]uint64 {
	t.Helper()
	totals := make(map[string]uint64)
	for _, c := range classes {
		var received uint64
		for _, family := range []string{"IPv4", "IPv6"} {
			name := c.flow(family)
			tx, rx := otgutils.GetFlowStats(t, ate.OTG(), name, convergenceTimeout)
			if tx == 0 || tx != rx {
				t.Errorf("flow %s: tx=%d rx=%d, want equal nonzero counts", name, tx, rx)
			}
			if rx > ^uint64(0)-received {
				t.Fatalf("queue %s: combined receive count overflows", c.queue)
			}
			received += rx
		}
		totals[c.queue] = received
	}
	return totals
}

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

func verifyTraffic(t *testing.T, classes []trafficClass, before, after snapshot, totals map[string]uint64, excludesHeader bool) {
	t.Helper()
	t.Logf("DP-1.4.2: transmit-octets excludes untagged Ethernet header: %t", excludesHeader)
	for _, c := range classes {
		received := totals[c.queue]
		start, end := before[c.queue], after[c.queue]
		for _, err := range counterErrors(start, end, received, uint64(c.frameSize), excludesHeader) {
			t.Errorf("queue %s: %v", c.queue, err)
		}
		t.Logf("DP-1.4.2: queue %s, received %d packets, counters before=%+v after=%+v", c.queue, received, start, end)
	}
}
