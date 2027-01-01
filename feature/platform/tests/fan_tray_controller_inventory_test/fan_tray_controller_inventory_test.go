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

// Package fan_tray_controller_inventory_test implements PLT-1.4: Fan Tray
// Controller Inventory Consistency. See README.md in this directory.
//
// The test is read-only. It issues at most one gNMI Subscribe RPC with mode
// ONCE and makes no configuration or operational change to the DUT: no gNMI
// Set, no gNOI, no STREAM or POLL subscription and no CLI. There is no state
// to restore for any outcome.
package fan_tray_controller_inventory_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/fptest"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// rpcTimeout is the README test constant `rpc_timeout`: the upper bound for the
// single gNMI Subscribe with mode ONCE for /components/component[name=*], from
// the request until the sync_response. Large modular chassis can need more than
// two minutes to return and decode the full inventory.
const rpcTimeout = 300 * time.Second

// Result strings R1 to R3 and log strings L1 to L3, defined once in the README
// section "Result strings" and reused verbatim.
const (
	// R1, Failed.
	fmtR1EmptyPositions = "FAN_TRAY_CONTROLLER positions reported as empty: %d [%s]"
	// R2, Failed. The argument is one of the reasons below.
	fmtR2NotVerified = "component inventory not verified: %s"
	// R3, Passed.
	fmtR3Pass = "FAN_TRAY_CONTROLLER components: %d reported, none empty"
	// L1, log.
	fmtL1Component = "FAN_TRAY_CONTROLLER component: %s"
	// L2, log.
	fmtL2FanTrays = "FAN_TRAY components: populated %d [%s], empty %d [%s]"
	// L3, log.
	fmtL3Noncompliant = "noncompliant data not used by the verdict: %d errors, first: %s"

	// R2 reasons, in the order in which Setup step 2 evaluates them.
	fmtReasonTimeout        = "timeout after %ds"
	fmtReasonSubscribeError = "subscribe error: %v"
	reasonNoSyncResponse    = "stream closed without sync_response"
	fmtReasonDecodeError    = "schema decode error at %s: %v"
	reasonNoComponents      = "no components returned"
	reasonNoTypeReporting   = "no component reports state/type"
)

// componentRecord is the subset of one /components/component entry that
// PLT-1.4 evaluates.
type componentRecord struct {
	// name is /components/component/state/name, or the list key name when the
	// DUT does not report the state/name leaf.
	name string
	// typ is /components/component/state/type; nil when not reported.
	typ oc.Component_Type_Union
	// empty is /components/component/state/empty; nil when not reported.
	empty *bool
}

// hasType reports whether the component reports /components/component/state/type.
// An UNSET identity value is treated the same as an absent leaf.
func (r componentRecord) hasType() bool {
	switch r.typ {
	case nil, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_UNSET, oc.PlatformTypes_OPENCONFIG_SOFTWARE_COMPONENT_UNSET:
		return false
	default:
		return true
	}
}

// emptyText renders {empty} for L1: "true" or "false" as reported, or
// "false (absent)" when the DUT does not report the leaf.
func (r componentRecord) emptyText() string {
	if r.empty == nil {
		return "false (absent)"
	}
	return fmt.Sprintf("%t", *r.empty)
}

// isEmpty applies the YANG default of /components/component/state/empty
// (false) when the leaf is absent.
func (r componentRecord) isEmpty() bool {
	return r.empty != nil && *r.empty
}

// describe renders "{name} (empty={empty})", as used in L1.
func (r componentRecord) describe() string {
	return fmt.Sprintf("%s (empty=%s)", r.name, r.emptyText())
}

// syncRecorder wraps the gNMI client given to ygnmi and records whether the
// Subscribe stream delivered a sync_response, and the first receive error other
// than io.EOF. ygnmi treats a ONCE stream that closes without a sync_response,
// or that ends with DEADLINE_EXCEEDED from the client or the DUT, as complete
// and returns the data received so far without an error, so Setup step 2
// checks gotSync and recvErr instead.
type syncRecorder struct {
	gpb.GNMIClient
	gotSync bool
	recvErr error
}

// Subscribe opens the Subscribe stream and wraps it to record the
// sync_response.
func (c *syncRecorder) Subscribe(ctx context.Context, opts ...grpc.CallOption) (gpb.GNMI_SubscribeClient, error) {
	s, err := c.GNMIClient.Subscribe(ctx, opts...)
	if err != nil {
		return nil, err
	}
	return &syncStream{GNMI_SubscribeClient: s, rec: c}, nil
}

