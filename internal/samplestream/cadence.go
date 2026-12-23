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
	"strings"
	"testing"
	"time"

	"github.com/openconfig/ondatra"
	"github.com/openconfig/ygot/ygot"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

// Update records a counter sample, its device timestamp and its local receive time.
type Update struct {
	Key                string
	Notification, Recv time.Time
	Value              uint64
}

// CadenceOptions controls collection and verification of SAMPLE updates.
type CadenceOptions struct {
	Interval     time.Duration
	Timeout      time.Duration // Post-sync collection window; also bounds initial sync separately.
	MinUpdates   int           // Required for each requested path.
	TolerancePct float64       // Percentage of Interval, e.g. 50 for ±50%.
}

// CollectPostSync subscribes to explicit uint64 leaf paths and returns every
// post-sync update until all paths have MinUpdates. Keys are ygot.PathToString
// paths without module prefixes. On a stream error it returns partial results,
// including empty slices for requested paths that never reported a sample.
func CollectPostSync(t testing.TB, dut *ondatra.DUTDevice, paths []*gpb.Path, opts CadenceOptions) (map[string][]Update, error) {
	t.Helper()
	if len(paths) == 0 || opts.Interval <= 0 || opts.Timeout <= 0 || opts.MinUpdates <= 0 {
		return nil, fmt.Errorf("need explicit paths and positive interval, timeout and minimum count, got %d paths, %+v", len(paths), opts)
	}
	list := &gpb.SubscriptionList{
		Prefix:      &gpb.Path{Target: dut.Name()},
		Mode:        gpb.SubscriptionList_STREAM,
		Encoding:    gpb.Encoding_PROTO,
		UpdatesOnly: false,
	}
	samples := make(map[string][]Update, len(paths))
	for _, path := range paths {
		key, err := pathKey(nil, path)
		if err != nil {
			return nil, err
		}
		if key == "/" || strings.Contains(key, "*") {
			return nil, fmt.Errorf("expected an explicit leaf path, got %q", key)
		}
		if _, ok := samples[key]; ok {
			return nil, fmt.Errorf("duplicate path %q", key)
		}
		samples[key] = nil
		origin := path.GetOrigin()
		if origin == "" {
			origin = "openconfig"
		}
		list.Subscription = append(list.Subscription, &gpb.Subscription{
			Path:              &gpb.Path{Origin: origin, Elem: path.GetElem()},
			Mode:              gpb.SubscriptionMode_SAMPLE,
			SampleInterval:    uint64(opts.Interval),
			SuppressRedundant: false,
		})
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Cancel the RPC to interrupt a blocked Recv, including if sync never arrives.
	timer := time.AfterFunc(opts.Timeout, cancel)
	defer timer.Stop()
	stream, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
	if err != nil {
		return nil, fmt.Errorf("subscribe: %w", err)
	}
	req := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: list}}
	if err := stream.Send(req); err != nil {
		return nil, fmt.Errorf("send SAMPLE subscriptions: %w", err)
	}
	return samples, receivePostSync(stream.Recv, timer, samples, opts)
}

func receivePostSync(recv func() (*gpb.SubscribeResponse, error), timer *time.Timer, samples map[string][]Update, opts CadenceOptions) error {
	remaining := len(samples)
	var deadline time.Time
	for remaining > 0 {
		resp, err := recv()
		now := time.Now()
		if !deadline.IsZero() && !now.Before(deadline) {
			return fmt.Errorf("after %v, %d paths have fewer than %d post-sync samples", opts.Timeout, remaining, opts.MinUpdates)
		}
		if err != nil {
			return fmt.Errorf("receive SAMPLE response (synced=%t): %w", !deadline.IsZero(), err)
		}
		if deadline.IsZero() {
			if resp.GetSyncResponse() {
				deadline = now.Add(opts.Timeout)
				timer.Reset(opts.Timeout)
			}
			continue
		}
		n := resp.GetUpdate()
		for _, u := range n.GetUpdate() {
			key, err := pathKey(n.GetPrefix(), u.GetPath())
			if err != nil {
				return err
			}
			if _, ok := samples[key]; !ok {
				continue
			}
			v, ok := u.GetVal().GetValue().(*gpb.TypedValue_UintVal)
			if !ok {
				return fmt.Errorf("%s: got %T, want uint64", key, u.GetVal().GetValue())
			}
			samples[key] = append(samples[key], Update{
				Key:          key,
				Notification: time.Unix(0, n.GetTimestamp()),
				Recv:         now,
				Value:        v.UintVal,
			})
			if len(samples[key]) == opts.MinUpdates {
				remaining--
			}
		}
	}
	return nil
}

