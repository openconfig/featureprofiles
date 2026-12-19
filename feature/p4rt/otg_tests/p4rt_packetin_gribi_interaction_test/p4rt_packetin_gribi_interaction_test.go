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

package p4rtpacketingribiinteraction_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/cisco-open/go-p4/utils"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcap"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/iputil"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	p4v1pb "github.com/p4lang/p4runtime/go/p4/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	ipv4PrefixLen       = 30
	ipv6PrefixLen       = 126
	deviceID            = uint64(1)
	leaderElectionID    = uint64(100)
	lldpMac             = "01:80:c2:00:00:0e"
	ingressPortID       = uint32(10)
	metadataIngressPort = uint32(1)
	metadataEgressPort  = uint32(2)
	destinationPrefixv4 = "198.51.100.0/24"
	destinationPrefixv6 = "2001:db8:100::/64"
	// Data-plane traffic targets a host inside the baseline route prefixes.
	destinationIPv4             = "198.51.100.1"
	destinationIPv6             = "2001:db8:100::1"
	nhv4Index                   = uint64(10)
	nhv6Index                   = uint64(11)
	nhgv4Index                  = uint64(100)
	nhgv6Index                  = uint64(101)
	streamNameLeader            = "p4rt-leader"
	frameSize                   = 1514
	frameCount                  = 50000
	framePps                    = uint64(1000)
	concurrentRouteCount        = 100000
	trafficTimeout              = time.Duration(frameCount/framePps)*time.Second + 60*time.Second
	packetInQueueSize           = 200000
	packetInQuietWindow         = 3 * time.Second
	traceRouteTTL               = uint8(1)
	v4Route                     = "198.18.0.0"
	v4RouteLen                  = "/32"
	v6Route                     = "2001:db8::"
	v6RouteLen                  = "/128"
	tracerouteSrcMAC            = "00:01:00:02:00:03"
	negativeChurnRouteCount     = 256
	gribiBatchSize              = 200
	smallGRIBIBatchSize         = 128
	gribiBatchAwaitTimeout      = 2 * time.Minute
	smallGRIBIBatchAwaitTimeout = 90 * time.Second
)

var (
	p4InfoFile = flag.String("p4info_file_location", "../../data/wbb.p4info.pb.txt", "Path to the p4info file.")
	atePort1   = attrs.Attributes{
		Name:    "atePort1",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::2",
		IPv6Len: ipv6PrefixLen,
		MAC:     "02:00:00:00:00:01",
	}

	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
		ID:      ingressPortID,
		IPv6:    "2001:db8:1::1",
		IPv6Len: ipv6PrefixLen,
		MAC:     "00:1A:11:00:00:01",
	}

	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::2",
		IPv6Len: ipv6PrefixLen,
		MAC:     "02:00:00:00:00:02",
	}

	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
		ID:      ingressPortID + 1,
		IPv6:    "2001:db8:2::1",
		IPv6Len: ipv6PrefixLen,
		MAC:     "00:1A:11:00:00:02",
	}

	atePort3 = attrs.Attributes{
		Name:    "atePort3",
		IPv4:    "192.0.2.10",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::2",
		IPv6Len: ipv6PrefixLen,
		MAC:     "02:00:00:00:00:03",
	}

	dutPort3 = attrs.Attributes{
		Desc:    "dutPort3",
		IPv4:    "192.0.2.9",
		IPv4Len: ipv4PrefixLen,
		ID:      ingressPortID + 2,
		IPv6:    "2001:db8:3::1",
		IPv6Len: ipv6PrefixLen,
		MAC:     "00:1A:11:00:00:03",
	}

	atePort4 = attrs.Attributes{
		Name:    "atePort4",
		IPv4:    "192.0.2.14",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:4::2",
		IPv6Len: ipv6PrefixLen,
		MAC:     "02:00:00:00:00:04",
	}

	dutPort4 = attrs.Attributes{
		Desc:    "dutPort4",
		IPv4:    "192.0.2.13",
		IPv4Len: ipv4PrefixLen,
		ID:      ingressPortID + 3,
		IPv6:    "2001:db8:4::1",
		IPv6Len: ipv6PrefixLen,
		MAC:     "00:1A:11:00:00:04",
	}

	otgPorts = map[string]*attrs.Attributes{
		"port1": &atePort1,
		"port2": &atePort2,
		"port3": &atePort3,
		"port4": &atePort4,
	}

	dutPorts = map[string]*attrs.Attributes{
		"port1": &dutPort1,
		"port2": &dutPort2,
		"port3": &dutPort3,
		"port4": &dutPort4,
	}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

type testArgs struct {
	leader     *p4rt_client.P4RTClient
	electionID uint64
	dut        *ondatra.DUTDevice
	ate        *ondatra.ATEDevice
	otgConfig  gosnappi.Config
	packetIO   []packetIO
	gribiC     *gribi.Client
	ni         string
	v4Prefixes []string
	v6Prefixes []string
}

type dataplaneValidation struct {
	srcMac      string
	dstMac      string
	expectedTTL uint8
	srcIPv4     string
	dstIPv4     []string
	srcIPv6     string
	dstIPv6     []string
	capturePort string
}

type flowSpec struct {
	flowName   string
	frameSize  uint32
	framePps   uint64
	frameCount uint32
	continuous bool
	isIPv6     bool
	dstIP      string
	srcMAC     string
	srcIP      string
	lldpFlow   bool
	traceRoute bool
}

type packetIOPacket struct {
	ttl            uint8
	srcMAC, dstMAC *string
	ethernetType   *uint32
}

type tracerouteP4RTPacketIO struct {
	packetIOPacket
	ingressPort uint32
	egressPort  uint32
}

type lldpBaselinePacketIO struct {
	packetIOPacket
	ingressPort uint32
	egressPort  uint32
}

type packetIO interface {
	GetPacketTemplate() *packetIOPacket
	GetTrafficFlow(ate *ondatra.ATEDevice, flowname string, frameSize uint32, frameRate uint64, frameCount uint32, traceRoute bool) []gosnappi.Flow
	GetEgressPort() []string
	GetIngressPort() uint32
}

// TODO: Adding punt rules for BGP and OSPF
// var puntRules = []puntRule{
// 	// {Name: "BGP", IPv4Dst: "192.0.2.1/32", IPProto: 6, L4DstPort: 179},
// 	// {Name: "OSPF", IsIPv4: true, IPProto: 89},
// }

// getLLDPBaselinePacketIO builds the packetIO used by the baseline sub-test.
func getLLDPBaselinePacketIO() *lldpBaselinePacketIO {
	srcMAC := atePort1.MAC
	dstMAC := lldpMac
	etherType := uint32(0x88CC)
	return &lldpBaselinePacketIO{
		packetIOPacket: packetIOPacket{
			srcMAC:       &srcMAC,
			dstMAC:       &dstMAC,
			ethernetType: &etherType,
		},
		ingressPort: ingressPortID,
	}
}

// getTracerouteParameter returns Traceroute related parameters for startTraficAndTestPacketIn testcase.
func getTracerouteParameter(t *testing.T, testArgs *testArgs) *tracerouteP4RTPacketIO {
	t.Helper()
	srcMAC := tracerouteSrcMAC
	llAddress, found := gnmi.Watch(t, testArgs.ate.OTG(), gnmi.OTG().Interface(atePort1.Name+".Eth").Ipv4Neighbor(dutPort1.IPv4).LinkLayerAddress().State(), time.Minute, func(val *ygnmi.Value[string]) bool {
		return val.IsPresent()
	}).Await(t)
	if !found {
		t.Fatalf("Could not get the LinkLayerAddress %s", llAddress)
	}
	traceRouteDstMac, _ := llAddress.Val()
	return &tracerouteP4RTPacketIO{
		packetIOPacket: packetIOPacket{
			ttl:    traceRouteTTL,
			srcMAC: &srcMAC,
			dstMAC: &traceRouteDstMac,
		},
		ingressPort: ingressPortID,
		egressPort:  ingressPortID + 1,
	}
}

func (p *lldpBaselinePacketIO) GetPacketTemplate() *packetIOPacket {
	return &p.packetIOPacket
}

func (p *tracerouteP4RTPacketIO) GetPacketTemplate() *packetIOPacket {
	return &p.packetIOPacket
}

func (p *lldpBaselinePacketIO) GetTrafficFlow(ate *ondatra.ATEDevice, flowname string, frameSize uint32, frameRate uint64, frameCount uint32, traceRoute bool) []gosnappi.Flow {
	return buildTrafficFlows(flowname, &p.packetIOPacket, frameSize, frameRate, frameCount, traceRoute)
}

func (p *tracerouteP4RTPacketIO) GetTrafficFlow(ate *ondatra.ATEDevice, flowname string, frameSize uint32, frameRate uint64, frameCount uint32, traceRoute bool) []gosnappi.Flow {
	return buildTrafficFlows(flowname, &p.packetIOPacket, frameSize, frameRate, frameCount, traceRoute)
}

func (p *lldpBaselinePacketIO) GetEgressPort() []string {
	return buildEgressPorts(p.egressPort)
}

func (p *tracerouteP4RTPacketIO) GetEgressPort() []string {
	return buildEgressPorts(p.egressPort)
}

func (p *lldpBaselinePacketIO) GetIngressPort() uint32 {
	return p.ingressPort
}

func (p *tracerouteP4RTPacketIO) GetIngressPort() uint32 {
	return p.ingressPort
}

// buildPuntTableEntries is the generic punt-table generator used by all packetIO types.
func buildPuntTableEntries(isDelete bool, lldp bool, traceRoute bool) []*p4rtutils.ACLWbbIngressTableEntryInfo {
	var entries []*p4rtutils.ACLWbbIngressTableEntryInfo
	actionType := p4v1pb.Update_INSERT
	if isDelete {
		actionType = p4v1pb.Update_DELETE
	}
	if traceRoute {
		entries = append(entries, &p4rtutils.ACLWbbIngressTableEntryInfo{
			Type:     actionType,
			IsIpv4:   0x1,
			TTL:      0x1,
			TTLMask:  0xFF,
			Priority: 1,
		})
	}
	if lldp {
		entries = append(entries, &p4rtutils.ACLWbbIngressTableEntryInfo{
			Type:          actionType,
			EtherType:     0x88CC,
			EtherTypeMask: 0xFFFF,
			Priority:      1,
		})
	}
	return entries
}

func buildEgressPorts(egressPort uint32) []string {
	if egressPort == 0 {
		return []string{"0"}
	}
	return []string{fmt.Sprint(egressPort)}
}

