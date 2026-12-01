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

package ingress_police_policy_counters_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/functional-translators/registrar"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	vlanID        = 100
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	policyName      = "policer-policy"
	profileName     = "profile-1g"
	policerShared   = "policer-shared"
	policerSingle   = "policer-single"
	policerFallback = "policer-fallback"
	counterShared   = "shared-100"
	counterSingle   = "single-200"
	counterFallback = "fallback-300"
	nhgFallbackV4   = "NHG-FALLBACK-V4"
	nhgFallbackV6   = "NHG-FALLBACK-V6"

	policerCIR = 1_000_000_000 // bps
	policerBC  = 1_500_000     // bytes

	ruleSharedV4   = 10
	ruleSharedV6   = 20
	ruleSingleV4   = 30
	ruleFallbackV4 = 40
	ruleFallbackV6 = 50

	flowSharedV4   = "flow-shared-v4"
	flowSharedV6   = "flow-shared-v6"
	flowSingleV4   = "flow-single-v4"
	flowFallbackV4 = "flow-fallback-v4"
	flowFallbackV6 = "flow-fallback-v6"

	frameSize           = 1000 // bytes
	trafficDuration     = 30 * time.Second
	longTrafficDuration = 300 * time.Second
	trafficStopTimeout  = 60 * time.Second

	// sampleInterval is the sample interval of all subscriptions to the
	// counters.
	sampleInterval = 30 * time.Second
	// streamingActiveTimeout is the time allowed from creating the DP-2.7.6
	// subscription until a sample interval reports every counter above its
	// pre-traffic value.
	streamingActiveTimeout = 4 * sampleInterval
	// streamingRounds is the number of consecutive sample intervals validated
	// for counter growth in DP-2.7.6, starting with the first active sample
	// interval.
	streamingRounds = 6
	// intervalTolerance is the allowed difference between the sample interval
	// and the time between the updates of two sample intervals.
	intervalTolerance = 10 * time.Second
	// roundQuiet is the time without notifications after which the updates of
	// one sample interval are considered complete.
	roundQuiet = 2 * time.Second
	// firstUpdateTimeout is the time allowed for the first update of all
	// counters on a new subscription.
	firstUpdateTimeout = 60 * time.Second
	// settleTimeout is the time allowed for the counters to account for the
	// traffic and to stop changing after the traffic stops.
	settleTimeout = 5 * sampleInterval
	// removalGraceIntervals is the number of sample intervals after a
	// policy-counter was removed in which the DUT may still send updates which
	// it collected before the removal.
	removalGraceIntervals = 2
	// removalCheckIntervals is the number of sample intervals in which the DUT
	// must not send updates for a policy-counter which was removed.
	removalCheckIntervals = 2
	// portUpTimeout is the time allowed for the DUT ports to come up after they
	// are configured.
	portUpTimeout = 2 * time.Minute
	// hardwareInitTimeout is the time allowed for the forwarding plane of the
	// DUT after the hardware configuration changed.
	hardwareInitTimeout = 10 * time.Minute
	// hardwareInitStableTime is the time for which the DUT ports must stay up
	// after the hardware configuration changed.
	hardwareInitStableTime = time.Minute
	// hardwareInitPollInterval is the interval at which the DUT ports are read
	// after the hardware configuration changed.
	hardwareInitPollInterval = 10 * time.Second

	pktTolerance  = 0.01 // counter packets against ATE frames
	byteTolerance = 0.03 // counter bytes against counter packets * frame size
	lossTolerance = 2.0  // percentage points of ATE packet loss

	conformingPkts  = "conforming-pkts"
	conformingBytes = "conforming-bytes"
	exceedingPkts   = "exceeding-pkts"
	exceedingBytes  = "exceeding-bytes"
)

var (
	dutPort1 = attrs.Attributes{Desc: "dutPort1", IPv4: "192.0.2.1", IPv6: "2001:db8:0:1::1", IPv4Len: ipv4PrefixLen, IPv6Len: ipv6PrefixLen}
	atePort1 = attrs.Attributes{Name: "atePort1", MAC: "02:00:01:01:01:01", IPv4: "192.0.2.2", IPv6: "2001:db8:0:1::2", IPv4Len: ipv4PrefixLen, IPv6Len: ipv6PrefixLen}
	dutPort2 = attrs.Attributes{Desc: "dutPort2", IPv4: "192.0.2.5", IPv6: "2001:db8:0:2::1", IPv4Len: ipv4PrefixLen, IPv6Len: ipv6PrefixLen}
	atePort2 = attrs.Attributes{Name: "atePort2", MAC: "02:00:02:01:01:01", IPv4: "192.0.2.6", IPv6: "2001:db8:0:2::2", IPv4Len: ipv4PrefixLen, IPv6Len: ipv6PrefixLen}

	// staticRoutes are the destinations which are routed to ATE port2 without
	// a next-hop-group, keyed by prefix.
	staticRoutes = map[string]string{
		"198.51.100.0/26":   atePort2.IPv4,
		"2001:db8:100::/64": atePort2.IPv6,
		"198.51.100.64/26":  atePort2.IPv4,
	}

	nextHopGroups = []cfgplugins.StaticIPNextHopGroup{
		{Name: nhgFallbackV4, NextHops: []string{atePort2.IPv4}, Prefixes: []string{"198.51.100.128/26"}},
		{Name: nhgFallbackV6, NextHops: []string{atePort2.IPv6}, Prefixes: []string{"2001:db8:300::/64"}},
	}

	allCounters   = []string{counterShared, counterSingle, counterFallback}
	counterLeaves = []string{conformingPkts, conformingBytes, exceedingPkts, exceedingBytes}

	// counterSchemaPath is the path of the container which holds the policer
	// counters of a policy-counter.
	counterSchemaPath = []string{"network-instances", "network-instance", "policy-forwarding", "policies", "policy", "policy-counters", "policy-counter", "state", "counters"}

	// flows are the traffic flows of the test. All flows are sent from ATE
	// port1.100 and are received on ATE port2.
	flows = []flowDef{
		{name: flowSharedV4, dst: "198.51.100.1", counter: counterShared},
		{name: flowSharedV6, ipv6: true, dst: "2001:db8:100::1", counter: counterShared},
		{name: flowSingleV4, dst: "198.51.100.65", counter: counterSingle},
		{name: flowFallbackV4, dst: "198.51.100.129", counter: counterFallback},
		{name: flowFallbackV6, ipv6: true, dst: "2001:db8:300::1", counter: counterFallback},
	}
)

// flowDef defines a traffic flow and the policy-counter which counts it.
type flowDef struct {
	name    string
	ipv6    bool
	dst     string
	counter string
}

