// Copyright 2023 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package import_export_test covers RT-7.11: BGP Policy - Import/Export Policy Action Using Multiple Criteria
package import_export_multi_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	otg "github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	prefixV4Len                      = 30
	prefixV6Len                      = 126
	trafficPps                       = 100
	totalPackets                     = 1200
	localPref                        = 5
	medValue                         = 100
	bgpName                          = "BGP"
	otglocalPref                     = "local-pref"
	otgMED                           = "med"
	otgASPath                        = "as-path"
	otgCommunity                     = "community"
	parentPolicy                     = "multiPolicy"
	callPolicy                       = "match_community_regex"
	rejectStatement                  = "reject_route_community"
	nestedRejectStatement            = "if_30_and_not_20_nested_reject"
	callPolicyStatement              = "match_community_regex"
	addMissingCommunitiesStatement   = "add_communities_if_missing"
	matchCommPrefixAddCommuStatement = "match_comm_and_prefix_add_2_community_sets"
	matchAspathSetMedStatement       = "match_aspath_set_med"
	rejectCommunitySet               = "reject_communities"
	nestedRejectCommunitySet         = "accept_communities"
	regexCommunitySet                = "regex-community"
	addCommunitiesSetRefs            = "add-communities"
	myCommunitySet                   = "my_community"
	prefixSetName                    = "prefix-set-5"
	myAsPathName                     = "my_aspath"
	addComm60                        = "add_comm_60"
	addComm70                        = "add_comm_70"
	bgpActionMethod                  = oc.SetCommunity_Method_REFERENCE
	bgpSetCommunityOptionType        = oc.BgpPolicy_BgpSetCommunityOptionType_ADD
	prefixSetNameSetOptions          = oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY
	matchAny                         = oc.BgpPolicy_MatchSetOptionsType_ANY
	matchInvert                      = oc.BgpPolicy_MatchSetOptionsType_INVERT
	rejectResult                     = oc.RoutingPolicy_PolicyResultType_REJECT_ROUTE
	nextstatementResult              = oc.RoutingPolicy_PolicyResultType_NEXT_STATEMENT
	tolerancePct                     = 1
)

var prefixesV4 = [][]string{
	{"198.51.100.0", "198.51.100.4"},
	{"198.51.100.8", "198.51.100.12"},
	{"198.51.100.16", "198.51.100.20"},
	{"198.51.100.24", "198.51.100.28"},
	{"198.51.100.32", "198.51.100.36"},
	{"198.51.100.40", "198.51.100.44"},
}

var prefixesV6 = [][]string{
	{"2048:db1:64:64::0", "2048:db1:64:64::4"},
	{"2048:db1:64:64::8", "2048:db1:64:64::c"},
	{"2048:db1:64:64::10", "2048:db1:64:64::14"},
	{"2048:db1:64:64::18", "2048:db1:64:64::1c"},
	{"2048:db1:64:64::20", "2048:db1:64:64::24"},
	{"2048:db1:64:64::28", "2048:db1:64:64::2c"},
}

var communityMembers = [][][]int{
	{
		{10, 1}, {11, 1},
	},
	{
		{20, 1}, {21, 1},
	},
	{
		{30, 1}, {31, 1},
	},
	{
		{20, 2}, {30, 3},
	},
	{
		{40, 1}, {50, 1},
	},
	{
		{50, 1}, {51, 1},
	},
}

var communityReceived [][][]int

type bgpNbrList struct {
	nbrAddr string
	afiSafi oc.E_BgpTypes_AFI_SAFI_TYPE
}

// TestMain triggers the test run
func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func deleteBGPPolicy(t *testing.T, dut *ondatra.DUTDevice, nbrList []*bgpNbrList) {
	t.Helper()
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()
	for _, nbr := range nbrList {
		nbrAfiSafiPath := bgpPath.Neighbor(nbr.nbrAddr).AfiSafi(nbr.afiSafi)
		b := &gnmi.SetBatch{}
		gnmi.BatchDelete(b, nbrAfiSafiPath.ApplyPolicy().Config())
		b.Set(t, dut)
	}
}

func configureImportExportAcceptAllBGPPolicy(t *testing.T, dut *ondatra.DUTDevice, ipv4 string, ipv6 string) {
	// Delete PERMIT-ALL policy applied to neighbor
	deleteBGPPolicy(t, dut, []*bgpNbrList{
		{
			nbrAddr: ipv4,
			afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
		},
		{
			nbrAddr: ipv6,
			afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
		},
	})

	root := &oc.Root{}
	rp := root.GetOrCreateRoutingPolicy()
	pdef1 := rp.GetOrCreatePolicyDefinition("routePolicy")
	stmt1, err := pdef1.AppendNewStatement("routePolicyStatement")
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", "routePolicyStatement", err)
	}
	stmt1.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	gnmi.Update(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)

	dni := deviations.DefaultNetworkInstance(dut)
	pathV6 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv6).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).ApplyPolicy()
	policyV6 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv6).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).GetOrCreateApplyPolicy()
	policyV6.SetImportPolicy([]string{"routePolicy"})
	policyV6.SetExportPolicy([]string{"routePolicy"})
	gnmi.Replace(t, dut, pathV6.Config(), policyV6)

	pathV4 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv4).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).ApplyPolicy()
	policyV4 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv4).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateApplyPolicy()
	policyV4.SetImportPolicy([]string{"routePolicy"})
	policyV4.SetExportPolicy([]string{"routePolicy"})
	gnmi.Replace(t, dut, pathV4.Config(), policyV4)
}

