// Copyright 2023 Google LLC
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

package fib_failed_due_to_hw_res_exhaust_test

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
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	aftspb "github.com/openconfig/gribi/v1/proto/service"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// Settings for configuring the baseline testbed with the test
// topology.
//
// The testbed consists of ate:port1 -> dut:port1,
// dut:port2 -> ate:port2.
//
//   * ate:port1 -> dut:port1 subnet 192.0.2.1/30
//   * ate:port2 -> dut:port2 subnet 192.0.2.5/30

const (
	dstIPBlock       = "203.0.113.0"
	vipBlock         = "198.51.100.0"
	wantLoss         = true
	dutAS            = 64500
	ateAS            = 64501
	advertisedRoutes = "1.0.0.1"
	tolerancePct     = 2
	tolerance        = 50
	plenIPv4         = 30
	fibPassedTraffic = "fibPassedTraffic"
	fibFailedTraffic = "fibFailedTraffic"
	dstTrackingf1    = "dstTrackingf1"
	dstTrackingf2    = "dstTrackingf2"
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: plenIPv4,
	}
	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		IPv4:    "192.0.2.2",
		MAC:     "02:00:01:01:01:01",
		IPv4Len: plenIPv4,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "192.0.2.5",
		IPv4Len: plenIPv4,
	}
	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		IPv4:    "192.0.2.6",
		MAC:     "02:00:02:01:01:01",
		IPv4Len: plenIPv4,
	}
	fibPassedDstRoute      string
	fibFailedDstRoute      string
	fibFailedDstRouteInHex string
)

func configureBGP(dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol {
	d := &oc.Root{}
	ni1 := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	niProto := ni1.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	bgp := niProto.GetOrCreateBgp()

	g := bgp.GetOrCreateGlobal()
	g.As = ygot.Uint32(dutAS)
	g.RouterId = ygot.String(dutPort1.IPv4)
	g.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)

	pg := bgp.GetOrCreatePeerGroup("BGP-PEER-GROUP-V4")
	pg.PeerAs = ygot.Uint32(ateAS)
	pg.PeerGroupName = ygot.String("BGP-PEER-GROUP-V4")
	pg.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)

	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		rpl := pg.GetOrCreateApplyPolicy()
		rpl.SetExportPolicy([]string{"ALLOW"})
		rpl.SetImportPolicy([]string{"ALLOW"})
	} else {
		pg1af4 := pg.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
		pg1af4.Enabled = ygot.Bool(true)
		pg1rpl4 := pg1af4.GetOrCreateApplyPolicy()
		pg1rpl4.SetExportPolicy([]string{"ALLOW"})
		pg1rpl4.SetImportPolicy([]string{"ALLOW"})
	}

	bgpNbr := bgp.GetOrCreateNeighbor(atePort1.IPv4)
	bgpNbr.PeerAs = ygot.Uint32(ateAS)
	bgpNbr.Enabled = ygot.Bool(true)
	bgpNbr.PeerGroup = ygot.String("BGP-PEER-GROUP-V4")
	af4 := bgpNbr.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	af4.Enabled = ygot.Bool(true)
	return niProto
}

