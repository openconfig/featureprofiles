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

package cfgplugins

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

const (
	// policerOCPullRequest is the pull request which adds the policer paths to
	// the OpenConfig data models.
	policerOCPullRequest = "https://github.com/openconfig/public/pull/1612"

	// trafficPolicyCounterGranularity is the EOS configuration which enables the
	// counters of the traffic-policy rules.
	trafficPolicyCounterGranularity = "counter interface per-interface ingress"

	// aristaPolicerTCAMProfileName is the name of the TCAM profile of
	// aristaTCAMProfilePolicyForwardingPolicer.
	aristaPolicerTCAMProfileName = "tcam-policy-forwarding-policer"

	// aristaTCAMProfilePolicyForwardingPolicer disables single-color ingress
	// traffic-policy counters (which conflict with two-color counters on EOS),
	// enables two-color ingress traffic-policy counters for conforming/exceeding
	// packets, and configures a TCAM profile whose traffic-policy features
	// support the policer action (set-policer) and rules which match on a
	// next-hop-group (dst-port).
	aristaTCAMProfilePolicyForwardingPolicer = `
no hardware counter feature traffic-policy in
hardware counter feature traffic-policy two-color in
hardware tcam
   profile ` + aristaPolicerTCAMProfileName + `
      system-rule overriding-action redirect
      !
      feature acl vlan ipv6 egress
         key field forwarding-type
         action count
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      !
      feature cfm
         packet ipv4 forwarding bridged
         packet ipv6 forwarding bridged
         packet non-ip forwarding bridged
      !
      feature interface-policing
         action count police-interface
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet non-ip forwarding bridged
      !
      feature l2-protocol forwarding
         key size limit 160
         key field dst-mac vlan-tag-format
         action redirect-to-cpu
         packet non-ip forwarding bridged
      !
      feature mirror ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature mpls pop ingress multicast
         packet mpls ipv4 forwarding mpls php
         packet mpls ipv6 forwarding mpls php
      !
      feature qos ip
         sequence 90
         port qualifier size 2 bits
         key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         port qualifier size 2 bits
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port
         action count set-dscp set-tc
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         port qualifier size 2 bits
         key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
         action count set-dscp set-policer set-tc
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         key field dscp dst-ip-label dst-mac dst-port ip-frag ip-fragment-offset ip-length ip-protocol ipv4-mc l4-dst-port l4-src-port src-ip-label src-mac tcp-control ttl
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-policer set-tc set-ttl
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet mpls ipv4 forwarding bridged
         packet mpls ipv4 forwarding mpls
         packet mpls ipv4 forwarding routed decap
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         key field dst-ipv6-label dst-mac dst-port hop-limit ipv6-length ipv6-mc ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-label src-mac tcp-control
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-policer set-tc set-ttl
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet mpls ipv6 forwarding bridged
         packet mpls ipv6 forwarding mpls
         packet mpls ipv6 forwarding routed decap
      !
   !
   system profile ` + aristaPolicerTCAMProfileName + `
!
`
)

// aristaTCAMSystemProfileRE matches the TCAM system profile in the EOS
// configuration.
var aristaTCAMSystemProfileRE = regexp.MustCompile(`(?m)^\s*system profile (\S+)\s*$`)

// PolicerProfile defines the parameters of a single rate policer. Packets
// which exceed the rate are dropped.
type PolicerProfile struct {
	// Name is the name of the policer profile.
	Name string
	// CIR is the committed information rate in bits per second.
	CIR uint64
	// BC is the committed burst size in bytes.
	BC uint32
}

// Policer defines a named policer which uses the parameters of a policer
// profile.
type Policer struct {
	// Name is the name of the policer.
	Name string
	// Profile is the name of the PolicerProfile used by the policer.
	Profile string
}

