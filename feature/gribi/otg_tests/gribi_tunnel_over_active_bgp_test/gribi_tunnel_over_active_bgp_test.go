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

package gribi_tunnel_over_active_bgp_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/helpers"
	otghelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	spb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	dutAS                  = 65536
	ateASNative            = 65537
	ateASTunnelPrimary     = 65538
	ateASTunnelBackup      = 65539
	routeCount             = 500
	flowRate               = 5000
	frameSize              = 512
	sourcePortStart        = 49152
	sourcePortCount        = 10000
	destinationPort        = 50000
	trafficProgressTimeout = 30 * time.Second
	trafficStoppedTimeout  = 15 * time.Second
	steadyStateDuration    = 75 * time.Second
	bgpPrefixChangeTimeout = 30 * time.Second
	bgpConvergenceTimeout  = 2 * time.Minute
	stabilityWatchTimeout  = 24 * time.Hour
	gribiHealthTimeout     = time.Minute
	gribiProgrammingBudget = 10 * time.Second
	gribiAckTimeout        = gribiProgrammingBudget + 20*time.Second
	transitionWindow       = 10 * time.Second
	ecmpShareMin           = 0.45
	ecmpShareMax           = 0.55
	// maxTransitionLostFrames is the number of frames sent in 1 second at flowRate.
	maxTransitionLostFrames = flowRate
	bgpRouterID             = "192.0.2.1"
	externalRouteDistance   = 200
	acceptAllPolicy         = "ACCEPT_ALL"
	groupA4Name             = "GroupA-v4"
	groupA6Name             = "GroupA-v6"
	groupB4Name             = "GroupB-v4"
	groupB6Name             = "GroupB-v6"
	groupA4Prefix           = "100.64.0.0"
	groupA6Prefix           = "2001:db8:1000::"
	groupB4Prefix           = "100.66.0.0"
	groupB6Prefix           = "2001:db8:2000::"
	groupA4Destination      = "100.64.0.1"
	groupA6Destination      = "2001:db8:1000::1"
	groupB4Destination      = "100.66.0.1"
	groupB6Destination      = "2001:db8:2000::1"
	groupV4DstStep          = "0.0.1.0"
	groupV6DstStep          = "0:0:1::"
	atePort2IPv4            = "192.0.2.6"
	atePort2IPv6            = "2001:db8:2::2"
	atePort3IPv4            = "192.0.2.10"
	atePort3IPv6            = "2001:db8:3::2"
	atePort4IPv4            = "192.0.2.14"
	atePort4IPv6            = "2001:db8:4::2"
	tunnelNHPrimary         = uint64(10)
	tunnelNHBackup          = uint64(11)
	tunnelNHG               = uint64(100)
	tunnelSrc               = "198.51.100.1"
	tunnelDstPrimary        = "198.51.100.10"
	tunnelDstBackup         = "198.51.100.20"
)

