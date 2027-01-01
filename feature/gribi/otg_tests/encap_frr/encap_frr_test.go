// Copyright 2024 Google LLC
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

package encap_frr_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	baseScenario "github.com/openconfig/featureprofiles/internal/encapfrr"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/vrfpolicy"
	spb "github.com/openconfig/gnoi/system"
	gribiclient "github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// 4-link testbed topology (TESTBED_DUT_ATE_4LINKS):
//
//	ATE port-1 <------> port-1 DUT  Bidirectional native L3 link (always UP):
//	                                - ATE -> DUT (Rx): test ingress (DSCP 10 -> ENCAP_TE_VRF_A)
//	                                - DUT <-> ATE (Tx/Rx): DEFAULT VRF IS-IS L2 + iBGP (203.0.113.10)
//	                                - DUT -> ATE (Tx): unencapsulated DEFAULT VRF decap fallback
//	DUT port-2..4 <---> port-2..4 ATE  Egress links with 8 pre-allocated (port, MAC) slots.
//
// Per-subtest NH#11..NH#16 bindings (baseScenario.ConfigureBaseGribiRoutes4Links):
//   - LayoutBaseline (Test-1..Test-7):
//     port2={NH#11:M1, NH#12:M2, NH#13:M3}, port3={NH#15:M1}, port4={NH#14:M1, NH#16:M2}
//   - LayoutPartialCumulative (monotonic 3->2->1, no flush):
//     port2={NH#11:M1}, port3={NH#12:M1, NH#16:M2}, port4={NH#13:M3, NH#14:M1, NH#15:M2}
//   - LayoutPartialToBackup (monotonic 3->1->0, no flush):
//     port2={NH#12:M2, NH#13:M3}, port3={NH#11:M1, NH#16:M2}, port4={NH#14:M1, NH#15:M2}
//   - LayoutBackupIndepA (T1 backup on port4, T2 decap on port1):
//     port2={NH#12:M2, NH#13:M3, NH#15:M1}, port3={NH#11:M1, NH#16:M2}, port4={NH#14:M1}
//   - LayoutBackupIndepB (T1 decap on port1, T2 backup on port4):
//     port2={NH#11:M1, NH#12:M2, NH#13:M3}, port3={NH#14:M2, NH#15:M1}, port4={NH#16:M2}

const (
	plenIPv4               = 30
	plenIPv6               = 126
	dscpEncapA1            = 10
	ipv4OuterSrcAddr       = "198.100.200.123"
	ipv4InnerDst           = "138.0.11.8"
	ipv4OuterDst333        = "192.58.200.7"
	noMatchEncapDest       = "20.0.0.1"
	niDecapTeVrf           = "DECAP_TE_VRF"
	niEncapTeVrfA          = "ENCAP_TE_VRF_A"
	niRepairVrf            = "REPAIR_VRF"
	tolerancePct           = 2
	tolerance              = 0.05
	encapFlow              = "encapFlow"
	noMatchEncapFlow       = "noMatchEncapFlow"
	correspondingHopLimit  = 64
	maskLen24              = "24"
	maskLen32              = "32"
	gribiIPv4EntryDefVRF1  = "192.0.2.101"
	gribiIPv4EntryDefVRF2  = "192.0.2.102"
	gribiIPv4EntryDefVRF3  = "192.0.2.103"
	gribiIPv4EntryDefVRF4  = "192.0.2.104"
	gribiIPv4EntryDefVRF5  = "192.0.2.105"
	niTEVRF111             = "TE_VRF_111"
	niTEVRF222             = "TE_VRF_222"
	ipv4OuterSrc111Addr    = "198.51.100.111"
	ipv4OuterSrc222Addr    = "198.51.100.222"
	gribiIPv4EntryVRF1111  = "203.0.113.1"
	gribiIPv4EntryVRF1112  = "203.0.113.2"
	gribiIPv4EntryVRF2221  = "203.0.113.100"
	gribiIPv4EntryVRF2222  = "203.0.113.101"
	gribiIPv4EntryEncapVRF = "138.0.11.0"

	dutAreaAddress = "49.0001"
	dutSysID       = "1920.0000.2001"
	otgSysID1      = "640000000001"
	isisInstance   = "DEFAULT"

	otgIsisPort1LoopV4 = "203.0.113.10"
	otgIsisPort1LoopV6 = "2001:db8::203:0:113:10"

	dutAS           = 65501
	peerGrpName1    = "BGP-PEER-GROUP1"
	otgBgp4PeerName = "port1.BGP4.peer"

	ateSrcPort       = "ate:port1"
	ateSrcPortMac    = "02:00:01:01:01:01"
	ateSrcNetName    = "srcnet"
	ateSrcNet        = "198.51.100.0"
	ateSrcNetCIDR    = "198.51.100.0/24"
	ateSrcNetFirstIP = "198.51.100.1"
	ateSrcNetCount   = 250
	ipOverIPProtocol = 4

	// Chassis reboot variables
	oneSecondInNanoSecond = 1e9
	rebootDelay           = 120
	rebootDelayMargin     = 10 * time.Second
	// Maximum reboot time is 900 seconds (15 minutes).
	maxRebootTime = 900
	// Maximum wait time for all components to be in responsive state
	maxCompWaitTime = 900
)

var (
	portsIPv4 = map[string]string{
		"dut:port1": "192.0.2.1",
		"ate:port1": "192.0.2.2",

		"dut:port2": "192.0.2.5",
		"ate:port2": "192.0.2.6",

		"dut:port3": "192.0.2.9",
		"ate:port3": "192.0.2.10",

		"dut:port4": "192.0.2.13",
		"ate:port4": "192.0.2.14",
	}
	portsIPv6 = map[string]string{
		"dut:port1": "2001:db8::192:0:2:1",
		"ate:port1": "2001:db8::192:0:2:2",

		"dut:port2": "2001:db8::192:0:2:5",
		"ate:port2": "2001:db8::192:0:2:6",

		"dut:port3": "2001:db8::192:0:2:9",
		"ate:port3": "2001:db8::192:0:2:a",

		"dut:port4": "2001:db8::192:0:2:d",
		"ate:port4": "2001:db8::192:0:2:e",
	}
	otgPortDevices []gosnappi.Device
	dutlo0Attrs    = attrs.Attributes{
		Desc:    "Loopback ip",
		IPv4:    "203.0.113.11",
		IPv6:    "2001:db8::203:0:113:1",
		IPv4Len: 32,
		IPv6Len: 128,
	}
	loopbackIntfName string
	atePortNamelist  []string
)

