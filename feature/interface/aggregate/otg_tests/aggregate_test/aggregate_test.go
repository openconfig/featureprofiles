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

package rt_5_2_aggregate_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// Settings for configuring the aggregate testbed with the test
// topology.  IxNetwork flow requires both source and destination
// networks be configured on the ATE.  It is not possible to send
// packets to the ether.
//
// The testbed consists of ate:port1 -> dut:port1 and dut:port{2-4} ->
// ate:port{2-4}.  The first pair is called the "source" pair, and the
// second aggregate link the "destination" pair.
//
//   - Source: ate:port1 -> dut:port1 subnet 192.0.2.0/30 2001:db8::0/126
//   - Destination: dut:port{2-4} -> ate:port{2-4}
//     subnet 192.0.2.4/30 2001:db8::4/126
//
// Note that the first (.0, .4) and last (.3, .7) IPv4 addresses are
// reserved from the subnet for broadcast, so a /30 leaves exactly 2
// usable addresses.  This does not apply to IPv6 which allows /127
// for point to point links, but we use /126 so the numbering is
// consistent with IPv4.
//
// A traffic flow is configured from ate:port1 as source and ate:port{2-4}
// as destination.
const (
	plen4 = 30
	plen6 = 126
)

var (
	dutSrc = attrs.Attributes{
		Desc:    "dutsrc",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	ateSrc = attrs.Attributes{
		Name:    "atesrc",
		MAC:     "02:11:01:00:00:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	dutDst = attrs.Attributes{
		Desc:    "dutdst",
		MAC:     "02:12:00:00:00:01",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}

	ateDst = attrs.Attributes{
		Name:    "atedst",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		IPv4Len: plen4,
		IPv6Len: plen6,
	}
)

const (
	lagTypeLACP   = oc.IfAggregate_AggregationType_LACP
	lagTypeSTATIC = oc.IfAggregate_AggregationType_STATIC
)

type testCase struct {
	lagType oc.E_IfAggregate_AggregationType

	dut *ondatra.DUTDevice
	ate *ondatra.ATEDevice
	top gosnappi.Config

	// dutPorts is the set of ports the DUT -- the first (i.e., dutPorts[0])
	// is not configured in the aggregate interface.
	dutPorts []*ondatra.Port
	// atePorts is the set of ports on the ATE -- the first, as with the DUT
	// is not configured in the aggregate interface.
	// is not configured in the aggregate interface.
	atePorts []*ondatra.Port
	aggID    string
}

func (tc *testCase) configSrcDUT(i *oc.Interface, a *attrs.Attributes) {
	i.Description = ygot.String(a.Desc)
	if deviations.InterfaceEnabled(tc.dut) {
		i.Enabled = ygot.Bool(true)
	}

	s := i.GetOrCreateSubinterface(0)
	s4 := s.GetOrCreateIpv4()
	if deviations.InterfaceEnabled(tc.dut) && !deviations.IPv4MissingEnabled(tc.dut) {
		s4.Enabled = ygot.Bool(true)
	}
	a4 := s4.GetOrCreateAddress(a.IPv4)
	a4.PrefixLength = ygot.Uint8(plen4)

	s6 := s.GetOrCreateIpv6()
	if deviations.InterfaceEnabled(tc.dut) {
		s6.Enabled = ygot.Bool(true)
	}
	s6.GetOrCreateAddress(a.IPv6).PrefixLength = ygot.Uint8(plen6)
}

func (tc *testCase) configDstAggregateDUT(i *oc.Interface, a *attrs.Attributes) {
	tc.configSrcDUT(i, a)
	i.Type = ieee8023adLag
	g := i.GetOrCreateAggregation()
	g.LagType = tc.lagType
}

func (tc *testCase) configDstMemberDUT(i *oc.Interface, p *ondatra.Port) {
	i.Description = ygot.String(p.String())
	i.Type = ethernetCsmacd

	if deviations.InterfaceEnabled(tc.dut) {
		i.Enabled = ygot.Bool(true)
	}

	e := i.GetOrCreateEthernet()
	e.AggregateId = ygot.String(tc.aggID)
}

func (tc *testCase) setupAggregateAtomically(t *testing.T) {
	d := &oc.Root{}

	if tc.lagType == lagTypeLACP {
		lacpIntf := d.GetOrCreateLacp().GetOrCreateInterface(tc.aggID)
		lacpIntf.SetInterval(oc.Lacp_LacpPeriodType_FAST)
		lacpIntf.SetSystemIdMac(dutDst.MAC)
	}

	agg := d.GetOrCreateInterface(tc.aggID)
	agg.GetOrCreateAggregation().LagType = tc.lagType
	agg.Type = ieee8023adLag

	for _, port := range tc.dutPorts[1:] {
		i := d.GetOrCreateInterface(port.Name())
		i.GetOrCreateEthernet().AggregateId = ygot.String(tc.aggID)
		i.Type = ethernetCsmacd

		if deviations.InterfaceEnabled(tc.dut) {
			i.Enabled = ygot.Bool(true)
		}
	}

	p := gnmi.OC()
	fptest.LogQuery(t, fmt.Sprintf("%s to Update()", tc.dut), p.Config(), d)
	gnmi.Update(t, tc.dut, p.Config(), d)
}

func (tc *testCase) clearAggregate(t *testing.T) {
	t.Helper()

	// Clear the members of the aggregate before deleting lag-type or lacp config.
	for _, port := range tc.dutPorts[1:] {
		gnmi.Delete(t, tc.dut, gnmi.OC().Interface(port.Name()).Ethernet().AggregateId().Config())
	}

	srcp := tc.dutPorts[0]
	if deviations.ExplicitInterfaceInDefaultVRF(tc.dut) {
		gnmi.Delete(t, tc.dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(tc.dut)).Interface(tc.aggID+".0").Config())
		gnmi.Delete(t, tc.dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(tc.dut)).Interface(srcp.Name()+".0").Config())
	}

	// Clear the aggregate minlink.
	gnmi.Delete(t, tc.dut, gnmi.OC().Interface(tc.aggID).Aggregation().MinLinks().Config())
	// Clear the aggregate lag type.
	gnmi.Delete(t, tc.dut, gnmi.OC().Interface(tc.aggID).Aggregation().LagType().Config())

	// Clear the aggregate LACP configuration.
	if tc.lagType == lagTypeLACP {
		gnmi.Delete(t, tc.dut, gnmi.OC().Lacp().Interface(tc.aggID).Config())
	}

	// Clear the source port subinterface.
	gnmi.Delete(t, tc.dut, gnmi.OC().Interface(srcp.Name()).Subinterface(0).Config())
}