var (
	bgpPeers = []struct {
		v4, v6 string
		asn    uint32
	}{
		{atePort2IPv4, atePort2IPv6, ateASNative},
		{atePort3IPv4, atePort3IPv6, ateASTunnelPrimary},
		{atePort4IPv4, atePort4IPv6, ateASTunnelBackup},
	}
	bgpNeighborAddresses = [...]string{
		atePort2IPv4, atePort2IPv6,
		atePort3IPv4, atePort3IPv6,
		atePort4IPv4, atePort4IPv6,
	}
	monitoredProcessCandidates = map[ondatra.Vendor][]string{
		ondatra.ARISTA:  {"Bgp", "IpRib", "Gribi", "Octa", "SandL3Unicast"},
		ondatra.CISCO:   {"emsd", "bgp", "rib_mgr", "fib_mgr"},
		ondatra.JUNIPER: {"rpd", "aftd-chassis", "fpc"},
		ondatra.NOKIA: {
			"sr_engine", "sr_mgmtd", "sr_qos_mgr", "sr_bgp_mgr",
			"sr_net_inst_mgr", "sr_mgmt_server",
		},
	}
	trafficFlowNames = [...]string{"Flow-GroupA-v4", "Flow-GroupA-v6", "Flow-GroupB-v4", "Flow-GroupB-v6"}
	dutPorts         = []attrs.Attributes{
		{Desc: "Traffic Ingress Port 1", IPv4: "192.0.2.1", IPv4Len: 30, IPv6: "2001:db8:1::1", IPv6Len: 126},
		{Desc: "Native BGP Egress Port 2", IPv4: "192.0.2.5", IPv4Len: 30, IPv6: "2001:db8:2::1", IPv6Len: 126},
		{Desc: "Primary Tunnel Egress Port 3", IPv4: "192.0.2.9", IPv4Len: 30, IPv6: "2001:db8:3::1", IPv6Len: 126},
		{Desc: "Secondary Tunnel Egress Port 4", IPv4: "192.0.2.13", IPv4Len: 30, IPv6: "2001:db8:4::1", IPv6Len: 126},
	}
	atePorts = []attrs.Attributes{
		{Name: "port1", MAC: "02:00:01:01:01:01", IPv4: "192.0.2.2", IPv4Len: 30, IPv6: "2001:db8:1::2", IPv6Len: 126},
		{Name: "port2", MAC: "02:00:02:01:01:02", IPv4: atePort2IPv4, IPv4Len: 30, IPv6: atePort2IPv6, IPv6Len: 126},
		{Name: "port3", MAC: "02:00:03:01:01:03", IPv4: atePort3IPv4, IPv4Len: 30, IPv6: atePort3IPv6, IPv6Len: 126},
		{Name: "port4", MAC: "02:00:04:01:01:04", IPv4: atePort4IPv4, IPv4Len: 30, IPv6: atePort4IPv6, IPv6Len: 126},
	}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// restoreConfigOnCleanup snapshots the config at path and registers a cleanup
// that restores it, or deletes it when it did not exist before the test.
func restoreConfigOnCleanup[T any](t *testing.T, dut *ondatra.DUTDevice, path ygnmi.ConfigQuery[T]) {
	t.Helper()
	orig, existed := gnmi.Lookup(t, dut, path).Val()
	t.Cleanup(func() {
		if existed {
			gnmi.Replace(t, dut, path, orig)
		} else {
			gnmi.Delete(t, dut, path)
		}
	})
}

// configureDUT sets up the DUT with default network instance, loopback interface, and BGP neighbors.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	ni := deviations.DefaultNetworkInstance(dut)

	for i, a := range dutPorts {
		p := dut.Port(t, fmt.Sprintf("port%d", i+1))
		intfPath := gnmi.OC().Interface(p.Name())
		restoreConfigOnCleanup(t, dut, intfPath.Description().Config())
		typePath := intfPath.Type().Config()
		if originalType, present := gnmi.Lookup(t, dut, typePath).Val(); present {
			t.Cleanup(func() { gnmi.Replace(t, dut, typePath, originalType) })
		} else {
			t.Logf("Interface %s has no configured type; leaving mandatory ethernet type in place on cleanup", p.Name())
		}
		restoreConfigOnCleanup(t, dut, intfPath.Enabled().Config())
		restoreConfigOnCleanup(t, dut, intfPath.Subinterface(0).Config())
		intf := a.NewOCInterface(p.Name(), dut)
		intf.Enabled = ygot.Bool(true)
		subintf := intf.GetSubinterface(0)
		intf.Subinterface = nil
		intf.Ethernet = nil
		intfBatch := &gnmi.SetBatch{}
		gnmi.BatchUpdate(intfBatch, intfPath.Config(), intf)
		gnmi.BatchReplace(intfBatch, intfPath.Subinterface(0).Config(), subintf)
		intfBatch.Set(t, dut)
		if deviations.ExplicitPortSpeed(dut) {
			restoreConfigOnCleanup(t, dut, intfPath.Ethernet().PortSpeed().Config())
			fptest.SetPortSpeed(t, p)
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			// Registered after the interface cleanup so the NI binding is removed first.
			niIntfPath := gnmi.OC().NetworkInstance(ni).Interface(p.Name() + ".0").Config()
			if _, bound := gnmi.Lookup(t, dut, niIntfPath).Val(); !bound {
				t.Cleanup(func() { gnmi.Delete(t, dut, niIntfPath) })
			}
			fptest.AssignToNetworkInstance(t, dut, p.Name(), ni, 0)
		}
	}

	loopbackName := netutil.LoopbackInterface(t, dut, 0)
	restoreConfigOnCleanup(t, dut, gnmi.OC().Interface(loopbackName).Config())
	loopbackBatch := &gnmi.SetBatch{}
	cfgplugins.ConfigureLoopback(t, dut, cfgplugins.LoopbackConfig{
		Name:      loopbackName,
		IP:        tunnelSrc,
		PrefixLen: 32,
		Enabled:   true,
		Batch:     loopbackBatch,
	})
	loopbackBatch.Set(t, dut)

	// The policy cleanup is registered before the BGP cleanup so that it runs
	// after the BGP config referencing the policy has been deleted.
	policyPath := gnmi.OC().RoutingPolicy().PolicyDefinition(acceptAllPolicy).Config()
	restoreConfigOnCleanup(t, dut, policyPath)
	policy := &oc.RoutingPolicy_PolicyDefinition{Name: ygot.String(acceptAllPolicy)}
	stmt, err := policy.AppendNewStatement("accept_all_stmt")
	if err != nil {
		t.Fatalf("AppendNewStatement(accept_all_stmt): %v", err)
	}
	stmt.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
	gnmi.Replace(t, dut, policyPath, policy)

	bgpName := deviations.DefaultBgpInstanceName(dut)
	bgpPath := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Config()
	t.Cleanup(func() { gnmi.Delete(t, dut, bgpPath) })
	batch := &gnmi.SetBatch{}
	proto := cfgplugins.ConfigureDUTBGP(t, dut, batch, cfgplugins.BGPConfig{
		BGPName:  bgpName,
		Replace:  true,
		DutAS:    dutAS,
		RouterID: bgpRouterID,
	})
	bgp := proto.GetOrCreateBgp()
	cfgplugins.ConfigureGlobal(bgp, dut, cfgplugins.WithExternalRouteDistance(externalRouteDistance))

	for _, nbr := range bgpPeers {
		for _, afi := range []struct {
			address string
			kind    oc.E_BgpTypes_AFI_SAFI_TYPE
		}{
			{nbr.v4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
			{nbr.v6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
		} {
			n := bgp.GetOrCreateNeighbor(afi.address)
			n.Enabled = ygot.Bool(true)
			n.PeerAs = ygot.Uint32(nbr.asn)
			af := n.GetOrCreateAfiSafi(afi.kind)
			af.Enabled = ygot.Bool(true)
			if deviations.RoutePolicyUnderAFIUnsupported(dut) {
				n.GetOrCreateApplyPolicy().SetImportPolicy([]string{acceptAllPolicy})
				n.GetOrCreateApplyPolicy().SetExportPolicy([]string{acceptAllPolicy})
			} else {
				af.GetOrCreateApplyPolicy().SetImportPolicy([]string{acceptAllPolicy})
				af.GetOrCreateApplyPolicy().SetExportPolicy([]string{acceptAllPolicy})
			}
		}
	}
	batch.Set(t, dut)

	if deviations.BgpDistanceOcPathUnsupported(dut) {
		// Registered after the BGP cleanup so it runs while the test BGP instance still exists.
		t.Cleanup(func() {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("router bgp %d\nno distance bgp\n", dutAS))
		})
		helpers.GnmiCLIConfig(t, dut, fmt.Sprintf(
			"router bgp %d\ndistance bgp %d %d %d\n",
			dutAS, externalRouteDistance, externalRouteDistance, externalRouteDistance,
		))
	}
}

// configureATE sets up the ATE with devices, BGP peers, and traffic flows.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	devices := make([]gosnappi.Device, len(atePorts))
	for i, a := range atePorts {
		devices[i] = a.AddToOTG(top, ate.Port(t, a.Name), &dutPorts[i])
	}
	asns := []uint32{0, ateASNative, ateASTunnelPrimary, ateASTunnelBackup}
	for i := 1; i < len(devices); i++ {
		a := atePorts[i]
		peer4 := otghelpers.AddBGPV4Peer(devices[i], a.Name+".IPv4",
			otghelpers.WithBGPName(a.Name+"-v4-peer"),
			otghelpers.WithBGPPeerAddress(dutPorts[i].IPv4),
			otghelpers.WithBGPASNumber(asns[i]),
			otghelpers.WithBGPRouterID(a.IPv4),
			otghelpers.WithoutBGPGR())
		peer6 := otghelpers.AddBGPV6Peer(devices[i], a.Name+".IPv6",
			otghelpers.WithBGPName(a.Name+"-v6-peer"),
			otghelpers.WithBGPPeerAddress(dutPorts[i].IPv6),
			otghelpers.WithBGPASNumber(asns[i]),
			otghelpers.WithBGPRouterID(a.IPv4),
			otghelpers.WithoutBGPGR())
		if i == 1 {
			addBGPv4Range(peer4, groupA4Name, groupA4Prefix, 24, routeCount, a.IPv4)
			addBGPv6Range(peer6, groupA6Name, groupA6Prefix, 64, routeCount, a.IPv6)
			addBGPv4Range(peer4, groupB4Name, groupB4Prefix, 24, routeCount, a.IPv4)
			addBGPv6Range(peer6, groupB6Name, groupB6Prefix, 64, routeCount, a.IPv6)
		}
		if i == 2 {
			addBGPv4Range(peer4, "Tunnel-Endpoint-Primary", tunnelDstPrimary, 32, 1, a.IPv4)
		}
		if i == 3 {
			addBGPv4Range(peer4, "Tunnel-Endpoint-Backup", tunnelDstBackup, 32, 1, a.IPv4)
		}
	}

	for _, f := range []struct {
		name, src, dst, rxEndpoint string
		ipv6                       bool
	}{
		{"Flow-GroupA-v4", atePorts[0].IPv4, groupA4Destination, "IPv4", false},
		{"Flow-GroupA-v6", atePorts[0].IPv6, groupA6Destination, "IPv6", true},
		{"Flow-GroupB-v4", atePorts[0].IPv4, groupB4Destination, "IPv4", false},
		{"Flow-GroupB-v6", atePorts[0].IPv6, groupB6Destination, "IPv6", true},
	} {
		ethFlow := &otghelpers.EthFlowParams{
			SrcMAC: atePorts[0].MAC,
		}
		var ipv4Params *otghelpers.IPv4FlowParams
		var ipv6Params *otghelpers.IPv6FlowParams
		if f.ipv6 {
			ipv6Params = &otghelpers.IPv6FlowParams{
				IPv6Src:      f.src,
				IPv6Dst:      f.dst,
				IPv6DstCount: routeCount,
				HopLimit:     64,
				TrafficClass: 10 << 2,
			}
		} else {
			ipv4Params = &otghelpers.IPv4FlowParams{
				IPv4Src:      f.src,
				IPv4Dst:      f.dst,
				IPv4DstCount: routeCount,
				TTL:          64,
				DSCP:         10,
			}
		}
		flowCfg := &otghelpers.Flow{
			FlowName:  f.name,
			TxNames:   []string{"port1." + f.rxEndpoint},
			RxNames:   []string{"port2." + f.rxEndpoint, "port3." + f.rxEndpoint, "port4." + f.rxEndpoint},
			FrameSize: frameSize,
			PpsRate:   flowRate,
			EthFlow:   ethFlow,
			IPv4Flow:  ipv4Params,
			IPv6Flow:  ipv6Params,
		}
		flowCfg.CreateFlow(top)
		flowCfg.AddEthHeader()
		flow := flowCfg.GetFlow()
		// Step one prefix per destination address so traffic covers every Group prefix.
		if f.ipv6 {
			flowCfg.AddIPv6Header()
			ipHdr := flow.Packet().Items()[len(flow.Packet().Items())-1]
			ipHdr.Ipv6().Dst().Increment().SetStep(groupV6DstStep)
		} else {
			flowCfg.AddIPv4Header()
			ipHdr := flow.Packet().Items()[len(flow.Packet().Items())-1]
			ipHdr.Ipv4().Dst().Increment().SetStep(groupV4DstStep)
		}
		egressEth := flow.EgressPacket().Add().Ethernet()
		egressEth.Dst().MetricTags().Add().SetName("egress-port").SetOffset(40).SetLength(8)
		udp := flow.Packet().Add().Udp()
		udp.SrcPort().Increment().SetStart(sourcePortStart).SetCount(sourcePortCount)
		udp.DstPort().SetValue(destinationPort)
	}
	return top
}

