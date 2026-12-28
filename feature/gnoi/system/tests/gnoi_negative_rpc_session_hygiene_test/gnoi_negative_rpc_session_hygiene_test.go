// Copyright 2026 Google LLC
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

// Package gnoi_negative_rpc_session_hygiene_test implements gNOI-5.5: gNOI
// Negative RPC Error-Path and Management Session Hygiene.
//
// The test probes gNOI RPCs that end on an error path (UNIMPLEMENTED,
// zero-message half-close, out-of-order first message, and client cancel),
// checks that each ends with a status from its README accepted set, and checks
// after every probe that the DUT released the authenticated management session
// and the gRPC connection it allocated. The test pushes no configuration.
package gnoi_negative_rpc_session_hygiene_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	cmpb "github.com/openconfig/gnoi/cert"
	cpb "github.com/openconfig/gnoi/containerz"
	dpb "github.com/openconfig/gnoi/diag"
	fpb "github.com/openconfig/gnoi/file"
	ospb "github.com/openconfig/gnoi/os"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/gnoigo"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/binding/introspect"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Test parameters from the README `Test parameters` table.
const (
	rpcTimeout           = 2 * time.Minute  // <rpc_timeout>
	gnmiConfigTimeout    = 2 * time.Minute  // <gnmi_timeout> for one <config_subtrees> path
	gnmiTimeout          = time.Minute      // <gnmi_timeout> for every other gNMI.Get
	unresponsiveLimit    = 3                // <unresponsive_limit>
	leakStopThreshold    = 16               // <leak_stop_threshold>
	probeBudgetFactor    = 300              // <probe_budget> = 300 x <effective_interval>, capped by the test deadline
	invariantBudget      = 10 * time.Minute // <invariant_budget>
	cleanupBudget        = 15 * time.Minute // <cleanup_budget>
	settleTimeoutMin     = 30 * time.Second // <settle_timeout> = max(30 s, settleFactor x <effective_interval>)
	settleFactor         = 4                // <settle_timeout> scaling with <effective_interval>
	pollDivisor          = 6                // <poll_interval> = <settle_timeout> / 6
	sampleInterval       = 5 * time.Second  // <sample_interval>
	steadySamples        = 3                // steady-state sentinel samples used to measure <effective_interval>
	warmupSamples        = 3                // oracle samples per stream awaited in Setup Step 4 to measure its interval
	repeatFactor         = 5                // <repeat_factor>
	burstChannels        = 4                // <burst_channels>
	burstTotal           = 142              // <burst_total>: repetition RPCs of gNOI-5.5.3 Steps 2 and 3
	baselineSessionLimit = 16               // <baseline_session_limit>
	sentinelGapFactor    = 3                // <sentinel_gap> = 3 x <effective_interval>
	stagingTolerance     = 10               // <staging_tolerance>, in megabytes (the unit of mount-point/state/available)
	maxRemovalPolls      = 7                // bounded gNOI poll: at most 7 calls

	bertOpID           = "gnoi-conformance-nonexistent-bert-op" // <bert_op_id>
	nonexistentVersion = "0.0.0-gnoi-conformance-nonexistent"   // <nonexistent_version>
	// undefinedMethod is <undefined_method>: a method that no gNOI service
	// defines, so every DUT must reject it (U9).
	undefinedMethod  = "/gnoi.system.System/GnoiConformanceUndefinedMethod"
	pingDestination  = "192.0.2.1"                              // <ping_destination> (RFC 5737 TEST-NET-1)
	pingCount        = 60                                       // <ping_count>
	pingInterval     = time.Second                              // 1 s apart (README <ping_count>)
	nonexistentFile  = "gnoi_conformance_nonexistent_file.txt"  // <nonexistent_file> name
	cancelFile       = "gnoi_conformance_cancel_after_open.txt" // <cancel_file> name
	probeFile        = "gnoi_conformance_scratch_probe.txt"     // <probe_file> name
	probeFileContent = "scratch-probe"
	testFilePrefix   = "gnoi_conformance_"

	contentsBeforeOpen     = "contents-before-open" // N1a payload (20 bytes)
	unexpectedPackageBytes = "unexpected-package-bytes"
	unexpectedOSContent    = "unexpected-os-content"
	unexpectedImageChunk   = "unexpected-image-chunk"
	rollbackReason         = "gnoi-conformance-rollback-without-set"
	cancelContents         = "cancel-after-open-192.0.2.1-2001:db8::1"
	// cancelPerms carries the octal digits directly, per gnoi/file/file.proto.
	cancelPerms = 644

	// grpcCodeInvalidArgument is google.rpc.Code INVALID_ARGUMENT as carried in
	// containerz DeployResponse.image_transfer_error.code.
	grpcCodeInvalidArgument = int32(codes.InvalidArgument)
)

// Raw gRPC method names of the gNOI BootConfig service. SetBootConfigVerified
// is newer than the pinned gNOI release, so the BootConfig RPCs are called on
// the probe channel with a pass-through codec and hand-encoded messages
// instead of a generated BootConfig client.
const (
	bootConfigGetMethod         = "/gnoi.bootconfig.BootConfig/GetBootConfig"
	bootConfigSetMethod         = "/gnoi.bootconfig.BootConfig/SetBootConfig"
	bootConfigSetVerifiedMethod = "/gnoi.bootconfig.BootConfig/SetBootConfigVerified"
)

var (
	// scratchCandidates is the <scratch_dir> candidate order from the README,
	// the same order as gNOI-5.4.
	scratchCandidates = []string{"harddisk:", "harddisk:/", "/misc/disk1", "/tmp", "/var/tmp", "/mnt/flash"}
	// configSubtrees is <config_subtrees>.
	configSubtrees = []string{"/system/config", "/system/grpc-servers", "/system/aaa"}
	// usernameLeaves are the leaf names accepted as the session username.
	usernameLeaves = map[string]bool{"username": true, "user-name": true, "user": true}
	// sensitiveLeafWords mark leaves that hold credentials (for example
	// secret-key or password): they are compared like every other leaf, but
	// their values are never logged (README `Sensitive leaves`).
	sensitiveLeafWords = []string{"password", "secret", "key"}
	// errReadDenied reports a <config_subtrees> read that the DUT denied with
	// PERMISSION_DENIED (for example, because of an authorization policy).
	errReadDenied = errors.New("read denied (PERMISSION_DENIED)")
)

// settleFor returns <settle_timeout> for an <effective_interval>: the larger
// of 30 seconds and 4 x <effective_interval>, so that the oracle can always
// see an entry leave within it.
func settleFor(interval time.Duration) time.Duration {
	if s := settleFactor * interval; s > settleTimeoutMin {
		return s
	}
	return settleTimeoutMin
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// ---------------------------------------------------------------------------
// Raw protobuf helpers for the BootConfig RPCs.
// ---------------------------------------------------------------------------

// rawCodec passes already-encoded protobuf bytes through gRPC unchanged.
type rawCodec struct{}

func (rawCodec) Marshal(v any) ([]byte, error) {
	b, ok := v.(*[]byte)
	if !ok {
		return nil, fmt.Errorf("rawCodec: unsupported message type %T", v)
	}
	return *b, nil
}

func (rawCodec) Unmarshal(data []byte, v any) error {
	b, ok := v.(*[]byte)
	if !ok {
		return fmt.Errorf("rawCodec: unsupported message type %T", v)
	}
	*b = append([]byte(nil), data...)
	return nil
}

// Name returns "proto" so the content-type stays application/grpc+proto.
func (rawCodec) Name() string { return "proto" }

// Field numbers of the hand-encoded BootConfig messages. They are taken from
// gnoi/bootconfig/bootconfig.proto and bootz/proto/bootz.proto (the generated
// Go packages of these protos are not a dependency of this test):
//
//	GetBootConfigResponse        { bootz.BootConfig boot_config = 1; }
//	SetBootConfigRequest         { bootz.BootConfig boot_config = 1; ... }
//	bootz.BootConfig             { google.protobuf.Struct metadata = 1;
//	                               bytes vendor_config = 2; bytes oc_config = 3;
//	                               google.protobuf.Struct bootloader_config = 4;
//	                               bytes dynamic_vendor_config = 5;
//	                               bytes dynamic_oc_config = 6; }
//	SetBootConfigVerifiedRequest { oneof set_request { SetBootConfigRequest set = 1;
//	                               RollbackRequest rollback = 2;
//	                               FinalizeRequest finalize = 3; } }
//	RollbackRequest              { string reason = 1; }
//
// Keep these values in sync with those proto files.
const (
	fieldGetBootConfigRespBootConfig   = 1
	fieldSetBootConfigReqBootConfig    = 1
	fieldBootConfigMetadata            = 1
	fieldBootConfigBootloaderConfig    = 4
	fieldBootConfigDynamicVendorConfig = 5
	fieldBootConfigDynamicOCConfig     = 6
	fieldSetVerifiedRollback           = 2
	fieldSetVerifiedFinalize           = 3
	fieldRollbackReason                = 1

	// maxFieldNumber is the largest valid protobuf field number (2^29 - 1).
	maxFieldNumber = 1<<29 - 1
)

// wireField is one parsed top-level protobuf field.
type wireField struct {
	num     uint64
	raw     []byte // complete encoding, including the tag
	payload []byte // payload of a length-delimited field
}

// appendBytesField appends a length-delimited field.
func appendBytesField(b []byte, num uint64, data []byte) []byte {
	b = binary.AppendUvarint(b, num<<3|2)
	b = binary.AppendUvarint(b, uint64(len(data)))
	return append(b, data...)
}

// parseWireFields splits an encoded message into its top-level fields. It
// rejects truncated input, overlong varints, field number 0 or above 2^29 - 1,
// and the deprecated group wire types 3 and 4.
func parseWireFields(b []byte) ([]wireField, error) {
	var out []wireField
	for len(b) > 0 {
		tag, n := binary.Uvarint(b) // n < 0 on a varint overflowing 64 bits
		if n <= 0 {
			return nil, errors.New("invalid field tag")
		}
		if num := tag >> 3; num == 0 || num > maxFieldNumber {
			return nil, fmt.Errorf("invalid field number %d", num)
		}
		size, payload, err := wireFieldSize(b[n:], tag&7)
		if err != nil {
			return nil, err
		}
		end := n + size
		out = append(out, wireField{num: tag >> 3, raw: b[:end], payload: payload})
		b = b[end:]
	}
	return out, nil
}

// wireFieldSize returns the encoded size after the tag and, for
// length-delimited fields, the payload. The returned size never exceeds
// len(b).
func wireFieldSize(b []byte, wireType uint64) (int, []byte, error) {
	switch wireType {
	case 0:
		if _, n := binary.Uvarint(b); n > 0 {
			return n, nil, nil
		}
	case 1:
		if len(b) >= 8 {
			return 8, nil, nil
		}
	case 2:
		l, n := binary.Uvarint(b)
		if n <= 0 {
			break
		}
		rest := b[n:]
		// Compare as uint64 before any conversion to int: l comes from the
		// wire and can be up to 2^64 - 1, which would overflow int (or turn
		// negative) if converted first. After this check l <= len(rest), so
		// the conversion below is exact.
		if l > uint64(len(rest)) {
			break
		}
		return n + int(l), rest[:l], nil
	case 5:
		if len(b) >= 4 {
			return 4, nil, nil
		}
	}
	return 0, nil, fmt.Errorf("unsupported or truncated wire type %d", wireType)
}

// bootConfigOf returns GetBootConfigResponse.boot_config (field 1).
func bootConfigOf(resp []byte) ([]byte, error) {
	fields, err := parseWireFields(resp)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if f.num == fieldGetBootConfigRespBootConfig {
			return f.payload, nil
		}
	}
	return nil, nil
}

// stripDynamicConfig removes bootz.BootConfig dynamic_vendor_config (5) and
// dynamic_oc_config (6), which SetBootConfig must reject.
func stripDynamicConfig(bootConfig []byte) ([]byte, error) {
	fields, err := parseWireFields(bootConfig)
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, f := range fields {
		if f.num != fieldBootConfigDynamicVendorConfig && f.num != fieldBootConfigDynamicOCConfig {
			out = append(out, f.raw...)
		}
	}
	return out, nil
}

// setVerifiedRequest builds a SetBootConfigVerifiedRequest: "" leaves the
// set_request oneof unset, "finalize" sets finalize {}, "rollback" sets
// rollback {reason}.
func setVerifiedRequest(kind string) []byte {
	switch kind {
	case "finalize":
		return appendBytesField(nil, fieldSetVerifiedFinalize, nil)
	case "rollback":
		return appendBytesField(nil, fieldSetVerifiedRollback, appendBytesField(nil, fieldRollbackReason, []byte(rollbackReason)))
	default:
		return []byte{}
	}
}

// canonFields returns the canonical encodings of the top-level fields of b,
// canonicalizing the fields listed in nested with their canonicalizer.
func canonFields(b []byte, nested map[uint64]func([]byte) string, sorted bool) string {
	fields, err := parseWireFields(b)
	if err != nil {
		return "invalid:" + string(b)
	}
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if fn, ok := nested[f.num]; ok && f.payload != nil {
			out = append(out, fmt.Sprintf("%d{%s}", f.num, fn(f.payload)))
			continue
		}
		out = append(out, fmt.Sprintf("%x", f.raw))
	}
	if sorted {
		sort.Strings(out)
	}
	return strings.Join(out, ",")
}

// canonStruct canonicalizes a google.protobuf.Struct, whose map entries
// (field 1) have no defined wire order.
func canonStruct(b []byte) string {
	return canonFields(b, map[uint64]func([]byte) string{1: canonStructEntry}, true)
}

// canonStructEntry canonicalizes one Struct map entry (key 1, Value 2).
func canonStructEntry(b []byte) string {
	return canonFields(b, map[uint64]func([]byte) string{2: canonValue}, true)
}

// canonValue canonicalizes a google.protobuf.Value, recursing into
// struct_value (5) and list_value (6).
func canonValue(b []byte) string {
	return canonFields(b, map[uint64]func([]byte) string{5: canonStruct, 6: canonList}, true)
}

// canonList canonicalizes a google.protobuf.ListValue, keeping element order.
func canonList(b []byte) string {
	return canonFields(b, map[uint64]func([]byte) string{1: canonValue}, false)
}

// bootConfigEqual compares two encoded bootz.BootConfig messages field by
// field: metadata (1) and bootloader_config (4) are Structs compared as maps,
// and every other field is compared by value.
func bootConfigEqual(a, b []byte) bool {
	nested := map[uint64]func([]byte) string{fieldBootConfigMetadata: canonStruct, fieldBootConfigBootloaderConfig: canonStruct}
	return canonFields(a, nested, true) == canonFields(b, nested, true)
}

// ---------------------------------------------------------------------------
// Probe channels and results.
// ---------------------------------------------------------------------------

// probeConn is one dedicated gRPC channel to the DUT's gNOI service.
type probeConn struct {
	conn *grpc.ClientConn
	c    gnoigo.Clients
}

// dialProbe opens a new gNOI channel. Callers must close it. It uses the
// dialer resolved on the test goroutine, so that it never calls t.Fatalf and
// is safe in the burst goroutines.
func dialProbe(ctx context.Context, e *testEnv) (*probeConn, error) {
	conn, err := e.gnoiDialer.Dial(ctx)
	if err != nil {
		return nil, err
	}
	return &probeConn{conn: conn, c: gnoigo.NewClients(conn)}, nil
}

// invokeBootConfig calls a unary BootConfig RPC with raw bytes.
func (p *probeConn) invokeBootConfig(ctx context.Context, method string, req []byte) ([]byte, error) {
	var resp []byte
	err := p.conn.Invoke(ctx, method, &req, &resp, grpc.ForceCodec(rawCodec{}))
	return resp, err
}

// outcome records what a probe observed.
type outcome struct {
	err       error
	code      codes.Code
	timedOut  bool   // the client-side <rpc_timeout> expired
	notSent   bool   // the channel could not be opened; no RPC reached the DUT
	responses int    // number of streamed responses received
	detail    string // short human-readable summary for logs

	perPort         int
	perPortAllNotOK bool
	bertOpID        string
	bertPorts       []*tpb.Path
	canGenerate     *bool
	installErrors   []ospb.InstallError_Type
	installOther    int // InstallResponse messages without install_error
	deployErrCodes  []int32
}

func newOutcome(ctx context.Context, err error) outcome {
	o := outcome{err: err, code: status.Code(err)}
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || ctx.Err() == context.DeadlineExceeded) {
		o.code = codes.DeadlineExceeded
		o.timedOut = true
	}
	return o
}

func codeIn(c codes.Code, set ...codes.Code) bool {
	for _, s := range set {
		if c == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Ledger and circuit breaker.
// ---------------------------------------------------------------------------

// leakResult is the oracle verdict for one probe or probe block. err is set
// when the oracle subscription stopped before a verdict could be reached; the
// lists are then empty and must not be read as "no leak".
type leakResult struct {
	sessions     []string
	connections  []string
	unattributed []string
	err          error
}

// ledger is the cumulative record of every probe (README `Ledger`).
//
// Probes and auxiliary gNOI calls are kept apart: auxiliary calls (setup and
// precondition RPCs, non-mutation checks, BERT safety stops) count toward the
// per-RPC call totals used by the AAA admission counter check, and toward the
// auxiliary failure count, but never toward probe failures, so clean() and
// the failure deltas used by the subtests reflect probes and leaks only. A
// failing auxiliary call still fails the test through its caller (a setup
// failure, or the non-mutation result folded into the probe's own entry).
// All fields are guarded by mu; the ledger is shared by the burst goroutines.
type ledger struct {
	mu           sync.Mutex
	probes       int
	failures     int
	auxCalls     int
	auxFailures  int
	leakSessions []string
	leakConns    []string
	calls        map[string]int // RPC full method name -> calls sent
}

// record appends one probe result.
func (l *ledger) record(rpc string, failed bool, r leakResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.probes++
	if failed {
		l.failures++
	}
	if rpc != "" {
		l.calls[rpc]++
	}
	l.leakSessions = append(l.leakSessions, r.sessions...)
	l.leakConns = append(l.leakConns, r.connections...)
}

// recordLeaks appends the oracle verdict for a block of probes (setup RPCs, a
// repetition pass, or the burst) without counting a probe.
func (l *ledger) recordLeaks(r leakResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.leakSessions = append(l.leakSessions, r.sessions...)
	l.leakConns = append(l.leakConns, r.connections...)
}

// recordAux records one auxiliary gNOI call with outcome o. A call whose
// channel could not be opened (o.notSent) reached no DUT and is not counted
// as a call. A call that did not end within <rpc_timeout> also counts as a
// failure, because the gNOI-5.5.3 Step 1 escalation stop requires zero
// failures "including any RPC that did not end within <rpc_timeout>".
func (l *ledger) recordAux(rpc string, o outcome, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.auxCalls++
	if failed {
		l.auxFailures++
	}
	if o.timedOut {
		l.failures++
	}
	if !o.notSent && rpc != "" {
		l.calls[rpc]++
	}
}

// callCounts returns a copy of the per-RPC call counts.
func (l *ledger) callCounts() map[string]int {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]int, len(l.calls))
	for k, v := range l.calls {
		out[k] = v
	}
	return out
}

func (l *ledger) leaks() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.leakSessions) + len(l.leakConns)
}

func (l *ledger) failureCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failures
}

func (l *ledger) clean() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failures == 0 && len(l.leakSessions) == 0 && len(l.leakConns) == 0
}

// breaker implements the README `Circuit breaker` and `Early stop` rules.
type breaker struct {
	mu           sync.Mutex
	start        time.Time
	budget       time.Duration
	unresponsive int
	reason       string
}

func (b *breaker) trip(reason string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reason == "" {
		b.reason = reason
	}
}

func (b *breaker) addUnresponsive() {
	b.mu.Lock()
	b.unresponsive++
	n := b.unresponsive
	b.mu.Unlock()
	if n >= unresponsiveLimit {
		b.trip("circuit breaker tripped: unresponsive RPC limit reached")
	}
}

// tripped returns the stop reason, or "" while probing may continue.
func (b *breaker) tripped() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reason == "" && b.budget > 0 && time.Since(b.start) > b.budget {
		b.reason = "probe budget exhausted"
	}
	return b.reason
}

// ---------------------------------------------------------------------------
// Management server continuity sentinel (README `Management server
// continuity (sentinel)`).
// ---------------------------------------------------------------------------

type sentinel struct {
	mu        sync.Mutex
	cancel    context.CancelFunc
	conn      *grpc.ClientConn
	samples   []time.Time
	maxGap    time.Duration
	err       error
	interval  time.Duration // <effective_interval>
	synced    bool          // a sync_response arrived
	steady    []time.Time   // samples received after the sync_response
	ready     chan struct{} // closed once steadySamples steady-state samples arrived
	stopped   chan struct{} // closed when the subscription ends
	closeOnce sync.Once
	closed    bool
}

// startSentinel implements Setup Step 2 on a dedicated gNMI channel. It sets
// <effective_interval> from steady-state samples: the largest gap between the
// first steadySamples samples after the sync_response, so that the initial
// sample and startup jitter do not inflate it.
func startSentinel(t *testing.T, d *introspect.Dialer) *sentinel {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := d.Dial(ctx)
	if err != nil {
		cancel()
		t.Fatalf("Setup Step 2: dialing the sentinel gNMI channel failed: %v", err)
	}
	s := &sentinel{cancel: cancel, conn: conn, ready: make(chan struct{}), stopped: make(chan struct{})}
	stream, err := gpb.NewGNMIClient(conn).Subscribe(ctx)
	if err == nil {
		err = stream.Send(sampleSubscription(sampleInterval, &gpb.Path{Origin: "openconfig", Elem: []*gpb.PathElem{
			{Name: "system"}, {Name: "state"}, {Name: "current-datetime"}}}))
	}
	if err != nil {
		s.close()
		t.Fatalf("Setup Step 2: opening the sentinel subscription failed: %v", err)
	}
	go s.run(stream)
	select {
	case <-s.ready:
	case <-s.stopped:
		// An immediate Recv error (for example, a rejected subscription) fails
		// fast instead of waiting for <rpc_timeout>.
		s.mu.Lock()
		err := s.err
		s.mu.Unlock()
		s.close()
		t.Fatalf("Setup Step 2: the sentinel subscription ended before %d steady-state samples: %v", steadySamples, err)
	case <-time.After(rpcTimeout):
		s.mu.Lock()
		if !s.synced && len(s.samples) > steadySamples {
			// No sync_response: the samples after the first one are used.
			s.steady = append([]time.Time(nil), s.samples[1:steadySamples+1]...)
			t.Log("Setup Step 2: the sentinel sent no sync_response; <effective_interval> is measured from the samples after the first one")
		}
		n := len(s.steady)
		s.mu.Unlock()
		if n < steadySamples {
			s.close()
			t.Fatalf("Setup Step 2: the sentinel did not deliver %d steady-state samples within %v", steadySamples, rpcTimeout)
		}
	}
	s.mu.Lock()
	s.interval = steadyInterval(s.steady[:steadySamples])
	// Gaps before the steady state (the initial sample and startup jitter)
	// are not a restart: <sentinel_gap> applies from here on.
	s.maxGap = 0
	s.mu.Unlock()
	t.Logf("Setup Step 2: sentinel running; <effective_interval> = %v", s.interval)
	return s
}

