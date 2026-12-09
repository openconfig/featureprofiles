// Copyright 2023 Nokia, Google LLC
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
//
// This code is a Contribution to OpenConfig Feature Profiles project ("Work")
// made under the Google Software Grant and Corporate Contributor License
// Agreement ("CLA") and governed by the Apache License 2.0. No other rights
// or licenses in or to any of Nokia's intellectual property are granted for
// any other purpose. This code is provided on an "as is" basis without
// any warranties of any kind.
//
// SPDX-License-Identifier: Apache-2.0

package static_route_bgp_redistribution_test

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/netinstbgp"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	ipv4PrefixLen                  = 30
	ipv6PrefixLen                  = 126
	subInterfaceIndex              = 0
	mtu                            = 1500
	peerGroupName                  = "PEER-GROUP"
	dutAsn                         = 64512
	atePeer1Asn                    = 64511
	atePeer2Asn                    = 64512
	acceptRoute                    = true
	metricPropagate                = true
	policyResultNext               = true
	isV4                           = true
	shouldBePresent                = true
	replace                        = true
	redistributeStaticPolicyNameV4 = "route-policy-v4"
	redistributeStaticPolicyNameV6 = "route-policy-v6"
	policyStatementNameV4          = "statement-v4"
	policyStatementNameV6          = "statement-v6"
	trafficDuration                = 30 * time.Second
	tolerancePct                   = 2
	medZero                        = 0
	medNonZero                     = 1000
	medIPv4                        = 104
	medIPv6                        = 106
	localPreference                = 100
)

var (
	dutPort1 = &attrs.Attributes{
		Name:    "dutPort1",
		MAC:     "00:12:01:01:01:01",
		IPv4:    "192.168.1.1",
		IPv6:    "2001:db8::1",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	dutPort2 = &attrs.Attributes{
		Name:    "dutPort2",
		MAC:     "00:12:02:01:01:01",
		IPv4:    "192.168.1.5",
		IPv6:    "2001:db8::5",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	dutPort3 = &attrs.Attributes{
		Name:    "dutPort3",
		MAC:     "00:12:03:01:01:01",
		IPv4:    "192.168.1.9",
		IPv6:    "2001:db8::9",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	atePort1 = &attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.168.1.2",
		IPv6:    "2001:db8::2",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	atePort2 = &attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:00:02:01:01:01",
		IPv4:    "192.168.1.6",
		IPv6:    "2001:db8::6",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	atePort3 = &attrs.Attributes{
		Name:    "atePort3",
		MAC:     "02:00:03:01:01:01",
		IPv4:    "192.168.1.10",
		IPv6:    "2001:db8::a",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
		MTU:     mtu,
	}

	dutPorts = map[string]*attrs.Attributes{
		"port1": dutPort1,
		"port2": dutPort2,
		"port3": dutPort3,
	}

	atePorts = map[string]*attrs.Attributes{
		"port1": atePort1,
		"port2": atePort2,
		"port3": atePort3,
	}
)

func configureDUTPort(t *testing.T, dut *ondatra.DUTDevice, port *ondatra.Port, portAttrs *attrs.Attributes) {
	t.Helper()

	gnmi.Replace(
		t,
		dut,
		gnmi.OC().Interface(port.Name()).Config(),
		portAttrs.NewOCInterface(port.Name(), dut),
	)

	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, port)
	}

	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, port.Name(), deviations.DefaultNetworkInstance(dut), subInterfaceIndex)
	}
}

func configureDUTStatic(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()

	staticPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))

	dutOcRoot := &oc.Root{}
	networkInstance := dutOcRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	networkInstanceProtocolStatic := networkInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	networkInstanceProtocolStatic.SetEnabled(true)

	ipv4StaticRoute := networkInstanceProtocolStatic.GetOrCreateStatic("192.168.10.0/24")
	// TODO - we dont support, guessing table connection related?
	ipv4StaticRoute.SetSetTag(oc.UnionString("40"))

	ipv4StaticRouteNextHop := ipv4StaticRoute.GetOrCreateNextHop("0")
	if deviations.SetMetricAsPreference(dut) {
		ipv4StaticRouteNextHop.Preference = ygot.Uint32(medIPv4)
	} else {
		ipv4StaticRouteNextHop.Metric = ygot.Uint32(medIPv4)
	}
	ipv4StaticRouteNextHop.SetNextHop(oc.UnionString(atePort2.IPv4))

	ipv6StaticRoute := networkInstanceProtocolStatic.GetOrCreateStatic("2024:db8:128:128::/64")
	ipv6StaticRoute.SetSetTag(oc.UnionString("60"))

	ipv6StaticRouteNextHop := ipv6StaticRoute.GetOrCreateNextHop("0")
	if deviations.SetMetricAsPreference(dut) {
		ipv6StaticRouteNextHop.Preference = ygot.Uint32(medIPv6)
	} else {
		ipv6StaticRouteNextHop.Metric = ygot.Uint32(medIPv6)
	}
	ipv6StaticRouteNextHop.SetNextHop(oc.UnionString(atePort2.IPv6))

	gnmi.Update(t, dut, staticPath.Config(), networkInstanceProtocolStatic)
}

func configureDUTBGP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	dutOcRoot := &oc.Root{}

	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	if deviations.DefaultBgpInstanceName(dut) != "" {
		bgpPath = gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut))
	}

	// permit all policy
	rp := dutOcRoot.GetOrCreateRoutingPolicy()
	pdef := rp.GetOrCreatePolicyDefinition("permit-all")
	stmt, err := pdef.AppendNewStatement("accept")
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}
	stmt.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
	gnmi.Update(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)

	// setup BGP
	networkInstance := dutOcRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	networkInstanceProtocolBgp := networkInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	networkInstanceProtocolBgp.SetEnabled(true)

	if deviations.DefaultBgpInstanceName(dut) != "" {
		networkInstanceProtocolBgp = networkInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut))
		networkInstanceProtocolBgp.SetEnabled(true)
	}
	bgp := networkInstanceProtocolBgp.GetOrCreateBgp()

	bgpGlobal := bgp.GetOrCreateGlobal()
	bgpGlobal.RouterId = ygot.String(dutPort1.IPv4)
	bgpGlobal.As = ygot.Uint32(dutAsn)

	bgpGlobalIPv4AF := bgpGlobal.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	bgpGlobalIPv4AF.SetEnabled(true)

	bgpGlobalIPv6AF := bgpGlobal.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	bgpGlobalIPv6AF.SetEnabled(true)

	bgpPeerGroup := bgp.GetOrCreatePeerGroup(peerGroupName)
	bgpPeerGroup.SetPeerAs(dutAsn)

	if deviations.SkipBgpSendCommunityType(dut) {
		if !deviations.SkipBgpPeerGroupSendCommunityType(dut) {
			bgpPeerGroup.SetSendCommunityType([]oc.E_Bgp_CommunityType{oc.Bgp_CommunityType_STANDARD})
		}
	} else {
		bgpPeerGroup.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).
			SetSendCommunityType([]oc.E_Bgp_CommunityType{oc.Bgp_CommunityType_STANDARD})
		bgpPeerGroup.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).
			SetSendCommunityType([]oc.E_Bgp_CommunityType{oc.Bgp_CommunityType_STANDARD})
	}

	// dutPort1 -> atePort1 peer (ebgp session)
	ateEBGPNeighborOne := bgp.GetOrCreateNeighbor(atePort1.IPv4)
	ateEBGPNeighborOne.PeerGroup = ygot.String(peerGroupName)
	ateEBGPNeighborOne.PeerAs = ygot.Uint32(atePeer1Asn)
	ateEBGPNeighborOne.Enabled = ygot.Bool(true)

	ateEBGPNeighborIPv4AF := ateEBGPNeighborOne.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	ateEBGPNeighborIPv4AF.SetEnabled(true)
	ateEBGPNeighborIPv4AFPolicy := ateEBGPNeighborIPv4AF.GetOrCreateApplyPolicy()
	ateEBGPNeighborIPv4AFPolicy.SetImportPolicy([]string{"permit-all"})
	ateEBGPNeighborIPv4AFPolicy.SetExportPolicy([]string{"permit-all"})

	ateEBGPNeighborTwo := bgp.GetOrCreateNeighbor(atePort1.IPv6)
	ateEBGPNeighborTwo.PeerGroup = ygot.String(peerGroupName)
	ateEBGPNeighborTwo.PeerAs = ygot.Uint32(atePeer1Asn)
	ateEBGPNeighborTwo.Enabled = ygot.Bool(true)

	ateEBGPNeighborIPv6AF := ateEBGPNeighborTwo.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	ateEBGPNeighborIPv6AF.SetEnabled(true)
	ateEBGPNeighborIPv6AFPolicy := ateEBGPNeighborIPv6AF.GetOrCreateApplyPolicy()
	ateEBGPNeighborIPv6AFPolicy.SetImportPolicy([]string{"permit-all"})
	ateEBGPNeighborIPv6AFPolicy.SetExportPolicy([]string{"permit-all"})

	// dutPort3 -> atePort3 peer (ibgp session)
	ateIBGPNeighborThree := bgp.GetOrCreateNeighbor(atePort3.IPv4)
	ateIBGPNeighborThree.PeerGroup = ygot.String(peerGroupName)
	ateIBGPNeighborThree.PeerAs = ygot.Uint32(atePeer2Asn)
	ateIBGPNeighborThree.Enabled = ygot.Bool(true)

	ateIBGPNeighborThreeIPv4AF := ateIBGPNeighborThree.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	ateIBGPNeighborThreeIPv4AF.SetEnabled(true)
	ateIBGPNeighborThreeIPv4AFPolicy := ateIBGPNeighborThreeIPv4AF.GetOrCreateApplyPolicy()
	ateIBGPNeighborThreeIPv4AFPolicy.SetImportPolicy([]string{"permit-all"})
	ateIBGPNeighborThreeIPv4AFPolicy.SetExportPolicy([]string{"permit-all"})

	populateBaselineAP3V6Neighbor(bgp)

	gnmi.Replace(t, dut, bgpPath.Config(), networkInstanceProtocolBgp)

	if deviations.BgpRibStreamingConfigRequired(dut) {
		cfgplugins.DeviationBgpRibStreamingConfigRequired(t, dut)
	}
}

func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	for portName, portAttrs := range dutPorts {
		port := dut.Port(t, portName)
		configureDUTPort(t, dut, port, portAttrs)
	}
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	configureDUTStatic(t, dut)
	configureDUTBGP(t, dut)
}

func awaitBGPEstablished(t *testing.T, dut *ondatra.DUTDevice, neighbors []string) {
	for _, neighbor := range neighbors {
		if deviations.DefaultBgpInstanceName(dut) == "" {
			gnmi.Await(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
				Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").
				Bgp().
				Neighbor(neighbor).
				SessionState().State(), time.Second*240, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
		} else {
			gnmi.Await(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
				Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).
				Bgp().
				Neighbor(neighbor).
				SessionState().State(), time.Second*240, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
		}
	}
}

func sortDevicesByName(devices []gosnappi.Device) {
	sort.Slice(devices, func(i, j int) bool {
		return devices[i].Name() < devices[j].Name()
	})
}

func configureOTG(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()

	otgConfig := gosnappi.NewConfig()

	for portName, portAttrs := range atePorts {
		port := ate.Port(t, portName)
		portAttrs.AddToOTG(otgConfig, port, dutPorts[portName])
	}

	devices := otgConfig.Devices().Items()
	sortDevicesByName(devices)

	// eBGP v4 session on Port1.
	bgp := devices[0].Bgp().SetRouterId(atePort1.IPv4)
	iDut1Ipv4 := devices[0].Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	iDut1Bgp := bgp.SetRouterId(iDut1Ipv4.Address())
	iDut1Bgp4Peer := iDut1Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1Ipv4.Name()).Peers().Add().SetName(atePort1.Name + ".BGP4.peer")
	iDut1Bgp4Peer.SetPeerAddress(iDut1Ipv4.Gateway()).SetAsNumber(atePeer1Asn).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)
	iDut1Bgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true)
	// eBGP v6 session on Port1.
	iDut1Ipv6 := devices[0].Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	iDut1Bgp6Peer := iDut1Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut1Ipv6.Name()).Peers().Add().SetName(atePort1.Name + ".BGP6.peer")
	iDut1Bgp6Peer.SetPeerAddress(iDut1Ipv6.Gateway()).SetAsNumber(atePeer1Asn).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)
	iDut1Bgp6Peer.LearnedInformationFilter().SetUnicastIpv6Prefix(true)

	// iBGP v4 session on Port3.
	bgp = devices[2].Bgp().SetRouterId(atePort3.IPv4)
	iDut3Ipv4 := devices[2].Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	iDut3Bgp := bgp.SetRouterId(iDut3Ipv4.Address())
	iDut3Bgp4Peer := iDut3Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut3Ipv4.Name()).Peers().Add().SetName(atePort3.Name + ".BGP4.peer")
	iDut3Bgp4Peer.SetPeerAddress(iDut3Ipv4.Gateway()).SetAsNumber(atePeer2Asn).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	iDut3Bgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true)
	// iBGP v6 session on Port3.
	iDut3Ipv6 := devices[2].Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	iDut3Bgp6Peer := iDut3Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut3Ipv6.Name()).Peers().Add().SetName(atePort3.Name + ".BGP6.peer")
	iDut3Bgp6Peer.SetPeerAddress(iDut3Ipv6.Gateway()).SetAsNumber(atePeer2Asn).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
	iDut3Bgp6Peer.LearnedInformationFilter().SetUnicastIpv6Prefix(true)

	return otgConfig
}

// Configure OTG traffic-flow
func configureTrafficFlow(t *testing.T, otgConfig gosnappi.Config, isV4 bool, name, flowSrcEndPoint, flowDstEndPoint, srcMac, srcIP, dstIP string) gosnappi.Config {
	t.Helper()

	// ATE Traffic Configuration.
	t.Logf("TestBGP:start ate Traffic config: %v", name)

	otgConfig.Flows().Clear()

	flow := otgConfig.Flows().Add().SetName(name)
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().
		SetTxNames([]string{flowSrcEndPoint}).
		SetRxNames([]string{flowDstEndPoint})
	flow.Size().SetFixed(1500)
	flow.Duration().FixedPackets().SetPackets(1000)
	e := flow.Packet().Add().Ethernet()
	e.Src().SetValue(srcMac)
	if isV4 {
		v4 := flow.Packet().Add().Ipv4()
		v4.Src().SetValue(srcIP)
		v4.Dst().SetValue(dstIP)
	} else {
		v6 := flow.Packet().Add().Ipv6()
		v6.Src().SetValue(srcIP)
		v6.Dst().SetValue(dstIP)
	}

	return otgConfig
}

// Sending traffic over configured flow for fixed duration
func sendTraffic(t *testing.T, otg *otg.OTG) {
	t.Logf("Starting traffic")
	otg.StartTraffic(t)
	time.Sleep(trafficDuration)
	t.Logf("Stop traffic")
	otg.StopTraffic(t)
}