// awaitTimeout calls a fluent client Await, adding a timeout to the context.
func awaitTimeout(ctx context.Context, t testing.TB, c *fluent.GRIBIClient, timeout time.Duration) error {
	t.Helper()
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

type testArgs struct {
	client      *fluent.GRIBIClient
	dut         *ondatra.DUTDevice
	ate         *ondatra.ATEDevice
	otgConfig   gosnappi.Config
	electionID  gribi.Uint128
	otg         *otg.OTG
	flowStarted map[string]bool
	// fullBaselineDone records layouts already fully PCAP-verified in this run.
	fullBaselineDone map[baseScenario.Layout]bool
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

func sortPorts(ports []*ondatra.Port) []*ondatra.Port {
	sort.Slice(ports, func(i, j int) bool {
		idi, idj := ports[i].ID(), ports[j].ID()
		li, lj := len(idi), len(idj)
		if li == lj {
			return idi < idj
		}
		return li < lj // "port2" < "port10"
	})
	return ports
}

// dutInterface builds a DUT interface ygot struct for a given port
// according to portsIPv4.  Returns nil if the port has no IP address
// mapping.
func dutInterface(p *ondatra.Port, dut *ondatra.DUTDevice) *oc.Interface {
	id := fmt.Sprintf("%s:%s", p.Device().ID(), p.ID())
	i := &oc.Interface{
		Name:        ygot.String(p.Name()),
		Description: ygot.String(p.String()),
		Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
	}
	if deviations.InterfaceEnabled(dut) {
		i.Enabled = ygot.Bool(true)
	}

	ipv4, ok := portsIPv4[id]
	if !ok {
		return nil
	}
	ipv6, ok := portsIPv6[id]
	if !ok {
		return nil
	}
	s := i.GetOrCreateSubinterface(0)
	s4 := s.GetOrCreateIpv4()
	if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
		s4.Enabled = ygot.Bool(true)
	}

	a := s4.GetOrCreateAddress(ipv4)
	a.PrefixLength = ygot.Uint8(plenIPv4)
	s6 := s.GetOrCreateIpv6()
	if deviations.InterfaceEnabled(dut) {
		s6.Enabled = ygot.Bool(true)
	}
	a6 := s6.GetOrCreateAddress(ipv6)
	a6.PrefixLength = ygot.Uint8(plenIPv6)

	return i
}

// configureDUT configures all the interfaces on the DUT.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice, dutPortList []*ondatra.Port) {
	if deviations.VendorPreConfigRequired(dut) {
		cfgplugins.ConfigureDecapVrfSelection(t, dut)
	}

	dc := gnmi.OC()
	for _, dp := range dutPortList {

		if i := dutInterface(dp, dut); i != nil {
			gnmi.Replace(t, dut, dc.Interface(dp.Name()).Config(), i)
		} else {
			t.Fatalf("No address found for port %v", dp)
		}
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, dp := range dutPortList {
			fptest.AssignToNetworkInstance(t, dut, dp.Name(), deviations.DefaultNetworkInstance(dut), 0)
		}
	}
	if deviations.ExplicitPortSpeed(dut) {
		for _, dp := range dutPortList {
			fptest.SetPortSpeed(t, dp)
		}
	}

	var loSubif uint32
	loopbackIntfName, loSubif = baseScenario.ResolveOrCreateLoopback(t, dut, &dutlo0Attrs)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, loopbackIntfName, deviations.DefaultNetworkInstance(dut), loSubif)
	}
	if deviations.GRIBIMACOverrideWithStaticARP(dut) {
		baseScenario.StaticARPWithSpecificIP4Links(t, dut)
	}
}

// configureGribiRoute configures gRIBI routes for the requested 4-link layout.
func configureGribiRoute(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient, layout baseScenario.Layout) {
	t.Helper()

	baseScenario.ConfigureBaseGribiRoutes4Links(ctx, t, dut, client, layout)

	// Programming AFT entries for backup NHG
	startIdx := len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(2000).WithDecapsulateHeader(fluent.IPinIP).WithNextHopNetworkInstance(deviations.DefaultNetworkInstance(dut)),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(2000).AddNextHop(2000, 1),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program NH/NHG 2000 entries via client: %v", err)
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, nil); err != nil {
		t.Fatalf("NH/NHG 2000 programming failed: %v", err)
	}

	// Programming AFT entries for prefixes in TE_VRF_222
	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(3).WithIPAddress(gribiIPv4EntryDefVRF3),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(2).AddNextHop(3, 1).WithBackupNHG(2000),
		fluent.IPv4Entry().WithNetworkInstance(niTEVRF222).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryVRF2221+"/"+maskLen32).WithNextHopGroup(2),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(5).WithIPAddress(gribiIPv4EntryDefVRF5),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(4).AddNextHop(5, 1).WithBackupNHG(2000),
		fluent.IPv4Entry().WithNetworkInstance(niTEVRF222).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryVRF2222+"/"+maskLen32).WithNextHopGroup(4),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program TE_VRF_222 entries via client: %v", err)
	}

	teVRF222IPList := []string{gribiIPv4EntryVRF2221, gribiIPv4EntryVRF2222}
	teVRF222Wants := make([]*gribiclient.OpResult, 0, len(teVRF222IPList))
	for _, ip := range teVRF222IPList {
		teVRF222Wants = append(teVRF222Wants, fluent.OperationResult().
			WithIPv4Operation(ip+"/32").
			WithOperationType(constants.Add).
			WithProgrammingResult(baseScenario.WantGRIBIProgrammingResult(dut)).
			AsResult())
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, teVRF222Wants); err != nil {
		t.Fatalf("TE_VRF_222 programming failed: %v", err)
	}

	// Programming AFT entries for backup NHG
	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(1000).WithDecapsulateHeader(fluent.IPinIP).WithEncapsulateHeader(fluent.IPinIP).
			WithIPinIP(ipv4OuterSrc222Addr, gribiIPv4EntryVRF2221).
			WithNextHopNetworkInstance(niTEVRF222),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(1000).AddNextHop(1000, 1),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(1001).WithDecapsulateHeader(fluent.IPinIP).WithEncapsulateHeader(fluent.IPinIP).
			WithIPinIP(ipv4OuterSrc222Addr, gribiIPv4EntryVRF2222).
			WithNextHopNetworkInstance(niTEVRF222),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(1001).AddNextHop(1001, 1),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program NH/NHG 1000-1001 entries via client: %v", err)
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, nil); err != nil {
		t.Fatalf("NH/NHG 1000-1001 programming failed: %v", err)
	}

	// Programming AFT entries for prefixes in TE_VRF_111
	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(1).WithIPAddress(gribiIPv4EntryDefVRF1),
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(2).WithIPAddress(gribiIPv4EntryDefVRF2),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(1).AddNextHop(1, 1).AddNextHop(2, 3).WithBackupNHG(1000),
		fluent.IPv4Entry().WithNetworkInstance(niTEVRF111).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryVRF1111+"/"+maskLen32).WithNextHopGroup(1),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(4).WithIPAddress(gribiIPv4EntryDefVRF4),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(3).AddNextHop(4, 1).WithBackupNHG(1001),
		fluent.IPv4Entry().WithNetworkInstance(niTEVRF111).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryVRF1112+"/"+maskLen32).WithNextHopGroup(3),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program TE_VRF_111 entries via client: %v", err)
	}

	teVRF111IPList := []string{gribiIPv4EntryVRF1111, gribiIPv4EntryVRF1112}
	teVRF111Wants := make([]*gribiclient.OpResult, 0, len(teVRF111IPList))
	for _, ip := range teVRF111IPList {
		teVRF111Wants = append(teVRF111Wants, fluent.OperationResult().
			WithIPv4Operation(ip+"/32").
			WithOperationType(constants.Add).
			WithProgrammingResult(baseScenario.WantGRIBIProgrammingResult(dut)).
			AsResult())
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, teVRF111Wants); err != nil {
		t.Fatalf("TE_VRF_111 programming failed: %v", err)
	}

	// Programming AFT entries for prefixes in ENCAP_TE_VRF_A
	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(101).WithEncapsulateHeader(fluent.IPinIP).
			WithIPinIP(ipv4OuterSrc111Addr, gribiIPv4EntryVRF1111).
			WithNextHopNetworkInstance(niTEVRF111),

		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(102).WithEncapsulateHeader(fluent.IPinIP).
			WithIPinIP(ipv4OuterSrc111Addr, gribiIPv4EntryVRF1112).
			WithNextHopNetworkInstance(niTEVRF111),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(101).AddNextHop(101, 1).AddNextHop(102, 3),
		fluent.IPv4Entry().WithNetworkInstance(niEncapTeVrfA).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithPrefix(gribiIPv4EntryEncapVRF+"/"+maskLen24).WithNextHopGroup(101),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program ENCAP_TE_VRF_A entries via client: %v", err)
	}

	encapWant := []*gribiclient.OpResult{
		fluent.OperationResult().
			WithIPv4Operation(gribiIPv4EntryEncapVRF + "/24").
			WithOperationType(constants.Add).
			WithProgrammingResult(baseScenario.WantGRIBIProgrammingResult(dut)).
			AsResult(),
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, encapWant); err != nil {
		t.Fatalf("ENCAP_TE_VRF_A programming failed: %v", err)
	}

	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(1003).WithNextHopNetworkInstance(deviations.DefaultNetworkInstance(dut)),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(1003).AddNextHop(1003, 1),
		fluent.IPv4Entry().WithNetworkInstance(niEncapTeVrfA).
			WithPrefix("0.0.0.0/0").WithNextHopGroup(1003).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)),
	)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Could not program ENCAP_TE_VRF_A default route via client: %v", err)
	}
	defaultWant := []*gribiclient.OpResult{
		fluent.OperationResult().
			WithIPv4Operation("0.0.0.0/0").
			WithOperationType(constants.Add).
			WithProgrammingResult(baseScenario.WantGRIBIProgrammingResult(dut)).
			AsResult(),
	}
	if err := baseScenario.CheckNewGRIBIResults(client.Results(t), startIdx, defaultWant); err != nil {
		t.Fatalf("ENCAP_TE_VRF_A default route programming failed: %v", err)
	}

}