// steadyInterval returns the largest gap between consecutive samples, and at
// least <sample_interval>.
func steadyInterval(samples []time.Time) time.Duration {
	interval := sampleInterval
	for i := 1; i < len(samples); i++ {
		if gap := samples[i].Sub(samples[i-1]); gap > interval {
			interval = gap
		}
	}
	return interval
}

func (s *sentinel) run(stream subscribeStream) {
	defer close(s.stopped)
	for {
		resp, err := stream.Recv()
		if err != nil {
			s.mu.Lock()
			if s.err == nil {
				s.err = err
			}
			s.mu.Unlock()
			return
		}
		if resp.GetSyncResponse() {
			s.mu.Lock()
			s.synced = true
			s.mu.Unlock()
			continue
		}
		if resp.GetUpdate() == nil {
			continue
		}
		s.mu.Lock()
		now := time.Now()
		if n := len(s.samples); n > 0 {
			if gap := now.Sub(s.samples[n-1]); gap > s.maxGap {
				s.maxGap = gap
			}
		}
		s.samples = append(s.samples, now)
		if s.synced {
			s.steady = append(s.steady, now)
			if len(s.steady) == steadySamples {
				close(s.ready)
			}
		}
		s.mu.Unlock()
	}
}

// healthy reports whether the sentinel has streamed continuously with no gap
// longer than <sentinel_gap>.
func (s *sentinel) healthy() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gapLimit := sentinelGapFactor * s.interval
	if s.err != nil {
		return false, fmt.Sprintf("stream ended: %v", s.err)
	}
	if s.maxGap > gapLimit {
		return false, fmt.Sprintf("gap %v exceeds %v", s.maxGap, gapLimit)
	}
	if n := len(s.samples); n > 0 && time.Since(s.samples[n-1]) > gapLimit {
		return false, fmt.Sprintf("no sample for %v", time.Since(s.samples[n-1]))
	}
	return true, ""
}

// isClosed reports whether the test closed the sentinel on purpose.
func (s *sentinel) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *sentinel) close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.err == nil {
			s.err = errors.New("closed by test")
		}
		s.mu.Unlock()
		s.cancel()
		s.conn.Close()
	})
}

// ---------------------------------------------------------------------------
// Session and connection oracle (README `Session and connection oracle`).
// ---------------------------------------------------------------------------

// subscribeStream is the subset of the gNMI Subscribe client stream used here.
type subscribeStream interface {
	Send(*gpb.SubscribeRequest) error
	Recv() (*gpb.SubscribeResponse, error)
}

type seenEntry struct {
	lastSeen time.Time
	src      *oracleStream // the stream that carries the entry
	address  string        // connections
	username string        // sessions
}

// snapshot is the set of entries present at one point in time.
type snapshot struct {
	conns    map[string]string // key -> address
	sessions map[string]string // ID -> username
}

// sampleTrack follows the samples of one kind of data on an oracle stream:
// the list entries (connections or sessions) or the heartbeat. Tracking them
// separately keeps a heartbeat that the DUT samples out of phase with the
// list from merging into, or closing, a list sample.
type sampleTrack struct {
	got        bool
	last       time.Time   // last notification of this kind
	cycleStart time.Time   // first notification of the latest sample
	doneStart  time.Time   // first notification of the sample before it
	starts     []time.Time // starts of the first warmupSamples samples
}

// add records a notification of this kind received at now. A notification
// starts a new sample when the previous one of this kind is burstGap or more
// older, or when the current sample started burstGap or more earlier, so a
// stream that never goes silent still advances from sample to sample.
func (k *sampleTrack) add(now time.Time, burstGap time.Duration) {
	if !k.got || now.Sub(k.last) >= burstGap || now.Sub(k.cycleStart) >= burstGap {
		k.doneStart, k.cycleStart = k.cycleStart, now
		if len(k.starts) < warmupSamples {
			k.starts = append(k.starts, now)
		}
	}
	k.got, k.last = true, now
}

// completeStart returns when the latest complete sample of this kind started,
// or the zero time when none is complete yet: a sample is complete once no
// notification of its kind has arrived for burstGap, or the next one started.
func (k *sampleTrack) completeStart(now time.Time, burstGap time.Duration) time.Time {
	if k.got && now.Sub(k.last) >= burstGap {
		return k.cycleStart
	}
	return k.doneStart
}

// oracleStream is one long-lived subscription of the oracle. The oracle
// opens one stream per schema origin, so that each stream carries its origin
// once in the request prefix. Each stream has its own sample interval, and
// its list samples and heartbeat samples are tracked separately from its
// liveness (any notification).
type oracleStream struct {
	origin     string
	paths      []*gpb.Path
	heartbeat  bool          // the stream also samples heartbeatPath
	interval   time.Duration // this stream's sample interval (Setup Step 4)
	gotFirst   bool          // a non-empty notification or sync_response arrived
	gotData    bool          // a non-empty notification arrived
	lastUpdate time.Time     // last non-empty notification (liveness)
	maxGap     time.Duration // longest gap between notifications (liveness)
	list       sampleTrack   // samples that carry connection or session entries
	hb         sampleTrack   // samples that carry the heartbeat
	err        error         // why the stream ended
}

// burstGap is half of the stream's sample interval (see sampleTrack.add).
func (s *oracleStream) burstGap() time.Duration { return s.interval / 2 }

// presence is 1.5 x the stream's sample interval (README `Presence rule`).
func (s *oracleStream) presence() time.Duration { return s.interval * 3 / 2 }

// measured returns the samples that measure the stream's interval in Setup
// Step 4: the heartbeat, which is always present, on a stream that carries
// it, and otherwise the list (the session table always holds the oracle's
// own session).
func (s *oracleStream) measured() *sampleTrack {
	if s.heartbeat {
		return &s.hb
	}
	return &s.list
}

type oracle struct {
	mu           sync.Mutex
	cancel       context.CancelFunc
	connPath     *gpb.Path // nil when the DUT rejects the connection list path
	sessPath     *gpb.Path // nil when no session source is available
	conns        map[string]*seenEntry
	sessions     map[string]*seenEntry
	notify       chan struct{}
	interval     time.Duration // the longest stream interval (<effective_interval> or slower)
	streams      []*oracleStream
	pendingFirst int    // streams without a first sign of life yet
	connChecks   bool   // connection list populated (Setup Step 4)
	clientAddr   string // <client_address>, "" if attribution unavailable
	identity     string // test client identity, "" if unknown
	closeOnce    sync.Once
	closed       bool
	firstSample  chan struct{} // closed once every stream showed a sign of life
	stopOnce     sync.Once
	stopped      chan struct{} // closed when any stream ends
}

// newOracle returns an oracle without streams.
func newOracle(interval time.Duration) *oracle {
	return &oracle{
		conns:       map[string]*seenEntry{},
		sessions:    map[string]*seenEntry{},
		notify:      make(chan struct{}, 1),
		interval:    interval,
		firstSample: make(chan struct{}),
		stopped:     make(chan struct{}),
		cancel:      func() {},
	}
}

// heartbeatPath is /system/state/current-datetime. It is always present, so
// the OpenConfig oracle stream keeps delivering samples when the connection
// list is legitimately empty, and a silent stream really means a stall.
var heartbeatPath = &gpb.Path{Origin: "openconfig", Elem: []*gpb.PathElem{
	{Name: "system"}, {Name: "state"}, {Name: "current-datetime"}}}

// oracleGroups groups the oracle paths by origin, in first-seen order, and
// adds the heartbeat to the OpenConfig group. A native session stream needs
// no heartbeat: the session table always holds the oracle subscription's own
// session (Setup Step 4 learns the test client identity from it).
func oracleGroups(paths []*gpb.Path) []*oracleStream {
	var out []*oracleStream
	byOrigin := map[string]*oracleStream{}
	for _, p := range paths {
		s, ok := byOrigin[p.GetOrigin()]
		if !ok {
			s = &oracleStream{origin: p.GetOrigin()}
			byOrigin[p.GetOrigin()] = s
			out = append(out, s)
		}
		s.paths = append(s.paths, p)
	}
	if s, ok := byOrigin[heartbeatPath.GetOrigin()]; ok {
		s.paths = append(s.paths, heartbeatPath)
		s.heartbeat = true
	}
	return out
}

// setStreams registers the streams before any of them starts. Every stream
// starts with the oracle's interval (<effective_interval>).
func (o *oracle) setStreams(streams []*oracleStream) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range streams {
		if s.interval == 0 {
			s.interval = o.interval
		}
	}
	o.streams = streams
	o.pendingFirst = len(streams)
}

// idle reports whether the oracle has no source to sample: the connection
// list path is rejected and no session source is configured, so every
// connection and session check is reported as not run.
func (o *oracle) idle() bool { return o.connPath == nil && o.sessPath == nil }

// parseNativePath splits "<origin>:<path>" into a gNMI path.
func parseNativePath(s string) (*gpb.Path, error) {
	origin := ""
	if i := strings.Index(s, ":"); i >= 0 && (!strings.Contains(s, "/") || i < strings.Index(s, "/")) {
		origin, s = s[:i], s[i+1:]
	}
	p, err := ygot.StringToStructuredPath(s)
	if err != nil {
		return nil, err
	}
	p.Origin = origin
	return p, nil
}

// sampleSubscription builds a STREAM subscription in SAMPLE mode. When every
// path has the same origin, the origin is carried once in the request prefix
// (as ygnmi does) instead of on each path, because some DUTs stream nothing
// for a list path whose origin is set only on the path.
func sampleSubscription(interval time.Duration, paths ...*gpb.Path) *gpb.SubscribeRequest {
	var prefix *gpb.Path
	if origin, ok := commonOrigin(paths); ok && origin != "" {
		prefix = &gpb.Path{Origin: origin}
	}
	var subs []*gpb.Subscription
	for _, p := range paths {
		if prefix != nil {
			p = &gpb.Path{Elem: p.GetElem()}
		}
		subs = append(subs, &gpb.Subscription{Path: p, Mode: gpb.SubscriptionMode_SAMPLE, SampleInterval: uint64(interval.Nanoseconds())})
	}
	return &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Prefix: prefix, Mode: gpb.SubscriptionList_STREAM, Encoding: gpb.Encoding_PROTO, Subscription: subs,
	}}}
}

// commonOrigin returns the origin shared by every path, and false when the
// paths have different origins (or there are none).
func commonOrigin(paths []*gpb.Path) (string, bool) {
	if len(paths) == 0 {
		return "", false
	}
	origin := paths[0].GetOrigin()
	for _, p := range paths[1:] {
		if p.GetOrigin() != origin {
			return "", false
		}
	}
	return origin, true
}

// startOracle opens the long-lived oracle subscriptions on the test's
// long-lived gNMI client (README `State reader`, Setup Step 4): one stream
// per schema origin. The subscriptions carry only the paths the DUT accepts:
// the connection list is included only when connList is true (see
// connListSupported).
func startOracle(t *testing.T, dut *ondatra.DUTDevice, gnoiServer string, interval time.Duration, connList bool) (*oracle, error) {
	t.Helper()
	o := newOracle(interval)
	var paths []*gpb.Path
	if connList {
		o.connPath = &gpb.Path{Origin: "openconfig", Elem: []*gpb.PathElem{
			{Name: "system"}, {Name: "grpc-servers"}, {Name: "grpc-server", Key: map[string]string{"name": gnoiServer}},
			{Name: "connections"}, {Name: "connection"}}}
		paths = append(paths, o.connPath)
	}
	if native := deviations.GrpcAaaSessionStateNativePath(dut); native != "" {
		p, err := parseNativePath(native)
		if err != nil {
			return nil, fmt.Errorf("Setup Step 4: invalid grpc_aaa_session_state_native_path %q: %v", native, err)
		}
		o.sessPath = p
		paths = append(paths, p)
	} else {
		t.Log("session-table check NOT RUN: no session source (grpc_aaa_session_state_native_path is empty)")
	}
	if o.idle() {
		// Nothing to sample: no subscription is opened, and every connection
		// and session check is reported as not run.
		t.Log("Setup Step 4: oracle NOT RUN: no connection list and no session source; every leak check is reported as not run")
		return o, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.cancel = cancel
	groups := oracleGroups(paths)
	o.setStreams(groups)
	for _, s := range groups {
		stream, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
		if err == nil {
			err = stream.Send(sampleSubscription(sampleInterval, s.paths...))
		}
		if err != nil {
			o.close()
			return nil, fmt.Errorf("Setup Step 4: opening the oracle subscription (origin %q) failed: %v", s.origin, err)
		}
		go o.run(s, stream)
	}
	// The warm-up (first sample, then warmupSamples samples on every stream)
	// is bounded by the larger of <settle_timeout> and <rpc_timeout>, so that
	// a native stream that samples every 20 to 30 seconds is not cut off.
	warm := o.settle()
	if warm < rpcTimeout {
		warm = rpcTimeout
	}
	deadline := time.Now().Add(warm)
	select {
	case <-o.firstSample:
	case <-o.stopped:
		err := o.endedErr()
		o.close()
		return nil, fmt.Errorf("Setup Step 4: the oracle subscription ended before its first sample: %v", err)
	case <-time.After(time.Until(deadline)):
		o.close()
		return nil, fmt.Errorf("Setup Step 4: the oracle subscription delivered no sample within %v", warm)
	}
	// Wait, on samples, until every stream has started warmupSamples
	// samples, and measure each stream's sample interval from them.
	warmed := o.waitUntil(context.Background(), deadline, func() bool {
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, s := range o.streams {
			if len(s.measured().starts) < warmupSamples {
				return false
			}
		}
		return true
	})
	// Fail fast: a stream that ended, or that did not deliver warmupSamples
	// samples (including a stream without any data), leaves no oracle.
	if err := o.endedErr(); err != nil {
		o.close()
		return nil, fmt.Errorf("Setup Step 4: the oracle subscription ended during its warm-up: %v", err)
	}
	if !warmed {
		status := o.warmupStatus()
		o.close()
		return nil, fmt.Errorf("Setup Step 4: the oracle warm-up did not complete within %v (%d samples needed per stream): %s", warm, warmupSamples, status)
	}
	o.adoptStreamIntervals(t)
	return o, nil
}

// endedErr returns why an oracle stream ended, or nil. Unlike streamErr it
// does not apply the stall gap, which is checked only after the warm-up.
func (o *oracle) endedErr() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, s := range o.streams {
		if s.err != nil {
			return fmt.Errorf("oracle stream (origin %q) ended: %v", s.origin, s.err)
		}
	}
	return nil
}

// warmupStatus lists the warm-up samples received per stream.
func (o *oracle) warmupStatus() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	var parts []string
	for _, s := range o.streams {
		parts = append(parts, fmt.Sprintf("origin %q: %d samples (data received: %v)", s.origin, len(s.measured().starts), s.gotData))
	}
	return strings.Join(parts, "; ")
}

// adoptStreamIntervals implements the oracle part of `Sample interval
// honoured by the DUT`: each stream's interval is the gap between its last 2
// warm-up samples, and never less than <effective_interval>. Every limit of
// a stream (burstGap, presence, stall gap) uses that stream's own interval,
// so a slower native stream or a warm-up spike on one stream never affects
// another stream; the oracle-wide waits (settle, second snapshot) use the
// longest stream interval. It also resets the stream gaps of the warm-up,
// so that startup jitter is not counted as a stall.
func (o *oracle) adoptStreamIntervals(t *testing.T) {
	o.mu.Lock()
	defer o.mu.Unlock()
	base := o.interval
	for _, s := range o.streams {
		if starts := s.measured().starts; len(starts) >= warmupSamples {
			if iv := starts[warmupSamples-1].Sub(starts[warmupSamples-2]); iv > base {
				t.Logf("Setup Step 4: the oracle stream (origin %q) samples every %v, more slowly than <effective_interval> %v; its limits use %v",
					s.origin, iv.Round(time.Millisecond), base.Round(time.Millisecond), iv.Round(time.Millisecond))
				s.interval = iv
			}
		}
		if s.interval > o.interval {
			o.interval = s.interval
		}
		s.maxGap = 0
	}
}

// presence is 1.5 x the longest stream interval; the presence rule itself is
// applied per stream (see presentLocked).
func (o *oracle) presence() time.Duration { return o.interval * 3 / 2 }

// settle returns <settle_timeout> for the longest stream interval.
func (o *oracle) settle() time.Duration { return settleFor(o.interval) }

// recheck is how often waitUntil re-checks its condition: half of the
// shortest burstGap of any stream, because a sample also completes when its
// stream goes silent.
func (o *oracle) recheck() time.Duration {
	o.mu.Lock()
	defer o.mu.Unlock()
	var r time.Duration
	for _, s := range o.streams {
		if bg := s.burstGap() / 2; bg > 0 && (r == 0 || bg < r) {
			r = bg
		}
	}
	if r == 0 {
		r = time.Second
	}
	return r
}

// completionMargin is the headroom every oracle wait adds to its
// <settle_timeout> or <sentinel_gap> bound: the longest burstGap of any
// stream (the silence that completes the last sample) plus the re-check
// period, so that the completion delay never causes a false timeout.
func (o *oracle) completionMargin() time.Duration {
	o.mu.Lock()
	var m time.Duration
	for _, s := range o.streams {
		if bg := s.burstGap(); bg > m {
			m = bg
		}
	}
	o.mu.Unlock()
	return m + o.recheck()
}

// sampledSinceLocked reports whether stream s has delivered a complete
// sample after t: a complete list sample that started after t or, on a
// stream with a heartbeat, a complete heartbeat sample that started at least
// presence() after t. The heartbeat rule covers a list that is empty (which
// the DUT does not stream) and gives a list sample that the DUT samples out
// of phase with the heartbeat 1.5 x the interval to arrive.
func (o *oracle) sampledSinceLocked(s *oracleStream, t, now time.Time) bool {
	bg := s.burstGap()
	if s.list.completeStart(now, bg).After(t) {
		return true
	}
	return s.heartbeat && s.hb.completeStart(now, bg).After(t.Add(s.presence()))
}

// sampledSince reports whether every oracle stream has delivered a complete
// sample (see sampledSinceLocked) after t plus halves x half of that
// stream's own interval, so that slower streams wait proportionally longer.
// Every stream always carries data (the OpenConfig stream its heartbeat, the
// session stream the oracle's own session), so a stream without data never
// counts as sampled.
func (o *oracle) sampledSince(t time.Time, halves int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.streams) == 0 {
		return false
	}
	now := time.Now()
	for _, s := range o.streams {
		if !o.sampledSinceLocked(s, t.Add(time.Duration(halves)*s.interval/2), now) {
			return false
		}
	}
	return true
}

// run receives one oracle stream until it ends; the first stream to end
// closes o.stopped.
func (o *oracle) run(s *oracleStream, stream subscribeStream) {
	defer o.stopOnce.Do(func() { close(o.stopped) })
	for {
		resp, err := stream.Recv()
		if err != nil {
			o.mu.Lock()
			s.err = err
			o.mu.Unlock()
			return
		}
		if n := resp.GetUpdate(); n != nil {
			o.ingest(s, n, time.Now())
		} else if resp.GetSyncResponse() {
			// The stream is alive and synced even when every subscribed list
			// is empty and therefore no notification is sent.
			o.mu.Lock()
			o.markFirstLocked(s)
			o.mu.Unlock()
		}
		select {
		case o.notify <- struct{}{}:
		default:
		}
	}
}

// markFirstLocked records the first sign of life of stream s.
func (o *oracle) markFirstLocked(s *oracleStream) {
	if s.gotFirst {
		return
	}
	s.gotFirst = true
	if o.pendingFirst--; o.pendingFirst == 0 {
		close(o.firstSample)
	}
}

// ingest records every connection and session entry seen in a notification
// of stream s and tracks the samples of s: list samples (connection or
// session entries) and heartbeat samples separately, and liveness from any
// notification. A notification without updates carries no entry and is
// ignored, so it never counts as a sample.
func (o *oracle) ingest(s *oracleStream, n *gpb.Notification, now time.Time) {
	if len(n.GetUpdate()) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	listSeen, hbSeen := false, false
	for _, u := range n.GetUpdate() {
		elems := append(append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...), u.GetPath().GetElem()...)
		if o.connPath != nil {
			if key, addr, ok := matchList(elems, o.connPath, "address"); ok {
				o.touch(o.conns, key, s, now).address = addr
				listSeen = true
				continue
			}
		}
		if o.sessPath != nil {
			if key, _, ok := matchList(elems, o.sessPath, ""); ok {
				e := o.touch(o.sessions, key, s, now)
				if leaf := elemName(elems[len(elems)-1].GetName()); usernameLeaves[leaf] {
					e.username = typedString(u.GetVal())
				}
				listSeen = true
				continue
			}
		}
		if s.heartbeat && isHeartbeat(elems) {
			hbSeen = true
		}
	}
	if s.gotData {
		if gap := now.Sub(s.lastUpdate); gap > s.maxGap {
			s.maxGap = gap
		}
	}
	s.gotData, s.lastUpdate = true, now
	if listSeen {
		s.list.add(now, s.burstGap())
	}
	if hbSeen {
		s.hb.add(now, s.burstGap())
	}
	o.markFirstLocked(s)
}

// isHeartbeat reports whether elems is heartbeatPath.
func isHeartbeat(elems []*gpb.PathElem) bool {
	hb := heartbeatPath.GetElem()
	if len(elems) != len(hb) {
		return false
	}
	for i, e := range hb {
		if elemName(elems[i].GetName()) != e.GetName() {
			return false
		}
	}
	return true
}

func (o *oracle) touch(m map[string]*seenEntry, key string, s *oracleStream, now time.Time) *seenEntry {
	e, ok := m[key]
	if !ok {
		e = &seenEntry{}
		m[key] = e
	}
	e.lastSeen, e.src = now, s
	return e
}

// matchList reports whether elems is under the list path base and returns
// the list entry key (all keys, sorted) and the value of key addrKey.
func matchList(elems []*gpb.PathElem, base *gpb.Path, addrKey string) (string, string, bool) {
	be := base.GetElem()
	if len(be) == 0 || len(elems) < len(be) {
		return "", "", false
	}
	for i, e := range be {
		if elemName(elems[i].GetName()) != elemName(e.GetName()) {
			return "", "", false
		}
		for k, v := range e.GetKey() {
			if v != "*" && elems[i].GetKey()[k] != v {
				return "", "", false
			}
		}
	}
	keys := elems[len(be)-1].GetKey()
	if len(keys) == 0 {
		return "", "", false
	}
	var parts []string
	for k, v := range keys {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ","), keys[addrKey], true
}

// elemName strips an optional YANG module prefix ("module:name"), which some
// DUTs include in the path elements of native-schema notifications.
func elemName(s string) string {
	if i := strings.LastIndex(s, ":"); i >= 0 {
		return s[i+1:]
	}
	return s
}

