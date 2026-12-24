// Copyright 2026 Google LLC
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

package isis_drain_test

import (
	"errors"
	"fmt"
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
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/netinstbgp"
	"github.com/openconfig/ondatra/gnmi/oc/netinstisis"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	plen4        = 30
	plen6        = 126
	isisInstance = "DEFAULT"
	bgpName      = "BGP"
	peerGrpName  = "BGP-PEER-GROUP"
	dutAS        = 64496
	areaAddress  = "49.0001"
	sysID        = "1920.0000.2001"

	v4Route             = "100.64.0.0"
	v4RoutePlen         = 24
	v4IP                = "100.64.0.1"
	v6Route             = "2001:db8:2::"
	v6RoutePlen         = 64
	v6IP                = "2001:db8:2::1"
	routeCount          = 1000
	baseMetric          = 10
	drainMetric         = 1000
	lag2MAC             = "02:aa:bb:02:00:02"
	lag3MAC             = "02:aa:bb:03:00:02"
	otgPort1sysID       = "640000000001"
	otgLAG2sysID        = "640000000002"
	otgLAG3sysID        = "640000000003"
	maxEcmpPaths  uint8 = 16

	v4PrefixStep = "0.0.1.0"
	v6PrefixStep = "0:0:0:1::"

	port1ID = "port1"
	port2ID = "port2"
	port3ID = "port3"

	ateLag2 = "lag2"
	ateLag3 = "lag3"

	port1IsisRouter = "port1-isis"
	lag2IsisRouter  = ateLag2 + "-isis"
	lag3IsisRouter  = ateLag3 + "-isis"

	// Traffic flow parameters.
	flowSizeBytes   = 300
	tcpDstPortStart = 12345
	tcpDstPortCount = 200

	trafficPPS      = 1000
	localTrafficPPS = 100
	runTrafficTime  = 10 * time.Second

	lossTolerancePct        = 0.99
	loadBalanceTolerancePct = 10.0
	// The drained trunk still receives DUT IS-IS PDUs, which are counted in its port in-frames.
	drainedTrunkResidualPct = 0.99

	// Traffic and telemetry timing.
	watchTimeout       = 30 * time.Second
	stabilityWindow    = 30 * time.Second
	stateWatchTimeout  = 2 * time.Minute
	trafficWaitTimeout = 6 * runTrafficTime
	aftPollInterval    = 5 * time.Second
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "DUT port 1",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	atePort1 = attrs.Attributes{
		Name:    "ATEport1",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		IPv4Len: plen4,
		IPv6Len: plen6,
		MAC:     "02:aa:bb:01:00:01",
	}

	dutPort2 = attrs.Attributes{
		Desc:    "DUT port 2",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	atePort2 = attrs.Attributes{
		Name:    "ATEport2",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		IPv4Len: plen4,
		IPv6Len: plen6,
		MAC:     "02:aa:bb:02:00:01",
	}

	dutPort3 = attrs.Attributes{
		Desc:    "DUT port 3",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::9",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	atePort3 = attrs.Attributes{
		Name:    "ATEport3",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8::a",
		IPv4Len: plen4,
		IPv6Len: plen6,
		MAC:     "02:aa:bb:03:00:01",
	}

	dutLoopback = attrs.Attributes{
		Desc:    "DUT Loopback",
		IPv4:    "192.0.2.21",
		IPv6:    "2001:db8::15",
		IPv4Len: 32,
		IPv6Len: 128,
	}

	v4RouteCIDR = fmt.Sprintf("%s/%d", v4Route, v4RoutePlen)
	v6RouteCIDR = fmt.Sprintf("%s/%d", v6Route, v6RoutePlen)
)

// dutState holds the DUT resources resolved during setup and the baseline needed to restore them.
type dutState struct {
	port1Name, agg2ID, agg3ID, loopbackName string
	// loopbackCreated is true when the test created the loopback, so cleanup must not remove a pre-existing one.
	loopbackCreated                      bool
	loopbackAddedIPv4, loopbackAddedIPv6 bool
	// origPortSpeeds holds the pre-test port-speed config of each port the test set; UNSET means none was configured.
	origPortSpeeds map[string]oc.E_IfEthernet_ETHERNET_SPEED
	// loopback is a per-run copy of dutLoopback; GetOrCreateLoopback may replace its addresses with pre-existing ones.
	loopback attrs.Attributes
}

func (s *dutState) isisInterfaces() []string {
	return []string{s.port1Name, s.agg2ID, s.agg3ID}
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func configureDUT(t *testing.T, dut *ondatra.DUTDevice, s *dutState) {
	t.Helper()
	// configure port 1
	p1 := dut.Port(t, port1ID)
	s.port1Name = p1.Name()
	p1Path := gnmi.OC().Interface(p1.Name())

	intfBatch := &gnmi.SetBatch{}
	gnmi.BatchUpdate(intfBatch, p1Path.Config(), dutPort1.NewOCInterface(p1.Name(), dut))

	// configure trunks 2 and 3 (LAGs)
	trunks := []struct {
		portID   string
		dutAttrs *attrs.Attributes
		aggID    *string
	}{
		{port2ID, &dutPort2, &s.agg2ID},
		{port3ID, &dutPort3, &s.agg3ID},
	}

	aggIDs, err := cfgplugins.NextAggregates(t, dut, len(trunks))
	if err != nil {
		t.Fatalf("Failed to get aggregate IDs: %v", err)
	}
	for index, tr := range trunks {
		p := dut.Port(t, tr.portID)
		*tr.aggID = aggIDs[index]
		t.Logf("Adding port: %s to Aggregate: %s", p.Name(), *tr.aggID)

		cfgplugins.NewAggregateInterface(t, dut, intfBatch, &cfgplugins.DUTAggData{
			Attributes:   *tr.dutAttrs,
			OndatraPorts: []*ondatra.Port{p},
			LagName:      *tr.aggID,
			AggType:      oc.IfAggregate_AggregationType_STATIC,
		})
	}

	intfBatch.Set(t, dut)

	// configure the loopback that is advertised into IS-IS and used to source iBGP.
	s.loopbackName = netutil.LoopbackInterface(t, dut, 0)
	lo := gnmi.OC().Interface(s.loopbackName)
	// Mirror GetOrCreateLoopback's checks so cleanup removes only what it adds.
	if _, ok := gnmi.Lookup(t, dut, lo.State()).Val(); ok {
		s.loopbackAddedIPv4 = len(gnmi.LookupAll(t, dut, lo.Subinterface(0).Ipv4().AddressAny().State())) == 0
		s.loopbackAddedIPv6 = len(gnmi.LookupAll(t, dut, lo.Subinterface(0).Ipv6().AddressAny().State())) == 0
	} else {
		s.loopbackCreated = true
	}
	helpers.GetOrCreateLoopback(t, dut, 0, 0, &s.loopback)

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, intf := range append(s.isisInterfaces(), s.loopbackName) {
			fptest.AssignToNetworkInstance(t, dut, intf, deviations.DefaultNetworkInstance(dut), 0)
		}
	}

	if deviations.ExplicitPortSpeed(dut) {
		configuredSpeeds := map[string]oc.E_IfEthernet_ETHERNET_SPEED{}
		for _, val := range gnmi.LookupAll(t, dut, gnmi.OC().InterfaceAny().Ethernet().PortSpeed().Config()) {
			speed, present := val.Val()
			if !present {
				continue
			}
			for _, elem := range val.Path.GetElem() {
				if elem.GetName() == "interface" {
					configuredSpeeds[elem.GetKey()["name"]] = speed
				}
			}
		}
		s.origPortSpeeds = map[string]oc.E_IfEthernet_ETHERNET_SPEED{}
		for _, port := range dut.Ports() {
			s.origPortSpeeds[port.Name()] = configuredSpeeds[port.Name()]
			fptest.SetPortSpeed(t, port)
		}
	}

	configBatch := &gnmi.SetBatch{}
	// configure ISIS
	cfgplugins.NewISISWithMetric(t, dut, configBatch, cfgplugins.ISISMetricParams{
		InstanceName: isisInstance,
		AreaAddress:  areaAddress,
		SystemID:     sysID,
		MaxEcmpPaths: maxEcmpPaths,
		BaseMetric:   baseMetric,
		Interfaces:   s.isisInterfaces(),
		LoopbackIntf: s.loopbackName,
		LspOverload:  false,
	})

	// configure the iBGP session towards ATE port-1 to emulate control plane traffic
	configureBGPDUT(dut, configBatch, s)
	configBatch.Set(t, dut)
}

func configureBGPDUT(dut *ondatra.DUTDevice, batch *gnmi.SetBatch, s *dutState) {
	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	prot := ni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName)
	prot.Enabled = ygot.Bool(true)
	bgp := prot.GetOrCreateBgp()

	cfgplugins.ConfigureGlobal(bgp, dut,
		cfgplugins.WithAS(dutAS),
		cfgplugins.WithRouterID(s.loopback.IPv4),
		cfgplugins.WithGlobalAfiSafiEnabled(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, true),
	)

	localAddress := s.loopback.IPv4
	if deviations.UseInterfaceNameForIBGPNeighborTransportIpv4LocalAddress(dut) {
		localAddress = s.loopbackName
	}
	pg := bgp.GetOrCreatePeerGroup(peerGrpName)
	cfgplugins.ConfigurePeerGroup(pg, dut,
		cfgplugins.WithPeerAS(dutAS),
		cfgplugins.WithPGAfiSafiEnabled(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST, true, false),
	)

	nbr := bgp.GetOrCreateNeighbor(atePort1.IPv4)
	cfgplugins.ConfigurePeer(nbr, dut,
		cfgplugins.WithPeerGroup(peerGrpName, dutAS, "", "", false),
		cfgplugins.WithPeerAfiSafiEnabled(true, "", "", false),
		cfgplugins.WithPeerTransport(localAddress),
	)

	gnmi.BatchUpdate(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Config(), prot)
}

