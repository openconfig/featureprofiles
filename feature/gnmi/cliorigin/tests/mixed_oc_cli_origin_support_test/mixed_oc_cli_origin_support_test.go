// Copyright 2022 Google LLC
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

// Package mixed_oc_cli_origin_support_test implements gNMI-1.12: Mixed
// OpenConfig/CLI Origin.
package mixed_oc_cli_origin_support_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/schemaless"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// Shared timeouts (README: RPC, Error, and Timing Conventions).
	rpcTimeout       = 30 * time.Second
	subscribeTimeout = 60 * time.Second

	// gNMI-1.12.1 QoS objects.
	qosQueueName           = "TEST"
	qosForwardingGroupName = "target-group-TEST"
	qosQueueID             = uint8(0)

	// gNMI-1.12.2-1.12.4 shared addressing (RFC 5737 / RFC 3849).
	lo1IPv4       = "203.0.113.1"
	lo1IPv4Len    = uint8(32)
	lo1IPv6       = "2001:db8:ff::1"
	lo1IPv6Len    = uint8(128)
	canaryIPv4    = "198.51.100.1"
	canaryIPv4Len = uint8(32)

	// Test-scoped unattached ACL names.
	aclV4Name         = "GNMI-TEST-LOOPBACK-V4"
	aclV6Name         = "GNMI-TEST-LOOPBACK-V6"
	aclRollbackV4Name = "GNMI-TEST-ROLLBACK-V4"

	// Temporary L3VRF used on single-loopback-per-RI platforms so Loopback1's
	// dedicated subinterface is not placed in the default routing instance.
	testVRFName = "GNMI-TEST-VRF"

	// gNMI-1.12.4 Case A alternate OC commit-fault objects (single-loopback-per-RI
	// platforms; violates the output-queue leafref to /qos/queues/queue/config/name).
	altCaseAFGName           = "GNMI-TEST-ROLLBACK-FG"
	altCaseAMissingQueueName = "GNMI-TEST-NO-SUCH-QUEUE"

	// Wide, disjoint ACL comment/fault sequence blocks (all <= 65535 so values
	// also fit uint16 ACL sequence limits; README: Sequence blocks).
	seqRepeatValidBase = uint32(1000)
	seqRepeatCLIBase   = uint32(10000)
	seqRollbackABase   = uint32(20000)
	seqRollbackBBase   = uint32(30000)
	seqRecoveryMixed   = uint32(50000)
	seqRecoveryCLI     = uint32(50001)
	seqInvalidACL      = uint32(60000)

	maxValidIterations    = 8999
	maxRollbackIterations = 9999
)

var (
	// Configurable iteration counts (README: Execution Constraints).
	validIterations    = flag.Int("valid_iterations", 15, "Number of repeated valid mixed-origin SetRequest iterations in gNMI-1.12.3 (1..8999).")
	rollbackIterations = flag.Int("rollback_iterations", 10, "Number of failing mixed-origin rollback iterations per case in gNMI-1.12.4 (1..9999).")

	baseV4Rules = []ACLRule{
		{Seq: 10, SrcPrefix: "192.0.2.0/24", DstIP: lo1IPv4, DstPrefixLen: lo1IPv4Len},
		{Seq: 20, SrcPrefix: "198.51.100.0/24", DstIP: lo1IPv4, DstPrefixLen: lo1IPv4Len},
	}
	baseV6Rules = []ACLRule{
		{Seq: 10, SrcPrefix: "2001:db8:1::/64", DstIP: lo1IPv6, DstPrefixLen: lo1IPv6Len, IsIPv6: true},
		{Seq: 20, SrcPrefix: "2001:db8:2::/64", DstIP: lo1IPv6, DstPrefixLen: lo1IPv6Len, IsIPv6: true},
	}
	rollbackV4Rules = []ACLRule{
		{Seq: 10, SrcPrefix: "192.0.2.0/24", DstIP: lo1IPv4, DstPrefixLen: lo1IPv4Len},
	}

	// Accepted rejection codes in gNMI-1.12.4 Cases A and B. UNKNOWN is always
	// rejected; INTERNAL is accepted only when
	// deviations.GNMISetMixedOriginInternalError(dut) is enabled and the error
	// message carries the platform's structured config-rejection marker without
	// disconnect or parser-unavailable indicators.
	rollbackAllowedCodes = []codes.Code{
		codes.InvalidArgument,
		codes.FailedPrecondition,
		codes.Aborted,
	}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// loopbackTarget models logical Loopback1/Loopback2 across both multi-loopback
// and single-loopback platforms (README: Platform Deviations and Compatibility).
type loopbackTarget struct {
	name           string
	subif          uint32
	singleLoopback bool
}

func resolveLoopbackTarget(t *testing.T, dut *ondatra.DUTDevice, profile CLIOriginProfile, idx int) loopbackTarget {
	t.Helper()
	if idx <= 0 {
		t.Fatalf("Refusing to allocate loopback index %d; must be > 0 to protect baseline Loopback0", idx)
	}
	baseLo0 := netutil.LoopbackInterface(t, dut, 0)
	if profile.SingleLoopback {
		return loopbackTarget{
			name:           baseLo0,
			subif:          uint32(idx),
			singleLoopback: true,
		}
	}
	name := netutil.LoopbackInterface(t, dut, idx)
	if name == baseLo0 {
		t.Fatalf("Refusing to target %q for index %d: matches baseline Loopback0 (%q)", name, idx, baseLo0)
	}
	return loopbackTarget{
		name:           name,
		subif:          0,
		singleLoopback: false,
	}
}

func (l loopbackTarget) ocPath() *gpb.Path {
	elems := []*gpb.PathElem{
		{Name: "interfaces"},
		{Name: "interface", Key: map[string]string{"name": l.name}},
	}
	if l.singleLoopback {
		elems = append(elems,
			&gpb.PathElem{Name: "subinterfaces"},
			&gpb.PathElem{Name: "subinterface", Key: map[string]string{"index": strconv.FormatUint(uint64(l.subif), 10)}},
		)
	}
	return &gpb.Path{
		Origin: OpenConfigOrigin,
		Elem:   elems,
	}
}

func (l loopbackTarget) label() string {
	return fmt.Sprintf("%s.%d", l.name, l.subif)
}

// --- gNMI-1.12.1: QoS Mixed-Origin Replace (Existing) ---

func TestQoSDependentCLIFullReplace(t *testing.T) {
	// gNMI-1.12.1: Root-level replace variant remains skipped (TODO).
	t.Skip("gNMI-1.12.1: root-level replace is currently skipped (TODO).")
	dut := ondatra.DUT(t, "dut")
	runQoSMixedOriginTest(t, dut, false)
}

func TestQoSDependentCLISubtreeReplace(t *testing.T) {
	// gNMI-1.12.1: Active /qos subtree replace variant. Runs independently from
	// gNMI-1.12.2-1.12.4 so skipping one never skips the other.
	dut := ondatra.DUT(t, "dut")
	runQoSMixedOriginTest(t, dut, true)
}

func runQoSMixedOriginTest(t *testing.T, dut *ondatra.DUTDevice, subTreeReplace bool) {
	ctx := t.Context()
	profile := LookupCLIOriginProfile(dut)
	if profile.QoSHandler == nil {
		t.Skipf("gNMI-1.12.1 skipped: platform %v has no CLI/native-model QoS queue-naming handler", profile.Vendor)
	}

	rawGNMI, yc, err := DialBoundedGNMIClient(ctx, dut, rpcTimeout)
	if err != nil {
		t.Fatalf("gNMI-1.12.1 Pre-flight: failed to dial bounded gNMI client: %v", err)
	}

	// Pre-flight Step 3: run baseline Check A before mutating /qos.
	t.Log("gNMI-1.12.1 Pre-flight Step 3: running baseline Check A (CLI Health Probe)")
	if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, true, profile.QoSHandler.NativeModelOnly); err != nil {
		t.Fatalf("gNMI-1.12.1 Pre-flight Step 3: baseline Check A failed: %v", err)
	}

	qosPath := gnmi.OC().Qos()

	// Pre-flight Step 3: snapshot baseline /qos config subtree and CLI queue names.
	t.Log("gNMI-1.12.1 Pre-flight Step 3: reading baseline /qos config subtree and non-OC queue names")
	if profile.QoSHandler.SnapshotNonOC != nil {
		if err := profile.QoSHandler.SnapshotNonOC(ctx, t, dut, rawGNMI, profile, rpcTimeout); err != nil {
			t.Fatalf("gNMI-1.12.1 Pre-flight Step 3: failed to snapshot baseline non-OC QoS config: %v", err)
		}
	}
	baselineVal, err := LookupBounded(ctx, yc, qosPath.Config(), profile, rpcTimeout)
	if err != nil {
		t.Fatalf("gNMI-1.12.1 Pre-flight Step 3: failed to read baseline /qos config: %v", err)
	}
	baselineQoS, baselinePresent := baselineVal.Val()
	var baselineCopy *oc.Qos
	if baselinePresent && baselineQoS != nil {
		copied, err := ygot.DeepCopy(baselineQoS)
		if err != nil {
			t.Fatalf("gNMI-1.12.1 Pre-flight Step 3: failed to deep-copy baseline /qos: %v", err)
		}
		baselineCopy = copied.(*oc.Qos)
		delete(baselineCopy.ForwardingGroup, qosForwardingGroupName)
		delete(baselineCopy.Queue, qosQueueName)
	}
	t.Logf("gNMI-1.12.1 Pre-flight Step 3: baseline /qos present=%v", baselinePresent)

	qosDirty := false
	finalCheckARun := false
	restoreQoS := func(tb testing.TB, cleanupCtx context.Context, cRaw gpb.GNMIClient, cYC *ygnmi.Client) {
		tb.Helper()
		tb.Log("gNMI-1.12.1 Step 7 (Cleanup): restoring /qos and non-OC queue names")
		if err := DeleteBounded(cleanupCtx, cYC, qosPath.ForwardingGroup(qosForwardingGroupName).Config(), rpcTimeout); err != nil {
			tb.Errorf("gNMI-1.12.1 cleanup: failed to delete forwarding group %q: %v", qosForwardingGroupName, err)
		}
		if err := DeleteBounded(cleanupCtx, cYC, qosPath.Queue(qosQueueName).Config(), rpcTimeout); err != nil {
			tb.Errorf("gNMI-1.12.1 cleanup: failed to delete queue %q: %v", qosQueueName, err)
		}
		if err := profile.QoSHandler.CleanupNonOC(cleanupCtx, cRaw, qosForwardingGroupName, qosQueueName, rpcTimeout); err != nil {
			tb.Errorf("gNMI-1.12.1 cleanup: failed to reset non-OC QoS config: %v", err)
		}
		if baselinePresent && baselineCopy != nil {
			if err := ReplaceBounded(cleanupCtx, cYC, qosPath.Config(), baselineCopy, rpcTimeout); err != nil {
				tb.Errorf("gNMI-1.12.1 cleanup: failed to restore baseline /qos config: %v", err)
			}
		}
		qosDirty = false
	}
	runFinalCheckA := func(tb testing.TB, cleanupCtx context.Context, cRaw gpb.GNMIClient) {
		tb.Helper()
		if finalCheckARun {
			return
		}
		finalCheckARun = true
		if err := CheckCLIHealth(cleanupCtx, tb, dut, cRaw, profile, rpcTimeout, true, profile.QoSHandler.NativeModelOnly); err != nil {
			tb.Errorf("gNMI-1.12.1 Cleanup Step 3: final Check A failed: %v", err)
			return
		}
		tb.Log("gNMI-1.12.1 Cleanup Step 3: final Check A passed")
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		cRaw, cYC := rawGNMI, yc
		if cRaw == nil || cYC == nil {
			var dErr error
			cRaw, cYC, dErr = DialBoundedGNMIClient(cleanupCtx, dut, rpcTimeout)
			if dErr != nil {
				t.Errorf("gNMI-1.12.1 Cleanup: failed to dial gNMI: %v", dErr)
			}
		}
		if qosDirty {
			if cRaw == nil {
				t.Errorf("gNMI-1.12.1 Cleanup: skipping /qos restoration because gNMI client is unavailable")
			} else if cYC == nil {
				t.Errorf("gNMI-1.12.1 Cleanup: ygnmi client unavailable; attempting bounded non-OC QoS cleanup only")
				if err := profile.QoSHandler.CleanupNonOC(cleanupCtx, cRaw, qosForwardingGroupName, qosQueueName, rpcTimeout); err != nil {
					t.Errorf("gNMI-1.12.1 cleanup: failed to reset non-OC QoS config: %v", err)
				}
				qosDirty = false
			} else {
				restoreQoS(t, cleanupCtx, cRaw, cYC)
			}
		}
		runFinalCheckA(t, cleanupCtx, cRaw)
	})

	// Step 1: Delete forwarding group before queue (respecting output-queue leafref).
	t.Log("gNMI-1.12.1 Step 1: deleting leftover forwarding group and queue")
	if err := DeleteBounded(ctx, yc, qosPath.ForwardingGroup(qosForwardingGroupName).Config(), rpcTimeout); err != nil {
		t.Fatalf("gNMI-1.12.1 Step 1: failed to delete leftover forwarding group %q: %v", qosForwardingGroupName, err)
	}
	if err := DeleteBounded(ctx, yc, qosPath.Queue(qosQueueName).Config(), rpcTimeout); err != nil {
		t.Fatalf("gNMI-1.12.1 Step 1: failed to delete leftover queue %q: %v", qosQueueName, err)
	}
	if err := awaitQosFGAbsent(ctx, yc, profile, qosForwardingGroupName); err != nil {
		t.Fatalf("gNMI-1.12.1 Step 1: %v", err)
	}
	// Confirm queue absence in config only, matching gNMI-1.12.1 Step 5.
	if qCfg, err := LookupBounded(ctx, yc, qosPath.Queue(qosQueueName).Config(), profile, rpcTimeout); err != nil {
		t.Fatalf("gNMI-1.12.1 Step 1: queue %q config lookup failed: %v", qosQueueName, err)
	} else if qCfg.IsPresent() {
		t.Fatalf("gNMI-1.12.1 Step 1: queue %q config still present after delete", qosQueueName)
	}

	// Step 2: Retrieve currently-running /qos (or root) config subtree.
	t.Log("gNMI-1.12.1 Step 2: retrieving current OpenConfig config")
	var rootCfg *oc.Root
	var qosCfg *oc.Qos
	if subTreeReplace {
		rootCfg = &oc.Root{}
		v, err := LookupBounded(ctx, yc, qosPath.Config(), profile, rpcTimeout)
		if err != nil {
			t.Fatalf("gNMI-1.12.1 Step 2: failed to read /qos config: %v", err)
		}
		if q, ok := v.Val(); ok && q != nil {
			qosCfg = q
			rootCfg.Qos = q
		} else {
			qosCfg = rootCfg.GetOrCreateQos()
		}
	} else {
		v, err := LookupBounded(ctx, yc, gnmi.OC().Config(), profile, rpcTimeout)
		if err != nil {
			t.Fatalf("gNMI-1.12.1 Step 2: failed to read root config: %v", err)
		}
		r, ok := v.Val()
		if !ok || r == nil {
			t.Fatalf("gNMI-1.12.1 Step 2: root config is empty")
		}
		rootCfg = r
		qosCfg = rootCfg.GetOrCreateQos()
	}

	// Step 3: No-op replace of unmodified /qos config subtree.
	t.Log("gNMI-1.12.1 Step 3: validating no-op replace")
	if subTreeReplace {
		if err := ReplaceBounded(ctx, yc, qosPath.Config(), qosCfg, rpcTimeout); err != nil {
			if baselinePresent {
				t.Fatalf("gNMI-1.12.1 Step 3: /qos no-op replace failed: %v", err)
			}
			t.Logf("gNMI-1.12.1 Step 3: empty /qos no-op replace skipped (platform rejected empty /qos): %v", err)
		}
	} else {
		if err := ReplaceBounded(ctx, yc, gnmi.OC().Config(), rootCfg, rpcTimeout); err != nil {
			t.Fatalf("gNMI-1.12.1 Step 3: root no-op replace failed: %v", err)
		}
	}

	// Step 4: Mark qosDirty and send mixed-origin SetRequest.
	t.Log("gNMI-1.12.1 Step 4: sending mixed-origin QoS SetRequest")
	qosDirty = true
	q := qosCfg.GetOrCreateQueue(qosQueueName)
	if deviations.QOSQueueRequiresID(dut) {
		q.SetQueueId(qosQueueID)
	}
	qosCfg.GetOrCreateForwardingGroup(qosForwardingGroupName).SetOutputQueue(qosQueueName)

	mixed := &ygnmi.SetBatch{}
	if subTreeReplace {
		ygnmi.BatchReplace(mixed, qosPath.Config(), qosCfg)
	} else {
		ygnmi.BatchReplace(mixed, gnmi.OC().Config(), rootCfg)
	}
	if err := profile.QoSHandler.AddNonOCUpdate(mixed, qosForwardingGroupName, qosQueueName); err != nil {
		t.Fatalf("gNMI-1.12.1 Step 4: failed to build non-OC QoS update: %v", err)
	}
	setCtx, setCancel := context.WithTimeout(ctx, rpcTimeout)
	defer setCancel()
	res, err := mixed.Set(setCtx, yc)
	if err != nil {
		t.Fatalf("gNMI-1.12.1 Step 4: mixed-origin QoS SetRequest failed: %v", err)
	}
	t.Logf("gNMI-1.12.1 Step 4: SetResponse: %+v", res.RawResponse)

	// Step 5: Verify QoS config leaves via context-bounded ygnmi.Lookup (30 s,
	// WithUseGet when required), matching the original gNMI-1.12 contract.
	t.Log("gNMI-1.12.1 Step 5: verifying QoS config leaves")
	if v, err := LookupBounded(ctx, yc, qosPath.Queue(qosQueueName).Config(), profile, rpcTimeout); err != nil {
		t.Errorf("gNMI-1.12.1 queue config lookup failed: %v", err)
	} else if gotQ, ok := v.Val(); !ok || gotQ.GetName() != qosQueueName {
		t.Errorf("gNMI-1.12.1 queue config/name: got (%v, %v), want %q", gotQ.GetName(), ok, qosQueueName)
	}
	if v, err := LookupBounded(ctx, yc, qosPath.ForwardingGroup(qosForwardingGroupName).Config(), profile, rpcTimeout); err != nil {
		t.Errorf("gNMI-1.12.1 forwarding-group config lookup failed: %v", err)
	} else {
		gotFG, okFG := v.Val()
		if !okFG || gotFG.GetName() != qosForwardingGroupName {
			t.Errorf("gNMI-1.12.1 forwarding-group config/name: got (%v, %v), want %q", gotFG.GetName(), okFG, qosForwardingGroupName)
		}
		if !okFG || gotFG.GetOutputQueue() != qosQueueName {
			t.Errorf("gNMI-1.12.1 forwarding-group config/output-queue: got (%v, %v), want %q", gotFG.GetOutputQueue(), okFG, qosQueueName)
		}
	}

	// Step 6: Run Check A (with native-model-only exemption for 1.12.1).
	t.Log("gNMI-1.12.1 Step 6: running Check A (CLI Health Probe)")
	if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, true, profile.QoSHandler.NativeModelOnly); err != nil {
		t.Errorf("gNMI-1.12.1 Step 6: Check A failed: %v", err)
	}

	// Step 7: Self-cleanup and final Check A (Cleanup Step 3).
	restoreQoS(t, ctx, rawGNMI, yc)
	runFinalCheckA(t, ctx, rawGNMI)
}

