package staticencapgueipv4_test

import (
	"fmt"
	"math"
	"net"
	"os"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcap"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	otgconfighelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	plenIPv4 = 30
	plenIPv6 = 127

	// Static and GUE address
	nexthopGroupName   = "GUE-NHG"
	nexthopGroupNameV6 = "GUE-NHGv6"
	GuePolicyName      = "GUE-Policy"
	pnhIPv6            = "fc00:10::1"
	staticpnhIPv6      = "fc00:10::1/128"
	gueDstIPv6         = "2001:DB8:C0FE:AFFE::1"
	staticgueDstIPv6   = "2001:DB8:C0FE:AFFE::1/128"
	trafficDstNetIPv4  = "10.1.1.1"
	trafficDstNetIPv6  = "2001:DB8::10:1:1:1"

	// Source addresses from RFC 2544 (198.18.0.0/15) and RFC 3849 (2001:db8::/32).
	trafficSrcNetIPv4       = "198.18.0.1"
	trafficSrcPrefixIPv4    = "198.18.0.0"
	trafficSrcPrefixLenIPv4 = 24
	trafficSrcNetIPv6       = "2001:db8::aaaa:0"
	trafficSrcPrefixLenIPv6 = 112

	frameSize          = 512
	packetCount        = 12000000
	capturePacketCount = 500
	gueProtocolPort    = 6080
	gueSrcProtocolPort = 5000

	tolerancePct          = 6.0
	tolerance             = 0.06
	maxSingleFlowAttempts = 8
	trafficTimeout        = 3 * time.Minute
	counterWatchTimeout   = 30 * time.Second
	icmpRxWatchTimeout    = 15 * time.Second
)

var (
	dutPort1 = &attrs.Attributes{
		IPv6:    "2001:DB8::192:168:10:0",
		IPv6Len: plenIPv6,
	}

	dutLAG1 = attrs.Attributes{
		Desc:    "DUT to ATE LAG1",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:DB8:20::",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}

	dutLAG2 = attrs.Attributes{
		Desc:    "DUT to ATE LAG2",
		IPv4:    "192.0.2.9",
		IPv4Len: plenIPv4,
		IPv6:    "2001:DB8:30::",
		IPv6Len: plenIPv6,
	}

	activity = oc.Lacp_LacpActivityType_ACTIVE
	period   = oc.Lacp_LacpPeriodType_FAST

	lacpParams = &cfgplugins.LACPParams{
		Activity: &activity,
		Period:   &period,
	}

	dutLagData = []*cfgplugins.DUTAggData{
		{
			Attributes:      dutLAG1,
			OndatraPortsIdx: []int{1, 2},
			LacpParams:      lacpParams,
			AggType:         oc.IfAggregate_AggregationType_LACP,
		},
		{
			Attributes:      dutLAG2,
			OndatraPortsIdx: []int{3},
			LacpParams:      lacpParams,
			AggType:         oc.IfAggregate_AggregationType_LACP,
		},
	}

	atePort1 = &attrs.Attributes{
		IPv6:    "2001:DB8::192:168:10:1",
		IPv6Len: plenIPv6,
	}

	agg2 = &otgconfighelpers.Port{
		Name:        "Port-Channel2",
		AggMAC:      "02:00:01:01:01:03",
		MemberPorts: []string{"port2", "port3"},
		Interfaces:  []*otgconfighelpers.InterfaceProperties{otgIntf2},
		LagID:       2,
		IsLag:       true,
	}

	agg3 = &otgconfighelpers.Port{
		Name:        "Port-Channel3",
		AggMAC:      "02:00:01:01:01:04",
		MemberPorts: []string{"port4"},
		Interfaces:  []*otgconfighelpers.InterfaceProperties{otgIntf3},
		LagID:       3,
		IsLag:       true,
	}

	otgIntf2 = &otgconfighelpers.InterfaceProperties{
		Name:        "ateLag1",
		IPv6:        "2001:DB8:20::1",
		IPv6Gateway: "2001:DB8:20::",
		IPv6Len:     plenIPv6,
		IPv4:        "192.0.2.6",
		IPv4Gateway: "192.0.2.5",
		IPv4Len:     plenIPv4,
		MAC:         "02:00:00:00:01:01",
	}

	otgIntf3 = &otgconfighelpers.InterfaceProperties{
		Name:        "ateLag2",
		IPv6:        "2001:DB8:30::1",
		IPv6Gateway: "2001:DB8:30::",
		IPv6Len:     plenIPv6,
		IPv4:        "192.0.2.10",
		IPv4Gateway: "192.0.2.9",
		IPv4Len:     plenIPv4,
		MAC:         "02:00:00:00:02:02",
	}
)

var capturePorts = []string{"port2", "port3", "port4"}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func mustConfigureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	for _, l := range dutLagData {
		b := &gnmi.SetBatch{}
		// Create LAG interface
		l.LagName = netutil.NextAggregateInterface(t, dut)
		cfgplugins.NewAggregateInterface(t, dut, b, l)
		b.Set(t, dut)
	}
	// Configure GUE Encap
	configureGueEncap(t, dut, []string{gueDstIPv6}, 0)

	t.Log("Configuring Static Routes")

	// Configuring Static Route: IPv4-DST-GUE --> ATE:LAG1:IPv4 & ATE:LAG2:IPv4.
	b := &gnmi.SetBatch{}
	sV4 := &cfgplugins.StaticRouteCfg{
		NetworkInstance: deviations.DefaultNetworkInstance(dut),
		Prefix:          staticgueDstIPv6,
		NextHops: map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{
			"0": oc.UnionString(otgIntf2.IPv6),
			"1": oc.UnionString(otgIntf3.IPv6),
		},
		NexthopGroup: false,
		T:            t,
	}

	if _, err := cfgplugins.NewStaticRouteCfg(b, sV4, dut); err != nil {
		t.Fatalf("Failed to configure IPv4 static route: %v", err)
	}
	b.Set(t, dut)

	// Configuring Static Route: PNH-IPv6 --> IPv4 GUE tunnel.
	sV4 = &cfgplugins.StaticRouteCfg{
		NetworkInstance:  deviations.DefaultNetworkInstance(dut),
		Prefix:           staticpnhIPv6,
		NexthopGroup:     true,
		NexthopGroupName: nexthopGroupName,
		T:                t,
		TrafficType:      oc.Aft_EncapsulationHeaderType_UDPV4,
		PolicyName:       GuePolicyName,
		Rule:             "rule1",
	}

	if _, err := cfgplugins.NewStaticRouteCfg(b, sV4, dut); err != nil {
		t.Fatalf("Failed to configure IPv6 static route: %v", err)
	}
	b.Set(t, dut)

	sV4 = &cfgplugins.StaticRouteCfg{
		NetworkInstance:  deviations.DefaultNetworkInstance(dut),
		Prefix:           staticpnhIPv6,
		NexthopGroup:     true,
		NexthopGroupName: nexthopGroupNameV6,
		T:                t,
		TrafficType:      oc.Aft_EncapsulationHeaderType_UDPV6,
		PolicyName:       GuePolicyName,
		Rule:             "rule2",
	}

	if _, err := cfgplugins.NewStaticRouteCfg(b, sV4, dut); err != nil {
		t.Fatalf("Failed to configure IPv4 static route: %v", err)
	}
	b.Set(t, dut)

	cfgplugins.ConfigureLoadbalance(t, dut)
	port1Name := dut.Port(t, "port1").Name()
	if deviations.LoadBalancePolicyOCUnsupported(dut) && dut.Vendor() == ondatra.ARISTA {
		// On platforms whose baseline enables link-bandwidth UCMP, asymmetric LAG1 (2x100G) and
		// LAG2 (1x100G) would be weighted 2:1 instead of equal-cost 50/50 ECMP. Disable
		// link-bandwidth UCMP for the duration of this ECMP hashing test and restore it on cleanup.
		helpers.GnmiCLIConfig(t, dut, "router general\n   no rib ucmp eligibility mode link-bandwidth all\n")
	}

	t.Cleanup(func() {
		if deviations.LoadBalancePolicyOCUnsupported(dut) && dut.Vendor() == ondatra.ARISTA {
			helpers.GnmiCLIConfig(t, dut, "router general\n   rib ucmp eligibility mode link-bandwidth all\n")
			helpers.GnmiCLIConfig(t, dut, `
load-balance policies
   load-balance sand profile default
      default fields ipv4
      default fields ipv6
      default fields l4
      default fields mpls
      default packet-type gue
`)
		}
		if deviations.QosClassificationOCUnsupported(dut) && dut.Vendor() == ondatra.ARISTA {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf(`
interface %s
   no service-policy type qos input policy1
no qos rewrite dscp
no policy-map type quality-of-service policy1
`, port1Name))
		}
		if deviations.NextHopGroupOCUnsupported(dut) {
			cfgplugins.InterfacePolicyForwardingApply(t, dut, cfgplugins.OcPolicyForwardingParams{
				InterfaceName:    port1Name,
				PolicyName:       GuePolicyName,
				RemovePolicyName: true,
			})
		}
		if deviations.StaticRouteToNHGOCUnsupported(dut) && dut.Vendor() == ondatra.ARISTA {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf(`
no ipv6 route %s nexthop-group %s
no ipv6 route %s nexthop-group %s
traffic-policies
   no traffic-policy %s
`, staticpnhIPv6, nexthopGroupName, staticpnhIPv6, nexthopGroupNameV6, GuePolicyName))
		}
		cleanupBatch := &gnmi.SetBatch{}
		_, _ = cfgplugins.NewStaticRouteCfg(cleanupBatch, &cfgplugins.StaticRouteCfg{
			NetworkInstance:   deviations.DefaultNetworkInstance(dut),
			Prefix:            staticgueDstIPv6,
			RemoveStaticRoute: true,
		}, dut)
		if !deviations.StaticRouteToNHGOCUnsupported(dut) {
			_, _ = cfgplugins.NewStaticRouteCfg(cleanupBatch, &cfgplugins.StaticRouteCfg{
				NetworkInstance:   deviations.DefaultNetworkInstance(dut),
				Prefix:            staticpnhIPv6,
				RemoveStaticRoute: true,
			}, dut)
		}
		cleanupBatch.Set(t, dut)
		cfgplugins.RemoveNextHopGroupConfigForIpOverUdp(t, dut, cfgplugins.NexthopGroupUDPParams{
			IPFamily:       "V4Udp",
			NexthopGrpName: nexthopGroupName,
		})
		cfgplugins.RemoveNextHopGroupConfigForIpOverUdp(t, dut, cfgplugins.NexthopGroupUDPParams{
			IPFamily:       "V6Udp",
			NexthopGrpName: nexthopGroupNameV6,
		})
	})
}