// flowStats holds the frames which the ATE sent and received for a flow.
type flowStats struct {
	tx, rx uint64
}

// counterValues holds the policer counters of a policy-counter, keyed by leaf
// name.
type counterValues map[string]uint64

// counterSnapshot holds the policer counters of the policy-counters of the
// policy, keyed by policy-counter name.
type counterSnapshot map[string]counterValues

func (s counterSnapshot) clone() counterSnapshot {
	c := make(counterSnapshot, len(s))
	for name, values := range s {
		c[name] = maps.Clone(values)
	}
	return c
}

// equalFor reports whether the values of counters, which are names of
// policy-counters, are equal in s and o. Other policy-counters which the DUT
// reports for the policy are ignored.
func (s counterSnapshot) equalFor(o counterSnapshot, counters []string) bool {
	for _, c := range counters {
		if !maps.Equal(s[c], o[c]) {
			return false
		}
	}
	return true
}

// allGreaterThan reports whether every counter leaf of counters in s is
// strictly greater than its value in o.
func (s counterSnapshot) allGreaterThan(o counterSnapshot, counters []string) bool {
	for _, c := range counters {
		for _, leaf := range counterLeaves {
			if s[c][leaf] <= o[c][leaf] {
				return false
			}
		}
	}
	return true
}

// counterKey identifies a counter leaf of a policy-counter.
type counterKey struct {
	counter, leaf string
}

// counterUpdate is a counter value which was received on a subscription.
type counterUpdate struct {
	counterKey
	value uint64
}

// counterRound is the state of the counters after the DUT sent an update for
// every counter leaf of the expected policy-counters.
type counterRound struct {
	values counterSnapshot
	at     time.Time
}

// functionalTranslator is the part of a functional translator which the test
// uses.
type functionalTranslator interface {
	ID() string
	OutputToInput(*gpb.Path) (bool, []*gpb.Path, error)
	Translate(*gpb.SubscribeResponse) (*gpb.SubscribeResponse, error)
}

// counterPath holds the keys and the leaf name of a path at or below the
// policy-forwarding policies container.
type counterPath struct {
	policy, counter, leaf string
}

// parseCounterPath parses elems as a path to a policer counter leaf or to one
// of its ancestors. It returns false for any other path.
func parseCounterPath(elems []*gpb.PathElem) (counterPath, bool) {
	var cp counterPath
	for i, e := range elems {
		switch {
		case i < len(counterSchemaPath):
			if e.GetName() != counterSchemaPath[i] {
				return cp, false
			}
			switch e.GetName() {
			case "policy":
				cp.policy = e.GetKey()["policy-id"]
			case "policy-counter":
				cp.counter = e.GetKey()["name"]
			}
		case i == len(counterSchemaPath):
			cp.leaf = e.GetName()
		default:
			return cp, false
		}
	}
	return cp, true
}

// counterSubscriptionPaths returns the paths to subscribe to for the policer
// counters of the policy-counters of the policy. If the deviation
// PolicyForwardingPolicerCountersFt names a functional translator, the paths
// are the input paths of the functional translator, which is also returned.
func counterSubscriptionPaths(t *testing.T, dut *ondatra.DUTDevice) ([]*gpb.Path, functionalTranslator) {
	t.Helper()
	ftName := deviations.PolicyForwardingPolicerCountersFt(dut)
	var ft functionalTranslator
	if ftName != "" {
		registered, ok := registrar.FunctionalTranslatorRegistry[ftName]
		if !ok {
			t.Fatalf("Functional translator %q is not registered", ftName)
		}
		ft = registered
	}

	var paths []*gpb.Path
	for _, leaf := range counterLeaves {
		p := &gpb.Path{Origin: "openconfig"}
		for _, name := range counterSchemaPath {
			p.Elem = append(p.Elem, &gpb.PathElem{Name: name})
		}
		p.Elem = append(p.Elem, &gpb.PathElem{Name: leaf})
		if ft == nil {
			p.Elem[1].Key = map[string]string{"name": deviations.DefaultNetworkInstance(dut)}
			p.Elem[4].Key = map[string]string{"policy-id": policyName}
			paths = append(paths, p)
			continue
		}
		ok, inputs, err := ft.OutputToInput(p)
		if err != nil {
			t.Fatalf("Functional translator %q: OutputToInput(%v) failed: %v", ftName, p, err)
		}
		if !ok {
			t.Fatalf("Functional translator %q does not provide %v", ftName, p)
		}
		paths = append(paths, inputs...)
	}
	return paths, ft
}

// counterStream receives the policer counters of the policy-counters of the
// policy on a gNMI subscription. Notifications are passed through the
// functional translator, if the DUT requires one, in the order in which they
// are received.
//
// The functional translator keeps state and is not safe for concurrent use, so
// only one counterStream may be open at a time.
type counterStream struct {
	ft      functionalTranslator
	cancel  context.CancelFunc
	done    chan struct{} // closed when the receive loop returns
	changed chan struct{} // signalled after a notification or a round

	mu sync.Mutex
	// err is the error which ended the subscription, if any.
	err error
	// expected are the policy-counters which the DUT is expected to report.
	expected []string
	// pending are the counter leaves which were not updated in this round.
	pending map[counterKey]bool
	// roundTimer completes the round when no notification arrives for
	// roundQuiet. It is nil if rounds are not tracked.
	roundTimer *time.Timer
	// roundGen identifies the last time roundTimer was armed.
	roundGen int
	// lastUpdate is the time at which the last notification was processed.
	lastUpdate time.Time
	stopped    bool
	current    counterSnapshot
	rounds     []counterRound
	history    []counterUpdate
}

// subscribeRequest returns the request for the policer counters.
func subscribeRequest(paths []*gpb.Path, mode gpb.SubscriptionList_Mode, interval time.Duration) *gpb.SubscribeRequest {
	sl := &gpb.SubscriptionList{Mode: mode, Encoding: gpb.Encoding_PROTO}
	for _, p := range paths {
		sub := &gpb.Subscription{Path: p}
		if mode == gpb.SubscriptionList_STREAM {
			sub.Mode = gpb.SubscriptionMode_SAMPLE
			sub.SampleInterval = uint64(interval.Nanoseconds())
		}
		sl.Subscription = append(sl.Subscription, sub)
	}
	return &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: sl}}
}

