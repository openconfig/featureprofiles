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

// Package telemetry_oc_schema_test implements gNMI-1.31.
package telemetry_oc_schema_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/metadata"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/goyang/pkg/yang"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
	opb "github.com/openconfig/ondatra/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// --- Test entrypoint and flags ---

var (
	originOverride     = flag.String("gnmi_origin", "", "Optional gNMI path origin override (defaults to empty for PALOALTO and openconfig for other vendors).")
	batchTimeout       = flag.Duration("gnmi_batch_timeout", 45*time.Second, "Per-batch gNMI Subscribe ONCE RPC timeout.")
	interBatchDelay    = flag.Duration("gnmi_inter_batch_delay", 2*time.Second, "Pause between consecutive gNMI Subscribe ONCE batches.")
	truncationCap      = flag.Int("gnmi_truncation_cap", 5, "Maximum sample violations logged per failed path or invariant.")
	checkTimestamps    = flag.Bool("gnmi_check_timestamps", true, "Enforce nanosecond Unix epoch notification timestamps.")
	bgpLocalAddrIPOnly = flag.Bool("gnmi_bgp_local_addr_ip_only", false, "Require BGP transport local-address to be an IP address (reject interface names).")
)

const flushSafetyMargin = 30 * time.Second

// isFlagPassed reports whether the named command-line flag was explicitly set.
func isFlagPassed(flagName string) bool {
	passed := false
	flag.Visit(func(visitedFlag *flag.Flag) {
		if visitedFlag.Name == flagName {
			passed = true
		}
	})
	return passed
}

// TestMain forces -push-config=false before Ondatra reserves the DUT.
func TestMain(suite *testing.M) {
	if pushFlag := flag.Lookup("push-config"); pushFlag != nil {
		if err := pushFlag.Value.Set("false"); err != nil {
			fmt.Fprintf(os.Stderr, "failed to disable -push-config for read-only test: %v\n", err)
			os.Exit(1)
		}
	}
	fptest.RunTests(suite)
}

// resolveOrigin returns the gNMI path origin from flag override or vendor default.
func resolveOrigin(vendor ondatra.Vendor) string {
	if isFlagPassed("gnmi_origin") {
		return *originOverride
	}
	if vendor == ondatra.PALOALTO {
		return ""
	}
	return "openconfig"
}

// TestTelemetryOCSchema validates all 82 standard OpenConfig paths via Subscribe ONCE.
func TestTelemetryOCSchema(t *testing.T) {
	if pushFlag := flag.Lookup("push-config"); pushFlag != nil && pushFlag.Value.String() != "false" {
		t.Fatalf("read-only invariant violated: -push-config=%s (must be false)", pushFlag.Value.String())
	}
	if metadata.Get() == nil {
		t.Fatalf("metadata.textproto failed to initialize; run `go test` from or targeting the test package directory")
	}

	dut := ondatra.DUT(t, "dut")
	if dut.Vendor() == ondatra.Vendor(opb.Device_VENDOR_UNSPECIFIED) {
		t.Fatalf("static binding must set `vendor` (for example `vendor: PALOALTO`) on dut %q; got VENDOR_UNSPECIFIED", dut.ID())
	}

	origin := resolveOrigin(dut.Vendor())
	config := DefaultConfig(origin)
	config.BatchTimeout = *batchTimeout
	config.InterBatchDelay = *interBatchDelay
	config.TruncationCap = *truncationCap
	config.CheckTimestamps = *checkTimestamps
	config.BGPLocalAddrIPOnly = *bgpLocalAddrIPOnly

	specs := StandardOCPaths()
	t.Logf("Starting gNMI-1.31 OpenConfig schema and datatype validation: vendor=%s model=%q version=%q origin=%q paths=%d batch_timeout=%s inter_batch_delay=%s truncation_cap=%d bgp_local_addr_ip_only=%t",
		dut.Vendor(), dut.Model(), dut.Version(), config.Origin, len(specs), config.BatchTimeout, config.InterBatchDelay, config.TruncationCap, config.BGPLocalAddrIPOnly)

	ctx := context.Background()
	if deadline, hasDeadline := t.Deadline(); hasDeadline {
		if budget := time.Until(deadline) - flushSafetyMargin; budget > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, budget)
			defer cancel()
		}
	}

	gnmiClient := dut.RawAPIs().GNMI(t)
	report := Run(ctx, gnmiClient, dut.Vendor().String(), specs, config)

	for _, pathResult := range report.PathResults {
		subtestName := fmt.Sprintf("%s/%s", pathResult.Spec.Domain, pathResult.Spec.ID)
		t.Run(subtestName, func(t *testing.T) {
			if !pathResult.Passed() {
				t.Errorf("FAILED %s", FormatPathDetail(pathResult))
				return
			}
			t.Logf("PASSED %s (updates=%d sync_response=%t)", pathResult.Spec.QueryPath, pathResult.UpdateCount, pathResult.SyncResponse)
		})
	}

	for _, invariant := range report.Invariants {
		t.Run("invariants/"+invariant.Name, func(t *testing.T) {
			if !invariant.Passed() {
				for _, violation := range invariant.Violations {
					t.Errorf("[%s] %s: %s", violation.Class, violation.Path, violation.Reason)
				}
				if extra := invariant.TotalViolCount - len(invariant.Violations); extra > 0 {
					t.Errorf("... (+%d more truncated; total=%d)", extra, invariant.TotalViolCount)
				}
			}
		})
	}

	if report.StoppedEarly {
		t.Errorf("Run stopped early before flushing all batches: %s", report.StopReason)
	}

	t.Logf("\n%s", report.FormatSummary())
}

// --- Core types, constants, and report structures ---

// WireType represents the expected gNMI TypedValue oneof variant.
type WireType int

// Supported gNMI TypedValue wire types checked during validation.
const (
	WireAnyContainer WireType = iota
	WireString
	WireUint
	WireInt
	WireBool
	WireDouble
)

// String returns the canonical gNMI proto field name for the wire type.
func (wireType WireType) String() string {
	switch wireType {
	case WireAnyContainer:
		return "container"
	case WireString:
		return "string_val"
	case WireUint:
		return "uint_val"
	case WireInt:
		return "int_val"
	case WireBool:
		return "bool_val"
	case WireDouble:
		return "double_val"
	default:
		return "unknown"
	}
}

// ValueClass controls always-on redaction of sensitive telemetry values in logs.
type ValueClass int

// Value sensitivity classes controlling log redaction.
const (
	ClassPublic ValueClass = iota
	ClassSensitiveHostname
	ClassSensitiveSerial
	ClassSensitiveIP
	ClassSensitiveNeighbor
	ClassSensitiveDescription
)

// FailureClass categorizes validation and transport failures deterministically.
type FailureClass string

// Failure taxonomy codes reported per failed path or invariant.
const (
	FailGRPCError          FailureClass = "GRPC_ERROR"
	FailTimeoutNoSync      FailureClass = "TIMEOUT_NO_SYNC"
	FailEmptyAfterSync     FailureClass = "EMPTY_AFTER_SYNC"
	FailWrongTypedValue    FailureClass = "WRONG_TYPED_VALUE"
	FailSchemaDomain       FailureClass = "SCHEMA_DOMAIN_VIOLATION"
	FailCrossLeafInvariant FailureClass = "CROSS_LEAF_INVARIANT"
	FailMissingCompType    FailureClass = "MISSING_COMPONENT_TYPE"
	FailTimestampEncoding  FailureClass = "TIMESTAMP_OR_ENCODING_ERROR"
)

// RequiredComponentTypes lists the 7 OpenConfig component identities required on the DUT.
var RequiredComponentTypes = []string{
	"openconfig-platform-types:CHASSIS",
	"openconfig-platform-types:STORAGE",
	"openconfig-platform-types:FAN",
	"openconfig-platform-types:POWER_SUPPLY",
	"openconfig-platform-types:SENSOR",
	"openconfig-platform-types:PORT",
	"openconfig-platform-types:OPERATING_SYSTEM",
}

// ValueValidator checks a wire-type-verified TypedValue and returns an error string when invalid.
type ValueValidator func(val *gpb.TypedValue) string

// PathSpec describes one OpenConfig query path and its validation contract.
type PathSpec struct {
	ID                string
	Domain            string
	QueryPath         string
	Batch             int
	IsContainer       bool
	ExpectedWire      WireType
	AllowEmptyString  bool
	Sensitivity       ValueClass
	Validate          ValueValidator
	PlatformTypes     []string // OpenConfig component identities for /components/component/... paths.
	SkipOCSchemaCheck bool     // True for standard OC leaves omitted from ondatra/gnmi/oc (e.g. openconfig-nat).
}

// Config controls Subscribe ONCE execution, sizing, and report output.
type Config struct {
	Origin             string
	BatchTimeout       time.Duration
	InterBatchDelay    time.Duration
	MaxRecvMsgSize     int
	TruncationCap      int
	CheckTimestamps    bool
	ClockSkewTolerance time.Duration
	BGPLocalAddrIPOnly bool
}

// DefaultConfig returns the default Subscribe ONCE execution configuration.
func DefaultConfig(origin string) Config {
	return Config{
		Origin:             origin,
		BatchTimeout:       45 * time.Second,
		InterBatchDelay:    2 * time.Second,
		MaxRecvMsgSize:     64 << 20,
		TruncationCap:      5,
		CheckTimestamps:    true,
		ClockSkewTolerance: 5 * time.Minute,
	}
}

// Violation represents one recorded failure on a path or invariant.
type Violation struct {
	Class     FailureClass
	Path      string // Always redacted for sensitive list keys.
	Reason    string // Always redacted for sensitive values.
	GotWire   string
	WantWire  string
	RawSample string // Redacted preview when applicable.
}

// PathResult stores the outcome of validating a single PathSpec.
type PathResult struct {
	Spec           PathSpec
	SyncResponse   bool
	GRPCError      string
	UpdateCount    int
	FailedUpdates  int
	Violations     []Violation
	TotalViolCount int
}

// Passed reports whether the path synced with at least one valid update and no errors.
func (result *PathResult) Passed() bool {
	return result.GRPCError == "" && result.SyncResponse && result.UpdateCount > 0 && result.TotalViolCount == 0
}

// InvariantResult stores the outcome of a cross-leaf or global invariant check.
type InvariantResult struct {
	Name           string
	Violations     []Violation
	TotalViolCount int
}

// Passed reports whether the invariant produced zero violations.
func (result *InvariantResult) Passed() bool {
	return result.TotalViolCount == 0
}

// Report aggregates all per-path and cross-leaf outcomes for a run.
type Report struct {
	Origin        string
	Vendor        string
	TotalPaths    int
	PassedPaths   int
	FailedPaths   int
	PathResults   []*PathResult
	Invariants    []*InvariantResult
	TruncationCap int
	StoppedEarly  bool
	StopReason    string
}

// Passed reports whether all paths and invariants succeeded without stopping early.
func (report *Report) Passed() bool {
	if report.StoppedEarly || report.FailedPaths > 0 {
		return false
	}
	for _, invariant := range report.Invariants {
		if !invariant.Passed() {
			return false
		}
	}
	return true
}

// --- Structured gNMI path parsing and matching ---

// sensitiveKeyNames lists list-key names redacted in formatted log paths.
var sensitiveKeyNames = map[string]bool{
	"ip":               true,
	"ip-address":       true,
	"neighbor-address": true,
	"address":          true,
	"prefix":           true,
}

