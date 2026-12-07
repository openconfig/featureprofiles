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

// Package isis_l1_l2_att_bit_test implements RT-2.20: IS-IS Level-1/Level-2 ATT Bit
// Signaling and Default Route Installation.
package isis_l1_l2_att_bit_test

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/check"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	isisInstance        = "DEFAULT"
	area1               = "49.0001"
	area2               = "49.0002"
	dutSysID            = "1920.0000.2001"
	dutLSPID            = "1920.0000.2001.00-00"
	atePort1SysID       = "640000000001"
	atePort1SysIDDotted = "6400.0000.0001"
	atePort1LSPID       = "6400.0000.0001.00-00"
	atePort2SysID       = "640000000002"
	atePort2SysIDDotted = "6400.0000.0002"
	atePort1ISISName    = "atePort1IsisL1"
	atePort2ISISName    = "atePort2IsisL2"
	plen4               = 30
	plen6               = 126
	roleAL2V4Prefix     = "198.51.100.0"
	roleAL2V4Len        = 24
	roleAL2V6Prefix     = "2001:db8:100::"
	roleAL2V6Len        = 64
	roleBExtV4Dst       = "203.0.113.1"
	roleBExtV6Dst       = "2001:db8:203::1"
	ipv4DefaultPrefix   = "0.0.0.0/0"
	ipv6DefaultPrefix   = "::/0"
	isisLinkMetric      = 10
	flowPps             = 50
	flowFrameSize       = 128
	phase1MinPkts       = 1500
	phase2MinPkts       = 750
)

var (
	dutPort1Attrs = attrs.Attributes{
		Desc:    "DUT port 1 connected to ATE port 1",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8:1::1",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
	atePort1Attrs = attrs.Attributes{
		Name:    "atePort1",
		Desc:    "ATE port 1 connected to DUT port 1",
		MAC:     "02:11:01:00:00:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8:1::2",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
	dutPort2Attrs = attrs.Attributes{
		Desc:    "DUT port 2 connected to ATE port 2",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8:2::1",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
	atePort2Attrs = attrs.Attributes{
		Name:    "atePort2",
		Desc:    "ATE port 2 connected to DUT port 2",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8:2::2",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
)

func isisInterfaceName(dut *ondatra.DUTDevice, portName string) string {
	if deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut) {
		return portName + ".0"
	}
	return portName
}

func normalizeID(id string) string {
	s := strings.ToLower(id)
	s = strings.ReplaceAll(s, ".", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

func absDiff(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return b - a
}

func aftNextHopIPs(t *testing.T, dut *ondatra.DUTDevice, nhgID uint64) []string {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	nhgVal := gnmi.Lookup(t, dut, afts.NextHopGroup(nhgID).State())
	nhg, present := nhgVal.Val()
	if !present || nhg == nil {
		return nil
	}
	var ips []string
	for idx := range nhg.NextHop {
		nhVal := gnmi.Lookup(t, dut, afts.NextHop(idx).State())
		if nh, nhPresent := nhVal.Val(); nhPresent && nh != nil {
			ips = append(ips, nh.GetIpAddress())
		}
	}
	slices.Sort(ips)
	return ips
}

func equalToDefault[T any](query ygnmi.SingletonQuery[T], val T, missingValueForDefaults bool) check.Validator {
	if missingValueForDefaults {
		return check.EqualOrNil(query, val)
	}
	return check.Equal(query, val)
}

func configureDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("Test environment setup: Configuring DUT port 1 and DUT port 2 dual-stack interfaces")
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	for _, pair := range []struct {
		port  *ondatra.Port
		attrs *attrs.Attributes
	}{
		{port: p1, attrs: &dutPort1Attrs},
		{port: p2, attrs: &dutPort2Attrs},
	} {
		intf := pair.attrs.NewOCInterface(pair.port.Name(), dut)
		if deviations.FrBreakoutFix(dut) && pair.port.PMD() == ondatra.PMD100GBASEFR {
			intf.GetOrCreateEthernet().SetAutoNegotiate(false)
			intf.GetOrCreateEthernet().SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
			intf.GetOrCreateEthernet().SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
		}
		gnmi.Replace(t, dut, gnmi.OC().Interface(pair.port.Name()).Config(), intf)
	}

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, p1)
		fptest.SetPortSpeed(t, p2)
	}

	for _, p := range []*ondatra.Port{p1, p2} {
		gnmi.Await(t, dut, gnmi.OC().Interface(p.Name()).OperStatus().State(), time.Minute, oc.Interface_OperStatus_UP)
	}
}

func configureDUTISISInterface(dut *ondatra.DUTDevice, isis *oc.NetworkInstance_Protocol_Isis, portName string, l1Enabled, l2Enabled bool, setBothLevels bool) {
	isisIntfName := isisInterfaceName(dut, portName)
	isisIntf := isis.GetOrCreateInterface(isisIntfName)
	isisIntf.Enabled = ygot.Bool(true)
	isisIntf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
	if !deviations.InterfaceRefConfigUnsupported(dut) {
		isisIntf.GetOrCreateInterfaceRef().Interface = ygot.String(portName)
		isisIntf.GetOrCreateInterfaceRef().Subinterface = ygot.Uint32(0)
	}
	if !deviations.ISISInterfaceAfiUnsupported(dut) {
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	}
	isisIntf.GetOrCreateLevel(1).Enabled = ygot.Bool(l1Enabled)
	if setBothLevels {
		isisIntf.GetOrCreateLevel(2).Enabled = ygot.Bool(l2Enabled)
	}
}

func configureDUTISISRoleA(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("RT-2.20.1: Configuring DUT as IS-IS LEVEL_1_2 router (L1 on port 1, L2 on port 2, attached-bit omitted)")
	dni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(dni)
	prot := ni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
	prot.Enabled = ygot.Bool(true)

	isis := prot.GetOrCreateIsis()
	global := isis.GetOrCreateGlobal()
	if deviations.ISISInstanceEnabledRequired(dut) {
		global.Instance = ygot.String(isisInstance)
	}
	global.Net = []string{fmt.Sprintf("%s.%s.00", area1, dutSysID)}
	global.LevelCapability = oc.Isis_LevelType_LEVEL_1_2
	global.HelloPadding = oc.Isis_HelloPaddingType_DISABLE
	global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	afv6 := global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	afv6.Enabled = ygot.Bool(true)
	if deviations.ISISSingleTopologyRequired(dut) {
		afv6.GetOrCreateMultiTopology().SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
		afv6.GetOrCreateMultiTopology().SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
	}
	// Intentionally omit global/lsp-bit/attached-bit to validate default dynamic ATT-bit signaling.

	lvl1 := isis.GetOrCreateLevel(1)
	if deviations.ISISLevelEnabled(dut) {
		lvl1.Enabled = ygot.Bool(true)
	}
	lvl1.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC

	lvl2 := isis.GetOrCreateLevel(2)
	if deviations.ISISLevelEnabled(dut) {
		lvl2.Enabled = ygot.Bool(true)
	}
	lvl2.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC

	configureDUTISISInterface(dut, isis, p1.Name(), true, false, true)
	configureDUTISISInterface(dut, isis, p2.Name(), false, true, true)

	gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config(), prot)
}

func configureDUTISISRoleB(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("RT-2.20.3: Configuring DUT as IS-IS LEVEL_1-only router (L1 on port 1, IS-IS disabled on port 2, attached-bit omitted)")
	dni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")

	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(dni)
	prot := ni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
	prot.Enabled = ygot.Bool(true)

	isis := prot.GetOrCreateIsis()
	global := isis.GetOrCreateGlobal()
	if deviations.ISISInstanceEnabledRequired(dut) {
		global.Instance = ygot.String(isisInstance)
	}
	global.Net = []string{fmt.Sprintf("%s.%s.00", area1, dutSysID)}
	global.LevelCapability = oc.Isis_LevelType_LEVEL_1
	global.HelloPadding = oc.Isis_HelloPaddingType_DISABLE
	global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	afv6 := global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	afv6.Enabled = ygot.Bool(true)
	if deviations.ISISSingleTopologyRequired(dut) {
		afv6.GetOrCreateMultiTopology().SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
		afv6.GetOrCreateMultiTopology().SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
	}
	// Intentionally omit global/lsp-bit/attached-bit so default ignore-bit == false is verified.

	lvl1 := isis.GetOrCreateLevel(1)
	if deviations.ISISLevelEnabled(dut) {
		lvl1.Enabled = ygot.Bool(true)
	}
	lvl1.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC

	configureDUTISISInterface(dut, isis, p1.Name(), true, false, false)

	gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config(), prot)
}

