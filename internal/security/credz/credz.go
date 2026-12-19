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

// Package credz provides helper APIs to simplify writing credentialz test cases.
package credz

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	acctzpb "github.com/openconfig/gnsi/acctz"
	credentialzpb "github.com/openconfig/gnsi/credentialz"
	tpb "github.com/openconfig/kne/proto/topo"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/binding"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	lowercase                  = "abcdefghijklmnopqrstuvwxyz"
	uppercase                  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	digits                     = "0123456789"
	symbols                    = "!@#$%^&*(){}[]\\:;\"'"
	dutKey                     = "dut"
	userKey                    = "testuser"
	caKey                      = "ca"
	hostCertPrincipal          = "dut.example.com"
	minPasswordLength          = 24
	maxPasswordLength          = 32
	defaultSSHPort             = 22
	credzRotateMaxAttempts     = 10
	credzRotateInitialBackoff  = time.Second
	credzRotateMaxBackoff      = 10 * time.Second
	credzRotateAttemptTimeout  = 30 * time.Second
	directProbeFailThreshold   = 3
	directProbeAttemptTimeout  = 5 * time.Second
	bindingProbeRetryAttempts  = 3
	bindingProbeRetryInterval  = 3 * time.Second
	baselineProbeMaxAttempts   = 3
	baselineProbeRetryInterval = 2 * time.Second
)

var (
	sleepFn                     = time.Sleep
	errHostKeyCaptured          = errors.New("ssh host key captured during handshake")
	errPasswordAuthStillOffered = errors.New("ssh server still offered password or keyboard-interactive authentication")
	resolveTCPAddrFn            = net.ResolveTCPAddr
	dialTCPContextFn            = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}
)

// CreatedOnMatches reports whether got matches wantSeconds in either Unix
// seconds (gNSI credentialz.proto reports created_on as-is) or Unix
// nanoseconds (openconfig-gnsi-credentialz.yang models timeticks64).
func CreatedOnMatches(got, wantSeconds uint64) bool {
	return got == wantSeconds || got == wantSeconds*1e9
}

// PrettyPrint prints rpc requests/responses in a pretty format.
func PrettyPrint(i any) string {
	s, _ := json.MarshalIndent(i, "", "\t")
	return string(s)
}

func dialCredentialzClientErr(ctx context.Context, dut *ondatra.DUTDevice) (credentialzpb.CredentialzClient, error) {
	gnsiClients, err := dut.RawAPIs().BindingDUT().DialGNSI(ctx)
	if err != nil {
		return nil, fmt.Errorf("dialing gNSI for credentialz: %w", err)
	}
	return gnsiClients.Credentialz(), nil
}

func checkOCUserNotExistsErr(t testing.TB, dut *ondatra.DUTDevice, username string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(testContext(t)), credzRotateAttemptTimeout)
	defer cancel()
	gnmiClient, err := dut.RawAPIs().BindingDUT().DialGNMI(ctx)
	if err != nil {
		return fmt.Errorf("dialing gNMI to check OpenConfig user %q: %w", username, err)
	}
	yc, err := ygnmi.NewClient(gnmiClient, ygnmi.WithTarget(dut.ID()))
	if err != nil {
		return fmt.Errorf("creating ygnmi client to check user %q: %w", username, err)
	}
	if existing, lookupErr := ygnmi.Lookup(ctx, yc, gnmi.OC().System().Aaa().Authentication().User(username).Config()); lookupErr == nil && existing.IsPresent() {
		return fmt.Errorf("OpenConfig AAA user %q already exists on DUT %q; refusing to overwrite or delete pre-existing account", username, dut.Name())
	}
	return nil
}

func setupOCUserErr(t testing.TB, dut *ondatra.DUTDevice, username string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(testContext(t)), credzRotateAttemptTimeout)
	defer cancel()
	gnmiClient, err := dut.RawAPIs().BindingDUT().DialGNMI(ctx)
	if err != nil {
		return fmt.Errorf("dialing gNMI to create OpenConfig user %q: %w", username, err)
	}
	yc, err := ygnmi.NewClient(gnmiClient, ygnmi.WithTarget(dut.ID()))
	if err != nil {
		return fmt.Errorf("creating ygnmi client for user %q: %w", username, err)
	}
	auth := &oc.System_Aaa_Authentication{}
	user := auth.GetOrCreateUser(username)
	user.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	if _, err := ygnmi.Update(ctx, yc, gnmi.OC().System().Aaa().Authentication().Config(), auth); err != nil {
		return fmt.Errorf("creating OpenConfig AAA user %q: %w", username, err)
	}
	return nil
}

func deleteOCUserErr(t testing.TB, dut *ondatra.DUTDevice, username string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(testContext(t)), credzRotateAttemptTimeout)
	defer cancel()
	gnmiClient, err := dut.RawAPIs().BindingDUT().DialGNMI(ctx)
	if err != nil {
		return fmt.Errorf("dialing gNMI to delete OpenConfig user %q: %w", username, err)
	}
	yc, err := ygnmi.NewClient(gnmiClient, ygnmi.WithTarget(dut.ID()))
	if err != nil {
		return fmt.Errorf("creating ygnmi client to delete user %q: %w", username, err)
	}
	if _, err := ygnmi.Delete(ctx, yc, gnmi.OC().System().Aaa().Authentication().User(username).Config()); err != nil && status.Code(err) != codes.NotFound {
		return fmt.Errorf("deleting OpenConfig AAA user %q: %w", username, err)
	}
	return nil
}

// SetupUser setup user for credentialz tests. It refuses to overwrite a
// pre-existing OpenConfig AAA user and registers t.Cleanup before mutating so
// partial/timed-out commits never leak an admin account.
func SetupUser(t *testing.T, dut *ondatra.DUTDevice, username string) {
	t.Helper()
	if _, exists := gnmi.Lookup(t, dut, gnmi.OC().System().Aaa().Authentication().User(username).Config()).Val(); exists {
		t.Fatalf("OpenConfig AAA user %q already exists on DUT %q; refusing to overwrite or delete pre-existing account", username, dut.Name())
	}
	t.Cleanup(func() {
		if err := deleteOCUserErr(t, dut, username); err != nil {
			t.Errorf("Failed deleting OpenConfig AAA user %q in cleanup: %v", username, err)
		}
	})
	auth := &oc.System_Aaa_Authentication{}
	user := auth.GetOrCreateUser(username)
	user.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	gnmi.Update(t, dut, gnmi.OC().System().Aaa().Authentication().Config(), auth)
}

// GeneratePassword creates a password with following restrictions:
// - Must be 24-32 characters long.
// - Must use 4 of the 5 character classes ([a-z], [A-Z], [0-9], [!@#$%^&*(){}[]\:;'"], [ ]).
func GeneratePassword() string {
	// Create random length between 24-32 characters long.
	delta := maxPasswordLength - minPasswordLength + 1
	length := minPasswordLength + rand.Intn(delta)

	// Randomly shuffle a fresh local slice so concurrent callers never race.
	classes := []string{lowercase, uppercase, digits, symbols}
	rand.Shuffle(len(classes), func(i, j int) {
		classes[i], classes[j] = classes[j], classes[i]
	})

	var password strings.Builder

	// Add one random character from each selected class.
	for _, class := range classes {
		password.WriteByte(class[rand.Intn(len(class))])
	}

	// Fill remaining characters for the password.
	for password.Len() < length {
		class := classes[rand.Intn(len(classes))]
		password.WriteByte(class[rand.Intn(len(class))])
	}

	return password.String()
}

func retryOnUnavailableErr(t testing.TB, opName string, fn func() error) error {
	t.Helper()
	backoff := credzRotateInitialBackoff
	for attempt := 1; attempt <= credzRotateMaxAttempts; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		if status.Code(err) != codes.Unavailable || attempt == credzRotateMaxAttempts {
			return fmt.Errorf("%s failed (attempt %d/%d): %w", opName, attempt, credzRotateMaxAttempts, err)
		}
		t.Logf("%s returned Unavailable (attempt %d/%d), retrying in %v: %v", opName, attempt, credzRotateMaxAttempts, backoff, err)
		sleepFn(backoff)
		backoff *= 2
		if backoff > credzRotateMaxBackoff {
			backoff = credzRotateMaxBackoff
		}
	}
	return nil
}

func retryOnUnavailable(t testing.TB, opName string, fn func() error) {
	t.Helper()
	if err := retryOnUnavailableErr(t, opName, fn); err != nil {
		t.Fatal(err)
	}
}

func extractSendEOFStatus(recv func() error, sendErr error) error {
	if !errors.Is(sendErr, io.EOF) {
		return sendErr
	}
	for i := 0; i < 2; i++ {
		recvErr := recv()
		if recvErr == nil {
			continue
		}
		if !errors.Is(recvErr, io.EOF) {
			return recvErr
		}
		return sendErr
	}
	return sendErr
}

func describeHostParametersRequest(request *credentialzpb.RotateHostParametersRequest) string {
	switch req := request.GetRequest().(type) {
	case *credentialzpb.RotateHostParametersRequest_SshCaPublicKey:
		return fmt.Sprintf("ssh_ca_public_key (keys=%d, version=%q, created_on=%d)", len(req.SshCaPublicKey.GetSshCaPublicKeys()), req.SshCaPublicKey.GetVersion(), req.SshCaPublicKey.GetCreatedOn())
	case *credentialzpb.RotateHostParametersRequest_ServerKeys:
		return fmt.Sprintf("server_keys (artifacts=%d, version=%q, created_on=%d)", len(req.ServerKeys.GetAuthArtifacts()), req.ServerKeys.GetVersion(), req.ServerKeys.GetCreatedOn())
	case *credentialzpb.RotateHostParametersRequest_AuthenticationAllowed:
		return fmt.Sprintf("authentication_allowed (types=%v)", req.AuthenticationAllowed.GetAuthenticationTypes())
	case *credentialzpb.RotateHostParametersRequest_AuthorizedPrincipalCheck:
		return fmt.Sprintf("authorized_principal_check (tool=%v)", req.AuthorizedPrincipalCheck.GetTool())
	default:
		return fmt.Sprintf("%T", req)
	}
}

func describeAccountCredentialsRequest(request *credentialzpb.RotateAccountCredentialsRequest) string {
	switch req := request.GetRequest().(type) {
	case *credentialzpb.RotateAccountCredentialsRequest_Password:
		accounts := make([]string, 0, len(req.Password.GetAccounts()))
		for _, a := range req.Password.GetAccounts() {
			accounts = append(accounts, fmt.Sprintf("%s(version=%q,created_on=%d)", a.GetAccount(), a.GetVersion(), a.GetCreatedOn()))
		}
		return fmt.Sprintf("password (accounts=%v)", accounts)
	case *credentialzpb.RotateAccountCredentialsRequest_User:
		policies := make([]string, 0, len(req.User.GetPolicies()))
		for _, p := range req.User.GetPolicies() {
			policies = append(policies, fmt.Sprintf("%s(version=%q)", p.GetAccount(), p.GetVersion()))
		}
		return fmt.Sprintf("authorized_users (policies=%v)", policies)
	case *credentialzpb.RotateAccountCredentialsRequest_Credential:
		creds := make([]string, 0, len(req.Credential.GetCredentials()))
		for _, c := range req.Credential.GetCredentials() {
			creds = append(creds, fmt.Sprintf("%s(keys=%d,version=%q)", c.GetAccount(), len(c.GetAuthorizedKeys()), c.GetVersion()))
		}
		return fmt.Sprintf("authorized_keys (credentials=%v)", creds)
	default:
		return fmt.Sprintf("%T", req)
	}
}

