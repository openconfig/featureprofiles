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

package bgp_always_compare_med_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/networkinstance"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	otg "github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	trafficDuration          = 15 * time.Second
	advertisedRoutesv4Net    = "203.0.113.1"
	advertisedRoutesv4Prefix = 32
	advertisedRoutesv6Net    = "2001:db8:203:113::1"
	advertisedRoutesv6Prefix = 128
	advertisedSetBv4Net      = "198.51.100.1"
	advertisedSetBv6Net      = "2001:db8:198:51::1"
	peerGrpName1             = "BGP-PEER-GROUP1"
	peerGrpName2             = "BGP-PEER-GROUP2"
	peerGrpName3             = "BGP-PEER-GROUP3"
	peerGrpName4             = "BGP-PEER-GROUP4"
	tolerancePct             = 2
	routeCount               = 254
	dutAS                    = 65501
	ateAS1                   = 65501
	ateAS2                   = 65502
	ateAS3                   = 65503
	ateAS4                   = 65504
	confedID                 = 65510
	confedExtAS              = 65505
	confedLocalPref          = 100
	plenIPv4                 = 30
	plenIPv6                 = 126
	rplAllowPolicy           = "ALLOW"
	setMEDPolicy100          = "SET-MED-100"
	setMEDPolicy50           = "SET-MED-50"
	addMEDPolicy50           = "ADD-MED-50"
	addMEDPolicy20           = "ADD-MED-20"
	subMEDPolicy20           = "SUB-MED-20"
	subMEDPolicy60           = "SUB-MED-60"
	subMEDPolicy150          = "SUB-MED-150"
	aclStatement20           = "20"
	allowStatementID         = "id-1"
	bgpMED100                = uint32(100)
	bgpMED50                 = uint32(50)
	bgpMED120                = uint32(120)
	bgpMED40                 = uint32(40)
	bgpMED0                  = uint32(0)
	incomingMED100           = uint32(100)
	flow1                    = "flowPort1toPort2"
	flow2                    = "flowPort1toPort3"
	flow1V6                  = "flowPort1toPort2V6"
	flow2V6                  = "flowPort1toPort3V6"
	flow1To4                 = "flowPort1toPort4"
	flow1To4V6               = "flowPort1toPort4V6"
	flow2To4                 = "flowPort2toPort4"
	flow2To4V6               = "flowPort2toPort4V6"
	flow2To1                 = "flowPort2toPort1"
	flow2To1V6               = "flowPort2toPort1V6"
)

var (
	dutSrc = attrs.Attributes{
		Desc:    "DUT to ATE source",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::192:0:2:1",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	ateSrc = attrs.Attributes{
		Name:    "ateSrc",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::192:0:2:2",
		MAC:     "02:00:01:01:01:01",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	dutDst1 = attrs.Attributes{
		Desc:    "DUT to ATE destination 1",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::192:0:2:5",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	ateDst1 = attrs.Attributes{
		Name:    "atedst1",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::192:0:2:6",
		MAC:     "02:00:02:01:01:01",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	dutDst2 = attrs.Attributes{
		Desc:    "DUT to ATE destination 2",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::192:0:2:9",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	ateDst2 = attrs.Attributes{
		Name:    "atedst2",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8::192:0:2:a",
		MAC:     "02:00:03:01:01:01",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	dutDst3 = attrs.Attributes{
		Desc:    "DUT to ATE confederation peer",
		IPv4:    "192.0.2.13",
		IPv6:    "2001:db8::192:0:2:d",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
	ateDst3 = attrs.Attributes{
		Name:    "atedst3",
		IPv4:    "192.0.2.14",
		IPv6:    "2001:db8::192:0:2:e",
		MAC:     "02:00:04:01:01:01",
		IPv4Len: plenIPv4,
		IPv6Len: plenIPv6,
	}
)

type bgpNeighbor struct {
	as         uint32
	neighborip string
	isV4       bool
	peerGrp    string
}

type medPolicySpec struct {
	name   string
	med    uint32
	action oc.E_BgpPolicy_BgpSetMedAction
	hasMED bool
}

var medPolicySpecs = []medPolicySpec{
	{name: rplAllowPolicy},
	{name: setMEDPolicy100, med: 100, action: oc.BgpPolicy_BgpSetMedAction_SET, hasMED: true},
	{name: setMEDPolicy50, med: 50, action: oc.BgpPolicy_BgpSetMedAction_SET, hasMED: true},
	{name: addMEDPolicy50, med: 50, action: oc.BgpPolicy_BgpSetMedAction_ADD, hasMED: true},
	{name: addMEDPolicy20, med: 20, action: oc.BgpPolicy_BgpSetMedAction_ADD, hasMED: true},
	{name: subMEDPolicy20, med: 20, action: oc.BgpPolicy_BgpSetMedAction_SUBTRACT, hasMED: true},
	{name: subMEDPolicy60, med: 60, action: oc.BgpPolicy_BgpSetMedAction_SUBTRACT, hasMED: true},
	{name: subMEDPolicy150, med: 150, action: oc.BgpPolicy_BgpSetMedAction_SUBTRACT, hasMED: true},
}

const defaultBGPInstanceName = "BGP"

func bgpProtocolPath(dut *ondatra.DUTDevice) *networkinstance.NetworkInstance_ProtocolPath {
	return gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, defaultBGPInstanceName)
}

func allNeighborIPs() []string {
	return []string{ateSrc.IPv4, ateDst1.IPv4, ateDst2.IPv4, ateSrc.IPv6, ateDst1.IPv6, ateDst2.IPv6}
}

func confedNeighborIPs() []string {
	return []string{ateSrc.IPv4, ateDst1.IPv4, ateDst3.IPv4, ateSrc.IPv6, ateDst1.IPv6, ateDst3.IPv6}
}

func ebgpNeighborIPs() []string {
	return []string{ateDst1.IPv4, ateDst1.IPv6, ateDst2.IPv4, ateDst2.IPv6}
}

// configureDUT configures links 1 through 4 on the DUT.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	dc := gnmi.OC()
	for _, spec := range []struct {
		port string
		attr attrs.Attributes
	}{
		{port: "port1", attr: dutSrc},
		{port: "port2", attr: dutDst1},
		{port: "port3", attr: dutDst2},
		{port: "port4", attr: dutDst3},
	} {
		p := dut.Port(t, spec.port)
		intf := spec.attr.NewOCInterface(p.Name(), dut)
		if deviations.FrBreakoutFix(dut) && p.PMD() == ondatra.PMD100GBASEFR {
			eth := intf.GetOrCreateEthernet()
			eth.SetAutoNegotiate(false)
			eth.SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
			eth.SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
		}
		gnmi.Update(t, dut, dc.Interface(intf.GetName()).Config(), intf)
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, p)
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, intf.GetName(), deviations.DefaultNetworkInstance(dut), 0)
		}
	}
}

// verifyPortsUp asserts that each named port on the DUT is operating.
func verifyPortsUp(t *testing.T, dut *ondatra.DUTDevice, portNames ...string) {
	t.Helper()
	batch := gnmi.OCBatch()
	ports := make([]*ondatra.Port, 0, len(portNames))
	for _, name := range portNames {
		p := dut.Port(t, name)
		ports = append(ports, p)
		batch.AddPaths(gnmi.OC().Interface(p.Name()).OperStatus())
	}
	results := gnmi.Get(t, dut, batch.State())
	for _, p := range ports {
		intf := results.GetInterface(p.Name())
		if intf.GetOperStatus() != oc.Interface_OperStatus_UP {
			t.Errorf("Interface(%q).OperStatus = %v, want %v", p.Name(), intf.GetOperStatus(), oc.Interface_OperStatus_UP)
		}
	}
}

func applyPeerGroupImportPolicy(dut *ondatra.DUTDevice, pg *oc.NetworkInstance_Protocol_Bgp_PeerGroup, policy string) {
	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		pg.GetOrCreateApplyPolicy().SetImportPolicy([]string{policy})
		return
	}
	for _, afi := range []oc.E_BgpTypes_AFI_SAFI_TYPE{
		oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
		oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
	} {
		af := pg.GetOrCreateAfiSafi(afi)
		af.Enabled = ygot.Bool(true)
		af.GetOrCreateApplyPolicy().SetImportPolicy([]string{policy})
	}
}

