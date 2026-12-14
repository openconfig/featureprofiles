// Copyright 2023 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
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
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

type DecapMPLSParams struct {
	ScaleStaticLSP          bool
	MplsStaticLabels        []int
	MplsStaticLabelsForIPv6 []int
	NextHops                []string
	NextHopsV6              []string
}

// MPLSStaticLSP configures static MPLS label binding using OC on device.
func MPLSStaticLSP(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, nextHopIP string, intfName string, protocolType string) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			if intfName != "" {
				cliConfig = fmt.Sprintf(`
					mpls ip
					mpls static top-label %v %s %s pop payload-type %s
					`, incomingLabel, intfName, nextHopIP, protocolType)
			} else {
				cliConfig = fmt.Sprintf(`
					mpls ip
					mpls static top-label %v %s pop payload-type %s
					`, incomingLabel, nextHopIP, protocolType)
			}
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspOCUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	staticMplsCfg := mplsCfg.GetOrCreateLsps().GetOrCreateStaticLsp(lspName)
	staticMplsCfg.GetOrCreateEgress().SetIncomingLabel(oc.UnionUint32(incomingLabel))
	staticMplsCfg.GetOrCreateEgress().SetNextHop(nextHopIP)
	staticMplsCfg.GetOrCreateEgress().SetPushLabel(oc.Egress_PushLabel_IMPLICIT_NULL)

	gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// NewStaticMplsLspPopLabel configures static MPLS label binding (LBL1) using CLI with deviation, if OC is unsupported on the device.
func NewStaticMplsLspPopLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, intfName string, nextHopIP string, protocolType string) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			if intfName != "" {
				cliConfig = fmt.Sprintf(`
					mpls ip
					mpls static top-label %v %s %s pop payload-type %s
					`, incomingLabel, intfName, nextHopIP, protocolType)
			} else {
				cliConfig = fmt.Sprintf(`
					mpls ip
					mpls static top-label %v %s pop payload-type %s
					`, incomingLabel, nextHopIP, protocolType)
			}
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	staticMplsCfg := mplsCfg.GetOrCreateLsps().GetOrCreateStaticLsp(lspName)
	staticMplsCfg.GetOrCreateEgress().SetIncomingLabel(oc.UnionUint32(incomingLabel))
	staticMplsCfg.GetOrCreateEgress().SetNextHop(nextHopIP)
	staticMplsCfg.GetOrCreateEgress().SetPushLabel(oc.Egress_PushLabel_IMPLICIT_NULL)

	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// RemoveStaticMplsLspPopLabel removes static MPLS POP label binding using CLI with deviation, if OC is unsupported on the device.
func RemoveStaticMplsLspPopLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, intfName string, nextHopIP string, protocolType string) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			if intfName != "" {
				cliConfig = fmt.Sprintf(`
					no mpls static top-label %v %s %s pop payload-type %s
					`, incomingLabel, intfName, nextHopIP, protocolType)
			} else {
				cliConfig = fmt.Sprintf(`
					no mpls static top-label %v %s pop payload-type %s
					`, incomingLabel, nextHopIP, protocolType)
			}
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	mplsCfg.GetOrCreateLsps().DeleteStaticLsp(lspName)
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// NewStaticMplsLspSwapLabel configures a static MPLS LSP and swaps label.
func NewStaticMplsLspSwapLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, nextHopIP string, mplsSwapLabelTo uint32, lspNextHopIndex uint32) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			cliConfig = fmt.Sprintf(`
				mpls ip
    			mpls static top-label %v %s swap-label %v
				`, incomingLabel, nextHopIP, mplsSwapLabelTo)

			helpers.GnmiCLIConfig(t, dut, cliConfig)
		case ondatra.CISCO:
			cliConfig = fmt.Sprintf("mpls static lsp %v\n in-label %v allocate\n forward\n path 1 resolve-nexthop %v out-label %v", lspName, incomingLabel, nextHopIP, mplsSwapLabelTo)
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	// ConfigureDefaultNetworkInstance configures the default network instance name and type.
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	staticMplsCfg := mplsCfg.GetOrCreateLsps().GetOrCreateStaticLsp(lspName)
	staticMplsCfg.GetOrCreateEgress().SetIncomingLabel(oc.UnionUint32(incomingLabel))
	staticMplsCfg.GetOrCreateEgress().GetOrCreateLspNextHop(lspNextHopIndex).SetIpAddress(nextHopIP)
	staticMplsCfg.GetOrCreateEgress().GetOrCreateLspNextHop(lspNextHopIndex).SetPushLabel(oc.UnionUint32(mplsSwapLabelTo))
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// RemoveStaticMplsLspSwapLabel removes a static MPLS LSP and swaps label.
func RemoveStaticMplsLspSwapLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, nextHopIP string, mplsSwapLabelTo uint32) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:

			cliConfig = fmt.Sprintf(`
				no mpls static top-label %v %s swap-label %v
				`, incomingLabel, nextHopIP, mplsSwapLabelTo)

			helpers.GnmiCLIConfig(t, dut, cliConfig)
		case ondatra.CISCO:
			cliConfig = fmt.Sprintf("no mpls static lsp %v", lspName)
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	mplsCfg.GetOrCreateLsps().DeleteStaticLsp(lspName)
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// NewStaticMplsLspPushLabel configures a static MPLS LSP.
func NewStaticMplsLspPushLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, intfName string, nextHopIP string, destIP string, mplsPushLabel uint32, lspNextHopIndex uint32, protocolType string) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:

			cliConfig = fmt.Sprintf(`
    			mpls ip
				nexthop-group TestGrp type mpls
   					entry 0 push label-stack %v nexthop %s
				traffic-policies
					traffic-policy MPLS_TRAFFIC_POLICY
						match DA %s
						destination prefix %s
						actions
							count
							redirect next-hop group TestGrp
						match ipv4-all-default ipv4
						match ipv6-all-default ipv6
				interface %s
					traffic-policy input MPLS_TRAFFIC_POLICY
				`, mplsPushLabel, nextHopIP, protocolType, destIP, intfName)

			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	// ConfigureDefaultNetworkInstance configures the default network instance name and type.
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	staticMplsCfg := mplsCfg.GetOrCreateLsps().GetOrCreateStaticLsp(lspName)
	staticMplsCfg.GetOrCreateIngress().SetNextHop(nextHopIP)
	staticMplsCfg.GetOrCreateIngress().SetPushLabel(oc.UnionUint32(mplsPushLabel))
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

// RemoveStaticMplsLspPushLabel removes a static MPLS LSP.
func RemoveStaticMplsLspPushLabel(t *testing.T, dut *ondatra.DUTDevice, lspName string, intfName string) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:

			cliConfig = fmt.Sprintf(`
				interface %s
				no traffic-policy input MPLS_TRAFFIC_POLICY
				traffic-policies
					no traffic-policy MPLS_TRAFFIC_POLICY
				no nexthop-group TestGrp type mpls
				`, intfName)

			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	d := &oc.Root{}
	mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
	mplsCfg.GetOrCreateLsps().DeleteStaticLsp(lspName)
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
}

func MPLSStaticLSPByPass(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, nextHopIP string, protocolType string, byPass bool) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			cliConfig = fmt.Sprintf(`
					mpls ip
					mpls static top-label %v %s pop payload-type %s access-list bypass
					`, incomingLabel, nextHopIP, protocolType)
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspOCUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	} else {
		d := &oc.Root{}
		fptest.ConfigureDefaultNetworkInstance(t, dut)
		mplsCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateMpls()
		staticMplsCfg := mplsCfg.GetOrCreateLsps().GetOrCreateStaticLsp(lspName)
		staticMplsCfg.GetOrCreateEgress().SetIncomingLabel(oc.UnionUint32(incomingLabel))
		staticMplsCfg.GetOrCreateEgress().SetNextHop(nextHopIP)
		staticMplsCfg.GetOrCreateEgress().SetPushLabel(oc.Egress_PushLabel_IMPLICIT_NULL)

		gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mplsCfg)
	}
}

// RemoveMPLSStaticLSP removes a static MPLS label binding configured by MPLSStaticLSP.
func RemoveMPLSStaticLSP(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, lspName string, incomingLabel uint32, nextHopIP string, protocolType string, byPass bool) {
	if deviations.StaticMplsLspOCUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			bypassStr := ""
			if byPass {
				bypassStr = " access-list bypass"
			}
			cliConfig = fmt.Sprintf(`
					no mpls static top-label %v %s pop payload-type %s%s
					`, incomingLabel, nextHopIP, protocolType, bypassStr)
			helpers.GnmiCLIConfig(t, dut, cliConfig)
		default:
			t.Errorf("Deviation StaticMplsLspOCUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	}
	gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Lsps().StaticLsp(lspName).Config())
}