// Validate traffic flow
func verifyTraffic(t *testing.T, ate *ondatra.ATEDevice, conf gosnappi.Config) {
	otg := ate.OTG()
	defer otgutils.LogFlowMetrics(t, otg, conf)
	for _, flow := range conf.Flows().Items() {
		otgutils.ExpectedTrafficLoss(t, otg, flow.Name(), 0, float64(tolerancePct)+0.99)
	}
}

// Configure table-connection with source as static-route and destination as bgp
func configureTableConnection(t *testing.T, dut *ondatra.DUTDevice, isV4, mPropagation bool, importPolicy string, defaultImport oc.E_RoutingPolicy_DefaultPolicyType) {
	t.Helper()

	niPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut))
	dutOcRoot := &oc.Root{}
	networkInstance := dutOcRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	addressFamily := oc.Types_ADDRESS_FAMILY_IPV4
	if !isV4 {
		addressFamily = oc.Types_ADDRESS_FAMILY_IPV6
	}

	if importPolicy == "" {
		if deviations.DefaultNoIgpMetricPropagation(dut) {
			importPolicy = redistributeStaticPolicyNameV4
			if !isV4 {
				importPolicy = redistributeStaticPolicyNameV6
			}
		}
	}

	batchSet := &gnmi.SetBatch{}
	tc := networkInstance.GetOrCreateTableConnection(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		addressFamily,
	)

	if importPolicy != "" {
		tc.SetImportPolicy([]string{importPolicy})
	}
	if !deviations.SkipSettingDisableMetricPropagation(dut) {
		tc.SetDisableMetricPropagation(!mPropagation)
	}

	if deviations.EnableTableConnections(dut) {
		fptest.ConfigEnableTbNative(t, dut)
		gnmi.BatchUpdate(batchSet, niPath.TableConnection(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, addressFamily).Config(), tc)
	} else {
		gnmi.BatchReplace(batchSet, niPath.TableConnection(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, addressFamily).Config(), tc)
	}

	if deviations.SamePolicyAttachedToAllAfis(dut) {
		if addressFamily == oc.Types_ADDRESS_FAMILY_IPV4 {
			addressFamily = oc.Types_ADDRESS_FAMILY_IPV6
		} else {
			addressFamily = oc.Types_ADDRESS_FAMILY_IPV4
		}

		tc1 := networkInstance.GetOrCreateTableConnection(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			addressFamily,
		)

		if importPolicy != "" {
			tc1.SetImportPolicy([]string{importPolicy})
		}
		if !deviations.SkipSettingDisableMetricPropagation(dut) {
			tc1.SetDisableMetricPropagation(!mPropagation)
		}
		gnmi.BatchReplace(batchSet, niPath.TableConnection(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, addressFamily).Config(), tc1)
	}

	batchSet.Set(t, dut)
	if deviations.TcMetricPropagationUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			med := medZero
			if mPropagation {
				if isV4 {
					med = medIPv4
				} else if !isV4 {
					med = medIPv6
				}
			}
			cfgplugins.DeviationCiscoTableConnectionsStatictoBGPMetricPropagation(t, dut, isV4, med, importPolicy)
		}
	}

	if mPropagation {
		if deviations.DefaultNoIgpMetricPropagation(dut) {
			switch dut.Vendor() {
			case ondatra.ARISTA:
				policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(importPolicy)
				policyDef := dutOcRoot.GetOrCreateRoutingPolicy().GetOrCreatePolicyDefinition(importPolicy)

				oldPolicyDef := gnmi.Get[*oc.RoutingPolicy_PolicyDefinition](t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(importPolicy).Config())
				statementMap := oldPolicyDef.GetOrCreateStatementMap()

				// Inject the "propagate-metric" and copy over all other statement config
				// which is the only way to insert an object in an user ordered list
				// keyed by name.
				hasPropagateStatement := false
				propagateName := "propagate-metric"
				for i, statement := range statementMap.Values() {
					// If we have "propagate-metric" we can skip this whole step
					// because otherwise this would get the "set-med" leaf with
					// the augmented value and the ygot model will drop it since
					// it doesn't understand "METRIC".
					if i == 0 && *statement.Name == propagateName {
						hasPropagateStatement = true
						break
					} else {
						_, err := policyDef.AppendNewStatement(propagateName)
						if err != nil {
							t.Fatalf("failed creating new policy statement, err: %s", err)
						}
					}
					t.Logf("STATEMENT: %v", *statement.Name)
					err := policyDef.AppendStatement(statement)
					if err != nil {
						t.Fatalf("failed creating append policy statement, err: %s", err)
					}
				}

				if !hasPropagateStatement {
					// Only replace if it doesn't have the "propagate-metric" statement
					gnmi.Replace(t, dut, policyPath.Config(), policyDef)

					// Inject the METRIC deviated enum value into "set-med" leaf
					// and SET into "set-med-action" leaf
					gpbSetRequest := &gpb.SetRequest{
						Update: []*gpb.Update{{
							Path: &gpb.Path{
								Elem: []*gpb.PathElem{
									{Name: "routing-policy"},
									{Name: "policy-definitions"},
									{Name: "policy-definition", Key: map[string]string{"name": importPolicy}},
									{Name: "statements"},
									{Name: "statement", Key: map[string]string{"name": propagateName}},
									{Name: "actions"},
									{Name: "bgp-actions"},
									{Name: "config"},
									{Name: "set-med"},
								},
							},
							Val: &gpb.TypedValue{
								Value: &gpb.TypedValue_StringVal{
									StringVal: "METRIC",
								},
							},
						}, {
							Path: &gpb.Path{
								Elem: []*gpb.PathElem{
									{Name: "routing-policy"},
									{Name: "policy-definitions"},
									{Name: "policy-definition", Key: map[string]string{"name": importPolicy}},
									{Name: "statements"},
									{Name: "statement", Key: map[string]string{"name": propagateName}},
									{Name: "actions"},
									{Name: "bgp-actions"},
									{Name: "config"},
									{Name: "set-med-action"},
								},
							},
							Val: &gpb.TypedValue{
								Value: &gpb.TypedValue_StringVal{
									StringVal: "SET",
								},
							},
						}},
					}
					gnmiClient := dut.RawAPIs().GNMI(t)
					if _, err := gnmiClient.Set(context.Background(), gpbSetRequest); err != nil {
						t.Fatalf("Unexpected error set-med: %v", err)
					}
				}
			}
		}
	}
}

func clearTableConnectionImportPolicy(t *testing.T, dut *ondatra.DUTDevice, addressFamily oc.E_Types_ADDRESS_FAMILY) {
	t.Helper()

	tableConnPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).TableConnection(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		addressFamily,
	)
	if deviations.EnableTableConnections(dut) {
		gnmi.Delete(t, dut, tableConnPath.ImportPolicy().Config())
		return
	}
	tableConn, present := gnmi.Lookup(t, dut, tableConnPath.Config()).Val()
	if !present || tableConn == nil {
		t.Logf("Table connection for address family %v is not configured; no import policy to clear", addressFamily)
		return
	}
	tableConn.ImportPolicy = nil
	gnmi.Replace(t, dut, tableConnPath.Config(), tableConn)
}

// Validate configurations for table-connections and routing-policy
func validateRedistributeStatic(t *testing.T, dut *ondatra.DUTDevice, acceptRoute, isV4, mPropagation bool) {

	af := oc.Types_ADDRESS_FAMILY_IPV4
	if !isV4 {
		af = oc.Types_ADDRESS_FAMILY_IPV6
	}

	if deviations.TcSubscriptionUnsupported(dut) {
		// wait for routes to propagate to otg
		time.Sleep(20 * time.Second)
		return
	}

	tcState := gnmi.Get(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).TableConnection(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		af).State())

	if tcState.GetSrcProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC {
		t.Fatal("source protocol not static for table connection but should be")
	}

	if tcState.GetDstProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP {
		t.Fatal("destination protocol not bgp for table connection but should be")
	}

	if tcState.GetAddressFamily() != af {
		t.Fatal("address family not as expected or table connection but should be")
	}

	if !deviations.SkipSettingDisableMetricPropagation(dut) {
		if mPropagation {
			if tcState.GetDisableMetricPropagation() {
				t.Fatal("Metric propagation disabled for table connection, expected enabled")
			}
		} else {
			if !tcState.GetDisableMetricPropagation() {
				t.Fatal("Metric propagation is enabled for table connection, expected disabled")
			}
		}
	}

	if !deviations.SkipSettingDisableMetricPropagation(dut) {
		if mPropagation {
			if tcState.GetDisableMetricPropagation() {
				t.Fatal("Metric propagation disabled for table connection, expected enabled")
			}
		} else {
			if !tcState.GetDisableMetricPropagation() {
				t.Fatal("Metric propagation is enabled for table connection, expected disabled")
			}
		}
	}
}

// Validate prefix-set routing-policy configurations
func validatePrefixSetRoutingPolicy(t *testing.T, dut *ondatra.DUTDevice, isV4 bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4
	prefixSetName := "prefix-set-v4"
	prefixSetMode := oc.PrefixSet_Mode_IPV4
	prefixAddress := "192.168.10.0/24"
	prefixMaskLen := "exact"
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
		prefixSetName = "prefix-set-v6"
		prefixSetMode = oc.PrefixSet_Mode_IPV6
		prefixAddress = "2024:db8:128:128::/64"
	}

	var foundPDef oc.RoutingPolicy_PolicyDefinition
	policyDef := gnmi.GetAll(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinitionAny().State())
	for _, pDef := range policyDef {
		if pDef.GetName() == redistributeStaticPolicyName {
			foundPDef = *pDef
		}
	}

	if foundPDef.GetName() != redistributeStaticPolicyName {
		t.Fatal("Expected import policy is not configured")
	}

	if foundPDef.GetStatement(policyStatementName).GetActions().GetPolicyResult() != oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE {
		t.Fatalf("Routing-policy result unexpectd for statement %v. It is not set to ACCEPT_ROUTE.", policyStatementName)
	}

	if foundPDef.GetStatement(policyStatementName).GetConditions().GetMatchPrefixSet().GetPrefixSet() != prefixSetName {
		t.Fatal("Routing-policy not associated with expected prefix-set")
	}

	if foundPDef.GetStatement(policyStatementName).GetConditions().GetMatchPrefixSet().GetMatchSetOptions() != oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY {
		t.Fatal("Routing-policy prefix-set match-set-option not set to ANY")
	}

	var foundPSet oc.RoutingPolicy_DefinedSets_PrefixSet
	prefixSet := gnmi.GetAll(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSetAny().State())
	for _, pSet := range prefixSet {
		if pSet.GetName() == prefixSetName {
			foundPSet = *pSet
		}
	}

	if foundPSet.GetName() != prefixSetName {
		t.Fatal("Expected prefix-set is not configured")
	}

	if !deviations.SkipPrefixSetMode(dut) {
		if foundPSet.GetMode() != prefixSetMode {
			t.Fatal("Expected prefix-set mode is not configured")
		}
	}

	if foundPSet.GetPrefix(prefixAddress, prefixMaskLen).GetIpPrefix() != prefixAddress {
		t.Fatal("Expected prefix not configured in prefix-set")
	}
}

// 1.27.3 setup function
func redistributeIPv4Static(t *testing.T, dut *ondatra.DUTDevice) {
	configureTableConnection(t, dut, isV4, !metricPropagate, "", oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.3 validation function
func validateRedistributeIPv4Static(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, isV4, !metricPropagate)
	if deviations.SkipSettingDisableMetricPropagation(dut) {
		validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medIPv4, shouldBePresent)
	} else {
		validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medZero, shouldBePresent)
	}
}

// 1.27.4 setup function
func redistributeIPv4StaticWithMetricPropagation(t *testing.T, dut *ondatra.DUTDevice) {
	configureTableConnection(t, dut, isV4, metricPropagate, "", oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.4 validation function
func validateRedistributeIPv4StaticWithMetricPropagation(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, isV4, metricPropagate)
	validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medIPv4, shouldBePresent)
}

// 1.27.14 setup function
func redistributeIPv6Static(t *testing.T, dut *ondatra.DUTDevice) {
	configureTableConnection(t, dut, !isV4, !metricPropagate, "", oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.14 validation function
func validateRedistributeIPv6Static(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, !isV4, !metricPropagate)
	if deviations.SkipSettingDisableMetricPropagation(dut) {
		validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medIPv6, shouldBePresent)
	} else {
		validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medZero, shouldBePresent)
	}
}

// 1.27.15 setup function
func redistributeIPv6StaticWithMetricPropagation(t *testing.T, dut *ondatra.DUTDevice) {
	configureTableConnection(t, dut, !isV4, metricPropagate, "", oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.15 validation function
func validateRedistributeIPv6StaticWithMetricPropagation(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, !isV4, metricPropagate)
	validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medIPv6, shouldBePresent)
}

// 1.27.1 setup function
func redistributeIPv4StaticDefaultRejectPolicy(t *testing.T, dut *ondatra.DUTDevice) {
	defaultRejectPolicyName := ""
	if deviations.TcDefaultImportPolicyUnsupported(dut) {
		configureRejectRedistributionPolicy(t, dut, isV4)
		defaultRejectPolicyName = redistributeStaticPolicyNameV4
	}
	configureTableConnection(t, dut, isV4, !metricPropagate, defaultRejectPolicyName, oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
}

// 1.27.12 setup function
func redistributeIPv6StaticDefaultRejectPolicy(t *testing.T, dut *ondatra.DUTDevice) {
	defaultRejectPolicyName := ""
	if deviations.TcDefaultImportPolicyUnsupported(dut) {
		configureRejectRedistributionPolicy(t, dut, !isV4)
		defaultRejectPolicyName = redistributeStaticPolicyNameV6
	}
	configureTableConnection(t, dut, !isV4, !metricPropagate, defaultRejectPolicyName, oc.RoutingPolicy_DefaultPolicyType_REJECT_ROUTE)
}

// 1.27.1 validation function
func validateRedistributeIPv4DefaultRejectPolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, !acceptRoute, isV4, !metricPropagate)
	validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medZero, !shouldBePresent)
}

// 1.27.12 validation function
func validateRedistributeIPv6DefaultRejectPolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, !acceptRoute, !isV4, !metricPropagate)
	validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medZero, !shouldBePresent)
}