func (tc *testCase) configureDUT(t *testing.T) {
	t.Logf("dut ports = %v", tc.dutPorts)
	if len(tc.dutPorts) < 4 {
		t.Fatalf("Testbed requires at least 4 ports, got %d", len(tc.dutPorts))
	}

	d := gnmi.OC()

	if deviations.AggregateAtomicUpdate(tc.dut) {
		tc.clearAggregate(t)
		tc.setupAggregateAtomically(t)
	}

	lacp := &oc.Lacp_Interface{Name: ygot.String(tc.aggID)}
	if tc.lagType == lagTypeLACP {
		lacp.LacpMode = oc.Lacp_LacpActivityType_ACTIVE
		lacp.SetInterval(oc.Lacp_LacpPeriodType_FAST)
		lacp.SetSystemIdMac(dutDst.MAC)
	} else {
		lacp.LacpMode = oc.Lacp_LacpActivityType_UNSET
	}
	lacpPath := d.Lacp().Interface(tc.aggID)
	fptest.LogQuery(t, "LACP", lacpPath.Config(), lacp)
	if tc.lagType == lagTypeLACP {
		gnmi.Replace(t, tc.dut, lacpPath.Config(), lacp)
	}

	agg := &oc.Interface{Name: ygot.String(tc.aggID)}
	tc.configDstAggregateDUT(agg, &dutDst)
	aggPath := d.Interface(tc.aggID)
	fptest.LogQuery(t, tc.aggID, aggPath.Config(), agg)
	gnmi.Replace(t, tc.dut, aggPath.Config(), agg)
	if tc.lagType == lagTypeLACP && deviations.LacpConfigAfterAggregateReplace(tc.dut) {
		gnmi.Update(t, tc.dut, lacpPath.Config(), lacp)
	}

	// TODO - to remove this sleep later
	time.Sleep(5 * time.Second)

	srcp := tc.dutPorts[0]
	srci := &oc.Interface{Name: ygot.String(srcp.Name())}
	tc.configSrcDUT(srci, &dutSrc)
	srci.Type = ethernetCsmacd
	srciPath := d.Interface(srcp.Name())
	fptest.LogQuery(t, srcp.String(), srciPath.Config(), srci)
	gnmi.Replace(t, tc.dut, srciPath.Config(), srci)
	if deviations.ExplicitInterfaceInDefaultVRF(tc.dut) {
		fptest.AssignToNetworkInstance(t, tc.dut, tc.aggID, deviations.DefaultNetworkInstance(tc.dut), 0)
		fptest.AssignToNetworkInstance(t, tc.dut, srcp.Name(), deviations.DefaultNetworkInstance(tc.dut), 0)
	}
	for _, port := range tc.dutPorts[1:] {
		i := &oc.Interface{Name: ygot.String(port.Name())}
		i.Type = ethernetCsmacd

		if deviations.InterfaceEnabled(tc.dut) {
			i.Enabled = ygot.Bool(true)
		}
		tc.configDstMemberDUT(i, port)
		iPath := d.Interface(port.Name())
		fptest.LogQuery(t, port.String(), iPath.Config(), i)
		gnmi.Replace(t, tc.dut, iPath.Config(), i)
	}
	if deviations.ExplicitPortSpeed(tc.dut) {
		for _, port := range tc.dutPorts {
			fptest.SetPortSpeed(t, port)
		}
	}
}

