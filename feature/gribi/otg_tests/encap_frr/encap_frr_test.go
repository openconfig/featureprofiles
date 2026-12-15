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
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcap"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	baseScenario "github.com/openconfig/featureprofiles/internal/encapfrr"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/vrfpolicy"
	spb "github.com/openconfig/gnoi/system"
	"github.com/openconfig/gribigo/chk"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"

	"github.com/openconfig/featureprofiles/internal/otgutils"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// 4-Link Testbed Topology & Failure Triage Guide (TESTBED_DUT_ATE_4LINKS):
//
//   ATE port-1 <------> port-1 DUT  Bidirectional native L3 link (always UP):
//                                   - ATE -> DUT (Rx): test ingress (DSCP 10 -> ENCAP_TE_VRF_A)
//                                   - DUT <-> ATE (Tx/Rx): DEFAULT VRF IS-IS L2 + iBGP (203.0.113.10)
//                                   - DUT -> ATE (Tx): unencapsulated DEFAULT VRF decap fallback
//   Per-subtest NH#11..NH#16 port bindings (baseScenario.ConfigureBaseGribiRoutes4Links):
//   - LayoutToday (Test-1..Test-7):
//     * port2: T1 primary NH#11 (w=1/16, MagicMAC1), NH#12 (w=3/16, MagicMAC2), NH#13 (w=12/16, MagicMAC3)
//     * port3: T2 primary NH#15 (75%)
//     * port4: shared backup NH#14 (T1 Bkp, MagicMAC1) + NH#16 (T2 Bkp, MagicMAC2)
//   - LayoutPartial2of3 (partialPrimary2of3):
//     * port3 hosts NH#11 + NH#15; shutting port2 drops NH#12 + NH#13 (2 of 3 T1 NHs)
//   - LayoutPartial1of3 (partialPrimary1of3):
//     * port3 hosts NH#11 + NH#16, port2 hosts NH#12..13, port4 hosts NH#14..15;
//       shutting port3 drops NH#11 (1 of 3 T1 NHs) while T2 stays UP on port4
//   - LayoutBackupIndepA (backupIndepT1BkpT2Decap):
//     * shut port2+port3 -> T1 backup on port4 (25%) while T2 decaps out port1 (75%)
//   - LayoutBackupIndepB (backupIndepT1DecapT2Bkp):
//     * shut port2+port3 -> T1 decaps out port1 (25%) while T2 backup on port4 (75%)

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
	tolerance              = 0.2
	encapFlow              = "encapFlow"
	correspondingHopLimit  = 64
	magicIP                = "192.168.1.1"
	magicMAC               = "02:00:00:00:00:01"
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

	dutAS        = 65501
	peerGrpName1 = "BGP-PEER-GROUP1"

	ateSrcPort       = "ate:port1"
	ateSrcPortMac    = "02:00:01:01:01:01"
	ateSrcNetName    = "srcnet"
	ateSrcNet        = "198.51.100.0"
	ateSrcNetCIDR    = "198.51.100.0/24"
	ateSrcNetFirstIP = "198.51.100.1"
	ateSrcNetCount   = 250
	ipOverIPProtocol = 4

	checkEncap = true
	wantLoss   = true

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
	client     *fluent.GRIBIClient
	dut        *ondatra.DUTDevice
	ate        *ondatra.ATEDevice
	otgConfig  gosnappi.Config
	flowDestIP string
	electionID gribi.Uint128
	otg        *otg.OTG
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

