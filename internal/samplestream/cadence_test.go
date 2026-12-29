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

package samplestream

import (
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestReceivePostSync(t *testing.T) {
	const prefix = "/interface[name=port:1]/"
	sample := func(leaf string, value uint64) *gpb.SubscribeResponse {
		return &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{
			Prefix:    &gpb.Path{Elem: []*gpb.PathElem{{Name: "oc:interface", Key: map[string]string{"oc:name": "port:1"}}}},
			Timestamp: 123,
			Update: []*gpb.Update{{
				Path: &gpb.Path{Elem: []*gpb.PathElem{{Name: leaf}}},
				Val:  &gpb.TypedValue{Value: &gpb.TypedValue_UintVal{UintVal: value}},
			}},
		}}}
	}
	sync := &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}
	// remove adds a delete to an otherwise valid update of an unrelated leaf.
	remove := func(prefix *gpb.Path, elems ...*gpb.PathElem) *gpb.SubscribeResponse {
		r := sample("other", 1)
		r.GetUpdate().Prefix = prefix
		r.GetUpdate().Delete = []*gpb.Path{{Elem: elems}}
		return r
	}
	port := &gpb.Path{Elem: []*gpb.PathElem{{Name: "oc:interface", Key: map[string]string{"oc:name": "port:1"}}}}
	invalid := sample("a", 1)
	invalid.GetUpdate().Update[0].Val = &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "1"}}
	zeroTimestamp := sample("a", 1)
	zeroTimestamp.GetUpdate().Timestamp = 0
	negativeTimestamp := sample("a", 1)
	negativeTimestamp.GetUpdate().Timestamp = -1
	for _, tc := range []struct {
		name      string
		responses []*gpb.SubscribeResponse
		wantErr   bool
	}{
		{"slow path absent before sync", []*gpb.SubscribeResponse{sample("a", 9), sync, sample("a", 0), sample("a", 1), sample("b", 2)}, false},
		{"missing path", []*gpb.SubscribeResponse{sync, sample("a", 0), sample("other", 1)}, true},
		{"no sync", []*gpb.SubscribeResponse{sample("a", 1), sample("b", 2)}, true},
		{"wrong value type", []*gpb.SubscribeResponse{sync, invalid, sample("b", 2)}, true},
		{"deleted leaf", []*gpb.SubscribeResponse{sync, remove(port, &gpb.PathElem{Name: "a"}), sample("a", 1), sample("b", 2)}, true},
		{"deleted list entry", []*gpb.SubscribeResponse{sync, remove(port), sample("a", 1), sample("b", 2)}, true},
		{"deleted list", []*gpb.SubscribeResponse{sync, remove(nil, &gpb.PathElem{Name: "interface"}), sample("a", 1), sample("b", 2)}, true},
		{"unrelated deletes", []*gpb.SubscribeResponse{
			sync,
			remove(port, &gpb.PathElem{Name: "c"}),
			remove(nil, &gpb.PathElem{Name: "interface", Key: map[string]string{"name": "port:2"}}),
			remove(port, &gpb.PathElem{Name: "a"}, &gpb.PathElem{Name: "child"}),
			sample("a", 0), sample("a", 1), sample("b", 2),
		}, false},
		{"delete before sync", []*gpb.SubscribeResponse{remove(port), sync, sample("a", 0), sample("a", 1), sample("b", 2)}, false},
		{"zero timestamp", []*gpb.SubscribeResponse{sync, zeroTimestamp, sample("b", 2)}, true},
		{"negative timestamp", []*gpb.SubscribeResponse{sync, negativeTimestamp, sample("b", 2)}, true},
		{"empty response", []*gpb.SubscribeResponse{sync, {}, sample("a", 0), sample("a", 1), sample("b", 2)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recv := func() (*gpb.SubscribeResponse, error) {
				if len(tc.responses) == 0 {
					return nil, io.EOF
				}
				r := tc.responses[0]
				tc.responses = tc.responses[1:]
				return r, nil
			}
			samples := map[string][]Update{prefix + "a": nil, prefix + "b": nil}
			opts := CadenceOptions{Timeout: time.Minute, MinUpdates: 1}
			timer := time.NewTimer(opts.Timeout)
			defer timer.Stop()
			if err := receivePostSync(t.Context(), recv, timer, samples, opts); (err != nil) != tc.wantErr {
				t.Fatalf("receivePostSync() error = %v, wantErr %t", err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			a, b := samples[prefix+"a"], samples[prefix+"b"]
			if len(a) != 2 || a[0].Value != 0 || a[1].Value != 1 {
				t.Errorf("got fast path samples %v, want values [0, 1]", a)
			}
			if len(b) != 1 || b[0].Value != 2 || b[0].Key != prefix+"b" || b[0].Notification.UnixNano() != 123 || b[0].Recv.IsZero() {
				t.Errorf("got slow path samples %v, want one timestamped update with value 2", b)
			}
		})
	}
}

// A sync that arrives after the timer fired or the stream was canceled must
// not start the collection window.
func TestReceivePostSyncRace(t *testing.T) {
	opts := CadenceOptions{Timeout: time.Minute, MinUpdates: 1}
	for _, tc := range []struct {
		name    string
		before  func(timer *time.Timer, cancel context.CancelFunc)
		wantErr string
	}{
		{"timer_fired", func(timer *time.Timer, _ context.CancelFunc) { timer.Stop() }, "no sync_response"},
		{"canceled", func(_ *time.Timer, cancel context.CancelFunc) { cancel() }, "canceled before"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			timer := time.AfterFunc(opts.Timeout, cancel)
			calls := 0
			recv := func() (*gpb.SubscribeResponse, error) {
				calls++
				tc.before(timer, cancel)
				return &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}, nil
			}
			err := receivePostSync(ctx, recv, timer, map[string][]Update{"/a": nil}, opts)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || calls != 1 {
				t.Errorf("receivePostSync() = %v after %d calls, want error containing %q after 1 call", err, calls, tc.wantErr)
			}
			if timer.Stop() {
				t.Error("receivePostSync() restarted the timer after a failed sync")
			}
		})
	}
}