func buildOTGRoleAConfig(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	p1 := ate.Port(t, "port1")
	p2 := ate.Port(t, "port2")

	dev1 := atePort1Attrs.AddToOTG(top, p1, &dutPort1Attrs)
	dev2 := atePort2Attrs.AddToOTG(top, p2, &dutPort2Attrs)

	// ATE port 1: Level-1 peer in same Area 49.0001 observing DUT's L1 00-00 LSP.
	isis1 := dev1.Isis().SetSystemId(atePort1SysID).SetName(atePort1ISISName)
	isis1.Basic().SetHostname(atePort1ISISName).SetEnableWideMetric(true).SetLearnedLspFilter(true)
	isis1.Advanced().
		SetAreaAddresses([]string{strings.ReplaceAll(area1, ".", "")}).
		SetEnableHelloPadding(false).
		SetEnableAttachedBit(false)
	isis1Intf := isis1.Interfaces().Add().
		SetEthName(dev1.Ethernets().Items()[0].Name()).
		SetName("atePort1IsisL1Intf").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_1).
		SetMetric(isisLinkMetric)
	isis1Intf.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(false).SetAutoAdjustSupportedProtocols(true)

	// ATE port 2: Level-2 peer in differing Area 49.0002 advertising inter-area prefixes.
	isis2 := dev2.Isis().SetSystemId(atePort2SysID).SetName(atePort2ISISName)
	isis2.Basic().SetHostname(atePort2ISISName).SetEnableWideMetric(true).SetLearnedLspFilter(true)
	isis2.Advanced().SetAreaAddresses([]string{strings.ReplaceAll(area2, ".", "")}).SetEnableHelloPadding(false)
	isis2Intf := isis2.Interfaces().Add().
		SetEthName(dev2.Ethernets().Items()[0].Name()).
		SetName("atePort2IsisL2Intf").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).
		SetMetric(isisLinkMetric)
	// Disable auto-adjust area so ATE port 2 strictly remains in differing Area 49.0002.
	isis2Intf.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(false).SetAutoAdjustSupportedProtocols(true)

	l2V4 := isis2.V4Routes().Add().SetName("roleAL2V4").SetLinkMetric(isisLinkMetric).SetOriginType(gosnappi.IsisV4RouteRangeOriginType.EXTERNAL)
	l2V4.Addresses().Add().SetAddress(roleAL2V4Prefix).SetPrefix(roleAL2V4Len)

	l2V6 := isis2.V6Routes().Add().SetName("roleAL2V6").SetLinkMetric(isisLinkMetric).SetOriginType(gosnappi.IsisV6RouteRangeOriginType.EXTERNAL)
	l2V6.Addresses().Add().SetAddress(roleAL2V6Prefix).SetPrefix(roleAL2V6Len)

	return top
}

