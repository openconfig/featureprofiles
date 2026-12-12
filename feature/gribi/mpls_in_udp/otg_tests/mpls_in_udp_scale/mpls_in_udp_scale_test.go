package mpls_in_udp_scale_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"math/rand"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/iputil"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// Constants
const (
	portSpeed            = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
	startVLANPort1       = 100
	startVLANPort2       = 200
	numVRFs              = 1021
	trafficDuration      = 15 * time.Second
	nextHopID            = uint64(10001)
	nextHopGroupID       = uint64(50001)
	outerIPv6Src         = "2001:db8:100::1" // Profile 7/8 outer IPv6 source base
	outerIPv6Dst         = "2001:db8:200::1" // Profile 7/8 outer IPv6 destination base
	outerIPv4Src         = "198.51.100.1"    // RFC 5737 TEST-NET-2: 32 IPs x step 0.0.0.4 => 198.51.100.1 - 198.51.100.125
	outerIPv4Dst         = "100.65.0.1"      // Profile 6 outer IPv4 destination base
	outerDstUDPPort      = 6635
	outerDSCP            = 26
	innerFlowDSCP        = 10
	outerTTL             = 64
	innerTTL             = uint32(100)
	mplsLabel            = 100
	v4PrefixLen          = 30
	v6PrefixLen          = 126
	routeV4PrfLen        = "/32"
	routeV6PrfLen        = "/128"
	trafficLossTolerance = 5
	ecmpDistTolerance    = 5
	ratePPS              = 10000
	pktSize              = 256
	mtu                  = 9126
	dutV4AddrPfx1        = "192.51.0.1"
	ateV4AddrPfx1        = "192.51.0.2"
	dutV4AddrPfx2        = "193.51.0.1"
	ateV4AddrPfx2        = "193.51.0.2"
	dutV6AddrPfx1        = "4001:0:0:1::1"
	ateV6AddrPfx1        = "4001:0:0:1::2"
	dutV6AddrPfx2        = "5001:0:0:1::1"
	ateV6AddrPfx2        = "5001:0:0:1::2"
	dstIP                = "192.168.1.1"
	dstMac               = "02:00:00:00:00:01"
	baseIPv6             = "2001:db8:64::1" // inner IPv6 flow/prefix base for scale profiles
	baseIPv4             = "100.64.0.1"     // inner IPv4 flow/prefix base for scale profiles
	intStepV6            = "0:0:0:1::"
	intStepV4            = "0.0.0.4"
	totalPrefixes        = 20000
	nhBaseValue          = uint64(1000) // will be offset per VRF & per port
	nhgBaseValue         = uint64(5000)
	fixedCount           = 10000
	batchTimeout         = 180 * time.Second
	gribiBatchSize       = 2000
	allowedLossPct       = 1.0
	p67VRFCount          = 1000
	p8VRFCount           = 20
	uniqueSrcIPs         = 32
	maxNHCountSupport    = 50   // Currently, the maximum supported number of next hops (NHs) per MPLS-over-UDP (MoUDP) Next-Hop Group (NHG) is 256 (but only working with count 50). Support for 1024 next hops per NHG will be available in a future release.
	maxP67NHGSupport     = 3328 // NHG limit for Profiles 6/7 with MPLSOverUDP4000NHGUnsupported.
	maxP8NHForwarding    = 25   // NH/NHG limit for Profile 8 with MPLSOverUDPLargeNHGScaleUnsupported.
	maxP8TotalNHs        = 300  // Total NH limit for Profile 8 with MPLSOverUDPLargeNHGScaleUnsupported.
)

// DUT and ATE port attributes
var (
	dutPort1 = attrs.Attributes{Desc: "DUT Ingress Port1", IPv4: "192.51.100.1", IPv4Len: v4PrefixLen, IPv6: "4001:db8:1::1", IPv6Len: v6PrefixLen}
	dutPort2 = attrs.Attributes{Desc: "DUT Ingress Port2", IPv4: "193.51.100.1", IPv4Len: v4PrefixLen, IPv6: "5001:db8:1::1", IPv6Len: v6PrefixLen}
	dutPort3 = attrs.Attributes{Desc: "DUT Egress Port3", IPv4: "194.51.100.1", IPv4Len: v4PrefixLen, IPv6: "4002:db8:1::1", IPv6Len: v6PrefixLen, MTU: mtu}
	dutPort4 = attrs.Attributes{Desc: "DUT Egress Port4", IPv4: "195.51.100.1", IPv4Len: v4PrefixLen, IPv6: "5002:db8:1::1", IPv6Len: v6PrefixLen, MTU: mtu}

	atePort1 = attrs.Attributes{Name: "ATE-Ingress-Port1", MAC: "02:02:02:00:00:01", IPv4: "192.51.100.2", IPv4Len: v4PrefixLen, IPv6: "2001:db8:1::2", IPv6Len: v6PrefixLen}
	atePort2 = attrs.Attributes{Name: "ATE-Ingress-Port2", MAC: "02:04:04:00:00:01", IPv4: "193.51.100.2", IPv4Len: v4PrefixLen, IPv6: "2002:db8:1::2", IPv6Len: v6PrefixLen}
	atePort3 = attrs.Attributes{Name: "ATE-Egress-Port3", MAC: "02:06:06:00:00:01", IPv4: "194.51.100.2", IPv4Len: v4PrefixLen, IPv6: "2003:db8:1::2", IPv6Len: v6PrefixLen, MTU: mtu}
	atePort4 = attrs.Attributes{Name: "ATE-Egress-Port4", MAC: "02:08:08:00:00:01", IPv4: "195.51.100.2", IPv4Len: v4PrefixLen, IPv6: "2004:db8:1::2", IPv6Len: v6PrefixLen, MTU: mtu}

	dutPort3DummyIP = attrs.Attributes{Desc: "dutPort3", IPv4Sec: "192.0.2.21", IPv4LenSec: v4PrefixLen}

	otgPort3DummyIP = attrs.Attributes{Desc: "otgPort3", IPv4: "192.0.2.22", IPv4Len: v4PrefixLen}

	dutPort4DummyIP = attrs.Attributes{Desc: "dutPort4", IPv4Sec: "193.0.2.21", IPv4LenSec: v4PrefixLen}

	otgPort4DummyIP = attrs.Attributes{Desc: "otgPort4", IPv4: "193.0.2.22", IPv4Len: v4PrefixLen}
	// IPv6 flow configuration for MPLS-in-UDP testing
	fa6 = flowAttr{
		src:      atePort1.IPv6,
		srcMac:   atePort1.MAC,
		srcPort:  []string{"port1", "port2"},
		dstPorts: []string{"port3", "port4"},
	}
	fa4 = flowAttr{
		src:      atePort1.IPv4,
		srcMac:   atePort1.MAC,
		srcPort:  []string{"port1", "port2"},
		dstPorts: []string{"port3", "port4"},
	}
	portsTrafficDistribution = []uint64{50, 50}
	profiles                 = map[vrfProfile]profileConfig{
		profileSingleVRF:        {20000, 1}, // 20k NHGs × 1 NH
		profileMultiVRF:         {20000, 1}, // same as profile 1
		profileMultiVRFSkew:     {20000, 1}, // same as profile 1
		profileSingleVRFECMP:    {2500, 8},  // 2.5k NHGs × 8 NHs = 20k NHs
		profileSingleVRFgRIBI:   {20000, 1}, // QPS scaling
		profileMultiVRFIPv4ECMP: {4000, 8},  // 4,000 NHGs × 8 NHs/NHG
		profileMultiVRFIPv6ECMP: {4000, 8},  // 4,000 NHGs × 8 NHs/NHG
		profileMultiNHGIPv6:     {20, 1024}, // 20 NHGs × 1024 NHs/NHG
	}
)

type profileConfig struct {
	totalNHGs int
	nhsPerNHG int
}

// flowAttr defines traffic flow attributes for test packets.
type flowAttr struct {
	src      string   // source IP address
	srcPort  []string // source OTG ports
	dstPorts []string // destination OTG ports
	srcMac   string   // source MAC address
	// noMixTaggedUntagged mirrors deviations.NoMixOfTaggedAndUntaggedSubinterfaces so flow VLANs match DUT subinterface VLANs.
	noMixTaggedUntagged bool
}

// testArgs holds the objects needed by a test case.
type testArgs struct {
	dut    *ondatra.DUTDevice
	ate    *ondatra.ATEDevice
	topo   gosnappi.Config
	client *gribi.Client
}

type packetResult struct {
	mplsLabel uint64
	// NOTE: Source UDP port is not validated since it is random
	// udpSrcPort uint16
	udpDstPort uint16
	ipTTL      uint8
	srcIP      string
	dstIP      string
	dscp       uint8
	outerIPv4  bool // true if the outer header must be IPv4 (Profile 6), false for IPv6
}

type testCase struct {
	name                string
	entries             []fluent.GRIBIEntry
	wantAddResults      []*client.OpResult
	wantDelResults      []*client.OpResult
	flows               []gosnappi.Flow
	capturePorts        []string
	wantMPLSLabel       uint64
	wantOuterDstIP      string
	wantOuterSrcIP      string
	wantOuterDstUDPPort uint16
	wantOuterTTL        uint8
}

type vrfProfile int

const (
	profileUnknown vrfProfile = iota
	profileSingleVRF
	profileMultiVRF
	profileMultiVRFSkew
	profileSingleVRFECMP
	profileSingleVRFgRIBI
	profileMultiVRFIPv4ECMP
	profileMultiVRFIPv6ECMP
	profileMultiNHGIPv6
)

// configureDUT configures the DUT with base port interfaces, subinterfaces, and VRF assignments. It also applies required hardware initialization, vendor-specific port settings, and static ARP entries needed for gRIBI next-hop resolution. It returns the list of configured VRF names.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) []string {
	t.Helper()
	dp1 := dut.Port(t, "port1")
	dp2 := dut.Port(t, "port2")
	dp3 := dut.Port(t, "port3")
	dp4 := dut.Port(t, "port4")
	d := gnmi.OC()

	vrfBatch := new(gnmi.SetBatch)
	configureHardwareInit(t, dut)
	configureMPLSoUDPTunnelPort(t, dut)
	// Create VRFs + PBF (true enables policy-based forwarding rules)
	vrfsList := cfgplugins.CreateVRFs(t, dut, vrfBatch, cfgplugins.VRFConfig{VRFCount: numVRFs})
	portList := []*ondatra.Port{dp1, dp2, dp3, dp4}
	dutPortAttrs := []attrs.Attributes{dutPort1, dutPort2, dutPort3, dutPort4}

	for idx, a := range dutPortAttrs {
		p := portList[idx]
		intf := a.NewOCInterface(p.Name(), dut)
		// Vendors for which the LR4 PMD workaround/logic MUST apply
		applyPMDVendors := map[ondatra.Vendor]bool{
			ondatra.ARISTA: true,
			// Add more if needed
		}
		// Vendor/PMD-specific port speed configuration
		if p.PMD() == ondatra.PMD100GBASELR4 && applyPMDVendors[dut.Vendor()] {
			e := intf.GetOrCreateEthernet()
			if !deviations.AutoNegotiateUnsupported(dut) {
				e.AutoNegotiate = ygot.Bool(false)
			}
			if !deviations.DuplexModeUnsupported(dut) {
				e.DuplexMode = oc.Ethernet_DuplexMode_FULL
			}
			if !deviations.PortSpeedUnsupported(dut) {
				e.PortSpeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
			}
		}
		gnmi.BatchUpdate(vrfBatch, d.Interface(p.Name()).Config(), intf)
		t.Logf("Configured DUT port %s (%s)", p.Name(), a.Desc)
	}

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.InterfaceConfigVRFBeforeAddress(dut) {
		t.Log("Configure/update Network Instance")
		dutConfNIPath := d.NetworkInstance(deviations.DefaultNetworkInstance(dut))
		gnmi.Replace(t, dut, dutConfNIPath.Type().Config(), oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE)
	}
	// configure 16 L3 subinterfaces under DUT port#1 & 2 and assign them to DEFAULT vrf
	configureDUTSubinterfaces(t, vrfBatch, new(oc.Root), dut, dp1, dutV4AddrPfx1, dutV6AddrPfx1, startVLANPort1)
	configureDUTSubinterfaces(t, vrfBatch, new(oc.Root), dut, dp2, dutV4AddrPfx2, dutV6AddrPfx2, startVLANPort2)

	// configure an L3 subinterface without vlan tagging under DUT port#3 & 4
	createDUTSubinterface(t, vrfBatch, new(oc.Root), dut, dp3, 0, 0, dutPort3.IPv4, dutPort3.IPv6)
	createDUTSubinterface(t, vrfBatch, new(oc.Root), dut, dp4, 0, 0, dutPort4.IPv4, dutPort4.IPv6)
	for indx := 0; indx < numVRFs+1; indx++ {
		if indx != 0 {
			cfgplugins.AssignInterfaceToNetworkInstance(t, vrfBatch, dut, dp1.Name(), &cfgplugins.NetworkInstanceParams{Name: fmt.Sprintf("VRF_%04d", indx), Default: false}, uint32(indx), true)
			cfgplugins.AssignInterfaceToNetworkInstance(t, vrfBatch, dut, dp2.Name(), &cfgplugins.NetworkInstanceParams{Name: fmt.Sprintf("VRF_%04d", indx), Default: false}, uint32(indx), true)
		}
	}
	vrfBatch.Set(t, dut)
	// Set static ARP for gRIBI NH MAC resolution
	switch {
	case deviations.GRIBIMACOverrideWithStaticARP(dut):
		staticARPWithSecondaryIP(t, dut)
	case deviations.GRIBIMACOverrideStaticARPStaticRoute(dut):
		staticARPWithUniversalIP(t, dut, vrfsList, []string{"port3", "port4"}, dstIP, routeV4PrfLen, dstMac, "ipv4", 0)
	}
	return vrfsList
}

// createDUTSubinterface creates a single subinterface on the given DUT port, optionally configures VLAN tagging, IPv4, and IPv6 addresses, and stages the configuration into the provided GNMI SetBatch.
func createDUTSubinterface(t *testing.T, vrfBatch *gnmi.SetBatch, d *oc.Root, dut *ondatra.DUTDevice, dutPort *ondatra.Port, index uint32, vlanID uint16, ipv4Addr, ipv6Addr string) {
	t.Helper()
	ifName := dutPort.Name()
	i := d.GetOrCreateInterface(dutPort.Name())
	s := i.GetOrCreateSubinterface(index)
	if vlanID != 0 {
		if deviations.DeprecatedVlanID(dut) {
			s.GetOrCreateVlan().VlanId = oc.UnionUint16(vlanID)
		} else {
			s.GetOrCreateVlan().GetOrCreateMatch().GetOrCreateSingleTagged().VlanId = ygot.Uint16(vlanID)
		}
	}
	s4 := s.GetOrCreateIpv4()
	a4 := s4.GetOrCreateAddress(ipv4Addr)
	a4.PrefixLength = ygot.Uint8(uint8(v4PrefixLen))
	if deviations.InterfaceEnabled(dut) {
		s4.Enabled = ygot.Bool(true)
	}
	s6 := s.GetOrCreateIpv6()
	a6 := s6.GetOrCreateAddress(ipv6Addr)
	a6.PrefixLength = ygot.Uint8(uint8(v6PrefixLen))
	if deviations.InterfaceEnabled(dut) {
		s6.Enabled = ygot.Bool(true)
	}
	gnmi.BatchUpdate(vrfBatch, gnmi.OC().Interface(ifName).Subinterface(index).Config(), s)
}

