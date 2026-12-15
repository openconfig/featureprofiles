// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package plq

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	plqpb "github.com/openconfig/gnoi/packet_link_qualification"
	"github.com/openconfig/ondatra"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fakeLinkQualClient is a LinkQualificationClient whose Create, Delete and List RPCs are
// implemented by the test. Calling any other RPC panics through the nil embedded interface.
type fakeLinkQualClient struct {
	plqpb.LinkQualificationClient
	createFn func(context.Context, *plqpb.CreateRequest) (*plqpb.CreateResponse, error)
	deleteFn func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error)
	listFn   func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error)

	createCalls, deleteCalls, listCalls atomic.Int32
}

func (f *fakeLinkQualClient) Create(ctx context.Context, in *plqpb.CreateRequest, _ ...grpc.CallOption) (*plqpb.CreateResponse, error) {
	f.createCalls.Add(1)
	return f.createFn(ctx, in)
}

func (f *fakeLinkQualClient) Delete(ctx context.Context, in *plqpb.DeleteRequest, _ ...grpc.CallOption) (*plqpb.DeleteResponse, error) {
	f.deleteCalls.Add(1)
	return f.deleteFn(ctx, in)
}

func (f *fakeLinkQualClient) List(ctx context.Context, in *plqpb.ListRequest, _ ...grpc.CallOption) (*plqpb.ListResponse, error) {
	f.listCalls.Add(1)
	return f.listFn(ctx, in)
}

// okCreateResponse returns a CreateResponse with an OK status for every interface in req.
func okCreateResponse(req *plqpb.CreateRequest) *plqpb.CreateResponse {
	resp := &plqpb.CreateResponse{Status: map[string]*statuspb.Status{}}
	for _, cfg := range req.GetInterfaces() {
		resp.Status[cfg.GetId()] = &statuspb.Status{Code: int32(codes.OK)}
	}
	return resp
}

// perPortCalls builds per-port Create calls for two link pairs on dut1 and one generator on dut2.
func perPortCalls(dut1, dut2 *ondatra.DUTDevice) []createCall {
	entry := func(dut *ondatra.DUTDevice, id string) createEntry {
		return createEntry{dut: dut, cfg: &plqpb.QualificationConfiguration{Id: id}, id: id}
	}
	calls := planCreateCalls([]createEntry{
		entry(dut1, "gen0"), entry(dut1, "ref0"), entry(dut1, "gen1"), entry(dut1, "ref1"), entry(dut2, "gen2"),
	}, true)
	for i := range calls {
		calls[i].dutName = "dut1"
		if calls[i].dut == dut2 {
			calls[i].dutName = "dut2"
		}
	}
	return calls
}

