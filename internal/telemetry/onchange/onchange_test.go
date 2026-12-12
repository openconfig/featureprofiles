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

package onchange

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/testing/protocmp"
)

// fakeStream is a GNMI_SubscribeClient that returns queued responses. Like a
// real gRPC stream, Recv returns the context error once the Subscribe
// context is cancelled, so Close ends the receive goroutine.
type fakeStream struct {
	grpc.ClientStream
	ctx     context.Context
	sent    []*gpb.SubscribeRequest
	sendErr error // Returned by Send, if set.
	resps   chan *gpb.SubscribeResponse
	errs    chan error
}

func (s *fakeStream) Send(r *gpb.SubscribeRequest) error {
	if s.sendErr != nil {
		return s.sendErr
	}
	s.sent = append(s.sent, r)
	return nil
}

func (s *fakeStream) Recv() (*gpb.SubscribeResponse, error) {
	select {
	case r := <-s.resps:
		return r, nil
	case err := <-s.errs:
		return nil, err
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

// fakeClient is a GNMIClient whose Subscribe returns stream.
type fakeClient struct {
	gpb.GNMIClient
	stream *fakeStream
}

func (c *fakeClient) Subscribe(ctx context.Context, _ ...grpc.CallOption) (gpb.GNMI_SubscribeClient, error) {
	c.stream.ctx = ctx
	return c.stream, nil
}

func newFake() (*fakeClient, *fakeStream) {
	s := &fakeStream{resps: make(chan *gpb.SubscribeResponse, 10), errs: make(chan error, 1)}
	return &fakeClient{stream: s}, s
}

func update(prefix *gpb.Path, path string, val string) *gpb.SubscribeResponse {
	return &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{
		Prefix: prefix,
		Update: []*gpb.Update{{Path: MustPath(path), Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: val}}}},
	}}}
}

func del(path string) *gpb.SubscribeResponse {
	return &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{
		Delete: []*gpb.Path{MustPath(path)},
	}}}
}

func syncResp() *gpb.SubscribeResponse {
	return &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}
}

func TestFullPath(t *testing.T) {
	want := Key(E("components"), E("component", "name", "Ethernet1/1-Port"), E("state"), E("parent"))
	tests := []struct {
		desc   string
		prefix *gpb.Path
		path   *gpb.Path
	}{{
		desc: "no prefix",
		path: MustPath("/components/component[name=Ethernet1/1-Port]/state/parent"),
	}, {
		desc:   "component prefix",
		prefix: &gpb.Path{Origin: "openconfig", Elem: MustPath("/components/component[name=Ethernet1/1-Port]").GetElem()},
		path:   MustPath("/state/parent"),
	}, {
		desc:   "state prefix",
		prefix: MustPath("/components/component[name=Ethernet1/1-Port]/state"),
		path:   MustPath("/parent"),
	}}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got, err := FullPath(tc.prefix, tc.path)
			if err != nil {
				t.Fatalf("FullPath() returned error: %v", err)
			}
			if got != want {
				t.Errorf("FullPath() = %q, want %q", got, want)
			}
		})
	}
}

func TestFullPathStripsModulePrefixes(t *testing.T) {
	prefix := &gpb.Path{Elem: []*gpb.PathElem{
		{Name: "openconfig-interfaces:interfaces"},
		{Name: "interface", Key: map[string]string{"name": "a:b"}},
	}}
	path := &gpb.Path{Elem: []*gpb.PathElem{{Name: "state"}, {Name: "openconfig-platform-port:hardware-port"}}}
	got, err := FullPath(prefix, path)
	if err != nil {
		t.Fatalf("FullPath() returned error: %v", err)
	}
	// Module prefixes are removed from element names; key values keep ':'.
	if want := Key(E("interfaces"), E("interface", "name", "a:b"), E("state"), E("hardware-port")); got != want {
		t.Errorf("FullPath() = %q, want %q", got, want)
	}
}

func TestFullPathWholePathInPrefix(t *testing.T) {
	want := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	prefix := MustPath("/components/component[name=P1]/state/parent")
	for _, p := range []*gpb.Path{nil, {}} {
		got, err := FullPath(prefix, p)
		if err != nil {
			t.Fatalf("FullPath(prefix, %v) returned error: %v", p, err)
		}
		if got != want {
			t.Errorf("FullPath(prefix, %v) = %q, want %q", p, got, want)
		}
	}
	if _, err := FullPath(nil, nil); err == nil {
		t.Errorf("FullPath(nil, nil) returned nil error, want an error for an empty path")
	}
}