// configureDUTSubinterfaces creates multiple VLAN-based subinterfaces on the given DUT port. Each subinterface is assigned IPv4 and IPv6 addresses derived from the provided prefix formats and staged into the GNMI SetBatch.
func configureDUTSubinterfaces(t *testing.T, vrfBatch *gnmi.SetBatch, d *oc.Root, dut *ondatra.DUTDevice, dutPort *ondatra.Port, prefixFmtV4, prefixFmtV6 string, startVLANPort int) {
	t.Helper()
	// The 32 logical ingress interfaces (16 VLANs × 2 ports) are mapped to VRFs as per scale profiles for traffic classification and forwarding validation.
	// Each VLAN subinterface is configured with both IPv4 and IPv6 addresses derived from prefixFmtV4 and prefixFmtV6 patterns.
	dutIPs, err := iputil.GenerateIPsWithStep(prefixFmtV4, numVRFs, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate DUT IPs: %v", err)
	}
	dutIPsV6, err := iputil.GenerateIPv6sWithStep(prefixFmtV6, numVRFs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate DUT IPv6s: %v", err)
	}
	for i := range numVRFs {
		index := uint32(i + 1)
		vlanID := uint16(startVLANPort + i)
		if deviations.NoMixOfTaggedAndUntaggedSubinterfaces(dut) {
			vlanID++
		}
		createDUTSubinterface(t, vrfBatch, d, dut, dutPort, index, vlanID, dutIPs[i], dutIPsV6[i])
	}
}

// configureMPLSoUDPTunnelPort sets the outer UDP destination port used for MPLS-over-UDP
// encapsulation. Devices with GribiEncapHeaderUnsupported ignore the dst-udp-port
// programmed in the gRIBI encap header and send outer UDP destination port 0, so per the
// test README the tunnel type "mpls-over-udp udp destination port 6635" is set via CLI.
func configureMPLSoUDPTunnelPort(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if !deviations.GribiEncapHeaderUnsupported(dut) {
		return
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("tunnel type mpls-over-udp udp destination port %d\n", outerDstUDPPort))
	case ondatra.CISCO:
		helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("nve overlay-encap guev1 udp-port destination mpls %d\n", outerDstUDPPort))
	default:
		t.Fatalf("Unsupported vendor %s for native command support for deviation 'GribiEncapHeaderUnsupported'", dut.Vendor())
	}
}

// configureHardwareInit sets up the initial hardware configuration on the DUT. It pushes hardware initialization configs for VRF Selection Extended feature and Policy Forwarding feature.
func configureHardwareInit(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	hardwareVrfCfg := cfgplugins.NewDUTHardwareInit(t, dut, cfgplugins.FeatureVrfSelectionExtended)
	hardwarePfCfg := cfgplugins.NewDUTHardwareInit(t, dut, cfgplugins.FeaturePolicyForwarding)
	if hardwareVrfCfg == "" || hardwarePfCfg == "" {
		return
	}
	cfgplugins.PushDUTHardwareInitConfig(t, dut, hardwareVrfCfg)
	cfgplugins.PushDUTHardwareInitConfig(t, dut, hardwarePfCfg)
	if deviations.VendorPreConfigRequired(dut) {
		cfgplugins.ConfigureDecapVrfSelection(t, dut)
	}
}

// createATEDevice creates a single ATE device with Ethernet, optional VLAN, IPv4, and IPv6 configuration, and attaches it to the specified ATE port.
func createATEDevice(t *testing.T, ateConfig gosnappi.Config, atePort *ondatra.Port, vlanID uint16, Name, MAC, dutIPv4, ateIPv4, dutIPv6, ateIPv6 string) {
	t.Helper()
	dev := ateConfig.Devices().Add().SetName(Name + ".Dev")
	eth := dev.Ethernets().Add().SetName(Name + ".Eth").SetMac(MAC)
	eth.Connection().SetPortName(atePort.ID())
	// Only add VLAN if vlanID > 0 (untagged physical interface otherwise)
	if vlanID > 0 {
		eth.Vlans().Add().SetName(Name).SetId(uint32(vlanID))
	}
	eth.Ipv4Addresses().Add().SetName(Name + ".IPv4").SetAddress(ateIPv4).SetGateway(dutIPv4).SetPrefix(uint32(v4PrefixLen))
	eth.Ipv6Addresses().Add().SetName(Name + ".IPv6").SetAddress(ateIPv6).SetGateway(dutIPv6).SetPrefix(uint32(v6PrefixLen))
}

// mustConfigureATESubinterfaces creates multiple VLAN-based ATE subinterfaces with IPv4 and IPv6 addressing on the specified ATE port. It returns the list of generated ATE device/interface names and fails the test on any configuration error.
func mustConfigureATESubinterfaces(t *testing.T, ateConfig gosnappi.Config, atePort *ondatra.Port, dut *ondatra.DUTDevice, Name, Mac, dutPfxFmtV4, atePfxFmtV4, dutPfxFmtV6, atePfxFmtV6 string, startVLANPort int) []string {
	t.Helper()
	interfaceNamesList := []string{}
	dutIPsV6, err := iputil.GenerateIPv6sWithStep(dutPfxFmtV6, numVRFs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate DUT IPv6s: %v", err)
	}
	otgIPsV6, err := iputil.GenerateIPv6sWithStep(atePfxFmtV6, numVRFs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate OTG IPv6s: %v", err)
	}
	dutIPsV4, err := iputil.GenerateIPsWithStep(dutPfxFmtV4, numVRFs, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate DUT IPv4s: %v", err)
	}
	otgIPsV4, err := iputil.GenerateIPsWithStep(atePfxFmtV4, numVRFs, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate OTG IPv4s: %v", err)
	}
	for i := range numVRFs {
		vlanID := uint16(startVLANPort + i)
		if deviations.NoMixOfTaggedAndUntaggedSubinterfaces(dut) {
			vlanID++
		}

		name := fmt.Sprintf("%s-%d", Name, i)
		mac, err := iputil.IncrementMAC(Mac, i+1)
		if err != nil {
			t.Fatalf("%s", err)
		}
		interfaceNamesList = append(interfaceNamesList, name)
		createATEDevice(t, ateConfig, atePort, vlanID, name, mac, dutIPsV4[i], otgIPsV4[i], dutIPsV6[i], otgIPsV6[i])
	}

	return interfaceNamesList
}

// configureOTG builds and returns the OTG configuration for all ATE ports, including base interfaces, VLAN subinterfaces, and IP addressing. It also applies Layer1 settings for 100GBASE-LR4 ports when required. The function returns the OTG config and the list of subinterface device names.
func configureOTG(t *testing.T, ate *ondatra.ATEDevice, dut *ondatra.DUTDevice) (gosnappi.Config, []string) {
	t.Helper()
	ateConfig := gosnappi.NewConfig()
	ap1 := ate.Port(t, "port1")
	ap2 := ate.Port(t, "port2")
	ap3 := ate.Port(t, "port3")
	ap4 := ate.Port(t, "port4")

	ateConfig.Ports().Add().SetName(ap1.ID())
	ateConfig.Ports().Add().SetName(ap2.ID())
	ateConfig.Ports().Add().SetName(ap3.ID())
	ateConfig.Ports().Add().SetName(ap4.ID())

	createATEDevice(t, ateConfig, ap1, 0, atePort1.Name, atePort1.MAC, dutPort1.IPv4, atePort1.IPv4, dutPort1.IPv6, atePort1.IPv6)
	createATEDevice(t, ateConfig, ap2, 0, atePort2.Name, atePort2.MAC, dutPort2.IPv4, atePort2.IPv4, dutPort2.IPv6, atePort2.IPv6)
	createATEDevice(t, ateConfig, ap3, 0, atePort3.Name, atePort3.MAC, dutPort3.IPv4, atePort3.IPv4, dutPort3.IPv6, atePort3.IPv6)
	createATEDevice(t, ateConfig, ap4, 0, atePort4.Name, atePort4.MAC, dutPort4.IPv4, atePort4.IPv4, dutPort4.IPv6, atePort4.IPv6)
	// subIntfIPs is a []string slice with ATE IPv6 addresses for all the subInterfaces
	interfaceNamesList := mustConfigureATESubinterfaces(t, ateConfig, ap1, dut, atePort1.Name, atePort1.MAC, dutV4AddrPfx1, ateV4AddrPfx1, dutV6AddrPfx1, ateV6AddrPfx1, startVLANPort1)
	mustConfigureATESubinterfaces(t, ateConfig, ap2, dut, atePort2.Name, atePort2.MAC, dutV4AddrPfx2, ateV4AddrPfx2, dutV6AddrPfx2, ateV6AddrPfx2, startVLANPort2)
	var pmd100GBASELR4 []string
	for _, p := range ateConfig.Ports().Items() {
		port := ate.Port(t, p.Name())
		if port.PMD() == ondatra.PMD100GBASELR4 {
			pmd100GBASELR4 = append(pmd100GBASELR4, port.ID())
		}
	}
	if len(pmd100GBASELR4) > 0 {
		l1Settings := ateConfig.Layer1().Add().SetName("L1").SetPortNames(pmd100GBASELR4)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		autoNegotiate := l1Settings.AutoNegotiation()
		autoNegotiate.SetRsFec(false)
	}
	return ateConfig, interfaceNamesList
}

// programBasicEntries programs baseline gRIBI entries including NextHops,
// NextHopGroups, and tunnel-resolution IPv4/IPv6 routes in the default
// network instance. It sets up ECMP forwarding across port3 and port4 for
// MPLS-in-UDP testing.
func programBasicEntries(t *testing.T, dut *ondatra.DUTDevice, c *gribi.Client, tunnelCount int) ([]string, []string) {
	t.Helper()
	if tunnelCount <= 0 {
		t.Fatalf("tunnelCount must be > 0, got %d", tunnelCount)
	}
	defaultNI := deviations.DefaultNetworkInstance(dut)
	var (
		tV4DstLists []string
		tV6DstLists []string
	)
	// Generate tunnel destination IPs.
	tunnelPrefixV6, err := iputil.GenerateIPv6sWithStep(outerIPv6Dst, tunnelCount, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate IPv6 tunnel destinations: %v", err)
	}
	tV6DstLists = append(tV6DstLists, tunnelPrefixV6...)
	tunnelPrefixV4, err := iputil.GenerateIPsWithStep(outerIPv4Dst, tunnelCount, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate IPv4 tunnel destinations: %v", err)
	}
	tV4DstLists = append(tV4DstLists, tunnelPrefixV4...)
	otgDummyIPs := map[string]string{
		dut.Port(t, "port3").Name(): otgPort3DummyIP.IPv4,
		dut.Port(t, "port4").Name(): otgPort4DummyIP.IPv4,
	}
	// ------------------------------------------------------------------
	// Create only TWO NHs.
	// ------------------------------------------------------------------
	nhIDs := []uint64{
		nhBaseValue,
		nhBaseValue + 1,
	}
	allEntries := make([]fluent.GRIBIEntry, 0, tunnelCount*2+3)
	for i, portName := range []string{"port3", "port4"} {
		port := dut.Port(t, portName)
		switch {
		case deviations.GRIBIMACOverrideWithStaticARP(dut):
			nh, _ := gribi.NHEntry(nhIDs[i], "MACwithIp", defaultNI, fluent.InstalledInFIB,
				&gribi.NHOptions{
					Dest: otgDummyIPs[port.Name()],
					Mac:  dstMac,
				})
			allEntries = append(allEntries, nh)
		case deviations.GRIBIMACOverrideStaticARPStaticRoute(dut):
			nh, _ := gribi.NHEntry(nhIDs[i], "MACwithInterface", defaultNI, fluent.InstalledInFIB,
				&gribi.NHOptions{
					Interface: port.Name(),
					Mac:       dstMac,
					Dest:      dstIP,
				},
			)
			allEntries = append(allEntries, nh)
		default:
			nh, _ := gribi.NHEntry(nhIDs[i], "MACwithInterface", defaultNI, fluent.InstalledInFIB,
				&gribi.NHOptions{
					Interface: port.Name(),
					Mac:       dstMac,
				},
			)
			allEntries = append(allEntries, nh)
		}
	}
	// ------------------------------------------------------------------
	// Create ONE NHG.
	// ------------------------------------------------------------------
	underlayNHGID := nhgBaseValue
	nhMap := map[uint64]uint64{
		nhIDs[0]: 1,
		nhIDs[1]: 1,
	}
	nhg, _ := gribi.NHGEntry(underlayNHGID, nhMap, defaultNI, fluent.InstalledInFIB)
	allEntries = append(allEntries, nhg)
	// ------------------------------------------------------------------
	// Install tunnel-resolution routes.
	// Every tunnel destination points to the SAME NHG.
	// ------------------------------------------------------------------
	for i := 0; i < tunnelCount; i++ {
		allEntries = append(allEntries,
			fluent.IPv4Entry().WithNetworkInstance(defaultNI).WithPrefix(tunnelPrefixV4[i]+routeV4PrfLen).WithNextHopGroup(underlayNHGID),
			fluent.IPv6Entry().WithNetworkInstance(defaultNI).WithPrefix(tunnelPrefixV6[i]+routeV6PrfLen).WithNextHopGroup(underlayNHGID),
		)
	}
	for _, batch := range splitEntries(allEntries, gribiBatchSize) {
		c.AddEntries(t, batch, nil)
	}
	t.Logf("Installed %d tunnel-resolution routes using NHG %d", tunnelCount*2, underlayNHGID)
	return tV4DstLists, tV6DstLists
}

// programMPLSinUDPEntries programs gRIBI NextHop and NextHopGroup entries for MPLS-in-UDP encapsulation using IPv6 outer headers. It creates a shared encapsulating NextHop and multiple NHGs that reference it.
func programMPLSinUDPEntries(t *testing.T, dut *ondatra.DUTDevice, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs int, vrfs []string, outerIPv6Src, outerIPv6Dst string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, []uint64) {
	t.Helper()
	entries := make([]fluent.GRIBIEntry, 0, 1+2*totalNHGs*len(vrfs))
	entries = append(entries,
		fluent.NextHopEntry().
			WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			WithIndex(nextHopID).
			AddEncapHeader(
				fluent.MPLSEncapHeader().WithLabels(labelValue),
				fluent.UDPV6EncapHeader().
					WithSrcIP(outerIPv6Src).
					WithDstIP(outerIPv6Dst).
					WithDstUDPPort(uint64(outerDstUDPPort)).
					WithIPTTL(uint64(outerTTL)).
					WithDSCP(uint64(outerDSCP)),
			),
	)
	for vrfIdx := range vrfs {
		for i := 0; i < totalNHGs; i++ {
			// Unique NHG per
			nextHopGroupID := nextHopGroupID + uint64(vrfIdx*totalNHGs+i)
			// Add NHG referencing the single nextHopID
			entries = append(entries, fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nextHopGroupID).AddNextHop(nextHopID, 1))
		}
	}

	return entries, []uint64{labelValue}
}