// 1.27.2 setup function
func redistributeIPv4PrefixRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyNameV4)

	otgConfig := configureOTG(t, ate)
	otgConfig = configureTrafficFlow(t, otgConfig, isV4, "StaticRoutesV4Flow", atePort1.Name+".IPv4", atePort2.Name+".IPv4", atePort1.MAC, atePort1.IPv4, "192.168.10.0")
	ate.OTG().PushConfig(t, otgConfig)
	ate.OTG().StartProtocols(t)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()

	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyNameV4)

	v4PrefixSet := redistributePolicy.GetOrCreateDefinedSets().GetOrCreatePrefixSet("prefix-set-v4")
	v4PrefixSet.GetOrCreatePrefix("192.168.10.0/24", "exact")
	if !deviations.SkipPrefixSetMode(dut) {
		v4PrefixSet.SetMode(oc.PrefixSet_Mode_IPV4)
	}

	v4PrefixSet.GetOrCreatePrefix("192.168.20.0/24", "exact")
	if !deviations.SkipPrefixSetMode(dut) {
		v4PrefixSet.SetMode(oc.PrefixSet_Mode_IPV4)
	}

	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet("prefix-set-v4").Config(), v4PrefixSet)

	ipv4PrefixPolicyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementNameV4)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	ipv4PrefixPolicyStatementAction := ipv4PrefixPolicyStatement.GetOrCreateActions()
	ipv4PrefixPolicyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	ipv4PrefixPolicyStatementConditionsPrefixes := ipv4PrefixPolicyStatement.GetOrCreateConditions().GetOrCreateMatchPrefixSet()
	ipv4PrefixPolicyStatementConditionsPrefixes.SetPrefixSet("prefix-set-v4")
	ipv4PrefixPolicyStatementConditionsPrefixes.SetMatchSetOptions(oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY)

	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)
	if deviations.TcAttributePropagationUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			cfgplugins.DeviationCiscoRoutingPolicyBGPActionSetMed(t, dut, redistributeStaticPolicyNameV4, "statement-v4", "prefix-set-v4", medIPv4, "igp")
		}
	}
	configureTableConnection(t, dut, isV4, metricPropagate, redistributeStaticPolicyNameV4, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)

	sendTraffic(t, ate.OTG())
	verifyTraffic(t, ate, otgConfig)
}

// 1.27.2 validation function
func validateRedistributeIPv4PrefixRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, isV4, metricPropagate)
	validatePrefixSetRoutingPolicy(t, dut, isV4)
	validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medIPv4, shouldBePresent)
}

// 1.27.5 and 1.27.16 setup function
func redistributeStaticRoutePolicyWithASN(t *testing.T, dut *ondatra.DUTDevice, isV4 bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4

	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()

	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)
	policyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	policyStatementAction := policyStatement.GetOrCreateActions()
	policyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetAsPathPrepend().Asn = ygot.Uint32(64512)

	// Repeat-n configuration is required for both v6 or v4 policies. validatePrefixASN for v6 policy is
	// expecting AS number has to be prepended once along with local as number.
	// Hence repeat-n is set to 1 here.

	// Below is the description from openconfig model for repeat-n leaf:
	//     Number of times to prepend the value specified in the asn leaf to the AS path.
	//     If no value is specified by the asn leaf, the local AS number of the system is used.
	//     The value should be between 1 and the maximum supported by the implementation.

	policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetAsPathPrepend().SetRepeatN(1)

	if isV4 {
		policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetAsPathPrepend().Asn = ygot.Uint32(65499)
		policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetAsPathPrepend().SetRepeatN(3)
	}

	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)
	configureTableConnection(t, dut, isV4, metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.6 and 1.27.17 setup function
func redistributeStaticRoutePolicyWithMED(t *testing.T, dut *ondatra.DUTDevice, isV4 bool, medValue uint32) {
	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4

	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()

	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)
	policyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	policyStatementAction := policyStatement.GetOrCreateActions()
	policyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	policyStatement.GetOrCreateActions().GetOrCreateBgpActions().SetSetMed(oc.UnionUint32(medValue))
	if !deviations.BGPSetMedActionUnsupported(dut) {
		policyStatement.GetOrCreateActions().GetOrCreateBgpActions().SetSetMedAction(oc.BgpPolicy_BgpSetMedAction_SET)
	}
	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)

	configureTableConnection(t, dut, isV4, metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
	if deviations.TcMetricPropagationUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			cfgplugins.DeviationCiscoTableConnectionsStatictoBGPMetricPropagation(t, dut, isV4, int(medValue), redistributeStaticPolicyName)
		}
	}
}

// 1.27.7 and 1.27.18 setup function
func redistributeStaticRoutePolicyWithLocalPreference(t *testing.T, dut *ondatra.DUTDevice, isV4 bool, localPreferenceValue uint32) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4

	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()

	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)
	policyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	policyStatementAction := policyStatement.GetOrCreateActions()
	policyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	policyStatement.GetOrCreateActions().GetOrCreateBgpActions().SetLocalPref = ygot.Uint32(localPreferenceValue)

	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)
	configureTableConnection(t, dut, isV4, metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.8 and 1.27.19 setup function
func redistributeStaticRoutePolicyWithCommunitySet(t *testing.T, dut *ondatra.DUTDevice, isV4 bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4
	communitySetName := "community-set-v4"

	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
		communitySetName = "community-set-v6"
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)
	communityPath := gnmi.OC().RoutingPolicy().DefinedSets().BgpDefinedSets().CommunitySet(communitySetName)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()
	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)

	communitySet := dutOcRoot.GetOrCreateRoutingPolicy()
	communitySetPolicyDefinition := communitySet.GetOrCreateDefinedSets().GetOrCreateBgpDefinedSets().GetOrCreateCommunitySet(communitySetName)
	communitySetPolicyDefinition.SetCommunityMember([]oc.RoutingPolicy_DefinedSets_BgpDefinedSets_CommunitySet_CommunityMember_Union{oc.UnionString("64512:100")})

	// Detach the referenced import policy under table connection before replacing the policy.
	if isV4 {
		clearTableConnectionImportPolicy(t, dut, oc.Types_ADDRESS_FAMILY_IPV4)
	} else {
		clearTableConnectionImportPolicy(t, dut, oc.Types_ADDRESS_FAMILY_IPV6)
	}

	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)
	gnmi.Replace(t, dut, communityPath.Config(), communitySetPolicyDefinition)

	policyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	policyStatementAction := policyStatement.GetOrCreateActions()
	policyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	if !deviations.BgpCommunitySetRefsUnsupported(dut) {
		policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetCommunity().SetOptions(oc.BgpPolicy_BgpSetCommunityOptionType_ADD)
		policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetCommunity().SetMethod(oc.SetCommunity_Method_REFERENCE)
		policyStatementAction.GetOrCreateBgpActions().GetOrCreateSetCommunity().GetOrCreateReference().SetCommunitySetRefs([]string{communitySetName})
	}
	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)
	if deviations.BgpCommunitySetRefsUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			cfgplugins.DeviationCiscoRoutingPolicyBGPActionSetCommunity(t, dut, redistributeStaticPolicyName, policyStatementName, communitySetName)
		case ondatra.JUNIPER:
			cfgplugins.DeviationJuniperRoutingPolicyBGPActionSetCommunity(t, dut, redistributeStaticPolicyName, policyStatementName, communitySetName)
		default:
			t.Fatalf("BgpCommunitySetRefsUnsupported deviation needs cli configuration for vendor %s which is not defined", dut.Vendor())
		}

	}

	configureTableConnection(t, dut, isV4, metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.9, 1.27.10, 1.27.20 and 1.27.21 setup function
func redistributeStaticRoutePolicyWithTagSet(t *testing.T, dut *ondatra.DUTDevice, isV4 bool, tagSetValue uint32) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	tagSetName := "tag-set-v4"
	policyStatementName := policyStatementNameV4
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		tagSetName = "tag-set-v6"
		policyStatementName = policyStatementNameV6
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)
	tagSetPath := gnmi.OC().RoutingPolicy().DefinedSets().TagSet(tagSetName)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()
	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)
	tagSet := dutOcRoot.GetOrCreateRoutingPolicy()
	tagSetPolicyDefinition := tagSet.GetOrCreateDefinedSets().GetOrCreateTagSet(tagSetName)
	tagSetPolicyDefinition.SetTagValue([]oc.RoutingPolicy_DefinedSets_TagSet_TagValue_Union{oc.UnionString(fmt.Sprintf("%v", tagSetValue))})
	gnmi.Replace(t, dut, tagSetPath.Config(), tagSetPolicyDefinition)

	policyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	policyStatementCondition := policyStatement.GetOrCreateConditions()
	policyStatementCondition.GetOrCreateMatchTagSet().SetMatchSetOptions(oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY)
	policyStatementCondition.GetOrCreateMatchTagSet().SetTagSet(tagSetName)
	policyStatementAction := policyStatement.GetOrCreateActions()
	policyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)

	configureTableConnection(t, dut, isV4, !metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
}

// 1.27.11 and 1.27.22 setup function
func redistributeNullNextHopStaticRoute(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, isV4 bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	tagValue := "40"
	policyStatementName := policyStatementNameV4
	ipRoute := "192.168.20.0/24"
	routeNextHop := "192.168.1.10"
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		tagValue = "60"
		policyStatementName = policyStatementNameV6
		ipRoute = "2024:db8:64:64::/64"
		routeNextHop = "2001:DB8::A"
	}

	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyName)
	staticPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))

	otgConfig := configureOTG(t, ate)
	if isV4 {
		otgConfig = configureTrafficFlow(t, otgConfig, isV4, "StaticDropRoutesV4Flow", atePort3.Name+".IPv4", atePort2.Name+".IPv4", atePort3.MAC, atePort3.IPv4, "192.168.20.0")
	} else {
		otgConfig = configureTrafficFlow(t, otgConfig, isV4, "StaticDropRoutesV6Flow", atePort3.Name+".IPv6", atePort2.Name+".IPv6", atePort3.MAC, atePort3.IPv6, "2024:db8:64:64::")
	}
	ate.OTG().PushConfig(t, otgConfig)
	ate.OTG().StartProtocols(t)

	dutOcRoot := &oc.Root{}
	networkInstance := dutOcRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	networkInstanceProtocolStatic := networkInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	networkInstanceProtocolStatic.SetEnabled(true)
	ipStaticRoute := networkInstanceProtocolStatic.GetOrCreateStatic(ipRoute)
	ipStaticRoute.SetSetTag(oc.UnionString(tagValue))

	ipStaticRouteNextHop := ipStaticRoute.GetOrCreateNextHop("0")
	ipStaticRouteNextHop.SetNextHop(oc.UnionString("DROP"))
	gnmi.Update(t, dut, staticPath.Config(), networkInstanceProtocolStatic)

	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()
	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyName)

	ipPrefixPolicyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementName)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	ipPrefixPolicyStatementAction := ipPrefixPolicyStatement.GetOrCreateActions()
	ipPrefixPolicyStatementAction.GetOrCreateBgpActions().SetSetNextHop(oc.UnionString(routeNextHop))
	ipPrefixPolicyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)

	configureTableConnection(t, dut, isV4, !metricPropagate, redistributeStaticPolicyName, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)

	// Sending traffic to network via dut having static-route to drop it.
	// Traffic must be dropped by the dut irrespective of the bgp advertised-route
	// having updated next-hop, considering existing static-route is preferred over bgp.
	// Commenting traffic validation for now
	/*
		sendTraffic(t, ate.OTG())
		verifyTraffic(t, ate, otgConfig)
	*/
}

// 1.27.13 setup function
func redistributeIPv6StaticRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyNameV6)

	otgConfig := configureOTG(t, ate)
	otgConfig = configureTrafficFlow(t, otgConfig, !isV4, "StaticRoutesV6Flow", atePort1.Name+".IPv6", atePort2.Name+".IPv6", atePort1.MAC, atePort1.IPv6, "2024:db8:128:128::")
	ate.OTG().PushConfig(t, otgConfig)
	ate.OTG().StartProtocols(t)

	dutOcRoot := &oc.Root{}
	redistributePolicy := dutOcRoot.GetOrCreateRoutingPolicy()
	redistributePolicyDefinition := redistributePolicy.GetOrCreatePolicyDefinition(redistributeStaticPolicyNameV6)

	v6PrefixSet := redistributePolicy.GetOrCreateDefinedSets().GetOrCreatePrefixSet("prefix-set-v6")
	v6PrefixSet.GetOrCreatePrefix("2024:db8:128:128::/64", "exact")
	if !deviations.SkipPrefixSetMode(dut) {
		v6PrefixSet.SetMode(oc.PrefixSet_Mode_IPV6)
	}

	v6PrefixSet.GetOrCreatePrefix("2024:db8:64:64::/64", "exact")
	if !deviations.SkipPrefixSetMode(dut) {
		v6PrefixSet.SetMode(oc.PrefixSet_Mode_IPV6)
	}

	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet("prefix-set-v6").Config(), v6PrefixSet)

	ipv6PrefixPolicyStatement, err := redistributePolicyDefinition.AppendNewStatement(policyStatementNameV6)
	if err != nil {
		t.Fatalf("failed creating new policy statement, err: %s", err)
	}

	ipv6PrefixPolicyStatementAction := ipv6PrefixPolicyStatement.GetOrCreateActions()
	ipv6PrefixPolicyStatementAction.SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	ipv6PrefixPolicyStatementConditionsPrefixes := ipv6PrefixPolicyStatement.GetOrCreateConditions().GetOrCreateMatchPrefixSet()
	ipv6PrefixPolicyStatementConditionsPrefixes.SetPrefixSet("prefix-set-v6")
	ipv6PrefixPolicyStatementConditionsPrefixes.SetMatchSetOptions(oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY)

	gnmi.Replace(t, dut, policyPath.Config(), redistributePolicyDefinition)

	configureTableConnection(t, dut, !isV4, metricPropagate, redistributeStaticPolicyNameV6, oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
	if deviations.TcAttributePropagationUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			cfgplugins.DeviationCiscoRoutingPolicyBGPActionSetMed(t, dut, redistributeStaticPolicyNameV6, "statement-v6", "prefix-set-v6", medIPv6, "igp")
		}
	}

	sendTraffic(t, ate.OTG())
	verifyTraffic(t, ate, otgConfig)
}

// 1.27.13 validation function
func validateRedistributeIPv6RoutePolicy(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	validateRedistributeStatic(t, dut, acceptRoute, !isV4, metricPropagate)
	validatePrefixSetRoutingPolicy(t, dut, !isV4)
	validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medIPv6, shouldBePresent)
}