func (tc *testCase) configureATE(t *testing.T) {
	if len(tc.atePorts) < 4 {
		t.Fatalf("Testbed requires at least 4 ports, got: %v", tc.atePorts)
	}

	p0 := tc.atePorts[0]
	tc.top.Ports().Add().SetName(p0.ID())
	srcDev := tc.top.Devices().Add().SetName(ateSrc.Name)
	srcEth := srcDev.Ethernets().Add().SetName(ateSrc.Name + ".Eth").SetMac(ateSrc.MAC)
	srcEth.Connection().SetPortName(p0.ID())
	srcEth.Ipv4Addresses().Add().SetName(ateSrc.Name + ".IPv4").SetAddress(ateSrc.IPv4).SetGateway(dutSrc.IPv4).SetPrefix(uint32(ateSrc.IPv4Len))
	srcEth.Ipv6Addresses().Add().SetName(ateSrc.Name + ".IPv6").SetAddress(ateSrc.IPv6).SetGateway(dutSrc.IPv6).SetPrefix(uint32(ateSrc.IPv6Len))

	// Adding the rest of the ports to the configuration and to the LAG
	agg := tc.top.Lags().Add().SetName(ateDst.Name)
	if tc.lagType == lagTypeSTATIC {
		lagId, _ := strconv.Atoi(tc.aggID)
		agg.Protocol().Static().SetLagId(uint32(lagId))
		for i, p := range tc.atePorts[1:] {
			port := tc.top.Ports().Add().SetName(p.ID())
			newMac, err := incrementMAC(ateDst.MAC, i+1)
			if err != nil {
				t.Fatal(err)
			}
			agg.Ports().Add().SetPortName(port.Name()).Ethernet().SetMac(newMac).SetName("LAGRx-" + strconv.Itoa(i))
		}
	} else {
		agg.Protocol().Lacp().SetActorKey(1).SetActorSystemPriority(1).SetActorSystemId(ateDst.MAC)
		for i, p := range tc.atePorts[1:] {
			port := tc.top.Ports().Add().SetName(p.ID())
			newMac, err := incrementMAC(ateDst.MAC, i+1)
			if err != nil {
				t.Fatal(err)
			}
			lagPort := agg.Ports().Add().SetPortName(port.Name())
			lagPort.Ethernet().SetMac(newMac).SetName("LAGRx-" + strconv.Itoa(i))
			lagPort.Lacp().SetActorActivity("active").SetActorPortNumber(uint32(i) + 1).SetActorPortPriority(1).SetLacpduTimeout(0)
		}
	}

	// Disable FEC for 100G-FR ports because Novus does not support it.
	var p100gbasefr []string
	for _, p := range tc.atePorts {
		if p.PMD() == ondatra.PMD100GBASEFR {
			p100gbasefr = append(p100gbasefr, p.ID())
		}
	}

	if len(p100gbasefr) > 0 {
		l1Settings := tc.top.Layer1().Add().SetName("L1").SetPortNames(p100gbasefr)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		autoNegotiate := l1Settings.AutoNegotiation()
		autoNegotiate.SetRsFec(false)
	}

	dstDev := tc.top.Devices().Add().SetName(agg.Name() + ".dev")
	dstEth := dstDev.Ethernets().Add().SetName(ateDst.Name + ".Eth").SetMac(ateDst.MAC)
	dstEth.Connection().SetLagName(agg.Name())
	dstEth.Ipv4Addresses().Add().SetName(ateDst.Name + ".IPv4").SetAddress(ateDst.IPv4).SetGateway(dutDst.IPv4).SetPrefix(uint32(ateDst.IPv4Len))
	dstEth.Ipv6Addresses().Add().SetName(ateDst.Name + ".IPv6").SetAddress(ateDst.IPv6).SetGateway(dutDst.IPv6).SetPrefix(uint32(ateDst.IPv6Len))

	// Fail early if the topology is bad.
	tc.ate.OTG().PushConfig(t, tc.top)
	tc.ate.OTG().StartProtocols(t)
}