// --- gNMI-1.12.2 through gNMI-1.12.4: Dual-Stack, Repeat, Rollback ---

func TestMixedOriginCLIHealthAndRollback(t *testing.T) {
	ctx := t.Context()
	dut := ondatra.DUT(t, "dut")
	profile := LookupCLIOriginProfile(dut)
	if !profile.SupportsCLIACL {
		t.Skipf("gNMI-1.12.2-1.12.4 skipped: no origin:\"cli\" ACL handler is configured for platform %v yet (TODO)", profile.Vendor)
	}
	if *validIterations < 1 || *validIterations > maxValidIterations {
		t.Fatalf("Invalid --valid_iterations=%d: must be in [1, %d] to keep ACL sequence blocks disjoint", *validIterations, maxValidIterations)
	}
	if *rollbackIterations < 1 || *rollbackIterations > maxRollbackIterations {
		t.Fatalf("Invalid --rollback_iterations=%d: must be in [1, %d] to keep ACL sequence blocks disjoint", *rollbackIterations, maxRollbackIterations)
	}

	caseAFaultLabel := fmt.Sprintf("duplicate-%s/%d", lo1IPv4, lo1IPv4Len)
	if profile.UseAlternateCaseAFault {
		caseAFaultLabel = "alt-qos-leafref"
	} else if profile.CaseAFaultIPv4 != "" {
		caseAFaultLabel = fmt.Sprintf("%s/%d", profile.CaseAFaultIPv4, profile.CaseAFaultIPv4Len)
	}
	t.Logf("gNMI-1.12.2-1.12.4 profile: vendor=%v useGetForConfig=%v singleLoopback=%v useTestVRF=%v useAltCaseAFault=%v caseAFault=%s validIters=%d rollbackIters=%d",
		profile.Vendor, profile.UseGetForConfig, profile.SingleLoopback, profile.UseTestVRFForLoopback, profile.UseAlternateCaseAFault,
		caseAFaultLabel, *validIterations, *rollbackIterations)

	rawGNMI, yc, err := DialBoundedGNMIClient(ctx, dut, rpcTimeout)
	if err != nil {
		t.Fatalf("Pre-flight: failed to dial bounded gNMI client: %v", err)
	}

	// Pre-flight Step 1: read and save baseline /system/state/boot-time.
	t.Log("Pre-flight Step 1: recording baseline /system/state/boot-time")
	bootVal, err := LookupBounded(ctx, yc, gnmi.OC().System().BootTime().State(), profile, rpcTimeout)
	if err != nil {
		t.Fatalf("Pre-flight Step 1: failed to read /system/state/boot-time: %v", err)
	}
	baselineBootTime, ok := bootVal.Val()
	if !ok {
		t.Fatalf("Pre-flight Step 1: /system/state/boot-time not present")
	}
	t.Logf("Pre-flight Step 1: baseline boot-time = %d", baselineBootTime)

	// Pre-flight Step 2: run Check A; abort immediately if unhealthy.
	t.Log("Pre-flight Step 2: running baseline Check A (CLI Health Probe)")
	if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, true, false); err != nil {
		t.Fatalf("Pre-flight Step 2: baseline Check A failed: %v", err)
	}
	t.Log("Pre-flight Step 2: baseline Check A passed")

	// Pre-flight Step 4: remove any leftover GNMI-TEST-* ACLs (one RPC per ACL).
	t.Log("Pre-flight Step 4: removing any leftover GNMI-TEST-* ACLs")
	if transportUnavail, cliTimedOut := deleteTestACLs(ctx, t, rawGNMI, profile); transportUnavail || cliTimedOut {
		t.Fatalf("Pre-flight Step 4: DUT CLI/transport liveness failure during leftover ACL cleanup (unavailable=%v, cliTimedOut=%v)", transportUnavail, cliTimedOut)
	}

	// Pre-flight Step 5: resolve Loopback1, optional test VRF, and Case A fault target; fail fast if pre-existing.
	lo1 := resolveLoopbackTarget(t, dut, profile, 1)
	var lo2 loopbackTarget
	switch {
	case !profile.UseAlternateCaseAFault:
		lo2 = resolveLoopbackTarget(t, dut, profile, 2)
		t.Logf("Pre-flight Step 5: checking %s and %s do not already exist", lo1.label(), lo2.label())
	case profile.UseTestVRFForLoopback:
		t.Logf("Pre-flight Step 5: checking %s, %s, %s, and %s do not already exist", lo1.label(), testVRFName, altCaseAFGName, altCaseAMissingQueueName)
	default:
		t.Logf("Pre-flight Step 5: checking %s, %s, and %s do not already exist", lo1.label(), altCaseAFGName, altCaseAMissingQueueName)
	}
	if present, err := loopbackExists(ctx, yc, profile, lo1); err != nil {
		t.Fatalf("Pre-flight Step 5: failed to check %s: %v", lo1.label(), err)
	} else if present {
		t.Fatalf("Pre-flight Step 5: %s already exists with baseline configuration; refusing to overwrite", lo1.label())
	}
	if profile.UseTestVRFForLoopback {
		if present, err := testVRFExists(ctx, yc, profile); err != nil {
			t.Fatalf("Pre-flight Step 5: failed to check network-instance %s: %v", testVRFName, err)
		} else if present {
			t.Fatalf("Pre-flight Step 5: network-instance %s already exists with baseline configuration; refusing to overwrite", testVRFName)
		}
	}
	if !profile.UseAlternateCaseAFault {
		if present, err := loopbackExists(ctx, yc, profile, lo2); err != nil {
			t.Fatalf("Pre-flight Step 5: failed to check %s: %v", lo2.label(), err)
		} else if present {
			t.Fatalf("Pre-flight Step 5: %s already exists with baseline configuration; refusing to overwrite", lo2.label())
		}
	} else {
		if present, err := qosFGExists(ctx, yc, profile, altCaseAFGName); err != nil {
			t.Fatalf("Pre-flight Step 5: failed to check forwarding group %s: %v", altCaseAFGName, err)
		} else if present {
			t.Fatalf("Pre-flight Step 5: forwarding group %s already exists; refusing to overwrite", altCaseAFGName)
		}
		if present, err := qosQueueExists(ctx, yc, profile, altCaseAMissingQueueName); err != nil {
			t.Fatalf("Pre-flight Step 5: failed to check queue %s: %v", altCaseAMissingQueueName, err)
		} else if present {
			t.Fatalf("Pre-flight Step 5: queue %s already exists; cannot use as nonexistent leafref target", altCaseAMissingQueueName)
		}
	}

	// Pre-flight Step 6: register single shared non-fatal, context-bounded t.Cleanup().
	baseLo0 := netutil.LoopbackInterface(t, dut, 0)
	createdLoopback1 := false
	createdTestVRF := false
	stopRemaining := false
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		t.Logf("Cleanup: starting unconditional testbed restoration (createdLoopback1=%v, createdTestVRF=%v, stopRemaining=%v)", createdLoopback1, createdTestVRF, stopRemaining)

		cRaw, cYC := rawGNMI, yc
		if cRaw == nil || cYC == nil {
			var dErr error
			cRaw, cYC, dErr = DialBoundedGNMIClient(cleanupCtx, dut, rpcTimeout)
			if dErr != nil {
				t.Errorf("Cleanup: failed to dial bounded gNMI client: %v", dErr)
			}
		}

		cleanupOCObjects := func(checkFirst bool) {
			if profile.UseTestVRFForLoopback {
				if createdTestVRF || createdLoopback1 {
					deleteTestVRFAndLoopbackAtomic(cleanupCtx, t, cRaw, lo1, baseLo0, createdTestVRF, createdLoopback1)
				}
				cleanupCaseAFaultTarget(cleanupCtx, t, dut, cRaw, cYC, profile, lo2, baseLo0, checkFirst)
				return
			}
			cleanupCaseAFaultTarget(cleanupCtx, t, dut, cRaw, cYC, profile, lo2, baseLo0, checkFirst)
			if createdLoopback1 {
				detachAndDeleteLoopback(cleanupCtx, t, dut, cRaw, cYC, lo1, baseLo0)
			}
		}

		// Cleanup Step 1: delete each GNMI-TEST-* ACL one bounded RPC at a time.
		if cRaw == nil {
			t.Errorf("Cleanup: gNMI client unavailable; skipping ACL/OpenConfig cleanup steps 1-4 and running one bounded Check A (including exec CLI fallback)")
		} else if transportUnavail, cliTimedOut := deleteTestACLs(cleanupCtx, t, cRaw, profile); transportUnavail {
			t.Errorf("Cleanup: DUT transport unreachable (UNAVAILABLE) during ACL cleanup; skipping remaining OpenConfig/CLI cleanup RPCs and running one bounded Check A")
		} else if cliTimedOut {
			t.Errorf("Cleanup: CLI ACL deletion timed out (DEADLINE_EXCEEDED); attempting bounded %v OpenConfig loopback/VRF/fault-target delete before final Check A", rpcTimeout)
			cleanupOCObjects(false)
		} else {
			// Cleanup Step 2: delete OpenConfig objects (atomically for VRF + Loopback1
			// on single-loopback-per-RI platforms; detach-then-delete otherwise).
			cleanupOCObjects(cYC != nil)

			// Cleanup Step 4: confirm absence of Loopback1, optional test VRF, Case A fault target, and all GNMI-TEST-* ACLs.
			if cYC == nil {
				t.Errorf("Cleanup Step 4: ygnmi client unavailable; skipping OpenConfig absence watch checks")
			} else {
				if createdLoopback1 {
					if err := awaitLoopbackAbsent(cleanupCtx, cYC, profile, lo1); err != nil {
						t.Errorf("Cleanup Step 4: %v", err)
					}
				}
				if createdTestVRF {
					if err := awaitTestVRFAbsent(cleanupCtx, cYC, profile); err != nil {
						t.Errorf("Cleanup Step 4: %v", err)
					}
				}
				if !profile.UseAlternateCaseAFault {
					if err := awaitLoopbackAbsent(cleanupCtx, cYC, profile, lo2); err != nil {
						t.Errorf("Cleanup Step 4: %v", err)
					}
				} else {
					if err := awaitQosFGAbsent(cleanupCtx, cYC, profile, altCaseAFGName); err != nil {
						t.Errorf("Cleanup Step 4: %v", err)
					}
				}
			}
			for _, spec := range []ACLCheckSpec{
				{Name: aclV4Name, IsIPv6: false, WantAbsent: true},
				{Name: aclV6Name, IsIPv6: true, WantAbsent: true},
				{Name: aclRollbackV4Name, IsIPv6: false, WantAbsent: true},
			} {
				if err := CheckACL(cleanupCtx, dut, cRaw, profile, spec, rpcTimeout); err != nil {
					t.Errorf("Cleanup Step 4: %v", err)
					if IsLivenessGRPCError(err) {
						t.Errorf("Cleanup Step 4: stopping remaining Check C queries after liveness error")
						break
					}
				}
			}
		}

		// Cleanup Step 5: final Check A (including BindingDUT().DialCLI(ctx) when available).
		if err := CheckCLIHealth(cleanupCtx, t, dut, cRaw, profile, rpcTimeout, true, false); err != nil {
			t.Errorf("Cleanup Step 5: final Check A failed: %v", err)
		} else {
			t.Log("Cleanup Step 5: final Check A passed")
		}
		t.Log("Cleanup: finished testbed restoration")
	})

	// Pre-build reusable OC replace payloads for Loopback1 and Case A fault target.
	lo1BaseJSON := mustMarshalLoopback(t, dut, lo1, lo1IPv4, lo1IPv4Len, lo1IPv6, lo1IPv6Len)
	lo1CanaryJSON := mustMarshalLoopback(t, dut, lo1, canaryIPv4, canaryIPv4Len, lo1IPv6, lo1IPv6Len)
	var (
		caseAFaultPath *gpb.Path
		caseAFaultJSON []byte
		caseAFaultDesc string
	)
	if !profile.UseAlternateCaseAFault {
		faultIP, faultLen := lo1IPv4, lo1IPv4Len
		if profile.CaseAFaultIPv4 != "" {
			faultIP, faultLen = profile.CaseAFaultIPv4, profile.CaseAFaultIPv4Len
		}
		caseAFaultPath = lo2.ocPath()
		caseAFaultJSON = mustMarshalLoopback(t, dut, lo2, faultIP, faultLen, "", 0)
		caseAFaultDesc = fmt.Sprintf("%s IPv4 %s/%d", lo2.label(), faultIP, faultLen)
	} else {
		fg := &oc.Qos_ForwardingGroup{
			Name:        ygot.String(altCaseAFGName),
			OutputQueue: ygot.String(altCaseAMissingQueueName),
		}
		b, err := MarshalOCJSONIETF(fg)
		if err != nil {
			t.Fatalf("Failed to marshal alternate Case A forwarding group %s: %v", altCaseAFGName, err)
		}
		caseAFaultPath = &gpb.Path{
			Origin: OpenConfigOrigin,
			Elem: []*gpb.PathElem{
				{Name: "qos"},
				{Name: "forwarding-groups"},
				{Name: "forwarding-group", Key: map[string]string{"name": altCaseAFGName}},
			},
		}
		caseAFaultJSON = b
		caseAFaultDesc = fmt.Sprintf("forwarding-group %s -> nonexistent output-queue %s", altCaseAFGName, altCaseAMissingQueueName)
	}

	failFast := func(st *testing.T, format string, args ...any) {
		st.Helper()
		stopRemaining = true
		st.Fatalf("[FAIL-FAST] "+format, args...)
	}

	// gNMI-1.12.2 - Dual-Stack Mixed-Origin Push (Multiple CLI Updates).
	t.Run("gNMI-1.12.2 - Dual-Stack Mixed-Origin Push", func(t *testing.T) {
		defer func() {
			if t.Failed() {
				stopRemaining = true
			}
		}()
		cliV4 := profile.BuildACLCreateCLI(aclV4Name, baseV4Rules)
		cliV6 := profile.BuildACLCreateCLI(aclV6Name, baseV6Rules)
		var extraOC []*gpb.Update
		if profile.UseTestVRFForLoopback {
			extraOC = append(extraOC, mustBuildTestVRFUpdate(t, dut, lo1))
		} else if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			extraOC = append(extraOC, mustBuildDefaultNIAssignUpdate(t, dut, lo1))
		}
		req := BuildMixedOriginSetRequest(lo1.ocPath(), lo1BaseJSON, extraOC, []string{cliV4, cliV6})

		pushAndVerify := func(attempt string, runExec bool) {
			t.Logf("gNMI-1.12.2 (%s): sending %d-op mixed-origin SetRequest (%s, %s, %s)", attempt, len(req.GetReplace())+len(req.GetUpdate()), lo1.label(), aclV4Name, aclV6Name)
			res, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout)
			if err != nil {
				failFast(t, "gNMI-1.12.2 (%s): SetRequest failed: %v", attempt, err)
			}
			if attempt == "initial" {
				t.Logf("gNMI-1.12.2 (initial): SetResponse: %+v", res)
			}
			// Step 3: Check A, Check B (config + state), Check C.
			if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, runExec, false); err != nil {
				failFast(t, "gNMI-1.12.2 (%s): Check A failed: %v", attempt, err)
			}
			checkLoopback1Positive(ctx, t, yc, profile, lo1, true, failFast)
			checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{Name: aclV4Name, WantRules: baseV4Rules}, failFast)
			checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{Name: aclV6Name, IsIPv6: true, WantRules: baseV6Rules}, failFast)
			if t.Failed() {
				return
			}
			t.Logf("gNMI-1.12.2 (%s): Checks A, B, and C passed", attempt)
		}

		// Steps 1-3: Mark creation flags before sending so partial creation cleans up.
		createdLoopback1 = true
		createdTestVRF = profile.UseTestVRFForLoopback
		pushAndVerify("initial", false)
		if t.Failed() {
			return
		}

		// Step 4: Idempotent repeat.
		pushAndVerify("idempotent-repeat", true)
	})

	// gNMI-1.12.3 - Repeated Valid Mixed-Origin Push.
	t.Run("gNMI-1.12.3 - Repeated Valid Mixed-Origin Push", func(t *testing.T) {
		if stopRemaining {
			t.Skip("Skipping gNMI-1.12.3 due to earlier fail-fast trigger.")
		}
		completed := false
		defer func() {
			if !completed && t.Failed() {
				stopRemaining = true
			}
		}()
		t.Logf("gNMI-1.12.3: starting %d iterations (mixed seq %d+i, CLI-only seq %d+i)", *validIterations, seqRepeatValidBase, seqRepeatCLIBase)
		for i := 1; i <= *validIterations; i++ {
			iterTag := fmt.Sprintf("gnmi-1-12-iter-%d", i)
			cliTag := fmt.Sprintf("gnmi-1-12-cli-%d", i)
			seqMixed := seqRepeatValidBase + uint32(i)
			seqCLI := seqRepeatCLIBase + uint32(i)
			isLast := i == *validIterations

			// Step 1: Loopback1 OC replace (identical to 1.12.2) + 2 separate CLI updates.
			cliV4 := profile.BuildACLCommentCLI(aclV4Name, false, seqMixed, iterTag)
			cliV6 := profile.BuildACLCommentCLI(aclV6Name, true, seqMixed, iterTag)
			req := BuildMixedOriginSetRequest(lo1.ocPath(), lo1BaseJSON, nil, []string{cliV4, cliV6})
			if _, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout); err != nil {
				if IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.3 iter %d Step 1: liveness error: %v", i, err)
				}
				t.Fatalf("gNMI-1.12.3 iter %d Step 1: SetRequest failed: %v", i, err)
			}

			// Step 2: Check A (exec probe on final iteration), Check B, Check C.
			if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, isLast, false); err != nil {
				failFast(t, "gNMI-1.12.3 iter %d Step 2: Check A failed: %v", i, err)
			}
			checkLoopback1Positive(ctx, t, yc, profile, lo1, false, failFast)
			checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{
				Name:           aclV4Name,
				WantRules:      baseV4Rules,
				WantSubstrings: []string{iterTag},
			}, failFast)
			checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{
				Name:           aclV6Name,
				IsIPv6:         true,
				WantRules:      baseV6Rules,
				WantSubstrings: []string{iterTag},
			}, failFast)
			if t.Failed() {
				return
			}

			// Step 3: CLI-only update confirming CLI write path stays healthy.
			cliOnlyCfg := profile.BuildACLCommentCLI(aclV4Name, false, seqCLI, cliTag)
			cliOnlyReq := BuildMixedOriginSetRequest(nil, nil, nil, []string{cliOnlyCfg})
			if _, err := SendRawSet(ctx, rawGNMI, cliOnlyReq, rpcTimeout); err != nil {
				if IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.3 iter %d Step 3: CLI-only liveness error: %v", i, err)
				}
				t.Fatalf("gNMI-1.12.3 iter %d Step 3: CLI-only update failed: %v", i, err)
			}
			checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{
				Name:           aclV4Name,
				WantSubstrings: []string{cliTag},
			}, failFast)
			if t.Failed() {
				return
			}

			// Step 4: Optional informational parser process logging at i=1 and final iteration.
			if i == 1 || isLast {
				logParserProcessInfo(ctx, t, yc, profile, fmt.Sprintf("gNMI-1.12.3 iter %d", i))
			}
			if i == 1 || i%5 == 0 || isLast {
				t.Logf("gNMI-1.12.3: completed iteration %d/%d", i, *validIterations)
			}
		}
		if !t.Failed() {
			completed = true
			t.Logf("gNMI-1.12.3: all %d mixed-origin and %d CLI-only iterations passed", *validIterations, *validIterations)
		}
	})

	// gNMI-1.12.4 - Atomic Rollback on Failure and Recovery.
	t.Run("gNMI-1.12.4 - Atomic Rollback on Failure and Recovery", func(t *testing.T) {
		if stopRemaining {
			t.Skip("Skipping gNMI-1.12.4 due to earlier fail-fast trigger.")
		}

		// Case A - OC Commit Failure (Loopback2 fault, or required alternate QoS
		// forwarding-group leafref fault on single-loopback-per-RI platforms).
		t.Logf("gNMI-1.12.4 Case A: starting %d iterations (fault: %s, seq %d+i)", *rollbackIterations, caseAFaultDesc, seqRollbackABase)
		for i := 1; i <= *rollbackIterations; i++ {
			canary := fmt.Sprintf("canary-rb-a-%d", i)
			seq := seqRollbackABase + uint32(i)
			cliV4 := profile.BuildACLCreateCLI(aclRollbackV4Name, rollbackV4Rules)
			cliV6 := profile.BuildACLCommentCLI(aclV6Name, true, seq, canary)
			var extraOC []*gpb.Update
			if !profile.UseAlternateCaseAFault && deviations.ExplicitInterfaceInDefaultVRF(dut) {
				extraOC = append(extraOC, mustBuildDefaultNIAssignUpdate(t, dut, lo2))
			}

			allowInternal := deviations.GNMISetMixedOriginInternalError(dut)
			req := BuildMixedOriginSetRequest(caseAFaultPath, caseAFaultJSON, extraOC, []string{cliV4, cliV6})
			resp, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout)
			if err == nil {
				t.Logf("gNMI-1.12.4 Case A iter %d unexpected OK SetResponse: %v", i, resp)
			}
			usedInternalDev, vErr := ValidateRejectedGRPCError(err, rollbackAllowedCodes, allowInternal, profile.RequiredInternalErrorSubstring, profile.DisconnectErrorSubstrings)
			if vErr != nil {
				if err == nil || IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.4 Case A iter %d: %v", i, vErr)
				}
				t.Fatalf("gNMI-1.12.4 Case A iter %d: %v", i, vErr)
			}
			if i == 1 {
				if usedInternalDev {
					t.Logf("gNMI-1.12.4 Case A iter 1: accepted gRPC INTERNAL with structured marker %q via gnmi_set_mixed_origin_internal_error deviation: %v", profile.RequiredInternalErrorSubstring, err)
				} else {
					t.Logf("gNMI-1.12.4 Case A iter 1 rejected as expected: %v", err)
				}
			}

			if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, false, false); err != nil {
				failFast(t, "gNMI-1.12.4 Case A iter %d: Check A failed: %v", i, err)
			}
			if !profile.UseAlternateCaseAFault {
				if present, err := loopbackExists(ctx, yc, profile, lo2); err != nil {
					failFast(t, "gNMI-1.12.4 Case A iter %d: failed to check %s absence: %v", i, lo2.label(), err)
				} else if present {
					failFast(t, "gNMI-1.12.4 Case A iter %d: %s persisted after rejected SetRequest", i, lo2.label())
				}
				if deviations.ExplicitInterfaceInDefaultVRF(dut) {
					if present, err := defaultNIBindingExists(ctx, yc, dut, profile, lo2); err != nil {
						failFast(t, "gNMI-1.12.4 Case A iter %d: failed to check %s default NI binding: %v", i, lo2.label(), err)
					} else if present {
						failFast(t, "gNMI-1.12.4 Case A iter %d: %s default network-instance binding persisted", i, lo2.label())
					}
				}
			} else {
				if present, err := qosFGExists(ctx, yc, profile, altCaseAFGName); err != nil {
					failFast(t, "gNMI-1.12.4 Case A iter %d: failed to check %s absence: %v", i, altCaseAFGName, err)
				} else if present {
					failFast(t, "gNMI-1.12.4 Case A iter %d: forwarding group %s persisted after rejected SetRequest", i, altCaseAFGName)
				}
			}
			if !checkLoopback1Once(ctx, t, yc, profile, lo1) {
				failFast(t, "gNMI-1.12.4 Case A iter %d: unexpected Loopback1 mutation or lookup error", i)
			}
			for _, spec := range []ACLCheckSpec{
				{Name: aclRollbackV4Name, WantAbsent: true},
				{Name: aclV6Name, IsIPv6: true, WantRules: baseV6Rules, ForbidSubstrings: []string{canary}},
			} {
				if err := CheckACL(ctx, dut, rawGNMI, profile, spec, rpcTimeout); err != nil {
					failFast(t, "gNMI-1.12.4 Case A iter %d: %v", i, err)
				}
			}
			if i == 1 || i%5 == 0 || i == *rollbackIterations {
				t.Logf("gNMI-1.12.4 Case A: completed iteration %d/%d", i, *rollbackIterations)
			}
		}

		// Case B - CLI Syntax Failure (valid CLI #1 staged before invalid CLI #2).
		t.Logf("gNMI-1.12.4 Case B: starting %d iterations (canary %s/%d, valid seq %d+i, invalid seq %d)", *rollbackIterations, canaryIPv4, canaryIPv4Len, seqRollbackBBase, seqInvalidACL)
		for i := 1; i <= *rollbackIterations; i++ {
			canary := fmt.Sprintf("canary-rb-b-%d", i)
			seq := seqRollbackBBase + uint32(i)
			cliV6Valid := profile.BuildACLCommentCLI(aclV6Name, true, seq, canary)
			cliV4Invalid := profile.BuildACLInvalidCLI(aclV4Name, false, seqInvalidACL)

			allowInternal := deviations.GNMISetMixedOriginInternalError(dut)
			req := BuildMixedOriginSetRequest(lo1.ocPath(), lo1CanaryJSON, nil, []string{cliV6Valid, cliV4Invalid})
			resp, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout)
			if err == nil {
				t.Logf("gNMI-1.12.4 Case B iter %d unexpected OK SetResponse: %v", i, resp)
			}
			usedInternalDev, vErr := ValidateRejectedGRPCError(err, rollbackAllowedCodes, allowInternal, profile.RequiredInternalErrorSubstring, profile.DisconnectErrorSubstrings)
			if vErr != nil {
				if err == nil || IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.4 Case B iter %d: %v", i, vErr)
				}
				t.Fatalf("gNMI-1.12.4 Case B iter %d: %v", i, vErr)
			}
			if i == 1 {
				if usedInternalDev {
					t.Logf("gNMI-1.12.4 Case B iter 1: accepted gRPC INTERNAL with structured marker %q via gnmi_set_mixed_origin_internal_error deviation: %v", profile.RequiredInternalErrorSubstring, err)
				} else {
					t.Logf("gNMI-1.12.4 Case B iter 1 rejected as expected: %v", err)
				}
			}

			if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, false, false); err != nil {
				failFast(t, "gNMI-1.12.4 Case B iter %d: Check A failed: %v", i, err)
			}
			// Query the config/ip and state/ip leaves rather than the address
			// container: some targets emit a zero-valued stub container without an
			// ip leaf for Subscribe ONCE on a missing keyed address under an
			// existing interface.
			subPath := gnmi.OC().Interface(lo1.name).Subinterface(lo1.subif)
			cfgIP, err := LookupBounded(ctx, yc, subPath.Ipv4().Address(canaryIPv4).Ip().Config(), profile, rpcTimeout)
			if err != nil {
				failFast(t, "gNMI-1.12.4 Case B iter %d: canary IPv4 config/ip lookup failed: %v", i, err)
			}
			stateIP, err := LookupBounded(ctx, yc, subPath.Ipv4().Address(canaryIPv4).Ip().State(), profile, rpcTimeout)
			if err != nil {
				failFast(t, "gNMI-1.12.4 Case B iter %d: canary IPv4 state/ip lookup failed: %v", i, err)
			}
			if cfgIP.IsPresent() || stateIP.IsPresent() {
				failFast(t, "gNMI-1.12.4 Case B iter %d: canary IPv4 %s persisted on %s (config=%v, state=%v)",
					i, canaryIPv4, lo1.label(), cfgIP, stateIP)
			}
			if !checkLoopback1Once(ctx, t, yc, profile, lo1) {
				failFast(t, "gNMI-1.12.4 Case B iter %d: unexpected Loopback1 mutation or lookup error", i)
			}
			for _, spec := range []ACLCheckSpec{
				{Name: aclV4Name, WantRules: baseV4Rules, ForbidSubstrings: []string{InvalidACLKeyword}},
				{Name: aclV6Name, IsIPv6: true, WantRules: baseV6Rules, ForbidSubstrings: []string{canary}},
			} {
				if err := CheckACL(ctx, dut, rawGNMI, profile, spec, rpcTimeout); err != nil {
					failFast(t, "gNMI-1.12.4 Case B iter %d: %v", i, err)
				}
			}
			if i == 1 || i%5 == 0 || i == *rollbackIterations {
				t.Logf("gNMI-1.12.4 Case B: completed iteration %d/%d", i, *rollbackIterations)
			}
		}

		// Case C - Post-Failure Recovery (1 run).
		t.Logf("gNMI-1.12.4 Case C: running post-failure recovery push (seq %d / %d)", seqRecoveryMixed, seqRecoveryCLI)
		recV4 := profile.BuildACLCommentCLI(aclV4Name, false, seqRecoveryMixed, "post-negative-ok")
		recV6 := profile.BuildACLCommentCLI(aclV6Name, true, seqRecoveryMixed, "post-negative-ok")
		recReq := BuildMixedOriginSetRequest(lo1.ocPath(), lo1BaseJSON, nil, []string{recV4, recV6})
		if _, err := SendRawSet(ctx, rawGNMI, recReq, rpcTimeout); err != nil {
			t.Fatalf("gNMI-1.12.4 Case C Step 1: recovery mixed-origin SetRequest failed: %v", err)
		}
		recCLICfg := profile.BuildACLCommentCLI(aclV4Name, false, seqRecoveryCLI, "post-negative-cli-ok")
		recCLIReq := BuildMixedOriginSetRequest(nil, nil, nil, []string{recCLICfg})
		if _, err := SendRawSet(ctx, rawGNMI, recCLIReq, rpcTimeout); err != nil {
			t.Fatalf("gNMI-1.12.4 Case C Step 2: recovery CLI-only update failed: %v", err)
		}
		if err := CheckCLIHealth(ctx, t, dut, rawGNMI, profile, rpcTimeout, true, false); err != nil {
			t.Fatalf("gNMI-1.12.4 Case C Step 3: Check A failed: %v", err)
		}
		checkLoopback1Positive(ctx, t, yc, profile, lo1, false, failFast)
		checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{
			Name:           aclV4Name,
			WantRules:      baseV4Rules,
			WantSubstrings: []string{"post-negative-ok", "post-negative-cli-ok"},
		}, failFast)
		checkACLOrFail(ctx, t, dut, rawGNMI, profile, ACLCheckSpec{
			Name:           aclV6Name,
			IsIPv6:         true,
			WantRules:      baseV6Rules,
			WantSubstrings: []string{"post-negative-ok"},
		}, failFast)

		gotBootVal, err := LookupBounded(ctx, yc, gnmi.OC().System().BootTime().State(), profile, rpcTimeout)
		if err != nil {
			t.Errorf("gNMI-1.12.4 Case C Step 4: failed to read /system/state/boot-time: %v", err)
		} else if gotBootTime, ok := gotBootVal.Val(); !ok || gotBootTime != baselineBootTime {
			t.Errorf("gNMI-1.12.4 Case C Step 4: /system/state/boot-time changed or missing: got (present=%v, %d), want %d", ok, gotBootTime, baselineBootTime)
		} else if !t.Failed() {
			t.Logf("gNMI-1.12.4 Case C: recovery passed; /system/state/boot-time unchanged (%d)", gotBootTime)
		}
	})
}