// PolicerRule defines a rule of a policy-forwarding policy which polices and
// counts the packets it matches. Exactly one of DestinationPrefix and
// NextHopGroup must be set.
type PolicerRule struct {
	// SequenceID is the sequence number of the rule.
	SequenceID uint32
	// IPv6 is true if the rule matches IPv6 packets. Otherwise the rule matches
	// IPv4 packets.
	IPv6 bool
	// DestinationPrefix is the destination prefix matched by the rule.
	DestinationPrefix string
	// NextHopGroup is the name of the next-hop-group matched by the rule. The
	// rule matches the packets which are routed to the next-hop-group.
	NextHopGroup string
	// Policer is the name of the Policer applied to the matched packets.
	Policer string
	// Counter is the name of the policy-counter which counts the matched
	// packets. Rules which use the same policy-counter must use the same
	// policer.
	Counter string
}

// PolicyForwardingPolicerConfig defines a policy-forwarding policy of type
// MATCH_ACTION_POLICY whose rules police and count the packets they match.
type PolicyForwardingPolicerConfig struct {
	// PolicyName is the name of the policy-forwarding policy.
	PolicyName string
	// InterfaceID is the name of the interface or subinterface, for example
	// "Ethernet1/1.100", where the policy is applied to the input.
	InterfaceID string
	// Profiles are the policer profiles used by Policers.
	Profiles []PolicerProfile
	// Policers are the policers used by Rules.
	Policers []Policer
	// Rules are the rules of the policy.
	Rules []PolicerRule
	// EnableRuleCounters enables the counters of the rules on platforms which
	// do not count by default. RemovePolicyForwardingPolicers disables them
	// again. Set it only if the counters are not already enabled, see
	// PolicyForwardingRuleCountersConfigured.
	EnableRuleCounters bool
}

// StaticIPNextHopGroup defines a static next-hop-group whose next hops are IP
// addresses, and the static routes which use the next-hop-group.
type StaticIPNextHopGroup struct {
	// Name is the name of the next-hop-group.
	Name string
	// NextHops are the IP addresses of the next hops.
	NextHops []string
	// Prefixes are the destination prefixes which are routed to the
	// next-hop-group.
	Prefixes []string
}

// NewPolicyForwardingPolicers configures the policer profiles, the policers
// and the policy of cfg, and applies the policy to the input of
// cfg.InterfaceID. The OpenConfig configuration is added to sb, which is
// returned for the caller to apply. Platforms with the deviation
// PolicyForwardingPolicerOCUnsupported are configured through their native
// configuration instead, and nil is returned.
//
// TODO: Configure the policers through OpenConfig when the paths of
// https://github.com/openconfig/public/pull/1612 are available in the oc
// package.
func NewPolicyForwardingPolicers(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch, cfg PolicyForwardingPolicerConfig) *gnmi.SetBatch {
	t.Helper()
	if !deviations.PolicyForwardingPolicerOCUnsupported(dut) {
		t.Fatalf("OpenConfig configuration of policy-forwarding policers is not implemented, see %s", policerOCPullRequest)
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		helpers.GnmiCLIConfig(t, dut, aristaPolicerPolicyCLI(t, cfg))
	default:
		t.Fatalf("Deviation PolicyForwardingPolicerOCUnsupported is not handled for vendor %s", dut.Vendor())
	}
	return nil
}

// DeletePolicyForwardingPolicerRules deletes the rules of cfg which have one of
// the sequenceIDs from the DUT. A policy-counter is deleted with the last rule
// which uses it. cfg must be the configuration which was passed to
// NewPolicyForwardingPolicers.
func DeletePolicyForwardingPolicerRules(t *testing.T, dut *ondatra.DUTDevice, cfg PolicyForwardingPolicerConfig, sequenceIDs ...uint32) {
	t.Helper()
	if !deviations.PolicyForwardingPolicerOCUnsupported(dut) {
		t.Fatalf("OpenConfig configuration of policy-forwarding policers is not implemented, see %s", policerOCPullRequest)
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		// EOS counts per rule and has no separate policy-counter configuration.
		names := aristaPolicerRuleNames(t, cfg)
		var b strings.Builder
		fmt.Fprintf(&b, "traffic-policies\n   traffic-policy %s\n", cfg.PolicyName)
		for _, id := range sequenceIDs {
			rule, ok := policerRuleBySequenceID(cfg, id)
			if !ok {
				t.Fatalf("Policy %s has no rule with sequence ID %d", cfg.PolicyName, id)
			}
			fmt.Fprintf(&b, "      no match %s %s\n", names[id], aristaAddressFamily(rule))
		}
		b.WriteString("!\n")
		helpers.GnmiCLIConfig(t, dut, b.String())
	default:
		t.Fatalf("Deviation PolicyForwardingPolicerOCUnsupported is not handled for vendor %s", dut.Vendor())
	}
}

