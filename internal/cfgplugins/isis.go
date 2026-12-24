// Package cfgplugins provides configuration plugins for network protocols, including IS-IS related configuration helpers.
package cfgplugins

import (
	"fmt"
	"strings"
	"testing"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

// ISISConfigBasic holds all parameters needed for configuring ISIS on the DUT.
type ISISConfigBasic struct {
	InstanceName string
	AreaAddress  string
	SystemID     string
	AggID        string
	Ports        []*ondatra.Port
	LoopbackIntf string
}

// ISISGlobalParams is the data structure for the DUT data.
type ISISGlobalParams struct {
	DUTArea             string
	DUTSysID            string
	NetworkInstanceName string
	ISISInterfaceNames  []string
	NetworkInstanceType *oc.E_NetworkInstanceTypes_NETWORK_INSTANCE_TYPE
	ISISAuthKey         string
}

// ISISMetricParams holds the parameters needed to configure IS-IS with an explicit
// per-interface metric and max-ECMP-paths, plus a passive loopback interface.
type ISISMetricParams struct {
	InstanceName string
	AreaAddress  string
	SystemID     string
	MaxEcmpPaths uint8
	BaseMetric   uint32
	Interfaces   []string
	LoopbackIntf string
	LspOverload  bool
}

// NewISISWithMetric configures IS-IS on the DUT with wide metrics, max-ECMP-paths, and an
// explicit per-interface metric on each of params.Interfaces
func NewISISWithMetric(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, params ISISMetricParams) *gnmi.SetBatch {
	t.Helper()
	if batch == nil {
		batch = &gnmi.SetBatch{}
	}
	netInstance := (&oc.Root{}).GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	prot := netInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, params.InstanceName)
	prot.Enabled = ygot.Bool(true)
	isis := prot.GetOrCreateIsis()

	globalISIS := isis.GetOrCreateGlobal()
	if !deviations.IsisMplsUnsupported(dut) {
		// Explicit Disable the default igp-ldp-sync enabled global leaf
		globalISIS.GetOrCreateMpls().GetOrCreateIgpLdpSync().Enabled = ygot.Bool(false)
	}
	if deviations.ISISInstanceEnabledRequired(dut) {
		globalISIS.Instance = ygot.String(params.InstanceName)
	}
	globalISIS.LevelCapability = oc.Isis_LevelType_LEVEL_2
	globalISIS.Net = []string{fmt.Sprintf("%v.%v.00", params.AreaAddress, params.SystemID)}
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)

	if deviations.GlobalMaxEcmpPathsUnsupported(dut) {
		globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMaxEcmpPaths(params.MaxEcmpPaths)
		globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMaxEcmpPaths(params.MaxEcmpPaths)
	} else {
		globalISIS.SetMaxEcmpPaths(params.MaxEcmpPaths)
	}

	globalISIS.GetOrCreateLspBit().GetOrCreateOverloadBit().SetBit = ygot.Bool(params.LspOverload)

	isisLevel2 := isis.GetOrCreateLevel(2)
	isisLevel2.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC
	if deviations.ISISLevelEnabled(dut) {
		isisLevel2.Enabled = ygot.Bool(true)
	}

	for _, intfName := range params.Interfaces {
		intf := InterfaceRefID(dut, intfName)
		isisIntf := isis.GetOrCreateInterface(intf)
		if !deviations.IsisMplsUnsupported(dut) {
			// Explicit Disable the default igp-ldp-sync enabled interface level leaf
			isisIntf.GetOrCreateMpls().GetOrCreateIgpLdpSync().Enabled = ygot.Bool(false)
		}
		isisIntf.GetOrCreateInterfaceRef().Interface = ygot.String(intfName)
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
		isisIntfLevelAfiv4.Metric = ygot.Uint32(params.BaseMetric)
		isisIntfLevelAfiv4.Enabled = ygot.Bool(true)
		isisIntfLevelAfiv6 := isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
		isisIntfLevelAfiv6.Metric = ygot.Uint32(params.BaseMetric)
		isisIntfLevelAfiv6.Enabled = ygot.Bool(true)
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			isisIntfLevelAfiv4.Enabled = nil
			isisIntfLevelAfiv6.Enabled = nil
		}
	}

	if params.LoopbackIntf != "" {
		lbIntfName := InterfaceRefID(dut, params.LoopbackIntf)
		lbIsisIntf := isis.GetOrCreateInterface(lbIntfName)
		lbIsisIntf.GetOrCreateInterfaceRef().Interface = ygot.String(params.LoopbackIntf)
		lbIsisIntf.GetOrCreateInterfaceRef().Subinterface = ygot.Uint32(0)
		if deviations.InterfaceRefConfigUnsupported(dut) {
			lbIsisIntf.InterfaceRef = nil
		}
		lbIsisIntf.Enabled = ygot.Bool(true)
		lbIsisIntf.Passive = ygot.Bool(true)
		if !deviations.IsisMplsUnsupported(dut) {
			lbIsisIntf.GetOrCreateMpls().GetOrCreateIgpLdpSync().Enabled = ygot.Bool(false)
		}
		if !deviations.ISISInterfaceAfiUnsupported(dut) {
			lbIsisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
			lbIsisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		}
		lbIsisIntfLevel := lbIsisIntf.GetOrCreateLevel(2)
		lbIsisIntfLevel.Enabled = ygot.Bool(true)
		if !deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			lbIsisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
			lbIsisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		}
	}

	gnmi.BatchUpdate(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, params.InstanceName).Config(), prot)
	return batch
}

