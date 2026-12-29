package breakout_config_test

import (
	"context"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ygot/ygot"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
)

const (
	maxPingRetries = 3 // Set the number of retry attempts
)

var (
	breakOutCompName  string
	fullInterfaceName string
	foundComp         bool
	dutPort1          = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "203.0.113.1",
		IPv6:    "2001:db8::1",
		IPv4Len: 24,
		IPv6Len: 64,
	}

	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "203.0.113.2",
		IPv6:    "2001:db8::2",
		IPv4Len: 24,
		IPv6Len: 64,
	}

	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "204.0.114.1",
		IPv6:    "2002:db8::1",
		IPv4Len: 24,
		IPv6Len: 64,
	}

	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:00:02:02:02:01",
		IPv4:    "204.0.114.2",
		IPv6:    "2002:db8::2",
		IPv4Len: 24,
		IPv6Len: 64,
	}
)

func getSchemaValue(dut *ondatra.DUTDevice) uint8 {
	switch dut.Vendor() {
	case ondatra.CISCO, ondatra.JUNIPER:
		return 0
	default:
		return 1
	}
}

func findPortByPMD(t *testing.T, dut *ondatra.DUTDevice, targetPMD string) string {
	t.Logf("Looking for port with PMD type %s", targetPMD)

	// Get all ports from the device
	portsAll := dut.Ports()

	// Loop through all available ports to find matching PMD type
	for _, port := range portsAll {
		portID := port.ID()
		portObj := dut.Port(t, portID)
		portName := portObj.Name()

		t.Logf("Examining port %s with name %s, PMD: %s", portID, portName, portObj.PMD().String())

		// Check if this port has the matching PMD type
		if portObj.PMD().String() == targetPMD {
			t.Logf("Found port with matching PMD: %s (%s)", portID, portName)
			return portID
		}
	}

	// No match found, log and return empty string
	t.Logf("No port found with PMD type %s", targetPMD)
	return ""
}

// extractPortPrefixRegex extracts the prefix from port names like "HundredGigE0/0/0/30/1" to "HundredGigE"
func extractPortPrefixRegex(portName string) string {

	re := regexp.MustCompile(`^([a-zA-Z]+)`)

	matches := re.FindStringSubmatch(portName)
	if len(matches) > 1 {
		return matches[1]
	}

	// Fallback in case the regex doesn't match
	return portName
}

// deleteBreakoutConfig deletes the breakout configuration along with the logical interfaces for the given component.
func deleteBreakoutConfig(t *testing.T, dut *ondatra.DUTDevice, componentName string) {
	path := gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut))
	batch := &gnmi.SetBatch{}
	for _, port := range dut.Ports() {
		t.Logf("Queueing deletion of logical interface: %s", port.Name())

		// Delete interface and subinterface config to avoid sticky config issues
		gnmi.BatchDelete(batch, gnmi.OC().Interface(port.Name()).Config())
		gnmi.BatchDelete(batch, gnmi.OC().Interface(port.Name()).Subinterface(0).Config())
	}

	// Delete the physical breakout configuration.
	t.Logf("Queueing deletion of component breakout config for %s", componentName)
	gnmi.BatchDelete(batch, path.Config())
	batch.Set(t, dut)
}