// addBGPv4Range adds a range of IPv4 routes to the specified BGPv4 peer.
func addBGPv4Range(peer gosnappi.BgpV4Peer, name, address string, prefix, count uint32, nextHop string) {
	routes := peer.V4Routes().Add().SetName(name)
	routes.SetNextHopIpv4Address(nextHop).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	routes.Addresses().Add().SetAddress(address).SetPrefix(prefix).SetCount(count).SetStep(1)
}

// addBGPv6Range adds a range of IPv6 routes to the specified BGPv6 peer.
func addBGPv6Range(peer gosnappi.BgpV6Peer, name, address string, prefix, count uint32, nextHop string) {
	routes := peer.V6Routes().Add().SetName(name)
	routes.SetNextHopIpv6Address(nextHop).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	// OTG applies the step in units of the prefix length. For a /64 a step of 1
	// advances the 4th hextet; the flows, gRIBI entries and README advance the
	// 3rd hextet, so step by 1<<16 prefixes (one 3rd-hextet increment).
	routes.Addresses().Add().SetAddress(address).SetPrefix(prefix).SetCount(count).SetStep(1 << (64 - 48))
}

type flowCounters struct {
	tx, rx uint64
	ports  map[uint64]uint64
}

// readFlowCounters retrieves the flow counters for the specified flow from the ATE.
// If readTags is true, it also reads the egress port tagged metrics.
func readFlowCounters(t *testing.T, ate *ondatra.ATEDevice, flowName string, readTags bool) flowCounters {
	t.Helper()
	flow := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).State())
	return flowCountersFromState(t, flowName, flow, readTags)
}

// flowCountersFromState extracts the flow counters from the given OTG flow state.
// It returns a flowCounters struct containing the transmitted and received packet counts,
// as well as the per-port egress counters if readTags is true.
func flowCountersFromState(t *testing.T, flowName string, flow *otgtelemetry.Flow, readTags bool) flowCounters {
	t.Helper()
	if flow == nil || flow.GetCounters() == nil {
		t.Fatalf("Missing flow counters for %s", flowName)
	}
	counts := flowCounters{
		tx:    flow.GetCounters().GetOutPkts(),
		rx:    flow.GetCounters().GetInPkts(),
		ports: make(map[uint64]uint64),
	}
	if !readTags {
		return counts
	}
	for _, metric := range flow.TaggedMetric {
		for _, tag := range metric.Tags {
			if tag.GetTagName() != "egress-port" {
				continue
			}
			tagValue := tag.GetTagValue()
			if tagValue == nil {
				t.Fatalf("Missing egress port tag value on flow %s", flowName)
			}
			value := strings.TrimPrefix(tagValue.GetValueAsHex(), "0x")
			port, err := strconv.ParseUint(value, 16, 8)
			if err != nil {
				t.Fatalf("Invalid egress port tag %q on flow %s: %v", value, flowName, err)
			}
			counts.ports[port] += metric.GetCounters().GetInPkts()
		}
	}
	return counts
}

// waitForTrafficStopped waits until all traffic flows have stopped transmitting.
// It returns a map of flow names to their final flow counters.
func waitForTrafficStopped(t *testing.T, ate *ondatra.ATEDevice) map[string]flowCounters {
	t.Helper()
	for _, name := range trafficFlowNames {
		_, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(name).State(), trafficStoppedTimeout, func(v *ygnmi.Value[*otgtelemetry.Flow]) bool {
			flow, present := v.Val()
			if !present || flow == nil || flow.GetTransmit() {
				return false
			}
			counters := flow.GetCounters()
			return counters != nil && counters.GetOutPkts() > 0
		}).Await(t)
		if !ok {
			t.Fatalf("Flow %s did not stop and report counters", name)
		}
	}
	stopped := make(map[string]flowCounters)
	for _, name := range trafficFlowNames {
		stopped[name] = readFlowCounters(t, ate, name, true)
	}
	return stopped
}