func TestRunCreateCallsConcurrent(t *testing.T) {
	dut1, dut2 := &ondatra.DUTDevice{}, &ondatra.DUTDevice{}
	calls := perPortCalls(dut1, dut2)

	// Every Create blocks until all of them are in flight at the same time, so the test only passes
	// if runCreateCalls issues the RPCs concurrently rather than one after another.
	var inFlight, maxInFlight atomic.Int32
	allStarted := make(chan struct{})
	var once sync.Once
	createFn := func(ctx context.Context, req *plqpb.CreateRequest) (*plqpb.CreateResponse, error) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			m := maxInFlight.Load()
			if n <= m || maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		if int(n) == len(calls) {
			once.Do(func() { close(allStarted) })
		}
		select {
		case <-allStarted:
			return okCreateResponse(req), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	client1 := &fakeLinkQualClient{createFn: createFn}
	client2 := &fakeLinkQualClient{createFn: createFn}
	clients := map[*ondatra.DUTDevice]plqpb.LinkQualificationClient{dut1: client1, dut2: client2}

	outcomes := runCreateCalls(calls, clients, 10*time.Second)

	if len(outcomes) != len(calls) {
		t.Fatalf("runCreateCalls() returned %d outcomes, want %d", len(outcomes), len(calls))
	}
	for i, o := range outcomes {
		if o.err != nil {
			t.Errorf("call %d (%v) error = %v, want nil", i, calls[i].ids, o.err)
		}
	}
	if got, want := int(maxInFlight.Load()), len(calls); got != want {
		t.Errorf("maximum concurrent Create RPCs = %d, want %d", got, want)
	}
	if got := client1.createCalls.Load(); got != 4 {
		t.Errorf("dut1 Create RPCs = %d, want 4 (one per interface)", got)
	}
	if got := client2.createCalls.Load(); got != 1 {
		t.Errorf("dut2 Create RPCs = %d, want 1", got)
	}
}

func TestRunCreateCallsPartialErrors(t *testing.T) {
	dut1, dut2 := &ondatra.DUTDevice{}, &ondatra.DUTDevice{}
	calls := perPortCalls(dut1, dut2)

	createFn := func(_ context.Context, req *plqpb.CreateRequest) (*plqpb.CreateResponse, error) {
		resp := okCreateResponse(req)
		switch id := req.GetInterfaces()[0].GetId(); id {
		case "ref0":
			resp.Status[id] = &statuspb.Status{Code: int32(codes.InvalidArgument), Message: "unsupported loopback"}
		case "gen1":
			return nil, status.Error(codes.Unavailable, "connection reset")
		case "gen2":
			delete(resp.Status, id)
		}
		return resp, nil
	}
	clients := map[*ondatra.DUTDevice]plqpb.LinkQualificationClient{
		dut1: &fakeLinkQualClient{createFn: createFn},
		dut2: &fakeLinkQualClient{createFn: createFn},
	}

	outcomes := runCreateCalls(calls, clients, 10*time.Second)

	wantErr := map[string]string{
		"ref0": "code=3",
		"gen1": "Unavailable",
		"gen2": "missing status",
	}
	for i, o := range outcomes {
		id := calls[i].ids[0]
		want, wantFail := wantErr[id]
		switch {
		case !wantFail && o.err != nil:
			t.Errorf("Create(%s) error = %v, want nil", id, o.err)
		case wantFail && o.err == nil:
			t.Errorf("Create(%s) error = nil, want error containing %q", id, want)
		case wantFail && !strings.Contains(o.err.Error(), want):
			t.Errorf("Create(%s) error = %v, want error containing %q", id, o.err, want)
		}
	}
}

func TestRunCreateCallsDeadlineExceeded(t *testing.T) {
	dut1, dut2 := &ondatra.DUTDevice{}, &ondatra.DUTDevice{}
	calls := perPortCalls(dut1, dut2)
	hang := func(ctx context.Context, _ *plqpb.CreateRequest) (*plqpb.CreateResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	clients := map[*ondatra.DUTDevice]plqpb.LinkQualificationClient{
		dut1: &fakeLinkQualClient{createFn: hang},
		dut2: &fakeLinkQualClient{createFn: hang},
	}

	start := time.Now()
	outcomes := runCreateCalls(calls, clients, 50*time.Millisecond)
	elapsed := time.Since(start)

	for i, o := range outcomes {
		if !errors.Is(o.err, context.DeadlineExceeded) {
			t.Errorf("call %d (%v) error = %v, want context.DeadlineExceeded", i, calls[i].ids, o.err)
		}
	}
	// The calls time out concurrently, so the batch takes about one timeout, not one per call.
	if elapsed > 2*time.Second {
		t.Errorf("runCreateCalls() took %v, want about one 50ms timeout", elapsed)
	}
}

func listOf(ids ...string) *plqpb.ListResponse {
	resp := &plqpb.ListResponse{}
	for _, id := range ids {
		resp.Results = append(resp.Results, &plqpb.ListResult{Id: id})
	}
	return resp
}

func deleteStatuses(codeByID map[string]codes.Code) *plqpb.DeleteResponse {
	resp := &plqpb.DeleteResponse{Results: map[string]*statuspb.Status{}}
	for id, c := range codeByID {
		resp.Results[id] = &statuspb.Status{Code: int32(c)}
	}
	return resp
}

// TestDeleteIDs covers the Delete step of the strict deletion path (deleteQualificationIDs).
func TestDeleteIDs(t *testing.T) {
	ids := []string{"gen0", "ref0"}
	tests := []struct {
		desc          string
		deleteFn      func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error)
		allowCanceled bool
		// expectations
		wantRPCErr     error // matched with errors.Is when set
		wantRPCErrCode codes.Code
		wantStatusErrs int
		wantCanceled   int
	}{
		{
			desc: "all IDs deleted",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return deleteStatuses(map[string]codes.Code{"gen0": codes.OK, "ref0": codes.OK}), nil
			},
		},
		{
			desc: "Delete RPC deadline exceeded",
			deleteFn: func(ctx context.Context, _ *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
			wantRPCErr: context.DeadlineExceeded,
		},
		{
			desc: "Delete RPC returns DEADLINE_EXCEEDED status",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return nil, status.Error(codes.DeadlineExceeded, "cleanup timed out")
			},
			wantRPCErrCode: codes.DeadlineExceeded,
		},
		{
			desc: "per-ID failure is reported",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return deleteStatuses(map[string]codes.Code{"gen0": codes.OK, "ref0": codes.Internal}), nil
			},
			wantStatusErrs: 1,
		},
		{
			desc: "missing per-ID status is reported",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return deleteStatuses(map[string]codes.Code{"gen0": codes.OK}), nil
			},
			wantStatusErrs: 1,
		},
		{
			desc: "CANCELLED is rejected for completed qualifications",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return deleteStatuses(map[string]codes.Code{"gen0": codes.Canceled, "ref0": codes.OK}), nil
			},
			wantStatusErrs: 1,
		},
		{
			desc: "CANCELLED is accepted when allowed",
			deleteFn: func(context.Context, *plqpb.DeleteRequest) (*plqpb.DeleteResponse, error) {
				return deleteStatuses(map[string]codes.Code{"gen0": codes.Canceled, "ref0": codes.OK}), nil
			},
			allowCanceled: true,
			wantCanceled:  1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			client := &fakeLinkQualClient{deleteFn: tc.deleteFn}
			canceled, statusErrs, rpcErr := deleteIDs(client, "dut", ids, tc.allowCanceled, 50*time.Millisecond)

			switch {
			case tc.wantRPCErr != nil:
				if !errors.Is(rpcErr, tc.wantRPCErr) {
					t.Errorf("rpcErr = %v, want %v", rpcErr, tc.wantRPCErr)
				}
			case tc.wantRPCErrCode != codes.OK:
				if rpcErr == nil || !strings.Contains(rpcErr.Error(), tc.wantRPCErrCode.String()) {
					t.Errorf("rpcErr = %v, want an error with code %v", rpcErr, tc.wantRPCErrCode)
				}
			default:
				if rpcErr != nil {
					t.Errorf("rpcErr = %v, want nil", rpcErr)
				}
			}
			if got := len(statusErrs); got != tc.wantStatusErrs {
				t.Errorf("statusErrs = %v, want %d errors", statusErrs, tc.wantStatusErrs)
			}
			if got := len(canceled); got != tc.wantCanceled {
				t.Errorf("canceled = %v, want %d IDs", canceled, tc.wantCanceled)
			}
			if got := client.deleteCalls.Load(); got != 1 {
				t.Errorf("Delete called %d times, want 1", got)
			}
		})
	}
}