// bgpCreateNbr creates a non-confederated BGP object with dual-stack neighbors pointing to ateSrc, ateDst1, and ateDst2.
func bgpCreateNbr(localAS uint32, dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol {
	nbrs := []*bgpNeighbor{
		{as: ateAS1, neighborip: ateSrc.IPv4, isV4: true, peerGrp: peerGrpName1},
		{as: ateAS2, neighborip: ateDst1.IPv4, isV4: true, peerGrp: peerGrpName2},
		{as: ateAS3, neighborip: ateDst2.IPv4, isV4: true, peerGrp: peerGrpName3},
		{as: ateAS1, neighborip: ateSrc.IPv6, isV4: false, peerGrp: peerGrpName1},
		{as: ateAS2, neighborip: ateDst1.IPv6, isV4: false, peerGrp: peerGrpName2},
		{as: ateAS3, neighborip: ateDst2.IPv6, isV4: false, peerGrp: peerGrpName3},
	}

	dutOCRoot := &oc.Root{}
	ni1 := dutOCRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	niProto := ni1.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, defaultBGPInstanceName)
	bgp := niProto.GetOrCreateBgp()
	global := bgp.GetOrCreateGlobal()
	global.RouterId = ygot.String(dutDst2.IPv4)
	global.As = ygot.Uint32(localAS)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)

	// Define all peer groups because OC requires a neighbor's peer-group to exist.
	pg1 := bgp.GetOrCreatePeerGroup(peerGrpName1)
	pg1.PeerAs = ygot.Uint32(ateAS1)
	pg1.PeerGroupName = ygot.String(peerGrpName1)

	pg2 := bgp.GetOrCreatePeerGroup(peerGrpName2)
	pg2.PeerAs = ygot.Uint32(ateAS2)
	pg2.PeerGroupName = ygot.String(peerGrpName2)

	pg3 := bgp.GetOrCreatePeerGroup(peerGrpName3)
	pg3.PeerAs = ygot.Uint32(ateAS3)
	pg3.PeerGroupName = ygot.String(peerGrpName3)

	applyPeerGroupImportPolicy(dut, pg2, rplAllowPolicy)
	applyPeerGroupImportPolicy(dut, pg3, rplAllowPolicy)

	for _, nbr := range nbrs {
		n := bgp.GetOrCreateNeighbor(nbr.neighborip)
		n.PeerGroup = ygot.String(nbr.peerGrp)
		n.PeerAs = ygot.Uint32(nbr.as)
		n.Enabled = ygot.Bool(true)
		n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(nbr.isV4)
		n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(!nbr.isV4)
	}
	return niProto
}

// bgpCreateConfedNbr creates the RT-1.12.6 confederation BGP object with Links 1 (iBGP), 2 (eBGP), and 4 (cBGP).
func bgpCreateConfedNbr(localAS uint32, dut *ondatra.DUTDevice, alwaysCompareMED bool) *oc.NetworkInstance_Protocol {
	nbrs := []*bgpNeighbor{
		{as: ateAS1, neighborip: ateSrc.IPv4, isV4: true, peerGrp: peerGrpName1},
		{as: ateAS2, neighborip: ateDst1.IPv4, isV4: true, peerGrp: peerGrpName2},
		{as: ateAS4, neighborip: ateDst3.IPv4, isV4: true, peerGrp: peerGrpName4},
		{as: ateAS1, neighborip: ateSrc.IPv6, isV4: false, peerGrp: peerGrpName1},
		{as: ateAS2, neighborip: ateDst1.IPv6, isV4: false, peerGrp: peerGrpName2},
		{as: ateAS4, neighborip: ateDst3.IPv6, isV4: false, peerGrp: peerGrpName4},
	}

	dutOCRoot := &oc.Root{}
	ni1 := dutOCRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	niProto := ni1.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, defaultBGPInstanceName)
	bgp := niProto.GetOrCreateBgp()
	global := bgp.GetOrCreateGlobal()
	global.RouterId = ygot.String(dutDst2.IPv4)
	global.As = ygot.Uint32(localAS)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateRouteSelectionOptions().AlwaysCompareMed = ygot.Bool(alwaysCompareMED)
	cfgplugins.ConfigureBGPConfederation(bgp, confedID, []uint32{ateAS4})

	pg1 := bgp.GetOrCreatePeerGroup(peerGrpName1)
	pg1.PeerAs = ygot.Uint32(ateAS1)
	pg1.PeerGroupName = ygot.String(peerGrpName1)
	applyPeerGroupImportPolicy(dut, pg1, rplAllowPolicy)

	pg2 := bgp.GetOrCreatePeerGroup(peerGrpName2)
	pg2.PeerAs = ygot.Uint32(ateAS2)
	pg2.PeerGroupName = ygot.String(peerGrpName2)
	applyPeerGroupImportPolicy(dut, pg2, setMEDPolicy100)

	pg4 := bgp.GetOrCreatePeerGroup(peerGrpName4)
	pg4.PeerAs = ygot.Uint32(ateAS4)
	pg4.PeerGroupName = ygot.String(peerGrpName4)
	applyPeerGroupImportPolicy(dut, pg4, setMEDPolicy50)

	for _, nbr := range nbrs {
		n := bgp.GetOrCreateNeighbor(nbr.neighborip)
		n.PeerGroup = ygot.String(nbr.peerGrp)
		n.PeerAs = ygot.Uint32(nbr.as)
		n.Enabled = ygot.Bool(true)
		n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(nbr.isV4)
		n.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(!nbr.isV4)
	}
	return niProto
}

// valOrZero safely unpacks a ygnmi.Value that may be nil when Watch.Await times out with no updates.
func valOrZero[T any](v *ygnmi.Value[T]) (T, bool) {
	if v == nil {
		var zero T
		return zero, false
	}
	return v.Val()
}

// pendingWatch is a started gnmi.Watch and the check that reports it if it times out.
type pendingWatch[T any] struct {
	watcher *gnmi.Watcher[T]
	onFail  func(*ygnmi.Value[T])
}

// awaitAll awaits watches that were all started up front, so their timeouts run concurrently.
func awaitAll[T any](t *testing.T, watches []pendingWatch[T]) {
	t.Helper()
	for _, w := range watches {
		if val, ok := w.watcher.Await(t); !ok {
			w.onFail(val)
		}
	}
}

// watchCount starts a watch for a counter leaf to reach want; desc names the leaf in the failure message.
func watchCount(t *testing.T, dut *ondatra.DUTDevice, q ygnmi.SingletonQuery[uint32], want uint32, desc string) pendingWatch[uint32] {
	t.Helper()
	w := gnmi.Watch(t, dut, q, time.Minute, func(v *ygnmi.Value[uint32]) bool {
		got, present := v.Val()
		return present && got == want
	})
	return pendingWatch[uint32]{watcher: w, onFail: func(val *ygnmi.Value[uint32]) {
		got, _ := valOrZero(val)
		t.Errorf("%s = %d, want %d", desc, got, want)
	}}
}

func verifyOTGBGPTelemetry(t *testing.T, otg *otg.OTG, c gosnappi.Config, wantState string) {
	t.Helper()
	var watches []pendingWatch[otgtelemetry.E_BgpPeer_SessionState]
	watchPeer := func(name string) {
		w := gnmi.Watch(t, otg, gnmi.OTG().BgpPeer(name).SessionState().State(), time.Minute, func(v *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) bool {
			currState, present := v.Val()
			return present && currState.String() == wantState
		})
		watches = append(watches, pendingWatch[otgtelemetry.E_BgpPeer_SessionState]{watcher: w, onFail: func(val *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) {
			gotState, _ := valOrZero(val)
			t.Errorf("OTG BgpPeer(%q).SessionState = %v, want %s", name, gotState, wantState)
		}})
	}
	for _, d := range c.Devices().Items() {
		for _, ip := range d.Bgp().Ipv4Interfaces().Items() {
			for _, configPeer := range ip.Peers().Items() {
				watchPeer(configPeer.Name())
			}
		}
		for _, ip := range d.Bgp().Ipv6Interfaces().Items() {
			for _, configPeer := range ip.Peers().Items() {
				watchPeer(configPeer.Name())
			}
		}
	}
	awaitAll(t, watches)
}

// verifyBgpTelemetryForNeighbors checks that the DUT has established BGP sessions for the given neighbors.
func verifyBgpTelemetryForNeighbors(t *testing.T, dut *ondatra.DUTDevice, nbrIPs []string) {
	t.Helper()
	t.Logf("Verifying BGP state.")
	bgpPath := bgpProtocolPath(dut).Bgp()
	want := oc.Bgp_Neighbor_SessionState_ESTABLISHED

	var watches []pendingWatch[oc.E_Bgp_Neighbor_SessionState]
	for _, nbr := range nbrIPs {
		nbrPath := bgpPath.Neighbor(nbr)
		t.Logf("Waiting for BGP neighbor %s to establish...", nbr)
		w := gnmi.Watch(t, dut, nbrPath.SessionState().State(), time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return present && state == want
		})
		watches = append(watches, pendingWatch[oc.E_Bgp_Neighbor_SessionState]{watcher: w, onFail: func(status *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) {
			gotState, _ := valOrZero(status)
			if st, present := gnmi.Lookup(t, dut, nbrPath.State()).Val(); present {
				fptest.LogQuery(t, "BGP reported state", nbrPath.State(), st)
			}
			t.Fatalf("BGP Neighbor(%q).SessionState = %v, want %v", nbr, gotState, want)
		}})
	}
	awaitAll(t, watches)
	t.Logf("BGP adjacencies established for %v", nbrIPs)
}

// verifyBgpTelemetry checks that the DUT has established BGP sessions for all 6 non-confederated IPv4 and IPv6 neighbors.
func verifyBgpTelemetry(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	verifyBgpTelemetryForNeighbors(t, dut, allNeighborIPs())
}