func sendHostParametersAttempt(ctx context.Context, credzClient credentialzpb.CredentialzClient, request *credentialzpb.RotateHostParametersRequest) error {
	attemptCtx, cancel := context.WithTimeout(ctx, credzRotateAttemptTimeout)
	defer cancel()

	credzRotateClient, err := credzClient.RotateHostParameters(attemptCtx)
	if err != nil {
		return fmt.Errorf("opening rotate host parameters stream: %w", err)
	}
	if err := credzRotateClient.Send(request); err != nil {
		err = extractSendEOFStatus(func() error {
			_, recvErr := credzRotateClient.Recv()
			return recvErr
		}, err)
		return fmt.Errorf("sending rotate host parameters request: %w", err)
	}
	if _, err := credzRotateClient.Recv(); err != nil {
		return fmt.Errorf("receiving rotate host parameters response: %w", err)
	}
	finalizeReq := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_Finalize{
			Finalize: &credentialzpb.FinalizeRequest{},
		},
	}
	if err := credzRotateClient.Send(finalizeReq); err != nil {
		err = extractSendEOFStatus(func() error {
			_, recvErr := credzRotateClient.Recv()
			return recvErr
		}, err)
		return fmt.Errorf("sending rotate host parameters finalize request: %w", err)
	}
	if err := credzRotateClient.CloseSend(); err != nil {
		return fmt.Errorf("closing rotate host parameters send stream: %w", err)
	}
	for {
		_, err := credzRotateClient.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("draining rotate host parameters stream: %w", err)
		}
	}
}

func sendHostParametersRequestErr(t testing.TB, dut *ondatra.DUTDevice, request *credentialzpb.RotateHostParametersRequest) error {
	t.Helper()
	baseCtx := context.WithoutCancel(testContext(t))
	credzClient, err := dialCredentialzClientErr(baseCtx, dut)
	if err != nil {
		return err
	}
	t.Logf("Sending credentialz rotate host request: %s", describeHostParametersRequest(request))
	return retryOnUnavailableErr(t, "credentialz rotate host parameters", func() error {
		return sendHostParametersAttempt(baseCtx, credzClient, request)
	})
}

func sendHostParametersRequest(t *testing.T, dut *ondatra.DUTDevice, request *credentialzpb.RotateHostParametersRequest) {
	t.Helper()
	if err := sendHostParametersRequestErr(t, dut, request); err != nil {
		t.Fatal(err)
	}
}

func sendAccountCredentialsAttempt(ctx context.Context, credzClient credentialzpb.CredentialzClient, request *credentialzpb.RotateAccountCredentialsRequest) error {
	attemptCtx, cancel := context.WithTimeout(ctx, credzRotateAttemptTimeout)
	defer cancel()

	credzRotateClient, err := credzClient.RotateAccountCredentials(attemptCtx)
	if err != nil {
		return fmt.Errorf("opening rotate account credentials stream: %w", err)
	}
	if err := credzRotateClient.Send(request); err != nil {
		err = extractSendEOFStatus(func() error {
			_, recvErr := credzRotateClient.Recv()
			return recvErr
		}, err)
		return fmt.Errorf("sending rotate account credentials request: %w", err)
	}
	if _, err := credzRotateClient.Recv(); err != nil {
		return fmt.Errorf("receiving rotate account credentials response: %w", err)
	}
	finalizeReq := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_Finalize{
			Finalize: &credentialzpb.FinalizeRequest{},
		},
	}
	if err := credzRotateClient.Send(finalizeReq); err != nil {
		err = extractSendEOFStatus(func() error {
			_, recvErr := credzRotateClient.Recv()
			return recvErr
		}, err)
		return fmt.Errorf("sending rotate account credentials finalize request: %w", err)
	}
	if err := credzRotateClient.CloseSend(); err != nil {
		return fmt.Errorf("closing rotate account credentials send stream: %w", err)
	}
	for {
		_, err := credzRotateClient.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("draining rotate account credentials stream: %w", err)
		}
	}
}

func sendAccountCredentialsRequestErr(t testing.TB, dut *ondatra.DUTDevice, request *credentialzpb.RotateAccountCredentialsRequest) error {
	t.Helper()
	baseCtx := context.WithoutCancel(testContext(t))
	credzClient, err := dialCredentialzClientErr(baseCtx, dut)
	if err != nil {
		return err
	}
	t.Logf("Sending credentialz rotate account request: %s", describeAccountCredentialsRequest(request))
	return retryOnUnavailableErr(t, "credentialz rotate account credentials", func() error {
		return sendAccountCredentialsAttempt(baseCtx, credzClient, request)
	})
}

func sendAccountCredentialsRequest(t *testing.T, dut *ondatra.DUTDevice, request *credentialzpb.RotateAccountCredentialsRequest) {
	t.Helper()
	if err := sendAccountCredentialsRequestErr(t, dut, request); err != nil {
		t.Fatal(err)
	}
}

// GenerateVersion returns a unique version string for gNSI rotations.
func GenerateVersion() string {
	return fmt.Sprintf("v%d", time.Now().UnixNano())
}

// RotateUserPassword apply password for the specified username on the dut.
func RotateUserPassword(t *testing.T, dut *ondatra.DUTDevice, username, password, version string, createdOn uint64) {
	t.Helper()
	request := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_Password{
			Password: &credentialzpb.PasswordRequest{
				Accounts: []*credentialzpb.PasswordRequest_Account{
					{
						Account: username,
						Password: &credentialzpb.PasswordRequest_Password{
							Value: &credentialzpb.PasswordRequest_Password_Plaintext{
								Plaintext: password,
							},
						},
						Version:   version,
						CreatedOn: createdOn,
					},
				},
			},
		},
	}

	sendAccountCredentialsRequest(t, dut, request)
}

// RotateAuthorizedPrincipal apply authorized principal for the specified username on the dut.
func RotateAuthorizedPrincipal(t *testing.T, dut *ondatra.DUTDevice, username, userPrincipal string) {
	t.Helper()
	request := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_User{
			User: &credentialzpb.AuthorizedUsersRequest{
				Policies: []*credentialzpb.UserPolicy{
					{
						Account: username,
						AuthorizedPrincipals: &credentialzpb.UserPolicy_SshAuthorizedPrincipals{
							AuthorizedPrincipals: []*credentialzpb.UserPolicy_SshAuthorizedPrincipal{
								{
									AuthorizedUser: userPrincipal,
								},
							},
						},
						Version:   GenerateVersion(),
						CreatedOn: uint64(time.Now().Unix()),
					},
				},
			},
		},
	}

	sendAccountCredentialsRequest(t, dut, request)
}

// ClearAuthorizedPrincipalErr clears authorized SSH principals for username via
// RotateAccountCredentials with an empty AuthorizedPrincipals slice, returning
// an error so t.Cleanup callbacks can report failures non-fatally.
func ClearAuthorizedPrincipalErr(t testing.TB, dut *ondatra.DUTDevice, username string) error {
	t.Helper()
	request := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_User{
			User: &credentialzpb.AuthorizedUsersRequest{
				Policies: []*credentialzpb.UserPolicy{
					{
						Account: username,
						AuthorizedPrincipals: &credentialzpb.UserPolicy_SshAuthorizedPrincipals{
							AuthorizedPrincipals: nil,
						},
						Version:   GenerateVersion(),
						CreatedOn: uint64(time.Now().Unix()),
					},
				},
			},
		},
		ForceOverwrite: true,
	}
	return sendAccountCredentialsRequestErr(t, dut, request)
}

func rotateAuthorizedKeyErr(t testing.TB, dut *ondatra.DUTDevice, dir, username, version string, createdOn uint64) error {
	t.Helper()
	var keyContents []*credentialzpb.AccountCredentials_AuthorizedKey

	if dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, userKey+".pub"))
		if err != nil {
			return fmt.Errorf("reading public key contents: %w", err)
		}
		dataTypes := bytes.Fields(data)
		if len(dataTypes) < 2 {
			return fmt.Errorf("invalid authorized public key file in %q", dir)
		}
		keyType := keyTypeFromAlgo(string(dataTypes[0]))
		if keyType == credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED {
			return fmt.Errorf("unrecognized authorized key algorithm %q", string(dataTypes[0]))
		}
		authKey := dataTypes[1]
		keyContents = append(keyContents, &credentialzpb.AccountCredentials_AuthorizedKey{
			AuthorizedKey: authKey,
			KeyType:       keyType,
		})
	}
	request := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_Credential{
			Credential: &credentialzpb.AuthorizedKeysRequest{
				Credentials: []*credentialzpb.AccountCredentials{
					{
						Account:        username,
						AuthorizedKeys: keyContents,
						Version:        version,
						CreatedOn:      createdOn,
					},
				},
			},
		},
	}

	return sendAccountCredentialsRequestErr(t, dut, request)
}

// RotateAuthorizedKey read user key contents from the specified directory & apply it as authorized key on the dut.
func RotateAuthorizedKey(t *testing.T, dut *ondatra.DUTDevice, dir, username, version string, createdOn uint64) {
	t.Helper()
	if err := rotateAuthorizedKeyErr(t, dut, dir, username, version, createdOn); err != nil {
		t.Fatalf("RotateAuthorizedKey(%q) failed: %v", username, err)
	}
}

func parseCAPublicKeysFile(pubKeyPath string) ([]*credentialzpb.PublicKey, error) {
	data, err := os.ReadFile(pubKeyPath)
	if err != nil {
		return nil, fmt.Errorf("reading CA public key contents from %q: %w", pubKeyPath, err)
	}
	var keyContents []*credentialzpb.PublicKey
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		dataTypes := strings.Fields(line)
		if len(dataTypes) < 2 {
			return nil, fmt.Errorf("invalid CA public key line in %q", pubKeyPath)
		}
		keyType := keyTypeFromAlgo(dataTypes[0])
		if keyType == credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED {
			return nil, fmt.Errorf("unrecognized CA key type %q in %q", dataTypes[0], pubKeyPath)
		}
		keyContents = append(keyContents, &credentialzpb.PublicKey{
			PublicKey: []byte(dataTypes[1]),
			KeyType:   keyType,
		})
	}
	if len(keyContents) == 0 {
		return nil, fmt.Errorf("no CA public keys found in %q", pubKeyPath)
	}
	return keyContents, nil
}

// RotateTrustedUserCAFromFileErr applies one or more OpenSSH CA public keys
// from pubKeyPath via RotateHostParameters (CaPublicKeyRequest), retrying once
// with a fresh version if the DUT rejects the supplied version with
// AlreadyExists or InvalidArgument.
func RotateTrustedUserCAFromFileErr(t testing.TB, dut *ondatra.DUTDevice, pubKeyPath, version string, createdOn uint64) error {
	t.Helper()
	keyContents, err := parseCAPublicKeysFile(pubKeyPath)
	if err != nil {
		return err
	}
	send := func(ver string) error {
		request := &credentialzpb.RotateHostParametersRequest{
			Request: &credentialzpb.RotateHostParametersRequest_SshCaPublicKey{
				SshCaPublicKey: &credentialzpb.CaPublicKeyRequest{
					SshCaPublicKeys: keyContents,
					Version:         ver,
					CreatedOn:       createdOn,
				},
			},
		}
		return sendHostParametersRequestErr(t, dut, request)
	}
	if err := send(version); err != nil {
		if code := status.Code(err); code == codes.AlreadyExists || code == codes.InvalidArgument {
			freshVer := GenerateVersion()
			t.Logf("Restoring trusted user CA with version %q returned %s; retrying with fresh version %q", version, code, freshVer)
			return send(freshVer)
		}
		return err
	}
	return nil
}

// ClearTrustedUserCAErr clears the host-wide trusted user CA list via
// RotateHostParameters with an empty SshCaPublicKeys slice. Callers must only
// invoke this when they have confirmed no pre-existing trusted user CA was set.
func ClearTrustedUserCAErr(t testing.TB, dut *ondatra.DUTDevice) error {
	t.Helper()
	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_SshCaPublicKey{
			SshCaPublicKey: &credentialzpb.CaPublicKeyRequest{
				Version:   GenerateVersion(),
				CreatedOn: uint64(time.Now().Unix()),
			},
		},
	}
	return sendHostParametersRequestErr(t, dut, request)
}