func configureImportExportMultifacetMatchActionsBGPPolicy(t *testing.T, dut *ondatra.DUTDevice, ipv4 string, ipv6 string, ipv41 string, ipv61 string) {
	rejectCommunities := []string{"10:1"}
	acceptCommunities := []string{"20:1"}
	regexCommunities := []string{"^30:.*$"}
	addCommunitiesRefs := []string{"40:1", "40:2"}
	addCommunitiesSetRefsAction := []string{"add-communities"}
	setCommunitySetRefs := []string{"add_comm_60", "add_comm_70"}
	addComm60Refs := []string{"60:1"}
	addComm70Refs := []string{"70:1"}
	myCommunitySets := []string{"50:1"}
	if deviations.BgpCommunityMemberIsAString(dut) {
		regexCommunities = []string{"(^|\\s)30:[0-9]+($|\\s)"}
	}

	root := &oc.Root{}
	rp := root.GetOrCreateRoutingPolicy()

	pdef := rp.GetOrCreatePolicyDefinition("PERMIT-ALL")
	stmt, err := pdef.AppendNewStatement("20")
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", "routePolicyStatement", err)
	}
	stmt.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE

	pdefrp := rp.GetOrCreatePolicyDefinition("routePolicy")
	stmtrp, err := pdefrp.AppendNewStatement("routePolicyStatement")
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", "routePolicyStatement", err)
	}
	stmtrp.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	// Configure the policy match_community_regex which will be called from multi_policy

	pdef2 := rp.GetOrCreatePolicyDefinition(callPolicy)

	// Configure match_community_regex:STATEMENT1:match_community_regex statement

	pd2stmt1, err := pdef2.AppendNewStatement(callPolicyStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", callPolicyStatement, err)
	}

	// Configure regex_community:["^30:.*$"] to match_community_regex statement
	if !(deviations.CommunityMemberRegexUnsupported(dut)) {
		communitySetRegex := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(regexCommunitySet)

		pd2cs1 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
		for _, commMatchPd2Cs1 := range regexCommunities {
			if commMatchPd2Cs1 != "" {
				pd2cs1 = append(pd2cs1, oc.UnionString(commMatchPd2Cs1))
			}
		}
		communitySetRegex.SetCommunityMember(pd2cs1)
		if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
			communitySetRegex.SetMatchSetOptions(matchAny)
		}
	}

	var communitySetCLIConfig string
	if deviations.CommunityMemberRegexUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			communitySetCLIConfig = fmt.Sprintf("community-set %v\n ios-regex '(%v)'\n end-set", regexCommunitySet, regexCommunities[0])
		default:
			t.Fatalf("Unsupported vendor %s for deviation 'CommunityMemberRegexUnsupported'", dut.Vendor())
		}
		helpers.GnmiCLIConfig(t, dut, communitySetCLIConfig)
	}

	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		pd2stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(regexCommunitySet)
	} else {
		pd2stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(regexCommunitySet)
		pd2stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchAny))
	}

	if !deviations.SkipSettingStatementForPolicy(dut) {
		pd2stmt1.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

		// Add catch-all reject statement to match_community_regex policy so that
		// routes not matching the regex get an explicit REJECT_ROUTE result,
		// ensuring the call-policy condition in the parent policy evaluates to false.
		pd2stmt2, err := pdef2.AppendNewStatement("catch_all_reject")
		if err != nil {
			t.Fatalf("AppendNewStatement(%s) failed: %v", "catch_all_reject", err)
		}
		pd2stmt2.GetOrCreateActions().SetPolicyResult(rejectResult)
	}

	// Configure the parent policy multi_policy.

	pdef1 := rp.GetOrCreatePolicyDefinition(parentPolicy)

	// Configure multi_policy:STATEMENT1: reject_route_community
	stmt1, err := pdef1.AppendNewStatement(rejectStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", rejectStatement, err)
	}

	// Configure reject_communities:[10:1] to reject_route_community statement
	communitySetReject := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(rejectCommunitySet)

	cs1 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
	for _, commMatch1 := range rejectCommunities {
		if commMatch1 != "" {
			cs1 = append(cs1, oc.UnionString(commMatch1))
		}
	}
	communitySetReject.SetCommunityMember(cs1)
	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		communitySetReject.SetMatchSetOptions(matchAny)
	}

	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(rejectCommunitySet)
	} else {
		stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(rejectCommunitySet)
		stmt1.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchAny))
	}

	stmt1.GetOrCreateActions().SetPolicyResult(rejectResult)

	// Configure multi_policy:STATEMENT2:if_30:.*_and_not_20:1_nested_reject

	stmt2, err := pdef1.AppendNewStatement(nestedRejectStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", nestedRejectStatement, err)
	}

	// Call child policy match_community_regex from parent policy multi_policy

	statPath := rp.GetOrCreatePolicyDefinition(parentPolicy).GetStatement(nestedRejectStatement)
	statPath.GetOrCreateConditions().SetCallPolicy(callPolicy)

	// Configure accept_communities:[20:1] to if_30_and_not_20_nested_reject statement
	communitySetNestedReject := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(nestedRejectCommunitySet)

	cs2 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
	for _, commMatch2 := range acceptCommunities {
		if commMatch2 != "" {
			cs2 = append(cs2, oc.UnionString(commMatch2))
		}
	}
	communitySetNestedReject.SetCommunityMember(cs2)
	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		communitySetNestedReject.SetMatchSetOptions(matchInvert)
	}

	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		stmt2.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(nestedRejectCommunitySet)
	} else {
		stmt2.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(nestedRejectCommunitySet)
		stmt2.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchInvert))
	}

	stmt2.GetOrCreateActions().SetPolicyResult(rejectResult)

	// Configure multi_policy:STATEMENT3: add_communities_if_missing statement
	stmt3, err := pdef1.AppendNewStatement(addMissingCommunitiesStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", addMissingCommunitiesStatement, err)
	}

	// Configure add-communities: [ "40:1", "40:2" ] to add_communities_if_missing statement

	communitySetRefsAddCommunities := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(addCommunitiesSetRefs)

	cs3 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
	for _, commMatch3 := range addCommunitiesRefs {
		if commMatch3 != "" {
			cs3 = append(cs3, oc.UnionString(commMatch3))
		}
	}
	communitySetRefsAddCommunities.SetCommunityMember(cs3)
	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		communitySetRefsAddCommunities.SetMatchSetOptions(matchInvert)
	}

	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		stmt3.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(addCommunitiesSetRefs)
	} else {
		if deviations.BgpCommunitySetRefsUnsupported(dut) {
			t.Logf("TODO: community-set-refs not supported b/316833803")
			stmt3.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(addCommunitiesSetRefs)
		}
	}

	if deviations.BgpCommunitySetRefsUnsupported(dut) {
		t.Logf("TODO: community-set-refs not supported b/316833803")
	} else {
		stmt3.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().GetOrCreateReference().SetCommunitySetRefs(addCommunitiesSetRefsAction)
		stmt3.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetMethod(bgpActionMethod)
		stmt3.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetOptions(bgpSetCommunityOptionType)
	}

	if !deviations.SkipSettingStatementForPolicy(dut) {
		stmt3.GetOrCreateActions().SetPolicyResult(nextstatementResult)
	}

	// Configure my_community: [  "50:1"  ] to match_comm_and_prefix_add_2_community_sets statement
	communitySetMatchCommPrefixAddCommu := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(myCommunitySet)

	cs4 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
	for _, commMatch4 := range myCommunitySets {
		if commMatch4 != "" {
			cs4 = append(cs4, oc.UnionString(commMatch4))
		}
	}
	communitySetMatchCommPrefixAddCommu.SetCommunityMember(cs4)
	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		communitySetMatchCommPrefixAddCommu.SetMatchSetOptions(matchAny)
	}

	// Configure multi_policy:STATEMENT4: match_comm_and_prefix_add_2_community_sets statement

	stmt4, err := pdef1.AppendNewStatement(matchCommPrefixAddCommuStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", matchCommPrefixAddCommuStatement, err)
	}
	stmt6, err := pdef1.AppendNewStatement(matchCommPrefixAddCommuStatement + "_V6")
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", matchCommPrefixAddCommuStatement, err)
	}

	if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
		stmt4.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(myCommunitySet)
		stmt6.GetOrCreateConditions().GetOrCreateBgpConditions().SetCommunitySet(myCommunitySet)
	} else {
		stmt4.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(myCommunitySet)
		stmt6.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetCommunitySet(myCommunitySet)
		stmt4.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchAny))
		stmt6.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchCommunitySet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchAny))
	}

	// configure match-prefix-set: prefix-set-5 to match_comm_and_prefix_add_2_community_sets statement
	stmt4.GetOrCreateConditions().GetOrCreateMatchPrefixSet().SetPrefixSet(prefixSetName)
	stmt4.GetOrCreateConditions().GetOrCreateMatchPrefixSet().SetMatchSetOptions(prefixSetNameSetOptions)
	stmt6.GetOrCreateConditions().GetOrCreateMatchPrefixSet().SetPrefixSet(prefixSetName + "_V6")
	stmt6.GetOrCreateConditions().GetOrCreateMatchPrefixSet().SetMatchSetOptions(prefixSetNameSetOptions)

	pset := rp.GetOrCreateDefinedSets().GetOrCreatePrefixSet(prefixSetName)
	pset.GetOrCreatePrefix(prefixesV4[4][0]+"/29", "29..30")
	if !deviations.SkipPrefixSetMode(dut) {
		pset.SetMode(oc.PrefixSet_Mode_IPV4)
	}

	psetV6 := rp.GetOrCreateDefinedSets().GetOrCreatePrefixSet(prefixSetName + "_V6")
	psetV6.GetOrCreatePrefix(prefixesV6[4][0]+"/125", "125..126")
	if !deviations.SkipPrefixSetMode(dut) {
		psetV6.SetMode(oc.PrefixSet_Mode_IPV6)
	}

	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet(prefixSetName).Config(), pset)
	gnmi.Update(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet(prefixSetName+"_V6").Config(), psetV6)

	if deviations.BgpCommunitySetRefsUnsupported(dut) {
		t.Logf("TODO: community-set-refs not supported b/316833803")
	} else {
		// Configure add_comm_60 [60:1] to match_comm_and_prefix_add_2_community_sets statement
		addCommunity60 := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(addComm60)

		cs5 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
		for _, commMatch5 := range addComm60Refs {
			if commMatch5 != "" {
				cs5 = append(cs5, oc.UnionString(commMatch5))
			}
		}
		addCommunity60.SetCommunityMember(cs5)
		if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
			addCommunity60.SetMatchSetOptions(matchInvert)
		}

		// Configure add_comm_70 [70:1] to match_comm_and_prefix_add_2_community_sets statement
		addCommunity70 := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(addComm70)

		cs6 := []oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{}
		for _, commMatch6 := range addComm70Refs {
			if commMatch6 != "" {
				cs6 = append(cs6, oc.UnionString(commMatch6))
			}
		}
		addCommunity70.SetCommunityMember(cs6)
		if deviations.BGPConditionsMatchCommunitySetUnsupported(dut) {
			addCommunity70.SetMatchSetOptions(matchInvert)
		}
		// Added bgp-actions: community-set-refs to match_comm_and_prefix_add_2_community_sets statement
		stmt4.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().GetOrCreateReference().SetCommunitySetRefs(setCommunitySetRefs)
		stmt4.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetMethod(oc.SetCommunity_Method_REFERENCE)
		stmt4.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetOptions(oc.BgpPolicy_BgpSetCommunityOptionType_ADD)

		stmt6.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().GetOrCreateReference().SetCommunitySetRefs(setCommunitySetRefs)
		stmt6.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetMethod(oc.SetCommunity_Method_REFERENCE)
		stmt6.GetOrCreateActions().GetOrCreateBgpActions().GetOrCreateSetCommunity().SetOptions(oc.BgpPolicy_BgpSetCommunityOptionType_ADD)
	}
	// set-local-pref = 5
	stmt4.GetOrCreateActions().GetOrCreateBgpActions().SetSetLocalPref(localPref)
	stmt6.GetOrCreateActions().GetOrCreateBgpActions().SetSetLocalPref(localPref)

	if !deviations.SkipSettingStatementForPolicy(dut) {
		stmt4.GetOrCreateActions().SetPolicyResult(nextstatementResult)
		stmt6.GetOrCreateActions().SetPolicyResult(nextstatementResult)
	}

	// Configure multi_policy:STATEMENT5: match_aspath_set_med statement
	stmt5, err := pdef1.AppendNewStatement(matchAspathSetMedStatement)
	if err != nil {
		t.Fatalf("AppendNewStatement(%s) failed: %v", matchAspathSetMedStatement, err)
	}

	// Configure my_aspath: [ "65512" ] to match_aspath_set_med statement
	if !deviations.BgpAspathsetUnsupported(dut) {
		myAspath := rp.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateAsPathSet(myAsPathName)
		myAspath.SetAsPathSetMember([]string{strconv.Itoa(int(cfgplugins.AteAS2))})

		if !deviations.MatchAsPathSetUnsupported(dut) {
			stmt5.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchAsPathSet().SetAsPathSet(myAsPathName)
			stmt5.GetOrCreateConditions().GetOrCreateBgpConditions().GetOrCreateMatchAsPathSet().SetMatchSetOptions(oc.E_RoutingPolicy_MatchSetOptionsType(matchAny))
		}
	}
	// Configure set-med 100
	stmt5.GetOrCreateActions().GetOrCreateBgpActions().SetMed = oc.UnionUint32(medValue)
	if !deviations.BGPSetMedActionUnsupported(dut) {
		stmt5.GetOrCreateActions().GetOrCreateBgpActions().SetMedAction = oc.BgpPolicy_BgpSetMedAction_SET
	}
	stmt5.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	if deviations.CommunityMemberRegexUnsupported(dut) {
		gnmi.Update(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)
	} else {
		gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)
	}

	// Configure the parent BGP import and export policy.
	dni := deviations.DefaultNetworkInstance(dut)
	pathV6 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv6).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).ApplyPolicy()
	policyV6 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv6).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).GetOrCreateApplyPolicy()
	policyV6.SetImportPolicy([]string{parentPolicy})
	policyV6.SetExportPolicy([]string{parentPolicy})
	if !deviations.DefaultRoutePolicyUnsupported(dut) {
		policyV6.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
		policyV6.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
	}
	gnmi.Replace(t, dut, pathV6.Config(), policyV6)

	pathV4 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv4).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).ApplyPolicy()
	policyV4 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv4).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateApplyPolicy()
	policyV4.SetImportPolicy([]string{parentPolicy})
	policyV4.SetExportPolicy([]string{parentPolicy})
	if !deviations.DefaultRoutePolicyUnsupported(dut) {
		policyV4.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
		policyV4.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
	}
	gnmi.Replace(t, dut, pathV4.Config(), policyV4)

	pathV61 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv61).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).ApplyPolicy()
	policyV61 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv61).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).GetOrCreateApplyPolicy()
	policyV61.SetExportPolicy([]string{parentPolicy})
	if !deviations.DefaultRoutePolicyUnsupported(dut) {
		policyV61.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
		policyV61.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
	}
	gnmi.Replace(t, dut, pathV61.Config(), policyV61)
	if !deviations.SkipBgpSendCommunityType(dut) {
		gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv61).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).SendCommunityType().Config(), []oc.E_Bgp_CommunityType{oc.Bgp_CommunityType_STANDARD, oc.Bgp_CommunityType_EXTENDED})
	}

	pathV41 := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv41).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).ApplyPolicy()
	policyV41 := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).GetOrCreateBgp().GetOrCreateNeighbor(ipv41).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).GetOrCreateApplyPolicy()
	policyV41.SetExportPolicy([]string{parentPolicy})
	if !deviations.DefaultRoutePolicyUnsupported(dut) {
		policyV41.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
		policyV41.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
	}
	gnmi.Replace(t, dut, pathV41.Config(), policyV41)
	if !deviations.SkipBgpSendCommunityType(dut) {
		gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(ipv41).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).SendCommunityType().Config(), []oc.E_Bgp_CommunityType{oc.Bgp_CommunityType_STANDARD, oc.Bgp_CommunityType_EXTENDED})
	}
}

