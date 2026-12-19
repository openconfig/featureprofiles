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

package sshpasswordlogindisallowed_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"flag"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/security/credz"
	acctzpb "github.com/openconfig/gnsi/acctz"
	credentialzpb "github.com/openconfig/gnsi/credentialz"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	username            = "testuser"
	userPrincipal       = "my_principal"
	command             = "show version"
	maxSSHRetry         = 120 * time.Second
	sshAttemptTimeout   = 30 * time.Second
	sshRetryInterval    = 5 * time.Second
	counterWatchTimeout = 15 * time.Second
	acctzStreamTimeout  = 30 * time.Second
)

var baselineTrustedUserCAFile = flag.String(
	"baseline_trusted_user_ca_file",
	"",
	"Optional path to OpenSSH CA public key file used to restore pre-existing trusted user CA keys in cleanup when active-trusted-user-ca-keys-version is set.",
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestCredentialz(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	// Create temporary directory for storing ssh keys/certificates.
	dir := t.TempDir()

	algo := "ed25519"
	if dut.Vendor() == ondatra.JUNIPER {
		algo = "rsa"
	}

	// Create ssh keys/certificates for CA & testuser.
	credz.CreateSSHKeyPairAlgo(t, dir, "ca", algo)
	credz.CreateSSHKeyPairAlgo(t, dir, username, algo)
	credz.CreateUserCertificate(t, dir, userPrincipal)

	// Setup local user and password via gNSI Credentialz.
	credz.SetupUser(t, dut, username)
	password := credz.GeneratePassword()
	credz.RotateUserPassword(t, dut, username, password, credz.GenerateVersion(), uint64(time.Now().Unix()))

	// Capture the DUT's pre-test SSH authentication types policy before mutating
	// it so cleanup restores the exact pre-test baseline (never unconditionally
	// enabling PASSWORD or KBDINTERACTIVE on hardened PUBKEY-only deployments).
	authBaseline := credz.CaptureSSHAuthTypesBaseline(t.Context(), t, dut, username, password)
	if !authBaseline.Captured {
		t.Fatalf("CaptureSSHAuthTypesBaseline() failed to determine pre-test SSH auth policy; refusing to mutate without baseline: %v", authBaseline.Err)
	}

	// Check whether a pre-existing trusted user CA is installed before calling
	// RotateTrustedUserCA, which replaces the entire host-wide trusted user CA list.
	var preCAVersion string
	var preCACreatedOn uint64
	sshServerState, sshServerPresent := gnmi.Lookup(t, dut, gnmi.OC().System().SshServer().State()).Val()
	if sshServerPresent && sshServerState != nil {
		preCAVersion = sshServerState.GetActiveTrustedUserCaKeysVersion()
		preCACreatedOn = sshServerState.GetActiveTrustedUserCaKeysCreatedOn()
		if preCACreatedOn > 1e12 {
			preCACreatedOn /= 1e9
		}
	}
	if *baselineTrustedUserCAFile != "" {
		restoreFile := *baselineTrustedUserCAFile
		restoreVer := preCAVersion
		if restoreVer == "" {
			restoreVer = credz.GenerateVersion()
		}
		restoreCreatedOn := preCACreatedOn
		if restoreCreatedOn == 0 {
			restoreCreatedOn = uint64(time.Now().Unix())
		}
		t.Cleanup(func() {
			if err := credz.RotateTrustedUserCAFromFileErr(t, dut, restoreFile, restoreVer, restoreCreatedOn); err != nil {
				t.Errorf("Failed restoring baseline trusted user CA from %q (version=%q): %v", restoreFile, restoreVer, err)
			}
		})
	} else if sshServerPresent && preCAVersion == "" {
		t.Cleanup(func() {
			if err := credz.ClearTrustedUserCAErr(t, dut); err != nil {
				t.Logf("Best-effort clearing ephemeral trusted user CA (no baseline CA was present): %v", err)
			}
		})
	} else if sshServerPresent {
		t.Logf("WARNING: DUT already has active trusted user CA keys (version=%q) and -baseline_trusted_user_ca_file is unset; overwriting with ephemeral test CA and skipping restore/clear in cleanup (gnsi.Credentialz has no GetTrustedUserCA RPC; pass -baseline_trusted_user_ca_file on DUTs with a persistent trusted user CA)", preCAVersion)
	} else {
		t.Logf("OpenConfig /system/ssh-server/state unavailable; skipping trusted user CA clear in cleanup to avoid wiping an unreadable baseline CA (set -baseline_trusted_user_ca_file to restore explicitly)")
	}
	credz.RotateTrustedUserCA(t, dut, dir)

	t.Cleanup(func() {
		credz.RestoreSSHAuthTypesBaseline(t, dut, authBaseline)
	})
	credz.RotateAuthenticationTypes(t, dut, []credentialzpb.AuthenticationType{
		credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY,
	})

	t.Cleanup(func() {
		if err := credz.ClearAuthorizedPrincipalErr(t, dut, username); err != nil {
			t.Errorf("Failed clearing authorized SSH principal for %q in cleanup: %v", username, err)
		}
	})
	credz.RotateAuthorizedPrincipal(t, dut, username, userPrincipal)

	// Case 1: Failure (SSH password authentication disallowed).
	t.Run("case_1_ssh_password_auth_disallowed", func(t *testing.T) {
		var startingRejectCounter, startingLastRejectTime uint64
		if !deviations.SSHServerCountersUnsupported(dut) {
			startingRejectCounter, startingLastRejectTime = credz.GetRejectTelemetry(t, dut)
		}

		// Verify SSH password authentication is explicitly disallowed.
		if err := credz.WaitForSSHPasswordDisallowed(t.Context(), t, dut, username, password, maxSSHRetry, sshAttemptTimeout, sshRetryInterval); err != nil {
			t.Fatalf("WaitForSSHPasswordDisallowed(%q) failed: %v", username, err)
		}

		// Poll SSH reject telemetry counters until incremented.
		if !deviations.SSHServerCountersUnsupported(dut) {
			val, ok := gnmi.Watch(t, dut, gnmi.OC().System().SshServer().Counters().State(), counterWatchTimeout, func(v *ygnmi.Value[*oc.System_SshServer_Counters]) bool {
				c, present := v.Val()
				return present && c.GetAccessRejects() > startingRejectCounter && c.GetLastAccessReject() > startingLastRejectTime
			}).Await(t)
			var endingRejectCounter, endingLastRejectTime uint64
			var gotVal bool
			if ok && val != nil {
				if c, present := val.Val(); present {
					endingRejectCounter = c.GetAccessRejects()
					endingLastRejectTime = c.GetLastAccessReject()
					gotVal = true
				}
			}
			if !gotVal {
				endingRejectCounter, endingLastRejectTime = credz.GetRejectTelemetry(t, dut)
			}
			if endingRejectCounter <= startingRejectCounter {
				t.Errorf("SSH server access-rejects = %d, want > %d", endingRejectCounter, startingRejectCounter)
			}
			if endingLastRejectTime <= startingLastRejectTime {
				t.Errorf("SSH server last-access-reject = %d, want > %d", endingLastRejectTime, startingLastRejectTime)
			}
		}
	})

	// TODO(openconfig/featureprofiles): Implement Case 2 (serial console login
	// with password) once Ondatra testbed bindings expose authenticated serial
	// console login APIs.

	// Case 3: Success (SSH user certificate authentication allowed and accounted).
	t.Run("case_3_ssh_cert_auth_allowed_and_accounted", func(t *testing.T) {
		// Wait for rotated user CA / authorized principal / PUBKEY policy to
		// converge before capturing T0 so transient sshd reload retries cannot
		// emit AUTHN_STATUS_FAIL records inside Case 3's RecordSubscribe(T0) stream.
		probeConn, err := credz.DialSSHWithCertificateRetry(t.Context(), t, dut, username, dir, maxSSHRetry, sshAttemptTimeout, sshRetryInterval)
		if err != nil {
			t.Fatalf("DialSSHWithCertificateRetry(%q) convergence probe failed: %v", username, err)
		}
		_ = probeConn.Close()

		// Capture router time right before the measured Case 3 session so
		// pre-test probes, Case 1 disallowed attempts, and the convergence probe
		// cannot appear in Case 3's RecordSubscribe(T0) stream.
		routerStartTime := helpers.GetRouterTime(t, dut)
		recordStartTime := timestamppb.New(routerStartTime)
		// Advance past 1s router timestamp granularity so Case 3 records sort strictly after T0.
		time.Sleep(1 * time.Second)

		var startingAcceptCounter, startingLastAcceptTime uint64
		if !deviations.SSHServerCountersUnsupported(dut) {
			startingAcceptCounter, startingLastAcceptTime = credz.GetAcceptTelemetry(t, dut)
		}

		// Verify SSH user certificate authentication succeeds cleanly.
		conn, err := credz.DialSSHWithCertificateRetry(t.Context(), t, dut, username, dir, maxSSHRetry, sshAttemptTimeout, sshRetryInterval)
		if err != nil {
			t.Fatalf("DialSSHWithCertificateRetry(%q) failed: %v", username, err)
		}
		defer conn.Close()

		// Run read-only CLI command for gNSI Acctz accounting.
		cmdCtx, cmdCancel := context.WithTimeout(t.Context(), sshAttemptTimeout)
		defer cmdCancel()
		sess, err := conn.RunCommand(cmdCtx, command)
		if err != nil {
			t.Fatalf("RunCommand(%q) failed: %v", command, err)
		}
		t.Logf("Command %q output: %s", command, sess.Output())

		// Poll SSH accept telemetry counters until incremented.
		if !deviations.SSHServerCountersUnsupported(dut) {
			val, ok := gnmi.Watch(t, dut, gnmi.OC().System().SshServer().Counters().State(), counterWatchTimeout, func(v *ygnmi.Value[*oc.System_SshServer_Counters]) bool {
				c, present := v.Val()
				return present && c.GetAccessAccepts() > startingAcceptCounter && c.GetLastAccessAccept() > startingLastAcceptTime
			}).Await(t)
			var endingAcceptCounter, endingLastAcceptTime uint64
			var gotVal bool
			if ok && val != nil {
				if c, present := val.Val(); present {
					endingAcceptCounter = c.GetAccessAccepts()
					endingLastAcceptTime = c.GetLastAccessAccept()
					gotVal = true
				}
			}
			if !gotVal {
				endingAcceptCounter, endingLastAcceptTime = credz.GetAcceptTelemetry(t, dut)
			}
			if endingAcceptCounter <= startingAcceptCounter {
				t.Errorf("SSH server access-accepts = %d, want > %d", endingAcceptCounter, startingAcceptCounter)
			}
			if endingLastAcceptTime <= startingLastAcceptTime {
				t.Errorf("SSH server last-access-accept = %d, want > %d", endingLastAcceptTime, startingLastAcceptTime)
			}
		}

		// Verify CommandService accounting record via gNSI AcctzStream.RecordSubscribe(T0).
		acctzClient := dut.RawAPIs().GNSI(t).AcctzStream()
		acctzCtx, acctzCancel := context.WithTimeout(t.Context(), acctzStreamTimeout)
		defer acctzCancel()
		acctzSubClient, err := acctzClient.RecordSubscribe(acctzCtx, &acctzpb.RecordRequest{Timestamp: recordStartTime})
		if err != nil {
			t.Fatalf("AcctzStream.RecordSubscribe() failed: %v", err)
		}

		var (
			foundCommandWithPrincipal  bool
			sawCommandWithoutPrincipal bool
			sawAuthnRecord             bool
			principalChannels          = make(map[string]bool)
		)
		for {
			acctzResponse, err := acctzSubClient.Recv()
			if err != nil {
				if status.Code(err) == codes.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
					t.Log("Done receiving records...")
					break
				}
				t.Fatalf("AcctzStream.RecordSubscribe().Recv() failed before matching record for %q/%q: %v", username, userPrincipal, err)
			}

			if acctzResponse.GetHistoryIstruncated() {
				t.Errorf("AcctzStream.RecordSubscribe() returned history_istruncated = true, want false; record: %s", credz.PrettyPrint(acctzResponse))
			}
			ts := acctzResponse.GetTimestamp()
			if ts == nil {
				t.Errorf("AcctzStream.RecordSubscribe() returned record with nil timestamp; record: %s", credz.PrettyPrint(acctzResponse))
				continue
			}
			if !ts.AsTime().After(recordStartTime.AsTime()) {
				t.Errorf("AcctzStream.RecordSubscribe() returned record with timestamp %v <= T0 (%v); record: %s", ts.AsTime(), recordStartTime.AsTime(), credz.PrettyPrint(acctzResponse))
				continue
			}

			matchedPrincipal, matchErr := credz.MatchAcctzSSHUserRecord(acctzResponse, username, userPrincipal)
			if matchErr != nil {
				t.Fatalf("MatchAcctzSSHUserRecord(%q, %q) mismatch: %v\nRecord: %s", username, userPrincipal, matchErr, credz.PrettyPrint(acctzResponse))
			}

			identity := acctzResponse.GetSessionInfo().GetUser().GetIdentity()
			isTestUser := matchedPrincipal || identity == username
			if !isTestUser {
				continue
			}

			channelID := acctzResponse.GetSessionInfo().GetChannelId()
			if matchedPrincipal && channelID != "" {
				principalChannels[channelID] = true
			}

			if authn := acctzResponse.GetSessionInfo().GetAuthn(); authn != nil {
				sawAuthnRecord = true
				if gotType := authn.GetType(); gotType != acctzpb.AuthnDetail_AUTHN_TYPE_SSHCERT {
					t.Errorf("Acctz record session_info.authn.type = %v, want AUTHN_TYPE_SSHCERT; record: %s", gotType, credz.PrettyPrint(acctzResponse))
				}
				if gotStatus := authn.GetStatus(); gotStatus != acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS {
					t.Errorf("Acctz record session_info.authn.status = %v, want AUTHN_STATUS_SUCCESS; record: %s", gotStatus, credz.PrettyPrint(acctzResponse))
				}
			}

			cmdSvc := acctzResponse.GetCmdService()
			if cmdSvc == nil {
				continue
			}

			if credz.CommandServiceCommand(cmdSvc) == command {
				if cmdSvc.GetCmdIstruncated() {
					t.Errorf("CommandService(%q) cmd_istruncated = true, want false", command)
				}
				if cmdSvc.GetCmdArgsIstruncated() {
					t.Errorf("CommandService(%q) cmd_args_istruncated = true, want false", command)
				}
				if gotSvcType := cmdSvc.GetServiceType(); gotSvcType != acctzpb.CommandService_CMD_SERVICE_TYPE_CLI {
					t.Errorf("CommandService(%q) service_type = %v, want CMD_SERVICE_TYPE_CLI", command, gotSvcType)
				}
				if gotAuthz := cmdSvc.GetAuthz().GetStatus(); gotAuthz != acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT {
					t.Errorf("CommandService(%q) authz.status = %v, want AUTHZ_STATUS_PERMIT", command, gotAuthz)
				}
				if matchedPrincipal || (channelID != "" && principalChannels[channelID]) {
					t.Logf("Found CommandService accounting record for %q with certificate principal %q: %s", command, userPrincipal, credz.PrettyPrint(acctzResponse))
					foundCommandWithPrincipal = true
				} else if identity == username && acctzResponse.GetSessionInfo().GetUser().GetSshPrincipal() == "" {
					sawCommandWithoutPrincipal = true
					t.Logf("Saw CommandService accounting record for %q under user %q missing ssh_principal %q: %s", command, username, userPrincipal, credz.PrettyPrint(acctzResponse))
				}
			}

			if foundCommandWithPrincipal && sawAuthnRecord {
				break
			}
		}
		if !sawAuthnRecord {
			t.Errorf("AcctzStream.RecordSubscribe(T0=%v) saw no record for %q/%q with session_info.authn populated (want AUTHN_TYPE_SSHCERT + AUTHN_STATUS_SUCCESS)", routerStartTime, username, userPrincipal)
		}
		if !foundCommandWithPrincipal {
			if sawCommandWithoutPrincipal {
				t.Fatalf("AcctzStream.RecordSubscribe(T0=%v) saw CommandService record for %q under user %q with empty ssh_principal; want certificate principal %q accounted in user.ssh_principal or user.identity", routerStartTime, command, username, userPrincipal)
			}
			t.Fatalf("AcctzStream.RecordSubscribe(T0=%v) found no CommandService record for command %q carrying certificate principal %q", routerStartTime, command, userPrincipal)
		}
	})
}