// expectedMPLSinUDPOpResults builds the expected gRIBI OperationResults for MPLS-in-UDP Profile 5 validation. It generates the baseline Add and Delete results.
func expectedMPLSinUDPOpResults(t *testing.T, nextHopID, nextHopGroupID uint64, totalNHGs, totalPrefixes int, baseIPv4, baseIPv6 string, vrfs []string) (adds, dels []*client.OpResult) {
	t.Helper()

	adds = make([]*client.OpResult, 0)
	dels = make([]*client.OpResult, 0)

	// Step 1: One NH (shared)
	adds = append(adds, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
	dels = append(dels, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())

	// Step 2: NHGs (unique per VRF+i)
	for vrfIdx := range vrfs {
		for i := 0; i < totalNHGs; i++ {
			nextHopGroupID := nextHopGroupID + uint64(vrfIdx*totalNHGs+i)
			adds = append(adds, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
			dels = append(dels, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
		}
	}

	// Step 3: IPv4 routes (num per VRF)
	numV4 := totalPrefixes / 2
	if numV4 > 0 {
		totalV4 := numV4 * len(vrfs)
		ipv4List, err := iputil.GenerateIPsWithStep(baseIPv4, totalV4, intStepV4)
		if err != nil {
			t.Fatalf("GenerateIPsWithStep(v4) failed: %v", err)
		}
		for vrfIdx := range vrfs {
			for i := 0; i < numV4; i++ {
				idx := vrfIdx*numV4 + i
				prefix := ipv4List[idx] + routeV4PrfLen

				adds = append(adds, fluent.OperationResult().WithIPv4Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
				dels = append(dels, fluent.OperationResult().WithIPv4Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			}
		}
	}

	// Step 4: IPv6 routes (num per VRF)
	numV6 := totalPrefixes - numV4
	if numV6 > 0 {
		totalV6 := numV6 * len(vrfs)
		ipv6List, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalV6, intStepV6)
		if err != nil {
			t.Fatalf("GenerateIPv6sWithStep(v6) failed: %v", err)
		}
		for vrfIdx := range vrfs {
			for i := 0; i < numV6; i++ {
				idx := vrfIdx*numV6 + i
				prefix := ipv6List[idx] + routeV6PrfLen
				adds = append(adds, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
				dels = append(dels, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			}
		}
	}

	// Step 5: Reverse deletes (routes → NHGs → NH)
	slices.Reverse(dels)

	return adds, dels
}

// programProfile4MPLSinUDP programs gRIBI entries for MPLS-in-UDP encapsulation. It installs a NextHop that performs MPLS-in-UDP encapsulation with the provided outer IPv6 and UDP header attributes, associates multiple NextHopGroups (NHGs) with that NextHop, and finally installs IPv6 /128 routes pointing to each NHG.
func programProfile4MPLSinUDP(t *testing.T, dut *ondatra.DUTDevice, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs, nhsPerNHG int, vrfs []string, outerIPv6Src, outerIPv6Dst string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, []uint64) {
	t.Helper()
	entries := make([]fluent.GRIBIEntry, 0)
	// One tunnel destination per VRF (shared across NHGs)
	vrfOuterDst, err := iputil.GenerateIPv6sWithStep(outerIPv6Dst, totalNHGs*len(vrfs), intStepV6)
	if err != nil {
		t.Fatalf("failed to generate vrfOuterDst IPv6s: %v", err)
	}

	nhVal := nextHopID
	nhgVal := nextHopGroupID
	for vrfIdx := range vrfs {
		for i := 0; i < totalNHGs*nhsPerNHG; i++ {
			entries = append(entries,
				fluent.NextHopEntry().
					WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
					WithIndex(nhVal).
					AddEncapHeader(
						fluent.MPLSEncapHeader().WithLabels(labelValue),
						fluent.UDPV6EncapHeader().
							WithSrcIP(outerIPv6Src).
							WithDstIP(vrfOuterDst[vrfIdx]).
							WithDstUDPPort(uint64(outerDstUDPPort)).
							WithIPTTL(uint64(outerTTL)).
							WithDSCP(uint64(outerDSCP)),
					),
			)
			nhVal++
		}

		// ----Create NHGs (8 NHs per NHG) ----
		baseNH := nhVal - uint64(totalNHGs*nhsPerNHG)

		for g := 0; g < totalNHGs; g++ {
			for n := 0; n < nhsPerNHG; n++ {
				nhID := baseNH + uint64(g*nhsPerNHG+n)
				entries = append(entries, fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nhgVal).AddNextHop(nhID, 1))
			}
			nhgVal++
		}
	}
	return entries, []uint64{labelValue}
}

// expectedProfile4MPLSinUDPOpResults builds the expected gRIBI OperationResults for MPLS-in-UDP Profile 4 validation.
func expectedProfile4MPLSinUDPOpResults(t *testing.T, nextHopID, nextHopGroupID uint64, totalNHGs, totalPrefixes, nhsPerNHG int, baseIPv4, baseIPv6 string, vrfs []string) (adds, dels []*client.OpResult) {
	t.Helper()
	adds = make([]*client.OpResult, 0)
	dels = make([]*client.OpResult, 0)
	var nhVal uint64 = nextHopID
	var nhgVal uint64 = nextHopGroupID

	// -----------------------------
	// NHs and NHGs
	// -----------------------------
	for range vrfs {
		// ---- NHs: numNHGs * 8 per VRF ----
		for i := 0; i < totalNHGs*nhsPerNHG; i++ {
			adds = append(adds, fluent.OperationResult().WithNextHopOperation(nhVal).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
			dels = append(dels, fluent.OperationResult().WithNextHopOperation(nhVal).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			nhVal++
		}

		// ---- NHGs: one add per NHG ----
		for g := 0; g < totalNHGs; g++ {
			adds = append(adds, fluent.OperationResult().WithNextHopGroupOperation(nhgVal).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
			dels = append(dels, fluent.OperationResult().WithNextHopGroupOperation(nhgVal).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			nhgVal++
		}
	}

	// -----------------------------
	// IPv4 routes
	// -----------------------------
	numV4 := totalPrefixes / 2
	if numV4 > 0 {
		totalV4 := numV4 * len(vrfs)
		ipv4List, err := iputil.GenerateIPsWithStep(baseIPv4, totalV4, intStepV4)
		if err != nil {
			t.Fatalf("GenerateIPsWithStep(v4) failed: %v", err)
		}
		for vrfIdx := range vrfs {
			for i := 0; i < numV4; i++ {
				idx := vrfIdx*numV4 + i
				prefix := ipv4List[idx] + routeV4PrfLen
				adds = append(adds, fluent.OperationResult().WithIPv4Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
				dels = append(dels, fluent.OperationResult().WithIPv4Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			}
		}
	}

	// -----------------------------
	// IPv6 routes
	// -----------------------------
	numV6 := totalPrefixes - numV4
	if numV6 > 0 {
		totalV6 := numV6 * len(vrfs)
		ipv6List, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalV6, intStepV6)
		if err != nil {
			t.Fatalf("GenerateIPv6sWithStep(v6) failed: %v", err)
		}

		for vrfIdx := range vrfs {
			for i := 0; i < numV6; i++ {
				idx := vrfIdx*numV6 + i
				prefix := ipv6List[idx] + routeV6PrfLen
				adds = append(adds, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
				dels = append(dels, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			}
		}
	}
	slices.Reverse(dels)

	return adds, dels
}

// buildProfile4IPv4Routes generates IPv4 route entries for Profile 4.
func buildProfile4IPv4Routes(t *testing.T, dut *ondatra.DUTDevice, totalNHGs, routesPerNHG int, baseIPv4 string, vrfs []string, nextHopGroupID uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	totalEntries := totalNHGs * len(vrfs)
	vrfV4PfxMap := make(map[string][]string)
	ipv4List, err := iputil.GenerateIPsWithStep(baseIPv4, totalEntries, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate IPv4 prefixes: %v", err)
	}

	entries := make([]fluent.GRIBIEntry, 0, totalEntries)
	nhgsPerVRF := (totalNHGs + routesPerNHG - 1) / routesPerNHG
	for vrfIdx, vrf := range vrfs {
		vrfNHGBase := nextHopGroupID + uint64(vrfIdx*nhgsPerVRF)
		for i := 0; i < totalNHGs; i++ {
			idx := vrfIdx*totalNHGs + i
			ip := ipv4List[idx]
			prefix := ip + routeV4PrfLen
			vrfV4PfxMap[vrf] = append(vrfV4PfxMap[vrf], ip)
			nhgID := vrfNHGBase + uint64(i/routesPerNHG)
			entries = append(entries, fluent.IPv4Entry().WithNetworkInstance(vrf).WithPrefix(prefix).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
		}
	}

	return entries, vrfV4PfxMap
}

// buildProfile4IPv6Routes generates IPv6 route entries for Profile 4.
func buildProfile4IPv6Routes(t *testing.T, dut *ondatra.DUTDevice, totalNHGs, routesPerNHG int, baseIPv6 string, vrfs []string, nextHopGroupID uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	totalEntries := totalNHGs * len(vrfs)
	vrfV6PfxMap := make(map[string][]string)

	ipv6List, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalEntries, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate IPv6 prefixes: %v", err)
	}

	entries := make([]fluent.GRIBIEntry, 0, totalEntries)
	nhgsPerVRF := (totalNHGs + routesPerNHG - 1) / routesPerNHG
	for vrfIdx, vrf := range vrfs {
		vrfNHGBase := nextHopGroupID + uint64(vrfIdx*nhgsPerVRF)
		for i := 0; i < totalNHGs; i++ {
			idx := vrfIdx*totalNHGs + i
			ip := ipv6List[idx]
			prefix := ip + routeV6PrfLen
			vrfV6PfxMap[vrf] = append(vrfV6PfxMap[vrf], ip)
			entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrf).WithPrefix(prefix).WithNextHopGroup(vrfNHGBase).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
		}
	}

	return entries, vrfV6PfxMap
}

// buildProfileRoutes builds IPv4 or IPv6 route entries distributed across the specified VRFs and maps each route to a NextHopGroup. It returns the gRIBI route entries and a map of VRFs to their generated destination prefixes.
func buildProfileRoutes(t *testing.T, dut *ondatra.DUTDevice, totalNHs, routesPerNHG int, baseIP, flowType string, vrfs []string, nextHopGroupID uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	if len(vrfs) == 0 {
		t.Fatal("no VRFs supplied")
	}
	if routesPerNHG <= 0 {
		t.Fatal("routesPerNHG must be greater than zero")
	}
	if totalNHs%routesPerNHG != 0 {
		t.Fatalf("invalid configuration: totalNHs=%d must be divisible by routesPerNHG=%d", totalNHs, routesPerNHG)
	}
	totalNHGs := totalNHs / routesPerNHG
	// Distribute NHGs across VRFs.
	vrfCount := len(vrfs)
	if totalNHGs < vrfCount {
		t.Fatalf("invalid configuration: totalNHGs (%d) must be >= VRFs (%d)", totalNHGs, vrfCount)
	}
	baseNHGsPerVRF := totalNHGs / vrfCount
	extraNHGs := totalNHGs % vrfCount
	maxNHGsPerVRF := baseNHGsPerVRF
	if extraNHGs > 0 {
		maxNHGsPerVRF++
	}
	numPrefixes := maxNHGsPerVRF * routesPerNHG
	var (
		reusablePrefixes []string
		routePfxLen      string
		err              error
	)
	if flowType == "ipv6" {
		reusablePrefixes, err = iputil.GenerateIPv6sWithStep(baseIP, numPrefixes, intStepV6)
		routePfxLen = routeV6PrfLen
	} else {
		reusablePrefixes, err = iputil.GenerateIPsWithStep(baseIP, numPrefixes, intStepV4)
		routePfxLen = routeV4PrfLen
	}
	if err != nil {
		t.Fatalf("failed to generate reusable %s prefixes: %v", flowType, err)
	}
	entries := make([]fluent.GRIBIEntry, 0, totalNHs)
	vrfPrefixMap := make(map[string][]string)
	nhgID := nextHopGroupID
	for vrfIdx := 0; vrfIdx < vrfCount; vrfIdx++ {
		currentNHGs := baseNHGsPerVRF
		if vrfIdx < extraNHGs {
			currentNHGs++
		}
		for nhgIdx := 0; nhgIdx < currentNHGs; nhgIdx++ {
			startIdx := nhgIdx * routesPerNHG
			endIdx := startIdx + routesPerNHG
			for _, prefix := range reusablePrefixes[startIdx:endIdx] {
				vrfPrefixMap[vrfs[vrfIdx]] = append(vrfPrefixMap[vrfs[vrfIdx]], prefix)
				fullPrefix := prefix + routePfxLen
				if flowType == "ipv6" {
					entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrfs[vrfIdx]).WithPrefix(fullPrefix).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
				} else {
					entries = append(entries, fluent.IPv4Entry().WithNetworkInstance(vrfs[vrfIdx]).WithPrefix(fullPrefix).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
				}
			}
			nhgID++
		}
	}
	return entries, vrfPrefixMap
}

// buildProfile8IPv6Routes builds IPv6 route entries for Profile 8 by distributing NextHopGroups across the specified VRFs. It returns the generated gRIBI IPv6 entries and a map of VRFs to their IPv6 prefixes.
func buildProfile8IPv6Routes(t *testing.T, dut *ondatra.DUTDevice, totalNHGs, routesPerNHG int, baseIPv6 string, vrfs []string, nextHopGroupID uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	if len(vrfs) == 0 {
		t.Fatal("no VRFs supplied")
	}
	vrfCount := len(vrfs)
	if totalNHGs < vrfCount {
		t.Fatalf("invalid configuration: totalNHGs (%d) must be >= VRFs (%d)", totalNHGs, vrfCount)
	}
	baseNHGsPerVRF := totalNHGs / vrfCount
	extraNHGs := totalNHGs % vrfCount
	//--------------------------------------------------------
	// Generate one unique IPv6 prefix per route.
	//--------------------------------------------------------
	ipv6List, err := iputil.GenerateIPv6sWithStep(baseIPv6, routesPerNHG, intStepV6)
	if err != nil {
		t.Fatalf("GenerateIPv6sWithStep failed: %v", err)
	}
	entries := make([]fluent.GRIBIEntry, 0, totalPrefixes)
	vrfV6PfxMap := make(map[string][]string)
	nhgBase := nextHopGroupID
	for vrfIdx := 0; vrfIdx < vrfCount; vrfIdx++ {
		currentNHGs := baseNHGsPerVRF
		if vrfIdx < extraNHGs {
			currentNHGs++
		}
		for nhg := 0; nhg < currentNHGs; nhg++ {
			nhgID := nhgBase + uint64(nhg)
			for _, ip := range ipv6List {
				vrfV6PfxMap[vrfs[vrfIdx]] = append(vrfV6PfxMap[vrfs[vrfIdx]], ip)
				entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrfs[vrfIdx]).WithPrefix(ip+routeV6PrfLen).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
			}
		}
		nhgBase += uint64(currentNHGs)
	}
	return entries, vrfV6PfxMap
}

// programMPLSinUDPMultiEntries builds gRIBI entries for MPLS-in-UDP multi-VRF programming.
func programMPLSinUDPMultiEntries(t *testing.T, dut *ondatra.DUTDevice, vrfs []string, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs int, outerIPv6Src, outerIPv6Dst string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, map[string][]string, []uint64) {
	t.Helper()
	vrfMultiPfxMap := make(map[string][]string)
	defaultNI := deviations.DefaultNetworkInstance(dut)
	entries := make([]fluent.GRIBIEntry, 0, totalNHGs)
	// Pre-generate all prefixes
	prefixIPv6s, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalPrefixes, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate prefixIPv6s: %v", err)
	}
	entries = append(entries,
		fluent.
			NextHopEntry().
			WithNetworkInstance(defaultNI).
			WithIndex(nextHopID).
			AddEncapHeader(
				fluent.MPLSEncapHeader().WithLabels(labelValue),
				fluent.UDPV6EncapHeader().
					WithSrcIP(outerIPv6Src).
					WithDstIP(outerIPv6Dst).
					WithDstUDPPort(uint64(outerDstUDPPort)).
					WithIPTTL(uint64(outerTTL)).
					WithDSCP(uint64(outerDSCP)),
			),
	)
	vrfNhgsCount := totalNHGs / len(vrfs)
	for vrfIdx, vrfName := range vrfs {
		for i := 0; i < vrfNhgsCount; i++ {
			// Unique NHG per (vrf, i):
			nextHopGroupID := nextHopGroupID + uint64(i+vrfIdx+totalNHGs)
			// Add NHG referencing the single nextHopID
			entries = append(entries, fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nextHopGroupID).AddNextHop(nextHopID, 1))
			vrfMultiPfxMap[vrfName] = append(vrfMultiPfxMap[vrfName], prefixIPv6s[i])
			prefixStr := prefixIPv6s[i] + routeV6PrfLen
			entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrfName).WithPrefix(prefixStr).WithNextHopGroup(nextHopGroupID).WithNextHopGroupNetworkInstance(defaultNI))

		}
	}

	return entries, vrfMultiPfxMap, []uint64{labelValue}
}

// expectedMPLSinUDPMultiOpResults builds the expected Add and Delete OperationResults for MPLS-in-UDP multi-VRF programming.
func expectedMPLSinUDPMultiOpResults(t *testing.T, vrfs []string, nextHopID, nextHopGroupID uint64, totalNHGs int) (adds, dels []*client.OpResult) {
	t.Helper()
	prefixIPv6s, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalPrefixes, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate IPv6s: %v", err)
	}
	adds = make([]*client.OpResult, 0)
	dels = make([]*client.OpResult, 0)

	adds = append(adds, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
	dels = append(dels, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
	vrfNhgsCount := totalNHGs / len(vrfs)
	for vrfIdx := range vrfs {
		for i := 0; i < vrfNhgsCount; i++ {
			nextHopGroupID := nextHopGroupID + uint64(i+vrfIdx+totalNHGs)
			adds = append(adds, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
			dels = append(dels, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
			// IPv6 Route
			prefix := prefixIPv6s[i] + routeV6PrfLen

			adds = append(adds, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
			dels = append(dels, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())

		}
	}
	// Reverse deletes (routes → NHGs → NH)
	slices.Reverse(dels)
	return adds, dels
}

// programProfileMultiVRFECMP builds Profile ECMP gRIBI NextHop and NextHopGroup entries across the specified VRFs. It returns the generated gRIBI entries and the outer source IP addresses used for encapsulation.
func programProfileMultiVRFECMP(t *testing.T, dut *ondatra.DUTDevice, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs, nhsPerNHG int, vrfs, vrfOuterDst []string, outerSrc, flowType string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, []string, []uint64) {
	t.Helper()
	var (
		srcIPs     []string
		labelLists []uint64
		err        error
	)
	if len(vrfs) == 0 {
		t.Fatal("no VRFs provided")
	}
	if totalNHGs <= 0 || nhsPerNHG <= 0 {
		t.Fatal("totalNHGs and nhsPerNHG must be greater than zero")
	}
	vrfCount := len(vrfs)
	if totalNHGs < vrfCount {
		vrfCount = totalNHGs
	}
	baseNHGsPerVRF := totalNHGs / vrfCount
	extraNHGs := totalNHGs % vrfCount
	totalNHs := totalNHGs * nhsPerNHG
	entries := make([]fluent.GRIBIEntry, 0, totalNHs+totalNHGs)
	// Generate uniqueSrcIPs tunnel source IPs and reuse/rotate them across NHs.
	if flowType == "ipv6" {
		srcIPs, err = iputil.GenerateIPv6sWithStep(outerSrc, uniqueSrcIPs, intStepV6)
	} else {
		srcIPs, err = iputil.GenerateIPsWithStep(outerSrc, uniqueSrcIPs, intStepV4)
	}
	if err != nil {
		t.Fatalf("Generate source IPs failed: %v", err)
	}
	nhVal := nextHopID
	nhgVal := nextHopGroupID
	label := labelValue
	srcIPIdx := 0
	for vrfIdx := 0; vrfIdx < vrfCount; vrfIdx++ {
		nhgsVRF := baseNHGsPerVRF
		if vrfIdx < extraNHGs {
			nhgsVRF++
		}
		baseNH := nhVal
		for nhgsIdx := 0; nhgsIdx < nhgsVRF; nhgsIdx++ {
			currentLabel := label
			label++
			labelLists = append(labelLists, currentLabel)
			for nhsIdx := 0; nhsIdx < nhsPerNHG; nhsIdx++ {
				currentSrcIP := srcIPs[srcIPIdx%uniqueSrcIPs]
				if flowType == "ipv6" {
					entries = append(entries,
						fluent.NextHopEntry().
							WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
							WithIndex(nhVal).
							AddEncapHeader(
								fluent.MPLSEncapHeader().WithLabels(currentLabel),
								fluent.UDPV6EncapHeader().
									WithSrcIP(currentSrcIP).
									WithDstIP(vrfOuterDst[vrfIdx]).
									WithDstUDPPort(uint64(outerDstUDPPort)).
									WithIPTTL(uint64(outerTTL)).
									WithDSCP(uint64(outerDSCP)),
							),
					)

				} else {
					entries = append(entries,
						fluent.NextHopEntry().
							WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
							WithIndex(nhVal).
							AddEncapHeader(
								fluent.MPLSEncapHeader().WithLabels(currentLabel),
								fluent.UDPV4EncapHeader().
									WithSrcIP(currentSrcIP).
									WithDstIP(vrfOuterDst[vrfIdx]).
									WithDstUDPPort(uint64(outerDstUDPPort)).
									WithIPTTL(uint64(outerTTL)).
									WithDSCP(uint64(outerDSCP)),
							),
					)
				}
				nhVal++
				srcIPIdx++
			}
			//------------------------------------------------
			// NHG
			//------------------------------------------------
			nhg := fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nhgVal)
			for n := 0; n < nhsPerNHG; n++ {
				nhg.AddNextHop(baseNH+uint64(nhgsIdx*nhsPerNHG+n), 1)
			}
			entries = append(entries, nhg)
			nhgVal++
		}
	}
	return entries, srcIPs, labelLists
}

// programProfile8MultiVRFIPv6MoUDP builds Profile 8 gRIBI NextHop and NextHopGroup entries for IPv6 MoUDP encapsulation across multiple VRFs. It programs 64 reusable source IPv6 addresses, 16 destination IPv6 addresses per NHG, and 16 unique MPLS labels per NHG, and returns the generated gRIBI entries and reusable source IPv6 addresses.
func programProfile8MultiVRFIPv6MoUDP(t *testing.T, dut *ondatra.DUTDevice, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs, nhsPerNHG int, vrfs []string, outerIPv6Src string, tunnelDstIPs []string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, []string, []uint64) {
	t.Helper()
	var labelList []uint64
	if len(vrfs) == 0 {
		t.Fatal("no VRFs provided")
	}
	const (
		srcIPsPerBlock = 64
		labelsPerNHG   = 16
		dstIPsPerNHG   = 16
	)
	if nhsPerNHG <= 0 {
		t.Fatal("nhsPerNHG must be > 0")
	}
	membersPerLabel := make([]int, labelsPerNHG)
	baseMembersPerLabel := nhsPerNHG / labelsPerNHG
	extraMembers := nhsPerNHG % labelsPerNHG
	for i := 0; i < labelsPerNHG; i++ {
		membersPerLabel[i] = baseMembersPerLabel
		if i < extraMembers {
			membersPerLabel[i]++
		}
	}
	vrfCount := len(vrfs)
	if totalNHGs < vrfCount {
		vrfCount = totalNHGs
	}
	//--------------------------------------------------------
	// 64 reusable source IPs
	//--------------------------------------------------------
	srcIPs, err := iputil.GenerateIPv6sWithStep(outerIPv6Src, srcIPsPerBlock, intStepV6)
	if err != nil {
		t.Fatalf("GenerateIPv6sWithStep(src) failed: %v", err)
	}
	requiredDstIPs := totalNHGs * dstIPsPerNHG
	if len(tunnelDstIPs) < requiredDstIPs {
		t.Fatalf("insufficient tunnel destination IPs for Profile 8: got %d, want >= %d", len(tunnelDstIPs), requiredDstIPs)
	}
	dstIPs := tunnelDstIPs[:requiredDstIPs]
	entries := make([]fluent.GRIBIEntry, 0)
	nhID := nextHopID
	nhgID := nextHopGroupID
	globalLabel := labelValue
	nhgGlobal := 0
	for vrfIdx := 0; vrfIdx < vrfCount; vrfIdx++ {
		baseNH := nhID
		dstBase := nhgGlobal * dstIPsPerNHG
		for labelIdx := 0; labelIdx < labelsPerNHG; labelIdx++ {
			// With fewer than labelsPerNHG members, skip labels that would have
			// no NHs so capture validation only accepts programmed labels.
			if membersPerLabel[labelIdx] == 0 {
				continue
			}
			label := globalLabel
			globalLabel++
			labelList = append(labelList, label)
			dstIP := dstIPs[dstBase+labelIdx]
			for range membersPerLabel[labelIdx] {
				entries = append(entries,
					fluent.NextHopEntry().
						WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
						WithIndex(nhID).
						AddEncapHeader(
							fluent.MPLSEncapHeader().WithLabels(label),
							fluent.UDPV6EncapHeader().
								WithSrcIP(srcIPs[(nhID-baseNH)%srcIPsPerBlock]).
								WithDstIP(dstIP).
								WithDstUDPPort(uint64(outerDstUDPPort)).
								WithIPTTL(uint64(outerTTL)).
								WithDSCP(uint64(outerDSCP)),
						),
				)
				nhID++
			}
		}
		//------------------------------------------------
		// Build one NHG with the NHs programmed above.
		//------------------------------------------------
		nhgEntry := fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nhgID)
		for i := uint64(0); i < nhID-baseNH; i++ {
			nhgEntry.AddNextHop(baseNH+i, 1)
		}
		entries = append(entries, nhgEntry)
		nhgID++
		nhgGlobal++
	}
	return entries, srcIPs, labelList
}

// staticARPWithUniversalIP programs static routes with interface-based next-hops and corresponding static ARP entries for a single destination IP across multiple VRFs and ports.
func staticARPWithUniversalIP(t *testing.T, dut *ondatra.DUTDevice, vrfsList, portList []string, sDstIP, sRoutePrfLen, sDstMac, protoType string, indx int) {
	t.Helper()
	sb := new(gnmi.SetBatch)
	for v, vrfName := range vrfsList {
		protoPath := gnmi.OC().NetworkInstance(vrfName).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
		proto := &oc.NetworkInstance_Protocol{Identifier: oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, Name: ygot.String(deviations.StaticProtocolName(dut))}
		gnmi.BatchUpdate(sb, protoPath.Config(), proto)

		sp := protoPath.Static(sDstIP + sRoutePrfLen)

		for i, portName := range portList {
			nhIndex := fmt.Sprintf("%d", indx+v*len(portList)+i)
			port := dut.Port(t, portName)

			// Create next-hop entry
			nh := &oc.NetworkInstance_Protocol_Static_NextHop{Index: ygot.String(nhIndex), InterfaceRef: &oc.NetworkInstance_Protocol_Static_NextHop_InterfaceRef{Interface: ygot.String(port.Name())}}

			// Add next-hop config under the static route
			gnmi.BatchUpdate(sb, sp.NextHop(nhIndex).Config(), nh)

			// Add static ARP entry for that interface
			gnmi.BatchUpdate(sb, gnmi.OC().Interface(port.Name()).Config(), configStaticArp(port.Name(), sDstIP, sDstMac, protoType))
		}
	}
	sb.Set(t, dut)
}

// validateMPLSPacketCapture analyzes a packet capture on the given OTG port and validates MPLS-in-UDP encapsulation against the expected parameters. Returns an error if validation fails.
func validateMPLSPacketCapture(t *testing.T, ate *ondatra.ATEDevice, otgPortName string, pr *packetResult, tDstLists, srcLists []string, labelLists []uint64) error {
	t.Helper()
	t.Logf("=== PACKET CAPTURE VALIDATION START for port %s ===", otgPortName)
	// Get raw packet bytes.
	packetBytes := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(otgPortName))
	if len(packetBytes) == 0 {
		return fmt.Errorf("no packet data captured on port %s", otgPortName)
	}
	t.Logf("Captured %d bytes from port %s", len(packetBytes), otgPortName)
	// Write capture to temporary pcap file.
	tmpFile, err := os.CreateTemp("", "*.pcap")
	if err != nil {
		return fmt.Errorf("could not create temporary pcap file: %v", err)
	}
	defer os.Remove(tmpFile.Name())
	defer tmpFile.Close()
	if _, err := tmpFile.Write(packetBytes); err != nil {
		return fmt.Errorf("could not write packet data: %v", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("could not close temporary pcap file: %v", err)
	}
	handle, err := pcap.OpenOffline(tmpFile.Name())
	if err != nil {
		return fmt.Errorf("could not open pcap file: %v", err)
	}
	defer handle.Close()
	packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
	var packetCount, mplsPacketCount, validMplsPacketCount int
	for packet := range packetSource.Packets() {
		packetCount++
		// Validate outer UDP header.
		udpLayer := packet.Layer(layers.LayerTypeUDP)
		if udpLayer == nil {
			if packetCount <= 5 {
				t.Logf("Packet %d: Skipping non-UDP packet", packetCount)
			}
			continue
		}
		mplsPacketCount++
		// Enforce the expected outer IP version using the outermost network layer.
		// packet.Layer(IPv4/IPv6) would also match the inner (decapsulated) header,
		// e.g. inner IPv4 carried in an IPv6 tunnel.
		// Profile 6 uses IPv4; all other profiles use IPv6.
		var (
			v4Layer *layers.IPv4
			v6Layer *layers.IPv6
		)
		switch nl := packet.NetworkLayer().(type) {
		case *layers.IPv4:
			v4Layer = nl
		case *layers.IPv6:
			v6Layer = nl
		default:
			return fmt.Errorf("packet %d: UDP packet has no outer IPv4/IPv6 header", packetCount)
		}
		var (
			gotDSCP      uint8
			outerPayload []byte
			outerProto   layers.IPProtocol
		)
		if pr.outerIPv4 {
			if v4Layer == nil {
				return fmt.Errorf("packet %d: expected IPv4 outer header for Profile 6, got IPv6", packetCount)
			}
			v4 := v4Layer
			// Validate IPv4 destination.
			if !slices.Contains(tDstLists, v4.DstIP.String()) {
				return fmt.Errorf("packet %d: got IPv4 dstIP %s, want one of %v", packetCount, v4.DstIP, tDstLists)
			}
			// Validate IPv4 source.
			if len(srcLists) != 0 {
				if !slices.Contains(srcLists, v4.SrcIP.String()) {
					return fmt.Errorf("packet %d: got IPv4 src %s, want one of %v", packetCount, v4.SrcIP, srcLists)
				}
			} else if v4.SrcIP.String() != pr.srcIP {
				return fmt.Errorf("packet %d: got IPv4 srcIP %s, want %s", packetCount, v4.SrcIP, pr.srcIP)
			}
			if v4.TTL != pr.ipTTL {
				return fmt.Errorf("packet %d: got IPv4 TTL %d, want %d", packetCount, v4.TTL, pr.ipTTL)
			}
			// Extract IPv4 DSCP (upper 6 bits of TOS).
			gotDSCP = v4.TOS >> 2
			outerPayload, outerProto = v4.LayerPayload(), v4.Protocol
		} else {
			if v6Layer == nil {
				return fmt.Errorf("packet %d: expected IPv6 outer header, got IPv4", packetCount)
			}
			v6 := v6Layer
			// Validate IPv6 destination.
			if !slices.Contains(tDstLists, v6.DstIP.String()) {
				return fmt.Errorf("packet %d: got IPv6 dstIP %s, want one of %v", packetCount, v6.DstIP, tDstLists)
			}
			// Validate IPv6 source.
			if len(srcLists) != 0 {
				if !slices.Contains(srcLists, v6.SrcIP.String()) {
					return fmt.Errorf("packet %d: got IPv6 src %s, want one of %v", packetCount, v6.SrcIP, srcLists)
				}
			} else if v6.SrcIP.String() != pr.srcIP {
				return fmt.Errorf("packet %d: got IPv6 srcIP %s, want %s", packetCount, v6.SrcIP, pr.srcIP)
			}
			if v6.HopLimit != pr.ipTTL {
				return fmt.Errorf("packet %d: got IPv6 hopLimit %d, want %d", packetCount, v6.HopLimit, pr.ipTTL)
			}
			// Extract IPv6 DSCP (upper 6 bits of Traffic Class).
			gotDSCP = v6.TrafficClass >> 2
			outerPayload, outerProto = v6.LayerPayload(), v6.NextHeader
		}
		// Validate outer UDP header, decoded directly from the outer IP payload so the
		// tunnel UDP header is always checked (never an inner UDP header).
		if outerProto != layers.IPProtocolUDP {
			return fmt.Errorf("packet %d: outer IP next protocol is %v, want UDP", packetCount, outerProto)
		}
		if len(outerPayload) < 8 {
			return fmt.Errorf("packet %d: outer UDP header truncated (len=%d)", packetCount, len(outerPayload))
		}
		if gotDstPort := binary.BigEndian.Uint16(outerPayload[2:4]); gotDstPort != pr.udpDstPort {
			return fmt.Errorf("packet %d: got UDP destination port %d, want %d", packetCount, gotDstPort, pr.udpDstPort)
		}
		// Validate outer IP DSCP.
		if gotDSCP != pr.dscp {
			return fmt.Errorf("packet %d: got outer IP DSCP %d, want %d", packetCount, gotDSCP, pr.dscp)
		}
		// Extract outer UDP payload (MPLS header).
		payload := outerPayload[8:]
		if len(payload) < 4 {
			return fmt.Errorf("packet %d: UDP payload too short (len=%d)", packetCount, len(payload))
		}
		mplsHeader := binary.BigEndian.Uint32(payload[:4])
		label := (mplsHeader >> 12) & 0xFFFFF
		bos := (mplsHeader >> 8) & 0x1
		mplsTTL := mplsHeader & 0xFF
		// Validate MPLS label.
		if !slices.Contains(labelLists, uint64(label)) {
			return fmt.Errorf("packet %d: got MPLS label %d, want one of %v", packetCount, label, labelLists)
		}
		if bos != 1 {
			return fmt.Errorf("packet %d: BOS bit = %d, want 1", packetCount, bos)
		}
		expectedMPLSTTL := innerTTL - 1
		if uint32(mplsTTL) != expectedMPLSTTL {
			return fmt.Errorf("packet %d: got MPLS TTL %d, want %d", packetCount, mplsTTL, expectedMPLSTTL)
		}
		validMplsPacketCount++
		if validMplsPacketCount <= 2 {
			t.Logf("Packet %d: MPLS validation PASSED", packetCount)
		}
	}
	// Summary.
	t.Logf("=== PACKET CAPTURE VALIDATION SUMMARY ===")
	t.Logf("Total packets: %d, UDP packets: %d, Valid MPLS-in-UDP: %d", packetCount, mplsPacketCount, validMplsPacketCount)
	// Validation checks.
	switch {
	case packetCount == 0:
		return fmt.Errorf("no packets captured on port %s", otgPortName)
	case mplsPacketCount == 0:
		return fmt.Errorf("no UDP packets found on port %s", otgPortName)
	case validMplsPacketCount == 0:
		return fmt.Errorf("no valid MPLS-in-UDP packets found on port %s", otgPortName)
	default:
		// Strict tolerance aligned with README: target minimal loss (<=1%).
		allowedFailures := int(math.Ceil(float64(mplsPacketCount) * allowedLossPct / 100.0))
		invalid := mplsPacketCount - validMplsPacketCount
		if invalid > allowedFailures {
			return fmt.Errorf("too many invalid packets: %d/%d (allowed %d failures = %.2f%%)", invalid, mplsPacketCount, allowedFailures, allowedLossPct)
		}
	}
	t.Logf("Validation PASSED: %d valid MPLS-in-UDP packets", validMplsPacketCount)
	return nil
}

// mustNewGRIBIClient creates a gRIBI client, starts the session, and fails the test if the client cannot be created or started.
func mustNewGRIBIClient(t *testing.T, dut *ondatra.DUTDevice) *gribi.Client {
	t.Helper()
	c := &gribi.Client{
		DUT:         dut,
		FIBACK:      true,
		Persistence: true,
	}
	if err := c.Start(t); err != nil {
		t.Fatalf("gRIBI connection failed: %v", err)
	}
	c.BecomeLeader(t)
	return c
}

// Main test entry point.
func TestMPLSinUDPScale(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	ctx := context.Background()
	vrfsList := configureDUT(t, dut)
	ateConfig, interfaceNamesList := configureOTG(t, ate, dut)
	ate.OTG().PushConfig(t, ateConfig)
	ate.OTG().StartProtocols(t)
	// Limiting it to 100 since checking ARP for 1024 interfaces takes long time
	ifs := interfaceNamesList
	if len(ifs) >= 100 {
		ifs = ifs[:100]
	}
	cfgplugins.IsIPv4InterfaceARPresolved(t, ate, cfgplugins.AddressFamilyParams{InterfaceNames: ifs})
	cfgplugins.IsIPv6InterfaceARPresolved(t, ate, cfgplugins.AddressFamilyParams{InterfaceNames: ifs})

	dutPort1Mac := gnmi.Get(t, dut, gnmi.OC().Interface(dut.Port(t, "port1").Name()).Ethernet().MacAddress().State())
	t.Run("Profile-1-Single VRF", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, []string{deviations.DefaultNetworkInstance(dut), vrfsList[1]}, profileSingleVRF, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-2-Multi VRF", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, vrfsList, profileMultiVRF, true, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-3-Multi VRF with Skew", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, vrfsList, profileMultiVRFSkew, true, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-4-Single VRF", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, []string{deviations.DefaultNetworkInstance(dut), vrfsList[1]}, profileSingleVRFECMP, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-5-Single VRF", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, []string{deviations.DefaultNetworkInstance(dut), vrfsList[1]}, profileSingleVRFgRIBI, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-6-Multi-VRF IPv4 Tunnels - 8-way ECMP", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, vrfsList[1:p67VRFCount+1], profileMultiVRFIPv4ECMP, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-7-Multi-VRF IPv6 Tunnels - 8-way ECMP", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, vrfsList[1:p67VRFCount+1], profileMultiVRFIPv6ECMP, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
	t.Run("Profile-8-Multi-NHG MoUDP IPv6 Tunnels - 1024 Tunnels per NHG", func(t *testing.T) {
		if err := configureVRFProfiles(ctx, t, ateConfig, dut, ate, vrfsList[1:p8VRFCount+1], profileMultiNHGIPv6, false, dutPort1Mac); err != nil {
			t.Fatalf("configureVrfProfiles failed: %v", err)
		}
	})
}

// configureVRFProfiles programs and validates MPLS-in-UDP forwarding behavior for multiple VRF-based test profiles (Profile 1–5).
// It returns an error if:
//   - Infrastructure programming fails.
//   - Encapsulation validation fails.
//   - Traffic validation does not match expectations.
//   - Post-delete traffic does not fail as expected.
func configureVRFProfiles(ctx context.Context, t *testing.T, ateConfig gosnappi.Config, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, vrfs []string, profile vrfProfile, otgMultiPortCaptureSupported bool, dstmac string) error {
	t.Helper()
	c := mustNewGRIBIClient(t, dut)
	t.Cleanup(func() {
		c.FlushAll(t)
		c.Close(t)
	})
	cfg, ok := profiles[profile]
	if !ok {
		return fmt.Errorf("unsupported profile %d", profile)
	}
	totalNHGs := cfg.totalNHGs
	nhsPerNHG := cfg.nhsPerNHG
	if (profile == profileMultiVRFIPv4ECMP || profile == profileMultiVRFIPv6ECMP) && deviations.MPLSOverUDP4000NHGUnsupported(dut) && totalNHGs > maxP67NHGSupport {
		t.Logf("%s vendor deviation: Profile %d requested %d NHGs; reducing to supported limit of %d NHGs", dut.Vendor(), profile, totalNHGs, maxP67NHGSupport)
		totalNHGs = maxP67NHGSupport
	}
	if profile == profileMultiNHGIPv6 && deviations.MPLSOverUDPNHG1024NextHopsUnsupported(dut) && nhsPerNHG > maxNHCountSupport {
		t.Logf("%s vendor deviation: Profile 8 requested %d NH/NHG; reducing to supported limit of %d NH/NHG", dut.Vendor(), nhsPerNHG, maxNHCountSupport)
		nhsPerNHG = maxNHCountSupport
	}
	if profile == profileMultiNHGIPv6 && deviations.MPLSOverUDPNHG1024NextHopsUnsupported(dut) {
		if nhsPerNHG > maxP8NHForwarding {
			t.Logf("%s vendor deviation: Profile 8 requested %d NH/NHG; reducing to supported limit of %d NH/NHG", dut.Vendor(), nhsPerNHG, maxP8NHForwarding)
			nhsPerNHG = maxP8NHForwarding
		}
		maxNHGsByTotalNH := max(maxP8TotalNHs/nhsPerNHG, 1)
		if totalNHGs > maxNHGsByTotalNH {
			t.Logf("%s vendor deviation: Profile 8 reducing NHGs from %d to %d (max total NHs=%d, NH/NHG=%d)", dut.Vendor(), totalNHGs, maxNHGsByTotalNH, maxP8TotalNHs, nhsPerNHG)
			totalNHGs = maxNHGsByTotalNH
		}
	}
	// DUT subinterface VLANs are shifted by one only when NoMixOfTaggedAndUntaggedSubinterfaces is set;
	// flows must follow the same mapping.
	fa4.noMixTaggedUntagged = deviations.NoMixOfTaggedAndUntaggedSubinterfaces(dut)
	fa6.noMixTaggedUntagged = deviations.NoMixOfTaggedAndUntaggedSubinterfaces(dut)
	totalNHs := totalNHGs * nhsPerNHG
	tunnelCount := len(vrfs)
	if profile == profileMultiNHGIPv6 {
		const dstIPsPerNHG = 16
		tunnelCount = totalNHGs * dstIPsPerNHG
	}
	tV4DstLists, tV6DstLists := programBasicEntries(t, dut, c, tunnelCount)
	var (
		entries    []fluent.GRIBIEntry
		wantAdds   []*client.OpResult
		wantDels   []*client.OpResult
		flows      []gosnappi.Flow
		vrfPfxMap  map[string][]string
		srcLists   []string
		labelLists []uint64
		routeVRFs  = vrfs
	)
	// === Program MPLS-in-UDP NH & NHG entries ===
	switch profile {
	case profileMultiVRF:
		entries, vrfPfxMap, labelLists = programMPLSinUDPMultiEntries(t, dut, vrfs, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, outerIPv6Src, outerIPv6Dst, outerDstUDPPort, outerTTL, outerDSCP)
		wantAdds, wantDels = expectedMPLSinUDPMultiOpResults(t, vrfs, nextHopID, nextHopGroupID, totalNHGs)
		flows = append(flows, fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfPfxMap, false, tV6DstLists)...)
	case profileMultiVRFSkew:
		entries, vrfPfxMap, labelLists = programMPLSinUDPSkewedEntries(t, dut, vrfs, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, outerIPv6Src, outerIPv6Dst, outerDstUDPPort, outerTTL, outerDSCP)
		wantAdds, wantDels = expectedMPLSinUDPSkewedResults(t, nextHopID, nextHopGroupID, totalNHGs)
		flows = append(flows, fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfPfxMap, true, tV6DstLists)...)
	case profileSingleVRFECMP:
		entries, labelLists = programProfile4MPLSinUDP(t, dut, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, nhsPerNHG, vrfs, outerIPv6Src, outerIPv6Dst, outerDstUDPPort, outerTTL, outerDSCP)
		// === Add IPv4 + IPv6 route entries ===
		v4Entries, vrfV4PfxMap := buildProfile4IPv4Routes(t, dut, totalNHs/2, nhsPerNHG, baseIPv4, vrfs, nextHopGroupID)
		v6Entries, vrfV6PfxMap := buildProfile4IPv6Routes(t, dut, totalNHs/2, nhsPerNHG, baseIPv6, vrfs, nextHopGroupID)
		entries = append(entries, v4Entries...)
		entries = append(entries, v6Entries...)
		// === Expected OpResults ===
		wantAdds, wantDels = expectedProfile4MPLSinUDPOpResults(t, nextHopID, nextHopGroupID, totalNHGs, totalPrefixes, nhsPerNHG, baseIPv4, baseIPv6, vrfs)
		flows = append(flows, append(fa4.createFlow(t, ateConfig, "ipv4", fmt.Sprintf("ip4mpls_p%d", profile), dstmac, fa4.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV4PfxMap, false, tV6DstLists), fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV6PfxMap, false, tV6DstLists)...)...)
	case profileMultiVRFIPv4ECMP:
		entries, srcLists, labelLists = programProfileMultiVRFECMP(t, dut, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, nhsPerNHG, vrfs, tV4DstLists, outerIPv4Src, "ipv4", outerDstUDPPort, outerTTL, outerDSCP)
		// === Add IPv4 route entries ===
		v4Entries, vrfV4PfxMap := buildProfileRoutes(t, dut, totalNHs, nhsPerNHG, baseIPv4, "ipv4", vrfs, nextHopGroupID)
		entries = append(entries, v4Entries...)
		flows = append(flows, fa4.createFlow(t, ateConfig, "ipv4", fmt.Sprintf("ip4mpls_p%d", profile), dstmac, fa4.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV4PfxMap, false, tV4DstLists)...)
	case profileMultiVRFIPv6ECMP:
		entries, srcLists, labelLists = programProfileMultiVRFECMP(t, dut, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, nhsPerNHG, vrfs, tV6DstLists, outerIPv6Src, "ipv6", outerDstUDPPort, outerTTL, outerDSCP)
		// === Add IPv6 route entries ===
		v6Entries, vrfV6PfxMap := buildProfileRoutes(t, dut, totalNHs, nhsPerNHG, baseIPv6, "ipv6", vrfs, nextHopGroupID)
		entries = append(entries, v6Entries...)
		flows = append(flows, fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV6PfxMap, false, tV6DstLists)...)
	case profileMultiNHGIPv6:
		if len(vrfs) < p8VRFCount {
			return fmt.Errorf("profile 8 requires at least %d VRFs, got %d", p8VRFCount, len(vrfs))
		}
		if len(vrfs) < totalNHGs {
			return fmt.Errorf("profile 8 requires at least %d VRFs for current NHG count, got %d", totalNHGs, len(vrfs))
		}
		routeVRFs = vrfs[:totalNHGs]
		entries, srcLists, labelLists = programProfile8MultiVRFIPv6MoUDP(t, dut, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, nhsPerNHG, routeVRFs, outerIPv6Src, tV6DstLists, outerDstUDPPort, outerTTL, outerDSCP)
		// === Add IPv6 route entries ===
		v6Entries, vrfV6PfxMap := buildProfile8IPv6Routes(t, dut, totalNHGs, nhsPerNHG, baseIPv6, routeVRFs, nextHopGroupID)
		entries = append(entries, v6Entries...)
		flows = append(flows, fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV6PfxMap, false, tV6DstLists)...)
	default:
		// Profile 1 (single VRF) and Profile 5 fall here
		entries, labelLists = programMPLSinUDPEntries(t, dut, nextHopID, nextHopGroupID, mplsLabel, totalNHGs, vrfs, outerIPv6Src, outerIPv6Dst, outerDstUDPPort, outerTTL, outerDSCP)
		// === Add IPv4 + IPv6 route entries ===
		v4Entries, vrfV4PfxMap := buildIPv4Routes(t, dut, totalPrefixes/2, baseIPv4, vrfs, nextHopGroupID)
		v6Entries, vrfV6PfxMap := buildIPv6Routes(t, dut, totalPrefixes/2, baseIPv6, vrfs, nextHopGroupID)
		entries = append(entries, v4Entries...)
		entries = append(entries, v6Entries...)
		// === Expected OpResults ===
		wantAdds, wantDels = expectedMPLSinUDPOpResults(t, nextHopID, nextHopGroupID, totalNHGs, totalPrefixes, baseIPv4, baseIPv6, vrfs)
		flows = append(flows, append(fa4.createFlow(t, ateConfig, "ipv4", fmt.Sprintf("ip4mpls_p%d", profile), dstmac, fa4.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV4PfxMap, false, tV6DstLists), fa6.createFlow(t, ateConfig, "ipv6", fmt.Sprintf("ip6mpls_p%d", profile), dstmac, fa6.srcPort[0], innerFlowDSCP, startVLANPort1, vrfV6PfxMap, false, tV6DstLists)...)...)
	}
	testCaseArgs := &testCase{
		name:                fmt.Sprintf("Profile%d: MPLS-in-UDP Traffic Encap (Single VRF, %d NHGs × %d NHs, %d total prefixes split v4/v6)", profile, totalNHGs, nhsPerNHG, totalPrefixes),
		entries:             entries,
		wantAddResults:      wantAdds,
		wantDelResults:      wantDels,
		flows:               flows,
		capturePorts:        []string{"port3", "port4"},
		wantMPLSLabel:       uint64(mplsLabel),
		wantOuterDstIP:      outerIPv6Dst,
		wantOuterSrcIP:      outerIPv6Src,
		wantOuterDstUDPPort: outerDstUDPPort,
		wantOuterTTL:        outerTTL,
	}
	tArgs := &testArgs{
		client: c,
		dut:    dut,
		ate:    ate,
		topo:   ateConfig,
	}
	// === Add Entries ===
	t.Logf("Programming Profile %d: %d NHGs × %d NHs/NHG = %d total NHs, %d prefixes", profile, totalNHGs, nhsPerNHG, totalNHs, totalPrefixes)
	batches := splitEntries(testCaseArgs.entries, gribiBatchSize)
	t.Logf("Programming %d gRIBI entries in %d batches (batch size=%d)", len(testCaseArgs.entries), len(batches), gribiBatchSize)
	for _, batch := range batches {
		c.AddEntries(t, batch, nil)
	}
	expectedPrefixes := totalPrefixes
	switch profile {
	case profileMultiVRFIPv4ECMP,
		profileMultiVRFIPv6ECMP:
		expectedPrefixes = totalNHs
	case profileMultiNHGIPv6:
		expectedPrefixes = totalNHGs * nhsPerNHG
	}
	routeTime := time.Now()
	var addrEntries int
	pollVRFs := nonDefaultVRFs(routeVRFs, deviations.DefaultNetworkInstance(dut))
	for {
		switch profile {
		case profileMultiVRFIPv4ECMP:
			addrEntries = countAFTPrefixEntriesInVRFs(t, dut, pollVRFs, true)
		case profileMultiVRFIPv6ECMP, profileMultiNHGIPv6:
			addrEntries = countAFTPrefixEntriesInVRFs(t, dut, pollVRFs, false)
		default:
			addrEntries = countAFTPrefixEntriesInVRFs(t, dut, nil, false)
		}
		if addrEntries >= expectedPrefixes {
			t.Logf("Profile %d: %d/%d AFT prefixes installed after %v", profile, addrEntries, expectedPrefixes, time.Since(routeTime))
			break
		}
		if time.Since(routeTime) >= batchTimeout {
			return fmt.Errorf("profile %d: timed out after %v waiting for AFT prefixes: got %d, want >= %d", profile, batchTimeout, addrEntries, expectedPrefixes)
		}
		time.Sleep(trafficDuration)
	}
	// === Verify infra installed ===
	if err := c.AwaitTimeout(ctx, t, 10*time.Minute); err != nil {
		return fmt.Errorf("failed to install infra entries for profile %d: %v", profile, err)
	}
	// === Capture & Send Traffic ===
	expectedPkt := &packetResult{
		mplsLabel:  testCaseArgs.wantMPLSLabel,
		udpDstPort: testCaseArgs.wantOuterDstUDPPort,
		ipTTL:      testCaseArgs.wantOuterTTL,
		srcIP:      testCaseArgs.wantOuterSrcIP,
		dstIP:      testCaseArgs.wantOuterDstIP,
		dscp:       uint8(outerDSCP),
		outerIPv4:  profile == profileMultiVRFIPv4ECMP,
	}
	switch profile {
	case profileMultiVRFIPv4ECMP, profileMultiVRFIPv6ECMP:
		// Profile 6 and Profile 7:
		// Verify each NHG contains nhsPerNHG (8) next-hop members.
		validateProfileNHGMembers(t, dut, deviations.DefaultNetworkInstance(dut), nextHopGroupID, nextHopID, totalNHGs, nhsPerNHG)
	case profileMultiNHGIPv6:
		// Profile 8:
		// Verify each NHG contains nhsPerNHG (1024, or the deviation-limited count) next-hop members.
		validateProfileNHGMembers(t, dut, deviations.DefaultNetworkInstance(dut), nextHopGroupID, nextHopID, totalNHGs, nhsPerNHG)
	}
	clearCapture(t, ate.OTG(), ateConfig)
	enableCapture(t, ate.OTG(), ateConfig, testCaseArgs.capturePorts)
	sendTraffic(t, tArgs, testCaseArgs.flows, true)
	for _, port := range testCaseArgs.capturePorts {
		if profile == profileMultiVRFIPv4ECMP {
			err := validateMPLSPacketCapture(t, ate, port, expectedPkt, tV4DstLists, srcLists, labelLists)
			if err != nil {
				return fmt.Errorf("profile %d capture validation failed: %v", profile, err)
			}
		} else {
			err := validateMPLSPacketCapture(t, ate, port, expectedPkt, tV6DstLists, srcLists, labelLists)
			if err != nil {
				return fmt.Errorf("profile %d capture validation failed: %v", profile, err)
			}
		}
	}
	// Validate forwarding (allow the helper to return an error for test assertions)
	if err := validateTrafficFlows(t, tArgs, testCaseArgs.flows, true); err != nil {
		return fmt.Errorf("profile %d traffic validation failed: %v", profile, err)
	}
	// === Profile 5 specific QPS scaling ===
	if profile == profileSingleVRFgRIBI {
		t.Log("Starting Profile 5 high-rate gRIBI ops at ~1k ops/sec")
		// build 60k ops (20k × 3 per entry)
		ops, _ := buildProfile5Ops(t, dut, totalPrefixes, nextHopGroupID, baseIPv6, vrfs)
		// pump ops at rate in a goroutine while sending dataplane traffic
		var pumpWg sync.WaitGroup
		errCh := make(chan error, 1)
		pumpWg.Add(1)
		go func() {
			defer pumpWg.Done()
			errCh <- pumpOpsAtRate(t, ctx, c, ops, 1000)
		}()
		// keep sending dataplane traffic while ops are streaming
		sendTraffic(t, tArgs, testCaseArgs.flows, false)
		// Wait for pump to finish before validating flows (if pumpOpsAtRate is synchronous this returns promptly)
		pumpWg.Wait()
		close(errCh)
		if err := <-errCh; err != nil {
			t.Fatalf("pumpOpsAtRate failed: %v", err)
		}
		if err := validateTrafficFlows(t, tArgs, testCaseArgs.flows, true); err != nil {
			return fmt.Errorf("profile %d traffic validation failed: %v", profile, err)
		}
		t.Log("Completed Profile 5 QPS scaling phase")
	}
	// === Delete Entries ===
	t.Logf("Deleting MPLS-in-UDP entries for Profile %d", profile)
	c.FlushAll(t)
	t.Logf("Verifying traffic fails after MPLS-in-UDP entries deleted for Profile %d", profile)
	delTrfTime := time.Now()
	for time.Since(delTrfTime) < batchTimeout {
		perr := validateTrafficFlows(t, tArgs, testCaseArgs.flows, false)
		if perr != nil {
			// Expected: traffic validation fails
			t.Logf("Traffic failure observed after MPLS-in-UDP deletion for Profile %d", profile)
			return nil
		}
	}
	return fmt.Errorf("profile %d post-delete traffic validation did not fail within %v", profile, batchTimeout)
}

// splitEntries split the entries into the batches.
func splitEntries(entries []fluent.GRIBIEntry, batchSize int) [][]fluent.GRIBIEntry {
	var batches [][]fluent.GRIBIEntry
	for i := 0; i < len(entries); i += batchSize {
		end := i + batchSize
		if end > len(entries) {
			end = len(entries)
		}
		batches = append(batches, entries[i:end])
	}
	return batches
}

// nonDefaultVRFs returns only VRFs that are not the DEFAULT network instance.
func nonDefaultVRFs(vrfs []string, defaultNI string) []string {
	filtered := make([]string, 0, len(vrfs))
	for _, vrf := range vrfs {
		if vrf == defaultNI || strings.EqualFold(vrf, "DEFAULT") {
			continue
		}
		filtered = append(filtered, vrf)
	}
	return filtered
}

// countAFTPrefixEntriesInVRFs counts IPv4/IPv6 AFT prefix entries in the
// provided VRFs, or in all network instances when vrfs is empty. It uses a
// single wildcard LookupAll, which returns no values (rather than failing the
// test) while entries are still being installed.
func countAFTPrefixEntriesInVRFs(t *testing.T, dut *ondatra.DUTDevice, vrfs []string, ipv4 bool) int {
	t.Helper()
	var paths []*gpb.Path
	if ipv4 {
		for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstanceAny().Afts().Ipv4EntryAny().State()) {
			paths = append(paths, v.Path)
		}
	} else {
		for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstanceAny().Afts().Ipv6EntryAny().State()) {
			paths = append(paths, v.Path)
		}
	}
	if len(vrfs) == 0 {
		return len(paths)
	}
	wantVRFs := make(map[string]bool, len(vrfs))
	for _, vrf := range vrfs {
		wantVRFs[vrf] = true
	}
	count := 0
	for _, p := range paths {
		for _, elem := range p.GetElem() {
			if elem.GetName() == "network-instance" {
				if wantVRFs[elem.GetKey()["name"]] {
					count++
				}
				break
			}
		}
	}
	return count
}

// buildProfile5Ops generates ADD and DELETE IPv6 route entries for Profile 5 QPS scaling validation.
func buildProfile5Ops(t *testing.T, dut *ondatra.DUTDevice, totalPrefixes int, nhgBase uint64, baseIPv6 string, vrfs []string) (adds, dels []fluent.GRIBIEntry) {
	t.Helper()
	// Generate IPv6 routes for all VRFs
	for _, vrf := range vrfs {
		// Generate IPv6 prefixes explicitly
		ipv6s, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalPrefixes/2, intStepV6)
		if err != nil {
			t.Fatalf("failed to generate IPv6 prefixes: %v", err)
		}
		for i, ip := range ipv6s {
			prefix := ip + routeV6PrfLen
			nhgID := nhgBase + uint64(i%2)
			entry := fluent.IPv6Entry().WithNetworkInstance(vrf).WithPrefix(prefix).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut))
			if i%2 == 0 {
				// ADD
				adds = append(adds, entry)
			} else {
				// DELETE (same prefix, same NHG)
				dels = append(dels, entry)
			}
		}
	}
	return adds, dels
}

