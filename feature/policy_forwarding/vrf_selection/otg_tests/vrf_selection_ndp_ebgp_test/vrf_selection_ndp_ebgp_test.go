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

package vrf_selection_ndp_ebgp_test

import (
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
	otgconfighelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_config_helpers"
	otgvalidationhelpers "github.com/openconfig/featureprofiles/internal/otg_helpers/otg_validation_helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/gnmi/oc/ocpath"
	otgtelemetry "github.com/openconfig/ondatra/gnmi/otg"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	dutAS = 64500
	ateAS = 64501

	vrf10Name              = "VRF-10"
	vrfSelectionPolicyName = "VRF-SELECT-POLICY"
	routePolicyAcceptAll   = "ALLOW"

	rule10SeqID = 10
	rule20SeqID = 20
	rule30SeqID = 30

	ateLagAdvPrefixV4  = "198.19.0.0/24"
	ateLagAdvPrefixV6  = "2001:db8:20::/64"
	ebgpDestPrefixV4   = "198.51.100.0/24"
	ebgpDestPrefixV6   = "2001:db8:1::/64"
	vrf10DestPrefixV4  = "203.0.113.0/24"
	vrf10DestPrefixV6  = "2001:db8:2::/64"
	defaultTrafficSrc4 = "198.19.0.1"
	defaultTrafficSrc6 = "2001:db8:20::1"
	steeredTrafficSrc4 = "198.18.0.1"
	steeredTrafficSrc6 = "2001:db8:10::1"
	defaultTrafficDst4 = "198.51.100.1"
	defaultTrafficDst6 = "2001:db8:1::1"
	vrf10TrafficDst4   = "203.0.113.1"
	vrf10TrafficDst6   = "2001:db8:2::1"

	dscpDefault      = 20
	dscpSteered0     = 0
	dscpVRF10        = 10
	trafficFrameSize = 512
	trafficRatePps   = 1000
	trafficPackets   = 10000
	trafficTimeout   = 60 * time.Second
	controlTimeout   = 2 * time.Minute
	// controlPlaneSlackPkts bounds the non-test packets (BGP keepalives/updates and IPv6 ND) that
	// may egress DUT Port3/Port4 during a traffic pass. A misrouted 10,000-packet flow exceeds it.
	controlPlaneSlackPkts = 500
	// warmupLossMarginPkts bounds the warm-up burst packets that may be lost (e.g. while egress ARP/NDP
	// resolves) when waiting for the DUT counters to include the warm-up burst.
	warmupLossMarginPkts = 100

	flow1IPv4DefaultVRF = "Flow-1-Default-IPv4"
	flow2IPv6DefaultVRF = "Flow-2-Default-IPv6"
	flow3IPv4VRF10      = "Flow-3-Steered-IPv4"
	flow4IPv6VRF10      = "Flow-4-Steered-IPv6"
)

var (
	// DUT:LAG1 (Port1, Port2) attributes in DEFAULT VRF.
	dutLag1 = attrs.Attributes{
		Desc:    "DUT LAG1 to ATE LAG1",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}

	// ATE:LAG1 (Port1, Port2) attributes in DEFAULT VRF.
	ateLag1 = attrs.Attributes{
		Name:    "ateLag1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}

	// DUT:Port3 attributes in DEFAULT VRF (egress for eBGP routes).
	dutPort3 = attrs.Attributes{
		Desc:    "DUT Port3 to ATE Port3 (DEFAULT VRF)",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}

	// ATE:Port3 attributes in DEFAULT VRF.
	atePort3 = attrs.Attributes{
		Name:    "atePort3",
		MAC:     "02:00:03:01:01:01",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}

	// DUT:Port4 attributes in VRF-10 (egress for VRF-steered traffic).
	dutPort4 = attrs.Attributes{
		Desc:    "DUT Port4 to ATE Port4 (VRF-10)",
		IPv4:    "192.0.2.9",
		IPv6:    "2001:db8::9",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}

	// ATE:Port4 attributes in VRF-10.
	atePort4 = attrs.Attributes{
		Name:    "atePort4",
		MAC:     "02:00:04:01:01:01",
		IPv4:    "192.0.2.10",
		IPv6:    "2001:db8::a",
		IPv4Len: ipv4PrefixLen,
		IPv6Len: ipv6PrefixLen,
	}
)

// testEnv encapsulates the testbed devices, OTG configuration, and dynamic LAG interface data.
type testEnv struct {
	dut      *ondatra.DUTDevice
	ate      *ondatra.ATEDevice
	top      gosnappi.Config
	aggID    string
	aggPorts []*ondatra.Port
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// setupEnvironment initializes the testbed devices and resolves the next available aggregate
// interface name on the DUT.
func setupEnvironment(t *testing.T) *testEnv {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	aggID := netutil.NextAggregateInterface(t, dut)
	aggPorts := []*ondatra.Port{
		dut.Port(t, "port1"),
		dut.Port(t, "port2"),
	}

	return &testEnv{
		dut:      dut,
		ate:      ate,
		top:      gosnappi.NewConfig(),
		aggID:    aggID,
		aggPorts: aggPorts,
	}
}

// cleanupDUT removes the configuration added by this test. Each delete runs in isolation so that a
// failure (e.g. on a path the DUT never accepted) is logged without skipping the remaining deletes.
func cleanupDUT(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	defNI := deviations.DefaultNetworkInstance(dut)
	del := func(desc string, fn func(t testing.TB)) {
		if errMsg := testt.CaptureFatal(t, fn); errMsg != nil {
			t.Logf("Cleanup: failed to delete %s: %s", desc, *errMsg)
		}
	}

	del("policy-forwarding", func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(defNI).PolicyForwarding().Config())
	})
	del("BGP", func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(defNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Config())
	})
	del("routing policy "+routePolicyAcceptAll, func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().RoutingPolicy().PolicyDefinition(routePolicyAcceptAll).Config())
	})
	del("network instance "+vrf10Name, func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(vrf10Name).Config())
	})
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, intfName := range []string{env.aggID, dut.Port(t, "port3").Name()} {
			intfID := intfName
			if deviations.InterfaceRefInterfaceIDFormat(dut) {
				intfID = fmt.Sprintf("%s.0", intfName)
			}
			del(fmt.Sprintf("%s interface %s", defNI, intfID), func(t testing.TB) {
				gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(defNI).Interface(intfID).Config())
			})
		}
	}
	for _, portID := range []string{"port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		del(portName+" subinterface 0", func(t testing.TB) {
			gnmi.Delete(t, dut, gnmi.OC().Interface(portName).Subinterface(0).Config())
		})
	}
	// Same deletes as cfgplugins.DeleteAggregate (which requires *testing.T), isolated per path.
	del(env.aggID+" min-links", func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().Interface(env.aggID).Aggregation().MinLinks().Config())
	})
	for _, port := range env.aggPorts {
		del(port.Name()+" aggregate-id", func(t testing.TB) {
			gnmi.Delete(t, dut, gnmi.OC().Interface(port.Name()).Ethernet().AggregateId().Config())
		})
	}
	// Delete the aggregate interface and its LACP config in one atomic SetRequest: some platforms
	// reject deleting the interface while LACP references it, others reject deleting the LACP
	// stanza while the interface still has lag-type LACP.
	del("aggregate interface and LACP config "+env.aggID, func(t testing.TB) {
		b := &gnmi.SetBatch{}
		gnmi.BatchDelete(b, gnmi.OC().Interface(env.aggID).Config())
		gnmi.BatchDelete(b, gnmi.OC().Lacp().Interface(env.aggID).Config())
		b.Set(t, dut)
	})
}