// waitForTrafficFrames waits until the specified flow has transmitted at least minFrames packets.
// It fails the test if the flow does not reach the target within the given timeout.
func waitForTrafficFrames(t *testing.T, ate *ondatra.ATEDevice, flowName string, minFrames uint64, timeout time.Duration) {
	t.Helper()
	path := gnmi.OTG().Flow(flowName).Counters().OutPkts().State()
	start := gnmi.Get(t, ate.OTG(), path)
	target := start + minFrames
	got, ok := gnmi.Watch(t, ate.OTG(), path, timeout, func(v *ygnmi.Value[uint64]) bool {
		count, present := v.Val()
		return present && count >= target
	}).Await(t)
	if !ok {
		observed := any("unavailable")
		if got != nil {
			if count, present := got.Val(); present {
				observed = count
			}
		}
		t.Fatalf("Flow %s transmitted %v packets, want at least %d within %v", flowName, observed, target, timeout)
	}
}

// waitForTrafficStarted waits until the specified flow has started transmitting and reporting counters.
// It fails the test if the flow does not start within the trafficProgressTimeout.
func waitForTrafficStarted(t *testing.T, ate *ondatra.ATEDevice, flowName string) {
	t.Helper()
	_, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flowName).State(), trafficProgressTimeout, func(v *ygnmi.Value[*otgtelemetry.Flow]) bool {
		flow, present := v.Val()
		return present && flow != nil && flow.GetTransmit() && flow.GetCounters() != nil
	}).Await(t)
	if !ok {
		t.Fatalf("Flow %s did not start and report counters within %v", flowName, trafficProgressTimeout)
	}
}

// runTraffic starts traffic on the ATE, waits for it to run for the specified duration,
// optionally performs an action during the traffic run, and then stops the traffic.
// It returns the per-flow counters read after traffic stops; StartTraffic resets the
// OTG flow counters, so these are the totals for this run.
func runTraffic(t *testing.T, ate *ondatra.ATEDevice, duration time.Duration, action func()) map[string]flowCounters {
	t.Helper()
	otg := ate.OTG()
	trafficRunning := false
	t.Cleanup(func() {
		if trafficRunning {
			otg.StopTraffic(t)
		}
	})
	trafficRunning = true
	otg.StartTraffic(t)
	for _, name := range trafficFlowNames {
		waitForTrafficStarted(t, ate, name)
	}
	framesPerWindow := uint64(flowRate) * uint64(duration/time.Second)
	progressFlow := trafficFlowNames[0]
	if action != nil {
		waitForTrafficFrames(t, ate, progressFlow, framesPerWindow, duration+trafficProgressTimeout)
		action()
	}
	waitForTrafficFrames(t, ate, progressFlow, framesPerWindow, duration+trafficProgressTimeout)
	otg.StopTraffic(t)
	trafficRunning = false
	result := waitForTrafficStopped(t, ate)
	otgutils.LogFlowMetrics(t, otg, otg.FetchConfig(t))
	return result
}

// verifyLoss checks that the number of lost frames in the given flow counters does not exceed maxLost.
// It reports an error if the counters are invalid or if the loss exceeds the allowed maximum.
func verifyLoss(t *testing.T, got flowCounters, maxLost uint64) {
	t.Helper()
	if got.tx == 0 || got.rx > got.tx {
		t.Errorf("Invalid flow counters: tx=%d rx=%d", got.tx, got.rx)
		return
	}
	lost := got.tx - got.rx
	if lost > maxLost {
		t.Errorf("Flow lost %d frames, want <= %d (tx=%d rx=%d)", lost, maxLost, got.tx, got.rx)
	}
}

// verifyEgress checks that the frames received on each egress port match the expected ports.
// It reports an error if unexpected ports received frames or if the total does not match the flow rx counter.
func verifyEgress(t *testing.T, got flowCounters, expected map[uint64]bool) {
	t.Helper()
	sum := uint64(0)
	for port, count := range got.ports {
		sum += count
		if count > 0 && !expected[port] {
			t.Errorf("Unexpected egress ATE port %d received %d frames", port, count)
		}
	}
	if sum != got.rx {
		t.Errorf("Egress-tagged frames %d do not match flow rx counter %d", sum, got.rx)
	}
}

// prefixesV4 generates a list of IPv4 prefixes based on the given base address.
// It returns routeCount number of /24 prefixes starting from the base address.
func prefixesV4(base string) []string {
	ip := net.ParseIP(base).To4()
	value := binary.BigEndian.Uint32(ip)
	prefixes := make([]string, routeCount)
	for i := range prefixes {
		buf := make([]byte, 4)
		binary.BigEndian.PutUint32(buf, value+uint32(i<<8))
		prefixes[i] = fmt.Sprintf("%s/24", net.IP(buf).String())
	}
	return prefixes
}

// prefixesV6 generates a list of IPv6 prefixes based on the given base address.
// It returns routeCount number of /64 prefixes starting from the base address.
func prefixesV6(base string) []string {
	ip := net.ParseIP(base).To16()
	prefixes := make([]string, routeCount)
	for i := range prefixes {
		addr := append(net.IP(nil), ip...)
		thirdHextet := binary.BigEndian.Uint16(addr[4:6]) + uint16(i)
		binary.BigEndian.PutUint16(addr[4:6], thirdHextet)
		prefixes[i] = fmt.Sprintf("%s/64", addr.String())
	}
	return prefixes
}

// routeEntries generates GRIBI entries and their expected operation results for the given IPv4 and IPv6 prefixes.
// It returns a slice of GRIBI entries and a corresponding slice of expected operation results.
func routeEntries(t *testing.T, dut *ondatra.DUTDevice, prefixes4, prefixes6 []string, op constants.OpType) ([]fluent.GRIBIEntry, []*client.OpResult) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	progResult := fluent.InstalledInFIB
	entries := []fluent.GRIBIEntry{}
	results := []*client.OpResult{}
	for _, prefix := range prefixes4 {
		entries = append(entries, fluent.IPv4Entry().WithNetworkInstance(ni).WithPrefix(prefix).WithNextHopGroup(tunnelNHG))
		results = append(results, fluent.OperationResult().WithIPv4Operation(prefix).WithOperationType(op).WithProgrammingResult(progResult).AsResult())
	}
	for _, prefix := range prefixes6 {
		entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(ni).WithPrefix(prefix).WithNextHopGroup(tunnelNHG))
		results = append(results, fluent.OperationResult().WithIPv6Operation(prefix).WithOperationType(op).WithProgrammingResult(progResult).AsResult())
	}
	return entries, results
}