func configureOTG(t *testing.T, bs *cfgplugins.BGPSession, prefixesV4 [][]string, prefixesV6 [][]string, communityMembers [][][]int) {
	t.Logf("configure OTG")
	devices := bs.ATETop.Devices().Items()

	ipv4 := devices[1].Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	bgp4Peer := devices[1].Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]

	ipv6 := devices[1].Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	bgp6Peer := devices[1].Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]

	for index, prefixes := range prefixesV4 {
		bgp4PeerRoute := bgp4Peer.V4Routes().Add()
		bgp4PeerRoute.SetName(bs.ATEPorts[1].Name + ".BGP4.peer.dut." + strconv.Itoa(index))
		bgp4PeerRoute.SetNextHopIpv4Address(ipv4.Address())

		route4Address1 := bgp4PeerRoute.Addresses().Add().SetAddress(prefixes[0])
		route4Address1.SetPrefix(prefixV4Len)
		route4Address2 := bgp4PeerRoute.Addresses().Add().SetAddress(prefixes[1])
		route4Address2.SetPrefix(prefixV4Len)

		bgp6PeerRoute := bgp6Peer.V6Routes().Add()
		bgp6PeerRoute.SetName(bs.ATEPorts[1].Name + ".BGP6.peer.dut." + strconv.Itoa(index))
		bgp6PeerRoute.SetNextHopIpv6Address(ipv6.Address())

		route6Address1 := bgp6PeerRoute.Addresses().Add().SetAddress(prefixesV6[index][0])
		route6Address1.SetPrefix(prefixV6Len)
		route6Address2 := bgp6PeerRoute.Addresses().Add().SetAddress(prefixesV6[index][1])
		route6Address2.SetPrefix(prefixV6Len)

		for _, commu := range communityMembers[index] {
			if commu[0] != 0 {
				commv4 := bgp4PeerRoute.Communities().Add()
				commv4.SetType(gosnappi.BgpCommunityType.MANUAL_AS_NUMBER)
				commv4.SetAsNumber(uint32(commu[0]))
				commv4.SetAsCustom(uint32(commu[1]))

				commv6 := bgp6PeerRoute.Communities().Add()
				commv6.SetType(gosnappi.BgpCommunityType.MANUAL_AS_NUMBER)
				commv6.SetAsNumber(uint32(commu[0]))
				commv6.SetAsCustom(uint32(commu[1]))
			}
		}
	}
}

