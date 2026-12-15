package weighted_ecmp_test

import (
	"fmt"
	"math/rand"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	ipv4PLen          = 30
	ipv6PLen          = 126
	isisInstance      = "DEFAULT"
	dutAreaAddress    = "49.0001"
	ateAreaAddress    = "49"
	dutSysID          = "1920.0000.2001"
	asn               = 64501
	acceptRoutePolicy = "PERMIT-ALL"
	trafficPPS        = 50000 // Should be 5000000 // Should be 1000 for kne env(SW)
	trafficv6PPS      = 50000 // Should be 5000000 // Should be 1000 for kne env(SW)
	srcTrafficV4      = "198.18.0.0/23"
	srcTrafficV6      = "2001:db8:99::/119"
	dstTrafficV4      = "100.64.1.1"
	dstTrafficV6      = "2001:db8:64:64::1"
	v4Count           = 254
	v6Count           = 1000 // Should be 10000000
	fixedPackets      = 1000000
	lossTolerance     = 0.01
	srcIPCount        = 512
)

type aggPortData struct {
	dutAttr      attrs.Attributes
	dutIPv4      string
	ateIPv4      string
	dutIPv6      string
	ateIPv6      string
	ateAggName   string
	ateAggMAC    string
	ports        []string
	atePortMACs  []string
	ateISISSysID string
	v4Route      string
	v4RouteCount int
	v6Route      string
	v6RouteCount int
}

type portData struct {
	name         string
	dutIPv4      string
	ateIPv4      string
	dutIPv6      string
	ateIPv6      string
	atePortMAC   string
	ateISISSysID string
}