// addTunnelRoutes programs the DUT with tunnel routes using the provided GRIBI client.
// It adds next-hop entries, a next-hop group, and the corresponding IPv4 and IPv6 routes.
// It verifies that the programming completes successfully and reports an error if it takes longer than gribiProgrammingBudget.
func addTunnelRoutes(t *testing.T, dut *ondatra.DUTDevice, c *gribi.Client) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	progResult := fluent.InstalledInFIB
	nh1 := fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(tunnelNHPrimary).
		WithEncapsulateHeader(fluent.IPinIP).WithIPinIP(tunnelSrc, tunnelDstPrimary).WithNextHopNetworkInstance(ni)
	nh2 := fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(tunnelNHBackup).
		WithEncapsulateHeader(fluent.IPinIP).WithIPinIP(tunnelSrc, tunnelDstBackup).WithNextHopNetworkInstance(ni)
	nhg := fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(tunnelNHG).
		AddNextHop(tunnelNHPrimary, 1).AddNextHop(tunnelNHBackup, 1)
	entries := []fluent.GRIBIEntry{nh1, nh2, nhg}
	results := []*client.OpResult{
		fluent.OperationResult().WithNextHopOperation(tunnelNHPrimary).WithOperationType(constants.Add).WithProgrammingResult(progResult).AsResult(),
		fluent.OperationResult().WithNextHopOperation(tunnelNHBackup).WithOperationType(constants.Add).WithProgrammingResult(progResult).AsResult(),
		fluent.OperationResult().WithNextHopGroupOperation(tunnelNHG).WithOperationType(constants.Add).WithProgrammingResult(progResult).AsResult(),
	}
	v4, v6 := prefixesV4(groupA4Prefix), prefixesV6(groupA6Prefix)
	routes, routeResults := routeEntries(t, dut, v4, v6, constants.Add)
	entries = append(entries, routes...)
	results = append(results, routeResults...)
	if elapsed := programGRIBIBatch(t, c, constants.Add, entries, results); elapsed > gribiProgrammingBudget {
		t.Errorf("gRIBI add batch took %v, want <= %v", elapsed, gribiProgrammingBudget)
	}
}

// programGRIBIBatch sends entries as a single batch, waits for the DUT to acknowledge
// all of them and returns the programming time. Results are verified after the timer
// stops using a map lookup: chk.HasResult does a full cmp.Equal scan of every result
// per expected entry, which takes minutes for ~1000 entries and skews the timing.
func programGRIBIBatch(t *testing.T, c *gribi.Client, op constants.OpType, entries []fluent.GRIBIEntry, want []*client.OpResult) time.Duration {
	t.Helper()
	fc := c.Fluent(t)
	start := time.Now()
	switch op {
	case constants.Add:
		fc.Modify().AddEntry(t, entries...)
	case constants.Delete:
		fc.Modify().DeleteEntry(t, entries...)
	default:
		t.Fatalf("unsupported gRIBI operation type %v", op)
	}
	// The client waits for FIB_PROGRAMMED, so a DUT that only RIB-acks (BGP preferred
	// over gRIBI) never completes; bound the wait and report the offending entries.
	if err := c.AwaitTimeout(t.Context(), t, gribiAckTimeout); err != nil {
		t.Errorf("gRIBI %v batch of %d entries was not FIB_PROGRAMMED within %v: %v; entries acked only RIB_PROGRAMMED violate the gRIBI-over-BGP route-preference precondition", op, len(entries), gribiAckTimeout, err)
		verifyGRIBIResults(t, fc.Results(t), want)
		t.FailNow()
	}
	elapsed := time.Since(start)
	verifyGRIBIResults(t, fc.Results(t), want)
	return elapsed
}

// gribiResultKey generates a unique key for a GRIBI operation result based on its details.
// This key is used to group results by their type, prefixes, and next-hop identifiers.
func gribiResultKey(r *client.OpResult) string {
	d := r.Details
	return fmt.Sprintf("%v|%s|%s|%d|%d", d.Type, d.IPv4Prefix, d.IPv6Prefix, d.NextHopGroupID, d.NextHopIndex)
}

// verifyGRIBIResults checks that the actual GRIBI operation results match the expected results.
// It groups results by their unique key and programming status, and reports any missing or unexpected results.
func verifyGRIBIResults(t *testing.T, got, want []*client.OpResult) {
	t.Helper()
	statuses := map[string]map[spb.AFTResult_Status]*client.OpResult{}
	var failed []string
	for _, r := range got {
		if r == nil || r.Details == nil {
			continue
		}
		if r.ProgrammingResult == spb.AFTResult_FAILED || r.ProgrammingResult == spb.AFTResult_FIB_FAILED {
			failed = append(failed, fmt.Sprintf("%s: %v (%s)", gribiResultKey(r), r.ProgrammingResult, r.ServerError))
		}
		k := gribiResultKey(r)
		if statuses[k] == nil {
			statuses[k] = map[spb.AFTResult_Status]*client.OpResult{}
		}
		statuses[k][r.ProgrammingResult] = r
	}
	var missing []string
	for _, w := range want {
		k := gribiResultKey(w)
		if _, ok := statuses[k][w.ProgrammingResult]; ok {
			continue
		}
		var gotDesc []string
		for status, r := range statuses[k] {
			desc := status.String()
			if r.ServerError != "" {
				desc += fmt.Sprintf(" (%s)", r.ServerError)
			}
			gotDesc = append(gotDesc, desc)
		}
		missing = append(missing, fmt.Sprintf("%s: want %v, got %v", k, w.ProgrammingResult, gotDesc))
	}
	if len(failed) > 0 {
		t.Errorf("%d gRIBI operations failed:\n%s", len(failed), strings.Join(failed, "\n"))
	}
	if len(missing) > 0 {
		const maxShown = 10
		shown := missing
		if len(shown) > maxShown {
			shown = shown[:maxShown]
		}
		t.Fatalf("%d of %d gRIBI operations did not return the expected result; first %d:\n%s", len(missing), len(want), len(shown), strings.Join(shown, "\n"))
	}
}