func configureISIS(t *testing.T, dut *ondatra.DUTDevice, intfName, dutAreaAddress, dutSysID string) {
	t.Helper()
	d := &oc.Root{}
	dutConfIsisPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
	netInstance := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	prot := netInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance)
	prot.Enabled = ygot.Bool(true)
	isis := prot.GetOrCreateIsis()
	globalISIS := isis.GetOrCreateGlobal()
	globalISIS.LevelCapability = oc.Isis_LevelType_LEVEL_2
	globalISIS.Net = []string{fmt.Sprintf("%v.%v.00", dutAreaAddress, dutSysID)}
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	if deviations.ISISInstanceEnabledRequired(dut) {
		globalISIS.Instance = ygot.String(isisInstance)
	}
	isisLevel2 := isis.GetOrCreateLevel(2)
	isisLevel2.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC
	if deviations.ISISLevelEnabled(dut) {
		isisLevel2.Enabled = ygot.Bool(true)
	}

	if deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut) {
		intfName = intfName + ".0"
	}

	isisIntf := isis.GetOrCreateInterface(intfName)
	isisIntf.Enabled = ygot.Bool(true)
	isisIntf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
	isisIntfLevel := isisIntf.GetOrCreateLevel(2)
	isisIntfLevel.Enabled = ygot.Bool(true)
	isisIntfLevelAfi := isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST)
	isisIntfLevelAfi.Metric = ygot.Uint32(200)
	if deviations.ISISInterfaceAfiUnsupported(dut) {
		isisIntf.Af = nil
	}
	if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
		isisIntfLevelAfi.Enabled = nil
	}
	configureISISIPv6(dut, globalISIS, isisIntfLevel)

	gnmi.Replace(t, dut, dutConfIsisPath.Config(), prot)
}

func bgpCreateNbr(localAs uint32, dut *ondatra.DUTDevice) *oc.NetworkInstance_Protocol {
	dutOcRoot := &oc.Root{}
	ni1 := dutOcRoot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	niProto := ni1.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	bgp := niProto.GetOrCreateBgp()

	global := bgp.GetOrCreateGlobal()
	global.RouterId = ygot.String(dutlo0Attrs.IPv4)
	global.As = ygot.Uint32(localAs)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST).Enabled = ygot.Bool(true)
	global.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST).Enabled = ygot.Bool(true)
	pg1 := bgp.GetOrCreatePeerGroup(peerGrpName1)
	pg1.PeerAs = ygot.Uint32(localAs)

	bgpNbr := bgp.GetOrCreateNeighbor(otgIsisPort1LoopV4)
	bgpNbr.PeerGroup = ygot.String(peerGrpName1)
	bgpNbr.PeerAs = ygot.Uint32(localAs)
	bgpNbr.Enabled = ygot.Bool(true)
	bgpNbrT := bgpNbr.GetOrCreateTransport()
	localAddressLeaf := dutlo0Attrs.IPv4
	if deviations.UseInterfaceNameForIBGPNeighborTransportIpv4LocalAddress(dut) {
		localAddressLeaf = loopbackIntfName
	}
	bgpNbrT.LocalAddress = ygot.String(localAddressLeaf)
	af4 := bgpNbr.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	af4.Enabled = ygot.Bool(true)
	af6 := bgpNbr.GetOrCreateAfiSafi(oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	af6.Enabled = ygot.Bool(true)

	return niProto
}

func verifyISISTelemetry(t *testing.T, dut *ondatra.DUTDevice, dutIntf string) {
	t.Helper()
	statePath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isisInstance).Isis()
	if deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut) {
		dutIntf = dutIntf + ".0"
	}
	nbrPath := statePath.Interface(dutIntf)
	query := nbrPath.LevelAny().AdjacencyAny().AdjacencyState().State()
	_, ok := gnmi.WatchAll(t, dut, query, time.Minute, func(val *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
		state, present := val.Val()
		return present && state == oc.Isis_IsisInterfaceAdjState_UP
	}).Await(t)
	if !ok {
		t.Logf("IS-IS state on %v has no adjacencies", dutIntf)
		t.Fatal("No IS-IS adjacencies reported.")
	}
}

func verifyBgpTelemetry(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Logf("Verifying BGP state.")
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()

	nbrPath := bgpPath.Neighbor(otgIsisPort1LoopV4)
	// Get BGP adjacency state.
	t.Logf("Waiting for BGP neighbor to establish...")
	var status *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]
	status, ok := gnmi.Watch(t, dut, nbrPath.SessionState().State(), time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
		state, ok := val.Val()
		return ok && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
	}).Await(t)
	if !ok {
		fptest.LogQuery(t, "BGP reported state", nbrPath.State(), gnmi.Get(t, dut, nbrPath.State()))
		t.Fatal("No BGP neighbor formed")
	}
	state, _ := status.Val()
	t.Logf("BGP adjacency for %s: %v", otgIsisPort1LoopV4, state)
	if want := oc.Bgp_Neighbor_SessionState_ESTABLISHED; state != want {
		t.Errorf("BGP peer %s status got %d, want %d", otgIsisPort1LoopV4, state, want)
	}
	if err := baseScenario.AwaitDefaultVRFIPv4Routes(t, dut, []string{ipv4InnerDst + "/32", noMatchEncapDest + "/32"}); err != nil {
		t.Fatalf("Default VRF BGP routes unavailable: %v", err)
	}
}

func verifyOTGBgpTelemetry(t *testing.T, otgDev *otg.OTG) {
	t.Helper()
	t.Logf("Waiting for OTG BGP peer %s to establish...", otgBgp4PeerName)
	peerPath := gnmi.OTG().BgpPeer(otgBgp4PeerName).SessionState().State()
	lastVal, ok := gnmi.Watch(t, otgDev, peerPath, 2*time.Minute, func(val *ygnmi.Value[otgtelemetry.E_BgpPeer_SessionState]) bool {
		state, present := val.Val()
		return present && state == otgtelemetry.BgpPeer_SessionState_ESTABLISHED
	}).Await(t)
	if !ok {
		var got otgtelemetry.E_BgpPeer_SessionState
		if lastVal != nil {
			got, _ = lastVal.Val()
		}
		t.Fatalf("OTG BGP peer %s did not reach ESTABLISHED (last state: %v)", otgBgp4PeerName, got)
	}
	t.Logf("OTG BGP peer %s: ESTABLISHED", otgBgp4PeerName)
}

