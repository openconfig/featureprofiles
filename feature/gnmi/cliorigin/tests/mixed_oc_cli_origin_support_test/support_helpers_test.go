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
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/schemaless"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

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
			CaseAFaultIPv4:              "203.0.113.0",
			CaseAFaultIPv4Len:           24,
			InterfaceStatusCmd:          "show ipv4 interface brief",
			InterfaceStatusMarkers:      commonMarkers,
			VersionCmd:                  "show version",
			RestrictedErrorSubstrings:   commonRestricted,
			NotFoundSubstrings:          commonNotFound,
			ParserProcessName:           "parser_server",
			BuildACLCreateCLI:           ciscoACLCreateCLI,
			BuildACLCommentCLI:          ciscoACLCommentCLI,
			BuildACLInvalidCLI:          ciscoACLInvalidCLI,
			BuildACLDeleteCLI:           ciscoACLDeleteCLI,
			BuildACLHeader:              ciscoACLHeader,
			BuildACLShowCmd:             ciscoACLShowCmd,
			BuildACLShowAllCmd:          ciscoACLShowAllCmd,
			BuildACLRunningConfigCmd:    ciscoACLRunningConfigCmd,
			BuildACLRunningConfigAllCmd: ciscoACLRunningConfigAllCmd,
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

func aristaQoSCLIHandler(dut *ondatra.DUTDevice) *QoSCLIHandler {
	var (
		cachedTxQueueCmd   string
		savedTCNameLine    string
		savedQueueNameLine string
	)
	txQueueCmdFor := func(t testing.TB, allowDetect bool) string {
		if cachedTxQueueCmd != "" {
			return cachedTxQueueCmd
		}
		if allowDetect {
			if tt, ok := t.(*testing.T); ok && helpers.AristaPlatform(tt, dut) == "strata" {
				cachedTxQueueCmd = "qos uc-tx-queue 0"
				return cachedTxQueueCmd
			}
		}
		cachedTxQueueCmd = "qos tx-queue 0"
		return cachedTxQueueCmd
	}
	return &QoSCLIHandler{
		SnapshotNonOC: func(ctx context.Context, t testing.TB, d *ondatra.DUTDevice, gnmiClient gpb.GNMIClient, profile CLIOriginProfile, timeout time.Duration) error {
			txCmd := txQueueCmdFor(t, true)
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
					savedTCNameLine = line
				}
				if strings.HasPrefix(line, txCmd+" name ") {
					savedQueueNameLine = line
				}
			}
			return nil
		},
		AddNonOCUpdate: func(batch *ygnmi.SetBatch, groupName, queueName string) error {
			nonOCPath, err := schemaless.NewConfig[string]("", CLIOrigin)
			if err != nil {
				return fmt.Errorf("create CLI ygnmi query: %w", err)
			}
			cfg := fmt.Sprintf("qos traffic-class 0 name %s\n%s name %s", groupName, txQueueCmdFor(nil, false), queueName)
			ygnmi.BatchUpdate(batch, nonOCPath, cfg)
			return nil
		},
		CleanupNonOC: func(ctx context.Context, gnmiClient gpb.GNMIClient, groupName, queueName string, timeout time.Duration) error {
			txCmd := txQueueCmdFor(nil, false)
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
	// so every merge commits a real diff and appears verbatim in "display set" output.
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

func isExecCLIUnsupportedErr(err error) bool {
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
	return strings.Contains(lower, "unimplemented") ||
		strings.Contains(lower, "not implemented") ||
		strings.Contains(lower, "not supported") ||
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
		if isExecCLIUnsupportedErr(err) {
			return "", false, fmt.Errorf("exec CLI transport unsupported/unauthorized by binding: %w", err)
		}
		return "", true, fmt.Errorf("exec CLI dial failed: %w", err)
	}
	res, err := cliClient.RunCommand(callCtx, cmd)
	if err != nil {
		if isExecCLIUnsupportedErr(err) {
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
	needRunCfg := len(missingSubs) > 0 || (!profile.OperationalACLIncludesRemarks && len(spec.ForbidSubstrings) > 0)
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
// error for nil (OK), non-status errors, UNKNOWN, INTERNAL, or transport,
// auth, and liveness codes.
func ValidateRejectedGRPCError(err error, allowed []codes.Code) error {
	if err == nil {
		return fmt.Errorf("expected rejected RPC, got OK")
	}
	st, ok := grpcStatusFromError(err)
	if !ok {
		return fmt.Errorf("expected gRPC status error, got non-status error: %w", err)
	}
	c := st.Code()
	switch c {
	case codes.OK, codes.Unknown, codes.Internal, codes.Unavailable, codes.DeadlineExceeded, codes.Canceled, codes.Unauthenticated, codes.PermissionDenied:
		return fmt.Errorf("disallowed gRPC status %s (OK/UNKNOWN/INTERNAL/liveness/auth): %s", c, st.Message())
	}
	for _, a := range allowed {
		if c == a {
			return nil
		}
	}
	return fmt.Errorf("unaccepted gRPC status %s (want one of %v): %s", c, allowed, st.Message())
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