func configureOTG(t *testing.T, otg *otg.OTG, dstIPList []string) (gosnappi.BgpV4Peer, gosnappi.DeviceIpv4, gosnappi.Config) {
	t.Helper()
	config := gosnappi.NewConfig()
	port1 := config.Ports().Add().SetName("port1")
	port2 := config.Ports().Add().SetName("port2")

	iDut1Dev := config.Devices().Add().SetName(atePort1.Name)
	iDut1Eth := iDut1Dev.Ethernets().Add().SetName(atePort1.Name + ".Eth").SetMac(atePort1.MAC)
	iDut1Eth.Connection().SetPortName(port1.Name())
	iDut1Ipv4 := iDut1Eth.Ipv4Addresses().Add().SetName(atePort1.Name + ".IPv4")
	iDut1Ipv4.SetAddress(atePort1.IPv4).SetGateway(dutPort1.IPv4).SetPrefix(uint32(atePort1.IPv4Len))

	iDut2Dev := config.Devices().Add().SetName(atePort2.Name)
	iDut2Eth := iDut2Dev.Ethernets().Add().SetName(atePort2.Name + ".Eth").SetMac(atePort2.MAC)
	iDut2Eth.Connection().SetPortName(port2.Name())
	iDut2Ipv4 := iDut2Eth.Ipv4Addresses().Add().SetName(atePort2.Name + ".IPv4")
	iDut2Ipv4.SetAddress(atePort2.IPv4).SetGateway(dutPort2.IPv4).SetPrefix(uint32(atePort2.IPv4Len))

	iDut1Bgp := iDut1Dev.Bgp().SetRouterId(iDut1Ipv4.Address())
	iDut1Bgp4Peer := iDut1Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1Ipv4.Name()).Peers().Add().SetName(atePort1.Name + ".BGP4.peer")
	iDut1Bgp4Peer.SetPeerAddress(iDut1Ipv4.Gateway()).SetAsNumber(ateAS).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)
	iDut1Bgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true)

	flow1ipv4 := config.Flows().Add().SetName(fibPassedTraffic)
	flow1ipv4.Metrics().SetEnable(true)
	flow1ipv4.TxRx().Device().
		SetTxNames([]string{atePort1.Name + ".IPv4"}).
		SetRxNames([]string{atePort2.Name + ".IPv4"})
	flow1ipv4.Size().SetFixed(512)
	flow1ipv4.Rate().SetPps(100)
	flow1ipv4.Duration().Continuous()
	e1 := flow1ipv4.Packet().Add().Ethernet()
	e1.Src().SetValue(atePort1.MAC)
	v4 := flow1ipv4.Packet().Add().Ipv4()
	v4.Src().SetValue(atePort1.IPv4)
	v4.Dst().Increment().SetStart(dstIPList[0])

	flow1ipv4.EgressPacket().Add().Ethernet()
	ipTrackingf1 := flow1ipv4.EgressPacket().Add().Ipv4()
	ipDstTrackingf1 := ipTrackingf1.Dst().MetricTags().Add()
	ipDstTrackingf1.SetName(dstTrackingf1).SetOffset(22).SetLength(10)

	flow2ipv4 := config.Flows().Add().SetName(fibFailedTraffic)
	flow2ipv4.Metrics().SetEnable(true)
	flow2ipv4.TxRx().Device().
		SetTxNames([]string{atePort1.Name + ".IPv4"}).
		SetRxNames([]string{atePort2.Name + ".IPv4"})
	flow2ipv4.Size().SetFixed(512)
	flow2ipv4.Rate().SetPps(100)
	flow2ipv4.Duration().Continuous()
	e2 := flow2ipv4.Packet().Add().Ethernet()
	e2.Src().SetValue(atePort1.MAC)
	v4Flow2 := flow2ipv4.Packet().Add().Ipv4()
	v4Flow2.Src().SetValue(atePort1.IPv4)
	v4Flow2.Dst().SetValues(dstIPList[1:])

	flow2ipv4.EgressPacket().Add().Ethernet()
	ipTrackingf2 := flow2ipv4.EgressPacket().Add().Ipv4()
	ipDstTrackingf2 := ipTrackingf2.Dst().MetricTags().Add()
	ipDstTrackingf2.SetName(dstTrackingf2).SetOffset(22).SetLength(10)

	t.Logf("Pushing config to ATE and starting protocols...")
	otg.PushConfig(t, config)
	time.Sleep(30 * time.Second)
	otg.StartProtocols(t)
	time.Sleep(30 * time.Second)

	return iDut1Bgp4Peer, iDut1Ipv4, config
}

func configureRoutePolicy(t *testing.T, dut *ondatra.DUTDevice, name string, pr oc.E_RoutingPolicy_PolicyResultType) {
	d := &oc.Root{}
	rp := d.GetOrCreateRoutingPolicy()
	pd := rp.GetOrCreatePolicyDefinition(name)
	st, err := pd.AppendNewStatement("id-1")
	if err != nil {
		t.Fatal(err)
	}
	st.GetOrCreateActions().PolicyResult = pr
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().Config(), rp)
}