// --- Local Helpers ---

func mustMarshalLoopback(t *testing.T, dut *ondatra.DUTDevice, lo loopbackTarget, v4 string, v4Len uint8, v6 string, v6Len uint8) []byte {
	t.Helper()
	intf, sub := BuildLoopbackOCInterface(dut, DualStackLoopbackConfig{
		Name:         lo.name,
		Subinterface: lo.subif,
		IPv4:         v4,
		IPv4Len:      v4Len,
		IPv6:         v6,
		IPv6Len:      v6Len,
	})
	var target ygot.GoStruct = intf
	if lo.singleLoopback {
		target = sub
	}
	b, err := MarshalOCJSONIETF(target)
	if err != nil {
		t.Fatalf("Failed to marshal loopback %s to JSON_IETF: %v", lo.label(), err)
	}
	return b
}

func niInterfaceID(dut *ondatra.DUTDevice, lo loopbackTarget) string {
	if deviations.InterfaceRefInterfaceIDFormat(dut) || deviations.ExplicitInterfaceInDefaultVRF(dut) || lo.subif != 0 {
		return fmt.Sprintf("%s.%d", lo.name, lo.subif)
	}
	return lo.name
}

func testVRFPath() *gpb.Path {
	return &gpb.Path{
		Origin: OpenConfigOrigin,
		Elem: []*gpb.PathElem{
			{Name: "network-instances"},
			{Name: "network-instance", Key: map[string]string{"name": testVRFName}},
		},
	}
}

func mustBuildTestVRFUpdate(t *testing.T, dut *ondatra.DUTDevice, lo loopbackTarget) *gpb.Update {
	t.Helper()
	id := niInterfaceID(dut, lo)
	ni := &oc.NetworkInstance{
		Name: ygot.String(testVRFName),
		Type: oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF,
	}
	niIntf := ni.GetOrCreateInterface(id)
	niIntf.Interface = ygot.String(lo.name)
	niIntf.Subinterface = ygot.Uint32(lo.subif)
	b, err := MarshalOCJSONIETF(ni)
	if err != nil {
		t.Fatalf("Failed to marshal network-instance %s: %v", testVRFName, err)
	}
	return &gpb.Update{
		Path: testVRFPath(),
		Val: &gpb.TypedValue{
			Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: b},
		},
	}
}

func mustBuildDefaultNIAssignUpdate(t *testing.T, dut *ondatra.DUTDevice, lo loopbackTarget) *gpb.Update {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	id := niInterfaceID(dut, lo)
	niIntf := &oc.NetworkInstance_Interface{
		Id:           ygot.String(id),
		Interface:    ygot.String(lo.name),
		Subinterface: ygot.Uint32(lo.subif),
	}
	b, err := MarshalOCJSONIETF(niIntf)
	if err != nil {
		t.Fatalf("Failed to marshal network-instance interface %s: %v", id, err)
	}
	return &gpb.Update{
		Path: &gpb.Path{
			Origin: OpenConfigOrigin,
			Elem: []*gpb.PathElem{
				{Name: "network-instances"},
				{Name: "network-instance", Key: map[string]string{"name": ni}},
				{Name: "interfaces"},
				{Name: "interface", Key: map[string]string{"id": id}},
			},
		},
		Val: &gpb.TypedValue{
			Value: &gpb.TypedValue_JsonIetfVal{JsonIetfVal: b},
		},
	}
}

func loopbackExists(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile, lo loopbackTarget) (bool, error) {
	if lo.singleLoopback {
		sp := gnmi.OC().Interface(lo.name).Subinterface(lo.subif)
		cv, err := LookupBounded(ctx, yc, sp.Config(), profile, rpcTimeout)
		if err != nil {
			return false, fmt.Errorf("config lookup %s: %w", lo.label(), err)
		}
		if cv.IsPresent() {
			return true, nil
		}
		sv, err := LookupBounded(ctx, yc, sp.State(), profile, rpcTimeout)
		if err != nil {
			return false, fmt.Errorf("state lookup %s: %w", lo.label(), err)
		}
		return sv.IsPresent(), nil
	}
	ip := gnmi.OC().Interface(lo.name)
	cv, err := LookupBounded(ctx, yc, ip.Config(), profile, rpcTimeout)
	if err != nil {
		return false, fmt.Errorf("config lookup %s: %w", lo.label(), err)
	}
	if cv.IsPresent() {
		return true, nil
	}
	sv, err := LookupBounded(ctx, yc, ip.State(), profile, rpcTimeout)
	if err != nil {
		return false, fmt.Errorf("state lookup %s: %w", lo.label(), err)
	}
	return sv.IsPresent(), nil
}

func testVRFExists(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile) (bool, error) {
	p := gnmi.OC().NetworkInstance(testVRFName).Name()
	cv, err := LookupBounded(ctx, yc, p.Config(), profile, rpcTimeout)
	if err != nil {
		return false, fmt.Errorf("config lookup %s: %w", testVRFName, err)
	}
	if cv.IsPresent() {
		return true, nil
	}
	sv, err := LookupBounded(ctx, yc, p.State(), profile, rpcTimeout)
	if err != nil {
		return false, fmt.Errorf("state lookup %s: %w", testVRFName, err)
	}
	return sv.IsPresent(), nil
}

