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

package mixed_oc_cli_origin_support_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/schemaless"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestBuildMixedOriginSetRequestPreservesMultipleCLIEntries(t *testing.T) {
	ocPath := &gpb.Path{
		Origin: OpenConfigOrigin,
		Elem:   []*gpb.PathElem{{Name: "interfaces"}, {Name: "interface", Key: map[string]string{"name": "Loopback1"}}},
	}
	req := BuildMixedOriginSetRequest(ocPath, []byte(`{"name":"Loopback1"}`), nil, []string{"cli-v4", "cli-v6"})
	if got := len(req.GetUpdate()); got != 2 {
		t.Fatalf("len(Update) = %d, want 2", got)
	}
	if got := len(req.GetReplace()); got != 1 {
		t.Fatalf("len(Replace) = %d, want 1 (OC only)", got)
	}
	if req.GetUpdate()[0].GetPath().GetOrigin() != CLIOrigin || len(req.GetUpdate()[0].GetPath().GetElem()) != 0 {
		t.Errorf("Update[0] path = %v, want origin=cli elem=[]", req.GetUpdate()[0].GetPath())
	}
	if req.GetUpdate()[1].GetVal().GetAsciiVal() != "cli-v6" {
		t.Errorf("Update[1] ascii_val = %q, want cli-v6", req.GetUpdate()[1].GetVal().GetAsciiVal())
	}
}

