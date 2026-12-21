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

package passwordconsolelogin_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/security/credz"
	credentialzpb "github.com/openconfig/gnsi/credentialz"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	username = "testuser"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestCredentialz(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	passwordCreatedOn := uint64(time.Now().Unix())
	passwordVersion := credz.GenerateVersion()

	// Setup local test user and rotate password via gNSI Credentialz.
	credz.SetupUser(t, dut, username)
	password := credz.GeneratePassword()

	t.Logf("Rotating user password on DUT (version=%q)", passwordVersion)
	credz.RotateUserPassword(t, dut, username, password, passwordVersion, passwordCreatedOn)

	// TODO(openconfig/featureprofiles): Switch verification transport to
	// authenticated serial console login once Ondatra testbed bindings expose
	// serial console login APIs. Until then, temporarily enable SSH password
	// authentication alongside public-key while capturing and restoring the
	// exact pre-test SSH authentication policy baseline in t.Cleanup.
	if dut.Vendor() == ondatra.JUNIPER {
		t.Logf("Juniper vendor, capturing baseline and enabling password authentication order for SSH verification")
		baseline := credz.CaptureJuniperSSHAuthBaseline(t, dut)
		if !baseline.Captured {
			t.Fatalf("CaptureJuniperSSHAuthBaseline() failed to read pre-test authentication-order; refusing to mutate Juniper AAA without baseline")
		}
		t.Cleanup(func() {
			t.Logf("Juniper vendor, restoring pre-test authentication-order baseline")
			if restoreCfg := credz.BuildJuniperSSHAuthRestoreConfig(baseline); restoreCfg != "" {
				if err := credz.GNMICLIConfigWithRetryErr(t, dut, restoreCfg); err != nil {
					t.Errorf("Failed restoring Juniper authentication-order baseline: %v", err)
				}
			}
		})
		cliConfig := `
system {
	authentication-order password;
}
`
		credz.GNMICLIConfigWithRetry(t, dut, cliConfig)
	}

	authBaseline := credz.CaptureSSHAuthTypesBaseline(t.Context(), t, dut, username, password)
	if !authBaseline.Captured {
		t.Fatalf("CaptureSSHAuthTypesBaseline() failed to determine pre-test SSH auth policy; refusing to mutate without baseline: %v", authBaseline.Err)
	}
	if !slices.Contains(authBaseline.AuthTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD) {
		t.Logf("Vendor %s has hardened SSH policy (%v); temporarily enabling PASSWORD alongside PUBKEY and restoring in cleanup", dut.Vendor(), authBaseline.AuthTypes)
		t.Cleanup(func() {
			credz.RestoreSSHAuthTypesBaseline(t, dut, authBaseline)
		})
		credz.RotateAuthenticationTypes(t, dut, []credentialzpb.AuthenticationType{
			credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD,
			credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY,
		})
	}

	const (
		positiveAuthTimeout        = 60 * time.Second
		positiveAuthAttemptTimeout = 30 * time.Second
		positiveAuthRetryInterval  = 5 * time.Second
		negativeAuthTimeout        = 30 * time.Second
		telemetryWatchTimeout      = 30 * time.Second
	)

	// Case 1: Positive authentication + OpenConfig password telemetry (fail-fast).
	var positiveAuthSucceeded bool
	t.Run("case_1_auth_succeeds_and_telemetry_matches", func(t *testing.T) {
		client, err := credz.DialSSHWithPasswordRetry(t.Context(), t, dut, username, password, positiveAuthTimeout, positiveAuthAttemptTimeout, positiveAuthRetryInterval)
		if err != nil {
			t.Fatalf("DialSSHWithPasswordRetry(%q) failed: %v", username, err)
		}
		defer client.Close()
		positiveAuthSucceeded = true

		// Poll OpenConfig state telemetry for password-version and password-created-on.
		val, ok := gnmi.Watch(t, dut, gnmi.OC().System().Aaa().Authentication().User(username).State(), telemetryWatchTimeout, func(v *ygnmi.Value[*oc.System_Aaa_Authentication_User]) bool {
			u, present := v.Val()
			return present &&
				u.GetPasswordVersion() == passwordVersion &&
				credz.CreatedOnMatches(u.GetPasswordCreatedOn(), passwordCreatedOn)
		}).Await(t)
		var userState *oc.System_Aaa_Authentication_User
		if ok && val != nil {
			userState, _ = val.Val()
		}
		if userState == nil {
			userState = gnmi.Get(t, dut, gnmi.OC().System().Aaa().Authentication().User(username).State())
		}
		if got, want := userState.GetPasswordVersion(), passwordVersion; got != want {
			t.Errorf("OC password-version = %q, want %q", got, want)
		}
		if got := userState.GetPasswordCreatedOn(); !credz.CreatedOnMatches(got, passwordCreatedOn) {
			t.Errorf("OC password-created-on = %d, want %d (seconds) or %d (nanoseconds)", got, passwordCreatedOn, passwordCreatedOn*1e9)
		}
	})
	if !positiveAuthSucceeded {
		t.Fatalf("Case 1 positive password authentication failed; aborting negative subtests to prevent false positives")
	}

	// Case 2 (incorrect password) and Case 3 (invalid username).
	negativeTestCases := []struct {
		name          string
		desc          string
		loginUser     string
		loginPassword string
	}{
		{
			name:          "case_2_auth_fails_bad_password",
			desc:          "Case 2: Failure (incorrect password) - authenticate with testuser and incorrect password and assert explicit rejection",
			loginUser:     username,
			loginPassword: "notthepassword",
		},
		{
			name:          "case_3_auth_fails_bad_username",
			desc:          "Case 3: Failure (invalid username) - authenticate with invalid username and valid password and assert explicit rejection",
			loginUser:     "notadmin",
			loginPassword: password,
		},
	}
	for _, tc := range negativeTestCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Log(tc.desc)
			ctx, cancel := context.WithTimeout(t.Context(), negativeAuthTimeout)
			defer cancel()
			client, err := credz.SSHWithPassword(ctx, dut, tc.loginUser, tc.loginPassword)
			if client != nil {
				defer client.Close()
			}
			if valErr := credz.ValidatePasswordAuthRejectionError(err); valErr != nil {
				t.Fatalf("SSHWithPassword(%q) unexpected result: %v", tc.loginUser, valErr)
			}
		})
	}
}