// RemovePolicyForwardingPolicers removes the configuration of
// NewPolicyForwardingPolicers from the DUT.
func RemovePolicyForwardingPolicers(t *testing.T, dut *ondatra.DUTDevice, cfg PolicyForwardingPolicerConfig) {
	t.Helper()
	if !deviations.PolicyForwardingPolicerOCUnsupported(dut) {
		t.Fatalf("OpenConfig configuration of policy-forwarding policers is not implemented, see %s", policerOCPullRequest)
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		var b strings.Builder
		fmt.Fprintf(&b, "interface %s\n   no traffic-policy input\n!\n", cfg.InterfaceID)
		fmt.Fprintf(&b, "traffic-policies\n   no traffic-policy %s\n", cfg.PolicyName)
		if cfg.EnableRuleCounters {
			fmt.Fprintf(&b, "   no %s\n", trafficPolicyCounterGranularity)
		}
		b.WriteString("!\n")
		b.WriteString("policing\n")
		for _, p := range cfg.Policers {
			fmt.Fprintf(&b, "   no policer %s\n", p.Name)
		}
		for _, p := range cfg.Profiles {
			fmt.Fprintf(&b, "   no profile %s\n", p.Name)
		}
		b.WriteString("!\n")
		helpers.GnmiCLIConfig(t, dut, b.String())
	default:
		t.Fatalf("Deviation PolicyForwardingPolicerOCUnsupported is not handled for vendor %s", dut.Vendor())
	}
}

// policerRuleBySequenceID returns the rule of cfg with the sequence ID.
func policerRuleBySequenceID(cfg PolicyForwardingPolicerConfig, sequenceID uint32) (PolicerRule, bool) {
	for _, r := range cfg.Rules {
		if r.SequenceID == sequenceID {
			return r, true
		}
	}
	return PolicerRule{}, false
}

// aristaAddressFamily returns the address family keyword of a traffic-policy
// match statement.
func aristaAddressFamily(rule PolicerRule) string {
	if rule.IPv6 {
		return "ipv6"
	}
	return "ipv4"
}

// aristaPolicerRuleNames returns the name of the traffic-policy match statement
// of each rule of cfg, keyed by sequence ID.
//
// EOS reports one counter per match statement, named after the statement. A
// policy-counter which is used by a single rule is therefore configured as a
// match statement with the name of the policy-counter. A policy-counter which
// is shared by an IPv4 rule and an IPv6 rule is configured as two match
// statements with the name of the policy-counter and the suffix "-v4" or
// "-v6". The functional translator named by the deviation
// PolicyForwardingPolicerCountersFt adds the counters of the two statements.
func aristaPolicerRuleNames(t *testing.T, cfg PolicyForwardingPolicerConfig) map[uint32]string {
	t.Helper()
	rulesPerCounter := make(map[string]int)
	for _, r := range cfg.Rules {
		rulesPerCounter[r.Counter]++
	}
	names := make(map[uint32]string)
	used := make(map[string]bool)
	for _, r := range cfg.Rules {
		if r.Counter == "" {
			t.Fatalf("Rule %d of policy %s has no policy-counter", r.SequenceID, cfg.PolicyName)
		}
		if _, ok := names[r.SequenceID]; ok {
			t.Fatalf("Policy %s has more than one rule with sequence ID %d", cfg.PolicyName, r.SequenceID)
		}
		name := r.Counter
		if rulesPerCounter[r.Counter] > 1 {
			suffix := "-v4"
			if r.IPv6 {
				suffix = "-v6"
			}
			name += suffix
		}
		if used[name] {
			t.Fatalf("Policy-counter %s is used by more than one rule of the same address family", r.Counter)
		}
		used[name] = true
		names[r.SequenceID] = name
	}
	return names
}