// TestVRFSelectionNDPEBGP implements RT-3.5: Dual-Stack eBGP Session Establishment
// and IPv6 NDP Resolution over LAG with Active VRF Selection Policy.
func TestVRFSelectionNDPEBGP(t *testing.T) {
	env := setupEnvironment(t)
	var otgStarted bool

	// Register cleanup before executing any configuration pushes or destructive operations.
	t.Cleanup(func() {
		t.Log("Cleanup: Stopping OTG protocols and removing VRF selection policy, BGP, VRF-10, and LAG configurations")
		if otgStarted {
			env.ate.OTG().StopProtocols(t)
		}
		cleanupDUT(t, env)
	})

	if hardwareInitCfg := cfgplugins.NewDUTHardwareInit(t, env.dut, cfgplugins.FeatureVrfSelectionExtended); hardwareInitCfg != "" {
		helpers.GnmiCLIConfig(t, env.dut, hardwareInitCfg)
	}

	// RT-3.5.1: Baseline LAG, Dual-Stack eBGP, and VRF Selection Policy Configuration and Control-Plane Verification.
	var flowNames []string
	t.Run("RT-3.5.1: Baseline LAG, Dual-Stack eBGP, and VRF Selection Policy Configuration and Control-Plane Verification", func(t *testing.T) {
		// RT-3.5.1 Step 1: Configure Network Instances, Interfaces, and Static Routing on DUT.
		t.Log("RT-3.5.1 Step 1: Configuring DEFAULT and VRF-10 network instances, LAG1, physical interfaces, and static routes on DUT")
		configureDUTNetworkInstancesAndInterfaces(t, env)

		// RT-3.5.1 Step 2: Configure and Apply VRF Selection Policy on DUT Ingress LAG Interface.
		t.Log("RT-3.5.1 Step 2: Configuring VRF-SELECT-POLICY and applying to DUT ingress LAG subinterface 0 before starting protocols")
		configureDUTVRFSelectionPolicy(t, env)

		// RT-3.5.1 Step 3: Configure Dual-Stack eBGP on DUT and ATE and Start Protocols.
		t.Log("RT-3.5.1 Step 3: Configuring dual-stack eBGP on DUT and ATE (LAG1 and Port3) and starting OTG protocols")
		configureDUTBGP(t, env)
		configureATE(t, env)
		flowNames = configureOTGTrafficFlows(t, env)
		env.ate.OTG().PushConfig(t, env.top)
		env.ate.OTG().StartProtocols(t)
		otgStarted = true

		// RT-3.5.1 Step 4: Verify Control-Plane State (LAG, IPv6 NDP Neighbor Cache, eBGP Sessions, and AFT Routes)
		// with VRF-SELECT-POLICY active from initial protocol bringup, and across an OTG protocol restart cycle.
		t.Log("RT-3.5.1 Step 4: Verifying initial LACP LAG state, IPv6 NDP neighbor resolution, dual-stack eBGP sessions, AFT routes, and VRF selection policy state")
		verifyControlPlaneState(t, env)
		cfgplugins.VerifyOTGBGPEstablished(t, env.ate, controlTimeout)

		t.Log("RT-3.5.1 Step 4: Verifying control-plane recovery across OTG protocol stop/start cycle while VRF-SELECT-POLICY remains active")
		env.ate.OTG().StopProtocols(t)
		waitForBGPSessionsDown(t, env)
		env.ate.OTG().StartProtocols(t)
		verifyControlPlaneState(t, env)
		cfgplugins.VerifyOTGBGPEstablished(t, env.ate, controlTimeout)
	})

	// RT-3.5.2: Dual-Stack Data Plane Forwarding Verification for Default VRF eBGP Routes and VRF-Steered Traffic.
	t.Run("RT-3.5.2: Dual-Stack Data Plane Forwarding Verification for Default VRF eBGP Routes and VRF-Steered Traffic", func(t *testing.T) {
		// RT-3.5.2 Step 1 & Step 2 & Step 3: Transmit traffic, verify zero packet loss, verify policy rule counters, and verify control-plane stability.
		t.Log("RT-3.5.2: Transmitting dual-stack traffic flows and verifying forwarding, policy rule counters, and eBGP/NDP stability")
		runAndVerifyTraffic(t, env, flowNames)
	})
}

// configureDUTNetworkInstancesAndInterfaces implements RT-3.5.1 Step 1:
//   - Initializes DEFAULT and VRF-10 network instances using cfgplugins.NewNetworkInstance.
//   - Configures LACP LAG (port1, port2) using cfgplugins.NewAggregateInterface and cfgplugins.SetupAggregateAtomically.
//   - Configures physical ports port3 (DEFAULT VRF) and port4 (VRF-10).
//   - Configures IPv4 and IPv6 static routes in VRF-10 using cfgplugins.NewStaticRouteCfg.
func configureDUTNetworkInstancesAndInterfaces(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut

	// Initialize the default network instance first.
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	// Clear any pre-existing IPv4/IPv6 and interface configurations on DUT test ports before LAG/interface setup.
	clearBatch := &gnmi.SetBatch{}
	for _, p := range dut.Ports() {
		gnmi.BatchDelete(clearBatch, gnmi.OC().Interface(p.Name()).Subinterface(0).Ipv4().Config())
		gnmi.BatchDelete(clearBatch, gnmi.OC().Interface(p.Name()).Subinterface(0).Ipv6().Config())
		gnmi.BatchDelete(clearBatch, gnmi.OC().Interface(p.Name()).Config())
	}
	clearBatch.Set(t, dut)

	// Create VRF-10 network instance via shared library helper.
	niBatch := &gnmi.SetBatch{}
	cfgplugins.NewNetworkInstance(t, dut, niBatch, &cfgplugins.NetworkInstanceParams{
		Name:    vrf10Name,
		Default: false,
	})
	niBatch.Set(t, dut)

	// Configure LACP LAG (aggID) on DUT port1 and port2 with dual-stack addresses.
	if deviations.AggregateAtomicUpdate(dut) {
		cfgplugins.DeleteAggregate(t, dut, env.aggID, env.aggPorts)
		cfgplugins.SetupAggregateAtomically(t, dut, env.aggID, env.aggPorts)
	}
	activity := oc.Lacp_LacpActivityType_ACTIVE
	period := oc.Lacp_LacpPeriodType_FAST
	aggData := &cfgplugins.DUTAggData{
		Attributes:   dutLag1,
		LagName:      env.aggID,
		AggType:      oc.IfAggregate_AggregationType_LACP,
		OndatraPorts: env.aggPorts,
		LacpParams: &cfgplugins.LACPParams{
			Activity: &activity,
			Period:   &period,
		},
	}
	aggBatch := &gnmi.SetBatch{}
	agg := cfgplugins.NewAggregateInterface(t, dut, aggBatch, aggData)
	if deviations.IPv4MissingEnabled(dut) {
		// agg is already queued in aggBatch by NewAggregateInterface; clearing the field updates that entry.
		agg.GetOrCreateSubinterface(0).GetOrCreateIpv4().Enabled = nil
	}
	aggBatch.Set(t, dut)

	// Configure DUT Port3 (DEFAULT VRF egress) and DUT Port4 (VRF-10 egress).
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")
	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, p3)
		fptest.SetPortSpeed(t, p4)
	}

	gnmi.Replace(t, dut, gnmi.OC().Interface(p3.Name()).Config(), dutPort3.NewOCInterface(p3.Name(), dut))
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		cfgplugins.AssignToNetworkInstance(t, dut, env.aggID, deviations.DefaultNetworkInstance(dut), 0)
		cfgplugins.AssignToNetworkInstance(t, dut, p3.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}

	if deviations.InterfaceConfigVRFBeforeAddress(dut) {
		cfgplugins.AssignToNetworkInstance(t, dut, p4.Name(), vrf10Name, 0)
		gnmi.Update(t, dut, gnmi.OC().Interface(p4.Name()).Config(), dutPort4.NewOCInterface(p4.Name(), dut))
	} else {
		gnmi.Replace(t, dut, gnmi.OC().Interface(p4.Name()).Config(), dutPort4.NewOCInterface(p4.Name(), dut))
		cfgplugins.AssignToNetworkInstance(t, dut, p4.Name(), vrf10Name, 0)
	}

	// Configure static routes in VRF-10 pointing to ATE:Port4 (192.0.2.10 and 2001:db8::a).
	srBatch := &gnmi.SetBatch{}
	for _, sr := range []struct{ prefix, nextHop string }{
		{prefix: vrf10DestPrefixV4, nextHop: atePort4.IPv4},
		{prefix: vrf10DestPrefixV6, nextHop: atePort4.IPv6},
	} {
		if _, err := cfgplugins.NewStaticRouteCfg(srBatch, &cfgplugins.StaticRouteCfg{
			NetworkInstance: vrf10Name,
			Prefix:          sr.prefix,
			NextHops: map[string]oc.NetworkInstance_Protocol_Static_NextHop_NextHop_Union{
				"0": oc.UnionString(sr.nextHop),
			},
		}, dut); err != nil {
			t.Fatalf("NewStaticRouteCfg(%s via %s in %s) failed: %v", sr.prefix, sr.nextHop, vrf10Name, err)
		}
	}
	srBatch.Set(t, dut)
}