// verifyConfederationState validates confederation identifier and member-as telemetry on the DUT.
func verifyConfederationState(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	confedPath := bgpProtocolPath(dut).Bgp().Global().Confederation()
	if val, ok := gnmi.Watch(t, dut, confedPath.Identifier().State(), time.Minute, func(v *ygnmi.Value[uint32]) bool {
		got, present := v.Val()
		return present && got == uint32(confedID)
	}).Await(t); !ok {
		got, _ := valOrZero(val)
		t.Errorf("BGP Confederation.Identifier().State() = %d, want %d", got, confedID)
	}
	val, ok := gnmi.Watch(t, dut, confedPath.MemberAs().State(), time.Minute, func(v *ygnmi.Value[[]uint32]) bool {
		members, present := v.Val()
		return present && slices.Contains(members, uint32(ateAS4))
	}).Await(t)
	if !ok {
		got, _ := valOrZero(val)
		t.Errorf("BGP Confederation.MemberAs().State() = %v, want member %d present", got, ateAS4)
	}
}

// configureOTG configures dual-stack interfaces, 6 BGP peers, advertised v4/v6 routes, and 4 traffic flows for RT-1.12.1-5.
func configureOTG(t *testing.T, otg *otg.OTG, includeMED bool, incomingMED uint32) gosnappi.Config {
	t.Helper()
	config := gosnappi.NewConfig()
	port1 := config.Ports().Add().SetName("port1")
	port2 := config.Ports().Add().SetName("port2")
	port3 := config.Ports().Add().SetName("port3")

	iDut1Dev := config.Devices().Add().SetName(ateSrc.Name)
	iDut1Eth := iDut1Dev.Ethernets().Add().SetName(ateSrc.Name + ".Eth").SetMac(ateSrc.MAC)
	iDut1Eth.Connection().SetPortName(port1.Name())
	iDut1Ipv4 := iDut1Eth.Ipv4Addresses().Add().SetName(ateSrc.Name + ".IPv4")
	iDut1Ipv4.SetAddress(ateSrc.IPv4).SetGateway(dutSrc.IPv4).SetPrefix(uint32(ateSrc.IPv4Len))
	iDut1Ipv6 := iDut1Eth.Ipv6Addresses().Add().SetName(ateSrc.Name + ".IPv6")
	iDut1Ipv6.SetAddress(ateSrc.IPv6).SetGateway(dutSrc.IPv6).SetPrefix(uint32(ateSrc.IPv6Len))

	iDut2Dev := config.Devices().Add().SetName(ateDst1.Name)
	iDut2Eth := iDut2Dev.Ethernets().Add().SetName(ateDst1.Name + ".Eth").SetMac(ateDst1.MAC)
	iDut2Eth.Connection().SetPortName(port2.Name())
	iDut2Ipv4 := iDut2Eth.Ipv4Addresses().Add().SetName(ateDst1.Name + ".IPv4")
	iDut2Ipv4.SetAddress(ateDst1.IPv4).SetGateway(dutDst1.IPv4).SetPrefix(uint32(ateDst1.IPv4Len))
	iDut2Ipv6 := iDut2Eth.Ipv6Addresses().Add().SetName(ateDst1.Name + ".IPv6")
	iDut2Ipv6.SetAddress(ateDst1.IPv6).SetGateway(dutDst1.IPv6).SetPrefix(uint32(ateDst1.IPv6Len))

	iDut3Dev := config.Devices().Add().SetName(ateDst2.Name)
	iDut3Eth := iDut3Dev.Ethernets().Add().SetName(ateDst2.Name + ".Eth").SetMac(ateDst2.MAC)
	iDut3Eth.Connection().SetPortName(port3.Name())
	iDut3Ipv4 := iDut3Eth.Ipv4Addresses().Add().SetName(ateDst2.Name + ".IPv4")
	iDut3Ipv4.SetAddress(ateDst2.IPv4).SetGateway(dutDst2.IPv4).SetPrefix(uint32(ateDst2.IPv4Len))
	iDut3Ipv6 := iDut3Eth.Ipv6Addresses().Add().SetName(ateDst2.Name + ".IPv6")
	iDut3Ipv6.SetAddress(ateDst2.IPv6).SetGateway(dutDst2.IPv6).SetPrefix(uint32(ateDst2.IPv6Len))

	// BGP sessions (IPv4 + IPv6 on all 3 ATE devices).
	iDut1Bgp := iDut1Dev.Bgp().SetRouterId(iDut1Ipv4.Address())
	iDut1Bgp4Peer := iDut1Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1Ipv4.Name()).Peers().Add().SetName(ateSrc.Name + ".BGP4.peer")
	iDut1Bgp4Peer.SetPeerAddress(iDut1Ipv4.Gateway()).SetAsNumber(ateAS1).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	iDut1Bgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true)

	iDut1Bgp6Peer := iDut1Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut1Ipv6.Name()).Peers().Add().SetName(ateSrc.Name + ".BGP6.peer")
	iDut1Bgp6Peer.SetPeerAddress(iDut1Ipv6.Gateway()).SetAsNumber(ateAS1).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
	iDut1Bgp6Peer.LearnedInformationFilter().SetUnicastIpv6Prefix(true)

	iDut2Bgp := iDut2Dev.Bgp().SetRouterId(iDut2Ipv4.Address())
	iDut2Bgp4Peer := iDut2Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut2Ipv4.Name()).Peers().Add().SetName(ateDst1.Name + ".BGP4.peer")
	iDut2Bgp4Peer.SetPeerAddress(iDut2Ipv4.Gateway()).SetAsNumber(ateAS2).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)

	iDut2Bgp6Peer := iDut2Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut2Ipv6.Name()).Peers().Add().SetName(ateDst1.Name + ".BGP6.peer")
	iDut2Bgp6Peer.SetPeerAddress(iDut2Ipv6.Gateway()).SetAsNumber(ateAS2).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)

	iDut3Bgp := iDut3Dev.Bgp().SetRouterId(iDut3Ipv4.Address())
	iDut3Bgp4Peer := iDut3Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut3Ipv4.Name()).Peers().Add().SetName(ateDst2.Name + ".BGP4.peer")
	iDut3Bgp4Peer.SetPeerAddress(iDut3Ipv4.Gateway()).SetAsNumber(ateAS3).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)

	iDut3Bgp6Peer := iDut3Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut3Ipv6.Name()).Peers().Add().SetName(ateDst2.Name + ".BGP6.peer")
	iDut3Bgp6Peer.SetPeerAddress(iDut3Ipv6.Gateway()).SetAsNumber(ateAS3).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)

	// Advertised IPv4 routes from Port 2 and Port 3.
	bgpNeti1Bgp4PeerRoutes := iDut2Bgp4Peer.V4Routes().Add().SetName(ateDst1.Name + ".BGP4.Route")
	bgpNeti1Bgp4PeerRoutes.SetNextHopIpv4Address(iDut2Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	bgpNeti1Bgp4PeerRoutes.Addresses().Add().
		SetAddress(advertisedRoutesv4Net).
		SetPrefix(advertisedRoutesv4Prefix).
		SetCount(routeCount)

	bgpNeti2Bgp4PeerRoutes := iDut3Bgp4Peer.V4Routes().Add().SetName(ateDst2.Name + ".BGP4.Route")
	bgpNeti2Bgp4PeerRoutes.SetNextHopIpv4Address(iDut3Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	bgpNeti2Bgp4PeerRoutes.Addresses().Add().
		SetAddress(advertisedRoutesv4Net).
		SetPrefix(advertisedRoutesv4Prefix).
		SetCount(routeCount)

	// Advertised IPv6 routes from Port 2 and Port 3.
	bgpNeti1Bgp6PeerRoutes := iDut2Bgp6Peer.V6Routes().Add().SetName(ateDst1.Name + ".BGP6.Route")
	bgpNeti1Bgp6PeerRoutes.SetNextHopIpv6Address(iDut2Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	bgpNeti1Bgp6PeerRoutes.Addresses().Add().
		SetAddress(advertisedRoutesv6Net).
		SetPrefix(advertisedRoutesv6Prefix).
		SetCount(routeCount)

	bgpNeti2Bgp6PeerRoutes := iDut3Bgp6Peer.V6Routes().Add().SetName(ateDst2.Name + ".BGP6.Route")
	bgpNeti2Bgp6PeerRoutes.SetNextHopIpv6Address(iDut3Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	bgpNeti2Bgp6PeerRoutes.Addresses().Add().
		SetAddress(advertisedRoutesv6Net).
		SetPrefix(advertisedRoutesv6Prefix).
		SetCount(routeCount)

	if includeMED {
		for _, rr4 := range []gosnappi.BgpV4RouteRange{bgpNeti1Bgp4PeerRoutes, bgpNeti2Bgp4PeerRoutes} {
			rr4.Advanced().SetIncludeMultiExitDiscriminator(true).SetMultiExitDiscriminator(incomingMED)
		}
		for _, rr6 := range []gosnappi.BgpV6RouteRange{bgpNeti1Bgp6PeerRoutes, bgpNeti2Bgp6PeerRoutes} {
			rr6.Advanced().SetIncludeMultiExitDiscriminator(true).SetMultiExitDiscriminator(incomingMED)
		}
	}

	// Traffic flows (IPv4 and IPv6 from Port 1 to Port 2 / Port 3).
	t.Logf("Configuring OTG IPv4 and IPv6 traffic flows...")
	addV4Flow(config, flow1, iDut1Eth.Mac(), iDut1Ipv4.Address(), iDut1Ipv4.Name(), bgpNeti1Bgp4PeerRoutes.Name(), advertisedRoutesv4Net)
	addV4Flow(config, flow2, iDut1Eth.Mac(), iDut1Ipv4.Address(), iDut1Ipv4.Name(), bgpNeti2Bgp4PeerRoutes.Name(), advertisedRoutesv4Net)
	addV6Flow(config, flow1V6, iDut1Eth.Mac(), iDut1Ipv6.Address(), iDut1Ipv6.Name(), bgpNeti1Bgp6PeerRoutes.Name(), advertisedRoutesv6Net)
	addV6Flow(config, flow2V6, iDut1Eth.Mac(), iDut1Ipv6.Address(), iDut1Ipv6.Name(), bgpNeti2Bgp6PeerRoutes.Name(), advertisedRoutesv6Net)

	t.Logf("Pushing config to OTG and starting protocols...")
	otg.PushConfig(t, config)
	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, config, "IPv4")
	otgutils.WaitForARP(t, otg, config, "IPv6")
	return config
}

// configureConfedOTG configures OTG Links 1 (iBGP), 2 (eBGP), and 4 (cBGP) for RT-1.12.6.
func configureConfedOTG(t *testing.T, otg *otg.OTG) gosnappi.Config {
	t.Helper()
	config := gosnappi.NewConfig()
	port1 := config.Ports().Add().SetName("port1")
	port2 := config.Ports().Add().SetName("port2")
	port4 := config.Ports().Add().SetName("port4")

	iDut1Dev := config.Devices().Add().SetName(ateSrc.Name)
	iDut1Eth := iDut1Dev.Ethernets().Add().SetName(ateSrc.Name + ".Eth").SetMac(ateSrc.MAC)
	iDut1Eth.Connection().SetPortName(port1.Name())
	iDut1Ipv4 := iDut1Eth.Ipv4Addresses().Add().SetName(ateSrc.Name + ".IPv4")
	iDut1Ipv4.SetAddress(ateSrc.IPv4).SetGateway(dutSrc.IPv4).SetPrefix(uint32(ateSrc.IPv4Len))
	iDut1Ipv6 := iDut1Eth.Ipv6Addresses().Add().SetName(ateSrc.Name + ".IPv6")
	iDut1Ipv6.SetAddress(ateSrc.IPv6).SetGateway(dutSrc.IPv6).SetPrefix(uint32(ateSrc.IPv6Len))

	iDut2Dev := config.Devices().Add().SetName(ateDst1.Name)
	iDut2Eth := iDut2Dev.Ethernets().Add().SetName(ateDst1.Name + ".Eth").SetMac(ateDst1.MAC)
	iDut2Eth.Connection().SetPortName(port2.Name())
	iDut2Ipv4 := iDut2Eth.Ipv4Addresses().Add().SetName(ateDst1.Name + ".IPv4")
	iDut2Ipv4.SetAddress(ateDst1.IPv4).SetGateway(dutDst1.IPv4).SetPrefix(uint32(ateDst1.IPv4Len))
	iDut2Ipv6 := iDut2Eth.Ipv6Addresses().Add().SetName(ateDst1.Name + ".IPv6")
	iDut2Ipv6.SetAddress(ateDst1.IPv6).SetGateway(dutDst1.IPv6).SetPrefix(uint32(ateDst1.IPv6Len))

	iDut4Dev := config.Devices().Add().SetName(ateDst3.Name)
	iDut4Eth := iDut4Dev.Ethernets().Add().SetName(ateDst3.Name + ".Eth").SetMac(ateDst3.MAC)
	iDut4Eth.Connection().SetPortName(port4.Name())
	iDut4Ipv4 := iDut4Eth.Ipv4Addresses().Add().SetName(ateDst3.Name + ".IPv4")
	iDut4Ipv4.SetAddress(ateDst3.IPv4).SetGateway(dutDst3.IPv4).SetPrefix(uint32(ateDst3.IPv4Len))
	iDut4Ipv6 := iDut4Eth.Ipv6Addresses().Add().SetName(ateDst3.Name + ".IPv6")
	iDut4Ipv6.SetAddress(ateDst3.IPv6).SetGateway(dutDst3.IPv6).SetPrefix(uint32(ateDst3.IPv6Len))

	// Link 1: iBGP (AS 65501).
	iDut1Bgp := iDut1Dev.Bgp().SetRouterId(iDut1Ipv4.Address())
	iDut1Bgp4Peer := iDut1Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1Ipv4.Name()).Peers().Add().SetName(ateSrc.Name + ".BGP4.peer")
	iDut1Bgp4Peer.SetPeerAddress(iDut1Ipv4.Gateway()).SetAsNumber(ateAS1).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
	iDut1Bgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true)

	iDut1Bgp6Peer := iDut1Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut1Ipv6.Name()).Peers().Add().SetName(ateSrc.Name + ".BGP6.peer")
	iDut1Bgp6Peer.SetPeerAddress(iDut1Ipv6.Gateway()).SetAsNumber(ateAS1).SetAsType(gosnappi.BgpV6PeerAsType.IBGP)
	iDut1Bgp6Peer.LearnedInformationFilter().SetUnicastIpv6Prefix(true)

	// Link 2: external eBGP (AS 65502).
	iDut2Bgp := iDut2Dev.Bgp().SetRouterId(iDut2Ipv4.Address())
	iDut2Bgp4Peer := iDut2Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut2Ipv4.Name()).Peers().Add().SetName(ateDst1.Name + ".BGP4.peer")
	iDut2Bgp4Peer.SetPeerAddress(iDut2Ipv4.Gateway()).SetAsNumber(ateAS2).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)

	iDut2Bgp6Peer := iDut2Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut2Ipv6.Name()).Peers().Add().SetName(ateDst1.Name + ".BGP6.peer")
	iDut2Bgp6Peer.SetPeerAddress(iDut2Ipv6.Gateway()).SetAsNumber(ateAS2).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)

	// Link 4: confederation cBGP (member-AS 65504). LOCAL_PREF is carried across confederation
	// sub-AS boundaries (RFC 5065), so set it explicitly to match the iBGP default; otherwise some
	// ATEs send 0 and the cBGP path loses on LOCAL_PREF before MED is compared.
	iDut4Bgp := iDut4Dev.Bgp().SetRouterId(iDut4Ipv4.Address())
	iDut4Bgp4Peer := iDut4Bgp.Ipv4Interfaces().Add().SetIpv4Name(iDut4Ipv4.Name()).Peers().Add().SetName(ateDst3.Name + ".BGP4.peer")
	iDut4Bgp4Peer.SetPeerAddress(iDut4Ipv4.Gateway()).SetAsNumber(ateAS4).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)

	iDut4Bgp6Peer := iDut4Bgp.Ipv6Interfaces().Add().SetIpv6Name(iDut4Ipv6.Name()).Peers().Add().SetName(ateDst3.Name + ".BGP6.peer")
	iDut4Bgp6Peer.SetPeerAddress(iDut4Ipv6.Gateway()).SetAsNumber(ateAS4).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)

	// Prefix Set A (eBGP vs cBGP): Port 2 advertises AS_SEQ [65502]; Port 4 advertises AS_CONFED_SEQ (65504), AS_SEQ [65505].
	p2SetAV4 := iDut2Bgp4Peer.V4Routes().Add().SetName(ateDst1.Name + ".SetA.BGP4")
	p2SetAV4.SetNextHopIpv4Address(iDut2Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	p2SetAV4.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_SEQ)
	p2SetAV4.Addresses().Add().SetAddress(advertisedRoutesv4Net).SetPrefix(advertisedRoutesv4Prefix).SetCount(routeCount)

	p2SetAV6 := iDut2Bgp6Peer.V6Routes().Add().SetName(ateDst1.Name + ".SetA.BGP6")
	p2SetAV6.SetNextHopIpv6Address(iDut2Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	p2SetAV6.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_SEQ)
	p2SetAV6.Addresses().Add().SetAddress(advertisedRoutesv6Net).SetPrefix(advertisedRoutesv6Prefix).SetCount(routeCount)

	p4SetAV4 := iDut4Bgp4Peer.V4Routes().Add().SetName(ateDst3.Name + ".SetA.BGP4")
	p4SetAV4.SetNextHopIpv4Address(iDut4Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	p4SetAV4.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_CONFED_SEQ).
		Segments().Add().SetType(gosnappi.BgpAsPathSegmentType.AS_SEQ).SetAsNumbers([]uint32{confedExtAS})
	p4SetAV4.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(confedLocalPref)
	p4SetAV4.Addresses().Add().SetAddress(advertisedRoutesv4Net).SetPrefix(advertisedRoutesv4Prefix).SetCount(routeCount)

	p4SetAV6 := iDut4Bgp6Peer.V6Routes().Add().SetName(ateDst3.Name + ".SetA.BGP6")
	p4SetAV6.SetNextHopIpv6Address(iDut4Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	p4SetAV6.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_CONFED_SEQ).
		Segments().Add().SetType(gosnappi.BgpAsPathSegmentType.AS_SEQ).SetAsNumbers([]uint32{confedExtAS})
	p4SetAV6.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(confedLocalPref)
	p4SetAV6.Addresses().Add().SetAddress(advertisedRoutesv6Net).SetPrefix(advertisedRoutesv6Prefix).SetCount(routeCount)

	// Prefix Set B (iBGP vs cBGP): Port 1 advertises empty AS_PATH + MED 100; Port 4 advertises pure AS_CONFED_SEQ (65504).
	p1SetBV4 := iDut1Bgp4Peer.V4Routes().Add().SetName(ateSrc.Name + ".SetB.BGP4")
	p1SetBV4.SetNextHopIpv4Address(iDut1Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	p1SetBV4.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.DO_NOT_INCLUDE_LOCAL_AS)
	p1SetBV4.Advanced().SetIncludeMultiExitDiscriminator(true).SetMultiExitDiscriminator(incomingMED100)
	p1SetBV4.Addresses().Add().SetAddress(advertisedSetBv4Net).SetPrefix(advertisedRoutesv4Prefix).SetCount(routeCount)

	p1SetBV6 := iDut1Bgp6Peer.V6Routes().Add().SetName(ateSrc.Name + ".SetB.BGP6")
	p1SetBV6.SetNextHopIpv6Address(iDut1Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	p1SetBV6.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.DO_NOT_INCLUDE_LOCAL_AS)
	p1SetBV6.Advanced().SetIncludeMultiExitDiscriminator(true).SetMultiExitDiscriminator(incomingMED100)
	p1SetBV6.Addresses().Add().SetAddress(advertisedSetBv6Net).SetPrefix(advertisedRoutesv6Prefix).SetCount(routeCount)

	p4SetBV4 := iDut4Bgp4Peer.V4Routes().Add().SetName(ateDst3.Name + ".SetB.BGP4")
	p4SetBV4.SetNextHopIpv4Address(iDut4Ipv4.Address()).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL)
	p4SetBV4.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_CONFED_SEQ)
	p4SetBV4.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(confedLocalPref)
	p4SetBV4.Addresses().Add().SetAddress(advertisedSetBv4Net).SetPrefix(advertisedRoutesv4Prefix).SetCount(routeCount)

	p4SetBV6 := iDut4Bgp6Peer.V6Routes().Add().SetName(ateDst3.Name + ".SetB.BGP6")
	p4SetBV6.SetNextHopIpv6Address(iDut4Ipv6.Address()).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL)
	p4SetBV6.AsPath().SetAsSetMode(gosnappi.BgpAsPathAsSetMode.INCLUDE_AS_CONFED_SEQ)
	p4SetBV6.Advanced().SetIncludeLocalPreference(true).SetLocalPreference(confedLocalPref)
	p4SetBV6.Addresses().Add().SetAddress(advertisedSetBv6Net).SetPrefix(advertisedRoutesv6Prefix).SetCount(routeCount)

	// Traffic flows for Prefix Set A (Port 1 -> Port 2 / Port 4) and Prefix Set B (Port 2 -> Port 4 / Port 1).
	addV4Flow(config, flow1, iDut1Eth.Mac(), iDut1Ipv4.Address(), iDut1Ipv4.Name(), p2SetAV4.Name(), advertisedRoutesv4Net)
	addV4Flow(config, flow1To4, iDut1Eth.Mac(), iDut1Ipv4.Address(), iDut1Ipv4.Name(), p4SetAV4.Name(), advertisedRoutesv4Net)
	addV6Flow(config, flow1V6, iDut1Eth.Mac(), iDut1Ipv6.Address(), iDut1Ipv6.Name(), p2SetAV6.Name(), advertisedRoutesv6Net)
	addV6Flow(config, flow1To4V6, iDut1Eth.Mac(), iDut1Ipv6.Address(), iDut1Ipv6.Name(), p4SetAV6.Name(), advertisedRoutesv6Net)

	addV4Flow(config, flow2To4, iDut2Eth.Mac(), iDut2Ipv4.Address(), iDut2Ipv4.Name(), p4SetBV4.Name(), advertisedSetBv4Net)
	addV4Flow(config, flow2To1, iDut2Eth.Mac(), iDut2Ipv4.Address(), iDut2Ipv4.Name(), p1SetBV4.Name(), advertisedSetBv4Net)
	addV6Flow(config, flow2To4V6, iDut2Eth.Mac(), iDut2Ipv6.Address(), iDut2Ipv6.Name(), p4SetBV6.Name(), advertisedSetBv6Net)
	addV6Flow(config, flow2To1V6, iDut2Eth.Mac(), iDut2Ipv6.Address(), iDut2Ipv6.Name(), p1SetBV6.Name(), advertisedSetBv6Net)

	t.Logf("Pushing confederation config to OTG and starting protocols...")
	otg.PushConfig(t, config)
	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, config, "IPv4")
	otgutils.WaitForARP(t, otg, config, "IPv6")
	return config
}

