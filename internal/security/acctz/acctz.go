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

// Package acctz provides helper APIs to simplify writing acctz test cases.
package acctz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"flag"

	"github.com/openconfig/featureprofiles/internal/args"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	bindpb "github.com/openconfig/featureprofiles/topologies/proto/binding"
	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
	systempb "github.com/openconfig/gnoi/system"
	acctzpb "github.com/openconfig/gnsi/acctz"
	authzpb "github.com/openconfig/gnsi/authz"
	credentialzpb "github.com/openconfig/gnsi/credentialz"
	gribipb "github.com/openconfig/gribi/v1/proto/service"
	tpb "github.com/openconfig/kne/proto/topo"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/binding"
	ondatragnmi "github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
	p4pb "github.com/p4lang/p4runtime/go/p4/v1"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

const (
	// SuccessUsername is the username for a successful test.
	SuccessUsername = "acctztestuser"
	successPassword = "verysecurepasswordTest123!"
	// FailUsername is the username for a failed test.
	FailUsername = "bilbo"
	// FailAuthenticateUsername is the username for failed authentication.
	FailAuthenticateUsername = "bilbo"
	failAuthenticatePassword = "bagginsTest123!"
	failAuthorizeUsername    = "failauthuser" // username for failed authorization
	// FailAuthorizeUsername is the username used for failed authorization tests.
	FailAuthorizeUsername = failAuthorizeUsername
	failAuthorizePassword = "failauthpasswordTest123!"
	// privEscUsername is a low-privilege (operator-level) user used for privilege escalation.
	privEscUsername      = "acctzRegularUser"
	privEscPassword      = "acctzPass123"
	failRoleName         = "acctz-fp-test-fail" // role for failed authorization
	failDenyRoleName     = "acctz-fp-deny-fail" // role for failed deny authorization
	successCliCommand    = "show version"
	failCliCommand       = "show version"
	failDenyCliCommand   = "/.*"
	shellCommand         = "uname -a"
	gnmiCapabilitiesPath = "/gnmi.gNMI/Capabilities"
	gnmiGetPath          = "/gnmi.gNMI/Get"
	gnoiTimePath         = "/gnoi.system.System/Time"
	gnsiGetPath          = "/gnsi.authz.v1.Authz/Get"
	gribiGetPath         = "/gribi.gRIBI/Get"
	p4rtCapabilitiesPath = "/p4.v1.P4Runtime/Capabilities"
	defaultSSHPort       = 22
	ipProto              = 6

	mtlsDenyRuleName       = "acctz-fp-test-deny"
	mtlsBaselinePolicyName = "acctz-fp-baseline"

	rotateMaxAttempts       = 10
	rotateInitialBackoff    = 1 * time.Second
	rotateMaxBackoff        = 10 * time.Second
	rotateAttemptTimeout    = 30 * time.Second
	cliConfigMaxAttempts    = 10
	cliConfigAttemptTimeout = 30 * time.Second
	sshDialMaxAttempts      = 6
	sshDialRetryInterval    = 5 * time.Second
	sshDialAttemptTimeout   = 30 * time.Second
	interRPCSpacing         = 1100 * time.Millisecond
	failPassword            = "baggins"
)

type sshKeyID struct {
	dutName  string
	username string
}

type sshKeyEntry struct {
	privPEM []byte
	gen     uint64
}

var (
	// TestPaths is the list of paths to be tested for acctz.
	TestPaths = []string{
		gnmiCapabilitiesPath,
		gnmiGetPath,
		gnoiTimePath,
		gnsiGetPath,
		gribiGetPath,
		p4rtCapabilitiesPath,
	}

	sleepFn             = time.Sleep
	generateEphemeralFn = generateEphemeralSSHKeyWithKeygen

	ephemeralSSHKeysMu  sync.Mutex
	ephemeralSSHKeys    = make(map[sshKeyID]sshKeyEntry)
	ephemeralSSHKeysSeq uint64
)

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

// PrettyPrint prints rpc requests/responses in a pretty format.
func PrettyPrint(i any) string {
	s, _ := json.MarshalIndent(i, "", "\t")
	return string(s)
}

func retryBackoff(attempt int) time.Duration {
	backoff := rotateInitialBackoff
	for i := 1; i < attempt; i++ {
		backoff *= 2
		if backoff >= rotateMaxBackoff {
			return rotateMaxBackoff
		}
	}
	return backoff
}

func extractShowCLIOutput(resp *gnmipb.GetResponse) string {
	var b strings.Builder
	for _, notif := range resp.GetNotification() {
		for _, update := range notif.GetUpdate() {
			if s := update.GetVal().GetAsciiVal(); s != "" {
				b.WriteString(s)
				b.WriteByte('\n')
			} else if s := update.GetVal().GetStringVal(); s != "" {
				b.WriteString(s)
				b.WriteByte('\n')
			} else if bVal := update.GetVal().GetBytesVal(); len(bVal) > 0 {
				b.Write(bVal)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

func dialGNMIErr(baseCtx context.Context, dut *ondatra.DUTDevice) (gnmipb.GNMIClient, error) {
	dialCtx, cancel := context.WithTimeout(baseCtx, cliConfigAttemptTimeout)
	defer cancel()
	return dut.RawAPIs().BindingDUT().DialGNMI(dialCtx)
}

func dialGNSIErr(baseCtx context.Context, dut *ondatra.DUTDevice) (binding.GNSIClients, error) {
	dialCtx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
	defer cancel()
	return dut.RawAPIs().BindingDUT().DialGNSI(dialCtx)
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
		if strings.HasPrefix(line, "% ") ||
			strings.HasPrefix(line, "error:") ||
			strings.HasPrefix(line, "syntax error") ||
			strings.HasPrefix(line, "unknown command") ||
			strings.HasPrefix(line, "permission denied") {
			return true
		}
	}
	return false
}

func gnmiCLIConfigWithRetryErr(t testing.TB, dut *ondatra.DUTDevice, config string) error {
	t.Helper()
	setReq, err := helpers.BuildCliConfigRequest(config)
	if err != nil {
		return fmt.Errorf("failed building gNMI CLI SetRequest: %w", err)
	}
	baseCtx := context.WithoutCancel(testContext(t))
	gnmiClient, err := dialGNMIErr(baseCtx, dut)
	if err != nil {
		return fmt.Errorf("dialing gNMI for CLI config: %w", err)
	}
	var lastErr error
	for attempt := 1; attempt <= cliConfigMaxAttempts; attempt++ {
		lastErr = func() error {
			ctx, cancel := context.WithTimeout(baseCtx, cliConfigAttemptTimeout)
			defer cancel()
			_, setErr := gnmiClient.Set(ctx, setReq)
			return setErr
		}()
		if lastErr == nil {
			return nil
		}
		if status.Code(lastErr) != codes.Unavailable || attempt == cliConfigMaxAttempts {
			return lastErr
		}
		backoff := retryBackoff(attempt)
		t.Logf("gNMI CLI Set returned Unavailable (attempt %d/%d), retrying in %v: %v", attempt, cliConfigMaxAttempts, backoff, lastErr)
		sleepFn(backoff)
	}
	return lastErr
}

func gnmiCLIConfigWithRetry(t testing.TB, dut *ondatra.DUTDevice, config string) {
	t.Helper()
	if err := gnmiCLIConfigWithRetryErr(t, dut, config); err != nil {
		t.Fatalf("gnmiClient.Set() CLI config failed: %v", err)
	}
}

func gnmiDeleteWithRetryErr(t testing.TB, dut *ondatra.DUTDevice, delReq *gnmipb.SetRequest, desc string) error {
	t.Helper()
	baseCtx := context.WithoutCancel(testContext(t))
	gnmiClient, err := dialGNMIErr(baseCtx, dut)
	if err != nil {
		return fmt.Errorf("dialing gNMI to delete %s: %w", desc, err)
	}
	var lastErr error
	for attempt := 1; attempt <= cliConfigMaxAttempts; attempt++ {
		lastErr = func() error {
			ctx, cancel := context.WithTimeout(baseCtx, cliConfigAttemptTimeout)
			defer cancel()
			_, setErr := gnmiClient.Set(ctx, delReq)
			return setErr
		}()
		if lastErr == nil || status.Code(lastErr) == codes.NotFound {
			return nil
		}
		if status.Code(lastErr) != codes.Unavailable || attempt == cliConfigMaxAttempts {
			return lastErr
		}
		backoff := retryBackoff(attempt)
		t.Logf("gNMI Delete (%s) returned Unavailable (attempt %d/%d), retrying in %v: %v", desc, attempt, cliConfigMaxAttempts, backoff, lastErr)
		sleepFn(backoff)
	}
	return lastErr
}

func deleteOCUserBestEffort(t testing.TB, dut *ondatra.DUTDevice, username string) {
	t.Helper()
	delReq := &gnmipb.SetRequest{
		Delete: []*gnmipb.Path{{
			Origin: "openconfig",
			Elem: []*gnmipb.PathElem{
				{Name: "system"},
				{Name: "aaa"},
				{Name: "authentication"},
				{Name: "users"},
				{Name: "user", Key: map[string]string{"username": username}},
			},
		}},
	}
	if err := gnmiDeleteWithRetryErr(t, dut, delReq, fmt.Sprintf("OpenConfig AAA user %q", username)); err != nil {
		if dut.Vendor() == ondatra.CISCO {
			t.Logf("OpenConfig AAA user delete failed for %q on Cisco (%v); attempting CLI fallback", username, err)
			if cliErr := gnmiCLIConfigWithRetryErr(t, dut, fmt.Sprintf("no username %s\n", username)); cliErr == nil {
				return
			}
		}
		t.Errorf("Failed deleting OpenConfig AAA user %q in cleanup: %v", username, err)
	}
}

func registerEphemeralSSHKey(t *testing.T, dutName, username string, privPEM []byte) {
	t.Helper()
	keyCopy := append([]byte(nil), privPEM...)
	id := sshKeyID{dutName: dutName, username: username}
	ephemeralSSHKeysMu.Lock()
	ephemeralSSHKeysSeq++
	gen := ephemeralSSHKeysSeq
	ephemeralSSHKeys[id] = sshKeyEntry{privPEM: keyCopy, gen: gen}
	ephemeralSSHKeysMu.Unlock()

	t.Cleanup(func() {
		ephemeralSSHKeysMu.Lock()
		if cur, ok := ephemeralSSHKeys[id]; ok && cur.gen == gen {
			delete(ephemeralSSHKeys, id)
		}
		ephemeralSSHKeysMu.Unlock()
	})
}

func lookupEphemeralSSHKey(dutName, username string) ([]byte, bool) {
	id := sshKeyID{dutName: dutName, username: username}
	ephemeralSSHKeysMu.Lock()
	entry, ok := ephemeralSSHKeys[id]
	ephemeralSSHKeysMu.Unlock()
	if !ok {
		return nil, false
	}
	return append([]byte(nil), entry.privPEM...), true
}

// generateEphemeralSSHKeyWithKeygen generates an ephemeral Ed25519 SSH keypair
// via ssh-keygen (matching internal/security/credz), returning the OpenSSH
// private key PEM, base64 SSH wire public key, and KEY_TYPE_ED25519.
func generateEphemeralSSHKeyWithKeygen(t testing.TB) (privPEM []byte, pubKeyB64 string, keyType credentialzpb.KeyType, err error) {
	t.Helper()
	keyPath := filepath.Join(t.TempDir(), "acctz_ephemeral_ed25519")
	cmd := exec.Command("ssh-keygen", "-t", "ed25519", "-f", keyPath, "-C", "acctz-ephemeral", "-q", "-N", "")
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		return nil, "", credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED, fmt.Errorf("ssh-keygen -t ed25519 failed: %w (%s)", runErr, strings.TrimSpace(string(out)))
	}
	privData, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, "", credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED, fmt.Errorf("reading generated SSH private key: %w", err)
	}
	pubData, err := os.ReadFile(keyPath + ".pub")
	if err != nil {
		return nil, "", credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED, fmt.Errorf("reading generated SSH public key: %w", err)
	}
	fields := bytes.Fields(pubData)
	if len(fields) < 2 {
		return nil, "", credentialzpb.KeyType_KEY_TYPE_UNSPECIFIED, fmt.Errorf("unexpected ssh-keygen public key format: %q", strings.TrimSpace(string(pubData)))
	}
	return privData, string(fields[1]), credentialzpb.KeyType_KEY_TYPE_ED25519, nil
}

func generateEphemeralSSHKey(t testing.TB) ([]byte, string, credentialzpb.KeyType, error) {
	t.Helper()
	return generateEphemeralFn(t)
}

func tryShowCLI(t testing.TB, dut *ondatra.DUTDevice, cmd string) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(testContext(t), cliConfigAttemptTimeout)
	defer cancel()
	getReq := &gnmipb.GetRequest{
		Path: []*gnmipb.Path{{
			Origin: "cli",
			Elem:   []*gnmipb.PathElem{{Name: cmd}},
		}},
		Encoding: gnmipb.Encoding_ASCII,
		Type:     gnmipb.GetRequest_ALL,
	}
	if gnmiClient, err := dialGNMIErr(ctx, dut); err == nil {
		if resp, err := gnmiClient.Get(ctx, getReq); err == nil {
			out := extractShowCLIOutput(resp)
			if !isCLIErrorOutput(out) {
				return out, true
			}
			t.Logf("gNMI CLI Get(%q) returned CLI error output; rejecting baseline capture", cmd)
		}
	}
	cliClient, err := dut.RawAPIs().BindingDUT().DialCLI(ctx)
	if err != nil {
		return "", false
	}
	res, err := cliClient.RunCommand(ctx, cmd)
	if err != nil {
		return "", false
	}
	out := res.Output()
	if isCLIErrorOutput(out) {
		t.Logf("CLI RunCommand(%q) returned CLI error output; rejecting baseline capture", cmd)
		return "", false
	}
	return out, true
}

type ciscoGRPCQueueBaseline struct {
	captured      bool
	queueSizeLine string
}

func parseCiscoGRPCQueueSizeLine(output string) string {
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "aaa accounting queue-size ") {
			return line
		}
	}
	return ""
}

func captureCiscoGRPCQueueBaseline(t testing.TB, dut *ondatra.DUTDevice) ciscoGRPCQueueBaseline {
	t.Helper()
	out, ok := tryShowCLI(t, dut, "show running-config grpc")
	if !ok {
		return ciscoGRPCQueueBaseline{}
	}
	return ciscoGRPCQueueBaseline{
		captured:      true,
		queueSizeLine: parseCiscoGRPCQueueSizeLine(out),
	}
}

func buildCiscoGRPCQueueRestoreConfig(b ciscoGRPCQueueBaseline) string {
	if !b.captured {
		return ""
	}
	if b.queueSizeLine != "" {
		return fmt.Sprintf("grpc\n %s\n", b.queueSizeLine)
	}
	return "grpc\n no aaa accounting queue-size\n"
}

type ciscoAAABaseline struct {
	captured        bool
	accountingLine  string
	authzDefaultCmd string
}

func parseCiscoAAABaseline(output string) ciscoAAABaseline {
	b := ciscoAAABaseline{captured: true}
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "aaa accounting commands default "):
			b.accountingLine = line
		case strings.HasPrefix(line, "aaa authorization commands default "):
			b.authzDefaultCmd = line
		}
	}
	return b
}

func captureCiscoAAABaseline(t testing.TB, dut *ondatra.DUTDevice) ciscoAAABaseline {
	t.Helper()
	out, ok := tryShowCLI(t, dut, "show running-config aaa")
	if !ok {
		return ciscoAAABaseline{}
	}
	return parseCiscoAAABaseline(out)
}

func buildCiscoAAARestoreLines(b ciscoAAABaseline) []string {
	if !b.captured {
		return nil
	}
	var lines []string
	if b.accountingLine != "" {
		lines = append(lines, b.accountingLine)
	} else {
		lines = append(lines, "no aaa accounting commands default")
	}
	if b.authzDefaultCmd != "" {
		lines = append(lines, b.authzDefaultCmd)
	} else {
		lines = append(lines, "no aaa authorization commands default")
	}
	return lines
}

type aristaAAABaseline struct {
	authLoginLine string
	authzExecLine string
	authzCmdLines []string
}

func parseAristaAAABaseline(output string) aristaAAABaseline {
	var b aristaAAABaseline
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		switch {
		case strings.HasPrefix(line, "aaa authentication login default "):
			b.authLoginLine = line
		case strings.HasPrefix(line, "aaa authorization exec default "):
			b.authzExecLine = line
		case strings.HasPrefix(line, "aaa authorization commands "):
			b.authzCmdLines = append(b.authzCmdLines, line)
		}
	}
	return b
}