// ISISInterfaceMetricParams holds the parameters needed to change an existing IS-IS interface's
// IPv4/IPv6 metric.
type ISISInterfaceMetricParams struct {
	InstanceName string
	Interface    string
	Metric       uint32
}

// ChangeISISMetric batches an update to the Level 2 IPv4/IPv6 IS-IS metric of params.Interface
func ChangeISISMetric(t *testing.T, dut *ondatra.DUTDevice, batch *gnmi.SetBatch, params ISISInterfaceMetricParams) *gnmi.SetBatch {
	t.Helper()
	if batch == nil {
		batch = &gnmi.SetBatch{}
	}
	t.Logf("Changing metric to %v on interface %v", params.Metric, params.Interface)
	intf := InterfaceRefID(dut, params.Interface)
	isis := &oc.NetworkInstance_Protocol_Isis{}
	isisIntfLevel := isis.GetOrCreateInterface(intf).GetOrCreateLevel(2)
	isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Metric = ygot.Uint32(params.Metric)
	isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Metric = ygot.Uint32(params.Metric)
	if deviations.ISISRequireSameL1MetricWithL2Metric(dut) {
		l1 := isis.GetOrCreateInterface(intf).GetOrCreateLevel(1)
		l1.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Metric = ygot.Uint32(params.Metric)
		l1.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Metric = ygot.Uint32(params.Metric)
	}
	gnmi.BatchUpdate(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, params.InstanceName).Isis().Interface(intf).Config(), isis.GetInterface(intf))
	return batch
}