func configureATE(dutLoopbackIPv4 string) gosnappi.Config {
	cfg := gosnappi.NewConfig()
	p1 := cfg.Ports().Add().SetName(port1ID)
	p2 := cfg.Ports().Add().SetName(port2ID)
	p3 := cfg.Ports().Add().SetName(port3ID)

	// configure port 1 - src
	i1 := cfg.Devices().Add().SetName(atePort1.Name)
	i1Eth := i1.Ethernets().Add().SetName(atePort1.Name + ".Eth").SetMac(atePort1.MAC)
	i1Eth.Connection().SetPortName(p1.Name())
	i1IPv4 := i1Eth.Ipv4Addresses().Add().SetName(atePort1.Name + cfgplugins.IPv4)
	i1IPv4.SetAddress(atePort1.IPv4).SetGateway(dutPort1.IPv4).SetPrefix(plen4)
	i1IPv6 := i1Eth.Ipv6Addresses().Add().SetName(atePort1.Name + cfgplugins.IPv6)
	i1IPv6.SetAddress(atePort1.IPv6).SetGateway(dutPort1.IPv6).SetPrefix(plen6)

	// configure ISIS on port 1 so that the ATE learns the DUT loopback
	p1Isis := i1.Isis().SetSystemId(otgPort1sysID).SetName(port1IsisRouter)
	p1Isis.Basic().SetHostname(p1Isis.Name()).SetLearnedLspFilter(true)
	p1Isis.Advanced().SetAreaAddresses([]string{strings.Replace(areaAddress, ".", "", -1)})

	p1IsisInt := p1Isis.Interfaces().Add().
		SetEthName(i1Eth.Name()).SetName("port1IsisInt").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).
		SetMetric(baseMetric)
	p1IsisInt.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(true).SetAutoAdjustSupportedProtocols(true)

	// configure the iBGP session from port 1 to the DUT loopback
	p1Bgp := i1.Bgp().SetRouterId(atePort1.IPv4)
	p1BgpPeer := p1Bgp.Ipv4Interfaces().Add().SetIpv4Name(i1IPv4.Name()).
		Peers().Add().SetName(atePort1.Name + ".BGP4.peer")
	p1BgpPeer.SetPeerAddress(dutLoopbackIPv4).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)

	// configure trunks (LAGs) 2 & 3 - dst
	trunks := []struct {
		lagID      uint32
		lagName    string
		isisRouter string
		port       gosnappi.Port
		rxMAC      string
		ateAttr    attrs.Attributes
		dutAttr    attrs.Attributes
		sysID      string
	}{
		{2, ateLag2, lag2IsisRouter, p2, lag2MAC, atePort2, dutPort2, otgLAG2sysID},
		{3, ateLag3, lag3IsisRouter, p3, lag3MAC, atePort3, dutPort3, otgLAG3sysID},
	}
	for _, tr := range trunks {
		lag := cfg.Lags().Add().SetName(tr.lagName)
		lag.Protocol().Static().SetLagId(tr.lagID)
		lag.Ports().Add().SetPortName(tr.port.Name()).Ethernet().SetMac(tr.rxMAC).SetName(fmt.Sprintf("LAGRx-%d", tr.lagID))

		lagDev := cfg.Devices().Add().SetName(lag.Name() + ".Dev")
		lagEth := lagDev.Ethernets().Add().SetName(tr.ateAttr.Name + ".Eth").SetMac(tr.ateAttr.MAC)
		lagEth.Connection().SetLagName(lag.Name())
		lagIPv4 := lagEth.Ipv4Addresses().Add().SetName(tr.ateAttr.Name + cfgplugins.IPv4)
		lagIPv4.SetAddress(tr.ateAttr.IPv4).SetGateway(tr.dutAttr.IPv4).SetPrefix(plen4)
		lagIPv6 := lagEth.Ipv6Addresses().Add().SetName(tr.ateAttr.Name + cfgplugins.IPv6)
		lagIPv6.SetAddress(tr.ateAttr.IPv6).SetGateway(tr.dutAttr.IPv6).SetPrefix(plen6)

		// configure ISIS on the trunk
		lagIsis := lagDev.Isis().SetSystemId(tr.sysID).SetName(tr.isisRouter)
		lagIsis.Basic().SetHostname(lagIsis.Name())
		lagIsis.Advanced().SetAreaAddresses([]string{strings.Replace(areaAddress, ".", "", -1)})

		lagIsisInt := lagIsis.Interfaces().Add().
			SetEthName(lagDev.Ethernets().Items()[0].Name()).SetName(tr.lagName + "IsisInt").
			SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
			SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).
			SetMetric(baseMetric)
		lagIsisInt.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(true).SetAutoAdjustSupportedProtocols(true)

		// configure emulated network params
		netV4 := lagDev.Isis().V4Routes().Add().SetName("v4-isisNet-" + tr.lagName).SetLinkMetric(baseMetric)
		netV4.Addresses().Add().SetAddress(v4Route).SetPrefix(v4RoutePlen).SetCount(routeCount)
		netV6 := lagDev.Isis().V6Routes().Add().SetName("v6-isisNet-" + tr.lagName).SetLinkMetric(baseMetric)
		netV6.Addresses().Add().SetAddress(v6Route).SetPrefix(v6RoutePlen).SetCount(routeCount)
	}

	return cfg
}