// startCounterStream creates a gNMI Subscribe RPC with mode STREAM and
// subscription mode SAMPLE for the policer counters. The stream is stopped
// when the test or subtest t completes.
func startCounterStream(t *testing.T, dut *ondatra.DUTDevice, interval time.Duration, expected []string) *counterStream {
	t.Helper()
	paths, ft := counterSubscriptionPaths(t, dut)
	ctx, cancel := context.WithCancel(context.Background())
	sub, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
	if err != nil {
		cancel()
		t.Fatalf("gNMI Subscribe failed: %v", err)
	}
	if err := sub.Send(subscribeRequest(paths, gpb.SubscriptionList_STREAM, interval)); err != nil {
		cancel()
		t.Fatalf("gNMI Subscribe: sending the request failed: %v", err)
	}
	s := &counterStream{
		ft:      ft,
		cancel:  cancel,
		done:    make(chan struct{}),
		changed: make(chan struct{}, 1),
		current: make(counterSnapshot),
	}
	// A stopped timer marks the stream as one which tracks rounds.
	s.roundTimer = time.AfterFunc(roundQuiet, func() {})
	s.roundTimer.Stop()
	s.setExpected(expected)
	go s.receive(ctx, sub.Recv)
	t.Cleanup(s.stop)
	return s
}

// stop closes the subscription and waits for the receive loop to return.
func (s *counterStream) stop() {
	s.cancel()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	s.roundTimer.Stop()
}

// setExpected sets the policy-counters which the DUT is expected to report in
// every round and starts a new round.
func (s *counterStream) setExpected(counters []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.expected = counters
	s.resetPending()
}

// resetPending starts a new round. s.mu must be held.
func (s *counterStream) resetPending() {
	s.pending = make(map[counterKey]bool)
	for _, c := range s.expected {
		for _, leaf := range counterLeaves {
			s.pending[counterKey{c, leaf}] = true
		}
	}
}

// receive processes the responses of the subscription until it ends.
func (s *counterStream) receive(ctx context.Context, recv func() (*gpb.SubscribeResponse, error)) {
	defer close(s.done)
	for {
		resp, err := recv()
		if err == nil {
			err = s.handle(resp)
		}
		if err != nil {
			if ctx.Err() == nil {
				s.mu.Lock()
				s.err = err
				s.mu.Unlock()
			}
			return
		}
		select {
		case s.changed <- struct{}{}:
		default:
		}
	}
}

// handle translates resp, if the DUT requires a functional translator, and
// applies its updates and deletes.
func (s *counterStream) handle(resp *gpb.SubscribeResponse) error {
	if s.ft != nil {
		out, err := s.ft.Translate(resp)
		if err != nil {
			return fmt.Errorf("functional translator %q failed: %w", s.ft.ID(), err)
		}
		if out == nil {
			return nil
		}
		resp = out
	}
	n := resp.GetUpdate()
	if n == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	prefix := n.GetPrefix().GetElem()
	fullPath := func(p *gpb.Path) []*gpb.PathElem {
		return append(append([]*gpb.PathElem{}, prefix...), p.GetElem()...)
	}
	// Deletes are processed before the updates of the same notification.
	for _, d := range n.GetDelete() {
		cp, ok := parseCounterPath(fullPath(d))
		if !ok || (cp.policy != "" && cp.policy != policyName) {
			continue
		}
		for name, values := range s.current {
			if cp.counter != "" && cp.counter != name {
				continue
			}
			if cp.leaf == "" {
				delete(s.current, name)
				continue
			}
			delete(values, cp.leaf)
			if len(values) == 0 {
				delete(s.current, name)
			}
		}
	}
	for _, u := range n.GetUpdate() {
		cp, ok := parseCounterPath(fullPath(u.GetPath()))
		if !ok || cp.policy != policyName || cp.counter == "" || cp.leaf == "" {
			continue
		}
		val, ok := u.GetVal().GetValue().(*gpb.TypedValue_UintVal)
		if !ok {
			return fmt.Errorf("policy-counter %s: %s has value %v, want an unsigned integer", cp.counter, cp.leaf, u.GetVal())
		}
		if s.current[cp.counter] == nil {
			s.current[cp.counter] = make(counterValues)
		}
		s.current[cp.counter][cp.leaf] = val.UintVal
		key := counterKey{cp.counter, cp.leaf}
		s.history = append(s.history, counterUpdate{key, val.UintVal})
		delete(s.pending, key)
	}
	// A round is complete when every expected counter leaf was updated and no
	// further notification arrives for roundQuiet, so that a sample interval
	// which the DUT sends in more than one notification is one round.
	s.lastUpdate = time.Now()
	if s.roundTimer != nil && len(s.pending) == 0 {
		s.roundTimer.Stop()
		s.roundGen++
		gen := s.roundGen
		s.roundTimer = time.AfterFunc(roundQuiet, func() { s.completeRound(gen) })
	}
	return nil
}

// completeRound records the state of the counters as a round, unless a
// notification arrived after the timer of generation gen was armed.
func (s *counterStream) completeRound(gen int) {
	s.mu.Lock()
	if gen == s.roundGen && len(s.pending) == 0 && !s.stopped {
		s.rounds = append(s.rounds, counterRound{values: s.current.clone(), at: s.lastUpdate})
		s.resetPending()
	}
	s.mu.Unlock()
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// wait blocks until cond returns true. It returns an error if the subscription
// ends or the timeout expires first. cond is called with s.mu held.
func (s *counterStream) wait(timeout time.Duration, cond func() bool) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	check := func() (bool, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return cond(), s.err
	}
	for {
		if ok, _ := check(); ok {
			return nil
		}
		select {
		case <-s.changed:
		case <-s.done:
			ok, err := check()
			if ok {
				return nil
			}
			return fmt.Errorf("subscription ended: %v", err)
		case <-timer.C:
			return fmt.Errorf("timed out after %v", timeout)
		}
	}
}

// streamErr returns the error which ended the subscription, if any.
func (s *counterStream) streamErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// roundCount returns the number of completed rounds.
func (s *counterStream) roundCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rounds)
}

// awaitRounds waits until n rounds are complete and returns the rounds.
func (s *counterStream) awaitRounds(t *testing.T, n int, timeout time.Duration) []counterRound {
	t.Helper()
	if err := s.wait(timeout, func() bool { return len(s.rounds) >= n }); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		var missing []counterKey
		for key := range s.pending {
			missing = append(missing, key)
		}
		t.Fatalf("Waiting for %d updates of the policer counters of %v: %v; got %d updates, counters %v, missing %v", n, s.expected, err, len(s.rounds), s.current, missing)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]counterRound{}, s.rounds[:n]...)
}