func configureFlowV4(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Logf("configure V4 Flow on traffic generator")
	for index, prefixPairV4 := range prefixesV4 {
		flow := bs.ATETop.Flows().Add().SetName("flow" + "ipv4" + strconv.Itoa(index))
		flow.Metrics().SetEnable(true)

		flow.TxRx().Device().
			SetTxNames([]string{bs.ATEPorts[0].Name + ".IPv4"}).
			SetRxNames([]string{bs.ATEPorts[1].Name + ".BGP4.peer.dut." + strconv.Itoa(index)})

		flow.Duration().FixedPackets().SetPackets(totalPackets)
		flow.Size().SetFixed(1500)
		flow.Rate().SetPps(trafficPps)

		e := flow.Packet().Add().Ethernet()
		e.Src().SetValue(bs.ATEPorts[1].MAC)

		v4 := flow.Packet().Add().Ipv4()
		v4.Src().SetValue(bs.ATEPorts[0].IPv4)
		v4.Dst().SetValues(prefixPairV4)
	}
}

func configureFlowV6(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Logf("configure V6 Flow on traffic generator")
	for index, prefixPairV6 := range prefixesV6 {
		flow := bs.ATETop.Flows().Add().SetName("flow" + "ipv6" + strconv.Itoa(index))
		flow.Metrics().SetEnable(true)

		flow.TxRx().Device().
			SetTxNames([]string{bs.ATEPorts[0].Name + ".IPv6"}).
			SetRxNames([]string{bs.ATEPorts[1].Name + ".BGP6.peer.dut." + strconv.Itoa(index)})

		flow.Duration().FixedPackets().SetPackets(totalPackets)
		flow.Size().SetFixed(1500)
		flow.Rate().SetPps(trafficPps)

		e := flow.Packet().Add().Ethernet()
		e.Src().SetValue(bs.ATEPorts[1].MAC)

		v6 := flow.Packet().Add().Ipv6()
		v6.Src().SetValue(bs.ATEPorts[0].IPv6)
		v6.Dst().SetValues(prefixPairV6)
	}
}