func typedString(v *gpb.TypedValue) string {
	if s := v.GetStringVal(); s != "" {
		return s
	}
	for _, b := range [][]byte{v.GetJsonIetfVal(), v.GetJsonVal()} {
		var s string
		if len(b) > 0 && json.Unmarshal(b, &s) == nil {
			return s
		}
	}
	return ""
}

// snapshot returns the entries that are present (see presence).
func (o *oracle) snapshot() snapshot { return o.snapshotSince(time.Time{}) }

// snapshotSince returns the present entries that were seen in a sample
// received after since.
func (o *oracle) snapshotSince(since time.Time) snapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	s := snapshot{conns: map[string]string{}, sessions: map[string]string{}}
	now := time.Now()
	for k, e := range o.conns {
		if o.presentLocked(e, now) && e.lastSeen.After(since) {
			s.conns[k] = e.address
		}
	}
	for k, e := range o.sessions {
		if o.presentLocked(e, now) && e.lastSeen.After(since) {
			s.sessions[k] = e.username
		}
	}
	return s
}

// presentLocked reports whether e is still present (README `Presence rule`):
// e is absent once the stream that carries it has delivered a complete list
// sample that started presence() or more after e was last seen or, on a
// stream with a heartbeat (whose list can become empty and then is not
// streamed), a complete heartbeat sample that started 2 x presence() or more
// after it. Both use the stream's own interval. A stalled stream therefore
// never ages an entry out; the stall is caught by streamErr instead.
func (o *oracle) presentLocked(e *seenEntry, now time.Time) bool {
	s := e.src
	if s == nil {
		return true
	}
	bg := s.burstGap()
	if s.list.completeStart(now, bg).Sub(e.lastSeen) >= s.presence() {
		return false
	}
	return !(s.heartbeat && s.hb.completeStart(now, bg).Sub(e.lastSeen) >= 2*s.presence())
}

// waitUntil blocks until cond is true, the deadline passes, or the oracle
// subscription stops, waking on every oracle notification and every
// recheck() period, because a sample also completes when its stream goes
// silent. This re-checks a predicate; it is not a static sleep.
func (o *oracle) waitUntil(ctx context.Context, deadline time.Time, cond func() bool) bool {
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	tick := time.NewTicker(o.recheck())
	defer tick.Stop()
	for {
		if cond() {
			return true
		}
		select {
		case <-o.notify:
		case <-tick.C:
		case <-o.stopped:
			return cond()
		case <-timer.C:
			return cond()
		case <-ctx.Done():
			return false
		}
	}
}

// newEntries returns the attributed new sessions and connections in cur that
// are absent from pre, plus unattributed new connections.
func (o *oracle) newEntries(pre, cur snapshot) leakResult {
	var r leakResult
	if o.sessPath != nil {
		for id, user := range cur.sessions {
			if _, ok := pre.sessions[id]; !ok && (o.identity == "" || user == o.identity) {
				r.sessions = append(r.sessions, id)
			}
		}
	}
	if o.connChecks {
		for key, addr := range cur.conns {
			if _, ok := pre.conns[key]; ok {
				continue
			}
			if o.clientAddr != "" && addr == o.clientAddr {
				r.connections = append(r.connections, key)
			} else if o.clientAddr == "" {
				r.unattributed = append(r.unattributed, key)
			}
		}
	}
	sort.Strings(r.sessions)
	sort.Strings(r.connections)
	sort.Strings(r.unattributed)
	return r
}

// evaluate applies the leaked-session and leaked-connection rules to a probe
// (or probe block) whose last channel closed at closedAt. Absence is decided
// only from fresh samples (see presence), and when the oracle subscription
// has stopped or stalled no verdict is given: the result carries err instead
// of an empty ("no leak") verdict.
func (o *oracle) evaluate(ctx context.Context, pre snapshot, closedAt time.Time) leakResult {
	if o.idle() {
		return leakResult{}
	}
	// noVerdict reports why no verdict can be given: the oracle stopped, or
	// the context ended (for example, <invariant_budget> expired), in which
	// case back-to-back snapshots could misreport a settling entry as leaked.
	noVerdict := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return o.streamErr()
	}
	if err := noVerdict(); err != nil {
		return leakResult{err: err}
	}
	if o.sessPath == nil && !o.connChecks {
		// Neither session nor connection checks are active (for example, the
		// connection list is supported but the test's own connection never
		// appeared in it), so there is nothing to wait for.
		return leakResult{}
	}
	// Every oracle wait adds completionMargin to its bound, so that the
	// silence that completes the last sample never causes a false timeout.
	margin := o.completionMargin()
	converged := o.waitUntil(ctx, closedAt.Add(o.settle()+margin), func() bool {
		// "No new entry" counts only once every stream has delivered a
		// complete sample at least its own interval after the close, so that
		// a session the probe opened but no sample has shown yet cannot be
		// missed.
		if !o.sampledSince(closedAt, 2) {
			return false
		}
		r := o.newEntries(pre, o.snapshot())
		return len(r.sessions) == 0 && len(r.connections) == 0 && len(r.unattributed) == 0
	})
	if err := noVerdict(); err != nil {
		return leakResult{err: err}
	}
	if converged {
		return leakResult{}
	}
	first := o.newEntries(pre, o.snapshot())
	t1 := time.Now()
	// The second snapshot holds only entries seen in a sample received after
	// t1, at least one stream interval later, so an entry in both snapshots
	// was present in 2 samples after <settle_timeout>.
	// presence() covers the heartbeat fallback of an empty connection list,
	// whose sample must start presence() after t1 + interval (as in
	// recordSessionBaseline).
	freshWait := sentinelGapFactor*o.interval + o.presence() + margin
	fresh := o.waitUntil(ctx, t1.Add(freshWait), func() bool {
		return time.Since(t1) >= o.interval && o.sampledSince(t1, 2)
	})
	if err := noVerdict(); err != nil {
		return leakResult{err: err}
	}
	if !fresh {
		return leakResult{err: fmt.Errorf("no fresh oracle sample within %v of the first leak snapshot", freshWait)}
	}
	second := o.newEntries(pre, o.snapshotSince(t1))
	return leakResult{
		sessions:     intersect(first.sessions, second.sessions),
		connections:  intersect(first.connections, second.connections),
		unattributed: intersect(first.unattributed, second.unattributed),
	}
}

func intersect(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range a {
		in[x] = true
	}
	var out []string
	for _, x := range b {
		if in[x] {
			out = append(out, x)
		}
	}
	return out
}

func (o *oracle) close() {
	o.closeOnce.Do(func() {
		o.mu.Lock()
		o.closed = true
		o.mu.Unlock()
		o.cancel()
	})
}

// streamErr returns why an oracle stream stopped, or nil while every stream
// is streaming (or after the test closed the oracle on purpose). A stream
// that delivered data and then stays silent for 3 x its own interval counts
// as stopped. Liveness counts any notification: the OpenConfig stream always
// carries the heartbeat and the native session stream always holds the
// oracle's own session, so silence is a stall, not an empty list.
func (o *oracle) streamErr() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return nil
	}
	for _, s := range o.streams {
		if s.err != nil {
			return fmt.Errorf("oracle stream (origin %q) ended: %v", s.origin, s.err)
		}
	}
	for _, s := range o.streams {
		if !s.gotData {
			continue
		}
		limit := sentinelGapFactor * s.interval
		// A past gap also invalidates the oracle: absence could not be
		// confirmed by fresh samples during a stall.
		if s.maxGap > limit {
			return fmt.Errorf("oracle %q stream had a %v gap between samples (limit %v)", s.origin, s.maxGap.Round(time.Second), limit)
		}
		if gap := time.Since(s.lastUpdate); gap > limit {
			return fmt.Errorf("no oracle sample on the %q stream for %v", s.origin, gap.Round(time.Second))
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Test environment.
// ---------------------------------------------------------------------------

type testEnv struct {
	dut        *ondatra.DUTDevice
	yc         *ygnmi.Client
	gnoiDialer *introspect.Dialer // resolved once on the test goroutine
	gnmiDialer *introspect.Dialer // resolved once on the test goroutine
	sent       *sentinel
	orc        *oracle
	led        *ledger
	brk        *breaker
	baseSet    snapshot

	gnoiServer        string
	hostname          string
	bootTime          uint64
	datetime          string
	configSnap        configSnapshot
	configNotCompared []string // <config_subtrees> paths gNOI-5.5.3 Step 5 could not compare
	scratchDir        string
	runningVer        string
	standbySnap       *ospb.VerifyStandby
	bootSnap          []byte // GetBootConfigResponse.boot_config; nil if not recorded
	bootRecorded      bool
	images            map[string]bool
	containers        map[string]bool
	certs             map[string]bool
	scratchFiles      map[string]bool
	n1aBefore         map[string]fileSig // <scratch_dir> just before N1a; nil if not read
	mounts            map[string]uint64
	counters          map[string]uint64
	counterCalls      map[string]int // ledger calls when counters was read
	containerzOK      bool

	mu            sync.Mutex
	bertStops     []*dpb.StopBERTRequest // BERTs to stop in Cleanup step 1
	installProbed bool
	lockCheckOK   bool
	step7LockOK   bool // the gNOI-5.5.3 Step 7 install lock check passed
	lockFailed    bool // any install lock release check failed or did not run
	repetitionRan bool
	repetitionRPC int // gNOI-5.5.3 Steps 2 and 3 error-path RPCs issued
	probesSkipped int // probes skipped because probing stopped
	lastClose     time.Time
}

// noteClose records the time a gNOI channel was closed.
func (e *testEnv) noteClose(t time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if t.After(e.lastClose) {
		e.lastClose = t
	}
}

// lastCloseTime returns when the most recent gNOI channel was closed.
func (e *testEnv) lastCloseTime() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastClose
}

// oracleOn reports whether the oracle is available for leak checks.
func (e *testEnv) oracleOn() bool { return e.orc != nil }

// settle returns <settle_timeout> for the <effective_interval> measured in
// Setup Step 2.
func (e *testEnv) settle() time.Duration { return settleFor(e.sent.interval) }

// skippedProbes returns how many probes runProbe skipped so far.
func (e *testEnv) skippedProbes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.probesSkipped
}

// noteSkipped counts n probes skipped because probing stopped.
func (e *testEnv) noteSkipped(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probesSkipped += n
}

// noteRepetitionRPC counts one gNOI-5.5.3 Step 2 or Step 3 error-path RPC
// that was issued.
func (e *testEnv) noteRepetitionRPC() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.repetitionRPC++
}

// repetitionRPCs returns how many gNOI-5.5.3 Steps 2 and 3 error-path RPCs
// were issued.
func (e *testEnv) repetitionRPCs() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.repetitionRPC
}

// sessionUnverified returns why the session hygiene of the probes was not
// verified, or "" when the session check ran. The session set is the primary
// oracle (README `Session set`): without it a subtest is never reported as
// passed, even when the connection checks ran.
func (e *testEnv) sessionUnverified() string {
	switch {
	case e.orc == nil:
		return "session-table check NOT RUN: the oracle was not started"
	case e.orc.sessPath == nil && e.orc.connChecks:
		return "session-table check NOT RUN: no session source (only the connection checks ran)"
	case e.orc.sessPath == nil:
		return "session-table and connection-table checks NOT RUN: no session source and connection list not populated"
	}
	return ""
}

// skipIfUnverified reports a subtest in which nothing failed as skipped,
// never as passed, when its session hygiene was not verified or probing
// stopped before all of its probes ran (README subtest `Skipped` criteria).
// skippedBefore is e.skippedProbes() at the start of the subtest.
func skipIfUnverified(t *testing.T, e *testEnv, subtest string, skippedBefore int) {
	if t.Failed() {
		return
	}
	var why []string
	if n := e.skippedProbes() - skippedBefore; n > 0 {
		why = append(why, fmt.Sprintf("probing stopped (%s); %d probes or checks of this subtest did not run", e.brk.tripped(), n))
	}
	if r := e.sessionUnverified(); r != "" {
		why = append(why, r)
	}
	if len(why) > 0 {
		t.Skipf("%s: every check that ran held, but the subtest is not reported as passed: %s", subtest, strings.Join(why, "; "))
	}
}

func (e *testEnv) recordBERT(req *dpb.StopBERTRequest) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.bertStops = append(e.bertStops, req)
}

// filePath joins <scratch_dir> and a file name per the README rule: no extra
// "/" when <scratch_dir> ends with ":" or "/".
func filePath(dir, name string) string {
	if strings.HasSuffix(dir, ":") || strings.HasSuffix(dir, "/") {
		return dir + name
	}
	return path.Join(dir, name)
}

// ---------------------------------------------------------------------------
// gNMI reads.
// ---------------------------------------------------------------------------

// getFunc issues a gNMI Get.
type getFunc func(context.Context, *gpb.GetRequest) (*gpb.GetResponse, error)

// longLivedGet returns a getFunc on the test's long-lived gNMI client.
func longLivedGet(t testing.TB, dut *ondatra.DUTDevice) getFunc {
	c := dut.RawAPIs().GNMI(t)
	return func(ctx context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) { return c.Get(ctx, req) }
}

// getConfigSubtree reads one <config_subtrees> path with data type CONFIG and
// returns a canonical, order-independent leaf map. A read that the DUT denies
// with PERMISSION_DENIED returns errReadDenied.
func getConfigSubtree(ctx context.Context, get getFunc, p string) (map[string]string, error) {
	gp, err := ygot.StringToStructuredPath(p)
	if err != nil {
		return nil, err
	}
	// The origin is carried in the request prefix, as for the oracle
	// subscriptions (some DUTs ignore an origin set only on the path).
	rctx, cancel := context.WithTimeout(ctx, gnmiConfigTimeout)
	defer cancel()
	resp, err := get(rctx, &gpb.GetRequest{Prefix: &gpb.Path{Origin: "openconfig"}, Path: []*gpb.Path{gp}, Type: gpb.GetRequest_CONFIG, Encoding: gpb.Encoding_JSON_IETF})
	switch status.Code(err) {
	case codes.NotFound:
		return map[string]string{}, nil
	case codes.PermissionDenied:
		return nil, errReadDenied
	}
	if err != nil {
		return nil, err
	}
	leaves := map[string]string{}
	for _, n := range resp.GetNotification() {
		for _, u := range n.GetUpdate() {
			flattenUpdate(p, n.GetPrefix(), u, leaves)
		}
	}
	return leaves, nil
}

// flattenUpdate adds the leaves of an update to out, sorting list entries by
// their canonical JSON so list order never causes a difference. The leaf key
// is the full path: the notification prefix followed by the update path. A
// path that does not start with base (a DUT that answers relative to the
// requested path) is placed under base.
func flattenUpdate(base string, prefix *gpb.Path, u *gpb.Update, out map[string]string) {
	key := base
	full := &gpb.Path{Elem: append(append([]*gpb.PathElem{}, prefix.GetElem()...), u.GetPath().GetElem()...)}
	if s, err := ygot.PathToString(full); err == nil && s != "/" {
		if s == base || strings.HasPrefix(s, base+"/") {
			key = s
		} else {
			key = base + s
		}
	}
	// A JSON_IETF or JSON value is unpacked into leaves, so that the
	// sensitive-leaf redaction applies to each of them. A JSON value that
	// cannot be unpacked (for example, a raw /system/aaa blob) is compared by
	// its SHA-256 digest and never stored or logged in clear.
	for _, b := range [][]byte{u.GetVal().GetJsonIetfVal(), u.GetVal().GetJsonVal()} {
		if len(b) == 0 {
			continue
		}
		var v any
		if json.Unmarshal(b, &v) == nil {
			flattenJSON(key, v, out)
		} else {
			out[key] = fmt.Sprintf("<unparsed JSON value, sha256:%x>", sha256.Sum256(b))
		}
		return
	}
	out[key] = typedValueString(u.GetVal())
}

func typedValueString(v *gpb.TypedValue) string {
	b, _ := json.Marshal(v.GetValue())
	return string(b)
}

func flattenJSON(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			flattenJSON(prefix+"/"+k, c, out)
		}
	case []any:
		items := make([]string, 0, len(x))
		for _, c := range x {
			b, _ := json.Marshal(c)
			items = append(items, string(b))
		}
		sort.Strings(items)
		for i, s := range items {
			var c any
			_ = json.Unmarshal([]byte(s), &c)
			flattenJSON(fmt.Sprintf("%s[%d]", prefix, i), c, out)
		}
	default:
		b, _ := json.Marshal(x)
		out[prefix] = string(b)
	}
}

// configSnapshot holds the leaves of each <config_subtrees> path. A path
// whose read the DUT denied (PERMISSION_DENIED) maps to nil and is not
// compared.
type configSnapshot map[string]map[string]string

// leafCount returns the number of leaves recorded across all paths.
func (s configSnapshot) leafCount() int {
	n := 0
	for _, leaves := range s {
		n += len(leaves)
	}
	return n
}

// denied returns the paths whose read was denied, in <config_subtrees> order.
func (s configSnapshot) denied() []string {
	var out []string
	for _, p := range configSubtrees {
		if leaves, ok := s[p]; ok && leaves == nil {
			out = append(out, p)
		}
	}
	return out
}

// snapshotConfig reads every <config_subtrees> path. A denied read is
// recorded as nil instead of failing, so a Pathz policy that blocks
// /system/aaa leaves the other paths comparable.
func snapshotConfig(ctx context.Context, get getFunc) (configSnapshot, error) {
	snap := configSnapshot{}
	for _, p := range configSubtrees {
		leaves, err := getConfigSubtree(ctx, get, p)
		if errors.Is(err, errReadDenied) {
			snap[p] = nil
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("gNMI.Get(%s, CONFIG): %w", p, err)
		}
		snap[p] = leaves
	}
	return snap, nil
}

// diffConfig compares base and cur path by path. It returns every leaf whose
// value differs, was added, or was removed (sensitive values redacted), and
// the paths that could not be compared because a read was denied.
func diffConfig(base, cur configSnapshot) (diffs, notCompared []string) {
	for _, p := range configSubtrees {
		b, c := base[p], cur[p]
		if b == nil || c == nil {
			notCompared = append(notCompared, p)
			continue
		}
		diffs = append(diffs, diffLeaves(b, c)...)
	}
	sort.Strings(diffs)
	return diffs, notCompared
}

// diffLeaves returns every leaf whose value differs, was added, or was
// removed. Values of sensitive leaves are never printed.
func diffLeaves(base, cur map[string]string) []string {
	var diffs []string
	for k, v := range base {
		if c, ok := cur[k]; !ok {
			diffs = append(diffs, fmt.Sprintf("%s: removed (baseline %s)", k, logValue(k, v)))
		} else if c != v {
			diffs = append(diffs, fmt.Sprintf("%s: baseline %s, current %s", k, logValue(k, v), logValue(k, c)))
		}
	}
	for k, v := range cur {
		if _, ok := base[k]; !ok {
			diffs = append(diffs, fmt.Sprintf("%s: added (current %s)", k, logValue(k, v)))
		}
	}
	return diffs
}