func buildTrafficFlows(flowname string, packetParams *packetIOPacket, frameSize uint32, frameRate uint64, frameCount uint32, traceRoute bool) []gosnappi.Flow {
	flow := gosnappi.NewFlow()
	flow.SetName(flowname)

	eth := flow.Packet().Add().Ethernet()
	if packetParams != nil {
		if packetParams.srcMAC != nil {
			eth.Src().SetValue(*packetParams.srcMAC)
		}
		if packetParams.dstMAC != nil {
			eth.Dst().SetValue(*packetParams.dstMAC)
		}
		if packetParams.ethernetType != nil {
			eth.EtherType().SetValue(*packetParams.ethernetType)
		}
	}

	if traceRoute {
		v4 := flow.Packet().Add().Ipv4()
		v4.Src().SetValue(atePort1.IPv4)
		v4.Dst().SetValue(atePort2.IPv4)
		if packetParams.ttl != 0 {
			v4.TimeToLive().SetValue(uint32(packetParams.ttl))
		}
	}

	flow.Size().SetFixed(frameSize)
	flow.Rate().SetPps(frameRate)
	if frameCount == 0 {
		flow.Duration().Continuous()
	} else {
		flow.Duration().FixedPackets().SetPackets(frameCount)
	}
	return []gosnappi.Flow{flow}
}

func mustConfigureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	d := gnmi.OC()
	portOrder := []string{"port1", "port2", "port3", "port4"}

	t.Log("Configure/update Network Instance")
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	for portName, port := range dutPorts {
		p := dut.Port(t, portName)
		i := port.NewOCInterface(p.Name(), dut)
		i.SetId(port.ID)
		gnmi.Replace(t, dut, d.Interface(p.Name()).Config(), i)
	}

	if deviations.ExplicitPortSpeed(dut) {
		for _, portName := range portOrder {
			p := dut.Port(t, portName)
			fptest.SetPortSpeed(t, p)
		}
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, portName := range portOrder {
			p := dut.Port(t, portName)
			fptest.AssignToNetworkInstance(t, dut, p.Name(), deviations.DefaultNetworkInstance(dut), 0)
		}
	}
}

func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	otgConfig := gosnappi.NewConfig()

	for portName, portAttrs := range otgPorts {
		port := ate.Port(t, portName)
		dutPort := dutPorts[portName]
		portAttrs.AddToOTG(otgConfig, port, dutPort)
	}
	return otgConfig
}

func configureP4RTNode(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	nodes := p4rtutils.P4RTNodesByPort(t, dut)
	p := dut.Port(t, "port1")
	nodeName, ok := nodes[p.ID()]
	if !ok {
		t.Fatalf("could not find p4rt node for port %v", "port1")
	}
	t.Logf("P4RT node for port1 is %v", nodeName)

	gnmi.Replace(t, dut, gnmi.OC().Component(nodeName).Config(), configP4RTNode(nodeName, deviceID))
}

func configP4RTNode(nodeID string, deviceID uint64) *oc.Component {
	c := &oc.Component{}
	c.Name = ygot.String(nodeID)
	c.IntegratedCircuit = &oc.Component_IntegratedCircuit{}
	c.IntegratedCircuit.NodeId = ygot.Uint64(deviceID)
	return c
}

func setupP4RTClient(t *testing.T, client *p4rt_client.P4RTClient, streamName string, electionID uint64) error {
	t.Helper()
	streamParam := p4rt_client.P4RTStreamParameters{
		Name:        streamName,
		DeviceId:    deviceID,
		ElectionIdH: 0,
		ElectionIdL: electionID,
	}
	if err := client.StreamChannelCreate(&streamParam); err != nil {
		return fmt.Errorf("could not create p4rt stream: %v", err)
	}
	if err := client.StreamChannelSendMsg(&streamName, &p4v1pb.StreamMessageRequest{
		Update: &p4v1pb.StreamMessageRequest_Arbitration{
			Arbitration: &p4v1pb.MasterArbitrationUpdate{
				DeviceId: deviceID,
				ElectionId: &p4v1pb.Uint128{
					High: 0,
					Low:  electionID,
				},
			},
		},
	}); err != nil {
		return fmt.Errorf("could not send p4rt arbitration: %v", err)
	}
	if _, arb, arbErr := client.StreamChannelGetArbitrationResp(&streamName, 1); arbErr != nil {
		if err := p4rtutils.StreamTermErr(client.StreamTermErr); err != nil {
			return err
		}
		return errors.New("errors seen in ClientArbitration response")
	} else if arb == nil || arb.Arb == nil {
		return errors.New("no p4rt arbitration response received")
	} else if code := codes.Code(arb.Arb.GetStatus().GetCode()); code != codes.OK {
		return fmt.Errorf("p4rt stream %q is not primary: arbitration status %v: %s", streamName, code, arb.Arb.GetStatus().GetMessage())
	}
	if stream := client.StreamChannelGet(&streamName); stream != nil {
		stream.SetPacketQSize(packetInQueueSize)
	}
	return nil
}

func setPipeline(t *testing.T, client *p4rt_client.P4RTClient, electionID uint64) error {
	t.Helper()
	p4Info, err := utils.P4InfoLoad(p4InfoFile)
	if err != nil {
		return fmt.Errorf("could not load p4info file: %v", err)
	}
	return client.SetForwardingPipelineConfig(&p4v1pb.SetForwardingPipelineConfigRequest{
		DeviceId:   deviceID,
		ElectionId: &p4v1pb.Uint128{High: 0, Low: electionID},
		Action:     p4v1pb.SetForwardingPipelineConfigRequest_VERIFY_AND_COMMIT,
		Config: &p4v1pb.ForwardingPipelineConfig{
			P4Info: p4Info,
			Cookie: &p4v1pb.ForwardingPipelineConfig_Cookie{Cookie: 159},
		},
	})
}

func setupGRIBI(t *testing.T, dut *ondatra.DUTDevice) *gribi.Client {
	t.Helper()
	c := &gribi.Client{
		DUT:         dut,
		FIBACK:      true,
		Persistence: true,
	}
	if err := c.Start(t); err != nil {
		t.Fatalf("could not initialize gribi client: %v", err)
	}
	c.BecomeLeader(t)
	return c
}

// programBaselineRoute returns the NH -> NHG -> prefix entries for a baseline
// route together with the expected gRIBI result for each entry.
func programBaselineRoute(dut *ondatra.DUTDevice, nhIndex, nhgIndex uint64, nextHopIP, prefix string) ([]fluent.GRIBIEntry, []*client.OpResult) {
	ni := deviations.DefaultNetworkInstance(dut)
	expectedResult := gribiProgrammingResult(dut)
	nh, nhRes := gribi.NHEntry(nhIndex, nextHopIP, ni, expectedResult)
	nhg, nhgRes := gribi.NHGEntry(nhgIndex, map[uint64]uint64{nhIndex: 1}, ni, expectedResult)
	route, routeRes := gribiRouteEntry(ni, prefix, nhgIndex, constants.Add, expectedResult)
	return []fluent.GRIBIEntry{nh, nhg, route}, []*client.OpResult{nhRes, nhgRes, routeRes}
}

func verifyAFTPrefix(t *testing.T, dut *ondatra.DUTDevice, ni, prefix string) {
	t.Helper()
	if strings.Contains(prefix, ":") {
		path := gnmi.OC().NetworkInstance(ni).Afts().Ipv6Entry(prefix).State()
		if got, ok := gnmi.Watch(t, aftOnChange(dut), path, time.Minute*2, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			ipv6Entry, present := val.Val()
			if present && ipv6Entry.GetPrefix() == prefix {
				t.Logf("got expected v6 entry: got %+v, present: %v", ipv6Entry.GetPrefix(), present)
				return true
			}
			return false
		}).Await(t); !ok {
			t.Errorf("error: expected v6 route not found in aft, got %v, want %v", got, prefix)
		}
	} else {
		path := gnmi.OC().NetworkInstance(ni).Afts().Ipv4Entry(prefix).State()
		if got, ok := gnmi.Watch(t, aftOnChange(dut), path, time.Minute*2, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			ipv4Entry, present := val.Val()
			if present && ipv4Entry.GetPrefix() == prefix {
				t.Logf("got expected v4 entry: got %+v, present: %v", ipv4Entry.GetPrefix(), present)
				return true
			}
			return false
		}).Await(t); !ok {
			t.Errorf("error: expected v4 route not found in aft, got %v, want %v", got, prefix)
		}
	}
}

// aftOnChange returns gNMI options that subscribe to AFT state in ON_CHANGE
// mode, so route installation is detected from streamed updates rather than polling or fixed waits.
func aftOnChange(dut *ondatra.DUTDevice) *gnmi.Opts {
	return dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
}

func programPuntTableEntries(t *testing.T, client *p4rt_client.P4RTClient, electionID uint64, isDelete bool, lldp bool, traceRoute bool) error {
	t.Helper()

	writeErr := client.Write(&p4v1pb.WriteRequest{
		DeviceId:   deviceID,
		ElectionId: &p4v1pb.Uint128{High: 0, Low: electionID},
		Updates: p4rtutils.ACLWbbIngressTableEntryGet(
			buildPuntTableEntries(isDelete, lldp, traceRoute),
		),
		Atomicity: p4v1pb.WriteRequest_CONTINUE_ON_ERROR,
	})
	if writeErr != nil {
		return writeErr
	}
	return nil
}

func configureTrafficFlow(t *testing.T, testArgs *testArgs, flows []flowSpec, packetIO packetIO) {
	t.Helper()
	for _, flow := range flows {
		ingressPortName := fmt.Sprint(testArgs.dut.Port(t, "port1").ID())
		if flow.lldpFlow {
			lldpFlows := packetIO.GetTrafficFlow(testArgs.ate, flow.flowName, flow.frameSize, flow.framePps, flow.frameCount, false)
			for _, lldp := range lldpFlows {
				lldp.TxRx().Port().SetTxName(ingressPortName).SetRxName(ingressPortName)
				lldp.Metrics().SetEnable(true)
				testArgs.otgConfig.Flows().Append(lldp)
			}
		} else if flow.traceRoute {
			traceRouteFlows := packetIO.GetTrafficFlow(testArgs.ate, flow.flowName, flow.frameSize, flow.framePps, flow.frameCount, true)
			for _, traceRoute := range traceRouteFlows {
				traceRoute.TxRx().Port().SetTxName(ingressPortName).SetRxName(ingressPortName)
				traceRoute.Metrics().SetEnable(true)
				testArgs.otgConfig.Flows().Append(traceRoute)
			}
		} else {
			trafficFlow := testArgs.otgConfig.Flows().Add().SetName(flow.flowName)
			trafficFlow.Metrics().SetEnable(true)
			eth := trafficFlow.Packet().Add().Ethernet()
			eth.Src().SetValue(flow.srcMAC)
			if flow.isIPv6 {
				trafficFlow.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv6"}).SetRxNames([]string{atePort2.Name + ".IPv6"})
				ipv6 := trafficFlow.Packet().Add().Ipv6()
				ipv6.Src().SetValue(flow.srcIP)
				ipv6.Dst().SetValue(flow.dstIP)
			} else {
				trafficFlow.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv4"}).SetRxNames([]string{atePort2.Name + ".IPv4"})
				ipv4 := trafficFlow.Packet().Add().Ipv4()
				ipv4.Src().SetValue(flow.srcIP)
				ipv4.Dst().SetValue(flow.dstIP)
			}
			trafficFlow.Size().SetFixed(flow.frameSize)
			trafficFlow.Rate().SetPps(flow.framePps)
			if flow.continuous {
				trafficFlow.Duration().Continuous()
			} else {
				trafficFlow.Duration().FixedPackets().SetPackets(flow.frameCount)
			}
		}
	}
}