func changeISISMetric(t *testing.T, dut *ondatra.DUTDevice, intf string, metric uint32) {
	t.Helper()
	b := &gnmi.SetBatch{}
	cfgplugins.ChangeISISMetric(t, dut, b, cfgplugins.ISISInterfaceMetricParams{
		InstanceName: isisInstance,
		Interface:    intf,
		Metric:       metric,
	})
	b.Set(t, dut)
}

// flowParams configures an ATE traffic flow created by createFlow.
type flowParams struct {
	name     string
	isV6     bool
	isLocal  bool
	dstMAC   string
	dstIP    string // DUT loopback address, used by local flows.
	dstPorts []string
}

func createFlow(t *testing.T, ateTopo gosnappi.Config, p flowParams) gosnappi.Flow {
	t.Helper()

	flow := ateTopo.Flows().Add()
	flow.SetName(p.name)
	flow.Size().SetFixed(flowSizeBytes)
	flow.Metrics().SetEnable(true)

	pps := uint64(trafficPPS)
	if p.isLocal {
		pps = localTrafficPPS
		flow.TxRx().Port().SetTxName(port1ID).SetRxNames([]string{port1ID})
	} else {
		srcName := atePort1.Name + cfgplugins.IPv4
		if p.isV6 {
			srcName = atePort1.Name + cfgplugins.IPv6
		}
		flow.TxRx().Device().SetTxNames([]string{srcName}).SetRxNames(p.dstPorts)
	}
	flow.Rate().SetPps(pps)
	flow.Duration().Continuous()

	eth := flow.Packet().Add().Ethernet()
	eth.Src().SetValue(atePort1.MAC)
	if p.isLocal {
		eth.Dst().SetValue(p.dstMAC)
	}

	if p.isV6 {
		ip := flow.Packet().Add().Ipv6()
		ip.Src().SetValue(atePort1.IPv6)
		if p.isLocal {
			ip.Dst().SetValue(p.dstIP)
			flow.Packet().Add().Icmpv6().SetEcho(gosnappi.NewFlowIcmpv6Echo())
		} else {
			ip.Dst().Increment().SetStart(v6IP).SetStep(v6PrefixStep).SetCount(routeCount)
		}
	} else {
		ip := flow.Packet().Add().Ipv4()
		ip.Src().SetValue(atePort1.IPv4)
		if p.isLocal {
			ip.Dst().SetValue(p.dstIP)
			flow.Packet().Add().Icmp().SetEcho(gosnappi.NewFlowIcmpEcho())
		} else {
			ip.Dst().Increment().SetStart(v4IP).SetStep(v4PrefixStep).SetCount(routeCount)
		}
	}

	if !p.isLocal {
		tcp := flow.Packet().Add().Tcp()
		tcp.DstPort().Increment().SetStart(tcpDstPortStart).SetCount(tcpDstPortCount)
	}
	return flow
}