func verifyTrafficV4AndV6(t *testing.T, bs *cfgplugins.BGPSession, testResults [6]bool) {
	presentRoutes := make(map[string]cfgplugins.RouteInfo)
	absentRoutes := make(map[string]cfgplugins.RouteInfo)
	for index, prefixPairV4 := range prefixesV4 {
		target := absentRoutes
		if testResults[index] {
			target = presentRoutes
		}
		target[fmt.Sprintf("%s/%d", prefixPairV4[0], prefixV4Len)] = cfgplugins.RouteInfo{IPType: cfgplugins.IPv4}
		target[fmt.Sprintf("%s/%d", prefixPairV4[1], prefixV4Len)] = cfgplugins.RouteInfo{IPType: cfgplugins.IPv4}
		target[fmt.Sprintf("%s/%d", prefixesV6[index][0], prefixV6Len)] = cfgplugins.RouteInfo{IPType: cfgplugins.IPv6}
		target[fmt.Sprintf("%s/%d", prefixesV6[index][1], prefixV6Len)] = cfgplugins.RouteInfo{IPType: cfgplugins.IPv6}
	}
	cfgplugins.VerifyRoutes(t, bs.DUT, presentRoutes, cfgplugins.VerifyRoutesOptions{Fatal: true})
	cfgplugins.VerifyRoutesAbsent(t, bs.DUT, absentRoutes, cfgplugins.VerifyRoutesOptions{Fatal: true})

	sleepTime := time.Duration(totalPackets/trafficPps) + 2
	bs.ATE.OTG().StartTraffic(t)
	time.Sleep(time.Second * sleepTime)
	bs.ATE.OTG().StopTraffic(t)
	for index, prefixPairV4 := range prefixesV4 {
		t.Logf("Running traffic test for IPv4 prefixes: [%s, %s]. Expected Result: [%t]", prefixPairV4[0], prefixPairV4[1], testResults[index])
		t.Logf("Running traffic test for IPv6 prefixes: [%s, %s]. Expected Result: [%t]", prefixesV6[index][0], prefixesV6[index][1], testResults[index])

		otg := bs.ATE.OTG()
		flowV4 := "flow" + "ipv4" + strconv.Itoa(index)
		flowV6 := "flow" + "ipv6" + strconv.Itoa(index)
		expectSuccess := testResults[index]

		// IPv4 Telemetry Watch & Verification
		t.Log("Checking flow telemetry for v4...")
		inPktsQueryV4 := gnmi.OTG().Flow(flowV4).Counters().InPkts().State()
		outPktsQueryV4 := gnmi.OTG().Flow(flowV4).Counters().OutPkts().State()

		gnmi.Watch(t, otg, inPktsQueryV4, 45*time.Second, func(v *ygnmi.Value[uint64]) bool {
			rx, present := v.Val()
			if !present {
				return false
			}
			tx, txPresent := gnmi.Lookup(t, otg, outPktsQueryV4).Val()
			if !txPresent || tx == 0 {
				return false
			}
			if expectSuccess {
				// Wait for rx to catch up to within 1 packet of tx
				return tx >= rx && (tx-rx) <= tolerancePct
			}
			// Wait for 100% packet loss (allowing 1 stray packet)
			return rx <= tolerancePct
		}).Await(t)

		txPackets := gnmi.Get(t, otg, outPktsQueryV4)
		rxPackets := gnmi.Get(t, otg, inPktsQueryV4)

		if txPackets == 0 {
			t.Fatalf("IXIA traffic generation failed: TxPkts = 0 for flow %s", flowV4)
		}

		lossPct := float32(txPackets-rxPackets) * 100 / float32(txPackets)

		if expectSuccess && (txPackets-rxPackets) > tolerancePct {
			t.Errorf("FAIL- got %.2f%% packet loss (%d lost) for %s flow and prefixes: [%s, %s]; want <= %d packet(s) lost", lossPct, (txPackets - rxPackets), flowV4, prefixPairV4[0], prefixPairV4[1], tolerancePct)
		} else if !expectSuccess && rxPackets > tolerancePct {
			t.Errorf("FAIL- got %.2f%% packet loss (%d received) for %s flow and prefixes: [%s, %s]; want <= %d packet(s) received (100%% loss)", lossPct, rxPackets, flowV4, prefixPairV4[0], prefixPairV4[1], tolerancePct)
		} else {
			t.Logf("Traffic validation successful for Prefixes: [%s, %s]. Result: [%t] PacketsTx: %d PacketsRx: %d", prefixPairV4[0], prefixPairV4[1], expectSuccess, txPackets, rxPackets)
		}

		// IPv6 Telemetry Watch & Verification

		t.Log("Checking flow telemetry for v6...")
		inPktsQueryV6 := gnmi.OTG().Flow(flowV6).Counters().InPkts().State()
		outPktsQueryV6 := gnmi.OTG().Flow(flowV6).Counters().OutPkts().State()

		gnmi.Watch(t, otg, inPktsQueryV6, 45*time.Second, func(v *ygnmi.Value[uint64]) bool {
			rx, present := v.Val()
			if !present {
				return false
			}
			tx, txPresent := gnmi.Lookup(t, otg, outPktsQueryV6).Val()
			if !txPresent || tx == 0 {
				return false
			}
			if expectSuccess {
				// Wait for rx to catch up to within 1 packet of tx
				return tx >= rx && (tx-rx) <= tolerancePct
			}
			// Wait for 100% packet loss (allowing 1 stray packet)
			return rx <= tolerancePct
		}).Await(t)

		txPackets6, _ := gnmi.Lookup(t, otg, outPktsQueryV6).Val()
		rxPackets6, _ := gnmi.Lookup(t, otg, inPktsQueryV6).Val()

		if txPackets6 == 0 {
			t.Fatalf("IXIA traffic generation failed: TxPkts = 0 for flow %s", flowV6)
		}

		lossPct6 := float32(txPackets6-rxPackets6) * 100 / float32(txPackets6)

		if expectSuccess && (txPackets6-rxPackets6) > tolerancePct {
			t.Errorf("FAIL- got %.2f%% packet loss (%d lost) for %s flow and prefixes: [%s, %s]; want <= %d packet(s) lost", lossPct6, (txPackets6 - rxPackets6), flowV6, prefixesV6[index][0], prefixesV6[index][1], tolerancePct)
		} else if !expectSuccess && rxPackets6 > tolerancePct {
			t.Errorf("FAIL- got %.2f%% packet loss (%d received) for %s flow and prefixes: [%s, %s]; want <= %d packet(s) received (100%% loss)", lossPct6, rxPackets6, flowV6, prefixesV6[index][0], prefixesV6[index][1], tolerancePct)
		} else {
			t.Logf("Traffic validation successful for Prefixes: [%s, %s]. Result: [%t] PacketsTx: %d PacketsRx: %d", prefixesV6[index][0], prefixesV6[index][1], expectSuccess, txPackets6, rxPackets6)
		}
	}

	// Log flow and port metrics
	otgutils.LogFlowMetrics(t, bs.ATE.OTG(), bs.ATETop)
	otgutils.LogPortMetrics(t, bs.ATE.OTG(), bs.ATETop)
}