const (
	ethernetCsmacd = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	ieee8023adLag  = oc.IETFInterfaces_InterfaceType_ieee8023adLag
	adminUp        = oc.Interface_AdminStatus_UP
	opUp           = oc.Interface_OperStatus_UP
	opDown         = oc.Interface_OperStatus_DOWN
	full           = oc.Ethernet_DuplexMode_FULL
	dynamic        = oc.IfIp_NeighborOrigin_DYNAMIC
)

// verifyLACPTelemetry validats that the telemetry matches between the ATE's LACP
// and the device LACP for values that correspond to one another.
func (tc *testCase) verifyLACPTelemetry(t *testing.T) {
	// If the test case is validating static LAGs then we do not check
	// the LACP telemetry since it isn't populated.
	if tc.lagType != oc.IfAggregate_AggregationType_LACP {
		return
	}

	gotLAG := gnmi.Get(t, tc.dut, gnmi.OC().Lacp().Interface(tc.aggID).State())
	if got := gotLAG.GetName(); got != tc.aggID {
		t.Errorf("DUT LAG had incorrect name, got: %s, want: %s", got, tc.aggID)
	}
	sysIDMAC := gotLAG.GetSystemIdMac()
	if !strings.EqualFold(sysIDMAC, dutDst.MAC) {
		t.Errorf("DUT LAG %s state/system-id-mac = %q, want %q", tc.aggID, sysIDMAC, dutDst.MAC)
	}

	for i := 1; i < len(tc.dutPorts); i++ {
		// The ports in dutPort correspond 1:1 with the ports in atePort.
		// port1 is reserved for traffic injection.
		dutPort := tc.dutPorts[i]
		atePort := tc.atePorts[i]

		// We are validating LACP statistics, so we need to validate each member port.
		// The ATE ports are configured with the ID rather than the name.
		ateLACP := gnmi.Get(t, tc.ate.OTG(), gnmi.OTG().Lacp().LagMember(atePort.ID()).State())
		dutLACP := gnmi.Get(t, tc.dut, gnmi.OC().Lacp().Interface(tc.aggID).Member(dutPort.Name()).State())

		if got := dutLACP.GetInterface(); got != dutPort.Name() {
			t.Errorf("DUT LAG had incorrect name, got: %s, want: %s", got, tc.aggID)
		}

		// We want to check:
		//	port-num of the ATE matches partner-port-num of the DUT.
		//	oper-key of the ATE matches partner-key of the DUT.
		//	partner-id of the ATE matches system-id of the DUT.
		// And vice versa so that we know that the telemetry from both
		// sides matches.

		if ateLACP.PortNum == nil || dutLACP.PartnerPortNum == nil || *ateLACP.PortNum != *dutLACP.PartnerPortNum {
			t.Errorf("DUT LAG %s: ATE port-num (%d) did not match DUT partner-port-num (%d)", tc.aggID, ateLACP.PortNum, dutLACP.PartnerPortNum)
		}

		if dutLACP.PortNum == nil || ateLACP.PartnerPortNum == nil || *dutLACP.PortNum != *ateLACP.PartnerPortNum {
			t.Errorf("DUT LAG %s: ATE partner-port-num (%d) did not match DUT port-num (%d)", tc.aggID, ateLACP.PartnerPortNum, dutLACP.PortNum)
		}

		if ateLACP.OperKey == nil || dutLACP.PartnerKey == nil || *ateLACP.OperKey != *dutLACP.PartnerKey {
			t.Errorf("DUT LAG %s: ATE oper-key (%d) did not match DUT partner-key (%d)", tc.aggID, ateLACP.OperKey, dutLACP.PartnerKey)
		}

		if dutLACP.OperKey == nil || ateLACP.PartnerKey == nil || *dutLACP.OperKey != *ateLACP.PartnerKey {
			t.Errorf("DUT LAG %s: ATE partner-key (%d) did not match DUT oper-key (%d)", tc.aggID, ateLACP.PartnerKey, dutLACP.OperKey)
		}

		if ateLACP.PartnerId == nil || dutLACP.SystemId == nil || !strings.EqualFold(*ateLACP.PartnerId, *dutLACP.SystemId) {
			t.Errorf("DUT LAG %s: ATE partner-id (%s) did not match DUT system-id (%s)", tc.aggID, *ateLACP.PartnerId, *dutLACP.SystemId)
		}

		if dutLACP.PartnerId == nil || ateLACP.SystemId == nil || !strings.EqualFold(*ateLACP.PartnerId, *dutLACP.SystemId) {
			t.Errorf("DUT LAG %s: ATE system-id (%s) did not match DUT partner-id (%s)", tc.aggID, *ateLACP.SystemId, *dutLACP.PartnerId)
		}

		if dutLACP.SystemId == nil || !strings.EqualFold(sysIDMAC, dutLACP.GetSystemId()) {
			t.Errorf("DUT LAG %s: state/system-id-mac (%s) did not match member %s system-id (%s)", tc.aggID, sysIDMAC, dutPort.Name(), dutLACP.GetSystemId())
		}

		counters := dutLACP.GetCounters()
		if counters == nil {
			t.Errorf("DUT LAG %s member %s: LACP counters are nil", tc.aggID, dutPort.Name())
			continue
		}
		if counters.LacpErrors == nil {
			t.Errorf("DUT LAG %s member %s: lacp-errors is not populated", tc.aggID, dutPort.Name())
		} else if got := counters.GetLacpErrors(); got != 0 {
			t.Errorf("DUT LAG %s member %s: lacp-errors = %d, want 0", tc.aggID, dutPort.Name(), got)
		}
		if counters.LacpRxErrors == nil {
			t.Errorf("DUT LAG %s member %s: lacp-rx-errors is not populated", tc.aggID, dutPort.Name())
		} else if got := counters.GetLacpRxErrors(); got != 0 {
			t.Errorf("DUT LAG %s member %s: lacp-rx-errors = %d, want 0", tc.aggID, dutPort.Name(), got)
		}
		if counters.LacpUnknownErrors == nil {
			t.Errorf("DUT LAG %s member %s: lacp-unknown-errors is not populated", tc.aggID, dutPort.Name())
		} else if got := counters.GetLacpUnknownErrors(); got != 0 {
			t.Errorf("DUT LAG %s member %s: lacp-unknown-errors = %d, want 0", tc.aggID, dutPort.Name(), got)
		}
		if !deviations.LacpTxErrorsUnsupported(tc.dut) {
			if counters.LacpTxErrors == nil {
				t.Errorf("DUT LAG %s member %s: lacp-tx-errors is not populated", tc.aggID, dutPort.Name())
			} else if got := counters.GetLacpTxErrors(); got != 0 {
				t.Errorf("DUT LAG %s member %s: lacp-tx-errors = %d, want 0", tc.aggID, dutPort.Name(), got)
			}
		}
	}
}