// 1.27.5 and 1.27.16 validation function
func validatePrefixASN(t *testing.T, ate *ondatra.ATEDevice, isV4 bool, bgpPeerName, subnet string, wantASPath []uint32) {

	foundPrefix := false

	if isV4 {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv4PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 20*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			if val == nil {
				return false
			}
			prefix, present := val.Val()
			if !present || prefix == nil || len(prefix.AsPath) == 0 {
				return false
			}
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				if len(prefix.AsPath[len(prefix.AsPath)-1].GetAsNumbers()) == 0 {
					return false
				}
				gotASPath := prefix.AsPath[len(prefix.AsPath)-1].GetAsNumbers()
				t.Logf("Prefix %v learned with ASN : %v", prefix.GetAddress(), gotASPath)
				return reflect.DeepEqual(gotASPath, wantASPath)
			}
			return false
		}).Await(t)
		if !ok {
			if prefix == nil {
				t.Fatalf("Prefix %v absent from OTG peer %v; cannot validate AS path %v", subnet, bgpPeerName, wantASPath)
			}
			pfx, present := prefix.Val()
			if !present || pfx == nil || len(pfx.AsPath) == 0 || len(pfx.AsPath[len(pfx.AsPath)-1].GetAsNumbers()) == 0 {
				t.Fatalf("Prefix %v received from OTG peer %v without usable AS-path telemetry; want %v", subnet, bgpPeerName, wantASPath)
			}
			t.Fatalf("Prefix %v received from OTG peer %v, but AS-path mismatch: got %v, want %v", subnet, bgpPeerName, pfx.AsPath[len(pfx.AsPath)-1].GetAsNumbers(), wantASPath)
		}
	} else {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv6PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 20*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
			if val == nil {
				return false
			}
			prefix, present := val.Val()
			if !present || prefix == nil || len(prefix.AsPath) == 0 {
				return false
			}
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				if len(prefix.AsPath[len(prefix.AsPath)-1].GetAsNumbers()) == 0 {
					return false
				}
				gotASPath := prefix.AsPath[len(prefix.AsPath)-1].GetAsNumbers()
				t.Logf("Prefix %v learned with ASN : %v", prefix.GetAddress(), gotASPath)
				return reflect.DeepEqual(gotASPath, wantASPath)
			}
			return false
		}).Await(t)
		if !ok {
			if prefix == nil {
				t.Fatalf("Prefix %v absent from OTG peer %v; cannot validate AS path %v", subnet, bgpPeerName, wantASPath)
			}
			pfx, present := prefix.Val()
			if !present || pfx == nil || len(pfx.AsPath) == 0 || len(pfx.AsPath[len(pfx.AsPath)-1].GetAsNumbers()) == 0 {
				t.Fatalf("Prefix %v received from OTG peer %v without usable AS-path telemetry; want %v", subnet, bgpPeerName, wantASPath)
			}
			t.Fatalf("Prefix %v received from OTG peer %v, but AS-path mismatch: got %v, want %v", subnet, bgpPeerName, pfx.AsPath[len(pfx.AsPath)-1].GetAsNumbers(), wantASPath)
		}
	}
	if !foundPrefix {
		t.Fatalf("Prefix %v not present in OTG", subnet)
	}
}

// 1.27.7 and 1.27.18 validation function
func validatePrefixLocalPreference(t *testing.T, ate *ondatra.ATEDevice, isV4 bool, bgpPeerName, subnet string, wantLocalPreference uint32) {

	foundPrefix := false
	if isV4 {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv4PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 10*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			if val == nil {
				return false
			}
			prefix, present := val.Val()
			if !present || prefix == nil {
				return false
			}
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				gotLocalPreference := prefix.GetLocalPreference()
				t.Logf("Prefix %v learned with localPreference : %v", prefix.GetAddress(), gotLocalPreference)
				return gotLocalPreference == wantLocalPreference
			}
			return false
		}).Await(t)
		if !ok {
			pfx, _ := prefix.Val()
			t.Fatalf("Prefix not updated with the local-preference. Got %v, want %v", pfx.GetLocalPreference(), wantLocalPreference)
		}
	} else {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv6PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 10*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
			prefix, _ := val.Val()
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				gotLocalPreference := prefix.GetLocalPreference()
				t.Logf("Prefix %v learned with localPreference : %v", prefix.GetAddress(), gotLocalPreference)
				return gotLocalPreference == wantLocalPreference
			}
			return false
		}).Await(t)
		if !ok {
			pfx, _ := prefix.Val()
			t.Fatalf("Prefix not updated with the local-preference. Got %v, want %v", pfx.GetLocalPreference(), wantLocalPreference)
		}
	}
	if !foundPrefix {
		t.Fatalf("Prefix %v not present in OTG", subnet)
	}
}

// 1.27.8 and 1.27.19 validation function
func validatePrefixCommunitySet(t *testing.T, ate *ondatra.ATEDevice, isV4 bool, bgpPeerName, subnet, wantCommunitySet string) {

	foundPrefix := false
	var gotCommunitySets []string
	if isV4 {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv4PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 30*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			if val == nil {
				return false
			}
			prefix, present := val.Val()
			if !present || prefix == nil {
				return false
			}
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				gotCommunitySets = nil
				for _, community := range prefix.Community {
					gotCommunityNumber := community.GetCustomAsNumber()
					gotCommunityValue := community.GetCustomAsValue()
					gotCommunitySet := fmt.Sprint(gotCommunityNumber) + ":" + fmt.Sprint(gotCommunityValue)
					gotCommunitySets = append(gotCommunitySets, gotCommunitySet)
					if gotCommunitySet == wantCommunitySet {
						return true
					}
				}
			}
			return false
		}).Await(t)
		if !ok {
			if prefix == nil || !foundPrefix {
				t.Fatalf("Prefix %v absent from OTG peer %v; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			pfx, present := prefix.Val()
			if !present || pfx == nil {
				t.Fatalf("Prefix %v received from OTG peer %v without usable telemetry; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			if len(gotCommunitySets) == 0 {
				t.Fatalf("Prefix %v received from OTG peer %v without community telemetry; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			t.Fatalf("Prefix %v received from OTG peer %v, but community-set mismatch: got %v, want %v", subnet, bgpPeerName, gotCommunitySets, wantCommunitySet)
		}
	} else {
		prefixPath := gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv6PrefixAny()
		prefix, ok := gnmi.WatchAll(t, ate.OTG(), prefixPath.State(), 30*time.Second, func(val *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
			if val == nil {
				return false
			}
			prefix, present := val.Val()
			if !present || prefix == nil {
				return false
			}
			if prefix.GetAddress() == subnet {
				foundPrefix = true
				gotCommunitySets = nil
				for _, community := range prefix.Community {
					gotCommunityNumber := community.GetCustomAsNumber()
					gotCommunityValue := community.GetCustomAsValue()
					gotCommunitySet := fmt.Sprint(gotCommunityNumber) + ":" + fmt.Sprint(gotCommunityValue)
					gotCommunitySets = append(gotCommunitySets, gotCommunitySet)
					if gotCommunitySet == wantCommunitySet {
						return true
					}
				}
			}
			return false
		}).Await(t)
		if !ok {
			if prefix == nil || !foundPrefix {
				t.Fatalf("Prefix %v absent from OTG peer %v; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			pfx, present := prefix.Val()
			if !present || pfx == nil {
				t.Fatalf("Prefix %v received from OTG peer %v without usable telemetry; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			if len(gotCommunitySets) == 0 {
				t.Fatalf("Prefix %v received from OTG peer %v without community telemetry; cannot validate community-set %v", subnet, bgpPeerName, wantCommunitySet)
			}
			t.Fatalf("Prefix %v received from OTG peer %v, but community-set mismatch: got %v, want %v", subnet, bgpPeerName, gotCommunitySets, wantCommunitySet)
		}
	}

	if !foundPrefix {
		t.Fatalf("Prefix %v not present in OTG", subnet)
	}
}

// 1.27.9, 1.27.10, 1.27.20 and 1.27.21 validation function
func validateRedistributeRouteWithTagSet(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, isV4, shouldBePresent bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	af := oc.Types_ADDRESS_FAMILY_IPV4
	tagSet := "tag-set-v4"
	policyStatementName := policyStatementNameV4
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		af = oc.Types_ADDRESS_FAMILY_IPV6
		tagSet = "tag-set-v6"
		policyStatementName = policyStatementNameV6
	}

	if !deviations.TcSubscriptionUnsupported(dut) {
		tcState := gnmi.Get(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).TableConnection(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			af).State())

		importPolicies := tcState.GetImportPolicy()
		found := false
		for _, iPolicy := range importPolicies {
			if iPolicy == redistributeStaticPolicyName {
				found = true
			}
		}

		if !found {
			t.Fatal("expected import policy is not configured")
		}
	}

	var foundPDef oc.RoutingPolicy_PolicyDefinition
	policyDef := gnmi.GetAll(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinitionAny().State())
	for _, pDef := range policyDef {
		if pDef.GetName() == redistributeStaticPolicyName {
			foundPDef = *pDef
		}
	}

	if foundPDef.GetName() != redistributeStaticPolicyName {
		t.Fatal("Expected import policy is not configured")
	}
	if foundPDef.GetStatement(policyStatementName).GetConditions().GetOrCreateMatchTagSet().GetTagSet() != tagSet {
		if deviations.RoutingPolicyTagSetEmbedded(dut) {
			t.Log("Tag-set are embeded in the policy statement.")
		} else {
			t.Fatal("Expected tag-set is not configured")
		}
	}
	if foundPDef.GetStatement(policyStatementName).GetConditions().GetOrCreateMatchTagSet().GetMatchSetOptions() != oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY {
		if deviations.RoutingPolicyTagSetEmbedded(dut) {
			t.Log("Tag-set are embeded in the policy statement.")
		} else {
			t.Fatal("Expected match-set-option for tag-set is not configured")
		}
	}

	subnet := "192.168.10.0"
	if !isV4 {
		subnet = "2024:db8:128:128::"
	}

	if deviations.SkipSettingDisableMetricPropagation(dut) {
		if deviations.DefaultNoIgpMetricPropagation(dut) {
			validateLearnedPrefix(t, ate, atePort1.Name, subnet, medZero, shouldBePresent, isV4)
		} else {
			validateLearnedPrefix(t, ate, atePort1.Name, subnet, medIPv4, shouldBePresent, isV4)
		}
	} else {
		validateLearnedPrefix(t, ate, atePort1.Name, subnet, medZero, shouldBePresent, isV4)
	}
}

// 1.27.11 and 1.27.22 validation function
func validateRedistributeNullNextHopStaticRoute(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, isV4 bool) {

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	policyStatementName := policyStatementNameV4
	addressFamily := oc.Types_ADDRESS_FAMILY_IPV4
	nextHop := "192.168.1.10"
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
		policyStatementName = policyStatementNameV6
		addressFamily = oc.Types_ADDRESS_FAMILY_IPV6
		nextHop = "2001:db8::a"
	}

	if !deviations.TcSubscriptionUnsupported(dut) {
		tcState := gnmi.Get(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).TableConnection(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			addressFamily).State())

		importPolicies := tcState.GetImportPolicy()
		found := false
		for _, iPolicy := range importPolicies {
			if iPolicy == redistributeStaticPolicyName {
				found = true
			}
		}

		if !found {
			t.Fatal("expected import policy is not configured")
		}
	}

	var foundPDef oc.RoutingPolicy_PolicyDefinition
	policyDef := gnmi.GetAll(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinitionAny().State())
	for _, pDef := range policyDef {
		if pDef.GetName() == redistributeStaticPolicyName {
			foundPDef = *pDef
		}
	}

	if foundPDef.GetName() != redistributeStaticPolicyName {
		t.Fatal("Expected import policy is not configured")
	}

	if foundPDef.GetStatement(policyStatementName).GetActions().GetBgpActions().GetSetNextHop() != oc.UnionString(nextHop) {
		t.Fatal("Expected next-hop is not configured")
	}

	if isV4 {
		validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.20.0", medZero, shouldBePresent)
	} else {
		validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:64:64::", medZero, shouldBePresent)
	}
}

// Used by multiple IPv4 test validations for route presence and MED value
func validateLearnedIPv4Prefix(t *testing.T, ate *ondatra.ATEDevice, bgpPeerName, subnet string, expectedMED uint32, shouldBePresent bool) {
	// Track if the expected prefix is found
	found := false
	medMatched := false
	var gotMed uint32
	gnmi.WatchAll(t, ate.OTG(), gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv4PrefixAny().State(),
		time.Minute, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			if !v.IsPresent() {
				return false
			}

			bgpPrefix, _ := v.Val()
			if bgpPrefix.Address != nil && bgpPrefix.GetAddress() == subnet {
				found = true
				t.Logf("Prefix received on OTG is correct, got prefix %v, want prefix %v", bgpPrefix.GetAddress(), subnet)

				// When metric-propagation is disabled, MED is not included in the route update, thus that leaf stop showing up under
				// subscription and due to that WatchAll still holds old value. Here we re-query the MED and udpate it to zero if MED leaf
				// is not present.
				medVal := gnmi.Lookup(t, ate.OTG(), gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv4Prefix(bgpPrefix.GetAddress(), bgpPrefix.GetPrefixLength(), bgpPrefix.GetOrigin(), bgpPrefix.GetPathId()).MultiExitDiscriminator().State())

				if !medVal.IsPresent() {
					gotMed = 0
				} else {
					gotMed, _ = medVal.Val()
				}
				t.Logf("Prefix MED %d", gotMed)

				if gotMed == expectedMED {
					medMatched = true
					return true
				}
			}
			return false
		}).Await(t)

	if shouldBePresent {
		if !found {
			t.Errorf("No Route found for prefix %s", subnet)
		} else if !medMatched {
			t.Errorf("For Prefix %v, got MED %d, want MED %d", subnet, gotMed, expectedMED)
		}
	}
}

// Used by multiple IPv6 test validations for route presence and MED value
func validateLearnedIPv6Prefix(t *testing.T, ate *ondatra.ATEDevice, bgpPeerName, subnet string, expectedMED uint32, shouldBePresent bool) {
	// Track if the expected prefix is found
	found := false
	medMatched := false
	var gotMed uint32
	gnmi.WatchAll(t, ate.OTG(), gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv6PrefixAny().State(),
		time.Minute, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
			if !v.IsPresent() {
				return false
			}

			bgpPrefix, _ := v.Val()
			if bgpPrefix.Address != nil && bgpPrefix.GetAddress() == subnet {
				found = true
				t.Logf("Prefix received on OTG is correct, got prefix %v, want prefix %v", bgpPrefix.GetAddress(), subnet)

				// When metric-propagation is disabled, MED is not included in the route update, thus that leaf stop showing up under
				// subscription and due to that WatchAll still holds old value. Here we re-query the MED and udpate it to zero if MED leaf
				// is not present.
				medVal := gnmi.Lookup(t, ate.OTG(), gnmi.OTG().BgpPeer(bgpPeerName).UnicastIpv6Prefix(bgpPrefix.GetAddress(), bgpPrefix.GetPrefixLength(), bgpPrefix.GetOrigin(), bgpPrefix.GetPathId()).MultiExitDiscriminator().State())

				if !medVal.IsPresent() {
					gotMed = 0
				} else {
					gotMed, _ = medVal.Val()
				}
				t.Logf("Prefix MED %d", gotMed)

				if gotMed == expectedMED {
					medMatched = true
					return true
				}
			}
			return false
		}).Await(t)

	if shouldBePresent {
		if !found {
			t.Errorf("No Route found for prefix %s", subnet)
		} else if !medMatched {
			t.Errorf("For Prefix %v, got MED %d, want MED %d", subnet, gotMed, expectedMED)
		}
	}
}