type testArgs struct {
	ctx                     context.Context
	dut                     *ondatra.DUTDevice
	ate                     *ondatra.ATEDevice
	otgBgpPeer              gosnappi.BgpV4Peer
	otgDevice               gosnappi.DeviceIpv4
	otgConfig               gosnappi.Config
	client                  *fluent.GRIBIClient
	electionID              gribi.Uint128
	otg                     *otg.OTG
	advertisedRoutesMaskLen uint32
}

// TestFibFailDueToHwResExhaust is to test gRIBI FIB_FAILED functionality
// is supported due to hardware exhaust.
func TestFibFailDueToHwResExhaust(t *testing.T) {
	ctx := context.Background()
	dut := ondatra.DUT(t, "dut")
	// Keep IPv4 advertised routes as /32 for exact unique-count scaling.
	advertisedMaskLen := uint32(32)
	dstIPList := createIPv4Entries(t, fmt.Sprintf("%s/%d", dstIPBlock, 20))
	vipList := createIPv4Entries(t, fmt.Sprintf("%s/%d", vipBlock, 20))
	configureDUT(t, dut)
	configureRoutePolicy(t, dut, "ALLOW", oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE)

	t.Log("Configure/update Network Instance")
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	dutConfPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	t.Run("configureBGP", func(t *testing.T) {
		dutConf := configureBGP(dut)
		gnmi.Replace(t, dut, dutConfPath.Config(), dutConf)
		fptest.LogQuery(t, "DUT BGP Config", dutConfPath.Config(), gnmi.Get(t, dut, dutConfPath.Config()))
		if deviations.BGPMissingOCMaxPrefixesConfiguration(dut) {
			switch dut.Vendor() {
			case ondatra.ARISTA:
				cli := dut.RawAPIs().CLI(t)
				_, err := cli.RunCommand(context.Background(), `
				configure
					router bgp 64500
						neighbor BGP-PEER-GROUP-V4 maximum-routes 0
						exit
					exit
				exit
				`)
				if err != nil {
					t.Fatal(err)
				}
			default:
				t.Fatal("Unsupported vendor")
			}
		}
	})

	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()
	var otgConfig gosnappi.Config
	var otgBgpPeer gosnappi.BgpV4Peer
	var otgDevice gosnappi.DeviceIpv4
	otgBgpPeer, otgDevice, otgConfig = configureOTG(t, otg, dstIPList)
	time.Sleep(30 * time.Second)
	verifyBgpTelemetry(t, dut)

	gribic := dut.RawAPIs().GRIBI(t)

	// Connect gRIBI client to DUT referred to as gRIBI - using PRESERVE persistence and
	// SINGLE_PRIMARY mode, with FIB ACK requested. Specify gRIBI as the leader.
	client := fluent.NewClient()
	client.Connection().WithStub(gribic).WithPersistence().WithInitialElectionID(1, 0).
		WithFIBACK().WithRedundancyMode(fluent.ElectedPrimaryClient)
	client.Start(ctx, t)
	defer client.Stop(t)
	gribi.FlushAll(client)
	defer func() {
		// Flush all entries after test.
		if err := gribi.FlushAll(client); err != nil {
			t.Error(err)
		}
	}()

	client.StartSending(ctx, t)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Fatalf("Await got error during session negotiation for clientA: %v", err)
	}
	eID := gribi.BecomeLeader(t, client)

	t.Log("Flush existing gRIBI routes before test.")
	if err := gribi.FlushAll(client); err != nil {
		t.Fatal(err)
	}

	args := &testArgs{
		ctx:                     ctx,
		client:                  client,
		dut:                     dut,
		ate:                     ate,
		otgBgpPeer:              otgBgpPeer,
		otgDevice:               otgDevice,
		otgConfig:               otgConfig,
		electionID:              eID,
		otg:                     otg,
		advertisedRoutesMaskLen: advertisedMaskLen,
	}
	start := time.Now()
	// cleanup fib table
	defer func() {
		ate.OTG().StopProtocols(t)
		time.Sleep(5 * time.Minute)
	}()

	injectEntry(ctx, t, args, dstIPList, vipList)
	t.Logf("Main Function: Time elapsed %.2f seconds since start", time.Since(start).Seconds())

	if !deviations.TrafficValidationUponOORUnsupported(args.dut) {
		t.Log("Send traffic to any of the programmed entries and validate.")
		sendTraffic(t, args)
	}
}