func TestEPanicsOnOddKeyValues(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Errorf("E(\"component\", \"name\") did not panic, want a panic for a key without a value")
		}
	}()
	E("component", "name")
}

func TestStartReportsRecvErrorAfterSendEOF(t *testing.T) {
	client, stream := newFake()
	stream.sendErr = io.EOF
	wantErr := errors.New("permission denied")
	stream.errs <- wantErr
	if _, err := Start(client, "", nil); !errors.Is(err, wantErr) {
		t.Errorf("Start() error = %v, want it to wrap %v", err, wantErr)
	}
}

func TestAwaitConditionZeroTimeout(t *testing.T) {
	client, _ := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	if _, ok := c.AwaitCondition(0, func(Snapshot) bool { return true }); !ok {
		t.Errorf("AwaitCondition(0, true) = false, want true")
	}
	if _, ok := c.AwaitCondition(0, func(Snapshot) bool { return false }); ok {
		t.Errorf("AwaitCondition(0, false) = true, want false")
	}
}

// TestAwaitConditionSnapshotMatchesResult checks that the returned Snapshot is
// the state cond was evaluated against, even when a delete arrives right after
// the update that satisfied cond.
func TestAwaitConditionSnapshotMatchesResult(t *testing.T) {
	p1 := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	for i := 0; i < 50; i++ {
		client, stream := newFake()
		c, err := Start(client, "", nil)
		if err != nil {
			t.Fatalf("Start() returned error: %v", err)
		}
		stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
		stream.resps <- del("/components/component[name=P1]")
		snap, ok := c.AwaitCondition(50*time.Millisecond, func(s Snapshot) bool { return s.Values[p1] != nil })
		if ok && snap.Values[p1] == nil {
			t.Fatalf("iteration %d: AwaitCondition() = true, but the returned Snapshot has no %s", i, p1)
		}
		c.Close()
	}
}