func waitForFlowPacketCountWatch(t *testing.T, ate *ondatra.ATEDevice, flowName []string, timeout time.Duration, want uint64) uint64 {
	t.Helper()
	if len(flowName) == 0 {
		return 0
	}
	var total uint64
	for _, flow := range flowName {
		path := gnmi.OTG().Flow(flow).Counters().OutPkts().State()
		val, ok := gnmi.Watch(t, ate.OTG(), path, timeout, func(v *ygnmi.Value[uint64]) bool {
			got, present := v.Val()
			if want == 0 {
				return present && got > 0
			}
			return present && got >= want
		}).Await(t)
		if !ok {
			if want == 0 {
				t.Errorf("flow %q did not transmit any packets within %v", flow, timeout)
			} else {
				t.Errorf("flow %q did not reach %d packets within %v", flow, want, timeout)
			}
			continue
		}
		got, _ := val.Val()
		total += got
	}
	return total
}

func validateTrafficFlow(t *testing.T, testArgs *testArgs, flowName []string, frameCount uint64, timeout time.Duration) uint64 {
	t.Helper()
	testArgs.ate.OTG().PushConfig(t, testArgs.otgConfig)
	testArgs.ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv4")
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv6")

	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().
		SetState(gosnappi.StateTrafficFlowTransmitState.START).
		SetFlowNames(flowName)
	testArgs.ate.OTG().SetControlState(t, cs)

	pktOut := waitForFlowPacketCountWatch(t, testArgs.ate, flowName, timeout, frameCount)

	otgutils.LogFlowMetrics(t, testArgs.ate.OTG(), testArgs.otgConfig)
	return pktOut
}

// getDUTInterfaceCounter returns the current in-pkts (inPkts=true) or
// out-pkts counter of the given DUT port.
func getDUTInterfaceCounter(t *testing.T, dut *ondatra.DUTDevice, port string, inPkts bool) uint64 {
	t.Helper()
	counters := gnmi.OC().Interface(dut.Port(t, port).Name()).Counters()
	if inPkts {
		return gnmi.Get(t, dut, counters.InPkts().State())
	}
	return gnmi.Get(t, dut, counters.OutPkts().State())
}

// validateDUTInterfaceCounters checks that the port counter grew by at least
// wantedDelta since the before snapshot, so packets from earlier phases
// cannot satisfy the check.
func validateDUTInterfaceCounters(t *testing.T, dut *ondatra.DUTDevice, port string, before, wantedDelta uint64, inPkts bool) {
	t.Helper()
	var path ygnmi.SingletonQuery[uint64]
	if inPkts {
		path = gnmi.OC().Interface(dut.Port(t, port).Name()).Counters().InPkts().State()
	} else {
		path = gnmi.OC().Interface(dut.Port(t, port).Name()).Counters().OutPkts().State()
	}

	val, ok := gnmi.Watch(t, dut, path, 2*time.Minute, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got >= before && got-before >= wantedDelta
	}).Await(t)

	got, _ := val.Val()
	var delta uint64
	if got >= before {
		delta = got - before
	}
	if !ok {
		t.Errorf("error: DUT interface %q packet delta got %d, want at least %d", port, delta, wantedDelta)
	} else {
		t.Logf("DUT interface %q packet delta got %d, as expected: %d", port, delta, wantedDelta)
	}
}

func validatePacketIn(t *testing.T, testArgs *testArgs, pktOut uint64, packetIO packetIO, traceroutePacketIn ...packetIO) {
	t.Helper()
	leaderStream := streamNameLeader
	_, packets, err := testArgs.leader.StreamChannelGetPackets(&leaderStream, pktOut, 5*time.Minute)
	if err != nil {
		t.Fatalf("StreamChannelGetPackets failed: %v", err)
	}

	if uint64(len(packets)) == 0 {
		t.Errorf("error: no packets received on leader p4rt stream, expected %d", pktOut)
		return
	}

	if len(packets) < int(pktOut) {
		t.Errorf("error: packets received on leader p4rt stream, got %d, expected %d", len(packets), int(pktOut))
	} else {
		t.Logf("received %d packet(s) on leader p4rt stream, as expected: %d", len(packets), pktOut)
	}

	if len(traceroutePacketIn) > 0 {
		err = errors.Join(err, checkTraceroutePacketIn(t, packets, traceroutePacketIn[0]))
	}
	err = errors.Join(err, checkLLDPPacketIn(t, packets, packetIO))

	if err == nil {
		if len(traceroutePacketIn) > 0 {
			t.Log("packet matched expected traceroute PacketIn")
		}
		t.Log("packet matched expected LLDP PacketIn")
		return
	}
	t.Errorf("error: packet did not match: %v", err)
}

const (
	packetInKindLLDP       = "lldp"
	packetInKindTraceroute = "traceroute"
)

// packetInCollector continuously drains the leader stream so the client-side
// queue (packetInQueueSize) never overflows during long runs, and validates
// every PacketIn it receives.
type packetInCollector struct {
	stream     *p4rt_client.P4RTClientStream
	lldpIO     packetIO
	traceIO    packetIO
	rxBefore   uint64
	dropBefore uint64
	stopCh     chan struct{}
	done       chan struct{}
	stopOnce   sync.Once
	updated    chan struct{}
	mu         sync.Mutex
	counts     map[string]uint64
	payloadLen map[string]int
	invalid    uint64
	firstErr   error
	streamLost bool
}

// startPacketInCollector starts draining the leader stream in the background.
func startPacketInCollector(t *testing.T, testArgs *testArgs, lldpIO, traceIO packetIO) *packetInCollector {
	t.Helper()
	name := streamNameLeader
	stream := testArgs.leader.StreamChannelGet(&name)
	if stream == nil {
		t.Fatalf("leader P4RT stream %q not found", name)
	}
	stream.GetPacketsWithTimeout(0, time.Second)
	cnt := stream.GetPacketCounters()
	c := &packetInCollector{
		stream:     stream,
		lldpIO:     lldpIO,
		traceIO:    traceIO,
		rxBefore:   cnt.RxPktCntr,
		dropBefore: cnt.RxPktCntrDrop,
		stopCh:     make(chan struct{}),
		done:       make(chan struct{}),
		updated:    make(chan struct{}, 1),
		counts:     map[string]uint64{},
		payloadLen: map[string]int{},
	}
	go c.run()
	t.Cleanup(c.stop)
	return c
}

func (c *packetInCollector) run() {
	defer close(c.done)
	for {
		select {
		case <-c.stopCh:
			_, pkts, _ := c.stream.GetPacketsWithTimeout(0, time.Millisecond)
			c.classify(pkts)
			return
		default:
		}
		// Block until at least one new PacketIn arrives (or 1s passes), then
		// drain everything queued.
		next := c.stream.GetPacketCounters().RxPktCntr + 1
		_, pkts, err := c.stream.GetPacketsWithTimeout(next, time.Second)
		if errors.Is(err, io.EOF) {
			c.mu.Lock()
			c.streamLost = true
			c.mu.Unlock()
			return
		}
		c.classify(pkts)
	}
}

func (c *packetInCollector) classify(pkts []*p4rt_client.P4RTPacketInfo) {
	for _, p := range pkts {
		kind, err := classifyPacketIn(p, c.lldpIO, c.traceIO)
		c.mu.Lock()
		if err == nil {
			l := len(p.Pkt.GetPayload())
			if want, ok := c.payloadLen[kind]; !ok {
				c.payloadLen[kind] = l
			} else if l != want {
				err = fmt.Errorf("%s PacketIn: payload length got %d, want %d (same as first %s PacketIn)", kind, l, want, kind)
			}
		}
		if err != nil {
			c.invalid++
			if c.firstErr == nil {
				c.firstErr = err
			}
		} else {
			c.counts[kind]++
		}
		c.mu.Unlock()
	}
	if len(pkts) > 0 {
		select {
		case c.updated <- struct{}{}:
		default:
		}
	}
}

func (c *packetInCollector) stop() {
	c.stopOnce.Do(func() { close(c.stopCh) })
	<-c.done
}

func (c *packetInCollector) waitAndVerifyNoDrops(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for quiet := false; !quiet; {
		select {
		case <-c.updated:
		case <-c.done:
			quiet = true
		case <-time.After(packetInQuietWindow):
			quiet = true
		case <-deadline.C:
			quiet = true
		}
	}
	c.stop()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streamLost {
		t.Errorf("error: leader P4RT stream was terminated during PacketIn collection")
	}
	if c.invalid > 0 {
		t.Logf("%d PacketIn(s) did not match the expected LLDP/traceroute template, first: %v", c.invalid, c.firstErr)
	}
	cnt := c.stream.GetPacketCounters()
	t.Logf("PacketIn RxPktCntr delta=%d, RxPktCntrDrop delta=%d", cnt.RxPktCntr-c.rxBefore, cnt.RxPktCntrDrop-c.dropBefore)
	if d := cnt.RxPktCntrDrop - c.dropBefore; d != 0 {
		t.Errorf("error: PacketIn RxPktCntrDrop grew by %d, want 0", d)
	}
}

// classifyPacketIn matches a PacketIn against the LLDP and traceroute
// templates and fully validates it (headers, TTL, metadata).
func classifyPacketIn(p *p4rt_client.P4RTPacketInfo, lldpIO, traceIO packetIO) (string, error) {
	if p == nil || p.Pkt == nil {
		return "", errors.New("nil PacketIn")
	}
	payload := p.Pkt.GetPayload()
	srcMAC, dstMAC, etherType := ethernetHeader(payload)
	matches := func(tmpl *packetIOPacket) bool {
		return (tmpl.srcMAC == nil || strings.EqualFold(srcMAC, *tmpl.srcMAC)) &&
			(tmpl.dstMAC == nil || strings.EqualFold(dstMAC, *tmpl.dstMAC)) &&
			(tmpl.ethernetType == nil || etherType == layers.EthernetType(*tmpl.ethernetType))
	}
	if lldpIO != nil && matches(lldpIO.GetPacketTemplate()) {
		if err := checkMetadata(p.Pkt.GetMetadata(), lldpIO); err != nil {
			return "", fmt.Errorf("lldp PacketIn: %w", err)
		}
		return packetInKindLLDP, nil
	}
	if traceIO != nil && matches(traceIO.GetPacketTemplate()) {
		tmpl := traceIO.GetPacketTemplate()
		var errs []error
		if tmpl.ttl != 0 {
			if ttl, ok := ipv4TTL(payload); !ok {
				errs = append(errs, errors.New("not an IPv4 packet"))
			} else if ttl != tmpl.ttl {
				errs = append(errs, fmt.Errorf("IPv4 TTL got %d, want %d", ttl, tmpl.ttl))
			}
		}
		errs = append(errs, checkMetadata(p.Pkt.GetMetadata(), traceIO))
		if err := errors.Join(errs...); err != nil {
			return "", fmt.Errorf("traceroute PacketIn: %w", err)
		}
		return packetInKindTraceroute, nil
	}
	return "", fmt.Errorf("unexpected PacketIn srcMAC=%s dstMAC=%s ethertype=%v", srcMAC, dstMAC, etherType)
}