func defaultNIBindingExists(ctx context.Context, yc *ygnmi.Client, dut *ondatra.DUTDevice, profile CLIOriginProfile, lo loopbackTarget) (bool, error) {
	ni := deviations.DefaultNetworkInstance(dut)
	id := niInterfaceID(dut, lo)
	p := gnmi.OC().NetworkInstance(ni).Interface(id)
	cv, err := LookupBounded(ctx, yc, p.Config(), profile, rpcTimeout)
	if err != nil {
		return false, err
	}
	if cv.IsPresent() {
		return true, nil
	}
	sv, err := LookupBounded(ctx, yc, p.State(), profile, rpcTimeout)
	if err != nil {
		return false, err
	}
	return sv.IsPresent(), nil
}

func qosFGExists(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile, name string) (bool, error) {
	cv, err := LookupBounded(ctx, yc, gnmi.OC().Qos().ForwardingGroup(name).Config(), profile, rpcTimeout)
	if err != nil {
		return false, err
	}
	return cv.IsPresent(), nil
}

func qosQueueExists(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile, name string) (bool, error) {
	cv, err := LookupBounded(ctx, yc, gnmi.OC().Qos().Queue(name).Config(), profile, rpcTimeout)
	if err != nil {
		return false, err
	}
	return cv.IsPresent(), nil
}

func cleanupCaseAFaultTarget(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, rawGNMI gpb.GNMIClient, yc *ygnmi.Client, profile CLIOriginProfile, lo2 loopbackTarget, baseLo0 string, checkFirst bool) {
	t.Helper()
	if !profile.UseAlternateCaseAFault {
		if checkFirst {
			present, err := loopbackExists(ctx, yc, profile, lo2)
			if err != nil {
				t.Errorf("Cleanup Step 2: failed to check %s presence: %v", lo2.label(), err)
			} else if !present {
				return
			}
		}
		detachAndDeleteLoopback(ctx, t, dut, rawGNMI, yc, lo2, baseLo0)
		return
	}
	if checkFirst {
		present, err := qosFGExists(ctx, yc, profile, altCaseAFGName)
		if err != nil {
			t.Errorf("Cleanup Step 2: failed to check forwarding group %s presence: %v", altCaseAFGName, err)
		} else if !present {
			return
		}
	}
	var err error
	if yc != nil {
		err = DeleteBounded(ctx, yc, gnmi.OC().Qos().ForwardingGroup(altCaseAFGName).Config(), rpcTimeout)
	} else {
		fgPath := &gpb.Path{
			Origin: OpenConfigOrigin,
			Elem: []*gpb.PathElem{
				{Name: "qos"},
				{Name: "forwarding-groups"},
				{Name: "forwarding-group", Key: map[string]string{"name": altCaseAFGName}},
			},
		}
		_, err = SendRawSet(ctx, rawGNMI, &gpb.SetRequest{Delete: []*gpb.Path{fgPath}}, rpcTimeout)
		if IsNotFoundGRPCError(err) {
			err = nil
		}
	}
	if err != nil {
		t.Errorf("Cleanup Step 2: failed to delete forwarding group %s: %v", altCaseAFGName, err)
	}
}

// deleteTestVRFAndLoopbackAtomic deletes GNMI-TEST-VRF and Loopback1's
// dedicated subinterface in a single SetRequest so single-loopback-per-RI
// platforms do not reject a detached subinterface falling back into the default
// routing instance.
func deleteTestVRFAndLoopbackAtomic(ctx context.Context, t testing.TB, rawGNMI gpb.GNMIClient, lo loopbackTarget, baseLo0 string, deleteVRF, deleteLoopback bool) {
	t.Helper()
	var deletes []*gpb.Path
	if deleteVRF {
		deletes = append(deletes, testVRFPath())
	}
	if deleteLoopback {
		if lo.singleLoopback && lo.subif == 0 {
			t.Errorf("Refusing to delete baseline subinterface 0 on %s", lo.name)
			deleteLoopback = false
		} else if !lo.singleLoopback && lo.name == baseLo0 {
			t.Errorf("Refusing to delete baseline management loopback %s", lo.name)
			deleteLoopback = false
		}
	}
	if deleteLoopback {
		deletes = append(deletes, lo.ocPath())
	}
	if len(deletes) == 0 {
		return
	}
	if _, err := SendRawSet(ctx, rawGNMI, &gpb.SetRequest{Delete: deletes}, rpcTimeout); err != nil && !IsNotFoundGRPCError(err) {
		t.Errorf("Cleanup Step 2: failed to atomically delete %s (deleteVRF=%v) and %s (deleteLoopback=%v): %v",
			testVRFName, deleteVRF, lo.label(), deleteLoopback, err)
	}
}

// detachAndDeleteLoopback issues context-bounded (30 s) non-fatal OC deletes
// (detaching from the default network instance first when required) while
// refusing to delete baseline Loopback0 or subinterface 0.
func detachAndDeleteLoopback(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, rawGNMI gpb.GNMIClient, yc *ygnmi.Client, lo loopbackTarget, baseLo0 string) {
	t.Helper()
	if lo.singleLoopback && lo.subif == 0 {
		t.Errorf("Refusing to delete baseline subinterface 0 on %s", lo.name)
		return
	}
	if !lo.singleLoopback && lo.name == baseLo0 {
		t.Errorf("Refusing to delete baseline management loopback %s", lo.name)
		return
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		ni := deviations.DefaultNetworkInstance(dut)
		id := niInterfaceID(dut, lo)
		var dErr error
		if yc != nil {
			dErr = DeleteBounded(ctx, yc, gnmi.OC().NetworkInstance(ni).Interface(id).Config(), rpcTimeout)
		} else {
			niPath := &gpb.Path{
				Origin: OpenConfigOrigin,
				Elem: []*gpb.PathElem{
					{Name: "network-instances"},
					{Name: "network-instance", Key: map[string]string{"name": ni}},
					{Name: "interfaces"},
					{Name: "interface", Key: map[string]string{"id": id}},
				},
			}
			_, dErr = SendRawSet(ctx, rawGNMI, &gpb.SetRequest{Delete: []*gpb.Path{niPath}}, rpcTimeout)
			if IsNotFoundGRPCError(dErr) {
				dErr = nil
			}
		}
		if dErr != nil {
			t.Errorf("Cleanup Step 2: failed to detach %s from network-instance %q: %v", lo.label(), ni, dErr)
			if IsUnavailableGRPCError(dErr) {
				return
			}
		}
	}
	var err error
	if yc != nil {
		if lo.singleLoopback {
			err = DeleteBounded(ctx, yc, gnmi.OC().Interface(lo.name).Subinterface(lo.subif).Config(), rpcTimeout)
		} else {
			err = DeleteBounded(ctx, yc, gnmi.OC().Interface(lo.name).Config(), rpcTimeout)
		}
	} else {
		_, err = SendRawSet(ctx, rawGNMI, &gpb.SetRequest{Delete: []*gpb.Path{lo.ocPath()}}, rpcTimeout)
		if IsNotFoundGRPCError(err) {
			err = nil
		}
	}
	if err != nil {
		t.Errorf("Cleanup Step 2: failed to delete %s: %v", lo.label(), err)
	}
}

func awaitLoopbackAbsent(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile, lo loopbackTarget) error {
	if lo.singleLoopback {
		sp := gnmi.OC().Interface(lo.name).Subinterface(lo.subif)
		if _, err := WatchBounded(ctx, yc, sp.State(), subscribeTimeout, func(v *ygnmi.Value[*oc.Interface_Subinterface]) bool {
			return !v.IsPresent()
		}); err != nil {
			return fmt.Errorf("%s state still present or watch failed after %v: %w", lo.label(), subscribeTimeout, err)
		}
		cv, err := LookupBounded(ctx, yc, sp.Config(), profile, rpcTimeout)
		if err != nil {
			return fmt.Errorf("%s config lookup failed after delete: %w", lo.label(), err)
		}
		if cv.IsPresent() {
			return fmt.Errorf("%s config still present after delete", lo.label())
		}
		return nil
	}
	ip := gnmi.OC().Interface(lo.name)
	if _, err := WatchBounded(ctx, yc, ip.State(), subscribeTimeout, func(v *ygnmi.Value[*oc.Interface]) bool {
		return !v.IsPresent()
	}); err != nil {
		return fmt.Errorf("%s state still present or watch failed after %v: %w", lo.label(), subscribeTimeout, err)
	}
	cv, err := LookupBounded(ctx, yc, ip.Config(), profile, rpcTimeout)
	if err != nil {
		return fmt.Errorf("%s config lookup failed after delete: %w", lo.label(), err)
	}
	if cv.IsPresent() {
		return fmt.Errorf("%s config still present after delete", lo.label())
	}
	return nil
}

func awaitTestVRFAbsent(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile) error {
	ni := gnmi.OC().NetworkInstance(testVRFName)
	if last, err := WatchBounded(ctx, yc, ni.State(), subscribeTimeout, func(v *ygnmi.Value[*oc.NetworkInstance]) bool {
		return !v.IsPresent()
	}); err != nil {
		cfgV, cfgErr := LookupBounded(ctx, yc, ni.Name().Config(), profile, rpcTimeout)
		stV, stErr := LookupBounded(ctx, yc, ni.Name().State(), profile, rpcTimeout)
		return fmt.Errorf("network-instance %s state still present or watch failed after %v: %w (last=%v, configPresent=%v cfgErr=%v, stateOncePresent=%v stErr=%v)",
			testVRFName, subscribeTimeout, err, last, cfgV.IsPresent(), cfgErr, stV.IsPresent(), stErr)
	}
	cv, err := LookupBounded(ctx, yc, ni.Name().Config(), profile, rpcTimeout)
	if err != nil {
		return fmt.Errorf("network-instance %s config lookup failed after delete: %w", testVRFName, err)
	}
	if cv.IsPresent() {
		return fmt.Errorf("network-instance %s config still present after delete", testVRFName)
	}
	return nil
}

func awaitQosFGAbsent(ctx context.Context, yc *ygnmi.Client, profile CLIOriginProfile, name string) error {
	cv, err := LookupBounded(ctx, yc, gnmi.OC().Qos().ForwardingGroup(name).Config(), profile, rpcTimeout)
	if err != nil {
		return fmt.Errorf("forwarding group %q config lookup failed after delete: %w", name, err)
	}
	if cv.IsPresent() {
		return fmt.Errorf("forwarding group %q config still present after delete", name)
	}
	return nil
}

// checkLoopback1Positive implements Check B (positive convergence) using a
// batched context-bounded ygnmi.Watch (60 s) on explicit state leaf paths and
// a context-bounded ygnmi.Lookup (30 s, WithUseGet when required) for config.
func checkLoopback1Positive(ctx context.Context, t *testing.T, yc *ygnmi.Client, profile CLIOriginProfile, lo loopbackTarget, checkConfig bool, failFast func(*testing.T, string, ...any)) {
	t.Helper()
	sp := gnmi.OC().Interface(lo.name).Subinterface(lo.subif)
	batch := gnmi.OCBatch()
	batch.AddPaths(
		sp.Ipv4().Address(lo1IPv4).Ip().State().PathStruct(),
		sp.Ipv4().Address(lo1IPv4).PrefixLength().State().PathStruct(),
		sp.Ipv6().Address(lo1IPv6).Ip().State().PathStruct(),
		sp.Ipv6().Address(lo1IPv6).PrefixLength().State().PathStruct(),
	)
	val, err := WatchBounded(ctx, yc, batch.State(), subscribeTimeout, func(v *ygnmi.Value[*oc.Root]) bool {
		root, present := v.Val()
		if !present {
			return false
		}
		sub := root.GetInterface(lo.name).GetSubinterface(lo.subif)
		a4 := sub.GetIpv4().GetAddress(lo1IPv4)
		a6 := sub.GetIpv6().GetAddress(lo1IPv6)
		return a4.GetIp() == lo1IPv4 && a4.GetPrefixLength() == lo1IPv4Len &&
			a6.GetIp() == lo1IPv6 && a6.GetPrefixLength() == lo1IPv6Len
	})
	if err != nil {
		if failFast != nil && IsLivenessGRPCError(err) {
			failFast(t, "Check B: %s state watch liveness error: %v (last=%v)", lo.label(), err, val)
		}
		t.Errorf("Check B: %s state did not converge within %v: err=%v last=%v", lo.label(), subscribeTimeout, err, val)
	}
	cfgVal, err := LookupBounded(ctx, yc, sp.Config(), profile, rpcTimeout)
	if err != nil {
		if failFast != nil && IsLivenessGRPCError(err) {
			failFast(t, "Check B: %s config lookup liveness error: %v", lo.label(), err)
		}
		t.Errorf("Check B: %s config lookup failed: %v", lo.label(), err)
		return
	}
	subCfg, okCfg := cfgVal.Val()
	if !okCfg || subCfg == nil || subCfg.Index == nil || *subCfg.Index != lo.subif {
		t.Errorf("Check B: %s config/index got (present=%v, sub=%+v), want index=%d", lo.label(), okCfg, subCfg, lo.subif)
		return
	}
	if checkConfig {
		a4 := subCfg.GetIpv4().GetAddress(lo1IPv4)
		if a4.GetIp() != lo1IPv4 || a4.GetPrefixLength() != lo1IPv4Len {
			t.Errorf("Check B: %s ipv4 config got %s/%d, want %s/%d", lo.label(), a4.GetIp(), a4.GetPrefixLength(), lo1IPv4, lo1IPv4Len)
		}
		a6 := subCfg.GetIpv6().GetAddress(lo1IPv6)
		if a6.GetIp() != lo1IPv6 || a6.GetPrefixLength() != lo1IPv6Len {
			t.Errorf("Check B: %s ipv6 config got %s/%d, want %s/%d", lo.label(), a6.GetIp(), a6.GetPrefixLength(), lo1IPv6, lo1IPv6Len)
		}
	}
}

// checkLoopback1Once implements Check B (ONCE) for negative/unchanged checks
// using context-bounded ygnmi.Lookup calls (30 s).
func checkLoopback1Once(ctx context.Context, t *testing.T, yc *ygnmi.Client, profile CLIOriginProfile, lo loopbackTarget) bool {
	t.Helper()
	sp := gnmi.OC().Interface(lo.name).Subinterface(lo.subif)
	cfgVal, err := LookupBounded(ctx, yc, sp.Config(), profile, rpcTimeout)
	if err != nil {
		t.Errorf("Check B (ONCE): %s config lookup failed: %v", lo.label(), err)
		return false
	}
	subCfg, okCfg := cfgVal.Val()
	if !okCfg || subCfg == nil || subCfg.Index == nil || *subCfg.Index != lo.subif {
		t.Errorf("Check B (ONCE): %s config/index got (present=%v, sub=%+v), want index=%d", lo.label(), okCfg, subCfg, lo.subif)
		return false
	}
	batch := gnmi.OCBatch()
	batch.AddPaths(
		sp.Ipv4().Address(lo1IPv4).Ip().State().PathStruct(),
		sp.Ipv4().Address(lo1IPv4).PrefixLength().State().PathStruct(),
		sp.Ipv6().Address(lo1IPv6).Ip().State().PathStruct(),
		sp.Ipv6().Address(lo1IPv6).PrefixLength().State().PathStruct(),
	)
	stateVal, err := LookupBounded(ctx, yc, batch.State(), profile, rpcTimeout)
	if err != nil {
		t.Errorf("Check B (ONCE): %s state lookup failed: %v", lo.label(), err)
		return false
	}
	root, ok := stateVal.Val()
	if !ok {
		t.Errorf("Check B (ONCE): %s state not present", lo.label())
		return false
	}
	sub := root.GetInterface(lo.name).GetSubinterface(lo.subif)
	a4 := sub.GetIpv4().GetAddress(lo1IPv4)
	a6 := sub.GetIpv6().GetAddress(lo1IPv6)
	if a4.GetIp() != lo1IPv4 || a4.GetPrefixLength() != lo1IPv4Len {
		t.Errorf("Check B (ONCE): %s ipv4 got %s/%d, want %s/%d", lo.label(), a4.GetIp(), a4.GetPrefixLength(), lo1IPv4, lo1IPv4Len)
		return false
	}
	if a6.GetIp() != lo1IPv6 || a6.GetPrefixLength() != lo1IPv6Len {
		t.Errorf("Check B (ONCE): %s ipv6 got %s/%d, want %s/%d", lo.label(), a6.GetIp(), a6.GetPrefixLength(), lo1IPv6, lo1IPv6Len)
		return false
	}
	return true
}

func checkACLOrFail(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, rawGNMI gpb.GNMIClient, profile CLIOriginProfile, spec ACLCheckSpec, failFast func(*testing.T, string, ...any)) {
	t.Helper()
	if err := CheckACL(ctx, dut, rawGNMI, profile, spec, rpcTimeout); err != nil {
		if failFast != nil && IsLivenessGRPCError(err) {
			failFast(t, "%v", err)
		}
		t.Errorf("%v", err)
	}
}

// deleteTestACLs removes all three GNMI-TEST-* ACLs one bounded RPC at a time
// and reports whether cleanup hit gRPC UNAVAILABLE (transport unreachable) or
// DEADLINE_EXCEEDED (CLI parser timed out).
func deleteTestACLs(ctx context.Context, t testing.TB, rawGNMI gpb.GNMIClient, profile CLIOriginProfile) (transportUnavail, cliTimedOut bool) {
	t.Helper()
	if profile.BuildACLDeleteCLI == nil {
		return false, false
	}
	for _, acl := range []struct {
		name   string
		isIPv6 bool
	}{
		{aclV4Name, false},
		{aclV6Name, true},
		{aclRollbackV4Name, false},
	} {
		cmd := profile.BuildACLDeleteCLI(acl.name, acl.isIPv6)
		if err := DeleteCLIConfigBestEffort(ctx, rawGNMI, profile, cmd, rpcTimeout); err != nil {
			t.Errorf("Failed to delete ACL %s: %v", acl.name, err)
			if IsUnavailableGRPCError(err) {
				return true, false
			}
			if IsLivenessGRPCError(err) {
				return false, true
			}
		}
	}
	return false, false
}