func addV4Flow(config gosnappi.Config, name, srcMAC, srcIP, txName, rxName, dstStart string) {
	fl := config.Flows().Add().SetName(name)
	fl.Metrics().SetEnable(true)
	fl.TxRx().Device().SetTxNames([]string{txName}).SetRxNames([]string{rxName})
	fl.Size().SetFixed(512)
	fl.Rate().SetPps(100)
	fl.Duration().Continuous()
	fl.Packet().Add().Ethernet().Src().SetValue(srcMAC)
	v4 := fl.Packet().Add().Ipv4()
	v4.Src().SetValue(srcIP)
	v4.Dst().Increment().SetStart(dstStart).SetCount(routeCount)
}

func addV6Flow(config gosnappi.Config, name, srcMAC, srcIP, txName, rxName, dstStart string) {
	fl := config.Flows().Add().SetName(name)
	fl.Metrics().SetEnable(true)
	fl.TxRx().Device().SetTxNames([]string{txName}).SetRxNames([]string{rxName})
	fl.Size().SetFixed(512)
	fl.Rate().SetPps(100)
	fl.Duration().Continuous()
	fl.Packet().Add().Ethernet().Src().SetValue(srcMAC)
	v6 := fl.Packet().Add().Ipv6()
	v6.Src().SetValue(srcIP)
	v6.Dst().Increment().SetStart(dstStart).SetCount(routeCount)
}