func ethernetHeader(payload []byte) (string, string, layers.EthernetType) {
	pkt := gopacket.NewPacket(payload, layers.LayerTypeEthernet, gopacket.DecodeOptions{Lazy: true, NoCopy: true})
	if eth, ok := pkt.Layer(layers.LayerTypeEthernet).(*layers.Ethernet); ok {
		return eth.SrcMAC.String(), eth.DstMAC.String(), eth.EthernetType
	}
	return "", "", 0
}

func ipv4TTL(payload []byte) (uint8, bool) {
	pkt := gopacket.NewPacket(payload, layers.LayerTypeEthernet, gopacket.DecodeOptions{Lazy: true, NoCopy: true})
	if ip, ok := pkt.Layer(layers.LayerTypeIPv4).(*layers.IPv4); ok {
		return ip.TTL, true
	}
	return 0, false
}

// stopFlowsAndGetOutPkts stops the given flows, waits until they stop
// transmitting and returns their final OutPkts counters.
func stopFlowsAndGetOutPkts(t *testing.T, ate *ondatra.ATEDevice, flowNames []string) map[string]uint64 {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().
		SetState(gosnappi.StateTrafficFlowTransmitState.STOP).
		SetFlowNames(flowNames)
	ate.OTG().SetControlState(t, cs)

	out := make(map[string]uint64, len(flowNames))
	for _, name := range flowNames {
		if _, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(name).Transmit().State(), time.Minute, func(v *ygnmi.Value[bool]) bool {
			transmitting, present := v.Val()
			return present && !transmitting
		}).Await(t); !ok {
			t.Errorf("error: flow %q did not stop transmitting", name)
		}
		out[name] = gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(name).Counters().OutPkts().State())
	}
	return out
}

func checkLLDPPacketIn(t *testing.T, packets []*p4rt_client.P4RTPacketInfo, packetIO packetIO) error {
	t.Helper()
	if len(packets) == 0 {
		return errors.New("found 0 LLDP packets")
	}
	for _, packet := range packets {
		lldpPacket := packetIO.GetPacketTemplate()
		if !checkHeaders(t, packet.Pkt.GetPayload(), lldpPacket.srcMAC, lldpPacket.dstMAC, lldpPacket.ethernetType) {
			continue
		}
		src := ""
		dst := ""
		ethType := uint32(0)
		if lldpPacket.srcMAC != nil {
			src = *lldpPacket.srcMAC
		}
		if lldpPacket.dstMAC != nil {
			dst = *lldpPacket.dstMAC
		}
		if lldpPacket.ethernetType != nil {
			ethType = *lldpPacket.ethernetType
		}
		t.Logf("found matching LLDP PacketIn srcMAC=%s dstMAC=%s ethernetType=0x%04x", src, dst, ethType)

		return checkMetadata(packet.Pkt.GetMetadata(), packetIO)
	}

	return errors.New("no matching LLDP PacketIn found")
}

func checkTraceroutePacketIn(t *testing.T, packets []*p4rt_client.P4RTPacketInfo, packetIO packetIO) error {
	t.Helper()
	if len(packets) == 0 {
		return errors.New("found 0 traceroute packets")
	}

	for _, packet := range packets {
		tracePacket := packetIO.GetPacketTemplate()
		if !checkHeaders(t, packet.Pkt.GetPayload(), tracePacket.srcMAC, tracePacket.dstMAC, tracePacket.ethernetType) {
			continue
		}
		src := ""
		dst := ""
		if tracePacket.srcMAC != nil {
			src = *tracePacket.srcMAC
		}
		if tracePacket.dstMAC != nil {
			dst = *tracePacket.dstMAC
		}
		t.Logf("found matching traceroute PacketIn srcMAC=%s dstMAC=%s", src, dst)

		return errors.Join(
			checkIPv4TTL(t, packet.Pkt.GetPayload(), tracePacket.ttl),
			checkMetadata(packet.Pkt.GetMetadata(), packetIO),
		)
	}

	return errors.New("no matching traceroute PacketIn found")
}

func checkHeaders(t *testing.T, payload []byte, wantSrc, wantDst *string, wantEthernetType *uint32) bool {
	t.Helper()

	if wantSrc == nil && wantDst == nil && wantEthernetType == nil {
		return true
	}

	srcMAC, dstMAC, etherType := decodePacket(t, payload)

	if wantDst != nil && !strings.EqualFold(dstMAC, *wantDst) {
		return false
	}
	if wantEthernetType != nil {
		if etherType != layers.EthernetType(*wantEthernetType) {
			return false
		}
	}
	if wantSrc != nil && !strings.EqualFold(srcMAC, *wantSrc) {
		return false
	}
	return true
}

func checkMetadata(metadata []*p4v1pb.PacketMetadata, packetIO packetIO) error {
	const wantMetadataCount = 2
	if len(metadata) != wantMetadataCount {
		return fmt.Errorf("error: metadata count got %d, want %d", len(metadata), wantMetadataCount)
	}

	wantIngress := fmt.Sprint(packetIO.GetIngressPort())
	wantEgress := packetIO.GetEgressPort()

	var errs []error
	for _, md := range metadata {
		got := string(md.GetValue())
		switch id := md.GetMetadataId(); id {
		case metadataIngressPort:
			if got != wantIngress {
				errs = append(errs, fmt.Errorf("error: ingress port got %q, want %q", got, wantIngress))
			}
		case metadataEgressPort:
			if !slices.Contains(wantEgress, got) {
				errs = append(errs, fmt.Errorf("error: egress port %q not in expected set %v", got, wantEgress))
			}
		default:
			errs = append(errs, fmt.Errorf("error: unrecognized metadata id %v", id))
		}
	}
	return errors.Join(errs...)
}

func checkIPv4TTL(t *testing.T, payload []byte, wantTTL uint8) error {
	t.Helper()
	if wantTTL == 0 {
		return nil
	}
	captureTTL := decodePacket4(t, payload)
	if captureTTL != wantTTL {
		return fmt.Errorf("error: Packet in message is not matching wanted packet=IPV4 TTL, got %d, want %d", captureTTL, wantTTL)
	} else {
		t.Logf("Packet in message matches wanted packet=IPV4 TTL, got %d, want %d", captureTTL, wantTTL)
	}
	return nil
}

func decodePacket4(t *testing.T, packetData []byte) uint8 {
	t.Helper()
	packet := gopacket.NewPacket(packetData, layers.LayerTypeEthernet, gopacket.Default)
	if IPv4 := packet.Layer(layers.LayerTypeIPv4); IPv4 != nil {
		ipv4, _ := IPv4.(*layers.IPv4)
		ttl := ipv4.TTL
		return ttl
	}
	t.Errorf("error: failed to get IPv4 packet")
	return 0
}

func decodePacket(t *testing.T, packetData []byte) (string, string, layers.EthernetType) {
	t.Helper()
	packet := gopacket.NewPacket(packetData, layers.LayerTypeEthernet, gopacket.Default)
	etherHeader := packet.Layer(layers.LayerTypeEthernet)
	if etherHeader != nil {
		if header, ok := etherHeader.(*layers.Ethernet); ok {
			return header.SrcMAC.String(), header.DstMAC.String(), header.EthernetType
		}
	}
	return "", "", layers.EthernetType(0)
}

func generateConcurrentPrefixes(routeCount int) ([]string, []string, error) {
	v4Addrs, err := iputil.GenerateIPsWithStep(v4Route, routeCount, "0.0.0.1")
	if err != nil {
		return nil, nil, fmt.Errorf("GenerateIPsWithStep failed: %w", err)
	}
	v4Prefixes := make([]string, 0, len(v4Addrs))
	for _, addr := range v4Addrs {
		v4Prefixes = append(v4Prefixes, addr+v4RouteLen)
	}

	baseV6 := net.ParseIP(v6Route)
	v6Addrs, err := iputil.GenerateIPv6s(baseV6, routeCount)
	if err != nil {
		return nil, nil, fmt.Errorf("GenerateIPv6s failed: %w", err)
	}
	v6Prefixes := make([]string, 0, len(v6Addrs))
	for _, addr := range v6Addrs {
		v6Prefixes = append(v6Prefixes, addr+v6RouteLen)
	}

	return v4Prefixes, v6Prefixes, nil
}

// gribiProgrammingResult selects the expected gRIBI result based on deviation.
func gribiProgrammingResult(dut *ondatra.DUTDevice) fluent.ProgrammingResult {
	if deviations.GRIBIRIBAckOnly(dut) {
		return fluent.InstalledInRIB
	}
	return fluent.InstalledInFIB
}

// applyGRIBIBatchOp applies the specified gRIBI operation (add, replace, or delete)
// to the provided batch of entries.
func applyGRIBIBatchOp(t *testing.T, fc *fluent.GRIBIClient, op string, batch []fluent.GRIBIEntry) error {
	t.Helper()
	switch op {
	case "add":
		fc.Modify().AddEntry(t, batch...)
	case "replace":
		fc.Modify().ReplaceEntry(t, batch...)
	case "delete":
		fc.Modify().DeleteEntry(t, batch...)
	default:
		return fmt.Errorf("unsupported gRIBI op %q", op)
	}
	return nil
}

// restartGRIBIClient closes the existing gRIBI client, starts it again,
// and re-establishes leadership.
func restartGRIBIClient(t *testing.T, args *testArgs) error {
	t.Helper()
	if args.gribiC == nil {
		return fmt.Errorf("nil gRIBI client")
	}
	args.gribiC.Close(t)
	if err := args.gribiC.Start(t); err != nil {
		// Nil it so the parent cleanup does not FlushAll a closed client.
		args.gribiC = nil
		return fmt.Errorf("failed to restart gRIBI client: %w", err)
	}
	args.gribiC.BecomeLeader(t)
	return nil
}

// isRecoverableGRIBIBatchError reports whether the given error is a recoverable
// gRIBI batch error that may require restarting the gRIBI client.
func isRecoverableGRIBIBatchError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "eof") ||
		strings.Contains(msg, "deadlineexceeded") ||
		strings.Contains(msg, "context deadline exceeded") ||
		strings.Contains(msg, "transport is closing")
}

// batchParametersForGRIBI returns the batch size and batch await timeout
// based on the number of entries to be processed.
func batchParametersForGRIBI(entryCount int) (int, time.Duration) {
	if entryCount <= 2*negativeChurnRouteCount {
		return smallGRIBIBatchSize, smallGRIBIBatchAwaitTimeout
	}
	return gribiBatchSize, gribiBatchAwaitTimeout
}