// configureDUTBGP implements RT-3.5.1 Step 3 (DUT side):
//   - Configures an unconditional ACCEPT_ROUTE routing policy ("ALLOW") using cfgplugins.ConfigureBGPRoutePolicy.
//   - Configures BGP global (AS 64500, router-id 192.0.2.1), peer groups, and dual-stack eBGP neighbors
//     over LAG1 (AS 64501: 192.0.2.2 and 2001:db8::2) and Port3 (AS 64501: 192.0.2.6 and 2001:db8::6).
func configureDUTBGP(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut

	cfgplugins.BGPClearConfig(t, dut)

	bgpBatch := &gnmi.SetBatch{}
	if _, err := cfgplugins.ConfigureBGPRoutePolicy(t, bgpBatch, cfgplugins.BGPPolicyConfig{
		PolicyName:  routePolicyAcceptAll,
		StatementID: "accept-all",
	}); err != nil {
		t.Fatalf("ConfigureBGPRoutePolicy(%q) failed: %v", routePolicyAcceptAll, err)
	}

	policyName := routePolicyAcceptAll
	tmpBatch := &gnmi.SetBatch{}
	bgpProto := cfgplugins.ConfigureDUTBGP(t, dut, tmpBatch, cfgplugins.BGPConfig{
		DutAS:    dutAS,
		RouterID: dutLag1.IPv4,
	})
	bgp := bgpProto.GetOrCreateBgp()

	// Dual-stack eBGP peer groups and neighbors over LAG1 (192.0.2.2 and 2001:db8::2).
	cfgplugins.AppendBGPNeighbor(t, dut, tmpBatch, bgp, cfgplugins.BGPNeighborConfig{
		AteAS:        ateAS,
		PortName:     "LAG1-",
		NeighborIPv4: ateLag1.IPv4,
		NeighborIPv6: ateLag1.IPv6,
		PolicyName:   &policyName,
	})
	// Dual-stack eBGP peer groups and neighbors over Port3 (192.0.2.6 and 2001:db8::6).
	cfgplugins.AppendBGPNeighbor(t, dut, tmpBatch, bgp, cfgplugins.BGPNeighborConfig{
		AteAS:        ateAS,
		PortName:     "PORT3-",
		NeighborIPv4: atePort3.IPv4,
		NeighborIPv6: atePort3.IPv6,
		PolicyName:   &policyName,
	})

	// Remove opposite-family AFI-SAFI entries added by AppendBGPNeighbor so IPv4 neighbors only
	// configure IPV4_UNICAST and IPv6 neighbors only configure IPV6_UNICAST.
	delete(bgp.GetOrCreateNeighbor(ateLag1.IPv4).AfiSafi, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	delete(bgp.GetOrCreateNeighbor(atePort3.IPv4).AfiSafi, oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST)
	delete(bgp.GetOrCreateNeighbor(ateLag1.IPv6).AfiSafi, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)
	delete(bgp.GetOrCreateNeighbor(atePort3.IPv6).AfiSafi, oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST)

	if deviations.RoutePolicyUnderAFIUnsupported(dut) {
		for _, pgName := range []string{"LAG1-BGP-PEER-GROUP-V4", "LAG1-BGP-PEER-GROUP-V6", "PORT3-BGP-PEER-GROUP-V4", "PORT3-BGP-PEER-GROUP-V6"} {
			pg := bgp.GetOrCreatePeerGroup(pgName)
			for _, af := range pg.AfiSafi {
				af.ApplyPolicy = nil
			}
			pgPolicy := pg.GetOrCreateApplyPolicy()
			pgPolicy.ImportPolicy = []string{routePolicyAcceptAll}
			pgPolicy.ExportPolicy = []string{routePolicyAcceptAll}
			pgPolicy.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
			pgPolicy.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
		}
		for _, nbrAddr := range []string{ateLag1.IPv4, ateLag1.IPv6, atePort3.IPv4, atePort3.IPv6} {
			nbr := bgp.GetOrCreateNeighbor(nbrAddr)
			for _, af := range nbr.AfiSafi {
				af.ApplyPolicy = nil
			}
			nbrPolicy := nbr.GetOrCreateApplyPolicy()
			nbrPolicy.ImportPolicy = []string{routePolicyAcceptAll}
			nbrPolicy.ExportPolicy = []string{routePolicyAcceptAll}
			nbrPolicy.SetDefaultImportPolicy(oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
			nbrPolicy.SetDefaultExportPolicy(oc.RoutingPolicy_DefaultPolicyType_ACCEPT_ROUTE)
		}
	}

	defNI := deviations.DefaultNetworkInstance(dut)
	gnmi.BatchUpdate(bgpBatch, gnmi.OC().NetworkInstance(defNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Config(), bgpProto)
	bgpBatch.Set(t, dut)
}

// configureATE implements RT-3.5.1 Step 1 & Step 3 (ATE side):
//   - Configures OTG LAG1 (port1, port2) with LACP active mode and dual-stack addresses using otgconfighelpers.
//   - Configures OTG Port3 (DEFAULT VRF egress) and OTG Port4 (VRF-10 egress) using otgconfighelpers.
//   - Configures OTG dual-stack eBGP peers on ATE:LAG1 (AS 64501) and ATE:Port3 (AS 64501), advertising
//     198.19.0.0/24 and 2001:db8:20::/64 from ATE:LAG1 and 198.51.100.0/24 and 2001:db8:1::/64 from ATE:Port3.
func configureATE(t *testing.T, env *testEnv) {
	t.Helper()
	ate := env.ate
	top := env.top

	// Configure OTG LAG1 on port1 and port2.
	lagPort := &otgconfighelpers.Port{
		Name:        ateLag1.Name,
		AggMAC:      ateLag1.MAC,
		MemberPorts: []string{"port1", "port2"},
		LagID:       1,
		IsLag:       true,
		Interfaces: []*otgconfighelpers.InterfaceProperties{
			{
				Name:        ateLag1.Name,
				MAC:         ateLag1.MAC,
				IPv4:        ateLag1.IPv4,
				IPv4Gateway: dutLag1.IPv4,
				IPv4Len:     uint32(ateLag1.IPv4Len),
				IPv6:        ateLag1.IPv6,
				IPv6Gateway: dutLag1.IPv6,
				IPv6Len:     uint32(ateLag1.IPv6Len),
			},
		},
	}
	otgconfighelpers.ConfigureNetworkInterface(t, top, ate, lagPort)
	memberMACs := []string{"02:00:01:01:01:02", "02:00:01:01:01:03"}
	for _, lag := range top.Lags().Items() {
		if lag.Name() == ateLag1.Name {
			for idx, mp := range lag.Ports().Items() {
				if idx < len(memberMACs) {
					mp.Ethernet().SetMac(memberMACs[idx])
				}
			}
		}
	}

	// Configure OTG Port3 (DEFAULT VRF egress).
	p3 := ate.Port(t, "port3")
	phyPort3 := &otgconfighelpers.Port{
		Name: p3.ID(),
		Interfaces: []*otgconfighelpers.InterfaceProperties{
			{
				Name:        atePort3.Name,
				MAC:         atePort3.MAC,
				IPv4:        atePort3.IPv4,
				IPv4Gateway: dutPort3.IPv4,
				IPv4Len:     uint32(atePort3.IPv4Len),
				IPv6:        atePort3.IPv6,
				IPv6Gateway: dutPort3.IPv6,
				IPv6Len:     uint32(atePort3.IPv6Len),
			},
		},
	}
	otgconfighelpers.ConfigureNetworkInterface(t, top, ate, phyPort3)

	// Configure OTG Port4 (VRF-10 egress).
	p4 := ate.Port(t, "port4")
	phyPort4 := &otgconfighelpers.Port{
		Name: p4.ID(),
		Interfaces: []*otgconfighelpers.InterfaceProperties{
			{
				Name:        atePort4.Name,
				MAC:         atePort4.MAC,
				IPv4:        atePort4.IPv4,
				IPv4Gateway: dutPort4.IPv4,
				IPv4Len:     uint32(atePort4.IPv4Len),
				IPv6:        atePort4.IPv6,
				IPv6Gateway: dutPort4.IPv6,
				IPv6Len:     uint32(atePort4.IPv6Len),
			},
		},
	}
	otgconfighelpers.ConfigureNetworkInterface(t, top, ate, phyPort4)

	// Disable RS-FEC on 100G-FR ATE ports (e.g., Novus 100G-FR cards).
	var p100gbasefr []string
	for _, p := range ate.Ports() {
		if p.PMD() == ondatra.PMD100GBASEFR {
			p100gbasefr = append(p100gbasefr, p.ID())
		}
	}
	if len(p100gbasefr) > 0 {
		l1Settings := top.Layer1().Add().SetName("L1").SetPortNames(p100gbasefr)
		l1Settings.SetAutoNegotiate(true).SetIeeeMediaDefaults(false).SetSpeed("speed_100_gbps")
		l1Settings.AutoNegotiation().SetRsFec(false)
	}

	// Locate OTG devices for ATE:LAG1 and ATE:Port3 to attach dual-stack eBGP peers.
	var lagDev, port3Dev gosnappi.Device
	for _, dev := range top.Devices().Items() {
		switch dev.Name() {
		case ateLag1.Name + ".Dev":
			lagDev = dev
		case atePort3.Name + ".Dev":
			port3Dev = dev
		}
	}
	if lagDev == nil || port3Dev == nil {
		t.Fatalf("Failed to find OTG devices for %s or %s", ateLag1.Name, atePort3.Name)
	}

	// Configure dual-stack eBGP peers on ATE:LAG1 (AS 64501 -> DUT 192.0.2.1 / 2001:db8::1)
	// and advertise IPv4 prefix 198.19.0.0/24 and IPv6 prefix 2001:db8:20::/64.
	lagBGPv4 := otgconfighelpers.AddBGPV4Peer(lagDev, ateLag1.Name+".IPv4",
		otgconfighelpers.WithBGPName(ateLag1.Name+".BGPv4"),
		otgconfighelpers.WithBGPRouterID(ateLag1.IPv4),
		otgconfighelpers.WithBGPPeerAddress(dutLag1.IPv4),
		otgconfighelpers.WithBGPASNumber(ateAS),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV4Pfx(true),
	)
	otgconfighelpers.AddBGPV4Routes(lagBGPv4, ateLag1.Name+".BGPv4.Routes", []string{ateLagAdvPrefixV4},
		otgconfighelpers.WithBGPRouteNextHopIPv4(ateLag1.IPv4),
	)

	lagBGPv6 := otgconfighelpers.AddBGPV6Peer(lagDev, ateLag1.Name+".IPv6",
		otgconfighelpers.WithBGPName(ateLag1.Name+".BGPv6"),
		otgconfighelpers.WithBGPRouterID(ateLag1.IPv4),
		otgconfighelpers.WithBGPPeerAddress(dutLag1.IPv6),
		otgconfighelpers.WithBGPASNumber(ateAS),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV6Pfx(true),
	)
	otgconfighelpers.AddBGPV6Routes(lagBGPv6, ateLag1.Name+".BGPv6.Routes", []string{ateLagAdvPrefixV6},
		otgconfighelpers.WithBGPRouteNextHopIPv6(ateLag1.IPv6),
	)

	// Configure dual-stack eBGP peers on ATE:Port3 (AS 64501 -> DUT 192.0.2.5 / 2001:db8::5)
	// and advertise IPv4 prefix 198.51.100.0/24 and IPv6 prefix 2001:db8:1::/64.
	port3BGPv4 := otgconfighelpers.AddBGPV4Peer(port3Dev, atePort3.Name+".IPv4",
		otgconfighelpers.WithBGPName(atePort3.Name+".BGPv4"),
		otgconfighelpers.WithBGPRouterID(atePort3.IPv4),
		otgconfighelpers.WithBGPPeerAddress(dutPort3.IPv4),
		otgconfighelpers.WithBGPASNumber(ateAS),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV4Pfx(true),
	)
	otgconfighelpers.AddBGPV4Routes(port3BGPv4, atePort3.Name+".BGPv4.Routes", []string{ebgpDestPrefixV4},
		otgconfighelpers.WithBGPRouteNextHopIPv4(atePort3.IPv4),
	)

	port3BGPv6 := otgconfighelpers.AddBGPV6Peer(port3Dev, atePort3.Name+".IPv6",
		otgconfighelpers.WithBGPName(atePort3.Name+".BGPv6"),
		otgconfighelpers.WithBGPRouterID(atePort3.IPv4),
		otgconfighelpers.WithBGPPeerAddress(dutPort3.IPv6),
		otgconfighelpers.WithBGPASNumber(ateAS),
		otgconfighelpers.WithBGPEBGP(),
		otgconfighelpers.WithoutBGPGR(),
		otgconfighelpers.WithBGPLearnedV6Pfx(true),
	)
	otgconfighelpers.AddBGPV6Routes(port3BGPv6, atePort3.Name+".BGPv6.Routes", []string{ebgpDestPrefixV6},
		otgconfighelpers.WithBGPRouteNextHopIPv6(atePort3.IPv6),
	)
}

// buildVRFSelectionPolicy constructs VRF-SELECT-POLICY with the IPv4 (Rule 10) and IPv6 (Rule 20)
// DSCP [0, 10] VRF-10 steering rules and the trailing DEFAULT catch-all rule(s).
func buildVRFSelectionPolicy(dut *ondatra.DUTDevice) *oc.NetworkInstance_PolicyForwarding {
	defNI := deviations.DefaultNetworkInstance(dut)
	pf := &oc.NetworkInstance_PolicyForwarding{}
	policy := pf.GetOrCreatePolicy(vrfSelectionPolicyName)
	policy.SetType(oc.Policy_Type_VRF_SELECTION_POLICY)

	r10 := policy.GetOrCreateRule(rule10SeqID)
	r10.GetOrCreateIpv4().SetDscpSet([]uint8{dscpSteered0, dscpVRF10})
	r10.GetOrCreateAction().SetNetworkInstance(vrf10Name)

	r20 := policy.GetOrCreateRule(rule20SeqID)
	r20.GetOrCreateIpv6().SetDscpSet([]uint8{dscpSteered0, dscpVRF10})
	r20.GetOrCreateAction().SetNetworkInstance(vrf10Name)

	if deviations.PfRequireMatchDefaultRule(dut) {
		defV4Rule := policy.GetOrCreateRule(rule30SeqID)
		defV4Rule.GetOrCreateL2().SetEthertype(oc.PacketMatchTypes_ETHERTYPE_ETHERTYPE_IPV4)
		defV4Rule.GetOrCreateAction().SetNetworkInstance(defNI)
		defV6Rule := policy.GetOrCreateRule(rule30SeqID + 10)
		defV6Rule.GetOrCreateL2().SetEthertype(oc.PacketMatchTypes_ETHERTYPE_ETHERTYPE_IPV6)
		defV6Rule.GetOrCreateAction().SetNetworkInstance(defNI)
	} else {
		defRule := policy.GetOrCreateRule(rule30SeqID)
		defRule.GetOrCreateAction().SetNetworkInstance(defNI)
	}
	return pf
}

// pfInterfaceID returns the policy-forwarding interface-id of the DUT's ingress LAG subinterface 0.
func pfInterfaceID(dut *ondatra.DUTDevice, aggID string) string {
	if deviations.InterfaceIDFormatRequiredForPolicyForwarding(dut) || deviations.InterfaceRefInterfaceIDFormat(dut) {
		return aggID + ".0"
	}
	return aggID
}

// bindVRFSelectionPolicyToIngressLAG attaches VRF-SELECT-POLICY to the DUT's ingress LAG subinterface 0.
func bindVRFSelectionPolicyToIngressLAG(t testing.TB, env *testEnv) {
	t.Helper()
	dut := env.dut
	defNI := deviations.DefaultNetworkInstance(dut)
	interfaceID := pfInterfaceID(dut, env.aggID)
	d := &oc.Root{}
	iface := d.GetOrCreateNetworkInstance(defNI).GetOrCreatePolicyForwarding().GetOrCreateInterface(interfaceID)
	iface.SetApplyVrfSelectionPolicy(vrfSelectionPolicyName)
	iface.GetOrCreateInterfaceRef().SetInterface(env.aggID)
	iface.GetOrCreateInterfaceRef().SetSubinterface(0)
	if deviations.InterfaceRefConfigUnsupported(dut) {
		iface.InterfaceRef = nil
	}
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(defNI).PolicyForwarding().Interface(interfaceID).Config(), iface)
}

// configureDUTVRFSelectionPolicy implements RT-3.5.1 Step 2:
//   - Configures VRF-SELECT-POLICY under the DEFAULT network instance:
//   - Rule 10: IPv4 dscp-set [0, 10] -> action network-instance VRF-10.
//   - Rule 20: IPv6 dscp-set [0, 10] -> action network-instance VRF-10.
//   - Rule 30: Default catch-all rule -> action network-instance DEFAULT (or L2 ethertype IPv4/IPv6 rules when PfRequireMatchDefaultRule is enabled).
//   - Binds VRF-SELECT-POLICY to the ingress LAG interface (aggID) subinterface 0.
func configureDUTVRFSelectionPolicy(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	defNI := deviations.DefaultNetworkInstance(dut)
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(defNI).PolicyForwarding().Config(), buildVRFSelectionPolicy(dut))
	bindVRFSelectionPolicyToIngressLAG(t, env)
}

// verifyControlPlaneState implements RT-3.5.1 Step 4:
//   - Verifies OTG and DUT LAG operational status is UP and LACP member ports are collecting/distributing.
//   - Verifies OTG ARP and IPv6 NDP resolution.
//   - Verifies DUT IPv6 NDP neighbor cache state on LAG1 subinterface 0 for 2001:db8::2 is resolved
//     (not INCOMPLETE) and has a valid link-layer address, and that any fe80::/10 link-local entry is not INCOMPLETE.
//   - Verifies dual-stack eBGP sessions over LAG1 and Port3 reach ESTABLISHED.
//   - Verifies AFT route installation in DEFAULT and VRF-10 network instances.
//   - Verifies VRF-SELECT-POLICY state and interface binding on the DUT.
func verifyControlPlaneState(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	ate := env.ate
	defNI := deviations.DefaultNetworkInstance(dut)

	// 1. Verify OTG LAG is UP with 2 member ports.
	otgvalidationhelpers.WaitForOTGLAGUP(t, ate, otgvalidationhelpers.LagParams{
		LagName:       ateLag1.Name,
		WantMembersUp: uint64(len(env.aggPorts)),
		Timeout:       controlTimeout,
	})
	otgutils.LogLAGMetrics(t, ate.OTG(), env.top)
	otgutils.LogLACPMetrics(t, ate.OTG(), env.top)

	// 2. Verify DUT LAG interface and all physical ports (port1, port2, port3, port4) operational status is UP,
	// and LACP members are collecting & distributing.
	gnmi.Await(t, dut, gnmi.OC().Interface(env.aggID).OperStatus().State(), controlTimeout, oc.Interface_OperStatus_UP)
	for _, port := range env.aggPorts {
		gnmi.Await(t, dut, gnmi.OC().Interface(port.Name()).OperStatus().State(), controlTimeout, oc.Interface_OperStatus_UP)
		lacpMemberPath := gnmi.OC().Lacp().Interface(env.aggID).Member(port.Name()).State()
		if _, ok := gnmi.Watch(t, dut, lacpMemberPath, controlTimeout, func(val *ygnmi.Value[*oc.Lacp_Interface_Member]) bool {
			member, present := val.Val()
			return present && member != nil && member.GetCollecting() && member.GetDistributing()
		}).Await(t); !ok {
			memberState, _ := gnmi.Lookup(t, dut, lacpMemberPath).Val()
			t.Errorf("LACP member %s on LAG %s did not reach Collecting=true, Distributing=true: got Collecting=%v, Distributing=%v",
				port.Name(), env.aggID, memberState.GetCollecting(), memberState.GetDistributing())
		}
	}
	gnmi.Await(t, dut, gnmi.OC().Interface(dut.Port(t, "port3").Name()).OperStatus().State(), controlTimeout, oc.Interface_OperStatus_UP)
	gnmi.Await(t, dut, gnmi.OC().Interface(dut.Port(t, "port4").Name()).OperStatus().State(), controlTimeout, oc.Interface_OperStatus_UP)

	// 3. Verify OTG ARP (IPv4) and NDP (IPv6) resolution across all configured interfaces.
	otgutils.WaitForARP(t, ate.OTG(), env.top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), env.top, "IPv6")

	// 4. Verify DUT IPv4 ARP and IPv6 NDP neighbor cache state on LAG1 subinterface 0.
	verifyDUTIPv4ARPNeighborState(t, env)
	verifyDUTIPv6NDPNeighborState(t, env)

	// 5. Verify DUT IPv4 and IPv6 eBGP sessions in DEFAULT network instance reach ESTABLISHED and AFI-SAFI active=true.
	verifyBGPSessionsEstablished(t, env)

	// 6. Verify AFT route installation in DEFAULT and VRF-10 network instances.
	verifyRoutesInstalled(t, env)

	// 7. Verify VRF selection policy interface binding on DUT.
	if !deviations.PolicyForwardingOCUnsupported(dut) && !deviations.StatePathsUnsupported(dut) {
		pfStatePath := gnmi.OC().NetworkInstance(defNI).PolicyForwarding()
		interfaceID := pfInterfaceID(dut, env.aggID)
		gnmi.Await(t, dut, pfStatePath.Interface(interfaceID).ApplyVrfSelectionPolicy().State(), controlTimeout, vrfSelectionPolicyName)
	}
}