func validateLearnedPrefix(t *testing.T, ate *ondatra.ATEDevice, portName, subnet string, expectedMED uint32, shouldBePresent, ipv4 bool) {
	if ipv4 {
		validateLearnedIPv4Prefix(t, ate, portName+".BGP4.peer", subnet, expectedMED, shouldBePresent)
	} else {
		validateLearnedIPv6Prefix(t, ate, portName+".BGP6.peer", subnet, expectedMED, shouldBePresent)
	}
}

func TestBGPStaticRouteRedistribution(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	configureDUT(t, dut)
	otgConfig := configureOTG(t, ate)
	ate.OTG().PushConfig(t, otgConfig)
	ate.OTG().StartProtocols(t)

	awaitBGPEstablished(t, dut, []string{atePort1.IPv4, atePort3.IPv4, atePort1.IPv6, atePort3.IPv6})

	type testCase struct {
		name     string
		setup    func()
		validate func()
	}

	testCases := []testCase{
		// 1.27.1
		{
			name:     "1.27.1 redistribute-ipv4-ipv6-default-reject-policy",
			setup:    func() { redistributeIPv4StaticDefaultRejectPolicy(t, dut) },
			validate: func() { validateRedistributeIPv4DefaultRejectPolicy(t, dut, ate) },
		},
		// 1.27.2
		{
			name:     "1.27.2 redistribute-ipv4-prefix-route-policy",
			setup:    func() { redistributeIPv4PrefixRoutePolicy(t, dut, ate) },
			validate: func() { validateRedistributeIPv4PrefixRoutePolicy(t, dut, ate) },
		},
		// 1.27.3
		{
			name:     "1.27.3 redistribute-ipv4-static-routes-with-metric-propagation-disabled",
			setup:    func() { redistributeIPv4Static(t, dut) },
			validate: func() { validateRedistributeIPv4Static(t, dut, ate) },
		},
		// 1.27.4
		{
			name:     "1.27.4 redistribute-ipv4-static-routes-with-metric-propagation-enabled",
			setup:    func() { redistributeIPv4StaticWithMetricPropagation(t, dut) },
			validate: func() { validateRedistributeIPv4StaticWithMetricPropagation(t, dut, ate) },
		},
		// 1.27.5
		{
			name:  "1.27.5 redistribute-ipv4-route-policy-as-prepend",
			setup: func() { redistributeStaticRoutePolicyWithASN(t, dut, isV4) },
			validate: func() {
				validatePrefixASN(t, ate, isV4, atePort1.Name+".BGP4.peer", "192.168.10.0", []uint32{64512, 65499, 65499, 65499})
			},
		},
		// 1.27.6
		{
			name:  "1.27.6 redistribute-ipv4-route-policy-med",
			setup: func() { redistributeStaticRoutePolicyWithMED(t, dut, isV4, medNonZero) },
			validate: func() {
				validateLearnedIPv4Prefix(t, ate, atePort1.Name+".BGP4.peer", "192.168.10.0", medNonZero, shouldBePresent)
			},
		},
		// 1.27.7
		{
			name:  "1.27.7 redistribute-ipv4-route-policy-local-preference",
			setup: func() { redistributeStaticRoutePolicyWithLocalPreference(t, dut, isV4, localPreference) },
			validate: func() {
				validatePrefixLocalPreference(t, ate, isV4, atePort3.Name+".BGP4.peer", "192.168.10.0", localPreference)
			},
		},
		// 1.27.8
		{
			name:  "1.27.8 redistribute-ipv4-route-policy-community-set",
			setup: func() { redistributeStaticRoutePolicyWithCommunitySet(t, dut, isV4) },
			validate: func() {
				validatePrefixCommunitySet(t, ate, isV4, atePort3.Name+".BGP4.peer", "192.168.10.0", "64512:100")
			},
		},
		// 1.27.9
		{
			name:     "1.27.9 redistribute-ipv4-route-policy-unmatched-tag",
			setup:    func() { redistributeStaticRoutePolicyWithTagSet(t, dut, isV4, 100) },
			validate: func() { validateRedistributeRouteWithTagSet(t, dut, ate, isV4, !shouldBePresent) },
		},
		// 1.27.10
		{
			name:     "1.27.10 redistribute-ipv4-route-policy-matched-set",
			setup:    func() { redistributeStaticRoutePolicyWithTagSet(t, dut, isV4, 40) },
			validate: func() { validateRedistributeRouteWithTagSet(t, dut, ate, isV4, shouldBePresent) },
		},
		// 1.27.11
		{
			name:     "1.27.11 redistribute-ipv4-route-policy-nexthop",
			setup:    func() { redistributeNullNextHopStaticRoute(t, dut, ate, isV4) },
			validate: func() { validateRedistributeNullNextHopStaticRoute(t, dut, ate, isV4) },
		},
		// 1.27.12
		{
			name:     "1.27.12 redistribute-ipv6-default-reject-policy",
			setup:    func() { redistributeIPv6StaticDefaultRejectPolicy(t, dut) },
			validate: func() { validateRedistributeIPv6DefaultRejectPolicy(t, dut, ate) },
		},
		// 1.27.13
		{
			name:     "1.27.13 redistribute-ipv6-route-policy",
			setup:    func() { redistributeIPv6StaticRoutePolicy(t, dut, ate) },
			validate: func() { validateRedistributeIPv6RoutePolicy(t, dut, ate) },
		},
		// 1.27.14
		{
			name:     "1.27.14 redistribute-ipv6-static-routes-with-metric-propagation-disabled",
			setup:    func() { redistributeIPv6Static(t, dut) },
			validate: func() { validateRedistributeIPv6Static(t, dut, ate) },
		},
		// 1.27.15
		{
			name:     "1.27.15 redistribute-ipv6-static-routes-with-metric-propagation-enabled",
			setup:    func() { redistributeIPv6StaticWithMetricPropagation(t, dut) },
			validate: func() { validateRedistributeIPv6StaticWithMetricPropagation(t, dut, ate) },
		},
		// 1.27.16
		{
			name:  "1.27.16 redistribute-ipv6-route-policy-as-prepend",
			setup: func() { redistributeStaticRoutePolicyWithASN(t, dut, !isV4) },
			validate: func() {
				validatePrefixASN(t, ate, !isV4, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", []uint32{64512, 64512})
			},
		},
		// 1.27.17
		{
			name:  "1.27.17 redistribute-ipv6-route-policy-med",
			setup: func() { redistributeStaticRoutePolicyWithMED(t, dut, !isV4, medNonZero) },
			validate: func() {
				validateLearnedIPv6Prefix(t, ate, atePort1.Name+".BGP6.peer", "2024:db8:128:128::", medNonZero, shouldBePresent)
			},
		},
		// 1.27.18
		{
			name:  "1.27.18 redistribute-ipv6-route-policy-local-preference",
			setup: func() { redistributeStaticRoutePolicyWithLocalPreference(t, dut, !isV4, localPreference) },
			validate: func() {
				validatePrefixLocalPreference(t, ate, !isV4, atePort3.Name+".BGP6.peer", "2024:db8:128:128::", localPreference)
			},
		},
		// 1.27.19
		{
			name:  "1.27.19 redistribute-ipv6-route-policy-community-set",
			setup: func() { redistributeStaticRoutePolicyWithCommunitySet(t, dut, !isV4) },
			validate: func() {
				validatePrefixCommunitySet(t, ate, !isV4, atePort3.Name+".BGP6.peer", "2024:db8:128:128::", "64512:100")
			},
		},
		// 1.27.20
		{
			name:     "1.27.20 redistribute-ipv6-route-policy-unmatched-tag",
			setup:    func() { redistributeStaticRoutePolicyWithTagSet(t, dut, !isV4, 100) },
			validate: func() { validateRedistributeRouteWithTagSet(t, dut, ate, !isV4, !shouldBePresent) },
		},
		// 1.27.21
		{
			name:     "1.27.21 redistribute-ipv6-route-policy-matched-set",
			setup:    func() { redistributeStaticRoutePolicyWithTagSet(t, dut, !isV4, 60) },
			validate: func() { validateRedistributeRouteWithTagSet(t, dut, ate, !isV4, shouldBePresent) },
		},
		// 1.27.22
		{
			name:     "1.27.22 redistribute-ipv6-route-policy-nexthop",
			setup:    func() { redistributeNullNextHopStaticRoute(t, dut, ate, !isV4) },
			validate: func() { validateRedistributeNullNextHopStaticRoute(t, dut, ate, !isV4) },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.setup()
			tc.validate()
		})
	}

	var xafStarted bool
	var xafOTGConfig gosnappi.Config
	xafState := &xafCLIState{}
	t.Cleanup(func() {
		if !xafStarted {
			return
		}
		cleanupXAFSubtests(t, dut, ate, xafState)
	})

	t.Run("RT-1.27.23 redistribute-ipv4-static-route-with-ipv6-nexthop-enh", func(t *testing.T) {
		xafStarted = true
		xafOTGConfig = testXAFRedistribute(t, dut, ate, xafState)
	})
	t.Run("RT-1.27.24 withdraw-redistributed-ipv4-route-on-nexthop-down-or-static-delete", func(t *testing.T) {
		xafStarted = true
		if xafOTGConfig == nil {
			xafOTGConfig = configureXAFOTG(t, ate, true)
		}
		testXAFWithdrawal(t, dut, ate, xafOTGConfig)
	})
	t.Run("RT-1.27.25 do-not-advertise-ipv4-route-with-ipv6-nexthop-when-enh-disabled", func(t *testing.T) {
		xafStarted = true
		testXAFEncodingDisabled(t, dut, ate, xafState)
	})
}

// Configure default reject route-policy with no entries
func configureRejectRedistributionPolicy(t *testing.T, dut *ondatra.DUTDevice, isV4 bool) {
	t.Helper()

	dutOcRoot := &oc.Root{}
	rp := dutOcRoot.GetOrCreateRoutingPolicy()

	redistributeStaticPolicyName := redistributeStaticPolicyNameV4
	if !isV4 {
		redistributeStaticPolicyName = redistributeStaticPolicyNameV6
	}
	rpConfPath := gnmi.OC().RoutingPolicy()
	gnmi.Replace(t, dut, rpConfPath.PolicyDefinition(redistributeStaticPolicyName).Config(), rp.GetOrCreatePolicyDefinition(redistributeStaticPolicyName))
}

const (
	xafStaticPrefix        = "198.51.100.0/24"
	xafTrafficDst          = "198.51.100.1"
	xafPrefixSetName       = "prefix-set-xaf-v4"
	xafPolicyName          = "route-policy-xaf-v4"
	xafPolicyStatementName = "statement-xaf-v4"
	xafFlowName            = "RT-1.27.23-IPv4"
	xafPermitAllPolicy     = "permit-all"

	xafTrafficSeconds = 30
	xafTrafficPPS     = 1000
	xafTrafficPackets = xafTrafficSeconds * xafTrafficPPS
	xafFrameSize      = 512
	xafMaxLossPct     = 2.0
	xafMinRxPct       = 98.0

	xafStateTimeout      = 2 * time.Minute
	xafSessionTimeout    = 4 * time.Minute
	xafRouteTimeout      = 2 * time.Minute
	xafFlowTimeout       = xafTrafficSeconds*time.Second + time.Minute
	xafCounterTimeout    = time.Minute
	xafRxSettleTimeout   = 15 * time.Second
	xafPortSettleTimeout = 5 * time.Second
	xafAbsenceWindow     = 30 * time.Second
)

type xafCLIState struct {
	ciscoENHSuppressed  bool
	juniperCLITouched   bool
	juniperLocalIPv4Set bool
}

const (
	juniperSetLocalIPv4Tmpl = `protocols {
    bgp {
        group %s {
            neighbor %s {
                family {
                    inet {
                        unicast {
                            local-ipv4-address %s;
                        }
                    }
                }
            }
        }
    }
}`
	juniperDeleteLocalIPv4Tmpl = `protocols {
    bgp {
        group %s {
            neighbor %s {
                family {
                    inet {
                        unicast {
                            extended-nexthop;
                            delete: local-ipv4-address;
                        }
                    }
                }
            }
        }
    }
}`
	juniperDeleteNeighborTmpl = `protocols {
    bgp {
        group %s {
            delete: neighbor %s;
        }
    }
}`
)

// populateBaselineAP3V6Neighbor populates the baseline IPv6-only iBGP neighbor
// config for ap3-v6 (atePort3.IPv6) on bgp and returns it.
func populateBaselineAP3V6Neighbor(bgp *oc.NetworkInstance_Protocol_Bgp) *oc.NetworkInstance_Protocol_Bgp_Neighbor {
	nbr := bgp.GetOrCreateNeighbor(atePort3.IPv6)
	nbr.PeerGroup = ygot.String(peerGroupName)
	nbr.PeerAs = ygot.Uint32(atePeer2Asn)
	nbr.Enabled = ygot.Bool(true)

	ipv6AF := nbr.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	ipv6AF.SetEnabled(true)
	ipv6AFPolicy := ipv6AF.GetOrCreateApplyPolicy()
	ipv6AFPolicy.SetImportPolicy([]string{xafPermitAllPolicy})
	ipv6AFPolicy.SetExportPolicy([]string{xafPermitAllPolicy})
	return nbr
}

func dutBGPInstanceName(dut *ondatra.DUTDevice) string {
	if name := deviations.DefaultBgpInstanceName(dut); name != "" {
		return name
	}
	return "BGP"
}

func dutBGPPath(dut *ondatra.DUTDevice) *netinstbgp.NetworkInstance_Protocol_BgpPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, dutBGPInstanceName(dut)).
		Bgp()
}

func pushAndStartXAFOTG(t *testing.T, ate *ondatra.ATEDevice, otgConfig gosnappi.Config) {
	t.Helper()
	otgClient := ate.OTG()
	otgClient.PushConfig(t, otgConfig)
	otgClient.StartProtocols(t)
	otgutils.WaitForARP(t, otgClient, otgConfig, "IPv4")
	otgutils.WaitForARP(t, otgClient, otgConfig, "IPv6")
}