func buildOTGRoleBConfig(t *testing.T, ate *ondatra.ATEDevice, enableAttachedBit bool) (gosnappi.Config, []string) {
	t.Helper()
	top := gosnappi.NewConfig()
	p1 := ate.Port(t, "port1")
	p2 := ate.Port(t, "port2")

	dev1 := atePort1Attrs.AddToOTG(top, p1, &dutPort1Attrs)
	dev2 := atePort2Attrs.AddToOTG(top, p2, &dutPort2Attrs)

	// ATE port 1: Level-1/Level-2 router in Area 49.0001 toggling ATT bit in its L1 00-00 LSP.
	// Per ISO 10589, only an L1/L2 router originates the ATT bit; because the DUT is LEVEL_1-only,
	// DUT port 1 and ATE port 1 form a Level-1 adjacency. No specific routes are advertised for external destinations.
	isis1 := dev1.Isis().SetSystemId(atePort1SysID).SetName(atePort1ISISName)
	isis1.Basic().SetHostname(atePort1ISISName).SetEnableWideMetric(true).SetLearnedLspFilter(true)
	isis1.Advanced().
		SetAreaAddresses([]string{strings.ReplaceAll(area1, ".", "")}).
		SetEnableHelloPadding(false).
		SetEnableAttachedBit(enableAttachedBit)
	isis1Intf := isis1.Interfaces().Add().
		SetEthName(dev1.Ethernets().Items()[0].Name()).
		SetName("atePort1IsisL1Intf").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_1_2).
		SetMetric(isisLinkMetric)
	isis1Intf.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(false).SetAutoAdjustSupportedProtocols(true)

	srcV4 := dev2.Ethernets().Items()[0].Ipv4Addresses().Items()[0].Name()
	srcV6 := dev2.Ethernets().Items()[0].Ipv6Addresses().Items()[0].Name()
	dstV4 := dev1.Ethernets().Items()[0].Ipv4Addresses().Items()[0].Name()
	dstV6 := dev1.Ethernets().Items()[0].Ipv6Addresses().Items()[0].Name()

	v4Flow := top.Flows().Add().SetName("roleBV4DefaultFlow")
	v4Flow.TxRx().Device().SetTxNames([]string{srcV4}).SetRxNames([]string{dstV4})
	v4Flow.Rate().SetPps(flowPps)
	v4Flow.Size().SetFixed(flowFrameSize)
	v4Flow.Metrics().SetEnable(true)
	v4Flow.Packet().Add().Ethernet().Src().SetValue(atePort2Attrs.MAC)
	v4Hdr := v4Flow.Packet().Add().Ipv4()
	v4Hdr.Src().SetValue(atePort2Attrs.IPv4)
	v4Hdr.Dst().SetValue(roleBExtV4Dst)

	v6Flow := top.Flows().Add().SetName("roleBV6DefaultFlow")
	v6Flow.TxRx().Device().SetTxNames([]string{srcV6}).SetRxNames([]string{dstV6})
	v6Flow.Rate().SetPps(flowPps)
	v6Flow.Size().SetFixed(flowFrameSize)
	v6Flow.Metrics().SetEnable(true)
	v6Flow.Packet().Add().Ethernet().Src().SetValue(atePort2Attrs.MAC)
	v6Hdr := v6Flow.Packet().Add().Ipv6()
	v6Hdr.Src().SetValue(atePort2Attrs.IPv6)
	v6Hdr.Dst().SetValue(roleBExtV6Dst)

	return top, []string{"roleBV4DefaultFlow", "roleBV6DefaultFlow"}
}

func awaitISISAdjacencyUp(t *testing.T, dut *ondatra.DUTDevice, portName string, level uint8, wantSysID, wantArea string, wantCircuitTypes ...oc.E_Isis_LevelType) (string, uint64) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	isisIntfName := isisInterfaceName(dut, portName)
	isisRoot := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	adjQuery := isisRoot.Interface(isisIntfName).Level(level).AdjacencyAny().AdjacencyState().State()

	gotAdj, ok := gnmi.WatchAll(t, dut, adjQuery, 2*time.Minute, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
		state, present := v.Val()
		return present && state == oc.Isis_IsisInterfaceAdjState_UP
	}).Await(t)
	if !ok {
		t.Fatalf("IS-IS Level-%d adjacency did not reach UP on %s", level, isisIntfName)
	}

	var sysID string
	if gotAdj != nil && gotAdj.Path != nil {
		for _, elem := range gotAdj.Path.GetElem() {
			if id, exists := elem.GetKey()["system-id"]; exists && id != "" {
				sysID = id
			}
		}
	}
	if sysID == "" {
		t.Fatalf("Could not extract neighbor system-id from adjacency path on %s", isisIntfName)
	}
	if normalizeID(sysID) != normalizeID(wantSysID) {
		t.Errorf("Unexpected IS-IS Level-%d neighbor system-id on %s: got %s, want %s", level, isisIntfName, sysID, wantSysID)
	}

	adjPath := isisRoot.Interface(isisIntfName).Level(level).Adjacency(sysID)
	if gotCT, ok := gnmi.Watch(t, dut, adjPath.NeighborCircuitType().State(), time.Minute, func(v *ygnmi.Value[oc.E_Isis_LevelType]) bool {
		ct, present := v.Val()
		return present && slices.Contains(wantCircuitTypes, ct)
	}).Await(t); !ok {
		val, _ := gotCT.Val()
		t.Errorf("IS-IS Level-%d adjacency on %s reported neighbor-circuit-type=%v, want one of %v", level, isisIntfName, val, wantCircuitTypes)
	}
	if _, ok := gnmi.Watch(t, dut, adjPath.AreaAddress().State(), time.Minute, func(v *ygnmi.Value[[]string]) bool {
		areas, present := v.Val()
		return present && slices.Contains(areas, wantArea)
	}).Await(t); !ok {
		t.Errorf("IS-IS Level-%d adjacency on %s did not report expected area %s", level, isisIntfName, wantArea)
	}

	var upTS uint64
	if val := gnmi.Lookup(t, dut, adjPath.UpTimestamp().State()); val.IsPresent() {
		upTS, _ = val.Val()
	}
	return sysID, upTS
}

// watchL1LSDBDualMode watches Level-1 LSDB entries concurrently with default (TARGET_DEFINED)
// and periodic SAMPLE (5s) gNMI streams, cancelling both as soon as either satisfies pred.
func watchL1LSDBDualMode(
	ctx context.Context,
	dutClient *ygnmi.Client,
	q ygnmi.WildcardQuery[*oc.NetworkInstance_Protocol_Isis_Level_Lsp],
	timeout time.Duration,
	pred func(watchCtx context.Context, streamName string, v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) bool,
) (bool, []string) {
	watchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type streamSpec struct {
		name string
		opts []ygnmi.Option
	}
	streams := []streamSpec{
		{name: "target-defined"},
		{
			name: "sample-5s",
			opts: []ygnmi.Option{
				ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
				ygnmi.WithSampleInterval(5 * time.Second),
			},
		},
	}

	var mu sync.Mutex
	matched := false
	streamErrs := make([]string, len(streams))
	var wg sync.WaitGroup

	for i, s := range streams {
		wg.Add(1)
		go func(idx int, spec streamSpec) {
			defer wg.Done()
			_, err := ygnmi.WatchAll(watchCtx, dutClient, q, func(v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) error {
				if pred(watchCtx, spec.name, v) {
					mu.Lock()
					matched = true
					mu.Unlock()
					cancel()
					return nil
				}
				return ygnmi.Continue
			}, spec.opts...).Await()
			if err != nil {
				mu.Lock()
				streamErrs[idx] = fmt.Sprintf("%s=%v", spec.name, err)
				mu.Unlock()
			}
		}(i, s)
	}

	wg.Wait()
	return matched, streamErrs
}