// mplsGlobalStaticLspAttributes configures the MPLS global static LSP attributes.
func mplsGlobalStaticLspAttributes(t *testing.T, ni *oc.NetworkInstance, params OcPolicyForwardingParams) {
	t.Helper()
	if params.DecapPolicy.DecapMPLSParams.ScaleStaticLSP {
		mplsCfgv4 := ni.GetOrCreateMpls()
		for i, nexthop := range params.DecapPolicy.DecapMPLSParams.NextHops {
			staticMplsCfgv4 := mplsCfgv4.GetOrCreateLsps().GetOrCreateStaticLsp(
				fmt.Sprintf("%s%d", params.DecapPolicy.StaticLSPNameIPv4, i),
			)
			egressv4 := staticMplsCfgv4.GetOrCreateEgress()
			egressv4.IncomingLabel = oc.UnionUint32(params.DecapPolicy.DecapMPLSParams.MplsStaticLabels[i])
			egressv4.NextHop = ygot.String(nexthop)
		}
		mplsCfgv6 := ni.GetOrCreateMpls()
		for i, nexthop := range params.DecapPolicy.DecapMPLSParams.NextHopsV6 {
			staticMplsCfgv6 := mplsCfgv6.GetOrCreateLsps().GetOrCreateStaticLsp(
				fmt.Sprintf("%s%d", params.DecapPolicy.StaticLSPNameIPv6, i),
			)
			egressv6 := staticMplsCfgv6.GetOrCreateEgress()
			egressv6.IncomingLabel = oc.UnionUint32(params.DecapPolicy.DecapMPLSParams.MplsStaticLabelsForIPv6[i])
			egressv6.NextHop = ygot.String(nexthop)
		}

	} else {
		mplsCfgv4 := ni.GetOrCreateMpls()
		staticMplsCfgv4 := mplsCfgv4.GetOrCreateLsps().GetOrCreateStaticLsp(params.DecapPolicy.StaticLSPNameIPv4)
		egressv4 := staticMplsCfgv4.GetOrCreateEgress()
		egressv4.IncomingLabel = oc.UnionUint32(params.DecapPolicy.StaticLSPLabelIPv4)
		egressv4.NextHop = ygot.String(params.DecapPolicy.StaticLSPNextHopIPv4)

		mplsCfgv6 := ni.GetOrCreateMpls()
		staticMplsCfgv6 := mplsCfgv6.GetOrCreateLsps().GetOrCreateStaticLsp(params.DecapPolicy.StaticLSPNameIPv6)
		egressv6 := staticMplsCfgv6.GetOrCreateEgress()
		egressv6.IncomingLabel = oc.UnionUint32(params.DecapPolicy.StaticLSPLabelIPv6)
		egressv6.NextHop = ygot.String(params.DecapPolicy.StaticLSPNextHopIPv6)
	}

	if params.DecapPolicy.StaticLSPNameMulticast != "" {
		mplsCfgMcast := ni.GetOrCreateMpls()
		staticMplsCfgMcast := mplsCfgMcast.GetOrCreateLsps().GetOrCreateStaticLsp(params.DecapPolicy.StaticLSPNameMulticast)
		egressMcast := staticMplsCfgMcast.GetOrCreateEgress()
		egressMcast.IncomingLabel = oc.UnionUint32(params.DecapPolicy.StaticLSPLabelMulticast)
		egressMcast.NextHop = ygot.String(params.DecapPolicy.StaticLSPNextHopMulticast)
	}
}

const aristaMPLSPipeModeCLI = "mpls tunnel termination php model ttl pipe dscp pipe"

// aristaJ3ModelRe matches Arista Jericho3 (R4 series) hardware models, such as
// DCS-7808R4, DCS-7816R4, DCS-7816LR4, and DCS-7280R4K-32PE. This model-based
// check is temporary while StaticMplsUnsupported relies on native CLI.
var aristaJ3ModelRe = regexp.MustCompile(`(?i)^DCS-\d+[A-Z-]*R4(?:$|[^0-9])`)

// isAristaJ3Model reports whether the given Arista hardware model is a Jericho3
// (R4 series) platform. On Jericho3, EOS rejects per-route `access-list bypass`
// and deprecates `payload-type` on static MPLS pop routes in favor of global
// PHP pipe mode (`mpls tunnel termination php model ttl pipe dscp pipe`).
func isAristaJ3Model(model string) bool {
	return aristaJ3ModelRe.MatchString(strings.TrimSpace(model))
}