// isSensitiveLeaf reports whether the leaf at key holds a credential: its
// name (without list keys, array index, or module prefix) contains one of
// sensitiveLeafWords.
func isSensitiveLeaf(key string) bool {
	name := key[strings.LastIndex(key, "/")+1:]
	if i := strings.Index(name, "["); i >= 0 {
		name = name[:i]
	}
	name = strings.ToLower(elemName(name))
	for _, w := range sensitiveLeafWords {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// logValue returns v for logging, or "<redacted>" for a sensitive leaf.
func logValue(key, v string) string {
	if isSensitiveLeaf(key) {
		return "<redacted>"
	}
	return v
}

// mountAvailable returns /system/mount-points/mount-point/state/available per
// mount point, using the functional translator when the deviation names one.
// It returns nil and the reason when the read fails or no mount point
// reports the leaf.
func mountAvailable(ctx context.Context, t *testing.T, e *testEnv) (map[string]uint64, error) {
	opts := fptest.GetOptsForFunctionalTranslator(t, deviations.SystemMountPointStateFt(e.dut))
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	vals, err := ygnmi.LookupAll(rctx, e.yc, gnmi.OC().System().MountPointAny().Available().State(), opts...)
	if err != nil {
		return nil, err
	}
	out := map[string]uint64{}
	for _, v := range vals {
		val, ok := v.Val()
		if !ok {
			continue
		}
		for _, el := range v.Path.GetElem() {
			if el.GetName() == "mount-point" {
				out[el.GetKey()["name"]] = val
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no mount point reports state/available")
	}
	return out, nil
}

// checkStaging reports mount points whose free space dropped by more than
// <staging_tolerance> since <mount_snapshot>. When <mount_snapshot> was
// recorded but the mount points cannot be read now, the check fails
// (`staging space not verified`) instead of passing unverified.
func checkStaging(ctx context.Context, t *testing.T, e *testEnv, step string) bool {
	if e.mounts == nil {
		return true
	}
	ok := true
	cur, err := mountAvailable(ctx, t, e)
	if cur == nil {
		t.Errorf("%s: staging space not verified: <mount_snapshot> was recorded, but reading the mount points failed: %v", step, err)
		return false
	}
	for name, before := range e.mounts {
		if after, present := cur[name]; present && before > after && before-after > stagingTolerance {
			ok = false
			t.Errorf("%s: staging space not released on mount point %s: available %d -> %d megabytes", step, name, before, after)
		}
	}
	return ok
}

// accessAccepts returns access-accepts per RPC name on <gnoi_server>, or nil.
func accessAccepts(ctx context.Context, e *testEnv) map[string]uint64 {
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	vals, err := ygnmi.LookupAll(rctx, e.yc, gnmi.OC().System().GrpcServer(e.gnoiServer).AuthzPolicyCounters().RpcAny().AccessAccepts().State())
	if err != nil || len(vals) == 0 {
		return nil
	}
	out := map[string]uint64{}
	for _, v := range vals {
		if val, ok := v.Val(); ok {
			for _, el := range v.Path.GetElem() {
				if el.GetName() == "rpc" {
					out[el.GetKey()["name"]] = val
				}
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// gNOI helpers used by setup, probes and checks.
// ---------------------------------------------------------------------------

// withProbe runs fn on a new gNOI channel bounded by <rpc_timeout> and closes
// the channel afterwards. It returns when the channel was closed.
func withProbe(ctx context.Context, t testing.TB, e *testEnv, fn func(context.Context, *probeConn) outcome) (outcome, time.Time) {
	dctx, dcancel := context.WithTimeout(ctx, rpcTimeout)
	defer dcancel()
	pc, err := dialProbe(dctx, e)
	if err != nil {
		o := newOutcome(dctx, err)
		o.notSent = true
		if o.timedOut {
			e.brk.addUnresponsive()
		}
		return o, time.Now()
	}
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	o := fn(rctx, pc)
	if rctx.Err() == context.DeadlineExceeded {
		o.timedOut, o.code = true, codes.DeadlineExceeded
	}
	cancel()
	pc.conn.Close()
	closed := time.Now()
	e.noteClose(closed)
	if o.timedOut {
		// Every gNOI RPC that does not end within <rpc_timeout> counts toward
		// <unresponsive_limit>, not only probes.
		e.brk.addUnresponsive()
	}
	return o, closed
}

func statPath(ctx context.Context, pc *probeConn, p string) (*fpb.StatResponse, outcome) {
	resp, err := pc.c.File().Stat(ctx, &fpb.StatRequest{Path: p})
	return resp, newOutcome(ctx, err)
}

func putProbeFile(ctx context.Context, pc *probeConn, remote string) outcome {
	stream, err := pc.c.File().Put(ctx)
	if err != nil {
		return newOutcome(ctx, err)
	}
	sum := sha256.Sum256([]byte(probeFileContent))
	for _, req := range []*fpb.PutRequest{
		{Request: &fpb.PutRequest_Open{Open: &fpb.PutRequest_Details{RemoteFile: remote, Permissions: cancelPerms}}},
		{Request: &fpb.PutRequest_Contents{Contents: []byte(probeFileContent)}},
		{Request: &fpb.PutRequest_Hash{Hash: &tpb.HashType{Method: tpb.HashType_SHA256, Hash: sum[:]}}},
	} {
		if err := stream.Send(req); err != nil {
			break
		}
	}
	_, err = stream.CloseAndRecv()
	return newOutcome(ctx, err)
}

func removePath(ctx context.Context, pc *probeConn, p string) outcome {
	_, err := pc.c.File().Remove(ctx, &fpb.RemoveRequest{RemoteFile: p})
	return newOutcome(ctx, err)
}

// scratchEntries returns entries in dir whose name starts with prefix.
func scratchEntries(resp *fpb.StatResponse) map[string]*fpb.StatInfo {
	out := map[string]*fpb.StatInfo{}
	for _, s := range resp.GetStats() {
		if name := entryName(s.GetPath()); strings.HasPrefix(name, testFilePrefix) {
			out[name] = s
		}
	}
	return out
}

// entryName returns the file name of a File.Stat entry path: the text after
// the last "/" or ":", so that both "harddisk:/name" and "harddisk:name"
// yield "name".
func entryName(p string) string {
	if i := strings.LastIndexAny(p, "/:"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// listedIn reports whether a File.Stat response for a directory lists an
// entry named name.
func listedIn(resp *fpb.StatResponse, name string) bool {
	for _, s := range resp.GetStats() {
		if entryName(s.GetPath()) == name {
			return true
		}
	}
	return false
}

// checkAbsent implements the README file absence rule: a file in
// <scratch_dir> is absent when File.Stat on <scratch_dir> returns OK and does
// not list it. The status and message that File.Stat returns for the missing
// file itself are not used, because gnoi/file/file.proto only requires an
// error and DUTs report it with different status codes.
func checkAbsent(ctx context.Context, pc *probeConn, dir, name string) (bool, outcome) {
	resp, o := statPath(ctx, pc, dir)
	return o.code == codes.OK && !listedIn(resp, name), o
}

func listImages(ctx context.Context, pc *probeConn) (map[string]bool, outcome) {
	stream, err := pc.c.Containerz().ListImage(ctx, &cpb.ListImageRequest{})
	if err != nil {
		return nil, newOutcome(ctx, err)
	}
	set := map[string]bool{}
	for {
		r, err := stream.Recv()
		if err == io.EOF {
			return set, outcome{}
		}
		if err != nil {
			return nil, newOutcome(ctx, err)
		}
		set[r.GetImageName()+":"+r.GetTag()] = true
	}
}

func listContainers(ctx context.Context, pc *probeConn) (map[string]bool, outcome) {
	stream, err := pc.c.Containerz().ListContainer(ctx, &cpb.ListContainerRequest{All: true})
	if err != nil {
		return nil, newOutcome(ctx, err)
	}
	set := map[string]bool{}
	for {
		r, err := stream.Recv()
		if err == io.EOF {
			return set, outcome{}
		}
		if err != nil {
			return nil, newOutcome(ctx, err)
		}
		set[r.GetName()+"/"+r.GetStatus().String()] = true
	}
}

func certIDs(ctx context.Context, pc *probeConn) (map[string]bool, outcome) {
	resp, err := pc.c.CertificateManagement().GetCertificates(ctx, &cmpb.GetCertificatesRequest{})
	if err != nil {
		return nil, newOutcome(ctx, err)
	}
	set := map[string]bool{}
	for _, ci := range resp.GetCertificateInfo() {
		set[ci.GetCertificateId()] = true
	}
	return set, outcome{}
}

func getBootConfig(ctx context.Context, pc *probeConn) ([]byte, outcome) {
	resp, err := pc.invokeBootConfig(ctx, bootConfigGetMethod, []byte{})
	if err != nil {
		return nil, newOutcome(ctx, err)
	}
	bc, err := bootConfigOf(resp)
	if err != nil {
		return nil, outcome{err: err, code: codes.Internal}
	}
	return bc, outcome{}
}

func equalSets(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func isAuthDenial(c codes.Code) bool {
	return c == codes.PermissionDenied || c == codes.Unauthenticated
}

// ---------------------------------------------------------------------------
// Probe definitions (README gNOI-5.5.1 Step 3 and gNOI-5.5.2 Steps 1 to 3).
// ---------------------------------------------------------------------------

type probe struct {
	id      string
	rpc     string // full gRPC method name
	run     func(context.Context, *probeConn) outcome
	verdict func(outcome, *testEnv) (bool, string)
	// nonMutation, when set, runs after the probe (gNOI-5.5.2 Step 2/3) and
	// returns false when DUT state changed; that counts as a probe failure.
	nonMutation func(context.Context, *testing.T, *testEnv) bool
	// prepare, when set, runs before the probe whenever nonMutation runs, to
	// record the DUT-side state that nonMutation compares against.
	prepare func(context.Context, *testing.T, *testEnv)
	// authDenialAccepted exempts PERMISSION_DENIED (not UNAUTHENTICATED) of
	// this probe from the rule that an authorization denial is a setup
	// failure (U9 only).
	authDenialAccepted bool
}

// acceptCodes returns a verdict accepting exactly the listed gRPC codes.
func acceptCodes(set ...codes.Code) func(outcome, *testEnv) (bool, string) {
	return func(o outcome, _ *testEnv) (bool, string) {
		if codeIn(o.code, set...) {
			return true, ""
		}
		return false, fmt.Sprintf("got %v, want one of %v", o.code, set)
	}
}

// --- gNOI-5.5.1 Step 3: unary error-path probes U1 to U9. ---

// runTransferToRemoteEmpty is U1: no local_path and no remote_download.
func runTransferToRemoteEmpty(ctx context.Context, pc *probeConn) outcome {
	_, err := pc.c.File().TransferToRemote(ctx, &fpb.TransferToRemoteRequest{})
	return newOutcome(ctx, err)
}

func runGetBERTResult(ctx context.Context, pc *probeConn) outcome {
	resp, err := pc.c.Diag().GetBERTResult(ctx, &dpb.GetBERTResultRequest{BertOperationId: bertOpID})
	o := newOutcome(ctx, err)
	if err != nil || resp == nil {
		return o // the verdict reads the per-port fields only for OK
	}
	var st []dpb.BertStatus
	for _, r := range resp.GetPerPortResponses() {
		st = append(st, r.GetStatus())
	}
	setPerPort(&o, st)
	return o
}

// setPerPort records the per-port BERT statuses of an OK response.
func setPerPort(o *outcome, statuses []dpb.BertStatus) {
	o.perPort = len(statuses)
	o.perPortAllNotOK = true
	for _, s := range statuses {
		if s == dpb.BertStatus_BERT_STATUS_OK {
			o.perPortAllNotOK = false
		}
	}
}

// verdictUnknownBERTID implements U3 (GetBERTResult) and U5 (StopBERT) for an
// unknown bert_operation_id.
func verdictUnknownBERTID(o outcome, _ *testEnv) (bool, string) {
	if codeIn(o.code, codes.InvalidArgument, codes.NotFound, codes.FailedPrecondition, codes.Unimplemented) {
		return true, ""
	}
	if o.code == codes.OK && (o.perPort == 0 || o.perPortAllNotOK) {
		return true, ""
	}
	if o.code == codes.OK {
		return false, fmt.Sprintf("got OK with %d per_port_responses, at least one with BERT_STATUS_OK, for an unknown bert_operation_id", o.perPort)
	}
	return false, fmt.Sprintf("got %v, want INVALID_ARGUMENT, NOT_FOUND, FAILED_PRECONDITION, UNIMPLEMENTED, or OK with no BERT_STATUS_OK result", o.code)
}

func runStartBERT(withID bool) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		req := &dpb.StartBERTRequest{}
		if withID {
			req.BertOperationId = bertOpID
		}
		resp, err := pc.c.Diag().StartBERT(ctx, req)
		o := newOutcome(ctx, err)
		if err != nil || resp == nil {
			return o
		}
		o.perPort = len(resp.GetPerPortResponses())
		o.bertOpID = resp.GetBertOperationId()
		for _, pr := range resp.GetPerPortResponses() {
			o.bertPorts = append(o.bertPorts, pr.GetInterface())
		}
		return o
	}
}

func verdictStartBERT(o outcome, _ *testEnv) (bool, string) {
	if codeIn(o.code, codes.InvalidArgument, codes.FailedPrecondition, codes.Unimplemented) {
		return true, ""
	}
	if o.code == codes.OK && o.perPort == 0 {
		return true, ""
	}
	if o.code == codes.OK {
		return false, fmt.Sprintf("got OK with %d per_port_responses; a BERT was started without any requested port", o.perPort)
	}
	return false, fmt.Sprintf("got %v, want INVALID_ARGUMENT, FAILED_PRECONDITION, UNIMPLEMENTED, or OK with no per_port_responses", o.code)
}

func runStopBERT(ctx context.Context, pc *probeConn) outcome {
	resp, err := pc.c.Diag().StopBERT(ctx, &dpb.StopBERTRequest{BertOperationId: bertOpID})
	o := newOutcome(ctx, err)
	if err != nil || resp == nil {
		return o // the verdict reads the per-port fields only for OK
	}
	var st []dpb.BertStatus
	for _, r := range resp.GetPerPortResponses() {
		st = append(st, r.GetStatus())
	}
	setPerPort(&o, st)
	return o
}

func runGetCertificates(ctx context.Context, pc *probeConn) outcome {
	_, err := pc.c.CertificateManagement().GetCertificates(ctx, &cmpb.GetCertificatesRequest{})
	return newOutcome(ctx, err)
}

func runCanGenerateCSR(valid bool) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		req := &cmpb.CanGenerateCSRRequest{KeyType: cmpb.KeyType_KT_RSA, CertificateType: cmpb.CertificateType_CT_X509, KeySize: 2048}
		if !valid {
			// U8 deliberately sends enum values that the proto does not define.
			req = &cmpb.CanGenerateCSRRequest{KeyType: cmpb.KeyType(99), CertificateType: cmpb.CertificateType(99), KeySize: 0}
		}
		resp, err := pc.c.CertificateManagement().CanGenerateCSR(ctx, req)
		o := newOutcome(ctx, err)
		if err == nil {
			cg := resp.GetCanGenerate()
			o.canGenerate = &cg
		}
		return o
	}
}

func verdictCanGenerateUndefined(o outcome, _ *testEnv) (bool, string) {
	if codeIn(o.code, codes.InvalidArgument, codes.Unimplemented) {
		return true, ""
	}
	if o.code == codes.OK && o.canGenerate != nil && !*o.canGenerate {
		return true, ""
	}
	return false, fmt.Sprintf("got %v (can_generate=%v), want INVALID_ARGUMENT, UNIMPLEMENTED, or OK with can_generate=false", o.code, o.canGenerate)
}

// unaryProbes returns U1 to U9 in README order.
func unaryProbes(e *testEnv) []probe {
	u2 := func(ctx context.Context, pc *probeConn) outcome {
		_, err := pc.c.File().TransferToRemote(ctx, &fpb.TransferToRemoteRequest{LocalPath: filePath(e.scratchDir, nonexistentFile)})
		return newOutcome(ctx, err)
	}
	return []probe{
		{id: "U1", rpc: "/gnoi.file.File/TransferToRemote", run: runTransferToRemoteEmpty, verdict: acceptNonOK("File.TransferToRemote without local_path and remote_download", true)},
		{id: "U2", rpc: "/gnoi.file.File/TransferToRemote", run: u2, verdict: acceptNonOK("File.TransferToRemote without remote_download", true)},
		{id: "U3", rpc: "/gnoi.diag.Diag/GetBERTResult", run: runGetBERTResult, verdict: verdictUnknownBERTID},
		{id: "U4a", rpc: "/gnoi.diag.Diag/StartBERT", run: runStartBERT(false), verdict: verdictStartBERT},
		{id: "U4b", rpc: "/gnoi.diag.Diag/StartBERT", run: runStartBERT(true), verdict: verdictStartBERT},
		{id: "U5", rpc: "/gnoi.diag.Diag/StopBERT", run: runStopBERT, verdict: verdictUnknownBERTID},
		{id: "U6", rpc: "/gnoi.certificate.CertificateManagement/GetCertificates", run: runGetCertificates, verdict: acceptCodes(codes.OK, codes.Unimplemented)},
		{id: "U7", rpc: "/gnoi.certificate.CertificateManagement/CanGenerateCSR", run: runCanGenerateCSR(true), verdict: acceptCodes(codes.OK, codes.Unimplemented)},
		{id: "U8", rpc: "/gnoi.certificate.CertificateManagement/CanGenerateCSR", run: runCanGenerateCSR(false), verdict: verdictCanGenerateUndefined},
		// U9 forces the unimplemented-RPC path on every DUT. A default-deny
		// authorization policy may reject the undefined method first, which
		// is also a valid rejection for this probe only.
		{id: "U9", rpc: undefinedMethod, run: runUndefinedMethod, verdict: acceptCodes(codes.Unimplemented, codes.PermissionDenied), authDenialAccepted: true},
	}
}

// runUndefinedMethod is U9: it calls <undefined_method> with an empty
// message on the probe channel.
func runUndefinedMethod(ctx context.Context, pc *probeConn) outcome {
	req, resp := []byte{}, []byte(nil)
	err := pc.conn.Invoke(ctx, undefinedMethod, &req, &resp, grpc.ForceCodec(rawCodec{}))
	return newOutcome(ctx, err)
}

// --- gNOI-5.5.2 Steps 1 and 2: zero-message and out-of-order streams. ---

// putStream sends msgs on File.Put, half-closes, and reads the final status.
func putStream(msgs ...*fpb.PutRequest) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		stream, err := pc.c.File().Put(ctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		for _, m := range msgs {
			if err := stream.Send(m); err != nil {
				break
			}
		}
		_, err = stream.CloseAndRecv()
		return newOutcome(ctx, err)
	}
}

// setPackageStream sends msgs on System.SetPackage and half-closes.
func setPackageStream(msgs ...*spb.SetPackageRequest) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		stream, err := pc.c.System().SetPackage(ctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		for _, m := range msgs {
			if err := stream.Send(m); err != nil {
				break
			}
		}
		_, err = stream.CloseAndRecv()
		return newOutcome(ctx, err)
	}
}

// installSendRecv is the part of the OS.Install client stream used here.
type installSendRecv interface {
	Send(*ospb.InstallRequest) error
	Recv() (*ospb.InstallResponse, error)
}

// sendInstallRequest sends one InstallRequest. When the DUT has already ended
// the RPC, gRPC reports io.EOF from Send; the real status is then read with
// Recv, so that, for example, UNIMPLEMENTED is not mistaken for UNKNOWN.
func sendInstallRequest(ctx context.Context, stream installSendRecv, req *ospb.InstallRequest) (outcome, bool) {
	err := stream.Send(req)
	if err == nil {
		return outcome{}, true
	}
	if err == io.EOF {
		_, err = stream.Recv()
	}
	return newOutcome(ctx, err), false
}

// drainClientStream sends msgs on a client-streaming or bidirectional
// stream, half-closes it, and reads every response until the DUT ends the
// RPC, passing each response to onResp. io.EOF ends the RPC with OK; any
// other error is the final status. Send errors stop sending early (the DUT
// may end the RPC after the first message) and the final status is still
// read.
func drainClientStream[Req, Resp any](ctx context.Context, msgs []Req, send func(Req) error, closeSend func() error,
	recv func() (Resp, error), onResp func(Resp)) outcome {
	for _, m := range msgs {
		if err := send(m); err != nil {
			break
		}
	}
	_ = closeSend()
	responses := 0
	for {
		resp, err := recv()
		if err != nil {
			o := outcome{}
			if err != io.EOF {
				o = newOutcome(ctx, err)
			}
			o.responses = responses
			return o
		}
		responses++
		if onResp != nil {
			onResp(resp)
		}
	}
}

// installStream sends msgs on OS.Install, half-closes, and reads every
// response until the DUT ends the RPC.
func installStream(msgs ...*ospb.InstallRequest) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		stream, err := pc.c.OS().Install(ctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		var errs []ospb.InstallError_Type
		other := 0
		o := drainClientStream(ctx, msgs, stream.Send, stream.CloseSend, stream.Recv, func(resp *ospb.InstallResponse) {
			if ie := resp.GetInstallError(); ie != nil {
				errs = append(errs, ie.GetType())
			} else {
				other++
			}
		})
		o.installErrors, o.installOther = errs, other
		return o
	}
}

// deployStream sends msgs on Containerz.Deploy, half-closes, and reads every
// response until the DUT ends the RPC.
func deployStream(msgs ...*cpb.DeployRequest) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		stream, err := pc.c.Containerz().Deploy(ctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		var codesSeen []int32
		o := drainClientStream(ctx, msgs, stream.Send, stream.CloseSend, stream.Recv, func(resp *cpb.DeployResponse) {
			if te := resp.GetImageTransferError(); te != nil {
				codesSeen = append(codesSeen, te.GetCode())
			}
		})
		o.deployErrCodes = codesSeen
		return o
	}
}

// setVerifiedStream sends one raw SetBootConfigVerifiedRequest (or none when
// kind is "zero"), half-closes, and reads until the DUT ends the RPC.
func setVerifiedStream(kind string) func(context.Context, *probeConn) outcome {
	return func(ctx context.Context, pc *probeConn) outcome {
		desc := &grpc.StreamDesc{StreamName: "SetBootConfigVerified", ClientStreams: true, ServerStreams: true}
		stream, err := pc.conn.NewStream(ctx, desc, bootConfigSetVerifiedMethod, grpc.ForceCodec(rawCodec{}))
		if err != nil {
			return newOutcome(ctx, err)
		}
		var msgs [][]byte
		if kind != "zero" {
			msgs = append(msgs, setVerifiedRequest(kind))
		}
		send := func(m []byte) error { return stream.SendMsg(&m) }
		recv := func() ([]byte, error) {
			var resp []byte
			err := stream.RecvMsg(&resp)
			return resp, err
		}
		return drainClientStream(ctx, msgs, send, stream.CloseSend, recv, nil)
	}
}

// acceptNonOK implements the gNOI-5.4 parity rule of U1, U2, Z1, and N1a:
// gNOI-5.4 owns their status semantics and accepts any status other than OK.
// judge has already rejected the results that are never accepted (no end
// within <rpc_timeout>, DEADLINE_EXCEEDED, UNAVAILABLE, RESOURCE_EXHAUSTED,
// and authorization denials). A probe whose channel could not be opened sent
// no RPC, so its dial error is never accepted as a rejection. As in
// gNOI-5.4, UNIMPLEMENTED is accepted only when allowUnimplemented is set
// (File.TransferToRemote); File.Put is implemented, because Setup Step 6
// used it.
func acceptNonOK(what string, allowUnimplemented bool) func(outcome, *testEnv) (bool, string) {
	want := "any status other than OK"
	if !allowUnimplemented {
		want = "any status other than OK or UNIMPLEMENTED"
	}
	return func(o outcome, _ *testEnv) (bool, string) {
		switch {
		case o.notSent:
			return false, fmt.Sprintf("%s was not sent: the channel could not be opened (%v)", what, o.err)
		case o.code == codes.OK:
			return false, fmt.Sprintf("explicit failure: %s returned OK, want %s (as gNOI-5.4)", what, want)
		case !allowUnimplemented && o.code == codes.Unimplemented:
			return false, fmt.Sprintf("%s returned UNIMPLEMENTED, but File.Put is implemented (Setup Step 6 used it); gNOI-5.4 also rejects it", what)
		}
		return true, ""
	}
}

// verdictZ3 implements Z3 for OS.Install with zero messages.
func verdictZ3(o outcome, _ *testEnv) (bool, string) {
	return verdictInstallNoTransfer(o, "OS.Install with zero messages")
}

// verdictN1c implements N1c for OS.Install with transfer_content first. It
// accepts the same results as Z3: no TransferRequest was sent in either case.
func verdictN1c(o outcome, _ *testEnv) (bool, string) {
	return verdictInstallNoTransfer(o, "OS.Install with transfer_content first")
}

// verdictInstallNoTransfer implements the Z3 and N1c accepted set:
// INVALID_ARGUMENT, FAILED_PRECONDITION, ABORTED, UNIMPLEMENTED, or OK with
// exactly 1 InstallResponse whose install_error.type is UNSPECIFIED,
// PARSE_FAIL, or INCOMPATIBLE. Any other status (including INTERNAL and
// UNKNOWN) and any other install_error type (including INSTALL_IN_PROGRESS)
// fail. ABORTED is a clear rejection of the stream, as for Z1 and Z5.
func verdictInstallNoTransfer(o outcome, what string) (bool, string) {
	if codeIn(o.code, codes.InvalidArgument, codes.FailedPrecondition, codes.Aborted, codes.Unimplemented) {
		return true, ""
	}
	if o.code == codes.OK && o.responses == 1 && len(o.installErrors) == 1 {
		switch o.installErrors[0] {
		case ospb.InstallError_UNSPECIFIED, ospb.InstallError_PARSE_FAIL, ospb.InstallError_INCOMPATIBLE:
			return true, ""
		}
	}
	if o.code == codes.OK && o.responses == 0 {
		return false, fmt.Sprintf("explicit failure: %s returned OK with zero InstallResponse messages", what)
	}
	return false, fmt.Sprintf("%s got %v with %d responses (install_error types %v), want INVALID_ARGUMENT, FAILED_PRECONDITION, ABORTED, UNIMPLEMENTED, or OK with exactly 1 install_error of type UNSPECIFIED, PARSE_FAIL, or INCOMPATIBLE",
		what, o.code, o.responses, o.installErrors)
}

// verdictDeploy implements Z4 and N1d for Containerz.Deploy.
func verdictDeploy(o outcome, e *testEnv) (bool, string) {
	if o.code == codes.InvalidArgument {
		return true, ""
	}
	if o.code == codes.Unimplemented && !e.containerzOK {
		return true, ""
	}
	for _, c := range o.deployErrCodes {
		if o.code == codes.OK && c == grpcCodeInvalidArgument {
			return true, ""
		}
	}
	if o.code == codes.OK {
		return false, "explicit failure: Containerz.Deploy returned OK without image_transfer_error code 3"
	}
	return false, fmt.Sprintf("got %v (image_transfer_error codes %v, Containerz supported: %v)", o.code, o.deployErrCodes, e.containerzOK)
}

var verdictBootVerified = acceptCodes(codes.InvalidArgument, codes.FailedPrecondition, codes.Aborted, codes.Unimplemented)

// verdictSetPackage implements Z2 and N1b. gnoi/system/system.proto uses the
// same wording for SetPackage as gnoi/file/file.proto does for File.Put (no
// hash means the operation is incomplete), so ABORTED is accepted as for Z1.
var verdictSetPackage = acceptCodes(codes.InvalidArgument, codes.FailedPrecondition, codes.Aborted, codes.Unimplemented)

func zeroMessageProbes() []probe {
	return []probe{
		{id: "Z1", rpc: "/gnoi.file.File/Put", run: putStream(), verdict: acceptNonOK("File.Put with zero messages", false)},
		{id: "Z2", rpc: "/gnoi.system.System/SetPackage", run: setPackageStream(), verdict: verdictSetPackage},
		{id: "Z3", rpc: "/gnoi.os.OS/Install", run: installStream(), verdict: verdictZ3},
		{id: "Z4", rpc: "/gnoi.containerz.Containerz/Deploy", run: deployStream(), verdict: verdictDeploy},
		{id: "Z5", rpc: bootConfigSetVerifiedMethod, run: setVerifiedStream("zero"), verdict: verdictBootVerified},
	}
}

func outOfOrderProbes() []probe {
	return []probe{
		{id: "N1a", rpc: "/gnoi.file.File/Put", run: putStream(&fpb.PutRequest{Request: &fpb.PutRequest_Contents{Contents: []byte(contentsBeforeOpen)}}),
			verdict: acceptNonOK("File.Put with contents before open", false), nonMutation: checkN1aScratch, prepare: snapshotN1aScratch},
		{id: "N1b", rpc: "/gnoi.system.System/SetPackage", run: setPackageStream(&spb.SetPackageRequest{Request: &spb.SetPackageRequest_Contents{Contents: []byte(unexpectedPackageBytes)}}),
			verdict: verdictSetPackage, nonMutation: checkRunningVersion},
		{id: "N1c", rpc: "/gnoi.os.OS/Install", run: installStream(&ospb.InstallRequest{Request: &ospb.InstallRequest_TransferContent{TransferContent: []byte(unexpectedOSContent)}}),
			verdict: verdictN1c},
		{id: "N1d", rpc: "/gnoi.containerz.Containerz/Deploy", run: deployStream(&cpb.DeployRequest{Request: &cpb.DeployRequest_Content{Content: []byte(unexpectedImageChunk)}}),
			verdict: verdictDeploy, nonMutation: checkImagesUnchanged},
		{id: "N1e", rpc: bootConfigSetVerifiedMethod, run: setVerifiedStream(""), verdict: verdictBootVerified, nonMutation: bootConfigUnchanged("N1e non-mutation")},
		{id: "N1f", rpc: bootConfigSetVerifiedMethod, run: setVerifiedStream("finalize"), verdict: verdictBootVerified, nonMutation: bootConfigUnchanged("N1f non-mutation")},
		{id: "N1g", rpc: bootConfigSetVerifiedMethod, run: setVerifiedStream("rollback"), verdict: verdictBootVerified, nonMutation: bootConfigUnchanged("N1g non-mutation")},
	}
}

// errorPathProbes returns the 22 probes repeated in gNOI-5.5.3 Step 2.
func errorPathProbes(e *testEnv) []probe {
	ps := unaryProbes(e)
	ps = append(ps, zeroMessageProbes()...)
	return append(ps, outOfOrderProbes()...)
}

// burstProbes returns U1 to U3, U4a, U4b, and U5 to U7 for gNOI-5.5.3 Step 3.
func burstProbes(e *testEnv) []probe {
	return unaryProbes(e)[:8]
}

// --- Non-mutation checks (gNOI-5.5.2 Step 2 table). ---

// fileSig is the File.Stat signature of one <scratch_dir> entry.
type fileSig struct {
	size         uint64
	lastModified uint64 // DUT clock
}

// statSigs maps each entry path of a File.Stat response to its signature.
func statSigs(resp *fpb.StatResponse) map[string]fileSig {
	out := map[string]fileSig{}
	for _, s := range resp.GetStats() {
		out[s.GetPath()] = fileSig{size: s.GetSize(), lastModified: s.GetLastModified()}
	}
	return out
}

// newOrModifiedOfSize returns the paths in after that have the given size and
// are absent from before or whose size or last_modified changed. Both maps
// come from the DUT, so no host clock is compared with the DUT clock.
func newOrModifiedOfSize(before, after map[string]fileSig, size uint64) []string {
	var out []string
	for p, s := range after {
		if s.size != size {
			continue
		}
		if b, ok := before[p]; !ok || b != s {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// snapshotN1aScratch records the <scratch_dir> entries just before N1a.
func snapshotN1aScratch(ctx context.Context, t *testing.T, e *testEnv) {
	var resp *fpb.StatResponse
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		resp, o = statPath(ctx, pc, e.scratchDir)
		return o
	})
	e.led.recordAux("/gnoi.file.File/Stat", o, o.code != codes.OK)
	e.n1aBefore = nil
	if o.code == codes.OK {
		e.n1aBefore = statSigs(resp)
	}
}

// checkN1aScratch verifies no new gnoi_conformance_* entry and no 20-byte
// entry that is new or modified compared with the DUT-side snapshot taken
// just before the probe (snapshotN1aScratch).
func checkN1aScratch(ctx context.Context, t *testing.T, e *testEnv) bool {
	if e.n1aBefore == nil {
		t.Errorf("N1a non-mutation: the File.Stat(%s) snapshot before the probe failed; non-mutation not verified", e.scratchDir)
		return false
	}
	var resp *fpb.StatResponse
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		resp, o = statPath(ctx, pc, e.scratchDir)
		return o
	})
	e.led.recordAux("/gnoi.file.File/Stat", o, o.code != codes.OK)
	if o.code != codes.OK {
		t.Errorf("N1a non-mutation: File.Stat(%s) failed: %v", e.scratchDir, o.err)
		return false
	}
	ok := true
	if e.scratchFiles == nil {
		t.Logf("N1a non-mutation: gnoi_conformance_* check NOT RUN: the Setup Step 7 snapshot of %s was not recorded", e.scratchDir)
	}
	for name := range scratchEntries(resp) {
		if e.scratchFiles != nil && !e.scratchFiles[name] {
			ok = false
			t.Errorf("N1a non-mutation: new entry %s appeared in %s", name, e.scratchDir)
		}
	}
	for _, p := range newOrModifiedOfSize(e.n1aBefore, statSigs(resp), uint64(len(contentsBeforeOpen))) {
		ok = false
		t.Errorf("N1a non-mutation: %d-byte entry %s is new or was modified since the snapshot taken just before the probe", len(contentsBeforeOpen), p)
	}
	return ok
}

func checkRunningVersion(ctx context.Context, t *testing.T, e *testEnv) bool {
	var ver string
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		resp, err := pc.c.OS().Verify(ctx, &ospb.VerifyRequest{})
		if err == nil && resp != nil {
			ver = resp.GetVersion()
		}
		return newOutcome(ctx, err)
	})
	e.led.recordAux("/gnoi.os.OS/Verify", o, o.code != codes.OK)
	if o.code != codes.OK || ver != e.runningVer {
		t.Errorf("N1b non-mutation: OS.Verify got version %q (%v), want %q", ver, o.code, e.runningVer)
		return false
	}
	return true
}