// RotateTrustedUserCA read CA key contents from the specified directory & apply it on the dut.
func RotateTrustedUserCA(t *testing.T, dut *ondatra.DUTDevice, dir string) {
	t.Helper()
	if dir == "" {
		t.Fatalf("RotateTrustedUserCA requires a non-empty directory; use ClearTrustedUserCAErr explicitly when confirmed no baseline CA exists")
	}
	keyContents, err := parseCAPublicKeysFile(filepath.Join(dir, caKey+".pub"))
	if err != nil {
		t.Fatalf("Failed reading ca public key contents: %v", err)
	}
	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_SshCaPublicKey{
			SshCaPublicKey: &credentialzpb.CaPublicKeyRequest{
				SshCaPublicKeys: keyContents,
				Version:         GenerateVersion(),
				CreatedOn:       uint64(time.Now().Unix()),
			},
		},
	}

	sendHostParametersRequest(t, dut, request)
}

func rotateAuthenticationTypesErr(t testing.TB, dut *ondatra.DUTDevice, authTypes []credentialzpb.AuthenticationType) error {
	t.Helper()
	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_AuthenticationAllowed{
			AuthenticationAllowed: &credentialzpb.AllowedAuthenticationRequest{
				AuthenticationTypes: authTypes,
			},
		},
	}

	return sendHostParametersRequestErr(t, dut, request)
}

// RotateAuthenticationTypes apply specified host authentication types on the dut.
func RotateAuthenticationTypes(t *testing.T, dut *ondatra.DUTDevice, authTypes []credentialzpb.AuthenticationType) {
	t.Helper()
	if err := rotateAuthenticationTypesErr(t, dut, authTypes); err != nil {
		t.Fatal(err)
	}
}

// RotateAuthenticationArtifacts read dut key/certificate contents from the specified directory & apply it as host authentication artifacts on the dut.
func RotateAuthenticationArtifacts(t *testing.T, dut *ondatra.DUTDevice, keyDir, certDir, version string, createdOn uint64) {
	t.Helper()
	if keyDir == "" && certDir == "" {
		t.Fatalf("RotateAuthenticationArtifacts requires at least one of keyDir or certDir")
	}
	var artifactContents []*credentialzpb.ServerKeysRequest_AuthenticationArtifacts

	var keyData []byte
	var certData []byte
	var err error
	if keyDir != "" {
		keyData, err = os.ReadFile(filepath.Join(keyDir, dut.ID()))
		if err != nil {
			t.Fatalf("Failed reading host private key, error: %s", err)
		}
	}

	if certDir != "" {
		certData, err = os.ReadFile(filepath.Join(certDir, dut.ID()+"-cert.pub"))
		if err != nil {
			t.Fatalf("Failed reading host signed certificate, error: %s", err)
		}
	}

	artifactContents = append(artifactContents, &credentialzpb.ServerKeysRequest_AuthenticationArtifacts{
		PrivateKey:  keyData,
		Certificate: certData,
	})

	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_ServerKeys{
			ServerKeys: &credentialzpb.ServerKeysRequest{
				AuthArtifacts: artifactContents,
				Version:       version,
				CreatedOn:     createdOn,
			},
		},
	}
	sendHostParametersRequest(t, dut, request)
}

// RotateAuthorizedPrincipalCheck apply specified authorized principal tool on the dut.
func RotateAuthorizedPrincipalCheck(t *testing.T, dut *ondatra.DUTDevice, tool credentialzpb.AuthorizedPrincipalCheckRequest_Tool) {
	t.Helper()
	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_AuthorizedPrincipalCheck{
			AuthorizedPrincipalCheck: &credentialzpb.AuthorizedPrincipalCheckRequest{
				Tool: tool,
			},
		},
	}

	sendHostParametersRequest(t, dut, request)
}

// GetRejectTelemetry retrieve ssh reject telemetry counters from the dut.
func GetRejectTelemetry(t *testing.T, dut *ondatra.DUTDevice) (uint64, uint64) {
	t.Helper()
	sshCounters := gnmi.Get(t, dut, gnmi.OC().System().SshServer().Counters().State())
	return sshCounters.GetAccessRejects(), sshCounters.GetLastAccessReject()
}

// GetAcceptTelemetry retrieve ssh accept telemetry counters from the dut.
func GetAcceptTelemetry(t *testing.T, dut *ondatra.DUTDevice) (uint64, uint64) {
	t.Helper()
	sshCounters := gnmi.Get(t, dut, gnmi.OC().System().SshServer().Counters().State())
	return sshCounters.GetAccessAccepts(), sshCounters.GetLastAccessAccept()
}

// RotateHostCertificatesBytesErr pushes one or more OpenSSH-formatted host
// certificates to the DUT via RotateHostParameters (ServerKeysRequest) without
// modifying the DUT's existing host private keys, returning an error so
// t.Cleanup callbacks can report failures non-fatally. It rejects empty slices
// because ServerKeysRequest has replace-all-server-keys semantics.
func RotateHostCertificatesBytesErr(t testing.TB, dut *ondatra.DUTDevice, certs [][]byte, version string, createdOn uint64) error {
	t.Helper()
	if len(certs) == 0 {
		return status.Error(codes.InvalidArgument, "RotateHostCertificatesBytesErr requires at least one non-empty host certificate")
	}
	artifacts := make([]*credentialzpb.ServerKeysRequest_AuthenticationArtifacts, 0, len(certs))
	for i, certData := range certs {
		if len(bytes.TrimSpace(certData)) == 0 {
			return status.Errorf(codes.InvalidArgument, "RotateHostCertificatesBytesErr cert[%d] is empty", i)
		}
		artifacts = append(artifacts, &credentialzpb.ServerKeysRequest_AuthenticationArtifacts{
			Certificate: certData,
		})
	}
	request := &credentialzpb.RotateHostParametersRequest{
		Request: &credentialzpb.RotateHostParametersRequest_ServerKeys{
			ServerKeys: &credentialzpb.ServerKeysRequest{
				AuthArtifacts: artifacts,
				Version:       version,
				CreatedOn:     createdOn,
			},
		},
	}
	return sendHostParametersRequestErr(t, dut, request)
}

// RestoreHostCertificatesBytesErr restores previously captured host
// certificates, retrying once with a fresh version if the DUT rejects reusing
// preTestVersion with AlreadyExists or InvalidArgument (RotateHostParameters
// has no force_overwrite field in credentialz.proto).
func RestoreHostCertificatesBytesErr(t testing.TB, dut *ondatra.DUTDevice, certs [][]byte, preTestVersion string, createdOn uint64) error {
	t.Helper()
	restoreVer := preTestVersion
	if restoreVer == "" {
		restoreVer = GenerateVersion()
	}
	if createdOn == 0 {
		createdOn = uint64(time.Now().Unix())
	}
	t.Logf("Restoring %d pre-test SSH host certificate(s) (version=%q)", len(certs), restoreVer)
	err := RotateHostCertificatesBytesErr(t, dut, certs, restoreVer, createdOn)
	if err != nil && preTestVersion != "" {
		if code := status.Code(err); code == codes.AlreadyExists || code == codes.InvalidArgument {
			freshVer := GenerateVersion()
			t.Logf("Restoring host certificate(s) with pre-test version %q returned %s; retrying with fresh version %q", preTestVersion, code, freshVer)
			return RotateHostCertificatesBytesErr(t, dut, certs, freshVer, createdOn)
		}
	}
	return err
}

// RotateHostCertificateBytesErr pushes an OpenSSH-formatted host certificate to
// the DUT via RotateHostParameters (ServerKeysRequest) without modifying the
// DUT's existing host private key, returning an error so t.Cleanup callbacks
// can report failures non-fatally.
func RotateHostCertificateBytesErr(t testing.TB, dut *ondatra.DUTDevice, certData []byte, version string, createdOn uint64) error {
	t.Helper()
	return RotateHostCertificatesBytesErr(t, dut, [][]byte{certData}, version, createdOn)
}

// RotateHostCertificateBytes pushes an OpenSSH-formatted host certificate to
// the DUT via RotateHostParameters (ServerKeysRequest) without modifying the
// DUT's existing host private key.
func RotateHostCertificateBytes(t *testing.T, dut *ondatra.DUTDevice, certData []byte, version string, createdOn uint64) {
	t.Helper()
	if err := RotateHostCertificateBytesErr(t, dut, certData, version, createdOn); err != nil {
		t.Fatal(err)
	}
}

// TryClearHostCertificate is intentionally disabled and returns Unimplemented
// without issuing an RPC. Per credentialz.proto, ServerKeysRequest replaces all
// server keys (there is no certificate-only clear semantics), so sending an
// empty auth_artifacts list can delete the DUT's host keys (observed on Nokia
// SR Linux, leaving GetPublicKeys returning 0 keys across resets).
func TryClearHostCertificate(t testing.TB, _ *ondatra.DUTDevice) error {
	t.Helper()
	return status.Error(codes.Unimplemented, "gnsi.Credentialz ServerKeysRequest has no certificate-only clear semantics; refusing to send empty auth_artifacts")
}

func keyTypeMatchesAlgo(kt credentialzpb.KeyType, algo string) bool {
	switch kt {
	case credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED:
		return true
	case credentialzpb.KeyType_KEY_TYPE_RSA_2048, credentialzpb.KeyType_KEY_TYPE_RSA_3072, credentialzpb.KeyType_KEY_TYPE_RSA_4096:
		return algo == ssh.KeyAlgoRSA
	case credentialzpb.KeyType_KEY_TYPE_ECDSA_P_256:
		return algo == ssh.KeyAlgoECDSA256
	case credentialzpb.KeyType_KEY_TYPE_ECDSA_P_384:
		return algo == ssh.KeyAlgoECDSA384
	case credentialzpb.KeyType_KEY_TYPE_ECDSA_P_521:
		return algo == ssh.KeyAlgoECDSA521
	case credentialzpb.KeyType_KEY_TYPE_ED25519:
		return algo == ssh.KeyAlgoED25519
	default:
		return false
	}
}

func isUnsupportedKeyType(kt credentialzpb.KeyType) bool {
	// KEY_TYPE_MLDSA44_ED25519 (8) and KEY_TYPE_MLDSA87_P384 (9) are post-quantum
	// key types not supported by x/crypto/ssh and absent in older gnsi module versions.
	return strings.HasPrefix(kt.String(), "KEY_TYPE_MLDSA") || kt == credentialzpb.KeyType(8) || kt == credentialzpb.KeyType(9)
}

// parseAndNormalizeSSHPublicKey strictly parses a gNSI Credentialz PublicKey
// (OpenSSH authorized-key text, raw base64, or binary SSH wire bytes) into a
// validated, canonical OpenSSH public key line suitable for ssh-keygen signing.
// It rejects malformed wire keys and declared KeyType mismatches without
// silently stripping corrupt bytes.
func parseAndNormalizeSSHPublicKey(pk *credentialzpb.PublicKey) (string, []byte, error) {
	if pk == nil || len(pk.GetPublicKey()) == 0 {
		return "", nil, errors.New("public key payload is empty")
	}

	raw := pk.GetPublicKey()
	var pubKey ssh.PublicKey
	var parsedComment string

	if k, comment, _, _, err := ssh.ParseAuthorizedKey(raw); err == nil {
		pubKey = k
		parsedComment = comment
	} else {
		trimmed := strings.TrimSpace(string(raw))
		if decoded, decErr := base64.StdEncoding.DecodeString(trimmed); decErr == nil {
			if k, parseErr := ssh.ParsePublicKey(decoded); parseErr == nil {
				pubKey = k
			}
		}
		if pubKey == nil {
			if k, parseErr := ssh.ParsePublicKey(raw); parseErr == nil {
				pubKey = k
			}
		}
	}

	if pubKey == nil {
		return "", nil, fmt.Errorf("malformed SSH public key payload (key_type=%v, len=%d)", pk.GetKeyType(), len(raw))
	}

	algo := pubKey.Type()
	if !keyTypeMatchesAlgo(pk.GetKeyType(), algo) {
		return "", nil, fmt.Errorf("declared key_type %v does not match parsed SSH key algorithm %q", pk.GetKeyType(), algo)
	}

	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pubKey)))
	comment := strings.TrimSpace(pk.GetDescription())
	if comment == "" {
		comment = strings.TrimSpace(parsedComment)
	}
	comment = strings.Join(strings.Fields(comment), " ")
	if comment != "" {
		canonical += " " + comment
	}
	return algo, []byte(canonical), nil
}