func (tc *testCase) verifyAggID(t *testing.T, dp *ondatra.Port) {
	dip := gnmi.OC().Interface(dp.Name())
	di := gnmi.Get(t, tc.dut, dip.State())
	if lagID := di.GetEthernet().GetAggregateId(); lagID != tc.aggID {
		t.Errorf("%s LagID got %v, want %v", dp, lagID, tc.aggID)
	}
}

func (tc *testCase) verifyInterfaceDUT(t *testing.T, dp *ondatra.Port) {
	dip := gnmi.OC().Interface(dp.Name())
	di := gnmi.Get(t, tc.dut, dip.State())
	fptest.LogQuery(t, dp.String()+" before Await", dip.State(), di)

	if got := di.GetAdminStatus(); got != adminUp {
		t.Errorf("%s admin-status got %v, want %v", dp, got, adminUp)
	}

	// LAG members may fall behind, so wait for them to be up.
	gnmi.Await(t, tc.dut, dip.OperStatus().State(), 2*time.Minute, opUp)
}

func (tc *testCase) verifyDUT(t *testing.T) {
	// Wait for LAG negotiation and verify LAG type for the aggregate interface.
	gnmi.Await(t, tc.dut, gnmi.OC().Interface(tc.aggID).Type().State(), time.Minute, ieee8023adLag)

	for n, port := range tc.dutPorts {
		if n < 1 {
			// We designate port 0 as the source link, not part of LAG.
			t.Run(fmt.Sprintf("%s [source]", port.ID()), func(t *testing.T) {
				tc.verifyInterfaceDUT(t, port)
			})
			continue
		}
		t.Run(fmt.Sprintf("%s [member]", port.ID()), func(t *testing.T) {
			tc.verifyInterfaceDUT(t, port)
			tc.verifyAggID(t, port)
		})
	}
}

