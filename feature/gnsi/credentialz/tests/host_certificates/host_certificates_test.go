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

package hostcertificates_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/args"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/security/credz"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"golang.org/x/crypto/ssh"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestCredentialz(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	// Create temporary directory for storing ephemeral CA and signed host certificate.
	dir := t.TempDir()

	// Create ephemeral SSH CA keypair for signing the DUT's existing host public key.
	credz.CreateSSHKeyPair(t, dir, "ca")
	caPubBytes, err := os.ReadFile(filepath.Join(dir, "ca.pub"))
	if err != nil {
		t.Fatalf("os.ReadFile(ca.pub) failed: %v", err)
	}
	caPubKey, _, _, _, err := ssh.ParseAuthorizedKey(caPubBytes)
	if err != nil {
		t.Fatalf("ssh.ParseAuthorizedKey(ca.pub) failed: %v", err)
	}

	// Fetch the DUT's existing SSH host public keys via gNSI Credentialz GetPublicKeys
	// and select a supported host public key (reusing the DUT's existing private host key).
	supportedAlgos := []string{
		ssh.KeyAlgoED25519,
		ssh.KeyAlgoECDSA256,
		ssh.KeyAlgoECDSA384,
		ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoRSA,
	}
	selectedAlgo, dutKey := credz.SelectDUTHostPublicKey(t, dut, supportedAlgos...)

	// Capture pre-test host certificate state across all supported algorithms
	// before rotating so t.Cleanup unconditionally restores all pre-test certs.
	var preTestVersion string
	var preTestCreatedOn uint64
	if preState, ok := gnmi.Lookup(t, dut, gnmi.OC().System().SshServer().State()).Val(); ok {
		preTestVersion = preState.GetActiveHostCertificateVersion()
		preTestCreatedOn = preState.GetActiveHostCertificateCreatedOn()
		if preTestCreatedOn > 1e12 {
			preTestCreatedOn /= 1e9
		}
	}
	prober := credz.NewHostKeyProber(t, dut, *args.Fqdn)
	preTestCerts, preTestProbed := prober.CapturePreTestHostCertificates(t.Context(), t, supportedAlgos)
	if !preTestProbed {
		t.Fatalf("CapturePreTestHostCertificates() failed to probe pre-test SSH host key/cert; refusing to mutate host certificate without baseline (OC version=%q)", preTestVersion)
	}
	if preTestVersion != "" && len(preTestCerts) == 0 {
		t.Fatalf("OC reports active host certificate version %q, but SSH probe did not capture any host certificate; refusing to mutate without baseline", preTestVersion)
	}

	// Sign the selected DUT host public key with the ephemeral test CA before
	// registering cleanup so a local ssh-keygen failure never touches the DUT.
	credz.CreateHostCertificate(t, dut, dir, dutKey)
	t.Cleanup(func() {
		if len(preTestCerts) > 0 {
			if err := credz.RestoreHostCertificatesBytesErr(t, dut, preTestCerts, preTestVersion, preTestCreatedOn); err != nil {
				t.Errorf("Failed restoring pre-test SSH host certificate(s) (version=%q): %v", preTestVersion, err)
			}
			return
		}
		// Per credentialz.proto, ServerKeysRequest replaces all server keys and
		// has no certificate-only clear semantics (sending empty auth_artifacts
		// can delete host keys on targets such as Nokia SR Linux).
		t.Logf("Pre-test SSH handshake confirmed bare host key with no active host certificate; skipping destructive empty ServerKeysRequest (out-of-band teardown or re-rotation is required to remove the ephemeral test certificate)")
	})

	hostCertificateVersion := credz.GenerateVersion()
	hostCertificateCreatedOn := uint64(time.Now().Unix())
	credz.RotateAuthenticationArtifacts(t, dut, "", dir, hostCertificateVersion, hostCertificateCreatedOn)

	// Case 1: Verify presented SSH host certificate (without SSH password auth)
	// and OpenConfig active-host-certificate telemetry.
	t.Run("case_1_host_certificate_handshake_and_telemetry", func(t *testing.T) {
		certificateContents, err := os.ReadFile(filepath.Join(dir, dut.ID()+"-cert.pub"))
		if err != nil {
			t.Fatalf("os.ReadFile(%s-cert.pub) failed: %v", dut.ID(), err)
		}
		publicKey, _, _, _, err := ssh.ParseAuthorizedKey(certificateContents)
		if err != nil {
			t.Fatalf("ssh.ParseAuthorizedKey(%s-cert.pub) failed: %v", dut.ID(), err)
		}
		wantCert, ok := publicKey.(*ssh.Certificate)
		if !ok {
			t.Fatalf("parsed host certificate type = %T, want *ssh.Certificate", publicKey)
		}

		const (
			handshakeTimeout       = 45 * time.Second
			handshakeRetryInterval = 3 * time.Second
			telemetryWatchTimeout  = 30 * time.Second
		)
		if err := prober.WaitForHostCertificate(
			t.Context(),
			t,
			selectedAlgo,
			wantCert,
			caPubKey,
			handshakeTimeout,
			handshakeRetryInterval,
		); err != nil {
			t.Fatalf("WaitForHostCertificate(%q, %q) failed: %v", dut.Name(), selectedAlgo, err)
		}

		// Verify OpenConfig host certificate telemetry values match RotateHostParameters metadata.
		val, ok := gnmi.Watch(t, dut, gnmi.OC().System().SshServer().State(), telemetryWatchTimeout, func(v *ygnmi.Value[*oc.System_SshServer]) bool {
			s, present := v.Val()
			return present &&
				s.GetActiveHostCertificateVersion() == hostCertificateVersion &&
				credz.CreatedOnMatches(s.GetActiveHostCertificateCreatedOn(), hostCertificateCreatedOn)
		}).Await(t)
		var sshServer *oc.System_SshServer
		if ok && val != nil {
			sshServer, _ = val.Val()
		}
		if sshServer == nil {
			sshServer = gnmi.Get(t, dut, gnmi.OC().System().SshServer().State())
		}
		if got, want := sshServer.GetActiveHostCertificateVersion(), hostCertificateVersion; got != want {
			t.Errorf("OC active-host-certificate-version = %q, want %q", got, want)
		}
		if got := sshServer.GetActiveHostCertificateCreatedOn(); !credz.CreatedOnMatches(got, hostCertificateCreatedOn) {
			t.Errorf("OC active-host-certificate-created-on = %d, want %d (seconds) or %d (nanoseconds)", got, hostCertificateCreatedOn, hostCertificateCreatedOn*1e9)
		}
	})
}