// pathKey strips YANG module prefixes from names, not from key values.
func pathKey(prefix, path *gpb.Path) (string, error) {
	localName := func(s string) string {
		if _, name, ok := strings.Cut(s, ":"); ok {
			return name
		}
		return s
	}
	full := &gpb.Path{}
	for _, p := range []*gpb.Path{prefix, path} {
		for _, elem := range p.GetElem() {
			e := &gpb.PathElem{Name: localName(elem.GetName())}
			if len(elem.GetKey()) > 0 {
				e.Key = make(map[string]string)
				for k, v := range elem.GetKey() {
					e.Key[localName(k)] = v
				}
			}
			full.Elem = append(full.Elem, e)
		}
	}
	return ygot.PathToString(full)
}

// VerifyCadence checks the minimum count, timestamp order, device and client
// intervals, delivery lag drift and nondecreasing values for a single path.
func VerifyCadence(key string, updates []Update, opts CadenceOptions) []error {
	var errs []error
	if len(updates) < opts.MinUpdates {
		errs = append(errs, fmt.Errorf("%s: got %d updates, want at least %d", key, len(updates), opts.MinUpdates))
	}
	if len(updates) == 0 {
		return errs
	}
	tolerance := time.Duration(float64(opts.Interval) * opts.TolerancePct / 100)
	low, high := opts.Interval-tolerance, opts.Interval+tolerance
	// The minimum may occur after the worst delay. Subtracting it removes
	// the constant clock offset between the device and the client.
	minLag := updates[0].Recv.Sub(updates[0].Notification)
	for _, u := range updates[1:] {
		minLag = min(minLag, u.Recv.Sub(u.Notification))
	}
	for i, u := range updates {
		if drift := u.Recv.Sub(u.Notification) - minLag; drift > tolerance {
			errs = append(errs, fmt.Errorf("%s sample %d: lag drift %v exceeds %v", key, i+1, drift, tolerance))
		}
		if i == 0 {
			continue
		}
		prev := updates[i-1]
		if gap := u.Notification.Sub(prev.Notification); gap <= 0 || gap < low || gap > high {
			errs = append(errs, fmt.Errorf("%s sample %d: notification gap %v, want positive and within [%v, %v]", key, i+1, gap, low, high))
		}
		if gap := u.Recv.Sub(prev.Recv); gap < low || gap > high {
			errs = append(errs, fmt.Errorf("%s sample %d: receive gap %v, want [%v, %v]", key, i+1, gap, low, high))
		}
		if u.Value < prev.Value {
			errs = append(errs, fmt.Errorf("%s sample %d: counter decreased from %d to %d", key, i+1, prev.Value, u.Value))
		}
	}
	return errs
}

// VerifyStrictlyIncreasing checks that each successive counter value increased.
func VerifyStrictlyIncreasing(key string, updates []Update) []error {
	if len(updates) < 2 {
		return []error{fmt.Errorf("%s: got %d samples, need at least two to check increase", key, len(updates))}
	}
	var errs []error
	for i := 1; i < len(updates); i++ {
		if prev, cur := updates[i-1].Value, updates[i].Value; cur <= prev {
			errs = append(errs, fmt.Errorf("%s sample %d: counter %d, want greater than %d", key, i+1, cur, prev))
		}
	}
	return errs
}