// pumpOpsAtRate streams gRIBI entries to the DUT at approximately targetOps operations per second.
func pumpOpsAtRate(t *testing.T, ctx context.Context, c *gribi.Client, ops []fluent.GRIBIEntry, targetOps int) error {
	t.Helper()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for start := 0; start < len(ops); start += targetOps {
		end := start + targetOps
		if end > len(ops) {
			end = len(ops)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			c.AddEntries(t, ops[start:end], nil) // or ModifyEntries if supported
		}
	}
	return nil
}

// buildIPv4Routes generates IPv4 route entries.
// It returns:
//   - A slice of IPv4 gRIBI entries.
//   - A map of VRF → list of generated IPv4 addresses (without prefix length).
func buildIPv4Routes(t *testing.T, dut *ondatra.DUTDevice, totalNHGs int, baseIPv4 string, vrfs []string, nextHopGroupID uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	totalEntries := totalNHGs * len(vrfs)
	vrfV4PfxMap := make(map[string][]string)
	// Generate `totalEntries` sequential IPv4 addresses
	ipv4List, err := iputil.GenerateIPsWithStep(baseIPv4, totalEntries, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate IPv4 prefixes: %v", err)
	}
	entries := make([]fluent.GRIBIEntry, 0, totalEntries)
	for vrfIdx, vrf := range vrfs {
		for i := 0; i < totalNHGs; i++ {
			// Correct unique index
			idx := vrfIdx*totalNHGs + i
			ip := ipv4List[idx]
			vrfV4PfxMap[vrf] = append(vrfV4PfxMap[vrf], ip)
			nextHopGroupID := nextHopGroupID + uint64(vrfIdx*totalEntries+i)
			entries = append(entries, fluent.IPv4Entry().WithNetworkInstance(vrf).WithPrefix(ip+routeV4PrfLen).WithNextHopGroup(nextHopGroupID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
		}
	}
	return entries, vrfV4PfxMap
}

// buildIPv6Routes generates IPv6 route entries.
// It returns:
//   - A slice of IPv6 gRIBI entries.
//   - A map of VRF → list of generated IPv6 addresses (without prefix length).
func buildIPv6Routes(t *testing.T, dut *ondatra.DUTDevice, num int, baseIPv6 string, vrfs []string, nhgBase uint64) ([]fluent.GRIBIEntry, map[string][]string) {
	t.Helper()
	totalEntries := num * len(vrfs)
	vrfV6PfxMap := make(map[string][]string)
	ipv6List, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalEntries, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate IPv6 prefixes: %v", err)
	}
	entries := make([]fluent.GRIBIEntry, 0, totalEntries)
	for vrfIdx, vrf := range vrfs {
		for i := 0; i < num; i++ {
			idx := vrfIdx*num + i
			ip := ipv6List[idx]
			vrfV6PfxMap[vrf] = append(vrfV6PfxMap[vrf], ip)
			nhgID := nhgBase + uint64(vrfIdx*totalEntries+i)
			entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrf).WithPrefix(ip+routeV6PrfLen).WithNextHopGroup(nhgID).WithNextHopGroupNetworkInstance(deviations.DefaultNetworkInstance(dut)))
		}
	}
	return entries, vrfV6PfxMap
}