func captureAristaAAABaseline(t *testing.T, dut *ondatra.DUTDevice) aristaAAABaseline {
	t.Helper()
	resp := helpers.ExecuteShowCLI(t, dut, "show running-config section ^aaa ")
	out := extractShowCLIOutput(resp)
	if isCLIErrorOutput(out) {
		t.Fatalf("Failed capturing Arista pre-test AAA baseline (CLI error banner returned); refusing to mutate DUT without restorable baseline")
	}
	return parseAristaAAABaseline(out)
}

func appendAristaBaselineAAACommands(cmds []string, baseline aristaAAABaseline, includeCmdAuthz bool) []string {
	if baseline.authLoginLine != "" {
		cmds = append(cmds, baseline.authLoginLine)
	} else {
		cmds = append(cmds, "aaa authentication login default local")
	}
	if baseline.authzExecLine != "" {
		cmds = append(cmds, baseline.authzExecLine)
	} else {
		cmds = append(cmds, "aaa authorization exec default local")
	}
	if includeCmdAuthz {
		cmds = append(cmds, baseline.authzCmdLines...)
	}
	return cmds
}

// extractSendEOFStatus resolves the real gRPC status error when stream.Send
// returns io.EOF (gRPC-Go's signal that the server terminated the stream).
// It drains up to two Recv calls so a buffered server response preceding
// the terminal status trailer does not mask a retryable error such as
// codes.Unavailable.
func extractSendEOFStatus(recv func() error, sendErr error) error {
	if !errors.Is(sendErr, io.EOF) {
		return sendErr
	}
	for i := 0; i < 2; i++ {
		if recvErr := recv(); recvErr != nil {
			return recvErr
		}
	}
	return sendErr
}

func rotateAccountCredentialsAttempt(baseCtx context.Context, credzClient credentialzpb.CredentialzClient, request *credentialzpb.RotateAccountCredentialsRequest) error {
	ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
	defer cancel()

	stream, err := credzClient.RotateAccountCredentials(ctx)
	if err != nil {
		return err
	}
	recvErrFn := func() error {
		_, recvErr := stream.Recv()
		return recvErr
	}
	if err := stream.Send(request); err != nil {
		return extractSendEOFStatus(recvErrFn, err)
	}
	if _, err := stream.Recv(); err != nil {
		return err
	}
	finalizeReq := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_Finalize{
			Finalize: &credentialzpb.FinalizeRequest{},
		},
	}
	if err := stream.Send(finalizeReq); err != nil {
		return extractSendEOFStatus(recvErrFn, err)
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func rotateUserAuthorizedKeyErr(t testing.TB, dut *ondatra.DUTDevice, username string, keyType credentialzpb.KeyType, pubKeyB64 []byte) error {
	t.Helper()
	var keys []*credentialzpb.AccountCredentials_AuthorizedKey
	if len(pubKeyB64) > 0 {
		keys = append(keys, &credentialzpb.AccountCredentials_AuthorizedKey{
			AuthorizedKey: pubKeyB64,
			KeyType:       keyType,
		})
	}
	request := &credentialzpb.RotateAccountCredentialsRequest{
		Request: &credentialzpb.RotateAccountCredentialsRequest_Credential{
			Credential: &credentialzpb.AuthorizedKeysRequest{
				Credentials: []*credentialzpb.AccountCredentials{
					{
						Account:        username,
						AuthorizedKeys: keys,
						Version:        fmt.Sprintf("v%d", time.Now().UnixNano()),
						CreatedOn:      uint64(time.Now().Unix()),
					},
				},
			},
		},
	}

	baseCtx := context.WithoutCancel(testContext(t))
	gnsiClients, err := dialGNSIErr(baseCtx, dut)
	if err != nil {
		return fmt.Errorf("dialing gNSI for authorized_keys (%q): %w", username, err)
	}
	credzClient := gnsiClients.Credentialz()
	var lastErr error
	for attempt := 1; attempt <= rotateMaxAttempts; attempt++ {
		lastErr = rotateAccountCredentialsAttempt(baseCtx, credzClient, request)
		if lastErr == nil {
			return nil
		}
		if status.Code(lastErr) != codes.Unavailable || attempt == rotateMaxAttempts {
			return lastErr
		}
		backoff := retryBackoff(attempt)
		t.Logf("Credentialz RotateAccountCredentials (authorized_keys for %q) returned Unavailable (attempt %d/%d), retrying in %v: %v", username, attempt, rotateMaxAttempts, backoff, lastErr)
		sleepFn(backoff)
	}
	return lastErr
}

func rotateUserAuthorizedKey(t testing.TB, dut *ondatra.DUTDevice, username string, keyType credentialzpb.KeyType, pubKeyB64 []byte) {
	t.Helper()
	if err := rotateUserAuthorizedKeyErr(t, dut, username, keyType, pubKeyB64); err != nil {
		t.Fatalf("Failed rotating credentialz authorized key for %q: %v", username, err)
	}
}

func setupUserPassword(t *testing.T, dut *ondatra.DUTDevice, username, password string) {
	t.Helper()
	passwordversion := fmt.Sprintf("v%d", time.Now().UnixNano())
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
						Version:   passwordversion,
						CreatedOn: uint64(time.Now().Unix()),
					},
				},
			},
		},
	}

	credzClient := dut.RawAPIs().GNSI(t).Credentialz()
	t.Logf("Sending credentialz rotate account password request for user %q (version=%q)", username, passwordversion)
	baseCtx := context.WithoutCancel(testContext(t))
	var lastErr error
	for attempt := 1; attempt <= rotateMaxAttempts; attempt++ {
		lastErr = rotateAccountCredentialsAttempt(baseCtx, credzClient, request)
		if lastErr == nil {
			return
		}
		if status.Code(lastErr) != codes.Unavailable || attempt == rotateMaxAttempts {
			t.Fatalf("Failed rotating credentialz account password for %q: %v", username, lastErr)
		}
		backoff := retryBackoff(attempt)
		t.Logf("Credentialz RotateAccountCredentials returned Unavailable (attempt %d/%d), retrying in %v: %v", attempt, rotateMaxAttempts, backoff, lastErr)
		sleepFn(backoff)
	}
}

func nokiaCreateTestGrpcServer(t *testing.T) *gnmipb.SetRequest {
	t.Helper()
	grpcServerData, err := json.Marshal(map[string]any{
		"system": map[string]any{
			"srl_nokia-grpc:grpc-server": []map[string]any{
				{
					"name":                    "mgmtVrf1",
					"admin-state":             "enable",
					"session-limit":           1024,
					"metadata-authentication": true,
					"yang-models":             "openconfig",
					"default-tls-profile":     true,
					"network-instance":        "mgmtVrf",
					"port":                    10162,
					"services":                []string{"gnmi", "gnoi", "gnsi"},
					"gnmi": map[string]any{
						"commit-save": true,
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Error with json marshal: %v", err)
	}

	return &gnmipb.SetRequest{
		Prefix: &gnmipb.Path{
			Origin: "native",
		},
		Update: []*gnmipb.Update{
			{
				Path: &gnmipb.Path{},
				Val: &gnmipb.TypedValue{
					Value: &gnmipb.TypedValue_JsonIetfVal{
						JsonIetfVal: grpcServerData,
					},
				},
			},
		},
	}
}

func nokiaEnableSuperuser(t testing.TB, username string) *gnmipb.SetRequest {
	t.Helper()
	return &gnmipb.SetRequest{
		Prefix: &gnmipb.Path{
			Origin: "native",
		},
		Update: []*gnmipb.Update{
			{
				Path: &gnmipb.Path{
					Elem: []*gnmipb.PathElem{
						{Name: "system"},
						{Name: "aaa"},
						{Name: "authentication"},
						{Name: "user", Key: map[string]string{"username": username}},
						{Name: "superuser"},
					},
				},
				Val: &gnmipb.TypedValue{
					Value: &gnmipb.TypedValue_JsonIetfVal{
						JsonIetfVal: []byte("true"),
					},
				},
			},
		},
	}
}

func nokiaFailCliRole(t *testing.T) *gnmipb.SetRequest {
	t.Helper()
	failRoleData, err := json.Marshal([]any{
		map[string]any{
			"services": []string{"cli"},
			"cli": map[string][]string{
				"deny-command-list": {failCliCommand},
			},
		},
	})
	if err != nil {
		t.Fatalf("Error with json marshal: %v", err)
	}

	return &gnmipb.SetRequest{
		Prefix: &gnmipb.Path{
			Origin: "native",
		},
		Replace: []*gnmipb.Update{
			{
				Path: &gnmipb.Path{
					Elem: []*gnmipb.PathElem{
						{Name: "system"},
						{Name: "aaa"},
						{Name: "authorization"},
						{Name: "role", Key: map[string]string{"rolename": failRoleName}},
					},
				},
				Val: &gnmipb.TypedValue{
					Value: &gnmipb.TypedValue_JsonIetfVal{
						JsonIetfVal: failRoleData,
					},
				},
			},
		},
	}
}

func juniperSetup(t *testing.T, dut *ondatra.DUTDevice, configureFailCliRole bool) {
	t.Helper()
	t.Logf("Juniper vendor, performing CLI configuration for users and roles")
	var userConfig string
	if configureFailCliRole {
		userConfig = fmt.Sprintf(`
                                        class %s {
                                                permissions [ view ];
                                                deny-commands "%s";
                                        }
                                        user %s {
                                                class %s;
                                        }
                        `, failRoleName, failCliCommand, FailUsername, failRoleName)
	}
	if !configureFailCliRole {
		userConfig = fmt.Sprintf(`
                                        class %s {
                                                deny-grpc-rpc-regexps "%s";
                                        }
                                        user %s {
                                                class %s;
                                        }
                        `, failDenyRoleName, failDenyCliCommand, FailUsername, failDenyRoleName)
	}
	config := fmt.Sprintf(`
                        system {
                                services {
                                        ssh {
                                                root-login allow;
                                        }
                                }
                                authentication-order password;
                                login {
                                        user %s {
                                                class super-user;
                                        }
                                        %s
                                }
                        }
                `, SuccessUsername, userConfig)
	helpers.GnmiCLIConfig(t, dut, config)
	ondatragnmi.Replace(t, dut, ondatragnmi.OC().System().Aaa().Authentication().
		User(FailUsername).Config(), &oc.System_Aaa_Authentication_User{
		Username: ygot.String(FailUsername),
		Password: ygot.String(failPassword),
	})
	t.Logf("config on device: %s\nconfig: %s", dut.Name(), config)
	sleepFn(60 * time.Second)
}

func setupAristaSSHKeyUsers(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	baseline := captureAristaAAABaseline(t, dut)

	privPEM, pubB64, _, err := generateEphemeralSSHKey(t)
	if err != nil {
		t.Fatalf("Failed generating ephemeral Ed25519 SSH key for Arista non-gRPC setup: %v", err)
	}
	registerEphemeralSSHKey(t, dut.Name(), SuccessUsername, privPEM)
	registerEphemeralSSHKey(t, dut.Name(), failAuthorizeUsername, privPEM)

	// Register cleanup before applying any CLI mutation.
	t.Cleanup(func() {
		cleanupAristaSSHKeyUsers(t, dut, baseline)
	})

	// Step 1: Clear lingering command authorization, define the deny-all role,
	// create passwordless local users with ephemeral Ed25519 SSH public keys, and
	// enable local login/exec AAA without modifying management api gnmi or
	// management ssh (zero passwords, zero TACACS+).
	commands := []string{
		"configure",
		"no aaa authorization commands all default local",
		fmt.Sprintf("role %s", failRoleName),
		"   10 deny command .*",
		"exit",
		fmt.Sprintf("username %s privilege 15 role network-admin nopassword", SuccessUsername),
		fmt.Sprintf("username %s ssh-key ssh-ed25519 %s", SuccessUsername, pubB64),
		fmt.Sprintf("username %s privilege 15 role %s nopassword", failAuthorizeUsername, failRoleName),
		fmt.Sprintf("username %s ssh-key ssh-ed25519 %s", failAuthorizeUsername, pubB64),
		"aaa authentication login default local",
		"aaa authorization exec default local",
	}
	gnmiCLIConfigWithRetry(t, dut, strings.Join(commands, "\n"))

	// Step 2: Enable command authorization in a separate session so the new
	// role and users are committed before command authorization takes effect.
	authzCommands := []string{
		"configure",
		"aaa authorization commands all default local",
	}
	gnmiCLIConfigWithRetry(t, dut, strings.Join(authzCommands, "\n"))
}

func cleanupAristaSSHKeyUsers(t *testing.T, dut *ondatra.DUTDevice, baseline aristaAAABaseline) {
	t.Helper()
	t.Log("Cleaning up Arista non-gRPC SSH-key users and restoring baseline AAA configuration")
	// Restore AAA baseline independently from user/role deletion so a missing
	// user/role error never aborts restoring the AAA baseline.
	aaaCommands := []string{
		"configure",
		"no aaa authorization commands all default local",
	}
	aaaCommands = appendAristaBaselineAAACommands(aaaCommands, baseline, true)
	if err := gnmiCLIConfigWithRetryErr(t, dut, strings.Join(aaaCommands, "\n")); err != nil {
		t.Errorf("Failed restoring Arista baseline AAA configuration: %v", err)
	}
	userCommands := []string{
		"configure",
		fmt.Sprintf("no username %s", SuccessUsername),
		fmt.Sprintf("no username %s", failAuthorizeUsername),
		fmt.Sprintf("no role %s", failRoleName),
	}
	if err := gnmiCLIConfigWithRetryErr(t, dut, strings.Join(userCommands, "\n")); err != nil {
		t.Errorf("Failed removing Arista non-gRPC SSH-key users/role: %v", err)
	}
}

func aristaFailAuthzCliRole(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	baseline := captureAristaAAABaseline(t, dut)
	t.Cleanup(func() {
		aristaCleanupAuthzCliRole(t, dut, baseline)
	})

	commands := []string{
		"configure",
		"no aaa authorization commands all default local",
		fmt.Sprintf("role %s", failRoleName),
		"   10 deny command .*",
		"exit",
		fmt.Sprintf("username %s privilege 15 role network-admin secret %s", SuccessUsername, successPassword),
		fmt.Sprintf("username %s privilege 15 role %s secret %s", FailUsername, failRoleName, failPassword),
		fmt.Sprintf("username %s privilege 15 role %s secret %s", failAuthorizeUsername, failRoleName, failAuthorizePassword),
		"management ssh",
		"   authentication protocol password",
		"management api gnmi",
		"   transport grpc default",
		"      aaa config-commands disabled",
		"      authentication username priority metadata",
		"      authorization requests",
		"   transport grpc mgmt",
		"      aaa config-commands disabled",
		"      authentication username priority metadata",
		"      authorization requests",
		"aaa authentication login default local",
		"aaa authorization exec default local",
	}
	gnmiCLIConfigWithRetry(t, dut, strings.Join(commands, "\n"))

	authzCommands := []string{
		"configure",
		"aaa authorization commands all default local",
	}
	gnmiCLIConfigWithRetry(t, dut, strings.Join(authzCommands, "\n"))
}

func aristaCleanupAuthzCliRole(t *testing.T, dut *ondatra.DUTDevice, baseline aristaAAABaseline) {
	t.Helper()
	t.Log("Cleaning up Arista AAA configuration and test users")
	commands := []string{
		"configure",
		"no aaa authorization commands all default local",
		fmt.Sprintf("no username %s", SuccessUsername),
		fmt.Sprintf("no username %s", FailUsername),
		fmt.Sprintf("no username %s", failAuthorizeUsername),
		fmt.Sprintf("no role %s", failRoleName),
	}
	commands = appendAristaBaselineAAACommands(commands, baseline, true)
	commands = append(commands,
		"management ssh",
		"   no authentication protocol",
		"exit",
		"management api gnmi",
		"   transport grpc default",
		"      no aaa config-commands",
		"      no authorization requests",
		"      no authentication username priority",
		"   exit",
		"   transport grpc mgmt",
		"      no aaa config-commands",
		"      no authorization requests",
		"      no authentication username priority",
		"   exit",
		"exit",
	)
	if err := gnmiCLIConfigWithRetryErr(t, dut, strings.Join(commands, "\n")); err != nil {
		t.Errorf("Failed cleaning up Arista AAA configuration: %v", err)
	}
}

func nokiaGrpcMetadataAuth() []*gnmipb.Update {
	var updates []*gnmipb.Update
	for _, name := range []string{"mgmtVrf-gribi", "mgmtVrf-p4rt"} {
		updates = append(updates, &gnmipb.Update{
			Path: &gnmipb.Path{
				Elem: []*gnmipb.PathElem{
					{Name: "system"},
					{Name: "grpc-server", Key: map[string]string{"name": name}},
					{Name: "metadata-authentication"},
				},
			},
			Val: &gnmipb.TypedValue{
				Value: &gnmipb.TypedValue_BoolVal{
					BoolVal: true,
				},
			},
		})
	}
	return updates
}

// SetupNonGRPCUsers provisions local test users with ephemeral Ed25519 SSH
// public keys and a local deny-command role for non-gRPC (SSH CLI/shell)
// accounting tests across all vendors, without enabling SSH password
// authentication or TACACS+. It captures pre-test AAA baselines and registers
// cleanup before mutating DUT configuration.
func SetupNonGRPCUsers(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		setupAristaSSHKeyUsers(t, dut)
		return
	case ondatra.JUNIPER:
		setupJuniperSSHKeyUsers(t, dut)
		return
	case ondatra.CISCO:
		setupCiscoSSHKeyUsers(t, dut)
		return
	default:
		setupOCSSHKeyUsers(t, dut)
	}
}

func setupJuniperSSHKeyUsers(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	privPEM, pubKeyB64, keyType, err := generateEphemeralSSHKey(t)
	if err != nil {
		t.Fatalf("Failed generating ephemeral SSH key for Juniper non-gRPC setup: %v", err)
	}
	includeFailUser := !deviations.AcctzRecordFailCommandUnsupported(dut)
	registerEphemeralSSHKey(t, dut.Name(), SuccessUsername, privPEM)
	if includeFailUser {
		registerEphemeralSSHKey(t, dut.Name(), failAuthorizeUsername, privPEM)
	}

	t.Cleanup(func() {
		if clearErr := rotateUserAuthorizedKeyErr(t, dut, SuccessUsername, keyType, nil); clearErr != nil {
			t.Logf("Best-effort clearing authorized key for %q on Juniper: %v", SuccessUsername, clearErr)
		}
		deleteOCUserBestEffort(t, dut, SuccessUsername)
		if includeFailUser {
			if clearErr := rotateUserAuthorizedKeyErr(t, dut, failAuthorizeUsername, keyType, nil); clearErr != nil {
				t.Logf("Best-effort clearing authorized key for %q on Juniper: %v", failAuthorizeUsername, clearErr)
			}
			cleanupCLI := fmt.Sprintf("system {\n\tlogin {\n\t\tdelete: user %s;\n\t\tdelete: class %s;\n\t}\n}\n", failAuthorizeUsername, failRoleName)
			if cliErr := gnmiCLIConfigWithRetryErr(t, dut, cleanupCLI); cliErr != nil {
				t.Errorf("Failed cleaning up Juniper deny role and user: %v", cliErr)
			}
		}
	})

	auth := &oc.System_Aaa_Authentication{}
	successUser := auth.GetOrCreateUser(SuccessUsername)
	successUser.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	ondatragnmi.Update(t, dut, ondatragnmi.OC().System().Aaa().Authentication().Config(), auth)
	rotateUserAuthorizedKey(t, dut, SuccessUsername, keyType, []byte(pubKeyB64))

	if includeFailUser {
		failUserCLI := fmt.Sprintf("system {\n\tlogin {\n\t\tclass %s {\n\t\t\tpermissions [ view ];\n\t\t\tdeny-commands %q;\n\t\t}\n\t\tuser %s {\n\t\t\tclass %s;\n\t\t}\n\t}\n}\n", failRoleName, failCliCommand, failAuthorizeUsername, failRoleName)
		gnmiCLIConfigWithRetry(t, dut, failUserCLI)
		rotateUserAuthorizedKey(t, dut, failAuthorizeUsername, keyType, []byte(pubKeyB64))
	}
}

func setupCiscoSSHKeyUsers(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	aaaBaseline := captureCiscoAAABaseline(t, dut)
	if !aaaBaseline.captured {
		t.Fatal("Failed capturing Cisco pre-test AAA baseline via show running-config aaa; refusing to mutate DUT without restorable baseline")
	}
	grpcBaseline := captureCiscoGRPCQueueBaseline(t, dut)
	if !grpcBaseline.captured {
		t.Fatal("Failed capturing Cisco pre-test gRPC baseline via show running-config grpc; refusing to mutate DUT without restorable baseline")
	}

	privPEM, pubKeyB64, keyType, err := generateEphemeralSSHKey(t)
	if err != nil {
		t.Fatalf("Failed generating ephemeral SSH key for Cisco non-gRPC setup: %v", err)
	}
	registerEphemeralSSHKey(t, dut.Name(), SuccessUsername, privPEM)
	registerEphemeralSSHKey(t, dut.Name(), failAuthorizeUsername, privPEM)

	t.Cleanup(func() {
		for _, user := range []string{SuccessUsername, failAuthorizeUsername} {
			if clearErr := rotateUserAuthorizedKeyErr(t, dut, user, keyType, nil); clearErr != nil {
				t.Logf("Best-effort clearing authorized key for %q on Cisco: %v", user, clearErr)
			}
			deleteOCUserBestEffort(t, dut, user)
		}
		// Remove usergroup/taskgroup independently from AAA baseline restore so
		// a referenced-group commit failure never aborts restoring AAA lines.
		if deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) {
			groupLines := []string{
				fmt.Sprintf("no usergroup %s", failRoleName),
				fmt.Sprintf("no taskgroup %s", failRoleName),
			}
			if cliErr := gnmiCLIConfigWithRetryErr(t, dut, strings.Join(groupLines, "\n")+"\n"); cliErr != nil {
				t.Errorf("Failed removing Cisco non-gRPC usergroup/taskgroup: %v", cliErr)
			}
		}
		if aaaLines := buildCiscoAAARestoreLines(aaaBaseline); len(aaaLines) > 0 {
			if cliErr := gnmiCLIConfigWithRetryErr(t, dut, strings.Join(aaaLines, "\n")+"\n"); cliErr != nil {
				t.Errorf("Failed restoring Cisco non-gRPC AAA baseline configuration: %v", cliErr)
			}
		}
		if grpcRestore := buildCiscoGRPCQueueRestoreConfig(grpcBaseline); grpcRestore != "" {
			if cliErr := gnmiCLIConfigWithRetryErr(t, dut, grpcRestore); cliErr != nil {
				t.Errorf("Failed restoring Cisco gRPC accounting queue-size baseline: %v", cliErr)
			}
		}
	})

	// Enable local CLI command accounting and increase gRPC accounting queue size.
	gnmiCLIConfigWithRetry(t, dut, "aaa accounting commands default start-stop local\naaa authorization commands default none\n")
	gnmiCLIConfigWithRetry(t, dut, "grpc\n aaa accounting queue-size 512\n")

	auth := &oc.System_Aaa_Authentication{}
	successUser := auth.GetOrCreateUser(SuccessUsername)
	successUser.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	failAuthorizeUser := auth.GetOrCreateUser(failAuthorizeUsername)
	if !deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) {
		failAuthorizeUser.SetRole(oc.UnionString(failRoleName))
	}
	ondatragnmi.Update(t, dut, ondatragnmi.OC().System().Aaa().Authentication().Config(), auth)

	if deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) {
		taskUserGroupCLI := fmt.Sprintf("taskgroup %v \n task read interface \n task execute interface \n usergroup %v taskgroup %v \n username %v \n group %v \n no group root-lr \n no group cisco-support", failRoleName, failRoleName, failRoleName, failAuthorizeUsername, failRoleName)
		gnmiCLIConfigWithRetry(t, dut, taskUserGroupCLI)
	}

	rotateUserAuthorizedKey(t, dut, SuccessUsername, keyType, []byte(pubKeyB64))
	rotateUserAuthorizedKey(t, dut, failAuthorizeUsername, keyType, []byte(pubKeyB64))
}

func setupOCSSHKeyUsers(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	privPEM, pubKeyB64, keyType, err := generateEphemeralSSHKey(t)
	if err != nil {
		t.Fatalf("Failed generating ephemeral SSH key for non-gRPC setup: %v", err)
	}
	registerEphemeralSSHKey(t, dut.Name(), SuccessUsername, privPEM)
	registerEphemeralSSHKey(t, dut.Name(), failAuthorizeUsername, privPEM)

	t.Cleanup(func() {
		for _, user := range []string{SuccessUsername, failAuthorizeUsername} {
			if clearErr := rotateUserAuthorizedKeyErr(t, dut, user, keyType, nil); clearErr != nil {
				t.Logf("Best-effort clearing authorized key for %q: %v", user, clearErr)
			}
			deleteOCUserBestEffort(t, dut, user)
		}
		if dut.Vendor() == ondatra.NOKIA {
			delReq := &gnmipb.SetRequest{
				Prefix: &gnmipb.Path{Origin: "native"},
				Delete: []*gnmipb.Path{{
					Elem: []*gnmipb.PathElem{
						{Name: "system"},
						{Name: "aaa"},
						{Name: "authorization"},
						{Name: "role", Key: map[string]string{"rolename": failRoleName}},
					},
				}},
			}
			if delErr := gnmiDeleteWithRetryErr(t, dut, delReq, fmt.Sprintf("Nokia deny role %q", failRoleName)); delErr != nil {
				t.Errorf("Failed deleting Nokia deny role %q in cleanup: %v", failRoleName, delErr)
			}
		}
	})

	if dut.Vendor() == ondatra.NOKIA {
		gnmiClient := dut.RawAPIs().GNMI(t)
		ctx, cancel := context.WithTimeout(testContext(t), cliConfigAttemptTimeout)
		_, setErr := gnmiClient.Set(ctx, nokiaFailCliRole(t))
		cancel()
		if setErr != nil {
			t.Fatalf("Unexpected error configuring Nokia deny role: %v", setErr)
		}
	}

	auth := &oc.System_Aaa_Authentication{}
	successUser := auth.GetOrCreateUser(SuccessUsername)
	successUser.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	failAuthorizeUser := auth.GetOrCreateUser(failAuthorizeUsername)
	if !deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) {
		failAuthorizeUser.SetRole(oc.UnionString(failRoleName))
	}
	ondatragnmi.Update(t, dut, ondatragnmi.OC().System().Aaa().Authentication().Config(), auth)

	if dut.Vendor() == ondatra.NOKIA {
		gnmiClient := dut.RawAPIs().GNMI(t)
		ctx, cancel := context.WithTimeout(testContext(t), cliConfigAttemptTimeout)
		_, setErr := gnmiClient.Set(ctx, nokiaEnableSuperuser(t, SuccessUsername))
		cancel()
		if setErr != nil {
			t.Fatalf("Failed enabling Nokia superuser for %q: %v", SuccessUsername, setErr)
		}
	}

	rotateUserAuthorizedKey(t, dut, SuccessUsername, keyType, []byte(pubKeyB64))
	rotateUserAuthorizedKey(t, dut, failAuthorizeUsername, keyType, []byte(pubKeyB64))
}