// testContext returns t.Context() when t is a concrete *testing.T or *testing.B,
// falling back to context.Background() for synthetic testing.TB wrappers such
// as testt.fakeT whose embedded testing.TB is nil and would panic on t.Context().
func testContext(t testing.TB) context.Context {
	t.Helper()
	if rt, ok := t.(*testing.T); ok {
		return rt.Context()
	}
	if rb, ok := t.(*testing.B); ok {
		return rb.Context()
	}
	return context.Background()
}

// SelectDUTHostPublicKey fetches the DUT's existing SSH host public keys via
// gNSI Credentialz GetPublicKeys, validates every returned standard SSH key,
// and selects the first valid key matching preferredAlgos in priority order.
// It fails the test if the DUT returns no usable keys or any malformed/mismatched
// standard SSH host public key.
func SelectDUTHostPublicKey(t testing.TB, dut *ondatra.DUTDevice, preferredAlgos ...string) (string, []byte) {
	t.Helper()
	credzClient := dut.RawAPIs().GNSI(t).Credentialz()
	var response *credentialzpb.GetPublicKeysResponse
	retryOnUnavailable(t, "credentialz get public keys", func() error {
		ctx, cancel := context.WithTimeout(testContext(t), credzRotateAttemptTimeout)
		defer cancel()
		var err error
		response, err = credzClient.GetPublicKeys(ctx, &credentialzpb.GetPublicKeysRequest{})
		return err
	})
	if len(response.GetPublicKeys()) == 0 {
		t.Fatalf("GetPublicKeys() returned 0 host public keys on DUT %q; at least one existing host public key is required", dut.Name())
	}
	t.Logf("Fetched %d gNSI host public key(s) from DUT %q", len(response.GetPublicKeys()), dut.Name())

	type parsedHostKey struct {
		algo    string
		keyLine []byte
	}
	var validKeys []parsedHostKey
	for i, k := range response.GetPublicKeys() {
		if isUnsupportedKeyType(k.GetKeyType()) {
			t.Logf("Skipping unsupported post-quantum key_type[%d]: %v", i, k.GetKeyType())
			continue
		}
		algo, keyLine, err := parseAndNormalizeSSHPublicKey(k)
		if err != nil {
			t.Errorf("GetPublicKeys() key[%d] on DUT %q is invalid: %v", i, dut.Name(), err)
			continue
		}
		validKeys = append(validKeys, parsedHostKey{algo: algo, keyLine: keyLine})
	}

	for _, wantAlgo := range preferredAlgos {
		for _, k := range validKeys {
			if k.algo == wantAlgo {
				t.Logf("Selected DUT host public key (%s): %s", k.algo, string(k.keyLine))
				return k.algo, k.keyLine
			}
		}
	}
	if len(validKeys) > 0 {
		k := validKeys[0]
		t.Logf("Selected fallback DUT host public key (%s): %s", k.algo, string(k.keyLine))
		return k.algo, k.keyLine
	}
	t.Fatalf("GetPublicKeys() returned %d key(s) on DUT %q, none with a valid supported SSH public key", len(response.GetPublicKeys()), dut.Name())
	return "", nil
}

func createSSHKeyPairAlgoErr(dir, keyName, algo string) error {
	args := []string{
		"-t", algo,
	}
	if algo == "rsa" {
		args = append(args, "-b", "4096")
	}
	args = append(args, "-f", keyName, "-C", keyName, "-q", "-N", "")
	sshCmd := exec.Command("ssh-keygen", args...)
	sshCmd.Dir = dir
	out, err := sshCmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("generating %s key pair: %w (output: %s)", keyName, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// CreateSSHKeyPairAlgo creates ssh keypair with a filename of keyName in the specified directory with the specified algo.
func CreateSSHKeyPairAlgo(t *testing.T, dir, keyName, algo string) {
	t.Helper()
	if err := createSSHKeyPairAlgoErr(dir, keyName, algo); err != nil {
		t.Fatalf("Failed %v", err)
	}
}

// CreateSSHKeyPair creates ssh keypair with a filename of keyName in the specified directory.
// Keypairs can be created for ca/dut/testuser as per individual credentialz test requirements.
func CreateSSHKeyPair(t *testing.T, dir, keyName string) {
	t.Helper()
	CreateSSHKeyPairAlgo(t, dir, keyName, "ed25519")
}

// CreateUserCertificate creates ssh user certificate in the specified directory.
func CreateUserCertificate(t *testing.T, dir, userPrincipal string) {
	t.Helper()
	userCertCmd := exec.Command(
		"ssh-keygen",
		"-s", caKey,
		"-I", userKey,
		"-n", userPrincipal,
		"-V", "-1d:+52w",
		userKey+".pub",
	)
	userCertCmd.Dir = dir
	out, err := userCertCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Failed generating user cert, error: %s (output: %s)", err, strings.TrimSpace(string(out)))
	}
}

// CreateHostCertificate takes in dut key contents & creates ssh host certificate in the specified directory.
func CreateHostCertificate(t *testing.T, dut *ondatra.DUTDevice, dir string, dutKeyContents []byte) {
	t.Helper()
	t.Logf("DUT Public Key Contents used for cert generation: %s", string(dutKeyContents))
	err := os.WriteFile(filepath.Join(dir, dut.ID()+".pub"), dutKeyContents, 0o600)
	if err != nil {
		t.Fatalf("Failed writing dut public key to temp dir, error: %s", err)
	}
	cmd := exec.Command(
		"ssh-keygen",
		"-s", caKey, // sign using this ca key
		"-I", "identity", // key identity
		"-h",                    // create host (not user) certificate
		"-n", hostCertPrincipal, // principal(s)
		"-V", "-1d:+52w", // validity
		dut.ID()+".pub",
	)
	t.Logf("Generating host certificate: %v", cmd)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("Failed generating dut cert, error: %s (output: %s)", err, strings.TrimSpace(string(out)))
	}
}

func createHibaKeysCopy(t *testing.T, certsDir, keysDir string) {
	t.Helper()
	keyFiles := []string{
		"ca",
		"ca.pub",
		"hosts/dut",
		"hosts/dut.pub",
		"hosts/dut-cert.pub",
		"users/testuser",
		"users/testuser.pub",
		"users/testuser-cert.pub",
	}
	err := os.Mkdir(filepath.Join(keysDir, "hosts"), 0o700)
	if err != nil {
		t.Fatalf("Failed ensuring hosts dir in temp dir, error: %s", err)
	}
	err = os.Mkdir(filepath.Join(keysDir, "users"), 0o700)
	if err != nil {
		t.Fatalf("Failed ensuring users dir in temp dir, error: %s", err)
	}

	for _, keyFile := range keyFiles {
		srcPath := filepath.Join(certsDir, keyFile)
		input, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("Error reading file %v, error: %s", srcPath, err)
		}
		err = os.WriteFile(filepath.Join(keysDir, keyFile), input, 0o600)
		if err != nil {
			t.Fatalf("Failed copying key file %s to temp test dir, error: %s", keyFile, err)
		}
	}
}

func createHibaKeysGen(t *testing.T, hibaCa, hibaGen, keysDir string) {
	t.Helper()
	caCmd := exec.Command(
		hibaCa,
		"-c",
		"-d", keysDir, // output to the temp dir
		"--",           // pass the rest to ssh-keygen
		"-q", "-N", "", // quiet, empty passphrase
	)
	err := caCmd.Run()
	if err != nil {
		t.Fatalf("Failed generating ca key pair, error: %s", err)
	}

	userKeyCmd := exec.Command(
		hibaCa,
		"-c",
		"-d", keysDir,
		"-u", "-I", userKey,
		"--",
		"-q", "-N", "",
	)
	err = userKeyCmd.Run()
	if err != nil {
		t.Fatalf("Failed generating user key pair, error: %s", err)
	}

	dutKeyCmd := exec.Command(
		hibaCa,
		"-c",
		"-d", keysDir,
		"-h", "-I", dutKey,
		"--",
		"-q", "-N", "",
	)
	err = dutKeyCmd.Run()
	if err != nil {
		t.Fatalf("Failed generating dut key pair, error: %s", err)
	}

	prodIdentityCmd := exec.Command(
		hibaGen,
		"-i",
		"-f", filepath.Join(keysDir, "policy", "identities", "prod"),
		"domain", "example.com",
	)
	err = prodIdentityCmd.Run()
	if err != nil {
		t.Fatalf("Failed creating prod identity, error: %s", err)
	}

	shellGrantCmd := exec.Command(
		hibaGen,
		"-f", filepath.Join(keysDir, "policy", "grants", "shell"),
		"domain", "example.com",
	)
	err = shellGrantCmd.Run()
	if err != nil {
		t.Fatalf("Failed creating shell grant, error: %s", err)
	}

	grantShellToUserCmd := exec.Command(
		hibaCa,
		"-d", keysDir,
		"-p",
		"-I", userKey,
		"-H", "shell",
	)
	err = grantShellToUserCmd.Run()
	if err != nil {
		t.Fatalf("Failed granting shell grant to testuser, error: %s", err)
	}

	createHostCertCmd := exec.Command(
		hibaCa,
		"-d", keysDir,
		"-s",
		"-h",
		"-I", dutKey,
		"-H", "prod",
		"-V", "+52w",
	)
	err = createHostCertCmd.Run()
	if err != nil {
		t.Fatalf("Failed creating host certificate, error: %s", err)
	}

	createUserCertCmd := exec.Command(
		hibaCa,
		"-d", keysDir,
		"-s",
		"-u",
		"-I", userKey,
		"-H", "shell",
	)
	err = createUserCertCmd.Run()
	if err != nil {
		t.Fatalf("Failed creating user certificate, error: %s", err)
	}
}

// CreateHibaKeys creates/copies hiba granted keys/certificates in the specified directory.
// If hiba tool is not installed on the testbed, ensure following files (generated after executing steps
// from https://github.com/google/hiba/blob/main/CA.md) are present in certsDir :
// ca, ca.pub, hosts/dut, hosts/dut.pub, hosts/dut-cert.pub,
// users/testuser, users/testuser.pub, users/testuser-cert.pub
func CreateHibaKeys(t *testing.T, _ *ondatra.DUTDevice, certsDir, keysDir string) {
	t.Helper()
	hibaCa, _ := exec.LookPath("hiba-ca.sh")
	hibaGen, _ := exec.LookPath("hiba-gen")
	if hibaCa == "" || hibaGen == "" {
		t.Logf("hiba-ca and/or hiba-gen not found on path, will try to use certs in %q if present.", certsDir)
		createHibaKeysCopy(t, certsDir, keysDir)
	} else {
		createHibaKeysGen(t, hibaCa, hibaGen, keysDir)
	}
}

// SSHWithPassword dials ssh with password based authentication to be used in credentialz tests.
func SSHWithPassword(ctx context.Context, dut *ondatra.DUTDevice, username, password string) (binding.SSHClient, error) {
	return dut.RawAPIs().BindingDUT().DialSSH(ctx, binding.PasswordAuth{User: username, Password: password})
}