// configureGueTunnel configures a GUE tunnel with optional ToS and TTL.
func configureGueEncap(t *testing.T, dut *ondatra.DUTDevice, dstAddr []string, ttl uint8) {
	t.Helper()
	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))

	v4NexthopUDPParams := cfgplugins.NexthopGroupUDPParams{
		IPFamily:           "V4Udp",
		NexthopGrpName:     nexthopGroupName,
		Index:              "0",
		SrcIp:              dutPort1.IPv6,
		SrcInterface:       dut.Port(t, "port1").Name(),
		DstIp:              dstAddr,
		TTL:                ttl,
		DstUdpPort:         gueProtocolPort,
		NetworkInstanceObj: ni,
		DeleteTtl:          false,
	}
	// Create nexthop group for v4
	cfgplugins.NextHopGroupConfigForIpOverUdp(t, dut, v4NexthopUDPParams)

	v6NexthopUDPParams := cfgplugins.NexthopGroupUDPParams{
		IPFamily:           "V6Udp",
		NexthopGrpName:     nexthopGroupNameV6,
		Index:              "1",
		SrcIp:              dutPort1.IPv6,
		SrcInterface:       dut.Port(t, "port1").Name(),
		DstIp:              dstAddr,
		TTL:                ttl,
		DstUdpPort:         gueProtocolPort,
		NetworkInstanceObj: ni,
		DeleteTtl:          false,
	}
	// Create nexthop group for v4
	cfgplugins.NextHopGroupConfigForIpOverUdp(t, dut, v6NexthopUDPParams)

	// Apply traffic policy on interface
	if deviations.NextHopGroupOCUnsupported(dut) {
		interfacePolicyParams := cfgplugins.OcPolicyForwardingParams{
			InterfaceName: dut.Port(t, "port1").Name(),
			PolicyName:    GuePolicyName,
		}
		cfgplugins.InterfacePolicyForwardingApply(t, dut, interfacePolicyParams)
	}
}

type tunnelCfg struct {
	policyName       string
	protocolType     string
	nexthopGroupName string
	index            string
	tos              uint8
	ttl              uint8
	deleteTos        bool
	deleteTtl        bool
}