// verifyTraffic confirms that a traffic flow has the expected loss (0% or 100%, +-2%).
func verifyTraffic(t *testing.T, ate *ondatra.ATEDevice, flowName string, wantLoss bool) {
	t.Helper()
	otg := ate.OTG()
	t.Logf("Verifying flow metrics for flow %s", flowName)
	if wantLoss {
		otgutils.ExpectedTrafficLoss(t, otg, flowName, float64(100-tolerancePct), 100)
		return
	}
	otgutils.ExpectedTrafficLoss(t, otg, flowName, 0, float64(tolerancePct)+0.99)
}

func sendAndVerifyTraffic(t *testing.T, ate *ondatra.ATEDevice, c gosnappi.Config, port2Wins bool) {
	t.Helper()
	otg := ate.OTG()
	t.Logf("Starting traffic")
	otg.StartTraffic(t)
	time.Sleep(trafficDuration)
	t.Logf("Stopping traffic")
	otg.StopTraffic(t)

	if c != nil {
		defer otgutils.LogFlowMetrics(t, otg, c)
	}
	verifyTraffic(t, ate, flow1, !port2Wins)
	verifyTraffic(t, ate, flow1V6, !port2Wins)
	verifyTraffic(t, ate, flow2, port2Wins)
	verifyTraffic(t, ate, flow2V6, port2Wins)
}

func sendAndVerifyFlowPair(t *testing.T, ate *ondatra.ATEDevice, c gosnappi.Config, winV4, winV6, loseV4, loseV6 string) {
	t.Helper()
	otg := ate.OTG()
	t.Logf("Starting traffic for flows %s/%s (expected 0%% loss) vs %s/%s (expected 100%% loss)", winV4, winV6, loseV4, loseV6)
	otg.StartTraffic(t)
	time.Sleep(trafficDuration)
	otg.StopTraffic(t)

	if c != nil {
		defer otgutils.LogFlowMetrics(t, otg, c)
	}
	verifyTraffic(t, ate, winV4, false)
	verifyTraffic(t, ate, winV6, false)
	verifyTraffic(t, ate, loseV4, true)
	verifyTraffic(t, ate, loseV6, true)
}

// setImportPolicies attaches the specified import routing policies to peer groups 2 and 3.
func setImportPolicies(t *testing.T, dut *ondatra.DUTDevice, pg2Policy, pg3Policy string) {
	t.Helper()
	bgpPath := bgpProtocolPath(dut).Bgp()
	pg2Path := bgpPath.PeerGroup(peerGrpName2)
	pg3Path := bgpPath.PeerGroup(peerGrpName3)

	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		gnmi.Replace(t, dut, pg2Path.ApplyPolicy().ImportPolicy().Config(), []string{pg2Policy})
		gnmi.Replace(t, dut, pg3Path.ApplyPolicy().ImportPolicy().Config(), []string{pg3Policy})
		return
	}
	for _, afi := range []oc.E_BgpTypes_AFI_SAFI_TYPE{
		oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
		oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
	} {
		gnmi.Replace(t, dut, pg2Path.AfiSafi(afi).ApplyPolicy().ImportPolicy().Config(), []string{pg2Policy})
		gnmi.Replace(t, dut, pg3Path.AfiSafi(afi).ApplyPolicy().ImportPolicy().Config(), []string{pg3Policy})
	}
}

// signedSetMED returns the signed set-med value, for example "+50" or "-20", that expresses an ADD or
// SUBTRACT policy on DUTs without set-med-action support. It returns "" for every other policy.
func signedSetMED(dut *ondatra.DUTDevice, spec medPolicySpec) string {
	if !deviations.BGPSetMedActionUnsupported(dut) {
		return ""
	}
	switch spec.action {
	case oc.BgpPolicy_BgpSetMedAction_ADD:
		return fmt.Sprintf("+%d", spec.med)
	case oc.BgpPolicy_BgpSetMedAction_SUBTRACT:
		return fmt.Sprintf("-%d", spec.med)
	}
	return ""
}