// A slow DUT must fail with the number of incomplete paths and keep the
// samples received so far.
func TestReceivePostSyncWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		opts := CadenceOptions{Timeout: time.Minute, MinUpdates: 1}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(opts.Timeout, cancel)
		defer timer.Stop()
		responses := []*gpb.SubscribeResponse{
			{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}},
			{Response: &gpb.SubscribeResponse_Update{Update: &gpb.Notification{Timestamp: 1, Update: []*gpb.Update{{
				Path: &gpb.Path{Elem: []*gpb.PathElem{{Name: "a"}}},
				Val:  &gpb.TypedValue{Value: &gpb.TypedValue_UintVal{UintVal: 1}},
			}}}}},
		}
		recv := func() (*gpb.SubscribeResponse, error) {
			if len(responses) == 0 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			r := responses[0]
			responses = responses[1:]
			return r, nil
		}
		samples := map[string][]Update{"/a": nil, "/b": nil}
		err := receivePostSync(ctx, recv, timer, samples, opts)
		if want := "1 paths have fewer than 1 post-sync samples"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("receivePostSync() = %v, want error containing %q", err, want)
		}
		if len(samples["/a"]) != 1 {
			t.Errorf("receivePostSync() kept samples %v, want one for /a", samples)
		}
	})
}

// An in-band error must fail at once, before or after the sync, instead of
// waiting for the collection timeout.
func TestReceivePostSyncInBandError(t *testing.T) {
	inBand := &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_Error{Error: &gpb.Error{Code: 3, Message: "no sysdb paths"}}}
	sync := &gpb.SubscribeResponse{Response: &gpb.SubscribeResponse_SyncResponse{SyncResponse: true}}
	for _, tc := range []struct {
		name      string
		responses []*gpb.SubscribeResponse
	}{
		{"before sync", []*gpb.SubscribeResponse{inBand, sync}},
		{"after sync", []*gpb.SubscribeResponse{sync, inBand}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			recv := func() (*gpb.SubscribeResponse, error) {
				if calls == len(tc.responses) {
					return nil, io.EOF
				}
				calls++
				return tc.responses[calls-1], nil
			}
			opts := CadenceOptions{Timeout: time.Minute, MinUpdates: 1}
			timer := time.NewTimer(opts.Timeout)
			defer timer.Stop()
			err := receivePostSync(t.Context(), recv, timer, map[string][]Update{"/a": nil}, opts)
			if want := "SubscribeResponse_Error"; err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("receivePostSync() = %v, want error containing %q", err, want)
			}
			if want := slices.Index(tc.responses, inBand) + 1; calls != want {
				t.Errorf("receivePostSync() read %d responses, want to stop after %d", calls, want)
			}
		})
	}
}

func TestVerifyCadenceOptions(t *testing.T) {
	good := []Update{
		{Notification: time.Unix(0, 0), Recv: time.Unix(0, 0), Value: 1},
		{Notification: time.Unix(10, 0), Recv: time.Unix(10, 0), Value: 2},
	}
	for _, tc := range []struct {
		opts    CadenceOptions
		wantErr bool
	}{
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: 0}, false},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: 100}, false},
		{CadenceOptions{Interval: 0, MinUpdates: 2, TolerancePct: 50}, true},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 0, TolerancePct: 50}, true},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: -1}, true},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: 101}, true},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: math.NaN()}, true},
		{CadenceOptions{Interval: 10 * time.Second, MinUpdates: 2, TolerancePct: math.Inf(1)}, true},
	} {
		if errs := VerifyCadence("counter", good, tc.opts); (len(errs) > 0) != tc.wantErr {
			t.Errorf("VerifyCadence(%+v) = %v, want error %t", tc.opts, errs, tc.wantErr)
		}
	}
}