// SetupUsers sets up users for legacy acctz tests and optionally configures a
// CLI role for denied commands.
func SetupUsers(t *testing.T, dut *ondatra.DUTDevice, configureFailCliRole bool) {
	t.Helper()
	if dut.Vendor() == ondatra.JUNIPER {
		juniperSetup(t, dut, configureFailCliRole)
		setupUserPassword(t, dut, SuccessUsername, successPassword)
		return
	}
	auth := &oc.System_Aaa_Authentication{}
	successUser := auth.GetOrCreateUser(SuccessUsername)
	successUser.SetRole(oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN)
	auth.GetOrCreateUser(FailAuthenticateUsername)
	failAuthorizeUser := auth.GetOrCreateUser(failAuthorizeUsername)
	if configureFailCliRole {
		var setRequest *gnmipb.SetRequest

		switch dut.Vendor() {
		case ondatra.NOKIA:
			setRequest = nokiaFailCliRole(t)
		case ondatra.ARISTA:
			aristaFailAuthzCliRole(t, dut)
		}

		if setRequest != nil {
			gnmiClient := dut.RawAPIs().GNMI(t)
			if _, err := gnmiClient.Set(testContext(t), setRequest); err != nil {
				t.Fatalf("Unexpected error configuring role: %v", err)
			}
		}

		if !deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) {
			failAuthorizeUser.SetRole(oc.UnionString(failRoleName))
		}
	}
	ondatragnmi.Update(t, dut, ondatragnmi.OC().System().Aaa().Authentication().Config(), auth)
	if dut.Vendor() == ondatra.NOKIA {
		gnmiClient := dut.RawAPIs().GNMI(t)
		if _, err := gnmiClient.Set(testContext(t), nokiaCreateTestGrpcServer(t)); err != nil {
			t.Fatalf("Unexpected error creating test grpc server: %v", err)
		}
		metadataReq := &gnmipb.SetRequest{
			Prefix: &gnmipb.Path{Origin: "srl_nokia"},
			Update: nokiaGrpcMetadataAuth(),
		}
		if _, err := gnmiClient.Set(testContext(t), metadataReq); err != nil {
			t.Fatalf("Unexpected error configuring nokia metadata auth: %v", err)
		}
	}
	setupUserPassword(t, dut, SuccessUsername, successPassword)
	setupUserPassword(t, dut, FailAuthenticateUsername, failPassword)
	if configureFailCliRole {
		setupUserPassword(t, dut, failAuthorizeUsername, failAuthorizePassword)
	}
	if deviations.OcAaaUserRoleLeafStringTypeUnsupported(dut) && configureFailCliRole {
		taskUserGroupCLI := fmt.Sprintf("taskgroup %v \n task read interface \n task execute interface \n usergroup %v taskgroup %v \n username %v \n group %v \n no group root-lr \n no group cisco-support", failRoleName, failRoleName, failRoleName, failAuthorizeUsername, failRoleName)
		helpers.GnmiCLIConfig(t, dut, taskUserGroupCLI)
	}
}

func formatSSHTarget(raw string) string {
	host, port, err := net.SplitHostPort(raw)
	if err == nil {
		if port == "" {
			port = strconv.Itoa(defaultSSHPort)
		}
		return net.JoinHostPort(host, port)
	}
	// Bare hostname or IPv4/IPv6 literal without port.
	host = strings.Trim(raw, "[]")
	return net.JoinHostPort(host, strconv.Itoa(defaultSSHPort))
}

// GetSSHTarget returns the host:port target for the DUT SSH service.
func GetSSHTarget(t *testing.T, dut *ondatra.DUTDevice, staticBinding bool) string {
	t.Helper()
	if staticBinding {
		f := flag.Lookup("binding")
		if f == nil {
			t.Fatal("'binding' flag not found. This is usually defined by Ondatra.")
		}
		bindingFile := f.Value.String()
		in, err := os.ReadFile(bindingFile)
		if err != nil {
			t.Fatalf("failed to read binding file: %v", err)
		}
		b := &bindpb.Binding{}
		if err := prototext.Unmarshal(in, b); err != nil {
			t.Fatalf("unable to parse binding file: %v", err)
		}
		for _, d := range b.Duts {
			if d.Id == dut.ID() {
				target := formatSSHTarget(d.GetSsh().GetTarget())
				t.Logf("Target for ssh service: %s", target)
				return target
			}
		}
		t.Fatalf("DUT %s not found in binding file", dut.ID())
		return ""
	}

	var serviceDUT interface {
		Service(string) (*tpb.Service, error)
	}

	var target string
	if err := binding.DUTAs(dut.RawAPIs().BindingDUT(), &serviceDUT); err != nil {
		t.Log("DUT does not support `Service` function, will attempt to resolve dut name field.")
		dialTarget := net.JoinHostPort(dut.Name(), strconv.Itoa(defaultSSHPort))
		resolvedTarget, resolveErr := net.ResolveTCPAddr("tcp", dialTarget)
		if resolveErr != nil {
			if args.Fqdn != nil && *args.Fqdn != "" {
				t.Logf("Failed resolving ssh target %s, will try with fqdn %q", dialTarget, *args.Fqdn)
				dialTarget = net.JoinHostPort(fmt.Sprintf("%s.%s", dut.Name(), *args.Fqdn), strconv.Itoa(defaultSSHPort))
				resolvedTarget, resolveErr = net.ResolveTCPAddr("tcp", dialTarget)
			}
			if resolveErr != nil {
				t.Fatalf("Failed resolving ssh target %s: %v", dialTarget, resolveErr)
			}
		}
		target = resolvedTarget.String()
	} else {
		dutSSHService, svcErr := serviceDUT.Service("ssh")
		if svcErr != nil {
			t.Fatal(svcErr)
		}
		target = net.JoinHostPort(dutSSHService.GetOutsideIp(), strconv.Itoa(int(dutSSHService.GetOutside())))
	}

	t.Logf("Target for ssh service: %s", target)
	return target
}

func extractRawSSHClient(c binding.SSHClient) *ssh.Client {
	v := reflect.ValueOf(c)
	if !v.IsValid() {
		return nil
	}
	for v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	sshClientType := reflect.TypeOf((*ssh.Client)(nil))
	f := v.FieldByName("Client")
	if f.IsValid() && f.CanInterface() && f.Type() == sshClientType {
		return f.Interface().(*ssh.Client)
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Field(i)
		if field.CanInterface() && field.Type() == sshClientType {
			return field.Interface().(*ssh.Client)
		}
	}
	return nil
}