// applyGRIBIBatches applies add/replace/delete entries in bounded-size Modify
// batches, awaits each batch and verifies there are no FAILED results.
// onBatchAcked, if non-nil, is called after each batch is fully acknowledged.
func applyGRIBIBatches(ctx context.Context, t *testing.T, args *testArgs, entries []fluent.GRIBIEntry, results []*client.OpResult, op string, onBatchAcked func()) error {
	t.Helper()
	if len(results) != 0 && len(results) != len(entries) {
		return fmt.Errorf("invalid gRIBI batch input: %d entries != %d expected results", len(entries), len(results))
	}
	batchSize, awaitTimeout := batchParametersForGRIBI(len(entries))
	fc := args.gribiC.Fluent(t)
	for i := 0; i < len(entries); i += batchSize {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		end := i + batchSize
		if end > len(entries) {
			end = len(entries)
		}
		batch := entries[i:end]
		prev := len(fc.Results(t))
		if err := applyGRIBIBatchOp(t, fc, op, batch); err != nil {
			return err
		}
		if err := args.gribiC.AwaitTimeout(ctx, t, awaitTimeout); err != nil {
			if !isRecoverableGRIBIBatchError(err) {
				return fmt.Errorf("%s batch [%d:%d] did not complete: %w", op, i, end, err)
			}
			t.Logf("Recoverable gRIBI batch error for %s batch [%d:%d]: %v; restarting gRIBI client and retrying once.", op, i, end, err)
			if recErr := restartGRIBIClient(t, args); recErr != nil {
				return fmt.Errorf("%s batch [%d:%d] recovery failed after %w: %v", op, i, end, err, recErr)
			}
			fc = args.gribiC.Fluent(t)
			prev = len(fc.Results(t))
			if err := applyGRIBIBatchOp(t, fc, op, batch); err != nil {
				return err
			}
			if err := args.gribiC.AwaitTimeout(ctx, t, awaitTimeout); err != nil {
				return fmt.Errorf("%s batch [%d:%d] did not complete after one recovery retry: %w", op, i, end, err)
			}
		}
		for _, r := range fc.Results(t)[prev:] {
			if r.ProgrammingResult == spb.AFTResult_FAILED || r.ProgrammingResult == spb.AFTResult_FIB_FAILED {
				return fmt.Errorf("%s batch [%d:%d] returned FAILED result: %v", op, i, end, r)
			}
		}
		if len(results) > 0 {
			acked := map[uint64]bool{}
			for _, r := range fc.Results(t)[prev:] {
				if r.OperationID != 0 {
					acked[r.OperationID] = true
				}
			}
			if len(acked) < len(batch) {
				return fmt.Errorf("%s batch [%d:%d] acknowledged %d operations, want at least %d", op, i, end, len(acked), len(batch))
			}
		}
		if onBatchAcked != nil {
			onBatchAcked()
		}
	}
	t.Logf("gRIBI batch programming completed successfully: operation=%s entries=%d", op, len(entries))
	return nil
}

func gribiRouteEntry(ni, prefix string, nhg uint64, op constants.OpType, expectedResult fluent.ProgrammingResult) (fluent.GRIBIEntry, *client.OpResult) {
	res := fluent.OperationResult().WithOperationType(op).WithProgrammingResult(expectedResult)
	if strings.Contains(prefix, ":") {
		return fluent.IPv6Entry().WithNetworkInstance(ni).WithPrefix(prefix).WithNextHopGroup(nhg).WithNextHopGroupNetworkInstance(ni),
			res.WithIPv6Operation(prefix).AsResult()
	}
	return fluent.IPv4Entry().WithNetworkInstance(ni).WithPrefix(prefix).WithNextHopGroup(nhg).WithNextHopGroupNetworkInstance(ni),
		res.WithIPv4Operation(prefix).AsResult()
}

func buildRouteOps(testArgs *testArgs, v4Prefixes, v6Prefixes []string, action string) ([]fluent.GRIBIEntry, []*client.OpResult, error) {
	const (
		v4NHGECMPA = uint64(220)
		v4NHGECMPB = uint64(221)
		v6NHGECMPA = uint64(222)
		v6NHGECMPB = uint64(223)
	)
	var opType constants.OpType
	switch action {
	case "add":
		opType = constants.Add
	case "delete":
		opType = constants.Delete
	case "replace":
		opType = constants.Replace
	default:
		return nil, nil, fmt.Errorf("unsupported gRIBI action %q", action)
	}

	expected := gribiProgrammingResult(testArgs.dut)
	total := len(v4Prefixes) + len(v6Prefixes)
	entries := make([]fluent.GRIBIEntry, 0, total)
	results := make([]*client.OpResult, 0, total)

	addRoute := func(prefix string, i int, nhgA, nhgB uint64) {
		// Even prefixes use A and odd use B; replace swaps them.
		nhg := nhgA
		if (i%2 == 1) != (action == "replace") {
			nhg = nhgB
		}
		entry, result := gribiRouteEntry(testArgs.ni, prefix, nhg, opType, expected)
		entries = append(entries, entry)
		results = append(results, result)
	}

	for i, prefix := range v4Prefixes {
		addRoute(prefix, i, v4NHGECMPA, v4NHGECMPB)
	}
	for i, prefix := range v6Prefixes {
		addRoute(prefix, i, v6NHGECMPA, v6NHGECMPB)
	}
	return entries, results, nil
}

// programConcurrentGRIBIRouteLifecycle programs the ECMP base chain and runs
// the given route actions. onBatchAcked, if non-nil, is called after every
// acknowledged Modify batch so callers can synchronise on in-flight progress.
func programConcurrentGRIBIRouteLifecycle(ctx context.Context, t *testing.T, testArgs *testArgs, v4Prefixes, v6Prefixes []string, actions []string, onBatchAcked func()) error {
	t.Helper()
	const (
		v4NHPort3  = uint64(200)
		v4NHPort4  = uint64(201)
		v6NHPort3  = uint64(202)
		v6NHPort4  = uint64(203)
		v4NHGECMPA = uint64(220)
		v4NHGECMPB = uint64(221)
		v6NHGECMPA = uint64(222)
		v6NHGECMPB = uint64(223)
	)

	expected := gribiProgrammingResult(testArgs.dut)
	var baseEntries []fluent.GRIBIEntry
	var baseResults []*client.OpResult
	addBase := func(e fluent.GRIBIEntry, r *client.OpResult) {
		baseEntries = append(baseEntries, e)
		baseResults = append(baseResults, r)
	}
	addBase(gribi.NHEntry(v4NHPort3, atePort3.IPv4, testArgs.ni, expected))
	addBase(gribi.NHEntry(v4NHPort4, atePort4.IPv4, testArgs.ni, expected))
	addBase(gribi.NHEntry(v6NHPort3, atePort3.IPv6, testArgs.ni, expected))
	addBase(gribi.NHEntry(v6NHPort4, atePort4.IPv6, testArgs.ni, expected))
	addBase(gribi.NHGEntry(v4NHGECMPA, map[uint64]uint64{v4NHPort3: 1, v4NHPort4: 1}, testArgs.ni, expected))
	addBase(gribi.NHGEntry(v4NHGECMPB, map[uint64]uint64{v4NHPort4: 1, v4NHPort3: 1}, testArgs.ni, expected))
	addBase(gribi.NHGEntry(v6NHGECMPA, map[uint64]uint64{v6NHPort3: 1, v6NHPort4: 1}, testArgs.ni, expected))
	addBase(gribi.NHGEntry(v6NHGECMPB, map[uint64]uint64{v6NHPort4: 1, v6NHPort3: 1}, testArgs.ni, expected))

	switch {
	case len(actions) > 0 && actions[0] == "replace":
		baseEntries, baseResults = nil, nil
	case len(actions) == 0 || actions[0] == "delete":
		if err := applyGRIBIBatches(ctx, t, testArgs, baseEntries, baseResults, "add", onBatchAcked); err != nil {
			return fmt.Errorf("add ECMP base entries: %w", err)
		}
		baseEntries, baseResults = nil, nil
	}

	for _, action := range actions {
		entries, results, err := buildRouteOps(testArgs, v4Prefixes, v6Prefixes, action)
		if err != nil {
			return err
		}
		if len(baseEntries) > 0 {
			entries = append(baseEntries, entries...)
			results = append(baseResults, results...)
			baseEntries, baseResults = nil, nil
		}
		if err := applyGRIBIBatches(ctx, t, testArgs, entries, results, action, onBatchAcked); err != nil {
			return fmt.Errorf("%s routes: %w", action, err)
		}
	}

	return nil
}

func waitForConcurrentAFTRouteCount(t *testing.T, dut *ondatra.DUTDevice, ni string, want int, expectedPrefixes []string, v4 bool) {
	t.Helper()
	seen := make(map[string]struct{}, want)
	expectedSet := make(map[string]struct{}, len(expectedPrefixes))
	for _, prefix := range expectedPrefixes {
		expectedSet[prefix] = struct{}{}
	}
	if v4 {
		path := gnmi.OC().NetworkInstance(ni).Afts().Ipv4EntryAny().State()
		watch := gnmi.WatchAll(t, aftOnChange(dut), path, 10*time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			entry, ok := val.Val()
			if !ok || entry == nil {
				return false
			}
			prefix := entry.GetPrefix()
			if _, ok := expectedSet[prefix]; ok {
				seen[prefix] = struct{}{}
			}
			if len(seen) >= want {
				t.Logf("concurrent IPv4 AFT count reached, got %d, want %d", len(seen), want)
				return true
			}
			return false
		})
		if _, ok := watch.Await(t); !ok {
			t.Errorf("error:concurrent IPv4 AFT count not reached, got %d, want %d", len(seen), want)
		}
		if len(seen) != want {
			t.Errorf("error: concurrent IPv4 AFT exact count mismatch, got %d, want %d", len(seen), want)
		}
	} else {
		path := gnmi.OC().NetworkInstance(ni).Afts().Ipv6EntryAny().State()
		watch := gnmi.WatchAll(t, aftOnChange(dut), path, 10*time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			entry, ok := val.Val()
			if !ok || entry == nil {
				return false
			}
			prefix := entry.GetPrefix()
			if _, ok := expectedSet[prefix]; ok {
				seen[prefix] = struct{}{}
			}
			if len(seen) >= want {
				t.Logf("concurrent IPv6 AFT count reached, got %d, want %d", len(seen), want)
				return true
			}
			return false
		})
		if _, ok := watch.Await(t); !ok {
			t.Errorf("error: concurrent IPv6 AFT count not reached, got %d, want %d", len(seen), want)
		}
		if len(seen) != want {
			t.Errorf("error: concurrent IPv6 AFT exact count mismatch, got %d, want %d", len(seen), want)
		}
	}
}