// syncStream is the Subscribe stream returned by syncRecorder.
type syncStream struct {
	gpb.GNMI_SubscribeClient
	rec *syncRecorder
}

// Recv receives one response and records whether it is the sync_response, or
// the first receive error other than io.EOF.
func (s *syncStream) Recv() (*gpb.SubscribeResponse, error) {
	resp, err := s.GNMI_SubscribeClient.Recv()
	switch {
	case err == nil && resp.GetSyncResponse():
		s.rec.gotSync = true
	case err != nil && !errors.Is(err, io.EOF) && s.rec.recvErr == nil:
		s.rec.recvErr = err
	}
	return resp, err
}

// streamFailureReason implements the first three conditions of Setup step 2.
// It returns the R2 reason, or "" when the stream completed with a
// sync_response. err is the error returned by ygnmi, or the receive error that
// ygnmi did not return (see readInventory), ctxErr is the error of
// the request context, and gotSync reports whether a sync_response was
// received. The gRPC status is extracted with errors.As so that wrapped errors
// are classified correctly.
func streamFailureReason(err, ctxErr error, gotSync bool) string {
	var st *status.Status
	var se interface{ GRPCStatus() *status.Status }
	if errors.As(err, &se) {
		st = se.GRPCStatus()
	}
	// The timeout is checked before any other error so that it is never
	// reported as a generic subscribe error. ygnmi returns no error when the
	// deadline is reached before the sync_response, so the context is checked
	// too.
	if errors.Is(err, context.DeadlineExceeded) || (st != nil && st.Code() == codes.DeadlineExceeded) ||
		(!gotSync && errors.Is(ctxErr, context.DeadlineExceeded)) {
		return fmt.Sprintf(fmtReasonTimeout, int(rpcTimeout.Seconds()))
	}
	if err != nil {
		return fmt.Sprintf(fmtReasonSubscribeError, err)
	}
	if !gotSync {
		return reasonNoSyncResponse
	}
	return ""
}

// verdictLeaf returns "name", "type" or "empty" when p is exactly
// /components/component/state/{name,type,empty}, and "" otherwise. Leaves
// deeper in the tree that also end in state/name, such as integrated-circuit
// sub-entries, are not verdict leaves.
func verdictLeaf(p *gpb.Path) string {
	e := p.GetElem()
	if len(e) != 4 || e[0].GetName() != "components" || e[1].GetName() != "component" || e[2].GetName() != "state" {
		return ""
	}
	switch leaf := e[3].GetName(); leaf {
	case "name", "type", "empty":
		return leaf
	default:
		return ""
	}
}

// hasWireType reports whether v has the gNMI value type of the verdict leaf:
// a string value for state/name and state/type, a boolean value for
// state/empty.
func hasWireType(leaf string, v *gpb.TypedValue) bool {
	if leaf == "empty" {
		_, ok := v.GetValue().(*gpb.TypedValue_BoolVal)
		return ok
	}
	_, ok := v.GetValue().(*gpb.TypedValue_StringVal)
	return ok
}

// namesFanTrayController reports whether a state/type value names
// FAN_TRAY_CONTROLLER, with or without a module prefix.
func namesFanTrayController(v *gpb.TypedValue) bool {
	s := v.GetStringVal()
	if i := strings.LastIndex(s, ":"); i >= 0 {
		s = s[i+1:]
	}
	return s == "FAN_TRAY_CONTROLLER"
}

// isVerdictDecodeError implements the decode error scope of Setup step 2. A
// decode error fails the test when it is on a verdict leaf and is either a
// wire-type error on any component, or a FAN_TRAY_CONTROLLER error: any
// verdict leaf of a component whose state/type is FAN_TRAY_CONTROLLER, or a
// state/type value that names FAN_TRAY_CONTROLLER. Every other decode error is
// logged with L3.
func isVerdictDecodeError(te *ygnmi.TelemetryError, isFanTrayController bool) bool {
	leaf := verdictLeaf(te.Path)
	switch {
	case leaf == "":
		return false
	case te.Value != nil && !hasWireType(leaf, te.Value):
		return true
	case isFanTrayController:
		return true
	default:
		return leaf == "type" && namesFanTrayController(te.Value)
	}
}