var (
	dutSrc = attrs.Attributes{
		Desc:    "DUT to ATE source",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: ipv4PLen,
		IPv6Len: ipv6PLen,
	}
	dutagg1 = attrs.Attributes{
		Desc:    "DUT to ATE LAG1",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: ipv4PLen,
		IPv6Len: ipv6PLen,
	}
	dutagg2 = attrs.Attributes{
		Desc:    "DUT to ATE LAG2",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::9",
		IPv4Len: ipv4PLen,
		IPv6Len: ipv6PLen,
	}
	ateSrc = portData{
		name:         "srcPort",
		dutIPv4:      "192.0.2.1",
		ateIPv4:      "192.0.2.2",
		dutIPv6:      "2001:db8::1",
		ateIPv6:      "2001:db8::2",
		atePortMAC:   "02:00:01:01:01:02",
		ateISISSysID: "640000000002",
	}

	agg1 = &aggPortData{
		dutAttr:      dutagg1,
		dutIPv4:      "192.0.2.5",
		ateIPv4:      "192.0.2.6",
		dutIPv6:      "2001:db8::5",
		ateIPv6:      "2001:db8::6",
		ateAggName:   "lag1",
		ateAggMAC:    "02:00:01:01:01:04",
		ports:        []string{"port2", "port3"},
		atePortMACs:  []string{"02:00:01:01:01:05", "02:00:01:01:01:06"},
		ateISISSysID: "640000000003",
		v4Route:      "100.64.1.1",
		v4RouteCount: 254,
		v6Route:      "2001:db8:64:64::1",
		v6RouteCount: 1000,
	}
	agg2 = &aggPortData{
		dutAttr:      dutagg2,
		dutIPv4:      "192.0.2.9",
		ateIPv4:      "192.0.2.10",
		dutIPv6:      "2001:db8::9",
		ateIPv6:      "2001:db8::a",
		ateAggName:   "lag2",
		ateAggMAC:    "02:00:01:01:01:07",
		ports:        []string{"port4"},
		atePortMACs:  []string{"02:00:01:01:01:08"},
		ateISISSysID: "640000000004",
		v4Route:      "100.64.1.1",
		v4RouteCount: 254,
		v6Route:      "2001:db8:64:64::1",
		v6RouteCount: 1000,
	}

	aggs = []*aggPortData{agg1, agg2}

	equalDistributionWeights   = []uint64{50, 50}
	unequalDistributionWeights = []uint64{66, 33}

	ecmpTolerance = uint64(1) // Should be 3 for kne env
	vendor        ondatra.Vendor
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}
func TestWeightedECMPForISIS(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	aggIDs := configureDUT(t, dut)
	vendor = dut.Vendor()
	// Enable weighted ECMP in ISIS and set LoadBalancing to Auto
	if !deviations.RibWecmp(dut) {
		b := &gnmi.SetBatch{}
		// isisPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
		isisPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
		gnmi.BatchReplace(b, isisPath.Global().WeightedEcmp().Config(), true)
		if !deviations.WecmpSetWeightUnsupported(dut) {
			for _, aggID := range aggIDs {
				gnmi.BatchReplace(b, isisPath.Interface(aggID).WeightedEcmp().Config(), &oc.NetworkInstance_Protocol_Isis_Interface_WeightedEcmp{
					LoadBalancingWeight: oc.NetworkInstance_Protocol_Isis_Interface_WeightedEcmp_LoadBalancingWeight_Union(oc.WeightedEcmp_LoadBalancingWeight_auto),
				})
			}
		}
		b.Set(t, dut)
	}
	if deviations.WecmpAutoUnsupported(dut) {
		var weight string
		switch dut.Vendor() {
		case ondatra.CISCO:
			weight = fmt.Sprintf(" router isis DEFAULT \n interface %s \n address-family ipv4 unicast \n weight 100 \n address-family ipv6 unicast \n weight 100 \n ! \n interface %s \n address-family ipv4 unicast \n weight 100 \n address-family ipv6 unicast \n weight 100 \n", aggIDs[0], aggIDs[1])
		default:
			t.Fatalf("Unsupported vendor %s for deviation 'WecmpAutoUnsupported'", dut.Vendor())
		}
		helpers.GnmiCLIConfig(t, dut, weight)
	}
	top := configureATE(t, ate)
	flows := configureFlows(t, top)
	ate.OTG().PushConfig(t, top)

	ate.OTG().StartProtocols(t)
	defer ate.OTG().StopProtocols(t)
	t.Log("Waiting for DUT LAG interfaces to be OperStatus UP")
	for _, aggID := range aggIDs {
		gnmi.Await(t, dut, gnmi.OC().Interface(aggID).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
		state := gnmi.Get(t, dut, gnmi.OC().Interface(aggID).Aggregation().State())
		t.Logf("LAG %s: MemberPorts=%v", aggID, state.GetMember())
	}

	for _, a := range aggs {
		awaitOTGLagUp(t, ate, a.ateAggName, uint64(len(a.ports)))
	}

	v4Prefix := "100.64.1.0/24"
	if got, ok := gnmi.Watch(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts().Ipv4Entry(v4Prefix).State(), 2*time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		ipv4Entry, present := val.Val()
		return present && ipv4Entry.GetPrefix() == v4Prefix
	}).Await(t); !ok {
		t.Fatalf("IPv4 route %s not found in AFT, got %v", v4Prefix, got)
	}
	v6Prefix := "2001:db8:64:64::/64"
	if got, ok := gnmi.Watch(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts().Ipv6Entry(v6Prefix).State(), 2*time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		ipv6Entry, present := val.Val()
		return present && ipv6Entry.GetPrefix() == v6Prefix
	}).Await(t); !ok {
		t.Fatalf("IPv6 route %s not found in AFT, got %v", v6Prefix, got)
	}

	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")

	// Disable one member of LAG1 (ATE:port3) so both LAG1 and LAG2 have 1 active link.
	atep3 := ate.Port(t, "port3")
	p3 := dut.Port(t, "port3")
	setATEPortLinkState(t, ate, atep3, gosnappi.StatePortLinkState.DOWN)
	defer func() {
		setATEPortLinkState(t, ate, atep3, gosnappi.StatePortLinkState.UP)
	}()

	gnmi.Await(t, dut, gnmi.OC().Interface(p3.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_DOWN)
	awaitDUTLagActive(t, dut, aggIDs[0], []string{"port2"})
	VerifyISISTelemetry(t, dut, aggIDs, aggs)

	startTraffic(t, ate, top)
	t.Run("Equal_Distribution_Of_Traffic", func(t *testing.T) {
		verifyDistribution(t, ate, flows, equalDistributionWeights)
	})

	// Re-enable ATE:port3 so LAG1 has 2 active links and LAG2 has 1 active link.
	setATEPortLinkState(t, ate, atep3, gosnappi.StatePortLinkState.UP)
	gnmi.Await(t, dut, gnmi.OC().Interface(p3.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
	awaitDUTLagActive(t, dut, aggIDs[0], agg1.ports)
	awaitOTGLagUp(t, ate, agg1.ateAggName, 2)

	if deviations.WecmpAutoUnsupported(dut) {
		var weight string
		switch dut.Vendor() {
		case ondatra.CISCO:
			weight = fmt.Sprintf(" router isis DEFAULT \n interface %s \n address-family ipv4 unicast \n weight 400 \n address-family ipv6 unicast \n weight 400 \n ! \n interface %s \n address-family ipv4 unicast \n weight 200 \n address-family ipv6 unicast \n weight 200 \n", aggIDs[0], aggIDs[1])
		default:
			t.Fatalf("Unsupported vendor %s for deviation 'WecmpAutoUnsupported'", dut.Vendor())
		}
		helpers.GnmiCLIConfig(t, dut, weight)
	}

	VerifyISISTelemetry(t, dut, aggIDs, aggs)

	startTraffic(t, ate, top)
	t.Run("Unequal_Distribution_Of_Traffic", func(t *testing.T) {
		verifyDistribution(t, ate, flows, unequalDistributionWeights)
	})
}

func setATEPortLinkState(t *testing.T, ate *ondatra.ATEDevice, port *ondatra.Port, state gosnappi.StatePortLinkStateEnum) {
	t.Helper()
	psa := gosnappi.NewControlState()
	psa.Port().Link().SetPortNames([]string{port.ID()}).SetState(state)
	ate.OTG().SetControlState(t, psa)
}

func awaitDUTLagActive(t *testing.T, dut *ondatra.DUTDevice, aggID string, activePorts []string) {
	t.Helper()
	gnmi.Await(t, dut, gnmi.OC().Interface(aggID).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_UP)
	var wantLagSpeed uint32
	for _, portName := range activePorts {
		wantLagSpeed += uint32(dut.Port(t, portName).Speed()) * 1000
	}
	if wantLagSpeed == 0 {
		return
	}
	if _, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(aggID).Aggregation().LagSpeed().State(), 2*time.Minute, func(v *ygnmi.Value[uint32]) bool {
		speed, present := v.Val()
		return present && speed == wantLagSpeed
	}).Await(t); !ok {
		got, _ := gnmi.Lookup(t, dut, gnmi.OC().Interface(aggID).Aggregation().LagSpeed().State()).Val()
		t.Fatalf("DUT LAG %s did not reach lag-speed %d: got %d", aggID, wantLagSpeed, got)
	}
}

func awaitOTGLagUp(t *testing.T, ate *ondatra.ATEDevice, lagName string, wantMembersUp uint64) {
	t.Helper()
	if _, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Lag(lagName).State(), 2*time.Minute, func(v *ygnmi.Value[*otgtelemetry.Lag]) bool {
		lagValue, present := v.Val()
		if !present {
			return false
		}
		return lagValue.GetCounters() != nil && lagValue.GetCounters().GetMemberPortsUp() == wantMembersUp && lagValue.GetOperStatus() == otgtelemetry.Lag_OperStatus_UP
	}).Await(t); !ok {
		got := gnmi.Get(t, ate.OTG(), gnmi.OTG().Lag(lagName).State())
		t.Fatalf("LAG %s did not reach OperStatus UP with %d member ports UP on ATE: got oper-status=%v, member-ports-up=%d",
			lagName, wantMembersUp, got.GetOperStatus(), got.GetCounters().GetMemberPortsUp())
	}
}