func startProtocolsAndAwait(t *testing.T, dut *ondatra.DUTDevice, otg *otg.OTG, top gosnappi.Config, isisIntfs []string) {
	t.Helper()
	t.Log("Pushing OTG configuration")
	otg.PushConfig(t, top)
	for _, intf := range isisIntfs {
		awaitAdjacencyDown(t, dut, intf)
	}
	t.Logf("Starting protocols and awaiting for ARP & IS-IS adjacencies")
	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, top, "IPv4")
	otgutils.WaitForARP(t, otg, top, "IPv6")
	for _, intf := range isisIntfs {
		awaitAdjacency(t, dut, intf)
	}
}

func trunkRxFrames(t *testing.T, otg *otg.OTG, wantFrames uint64) (map[string]uint64, error) {
	t.Helper()
	trunkByPort := map[string]string{port2ID: ateLag2, port3ID: ateLag3}
	got := map[string]uint64{}
	_, ok := gnmi.WatchAll(t, otg, gnmi.OTG().PortAny().Counters().InFrames().State(), trafficWaitTimeout, func(val *ygnmi.Value[uint64]) bool {
		v, present := val.Val()
		if !present {
			return false
		}
		for _, elem := range val.Path.GetElem() {
			if lagID, ok := trunkByPort[elem.GetKey()["name"]]; ok && elem.GetName() == "port" {
				got[lagID] = v
			}
		}
		return len(got) == len(trunkByPort) && got[ateLag2]+got[ateLag3] >= wantFrames
	}).Await(t)
	if !ok {
		return got, fmt.Errorf("trunkRxFrames: trunk ports received %d frames within %v, want >=%d", got[ateLag2]+got[ateLag3], trafficWaitTimeout, wantFrames)
	}
	return got, nil
}

func sendTraffic(t *testing.T, otg *otg.OTG, top gosnappi.Config) error {
	t.Helper()
	flows := top.Flows().Items()
	prevOutPkts := map[string]uint64{}
	for _, flow := range flows {
		prevOutPkts[flow.Name()], _ = gnmi.Lookup(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State()).Val()
	}

	otg.StartTraffic(t)
	defer otg.StopTraffic(t)
	// A single deadline bounds the traffic window even if flow telemetry stalls.
	deadline := time.Now().Add(trafficWaitTimeout)
	var errs []error
	for _, flow := range flows {
		want := flow.Rate().Pps() * uint64(runTrafficTime.Seconds())
		prev := prevOutPkts[flow.Name()]
		// OTG clears flow counters on StartTraffic, but the first update may still carry the previous run's value.
		if _, ok := gnmi.Watch(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State(), time.Until(deadline), func(val *ygnmi.Value[uint64]) bool {
			v, present := val.Val()
			return present && v != prev && v >= want
		}).Await(t); !ok {
			errs = append(errs, fmt.Errorf("sendTraffic: flow %s did not transmit %d packets within %v", flow.Name(), want, trafficWaitTimeout))
		}
	}
	return errors.Join(errs...)
}

// validateTrunkTraffic checks that received trunk traffic matches the expected value depending on next-hop count:
// nhCount==2 requires traffic on both trunk-2 and trunk-3, load-balanced within
// loadBalanceTolerancePct of an even split; nhCount==1 requires all traffic on trunk-3 and none on trunk-2
func validateTrunkTraffic(frames map[string]uint64, nhCount int) error {
	var errs []error
	switch nhCount {
	case 2:
		for _, lagID := range []string{ateLag2, ateLag3} {
			if frames[lagID] == 0 {
				errs = append(errs, fmt.Errorf("validateTrunkTraffic: lag %s received no traffic, want >0 frames", lagID))
			}
		}
		if err := validateLoadBalance(frames[ateLag2], frames[ateLag3], loadBalanceTolerancePct); err != nil {
			errs = append(errs, err)
		}
	case 1:
		if frames[ateLag3] == 0 {
			errs = append(errs, fmt.Errorf("validateTrunkTraffic: lag %s received no traffic, want >0 frames", ateLag3))
		}
		total := frames[ateLag2] + frames[ateLag3]
		if total > 0 {
			if drainedPct := float64(frames[ateLag2]) / float64(total) * 100; drainedPct > drainedTrunkResidualPct {
				errs = append(errs, fmt.Errorf("validateTrunkTraffic: lag %s (drained trunk) received %.2f%% of trunk traffic (frames=%d), want <=%.2f%% (residual traffic only)", ateLag2, drainedPct, frames[ateLag2], drainedTrunkResidualPct))
			}
		}
	default:
		errs = append(errs, fmt.Errorf("validateTrunkTraffic: got nhCount=%d, want 1 or 2", nhCount))
	}
	return errors.Join(errs...)
}

// validateLoadBalance checks that two trunk traffic counts are each within tolerancePct of an
// even (50/50) split of their combined total.
func validateLoadBalance(count2, count3 uint64, tolerancePct float64) error {
	total := count2 + count3
	if total == 0 {
		return fmt.Errorf("validateLoadBalance: no traffic received on trunk-2 or trunk-3")
	}
	got2Pct := float64(count2) / float64(total) * 100
	got3Pct := float64(count3) / float64(total) * 100
	if got2Pct < 50-tolerancePct || got2Pct > 50+tolerancePct {
		return fmt.Errorf("validateLoadBalance: trunk-2 received %.2f%% of traffic (count=%d), trunk-3 received %.2f%% (count=%d), want each within %.0f%% of an even split", got2Pct, count2, got3Pct, count3, tolerancePct)
	}
	return nil
}

