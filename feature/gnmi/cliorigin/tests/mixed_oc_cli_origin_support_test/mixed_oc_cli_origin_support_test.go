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
	"flag"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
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

	// Accepted rejection codes in gNMI-1.12.4 Cases A and B. UNKNOWN and
	// INTERNAL are rejected (no active INTERNAL deviation is enabled in code).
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

			// Step 4: Optional informational parser process logging at i=1 and final iteration.
			if i == 1 || isLast {
				logParserProcessInfo(ctx, t, yc, profile, fmt.Sprintf("gNMI-1.12.3 iter %d", i))
			}
			if i == 1 || i%5 == 0 || isLast {
				t.Logf("gNMI-1.12.3: completed iteration %d/%d", i, *validIterations)
			}
		}
		completed = true
		t.Logf("gNMI-1.12.3: all %d mixed-origin and %d CLI-only iterations passed", *validIterations, *validIterations)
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

			req := BuildMixedOriginSetRequest(caseAFaultPath, caseAFaultJSON, extraOC, []string{cliV4, cliV6})
			_, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout)
			if vErr := ValidateRejectedGRPCError(err, rollbackAllowedCodes); vErr != nil {
				if err == nil || IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.4 Case A iter %d: %v", i, vErr)
				}
				t.Fatalf("gNMI-1.12.4 Case A iter %d: %v", i, vErr)
			}
			if i == 1 {
				t.Logf("gNMI-1.12.4 Case A iter 1 rejected as expected: %v", err)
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

			req := BuildMixedOriginSetRequest(lo1.ocPath(), lo1CanaryJSON, nil, []string{cliV6Valid, cliV4Invalid})
			_, err := SendRawSet(ctx, rawGNMI, req, rpcTimeout)
			if vErr := ValidateRejectedGRPCError(err, rollbackAllowedCodes); vErr != nil {
				if err == nil || IsLivenessGRPCError(err) {
					failFast(t, "gNMI-1.12.4 Case B iter %d: %v", i, vErr)
				}
				t.Fatalf("gNMI-1.12.4 Case B iter %d: %v", i, vErr)
			}
			if i == 1 {
				t.Logf("gNMI-1.12.4 Case B iter 1 rejected as expected: %v", err)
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
		} else {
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