func configureTosTtlOnTunnel(t *testing.T, dut *ondatra.DUTDevice, cfg *tunnelCfg) {
	t.Helper()

	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))

	if cfg.tos != 0 || cfg.deleteTos {
		nexthopUDPParams := cfgplugins.NexthopGroupUDPParams{
			IPFamily:           cfg.protocolType,
			NexthopGrpName:     cfg.nexthopGroupName,
			DstUdpPort:         gueProtocolPort,
			Index:              cfg.index,
			NetworkInstanceObj: ni,
			DSCP:               cfg.tos,
			DeleteDSCP:         cfg.deleteTos,
			SrcIp:              dut.Port(t, "port1").Name(),
		}
		cfgplugins.NextHopGroupConfigForIpOverUdp(t, dut, nexthopUDPParams)
	}

	if cfg.ttl != 0 || cfg.deleteTtl {

		nexthopUDPParams := cfgplugins.NexthopGroupUDPParams{
			IPFamily:           cfg.protocolType,
			NexthopGrpName:     cfg.nexthopGroupName,
			DstUdpPort:         gueProtocolPort,
			TTL:                cfg.ttl,
			Index:              cfg.index,
			NetworkInstanceObj: ni,
			DeleteTtl:          cfg.deleteTtl,
		}

		cfgplugins.NextHopGroupConfigForIpOverUdp(t, dut, nexthopUDPParams)
	}

}

// configureATE creates the base OTG configuration.
func configureATE(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	devices := bs.ATETop.Devices().Items()
	bgp6Peer := devices[0].Bgp().Ipv6Interfaces().Items()[0].Peers().Items()[0]

	// Configure IPv4-DST-NET/32 and IPv6-DST-NET/128 routes to DUT
	v4Route := bgp6Peer.V4Routes().Add().SetName("v4Net")
	v4Route.Addresses().Add().SetAddress(trafficDstNetIPv4).SetPrefix(32).SetCount(1)
	v4Route.SetNextHopIpv6Address(pnhIPv6).SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV6).SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)

	v6Route := bgp6Peer.V6Routes().Add().SetName("v6Net")
	v6Route.Addresses().Add().SetAddress(trafficDstNetIPv6).SetPrefix(128).SetCount(1)
	v6Route.SetNextHopIpv6Address(pnhIPv6).SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)

	// Advertise traffic source networks via ATE:Port1 so DUT can route ICMP/ICMPv6
	// Time Exceeded replies back to ATE:Port1 during TTL=1/HopLimit=1 tests.
	v4SrcRoute := bgp6Peer.V4Routes().Add().SetName("v4SrcNet")
	v4SrcRoute.Addresses().Add().SetAddress(trafficSrcPrefixIPv4).SetPrefix(trafficSrcPrefixLenIPv4).SetCount(1)
	v4SrcRoute.SetNextHopIpv6Address(atePort1.IPv6).SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV6).SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)

	v6SrcRoute := bgp6Peer.V6Routes().Add().SetName("v6SrcNet")
	v6SrcRoute.Addresses().Add().SetAddress(trafficSrcNetIPv6).SetPrefix(trafficSrcPrefixLenIPv6).SetCount(1)
	v6SrcRoute.SetNextHopIpv6Address(atePort1.IPv6).SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)

	// Create a slice of aggPortData for easier iteration
	aggs := []*otgconfighelpers.Port{agg2, agg3}

	// Configure OTG Interfaces
	for _, agg := range aggs {
		otgconfighelpers.ConfigureNetworkInterface(t, bs.ATETop, bs.ATE, agg)
	}

}

func createFlow(otgConfig gosnappi.Config, flowName string, flowtype string, ipAddr string, tos int, ttl uint32, singleFlow bool, dstport uint32, srcPort uint32, pkts uint32) {
	otgConfig.Flows().Clear()
	flow := otgConfig.Flows().Add().SetName(flowName)
	flow.TxRx().Device().
		SetTxNames([]string{otgConfig.Ports().Items()[0].Name() + ".IPv6"}).
		SetRxNames([]string{agg2.Interfaces[0].Name + ".IPv6", agg3.Interfaces[0].Name + ".IPv6"})

	flow.Metrics().SetEnable(true)
	flow.Size().SetFixed(frameSize)
	flow.Rate().SetPercentage(10)
	flow.Duration().FixedPackets().SetPackets(pkts)

	e1 := flow.Packet().Add().Ethernet()
	e1.Dst().Auto()

	// Adding inner IP + UDP header
	if flowtype == "ipv4" {
		v4 := flow.Packet().Add().Ipv4()
		if singleFlow {
			v4.Src().SetValue(trafficSrcNetIPv4)
			v4.Dst().SetValue(ipAddr)
			udp := flow.Packet().Add().Udp()
			udp.DstPort().SetValue(dstport)
			udp.SrcPort().SetValue(srcPort)
		} else {
			v4.Src().Increment().SetStart(trafficSrcNetIPv4).SetCount(256)
			v4.Dst().Increment().SetStart(ipAddr).SetCount(256)
			// Use coprime port counts with the 256-step IP increment to produce
			// 256*257 = 65,792 distinct 5-tuples (>65,000 per README).
			udp := flow.Packet().Add().Udp()
			udp.DstPort().Increment().SetStart(dstport).SetCount(251)
			udp.SrcPort().Increment().SetStart(srcPort).SetCount(257)
		}
		v4.Priority().Tos().Precedence().SetValue(uint32(tos >> 5))
		v4.TimeToLive().SetValue(ttl)
	} else {
		v6 := flow.Packet().Add().Ipv6()
		if singleFlow {
			v6.Src().SetValue(trafficSrcNetIPv6)
			v6.Dst().SetValue(ipAddr)
			udp := flow.Packet().Add().Udp()
			udp.DstPort().SetValue(dstport)
			udp.SrcPort().SetValue(srcPort)
		} else {
			v6.Src().Increment().SetStart(trafficSrcNetIPv6).SetCount(256)
			v6.Dst().Increment().SetStart(ipAddr).SetCount(256)
			// Use coprime port counts with the 256-step IP increment to produce
			// 256*257 = 65,792 distinct 5-tuples (>65,000 per README).
			udp := flow.Packet().Add().Udp()
			udp.DstPort().Increment().SetStart(dstport).SetCount(251)
			udp.SrcPort().Increment().SetStart(srcPort).SetCount(257)
		}
		v6.TrafficClass().SetValue(uint32(tos))
		v6.HopLimit().SetValue(ttl)
	}
}

// getDUTOutUnicastPkts fetches OutUnicastPkts for all given DUT ports in a single gNMI batch.
func getDUTOutUnicastPkts(t *testing.T, dut *ondatra.DUTDevice, ports []string) map[string]uint64 {
	t.Helper()
	batch := gnmi.OCBatch()
	portNames := make(map[string]string, len(ports))
	for _, p := range ports {
		name := dut.Port(t, p).Name()
		portNames[p] = name
		batch.AddPaths(gnmi.OC().Interface(name).Counters().OutUnicastPkts())
	}
	root, present := gnmi.Lookup(t, dut, batch.State()).Val()
	counts := make(map[string]uint64, len(ports))
	if !present || root == nil {
		t.Errorf("get IsPresent status for DUT OutUnicastPkts batch: got false, want true")
		return counts
	}
	for _, p := range ports {
		intf := root.GetInterface(portNames[p])
		if intf == nil || intf.Counters == nil || intf.Counters.OutUnicastPkts == nil {
			t.Errorf("get IsPresent status for DUT port %s (%s) OutUnicastPkts: got false, want true", p, portNames[p])
			continue
		}
		counts[p] = intf.GetCounters().GetOutUnicastPkts()
	}
	return counts
}