func aristaStaticLSPConfigs(model string, params DecapMPLSParams) []string {
	isJ3 := isAristaJ3Model(model)
	if !params.ScaleStaticLSP {
		if isJ3 {
			return []string{staticLSPAristaJ3}
		}
		return []string{staticLSPArista}
	}

	var v4, v6 strings.Builder
	if isJ3 {
		for i, nexthop := range params.NextHops {
			if i < len(params.MplsStaticLabels) {
				fmt.Fprintf(&v4, "mpls static top-label %d %s pop\n", params.MplsStaticLabels[i], nexthop)
			}
		}
		for i, nexthopIpv6 := range params.NextHopsV6 {
			if i < len(params.MplsStaticLabelsForIPv6) {
				fmt.Fprintf(&v6, "mpls static top-label %d %s pop\n", params.MplsStaticLabelsForIPv6[i], nexthopIpv6)
			}
		}
	} else {
		for i, nexthop := range params.NextHops {
			if i < len(params.MplsStaticLabels) {
				fmt.Fprintf(&v4, "mpls static top-label %d %s pop payload-type ipv4 access-list bypass\n", params.MplsStaticLabels[i], nexthop)
			}
		}
		for i, nexthopIpv6 := range params.NextHopsV6 {
			if i < len(params.MplsStaticLabelsForIPv6) {
				fmt.Fprintf(&v6, "mpls static top-label %d %s pop payload-type ipv6 access-list bypass\n", params.MplsStaticLabelsForIPv6[i], nexthopIpv6)
			}
		}
	}

	var configs []string
	if v4Str := v4.String(); v4Str != "" {
		if isJ3 {
			v4Str = aristaMPLSPipeModeCLI + "\n" + v4Str
		}
		configs = append(configs, v4Str)
	}
	if v6Str := v6.String(); v6Str != "" {
		if isJ3 && len(configs) == 0 {
			v6Str = aristaMPLSPipeModeCLI + "\n" + v6Str
		}
		configs = append(configs, v6Str)
	}
	return configs
}

// MPLSStaticLSPConfig configures the interface mpls static lsp.
// TODO: Need to refactor this function by adding one more parameter ocMPLSStaticLSPParams
func MPLSStaticLSPConfig(t *testing.T, dut *ondatra.DUTDevice, ni *oc.NetworkInstance, ocPFParams OcPolicyForwardingParams) {
	if deviations.StaticMplsUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			for _, cliCfg := range aristaStaticLSPConfigs(dut.Model(), ocPFParams.DecapPolicy.DecapMPLSParams) {
				helpers.GnmiCLIConfig(t, dut, cliCfg)
			}
			if ocPFParams.DecapPolicy.StaticLSPNameMulticast != "" {
				mcastCLI := fmt.Sprintf("mpls static top-label %d %s pop payload-type ipv4 access-list bypass\n",
					ocPFParams.DecapPolicy.StaticLSPLabelMulticast, ocPFParams.DecapPolicy.StaticLSPNextHopMulticast)
				helpers.GnmiCLIConfig(t, dut, mcastCLI)
			}
		default:
			t.Logf("Unsupported vendor %s for native command support for deviation 'mpls static lsp'", dut.Vendor())
		}
	} else {
		mplsGlobalStaticLspAttributes(t, ni, ocPFParams)
	}
}

// RemoveMPLSStaticLSPConfig reverts MPLSStaticLSPConfig for the non-scale static LSPs.
func RemoveMPLSStaticLSPConfig(t *testing.T, dut *ondatra.DUTDevice, ocPFParams OcPolicyForwardingParams) {
	t.Helper()
	policy := ocPFParams.DecapPolicy
	if deviations.StaticMplsUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			helpers.GnmiCLIConfig(t, dut, negateCLILines(staticLSPArista, false))
			if policy.StaticLSPNameMulticast != "" {
				helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("no mpls static top-label %d %s pop payload-type ipv4 access-list bypass\n",
					policy.StaticLSPLabelMulticast, policy.StaticLSPNextHopMulticast))
			}
		default:
			t.Logf("Unsupported vendor %s for native command support for deviation 'mpls static lsp'", dut.Vendor())
		}
		return
	}
	lsps := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Lsps()
	for _, name := range []string{policy.StaticLSPNameIPv4, policy.StaticLSPNameIPv6, policy.StaticLSPNameMulticast} {
		if name != "" {
			gnmi.Delete(t, dut, lsps.StaticLsp(name).Config())
		}
	}
}