func awaitDUTL1LSPAttachedFlag(t *testing.T, dut *ondatra.DUTDevice, dutClient *ygnmi.Client, targetLSPID string, wantAttached bool, minSeqNum uint32) uint32 {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	isisRoot := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	wantNorm := normalizeID(targetLSPID)

	var mu sync.Mutex
	var matchedSeq uint32
	var lastSeen string
	var matchedLog string
	var found bool
	seenKeys := map[string]struct{}{}

	ok, streamErrs := watchL1LSDBDualMode(context.Background(), dutClient, isisRoot.Level(1).LspAny().State(), 2*time.Minute, func(watchCtx context.Context, streamName string, v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) bool {
		var lspKey string
		if v != nil && v.Path != nil {
			for _, elem := range v.Path.GetElem() {
				if id, exists := elem.GetKey()["lsp-id"]; exists && id != "" {
					lspKey = id
				}
			}
		}
		lsp, present := v.Val()
		if !present || lsp == nil {
			return false
		}
		if lspKey == "" {
			lspKey = lsp.GetLspId()
		}
		if lspKey != "" {
			mu.Lock()
			seenKeys[lspKey] = struct{}{}
			mu.Unlock()
		}
		id := lsp.GetLspId()
		if id == "" {
			id = lspKey
		}
		if normalizeID(id) != wantNorm {
			return false
		}
		if !deviations.ISISLspMetadataLeafsUnsupported(dut) && lsp.GetPduType() != oc.Lsp_PduType_UNSET && lsp.GetPduType() != oc.Lsp_PduType_LEVEL_1 {
			mu.Lock()
			if !found {
				lastSeen = fmt.Sprintf("[%s] skipped non-L1 key=%s lsp-id=%s pdu-type=%v seq=%d", streamName, lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber())
			}
			mu.Unlock()
			return false
		}
		if minSeqNum > 0 && lsp.GetSequenceNumber() > 0 && !deviations.ISISLspMetadataLeafsUnsupported(dut) && lsp.GetSequenceNumber() <= minSeqNum {
			mu.Lock()
			if !found {
				lastSeen = fmt.Sprintf("[%s] waiting seq>%d key=%s lsp-id=%s pdu-type=%v seq=%d watchFlags=%v", streamName, minSeqNum, lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber(), lsp.GetFlags())
			}
			mu.Unlock()
			return false
		}
		// Perform a fresh ONCE lookup on state/flags so leaf-list clearing (deletion or empty
		// leaf-list updates) is never masked by a reused streaming container cache in ygnmi.
		flagsVal, lookupErr := ygnmi.Lookup(watchCtx, dutClient, isisRoot.Level(1).Lsp(lspKey).Flags().State())
		if lookupErr != nil {
			if watchCtx.Err() == nil {
				mu.Lock()
				if !found {
					lastSeen = fmt.Sprintf("[%s] key=%s lsp-id=%s pdu-type=%v seq=%d watchFlags=%v onceErr=%v", streamName, lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber(), lsp.GetFlags(), lookupErr)
				}
				mu.Unlock()
			}
			return false
		}
		var flags []oc.E_Lsp_Flags
		var freshNote string
		if flagsVal.IsPresent() {
			flags, _ = flagsVal.Val()
			freshNote = fmt.Sprintf("onceFlags=%v", flags)
		} else {
			freshNote = fmt.Sprintf("onceFlags=<absent> complianceErr=%v", flagsVal.ComplianceErrors)
		}
		desc := fmt.Sprintf("[%s] key=%s lsp-id=%s pdu-type=%v seq=%d watchFlags=%v %s", streamName, lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber(), lsp.GetFlags(), freshNote)
		hasAttached := slices.Contains(flags, oc.Lsp_Flags_ATTACHED_DEFAULT)
		if hasAttached == wantAttached {
			mu.Lock()
			if !found {
				found = true
				matchedSeq = lsp.GetSequenceNumber()
				matchedLog = desc
				lastSeen = desc
			}
			mu.Unlock()
			return true
		}
		mu.Lock()
		if !found {
			lastSeen = desc
		}
		mu.Unlock()
		return false
	})
	if !ok {
		if lastSeen == "" {
			keys := make([]string, 0, len(seenKeys))
			for k := range seenKeys {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			lastSeen = fmt.Sprintf("seen keys=%v", keys)
		}
		t.Errorf("DUT Level-1 LSDB LSP %s did not reach expected ATTACHED_DEFAULT=%v (minSeq=%d; last=%s; streamErrs=%v)", targetLSPID, wantAttached, minSeqNum, lastSeen, streamErrs)
	} else {
		t.Logf("Matched DUT L1 LSDB LSP %s: %s", targetLSPID, matchedLog)
	}
	return matchedSeq
}

func awaitOTGL1LSPAttachedFlag(t *testing.T, otgClient *otg.OTG, routerName, targetLSPID string, wantAttached bool) {
	t.Helper()
	wantNorm := normalizeID(targetLSPID)
	var lastSeen string

	_, ok := gnmi.Watch(t, otgClient, gnmi.OTG().IsisRouter(routerName).LinkStateDatabase().State(), 2*time.Minute, func(v *ygnmi.Value[*otgtelemetry.IsisRouter_LinkStateDatabase]) bool {
		lsdb, present := v.Val()
		if !present || lsdb == nil {
			return false
		}
		var keys []string
		for lspKey, lsp := range lsdb.Lsps {
			keys = append(keys, fmt.Sprintf("%+v", lspKey))
			if lsp == nil {
				continue
			}
			id := lsp.GetLspId()
			if id == "" {
				id = lspKey.LspId
			}
			if lsp.GetPduType() != otgtelemetry.Lsps_PduType_LEVEL_1 || normalizeID(id) != wantNorm {
				continue
			}
			lastSeen = fmt.Sprintf("key=%+v lsp-id=%s pdu-type=%v seq=%d flags=%v", lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber(), lsp.GetFlags())
			hasAttached := slices.Contains(lsp.GetFlags(), otgtelemetry.Lsps_Flags_ATTACHED_DEFAULT)
			if hasAttached == wantAttached {
				t.Logf("Matched OTG %s L1 LSDB LSP %s: %s", routerName, targetLSPID, lastSeen)
				return true
			}
		}
		if lastSeen == "" {
			lastSeen = fmt.Sprintf("seen keys=%v", keys)
		}
		return false
	}).Await(t)
	if !ok {
		t.Errorf("ATE OTG router %s Level-1 LSDB LSP %s did not reach expected ATTACHED_DEFAULT=%v (last=%s)", routerName, targetLSPID, wantAttached, lastSeen)
	}
}

func setOTGISISRouterState(t *testing.T, otgClient *otg.OTG, routerName string, state gosnappi.StateProtocolIsisRoutersStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Protocol().Isis().Routers().SetRouterNames([]string{routerName}).SetState(state)
	otgClient.SetControlState(t, cs)
}

func verifyAFTDefaultIPv4Installed(t *testing.T, dut *ondatra.DUTDevice, wantNH string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	_, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(ipv4DefaultPrefix).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		entry, present := v.Val()
		if !present || entry == nil || entry.GetPrefix() != ipv4DefaultPrefix {
			return false
		}
		if entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS {
			return false
		}
		nhgVal := gnmi.Lookup(t, dut, afts.NextHopGroup(entry.GetNextHopGroup()).State())
		nhg, nhgPresent := nhgVal.Val()
		if !nhgPresent || nhg == nil {
			return false
		}
		for idx := range nhg.NextHop {
			nhVal := gnmi.Lookup(t, dut, afts.NextHop(idx).State())
			if nh, nhPresent := nhVal.Val(); nhPresent && nh != nil && nh.GetIpAddress() == wantNH {
				return true
			}
		}
		return false
	}).Await(t)
	if !ok {
		t.Errorf("IPv4 default route %s via ISIS pointing to %s was not installed in DUT AFT", ipv4DefaultPrefix, wantNH)
	}
}