// pushConfigAndStartProtocols pushes the OTG config, starts protocols, waits for DUT LAGs,
// BGP sessions, and IPv6 neighbor resolution (ND) to settle before starting traffic.
func pushConfigAndStartProtocols(t *testing.T, bs *cfgplugins.BGPSession) {
	t.Helper()
	bs.ATE.OTG().PushConfig(t, bs.ATETop)
	t.Log("Start ATE protocols and verify BGP session")
	bs.ATE.OTG().StartProtocols(t)

	for _, l := range dutLagData {
		gnmi.Await(t, bs.DUT, gnmi.OC().Interface(l.LagName).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
		for _, idx := range l.OndatraPortsIdx {
			portID := fmt.Sprintf("port%d", idx+1)
			portName := bs.DUT.Port(t, portID).Name()
			gnmi.Await(t, bs.DUT, gnmi.OC().Interface(portName).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
			_, ok := gnmi.Watch(t, bs.DUT, gnmi.OC().Lacp().Interface(l.LagName).Member(portName).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.Lacp_Interface_Member]) bool {
				m, present := v.Val()
				return present && m != nil && m.GetCollecting() && m.GetDistributing()
			}).Await(t)
			if !ok {
				t.Fatalf("LACP member %s (%s) on %s did not reach collecting/distributing within 2m", portID, portName, l.LagName)
			}
		}
	}
	t.Log("Verify DUT BGP sessions up")
	cfgplugins.VerifyDUTBGPEstablished(t, bs.DUT)
	t.Log("Verify OTG BGP sessions up")
	cfgplugins.VerifyOTGBGPEstablished(t, bs.ATE)
	t.Log("Wait for OTG IPv6 neighbor resolution")
	otgutils.WaitForARP(t, bs.ATE.OTG(), bs.ATETop, "IPv6")
}

// verifyTraffic checks packet counts, ECMP load balancing between LAG1 and LAG2,
// and intra-LAG load balancing across LAG1's two member ports.
func verifyTraffic(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, config gosnappi.Config, flowName string, baselineDUTPkts map[string]uint64) {
	t.Helper()
	otg := ate.OTG()
	otgutils.LogPortMetrics(t, otg, config)
	otgutils.LogFlowMetrics(t, otg, config)

	txPkts := gnmi.Get(t, otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State())
	if txPkts == 0 {
		t.Fatal("ATE did not send any packets")
	}

	var totalRxPkts, lag1RxPkts, lag2RxPkts uint64
	portRxPkts := make(map[string]uint64, len(capturePorts))

	for _, portName := range capturePorts {
		rxPkts := gnmi.Get(t, otg, gnmi.OTG().Port(ate.Port(t, portName).ID()).Counters().InFrames().State())
		portRxPkts[portName] = rxPkts
		totalRxPkts += rxPkts
	}

	lossPct := (float64(txPkts) - float64(totalRxPkts)) * 100 / float64(txPkts)
	if lossPct > tolerancePct {
		t.Errorf("high packet loss detected: got %f%%, want < %f%%", lossPct, tolerancePct)
	} else {
		t.Logf("Packet loss is within tolerance: %f%%", lossPct)
	}
	if totalRxPkts == 0 {
		t.Fatal("ATE did not receive any packets on egress ports")
	}

	var totalEgressDelta uint64
	for _, egressPort := range capturePorts {
		port := dut.Port(t, egressPort)
		base := baselineDUTPkts[egressPort]
		wantMinDelta := uint64(float64(portRxPkts[egressPort]) * (1 - tolerance))
		egressPktPath := gnmi.OC().Interface(port.Name()).Counters().OutUnicastPkts().State()
		val, ok := gnmi.Watch(t, dut, egressPktPath, counterWatchTimeout, func(v *ygnmi.Value[uint64]) bool {
			curr, present := v.Val()
			return present && curr >= base && (curr-base) >= wantMinDelta
		}).Await(t)
		if !ok {
			t.Errorf("timed out after %v waiting for DUT port %s (%s) OutUnicastPkts delta >= %d", counterWatchTimeout, egressPort, port.Name(), wantMinDelta)
		}
		var curr uint64
		var present bool
		if val != nil {
			curr, present = val.Val()
		}
		if !present {
			t.Errorf("get IsPresent status for path %q: got false, want true", egressPktPath)
			continue
		}
		if curr < base {
			t.Errorf("DUT port %s (%s) OutUnicastPkts wrapped/reset: got %d, baseline %d", egressPort, port.Name(), curr, base)
			continue
		}
		delta := curr - base
		t.Logf("DUT port %s (%s) OutUnicastPkts delta=%d (baseline=%d, curr=%d, ATE Rx=%d)", egressPort, port.Name(), delta, base, curr, portRxPkts[egressPort])
		totalEgressDelta += delta
	}

	dutLossPct := math.Abs(float64(txPkts)-float64(totalEgressDelta)) * 100 / float64(txPkts)
	if dutLossPct < tolerancePct {
		t.Logf("DUT egress OutUnicastPkts delta (%d) matches ATE Tx (%d) within tolerance (%.2f%%)", totalEgressDelta, txPkts, dutLossPct)
	} else {
		t.Errorf("DUT egress OutUnicastPkts delta (%d) does not match ATE Tx (%d): diff %.2f%%, want < %.2f%%", totalEgressDelta, txPkts, dutLossPct, tolerancePct)
	}

	lag1RxPkts = portRxPkts["port2"] + portRxPkts["port3"]
	lag2RxPkts = portRxPkts["port4"]
	t.Logf("LAG1 received %d packets (port2=%d, port3=%d), LAG2 received %d packets (port4=%d)", lag1RxPkts, portRxPkts["port2"], portRxPkts["port3"], lag2RxPkts, portRxPkts["port4"])
	ecmpError := math.Abs(float64(lag1RxPkts)-float64(lag2RxPkts)) / float64(totalRxPkts)
	if ecmpError > tolerance {
		t.Errorf("ecmp hashing between LAG1 and LAG2 is unbalanced. Difference: %f%%, want < %f%%", ecmpError*100, tolerance*100)
	} else {
		t.Logf("ECMP hashing between LAGs is balanced. Difference: %f%%", ecmpError*100)
	}

	if lag1RxPkts == 0 {
		t.Errorf("LAG1 received 0 packets; cannot verify intra-LAG hashing across port2 and port3")
	} else {
		lag1Error := math.Abs(float64(portRxPkts["port2"])-float64(portRxPkts["port3"])) / float64(lag1RxPkts)
		if lag1Error > tolerance {
			t.Errorf("intra-LAG hashing within LAG1 (port2=%d, port3=%d) is unbalanced. Difference: %f%%, want < %f%%", portRxPkts["port2"], portRxPkts["port3"], lag1Error*100, tolerance*100)
		} else {
			t.Logf("Intra-LAG hashing within LAG1 is balanced. Difference: %f%%", lag1Error*100)
		}
	}
}