func awaitBGPReady(t *testing.T, bs *cfgplugins.BGPSession, ipv4, ipv6, ipv41, ipv61 string) {
	t.Helper()
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(bs.DUT)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp()
	for _, nbr := range []string{ipv4, ipv6, ipv41, ipv61} {
		gnmi.Await(t, bs.DUT, bgpPath.Neighbor(nbr).SessionState().State(), 2*time.Minute, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
	}

	for _, device := range bs.ATETop.Devices().Items() {
		bgp4Peer := device.Bgp().Ipv4Interfaces().Items()[0].Peers().Items()[0]
		bgp6Peer := device.Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]
		gnmi.Await(t, bs.ATE.OTG(), gnmi.OTG().BgpPeer(bgp4Peer.Name()).SessionState().State(), 2*time.Minute, otgtelemetry.BgpPeer_SessionState_ESTABLISHED)
		gnmi.Await(t, bs.ATE.OTG(), gnmi.OTG().BgpPeer(bgp6Peer.Name()).SessionState().State(), 2*time.Minute, otgtelemetry.BgpPeer_SessionState_ESTABLISHED)
	}
}

func validateLocalPreferenceV4(t *testing.T, dut *ondatra.DUTDevice, prefix string, metricValue uint32) {
	dni := deviations.DefaultNetworkInstance(dut)
	bgpRIBPath := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp().Rib()
	locRib := gnmi.Get[*oc.NetworkInstance_Protocol_Bgp_Rib_AfiSafi_Ipv4Unicast_LocRib](t, dut, bgpRIBPath.AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Ipv4Unicast().LocRib().State())
	found := false
	for k, lr := range locRib.Route {
		prefixAddr := strings.Split(lr.GetPrefix(), "/")
		if prefixAddr[0] == prefix {
			found = true
			t.Logf("Found Route(prefix %s, origin: %v, pathid: %d) => %s", k.Prefix, k.Origin, k.PathId, lr.GetPrefix())
			if !deviations.SkipCheckingAttributeIndex(dut) {
				attrSet := gnmi.Get[*oc.NetworkInstance_Protocol_Bgp_Rib_AttrSet](t, dut, bgpRIBPath.AttrSet(lr.GetAttrIndex()).State())
				if attrSet == nil || attrSet.GetLocalPref() != metricValue {
					t.Errorf("No local pref found for prefix %s", prefix)
				}
				break
			} else {
				attrSetList := gnmi.GetAll[*oc.NetworkInstance_Protocol_Bgp_Rib_AttrSet](t, dut, bgpRIBPath.AttrSetAny().State())
				foundLP := false
				for _, attrSet := range attrSetList {
					if attrSet.GetLocalPref() == metricValue {
						foundLP = true
						t.Logf("Found local pref %d for prefix %s", attrSet.GetLocalPref(), prefix)
						break
					}
				}
				if !foundLP {
					t.Errorf("No local pref found for prefix %s", prefix)
				}
			}
		}
	}

	if !found {
		t.Errorf("No Route found for prefix %s", prefix)
	}
}

func validateLocalPreferenceV6(t *testing.T, dut *ondatra.DUTDevice, prefix string, metricValue uint32) {
	dni := deviations.DefaultNetworkInstance(dut)
	bgpRIBPath := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp().Rib()
	locRib := gnmi.Get[*oc.NetworkInstance_Protocol_Bgp_Rib_AfiSafi_Ipv6Unicast_LocRib](t, dut, bgpRIBPath.AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Ipv6Unicast().LocRib().State())
	found := false
	for k, lr := range locRib.Route {
		prefixAddr := strings.Split(lr.GetPrefix(), "/")
		if prefixAddr[0] == prefix {
			found = true
			t.Logf("Found Route(prefix %s, origin: %v, pathid: %d) => %s", k.Prefix, k.Origin, k.PathId, lr.GetPrefix())
			if !deviations.SkipCheckingAttributeIndex(dut) {
				attrSet := gnmi.Get[*oc.NetworkInstance_Protocol_Bgp_Rib_AttrSet](t, dut, bgpRIBPath.AttrSet(lr.GetAttrIndex()).State())
				if attrSet == nil || attrSet.GetLocalPref() != metricValue {
					t.Errorf("No local pref found for prefix %s", prefix)
				}
				break
			} else {
				attrSetList := gnmi.GetAll[*oc.NetworkInstance_Protocol_Bgp_Rib_AttrSet](t, dut, bgpRIBPath.AttrSetAny().State())
				foundLP := false
				for _, attrSet := range attrSetList {
					if attrSet.GetLocalPref() == metricValue {
						foundLP = true
						t.Logf("Found local pref %d for prefix %s", attrSet.GetLocalPref(), prefix)
						break
					}
				}
				if !foundLP {
					t.Errorf("No local pref found for prefix %s", prefix)
				}
			}
		}
	}

	if !found {
		t.Errorf("No Route found for prefix %s", prefix)
	}
}

