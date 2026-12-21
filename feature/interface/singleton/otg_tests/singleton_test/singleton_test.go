// Copyright 2022 Google LLC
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

package singleton_test

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/confirm"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// The testbed consists of ate:port1 -> dut:port1 and dut:port2 ->
// ate:port2.  The first pair is called the "source" pair, and the
// second the "destination" pair.  This is for sending traffic flow.
//
//   - Source: ate:port1 -> dut:port1 subnet 192.0.2.0/30 2001:db8::0/126
//   - Destination: dut:port2 -> ate:port2 subnet 192.0.2.4/30 2001:db8::4/126
//
// Note that the first (.0, .4) and last (.3, .7) IPv4 addresses are
// reserved from the subnet for broadcast, so a /30 leaves exactly 2
// usable addresses.  This does not apply to IPv6 which allows /127
// for point to point links, but we use /126 so the numbering is
// consistent with IPv4.
//
// Static MAC addresses on the DUT have the form 02:1a:WW:XX:YY:ZZ
// where WW:XX:YY:ZZ are the four octets of the IPv4 in hex.  The 0x02
// means the MAC address is locally administered.
const (
	plen4 = 30
	plen6 = 126
)

var (
	dutSrc = attrs.Attributes{
		Desc:    "DUT to ATE source",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		MAC:     "02:1a:c0:00:02:01", // 02:1a+192.0.2.1
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	ateSrc = attrs.Attributes{
		Name:    "src",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		MAC:     "02:1a:c0:00:02:02", // 02:1a+192.0.2.2
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	dutDst = attrs.Attributes{
		Desc:    "DUT to ATE destination",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		MAC:     "02:1a:c0:00:02:05", // 02:1a+192.0.2.5
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	ateDst = attrs.Attributes{
		Name:    "dst",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		MAC:     "02:1a:c0:00:02:06", // 02:1a+192.0.2.6
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
)

type testCase struct {
	mtu uint16 // This is the L3 MTU, i.e. the payload portion of an Ethernet frame.

	dut           *ondatra.DUTDevice
	ate           *ondatra.ATEDevice
	top           gosnappi.Config
	breakoutPorts map[string][]string
	// Initialized by configureDUT.
	duti1, duti2 *oc.Interface
}

type otgFlowConfigurator func(t *testing.T, packetSize uint16)
type otgNeighborVerification func(t *testing.T)

// configInterfaceDUT configures an oc Interface with the desired MTU.
func (tc *testCase) configInterfaceDUT(i *oc.Interface, dp *ondatra.Port, a *attrs.Attributes) {
	a.ConfigOCInterface(i, tc.dut)

	if !deviations.OmitL2MTU(tc.dut) {
		i.Mtu = ygot.Uint16(tc.mtu + 14)
	}
	i.Description = ygot.String(*i.Description)

	s := i.GetOrCreateSubinterface(0)
	s4 := s.GetOrCreateIpv4()
	s4.Mtu = ygot.Uint16(tc.mtu)

	s6 := s.GetOrCreateIpv6()
	s6.Mtu = ygot.Uint32(uint32(tc.mtu))
}

func breakoutGroupIndex(dut *ondatra.DUTDevice) uint8 {
	// Decide which group index to use based on the device vendor.
	switch dut.Vendor() {
	case ondatra.NOKIA:
		return 1
	default:
		return 0
	}
}

func lookupNumBreakouts(t *testing.T, dut *ondatra.DUTDevice, physical string, groupIdx uint8) (uint8, bool) {
	t.Helper()
	groupPath := gnmi.OC().Component(physical).Port().BreakoutMode().Group(groupIdx)
	if n, ok := gnmi.Lookup(t, dut, groupPath.NumBreakouts().State()).Val(); ok && n > 0 {
		return n, true
	}
	if n, ok := gnmi.Lookup(t, dut, groupPath.NumBreakouts().Config()).Val(); ok && n > 0 {
		return n, true
	}
	return 0, false
}

func (tc *testCase) configureDUTBreakout(t *testing.T, dut *ondatra.DUTDevice) map[string]uint8 {
	t.Helper()
	d := gnmi.OC()
	groupIdx := breakoutGroupIndex(dut)
	tc.breakoutPorts = make(map[string][]string)

	batch := gnmi.OCBatch()
	var breakoutCandidatePorts []*ondatra.Port
	for _, dp := range tc.dut.Ports() {
		// TODO(liulk): figure out a better way to detect breakout port.
		if dp.PMD() != ondatra.PMD100GBASEFR {
			continue
		}
		batch.AddPaths(d.Interface(dp.Name()).HardwarePort())
		breakoutCandidatePorts = append(breakoutCandidatePorts, dp)
	}
	if len(breakoutCandidatePorts) > 0 {
		if results, ok := gnmi.Lookup(t, tc.dut, batch.State()).Val(); ok && results != nil {
			for _, dp := range breakoutCandidatePorts {
				parent := results.GetInterface(dp.Name()).GetHardwarePort()
				if parent == "" {
					continue
				}
				tc.breakoutPorts[parent] = append(tc.breakoutPorts[parent], dp.Name())
			}
		}
	}
	wantBreakouts := make(map[string]uint8, len(tc.breakoutPorts))
	for physical := range tc.breakoutPorts {
		if numBreakouts, ok := lookupNumBreakouts(t, dut, physical, groupIdx); ok {
			t.Logf("Keeping existing breakout configuration on %s: num-breakouts=%d", physical, numBreakouts)
			wantBreakouts[physical] = numBreakouts
			continue
		}

		const defaultNumBreakouts = 4
		comp := &oc.Component{
			Name: ygot.String(physical),
		}
		bmode := comp.GetOrCreatePort().GetOrCreateBreakoutMode()
		group := bmode.GetOrCreateGroup(groupIdx)
		// TODO(liulk): use one of the logical port.Speed().
		group.BreakoutSpeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
		group.NumBreakouts = ygot.Uint8(defaultNumBreakouts)

		compPath := d.Component(physical)
		gnmi.Replace(t, tc.dut, compPath.Config(), comp)
		wantBreakouts[physical] = defaultNumBreakouts
	}
	return wantBreakouts
}

func (tc *testCase) configureDUT(t *testing.T) {
	d := gnmi.OC()

	p1 := tc.dut.Port(t, "port1")
	tc.duti1 = &oc.Interface{Name: ygot.String(p1.Name())}
	tc.configInterfaceDUT(tc.duti1, p1, &dutSrc)
	di1 := d.Interface(p1.Name())
	fptest.LogQuery(t, p1.String(), di1.Config(), tc.duti1)
	gnmi.Replace(t, tc.dut, di1.Config(), tc.duti1)

	p2 := tc.dut.Port(t, "port2")
	tc.duti2 = &oc.Interface{Name: ygot.String(p2.Name())}
	tc.configInterfaceDUT(tc.duti2, p2, &dutDst)
	di2 := d.Interface(p2.Name())
	fptest.LogQuery(t, p2.String(), di2.Config(), tc.duti2)
	gnmi.Replace(t, tc.dut, di2.Config(), tc.duti2)

	if deviations.ExplicitInterfaceInDefaultVRF(tc.dut) {
		fptest.AssignToNetworkInstance(t, tc.dut, p1.Name(), deviations.DefaultNetworkInstance(tc.dut), 0)
		fptest.AssignToNetworkInstance(t, tc.dut, p2.Name(), deviations.DefaultNetworkInstance(tc.dut), 0)
	}
	if deviations.ExplicitPortSpeed(tc.dut) {
		fptest.SetPortSpeed(t, p1)
		fptest.SetPortSpeed(t, p2)
	}
}

func (tc *testCase) configureATE(t *testing.T) {
	ateMTU := tc.mtu + 128 // allowance for testing packets > DUT MTU.
	ap1 := tc.ate.Port(t, "port1")
	ap2 := tc.ate.Port(t, "port2")

	tc.top.Ports().Add().SetName(ap1.ID())
	i1 := tc.top.Devices().Add().SetName(ap1.ID())
	eth1 := i1.Ethernets().Add().SetName(ateSrc.Name + ".Eth").
		SetMac(ateSrc.MAC).SetMtu(uint32(ateMTU))
	eth1.Connection().SetPortName(i1.Name())
	if ateSrc.IPv4 != "" {
		eth1.Ipv4Addresses().Add().SetName(ateSrc.Name + ".IPv4").
			SetAddress(ateSrc.IPv4).SetGateway(dutSrc.IPv4).
			SetPrefix(uint32(ateSrc.IPv4Len))
	}
	if ateSrc.IPv6 != "" {
		eth1.Ipv6Addresses().Add().SetName(ateSrc.Name + ".IPv6").
			SetAddress(ateSrc.IPv6).SetGateway(dutSrc.IPv6).
			SetPrefix(uint32(ateSrc.IPv6Len))
	}
	tc.top.Ports().Add().SetName(ap2.ID())
	i2 := tc.top.Devices().Add().SetName(ap2.ID())
	eth2 := i2.Ethernets().Add().SetName(ateDst.Name + ".Eth").
		SetMac(ateDst.MAC).SetMtu(uint32(ateMTU))
	eth2.Connection().SetPortName(i2.Name())
	if ateDst.IPv4 != "" {
		eth2.Ipv4Addresses().Add().SetName(ateDst.Name + ".IPv4").
			SetAddress(ateDst.IPv4).SetGateway(dutDst.IPv4).
			SetPrefix(uint32(ateDst.IPv4Len))
	}
	if ateDst.IPv6 != "" {
		eth2.Ipv6Addresses().Add().SetName(ateDst.Name + ".IPv6").
			SetAddress(ateDst.IPv6).SetGateway(dutDst.IPv6).
			SetPrefix(uint32(ateDst.IPv6Len))
	}

	tc.ate.OTG().PushConfig(t, tc.top)
	tc.ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, tc.ate.OTG(), tc.top, "IPv4")
	otgutils.WaitForARP(t, tc.ate.OTG(), tc.top, "IPv6")
}

const (
	ethernetCsmacd = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	adminUp        = oc.Interface_AdminStatus_UP
	opUp           = oc.Interface_OperStatus_UP
	full           = oc.Ethernet_DuplexMode_FULL
	dynamic        = oc.IfIp_NeighborOrigin_DYNAMIC
)

// watchNeighborLeaf starts a gNMI Watch on a neighbor state leaf so multiple
// leaves can converge concurrently within the same timeout window.
func watchNeighborLeaf[T any](t *testing.T, dut *ondatra.DUTDevice, q ygnmi.SingletonQuery[T], timeout time.Duration, match func(T) bool) *gnmi.Watcher[T] {
	t.Helper()
	return gnmi.Watch(t, dut, q, timeout, func(val *ygnmi.Value[T]) bool {
		if val == nil {
			return false
		}
		got, present := val.Val()
		return present && match(got)
	})
}

// awaitNeighborLeaf waits for a neighbor state watch to satisfy its predicate
// and returns a descriptive mismatch or timeout error if it does not.
func awaitNeighborLeaf[T any](t *testing.T, w *gnmi.Watcher[T], timeout time.Duration, want T) error {
	t.Helper()
	val, ok := w.Await(t)
	if ok {
		return nil
	}
	if val != nil {
		if got, present := val.Val(); present {
			return fmt.Errorf("got %v, want %v", got, want)
		}
	}
	return fmt.Errorf("not present after %v, want %v", timeout, want)
}

func (tc *testCase) verifyInterfaceDUT(
	t *testing.T,
	dp *ondatra.Port,
	wantdi *oc.Interface,
	atea *attrs.Attributes,
) {
	dip := gnmi.OC().Interface(dp.Name())
	gnmi.Await(t, tc.dut, dip.OperStatus().State(), time.Minute, opUp)
	di := gnmi.Get(t, tc.dut, dip.State())
	fptest.LogQuery(t, dp.String(), dip.State(), di)

	di.PopulateDefaults()
	if tc.mtu == 1500 || tc.mtu == 5000 || tc.mtu == 9236 {
		// MTU default values are still not populated.
		di.GetSubinterface(0).GetIpv4().Mtu = ygot.Uint16(tc.mtu)
		di.GetSubinterface(0).GetIpv6().Mtu = ygot.Uint32(uint32(tc.mtu))
	}
	// According to IEEE Std 802.3-2012 section 22.2.4.1.4, if PHY does not support
	// auto-negotiation, then trying to enable it should be ignored.
	di.GetOrCreateEthernet().AutoNegotiate = wantdi.GetOrCreateEthernet().AutoNegotiate

	// Mac address value is still not populated in di. Hence getting using gnmi get method
	diMacAddress := gnmi.Get(t, tc.dut, dip.Ethernet().MacAddress().State())
	di.GetOrCreateEthernet().MacAddress = &diMacAddress

	if hwMac, present := gnmi.Lookup(t, tc.dut, dip.Ethernet().HwMacAddress().State()).Val(); !present || hwMac == "" {
		t.Errorf("%s ethernet hw-mac-address got (%q, present=%v), want non-empty MAC address", dp, hwMac, present)
	} else if _, err := net.ParseMAC(hwMac); err != nil {
		t.Errorf("%s ethernet hw-mac-address %q is not a valid MAC address: %v", dp, hwMac, err)
	}

	wantdi.GetOrCreateEthernet().SetMacAddress(strings.ToUpper(wantdi.GetOrCreateEthernet().GetMacAddress()))
	di.GetOrCreateEthernet().SetMacAddress(strings.ToUpper(di.GetOrCreateEthernet().GetMacAddress()))

	confirm.State(t, wantdi, di)

	// State for the interface.
	if got := di.GetAdminStatus(); got != adminUp {
		t.Errorf("%s admin-status got %v, want %v", dp, got, adminUp)
	}
	if got := di.GetOperStatus(); got != opUp {
		t.Errorf("%s oper-status got %v, want %v", dp, got, opUp)
	}

	disp := dip.Subinterface(0)
	if !deviations.Subinterface0StateUnsupported(tc.dut) {
		if !gnmi.Get(t, tc.dut, disp.Enabled().State()) {
			t.Errorf("%s subinterface 0 enabled got false, want true", dp)
		}
	}
	if !deviations.Subinterface0StateUnsupported(tc.dut) && !deviations.SubinterfacePacketCountersMissing(tc.dut) && !deviations.DefaultSubinterfacePacketCountersMissing(tc.dut) {
		if inOctets, present := gnmi.Lookup(t, tc.dut, disp.Counters().InOctets().State()).Val(); !present {
			t.Errorf("%s subinterface 0 in-octets not present", dp)
		} else {
			t.Logf("%s subinterface 0 in-octets: %d", dp, inOctets)
		}
	}

	if !deviations.IPNeighborMissing(tc.dut) {
		// Wait for DUT neighbor telemetry to converge; otgutils.WaitForARP only
		// checks OTG and IPv6 link-local ND can satisfy it before global unicast
		// ND entries populate on the DUT.
		const neighborTimeout = time.Minute
		isDynamic := func(got oc.E_IfIp_NeighborOrigin) bool { return got == dynamic }

		dis4np := disp.Ipv4().Neighbor(atea.IPv4)
		dis6np := disp.Ipv6().Neighbor(atea.IPv6)

		w4Origin := watchNeighborLeaf(t, tc.dut, dis4np.Origin().State(), neighborTimeout, isDynamic)
		defer w4Origin.Cancel()
		w6Origin := watchNeighborLeaf(t, tc.dut, dis6np.Origin().State(), neighborTimeout, isDynamic)
		defer w6Origin.Cancel()
		w6IP := watchNeighborLeaf(t, tc.dut, dis6np.Ip().State(), neighborTimeout, func(got string) bool {
			return strings.EqualFold(got, atea.IPv6)
		})
		defer w6IP.Cancel()
		w6MAC := watchNeighborLeaf(t, tc.dut, dis6np.LinkLayerAddress().State(), neighborTimeout, func(got string) bool {
			return strings.EqualFold(got, atea.MAC)
		})
		defer w6MAC.Cancel()

		if err := awaitNeighborLeaf(t, w4Origin, neighborTimeout, dynamic); err != nil {
			t.Errorf("%s IPv4 neighbor %s origin %v", dp, atea.IPv4, err)
		}
		if err := awaitNeighborLeaf(t, w6Origin, neighborTimeout, dynamic); err != nil {
			t.Errorf("%s IPv6 neighbor %s origin %v", dp, atea.IPv6, err)
		}
		if err := awaitNeighborLeaf(t, w6IP, neighborTimeout, atea.IPv6); err != nil {
			t.Errorf("%s IPv6 neighbor %s ip %v", dp, atea.IPv6, err)
		}
		if err := awaitNeighborLeaf(t, w6MAC, neighborTimeout, atea.MAC); err != nil {
			t.Errorf("%s IPv6 neighbor %s link-layer-address %v", dp, atea.IPv6, err)
		}
	}
}

// verifyDUT checks the telemetry against the parameters set by
// configureDUT().
func (tc *testCase) verifyDUT(t *testing.T, wantBreakouts map[string]uint8) {
	t.Run("Port1", func(t *testing.T) {
		tc.verifyInterfaceDUT(t, tc.dut.Port(t, "port1"), tc.duti1, &ateSrc)
	})
	t.Run("Port2", func(t *testing.T) {
		tc.verifyInterfaceDUT(t, tc.dut.Port(t, "port2"), tc.duti2, &ateDst)
	})
	t.Run("Breakout", func(t *testing.T) {
		groupIdx := breakoutGroupIndex(tc.dut)
		for physical := range tc.breakoutPorts {
			if physical == "" {
				continue // Not a breakout.
			}
			want := wantBreakouts[physical]
			got, ok := lookupNumBreakouts(t, tc.dut, physical, groupIdx)
			if !ok {
				t.Errorf("component %s breakout num-breakouts not present, want = %v", physical, want)
				continue
			}
			if got != want {
				t.Errorf("component %s number of breakout ports = %v, want = %v", physical, got, want)
			}
		}
	})
}

func (tc *testCase) verifyInterfaceATE(t *testing.T, ap *ondatra.Port) {
	aip := gnmi.OTG().Port(ap.ID())
	gnmi.Await(t, tc.ate.OTG(), aip.Link().State(), time.Minute, otgtelemetry.Port_Link_UP)
	ai := gnmi.Get(t, tc.ate.OTG(), aip.State())
	fptest.LogQuery(t, ap.String(), aip.State(), ai)

	// State for the interface.
	if got := ai.GetLink(); got != otgtelemetry.Port_Link_UP {
		t.Errorf("%s oper-status got %v, want %v", ap, got, otgtelemetry.Port_Link_UP)
	}
}

// verifyATE checks the telemetry against the parameters set by
// configureATE().
func (tc *testCase) verifyATE(t *testing.T) {
	t.Run("Port1", func(t *testing.T) {
		tc.verifyInterfaceATE(t, tc.ate.Port(t, "port1"))
	})
	t.Run("Port2", func(t *testing.T) {
		tc.verifyInterfaceATE(t, tc.ate.Port(t, "port2"))
	})
}

func (tc *testCase) configureIPv4FlowHeader(t *testing.T, packetSize uint16) {
	flow := tc.top.Flows().Items()[0]
	flow.TxRx().Device().SetTxNames([]string{ateSrc.Name + ".IPv4"}).SetRxNames([]string{ateDst.Name + ".IPv4"})
	flow.Size().SetFixed(uint32(packetSize))
	v4 := flow.Packet().Add().Ipv4()
	v4.Src().SetValue(ateSrc.IPv4)
	v4.Dst().SetValue(ateDst.IPv4)
}

func (tc *testCase) configureIPv4DfFlowHeader(t *testing.T, packetSize uint16) {
	flow := tc.top.Flows().Items()[0]
	flow.TxRx().Device().SetTxNames([]string{ateSrc.Name + ".IPv4"}).SetRxNames([]string{ateDst.Name + ".IPv4"})
	flow.Size().SetFixed(uint32(packetSize))
	v4 := flow.Packet().Add().Ipv4()
	v4.DontFragment().SetValue(1)
	v4.Src().SetValue(ateSrc.IPv4)
	v4.Dst().SetValue(ateDst.IPv4)
}

func (tc *testCase) configureIPv6FlowHeader(t *testing.T, packetSize uint16) {
	flow := tc.top.Flows().Items()[0]
	flow.TxRx().Device().SetTxNames([]string{ateSrc.Name + ".IPv6"}).SetRxNames([]string{ateDst.Name + ".IPv6"})
	flow.Size().SetFixed(uint32(packetSize))
	v6 := flow.Packet().Add().Ipv6()
	v6.Src().SetValue(ateSrc.IPv6)
	v6.Dst().SetValue(ateDst.IPv6)
}

func (tc *testCase) waitOTGIPv4NeighborEntry(t *testing.T) {
	otgutils.WaitForARP(t, tc.ate.OTG(), tc.top, "IPv4")
}

func (tc *testCase) waitOTGIPv6NeighborEntry(t *testing.T) {
	otgutils.WaitForARP(t, tc.ate.OTG(), tc.top, "IPv6")
}

type counters struct {
	unicast, multicast, broadcast, drop uint64
}

func inCounters(tic *oc.Interface_Counters) *counters {
	return &counters{unicast: tic.GetInUnicastPkts(),
		multicast: tic.GetInMulticastPkts(),
		broadcast: tic.GetInBroadcastPkts(),
		drop:      tic.GetInErrors()}
}

func outCounters(tic *oc.Interface_Counters) *counters {
	return &counters{unicast: tic.GetOutUnicastPkts(),
		multicast: tic.GetOutMulticastPkts(), broadcast: tic.GetOutBroadcastPkts(), drop: tic.GetInDiscards()}
}

func safeSub(after, before uint64) uint64 {
	if after < before {
		return 0
	}
	return after - before
}

func diffCounters(before, after *counters) *counters {
	return &counters{
		unicast:   safeSub(after.unicast, before.unicast),
		multicast: safeSub(after.multicast, before.multicast),
		broadcast: safeSub(after.broadcast, before.broadcast),
		drop:      safeSub(after.drop, before.drop),
	}
}

// testFlow returns whether the traffic flow from ATE port1 to ATE
// port2 has been successfully detected.
func (tc *testCase) testFlow(t *testing.T, packetSize uint16, configIPHeader otgFlowConfigurator, largeMTU bool, waitOTGARPEntry otgNeighborVerification) bool {
	p1 := tc.dut.Port(t, "port1")
	p2 := tc.dut.Port(t, "port2")
	p1Counter := gnmi.OC().Interface(p1.Name()).Counters()
	p2Counter := gnmi.OC().Interface(p2.Name()).Counters()

	// Before Traffic Unicast, Multicast, Broadcast Counter
	p1InBefore := inCounters(gnmi.Get(t, tc.dut, p1Counter.State()))
	p2OutBefore := outCounters(gnmi.Get(t, tc.dut, p2Counter.State()))
	tc.top.Flows().Clear().Items()
	flow := tc.top.Flows().Add().SetName("Flow")
	e1 := flow.Packet().Add().Ethernet()
	e1.Src().SetValue(ateSrc.MAC)
	flow.Metrics().SetEnable(true)
	configIPHeader(t, packetSize)
	tc.ate.OTG().PushConfig(t, tc.top)
	tc.ate.OTG().StartProtocols(t)
	waitOTGARPEntry(t)

	tc.ate.OTG().StartTraffic(t)
	time.Sleep(30 * time.Second)
	tc.ate.OTG().StopTraffic(t)
	tc.ate.OTG().StopProtocols(t)

	otgutils.LogPortMetrics(t, tc.ate.OTG(), tc.top)
	// Counters from ATE interface telemetry may be inaccurate.  Only
	// showing them for diagnostics only.  Use flow telemetry counters
	// for best results.
	{
		ap1 := tc.ate.Port(t, "port1")
		aicp1 := gnmi.Get(t, tc.ate.OTG(), gnmi.OTG().Port(ap1.ID()).State())
		ap2 := tc.ate.Port(t, "port2")
		aicp2 := gnmi.Get(t, tc.ate.OTG(), gnmi.OTG().Port(ap2.ID()).State())
		t.Logf("ap1 out-pkts %d -> ap2 in-pkts %d", aicp1.GetCounters().GetOutFrames(), aicp2.GetCounters().GetInFrames())
		t.Logf("ap1 out-octets %d -> ap2 in-octets %d", aicp1.GetCounters().GetOutOctets(), aicp2.GetCounters().GetInOctets())
	}

	// Flow counters
	otgutils.LogFlowMetrics(t, tc.ate.OTG(), tc.top)
	fp := gnmi.Get(t, tc.ate.OTG(), gnmi.OTG().Flow(flow.Name()).State())
	fpc := fp.GetCounters()

	// Pragmatic check on the average in and out packet sizes.  IPv4 may
	// fragment the packet unless DF bit is set.  IPv6 never fragments.
	// Under no circumstances should DUT send packets greater than MTU.

	octets := fpc.GetOutOctets()
	ateOutPkts := fpc.GetOutPkts()
	ateInPkts := fpc.GetInPkts()

	batch := gnmi.OCBatch()
	batch.AddPaths(
		gnmi.OC().Interface(p1.Name()).Counters(),
		gnmi.OC().Interface(p2.Name()).Counters(),
	)
	if _, ok := gnmi.Watch(t, tc.dut, batch.State(), time.Second*60, func(v *ygnmi.Value[*oc.Root]) bool {
		got, present := v.Val()
		if !present {
			return false
		}
		diffP1 := diffCounters(p1InBefore, inCounters(got.GetInterface(p1.Name()).GetCounters()))
		diffP2 := diffCounters(p2OutBefore, outCounters(got.GetInterface(p2.Name()).GetCounters()))
		return (diffP1.unicast+diffP1.drop >= ateOutPkts) && (diffP2.unicast+diffP2.drop >= ateInPkts)
	}).Await(t); !ok {
		t.Logf("Warning: DUT interface counters on %s/%s did not converge within 60s (ateOutPkts=%d, ateInPkts=%d)", p1.Name(), p2.Name(), ateOutPkts, ateInPkts)
	}

	// After Traffic Unicast, Multicast, Broadcast Counter
	p1InAfter := inCounters(gnmi.Get(t, tc.dut, p1Counter.State()))
	p2OutAfter := outCounters(gnmi.Get(t, tc.dut, p2Counter.State()))
	p1InDiff := diffCounters(p1InBefore, p1InAfter)
	p2OutDiff := diffCounters(p2OutBefore, p2OutAfter)

	if p1InDiff.multicast > 100 {
		t.Errorf("Large number of inbound Multicast packets %d, want <= 100)", p1InDiff.multicast)
	}
	if p2OutDiff.multicast > 100 {
		t.Errorf("Large number of outbound Multicast packets %d, want <= 100)", p2OutDiff.multicast)
	}
	if p1InDiff.broadcast > 100 {
		t.Errorf("Large number of inbound Broad packets %d, want <= 100)", p1InDiff.broadcast)
	}
	if p2OutDiff.broadcast > 100 {
		t.Errorf("Large number of outbound Broadcast packets %d, want <= 100)", p2OutDiff.broadcast)
	}

	if ateOutPkts == 0 {
		t.Error("Flow did not send any packet")
	} else if avg := octets / ateOutPkts; avg > uint64(packetSize) {
		t.Errorf("Flow source packet size average got %d, want <= %d (MTU)", avg, packetSize)
	}
	if p1InDiff.unicast < ateOutPkts {
		if largeMTU && p1InDiff.drop < ateOutPkts {
			t.Errorf("DUT received too few source packets: got %d, want >= %d", p1InDiff.unicast, ateOutPkts)
		}
	}

	if ateInPkts == 0 {
		// The PacketLargerThanMTU cases do not expect to receive packets,
		// so this is not an error.
		t.Log("Flow did not receive any packet")
	} else if avg := octets / ateInPkts; avg > uint64(tc.mtu) {
		t.Errorf("Flow destination packet size average got %d, want <= %d (MTU)", avg, tc.mtu)
	}
	if ateInPkts > p2OutDiff.unicast {
		t.Errorf("ATE received too many destination packets: got %d, want <= %d", ateInPkts, p2OutDiff.unicast)
	}

	lossPct := (float32(ateOutPkts-ateInPkts) / float32(ateOutPkts)) * 100
	t.Logf("flow loss-pct %f", lossPct)
	return lossPct < 0.5 // 0.5% loss.
}

func (tc *testCase) testMTU(t *testing.T) {
	tc.configureDUT(t)
	tc.configureATE(t)
	wantBreakouts := tc.configureDUTBreakout(t, tc.dut)

	t.Run("VerifyDUT", func(t *testing.T) { tc.verifyDUT(t, wantBreakouts) })
	t.Run("VerifyATE", func(t *testing.T) { tc.verifyATE(t) })

	for _, c := range []struct {
		ipName         string
		shouldFrag     bool
		configIPHeader otgFlowConfigurator
		waitARP        otgNeighborVerification
	}{
		{"IPv4", true, tc.configureIPv4FlowHeader, tc.waitOTGIPv4NeighborEntry},
		{"IPv4-DF", false, tc.configureIPv4DfFlowHeader, tc.waitOTGIPv4NeighborEntry},
		{"IPv6", false, tc.configureIPv6FlowHeader, tc.waitOTGIPv6NeighborEntry},
	} {
		t.Run(c.ipName, func(t *testing.T) {
			t.Run("PacketLargerThanMTU", func(t *testing.T) {
				if c.shouldFrag {
					t.Skip("Packet fragmentation is not expected at line rate.")
				}
				if got := tc.testFlow(t, tc.mtu+64, c.configIPHeader, true, c.waitARP); got {
					t.Errorf("Traffic flow got %v, want false", got)
				}
			})
			t.Run("PacketExactlyMTU", func(t *testing.T) {
				if got := tc.testFlow(t, tc.mtu, c.configIPHeader, false, c.waitARP); !got {
					t.Errorf("Traffic flow got %v, want true", got)
				}
			})
			t.Run("PacketSmallerThanMTU", func(t *testing.T) {
				if got := tc.testFlow(t, tc.mtu-64, c.configIPHeader, false, c.waitARP); !got {
					t.Errorf("Traffic flow got %v, want true", got)
				}
			})
		})
	}
}

func TestMTUs(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	// These are the L3 MTUs, i.e. the payload portion of an Ethernet frame.
	mtus := []uint16{1500, 5000, 9236}

	for _, mtu := range mtus {
		top := gosnappi.NewConfig()
		tc := &testCase{
			mtu: mtu,
			dut: dut,
			ate: ate,
			top: top,
		}
		t.Run(fmt.Sprintf("MTU=%d", mtu), tc.testMTU)
	}
}