func verifyAFTDefaultIPv6Installed(t *testing.T, dut *ondatra.DUTDevice, wantGlobalNH string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	_, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(ipv6DefaultPrefix).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		entry, present := v.Val()
		if !present || entry == nil || entry.GetPrefix() != ipv6DefaultPrefix {
			return false
		}
		if entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS {
			return false
		}
		nhgVal := gnmi.Lookup(t, dut, afts.NextHopGroup(entry.GetNextHopGroup()).State())
		nhg, nhgPresent := nhgVal.Val()
		if !nhgPresent || nhg == nil {
			return false
		}
		for idx := range nhg.NextHop {
			nhVal := gnmi.Lookup(t, dut, afts.NextHop(idx).State())
			if nh, nhPresent := nhVal.Val(); nhPresent && nh != nil {
				ip := net.ParseIP(nh.GetIpAddress())
				if ip != nil && (nh.GetIpAddress() == wantGlobalNH || ip.IsLinkLocalUnicast()) {
					return true
				}
			}
		}
		return false
	}).Await(t)
	if !ok {
		t.Errorf("IPv6 default route %s via ISIS pointing to ATE port 1 (%s or link-local) was not installed in DUT AFT", ipv6DefaultPrefix, wantGlobalNH)
	}
}

func verifyAFTDefaultRoutesWithdrawn(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	if _, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(ipv4DefaultPrefix).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		entry, present := v.Val()
		return !present || entry == nil || entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS
	}).Await(t); !ok {
		t.Errorf("ISIS-originated IPv4 default route %s was not withdrawn from DUT AFT", ipv4DefaultPrefix)
	}
	if _, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(ipv6DefaultPrefix).State(), 2*time.Minute, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		entry, present := v.Val()
		return !present || entry == nil || entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS
	}).Await(t); !ok {
		t.Errorf("ISIS-originated IPv6 default route %s was not withdrawn from DUT AFT", ipv6DefaultPrefix)
	}
}

func runOTGFlowsAndWait(t *testing.T, otgClient *otg.OTG, flowNames []string, minTxPkts uint64, timeout time.Duration) {
	t.Helper()
	otgClient.StartTraffic(t)
	stopped := false
	defer func() {
		if !stopped {
			otgClient.StopTraffic(t)
		}
	}()
	for _, flowName := range flowNames {
		if _, ok := gnmi.Watch(t, otgClient, gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), timeout, func(v *ygnmi.Value[uint64]) bool {
			gotPkts, present := v.Val()
			return present && gotPkts >= minTxPkts
		}).Await(t); !ok {
			t.Fatalf("Flow %s did not transmit %d packets within %v", flowName, minTxPkts, timeout)
		}
	}
	otgClient.StopTraffic(t)
	stopped = true
	for _, flowName := range flowNames {
		gnmi.Watch(t, otgClient, gnmi.OTG().Flow(flowName).Transmit().State(), time.Minute, func(v *ygnmi.Value[bool]) bool {
			tx, present := v.Val()
			return present && !tx
		}).Await(t)
	}
}

