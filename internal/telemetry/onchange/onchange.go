// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package onchange opens a raw gNMI STREAM subscription in ON_CHANGE mode and
// records every update and delete keyed by its full path (notification prefix
// joined with the update path), so that tests can validate exactly what a
// network controller would receive from the device.
//
// All waits are event driven: a waiter is woken on every received
// notification, sync_response or stream termination. No polling or sleep is
// used.
package onchange

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ygot/ygot"
)

// Snapshot is a view of the data received by a Collector.
type Snapshot struct {
	// Values holds the latest value received for each full path. A path is
	// removed from Values when a delete is received for it or for one of its
	// ancestors.
	Values map[string]*gpb.TypedValue
	// Deletes lists, in order, every full path received in a delete. A delete
	// of a path also applies to all of its descendants; see DeleteCovers.
	Deletes []string
	// Synced reports whether a sync_response has been received.
	Synced bool
	// Ended reports whether the stream has ended.
	Ended bool
}

// Collector records the notifications of one gNMI ON_CHANGE subscription.
type Collector struct {
	cancel context.CancelFunc

	mu         sync.Mutex
	values     map[string]*gpb.TypedValue
	history    map[string][]*gpb.TypedValue
	beforeSync map[string]*gpb.TypedValue
	// syncHistoryLen records len(history[key]) for every key at sync_response.
	syncHistoryLen map[string]int
	// syncDeletesLen records len(deletes) at sync_response.
	syncDeletesLen int
	deletes        []string
	// dropped counts updates and deletes whose path could not be converted to
	// a full path string and were therefore not recorded.
	dropped int
	synced  bool
	done    bool
	err     error
	// changed is closed and replaced every time the collector state changes,
	// which wakes every goroutine waiting in await.
	changed chan struct{}
}

// SubscribeRequest returns the SubscribeRequest used by Start: mode STREAM,
// encoding PROTO, updates_only false, prefix origin "openconfig" and target
// (if not empty), and one ON_CHANGE subscription for each path.
func SubscribeRequest(target string, paths []*gpb.Path) *gpb.SubscribeRequest {
	subs := make([]*gpb.Subscription, 0, len(paths))
	for _, p := range paths {
		subs = append(subs, &gpb.Subscription{Path: p, Mode: gpb.SubscriptionMode_ON_CHANGE})
	}
	return &gpb.SubscribeRequest{
		Request: &gpb.SubscribeRequest_Subscribe{
			Subscribe: &gpb.SubscriptionList{
				Prefix:       &gpb.Path{Origin: "openconfig", Target: target},
				Subscription: subs,
				Mode:         gpb.SubscriptionList_STREAM,
				Encoding:     gpb.Encoding_PROTO,
				UpdatesOnly:  false,
			},
		},
	}
}

// Start opens a subscription built by SubscribeRequest(target, paths) on
// client and starts recording notifications in the background. target is the
// gNMI prefix target, normally the DUT name; it may be empty. The
// subscription is independent of any test context and stays open until Close
// is called or the device terminates the stream.
func Start(client gpb.GNMIClient, target string, paths []*gpb.Path) (*Collector, error) {
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Subscribe(ctx)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("opening gNMI Subscribe stream: %w", err)
	}
	if err := stream.Send(SubscribeRequest(target, paths)); err != nil {
		// On io.EOF the server has already ended the stream; Recv returns the
		// status that explains why.
		if errors.Is(err, io.EOF) {
			if _, rerr := stream.Recv(); rerr != nil && !errors.Is(rerr, io.EOF) {
				err = rerr
			}
		}
		cancel()
		return nil, fmt.Errorf("sending SubscribeRequest: %w", err)
	}
	c := &Collector{
		cancel:  cancel,
		values:  map[string]*gpb.TypedValue{},
		history: map[string][]*gpb.TypedValue{},
		changed: make(chan struct{}),
	}
	go c.receive(stream)
	return c, nil
}