// configureOTG configures the topology of the ATE.
func configureOTG(t *testing.T, dut *ondatra.DUTDevice, dutPorts []*ondatra.Port, otg *otg.OTG, atePorts []*ondatra.Port) gosnappi.Config {
	t.Helper()
	atePortNamelist = nil
	otgPortDevices = nil
	config := gosnappi.NewConfig()
	pmd100GFRPorts := []string{}
	for i, ap := range atePorts {
		if ap.PMD() == ondatra.PMD100GBASEFR {
			pmd100GFRPorts = append(pmd100GFRPorts, ap.ID())
		}
		// DUT and ATE ports are connected by the same names.
		dutid := fmt.Sprintf("dut:%s", ap.ID())
		ateid := fmt.Sprintf("ate:%s", ap.ID())

		port := config.Ports().Add().SetName(ap.ID())
		atePortNamelist = append(atePortNamelist, port.Name())
		portName := fmt.Sprintf("ate%s", strings.ToUpper(string(ap.ID()[0]))+string(ap.ID()[1:]))
		dev := config.Devices().Add().SetName(portName)
		macAddress, _ := incrementMAC(ateSrcPortMac, i)
		eth := dev.Ethernets().Add().SetName(portName + ".Eth").SetMac(macAddress)
		eth.Connection().SetPortName(port.Name())
		eth.Ipv4Addresses().Add().SetName(portName + ".IPv4").
			SetAddress(portsIPv4[ateid]).SetGateway(portsIPv4[dutid]).
			SetPrefix(plenIPv4)
		eth.Ipv6Addresses().Add().SetName(portName + ".IPv6").
			SetAddress(portsIPv6[ateid]).SetGateway(portsIPv6[dutid]).
			SetPrefix(plenIPv6)

		otgPortDevices = append(otgPortDevices, dev)
		if ap.ID() == "port1" {
			iDut1LoopV4 := dev.Ipv4Loopbacks().Add().SetName("Port1LoopV4").SetEthName(eth.Name())
			iDut1LoopV4.SetAddress(otgIsisPort1LoopV4)
			iDut1LoopV6 := dev.Ipv6Loopbacks().Add().SetName("Port1LoopV6").SetEthName(eth.Name())
			iDut1LoopV6.SetAddress(otgIsisPort1LoopV6)
			isisDut := dev.Isis().SetName("ISIS1").SetSystemId(otgSysID1)
			isisDut.Basic().SetIpv4TeRouterId(portsIPv4[ateid]).SetHostname(isisDut.Name()).SetLearnedLspFilter(true)
			isisDut.Interfaces().Add().SetEthName(dev.Ethernets().Items()[0].Name()).
				SetName("devIsisInt1").
				SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_2).
				SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT)

			// Advertise OTG Port1 loopback address via IS-IS on the bidirectional link.
			isisPort1V4 := dev.Isis().V4Routes().Add().SetName("ISISPort1V4").SetLinkMetric(10)
			isisPort1V4.Addresses().Add().SetAddress(otgIsisPort1LoopV4).SetPrefix(32)
			isisPort1V6 := dev.Isis().V6Routes().Add().SetName("ISISPort1V6").SetLinkMetric(10)
			isisPort1V6.Addresses().Add().SetAddress(otgIsisPort1LoopV6).SetPrefix(uint32(128))
			iDutBgp := dev.Bgp().SetRouterId(otgIsisPort1LoopV4)
			iDutBgp4Peer := iDutBgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1LoopV4.Name()).Peers().Add().SetName(otgBgp4PeerName)
			iDutBgp4Peer.SetPeerAddress(dutlo0Attrs.IPv4).SetAsNumber(dutAS).SetAsType(gosnappi.BgpV4PeerAsType.IBGP)
			iDutBgp4Peer.Capability().SetIpv4Unicast(true).SetIpv6Unicast(true)
			iDutBgp4Peer.LearnedInformationFilter().SetUnicastIpv4Prefix(true).SetUnicastIpv6Prefix(true)

			bgpNeti1Bgp4PeerRoutes := iDutBgp4Peer.V4Routes().Add().SetName(port.Name() + ".BGP4.Route")
			bgpNeti1Bgp4PeerRoutes.SetNextHopIpv4Address(otgIsisPort1LoopV4).
				SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
				SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL).
				Advanced().SetLocalPreference(100).SetIncludeLocalPreference(true)
			bgpNeti1Bgp4PeerRoutes.Addresses().Add().SetAddress(ipv4InnerDst).SetPrefix(32).
				SetCount(1).SetStep(1)
			bgpNeti1Bgp4PeerRoutes.Addresses().Add().SetAddress(noMatchEncapDest).SetPrefix(32).
				SetCount(1).SetStep(1)
			addOTGBGPV6Routes(port.Name(), iDutBgp4Peer)
		}
	}
	config.Captures().Add().SetName("packetCapture").
		SetPortNames(atePortNamelist).
		SetFormat(gosnappi.CaptureFormat.PCAP)

	// Disable FEC for 100G-FR ports because Novus does not support it.
	if len(pmd100GFRPorts) > 0 {
		l1Settings := config.Layer1().Add().SetName("L1").SetPortNames(pmd100GFRPorts)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		autoNegotiate := l1Settings.AutoNegotiation()
		autoNegotiate.SetRsFec(false)
	}

	setEncapFlows(config)
	ttlFlowsAdded := false
	if dutPort1MAC := lookupDUTPortMAC(t, dut, "port1"); dutPort1MAC != "" {
		addTTLFlows(config, dutPort1MAC)
		ttlFlowsAdded = true
	}

	otg.PushConfig(t, config)
	otg.StartProtocols(t)
	allPortsUp := true
	for _, dp := range dutPorts {
		if got, ok := baseScenario.AwaitPortOperStatus(t, dut, dp.ID(), dp.Name(), oc.Interface_OperStatus_UP); !ok {
			t.Errorf("Get(DUT %v oper status before WaitForARP): got %v, want %v", dp.ID(), got, oc.Interface_OperStatus_UP)
			allPortsUp = false
		}
	}
	if !allPortsUp {
		t.Fatalf("DUT ports failed to reach OperStatus UP before WaitForARP")
	}
	otgutils.WaitForARP(t, otg, config, "IPv4")
	if !ttlFlowsAdded {
		dutPort1MAC := lookupOTGPort1GatewayMAC(t, otg)
		addTTLFlows(config, dutPort1MAC)
		otg.PushConfig(t, config)
		otg.StartProtocols(t)
		for _, dp := range dutPorts {
			if got, ok := baseScenario.AwaitPortOperStatus(t, dut, dp.ID(), dp.Name(), oc.Interface_OperStatus_UP); !ok {
				t.Fatalf("Get(DUT %v oper status after TTL flow push): got %v, want %v", dp.ID(), got, oc.Interface_OperStatus_UP)
			}
		}
		otgutils.WaitForARP(t, otg, config, "IPv4")
	}
	pb, _ := config.Marshal().ToProto()
	t.Log(pb.GetCaptures())
	return config
}

func addEncapFlow(config gosnappi.Config, name, trafficDestIP string) {
	flow1 := gosnappi.NewFlow().SetName(name)
	flow1.Metrics().SetEnable(true)
	flow1.TxRx().Device().
		SetTxNames([]string{otgPortDevices[0].Name() + ".IPv4"}).
		SetRxNames([]string{
			otgPortDevices[1].Name() + ".IPv4",
			otgPortDevices[2].Name() + ".IPv4",
			otgPortDevices[3].Name() + ".IPv4",
		})
	flow1.Size().SetFixed(128)
	flow1.Rate().SetPps(1000)
	flow1.Duration().Continuous()
	ethHeader1 := flow1.Packet().Add().Ethernet()
	ethHeader1.Src().SetValue(ateSrcPortMac)
	IPHeader := flow1.Packet().Add().Ipv4()
	IPHeader.Src().Increment().SetCount(1000).SetStep("0.0.0.1").SetStart(ipv4OuterSrcAddr)
	IPHeader.Dst().SetValue(trafficDestIP)
	IPHeader.Priority().Dscp().Phb().SetValue(dscpEncapA1)
	UDPHeader := flow1.Packet().Add().Udp()
	UDPHeader.DstPort().Increment().SetStart(1).SetCount(50000).SetStep(1)
	UDPHeader.SrcPort().Increment().SetStart(1).SetCount(50000).SetStep(1)

	config.Flows().Append(flow1)
}