// TestISISL1L2ATTBitSignaling implements RT-2.20.1 (L1/L2 router sets ATT bit when inter-area L2 is UP)
// and RT-2.20.2 (L1/L2 router clears ATT bit when inter-area L2 goes DOWN and re-sets on recovery).
func TestISISL1L2ATTBitSignaling(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otgClient := ate.OTG()
	dni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	isisRoot := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	port1ISIS := isisRoot.Interface(isisInterfaceName(dut, p1.Name()))
	port2ISIS := isisRoot.Interface(isisInterfaceName(dut, p2.Name()))
	missingValueForDefaults := deviations.MissingValueForDefaults(dut)

	// Cleanup registered up front on the parent test to guarantee restoration across RT-2.20.1 and RT-2.20.2.
	otgStarted := false
	dutISISConfigured := false
	t.Cleanup(func() {
		t.Log("Cleanup (RT-2.20.1–RT-2.20.2): Stopping ATE protocols and deleting DUT IS-IS configuration")
		if otgStarted {
			otgClient.StopProtocols(t)
		}
		if dutISISConfigured {
			gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
		}
	})

	configureDUTInterfaces(t, dut)
	configureDUTISISRoleA(t, dut)
	dutISISConfigured = true

	dutClient, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("Unable to create ygnmi client for %v: %v", dut, err)
	}

	var l1SysID, l2SysID string
	var l1UpTSBefore uint64
	var dutSeqInitial uint32
	adjacenciesReady := false

	t.Run("RT-2.20.1_L1_L2_ATT_Bit_Set_On_InterArea_L2_Up", func(t *testing.T) {
		t.Log("RT-2.20.1: Verifying DUT IS-IS Level-1/Level-2 configuration readback")
		deadline := time.Now().Add(time.Minute)
		configChecks := []check.Validator{
			equalToDefault(isisRoot.Global().LevelCapability().State(), oc.Isis_LevelType_LEVEL_1_2, missingValueForDefaults),
			check.Equal(isisRoot.Global().Net().State(), []string{fmt.Sprintf("%s.%s.00", area1, dutSysID)}),
			check.Equal(port1ISIS.Enabled().State(), true),
			check.Equal(port1ISIS.CircuitType().State(), oc.Isis_CircuitType_POINT_TO_POINT),
			equalToDefault(port1ISIS.Level(1).Enabled().State(), true, missingValueForDefaults),
			equalToDefault(port1ISIS.Level(2).Enabled().State(), false, missingValueForDefaults),
			check.Equal(port2ISIS.Enabled().State(), true),
			check.Equal(port2ISIS.CircuitType().State(), oc.Isis_CircuitType_POINT_TO_POINT),
			equalToDefault(port2ISIS.Level(1).Enabled().State(), false, missingValueForDefaults),
			equalToDefault(port2ISIS.Level(2).Enabled().State(), true, missingValueForDefaults),
		}
		if !deviations.ISISMetricStyleTelemetryUnsupported(dut) {
			configChecks = append(configChecks,
				check.Equal(isisRoot.Level(1).MetricStyle().State(), oc.Isis_MetricStyle_WIDE_METRIC),
				check.Equal(isisRoot.Level(2).MetricStyle().State(), oc.Isis_MetricStyle_WIDE_METRIC),
			)
		}
		if deviations.ISISLevelEnabled(dut) {
			configChecks = append(configChecks,
				check.Equal(isisRoot.Level(1).Enabled().State(), true),
				check.Equal(isisRoot.Level(2).Enabled().State(), true),
			)
		}
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			configChecks = append(configChecks,
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port2ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port2ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		} else {
			configChecks = append(configChecks,
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		}
		for _, vd := range configChecks {
			if err := vd.AwaitUntil(deadline, dutClient); err != nil {
				t.Errorf("RT-2.20.1 config readback failed for %s: %v", vd.Path(), err)
			}
		}
		if suppressVal, err := ygnmi.Lookup(context.Background(), dutClient, isisRoot.Global().LspBit().AttachedBit().SuppressBit().State()); err != nil {
			t.Logf("Optional attached-bit suppress-bit state not supported by DUT: %v", err)
		} else if suppressVal.IsPresent() {
			if got, _ := suppressVal.Val(); got {
				t.Errorf("Expected default attached-bit suppress-bit=false, got true")
			}
		}

		t.Log("RT-2.20.1: Establishing L1 (Area 49.0001) and inter-area L2 (Area 49.0002) adjacencies")
		top := buildOTGRoleAConfig(t, ate)
		otgClient.PushConfig(t, top)
		otgClient.StartProtocols(t)
		otgStarted = true
		otgutils.WaitForARP(t, otgClient, top, "IPv4")
		otgutils.WaitForARP(t, otgClient, top, "IPv6")

		l1SysID, l1UpTSBefore = awaitISISAdjacencyUp(t, dut, p1.Name(), 1, atePort1SysIDDotted, area1, oc.Isis_LevelType_LEVEL_1)
		l2SysID, _ = awaitISISAdjacencyUp(t, dut, p2.Name(), 2, atePort2SysIDDotted, area2, oc.Isis_LevelType_LEVEL_2)
		adjacenciesReady = true

		t.Log("RT-2.20.1: Verifying ATTACHED_DEFAULT is set in DUT L1 00-00 LSP on both DUT and ATE OTG LSDB")
		dutSeqInitial = awaitDUTL1LSPAttachedFlag(t, dut, dutClient, dutLSPID, true, 0)
		awaitOTGL1LSPAttachedFlag(t, otgClient, atePort1ISISName, dutLSPID, true)
	})

	t.Run("RT-2.20.2_L1_L2_ATT_Bit_Cleared_On_L2_Down_And_Recovery", func(t *testing.T) {
		if !adjacenciesReady || l1SysID == "" || l2SysID == "" {
			t.Fatal("RT-2.20.2 prerequisite failed: RT-2.20.1 did not establish L1 and inter-area L2 adjacencies")
		}

		t.Log("RT-2.20.2: Stopping ATE port 2 IS-IS Level-2 session and verifying ATTACHED_DEFAULT clears")
		setOTGISISRouterState(t, otgClient, atePort2ISISName, gosnappi.StateProtocolIsisRoutersState.DOWN)
		l2Restored := false
		defer func() {
			if !l2Restored {
				setOTGISISRouterState(t, otgClient, atePort2ISISName, gosnappi.StateProtocolIsisRoutersState.UP)
			}
		}()

		// Verify L2 adjacency transitions out of UP while L1 adjacency stays continuously UP.
		if _, ok := gnmi.Watch(t, dut, port2ISIS.Level(2).Adjacency(l2SysID).AdjacencyState().State(), 2*time.Minute, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			state, present := v.Val()
			return !present || state != oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t); !ok {
			t.Fatalf("DUT port 2 Level-2 adjacency %s did not go DOWN after stopping ATE port 2 IS-IS session", l2SysID)
		}
		if state := gnmi.Get(t, dut, port1ISIS.Level(1).Adjacency(l1SysID).AdjacencyState().State()); state != oc.Isis_IsisInterfaceAdjState_UP {
			t.Errorf("DUT port 1 Level-1 adjacency %s flapped during L2 teardown: got %v, want UP", l1SysID, state)
		}
		const maxUpTimestampJitter = uint64(5 * time.Second)
		if upTSVal := gnmi.Lookup(t, dut, port1ISIS.Level(1).Adjacency(l1SysID).UpTimestamp().State()); upTSVal.IsPresent() && l1UpTSBefore != 0 {
			if gotTS, _ := upTSVal.Val(); absDiff(gotTS, l1UpTSBefore) > maxUpTimestampJitter {
				t.Errorf("DUT port 1 Level-1 adjacency up-timestamp changed beyond %v during L2 teardown: got %d, want %d (diff=%dns)", 5*time.Second, gotTS, l1UpTSBefore, absDiff(gotTS, l1UpTSBefore))
			}
		}

		dutSeqCleared := awaitDUTL1LSPAttachedFlag(t, dut, dutClient, dutLSPID, false, dutSeqInitial)
		awaitOTGL1LSPAttachedFlag(t, otgClient, atePort1ISISName, dutLSPID, false)

		t.Log("RT-2.20.2: Restoring ATE port 2 IS-IS Level-2 session and verifying ATTACHED_DEFAULT is re-set")
		setOTGISISRouterState(t, otgClient, atePort2ISISName, gosnappi.StateProtocolIsisRoutersState.UP)
		l2Restored = true

		awaitISISAdjacencyUp(t, dut, p2.Name(), 2, atePort2SysIDDotted, area2, oc.Isis_LevelType_LEVEL_2)
		if state := gnmi.Get(t, dut, port1ISIS.Level(1).Adjacency(l1SysID).AdjacencyState().State()); state != oc.Isis_IsisInterfaceAdjState_UP {
			t.Errorf("DUT port 1 Level-1 adjacency %s did not remain UP during L2 recovery: got %v", l1SysID, state)
		}
		if upTSVal := gnmi.Lookup(t, dut, port1ISIS.Level(1).Adjacency(l1SysID).UpTimestamp().State()); upTSVal.IsPresent() && l1UpTSBefore != 0 {
			if gotTS, _ := upTSVal.Val(); absDiff(gotTS, l1UpTSBefore) > maxUpTimestampJitter {
				t.Errorf("DUT port 1 Level-1 adjacency up-timestamp changed beyond %v during L2 recovery: got %d, want %d (diff=%dns)", 5*time.Second, gotTS, l1UpTSBefore, absDiff(gotTS, l1UpTSBefore))
			}
		}
		awaitDUTL1LSPAttachedFlag(t, dut, dutClient, dutLSPID, true, dutSeqCleared)
		awaitOTGL1LSPAttachedFlag(t, otgClient, atePort1ISISName, dutLSPID, true)
	})
}

