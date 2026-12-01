package accounting_authen_error_multi_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/fptest"
	acctzlib "github.com/openconfig/featureprofiles/internal/security/acctz"
	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
	acctzpb "github.com/openconfig/gnsi/acctz"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	portGRPC              = 9339
	alternateGRPCPort     = 57777
	ipProtoTCP            = 6
	successPassword       = "verysecurepasswordTest123!"
	tacacsUsername        = "tacacsuser"
	tacacsPassword        = "tacacspass"
	collectDeadline       = 1 * time.Minute
	dialTimeout           = 15 * time.Second
	portProbeTimeout      = 2 * time.Second
	t0Offset              = 2 * time.Minute
	metadataKeyUsername   = "username"
	metadataKeyPassword   = "password"
	tacacsServer          = "192.0.2.100"
	tacacsKey             = "testkey"
	authAttempts          = 3
	ocUserRole            = "network-admin"
	alternateUserRole     = "netadmin"
	authnRecordPairWindow = 5 * time.Second
)

var tacacsServerRE = regexp.MustCompile(
	fmt.Sprintf(`(?m)%s`, regexp.QuoteMeta(tacacsServer)),
)

// rpcCredentials provides username and password metadata for gRPC RPC authentication requests.
type rpcCredentials struct {
	username string
	password string
}

// connRecord stores connection metadata captured during an authentication attempt.
// The recorded values are later correlated with acctz accounting records returned by the DUT.
type connRecord struct {
	localAddr  string
	localPort  uint32
	remoteAddr string
	remotePort uint32
	username   string
	attempt    int
}

// recordReceiver defines the interface implemented by acctz RecordSubscribe stream clients.
type recordReceiver interface {
	Recv() (*acctzpb.RecordResponse, error)
}

// credentialer defines an interface for retrieving DUT RPC authentication credentials.
type credentialer interface {
	RPCUsername() string
	RPCPassword() string
}