func setEncapFlows(config gosnappi.Config) {
	config.Flows().Clear()
	addEncapFlow(config, encapFlow, ipv4InnerDst)
	addEncapFlow(config, noMatchEncapFlow, noMatchEncapDest)
}

func flowNameForDest(t *testing.T, trafficDestIP string) string {
	t.Helper()
	switch trafficDestIP {
	case ipv4InnerDst:
		return encapFlow
	case noMatchEncapDest:
		return noMatchEncapFlow
	default:
		t.Fatalf("Unknown traffic destination IP %q", trafficDestIP)
		return ""
	}
}

func sendTraffic(t *testing.T, args *testArgs, flowName string) (baseScenario.TrafficCounters, baseScenario.TrafficCounters, error) {
	t.Helper()
	// Keep parity with otg.StartTraffic's pre-transmit settling delay.
	time.Sleep(2 * time.Second)
	allowMissingFlow := !args.flowStarted[flowName]
	before, err := baseScenario.ReadTrafficCounters(t, args.otg, flowName, atePortNamelist, allowMissingFlow, 3)
	if err != nil {
		return before, baseScenario.TrafficCounters{}, fmt.Errorf("pre-burst counters: %w", err)
	}
	t.Logf("Starting traffic on flow %s", flowName)
	startState := gosnappi.NewControlState()
	startState.Traffic().FlowTransmit().SetFlowNames([]string{flowName}).SetState(gosnappi.StateTrafficFlowTransmitState.START)
	args.otg.SetControlState(t, startState)
	args.flowStarted[flowName] = true
	stopped := false
	stopTraffic := func() {
		if stopped {
			return
		}
		stopped = true
		t.Logf("Stopping traffic on flow %s", flowName)
		stopState := gosnappi.NewControlState()
		stopState.Traffic().FlowTransmit().SetFlowNames([]string{flowName}).SetState(gosnappi.StateTrafficFlowTransmitState.STOP)
		args.otg.SetControlState(t, stopState)
	}
	defer stopTraffic()
	time.Sleep(2 * time.Second)
	mid, err := baseScenario.ReadTrafficCounters(t, args.otg, flowName, atePortNamelist, false, 3)
	if err != nil {
		return before, mid, fmt.Errorf("mid-burst counters: %w", err)
	}
	time.Sleep(4 * time.Second)
	stopTraffic()
	return before, mid, nil
}

func captureAndVerifyTraffic(t *testing.T, args *testArgs, flowName string, exp baseScenario.StepExpectation) {
	t.Helper()
	filter := baseScenario.CaptureFilter{
		IgnoreSrcMAC: ateSrcPortMac,
		IgnorePeerIP: otgIsisPort1LoopV4,
	}
	for _, capturePort := range exp.CapturePorts {
		cs := gosnappi.NewControlState()
		cs.Port().Capture().SetPortNames([]string{capturePort}).SetState(gosnappi.StatePortCaptureState.START)
		args.otg.SetControlState(t, cs)
		t.Cleanup(func() {
			otgutils.StopCapture(t, args.otg, cs)
		})

		before, mid, err := sendTraffic(t, args, flowName)
		if err != nil {
			otgutils.StopCapture(t, args.otg, cs)
			t.Errorf("Traffic counter measurement failed for %s (%s capture): %v", flowName, capturePort, err)
			continue
		}
		waitForTrafficMetricsReady(t, args.otg, flowName, atePortNamelist, metricsSettleTimeout)
		// Stop the capture only after counters settle so drained packets are
		// included in the PCAP.
		otgutils.StopCapture(t, args.otg, cs)

		check, ok := exp.PortChecks[capturePort]
		if !ok {
			t.Errorf("No PCAP check configured for capture port %s", capturePort)
			continue
		}
		pcapBytes := args.otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(capturePort))
		matchedPkts, pcapErr := baseScenario.ValidatePortCapture(pcapBytes, check, filter, tolerance)
		if pcapErr != nil {
			t.Errorf("PCAP validation failed on %s: %v", capturePort, pcapErr)
		}

		after, err := baseScenario.ReadTrafficCounters(t, args.otg, flowName, atePortNamelist, false, 3)
		if err != nil {
			t.Errorf("Post-burst counter measurement failed for %s (%s capture): %v", flowName, capturePort, err)
		} else {
			burst := baseScenario.BurstCounters(before, mid, after)
			t.Logf("Port InFrames [port1..port4] (%s capture): %v (flow %s burst tx=%d rx=%d matched=%d)", capturePort, burst.PortInFrames, flowName, burst.Tx, burst.Rx, matchedPkts)
			verifyTrafficMetrics(t, flowName, capturePort, burst, exp, matchedPkts, pcapErr == nil)
		}
	}
}

func verifyTrafficMetrics(t *testing.T, flowName, capturePort string, burst baseScenario.TrafficCounters, exp baseScenario.StepExpectation, matchedPkts uint64, pcapOK bool) {
	t.Helper()
	if burst.Tx == 0 {
		t.Errorf("Traffic validation failed: burst tx=0 for flow %s (portInFrames=%v)", flowName, burst.PortInFrames)
		return
	}
	loadBalancePercent := exp.LoadBalancePercent
	maxLossPct := float64(tolerancePct) + 0.99
	if loadBalancePercent[0] > 0 {
		// port1 is excluded from OTG flow RxNames because it is also the Tx port.
		// Verify fallback loss on the port1 capture using PCAP-matched test packets
		// (excluding BGP/IS-IS/ARP/LLDP control-plane frames) plus flow Rx on ports 2-4.
		if capturePort == atePortNamelist[0] {
			if pcapOK {
				lossPct, err := baseScenario.ValidateFallbackLoss(burst.Tx, burst.Rx, matchedPkts, maxLossPct, maxLossPct)
				t.Logf("Fallback traffic accounting for flow %s: flowTx=%d flowRx=%d port1Matched=%d totalRx=%d lossPct=%.2f%%",
					flowName, burst.Tx, burst.Rx, matchedPkts, burst.Rx+matchedPkts, lossPct)
				if err != nil {
					t.Errorf("%v (portInFrames=%v)", err, burst.PortInFrames)
				}
			}
		} else {
			// Non-port1 capture bursts cannot account port1 fallback packets
			// exactly; apply a one-sided InFrames floor to still catch large loss.
			if burst.Rx > burst.Tx {
				t.Errorf("Traffic validation anomaly for flow %s: burst rx=%d > tx=%d", flowName, burst.Rx, burst.Tx)
			}
			if err := baseScenario.ValidateMinInFrames(burst.Tx, burst.PortInFrames, maxLossPct); err != nil {
				t.Errorf("Flow %s (%s capture): %v", flowName, capturePort, err)
			}
		}
	} else {
		if burst.Rx > burst.Tx {
			t.Errorf("Traffic validation anomaly for flow %s: burst rx=%d > tx=%d", flowName, burst.Rx, burst.Tx)
		} else {
			lossPct := float64(burst.Tx-burst.Rx) * 100.0 / float64(burst.Tx)
			t.Logf("Flow %s burst loss: %.2f%% (tx=%d rx=%d)", flowName, lossPct, burst.Tx, burst.Rx)
			if lossPct > maxLossPct+0.01 {
				t.Errorf("Flow %s burst loss got %.2f%%, want <= %.2f%% (tx=%d rx=%d)", flowName, lossPct, maxLossPct, burst.Tx, burst.Rx)
			}
		}
	}
	distTol := tolerance
	if exp.Tolerance > 0 {
		distTol = exp.Tolerance
	}
	t.Log("Verify packet load balancing as per the programmed weight")
	gotWeights, err := baseScenario.ValidateTrafficDistribution(burst.PortInFrames, loadBalancePercent, distTol)
	t.Log("got ratio [port1..port4]:", gotWeights)
	t.Log("want ratio [port1..port4]:", loadBalancePercent)
	if err != nil {
		t.Errorf("Traffic distribution check failed: %v", err)
	}
}