func validateTrafficLoss(t *testing.T, otg *otg.OTG, flowName string, minLossPct, maxLossPct float64) error {
	t.Helper()
	if errMsg := testt.CaptureFatal(t, func(t testing.TB) {
		otgutils.ExpectedTrafficLoss(t, otg, flowName, minLossPct, maxLossPct)
	}); errMsg != nil {
		t.Logf("validateTrafficLoss: captured error message: %s", *errMsg)
		return fmt.Errorf("validateTrafficLoss: unexpected traffic loss on flow %s: %s", flowName, *errMsg)
	}
	return nil
}

// runTrafficFlows validates one traffic window over the already-configured flows, without an ATE config push.
func runTrafficFlows(t *testing.T, dut *ondatra.DUTDevice, otg *otg.OTG, flows []gosnappi.Flow, nhCount int) error {
	t.Helper()
	var errs []error
	if nhCount > 0 {
		if err := aftCheck(t, dut, nhCount); err != nil {
			errs = append(errs, err)
		}
	}

	top := otg.GetConfig(t)

	if err := sendTraffic(t, otg, top); err != nil {
		errs = append(errs, err)
	}
	otgutils.LogFlowMetrics(t, otg, top)
	otgutils.LogPortMetrics(t, otg, top)

	var transitFrames uint64
	for _, flow := range flows {
		if err := validateTrafficLoss(t, otg, flow.Name(), 0, lossTolerancePct); err != nil {
			errs = append(errs, err)
		}
		if flow.TxRx().Choice() == gosnappi.FlowTxRxChoice.DEVICE {
			transitFrames += gnmi.Get(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().InPkts().State())
		}
	}
	if nhCount > 0 {
		trunkFrames, err := trunkRxFrames(t, otg, transitFrames)
		if err != nil {
			errs = append(errs, err)
		} else if err := validateTrunkTraffic(trunkFrames, nhCount); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

func awaitAdjacency(t *testing.T, dut *ondatra.DUTDevice, intfName string) {
	t.Helper()
	path := isisPath(dut)
	intfName = cfgplugins.InterfaceRefID(dut, intfName)
	intf := path.Interface(intfName)

	query := intf.LevelAny().AdjacencyAny().AdjacencyState().State()
	_, ok := gnmi.WatchAll(t, dut, query, stateWatchTimeout, func(val *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
		v, ok := val.Val()
		return v == oc.Isis_IsisInterfaceAdjState_UP && ok
	}).Await(t)

	if !ok {
		t.Fatalf("IS-IS adjacency was not formed on interface %v", intfName)
	}
}

// awaitAdjacencyDown waits for any existing adjacency on intfName to leave the UP state.
func awaitAdjacencyDown(t *testing.T, dut *ondatra.DUTDevice, intfName string) {
	t.Helper()
	intfName = cfgplugins.InterfaceRefID(dut, intfName)
	query := isisPath(dut).Interface(intfName).LevelAny().AdjacencyAny().AdjacencyState().State()
	if len(gnmi.LookupAll(t, dut, query)) == 0 {
		return
	}
	_, ok := gnmi.WatchAll(t, dut, query, stateWatchTimeout, func(val *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
		v, present := val.Val()
		return !present || v != oc.Isis_IsisInterfaceAdjState_UP
	}).Await(t)
	if !ok {
		t.Fatalf("IS-IS adjacency on interface %v did not go down after the ATE configuration push", intfName)
	}
}

// aftNextHopCount returns the number of next hops in the AFT next-hop-group referenced by prefix.
func aftNextHopCount(t *testing.T, dut *ondatra.DUTDevice, prefix string, isV6 bool) (int, bool) {
	t.Helper()
	aftsPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	var nhgID uint64
	if isV6 {
		entry, present := gnmi.Lookup(t, dut, aftsPath.Ipv6Entry(prefix).State()).Val()
		if !present {
			return 0, false
		}
		nhgID = entry.GetNextHopGroup()
	} else {
		entry, present := gnmi.Lookup(t, dut, aftsPath.Ipv4Entry(prefix).State()).Val()
		if !present {
			return 0, false
		}
		nhgID = entry.GetNextHopGroup()
	}
	hopGroup, present := gnmi.Lookup(t, dut, aftsPath.NextHopGroup(nhgID).State()).Val()
	if !present {
		return 0, false
	}
	return len(hopGroup.NextHop), true
}

// aftCheck polls on the test goroutine; a gnmi.Lookup inside a gnmi.Watch predicate can deadlock Await on t.Fatal.
func aftCheck(t *testing.T, dut *ondatra.DUTDevice, nhCount int) error {
	t.Helper()
	var errs []error
	ticker := time.NewTicker(aftPollInterval)
	defer ticker.Stop()
	deadline := time.Now().Add(stateWatchTimeout)
	for _, route := range []struct {
		prefix string
		isV6   bool
	}{
		{v4RouteCIDR, false},
		{v6RouteCIDR, true},
	} {
		got, present := aftNextHopCount(t, dut, route.prefix, route.isV6)
		for !(present && got == nhCount) && time.Now().Before(deadline) {
			<-ticker.C
			got, present = aftNextHopCount(t, dut, route.prefix, route.isV6)
		}
		t.Logf("AFT check for %s: got %d next-hops (present=%v), want %d", route.prefix, got, present, nhCount)
		if !present || got != nhCount {
			errs = append(errs, fmt.Errorf("aftCheck: AFT entry %s: got %d next-hops (present=%v), want %d", route.prefix, got, present, nhCount))
		}
	}
	return errors.Join(errs...)
}

func isisPath(dut *ondatra.DUTDevice) *netinstisis.NetworkInstance_Protocol_IsisPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
}

func setOverloadBit(t *testing.T, dut *ondatra.DUTDevice, set bool) {
	t.Helper()
	t.Logf("Setting the IS-IS overload bit to %v", set)
	gnmi.Update(t, dut, isisPath(dut).Global().LspBit().OverloadBit().SetBit().Config(), set)
}

// verifyOverloadBit confirms the overload bit telemetry reflects the configured value on DUT.
func verifyOverloadBit(t *testing.T, dut *ondatra.DUTDevice, want bool) error {
	t.Helper()
	setBit := isisPath(dut).Global().LspBit().OverloadBit().SetBit().State()
	_, ok := gnmi.Watch(t, dut, setBit, watchTimeout, func(val *ygnmi.Value[bool]) bool {
		got, present := val.Val()
		if !present {
			return !want && deviations.MissingValueForDefaults(dut)
		}
		return got == want
	}).Await(t)
	if !ok {
		return fmt.Errorf("verifyOverloadBit: IS-IS overload-bit set-bit state on %v: want %v", dut.Name(), want)
	}
	return nil
}

// verifyOverloadBitAdvertised confirms the ATE learns the DUT Level-2 LSP with the overload flag set to wanted value.
func verifyOverloadBitAdvertised(t *testing.T, otg *otg.OTG, want bool) error {
	t.Helper()
	dutLSPIDPrefix := strings.ReplaceAll(sysID, ".", "") + "-"
	query := gnmi.OTG().IsisRouter(port1IsisRouter).LinkStateDatabase().State()
	_, ok := gnmi.Watch(t, otg, query, stateWatchTimeout, func(val *ygnmi.Value[*otgtelemetry.IsisRouter_LinkStateDatabase]) bool {
		db, present := val.Val()
		if !present {
			return false
		}
		found, overloaded := false, false
		for _, lsp := range db.Lsps {
			if lsp.GetPduType() != otgtelemetry.Lsps_PduType_LEVEL_2 || !strings.HasPrefix(lsp.GetLspId(), dutLSPIDPrefix) {
				continue
			}
			found = true
			for _, flag := range lsp.GetFlags() {
				if flag == otgtelemetry.Lsps_Flags_OVERLOAD {
					overloaded = true
				}
			}
		}
		return found && overloaded == want
	}).Await(t)
	if !ok {
		return fmt.Errorf("verifyOverloadBitAdvertised: ATE did not learn DUT Level-2 LSP %s* with overload flag %v", dutLSPIDPrefix, want)
	}
	return nil
}

// verifyAdjacencyStability confirms every intfs adjacency was sampled and none left the UP state.
func verifyAdjacencyStability(dut *ondatra.DUTDevice, samples []*ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState], intfs []string) error {
	if len(samples) == 0 {
		return fmt.Errorf("verifyAdjacencyStability: got no IS-IS adjacency state samples, want adjacencies reporting UP")
	}
	var errs []error
	seen := map[string]bool{}
	for _, sample := range samples {
		state, present := sample.Val()
		if !present || state != oc.Isis_IsisInterfaceAdjState_UP {
			errs = append(errs, fmt.Errorf("verifyAdjacencyStability: IS-IS adjacency %v: got %v, want UP", sample.Path, state))
		}
		for _, elem := range sample.Path.GetElem() {
			if id, ok := elem.GetKey()["interface-id"]; ok && elem.GetName() == "interface" {
				seen[id] = true
			}
		}
	}
	for _, intf := range intfs {
		if id := cfgplugins.InterfaceRefID(dut, intf); !seen[id] {
			errs = append(errs, fmt.Errorf("verifyAdjacencyStability: IS-IS interface %s: got no adjacency samples, want adjacency UP", id))
		}
	}
	return errors.Join(errs...)
}

