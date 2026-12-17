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

package recordsubscribenongrpc_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"flag"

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

var (
	staticBinding = flag.Bool("static_binding", false, "set this flag to true if test is run for testbed using static binding")
)

func TestAccountzRecordSubscribeNonGRPC(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	t.Run("ACCTZ-3.1_record_subscribe_non_grpc", func(t *testing.T) {
		const (
			boundaryPause       = 2 * time.Second
			sshLogoutFlushPause = 3 * time.Second
			drainIdleTimeout    = 10 * time.Second
			drainMaxWait        = 60 * time.Second
		)

		// Provision permitted and restricted local test users with ephemeral Ed25519
		// SSH public keys, local deny-command role, and pre-test AAA baseline cleanup
		// (no SSH password login or TACACS+).
		acctz.SetupNonGRPCUsers(t, dut)
		var wantRecords []*acctzpb.RecordResponse

		// Record DUT router time T0 from /system/state/current-datetime.
		startTime := helpers.GetRouterTime(t, dut)
		// Pause briefly so executed SSH command timestamps are strictly > T0.
		time.Sleep(boundaryPause)

		// TODO(openconfig/featureprofiles): Add abbreviated CLI command expansion check
		// (e.g., "sh ver" -> "show version") and denied CMD_SERVICE_TYPE_SHELL command
		// check once cross-vendor CLI abbreviation and shell-authorization behaviors
		// are standardized.
		wantRecords = append(wantRecords, acctz.SendSuccessCliCommand(t, dut, *staticBinding)...)
		if !deviations.AcctzRecordFailCommandUnsupported(dut) {
			wantRecords = append(wantRecords, acctz.SendFailCliCommand(t, dut, *staticBinding)...)
		}
		if !deviations.AcctzShellCmdAccountingUnsupported(dut) {
			wantRecords = append(wantRecords, acctz.SendShellCommand(t, dut, *staticBinding)...)
		}
		if len(wantRecords) == 0 {
			t.Fatal("No non-gRPC accounting commands were executed; expected at least 1 command record")
		}

		// Pause briefly so trailing SSH LOGOUT records flush after session teardown.
		time.Sleep(sshLogoutFlushPause)

		requestTimestamp := timestamppb.New(startTime)
		request := &acctzpb.RecordRequest{Timestamp: requestTimestamp}
		acctzClient := dut.RawAPIs().GNSI(t).AcctzStream()
		t.Logf("Sending acctz record subscribe request (T0=%v): %s", requestTimestamp.AsTime(), acctz.PrettyPrint(request))
		subCtx, cancelSub := context.WithCancel(t.Context())
		defer cancelSub()
		acctzSubClient, err := acctzClient.RecordSubscribe(subCtx, request)
		if err != nil {
			t.Fatalf("AcctzStream.RecordSubscribe(T0=%v) failed: %v", requestTimestamp.AsTime(), err)
		}

		allRecs, err := acctz.DrainAcctzRecords(subCtx, acctzSubClient, drainIdleTimeout, drainMaxWait)
		cancelSub()
		if err != nil {
			t.Fatalf("DrainAcctzRecords() failed: %v", err)
		}
		t.Logf("Received %d total post-T0 accounting record(s)", len(allRecs))

		testUsers := make(map[string]bool)
		for _, w := range wantRecords {
			testUsers[w.GetSessionInfo().GetUser().GetIdentity()] = true
		}

		// Strictly verify history_istruncated=false and timestamp > T0 on EVERY
		// returned record (no silent skipping of pre-T0 records).
		var testUserRecs []*acctzpb.RecordResponse
		for i, rec := range allRecs {
			if rec.GetHistoryIstruncated() {
				t.Errorf("returned record[%d].history_istruncated = true, want false; record: %s", i, acctz.PrettyPrint(rec))
			}
			if rec.GetTimestamp() == nil {
				t.Errorf("returned record[%d].timestamp is nil; record: %s", i, acctz.PrettyPrint(rec))
				continue
			}
			if ts := rec.GetTimestamp().AsTime(); !ts.After(requestTimestamp.AsTime()) {
				t.Errorf("returned record[%d] timestamp = %v, want strictly > T0 (%v); pre-boundary record leaked: %s", i, ts, requestTimestamp.AsTime(), acctz.PrettyPrint(rec))
			}

			// Ignore unrelated gRPC records (e.g. background/setup gNMI/gNSI RPCs).
			if rec.GetGrpcService() != nil {
				continue
			}
			userID := rec.GetSessionInfo().GetUser().GetIdentity()
			if !testUsers[userID] {
				continue
			}
			testUserRecs = append(testUserRecs, rec)
		}

		channelIDUnsupported := deviations.AcctzRecordSessionChannelIdUnsupported(dut)

		// Validate LOGIN/LOGOUT start/stop bracketing when the DUT emits session
		// lifecycle records for our test SSH sessions.
		if err := acctz.ValidateNonGRPCBracketing(testUserRecs, channelIDUnsupported); err != nil {
			t.Errorf("Non-gRPC SSH session LOGIN/LOGOUT bracketing validation failed: %v", err)
		}

		// Ignore proto fields populated dynamically by the DUT and validate them explicitly below.
		popts := []cmp.Option{
			protocmp.Transform(),
			protocmp.IgnoreFields(&acctzpb.RecordResponse{}, "timestamp", "task_ids", "component_name"),
			protocmp.IgnoreFields(&acctzpb.AuthzDetail{}, "detail"),
			protocmp.IgnoreFields(&acctzpb.UserDetail{}, "role"),
			protocmp.IgnoreFields(&acctzpb.CommandService{}, "cmd", "cmd_args"),
			protocmp.IgnoreFields(&acctzpb.SessionInfo{}, "authn", "channel_id", "tty", "local_address", "local_port", "remote_address", "remote_port"),
		}

		var recordIdx int
		seenTimestampMillis := make(map[int64]int)
		sawAuthnForUser := make(map[string]bool)
		for _, rec := range testUserRecs {
			t.Logf("Inspecting test-user record: %s", acctz.PrettyPrint(rec))
			userID := rec.GetSessionInfo().GetUser().GetIdentity()
			requireSSHKey := userID == acctz.SuccessUsername || userID == acctz.FailAuthorizeUsername
			sessionStatus := rec.GetSessionInfo().GetStatus()

			if rec.GetSessionInfo().GetAuthn() != nil {
				sawAuthnForUser[userID] = true
			}

			if sessionStatus == acctzpb.SessionInfo_SESSION_STATUS_LOGIN || sessionStatus == acctzpb.SessionInfo_SESSION_STATUS_LOGOUT {
				if err := acctz.ValidateNonGRPCSessionInfo(rec.GetSessionInfo(), nil, requireSSHKey, channelIDUnsupported); err != nil {
					t.Errorf("test-user %v record session_info validation failed: %v; record: %s", sessionStatus, err, acctz.PrettyPrint(rec))
				}
				continue
			}

			cmdServiceRecord := rec.GetCmdService()
			if cmdServiceRecord.GetServiceType() == acctzpb.CommandService_CMD_SERVICE_TYPE_UNSPECIFIED {
				t.Errorf("test-user %q OPERATION record reported CMD_SERVICE_TYPE_UNSPECIFIED; want CMD_SERVICE_TYPE_CLI or CMD_SERVICE_TYPE_SHELL; record: %s", userID, acctz.PrettyPrint(rec))
				continue
			}
			if cmdServiceRecord.GetServiceType() != acctzpb.CommandService_CMD_SERVICE_TYPE_CLI &&
				cmdServiceRecord.GetServiceType() != acctzpb.CommandService_CMD_SERVICE_TYPE_SHELL {
				t.Logf("Skipping non-CLI/SHELL record for test user %q (service_type=%v)", userID, cmdServiceRecord.GetServiceType())
				continue
			}

			gotCmd := strings.TrimSpace(cmdServiceRecord.GetCmd() + " " + strings.Join(cmdServiceRecord.GetCmdArgs(), " "))
			// On Nokia SR Linux, SendShellCommand enters bash from sr_cli as acctztestuser
			// before executing uname -a, which may emit a CLI accounting record for "bash".
			// Validate that record strictly without shifting expected command alignment.
			if dut.Vendor() == ondatra.NOKIA &&
				userID == acctz.SuccessUsername &&
				cmdServiceRecord.GetServiceType() == acctzpb.CommandService_CMD_SERVICE_TYPE_CLI &&
				gotCmd == "bash" {
				if err := acctz.ValidateNonGRPCSessionInfo(rec.GetSessionInfo(), nil, requireSSHKey, channelIDUnsupported); err != nil {
					t.Errorf("Nokia shell-entry bash record session_info validation failed: %v; record: %s", err, acctz.PrettyPrint(rec))
				}
				if cmdServiceRecord.GetAuthz().GetStatus() != acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT {
					t.Errorf("Nokia shell-entry bash record authz.status = %v, want AUTHZ_STATUS_PERMIT", cmdServiceRecord.GetAuthz().GetStatus())
				}
				continue
			}

			if recordIdx >= len(wantRecords) {
				t.Errorf("Received unexpected extra test-user command record (%q): %s", gotCmd, acctz.PrettyPrint(rec))
				continue
			}
			want := wantRecords[recordIdx]

			timestamp := rec.GetTimestamp().AsTime()
			tsMillis := timestamp.UnixMilli()
			if prevIdx, dup := seenTimestampMillis[tsMillis]; dup {
				t.Errorf("record[%d] timestamp (%v) duplicates record[%d] timestamp; want distinct timestamps", recordIdx, timestamp, prevIdx)
			} else {
				seenTimestampMillis[tsMillis] = recordIdx
			}

			if diff := cmp.Diff(want, rec, popts...); diff != "" {
				t.Errorf("record[%d] mismatch (-want +got):\n%s", recordIdx, diff)
			}

			if strings.TrimSpace(cmdServiceRecord.GetCmd()) == "" {
				t.Errorf("record[%d].cmd_service.cmd is empty; want non-empty command name", recordIdx)
			}
			wantCmd := strings.TrimSpace(want.GetCmdService().GetCmd() + " " + strings.Join(want.GetCmdService().GetCmdArgs(), " "))
			if gotCmd != wantCmd {
				t.Errorf("record[%d] command = %q, want %q", recordIdx, gotCmd, wantCmd)
			}
			if cmdServiceRecord.GetCmdIstruncated() {
				t.Errorf("record[%d].cmd_service.cmd_istruncated = true, want false for short command %q", recordIdx, gotCmd)
			}
			if cmdServiceRecord.GetCmdArgsIstruncated() {
				t.Errorf("record[%d].cmd_service.cmd_args_istruncated = true, want false for short command %q", recordIdx, gotCmd)
			}

			if err := acctz.ValidateNonGRPCSessionInfo(rec.GetSessionInfo(), want.GetSessionInfo(), requireSSHKey, channelIDUnsupported); err != nil {
				t.Errorf("record[%d] session_info validation failed: %v; record: %s", recordIdx, err, acctz.PrettyPrint(rec))
			}

			authzInfo := cmdServiceRecord.GetAuthz()
			if (authzInfo.GetStatus() == acctzpb.AuthzDetail_AUTHZ_STATUS_DENY || authzInfo.GetStatus() == acctzpb.AuthzDetail_AUTHZ_STATUS_ERROR) && strings.TrimSpace(authzInfo.GetDetail()) == "" {
				t.Errorf("record[%d].cmd_service.authz.detail = %q, want non-empty for status %v", recordIdx, authzInfo.GetDetail(), authzInfo.GetStatus())
			}

			t.Logf("Processed Record[%d]: %s", recordIdx, acctz.PrettyPrint(rec))
			recordIdx++
		}

		for userID := range testUsers {
			if !sawAuthnForUser[userID] {
				t.Errorf("No accounting record for SSH test user %q populated session_info.authn (want AUTHN_TYPE_SSHKEY + AUTHN_STATUS_SUCCESS on LOGIN or OPERATION)", userID)
			}
		}

		t.Logf("recordIdx: %d, len(wantRecords): %d", recordIdx, len(wantRecords))
		if recordIdx != len(wantRecords) {
			t.Fatalf("processed %d accounting records, want %d", recordIdx, len(wantRecords))
		}
	})
}