// awaitFirstActiveRound waits until a completed round has every counter leaf of
// the expected policy-counters strictly greater than before, and returns the
// zero-based index of the first such round.
func (s *counterStream) awaitFirstActiveRound(t *testing.T, before counterSnapshot, timeout time.Duration) int {
	t.Helper()
	find := func() int {
		for i, r := range s.rounds {
			if r.values.allGreaterThan(before, s.expected) {
				return i
			}
		}
		return -1
	}
	if err := s.wait(timeout, func() bool { return find() >= 0 }); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		t.Fatalf("Waiting for policer counters of %v to increase above %v: %v; got %d updates, counters %v", s.expected, before, err, len(s.rounds), s.current)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := find()
	t.Logf("Policer counters first exceeded pre-traffic values in sample interval %d", idx)
	return idx
}

// awaitSettled waits until accounted returns true for the counters and two
// consecutive rounds have the same values of the expected policy-counters. It
// returns the counters. A nil accounted is always true.
func (s *counterStream) awaitSettled(t *testing.T, timeout time.Duration, accounted func(counterSnapshot) bool) counterSnapshot {
	t.Helper()
	start := time.Now()
	first := s.roundCount()
	err := s.wait(timeout, func() bool {
		n := len(s.rounds)
		if n < 2 || n < first+1 {
			return false
		}
		last := s.rounds[n-1].values
		return last.equalFor(s.rounds[n-2].values, s.expected) && (accounted == nil || accounted(last))
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		t.Errorf("Policer counters did not settle: %v; counters %v", err, s.current)
		return s.current.clone()
	}
	t.Logf("Policer counters settled after %v", time.Since(start).Round(time.Second))
	return s.rounds[len(s.rounds)-1].values.clone()
}

// historyLen returns the number of counter values received so far.
func (s *counterStream) historyLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.history)
}

// historySince returns the counter values received after the first n values.
func (s *counterStream) historySince(n int) []counterUpdate {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]counterUpdate{}, s.history[n:]...)
}

// deleted reports whether the DUT deleted all counters of the policy-counter
// on the subscription.
func (s *counterStream) deleted(counter string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.current[counter]
	return !ok
}

// onceCounters returns the policer counters which the DUT returns for a gNMI
// Subscribe RPC with mode ONCE.
func onceCounters(t *testing.T, dut *ondatra.DUTDevice) counterSnapshot {
	t.Helper()
	paths, ft := counterSubscriptionPaths(t, dut)
	ctx, cancel := context.WithTimeout(context.Background(), firstUpdateTimeout)
	defer cancel()
	sub, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
	if err != nil {
		t.Fatalf("gNMI Subscribe failed: %v", err)
	}
	if err := sub.Send(subscribeRequest(paths, gpb.SubscriptionList_ONCE, 0)); err != nil {
		t.Fatalf("gNMI Subscribe: sending the request failed: %v", err)
	}
	s := &counterStream{ft: ft, current: make(counterSnapshot)}
	for {
		resp, err := sub.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("gNMI Subscribe with mode ONCE failed: %v", err)
		}
		if resp.GetSyncResponse() {
			break
		}
		if err := s.handle(resp); err != nil {
			t.Fatalf("gNMI Subscribe with mode ONCE: %v", err)
		}
	}
	return s.current
}

// configureDUTInterfaces configures the subinterface of DUT port1 and DUT
// port2. The subinterfaces are replaced. The port interfaces are updated, so
// that the settings which the links of the testbed require are kept.
func configureDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	batch := &gnmi.SetBatch{}

	// routedSubinterface returns a subinterface with the addresses of a.
	routedSubinterface := func(index uint32, a *attrs.Attributes) *oc.Interface_Subinterface {
		s := &oc.Interface_Subinterface{Index: ygot.Uint32(index)}
		s4 := s.GetOrCreateIpv4()
		s6 := s.GetOrCreateIpv6()
		if a != nil {
			s4.GetOrCreateAddress(a.IPv4).PrefixLength = ygot.Uint8(a.IPv4Len)
			s6.GetOrCreateAddress(a.IPv6).PrefixLength = ygot.Uint8(a.IPv6Len)
		}
		if deviations.InterfaceEnabled(dut) {
			s4.Enabled = ygot.Bool(true)
			s6.Enabled = ygot.Bool(true)
		}
		return s
	}
	for _, port := range []struct {
		p    *ondatra.Port
		desc string
	}{{p1, dutPort1.Desc}, {p2, dutPort2.Desc}} {
		i := &oc.Interface{Name: ygot.String(port.p.Name()), Type: oc.IETFInterfaces_InterfaceType_ethernetCsmacd, Description: ygot.String(port.desc)}
		if deviations.InterfaceEnabled(dut) {
			i.Enabled = ygot.Bool(true)
		}
		gnmi.BatchUpdate(batch, gnmi.OC().Interface(port.p.Name()).Config(), i)
	}

	// Subinterface 0 without addresses makes port1 a routed port on platforms
	// which require it for VLAN subinterfaces.
	gnmi.BatchReplace(batch, gnmi.OC().Interface(p1.Name()).Subinterface(0).Config(), routedSubinterface(0, nil))
	s := routedSubinterface(vlanID, &dutPort1)
	if deviations.DeprecatedVlanID(dut) {
		s.GetOrCreateVlan().VlanId = oc.UnionUint16(vlanID)
	} else {
		s.GetOrCreateVlan().GetOrCreateMatch().GetOrCreateSingleTagged().VlanId = ygot.Uint16(vlanID)
	}
	gnmi.BatchReplace(batch, gnmi.OC().Interface(p1.Name()).Subinterface(vlanID).Config(), s)
	gnmi.BatchReplace(batch, gnmi.OC().Interface(p2.Name()).Subinterface(0).Config(), routedSubinterface(0, &dutPort2))
	batch.Set(t, dut)

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), vlanID)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
}

// removeDUTInterfaces deletes the subinterfaces and the settings which
// configureDUTInterfaces configured on DUT port1 and port2.
func removeDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	p1 := gnmi.OC().Interface(dut.Port(t, "port1").Name())
	p2 := gnmi.OC().Interface(dut.Port(t, "port2").Name())
	batch := &gnmi.SetBatch{}
	gnmi.BatchDelete(batch, p1.Subinterface(vlanID).Config())
	gnmi.BatchDelete(batch, p1.Subinterface(0).Config())
	gnmi.BatchDelete(batch, p2.Subinterface(0).Config())
	gnmi.BatchDelete(batch, p1.Description().Config())
	gnmi.BatchDelete(batch, p2.Description().Config())
	batch.Set(t, dut)
}