// configureGribiRoute configures Gribi route for the requested 4-link layout.
func configureGribiRoute(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient, layout baseScenario.Layout) {
	t.Helper()

	baseScenario.ConfigureBaseGribiRoutes4Links(ctx, t, dut, client, layout)

	// Programming AFT entries for backup NHG
	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(2000).WithDecapsulateHeader(fluent.IPinIP).WithNextHopNetworkInstance(deviations.DefaultNetworkInstance(dut)),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(2000).AddNextHop(2000, 1),
	)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	// Programming AFT entries for prefixes in TE_VRF_222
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
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	teVRF222IPList := []string{gribiIPv4EntryVRF2221, gribiIPv4EntryVRF2222}
	for ip := range teVRF222IPList {
		chk.HasResult(t, client.Results(t),
			fluent.OperationResult().
				WithIPv4Operation(teVRF222IPList[ip]+"/32").
				WithOperationType(constants.Add).
				WithProgrammingResult(fluent.InstalledInFIB).
				AsResult(),
			chk.IgnoreOperationID(),
		)
	}

	// Programming AFT entries for backup NHG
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
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	// Programming AFT entries for prefixes in TE_VRF_111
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
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	teVRF111IPList := []string{gribiIPv4EntryVRF1111, gribiIPv4EntryVRF1112}
	for ip := range teVRF111IPList {
		chk.HasResult(t, client.Results(t),
			fluent.OperationResult().
				WithIPv4Operation(teVRF111IPList[ip]+"/32").
				WithOperationType(constants.Add).
				WithProgrammingResult(fluent.InstalledInFIB).
				AsResult(),
			chk.IgnoreOperationID(),
		)
	}

	// Programming AFT entries for prefixes in ENCAP_TE_VRF_A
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
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
	}

	chk.HasResult(t, client.Results(t),
		fluent.OperationResult().
			WithIPv4Operation(gribiIPv4EntryEncapVRF+"/24").
			WithOperationType(constants.Add).
			WithProgrammingResult(fluent.InstalledInFIB).
			AsResult(),
		chk.IgnoreOperationID(),
	)

	client.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(1003).WithNextHopNetworkInstance(deviations.DefaultNetworkInstance(dut)),
		fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithID(1003).AddNextHop(1003, 1),
		fluent.IPv4Entry().WithNetworkInstance(niEncapTeVrfA).
			WithPrefix("0.0.0.0/0").WithNextHopGroup(1003).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)),
	)
	if err := awaitTimeout(ctx, t, client, time.Minute); err != nil {
		t.Logf("Could not program entries via client, got err, check error codes: %v", err)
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

	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		intfName = intfName + ".0"
	}
	if deviations.InterfaceRefInterfaceIDFormat(dut) {
		intfName += ".0"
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
	if dut.Vendor() == ondatra.CISCO {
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
	baseScenario.AwaitDefaultVRFIPv4Routes(t, dut, []string{ipv4InnerDst + "/32", noMatchEncapDest + "/32"})
}

// configureOTG configures the topology of the ATE.
func configureOTG(t *testing.T, dut *ondatra.DUTDevice, dutPorts []*ondatra.Port, otg *otg.OTG, atePorts []*ondatra.Port) gosnappi.Config {
	t.Helper()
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
			iDutBgp4Peer := iDutBgp.Ipv4Interfaces().Add().SetIpv4Name(iDut1LoopV4.Name()).Peers().Add().SetName(ap.ID() + ".BGP4.peer")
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

	setEncapFlow(config, ipv4InnerDst)

	otg.PushConfig(t, config)
	otg.StartProtocols(t)
	allPortsUp := true
	for _, dp := range dutPorts {
		if got, ok := awaitPortOperStatus(t, dut, dp.ID(), dp.Name(), oc.Interface_OperStatus_UP); !ok {
			t.Errorf("Get(DUT %v oper status before WaitForARP): got %v, want %v", dp.ID(), got, oc.Interface_OperStatus_UP)
			allPortsUp = false
		}
	}
	if !allPortsUp {
		t.Fatalf("DUT ports failed to reach OperStatus UP before WaitForARP")
	}
	otgutils.WaitForARP(t, otg, config, "IPv4")
	pb, _ := config.Marshal().ToProto()
	t.Log(pb.GetCaptures())
	return config
}

func setEncapFlow(config gosnappi.Config, trafficDestIP string) {
	config.Flows().Clear()

	flow1 := gosnappi.NewFlow().SetName(encapFlow)
	flow1.Metrics().SetEnable(true)
	flow1.TxRx().Device().
		SetTxNames([]string{otgPortDevices[0].Name() + ".IPv4"}).
		SetRxNames([]string{
			otgPortDevices[1].Name() + ".IPv4",
			otgPortDevices[2].Name() + ".IPv4",
			otgPortDevices[3].Name() + ".IPv4",
		})
	flow1.Size().SetFixed(512)
	flow1.Rate().SetPps(100)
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

func createFlow(t *testing.T, args *testArgs, trafficDestIP string) {
	t.Helper()
	if args.flowDestIP == trafficDestIP {
		return
	}

	setEncapFlow(args.otgConfig, trafficDestIP)

	t.Logf("Pushing traffic flow (dst=%s) to OTG and starting protocols...", trafficDestIP)
	args.otg.PushConfig(t, args.otgConfig)
	args.otg.StartProtocols(t)
	otgutils.WaitForARP(t, args.otg, args.otgConfig, "IPv4")
	verifyISISTelemetry(t, args.dut, args.dut.Port(t, "port1").Name())
	verifyBgpTelemetry(t, args.dut)
	args.flowDestIP = trafficDestIP
}

func sendTraffic(t *testing.T, args *testArgs, cs gosnappi.ControlState) {
	t.Helper()
	defer otgutils.StopCapture(t, args.otg, cs)
	t.Logf("Starting traffic")
	args.otg.StartTraffic(t)
	time.Sleep(15 * time.Second)
	t.Logf("Stop traffic")
	args.otg.StopTraffic(t)
}

func readPortInFrames(t *testing.T, otgDev *otg.OTG) []uint64 {
	t.Helper()
	counts := make([]uint64, len(atePortNamelist))
	for i, p := range atePortNamelist {
		counts[i] = gnmi.Get(t, otgDev, gnmi.OTG().Port(p).Counters().InFrames().State())
	}
	return counts
}

func captureAndVerifyTraffic(t *testing.T, args *testArgs, capturePortList []string, loadBalancePercent []float64, wantLoss, checkEncap bool, headerDstIP map[string][]string) []string {
	t.Helper()
	var pcapFileList []string
	for idx, capturePort := range capturePortList {
		cs := gosnappi.NewControlState()
		cs.Port().Capture().SetPortNames([]string{capturePort}).SetState(gosnappi.StatePortCaptureState.START)
		args.otg.SetControlState(t, cs)
		t.Cleanup(func() {
			otgutils.StopCapture(t, args.otg, cs)
		})

		sendTraffic(t, args, cs)
		waitForFlowMetricsReady(t, args.otg, encapFlow, 1*time.Minute)

		if idx == 0 {
			// OTG resets flow counters and port InFrames on every StartTraffic().
			txPkts := gnmi.Get(t, args.otg, gnmi.OTG().Flow(encapFlow).Counters().OutPkts().State())
			portInFrames := readPortInFrames(t, args.otg)
			t.Logf("Port InFrames [port1..port4]: %v (flow %s tx=%d)", portInFrames, encapFlow, txPkts)
			verifyTrafficMetrics(t, args, txPkts, portInFrames, loadBalancePercent, wantLoss)
		}

		pcapBytes := args.otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(capturePort))
		pcapFile, err := os.CreateTemp("", "pcap")
		if err != nil {
			t.Errorf("ERROR: Could not create temporary pcap file: %v\n", err)
			continue
		}
		pcapName := pcapFile.Name()
		t.Cleanup(func() {
			os.Remove(pcapName)
		})
		if _, err := pcapFile.Write(pcapBytes); err != nil {
			t.Errorf("ERROR: Could not write bytes to pcap file: %v\n", err)
		}
		pcapFile.Close()
		pcapFileList = append(pcapFileList, pcapName)
		validatePacketFile(t, pcapName, idx, checkEncap, headerDstIP)
	}
	return pcapFileList
}

func verifyTrafficMetrics(t *testing.T, args *testArgs, txPkts uint64, portInFrames []uint64, loadBalancePercent []float64, wantLoss bool) {
	t.Helper()
	if wantLoss {
		otgutils.ExpectedTrafficLoss(t, args.otg, encapFlow, float64(100-tolerancePct), 100)
	} else if loadBalancePercent[0] > 0 {
		// port1 is excluded from OTG flow RxNames because it is also the Tx port;
		// account fallback packets via the per-run 4-port InFrames sum against txPkts.
		if txPkts == 0 {
			t.Errorf("Fallback traffic validation failed: txPkts=0 for flow %s (portInFrames=%v)", encapFlow, portInFrames)
		} else {
			_, totalRx := normalize(portInFrames)
			var lossPct float64
			if totalRx < txPkts {
				lossPct = float64(txPkts-totalRx) * 100.0 / float64(txPkts)
			}
			t.Logf("Fallback traffic accounting for flow %s: tx=%d totalRx=%d portInFrames=%v lossPct=%.2f%%", encapFlow, txPkts, totalRx, portInFrames, lossPct)
			if lossPct > float64(tolerancePct)+0.99 {
				t.Errorf("Fallback traffic loss pct got %.2f%%, want <= %.2f%% (txPkts=%d, portInFrames=%v)", lossPct, float64(tolerancePct)+0.99, txPkts, portInFrames)
			}
		}
	} else {
		otgutils.ExpectedTrafficLoss(t, args.otg, encapFlow, 0, float64(tolerancePct)+0.99)
	}
	t.Log("Verify packet load balancing as per the programmed weight")
	validateTrafficDistribution(t, portInFrames, loadBalancePercent)
}

// waitForFlowMetricsReady waits until a flow's TX/RX counters stop changing, or fails after timeout.
//
// This helper reduces flakiness caused by asynchronous OTG metric propagation immediately
// after traffic stop. It polls flow counters once per second and requires multiple
// consecutive identical samples before considering metrics "stable".
//
// Behavior:
//   - Polls `gnmi.OTG().Flow(flowName).State()` every `pollInterval`.
//   - Extracts OutPkts (tx) and InPkts (rx) counters.
//   - Treats counters as stable when the same `(tx, rx)` pair is observed in
//     `stableReads` consecutive polls.
//   - Calls `t.Fatalf` if stability is not reached within `timeout`.
//
// Notes:
//   - `stableReads` > 1 avoids accepting a single transient repeated sample.
//   - This function is intended for test code and therefore fails the test directly
//     on timeout rather than returning an error.
func waitForFlowMetricsReady(t *testing.T, otgDev *otg.OTG, flowName string, timeout time.Duration) {
	const pollInterval = time.Second
	const stableReads = 2 // Require N consecutive identical reads to reduce jitter.

	type counters struct {
		tx uint64
		rx uint64
	}

	deadline := time.Now().Add(timeout)
	var (
		prev      counters
		havePrev  bool
		stableCnt int
		last      counters
	)

	for time.Now().Before(deadline) {
		flowMetric := gnmi.Get(t, otgDev, gnmi.OTG().Flow(flowName).State())
		cur := counters{
			tx: flowMetric.GetCounters().GetOutPkts(),
			rx: flowMetric.GetCounters().GetInPkts(),
		}
		last = cur

		if havePrev && cur == prev {
			stableCnt++
			if stableCnt >= stableReads {
				t.Logf("Flow %q metrics stabilized: tx=%d rx=%d", flowName, cur.tx, cur.rx)
				return
			}
		} else {
			stableCnt = 0
		}

		prev = cur
		havePrev = true
		time.Sleep(pollInterval)
	}

	t.Fatalf("Flow %q metrics did not stabilize within %s (last tx=%d rx=%d)", flowName, timeout, last.tx, last.rx)
}

func validatePacketFile(t *testing.T, file string, index int, checkEncap bool, headerDstIP map[string][]string) {
	t.Helper()
	if !checkEncap {
		return
	}
	fileStat, err := os.Stat(file)
	if err != nil {
		t.Errorf("Filestat for pcap file failed: %v", err)
		return
	}
	if fileStat.Size() == 0 {
		t.Errorf("PCAP file %s for capture index %d is empty", file, index)
		return
	}
	handle, err := pcap.OpenOffline(file)
	if err != nil {
		t.Errorf("Unable to open the pcap file: %v", err)
		return
	}
	defer handle.Close()
	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
	validateTrafficEncap(t, packetSource, headerDstIP, index)
}

func isOwnATEFrame(packet gopacket.Packet) bool {
	ethLayer := packet.Layer(layers.LayerTypeEthernet)
	if ethLayer == nil {
		return false
	}
	eth, ok := ethLayer.(*layers.Ethernet)
	return ok && strings.EqualFold(eth.SrcMAC.String(), ateSrcPortMac)
}

func checkEncapPacket(t *testing.T, ipPacket *layers.IPv4, wantOuter, wantInner string) int {
	t.Helper()
	if ipPacket.DstIP.String() == wantInner {
		t.Errorf("got unencapsulated packet to %s, want outer IP-in-IP encap %s", wantInner, wantOuter)
		return 0
	}
	if ipPacket.Protocol != layers.IPProtocolIPv4 {
		return 0
	}
	innerPacket := gopacket.NewPacket(ipPacket.Payload, ipPacket.NextLayerType(), gopacket.Default)
	ipInnerLayer := innerPacket.Layer(layers.LayerTypeIPv4)
	if ipInnerLayer == nil {
		return 0
	}
	ipInnerPacket, _ := ipInnerLayer.(*layers.IPv4)
	if ipInnerPacket.DstIP.String() != wantInner {
		return 0
	}
	if ipPacket.DstIP.String() != wantOuter {
		t.Errorf("outer DstIP got %s, want %s (inner %s)", ipPacket.DstIP.String(), wantOuter, wantInner)
	}
	return 1
}

func checkUnencapPacket(t *testing.T, ipPacket *layers.IPv4, wantInner string) int {
	t.Helper()
	if ipPacket.DstIP.String() == otgIsisPort1LoopV4 || ipPacket.SrcIP.String() == otgIsisPort1LoopV4 {
		return 0
	}
	if ipPacket.Protocol == layers.IPProtocolIPv4 {
		innerPacket := gopacket.NewPacket(ipPacket.Payload, ipPacket.NextLayerType(), gopacket.Default)
		if ipInnerLayer := innerPacket.Layer(layers.LayerTypeIPv4); ipInnerLayer != nil {
			ipInnerPacket, _ := ipInnerLayer.(*layers.IPv4)
			if ipInnerPacket.DstIP.String() == wantInner {
				t.Errorf("got unexpected encapsulated packet outer=%s inner=%s, want unencapsulated", ipPacket.DstIP.String(), wantInner)
			}
		}
	}
	if ipPacket.DstIP.String() == wantInner {
		return 1
	}
	return 0
}

func validateTrafficEncap(t *testing.T, packetSource *gopacket.PacketSource, headerDstIP map[string][]string, index int) {
	t.Helper()
	outerIPs := headerDstIP["outerIP"]
	innerIPs := headerDstIP["innerIP"]
	if len(innerIPs) == 0 {
		t.Errorf("validateTrafficEncap called with empty innerIP list for capture index %d", index)
		return
	}
	wantInner := innerIPs[0]
	if index < len(innerIPs) {
		wantInner = innerIPs[index]
	}
	expectEncap := index < len(outerIPs)
	var wantOuter string
	if expectEncap {
		wantOuter = outerIPs[index]
	}

	var matched int
	for packet := range packetSource.Packets() {
		if isOwnATEFrame(packet) {
			continue
		}
		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ipLayer == nil {
			continue
		}
		ipPacket, _ := ipLayer.(*layers.IPv4)
		if expectEncap {
			matched += checkEncapPacket(t, ipPacket, wantOuter, wantInner)
		} else {
			matched += checkUnencapPacket(t, ipPacket, wantInner)
		}
	}
	if matched == 0 {
		t.Errorf("validateTrafficEncap (expectEncap=%v, wantOuter=%q, wantInner=%q): matched 0 data packets", expectEncap, wantOuter, wantInner)
	}
}

func awaitPortOperStatus(t *testing.T, dut *ondatra.DUTDevice, portLabel, intfName string, wantStatus oc.E_Interface_OperStatus) (oc.E_Interface_OperStatus, bool) {
	t.Helper()
	t.Logf("Checking OperStatus for port %s", portLabel)
	val, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(intfName).OperStatus().State(), 2*time.Minute, func(val *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		v, present := val.Val()
		return present && v == wantStatus
	}).Await(t)
	var got oc.E_Interface_OperStatus
	if val != nil {
		got, _ = val.Val()
	}
	return got, ok
}