// aristaPolicerPolicyCLI returns the EOS configuration of cfg.
func aristaPolicerPolicyCLI(t *testing.T, cfg PolicyForwardingPolicerConfig) string {
	t.Helper()
	const (
		bitsPerMbit   = 1_000_000
		bytesPerKbyte = 1_000
	)
	var b strings.Builder

	b.WriteString("policing\n")
	for _, p := range cfg.Profiles {
		if p.CIR == 0 || p.CIR%bitsPerMbit != 0 {
			t.Fatalf("Policer profile %s: CIR %d bps is not a multiple of 1 Mbps", p.Name, p.CIR)
		}
		if p.BC == 0 || p.BC%bytesPerKbyte != 0 {
			t.Fatalf("Policer profile %s: burst size %d bytes is not a multiple of 1000 bytes", p.Name, p.BC)
		}
		fmt.Fprintf(&b, "   profile %s rate %d mbps burst-size %d kbytes\n", p.Name, p.CIR/bitsPerMbit, p.BC/bytesPerKbyte)
	}
	for _, p := range cfg.Policers {
		fmt.Fprintf(&b, "   policer %s profile %s\n", p.Name, p.Profile)
	}
	b.WriteString("!\n")

	names := aristaPolicerRuleNames(t, cfg)
	b.WriteString("traffic-policies\n")
	if cfg.EnableRuleCounters {
		fmt.Fprintf(&b, "   %s\n", trafficPolicyCounterGranularity)
	}
	fmt.Fprintf(&b, "   traffic-policy %s\n", cfg.PolicyName)
	for _, r := range cfg.Rules {
		fmt.Fprintf(&b, "      match %s %s\n", names[r.SequenceID], aristaAddressFamily(r))
		switch {
		case r.DestinationPrefix != "" && r.NextHopGroup == "":
			fmt.Fprintf(&b, "         destination prefix %s\n", r.DestinationPrefix)
		case r.DestinationPrefix == "" && r.NextHopGroup != "":
			fmt.Fprintf(&b, "         next-hop group %s\n", r.NextHopGroup)
		default:
			t.Fatalf("Rule %d must match on exactly one of a destination prefix and a next-hop-group", r.SequenceID)
		}
		fmt.Fprintf(&b, "         actions\n            count\n            policer group %s\n      !\n", r.Policer)
	}
	b.WriteString("   !\n!\n")

	fmt.Fprintf(&b, "interface %s\n   traffic-policy input %s\n!\n", cfg.InterfaceID, cfg.PolicyName)
	return b.String()
}

// NewStaticIPNextHopGroups configures the static next-hop-groups and the static
// routes which use them in networkInstance. The OpenConfig configuration is
// added to sb, which is returned for the caller to apply. Platforms with the
// deviation NextHopGroupOCUnsupported are configured through their native
// configuration instead, and nil is returned.
func NewStaticIPNextHopGroups(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch, networkInstance string, groups []StaticIPNextHopGroup) *gnmi.SetBatch {
	t.Helper()
	if deviations.NextHopGroupOCUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			helpers.GnmiCLIConfig(t, dut, aristaStaticIPNextHopGroupsCLI(dut, networkInstance, groups, false))
		default:
			t.Fatalf("Deviation NextHopGroupOCUnsupported is not handled for vendor %s", dut.Vendor())
		}
		return nil
	}

	static := &oc.NetworkInstance_Static{}
	protocolPath := gnmi.OC().NetworkInstance(networkInstance).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	protocol := &oc.NetworkInstance_Protocol{
		Identifier: oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		Name:       ygot.String(deviations.StaticProtocolName(dut)),
	}
	for _, g := range groups {
		nhg := static.GetOrCreateNextHopGroup(g.Name)
		for i, nh := range g.NextHops {
			index := fmt.Sprintf("%s-%d", g.Name, i)
			nhg.GetOrCreateNextHop(index)
			static.GetOrCreateNextHop(index).NextHop = oc.UnionString(nh)
		}
		for _, prefix := range g.Prefixes {
			protocol.GetOrCreateStatic(prefix).GetOrCreateNextHopGroup().SetName(g.Name)
		}
	}
	gnmi.BatchUpdate(sb, gnmi.OC().NetworkInstance(networkInstance).Static().Config(), static)
	gnmi.BatchUpdate(sb, protocolPath.Config(), protocol)
	return sb
}