func bgpNeighborPath(dut *ondatra.DUTDevice) *netinstbgp.NetworkInstance_Protocol_Bgp_NeighborPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Bgp().Neighbor(atePort1.IPv4)
}

// verifyBGPEstablished confirms the iBGP session to the DUT loopback is up.
func verifyBGPEstablished(t *testing.T, dut *ondatra.DUTDevice) error {
	t.Helper()
	_, ok := gnmi.Watch(t, dut, bgpNeighborPath(dut).SessionState().State(), stateWatchTimeout, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		state, present := val.Val()
		return present && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
	}).Await(t)
	if !ok {
		return fmt.Errorf("verifyBGPEstablished: iBGP session to %v: got not ESTABLISHED, want ESTABLISHED", atePort1.IPv4)
	}
	return nil
}

// verifyBGPNoFlap confirms the iBGP established-transitions counter has not incremented since before.
func verifyBGPNoFlap(t *testing.T, dut *ondatra.DUTDevice, before uint64) error {
	t.Helper()
	if got := gnmi.Get(t, dut, bgpNeighborPath(dut).EstablishedTransitions().State()); got != before {
		return fmt.Errorf("verifyBGPNoFlap: iBGP session to %v established-transitions: got %d, want %d", atePort1.IPv4, got, before)
	}
	return nil
}