func verifyDistribution(t *testing.T, ate *ondatra.ATEDevice, flows []gosnappi.Flow, wantWeights []uint64) {
	t.Helper()
	for _, flow := range flows {
		otgutils.ExpectedTrafficLoss(t, ate.OTG(), flow.Name(), 0, lossTolerance)
	}
	weights := trafficRXWeights(t, ate, []string{agg1.ateAggName, agg2.ateAggName})
	for idx, want := range wantWeights {
		if got := weights[idx]; got < want-ecmpTolerance || got > want+ecmpTolerance {
			t.Errorf("ECMP Percentage for Aggregate Index %d: got %d, want %d (+/- %d)", idx+1, got, want, ecmpTolerance)
		}
	}
}

func trafficRXWeights(t *testing.T, ate *ondatra.ATEDevice, aggNames []string) []uint64 {
	t.Helper()
	var rxs []uint64
	for _, aggName := range aggNames {
		metrics := gnmi.Get(t, ate.OTG(), gnmi.OTG().Lag(aggName).State())
		rxs = append(rxs, metrics.GetCounters().GetInFrames())
	}
	var total uint64
	for _, rx := range rxs {
		total += rx
	}
	if total == 0 {
		t.Fatalf("Total RX frames across LAGs %v is 0", aggNames)
	}
	for idx, rx := range rxs {
		pct := float64(rx) * 100.0 / float64(total)
		t.Logf("LAG %s: inFrames=%d (%.2f%%)", aggNames[idx], rx, pct)
		rxs[idx] = (rx * 100) / total
	}
	return rxs
}