// testXAFRedistribute implements RT-1.27.23: Redistribute an IPv4 static route
// with an IPv6 next-hop into iBGP using extended next-hop encoding.
func testXAFRedistribute(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, state *xafCLIState) gosnappi.Config {
	t.Logf("RT-1.27.23: Configure IPv4 static route %s on DUT with IPv6 next-hop %s (ap2-v6).", xafStaticPrefix, atePort2.IPv6)
	configureXAFStaticRoute(t, dut, false)

	t.Logf("RT-1.27.23: Configure prefix-set %s, route-policy %s, and set IPV4 STATIC-to-BGP table-connection import-policy to %s.", xafPrefixSetName, xafPolicyName, xafPolicyName)
	configureXAFPolicyAndTableConnection(t, dut)

	t.Logf("RT-1.27.23: Enable IPV4_UNICAST with extended-next-hop-encoding and accept-all policy on DUT neighbor %s (ap3-v6) and ATE port-3 IPv6 peer.", atePort3.IPv6)
	configureDUTAP3V6IPv4UnicastENH(t, dut, state)
	otgConfig := configureXAFOTG(t, ate, true)
	pushAndStartXAFOTG(t, ate, otgConfig)

	t.Logf("RT-1.27.23: Reset ap3-v6 (%s), wait until ESTABLISHED with IPV4_UNICAST active, and wait until all BGP sessions are ESTABLISHED.", atePort3.IPv6)
	resetAndAwaitAP3V6Session(t, dut)

	t.Logf("RT-1.27.23: Verify DUT IPV4_UNICAST Loc-RIB contains %s.", xafStaticPrefix)
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, true)

	peerName := atePort3.Name + ".BGP6.peer"
	t.Logf("RT-1.27.23: Verify ATE port-3 (%s) receives %s over IPv6 iBGP with next-hop %s (dp3-v6) or %s (ap2-v6).", peerName, xafStaticPrefix, dutPort3.IPv6, atePort2.IPv6)
	verifyATEIPv4PrefixOverIPv6(t, ate, peerName, xafStaticPrefix)

	t.Logf("RT-1.27.23: Send IPv4 traffic from ATE port-3 to %s and verify ATE port-2 receives it with < %.0f%% loss.", xafTrafficDst, xafMaxLossPct)
	verifyXAFTraffic(t, ate, otgConfig)

	return otgConfig
}

// testXAFWithdrawal implements RT-1.27.24: Withdraw the redistributed IPv4
// route when its IPv6 next-hop becomes unreachable or the static route is
// removed.
func testXAFWithdrawal(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, otgConfig gosnappi.Config) {
	port2Name := dut.Port(t, "port2").Name()
	peerName := atePort3.Name + ".BGP6.peer"

	port2Restored := false
	t.Cleanup(func() {
		if port2Restored {
			return
		}
		enableDUTPort2ForCleanup(t, dut, port2Name)
	})

	t.Logf("RT-1.27.24: Disable DUT port-2 (%s) and wait until oper-status is DOWN.", port2Name)
	gnmi.Replace(t, dut, gnmi.OC().Interface(port2Name).Enabled().Config(), false)
	awaitDUTPortOperStatus(t, dut, port2Name, oc.Interface_OperStatus_DOWN)

	t.Logf("RT-1.27.24: Verify %s is withdrawn from DUT Loc-RIB and from ATE port-3 (%s).", xafStaticPrefix, peerName)
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, false)
	verifyATEPrefixWithdrawn(t, ate, peerName, xafStaticPrefix)

	t.Logf("RT-1.27.24: Re-enable DUT port-2 (%s), wait until oper-status is UP, and verify ATE port-3 receives %s again.", port2Name, xafStaticPrefix)
	gnmi.Replace(t, dut, gnmi.OC().Interface(port2Name).Enabled().Config(), true)
	awaitDUTPortOperStatus(t, dut, port2Name, oc.Interface_OperStatus_UP)
	port2Restored = true
	verifyATEIPv4PrefixOverIPv6(t, ate, peerName, xafStaticPrefix)

	staticRouteRestored := false
	t.Cleanup(func() {
		if staticRouteRestored {
			return
		}
		b := &gnmi.SetBatch{}
		cfg := &cfgplugins.StaticRouteCfg{
			NetworkInstance: deviations.DefaultNetworkInstance(dut),
			Prefix:          xafStaticPrefix,
			NextHops: map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{
				"0": oc.UnionString(atePort2.IPv6),
			},
		}
		if _, err := cfgplugins.NewStaticRouteCfg(b, cfg, dut); err == nil {
			setForCleanup(t, dut, b, "restore static route after early failure")
		}
	})

	t.Logf("RT-1.27.24: Delete static route %s and verify withdrawal from DUT Loc-RIB and ATE port-3.", xafStaticPrefix)
	configureXAFStaticRoute(t, dut, true)
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, false)
	verifyATEPrefixWithdrawn(t, ate, peerName, xafStaticPrefix)

	t.Logf("RT-1.27.24: Re-configure static route %s and verify re-advertisement on ATE port-3.", xafStaticPrefix)
	configureXAFStaticRoute(t, dut, false)
	staticRouteRestored = true
	verifyATEIPv4PrefixOverIPv6(t, ate, peerName, xafStaticPrefix)

	// Re-push OTG config so physical KENG resets the FixedPackets flow cleanly
	// after RT-1.27.23 and refreshes ARP/NDP after port-2 flapped, then confirm
	// BGP re-converged before sending traffic.
	pushAndStartXAFOTG(t, ate, otgConfig)
	if notEst := watchAllBGPSessionsEstablished(t, dut); len(notEst) > 0 {
		t.Fatalf("DUT BGP sessions not ESTABLISHED after OTG re-push within %v: %s", xafSessionTimeout, strings.Join(notEst, "; "))
	}
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, true)
	verifyATEIPv4PrefixOverIPv6(t, ate, peerName, xafStaticPrefix)
	t.Logf("RT-1.27.24: Verify IPv4 traffic to %s as in RT-1.27.23.", xafTrafficDst)
	verifyXAFTraffic(t, ate, otgConfig)
}

// testXAFEncodingDisabled implements RT-1.27.25: Do not advertise the IPv4
// route with an IPv6 next-hop when extended next-hop encoding is disabled.
func testXAFEncodingDisabled(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, state *xafCLIState) {
	peerName := atePort3.Name + ".BGP6.peer"

	t.Logf("RT-1.27.25: Disable extended-next-hop-encoding for IPV4_UNICAST on both DUT neighbor ap3-v6 (%s) and ATE port-3 (%s), then reset the session.", atePort3.IPv6, peerName)
	setAP3V6ENH(t, dut, state, false)
	pushAndStartXAFOTG(t, ate, configureXAFOTG(t, ate, false))
	resetAP3V6Neighbor(t, dut)

	t.Logf("RT-1.27.25: Verify ap3-v6 (%s) session is ESTABLISHED and DUT Loc-RIB still contains %s.", atePort3.IPv6, xafStaticPrefix)
	awaitNeighborEstablished(t, dut, atePort3.IPv6)
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, true)

	t.Logf("RT-1.27.25: For %v, verify ATE port-3 (%s) has no route for %s with an IPv6 next-hop (including IPv4-mapped).", xafAbsenceWindow, peerName, xafStaticPrefix)
	if v, found := gnmi.WatchAll(t, ate.OTG(), gnmi.OTG().BgpPeer(peerName).UnicastIpv4PrefixAny().State(), xafAbsenceWindow, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
		r, present := v.Val()
		if !present || r == nil || !samePrefix(fmt.Sprintf("%s/%d", r.GetAddress(), r.GetPrefixLength()), xafStaticPrefix) {
			return false
		}
		return hasIPv6NextHop(r)
	}).Await(t); found {
		r, _ := v.Val()
		t.Errorf("ATE peer %s received %s/%d with IPv6 next-hop %q while extended-next-hop-encoding is disabled", peerName, r.GetAddress(), r.GetPrefixLength(), r.GetNextHopIpv6Address())
	}

	t.Logf("RT-1.27.25: Re-enable extended-next-hop-encoding for IPV4_UNICAST on both DUT neighbor ap3-v6 (%s) and ATE port-3 (%s), reset the session, and verify route and next-hop.", atePort3.IPv6, peerName)
	setAP3V6ENH(t, dut, state, true)
	pushAndStartXAFOTG(t, ate, configureXAFOTG(t, ate, true))
	resetAndAwaitAP3V6Session(t, dut)
	verifyDUTLocRIBPrefix(t, dut, xafStaticPrefix, true)
	verifyATEIPv4PrefixOverIPv6(t, ate, peerName, xafStaticPrefix)
}

// cleanupXAFSubtests implements Cleanup for RT-1.27.23 to RT-1.27.25.
func cleanupXAFSubtests(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, state *xafCLIState) {
	t.Helper()
	t.Log("Cleanup for RT-1.27.23 to RT-1.27.25: restoring DUT and ATE baseline state.")

	// 1. Enable DUT port-2 and wait until oper-status is UP.
	enableDUTPort2ForCleanup(t, dut, dut.Port(t, "port2").Name())

	// 2. Set IPV4 STATIC-to-BGP table-connection import-policy back to route-policy-v4
	// (and IPV6 on SamePolicyAttachedToAllAfis devices so route-policy-xaf-v4 has no references).
	// Precondition when running with --test_filter skipping 1.27.1-1.27.22: ensure route-policy-v4
	// exists before referencing it in table-connection import-policy.
	runCleanupStep(t, "ensure route-policy-v4 exists before restoring table-connection", func(tb testing.TB) {
		pdefPath := gnmi.OC().RoutingPolicy().PolicyDefinition(redistributeStaticPolicyNameV4)
		existing, present := gnmi.Lookup(tb, dut, pdefPath.Config()).Val()
		if !present || existing == nil || len(existing.GetOrCreateStatementMap().Values()) == 0 {
			pdef := (&oc.Root{}).GetOrCreateRoutingPolicy().GetOrCreatePolicyDefinition(redistributeStaticPolicyNameV4)
			stmt, err := pdef.AppendNewStatement(policyStatementNameV4)
			if err != nil {
				tb.Fatalf("AppendNewStatement(%q) failed: %v", policyStatementNameV4, err)
			}
			stmt.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_REJECT_ROUTE)
			gnmi.Replace(tb, dut, pdefPath.Config(), pdef)
		}
	})
	runCleanupStep(t, "restore STATIC-to-BGP table-connection import-policy to route-policy-v4", func(tb testing.TB) {
		setStaticToBGPImportPolicy(tb, dut, redistributeStaticPolicyNameV4)
	})

	// 3. Delete static route 198.51.100.0/24, route-policy-xaf-v4, and prefix-set-xaf-v4.
	b := &gnmi.SetBatch{}
	if _, err := cfgplugins.NewStaticRouteCfg(b, &cfgplugins.StaticRouteCfg{
		NetworkInstance:   deviations.DefaultNetworkInstance(dut),
		Prefix:            xafStaticPrefix,
		RemoveStaticRoute: true,
	}, dut); err != nil {
		t.Errorf("Cleanup: NewStaticRouteCfg(%s, remove=true) failed: %v", xafStaticPrefix, err)
	} else {
		setForCleanup(t, dut, b, "delete static route "+xafStaticPrefix)
	}

	b = &gnmi.SetBatch{}
	gnmi.BatchDelete(b, gnmi.OC().RoutingPolicy().PolicyDefinition(xafPolicyName).Config())
	setForCleanup(t, dut, b, "delete route-policy "+xafPolicyName)

	b = &gnmi.SetBatch{}
	gnmi.BatchDelete(b, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet(xafPrefixSetName).Config())
	setForCleanup(t, dut, b, "delete prefix-set "+xafPrefixSetName)

	// 4. Remove IPV4_UNICAST from ap3-v6 on DUT and ATE, reset ap3-v6, and wait for all BGP sessions ESTABLISHED.
	if state.ciscoENHSuppressed {
		runCleanupStep(t, "clear Cisco extended-nexthop-encoding suppression on "+atePort3.IPv6, func(tb testing.TB) {
			ciscoAP3V6ENHCLI(tb, dut, true)
		})
		state.ciscoENHSuppressed = false
	}
	nbrPath := dutBGPPath(dut).Neighbor(atePort3.IPv6)
	if dut.Vendor() == ondatra.JUNIPER && state.juniperCLITouched {
		cliForCleanup(t, dut, fmt.Sprintf(juniperDeleteNeighborTmpl, peerGroupName, atePort3.IPv6), "delete juniper CLI BGP neighbor "+atePort3.IPv6)
		state.juniperCLITouched = false
		state.juniperLocalIPv4Set = false

		b = &gnmi.SetBatch{}
		gnmi.BatchDelete(b, nbrPath.Config())
		setForCleanup(t, dut, b, "delete OpenConfig BGP neighbor "+atePort3.IPv6)

		b = &gnmi.SetBatch{}
		gnmi.BatchReplace(b, nbrPath.Config(), populateBaselineAP3V6Neighbor(&oc.NetworkInstance_Protocol_Bgp{}))
		setForCleanup(t, dut, b, "restore baseline OpenConfig BGP neighbor "+atePort3.IPv6)
	} else {
		b = &gnmi.SetBatch{}
		gnmi.BatchDelete(b, nbrPath.AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Config())
		setForCleanup(t, dut, b, "delete IPV4_UNICAST from DUT neighbor "+atePort3.IPv6)
	}

	baselineOTG := configureOTG(t, ate)
	runCleanupStep(t, "restore baseline OTG config and start protocols", func(tb testing.TB) {
		ate.OTG().PushConfig(tb, baselineOTG)
		ate.OTG().StartProtocols(tb)
	})

	b = &gnmi.SetBatch{}
	gnmi.BatchReplace(b, nbrPath.Enabled().Config(), false)
	setForCleanup(t, dut, b, "disable DUT neighbor "+atePort3.IPv6+" for session reset")

	runCleanupStep(t, "wait for DUT neighbor "+atePort3.IPv6+" to leave ESTABLISHED", func(tb testing.TB) {
		if _, ok := gnmi.Watch(tb, dut, nbrPath.SessionState().State(), xafStateTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := v.Val()
			return !present || state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(tb); !ok {
			t.Errorf("Cleanup: DUT neighbor %s remained ESTABLISHED after %v", atePort3.IPv6, xafStateTimeout)
		}
	})

	b = &gnmi.SetBatch{}
	gnmi.BatchReplace(b, nbrPath.Enabled().Config(), true)
	setForCleanup(t, dut, b, "re-enable DUT neighbor "+atePort3.IPv6)

	runCleanupStep(t, "wait for all 4 DUT BGP sessions to reach ESTABLISHED", func(tb testing.TB) {
		if notEst := watchAllBGPSessionsEstablished(tb, dut); len(notEst) > 0 {
			t.Errorf("Cleanup: DUT BGP sessions not ESTABLISHED within %v: %s", xafSessionTimeout, strings.Join(notEst, "; "))
		}
	})
}

func enableDUTPort2ForCleanup(t *testing.T, dut *ondatra.DUTDevice, port2Name string) {
	t.Helper()
	b := &gnmi.SetBatch{}
	gnmi.BatchReplace(b, gnmi.OC().Interface(port2Name).Enabled().Config(), true)
	setForCleanup(t, dut, b, "enable DUT port-2 ("+port2Name+")")
	runCleanupStep(t, "wait for DUT port-2 ("+port2Name+") oper-status UP", func(tb testing.TB) {
		if _, ok := gnmi.Watch(tb, dut, gnmi.OC().Interface(port2Name).OperStatus().State(), xafStateTimeout, func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
			s, present := v.Val()
			return present && s == oc.Interface_OperStatus_UP
		}).Await(tb); !ok {
			t.Errorf("Cleanup: DUT port-2 (%s) oper-status did not reach UP within %v", port2Name, xafStateTimeout)
		}
	})
}

