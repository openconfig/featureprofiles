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
	"reflect"
	"slices"
	"strconv"
	"strings"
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
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	scheduler          = "scheduler"
	classifier4        = "dscp_based_classifier_ipv4"
	classifier6        = "dscp_based_classifier_ipv6"
	convergenceTimeout = time.Minute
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

// chassisModel returns no model when the chassis cannot be identified uniquely.
// In that case the octet check retains the full-frame requirement.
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
	excludesHeader, err := deviations.QOSOctetsForChassis(dut.Vendor(), dut.Version(), func() string {
		model = chassisModel(t, dut)
		return model
	})
	if err != nil {
		t.Fatalf("deviations.QOSOctetsForChassis(%v, %q, chassis=%q): %v", dut.Vendor(), dut.Version(), model, err)
	}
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

// configSnapshot refuses partial data: rollback must never depend on an
// incomplete decode of the device's configuration.
func configSnapshot[T any](t *testing.T, dut *ondatra.DUTDevice, query ygnmi.ConfigQuery[T]) T {
	t.Helper()
	dev := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithUseGet())
	got := gnmi.LookupConfig(t, dev, query)
	if got.ComplianceErrors != nil {
		t.Fatalf("cannot safely snapshot %v: %v", query, got.ComplianceErrors)
	}
	v, present := got.Val()
	if !present {
		var zero T
		return zero
	}
	return v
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
		prior := configSnapshot(t, dut, path.Config())
		if prior == nil {
			prior = &oc.Interface{}
		}
		undo := &gnmi.SetBatch{}
		intf := a.NewOCInterface(name, dut)
		// Name is the physical port key, never an object to delete on rollback.
		gnmi.BatchReplace(batch, path.Name().Config(), name)
		replaceField(batch, undo, path.Description().Config(), a.Desc, prior.GetDescription(), prior.Description != nil)
		// Type is mandatory for an existing physical interface. An absent
		// config readback does not make it safe to delete this leaf.
		if prior.Type != 0 && prior.Type != intf.Type {
			t.Fatalf("%s: incompatible existing interface type %v, want %v", name, prior.Type, intf.Type)
		}
		gnmi.BatchReplace(batch, path.Type().Config(), intf.Type)
		replaceField(batch, undo, path.Enabled().Config(), true, prior.GetEnabled(), prior.Enabled != nil)
		if deviations.ExplicitPortSpeed(dut) {
			speed := prior.GetEthernet().GetPortSpeed()
			replaceField(batch, undo, path.Ethernet().PortSpeed().Config(), fptest.GetIfSpeed(t, link.p), speed, speed != 0)
		}
		sub := path.Subinterface(0)
		want := intf.GetSubinterface(0)
		if old := prior.GetSubinterface(0); old == nil {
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
			id := fptest.NetworkInstanceInterfaceID(name, subinterface)
			assignment := gnmi.OC().NetworkInstance(ni).Interface(id).Config()
			if configSnapshot(t, dut, assignment) == nil {
				applyConfig(t, func() {
					fptest.AssignToNetworkInstance(t, dut, name, ni, subinterface)
				}, func() { gnmi.Delete(t, dut, assignment) })
			}
		}
		gnmi.Await(t, dut, gnmi.OC().Interface(name).OperStatus().State(), convergenceTimeout, oc.Interface_OperStatus_UP)
	}
}

// addQoSObject returns true only for entries owned by this test. Reuse
// equivalent objects without replacing or deleting them. Reject conflicts
// before applying the batch; a failed Set must leave the snapshot intact.
func addQoSObject[T any](t *testing.T, batch *gnmi.SetBatch, path ygnmi.ConfigQuery[*T], value, prior *T) bool {
	t.Helper()
	if prior != nil {
		if !reflect.DeepEqual(value, prior) {
			t.Fatalf("conflicting existing QoS configuration at %v", path)
		}
		return false
	}
	gnmi.BatchReplace(batch, path, value)
	return true
}