// telemetryErrors returns the path and type errors of ce.
func telemetryErrors(ce *ygnmi.ComplianceErrors) []*ygnmi.TelemetryError {
	if ce == nil {
		return nil
	}
	var out []*ygnmi.TelemetryError
	for _, te := range slices.Concat(ce.PathErrors, ce.TypeErrors) {
		if te != nil {
			out = append(out, te)
		}
	}
	return out
}

// isFanTrayControllerValue reports whether the decoded component of v has
// state/type FAN_TRAY_CONTROLLER.
func isFanTrayControllerValue(v *ygnmi.Value[*oc.Component]) bool {
	c, ok := v.Val()
	return ok && c != nil && c.GetType() == oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN_TRAY_CONTROLLER
}

// decodeErrorReason returns "schema decode error at {path}: {err}" for the
// first decode error in scope of Setup step 2 (isVerdictDecodeError), or ""
// when there is none. For a non-leaf query, ygnmi reports decode failures in
// ComplianceErrors with a nil error.
func decodeErrorReason(vals []*ygnmi.Value[*oc.Component]) string {
	for _, v := range vals {
		ftc := isFanTrayControllerValue(v)
		for _, te := range telemetryErrors(v.ComplianceErrors) {
			if isVerdictDecodeError(te, ftc) {
				return fmt.Sprintf(fmtReasonDecodeError, pathString(te.Path), te.Err)
			}
		}
	}
	return ""
}

// noncompliantSummary renders L3 for noncompliant data that does not affect
// the verdict, such as leaves outside the OpenConfig schema and state/type
// values not defined in the model on components other than
// FAN_TRAY_CONTROLLER. It returns "" when there is none.
func noncompliantSummary(vals []*ygnmi.Value[*oc.Component]) string {
	count, first := 0, ""
	note := func(s string) {
		count++
		if first == "" {
			first = s
		}
	}
	for _, v := range vals {
		ftc := isFanTrayControllerValue(v)
		for _, te := range telemetryErrors(v.ComplianceErrors) {
			if !isVerdictDecodeError(te, ftc) {
				note(fmt.Sprintf("%s: %v", pathString(te.Path), te.Err))
			}
		}
		if ce := v.ComplianceErrors; ce != nil {
			for _, e := range slices.Concat(ce.ValidateErrors, ce.DataPointValidateErrors) {
				if e != nil {
					note(e.Error())
				}
			}
		}
	}
	if count == 0 {
		return ""
	}
	return fmt.Sprintf(fmtL3Noncompliant, count, first)
}

// pathString renders the failing node path, or the requested path
// /components/component[name=*] when the error carries no path.
func pathString(p *gpb.Path) string {
	if len(p.GetElem()) > 0 {
		if s, err := ygot.PathToString(p); err == nil {
			return s
		}
	}
	return "/components/component[name=*]"
}

// toRecords converts the decoded components, one ygnmi value per list entry,
// to componentRecord values sorted by name so that logs and R1 are
// deterministic. The name falls back to the list key name when the DUT does
// not report /components/component/state/name.
func toRecords(vals []*ygnmi.Value[*oc.Component]) []componentRecord {
	recs := make([]componentRecord, 0, len(vals))
	for _, v := range vals {
		c, ok := v.Val()
		if !ok || c == nil {
			continue
		}
		name := c.GetName()
		if name == "" && len(v.Path.GetElem()) > 1 {
			name = v.Path.GetElem()[1].GetKey()["name"]
		}
		recs = append(recs, componentRecord{name: name, typ: c.GetType(), empty: c.Empty})
	}
	slices.SortFunc(recs, func(a, b componentRecord) int { return strings.Compare(a.name, b.name) })
	return recs
}

// inventoryFailureReason implements the last two conditions of Setup step 2 on
// the decoded snapshot: no components, and no component reporting
// state/type. It returns "" when the snapshot can be evaluated.
func inventoryFailureReason(recs []componentRecord) string {
	if len(recs) == 0 {
		return reasonNoComponents
	}
	for _, r := range recs {
		if r.hasType() {
			return ""
		}
	}
	return reasonNoTypeReporting
}

// selectByType returns every component whose state/type is the given
// identity. Module-prefixed and unprefixed identity values are both decoded to
// the same identity value by the schema decoder, so a direct comparison
// matches both.
func selectByType(recs []componentRecord, want oc.E_PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT) []componentRecord {
	var out []componentRecord
	for _, r := range recs {
		if r.hasType() && r.typ == want {
			out = append(out, r)
		}
	}
	return out
}