// verifyDUTIPv4ARPNeighborState verifies that the IPv4 ARP neighbor entry for 192.0.2.2 on the
// DUT's ingress LAG subinterface 0 resolves a valid MAC address in link-layer-address.
func verifyDUTIPv4ARPNeighborState(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	arpMacPath := gnmi.OC().Interface(env.aggID).Subinterface(0).Ipv4().Neighbor(ateLag1.IPv4).LinkLayerAddress().State()
	lastVal, ok := gnmi.Watch(t, dut, arpMacPath, controlTimeout, func(val *ygnmi.Value[string]) bool {
		mac, present := val.Val()
		return present && mac != ""
	}).Await(t)
	if !ok {
		t.Errorf("DUT IPv4 ARP neighbor %s on %s.0 did not resolve link-layer-address within %v (last value: %v)",
			ateLag1.IPv4, env.aggID, controlTimeout, lastVal)
		return
	}
	mac, _ := lastVal.Val()
	t.Logf("DUT IPv4 ARP neighbor %s on %s.0 resolved: link-layer-address=%s", ateLag1.IPv4, env.aggID, mac)
}

// verifyDUTIPv6NDPNeighborState verifies that the IPv6 neighbor entry for 2001:db8::2 (and any
// fe80::/10 link-local neighbor) on the DUT's ingress LAG subinterface 0 is resolved with a valid
// MAC address and is NOT stuck in INCOMPLETE state while VRF-SELECT-POLICY is active.
func verifyDUTIPv6NDPNeighborState(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	nbrPath := gnmi.OC().Interface(env.aggID).Subinterface(0).Ipv6().Neighbor(ateLag1.IPv6).State()

	lastVal, ok := gnmi.Watch(t, dut, nbrPath, controlTimeout, func(val *ygnmi.Value[*oc.Interface_Subinterface_Ipv6_Neighbor]) bool {
		nbr, present := val.Val()
		if !present || nbr == nil {
			return false
		}
		if nbr.GetLinkLayerAddress() == "" {
			return false
		}
		state := nbr.GetNeighborState()
		if state == oc.Neighbor_NeighborState_INCOMPLETE {
			return false
		}
		return state == oc.Neighbor_NeighborState_REACHABLE ||
			state == oc.Neighbor_NeighborState_STALE ||
			(deviations.MissingValueForDefaults(dut) && state == oc.Neighbor_NeighborState_UNSET)
	}).Await(t)
	if !ok {
		t.Fatalf("DUT IPv6 NDP neighbor %s on %s.0 did not resolve within %v (last value: %v)",
			ateLag1.IPv6, env.aggID, controlTimeout, lastVal)
	}
	nbr, _ := lastVal.Val()
	t.Logf("DUT IPv6 NDP neighbor %s on %s.0 resolved: link-layer-address=%s, neighbor-state=%v",
		ateLag1.IPv6, env.aggID, nbr.GetLinkLayerAddress(), nbr.GetNeighborState())

	// Also verify that any link-local (fe80::/10) neighbor entries on LAG1 subinterface 0 are not INCOMPLETE.
	allNeighbors := gnmi.GetAll(t, dut, gnmi.OC().Interface(env.aggID).Subinterface(0).Ipv6().NeighborAny().State())
	for _, n := range allNeighbors {
		ip := n.GetIp()
		if strings.HasPrefix(strings.ToLower(ip), "fe80:") {
			if n.GetNeighborState() == oc.Neighbor_NeighborState_INCOMPLETE {
				t.Errorf("DUT link-local IPv6 neighbor %s on %s.0 is in INCOMPLETE state", ip, env.aggID)
			}
			if n.GetLinkLayerAddress() == "" {
				t.Errorf("DUT link-local IPv6 neighbor %s on %s.0 has empty link-layer-address", ip, env.aggID)
			}
		}
	}
}