// RefreshStaticLSP removes and re-adds the static MPLS LSP mapping for a given LSP
// name, label, next hop and payload type. Used to validate that unrelated
// address-family decap traffic is unaffected by a config refresh of a single
// label's LSP mapping. Uses OC when supported, falling back to the same CLI
// used by MPLSStaticLSPConfig under the StaticMplsUnsupported deviation.
func RefreshStaticLSP(t *testing.T, dut *ondatra.DUTDevice, params DecapPolicyParams, payloadType string) {
	t.Helper()
	var (
		lspName, nextHop string
		label            uint32
	)
	switch payloadType {
	case IPv4:
		lspName = params.StaticLSPNameIPv4
		label = params.StaticLSPLabelIPv4
		nextHop = params.StaticLSPNextHopIPv4
	case IPv6:
		lspName = params.StaticLSPNameIPv6
		label = params.StaticLSPLabelIPv6
		nextHop = params.StaticLSPNextHopIPv6
	default:
		t.Fatalf("Unsupported payload type %q for RefreshStaticLSP", payloadType)
	}
	if deviations.StaticMplsUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			cmd := fmt.Sprintf("mpls static top-label %d %s pop payload-type %s access-list bypass", label, nextHop, payloadType)
			t.Logf("Removing static LSP for label %d", label)
			helpers.GnmiCLIConfig(t, dut, "no "+cmd)
			t.Logf("Re-adding static LSP for label %d", label)
			helpers.GnmiCLIConfig(t, dut, cmd)
		default:
			t.Logf("RefreshStaticLSP: no CLI mapping known for vendor %v, skipping", dut.Vendor())
		}
		return
	}
	lspPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Lsps().StaticLsp(lspName)
	t.Logf("Removing static LSP %q for label %d", lspName, label)
	gnmi.Delete(t, dut, lspPath.Config())
	t.Logf("Re-adding static LSP %q for label %d", lspName, label)
	staticLsp := &oc.NetworkInstance_Mpls_Lsps_StaticLsp{Name: ygot.String(lspName)}
	staticLsp.GetOrCreateEgress().SetIncomingLabel(oc.UnionUint32(label))
	staticLsp.GetOrCreateEgress().SetNextHop(nextHop)
	gnmi.Replace(t, dut, lspPath.Config(), staticLsp)
}

// MPLSSRConfigBasic holds all parameters needed to configure MPLS and SR on the DUT.
type MPLSSRConfigBasic struct {
	InstanceName   string
	SrgbName       string
	SrgbStartLabel uint32
	SrgbEndLabel   uint32
	SrgbID         string
}

// NewMPLSSRBasic configures MPLS on the DUT using OpenConfig.
func NewMPLSSRBasic(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, cfg MPLSSRConfigBasic) {
	if deviations.IsisSrgbSrlbUnsupported(dut) {
		cliConfig := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			cliConfig = fmt.Sprintf("mpls ip\nmpls label range isis-sr %v %v", cfg.SrgbStartLabel, cfg.SrgbEndLabel)
		default:
			t.Errorf("Deviation IsisSrgbSrlbUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		helpers.GnmiCLIConfig(t, dut, cliConfig)
	} else {
		t.Helper()
		d := &oc.Root{}
		netInstance := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))

		// Set Protocol Config
		mpls := netInstance.GetOrCreateMpls()
		mplsGlobal := mpls.GetOrCreateGlobal()

		rlb := mplsGlobal.GetOrCreateReservedLabelBlock(cfg.SrgbName)

		rlb.SetLowerBound(oc.UnionUint32(cfg.SrgbStartLabel))
		rlb.SetUpperBound(oc.UnionUint32(cfg.SrgbEndLabel))

		sr := netInstance.GetOrCreateSegmentRouting()
		srgbConfig := sr.GetOrCreateSrgb(cfg.SrgbName)
		srgbConfig.SetMplsLabelBlocks([]string{cfg.SrgbName})
		srgbConfig.SetLocalId(cfg.SrgbID)

		// === Add protocol subtree into the batch ===
		gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Mpls().Config(), mpls)
		gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).SegmentRouting().Config(), sr)
	}
}