// signedMEDPolicyJSON is a policy definition whose only statement applies a signed set-med value. Its
// arguments are the policy name, the statement name and the value.
const signedMEDPolicyJSON = `{
  "openconfig-routing-policy:name": %[1]q,
  "openconfig-routing-policy:config": {"name": %[1]q},
  "openconfig-routing-policy:statements": {
    "statement": [{
      "name": %[2]q,
      "config": {"name": %[2]q},
      "actions": {
        "config": {"policy-result": "ACCEPT_ROUTE"},
        "openconfig-bgp-policy:bgp-actions": {"config": {"set-med": %[3]q}}
      }
    }]
  }
}`

// configSignedMEDPolicies configures the signed set-med policies with a raw gNMI Set, because the
// generated set-med type cannot hold a string.
func configSignedMEDPolicies(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	req := &gpb.SetRequest{}
	for _, spec := range medPolicySpecs {
		value := signedSetMED(dut, spec)
		if value == "" {
			continue
		}
		req.Replace = append(req.Replace, &gpb.Update{
			Path: &gpb.Path{
				Origin: "openconfig",
				Elem: []*gpb.PathElem{
					{Name: "routing-policy"},
					{Name: "policy-definitions"},
					{Name: "policy-definition", Key: map[string]string{"name": spec.name}},
				},
			},
			Val: &gpb.TypedValue{Value: &gpb.TypedValue_JsonIetfVal{
				JsonIetfVal: fmt.Appendf(nil, signedMEDPolicyJSON, spec.name, aclStatement20, value),
			}},
		})
	}
	if len(req.Replace) == 0 {
		return
	}
	if _, err := dut.RawAPIs().GNMI(t).Set(t.Context(), req); err != nil {
		t.Fatalf("Set of signed MED policies failed: %v", err)
	}
}

// configPolicy configures all routing policies required by RT-1.12.1 through RT-1.12.6 on the DUT.
func configPolicy(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	rp := (&oc.Root{}).GetOrCreateRoutingPolicy()
	bPolicy := &gnmi.SetBatch{}
	for _, spec := range medPolicySpecs {
		if signedSetMED(dut, spec) != "" {
			continue
		}
		pdef := rp.GetOrCreatePolicyDefinition(spec.name)
		stmtName := allowStatementID
		if spec.hasMED {
			stmtName = aclStatement20
		}
		st, err := pdef.AppendNewStatement(stmtName)
		if err != nil {
			t.Fatalf("AppendNewStatement(%q) for policy %q failed: %v", stmtName, spec.name, err)
		}
		actions := st.GetOrCreateActions()
		actions.PolicyResult = oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE
		if spec.hasMED {
			bgpActions := actions.GetOrCreateBgpActions()
			bgpActions.SetMed = oc.UnionUint32(spec.med)
			if !deviations.BGPSetMedActionUnsupported(dut) {
				bgpActions.SetMedAction = spec.action
			}
			if deviations.BGPSetMedRequiresEqualOspfSetMetric(dut) {
				actions.GetOrCreateOspfActions().GetOrCreateSetMetric().SetMetric(uint16(spec.med))
			}
		}
		gnmi.BatchReplace(bPolicy, gnmi.OC().RoutingPolicy().PolicyDefinition(spec.name).Config(), pdef)
	}

	bPolicy.Set(t, dut)
	configSignedMEDPolicies(t, dut)
}

// setMEDState returns the set-med state value as text, or "" if v does not carry one. Some devices
// encode the numeric value as a JSON string. The generated type rejects that, so ygnmi reports the
// raw value as a type error instead.
func setMEDState(v *ygnmi.Value[*oc.RoutingPolicy_PolicyDefinition]) string {
	if pd, ok := v.Val(); ok {
		if med := pd.GetStatement(aclStatement20).GetActions().GetBgpActions().GetSetMed(); med != nil {
			return fmt.Sprint(med)
		}
	}
	if v.ComplianceErrors == nil {
		return ""
	}
	for _, e := range v.ComplianceErrors.TypeErrors {
		elems := e.Path.GetElem()
		if len(elems) == 0 || elems[len(elems)-1].GetName() != "set-med" {
			continue
		}
		if s := e.Value.GetStringVal(); s != "" {
			return s
		}
		return strings.Trim(string(e.Value.GetJsonIetfVal()), `"`)
	}
	return ""
}

// verifyPolicyTelemetry validates set-med and set-med-action state leaves on configured MED policies.
func verifyPolicyTelemetry(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	rpPath := gnmi.OC().RoutingPolicy()
	for _, spec := range medPolicySpecs {
		// The generated set-med type cannot represent signed values. verifySetMed checks their effect.
		if !spec.hasMED || signedSetMED(dut, spec) != "" {
			continue
		}
		checkAction := !deviations.BGPSetMedActionUnsupported(dut)
		// Type errors are only reported with the update that caused them, so keep the last value seen.
		var gotMED string
		var gotAction oc.E_BgpPolicy_BgpSetMedAction
		_, ok := gnmi.Watch(t, dut, rpPath.PolicyDefinition(spec.name).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.RoutingPolicy_PolicyDefinition]) bool {
			if med := setMEDState(v); med != "" {
				gotMED = med
			}
			if pd, present := v.Val(); present {
				gotAction = pd.GetStatement(aclStatement20).GetActions().GetBgpActions().GetSetMedAction()
			}
			return gotMED == fmt.Sprint(spec.med) && (!checkAction || gotAction == spec.action)
		}).Await(t)
		if !ok {
			t.Errorf("Policy(%q) bgp-actions state = (set-med=%q, set-med-action=%v), want (%d, %v), set-med-action checked: %v", spec.name, gotMED, gotAction, spec.med, spec.action, checkAction)
		}
	}
}

// verifySetMed validates MED on all 254 IPv4 and 254 IPv6 Prefix Set A routes received at OTG Port 1.
func verifySetMed(t *testing.T, otg *otg.OTG, wantMED uint32) {
	t.Helper()
	const (
		setAV4Prefix = "203.0.113."
		setAV6Prefix = "2001:db8:203:113:"
	)

	v4Query := gnmi.OTG().BgpPeer(ateSrc.Name + ".BGP4.peer").UnicastIpv4PrefixAny().State()
	seenV4 := make(map[string]bool, routeCount)
	_, ok := gnmi.WatchAll(t, otg, v4Query, 2*time.Minute, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv4Prefix]) bool {
		prefix, present := v.Val()
		if !present || !strings.HasPrefix(prefix.GetAddress(), setAV4Prefix) {
			return false
		}
		if prefix.MultiExitDiscriminator != nil && prefix.GetMultiExitDiscriminator() == wantMED {
			seenV4[prefix.GetAddress()] = true
		} else {
			delete(seenV4, prefix.GetAddress())
		}
		return len(seenV4) == routeCount
	}).Await(t)
	if !ok {
		snaps := gnmi.LookupAll(t, otg, v4Query)
		matched, total := 0, 0
		var mismatches []string
		for _, snap := range snaps {
			prefix, present := snap.Val()
			if !present || !strings.HasPrefix(prefix.GetAddress(), setAV4Prefix) {
				continue
			}
			total++
			if prefix.MultiExitDiscriminator != nil && prefix.GetMultiExitDiscriminator() == wantMED {
				matched++
			} else if len(mismatches) < 5 {
				got := "<nil>"
				if prefix.MultiExitDiscriminator != nil {
					got = fmt.Sprintf("%d", prefix.GetMultiExitDiscriminator())
				}
				mismatches = append(mismatches, fmt.Sprintf("%s=%s", prefix.GetAddress(), got))
			}
		}
		t.Errorf("verifySetMed(IPv4, %d) = %d/%d matched (sample mismatches=%v), want %d", wantMED, matched, total, mismatches, routeCount)
	} else {
		t.Logf("Verified %d IPv4 prefixes received on OTG Port 1 with MED %d", routeCount, wantMED)
	}

	v6Query := gnmi.OTG().BgpPeer(ateSrc.Name + ".BGP6.peer").UnicastIpv6PrefixAny().State()
	seenV6 := make(map[string]bool, routeCount)
	_, ok = gnmi.WatchAll(t, otg, v6Query, 2*time.Minute, func(v *ygnmi.Value[*otgtelemetry.BgpPeer_UnicastIpv6Prefix]) bool {
		prefix, present := v.Val()
		if !present || !strings.HasPrefix(prefix.GetAddress(), setAV6Prefix) {
			return false
		}
		if prefix.MultiExitDiscriminator != nil && prefix.GetMultiExitDiscriminator() == wantMED {
			seenV6[prefix.GetAddress()] = true
		} else {
			delete(seenV6, prefix.GetAddress())
		}
		return len(seenV6) == routeCount
	}).Await(t)
	if !ok {
		snaps := gnmi.LookupAll(t, otg, v6Query)
		matched, total := 0, 0
		var mismatches []string
		for _, snap := range snaps {
			prefix, present := snap.Val()
			if !present || !strings.HasPrefix(prefix.GetAddress(), setAV6Prefix) {
				continue
			}
			total++
			if prefix.MultiExitDiscriminator != nil && prefix.GetMultiExitDiscriminator() == wantMED {
				matched++
			} else if len(mismatches) < 5 {
				got := "<nil>"
				if prefix.MultiExitDiscriminator != nil {
					got = fmt.Sprintf("%d", prefix.GetMultiExitDiscriminator())
				}
				mismatches = append(mismatches, fmt.Sprintf("%s=%s", prefix.GetAddress(), got))
			}
		}
		t.Errorf("verifySetMed(IPv6, %d) = %d/%d matched (sample mismatches=%v), want %d", wantMED, matched, total, mismatches, routeCount)
	} else {
		t.Logf("Verified %d IPv6 prefixes received on OTG Port 1 with MED %d", routeCount, wantMED)
	}
}