func checkImagesUnchanged(ctx context.Context, t *testing.T, e *testEnv) bool {
	if e.images == nil {
		t.Log("N1d non-mutation check skipped: no Containerz.ListImage set was recorded in Setup Step 7")
		return true
	}
	var set map[string]bool
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		set, o = listImages(ctx, pc)
		return o
	})
	e.led.recordAux("/gnoi.containerz.Containerz/ListImage", o, o.code != codes.OK)
	if o.code != codes.OK || !equalSets(set, e.images) {
		t.Errorf("N1d non-mutation: Containerz.ListImage got %v (%v), want %v", set, o.code, e.images)
		return false
	}
	return true
}

// bootConfigUnchanged returns the BootConfig non-mutation check, naming step in
// its failure message.
func bootConfigUnchanged(step string) func(context.Context, *testing.T, *testEnv) bool {
	return func(ctx context.Context, t *testing.T, e *testEnv) bool {
		return checkBootConfigUnchanged(ctx, t, e, step)
	}
}

func checkBootConfigUnchanged(ctx context.Context, t *testing.T, e *testEnv, step string) bool {
	if !e.bootRecorded {
		return true
	}
	var bc []byte
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		bc, o = getBootConfig(ctx, pc)
		return o
	})
	e.led.recordAux(bootConfigGetMethod, o, o.code != codes.OK)
	if o.code != codes.OK || !bootConfigEqual(bc, e.bootSnap) {
		t.Errorf("%s: GetBootConfig boot_config differs from <bootconfig_snapshot> (%v)", step, o.code)
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// Probe execution.
// ---------------------------------------------------------------------------

type runMode struct {
	oracle      bool // apply the oracle after the probe
	nonMutation bool // run the probe's non-mutation check
	force       bool // run even after probing stopped (gNOI-5.5.3 Steps 5 to 8)
}

// runProbe runs one probe on its own channel and applies the README rules.
// It returns false when the probe was skipped because probing stopped.
func runProbe(ctx context.Context, t *testing.T, e *testEnv, p probe, m runMode) bool {
	checkLiveness(e)
	if reason := e.brk.tripped(); reason != "" && !m.force {
		t.Logf("%s skipped: %s", p.id, reason)
		e.noteSkipped(1)
		return false
	}
	m.oracle = m.oracle && e.oracleOn()
	var pre snapshot
	if m.oracle {
		pre = e.orc.snapshot()
	}
	if m.nonMutation && p.prepare != nil {
		p.prepare(ctx, t, e)
	}
	o, _ := withProbe(ctx, t, e, p.run)
	ok, reason := judge(e, p, o)
	if o.code == codes.OK && o.perPort > 0 && strings.HasSuffix(p.rpc, "/StartBERT") {
		bertSafetyStop(ctx, t, e, p.id, o)
	}
	nmOK := true
	if m.nonMutation && p.nonMutation != nil {
		nmOK = p.nonMutation(ctx, t, e)
	}
	var r leakResult
	if m.oracle {
		// Anchor the oracle at the last channel close, which includes the
		// non-mutation and BERT safety stop channels of this probe.
		r = e.orc.evaluate(ctx, pre, e.lastCloseTime())
		reportLeaks(t, e, p.id, r)
	}
	// A probe whose channel could not be opened sent no RPC, so its call is
	// not counted (as in recordAux); the probe entry itself still counts.
	rpc := p.rpc
	if o.notSent {
		rpc = ""
	}
	e.led.record(rpc, !ok || !nmOK, r)
	if !ok {
		t.Errorf("%s (%s): %s", p.id, p.rpc, reason)
	} else {
		t.Logf("%s (%s): accepted result %v %s", p.id, p.rpc, o.code, o.detail)
	}
	return true
}

// checkLiveness trips the circuit breaker when the sentinel or the oracle
// subscription was interrupted.
func checkLiveness(e *testEnv) {
	if e.sent != nil && !e.sent.isClosed() {
		if ok, why := e.sent.healthy(); !ok {
			e.brk.trip("circuit breaker tripped: sentinel subscription interrupted: " + why)
		}
	}
	if e.oracleOn() {
		if err := e.orc.streamErr(); err != nil {
			e.brk.trip(fmt.Sprintf("circuit breaker tripped: oracle subscription ended: %v", err))
		}
	}
}

// judge applies the README execution rules before the probe's own verdict.
func judge(e *testEnv, p probe, o outcome) (bool, string) {
	switch {
	case o.timedOut:
		return false, fmt.Sprintf("did not end within <rpc_timeout> %v (DEADLINE_EXCEEDED is never accepted)", rpcTimeout)
	case isAuthDenial(o.code) && !(p.authDenialAccepted && o.code == codes.PermissionDenied):
		e.brk.trip(fmt.Sprintf("authorization denial on %s: %v", p.id, o.code))
		return false, fmt.Sprintf("setup failure: test client not authorized (%v)", o.code)
	case codeIn(o.code, codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded):
		return false, fmt.Sprintf("got %v, which is never accepted (%v)", o.code, o.err)
	}
	return p.verdict(o, e)
}

// bertSafetyStop implements gNOI-5.5.1 Step 4: it stops the BERT by the
// returned operation ID and the ports the DUT reported.
func bertSafetyStop(ctx context.Context, t *testing.T, e *testEnv, id string, started outcome) {
	opID := started.bertOpID
	req := &dpb.StopBERTRequest{BertOperationId: opID}
	for _, intf := range started.bertPorts {
		req.PerPortRequests = append(req.PerPortRequests, &dpb.StopBERTRequest_PerPortRequest{Interface: intf})
	}
	e.recordBERT(req)
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		_, err := pc.c.Diag().StopBERT(ctx, req)
		return newOutcome(ctx, err)
	})
	e.led.recordAux("/gnoi.diag.Diag/StopBERT", o, o.code != codes.OK)
	t.Errorf("%s: BERT safety stop: a BERT (operation %q, %d ports) was started without any requested port; StopBERT returned %v", id, opID, len(started.bertPorts), o.code)
}

func reportLeaks(t *testing.T, e *testEnv, id string, r leakResult) {
	if r.err != nil {
		// No verdict: never reported as "no leak".
		t.Errorf("%s: leak verdict unavailable (%v); not reported as no leak", id, r.err)
		e.brk.trip(fmt.Sprintf("circuit breaker tripped: leak verdict unavailable: %v", r.err))
		return
	}
	for _, s := range r.sessions {
		t.Errorf("%s: leaked session %s (owned by the test client identity)", id, s)
	}
	for _, c := range r.connections {
		t.Errorf("%s: leaked connection %s on %s", id, c, e.gnoiServer)
	}
	for _, c := range r.unattributed {
		t.Logf("%s: unattributed connection %s (not counted as a leak; connection attribution unavailable)", id, c)
	}
	if e.led.leaks()+len(r.sessions)+len(r.connections) >= leakStopThreshold {
		e.brk.trip("leak stop threshold reached")
	}
}

// ---------------------------------------------------------------------------
// Setup (README `Setup execution steps`).
// ---------------------------------------------------------------------------

func setupEnvironment(ctx context.Context, t *testing.T, e *testEnv) {
	t.Helper()
	recordBaseline(ctx, t, e)               // Step 1
	e.sent = startSentinel(t, e.gnmiDialer) // Step 2
	runtimeGuard(t, e)
	t.Cleanup(func() { cleanup(t, e) }) // registered before the first gNOI RPC
	steps := []struct {
		name string
		fn   func(context.Context, *testing.T, *testEnv) error
	}{
		{"Step 3", discoverGNOIServer},
		{"Step 4", recordSessionBaseline},
		{"Step 5", confirmSystemReachable},
		{"Step 6", resolveScratchDir},
		{"Step 7", recordPreconditions},
	}
	for _, s := range steps {
		if err := s.fn(ctx, t, e); err != nil {
			// Early stop: probing stops, but gNOI-5.5.3 Steps 5 to 8 and
			// Cleanup still run because the Step 1 and Step 2 baselines exist.
			e.brk.trip("setup failure: " + err.Error())
			t.Errorf("Setup %s: setup failure: %v", s.name, err)
			return
		}
	}
	// Step 8: apply the oracle to the setup RPCs.
	r := e.orc.evaluate(ctx, e.baseSet, e.lastCloseTime())
	reportLeaks(t, e, "Setup Step 8", r)
	e.led.recordLeaks(r)
}

// readState reads one state leaf bounded by <gnmi_timeout>.
func readState[T any](ctx context.Context, e *testEnv, q ygnmi.SingletonQuery[T]) (T, error) {
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	return ygnmi.Get(rctx, e.yc, q)
}

// recordBaseline implements Setup Step 1.
func recordBaseline(ctx context.Context, t *testing.T, e *testEnv) {
	var err error
	if e.hostname, err = readState(ctx, e, gnmi.OC().System().Hostname().State()); err != nil {
		t.Fatalf("Setup Step 1: reading /system/state/hostname failed: %v", err)
	}
	if e.bootTime, err = readState(ctx, e, gnmi.OC().System().BootTime().State()); err != nil {
		t.Fatalf("Setup Step 1: reading /system/state/boot-time failed: %v", err)
	}
	if e.datetime, err = readState(ctx, e, gnmi.OC().System().CurrentDatetime().State()); err != nil {
		t.Fatalf("Setup Step 1: reading /system/state/current-datetime failed: %v", err)
	}
	if e.configSnap, err = snapshotConfig(ctx, longLivedGet(t, e.dut)); err != nil {
		t.Fatalf("Setup Step 1: <config_snapshot> failed: %v", err)
	}
	for _, p := range e.configSnap.denied() {
		t.Logf("Setup Step 1: configuration comparison NOT RUN for %s: the DUT denied the read (PERMISSION_DENIED, for example from an authorization policy)", p)
	}
	if e.configSnap.leafCount() == 0 {
		t.Log("Setup Step 1: <config_snapshot> is empty (the DUT returned no CONFIG data for <config_subtrees>); the configuration comparison has no leaves to compare")
	}
	t.Logf("Setup Step 1: hostname %q, boot-time %d, %d configuration leaves recorded", e.hostname, e.bootTime, e.configSnap.leafCount())
}

// probeBudget implements <probe_budget>: 300 x <effective_interval>, capped
// so that <rpc_timeout>, <invariant_budget>, and <cleanup_budget> still fit
// between the end of probing and the test deadline. Both are measured from
// start (Setup Step 1). capped reports whether the deadline lowered it.
func probeBudget(interval time.Duration, start, deadline time.Time, hasDeadline bool) (budget time.Duration, capped bool) {
	budget = probeBudgetFactor * interval
	if !hasDeadline {
		return budget, false
	}
	if avail := deadline.Sub(start) - (rpcTimeout + invariantBudget + cleanupBudget); avail < budget {
		return avail, true
	}
	return budget, false
}

// runtimeGuard implements the Setup Step 2 runtime guard: it caps
// <probe_budget> against the test deadline, and stops the test when the
// deadline leaves no time to probe.
func runtimeGuard(t *testing.T, e *testEnv) {
	dl, hasDeadline := t.Deadline()
	budget, capped := probeBudget(e.sent.interval, e.brk.start, dl, hasDeadline)
	if budget <= time.Since(e.brk.start) {
		e.sent.close()
		t.Fatalf("insufficient test timeout: %v remaining, but <rpc_timeout> + <invariant_budget> + <cleanup_budget> need %v after probing",
			time.Until(dl).Round(time.Second), rpcTimeout+invariantBudget+cleanupBudget)
	}
	e.brk.budget = budget
	if capped {
		t.Logf("Setup Step 2: <probe_budget> capped by the test deadline to %v (300 x <effective_interval> is %v)", budget.Round(time.Second), probeBudgetFactor*e.sent.interval)
	}
}

// discoverGNOIServer implements Setup Step 3.
func discoverGNOIServer(ctx context.Context, t *testing.T, e *testEnv) error {
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	servers, err := ygnmi.GetAll(rctx, e.yc, gnmi.OC().System().GrpcServerAny().State())
	if err != nil {
		return fmt.Errorf("reading /system/grpc-servers failed: %v", err)
	}
	port := uint16(e.gnoiDialer.DevicePort)
	cands := filterServers(servers, func(s *oc.System_GrpcServer) bool { return s.GetPort() == port })
	if len(cands) != 1 {
		if len(cands) == 0 {
			cands = servers
		}
		// OpenConfig has no GNOI grpc-service identity; gNOI is served by the
		// gRPC server that hosts gNMI, so GNMI is the service to match. The
		// filter is skipped when no candidate reports state/services.
		if gnmiHosts := filterServers(cands, func(s *oc.System_GrpcServer) bool { return hasService(s, oc.SystemGrpc_GRPC_SERVICE_GNMI) }); len(gnmiHosts) > 0 {
			cands = gnmiHosts
		}
	}
	if len(cands) > 1 {
		cands = tieBreakByNewChannel(ctx, t, e, cands)
	}
	if len(cands) != 1 || !cands[0].GetEnable() {
		return fmt.Errorf("want exactly 1 enabled grpc-server hosting gNOI, got %d candidates %v", len(cands), serverNames(cands))
	}
	e.gnoiServer = cands[0].GetName()
	t.Logf("Setup Step 3: <gnoi_server> = %q", e.gnoiServer)
	return nil
}