func configureQoS(t *testing.T, dut *ondatra.DUTDevice, in, out *ondatra.Port, classes []trafficClass) {
	t.Helper()
	q := &oc.Qos{}
	var queues, groups []string
	var terms []cfgplugins.QosClassifier
	var policies []cfgplugins.SchedulerPolicy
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
		groups = append(groups, c.group())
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
		policies = append(policies, cfgplugins.SchedulerPolicy{
			Sequence: c.sequence, SetPriority: c.sequence == 0, Priority: oc.Scheduler_Priority_STRICT,
			InputID: c.name, InputType: oc.Input_InputType_QUEUE, QueueName: c.queue,
			SetWeight: true, Weight: c.weight,
		})
	}
	cfgplugins.NewQoSClassifierConfiguration(t, dut, q, terms)
	qoscfg.BuildInputClassifierAttachment(dut, q, in.Name(), oc.Input_Classifier_Type_IPV4, classifier4)
	qoscfg.BuildInputClassifierAttachment(dut, q, in.Name(), oc.Input_Classifier_Type_IPV6, classifier6)
	cfgplugins.NewQoSSchedulerPolicy(t, dut, q, policies)
	// Only write the named list entries. Do not overwrite an existing object
	// that the teardown would then mistake for one created by this test.
	root := gnmi.OC().Qos()
	prior := configSnapshot(t, dut, root.Config())
	if prior == nil {
		prior = &oc.Qos{}
	}
	var newBindings, newPolicies, newClassifiers, newGroups, newQueues []string
	batch := &gnmi.SetBatch{}
	for _, name := range queues {
		want, old := q.GetQueue(name), prior.GetQueue(name)
		if old != nil {
			if !queueCompatible(name, old.GetName(), want.QueueId, old.QueueId) {
				t.Fatalf("queue %s conflicts with pre-existing queue name or ID", name)
			}
			t.Logf("DP-1.4: reuse existing queue %s without modifying it", name)
			continue
		}
		gnmi.BatchReplace(batch, root.Queue(name).Config(), want)
		newQueues = append(newQueues, name)
	}
	for _, name := range groups {
		if addQoSObject(t, batch, root.ForwardingGroup(name).Config(), q.GetForwardingGroup(name), prior.GetForwardingGroup(name)) {
			newGroups = append(newGroups, name)
		}
	}
	for _, name := range []string{classifier4, classifier6} {
		if addQoSObject(t, batch, root.Classifier(name).Config(), q.GetClassifier(name), prior.GetClassifier(name)) {
			newClassifiers = append(newClassifiers, name)
		}
	}
	if addQoSObject(t, batch, root.SchedulerPolicy(scheduler).Config(), q.GetSchedulerPolicy(scheduler), prior.GetSchedulerPolicy(scheduler)) {
		newPolicies = append(newPolicies, scheduler)
	}
	children := &bindingChanges{set: batch}
	for _, key := range []string{qoscfg.QosClassifierInterfaceID(dut, in.Name()), id} {
		want, old := q.GetInterface(key), prior.GetInterface(key)
		if old == nil {
			gnmi.BatchReplace(batch, root.Interface(key).Config(), want)
			newBindings = append(newBindings, key)
		} else if err := children.plan(key, want, old); err != nil {
			t.Fatalf("cannot reuse QoS interface %s: %v", key, err)
		}
	}
	if children.added+len(newBindings)+len(newPolicies)+len(newClassifiers)+len(newGroups)+len(newQueues) == 0 {
		return
	}
	applyConfig(t, func() { batch.Set(t, dut) }, func() {
		t.Log("DP-1.4: detach test-owned bindings before removing test-owned QoS objects")
		// Continue independent cleanup even if the child detach Set fails.
		defer qoscfg.CleanupQosSetupWithSchedulerPolicies(t, dut, newBindings, newPolicies, newClassifiers, newGroups, newQueues)
		if children.added != 0 {
			children.undo.Set(t, dut)
		}
	})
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

// checkSetupValue selects the approved setup RPC before issuing any request.
// A failed state watch never falls back to a configuration read.
func checkSetupValue[T any](checks *qosChecks, state ygnmi.SingletonQuery[T], config ygnmi.ConfigQuery[T], want T, equal func(T, T) bool) {
	if !checks.configReadback {
		watchLeaf(checks, state, want, func(v T) bool { return equal(v, want) })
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

func watchLeaf[T any](checks *qosChecks, query ygnmi.SingletonQuery[T], want any, matches func(T) bool) {
	checks.jobs = append(checks.jobs, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("%v: watch not started before deadline, want %v: %w", query, want, err)
		}
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		watcher := ygnmi.Watch(watchCtx, checks.client, query, func(v *ygnmi.Value[T]) error {
			got, ok := v.Val()
			if ok && matches(got) {
				return nil
			}
			return ygnmi.Continue
		})
		if last, err := watcher.Await(); err != nil {
			return fmt.Errorf("ygnmi.Watch(%v): last value %v, want %v: %w", query, last, want, err)
		}
		return nil
	})
}

func checkQoSLeaf[T comparable](checks *qosChecks, state ygnmi.SingletonQuery[T], config ygnmi.ConfigQuery[T], want T) {
	checkSetupValue(checks, state, config, want, func(a, b T) bool { return a == b })
}