// metricsSettleTimeout bounds how long a burst may take to drain. A healthy
// burst settles in 2-3 seconds, so a stuck counter fails the burst quickly
// instead of holding the run.
const metricsSettleTimeout = 20 * time.Second

// waitForTrafficMetricsReady waits until the flow TX/RX counters stop changing
// and every port InFrames counter grows by no more than background
// control-plane frames, or fails after timeout with the counter that is still
// moving.
func waitForTrafficMetricsReady(t *testing.T, otgDev *otg.OTG, flowName string, portNames []string, timeout time.Duration) {
	t.Helper()
	const pollInterval = time.Second
	const stableReads = 2 // Require N consecutive settled reads to reduce jitter.

	deadline := time.Now().Add(timeout)
	var (
		prev       baseScenario.TrafficCounters
		havePrev   bool
		stableCnt  int
		last       baseScenario.TrafficCounters
		lastReason = "no complete counter read"
	)

	for time.Now().Before(deadline) {
		fc, flowOK := gnmi.Lookup(t, otgDev, gnmi.OTG().Flow(flowName).Counters().State()).Val()
		ports := make([]uint64, len(portNames))
		allPortsOK := true
		for i, p := range portNames {
			in, ok := gnmi.Lookup(t, otgDev, gnmi.OTG().Port(p).Counters().InFrames().State()).Val()
			if !ok {
				allPortsOK = false
				continue
			}
			ports[i] = in
		}
		if !flowOK || fc == nil || !allPortsOK {
			stableCnt = 0
			havePrev = false
			lastReason = "flow or port counters missing"
			time.Sleep(pollInterval)
			continue
		}
		cur := baseScenario.TrafficCounters{Tx: fc.GetOutPkts(), Rx: fc.GetInPkts(), PortInFrames: ports}
		last = cur

		if havePrev {
			if ok, reason := baseScenario.MetricsSettled(prev, cur, baseScenario.MaxControlPlaneFramesPerPoll); ok {
				stableCnt++
				if stableCnt >= stableReads {
					t.Logf("Flow %q and port metrics settled: tx=%d rx=%d portInFrames=%v", flowName, cur.Tx, cur.Rx, cur.PortInFrames)
					return
				}
			} else {
				stableCnt = 0
				lastReason = reason
			}
		}

		prev = cur
		havePrev = true
		time.Sleep(pollInterval)
	}

	t.Fatalf("Flow %q / port metrics did not settle within %s: %s (ports %v, last tx=%d rx=%d portInFrames=%v)", flowName, timeout, lastReason, portNames, last.Tx, last.Rx, last.PortInFrames)
}

func verifyPortStatus(t *testing.T, args *testArgs, portList []string, portStatus bool) bool {
	t.Helper()
	wantStatus := oc.Interface_OperStatus_UP
	if !portStatus {
		wantStatus = oc.Interface_OperStatus_DOWN
	}
	allOK := true
	for _, port := range portList {
		p := args.dut.Port(t, port)
		if got, ok := baseScenario.AwaitPortOperStatus(t, args.dut, port, p.Name(), wantStatus); !ok {
			t.Errorf("Get(DUT %v oper status): got %v, want %v", port, got, wantStatus)
			allOK = false
		}
	}
	return allOK
}

// setDUTInterfaceState sets the admin state on the dut interface
func setDUTInterfaceWithState(t testing.TB, dut *ondatra.DUTDevice, p *ondatra.Port, state bool) {
	dc := gnmi.OC()
	i := &oc.Interface{}
	i.Enabled = ygot.Bool(state)
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	i.Name = ygot.String(p.Name())
	gnmi.Update(t, dut, dc.Interface(p.Name()).Config(), i)
}

func portState(t *testing.T, args *testArgs, portList []string, portEnabled bool) {
	t.Logf("Change port enable state to %t", portEnabled)
	if deviations.ATEPortLinkStateOperationsUnsupported(args.ate) {
		for _, port := range portList {
			p := args.dut.Port(t, port)
			if portEnabled {
				setDUTInterfaceWithState(t, args.dut, p, true)
			} else {
				setDUTInterfaceWithState(t, args.dut, p, false)
			}
		}
	} else {
		var portNames []string
		for _, p := range portList {
			portNames = append(portNames, args.ate.Port(t, p).ID())
		}
		portStateAction := gosnappi.NewControlState()
		if portEnabled {
			portStateAction.Port().Link().SetPortNames(portNames).SetState(gosnappi.StatePortLinkState.UP)
		} else {
			portStateAction.Port().Link().SetPortNames(portNames).SetState(gosnappi.StatePortLinkState.DOWN)
		}
		args.ate.OTG().SetControlState(t, portStateAction)
	}
}

func FetchUniqueItems(t *testing.T, s []string) []string {
	itemExisted := make(map[string]bool)
	var uniqueList []string
	for _, item := range s {
		if _, ok := itemExisted[item]; !ok {
			itemExisted[item] = true
			uniqueList = append(uniqueList, item)
		} else {
			t.Logf("Detected duplicated item: %v", item)
		}
	}
	return uniqueList
}