// TestListIDsInWrongState covers the single post-delete List check (assertIDsInList).
func TestListIDsInWrongState(t *testing.T) {
	ids := []string{"gen0", "ref0"}
	tests := []struct {
		desc      string
		listFn    func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error)
		wantWrong []string
		wantErr   bool
	}{
		{
			desc: "deleted IDs are no longer listed",
			listFn: func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				return listOf("other"), nil
			},
		},
		{
			desc: "deleted ID still listed",
			listFn: func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				return listOf("ref0", "other"), nil
			},
			wantWrong: []string{"ref0"},
		},
		{
			desc: "List RPC error",
			listFn: func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				return nil, status.Error(codes.Unavailable, "list unavailable")
			},
			wantErr: true,
		},
		{
			desc: "List RPC deadline exceeded",
			listFn: func(ctx context.Context, _ *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			client := &fakeLinkQualClient{listFn: tc.listFn}
			wrong, err := listIDsInWrongState(client, ids, false, 50*time.Millisecond)
			if (err != nil) != tc.wantErr {
				t.Errorf("listIDsInWrongState() error = %v, want error: %v", err, tc.wantErr)
			}
			if strings.Join(wrong, ",") != strings.Join(tc.wantWrong, ",") {
				t.Errorf("listIDsInWrongState() = %v, want %v", wrong, tc.wantWrong)
			}
			if got := client.listCalls.Load(); got != 1 {
				t.Errorf("List called %d times, want exactly 1", got)
			}
		})
	}
}