// generateSkewPattern returns a slice of NHG counts per VRF whose sum equals totalNHGs.
func generateSkewPattern(numVRFs, totalNHGs int) []int {
	pattern := make([]int, numVRFs)
	if numVRFs == 0 || totalNHGs == 0 {
		return pattern
	}
	// Define heavier VRFs: e.g., top 3 get more
	heavyCount := max(1, numVRFs/4)
	lightCount := numVRFs - heavyCount
	// Calculate total weight: heavy VRFs 2x, light VRFs 1x
	totalWeight := heavyCount*2 + lightCount*1
	assigned := 0
	for i := 0; i < numVRFs; i++ {
		if i < heavyCount {
			pattern[i] = totalNHGs * 2 / totalWeight
		} else {
			pattern[i] = totalNHGs * 1 / totalWeight
		}
		assigned += pattern[i]
	}
	// Fix rounding drift
	leftover := totalNHGs - assigned
	for i := 0; leftover > 0; i = (i + 1) % numVRFs {
		pattern[i]++
		leftover--
	}
	return pattern
}

// expandVRFsBySkew expands the VRF list according to the provided skewPattern.
func expandVRFsBySkew(t *testing.T, vrfs []string, skewPattern []int) []string {
	t.Helper()
	if len(vrfs) != len(skewPattern) {
		t.Fatalf("vrfs and skewPattern length mismatch")
	}
	expanded := make([]string, 0)
	for i, vrf := range vrfs {
		repeat := skewPattern[i]
		for j := 0; j < repeat; j++ {
			expanded = append(expanded, vrf)
		}
	}
	return expanded
}