// verifyATE checks the telemetry against the parameters set by
// configureDUT().
func (tc *testCase) verifyATE(t *testing.T) {
	ap := tc.atePorts[0]
	// State for the interface.
	time.Sleep(3 * time.Second)
	otgutils.LogLAGMetrics(t, tc.ate.OTG(), tc.top)

	if tc.lagType == oc.IfAggregate_AggregationType_LACP {
		otgutils.LogLACPMetrics(t, tc.ate.OTG(), tc.top)
	}
	portMetrics := gnmi.Get(t, tc.ate.OTG(), gnmi.OTG().Port(ap.ID()).State())
	if portMetrics.GetLink() != otgtelemetry.Port_Link_UP {
		t.Errorf("%s oper-status got %v, want %v", ap.ID(), portMetrics.GetLink(), otgtelemetry.Port_Link_UP)
	}
	t.Logf("Checking if LAG is up on OTG")
	gnmi.Watch(t, tc.ate.OTG(), gnmi.OTG().Lag(ateDst.Name).OperStatus().State(), time.Minute, func(val *ygnmi.Value[otgtelemetry.E_Lag_OperStatus]) bool {
		state, present := val.Val()
		return present && state.String() == "UP"
	}).Await(t)

}

// setDutInterfaceWithState sets the admin state to a member of the lag
func (tc *testCase) setDutInterfaceWithState(t testing.TB, p *ondatra.Port, state bool) {
	dc := gnmi.OC()
	i := &oc.Interface{}
	i.Enabled = ygot.Bool(state)
	i.Type = ethernetCsmacd
	i.Name = ygot.String(p.Name())
	gnmi.Update(t, tc.dut, dc.Interface(p.Name()).Config(), i)
}

// sortPorts sorts the ports by the testbed port ID.
func sortPorts(ports []*ondatra.Port) []*ondatra.Port {
	sort.SliceStable(ports, func(i, j int) bool {
		return ports[i].ID() < ports[j].ID()
	})
	return ports
}

// incrementMAC increments the MAC by i. Returns error if the mac cannot be parsed or overflows the mac address space
func incrementMAC(mac string, i int) (string, error) {
	macAddr, err := net.ParseMAC(mac)
	if err != nil {
		return "", err
	}
	convMac := binary.BigEndian.Uint64(append([]byte{0, 0}, macAddr...))
	convMac = convMac + uint64(i)
	buf := new(bytes.Buffer)
	err = binary.Write(buf, binary.BigEndian, convMac)
	if err != nil {
		return "", err
	}
	newMac := net.HardwareAddr(buf.Bytes()[2:8])
	return newMac.String(), nil
}