// receive reads the stream until it ends and records every response.
func (c *Collector) receive(stream gpb.GNMI_SubscribeClient) {
	for {
		resp, err := stream.Recv()
		if err != nil {
			c.mu.Lock()
			c.done = true
			c.err = err
			c.broadcastLocked()
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		switch r := resp.GetResponse().(type) {
		case *gpb.SubscribeResponse_SyncResponse:
			if r.SyncResponse && !c.synced {
				c.synced = true
				c.beforeSync = maps.Clone(c.values)
				c.syncHistoryLen = make(map[string]int, len(c.history))
				for k, h := range c.history {
					c.syncHistoryLen[k] = len(h)
				}
				c.syncDeletesLen = len(c.deletes)
			}
		case *gpb.SubscribeResponse_Update:
			c.recordLocked(r.Update)
		}
		c.broadcastLocked()
		c.mu.Unlock()
	}
}

// recordLocked stores the deletes and updates of one notification. A delete
// removes the deleted path and all of its descendants from the latest values.
// c.mu must be held.
func (c *Collector) recordLocked(n *gpb.Notification) {
	for _, d := range n.GetDelete() {
		key, err := FullPath(n.GetPrefix(), d)
		if err != nil {
			c.dropped++
			continue
		}
		c.deletes = append(c.deletes, key)
		for k := range c.values {
			if DeleteCovers(key, k) {
				delete(c.values, k)
			}
		}
	}
	for _, u := range n.GetUpdate() {
		key, err := FullPath(n.GetPrefix(), u.GetPath())
		if err != nil {
			c.dropped++
			continue
		}
		c.values[key] = u.GetVal()
		c.history[key] = append(c.history[key], u.GetVal())
	}
}

// broadcastLocked wakes every waiter. c.mu must be held.
func (c *Collector) broadcastLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// snapshotLocked returns a copy of the collector state. c.mu must be held.
func (c *Collector) snapshotLocked() Snapshot {
	return Snapshot{
		Values:  maps.Clone(c.values),
		Deletes: slices.Clone(c.deletes),
		Synced:  c.synced,
		Ended:   c.done,
	}
}

// await blocks until cond, evaluated with c.mu held after every state change,
// returns true, until the stream ends, or until timeout expires. A timeout of
// zero or less evaluates cond once without waiting. It returns the result of
// the last evaluation of cond together with a copy of the collector state
// taken under the same lock, so the two always agree.
func (c *Collector) await(timeout time.Duration, cond func() bool) (bool, Snapshot) {
	var expired <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		expired = timer.C
	}
	for {
		c.mu.Lock()
		ok := cond()
		if ok || c.done || timeout <= 0 {
			snap := c.snapshotLocked()
			c.mu.Unlock()
			return ok, snap
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-changed:
		case <-expired:
			c.mu.Lock()
			defer c.mu.Unlock()
			return cond(), c.snapshotLocked()
		}
	}
}

// AwaitSync waits up to timeout for the sync_response. It returns an error if
// the timeout expires or the stream ends first.
func (c *Collector) AwaitSync(timeout time.Duration) error {
	c.await(timeout, func() bool { return c.synced || c.done })
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.synced:
		return nil
	case c.done:
		return fmt.Errorf("stream ended before sync_response: %w", c.err)
	default:
		return fmt.Errorf("no sync_response within %v", timeout)
	}
}

// AwaitCondition waits up to timeout until cond returns true. cond is
// evaluated after every received notification with a read-only view of the
// collector state that is only valid during the call; cond must not modify or
// retain it. The wait also ends early if the stream ends, which is reported in
// the returned Snapshot's Ended field. It returns a copy of the state against
// which cond was last evaluated, taken under the same lock, and whether cond
// was satisfied.
func (c *Collector) AwaitCondition(timeout time.Duration, cond func(Snapshot) bool) (Snapshot, bool) {
	ok, snap := c.await(timeout, func() bool {
		return cond(Snapshot{Values: c.values, Deletes: c.deletes, Synced: c.synced, Ended: c.done})
	})
	return snap, ok
}

// History returns every value received for key, in order, including values
// received before the sync_response.
func (c *Collector) History(key string) []*gpb.TypedValue {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.history[key])
}

// HistoryBeforeSync returns every value received for key before the
// sync_response, in order, or nil if no sync_response has been received.
func (c *Collector) HistoryBeforeSync(key string) []*gpb.TypedValue {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.synced {
		return nil
	}
	return slices.Clone(c.history[key][:c.syncHistoryLen[key]])
}

// DeletesBeforeSync returns the full paths received in a delete before the
// sync_response, in order, or nil if no sync_response has been received.
func (c *Collector) DeletesBeforeSync() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.synced {
		return nil
	}
	return slices.Clone(c.deletes[:c.syncDeletesLen])
}

// Mark identifies a point in the notifications received by a Collector, so
// that a test can validate only the notifications received after it.
type Mark struct {
	historyLen map[string]int
	deletesLen int
}