// deleteTunnelRoutes removes the tunnel routes from the DUT using the provided GRIBI client.
// It deletes the IPv4 and IPv6 routes, the next-hop group, and the individual next-hop entries.
// It verifies that the deletion completes successfully and reports an error if it takes longer than gribiProgrammingBudget.
func deleteTunnelRoutes(t *testing.T, dut *ondatra.DUTDevice, c *gribi.Client) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	progResult := fluent.InstalledInFIB
	v4, v6 := prefixesV4(groupA4Prefix), prefixesV6(groupA6Prefix)
	routes, results := routeEntries(t, dut, v4, v6, constants.Delete)
	if elapsed := programGRIBIBatch(t, c, constants.Delete, routes, results); elapsed > gribiProgrammingBudget {
		t.Errorf("gRIBI route delete batch took %v, want <= %v", elapsed, gribiProgrammingBudget)
	}
	nhg := fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(tunnelNHG)
	nh1 := fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(tunnelNHPrimary)
	nh2 := fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(tunnelNHBackup)
	c.DeleteEntries(t, []fluent.GRIBIEntry{nhg}, []*client.OpResult{
		fluent.OperationResult().WithNextHopGroupOperation(tunnelNHG).WithOperationType(constants.Delete).WithProgrammingResult(progResult).AsResult(),
	})
	c.DeleteEntries(t, []fluent.GRIBIEntry{nh1, nh2}, []*client.OpResult{
		fluent.OperationResult().WithNextHopOperation(tunnelNHPrimary).WithOperationType(constants.Delete).WithProgrammingResult(progResult).AsResult(),
		fluent.OperationResult().WithNextHopOperation(tunnelNHBackup).WithOperationType(constants.Delete).WithProgrammingResult(progResult).AsResult(),
	})
}