// verifyBGPSessionsEstablished verifies that all four dual-stack eBGP sessions (IPv4 and IPv6
// on LAG1 and Port3) are in ESTABLISHED state and their respective AFI-SAFI state is active on the DUT.
func verifyBGPSessionsEstablished(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	defNI := deviations.DefaultNetworkInstance(dut)
	bgpPath := gnmi.OC().NetworkInstance(defNI).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()

	peers := []struct {
		addr    string
		afiSafi oc.E_BgpTypes_AFI_SAFI_TYPE
	}{
		{addr: ateLag1.IPv4, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
		{addr: ateLag1.IPv6, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
		{addr: atePort3.IPv4, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST},
		{addr: atePort3.IPv6, afiSafi: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST},
	}
	for _, peer := range peers {
		nbrPath := bgpPath.Neighbor(peer.addr)
		if _, ok := gnmi.Watch(t, dut, nbrPath.SessionState().State(), controlTimeout, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return present && state == oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t); !ok {
			if nbrState, present := gnmi.Lookup(t, dut, nbrPath.State()).Val(); present {
				fptest.LogQuery(t, fmt.Sprintf("DUT BGP neighbor %s state", peer.addr), nbrPath.State(), nbrState)
			}
			t.Errorf("DUT eBGP neighbor %s did not reach ESTABLISHED within %v", peer.addr, controlTimeout)
			continue
		}
		if _, ok := gnmi.Watch(t, dut, nbrPath.AfiSafi(peer.afiSafi).Active().State(), controlTimeout, func(val *ygnmi.Value[bool]) bool {
			active, present := val.Val()
			return present && active
		}).Await(t); !ok {
			t.Errorf("DUT eBGP neighbor %s AFI-SAFI %v did not become active=true within %v", peer.addr, peer.afiSafi, controlTimeout)
			continue
		}
		t.Logf("DUT eBGP neighbor %s is ESTABLISHED with AFI-SAFI %v active=true", peer.addr, peer.afiSafi)
	}
}

// waitForBGPSessionsDown waits until the DUT reports every dual-stack eBGP session as not
// ESTABLISHED after OTG protocols are stopped, so that the following StartProtocols exercises a
// real session re-establishment (including IPv6 NDP re-resolution) under the active policy.
func waitForBGPSessionsDown(t *testing.T, env *testEnv) {
	t.Helper()
	dut := env.dut
	bgpPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, "BGP").Bgp()
	for _, peer := range []string{ateLag1.IPv4, ateLag1.IPv6, atePort3.IPv4, atePort3.IPv6} {
		if last, ok := gnmi.Watch(t, dut, bgpPath.Neighbor(peer).SessionState().State(), controlTimeout, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
			state, present := val.Val()
			return present && state != oc.Bgp_Neighbor_SessionState_ESTABLISHED
		}).Await(t); !ok {
			t.Fatalf("DUT eBGP neighbor %s stayed ESTABLISHED for %v after OTG protocols were stopped (last value: %v)", peer, controlTimeout, last)
		}
	}
}