// RemoveStaticIPNextHopGroups removes the configuration which was applied by
// NewStaticIPNextHopGroups. The OpenConfig deletes are added to sb, which is
// returned for the caller to apply. Platforms with the deviation
// NextHopGroupOCUnsupported are configured through their native configuration
// instead, and nil is returned.
func RemoveStaticIPNextHopGroups(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch, networkInstance string, groups []StaticIPNextHopGroup) *gnmi.SetBatch {
	t.Helper()
	if deviations.NextHopGroupOCUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			helpers.GnmiCLIConfig(t, dut, aristaStaticIPNextHopGroupsCLI(dut, networkInstance, groups, true))
		default:
			t.Fatalf("Deviation NextHopGroupOCUnsupported is not handled for vendor %s", dut.Vendor())
		}
		return nil
	}

	staticPath := gnmi.OC().NetworkInstance(networkInstance).Static()
	protocolPath := gnmi.OC().NetworkInstance(networkInstance).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	for _, g := range groups {
		for _, prefix := range g.Prefixes {
			gnmi.BatchDelete(sb, protocolPath.Static(prefix).Config())
		}
		gnmi.BatchDelete(sb, staticPath.NextHopGroup(g.Name).Config())
		for i := range g.NextHops {
			gnmi.BatchDelete(sb, staticPath.NextHop(fmt.Sprintf("%s-%d", g.Name, i)).Config())
		}
	}
	return sb
}

// aristaStaticIPNextHopGroupsCLI returns the EOS configuration which adds or
// removes the next-hop-groups and the static routes which use them.
func aristaStaticIPNextHopGroupsCLI(dut *ondatra.DUTDevice, networkInstance string, groups []StaticIPNextHopGroup, remove bool) string {
	vrf := ""
	if networkInstance != deviations.DefaultNetworkInstance(dut) {
		vrf = fmt.Sprintf("vrf %s ", networkInstance)
	}
	var routes, nhgs strings.Builder
	for _, g := range groups {
		for _, prefix := range g.Prefixes {
			family := "ip"
			if strings.Contains(prefix, ":") {
				family = "ipv6"
			}
			no := ""
			if remove {
				no = "no "
			}
			fmt.Fprintf(&routes, "%s%s route %s%s nexthop-group %s\n", no, family, vrf, prefix, g.Name)
		}
		if remove {
			fmt.Fprintf(&nhgs, "no nexthop-group %s\n", g.Name)
			continue
		}
		fmt.Fprintf(&nhgs, "nexthop-group %s type ip\n", g.Name)
		for i, nh := range g.NextHops {
			fmt.Fprintf(&nhgs, "   entry %d nexthop %s\n", i, nh)
		}
		nhgs.WriteString("!\n")
	}
	if remove {
		// The routes are removed before the next-hop-groups which they use.
		return routes.String() + nhgs.String()
	}
	return nhgs.String() + routes.String()
}