func TestSubscribeRequest(t *testing.T) {
	p := MustPath("/components/component[name=*]/state/parent")
	tests := []struct {
		desc   string
		target string
	}{
		{desc: "with target", target: "dut1"},
		{desc: "without target"},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			want := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
				Prefix:       &gpb.Path{Origin: "openconfig", Target: tc.target},
				Subscription: []*gpb.Subscription{{Path: p, Mode: gpb.SubscriptionMode_ON_CHANGE}},
				Mode:         gpb.SubscriptionList_STREAM,
				Encoding:     gpb.Encoding_PROTO,
			}}}
			if diff := cmp.Diff(want, SubscribeRequest(tc.target, []*gpb.Path{p}), protocmp.Transform()); diff != "" {
				t.Errorf("SubscribeRequest() diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestStartSendsSubscribeRequest(t *testing.T) {
	client, stream := newFake()
	paths := []*gpb.Path{MustPath("/components/component[name=*]/state/parent")}
	c, err := Start(client, "dut1", paths)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	if len(stream.sent) != 1 {
		t.Fatalf("Start() sent %d SubscribeRequests, want 1", len(stream.sent))
	}
	if diff := cmp.Diff(SubscribeRequest("dut1", paths), stream.sent[0], protocmp.Transform()); diff != "" {
		t.Errorf("Start() sent SubscribeRequest diff (-want +got):\n%s", diff)
	}
}

func TestWaitsTimeOutWhileStreamOpen(t *testing.T) {
	client, _ := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	snap, ok := c.AwaitCondition(10*time.Millisecond, func(Snapshot) bool { return false })
	if ok || snap.Ended || snap.Synced {
		t.Errorf("AwaitCondition() = ok %v, Ended %v, Synced %v; want false, false, false", ok, snap.Ended, snap.Synced)
	}
	if ended, err := c.AwaitTermination(10 * time.Millisecond); ended || err != nil {
		t.Errorf("AwaitTermination() = %v, %v; want false, nil", ended, err)
	}
}

func TestCollector(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", []*gpb.Path{MustPath("/components/component[name=*]/state/parent")})
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()

	p1 := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	p2 := Key(E("components"), E("component", "name", "P2"), E("state"), E("parent"))

	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
	stream.resps <- syncResp()
	if err := c.AwaitSync(time.Second); err != nil {
		t.Fatalf("AwaitSync() returned error: %v", err)
	}
	if diff := cmp.Diff(map[string]*gpb.TypedValue{p1: {Value: &gpb.TypedValue_StringVal{StringVal: "IC1"}}}, c.ValuesBeforeSync(), protocmp.Transform()); diff != "" {
		t.Errorf("ValuesBeforeSync() diff (-want +got):\n%s", diff)
	}
	if got := len(c.HistoryBeforeSync(p1)); got != 1 {
		t.Errorf("len(HistoryBeforeSync(%s)) = %d, want 1", p1, got)
	}
	if got := len(c.HistoryBeforeSync(p2)); got != 0 {
		t.Errorf("len(HistoryBeforeSync(%s)) = %d, want 0", p2, got)
	}

	stream.resps <- update(MustPath("/components/component[name=P2]"), "/state/parent", "IC2")
	snap, ok := c.AwaitCondition(time.Second, func(s Snapshot) bool { return s.Values[p2] != nil })
	if !ok {
		t.Fatalf("AwaitCondition() did not observe %s: %v", p2, snap.Values)
	}

	stream.resps <- del("/components/component[name=P1]/state/parent")
	snap, ok = c.AwaitCondition(time.Second, func(s Snapshot) bool { return len(s.Deletes) == 1 })
	if !ok {
		t.Fatalf("AwaitCondition() did not observe the delete: %v", snap.Deletes)
	}
	if snap.Deletes[0] != p1 || snap.Values[p1] != nil {
		t.Errorf("after delete got Deletes=%v Values[%s]=%v, want delete of %s recorded and value removed", snap.Deletes, p1, snap.Values[p1], p1)
	}

	if ended, _ := c.AwaitTermination(0); ended {
		t.Fatalf("AwaitTermination(0) reported an ended stream before the stream ended")
	}
	wantErr := errors.New("stream reset")
	stream.errs <- wantErr
	ended, err := c.AwaitTermination(time.Second)
	if !ended || !errors.Is(err, wantErr) {
		t.Errorf("AwaitTermination() = %v, %v, want true, %v", ended, err, wantErr)
	}
}

func TestAwaitSyncTimeout(t *testing.T) {
	client, _ := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	if err := c.AwaitSync(10 * time.Millisecond); err == nil {
		t.Errorf("AwaitSync() returned nil error without a sync_response")
	}
}

func TestCollectorHistoryAndAncestorDelete(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()

	p1 := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC9")
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
	stream.resps <- del("/components/component[name=P1]")
	snap, ok := c.AwaitCondition(time.Second, func(s Snapshot) bool { return len(s.Deletes) == 1 })
	if !ok {
		t.Fatalf("AwaitCondition() did not observe the delete: %v", snap.Deletes)
	}

	var got []string
	for _, v := range c.History(p1) {
		got = append(got, v.GetStringVal())
	}
	if diff := cmp.Diff([]string{"IC1", "IC9", "IC1"}, got); diff != "" {
		t.Errorf("History() diff (-want +got):\n%s", diff)
	}
	if !DeleteCovers(snap.Deletes[0], p1) {
		t.Errorf("DeleteCovers(%q, %q) = false, want true", snap.Deletes[0], p1)
	}
	if _, ok := snap.Values[p1]; ok {
		t.Errorf("Values[%s] still present after an ancestor delete", p1)
	}
}

func TestAwaitConditionStopsWhenStreamEnds(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	stream.errs <- errors.New("stream reset")
	start := time.Now()
	snap, ok := c.AwaitCondition(time.Minute, func(Snapshot) bool { return false })
	if ok || !snap.Ended || c.Err() == nil {
		t.Errorf("AwaitCondition() = ok %v, Ended %v, Err %v; want false, true, non-nil", ok, snap.Ended, c.Err())
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("AwaitCondition() took %v after the stream ended, want an early return", d)
	}
}

func TestCollectorDropped(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	stream.resps <- &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{
		Update: []*gpb.Update{{Path: nil, Val: &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "IC1"}}}},
		Delete: []*gpb.Path{nil},
	}}}
	stream.resps <- syncResp()
	if err := c.AwaitSync(time.Second); err != nil {
		t.Fatalf("AwaitSync() returned error: %v", err)
	}
	if got := c.Dropped(); got != 2 {
		t.Errorf("Dropped() = %d, want 2", got)
	}
	if got := c.Snapshot(); len(got.Values) != 0 || len(got.Deletes) != 0 {
		t.Errorf("Snapshot() = %v, want no values and no deletes", got)
	}
}