func sendTraffic(t *testing.T, args *testArgs) {
	// Ensure that traffic can be forwarded between ATE port-1 and ATE port-2.
	t.Helper()
	t.Logf("TestBGP:start otg Traffic")

	t.Logf("Waiting for ARP to resolve")
	otgutils.WaitForARP(t, args.otg, args.otgConfig, "IPv4")

	t.Logf("Starting traffic")
	args.otg.StartTraffic(t)
	time.Sleep(15 * time.Second)
	t.Logf("Stop traffic")
	args.otg.StopTraffic(t)

	verifyTraffic(t, args, fibPassedTraffic, !wantLoss)
	verifyTraffic(t, args, fibFailedTraffic, wantLoss)
}

func verifyTraffic(t *testing.T, args *testArgs, flowName string, wantLoss bool) {
	t.Helper()
	t.Logf("Verifying flow metrics for the flow %s\n", flowName)
	if wantLoss {
		if _, ok := gnmi.Watch(t, args.otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), 45*time.Second, func(val *ygnmi.Value[uint64]) bool {
			v, present := val.Val()
			return present && v > 0
		}).Await(t); !ok {
			t.Fatalf("Timeout waiting for TxPackets to populate")
		}
		recvMetric := gnmi.Get(t, args.otg, gnmi.OTG().Flow(flowName).State())
		txPackets := recvMetric.GetCounters().GetOutPkts()
		rxPackets := recvMetric.GetCounters().GetInPkts()
		trafficPassed := false
		if txPackets == 0 {
			t.Errorf("Traffic stats are not correct %v", recvMetric)
		}
		// If no rxPackets are received, the first route is fibFailedRoute, resulting in no packets being generated with tagged metrics.
		if rxPackets > 0 {
			etPath := gnmi.OTG().Flow(flowName).TaggedMetricAny()
			ets := gnmi.GetAll(t, args.otg, etPath.State())
			for _, et := range ets {
				tags := et.Tags
				for _, tag := range tags {
					if tag.GetTagName() == dstTrackingf2 && tag.GetTagValue().GetValueAsHex() == fibFailedDstRouteInHex {
						trafficPassed = true
						break
					}
				}
			}
		}
		if trafficPassed {
			t.Errorf("Traffic received on Failed FIB")
		} else {
			t.Logf("Traffic Test Passed!")
		}
	} else {
		otgutils.ExpectedTrafficLoss(t, args.otg, flowName, 0, tolerancePct)
		t.Logf("Traffic Test Passed!")
	}
}

func verifyBgpTelemetry(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	var nbrIP = []string{atePort1.IPv4}
	t.Logf("Verifying BGP state.")
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()
	time.Sleep(30 * time.Second)
	for _, nbr := range nbrIP {
		nbrPath := bgpPath.Neighbor(nbr)
		// Get BGP adjacency state.
		t.Logf("Waiting for BGP neighbor to establish...")
		status, ok := gnmi.Watch(t, dut, nbrPath.SessionState().State(), time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, ok := val.Val()
			return ok && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t)
		if !ok {
			t.Fatal("No BGP neighbor formed")
		}
		state, _ := status.Val()
		t.Logf("BGP adjacency for %s: %v", nbr, state)
		if want := oc.Bgp_Neighbor_SessionState_ESTABLISHED; state != want {
			t.Errorf("BGP peer %s status got %d, want %d", nbr, state, want)
		}
	}
}