func startTraffic(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) {
	t.Helper()
	ate.OTG().StartTraffic(t)
	time.Sleep(time.Minute)
	ate.OTG().StopTraffic(t)
	time.Sleep(10 * time.Second)
	otgutils.LogFlowMetrics(t, ate.OTG(), top)
	otgutils.LogLAGMetrics(t, ate.OTG(), top)
}

func randRange(t *testing.T, start, end uint32, count int) []uint32 {
	if count > int(end-start) {
		t.Fatal("randRange: count greater than end-start.")
	}
	rand.New(rand.NewSource(time.Now().UnixNano()))
	var result []uint32
	for len(result) < count {
		diff := end - start
		randomValue := rand.Int31n(int32(diff)) + int32(start)
		result = append(result, uint32(randomValue))
	}
	return result
}

func generateRandomIPList(t *testing.T, cidr string, count int) []string {
	t.Helper()
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		t.Fatalf("netip.ParsePrefix(%q) failed: %v", cidr, err)
	}
	// netutil.GenCIDRs increments by the prefix length, so convert the block to
	// a host mask (/32 or /128) to enumerate individual host IPs.
	hostPrefixBits := 128
	if p.Addr().Is4() {
		hostPrefixBits = 32
	}
	hostCIDR := netip.PrefixFrom(p.Masked().Addr(), hostPrefixBits).String()
	var ips []string
	for net := range netutil.GenCIDRs(t, hostCIDR, count) {
		ips = append(ips, strings.TrimSuffix(strings.TrimSuffix(net, "/32"), "/128"))
	}
	rand.Shuffle(len(ips), func(i, j int) {
		ips[i], ips[j] = ips[j], ips[i]
	})
	return ips
}

func configureFlows(t *testing.T, top gosnappi.Config) []gosnappi.Flow {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	top.Flows().Clear()
	fV4 := top.Flows().Add().SetName("flowV4")
	if deviations.WeightedEcmpFixedPacketVerification(dut) {
		fV4.Duration().FixedPackets().SetPackets(fixedPackets)
	}
	fV4.Metrics().SetEnable(true)
	fV4.TxRx().Device().
		SetTxNames([]string{ateSrc.name + ".IPv4"}).
		SetRxNames([]string{agg1.ateAggName + ".ISISV4", agg2.ateAggName + ".ISISV4"})
	fV4.Size().SetFixed(1500)
	fV4.Rate().SetPps(trafficPPS)
	eV4 := fV4.Packet().Add().Ethernet()
	eV4.Src().SetValue(agg1.ateAggMAC)
	v4 := fV4.Packet().Add().Ipv4()
	v4.Src().SetValues(generateRandomIPList(t, srcTrafficV4, srcIPCount))
	v4.Dst().Increment().SetStart(dstTrafficV4).SetCount(v4Count)
	udp := fV4.Packet().Add().Udp()
	udp.SrcPort().SetValues(randRange(t, 34525, 65535, 5000))
	udp.DstPort().SetValues(randRange(t, 49152, 65535, 5000))

	fV6 := top.Flows().Add().SetName("flowV6")
	if deviations.WeightedEcmpFixedPacketVerification(dut) {
		fV6.Duration().FixedPackets().SetPackets(fixedPackets)
	}
	fV6.Metrics().SetEnable(true)
	fV6.TxRx().Device().
		SetTxNames([]string{ateSrc.name + ".IPv6"}).
		SetRxNames([]string{agg1.ateAggName + ".ISISV6", agg2.ateAggName + ".ISISV6"})
	fV6.Size().SetFixed(1500)
	fV6.Rate().SetPps(trafficv6PPS)
	eV6 := fV6.Packet().Add().Ethernet()
	eV6.Src().SetValue(agg1.ateAggMAC)

	v6 := fV6.Packet().Add().Ipv6()
	v6.Src().SetValues(generateRandomIPList(t, srcTrafficV6, srcIPCount))
	v6.Dst().Increment().SetStart(dstTrafficV6).SetCount(v6Count)
	udpv6 := fV6.Packet().Add().Udp()
	udpv6.SrcPort().SetValues(randRange(t, 35521, 65535, 5000))
	udpv6.DstPort().SetValues(randRange(t, 49152, 65535, 5000))

	return []gosnappi.Flow{fV4, fV6}
}