func dialBindingSSHWithRetry(t *testing.T, dut *ondatra.DUTDevice, auth binding.SSHAuth, target, label string) *ssh.Client {
	t.Helper()
	for attempt := 1; attempt <= sshDialMaxAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(testContext(t), sshDialAttemptTimeout)
		bClient, bErr := dut.RawAPIs().BindingDUT().DialSSH(ctx, auth)
		cancel()
		if bErr == nil {
			t.Logf("BindingDUT().DialSSH (%s) succeeded for target %s on attempt %d", label, target, attempt)
			if raw := extractRawSSHClient(bClient); raw != nil {
				t.Logf("Successfully extracted raw ssh.Client from binding client")
				return raw
			}
			t.Logf("extractRawSSHClient failed to find *ssh.Client in binding client; falling back to direct ssh.Dial")
			_ = bClient.Close()
			return nil
		}
		t.Logf("BindingDUT().DialSSH (%s) failed for target %s (attempt %d/%d): %v", label, target, attempt, sshDialMaxAttempts, bErr)
		if status.Code(bErr) == codes.Unimplemented || strings.Contains(strings.ToLower(bErr.Error()), "unimplemented") {
			return nil
		}
		if attempt < sshDialMaxAttempts {
			sleepFn(sshDialRetryInterval)
		}
	}
	return nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForSSHOutput(buf *lockedBuffer, maxPolls int, pollInterval time.Duration, pred func(string) bool) bool {
	for i := 0; i < maxPolls; i++ {
		if pred(buf.String()) {
			return true
		}
		sleepFn(pollInterval)
	}
	return pred(buf.String())
}

func dialSSH(t *testing.T, dut *ondatra.DUTDevice, username, password, target string) (*ssh.Client, io.WriteCloser) {
	t.Helper()
	return dialSSHWithOutput(t, dut, username, password, target, nil)
}

func dialSSHWithOutput(t *testing.T, dut *ondatra.DUTDevice, username, password, target string, out io.Writer) (*ssh.Client, io.WriteCloser) {
	t.Helper()
	var conn *ssh.Client
	var err error

	privPEM, hasKey := lookupEphemeralSSHKey(dut.Name(), username)
	t.Logf("Attempting to dial SSH to %s with user %s (ephemeral key registered: %v)", target, username, hasKey)

	// Prefer ephemeral SSH key authentication over binding DialSSH when registered.
	// Never attempt password authentication for users with registered ephemeral keys.
	if hasKey {
		conn = dialBindingSSHWithRetry(t, dut, binding.KeyAuth{
			User: username,
			Key:  privPEM,
		}, target, "key")
	} else {
		// Password fallback is retained solely for legacy SetupUsers callers
		// (AccountingPrivEscalation, AccountingAuthenFailMulti, RecordSubscribeIdleTimeout).
		if password == "" {
			t.Fatalf("No ephemeral SSH key registered and no password provided for user %q on DUT %q", username, dut.Name())
		}
		conn = dialBindingSSHWithRetry(t, dut, binding.PasswordAuth{
			User:     username,
			Password: password,
		}, target, "password")
	}

	// Final fallback to direct ssh.Dial (key-only when an ephemeral SSH key is
	// registered; password/keyboard-interactive only for legacy password users).
	if conn == nil {
		var authMethods []ssh.AuthMethod
		if hasKey {
			signer, parseErr := ssh.ParsePrivateKey(privPEM)
			if parseErr != nil {
				t.Fatalf("Failed parsing registered ephemeral SSH private key for %q: %v", username, parseErr)
			}
			authMethods = append(authMethods, ssh.PublicKeys(signer))
		} else {
			authMethods = append(authMethods,
				ssh.Password(password),
				ssh.KeyboardInteractive(
					func(_, _ string, questions []string, _ []bool) ([]string, error) {
						answers := make([]string, len(questions))
						for i := range answers {
							answers[i] = password
						}
						return answers, nil
					},
				),
			)
		}
		cfg := &ssh.ClientConfig{
			User:            username,
			Auth:            authMethods,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), // lgtm[go/insecure-hostkeycallback]
			Timeout:         120 * time.Second,
		}
		for attempt := 1; attempt <= sshDialMaxAttempts; attempt++ {
			conn, err = ssh.Dial("tcp", target, cfg)
			if err == nil {
				break
			}
			t.Logf("Direct ssh.Dial failed for target %s (attempt %d/%d): %v", target, attempt, sshDialMaxAttempts, err)
			if attempt < sshDialMaxAttempts {
				sleepFn(sshDialRetryInterval)
			}
		}
		if err != nil {
			t.Fatalf("Got unexpected error dialing ssh target %s, error: %v", target, err)
		}
	}

	sess, err := conn.NewSession()
	if err != nil {
		t.Fatalf("Failed creating ssh session, error: %s", err)
	}
	if out != nil {
		sess.Stdout = out
		sess.Stderr = out
	}

	w, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}

	term := ssh.TerminalModes{
		ssh.ECHO:          0,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}

	if err := sess.RequestPty("xterm", 40, 80, term); err != nil {
		t.Fatal(err)
	}

	if err := sess.Shell(); err != nil {
		t.Fatal(err)
	}

	return conn, w
}

func getHostPortInfo(t *testing.T, addr string) (string, uint32) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("Failed splitting host and port for %q: %v", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("Failed parsing port %q from %q: %v", portStr, addr, err)
	}
	if port < 0 || port > 65535 {
		t.Fatalf("Port %d from %q is outside valid TCP/UDP range", port, addr)
	}
	return host, uint32(port)
}

func captureSSHSessionEndpoints(t *testing.T, sshConn *ssh.Client) (localIP string, localPort uint32, remoteIP string, remotePort uint32) {
	t.Helper()
	if sshConn == nil {
		return "", 0, "", 0
	}
	if sshConn.RemoteAddr() != nil {
		if h, p, err := net.SplitHostPort(sshConn.RemoteAddr().String()); err == nil {
			if portNum, pErr := strconv.Atoi(p); pErr == nil && portNum > 0 && portNum <= 65535 {
				localIP, localPort = h, uint32(portNum)
			}
		}
	}
	if sshConn.LocalAddr() != nil {
		if h, p, err := net.SplitHostPort(sshConn.LocalAddr().String()); err == nil {
			if portNum, pErr := strconv.Atoi(p); pErr == nil && portNum > 0 && portNum <= 65535 {
				remoteIP, remotePort = h, uint32(portNum)
			}
		}
	}
	t.Logf("Captured SSH socket 5-tuple (DUT perspective): local=%s:%d remote=%s:%d", localIP, localPort, remoteIP, remotePort)
	return localIP, localPort, remoteIP, remotePort
}

// SendSuccessCliCommand runs a permitted CLI command over SSH and returns the
// expected accounting record(s).
func SendSuccessCliCommand(t *testing.T, dut *ondatra.DUTDevice, staticBinding bool) []*acctzpb.RecordResponse {
	t.Helper()
	target := GetSSHTarget(t, dut, staticBinding)

	outBuf := &lockedBuffer{}
	sshConn, w := dialSSHWithOutput(t, dut, SuccessUsername, successPassword, target, outBuf)
	localIP, localPort, remoteIP, remotePort := captureSSHSessionEndpoints(t, sshConn)
	defer func() {
		sleepFn(3 * time.Second)
		if err := sshConn.Close(); err != nil {
			t.Logf("Error closing tcp(ssh) connection, will ignore, error: %s", err)
		}
		if out := strings.TrimSpace(outBuf.String()); out != "" {
			t.Logf("Permitted CLI command SSH output:\n%s", out)
		}
	}()

	// Wait briefly for initial CLI banner/prompt before sending the command.
	if !waitForSSHOutput(outBuf, 10, 250*time.Millisecond, func(s string) bool { return len(s) > 0 }) {
		t.Logf("Timed out waiting for initial SSH CLI prompt for %q; proceeding to send %q", SuccessUsername, successCliCommand)
	}
	beforeLen := len(outBuf.String())

	if _, err := w.Write([]byte(fmt.Sprintf("%s\n", successCliCommand))); err != nil {
		t.Fatalf("Failed sending cli command, error: %s", err)
	}
	if !waitForSSHOutput(outBuf, 15, 300*time.Millisecond, func(s string) bool { return len(s) > beforeLen+len(successCliCommand) }) {
		t.Logf("Timed out waiting for SSH CLI command %q output; captured tail: %q", successCliCommand, strings.TrimSpace(outBuf.String()[beforeLen:]))
	}

	return []*acctzpb.RecordResponse{{
		ServiceRequest: &acctzpb.RecordResponse_CmdService{
			CmdService: &acctzpb.CommandService{
				ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_CLI,
				Cmd:         successCliCommand,
				Authz: &acctzpb.AuthzDetail{
					Status: acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
				},
			},
		},
		SessionInfo: &acctzpb.SessionInfo{
			Status:        acctzpb.SessionInfo_SESSION_STATUS_OPERATION,
			LocalAddress:  localIP,
			LocalPort:     localPort,
			RemoteAddress: remoteIP,
			RemotePort:    remotePort,
			IpProto:       ipProto,
			Authn: &acctzpb.AuthnDetail{
				Type:   acctzpb.AuthnDetail_AUTHN_TYPE_SSHKEY,
				Status: acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS,
			},
			User: &acctzpb.UserDetail{
				Identity: SuccessUsername,
			},
		},
	}}
}

// SendFailCliCommand runs a denied CLI command over SSH as the restricted user
// and returns the expected accounting record(s).
func SendFailCliCommand(t *testing.T, dut *ondatra.DUTDevice, staticBinding bool) []*acctzpb.RecordResponse {
	t.Helper()
	target := GetSSHTarget(t, dut, staticBinding)

	var failUser, failPass string
	if dut.Vendor() == ondatra.ARISTA || dut.Vendor() == ondatra.NOKIA || dut.Vendor() == ondatra.CISCO {
		failUser = failAuthorizeUsername
		failPass = failAuthorizePassword
	} else if _, hasKey := lookupEphemeralSSHKey(dut.Name(), failAuthorizeUsername); hasKey {
		failUser = failAuthorizeUsername
		failPass = failAuthorizePassword
	} else {
		failUser = FailAuthenticateUsername
		failPass = failAuthenticatePassword
	}

	outBuf := &lockedBuffer{}
	sshConn, w := dialSSHWithOutput(t, dut, failUser, failPass, target, outBuf)
	localIP, localPort, remoteIP, remotePort := captureSSHSessionEndpoints(t, sshConn)
	defer func() {
		sleepFn(3 * time.Second)
		if err := sshConn.Close(); err != nil {
			t.Logf("Error closing tcp(ssh) connection, will ignore, error: %s", err)
		}
		if out := strings.TrimSpace(outBuf.String()); out != "" {
			t.Logf("Denied CLI command SSH output:\n%s", out)
		}
	}()

	if !waitForSSHOutput(outBuf, 10, 250*time.Millisecond, func(s string) bool { return len(s) > 0 }) {
		t.Logf("Timed out waiting for initial SSH CLI prompt for %q; proceeding to send %q", failUser, failCliCommand)
	}
	beforeLen := len(outBuf.String())

	if _, err := w.Write([]byte(fmt.Sprintf("%s\n", failCliCommand))); err != nil {
		t.Fatalf("Failed sending cli command, error: %s", err)
	}
	if !waitForSSHOutput(outBuf, 15, 300*time.Millisecond, func(s string) bool { return len(s) > beforeLen }) {
		t.Logf("Timed out waiting for denied SSH CLI command %q output", failCliCommand)
	}

	authzStatus := acctzpb.AuthzDetail_AUTHZ_STATUS_DENY
	if deviations.AcctzRecordsAuthzStatusDenyUnsupported(dut) {
		authzStatus = acctzpb.AuthzDetail_AUTHZ_STATUS_UNSPECIFIED
	}

	return []*acctzpb.RecordResponse{{
		ServiceRequest: &acctzpb.RecordResponse_CmdService{
			CmdService: &acctzpb.CommandService{
				ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_CLI,
				Cmd:         failCliCommand,
				Authz: &acctzpb.AuthzDetail{
					Status: authzStatus,
				},
			},
		},
		SessionInfo: &acctzpb.SessionInfo{
			Status:        acctzpb.SessionInfo_SESSION_STATUS_OPERATION,
			LocalAddress:  localIP,
			LocalPort:     localPort,
			RemoteAddress: remoteIP,
			RemotePort:    remotePort,
			IpProto:       ipProto,
			Authn: &acctzpb.AuthnDetail{
				Type:   acctzpb.AuthnDetail_AUTHN_TYPE_SSHKEY,
				Status: acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS,
			},
			User: &acctzpb.UserDetail{
				Identity: failUser,
				Role:     failRoleName,
			},
		},
	}}
}

func resolveShellCommandSession(dut *ondatra.DUTDevice) (username, password string, nokiaDropToBash bool) {
	username = SuccessUsername
	password = successPassword
	if dut.Vendor() == ondatra.NOKIA {
		if _, hasKey := lookupEphemeralSSHKey(dut.Name(), SuccessUsername); hasKey {
			// On mTLS/hardened devices, reuse the ephemeral SSH-key test user
			// (zero passwords, zero mutation to production linuxadmin) and enter
			// bash from sr_cli before executing the shell command.
			return SuccessUsername, "", true
		}
		// Legacy password-based fallback when SetupNonGRPCUsers was not used.
		return "linuxadmin", "NokiaSrl1!", false
	}
	return username, password, false
}

// SendShellCommand runs a permitted shell command over SSH and returns the
// expected accounting record(s).
func SendShellCommand(t *testing.T, dut *ondatra.DUTDevice, staticBinding bool) []*acctzpb.RecordResponse {
	t.Helper()
	target := GetSSHTarget(t, dut, staticBinding)

	shellUsername, shellPassword, nokiaDropToBash := resolveShellCommandSession(dut)

	outBuf := &lockedBuffer{}
	sshConn, w := dialSSHWithOutput(t, dut, shellUsername, shellPassword, target, outBuf)
	localIP, localPort, remoteIP, remotePort := captureSSHSessionEndpoints(t, sshConn)
	defer func() {
		sleepFn(3 * time.Second)
		if err := sshConn.Close(); err != nil {
			t.Logf("Error closing tcp(ssh) connection, will ignore, error: %s", err)
		}
		if out := strings.TrimSpace(outBuf.String()); out != "" {
			t.Logf("Shell session SSH output:\n%s", out)
		}
	}()

	if nokiaDropToBash {
		// Wait for sr_cli prompt before entering bash so neither command is
		// dropped during CLI startup.
		if !waitForSSHOutput(outBuf, 20, 400*time.Millisecond, func(s string) bool {
			return strings.Contains(s, "--{") || strings.Contains(s, "#") || strings.Contains(s, ">")
		}) {
			t.Log("Timed out waiting for Nokia sr_cli prompt; proceeding to send bash")
		}
		beforeBashLen := len(outBuf.String())
		if _, err := w.Write([]byte("bash\n")); err != nil {
			t.Fatalf("Failed entering Nokia bash shell, error: %s", err)
		}
		if !waitForSSHOutput(outBuf, 25, 300*time.Millisecond, func(s string) bool {
			tail := s[beforeBashLen:]
			return strings.Contains(tail, "$")
		}) {
			t.Logf("Timed out waiting for Nokia bash '$' prompt; captured tail: %q", strings.TrimSpace(outBuf.String()[beforeBashLen:]))
		}
	}

	beforeCmdLen := len(outBuf.String())
	if _, err := w.Write([]byte(fmt.Sprintf("%s\n", shellCommand))); err != nil {
		t.Fatalf("Failed sending shell command, error: %s", err)
	}
	if !waitForSSHOutput(outBuf, 15, 300*time.Millisecond, func(s string) bool {
		return strings.Contains(s[beforeCmdLen:], "Linux")
	}) {
		t.Logf("Timed out waiting for shell command %q output containing \"Linux\"; captured tail: %q", shellCommand, strings.TrimSpace(outBuf.String()[beforeCmdLen:]))
	}

	if nokiaDropToBash {
		// Exit bash cleanly back to sr_cli so the subshell exits before SSH closes.
		_, _ = w.Write([]byte("exit\n"))
		sleepFn(1 * time.Second)
	}

	return []*acctzpb.RecordResponse{{
		ServiceRequest: &acctzpb.RecordResponse_CmdService{
			CmdService: &acctzpb.CommandService{
				ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_SHELL,
				Cmd:         shellCommand,
				Authz: &acctzpb.AuthzDetail{
					Status: acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
				},
			},
		},
		SessionInfo: &acctzpb.SessionInfo{
			Status:        acctzpb.SessionInfo_SESSION_STATUS_OPERATION,
			LocalAddress:  localIP,
			LocalPort:     localPort,
			RemoteAddress: remoteIP,
			RemotePort:    remotePort,
			IpProto:       ipProto,
			Authn: &acctzpb.AuthnDetail{
				Type:   acctzpb.AuthnDetail_AUTHN_TYPE_SSHKEY,
				Status: acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS,
			},
			User: &acctzpb.UserDetail{
				Identity: shellUsername,
			},
		},
	}}
}