// Each component has a shared deadline rather than one full timeout per leaf.
func verifyQoS(t *testing.T, dut *ondatra.DUTDevice, in, outStateID string, classes []trafficClass) {
	q := gnmi.OC().Qos()
	configReadback := deviations.QosGetStatePathUnsupported(dut) || deviations.StatePathsUnsupported(dut)
	outputState := q.Interface(outStateID).Output()
	outputConfig := q.Interface(qoscfg.QosInterfaceID(dut, outStateID)).Output()
	t.Run("classifiers", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
		defer cancel()
		checks := newQoSChecks(t, dut, configReadback)
		checkDSCP := func(state ygnmi.SingletonQuery[[]uint8], config ygnmi.ConfigQuery[[]uint8], want []uint8) {
			checkSetupValue(checks, state, config, want, qoscfg.SameDSCPSet)
		}
		for _, family := range []struct {
			name    string
			kind    oc.E_Qos_Classifier_Type
			binding oc.E_Input_Classifier_Type
		}{
			{classifier4, oc.Qos_Classifier_Type_IPV4, oc.Input_Classifier_Type_IPV4},
			{classifier6, oc.Qos_Classifier_Type_IPV6, oc.Input_Classifier_Type_IPV6},
		} {
			cl := q.Classifier(family.name)
			checkQoSLeaf(checks, cl.Name().State(), cl.Name().Config(), family.name)
			checkQoSLeaf(checks, cl.Type().State(), cl.Type().Config(), family.kind)
			binding := q.Interface(qoscfg.QosClassifierInterfaceID(dut, in)).Input().Classifier(family.binding)
			checkQoSLeaf(checks, binding.Name().State(), binding.Name().Config(), family.name)
			checkQoSLeaf(checks, binding.Type().State(), binding.Type().Config(), family.binding)
			for i, c := range classes {
				id := strconv.Itoa(i)
				term := cl.Term(id)
				checkQoSLeaf(checks, term.Id().State(), term.Id().Config(), id)
				target := term.Actions().TargetGroup()
				checkQoSLeaf(checks, target.State(), target.Config(), c.group())
				if family.kind == oc.Qos_Classifier_Type_IPV6 {
					dscp := term.Conditions().Ipv6().DscpSet()
					checkDSCP(dscp.State(), dscp.Config(), c.matches)
				} else {
					dscp := term.Conditions().Ipv4().DscpSet()
					checkDSCP(dscp.State(), dscp.Config(), c.matches)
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
			checkQoSLeaf(checks, fg.Name().State(), fg.Name().Config(), c.group())
			checkQoSLeaf(checks, fg.OutputQueue().State(), fg.OutputQueue().Config(), c.queue)
			name := q.Queue(c.queue).Name()
			checkQoSLeaf(checks, name.State(), name.Config(), c.queue)
			state := outputState.Queue(c.queue).Name().State()
			config := outputConfig.Queue(c.queue).Name().Config()
			checkQoSLeaf(checks, state, config, c.queue)
		}
		checks.run(ctx, t)
	})
	t.Run("scheduler", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), convergenceTimeout)
		defer cancel()
		checks := newQoSChecks(t, dut, configReadback)
		policy := q.SchedulerPolicy(scheduler)
		checkQoSLeaf(checks, policy.Name().State(), policy.Name().Config(), scheduler)
		state := outputState.SchedulerPolicy().Name().State()
		config := outputConfig.SchedulerPolicy().Name().Config()
		checkQoSLeaf(checks, state, config, scheduler)
		for _, seq := range []uint32{0, 1} {
			s := policy.Scheduler(seq)
			checkQoSLeaf(checks, s.Sequence().State(), s.Sequence().Config(), seq)
			if seq == 0 {
				checkQoSLeaf(checks, s.Priority().State(), s.Priority().Config(), oc.Scheduler_Priority_STRICT)
			}
		}
		for _, c := range classes {
			input := policy.Scheduler(c.sequence).Input(c.name)
			checkQoSLeaf(checks, input.Id().State(), input.Id().Config(), c.name)
			checkQoSLeaf(checks, input.InputType().State(), input.InputType().Config(), oc.Input_InputType_QUEUE)
			checkQoSLeaf(checks, input.Queue().State(), input.Queue().Config(), c.queue)
			checkQoSLeaf(checks, input.Weight().State(), input.Weight().Config(), c.weight)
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
			watchLeaf(checks, leaf, "a present counter", func(uint64) bool { return true })
		}
	}
	if !checks.run(ctx, t) {
		t.Fatal("DP-1.4: incomplete counter presence; cannot establish the pre-traffic baseline")
	}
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
	for key, updates := range samples {
		t.Logf("%s: %d post-sync updates at %v", key, len(updates), interval)
		if cadence {
			for _, err := range samplestream.VerifyCadence(key, updates, opts) {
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

func waitStable(t *testing.T, dut *ondatra.DUTDevice, counters map[string]queries, before snapshot, received map[string]uint64) {
	t.Helper()
	dev := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(5*time.Second))
	watches := make(map[string]*gnmi.Watcher[uint64])
	for name, q := range counters {
		stable := stablePackets(before[name].txPkts, received[name])
		w := gnmi.Watch(t, dev, q.txPkts, convergenceTimeout, func(v *ygnmi.Value[uint64]) bool { return stable(v.Val()) })
		defer w.Cancel()
		watches[name] = w
	}
	for name, w := range watches {
		if v, ok := w.Await(t); !ok {
			t.Errorf("queue %s transmit-pkts did not settle in 60s; last: %v", name, v)
		}
	}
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