func TestVerifyCadence(t *testing.T) {
	// A constant offset between the device and client clocks is permitted.
	sample := func(device, client int64, value uint64) Update {
		return Update{Notification: time.Unix(device+100, 0), Recv: time.Unix(client, 0), Value: value}
	}
	opts := CadenceOptions{Interval: 10 * time.Second, TolerancePct: 50, MinUpdates: 3}
	for _, tc := range []struct {
		name    string
		updates []Update
		wantErr string
	}{
		{"good", []Update{sample(0, 0, 1), sample(10, 10, 2), sample(20, 20, 3)}, ""},
		{"inclusive boundaries and unchanged values", []Update{sample(0, 0, 0), sample(5, 10, 0), sample(20, 25, 0)}, ""},
		{"skipped", []Update{sample(0, 0, 1), sample(10, 10, 2), sample(30, 30, 3)}, "notification gap"},
		{"burst", []Update{sample(0, 0, 1), sample(10, 20, 2), sample(20, 20, 3)}, "receive gap"},
		{"drift with late minimum", []Update{sample(0, 0, 1), sample(10, 7, 2), sample(20, 14, 3)}, "lag drift"},
		{"repeated timestamp", []Update{sample(0, 0, 1), sample(0, 10, 2), sample(20, 20, 3)}, "notification gap"},
		{"repeated timestamp unchanged zero fails by default", []Update{sample(0, 0, 0), sample(0, 10, 0), sample(0, 20, 0)}, "notification gap"},
		{"decreasing value", []Update{sample(0, 0, 1), sample(10, 10, 2), sample(20, 20, 1)}, "decreased"},
		{"too few", []Update{sample(0, 0, 1), sample(10, 10, 2)}, "at least 3"},
		{"missing", nil, "at least 3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := VerifyCadence("counter", tc.updates, opts)
			if (len(errs) == 0) != (tc.wantErr == "") || !strings.Contains(fmt.Sprint(errs), tc.wantErr) {
				t.Errorf("VerifyCadence() = %v, want error containing %q", errs, tc.wantErr)
			}
		})
	}
	allowZeroOpts := opts
	allowZeroOpts.AllowUnchangedZeroTimestamp = true
	for _, tc := range []struct {
		name    string
		updates []Update
		wantErr string
	}{
		{"unchanged zero repeated timestamp allowed", []Update{sample(0, 0, 0), sample(0, 10, 0), sample(0, 20, 0)}, ""},
		{"unchanged zero still checks receive gap", []Update{sample(0, 0, 0), sample(0, 20, 0), sample(0, 20, 0)}, "receive gap"},
		{"unchanged nonzero still checks notification gap", []Update{sample(0, 0, 5), sample(0, 10, 5), sample(0, 20, 5)}, "notification gap"},
		{"stale zero timestamp going backwards fails", []Update{sample(10, 0, 0), sample(10, 10, 0), sample(5, 20, 0)}, "went back"},
		{"counter leaving zero after stale samples allowed", []Update{sample(0, 0, 0), sample(0, 10, 0), sample(0, 20, 0), sample(30, 30, 1)}, ""},
		{"counter leaving zero with backwards timestamp fails", []Update{sample(10, 0, 0), sample(10, 10, 0), sample(5, 20, 1)}, "after a zero sample"},
		{"counter leaving zero with repeated timestamp fails", []Update{sample(10, 0, 0), sample(10, 10, 0), sample(10, 20, 1)}, "after a zero sample"},
		{"stale first zero sample excluded from lag baseline", []Update{sample(-50, 0, 0), sample(-50, 10, 0), sample(20, 20, 1), sample(30, 30, 2)}, ""},
		{"changing counter after a zero keeps lag drift strict", []Update{sample(0, 0, 0), sample(10, 10, 1), sample(14, 20, 2)}, "lag drift"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := VerifyCadence("counter", tc.updates, allowZeroOpts)
			if (len(errs) == 0) != (tc.wantErr == "") || !strings.Contains(fmt.Sprint(errs), tc.wantErr) {
				t.Errorf("VerifyCadence() = %v, want error containing %q", errs, tc.wantErr)
			}
		})
	}
}

func TestVerifyStrictlyIncreasing(t *testing.T) {
	for _, tc := range []struct {
		values     []uint64
		wantErrors int
	}{
		{[]uint64{0, 1, 2}, 0},
		{[]uint64{1, 1, 2}, 1},
		{[]uint64{2, 1, 0}, 2},
		{[]uint64{1}, 1},
	} {
		var updates []Update
		for _, v := range tc.values {
			updates = append(updates, Update{Value: v})
		}
		if errs := VerifyStrictlyIncreasing("counter", updates); len(errs) != tc.wantErrors {
			t.Errorf("VerifyStrictlyIncreasing(%v) = %v, want %d errors", tc.values, errs, tc.wantErrors)
		}
	}
}