// awaitPortsUp waits until DUT port1 and port2 are operationally up.
func awaitPortsUp(t *testing.T, dut *ondatra.DUTDevice, timeout time.Duration) {
	t.Helper()
	for _, id := range []string{"port1", "port2"} {
		name := dut.Port(t, id).Name()
		last, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(name).OperStatus().State(), timeout, func(val *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
			status, present := val.Val()
			return present && status == oc.Interface_OperStatus_UP
		}).Await(t)
		if !ok {
			cfgplugins.LogInterfaceDebug(t, dut, name)
			t.Fatalf("DUT %s (%s) is not operationally up after %v, last oper-status: %v", id, name, timeout, last)
		}
	}
}

// awaitForwardingPlane waits until DUT port1 and port2 have been operationally
// up for hardwareInitStableTime. The forwarding plane of the DUT may restart
// when the hardware configuration changes, and the DUT may not respond to gNMI
// meanwhile, so that gNMI errors are not fatal.
func awaitForwardingPlane(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	client, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Fatalf("Cannot create a gNMI client for %s: %v", dut.Name(), err)
	}
	portsUp := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), hardwareInitPollInterval)
		defer cancel()
		for _, id := range []string{"port1", "port2"} {
			name := dut.Port(t, id).Name()
			val, err := ygnmi.Lookup(ctx, client, gnmi.OC().Interface(name).OperStatus().State())
			if err != nil {
				return fmt.Errorf("DUT %s (%s): %w", id, name, err)
			}
			if status, ok := val.Val(); !ok || status != oc.Interface_OperStatus_UP {
				return fmt.Errorf("DUT %s (%s): oper-status is %v", id, name, status)
			}
		}
		return nil
	}

	var upSince time.Time
	var lastErr error
	for deadline := time.Now().Add(hardwareInitTimeout); time.Now().Before(deadline); time.Sleep(hardwareInitPollInterval) {
		if err := portsUp(); err != nil {
			if lastErr == nil || err.Error() != lastErr.Error() {
				t.Logf("Waiting for the forwarding plane of %s: %v", dut.Name(), err)
			}
			lastErr = err
			upSince = time.Time{}
			continue
		}
		if upSince.IsZero() {
			upSince = time.Now()
		}
		if time.Since(upSince) >= hardwareInitStableTime {
			return
		}
	}
	t.Fatalf("The ports of %s did not stay up for %v within %v after the hardware configuration changed, last error: %v", dut.Name(), hardwareInitStableTime, hardwareInitTimeout, lastErr)
}

// configureHardwareInit pushes the hardware configuration which the DUT
// requires for policy-forwarding rules with a policer action, and waits for the
// forwarding plane. The previous hardware configuration is restored when the
// test t completes.
func configureHardwareInit(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	cfg, restore := cfgplugins.PolicyForwardingPolicerHardwareInit(t, dut)
	if cfg == "" {
		return
	}
	// The restore is registered before the push, so that the DUT is restored
	// also if the push fails after it was applied in part. Each restore
	// configuration has its own cleanup, so that a failure of one does not
	// skip the next. Cleanups run in the reverse order of their registration.
	for i := len(restore) - 1; i >= 0; i-- {
		r := restore[i]
		t.Cleanup(func() {
			cfgplugins.PushDUTHardwareInitConfig(t, dut, r)
			awaitForwardingPlane(t, dut)
		})
	}
	cfgplugins.PushDUTHardwareInitConfig(t, dut, cfg)
	awaitForwardingPlane(t, dut)
}

// addRouting adds the static routes and the static next-hop-groups to batch.
// If remove is true, it adds their removal instead.
func addRouting(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, remove bool) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	for prefix, nextHop := range staticRoutes {
		cfg := &cfgplugins.StaticRouteCfg{
			NetworkInstance:   ni,
			Prefix:            prefix,
			NextHops:          map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{"0": oc.UnionString(nextHop)},
			RemoveStaticRoute: remove,
		}
		if _, err := cfgplugins.NewStaticRouteCfg(batch, cfg, dut); err != nil {
			t.Fatalf("Static route %s: %v", prefix, err)
		}
	}
	if remove {
		cfgplugins.RemoveStaticIPNextHopGroups(t, dut, batch, ni, nextHopGroups)
	} else {
		cfgplugins.NewStaticIPNextHopGroups(t, dut, batch, ni, nextHopGroups)
	}
}

// policerConfig returns the policer profile, the policers and the policy which
// is applied to the input of DUT port1.100.
func policerConfig(t *testing.T, dut *ondatra.DUTDevice) cfgplugins.PolicyForwardingPolicerConfig {
	t.Helper()
	return cfgplugins.PolicyForwardingPolicerConfig{
		PolicyName:  policyName,
		InterfaceID: dut.Port(t, "port1").Name() + "." + strconv.Itoa(vlanID),
		// The counters of the rules are enabled for the test, and disabled again
		// by the cleanup, only if the DUT does not already count.
		EnableRuleCounters: !cfgplugins.PolicyForwardingRuleCountersConfigured(t, dut),
		Profiles:           []cfgplugins.PolicerProfile{{Name: profileName, CIR: policerCIR, BC: policerBC}},
		Policers: []cfgplugins.Policer{
			{Name: policerShared, Profile: profileName},
			{Name: policerSingle, Profile: profileName},
			{Name: policerFallback, Profile: profileName},
		},
		Rules: []cfgplugins.PolicerRule{
			{SequenceID: ruleSharedV4, DestinationPrefix: "198.51.100.0/26", Policer: policerShared, Counter: counterShared},
			{SequenceID: ruleSharedV6, IPv6: true, DestinationPrefix: "2001:db8:100::/64", Policer: policerShared, Counter: counterShared},
			{SequenceID: ruleSingleV4, DestinationPrefix: "198.51.100.64/26", Policer: policerSingle, Counter: counterSingle},
			{SequenceID: ruleFallbackV4, NextHopGroup: nhgFallbackV4, Policer: policerFallback, Counter: counterFallback},
			{SequenceID: ruleFallbackV6, IPv6: true, NextHopGroup: nhgFallbackV6, Policer: policerFallback, Counter: counterFallback},
		},
	}
}

// configureDUT pushes the configuration of the test environment setup to the
// DUT. The configuration is removed when the test t completes.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice, cfg cfgplugins.PolicyForwardingPolicerConfig) {
	t.Cleanup(func() { removeDUTInterfaces(t, dut) })
	configureDUTInterfaces(t, dut)
	awaitPortsUp(t, dut, portUpTimeout)
	configureHardwareInit(t, dut)

	t.Cleanup(func() {
		batch := &gnmi.SetBatch{}
		addRouting(t, dut, batch, true)
		batch.Set(t, dut)
	})
	batch := &gnmi.SetBatch{}
	addRouting(t, dut, batch, false)

	t.Cleanup(func() { cfgplugins.RemovePolicyForwardingPolicers(t, dut, cfg) })
	cfgplugins.NewPolicyForwardingPolicers(t, dut, batch, cfg)
	batch.Set(t, dut)
}