// DialSSHWithPasswordRetry retries SSH password authentication until it succeeds,
// timeout elapses, or ctx is cancelled. When attemptTimeout > 0, each individual
// dial attempt is bounded by attemptTimeout so a stalled handshake does not
// consume the entire retry budget. The caller must close the returned SSHClient.
func DialSSHWithPasswordRetry(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, username, password string, timeout, attemptTimeout, retryInterval time.Duration) (binding.SSHClient, error) {
	t.Helper()
	dialCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if retryInterval <= 0 {
		retryInterval = time.Millisecond
	}

	var lastErr error
	for {
		if err := dialCtx.Err(); err != nil {
			if lastErr == nil || errors.Is(lastErr, err) {
				return nil, fmt.Errorf("dialing ssh with password for user %q: %w", username, err)
			}
			return nil, fmt.Errorf("dialing ssh with password for user %q: %w (last attempt: %w)", username, err, lastErr)
		}

		attemptCtx := dialCtx
		var attemptCancel context.CancelFunc
		if attemptTimeout > 0 {
			attemptCtx, attemptCancel = context.WithTimeout(dialCtx, attemptTimeout)
		}
		client, err := SSHWithPassword(attemptCtx, dut, username, password)
		if attemptCancel != nil {
			attemptCancel()
		}
		if err == nil {
			return client, nil
		}
		lastErr = err
		if ctxErr := dialCtx.Err(); ctxErr != nil {
			if errors.Is(lastErr, ctxErr) {
				return nil, fmt.Errorf("dialing ssh with password for user %q: %w", username, lastErr)
			}
			return nil, fmt.Errorf("dialing ssh with password for user %q: %w (last attempt: %w)", username, ctxErr, lastErr)
		}

		t.Logf("SSH password login for user %q failed, retrying in %v: %v", username, retryInterval, err)
		timer := time.NewTimer(retryInterval)
		select {
		case <-dialCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			ctxErr := dialCtx.Err()
			if errors.Is(lastErr, ctxErr) {
				return nil, fmt.Errorf("dialing ssh with password for user %q: %w", username, lastErr)
			}
			return nil, fmt.Errorf("dialing ssh with password for user %q: %w (last attempt: %w)", username, ctxErr, lastErr)
		case <-timer.C:
		}
	}
}

// WaitForSSHPasswordDisallowed retries SSH password authentication until it is
// explicitly rejected by the DUT (validated by ValidateDisallowedPasswordAuthError),
// timeout elapses, or ctx is cancelled. Transient transport errors while sshd
// reloads (e.g. connection refused, reset, EOF, or per-attempt timeout) are
// retried until an explicit SSH auth rejection is received or timeout elapses.
func WaitForSSHPasswordDisallowed(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, username, password string, timeout, attemptTimeout, retryInterval time.Duration) error {
	t.Helper()
	waitCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if retryInterval <= 0 {
		retryInterval = time.Millisecond
	}

	var lastErr error
	for {
		if err := waitCtx.Err(); err != nil {
			if lastErr != nil && !errors.Is(lastErr, err) {
				return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w (last attempt: %w)", username, err, lastErr)
			}
			return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w", username, err)
		}
		attemptCtx := waitCtx
		var attemptCancel context.CancelFunc
		if attemptTimeout > 0 {
			attemptCtx, attemptCancel = context.WithTimeout(waitCtx, attemptTimeout)
		}
		conn, err := SSHWithPassword(attemptCtx, dut, username, password)
		if attemptCancel != nil {
			attemptCancel()
		}
		if err != nil {
			rejectErr := ValidateDisallowedPasswordAuthError(err)
			if rejectErr == nil {
				t.Logf("SSH password authentication disallowed as expected: %v", err)
				return nil
			}
			retryable := errors.Is(rejectErr, errPasswordAuthStillOffered) || isTransientSSHTransportError(err)
			if !retryable || (errors.Is(err, context.Canceled) && waitCtx.Err() != nil) {
				return fmt.Errorf("checking disallowed ssh password auth for %q: %w", username, rejectErr)
			}
			lastErr = rejectErr
			if waitErr := waitCtx.Err(); waitErr != nil {
				if errors.Is(lastErr, waitErr) {
					return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w", username, lastErr)
				}
				return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w (last attempt: %w)", username, waitErr, lastErr)
			}
			t.Logf("SSH password check for %q not yet disallowed (sshd may be reloading), retrying in %v: %v", username, retryInterval, rejectErr)
		} else {
			_ = conn.Close()
			lastErr = errors.New("ssh password authentication unexpectedly succeeded")
			t.Logf("SSH password authentication unexpectedly succeeded for %q, retrying in %v...", username, retryInterval)
		}

		timer := time.NewTimer(retryInterval)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			waitErr := waitCtx.Err()
			if lastErr != nil && !errors.Is(lastErr, waitErr) {
				return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w (last attempt: %w)", username, waitErr, lastErr)
			}
			return fmt.Errorf("waiting for ssh password login to be disallowed for user %q: %w", username, waitErr)
		case <-timer.C:
		}
	}
}

// DialSSHWithCertificateRetry retries SSH certificate authentication until it
// succeeds, timeout elapses, or ctx is cancelled. The caller must close the
// returned SSHClient.
func DialSSHWithCertificateRetry(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, username, dir string, timeout, attemptTimeout, retryInterval time.Duration) (binding.SSHClient, error) {
	t.Helper()
	dialCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		dialCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if retryInterval <= 0 {
		retryInterval = time.Millisecond
	}

	var lastErr error
	for {
		if err := dialCtx.Err(); err != nil {
			if lastErr == nil || errors.Is(lastErr, err) {
				return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w", username, err)
			}
			return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w (last attempt: %w)", username, err, lastErr)
		}
		attemptCtx := dialCtx
		var attemptCancel context.CancelFunc
		if attemptTimeout > 0 {
			attemptCtx, attemptCancel = context.WithTimeout(dialCtx, attemptTimeout)
		}
		client, err := SSHWithCertificate(attemptCtx, t, dut, username, dir)
		if attemptCancel != nil {
			attemptCancel()
		}
		if err == nil {
			return client, nil
		}
		lastErr = err
		if ctxErr := dialCtx.Err(); ctxErr != nil {
			if errors.Is(lastErr, ctxErr) {
				return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w", username, lastErr)
			}
			return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w (last attempt: %w)", username, ctxErr, lastErr)
		}
		t.Logf("SSH certificate login for user %q failed, retrying in %v: %v", username, retryInterval, err)
		timer := time.NewTimer(retryInterval)
		select {
		case <-dialCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			ctxErr := dialCtx.Err()
			if errors.Is(lastErr, ctxErr) {
				return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w", username, lastErr)
			}
			return nil, fmt.Errorf("dialing ssh with certificate for user %q: %w (last attempt: %w)", username, ctxErr, lastErr)
		case <-timer.C:
		}
	}
}

// JuniperSSHAuthBaseline holds the pre-test Juniper system authentication-order
// statement captured prior to mutating it.
type JuniperSSHAuthBaseline struct {
	Captured  bool
	AuthOrder string
}

func extractGNMIGetOutput(resp *gpb.GetResponse) string {
	var sb strings.Builder
	for _, n := range resp.GetNotification() {
		for _, u := range n.GetUpdate() {
			v := u.GetVal()
			switch {
			case v.GetAsciiVal() != "":
				sb.WriteString(v.GetAsciiVal())
				sb.WriteByte('\n')
			case v.GetStringVal() != "":
				sb.WriteString(v.GetStringVal())
				sb.WriteByte('\n')
			case len(v.GetBytesVal()) > 0:
				sb.Write(v.GetBytesVal())
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func isCLIErrorOutput(output string) bool {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.ToLower(strings.TrimSpace(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "% no such configuration item") {
			continue
		}
		if strings.HasPrefix(line, "error:") ||
			strings.HasPrefix(line, "syntax error") ||
			strings.HasPrefix(line, "unknown command") ||
			strings.HasPrefix(line, "permission denied") ||
			strings.HasPrefix(line, "% ") {
			return true
		}
	}
	return false
}

func tryShowCLI(t testing.TB, dut *ondatra.DUTDevice, cmd string) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(testContext(t)), credzRotateAttemptTimeout)
	defer cancel()
	getReq := &gpb.GetRequest{
		Path: []*gpb.Path{
			{
				Origin: "cli",
				Elem:   []*gpb.PathElem{{Name: cmd}},
			},
		},
		Encoding: gpb.Encoding_ASCII,
		Type:     gpb.GetRequest_ALL,
	}
	var gnmiEmptyOK bool
	if gnmiClient, err := dut.RawAPIs().BindingDUT().DialGNMI(ctx); err == nil {
		if resp, err := gnmiClient.Get(ctx, getReq); err == nil {
			out := extractGNMIGetOutput(resp)
			if strings.TrimSpace(out) != "" {
				if isCLIErrorOutput(out) {
					t.Logf("gNMI CLI Get(%q) returned CLI error output; rejecting baseline capture", cmd)
				} else {
					return out, true
				}
			} else {
				gnmiEmptyOK = true
			}
		}
	}
	if cliClient, err := dut.RawAPIs().BindingDUT().DialCLI(ctx); err == nil {
		if res, err := cliClient.RunCommand(ctx, cmd); err == nil {
			out := res.Output()
			if isCLIErrorOutput(out) {
				t.Logf("CLI RunCommand(%q) returned CLI error output; rejecting baseline capture", cmd)
				return "", false
			}
			return out, true
		}
	}
	if gnmiEmptyOK {
		return "", true
	}
	return "", false
}

func parseJuniperAuthOrder(output string) string {
	lines := strings.Split(output, "\n")
	var collecting bool
	var tokens []string
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if !collecting {
			if !strings.HasPrefix(line, "authentication-order") {
				continue
			}
			collecting = true
		}
		tokens = append(tokens, line)
		if strings.HasSuffix(line, ";") {
			joined := strings.Join(tokens, " ")
			return strings.Join(strings.Fields(joined), " ")
		}
	}
	return ""
}

// CaptureJuniperSSHAuthBaseline captures the pre-test Juniper
// authentication-order statement before test mutations.
func CaptureJuniperSSHAuthBaseline(t testing.TB, dut *ondatra.DUTDevice) JuniperSSHAuthBaseline {
	t.Helper()
	out, ok := tryShowCLI(t, dut, "show configuration system authentication-order")
	if !ok {
		return JuniperSSHAuthBaseline{}
	}
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "inactive: authentication-order") || strings.HasPrefix(line, "set system authentication-order") {
			t.Logf("Unparseable Juniper authentication-order output (%q); marking baseline uncaptured", line)
			return JuniperSSHAuthBaseline{}
		}
	}
	return JuniperSSHAuthBaseline{
		Captured:  true,
		AuthOrder: parseJuniperAuthOrder(out),
	}
}

// BuildJuniperSSHAuthRestoreConfig returns a Junos CLI snippet that restores
// the captured pre-test authentication-order statement using replace: (so a
// merged password entry is not left appended in the leaf-list), or deletes it
// if it was unset prior to the test. If the baseline could not be captured, it
// returns an empty string so pre-existing configuration is never blindly deleted.
func BuildJuniperSSHAuthRestoreConfig(b JuniperSSHAuthBaseline) string {
	if !b.Captured {
		return ""
	}
	authStmt := "delete: authentication-order;"
	if b.AuthOrder != "" {
		authStmt = "replace: " + b.AuthOrder
	}
	return fmt.Sprintf("system {\n\t%s\n}\n", authStmt)
}

func parseAristaSSHAuthTypes(authProtocolLine string) []credentialzpb.AuthenticationType {
	fields := strings.Fields(authProtocolLine)
	if len(fields) < 3 || fields[0] != "authentication" || fields[1] != "protocol" {
		return nil
	}
	var out []credentialzpb.AuthenticationType
	for _, tok := range fields[2:] {
		switch tok {
		case "password":
			out = append(out, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD)
		case "public-key":
			out = append(out, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY)
		case "keyboard-interactive":
			out = append(out, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_KBDINTERACTIVE)
		}
	}
	return out
}

// parseAttemptedSSHAuthMethods extracts the bracketed method list from Go
// x/crypto/ssh's "attempted methods [...]" authentication failure string.
// Parsing only the bracketed list prevents outer binding wrapper prefixes such
// as "failed to dial SSH with password: " from falsely matching "password".
func parseAttemptedSSHAuthMethods(err error) ([]string, bool) {
	if err == nil {
		return nil, false
	}
	lower := strings.ToLower(err.Error())
	const marker = "attempted methods ["
	idx := strings.Index(lower, marker)
	if idx < 0 {
		return nil, false
	}
	rest := lower[idx+len(marker):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return nil, false
	}
	inner := rest[:end]
	methods := strings.FieldsFunc(inner, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ','
	})
	return methods, true
}