func configureConcurrentDataPlaneFlows(t *testing.T, testArgs *testArgs, prefixes []string, flowName string, v4 bool) {
	t.Helper()
	routeCount := len(prefixes)
	if routeCount > concurrentRouteCount {
		routeCount = concurrentRouteCount
	}

	flow := testArgs.otgConfig.Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	e := flow.Packet().Add().Ethernet()
	e.Src().SetValue(atePort1.MAC)
	if v4 {
		flow.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv4"}).SetRxNames([]string{atePort3.Name + ".IPv4", atePort4.Name + ".IPv4"})
		v4 := flow.Packet().Add().Ipv4()
		v4.Src().SetValue(atePort1.IPv4)
		v4.Dst().Increment().SetStart(strings.TrimSuffix(prefixes[0], "/32")).SetStep("0.0.0.1").SetCount(uint32(routeCount))
		v4.TimeToLive().SetValue(64)
	} else {
		flow.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv6"}).SetRxNames([]string{atePort3.Name + ".IPv6", atePort4.Name + ".IPv6"})
		v6 := flow.Packet().Add().Ipv6()
		v6.Src().SetValue(atePort1.IPv6)
		v6.Dst().Increment().SetStart(strings.TrimSuffix(prefixes[0], "/128")).SetStep("0:0:0:0:0:0:0:1").SetCount(uint32(routeCount))
		v6.HopLimit().SetValue(64)
	}
	flow.Size().SetFixed(frameSize)
	flow.Rate().SetPps(framePps)
	flow.Duration().FixedPackets().SetPackets(uint32(routeCount))
}

func validateConcurrentDataPlaneFlowMetrics(t *testing.T, ate *ondatra.ATEDevice, flowNames []string) {
	t.Helper()
	for _, flowName := range flowNames {
		otgutils.ExpectedTrafficLoss(t, ate.OTG(), flowName, 0, 0)
	}
}

func validateTTLDecrementAndMACRewrite(t *testing.T, ate *ondatra.ATEDevice, dpValidations []dataplaneValidation) {
	t.Helper()
	for _, dpVal := range dpValidations {
		v4DstSet := make(map[string]struct{}, len(dpVal.dstIPv4))
		v6DstSet := make(map[string]struct{}, len(dpVal.dstIPv6))

		wantSrcIPv4 := net.ParseIP(dpVal.srcIPv4)
		wantSrcIPv6 := net.ParseIP(dpVal.srcIPv6)
		if dpVal.srcIPv4 != "" && wantSrcIPv4 == nil {
			t.Fatalf("failed to parse expected IPv4 source %q", dpVal.srcIPv4)
		}
		if dpVal.srcIPv6 != "" && wantSrcIPv6 == nil {
			t.Fatalf("failed to parse expected IPv6 source %q", dpVal.srcIPv6)
		}

		for _, pfx := range dpVal.dstIPv4 {
			ip, _, err := net.ParseCIDR(pfx)
			if err != nil {
				t.Fatalf("failed to parse IPv4 prefix %q: %v", pfx, err)
			}
			ip4 := ip.To4()
			if ip4 == nil {
				t.Fatalf("prefix %q is not IPv4", pfx)
			}
			v4DstSet[ip4.String()] = struct{}{}
		}
		for _, pfx := range dpVal.dstIPv6 {
			ip, _, err := net.ParseCIDR(pfx)
			if err != nil {
				t.Fatalf("failed to parse IPv6 prefix %q: %v", pfx, err)
			}
			ip6 := ip.To16()
			if ip6 == nil || ip.To4() != nil {
				t.Fatalf("prefix %q is not IPv6", pfx)
			}
			v6DstSet[ip6.String()] = struct{}{}
		}

		wantV4 := len(v4DstSet) > 0
		wantV6 := len(v6DstSet) > 0

		packetBytes := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(dpVal.capturePort))
		if len(packetBytes) == 0 {
			t.Errorf("error: no packet data captured on port %s", dpVal.capturePort)
			continue
		}

		// Write capture to temporary pcap file for analysis
		f, err := os.CreateTemp("", ".pcap")
		if err != nil {
			t.Fatalf("Could not create temporary pcap file: %v", err)
		}
		defer os.Remove(f.Name())
		if _, err := f.Write(packetBytes); err != nil {
			t.Fatalf("Could not write packetBytes to pcap file: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("Could not close temporary pcap file: %v", err)
		}

		handle, err := pcap.OpenOffline(f.Name())
		if err != nil {
			t.Fatalf("Could not open pcap file: %v", err)
		}
		defer handle.Close()

		packetSource := gopacket.NewPacketSource(handle, handle.LinkType())
		gotV4 := !wantV4
		gotV6 := !wantV6

		for packet := range packetSource.Packets() {
			eth, ok := packet.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
			if !ok {
				continue
			}
			if !strings.EqualFold(eth.SrcMAC.String(), dpVal.srcMac) || !strings.EqualFold(eth.DstMAC.String(), dpVal.dstMac) {
				continue
			}

			if wantV4 && !gotV4 {
				if ipL := packet.Layer(layers.LayerTypeIPv4); ipL != nil {
					if ip, ok := ipL.(*layers.IPv4); ok {
						if wantSrcIPv4 != nil && ip.SrcIP.Equal(wantSrcIPv4) {
							if _, found := v4DstSet[ip.DstIP.String()]; found && ip.TTL == dpVal.expectedTTL {
								gotV4 = true
							}
						}
					}
				}
			}

			if wantV6 && !gotV6 {
				if ipL := packet.Layer(layers.LayerTypeIPv6); ipL != nil {
					if ip, ok := ipL.(*layers.IPv6); ok {
						if wantSrcIPv6 != nil && ip.SrcIP.Equal(wantSrcIPv6) {
							if _, found := v6DstSet[ip.DstIP.String()]; found && ip.HopLimit == dpVal.expectedTTL {
								gotV6 = true
							}
						}
					}
				}
			}

			if gotV4 && gotV6 {
				break
			}
		}

		if wantV4 && !gotV4 {
			t.Errorf("error: no IPv4 test packet with TTL=%d and expected MACs on port %s", dpVal.expectedTTL, dpVal.capturePort)
		}
		if wantV6 && !gotV6 {
			t.Errorf("error: no IPv6 test packet with HopLimit=%d and expected MACs on port %s", dpVal.expectedTTL, dpVal.capturePort)
		}
		if gotV4 && gotV6 {
			t.Logf("%s: ttl is decremented by 1 and Source/Destination MAC addresses are rewritten correctly by the router", dpVal.capturePort)
		}
	}
}

func enableCapture(t *testing.T, otg *otg.OTG, topo gosnappi.Config, otgPortNames []string) {
	t.Helper()
	for _, port := range otgPortNames {
		topo.Captures().Add().SetName(port).SetPortNames([]string{port}).SetFormat(gosnappi.CaptureFormat.PCAP)
	}
	otg.PushConfig(t, topo)
}

func startCapture(t *testing.T, ate *ondatra.ATEDevice) {
	t.Helper()
	otg := ate.OTG()
	cs := gosnappi.NewControlState()
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.START)
	otg.SetControlState(t, cs)
}

func stopCapture(t *testing.T, ate *ondatra.ATEDevice) {
	t.Helper()
	otg := ate.OTG()
	cs := gosnappi.NewControlState()
	cs.Port().Capture().SetState(gosnappi.StatePortCaptureState.STOP)
	otg.SetControlState(t, cs)
}

func cleanupP4RT(t *testing.T, leader *p4rt_client.P4RTClient, streamName string) {
	t.Helper()
	if leader != nil {
		leader.StreamChannelDestroy(&streamName)
		leader.ServerDisconnect()
	}
}

// reconnectP4RTLeader replaces testArgs.leader with a fresh primary client so
// that later cleanups (e.g. punt entry deletion) can still write to the DUT.
// A higher election ID is used so the new client becomes primary even if the
// DUT has not finished tearing down the previous session.
func reconnectP4RTLeader(t *testing.T, testArgs *testArgs) {
	t.Helper()
	var lastErr error
	for attempt := 1; attempt <= 5; attempt++ {
		electionID := testArgs.electionID + uint64(attempt)
		c := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
		if err := c.P4rtClientSet(testArgs.dut.RawAPIs().P4RT(t)); err != nil {
			lastErr = fmt.Errorf("could not initialize p4rt leader client: %v", err)
		} else if err := setupP4RTClient(t, c, streamNameLeader, electionID); err != nil {
			lastErr = err
			cleanupP4RT(t, c, streamNameLeader)
		} else {
			cleanupP4RT(t, testArgs.leader, streamNameLeader)
			testArgs.leader = c
			testArgs.electionID = electionID
			t.Logf("p4rt leader re-established as primary with election ID %d", electionID)
			return
		}
		t.Logf("p4rt leader reconnect attempt %d failed: %v", attempt, lastErr)
		time.Sleep(5 * time.Second)
	}
	t.Errorf("could not re-establish p4rt leader session: %v", lastErr)
}

func waitPortOperStatus(t *testing.T, dut *ondatra.DUTDevice, port string, want oc.E_Interface_OperStatus) {
	t.Helper()
	path := gnmi.OC().Interface(port).OperStatus().State()
	if got, ok := gnmi.Watch(t, dut, path, 2*time.Minute, func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		status, present := v.Val()
		return present && status == want
	}).Await(t); !ok {
		t.Fatalf("%s oper-status did not reach %v, got %v", port, want, got)
	}
}

func validateInvalidP4RTEntryRejected(t *testing.T, testArgs *testArgs) {
	t.Helper()
	err := testArgs.leader.Write(&p4v1pb.WriteRequest{
		DeviceId:   deviceID,
		ElectionId: &p4v1pb.Uint128{High: 0, Low: testArgs.electionID},
		Updates: []*p4v1pb.Update{{
			Type: p4v1pb.Update_INSERT,
			Entity: &p4v1pb.Entity{Entity: &p4v1pb.Entity_TableEntry{TableEntry: &p4v1pb.TableEntry{
				TableId: 0xFFFFFFFF,
				Action:  &p4v1pb.TableAction{Type: &p4v1pb.TableAction_Action{Action: &p4v1pb.Action{ActionId: 0xFFFFFFFF}}},
			}}},
		}},
		Atomicity: p4v1pb.WriteRequest_CONTINUE_ON_ERROR,
	})
	if err == nil {
		t.Errorf("error: invalid P4RT table entry was accepted unexpectedly")
		return
	}
	t.Logf("invalid P4RT table entry was rejected as expected: %v", err)

	st, _ := status.FromError(err)
	t.Logf("invalid entry rejected: code=%v msg=%q", st.Code(), st.Message())

	switch st.Code() {
	case codes.PermissionDenied, codes.Unavailable, codes.DeadlineExceeded, codes.Canceled:
		t.Fatalf("got %v, which is a session/transport problem, not an invalid-entry rejection: %v", st.Code(), err)
	}

	okCnt, notOKCnt, details := p4rt_client.P4RTWriteErrParse(err)
	t.Logf("write result: ok=%d not-ok=%d details=%v", okCnt, notOKCnt, details)
	if okCnt != 0 || notOKCnt != 1 {
		t.Errorf("error: want 0 accepted and 1 rejected update, got ok=%d not-ok=%d", okCnt, notOKCnt)
	}
}

func checkPacketInCounts(args *testArgs) uint64 {
	name := streamNameLeader
	if s := args.leader.StreamChannelGet(&name); s != nil {
		return uint64(s.GetPacketCounters().RxPktCntr)
	}
	return 0
}