func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	pmd100GFRPorts := []string{}

	p0 := ate.Port(t, "port1")
	top.Ports().Add().SetName(p0.ID())
	srcDev := top.Devices().Add().SetName(ateSrc.name)
	srcEth := srcDev.Ethernets().Add().SetName(ateSrc.name + ".Eth").SetMac(ateSrc.atePortMAC)
	srcEth.Connection().SetPortName(p0.ID())
	srcEth.Ipv4Addresses().Add().SetName(ateSrc.name + ".IPv4").SetAddress(ateSrc.ateIPv4).SetGateway(ateSrc.dutIPv4).SetPrefix(uint32(ipv4PLen))
	srcEth.Ipv6Addresses().Add().SetName(ateSrc.name + ".IPv6").SetAddress(ateSrc.ateIPv6).SetGateway(ateSrc.dutIPv6).SetPrefix(uint32(ipv6PLen))

	for aggIdx, a := range aggs {
		agg := top.Lags().Add().SetName(a.ateAggName)
		agg.Protocol().Static().SetLagId(uint32(aggIdx + 1))

		lagDev := top.Devices().Add().SetName(agg.Name() + ".Dev")
		lagEth := lagDev.Ethernets().Add().SetName(agg.Name() + ".Eth").SetMac(a.ateAggMAC)
		lagEth.Connection().SetLagName(agg.Name())
		lagEth.Ipv4Addresses().Add().SetName(agg.Name() + ".IPv4").SetAddress(a.ateIPv4).SetGateway(a.dutIPv4).SetPrefix(ipv4PLen)
		lagEth.Ipv6Addresses().Add().SetName(agg.Name() + ".IPv6").SetAddress(a.ateIPv6).SetGateway(a.dutIPv6).SetPrefix(ipv6PLen)

		for portIdx, portName := range a.ports {
			p := ate.Port(t, portName)
			top.Ports().Add().SetName(p.ID())
			if p.PMD() == ondatra.PMD100GBASEFR {
				pmd100GFRPorts = append(pmd100GFRPorts, p.ID())
			}
			agg.Ports().Add().SetPortName(p.ID()).Ethernet().SetMac(a.atePortMACs[portIdx]).SetName(fmt.Sprintf("%s.%d", a.ateAggName, portIdx+1))
		}

		configureOTGISIS(t, lagDev, a)
	}

	// Disable FEC for 100G-FR ports because Novus does not support it.
	if len(pmd100GFRPorts) > 0 {
		l1Settings := top.Layer1().Add().SetName("L1").SetPortNames(pmd100GFRPorts)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		autoNegotiate := l1Settings.AutoNegotiation()
		autoNegotiate.SetRsFec(false)
	}
	return top
}