// configureATE returns the ATE configuration without flows.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	topo := gosnappi.NewConfig()
	port1 := topo.Ports().Add().SetName(ate.Port(t, "port1").ID())
	port2 := topo.Ports().Add().SetName(ate.Port(t, "port2").ID())

	dev1 := topo.Devices().Add().SetName(atePort1.Name + ".dev")
	eth1 := dev1.Ethernets().Add().SetName(atePort1.Name + ".Eth").SetMac(atePort1.MAC)
	eth1.Connection().SetPortName(port1.Name())
	eth1.Vlans().Add().SetName(atePort1.Name + ".Vlan").SetId(vlanID)
	eth1.Ipv4Addresses().Add().SetName(atePort1.Name + ".IPv4").SetAddress(atePort1.IPv4).SetGateway(dutPort1.IPv4).SetPrefix(ipv4PrefixLen)
	eth1.Ipv6Addresses().Add().SetName(atePort1.Name + ".IPv6").SetAddress(atePort1.IPv6).SetGateway(dutPort1.IPv6).SetPrefix(ipv6PrefixLen)

	dev2 := topo.Devices().Add().SetName(atePort2.Name + ".dev")
	eth2 := dev2.Ethernets().Add().SetName(atePort2.Name + ".Eth").SetMac(atePort2.MAC)
	eth2.Connection().SetPortName(port2.Name())
	eth2.Ipv4Addresses().Add().SetName(atePort2.Name + ".IPv4").SetAddress(atePort2.IPv4).SetGateway(dutPort2.IPv4).SetPrefix(ipv4PrefixLen)
	eth2.Ipv6Addresses().Add().SetName(atePort2.Name + ".IPv6").SetAddress(atePort2.IPv6).SetGateway(dutPort2.IPv6).SetPrefix(ipv6PrefixLen)
	return topo
}

// startTraffic configures the flows of rates, which maps a flow name to its
// rate in Mbps, with a fixed duration and starts them. It returns the time at
// which the flows are due to stop. The traffic is stopped when the test or
// subtest t completes, so that a failed subtest does not leave it running.
func startTraffic(t *testing.T, ate *ondatra.ATEDevice, topo gosnappi.Config, rates map[string]uint64, duration time.Duration) time.Time {
	t.Helper()
	topo.Flows().Clear()
	for _, f := range flows {
		rate, ok := rates[f.name]
		if !ok {
			continue
		}
		family := "IPv4"
		if f.ipv6 {
			family = "IPv6"
		}
		flow := topo.Flows().Add().SetName(f.name)
		flow.Metrics().SetEnable(true)
		flow.TxRx().Device().SetTxNames([]string{atePort1.Name + "." + family}).SetRxNames([]string{atePort2.Name + "." + family})
		flow.Size().SetFixed(frameSize)
		flow.Rate().SetMbps(rate)
		flow.Duration().SetFixedSeconds(gosnappi.NewFlowFixedSeconds().SetSeconds(float32(duration.Seconds())))

		eth := flow.Packet().Add().Ethernet()
		eth.Src().SetValue(atePort1.MAC)
		eth.Dst().Auto()
		flow.Packet().Add().Vlan().Id().SetValue(vlanID)
		if f.ipv6 {
			v6 := flow.Packet().Add().Ipv6()
			v6.Src().SetValue(atePort1.IPv6)
			v6.Dst().SetValue(f.dst)
		} else {
			v4 := flow.Packet().Add().Ipv4()
			v4.Src().SetValue(atePort1.IPv4)
			v4.Dst().SetValue(f.dst)
		}
	}
	otg := ate.OTG()
	otg.PushConfig(t, topo)
	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, topo, "IPv4")
	otgutils.WaitForARP(t, otg, topo, "IPv6")
	otg.StartTraffic(t)
	t.Cleanup(func() { otg.StopTraffic(t) })
	return time.Now().Add(duration)
}

// awaitTraffic waits until the flows of rates stopped and returns the frames
// which the ATE sent and received for each flow. end is the time which
// startTraffic returned.
func awaitTraffic(t *testing.T, ate *ondatra.ATEDevice, topo gosnappi.Config, rates map[string]uint64, end time.Time) map[string]flowStats {
	otg := ate.OTG()
	// The ATE may report a flow as not transmitting shortly after it started,
	// so that the transmit state is read only after the flows are due to stop.
	time.Sleep(time.Until(end))
	deadline := end.Add(trafficStopTimeout)
	for name := range rates {
		_, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(name).Transmit().State(), time.Until(deadline), func(val *ygnmi.Value[bool]) bool {
			transmit, present := val.Val()
			return present && !transmit
		}).Await(t)
		if !ok {
			t.Errorf("Flow %s is still transmitting %v after it was due to stop", name, trafficStopTimeout)
		}
	}
	otg.StopTraffic(t)
	otgutils.LogFlowMetrics(t, otg, topo)

	stats := make(map[string]flowStats)
	for name := range rates {
		counters := gnmi.OTG().Flow(name).Counters()
		fs := flowStats{tx: gnmi.Get(t, otg, counters.OutPkts().State()), rx: gnmi.Get(t, otg, counters.InPkts().State())}
		if fs.tx == 0 {
			t.Errorf("Flow %s: the ATE did not send any frames", name)
		}
		stats[name] = fs
	}
	return stats
}

// counterTraffic returns the frames which the ATE sent and received for the
// flows which are counted by the policy-counter.
func counterTraffic(counter string, stats map[string]flowStats) flowStats {
	var total flowStats
	for _, f := range flows {
		if fs, ok := stats[f.name]; ok && f.counter == counter {
			total.tx += fs.tx
			total.rx += fs.rx
		}
	}
	return total
}

// lost returns the frames which were sent and not received.
func (fs flowStats) lost() uint64 {
	if fs.rx > fs.tx {
		return 0
	}
	return fs.tx - fs.rx
}

// withinTolerance reports whether got differs from want by at most the
// fraction tolerance of want. A want of zero requires a got of zero.
func withinTolerance(got, want uint64, tolerance float64) bool {
	if want == 0 {
		return got == 0
	}
	diff := float64(got) - float64(want)
	if diff < 0 {
		diff = -diff
	}
	return diff/float64(want) <= tolerance
}

// counterDelta returns the increase of a counter leaf between before and
// after. It reports an error if the counter decreased or is missing.
func counterDelta(t *testing.T, before, after counterSnapshot, counter, leaf string) uint64 {
	t.Helper()
	b, okBefore := before[counter][leaf]
	a, okAfter := after[counter][leaf]
	if !okBefore || !okAfter {
		t.Errorf("Policy-counter %s: %s is missing, before %v, after %v", counter, leaf, before[counter], after[counter])
		return 0
	}
	if a < b {
		t.Errorf("Policy-counter %s: %s decreased from %d to %d", counter, leaf, b, a)
		return 0
	}
	return a - b
}