// configureDUT configures port1-2 on the DUT.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	d := gnmi.OC()

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	dutPort1Intf := dutPort1.NewOCInterface(p1.Name(), dut)
	dutPort2Intf := dutPort2.NewOCInterface(p2.Name(), dut)

	gnmi.Replace(t, dut, d.Interface(p1.Name()).Config(), dutPort1Intf)
	gnmi.Replace(t, dut, d.Interface(p2.Name()).Config(), dutPort2Intf)

	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, dut.Port(t, "port1"))
		fptest.SetPortSpeed(t, dut.Port(t, "port2"))
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
}

func injectBGPRoutes(t *testing.T, args *testArgs) {
	t.Helper()

	routeCount := deviations.MaxOutFIBRouteCount(args.dut)
	routeStep := uint32(257)
	t.Logf("Injecting IPv4 routes with prefix /%d, count=%d, step=%d", args.advertisedRoutesMaskLen, routeCount, routeStep)
	b := args.otgBgpPeer.V4Routes().Add().SetName(atePort1.Name + ".BGP4.Route")
	b.SetNextHopIpv4Address(args.otgDevice.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	b.Addresses().Add().
		SetAddress(advertisedRoutes).
		SetPrefix(args.advertisedRoutesMaskLen).
		SetCount(routeCount).SetStep(routeStep)
	b.Advanced().SetIncludeLocalPreference(false)

	args.otg.PushConfig(t, args.otgConfig)
	time.Sleep(30 * time.Second)
	args.otg.StartProtocols(t)
	time.Sleep(30 * time.Second)
}

// icResourceState holds the utilization state for one integrated-circuit resource.
type icResourceState struct {
	Component     string
	Used          uint64
	Free          uint64
	MaxLimit      uint64
	HighWatermark uint64
}

// readICResourceUtilization watches IC resource utilization until it reaches 99%.
func readICResourceUtilization(t *testing.T, dut *ondatra.DUTDevice) []icResourceState {
	t.Helper()
	const (
		resourceName   = "lpm_tcam_0"
		targetUsed     = 99
		pollTimeout    = 15 * time.Minute
		stabilizeDelay = time.Minute
	)
	comps := components.FindActiveComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT)
	if len(comps) == 0 {
		t.Fatal("No active integrated-circuit components found for TCAM OOR validation")
	}

	var validComps []string
	for _, comp := range comps {
		resourcePath := gnmi.OC().Component(comp).IntegratedCircuit().Utilization().Resource(resourceName)
		if _, ok := gnmi.Lookup(t, dut, resourcePath.State()).Val(); ok {
			validComps = append(validComps, comp)
		}
	}
	if len(validComps) == 0 {
		t.Fatal("No active integrated-circuit components support TCAM resource telemetry")
	}

	// Watch the valid components for the target utilization.
	for _, comp := range validComps {
		resourcePath := gnmi.OC().Component(comp).IntegratedCircuit().Utilization().Resource(resourceName)
		gnmi.Watch(t, dut, resourcePath.State(), pollTimeout, func(val *ygnmi.Value[*oc.Component_IntegratedCircuit_Utilization_Resource]) bool {
			resource, ok := val.Val()
			return ok && resource.GetUsed() >= targetUsed
		}).Await(t)
	}

	time.Sleep(stabilizeDelay)

	var results []icResourceState
	for _, comp := range validComps {
		resourcePath := gnmi.OC().Component(comp).IntegratedCircuit().Utilization().Resource(resourceName)
		resource := gnmi.Get(t, dut, resourcePath.State())
		results = append(results, icResourceState{
			Component:     comp,
			Used:          resource.GetUsed(),
			Free:          resource.GetFree(),
			MaxLimit:      resource.GetMaxLimit(),
			HighWatermark: resource.GetHighWatermark(),
		})
	}
	return results
}