func enableAccountingStartStop(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	var cliCommand string
	switch dut.Vendor() {
	case ondatra.CISCO:
		cliCommand = "aaa accounting commands default start-stop local"
	case ondatra.ARISTA:
		cliCommand = "aaa accounting commands all default start-stop logging"
	}
	if cliCommand != "" {
		helpers.GnmiCLIConfig(t, dut, cliCommand)
	}
}

func configureRegularUser(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	auth := &oc.System_Aaa_Authentication{}
	u := auth.GetOrCreateUser(privEscUsername)
	u.SetRole(oc.UnionString("network-operator"))
	ondatragnmi.Update(t, dut, ondatragnmi.OC().System().Aaa().Authentication().Config(), auth)
	t.Logf("Created user %s with role network-operator", privEscUsername)
}

func configureEnableAuth(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		helpers.GnmiCLIConfig(t, dut, "aaa authentication enable default local\nenable password acctzEnable")
		setupUserPassword(t, dut, privEscUsername, privEscPassword)
	case ondatra.CISCO:
		helpers.GnmiCLIConfig(t, dut, "aaa authentication enable default local\nenable secret acctzEnable")
	}
}

// SendPrivEscalation attempts privilege escalation over SSH and returns the
// expected accounting record(s) for ACCTZ-9.1.
func SendPrivEscalation(t *testing.T, dut *ondatra.DUTDevice, staticBinding bool, expectPass bool) []*acctzpb.RecordResponse {
	t.Helper()
	target := GetSSHTarget(t, dut, staticBinding)
	var records []*acctzpb.RecordResponse

	enableAccountingStartStop(t, dut)
	configureRegularUser(t, dut)
	configureEnableAuth(t, dut)

	var user, password string
	var recordStatus acctzpb.AuthnDetail_AuthnStatus
	if expectPass {
		user = SuccessUsername
		password = successPassword
		recordStatus = acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS
	} else {
		user = privEscUsername
		password = privEscPassword
		recordStatus = acctzpb.AuthnDetail_AUTHN_STATUS_FAIL
	}

	sshConn, w := dialSSH(t, dut, user, password, target)
	remoteIP, remotePort := getHostPortInfo(t, sshConn.LocalAddr().String())
	localIP, localPort := getHostPortInfo(t, target)
	defer func() {
		sleepFn(6 * time.Second)
		if err := sshConn.Close(); err != nil {
			t.Logf("Error closing tcp(ssh) connection, will ignore, error: %s", err)
		}
	}()

	privEscCmd := getPrivEscalationCommand(dut)
	if _, err := w.Write([]byte(privEscCmd + "\n")); err != nil {
		t.Fatalf("Failed sending privilege escalation command, error: %s", err)
	}

	sleepFn(2 * time.Second)

	if _, err := w.Write([]byte("wrongpassword\n")); err != nil {
		t.Fatalf("Failed sending privilege escalation password, error: %s", err)
	}

	switch dut.Vendor() {
	case ondatra.ARISTA:
		records = append(records, &acctzpb.RecordResponse{
			ServiceRequest: &acctzpb.RecordResponse_CmdService{
				CmdService: &acctzpb.CommandService{
					ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_CLI,
				},
			},
			SessionInfo: &acctzpb.SessionInfo{
				Status:        acctzpb.SessionInfo_SESSION_STATUS_ENABLE,
				LocalAddress:  localIP,
				LocalPort:     localPort,
				RemoteAddress: remoteIP,
				RemotePort:    remotePort,
				IpProto:       ipProto,
				Authn: &acctzpb.AuthnDetail{
					Type:   acctzpb.AuthnDetail_AUTHN_TYPE_PASSWORD,
					Status: recordStatus,
				},
				User: &acctzpb.UserDetail{
					Identity: user,
				},
			},
		})
	case ondatra.CISCO:
		records = append(records, &acctzpb.RecordResponse{
			ServiceRequest: &acctzpb.RecordResponse_CmdService{
				CmdService: &acctzpb.CommandService{
					ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_CLI,
				},
			},
			SessionInfo: &acctzpb.SessionInfo{
				Status:        acctzpb.SessionInfo_SESSION_STATUS_OPERATION,
				LocalAddress:  localIP,
				LocalPort:     localPort,
				RemoteAddress: remoteIP,
				RemotePort:    remotePort,
				IpProto:       ipProto,
				User: &acctzpb.UserDetail{
					Identity: user,
					Role:     "root-lr, cisco-support",
				},
			},
		})
	default:
		records = append(records, &acctzpb.RecordResponse{
			ServiceRequest: &acctzpb.RecordResponse_CmdService{
				CmdService: &acctzpb.CommandService{
					ServiceType: acctzpb.CommandService_CMD_SERVICE_TYPE_CLI,
				},
			},
			SessionInfo: &acctzpb.SessionInfo{
				Status:        acctzpb.SessionInfo_SESSION_STATUS_ENABLE,
				LocalAddress:  localIP,
				LocalPort:     localPort,
				RemoteAddress: remoteIP,
				RemotePort:    remotePort,
				IpProto:       ipProto,
				Authn: &acctzpb.AuthnDetail{
					Type:   acctzpb.AuthnDetail_AUTHN_TYPE_PASSWORD,
					Status: acctzpb.AuthnDetail_AUTHN_STATUS_FAIL,
				},
				User: &acctzpb.UserDetail{
					Identity: user,
				},
			},
		})
	}

	return records
}

func getPrivEscalationCommand(dut *ondatra.DUTDevice) string {
	switch dut.Vendor() {
	case ondatra.ARISTA, ondatra.CISCO:
		return "configure terminal"
	default:
		return ""
	}
}

// MTLSAuthzSession tracks the cleaned baseline gNSI Authz policy captured
// prior to running mTLS gRPC accounting tests and provides idempotent restore.
type MTLSAuthzSession struct {
	baselinePolicyJSON string
	baselineVersion    string
	baselineCreatedOn  uint64
	baselinePolicyMap  map[string]any
	hadNoInitialPolicy bool

	mu       sync.Mutex
	mutated  bool
	restored bool
}

func (s *MTLSAuthzSession) markMutated() {
	s.mu.Lock()
	s.mutated = true
	s.restored = false
	s.mu.Unlock()
}

func (s *MTLSAuthzSession) markRestored() {
	s.mu.Lock()
	s.restored = true
	s.mu.Unlock()
}