func setForCleanup(t *testing.T, dut *ondatra.DUTDevice, b *gnmi.SetBatch, step string) {
	t.Helper()
	if msg := testt.CaptureFatal(t, func(tb testing.TB) { b.Set(tb, dut) }); msg != nil {
		t.Errorf("Cleanup: %s failed: %s", step, *msg)
	}
}

func cliForCleanup(t *testing.T, dut *ondatra.DUTDevice, cli, step string) {
	t.Helper()
	if msg := testt.CaptureFatal(t, func(tb testing.TB) { helpers.GnmiCLIConfig(tb, dut, cli) }); msg != nil {
		t.Errorf("Cleanup: %s failed: %s", step, *msg)
	}
}

func runCleanupStep(t *testing.T, step string, fn func(testing.TB)) {
	t.Helper()
	if msg := testt.CaptureFatal(t, fn); msg != nil {
		t.Errorf("Cleanup: %s failed: %s", step, *msg)
	}
}

func configureXAFStaticRoute(t *testing.T, dut *ondatra.DUTDevice, remove bool) {
	t.Helper()
	b := &gnmi.SetBatch{}
	cfg := &cfgplugins.StaticRouteCfg{
		NetworkInstance:   deviations.DefaultNetworkInstance(dut),
		Prefix:            xafStaticPrefix,
		RemoveStaticRoute: remove,
	}
	if !remove {
		cfg.NextHops = map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{
			"0": oc.UnionString(atePort2.IPv6),
		}
	}
	if _, err := cfgplugins.NewStaticRouteCfg(b, cfg, dut); err != nil {
		t.Fatalf("NewStaticRouteCfg(%s, remove=%t) failed: %v", xafStaticPrefix, remove, err)
	}
	b.Set(t, dut)
}

func configureXAFPolicyAndTableConnection(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	rp := (&oc.Root{}).GetOrCreateRoutingPolicy()
	ps := rp.GetOrCreateDefinedSets().GetOrCreatePrefixSet(xafPrefixSetName)
	ps.GetOrCreatePrefix(xafStaticPrefix, "exact")
	if !deviations.SkipPrefixSetMode(dut) {
		ps.SetMode(oc.PrefixSet_Mode_IPV4)
	}
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().DefinedSets().PrefixSet(xafPrefixSetName).Config(), ps)

	pdef := rp.GetOrCreatePolicyDefinition(xafPolicyName)
	stmt, err := pdef.AppendNewStatement(xafPolicyStatementName)
	if err != nil {
		t.Fatalf("AppendNewStatement(%q) failed: %v", xafPolicyStatementName, err)
	}
	cond := stmt.GetOrCreateConditions().GetOrCreateMatchPrefixSet()
	cond.SetPrefixSet(xafPrefixSetName)
	cond.SetMatchSetOptions(oc.RoutingPolicy_MatchSetOptionsRestrictedType_ANY)
	stmt.GetOrCreateActions().SetPolicyResult(oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(xafPolicyName).Config(), pdef)

	setStaticToBGPImportPolicy(t, dut, xafPolicyName)
}

func setStaticToBGPImportPolicy(t testing.TB, dut *ondatra.DUTDevice, policyName string) {
	t.Helper()
	niName := deviations.DefaultNetworkInstance(dut)
	niPath := gnmi.OC().NetworkInstance(niName)
	ni := (&oc.Root{}).GetOrCreateNetworkInstance(niName)

	tcV4Path := niPath.TableConnection(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		oc.Types_ADDRESS_FAMILY_IPV4,
	)
	tcV4 := ni.GetOrCreateTableConnection(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		oc.Types_ADDRESS_FAMILY_IPV4,
	)
	tcV4.SetImportPolicy([]string{policyName})
	if !deviations.SkipSettingDisableMetricPropagation(dut) {
		tcV4.SetDisableMetricPropagation(true)
	}

	if deviations.EnableTableConnections(dut) {
		// When updating table-connections in place (to preserve native admin-state), delete any
		// existing import-policy leaf-list first so the new policy replaces rather than appends.
		if gnmi.Lookup(t, dut, tcV4Path.ImportPolicy().Config()).IsPresent() {
			gnmi.Delete(t, dut, tcV4Path.ImportPolicy().Config())
		}
		fptest.ConfigEnableTbNative(t, dut)
		gnmi.Update(t, dut, tcV4Path.Config(), tcV4)
		return
	}

	b := &gnmi.SetBatch{}
	gnmi.BatchReplace(b, tcV4Path.Config(), tcV4)
	if deviations.SamePolicyAttachedToAllAfis(dut) {
		tcV6Path := niPath.TableConnection(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			oc.Types_ADDRESS_FAMILY_IPV6,
		)
		tcV6 := ni.GetOrCreateTableConnection(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC,
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			oc.Types_ADDRESS_FAMILY_IPV6,
		)
		tcV6.SetImportPolicy([]string{policyName})
		if !deviations.SkipSettingDisableMetricPropagation(dut) {
			tcV6.SetDisableMetricPropagation(true)
		}
		gnmi.BatchReplace(b, tcV6Path.Config(), tcV6)
	}
	b.Set(t, dut)
}

func ciscoAP3V6ENHCLI(t testing.TB, dut *ondatra.DUTDevice, enabled bool) {
	t.Helper()
	cmd := "capability suppress extended-nexthop-encoding"
	if enabled {
		cmd = "no " + cmd
	}
	helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("router bgp %d instance %s\n neighbor %s\n  %s\n", dutAsn, dutBGPInstanceName(dut), atePort3.IPv6, cmd))
}

func juniperLocalIPv4(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	lb := netutil.LoopbackInterface(t, dut, 0)
	var addrs []*ygnmi.Value[*oc.Interface_Subinterface_Ipv4_Address]
	if msg := testt.CaptureFatal(t, func(tb testing.TB) {
		addrs = gnmi.LookupAll(tb, dut, gnmi.OC().Interface(lb).Subinterface(0).Ipv4().AddressAny().State())
	}); msg != nil {
		t.Logf("juniperLocalIPv4(%s): %s", lb, *msg)
	}
	for _, v := range addrs {
		a, ok := v.Val()
		if !ok || a == nil {
			continue
		}
		if addr, err := netip.ParseAddr(a.GetIp()); err == nil && addr.Is4() && !addr.IsLoopback() {
			return addr.String()
		}
	}
	return dutPort1.IPv4
}

func configureDUTAP3V6IPv4UnicastENH(t *testing.T, dut *ondatra.DUTDevice, state *xafCLIState) {
	t.Helper()
	af := (&oc.NetworkInstance_Protocol_Bgp_Neighbor{}).GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	af.SetEnabled(true)
	if !deviations.BGPGlobalExtendedNextHopEncodingUnsupported(dut) {
		af.GetOrCreateIpv4Unicast().SetExtendedNextHopEncoding(true)
	}
	policy := af.GetOrCreateApplyPolicy()
	policy.SetImportPolicy([]string{xafPermitAllPolicy})
	policy.SetExportPolicy([]string{xafPermitAllPolicy})
	gnmi.Replace(t, dut, dutBGPPath(dut).Neighbor(atePort3.IPv6).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Config(), af)
	if deviations.BGPGlobalExtendedNextHopEncodingUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			ciscoAP3V6ENHCLI(t, dut, true)
			state.ciscoENHSuppressed = false
		default:
			t.Fatalf("Unsupported vendor %s for deviation 'BGPGlobalExtendedNextHopEncodingUnsupported'", dut.Vendor())
		}
	}
}

func setAP3V6ENH(t *testing.T, dut *ondatra.DUTDevice, state *xafCLIState, enabled bool) {
	t.Helper()
	if deviations.BGPGlobalExtendedNextHopEncodingUnsupported(dut) {
		switch dut.Vendor() {
		case ondatra.CISCO:
			ciscoAP3V6ENHCLI(t, dut, enabled)
			state.ciscoENHSuppressed = !enabled
		default:
			t.Fatalf("Unsupported vendor %s for deviation 'BGPGlobalExtendedNextHopEncodingUnsupported'", dut.Vendor())
		}
		return
	}
	enhPath := dutBGPPath(dut).Neighbor(atePort3.IPv6).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Ipv4Unicast().ExtendedNextHopEncoding()
	if dut.Vendor() == ondatra.JUNIPER {
		if !enabled {
			state.juniperCLITouched = true
			state.juniperLocalIPv4Set = true
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf(juniperSetLocalIPv4Tmpl, peerGroupName, atePort3.IPv6, juniperLocalIPv4(t, dut)))
		} else if state.juniperLocalIPv4Set {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf(juniperDeleteLocalIPv4Tmpl, peerGroupName, atePort3.IPv6))
			state.juniperLocalIPv4Set = false
		}
	}
	gnmi.Replace(t, dut, enhPath.Config(), enabled)
}

func configureXAFOTG(t *testing.T, ate *ondatra.ATEDevice, enableENH bool) gosnappi.Config {
	t.Helper()
	otgConfig := configureOTG(t, ate)

	peerName := atePort3.Name + ".BGP6.peer"
	var ap3Peer gosnappi.BgpV6Peer
	for _, dev := range otgConfig.Devices().Items() {
		if dev.Name() != atePort3.Name {
			continue
		}
		for _, ipv6Intf := range dev.Bgp().Ipv6Interfaces().Items() {
			for _, p := range ipv6Intf.Peers().Items() {
				if p.Name() == peerName {
					ap3Peer = p
					break
				}
			}
		}
	}
	if ap3Peer == nil {
		t.Fatalf("OTG BGPv6 peer %q not found in baseline OTG config", peerName)
	}
	ap3Peer.Capability().SetIpv4Unicast(true).SetIpv6Unicast(true).SetExtendedNextHopEncoding(enableENH)
	ap3Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true).SetUnicastIpv6Prefix(true)

	otgConfig.Flows().Clear()
	flow := otgConfig.Flows().Add().SetName(xafFlowName)
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().
		SetTxNames([]string{atePort3.Name + ".IPv4"}).
		SetRxNames([]string{atePort2.Name + ".IPv4"})
	flow.Rate().SetPps(xafTrafficPPS)
	flow.Duration().FixedPackets().SetPackets(xafTrafficPackets)
	flow.Size().SetFixed(xafFrameSize)
	flow.Packet().Add().Ethernet().Src().SetValue(atePort3.MAC)
	v4 := flow.Packet().Add().Ipv4()
	v4.Src().SetValue(atePort3.IPv4)
	v4.Dst().SetValue(xafTrafficDst)

	return otgConfig
}

func resetAP3V6Neighbor(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	nbr := dutBGPPath(dut).Neighbor(atePort3.IPv6)
	gnmi.Replace(t, dut, nbr.Enabled().Config(), false)
	defer gnmi.Replace(t, dut, nbr.Enabled().Config(), true)
	if _, ok := gnmi.Watch(t, dut, nbr.SessionState().State(), xafStateTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		state, present := v.Val()
		return !present || state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
	}).Await(t); !ok {
		t.Errorf("DUT neighbor %s: session remained ESTABLISHED %v after disabling neighbor", atePort3.IPv6, xafStateTimeout)
	}
}

func awaitNeighborEstablished(t *testing.T, dut *ondatra.DUTDevice, neighbor string) {
	t.Helper()
	nbr := dutBGPPath(dut).Neighbor(neighbor)
	last, ok := gnmi.Watch(t, dut, nbr.SessionState().State(), xafSessionTimeout, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		state, present := v.Val()
		return present && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
	}).Await(t)
	if !ok {
		var got oc.E_Bgp_Neighbor_SessionState
		if last != nil {
			got, _ = last.Val()
		}
		t.Errorf("DUT neighbor %s session-state %v after %v, want ESTABLISHED", neighbor, got, xafSessionTimeout)
	}
}

func resetAndAwaitAP3V6Session(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	resetAP3V6Neighbor(t, dut)
	awaitNeighborEstablished(t, dut, atePort3.IPv6)

	activePath := dutBGPPath(dut).Neighbor(atePort3.IPv6).AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Active().State()
	if _, ok := gnmi.Watch(t, dut, activePath, xafStateTimeout, func(v *ygnmi.Value[bool]) bool {
		active, present := v.Val()
		return present && active
	}).Await(t); !ok {
		t.Errorf("DUT neighbor %s IPV4_UNICAST afi-safi did not become active within %v", atePort3.IPv6, xafStateTimeout)
	}

	if notEst := watchAllBGPSessionsEstablished(t, dut); len(notEst) > 0 {
		t.Fatalf("DUT BGP sessions not ESTABLISHED within %v: %s", xafSessionTimeout, strings.Join(notEst, "; "))
	}
}

func watchAllBGPSessionsEstablished(t testing.TB, dut *ondatra.DUTDevice) []string {
	t.Helper()
	neighbors := []string{atePort1.IPv4, atePort1.IPv6, atePort3.IPv4, atePort3.IPv6}
	deadline := time.Now().Add(xafSessionTimeout)
	var notEstablished []string
	for _, nbr := range neighbors {
		q := dutBGPPath(dut).Neighbor(nbr).SessionState().State()
		remaining := time.Until(deadline)
		if remaining > 0 {
			last, ok := gnmi.Watch(t, dut, q, remaining, func(v *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
				s, present := v.Val()
				return present && s == oc.Bgp_Neighbor_SessionState_ESTABLISHED
			}).Await(t)
			if !ok {
				var got oc.E_Bgp_Neighbor_SessionState
				if last != nil {
					got, _ = last.Val()
				}
				notEstablished = append(notEstablished, fmt.Sprintf("%s (%v)", nbr, got))
			}
			continue
		}
		got, present := gnmi.Lookup(t, dut, q).Val()
		if !present || got != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
			notEstablished = append(notEstablished, fmt.Sprintf("%s (%v)", nbr, got))
		}
	}
	return notEstablished
}

func awaitDUTPortOperStatus(t *testing.T, dut *ondatra.DUTDevice, portName string, want oc.E_Interface_OperStatus) {
	t.Helper()
	last, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(portName).OperStatus().State(), xafStateTimeout, func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		s, present := v.Val()
		return present && s == want
	}).Await(t)
	if !ok {
		var got oc.E_Interface_OperStatus
		if last != nil {
			got, _ = last.Val()
		}
		t.Fatalf("DUT port %s oper-status %v after %v, want %v", portName, got, xafStateTimeout, want)
	}
}