func enableCapture(t *testing.T, config gosnappi.Config, portNames []string) {
	t.Helper()
	config.Captures().Clear()
	for _, portName := range portNames {
		t.Logf("Configuring packet capture for OTG port: %s", portName)
		cap := config.Captures().Add()
		cap.SetName(portName)
		cap.SetPortNames([]string{portName})
		cap.SetFormat(gosnappi.CaptureFormat.PCAP)
	}
}

func mustProcessCapture(t *testing.T, otg *otg.OTG, port string) string {
	t.Helper()
	bytes := otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(port))
	if len(bytes) == 0 {
		t.Errorf("capture on OTG port %s returned 0 bytes", port)
		return ""
	}
	capture, err := os.CreateTemp("", "pcap")
	if err != nil {
		t.Fatalf("ERROR: Could not create temporary pcap file: %v\n", err)
	}
	name := capture.Name()
	t.Cleanup(func() {
		os.Remove(name)
	})
	if _, err := capture.Write(bytes); err != nil {
		capture.Close()
		t.Fatalf("ERROR: Could not write bytes to pcap file: %v\n", err)
	}
	if err := capture.Close(); err != nil {
		t.Fatalf("ERROR: Could not close pcap file: %v\n", err)
	}
	return name
}

func validatePackets(t *testing.T, filename string, protocolType string, outertos, innertos string, outerttl, innerttl uint8, outerPacket bool) {
	t.Helper()
	if filename == "" {
		return
	}
	handle, err := pcap.OpenOffline(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()
	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())

	wantGueDst := net.ParseIP(gueDstIPv6)
	found := false

	for packet := range packetSource.Packets() {
		ipLayer := packet.Layer(layers.LayerTypeIPv6)
		if ipLayer == nil {
			continue
		}
		ipOuterLayer, ok := ipLayer.(*layers.IPv6)
		if !ok || ipOuterLayer == nil || !ipOuterLayer.DstIP.Equal(wantGueDst) {
			// Skip control-plane frames (e.g., ND, BGP, LACP) or unrelated packets.
			continue
		}

		udpLayer := packet.Layer(layers.LayerTypeUDP)
		udp, ok := udpLayer.(*layers.UDP)
		if !ok || udp == nil || udp.DstPort != gueProtocolPort {
			t.Errorf("packet destined to GUE tunnel %s missing expected UDP port %d", gueDstIPv6, gueProtocolPort)
			return
		}

		found = true
		t.Logf("Matched encapsulated GUE packet (outer dst=%s, outer TC=0x%X, outer HopLimit=%d, UDP dstPort=%d)", ipOuterLayer.DstIP, ipOuterLayer.TrafficClass, ipOuterLayer.HopLimit, udp.DstPort)

		if outerPacket {
			validateOuterPacket(t, ipOuterLayer, outertos, outerttl)
		}

		var gotInnerPacketTOS, gotInnerttl uint8
		dscp := ""

		switch protocolType {
		case "ipv4":
			innerPacket := gopacket.NewPacket(udp.Payload, layers.LayerTypeIPv4, gopacket.Default)
			ipLayer := innerPacket.Layer(layers.LayerTypeIPv4)
			if ipLayer == nil {
				t.Errorf("inner layer of type %s not found", protocolType)
				return
			}
			ip, _ := ipLayer.(*layers.IPv4)
			gotInnerPacketTOS = ip.TOS
			dscp = fmt.Sprintf("0x%X", gotInnerPacketTOS)
			gotInnerttl = ip.TTL
		case "ipv6":
			innerPacket := gopacket.NewPacket(udp.Payload, layers.LayerTypeIPv6, gopacket.Default)
			ipLayer := innerPacket.Layer(layers.LayerTypeIPv6)
			if ipLayer == nil {
				t.Errorf("inner layer of type %s not found", protocolType)
				return
			}
			ip, _ := ipLayer.(*layers.IPv6)
			gotInnerPacketTOS = ip.TrafficClass
			dscp = fmt.Sprintf("0x%X", gotInnerPacketTOS)
			gotInnerttl = ip.HopLimit
		}

		if innerttl != 0 {
			if innerttl == gotInnerttl {
				t.Logf("TTL matched: expected ttl %d, got ttl %d", innerttl, gotInnerttl)
			} else {
				t.Errorf("ttl mismatch: expected ttl %d, got ttl %d", innerttl, gotInnerttl)
			}
		}
		if innertos != "" {
			if dscp == innertos {
				t.Logf("TOS matched: expected TOS %v, got TOS %v", innertos, dscp)
			} else {
				t.Errorf("tos mismatch: expected TOS %v, got TOS %v", innertos, dscp)
			}
		}
		break
	}

	if !found {
		t.Errorf("no GUE encapsulated packet with outer dst %s and UDP dst port %d found in capture %s", gueDstIPv6, gueProtocolPort, filename)
	}
}

func validateOuterPacket(t *testing.T, outerPacket *layers.IPv6, tos string, ttl uint8) {
	var outerTOS, outerttl uint8
	outerDSCP := ""

	outerttl = outerPacket.HopLimit
	outerTOS = outerPacket.TrafficClass
	outerDSCP = fmt.Sprintf("0x%X", outerTOS)

	if ttl != 0 {
		if outerttl == ttl {
			t.Logf("Outer TTL matched: expected ttl %d, got ttl %d", ttl, outerttl)
		} else {
			t.Errorf("outer TTL mismatch: expected ttl %d, got ttl %d", ttl, outerttl)
		}
	}
	if tos != "" {
		if outerDSCP == tos {
			t.Logf("Outer TOS matched: expected TOS %v, got TOS %v", tos, outerDSCP)
		} else {
			t.Errorf("outer TOS mismatch: expected TOS %v, got TOS %v", tos, outerDSCP)
		}
	}
}