// configureOTG configures port1 and port2 on the ATE.
func configureOTG(t *testing.T,
	ate *ondatra.ATEDevice,
	breakoutspeed *oc.E_IfEthernet_ETHERNET_SPEED,
	ateIpv4Subnets []string,
	Dutipv4Subnets []string,
	numbreakouts int) gosnappi.Config {

	top := gosnappi.NewConfig()
	ports := ate.Ports()

	// Order the ports from 1 to 8
	sort.Slice(ports, func(i, j int) bool {
		return ports[i].ID() < ports[j].ID()
	})

	for i, port := range ports {

		// Remove the subnet mask from the IPv4 address
		ip, _, err := net.ParseCIDR(ateIpv4Subnets[i])
		ateIpAddress := ip.String()

		if err != nil {
			t.Fatalf("Invalid IP address: %v", err)
		}

		gwIp, _, err := net.ParseCIDR(Dutipv4Subnets[i])
		dutIpAddress := gwIp.String()

		if err != nil {
			t.Fatalf("Invalid IP address: %v", err)
		}
		t.Logf("Port Name: %s", port.Name())
		t.Logf("Port ID: %s", port.ID())

		t.Logf("ATE IPv4 Add is : %v and port is %v", ateIpAddress, port.ID())
		t.Logf("ATE IPv4 GW is DUT IP of : %v and port is %v", dutIpAddress, port.ID())

		// Add the port to the topology
		topPort := top.Ports().Add().SetName(ate.Port(t, port.ID()).ID())

		// Add a device for each port and set the Ethernet details
		i1 := top.Devices().Add().SetName(ate.Port(t, port.ID()).ID())
		macAddress := fmt.Sprintf("02:00:01:0%v:01:01", i+1)
		eth1 := i1.Ethernets().Add().SetName(port.ID() + ".Eth").SetMac(macAddress)

		// Set the Ethernet connection to the appropriate port
		eth1.Connection().SetPortName(topPort.Name())

		// Configure the IPv4 address for this interface
		eth1.Ipv4Addresses().Add().SetName(port.ID() + ateIpAddress).
			SetAddress(ateIpAddress).SetGateway(dutIpAddress).
			SetPrefix(uint32(24)) // Assuming /24 subnet

		// Exit loop when we've reached the number of breakout ports
		if i == numbreakouts-1 {
			break
		}
	}

	// Show the OTG Config
	t.Log("Complete configuration:", top.String())
	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	time.Sleep(time.Second * 30)

	return top
}