// verifyDUTBGPSessions checks that all BGP neighbors on the DUT have established sessions.
// It waits up to bgpConvergenceTimeout for each neighbor to reach the ESTABLISHED state and fails the test if not.
func verifyDUTBGPSessions(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	bgp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
	for _, address := range bgpNeighborAddresses {
		gnmi.Await(t, dut, bgp.Neighbor(address).SessionState().State(), bgpConvergenceTimeout, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
	}
}

// verifyDUTBGPPrefixCounts checks that the DUT has received and installed exactly the expected number of prefixes for each BGP neighbor.
// It waits up to bgpConvergenceTimeout for each count to reach the expected value and fails the test if not.
func verifyDUTBGPPrefixCounts(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	bgp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
	for _, neighbor := range []struct {
		address string
		afi     oc.E_BgpTypes_AFI_SAFI_TYPE
		count   uint32
	}{
		{atePort2IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, 2 * routeCount},
		{atePort2IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST, 2 * routeCount},
		{atePort3IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, 1},
		{atePort4IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, 1},
	} {
		prefixes := bgp.Neighbor(neighbor.address).AfiSafi(neighbor.afi).Prefixes()
		for _, counter := range []struct {
			name string
			path ygnmi.SingletonQuery[uint32]
		}{
			{"received", prefixes.Received().State()},
			{"installed", prefixes.Installed().State()},
		} {
			got, ok := gnmi.Watch(t, dut, counter.path, bgpConvergenceTimeout, func(v *ygnmi.Value[uint32]) bool {
				count, present := v.Val()
				return present && count == neighbor.count
			}).Await(t)
			if !ok {
				observed := any("unavailable")
				if got != nil {
					if count, present := got.Val(); present {
						observed = count
					}
				}
				t.Fatalf("BGP neighbor %s %s prefix count got %v, want %d", neighbor.address, counter.name, observed, neighbor.count)
			}
		}
	}
}

// verifyDUTBGPReceivedPrefixCounts checks that the DUT has received the expected number of prefixes from each BGP neighbor.
// It waits up to bgpPrefixChangeTimeout for each neighbor's received prefix count to reach the expected value and fails the test if not.
func verifyDUTBGPReceivedPrefixCounts(t *testing.T, dut *ondatra.DUTDevice, want uint32) {
	t.Helper()
	bgp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
	for _, neighbor := range []struct {
		address string
		afi     oc.E_BgpTypes_AFI_SAFI_TYPE
	}{
		{atePort2IPv4, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
		{atePort2IPv6, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
	} {
		path := bgp.Neighbor(neighbor.address).AfiSafi(neighbor.afi).Prefixes().Received().State()
		got, ok := gnmi.Watch(t, dut, path, bgpPrefixChangeTimeout, func(v *ygnmi.Value[uint32]) bool {
			count, present := v.Val()
			return present && count == want
		}).Await(t)
		if !ok {
			observed := any("unavailable")
			if got != nil {
				if count, present := got.Val(); present {
					observed = count
				}
			}
			t.Errorf("BGP neighbor %s received prefix count got %v, want %d", neighbor.address, observed, want)
		}
	}
}

type processIdentity struct {
	pid       uint64
	startTime uint64
}

type stabilitySnapshot struct {
	systemBootTime            uint64
	bgpEstablishedTransitions map[string]uint64
	componentBootTimes        map[string]uint64
	processes                 map[string]processIdentity
}

type bgpSessionWatcher struct {
	address string
	watcher *gnmi.Watcher[oc.E_Bgp_Neighbor_SessionState]
}

func readBGPNeighbors(t *testing.T, dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol_Bgp {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	name := deviations.DefaultBgpInstanceName(dut)
	bgp := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, name).Bgp()
	batch := gnmi.OCBatch()
	for _, address := range bgpNeighborAddresses {
		batch.AddPaths(bgp.Neighbor(address).EstablishedTransitions(), bgp.Neighbor(address).SessionState())
	}
	root := gnmi.Get(t, dut, batch.State())
	return root.GetNetworkInstance(ni).GetProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, name).GetBgp()
}

// readStabilitySnapshot captures the current stability snapshot of the DUT.
// It records the system boot time, BGP established transitions, component boot times, and monitored processes.
// The processNames parameter specifies which processes to monitor; if nil, it uses the default list for the DUT vendor.
func readStabilitySnapshot(t *testing.T, dut *ondatra.DUTDevice, processNames []string) stabilitySnapshot {
	t.Helper()
	neighbors := readBGPNeighbors(t, dut)
	transitions := make(map[string]uint64)
	for _, address := range bgpNeighborAddresses {
		neighbor := neighbors.GetNeighbor(address)
		if neighbor == nil || neighbor.EstablishedTransitions == nil {
			t.Fatalf("BGP neighbor %s established transitions are missing from DUT telemetry", address)
		}
		transitions[address] = neighbor.GetEstablishedTransitions()
	}

	componentBootTimes := make(map[string]uint64)
	for _, component := range gnmi.GetAll[*oc.Component](t, dut, gnmi.OC().ComponentAny().State()) {
		switch component.GetType() {
		case oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CHASSIS,
			oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD,
			oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD:
			if component.BootTime != nil {
				componentBootTimes[component.GetName()] = component.GetBootTime()
			}
		}
	}

	candidates := processNames
	if candidates == nil {
		var ok bool
		candidates, ok = monitoredProcessCandidates[dut.Vendor()]
		if !ok {
			t.Fatalf("No monitored process list for DUT vendor %s", dut.Vendor())
		}
	}
	processByName := make(map[string]processIdentity)
	for _, process := range gnmi.GetAll[*oc.System_Process](t, dut, gnmi.OC().System().ProcessAny().State()) {
		name := process.GetName()
		if process.Pid == nil || process.StartTime == nil {
			continue
		}
		identity := processIdentity{pid: process.GetPid(), startTime: process.GetStartTime()}
		if prior, ok := processByName[name]; !ok || identity.pid < prior.pid {
			processByName[name] = identity
		}
	}

	processes := make(map[string]processIdentity)
	var missing []string
	for _, name := range candidates {
		if identity, ok := processByName[name]; ok {
			processes[name] = identity
			continue
		}
		missing = append(missing, name)
	}
	if len(missing) > 0 {
		if processNames == nil {
			t.Fatalf("Monitored processes %q are missing from the initial DUT telemetry snapshot", missing)
		}
		t.Errorf("Monitored processes %q are missing from DUT telemetry", missing)
	}

	return stabilitySnapshot{
		systemBootTime:            gnmi.Get(t, dut, gnmi.OC().System().BootTime().State()),
		bgpEstablishedTransitions: transitions,
		componentBootTimes:        componentBootTimes,
		processes:                 processes,
	}
}

// startBGPSessionWatchers sets up watchers for all specified BGP neighbors on the DUT.
// It returns a list of bgpSessionWatcher objects that can be used to monitor session stability.
// The watchers are automatically canceled when the test ends.
func startBGPSessionWatchers(t *testing.T, dut *ondatra.DUTDevice) []*bgpSessionWatcher {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	bgp := gnmi.OC().NetworkInstance(ni).Protocol(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
		deviations.DefaultBgpInstanceName(dut),
	).Bgp()
	var watchers []*bgpSessionWatcher
	t.Cleanup(func() {
		for _, watcher := range watchers {
			watcher.watcher.Cancel()
		}
	})
	for _, address := range bgpNeighborAddresses {
		statePath := bgp.Neighbor(address).SessionState().State()
		watcher := gnmi.Watch(t, dut, statePath, stabilityWatchTimeout, func(value *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := value.Val()
			return !present || state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		})
		watchers = append(watchers, &bgpSessionWatcher{address: address, watcher: watcher})
	}
	neighbors := readBGPNeighbors(t, dut)
	for _, address := range bgpNeighborAddresses {
		if state := neighbors.GetNeighbor(address).GetSessionState(); state != oc.Bgp_Neighbor_SessionState_ESTABLISHED {
			t.Fatalf("BGP neighbor %s state is %v, want ESTABLISHED before stability monitoring", address, state)
		}
	}
	return watchers
}

// verifyStability checks the stability of the DUT during the test.
// It verifies that BGP sessions remained established, system and component boot times did not change, and monitored processes remained stable.
// It also checks the health of the gRIBI client at the end of the test.
func verifyStability(t *testing.T, dut *ondatra.DUTDevice, gribiClient *gribi.Client, initial stabilitySnapshot, watchers []*bgpSessionWatcher) {
	t.Helper()
	for _, watcher := range watchers {
		watcher.watcher.Cancel()
		if _, changed := watcher.watcher.Await(t); changed {
			t.Errorf("BGP neighbor %s left ESTABLISHED or disappeared during the test", watcher.address)
		}
	}

	final := readStabilitySnapshot(t, dut, mapKeys(initial.processes))
	if final.systemBootTime != initial.systemBootTime {
		t.Errorf("System boot time changed from %d to %d", initial.systemBootTime, final.systemBootTime)
	}
	for name, initialBootTime := range initial.componentBootTimes {
		finalBootTime, ok := final.componentBootTimes[name]
		if !ok {
			t.Errorf("Component %s boot time is missing at the end of the test", name)
			continue
		}
		if finalBootTime != initialBootTime {
			t.Errorf("Component %s boot time changed from %d to %d", name, initialBootTime, finalBootTime)
		}
	}
	for address, initialTransitions := range initial.bgpEstablishedTransitions {
		if finalTransitions := final.bgpEstablishedTransitions[address]; finalTransitions != initialTransitions {
			t.Errorf("BGP neighbor %s established transitions changed from %d to %d", address, initialTransitions, finalTransitions)
		}
	}
	for name, initialProcess := range initial.processes {
		finalProcess, ok := final.processes[name]
		if !ok {
			t.Errorf("Monitored process %q is missing at the end of the test", name)
			continue
		}
		if finalProcess.pid != initialProcess.pid || finalProcess.startTime != initialProcess.startTime {
			t.Errorf("Monitored process %q changed from pid=%d start-time=%d to pid=%d start-time=%d",
				name, initialProcess.pid, initialProcess.startTime, finalProcess.pid, finalProcess.startTime)
		}
	}
	verifyGRIBIHealth(t, gribiClient)
}

// mapKeys returns the keys of the given map as a slice of strings.
// It works for maps with string keys and any value type.
func mapKeys[V any](input map[string]V) []string {
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	return keys
}

// verifyGRIBIHealth checks the health of the gRIBI client.
// It verifies that the Modify stream remains healthy, there are no send or read errors, no pending transactions, and all operations succeeded.
func verifyGRIBIHealth(t *testing.T, gribiClient *gribi.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), gribiHealthTimeout)
	defer cancel()
	if err := gribiClient.Fluent(t).Await(ctx, t); err != nil {
		t.Errorf("gRIBI Modify stream did not remain healthy: %v", err)
	}
	status := gribiClient.Fluent(t).Status(t)
	for _, err := range status.SendErrs {
		t.Errorf("gRIBI Modify stream send error: %v", err)
	}
	for _, err := range status.ReadErrs {
		t.Errorf("gRIBI Modify stream read error: %v", err)
	}
	if len(status.PendingTransactions) != 0 {
		t.Errorf("gRIBI Modify stream has %d pending transactions", len(status.PendingTransactions))
	}
	for _, result := range status.Results {
		if result.ProgrammingResult == spb.AFTResult_FAILED || result.ProgrammingResult == spb.AFTResult_FIB_FAILED {
			t.Errorf("gRIBI operation %d returned %s", result.OperationID, result.ProgrammingResult)
		}
	}
}