func ChassisReboot(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	cases := []struct {
		desc          string
		rebootRequest *spb.RebootRequest
	}{
		{
			desc: "Reboot chassis with delay",
			rebootRequest: &spb.RebootRequest{
				Method:  spb.RebootMethod_COLD,
				Delay:   rebootDelay * oneSecondInNanoSecond,
				Message: "Reboot chassis with delay",
				Force:   true,
			}},
	}

	versions := gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().SoftwareVersion().State())
	expectedVersion := FetchUniqueItems(t, versions)
	sort.Strings(expectedVersion)
	t.Logf("DUT software version: %v", expectedVersion)

	preRebootCompStatus := gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().OperStatus().State())
	t.Logf("DUT components status pre reboot: %v", preRebootCompStatus)

	preRebootCompDebug := gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State())
	preCompMatrix := []string{}
	for _, preComp := range preRebootCompDebug {
		if preComp.GetOperStatus() != oc.PlatformTypes_COMPONENT_OPER_STATUS_UNSET {
			preCompMatrix = append(preCompMatrix, preComp.GetName()+":"+preComp.GetOperStatus().String())
		}
	}
	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Logf("Starting reboot: %v", tc.desc)
			gnoiClient, err := dut.RawAPIs().BindingDUT().DialGNOI(context.Background())
			if err != nil {
				t.Fatalf("Error dialing gNOI: %v", err)
			}
			bootTimeBeforeReboot := gnmi.Get(t, dut, gnmi.OC().System().BootTime().State())
			t.Logf("DUT boot time before reboot: %v", bootTimeBeforeReboot)
			prevTime, err := time.Parse(time.RFC3339, gnmi.Get(t, dut, gnmi.OC().System().CurrentDatetime().State()))
			if err != nil {
				t.Fatalf("Failed parsing current-datetime: %s", err)
			}
			start := time.Now()

			t.Logf("Send reboot request: %v", tc.rebootRequest)
			rebootResponse, err := gnoiClient.System().Reboot(context.Background(), tc.rebootRequest)
			defer gnoiClient.System().CancelReboot(context.Background(), &spb.CancelRebootRequest{})
			t.Logf("Got reboot response: %v, err: %v", rebootResponse, err)
			if err != nil {
				t.Fatalf("Failed to reboot chassis with unexpected err: %v", err)
			}

			if tc.rebootRequest.GetDelay() > 1 {
				rebootDelayDuration := time.Duration(rebootDelay) * time.Second
				t.Logf("Validating DUT remains reachable for at least %v", rebootDelayDuration)
				for {
					time.Sleep(10 * time.Second)
					elapsed := time.Since(start)
					t.Logf("Time elapsed %v since reboot was requested.", elapsed)
					// Exit with a safety margin before rebootDelay to avoid issuing an
					// unbounded gnmi.Get right as the chassis halts.
					if elapsed+rebootDelayMargin > rebootDelayDuration {
						t.Logf("Time elapsed %v approaching %v reboot delay; exiting reachability loop", elapsed, rebootDelayDuration)
						break
					}
					latestTime, err := time.Parse(time.RFC3339, gnmi.Get(t, dut, gnmi.OC().System().CurrentDatetime().State()))
					if err != nil {
						t.Fatalf("Failed parsing current-datetime: %s", err)
					}
					if latestTime.Before(prevTime) || latestTime.Equal(prevTime) {
						t.Errorf("Get latest system time: got %v, want newer time than %v", latestTime, prevTime)
					}
					prevTime = latestTime
				}
			}

			startReboot := time.Now()
			t.Logf("Wait for DUT to boot up by polling the telemetry output.")
			for {
				var currentTime string
				t.Logf("Time elapsed %.2f seconds since reboot started.", time.Since(startReboot).Seconds())
				time.Sleep(30 * time.Second)
				if errMsg := testt.CaptureFatal(t, func(t testing.TB) {
					currentTime = gnmi.Get(t, dut, gnmi.OC().System().CurrentDatetime().State())
				}); errMsg != nil {
					t.Logf("Got testt.CaptureFatal errMsg: %s, keep polling ...", *errMsg)
				} else {
					t.Logf("Device rebooted successfully with received time: %v", currentTime)
					break
				}

				if elapsed, maxWait := time.Since(startReboot), time.Duration(maxRebootTime)*time.Second; elapsed > maxWait {
					t.Fatalf("Check boot time: got %v, want < %v", elapsed, maxWait)
				}
			}
			t.Logf("Device boot time: %.2f seconds", time.Since(startReboot).Seconds())

			bootTimeAfterReboot := gnmi.Get(t, dut, gnmi.OC().System().BootTime().State())
			t.Logf("DUT boot time after reboot: %v", bootTimeAfterReboot)
			if bootTimeAfterReboot <= bootTimeBeforeReboot {
				t.Errorf("Get boot time: got %v, want > %v", bootTimeAfterReboot, bootTimeBeforeReboot)
			}

			startComp := time.Now()
			t.Logf("Wait for all the components on DUT to come up")

			for {
				postRebootCompStatus := gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().OperStatus().State())
				postRebootCompDebug := gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().State())
				postCompMatrix := []string{}
				for _, postComp := range postRebootCompDebug {
					if postComp.GetOperStatus() != oc.PlatformTypes_COMPONENT_OPER_STATUS_UNSET {
						postCompMatrix = append(postCompMatrix, postComp.GetName()+":"+postComp.GetOperStatus().String())
					}
				}

				if len(preRebootCompStatus) == len(postRebootCompStatus) {
					t.Logf("All components on the DUT are in responsive state")
					time.Sleep(10 * time.Second)
					break
				}

				if uint64(time.Since(startComp).Seconds()) > maxCompWaitTime {
					t.Logf("DUT components status post reboot: %v", postRebootCompStatus)
					if rebootDiff := cmp.Diff(preCompMatrix, postCompMatrix); rebootDiff != "" {
						t.Logf("[DEBUG] Unexpected diff after reboot (-component missing from pre reboot, +component added from pre reboot): %v ", rebootDiff)
					}
					t.Fatalf("There's a difference in components obtained in pre reboot: %v and post reboot: %v.", len(preRebootCompStatus), len(postRebootCompStatus))
				}
				time.Sleep(10 * time.Second)
			}

			versions = gnmi.GetAll(t, dut, gnmi.OC().ComponentAny().SoftwareVersion().State())
			swVersion := FetchUniqueItems(t, versions)
			sort.Strings(swVersion)
			t.Logf("DUT software version after reboot: %v", swVersion)
			if diff := cmp.Diff(expectedVersion, swVersion); diff != "" {
				t.Errorf("Software version differed (-want +got):\n%v", diff)
			}
		})
	}
}

// TestEncapFrr tests FRR behaviors with encapsulation scenarios on TESTBED_DUT_ATE_4LINKS.
func TestEncapFrr(t *testing.T) {
	ctx := context.Background()
	dut := ondatra.DUT(t, "dut")
	if dut.Vendor() == ondatra.CISCO {
		ChassisReboot(t)
	}

	gribic := dut.RawAPIs().GRIBI(t)
	ate := ondatra.ATE(t, "ate")
	allDUTPorts := sortPorts(dut.Ports())
	allATEPorts := sortPorts(ate.Ports())
	if len(allDUTPorts) < 4 || len(allATEPorts) < 4 {
		t.Fatalf("Need at least 4 DUT and 4 ATE ports, got DUT=%d ATE=%d", len(allDUTPorts), len(allATEPorts))
	}
	dutPorts := allDUTPorts[:4]
	atePorts := allATEPorts[:4]

	t.Log("Configure Default Network Instance")
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	if deviations.BackupNHGRequiresVrfWithDecap(dut) {
		d := &oc.Root{}
		ni := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
		pf := ni.GetOrCreatePolicyForwarding()
		fp1 := pf.GetOrCreatePolicy("match-ipip")
		fp1.SetType(oc.Policy_Type_VRF_SELECTION_POLICY)
		fp1.GetOrCreateRule(1).GetOrCreateIpv4().Protocol = oc.UnionUint8(ipOverIPProtocol)
		fp1.GetOrCreateRule(1).GetOrCreateAction().NetworkInstance = ygot.String(deviations.DefaultNetworkInstance(dut))
		p1 := dut.Port(t, "port1")
		intf := pf.GetOrCreateInterface(p1.Name())
		intf.ApplyVrfSelectionPolicy = ygot.String("match-ipip")
		gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).PolicyForwarding().Config(), pf)
	}

	configureDUT(t, dut, dutPorts)

	t.Log("Apply vrf selection policy to DUT port-1")
	vrfpolicy.ConfigureVRFSelectionPolicy(t, dut, vrfpolicy.VRFPolicyC)

	if deviations.GRIBIMACOverrideStaticARPStaticRoute(dut) {
		baseScenario.StaticARPWithMagicUniversalIP4Links(t, dut)
	}

	t.Log("Install BGP route resolved by ISIS on bidirectional DUT port-1.")
	t.Log("Configure ISIS on DUT")
	configureISIS(t, dut, dut.Port(t, "port1").Name(), dutAreaAddress, dutSysID)

	dutConfPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP")
	gnmi.Delete(t, dut, dutConfPath.Config())
	dutConf := bgpCreateNbr(dutAS, dut)
	gnmi.Replace(t, dut, dutConfPath.Config(), dutConf)
	fptest.LogQuery(t, "DUT BGP Config", dutConfPath.Config(), gnmi.Get(t, dut, dutConfPath.Config()))

	otg := ate.OTG()
	otgConfig := configureOTG(t, dut, dutPorts, otg, atePorts)

	verifyOTGBgpTelemetry(t, otg)
	verifyISISTelemetry(t, dut, dut.Port(t, "port1").Name())
	verifyBgpTelemetry(t, dut)

	// Connect gRIBI client to DUT referred to as gRIBI - using PRESERVE persistence and
	// SINGLE_PRIMARY mode, with FIB ACK requested. Specify gRIBI as the leader.
	client := fluent.NewClient()
	conn := client.Connection().WithStub(gribic).WithPersistence().WithInitialElectionID(1, 0).
		WithRedundancyMode(fluent.ElectedPrimaryClient)
	if !deviations.GRIBIRIBAckOnly(dut) {
		conn.WithFIBACK()
	}
	client.Start(ctx, t)
	defer client.Stop(t)

	defer func() {
		// Flush all entries after test.
		if err := gribi.FlushAll(client); err != nil {
			t.Error(err)
		}
	}()

	client.StartSending(ctx, t)
	if err := awaitTimeout(ctx, t, client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Await got error during session negotiation for clientA: %v", err)
	}
	eID := gribi.BecomeLeader(t, client)

	args := &testArgs{
		client:           client,
		dut:              dut,
		ate:              ate,
		otgConfig:        otgConfig,
		electionID:       eID,
		otg:              otg,
		flowStarted:      make(map[string]bool),
		fullBaselineDone: make(map[baseScenario.Layout]bool),
	}

	baseCases, err := baseScenario.BaseTestCases4Links(atePortNamelist, ipv4InnerDst, false)
	if err != nil {
		t.Fatalf("BaseTestCases4Links: %v", err)
	}
	parityCases, err := baseScenario.ParityTestCases4Links(atePortNamelist, ipv4InnerDst, false)
	if err != nil {
		t.Fatalf("ParityTestCases4Links: %v", err)
	}
	testCases := append(baseCases, parityCases...)
	for _, tc := range testCases {
		t.Run(tc.Desc, func(t *testing.T) {
			runEncapFrrSubtest(ctx, t, args, tc)
		})
	}
	runTTLFRRSubtests(ctx, t, args)
}