// validateCounters validates the increase of the counters of all
// policy-counters between before and after against the ATE flow statistics.
func validateCounters(t *testing.T, before, after counterSnapshot, stats map[string]flowStats) {
	for _, counter := range allCounters {
		traffic := counterTraffic(counter, stats)
		confPkts := counterDelta(t, before, after, counter, conformingPkts)
		confBytes := counterDelta(t, before, after, counter, conformingBytes)
		excPkts := counterDelta(t, before, after, counter, exceedingPkts)
		excBytes := counterDelta(t, before, after, counter, exceedingBytes)
		t.Logf("Policy-counter %s: conforming %d pkts %d bytes, exceeding %d pkts %d bytes; ATE sent %d, received %d, lost %d frames",
			counter, confPkts, confBytes, excPkts, excBytes, traffic.tx, traffic.rx, traffic.lost())

		if !withinTolerance(confPkts, traffic.rx, pktTolerance) {
			t.Errorf("Policy-counter %s: conforming-pkts increased by %d, want %d (frames received by the ATE) within %v%%", counter, confPkts, traffic.rx, pktTolerance*100)
		}
		if !withinTolerance(excPkts, traffic.lost(), pktTolerance) {
			t.Errorf("Policy-counter %s: exceeding-pkts increased by %d, want %d (frames lost) within %v%%", counter, excPkts, traffic.lost(), pktTolerance*100)
		}
		if want := confPkts * frameSize; !withinTolerance(confBytes, want, byteTolerance) {
			t.Errorf("Policy-counter %s: conforming-bytes increased by %d, want %d (conforming-pkts * frame size) within %v%%", counter, confBytes, want, byteTolerance*100)
		}
		if want := excPkts * frameSize; !withinTolerance(excBytes, want, byteTolerance) {
			t.Errorf("Policy-counter %s: exceeding-bytes increased by %d, want %d (exceeding-pkts * frame size) within %v%%", counter, excBytes, want, byteTolerance*100)
		}
	}
}

// validateLoss validates the packet loss which the ATE reports for the sum of
// the flows.
func validateLoss(t *testing.T, stats map[string]flowStats, wantPct float64) {
	var total flowStats
	for _, fs := range stats {
		total.tx += fs.tx
		total.rx += fs.rx
	}
	if total.tx == 0 {
		t.Errorf("The ATE did not send any frames")
		return
	}
	if wantPct == 0 {
		if total.lost() != 0 {
			t.Errorf("ATE lost %d of %d frames, want no loss", total.lost(), total.tx)
		}
		return
	}
	gotPct := float64(total.lost()) / float64(total.tx) * 100
	if gotPct < wantPct-lossTolerance || gotPct > wantPct+lossTolerance {
		t.Errorf("ATE packet loss is %.2f%%, want %.0f%% within %.0f percentage points", gotPct, wantPct, lossTolerance)
	}
}

// accountedFor returns a function which reports whether the counters account
// for the frames which the ATE sent, so that counters which are still being
// updated by the DUT are not validated.
func accountedFor(before counterSnapshot, stats map[string]flowStats) func(counterSnapshot) bool {
	return func(after counterSnapshot) bool {
		for _, counter := range allCounters {
			traffic := counterTraffic(counter, stats)
			var counted uint64
			for _, leaf := range []string{conformingPkts, exceedingPkts} {
				if b, a := before[counter][leaf], after[counter][leaf]; a > b {
					counted += a - b
				}
			}
			if float64(counted) < float64(traffic.tx)*(1-pktTolerance) {
				return false
			}
		}
		return true
	}
}