func (s *MTLSAuthzSession) restore(t *testing.T, dut *ondatra.DUTDevice) error {
	t.Helper()
	s.mu.Lock()
	if !s.mutated || s.restored {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	baseCtx := context.WithoutCancel(testContext(t))
	gnsiClients, err := dialGNSIErr(baseCtx, dut)
	if err != nil {
		return fmt.Errorf("dialing gNSI Authz to restore baseline policy: %w", err)
	}
	authzClient := gnsiClients.Authz()
	restoreVer := s.baselineVersion
	if err := rotateAuthzPolicy(t, authzClient, s.baselinePolicyJSON, restoreVer, s.baselineCreatedOn, true); err != nil {
		if code := status.Code(err); code == codes.AlreadyExists || code == codes.InvalidArgument {
			fallbackVer := fmt.Sprintf("%s-restore-%d", s.baselineVersion, time.Now().UnixNano())
			fallbackCreatedOn := max(s.baselineCreatedOn+1, uint64(time.Now().Unix()))
			t.Logf("Restoring baseline gNSI Authz policy with version %q returned %s; retrying with fallback version %q (created_on=%d)", restoreVer, code, fallbackVer, fallbackCreatedOn)
			if retryErr := rotateAuthzPolicy(t, authzClient, s.baselinePolicyJSON, fallbackVer, fallbackCreatedOn, true); retryErr != nil {
				return retryErr
			}
			restoreVer = fallbackVer
		} else {
			return err
		}
	}
	s.markRestored()
	t.Logf("Restored baseline gNSI Authz policy (version=%q)", restoreVer)
	return nil
}

func rotateAuthzPolicyAttempt(baseCtx context.Context, authzClient authzpb.AuthzClient, policyJSON, version string, createdOn uint64, forceOverwrite bool) error {
	ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
	defer cancel()

	stream, err := authzClient.Rotate(ctx)
	if err != nil {
		return err
	}
	uploadReq := &authzpb.RotateAuthzRequest{
		RotateRequest: &authzpb.RotateAuthzRequest_UploadRequest{
			UploadRequest: &authzpb.UploadRequest{
				Version:   version,
				CreatedOn: createdOn,
				Policy:    policyJSON,
			},
		},
		ForceOverwrite: forceOverwrite,
	}
	recvErrFn := func() error {
		_, recvErr := stream.Recv()
		return recvErr
	}
	if err := stream.Send(uploadReq); err != nil {
		return extractSendEOFStatus(recvErrFn, err)
	}
	if _, err := stream.Recv(); err != nil {
		return err
	}
	finalizeReq := &authzpb.RotateAuthzRequest{
		RotateRequest: &authzpb.RotateAuthzRequest_FinalizeRotation{
			FinalizeRotation: &authzpb.FinalizeRequest{},
		},
	}
	if err := stream.Send(finalizeReq); err != nil {
		return extractSendEOFStatus(recvErrFn, err)
	}
	if err := stream.CloseSend(); err != nil {
		return err
	}
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func rotateAuthzPolicy(t testing.TB, authzClient authzpb.AuthzClient, policyJSON, version string, createdOn uint64, forceOverwrite bool) error {
	t.Helper()
	baseCtx := context.WithoutCancel(testContext(t))
	var lastErr error
	for attempt := 1; attempt <= rotateMaxAttempts; attempt++ {
		lastErr = rotateAuthzPolicyAttempt(baseCtx, authzClient, policyJSON, version, createdOn, forceOverwrite)
		if lastErr == nil {
			return nil
		}
		if status.Code(lastErr) != codes.Unavailable || attempt == rotateMaxAttempts {
			return lastErr
		}
		backoff := retryBackoff(attempt)
		t.Logf("gNSI Authz.Rotate returned Unavailable (attempt %d/%d), retrying in %v: %v", attempt, rotateMaxAttempts, backoff, lastErr)
		sleepFn(backoff)
	}
	return lastErr
}

func decodeJSONObject(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("JSON policy decoded to nil object")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("unexpected trailing data after JSON policy object: %v", err)
	}
	return obj, nil
}

func cloneJSONMap(src map[string]any) (map[string]any, error) {
	data, err := json.Marshal(src)
	if err != nil {
		return nil, err
	}
	return decodeJSONObject(string(data))
}

func parseAndCleanBaselineAuthzPolicy(rawJSON string) (cleanedJSON string, normalizedMap map[string]any, hadStale bool, err error) {
	if strings.TrimSpace(rawJSON) == "" {
		baseMap := map[string]any{
			"name": mtlsBaselinePolicyName,
			"allow_rules": []any{
				map[string]any{
					"name": "allow_all",
					"source": map[string]any{
						"principals": []string{"*"},
					},
					"request": map[string]any{},
				},
			},
		}
		b, mErr := json.Marshal(baseMap)
		if mErr != nil {
			return "", nil, false, mErr
		}
		baseMap["deny_rules"] = []any{}
		return string(b), baseMap, false, nil
	}

	policyMap, err := decodeJSONObject(rawJSON)
	if err != nil {
		return "", nil, false, fmt.Errorf("failed parsing baseline gNSI Authz policy JSON: %w", err)
	}

	rawDeny, hasDeny := policyMap["deny_rules"]
	var cleanedDeny []any
	if hasDeny && rawDeny != nil {
		denySlice, ok := rawDeny.([]any)
		if !ok {
			return "", nil, false, fmt.Errorf("baseline gNSI Authz policy deny_rules has unexpected type %T", rawDeny)
		}
		cleanedDeny = make([]any, 0, len(denySlice))
		for _, entry := range denySlice {
			if ruleMap, ok := entry.(map[string]any); ok {
				if name, _ := ruleMap["name"].(string); name == mtlsDenyRuleName {
					hadStale = true
					continue
				}
			}
			cleanedDeny = append(cleanedDeny, entry)
		}
	} else {
		cleanedDeny = []any{}
	}

	if hadStale {
		if len(cleanedDeny) == 0 {
			delete(policyMap, "deny_rules")
		} else {
			policyMap["deny_rules"] = cleanedDeny
		}
		b, mErr := json.Marshal(policyMap)
		if mErr != nil {
			return "", nil, true, fmt.Errorf("failed marshaling cleaned baseline gNSI Authz policy: %w", mErr)
		}
		cleanedJSON = string(b)
	} else {
		cleanedJSON = rawJSON
	}

	policyMap["deny_rules"] = cleanedDeny
	return cleanedJSON, policyMap, hadStale, nil
}

func buildMTLSDenyPolicyJSON(baselineMap map[string]any, denyPaths []string) (string, error) {
	cloned, err := cloneJSONMap(baselineMap)
	if err != nil {
		return "", fmt.Errorf("failed cloning baseline gNSI Authz policy: %w", err)
	}

	var existingDeny []any
	if rawDeny, ok := cloned["deny_rules"]; ok && rawDeny != nil {
		slice, ok := rawDeny.([]any)
		if !ok {
			return "", fmt.Errorf("cloned baseline policy deny_rules has unexpected type %T", rawDeny)
		}
		existingDeny = slice
	}

	denyRule := map[string]any{
		"name": mtlsDenyRuleName,
		"source": map[string]any{
			"principals": []string{"*"},
		},
		"request": map[string]any{
			"paths": denyPaths,
		},
	}
	cloned["deny_rules"] = append(existingDeny, denyRule)

	b, err := json.Marshal(cloned)
	if err != nil {
		return "", fmt.Errorf("failed marshaling temporary deny gNSI Authz policy: %w", err)
	}
	return string(b), nil
}

// PrepareMTLSAuthz captures the DUT's current gNSI Authz policy (synthesizing
// a clean allow-all baseline if none is installed), applies any vendor-specific
// prerequisites needed for mTLS gRPC accounting tests, strips any stale test
// deny rule from a previous interrupted run, and registers an idempotent
// t.Cleanup handler before performing any mutation.
func PrepareMTLSAuthz(t *testing.T, dut *ondatra.DUTDevice) *MTLSAuthzSession {
	t.Helper()
	if dut.Vendor() == ondatra.CISCO {
		// Capture pre-test gRPC accounting queue-size baseline and restore it in t.Cleanup.
		grpcBaseline := captureCiscoGRPCQueueBaseline(t, dut)
		if !grpcBaseline.captured {
			t.Fatal("Failed capturing Cisco pre-test gRPC baseline via show running-config grpc; refusing to mutate DUT without restorable baseline")
		}
		t.Cleanup(func() {
			if restoreCfg := buildCiscoGRPCQueueRestoreConfig(grpcBaseline); restoreCfg != "" {
				if cliErr := gnmiCLIConfigWithRetryErr(t, dut, restoreCfg); cliErr != nil {
					t.Errorf("Failed restoring Cisco gRPC accounting queue-size baseline: %v", cliErr)
				}
			}
		})
		// Increase gRPC accounting queue size to avoid record loss during test execution.
		gnmiCLIConfigWithRetry(t, dut, "grpc\n aaa accounting queue-size 512\n")
	}

	authzClient := dut.RawAPIs().GNSI(t).Authz()

	ctx, cancel := context.WithTimeout(testContext(t), rotateAttemptTimeout)
	resp, err := authzClient.Get(ctx, &authzpb.GetRequest{})
	cancel()

	var origPolicyJSON string
	var origVersion string
	var origCreatedOn uint64
	var hadNoInitialPolicy bool

	switch {
	case err == nil:
		origPolicyJSON = resp.GetPolicy()
		origVersion = resp.GetVersion()
		origCreatedOn = resp.GetCreatedOn()
		if origVersion == "" {
			origVersion = fmt.Sprintf("acctz-fp-baseline-%d", time.Now().UnixNano())
		}
		if origCreatedOn == 0 {
			origCreatedOn = uint64(time.Now().Unix())
		}
	case status.Code(err) == codes.FailedPrecondition:
		hadNoInitialPolicy = true
		origVersion = fmt.Sprintf("acctz-fp-baseline-%d", time.Now().UnixNano())
		origCreatedOn = uint64(time.Now().Unix())
		t.Logf("No gNSI Authz policy currently installed (FailedPrecondition); synthesizing clean allow-all baseline policy %q", mtlsBaselinePolicyName)
	default:
		t.Fatalf("Failed getting baseline gNSI Authz policy: %v", err)
	}

	cleanedJSON, normalizedMap, hadStale, err := parseAndCleanBaselineAuthzPolicy(origPolicyJSON)
	if err != nil {
		t.Fatalf("Failed preparing baseline gNSI Authz policy: %v", err)
	}

	sess := &MTLSAuthzSession{
		baselinePolicyJSON: cleanedJSON,
		baselineVersion:    origVersion,
		baselineCreatedOn:  origCreatedOn,
		baselinePolicyMap:  normalizedMap,
		hadNoInitialPolicy: hadNoInitialPolicy,
	}

	// Register idempotent restore cleanup before any Authz mutation.
	t.Cleanup(func() {
		if restoreErr := sess.restore(t, dut); restoreErr != nil {
			t.Errorf("Failed restoring baseline gNSI Authz policy in cleanup: %v", restoreErr)
		}
	})

	if hadStale {
		t.Logf("Stripped stale %q rule from baseline gNSI Authz policy; rotating cleaned baseline before test", mtlsDenyRuleName)
		sess.markMutated()
		if err := rotateAuthzPolicy(t, authzClient, sess.baselinePolicyJSON, sess.baselineVersion, sess.baselineCreatedOn, true); err != nil {
			t.Fatalf("Failed rotating cleaned baseline gNSI Authz policy: %v", err)
		}
		sess.markRestored()
	}

	return sess
}

func buildMTLSGRPCWantRecord(serviceType acctzpb.GrpcService_GrpcServiceType, rpcName string, authzStatus acctzpb.AuthzDetail_AuthzStatus, payload *anypb.Any) *acctzpb.RecordResponse {
	grpcSvc := &acctzpb.GrpcService{
		ServiceType: serviceType,
		RpcName:     rpcName,
		Authz: &acctzpb.AuthzDetail{
			Status: authzStatus,
		},
	}
	if payload != nil {
		grpcSvc.Payload = &acctzpb.GrpcService_ProtoVal{
			ProtoVal: payload,
		}
	}
	return &acctzpb.RecordResponse{
		ServiceRequest: &acctzpb.RecordResponse_GrpcService{
			GrpcService: grpcSvc,
		},
		SessionInfo: &acctzpb.SessionInfo{
			Status:  acctzpb.SessionInfo_SESSION_STATUS_ONCE,
			IpProto: ipProto,
			Authn: &acctzpb.AuthnDetail{
				Type:   acctzpb.AuthnDetail_AUTHN_TYPE_TLSCERT,
				Status: acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS,
			},
			User: &acctzpb.UserDetail{},
		},
	}
}

// SendMTLSPreBoundarySentinelRPC executes a read-only mTLS gRPC RPC
// (gNMI.Capabilities) without username/password metadata so an accounting
// record exists strictly before the partial-subscription timestamp boundary.
func SendMTLSPreBoundarySentinelRPC(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	gnmiClient := dut.RawAPIs().GNMI(t)
	ctx, cancel := context.WithTimeout(testContext(t), rotateAttemptTimeout)
	defer cancel()
	if _, err := gnmiClient.Capabilities(ctx, &gnmipb.CapabilityRequest{}); err != nil {
		t.Fatalf("Pre-boundary sentinel gNMI.Capabilities failed: %v", err)
	}
}

// SendMTLSGRPCRPCs sends permitted (Phase 1) and denied (Phase 2, via a surgical
// temporary gNSI Authz deny rule) read-only gRPC RPCs over plain mTLS contexts
// without username/password metadata, then immediately restores the cleaned
// baseline gNSI Authz policy.
//
// Phase 1 executes gNMI.Capabilities, arg-bearing unary gNMI.Get
// (/system/config/hostname), unary gNOI.System.Time, gNSI.Authz.Get, and where
// supported gRIBI.Get and P4RT.Capabilities uniformly across all vendors.
// Phase 2 denies only the safe read-only paths (never /gnmi.gNMI/Get,
// /gnmi.gNMI/Set, /gnmi.gNMI/Subscribe, /gnsi.authz.v1.Authz/Rotate, or
// /gnsi.acctz.v1.AcctzStream/RecordSubscribe).
func SendMTLSGRPCRPCs(t *testing.T, dut *ondatra.DUTDevice, sess *MTLSAuthzSession) []*acctzpb.RecordResponse {
	t.Helper()
	if sess == nil {
		t.Fatal("MTLSAuthzSession must not be nil; call PrepareMTLSAuthz first")
	}

	gnmiClient := dut.RawAPIs().GNMI(t)
	gnoiSystemClient := dut.RawAPIs().GNOI(t).System()
	authzClient := dut.RawAPIs().GNSI(t).Authz()

	includeGribi := !deviations.GribiRecordsUnsupported(dut)
	includeP4RT := !deviations.P4RTCapabilitiesUnsupported(dut)

	var gribiClient gribipb.GRIBIClient
	if includeGribi {
		gribiClient = dut.RawAPIs().GRIBI(t)
	}
	var p4rtClient p4pb.P4RuntimeClient
	if includeP4RT {
		p4rtClient = dut.RawAPIs().P4RT(t)
	}

	baseCtx := testContext(t)
	var records []*acctzpb.RecordResponse

	// Phase 1: Permitted RPCs under baseline policy with plain mTLS context (no metadata).
	gnmiReq := &gnmipb.CapabilityRequest{}
	gnmiPayload, err := anypb.New(gnmiReq)
	if err != nil {
		t.Fatalf("Failed creating gNMI capability anypb payload: %v", err)
	}
	if err := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := gnmiClient.Capabilities(ctx, gnmiReq)
		return rpcErr
	}(); err != nil {
		t.Fatalf("Phase 1 permitted gNMI Capabilities failed: %v", err)
	}
	records = append(records, buildMTLSGRPCWantRecord(
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNMI,
		gnmiCapabilitiesPath,
		acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
		gnmiPayload,
	))
	sleepFn(interRPCSpacing)

	// Arg-bearing unary gNMI.Get (/system/config/hostname, Type=CONFIG) exercised
	// uniformly across all vendors to validate request-argument payload accounting
	// without denying gNMI.Get in Phase 2 (CONFIG is required for cross-vendor
	// compatibility including Junos EVO, which restricts gNMI.Get to CONFIG).
	gnmiGetReq := &gnmipb.GetRequest{
		Path: []*gnmipb.Path{{
			Origin: "openconfig",
			Elem: []*gnmipb.PathElem{
				{Name: "system"},
				{Name: "config"},
				{Name: "hostname"},
			},
		}},
		Type:     gnmipb.GetRequest_CONFIG,
		Encoding: gnmipb.Encoding_JSON_IETF,
	}
	gnmiGetPayload, err := anypb.New(gnmiGetReq)
	if err != nil {
		t.Fatalf("Failed creating gNMI Get anypb payload: %v", err)
	}
	if err := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := gnmiClient.Get(ctx, gnmiGetReq)
		return rpcErr
	}(); err != nil {
		// On platforms whose OpenConfig config datastore starts empty (e.g.
		// Junos EVO or IOS-XR with CLI-only hostname), gNMI.Get(CONFIG) is
		// still permitted by gNSI Authz and accounted by gNSI Acctz while
		// returning codes.NotFound.
		if status.Code(err) != codes.NotFound {
			t.Fatalf("Phase 1 permitted gNMI Get (/system/config/hostname) failed: %v", err)
		}
		t.Logf("Phase 1 permitted gNMI Get (/system/config/hostname) returned NotFound (unconfigured OC leaf; RPC still permitted for accounting): %v", err)
	}
	records = append(records, buildMTLSGRPCWantRecord(
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNMI,
		gnmiGetPath,
		acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
		gnmiGetPayload,
	))
	sleepFn(interRPCSpacing)

	// Unary gNOI System.Time exercised uniformly across all vendors.
	timeReq := &systempb.TimeRequest{}
	timePayload, err := anypb.New(timeReq)
	if err != nil {
		t.Fatalf("Failed creating gNOI Time anypb payload: %v", err)
	}
	if err := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := gnoiSystemClient.Time(ctx, timeReq)
		return rpcErr
	}(); err != nil {
		t.Fatalf("Phase 1 permitted gNOI Time failed: %v", err)
	}
	records = append(records, buildMTLSGRPCWantRecord(
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNOI,
		gnoiTimePath,
		acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
		timePayload,
	))
	sleepFn(interRPCSpacing)

	authzGetReq := &authzpb.GetRequest{}
	authzPayload, err := anypb.New(authzGetReq)
	if err != nil {
		t.Fatalf("Failed creating gNSI Authz Get anypb payload: %v", err)
	}
	if err := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := authzClient.Get(ctx, authzGetReq)
		return rpcErr
	}(); err != nil {
		if !(sess.hadNoInitialPolicy && status.Code(err) == codes.FailedPrecondition) {
			t.Fatalf("Phase 1 permitted gNSI Authz.Get failed: %v", err)
		}
	}
	records = append(records, buildMTLSGRPCWantRecord(
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNSI,
		gnsiGetPath,
		acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
		authzPayload,
	))
	sleepFn(interRPCSpacing)

	var gribiPayload *anypb.Any
	if includeGribi {
		gribiReq := &gribipb.GetRequest{
			NetworkInstance: &gribipb.GetRequest_All{},
			Aft:             gribipb.AFTType_IPV4,
		}
		gribiPayload, err = anypb.New(gribiReq)
		if err != nil {
			t.Fatalf("Failed creating gRIBI Get anypb payload: %v", err)
		}
		if err := func() error {
			ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
			defer cancel()
			stream, rpcErr := gribiClient.Get(ctx, gribiReq)
			if rpcErr != nil {
				return rpcErr
			}
			for {
				_, recvErr := stream.Recv()
				if errors.Is(recvErr, io.EOF) {
					return nil
				}
				if recvErr != nil {
					return recvErr
				}
			}
		}(); err != nil {
			t.Fatalf("Phase 1 permitted gRIBI Get failed: %v", err)
		}
		records = append(records, buildMTLSGRPCWantRecord(
			acctzpb.GrpcService_GRPC_SERVICE_TYPE_GRIBI,
			gribiGetPath,
			acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
			gribiPayload,
		))
		sleepFn(interRPCSpacing)
	}

	var p4rtPayload *anypb.Any
	if includeP4RT {
		p4rtReq := &p4pb.CapabilitiesRequest{}
		p4rtPayload, err = anypb.New(p4rtReq)
		if err != nil {
			t.Fatalf("Failed creating P4RT Capabilities anypb payload: %v", err)
		}
		if err := func() error {
			ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
			defer cancel()
			_, rpcErr := p4rtClient.Capabilities(ctx, p4rtReq)
			return rpcErr
		}(); err != nil {
			t.Fatalf("Phase 1 permitted P4RT Capabilities failed: %v", err)
		}
		records = append(records, buildMTLSGRPCWantRecord(
			acctzpb.GrpcService_GRPC_SERVICE_TYPE_P4RT,
			p4rtCapabilitiesPath,
			acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT,
			p4rtPayload,
		))
		sleepFn(interRPCSpacing)
	}

	// Phase 2: Apply a surgical temporary deny rule covering only safe read-only paths
	// (never denying /gnmi.gNMI/Get, Set, Subscribe, Authz.Rotate, or RecordSubscribe).
	denyPaths := []string{gnmiCapabilitiesPath, gnoiTimePath, gnsiGetPath}
	if includeGribi {
		denyPaths = append(denyPaths, gribiGetPath)
	}
	if includeP4RT {
		denyPaths = append(denyPaths, p4rtCapabilitiesPath)
	}
	denyPolicyJSON, err := buildMTLSDenyPolicyJSON(sess.baselinePolicyMap, denyPaths)
	if err != nil {
		t.Fatalf("Failed building temporary mTLS deny policy: %v", err)
	}

	sess.markMutated()
	tempVersion := fmt.Sprintf("acctz-fp-deny-%d", time.Now().UnixNano())
	if err := rotateAuthzPolicy(t, authzClient, denyPolicyJSON, tempVersion, uint64(time.Now().Unix()), true); err != nil {
		t.Fatalf("Failed rotating temporary mTLS deny gNSI Authz policy: %v", err)
	}

	// Brief settle for policy reload across DUT agents before sending denied RPCs.
	sleepFn(interRPCSpacing)

	// Denied gNMI Capabilities.
	gnmiDenyErr := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := gnmiClient.Capabilities(ctx, &gnmipb.CapabilityRequest{})
		return rpcErr
	}()
	if status.Code(gnmiDenyErr) == codes.PermissionDenied {
		t.Logf("Phase 2 denied gNMI Capabilities returned expected PermissionDenied: %v", gnmiDenyErr)
	} else {
		t.Errorf("Phase 2 denied gNMI Capabilities: got err=%v (code=%v), want PermissionDenied", gnmiDenyErr, status.Code(gnmiDenyErr))
	}
	if !deviations.AcctzRecordFailGrpcUnsupported(dut) {
		records = append(records, buildMTLSGRPCWantRecord(
			acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNMI,
			gnmiCapabilitiesPath,
			acctzpb.AuthzDetail_AUTHZ_STATUS_DENY,
			gnmiPayload,
		))
	}
	sleepFn(interRPCSpacing)

	// Denied gNOI System.Time.
	gnoiDenyErr := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := gnoiSystemClient.Time(ctx, &systempb.TimeRequest{})
		return rpcErr
	}()
	if status.Code(gnoiDenyErr) == codes.PermissionDenied {
		t.Logf("Phase 2 denied gNOI %s returned expected PermissionDenied: %v", gnoiTimePath, gnoiDenyErr)
	} else {
		t.Errorf("Phase 2 denied gNOI %s: got err=%v (code=%v), want PermissionDenied", gnoiTimePath, gnoiDenyErr, status.Code(gnoiDenyErr))
	}
	if !deviations.AcctzRecordFailGrpcUnsupported(dut) {
		records = append(records, buildMTLSGRPCWantRecord(
			acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNOI,
			gnoiTimePath,
			acctzpb.AuthzDetail_AUTHZ_STATUS_DENY,
			timePayload,
		))
	}
	sleepFn(interRPCSpacing)

	// Denied gNSI Authz.Get.
	gnsiDenyErr := func() error {
		ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
		defer cancel()
		_, rpcErr := authzClient.Get(ctx, &authzpb.GetRequest{})
		return rpcErr
	}()
	if status.Code(gnsiDenyErr) == codes.PermissionDenied {
		t.Logf("Phase 2 denied gNSI Authz.Get returned expected PermissionDenied: %v", gnsiDenyErr)
	} else {
		t.Errorf("Phase 2 denied gNSI Authz.Get: got err=%v (code=%v), want PermissionDenied", gnsiDenyErr, status.Code(gnsiDenyErr))
	}
	if !deviations.AcctzRecordFailGrpcUnsupported(dut) {
		records = append(records, buildMTLSGRPCWantRecord(
			acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNSI,
			gnsiGetPath,
			acctzpb.AuthzDetail_AUTHZ_STATUS_DENY,
			authzPayload,
		))
	}
	sleepFn(interRPCSpacing)

	// Denied gRIBI Get (if supported) — strictly enforced via gnsi.Authz deny policy.
	if includeGribi {
		gribiDenyErr := func() error {
			ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
			defer cancel()
			stream, rpcErr := gribiClient.Get(ctx, &gribipb.GetRequest{
				NetworkInstance: &gribipb.GetRequest_All{},
				Aft:             gribipb.AFTType_IPV4,
			})
			if rpcErr != nil {
				return rpcErr
			}
			for {
				_, recvErr := stream.Recv()
				if recvErr != nil {
					return recvErr
				}
			}
		}()
		if status.Code(gribiDenyErr) == codes.PermissionDenied {
			t.Logf("Phase 2 denied gRIBI Get returned expected PermissionDenied: %v", gribiDenyErr)
		} else {
			t.Errorf("Phase 2 denied gRIBI Get: got err=%v (code=%v), want PermissionDenied", gribiDenyErr, status.Code(gribiDenyErr))
		}
		if !deviations.AcctzRecordFailGrpcUnsupported(dut) {
			records = append(records, buildMTLSGRPCWantRecord(
				acctzpb.GrpcService_GRPC_SERVICE_TYPE_GRIBI,
				gribiGetPath,
				acctzpb.AuthzDetail_AUTHZ_STATUS_DENY,
				gribiPayload,
			))
		}
		sleepFn(interRPCSpacing)
	}

	// Denied P4RT Capabilities (if supported) — strictly enforced via gnsi.Authz deny policy.
	if includeP4RT {
		p4rtDenyErr := func() error {
			ctx, cancel := context.WithTimeout(baseCtx, rotateAttemptTimeout)
			defer cancel()
			_, rpcErr := p4rtClient.Capabilities(ctx, &p4pb.CapabilitiesRequest{})
			return rpcErr
		}()
		if status.Code(p4rtDenyErr) == codes.PermissionDenied {
			t.Logf("Phase 2 denied P4RT Capabilities returned expected PermissionDenied: %v", p4rtDenyErr)
		} else {
			t.Errorf("Phase 2 denied P4RT Capabilities: got err=%v (code=%v), want PermissionDenied", p4rtDenyErr, status.Code(p4rtDenyErr))
		}
		if !deviations.AcctzRecordFailGrpcUnsupported(dut) {
			records = append(records, buildMTLSGRPCWantRecord(
				acctzpb.GrpcService_GRPC_SERVICE_TYPE_P4RT,
				p4rtCapabilitiesPath,
				acctzpb.AuthzDetail_AUTHZ_STATUS_DENY,
				p4rtPayload,
			))
		}
	}

	// Immediately restore the cleaned baseline policy; t.Cleanup remains as an idempotent fallback.
	if err := sess.restore(t, dut); err != nil {
		t.Fatalf("Failed restoring baseline gNSI Authz policy after Phase 2: %v", err)
	}

	return records
}