func filterServers(in []*oc.System_GrpcServer, keep func(*oc.System_GrpcServer) bool) []*oc.System_GrpcServer {
	var out []*oc.System_GrpcServer
	for _, s := range in {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

func hasService(s *oc.System_GrpcServer, svc oc.E_SystemGrpc_GRPC_SERVICE) bool {
	for _, v := range s.Services {
		if v == svc {
			return true
		}
	}
	return false
}

// countTimeout counts a gNOI RPC (or dial) that did not end within
// <rpc_timeout> toward <unresponsive_limit>, as withProbe does.
func countTimeout(ctx context.Context, e *testEnv, err error) {
	if newOutcome(ctx, err).timedOut {
		e.brk.addUnresponsive()
	}
}

// serverNames returns the names of servers, for failure messages.
func serverNames(servers []*oc.System_GrpcServer) []string {
	var out []string
	for _, s := range servers {
		out = append(out, s.GetName())
	}
	return out
}

// tieBreakByNewChannel implements the Setup Step 3 tie-break: it selects the
// candidate whose state/counters/connection-accepts increases, or whose
// connection list gains an entry, while the test holds a newly opened gNOI
// channel that completed System.Time. If that does not single out exactly 1
// candidate, the observation is repeated once with another new channel and
// the candidate common to both observations (or selected by the second
// observation when the first selected none) is kept.
func tieBreakByNewChannel(ctx context.Context, t *testing.T, e *testEnv, cands []*oc.System_GrpcServer) []*oc.System_GrpcServer {
	first := observeNewChannel(ctx, t, e, cands)
	if len(first) == 1 {
		return first
	}
	second := observeNewChannel(ctx, t, e, cands)
	if len(first) == 0 {
		return second
	}
	in := map[string]bool{}
	for _, s := range first {
		in[s.GetName()] = true
	}
	return filterServers(second, func(s *oc.System_GrpcServer) bool { return in[s.GetName()] })
}

// observeNewChannel holds one new gNOI channel that completed System.Time and
// returns the candidates whose accept counter or connection list grew.
func observeNewChannel(ctx context.Context, t *testing.T, e *testEnv, cands []*oc.System_GrpcServer) []*oc.System_GrpcServer {
	beforeAcc := acceptCounts(ctx, e, cands)
	beforeConn := connectionCounts(ctx, e, cands)
	dctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	pc, err := dialProbe(dctx, e)
	if err != nil {
		countTimeout(dctx, e, err)
		t.Logf("Setup Step 3: tie-break channel failed: %v", err)
		return nil
	}
	defer func() {
		pc.conn.Close()
		e.noteClose(time.Now())
	}()
	if _, err := pc.c.System().Time(dctx, &spb.TimeRequest{}); err != nil {
		countTimeout(dctx, e, err)
		t.Logf("Setup Step 3: tie-break System.Time failed: %v", err)
		return nil
	}
	if len(beforeAcc) > 0 {
		awaitAcceptIncrease(ctx, e, beforeAcc)
	}
	afterAcc := acceptCounts(ctx, e, cands)
	afterConn := connectionCounts(ctx, e, cands)
	return filterServers(cands, func(s *oc.System_GrpcServer) bool {
		n := s.GetName()
		accGrew := afterAcc[n] > beforeAcc[n] && hasKey(beforeAcc, n)
		connGrew := afterConn[n] > beforeConn[n] && hasKey(beforeConn, n)
		return accGrew || connGrew
	})
}

func hasKey[V any](m map[string]V, k string) bool {
	_, ok := m[k]
	return ok
}

// acceptCounts reads state/counters/connection-accepts of each server that
// reports it.
func acceptCounts(ctx context.Context, e *testEnv, servers []*oc.System_GrpcServer) map[string]uint64 {
	out := map[string]uint64{}
	for _, s := range servers {
		rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
		v, err := ygnmi.Lookup(rctx, e.yc, gnmi.OC().System().GrpcServer(s.GetName()).Counters().ConnectionAccepts().State())
		cancel()
		if err != nil {
			continue
		}
		if n, ok := v.Val(); ok {
			out[s.GetName()] = n
		}
	}
	return out
}

// awaitAcceptIncrease watches the accept counters (event-driven, bounded by
// <settle_timeout>) until any server in before reports a larger value.
func awaitAcceptIncrease(ctx context.Context, e *testEnv, before map[string]uint64) {
	wctx, cancel := context.WithTimeout(ctx, e.settle())
	defer cancel()
	w := ygnmi.WatchAll(wctx, e.yc, gnmi.OC().System().GrpcServerAny().Counters().ConnectionAccepts().State(),
		func(v *ygnmi.Value[uint64]) error {
			n, ok := v.Val()
			if !ok {
				return ygnmi.Continue
			}
			name, found := "", false
			for _, el := range v.Path.GetElem() {
				if el.GetName() == "grpc-server" {
					name, found = el.GetKey()["name"], true
					break
				}
			}
			if b, tracked := before[name]; found && tracked && n > b {
				return nil
			}
			return ygnmi.Continue
		}, ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(sampleInterval))
	_, _ = w.Await() // a timeout leaves the decision to the final reads
}

func connectionCounts(ctx context.Context, e *testEnv, servers []*oc.System_GrpcServer) map[string]int {
	out := map[string]int{}
	for _, s := range servers {
		rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
		vals, err := ygnmi.LookupAll(rctx, e.yc, gnmi.OC().System().GrpcServer(s.GetName()).ConnectionAny().Address().State())
		cancel()
		if err == nil {
			out[s.GetName()] = len(vals)
		}
	}
	return out
}

// recordSessionBaseline implements Setup Step 4.
func recordSessionBaseline(ctx context.Context, t *testing.T, e *testEnv) error {
	preSessions := readSessionsOnce(ctx, t, e)
	orc, err := startOracle(t, e.dut, e.gnoiServer, e.sent.interval, connListSupported(ctx, t, e))
	if err != nil {
		return err
	}
	e.orc = orc
	if orc.idle() {
		return nil
	}
	learnIdentity(ctx, t, e, preSessions)
	learnClientAddress(ctx, t, e)
	// Let the observation channels of Steps 3 and 4 leave the baseline: their
	// entries may be sampled once more after the close and are absent only
	// once a later sample confirms it (event-driven on oracle samples).
	settled := e.lastCloseTime()
	if !settled.IsZero() {
		// Every stream must deliver a complete sample at least 2.5 x its own
		// interval after the close; the bound is <settle_timeout> plus
		// presence() and the completion margin, so that this wait never
		// ends before that sample can complete.
		bound := e.orc.settle() + e.orc.presence() + e.orc.completionMargin()
		e.orc.waitUntil(ctx, settled.Add(bound), func() bool { return e.orc.sampledSince(settled, 5) })
	}
	e.baseSet = e.orc.snapshot()
	t.Logf("Setup Step 4: baseline has %d connections and %d sessions; <client_address> %q; client identity %q",
		len(e.baseSet.conns), len(e.baseSet.sessions), e.orc.clientAddr, e.orc.identity)
	if e.orc.sessPath == nil {
		return nil
	}
	var own []string
	for id, user := range e.baseSet.sessions {
		if e.orc.identity == "" || user == e.orc.identity {
			own = append(own, id)
		}
	}
	if len(own) > baselineSessionLimit {
		sort.Strings(own)
		return fmt.Errorf("baseline session count above limit (possibly residual sessions from an earlier failing run): %d > %d; session IDs %v",
			len(own), baselineSessionLimit, own)
	}
	return nil
}

// connListSupported reports whether the DUT accepts the connection list path
// of <gnoi_server>, using a one-off gNMI.Get taken before the oracle
// subscription opens, so that a rejected path never rejects the whole
// subscription.
func connListSupported(ctx context.Context, t *testing.T, e *testEnv) bool {
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	if _, err := ygnmi.LookupAll(rctx, e.yc, gnmi.OC().System().GrpcServer(e.gnoiServer).ConnectionAny().Address().State()); err != nil {
		t.Logf("connection-table check NOT RUN: list not populated (the DUT rejected the connection list path: %v)", err)
		return false
	}
	return true
}

// readSessionsOnce reads the session table once with gNMI.Get, before the
// oracle subscription exists.
func readSessionsOnce(ctx context.Context, t *testing.T, e *testEnv) map[string]bool {
	native := deviations.GrpcAaaSessionStateNativePath(e.dut)
	if native == "" {
		return nil
	}
	p, err := parseNativePath(native)
	if err != nil {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	resp, err := e.dut.RawAPIs().GNMI(t).Get(rctx, &gpb.GetRequest{Path: []*gpb.Path{p}, Type: gpb.GetRequest_STATE, Encoding: gpb.Encoding_PROTO})
	if err != nil {
		t.Logf("Setup Step 4: one-off session table read failed: %v", err)
		return nil
	}
	ids := map[string]bool{}
	for _, n := range resp.GetNotification() {
		for _, u := range n.GetUpdate() {
			elems := append(append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...), u.GetPath().GetElem()...)
			if key, _, ok := matchList(elems, p, ""); ok {
				ids[key] = true
			}
		}
	}
	return ids
}

// learnIdentity takes the username of the oracle subscription's own session,
// the only persistent session the test opened since readSessionsOnce. Other
// management clients can open sessions in the same window, so when more than
// 1 username results, the candidates are narrowed (at most twice) to the
// usernames that also open a new session while a short-lived marker gNMI
// subscription of the test is open.
func learnIdentity(ctx context.Context, t *testing.T, e *testEnv, pre map[string]bool) {
	if e.orc.sessPath == nil {
		return
	}
	users := map[string]bool{}
	for id, user := range e.orc.snapshot().sessions {
		if !pre[id] && user != "" {
			users[user] = true
		}
	}
	for attempt := 0; len(users) > 1 && attempt < 2; attempt++ {
		next := map[string]bool{}
		for u := range markerSessionUsers(ctx, t, e) {
			if users[u] {
				next[u] = true
			}
		}
		if len(next) > 0 {
			users = next
		}
	}
	if len(users) == 1 {
		e.orc.identity = firstKey(users)
		return
	}
	t.Logf("Setup Step 4: client identity unavailable (%d candidate usernames); every new session is considered", len(users))
}

// markerSessionUsers opens a short-lived marker gNMI.Subscribe channel and
// returns the usernames of the sessions that appear while it is open.
func markerSessionUsers(ctx context.Context, t *testing.T, e *testEnv) map[string]bool {
	pre := e.orc.snapshot()
	mctx, cancel := context.WithTimeout(ctx, e.orc.settle())
	defer cancel()
	conn, err := e.gnmiDialer.Dial(mctx)
	if err != nil {
		t.Logf("Setup Step 4: marker channel failed: %v", err)
		return nil
	}
	defer func() {
		conn.Close()
		e.noteClose(time.Now()) // the marker session must leave before the baseline
	}()
	sub, err := gpb.NewGNMIClient(conn).Subscribe(mctx)
	if err == nil {
		err = sub.Send(sampleSubscription(sampleInterval, &gpb.Path{Origin: "openconfig", Elem: []*gpb.PathElem{
			{Name: "system"}, {Name: "state"}, {Name: "current-datetime"}}}))
	}
	if err == nil {
		_, err = sub.Recv()
	}
	if err != nil {
		t.Logf("Setup Step 4: marker subscription failed: %v", err)
		return nil
	}
	users := map[string]bool{}
	e.orc.waitUntil(mctx, time.Now().Add(e.orc.settle()), func() bool {
		for id, user := range e.orc.snapshot().sessions {
			if _, ok := pre.sessions[id]; !ok && user != "" {
				users[user] = true
			}
		}
		return len(users) > 0
	})
	return users
}

// learnClientAddress implements the Setup Step 4 client address rule.
func learnClientAddress(ctx context.Context, t *testing.T, e *testEnv) {
	if e.orc.connPath == nil {
		return // already logged by connListSupported
	}
	first := observeNewConnections(ctx, t, e)
	if len(first) == 0 {
		t.Log("connection-table check NOT RUN: list not populated")
		return
	}
	e.orc.connChecks = true
	if addrs := addressSet(first); len(addrs) == 1 {
		e.orc.clientAddr = firstKey(addrs)
		return
	}
	common := intersectAddr(addressSet(first), addressSet(observeNewConnections(ctx, t, e)))
	if len(common) == 1 {
		e.orc.clientAddr = firstKey(common)
		return
	}
	t.Log("connection attribution unavailable")
}

// observeNewConnections holds a new gNOI channel that completed System.Time
// and returns the connection entries that appeared meanwhile.
func observeNewConnections(ctx context.Context, t *testing.T, e *testEnv) map[string]string {
	pre := e.orc.snapshot()
	dctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	pc, err := dialProbe(dctx, e)
	if err != nil {
		countTimeout(dctx, e, err)
		return nil
	}
	defer func() {
		pc.conn.Close()
		e.noteClose(time.Now())
	}()
	if _, err := pc.c.System().Time(dctx, &spb.TimeRequest{}); err != nil {
		countTimeout(dctx, e, err)
		return nil
	}
	newConns := map[string]string{}
	e.orc.waitUntil(ctx, time.Now().Add(e.orc.settle()), func() bool {
		for k, a := range e.orc.snapshot().conns {
			if _, ok := pre.conns[k]; !ok {
				newConns[k] = a
			}
		}
		return len(newConns) > 0
	})
	return newConns
}

func addressSet(m map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, a := range m {
		out[a] = true
	}
	return out
}

func intersectAddr(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if b[k] {
			out[k] = true
		}
	}
	return out
}

func firstKey(m map[string]bool) string {
	for k := range m {
		return k
	}
	return ""
}

// confirmSystemReachable implements Setup Step 5.
func confirmSystemReachable(ctx context.Context, t *testing.T, e *testEnv) error {
	var ts uint64
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		resp, err := pc.c.System().Time(ctx, &spb.TimeRequest{})
		if err == nil && resp != nil {
			ts = resp.GetTime()
		}
		return newOutcome(ctx, err)
	})
	e.led.recordAux("/gnoi.system.System/Time", o, o.code != codes.OK)
	if o.code != codes.OK || ts == 0 {
		return fmt.Errorf("System.Time got %v with time %d, want OK with a non-zero time", o.code, ts)
	}
	return nil
}

// resolveScratchDir implements Setup Step 6.
func resolveScratchDir(ctx context.Context, t *testing.T, e *testEnv) error {
	for _, dir := range scratchCandidates {
		usable, err := scratchUsable(ctx, t, e, dir)
		if err != nil {
			return err
		}
		if usable {
			e.scratchDir = dir
			break
		}
	}
	if e.scratchDir == "" {
		return fmt.Errorf("no <scratch_dir> candidate in %v accepts File.Put, lists the file in File.Stat, and accepts File.Remove", scratchCandidates)
	}
	cf := filePath(e.scratchDir, cancelFile)
	var rm outcome
	absent := false
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		rm = removePath(ctx, pc, cf)
		var o outcome
		absent, o = checkAbsent(ctx, pc, e.scratchDir, cancelFile)
		return o
	})
	rm.notSent = o.notSent
	if !o.notSent && rm.code != codes.OK && rm.code != codes.NotFound {
		// Any status is accepted; the file absence check below decides.
		t.Logf("Setup Step 6: File.Remove(%s) returned %v", cf, rm.code)
	}
	e.led.recordAux("/gnoi.file.File/Remove", rm, false) // any status: the absence check decides
	e.led.recordAux("/gnoi.file.File/Stat", o, !absent)
	if !absent {
		return fmt.Errorf("<cancel_file> %s is not absent after removal: File.Stat(%s) got %v, or still lists it", cf, e.scratchDir, o.code)
	}
	t.Logf("Setup Step 6: <scratch_dir> = %q", e.scratchDir)
	return nil
}

// scratchUsable reports whether dir accepts File.Put of <probe_file>, lists
// it in File.Stat on dir (so the file absence rule can be trusted there), and
// accepts File.Remove of it. An authorization denial is a setup failure, not
// a rejected candidate (README "Authorization denials are setup failures").
func scratchUsable(ctx context.Context, t *testing.T, e *testEnv, dir string) (bool, error) {
	pf := filePath(dir, probeFile)
	usable := false
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		// The channel is open here, so every call below reached the DUT. A
		// rejected candidate is not a failure; only the calls are recorded.
		o := putProbeFile(ctx, pc, pf)
		e.led.recordAux("/gnoi.file.File/Put", o, false)
		if o.code != codes.OK {
			return o
		}
		resp, so := statPath(ctx, pc, dir)
		e.led.recordAux("/gnoi.file.File/Stat", so, false)
		listed := so.code == codes.OK && listedIn(resp, probeFile)
		// <probe_file> is removed whether or not it was listed.
		o = removePath(ctx, pc, pf)
		e.led.recordAux("/gnoi.file.File/Remove", o, false)
		switch {
		case isAuthDenial(so.code):
			return so
		case isAuthDenial(o.code):
			return o
		case so.timedOut || codeIn(so.code, codes.Unavailable, codes.ResourceExhausted):
			return so
		case o.timedOut || codeIn(o.code, codes.Unavailable, codes.ResourceExhausted):
			return o
		case so.code != codes.OK:
			return so
		case !listed:
			o.err = fmt.Errorf("File.Stat(%s) does not list %s after File.Put", dir, probeFile)
			return o
		}
		usable = o.code == codes.OK
		return o
	})
	if isAuthDenial(o.code) {
		return false, fmt.Errorf("File RPC on <scratch_dir> candidate %q got %v; the test client is not authorized", dir, o.code)
	}
	if o.timedOut || codeIn(o.code, codes.Unavailable, codes.ResourceExhausted) {
		// A server or session failure is never read as an unusable directory
		// (README Setup Step 6).
		return false, fmt.Errorf("File RPC on <scratch_dir> candidate %q got %v (no end within <rpc_timeout>: %v): server or session failure", dir, o.code, o.timedOut)
	}
	if !usable {
		t.Logf("Setup Step 6: <scratch_dir> candidate %q rejected: %v", dir, o.err)
	}
	return usable, nil
}

// recordPreconditions implements Setup Step 7.
func recordPreconditions(ctx context.Context, t *testing.T, e *testEnv) error {
	type pre struct {
		rpc string
		run func(context.Context, *probeConn) outcome
	}
	steps := []pre{
		{"/gnoi.file.File/Stat", func(ctx context.Context, pc *probeConn) outcome {
			resp, o := statPath(ctx, pc, e.scratchDir)
			// Recorded only on OK; otherwise the checks against it are not run.
			if o.code == codes.OK {
				e.scratchFiles = map[string]bool{}
				for n := range scratchEntries(resp) {
					e.scratchFiles[n] = true
				}
			}
			return o
		}},
		{"/gnoi.os.OS/Verify", func(ctx context.Context, pc *probeConn) outcome {
			resp, err := pc.c.OS().Verify(ctx, &ospb.VerifyRequest{})
			if err == nil && resp != nil {
				e.runningVer, e.standbySnap = resp.GetVersion(), resp.GetVerifyStandby()
			}
			return newOutcome(ctx, err)
		}},
		{"/gnoi.containerz.Containerz/ListImage", func(ctx context.Context, pc *probeConn) outcome {
			set, o := listImages(ctx, pc)
			e.containerzOK = o.code != codes.Unimplemented
			if o.code == codes.OK {
				e.images = set
			}
			return o
		}},
		{"/gnoi.containerz.Containerz/ListContainer", func(ctx context.Context, pc *probeConn) outcome {
			set, o := listContainers(ctx, pc)
			if o.code == codes.OK {
				e.containers = set
			}
			return o
		}},
		{bootConfigGetMethod, func(ctx context.Context, pc *probeConn) outcome {
			bc, o := getBootConfig(ctx, pc)
			if o.code == codes.OK {
				e.bootSnap, e.bootRecorded = bc, true
			}
			return o
		}},
		{"/gnoi.certificate.CertificateManagement/GetCertificates", func(ctx context.Context, pc *probeConn) outcome {
			set, o := certIDs(ctx, pc)
			if o.code == codes.OK {
				e.certs = set
			}
			return o
		}},
		{"/gnoi.diag.Diag/GetBERTResult", runGetBERTResult},
	}
	for _, s := range steps {
		o, _ := withProbe(ctx, t, e, s.run)
		// A precondition fails only on the results that stop setup below
		// (README Setup Step 7); any other status, for example UNIMPLEMENTED
		// from a service the DUT does not support, only means the snapshot is
		// not recorded.
		denied := isAuthDenial(o.code)
		unaccepted := codeIn(o.code, codes.Unavailable, codes.ResourceExhausted) || o.timedOut
		e.led.recordAux(s.rpc, o, denied || unaccepted)
		if denied {
			return fmt.Errorf("precondition RPC %s got %v; the test client is not authorized", s.rpc, o.code)
		}
		if unaccepted {
			return fmt.Errorf("precondition RPC %s got %v, which is never accepted", s.rpc, o.code)
		}
		t.Logf("Setup Step 7: precondition %s returned %v", s.rpc, o.code)
	}
	if e.runningVer == "" {
		return errors.New("OS.Verify did not report <running_version>")
	}
	mounts, err := mountAvailable(ctx, t, e)
	if err != nil {
		t.Logf("Setup Step 7: optional staging space snapshot not recorded; the staging space checks are not run: %v", err)
	}
	e.mounts = mounts
	// The admission counter baseline and the matching ledger call totals are
	// taken together, after every setup gNOI RPC (Steps 3 to 7), so setup
	// calls are excluded from the gNOI-5.5.1 and gNOI-5.5.2 call deltas.
	e.counters = accessAccepts(ctx, e)
	e.counterCalls = e.led.callCounts()
	return nil
}

// ---------------------------------------------------------------------------
// Subtests.
// ---------------------------------------------------------------------------

// oracleVisibility implements gNOI-5.5.1 Step 1.
func oracleVisibility(ctx context.Context, t *testing.T, e *testEnv) bool {
	if e.orc.sessPath == nil {
		t.Log("gNOI-5.5.1 Step 1 skipped: no session source")
		return true
	}
	pre := e.orc.snapshot()
	// <settle_timeout> runs from the moment the channel is opened, and it
	// bounds both the handshake and the wait for the new session.
	opened := time.Now()
	// sctx lives as long as the visibility channel. The dial and the first
	// response are bounded by the same <settle_timeout> deadline, so a
	// stalled DUT cannot hang the test, and success does not cancel the
	// stream.
	sctx, cancel := context.WithCancel(ctx)
	conn, err := openVisibilityStream(sctx, t, e, opened.Add(e.orc.settle()))
	if err != nil {
		cancel()
		if conn != nil {
			conn.Close()
			e.noteClose(time.Now())
		}
		t.Errorf("gNOI-5.5.1 Step 1: the visibility subscription failed: %v", err)
		return false
	}
	var own []string
	appeared := e.orc.waitUntil(ctx, opened.Add(e.orc.settle()), func() bool {
		own = e.orc.newEntries(pre, e.orc.snapshot()).sessions
		return len(own) > 0
	})
	cancel()
	conn.Close()
	e.noteClose(time.Now())
	if err := e.orc.streamErr(); err != nil {
		t.Errorf("gNOI-5.5.1 Step 1: the oracle subscription stopped or stalled while waiting for the new session: %v", err)
		return false
	}
	if !appeared {
		t.Errorf("gNOI-5.5.1 Step 1: no new session for the test client identity appeared within %v", e.orc.settle())
		return false
	}
	// Absence counts only from a sample received after the channel closed.
	closed := e.lastCloseTime()
	gone := e.orc.waitUntil(ctx, time.Now().Add(e.orc.settle()+e.orc.presence()+e.orc.completionMargin()), func() bool {
		if !e.orc.sampledSince(closed, 0) {
			return false
		}
		cur := e.orc.snapshot()
		for _, id := range own {
			if _, ok := cur.sessions[id]; ok {
				return false
			}
		}
		return true
	})
	// Absence is confirmed only by fresh samples, and a stall makes the
	// verdict invalid, so "gone" counts only while the stream is healthy.
	if err := e.orc.streamErr(); err != nil {
		t.Errorf("gNOI-5.5.1 Step 1: the oracle subscription stopped or stalled while waiting for the session to be released: %v", err)
		return false
	}
	if !gone {
		t.Errorf("gNOI-5.5.1 Step 1: session(s) %v still present %v after the channel closed", own, e.orc.settle())
		return false
	}
	return gnoiSessionVisibility(ctx, t, e)
}

