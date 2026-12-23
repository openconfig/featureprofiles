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
	"fmt"
	"io"
	"strings"
	"testing"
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
	invalid := sample("a", 1)
	invalid.GetUpdate().Update[0].Val = &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: "1"}}
	for _, tc := range []struct {
		name      string
		responses []*gpb.SubscribeResponse
		wantErr   bool
	}{
		{"slow path absent before sync", []*gpb.SubscribeResponse{sample("a", 9), sync, sample("a", 0), sample("a", 1), sample("b", 2)}, false},
		{"missing path", []*gpb.SubscribeResponse{sync, sample("a", 0), sample("other", 1)}, true},
		{"no sync", []*gpb.SubscribeResponse{sample("a", 1), sample("b", 2)}, true},
		{"wrong value type", []*gpb.SubscribeResponse{sync, invalid, sample("b", 2)}, true},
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
			if err := receivePostSync(recv, timer, samples, opts); (err != nil) != tc.wantErr {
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