// PolicyForwardingPolicerHardwareInit returns the hardware configuration which
// the DUT requires for policy-forwarding rules with a policer action, see
// FeaturePolicyForwardingPolicer, and the configurations which restore the
// hardware configuration which the DUT has now. It does not change the DUT. It
// returns an empty configuration if the DUT requires none.
//
// The caller registers the restore before it pushes the configuration with
// PushDUTHardwareInitConfig, so that the DUT is restored also if the push fails
// after it was applied in part. The restore configurations are pushed in order
// with PushDUTHardwareInitConfig. The forwarding plane of the DUT may restart
// after each push, so the caller must wait for the interfaces to come up again.
func PolicyForwardingPolicerHardwareInit(t *testing.T, dut *ondatra.DUTDevice) (string, []string) {
	t.Helper()
	cfg := NewDUTHardwareInit(t, dut, FeaturePolicyForwardingPolicer)
	if cfg == "" {
		return "", nil
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		current := helpers.RunCliCommand(t, dut, "show running-config section hardware")
		return cfg, aristaPolicerHardwareRestoreCLI(current, cfg)
	default:
		return cfg, nil
	}
}

// aristaPolicerHardwareRestoreCLI returns the EOS configurations which undo
// pushed, the hardware configuration of FeaturePolicyForwardingPolicer, on a
// DUT whose hardware configuration was before. The first configuration removes
// the hardware counter features which pushed adds, restores any hardware
// counter features which pushed removes if they were originally configured,
// and restores the TCAM system profile. The second configuration removes the
// profile aristaPolicerTCAMProfileName, which EOS rejects while the profile is
// active. It returns nil if the profile is already the system profile and the
// hardware counter features already match before.
func aristaPolicerHardwareRestoreCLI(before, pushed string) []string {
	var b strings.Builder
	configured := make(map[string]bool)
	for _, line := range strings.Split(before, "\n") {
		configured[strings.TrimSpace(line)] = true
	}
	for _, line := range strings.Split(pushed, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "hardware counter feature ") && !configured[line] {
			fmt.Fprintf(&b, "no %s\n", line)
		} else if orig, ok := strings.CutPrefix(line, "no "); ok && strings.HasPrefix(orig, "hardware counter feature ") && configured[orig] {
			fmt.Fprintf(&b, "%s\n", orig)
		}
	}

	systemProfile := "no system profile"
	if m := aristaTCAMSystemProfileRE.FindStringSubmatch(before); m != nil {
		if m[1] == aristaPolicerTCAMProfileName {
			// The profile was the system profile before, so it is kept.
			if b.Len() == 0 {
				return nil
			}
			return []string{b.String()}
		}
		systemProfile = "system profile " + m[1]
	}
	fmt.Fprintf(&b, "hardware tcam\n   %s\n!\n", systemProfile)
	return []string{b.String(), fmt.Sprintf("hardware tcam\n   no profile %s\n!\n", aristaPolicerTCAMProfileName)}
}

// PolicyForwardingRuleCountersConfigured reports whether the DUT is configured
// to count the packets of policy-forwarding rules. It returns true for
// platforms which count without configuration.
func PolicyForwardingRuleCountersConfigured(t *testing.T, dut *ondatra.DUTDevice) bool {
	t.Helper()
	if !deviations.PolicyRuleCountersOCUnsupported(dut) {
		return true
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		return strings.Contains(helpers.RunCliCommand(t, dut, "show running-config section traffic-policies"), trafficPolicyCounterGranularity)
	default:
		return true
	}
}

// LogInterfaceDebug logs the state of an interface of the DUT, to debug an
// interface which does not come up.
func LogInterfaceDebug(t *testing.T, dut *ondatra.DUTDevice, intf string) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		for _, cmd := range []string{
			fmt.Sprintf("show interfaces %s status", intf),
			fmt.Sprintf("show running-config interfaces %s", intf),
			"show hardware tcam profile",
		} {
			t.Logf("%s: %q output:\n%s", dut.Name(), cmd, helpers.RunCliCommand(t, dut, cmd))
		}
	default:
		t.Logf("%s: no debug commands known for vendor %s", dut.Name(), dut.Vendor())
	}
}