func captureDataPlanePacket(t *testing.T, testArgs *testArgs, flowNames []string, totalPktCount ...uint64) {
	t.Helper()
	testArgs.ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv4")
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv6")

	func() {
		startCapture(t, testArgs.ate)
		defer stopCapture(t, testArgs.ate)
		testArgs.ate.OTG().StartTraffic(t)
		defer testArgs.ate.OTG().StopTraffic(t)
		if len(totalPktCount) > 0 {
			waitForFlowPacketCountWatch(t, testArgs.ate, flowNames, 10*time.Minute, totalPktCount[0])
		} else {
			waitForFlowPacketCountWatch(t, testArgs.ate, flowNames, 10*time.Minute, 0)
		}
	}()

	otgutils.LogFlowMetrics(t, testArgs.ate.OTG(), testArgs.otgConfig)
}

// toggleInterface toggles the interface.
func toggleInterface(t *testing.T, dut *ondatra.DUTDevice, intf string, isEnabled bool) {
	t.Helper()
	d := &oc.Root{}
	i := d.GetOrCreateInterface(intf)
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	i.Enabled = ygot.Bool(isEnabled)
	gnmi.Update(t, dut, gnmi.OC().Interface(intf).Config(), i)
}

func packetInDelta(testArgs *testArgs, window time.Duration) uint64 {
	before := checkPacketInCounts(testArgs)
	time.Sleep(window)
	after := checkPacketInCounts(testArgs)
	if after < before {
		return 0
	}
	return after - before
}

func verifyAFTNextHopChain(t *testing.T, dut *ondatra.DUTDevice, ni, prefix string, wantNHIPs ...string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(ni).Afts()
	var nhgID uint64
	if strings.Contains(prefix, ":") {
		nhgID = gnmi.Get(t, dut, afts.Ipv6Entry(prefix).State()).GetNextHopGroup()
	} else {
		nhgID = gnmi.Get(t, dut, afts.Ipv4Entry(prefix).State()).GetNextHopGroup()
	}
	if nhgID == 0 {
		t.Errorf("error: AFT entry %s has no next-hop-group", prefix)
		return
	}

	nhg := gnmi.Get(t, dut, afts.NextHopGroup(nhgID).State())
	if got := nhg.GetId(); got != nhgID {
		t.Errorf("error: AFT next-hop-group/state/id got %d, want %d", got, nhgID)
	}
	if got, want := len(nhg.NextHop), len(wantNHIPs); got != want {
		t.Errorf("error: AFT next-hop-group %d for %s has %d next-hops, want %d", nhgID, prefix, got, want)
		return
	}
	var gotIPs []string
	for nhIdx := range nhg.NextHop {
		nh := gnmi.Get(t, dut, afts.NextHop(nhIdx).State())
		if got := nh.GetIndex(); got != nhIdx {
			t.Errorf("error: AFT next-hop/state/index got %d, want %d", got, nhIdx)
		}
		gotIPs = append(gotIPs, nh.GetIpAddress())
	}
	want := slices.Clone(wantNHIPs)
	slices.Sort(gotIPs)
	slices.Sort(want)
	if !slices.Equal(gotIPs, want) {
		t.Errorf("error: AFT %s next-hop-group %d next-hop ip-addresses got %v, want %v", prefix, nhgID, gotIPs, want)
	} else {
		t.Logf("AFT %s: next-hop-group %d -> next-hops %v, as expected", prefix, nhgID, gotIPs)
	}
}

func TestP4RTPacketInGRIBIInteraction(t *testing.T) {
	args := &testArgs{}
	args.dut = ondatra.DUT(t, "dut")
	args.ate = ondatra.ATE(t, "ate")
	args.ni = deviations.DefaultNetworkInstance(args.dut)

	var err error
	args.v4Prefixes, args.v6Prefixes, err = generateConcurrentPrefixes(concurrentRouteCount)
	if err != nil {
		t.Fatalf("failed to generate concurrent prefixes: %v", err)
	}

	t.Log("configure dut interfaces and network instance")
	mustConfigureDUT(t, args.dut)

	t.Log("configure otg")
	args.otgConfig = configureATE(t, args.ate)
	args.ate.OTG().PushConfig(t, args.otgConfig)

	t.Log("start otg protocols")
	args.ate.OTG().StartProtocols(t)

	otgutils.WaitForARP(t, args.ate.OTG(), args.otgConfig, "IPv4")
	otgutils.WaitForARP(t, args.ate.OTG(), args.otgConfig, "IPv6")

	lldpEnabledPath := gnmi.OC().Lldp().Enabled()
	origLLDPEnabled, origLLDPConfigured := gnmi.Lookup(t, args.dut, lldpEnabledPath.Config()).Val()
	t.Cleanup(func() {
		if origLLDPConfigured {
			gnmi.Replace(t, args.dut, lldpEnabledPath.Config(), origLLDPEnabled)
			return
		}
		gnmi.Delete(t, args.dut, lldpEnabledPath.Config())
	})
	gnmi.Replace(t, args.dut, lldpEnabledPath.Config(), false)

	t.Log("validate interface operational state")
	for _, port := range []string{"port1", "port2", "port3", "port4"} {
		waitPortOperStatus(t, args.dut, args.dut.Port(t, port).Name(), oc.Interface_OperStatus_UP)
	}

	args.packetIO = []packetIO{getLLDPBaselinePacketIO(), getTracerouteParameter(t, args)}

	t.Log("configure p4rt node-id")
	configureP4RTNode(t, args.dut)

	t.Log("establish p4rt leader sessions")
	args.leader = p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
	if err := args.leader.P4rtClientSet(args.dut.RawAPIs().P4RT(t)); err != nil {
		t.Fatalf("could not initialize p4rt leader client: %v", err)
	}

	t.Cleanup(func() {
		cleanupP4RT(t, args.leader, streamNameLeader)
	})

	args.electionID = leaderElectionID
	if err := setupP4RTClient(t, args.leader, streamNameLeader, args.electionID); err != nil {
		t.Fatalf("could not setup p4rt leader client: %v", err)
	}

	if err := setPipeline(t, args.leader, args.electionID); err != nil {
		t.Fatalf("could not set pipeline with leader: %v", err)
	}

	t.Log("establish gribi client")
	args.gribiC = setupGRIBI(t, args.dut)
	t.Cleanup(func() {
		if args.gribiC != nil {
			args.gribiC.FlushAll(t)
			args.gribiC.Close(t)
			args.gribiC = nil
		}
	})
	args.gribiC.FlushAll(t)

	type testCase struct {
		Name                string
		Description         string
		flowSpecs           []flowSpec
		dataplaneValidation []dataplaneValidation
		testFunc            func(t *testing.T, testArgs *testArgs, flows []flowSpec, dpVal []dataplaneValidation)
	}

	testCases := []testCase{
		{
			Name: "3.4.1_BaselineGRIBIForwardingAndPacketIn",
			flowSpecs: []flowSpec{
				{
					flowName:   "lldp-flow",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: frameCount,
					lldpFlow:   true,
				},
				{
					flowName:   "baselineFlow",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: frameCount,
					isIPv6:     false,
					dstIP:      destinationIPv4,
					srcIP:      atePort1.IPv4,
					srcMAC:     atePort1.MAC,
				},
				{
					flowName:   "baselineFlow-v6",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: frameCount,
					isIPv6:     true,
					dstIP:      destinationIPv6,
					srcIP:      atePort1.IPv6,
					srcMAC:     atePort1.MAC,
				},
			},
			dataplaneValidation: []dataplaneValidation{
				{
					srcMac:      dutPort2.MAC,
					dstMac:      atePort2.MAC,
					expectedTTL: 63,
					srcIPv4:     atePort1.IPv4,
					dstIPv4:     []string{destinationIPv4 + "/32"},
					srcIPv6:     atePort1.IPv6,
					dstIPv6:     []string{destinationIPv6 + "/128"},
					capturePort: "port2",
				},
			},
			testFunc: testBaselinePacketIn,
		},
		{
			Name: "3.4.2_ConcurrentGRIBIAndPacketIn",
			flowSpecs: []flowSpec{
				{
					flowName:   "concurrent-lldp",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: 0,
					lldpFlow:   true,
				},
				{
					flowName:   "traceRoute",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: 0,
					traceRoute: true,
				},
			},
			dataplaneValidation: []dataplaneValidation{
				{
					srcMac:      dutPort3.MAC,
					dstMac:      atePort3.MAC,
					expectedTTL: 63,
					srcIPv4:     atePort1.IPv4,
					dstIPv4:     args.v4Prefixes,
					srcIPv6:     atePort1.IPv6,
					dstIPv6:     args.v6Prefixes,
					capturePort: "port3",
				},
				{
					srcMac:      dutPort4.MAC,
					dstMac:      atePort4.MAC,
					expectedTTL: 63,
					srcIPv4:     atePort1.IPv4,
					dstIPv4:     args.v4Prefixes,
					srcIPv6:     atePort1.IPv6,
					dstIPv6:     args.v6Prefixes,
					capturePort: "port4",
				},
			},
			testFunc: testConcurrentPacketIn,
		},
		{
			Name: "3.4.3_NegativeScenariosUnderConcurrentLoad",
			flowSpecs: []flowSpec{
				{
					flowName:   "negative-lldp",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: 0,
					lldpFlow:   true,
				},
				{
					flowName:   "negative-traceRoute",
					frameSize:  frameSize,
					framePps:   framePps,
					frameCount: 0,
					traceRoute: true,
				},
			},
			testFunc: testNegativeConcurrentScenario,
		},
	}

	if err := programPuntTableEntries(t, args.leader, args.electionID, false, true, true); err != nil {
		t.Fatalf("error when programming punt entries: %v", err)
	}
	t.Cleanup(func() {
		err := programPuntTableEntries(t, args.leader, args.electionID, true, true, true)
		if status.Code(err) == codes.PermissionDenied {
			t.Logf("punt entry delete rejected (%v); re-establishing p4rt leader and retrying", status.Convert(err).Message())
			reconnectP4RTLeader(t, args)
			err = programPuntTableEntries(t, args.leader, args.electionID, true, true, true)
		}
		if err != nil {
			t.Errorf("error when deleting punt entries: %v", err)
		}
	})

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			tc.testFunc(t, args, tc.flowSpecs, tc.dataplaneValidation)
		})
	}
}