// verifySinglePathTraffic checks that traffic is received on only one egress port.
func verifySinglePathTraffic(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, flowName string) []string {
	t.Helper()
	otg := ate.OTG()

	otgutils.LogFlowMetrics(t, otg, config)

	txPkts := gnmi.Get(t, otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State())
	if txPkts == 0 {
		t.Fatal("ATE did not send any packets")
	}

	var totalRxPkts uint64
	portRxPkts := make(map[string]uint64, len(capturePorts))

	for _, portName := range capturePorts {
		rxPkts := gnmi.Get(t, otg, gnmi.OTG().Port(ate.Port(t, portName).ID()).Counters().InFrames().State())
		portRxPkts[portName] = rxPkts
		totalRxPkts += rxPkts
	}

	lossPct := (float64(txPkts) - float64(totalRxPkts)) * 100 / float64(txPkts)
	if lossPct > tolerancePct {
		t.Errorf("high packet loss detected: got %f%%, want < %f%%", lossPct, tolerancePct)
	} else {
		t.Logf("Packet loss is within tolerance: %f%%", lossPct)
	}

	var activePorts []string
	if totalRxPkts > 0 {
		threshold := uint64(float64(totalRxPkts) * tolerance)
		for _, portName := range capturePorts {
			t.Logf("Single-path check: %s received %d of %d frames", portName, portRxPkts[portName], totalRxPkts)
			if portRxPkts[portName] > threshold {
				activePorts = append(activePorts, portName)
			}
		}
	}

	if len(activePorts) == 0 {
		t.Errorf("no traffic was received on any destination port")
	} else if len(activePorts) > 1 {
		t.Errorf("traffic was received on multiple ports %v, expected only one", activePorts)
	} else {
		t.Logf("Traffic correctly hashed to a single port: %s", activePorts[0])
	}

	return activePorts
}

// captureAndValidateSinglePort runs a short burst with packet capture enabled
// on a single OTG port so active capture ports per ATE card never exceed 1.
func captureAndValidateSinglePort(t *testing.T, bs *cfgplugins.BGPSession, port, flowName, flowType, dstIP string, tos int, singleFlow bool, srcPort uint32, wantOuterToS, wantInnerToS string, wantOuterTTL, wantInnerTTL uint8, checkOuterPkt bool) {
	t.Helper()
	createFlow(bs.ATETop, flowName, flowType, dstIP, tos, 10, singleFlow, gueProtocolPort, srcPort, capturePacketCount)
	enableCapture(t, bs.ATETop, []string{port})
	pushConfigAndStartProtocols(t, bs)

	t.Logf("Starting single-port capture on %s", port)
	cs := otgutils.StartCapture(t, bs.ATE.OTG())
	defer otgutils.StopCapture(t, bs.ATE.OTG(), cs)

	otgutils.RunTrafficAndWaitForTx(t, bs.ATE.OTG(), flowName, capturePacketCount, trafficTimeout)
	otgutils.StopCapture(t, bs.ATE.OTG(), cs)

	capture := mustProcessCapture(t, bs.ATE.OTG(), port)
	validatePackets(t, capture, flowType, wantOuterToS, wantInnerToS, wantOuterTTL, wantInnerTTL, checkOuterPkt)
}

// executeSingleTuplePass sends a single 5-tuple flow with the given UDP source port
// and verifies it hashes to a single egress port.
func executeSingleTuplePass(t *testing.T, bs *cfgplugins.BGPSession, flowName, flowType, dstIP string, srcPort uint32) []string {
	t.Helper()
	createFlow(bs.ATETop, flowName, flowType, dstIP, 0x80, 10, true, gueProtocolPort, srcPort, packetCount)

	bs.ATETop.Captures().Clear()
	pushConfigAndStartProtocols(t, bs)

	t.Log("Starting traffic")
	otgutils.RunTrafficAndWaitForTx(t, bs.ATE.OTG(), flowName, packetCount, trafficTimeout)

	otgutils.LogPortMetrics(t, bs.ATE.OTG(), bs.ATETop)
	otgutils.LogFlowMetrics(t, bs.ATE.OTG(), bs.ATETop)

	t.Log("Verify traffic packets")
	return verifySinglePathTraffic(t, bs.ATE, bs.ATETop, flowName)
}

// runSingleTupleValidation verifies deterministic single-port hashing for a single 5-tuple flow.
// Because LAG2 has a single member (port4) in the 4-link topology, if the initial tuple hashes to
// port4, it probes additional UDP source ports until a single 5-tuple lands on 2-member LAG1
// (port2 or port3), proving both single-LAG ECMP pinning and single-member LAG pinning.
func runSingleTupleValidation(t *testing.T, bs *cfgplugins.BGPSession, flowName, flowType, dstIP string) {
	t.Helper()
	for attempt := 0; attempt < maxSingleFlowAttempts; attempt++ {
		srcPort := uint32(gueSrcProtocolPort + attempt)
		activePorts := executeSingleTuplePass(t, bs, flowName, flowType, dstIP, srcPort)
		if len(activePorts) != 1 {
			return
		}
		if activePorts[0] == "port2" || activePorts[0] == "port3" {
			t.Logf("Verified single 5-tuple hashing onto a single member (%s) of multi-member LAG1 (attempt %d)", activePorts[0], attempt+1)
			captureAndValidateSinglePort(t, bs, activePorts[0], flowName, flowType, dstIP, 0x80, true, srcPort, "0x80", "0x80", 64, 9, true)
			return
		}
		t.Logf("Single 5-tuple (srcPort=%d) hashed to 1-member LAG2 (%s); probing another 5-tuple to also verify single-member pinning within 2-member LAG1", srcPort, activePorts[0])
	}
	t.Errorf("none of %d single 5-tuple probes hashed onto 2-member LAG1 (port2/port3); could not verify intra-LAG single-member pinning", maxSingleFlowAttempts)
}