func logParserProcessInfo(ctx context.Context, t *testing.T, yc *ygnmi.Client, profile CLIOriginProfile, label string) {
	t.Helper()
	if profile.ParserProcessName == "" || yc == nil {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	procs, err := ygnmi.LookupAll(callCtx, yc, gnmi.OC().System().ProcessAny().State())
	if callCtx.Err() != nil {
		t.Logf("%s: optional /system/processes/process lookup timed out/canceled: %v", label, callCtx.Err())
		return
	}
	if err != nil {
		t.Logf("%s: optional /system/processes/process lookup omitted/unsupported: %v", label, err)
		return
	}
	found := false
	for _, pv := range procs {
		p, ok := pv.Val()
		if !ok || p.GetName() != profile.ParserProcessName {
			continue
		}
		found = true
		t.Logf("%s: process %s pid=%d start-time=%d memory-usage=%d",
			label, p.GetName(), p.GetPid(), p.GetStartTime(), p.GetMemoryUsage())
	}
	if !found {
		t.Logf("%s: optional process %q not reported under /system/processes/process", label, profile.ParserProcessName)
	}
}

// --- Test-local CLI-origin helpers ---

const (
	// CLIOrigin is the gNMI path origin used for raw ASCII CLI payloads.
	CLIOrigin = "cli"
	// OpenConfigOrigin is the gNMI path origin used for OpenConfig payloads.
	OpenConfigOrigin = "openconfig"
	// InvalidACLKeyword is a syntactically invalid ACL entry token used for rollback tests.
	InvalidACLKeyword = "invalid-keyword-gnmi-test"
)

// DualStackLoopbackConfig defines dual-stack (or single-stack) OpenConfig
// attributes for a softwareLoopback interface and subinterface.
type DualStackLoopbackConfig struct {
	Name         string
	Subinterface uint32
	IPv4         string
	IPv4Len      uint8
	IPv6         string
	IPv6Len      uint8
}

// BuildLoopbackOCInterface constructs an *oc.Interface and its target
// *oc.Interface_Subinterface for a softwareLoopback, honoring
// deviations.InterfaceEnabled and deviations.IPv4MissingEnabled. It does not
// push configuration to the DUT so callers can embed the result in a SetBatch
// or raw mixed-origin SetRequest.
func BuildLoopbackOCInterface(dut *ondatra.DUTDevice, cfg DualStackLoopbackConfig) (*oc.Interface, *oc.Interface_Subinterface) {
	intf := &oc.Interface{
		Name: ygot.String(cfg.Name),
		Type: oc.IETFInterfaces_InterfaceType_softwareLoopback,
	}
	if deviations.InterfaceEnabled(dut) {
		intf.Enabled = ygot.Bool(true)
	}
	sub := intf.GetOrCreateSubinterface(cfg.Subinterface)
	if cfg.IPv4 != "" {
		v4 := sub.GetOrCreateIpv4()
		if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
			v4.Enabled = ygot.Bool(true)
		}
		v4.GetOrCreateAddress(cfg.IPv4).PrefixLength = ygot.Uint8(cfg.IPv4Len)
	}
	if cfg.IPv6 != "" {
		v6 := sub.GetOrCreateIpv6()
		if deviations.InterfaceEnabled(dut) {
			v6.Enabled = ygot.Bool(true)
		}
		v6.GetOrCreateAddress(cfg.IPv6).PrefixLength = ygot.Uint8(cfg.IPv6Len)
	}
	return intf, sub
}

// ACLRule describes a single permit ACL entry used by CLI-origin tests.
type ACLRule struct {
	Seq          uint32
	SrcPrefix    string
	DstIP        string
	DstPrefixLen uint8
	IsIPv6       bool
}

// QoSCLIHandler encapsulates platform-specific non-OC QoS queue/traffic-class
// CLI (or native-model) update and cleanup operations for gNMI-1.12.1.
type QoSCLIHandler struct {
	// SnapshotNonOC optionally records baseline CLI or native-model QoS config
	// (and caches any platform-detection state) before mutations begin.
	SnapshotNonOC func(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, timeout time.Duration) error
	// AddNonOCUpdate appends the platform CLI or native-model update to batch.
	AddNonOCUpdate func(batch *ygnmi.SetBatch, groupName, queueName string) error
	// CleanupNonOC removes or resets the CLI or native-model QoS entry created above.
	CleanupNonOC func(ctx context.Context, gnmiClient gpb.GNMIClient, groupName, queueName string, timeout time.Duration) error
	// NativeModelOnly is true when the handler uses a vendor native model rather
	// than origin "cli" (allowing the Check A exemption when CLI Get is absent).
	NativeModelOnly bool
}

// CLIOriginProfile encapsulates per-platform origin:"cli" capabilities and
// command templates for mixed-origin gNMI tests. Centralizing the vendor switch
// here keeps test files free of dut.Vendor() calls while honoring deviations
// for all OpenConfig behavior.
type CLIOriginProfile struct {
	Vendor             ondatra.Vendor
	SupportsCLIACL     bool
	SupportsGNMICLIGet bool
	// UseGNMICLIConfigGetForACL reads committed origin:"cli" configuration via
	// gNMI.Get (origin:"cli", elem:[], type:CONFIG, encoding:ASCII) for Check C
	// and extracts the target ACL/filter block (for example, Junos EVO stores
	// gNMI-pushed CLI config in a dynamic namespace exposed via cli/CONFIG).
	UseGNMICLIConfigGetForACL     bool
	ExtractNamedFilterBlock       func(output string, isIPv6 bool, name string) (string, bool)
	UseGetForConfig               bool
	CLIGetLowercasesCommands      bool
	OperationalACLIncludesRemarks bool
	SingleLoopback                bool
	// UseTestVRFForLoopback creates and binds Loopback1's dedicated subinterface
	// inside a temporary L3VRF (GNMI-TEST-VRF) atomically on platforms that
	// permit only one loopback subinterface per routing instance.
	UseTestVRFForLoopback bool
	// UseAlternateCaseAFault selects the required QoS forwarding-group leafref
	// fault in gNMI-1.12.4 Case A on platforms that forbid two loopback
	// subinterfaces in the default routing instance.
	UseAlternateCaseAFault bool
	// CaseAFaultIPv4 / CaseAFaultIPv4Len optionally override the gNMI-1.12.4
	// Case A Loopback2 IPv4 fault address on platforms that permit duplicate /32
	// addresses across distinct loopbacks (default: duplicate Loopback1 IPv4).
	CaseAFaultIPv4            string
	CaseAFaultIPv4Len         uint8
	InterfaceStatusCmd        string
	InterfaceStatusMarkers    []string
	VersionCmd                string
	RestrictedErrorSubstrings []string
	NotFoundSubstrings        []string
	// RequiredInternalErrorSubstring is the structured config-rejection marker
	// that must appear in a gRPC INTERNAL message when
	// deviations.GNMISetMixedOriginInternalError is enabled.
	RequiredInternalErrorSubstring string
	// DisconnectErrorSubstrings lists case-insensitive indicators of transport
	// disconnect or parser unavailability that must reject gRPC INTERNAL even
	// when RequiredInternalErrorSubstring is present.
	DisconnectErrorSubstrings []string
	// ACLOutputIgnorePrefixes lists case-insensitive line prefixes emitted as
	// global banners in ACL show output even when the queried ACL is absent
	// (for example, Arista EOS "Phone ACL bypass: disabled").
	ACLOutputIgnorePrefixes     []string
	ParserProcessName           string
	QoSHandler                  *QoSCLIHandler
	BuildACLCreateCLI           func(name string, rules []ACLRule) string
	BuildACLCommentCLI          func(name string, isIPv6 bool, seq uint32, comment string) string
	BuildACLInvalidCLI          func(name string, isIPv6 bool, seq uint32) string
	BuildACLDeleteCLI           func(name string, isIPv6 bool) string
	BuildACLHeader              func(name string, isIPv6 bool) string
	BuildACLShowCmd             func(name string, isIPv6 bool) string
	BuildACLShowAllCmd          func(isIPv6 bool) string
	BuildACLRunningConfigCmd    func(name string, isIPv6 bool) string
	BuildACLRunningConfigAllCmd func(isIPv6 bool) string
	// MatchACLRule optionally overrides ACLRuleMatchesOutput for platforms
	// whose ACL display format spans multiple lines or uses non-"permit"
	// action keywords (for example, SR Linux flat "action accept" lines).
	MatchACLRule func(output string, rule ACLRule) bool
}

// LookupCLIOriginProfile returns the CLIOriginProfile for dut.
func LookupCLIOriginProfile(dut *ondatra.DUTDevice) CLIOriginProfile {
	return lookupCLIOriginProfileByVendor(dut.Vendor(), dut)
}

func lookupCLIOriginProfileByVendor(vendor ondatra.Vendor, dut *ondatra.DUTDevice) CLIOriginProfile {
	commonRestricted := []string{
		"essential-ops mode",
		"parser_server not available",
		"parser server not available",
		"libparser_openconn",
		"invalid command",
		"invalid input",
		"% invalid",
		"not supported",
		"unsupported",
		"command rejected",
		"degraded",
		"syntax error",
		"unknown command",
		"restricted mode",
		"emergency mode",
	}
	commonNotFound := []string{
		"no such access-list",
		"no such configuration item",
		"no such item",
		"does not exist",
		"not found",
		"no matching",
		"unknown access-list",
		"not configured",
	}
	commonDisconnect := []string{
		"essential-ops mode",
		"parser_server not available",
		"parser server not available",
		"libparser_openconn",
		"parser unavailable",
		"restricted mode",
		"emergency mode",
		"connection refused",
		"connection reset",
		"broken pipe",
		"transport is closing",
		"disconnect",
		"unavailable",
		"timed out",
		"deadline exceeded",
		"unexpected eof",
		"end of file",
		"access-denied",
		"lock-denied",
		"resource-denied",
		"\"error-type\": \"transport\"",
		"\"error-type\":\"transport\"",
	}
	commonMarkers := []string{
		"interface",
		"ip-address",
		"ip address",
		"loopback",
		"mgmt",
		"admin",
		"status",
	}

	switch vendor {
	case ondatra.CISCO:
		return CLIOriginProfile{
			Vendor:             ondatra.CISCO,
			SupportsCLIACL:     true,
			SupportsGNMICLIGet: true,
			UseGetForConfig:    true,
			// IOS-XR gNMI.Get origin:"cli" lowercases elem[0].name before execution
			// while IOS-XR ACL names are case-sensitive, so uppercase ACL lookups
			// query the family list and extract the exact-case stanza.
			CLIGetLowercasesCommands: true,
			// IOS-XR "show access-lists ipv4/ipv6" outputs remark lines directly.
			OperationalACLIncludesRemarks: true,
			// IOS-XR accepts duplicate /32 IPv4 addresses across distinct loopbacks
			// at commit time, so use an RFC 5737 network address (all-zero host bits)
			// on Loopback2 to trigger a schema-valid commit failure in Case A.
			CaseAFaultIPv4:                 "203.0.113.0",
			CaseAFaultIPv4Len:              24,
			InterfaceStatusCmd:             "show ipv4 interface brief",
			InterfaceStatusMarkers:         commonMarkers,
			VersionCmd:                     "show version",
			RestrictedErrorSubstrings:      commonRestricted,
			NotFoundSubstrings:             commonNotFound,
			RequiredInternalErrorSubstring: "cisco-grpc:errors",
			DisconnectErrorSubstrings:      commonDisconnect,
			ParserProcessName:              "parser_server",
			BuildACLCreateCLI:              ciscoACLCreateCLI,
			BuildACLCommentCLI:             ciscoACLCommentCLI,
			BuildACLInvalidCLI:             ciscoACLInvalidCLI,
			BuildACLDeleteCLI:              ciscoACLDeleteCLI,
			BuildACLHeader:                 ciscoACLHeader,
			BuildACLShowCmd:                ciscoACLShowCmd,
			BuildACLShowAllCmd:             ciscoACLShowAllCmd,
			BuildACLRunningConfigCmd:       ciscoACLRunningConfigCmd,
			BuildACLRunningConfigAllCmd:    ciscoACLRunningConfigAllCmd,
		}
	case ondatra.ARISTA:
		return CLIOriginProfile{
			Vendor:                        ondatra.ARISTA,
			SupportsCLIACL:                true,
			SupportsGNMICLIGet:            true,
			OperationalACLIncludesRemarks: true,
			InterfaceStatusCmd:            "show ip interface brief",
			InterfaceStatusMarkers:        commonMarkers,
			VersionCmd:                    "show version",
			RestrictedErrorSubstrings:     commonRestricted,
			NotFoundSubstrings:            commonNotFound,
			ACLOutputIgnorePrefixes:       []string{"phone acl bypass:"},
			QoSHandler:                    aristaQoSCLIHandlerOrNil(dut),
			BuildACLCreateCLI:             aristaACLCreateCLI,
			BuildACLCommentCLI:            aristaACLCommentCLI,
			BuildACLInvalidCLI:            aristaACLInvalidCLI,
			BuildACLDeleteCLI:             aristaACLDeleteCLI,
			BuildACLShowCmd:               aristaACLShowCmd,
			BuildACLRunningConfigCmd:      aristaACLRunningConfigCmd,
		}
	case ondatra.JUNIPER:
		return CLIOriginProfile{
			Vendor:         ondatra.JUNIPER,
			SupportsCLIACL: true,
			// Junos EVO rejects gNMI.Get origin:"cli" with type:ALL (operational
			// show commands), so Check A uses BindingDUT().DialCLI(ctx). Check C
			// reads the gNMI-managed CLI config via gNMI.Get origin:"cli"
			// type:CONFIG (elem:[]), since exec "show configuration" reflects only
			// the baseline namespace rather than the gNMI dynamic namespace.
			SupportsGNMICLIGet:            false,
			UseGNMICLIConfigGetForACL:     true,
			ExtractNamedFilterBlock:       extractJunosFilterBlock,
			UseGetForConfig:               true,
			OperationalACLIncludesRemarks: true,
			SingleLoopback:                true,
			UseTestVRFForLoopback:         true,
			UseAlternateCaseAFault:        true,
			InterfaceStatusCmd:            "show interfaces terse",
			InterfaceStatusMarkers:        commonMarkers,
			VersionCmd:                    "show version",
			RestrictedErrorSubstrings:     commonRestricted,
			NotFoundSubstrings:            commonNotFound,
			BuildACLCreateCLI:             juniperACLCreateCLI,
			BuildACLCommentCLI:            juniperACLCommentCLI,
			BuildACLInvalidCLI:            juniperACLInvalidCLI,
			BuildACLDeleteCLI:             juniperACLDeleteCLI,
			BuildACLShowCmd:               juniperACLShowCmd,
			MatchACLRule:                  juniperACLRuleMatchesOutput,
		}
	case ondatra.NOKIA:
		return CLIOriginProfile{
			Vendor:                        ondatra.NOKIA,
			SupportsCLIACL:                true,
			SupportsGNMICLIGet:            true,
			UseGetForConfig:               true,
			OperationalACLIncludesRemarks: true,
			InterfaceStatusCmd:            "/show interface brief",
			InterfaceStatusMarkers:        []string{"interface", "admin state", "oper state", "oper-state", "admin-state", "ipv4", "loopback", "mgmt"},
			VersionCmd:                    "/info from state system information version",
			RestrictedErrorSubstrings:     commonRestricted,
			NotFoundSubstrings:            commonNotFound,
			QoSHandler:                    nokiaQoSNativeHandler(),
			BuildACLCreateCLI:             nokiaACLCreateCLI,
			BuildACLCommentCLI:            nokiaACLCommentCLI,
			BuildACLInvalidCLI:            nokiaACLInvalidCLI,
			BuildACLDeleteCLI:             nokiaACLDeleteCLI,
			BuildACLShowCmd:               nokiaACLShowCmd,
			BuildACLRunningConfigCmd:      nokiaACLRunningConfigCmd,
			MatchACLRule:                  nokiaACLRuleMatchesOutput,
		}
	default:
		return CLIOriginProfile{
			Vendor:                    vendor,
			RestrictedErrorSubstrings: commonRestricted,
			NotFoundSubstrings:        commonNotFound,
		}
	}
}

func aristaQoSCLIHandlerOrNil(dut *ondatra.DUTDevice) *QoSCLIHandler {
	if dut == nil {
		return nil
	}
	return aristaQoSCLIHandler(dut)
}

const aristaCoppCounterPrefix = "arista-platform-control-plane-traffic-counters:"