func testBaselinePacketIn(t *testing.T, testArgs *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	t.Log("program baseline gribi route")
	programentry, results := programBaselineRoute(testArgs.dut, nhv4Index, nhgv4Index, atePort2.IPv4, destinationPrefixv4)
	testArgs.gribiC.AddEntries(t, programentry, results)
	programentry, results = programBaselineRoute(testArgs.dut, nhv6Index, nhgv6Index, atePort2.IPv6, destinationPrefixv6)
	testArgs.gribiC.AddEntries(t, programentry, results)

	for _, prefix := range []string{destinationPrefixv4, destinationPrefixv6} {
		verifyAFTPrefix(t, testArgs.dut, testArgs.ni, prefix)
	}
	verifyAFTNextHopChain(t, testArgs.dut, testArgs.ni, destinationPrefixv4, atePort2.IPv4)
	verifyAFTNextHopChain(t, testArgs.dut, testArgs.ni, destinationPrefixv6, atePort2.IPv6)

	t.Log("send baseline traffic and validate p4rt packet-in")
	testArgs.otgConfig.Flows().Clear()
	configureTrafficFlow(t, testArgs, []flowSpec{flows[0]}, testArgs.packetIO[0])
	port1InBefore := getDUTInterfaceCounter(t, testArgs.dut, "port1", true)
	pktOut := validateTrafficFlow(t, testArgs, []string{flows[0].flowName}, frameCount, trafficTimeout)

	// validate pkts received on DUT
	validateDUTInterfaceCounters(t, testArgs.dut, "port1", port1InBefore, frameCount, true)
	validatePacketIn(t, testArgs, pktOut, testArgs.packetIO[0])

	// configure baseline data plane traffic; drop the LLDP flow so
	// StartTraffic below does not replay it.
	testArgs.otgConfig.Flows().Clear()
	configureTrafficFlow(t, testArgs, flows[1:], testArgs.packetIO[0])

	// enable packet capture on the ATE
	enableCapture(t, testArgs.ate.OTG(), testArgs.otgConfig, []string{dpVal[0].capturePort})
	port2OutBefore := getDUTInterfaceCounter(t, testArgs.dut, "port2", false)
	captureDataPlanePacket(t, testArgs, []string{flows[1].flowName, flows[2].flowName}, frameCount)

	validateConcurrentDataPlaneFlowMetrics(t, testArgs.ate, []string{flows[1].flowName, flows[2].flowName})

	// validate pkts received on DUT on egress port
	validateDUTInterfaceCounters(t, testArgs.dut, "port2", port2OutBefore, frameCount*2, false)
	validateTTLDecrementAndMACRewrite(t, testArgs.ate, dpVal)
}

func testConcurrentPacketIn(t *testing.T, testArgs *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	// LLDP and IPv4 traceroute continous traffic and validate packet-in messages.
	// Start from a clean flow set so only this phase's PacketIn flows run.
	testArgs.otgConfig.Flows().Clear()
	for i, flow := range flows {
		configureTrafficFlow(t, testArgs, []flowSpec{flow}, testArgs.packetIO[i])
	}
	flowNames := []string{flows[0].flowName, flows[1].flowName}

	collector := startPacketInCollector(t, testArgs, testArgs.packetIO[0], testArgs.packetIO[1])
	flowsStopped := false
	t.Cleanup(func() {
		if !flowsStopped {
			stopFlowsAndGetOutPkts(t, testArgs.ate, flowNames)
		}
	})
	validateTrafficFlow(t, testArgs, flowNames, 0, 20*time.Second)

	// configure IPv4 and IPv6 routes
	if err := programConcurrentGRIBIRouteLifecycle(t.Context(), t, testArgs, testArgs.v4Prefixes, testArgs.v6Prefixes, []string{"add", "replace", "delete", "add"}, nil); err != nil {
		t.Errorf("failed to program concurrent gRIBI route lifecycle: %v", err)
	}

	// Validate route installation via ON_CHANGE AFT subscriptions while the
	// PacketIn load is still running: the exact 100,000 IPv4 and 100,000 IPv6
	// count must be reached before PacketIn is stopped and verified.
	verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v4Prefixes[0])
	verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v4Prefixes[concurrentRouteCount-1])
	verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v6Prefixes[0])
	verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v6Prefixes[concurrentRouteCount-1])

	waitForConcurrentAFTRouteCount(t, testArgs.dut, testArgs.ni, concurrentRouteCount, testArgs.v4Prefixes, true)
	waitForConcurrentAFTRouteCount(t, testArgs.dut, testArgs.ni, concurrentRouteCount, testArgs.v6Prefixes, false)

	// Stop PacketIn traffic before reading OutPkts so the counts are final.
	stopFlowsAndGetOutPkts(t, testArgs.ate, flowNames)
	flowsStopped = true
	collector.waitAndVerifyNoDrops(t, 2*time.Minute)

	// Even/odd prefixes use different ECMP NHGs; check one of each per family.
	for _, prefix := range []string{testArgs.v4Prefixes[0], testArgs.v4Prefixes[1]} {
		verifyAFTNextHopChain(t, testArgs.dut, testArgs.ni, prefix, atePort3.IPv4, atePort4.IPv4)
	}
	for _, prefix := range []string{testArgs.v6Prefixes[0], testArgs.v6Prefixes[1]} {
		verifyAFTNextHopChain(t, testArgs.dut, testArgs.ni, prefix, atePort3.IPv6, atePort4.IPv6)
	}

	// configure concurrent data plane flows for IPv4 and IPv6 prefixes; drop
	// the PacketIn flows so StartTraffic below does not restart them.
	testArgs.otgConfig.Flows().Clear()
	testArgs.ate.OTG().PushConfig(t, testArgs.otgConfig)
	configureConcurrentDataPlaneFlows(t, testArgs, testArgs.v4Prefixes, "concurrent-dp-v4-scale", true)
	configureConcurrentDataPlaneFlows(t, testArgs, testArgs.v6Prefixes, "concurrent-dp-v6-scale", false)

	// enable capture on all OTG ports
	enableCapture(t, testArgs.ate.OTG(), testArgs.otgConfig, []string{dpVal[0].capturePort, dpVal[1].capturePort})
	captureDataPlanePacket(t, testArgs, []string{"concurrent-dp-v4-scale", "concurrent-dp-v6-scale"}, concurrentRouteCount)

	validateConcurrentDataPlaneFlowMetrics(t, testArgs.ate, []string{"concurrent-dp-v4-scale", "concurrent-dp-v6-scale"})
	validateTTLDecrementAndMACRewrite(t, testArgs.ate, dpVal)
}

func testNegativeConcurrentScenario(t *testing.T, testArgs *testArgs, flows []flowSpec, _ []dataplaneValidation) {
	leaderStream := streamNameLeader

	verifyConcurrentRoutes := func() {
		t.Helper()
		verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v4Prefixes[0])
		verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v4Prefixes[concurrentRouteCount-1])
		verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v6Prefixes[0])
		verifyAFTPrefix(t, testArgs.dut, testArgs.ni, testArgs.v6Prefixes[concurrentRouteCount-1])
		waitForConcurrentAFTRouteCount(t, testArgs.dut, testArgs.ni, concurrentRouteCount, testArgs.v4Prefixes, true)
		waitForConcurrentAFTRouteCount(t, testArgs.dut, testArgs.ni, concurrentRouteCount, testArgs.v6Prefixes, false)
	}

	// Run only this phase's PacketIn flows, so StartTraffic below does not
	// replay the 3.4.1/3.4.2 data-plane flows.
	testArgs.otgConfig.Flows().Clear()
	for i, flow := range flows {
		configureTrafficFlow(t, testArgs, []flowSpec{flow}, testArgs.packetIO[i])
	}
	validateTrafficFlow(t, testArgs, []string{flows[0].flowName, flows[1].flowName}, 0, 20*time.Second)
	t.Cleanup(func() {
		testArgs.ate.OTG().StopTraffic(t)
	})

	t.Log("validating that an invalid P4RT entry is rejected while gRIBI remains operational")
	validateInvalidP4RTEntryRejected(t, testArgs)
	verifyConcurrentRoutes()

	// A positive delta proves the punt entries are active, so the port-down
	// check below cannot pass vacuously.
	if d := packetInDelta(testArgs, 15*time.Second); d == 0 {
		t.Fatalf("error: PacketIn did not increase before ingress port-down, want positive delta (punt entries active?)")
	} else {
		t.Logf("PacketIn increased before ingress port-down: delta=%d", d)
	}

	t.Log("validating that ingress port down suppresses PacketIn while gRIBI continues")
	port1Name := testArgs.dut.Port(t, "port1").Name()
	t.Cleanup(func() {
		toggleInterface(t, testArgs.dut, port1Name, true)
		waitPortOperStatus(t, testArgs.dut, port1Name, oc.Interface_OperStatus_UP)
	})
	toggleInterface(t, testArgs.dut, port1Name, false)
	waitPortOperStatus(t, testArgs.dut, port1Name, oc.Interface_OperStatus_DOWN)

	// Let PacketIns already in flight drain before sampling.
	time.Sleep(10 * time.Second)
	if d := packetInDelta(testArgs, 15*time.Second); d != 0 {
		t.Errorf("error: PacketIn total grew by %d while ingress port is down, want 0", d)
	} else {
		t.Log("PacketIn total unchanged while ingress port is down, as expected")
	}
	verifyConcurrentRoutes()

	toggleInterface(t, testArgs.dut, port1Name, true)
	waitPortOperStatus(t, testArgs.dut, port1Name, oc.Interface_OperStatus_UP)
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv4")
	otgutils.WaitForARP(t, testArgs.ate.OTG(), testArgs.otgConfig, "IPv6")
	testArgs.ate.OTG().StartTraffic(t)

	t.Log("validating that gRIBI session drop does not break PacketIn")
	testArgs.gribiC.Close(t)
	// Nil it so the parent cleanup does not FlushAll a closed client if a
	// check below fails before the session is re-established.
	testArgs.gribiC = nil

	if testArgs.leader.StreamChannelGet(&leaderStream) == nil {
		t.Fatalf("leader P4RT stream was lost after the gRIBI session drop")
	}
	if d := packetInDelta(testArgs, 15*time.Second); d == 0 {
		t.Errorf("error: PacketIn did not increase after the gRIBI session drop, want positive delta")
	} else {
		t.Logf("PacketIn continued after gRIBI drop: delta=%d", d)
	}

	testArgs.gribiC = setupGRIBI(t, testArgs.dut)

	t.Log("validating that P4RT session drop does not interrupt in-flight gRIBI programming")
	t.Cleanup(func() {
		reconnectP4RTLeader(t, testArgs)
	})
	var (
		wg          sync.WaitGroup
		gribiErr    = errors.New("gRIBI programming aborted")
		started     = make(chan struct{})
		startedOnce sync.Once
		done        = make(chan struct{})
	)
	markStarted := func() { startedOnce.Do(func() { close(started) }) }
	wg.Add(1)
	// Never let the goroutine outlive this test, even if a check fails fatally.
	defer wg.Wait()
	go func() {
		// Deferred so a FailNow (runtime.Goexit) inside the helpers still
		// releases waiters and reports the default "aborted" error.
		defer wg.Done()
		defer close(done)
		defer markStarted()
		// Routes already exist from 3.4.2, so replace them (swapping the ECMP
		// NHGs) to keep gRIBI busy while the P4RT session drops.
		gribiErr = programConcurrentGRIBIRouteLifecycle(t.Context(), t, testArgs, testArgs.v4Prefixes, testArgs.v6Prefixes, []string{"replace"}, markStarted)
	}()
	<-started
	testArgs.leader.StreamChannelDestroy(&leaderStream)
	testArgs.leader.ServerDisconnect()
	select {
	case <-done:
		t.Errorf("error: gRIBI programming finished before the P4RT session drop completed; scenario was not concurrent")
	default:
		t.Log("gRIBI programming still in flight after the P4RT session drop")
	}

	wg.Wait()
	if gribiErr != nil {
		t.Errorf("error: gRIBI programming during P4RT session drop failed: %v", gribiErr)
	}
	verifyConcurrentRoutes()
}