func configureOTGISIS(t *testing.T, dev gosnappi.Device, agg *aggPortData) {
	t.Helper()

	isis := dev.Isis().SetSystemId(agg.ateISISSysID).SetName(agg.ateAggName + ".ISIS")
	isis.Basic().SetHostname(isis.Name()).SetLearnedLspFilter(true)
	isis.Advanced().SetAreaAddresses([]string{ateAreaAddress})

	isisInt := isis.Interfaces().Add().
		SetEthName(dev.Ethernets().Items()[0].Name()).SetName(agg.ateAggName + ".ISISInt").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).SetMetric(10)
	isisInt.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(true).SetAutoAdjustSupportedProtocols(true)
	isisPort2V4 := dev.Isis().V4Routes().Add().SetName(agg.ateAggName + ".ISISV4").SetLinkMetric(10)
	isisPort2V4.Addresses().Add().SetAddress(agg.v4Route).SetPrefix(24)
	isisPort2V6 := dev.Isis().V6Routes().Add().SetName(agg.ateAggName + ".ISISV6").SetLinkMetric(10)
	isisPort2V6.Addresses().Add().SetAddress(agg.v6Route).SetPrefix(uint32(64))
}

func configureDUT(t *testing.T, dut *ondatra.DUTDevice) []string {
	t.Helper()
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	dc := gnmi.OC()
	i1 := dutSrc.NewOCInterface(dut.Port(t, "port1").Name(), dut)
	port1 := dut.Port(t, "port1")

	if port1.PMD() == ondatra.PMD100GBASEFR && deviations.ExplicitPortSpeed(dut) {
		e := i1.GetEthernet()
		e.AutoNegotiate = ygot.Bool(false)
		e.DuplexMode = oc.Ethernet_DuplexMode_FULL
		e.PortSpeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
	}
	gnmi.Replace(t, dut, dc.Interface(i1.GetName()).Config(), i1)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, i1.GetName(), deviations.DefaultNetworkInstance(dut), 0)
	}

	var aggIDs []string
	for _, a := range aggs {
		aggID := netutil.NextAggregateInterface(t, dut)
		aggIDs = append(aggIDs, aggID)

		agg := a.dutAttr.NewOCInterface(aggID, dut)
		agg.Type = oc.IETFInterfaces_InterfaceType_ieee8023adLag
		agg.GetOrCreateAggregation().LagType = oc.IfAggregate_AggregationType_STATIC

		b := &gnmi.SetBatch{}
		gnmi.BatchReplace(b, gnmi.OC().Interface(aggID).Config(), agg)
		for _, portName := range a.ports {
			port := dut.Port(t, portName)
			i := &oc.Interface{Name: ygot.String(port.Name())}
			i.Description = ygot.String(fmt.Sprintf("LAG - Member - %s", port.Name()))
			i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
			if deviations.InterfaceEnabled(dut) {
				i.Enabled = ygot.Bool(true)
			}
			e := i.GetOrCreateEthernet()
			e.AggregateId = ygot.String(aggID)

			if port.PMD() == ondatra.PMD100GBASEFR && deviations.ExplicitPortSpeed(dut) {
				e.AutoNegotiate = ygot.Bool(false)
				e.DuplexMode = oc.Ethernet_DuplexMode_FULL
				e.PortSpeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
			}
			gnmi.BatchReplace(b, gnmi.OC().Interface(port.Name()).Config(), i)
		}
		b.Set(t, dut)

		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, aggID, deviations.DefaultNetworkInstance(dut), 0)
		}
	}
	// Wait for LAG interfaces to be UP
	for _, aggID := range aggIDs {
		gnmi.Await(t, dut, gnmi.OC().Interface(aggID).AdminStatus().State(), 60*time.Second, oc.Interface_AdminStatus_UP)
	}

	configureRoutingPolicy(t, dut)
	configureDUTISIS(t, dut, aggIDs)

	return aggIDs
}

func configureRoutingPolicy(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()

	d := &oc.Root{}
	rp := d.GetOrCreateRoutingPolicy()
	pdef := rp.GetOrCreatePolicyDefinition(acceptRoutePolicy)
	stmt, _ := pdef.AppendNewStatement("20")
	stmt.GetOrCreateActions().PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
	gnmi.Replace(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(acceptRoutePolicy).Config(), pdef)
}