// TestISISL1DefaultRouteFromATTBit implements RT-2.20.3 (L1-only router installs dual-stack default routes
// when peer sets ATT bit) and RT-2.20.4 (L1-only router withdraws default routes when peer clears ATT bit).
func TestISISL1DefaultRouteFromATTBit(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otgClient := ate.OTG()
	dni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	isisRoot := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	port1ISIS := isisRoot.Interface(isisInterfaceName(dut, p1.Name()))

	// Cleanup registered up front on the parent test to guarantee restoration across RT-2.20.3 and RT-2.20.4.
	otgStarted := false
	dutISISConfigured := false
	t.Cleanup(func() {
		t.Log("Cleanup (RT-2.20.3–RT-2.20.4): Stopping ATE protocols and deleting DUT IS-IS configuration")
		if otgStarted {
			otgClient.StopProtocols(t)
		}
		if dutISISConfigured {
			gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
		}
	})

	configureDUTInterfaces(t, dut)

	dutClient, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("Unable to create ygnmi client for %v: %v", dut, err)
	}

	// Ensure no pre-existing static or IS-IS default routes exist before starting IS-IS; restore any removed static route on parent cleanup.
	t.Log("RT-2.20.3: Inspecting pre-existing 0.0.0.0/0 and ::/0 default routes in DUT AFT")
	afts := gnmi.OC().NetworkInstance(dni).Afts()
	staticProt := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
	clearStaticDefault := func(prefix string) bool {
		staticQuery := staticProt.Static(prefix).Config()
		if saved, lookupErr := ygnmi.Lookup(context.Background(), dutClient, staticQuery); lookupErr == nil && saved.IsPresent() {
			savedCfg, _ := saved.Val()
			t.Logf("Temporarily removing pre-existing static default route %s (will restore on cleanup)", prefix)
			gnmi.Delete(t, dut, staticQuery)
			t.Cleanup(func() {
				root := &oc.Root{}
				prot := root.GetOrCreateNetworkInstance(dni).GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
				prot.Static = map[string]*oc.NetworkInstance_Protocol_Static{prefix: savedCfg}
				gnmi.Update(t, dut, staticProt.Config(), prot)
			})
			return true
		}
		return false
	}
	v4StaticDeleted := false
	if v4Def := gnmi.Lookup(t, dut, afts.Ipv4Entry(ipv4DefaultPrefix).State()); v4Def.IsPresent() {
		if entry, _ := v4Def.Val(); entry != nil {
			nhIPs := aftNextHopIPs(t, dut, entry.GetNextHopGroup())
			t.Logf("Pre-existing IPv4 default route %s in DUT AFT: origin-protocol=%v next-hop-group=%d next-hops=%v", ipv4DefaultPrefix, entry.GetOriginProtocol(), entry.GetNextHopGroup(), nhIPs)
			switch entry.GetOriginProtocol() {
			case oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC:
				v4StaticDeleted = clearStaticDefault(ipv4DefaultPrefix)
			case oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS:
				t.Logf("Pre-existing ISIS-originated IPv4 default route found; deleting prior IS-IS config")
				gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
			}
		}
	}
	v6StaticDeleted := false
	if v6Def := gnmi.Lookup(t, dut, afts.Ipv6Entry(ipv6DefaultPrefix).State()); v6Def.IsPresent() {
		if entry, _ := v6Def.Val(); entry != nil {
			nhIPs := aftNextHopIPs(t, dut, entry.GetNextHopGroup())
			t.Logf("Pre-existing IPv6 default route %s in DUT AFT: origin-protocol=%v next-hop-group=%d next-hops=%v", ipv6DefaultPrefix, entry.GetOriginProtocol(), entry.GetNextHopGroup(), nhIPs)
			switch entry.GetOriginProtocol() {
			case oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC:
				v6StaticDeleted = clearStaticDefault(ipv6DefaultPrefix)
			case oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS:
				t.Logf("Pre-existing ISIS-originated IPv6 default route found; deleting prior IS-IS config")
				gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Config())
			}
		}
	}
	if _, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(ipv4DefaultPrefix).State(), 30*time.Second, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		entry, present := v.Val()
		if !present || entry == nil {
			return true
		}
		if v4StaticDeleted && entry.GetOriginProtocol() == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC {
			return false
		}
		return entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS
	}).Await(t); !ok {
		t.Fatalf("Pre-existing IPv4 default route %s is still present in DUT AFT before starting IS-IS", ipv4DefaultPrefix)
	}
	if _, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(ipv6DefaultPrefix).State(), 30*time.Second, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		entry, present := v.Val()
		if !present || entry == nil {
			return true
		}
		if v6StaticDeleted && entry.GetOriginProtocol() == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC {
			return false
		}
		return entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS
	}).Await(t); !ok {
		t.Fatalf("Pre-existing IPv6 default route %s is still present in DUT AFT before starting IS-IS", ipv6DefaultPrefix)
	}

	configureDUTISISRoleB(t, dut)
	dutISISConfigured = true

	t.Run("RT-2.20.3_L1_Default_Route_Install_When_ATT_Set", func(t *testing.T) {
		t.Log("RT-2.20.3: Verifying DUT IS-IS Level-1-only configuration readback")
		deadline := time.Now().Add(time.Minute)
		missingValueForDefaults := deviations.MissingValueForDefaults(dut)
		configChecks := []check.Validator{
			check.Equal(isisRoot.Global().LevelCapability().State(), oc.Isis_LevelType_LEVEL_1),
			check.Equal(isisRoot.Global().Net().State(), []string{fmt.Sprintf("%s.%s.00", area1, dutSysID)}),
			check.Equal(port1ISIS.Enabled().State(), true),
			check.Equal(port1ISIS.CircuitType().State(), oc.Isis_CircuitType_POINT_TO_POINT),
			equalToDefault(port1ISIS.Level(1).Enabled().State(), true, missingValueForDefaults),
		}
		if !deviations.ISISMetricStyleTelemetryUnsupported(dut) {
			configChecks = append(configChecks, check.Equal(isisRoot.Level(1).MetricStyle().State(), oc.Isis_MetricStyle_WIDE_METRIC))
		}
		if deviations.ISISLevelEnabled(dut) {
			configChecks = append(configChecks, check.Equal(isisRoot.Level(1).Enabled().State(), true))
		}
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			configChecks = append(configChecks,
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		} else {
			configChecks = append(configChecks,
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		}
		for _, vd := range configChecks {
			if err := vd.AwaitUntil(deadline, dutClient); err != nil {
				t.Errorf("RT-2.20.3 config readback failed for %s: %v", vd.Path(), err)
			}
		}
		if ignoreVal, err := ygnmi.Lookup(context.Background(), dutClient, isisRoot.Global().LspBit().AttachedBit().IgnoreBit().State()); err != nil {
			t.Logf("Optional attached-bit ignore-bit state not supported by DUT: %v", err)
		} else if ignoreVal.IsPresent() {
			if got, _ := ignoreVal.Val(); got {
				t.Errorf("Expected default attached-bit ignore-bit=false, got true")
			}
		}

		t.Log("RT-2.20.3: Starting ATE port 1 IS-IS L1/L2 router with enable_attached_bit=true")
		topAttSet, flowNames := buildOTGRoleBConfig(t, ate, true)
		otgClient.PushConfig(t, topAttSet)
		otgClient.StartProtocols(t)
		otgStarted = true
		otgutils.WaitForARP(t, otgClient, topAttSet, "IPv4")
		otgutils.WaitForARP(t, otgClient, topAttSet, "IPv6")

		awaitISISAdjacencyUp(t, dut, p1.Name(), 1, atePort1SysIDDotted, area1, oc.Isis_LevelType_LEVEL_1_2, oc.Isis_LevelType_LEVEL_1)
		awaitDUTL1LSPAttachedFlag(t, dut, dutClient, atePort1LSPID, true, 0)

		t.Log("RT-2.20.3: Verifying 0.0.0.0/0 and ::/0 installed via IS-IS in AFT and dual-stack traffic forwards")
		verifyAFTDefaultIPv4Installed(t, dut, atePort1Attrs.IPv4)
		verifyAFTDefaultIPv6Installed(t, dut, atePort1Attrs.IPv6)

		runOTGFlowsAndWait(t, otgClient, flowNames, phase1MinPkts, 2*time.Minute)
		otgutils.LogFlowMetrics(t, otgClient, topAttSet)
		otgutils.ExpectedTrafficLoss(t, otgClient, "roleBV4DefaultFlow", 0, 0.99)
		otgutils.ExpectedTrafficLoss(t, otgClient, "roleBV6DefaultFlow", 0, 0.99)
	})

	t.Run("RT-2.20.4_L1_Default_Route_Withdraw_When_ATT_Cleared", func(t *testing.T) {
		t.Log("RT-2.20.4: Updating ATE port 1 IS-IS L1/L2 router with enable_attached_bit=false")
		if otgStarted {
			otgClient.StopProtocols(t)
		}
		topAttClear, clearFlows := buildOTGRoleBConfig(t, ate, false)
		otgClient.PushConfig(t, topAttClear)
		otgClient.StartProtocols(t)
		otgStarted = true
		otgutils.WaitForARP(t, otgClient, topAttClear, "IPv4")
		otgutils.WaitForARP(t, otgClient, topAttClear, "IPv6")

		awaitISISAdjacencyUp(t, dut, p1.Name(), 1, atePort1SysIDDotted, area1, oc.Isis_LevelType_LEVEL_1_2, oc.Isis_LevelType_LEVEL_1)
		awaitDUTL1LSPAttachedFlag(t, dut, dutClient, atePort1LSPID, false, 0)

		t.Log("RT-2.20.4: Verifying 0.0.0.0/0 and ::/0 withdrawn from AFT and dual-stack traffic drops 100%")
		verifyAFTDefaultRoutesWithdrawn(t, dut)

		runOTGFlowsAndWait(t, otgClient, clearFlows, phase2MinPkts, time.Minute)
		otgutils.LogFlowMetrics(t, otgClient, topAttClear)
		otgutils.ExpectedTrafficLoss(t, otgClient, "roleBV4DefaultFlow", 100, 100)
		otgutils.ExpectedTrafficLoss(t, otgClient, "roleBV6DefaultFlow", 100, 100)
	})
}