// TestPollListStateRemoval covers waiting for deleted IDs to leave List, used before the List
// assertion when link_qual_wait_after_delete_required is set.
func TestPollListStateRemoval(t *testing.T) {
	ids := []string{"gen0", "ref0"}
	tests := []struct {
		desc              string
		listFn            func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error)
		wantOK            bool
		wantWrong         []string
		wantErr           bool
		wantMinListCalled int32
	}{
		{
			desc: "IDs removed after a few polls",
			listFn: func() func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				var calls atomic.Int32
				return func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
					if calls.Add(1) <= 2 {
						return listOf("gen0", "ref0", "other"), nil
					}
					return listOf("other"), nil
				}
			}(),
			wantOK: true, wantMinListCalled: 3,
		},
		{
			desc: "ID still listed after the poll timeout",
			listFn: func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				return listOf("ref0"), nil
			},
			wantWrong: []string{"ref0"}, wantMinListCalled: 2,
		},
		{
			desc: "List RPC keeps failing",
			listFn: func(context.Context, *plqpb.ListRequest) (*plqpb.ListResponse, error) {
				return nil, status.Error(codes.Unavailable, "list unavailable")
			},
			wantWrong: ids, wantErr: true, wantMinListCalled: 2,
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			client := &fakeLinkQualClient{listFn: tc.listFn}
			ok, wrong, err := pollListState(client, ids, false, 10*time.Millisecond, 100*time.Millisecond, 50*time.Millisecond)
			if ok != tc.wantOK {
				t.Errorf("pollListState() ok = %v, want %v", ok, tc.wantOK)
			}
			if strings.Join(wrong, ",") != strings.Join(tc.wantWrong, ",") {
				t.Errorf("pollListState() wrong = %v, want %v", wrong, tc.wantWrong)
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("pollListState() error = %v, want error: %v", err, tc.wantErr)
			}
			if got := client.listCalls.Load(); got < tc.wantMinListCalled {
				t.Errorf("List called %d times, want at least %d", got, tc.wantMinListCalled)
			}
		})
	}
}

func TestDeleteIDsWithoutIDsSkipsRPC(t *testing.T) {
	client := &fakeLinkQualClient{}
	canceled, statusErrs, rpcErr := deleteIDs(client, "dut", nil, true, time.Second)
	if canceled != nil || statusErrs != nil || rpcErr != nil {
		t.Errorf("deleteIDs(no IDs) = (%v, %v, %v), want all nil", canceled, statusErrs, rpcErr)
	}
	if got := client.deleteCalls.Load(); got != 0 {
		t.Errorf("Delete called %d times for no IDs, want 0", got)
	}
}