// TestGRIBITunnelOverActiveBGP verifies gRIBI tunnel injection over an active BGP session.
// It performs baseline traffic tests, injects gRIBI tunnels, and checks for stability and traffic forwarding.
func TestGRIBITunnelOverActiveBGP(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	ni := deviations.DefaultNetworkInstance(dut)

	configureDUT(t, dut)
	top := configureATE(t, ate)
	otg := ate.OTG()
	otg.PushConfig(t, top)
	otg.StartProtocols(t)
	t.Cleanup(func() { otg.StopProtocols(t) })
	otgutils.WaitForARP(t, otg, top, "IPv4")
	otgutils.WaitForARP(t, otg, top, "IPv6")
	verifyDUTBGPSessions(t, dut)
	verifyDUTBGPPrefixCounts(t, dut)
	cfgplugins.VerifyOTGBGPEstablished(t, ate, bgpConvergenceTimeout)
	if !deviations.BgpDistanceOcPathUnsupported(dut) {
		bgpPath := gnmi.OC().NetworkInstance(ni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
		if got := gnmi.Get(t, dut, bgpPath.Global().DefaultRouteDistance().ExternalRouteDistance().State()); got != externalRouteDistance {
			t.Fatalf("BGP external route distance got %d, want %d", got, externalRouteDistance)
		}
	}

	stabilityStart := readStabilitySnapshot(t, dut, nil)
	sessionWatchers := startBGPSessionWatchers(t, dut)
	var c *gribi.Client
	testT := t

	type testCase struct {
		id        string
		name      string
		dependsOn []string
		run       func(*testing.T)
	}
	testCases := []testCase{
		{
			id:   "TE-1.23.1",
			name: "TE-1.23.1_Baseline_Native_BGP_Forwarding",
			run: func(t *testing.T) {
				baseline := runTraffic(t, ate, steadyStateDuration, nil)
				for _, name := range trafficFlowNames {
					verifyLoss(t, baseline[name], 0)
					verifyEgress(t, baseline[name], map[uint64]bool{2: true})
				}
			},
		},
		{
			id:        "TE-1.23.2",
			name:      "TE-1.23.2_gRIBI_Tunnel_Injection",
			dependsOn: []string{"TE-1.23.1"},
			run: func(t *testing.T) {
				c = &gribi.Client{DUT: dut, FIBACK: true, Persistence: true}
				if err := c.Start(t); err != nil {
					t.Fatalf("Starting gRIBI client: %v", err)
				}
				testT.Cleanup(func() { c.Close(testT) })
				c.BecomeLeader(t)
				testT.Cleanup(func() { c.FlushAll(testT) })
				c.FlushAll(t)

				addTransition := runTraffic(t, ate, transitionWindow, func() {
					addTunnelRoutes(t, dut, c)
				})
				for _, name := range []string{"Flow-GroupA-v4", "Flow-GroupA-v6"} {
					verifyLoss(t, addTransition[name], maxTransitionLostFrames)
				}
				for _, name := range []string{"Flow-GroupB-v4", "Flow-GroupB-v6"} {
					verifyLoss(t, addTransition[name], 0)
					verifyEgress(t, addTransition[name], map[uint64]bool{2: true})
				}

				steady := runTraffic(t, ate, steadyStateDuration, nil)
				for _, name := range []string{"Flow-GroupA-v4", "Flow-GroupA-v6"} {
					verifyLoss(t, steady[name], 0)
					verifyEgress(t, steady[name], map[uint64]bool{3: true, 4: true})
					port3 := steady[name].ports[3]
					if steady[name].rx == 0 {
						t.Errorf("%s received 0 packets, want ECMP share between %v and %v", name, ecmpShareMin, ecmpShareMax)
					} else if share := float64(port3) / float64(steady[name].rx); share < ecmpShareMin || share > ecmpShareMax {
						t.Errorf("%s port3 ECMP share got %d/%d, want %v..%v", name, port3, steady[name].rx, ecmpShareMin, ecmpShareMax)
					}
				}
				for _, name := range []string{"Flow-GroupB-v4", "Flow-GroupB-v6"} {
					verifyLoss(t, steady[name], 0)
					verifyEgress(t, steady[name], map[uint64]bool{2: true})
				}
			},
		},
		{
			id:        "TE-1.23.3",
			name:      "TE-1.23.3_BGP_Underlay_Churn",
			dependsOn: []string{"TE-1.23.2"},
			run: func(t *testing.T) {
				churn := runTraffic(t, ate, transitionWindow, func() {
					cs := gosnappi.NewControlState()
					cs.Protocol().Route().SetNames([]string{groupA4Name, groupA6Name}).SetState(gosnappi.StateProtocolRouteState.WITHDRAW)
					otg.SetControlState(t, cs)
					verifyDUTBGPReceivedPrefixCounts(t, dut, routeCount)
					cs.Protocol().Route().SetNames([]string{groupA4Name, groupA6Name}).SetState(gosnappi.StateProtocolRouteState.ADVERTISE)
					otg.SetControlState(t, cs)
					verifyDUTBGPReceivedPrefixCounts(t, dut, 2*routeCount)
				})
				for _, name := range []string{"Flow-GroupA-v4", "Flow-GroupA-v6"} {
					verifyLoss(t, churn[name], 0)
					verifyEgress(t, churn[name], map[uint64]bool{3: true, 4: true})
				}
				for _, name := range []string{"Flow-GroupB-v4", "Flow-GroupB-v6"} {
					verifyLoss(t, churn[name], 0)
					verifyEgress(t, churn[name], map[uint64]bool{2: true})
				}
			},
		},
		{
			id:        "TE-1.23.4",
			name:      "TE-1.23.4_gRIBI_Tunnel_Deletion_and_BGP_Fallback",
			dependsOn: []string{"TE-1.23.3"},
			run: func(t *testing.T) {
				deleteTransition := runTraffic(t, ate, transitionWindow, func() {
					deleteTunnelRoutes(t, dut, c)
				})
				for _, name := range []string{"Flow-GroupA-v4", "Flow-GroupA-v6"} {
					verifyLoss(t, deleteTransition[name], maxTransitionLostFrames)
				}
				for _, name := range []string{"Flow-GroupB-v4", "Flow-GroupB-v6"} {
					verifyLoss(t, deleteTransition[name], 0)
					verifyEgress(t, deleteTransition[name], map[uint64]bool{2: true})
				}

				fallback := runTraffic(t, ate, steadyStateDuration, nil)
				for _, name := range trafficFlowNames {
					verifyLoss(t, fallback[name], 0)
					verifyEgress(t, fallback[name], map[uint64]bool{2: true})
				}
			},
		},
		{
			id:        "TE-1.23.5",
			name:      "TE-1.23.5_Switch_Stability",
			dependsOn: []string{"TE-1.23.4"},
			run: func(t *testing.T) {
				verifyStability(t, dut, c, stabilityStart, sessionWatchers)
			},
		},
	}
	results := make(map[string]bool, len(testCases))
	for _, tc := range testCases {
		failedDependency := ""
		for _, dependency := range tc.dependsOn {
			if !results[dependency] {
				failedDependency = dependency
				break
			}
		}
		if failedDependency != "" {
			t.Run(tc.name, func(t *testing.T) {
				t.Skipf("Prerequisite subtest %s did not pass", failedDependency)
			})
			results[tc.id] = false
			continue
		}
		results[tc.id] = t.Run(tc.name, tc.run)
	}
}