// programMPLSinUDPSkewedEntries programs MPLS-in-UDP entries for Profile 3 using a skewed NHG distribution across VRFs.
func programMPLSinUDPSkewedEntries(t *testing.T, dut *ondatra.DUTDevice, vrfs []string, nextHopID, nextHopGroupID, labelValue uint64, totalNHGs int, outerIPv6Src, outerIPv6Dst string, outerDstUDPPort uint16, outerTTL, outerDSCP uint8) ([]fluent.GRIBIEntry, map[string][]string, []uint64) {
	t.Helper()
	entries := make([]fluent.GRIBIEntry, 0, totalNHGs)
	vrfSkewPfxMap := make(map[string][]string)
	// defaultNI still used for other things; but NH/NHG should be in the VRF NI
	defaultNI := deviations.DefaultNetworkInstance(dut)
	skewPattern := generateSkewPattern(len(vrfs), totalNHGs)
	updatedVrfsList := expandVRFsBySkew(t, vrfs, skewPattern)
	prefixIPv6s, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalNHGs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate prefixIPv6s: %v", err)
	}
	entries = append(entries,
		fluent.
			NextHopEntry().
			WithNetworkInstance(defaultNI).
			WithIndex(nextHopID).
			AddEncapHeader(
				fluent.MPLSEncapHeader().WithLabels(labelValue),
				fluent.UDPV6EncapHeader().
					WithSrcIP(outerIPv6Src).
					WithDstIP(outerIPv6Dst).
					WithDstUDPPort(uint64(outerDstUDPPort)).
					WithIPTTL(uint64(outerTTL)).
					WithDSCP(uint64(outerDSCP)),
			),
	)
	for idx := 0; idx < totalNHGs; idx++ {
		vrfName := updatedVrfsList[idx]
		nextHopGroupID := nextHopGroupID + uint64(idx+totalNHGs)
		// Add NHG referencing the single nextHopID
		entries = append(entries, fluent.NextHopGroupEntry().WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).WithID(nextHopGroupID).AddNextHop(nextHopID, 1))

		prefixStr := prefixIPv6s[idx] + routeV6PrfLen
		entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrfName).WithPrefix(prefixStr).WithNextHopGroup(nextHopGroupID).WithNextHopGroupNetworkInstance(defaultNI))
		vrfSkewPfxMap[vrfName] = append(vrfSkewPfxMap[vrfName], prefixIPv6s[idx])
	}
	return entries, vrfSkewPfxMap, []uint64{labelValue}
}