func runEncapFrrSubtest(ctx context.Context, t *testing.T, args *testArgs, tc *baseScenario.TestCase) {
	t.Helper()
	t.Log("Verify whether all 4 ports are in UP state")
	if !verifyPortStatus(t, args, []string{"port1", "port2", "port3", "port4"}, true) {
		t.Fatal("Not all 4 DUT ports are UP before starting subtest")
	}

	t.Log("Flush existing gRIBI routes before test.")
	if err := baseScenario.FlushAllAndWait(t, args.dut, args.client); err != nil {
		t.Fatal(err)
	}
	configureGribiRoute(ctx, t, args.dut, args.client, tc.Layout)
	verifyBaselineForLayout(t, args, tc.Layout)
	applySubtestMutations(ctx, t, args, tc)

	var allDownPorts []string
	t.Cleanup(func() {
		if len(allDownPorts) == 0 {
			return
		}
		t.Logf("Restoring ports %v", allDownPorts)
		portState(t, args, allDownPorts, true)
		verifyPortStatus(t, args, allDownPorts, true)
	})

	devOpts := baseScenario.DeviationOptions{
		ReducedECMPOnMixedEncapDecap: deviations.ReducedEcmpSetOnMixedEncapDecapNh(args.dut),
	}
	runStep := func(st *testing.T, step baseScenario.Step) bool {
		st.Helper()
		if len(step.DownPortList) > 0 {
			allDownPorts = append(allDownPorts, step.DownPortList...)
			st.Logf("Bring down ports %v (cumulative down: %v)", step.DownPortList, allDownPorts)
			portState(st, args, step.DownPortList, false)
			st.Log("Verify the port status after bringing down the ports")
			if !verifyPortStatus(st, args, step.DownPortList, false) {
				return false
			}
		}
		exp, err := baseScenario.ResolveStepExpectation(step, atePortNamelist, tc.TrafficDestIP, allDownPorts, devOpts)
		if err != nil {
			st.Fatalf("ResolveStepExpectation(%q): %v", step.ID, err)
		}
		captureAndVerifyTraffic(st, args, flowNameForDest(st, tc.TrafficDestIP), exp)
		return true
	}

	if len(tc.Steps) == 1 {
		runStep(t, tc.Steps[0])
		return
	}
	for _, step := range tc.Steps {
		var completed bool
		t.Run(step.Desc, func(st *testing.T) {
			completed = runStep(st, step)
		})
		if !completed {
			t.Logf("Stopping remaining steps in %q because %q did not complete", tc.TestID, step.ID)
			break
		}
	}
}

// verifyBaselineForLayout checks the pre-failure traffic after every gRIBI
// flush and reprogram. The first time a layout is seen in a run, every port is
// PCAP-verified. Later subtests on the same layout use one port1 capture burst
// plus flow loss and port ratio checks, which is enough to catch a failed or
// partial install (that traffic falls back to the DEFAULT VRF on port1).
func verifyBaselineForLayout(t *testing.T, args *testArgs, layout baseScenario.Layout) {
	t.Helper()
	baseExp, err := baseScenario.BaselineExpectation4Links(layout, atePortNamelist, ipv4InnerDst, false)
	if err != nil {
		t.Fatalf("BaselineExpectation4Links(%q): %v", layout, err)
	}
	if args.fullBaselineDone[layout] {
		quickExp, err := baseScenario.QuickBaselineExpectation(baseExp, atePortNamelist[0])
		if err != nil {
			t.Fatalf("QuickBaselineExpectation(%q): %v", layout, err)
		}
		t.Logf("Layout %q was fully PCAP-verified earlier in this run; running quick baseline (port1 capture, loss and port ratios)", layout)
		captureAndVerifyTraffic(t, args, encapFlow, quickExp)
		return
	}
	captureAndVerifyTraffic(t, args, encapFlow, baseExp)
	if !t.Failed() {
		args.fullBaselineDone[layout] = true
	}
}

func applySubtestMutations(ctx context.Context, t *testing.T, args *testArgs, tc *baseScenario.TestCase) {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(args.dut)
	switch tc.TestID {
	case "primaryBackupRoutingSingle":
		startIdx := len(args.client.Results(t))
		args.client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(defNI).
				WithIndex(1100).WithDecapsulateHeader(fluent.IPinIP).
				WithNextHopNetworkInstance(defNI),
			fluent.NextHopGroupEntry().WithNetworkInstance(defNI).
				WithID(1000).AddNextHop(1100, 1),
		)
		if err := awaitTimeout(ctx, t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
			t.Fatalf("Could not program NH/NHG 1000 routing fallback via client: %v", err)
		}
		if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), startIdx, nil); err != nil {
			t.Fatalf("NH/NHG 1000 routing fallback programming failed: %v", err)
		}
	case "primaryBackupRoutingAll":
		startIdx := len(args.client.Results(t))
		args.client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(defNI).
				WithIndex(1200).WithDecapsulateHeader(fluent.IPinIP).
				WithNextHopNetworkInstance(defNI),
			fluent.NextHopEntry().WithNetworkInstance(defNI).
				WithIndex(1201).WithDecapsulateHeader(fluent.IPinIP).
				WithNextHopNetworkInstance(defNI),
			fluent.NextHopGroupEntry().WithNetworkInstance(defNI).
				WithID(1000).AddNextHop(1200, 1),
			fluent.NextHopGroupEntry().WithNetworkInstance(defNI).
				WithID(1001).AddNextHop(1201, 1),
		)
		if err := awaitTimeout(ctx, t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
			t.Fatalf("Could not program NH/NHG 1000-1001 routing fallback via client: %v", err)
		}
		if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), startIdx, nil); err != nil {
			t.Fatalf("NH/NHG 1000-1001 routing fallback programming failed: %v", err)
		}
	}
}