// fanTrayLog renders L2 from the FAN_TRAY components.
func fanTrayLog(fanTrays []componentRecord) string {
	var populated, empty []string
	for _, r := range fanTrays {
		if r.isEmpty() {
			empty = append(empty, r.name)
		} else {
			populated = append(populated, r.name)
		}
	}
	return fmt.Sprintf(fmtL2FanTrays, len(populated), strings.Join(populated, ", "), len(empty), strings.Join(empty, ", "))
}

// emptyVerdict implements PLT-1.4.1 Step 3. It returns whether the subtest
// passes and the verdict string: R1 when any selected FAN_TRAY_CONTROLLER is
// reported as an empty position, otherwise R3.
func emptyVerdict(selected []componentRecord) (bool, string) {
	var empty []string
	for _, r := range selected {
		if r.isEmpty() {
			empty = append(empty, r.name)
		}
	}
	if len(empty) > 0 {
		return false, fmt.Sprintf(fmtR1EmptyPositions, len(empty), strings.Join(empty, ", "))
	}
	return true, fmt.Sprintf(fmtR3Pass, len(selected))
}

// readInventory implements the RPC of Setup step 1: exactly one gNMI Subscribe
// RPC with mode ONCE for /components/component[name=*], encoding PROTO,
// bounded by ctx, which the caller limits to rpcTimeout. This is the read mode
// of the gNMI-1.4 inventory test; gNMI Get with type STATE is not used because
// some platforms accept Get only with type CONFIG. The call is made with ygnmi
// directly, instead of the Ondatra gnmi package, so that errors are returned to
// Setup step 2 instead of failing the test with an unclassified message. It
// returns one value per component, whether a sync_response was received, and
// the ygnmi error, or, when ygnmi returned none before a sync_response, the
// receive error it did not return (for example DEADLINE_EXCEEDED from the DUT).
func readInventory(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice) ([]*ygnmi.Value[*oc.Component], bool, error) {
	t.Helper()
	rec := &syncRecorder{GNMIClient: dut.RawAPIs().GNMI(t)}
	client, err := ygnmi.NewClient(rec, ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return nil, false, err
	}
	vals, err := ygnmi.LookupAll(ctx, client, gnmi.OC().ComponentAny().State())
	if err == nil && !rec.gotSync && rec.recvErr != nil {
		err = rec.recvErr
	}
	return vals, rec.gotSync, err
}

// TestFanTrayControllerInventory implements PLT-1.4.
func TestFanTrayControllerInventory(t *testing.T) {
	t.Run("PLT-1.4.1 - Fan tray controller empty positions", func(t *testing.T) {
		// Setup step 1 - Read the component inventory with exactly one gNMI
		// Subscribe with mode ONCE.
		dut := ondatra.DUT(t, "dut")
		ctx, cancel := context.WithTimeout(t.Context(), rpcTimeout)
		defer cancel()
		vals, gotSync, err := readInventory(ctx, t, dut)

		// Setup step 2 - Check that the snapshot can be evaluated, in README
		// order: timeout, subscribe error, no sync_response, schema decode
		// error, no components, no component reporting state/type.
		if reason := streamFailureReason(err, ctx.Err(), gotSync); reason != "" {
			t.Fatalf(fmtR2NotVerified, reason)
		}
		if reason := decodeErrorReason(vals); reason != "" {
			t.Fatalf(fmtR2NotVerified, reason)
		}
		if summary := noncompliantSummary(vals); summary != "" {
			t.Log(summary)
		}
		recs := toRecords(vals)
		if reason := inventoryFailureReason(recs); reason != "" {
			t.Fatalf(fmtR2NotVerified, reason)
		}

		// PLT-1.4.1 Step 1 - Select the FAN_TRAY_CONTROLLER components, populated
		// and empty, and log each one (L1). Components without state/type are
		// not selected.
		selected := selectByType(recs, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN_TRAY_CONTROLLER)
		for _, r := range selected {
			t.Logf(fmtL1Component, r.describe())
		}

		// PLT-1.4.1 Step 2 - Log the fan tray population for context (L2). This
		// step does not affect the verdict.
		fanTrays := selectByType(recs, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN_TRAY)
		t.Log(fanTrayLog(fanTrays))

		// PLT-1.4.1 Step 3 - Fail on any empty FAN_TRAY_CONTROLLER position (R1),
		// otherwise pass (R3).
		pass, verdict := emptyVerdict(selected)
		if !pass {
			t.Fatal(verdict)
		}
		t.Log(verdict)
	})
}