// verifyTTLDropAndICMP verifies that the TTL=1 flow is dropped and ICMP Time Exceeded responses are received.
func verifyTTLDropAndICMP(t *testing.T, ate *ondatra.ATEDevice, config gosnappi.Config, flowname, flowType, captureName string) {
	t.Helper()
	otg := ate.OTG()

	otgutils.LogPortMetrics(t, otg, config)
	otgutils.LogFlowMetrics(t, otg, config)

	outTxPkts := gnmi.Get(t, otg, gnmi.OTG().Flow(flowname).Counters().OutPkts().State())
	if outTxPkts == 0 {
		t.Fatal("ATE did not send any packets for the TTL=1 flow")
	}

	flowInPkts := gnmi.Get(t, otg, gnmi.OTG().Flow(flowname).Counters().InPkts().State())
	if flowInPkts > 0 {
		t.Errorf("received %d packets for flow %s on destination ports, but expected 0 due to TTL expiry", flowInPkts, flowname)
	} else {
		t.Logf("Successfully verified that 0 packets for flow %s were received at the GUE destinations", flowname)
	}

	if captureName == "" {
		t.Errorf("no capture file available on port1 to verify %s ICMP Time Exceeded response", flowType)
		return
	}
	handle, err := pcap.OpenOffline(captureName)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Close()

	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
	foundTimeExceeded := false
	seenICMPv4 := make(map[string]int)
	seenICMPv6 := make(map[string]int)
	for packet := range packetSource.Packets() {
		if icmpv4Layer := packet.Layer(layers.LayerTypeICMPv4); icmpv4Layer != nil {
			icmpPkt, ok := icmpv4Layer.(*layers.ICMPv4)
			if ok && icmpPkt != nil {
				key := fmt.Sprintf("type=%d,code=%d", icmpPkt.TypeCode.Type(), icmpPkt.TypeCode.Code())
				seenICMPv4[key]++
				if flowType == "ipv4" && icmpPkt.TypeCode.Type() == layers.ICMPv4TypeTimeExceeded && icmpPkt.TypeCode.Code() == 0 {
					foundTimeExceeded = true
				}
			}
		}
		if icmpv6Layer := packet.Layer(layers.LayerTypeICMPv6); icmpv6Layer != nil {
			icmpPkt, ok := icmpv6Layer.(*layers.ICMPv6)
			if ok && icmpPkt != nil {
				key := fmt.Sprintf("type=%d,code=%d", icmpPkt.TypeCode.Type(), icmpPkt.TypeCode.Code())
				seenICMPv6[key]++
				if flowType == "ipv6" && icmpPkt.TypeCode.Type() == layers.ICMPv6TypeTimeExceeded && icmpPkt.TypeCode.Code() == 0 {
					foundTimeExceeded = true
				}
			}
		}
	}
	t.Logf("Observed ICMP on port1 for %s TTL=1 flow: icmpv4=%v, icmpv6=%v", flowType, seenICMPv4, seenICMPv6)
	if !foundTimeExceeded {
		t.Errorf("did not receive expected %s ICMP Time Exceeded (code 0) response on port1 (seen icmpv4=%v, icmpv6=%v)", flowType, seenICMPv4, seenICMPv6)
	} else {
		t.Logf("PASS: received expected %s ICMP Time Exceeded (code 0) response on port1", flowType)
	}
}

func configureHardwareInit(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	hardwareInitCfg := cfgplugins.NewDUTHardwareInit(t, dut, cfgplugins.FeatureNGPR)
	if hardwareInitCfg == "" {
		return
	}
	cfgplugins.PushDUTHardwareInitConfig(t, dut, hardwareInitCfg)
}