// detectAristaPlatformBounded queries the Arista vendor CoPP counter container
// on the existing gnmiClient bounded by timeout (never calling t.Fatal). On any
// error, timeout, empty response, or missing key (for example, on cEOS), it
// returns "" so callers fall back safely to "qos tx-queue 0".
func detectAristaPlatformBounded(ctx context.Context, t testing.TB, gnmiClient gpb.GNMIClient, timeout time.Duration) string {
	t.Helper()
	if gnmiClient == nil {
		return ""
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := gnmiClient.Get(callCtx, &gpb.GetRequest{
		Path: []*gpb.Path{{
			Elem: []*gpb.PathElem{
				{Name: "components"},
				{Name: "component"},
				{Name: "integrated-circuit"},
				{Name: "pipeline-counters"},
				{Name: "control-plane-traffic"},
				{Name: "vendor"},
				{Name: "arista"},
			},
		}},
		Type:     gpb.GetRequest_STATE,
		Encoding: gpb.Encoding_JSON_IETF,
	})
	if err != nil {
		t.Logf("detectAristaPlatformBounded: falling back to %q (gNMI Get failed: %v)", "qos tx-queue 0", err)
		return ""
	}
	for _, n := range resp.GetNotification() {
		for _, u := range n.GetUpdate() {
			raw := u.GetVal().GetJsonIetfVal()
			if len(raw) == 0 {
				continue
			}
			var data map[string]any
			if err := json.Unmarshal(raw, &data); err != nil {
				continue
			}
			for key := range data {
				if strings.HasPrefix(key, aristaCoppCounterPrefix) {
					platform := strings.TrimPrefix(key, aristaCoppCounterPrefix)
					t.Logf("detectAristaPlatformBounded: detected %q platform", platform)
					return platform
				}
			}
		}
	}
	t.Logf("detectAristaPlatformBounded: CoPP platform key not present; falling back to %q", "qos tx-queue 0")
	return ""
}

func aristaQoSCLIHandler(_ *ondatra.DUTDevice) *QoSCLIHandler {
	var (
		cachedTxQueueCmd   string
		savedTCNameLine    string
		savedQueueNameLine string
	)
	txQueueCmdFor := func() string {
		if cachedTxQueueCmd != "" {
			return cachedTxQueueCmd
		}
		cachedTxQueueCmd = "qos tx-queue 0"
		return cachedTxQueueCmd
	}
	return &QoSCLIHandler{
		SnapshotNonOC: func(ctx context.Context, t testing.TB, d *ondatra.DUTDevice, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, timeout time.Duration) error {
			if cachedTxQueueCmd == "" {
				if detectAristaPlatformBounded(ctx, t, gnmiClient, timeout) == "strata" {
					cachedTxQueueCmd = "qos uc-tx-queue 0"
				} else {
					cachedTxQueueCmd = "qos tx-queue 0"
				}
			}
			txCmd := txQueueCmdFor()
			const showCmd = "show running-config section qos"
			var (
				out string
				err error
			)
			if profile.SupportsGNMICLIGet {
				out, err = SendRawCLIShow(ctx, gnmiClient, showCmd, timeout)
			} else {
				var avail bool
				out, avail, err = RunExecCLIWithTimeout(ctx, d, showCmd, timeout)
				if !avail {
					return err
				}
			}
			if err != nil {
				if !IsLivenessGRPCError(err) && !hasRestrictedSubstring(err.Error(), profile) && isNotFoundResult(err, "", profile) {
					return nil
				}
				return fmt.Errorf("snapshot Arista baseline QoS CLI (%q): %w", showCmd, err)
			}
			for _, rawLine := range strings.Split(out, "\n") {
				line := strings.TrimSpace(rawLine)
				if strings.HasPrefix(line, "qos traffic-class 0 name ") {
					if strings.TrimSpace(strings.TrimPrefix(line, "qos traffic-class 0 name ")) != qosForwardingGroupName {
						savedTCNameLine = line
					}
				}
				if strings.HasPrefix(line, txCmd+" name ") {
					if strings.TrimSpace(strings.TrimPrefix(line, txCmd+" name ")) != qosQueueName {
						savedQueueNameLine = line
					}
				}
			}
			return nil
		},
		AddNonOCUpdate: func(batch *ygnmi.SetBatch, groupName, queueName string) error {
			nonOCPath, err := schemaless.NewConfig[string]("", CLIOrigin)
			if err != nil {
				return fmt.Errorf("create CLI ygnmi query: %w", err)
			}
			cfg := fmt.Sprintf("qos traffic-class 0 name %s\n%s name %s", groupName, txQueueCmdFor(), queueName)
			ygnmi.BatchUpdate(batch, nonOCPath, cfg)
			return nil
		},
		CleanupNonOC: func(ctx context.Context, gnmiClient gpb.GNMIClient, groupName, queueName string, timeout time.Duration) error {
			txCmd := txQueueCmdFor()
			tcLine := savedTCNameLine
			if tcLine == "" {
				tcLine = fmt.Sprintf("no qos traffic-class 0 name %s", groupName)
			}
			qLine := savedQueueNameLine
			if qLine == "" {
				qLine = fmt.Sprintf("no %s name %s", txCmd, queueName)
			}
			req, err := helpers.BuildCliConfigRequest(tcLine + "\n" + qLine)
			if err != nil {
				return err
			}
			_, err = SendRawSet(ctx, gnmiClient, req, timeout)
			return err
		},
	}
}

func nokiaQoSNativeHandler() *QoSCLIHandler {
	return &QoSCLIHandler{
		NativeModelOnly: true,
		AddNonOCUpdate: func(batch *ygnmi.SetBatch, _, queueName string) error {
			nonOCPath, err := schemaless.NewConfig[map[string]any]("/qos", "srl_nokia")
			if err != nil {
				return fmt.Errorf("create native srl_nokia ygnmi query: %w", err)
			}
			payload := map[string]any{
				"queues": map[string]any{
					"queue": []map[string]any{
						{
							"name":        queueName,
							"queue-index": 0,
						},
					},
				},
			}
			ygnmi.BatchUpdate(batch, nonOCPath, payload)
			return nil
		},
		CleanupNonOC: func(ctx context.Context, gnmiClient gpb.GNMIClient, _, queueName string, timeout time.Duration) error {
			req := &gpb.SetRequest{
				Delete: []*gpb.Path{{
					Origin: "srl_nokia",
					Elem: []*gpb.PathElem{
						{Name: "qos"},
						{Name: "queues"},
						{Name: "queue", Key: map[string]string{"name": queueName}},
					},
				}},
			}
			_, err := SendRawSet(ctx, gnmiClient, req, timeout)
			if err != nil && IsNotFoundGRPCError(err) {
				return nil
			}
			return err
		},
	}
}

func formatACLDst(rule ACLRule) string {
	if (!rule.IsIPv6 && rule.DstPrefixLen == 32) || (rule.IsIPv6 && rule.DstPrefixLen == 128) {
		return "host " + rule.DstIP
	}
	return fmt.Sprintf("%s/%d", rule.DstIP, rule.DstPrefixLen)
}

func ciscoACLHeader(name string, isIPv6 bool) string {
	if isIPv6 {
		return "ipv6 access-list " + name
	}
	return "ipv4 access-list " + name
}

func ciscoACLCreateCLI(name string, rules []ACLRule) string {
	if len(rules) == 0 {
		return ""
	}
	isIPv6 := rules[0].IsIPv6
	proto := "ipv4"
	if isIPv6 {
		proto = "ipv6"
	}
	var b strings.Builder
	b.WriteString(ciscoACLHeader(name, isIPv6))
	b.WriteByte('\n')
	for _, r := range rules {
		fmt.Fprintf(&b, " %d permit %s %s %s\n", r.Seq, proto, r.SrcPrefix, formatACLDst(r))
	}
	b.WriteString("!\n")
	return b.String()
}

func ciscoACLCommentCLI(name string, isIPv6 bool, seq uint32, comment string) string {
	return fmt.Sprintf("%s\n %d remark %s\n!\n", ciscoACLHeader(name, isIPv6), seq, comment)
}

func ciscoACLInvalidCLI(name string, isIPv6 bool, seq uint32) string {
	return fmt.Sprintf("%s\n %d %s\n!\n", ciscoACLHeader(name, isIPv6), seq, InvalidACLKeyword)
}

func ciscoACLDeleteCLI(name string, isIPv6 bool) string {
	return "no " + ciscoACLHeader(name, isIPv6) + "\n"
}

func ciscoACLShowCmd(name string, isIPv6 bool) string {
	return ciscoACLShowAllCmd(isIPv6) + " " + name
}

func ciscoACLShowAllCmd(isIPv6 bool) string {
	if isIPv6 {
		return "show access-lists ipv6"
	}
	return "show access-lists ipv4"
}

func ciscoACLRunningConfigCmd(name string, isIPv6 bool) string {
	return "show running-config " + ciscoACLHeader(name, isIPv6)
}

func ciscoACLRunningConfigAllCmd(isIPv6 bool) string {
	if isIPv6 {
		return "show running-config ipv6 access-list"
	}
	return "show running-config ipv4 access-list"
}

func aristaACLHeader(name string, isIPv6 bool) string {
	if isIPv6 {
		return "ipv6 access-list " + name
	}
	return "ip access-list " + name
}

func aristaACLCreateCLI(name string, rules []ACLRule) string {
	if len(rules) == 0 {
		return ""
	}
	isIPv6 := rules[0].IsIPv6
	proto := "ip"
	if isIPv6 {
		proto = "ipv6"
	}
	var b strings.Builder
	b.WriteString(aristaACLHeader(name, isIPv6))
	b.WriteByte('\n')
	for _, r := range rules {
		fmt.Fprintf(&b, "   %d permit %s %s %s\n", r.Seq, proto, r.SrcPrefix, formatACLDst(r))
	}
	b.WriteString("!\n")
	return b.String()
}

func aristaACLCommentCLI(name string, isIPv6 bool, seq uint32, comment string) string {
	return fmt.Sprintf("%s\n   %d remark %s\n!\n", aristaACLHeader(name, isIPv6), seq, comment)
}

func aristaACLInvalidCLI(name string, isIPv6 bool, seq uint32) string {
	return fmt.Sprintf("%s\n   %d %s\n!\n", aristaACLHeader(name, isIPv6), seq, InvalidACLKeyword)
}

func aristaACLDeleteCLI(name string, isIPv6 bool) string {
	return "no " + aristaACLHeader(name, isIPv6) + "\n"
}

func aristaACLShowCmd(name string, isIPv6 bool) string {
	if isIPv6 {
		return "show ipv6 access-lists " + name
	}
	return "show ip access-lists " + name
}

func aristaACLRunningConfigCmd(name string, isIPv6 bool) string {
	return "show running-config section " + aristaACLHeader(name, isIPv6)
}

func juniperACLFamily(isIPv6 bool) string {
	if isIPv6 {
		return "inet6"
	}
	return "inet"
}

func juniperACLCreateCLI(name string, rules []ACLRule) string {
	if len(rules) == 0 {
		return ""
	}
	fam := juniperACLFamily(rules[0].IsIPv6)
	var b strings.Builder
	fmt.Fprintf(&b, "firewall {\n  family %s {\n    filter %s {\n", fam, name)
	for _, r := range rules {
		fmt.Fprintf(&b, "      term t%d {\n        from {\n          source-address {\n            %s;\n          }\n          destination-address {\n            %s/%d;\n          }\n        }\n        then accept;\n      }\n",
			r.Seq, r.SrcPrefix, r.DstIP, r.DstPrefixLen)
	}
	b.WriteString("    }\n  }\n}\n")
	return b.String()
}

func juniperACLCommentCLI(name string, isIPv6 bool, seq uint32, comment string) string {
	// Embed the comment tag in a unique non-forwarding term name ("then next term")
	// so every merge commits a real diff and appears verbatim in hierarchical
	// gNMI.Get (origin: "cli", type: CONFIG) output.
	return fmt.Sprintf("firewall {\n  family %s {\n    filter %s {\n      term t%d-%s {\n        then next term;\n      }\n    }\n  }\n}\n",
		juniperACLFamily(isIPv6), name, seq, comment)
}

func juniperACLInvalidCLI(name string, isIPv6 bool, seq uint32) string {
	return fmt.Sprintf("firewall {\n  family %s {\n    filter %s {\n      %d %s;\n    }\n  }\n}\n",
		juniperACLFamily(isIPv6), name, seq, InvalidACLKeyword)
}

func juniperACLDeleteCLI(name string, isIPv6 bool) string {
	return fmt.Sprintf("firewall {\n  family %s {\n    delete: filter %s;\n  }\n}\n",
		juniperACLFamily(isIPv6), name)
}

func juniperACLShowCmd(name string, isIPv6 bool) string {
	return fmt.Sprintf("gNMI.Get(origin:cli, type:CONFIG) firewall family %s filter %s", juniperACLFamily(isIPv6), name)
}

// extractJunosBraceBlock extracts the inner body of the braced block starting
// at openIdx (the index of '{' inside s) through its matching '}'.
func extractJunosBraceBlock(s string, openIdx int) (string, bool) {
	depth := 0
	for i := openIdx; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[openIdx+1 : i], true
			}
		}
	}
	return "", false
}

// findJunosNamedBlock returns the inner body of the first "<keyword> <name> {"
// stanza at brace depth 0 within s.
func findJunosNamedBlock(s, keyword, name string) (string, bool) {
	depth := 0
	lineStart := 0
	for i := 0; i <= len(s); i++ {
		if i < len(s) && s[i] != '\n' {
			continue
		}
		line := s[lineStart:i]
		trimmed := strings.TrimSpace(line)
		if depth == 0 && strings.HasSuffix(trimmed, "{") {
			header := strings.Fields(strings.TrimSuffix(trimmed, "{"))
			if len(header) == 2 && header[0] == keyword && header[1] == name {
				relOpen := strings.IndexByte(line, '{')
				if relOpen >= 0 {
					return extractJunosBraceBlock(s, lineStart+relOpen)
				}
			}
		}
		for j := 0; j < len(line); j++ {
			switch line[j] {
			case '{':
				depth++
			case '}':
				if depth > 0 {
					depth--
				}
			}
		}
		lineStart = i + 1
	}
	return "", false
}

// extractJunosFilterBlock extracts the body of
// "firewall { family <inet|inet6> { filter <name> { ... } } }" from Junos
// hierarchical (curly-brace) CLI configuration output.
func extractJunosFilterBlock(output string, isIPv6 bool, name string) (string, bool) {
	fam := juniperACLFamily(isIPv6)
	depth := 0
	lineStart := 0
	for i := 0; i <= len(output); i++ {
		if i < len(output) && output[i] != '\n' {
			continue
		}
		line := output[lineStart:i]
		trimmed := strings.TrimSpace(line)
		if depth == 0 && strings.HasSuffix(trimmed, "{") {
			header := strings.Fields(strings.TrimSuffix(trimmed, "{"))
			if len(header) == 1 && header[0] == "firewall" {
				relOpen := strings.IndexByte(line, '{')
				if relOpen >= 0 {
					if fwBody, ok := extractJunosBraceBlock(output, lineStart+relOpen); ok {
						if famBody, ok := findJunosNamedBlock(fwBody, "family", fam); ok {
							if filtBody, ok := findJunosNamedBlock(famBody, "filter", name); ok {
								return filtBody, true
							}
						}
					}
				}
			}
		}
		for j := 0; j < len(line); j++ {
			switch line[j] {
			case '{':
				depth++
			case '}':
				if depth > 0 {
					depth--
				}
			}
		}
		lineStart = i + 1
	}
	return "", false
}