// verifyRoutesInstalled verifies that the expected IPv4 and IPv6 eBGP routes in the DEFAULT network
// instance and static routes in VRF-10 are installed in the DUT AFT.
func verifyRoutesInstalled(t *testing.T, env *testEnv) {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(env.dut)
	cfgplugins.VerifyRoutes(t, env.dut, map[string]cfgplugins.RouteInfo{
		ateLagAdvPrefixV4: {VRF: defNI, IPType: cfgplugins.IPv4, DefaultName: defNI},
		ebgpDestPrefixV4:  {VRF: defNI, IPType: cfgplugins.IPv4, DefaultName: defNI},
		vrf10DestPrefixV4: {VRF: vrf10Name, IPType: cfgplugins.IPv4, DefaultName: defNI},
		ateLagAdvPrefixV6: {VRF: defNI, IPType: cfgplugins.IPv6, DefaultName: defNI},
		ebgpDestPrefixV6:  {VRF: defNI, IPType: cfgplugins.IPv6, DefaultName: defNI},
		vrf10DestPrefixV6: {VRF: vrf10Name, IPType: cfgplugins.IPv6, DefaultName: defNI},
	})
}

// configureOTGTrafficFlows implements RT-3.5.2 Step 2:
//   - Flow-1-Default-IPv4: ATE:LAG1 -> ATE:Port3, Src 198.19.0.1, Dst 198.51.100.1, DSCP 20.
//   - Flow-2-Default-IPv6: ATE:LAG1 -> ATE:Port3, Src 2001:db8:20::1, Dst 2001:db8:1::1, DSCP 20.
//   - Flow-3-Steered-IPv4: ATE:LAG1 -> ATE:Port4, Src 198.18.0.1, Dst 203.0.113.1, DSCP 10.
//   - Flow-4-Steered-IPv6: ATE:LAG1 -> ATE:Port4, Src 2001:db8:10::1, Dst 2001:db8:2::1, DSCP 10.
func configureOTGTrafficFlows(t *testing.T, env *testEnv) []string {
	t.Helper()
	top := env.top
	top.Flows().Clear()

	// Flow 1: IPv4 Default VRF (Src 198.19.0.1, DSCP 20 -> forwarded via eBGP route to ATE:Port3).
	flow1 := &otgconfighelpers.Flow{
		FlowName:      flow1IPv4DefaultVRF,
		TxNames:       []string{ateLag1.Name + ".IPv4"},
		RxNames:       []string{atePort3.Name + ".IPv4"},
		FrameSize:     trafficFrameSize,
		PpsRate:       trafficRatePps,
		PacketsToSend: trafficPackets,
		EthFlow:       &otgconfighelpers.EthFlowParams{SrcMAC: ateLag1.MAC},
		IPv4Flow: &otgconfighelpers.IPv4FlowParams{
			IPv4Src: defaultTrafficSrc4,
			IPv4Dst: defaultTrafficDst4,
			DSCP:    dscpDefault,
		},
	}
	flow1.CreateFlow(top)
	flow1.AddEthHeader()
	flow1.AddIPv4Header()

	// Flow 2: IPv6 Default VRF (Src 2001:db8:20::1, DSCP 20 -> forwarded via eBGP route to ATE:Port3).
	flow2 := &otgconfighelpers.Flow{
		FlowName:      flow2IPv6DefaultVRF,
		TxNames:       []string{ateLag1.Name + ".IPv6"},
		RxNames:       []string{atePort3.Name + ".IPv6"},
		FrameSize:     trafficFrameSize,
		PpsRate:       trafficRatePps,
		PacketsToSend: trafficPackets,
		EthFlow:       &otgconfighelpers.EthFlowParams{SrcMAC: ateLag1.MAC},
		IPv6Flow: &otgconfighelpers.IPv6FlowParams{
			IPv6Src:      defaultTrafficSrc6,
			IPv6Dst:      defaultTrafficDst6,
			TrafficClass: dscpDefault << 2,
		},
	}
	flow2.CreateFlow(top)
	flow2.AddEthHeader()
	flow2.AddIPv6Header()

	// Flow 3: IPv4 VRF-10 Steered (matching Rule 10: DSCP 10 -> VRF-10 -> ATE:Port4).
	flow3 := &otgconfighelpers.Flow{
		FlowName:      flow3IPv4VRF10,
		TxNames:       []string{ateLag1.Name + ".IPv4"},
		RxNames:       []string{atePort4.Name + ".IPv4"},
		FrameSize:     trafficFrameSize,
		PpsRate:       trafficRatePps,
		PacketsToSend: trafficPackets,
		EthFlow:       &otgconfighelpers.EthFlowParams{SrcMAC: ateLag1.MAC},
		IPv4Flow: &otgconfighelpers.IPv4FlowParams{
			IPv4Src: steeredTrafficSrc4,
			IPv4Dst: vrf10TrafficDst4,
			DSCP:    dscpVRF10,
		},
	}
	flow3.CreateFlow(top)
	flow3.AddEthHeader()
	flow3.AddIPv4Header()

	// Flow 4: IPv6 VRF-10 Steered (matching Rule 20: DSCP 10 -> VRF-10 -> ATE:Port4).
	flow4 := &otgconfighelpers.Flow{
		FlowName:      flow4IPv6VRF10,
		TxNames:       []string{ateLag1.Name + ".IPv6"},
		RxNames:       []string{atePort4.Name + ".IPv6"},
		FrameSize:     trafficFrameSize,
		PpsRate:       trafficRatePps,
		PacketsToSend: trafficPackets,
		EthFlow:       &otgconfighelpers.EthFlowParams{SrcMAC: ateLag1.MAC},
		IPv6Flow: &otgconfighelpers.IPv6FlowParams{
			IPv6Src:      steeredTrafficSrc6,
			IPv6Dst:      vrf10TrafficDst6,
			TrafficClass: dscpVRF10 << 2,
		},
	}
	flow4.CreateFlow(top)
	flow4.AddEthHeader()
	flow4.AddIPv6Header()

	return []string{
		flow1IPv4DefaultVRF,
		flow2IPv6DefaultVRF,
		flow3IPv4VRF10,
		flow4IPv6VRF10,
	}
}