func configureDUTISIS(t *testing.T, dut *ondatra.DUTDevice, aggIDs []string) {
	t.Helper()

	d := &oc.Root{}
	dutConfIsisPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)

	netInstance := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	prot := netInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
	prot.Enabled = ygot.Bool(true)
	isis := prot.GetOrCreateIsis()

	globalISIS := isis.GetOrCreateGlobal()
	if deviations.ISISInstanceEnabledRequired(dut) {
		globalISIS.Instance = ygot.String(isisInstance)
	}
	globalISIS.LevelCapability = oc.Isis_LevelType_LEVEL_2
	globalISIS.Net = []string{fmt.Sprintf("%v.%v.00", dutAreaAddress, dutSysID)}
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)

	var maxPaths uint8 = 2
	if deviations.PredefinedMaxEcmpPaths(dut) {
		maxPaths = 16
	}
	if deviations.GlobalMaxEcmpPathsUnsupported(dut) {
		globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMaxEcmpPaths(maxPaths)
		globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMaxEcmpPaths(maxPaths)
	} else {
		globalISIS.SetMaxEcmpPaths(maxPaths)
	}
	lspBit := globalISIS.GetOrCreateLspBit().GetOrCreateOverloadBit()
	lspBit.SetBit = ygot.Bool(false)

	isisLevel2 := isis.GetOrCreateLevel(2)
	isisLevel2.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC
	if deviations.ISISLevelEnabled(dut) {
		isisLevel2.Enabled = ygot.Bool(true)
	}
	if deviations.ISISLoopbackRequired(dut) {
		gnmi.Update(t, dut, gnmi.OC().Config(), d)
		// add loopback interface to ISIS
		aggIDs = append(aggIDs, "Loopback0")
	}
	// Add other ISIS interfaces
	for _, aggID := range aggIDs {
		aggIDName := aggID
		if deviations.InterfaceRefInterfaceIDFormat(dut) {
			aggIDName = aggID + ".0"
		}
		isisIntf := isis.GetOrCreateInterface(aggIDName)
		isisIntf.GetOrCreateInterfaceRef().Interface = ygot.String(aggID)
		isisIntf.GetOrCreateInterfaceRef().Subinterface = ygot.Uint32(0)
		if deviations.InterfaceRefConfigUnsupported(dut) {
			isisIntf.InterfaceRef = nil
		}
		isisIntf.Enabled = ygot.Bool(true)
		isisIntf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		if deviations.ISISInterfaceAfiUnsupported(dut) {
			isisIntf.Af = nil
		}

		isisIntfLevel := isisIntf.GetOrCreateLevel(2)
		isisIntfLevel.Enabled = ygot.Bool(true)

		isisIntfLevelAfiv4 := isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST)
		isisIntfLevelAfiv4.Metric = ygot.Uint32(10)
		isisIntfLevelAfiv4.Enabled = ygot.Bool(true)
		isisIntfLevelAfiv6 := isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
		isisIntfLevelAfiv6.Metric = ygot.Uint32(10)
		isisIntfLevelAfiv6.Enabled = ygot.Bool(true)
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			isisIntfLevelAfiv4.Enabled = nil
			isisIntfLevelAfiv6.Enabled = nil
		}
	}
	if deviations.ISISLoopbackRequired(dut) {
		gnmi.Update(t, dut, dutConfIsisPath.Config(), prot)
	} else {
		gnmi.Update(t, dut, gnmi.OC().Config(), d)
	}
}

func VerifyISISTelemetry(t *testing.T, dut *ondatra.DUTDevice, dutIntfs []string, loopBacks []*aggPortData) {
	t.Helper()
	statePath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	for _, dutIntf := range dutIntfs {
		if deviations.InterfaceRefInterfaceIDFormat(dut) {
			dutIntf += ".0"
		}
		nbrPath := statePath.Interface(dutIntf)
		query := nbrPath.LevelAny().AdjacencyAny().AdjacencyState().State()
		_, ok := gnmi.WatchAll(t, dut, query, 3*time.Minute, func(val *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			state, present := val.Val()
			return present && state == oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t)
		if !ok {
			t.Logf("IS-IS state on %v has no adjacencies", dutIntf)
			t.Fatal("No IS-IS adjacencies reported.")
		}
	}
}