// Mark returns the current point in the received notifications.
func (c *Collector) Mark() Mark {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := Mark{historyLen: make(map[string]int, len(c.history)), deletesLen: len(c.deletes)}
	for k, h := range c.history {
		m.historyLen[k] = len(h)
	}
	return m
}

// HistorySince returns every value received for key after m, in order.
func (c *Collector) HistorySince(m Mark, key string) []*gpb.TypedValue {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.history[key]
	return slices.Clone(h[min(m.historyLen[key], len(h)):])
}

// DeletesSince returns the full paths received in a delete after m, in order.
func (c *Collector) DeletesSince(m Mark) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.deletes[min(m.deletesLen, len(c.deletes)):])
}

// Dropped returns the number of updates and deletes received so far whose path
// could not be converted to a full path string and were not recorded.
func (c *Collector) Dropped() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dropped
}

// Err returns the error that ended the stream, or nil if it is still open.
func (c *Collector) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// AwaitTermination waits up to timeout for the stream to end. It returns true
// and the error that ended the stream, or false and nil if the stream is still
// open when timeout expires. A zero timeout reports the current state without
// waiting.
func (c *Collector) AwaitTermination(timeout time.Duration) (bool, error) {
	c.await(timeout, func() bool { return c.done })
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.done {
		return false, nil
	}
	return true, c.err
}

// Snapshot returns a copy of everything received so far.
func (c *Collector) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

// ValuesBeforeSync returns a copy of the values received before the
// sync_response, or nil if no sync_response has been received.
func (c *Collector) ValuesBeforeSync() map[string]*gpb.TypedValue {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.beforeSync)
}

// Close cancels the subscription. It is safe to call more than once.
func (c *Collector) Close() {
	c.cancel()
}

// FullPath joins prefix and p and returns the result formatted by
// ygot.PathToString, for example "/components/component[name=X]/state/parent".
// The origin and target are not part of the result, so the same leaf always
// produces the same string regardless of how the device splits it between the
// prefix and the update path. An optional YANG module prefix on an element
// name, for example "openconfig-platform-port:hardware-port", is removed, so
// augmented leaves match the unprefixed keys; key names and values are kept.
// The device may put the whole path in the prefix and leave p unset or
// empty; only a result with no elements at all is an error.
func FullPath(prefix, p *gpb.Path) (string, error) {
	raw := append(slices.Clone(prefix.GetElem()), p.GetElem()...)
	if len(raw) == 0 {
		return "", errors.New("empty path")
	}
	var elems []*gpb.PathElem
	for _, e := range raw {
		name := e.GetName()
		if i := strings.LastIndex(name, ":"); i >= 0 {
			name = name[i+1:]
		}
		elems = append(elems, &gpb.PathElem{Name: name, Key: e.GetKey()})
	}
	return ygot.PathToString(&gpb.Path{Elem: elems})
}

// MustPath parses a gNMI path string such as
// "/components/component[name=*]/state/parent" and panics if it is invalid.
// It is intended for constant subscription paths.
func MustPath(s string) *gpb.Path {
	p, err := ygot.StringToStructuredPath(s)
	if err != nil {
		panic(fmt.Sprintf("invalid gNMI path %q: %v", s, err))
	}
	return p
}

// Key returns the full path string that FullPath produces for elems, so that
// tests can look up values in a Snapshot. Each element is either a name or a
// name with a single key, for example Key(E("components"),
// E("component", "name", "X"), E("state"), E("parent")).
func Key(elems ...*gpb.PathElem) string {
	s, err := ygot.PathToString(&gpb.Path{Elem: elems})
	if err != nil {
		return ""
	}
	return s
}

// E returns a path element named name. If kv is given it must be a key name
// followed by its value; any other number of arguments is a programming error
// and panics.
func E(name string, kv ...string) *gpb.PathElem {
	e := &gpb.PathElem{Name: name}
	switch len(kv) {
	case 0:
	case 2:
		e.Key = map[string]string{kv[0]: kv[1]}
	default:
		panic(fmt.Sprintf("onchange.E(%q): got %d key/value arguments, want 0 or 2", name, len(kv)))
	}
	return e
}

// DeleteCovers reports whether a delete of the full path deleted applies to
// the full path key: key is deleted itself or is one of its descendants. A
// delete of a list node without keys covers every entry of the list.
func DeleteCovers(deleted, key string) bool {
	return key == deleted || deleted == "/" || strings.HasPrefix(key, deleted+"/") || strings.HasPrefix(key, deleted+"[")
}