// testTraffic sends the flows of rates and validates the ATE packet loss and
// the counters of all policy-counters.
func testTraffic(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, topo gosnappi.Config, rates map[string]uint64, wantLossPct float64) {
	// Read the counters before the traffic starts.
	stream := startCounterStream(t, dut, sampleInterval, allCounters)
	before := stream.awaitRounds(t, 1, firstUpdateTimeout)[0].values

	end := startTraffic(t, ate, topo, rates, trafficDuration)
	stats := awaitTraffic(t, ate, topo, rates, end)
	validateLoss(t, stats, wantLossPct)

	// Read the counters until they stopped changing, then compare their
	// increase with the ATE flow statistics.
	after := stream.awaitSettled(t, settleTimeout, accountedFor(before, stats))
	validateCounters(t, before, after, stats)
	if err := stream.streamErr(); err != nil {
		t.Errorf("gNMI Subscribe RPC ended with an error: %v", err)
	}
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestPolicerCounters(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	cfg := policerConfig(t, dut)
	topo := configureATE(t, ate)
	ate.OTG().PushConfig(t, topo)
	ate.OTG().StartProtocols(t)
	t.Cleanup(func() { ate.OTG().StopProtocols(t) })
	// The DUT is configured outside of the subtests, so that it is configured
	// also if a test filter selects only some of the subtests.
	configureDUT(t, dut, cfg)

	t.Run("DP-2.7.1 Generate and push the configuration", func(t *testing.T) {
		// The DUT accepted the configuration if it reports the policer counters
		// of all policy-counters.
		stream := startCounterStream(t, dut, sampleInterval, allCounters)
		stream.awaitRounds(t, 1, firstUpdateTimeout)
	})

	trafficTests := []struct {
		name string
		// rates maps the name of each flow of the subtest to its rate in Mbps.
		rates map[string]uint64
		// wantLossPct is the packet loss which the ATE is expected to report for
		// the sum of the flows.
		wantLossPct float64
	}{
		{
			name:  "DP-2.7.2 Traffic below the policer rate",
			rates: map[string]uint64{flowSharedV4: 100, flowSharedV6: 100, flowSingleV4: 100, flowFallbackV4: 100, flowFallbackV6: 100},
		},
		{
			name:        "DP-2.7.3 Shared policer above the policer rate",
			rates:       map[string]uint64{flowSharedV4: 1000, flowSharedV6: 1000},
			wantLossPct: 50,
		},
		{
			name:        "DP-2.7.4 Single rule policer above the policer rate",
			rates:       map[string]uint64{flowSingleV4: 2000},
			wantLossPct: 50,
		},
		{
			name:        "DP-2.7.5 Next-hop-group policer above the policer rate",
			rates:       map[string]uint64{flowFallbackV4: 1000, flowFallbackV6: 1000},
			wantLossPct: 50,
		},
	}
	for _, tc := range trafficTests {
		t.Run(tc.name, func(t *testing.T) {
			testTraffic(t, dut, ate, topo, tc.rates, tc.wantLossPct)
		})
	}

	t.Run("DP-2.7.6 Streaming of the counters with a SAMPLE subscription", func(t *testing.T) {
		// Send all flows above the policer rates, so that all counters increase.
		rates := map[string]uint64{flowSharedV4: 1000, flowSharedV6: 1000, flowSingleV4: 2000, flowFallbackV4: 1000, flowFallbackV6: 1000}
		before := onceCounters(t, dut)
		end := startTraffic(t, ate, topo, rates, longTrafficDuration)

		// Subscribe immediately, verify the first update arrives within
		// firstUpdateTimeout, wait until a sample interval reports all counters
		// above their pre-traffic values (within streamingActiveTimeout of
		// creating the subscription), and keep the subscription open for 150
		// seconds after that sample interval. streamingActiveTimeout and the
		// timeout of the remaining sample intervals add up to 290 seconds, so
		// that all sample intervals are within the duration of the traffic.
		subscribeStart := time.Now()
		stream := startCounterStream(t, dut, sampleInterval, allCounters)
		stream.awaitRounds(t, 1, firstUpdateTimeout)
		startIdx := stream.awaitFirstActiveRound(t, before, max(time.Until(subscribeStart.Add(streamingActiveTimeout)), 0))
		allRounds := stream.awaitRounds(t, startIdx+streamingRounds, (streamingRounds-1)*sampleInterval+2*intervalTolerance)
		if err := stream.streamErr(); err != nil {
			t.Errorf("gNMI Subscribe RPC ended with an error: %v", err)
		}
		// Every consecutive pair of sample intervals is sampleInterval apart
		// within intervalTolerance.
		for i := 1; i < len(allRounds); i++ {
			if gap := allRounds[i].at.Sub(allRounds[i-1].at); gap < sampleInterval-intervalTolerance || gap > sampleInterval+intervalTolerance {
				t.Errorf("Updates of sample interval %d were received %v after the previous sample interval, want %v within %v", i, gap, sampleInterval, intervalTolerance)
			}
		}
		// Starting from the first active sample interval, each counter value is
		// greater than the value of the previous sample interval.
		rounds := allRounds[startIdx:]
		for i := 1; i < len(rounds); i++ {
			for _, counter := range allCounters {
				for _, leaf := range counterLeaves {
					if prev, cur := rounds[i-1].values[counter][leaf], rounds[i].values[counter][leaf]; cur <= prev {
						t.Errorf("Policy-counter %s: %s is %d in sample interval %d, want a value greater than %d of the previous sample interval", counter, leaf, cur, startIdx+i, prev)
					}
				}
			}
		}
		stream.stop()

		// Wait for the counters to account for the traffic, so that the next
		// subtest starts with stable counters.
		stats := awaitTraffic(t, ate, topo, rates, end)
		startCounterStream(t, dut, sampleInterval, allCounters).awaitSettled(t, firstUpdateTimeout+settleTimeout, accountedFor(before, stats))
	})

	t.Run("DP-2.7.7 Counters when rules are removed", func(t *testing.T) {
		stream := startCounterStream(t, dut, sampleInterval, allCounters)
		// Record the counters of the shared policy-counter.
		before := stream.awaitRounds(t, 1, firstUpdateTimeout)[0].values
		mark := stream.historyLen()

		// Delete the IPv6 rule. The IPv4 rule still uses the policer and the
		// policy-counter.
		cfgplugins.DeletePolicyForwardingPolicerRules(t, dut, cfg, ruleSharedV6)
		rates := map[string]uint64{flowSharedV4: 100}
		end := startTraffic(t, ate, topo, rates, trafficDuration)
		stats := awaitTraffic(t, ate, topo, rates, end)
		after := stream.awaitSettled(t, settleTimeout, accountedFor(before, stats))

		// No counter value which was received on the subscription is lower than
		// the recorded value.
		for _, u := range stream.historySince(mark) {
			if recorded := before[counterShared][u.leaf]; u.counter == counterShared && u.value < recorded {
				t.Errorf("Policy-counter %s: %s is %d after a rule was deleted, want at least the recorded value %d", u.counter, u.leaf, u.value, recorded)
			}
		}
		rx := stats[flowSharedV4].rx
		if got := counterDelta(t, before, after, counterShared, conformingPkts); !withinTolerance(got, rx, pktTolerance) {
			t.Errorf("Policy-counter %s: conforming-pkts increased by %d, want %d (frames received by the ATE) within %v%%", counterShared, got, rx, pktTolerance*100)
		}

		// Delete the IPv4 rule and the policy-counter. The DUT keeps sending the
		// counters of the remaining policy-counters and stops sending the
		// counters of the shared policy-counter.
		cfgplugins.DeletePolicyForwardingPolicerRules(t, dut, cfg, ruleSharedV4)
		stream.setExpected([]string{counterSingle, counterFallback})
		// Updates which the DUT collected before the delete may still arrive.
		rounds := stream.roundCount() + removalGraceIntervals
		stream.awaitRounds(t, rounds, (removalGraceIntervals+2)*sampleInterval)
		mark = stream.historyLen()
		rounds += removalCheckIntervals
		stream.awaitRounds(t, rounds, (removalCheckIntervals+2)*sampleInterval)
		for _, u := range stream.historySince(mark) {
			if u.counter == counterShared {
				t.Errorf("Policy-counter %s: the DUT sent %s with value %d after the policy-counter was deleted, want no updates", u.counter, u.leaf, u.value)
				break
			}
		}
		// gNMI does not require a delete on a SAMPLE subscription, so that the
		// delete is logged and is not validated.
		t.Logf("Policy-counter %s: the DUT sent a delete for the counters on the subscription: %t", counterShared, stream.deleted(counterShared))
		if err := stream.streamErr(); err != nil {
			t.Errorf("gNMI Subscribe RPC ended with an error: %v", err)
		}
		stream.stop()

		// A new subscription returns the counters of the remaining
		// policy-counters only.
		once := onceCounters(t, dut)
		for _, counter := range []string{counterSingle, counterFallback} {
			for _, leaf := range counterLeaves {
				if _, ok := once[counter][leaf]; !ok {
					t.Errorf("Policy-counter %s: %s is missing in a subscription with mode ONCE, got %v", counter, leaf, once[counter])
				}
			}
		}
		if values, ok := once[counterShared]; ok {
			t.Errorf("Policy-counter %s: a subscription with mode ONCE returned %v, want no counters", counterShared, values)
		}
	})
}