// runAndVerifyTraffic implements RT-3.5.2 Step 2 & Step 3:
//   - Verifies ARP/NDP and eBGP readiness prior to traffic injection.
//   - Sends a warm-up burst, then the measured burst, waiting on each flow's OTG state until it has
//     stopped transmitting and sent all trafficPackets (no time.Sleep). The measured-burst baselines
//     are captured only after the DUT LAG1, Port3/Port4 and rule counters include the warm-up burst
//     (less warmupLossMarginPkts).
//   - Verifies every flow transmitted and received exactly trafficPackets (0% loss).
//   - Verifies VRF-SELECT-POLICY Rule 10 and Rule 20 matched-pkts and matched-octets counters
//     increment, unless PolicyRuleCountersOCUnsupported.
//   - Verifies DUT LAG1 in-pkts and Port3/Port4 out-pkts increments, with an upper bound on Port3
//     and Port4 so that steered traffic does not leak to Port3 and default traffic does not leak to Port4.
//   - Re-verifies that dual-stack eBGP sessions remain ESTABLISHED and IPv6 NDP remains resolved.
func runAndVerifyTraffic(t *testing.T, env *testEnv, flowNames []string) {
	t.Helper()
	if len(flowNames) == 0 {
		t.Fatalf("No traffic flows configured: RT-3.5.1 did not complete")
	}
	dut := env.dut
	otg := env.ate.OTG()
	// Flow 1 and Flow 2 are forwarded via DEFAULT to Port3; Flow 3 and Flow 4 are steered by Rule 10
	// and Rule 20 to VRF-10 and Port4.
	const defaultFlows, steeredFlows = 2, 2
	steeredRules := []uint32{rule10SeqID, rule20SeqID}
	p3Name := dut.Port(t, "port3").Name()
	p4Name := dut.Port(t, "port4").Name()
	p3Path := gnmi.OC().Interface(p3Name).Counters().OutPkts().State()
	p4Path := gnmi.OC().Interface(p4Name).Counters().OutPkts().State()
	policyPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).PolicyForwarding().Policy(vrfSelectionPolicyName)
	verifyRuleCounters := !deviations.PolicyRuleCountersOCUnsupported(dut) && !deviations.PolicyForwardingOCUnsupported(dut)
	if !verifyRuleCounters {
		t.Logf("Skipping %s rule matched-pkts/matched-octets verification on %s (PolicyRuleCountersOCUnsupported)", vrfSelectionPolicyName, dut.Vendor())
	}

	// DUT counters that each burst increments by a known number of packets.
	burstCounters := []burstCounter{
		{desc: "DUT interface " + p3Name + " out-pkts", query: p3Path, pkts: defaultFlows * trafficPackets},
		{desc: "DUT interface " + p4Name + " out-pkts", query: p4Path, pkts: steeredFlows * trafficPackets},
	}
	if verifyRuleCounters {
		for _, seqID := range steeredRules {
			burstCounters = append(burstCounters, burstCounter{
				desc:  fmt.Sprintf("Policy %s rule %d matched-pkts", vrfSelectionPolicyName, seqID),
				query: policyPath.Rule(seqID).MatchedPkts().State(),
				pkts:  trafficPackets,
			})
		}
	}

	otgutils.WaitForARP(t, otg, env.top, "IPv4")
	otgutils.WaitForARP(t, otg, env.top, "IPv6")
	verifyBGPSessionsEstablished(t, env)

	// Warm up hardware FIBs and egress ARP/NDP with one full burst; its results are not verified.
	preWarmup := readBurstCounters(t, dut, burstCounters)
	lagPreWarmup := readLAGInPkts(t, env)
	t.Log("Warming up hardware FIBs and egress ARP/NDP with an initial fixed-packet burst")
	sendTrafficToCompletion(t, env, flowNames)
	otgutils.WaitForARP(t, otg, env.top, "IPv4")
	otgutils.WaitForARP(t, otg, env.top, "IPv6")
	// Some platforms refresh counters periodically. Wait until the DUT counters include the warm-up
	// burst (less a small loss margin), so that the baselines below are not stale.
	for i, c := range burstCounters {
		waitForCounter(t, dut, c.desc, c.query, preWarmup[i]+c.pkts-warmupLossMarginPkts)
	}
	waitForLAGInPkts(t, env, lagPreWarmup+uint64(len(flowNames))*trafficPackets-warmupLossMarginPkts)

	// Capture the measured-burst baselines. Absent counters are treated as 0.
	type ruleCounters struct{ pkts, octets uint64 }
	ruleBefore := map[uint32]ruleCounters{}
	if verifyRuleCounters {
		for _, seqID := range steeredRules {
			pkts, _ := gnmi.Lookup(t, dut, policyPath.Rule(seqID).MatchedPkts().State()).Val()
			octets, _ := gnmi.Lookup(t, dut, policyPath.Rule(seqID).MatchedOctets().State()).Val()
			ruleBefore[seqID] = ruleCounters{pkts: pkts, octets: octets}
		}
	}
	lagInPktsBefore := readLAGInPkts(t, env)
	p3OutPktsBefore, _ := gnmi.Lookup(t, dut, p3Path).Val()
	p4OutPktsBefore, _ := gnmi.Lookup(t, dut, p4Path).Val()

	// Send the measured burst and verify every flow transmitted and received all trafficPackets.
	sendTrafficToCompletion(t, env, flowNames)
	otgutils.LogFlowMetrics(t, otg, env.top)
	otgutils.LogPortMetrics(t, otg, env.top)
	for _, flowName := range flowNames {
		verifyFlowReceivedAll(t, env, flowName)
	}

	// Verify VRF selection policy rule matched-pkts and matched-octets counters incremented.
	if verifyRuleCounters {
		wantMinOctets := uint64(trafficPackets) * (trafficFrameSize - 18)
		for _, seqID := range steeredRules {
			before := ruleBefore[seqID]
			if _, ok := gnmi.Watch(t, dut, policyPath.Rule(seqID).MatchedPkts().State(), trafficTimeout, func(val *ygnmi.Value[uint64]) bool {
				pkts, present := val.Val()
				return present && pkts >= before.pkts+trafficPackets
			}).Await(t); !ok {
				got, _ := gnmi.Lookup(t, dut, policyPath.Rule(seqID).MatchedPkts().State()).Val()
				t.Errorf("Policy %s rule %d matched-pkts did not increment as expected: got %d, want >= %d", vrfSelectionPolicyName, seqID, got, before.pkts+trafficPackets)
			}
			if _, ok := gnmi.Watch(t, dut, policyPath.Rule(seqID).MatchedOctets().State(), trafficTimeout, func(val *ygnmi.Value[uint64]) bool {
				octets, present := val.Val()
				return present && octets >= before.octets+wantMinOctets
			}).Await(t); !ok {
				got, _ := gnmi.Lookup(t, dut, policyPath.Rule(seqID).MatchedOctets().State()).Val()
				t.Errorf("Policy %s rule %d matched-octets did not increment as expected: got %d, want >= %d", vrfSelectionPolicyName, seqID, got, before.octets+wantMinOctets)
			}
		}
	}

	// Verify DUT LAG1 in-pkts. The batch watch evaluates the aggregate and member counters from a
	// single subscription, so the predicate makes no RPCs.
	wantLagInPkts := lagInPktsBefore + uint64(len(flowNames))*trafficPackets
	if _, ok := gnmi.Watch(t, dut, lagCountersBatch(env).State(), trafficTimeout, func(val *ygnmi.Value[*oc.Root]) bool {
		root, present := val.Val()
		return present && lagInPkts(env, root) >= wantLagInPkts
	}).Await(t); !ok {
		t.Errorf("DUT LAG %s in-pkts did not increment as expected: got %d, want >= %d", env.aggID, readLAGInPkts(t, env), wantLagInPkts)
	}

	// Verify Port3 carries exactly the DEFAULT-VRF flows and Port4 exactly the steered flows. The
	// upper bound (plus control-plane slack) catches steered flows leaking to Port3 and vice versa.
	for _, pc := range []struct {
		name        string
		query       ygnmi.SingletonQuery[uint64]
		before, pkt uint64
	}{
		{name: p3Name, query: p3Path, before: p3OutPktsBefore, pkt: defaultFlows * trafficPackets},
		{name: p4Name, query: p4Path, before: p4OutPktsBefore, pkt: steeredFlows * trafficPackets},
	} {
		minWant := pc.before + pc.pkt
		if _, ok := gnmi.Watch(t, dut, pc.query, trafficTimeout, func(val *ygnmi.Value[uint64]) bool {
			pkts, present := val.Val()
			return present && pkts >= minWant
		}).Await(t); !ok {
			got, _ := gnmi.Lookup(t, dut, pc.query).Val()
			t.Errorf("DUT interface %s out-pkts did not increment as expected: got %d, want >= %d", pc.name, got, minWant)
			continue
		}
		got, _ := gnmi.Lookup(t, dut, pc.query).Val()
		if maxWant := minWant + controlPlaneSlackPkts; got > maxWant {
			t.Errorf("DUT interface %s out-pkts increased by %d, want <= %d (%d test packets + %d control-plane slack): traffic leaked to the wrong egress port",
				pc.name, got-pc.before, maxWant-pc.before, pc.pkt, controlPlaneSlackPkts)
		}
	}

	// Verify eBGP sessions remain ESTABLISHED and IPv6 NDP neighbor cache remains resolved after traffic.
	verifyBGPSessionsEstablished(t, env)
	verifyDUTIPv6NDPNeighborState(t, env)
}