// LabelRangeOCConfig configures MPLS label ranges on the DUT using OpenConfig.
func LabelRangeOCConfig(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	mplsObj := ni.GetOrCreateMpls().GetOrCreateGlobal()
	// Map of local-id → [lowerBound, upperBound]
	labelRanges := map[string][2]uint32{
		"bgp-sr":                  {16, 0},
		"dynamic":                 {16, 0},
		"isis-sr":                 {16, 0},
		"l2evpn":                  {16, 0},
		"l2evpn ethernet-segment": {16, 0},
		"ospf-sr":                 {16, 0},
		"srlb":                    {16, 0},
		"static":                  {16, 1048560},
	}
	t.Logf("Mpls Object %v, label range %v", mplsObj, labelRanges)
	for localID, bounds := range labelRanges {
		rlb := mplsObj.GetOrCreateReservedLabelBlock(localID)
		rlb.LocalId = ygot.String(localID)
		rlb.LowerBound = oc.UnionUint32(bounds[0])
		rlb.UpperBound = oc.UnionUint32(bounds[1])
	}
	gnmi.Update(t, dut, gnmi.OC().Config(), d)
}

// MplsStaticPseudowire configures pseudowire static mpls
type MplsStaticPseudowire struct {
	PseudowireName   string
	NexthopGroupName string
	LocalLabel       string
	RemoteLabel      string
	IntfName         string
	Subinterface     int
	PatchPanel       string
}

// aristaMplsStaticPseudowireCLI returns the Arista CLI that configures a static
// MPLS pseudowire and the patch panel connecting it to an attachment circuit.
func aristaMplsStaticPseudowireCLI(params MplsStaticPseudowire) string {
	if params.Subinterface != 0 {
		params.IntfName = fmt.Sprintf("%s.%v", params.IntfName, params.Subinterface)
	}
	if params.PatchPanel == "" {
		params.PatchPanel = "patch-1"
	}
	return fmt.Sprintf(`
mpls pseudowires
   static pseudowires
      pseudowire %s
         transport nexthop-group %s
         local label %s
         neighbor label %s
         control-word
patch panel
   patch %s
      connector interface %s
      connector pseudowire mpls static %s
`,
		params.PseudowireName, params.NexthopGroupName, params.LocalLabel, params.RemoteLabel, params.PatchPanel, params.IntfName, params.PseudowireName)
}

func ConfigureMplsStaticPseudowire(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, params MplsStaticPseudowire) {
	if deviations.MplsStaticPseudowireOcUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.ARISTA:
			helpers.GnmiCLIConfig(t, dut, aristaMplsStaticPseudowireCLI(params))
		default:
			t.Errorf("Deviation MplsStaticPseudowireOcUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	} else {
		d := &oc.Root{}
		fptest.ConfigureDefaultNetworkInstance(t, dut)
		connectionCfg := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).GetOrCreateConnectionPoint("1")
		endpointCfg := connectionCfg.GetOrCreateEndpoint("endpoint-1")
		localCfg := endpointCfg.GetOrCreateLocal()
		localCfg.SetInterface(params.IntfName)
		localCfg.SetSubinterface(uint32(params.Subinterface))

		remoteCfg := endpointCfg.GetOrCreateRemote()
		remoteCfg.SetVirtualCircuitIdentifier(1001)

		gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).ConnectionPoint("1").Config(), connectionCfg)
	}
}

func RemoveMplsStaticPseudowire(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice) {
	if deviations.MplsStaticPseudowireOcUnsupported(dut) {
		cli := ""
		switch dut.Vendor() {
		case ondatra.ARISTA:
			cli = "no patch panel"
			helpers.GnmiCLIConfig(t, dut, cli)
		default:
			t.Errorf("Deviation MplsStaticPseudowireOcUnsupported is not handled for the dut: %v", dut.Vendor())
		}
		return
	} else {
		gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).ConnectionPoint("1").Config())
	}
}

// VlanClientEncapsulationParams configures vlan encapsulation params
type VlanClientEncapsulationParams struct {
	IntfName         string
	Subinterfaces    int
	RemoveVlanConfig bool
}

// aristaVlanClientEncapsulationCLI returns the Arista CLI that adds or removes
// the client dot1q VLAN encapsulation on a subinterface.
func aristaVlanClientEncapsulationCLI(params VlanClientEncapsulationParams) string {
	if params.RemoveVlanConfig {
		return fmt.Sprintf(`
interface %v.%v
   no encapsulation vlan
`, params.IntfName, params.Subinterfaces)
	}
	return fmt.Sprintf(`
interface %v.%v
   encapsulation vlan
      client dot1q %v network client
`, params.IntfName, params.Subinterfaces, params.Subinterfaces)
}

func VlanClientEncapsulation(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, params VlanClientEncapsulationParams) {
	if deviations.VlanClientEncapsulationOcUnsupported(dut) {
		helpers.GnmiCLIConfig(t, dut, aristaVlanClientEncapsulationCLI(params))
	} else {
		// OC is not available
	}
}