// ipCandidateKeyNames lists list-key names checked against OpenConfig YANG IP typedefs.
var ipCandidateKeyNames = map[string]bool{
	"ip":               true,
	"ip-address":       true,
	"neighbor-address": true,
	"address":          true,
}

// ParsePath converts a gNMI path string into *gpb.Path while preserving '/' inside keys.
func ParsePath(rawPath string, origin string) (*gpb.Path, error) {
	if rawPath == "" || !strings.HasPrefix(rawPath, "/") {
		return nil, fmt.Errorf("path must start with '/': %q", rawPath)
	}
	var elems []*gpb.PathElem
	pos := 1
	pathLen := len(rawPath)
	for pos < pathLen {
		nameStart := pos
		for pos < pathLen && rawPath[pos] != '/' && rawPath[pos] != '[' {
			pos++
		}
		elemName := rawPath[nameStart:pos]
		if elemName == "" {
			return nil, fmt.Errorf("empty path element at index %d in %q", nameStart, rawPath)
		}
		var keys map[string]string
		for pos < pathLen && rawPath[pos] == '[' {
			pos++ // Skip '['.
			keyStart := pos
			for pos < pathLen && rawPath[pos] != '=' && rawPath[pos] != ']' {
				pos++
			}
			if pos >= pathLen || rawPath[pos] != '=' {
				return nil, fmt.Errorf("malformed key selector (missing '=') in %q", rawPath)
			}
			keyName := rawPath[keyStart:pos]
			pos++ // Skip '='.
			valStart := pos
			quoteChar := byte(0)
			for pos < pathLen {
				currentChar := rawPath[pos]
				if quoteChar != 0 {
					if currentChar == '\\' && pos+1 < pathLen {
						pos += 2
						continue
					}
					if currentChar == quoteChar {
						quoteChar = 0
					}
					pos++
					continue
				}
				if currentChar == '\'' || currentChar == '"' {
					quoteChar = currentChar
					pos++
					continue
				}
				if currentChar == ']' {
					break
				}
				pos++
			}
			if pos >= pathLen || rawPath[pos] != ']' {
				return nil, fmt.Errorf("unterminated key selector '[' in %q", rawPath)
			}
			keyVal := rawPath[valStart:pos]
			if len(keyVal) >= 2 && ((keyVal[0] == '\'' && keyVal[len(keyVal)-1] == '\'') || (keyVal[0] == '"' && keyVal[len(keyVal)-1] == '"')) {
				keyVal = keyVal[1 : len(keyVal)-1]
			}
			if keyName == "" {
				return nil, fmt.Errorf("empty key name in %q", rawPath)
			}
			if keys == nil {
				keys = make(map[string]string)
			}
			keys[keyName] = keyVal
			pos++ // Skip ']'.
		}
		elems = append(elems, &gpb.PathElem{Name: elemName, Key: keys})
		if pos < pathLen {
			if rawPath[pos] != '/' {
				return nil, fmt.Errorf("expected '/' after element %q in %q", elemName, rawPath)
			}
			pos++
			if pos == pathLen {
				return nil, fmt.Errorf("trailing '/' in %q", rawPath)
			}
		}
	}
	return &gpb.Path{Origin: origin, Elem: elems}, nil
}

// JoinElems concatenates non-empty notification prefix and update path elements.
func JoinElems(prefix, update *gpb.Path) []*gpb.PathElem {
	prefixElems := prefix.GetElem()
	updateElems := update.GetElem()
	joined := make([]*gpb.PathElem, 0, len(prefixElems)+len(updateElems))
	for _, elem := range prefixElems {
		if elem.GetName() != "" {
			joined = append(joined, elem)
		}
	}
	for _, elem := range updateElems {
		if elem.GetName() != "" {
			joined = append(joined, elem)
		}
	}
	return joined
}

// CanonicalPath returns the unkeyed slash-delimited OpenConfig path string.
func CanonicalPath(elems []*gpb.PathElem) string {
	if len(elems) == 0 {
		return "/"
	}
	var builder strings.Builder
	for _, elem := range elems {
		builder.WriteByte('/')
		builder.WriteString(elem.GetName())
	}
	return builder.String()
}

// CanonicalQueryPath strips key selectors from a query path string safely.
func CanonicalQueryPath(rawPath string) (string, error) {
	parsedPath, err := ParsePath(rawPath, "")
	if err != nil {
		return "", err
	}
	return CanonicalPath(parsedPath.GetElem()), nil
}

// FormatPathRedacted renders path elements while hashing sensitive list key values.
func FormatPathRedacted(elems []*gpb.PathElem) string {
	if len(elems) == 0 {
		return "/"
	}
	var builder strings.Builder
	for _, elem := range elems {
		builder.WriteByte('/')
		builder.WriteString(elem.GetName())
		keys := elem.GetKey()
		if len(keys) == 0 {
			continue
		}
		keyNames := make([]string, 0, len(keys))
		for keyName := range keys {
			keyNames = append(keyNames, keyName)
		}
		sort.Strings(keyNames)
		for _, keyName := range keyNames {
			keyVal := keys[keyName]
			if sensitiveKeyNames[keyName] {
				keyVal = redactString(keyVal)
			}
			builder.WriteByte('[')
			builder.WriteString(keyName)
			builder.WriteByte('=')
			builder.WriteString(keyVal)
			builder.WriteByte(']')
		}
	}
	return builder.String()
}

// MatchElems reports whether updateElems matches queryElems (including wildcards and container subtrees).
func MatchElems(queryElems []*gpb.PathElem, isContainer bool, updateElems []*gpb.PathElem) bool {
	if isContainer {
		if len(updateElems) < len(queryElems) {
			return false
		}
	} else if len(updateElems) != len(queryElems) {
		return false
	}
	for elemIndex, queryElem := range queryElems {
		updateElem := updateElems[elemIndex]
		if queryElem.GetName() != updateElem.GetName() {
			return false
		}
		for keyName, queryVal := range queryElem.GetKey() {
			if queryVal == "" || queryVal == "*" {
				continue
			}
			updateVal, found := updateElem.GetKey()[keyName]
			if !found || updateVal != queryVal {
				return false
			}
		}
	}
	return true
}

// KeyValue extracts a specific key from the first matching element name.
func KeyValue(elems []*gpb.PathElem, elemName, keyName string) (string, bool) {
	for _, elem := range elems {
		if elem.GetName() == elemName {
			if keyVal, found := elem.GetKey()[keyName]; found {
				return keyVal, true
			}
		}
	}
	return "", false
}

// --- Strict TypedValue, OpenConfig YANG schema, and invariant validators ---