func verifyDUTLocRIBPrefix(t *testing.T, dut *ondatra.DUTDevice, prefix string, wantPresent bool) {
	t.Helper()
	if deviations.BGPRibOcPathUnsupported(dut) {
		t.Logf("Skipping DUT BGP Loc-RIB OC path verification for %s because BGPRibOcPathUnsupported is set.", prefix)
		return
	}
	locRibPath := dutBGPPath(dut).Rib().AfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Ipv4Unicast().LocRib().State()
	_, ok := gnmi.Watch(t, dut, locRibPath, xafRouteTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Protocol_Bgp_Rib_AfiSafi_Ipv4Unicast_LocRib]) bool {
		locRib, present := v.Val()
		found := false
		if present && locRib != nil {
			for _, route := range locRib.Route {
				if samePrefix(route.GetPrefix(), prefix) {
					found = true
					break
				}
			}
		}
		return found == wantPresent
	}).Await(t)
	if !ok {
		if wantPresent {
			t.Errorf("DUT IPV4_UNICAST Loc-RIB does not contain %s after %v", prefix, xafRouteTimeout)
		} else {
			t.Errorf("DUT IPV4_UNICAST Loc-RIB still contains %s after %v", prefix, xafRouteTimeout)
		}
	}
}

func verifyATEIPv4PrefixOverIPv6(t *testing.T, ate *ondatra.ATEDevice, peerName, prefix string) {
	t.Helper()
	got := "prefix not received"
	q := gnmi.OTG().BgpPeer(peerName).UnicastIpv4PrefixAny().State()
	_, ok := gnmi.WatchAll(t, ate.OTG(), q, xafRouteTimeout, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
		r, present := v.Val()
		if !present || r == nil || !samePrefix(fmt.Sprintf("%s/%d", r.GetAddress(), r.GetPrefixLength()), prefix) {
			return false
		}
		nh := r.GetNextHopIpv6Address()
		got = fmt.Sprintf("next-hop IPv6 %q, IPv4 %q", nh, r.GetNextHopIpv4Address())
		return sameAddr(nh, dutPort3.IPv6) || sameAddr(nh, atePort2.IPv6)
	}).Await(t)
	if !ok {
		t.Errorf("ATE peer %s route %s: got %s, want IPv6 next-hop %s or %s", peerName, prefix, got, dutPort3.IPv6, atePort2.IPv6)
	}
}

func verifyATEPrefixWithdrawn(t *testing.T, ate *ondatra.ATEDevice, peerName, prefix string) {
	t.Helper()
	anyQuery := gnmi.OTG().BgpPeer(peerName).UnicastIpv4PrefixAny().State()
	for _, entry := range gnmi.LookupAll(t, ate.OTG(), anyQuery) {
		r, present := entry.Val()
		if !present || r == nil || !samePrefix(fmt.Sprintf("%s/%d", r.GetAddress(), r.GetPrefixLength()), prefix) {
			continue
		}
		keyed := gnmi.OTG().BgpPeer(peerName).UnicastIpv4Prefix(r.GetAddress(), r.GetPrefixLength(), r.GetOrigin(), r.GetPathId()).State()
		if _, ok := gnmi.Watch(t, ate.OTG(), keyed, xafRouteTimeout, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
			return !v.IsPresent()
		}).Await(t); !ok {
			t.Errorf("ATE peer %s still has route %s after %v", peerName, prefix, xafRouteTimeout)
			return
		}
	}
	for _, entry := range gnmi.LookupAll(t, ate.OTG(), anyQuery) {
		r, present := entry.Val()
		if present && r != nil && samePrefix(fmt.Sprintf("%s/%d", r.GetAddress(), r.GetPrefixLength()), prefix) {
			keyed := gnmi.OTG().BgpPeer(peerName).UnicastIpv4Prefix(r.GetAddress(), r.GetPrefixLength(), r.GetOrigin(), r.GetPathId()).State()
			if _, ok := gnmi.Watch(t, ate.OTG(), keyed, xafRouteTimeout, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
				return !v.IsPresent()
			}).Await(t); !ok {
				t.Errorf("ATE peer %s still has route %s after %v", peerName, prefix, xafRouteTimeout)
				return
			}
		}
	}
}

// hasIPv6NextHop reports whether an OTG IPv4 route entry carries any IPv6
// next-hop, including an IPv4-mapped IPv6 address.
func hasIPv6NextHop(r *otgtelemetry.BgpPeer_UnicastIpv4Prefix) bool {
	addr, err := netip.ParseAddr(r.GetNextHopIpv6Address())
	return err == nil && addr.Is6() && !addr.IsUnspecified()
}

type xafFlowCounter struct {
	outPkts uint64
	inPkts  uint64
}

type xafFlowOutWatch struct {
	before     xafFlowCounter
	outCleared bool
	watcher    *gnmi.Watcher[uint64]
}

func xafFlowCounters(t *testing.T, ate *ondatra.ATEDevice, flow string) xafFlowCounter {
	t.Helper()
	if c, ok := gnmi.Lookup(t, ate.OTG(), gnmi.OTG().Flow(flow).Counters().State()).Val(); ok {
		return xafFlowCounter{outPkts: c.GetOutPkts(), inPkts: c.GetInPkts()}
	}
	return xafFlowCounter{}
}

func startXAFFlowOutWatch(t *testing.T, ate *ondatra.ATEDevice, flow string, before xafFlowCounter) *xafFlowOutWatch {
	t.Helper()
	w := &xafFlowOutWatch{before: before}
	w.watcher = gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flow).Counters().OutPkts().State(), 2*xafFlowTimeout, func(v *ygnmi.Value[uint64]) bool {
		count, present := v.Val()
		if !present {
			return false
		}
		if before.outPkts > 0 && count < before.outPkts {
			w.outCleared = true
		}
		baseOut := before.outPkts
		if w.outCleared {
			baseOut = 0
		}
		return count >= baseOut && count-baseOut >= xafTrafficPackets
	})
	return w
}

func stopXAFFlow(t testing.TB, ate *ondatra.ATEDevice, flow string) {
	t.Helper()
	otgClient := ate.OTG()
	stopCS := gosnappi.NewControlState()
	stopCS.Traffic().FlowTransmit().SetFlowNames([]string{flow}).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
	otgClient.SetControlState(t, stopCS)
	if _, ok := gnmi.Watch(t, otgClient, gnmi.OTG().Flow(flow).Transmit().State(), xafCounterTimeout, func(v *ygnmi.Value[bool]) bool {
		tx, present := v.Val()
		return present && !tx
	}).Await(t); !ok {
		t.Logf("Flow %s transmit state did not become false within %v after STOP", flow, xafCounterTimeout)
	}
}

func verifyXAFTraffic(t *testing.T, ate *ondatra.ATEDevice, otgConfig gosnappi.Config) {
	t.Helper()
	otgClient := ate.OTG()
	rxPort := ate.Port(t, "port2").ID()
	before := xafInFrames(t, ate)
	if _, ok := before[rxPort]; !ok {
		t.Fatalf("ATE port %s is missing from OTG port counters", rxPort)
	}
	beforeFlow := xafFlowCounters(t, ate, xafFlowName)
	outWatch := startXAFFlowOutWatch(t, ate, xafFlowName, beforeFlow)
	defer outWatch.watcher.Cancel()

	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetFlowNames([]string{xafFlowName}).SetState(gosnappi.StateTrafficFlowTransmitState.START)
	otgClient.SetControlState(t, cs)
	stopped := false
	defer func() {
		if !stopped {
			if msg := testt.CaptureFatal(t, func(tb testing.TB) {
				stopXAFFlow(tb, ate, xafFlowName)
			}); msg != nil {
				t.Logf("Cleanup stopXAFFlow(%s): %s", xafFlowName, *msg)
			}
		}
	}()
	baseline := xafTrafficBaseline(t, ate, []string{rxPort}, before)

	tx, rx := xafFlowStats(t, ate, xafFlowName, outWatch)
	otgutils.LogFlowMetrics(t, otgClient, otgConfig)
	if tx == 0 {
		t.Errorf("Flow %s sent no packets", xafFlowName)
		return
	}
	if rx > tx {
		t.Errorf("Flow %s received more packets than transmitted: tx=%d rx=%d", xafFlowName, tx, rx)
	} else {
		lossPct := 100 * float64(tx-rx) / float64(tx)
		if lossPct >= xafMaxLossPct {
			t.Errorf("Flow %s loss %.2f%% (sent %d, received %d), want < %.0f%%", xafFlowName, lossPct, tx, rx, xafMaxLossPct)
		} else {
			t.Logf("Flow %s loss %.2f%% (sent %d, received %d)", xafFlowName, lossPct, tx, rx)
		}
	}

	minWant := uint64(math.Ceil(float64(tx) * xafMinRxPct / 100.0))
	increase := xafAwaitInFramesIncrease(t, ate, []string{rxPort}, baseline, rx, minWant)
	stopXAFFlow(t, ate, xafFlowName)
	stopped = true
	gotRxPct := 100 * float64(increase[rxPort]) / float64(tx)
	if gotRxPct < xafMinRxPct {
		t.Errorf("ATE port-2 (%s) received %d frames (%.2f%% of %d sent packets), want >= %.0f%%", rxPort, increase[rxPort], gotRxPct, tx, xafMinRxPct)
	} else {
		t.Logf("ATE port-2 (%s) received %d frames (%.2f%% of %d sent packets)", rxPort, increase[rxPort], gotRxPct, tx)
	}
}

func xafFlowStats(t *testing.T, ate *ondatra.ATEDevice, flow string, outWatch *xafFlowOutWatch) (tx, rx uint64) {
	t.Helper()
	otgClient := ate.OTG()
	f := gnmi.OTG().Flow(flow)
	before := outWatch.before
	sent, ok := outWatch.watcher.Await(t)
	outCleared := outWatch.outCleared
	if sent != nil {
		if rawTx, present := sent.Val(); present {
			if rawTx < before.outPkts {
				outCleared = true
			}
			baseOut := before.outPkts
			if outCleared {
				baseOut = 0
			}
			if rawTx >= baseOut {
				tx = rawTx - baseOut
			}
		}
	}
	if !ok {
		t.Errorf("Flow %s sent %d packets within %v, want %d", flow, tx, 2*xafFlowTimeout, xafTrafficPackets)
	}
	if _, ok := gnmi.Watch(t, otgClient, f.Transmit().State(), xafCounterTimeout, func(v *ygnmi.Value[bool]) bool {
		transmit, present := v.Val()
		return present && !transmit
	}).Await(t); !ok {
		t.Errorf("Flow %s did not stop within %v", flow, xafCounterTimeout)
	}
	inCleared := outCleared
	received, _ := gnmi.Watch(t, otgClient, f.Counters().InPkts().State(), xafRxSettleTimeout, func(v *ygnmi.Value[uint64]) bool {
		count, present := v.Val()
		if !present {
			return false
		}
		if before.inPkts > 0 && count < before.inPkts {
			inCleared = true
		}
		baseIn := before.inPkts
		if inCleared {
			baseIn = 0
		}
		return count >= baseIn && count-baseIn >= tx
	}).Await(t)
	if received != nil {
		if rawRx, present := received.Val(); present {
			baseIn := before.inPkts
			if inCleared || rawRx < baseIn {
				baseIn = 0
			}
			rx = rawRx - baseIn
		}
	}
	return tx, rx
}

func xafInFramesQuery() ygnmi.WildcardQuery[uint64] {
	return gnmi.OTG().PortAny().Counters().InFrames().State()
}

func xafCounterPort(v *ygnmi.Value[uint64]) string {
	for _, e := range v.Path.GetElem() {
		if e.GetName() == "port" {
			return e.GetKey()["name"]
		}
	}
	return ""
}

func xafInFrames(t *testing.T, ate *ondatra.ATEDevice) map[string]uint64 {
	t.Helper()
	counters := make(map[string]uint64)
	for _, v := range gnmi.LookupAll(t, ate.OTG(), xafInFramesQuery()) {
		if count, present := v.Val(); present {
			counters[xafCounterPort(v)] = count
		}
	}
	return counters
}

func xafTrafficBaseline(t *testing.T, ate *ondatra.ATEDevice, ports []string, before map[string]uint64) map[string]uint64 {
	t.Helper()
	now := make(map[string]uint64)
	cleared := false
	_, ok := gnmi.WatchAll(t, ate.OTG(), xafInFramesQuery(), xafFlowTimeout, func(v *ygnmi.Value[uint64]) bool {
		count, present := v.Val()
		port := xafCounterPort(v)
		if !present || !slices.Contains(ports, port) {
			return false
		}
		if count < before[port] {
			cleared = true
			return true
		}
		now[port] = count
		var total uint64
		for p, n := range now {
			total += n - before[p]
		}
		return total >= xafTrafficPPS
	}).Await(t)
	if cleared {
		t.Log("ATE cleared its port counters on traffic start; counting received frames from 0.")
		return make(map[string]uint64)
	}
	if !ok {
		t.Errorf("ATE ports %v: in-frames counters did not grow by %d within %v after traffic start", ports, xafTrafficPPS, xafFlowTimeout)
	}
	return before
}

// xafAwaitInFramesIncrease waits up to xafCounterTimeout for the in-frames
// counters of ports to reach at least min(rx, minWant) above baseline. When
// rx is higher than the observed total (for example due to brief port-counter
// lag or a few pre-run control-plane frames in baseline), it allows up to
// xafPortSettleTimeout to catch up to rx without failing on minor skew; the
// caller enforces the strict >= xafMinRxPct threshold.
func xafAwaitInFramesIncrease(t *testing.T, ate *ondatra.ATEDevice, ports []string, baseline map[string]uint64, rx, minWant uint64) map[string]uint64 {
	t.Helper()
	now := make(map[string]uint64, len(ports))
	increase := make(map[string]uint64, len(ports))
	var total uint64
	allRead := false
	update := func(v *ygnmi.Value[uint64]) bool {
		count, present := v.Val()
		if !present {
			return false
		}
		now[xafCounterPort(v)] = count
		total = 0
		allRead = false
		for _, port := range ports {
			current, read := now[port]
			if !read {
				return false
			}
			increase[port] = 0
			if current > baseline[port] {
				increase[port] = current - baseline[port]
			}
			total += increase[port]
		}
		allRead = true
		return true
	}
	target := min(rx, minWant)
	gnmi.WatchAll(t, ate.OTG(), xafInFramesQuery(), xafCounterTimeout, func(v *ygnmi.Value[uint64]) bool {
		return update(v) && total >= target
	}).Await(t)
	if allRead && total >= target && total < rx {
		gnmi.WatchAll(t, ate.OTG(), xafInFramesQuery(), xafPortSettleTimeout, func(v *ygnmi.Value[uint64]) bool {
			return update(v) && total >= rx
		}).Await(t)
	}
	if !allRead {
		t.Logf("ATE ports %v: did not receive in-frames counters for all ports within %v (observed %v)", ports, xafCounterTimeout, increase)
	}
	return increase
}

func samePrefix(a, b string) bool {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)
	return errA == nil && errB == nil && pa.Masked() == pb.Masked()
}

func sameAddr(a, b string) bool {
	pa, errA := netip.ParseAddr(a)
	pb, errB := netip.ParseAddr(b)
	return errA == nil && errB == nil && pa == pb
}