func TestPlatformBreakoutConfig(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	var Dutipv4Subnets []string
	var Ateipv4Subnets []string

	cases := []struct {
		numbreakouts        uint8
		breakoutspeed       oc.E_IfEthernet_ETHERNET_SPEED
		dutIntfIP           string
		ateIntfIp           string
		expectedPMD         string
		numPhysicalChannels uint8
	}{
		{
			numbreakouts:        4,
			breakoutspeed:       oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB,
			dutIntfIP:           dutPort1.IPv4,
			ateIntfIp:           atePort1.IPv4,
			expectedPMD:         "PMD_100GBASE_FR",
			numPhysicalChannels: 2,
		},
		{

			numbreakouts:        2,
			breakoutspeed:       oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB,
			dutIntfIP:           dutPort1.IPv4,
			ateIntfIp:           atePort1.IPv4,
			expectedPMD:         "PMD_100GBASE_FR",
			numPhysicalChannels: 2,
		},
		{
			numbreakouts:        4,
			breakoutspeed:       oc.IfEthernet_ETHERNET_SPEED_SPEED_10GB,
			dutIntfIP:           dutPort2.IPv4,
			ateIntfIp:           atePort2.IPv4,
			expectedPMD:         "PMD_100GBASE_FR",
			numPhysicalChannels: 2,
		},
	}

	gnoiClient := dut.RawAPIs().GNOI(t)
	ate := ondatra.ATE(t, "ate")

	for _, tc := range cases {
		time.Sleep(10 * time.Second) // Add delay between test cases to allow device to stabilize

		tc := tc // Capture range variable
		t.Run(fmt.Sprintf("Starting case for %d X %v", tc.numbreakouts, tc.breakoutspeed), func(t *testing.T) {

			// Find a port with the matching PMD type using vendor-agnostic approach
			portID := findPortByPMD(t, dut, tc.expectedPMD)

			if portID == "" {
				var available []string
				for _, p := range dut.Ports() {
					available = append(available, fmt.Sprintf("%s (%s, PMD: %s)", p.ID(), p.Name(), p.PMD().String()))
				}
				sort.Strings(available)
				t.Fatalf("No reserved port found on DUT %s with PMD type %s; reserved ports: [%s]",
					dut.Name(), tc.expectedPMD, strings.Join(available, ", "))
			}
			portObj := dut.Port(t, portID)
			t.Logf("Selected port %s (%s) for breakout testing", portID, portObj.Name())

			BreakoutPortFullName := portObj.Name()
			t.Logf("Breakout Interface Convention is: %s", BreakoutPortFullName)
			expectedBreakOutPortConvention := extractPortPrefixRegex(BreakoutPortFullName)

			switch dut.Vendor() {
			case ondatra.CISCO:
				breakOutCompName, fullInterfaceName, foundComp = getCompName(dut, dutPort1.IPv4, expectedBreakOutPortConvention, t)
				t.Logf("breakOutCompName is: %s fullInterfaceName is %s: "+
					"fullInterfaceName and foundComp is %v", breakOutCompName, fullInterfaceName, foundComp)
				componentNameList = []string{breakOutCompName}

			case ondatra.JUNIPER:
				breakOutCompName = gnmi.Get(t, dut, gnmi.OC().Interface(BreakoutPortFullName).HardwarePort().State())
				t.Logf("Breakout port full interface name is: %s, hardware port component is: %s", BreakoutPortFullName, breakOutCompName)
				componentNameList = []string{breakOutCompName}

			case ondatra.ARISTA:
				breakOutCompName, fullInterfaceName, foundComp = getCompName(dut, dutPort1.IPv4, expectedBreakOutPortConvention, t)
				t.Logf("breakOutCompName is: %s fullInterfaceName is %s: "+
					"fullInterfaceName and foundComp is %v", breakOutCompName, fullInterfaceName, foundComp)
				componentNameList = []string{breakOutCompName}

			default:
				t.Fatalf("Unsupported vendor %s. Need to add breakout component names.", dut.Vendor())
			}

			for _, componentName := range componentNameList {
				t.Logf("Starting Test for %s %v", componentName, tc)
				var configContainer *oc.Component_Port_BreakoutMode_Group
				if !deviations.NumPhysyicalChannelsUnsupported(dut) {
					configContainer = &oc.Component_Port_BreakoutMode_Group{
						Index:               ygot.Uint8(getSchemaValue(dut)),
						NumBreakouts:        ygot.Uint8(tc.numbreakouts),
						BreakoutSpeed:       oc.E_IfEthernet_ETHERNET_SPEED(tc.breakoutspeed),
						NumPhysicalChannels: ygot.Uint8(tc.numPhysicalChannels),
					}
				} else {
					configContainer = &oc.Component_Port_BreakoutMode_Group{
						Index:         ygot.Uint8(getSchemaValue(dut)),
						NumBreakouts:  ygot.Uint8(tc.numbreakouts),
						BreakoutSpeed: oc.E_IfEthernet_ETHERNET_SPEED(tc.breakoutspeed),
					}
				}
				groupContainer := &oc.Component_Port_BreakoutMode{Group: map[uint8]*oc.Component_Port_BreakoutMode_Group{getSchemaValue(dut): configContainer}}
				breakoutContainer := &oc.Component_Port{BreakoutMode: groupContainer}
				portContainer := &oc.Component{Port: breakoutContainer, Name: ygot.String(componentName)}

				if deviations.VerifyExpectedBreakoutSupportedConfig(dut) {
					switch dut.Vendor() {
					case ondatra.CISCO:
						// deviation is the output "show controllers phy breakout interface" this command returns the following output
						// this will tell us if a given optic supports the attempted breakout config before applying it
						// leading to false positive failures
						//
						// DUT#show controllers optics 0/0/0/30 breakout-details
						// Optics Port                     : Optics0_0_0_30
						// No:of Breakouts                 : 2
						// Physical Channels per intf      : 2
						// Interface Speed                 : 100G
						t.Logf("sending fullInterfaceName to func %s", fullInterfaceName)
						if !isBreakoutSupported(t, dut, fullInterfaceName, tc.numbreakouts, tc.breakoutspeed, tc.numPhysicalChannels) {
							t.Skipf("Skipping test case %dx%s: Configuration not supported",
								tc.numbreakouts, getSpeedValue(tc.breakoutspeed))
							return
						}
					case ondatra.ARISTA:
						t.Logf("sending breakOutCompName to func %s", breakOutCompName)
						if !isBreakoutSupported(t, dut, breakOutCompName, tc.numbreakouts, tc.breakoutspeed, tc.numPhysicalChannels) {
							t.Skipf("Skipping test case %dx%s: Configuration not supported",
								tc.numbreakouts, getSpeedValue(tc.breakoutspeed))
							return
						}
					case ondatra.JUNIPER:
						t.Logf("sending breakout port %s to Juniper support check", BreakoutPortFullName)
						if !isBreakoutSupported(t, dut, BreakoutPortFullName, tc.numbreakouts, tc.breakoutspeed, tc.numPhysicalChannels) {
							t.Skipf("Skipping test case %dx%s: Configuration not supported",
								tc.numbreakouts, getSpeedValue(tc.breakoutspeed))
							return
						}
					}
				}

				// Apply configuration
				gnmi.Update(t, dut, gnmi.OC().Component(componentName).Name().Config(), componentName)
				path := gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut))

				breakoutCleanedUp := false
				t.Cleanup(func() {
					if !breakoutCleanedUp {
						gnmi.Replace(t, dut, gnmi.OC().Component(componentName).Config(), portContainer)
						if deviations.FrBreakoutFix(dut) {
							deleteBreakoutConfig(t, dut, componentName)
						} else {
							gnmi.Delete(t, dut, gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut)).Config())
						}
					}
				})

				if deviations.FrBreakoutFix(dut) {
					batch := &gnmi.SetBatch{}
					for _, port := range dut.Ports() {
						t.Logf("Queueing batch replace for interface: %s with speed %v", port.Name(), tc.breakoutspeed)

						// Create interface config with the matching speed
						interfaceConfig := &oc.Interface{
							Name:    ygot.String(port.Name()),
							Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
							Enabled: ygot.Bool(true),
							Ethernet: &oc.Interface_Ethernet{
								PortSpeed:  oc.E_IfEthernet_ETHERNET_SPEED(tc.breakoutspeed),
								DuplexMode: oc.Ethernet_DuplexMode_FULL,
							},
						}
						subInterfaceConfig := &oc.Interface_Subinterface{
							Index: ygot.Uint32(0),
							Ipv4: &oc.Interface_Subinterface_Ipv4{
								Enabled: ygot.Bool(true),
							},
						}

						gnmi.BatchReplace(batch, gnmi.OC().Interface(port.Name()).Config(), interfaceConfig)
						gnmi.BatchReplace(batch, gnmi.OC().Interface(port.Name()).Subinterface(0).Config(), subInterfaceConfig)
					}

					// Add the Breakout Component config to the same batch
					gnmi.BatchReplace(batch, path.Config(), configContainer)

					batch.Set(t, dut)

				} else {
					t.Logf("Applying breakout config for %s: %dx%s", componentName, tc.numbreakouts, getSpeedValue(tc.breakoutspeed))
					gnmi.Delete(t, dut, gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut)).Config())
					gnmi.Replace(t, dut, path.Config(), configContainer)
				}

				t.Run(fmt.Sprintf("Subscribe//component[%v]/config/port/breakout-mode/group[%v]",
					componentName, getSchemaValue(dut)), func(t *testing.T) {
					state := gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut))
					groupDetails := gnmi.Get(t, dut, state.Config())
					index := *groupDetails.Index
					numBreakouts := *groupDetails.NumBreakouts
					breakoutSpeed := groupDetails.BreakoutSpeed
					var numPhysicalChannels uint8
					if !deviations.NumPhysyicalChannelsUnsupported(dut) {
						numPhysicalChannels = *groupDetails.NumPhysicalChannels
					} else {
						numPhysicalChannels = *ygot.Uint8(0)
					}

					verifyBreakout(dut, index, tc.numbreakouts, numBreakouts, tc.breakoutspeed.String(),
						breakoutSpeed.String(), tc.numPhysicalChannels, numPhysicalChannels, t)
				})

				t.Run(fmt.Sprintf("Configure DUT Interfaces with IPv4 For %v %v",
					tc.numbreakouts, tc.breakoutspeed), func(t *testing.T) {
					t.Logf("Start DUT interface Config.")
					breakOutPorts, err := findNewPortNames(dut, t, BreakoutPortFullName, tc.numbreakouts)
					if err != nil {
						t.Fatal(err)
					}

					Dutipv4Subnets, err = IncrementIPNetwork(tc.dutIntfIP, tc.numbreakouts, true, 1)
					if err != nil {
						t.Fatalf("Failed to generate IPv4 subnet addresses for DUT: %v", err)
					}

					Ateipv4Subnets, err = IncrementIPNetwork(tc.ateIntfIp, tc.numbreakouts, true, 2)
					if err != nil {
						t.Fatalf("Failed to generate IPv4 subnet addresses for ATE: %v", err)
					}

					for idx, portName := range breakOutPorts {
						ipv4Address := strings.Split(Dutipv4Subnets[idx], "/")[0]
						t.Logf("Configuring port %s with IPv4 address %s", portName, ipv4Address)

						i := &oc.Interface{
							Name:        ygot.String(portName),
							Description: ygot.String("Configured by GNMI"),
							Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
							Enabled:     ygot.Bool(true),
						}

						s := i.GetOrCreateSubinterface(0)
						s4 := s.GetOrCreateIpv4()
						a := s4.GetOrCreateAddress(ipv4Address)
						a.PrefixLength = ygot.Uint8(dutPort1.IPv4Len)

						gnmi.Update(t, dut, gnmi.OC().Interface(portName).Config(), i)
					}

					t.Log("Configuring the ATE")
					configureOTG(t, ate, &tc.breakoutspeed, Ateipv4Subnets, Dutipv4Subnets,
						int(tc.numbreakouts))
				})

				t.Run(fmt.Sprintf("Ping ATE from DUT via Breakout Interface %v %v",
					tc.numbreakouts, tc.breakoutspeed), func(t *testing.T) {
					for _, dutAddrs := range Ateipv4Subnets {
						ip, _, err := net.ParseCIDR(dutAddrs)
						if err != nil {
							t.Fatalf("Invalid IP address: %v", err)
						}
						dutAddrs = ip.String()

						pingRequest := &spb.PingRequest{
							Destination: dutAddrs,
							L3Protocol:  tpb.L3Protocol_IPV4,
						}

						t.Logf("Starting Ping to Destination %v", dutAddrs)

						var responses []*spb.PingResponse
						var pingClient spb.System_PingClient

						for attempt := 1; attempt <= maxPingRetries; attempt++ {
							t.Logf("Ping attempt %d to %s", attempt, dutAddrs)
							pingClient, err = gnoiClient.System().Ping(context.Background(), pingRequest)
							if err != nil {
								t.Errorf("Failed to query gnoi endpoint on attempt %d: %v", attempt, err)
								time.Sleep(2 * time.Second)
								continue
							}

							responses, err = fetchResponses(pingClient)
							if err != nil {
								t.Errorf("Failed to handle gnoi ping client stream on attempt %d: %v",
									attempt, err)
								time.Sleep(2 * time.Second)
								continue
							}

							if len(responses) > 0 && responses[len(responses)-1].GetReceived() > 0 {
								t.Logf("Got ping responses on attempt %d: Items: %v, Content: %v",
									attempt, len(responses), responses)
								break
							}

							t.Logf("No ping replies received on attempt %d (responses: %v), retrying...", attempt, responses)
							time.Sleep(2 * time.Second)
						}

						if len(responses) == 0 {
							t.Fatalf("Failed to get any ping responses to %v after %d attempts",
								pingRequest.Destination, maxPingRetries)
						}

						if len(responses) < 4 {
							t.Logf("Warning: Received fewer than 4 responses (%d). Checking last response.", len(responses))
						}
						lastIndex := len(responses) - 1

						if responses[0].GetSource() != dutAddrs {
							t.Errorf("Did not get a ping response from ATE source Interface. Expected %s, got %s.",
								dutAddrs, responses[0].GetSource())
						} else if responses[lastIndex].GetReceived() == 0 {
							t.Errorf("Ping to ATE source Interface %s received no replies: got sent=%d received=%d, want received > 0",
								dutAddrs, responses[lastIndex].GetSent(), responses[lastIndex].GetReceived())
						} else {
							t.Logf("Got a successful reply from ATE Source Interface: %s. Stats: Sent %v, Received %v",
								responses[0].GetSource(), responses[lastIndex].GetSent(), responses[lastIndex].GetReceived())
						}
					}
				})

				t.Run(fmt.Sprintf("Replace//component[%v]/config/port/ %v*%v",
					componentName, tc.numbreakouts, tc.breakoutspeed), func(t *testing.T) {
					path := gnmi.OC().Component(componentName)
					time.Sleep(10 * time.Second) // Add delay between test cases to allow device to stabilize
					gnmi.Replace(t, dut, path.Config(), portContainer)
				})

				t.Run(fmt.Sprintf("Delete//component[%v]/config/port/breakout-mode/group[1]/config",
					componentName), func(t *testing.T) {
					path := gnmi.OC().Component(componentName).Port().BreakoutMode().Group(getSchemaValue(dut))
					time.Sleep(10 * time.Second) // Add delay between test cases to allow device to stabilize
					if deviations.FrBreakoutFix(dut) {
						deleteBreakoutConfig(t, dut, componentName)
					} else {
						gnmi.Delete(t, dut, path.Config())
					}
					breakoutCleanedUp = true
					verifyDelete(t, dut, componentName, getSchemaValue(dut))
				})
			}
		})
	}
}