func sshMethodsOfferPassword(methods []string) bool {
	return slices.Contains(methods, "password") || slices.Contains(methods, "keyboard-interactive")
}

// SSHAuthTypesBaseline captures the pre-test SSH authentication types policy
// so cleanup restores the exact pre-test posture without unconditionally
// enabling password or keyboard-interactive login on hardened devices.
type SSHAuthTypesBaseline struct {
	Captured           bool
	Err                error
	AuthTypes          []credentialzpb.AuthenticationType
	AristaRestoreUnset bool
}

var probeKbdInteractiveFn = func(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, probeUser string) bool {
	target := resolveSSHTarget(t, dut, "")
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := dialTCPContextFn(probeCtx, "tcp", target)
	if err != nil {
		return false
	}
	defer conn.Close()
	if deadline, ok := probeCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(probeCtx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stop()
	var offered bool
	cfg := &ssh.ClientConfig{
		User: probeUser,
		Auth: []ssh.AuthMethod{
			ssh.KeyboardInteractive(func(_, _ string, _ []string, _ []bool) ([]string, error) {
				offered = true
				return nil, errors.New("keyboard-interactive probe aborted")
			}),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}
	sshConn, _, _, hsErr := ssh.NewClientConn(conn, target, cfg)
	if sshConn != nil {
		_ = sshConn.Close()
	}
	if offered {
		return true
	}
	methods, ok := parseAttemptedSSHAuthMethods(hsErr)
	return ok && slices.Contains(methods, "keyboard-interactive")
}

func appendKbdInteractiveIfOffered(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, probeUser string, authTypes []credentialzpb.AuthenticationType) []credentialzpb.AuthenticationType {
	if slices.Contains(authTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_KBDINTERACTIVE) {
		return authTypes
	}
	if probeKbdInteractiveFn(ctx, t, dut, probeUser) {
		t.Logf("Pre-test SSH probe detected keyboard-interactive offered; preserving KBDINTERACTIVE in baseline")
		return append(authTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_KBDINTERACTIVE)
	}
	return authTypes
}

func authTypesFromSSHMethods(methods []string) []credentialzpb.AuthenticationType {
	var authTypes []credentialzpb.AuthenticationType
	if slices.Contains(methods, "password") {
		authTypes = append(authTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD)
	}
	authTypes = append(authTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY)
	if slices.Contains(methods, "keyboard-interactive") {
		authTypes = append(authTypes, credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_KBDINTERACTIVE)
	}
	return authTypes
}

// CaptureSSHAuthTypesBaseline captures the pre-test SSH authentication policy
// on dut. On Arista it reads running-config directly; on other vendors it
// probes whether password authentication is offered before the test mutates
// policy (retrying briefly on transient transport errors), restoring only the
// exact advertised method subset. If the baseline cannot be determined,
// Captured is false and Err is populated so callers refuse to mutate.
func CaptureSSHAuthTypesBaseline(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, probeUser, probePassword string) SSHAuthTypesBaseline {
	t.Helper()
	if dut.Vendor() == ondatra.ARISTA {
		line := CaptureAristaSSHAuthProtocol(t, dut)
		if line == "" {
			return SSHAuthTypesBaseline{Captured: true, AristaRestoreUnset: true}
		}
		if parsed := parseAristaSSHAuthTypes(line); len(parsed) > 0 {
			return SSHAuthTypesBaseline{Captured: true, AuthTypes: parsed}
		}
		return SSHAuthTypesBaseline{
			Captured: false,
			Err:      fmt.Errorf("failed parsing Arista SSH authentication protocol line %q", line),
		}
	}

	var lastErr error
	for attempt := 1; attempt <= baselineProbeMaxAttempts; attempt++ {
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		conn, err := SSHWithPassword(probeCtx, dut, probeUser, probePassword)
		cancel()
		if err == nil {
			_ = conn.Close()
			authTypes := appendKbdInteractiveIfOffered(ctx, t, dut, probeUser, []credentialzpb.AuthenticationType{
				credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PASSWORD,
				credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY,
			})
			t.Logf("Pre-test SSH password probe succeeded for %q; baseline auth types = %v", probeUser, authTypes)
			return SSHAuthTypesBaseline{
				Captured:  true,
				AuthTypes: authTypes,
			}
		}
		lastErr = err
		// Inspect ONLY the SSH server's advertised "attempted methods [...]" list
		// so outer wrapper text (e.g. "failed to dial SSH with password: ") never
		// misclassifies a hardened PUBKEY-only DUT as password-enabled.
		if methods, ok := parseAttemptedSSHAuthMethods(err); ok {
			if sshMethodsOfferPassword(methods) {
				authTypes := appendKbdInteractiveIfOffered(ctx, t, dut, probeUser, authTypesFromSSHMethods(methods))
				t.Logf("Pre-test SSH password probe saw server advertise methods %v; baseline auth types = %v", methods, authTypes)
				return SSHAuthTypesBaseline{Captured: true, AuthTypes: authTypes}
			}
			authTypes := appendKbdInteractiveIfOffered(ctx, t, dut, probeUser, []credentialzpb.AuthenticationType{
				credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY,
			})
			t.Logf("Pre-test SSH password probe saw non-password methods %v; baseline auth types = %v", methods, authTypes)
			return SSHAuthTypesBaseline{
				Captured:  true,
				AuthTypes: authTypes,
			}
		}
		if !isTransientSSHTransportError(err) || ctx.Err() != nil || attempt == baselineProbeMaxAttempts {
			break
		}
		t.Logf("Pre-test SSH baseline probe hit transient transport error (attempt %d/%d), retrying in %v: %v", attempt, baselineProbeMaxAttempts, baselineProbeRetryInterval, err)
		sleepFn(baselineProbeRetryInterval)
	}
	return SSHAuthTypesBaseline{
		Captured: false,
		Err:      fmt.Errorf("could not determine pre-test SSH authentication methods: %w", lastErr),
	}
}

// RestoreSSHAuthTypesBaseline restores the captured pre-test SSH
// authentication types baseline on dut, reporting any failure non-fatally via
// t.Errorf so it is safe to invoke from t.Cleanup.
func RestoreSSHAuthTypesBaseline(t *testing.T, dut *ondatra.DUTDevice, baseline SSHAuthTypesBaseline) {
	t.Helper()
	if !baseline.Captured {
		t.Errorf("Refusing to restore uncaptured SSH authentication types baseline: %v", baseline.Err)
		return
	}
	if baseline.AristaRestoreUnset && dut.Vendor() == ondatra.ARISTA {
		if err := GNMICLIConfigWithRetryErr(t, dut, "management ssh\n   no authentication protocol\n"); err != nil {
			t.Errorf("Failed restoring Arista unset SSH authentication protocol baseline: %v", err)
		}
		return
	}
	authTypes := baseline.AuthTypes
	if len(authTypes) == 0 {
		authTypes = []credentialzpb.AuthenticationType{credentialzpb.AuthenticationType_AUTHENTICATION_TYPE_PUBKEY}
	}
	if err := rotateAuthenticationTypesErr(t, dut, authTypes); err != nil {
		t.Errorf("Failed restoring SSH authentication types baseline (%v): %v", authTypes, err)
	}
}

func hostKeyAlgosFor(algo string) []string {
	switch algo {
	case ssh.KeyAlgoED25519:
		return []string{ssh.CertAlgoED25519v01, ssh.KeyAlgoED25519}
	case ssh.KeyAlgoECDSA256:
		return []string{ssh.CertAlgoECDSA256v01, ssh.KeyAlgoECDSA256}
	case ssh.KeyAlgoECDSA384:
		return []string{ssh.CertAlgoECDSA384v01, ssh.KeyAlgoECDSA384}
	case ssh.KeyAlgoECDSA521:
		return []string{ssh.CertAlgoECDSA521v01, ssh.KeyAlgoECDSA521}
	case ssh.KeyAlgoRSA:
		return []string{ssh.CertAlgoRSASHA512v01, ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSAv01, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	default:
		return nil
	}
}

func resolveSSHTarget(t testing.TB, dut *ondatra.DUTDevice, fqdn string) string {
	t.Helper()
	var serviceDUT interface {
		Service(string) (*tpb.Service, error)
	}
	if err := binding.DUTAs(dut.RawAPIs().BindingDUT(), &serviceDUT); err == nil {
		if svc, svcErr := serviceDUT.Service("ssh"); svcErr == nil && svc.GetOutsideIp() != "" && svc.GetOutside() != 0 {
			return net.JoinHostPort(svc.GetOutsideIp(), strconv.FormatUint(uint64(svc.GetOutside()), 10))
		}
	}
	host := dut.Name()
	portStr := strconv.Itoa(defaultSSHPort)
	if _, err := resolveTCPAddrFn("tcp", net.JoinHostPort(host, portStr)); err == nil {
		return net.JoinHostPort(host, portStr)
	}
	if fqdn != "" && !strings.HasSuffix(host, "."+fqdn) {
		return net.JoinHostPort(host+"."+fqdn, portStr)
	}
	return net.JoinHostPort(host, portStr)
}

// ProbeSSHHostKeyDirect performs an SSH handshake to target (stopping in the
// HostKeyCallback before user authentication) and returns the ssh.PublicKey
// (or *ssh.Certificate) presented by the SSH server. No user credentials or
// password authentication are used.
func ProbeSSHHostKeyDirect(ctx context.Context, target, algo string) (ssh.PublicKey, error) {
	conn, err := dialTCPContextFn(ctx, "tcp", target)
	if err != nil {
		return nil, fmt.Errorf("dialing ssh tcp target %q: %w", target, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stop()

	var captured ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User:              "hostcert-probe",
		HostKeyAlgorithms: hostKeyAlgosFor(algo),
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			captured = key
			return errHostKeyCaptured
		},
	}
	sshConn, _, _, hsErr := ssh.NewClientConn(conn, target, cfg)
	if sshConn != nil {
		_ = sshConn.Close()
	}
	if captured != nil {
		return captured, nil
	}
	return nil, fmt.Errorf("ssh handshake with %q did not present a host key: %w", target, hsErr)
}

// HostKeyProber probes a DUT's presented SSH host key or certificate without
// using SSH password authentication. It prefers direct TCP SSH handshakes and
// lazily initializes at most one ephemeral SSH-key binding probe session scoped
// to ownerT when direct TCP is unreachable, preventing parent/subtest user
// cleanup collisions on proxied testbeds.
type HostKeyProber struct {
	ownerT            *testing.T
	dut               *ondatra.DUTDevice
	target            string
	directUnreachable bool
	bindingDir        string
	userCreated       bool
}

// NewHostKeyProber creates a HostKeyProber scoped to ownerT (typically the
// top-level Test function) so any lazy binding SSH-key probe setup and cleanup
// runs at most once for the test lifetime.
func NewHostKeyProber(ownerT *testing.T, dut *ondatra.DUTDevice, fqdn string) *HostKeyProber {
	ownerT.Helper()
	return &HostKeyProber{
		ownerT: ownerT,
		dut:    dut,
		target: resolveSSHTarget(ownerT, dut, fqdn),
	}
}

func (p *HostKeyProber) ensureBindingProbeDir() (string, error) {
	if p.bindingDir != "" {
		return p.bindingDir, nil
	}
	probeDir := p.ownerT.TempDir()
	keyAlgo := "ed25519"
	if p.dut.Vendor() == ondatra.JUNIPER {
		keyAlgo = "rsa"
	}
	if err := createSSHKeyPairAlgoErr(probeDir, userKey, keyAlgo); err != nil {
		return "", err
	}
	if !p.userCreated {
		if err := checkOCUserNotExistsErr(p.ownerT, p.dut, userKey); err != nil {
			return "", err
		}
		p.userCreated = true
		p.ownerT.Cleanup(func() {
			if clearErr := rotateAuthorizedKeyErr(p.ownerT, p.dut, "", userKey, GenerateVersion(), uint64(time.Now().Unix())); clearErr != nil {
				p.ownerT.Logf("Best-effort clearing binding probe authorized key for %q: %v", userKey, clearErr)
			}
			if delErr := deleteOCUserErr(p.ownerT, p.dut, userKey); delErr != nil {
				p.ownerT.Errorf("Failed deleting binding probe user %q in cleanup: %v", userKey, delErr)
			}
		})
	}
	if err := setupOCUserErr(p.ownerT, p.dut, userKey); err != nil {
		return "", err
	}
	if err := rotateAuthorizedKeyErr(p.ownerT, p.dut, probeDir, userKey, GenerateVersion(), uint64(time.Now().Unix())); err != nil {
		return "", fmt.Errorf("rotating binding probe authorized key for %q: %w", userKey, err)
	}
	p.bindingDir = probeDir
	return probeDir, nil
}

func (p *HostKeyProber) bindingProbe(ctx context.Context, t testing.TB) (ssh.PublicKey, error) {
	t.Helper()
	probeDir, err := p.ensureBindingProbeDir()
	if err != nil {
		return nil, err
	}
	return probeSSHHostKeyWithDir(ctx, t, p.dut, probeDir)
}

func probeSSHHostKeyWithDir(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, probeDir string) (ssh.PublicKey, error) {
	t.Helper()
	client, err := sshWithKey(ctx, dut, userKey, probeDir)
	if err != nil {
		return nil, fmt.Errorf("binding DialSSH key probe failed: %w", err)
	}
	defer client.Close()

	rawHK := client.HostKey()
	if len(rawHK) == 0 {
		return nil, errors.New("binding SSHClient.HostKey() returned empty host key")
	}
	pubKey, _, _, _, err := ssh.ParseAuthorizedKey(rawHK)
	if err != nil {
		return nil, fmt.Errorf("parsing binding SSHClient.HostKey(): %w", err)
	}
	return pubKey, nil
}

// ValidatePresentedHostKey verifies the server's presented SSH host key or
// host certificate against wantCert and caPubKey. When presentedKey is an
// *ssh.Certificate, it strictly verifies CertType == ssh.HostCert, non-nil CA
// signature and validity via ssh.CertChecker, underlying public key equality,
// and exact certificate match. When presentedKey is a bare ssh.PublicKey, it
// verifies public key equality and reports certPresented=false.
func ValidatePresentedHostKey(presentedKey ssh.PublicKey, wantCert *ssh.Certificate, caPubKey ssh.PublicKey, principal string) (certPresented bool, err error) {
	if presentedKey == nil {
		return false, errors.New("presented SSH host key is nil")
	}
	if wantCert == nil {
		return false, errors.New("expected SSH host certificate is nil")
	}
	if caPubKey == nil {
		return false, errors.New("expected SSH CA public key is nil")
	}
	if presentedCert, ok := presentedKey.(*ssh.Certificate); ok {
		if presentedCert.CertType != ssh.HostCert {
			return true, fmt.Errorf("presented certificate type = %d, want ssh.HostCert (%d)", presentedCert.CertType, ssh.HostCert)
		}
		checker := &ssh.CertChecker{
			IsHostAuthority: func(auth ssh.PublicKey, _ string) bool {
				return bytes.Equal(auth.Marshal(), caPubKey.Marshal())
			},
		}
		if err := checker.CheckCert(principal, presentedCert); err != nil {
			return true, fmt.Errorf("presented host certificate failed CA verification: %w", err)
		}
		if !bytes.Equal(presentedCert.Key.Marshal(), wantCert.Key.Marshal()) {
			return true, errors.New("presented host certificate underlying public key does not match expected DUT host key")
		}
		if !bytes.Equal(presentedCert.Marshal(), wantCert.Marshal()) {
			return true, errors.New("presented host certificate does not match signed host certificate pushed in setup")
		}
		return true, nil
	}
	if !bytes.Equal(presentedKey.Marshal(), wantCert.Key.Marshal()) {
		return false, fmt.Errorf("presented bare host key (%s) does not match expected DUT host key (%s)", presentedKey.Type(), wantCert.Key.Type())
	}
	return false, nil
}

func capturePreTestHostCertificates(ctx context.Context, t testing.TB, target string, algos []string, bindingProbe func(context.Context) (ssh.PublicKey, error)) (certs [][]byte, probed bool, directFailed bool) {
	t.Helper()
	var algosToTry []string
	seenAlgo := make(map[string]bool)
	for _, a := range append(append([]string(nil), algos...), "") {
		if !seenAlgo[a] {
			seenAlgo[a] = true
			algosToTry = append(algosToTry, a)
		}
	}
	var directErr error
	for _, a := range algosToTry {
		probeCtx, cancel := context.WithTimeout(ctx, directProbeAttemptTimeout)
		key, err := ProbeSSHHostKeyDirect(probeCtx, target, a)
		cancel()
		if err != nil {
			directErr = err
			continue
		}
		probed = true
		if cert, ok := key.(*ssh.Certificate); ok {
			marshaled := ssh.MarshalAuthorizedKey(cert)
			if !slices.ContainsFunc(certs, func(c []byte) bool { return bytes.Equal(c, marshaled) }) {
				t.Logf("Captured pre-test SSH host certificate (%s, key_id=%q) from %q for cleanup restore", cert.Type(), cert.KeyId, target)
				certs = append(certs, marshaled)
			}
			continue
		}
		t.Logf("Pre-test SSH handshake to %q (algo=%q) presented bare host key (%s) without a host certificate", target, a, key.Type())
		directErr = nil
	}
	if !probed && directErr != nil {
		directFailed = true
		if bindingProbe != nil {
			t.Logf("Pre-test direct SSH probe to %q failed (%v); attempting binding SSH key probe to capture pre-test host certificate", target, directErr)
			var bErr error
			for attempt := 1; attempt <= bindingProbeRetryAttempts; attempt++ {
				bCtx, bCancel := context.WithTimeout(ctx, 15*time.Second)
				key, err := bindingProbe(bCtx)
				bCancel()
				if err == nil {
					probed = true
					if cert, ok := key.(*ssh.Certificate); ok {
						t.Logf("Captured pre-test SSH host certificate (%s, key_id=%q) via binding probe for cleanup restore", cert.Type(), cert.KeyId)
						return [][]byte{ssh.MarshalAuthorizedKey(cert)}, true, true
					}
					t.Logf("Pre-test binding SSH probe presented bare host key (%s) without a host certificate", key.Type())
					return nil, true, true
				}
				bErr = err
				if ctx.Err() != nil || attempt == bindingProbeRetryAttempts {
					break
				}
				t.Logf("Pre-test binding SSH host-key probe attempt %d/%d failed (%v), retrying in %v", attempt, bindingProbeRetryAttempts, err, bindingProbeRetryInterval)
				sleepFn(bindingProbeRetryInterval)
			}
			t.Logf("Pre-test binding SSH host-key probe failed (%v); unable to capture baseline host certificate", bErr)
			return nil, false, true
		}
	}
	return certs, probed, directFailed
}

// CapturePreTestHostCertificates probes the DUT's SSH handshake across all
// specified algorithms (plus default) prior to host-certificate rotation so
// multi-algorithm host certificates are preserved and restored together.
func (p *HostKeyProber) CapturePreTestHostCertificates(ctx context.Context, t testing.TB, algos []string) ([][]byte, bool) {
	t.Helper()
	certs, probed, directFailed := capturePreTestHostCertificates(ctx, t, p.target, algos, func(probeCtx context.Context) (ssh.PublicKey, error) {
		return p.bindingProbe(probeCtx, t)
	})
	if directFailed {
		p.directUnreachable = true
	}
	return certs, probed
}

// CapturePreTestHostCertificate probes the DUT's SSH handshake prior to
// host-certificate rotation, recording direct TCP unreachability so subsequent
// WaitForHostCertificate calls immediately reuse the same binding probe session.
func (p *HostKeyProber) CapturePreTestHostCertificate(ctx context.Context, t testing.TB, algo string) ([]byte, bool) {
	t.Helper()
	certs, probed := p.CapturePreTestHostCertificates(ctx, t, []string{algo})
	if len(certs) > 0 {
		return certs[0], probed
	}
	return nil, probed
}

// WaitForHostCertificate polls the DUT's SSH handshake until the rotated host
// certificate is active or timeout elapses, reusing the prober's shared lazy
// binding session when direct TCP is unreachable.
func (p *HostKeyProber) WaitForHostCertificate(ctx context.Context, t testing.TB, algo string, wantCert *ssh.Certificate, caPubKey ssh.PublicKey, timeout, retryInterval time.Duration) error {
	t.Helper()
	err := waitForSSHHostCertificate(ctx, t, p.target, algo, wantCert, caPubKey, timeout, retryInterval, p.directUnreachable, func(probeCtx context.Context) (ssh.PublicKey, error) {
		p.directUnreachable = true
		return p.bindingProbe(probeCtx, t)
	})
	return err
}

// TryCapturePreTestHostCertificate probes the DUT's SSH handshake prior to
// host-certificate rotation (trying direct TCP for algo and default algorithms,
// and falling back to an ephemeral binding SSH-key probe if direct TCP is
// unreachable). It returns the OpenSSH-formatted host certificate bytes if the
// DUT already presents an *ssh.Certificate, along with probed=true whenever at
// least one SSH handshake succeeded (distinguishing confirmed bare-key state
// from an unreachable probe).
func TryCapturePreTestHostCertificate(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, algo, fqdn string) ([]byte, bool) {
	t.Helper()
	return NewHostKeyProber(t, dut, fqdn).CapturePreTestHostCertificate(ctx, t, algo)
}

// WaitForSSHHostCertificate initiates an SSH handshake to dut (without SSH
// password authentication), polls until the rotated host certificate is active
// or timeout elapses, and validates the presented host certificate against
// wantCert and caPubKey. It returns an error instead of failing the test
// directly so assertions remain in the calling Test function.
func WaitForSSHHostCertificate(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, algo, fqdn string, wantCert *ssh.Certificate, caPubKey ssh.PublicKey, timeout, retryInterval time.Duration) error {
	t.Helper()
	return NewHostKeyProber(t, dut, fqdn).WaitForHostCertificate(ctx, t, algo, wantCert, caPubKey, timeout, retryInterval)
}

func waitForSSHHostCertificate(
	ctx context.Context,
	t testing.TB,
	target, algo string,
	wantCert *ssh.Certificate,
	caPubKey ssh.PublicKey,
	timeout, retryInterval time.Duration,
	startWithBinding bool,
	bindingProbe func(context.Context) (ssh.PublicKey, error),
) error {
	t.Helper()
	waitCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		waitCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if retryInterval <= 0 {
		retryInterval = time.Second
	}

	var (
		lastKey           ssh.PublicKey
		lastErr           error
		directEver        bool
		directConsecFails int
		bindingEnabled    = startWithBinding && bindingProbe != nil
	)
	for {
		if ctxErr := waitCtx.Err(); ctxErr != nil {
			if lastKey != nil {
				if _, valErr := ValidatePresentedHostKey(lastKey, wantCert, caPubKey, hostCertPrincipal); valErr == nil {
					return fmt.Errorf("ssh handshake to %q presented only bare host key (%s) and did not present signed host certificate (%s) within %v", target, lastKey.Type(), wantCert.Type(), timeout)
				}
				return fmt.Errorf("ssh host certificate verification failed for %q within %v: %w", target, timeout, lastErr)
			}
			if lastErr != nil && !errors.Is(lastErr, ctxErr) {
				return fmt.Errorf("verifying ssh host certificate over ssh handshake to %q within %v: %w (last attempt: %w)", target, timeout, ctxErr, lastErr)
			}
			return fmt.Errorf("verifying ssh host certificate over ssh handshake to %q within %v: %w", target, timeout, ctxErr)
		}

		var (
			presented ssh.PublicKey
			err       error
		)
		if !bindingEnabled {
			attemptCtx, cancel := context.WithTimeout(waitCtx, directProbeAttemptTimeout)
			presented, err = ProbeSSHHostKeyDirect(attemptCtx, target, algo)
			cancel()
			if err == nil {
				directEver = true
				directConsecFails = 0
			} else if !directEver && bindingProbe != nil {
				directConsecFails++
				if directConsecFails >= directProbeFailThreshold {
					// Direct TCP may be unreachable when the test runner reaches
					// the DUT through a binding SSH proxy; switch after repeated failures
					// so a single transient sshd reload refusal does not trigger fallback.
					t.Logf("Direct SSH handshake to %q failed %d consecutive times (%v); switching to Ondatra binding DialSSH key probe (no password auth)", target, directConsecFails, err)
					bindingEnabled = true
				}
			}
		}
		if bindingEnabled {
			bCtx, bCancel := context.WithTimeout(waitCtx, 15*time.Second)
			presented, err = bindingProbe(bCtx)
			bCancel()
		}

		if err == nil {
			lastKey = presented
			certPresented, valErr := ValidatePresentedHostKey(presented, wantCert, caPubKey, hostCertPrincipal)
			if valErr == nil && certPresented {
				t.Logf("Verified CA-signed SSH host certificate presented during SSH handshake to %q (type=%s)", target, presented.Type())
				return nil
			}
			lastErr = valErr
			if valErr == nil {
				t.Logf("SSH handshake to %q presented matching bare host key (%s); waiting for host certificate reload...", target, presented.Type())
			} else {
				t.Logf("SSH handshake to %q presented key not yet matching rotated certificate: %v", target, valErr)
			}
		} else {
			lastErr = err
			t.Logf("SSH host-key probe failed, retrying in %v: %v", retryInterval, err)
		}

		timer := time.NewTimer(retryInterval)
		select {
		case <-waitCtx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if lastKey != nil {
				if _, valErr := ValidatePresentedHostKey(lastKey, wantCert, caPubKey, hostCertPrincipal); valErr == nil {
					return fmt.Errorf("ssh handshake to %q presented only bare host key (%s) and did not present signed host certificate (%s) within %v", target, lastKey.Type(), wantCert.Type(), timeout)
				}
				return fmt.Errorf("ssh host certificate verification failed for %q within %v: %w", target, timeout, lastErr)
			}
			return fmt.Errorf("verifying ssh host certificate over ssh handshake to %q within %v: %w", target, timeout, lastErr)
		case <-timer.C:
		}
	}
}

// GNMICLIConfigWithRetryErr pushes CLI configuration via gNMI Set with bounded
// retry on codes.Unavailable, returning an error so t.Cleanup callbacks can
// report failures non-fatally.
func GNMICLIConfigWithRetryErr(t testing.TB, dut *ondatra.DUTDevice, config string) error {
	t.Helper()
	baseCtx := context.WithoutCancel(testContext(t))
	gnmiClient, err := dut.RawAPIs().BindingDUT().DialGNMI(baseCtx)
	if err != nil {
		return fmt.Errorf("dialing gNMI for CLI config: %w", err)
	}
	req, err := helpers.BuildCliConfigRequest(config)
	if err != nil {
		return fmt.Errorf("building gNMI SetRequest: %w", err)
	}
	t.Log("gnmiClient Set CLI config")
	return retryOnUnavailableErr(t, "gnmiClient.Set CLI config", func() error {
		ctx, cancel := context.WithTimeout(baseCtx, credzRotateAttemptTimeout)
		defer cancel()
		_, err := gnmiClient.Set(ctx, req)
		return err
	})
}

// GNMICLIConfigWithRetry pushes CLI configuration via gNMI Set with bounded retry
// on codes.Unavailable. Each attempt detaches from t.Context() cancellation so
// it is safe to call inside t.Cleanup.
func GNMICLIConfigWithRetry(t testing.TB, dut *ondatra.DUTDevice, config string) {
	t.Helper()
	if err := GNMICLIConfigWithRetryErr(t, dut, config); err != nil {
		t.Fatal(err)
	}
}

func parseAristaSSHAuthProtocol(output string) string {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "authentication" && fields[1] == "protocol" {
			return strings.Join(fields, " ")
		}
	}
	return ""
}

// CaptureAristaSSHAuthProtocol captures the configured "authentication protocol ..."
// line under "management ssh" from Arista running-config, or returns "" if unset.
func CaptureAristaSSHAuthProtocol(t testing.TB, dut *ondatra.DUTDevice) string {
	t.Helper()
	resp := helpers.ExecuteShowCLI(t, dut, "show running-config section management ssh")
	return parseAristaSSHAuthProtocol(extractGNMIGetOutput(resp))
}

func isSSHAuthFailureError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "ssh: unable to authenticate")
}