// awaitTimeout calls a fluent client Await, adding a timeout to the context.
func awaitTimeout(ctx context.Context, t testing.TB, c *fluent.GRIBIClient, timeout time.Duration) error {
	t.Helper()
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

// createIPv4Entries creates IPv4 Entries given the totalCount and starting prefix.
func createIPv4Entries(t *testing.T, startIP string) []string {
	t.Helper()
	_, netCIDR, err := net.ParseCIDR(startIP)
	if err != nil {
		t.Fatalf("Failed to parse prefix: %v", err)
	}
	netMask := binary.BigEndian.Uint32(netCIDR.Mask)
	firstIP := binary.BigEndian.Uint32(netCIDR.IP)
	lastIP := (firstIP & netMask) | (netMask ^ 0xffffffff)
	var entries []string
	for i := firstIP; i <= lastIP; i++ {
		ip := make(net.IP, 4)
		binary.BigEndian.PutUint32(ip, i)
		entries = append(entries, fmt.Sprint(ip))
	}
	return entries
}

func IPv4LastTenBitsToHex(ip string) string {
	// Convert IPv4 address to a 32-bit integer
	ipParts := strings.Split(ip, ".")
	var ipInt uint32
	for i := 0; i < 4; i++ {
		part, _ := strconv.Atoi(ipParts[i])
		ipInt = (ipInt << 8) | uint32(part)
	}

	// Convert the IP address to binary string
	ipBinary := fmt.Sprintf("%032b", ipInt)
	// Extract the last 10 bits
	last10Bits := ipBinary[len(ipBinary)-10:]
	// Convert the last 10 bits to hexadecimal
	last10Hex, _ := strconv.ParseInt(last10Bits, 2, 64)
	return fmt.Sprintf("0x%03x", last10Hex)
}

// injectEntry programs gRIBI nh, nhg and ipv4 entry.
func injectEntry(ctx context.Context, t *testing.T, args *testArgs, dstIPList []string, vipList []string) {
	t.Helper()
	j := uint64(0)

routeAddLoop:
	for i := uint64(1); i <= uint64(1000); i += 2 {
		vipNhIndex := i
		dstNhIndex := vipNhIndex + 1

		args.client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithIndex(vipNhIndex).WithIPAddress(atePort2.IPv4),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithID(vipNhIndex).AddNextHop(vipNhIndex, 1),
			fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithPrefix(vipList[j]+"/32").WithNextHopGroup(vipNhIndex),
		)
		args.client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithIndex(dstNhIndex).WithIPAddress(vipList[j]),
			fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithID(dstNhIndex).AddNextHop(dstNhIndex, 1),
			fluent.IPv4Entry().WithNetworkInstance(deviations.DefaultNetworkInstance(args.dut)).
				WithPrefix(dstIPList[j]+"/32").WithNextHopGroup(dstNhIndex),
		)

		if err := awaitTimeout(args.ctx, t, args.client, time.Minute); err != nil {
			t.Logf("Could not program entries via client, got err, check error codes: %v", err)
		}
		res := args.client.Results(t)
		for _, v := range res[len(res)-6:] {
			if v.ProgrammingResult == aftspb.AFTResult_FIB_FAILED {
				t.Logf("FIB FAILED received %v", v.Details)
				fibFailedDstRoute = dstIPList[j]
				fibFailedDstRouteInHex = IPv4LastTenBitsToHex(fibFailedDstRoute)
				break routeAddLoop
			}
		}
		t.Logf("Programmed entries %s --> %s", dstIPList[j]+"/32", vipList[j]+"/32")
		j++
		// We are filling FIB with BGP routes. After FIB is full, trying to program
		// routes through gRIBI client. Since FIB is already full , we should get
		// FIB FAILED while programming gRIBI routes. Here we are trying to program
		// 1500 VIP/Dst entries along with unique NH/NHG entries.
		if i >= 998 {
			t.Fatalf("FIB FAILED is not received as expected")
		}
		if j == 1 {
			fibPassedDstRoute = dstIPList[0]
			injectBGPRoutes(t, args)
			if deviations.TrafficValidationUponOORUnsupported(args.dut) {
				readICResourceUtilization(t, args.dut)
			}
			time.Sleep(5 * time.Minute)
		}
	}
}