func TestCloseEndsStream(t *testing.T) {
	client, _ := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	c.Close()
	if ended, err := c.AwaitTermination(time.Second); !ended || !errors.Is(err, context.Canceled) {
		t.Errorf("AwaitTermination() after Close() = %v, %v, want true, %v", ended, err, context.Canceled)
	}
	c.Close() // Close is safe to call more than once.
}

func TestMarkSinceAndDeletesBeforeSync(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()

	p1 := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
	stream.resps <- del("/components/component[name=P9]")
	stream.resps <- syncResp()
	if err := c.AwaitSync(time.Second); err != nil {
		t.Fatalf("AwaitSync() returned error: %v", err)
	}
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC2")
	stream.resps <- del("/components/component[name=P8]")
	if _, ok := c.AwaitCondition(time.Second, func(s Snapshot) bool { return len(s.Deletes) == 2 }); !ok {
		t.Fatalf("AwaitCondition() did not observe the post-sync delete")
	}
	m := c.Mark()
	if got := c.HistorySince(m, p1); len(got) != 0 {
		t.Errorf("HistorySince(Mark()) = %v, want empty", got)
	}
	if got := c.DeletesSince(m); len(got) != 0 {
		t.Errorf("DeletesSince(Mark()) = %v, want empty", got)
	}
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC3")
	stream.resps <- del("/components/component[name=P7]")
	if _, ok := c.AwaitCondition(time.Second, func(s Snapshot) bool { return len(s.Deletes) == 3 }); !ok {
		t.Fatalf("AwaitCondition() did not observe the delete after Mark()")
	}

	var got []string
	for _, v := range c.HistorySince(m, p1) {
		got = append(got, v.GetStringVal())
	}
	if diff := cmp.Diff([]string{"IC3"}, got); diff != "" {
		t.Errorf("HistorySince() diff (-want +got):\n%s", diff)
	}
	p7 := Key(E("components"), E("component", "name", "P7"))
	if diff := cmp.Diff([]string{p7}, c.DeletesSince(m)); diff != "" {
		t.Errorf("DeletesSince() diff (-want +got):\n%s", diff)
	}
	p9 := Key(E("components"), E("component", "name", "P9"))
	if diff := cmp.Diff([]string{p9}, c.DeletesBeforeSync()); diff != "" {
		t.Errorf("DeletesBeforeSync() diff (-want +got):\n%s", diff)
	}
}

func TestBeforeSyncIsNilWithoutSync(t *testing.T) {
	client, stream := newFake()
	c, err := Start(client, "", nil)
	if err != nil {
		t.Fatalf("Start() returned error: %v", err)
	}
	defer c.Close()
	p1 := Key(E("components"), E("component", "name", "P1"), E("state"), E("parent"))
	stream.resps <- update(nil, "/components/component[name=P1]/state/parent", "IC1")
	stream.resps <- del("/components/component[name=P9]")
	if _, ok := c.AwaitCondition(time.Second, func(s Snapshot) bool { return len(s.Deletes) == 1 }); !ok {
		t.Fatalf("AwaitCondition() did not observe the update and delete")
	}
	if got := c.HistoryBeforeSync(p1); got != nil {
		t.Errorf("HistoryBeforeSync() before sync_response = %v, want nil", got)
	}
	if got := c.DeletesBeforeSync(); got != nil {
		t.Errorf("DeletesBeforeSync() before sync_response = %v, want nil", got)
	}
	if got := c.ValuesBeforeSync(); got != nil {
		t.Errorf("ValuesBeforeSync() before sync_response = %v, want nil", got)
	}
}

func TestDeleteCovers(t *testing.T) {
	tests := []struct {
		deleted, key string
		want         bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b/c", "/a/b", false},
		{"/", "/a", true},
		// A delete of a keyless list node covers every list entry.
		{"/components/component", "/components/component[name=P]/state/parent", true},
		{"/components/comp", "/components/component[name=P]/state/parent", false},
	}
	for _, tc := range tests {
		if got := DeleteCovers(tc.deleted, tc.key); got != tc.want {
			t.Errorf("DeleteCovers(%q, %q) = %v, want %v", tc.deleted, tc.key, got, tc.want)
		}
	}
}