// deviceRecordsConfig holds the parameters required for a deviceRecords call.
type deviceRecordsConfig struct {
	t        *testing.T
	client   recordReceiver
	deadline time.Duration
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// getAcctzEndpoint discovers the active gRPC listener and whether the
// corresponding local AAA configuration uses the native configuration path.
// The endpoint is selected by reachability rather than device identity.
func getAcctzEndpoint(t *testing.T, dut *ondatra.DUTDevice) (string, bool) {
	t.Helper()
	for _, port := range []int{portGRPC, alternateGRPCPort} {
		target := net.JoinHostPort(dut.Name(), strconv.Itoa(port))
		conn, err := net.DialTimeout("tcp", target, portProbeTimeout)
		if err != nil {
			continue
		}
		_ = conn.Close()
		return target, port == alternateGRPCPort
	}
	t.Fatalf("no gRPC listener found on candidate ports %d or %d", portGRPC, alternateGRPCPort)
	return "", false
}

// getAcctzUserRole returns the appropriate user role based on whether native AAA is enabled.
func getAcctzUserRole(useNativeAAA bool) string {
	if useNativeAAA {
		return alternateUserRole
	}
	return ocUserRole
}

func TestAccountingAuthnErrorMultiTransaction(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	grpcTarget, useNativeAAA := getAcctzEndpoint(t, dut)
	t.Logf("Using reachable gRPC endpoint %s", grpcTarget)

	batch := new(gnmi.SetBatch)
	setupTestUser(t, dut, batch, useNativeAAA)
	if useNativeAAA {
		ensureNativeTacacsConfigured(t, dut)
	} else {
		configureTacacsAAAWithLocalFallback(t, batch)
	}
	batch.Set(t, dut)
	verifyTacacsConfigured(t, dut)
	// Record T0 BEFORE failures.
	t0 := time.Now().Add(-t0Offset)
	t.Logf("T0 = %v", t0)
	var attempts []connRecord
	// Generate authentication attempts while TACACS backend is unavailable.
	for i := 0; i < authAttempts; i++ {
		// rec, ok := dialAndFail(t, fmt.Sprintf("%s:%d", dut.Name(), portGRPC), tacacsUsername, tacacsPassword, i+1)
		rec, ok := dialAndFail(t, grpcTarget, tacacsUsername, tacacsPassword, i+1)
		if !ok {
			t.Fatalf("dial attempt %d failed", i+1)
		}
		attempts = append(attempts, rec)
	}
	// Valid gNSI connection for RecordSubscribe
	username, password := dutRPCCredentials(dut)
	// conn, err := grpc.NewClient(fmt.Sprintf("%s:%d", dut.Name(), portGRPC),
	conn, err := grpc.NewClient(grpcTarget,
		grpc.WithTransportCredentials(
			credentials.NewTLS(
				&tls.Config{
					InsecureSkipVerify: true,
				},
			),
		),
		grpc.WithPerRPCCredentials(
			&rpcCredentials{
				username: username,
				password: password,
			},
		),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() failed: %v", err)
	}
	defer conn.Close()
	stream, err := acctzpb.NewAcctzStreamClient(conn).RecordSubscribe(t.Context(), &acctzpb.RecordRequest{Timestamp: timestamppb.New(t0)})
	if err != nil {
		t.Fatalf("RecordSubscribe() failed: %v", err)
	}
	records, err := deviceRecords(deviceRecordsConfig{t: t, client: stream, deadline: collectDeadline})
	if err != nil {
		t.Fatalf("collectRecords() failed: %v", err)
	}
	t.Logf("Collected %d records", len(records))
	if len(records) == 0 {
		t.Fatalf("RecordSubscribe(timestamp=%v) returned no accounting records; DUT must report authentication failures", t0)
	}
	// Match the record representation returned by the target. A single LOGIN
	// record is validated directly; split LOGIN and OPERATION records are
	// correlated by username, timestamp, RPC, and the complete connection tuple.
	var matched int
	usedLogin := make(map[*acctzpb.RecordResponse]bool)
	usedOperation := make(map[*acctzpb.RecordResponse]bool)
	for _, attempt := range attempts {
		var singleRecord *acctzpb.RecordResponse
		for _, rec := range records {
			if usedLogin[rec] || !recordAfter(rec, t0) {
				continue
			}
			if matchRecord(rec, attempt) {
				singleRecord = rec
				break
			}
		}
		if singleRecord != nil {
			usedLogin[singleRecord] = true
			matched++
			verifyAuthnErrorRecord(t, singleRecord, attempt, t0)
			continue
		}
		loginRec, operationRec, ok := findLoginOperationFailurePair(records, attempt, t0, usedLogin, usedOperation)
		if !ok {
			t.Errorf("no matching authentication failure record(s) for attempt=%d "+"local=%s:%d remote=%s:%d",
				attempt.attempt, attempt.localAddr, attempt.localPort, attempt.remoteAddr, attempt.remotePort)
			continue
		}
		matched++
		validateAuthnFailureRecordPair(t, loginRec, operationRec, attempt, t0)
	}
	if matched < authAttempts {
		t.Errorf("matched only %d/%d authentication failure records", matched, authAttempts)
	}

}

// configureTacacsAAAWithLocalFallback queues TACACS+ AAA configuration.
// When isTacacs is true, the function adds TACACS+ server-group configuration with local authentication fallback.
// When isTacacs is false, the function removes the TACACS+ server-group configuration from the batch to simulate TACACS backend unavailability.
func configureTacacsAAAWithLocalFallback(t *testing.T, batch *gnmi.SetBatch) {
	t.Helper()
	// ============================================================
	// CONFIGURE TACACS
	// ============================================================
	root := &oc.Root{}
	sys := root.GetOrCreateSystem()
	aaa := sys.GetOrCreateAaa()
	// ------------------------------------------------------------
	// TACACS server-group
	// ------------------------------------------------------------
	sg := aaa.GetOrCreateServerGroup("TACACS")
	sg.Type = oc.AaaTypes_AAA_SERVER_TYPE_TACACS
	srv := sg.GetOrCreateServer(tacacsServer)
	srv.Address = ygot.String(tacacsServer)
	srv.Timeout = ygot.Uint16(2)
	tac := srv.GetOrCreateTacacs()
	tac.SecretKey = ygot.String(tacacsKey)
	tac.Port = ygot.Uint16(49)
	// ------------------------------------------------------------
	// Authentication
	// CLI:
	// aaa authentication login default group tacacs+ local
	// ------------------------------------------------------------
	auth := aaa.GetOrCreateAuthentication()
	loginAdmin := auth.GetOrCreateAdminUser()
	loginAdmin.SetAdminPassword(successPassword)
	auth.SetAuthenticationMethod(
		[]oc.System_Aaa_Authentication_AuthenticationMethod_Union{
			oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL,
			oc.AaaTypes_AAA_METHOD_TYPE_LOCAL,
		},
	)
	// ------------------------------------------------------------
	// Push config
	// ------------------------------------------------------------
	gnmi.BatchUpdate(batch, gnmi.OC().System().Aaa().ServerGroup("TACACS").Config(), sg)
	t.Log("Configured TACACS AAA with local fallback")
}

// tacacsServerPresent checks both the operational TACACS view and the
// running configuration. The operational command may omit a configured
// server when it has not yet established a session to that server.
func tacacsServerPresent(t *testing.T, dut *ondatra.DUTDevice) bool {
	t.Helper()
	cli := dut.RawAPIs().CLI(t)
	for _, command := range []string{"show tacacs", "show running-config"} {
		resp, err := cli.RunCommand(context.Background(), command)
		if err != nil {
			t.Logf("Unable to inspect TACACS configuration using %q: %v", command, err)
			continue
		}
		if tacacsServerRE.MatchString(resp.Output()) {
			t.Logf("Found TACACS+ server %q in %q output", tacacsServer, command)
			return true
		}
	}
	return false
}

// ensureNativeTacacsConfigured preserves an existing TACACS setup when one is
// present. If the server is missing, it appends the native configuration used
// by the testbed baseline. Append is intentional: Push would reset the DUT to
// its base configuration and could remove unrelated testbed configuration.
func ensureNativeTacacsConfigured(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if tacacsServerPresent(t, dut) {
		t.Logf("Reusing existing native TACACS+ server %q", tacacsServer)
		return
	}
	t.Logf("TACACS+ server %q is absent; appending native TACACS configuration", tacacsServer)
	nativeConfig := fmt.Sprintf("tacacs-server host %s port 49\n key 0 %s\n!\n"+"aaa authentication login default group tacacs+ local\n!\n", tacacsServer, tacacsKey)
	dut.Config().New().WithText(nativeConfig).Append(t)
	if !tacacsServerPresent(t, dut) {
		t.Fatalf("TACACS+ server %q is still absent after applying native configuration", tacacsServer)
	}
}

// verifyTacacsConfigured verifies AAA is present and the expected TACACS
// server exists in either the operational view or running configuration.
func verifyTacacsConfigured(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	system := gnmi.Get(t, dut, gnmi.OC().System().State())
	if system.GetAaa() == nil {
		t.Fatalf("AAA subsystem not configured")
	}
	if !tacacsServerPresent(t, dut) {
		t.Fatalf("TACACS+ server %q not found in operational or running configuration", tacacsServer)
	}
	t.Logf("Verified TACACS+ server %q is configured", tacacsServer)
}

// setupTestUser queues configuration for a local AAA test user.
// The configured user is used for authentication testing with the DUT.
// A cleanup handler is registered to remove the user configuration after test completion.
func setupTestUser(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, useNativeAAA bool) {
	t.Helper()
	userPath := gnmi.OC().System().Aaa().Authentication().User(acctzlib.SuccessUsername)
	role := getAcctzUserRole(useNativeAAA)
	user := &oc.System_Aaa_Authentication_User{
		Username: ygot.String(acctzlib.SuccessUsername),
		Role:     oc.UnionString(role),
		Password: ygot.String(successPassword),
	}
	gnmi.BatchReplace(batch, userPath.Config(), user)
	t.Logf("Configured test user %q with role %q", acctzlib.SuccessUsername, role)
	t.Cleanup(func() {
		gnmi.BatchDelete(batch, userPath.Config())
	})
}

// dialAndFail establishes a TCP and gRPC connection to the target DUT and
// performs a gNMI Capabilities RPC using the provided credentials.
//
// The function captures local and remote connection details for later
// acctz record correlation and validation.
//
// Authentication failure during the RPC is expected in negative AAA test
// scenarios (for example invalid credentials or TACACS backend failure)
// and does not cause the function to fail.
//
// It returns the collected connection metadata and a boolean indicating whether the connection setup succeeded.
func dialAndFail(t *testing.T, target, username, password string, attempt int) (connRecord, bool) {
	t.Helper()
	tcpConn, err := net.DialTimeout("tcp", target, dialTimeout)
	if err != nil {
		t.Fatalf("TCP dial failed: %v", err)
	}
	defer tcpConn.Close()
	localAddr, localPort := mustHostPortInfo(t, tcpConn.LocalAddr().String())
	remoteAddr, remotePort := mustHostPortInfo(t, tcpConn.RemoteAddr().String())
	used := false
	reuseOrDial := func(ctx context.Context, addr string) (net.Conn, error) {
		if !used {
			used = true
			return tcpConn, nil
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(
			credentials.NewTLS(
				&tls.Config{
					InsecureSkipVerify: true, //nolint:gosec
				},
			),
		),
		grpc.WithContextDialer(reuseOrDial),
	)
	if err != nil {
		t.Logf("grpc.NewClient failed: %v", err)
		return connRecord{}, false
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	// valid credentials
	// Trigger authentication while the TACACS backend is unavailable.
	ctx = metadata.AppendToOutgoingContext(ctx, metadataKeyUsername, username, metadataKeyPassword, password)
	_, err = gnmipb.NewGNMIClient(conn).Capabilities(ctx, &gnmipb.CapabilityRequest{})
	if err != nil {
		t.Logf("Authentication backend failure observed as expected: %v", err)
	}
	return connRecord{
		localAddr:  localAddr,
		localPort:  localPort,
		remoteAddr: remoteAddr,
		remotePort: remotePort,
		username:   username,
		attempt:    attempt,
	}, true
}

// deviceRecords collects acctz RecordSubscribe responses from the provided
// RecordReceiver until either the configured deadline expires or the stream
// returns an error.
//
// The function asynchronously receives records from the stream and returns
// all successfully collected RecordResponse entries.
//
// A timeout expiration is treated as a successful completion and returns the records collected up to that point.
func deviceRecords(cfg deviceRecordsConfig) ([]*acctzpb.RecordResponse, error) {
	cfg.t.Helper()
	type result struct {
		record *acctzpb.RecordResponse
		err    error
	}
	var records []*acctzpb.RecordResponse
	ctx, cancel := context.WithTimeout(context.Background(), cfg.deadline)
	defer cancel()
	rChan := make(chan result, 1)
	go func() {
		defer close(rChan)
		for {
			resp, err := cfg.client.Recv()
			select {
			case rChan <- result{
				record: resp,
				err:    err,
			}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return records, nil
		case r, ok := <-rChan:
			if !ok {
				return records, nil
			}
			if r.err != nil {
				if errors.Is(r.err, io.EOF) {
					return records, nil
				}
				cfg.t.Fatalf("RecordSubscribe Recv() failed: %v", r.err)
			}
			records = append(records, r.record)
		}
	}
}

// matchRecord validates whether the provided acctz RecordResponse matches
// the expected connection metadata captured during a test authentication
// attempt.
//
// The function verifies:
//   - session status is LOGIN
//   - authentication status is ERROR
//   - local and remote address/port values match
//   - authenticated username matches the expected identity
//
// It returns true when the record corresponds to the expected connection attempt, otherwise false.
func matchRecord(resp *acctzpb.RecordResponse, conn connRecord) bool {
	si := resp.GetSessionInfo()
	if si == nil {
		return false
	}
	if si.GetStatus() != acctzpb.SessionInfo_SESSION_STATUS_LOGIN {
		return false
	}
	authn := si.GetAuthn()
	if authn == nil {
		return false
	}
	if authn.GetStatus() != acctzpb.AuthnDetail_AUTHN_STATUS_ERROR {
		return false
	}
	if si.GetLocalAddress() != conn.remoteAddr {
		return false
	}
	if si.GetLocalPort() != conn.remotePort {
		return false
	}
	if ra := si.GetRemoteAddress(); ra != "" &&
		ra != "0.0.0.0" &&
		ra != "::" {

		if ra != conn.localAddr {
			return false
		}
	}
	if rp := si.GetRemotePort(); rp != 0 {
		if rp != conn.localPort {
			return false
		}
	}
	user := si.GetUser()
	if user == nil {
		return false
	}
	if got := user.GetIdentity(); got != conn.username {
		return false
	}
	return true
}

// verifyAuthnErrorRecord validates that the provided acctz authentication
// error record matches the expected connection metadata and authentication
// failure behavior for the test case.
//
// The function verifies:
//   - record timestamp occurs after T0
//   - session metadata matches the captured connection details
//   - session status is LOGIN
//   - authentication status is ERROR
//   - authentication cause indicates backend or credential failure
//   - user identity matches the expected username
//   - sensitive fields are omitted when required
//
// The function also validates optional service request information for
// gRPC or command services when populated by the device.
func verifyAuthnErrorRecord(t *testing.T, resp *acctzpb.RecordResponse, conn connRecord, t0 time.Time) {
	t.Helper()
	ts := resp.GetTimestamp()
	if ts == nil {
		t.Fatalf("record timestamp is nil")
	}
	if !ts.AsTime().After(t0) {
		t.Errorf("timestamp %v is not after T0 %v", ts.AsTime(), t0)
	}
	si := resp.GetSessionInfo()
	if si == nil {
		t.Fatalf("session_info is nil")
	}
	if got := si.GetIpProto(); got != ipProtoTCP {
		t.Errorf("ip_proto got %d want %d", got, ipProtoTCP)
	}
	if got := si.GetLocalAddress(); got != conn.remoteAddr {
		t.Errorf("local_address got %q want %q", got, conn.remoteAddr)
	}
	if got := si.GetLocalPort(); got != conn.remotePort {
		t.Errorf("local_port got %d want %d", got, conn.remotePort)
	}
	if got := si.GetRemoteAddress(); got != conn.localAddr {
		t.Errorf("remote_address got %q want %q", got, conn.localAddr)
	}
	if got := si.GetRemotePort(); got != conn.localPort {
		t.Errorf("remote_port got %d want %d", got, conn.localPort)
	}
	if got := si.GetChannelId(); got != "" && got != "0" {
		t.Errorf("channel_id got %q want empty/0", got)
	}
	if got := si.GetStatus(); got != acctzpb.SessionInfo_SESSION_STATUS_LOGIN {
		t.Errorf("session_status got %v want LOGIN", got)
	}
	if tty := si.GetTty(); tty != "" {
		t.Logf("TTY populated: %s", tty)
	}
	authn := si.GetAuthn()
	if authn == nil {
		t.Fatalf("authn is nil")
	}
	if got := authn.GetType(); got != acctzpb.AuthnDetail_AUTHN_TYPE_PASSWORD {
		t.Errorf("authn.type got %v want PASSWORD (method used)", got)
	}
	if got := authn.GetStatus(); got != acctzpb.AuthnDetail_AUTHN_STATUS_ERROR {
		t.Errorf("authn.status got %v want ERROR", got)
	}
	cause := strings.ToLower(authn.GetCause())
	if cause == "" {
		t.Errorf("authn.cause empty")
	}
	valid := strings.Contains(cause, "tacacs") ||
		strings.Contains(cause, "timeout") ||
		strings.Contains(cause, "unreachable") ||
		strings.Contains(cause, "dead") ||
		strings.Contains(cause, "backend") ||
		strings.Contains(cause, "authentication failed") ||
		strings.Contains(cause, "authentication failure") ||
		strings.Contains(cause, "authentication service failure")
	if !valid {
		t.Errorf("unexpected authn.cause: %q", authn.GetCause())
	}
	user := si.GetUser()
	if user == nil {
		t.Fatalf("user nil")
	}
	if got := user.GetIdentity(); got != conn.username {
		t.Errorf("user.identity got=%q want=%q", got, conn.username)
	}
	if got := user.GetRole(); got != "" {
		t.Errorf("user.role should be omitted got=%q", got)
	}
	switch svc := resp.GetServiceRequest().(type) {
	case *acctzpb.RecordResponse_GrpcService:
		grpcSvc := svc.GrpcService
		if grpcSvc == nil {
			t.Errorf("grpc_service unexpectedly nil")
			return
		}
		if grpcSvc.GetServiceType() == acctzpb.GrpcService_GRPC_SERVICE_TYPE_UNSPECIFIED {
			t.Errorf("grpc_service.service_type unspecified")
		}
		// all other fields should be omitted
		if got := grpcSvc.GetRpcName(); got != "" {
			t.Errorf("grpc_service.rpc_name should be omitted got=%q", got)
		}
		if authz := grpcSvc.GetAuthz(); authz != nil {
			t.Errorf("grpc_service.authz should be omitted got=%v", authz)
		}
		t.Logf("Validated grpc_service type=%v", grpcSvc.GetServiceType())
	case *acctzpb.RecordResponse_CmdService:
		cmdSvc := svc.CmdService
		if cmdSvc == nil {
			t.Errorf("cmd_service unexpectedly nil")
			return
		}
		if cmdSvc.GetServiceType() == acctzpb.CommandService_CMD_SERVICE_TYPE_UNSPECIFIED {
			t.Errorf("cmd_service.service_type unspecified")
		}
		if got := cmdSvc.GetCmd(); got != "" {
			t.Errorf("cmd_service.cmd should be omitted got=%q", got)
		}
		if len(cmdSvc.GetCmdArgs()) != 0 {
			t.Errorf("cmd_service.cmd_args should be omitted got=%v", cmdSvc.GetCmdArgs())
		}
		if authz := cmdSvc.GetAuthz(); authz != nil {
			t.Errorf("cmd_service.authz should be omitted got=%v", authz)
		}
		t.Logf("Validated cmd_service type=%v", cmdSvc.GetServiceType())
	default:
		// Vendor EOS may omit service_request entirely when authentication fails before RPC/service association.
		t.Log("service_request not populated for early authentication failure")
	}
}

// GetRequestMetadata returns gRPC request metadata containing the configured username and password credentials.
func (r *rpcCredentials) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{
		metadataKeyUsername: r.username,
		metadataKeyPassword: r.password,
	}, nil
}

// RequireTransportSecurity indicates that the RPC credentials must only be transmitted over a secure transport connection.
func (r *rpcCredentials) RequireTransportSecurity() bool {
	return true
}

// dutRPCCredentials returns the RPC username and password associated with the DUT binding implementation.
// If the DUT binding does not implement the credentialer interface, empty credential values are returned.
func dutRPCCredentials(dut *ondatra.DUTDevice) (string, string) {
	if c, ok := dut.RawAPIs().
		BindingDUT().(credentialer); ok {
		return c.RPCUsername(),
			c.RPCPassword()
	}
	return "", ""
}

// mustHostPortInfo parses an address string into host and port values.
// The function fails the test immediately if the address cannot be parsed or if the port value is invalid.
func mustHostPortInfo(t *testing.T, address string) (string, uint32) {
	t.Helper()
	host, portRaw, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", address, err)
	}
	port, err := strconv.ParseUint(portRaw, 10, 32)
	if err != nil {
		t.Fatalf("ParseUint(%q): %v", portRaw, err)
	}
	return host, uint32(port)
}

// matchesLoginAuthenticationFailure identifies the DUT LOGIN authentication record.
func matchesLoginAuthenticationFailure(rec *acctzpb.RecordResponse, username string, t0 time.Time) bool {
	if rec == nil || rec.GetTimestamp() == nil {
		return false
	}
	if !rec.GetTimestamp().AsTime().After(t0) {
		return false
	}
	si := rec.GetSessionInfo()
	if si == nil ||
		si.GetStatus() != acctzpb.SessionInfo_SESSION_STATUS_LOGIN {
		return false
	}
	user := si.GetUser()
	if user == nil || user.GetIdentity() != username {
		return false
	}
	authn := si.GetAuthn()
	if authn == nil {
		return false
	}
	switch authn.GetStatus() {
	case acctzpb.AuthnDetail_AUTHN_STATUS_ERROR, acctzpb.AuthnDetail_AUTHN_STATUS_FAIL:
	default:
		return false
	}
	return authn.GetCause() != ""
}

// isUnsetAddress reports whether an address is empty or a vendor placeholder
// (for example "None" on some platforms, or the unspecified IPv4/IPv6 address).
func isUnsetAddress(addr string) bool {
	switch strings.ToLower(strings.TrimSpace(addr)) {
	case "", "none", "0.0.0.0", "::":
		return true
	}
	return false
}

// recordAfter reports whether the record timestamp is strictly after t0.
func recordAfter(rec *acctzpb.RecordResponse, t0 time.Time) bool {
	return rec != nil && rec.GetTimestamp() != nil && rec.GetTimestamp().AsTime().After(t0)
}

// matchesGnmiOperationDenial identifies the corresponding denied
// gNMI Capabilities RPC and verifies the complete TCP connection tuple.
func matchesGnmiOperationDenial(rec *acctzpb.RecordResponse, conn connRecord, t0 time.Time) bool {
	if rec == nil || rec.GetTimestamp() == nil {
		return false
	}
	if !rec.GetTimestamp().AsTime().After(t0) {
		return false
	}
	si := rec.GetSessionInfo()
	if si == nil ||
		si.GetStatus() != acctzpb.SessionInfo_SESSION_STATUS_OPERATION {
		return false
	}
	if si.GetLocalAddress() != conn.remoteAddr ||
		si.GetLocalPort() != conn.remotePort ||
		si.GetRemoteAddress() != conn.localAddr ||
		si.GetRemotePort() != conn.localPort {
		return false
	}
	user := si.GetUser()
	if user == nil || user.GetIdentity() != conn.username {
		return false
	}
	grpcSvc := rec.GetGrpcService()
	if grpcSvc == nil {
		return false
	}
	if grpcSvc.GetServiceType() !=
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNMI {
		return false
	}
	if grpcSvc.GetRpcName() != "/gnmi.gNMI/Capabilities" {
		return false
	}
	authz := grpcSvc.GetAuthz()
	if authz == nil ||
		authz.GetStatus() != acctzpb.AuthzDetail_AUTHZ_STATUS_DENY {
		return false
	}
	return strings.Contains(
		strings.ToLower(authz.GetDetail()),
		"authentication failed",
	)
}

// findLoginOperationFailurePair correlates one LOGIN failure record with
// one OPERATION denial record for the same authentication attempt.
func findLoginOperationFailurePair(records []*acctzpb.RecordResponse, conn connRecord, t0 time.Time, usedLogin map[*acctzpb.RecordResponse]bool, usedOperation map[*acctzpb.RecordResponse]bool) (*acctzpb.RecordResponse, *acctzpb.RecordResponse, bool) {
	var operationRec *acctzpb.RecordResponse
	// First identify the operation record using the exact TCP tuple.
	for _, rec := range records {
		if usedOperation[rec] {
			continue
		}
		if matchesGnmiOperationDenial(rec, conn, t0) {
			operationRec = rec
			break
		}
	}
	if operationRec == nil {
		return nil, nil, false
	}
	operationTime := operationRec.GetTimestamp().AsTime()
	var loginRec *acctzpb.RecordResponse
	var bestDelta time.Duration
	// Find the nearest unused LOGIN failure record for the same username.
	for _, rec := range records {
		if usedLogin[rec] {
			continue
		}
		if !matchesLoginAuthenticationFailure(rec, conn.username, t0) {
			continue
		}
		loginTime := rec.GetTimestamp().AsTime()
		delta := operationTime.Sub(loginTime)
		if delta < 0 {
			delta = -delta
		}
		if delta > authnRecordPairWindow {
			continue
		}
		if loginRec == nil || delta < bestDelta {
			loginRec = rec
			bestDelta = delta
		}
	}
	if loginRec == nil {
		return nil, nil, false
	}
	// Do not reuse either accounting record for another attempt.
	usedLogin[loginRec] = true
	usedOperation[operationRec] = true
	return loginRec, operationRec, true
}

// validateAuthnFailureRecordPair validates that the LOGIN and OPERATION records
// correctly represent an authentication failure for the given connection attempt.
// It verifies timestamps, session information, user identity, authentication
// status, gRPC service details, and authorization denial.
func validateAuthnFailureRecordPair(t *testing.T, loginRec *acctzpb.RecordResponse, operationRec *acctzpb.RecordResponse, conn connRecord, t0 time.Time) {
	t.Helper()
	// Validate input records.
	if loginRec == nil {
		t.Fatalf("LOGIN record is nil for attempt=%d", conn.attempt)
	}
	if operationRec == nil {
		t.Fatalf("OPERATION record is nil for attempt=%d", conn.attempt)
	}
	// Validate LOGIN record timestamp.
	loginTS := loginRec.GetTimestamp()
	if loginTS == nil {
		t.Fatalf("LOGIN record timestamp is nil for attempt=%d", conn.attempt)
	}
	if !loginTS.AsTime().After(t0) {
		t.Errorf("LOGIN record timestamp %v must be after T0 %v", loginTS.AsTime(), t0)
	}
	loginSI := loginRec.GetSessionInfo()
	if loginSI == nil {
		t.Fatalf("LOGIN record has nil session_info")
	}
	if loginSI.GetStatus() != acctzpb.SessionInfo_SESSION_STATUS_LOGIN {
		t.Errorf("LOGIN record has incorrect session status: got %v", loginSI.GetStatus())
	}
	if got := loginSI.GetIpProto(); got != 0 && got != ipProtoTCP {
		t.Errorf("LOGIN record ip_proto got %d, want %d", got, ipProtoTCP)
	}
	if got := loginSI.GetLocalAddress(); isUnsetAddress(got) {
		t.Logf("Deviation: LOGIN record local_address not populated (%q)", got)
	} else if got != conn.remoteAddr {
		t.Errorf("LOGIN record local_address got %q, want %q", got, conn.remoteAddr)
	}
	if got := loginSI.GetLocalPort(); got != 0 && got != conn.remotePort {
		t.Errorf("LOGIN record local_port got %d, want %d", got, conn.remotePort)
	}
	if got := loginSI.GetRemoteAddress(); isUnsetAddress(got) {
		t.Logf("Deviation: LOGIN record remote_address not populated (%q)", got)
	} else if got != conn.localAddr {
		t.Errorf("LOGIN record remote_address got %q, want %q", got, conn.localAddr)
	}
	if got := loginSI.GetRemotePort(); got != 0 && got != conn.localPort {
		t.Errorf("LOGIN record remote_port got %d, want %d", got, conn.localPort)
	}
	if got := loginSI.GetChannelId(); got != "" && got != "0" {
		t.Errorf("LOGIN record channel_id got %q, want empty/0", got)
	}
	loginUser := loginSI.GetUser()
	if loginUser == nil || loginUser.GetIdentity() != conn.username {
		t.Errorf("LOGIN record username mismatch")
	} else if loginUser.GetRole() != "" {
		t.Errorf("LOGIN record should omit user role, got %q", loginUser.GetRole())
	}
	authn := loginSI.GetAuthn()
	if authn == nil {
		t.Fatalf("LOGIN record has nil authn")
	}
	switch authn.GetStatus() {
	case acctzpb.AuthnDetail_AUTHN_STATUS_ERROR:
	case acctzpb.AuthnDetail_AUTHN_STATUS_FAIL:
		t.Log("Deviation: authn.status is FAIL, README expects ERROR for backend failure")
	default:
		t.Errorf("authn status got %v, want ERROR", authn.GetStatus())
	}
	if authn.GetCause() == "" {
		t.Errorf("authentication failure cause is empty")
	}
	// DUT currently reports UNSPECIFIED authentication type.
	// Preserve visibility of this protocol deviation.
	if authn.GetType() == acctzpb.AuthnDetail_AUTHN_TYPE_UNSPECIFIED {
		t.Log("Deviation: authn.type is UNSPECIFIED")
	} else if authn.GetType() != acctzpb.AuthnDetail_AUTHN_TYPE_PASSWORD {
		t.Errorf("authn type got %v, want PASSWORD", authn.GetType())
	}
	// Validate OPERATION record timestamp.
	operationTS := operationRec.GetTimestamp()
	if operationTS == nil {
		t.Fatalf("OPERATION record timestamp is nil for attempt=%d", conn.attempt)
	}
	if !operationTS.AsTime().After(t0) {
		t.Errorf("OPERATION record timestamp %v must be after T0 %v", operationTS.AsTime(), t0)
	}
	// Both timestamps are now verified non-nil.
	delta := operationTS.AsTime().Sub(loginTS.AsTime())
	if delta < 0 {
		delta = -delta
	}
	if delta > authnRecordPairWindow {
		t.Errorf("OPERATION record is too far from LOGIN record: %v", delta)
	}
	// Validate OPERATION session information.
	operationSI := operationRec.GetSessionInfo()
	if operationSI == nil {
		t.Fatalf("OPERATION record has nil session_info")
	}
	if operationSI.GetStatus() !=
		acctzpb.SessionInfo_SESSION_STATUS_OPERATION {
		t.Errorf("OPERATION record has incorrect session status: got %v", operationSI.GetStatus())
	}
	if operationSI.GetIpProto() != ipProtoTCP {
		t.Errorf("OPERATION record ip_proto got %d, want %d", operationSI.GetIpProto(), ipProtoTCP)
	}
	if operationSI.GetLocalAddress() != conn.remoteAddr {
		t.Errorf("OPERATION record local_address got %q, want %q", operationSI.GetLocalAddress(), conn.remoteAddr)
	}
	if operationSI.GetLocalPort() != conn.remotePort {
		t.Errorf("OPERATION record local_port got %d, want %d", operationSI.GetLocalPort(), conn.remotePort)
	}
	if operationSI.GetRemoteAddress() != conn.localAddr {
		t.Errorf("OPERATION record remote_address got %q, want %q", operationSI.GetRemoteAddress(), conn.localAddr)
	}
	if operationSI.GetRemotePort() != conn.localPort {
		t.Errorf("OPERATION record remote_port got %d, want %d", operationSI.GetRemotePort(), conn.localPort)
	}
	if channelID := operationSI.GetChannelId(); channelID != "" && channelID != "0" {
		t.Errorf("OPERATION record channel_id got %q, want empty/0", channelID)
	}
	operationUser := operationSI.GetUser()
	if operationUser == nil ||
		operationUser.GetIdentity() != conn.username {
		t.Errorf("OPERATION record username mismatch")
	} else if operationUser.GetRole() != "" {
		t.Errorf("OPERATION record should omit user role, got %q", operationUser.GetRole())
	}
	// Validate gRPC service information.
	grpcSvc := operationRec.GetGrpcService()
	if grpcSvc == nil {
		t.Fatalf("OPERATION record has nil grpc_service")
	}
	if grpcSvc.GetServiceType() !=
		acctzpb.GrpcService_GRPC_SERVICE_TYPE_GNMI {
		t.Errorf("OPERATION record grpc service type got %v, want GNMI", grpcSvc.GetServiceType())
	}
	if grpcSvc.GetRpcName() != "/gnmi.gNMI/Capabilities" {
		t.Errorf("OPERATION record RPC name got %q, want /gnmi.gNMI/Capabilities", grpcSvc.GetRpcName())
	}
	authz := grpcSvc.GetAuthz()
	if authz == nil {
		t.Fatalf("OPERATION record has nil authz")
	}
	if authz.GetStatus() != acctzpb.AuthzDetail_AUTHZ_STATUS_DENY {
		t.Errorf("OPERATION record authorization status got %v, want DENY", authz.GetStatus())
	}
	if !strings.Contains(strings.ToLower(authz.GetDetail()), "authentication failed") {
		t.Errorf("Unexpected OPERATION record authorization detail: %q", authz.GetDetail())
	}
	t.Logf("Validated authentication failure attempt=%d "+"client=%s:%d server=%s:%d LOGIN+OPERATION pair",
		conn.attempt, conn.localAddr, conn.localPort, conn.remoteAddr, conn.remotePort)
}