func TestACLRuleMatchesOutput(t *testing.T) {
	v4Rule := ACLRule{Seq: 10, SrcPrefix: "192.0.2.0/24", DstIP: "203.0.113.1", DstPrefixLen: 32}
	v6Rule := ACLRule{Seq: 20, SrcPrefix: "2001:db8:2::/64", DstIP: "2001:db8:ff::1", DstPrefixLen: 128, IsIPv6: true}
	cases := []struct {
		name string
		out  string
		rule ACLRule
		want bool
	}{
		{"xr_cidr_host", " 10 permit ipv4 192.0.2.0/24 host 203.0.113.1\n", v4Rule, true},
		{"wildcard_host", " 10 permit ip 192.0.2.0 " + strings.Join([]string{"0", "0", "0", "255"}, ".") + " host 203.0.113.1\n", v4Rule, true},
		{"cidr_cidr", " 10 permit ipv4 192.0.2.0/24 203.0.113.1/32\n", v4Rule, true},
		{"v6_host", " 20 permit ipv6 2001:db8:2::/64 host 2001:db8:ff::1\n", v6Rule, true},
		{"wrong_seq", " 99 permit ipv4 192.0.2.0/24 host 203.0.113.1\n", v4Rule, false},
		{"deny_not_permit", " 10 deny ipv4 192.0.2.0/24 host 203.0.113.1\n", v4Rule, false},
	}
	for _, tc := range cases {
		if got := ACLRuleMatchesOutput(tc.out, tc.rule); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestValidateCLIOutputHealthy(t *testing.T) {
	p := CLIOriginProfile{
		InterfaceStatusMarkers:    []string{"interface", "loopback"},
		RestrictedErrorSubstrings: []string{"essential-ops mode", "invalid command"},
	}
	if err := ValidateCLIOutputHealthy("Interface IP-Address Status\nLoopback1 203.0.113.1 Up\n", p, true); err != nil {
		t.Errorf("healthy output rejected: %v", err)
	}
	if err := ValidateCLIOutputHealthy("", p, false); err == nil {
		t.Errorf("empty output unexpectedly accepted")
	}
	if err := ValidateCLIOutputHealthy("% Invalid command (essential-ops mode)", p, true); err == nil {
		t.Errorf("restricted mode output unexpectedly accepted")
	}
	if err := ValidateCLIOutputHealthy("some random banner without markers", p, true); err == nil {
		t.Errorf("output missing structural marker unexpectedly accepted")
	}
}

func TestValidateRejectedGRPCError(t *testing.T) {
	allowed := []codes.Code{codes.InvalidArgument, codes.FailedPrecondition, codes.Aborted}

	for _, okCode := range allowed {
		if err := ValidateRejectedGRPCError(status.Error(okCode, "rejected"), allowed); err != nil {
			t.Errorf("%s rejected: %v", okCode, err)
		}
	}
	for _, bad := range []error{
		nil,
		errors.New("plain non-grpc error"),
		status.Error(codes.Unavailable, "down"),
		status.Error(codes.DeadlineExceeded, "timeout"),
		status.Error(codes.Canceled, "canceled"),
		status.Error(codes.Unauthenticated, "unauth"),
		status.Error(codes.PermissionDenied, "denied"),
		status.Error(codes.Unknown, "commit failed"),
		status.Error(codes.Unknown, ""),
		status.Error(codes.Internal, ""),
		status.Error(codes.Internal, "generic internal failure"),
		status.Error(codes.Internal, `{"cisco-grpc:errors":{"error":[{"error-tag":"operation-failed"}]}}`),
		status.Error(codes.Unimplemented, "unsupported"),
	} {
		if err := ValidateRejectedGRPCError(bad, allowed); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}

func TestIsLivenessGRPCErrorUnwraps(t *testing.T) {
	wrapped := fmt.Errorf("Check C failed: %w", status.Error(codes.Unavailable, "down"))
	if !IsLivenessGRPCError(wrapped) || !IsUnavailableGRPCError(wrapped) {
		t.Errorf("IsLivenessGRPCError/IsUnavailableGRPCError did not unwrap wrapped UNAVAILABLE error")
	}
	wrappedDeadline := fmt.Errorf("Check C failed: %w", status.Error(codes.DeadlineExceeded, "timeout"))
	if !IsLivenessGRPCError(wrappedDeadline) || IsUnavailableGRPCError(wrappedDeadline) {
		t.Errorf("DEADLINE_EXCEEDED classification mismatch (liveness=%v, unavailable=%v)", IsLivenessGRPCError(wrappedDeadline), IsUnavailableGRPCError(wrappedDeadline))
	}
	if !IsLivenessGRPCError(fmt.Errorf("watch timed out: %w", context.DeadlineExceeded)) {
		t.Errorf("context.DeadlineExceeded not treated as liveness error")
	}
	if IsLivenessGRPCError(fmt.Errorf("wrapped: %w", status.Error(codes.InvalidArgument, "bad"))) {
		t.Errorf("InvalidArgument unexpectedly treated as liveness error")
	}
	if !IsNotFoundGRPCError(fmt.Errorf("wrapped: %w", status.Error(codes.NotFound, "missing"))) {
		t.Errorf("IsNotFoundGRPCError did not unwrap wrapped NOT_FOUND error")
	}
	if IsNotFoundGRPCError(status.Error(codes.Internal, "boom")) {
		t.Errorf("Internal unexpectedly treated as NOT_FOUND")
	}
	if !isExecCLIUnsupportedErr(status.Error(codes.Unimplemented, "no cli")) ||
		!isExecCLIUnsupportedErr(errors.ErrUnsupported) ||
		!isExecCLIUnsupportedErr(status.Error(codes.PermissionDenied, "denied")) ||
		!isExecCLIUnsupportedErr(errors.New("generic::permission_denied: not authorized for requesting user/role/mode")) {
		t.Errorf("expected Unimplemented/ErrUnsupported/PermissionDenied to be classified as unsupported/unauthorized exec CLI")
	}
	if isExecCLIUnsupportedErr(status.Error(codes.DeadlineExceeded, "hung")) ||
		isExecCLIUnsupportedErr(status.Error(codes.Unavailable, "down")) ||
		isExecCLIUnsupportedErr(errors.New("permission_denied: parser_server not available")) {
		t.Errorf("transport outage or parser_server error unexpectedly classified as unsupported exec CLI")
	}
}

func TestNotFoundAndRestrictedPrecedence(t *testing.T) {
	p := CLIOriginProfile{
		NotFoundSubstrings:        []string{"no such access-list", "no such configuration item", "not found"},
		RestrictedErrorSubstrings: []string{"parser_server not available", "essential-ops mode", "unsupported"},
	}
	if !isNotFoundResult(nil, "No such access-list gnmi-test-loopback-v4\n", p) {
		t.Errorf("IOS-XR missing ACL output not matched as not-found")
	}
	if !isNotFoundResult(nil, "% No such configuration item(s)\n", p) {
		t.Errorf("IOS-XR missing running-config output not matched as not-found")
	}
	if !hasRestrictedSubstring("parser_server not available: command not found", p) {
		t.Errorf("restricted parser error not detected")
	}
	if err := ValidateCLIOutputHealthy("startup banner without expected markers", CLIOriginProfile{InterfaceStatusMarkers: []string{"interface", "loopback"}}, true); err == nil {
		t.Errorf("startup banner unexpectedly satisfied interface marker check")
	}
}

func TestMarshalOCJSONIETFUsesConfigPaths(t *testing.T) {
	intf := &oc.Interface{
		Name: ygot.String("Loopback1"),
		Type: oc.IETFInterfaces_InterfaceType_softwareLoopback,
	}
	sub := intf.GetOrCreateSubinterface(0)
	sub.GetOrCreateIpv4().GetOrCreateAddress("203.0.113.1").PrefixLength = ygot.Uint8(32)
	b, err := MarshalOCJSONIETF(intf)
	if err != nil {
		t.Fatalf("MarshalOCJSONIETF failed: %v", err)
	}
	got := string(b)
	if !strings.Contains(got, `"openconfig-interfaces:config"`) {
		t.Errorf("expected openconfig-interfaces:config in output, got:\n%s", got)
	}
	if strings.Contains(got, `"state"`) || strings.Contains(got, `"openconfig-interfaces:state"`) {
		t.Errorf("unexpected state container in config-only JSON_IETF output:\n%s", got)
	}
}

func TestExtractNamedACLBlock(t *testing.T) {
	all := "\n--- show access-lists ipv4 ---\n" +
		"ipv4 access-list ipv4-ntp-servers\n" +
		" 10 remark unrelated\n" +
		"ipv4 access-list GNMI-TEST-LOOPBACK-V4\n" +
		" 10 permit ipv4 192.0.2.0/24 host 203.0.113.1\n" +
		" 1001 remark gnmi-1-12-iter-1\n" +
		"ipv4 access-list gnmi-test-loopback-v4\n" +
		" 10 remark wrong-case\n"

	got, ok := ExtractNamedACLBlock(all, "ipv4 access-list GNMI-TEST-LOOPBACK-V4")
	if !ok {
		t.Fatalf("expected to extract uppercase ACL block")
	}
	if !strings.Contains(got, "1001 remark gnmi-1-12-iter-1") || strings.Contains(got, "wrong-case") || strings.Contains(got, "unrelated") {
		t.Errorf("unexpected extracted block:\n%s", got)
	}
	if _, ok := ExtractNamedACLBlock(all, "ipv4 access-list MISSING"); ok {
		t.Errorf("unexpectedly found missing ACL block")
	}
	p := CLIOriginProfile{RestrictedErrorSubstrings: []string{"unsupported", "essential-ops mode"}}
	withIndented := "ipv4 access-list other\n 10 remark unsupported\n"
	if _, found := findRestrictedInTopLevel(withIndented, p); found {
		t.Errorf("indented remark unexpectedly matched top-level restricted check")
	}
	if _, found := findRestrictedInTopLevel("% Invalid command (essential-ops mode)\n", p); !found {
		t.Errorf("top-level essential-ops mode not caught")
	}
}

func TestValidateRawSetRequestSafeAndProfiles(t *testing.T) {
	scopedOC := &gpb.Path{
		Origin: OpenConfigOrigin,
		Elem:   []*gpb.PathElem{{Name: "interfaces"}, {Name: "interface", Key: map[string]string{"name": "Loopback1"}}},
	}
	safeReq := BuildMixedOriginSetRequest(scopedOC, []byte(`{}`), nil, []string{"ipv4 access-list X\n"})
	if err := ValidateRawSetRequestSafe(safeReq); err != nil {
		t.Errorf("safe scoped OC replace + CLI update rejected: %v", err)
	}
	cliReplaceReq := &gpb.SetRequest{Replace: []*gpb.Update{BuildCLIUpdate("ipv4 access-list X\n")}}
	if err := ValidateRawSetRequestSafe(cliReplaceReq); err == nil {
		t.Errorf("unscoped empty-path CLI replace unexpectedly allowed")
	}
	rootOCReplace := &gpb.SetRequest{Replace: []*gpb.Update{{Path: &gpb.Path{Origin: OpenConfigOrigin}}}}
	if err := ValidateRawSetRequestSafe(rootOCReplace); err == nil {
		t.Errorf("root-level OC replace unexpectedly allowed")
	}
	rootDelete := &gpb.SetRequest{Delete: []*gpb.Path{{Origin: OpenConfigOrigin}}}
	if err := ValidateRawSetRequestSafe(rootDelete); err == nil {
		t.Errorf("root-level delete unexpectedly allowed")
	}
	if err := ValidateRawSetRequestSafe(nil); err == nil {
		t.Errorf("nil SetRequest unexpectedly allowed")
	}
	wantProfiles := []struct {
		vendor        ondatra.Vendor
		useGetForCfg  bool
		altCaseAFault bool
		useTestVRF    bool
	}{
		{ondatra.CISCO, true, false, false},
		{ondatra.ARISTA, false, false, false},
		{ondatra.JUNIPER, true, true, true},
		{ondatra.NOKIA, true, false, false},
	}
	for _, wp := range wantProfiles {
		p := lookupCLIOriginProfileByVendor(wp.vendor, nil)
		if p.UseGetForConfig != wp.useGetForCfg || p.UseAlternateCaseAFault != wp.altCaseAFault || p.UseTestVRFForLoopback != wp.useTestVRF {
			t.Errorf("vendor %v profile = (UseGetForConfig=%v, UseAlternateCaseAFault=%v, UseTestVRFForLoopback=%v), want (%v, %v, %v)",
				wp.vendor, p.UseGetForConfig, p.UseAlternateCaseAFault, p.UseTestVRFForLoopback, wp.useGetForCfg, wp.altCaseAFault, wp.useTestVRF)
		}
	}
}

func TestCheckCLIHealthNilGNMIClient(t *testing.T) {
	p := CLIOriginProfile{
		SupportsGNMICLIGet: true,
		InterfaceStatusCmd: "show ipv4 interface brief",
		VersionCmd:         "show version",
	}
	if err := CheckCLIHealth(t.Context(), t, nil, nil, p, time.Second, false, false); err == nil || !strings.Contains(err.Error(), "nil gNMI client") {
		t.Errorf("CheckCLIHealth(nil gnmiClient) = %v, want nil gNMI client error", err)
	}
	arista := lookupCLIOriginProfileByVendor(ondatra.ARISTA, nil)
	if got := strings.TrimSpace(stripIgnoredLinePrefixes("Phone ACL bypass: disabled\n", arista.ACLOutputIgnorePrefixes)); got != "" {
		t.Errorf("stripIgnoredLinePrefixes(banner only) = %q, want empty", got)
	}
	withACL := "Phone ACL bypass: disabled\nIP Access List TEST\n   10 permit ip any any\n"
	if got := stripIgnoredLinePrefixes(withACL, arista.ACLOutputIgnorePrefixes); strings.Contains(got, "Phone ACL bypass") || !strings.Contains(got, "IP Access List TEST") {
		t.Errorf("stripIgnoredLinePrefixes(with ACL) = %q, want ACL preserved without banner", got)
	}
	nokia := lookupCLIOriginProfileByVendor(ondatra.NOKIA, nil)
	if !nokia.SupportsCLIACL || !nokia.SupportsGNMICLIGet || !nokia.OperationalACLIncludesRemarks || nokia.MatchACLRule == nil || nokia.InterfaceStatusCmd != "/show interface brief" {
		t.Errorf("Nokia profile = (SupportsCLIACL=%v, SupportsGNMICLIGet=%v, OperationalACLIncludesRemarks=%v, MatchACLRule=%v, InterfaceStatusCmd=%q), want enabled",
			nokia.SupportsCLIACL, nokia.SupportsGNMICLIGet, nokia.OperationalACLIncludesRemarks, nokia.MatchACLRule != nil, nokia.InterfaceStatusCmd)
	}
	v4Rule := ACLRule{Seq: 10, SrcPrefix: "192.0.2.0/24", DstIP: "203.0.113.1", DstPrefixLen: 32}
	v6Rule := ACLRule{Seq: 20, SrcPrefix: "2001:db8:2::/64", DstIP: "2001:db8:ff::1", DstPrefixLen: 128, IsIPv6: true}
	v4PrefixOut := nokia.BuildACLCreateCLI("GNMI-TEST-LOOPBACK-V4", []ACLRule{v4Rule})
	if !nokia.MatchACLRule(v4PrefixOut, v4Rule) {
		t.Errorf("nokia MatchACLRule failed on prefix IPv4 output:\n%s", v4PrefixOut)
	}
	v4MaskOut := "/ acl acl-filter GNMI-TEST-LOOPBACK-V4 type ipv4 entry 10 match ipv4 source-ip address 192.0.2.0\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V4 type ipv4 entry 10 match ipv4 source-ip mask 255.255.255.0\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V4 type ipv4 entry 10 match ipv4 destination-ip address 203.0.113.1\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V4 type ipv4 entry 10 match ipv4 destination-ip mask 255.255.255.255\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V4 type ipv4 entry 10 action accept\n"
	if !nokia.MatchACLRule(v4MaskOut, v4Rule) {
		t.Errorf("nokia MatchACLRule failed on address/mask IPv4 output:\n%s", v4MaskOut)
	}
	v6ExpandedOut := "/ acl acl-filter GNMI-TEST-LOOPBACK-V6 type ipv6 entry 20 match ipv6 source-ip prefix 2001:0DB8:0002::/64\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V6 type ipv6 entry 20 match ipv6 destination-ip prefix 2001:0db8:00ff::0001/128\n" +
		"/ acl acl-filter GNMI-TEST-LOOPBACK-V6 type ipv6 entry 20 action accept\n"
	if !nokia.MatchACLRule(v6ExpandedOut, v6Rule) {
		t.Errorf("nokia MatchACLRule failed on expanded IPv6 output:\n%s", v6ExpandedOut)
	}
	if nokia.MatchACLRule(strings.ReplaceAll(v4PrefixOut, "action accept", "action drop"), v4Rule) {
		t.Errorf("nokia MatchACLRule unexpectedly matched drop action")
	}
	if nokia.MatchACLRule(v4PrefixOut, v6Rule) {
		t.Errorf("nokia MatchACLRule unexpectedly matched IPv6 rule against IPv4 output")
	}
	juniper := lookupCLIOriginProfileByVendor(ondatra.JUNIPER, nil)
	if !juniper.SupportsCLIACL || juniper.SupportsGNMICLIGet || !juniper.UseGNMICLIConfigGetForACL || juniper.ExtractNamedFilterBlock == nil || !juniper.SingleLoopback || !juniper.UseTestVRFForLoopback || !juniper.UseAlternateCaseAFault || !juniper.OperationalACLIncludesRemarks || juniper.MatchACLRule == nil {
		t.Errorf("Juniper profile mismatch: %+v", juniper)
	}
	juniperV4Create := juniper.BuildACLCreateCLI("GNMI-TEST-LOOPBACK-V4", []ACLRule{v4Rule})
	if !strings.Contains(juniperV4Create, "family inet") || !strings.Contains(juniperV4Create, "term t10") || !strings.Contains(juniperV4Create, "203.0.113.1/32;") {
		t.Errorf("unexpected Juniper IPv4 create CLI:\n%s", juniperV4Create)
	}
	if got := juniper.BuildACLCommentCLI("GNMI-TEST-LOOPBACK-V4", false, 1001, "gnmi-1-12-iter-1"); !strings.Contains(got, "term t1001-gnmi-1-12-iter-1") || !strings.Contains(got, "then next term;") {
		t.Errorf("unexpected Juniper comment CLI:\n%s", got)
	}
	if got := juniper.BuildACLInvalidCLI("GNMI-TEST-LOOPBACK-V4", false, 60000); !strings.Contains(got, "60000 "+InvalidACLKeyword+";") {
		t.Errorf("unexpected Juniper invalid CLI:\n%s", got)
	}
	if got := juniper.BuildACLDeleteCLI("GNMI-TEST-LOOPBACK-V4", false); !strings.Contains(got, "delete: filter GNMI-TEST-LOOPBACK-V4;") {
		t.Errorf("unexpected Juniper delete CLI:\n%s", got)
	}
	juniperCfg := "\nfirewall {\n" +
		"    family inet {\n" +
		"        filter GNMI-TEST-LOOPBACK-V4 {\n" +
		"            term t10 {\n" +
		"                from {\n" +
		"                    source-address {\n" +
		"                        192.0.2.0/24;\n" +
		"                    }\n" +
		"                    destination-address {\n" +
		"                        203.0.113.1/32;\n" +
		"                    }\n" +
		"                }\n" +
		"                then accept;\n" +
		"            }\n" +
		"            term t1001-gnmi-1-12-iter-1 {\n" +
		"                then next term;\n" +
		"            }\n" +
		"        }\n" +
		"        filter GNMI-TEST-ROLLBACK-V4 {\n" +
		"            term t10 {\n" +
		"                then discard;\n" +
		"            }\n" +
		"        }\n" +
		"    }\n" +
		"    family inet6 {\n" +
		"        filter GNMI-TEST-LOOPBACK-V6 {\n" +
		"            term t20 {\n" +
		"                from {\n" +
		"                    source-address 2001:0DB8:0002::/64;\n" +
		"                    destination-address 2001:0db8:00ff::0001/128;\n" +
		"                }\n" +
		"                then {\n" +
		"                    accept;\n" +
		"                }\n" +
		"            }\n" +
		"        }\n" +
		"    }\n" +
		"}\n"
	v4Block, ok := juniper.ExtractNamedFilterBlock(juniperCfg, false, "GNMI-TEST-LOOPBACK-V4")
	if !ok || !strings.Contains(v4Block, "t1001-gnmi-1-12-iter-1") || strings.Contains(v4Block, "discard") {
		t.Fatalf("extractJunosFilterBlock V4 = (ok=%v): %q", ok, v4Block)
	}
	if !juniper.MatchACLRule(v4Block, v4Rule) {
		t.Errorf("juniper MatchACLRule failed on IPv4 block:\n%s", v4Block)
	}
	if juniper.MatchACLRule(strings.ReplaceAll(v4Block, "then accept;", "then discard;"), v4Rule) {
		t.Errorf("juniper MatchACLRule unexpectedly matched discard action")
	}
	if _, ok := juniper.ExtractNamedFilterBlock(juniperCfg, true, "GNMI-TEST-LOOPBACK-V4"); ok {
		t.Errorf("extractJunosFilterBlock unexpectedly matched inet filter under inet6")
	}
	if _, ok := juniper.ExtractNamedFilterBlock("", false, "GNMI-TEST-LOOPBACK-V4"); ok {
		t.Errorf("extractJunosFilterBlock unexpectedly matched empty output")
	}
	v6Block, ok := juniper.ExtractNamedFilterBlock(juniperCfg, true, "GNMI-TEST-LOOPBACK-V6")
	if !ok || !juniper.MatchACLRule(v6Block, v6Rule) {
		t.Errorf("juniper ExtractNamedFilterBlock/MatchACLRule failed on IPv6 block (ok=%v):\n%s", ok, v6Block)
	}
}

func TestMarshalTestVRFJSONIETF(t *testing.T) {
	ni := &oc.NetworkInstance{
		Name: ygot.String("GNMI-TEST-VRF"),
		Type: oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF,
	}
	niIntf := ni.GetOrCreateInterface("lo0.1")
	niIntf.Interface = ygot.String("lo0")
	niIntf.Subinterface = ygot.Uint32(1)
	b, err := MarshalOCJSONIETF(ni)
	if err != nil {
		t.Fatalf("MarshalOCJSONIETF(L3VRF) failed: %v", err)
	}
	got := string(b)
	for _, want := range []string{
		`"openconfig-network-instance:config"`,
		`"name": "GNMI-TEST-VRF"`,
		`"openconfig-network-instance-types:L3VRF"`,
		`"id": "lo0.1"`,
		`"interface": "lo0"`,
		`"subinterface": 1`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("L3VRF JSON_IETF missing %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"state"`) {
		t.Errorf("unexpected state container in L3VRF JSON_IETF:\n%s", got)
	}
}

type blockingGNMIClient struct {
	gpb.GNMIClient
	subscribeErr func(ctx context.Context) error
}

func (c *blockingGNMIClient) Subscribe(ctx context.Context, _ ...grpc.CallOption) (gpb.GNMI_SubscribeClient, error) {
	return &blockingSubscribeClient{ctx: ctx, errFn: c.subscribeErr}, nil
}

type blockingSubscribeClient struct {
	gpb.GNMI_SubscribeClient
	ctx   context.Context
	errFn func(ctx context.Context) error
}

func (s *blockingSubscribeClient) Send(*gpb.SubscribeRequest) error { return nil }

func (s *blockingSubscribeClient) CloseSend() error { return nil }

func (s *blockingSubscribeClient) Context() context.Context { return s.ctx }

func (s *blockingSubscribeClient) Recv() (*gpb.SubscribeResponse, error) {
	<-s.ctx.Done()
	if s.errFn != nil {
		return nil, s.errFn(s.ctx)
	}
	return nil, s.ctx.Err()
}

func TestLookupBoundedReturnsContextErrorOnTimeout(t *testing.T) {
	q, err := schemaless.NewConfig[string]("/interfaces/interface[name=Loopback1]/config/name", OpenConfigOrigin)
	if err != nil {
		t.Fatalf("schemaless.NewConfig failed: %v", err)
	}
	// Simulate Subscribe ONCE blocking until deadline and returning gRPC DeadlineExceeded
	// (which ygnmi.Lookup can otherwise surface as present=false, err=nil).
	raw := &blockingGNMIClient{
		subscribeErr: func(context.Context) error {
			return status.Error(codes.DeadlineExceeded, "deadline exceeded")
		},
	}
	yc, err := ygnmi.NewClient(raw, ygnmi.WithTarget("dut"))
	if err != nil {
		t.Fatalf("ygnmi.NewClient failed: %v", err)
	}
	p := CLIOriginProfile{UseGetForConfig: false}
	v, err := LookupBounded(t.Context(), yc, q, p, 20*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("LookupBounded on timed-out Subscribe ONCE = (present=%v, err=%v), want context.DeadlineExceeded", v.IsPresent(), err)
	}
	// Also verify an already-canceled context returns context.Canceled even if the
	// underlying stream reports NOT_FOUND.
	rawNotFound := &blockingGNMIClient{
		subscribeErr: func(context.Context) error {
			return status.Error(codes.NotFound, "missing")
		},
	}
	ycNF, err := ygnmi.NewClient(rawNotFound, ygnmi.WithTarget("dut"))
	if err != nil {
		t.Fatalf("ygnmi.NewClient failed: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	v, err = LookupBounded(canceledCtx, ycNF, q, p, time.Second)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupBounded on canceled ctx = (present=%v, err=%v), want context.Canceled", v.IsPresent(), err)
	}
}