// NewISIS configures the DUT with ISIS protocol.
func NewISIS(t *testing.T, dut *ondatra.DUTDevice, ISISData *ISISGlobalParams, b *gnmi.SetBatch) *oc.Root {
	t.Helper()
	rootPath := &oc.Root{}
	// Create network instance "Default"
	networkInstance, err := rootPath.NewNetworkInstance(ISISData.NetworkInstanceName)
	if err != nil {
		t.Errorf("Error creating NewNetworkInstance for %s", ISISData.NetworkInstanceName)
	}
	if ISISData.NetworkInstanceType != nil {
		networkInstance.Type = *ISISData.NetworkInstanceType
	} else {
		networkInstance.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE
	}

	protocol := networkInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, ISISData.NetworkInstanceName)
	protocol.Enabled = ygot.Bool(true)
	isis := protocol.GetOrCreateIsis()

	if deviations.ISISInstanceEnabledRequired(dut) {
		isis.GetOrCreateGlobal().SetInstance(ISISData.NetworkInstanceName)
	}
	// Set global configuration parameters
	isis.GetOrCreateGlobal().Net = []string{fmt.Sprintf("%v.%v.00", ISISData.DUTArea, ISISData.DUTSysID)}
	isis.GetGlobal().SetLevelCapability(oc.Isis_LevelType_LEVEL_2)
	isis.GetGlobal().SetHelloPadding(oc.Isis_HelloPaddingType_DISABLE)
	isis.GetGlobal().GetOrCreateTimers().SetLspRefreshInterval(65218)
	isis.GetGlobal().GetOrCreateTimers().SetLspLifetimeInterval(65535)
	isis.GetGlobal().GetOrCreateTimers().GetOrCreateSpf().SetSpfFirstInterval(200)
	isis.GetGlobal().GetOrCreateTimers().GetOrCreateSpf().SetSpfHoldInterval(2000)
	if deviations.ISISLevelEnabled(dut) {
		isis.GetOrCreateLevel(2).SetEnabled(true)
	}
	isis.GetOrCreateLevel(2).SetMetricStyle(oc.Isis_MetricStyle_WIDE_METRIC)
	if !deviations.IsisMplsUnsupported(dut) {
		isis.GetGlobal().GetOrCreateMpls().GetOrCreateIgpLdpSync().SetEnabled(false)
	}

	// Configure Level 2 LSP database authentication if ISISAuthKey is provided.
	// This secures IS-IS LSP exchanges between the DUT and peers using MD5 authentication.
	if ISISData.ISISAuthKey != "" {
		lvl2Auth := isis.GetOrCreateLevel(2).GetOrCreateAuthentication()
		lvl2Auth.Enabled = ygot.Bool(true)
		lvl2Auth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
		lvl2Auth.AuthMode = oc.IsisTypes_AUTH_MODE_MD5
		lvl2Auth.AuthPassword = ygot.String(ISISData.ISISAuthKey)
		// For Nokia SR Linux (and platforms requiring explicit level auth containers), explicit flags
		// (DisableCsnp, DisableLsp, DisablePsnp = false) must be set to ensure complete LSP authentication.
		if deviations.ISISExplicitLevelAuthenticationConfig(dut) {
			lvl2Auth.DisableCsnp = ygot.Bool(false)
			lvl2Auth.DisableLsp = ygot.Bool(false)
			lvl2Auth.DisablePsnp = ygot.Bool(false)
		}
	}

	// Set IPV4 configuration parameters
	isisV4Afi := isis.GetGlobal().GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST)
	isisV4Afi.SetEnabled(true)

	// Set IPV6 configuration parameters
	isisV6Afi := isis.GetGlobal().GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	isisV6Afi.Enabled = ygot.Bool(true)

	for _, in := range ISISData.ISISInterfaceNames {
		if (deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut)) && !strings.Contains(in, ".") {
			in += ".0"
		}
		fmt.Println("Adding ISIS interface: ", in)
		isisInterface := isis.GetOrCreateInterface(in)
		isisInterface.SetEnabled(true)
		isisInterface.SetCircuitType(oc.Isis_CircuitType_POINT_TO_POINT)
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			isisInterface.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
			isisInterface.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		}
		isisInterface.GetOrCreateLevel(2).SetEnabled(true)
		isisInterface.GetOrCreateLevel(1).SetEnabled(false)
		isisInterface.GetOrCreateLevel(2).GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMetric(10)
		isisInterface.GetOrCreateLevel(2).GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).SetMetric(10)
		isisInterface.GetOrCreateLevel(2).GetOrCreateTimers().SetHelloMultiplier(6)
		isisInterface.GetOrCreateTimers().SetLspPacingInterval(50)
		if !deviations.IsisMplsUnsupported(dut) {
			isisInterface.GetOrCreateMpls().GetOrCreateIgpLdpSync().SetEnabled(false)
		}
		// Loopback interfaces are configured as passive and excluded from Hello authentication.
		if strings.HasPrefix(strings.ToLower(in), "lo") {
			isisInterface.SetPassive(true)
		} else if ISISData.ISISAuthKey != "" {
			// Configure interface-level MD5 authentication for IS-IS Hello packets on active links.
			if deviations.ISISInterfaceAuthenticationContainerUnsupported(dut) {
				lvl2IntfAuth := isisInterface.GetOrCreateLevel(2).GetOrCreateHelloAuthentication()
				lvl2IntfAuth.Enabled = ygot.Bool(true)
				lvl2IntfAuth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
				lvl2IntfAuth.AuthMode = oc.IsisTypes_AUTH_MODE_MD5
				lvl2IntfAuth.AuthPassword = ygot.String(ISISData.ISISAuthKey)
			} else {
				intfAuth := isisInterface.GetOrCreateAuthentication()
				intfAuth.Enabled = ygot.Bool(true)
				intfAuth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
				intfAuth.AuthMode = oc.IsisTypes_AUTH_MODE_MD5
				intfAuth.AuthPassword = ygot.String(ISISData.ISISAuthKey)
			}
		}
	}

	gnmi.BatchUpdate(b, gnmi.OC().NetworkInstance(ISISData.NetworkInstanceName).Config(), rootPath.GetNetworkInstance(ISISData.NetworkInstanceName))
	handleSingleTopologyDeviation(t, dut, b)
	return rootPath
}