// ValidateMTLSClientIdentity verifies that id is a structurally valid mTLS
// client certificate identity (SPIFFE URI, X.509 Distinguished Name, or
// domain/principal-qualified X.509 SAN/CN) rather than an empty string or bare
// local unix/test username.
func ValidateMTLSClientIdentity(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed != id {
		return fmt.Errorf("mTLS client identity %q must be non-empty without surrounding whitespace", id)
	}
	if strings.ContainsAny(id, "\r\n\t") {
		return fmt.Errorf("mTLS client identity %q contains control characters", id)
	}

	lower := strings.ToLower(id)
	for _, disallowed := range []string{
		strings.ToLower(SuccessUsername),
		strings.ToLower(FailUsername),
		strings.ToLower(failAuthorizeUsername),
		strings.ToLower(privEscUsername),
		"admin",
		"root",
		"unknown",
		"anonymous",
		"linuxadmin",
	} {
		if lower == disallowed {
			return fmt.Errorf("mTLS client identity %q appears to be a bare local username rather than a certificate identity", id)
		}
	}

	// 1. SPIFFE URI: spiffe://<trust-domain>/<workload-path>
	if strings.HasPrefix(lower, "spiffe://") {
		rest := id[len("spiffe://"):]
		slashIdx := strings.IndexByte(rest, '/')
		if slashIdx <= 0 || slashIdx == len(rest)-1 {
			return fmt.Errorf("SPIFFE identity %q must have non-empty trust domain and workload path", id)
		}
		if strings.ContainsAny(rest, " \t") {
			return fmt.Errorf("SPIFFE identity %q must not contain whitespace", id)
		}
		return nil
	}

	// 2. X.509 Distinguished Name containing at least one valid RDN attribute.
	for _, part := range strings.Split(id, ",") {
		part = strings.TrimSpace(part)
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key = strings.ToUpper(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "CN", "O", "OU", "UID", "DC", "C", "L", "ST":
			if val != "" {
				return nil
			}
			return fmt.Errorf("X.509 DN identity %q has empty %s attribute", id, key)
		}
	}

	// 3. Domain-qualified X.509 CN / SAN principal (e.g., "client.example.com"
	// or "svc@example.com") with non-empty segments and no spaces.
	if !strings.ContainsAny(id, " \t") {
		for _, sep := range []string{"@", ".", "/"} {
			if left, right, ok := strings.Cut(id, sep); ok && left != "" && right != "" {
				return nil
			}
		}
	}

	return fmt.Errorf("mTLS client identity %q is not a valid SPIFFE ID or X.509 principal", id)
}