// expectedMPLSinUDPSkewedResults builds the expected Add/Delete OperationResults for Profile 3 skewed MPLS-in-UDP programming.
func expectedMPLSinUDPSkewedResults(t *testing.T, nextHopID, nextHopGroupID uint64, totalNHGs int) (adds, dels []*client.OpResult) {
	t.Helper()
	adds = make([]*client.OpResult, 0)
	dels = make([]*client.OpResult, 0)
	prefixIPv6s, err := iputil.GenerateIPv6sWithStep(baseIPv6, totalNHGs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate IPv6s: %v", err)
	}
	adds = append(adds, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
	dels = append(dels, fluent.OperationResult().WithNextHopOperation(nextHopID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
	for i := 0; i < totalNHGs; i++ {
		nextHopGroupID := nextHopGroupID + uint64(i+totalNHGs)
		adds = append(adds, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
		dels = append(dels, fluent.OperationResult().WithNextHopGroupOperation(nextHopGroupID).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
		// IPv6 Route
		prefix := prefixIPv6s[i] + routeV6PrfLen

		adds = append(adds, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Add).AsResult())
		dels = append(dels, fluent.OperationResult().WithIPv6Operation(prefix).WithProgrammingResult(fluent.InstalledInFIB).WithOperationType(constants.Delete).AsResult())
	}
	slices.Reverse(dels)
	return adds, dels
}

type vrfEntry struct {
	VRF      string
	Prefixes []string
}

// sortedVRFSkewList returns a deterministically ordered slice of vrfEntry derived from the given VRF → prefix list map.
func sortedVRFSkewList(vrfSkewList map[string][]string) []vrfEntry {
	vrfNames := make([]string, 0, len(vrfSkewList))
	// collect keys
	for vrf := range vrfSkewList {
		vrfNames = append(vrfNames, vrf)
	}
	// sort VRF names
	sort.Strings(vrfNames)
	// build ordered list
	ordered := make([]vrfEntry, 0, len(vrfNames))
	for _, vrf := range vrfNames {
		prefixes := make([]string, len(vrfSkewList[vrf]))
		copy(prefixes, vrfSkewList[vrf])
		ordered = append(ordered, vrfEntry{
			VRF:      vrf,
			Prefixes: prefixes,
		})
	}
	return ordered
}

// validateTrafficFlows validates OTG traffic behavior for the provided flows.
func validateTrafficFlows(t *testing.T, args *testArgs, flows []gosnappi.Flow, expectPass bool) error {
	t.Helper()
	t.Logf("=== TRAFFIC FLOW VALIDATION START (expecting match=%v) ===", expectPass)
	otg := args.ate.OTG()
	otg.StartTraffic(t)
	time.Sleep(trafficDuration)
	otg.StopTraffic(t)
	otgutils.LogPortMetrics(t, otg, args.topo)
	for _, flow := range flows {
		outPkts := float32(gnmi.Get(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().OutPkts().State()))
		inPkts := float32(gnmi.Get(t, otg, gnmi.OTG().Flow(flow.Name()).Counters().InPkts().State()))

		if outPkts == 0 {
			return fmt.Errorf("flow %s: OutPkts=0, traffic not generated", flow.Name())
		}
		lossPct := ((outPkts - inPkts) * 100) / outPkts
		t.Logf("Flow %s: Out=%v In=%v Loss=%v", flow.Name(), outPkts, inPkts, lossPct)
		if lossPct > trafficLossTolerance {
			return fmt.Errorf("flow %s: loss %v > allowed %d", flow.Name(), lossPct, trafficLossTolerance)
		}
	}
	// ECMP validation ONLY when traffic is expected to pass
	if expectPass {
		rxPorts := []string{args.topo.Ports().Items()[2].Name(), args.topo.Ports().Items()[3].Name()}
		weights := testLoadBalance(t, args.ate, rxPorts)
		for idx, want := range portsTrafficDistribution {
			got := weights[idx]
			if got < (want-ecmpDistTolerance) || got > (want+ecmpDistTolerance) {
				return fmt.Errorf("ecmp mismatch on port %d: got %d%% want %d%% ±%d", idx+1, got, want, ecmpDistTolerance)
			}
		}
	}
	return nil
}

// validateProfileNHGMembers validates that each next-hop group contains the
// expected number of next-hop members (nhsPerNHG from the profile config).
//
// Profile requirements:
//
//	Profile 6:  4000 NHGs with 8 NH members.
//	Profile 7:  4000 NHGs with 8 NH members.
//	Profile 8:  20 NHGs with 1024 NH members (50 with MPLSOverUDPNHG1024NextHopsUnsupported).
//
// The AFT NHG "id" and NH "index" are device-assigned and are not guaranteed to
// match the gRIBI IDs, so NHGs are matched on "programmed-id" and NH members on
// "programmed-index" (falling back to "id"/member count when not reported).
// AFT state is polled until every NHG appears with at least
// expectedMembersPerNHG members or batchTimeout expires. When programmed-index
// is reported, each NHG must reference exactly the gRIBI NH IDs programmed for
// it. Some platforms report additional expanded members (for example after
// recursive/underlay resolution), which are allowed.
func validateProfileNHGMembers(t *testing.T, dut *ondatra.DUTDevice, networkInstance string, nextHopGroupBase, nextHopBase uint64, totalNHGs, expectedMembersPerNHG int) {
	t.Helper()
	nhgEnd := nextHopGroupBase + uint64(totalNHGs)
	var foundNHGs map[uint64][]uint64 // gRIBI NHG ID -> AFT NH member indices
	start := time.Now()
	for {
		foundNHGs = make(map[uint64][]uint64)
		nhgState := gnmi.GetAll(t, dut, gnmi.OC().NetworkInstance(networkInstance).Afts().NextHopGroupAny().State())
		for _, nhg := range nhgState {
			id := nhg.GetProgrammedId()
			if id == 0 {
				id = nhg.GetId()
			}
			if id >= nextHopGroupBase && id < nhgEnd {
				foundNHGs[id] = slices.Collect(maps.Keys(nhg.NextHop))
			}
		}
		// An NHG can appear in AFT before its next-hop members are populated
		// (reported with 0 members), so wait until every NHG is present AND
		// has enough members, not just until all NHG IDs exist.
		ready := 0
		for _, members := range foundNHGs {
			if len(members) >= expectedMembersPerNHG {
				ready++
			}
		}
		if ready >= totalNHGs || time.Since(start) >= batchTimeout {
			break
		}
		t.Logf("Waiting for NHGs in AFT: %d/%d present, %d/%d with expected members (total NHGs in AFT: %d)", len(foundNHGs), totalNHGs, ready, totalNHGs, len(nhgState))
		time.Sleep(5 * time.Second)
	}
	// Map AFT NH index -> gRIBI programmed index.
	programmedIdx := make(map[uint64]uint64)
	for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstance(networkInstance).Afts().NextHopAny().State()) {
		nh, ok := v.Val()
		if !ok || nh.GetProgrammedIndex() == 0 {
			continue
		}
		programmedIdx[nh.GetIndex()] = nh.GetProgrammedIndex()
	}
	validMembers := func(nhgID uint64, members []uint64) string {
		if len(members) < expectedMembersPerNHG {
			return fmt.Sprintf("member count got %d, want at least %d", len(members), expectedMembersPerNHG)
		}
		wantStart := nextHopBase + (nhgID-nextHopGroupBase)*uint64(expectedMembersPerNHG)
		wantEnd := wantStart + uint64(expectedMembersPerNHG)
		reported := false
		covered := make(map[uint64]bool)
		for _, idx := range members {
			pIdx, ok := programmedIdx[idx]
			if !ok {
				continue
			}
			reported = true
			if pIdx >= wantStart && pIdx < wantEnd {
				covered[pIdx] = true
			}
		}
		// Without programmed-index the gRIBI NH IDs cannot be correlated, so
		// only the member count is validated.
		if !reported {
			return ""
		}
		if len(covered) != expectedMembersPerNHG {
			return fmt.Sprintf("programmed NH coverage got %d/%d in expected range [%d, %d), total members=%d", len(covered), expectedMembersPerNHG, wantStart, wantEnd, len(members))
		}
		return ""
	}
	if len(foundNHGs) != totalNHGs {
		t.Errorf("NHG count mismatch in range [%d, %d): got %d, want %d", nextHopGroupBase, nhgEnd, len(foundNHGs), totalNHGs)
	}
	var missing, mismatched int
	for id := nextHopGroupBase; id < nhgEnd; id++ {
		members, ok := foundNHGs[id]
		if !ok {
			if missing < 10 {
				t.Errorf("NHG %d missing from AFT state", id)
			}
			missing++
			continue
		}
		if reason := validMembers(id, members); reason != "" {
			if mismatched < 10 {
				t.Errorf("NHG %d member validation failed: %s", id, reason)
			}
			mismatched++
		}
	}
	if missing > 0 || mismatched > 0 {
		t.Errorf("NHG validation summary: %d missing, %d with invalid members (out of %d)", missing, mismatched, totalNHGs)
	}
}

// sendTraffic configures and transmits the provided traffic flows on the ATE.
func sendTraffic(t *testing.T, args *testArgs, flows []gosnappi.Flow, capture bool) {
	t.Helper()
	otg := args.ate.OTG()
	args.topo.Flows().Clear().Items()
	args.topo.Flows().Append(flows...)
	otg.PushConfig(t, args.topo)
	otg.StartProtocols(t)
	if capture {
		startCapture(t, args.ate)
		defer stopCapture(t, args.ate)
	}
	otg.StartTraffic(t)
	time.Sleep(trafficDuration)
	otg.StopTraffic(t)
	otgutils.LogPortMetrics(t, otg, args.topo)
}

// createFlow creates a traffic flow for MPLS-in-UDP testing.
func (fa *flowAttr) createFlow(t *testing.T, cfg gosnappi.Config, flowType, name, dstmac, srcPort string, dscp, vlanID uint32, vrfDataLists map[string][]string, skewPattern bool, tDstLists []string) []gosnappi.Flow {
	t.Helper()
	ateSrcV4ByVRF, err := iputil.GenerateIPsWithStep(ateV4AddrPfx1, numVRFs, intStepV4)
	if err != nil {
		t.Fatalf("failed to generate ATE IPv4 source IPs: %v", err)
	}
	ateSrcV6ByVRF, err := iputil.GenerateIPv6sWithStep(ateV6AddrPfx1, numVRFs, intStepV6)
	if err != nil {
		t.Fatalf("failed to generate ATE IPv6 source IPs: %v", err)
	}
	lookupSrcIP := func(vrf string, ipv6 bool) string {
		if strings.EqualFold(vrf, "DEFAULT") {
			if ipv6 {
				return atePort1.IPv6
			}
			return atePort1.IPv4
		}
		if !strings.HasPrefix(vrf, "VRF_") {
			t.Fatalf("unexpected VRF name format: %s", vrf)
		}
		idx, convErr := strconv.Atoi(strings.TrimPrefix(vrf, "VRF_"))
		if convErr != nil || idx < 1 || idx > numVRFs {
			t.Fatalf("invalid VRF index in name %q: %v", vrf, convErr)
		}
		if ipv6 {
			return ateSrcV6ByVRF[idx-1]
		}
		return ateSrcV4ByVRF[idx-1]
	}
	orderedVRFs := sortedVRFSkewList(vrfDataLists)
	hasDefault := false
	for _, vrf := range orderedVRFs {
		if strings.EqualFold(vrf.VRF, strings.ToLower("DEFAULT")) {
			hasDefault = true
			break
		}
	}
	if !hasDefault && fa.noMixTaggedUntagged {
		vlanID++
	}
	var flows []gosnappi.Flow
	for _, vrf := range orderedVRFs {
		tDstLists = append(tDstLists, vrf.Prefixes...)
	}
	packetBudget := func(entryCount int) uint32 {
		return uint32(max(fixedCount, entryCount))
	}
	// Helper to apply common flow attributes.
	// Packet count is scaled to the lockstep entry count so large multi-VRF
	// flows exercise all programmed prefixes.
	applyCommon := func(flow gosnappi.Flow, entryCount int) {
		flow.Metrics().SetEnable(true)
		flow.Rate().SetPps(ratePPS)
		flow.Size().SetFixed(pktSize)
		flow.Duration().FixedPackets().SetPackets(packetBudget(entryCount))
		flow.TxRx().Port().SetTxName(srcPort).SetRxNames(fa.dstPorts)
		eth := flow.Packet().Add().Ethernet()
		eth.Src().SetValue(fa.srcMac)
		eth.Dst().SetValue(dstmac)
	}
	// Helper to add UDP
	addUDP := func(flow gosnappi.Flow) {
		udp := flow.Packet().Add().Udp()
		udp.SrcPort().SetValues(randRange(5555, 6000, 6000-5555+1))
		udp.DstPort().SetValues(randRange(6666, 7000, 7000-6666+1))
	}
	if len(vrfDataLists) > 2 {
		var (
			nonDefaultDst []string
			defaultDst    []string
			nonDefVlanIDs []uint32
			skewPfxCounts []int
			// IPv6 helpers (used only for IPv6 flows)
			nonDefaultPfx1V6Lists []string
			defaultPfx1V6Lists    []string
			// IPv4 helpers (used only for IPv4 flows)
			nonDefaultPfx1V4Lists []string
			defaultPfx1V4Lists    []string
		)
		if flowType == "ipv6" {
			if skewPattern {
				for _, vrf := range orderedVRFs {
					skewPfxCounts = append(skewPfxCounts, len(vrf.Prefixes))
				}
			}
			for vrfIdx, entry := range orderedVRFs {
				if strings.ToUpper(entry.VRF) == "DEFAULT" {
					continue
				}
				repeatCount := len(entry.Prefixes)
				if skewPattern {
					repeatCount = skewPfxCounts[vrfIdx]
				}
				srcV6 := lookupSrcIP(entry.VRF, true)
				for i := 0; i < repeatCount; i++ {
					nonDefaultPfx1V6Lists = append(nonDefaultPfx1V6Lists, srcV6)
					nonDefVlanIDs = append(nonDefVlanIDs, vlanID)
				}
				vlanID++
			}
		} else {
			for _, entry := range orderedVRFs {
				if strings.ToUpper(entry.VRF) == "DEFAULT" {
					continue
				}
				srcV4 := lookupSrcIP(entry.VRF, false)
				for i := 0; i < len(entry.Prefixes); i++ {
					nonDefaultPfx1V4Lists = append(nonDefaultPfx1V4Lists, srcV4)
					nonDefVlanIDs = append(nonDefVlanIDs, vlanID)
				}
				vlanID++
			}
		}
		for _, entry := range orderedVRFs {
			if strings.ToUpper(entry.VRF) == "DEFAULT" {
				defaultDst = append(defaultDst, entry.Prefixes...)
				if flowType == "ipv6" {
					for i := 0; i < len(entry.Prefixes); i++ {
						defaultPfx1V6Lists = append(defaultPfx1V6Lists, lookupSrcIP(entry.VRF, true))
					}
				} else {
					for i := 0; i < len(entry.Prefixes); i++ {
						defaultPfx1V4Lists = append(defaultPfx1V4Lists, lookupSrcIP(entry.VRF, false))
					}
				}
				continue
			}
			nonDefaultDst = append(nonDefaultDst, entry.Prefixes...)
		}
		// ---- NON-DEFAULT aggregated flow (WITH VLAN) ----
		if len(nonDefaultDst) > 0 {
			flow := cfg.Flows().Add().SetName(fmt.Sprintf("%s_non_default", name))
			applyCommon(flow, len(nonDefaultDst))
			flow.Packet().Add().Vlan().Id().SetValues(nonDefVlanIDs)
			if flowType == "ipv6" {
				v6 := flow.Packet().Add().Ipv6()
				v6.Src().SetValues(nonDefaultPfx1V6Lists)
				v6.Dst().SetValues(nonDefaultDst)
				v6.HopLimit().SetValue(innerTTL)
				v6.TrafficClass().SetValue(dscp << 2)
			} else {
				v4 := flow.Packet().Add().Ipv4()
				v4.Src().SetValues(nonDefaultPfx1V4Lists)
				v4.Dst().SetValues(nonDefaultDst)
				v4.TimeToLive().SetValue(innerTTL)
				v4.Priority().Dscp().Phb().SetValue(dscp)
			}
			addUDP(flow)
			flows = append(flows, flow)
		}
		// ---- DEFAULT VRF aggregated flow (NO VLAN) ----
		if len(defaultDst) > 0 {
			flow := cfg.Flows().Add().SetName(fmt.Sprintf("%s_default", name))
			applyCommon(flow, len(defaultDst))
			if flowType == "ipv6" {
				v6 := flow.Packet().Add().Ipv6()
				v6.Src().SetValues(defaultPfx1V6Lists)
				v6.Dst().SetValues(defaultDst)
				v6.HopLimit().SetValue(innerTTL)
				v6.TrafficClass().SetValue(dscp << 2)
			} else {
				v4 := flow.Packet().Add().Ipv4()
				v4.Src().SetValues(defaultPfx1V4Lists)
				v4.Dst().SetValues(defaultDst)
				v4.TimeToLive().SetValue(innerTTL)
				v4.Priority().Dscp().Phb().SetValue(dscp)
			}
			addUDP(flow)
			flows = append(flows, flow)
		}
		return flows
	}
	// ---- Per-VRF flow case ----
	for idx, entry := range orderedVRFs {
		flow := cfg.Flows().Add().SetName(fmt.Sprintf("%s_%s_%d", name, entry.VRF, idx))
		dstCount := len(entry.Prefixes)
		applyCommon(flow, dstCount)
		isDefault := strings.ToUpper(entry.VRF) == "DEFAULT"
		// ---- VLAN ONLY for non-default VRFs ----
		if !isDefault {
			flow.Packet().Add().Vlan().Id().SetValue(vlanID)
		}
		if flowType == "ipv6" {
			v6 := flow.Packet().Add().Ipv6()
			if isDefault {
				v6.Src().SetValue(lookupSrcIP(entry.VRF, true))
			} else {
				srcV6List := make([]string, dstCount)
				for i := range srcV6List {
					srcV6List[i] = lookupSrcIP(entry.VRF, true)
				}
				v6.Src().SetValues(srcV6List)
			}
			v6.Dst().SetValues(entry.Prefixes)
			v6.HopLimit().SetValue(innerTTL)
			v6.TrafficClass().SetValue(dscp << 2)
		} else {
			v4 := flow.Packet().Add().Ipv4()
			if isDefault {
				v4.Src().SetValue(lookupSrcIP(entry.VRF, false))
			} else {
				srcV4List := make([]string, dstCount)
				for i := range srcV4List {
					srcV4List[i] = lookupSrcIP(entry.VRF, false)
				}
				v4.Src().SetValues(srcV4List)
			}
			v4.Dst().SetValues(entry.Prefixes)
			v4.TimeToLive().SetValue(innerTTL)
			v4.Priority().Dscp().Phb().SetValue(dscp)
		}
		addUDP(flow)
		flows = append(flows, flow)
	}
	return flows
}

// randRange generates `count` random uint32 values in the range [min, max].
func randRange(min, max, count int) []uint32 {
	result := make([]uint32, count)
	for i := range result {
		result[i] = uint32(min + rand.Intn(max-min+1))
	}
	return result
}

// enableCapture enables packet capture on specified OTG ports.
func enableCapture(t *testing.T, otg *otg.OTG, topo gosnappi.Config, otgPortNames []string) {
	t.Helper()
	for _, port := range otgPortNames {
		topo.Captures().Add().SetName(port).SetPortNames([]string{port}).SetFormat(gosnappi.CaptureFormat.PCAP)
	}
	otg.PushConfig(t, topo)
}

// clearCapture clears packet capture from all OTG ports.
func clearCapture(t *testing.T, otg *otg.OTG, topo gosnappi.Config) {
	t.Helper()
	topo.Captures().Clear()
	otg.PushConfig(t, topo)
}

// startCapture starts packet capture on OTG ports.
func startCapture(t *testing.T, ate *ondatra.ATEDevice) {
	t.Helper()
	otg := ate.OTG()
	cs := gosnappi.NewControlState()
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.START)
	otg.SetControlState(t, cs)
}

// stopCapture stops packet capture on OTG ports.
func stopCapture(t *testing.T, ate *ondatra.ATEDevice) {
	t.Helper()
	otg := ate.OTG()
	cs := gosnappi.NewControlState()
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
	otg.SetControlState(t, cs)
}

// configStaticArp configures static ARP entries for gRIBI next hop resolution.
func configStaticArp(p, ipaddr, macAddr, protoType string) *oc.Interface {
	i := &oc.Interface{Name: ygot.String(p)}
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	s := i.GetOrCreateSubinterface(0)
	if protoType == "ipv4" {
		s4 := s.GetOrCreateIpv4()
		n4 := s4.GetOrCreateNeighbor(ipaddr)
		n4.LinkLayerAddress = ygot.String(macAddr)
	} else {
		s6 := s.GetOrCreateIpv6()
		n6 := s6.GetOrCreateNeighbor(ipaddr)
		n6.LinkLayerAddress = ygot.String(macAddr)
	}
	return i
}

// staticARPWithSecondaryIP configures secondary IPs and static ARP for gRIBI compatibility.
func staticARPWithSecondaryIP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	p3 := dut.Port(t, "port3")
	gnmi.Update(t, dut, gnmi.OC().Interface(p3.Name()).Config(), dutPort3DummyIP.NewOCInterface(p3.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p3.Name()).Config(), configStaticArp(p3.Name(), otgPort3DummyIP.IPv4, dstMac, "ipv4"))
	p4 := dut.Port(t, "port4")
	gnmi.Update(t, dut, gnmi.OC().Interface(p4.Name()).Config(), dutPort4DummyIP.NewOCInterface(p4.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().Interface(p4.Name()).Config(), configStaticArp(p4.Name(), otgPort4DummyIP.IPv4, dstMac, "ipv4"))
}

// testLoadBalance to ensure 50:50 Load Balancing.
func testLoadBalance(t *testing.T, ate *ondatra.ATEDevice, portNames []string) []uint64 {
	t.Helper()
	var rxs []uint64
	for _, aggName := range portNames {
		metrics := gnmi.Get(t, ate.OTG(), gnmi.OTG().Port(aggName).State())
		rxs = append(rxs, (metrics.GetCounters().GetInFrames()))
	}
	var total uint64
	for _, rx := range rxs {
		total += rx
	}
	for idx, rx := range rxs {
		rxs[idx] = (rx * 100) / total
	}
	return rxs
}