func verifyPortStatus(t *testing.T, args *testArgs, portList []string, portStatus bool) {
	t.Helper()
	wantStatus := oc.Interface_OperStatus_UP
	if !portStatus {
		wantStatus = oc.Interface_OperStatus_DOWN
	}
	for _, port := range portList {
		p := args.dut.Port(t, port)
		if got, ok := awaitPortOperStatus(t, args.dut, port, p.Name(), wantStatus); !ok {
			t.Errorf("Get(DUT %v oper status): got %v, want %v", port, got, wantStatus)
		}
	}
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

func normalize(xs []uint64) (ys []float64, sum uint64) {
	for _, x := range xs {
		sum += x
	}
	ys = make([]float64, len(xs))
	if sum == 0 {
		return ys, 0
	}
	for i, x := range xs {
		ys[i] = float64(x) / float64(sum)
	}
	return ys, sum
}

func validateTrafficDistribution(t *testing.T, inFramesDeltas []uint64, wantWeights []float64) {
	t.Helper()
	gotWeights, _ := normalize(inFramesDeltas)

	t.Log("got ratio [port1..port4]:", gotWeights)
	t.Log("want ratio [port1..port4]:", wantWeights)
	if diff := cmp.Diff(wantWeights, gotWeights, cmpopts.EquateApprox(0, tolerance)); diff != "" {
		t.Errorf("Packet distribution ratios [port1..port4] -want,+got:\n%s", diff)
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

// TestEncapFrr is to test FRR behaviors with encapsulation scenarios on TESTBED_DUT_ATE_4LINKS.
func TestEncapFrr(t *testing.T) {
	ctx := context.Background()
	dut := ondatra.DUT(t, "dut")
	if dut.Vendor() == ondatra.CISCO {
		ChassisReboot(t)
	}

	gribic := dut.RawAPIs().GRIBI(t)
	ate := ondatra.ATE(t, "ate")
	dutPorts := sortPorts(dut.Ports())[0:4]
	atePorts := sortPorts(ate.Ports())[0:4]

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

	verifyISISTelemetry(t, dut, dut.Port(t, "port1").Name())
	verifyBgpTelemetry(t, dut)

	// Connect gRIBI client to DUT referred to as gRIBI - using PRESERVE persistence and
	// SINGLE_PRIMARY mode, with FIB ACK requested. Specify gRIBI as the leader.
	client := fluent.NewClient()
	client.Connection().WithStub(gribic).WithPersistence().WithInitialElectionID(1, 0).
		WithFIBACK().WithRedundancyMode(fluent.ElectedPrimaryClient)
	client.Start(ctx, t)
	defer client.Stop(t)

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

	args := &testArgs{
		client:     client,
		dut:        dut,
		ate:        ate,
		otgConfig:  otgConfig,
		flowDestIP: ipv4InnerDst,
		electionID: eID,
		otg:        otg,
	}

	testCases := baseScenario.TestCases4Links(atePortNamelist, ipv4InnerDst)
	baselineVerified := make(map[baseScenario.Layout]bool)
	for _, tc := range testCases {
		t.Run(tc.Desc, func(t *testing.T) {
			runEncapFrrSubtest(ctx, t, args, tc, baselineVerified)
		})
	}
}

func runEncapFrrSubtest(ctx context.Context, t *testing.T, args *testArgs, tc *baseScenario.TestCase, baselineVerified map[baseScenario.Layout]bool) {
	t.Helper()
	t.Log("Verify whether all 4 ports are in UP state")
	verifyPortStatus(t, args, []string{"port1", "port2", "port3", "port4"}, true)

	t.Log("Flush existing gRIBI routes before test.")
	if err := gribi.FlushAll(args.client); err != nil {
		t.Fatal(err)
	}
	configureGribiRoute(ctx, t, args.dut, args.client, tc.Layout)
	verifyBaselineForLayout(t, args, tc.Layout, baselineVerified)

	applySubtestMutations(ctx, t, args, tc)

	capturePortList, loadBalancePercent, outerIPList, innerIPList, runSimpleEncapCheck := resolveSubtestExpectations(args.dut, tc)

	if len(tc.DownPortList) > 0 {
		downPorts := tc.DownPortList
		t.Logf("Bring down ports %s", downPorts)
		portState(t, args, downPorts, false)
		t.Cleanup(func() {
			portState(t, args, downPorts, true)
		})
		t.Log("Verify the port status after bringing down the ports")
		verifyPortStatus(t, args, downPorts, false)
	}

	headerDstIP := map[string][]string{"outerIP": outerIPList, "innerIP": innerIPList}
	pcaps := captureAndVerifyTraffic(t, args, capturePortList, loadBalancePercent, !wantLoss, runSimpleEncapCheck, headerDstIP)
	if !runSimpleEncapCheck {
		validateMultiBucketTestCase(t, tc.TestID, pcaps)
	}
}

func verifyBaselineForLayout(t *testing.T, args *testArgs, layout baseScenario.Layout, baselineVerified map[baseScenario.Layout]bool) {
	t.Helper()
	if baselineVerified[layout] {
		return
	}
	baseExp := baseScenario.BaselineExpectation4Links(layout, atePortNamelist)
	createFlow(t, args, ipv4InnerDst)
	basePcaps := captureAndVerifyTraffic(t, args, baseExp.CapturePorts, baseExp.PortWeights, !wantLoss, false, nil)
	for i, portName := range baseExp.CapturePorts {
		ruleSet, ok := baseExp.PortChecks[portName]
		if !ok || i >= len(basePcaps) {
			continue
		}
		if err := baseScenario.ValidateEncapBuckets(basePcaps[i], ruleSet.Desc, ipv4InnerDst, ruleSet.Rules, tolerance); err != nil {
			t.Errorf("Baseline PCAP check failed for layout %s on %s: %v", layout, portName, err)
		}
	}
	baselineVerified[layout] = true
}

func applySubtestMutations(ctx context.Context, t *testing.T, args *testArgs, tc *baseScenario.TestCase) {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(args.dut)
	switch tc.TestID {
	case "primaryBackupRoutingSingle":
		args.client.Modify().AddEntry(t,
			fluent.NextHopEntry().WithNetworkInstance(defNI).
				WithIndex(1100).WithDecapsulateHeader(fluent.IPinIP).
				WithNextHopNetworkInstance(defNI),
			fluent.NextHopGroupEntry().WithNetworkInstance(defNI).
				WithID(1000).AddNextHop(1100, 1),
		)
		if err := awaitTimeout(ctx, t, args.client, 2*time.Minute); err != nil {
			t.Logf("Could not program entries via client, got err, check error codes: %v", err)
		}
	case "primaryBackupRoutingAll":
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
		if err := awaitTimeout(ctx, t, args.client, 2*time.Minute); err != nil {
			t.Logf("Could not program entries via client, got err, check error codes: %v", err)
		}
	case "encapNoMatch":
		createFlow(t, args, noMatchEncapDest)
		return
	}
	createFlow(t, args, tc.TrafficDestIP)
}

func resolveSubtestExpectations(dut *ondatra.DUTDevice, tc *baseScenario.TestCase) ([]string, []float64, []string, []string, bool) {
	capturePortList := tc.CapturePortList
	loadBalancePercent := tc.LoadBalancePercent
	outerIPList := tc.EncapHeaderOuterIPList
	innerIPList := tc.EncapHeaderInnerIPList

	if deviations.ReducedEcmpSetOnMixedEncapDecapNh(dut) {
		switch tc.TestID {
		case "primaryBackupSingle", "primaryBackupRoutingSingle":
			return []string{atePortNamelist[2]}, []float64{0, 0, 1, 0}, []string{gribiIPv4EntryVRF1112}, []string{ipv4InnerDst}, true
		case "backupIndepT1BkpT2Decap":
			return []string{atePortNamelist[3]}, []float64{0, 0, 0, 1}, []string{gribiIPv4EntryVRF2221}, []string{ipv4InnerDst}, true
		case "backupIndepT1DecapT2Bkp":
			return []string{atePortNamelist[3]}, []float64{0, 0, 0, 1}, []string{gribiIPv4EntryVRF2222}, []string{ipv4InnerDst}, true
		}
	}

	if deviations.EncapTunnelShutBackupNhgZeroTraffic(dut) {
		switch tc.TestID {
		case "primarySingle", "primaryBackupSingle", "primaryBackupRoutingSingle":
			return []string{atePortNamelist[2]}, []float64{0, 0, 1, 0}, []string{gribiIPv4EntryVRF1112}, []string{ipv4InnerDst}, true
		case "primaryAll", "backupIndepT1BkpT2Decap", "backupIndepT1DecapT2Bkp":
			return []string{atePortNamelist[0]}, []float64{1, 0, 0, 0}, nil, []string{ipv4InnerDst}, true
		}
	}

	switch tc.TestID {
	case "primaryAll", "partialPrimary2of3", "partialPrimary1of3":
		return capturePortList, loadBalancePercent, outerIPList, innerIPList, false
	default:
		return capturePortList, loadBalancePercent, outerIPList, innerIPList, checkEncap
	}
}

func validateMultiBucketTestCase(t *testing.T, testID string, pcaps []string) {
	t.Helper()
	switch testID {
	case "primaryAll":
		if len(pcaps) > 0 {
			if err := baseScenario.ValidateBackupTunnelDistribution(pcaps[0], ipv4InnerDst, false, tolerance); err != nil {
				t.Errorf("Test-4 shared backup port4 distribution check failed: %v", err)
			}
		}
	case "partialPrimary2of3":
		if len(pcaps) > 0 {
			if err := baseScenario.ValidatePartial2of3Distribution(pcaps[0], ipv4InnerDst, tolerance); err != nil {
				t.Errorf("Partial2of3 port3 distribution check failed: %v", err)
			}
		}
	case "partialPrimary1of3":
		if len(pcaps) > 0 {
			if err := baseScenario.ValidatePartial1of3Port2Distribution(pcaps[0], ipv4InnerDst, tolerance); err != nil {
				t.Errorf("Partial1of3 port2 T1 rebalance check failed: %v", err)
			}
		}
		if len(pcaps) > 1 {
			if err := baseScenario.ValidatePartial1of3Port4Distribution(pcaps[1], ipv4InnerDst, tolerance); err != nil {
				t.Errorf("Partial1of3 port4 T2-only check failed: %v", err)
			}
		}
	}
}