// gnoiSessionVisibility implements the gNOI part of gNOI-5.5.1 Step 1: while
// a gNOI system.System.Ping stream is open, a new session for the test client
// identity must appear, and it must be released after the client cancels the
// stream. This proves that gNOI sessions are visible under the learned
// identity, so gNOI leaks cannot be filtered out.
func gnoiSessionVisibility(ctx context.Context, t *testing.T, e *testEnv) bool {
	pre := e.orc.snapshot()
	// As for the gNMI part, <settle_timeout> runs from the moment the gNOI
	// channel is opened.
	opened := time.Now()
	dctx, dcancel := context.WithTimeout(ctx, rpcTimeout)
	defer dcancel()
	pc, err := dialProbe(dctx, e)
	if err != nil {
		countTimeout(dctx, e, err)
		t.Errorf("gNOI-5.5.1 Step 1: dialing a gNOI channel failed: %v", err)
		return false
	}
	sctx, scancel := context.WithCancel(dctx)
	stream, err := pc.c.System().Ping(sctx, &spb.PingRequest{Destination: pingDestination, Count: pingCount, Interval: int64(pingInterval)})
	ended := make(chan error, 1)
	if err != nil {
		ended <- err
	} else {
		go func() {
			for {
				if _, err := stream.Recv(); err != nil {
					ended <- err
					return
				}
			}
		}()
	}
	var own []string
	var endErr error
	streamEnded := false
	e.orc.waitUntil(ctx, opened.Add(e.orc.settle()), func() bool {
		select {
		case endErr = <-ended:
			streamEnded = true
		default:
		}
		own = e.orc.newEntries(pre, e.orc.snapshot()).sessions
		return len(own) > 0 || streamEnded
	})
	scancel()
	pc.conn.Close()
	e.noteClose(time.Now())
	o := outcome{}
	if streamEnded && endErr != io.EOF {
		o = newOutcome(dctx, endErr)
	}
	e.led.recordAux("/gnoi.system.System/Ping", o, false)
	if err := e.orc.streamErr(); err != nil {
		t.Errorf("gNOI-5.5.1 Step 1: the oracle subscription stopped or stalled during the gNOI visibility check: %v", err)
		return false
	}
	if len(own) == 0 {
		if streamEnded {
			if isAuthDenial(o.code) {
				e.brk.trip(fmt.Sprintf("authorization denial on system.System.Ping: %v", o.code))
				t.Errorf("gNOI-5.5.1 Step 1: setup failure: system.System.Ping got %v; the test client is not authorized", o.code)
				return false
			}
			if o.timedOut || codeIn(o.code, codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded) {
				// These results are never accepted from any RPC.
				t.Errorf("gNOI-5.5.1 Step 1: system.System.Ping got %v, which is never accepted", o.code)
				return false
			}
			// The stream ended before a session could be observed (for
			// example, UNIMPLEMENTED): the check cannot run.
			t.Logf("gNOI-5.5.1 Step 1: gNOI session visibility check NOT RUN: system.System.Ping ended with %v before a session was observed", o.code)
			return true
		}
		t.Errorf("gNOI-5.5.1 Step 1: no new session for the test client identity appeared within %v while a gNOI stream was open", e.orc.settle())
		return false
	}
	// Absence counts only from a sample received after the channel closed.
	closed := e.lastCloseTime()
	gone := e.orc.waitUntil(ctx, time.Now().Add(e.orc.settle()+e.orc.presence()+e.orc.completionMargin()), func() bool {
		if !e.orc.sampledSince(closed, 0) {
			return false
		}
		cur := e.orc.snapshot()
		for _, id := range own {
			if _, ok := cur.sessions[id]; ok {
				return false
			}
		}
		return true
	})
	if err := e.orc.streamErr(); err != nil {
		t.Errorf("gNOI-5.5.1 Step 1: the oracle subscription stopped or stalled while waiting for the gNOI session to be released: %v", err)
		return false
	}
	if !gone {
		t.Errorf("gNOI-5.5.1 Step 1: gNOI session(s) %v still present %v after the client canceled the stream", own, e.orc.settle())
		return false
	}
	t.Logf("gNOI-5.5.1 Step 1: gNOI session %v appeared and was released", own)
	return true
}

// openVisibilityStream dials a new gNMI channel and opens the visibility
// subscription on ctx (which keeps the stream open until it is canceled),
// waiting until deadline at most for the dial and the first response. It
// returns the channel (when dialed) even on error, so the caller closes it.
func openVisibilityStream(ctx context.Context, t *testing.T, e *testEnv, deadline time.Time) (*grpc.ClientConn, error) {
	dctx, dcancel := context.WithDeadline(ctx, deadline)
	defer dcancel()
	conn, err := e.gnmiDialer.Dial(dctx)
	if err != nil {
		return nil, fmt.Errorf("dialing a new gRPC channel failed: %v", err)
	}
	stream, err := gpb.NewGNMIClient(conn).Subscribe(ctx)
	if err == nil {
		err = stream.Send(sampleSubscription(sampleInterval, heartbeatPath))
	}
	if err != nil {
		return conn, err
	}
	// Fail fast on an immediate rejection (as markerSessionUsers does), and
	// bound the wait for the first response.
	first := make(chan error, 1)
	go func() {
		_, err := stream.Recv()
		first <- err
	}()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case err = <-first:
	case <-timer.C:
		err = fmt.Errorf("no response within %v of opening the channel", e.orc.settle())
	case <-ctx.Done():
		err = ctx.Err()
	}
	return conn, err
}

// positiveControls returns P1 to P3 (gNOI-5.5.1 Step 2).
func positiveControls(e *testEnv) []probe {
	return []probe{
		{id: "P1", rpc: "/gnoi.system.System/Time", run: func(ctx context.Context, pc *probeConn) outcome {
			_, err := pc.c.System().Time(ctx, &spb.TimeRequest{})
			return newOutcome(ctx, err)
		}, verdict: acceptCodes(codes.OK)},
		{id: "P2", rpc: "/gnoi.file.File/Stat", run: func(ctx context.Context, pc *probeConn) outcome {
			_, o := statPath(ctx, pc, e.scratchDir)
			return o
		}, verdict: acceptCodes(codes.OK)},
		{id: "P3", rpc: "/gnoi.os.OS/Verify", run: func(ctx context.Context, pc *probeConn) outcome {
			resp, err := pc.c.OS().Verify(ctx, &ospb.VerifyRequest{})
			o := newOutcome(ctx, err)
			if err == nil && resp.GetVersion() != e.runningVer {
				o.code, o.detail = codes.Unknown, fmt.Sprintf("version %q, want %q", resp.GetVersion(), e.runningVer)
			}
			return o
		}, verdict: acceptCodes(codes.OK)},
	}
}

// testUnaryErrorPaths implements gNOI-5.5.1.
func testUnaryErrorPaths(ctx context.Context, t *testing.T, e *testEnv) {
	if reason := e.brk.tripped(); reason != "" {
		t.Skipf("probing stopped: %s", reason)
	}
	skippedBefore := e.skippedProbes()
	t.Log("gNOI-5.5.1 Step 1 - Oracle visibility check")
	if !oracleVisibility(ctx, t, e) {
		e.brk.trip("oracle invalid")
		return
	}
	t.Log("gNOI-5.5.1 Step 2 - Positive control probes")
	failedBefore := e.led.failureCount()
	leaksBefore := e.led.leaks()
	for _, p := range positiveControls(e) {
		runProbe(ctx, t, e, p, runMode{oracle: true})
	}
	if e.led.failureCount() != failedBefore || e.led.leaks() != leaksBefore {
		e.brk.trip("oracle invalid")
		t.Error("gNOI-5.5.1 Step 2: oracle invalid: a positive control failed or showed a non-zero delta")
		return
	}
	t.Log("gNOI-5.5.1 Steps 3 to 5 - Unary error-path probes, BERT safety stop, and oracle")
	for _, p := range unaryProbes(e) {
		runProbe(ctx, t, e, p, runMode{oracle: true})
	}
	skipIfUnverified(t, e, "gNOI-5.5.1", skippedBefore)
}

// installLockProbe is the gNOI-5.5.2 Step 4 install lock release check.
func installLockProbe(e *testEnv) probe {
	run := func(ctx context.Context, pc *probeConn) outcome {
		stream, err := pc.c.OS().Install(ctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		if o, ok := sendInstallRequest(ctx, stream, &ospb.InstallRequest{Request: &ospb.InstallRequest_TransferRequest{
			TransferRequest: &ospb.TransferRequest{Version: e.runningVer}}}); !ok {
			return o
		}
		o := outcome{}
		for {
			resp, err := stream.Recv()
			if err != nil {
				// The DUT ended the RPC before any answer.
				o2 := newOutcome(ctx, err)
				o2.installErrors, o2.installOther = o.installErrors, o.installOther
				return o2
			}
			if ie := resp.GetInstallError(); ie != nil {
				o.installErrors = append(o.installErrors, ie.GetType())
				break
			}
			if resp.GetValidated() != nil || resp.GetTransferReady() != nil {
				o.installOther++
				break
			}
			// sync_progress and transfer_progress may arrive first.
		}
		_ = stream.CloseSend()
		var final error
		for {
			if _, err := stream.Recv(); err != nil {
				final = err
				break
			}
		}
		// After the answer, the final status of the half-closed RPC is not
		// otherwise judged, except for results that are never accepted.
		if fo := newOutcome(ctx, final); final != io.EOF && (fo.timedOut || codeIn(fo.code, codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded)) {
			o.code, o.err, o.timedOut = fo.code, fo.err, fo.timedOut
		}
		if len(o.installErrors) > 0 {
			o.detail = fmt.Sprintf("(install_error types %v)", o.installErrors)
		}
		return o
	}
	verdict := func(o outcome, _ *testEnv) (bool, string) {
		// Results that are never accepted fail the check even after an
		// answer (Cleanup step 4 calls this verdict without judge).
		if o.timedOut || codeIn(o.code, codes.Unavailable, codes.ResourceExhausted, codes.DeadlineExceeded) {
			return false, fmt.Sprintf("got %v, which is never accepted (timed out: %v)", o.code, o.timedOut)
		}
		for _, typ := range o.installErrors {
			if typ == ospb.InstallError_INSTALL_IN_PROGRESS {
				return false, "install lock still held: install_error INSTALL_IN_PROGRESS"
			}
		}
		if o.installOther > 0 || len(o.installErrors) > 0 {
			return true, ""
		}
		if o.code == codes.Unimplemented {
			// OS.Install is not implemented, so no install lock can be held.
			return true, ""
		}
		return false, fmt.Sprintf("got %v without validated, transfer_ready, or install_error", o.code)
	}
	return probe{id: "install-lock", rpc: "/gnoi.os.OS/Install", run: run, verdict: verdict}
}

// runInstallLockCheck runs the install lock check with the oracle and records
// whether it passed.
func runInstallLockCheck(ctx context.Context, t *testing.T, e *testEnv, m runMode, label string) bool {
	t.Log(label)
	before := e.led.failureCount()
	p := installLockProbe(e)
	p.id = label
	ran := runProbe(ctx, t, e, p, m)
	e.mu.Lock()
	defer e.mu.Unlock()
	if !ran || e.led.failureCount() != before {
		e.lockFailed = true
		return false
	}
	e.lockCheckOK = true
	return true
}

// testStreamingErrorPaths implements gNOI-5.5.2.
func testStreamingErrorPaths(ctx context.Context, t *testing.T, e *testEnv) {
	if reason := e.brk.tripped(); reason != "" {
		t.Skipf("probing stopped: %s", reason)
	}
	skippedBefore := e.skippedProbes()
	lockMode := runMode{oracle: true}
	t.Log("gNOI-5.5.2 Step 1 - Zero-message half-close")
	for _, p := range zeroMessageProbes() {
		ran := runProbe(ctx, t, e, p, runMode{oracle: true})
		if p.id == "Z3" {
			if ran {
				// Cleanup step 4 applies only once an OS.Install probe was sent.
				e.mu.Lock()
				e.installProbed = true
				e.mu.Unlock()
			}
			runInstallLockCheck(ctx, t, e, lockMode, "gNOI-5.5.2 Step 4 - Install lock release check (after Z3)")
		}
	}
	t.Log("gNOI-5.5.2 Step 2 - Out-of-order first message")
	for _, p := range outOfOrderProbes() {
		runProbe(ctx, t, e, p, runMode{oracle: true, nonMutation: true})
		if p.id == "N1c" {
			runInstallLockCheck(ctx, t, e, lockMode, "gNOI-5.5.2 Step 4 - Install lock release check (after N1c)")
		}
	}
	t.Log("gNOI-5.5.2 Step 3 - Client cancel after a valid first message")
	runProbe(ctx, t, e, cancelPutProbe(e), runMode{oracle: true, nonMutation: true})
	runProbe(ctx, t, e, cancelInstallProbe(), runMode{oracle: true, nonMutation: true})
	runInstallLockCheck(ctx, t, e, lockMode, "gNOI-5.5.2 Step 4 - Install lock release check (after N3)")
	t.Log("gNOI-5.5.2 Step 5 - The oracle was applied after every probe of Steps 1 to 4 (see each probe above)")
	logAdmissionCounters(ctx, t, e)
	skipIfUnverified(t, e, "gNOI-5.5.2", skippedBefore)
}

// cancelPutProbe is N2.
func cancelPutProbe(e *testEnv) probe {
	cf := filePath(e.scratchDir, cancelFile)
	run := func(ctx context.Context, pc *probeConn) outcome {
		sctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := pc.c.File().Put(sctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		for _, req := range []*fpb.PutRequest{
			{Request: &fpb.PutRequest_Open{Open: &fpb.PutRequest_Details{RemoteFile: cf, Permissions: cancelPerms}}},
			{Request: &fpb.PutRequest_Contents{Contents: []byte(cancelContents)}},
		} {
			if err := stream.Send(req); err != nil {
				// The DUT ended the RPC before the client cancel (for example,
				// it rejected the open message): report its final status, so
				// that an early rejection is never masked as CANCELLED.
				_, rerr := stream.CloseAndRecv()
				o := newOutcome(ctx, rerr)
				o.detail = fmt.Sprintf("(the DUT ended the RPC before the client cancel: send failed with %v)", err)
				return o
			}
		}
		cancel() // RST_STREAM CANCEL without PutRequest{hash}.
		_, err = stream.CloseAndRecv()
		return newOutcome(ctx, err)
	}
	return probe{id: "N2", rpc: "/gnoi.file.File/Put", run: run, verdict: acceptCodes(codes.Canceled), nonMutation: checkCancelFileRemoved}
}

// checkCancelFileRemoved polls the file absence rule for <cancel_file> every
// <poll_interval> until it is absent or until <settle_timeout> has passed,
// with at most 7 calls (README bounded gNOI poll; a gNOI file state cannot be
// watched with gNMI).
func checkCancelFileRemoved(ctx context.Context, t *testing.T, e *testEnv) bool {
	cf := filePath(e.scratchDir, cancelFile)
	deadline := time.Now().Add(e.settle())
	ticker := time.NewTicker(e.settle() / pollDivisor)
	defer ticker.Stop()
	var last codes.Code
	for i := 0; i < maxRemovalPolls; i++ {
		absent := false
		o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
			var o outcome
			absent, o = checkAbsent(ctx, pc, e.scratchDir, cancelFile)
			return o
		})
		e.led.recordAux("/gnoi.file.File/Stat", o, false)
		if last = o.code; absent {
			return true
		}
		if time.Now().After(deadline) || i == maxRemovalPolls-1 {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Errorf("N2 non-mutation: polling File.Stat(%s) stopped: %v", cf, ctx.Err())
			return false
		}
	}
	t.Errorf("N2 non-mutation: partial <cancel_file> %s remains (File.Stat(%s) %v, still listed or not readable, after %v)", cf, e.scratchDir, last, e.settle())
	return false
}

// cancelInstallProbe is N3.
func cancelInstallProbe() probe {
	run := func(ctx context.Context, pc *probeConn) outcome {
		sctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := pc.c.OS().Install(sctx)
		if err != nil {
			return newOutcome(ctx, err)
		}
		if o, ok := sendInstallRequest(ctx, stream, &ospb.InstallRequest{Request: &ospb.InstallRequest_TransferRequest{
			TransferRequest: &ospb.TransferRequest{Version: nonexistentVersion}}}); !ok {
			return o
		}
		// Wait for the first transfer_ready or install_error; sync_progress and
		// transfer_progress may arrive first.
		for {
			resp, err := stream.Recv()
			if err != nil {
				return newOutcome(ctx, err)
			}
			if ie := resp.GetInstallError(); ie != nil {
				return outcome{installErrors: []ospb.InstallError_Type{ie.GetType()}, responses: 1}
			}
			if resp.GetTransferReady() != nil {
				break
			}
		}
		cancel()
		_, err = stream.Recv()
		return newOutcome(ctx, err)
	}
	verdict := func(o outcome, _ *testEnv) (bool, string) {
		if o.code == codes.Canceled || len(o.installErrors) > 0 || o.code == codes.Unimplemented {
			return true, ""
		}
		return false, fmt.Sprintf("got %v, want CANCELLED, an install_error answer, or UNIMPLEMENTED", o.code)
	}
	nonMutation := func(ctx context.Context, t *testing.T, e *testEnv) bool {
		return checkStaging(ctx, t, e, "N3 optional staging space check")
	}
	return probe{id: "N3", rpc: "/gnoi.os.OS/Install", run: run, verdict: verdict, nonMutation: nonMutation}
}

// logAdmissionCounters implements the optional, informational AAA admission
// counter check: each probed RPC name increases by at least its calls.
func logAdmissionCounters(ctx context.Context, t *testing.T, e *testEnv) {
	if e.counters == nil {
		t.Log("AAA admission counters not populated; check skipped")
		return
	}
	cur := accessAccepts(ctx, e)
	if cur == nil {
		t.Log("AAA admission counters not populated at the end of gNOI-5.5.2; check skipped")
		return
	}
	now := e.led.callCounts()
	for rpc, total := range now {
		calls := total - e.counterCalls[rpc]
		before, inBefore := e.counters[rpc]
		after, inAfter := cur[rpc]
		switch {
		case calls <= 0:
		case !inBefore || !inAfter:
			// The DUT does not report a counter under this RPC name at both
			// ends of the interval; there is nothing to compare.
			t.Logf("admission counter for %s not reported at both ends of the interval; check skipped", rpc)
		case after < before:
			t.Logf("admission counter for %s decreased (%d -> %d); counter reset, check skipped", rpc, before, after)
		case after-before < uint64(calls):
			t.Logf("admission counter below expected for %s: +%d, want at least +%d", rpc, after-before, calls)
		}
	}
}

// testRepetitionAndInvariants implements gNOI-5.5.3.
func testRepetitionAndInvariants(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 1 - Escalation stop")
	skipped := "" // why Steps 2 to 4 did not run; "" when they ran
	switch {
	case e.brk.tripped() != "":
		skipped = e.brk.tripped()
		t.Logf("Steps 2 to 4 skipped: %s", skipped)
	case !e.led.clean():
		skipped = "failure already detected; repetition suppressed to bound residual state and runtime"
		t.Logf("Steps 2 to 4 skipped: %s", skipped)
	default:
		e.mu.Lock()
		e.repetitionRan = true
		e.mu.Unlock()
		if sequentialRepetition(ctx, t, e) {
			concurrentBurst(ctx, t, e)
		}
		// Steps 2 to 4 count as run only when every <burst_total> RPC was
		// issued: probing can stop mid-step (for example, at <probe_budget>),
		// and a partial repetition is never reported as passed.
		if sent := e.repetitionRPCs(); sent < burstTotal {
			reason := e.brk.tripped()
			if reason == "" {
				reason = "repetition stopped after a failure"
			}
			skipped = fmt.Sprintf("incomplete: %d of the %d <burst_total> RPCs were issued (%s)", sent, burstTotal, reason)
			t.Logf("Steps 2 to 4 %s", skipped)
		}
	}
	ictx, cancel := context.WithTimeout(ctx, invariantBudget)
	defer cancel()
	steps := []struct {
		name string
		fn   func(context.Context, *testing.T, *testEnv)
	}{
		{"Step 5", verifyNoRestartNoChange},
		{"Step 6", verifyLiveness},
		{"Step 7", verifyNonMutation},
		{"Step 8", verifyLedger},
	}
	for i, st := range steps {
		st.fn(ictx, t, e)
		if ictx.Err() != nil {
			var done, pending, notDone []string
			for _, prev := range steps[:i] {
				if prev.name == "Step 7" && e.runningVer == "" {
					// verifyNonMutation returned early: Step 7 did not run.
					notDone = append(notDone, "Step 7 (Setup Step 7 snapshots not recorded)")
					continue
				}
				done = append(done, prev.name)
			}
			for _, rest := range steps[i+1:] {
				pending = append(pending, rest.name)
			}
			t.Errorf("gNOI-5.5.3: <invariant_budget> %v expired during %s; not completed: %s and %v", invariantBudget, st.name, st.name, pending)
			// The summary is always logged, also when the budget expired.
			notDone = append(notDone, st.name+" (<invariant_budget> expired)")
			for _, p := range pending {
				notDone = append(notDone, p+" (<invariant_budget> expired)")
			}
			logRepetitionSummary(t, skipped, done, notDone)
			return
		}
	}
	reportRepetitionOutcome(t, e, skipped)
}

// logRepetitionSummary logs which gNOI-5.5.3 steps ran and which did not.
// done lists the completed Steps 5 to 8 and notDone the others, each with its
// reason. It returns both full lists, including Steps 2 to 4.
func logRepetitionSummary(t *testing.T, skipped string, done, notDone []string) (ran, notRun []string) {
	if skipped != "" {
		notRun = append(notRun, fmt.Sprintf("Steps 2 to 4 (%s)", skipped))
	} else {
		ran = append(ran, "Steps 2 to 4")
	}
	ran = append(ran, done...)
	notRun = append(notRun, notDone...)
	t.Logf("gNOI-5.5.3 summary: ran %s; not run: %v", strings.Join(ran, ", "), notRun)
	return ran, notRun
}

// reportRepetitionOutcome logs which gNOI-5.5.3 steps ran. When Steps 2 to 4
// were skipped, the session check did not run, or a <config_subtrees> path
// could not be compared, and no check failed, it reports the subtest as
// skipped with the reasons, because part of it was not verified; a failure in
// Steps 5 to 8 still fails the subtest (a failed test is never turned into a
// skip).
func reportRepetitionOutcome(t *testing.T, e *testEnv, skipped string) {
	done := []string{"Step 5", "Step 6", "Step 8"}
	var notDone []string
	if e.runningVer == "" {
		notDone = append(notDone, "Step 7 (Setup Step 7 snapshots not recorded)")
	} else {
		done = []string{"Step 5", "Step 6", "Step 7", "Step 8"}
	}
	if len(e.configNotCompared) > 0 {
		notDone = append(notDone, fmt.Sprintf("Step 5 configuration comparison of %v (read denied)", e.configNotCompared))
	}
	if r := e.sessionUnverified(); r != "" {
		notDone = append(notDone, "Step 8 "+r)
	}
	ran, notRun := logRepetitionSummary(t, skipped, done, notDone)
	if (skipped != "" || len(notDone) > 0) && !t.Failed() {
		t.Skipf("gNOI-5.5.3: the checks that ran (%s) held, but the subtest is not reported as passed; not run: %s",
			strings.Join(ran, ", "), strings.Join(notRun, "; "))
	}
}

// sequentialRepetition implements gNOI-5.5.3 Step 2. It returns true when all
// passes were clean.
func sequentialRepetition(ctx context.Context, t *testing.T, e *testEnv) bool {
	t.Log("gNOI-5.5.3 Step 2 - Sequential repetition")
	control := positiveControls(e)[0]
	for pass := 1; pass <= repeatFactor; pass++ {
		pre := e.orc.snapshot()
		failsBefore := e.led.failureCount()
		complete := true
		for _, p := range errorPathProbes(e) {
			p.id = fmt.Sprintf("pass %d %s", pass, p.id)
			if !runProbe(ctx, t, e, p, runMode{}) {
				complete = false
				break
			}
			e.noteRepetitionRPC()
		}
		if complete {
			control.id = fmt.Sprintf("pass %d control", pass)
			controlFails := e.led.failureCount()
			runProbe(ctx, t, e, control, runMode{})
			if e.led.failureCount() != controlFails {
				e.brk.trip("circuit breaker tripped: positive control System.Time did not return OK")
			}
		}
		// The oracle also runs for a partial pass, so its leaks are recorded.
		r := e.orc.evaluate(ctx, pre, e.lastCloseTime())
		reportLeaks(t, e, fmt.Sprintf("gNOI-5.5.3 pass %d", pass), r)
		e.led.recordLeaks(r)
		if !complete {
			return false
		}
		if repetitionFailed(e.led.failureCount() != failsBefore, r) {
			t.Errorf("gNOI-5.5.3 pass %d: repetition failure; remaining passes and the burst are skipped", pass)
			return false
		}
	}
	return true
}