func validateOTGBgpPrefixV6AndASLocalPrefMED(t *testing.T, otg *otg.OTG, dut *ondatra.DUTDevice, config gosnappi.Config, peerName, ipAddr string, prefixLen uint32, pathAttr string, metric []uint32) {
	// t.Helper()
	_, ok := gnmi.WatchAll(t,
		otg,
		gnmi.OTG().BgpPeer(peerName).UnicastIpv6PrefixAny().State(),
		30*time.Second,
		func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
			_, present := v.Val()
			return present
		}).Await(t)
	var foundPrefix = false
	if ok {
		bgpPrefixes := gnmi.GetAll[*otgtelemetry.BgpPeer_UnicastIpv6Prefix](t, otg, gnmi.OTG().BgpPeer(peerName).UnicastIpv6PrefixAny().State())
		for _, bgpPrefix := range bgpPrefixes {
			if bgpPrefix.Address != nil && bgpPrefix.GetAddress() == ipAddr &&
				bgpPrefix.PrefixLength != nil && bgpPrefix.GetPrefixLength() == prefixLen {
				foundPrefix = true
				t.Logf("Prefix recevied on OTG is correct, got prefix %v, want prefix %v", bgpPrefix.GetAddress(), ipAddr)
				switch pathAttr {
				case otgMED:
					if bgpPrefix.GetMultiExitDiscriminator() != metric[0] {
						t.Errorf("For Prefix %v, got MED %d want MED %d", bgpPrefix.GetAddress(), bgpPrefix.GetMultiExitDiscriminator(), metric)
					} else {
						t.Logf("For Prefix %v, got MED %d want MED %d", bgpPrefix.GetAddress(), bgpPrefix.GetMultiExitDiscriminator(), metric)
					}
				case otgASPath:
					if len(bgpPrefix.AsPath[0].GetAsNumbers()) != len(metric) {
						t.Logf("AS number: %v", bgpPrefix.AsPath[0].GetAsNumbers())
						t.Logf("Metric: %v", metric)
						t.Errorf("For Prefix %v, got AS Path Prepend %d want AS Path Prepend %d", bgpPrefix.GetAddress(), len(bgpPrefix.AsPath[0].GetAsNumbers()), len(metric))
					} else {
						for index, asPath := range bgpPrefix.AsPath[0].GetAsNumbers() {
							if asPath == metric[index] {
								t.Logf("Comparing if got AS Path %v, want AS Path %v, are equal", bgpPrefix.AsPath[0].GetAsNumbers()[index], metric[index])
							} else {
								t.Errorf("For Prefix %v, got AS Path %d want AS Path %d", bgpPrefix.GetAddress(), bgpPrefix.AsPath[0].GetAsNumbers(), metric)
							}
						}
						t.Logf("For Prefix %v, got AS Path %d want AS Path %d", bgpPrefix.GetAddress(), bgpPrefix.AsPath[0].GetAsNumbers(), metric)
					}
				case otglocalPref:
					if !deviations.BGPRibOcPathUnsupported(dut) {
						validateLocalPreferenceV6(t, dut, ipAddr, metric[0])
					}
				case otgCommunity:
					t.Logf("For Prefix %v, Community received on OTG: %v", bgpPrefix.GetAddress(), bgpPrefix.Community)
					for _, gotCommunity := range bgpPrefix.Community {
						// TODO: add check for community
						t.Logf("community AS:%d val: %d", gotCommunity.GetCustomAsNumber(), gotCommunity.GetCustomAsValue())
					}
				default:
					t.Errorf("Incorrect Routing Policy. Expected MED, Local Pref or AS Path Prepend!!!!")
				}
				break
			}
		}
	}
	if !foundPrefix {
		t.Errorf("Prefix %v not received on OTG", ipAddr)
	}
}

// validateOTGBgpPrefixV4AndASLocalPrefMED verifies that the IPv4 prefix is received on OTG.
func validateOTGBgpPrefixV4AndASLocalPrefMED(t *testing.T, otg *otg.OTG, dut *ondatra.DUTDevice, config gosnappi.Config, peerName, ipAddr string, prefixLen uint32, pathAttr string, metric []uint32) {
	// t.Helper()
	_, ok := gnmi.WatchAll(t,
		otg,
		gnmi.OTG().BgpPeer(peerName).UnicastIpv4PrefixAny().State(),
		30*time.Second,
		func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			_, present := v.Val()
			return present
		}).Await(t)
	var foundPrefix = false
	if ok {
		bgpPrefixes := gnmi.GetAll[*otgtelemetry.BgpPeer_UnicastIpv4Prefix](t, otg, gnmi.OTG().BgpPeer(peerName).UnicastIpv4PrefixAny().State())
		for _, bgpPrefix := range bgpPrefixes {
			if bgpPrefix.Address != nil && bgpPrefix.GetAddress() == ipAddr &&
				bgpPrefix.PrefixLength != nil && bgpPrefix.GetPrefixLength() == prefixLen {
				foundPrefix = true
				t.Logf("Prefix recevied on OTG is correct, got prefix %v, want prefix %v", bgpPrefix.GetAddress(), ipAddr)
				switch pathAttr {
				case otgMED:
					if bgpPrefix.GetMultiExitDiscriminator() != metric[0] {
						t.Errorf("For Prefix %v, got MED %d want MED %d", bgpPrefix.GetAddress(), bgpPrefix.GetMultiExitDiscriminator(), metric)
					} else {
						t.Logf("For Prefix %v, got MED %d want MED %d", bgpPrefix.GetAddress(), bgpPrefix.GetMultiExitDiscriminator(), metric)
					}
				case otgASPath:
					if len(bgpPrefix.AsPath[0].GetAsNumbers()) != len(metric) {
						t.Logf("AS number: %v", bgpPrefix.AsPath[0].GetAsNumbers())
						t.Logf("Metric: %v", metric)
						t.Errorf("For Prefix %v, got AS Path Prepend %d want AS Path Prepend %d", bgpPrefix.GetAddress(), len(bgpPrefix.AsPath[0].GetAsNumbers()), len(metric))
					} else {
						for index, asPath := range bgpPrefix.AsPath[0].GetAsNumbers() {
							if asPath == metric[index] {
								t.Logf("Comparing if got AS Path %v, want AS Path %v, are equal", bgpPrefix.AsPath[0].GetAsNumbers()[index], metric[index])
							} else {
								t.Errorf("For Prefix %v, got AS Path %d want AS Path %d", bgpPrefix.GetAddress(), bgpPrefix.AsPath[0].GetAsNumbers(), metric)
							}
						}
						t.Logf("For Prefix %v, got AS Path %d want AS Path %d are equal", bgpPrefix.GetAddress(), bgpPrefix.AsPath[0].GetAsNumbers(), metric)
					}
				case otglocalPref:
					if !deviations.BGPRibOcPathUnsupported(dut) {
						validateLocalPreferenceV4(t, dut, ipAddr, metric[0])
					}
				case otgCommunity:
					t.Logf("For Prefix %v, Community received on OTG: %v", bgpPrefix.GetAddress(), bgpPrefix.Community)
					for _, gotCommunity := range bgpPrefix.Community {
						// TODO: add check for community
						t.Logf("community AS:%d val: %d", gotCommunity.GetCustomAsNumber(), gotCommunity.GetCustomAsValue())
					}
				default:
					t.Errorf("Incorrect BGP Path Attribute. Expected MED, Local Pref or AS Path Prepend!!!!")
				}
				break
			}
		}
	}
	if !foundPrefix {
		t.Errorf("Prefix %v not received on OTG", ipAddr)
	}
}