var (
	// Strict oc-yang:mac-address pattern avoiding net.ParseMAC's extra formats.
	macAddrRE = regexp.MustCompile(`^[0-9a-fA-F]{2}(:[0-9a-fA-F]{2}){5}$`)

	// Strict non-empty oc-yang:phys-address (colon-separated hex octets).
	physAddrRE = regexp.MustCompile(`^[0-9a-fA-F]{2}(:[0-9a-fA-F]{2})*$`)

	// Strict hostname / domain-name non-whitespace check per RFC 1123 / oc-inet:domain-name.
	domainNameRE = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*\.?$`)

	// Compiled schema entry cache built from ondatra/gnmi/oc.
	ocSchemaOnce sync.Once
	ocRootEntry  *yang.Entry
	ocSchemaErr  error

	// Compiled enum/identity lookup maps sourced directly from oc.ΛEnum.
	componentTypeIdentities = buildEnumSet(
		reflect.TypeOf(oc.E_PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT(0)).Name(),
		reflect.TypeOf(oc.E_PlatformTypes_OPENCONFIG_SOFTWARE_COMPONENT(0)).Name(),
	)
	componentOperStatusIdentities = buildEnumSet(
		reflect.TypeOf(oc.E_PlatformTypes_COMPONENT_OPER_STATUS(0)).Name(),
	)
	interfaceTypeIdentities = buildEnumSet(
		reflect.TypeOf(oc.E_IETFInterfaces_InterfaceType(0)).Name(),
	)
	ethernetSpeedIdentities = buildEnumSet(
		reflect.TypeOf(oc.E_IfEthernet_ETHERNET_SPEED(0)).Name(),
	)
	interfaceAdminStatusEnums = buildEnumSet(
		reflect.TypeOf(oc.E_Interface_AdminStatus(0)).Name(),
	)
	interfaceOperStatusEnums = buildEnumSet(
		reflect.TypeOf(oc.E_Interface_OperStatus(0)).Name(),
	)
	haStateEnums = buildEnumSet(
		reflect.TypeOf(oc.E_HaGroup_HaState(0)).Name(),
	)
	haModeEnums = buildEnumSet(
		reflect.TypeOf(oc.E_HaGroup_HaMode(0)).Name(),
	)
	bgpSessionStateEnums = buildEnumSet(
		reflect.TypeOf(oc.E_Bgp_Neighbor_SessionState(0)).Name(),
	)
	lldpChassisIDTypeEnums = buildEnumSet(
		reflect.TypeOf(oc.E_Lldp_ChassisIdType(0)).Name(),
	)
	lldpPortIDTypeEnums = buildEnumSet(
		reflect.TypeOf(oc.E_Lldp_PortIdType(0)).Name(),
	)
)

// buildEnumSet collects valid enum or identity names from oc.ΛEnum.
func buildEnumSet(typeNames ...string) map[string]bool {
	enumSet := make(map[string]bool)
	for _, typeName := range typeNames {
		for _, enumDef := range oc.ΛEnum[typeName] {
			enumSet[enumDef.Name] = true
		}
	}
	return enumSet
}

// OCSchemaRoot returns the cached yang.Entry root schema from ondatra/gnmi/oc.
func OCSchemaRoot() (*yang.Entry, error) {
	ocSchemaOnce.Do(func() {
		schema, err := oc.Schema()
		if err != nil {
			ocSchemaErr = err
			return
		}
		ocRootEntry = schema.RootSchema()
	})
	return ocRootEntry, ocSchemaErr
}

// ResolveOCSchemaEntry resolves an uncompressed canonical path in ondatra/gnmi/oc.
func ResolveOCSchemaEntry(canonicalPath string) (*yang.Entry, bool) {
	root, err := OCSchemaRoot()
	if err != nil || root == nil {
		return nil, false
	}
	segments := strings.Split(strings.TrimPrefix(canonicalPath, "/"), "/")
	if len(segments) == 0 || segments[0] == "" {
		return root, true
	}
	return walkCompressed(root, segments)
}

// walkCompressed traverses a ygot-compressed yang.Entry tree for uncompressed segments.
func walkCompressed(currentEntry *yang.Entry, segments []string) (*yang.Entry, bool) {
	if len(segments) == 0 {
		return currentEntry, true
	}
	segmentName := segments[0]
	if nextEntry, found := currentEntry.Dir[segmentName]; found {
		if matched, ok := walkCompressed(nextEntry, segments[1:]); ok {
			return matched, true
		}
	}
	// Skip elided config/state containers in ygot-compressed schemas.
	if segmentName == "state" || segmentName == "config" {
		if matched, ok := walkCompressed(currentEntry, segments[1:]); ok {
			return matched, true
		}
	}
	// Skip a surrounding list-holder container only when the next child is a YANG list.
	if len(segments) >= 2 {
		if nextEntry, found := currentEntry.Dir[segments[1]]; found && nextEntry.IsList() {
			if matched, ok := walkCompressed(nextEntry, segments[2:]); ok {
				return matched, true
			}
		}
	}
	// Fall back to direct children whose YANG Name matches segmentName.
	for _, childEntry := range currentEntry.Dir {
		if childEntry.Name == segmentName {
			if matched, ok := walkCompressed(childEntry, segments[1:]); ok {
				return matched, true
			}
		}
	}
	return nil, false
}

// DescribeWireType returns the actual gNMI TypedValue oneof field name.
func DescribeWireType(val *gpb.TypedValue) string {
	if val == nil || val.Value == nil {
		return "nil"
	}
	switch val.Value.(type) {
	case *gpb.TypedValue_StringVal:
		return "string_val"
	case *gpb.TypedValue_IntVal:
		return "int_val"
	case *gpb.TypedValue_UintVal:
		return "uint_val"
	case *gpb.TypedValue_BoolVal:
		return "bool_val"
	case *gpb.TypedValue_BytesVal:
		return "bytes_val"
	case *gpb.TypedValue_FloatVal:
		return "float_val (deprecated)"
	case *gpb.TypedValue_DoubleVal:
		return "double_val"
	case *gpb.TypedValue_DecimalVal:
		return "decimal_val (deprecated)"
	case *gpb.TypedValue_LeaflistVal:
		return "leaflist_val"
	case *gpb.TypedValue_AnyVal:
		return "any_val"
	case *gpb.TypedValue_JsonVal:
		return "json_val"
	case *gpb.TypedValue_JsonIetfVal:
		return "json_ietf_val"
	case *gpb.TypedValue_AsciiVal:
		return "ascii_val"
	case *gpb.TypedValue_ProtoBytes:
		return "proto_bytes"
	default:
		return fmt.Sprintf("%T", val.Value)
	}
}

// CheckWireType verifies that val matches the expected gNMI TypedValue oneof.
func CheckWireType(val *gpb.TypedValue, expectedWire WireType) (FailureClass, string) {
	if val == nil || val.Value == nil {
		return FailWrongTypedValue, fmt.Sprintf("nil TypedValue, want %s", expectedWire)
	}
	switch expectedWire {
	case WireString:
		strVal, ok := val.Value.(*gpb.TypedValue_StringVal)
		if !ok {
			return FailWrongTypedValue, fmt.Sprintf("got %s, want string_val", DescribeWireType(val))
		}
		if !utf8.ValidString(strVal.StringVal) {
			return FailTimestampEncoding, "string_val contains invalid UTF-8"
		}
	case WireUint:
		if _, ok := val.Value.(*gpb.TypedValue_UintVal); !ok {
			return FailWrongTypedValue, fmt.Sprintf("got %s, want uint_val", DescribeWireType(val))
		}
	case WireInt:
		if _, ok := val.Value.(*gpb.TypedValue_IntVal); !ok {
			return FailWrongTypedValue, fmt.Sprintf("got %s, want int_val", DescribeWireType(val))
		}
	case WireBool:
		if _, ok := val.Value.(*gpb.TypedValue_BoolVal); !ok {
			return FailWrongTypedValue, fmt.Sprintf("got %s, want bool_val", DescribeWireType(val))
		}
	case WireDouble:
		doubleVal, ok := val.Value.(*gpb.TypedValue_DoubleVal)
		if !ok {
			return FailWrongTypedValue, fmt.Sprintf("got %s, want double_val", DescribeWireType(val))
		}
		if math.IsNaN(doubleVal.DoubleVal) || math.IsInf(doubleVal.DoubleVal, 0) {
			return FailSchemaDomain, fmt.Sprintf("double_val is not finite (%v)", doubleVal.DoubleVal)
		}
	case WireAnyContainer:
		if strVal, ok := val.Value.(*gpb.TypedValue_StringVal); ok && !utf8.ValidString(strVal.StringVal) {
			return FailTimestampEncoding, "string_val contains invalid UTF-8"
		}
		if doubleVal, ok := val.Value.(*gpb.TypedValue_DoubleVal); ok && (math.IsNaN(doubleVal.DoubleVal) || math.IsInf(doubleVal.DoubleVal, 0)) {
			return FailSchemaDomain, fmt.Sprintf("double_val is not finite (%v)", doubleVal.DoubleVal)
		}
	}
	return "", ""
}

// supplementalOCLeaves lists standard OC leaves absent from ondatra's compiled oc.Schema().
var supplementalOCLeaves = map[string]WireType{
	"/components/component/storage/state/counters/soft-read-error-rate":                WireUint,
	"/components/component/storage/state/counters/reallocated-sectors":                 WireUint,
	"/components/component/storage/state/counters/end-to-end-error":                    WireUint,
	"/components/component/storage/state/counters/offline-uncorrectable-sectors-count": WireUint,
	"/components/component/storage/state/counters/life-left":                           WireUint,
	"/components/component/storage/state/counters/percentage-used":                     WireUint,
	"/nat/state/counters/total-translation-failures":                                   WireUint,
}

// ValidateContainerLeaf checks one descendant leaf emitted under a container subscription.
func ValidateContainerLeaf(canonicalPath string, val *gpb.TypedValue, leafIndex map[string]PathSpec) (FailureClass, string, ValueClass) {
	if leafSpec, found := leafIndex[canonicalPath]; found {
		failClass, reason := ValidateLeafUpdate(leafSpec, val)
		return failClass, reason, leafSpec.Sensitivity
	}
	if expectedWire, found := supplementalOCLeaves[canonicalPath]; found {
		if failClass, reason := CheckWireType(val, expectedWire); failClass != "" {
			return failClass, fmt.Sprintf("child leaf %s: %s", canonicalPath, reason), ClassPublic
		}
		return "", "", ClassPublic
	}
	schemaEntry, found := ResolveOCSchemaEntry(canonicalPath)
	if !found {
		return FailSchemaDomain, fmt.Sprintf("child leaf %s is not defined in OpenConfig YANG", canonicalPath), ClassPublic
	}
	if schemaEntry.Type == nil {
		return "", "", ClassPublic
	}
	if isIPLeaf, failClass, reason := validateYANGIPValue(canonicalPath, schemaEntry, val); isIPLeaf {
		return failClass, reason, ClassSensitiveIP
	}
	expectedWire := wireTypeFromYANG(schemaEntry.Type.Kind)
	if expectedWire != WireAnyContainer {
		if failClass, reason := CheckWireType(val, expectedWire); failClass != "" {
			return failClass, fmt.Sprintf("child leaf %s: %s", canonicalPath, reason), ClassPublic
		}
	}
	return "", "", ClassPublic
}

// wireTypeFromYANG maps a goyang TypeKind to its expected gNMI WireType.
func wireTypeFromYANG(typeKind yang.TypeKind) WireType {
	switch typeKind {
	case yang.Yuint8, yang.Yuint16, yang.Yuint32, yang.Yuint64:
		return WireUint
	case yang.Yint8, yang.Yint16, yang.Yint32, yang.Yint64:
		return WireInt
	case yang.Ybool:
		return WireBool
	case yang.Ydecimal64:
		return WireDouble
	case yang.Ystring, yang.Yenum, yang.Yidentityref:
		return WireString
	default:
		return WireAnyContainer
	}
}

// ValidateLeafUpdate validates a single leaf update against its PathSpec.
func ValidateLeafUpdate(spec PathSpec, val *gpb.TypedValue) (FailureClass, string) {
	if failClass, reason := CheckWireType(val, spec.ExpectedWire); failClass != "" {
		return failClass, reason
	}
	if spec.ExpectedWire == WireString {
		text := val.GetStringVal()
		if text == "" && !spec.AllowEmptyString {
			return FailSchemaDomain, "empty string not permitted for this OpenConfig leaf"
		}
		if text == "" && spec.AllowEmptyString {
			return "", ""
		}
	}
	if spec.Validate != nil {
		if errMsg := spec.Validate(val); errMsg != "" {
			return FailSchemaDomain, errMsg
		}
	}
	return "", ""
}

// validateUintRange returns a validator enforcing an inclusive uint64 range.
func validateUintRange(minVal, maxVal uint64, label string) ValueValidator {
	return func(val *gpb.TypedValue) string {
		num := val.GetUintVal()
		if num < minVal || num > maxVal {
			return fmt.Sprintf("%s value %d out of range [%d, %d]", label, num, minVal, maxVal)
		}
		return ""
	}
}

// validateMACAddress checks a colon-separated 6-octet oc-yang:mac-address value.
func validateMACAddress(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	if !macAddrRE.MatchString(text) {
		return "invalid oc-yang:mac-address (expected 6 colon-separated hex octets)"
	}
	return ""
}

// validatePhysAddress checks a non-empty colon-separated oc-yang:phys-address value.
func validatePhysAddress(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	if !physAddrRE.MatchString(text) {
		return "invalid oc-yang:phys-address (expected colon-separated hex octets)"
	}
	return ""
}

// validateIPAddress checks an unzoned IPv4 or IPv6 oc-inet:ip-address value.
func validateIPAddress(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	addr, err := netip.ParseAddr(text)
	if err != nil || addr.Zone() != "" {
		return fmt.Sprintf("invalid oc-inet:ip-address (len=%d)", len(text))
	}
	return ""
}

// validateIPv4Address checks an unzoned IPv4 oc-inet:ipv4-address value.
func validateIPv4Address(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	addr, err := netip.ParseAddr(text)
	if err != nil || addr.Zone() != "" || !addr.Is4() {
		return fmt.Sprintf("invalid oc-inet:ipv4-address (len=%d)", len(text))
	}
	return ""
}

// validateIPv6Address checks an unzoned IPv6 oc-inet:ipv6-address value.
func validateIPv6Address(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	addr, err := netip.ParseAddr(text)
	if err != nil || addr.Zone() != "" || !addr.Is6() {
		return fmt.Sprintf("invalid oc-inet:ipv6-address (len=%d)", len(text))
	}
	return ""
}

// resolveLeafType follows local ../state or ../config leafrefs to the target YANG type.
func resolveLeafType(entry *yang.Entry) *yang.YangType {
	if entry == nil || entry.Type == nil {
		return nil
	}
	if entry.Type.Kind == yang.Yleafref && entry.Parent != nil {
		for _, prefix := range []string{"../state/", "../config/"} {
			if targetLeaf, ok := strings.CutPrefix(entry.Type.Path, prefix); ok {
				containerName := strings.Trim(strings.TrimPrefix(prefix, "../"), "/")
				if container := entry.Parent.Dir[containerName]; container != nil {
					if target := container.Dir[targetLeaf]; target != nil && target.Type != nil {
						return target.Type
					}
				}
			}
		}
	}
	return entry.Type
}

// ipValidatorForYANGType returns the strict IP validator matching a YANG typedef name, if any.
func ipValidatorForYANGType(typeName string) ValueValidator {
	switch typeName {
	case "ip-address":
		return validateIPAddress
	case "ipv4-address", "ipv4-address-no-zone":
		return validateIPv4Address
	case "ipv6-address", "ipv6-address-no-zone":
		return validateIPv6Address
	default:
		return nil
	}
}

// validateYANGIPValue validates string or leaf-list values whose YANG type is an oc-inet IP address.
func validateYANGIPValue(canonicalPath string, schemaEntry *yang.Entry, val *gpb.TypedValue) (bool, FailureClass, string) {
	resolvedType := resolveLeafType(schemaEntry)
	if resolvedType == nil {
		return false, "", ""
	}
	ipValidator := ipValidatorForYANGType(resolvedType.Name)
	if ipValidator == nil {
		return false, "", ""
	}
	if schemaEntry.IsLeafList() {
		leafList, ok := val.Value.(*gpb.TypedValue_LeaflistVal)
		if !ok {
			return true, FailWrongTypedValue, fmt.Sprintf("child leaf-list %s: got %s, want leaflist_val", canonicalPath, DescribeWireType(val))
		}
		for elemIdx, elemVal := range leafList.LeaflistVal.GetElement() {
			if failClass, reason := CheckWireType(elemVal, WireString); failClass != "" {
				return true, failClass, fmt.Sprintf("child leaf-list %s[%d]: %s", canonicalPath, elemIdx, reason)
			}
			if errMsg := ipValidator(elemVal); errMsg != "" {
				return true, FailSchemaDomain, fmt.Sprintf("child leaf-list %s[%d]: %s", canonicalPath, elemIdx, errMsg)
			}
		}
		return true, "", ""
	}
	if failClass, reason := CheckWireType(val, WireString); failClass != "" {
		return true, failClass, fmt.Sprintf("child leaf %s: %s", canonicalPath, reason)
	}
	if errMsg := ipValidator(val); errMsg != "" {
		return true, FailSchemaDomain, fmt.Sprintf("child leaf %s: %s", canonicalPath, errMsg)
	}
	return true, "", ""
}

// validatePathIPKeys verifies list keys whose OpenConfig YANG type is an oc-inet IP address.
func validatePathIPKeys(elems []*gpb.PathElem) string {
	var pathBuilder strings.Builder
	for _, elem := range elems {
		elemName := elem.GetName()
		if elemName == "" {
			continue
		}
		pathBuilder.WriteByte('/')
		pathBuilder.WriteString(elemName)
		keyMap := elem.GetKey()
		if len(keyMap) == 0 {
			continue
		}
		keyNames := make([]string, 0, len(keyMap))
		for keyName := range keyMap {
			if ipCandidateKeyNames[keyName] {
				keyNames = append(keyNames, keyName)
			}
		}
		if len(keyNames) == 0 {
			continue
		}
		sort.Strings(keyNames)
		prefixPath := pathBuilder.String()
		for _, keyName := range keyNames {
			keyEntry, found := ResolveOCSchemaEntry(prefixPath + "/" + keyName)
			if !found {
				continue
			}
			resolvedType := resolveLeafType(keyEntry)
			if resolvedType == nil {
				continue
			}
			ipValidator := ipValidatorForYANGType(resolvedType.Name)
			if ipValidator == nil {
				continue
			}
			keyVal := &gpb.TypedValue{Value: &gpb.TypedValue_StringVal{StringVal: keyMap[keyName]}}
			if errMsg := ipValidator(keyVal); errMsg != "" {
				return fmt.Sprintf("list key %s[%s]: %s", elemName, keyName, errMsg)
			}
		}
	}
	return ""
}

const bgpLocalAddressCanonicalPath = "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/local-address"

// validateBGPLocalAddress performs syntactic pre-checks before contextual IP/interface verification.
func validateBGPLocalAddress(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	if addr, err := netip.ParseAddr(text); err == nil && addr.Zone() == "" {
		return ""
	}
	if text != "" && !strings.ContainsAny(text, " \t\r\n") {
		return ""
	}
	return "invalid bgp local-address (expected IP address or interface name)"
}

// ipFamilyName returns IPv4 or IPv6 for a parsed netip.Addr.
func ipFamilyName(addr netip.Addr) string {
	if addr.Is4() {
		return "IPv4"
	}
	return "IPv6"
}

// validateBGPLocalAddressContext verifies IP family match, observed DUT interface membership, or IP-only mode.
func validateBGPLocalAddressContext(elems []*gpb.PathElem, val *gpb.TypedValue, seenInterfaces map[string]bool, ipOnly bool) string {
	text := val.GetStringVal()
	if addr, err := netip.ParseAddr(text); err == nil {
		if addr.Zone() != "" {
			return "invalid oc-inet:ip-address (zone identifier not allowed)"
		}
		if peerKey, hasPeer := KeyValue(elems, "neighbor", "neighbor-address"); hasPeer {
			if peerAddr, peerErr := netip.ParseAddr(peerKey); peerErr == nil && peerAddr.Zone() == "" {
				if addr.Is4() != peerAddr.Is4() {
					return fmt.Sprintf("bgp local-address family (%s) does not match neighbor-address family (%s)", ipFamilyName(addr), ipFamilyName(peerAddr))
				}
			}
		}
		return ""
	}
	if ipOnly {
		return fmt.Sprintf("invalid oc-inet:ip-address (len=%d; IP-only mode enabled)", len(text))
	}
	if seenInterfaces[text] {
		return ""
	}
	if len(seenInterfaces) == 0 {
		return fmt.Sprintf("invalid bgp local-address (len=%d): neither a valid IP address nor a verifiable DUT interface (no interfaces collected)", len(text))
	}
	return fmt.Sprintf("invalid bgp local-address (len=%d): neither a valid IP address nor an observed DUT interface", len(text))
}

// validateDomainName checks an RFC 1123 oc-inet:domain-name hostname value.
func validateDomainName(val *gpb.TypedValue) string {
	text := val.GetStringVal()
	if len(text) > 253 || !domainNameRE.MatchString(text) {
		return "invalid oc-inet:domain-name / hostname"
	}
	return ""
}

// validateIdentity returns a validator checking module-qualified OpenConfig identityrefs.
func validateIdentity(modulePrefix string, allowed map[string]bool, label string) ValueValidator {
	return func(val *gpb.TypedValue) string {
		text := val.GetStringVal()
		wantPrefix := modulePrefix + ":"
		if !strings.HasPrefix(text, wantPrefix) {
			return fmt.Sprintf("invalid %s identityref %q (expected module prefix %q)", label, text, wantPrefix)
		}
		identityName := strings.TrimPrefix(text, wantPrefix)
		if !allowed[identityName] {
			return fmt.Sprintf("unknown %s identity %q", label, text)
		}
		return ""
	}
}

// validateEnum returns a validator checking membership in an OpenConfig enum set.
func validateEnum(allowed map[string]bool, label string) ValueValidator {
	return func(val *gpb.TypedValue) string {
		text := val.GetStringVal()
		if !allowed[text] {
			return fmt.Sprintf("invalid %s enum value %q", label, text)
		}
		return ""
	}
}

// validateFiniteRange returns a validator enforcing an inclusive float64 range.
func validateFiniteRange(minVal, maxVal float64, label string) ValueValidator {
	return func(val *gpb.TypedValue) string {
		num := val.GetDoubleVal()
		if num < minVal || num > maxVal {
			return fmt.Sprintf("%s value %g out of plausible range [%g, %g]", label, num, minVal, maxVal)
		}
		return ""
	}
}

// bgpLocalAddrObservation defers contextual BGP local-address checks until all interfaces are collected.
type bgpLocalAddrObservation struct {
	pathResult   *PathResult
	redactedPath string
	elems        []*gpb.PathElem
	val          *gpb.TypedValue
	wantWire     string
	sensitivity  ValueClass
}

// invariantTracker collects values across updates for post-run cross-leaf checks.
type invariantTracker struct {
	seenCompTypes  map[string]bool
	seenInterfaces map[string]bool
	bgpLocalAddrs  []bgpLocalAddrObservation
	mountSize      map[string]uint64
	mountUtil      map[string]uint64
	memAvail       map[string]uint64
	memUtil        map[string]uint64
	rxThresholds   map[string]*transceiverThreshold
}

// transceiverThreshold stores lower and upper optical input-power thresholds per component.
type transceiverThreshold struct {
	hasLowerCrit bool
	lowerCrit    float64
	hasLowerWarn bool
	lowerWarn    float64
	hasUpperWarn bool
	upperWarn    float64
	hasUpperCrit bool
	upperCrit    float64
}

// newInvariantTracker initializes an empty invariantTracker.
func newInvariantTracker() *invariantTracker {
	return &invariantTracker{
		seenCompTypes:  make(map[string]bool),
		seenInterfaces: make(map[string]bool),
		mountSize:      make(map[string]uint64),
		mountUtil:      make(map[string]uint64),
		memAvail:       make(map[string]uint64),
		memUtil:        make(map[string]uint64),
		rxThresholds:   make(map[string]*transceiverThreshold),
	}
}

// recordBGPLocalAddr queues a syntactically valid BGP local-address update for post-collection validation.
func (tracker *invariantTracker) recordBGPLocalAddr(observation bgpLocalAddrObservation) {
	tracker.bgpLocalAddrs = append(tracker.bgpLocalAddrs, observation)
}

// validateBGPLocalAddresses evaluates queued BGP local-address updates against all observed interfaces.
func (tracker *invariantTracker) validateBGPLocalAddresses(config Config) {
	for _, observation := range tracker.bgpLocalAddrs {
		if reason := validateBGPLocalAddressContext(observation.elems, observation.val, tracker.seenInterfaces, config.BGPLocalAddrIPOnly); reason != "" {
			observation.pathResult.FailedUpdates++
			addPathViolation(observation.pathResult, config.TruncationCap, Violation{
				Class:     FailSchemaDomain,
				Path:      observation.redactedPath,
				Reason:    reason,
				GotWire:   DescribeWireType(observation.val),
				WantWire:  observation.wantWire,
				RawSample: RedactTypedValue(observation.sensitivity, observation.val),
			})
		}
	}
}

// record stores relevant leaf values used to evaluate global and cross-leaf invariants.
func (tracker *invariantTracker) record(canonicalPath string, elems []*gpb.PathElem, val *gpb.TypedValue) {
	if val == nil || val.Value == nil {
		return
	}
	if strings.HasPrefix(canonicalPath, "/interfaces/interface/") {
		if interfaceName, found := KeyValue(elems, "interface", "name"); found && interfaceName != "" {
			tracker.seenInterfaces[interfaceName] = true
		}
	}
	switch canonicalPath {
	case "/components/component/state/type":
		if strVal, ok := val.Value.(*gpb.TypedValue_StringVal); ok && strVal.StringVal != "" {
			tracker.seenCompTypes[strVal.StringVal] = true
		}
	case "/system/mount-points/mount-point/state/size":
		if uintVal, ok := val.Value.(*gpb.TypedValue_UintVal); ok {
			if mountName, found := KeyValue(elems, "mount-point", "name"); found {
				tracker.mountSize[mountName] = uintVal.UintVal
			}
		}
	case "/system/mount-points/mount-point/state/utilized":
		if uintVal, ok := val.Value.(*gpb.TypedValue_UintVal); ok {
			if mountName, found := KeyValue(elems, "mount-point", "name"); found {
				tracker.mountUtil[mountName] = uintVal.UintVal
			}
		}
	case "/components/component/state/memory/available":
		if uintVal, ok := val.Value.(*gpb.TypedValue_UintVal); ok {
			if compName, found := KeyValue(elems, "component", "name"); found {
				tracker.memAvail[compName] = uintVal.UintVal
			}
		}
	case "/components/component/state/memory/utilized":
		if uintVal, ok := val.Value.(*gpb.TypedValue_UintVal); ok {
			if compName, found := KeyValue(elems, "component", "name"); found {
				tracker.memUtil[compName] = uintVal.UintVal
			}
		}
	case "/components/component/transceiver/thresholds/threshold/state/input-power-lower":
		doubleVal, ok := val.Value.(*gpb.TypedValue_DoubleVal)
		if !ok || math.IsNaN(doubleVal.DoubleVal) || math.IsInf(doubleVal.DoubleVal, 0) {
			return
		}
		compName, hasComponent := KeyValue(elems, "component", "name")
		severity, hasSeverity := KeyValue(elems, "threshold", "severity")
		if !hasComponent || !hasSeverity {
			return
		}
		threshold := tracker.getOrCreateThreshold(compName)
		switch normalizeSeverity(severity) {
		case "CRITICAL":
			threshold.hasLowerCrit, threshold.lowerCrit = true, doubleVal.DoubleVal
		case "WARNING":
			threshold.hasLowerWarn, threshold.lowerWarn = true, doubleVal.DoubleVal
		}
	case "/components/component/transceiver/thresholds/threshold/state/input-power-upper":
		doubleVal, ok := val.Value.(*gpb.TypedValue_DoubleVal)
		if !ok || math.IsNaN(doubleVal.DoubleVal) || math.IsInf(doubleVal.DoubleVal, 0) {
			return
		}
		compName, hasComponent := KeyValue(elems, "component", "name")
		severity, hasSeverity := KeyValue(elems, "threshold", "severity")
		if !hasComponent || !hasSeverity {
			return
		}
		threshold := tracker.getOrCreateThreshold(compName)
		switch normalizeSeverity(severity) {
		case "CRITICAL":
			threshold.hasUpperCrit, threshold.upperCrit = true, doubleVal.DoubleVal
		case "WARNING":
			threshold.hasUpperWarn, threshold.upperWarn = true, doubleVal.DoubleVal
		}
	}
}

// normalizeSeverity strips any module prefix from a threshold severity identity.
func normalizeSeverity(severity string) string {
	if colonPos := strings.LastIndex(severity, ":"); colonPos >= 0 {
		return severity[colonPos+1:]
	}
	return severity
}

// getOrCreateThreshold returns the tracked transceiverThreshold for a component.
func (tracker *invariantTracker) getOrCreateThreshold(compName string) *transceiverThreshold {
	threshold, exists := tracker.rxThresholds[compName]
	if !exists {
		threshold = &transceiverThreshold{}
		tracker.rxThresholds[compName] = threshold
	}
	return threshold
}

// evaluate runs all global and cross-leaf invariant checks and returns their results.
func (tracker *invariantTracker) evaluate(maxViolations int) []*InvariantResult {
	var results []*InvariantResult

	// Verify all 7 required component types were observed.
	compResult := &InvariantResult{Name: "required_component_types"}
	for _, requiredType := range RequiredComponentTypes {
		if !tracker.seenCompTypes[requiredType] {
			addInvariantViolation(compResult, maxViolations, Violation{
				Class:  FailMissingCompType,
				Path:   "/components/component/state/type",
				Reason: fmt.Sprintf("required component identity %q was not observed on DUT", requiredType),
			})
		}
	}
	results = append(results, compResult)

	// Verify mount-point utilized <= size.
	mountResult := &InvariantResult{Name: "mount_point_utilized_le_size"}
	for _, mountName := range sortedKeysUint(tracker.mountUtil) {
		utilized := tracker.mountUtil[mountName]
		if mountSize, found := tracker.mountSize[mountName]; found && utilized > mountSize {
			addInvariantViolation(mountResult, maxViolations, Violation{
				Class:  FailCrossLeafInvariant,
				Path:   fmt.Sprintf("/system/mount-points/mount-point[name=%s]/state", mountName),
				Reason: fmt.Sprintf("utilized (%d) > size (%d)", utilized, mountSize),
			})
		}
	}
	results = append(results, mountResult)

	// Verify component memory utilized <= available per openconfig-platform.yang.
	memResult := &InvariantResult{Name: "component_memory_utilized_le_available"}
	for _, compName := range sortedKeysUint(tracker.memUtil) {
		utilized := tracker.memUtil[compName]
		if available, found := tracker.memAvail[compName]; found && utilized > available {
			addInvariantViolation(memResult, maxViolations, Violation{
				Class:  FailCrossLeafInvariant,
				Path:   fmt.Sprintf("/components/component[name=%s]/state/memory", compName),
				Reason: fmt.Sprintf("utilized (%d) > available (%d)", utilized, available),
			})
		}
	}
	results = append(results, memResult)

	// Verify transceiver thresholds obey lower_crit <= lower_warn <= upper_warn <= upper_crit.
	rxResult := &InvariantResult{Name: "transceiver_input_power_threshold_order"}
	for _, compName := range sortedKeysThreshold(tracker.rxThresholds) {
		threshold := tracker.rxThresholds[compName]
		thresholdPath := fmt.Sprintf("/components/component[name=%s]/transceiver/thresholds", compName)
		if threshold.hasLowerCrit && threshold.hasLowerWarn && threshold.lowerCrit > threshold.lowerWarn {
			addInvariantViolation(rxResult, maxViolations, Violation{
				Class:  FailCrossLeafInvariant,
				Path:   thresholdPath,
				Reason: fmt.Sprintf("input-power-lower CRITICAL (%g) > WARNING (%g)", threshold.lowerCrit, threshold.lowerWarn),
			})
		}
		if threshold.hasLowerWarn && threshold.hasUpperWarn && threshold.lowerWarn > threshold.upperWarn {
			addInvariantViolation(rxResult, maxViolations, Violation{
				Class:  FailCrossLeafInvariant,
				Path:   thresholdPath,
				Reason: fmt.Sprintf("input-power-lower WARNING (%g) > input-power-upper WARNING (%g)", threshold.lowerWarn, threshold.upperWarn),
			})
		}
		if threshold.hasUpperWarn && threshold.hasUpperCrit && threshold.upperWarn > threshold.upperCrit {
			addInvariantViolation(rxResult, maxViolations, Violation{
				Class:  FailCrossLeafInvariant,
				Path:   thresholdPath,
				Reason: fmt.Sprintf("input-power-upper WARNING (%g) > CRITICAL (%g)", threshold.upperWarn, threshold.upperCrit),
			})
		}
	}
	results = append(results, rxResult)

	return results
}

// addInvariantViolation appends violation up to maxViolations while tracking total count.
func addInvariantViolation(result *InvariantResult, maxViolations int, violation Violation) {
	result.TotalViolCount++
	if maxViolations <= 0 || len(result.Violations) < maxViolations {
		result.Violations = append(result.Violations, violation)
	}
}

// --- Standard OpenConfig 82-path catalog ---

var (
	allCoreComponentTypes = []string{
		"CHASSIS",
		"FAN",
		"OPERATING_SYSTEM",
		"PORT",
		"POWER_SUPPLY",
		"SENSOR",
		"STORAGE",
	}
	transceiverPlatformTypes = []string{"TRANSCEIVER"}
	sensorPlatformTypes      = []string{"SENSOR"}
	chassisPlatformTypes     = []string{"CHASSIS"}
)

// StandardOCPaths returns the 82 standard OpenConfig query PathSpecs across 8 batches.
func StandardOCPaths() []PathSpec {
	return []PathSpec{
		// --- Batch 1 (8 paths) ---
		{
			ID:           "system_process_cpu_utilization",
			Domain:       "system",
			QueryPath:    "/system/processes/process/state/cpu-utilization",
			Batch:        1,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, 100, "oc-types:percentage"),
		},
		{
			ID:            "component_oper_status",
			Domain:        "platform",
			QueryPath:     "/components/component/state/oper-status",
			Batch:         1,
			ExpectedWire:  WireString,
			PlatformTypes: allCoreComponentTypes,
			Validate:      validateIdentity("openconfig-platform-types", componentOperStatusIdentities, "COMPONENT_OPER_STATUS"),
		},
		{
			ID:           "system_state_container",
			Domain:       "system",
			QueryPath:    "/system/state",
			Batch:        1,
			IsContainer:  true,
			ExpectedWire: WireAnyContainer,
		},
		{
			ID:           "system_mount_point_size",
			Domain:       "system",
			QueryPath:    "/system/mount-points/mount-point/state/size",
			Batch:        1,
			ExpectedWire: WireUint,
		},
		{
			ID:           "system_mount_point_utilized",
			Domain:       "system",
			QueryPath:    "/system/mount-points/mount-point/state/utilized",
			Batch:        1,
			ExpectedWire: WireUint,
		},
		{
			ID:            "component_temperature_instant",
			Domain:        "platform",
			QueryPath:     "/components/component/state/temperature/instant",
			Batch:         1,
			ExpectedWire:  WireDouble,
			PlatformTypes: sensorPlatformTypes,
			Validate:      validateFiniteRange(-100, 250, "temperature (C)"),
		},
		{
			ID:           "ha_group_state",
			Domain:       "ha_groups",
			QueryPath:    "/ha-groups/ha-group/state/ha-state",
			Batch:        1,
			ExpectedWire: WireString,
			Validate:     validateEnum(haStateEnums, "ha-state"),
		},
		{
			ID:           "system_up_time",
			Domain:       "system",
			QueryPath:    "/system/state/up-time",
			Batch:        1,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(1, math.MaxUint64, "oc-types:timeticks64 (ns)"),
		},

		// --- Batch 2 (12 paths) ---
		{
			ID:           "interface_admin_status",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/admin-status",
			Batch:        2,
			ExpectedWire: WireString,
			Validate:     validateEnum(interfaceAdminStatusEnums, "admin-status"),
		},
		{
			ID:           "interface_in_broadcast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-broadcast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_in_multicast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-multicast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_in_octets",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-octets",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_in_unicast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-unicast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_out_broadcast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-broadcast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_out_multicast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-multicast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_out_octets",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-octets",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_out_unicast_pkts",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-unicast-pkts",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_in_discards",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-discards",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_in_errors",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/in-errors",
			Batch:        2,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_oper_status",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/oper-status",
			Batch:        2,
			ExpectedWire: WireString,
			Validate:     validateEnum(interfaceOperStatusEnums, "oper-status"),
		},

		// --- Batch 3 (9 paths) ---
		{
			ID:           "interface_out_discards",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-discards",
			Batch:        3,
			ExpectedWire: WireUint,
		},
		{
			ID:           "interface_out_errors",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/counters/out-errors",
			Batch:        3,
			ExpectedWire: WireUint,
		},
		{
			ID:            "component_type",
			Domain:        "platform",
			QueryPath:     "/components/component/state/type",
			Batch:         3,
			ExpectedWire:  WireString,
			PlatformTypes: allCoreComponentTypes,
			Validate:      validateIdentity("openconfig-platform-types", componentTypeIdentities, "OPENCONFIG_COMPONENT"),
		},
		{
			ID:               "component_description",
			Domain:           "platform",
			QueryPath:        "/components/component/state/description",
			Batch:            3,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveDescription,
			PlatformTypes:    allCoreComponentTypes,
		},
		{
			ID:            "component_name",
			Domain:        "platform",
			QueryPath:     "/components/component/state/name",
			Batch:         3,
			ExpectedWire:  WireString,
			PlatformTypes: allCoreComponentTypes,
		},
		{
			ID:               "component_serial_no",
			Domain:           "platform",
			QueryPath:        "/components/component/state/serial-no",
			Batch:            3,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveSerial,
			PlatformTypes:    allCoreComponentTypes,
		},
		{
			ID:               "component_software_version",
			Domain:           "platform",
			QueryPath:        "/components/component/state/software-version",
			Batch:            3,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			PlatformTypes:    allCoreComponentTypes,
		},
		{
			ID:               "component_mfg_name",
			Domain:           "platform",
			QueryPath:        "/components/component/state/mfg-name",
			Batch:            3,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			PlatformTypes:    allCoreComponentTypes,
		},
		{
			ID:            "component_storage_container",
			Domain:        "platform",
			QueryPath:     "/components/component/storage",
			Batch:         3,
			IsContainer:   true,
			ExpectedWire:  WireAnyContainer,
			PlatformTypes: []string{"STORAGE"},
		},

		// --- Batch 4 (12 paths) ---
		{
			ID:               "interface_description",
			Domain:           "interfaces",
			QueryPath:        "/interfaces/interface/state/description",
			Batch:            4,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveDescription,
		},
		{
			ID:           "subinterface_container",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface",
			Batch:        4,
			IsContainer:  true,
			ExpectedWire: WireAnyContainer,
		},
		{
			ID:               "subinterface_description",
			Domain:           "interfaces",
			QueryPath:        "/interfaces/interface/subinterfaces/subinterface/state/description",
			Batch:            4,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveDescription,
		},
		{
			ID:           "subinterface_ifindex",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface/state/ifindex",
			Batch:        4,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint32, "uint32 ifindex"),
		},
		{
			ID:           "interface_ifindex",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/ifindex",
			Batch:        4,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint32, "uint32 ifindex"),
		},
		{
			ID:           "subinterface_oper_status",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface/state/oper-status",
			Batch:        4,
			ExpectedWire: WireString,
			Validate:     validateEnum(interfaceOperStatusEnums, "oper-status"),
		},
		{
			ID:           "interface_type",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/state/type",
			Batch:        4,
			ExpectedWire: WireString,
			Validate:     validateIdentity("iana-if-type", interfaceTypeIdentities, "iana-if-type"),
		},
		{
			ID:            "component_chassis_state_container",
			Domain:        "platform",
			QueryPath:     "/components/component[name=chassis]/state",
			Batch:         4,
			IsContainer:   true,
			ExpectedWire:  WireAnyContainer,
			PlatformTypes: chassisPlatformTypes,
		},
		{
			ID:           "system_hostname",
			Domain:       "system",
			QueryPath:    "/system/state/hostname",
			Batch:        4,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveHostname,
			Validate:     validateDomainName,
		},
		{
			ID:           "lacp_member_oper_key",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/oper-key",
			Batch:        4,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint16, "uint16 oper-key"),
		},
		{
			ID:           "lacp_member_state_container",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state",
			Batch:        4,
			IsContainer:  true,
			ExpectedWire: WireAnyContainer,
		},
		{
			ID:           "lacp_member_system_id",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/system-id",
			Batch:        4,
			ExpectedWire: WireString,
			Validate:     validateMACAddress,
		},

		// --- Batch 5 (11 paths) ---
		{
			ID:           "lacp_member_partner_key",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/partner-key",
			Batch:        5,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint16, "uint16 partner-key"),
		},
		{
			ID:           "lacp_member_partner_id",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/partner-id",
			Batch:        5,
			ExpectedWire: WireString,
			Validate:     validateMACAddress,
		},
		{
			ID:            "component_memory_utilized",
			Domain:        "platform",
			QueryPath:     "/components/component/state/memory/utilized",
			Batch:         5,
			ExpectedWire:  WireUint,
			PlatformTypes: allCoreComponentTypes,
		},
		{
			ID:            "component_memory_available",
			Domain:        "platform",
			QueryPath:     "/components/component/state/memory/available",
			Batch:         5,
			ExpectedWire:  WireUint,
			PlatformTypes: allCoreComponentTypes,
		},
		{
			ID:           "system_cpu_0_total_instant",
			Domain:       "system",
			QueryPath:    "/system/cpus/cpu[index=0]/state/total/instant",
			Batch:        5,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, 100, "oc-types:percentage"),
		},
		{
			ID:           "system_cpu_all_total_instant",
			Domain:       "system",
			QueryPath:    "/system/cpus/cpu[index=ALL]/state/total/instant",
			Batch:        5,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, 100, "oc-types:percentage"),
		},
		{
			ID:            "component_temperature_container",
			Domain:        "platform",
			QueryPath:     "/components/component[name=*]/state/temperature",
			Batch:         5,
			IsContainer:   true,
			ExpectedWire:  WireAnyContainer,
			PlatformTypes: sensorPlatformTypes,
		},
		{
			ID:           "interface_ethernet_port_speed",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/ethernet/state/port-speed",
			Batch:        5,
			ExpectedWire: WireString,
			Validate:     validateIdentity("openconfig-if-ethernet", ethernetSpeedIdentities, "ETHERNET_SPEED"),
		},
		{
			ID:           "interface_ethernet_mac_address",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/ethernet/state/mac-address",
			Batch:        5,
			ExpectedWire: WireString,
			Validate:     validateMACAddress,
		},
		{
			ID:           "interface_ethernet_hw_mac_address",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/ethernet/state/hw-mac-address",
			Batch:        5,
			ExpectedWire: WireString,
			Validate:     validateMACAddress,
		},
		{
			ID:           "ha_group_mode",
			Domain:       "ha_groups",
			QueryPath:    "/ha-groups/ha-group/state/ha-mode",
			Batch:        5,
			ExpectedWire: WireString,
			Validate:     validateEnum(haModeEnums, "ha-mode"),
		},

		// --- Batch 6 (10 paths) ---
		{
			ID:           "bgp_neighbor_session_state",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state",
			Batch:        6,
			ExpectedWire: WireString,
			Validate:     validateEnum(bgpSessionStateEnums, "session-state"),
		},
		{
			ID:           "bgp_neighbor_enabled",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/enabled",
			Batch:        6,
			ExpectedWire: WireBool,
		},
		{
			ID:           "bgp_neighbor_peer_as",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/peer-as",
			Batch:        6,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint32, "oc-inet:as-number"),
		},
		{
			ID:           "bgp_neighbor_address",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/neighbor-address",
			Batch:        6,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveIP,
			Validate:     validateIPAddress,
		},
		{
			ID:           "bgp_neighbor_local_address",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/local-address",
			Batch:        6,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveIP,
			Validate:     validateBGPLocalAddress,
		},
		{
			ID:           "bgp_global_as",
			Domain:       "bgp",
			QueryPath:    "/network-instances/network-instance/protocols/protocol/bgp/global/state/as",
			Batch:        6,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint32, "oc-inet:as-number"),
		},
		{
			ID:                "nat_total_translation_failures",
			Domain:            "nat",
			QueryPath:         "/nat/state/counters/total-translation-failures",
			Batch:             6,
			ExpectedWire:      WireUint,
			SkipOCSchemaCheck: true, // openconfig-nat.yang is not compiled into ondatra/gnmi/oc.
		},
		{
			ID:           "subinterface_ipv4_prefix_length",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/prefix-length",
			Batch:        6,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, 32, "uint8 IPv4 prefix-length"),
		},
		{
			ID:           "subinterface_ipv4_neighbor_lla",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address",
			Batch:        6,
			ExpectedWire: WireString,
			Validate:     validatePhysAddress,
		},
		{
			ID:           "subinterface_ipv6_prefix_length",
			Domain:       "interfaces",
			QueryPath:    "/interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/prefix-length",
			Batch:        6,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, 128, "uint8 IPv6 prefix-length"),
		},

		// --- Batch 7 (12 paths) ---
		{
			ID:               "lldp_interface_port_description",
			Domain:           "lldp",
			QueryPath:        "/lldp/interfaces/interface/state/port-description",
			Batch:            7,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveDescription,
		},
		{
			ID:           "lldp_neighbor_chassis_id",
			Domain:       "lldp",
			QueryPath:    "/lldp/interfaces/interface/neighbors/neighbor/state/chassis-id",
			Batch:        7,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveNeighbor,
		},
		{
			ID:           "lldp_neighbor_chassis_id_type",
			Domain:       "lldp",
			QueryPath:    "/lldp/interfaces/interface/neighbors/neighbor/state/chassis-id-type",
			Batch:        7,
			ExpectedWire: WireString,
			Validate:     validateEnum(lldpChassisIDTypeEnums, "chassis-id-type"),
		},
		{
			ID:           "lldp_neighbor_port_id",
			Domain:       "lldp",
			QueryPath:    "/lldp/interfaces/interface/neighbors/neighbor/state/port-id",
			Batch:        7,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveNeighbor,
		},
		{
			ID:           "lldp_neighbor_port_id_type",
			Domain:       "lldp",
			QueryPath:    "/lldp/interfaces/interface/neighbors/neighbor/state/port-id-type",
			Batch:        7,
			ExpectedWire: WireString,
			Validate:     validateEnum(lldpPortIDTypeEnums, "port-id-type"),
		},
		{
			ID:           "lldp_neighbor_system_name",
			Domain:       "lldp",
			QueryPath:    "/lldp/interfaces/interface/neighbors/neighbor/state/system-name",
			Batch:        7,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveNeighbor,
		},
		{
			ID:            "transceiver_channel_input_power_instant",
			Domain:        "transceiver",
			QueryPath:     "/components/component/transceiver/physical-channels/channel/state/input-power/instant",
			Batch:         7,
			ExpectedWire:  WireDouble,
			PlatformTypes: transceiverPlatformTypes,
			Validate:      validateFiniteRange(-100, 100, "optical input-power (dBm)"),
		},
		{
			ID:            "transceiver_threshold_warning_input_power_lower",
			Domain:        "transceiver",
			QueryPath:     "/components/component/transceiver/thresholds/threshold[severity=WARNING]/state/input-power-lower",
			Batch:         7,
			ExpectedWire:  WireDouble,
			PlatformTypes: transceiverPlatformTypes,
			Validate:      validateFiniteRange(-100, 100, "input-power-lower WARNING (dBm)"),
		},
		{
			ID:            "transceiver_threshold_critical_input_power_lower",
			Domain:        "transceiver",
			QueryPath:     "/components/component/transceiver/thresholds/threshold[severity=CRITICAL]/state/input-power-lower",
			Batch:         7,
			ExpectedWire:  WireDouble,
			PlatformTypes: transceiverPlatformTypes,
			Validate:      validateFiniteRange(-100, 100, "input-power-lower CRITICAL (dBm)"),
		},
		{
			ID:            "transceiver_threshold_warning_input_power_upper",
			Domain:        "transceiver",
			QueryPath:     "/components/component/transceiver/thresholds/threshold[severity=WARNING]/state/input-power-upper",
			Batch:         7,
			ExpectedWire:  WireDouble,
			PlatformTypes: transceiverPlatformTypes,
			Validate:      validateFiniteRange(-100, 100, "input-power-upper WARNING (dBm)"),
		},
		{
			ID:            "transceiver_threshold_critical_input_power_upper",
			Domain:        "transceiver",
			QueryPath:     "/components/component/transceiver/thresholds/threshold[severity=CRITICAL]/state/input-power-upper",
			Batch:         7,
			ExpectedWire:  WireDouble,
			PlatformTypes: transceiverPlatformTypes,
			Validate:      validateFiniteRange(-100, 100, "input-power-upper CRITICAL (dBm)"),
		},
		{
			ID:           "system_alarm_resource",
			Domain:       "system",
			QueryPath:    "/system/alarms/alarm/state/resource",
			Batch:        7,
			ExpectedWire: WireString,
		},

		// --- Batch 8 (8 paths) ---
		{
			ID:           "lacp_member_port_num",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/port-num",
			Batch:        8,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint16, "uint16 port-num"),
		},
		{
			ID:           "lacp_member_partner_port_num",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/partner-port-num",
			Batch:        8,
			ExpectedWire: WireUint,
			Validate:     validateUintRange(0, math.MaxUint16, "uint16 partner-port-num"),
		},
		{
			ID:           "lacp_member_distributing",
			Domain:       "lacp",
			QueryPath:    "/lacp/interfaces/interface/members/member/state/distributing",
			Batch:        8,
			ExpectedWire: WireBool,
		},
		{
			ID:               "component_part_no",
			Domain:           "platform",
			QueryPath:        "/components/component/state/part-no",
			Batch:            8,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			PlatformTypes:    allCoreComponentTypes,
		},
		{
			ID:           "lldp_chassis_id",
			Domain:       "lldp",
			QueryPath:    "/lldp/state/chassis-id",
			Batch:        8,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveNeighbor,
		},
		{
			ID:           "lldp_chassis_id_type",
			Domain:       "lldp",
			QueryPath:    "/lldp/state/chassis-id-type",
			Batch:        8,
			ExpectedWire: WireString,
			Validate:     validateEnum(lldpChassisIDTypeEnums, "chassis-id-type"),
		},
		{
			ID:           "lldp_system_name",
			Domain:       "lldp",
			QueryPath:    "/lldp/state/system-name",
			Batch:        8,
			ExpectedWire: WireString,
			Sensitivity:  ClassSensitiveHostname,
		},
		{
			ID:               "lldp_system_description",
			Domain:           "lldp",
			QueryPath:        "/lldp/state/system-description",
			Batch:            8,
			ExpectedWire:     WireString,
			AllowEmptyString: true,
			Sensitivity:      ClassSensitiveDescription,
		},
	}
}

// CanonicalLeafPaths returns sorted, deduplicated unkeyed leaf paths from StandardOCPaths.
func CanonicalLeafPaths() ([]string, error) {
	seen := make(map[string]bool)
	for _, spec := range StandardOCPaths() {
		if spec.IsContainer {
			continue
		}
		canonicalPath, err := CanonicalQueryPath(spec.QueryPath)
		if err != nil {
			return nil, err
		}
		seen[canonicalPath] = true
	}
	paths := make([]string, 0, len(seen))
	for canonicalPath := range seen {
		paths = append(paths, canonicalPath)
	}
	sort.Strings(paths)
	return paths, nil
}

// --- Batched gNMI Subscribe ONCE runner with split fallback ---

const minEpochNanoseconds = int64(1_000_000_000_000_000_000) // ~2001-09-09 in ns.

// parsedSpec pairs a PathSpec with its parsed gNMI path and result container.
type parsedSpec struct {
	spec   PathSpec
	path   *gpb.Path
	result *PathResult
}

// capturedUpdate holds one flattened gNMI notification update with receive time.
type capturedUpdate struct {
	timestamp int64
	recvTime  time.Time
	elems     []*gpb.PathElem
	canonical string
	val       *gpb.TypedValue
}

// Run executes batched gNMI Subscribe ONCE queries with per-path split fallback.
func Run(ctx context.Context, client gpb.GNMIClient, vendor string, specs []PathSpec, config Config) *Report {
	if config.BatchTimeout <= 0 {
		config.BatchTimeout = 45 * time.Second
	}
	if config.MaxRecvMsgSize <= 0 {
		config.MaxRecvMsgSize = 64 << 20
	}
	if config.TruncationCap <= 0 {
		config.TruncationCap = 5
	}

	report := &Report{
		Origin:        config.Origin,
		Vendor:        vendor,
		TotalPaths:    len(specs),
		TruncationCap: config.TruncationCap,
	}

	leafIndex := make(map[string]PathSpec, len(specs))
	batches := make(map[int][]*parsedSpec)

	for _, spec := range specs {
		pathResult := &PathResult{Spec: spec}
		parsedPath, err := ParsePath(spec.QueryPath, config.Origin)
		if err != nil {
			pathResult.GRPCError = fmt.Sprintf("invalid query path: %v", err)
			addPathViolation(pathResult, config.TruncationCap, Violation{
				Class:  FailSchemaDomain,
				Path:   spec.QueryPath,
				Reason: pathResult.GRPCError,
			})
			report.PathResults = append(report.PathResults, pathResult)
			continue
		}
		if !spec.IsContainer {
			canonicalPath := CanonicalPath(parsedPath.GetElem())
			if _, exists := leafIndex[canonicalPath]; !exists {
				leafIndex[canonicalPath] = spec
			}
		}
		entry := &parsedSpec{spec: spec, path: parsedPath, result: pathResult}
		report.PathResults = append(report.PathResults, pathResult)
		batches[spec.Batch] = append(batches[spec.Batch], entry)
	}

	batchIDs := make([]int, 0, len(batches))
	for batchID := range batches {
		batchIDs = append(batchIDs, batchID)
	}
	sort.Ints(batchIDs)

	tracker := newInvariantTracker()

	for batchIndex, batchID := range batchIDs {
		if ctx.Err() != nil {
			report.StoppedEarly = true
			report.StopReason = fmt.Sprintf("context cancelled before batch %d: %v", batchID, ctx.Err())
			for _, entry := range batches[batchID] {
				recordTimeoutViolation(entry.result, config.TruncationCap, false, ctx.Err())
			}
			continue
		}

		batchEntries := batches[batchID]
		updates, synced, rpcErr := subscribeOnce(ctx, client, batchEntries, config)
		if rpcErr != nil && !synced && len(batchEntries) > 1 && shouldSplitFallback(rpcErr) && ctx.Err() == nil {
			// Isolate a single unsupported path so sibling paths still validate.
			for _, entry := range batchEntries {
				if ctx.Err() != nil {
					report.StoppedEarly = true
					report.StopReason = fmt.Sprintf("context cancelled during split fallback in batch %d: %v", batchID, ctx.Err())
					recordTimeoutViolation(entry.result, config.TruncationCap, false, ctx.Err())
					continue
				}
				singleUpdates, singleSynced, singleErr := subscribeOnce(ctx, client, []*parsedSpec{entry}, config)
				evaluateGroup([]*parsedSpec{entry}, singleUpdates, singleSynced, singleErr, leafIndex, tracker, config)
			}
		} else {
			evaluateGroup(batchEntries, updates, synced, rpcErr, leafIndex, tracker, config)
		}

		if batchIndex+1 < len(batchIDs) && config.InterBatchDelay > 0 && ctx.Err() == nil {
			delayTimer := time.NewTimer(config.InterBatchDelay)
			select {
			case <-ctx.Done():
				delayTimer.Stop()
			case <-delayTimer.C:
			}
		}
	}

	sort.Slice(report.PathResults, func(leftIdx, rightIdx int) bool {
		if report.PathResults[leftIdx].Spec.Domain != report.PathResults[rightIdx].Spec.Domain {
			return report.PathResults[leftIdx].Spec.Domain < report.PathResults[rightIdx].Spec.Domain
		}
		return report.PathResults[leftIdx].Spec.ID < report.PathResults[rightIdx].Spec.ID
	})

	tracker.validateBGPLocalAddresses(config)

	for _, pathResult := range report.PathResults {
		if pathResult.Passed() {
			report.PassedPaths++
		} else {
			report.FailedPaths++
		}
	}

	report.Invariants = tracker.evaluate(config.TruncationCap)
	return report
}

// shouldSplitFallback reports whether a pre-sync gRPC error warrants per-path retry.
func shouldSplitFallback(err error) bool {
	if err == nil {
		return false
	}
	grpcStatus, ok := status.FromError(err)
	if !ok {
		return false
	}
	switch grpcStatus.Code() {
	case codes.InvalidArgument, codes.Unimplemented, codes.NotFound, codes.PermissionDenied, codes.FailedPrecondition:
		return true
	default:
		return false
	}
}

// subscribeOnce runs one gNMI Subscribe ONCE stream for a batch of paths.
func subscribeOnce(parentCtx context.Context, client gpb.GNMIClient, batchEntries []*parsedSpec, config Config) ([]capturedUpdate, bool, error) {
	rpcCtx, cancel := context.WithTimeout(parentCtx, config.BatchTimeout)
	defer cancel()

	stream, err := client.Subscribe(rpcCtx, grpc.MaxCallRecvMsgSize(config.MaxRecvMsgSize))
	if err != nil {
		return nil, false, err
	}

	subscriptions := make([]*gpb.Subscription, 0, len(batchEntries))
	for _, entry := range batchEntries {
		subscriptions = append(subscriptions, &gpb.Subscription{
			Path: entry.path,
		})
	}
	request := &gpb.SubscribeRequest{
		Request: &gpb.SubscribeRequest_Subscribe{
			Subscribe: &gpb.SubscriptionList{
				Prefix:       &gpb.Path{Origin: config.Origin},
				Subscription: subscriptions,
				Mode:         gpb.SubscriptionList_ONCE,
				Encoding:     gpb.Encoding_PROTO,
			},
		},
	}
	if err := stream.Send(request); err != nil {
		return nil, false, err
	}
	_ = stream.CloseSend()

	var updates []capturedUpdate
	synced := false
	for {
		response, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return updates, synced, nil
		}
		if err != nil {
			return updates, synced, err
		}
		recvNow := time.Now()
		switch payload := response.GetResponse().(type) {
		case *gpb.SubscribeResponse_SyncResponse:
			if payload.SyncResponse {
				synced = true
			}
		case *gpb.SubscribeResponse_Update:
			notification := payload.Update
			timestampNS := notification.GetTimestamp()
			for _, rawUpdate := range notification.GetUpdate() {
				elems := JoinElems(notification.GetPrefix(), rawUpdate.GetPath())
				if len(elems) == 0 {
					continue
				}
				updates = append(updates, capturedUpdate{
					timestamp: timestampNS,
					recvTime:  recvNow,
					elems:     elems,
					canonical: CanonicalPath(elems),
					val:       rawUpdate.GetVal(),
				})
			}
		}
	}
}

// evaluateGroup validates captured updates against every matching PathSpec in a batch.
func evaluateGroup(
	batchEntries []*parsedSpec,
	updates []capturedUpdate,
	synced bool,
	rpcErr error,
	leafIndex map[string]PathSpec,
	tracker *invariantTracker,
	config Config,
) {
	for _, entry := range batchEntries {
		entry.result.SyncResponse = synced
		if rpcErr != nil {
			entry.result.GRPCError = formatRPCError(rpcErr)
		}
	}

	for _, update := range updates {
		tracker.record(update.canonical, update.elems, update.val)
		for _, entry := range batchEntries {
			if !MatchElems(entry.path.GetElem(), entry.spec.IsContainer, update.elems) {
				continue
			}
			pathResult := entry.result
			pathResult.UpdateCount++

			redactedPath := FormatPathRedacted(update.elems)
			if config.CheckTimestamps {
				if tsErr := checkTimestamp(update.timestamp, update.recvTime, config.ClockSkewTolerance); tsErr != "" {
					pathResult.FailedUpdates++
					addPathViolation(pathResult, config.TruncationCap, Violation{
						Class:  FailTimestampEncoding,
						Path:   redactedPath,
						Reason: tsErr,
					})
					continue
				}
			}

			var failClass FailureClass
			var reason string
			sensitivity := entry.spec.Sensitivity
			if entry.spec.IsContainer {
				failClass, reason, sensitivity = ValidateContainerLeaf(update.canonical, update.val, leafIndex)
			} else {
				failClass, reason = ValidateLeafUpdate(entry.spec, update.val)
				if failClass == "" && entry.spec.Validate == nil && !entry.spec.SkipOCSchemaCheck {
					if schemaEntry, found := ResolveOCSchemaEntry(update.canonical); found {
						if isIPLeaf, ipFailClass, ipReason := validateYANGIPValue(update.canonical, schemaEntry, update.val); isIPLeaf {
							sensitivity = ClassSensitiveIP
							failClass, reason = ipFailClass, ipReason
						}
					}
				}
			}
			if failClass != "" {
				pathResult.FailedUpdates++
				addPathViolation(pathResult, config.TruncationCap, Violation{
					Class:     failClass,
					Path:      redactedPath,
					Reason:    reason,
					GotWire:   DescribeWireType(update.val),
					WantWire:  entry.spec.ExpectedWire.String(),
					RawSample: RedactTypedValue(sensitivity, update.val),
				})
			} else if keyErr := validatePathIPKeys(update.elems); keyErr != "" {
				pathResult.FailedUpdates++
				addPathViolation(pathResult, config.TruncationCap, Violation{
					Class:  FailSchemaDomain,
					Path:   redactedPath,
					Reason: keyErr,
				})
			} else if update.canonical == bgpLocalAddressCanonicalPath {
				tracker.recordBGPLocalAddr(bgpLocalAddrObservation{
					pathResult:   pathResult,
					redactedPath: redactedPath,
					elems:        update.elems,
					val:          update.val,
					wantWire:     entry.spec.ExpectedWire.String(),
					sensitivity:  sensitivity,
				})
			}
		}
	}

	for _, entry := range batchEntries {
		pathResult := entry.result
		if rpcErr != nil {
			grpcStatus, ok := status.FromError(rpcErr)
			if (ok && grpcStatus.Code() == codes.DeadlineExceeded) || errors.Is(rpcErr, context.DeadlineExceeded) {
				recordTimeoutViolation(pathResult, config.TruncationCap, synced, rpcErr)
			} else {
				addPathViolation(pathResult, config.TruncationCap, Violation{
					Class:  FailGRPCError,
					Path:   entry.spec.QueryPath,
					Reason: fmt.Sprintf("gRPC error (sync_response=%t): %s", synced, formatRPCError(rpcErr)),
				})
			}
			continue
		}
		if pathResult.UpdateCount == 0 {
			addPathViolation(pathResult, config.TruncationCap, Violation{
				Class:  FailEmptyAfterSync,
				Path:   entry.spec.QueryPath,
				Reason: fmt.Sprintf("data fetched was empty (sync_response=%t)", synced),
			})
		} else if !synced {
			addPathViolation(pathResult, config.TruncationCap, Violation{
				Class:  FailTimeoutNoSync,
				Path:   entry.spec.QueryPath,
				Reason: fmt.Sprintf("stream ended with %d update(s) but sync_response=false", pathResult.UpdateCount),
			})
		}
	}
}

// checkTimestamp verifies that a notification timestamp is a valid Unix nanosecond value.
func checkTimestamp(timestampNS int64, recvTime time.Time, maxSkew time.Duration) string {
	if timestampNS <= 0 {
		return "notification timestamp is missing or non-positive"
	}
	if timestampNS < minEpochNanoseconds {
		return fmt.Sprintf("notification timestamp %d is not in Unix nanoseconds", timestampNS)
	}
	if maxSkew > 0 {
		maxAllowed := recvTime.Add(maxSkew).UnixNano()
		minAllowed := recvTime.Add(-maxSkew).UnixNano()
		if timestampNS > maxAllowed || timestampNS < minAllowed {
			return fmt.Sprintf("notification timestamp skew exceeds local receive time by more than %s", maxSkew)
		}
	}
	return ""
}

// recordTimeoutViolation logs a deadline-exceeded or cancellation violation on a path.
func recordTimeoutViolation(pathResult *PathResult, maxViolations int, synced bool, err error) {
	if pathResult.GRPCError == "" {
		pathResult.GRPCError = formatRPCError(err)
	}
	addPathViolation(pathResult, maxViolations, Violation{
		Class:  FailTimeoutNoSync,
		Path:   pathResult.Spec.QueryPath,
		Reason: fmt.Sprintf("deadline exceeded / cancelled (sync_response=%t): %s", synced, formatRPCError(err)),
	})
}

// formatRPCError renders a gRPC status code and message when available.
func formatRPCError(err error) string {
	if grpcStatus, ok := status.FromError(err); ok {
		return fmt.Sprintf("%s: %s", grpcStatus.Code(), grpcStatus.Message())
	}
	return err.Error()
}

// addPathViolation appends violation up to maxViolations while tracking total count.
func addPathViolation(pathResult *PathResult, maxViolations int, violation Violation) {
	pathResult.TotalViolCount++
	if maxViolations <= 0 || len(pathResult.Violations) < maxViolations {
		pathResult.Violations = append(pathResult.Violations, violation)
	}
}

// --- Always-on redaction and deterministic summary reporter ---

// redactString hashes a sensitive value into a short non-reversible log token.
func redactString(rawValue string) string {
	if rawValue == "" {
		return "<empty>"
	}
	digest := sha256.Sum256([]byte(rawValue))
	return fmt.Sprintf("<redacted:%s>", hex.EncodeToString(digest[:4]))
}

// RedactTypedValue returns a log-safe string representation of val, redacting sensitive classes.
func RedactTypedValue(class ValueClass, val *gpb.TypedValue) string {
	if val == nil || val.Value == nil {
		return "<nil>"
	}
	if class != ClassPublic {
		return redactString(rawStringForHash(val))
	}
	switch typed := val.Value.(type) {
	case *gpb.TypedValue_StringVal:
		if len(typed.StringVal) > 64 {
			return fmt.Sprintf("%q...(len=%d)", typed.StringVal[:64], len(typed.StringVal))
		}
		return fmt.Sprintf("%q", typed.StringVal)
	case *gpb.TypedValue_UintVal:
		return fmt.Sprintf("%d", typed.UintVal)
	case *gpb.TypedValue_IntVal:
		return fmt.Sprintf("%d", typed.IntVal)
	case *gpb.TypedValue_BoolVal:
		return fmt.Sprintf("%t", typed.BoolVal)
	case *gpb.TypedValue_DoubleVal:
		return fmt.Sprintf("%g", typed.DoubleVal)
	case *gpb.TypedValue_FloatVal:
		return fmt.Sprintf("%g", typed.FloatVal)
	default:
		return fmt.Sprintf("<%s>", DescribeWireType(val))
	}
}

// rawStringForHash converts a TypedValue into canonical text before SHA-256 hashing.
func rawStringForHash(val *gpb.TypedValue) string {
	switch typed := val.Value.(type) {
	case *gpb.TypedValue_StringVal:
		return typed.StringVal
	case *gpb.TypedValue_UintVal:
		return fmt.Sprintf("%d", typed.UintVal)
	case *gpb.TypedValue_IntVal:
		return fmt.Sprintf("%d", typed.IntVal)
	case *gpb.TypedValue_BoolVal:
		return fmt.Sprintf("%t", typed.BoolVal)
	case *gpb.TypedValue_DoubleVal:
		return fmt.Sprintf("%g", typed.DoubleVal)
	default:
		return DescribeWireType(val)
	}
}

// FormatSummary renders a deterministic, redacted end-of-run validation summary.
func (report *Report) FormatSummary() string {
	var builder strings.Builder
	failedInvariants := 0
	for _, invariant := range report.Invariants {
		if !invariant.Passed() {
			failedInvariants++
		}
	}
	fmt.Fprintf(&builder, "=== OpenConfig Schema and Datatype Validation Summary ===\n")
	fmt.Fprintf(&builder, "Vendor: %s | Origin: %q | Paths: %d total, %d passed, %d failed | Invariants failed: %d/%d | Cap/path: %d\n",
		report.Vendor, report.Origin, report.TotalPaths, report.PassedPaths, report.FailedPaths, failedInvariants, len(report.Invariants), report.TruncationCap)
	if report.StoppedEarly {
		fmt.Fprintf(&builder, "WARNING: stopped early: %s\n", report.StopReason)
	}

	if report.FailedPaths > 0 {
		fmt.Fprintf(&builder, "\n--- Failed Paths (%d) ---\n", report.FailedPaths)
		for _, pathResult := range report.PathResults {
			if pathResult.Passed() {
				continue
			}
			fmt.Fprintf(&builder, "[FAIL] %s (%s) | updates=%d failed=%d sync_response=%t\n",
				pathResult.Spec.QueryPath, pathResult.Spec.ID, pathResult.UpdateCount, pathResult.FailedUpdates, pathResult.SyncResponse)
			for _, violation := range pathResult.Violations {
				if violation.RawSample != "" {
					fmt.Fprintf(&builder, "  - [%s] %s: %s (sample=%s)\n", violation.Class, violation.Path, violation.Reason, violation.RawSample)
				} else {
					fmt.Fprintf(&builder, "  - [%s] %s: %s\n", violation.Class, violation.Path, violation.Reason)
				}
			}
			if extra := pathResult.TotalViolCount - len(pathResult.Violations); extra > 0 {
				fmt.Fprintf(&builder, "  ... (+%d more violation(s) truncated; total=%d)\n", extra, pathResult.TotalViolCount)
			}
		}
	}

	if failedInvariants > 0 {
		fmt.Fprintf(&builder, "\n--- Failed Invariants (%d) ---\n", failedInvariants)
		for _, invariant := range report.Invariants {
			if invariant.Passed() {
				continue
			}
			fmt.Fprintf(&builder, "[FAIL] invariant/%s | violations=%d\n", invariant.Name, invariant.TotalViolCount)
			for _, violation := range invariant.Violations {
				fmt.Fprintf(&builder, "  - [%s] %s: %s\n", violation.Class, violation.Path, violation.Reason)
			}
			if extra := invariant.TotalViolCount - len(invariant.Violations); extra > 0 {
				fmt.Fprintf(&builder, "  ... (+%d more violation(s) truncated; total=%d)\n", extra, invariant.TotalViolCount)
			}
		}
	}

	if report.Passed() {
		fmt.Fprintf(&builder, "\nALL %d STANDARD OPENCONFIG PATHS AND %d INVARIANTS PASSED.\n", report.TotalPaths, len(report.Invariants))
	}
	return builder.String()
}

// FormatPathDetail renders a single failed PathResult for subtest logging.
func FormatPathDetail(pathResult *PathResult) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "path=%s updates=%d failed=%d sync_response=%t",
		pathResult.Spec.QueryPath, pathResult.UpdateCount, pathResult.FailedUpdates, pathResult.SyncResponse)
	for _, violation := range pathResult.Violations {
		if violation.RawSample != "" {
			fmt.Fprintf(&builder, "\n  [%s] %s: %s (sample=%s)", violation.Class, violation.Path, violation.Reason, violation.RawSample)
		} else {
			fmt.Fprintf(&builder, "\n  [%s] %s: %s", violation.Class, violation.Path, violation.Reason)
		}
	}
	if extra := pathResult.TotalViolCount - len(pathResult.Violations); extra > 0 {
		fmt.Fprintf(&builder, "\n  ... (+%d more truncated; total=%d)", extra, pathResult.TotalViolCount)
	}
	return builder.String()
}

// sortedKeysUint returns the sorted keys of a uint64 map.
func sortedKeysUint(valuesByKey map[string]uint64) []string {
	keys := make([]string, 0, len(valuesByKey))
	for key := range valuesByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// sortedKeysThreshold returns the sorted component keys of a threshold map.
func sortedKeysThreshold(thresholdsByKey map[string]*transceiverThreshold) []string {
	keys := make([]string, 0, len(thresholdsByKey))
	for key := range thresholdsByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
