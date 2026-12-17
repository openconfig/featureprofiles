// Copyright 2024 Google LLC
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

package recordsubscribefull_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/security/acctz"
	acctzpb "github.com/openconfig/gnsi/acctz"
	"github.com/openconfig/ondatra"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestAccountzRecordSubscribeFull(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	t.Run("ACCTZ-1.1_record_subscribe_full", func(t *testing.T) {
		const (
			boundaryPause    = 2 * time.Second
			drainIdleTimeout = 10 * time.Second
			drainMaxWait     = 90 * time.Second
		)

		// Capture baseline gNSI Authz policy and register unconditional cleanup.
		// This also executes a pre-test gNSI Authz.Get RPC so historical records
		// exist prior to testStartTime for verifying full replay (timestamp=0).
		authzSession := acctz.PrepareMTLSAuthz(t, dut)
		time.Sleep(boundaryPause)
		testStartTime := helpers.GetRouterTime(t, dut)
		// Pause briefly so the first Phase 1 RPC timestamp is strictly after testStartTime.
		time.Sleep(boundaryPause)

		// TODO(https://github.com/openconfig/featureprofiles/issues/2637): Alternate
		// IPv4 and IPv6 mTLS connections once Ondatra exposes dual-stack gRPC transport
		// selection.
		// Execute Phase 1 (permitted) and Phase 2 (surgical gNSI Authz denied + immediate restore)
		// read-only gRPC RPCs over mTLS.
		wantRecords := acctz.SendMTLSGRPCRPCs(t, dut, authzSession)

		// Full history replay: subscribe with RecordRequest.timestamp = 0.
		requestTimestamp := &timestamppb.Timestamp{Seconds: 0, Nanos: 0}
		request := &acctzpb.RecordRequest{Timestamp: requestTimestamp}
		acctzClient := dut.RawAPIs().GNSI(t).AcctzStream()
		t.Logf("Sending acctz record subscribe request (full replay timestamp=0): %s", acctz.PrettyPrint(request))
		subCtx, cancelSub := context.WithCancel(t.Context())
		defer cancelSub()
		acctzSubClient, err := acctzClient.RecordSubscribe(subCtx, request)
		if err != nil {
			t.Fatalf("AcctzStream.RecordSubscribe(timestamp=0) failed: %v", err)
		}

		allRecs, err := acctz.DrainAcctzRecords(subCtx, acctzSubClient, drainIdleTimeout, drainMaxWait)
		cancelSub()
		if err != nil {
			t.Fatalf("DrainAcctzRecords() failed: %v", err)
		}
		t.Logf("Received %d total historical+current record(s) from RecordSubscribe(timestamp=0)", len(allRecs))

		// Per acctz.proto, RecordRequest(timestamp=0) must report history_istruncated=false
		// and replay historical records preceding testStartTime (e.g., setup Authz.Get).
		var preStartCount int
		var postStartRecs []*acctzpb.RecordResponse
		for i, r := range allRecs {
			if r.GetHistoryIstruncated() {
				t.Errorf("RecordResponse[%d].history_istruncated = true, want false for RecordRequest.timestamp=0; record: %s", i, acctz.PrettyPrint(r))
			}
			if r.GetTimestamp() == nil {
				t.Errorf("RecordResponse[%d].timestamp is nil; record: %s", i, acctz.PrettyPrint(r))
				continue
			}
			ts := r.GetTimestamp().AsTime()
			if !ts.After(requestTimestamp.AsTime()) {
				t.Errorf("RecordResponse[%d].timestamp = %v, want > RecordRequest.timestamp (%v); record: %s", i, ts, requestTimestamp.AsTime(), acctz.PrettyPrint(r))
			}
			if ts.After(testStartTime) {
				postStartRecs = append(postStartRecs, r)
			} else {
				preStartCount++
			}
		}
		if preStartCount == 0 {
			t.Errorf("RecordSubscribe(timestamp=0) returned 0 historical records at or before testStartTime (%v); want >= 1 historical record (e.g. setup gNSI Authz.Get)", testStartTime)
		}

		gotRecords, alignedWantRecords := acctz.FilterGRPCRecords(t, postStartRecs, wantRecords, testStartTime, true)
		if len(gotRecords) != len(alignedWantRecords) {
			t.Errorf("FilterGRPCRecords() matched %d records, want %d", len(gotRecords), len(alignedWantRecords))
		}

		// Ignore proto fields populated dynamically by the DUT and validate them explicitly below.
		popts := []cmp.Option{
			protocmp.Transform(),
			protocmp.IgnoreFields(&acctzpb.RecordResponse{}, "timestamp", "task_ids", "component_name"),
			protocmp.IgnoreFields(&acctzpb.AuthzDetail{}, "detail"),
			protocmp.IgnoreFields(&acctzpb.SessionInfo{}, "ip_proto", "channel_id", "local_address", "local_port", "remote_address", "remote_port", "status", "authn", "tty"),
			protocmp.IgnoreFields(&acctzpb.UserDetail{}, "role"),
			protocmp.IgnoreFields(&acctzpb.GrpcService{}, "proto_val", "payload_istruncated", "string_val"),
		}

		seenTimestampMillis := make(map[int64]int)
		var sawAuthn bool
		for recordIdx := 0; recordIdx < len(gotRecords) && recordIdx < len(alignedWantRecords); recordIdx++ {
			record := gotRecords[recordIdx]
			want := alignedWantRecords[recordIdx]

			timestamp := record.GetTimestamp().AsTime()
			tsMillis := timestamp.UnixMilli()
			if prevIdx, dup := seenTimestampMillis[tsMillis]; dup {
				t.Errorf("record[%d] timestamp (%v) duplicates record[%d] timestamp; want distinct timestamps", recordIdx, timestamp, prevIdx)
			} else {
				seenTimestampMillis[tsMillis] = recordIdx
			}

			if diff := cmp.Diff(want, record, popts...); diff != "" {
				t.Errorf("record[%d] mismatch (-want +got):\n%s", recordIdx, diff)
			}

			if record.GetSessionInfo().GetAuthn() != nil {
				sawAuthn = true
			}

			grpcSvc := record.GetGrpcService()
			// See https://github.com/openconfig/gnsi/issues/98 for channel_id nuances.
			if err := acctz.ValidateGRPCSessionInfo(
				record.GetSessionInfo(),
				deviations.AcctzRecordSessionChannelIdUnsupported(dut),
			); err != nil {
				t.Errorf("record[%d] session_info validation failed: %v; record: %s", recordIdx, err, acctz.PrettyPrint(record))
			}

			if err := acctz.ValidateGRPCRequestPayload(grpcSvc, want.GetGrpcService()); err != nil {
				t.Errorf("record[%d] grpc_service payload validation failed: %v; record: %s", recordIdx, err, acctz.PrettyPrint(record))
			}

			authzInfo := grpcSvc.GetAuthz()
			if (authzInfo.GetStatus() == acctzpb.AuthzDetail_AUTHZ_STATUS_DENY || authzInfo.GetStatus() == acctzpb.AuthzDetail_AUTHZ_STATUS_ERROR) && strings.TrimSpace(authzInfo.GetDetail()) == "" {
				t.Errorf("record[%d].grpc_service.authz.detail = %q, want non-empty for status %v", recordIdx, authzInfo.GetDetail(), authzInfo.GetStatus())
			}

			t.Logf("Processed Record[%d]: %s", recordIdx, acctz.PrettyPrint(record))
		}
		if len(gotRecords) > 0 && !sawAuthn {
			t.Errorf("No matched mTLS gRPC accounting record populated session_info.authn (want AUTHN_TYPE_TLSCERT + AUTHN_STATUS_SUCCESS)")
		}
	})
}