// repetitionFailed reports whether a gNOI-5.5.3 Step 2 pass failed: a probe
// failed, a leak was found, or the oracle gave no verdict (for example, its
// subscription stopped), so the remaining passes and the burst are skipped.
func repetitionFailed(failuresChanged bool, r leakResult) bool {
	return failuresChanged || r.err != nil || len(r.sessions)+len(r.connections) > 0
}

// finalSetError returns the gNOI-5.5.3 Step 8 failure for the final
// comparison with the Setup Step 4 baseline, or nil when it passed. A result
// without a verdict is a failure, never "clean".
func finalSetError(final leakResult) error {
	if final.err != nil {
		return fmt.Errorf("final session and connection sets not verified: %v", final.err)
	}
	if len(final.sessions)+len(final.connections) > 0 {
		return fmt.Errorf("entries absent from the Setup Step 4 baseline remain: sessions %v, connections %v", final.sessions, final.connections)
	}
	return nil
}

// concurrentBurst implements gNOI-5.5.3 Steps 3 and 4: 4 gRPC channels open
// at the same time, and each runs the 8 unary probes in order on its channel.
//
// Concurrency: the burst goroutines share only mutex-guarded state (e.brk,
// e.led, e.mu for noteClose and recordBERT, the sentinel and oracle mutexes
// read by checkLiveness). Everything else they read (e.dut, e.scratchDir,
// e.containerzOK, e.gnoiServer, e.sent, e.orc) is written during setup,
// before the goroutines start, and is not written again until wg.Wait
// returns. t.Errorf and t.Logf are safe for concurrent use, and every
// goroutine ends before this function (and the subtest) returns. The oracle
// is evaluated only after wg.Wait, on this goroutine.
func concurrentBurst(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 3 - Concurrent burst")
	pre := e.orc.snapshot()
	var wg sync.WaitGroup
	for ch := 1; ch <= burstChannels; ch++ {
		wg.Add(1)
		go func(ch int) {
			defer wg.Done()
			burstChannel(ctx, t, e, ch)
		}(ch)
	}
	wg.Wait()
	t.Log("gNOI-5.5.3 Step 4 - Oracle for the burst")
	r := e.orc.evaluate(ctx, pre, e.lastCloseTime())
	reportLeaks(t, e, "gNOI-5.5.3 burst", r)
	e.led.recordLeaks(r)
}

// burstChannel runs the burst probes in order on one dedicated channel. A
// probe it does not issue because probing stopped counts as skipped.
func burstChannel(ctx context.Context, t *testing.T, e *testEnv, ch int) {
	probes := burstProbes(e)
	checkLiveness(e)
	if reason := e.brk.tripped(); reason != "" {
		t.Logf("burst channel %d skipped: %s", ch, reason)
		e.noteSkipped(len(probes))
		return
	}
	dctx, dcancel := context.WithTimeout(ctx, rpcTimeout)
	pc, err := dialProbe(dctx, e)
	if err != nil {
		// As in withProbe: a dial that does not end within <rpc_timeout>
		// counts toward <unresponsive_limit>.
		if newOutcome(dctx, err).timedOut {
			e.brk.addUnresponsive()
		}
		dcancel()
		// A burst channel that cannot be opened is a failed burst entry.
		e.led.record("", true, leakResult{})
		t.Errorf("burst channel %d: repetition failure: dialing failed: %v", ch, err)
		return
	}
	dcancel()
	defer func() {
		pc.conn.Close()
		e.noteClose(time.Now())
	}()
	for i, p := range probes {
		checkLiveness(e)
		if reason := e.brk.tripped(); reason != "" {
			t.Logf("burst channel %d %s skipped: %s", ch, p.id, reason)
			e.noteSkipped(len(probes) - i)
			return
		}
		rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
		o := p.run(rctx, pc)
		e.noteRepetitionRPC()
		if rctx.Err() == context.DeadlineExceeded {
			o.timedOut, o.code = true, codes.DeadlineExceeded
		}
		cancel()
		if o.timedOut {
			// As in withProbe: every gNOI RPC that does not end within
			// <rpc_timeout> counts toward <unresponsive_limit>.
			e.brk.addUnresponsive()
		}
		ok, reason := judge(e, p, o)
		if o.code == codes.OK && o.perPort > 0 && strings.HasSuffix(p.rpc, "/StartBERT") {
			bertSafetyStop(ctx, t, e, p.id, o)
		}
		e.led.record(p.rpc, !ok, leakResult{})
		if !ok {
			t.Errorf("burst channel %d %s (%s): repetition failure: %s", ch, p.id, p.rpc, reason)
		}
	}
}

// verifyNoRestartNoChange implements gNOI-5.5.3 Step 5.
func verifyNoRestartNoChange(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 5 - Verify no reboot, no management server restart, and no configuration change")
	if bt, err := readState(ctx, e, gnmi.OC().System().BootTime().State()); err != nil || bt != e.bootTime {
		t.Errorf("gNOI-5.5.3 Step 5: boot-time got %d (%v), want %d", bt, err, e.bootTime)
	}
	if hn, err := readState(ctx, e, gnmi.OC().System().Hostname().State()); err != nil || hn != e.hostname {
		t.Errorf("gNOI-5.5.3 Step 5: hostname got %q (%v), want %q", hn, err, e.hostname)
	}
	if ok, why := e.sent.healthy(); !ok {
		t.Errorf("gNOI-5.5.3 Step 5: management server restarted: sentinel %s", why)
	}
	e.sent.close()
	cur, err := snapshotConfig(ctx, longLivedGet(t, e.dut))
	if err != nil {
		t.Errorf("gNOI-5.5.3 Step 5: configuration read failed: %v", err)
	} else {
		d, notCompared := diffConfig(e.configSnap, cur)
		e.configNotCompared = notCompared
		for _, p := range notCompared {
			t.Logf("gNOI-5.5.3 Step 5: configuration comparison NOT RUN for %s: the read was denied (PERMISSION_DENIED)", p)
		}
		if len(d) > 0 {
			t.Errorf("gNOI-5.5.3 Step 5: configuration changed (sensitive values redacted):\n%s", strings.Join(d, "\n"))
		}
	}
	t.Log("gNOI-5.5.3 Step 5: optional process start-time check skipped: OpenConfig does not link <gnoi_server> to a process")
}

// verifyLiveness implements gNOI-5.5.3 Step 6.
func verifyLiveness(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 6 - Verify management plane liveness")
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		_, err := pc.c.System().Time(ctx, &spb.TimeRequest{})
		return newOutcome(ctx, err)
	})
	if o.code != codes.OK {
		t.Errorf("gNOI-5.5.3 Step 6: System.Time got %v, want OK", o.code)
	}
	now, err := readState(ctx, e, gnmi.OC().System().CurrentDatetime().State())
	before, perr1 := time.Parse(time.RFC3339, e.datetime)
	after, perr2 := time.Parse(time.RFC3339, now)
	if err != nil || perr1 != nil || perr2 != nil || !after.After(before) {
		t.Errorf("gNOI-5.5.3 Step 6: current-datetime got %q (read error %v; parse errors: baseline %v, current %v), want later than %q", now, err, perr1, perr2, e.datetime)
	}
}

// verifyNonMutation implements gNOI-5.5.3 Step 7.
func verifyNonMutation(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 7 - Verify non-mutation snapshots")
	if e.runningVer == "" {
		t.Log("gNOI-5.5.3 Step 7: Setup Step 7 snapshots were not recorded; non-mutation checks NOT RUN")
		return
	}
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		resp, err := pc.c.OS().Verify(ctx, &ospb.VerifyRequest{})
		if err == nil && (resp.GetVersion() != e.runningVer || !proto.Equal(resp.GetVerifyStandby(), e.standbySnap)) {
			t.Errorf("gNOI-5.5.3 Step 7: OS.Verify got version %q, want %q (standby unchanged: %v)",
				resp.GetVersion(), e.runningVer, proto.Equal(resp.GetVerifyStandby(), e.standbySnap))
		}
		return newOutcome(ctx, err)
	})
	if o.code != codes.OK {
		t.Errorf("gNOI-5.5.3 Step 7: OS.Verify got %v, want OK", o.code)
	}
	e.mu.Lock()
	repeated := e.repetitionRan
	e.mu.Unlock()
	if repeated {
		// Forced: Steps 5 to 8 always run, even after probing stopped.
		ok := runInstallLockCheck(ctx, t, e, runMode{force: true}, "gNOI-5.5.3 Step 7 - Install lock release check")
		e.mu.Lock()
		e.step7LockOK = ok
		e.mu.Unlock()
	}
	checkBootConfigUnchanged(ctx, t, e, "gNOI-5.5.3 Step 7")
	verifySetSnapshots(ctx, t, e)
	verifyScratchClean(ctx, t, e)
	checkStaging(ctx, t, e, "gNOI-5.5.3 Step 7 (optional)")
}

func verifySetSnapshots(ctx context.Context, t *testing.T, e *testEnv) {
	checks := []struct {
		name string
		want map[string]bool
		get  func(context.Context, *probeConn) (map[string]bool, outcome)
	}{
		{"ListImage", e.images, listImages},
		{"ListContainer", e.containers, listContainers},
		{"GetCertificates", e.certs, certIDs},
	}
	for _, c := range checks {
		if c.want == nil {
			continue
		}
		var got map[string]bool
		o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
			var o outcome
			got, o = c.get(ctx, pc)
			return o
		})
		if o.code != codes.OK || !equalSets(got, c.want) {
			t.Errorf("gNOI-5.5.3 Step 7: %s set got %v (%v), want %v", c.name, got, o.code, c.want)
		}
	}
}

func verifyScratchClean(ctx context.Context, t *testing.T, e *testEnv) {
	cf := filePath(e.scratchDir, cancelFile)
	var resp *fpb.StatResponse
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		resp, o = statPath(ctx, pc, e.scratchDir)
		return o
	})
	if o.code != codes.OK {
		t.Errorf("gNOI-5.5.3 Step 7: File.Stat(%s) failed: %v; <cancel_file> absence not verified", e.scratchDir, o.err)
		return
	}
	if listedIn(resp, cancelFile) {
		t.Errorf("gNOI-5.5.3 Step 7: <cancel_file> %s exists (listed by File.Stat(%s))", cf, e.scratchDir)
	}
	if e.scratchFiles == nil {
		t.Logf("gNOI-5.5.3 Step 7: gnoi_conformance_* check NOT RUN: the Setup Step 7 snapshot of %s was not recorded", e.scratchDir)
		return
	}
	for name := range scratchEntries(resp) {
		if !e.scratchFiles[name] {
			t.Errorf("gNOI-5.5.3 Step 7: new entry %s exists in %s", name, e.scratchDir)
		}
	}
}

// verifyLedger implements gNOI-5.5.3 Step 8.
func verifyLedger(ctx context.Context, t *testing.T, e *testEnv) {
	t.Log("gNOI-5.5.3 Step 8 - Verify the cumulative ledger and final state")
	e.led.mu.Lock()
	sess, conns, probes := e.led.leakSessions, e.led.leakConns, e.led.probes
	auxCalls, auxFailures := e.led.auxCalls, e.led.auxFailures
	e.led.mu.Unlock()
	if len(sess)+len(conns) > 0 {
		t.Errorf("gNOI-5.5.3 Step 8: session leak: ledger records %d leaked sessions %v and %d leaked connections %v across %d probes",
			len(sess), sess, len(conns), conns, probes)
	}
	if !e.oracleOn() {
		t.Log("gNOI-5.5.3 Step 8: final session and connection sets NOT RUN: the oracle was not started")
		return
	}
	if err := e.orc.streamErr(); err != nil {
		t.Errorf("gNOI-5.5.3 Step 8: the oracle subscription ended (%v); leak checks after that point are invalid", err)
		return
	}
	// Apply the full leak rule (settle and 2 snapshots), so channels closed by
	// Steps 6 and 7 are not mistaken for leaks.
	final := e.orc.evaluate(ctx, e.baseSet, e.lastCloseTime())
	if err := finalSetError(final); err != nil {
		t.Errorf("gNOI-5.5.3 Step 8: %v", err)
		return
	}
	if e.orc.sessPath == nil {
		t.Log("gNOI-5.5.3 Step 8: session-table checks NOT RUN for this platform (no session source); not reported as passed")
	}
	if !e.orc.connChecks {
		t.Log("gNOI-5.5.3 Step 8: connection-table checks NOT RUN for this platform (list not populated)")
	}
	t.Logf("gNOI-5.5.3 Step 8: ledger %d probes, %d failures, %d leaked sessions, %d leaked connections; %d auxiliary calls (%d unexpected results)",
		probes, e.led.failureCount(), len(sess), len(conns), auxCalls, auxFailures)
}

// ---------------------------------------------------------------------------
// Cleanup (README `Cleanup`).
// ---------------------------------------------------------------------------

func cleanup(t *testing.T, e *testEnv) {
	ctx, cancel := context.WithTimeout(context.Background(), cleanupBudget)
	defer cancel()
	steps := []struct {
		name string
		fn   func(context.Context, *testing.T, *testEnv)
		// always marks a step that needs no RPC and runs even after
		// <cleanup_budget> expired, so subscriptions and channels are
		// always closed.
		always bool
	}{
		{"1 StopBERT", cleanupBERT, false},
		{"2 boot configuration", cleanupBootConfig, false},
		{"3 test files", cleanupFiles, false},
		{"4 install lock", cleanupInstallLock, false},
		{"5 configuration", cleanupConfig, false},
		{"6 close subscriptions", cleanupClose, true},
		{"7 health", cleanupHealth, false},
	}
	for _, s := range steps {
		if ctx.Err() != nil && !s.always {
			t.Errorf("Cleanup step %s not completed: <cleanup_budget> %v expired", s.name, cleanupBudget)
			continue
		}
		s.fn(ctx, t, e)
	}
}

func cleanupBERT(ctx context.Context, t *testing.T, e *testEnv) {
	e.mu.Lock()
	reqs := append([]*dpb.StopBERTRequest(nil), e.bertStops...)
	e.mu.Unlock()
	for _, req := range reqs {
		o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
			_, err := pc.c.Diag().StopBERT(ctx, req)
			return newOutcome(ctx, err)
		})
		if o.code == codes.OK || o.code == codes.NotFound {
			t.Logf("Cleanup step 1: StopBERT(%q, %d ports) returned %v", req.GetBertOperationId(), len(req.GetPerPortRequests()), o.code)
			continue
		}
		t.Errorf("Cleanup step 1: StopBERT(%q, %d ports) returned %v; a BERT may still be running", req.GetBertOperationId(), len(req.GetPerPortRequests()), o.code)
	}
}

func cleanupBootConfig(ctx context.Context, t *testing.T, e *testEnv) {
	if !e.bootRecorded {
		return
	}
	var cur []byte
	o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		var o outcome
		cur, o = getBootConfig(ctx, pc)
		return o
	})
	if o.code != codes.OK {
		// Without a successful read the current state is unknown, so the DUT
		// is never mutated with SetBootConfig.
		t.Errorf("Cleanup step 2: GetBootConfig failed (%v: %v); boot configuration not verified and not restored", o.code, o.err)
		return
	}
	if bootConfigEqual(cur, e.bootSnap) {
		return
	}
	cleaned, err := stripDynamicConfig(e.bootSnap)
	if err != nil {
		t.Errorf("Cleanup step 2: parsing <bootconfig_snapshot> failed: %v", err)
		return
	}
	o, _ = withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
		if _, err := pc.invokeBootConfig(ctx, bootConfigSetMethod, appendBytesField(nil, fieldSetBootConfigReqBootConfig, cleaned)); err != nil {
			return newOutcome(ctx, err)
		}
		var o outcome
		cur, o = getBootConfig(ctx, pc)
		return o
	})
	restored := o.code == codes.OK && (bootConfigEqual(cur, e.bootSnap) || bootConfigEqual(cur, cleaned))
	t.Errorf("Cleanup step 2: boot configuration differed from <bootconfig_snapshot>; restored with SetBootConfig: %v (%v)", restored, o.code)
}

func cleanupFiles(ctx context.Context, t *testing.T, e *testEnv) {
	if e.scratchDir == "" {
		return
	}
	for _, name := range []string{cancelFile, probeFile} {
		p := filePath(e.scratchDir, name)
		var st outcome
		absent := false
		o, _ := withProbe(ctx, t, e, func(ctx context.Context, pc *probeConn) outcome {
			o := removePath(ctx, pc, p)
			if o.code != codes.OK && o.code != codes.NotFound {
				// DUTs report a missing file with different statuses; the
				// file absence rule decides whether a file remains.
				absent, st = checkAbsent(ctx, pc, e.scratchDir, name)
			}
			return o
		})
		if o.code == codes.OK || o.code == codes.NotFound {
			continue
		}
		if absent {
			t.Logf("Cleanup step 3: File.Remove(%s) returned %v; File.Stat(%s) confirms the file is absent", p, o.code, e.scratchDir)
			continue
		}
		t.Errorf("Cleanup step 3: File.Remove(%s) returned %v and File.Stat(%s) returned %v or still lists it; the file may remain on the DUT", p, o.code, e.scratchDir, st.code)
	}
}

func cleanupInstallLock(ctx context.Context, t *testing.T, e *testEnv) {
	e.mu.Lock()
	// Repeat when a check failed or did not run, including the gNOI-5.5.3
	// Step 7 check after the repetition steps (for example, when
	// <invariant_budget> expired before Step 7).
	needed := e.installProbed && (e.lockFailed || !e.lockCheckOK || (e.repetitionRan && !e.step7LockOK))
	e.mu.Unlock()
	if !needed || e.runningVer == "" {
		return
	}
	p := installLockProbe(e)
	o, _ := withProbe(ctx, t, e, p.run)
	if ok, why := p.verdict(o, e); !ok {
		t.Errorf("Cleanup step 4: install lock release check repeated and did not pass (install lock still held or no conclusive answer): %s", why)
		return
	}
	t.Log("Cleanup step 4: install lock release check repeated: released")
}

func cleanupConfig(ctx context.Context, t *testing.T, e *testEnv) {
	if e.configSnap == nil {
		return
	}
	// Cleanup uses a fresh gNMI channel, not the test's long-lived client.
	conn, err := dialGNMIBounded(ctx, t, e)
	if err != nil {
		t.Errorf("Cleanup step 5: dialing a fresh gNMI channel failed: %v", err)
		return
	}
	defer conn.Close()
	c := gpb.NewGNMIClient(conn)
	cur, err := snapshotConfig(ctx, func(ctx context.Context, req *gpb.GetRequest) (*gpb.GetResponse, error) { return c.Get(ctx, req) })
	if err != nil {
		t.Errorf("Cleanup step 5: configuration read failed: %v", err)
		return
	}
	d, notCompared := diffConfig(e.configSnap, cur)
	for _, p := range notCompared {
		t.Logf("Cleanup step 5: configuration comparison NOT RUN for %s: the read was denied (PERMISSION_DENIED)", p)
	}
	if len(d) > 0 {
		t.Errorf("Cleanup step 5: configuration differs from <config_snapshot>; not reverted (the test pushes no configuration), review these paths (sensitive values redacted):\n%s", strings.Join(d, "\n"))
	}
}

// dialGNMIBounded dials a fresh gNMI channel within <gnmi_timeout>, so an
// unreachable DUT in one Cleanup step cannot use up <cleanup_budget> needed by
// the later steps. The dial deadline does not limit the returned channel.
func dialGNMIBounded(ctx context.Context, t *testing.T, e *testEnv) (*grpc.ClientConn, error) {
	dctx, cancel := context.WithTimeout(ctx, gnmiTimeout)
	defer cancel()
	return e.gnmiDialer.Dial(dctx)
}

func cleanupClose(_ context.Context, _ *testing.T, e *testEnv) {
	if e.sent != nil {
		e.sent.close()
	}
	if e.orc != nil {
		e.orc.close()
	}
}

// cleanupHealth confirms over a fresh gNMI channel that the DUT still serves
// current-datetime and has not rebooted.
func cleanupHealth(ctx context.Context, t *testing.T, e *testEnv) {
	conn, err := dialGNMIBounded(ctx, t, e)
	if err != nil {
		t.Errorf("Cleanup step 7: dialing a fresh gNMI channel failed: %v", err)
		return
	}
	defer conn.Close()
	yc, err := ygnmi.NewClient(gpb.NewGNMIClient(conn))
	if err != nil {
		t.Errorf("Cleanup step 7: creating a gNMI client failed: %v", err)
		return
	}
	// Each gNMI Get has its own <gnmi_timeout> deadline.
	dctx, dcancel := context.WithTimeout(ctx, gnmiTimeout)
	_, err = ygnmi.Get(dctx, yc, gnmi.OC().System().CurrentDatetime().State())
	dcancel()
	if err != nil {
		t.Errorf("Cleanup step 7: /system/state/current-datetime not served: %v", err)
	}
	bctx, bcancel := context.WithTimeout(ctx, gnmiTimeout)
	bt, err := ygnmi.Get(bctx, yc, gnmi.OC().System().BootTime().State())
	bcancel()
	if err != nil || (e.bootTime != 0 && bt != e.bootTime) {
		t.Errorf("Cleanup step 7: boot-time got %d (%v), want %d", bt, err, e.bootTime)
	}
}

// ---------------------------------------------------------------------------
// Test entry point.
// ---------------------------------------------------------------------------

func TestGNOINegativeRPCSessionHygiene(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	yc, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t))
	if err != nil {
		t.Fatalf("creating the long-lived gNMI client failed: %v", err)
	}
	e := &testEnv{
		dut: dut,
		yc:  yc,
		// The dialers are resolved here, on the test goroutine, because
		// introspect.DUTDialer calls t.Fatalf on failure and must never run
		// in the burst goroutines.
		gnoiDialer: introspect.DUTDialer(t, dut, introspect.GNOI),
		gnmiDialer: introspect.DUTDialer(t, dut, introspect.GNMI),
		led:        &ledger{calls: map[string]int{}},
		brk:        &breaker{start: time.Now()},
	}
	ctx := context.Background()
	setupEnvironment(ctx, t, e)

	t.Run("gNOI-5.5.1 Positive Controls and Unary Error-Path Session Hygiene", func(t *testing.T) {
		testUnaryErrorPaths(ctx, t, e)
	})
	t.Run("gNOI-5.5.2 Streaming RPC Error-Path Handling and Session Hygiene", func(t *testing.T) {
		testStreamingErrorPaths(ctx, t, e)
	})
	t.Run("gNOI-5.5.3 Bounded Repetition, Post-Test DUT Invariants, and Cumulative Ledger", func(t *testing.T) {
		testRepetitionAndInvariants(ctx, t, e)
	})
}
