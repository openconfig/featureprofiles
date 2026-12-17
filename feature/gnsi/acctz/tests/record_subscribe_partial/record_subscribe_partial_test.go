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

package recordsubscribepartial_test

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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestAccountzRecordSubscribePartial(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	t.Run("ACCTZ-2.1.1_record_subscribe_partial", func(t *testing.T) {
		const (
			boundaryPause    = 2 * time.Second
			drainIdleTimeout = 10 * time.Second
			drainMaxWait     = 60 * time.Second
		)

		t.Log("ACCTZ-2.1.1 - Record Subscribe Partial")

		// Capture baseline gNSI Authz policy and register unconditional cleanup.
		authzSession := acctz.PrepareMTLSAuthz(t, dut)

		// Execute an explicit pre-boundary sentinel RPC strictly before recording T_start
		// so an accounting record exists prior to the partial-subscription boundary.
		acctz.SendMTLSPreBoundarySentinelRPC(t, dut)
		time.Sleep(boundaryPause)

		// Record DUT router time T_start from /system/state/current-datetime.
		startTime := helpers.GetRouterTime(t, dut)
		// Pause after T_start so subsequent test RPC timestamps are strictly > T_start.
		time.Sleep(boundaryPause)

		// Execute Phase 1 (permitted) and Phase 2 (surgical gNSI Authz denied + immediate restore)
		// read-only gRPC RPCs over mTLS.
		wantRecords := acctz.SendMTLSGRPCRPCs(t, dut, authzSession)

		// Subscribe with full-precision non-zero RecordRequest.timestamp = T_start.
		requestTimestamp := timestamppb.New(startTime)
		request := &acctzpb.RecordRequest{Timestamp: requestTimestamp}
		acctzClient := dut.RawAPIs().GNSI(t).AcctzStream()
		t.Logf("Sending acctz record subscribe request (partial replay timestamp=%v): %s", requestTimestamp.AsTime(), acctz.PrettyPrint(request))
		subCtx, cancelSub := context.WithCancel(t.Context())
		defer cancelSub()
		acctzSubClient, err := acctzClient.RecordSubscribe(subCtx, request)
		if err != nil {
			t.Fatalf("AcctzStream.RecordSubscribe(T_start=%v) failed: %v", requestTimestamp.AsTime(), err)
		}

		recs, err := acctz.DrainAcctzRecords(subCtx, acctzSubClient, drainIdleTimeout, drainMaxWait)
		cancelSub()
		if err != nil {
			t.Fatalf("DrainAcctzRecords() failed: %v", err)
		}
		if len(recs) < 2 {
			t.Fatalf("DrainAcctzRecords() returned %d record(s), want >= 2", len(recs))
		}

		// Strictly verify partial-history exclusion and absence of duplicate identical
		// events across EVERY returned RecordResponse.
		type timestampKey struct {
			sec   int64
			nanos int32
		}
		seenByTimestamp := make(map[timestampKey][]*acctzpb.RecordResponse)
		var validRecs []*acctzpb.RecordResponse
		for i, r := range recs {
			if r.GetHistoryIstruncated() {
				t.Errorf("returned record[%d].history_istruncated = true, want false; record: %s", i, acctz.PrettyPrint(r))
			}
			pbTS := r.GetTimestamp()
			if pbTS == nil {
				t.Errorf("returned record[%d].timestamp is nil; record: %s", i, acctz.PrettyPrint(r))
				continue
			}
			ts := pbTS.AsTime()
			if !ts.After(requestTimestamp.AsTime()) {
				t.Errorf("returned record[%d] timestamp = %v, want strictly > T_start (%v); pre-boundary record leaked: %s", i, ts, requestTimestamp.AsTime(), acctz.PrettyPrint(r))
			}
			tsKey := timestampKey{sec: pbTS.GetSeconds(), nanos: pbTS.GetNanos()}
			for _, prev := range seenByTimestamp[tsKey] {
				if proto.Equal(prev, r) {
					t.Errorf("RecordSubscribe() returned duplicate identical event at index %d: %s", i, acctz.PrettyPrint(r))
					break
				}
			}
			seenByTimestamp[tsKey] = append(seenByTimestamp[tsKey], r)
			validRecs = append(validRecs, r)
		}

		gotRecords, alignedWantRecords := acctz.FilterGRPCRecords(t, validRecs, wantRecords, startTime, true)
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