// verifyConfedPort4Routes checks that the DUT received Port 1 Set B and Port 4 cBGP routes
// (and optionally installed all Port 4 routes when always-compare-med is enabled).
func verifyConfedPort4Routes(t *testing.T, dut *ondatra.DUTDevice, wantInstalled uint32) {
	t.Helper()
	const wantPort4Received = uint32(2 * routeCount)
	bgpPath := bgpProtocolPath(dut).Bgp()
	var watches []pendingWatch[uint32]
	for _, af := range []struct {
		name    string
		p1IP    string
		p4IP    string
		afiSafi oc.E_BgpTypes_AFI_SAFI_TYPE
	}{
		{name: "IPv4", p1IP: ateSrc.IPv4, p4IP: ateDst3.IPv4, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
		{name: "IPv6", p1IP: ateSrc.IPv6, p4IP: ateDst3.IPv6, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
	} {
		p1Prefixes := bgpPath.Neighbor(af.p1IP).AfiSafi(af.afiSafi).Prefixes()
		watches = append(watches, watchCount(t, dut, p1Prefixes.Received().State(), routeCount,
			fmt.Sprintf("%s iBGP Neighbor(%q) received prefixes", af.name, af.p1IP)))
		p4Prefixes := bgpPath.Neighbor(af.p4IP).AfiSafi(af.afiSafi).Prefixes()
		watches = append(watches, watchCount(t, dut, p4Prefixes.Received().State(), wantPort4Received,
			fmt.Sprintf("%s cBGP Neighbor(%q) received prefixes", af.name, af.p4IP)))
		if wantInstalled > 0 {
			watches = append(watches, watchCount(t, dut, p4Prefixes.Installed().State(), wantInstalled,
				fmt.Sprintf("%s cBGP Neighbor(%q) installed prefixes", af.name, af.p4IP)))
		}
	}
	awaitAll(t, watches)
}

func verifyAlwaysCompareMEDState(t *testing.T, dut *ondatra.DUTDevice, want bool) {
	t.Helper()
	statePath := bgpProtocolPath(dut).Bgp().Global().RouteSelectionOptions().AlwaysCompareMed().State()
	// Devices with MissingValueForDefaults omit the leaf when it equals its default (false).
	absentMeansFalse := !want && deviations.MissingValueForDefaults(dut)
	if absentMeansFalse {
		if got, present := gnmi.Lookup(t, dut, statePath).Val(); !present || got == want {
			return
		}
	}
	val, ok := gnmi.Watch(t, dut, statePath, time.Minute, func(v *ygnmi.Value[bool]) bool {
		got, present := v.Val()
		return (!present && absentMeansFalse) || (present && got == want)
	}).Await(t)
	if !ok {
		got, present := valOrZero(val)
		t.Errorf("AlwaysCompareMed().State() = (val=%v, present=%v), want %v", got, present, want)
	}
}

// verifyBGPCapabilities verifies ROUTE_REFRESH and MPBGP capabilities on all 6 DUT neighbors.
func verifyBGPCapabilities(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("Verifying BGP capabilities.")
	batch := gnmi.OCBatch()
	bgpPath := bgpProtocolPath(dut).Bgp()
	for _, nbr := range allNeighborIPs() {
		batch.AddPaths(bgpPath.Neighbor(nbr).SupportedCapabilities())
	}
	results := gnmi.Get(t, dut, batch.State())
	bgp := results.GetNetworkInstance(deviations.DefaultNetworkInstance(dut)).
		GetProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, defaultBGPInstanceName).
		GetBgp()
	for _, nbr := range allNeighborIPs() {
		var gotCaps []oc.E_BgpTypes_BGP_CAPABILITY
		if n := bgp.GetNeighbor(nbr); n != nil {
			gotCaps = n.SupportedCapabilities
		}
		capabilities := map[oc.E_BgpTypes_BGP_CAPABILITY]bool{
			oc.BgpTypes_BGP_CAPABILITY_ROUTE_REFRESH: false,
			oc.BgpTypes_BGP_CAPABILITY_MPBGP:         false,
		}
		for _, cap := range gotCaps {
			if _, tracked := capabilities[cap]; tracked {
				capabilities[cap] = true
			}
		}
		for cap, present := range capabilities {
			if !present {
				t.Errorf("BGP Neighbor(%q).SupportedCapabilities = %v, want %v present", nbr, gotCaps, cap)
			}
		}
	}
}

// verifyPrefixesTelemetry confirms that the DUT reports expected installed and sent IPv4/IPv6 prefixes for Port 1.
func verifyPrefixesTelemetry(t *testing.T, dut *ondatra.DUTDevice, wantInstalled, wantSent uint32) {
	t.Helper()
	bgpPath := bgpProtocolPath(dut).Bgp()
	var watches []pendingWatch[uint32]
	for _, af := range []struct {
		name    string
		nbrIP   string
		afiSafi oc.E_BgpTypes_AFI_SAFI_TYPE
	}{
		{name: "IPv4", nbrIP: ateSrc.IPv4, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
		{name: "IPv6", nbrIP: ateSrc.IPv6, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
	} {
		prefixes := bgpPath.Neighbor(af.nbrIP).AfiSafi(af.afiSafi).Prefixes()
		watches = append(watches,
			watchCount(t, dut, prefixes.Installed().State(), wantInstalled,
				fmt.Sprintf("%s Neighbor(%q) installed prefixes", af.name, af.nbrIP)),
			watchCount(t, dut, prefixes.Sent().State(), wantSent,
				fmt.Sprintf("%s Neighbor(%q) sent prefixes", af.name, af.nbrIP)))
	}
	awaitAll(t, watches)
}

// refreshEBGPSessions bounces eBGP neighbors and brings Port 2 up before Port 3 for deterministic tie-breaking.
func refreshEBGPSessions(t *testing.T, dut *ondatra.DUTDevice, otg *otg.OTG, otgConfig gosnappi.Config) {
	t.Helper()
	bgpPath := bgpProtocolPath(dut).Bgp()
	ebgpNbrs := ebgpNeighborIPs()

	neighborsRestored := false
	t.Cleanup(func() {
		if !neighborsRestored {
			b := &gnmi.SetBatch{}
			for _, nbrIP := range ebgpNbrs {
				gnmi.BatchReplace(b, bgpPath.Neighbor(nbrIP).Enabled().Config(), true)
			}
			b.Set(t, dut)
		}
	})

	bDisable := &gnmi.SetBatch{}
	for _, nbrIP := range ebgpNbrs {
		t.Logf("Disabling eBGP neighbor %s", nbrIP)
		gnmi.BatchUpdate(bDisable, bgpPath.Neighbor(nbrIP).Enabled().Config(), false)
	}
	bDisable.Set(t, dut)

	var downWatches []pendingWatch[oc.E_Bgp_Neighbor_SessionState]
	for _, nbrIP := range ebgpNbrs {
		nbrPath := bgpPath.Neighbor(nbrIP)
		w := gnmi.Watch(t, dut, nbrPath.SessionState().State(), 60*time.Second, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return !present || state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		})
		downWatches = append(downWatches, pendingWatch[oc.E_Bgp_Neighbor_SessionState]{watcher: w, onFail: func(status *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) {
			gotState, present := valOrZero(status)
			if !present {
				gotState, present = gnmi.Lookup(t, dut, nbrPath.SessionState().State()).Val()
			}
			if present && gotState == oc.Bgp_Neighbor_SessionState_ESTABLISHED {
				if st, stPresent := gnmi.Lookup(t, dut, nbrPath.State()).Val(); stPresent {
					fptest.LogQuery(t, "BGP reported state", nbrPath.State(), st)
				}
				t.Fatalf("BGP Neighbor(%q).SessionState = %v, want non-ESTABLISHED within timeout", nbrIP, gotState)
			}
		}})
	}
	awaitAll(t, downWatches)

	// Bring Port 2 (ateDst1) up first so its routes are both oldest and lowest neighbor IP.
	port2Nbrs := []string{ateDst1.IPv4, ateDst1.IPv6}
	bPort2 := &gnmi.SetBatch{}
	for _, nbrIP := range port2Nbrs {
		t.Logf("Re-enabling Port 2 eBGP neighbor %s", nbrIP)
		gnmi.BatchReplace(bPort2, bgpPath.Neighbor(nbrIP).Enabled().Config(), true)
	}
	bPort2.Set(t, dut)
	var port2Watches []pendingWatch[oc.E_Bgp_Neighbor_SessionState]
	for _, nbrIP := range port2Nbrs {
		w := gnmi.Watch(t, dut, bgpPath.Neighbor(nbrIP).SessionState().State(), time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return present && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		})
		port2Watches = append(port2Watches, pendingWatch[oc.E_Bgp_Neighbor_SessionState]{watcher: w, onFail: func(status *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) {
			gotState, _ := valOrZero(status)
			t.Fatalf("Port 2 BGP Neighbor(%q).SessionState = %v, want %v", nbrIP, gotState, oc.Bgp_Neighbor_SessionState_ESTABLISHED)
		}})
	}
	awaitAll(t, port2Watches)

	bPort3 := &gnmi.SetBatch{}
	for _, nbrIP := range []string{ateDst2.IPv4, ateDst2.IPv6} {
		t.Logf("Re-enabling Port 3 eBGP neighbor %s", nbrIP)
		gnmi.BatchReplace(bPort3, bgpPath.Neighbor(nbrIP).Enabled().Config(), true)
	}
	bPort3.Set(t, dut)
	neighborsRestored = true

	verifyBgpTelemetry(t, dut)
	verifyOTGBGPTelemetry(t, otg, otgConfig, "ESTABLISHED")
}

// TestAlwaysCompareMED validates global always-compare-med and BGP routing-policy MED operations.
func TestAlwaysCompareMED(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otg := ate.OTG()
	otg.PushConfig(t, gosnappi.NewConfig())

	t.Run("Configure_DEFAULT_network_instance", func(t *testing.T) {
		fptest.ConfigureDefaultNetworkInstance(t, dut)
	})

	t.Run("Configure_DUT_interfaces", func(t *testing.T) {
		configureDUT(t, dut)
	})

	dutConfPath := bgpProtocolPath(dut)
	t.Run("Configure_BGP_and_Policies", func(t *testing.T) {
		gnmi.Delete(t, dut, dutConfPath.Config())
		configPolicy(t, dut)
		verifyPolicyTelemetry(t, dut)
		dutConf := bgpCreateNbr(dutAS, dut)
		gnmi.Replace(t, dut, dutConfPath.Config(), dutConf)
		fptest.LogQuery(t, "DUT BGP Config", dutConfPath.Config(), gnmi.Get(t, dut, dutConfPath.Config()))
	})

	t.Cleanup(func() {
		gnmi.Delete(t, dut, dutConfPath.Config())
		bPolicy := &gnmi.SetBatch{}
		hasPolicyDeletes := false
		for _, spec := range medPolicySpecs {
			pPath := gnmi.OC().RoutingPolicy().PolicyDefinition(spec.name).Config()
			if gnmi.Lookup(t, dut, pPath).IsPresent() {
				gnmi.BatchDelete(bPolicy, pPath)
				hasPolicyDeletes = true
			}
		}
		if hasPolicyDeletes {
			bPolicy.Set(t, dut)
		}
		port4Name := dut.Port(t, "port4").Name()
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			niIntf := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Interface(port4Name + ".0").Config()
			if gnmi.Lookup(t, dut, niIntf).IsPresent() {
				gnmi.Delete(t, dut, niIntf)
			}
		}
		subIntf := gnmi.OC().Interface(port4Name).Subinterface(0).Config()
		if gnmi.Lookup(t, dut, subIntf).IsPresent() {
			gnmi.Delete(t, dut, subIntf)
		}
	})

	var otgConfig gosnappi.Config
	t.Run("Configure_OTG_Default_MED", func(t *testing.T) {
		otgConfig = configureOTG(t, otg, false, bgpMED0)
	})

	t.Run("Verify_Ports_and_BGP_Baseline", func(t *testing.T) {
		verifyPortsUp(t, dut, "port1", "port2", "port3")
		verifyBgpTelemetry(t, dut)
		verifyOTGBGPTelemetry(t, otg, otgConfig, "ESTABLISHED")
		verifyBGPCapabilities(t, dut)
	})

	t.Run("RT-1.12.1_Global_AlwaysCompareMED_SET", func(t *testing.T) {
		gnmi.Replace(t, dut, dutConfPath.Bgp().Global().RouteSelectionOptions().AlwaysCompareMed().Config(), true)
		setImportPolicies(t, dut, setMEDPolicy100, setMEDPolicy50)
		verifyAlwaysCompareMEDState(t, dut, true)
		verifyPrefixesTelemetry(t, dut, 0, routeCount)
		verifySetMed(t, otg, bgpMED50)
		sendAndVerifyTraffic(t, ate, otgConfig, false)
	})

	t.Run("RT-1.12.2_Global_AlwaysCompareMED_Disabled_vs_Enabled", func(t *testing.T) {
		gnmi.Replace(t, dut, dutConfPath.Bgp().Global().RouteSelectionOptions().AlwaysCompareMed().Config(), false)
		refreshEBGPSessions(t, dut, otg, otgConfig)
		verifyAlwaysCompareMEDState(t, dut, false)
		verifySetMed(t, otg, bgpMED100)
		sendAndVerifyTraffic(t, ate, otgConfig, true)

		gnmi.Replace(t, dut, dutConfPath.Bgp().Global().RouteSelectionOptions().AlwaysCompareMed().Config(), true)
		verifyAlwaysCompareMEDState(t, dut, true)
		verifySetMed(t, otg, bgpMED50)
		sendAndVerifyTraffic(t, ate, otgConfig, false)
	})

	t.Run("RT-1.12.3_MED_ADD", func(t *testing.T) {
		otg.StopProtocols(t)
		otgConfig = configureOTG(t, otg, true, incomingMED100)
		verifyBgpTelemetry(t, dut)
		verifyOTGBGPTelemetry(t, otg, otgConfig, "ESTABLISHED")

		setImportPolicies(t, dut, addMEDPolicy50, addMEDPolicy20)
		refreshEBGPSessions(t, dut, otg, otgConfig)
		verifySetMed(t, otg, bgpMED120)
		sendAndVerifyTraffic(t, ate, otgConfig, false)
	})

	t.Run("RT-1.12.4_MED_SUBTRACT_and_Underflow", func(t *testing.T) {
		setImportPolicies(t, dut, subMEDPolicy20, subMEDPolicy60)
		refreshEBGPSessions(t, dut, otg, otgConfig)
		verifySetMed(t, otg, bgpMED40)
		sendAndVerifyTraffic(t, ate, otgConfig, false)

		setImportPolicies(t, dut, subMEDPolicy20, subMEDPolicy150)
		refreshEBGPSessions(t, dut, otg, otgConfig)
		verifySetMed(t, otg, bgpMED0)
		sendAndVerifyTraffic(t, ate, otgConfig, false)
	})

	t.Run("RT-1.12.5_MED_Policy_Removal", func(t *testing.T) {
		setImportPolicies(t, dut, rplAllowPolicy, rplAllowPolicy)
		refreshEBGPSessions(t, dut, otg, otgConfig)
		verifyPrefixesTelemetry(t, dut, 0, routeCount)
		verifySetMed(t, otg, incomingMED100)
		sendAndVerifyTraffic(t, ate, otgConfig, true)
	})

	t.Run("RT-1.12.6_BGP_Confederation_AlwaysCompareMED", func(t *testing.T) {
		if deviations.BGPConfederationOCUnsupported(dut) {
			t.Skip("Skipping RT-1.12.6: DUT does not support BGP confederation via OpenConfig (bgp_confederation_oc_unsupported)")
		}
		otg.StopProtocols(t)
		gnmi.Delete(t, dut, dutConfPath.Config())
		dutConf := bgpCreateConfedNbr(dutAS, dut, false)
		gnmi.Replace(t, dut, dutConfPath.Config(), dutConf)
		fptest.LogQuery(t, "DUT Confederation BGP Config", dutConfPath.Config(), gnmi.Get(t, dut, dutConfPath.Config()))

		confedOTGConfig := configureConfedOTG(t, otg)
		verifyPortsUp(t, dut, "port1", "port2", "port4")
		verifyConfederationState(t, dut)
		verifyBgpTelemetryForNeighbors(t, dut, confedNeighborIPs())
		verifyOTGBGPTelemetry(t, otg, confedOTGConfig, "ESTABLISHED")
		verifyConfedPort4Routes(t, dut, 0)

		t.Run("AlwaysCompareMED_Disabled_eBGP_vs_cBGP", func(t *testing.T) {
			verifyAlwaysCompareMEDState(t, dut, false)
			verifySetMed(t, otg, bgpMED100)
			sendAndVerifyFlowPair(t, ate, confedOTGConfig, flow1, flow1V6, flow1To4, flow1To4V6)
		})

		t.Run("AlwaysCompareMED_Enabled_eBGP_and_iBGP_vs_cBGP", func(t *testing.T) {
			gnmi.Replace(t, dut, dutConfPath.Bgp().Global().RouteSelectionOptions().AlwaysCompareMed().Config(), true)
			verifyAlwaysCompareMEDState(t, dut, true)
			verifyConfedPort4Routes(t, dut, 2*routeCount)
			verifySetMed(t, otg, bgpMED50)
			sendAndVerifyFlowPair(t, ate, confedOTGConfig, flow1To4, flow1To4V6, flow1, flow1V6)
			sendAndVerifyFlowPair(t, ate, confedOTGConfig, flow2To4, flow2To4V6, flow2To1, flow2To1V6)
		})
	})
}