// burstCounter is a DUT counter that each traffic burst increments by pkts packets.
type burstCounter struct {
	desc  string
	query ygnmi.SingletonQuery[uint64]
	pkts  uint64
}

// readBurstCounters returns the current value of each counter. Absent counters read as 0.
func readBurstCounters(t *testing.T, dut *ondatra.DUTDevice, counters []burstCounter) []uint64 {
	t.Helper()
	vals := make([]uint64, len(counters))
	for i, c := range counters {
		vals[i], _ = gnmi.Lookup(t, dut, c.query).Val()
	}
	return vals
}

// waitForCounter waits until the DUT counter at query reaches want. On timeout it only logs, because
// the post-traffic checks report any real counter mismatch.
func waitForCounter(t *testing.T, dut *ondatra.DUTDevice, desc string, query ygnmi.SingletonQuery[uint64], want uint64) {
	t.Helper()
	if _, ok := gnmi.Watch(t, dut, query, trafficTimeout, func(val *ygnmi.Value[uint64]) bool {
		v, present := val.Val()
		return present && v >= want
	}).Await(t); !ok {
		got, _ := gnmi.Lookup(t, dut, query).Val()
		t.Logf("%s is %d after the warm-up burst, want >= %d; its baseline may be stale", desc, got, want)
	}
}

// readLAGInPkts returns the current LAG1 in-pkts (see lagInPkts). Absent counters read as 0.
func readLAGInPkts(t *testing.T, env *testEnv) uint64 {
	t.Helper()
	root, _ := gnmi.Lookup(t, env.dut, lagCountersBatch(env).State()).Val()
	return lagInPkts(env, root)
}

// waitForLAGInPkts waits until the LAG1 in-pkts reach want. On timeout it only logs, because the
// post-traffic check reports any real counter mismatch.
func waitForLAGInPkts(t *testing.T, env *testEnv, want uint64) {
	t.Helper()
	if _, ok := gnmi.Watch(t, env.dut, lagCountersBatch(env).State(), trafficTimeout, func(val *ygnmi.Value[*oc.Root]) bool {
		root, present := val.Val()
		return present && lagInPkts(env, root) >= want
	}).Await(t); !ok {
		t.Logf("DUT LAG %s in-pkts is %d after the warm-up burst, want >= %d; its baseline may be stale", env.aggID, readLAGInPkts(t, env), want)
	}
}

// sendTrafficToCompletion starts all OTG flows and waits until every flow in flowNames has finished
// transmitting trafficPackets. It first waits for each flow's tx counter to drop below
// trafficPackets (the ATE resets flow counters when traffic starts), so the completion check
// cannot match the final state of a previous burst.
func sendTrafficToCompletion(t *testing.T, env *testEnv, flowNames []string) {
	t.Helper()
	otg := env.ate.OTG()
	otg.StartTraffic(t)
	defer otg.StopTraffic(t)
	for _, flowName := range flowNames {
		txPath := gnmi.OTG().Flow(flowName).Counters().OutPkts().State()
		if _, ok := gnmi.Watch(t, otg, txPath, trafficTimeout, func(val *ygnmi.Value[uint64]) bool {
			pkts, present := val.Val()
			return present && pkts < trafficPackets
		}).Await(t); !ok {
			pkts, _ := gnmi.Lookup(t, otg, txPath).Val()
			t.Fatalf("Flow %s tx counter did not reset after StartTraffic within %v (last tx=%d)", flowName, trafficTimeout, pkts)
		}
	}
	for _, flowName := range flowNames {
		flowPath := gnmi.OTG().Flow(flowName).State()
		if _, ok := gnmi.Watch(t, otg, flowPath, trafficTimeout, func(val *ygnmi.Value[*otgtelemetry.Flow]) bool {
			flow, present := val.Val()
			return present && !flow.GetTransmit() && flow.GetCounters().GetOutPkts() >= trafficPackets
		}).Await(t); !ok {
			flow, _ := gnmi.Lookup(t, otg, flowPath).Val()
			t.Errorf("Flow %s did not finish transmitting %d packets within %v (transmit=%v, tx=%d)",
				flowName, trafficPackets, trafficTimeout, flow.GetTransmit(), flow.GetCounters().GetOutPkts())
		}
	}
}

// verifyFlowReceivedAll waits for flowName's OTG counters to settle and verifies that exactly
// trafficPackets were transmitted and received.
func verifyFlowReceivedAll(t *testing.T, env *testEnv, flowName string) {
	t.Helper()
	countersPath := gnmi.OTG().Flow(flowName).Counters().State()
	gnmi.Watch(t, env.ate.OTG(), countersPath, trafficTimeout, func(val *ygnmi.Value[*otgtelemetry.Flow_Counters]) bool {
		c, present := val.Val()
		return present && c.GetOutPkts() == trafficPackets && c.GetInPkts() == trafficPackets
	}).Await(t)
	c, _ := gnmi.Lookup(t, env.ate.OTG(), countersPath).Val()
	if c.GetOutPkts() != trafficPackets || c.GetInPkts() != trafficPackets {
		t.Errorf("RT-3.5.2 flow %s: got tx=%d rx=%d, want tx=rx=%d (0%% loss)", flowName, c.GetOutPkts(), c.GetInPkts(), trafficPackets)
		return
	}
	t.Logf("RT-3.5.2 flow %s: tx=%d rx=%d (0%% loss)", flowName, c.GetOutPkts(), c.GetInPkts())
}

// lagCountersBatch returns a batch of the LAG1 aggregate and member port in-pkts counter paths.
func lagCountersBatch(env *testEnv) *ocpath.Batch {
	b := gnmi.OCBatch()
	b.AddPaths(gnmi.OC().Interface(env.aggID).Counters().InPkts())
	for _, p := range env.aggPorts {
		b.AddPaths(gnmi.OC().Interface(p.Name()).Counters().InPkts())
	}
	return b
}

// lagInPkts returns the larger of the LAG1 aggregate in-pkts counter and the sum of its member
// ports' in-pkts counters from a lagCountersBatch snapshot.
func lagInPkts(env *testEnv, root *oc.Root) uint64 {
	aggPkts := root.GetInterface(env.aggID).GetCounters().GetInPkts()
	var memberSum uint64
	for _, p := range env.aggPorts {
		memberSum += root.GetInterface(p.Name()).GetCounters().GetInPkts()
	}
	return max(aggPkts, memberSum)
}