func runMetricDrain(t *testing.T, dut *ondatra.DUTDevice, otg *otg.OTG, ateCfg gosnappi.Config, s *dutState) error {
	t.Helper()
	t.Log("Description: IS-IS Metric Drain (Trunk Interfaces)")
	var errs []error

	ecmpFlows := []gosnappi.Flow{
		createFlow(t, ateCfg, flowParams{name: "ecmp-flow-v4", dstPorts: []string{atePort2.Name + cfgplugins.IPv4, atePort3.Name + cfgplugins.IPv4}}),
		createFlow(t, ateCfg, flowParams{name: "ecmp-flow-v6", isV6: true, dstPorts: []string{atePort2.Name + cfgplugins.IPv6, atePort3.Name + cfgplugins.IPv6}}),
	}
	startProtocolsAndAwait(t, dut, otg, ateCfg, s.isisInterfaces())

	// Step 1: Advertise 1,000 IPv4 and 1,000 IPv6 prefixes from ATE connected to trunk-2 and trunk-3 (configured in configureATE).
	// Step 2: Send continuous IPv4 and IPv6 traffic flows from ATE Port-1 to the 2,000 advertised prefixes (ecmpFlows).
	// Step 3: Wait for IS-IS convergence (up to 30s). Validate that steady-state traffic loss is 0% and traffic transits via trunk-2 and trunk-3.
	t.Log("Step 1-3: Validating steady-state traffic is load-balanced over trunk-2 and trunk-3 with 0% loss")
	if err := runTrafficFlows(t, dut, otg, ecmpFlows, 2); err != nil {
		errs = append(errs, err)
	}

	// Step 4: Change the ISIS metric of trunk-2 to 1000 via gNMI Set.
	t.Logf("Step 4: Changing ISIS metric on trunk-2 (%s) to %d", s.agg2ID, drainMetric)
	changeISISMetric(t, dut, s.agg2ID, drainMetric)

	// Step 5: Validate that 100% of the traffic transits via trunk-3 only. Verify steady-state traffic loss is 0%.
	t.Log("Step 5: Validating 100% of traffic transits trunk-3 only with 0% steady-state loss")
	if err := runTrafficFlows(t, dut, otg, ecmpFlows, 1); err != nil {
		errs = append(errs, err)
	}

	// Step 6: Revert the ISIS metric on trunk-2 back to original value. Validate traffic recovers and is load-balanced over trunk-2 and trunk-3.
	t.Logf("Step 6: Reverting ISIS metric on trunk-2 (%s) back to %d and verifying traffic recovery", s.agg2ID, baseMetric)
	changeISISMetric(t, dut, s.agg2ID, baseMetric)
	if err := runTrafficFlows(t, dut, otg, ecmpFlows, 2); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

func runOverloadBitDrain(t *testing.T, dut *ondatra.DUTDevice, otg *otg.OTG, ateCfg gosnappi.Config, s *dutState) error {
	t.Helper()
	t.Log("Description: IS-IS Overload Bit Drain")
	var errs []error

	ateCfg.Flows().Clear()
	dutPort1MAC := gnmi.Get(t, dut, gnmi.OC().Interface(s.port1Name).Ethernet().MacAddress().State())
	ecmpFlows := []gosnappi.Flow{
		createFlow(t, ateCfg, flowParams{name: "ecmp-flow-v4", dstPorts: []string{atePort2.Name + cfgplugins.IPv4, atePort3.Name + cfgplugins.IPv4}}),
		createFlow(t, ateCfg, flowParams{name: "ecmp-flow-v6", isV6: true, dstPorts: []string{atePort2.Name + cfgplugins.IPv6, atePort3.Name + cfgplugins.IPv6}}),
	}
	localFlows := []gosnappi.Flow{
		createFlow(t, ateCfg, flowParams{name: "loopback-flow-v4", isLocal: true, dstMAC: dutPort1MAC, dstIP: s.loopback.IPv4}),
		createFlow(t, ateCfg, flowParams{name: "loopback-flow-v6", isV6: true, isLocal: true, dstMAC: dutPort1MAC, dstIP: s.loopback.IPv6}),
	}
	startProtocolsAndAwait(t, dut, otg, ateCfg, s.isisInterfaces())

	allFlows := make([]gosnappi.Flow, 0, len(ecmpFlows)+len(localFlows))
	allFlows = append(allFlows, ecmpFlows...)
	allFlows = append(allFlows, localFlows...)

	// Step 1: Ensure ATE Port-2 advertises transit networks (configured in configureATE).
	// Step 2: Establish an iBGP session from ATE Port-1 to DUT Loopback interface to simulate control plane traffic.
	// Step 3: Send transit traffic (ATE Port-1 -> DUT -> ATE Port-2) and local traffic (ATE Port-1 -> DUT Loopback).
	t.Log("Step 1-3: Validating steady-state transit traffic and iBGP session before draining. Validating local traffic to the DUT loopback before draining")
	if err := runTrafficFlows(t, dut, otg, allFlows, 2); err != nil {
		errs = append(errs, err)
	}
	if err := verifyBGPEstablished(t, dut); err != nil {
		errs = append(errs, err)
	}
	bgpTransitionsBefore := gnmi.Get(t, dut, bgpNeighborPath(dut).EstablishedTransitions().State())

	// Start collecting adjacency state before the overload bit is set so Step 8 covers the toggle.
	adjQuery := isisPath(dut).InterfaceAny().LevelAny().AdjacencyAny().AdjacencyState().State()
	adjCollector := gnmi.CollectAll(t, dut, adjQuery, stabilityWindow)

	// Step 4: Set the ISIS Overload bit to true via gNMI Set.
	t.Log("Step 4: Setting the IS-IS Overload bit to true")
	setOverloadBit(t, dut, true)

	// Step 5: Use gNMI Get/Watch to verify telemetry state reflects true.
	t.Log("Step 5: Verifying telemetry state set-bit is true")
	if err := verifyOverloadBit(t, dut, true); err != nil {
		errs = append(errs, err)
	}

	// Step 6: Wait for convergence. Verify that ate learns the IS-IS overload flag from the DUT LSP.
	t.Log("Step 6: Verifying the ATE learns the IS-IS overload flag in the DUT Level-2 LSP")
	if err := verifyOverloadBitAdvertised(t, otg, true); err != nil {
		errs = append(errs, err)
	}

	// Step 7: Local loopback traffic (and iBGP session) experiences 0% loss.
	// Step 8: Verify that toggling overload-bit config does not flap or reset existing IS-IS adjacencies (Adjacency Stability).
	t.Logf("Step 7-8: Verifying IS-IS adjacencies remained UP without flapping over %v", stabilityWindow)
	if err := verifyAdjacencyStability(dut, adjCollector.Await(t), s.isisInterfaces()); err != nil {
		errs = append(errs, err)
	}
	t.Log("Verifying local traffic to the DUT loopback experiences 0% loss")
	if err := runTrafficFlows(t, dut, otg, localFlows, 0); err != nil {
		errs = append(errs, err)
	}
	if err := verifyBGPEstablished(t, dut); err != nil {
		errs = append(errs, err)
	}
	if err := verifyBGPNoFlap(t, dut, bgpTransitionsBefore); err != nil {
		errs = append(errs, err)
	}

	// Step 9: Clear the ISIS Overload bit by setting it to false.
	t.Log("Step 9: Clearing the IS-IS Overload bit to false")
	setOverloadBit(t, dut, false)

	// Step 10: Verify the telemetry state reflects the change to false.
	t.Log("Step 10: Verifying telemetry state set-bit is false and the ATE learns the cleared overload flag")
	if err := verifyOverloadBit(t, dut, false); err != nil {
		errs = append(errs, err)
	}
	if err := verifyOverloadBitAdvertised(t, otg, false); err != nil {
		errs = append(errs, err)
	}

	// Step 11: Verify that transit IPv4 and IPv6 traffic recovers and is forwarded through DUT with 0% steady-state loss.
	t.Log("Step 11: Verifying transit traffic recovers after clearing the overload bit")
	if err := runTrafficFlows(t, dut, otg, allFlows, 2); err != nil {
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

// deleteProtocols removes BGP, IS-IS and the NI bindings, which must go before the aggregates they reference.
func deleteProtocols(t *testing.T, dut *ondatra.DUTDevice, s *dutState) {
	t.Helper()
	t.Log("Cleanup: deleting BGP, IS-IS and network-instance interface bindings")
	defaultNI := deviations.DefaultNetworkInstance(dut)
	b := &gnmi.SetBatch{}
	gnmi.BatchDelete(b, gnmi.OC().NetworkInstance(defaultNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName).Config())
	gnmi.BatchDelete(b, gnmi.OC().NetworkInstance(defaultNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		niIntfs := s.isisInterfaces()
		if s.loopbackCreated {
			niIntfs = append(niIntfs, s.loopbackName)
		}
		for _, intfName := range niIntfs {
			if intfName != "" {
				gnmi.BatchDelete(b, gnmi.OC().NetworkInstance(defaultNI).Interface(intfName+".0").Config())
			}
		}
	}
	b.Set(t, dut)
}

func deleteAggregates(t *testing.T, dut *ondatra.DUTDevice, s *dutState) {
	t.Helper()
	t.Log("Cleanup: deleting aggregate interfaces")
	for _, agg := range []struct{ id, portID string }{{s.agg2ID, port2ID}, {s.agg3ID, port3ID}} {
		if agg.id != "" {
			cfgplugins.DeleteAggregate(t, dut, agg.id, []*ondatra.Port{dut.Port(t, agg.portID)})
		}
	}
}

// restoreInterfaces removes the test's interface config and restores the captured pre-test leaves.
func restoreInterfaces(t *testing.T, dut *ondatra.DUTDevice, s *dutState) {
	t.Helper()
	t.Log("Cleanup: restoring interfaces")
	b := &gnmi.SetBatch{}
	for _, aggID := range []string{s.agg2ID, s.agg3ID} {
		if aggID != "" {
			gnmi.BatchDelete(b, gnmi.OC().Interface(aggID).Config())
		}
	}
	if s.port1Name != "" {
		p1Path := gnmi.OC().Interface(s.port1Name)
		gnmi.BatchDelete(b, p1Path.Subinterface(0).Config())
	}
	if s.loopbackName != "" {
		lo := gnmi.OC().Interface(s.loopbackName)
		if s.loopbackCreated {
			gnmi.BatchDelete(b, lo.Config())
		} else {
			if s.loopbackAddedIPv4 {
				gnmi.BatchDelete(b, lo.Subinterface(0).Ipv4().Address(s.loopback.IPv4).Config())
			}
			if s.loopbackAddedIPv6 {
				gnmi.BatchDelete(b, lo.Subinterface(0).Ipv6().Address(s.loopback.IPv6).Config())
			}
		}
	}

	for portName, speed := range s.origPortSpeeds {
		speedPath := gnmi.OC().Interface(portName).Ethernet().PortSpeed().Config()
		if speed == oc.IfEthernet_ETHERNET_SPEED_UNSET {
			gnmi.BatchDelete(b, speedPath)
		} else {
			gnmi.BatchReplace(b, speedPath, speed)
		}
	}
	b.Set(t, dut)
}

func TestDrain(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()

	s := &dutState{loopback: dutLoopback}
	// Cleanups run LIFO: protocols and NI bindings, then aggregates, then interfaces.
	t.Cleanup(func() { restoreInterfaces(t, dut, s) })
	t.Cleanup(func() { deleteAggregates(t, dut, s) })
	t.Cleanup(func() { deleteProtocols(t, dut, s) })

	configureDUT(t, dut, s)
	ateCfg := configureATE(s.loopback.IPv4)

	tests := []struct {
		name string
		run  func(t *testing.T) error
	}{
		{
			name: "RT-2.14.1",
			run: func(t *testing.T) error {
				return runMetricDrain(t, dut, otg, ateCfg, s)
			},
		},
		{
			name: "RT-2.14.2",
			run: func(t *testing.T) error {
				return runOverloadBitDrain(t, dut, otg, ateCfg, s)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() {
				t.Log("Subtest cleanup")
				changeISISMetric(t, dut, s.agg2ID, baseMetric)
				setOverloadBit(t, dut, false)
			})
			if err := tc.run(t); err != nil {
				t.Error(err)
			}
		})
	}
}