// TestImportExportMultifacetMatchActionsBGPPolicy covers RT-7.11
func TestImportExportMultifacetMatchActionsBGPPolicy(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()
	var otgConfig gosnappi.Config

	bs := cfgplugins.NewBGPSession(t, cfgplugins.PortCount2, nil)
	bs.WithEBGP(t, []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST}, []string{
		"port1", "port2"}, true, false)
	if deviations.BgpRibStreamingConfigRequired(dut) {
		cfgplugins.DeviationBgpRibStreamingConfigRequired(t, dut)
	}

	configureOTG(t, bs, prefixesV4, prefixesV6, communityMembers)
	configureFlowV4(t, bs)
	configureFlowV6(t, bs)
	bs.PushAndStart(t)

	ipv4 := bs.ATETop.Devices().Items()[1].Ethernets().Items()[0].Ipv4Addresses().Items()[0].Address()
	ipv6 := bs.ATETop.Devices().Items()[1].Ethernets().Items()[0].Ipv6Addresses().Items()[0].Address()

	ipv41 := bs.ATETop.Devices().Items()[0].Ethernets().Items()[0].Ipv4Addresses().Items()[0].Address()
	ipv61 := bs.ATETop.Devices().Items()[0].Ethernets().Items()[0].Ipv6Addresses().Items()[0].Address()
	awaitBGPReady(t, bs, ipv4, ipv6, ipv41, ipv61)

	t.Logf("Verify Import Export Accept all bgp policy")
	configureImportExportAcceptAllBGPPolicy(t, bs.DUT, ipv4, ipv6)

	testResults := [6]bool{true, true, true, true, true, true}
	verifyTrafficV4AndV6(t, bs, testResults)

	// Delete routePolicy policy applied to neighbor
	deleteBGPPolicy(t, dut, []*bgpNbrList{
		{
			nbrAddr: ipv4,
			afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
		},
		{
			nbrAddr: ipv6,
			afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
		},
	})

	testResults1 := [6]bool{false, true, false, false, true, true}
	configureImportExportMultifacetMatchActionsBGPPolicy(t, bs.DUT, ipv4, ipv6, ipv41, ipv61)
	verifyTrafficV4AndV6(t, bs, testResults1)

	testMedResults := [6]bool{false, true, false, false, true, true}
	testASPathResults := [6]bool{false, true, false, false, true, true}
	testLocalPrefResults := [6]bool{false, false, false, false, true, false}
	testCommunityResults := [6]bool{false, true, false, false, true, true}

	medValue := []uint32{medValue}
	asPathValue := []uint32{cfgplugins.DutAS, cfgplugins.AteAS2}
	localPrefValue := []uint32{localPref}
	communityResultValue := []uint32{}

	if deviations.BgpCommunitySetRefsUnsupported(dut) {
		for index, cm := range communityMembers {
			if testCommunityResults[index] {
				communityReceived = append(communityReceived, cm)
			}
		}
	} else {
		communityReceived = [][][]int{
			append(communityMembers[1], []int{40, 1}, []int{40, 2}),
			append(communityMembers[4], []int{40, 2}, []int{60, 1}, []int{70, 1}),
			append(communityMembers[5], []int{40, 1}, []int{40, 2})}
	}

	for index, prefix := range prefixesV4 {
		if testMedResults[index] {
			for idx, pref := range prefix {
				validateOTGBgpPrefixV4AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP4.peer", pref, prefixV4Len, otgMED, medValue)
				validateOTGBgpPrefixV6AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP6.peer", prefixesV6[index][idx], prefixV6Len, otgMED, medValue)
			}
		}
		if testLocalPrefResults[index] {
			for idx, pref := range prefix {
				validateOTGBgpPrefixV4AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP4.peer", pref, prefixV4Len, otglocalPref, localPrefValue)
				validateOTGBgpPrefixV6AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP6.peer", prefixesV6[index][idx], prefixV6Len, otglocalPref, localPrefValue)
			}
		}
		if testASPathResults[index] {
			for idx, pref := range prefix {
				validateOTGBgpPrefixV4AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP4.peer", pref, prefixV4Len, otgASPath, asPathValue)
				validateOTGBgpPrefixV6AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP6.peer", prefixesV6[index][idx], prefixV6Len, otgASPath, asPathValue)
			}
		}
		if testCommunityResults[index] && !deviations.SkipBgpSendCommunityType(dut) {
			for idx, pref := range prefix {
				validateOTGBgpPrefixV4AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP4.peer", pref, prefixV4Len, otgCommunity, communityResultValue)
				validateOTGBgpPrefixV6AndASLocalPrefMED(t, otg, dut, otgConfig, bs.ATEPorts[0].Name+".BGP6.peer", prefixesV6[index][idx], prefixV6Len, otgCommunity, communityResultValue)
			}
		}
	}
}