// ValidatePasswordAuthRejectionError validates using a strict allowlist that a
// negative SSH password authentication attempt failed because the SSH server
// offered password/keyboard-interactive authentication and rejected the
// credentials, rather than disabled password auth, transport/DNS/KEX failures,
// or context timeout/cancellation.
func ValidatePasswordAuthRejectionError(err error) error {
	if err == nil {
		return errors.New("ssh password authentication unexpectedly succeeded")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("ssh password authentication ended due to context error instead of rejecting credentials: %w", err)
	}
	if isTransientSSHTransportError(err) {
		return fmt.Errorf("ssh password authentication ended due to transport error instead of rejecting credentials: %w", err)
	}
	if !isSSHAuthFailureError(err) {
		return fmt.Errorf("ssh password authentication failed with non-authentication error instead of rejecting credentials: %w", err)
	}
	methods, ok := parseAttemptedSSHAuthMethods(err)
	if !ok {
		return fmt.Errorf("ssh authentication error did not report attempted methods: %w", err)
	}
	if !sshMethodsOfferPassword(methods) {
		return fmt.Errorf("ssh password authentication appears disabled on server (attempted methods %v): %w", methods, err)
	}
	return nil
}

func isTransientSSHTransportError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, substr := range []string{
		"connection refused",
		"connection reset by peer",
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"no route to host",
		"network is unreachable",
		"dial tcp ",
		"read tcp ",
		"write tcp ",
		"unexpected eof",
		"connection closed",
		"closed by remote host",
	} {
		if strings.Contains(msg, substr) {
			return true
		}
	}
	return strings.HasSuffix(msg, ": eof") || msg == "eof"
}