func (tc *testCase) verifyMinLinks(t *testing.T) {
	totalPorts := len(tc.dutPorts)
	numLagPorts := totalPorts - 1
	minLinks := uint16(numLagPorts - 1)
	gnmi.Replace(t, tc.dut, gnmi.OC().Interface(tc.aggID).Aggregation().MinLinks().Config(), minLinks)

	tests := []struct {
		desc      string
		downCount int
		want      []oc.E_Interface_OperStatus
	}{
		{
			desc:      "MinLink + 1",
			downCount: 0,
			want:      []oc.E_Interface_OperStatus{opUp},
		},
		{
			desc:      "MinLink",
			downCount: 1,
			want:      []oc.E_Interface_OperStatus{opUp},
		},
		{
			desc:      "MinLink - 1",
			downCount: 2,
			want:      []oc.E_Interface_OperStatus{oc.Interface_OperStatus_LOWER_LAYER_DOWN, opDown},
		},
	}
	for _, tf := range tests {
		t.Run(tf.desc, func(t *testing.T) {
			for _, port := range tc.atePorts[1 : 1+tf.downCount] {
				dp := tc.dut.Port(t, port.ID())
				if deviations.ATEPortLinkStateOperationsUnsupported(tc.ate) {
					tc.setDutInterfaceWithState(t, dp, false)
					defer tc.setDutInterfaceWithState(t, dp, true)
				} else {
					portStateAction := gosnappi.NewControlState()
					portStateAction.Port().Link().SetPortNames([]string{port.ID()}).SetState(gosnappi.StatePortLinkState.DOWN)
					tc.ate.OTG().SetControlState(t, portStateAction)
					portStateAction.Port().Link().SetPortNames([]string{port.ID()}).SetState(gosnappi.StatePortLinkState.UP)
					defer tc.ate.OTG().SetControlState(t, portStateAction)
				}
				if tc.lagType == oc.IfAggregate_AggregationType_LACP {
					time.Sleep(3 * time.Second)
					otgutils.LogLACPMetrics(t, tc.ate.OTG(), tc.top)
					otgutils.LogLAGMetrics(t, tc.ate.OTG(), tc.top)

					t.Logf("Awaiting LAG DUT port: %v to stop collecting", dp)
					gnmi.WatchAll(t, tc.dut, gnmi.OC().Lacp().InterfaceAny().Member(dp.Name()).Collecting().State(), time.Minute, func(val *ygnmi.Value[bool]) bool {
						col, present := val.Val()
						return present && !col
					}).Await(t)
					t.Logf("Awaiting LAG DUT port: %v to stop distributing", dp)
					gnmi.WatchAll(t, tc.dut, gnmi.OC().Lacp().InterfaceAny().Member(dp.Name()).Distributing().State(), time.Minute, func(val *ygnmi.Value[bool]) bool {
						dist, present := val.Val()
						return present && !dist
					}).Await(t)

				}
			}
			opStatus, statusCheckResult := gnmi.Watch(t, tc.dut, gnmi.OC().Interface(tc.aggID).OperStatus().State(), 2*time.Minute, func(y *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
				opStatus, ok := y.Val()
				if !ok {
					return false
				}
				for _, expectedStatus := range tf.want {
					if opStatus == expectedStatus {
						return true
					}
				}
				return false
			}).Await(t)
			if !statusCheckResult {
				if opStatus != nil {
					if val, ok := opStatus.Val(); ok {
						t.Errorf("Check of OperStatus for Interface %s is failed, want: %v, got: %s", tc.aggID, tf.want, val.String())
					} else {
						t.Errorf("Check of OperStatus for Interface %s is failed, want: %v, got: <value not present>", tc.aggID, tf.want)
					}
				} else {
					t.Errorf("Check of OperStatus for Interface %s is failed, want: %v, got: <no telemetry received>", tc.aggID, tf.want)
				}
			}
		})
	}
}

func TestNegotiation(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	aggID := netutil.NextAggregateInterface(t, dut)

	lagTypes := []oc.E_IfAggregate_AggregationType{lagTypeSTATIC, lagTypeLACP}

	for _, lagType := range lagTypes {
		top := gosnappi.NewConfig()
		// Clean otg with an empty config
		ate.OTG().PushConfig(t, top)

		tc := &testCase{
			dut:     dut,
			ate:     ate,
			top:     top,
			lagType: lagType,

			dutPorts: sortPorts(dut.Ports()),
			atePorts: sortPorts(ate.Ports()),
			aggID:    aggID,
		}
		t.Run(fmt.Sprintf("LagType=%s", lagType), func(t *testing.T) {
			var aggregateCleared bool
			t.Cleanup(func() {
				if !aggregateCleared {
					tc.clearAggregate(t)
				}
			})
			tc.configureDUT(t)
			t.Run("VerifyDUT", tc.verifyDUT)

			tc.configureATE(t)
			t.Run("VerifyATE", tc.verifyATE)

			t.Run("VerifyLACPTelemetry", tc.verifyLACPTelemetry)

			t.Run("MinLinks", tc.verifyMinLinks)
			tc.clearAggregate(t)
			aggregateCleared = true
		})
	}
}