// ValidateGRPCSessionInfo strictly validates SessionInfo fields on a matched
// mTLS gRPC accounting record per acctz.proto and ACCTZ-1.1/2.1.
func ValidateGRPCSessionInfo(si *acctzpb.SessionInfo, channelIDUnsupported bool) error {
	if si == nil {
		return errors.New("session_info is nil")
	}
	var errs []string

	if tty := si.GetTty(); tty != "" {
		errs = append(errs, fmt.Sprintf("session_info.tty = %q, want empty for gRPC session", tty))
	}

	switch si.GetStatus() {
	case acctzpb.SessionInfo_SESSION_STATUS_ONCE, acctzpb.SessionInfo_SESSION_STATUS_OPERATION:
	default:
		errs = append(errs, fmt.Sprintf("session_info.status = %v, want SESSION_STATUS_ONCE or SESSION_STATUS_OPERATION", si.GetStatus()))
	}

	if si.GetChannelId() == "" && !channelIDUnsupported {
		errs = append(errs, `session_info.channel_id = "", want non-empty`)
	}

	if gotProto := si.GetIpProto(); gotProto != ipProto {
		errs = append(errs, fmt.Sprintf("session_info.ip_proto = %d, want %d (TCP)", gotProto, ipProto))
	}

	if addr := si.GetLocalAddress(); addr != "" {
		parsed, err := netip.ParseAddr(addr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("session_info.local_address = %q is not a valid IP address: %v", addr, err))
		} else if parsed.Unmap().IsUnspecified() {
			errs = append(errs, fmt.Sprintf("session_info.local_address = %q must not be an unspecified IP address", addr))
		}
	}
	if addr := si.GetRemoteAddress(); addr != "" {
		parsed, err := netip.ParseAddr(addr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("session_info.remote_address = %q is not a valid IP address: %v", addr, err))
		} else if parsed.Unmap().IsUnspecified() {
			errs = append(errs, fmt.Sprintf("session_info.remote_address = %q must not be an unspecified IP address", addr))
		}
	}
	if p := si.GetLocalPort(); p > 65535 {
		errs = append(errs, fmt.Sprintf("session_info.local_port = %d, want <= 65535", p))
	}
	if p := si.GetRemotePort(); p > 65535 {
		errs = append(errs, fmt.Sprintf("session_info.remote_port = %d, want <= 65535", p))
	}

	if authn := si.GetAuthn(); authn != nil {
		if gotType := authn.GetType(); gotType != acctzpb.AuthnDetail_AUTHN_TYPE_TLSCERT {
			errs = append(errs, fmt.Sprintf("session_info.authn.type = %v, want AUTHN_TYPE_TLSCERT", gotType))
		}
		if gotStatus := authn.GetStatus(); gotStatus != acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS {
			errs = append(errs, fmt.Sprintf("session_info.authn.status = %v, want AUTHN_STATUS_SUCCESS on authenticated mTLS RPC", gotStatus))
		}
	} else if si.GetStatus() == acctzpb.SessionInfo_SESSION_STATUS_ONCE {
		errs = append(errs, "session_info.authn is nil on SESSION_STATUS_ONCE gRPC record, want AUTHN_TYPE_TLSCERT + AUTHN_STATUS_SUCCESS")
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ValidateGRPCRequestPayload validates GrpcService payload_istruncated and
// proto_val / string_val against the expected request payload. For arg-bearing
// PERMIT records, a populated payload is required; for DENY records, nil payload
// is permitted while any populated proto_val or string_val is strictly verified.
func ValidateGRPCRequestPayload(got, want *acctzpb.GrpcService) error {
	if got == nil {
		return errors.New("grpc_service is nil")
	}
	if got.GetPayloadIstruncated() {
		return fmt.Errorf("grpc_service.payload_istruncated = true for %q, want false for small read-only RPC", got.GetRpcName())
	}

	wantProto := want.GetProtoVal()
	wantIsPermit := want.GetAuthz() == nil || want.GetAuthz().GetStatus() == acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT
	hasWantArgs := wantProto != nil && len(wantProto.GetValue()) > 0
	requireNonNil := wantIsPermit && hasWantArgs

	switch p := got.GetPayload().(type) {
	case nil:
		if requireNonNil {
			return fmt.Errorf("grpc_service.payload is nil for arg-bearing RPC %q, want populated proto_val or string_val", got.GetRpcName())
		}
		return nil
	case *acctzpb.GrpcService_ProtoVal:
		gotProto := p.ProtoVal
		if gotProto == nil {
			if requireNonNil {
				return fmt.Errorf("grpc_service.proto_val is nil for arg-bearing RPC %q", got.GetRpcName())
			}
			return nil
		}
		if wantProto == nil {
			return nil
		}
		if gotProto.GetTypeUrl() != wantProto.GetTypeUrl() {
			return fmt.Errorf("grpc_service.proto_val.type_url = %q, want %q", gotProto.GetTypeUrl(), wantProto.GetTypeUrl())
		}
		wantMsg, err := wantProto.UnmarshalNew()
		if err != nil {
			return fmt.Errorf("failed unmarshaling expected proto_val (%q): %w", wantProto.GetTypeUrl(), err)
		}
		gotMsg, err := gotProto.UnmarshalNew()
		if err != nil {
			return fmt.Errorf("failed unmarshaling received proto_val (%q): %w", gotProto.GetTypeUrl(), err)
		}
		if !proto.Equal(wantMsg, gotMsg) {
			return fmt.Errorf("grpc_service.proto_val mismatch for %q: got %s, want %s", got.GetRpcName(), prototext.Format(gotMsg), prototext.Format(wantMsg))
		}
		return nil
	case *acctzpb.GrpcService_StringVal:
		gotStr := strings.TrimSpace(p.StringVal)
		if requireNonNil && gotStr == "" {
			return fmt.Errorf("grpc_service.string_val is empty for arg-bearing RPC %q", got.GetRpcName())
		}
		if hasWantArgs && gotStr != "" {
			wantMsg, err := wantProto.UnmarshalNew()
			if err == nil {
				switch m := wantMsg.(type) {
				case *gnmipb.GetRequest:
					for _, path := range m.GetPath() {
						for _, elem := range path.GetElem() {
							if !strings.Contains(gotStr, elem.GetName()) {
								return fmt.Errorf("grpc_service.string_val %q missing expected gNMI path element %q", gotStr, elem.GetName())
							}
						}
					}
				case *gribipb.GetRequest:
					if !strings.Contains(strings.ToUpper(gotStr), "IPV4") {
						return fmt.Errorf("grpc_service.string_val %q missing expected gRIBI AFT argument IPV4", gotStr)
					}
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("unexpected grpc_service.payload type %T", p)
	}
}

func containsDisallowedAdminRole(rawRole string) bool {
	adminRoles := []string{
		"root-lr",
		"cisco-support",
		"root-system",
		"admin",
		"system_role_admin",
		"super-user",
		"network-admin",
	}
	for _, tok := range strings.Split(rawRole, ",") {
		role := strings.ToLower(strings.TrimSpace(tok))
		if slices.Contains(adminRoles, role) {
			return true
		}
	}
	return false
}

// ValidateNonGRPCSessionInfo validates SessionInfo fields on non-gRPC SSH
// accounting records (LOGIN, OPERATION, LOGOUT, ONCE).
func ValidateNonGRPCSessionInfo(got, want *acctzpb.SessionInfo, requireSSHKeyAuthn, channelIDUnsupported bool) error {
	if got == nil {
		return errors.New("session_info is nil")
	}
	var errs []string

	if got.GetTty() == "" {
		errs = append(errs, `session_info.tty = "", want non-empty for SSH session`)
	}
	if got.GetChannelId() == "" && !channelIDUnsupported {
		errs = append(errs, `session_info.channel_id = "", want non-empty`)
	}
	if got.GetIpProto() != ipProto {
		errs = append(errs, fmt.Sprintf("session_info.ip_proto = %d, want %d (TCP)", got.GetIpProto(), ipProto))
	}

	var gotLocalAddr, gotRemoteAddr netip.Addr
	var hasLocalAddr, hasRemoteAddr bool
	if addr := got.GetLocalAddress(); addr != "" {
		parsed, err := netip.ParseAddr(addr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("session_info.local_address = %q is not a valid IP address: %v", addr, err))
		} else if parsed.Unmap().IsUnspecified() {
			errs = append(errs, fmt.Sprintf("session_info.local_address = %q must not be an unspecified IP address", addr))
		} else {
			gotLocalAddr, hasLocalAddr = parsed.Unmap(), true
		}
	}
	if addr := got.GetRemoteAddress(); addr != "" {
		parsed, err := netip.ParseAddr(addr)
		if err != nil {
			errs = append(errs, fmt.Sprintf("session_info.remote_address = %q is not a valid IP address: %v", addr, err))
		} else if parsed.Unmap().IsUnspecified() {
			errs = append(errs, fmt.Sprintf("session_info.remote_address = %q must not be an unspecified IP address", addr))
		} else {
			gotRemoteAddr, hasRemoteAddr = parsed.Unmap(), true
		}
	}
	if p := got.GetLocalPort(); p > 65535 {
		errs = append(errs, fmt.Sprintf("session_info.local_port = %d, want <= 65535", p))
	}
	if p := got.GetRemotePort(); p > 65535 {
		errs = append(errs, fmt.Sprintf("session_info.remote_port = %d, want <= 65535", p))
	}

	if want != nil {
		if want.GetStatus() != acctzpb.SessionInfo_SESSION_STATUS_UNSPECIFIED && got.GetStatus() != want.GetStatus() {
			errs = append(errs, fmt.Sprintf("session_info.status = %v, want %v", got.GetStatus(), want.GetStatus()))
		}
		wantLocal, errL := netip.ParseAddr(want.GetLocalAddress())
		wantRemote, errR := netip.ParseAddr(want.GetRemoteAddress())
		if errL == nil {
			wantLocal = wantLocal.Unmap()
		}
		if errR == nil {
			wantRemote = wantRemote.Unmap()
		}
		if errL == nil && errR == nil && hasLocalAddr && hasRemoteAddr &&
			wantLocal != wantRemote &&
			gotLocalAddr == wantRemote && gotRemoteAddr == wantLocal {
			errs = append(errs, fmt.Sprintf("session_info local_address/remote_address appear swapped: got local=%q remote=%q, want local=%q remote=%q", got.GetLocalAddress(), got.GetRemoteAddress(), want.GetLocalAddress(), want.GetRemoteAddress()))
		} else if errL == nil && hasLocalAddr && wantLocal == gotLocalAddr {
			if want.GetLocalPort() != 0 && got.GetLocalPort() != 0 && got.GetLocalPort() != want.GetLocalPort() {
				errs = append(errs, fmt.Sprintf("session_info.local_port = %d, want %d", got.GetLocalPort(), want.GetLocalPort()))
			}
			if errR == nil && hasRemoteAddr && wantRemote != gotRemoteAddr {
				errs = append(errs, fmt.Sprintf("session_info.remote_address = %q, want %q", got.GetRemoteAddress(), want.GetRemoteAddress()))
			}
			if want.GetRemotePort() != 0 && got.GetRemotePort() != 0 && got.GetRemotePort() != want.GetRemotePort() {
				errs = append(errs, fmt.Sprintf("session_info.remote_port = %d, want %d", got.GetRemotePort(), want.GetRemotePort()))
			}
		}
	}

	if got.GetUser().GetIdentity() == failAuthorizeUsername || (want != nil && want.GetUser().GetIdentity() == failAuthorizeUsername) {
		if containsDisallowedAdminRole(got.GetUser().GetRole()) {
			errs = append(errs, fmt.Sprintf("session_info.user.role = %q for restricted user %q, must not include an admin role", got.GetUser().GetRole(), failAuthorizeUsername))
		}
	}

	if authn := got.GetAuthn(); authn != nil {
		if requireSSHKeyAuthn {
			if gotType := authn.GetType(); gotType != acctzpb.AuthnDetail_AUTHN_TYPE_SSHKEY {
				errs = append(errs, fmt.Sprintf("session_info.authn.type = %v, want AUTHN_TYPE_SSHKEY for ephemeral SSH-key session", gotType))
			}
			if gotStatus := authn.GetStatus(); gotStatus != acctzpb.AuthnDetail_AUTHN_STATUS_SUCCESS {
				errs = append(errs, fmt.Sprintf("session_info.authn.status = %v, want AUTHN_STATUS_SUCCESS for authenticated SSH session", gotStatus))
			}
		} else if (authn.GetStatus() == acctzpb.AuthnDetail_AUTHN_STATUS_FAIL || authn.GetStatus() == acctzpb.AuthnDetail_AUTHN_STATUS_ERROR) && strings.TrimSpace(authn.GetCause()) == "" {
			errs = append(errs, fmt.Sprintf("session_info.authn.cause = \"\", want non-empty for status %v", authn.GetStatus()))
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// ValidateNonGRPCBracketing verifies that when a DUT emits start/stop
// (LOGIN/LOGOUT) records for non-gRPC SSH sessions, every non-ONCE OPERATION
// session is bracketed by a preceding SESSION_STATUS_LOGIN and a following
// SESSION_STATUS_LOGOUT for the same SSH session using an explicit per-session
// open/closed state machine.
func ValidateNonGRPCBracketing(recs []*acctzpb.RecordResponse, channelIDUnsupported bool) error {
	var sawStartStopWithPort, sawStartStopWithoutPort bool
	for _, r := range recs {
		si := r.GetSessionInfo()
		if si == nil {
			continue
		}
		if st := si.GetStatus(); st == acctzpb.SessionInfo_SESSION_STATUS_LOGIN || st == acctzpb.SessionInfo_SESSION_STATUS_LOGOUT {
			if si.GetRemotePort() != 0 {
				sawStartStopWithPort = true
			} else {
				sawStartStopWithoutPort = true
			}
		}
	}
	if !sawStartStopWithPort && !sawStartStopWithoutPort {
		return nil
	}
	if sawStartStopWithPort && sawStartStopWithoutPort {
		return errors.New("inconsistent remote_port population across LOGIN/LOGOUT records (some populated, some zero)")
	}

	// Correlate LOGIN/OPERATION/LOGOUT by (user, remoteAddr, remotePort) when
	// LOGIN/LOGOUT records populate remote_port (Arista, Cisco, Juniper), or by
	// (user, channel_id/tty) when LOGIN/LOGOUT omit remote_port (Nokia SR Linux).
	startStopHasRemotePort := sawStartStopWithPort

	type sessionKey struct {
		user       string
		remoteAddr string
		remotePort uint32
		fallback   string
	}
	keyFor := func(si *acctzpb.SessionInfo) sessionKey {
		if startStopHasRemotePort && si.GetRemotePort() != 0 {
			return sessionKey{
				user:       si.GetUser().GetIdentity(),
				remoteAddr: si.GetRemoteAddress(),
				remotePort: si.GetRemotePort(),
			}
		}
		fb := si.GetTty()
		if !channelIDUnsupported && si.GetChannelId() != "" {
			fb = si.GetChannelId()
		}
		return sessionKey{
			user:     si.GetUser().GetIdentity(),
			fallback: fb,
		}
	}

	type sessionLifecycle struct {
		inSession      bool
		sawAnyLogin    bool
		sawOpInCurrent bool
		loginTime      time.Time
		lastOp         time.Time
	}

	sessions := make(map[sessionKey]*sessionLifecycle)
	var order []sessionKey
	var errs []string

	for _, r := range recs {
		si := r.GetSessionInfo()
		if si == nil {
			continue
		}
		k := keyFor(si)
		lc, ok := sessions[k]
		if !ok {
			lc = &sessionLifecycle{}
			sessions[k] = lc
			order = append(order, k)
		}
		ts := r.GetTimestamp().AsTime()
		switch si.GetStatus() {
		case acctzpb.SessionInfo_SESSION_STATUS_LOGIN:
			if lc.inSession && lc.sawOpInCurrent {
				errs = append(errs, fmt.Sprintf("session %+v started new SESSION_STATUS_LOGIN at %v before prior session with OPERATION at %v emitted SESSION_STATUS_LOGOUT", k, ts, lc.lastOp))
			}
			lc.inSession = true
			lc.sawAnyLogin = true
			lc.sawOpInCurrent = false
			lc.loginTime = ts
			lc.lastOp = time.Time{}
		case acctzpb.SessionInfo_SESSION_STATUS_OPERATION:
			if !lc.inSession {
				errs = append(errs, fmt.Sprintf("session %+v emitted OPERATION at %v without active SESSION_STATUS_LOGIN", k, ts))
			} else if ts.Before(lc.loginTime) {
				errs = append(errs, fmt.Sprintf("session %+v OPERATION timestamp (%v) precedes LOGIN (%v)", k, ts, lc.loginTime))
			}
			lc.sawOpInCurrent = true
			lc.lastOp = ts
		case acctzpb.SessionInfo_SESSION_STATUS_LOGOUT:
			if !lc.inSession {
				if !lc.sawAnyLogin {
					errs = append(errs, fmt.Sprintf("session %+v emitted LOGOUT at %v without preceding SESSION_STATUS_LOGIN", k, ts))
				} else if !lc.loginTime.IsZero() && ts.Before(lc.loginTime) {
					errs = append(errs, fmt.Sprintf("session %+v LOGOUT timestamp (%v) precedes LOGIN (%v)", k, ts, lc.loginTime))
				}
				continue
			}
			if ts.Before(lc.loginTime) {
				errs = append(errs, fmt.Sprintf("session %+v LOGOUT timestamp (%v) precedes LOGIN (%v)", k, ts, lc.loginTime))
			}
			if lc.sawOpInCurrent && ts.Before(lc.lastOp) {
				errs = append(errs, fmt.Sprintf("session %+v LOGOUT timestamp (%v) precedes last OPERATION (%v)", k, ts, lc.lastOp))
			}
			lc.inSession = false
			lc.sawOpInCurrent = false
			lc.lastOp = time.Time{}
		}
	}

	for _, k := range order {
		lc := sessions[k]
		if lc.inSession && lc.sawOpInCurrent {
			errs = append(errs, fmt.Sprintf("session %+v missing SESSION_STATUS_LOGOUT bracketing record after OPERATION at %v", k, lc.lastOp))
		}
	}

	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

type grpcRecordKey struct {
	path        string
	id          string
	authzStatus acctzpb.AuthzDetail_AuthzStatus
}

type grpcRPCKey struct {
	path        string
	authzStatus acctzpb.AuthzDetail_AuthzStatus
}

func resolveMTLSClientIdentity(recs, wantRecords []*acctzpb.RecordResponse, startTime time.Time) (string, error) {
	expectedKeys := make(map[grpcRPCKey]bool)
	for _, w := range wantRecords {
		if g := w.GetGrpcService(); g != nil {
			expectedKeys[grpcRPCKey{
				path:        g.GetRpcName(),
				authzStatus: g.GetAuthz().GetStatus(),
			}] = true
		}
	}
	if len(expectedKeys) == 0 {
		for _, p := range TestPaths {
			expectedKeys[grpcRPCKey{path: p, authzStatus: acctzpb.AuthzDetail_AUTHZ_STATUS_PERMIT}] = true
			expectedKeys[grpcRPCKey{path: p, authzStatus: acctzpb.AuthzDetail_AUTHZ_STATUS_DENY}] = true
		}
	}

	type candidateScore struct {
		matchedKeys map[grpcRPCKey]bool
		bonus       int
	}
	scores := make(map[string]*candidateScore)
	var order []string

	for _, r := range recs {
		grpcSvc := r.GetGrpcService()
		if grpcSvc == nil {
			continue
		}
		if r.GetTimestamp() == nil || !r.GetTimestamp().AsTime().After(startTime) {
			continue
		}
		id := r.GetSessionInfo().GetUser().GetIdentity()
		if id == "" {
			continue
		}
		rk := grpcRPCKey{
			path:        grpcSvc.GetRpcName(),
			authzStatus: grpcSvc.GetAuthz().GetStatus(),
		}
		if !expectedKeys[rk] {
			continue
		}
		cs, ok := scores[id]
		if !ok {
			cs = &candidateScore{matchedKeys: make(map[grpcRPCKey]bool)}
			scores[id] = cs
			order = append(order, id)
		}
		cs.matchedKeys[rk] = true
		if rk.path == gnsiGetPath && rk.authzStatus == acctzpb.AuthzDetail_AUTHZ_STATUS_DENY {
			cs.bonus += 2
		} else if rk.path == gnmiGetPath {
			if sv := grpcSvc.GetStringVal(); strings.Contains(sv, "hostname") {
				cs.bonus++
			} else if pv := grpcSvc.GetProtoVal(); pv != nil && bytes.Contains(pv.GetValue(), []byte("hostname")) {
				cs.bonus++
			}
		}
	}

	if len(order) == 0 {
		return "", fmt.Errorf("no valid mTLS client identity found in test-path accounting records after %v", startTime)
	}

	bestID := order[0]
	bestScore := scores[bestID]
	for _, id := range order[1:] {
		cs := scores[id]
		if len(cs.matchedKeys) > len(bestScore.matchedKeys) ||
			(len(cs.matchedKeys) == len(bestScore.matchedKeys) && cs.bonus > bestScore.bonus) {
			bestID = id
			bestScore = cs
		}
	}
	if err := ValidateMTLSClientIdentity(bestID); err != nil {
		return "", fmt.Errorf("post-startTime test-path records reported invalid mTLS identity %q: %w", bestID, err)
	}
	return bestID, nil
}

// FilterGRPCRecords filters received gRPC accounting records against expected
// wantRecords using expected-multiplicity matching keyed by (path, identity, authzStatus)
// and returns gotRecords in chronological arrival order paired 1:1 with alignedWantRecords.
// Any unmatched want records are appended to alignedWantRecords so callers checking
// len(gotRecords) == len(alignedWantRecords) strictly detect missing records.
// Unexpected extra records matching an expected (path, identity, authzStatus) key
// (such as a leaked sentinel or duplicate event) are reported as test errors.
func FilterGRPCRecords(t testing.TB, recs, wantRecords []*acctzpb.RecordResponse, startTime time.Time, mtls bool) (gotRecords, alignedWantRecords []*acctzpb.RecordResponse) {
	t.Helper()

	clonedWants := make([]*acctzpb.RecordResponse, len(wantRecords))
	for i, w := range wantRecords {
		clonedWants[i] = proto.Clone(w).(*acctzpb.RecordResponse)
	}

	if mtls {
		clientIdentity, err := resolveMTLSClientIdentity(recs, clonedWants, startTime)
		if err != nil {
			t.Errorf("Failed to resolve valid mTLS client identity from accounting records: %v", err)
			return nil, clonedWants
		}
		t.Logf("Resolved valid mTLS client identity from accounting records: %q", clientIdentity)
		for _, w := range clonedWants {
			if w.SessionInfo == nil {
				w.SessionInfo = &acctzpb.SessionInfo{}
			}
			if w.SessionInfo.User == nil {
				w.SessionInfo.User = &acctzpb.UserDetail{}
			}
			w.SessionInfo.User.Identity = clientIdentity
		}
	}

	type queuedWant struct {
		idx  int
		want *acctzpb.RecordResponse
	}
	wantQueues := make(map[grpcRecordKey][]queuedWant)
	wantKeySet := make(map[grpcRecordKey]bool)
	for i, w := range clonedWants {
		k := grpcRecordKey{
			path:        w.GetGrpcService().GetRpcName(),
			id:          w.GetSessionInfo().GetUser().GetIdentity(),
			authzStatus: w.GetGrpcService().GetAuthz().GetStatus(),
		}
		wantQueues[k] = append(wantQueues[k], queuedWant{idx: i, want: w})
		wantKeySet[k] = true
	}

	consumed := make([]bool, len(clonedWants))
	for _, r := range recs {
		grpcSvc := r.GetGrpcService()
		if grpcSvc == nil {
			continue
		}
		path := grpcSvc.GetRpcName()
		if !slices.Contains(TestPaths, path) {
			continue
		}
		k := grpcRecordKey{
			path:        path,
			id:          r.GetSessionInfo().GetUser().GetIdentity(),
			authzStatus: grpcSvc.GetAuthz().GetStatus(),
		}
		q := wantQueues[k]
		if len(q) == 0 {
			if wantKeySet[k] {
				t.Errorf("FilterGRPCRecords() received unexpected extra record for (path=%q, identity=%q, authz=%v): %s", k.path, k.id, k.authzStatus, PrettyPrint(r))
			}
			continue
		}
		matched := q[0]
		wantQueues[k] = q[1:]
		consumed[matched.idx] = true
		gotRecords = append(gotRecords, r)
		alignedWantRecords = append(alignedWantRecords, matched.want)
	}

	// Append any unmatched expected records in original order so len(alignedWantRecords)
	// always equals len(wantRecords) and count mismatches are strictly detected.
	for i, w := range clonedWants {
		if !consumed[i] {
			alignedWantRecords = append(alignedWantRecords, w)
		}
	}

	return gotRecords, alignedWantRecords
}

type recordRecvResult struct {
	record *acctzpb.RecordResponse
	err    error
}

// ReadRecordsWithIdleTimeout reads RecordResponse messages from client using a
// single cancellable reader goroutine with a per-record idle timeout. It calls
// onRecord for each received record and returns nil when onRecord returns
// stop=true, when client returns io.EOF, or when idleTimeout elapses without a
// new record. If ctx is canceled, ctx.Err() is returned. Any other Recv error
// is returned directly. Callers should pass a cancellable ctx that is also used
// by client and cancel it after ReadRecordsWithIdleTimeout returns so any
// blocked Recv call unblocks promptly.
func ReadRecordsWithIdleTimeout(
	ctx context.Context,
	client interface {
		Recv() (*acctzpb.RecordResponse, error)
	},
	idleTimeout time.Duration,
	onRecord func(*acctzpb.RecordResponse) (stop bool),
) error {
	if ctx == nil {
		ctx = context.Background()
	}

	nextCh := make(chan struct{})
	recCh := make(chan recordRecvResult)
	doneCh := make(chan struct{})
	defer close(doneCh)

	go func() {
		for {
			select {
			case <-doneCh:
				return
			case <-ctx.Done():
				return
			case <-nextCh:
			}
			resp, err := client.Recv()
			select {
			case recCh <- recordRecvResult{record: resp, err: err}:
				if err != nil {
					return
				}
			case <-doneCh:
				return
			case <-ctx.Done():
				return
			}
		}
	}()

	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case nextCh <- struct{}{}:
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		case res := <-recCh:
			if res.err != nil {
				if errors.Is(res.err, io.EOF) {
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return res.err
			}
			if onRecord != nil && onRecord(res.record) {
				return nil
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idleTimeout)
		}
	}
}

// DrainAcctzRecords collects RecordResponse messages from client until
// idleTimeout elapses without a new record, the stream returns io.EOF, or
// maxWait elapses. If ctx is canceled externally before maxWait, ctx.Err() is
// returned; reaching maxWait cleanly returns the records collected so far.
func DrainAcctzRecords(ctx context.Context, client interface {
	Recv() (*acctzpb.RecordResponse, error)
}, idleTimeout, maxWait time.Duration) ([]*acctzpb.RecordResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	drainCtx := ctx
	var cancel context.CancelFunc
	if maxWait > 0 {
		drainCtx, cancel = context.WithTimeout(ctx, maxWait)
		defer cancel()
	}

	var recs []*acctzpb.RecordResponse
	err := ReadRecordsWithIdleTimeout(drainCtx, client, idleTimeout, func(r *acctzpb.RecordResponse) bool {
		recs = append(recs, r)
		return false
	})
	if err != nil {
		if maxWait > 0 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return recs, nil
		}
		return recs, err
	}
	return recs, nil
}

// SendGnmiRPCs is deprecated after gRPC metadata password and TACACS+ removal.
//
// Deprecated: Use PrepareMTLSAuthz and SendMTLSGRPCRPCs instead.
func SendGnmiRPCs(t *testing.T, _ *ondatra.DUTDevice) []*acctzpb.RecordResponse {
	t.Helper()
	t.Fatalf("SendGnmiRPCs is deprecated; use PrepareMTLSAuthz and SendMTLSGRPCRPCs")
	return nil
}

// SendGnoiRPCs is deprecated after gRPC metadata password and TACACS+ removal.
//
// Deprecated: Use PrepareMTLSAuthz and SendMTLSGRPCRPCs instead.
func SendGnoiRPCs(t *testing.T, _ *ondatra.DUTDevice) []*acctzpb.RecordResponse {
	t.Helper()
	t.Fatalf("SendGnoiRPCs is deprecated; use PrepareMTLSAuthz and SendMTLSGRPCRPCs")
	return nil
}

// SendGnsiRPCs is deprecated after gRPC metadata password and TACACS+ removal.
//
// Deprecated: Use PrepareMTLSAuthz and SendMTLSGRPCRPCs instead.
func SendGnsiRPCs(t *testing.T, _ *ondatra.DUTDevice) []*acctzpb.RecordResponse {
	t.Helper()
	t.Fatalf("SendGnsiRPCs is deprecated; use PrepareMTLSAuthz and SendMTLSGRPCRPCs")
	return nil
}

// SendGribiRPCs is deprecated after gRPC metadata password and TACACS+ removal.
//
// Deprecated: Use PrepareMTLSAuthz and SendMTLSGRPCRPCs instead.
func SendGribiRPCs(t *testing.T, _ *ondatra.DUTDevice) []*acctzpb.RecordResponse {
	t.Helper()
	t.Fatalf("SendGribiRPCs is deprecated; use PrepareMTLSAuthz and SendMTLSGRPCRPCs")
	return nil
}

// SendP4rtRPCs is deprecated after gRPC metadata password and TACACS+ removal.
//
// Deprecated: Use PrepareMTLSAuthz and SendMTLSGRPCRPCs instead.
func SendP4rtRPCs(t *testing.T, _ *ondatra.DUTDevice) []*acctzpb.RecordResponse {
	t.Helper()
	t.Fatalf("SendP4rtRPCs is deprecated; use PrepareMTLSAuthz and SendMTLSGRPCRPCs")
	return nil
}