// ValidateDisallowedPasswordAuthError validates using a strict allowlist that
// an SSH password login attempt failed specifically because password and
// keyboard-interactive authentication are disallowed by the server (e.g.
// "ssh: unable to authenticate, attempted methods [none]"), rejecting arbitrary
// non-auth errors, transport failures, and servers still offering password auth.
func ValidateDisallowedPasswordAuthError(err error) error {
	if err == nil {
		return errors.New("ssh password authentication unexpectedly succeeded")
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("ssh password authentication ended due to context error instead of rejecting login: %w", err)
	}
	if isTransientSSHTransportError(err) {
		return fmt.Errorf("ssh password authentication ended due to transport error instead of rejecting login: %w", err)
	}
	if !isSSHAuthFailureError(err) {
		return fmt.Errorf("ssh password authentication failed with non-authentication error instead of disallowing password login: %w", err)
	}
	methods, ok := parseAttemptedSSHAuthMethods(err)
	if !ok {
		return fmt.Errorf("ssh authentication error did not report attempted methods: %w", err)
	}
	if sshMethodsOfferPassword(methods) {
		return fmt.Errorf("%w (attempted methods %v): %w", errPasswordAuthStillOffered, methods, err)
	}
	return nil
}

// CommandServiceCommand returns the normalized full command string from a
// CommandService accounting record by combining cmd and cmd_args.
func CommandServiceCommand(cmdSvc *acctzpb.CommandService) string {
	if cmdSvc == nil {
		return ""
	}
	parts := strings.Fields(cmdSvc.GetCmd())
	for _, arg := range cmdSvc.GetCmdArgs() {
		parts = append(parts, strings.Fields(arg)...)
	}
	return strings.Join(parts, " ")
}

// MatchAcctzSSHUserRecord strictly checks whether an Acctz RecordResponse
// accounts the expected SSH certificate principal. Per acctz.proto and
// Credentialz-2, either session_info.user.identity holds userPrincipal directly
// (with ssh_principal empty or equal to userPrincipal), or identity holds
// username while session_info.user.ssh_principal holds userPrincipal.
// It returns (true, nil) on a principal match, (false, nil) for unrelated
// records or username-only records missing ssh_principal, and an error if a
// matching record reports a conflicting ssh_principal.
func MatchAcctzSSHUserRecord(resp *acctzpb.RecordResponse, username, userPrincipal string) (bool, error) {
	user := resp.GetSessionInfo().GetUser()
	identity := user.GetIdentity()
	gotPrincipal := user.GetSshPrincipal()
	if identity == "" || (identity != username && identity != userPrincipal) {
		return false, nil
	}
	if gotPrincipal != "" && gotPrincipal != userPrincipal {
		return false, fmt.Errorf("accounting record for identity %q reported ssh_principal %q, want %q", identity, gotPrincipal, userPrincipal)
	}
	if identity == userPrincipal {
		return true, nil
	}
	if gotPrincipal == userPrincipal {
		return true, nil
	}
	return false, nil
}

// SSHWithCertificate dials ssh with user certificate to be used in credentialz tests.
func SSHWithCertificate(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, username, dir string) (binding.SSHClient, error) {
	t.Helper()
	privateKeyContents, err := os.ReadFile(filepath.Join(dir, userKey))
	if err != nil {
		return nil, fmt.Errorf("reading user private key: %w", err)
	}

	certificateContents, err := os.ReadFile(filepath.Join(dir, userKey+"-cert.pub"))
	if err != nil {
		return nil, fmt.Errorf("reading user certificate: %w", err)
	}

	return dut.RawAPIs().BindingDUT().DialSSH(ctx, binding.CertificateAuth{User: username, PrivateKey: privateKeyContents, Certificate: certificateContents})
}

func sshWithKey(ctx context.Context, dut *ondatra.DUTDevice, username, dir string) (binding.SSHClient, error) {
	privateKeyContents, err := os.ReadFile(filepath.Join(dir, userKey))
	if err != nil {
		return nil, fmt.Errorf("reading user private key: %w", err)
	}
	return dut.RawAPIs().BindingDUT().DialSSH(ctx, binding.KeyAuth{User: username, Key: privateKeyContents})
}

// SSHWithKey dials ssh with key based authentication to be used in credentialz tests.
func SSHWithKey(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, username, dir string) (binding.SSHClient, error) {
	t.Helper()
	return sshWithKey(ctx, dut, username, dir)
}

func keyTypeFromAlgo(algo string) credentialzpb.KeyType {
	switch algo {
	case "ssh-rsa":
		return credentialzpb.KeyType_KEY_TYPE_RSA_4096
	case "ecdsa-sha2-nistp256":
		return credentialzpb.KeyType_KEY_TYPE_ECDSA_P_256
	case "ecdsa-sha2-nistp384":
		return credentialzpb.KeyType_KEY_TYPE_ECDSA_P_384
	case "ecdsa-sha2-nistp521":
		return credentialzpb.KeyType_KEY_TYPE_ECDSA_P_521
	case "ssh-ed25519":
		return credentialzpb.KeyType_KEY_TYPE_ED25519
	default:
		return credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED
	}
}

// GetDutPublicKey fetches a DUT SSH host public key matching targetAlgo.
//
// Deprecated: Use SelectDUTHostPublicKey instead.
func GetDutPublicKey(t *testing.T, dut *ondatra.DUTDevice, targetAlgo string) []byte {
	t.Helper()
	_, keyLine := SelectDUTHostPublicKey(t, dut, targetAlgo)
	return keyLine
}

// GetConfiguredHostKey fetches the base64 SSH host public key for algo from the DUT.
//
// Deprecated: Use HostKeyProber.WaitForHostCertificate instead.
func GetConfiguredHostKey(t *testing.T, dut *ondatra.DUTDevice, algo, _ string) string {
	t.Helper()
	_, keyLine := SelectDUTHostPublicKey(t, dut, algo)
	fields := strings.Fields(string(keyLine))
	if len(fields) >= 2 {
		return fields[1]
	}
	return strings.TrimSpace(string(keyLine))
}