// juniperACLRuleMatchesOutput matches a rule inside an extracted Junos
// "filter <name> { ... }" block in hierarchical (curly-brace) CLI format,
// handling both nested address lists ("source-address { <pfx>; }") and
// single-line forms ("source-address <pfx>;", "then accept;" / "then { accept; }").
func juniperACLRuleMatchesOutput(output string, rule ACLRule) bool {
	srcPfx, err := netip.ParsePrefix(rule.SrcPrefix)
	if err != nil {
		return false
	}
	wantSrc := strings.ToLower(srcPfx.Masked().String())
	dstAddr, err := netip.ParseAddr(rule.DstIP)
	if err != nil {
		return false
	}
	wantDst := strings.ToLower(netip.PrefixFrom(dstAddr, int(rule.DstPrefixLen)).Masked().String())
	wantDstHost := strings.ToLower(dstAddr.String())
	isHost := (dstAddr.Is4() && rule.DstPrefixLen == 32) || (dstAddr.Is6() && rule.DstPrefixLen == 128)

	termBody, ok := findJunosNamedBlock(output, "term", fmt.Sprintf("t%d", rule.Seq))
	if !ok {
		return false
	}
	var hasSrc, hasDst, hasAccept bool
	var stack []string
	inContext := func(name string) bool {
		return len(stack) > 0 && stack[len(stack)-1] == name
	}
	for _, rawLine := range strings.Split(termBody, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if trimmed == "}" {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		if strings.HasSuffix(trimmed, "{") {
			hdr := strings.Fields(strings.ToLower(strings.TrimSuffix(trimmed, "{")))
			label := ""
			if len(hdr) > 0 {
				label = hdr[0]
			}
			stack = append(stack, label)
			continue
		}
		stmt := strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
		fields := strings.Fields(strings.ToLower(stmt))
		if len(fields) == 0 {
			continue
		}
		switch {
		case len(fields) == 1 && inContext("source-address"):
			if canonicalPrefixStr(fields[0]) == wantSrc {
				hasSrc = true
			}
		case len(fields) == 1 && inContext("destination-address"):
			if canonicalPrefixStr(fields[0]) == wantDst || (isHost && canonicalAddrStr(fields[0]) == wantDstHost) {
				hasDst = true
			}
		case len(fields) == 2 && fields[0] == "source-address":
			if canonicalPrefixStr(fields[1]) == wantSrc {
				hasSrc = true
			}
		case len(fields) == 2 && fields[0] == "destination-address":
			if canonicalPrefixStr(fields[1]) == wantDst || (isHost && canonicalAddrStr(fields[1]) == wantDstHost) {
				hasDst = true
			}
		case len(fields) == 2 && fields[0] == "then" && fields[1] == "accept":
			hasAccept = true
		case len(fields) == 1 && fields[0] == "accept" && inContext("then"):
			hasAccept = true
		}
	}
	return hasSrc && hasDst && hasAccept
}

func nokiaACLFamily(isIPv6 bool) string {
	if isIPv6 {
		return "ipv6"
	}
	return "ipv4"
}

func nokiaACLCreateCLI(name string, rules []ACLRule) string {
	if len(rules) == 0 {
		return ""
	}
	fam := nokiaACLFamily(rules[0].IsIPv6)
	var b strings.Builder
	for _, r := range rules {
		base := fmt.Sprintf("set / acl acl-filter %s type %s entry %d", name, fam, r.Seq)
		fmt.Fprintf(&b, "%s match %s source-ip prefix %s\n", base, fam, r.SrcPrefix)
		fmt.Fprintf(&b, "%s match %s destination-ip prefix %s/%d\n", base, fam, r.DstIP, r.DstPrefixLen)
		fmt.Fprintf(&b, "%s action accept\n", base)
	}
	return b.String()
}

func nokiaACLCommentCLI(name string, isIPv6 bool, seq uint32, comment string) string {
	return fmt.Sprintf("set / acl acl-filter %s type %s entry %d description %q\n", name, nokiaACLFamily(isIPv6), seq, comment)
}

func nokiaACLInvalidCLI(name string, isIPv6 bool, seq uint32) string {
	return fmt.Sprintf("set / acl acl-filter %s type %s entry %d %s\n", name, nokiaACLFamily(isIPv6), seq, InvalidACLKeyword)
}

func nokiaACLDeleteCLI(name string, isIPv6 bool) string {
	return fmt.Sprintf("delete / acl acl-filter %s type %s\n", name, nokiaACLFamily(isIPv6))
}

func nokiaACLShowCmd(name string, isIPv6 bool) string {
	return fmt.Sprintf("/info flat from state acl acl-filter %s type %s", name, nokiaACLFamily(isIPv6))
}

func nokiaACLRunningConfigCmd(name string, isIPv6 bool) string {
	return fmt.Sprintf("/info flat acl acl-filter %s type %s", name, nokiaACLFamily(isIPv6))
}

// BuildCLIUpdate builds a single origin:"cli" gNMI Update with empty elem path
// and an ascii_val payload.
func BuildCLIUpdate(asciiCfg string) *gpb.Update {
	return &gpb.Update{
		Path: &gpb.Path{
			Origin: CLIOrigin,
			Elem:   []*gpb.PathElem{},
		},
		Val: &gpb.TypedValue{
			Value: &gpb.TypedValue_AsciiVal{
				AsciiVal: asciiCfg,
			},
		},
	}
}

// MarshalOCJSONIETF serializes an OpenConfig ygot.GoStruct to RFC 7951 JSON_IETF.
// PreferShadowPath is enabled because Ondatra/ygnmi OpenConfig structs are
// generated with preferOperationalState and place config paths in shadow-path.
func MarshalOCJSONIETF(v ygot.GoStruct) ([]byte, error) {
	s, err := ygot.EmitJSON(v, &ygot.EmitJSONConfig{
		Format: ygot.RFC7951,
		RFC7951Config: &ygot.RFC7951JSONConfig{
			AppendModuleName: true,
			PreferShadowPath: true,
		},
	})
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// BuildMixedOriginSetRequest constructs a raw gNMI SetRequest containing an
// optional OpenConfig replace (at ocPath with json_ietf_val ocJSON) plus
// separate origin:"cli" entries in SetRequest.Update. Using raw SetRequest
// prevents path deduplication across multiple elem:[] CLI operations.
func BuildMixedOriginSetRequest(ocPath *gpb.Path, ocJSON []byte, extraOCUpdates []*gpb.Update, cliUpdates []string) *gpb.SetRequest {
	req := &gpb.SetRequest{}
	if ocPath != nil {
		req.Replace = append(req.Replace, &gpb.Update{
			Path: ocPath,
			Val: &gpb.TypedValue{
				Value: &gpb.TypedValue_JsonIetfVal{
					JsonIetfVal: ocJSON,
				},
			},
		})
	}
	req.Update = append(req.Update, extraOCUpdates...)
	for _, cfg := range cliUpdates {
		req.Update = append(req.Update, BuildCLIUpdate(cfg))
	}
	return req
}

// ValidateRawSetRequestSafe rejects destructive unscoped gNMI SetRequest
// operations before sending: any Replace or Delete with an empty path.elem
// regardless of origin (including origin:"cli", because empty-path CLI replace
// executes a full-configuration replace on NOSes such as IOS-XR).
func ValidateRawSetRequestSafe(req *gpb.SetRequest) error {
	if req == nil {
		return fmt.Errorf("refusing to send nil gNMI SetRequest")
	}
	for _, d := range req.GetDelete() {
		if len(d.GetElem()) == 0 {
			return fmt.Errorf("refusing to send unscoped gNMI Delete (origin=%q, empty path)", d.GetOrigin())
		}
	}
	for _, r := range req.GetReplace() {
		p := r.GetPath()
		if len(p.GetElem()) == 0 {
			return fmt.Errorf("refusing to send unscoped gNMI Replace (origin=%q, empty path)", p.GetOrigin())
		}
	}
	return nil
}

// DialBoundedGNMIClient dials a raw gNMI client and creates a matching ygnmi
// client using dut.RawAPIs().BindingDUT().DialGNMI bounded by timeout, without
// calling t.Fatalf on failure.
func DialBoundedGNMIClient(ctx context.Context, dut *ondatra.DUTDevice, timeout time.Duration) (gpb.GNMIClient, *ygnmi.Client, error) {
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := dut.RawAPIs().BindingDUT().DialGNMI(callCtx)
	if err != nil {
		return nil, nil, fmt.Errorf("dial gNMI for %s: %w", dut.Name(), err)
	}
	yc, err := ygnmi.NewClient(raw, ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return raw, nil, fmt.Errorf("create ygnmi client for %s: %w", dut.Name(), err)
	}
	return raw, yc, nil
}

// LookupBounded executes a context-bounded, non-fatal ygnmi.Lookup. For config
// queries on targets with profile.UseGetForConfig, it passes ygnmi.WithUseGet()
// (matching Ondatra's useGetForConfig behavior). Over Subscribe ONCE (without
// ygnmi.WithUseGet), ygnmi can swallow context.DeadlineExceeded and return
// (present=false, err=nil), so callCtx.Err() is checked unconditionally before
// returning. A gRPC NOT_FOUND error (with an active context) is returned as an
// absent *ygnmi.Value with nil error.
func LookupBounded[T any](ctx context.Context, yc *ygnmi.Client, q ygnmi.SingletonQuery[T], profile CLIOriginProfile, timeout time.Duration) (*ygnmi.Value[T], error) {
	if yc == nil {
		return &ygnmi.Value[T]{}, fmt.Errorf("nil ygnmi client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var opts []ygnmi.Option
	if profile.UseGetForConfig && !q.IsState() {
		opts = append(opts, ygnmi.WithUseGet())
	}
	v, err := ygnmi.Lookup(callCtx, yc, q, opts...)
	if callCtx.Err() != nil {
		return &ygnmi.Value[T]{}, callCtx.Err()
	}
	if err != nil {
		if IsNotFoundGRPCError(err) {
			return &ygnmi.Value[T]{}, nil
		}
		return &ygnmi.Value[T]{}, err
	}
	if v == nil {
		return &ygnmi.Value[T]{}, nil
	}
	return v, nil
}

// DeleteBounded executes a context-bounded, non-fatal ygnmi.Delete, ignoring
// gRPC NOT_FOUND errors.
func DeleteBounded[T any](ctx context.Context, yc *ygnmi.Client, q ygnmi.ConfigQuery[T], timeout time.Duration) error {
	if yc == nil {
		return fmt.Errorf("nil ygnmi client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := ygnmi.Delete(callCtx, yc, q); err != nil {
		if callCtx.Err() != nil {
			return callCtx.Err()
		}
		if !IsNotFoundGRPCError(err) {
			return err
		}
	}
	return nil
}

// ReplaceBounded executes a context-bounded, non-fatal ygnmi.Replace.
func ReplaceBounded[T any](ctx context.Context, yc *ygnmi.Client, q ygnmi.ConfigQuery[T], val T, timeout time.Duration) error {
	if yc == nil {
		return fmt.Errorf("nil ygnmi client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err := ygnmi.Replace(callCtx, yc, q, val)
	return err
}

// WatchBounded executes a context-bounded, non-fatal ygnmi.Watch STREAM
// subscription until pred returns true, timeout expires, or an error occurs.
func WatchBounded[T any](ctx context.Context, yc *ygnmi.Client, q ygnmi.SingletonQuery[T], timeout time.Duration, pred func(*ygnmi.Value[T]) bool) (*ygnmi.Value[T], error) {
	if yc == nil {
		return &ygnmi.Value[T]{}, fmt.Errorf("nil ygnmi client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	v, err := ygnmi.Watch(callCtx, yc, q, func(v *ygnmi.Value[T]) error {
		if pred(v) {
			return nil
		}
		return ygnmi.Continue
	}).Await()
	if err != nil {
		return v, err
	}
	if callCtx.Err() != nil && (v == nil || !v.IsPresent()) {
		return &ygnmi.Value[T]{}, callCtx.Err()
	}
	return v, nil
}

// SendRawSet executes a raw gNMI Set RPC with the specified deadline after
// verifying it contains no unscoped empty-path replace or delete operations.
func SendRawSet(ctx context.Context, gnmiClient gpb.GNMIClient, req *gpb.SetRequest, timeout time.Duration) (*gpb.SetResponse, error) {
	if err := ValidateRawSetRequestSafe(req); err != nil {
		return nil, err
	}
	if gnmiClient == nil {
		return nil, fmt.Errorf("nil gNMI client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return gnmiClient.Set(callCtx, req)
}

// SendRawCLIConfigGet executes a raw gNMI Get RPC with origin:"cli", empty
// elem path, encoding: ASCII, and type: CONFIG, returning concatenated
// ascii_val output.
func SendRawCLIConfigGet(ctx context.Context, gnmiClient gpb.GNMIClient, timeout time.Duration) (string, error) {
	if gnmiClient == nil {
		return "", fmt.Errorf("nil gNMI client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := &gpb.GetRequest{
		Path: []*gpb.Path{{
			Origin: CLIOrigin,
		}},
		Encoding: gpb.Encoding_ASCII,
		Type:     gpb.GetRequest_CONFIG,
	}
	resp, err := gnmiClient.Get(callCtx, req)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, notif := range resp.GetNotification() {
		for _, upd := range notif.GetUpdate() {
			out.WriteString(upd.GetVal().GetAsciiVal())
		}
	}
	return out.String(), nil
}

// SendRawCLIShow executes a raw gNMI Get RPC with origin:"cli",
// elem[0].name = cmd, encoding: ASCII, and type: ALL, returning concatenated
// ascii_val output.
func SendRawCLIShow(ctx context.Context, gnmiClient gpb.GNMIClient, cmd string, timeout time.Duration) (string, error) {
	if gnmiClient == nil {
		return "", fmt.Errorf("nil gNMI client")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := &gpb.GetRequest{
		Path: []*gpb.Path{{
			Origin: CLIOrigin,
			Elem:   []*gpb.PathElem{{Name: cmd}},
		}},
		Encoding: gpb.Encoding_ASCII,
		Type:     gpb.GetRequest_ALL,
	}
	resp, err := gnmiClient.Get(callCtx, req)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, notif := range resp.GetNotification() {
		for _, upd := range notif.GetUpdate() {
			out.WriteString(upd.GetVal().GetAsciiVal())
		}
	}
	return out.String(), nil
}

func isExecCLIUnsupportedErr(err error, allowNotSupportedText bool) bool {
	if err == nil || IsLivenessGRPCError(err) {
		return false
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "essential-ops") ||
		strings.Contains(lower, "parser_server") ||
		strings.Contains(lower, "libparser_openconn") {
		return false
	}
	if errors.Is(err, errors.ErrUnsupported) {
		return true
	}
	if st, ok := grpcStatusFromError(err); ok {
		if st.Code() == codes.Unimplemented || st.Code() == codes.PermissionDenied {
			return true
		}
	}
	if allowNotSupportedText && strings.Contains(lower, "not supported") {
		return true
	}
	return strings.Contains(lower, "unimplemented") ||
		strings.Contains(lower, "not implemented") ||
		strings.Contains(lower, "permission_denied") ||
		strings.Contains(lower, "not authorized")
}

// RunExecCLIWithTimeout dials and executes cmd over the DUT's exec CLI binding
// (dut.RawAPIs().BindingDUT().DialCLI) bounded by timeout, without calling
// t.Fatalf. It returns available=false only when the binding indicates exec CLI
// is unsupported, unimplemented, or unauthorized by binding policy; transport
// timeouts and device-side CLI failures return available=true with a non-nil
// error so real CLI outages are never masked.
func RunExecCLIWithTimeout(ctx context.Context, dut *ondatra.DUTDevice, cmd string, timeout time.Duration) (output string, available bool, err error) {
	if dut == nil {
		return "", true, fmt.Errorf("exec CLI %q failed: nil DUT", cmd)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cliClient, err := dut.RawAPIs().BindingDUT().DialCLI(callCtx)
	if err != nil {
		if isExecCLIUnsupportedErr(err, true) {
			return "", false, fmt.Errorf("exec CLI transport unsupported/unauthorized by binding: %w", err)
		}
		return "", true, fmt.Errorf("exec CLI dial failed: %w", err)
	}
	res, err := cliClient.RunCommand(callCtx, cmd)
	if err != nil {
		if isExecCLIUnsupportedErr(err, false) {
			return "", false, fmt.Errorf("exec CLI %q unsupported/unauthorized by binding: %w", cmd, err)
		}
		return "", true, fmt.Errorf("exec CLI %q failed: %w", cmd, err)
	}
	if res == nil {
		return "", true, nil
	}
	out := res.Output()
	if errStr := strings.TrimSpace(res.Error()); errStr != "" {
		return out, true, fmt.Errorf("exec CLI %q returned error: %s", cmd, errStr)
	}
	return out, true, nil
}

// DeleteCLIConfigBestEffort sends a single origin:"cli" update carrying
// asciiCfg and ignores NotFound / "not found" errors.
func DeleteCLIConfigBestEffort(ctx context.Context, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, asciiCfg string, timeout time.Duration) error {
	req, err := helpers.BuildCliConfigRequest(asciiCfg)
	if err != nil {
		return err
	}
	_, err = SendRawSet(ctx, gnmiClient, req, timeout)
	if err == nil || (!IsLivenessGRPCError(err) && !hasRestrictedSubstring(err.Error(), profile) && isNotFoundResult(err, "", profile)) {
		return nil
	}
	return err
}

// ValidateCLIOutputHealthy verifies that CLI operational output is non-empty,
// contains no restricted/degraded/parser-unavailable substrings, and (when
// requireMarker is true) includes at least one expected structural marker.
func ValidateCLIOutputHealthy(output string, profile CLIOriginProfile, requireMarker bool) error {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return fmt.Errorf("CLI output is empty")
	}
	lower := strings.ToLower(trimmed)
	for _, bad := range profile.RestrictedErrorSubstrings {
		if strings.Contains(lower, strings.ToLower(bad)) {
			return fmt.Errorf("CLI output indicates restricted/degraded mode or error (%q): %q", bad, truncateForLog(trimmed, 300))
		}
	}
	if requireMarker && len(profile.InterfaceStatusMarkers) > 0 {
		found := false
		for _, m := range profile.InterfaceStatusMarkers {
			if strings.Contains(lower, strings.ToLower(m)) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("CLI output missing expected structural marker (any of %v): %q", profile.InterfaceStatusMarkers, truncateForLog(trimmed, 300))
		}
	}
	return nil
}

// CheckCLIHealth runs Check A (CLI Health Probe): the parser-backed interface
// status command and the software-version command via gNMI.Get origin:"cli"
// (or BindingDUT().DialCLI(ctx) when SupportsGNMICLIGet is false). When
// runExecProbe is true, it also runs the interface status command via
// BindingDUT().DialCLI(ctx) when supported by the binding.
func CheckCLIHealth(ctx context.Context, t testing.TB, dut *ondatra.DUTDevice, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, timeout time.Duration, runExecProbe, allowNativeSkip bool) error {
	t.Helper()
	if profile.InterfaceStatusCmd == "" || profile.VersionCmd == "" {
		if allowNativeSkip {
			t.Logf("Check A skipped: no CLI health commands configured for vendor %v under native-model exemption", profile.Vendor)
			return nil
		}
		return fmt.Errorf("no CLI health probe commands defined for vendor %v", profile.Vendor)
	}

	if profile.SupportsGNMICLIGet && gnmiClient == nil {
		baseErr := fmt.Errorf("gNMI.Get origin:cli unavailable: nil gNMI client")
		if runExecProbe && dut != nil {
			out, avail, err := RunExecCLIWithTimeout(ctx, dut, profile.InterfaceStatusCmd, timeout)
			switch {
			case !avail:
				return fmt.Errorf("%w (fallback exec CLI unsupported/unauthorized: %v)", baseErr, err)
			case err != nil:
				return fmt.Errorf("%w; fallback exec CLI probe %q also failed: %w", baseErr, profile.InterfaceStatusCmd, err)
			default:
				if vErr := ValidateCLIOutputHealthy(out, profile, true); vErr != nil {
					return fmt.Errorf("%w; fallback exec CLI probe %q unhealthy: %w", baseErr, profile.InterfaceStatusCmd, vErr)
				}
				return fmt.Errorf("%w (fallback exec CLI probe %q succeeded)", baseErr, profile.InterfaceStatusCmd)
			}
		}
		return baseErr
	}

	runCmd := func(cmd string, requireMarker bool) error {
		if profile.SupportsGNMICLIGet {
			out, err := SendRawCLIShow(ctx, gnmiClient, cmd, timeout)
			if err != nil {
				return fmt.Errorf("gNMI.Get origin:cli %q failed: %w", cmd, err)
			}
			if err := ValidateCLIOutputHealthy(out, profile, requireMarker); err != nil {
				return fmt.Errorf("gNMI.Get origin:cli %q unhealthy: %w", cmd, err)
			}
			return nil
		}
		out, avail, err := RunExecCLIWithTimeout(ctx, dut, cmd, timeout)
		if !avail {
			if allowNativeSkip {
				t.Logf("Check A skipped for %q: neither gNMI CLI Get nor exec CLI transport available", cmd)
				return nil
			}
			return fmt.Errorf("CLI probe %q cannot execute: %w", cmd, err)
		}
		if err != nil {
			return fmt.Errorf("exec CLI %q failed: %w", cmd, err)
		}
		if err := ValidateCLIOutputHealthy(out, profile, requireMarker); err != nil {
			return fmt.Errorf("exec CLI %q unhealthy: %w", cmd, err)
		}
		return nil
	}

	if err := runCmd(profile.InterfaceStatusCmd, true); err != nil {
		return err
	}
	if err := runCmd(profile.VersionCmd, false); err != nil {
		return err
	}

	if runExecProbe && profile.SupportsGNMICLIGet {
		out, avail, err := RunExecCLIWithTimeout(ctx, dut, profile.InterfaceStatusCmd, timeout)
		if !avail {
			t.Logf("Exec CLI probe skipped (transport not supported or not authorized by binding): %v", err)
			return nil
		}
		if err != nil {
			return fmt.Errorf("exec CLI probe %q failed: %w", profile.InterfaceStatusCmd, err)
		}
		if err := ValidateCLIOutputHealthy(out, profile, true); err != nil {
			return fmt.Errorf("exec CLI probe %q unhealthy: %w", profile.InterfaceStatusCmd, err)
		}
	}
	return nil
}

// ACLCheckSpec configures CheckACL (Check C) for a single ACL.
type ACLCheckSpec struct {
	Name             string
	IsIPv6           bool
	WantAbsent       bool
	WantRules        []ACLRule
	WantSubstrings   []string
	ForbidSubstrings []string
}

// CheckACL executes Check C for one ACL using the platform's operational ACL
// display command. When OperationalACLIncludesRemarks is false, it also checks
// running-config ACL output for WantSubstrings missing from operational output
// or any ForbidSubstrings (in case a platform omits remark lines operationally);
// when OperationalACLIncludesRemarks is true, it falls back to running-config
// only if expected WantSubstrings are missing from operational output.
func CheckACL(ctx context.Context, dut *ondatra.DUTDevice, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, spec ACLCheckSpec, timeout time.Duration) error {
	if profile.BuildACLShowCmd == nil {
		return fmt.Errorf("no ACL show command configured for vendor %v", profile.Vendor)
	}
	query := func(cmd string) (string, error) {
		if profile.UseGNMICLIConfigGetForACL {
			return SendRawCLIConfigGet(ctx, gnmiClient, timeout)
		}
		if profile.SupportsGNMICLIGet {
			return SendRawCLIShow(ctx, gnmiClient, cmd, timeout)
		}
		out, avail, err := RunExecCLIWithTimeout(ctx, dut, cmd, timeout)
		if !avail {
			return "", fmt.Errorf("ACL show %q unavailable: %w", cmd, err)
		}
		return out, err
	}

	useAllACLs := profile.SupportsGNMICLIGet && profile.CLIGetLowercasesCommands &&
		spec.Name != strings.ToLower(spec.Name) &&
		profile.BuildACLShowAllCmd != nil && profile.BuildACLHeader != nil
	showCmd := profile.BuildACLShowCmd(spec.Name, spec.IsIPv6)
	if useAllACLs {
		showCmd = profile.BuildACLShowAllCmd(spec.IsIPv6)
	}
	rawOut, err := query(showCmd)
	if err != nil {
		if spec.WantAbsent && !IsLivenessGRPCError(err) && !hasRestrictedSubstring(err.Error(), profile) && isNotFoundResult(err, "", profile) {
			return nil
		}
		return fmt.Errorf("Check C %q failed: %w", showCmd, err)
	}
	var (
		out      string
		notFound bool
	)
	if profile.ExtractNamedFilterBlock != nil {
		if bad, found := findRestrictedInTopLevel(rawOut, profile); found {
			return fmt.Errorf("Check C %q returned restricted/error output (%q): %q", showCmd, bad, truncateForLog(rawOut, 300))
		}
		block, found := profile.ExtractNamedFilterBlock(rawOut, spec.IsIPv6, spec.Name)
		if !found {
			notFound = true
		} else {
			if bad, rFound := findRestrictedSubstring(block, profile); rFound {
				return fmt.Errorf("Check C %q ACL %q returned restricted/error output (%q): %q", showCmd, spec.Name, bad, truncateForLog(block, 300))
			}
			out = block
		}
	} else if useAllACLs {
		// Check non-indented lines first so parser/restricted-mode errors are caught
		// without false-matching remarks inside unrelated baseline ACLs.
		if bad, found := findRestrictedInTopLevel(rawOut, profile); found {
			return fmt.Errorf("Check C %q returned restricted/error output (%q): %q", showCmd, bad, truncateForLog(rawOut, 300))
		}
		block, found := ExtractNamedACLBlock(rawOut, profile.BuildACLHeader(spec.Name, spec.IsIPv6))
		if !found {
			notFound = true
		} else {
			if bad, rFound := findRestrictedSubstring(block, profile); rFound {
				return fmt.Errorf("Check C %q ACL %q returned restricted/error output (%q): %q", showCmd, spec.Name, bad, truncateForLog(block, 300))
			}
			out = block
		}
	} else {
		// Reject restricted/parser errors before treating output as absent.
		if bad, found := findRestrictedSubstring(rawOut, profile); found {
			return fmt.Errorf("Check C %q returned restricted/error output (%q): %q", showCmd, bad, truncateForLog(rawOut, 300))
		}
		out = stripIgnoredLinePrefixes(rawOut, profile.ACLOutputIgnorePrefixes)
		notFound = isNotFoundResult(nil, out, profile)
	}
	if spec.WantAbsent {
		if strings.TrimSpace(out) == "" || notFound {
			return nil
		}
		return fmt.Errorf("Check C expected ACL %q to be absent, got output: %q", spec.Name, truncateForLog(out, 300))
	}
	if strings.TrimSpace(out) == "" || notFound {
		return fmt.Errorf("Check C expected ACL %q to exist, got empty/not-found output: %q", spec.Name, truncateForLog(rawOut, 300))
	}

	ruleMatcher := profile.MatchACLRule
	if ruleMatcher == nil {
		ruleMatcher = ACLRuleMatchesOutput
	}
	for _, r := range spec.WantRules {
		if !ruleMatcher(out, r) {
			return fmt.Errorf("Check C ACL %q missing expected rule seq=%d %s -> %s/%d; output: %q",
				spec.Name, r.Seq, r.SrcPrefix, r.DstIP, r.DstPrefixLen, truncateForLog(out, 400))
		}
	}

	var missingSubs []string
	for _, sub := range spec.WantSubstrings {
		if !strings.Contains(out, sub) {
			missingSubs = append(missingSubs, sub)
		}
	}
	runCfgOut := ""
	needRunCfg := !profile.OperationalACLIncludesRemarks && (len(missingSubs) > 0 || len(spec.ForbidSubstrings) > 0)
	if needRunCfg && (profile.BuildACLRunningConfigCmd != nil || (useAllACLs && profile.BuildACLRunningConfigAllCmd != nil)) {
		rcCmd := ""
		rcUseAll := false
		if useAllACLs && profile.BuildACLRunningConfigAllCmd != nil {
			rcCmd = profile.BuildACLRunningConfigAllCmd(spec.IsIPv6)
			rcUseAll = true
		} else if profile.BuildACLRunningConfigCmd != nil {
			rcCmd = profile.BuildACLRunningConfigCmd(spec.Name, spec.IsIPv6)
		}
		rcRaw, rcErr := query(rcCmd)
		if rcErr != nil {
			return fmt.Errorf("Check C running-config fallback %q failed: %w", rcCmd, rcErr)
		}
		if rcUseAll {
			if bad, found := findRestrictedInTopLevel(rcRaw, profile); found {
				return fmt.Errorf("Check C running-config fallback %q returned restricted/error output (%q): %q", rcCmd, bad, truncateForLog(rcRaw, 300))
			}
			if block, found := ExtractNamedACLBlock(rcRaw, profile.BuildACLHeader(spec.Name, spec.IsIPv6)); found {
				if bad, rFound := findRestrictedSubstring(block, profile); rFound {
					return fmt.Errorf("Check C running-config fallback %q ACL %q returned restricted/error output (%q): %q", rcCmd, spec.Name, bad, truncateForLog(block, 300))
				}
				runCfgOut = block
			}
		} else {
			if bad, found := findRestrictedSubstring(rcRaw, profile); found {
				return fmt.Errorf("Check C running-config fallback %q returned restricted/error output (%q): %q", rcCmd, bad, truncateForLog(rcRaw, 300))
			}
			runCfgOut = rcRaw
		}
		if len(missingSubs) > 0 {
			var stillMissing []string
			for _, sub := range missingSubs {
				if !strings.Contains(runCfgOut, sub) {
					stillMissing = append(stillMissing, sub)
				}
			}
			missingSubs = stillMissing
		}
	}
	if len(missingSubs) > 0 {
		return fmt.Errorf("Check C ACL %q missing expected substring(s) %v; output: %q",
			spec.Name, missingSubs, truncateForLog(out, 400))
	}

	for _, forbid := range spec.ForbidSubstrings {
		if strings.Contains(out, forbid) {
			return fmt.Errorf("Check C ACL %q unexpectedly contains forbidden substring %q", spec.Name, forbid)
		}
		if runCfgOut != "" && strings.Contains(runCfgOut, forbid) {
			return fmt.Errorf("Check C ACL %q running-config unexpectedly contains forbidden substring %q", spec.Name, forbid)
		}
	}
	return nil
}

// ACLRuleMatchesOutput matches rule against CLI ACL output while normalizing
// canonical platform display forms (host <ip> vs /32 or /128, CIDR vs IPv4
// wildcard/netmask, and compressed IPv6).
func ACLRuleMatchesOutput(output string, rule ACLRule) bool {
	srcTokens := prefixDisplayTokens(rule.SrcPrefix)
	dstTokens := dstDisplayTokens(rule.DstIP, rule.DstPrefixLen)
	seqStr := strconv.FormatUint(uint64(rule.Seq), 10)

	for _, rawLine := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.ToLower(rawLine))
		if len(fields) < 4 {
			continue
		}
		hasSeq := false
		hasPermit := false
		for _, f := range fields {
			if f == seqStr {
				hasSeq = true
			}
			if f == "permit" {
				hasPermit = true
			}
		}
		if !hasSeq || !hasPermit {
			continue
		}
		normalized := strings.Join(fields, " ")
		if containsAnyToken(normalized, srcTokens) && containsAnyToken(normalized, dstTokens) {
			return true
		}
	}
	return false
}

func prefixDisplayTokens(cidr string) []string {
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return []string{strings.ToLower(cidr)}
	}
	p = p.Masked()
	tokens := []string{strings.ToLower(p.String())}
	if p.Addr().Is4() {
		bits := p.Bits()
		var mask uint32
		if bits > 0 {
			mask = ^uint32(0) << (32 - bits)
		}
		wild := ^mask
		a := p.Addr().String()
		tokens = append(tokens,
			fmt.Sprintf("%s %d.%d.%d.%d", a, byte(wild>>24), byte(wild>>16), byte(wild>>8), byte(wild)),
			fmt.Sprintf("%s %d.%d.%d.%d", a, byte(mask>>24), byte(mask>>16), byte(mask>>8), byte(mask)),
		)
	}
	return tokens
}

func dstDisplayTokens(ipStr string, prefixLen uint8) []string {
	addr, err := netip.ParseAddr(ipStr)
	if err != nil {
		return []string{strings.ToLower(ipStr)}
	}
	canon := strings.ToLower(addr.String())
	tokens := []string{fmt.Sprintf("%s/%d", canon, prefixLen)}
	if (addr.Is4() && prefixLen == 32) || (addr.Is6() && prefixLen == 128) {
		tokens = append(tokens, "host "+canon, canon)
	}
	return tokens
}

func containsAnyToken(normalizedLine string, tokens []string) bool {
	padded := " " + normalizedLine + " "
	for _, tok := range tokens {
		if strings.Contains(padded, " "+tok+" ") {
			return true
		}
	}
	return false
}

func nokiaACLRuleMatchesOutput(output string, rule ACLRule) bool {
	fam := nokiaACLFamily(rule.IsIPv6)
	entryMarker := fmt.Sprintf(" entry %d ", rule.Seq)
	typeMarker := " type " + fam + " "

	srcPfx, err := netip.ParsePrefix(rule.SrcPrefix)
	if err != nil {
		return false
	}
	srcPfx = srcPfx.Masked()
	wantSrcCIDR := strings.ToLower(srcPfx.String())
	wantSrcAddr := strings.ToLower(srcPfx.Addr().String())
	wantSrcMask := prefixToMaskString(srcPfx.Bits(), srcPfx.Addr().Is6())

	dstAddr, err := netip.ParseAddr(rule.DstIP)
	if err != nil {
		return false
	}
	dstPfx := netip.PrefixFrom(dstAddr, int(rule.DstPrefixLen)).Masked()
	wantDstCIDR := strings.ToLower(dstPfx.String())
	wantDstAddr := strings.ToLower(dstPfx.Addr().String())
	wantDstMask := prefixToMaskString(dstPfx.Bits(), dstPfx.Addr().Is6())

	var hasSrcPrefix, hasSrcAddr, hasSrcMask, hasDstPrefix, hasDstAddr, hasDstMask, hasAccept bool
	for _, rawLine := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.ToLower(rawLine))
		if len(fields) < 6 {
			continue
		}
		norm := " " + strings.Join(fields, " ") + " "
		if !strings.Contains(norm, typeMarker) || !strings.Contains(norm, entryMarker) {
			continue
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "source-ip", "prefix"); ok && canonicalPrefixStr(tok) == wantSrcCIDR {
			hasSrcPrefix = true
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "source-ip", "address"); ok && canonicalAddrStr(tok) == wantSrcAddr {
			hasSrcAddr = true
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "source-ip", "mask"); ok && wantSrcMask != "" && canonicalAddrStr(tok) == wantSrcMask {
			hasSrcMask = true
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "destination-ip", "prefix"); ok && canonicalPrefixStr(tok) == wantDstCIDR {
			hasDstPrefix = true
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "destination-ip", "address"); ok && canonicalAddrStr(tok) == wantDstAddr {
			hasDstAddr = true
		}
		if tok, ok := tokenAfterPhrase(fields, "match", fam, "destination-ip", "mask"); ok && wantDstMask != "" && canonicalAddrStr(tok) == wantDstMask {
			hasDstMask = true
		}
		if strings.Contains(norm, " action accept ") {
			hasAccept = true
		}
	}
	return (hasSrcPrefix || (hasSrcAddr && hasSrcMask)) && (hasDstPrefix || (hasDstAddr && hasDstMask)) && hasAccept
}

func prefixToMaskString(bits int, isV6 bool) string {
	total := 32
	if isV6 {
		total = 128
	}
	if bits < 0 || bits > total {
		return ""
	}
	var b [16]byte
	for i := 0; i < bits; i++ {
		b[i/8] |= 1 << (7 - uint(i%8))
	}
	if isV6 {
		return strings.ToLower(netip.AddrFrom16(b).String())
	}
	return netip.AddrFrom4([4]byte{b[0], b[1], b[2], b[3]}).String()
}

func tokenAfterPhrase(fields []string, phrase ...string) (string, bool) {
	if len(phrase) == 0 || len(fields) <= len(phrase) {
		return "", false
	}
	for i := 0; i <= len(fields)-len(phrase)-1; i++ {
		matched := true
		for j, w := range phrase {
			if fields[i+j] != w {
				matched = false
				break
			}
		}
		if matched {
			return fields[i+len(phrase)], true
		}
	}
	return "", false
}

func canonicalPrefixStr(s string) string {
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return strings.ToLower(s)
	}
	return strings.ToLower(p.Masked().String())
}

func canonicalAddrStr(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil {
		return strings.ToLower(s)
	}
	return strings.ToLower(a.String())
}

func grpcStatusFromError(err error) (*status.Status, bool) {
	if err == nil {
		return nil, false
	}
	var se interface{ GRPCStatus() *status.Status }
	if errors.As(err, &se) {
		return se.GRPCStatus(), true
	}
	return nil, false
}

// IsNotFoundGRPCError reports whether err (including wrapped errors) is a gRPC
// NOT_FOUND error.
func IsNotFoundGRPCError(err error) bool {
	st, ok := grpcStatusFromError(err)
	return ok && st.Code() == codes.NotFound
}

// IsUnavailableGRPCError reports whether err (including wrapped errors) is a
// gRPC UNAVAILABLE error indicating the DUT transport is unreachable.
func IsUnavailableGRPCError(err error) bool {
	st, ok := grpcStatusFromError(err)
	return ok && st.Code() == codes.Unavailable
}

// IsLivenessGRPCError reports whether err (including wrapped errors) is a gRPC
// UNAVAILABLE, gRPC DEADLINE_EXCEEDED, or context.DeadlineExceeded error
// indicating a transport/liveness problem.
func IsLivenessGRPCError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	st, ok := grpcStatusFromError(err)
	if !ok {
		return false
	}
	c := st.Code()
	return c == codes.Unavailable || c == codes.DeadlineExceeded
}

// ValidateRejectedGRPCError verifies that err is an expected config-rejection
// error whose gRPC status code appears in allowed. It always returns a non-nil
// error for nil (OK), non-status errors, UNKNOWN, or transport, auth, and
// liveness codes. When allowStructuredInternal is true (gated by
// deviations.GNMISetMixedOriginInternalError), codes.Internal is accepted only
// if the error message is non-empty, contains requiredInternalMarker, and
// contains none of forbiddenInternalSubstrings (case-insensitive); in that case
// the returned boolean is true.
func ValidateRejectedGRPCError(err error, allowed []codes.Code, allowStructuredInternal bool, requiredInternalMarker string, forbiddenInternalSubstrings []string) (bool, error) {
	if err == nil {
		return false, fmt.Errorf("expected rejected RPC, got OK")
	}
	st, ok := grpcStatusFromError(err)
	if !ok {
		return false, fmt.Errorf("expected gRPC status error, got non-status error: %w", err)
	}
	c := st.Code()
	if c == codes.Internal && allowStructuredInternal {
		msg := strings.TrimSpace(st.Message())
		if msg == "" || requiredInternalMarker == "" || !strings.Contains(msg, requiredInternalMarker) {
			return false, fmt.Errorf("disallowed gRPC status Internal (missing required marker %q): %s", requiredInternalMarker, st.Message())
		}
		lower := strings.ToLower(msg)
		for _, sub := range forbiddenInternalSubstrings {
			if sub != "" && strings.Contains(lower, strings.ToLower(sub)) {
				return false, fmt.Errorf("disallowed gRPC status Internal (contains disconnect/parser-unavailable indicator %q): %s", sub, st.Message())
			}
		}
		return true, nil
	}
	switch c {
	case codes.OK, codes.Unknown, codes.Internal, codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.Unauthenticated, codes.PermissionDenied:
		return false, fmt.Errorf("disallowed gRPC status %s (OK/UNKNOWN/INTERNAL/liveness/auth): %s", c, st.Message())
	}
	for _, a := range allowed {
		if c == a {
			return false, nil
		}
	}
	return false, fmt.Errorf("unaccepted gRPC status %s (want one of %v): %s", c, allowed, st.Message())
}

// ExtractNamedACLBlock extracts the exact-case stanza starting at a
// non-indented header line (such as "ipv4 access-list GNMI-TEST-LOOPBACK-V4")
// through the indented lines immediately following it.
func ExtractNamedACLBlock(output, header string) (string, bool) {
	var block []string
	inBlock := false
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimRight(raw, "\r")
		if !inBlock {
			if len(line) > 0 && line[0] != ' ' && line[0] != '\t' && strings.TrimSpace(line) == header {
				inBlock = true
				block = append(block, line)
			}
			continue
		}
		if line == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			break
		}
		block = append(block, line)
	}
	if !inBlock {
		return "", false
	}
	return strings.Join(block, "\n") + "\n", true
}

func findRestrictedInTopLevel(output string, profile CLIOriginProfile) (string, bool) {
	for _, raw := range strings.Split(output, "\n") {
		if raw == "" || raw[0] == ' ' || raw[0] == '\t' {
			continue
		}
		if bad, found := findRestrictedSubstring(raw, profile); found {
			return bad, true
		}
	}
	return "", false
}

func findRestrictedSubstring(s string, profile CLIOriginProfile) (string, bool) {
	lower := strings.ToLower(s)
	for _, bad := range profile.RestrictedErrorSubstrings {
		if strings.Contains(lower, strings.ToLower(bad)) {
			return bad, true
		}
	}
	return "", false
}

func hasRestrictedSubstring(s string, profile CLIOriginProfile) bool {
	_, found := findRestrictedSubstring(s, profile)
	return found
}

func isNotFoundResult(err error, output string, profile CLIOriginProfile) bool {
	if err != nil {
		if st, ok := grpcStatusFromError(err); ok && st.Code() == codes.NotFound {
			return true
		}
		lowerErr := strings.ToLower(err.Error())
		for _, nf := range profile.NotFoundSubstrings {
			if strings.Contains(lowerErr, strings.ToLower(nf)) {
				return true
			}
		}
	}
	lowerOut := strings.ToLower(output)
	for _, nf := range profile.NotFoundSubstrings {
		if strings.Contains(lowerOut, strings.ToLower(nf)) {
			return true
		}
	}
	return false
}

func stripIgnoredLinePrefixes(output string, prefixes []string) string {
	if len(prefixes) == 0 {
		return output
	}
	var kept []string
	for _, raw := range strings.Split(output, "\n") {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		skip := false
		for _, pfx := range prefixes {
			if strings.HasPrefix(trimmed, strings.ToLower(pfx)) {
				skip = true
				break
			}
		}
		if !skip {
			kept = append(kept, raw)
		}
	}
	return strings.Join(kept, "\n")
}

func truncateForLog(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "...(truncated)"
}