func TestGUEEncap(t *testing.T) {
	cfgplugins.SetPortAttr([]string{"port1"}, dutPort1, atePort1)
	bs := cfgplugins.NewBGPSession(t, cfgplugins.PortCount1, nil)
	bs.WithEBGP(t, []oc.E_BgpTypes_AFI_SAFI_TYPE{oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST}, []string{"port1"}, true, true)

	configureHardwareInit(t, bs.DUT)
	mustConfigureDUT(t, bs.DUT)
	configureATE(t, bs)

	if err := bs.PushDUT(t); err != nil {
		t.Error(err)
	}
	t.Cleanup(func() {
		bs.ATE.OTG().StopProtocols(t)
	})

	encapCases := []struct {
		name          string
		tunnelUpdate  *tunnelCfg
		flowName      string
		flowType      string
		dstIP         string
		flowToS       int
		wantOuterToS  string
		wantInnerToS  string
		wantOuterTTL  uint8
		wantInnerTTL  uint8
		checkOuterPkt bool
	}{
		{
			name:          "RT-3.53.1: IPv4 GUE Encap without explicit ToS/TTL",
			flowName:      "IPv4-GUE-Traffic",
			flowType:      "ipv4",
			dstIP:         trafficDstNetIPv4,
			flowToS:       0x80,
			wantOuterToS:  "0x80",
			wantInnerToS:  "0x80",
			wantOuterTTL:  64,
			wantInnerTTL:  9,
			checkOuterPkt: true,
		},
		{
			name:          "RT-3.53.2: IPv6 traffic GUE encapsulation without explicit ToS/TTL configuration on tunnel",
			flowName:      "IPv6-GUE-Traffic",
			flowType:      "ipv6",
			dstIP:         trafficDstNetIPv6,
			flowToS:       0x80,
			wantOuterToS:  "0x80",
			wantInnerToS:  "0x80",
			wantOuterTTL:  64,
			wantInnerTTL:  9,
			checkOuterPkt: true,
		},
		{
			name: "RT-3.53.3: IPv4 GUE Encap with explicit ToS",
			tunnelUpdate: &tunnelCfg{
				policyName:       "policy1",
				tos:              0x60,
				ttl:              0,
				deleteTos:        false,
				deleteTtl:        false,
				protocolType:     "V4Udp",
				nexthopGroupName: nexthopGroupName,
			},
			flowName:      "IPv4-GUE-Traffic",
			flowType:      "ipv4",
			dstIP:         trafficDstNetIPv4,
			flowToS:       0x80,
			wantOuterToS:  "0x60",
			wantInnerToS:  "0x80",
			wantOuterTTL:  0,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
		{
			// Set the ToS on the packets from ATE and have the DUT copy it to the outer ToS field.
			name:          "RT-3.53.4: IPv6 GUE Encap with explicit ToS",
			flowName:      "IPv6-GUE-Traffic",
			flowType:      "ipv6",
			dstIP:         trafficDstNetIPv6,
			flowToS:       0x60,
			wantOuterToS:  "0x60",
			wantInnerToS:  "0x60",
			wantOuterTTL:  0,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
		{
			name: "RT-3.53.5: IPv4 GUE Encap with explicit TTL",
			tunnelUpdate: &tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V4Udp",
				nexthopGroupName: nexthopGroupName,
				tos:              0,
				ttl:              20,
				deleteTos:        true,
				deleteTtl:        false,
				index:            "0",
			},
			flowName:      "IPv4-GUE-Traffic",
			flowType:      "ipv4",
			dstIP:         trafficDstNetIPv4,
			flowToS:       0x80,
			wantOuterToS:  "",
			wantInnerToS:  "",
			wantOuterTTL:  20,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
		{
			name: "RT-3.53.6: IPv6 GUE Encap with explicit TTL",
			tunnelUpdate: &tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V6Udp",
				nexthopGroupName: nexthopGroupNameV6,
				tos:              0,
				ttl:              20,
				deleteTos:        true,
				deleteTtl:        false,
				index:            "1",
			},
			flowName:      "IPv6-GUE-Traffic",
			flowType:      "ipv6",
			dstIP:         trafficDstNetIPv6,
			flowToS:       0x80,
			wantOuterToS:  "",
			wantInnerToS:  "",
			wantOuterTTL:  20,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
		{
			name: "RT-3.53.7: IPv4 traffic GUE encapsulation with explicit ToS and TTL configuration on tunnel",
			tunnelUpdate: &tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V4Udp",
				nexthopGroupName: nexthopGroupName,
				tos:              0x60,
				ttl:              20,
				deleteTos:        false,
				deleteTtl:        false,
				index:            "0",
			},
			flowName:      "IPv4-GUE-Traffic",
			flowType:      "ipv4",
			dstIP:         trafficDstNetIPv4,
			flowToS:       0x60,
			wantOuterToS:  "0x60",
			wantInnerToS:  "",
			wantOuterTTL:  20,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
		{
			name: "RT-3.53.8: IPv6 traffic GUE encapsulation with explicit ToS and TTL configuration on tunnel",
			tunnelUpdate: &tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V6Udp",
				nexthopGroupName: nexthopGroupNameV6,
				tos:              0x60,
				ttl:              20,
				deleteTos:        false,
				deleteTtl:        false,
				index:            "1",
			},
			flowName:      "IPv6-GUE-Traffic",
			flowType:      "ipv6",
			dstIP:         trafficDstNetIPv6,
			flowToS:       0x60,
			wantOuterToS:  "0x60",
			wantInnerToS:  "",
			wantOuterTTL:  20,
			wantInnerTTL:  0,
			checkOuterPkt: true,
		},
	}

	for _, tc := range encapCases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tunnelUpdate != nil {
				t.Log("Re-configure GUE tunnel ToS/TTL on DUT")
				configureTosTtlOnTunnel(t, bs.DUT, tc.tunnelUpdate)
			}

			createFlow(bs.ATETop, tc.flowName, tc.flowType, tc.dstIP, tc.flowToS, 10, false, gueProtocolPort, gueSrcProtocolPort, packetCount)
			// Run the full 12M-packet throughput/ECMP pass without capture to avoid
			// overflowing the ATE capture buffer, then validate GUE headers on each
			// egress port one at a time with a small capture burst.
			bs.ATETop.Captures().Clear()
			pushConfigAndStartProtocols(t, bs)

			baselineDUTPkts := getDUTOutUnicastPkts(t, bs.DUT, capturePorts)

			t.Log("Starting traffic")
			otgutils.RunTrafficAndWaitForTx(t, bs.ATE.OTG(), tc.flowName, packetCount, trafficTimeout)

			t.Log("Verify traffic packets")
			verifyTraffic(t, bs.DUT, bs.ATE, bs.ATETop, tc.flowName, baselineDUTPkts)

			for _, p := range capturePorts {
				captureAndValidateSinglePort(t, bs, p, tc.flowName, tc.flowType, tc.dstIP, tc.flowToS, false, gueSrcProtocolPort, tc.wantOuterToS, tc.wantInnerToS, tc.wantOuterTTL, tc.wantInnerTTL, tc.checkOuterPkt)
			}
		})
	}

	t.Run("RT-3.53.9: IPv4 traffic GUE encapsulation to a single 5-tuple tunnel", func(t *testing.T) {
		configureTosTtlOnTunnel(t,
			bs.DUT,
			&tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V4Udp",
				nexthopGroupName: nexthopGroupName,
				tos:              0x60,
				ttl:              20,
				deleteTos:        true,
				deleteTtl:        true,
				index:            "0",
			})
		runSingleTupleValidation(t, bs, "IPv4-GUE-Single-Traffic", "ipv4", trafficDstNetIPv4)
	})

	t.Run("RT-3.53.10: IPv6 traffic GUE encapsulation to a single 5-tuple tunnel", func(t *testing.T) {
		configureTosTtlOnTunnel(t, bs.DUT,
			&tunnelCfg{
				policyName:       "policy1",
				protocolType:     "V6Udp",
				nexthopGroupName: nexthopGroupNameV6,
				tos:              0x60,
				ttl:              20,
				deleteTos:        true,
				deleteTtl:        true,
				index:            "1",
			})
		runSingleTupleValidation(t, bs, "IPv6-GUE-Single-Traffic", "ipv6", trafficDstNetIPv6)
	})

	ttlCases := []struct {
		name     string
		flowName string
		flowType string
		dstIP    string
	}{
		{
			name:     "RT-3.53.11: IPv4 traffic with TTL=1",
			flowName: "IPv4-GUE-ttl",
			flowType: "ipv4",
			dstIP:    trafficDstNetIPv4,
		},
		{
			name:     "RT-3.53.12: IPv6 traffic with TTL=1",
			flowName: "IPv6-GUE-ttl",
			flowType: "ipv6",
			dstIP:    trafficDstNetIPv6,
		},
	}

	for _, tc := range ttlCases {
		t.Run(tc.name, func(t *testing.T) {
			createFlow(bs.ATETop, tc.flowName, tc.flowType, tc.dstIP, 0x80, 1, false, gueProtocolPort, gueSrcProtocolPort, packetCount)
			enableCapture(t, bs.ATETop, []string{"port1"})
			pushConfigAndStartProtocols(t, bs)

			port1ID := bs.ATE.Port(t, "port1").ID()
			basePort1Rx := gnmi.Get(t, bs.ATE.OTG(), gnmi.OTG().Port(port1ID).Counters().InFrames().State())

			cs := otgutils.StartCapture(t, bs.ATE.OTG())
			defer otgutils.StopCapture(t, bs.ATE.OTG(), cs)

			t.Log("Starting TTL=1 traffic test")
			otgutils.RunTrafficAndWaitForTx(t, bs.ATE.OTG(), tc.flowName, packetCount, trafficTimeout)

			if _, ok := gnmi.Watch(t, bs.ATE.OTG(), gnmi.OTG().Port(port1ID).Counters().InFrames().State(), icmpRxWatchTimeout, func(v *ygnmi.Value[uint64]) bool {
				curr, present := v.Val()
				return present && curr > basePort1Rx
			}).Await(t); !ok {
				t.Errorf("timed out after %v waiting for port1 InFrames to increase above %d", icmpRxWatchTimeout, basePort1Rx)
			}

			otgutils.StopCapture(t, bs.ATE.OTG(), cs)
			captureName := mustProcessCapture(t, bs.ATE.OTG(), "port1")

			t.Log("Verify TTL=1 packets are dropped and ICMP is returned")
			verifyTTLDropAndICMP(t, bs.ATE, bs.ATETop, tc.flowName, tc.flowType, captureName)
		})
	}
}