// NewISISBasic configures ISIS on the DUT using OpenConfig. It enables ISIS globally, sets AFs, and applies interface-level config.
func NewISISBasic(t *testing.T, batch *gnmi.SetBatch, dut *ondatra.DUTDevice, cfg ISISConfigBasic) *oc.NetworkInstance_Protocol {
	t.Helper()

	d := &oc.Root{}
	netInstance := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))

	// Set Protocol Config
	protocol := netInstance.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, cfg.InstanceName)
	protocol.SetEnabled(true)

	isis := protocol.GetOrCreateIsis()
	globalISIS := isis.GetOrCreateGlobal()

	if deviations.ISISInstanceEnabledRequired(dut) {
		// must match the protocol 'name'
		globalISIS.SetInstance(cfg.InstanceName)
	}
	globalISIS.Net = []string{
		fmt.Sprintf("%v.%v.00", cfg.AreaAddress, cfg.SystemID),
	}
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).SetEnabled(true)
	globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).SetEnabled(true)
	globalISIS.LevelCapability = oc.Isis_LevelType_LEVEL_2

	if cfg.AggID != "" {
		// Enable ISIS on specified interfaces
		names := []string{cfg.AggID}
		for _, p := range cfg.Ports {
			names = append(names, p.Name())
		}

		t.Logf("Enable ISIS on interfaces: %v, plus %s", names, cfg.AggID)
		for _, intf := range names {
			isisIf := isis.GetOrCreateInterface(intf)
			isisIf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
			isisIf.SetEnabled(true)
		}
	}

	if cfg.LoopbackIntf != "" {
		// Loopback passive
		isisLo := isis.GetOrCreateInterface(cfg.LoopbackIntf)
		isisLo.SetEnabled(true)
		isisLo.SetPassive(true)
	}

	for _, port := range cfg.Ports {
		isisIf := isis.GetOrCreateInterface(port.Name())
		isisIf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
		isisIf.SetEnabled(true)
	}

	// === Add protocol subtree into the batch ===
	gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, cfg.InstanceName).Config(), protocol)

	return protocol
}

// handleSingleTopologyDeviation handles the single topology deviation for ISIS by
// setting the v6 multi-topology to have the same AFISAFI as v4.
func handleSingleTopologyDeviation(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch) {
	t.Helper()
	if !deviations.ISISSingleTopologyRequired(dut) {
		return
	}
	switch dut.Vendor() {
	case ondatra.CISCO:
		root := &oc.Root{}
		protocol := root.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut)).
			GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, deviations.DefaultNetworkInstance(dut))
		v6MultiTopology := protocol.GetOrCreateIsis().GetOrCreateGlobal().
			GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).
			GetOrCreateMultiTopology()
		v6MultiTopology.SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
		v6MultiTopology.SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
		gnmi.BatchUpdate(sb, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, deviations.DefaultNetworkInstance(dut)).Config(), protocol)
	default:
		t.Fatalf("Single ISIS topology deviation not supported for vendor: %s", dut.Vendor())
	}
}

// GenerateDynamicRouteWithISIS configures the DUT to generate dynamic routes using ISIS as the trigger protocol.
func GenerateDynamicRouteWithISIS(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch, localAggregateName string, generateRoute string, generateIPv6Route string) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		var cliConfig strings.Builder

		cliConfig.WriteString(`
    configure terminal
    router general
    control-functions

    { "cmd": "code unit ipv4_generate_default_conditionally", "input": "function ipv4_generate_route_conditionally()\n{\nif source_protocol is ISIS and prefix match prefix_list_v4 TRIGGER_ROUTE {\nreturn true;\n}\n}\nEOF"}
    { "cmd": "code unit ipv6_generate_route_conditionally", "input": "function ipv6_generate_route_conditionally()\n{\nif source_protocol is ISIS and prefix match prefix_list_v6 TRIGGER_ROUTE_IPV6 {\nreturn true;\n}\n}\nEOF"}
    compile
    commit
    dynamic prefix-list ipv4_generate_route
    match vrf default source-protocol any rcf ipv4_generate_route_conditionally()
    prefix-list ipv4 GENERATED_ROUTE
    !
    dynamic prefix-list ipv6_generate_route
    match vrf default source-protocol any rcf ipv6_generate_route_conditionally()
    prefix-list ipv6 GENERATED_ROUTE_IPV6
    !
    router general
    vrf default
      routes dynamic prefix-list ipv4_generate_route install drop
      routes dynamic prefix-list ipv6_generate_route install drop
    !
    router isis DEFAULT
    redistribute dynamic
    !
    router bgp 1
    redistribute dynamic
    !`)
		helpers.GnmiCLIConfig(t, dut, cliConfig.String())
	default:
		dc := gnmi.OC()
		root := &oc.Root{}

		dni := deviations.DefaultNetworkInstance(dut)
		ni := root.GetOrCreateNetworkInstance(dni)

		aggProto := ni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_LOCAL_AGGREGATE, localAggregateName)
		aggProto.SetIdentifier(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_LOCAL_AGGREGATE)
		aggProto.SetName(localAggregateName)

		aggProto.GetOrCreateAggregate(generateRoute).SetPrefix(generateRoute)
		aggProto.GetOrCreateAggregate(generateIPv6Route).SetPrefix(generateIPv6Route)
		aggProto.SetEnabled(true)

		gnmi.BatchReplace(sb, dc.NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_LOCAL_AGGREGATE, localAggregateName).Config(), aggProto)
		sb.Set(t, dut)
	}
}
