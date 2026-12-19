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

// Package mixed_sp_wrr_traffic_test implements DP-1.10: Mixed strict priority
// and WRR traffic test.
//
// Details: https://github.com/openconfig/featureprofiles/blob/main/feature/qos/otg_tests/mixed_sp_wrr_traffic_test/README.md
//
// Topology:
//
//	ATE port 1
//	 |
//	DUT--------ATE port 3
//	 |
//	ATE port 2
package mixed_sp_wrr_traffic_test

import (
	"fmt"
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/qoscfg"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/testt"
)

const (
	// trafficDuration is how long each flow transmits.
	trafficDuration = 120 * time.Second
	// frameSize is the fixed frame size of every flow, in bytes.
	frameSize = 1000
	// fcsLen is the Ethernet FCS length, which not all DUTs count in octet counters.
	fcsLen = 4
	// tolerancePct is the allowed deviation of throughput and counters, in percent.
	tolerancePct = 3.0
	// counterSlackPkts allows for DUT-originated control-plane packets that may
	// share an egress queue with test traffic.
	counterSlackPkts = 1000
	// maxLatencyNs is the maximum latency allowed for fully forwarded flows.
	maxLatencyNs = 100000

	// schedulerName must match the policy name used by cfgplugins.NewQoSSchedulerPolicy.
	schedulerName      = "scheduler"
	ipv4ClassifierName = "dscp_based_classifier_ipv4"
	ipv6ClassifierName = "dscp_based_classifier_ipv6"

	stateTimeout        = time.Minute
	counterTimeout      = time.Minute
	flowCountersTimeout = 5 * time.Second
	ipv4PrefixLen       = 31
	ipv6PrefixLen       = 126

	// Strict priority input weights. The higher weight gives NC1 priority over
	// AF4 within the strict priority scheduler.
	strictNC1Weight = 200
	strictAF4Weight = 100
	// Strict priority input weights used with deviations.SchedulerInputWeightLimit.
	limitedStrictNC1Weight = 100
	limitedStrictAF4Weight = 99
)

var (
	intf1 = attrs.Attributes{
		Name:    "ate1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "198.51.100.1",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::2",
		IPv6Len: ipv6PrefixLen,
	}
	intf2 = attrs.Attributes{
		Name:    "ate2",
		MAC:     "02:00:01:01:01:02",
		IPv4:    "198.51.100.3",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::6",
		IPv6Len: ipv6PrefixLen,
	}
	intf3 = attrs.Attributes{
		Name:    "ate3",
		MAC:     "02:00:01:01:01:03",
		IPv4:    "198.51.100.5",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::a",
		IPv6Len: ipv6PrefixLen,
	}

	dutPort1 = attrs.Attributes{
		Desc:    "Input interface port1",
		IPv4:    "198.51.100.0",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::1",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "Input interface port2",
		IPv4:    "198.51.100.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::5",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort3 = attrs.Attributes{
		Desc:    "Output interface port3",
		IPv4:    "198.51.100.4",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8::9",
		IPv6Len: ipv6PrefixLen,
	}
)

// trafficClass describes one of the traffic classes used by this test.
type trafficClass struct {
	name      string  // Class name, e.g. "NC1". Also used as the scheduler input ID.
	dscp      uint8   // DSCP value sent by the ATE.
	dscpSet   []uint8 // DSCP values classified into this class.
	queue     string  // DUT egress queue name.
	strict    bool    // Whether the class uses a strict priority queue.
	wrrWeight uint64  // WRR weight; only used when strict is false.
}

// classLoad is the offered load and the expected throughput of one class.
type classLoad struct {
	className string
	rate1     float32 // Line rate % sent from ATE port1.
	rate2     float32 // Line rate % sent from ATE port2.
	wantPct   float64 // Expected Rx % (per flow when checked per flow, and aggregate per queue).
	// checkLatency enables the maximum latency check. It is set only for
	// strict priority classes whose queue is not saturated.
	checkLatency bool
}

// flowInfo describes one OTG flow.
type flowInfo struct {
	name  string
	class trafficClass
	load  classLoad
	rate  float32
}

// qosConfig holds the QoS configuration applied to the DUT, for verification.
type qosConfig struct {
	forwardingGroups  []cfgplugins.ForwardingGroup
	classifiers       []cfgplugins.QosClassifier
	schedulerPolicies []cfgplugins.SchedulerPolicy
	schedulerIntfs    []cfgplugins.QoSSchedulerInterface
}

// testCases are the traffic test cases from the README.
var testCases = []struct {
	id      string
	desc    string
	perFlow bool // Whether the Rx % of each flow is checked, in addition to the aggregate.
	loads   []classLoad
}{{
	id:      "DP-1.10.1",
	desc:    "Non-oversubscription traffic",
	perFlow: true,
	loads: []classLoad{
		{className: "NC1", rate1: 0.1, rate2: 0.9, wantPct: 100, checkLatency: true},
		{className: "AF4", rate1: 18, rate2: 20, wantPct: 100, checkLatency: true},
		{className: "AF3", rate1: 16, rate2: 16, wantPct: 100},
		{className: "AF2", rate1: 8, rate2: 8, wantPct: 100},
		{className: "AF1", rate1: 4, rate2: 4, wantPct: 100},
		{className: "BE0", rate1: 2, rate2: 2, wantPct: 100},
		{className: "BE1", rate1: 0.5, rate2: 0.5, wantPct: 100},
	},
}, {
	id:      "DP-1.10.2",
	desc:    "Oversubscription traffic with all WRR traffic dropped",
	perFlow: true,
	loads: []classLoad{
		{className: "NC1", rate1: 0.1, rate2: 0.9, wantPct: 100, checkLatency: true},
		// AF4 fills the rest of the egress port, so its queue is saturated.
		{className: "AF4", rate1: 50, rate2: 49, wantPct: 100},
		{className: "AF3", rate1: 20, rate2: 14, wantPct: 0},
		{className: "AF2", rate1: 14, rate2: 24, wantPct: 0},
		{className: "AF1", rate1: 12, rate2: 4, wantPct: 0},
		{className: "BE0", rate1: 1, rate2: 7, wantPct: 0},
		{className: "BE1", rate1: 1, rate2: 1, wantPct: 0},
	},
}, {
	id:      "DP-1.10.3",
	desc:    "Oversubscription traffic with half of WRR traffic dropped",
	perFlow: false,
	loads: []classLoad{
		{className: "NC1", rate1: 0.1, rate2: 0.9, wantPct: 100, checkLatency: true},
		{className: "AF4", rate1: 18, rate2: 20, wantPct: 100, checkLatency: true},
		{className: "AF3", rate1: 40, rate2: 24, wantPct: 50},
		{className: "AF2", rate1: 8, rate2: 24, wantPct: 50},
		{className: "AF1", rate1: 12, rate2: 4, wantPct: 50},
		{className: "BE0", rate1: 1, rate2: 7, wantPct: 50},
		{className: "BE1", rate1: 1, rate2: 1, wantPct: 50},
	},
}}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// trafficClasses returns the traffic classes in decreasing priority order.
func trafficClasses(t *testing.T, dut *ondatra.DUTDevice) []trafficClass {
	t.Helper()
	queues := netutil.CommonTrafficQueues(t, dut)
	return []trafficClass{
		{name: "NC1", dscp: 56, dscpSet: []uint8{48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59}, queue: queues.NC1, strict: true},
		{name: "AF4", dscp: 32, dscpSet: []uint8{32, 33, 34, 35}, queue: queues.AF4, strict: true},
		{name: "AF3", dscp: 24, dscpSet: []uint8{24, 25, 26, 27}, queue: queues.AF3, wrrWeight: 32},
		{name: "AF2", dscp: 16, dscpSet: []uint8{16, 17, 18, 19}, queue: queues.AF2, wrrWeight: 16},
		{name: "AF1", dscp: 8, dscpSet: []uint8{8, 9, 10, 11}, queue: queues.AF1, wrrWeight: 8},
		{name: "BE0", dscp: 4, dscpSet: []uint8{4, 5, 6, 7}, queue: queues.BE0, wrrWeight: 4},
		{name: "BE1", dscp: 0, dscpSet: []uint8{0, 1, 2, 3}, queue: queues.BE1, wrrWeight: 1},
	}
}

func TestMixedSPWrrTraffic(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dp3 := dut.Port(t, "port3")
	classes := trafficClasses(t, dut)

	// Remove everything this test configures when it ends, pass or fail, so the
	// DUT is left clean for later tests.
	t.Cleanup(func() { cleanupDUT(t, dut, classes) })

	configureDUTInterfaces(t, dut)
	cfg := configureQoS(t, dut, classes)
	t.Run("Verify QoS configuration", func(t *testing.T) {
		verifyQoSConfig(t, dut, cfg)
	})

	ate := ondatra.ATE(t, "ate")
	top := gosnappi.NewConfig()
	intf1.AddToOTG(top, ate.Port(t, "port1"), &dutPort1)
	intf2.AddToOTG(top, ate.Port(t, "port2"), &dutPort2)
	intf3.AddToOTG(top, ate.Port(t, "port3"), &dutPort3)

	classByName := make(map[string]trafficClass)
	for _, c := range classes {
		classByName[c.name] = c
	}

	for _, af := range []string{"IPv4", "IPv6"} {
		for _, tc := range testCases {
			t.Run(fmt.Sprintf("%s %s %s", tc.id, af, tc.desc), func(t *testing.T) {
				flows := configureFlows(top, af, tc.loads, classByName)
				ate.OTG().PushConfig(t, top)
				ate.OTG().StartProtocols(t)
				otgutils.WaitForARP(t, ate.OTG(), top, af)
				runTrafficAndVerify(t, dut, ate, top, dp3.Name(), flows, tc.perFlow)
			})
		}
	}
}

// dutPorts lists the DUT ports used by the test and their attributes.
var dutPorts = []struct {
	port  string
	attrs attrs.Attributes
}{
	{"port1", dutPort1},
	{"port2", dutPort2},
	{"port3", dutPort3},
}

// configureDUTInterfaces configures IPv4 and IPv6 addresses on the DUT ports.
// Each interface is replaced so that it starts from a clean configuration; an
// already configured port speed is kept, as some devices require it on
// breakout ports.
func configureDUTInterfaces(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	for _, p := range dutPorts {
		dp := dut.Port(t, p.port)
		intf := p.attrs.NewOCInterface(dp.Name(), dut)
		if speed := cfgplugins.ConfiguredPortSpeed(t, dut, dp.Name()); speed != oc.IfEthernet_ETHERNET_SPEED_UNSET {
			intf.GetOrCreateEthernet().SetPortSpeed(speed)
		}
		gnmi.Replace(t, dut, gnmi.OC().Interface(dp.Name()).Config(), intf)
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, dp.Name(), deviations.DefaultNetworkInstance(dut), 0)
		}
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, dp)
		}
	}
}

// configureQoS configures queues, forwarding groups, classifiers, input
// classifiers on port1 and port2, and the mixed strict priority and WRR
// scheduler policy on port3.
func configureQoS(t *testing.T, dut *ondatra.DUTDevice, classes []trafficClass) *qosConfig {
	t.Helper()
	q := (&oc.Root{}).GetOrCreateQos()
	cfg := &qosConfig{}

	// Queue IDs (used only with deviations.QOSQueueRequiresID) are assigned in
	// decreasing priority order: NC1=7 ... BE1=1.
	queueIDs := make(map[string]uint8)
	for i, c := range classes {
		queueIDs[c.queue] = uint8(len(classes) - i)
	}
	cfgplugins.CreateQueuesWithIDs(t, dut, q, queueIDs)

	for _, c := range classes {
		cfg.forwardingGroups = append(cfg.forwardingGroups, cfgplugins.ForwardingGroup{
			Desc:        "forwarding-group-" + c.name,
			QueueName:   c.queue,
			TargetGroup: "target-group-" + c.name,
		})
	}
	cfgplugins.NewQoSForwardingGroup(t, dut, q, cfg.forwardingGroups)

	for _, ct := range []struct {
		name      string
		classType oc.E_Qos_Classifier_Type
	}{
		{ipv4ClassifierName, oc.Qos_Classifier_Type_IPV4},
		{ipv6ClassifierName, oc.Qos_Classifier_Type_IPV6},
	} {
		for i, c := range classes {
			cfg.classifiers = append(cfg.classifiers, cfgplugins.QosClassifier{
				Desc:        fmt.Sprintf("%s_%s", ct.name, c.name),
				Name:        ct.name,
				ClassType:   ct.classType,
				TermID:      strconv.Itoa(len(classes) - 1 - i),
				TargetGroup: "target-group-" + c.name,
				DscpSet:     c.dscpSet,
			})
		}
	}
	q = cfgplugins.NewQoSClassifierConfiguration(t, dut, q, cfg.classifiers)

	for _, port := range []string{"port1", "port2"} {
		dp := dut.Port(t, port)
		qoscfg.SetInputClassifier(t, dut, q, dp.Name(), oc.Input_Classifier_Type_IPV4, ipv4ClassifierName)
		qoscfg.SetInputClassifier(t, dut, q, dp.Name(), oc.Input_Classifier_Type_IPV6, ipv6ClassifierName)
	}

	// NC1 and AF4 share strict priority sequence 0; the higher weight gives NC1
	// the higher priority. The WRR classes share sequence 1.
	strictWeights := map[string]uint64{"NC1": strictNC1Weight, "AF4": strictAF4Weight}
	if deviations.SchedulerInputWeightLimit(dut) {
		strictWeights = map[string]uint64{"NC1": limitedStrictNC1Weight, "AF4": limitedStrictAF4Weight}
	}
	for _, c := range classes {
		policy := cfgplugins.SchedulerPolicy{
			Desc:        "scheduler-policy-" + c.name,
			Sequence:    1,
			InputID:     c.name,
			InputType:   oc.Input_InputType_QUEUE,
			SetWeight:   true,
			Weight:      c.wrrWeight,
			QueueName:   c.queue,
			TargetGroup: "target-group-" + c.name,
		}
		if c.strict {
			policy.Sequence = 0
			policy.SetPriority = true
			policy.Priority = oc.Scheduler_Priority_STRICT
			policy.Weight = strictWeights[c.name]
		}
		cfg.schedulerPolicies = append(cfg.schedulerPolicies, policy)
	}
	q = cfgplugins.NewQoSSchedulerPolicy(t, dut, q, cfg.schedulerPolicies)

	for _, c := range classes {
		cfg.schedulerIntfs = append(cfg.schedulerIntfs, cfgplugins.QoSSchedulerInterface{
			Desc:      "output-interface-" + c.name,
			QueueName: c.queue,
			Scheduler: schedulerName,
		})
	}
	q = cfgplugins.NewQoSSchedulerInterface(t, dut, q, cfg.schedulerIntfs, "port3")

	gnmi.Replace(t, dut, gnmi.OC().Qos().Config(), q)
	return cfg
}

// verifyQoSConfig verifies the QoS state (or config, on DUTs without QoS state
// support) against the configuration applied by configureQoS.
func verifyQoSConfig(t *testing.T, dut *ondatra.DUTDevice, cfg *qosConfig) {
	t.Helper()
	cfgplugins.VerifyQoSForwardingGroups(t, dut, cfg.forwardingGroups, stateTimeout)
	cfgplugins.VerifyQoSClassifiers(t, dut, cfg.classifiers, stateTimeout)
	for _, port := range []string{"port1", "port2"} {
		dp := dut.Port(t, port)
		qoscfg.VerifyInputClassifier(t, dut, dp.Name(), oc.Input_Classifier_Type_IPV4, ipv4ClassifierName, stateTimeout)
		qoscfg.VerifyInputClassifier(t, dut, dp.Name(), oc.Input_Classifier_Type_IPV6, ipv6ClassifierName, stateTimeout)
	}
	cfgplugins.VerifyQoSSchedulerPolicy(t, dut, schedulerName, cfg.schedulerPolicies, stateTimeout)
	cfgplugins.VerifyQoSSchedulerInterface(t, dut, dut.Port(t, "port3").Name(), cfg.schedulerIntfs, stateTimeout)
}

// configureFlows replaces the flows in top with one flow per class and
// ingress ATE port, for address family af ("IPv4" or "IPv6").
func configureFlows(top gosnappi.Config, af string, loads []classLoad, classes map[string]trafficClass) []flowInfo {
	top.Flows().Clear()
	var flows []flowInfo
	for _, l := range loads {
		c := classes[l.className]
		for _, src := range []struct {
			intf attrs.Attributes
			rate float32
		}{
			{intf1, l.rate1},
			{intf2, l.rate2},
		} {
			name := fmt.Sprintf("%s-%s-%s", af, src.intf.Name, c.name)
			flow := top.Flows().Add().SetName(name)
			flow.Metrics().SetEnable(true)
			flow.Metrics().Latency().SetEnable(true).SetMode(gosnappi.FlowLatencyMetricsMode.STORE_FORWARD)
			flow.TxRx().Device().SetTxNames([]string{src.intf.Name + "." + af}).SetRxNames([]string{intf3.Name + "." + af})
			flow.Packet().Add().Ethernet().Src().SetValue(src.intf.MAC)
			switch af {
			case "IPv4":
				ip := flow.Packet().Add().Ipv4()
				ip.Src().SetValue(src.intf.IPv4)
				ip.Dst().SetValue(intf3.IPv4)
				ip.Priority().Dscp().Phb().SetValue(uint32(c.dscp))
			case "IPv6":
				ip := flow.Packet().Add().Ipv6()
				ip.Src().SetValue(src.intf.IPv6)
				ip.Dst().SetValue(intf3.IPv6)
				// The DSCP is the upper 6 bits of the traffic class.
				ip.TrafficClass().SetValue(uint32(c.dscp) << 2)
			}
			flow.Size().SetFixed(frameSize)
			flow.Rate().SetPercentage(src.rate)
			flow.Duration().FixedSeconds().SetSeconds(float32(trafficDuration.Seconds()))
			flows = append(flows, flowInfo{name: name, class: c, load: l, rate: src.rate})
		}
	}
	return flows
}

// queueStats accumulates ATE statistics for the flows of one egress queue.
type queueStats struct {
	ateTx, ateRx uint64
	offered      float64 // Sum of the line rate % of the queue's flows.
	delivered    float64 // Sum of (line rate % * Rx fraction) of the queue's flows.
	wantPct      float64
}

// runTrafficAndVerify runs the flows for trafficDuration, then verifies
// per-flow and aggregate throughput, latency and egress queue counters.
func runTrafficAndVerify(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, top gosnappi.Config, egressIntf string, flows []flowInfo, perFlow bool) {
	t.Helper()
	otg := ate.OTG()

	var queues, flowNames []string
	stats := make(map[string]*queueStats)
	for _, f := range flows {
		flowNames = append(flowNames, f.name)
		if _, ok := stats[f.class.queue]; !ok {
			queues = append(queues, f.class.queue)
			stats[f.class.queue] = &queueStats{wantPct: f.load.wantPct}
		}
	}

	before := make(map[string]qoscfg.OutputQueueCounters)
	for _, q := range queues {
		before[q] = qoscfg.AwaitOutputQueueCounters(t, dut, egressIntf, q, counterTimeout)
	}

	t.Logf("Starting traffic for %v on flows %v", trafficDuration, flowNames)
	otg.StartTraffic(t)
	otgutils.WaitForFlowsToStop(t, otg, flowNames, trafficDuration+time.Minute)
	otg.StopTraffic(t)
	otgutils.LogFlowMetrics(t, otg, top)

	for _, f := range flows {
		tx, rx := otgutils.AwaitFlowCountersStable(t, otg, f.name, flowCountersTimeout)
		if tx == 0 {
			t.Fatalf("Flow %s: TxPkts = 0, want > 0", f.name)
		}
		rxPct := float64(rx) * 100 / float64(tx)
		t.Logf("Flow %s (queue %s): tx %d, rx %d, Rx %.2f%%, want %.2f%%", f.name, f.class.queue, tx, rx, rxPct, f.load.wantPct)
		if perFlow && math.Abs(rxPct-f.load.wantPct) > tolerancePct {
			t.Errorf("Flow %s: Rx got %.2f%%, want %.2f%% +/- %.1f%%", f.name, rxPct, f.load.wantPct, tolerancePct)
		}
		if f.load.checkLatency {
			otgutils.VerifyFlowMaxLatency(t, otg, f.name, maxLatencyNs)
		}
		s := stats[f.class.queue]
		s.ateTx += tx
		s.ateRx += rx
		s.offered += float64(f.rate)
		s.delivered += float64(f.rate) * rxPct / 100
	}

	for _, q := range queues {
		s := stats[q]
		gotPct := s.delivered * 100 / s.offered
		t.Logf("Queue %s: aggregate throughput %.2f%%, want %.2f%%", q, gotPct, s.wantPct)
		if math.Abs(gotPct-s.wantPct) > tolerancePct {
			t.Errorf("Queue %s: aggregate throughput got %.2f%%, want %.2f%% +/- %.1f%%", q, gotPct, s.wantPct, tolerancePct)
		}
		verifyQueueCounters(t, dut, egressIntf, q, before[q], s.ateTx, s.ateRx)
	}
}

// verifyQueueCounters checks that the egress queue counters increased in line
// with the packets received (transmit) and lost (dropped) by the ATE.
func verifyQueueCounters(t *testing.T, dut *ondatra.DUTDevice, intf, queue string, before qoscfg.OutputQueueCounters, ateTx, ateRx uint64) {
	t.Helper()
	if got, ok := qoscfg.AwaitOutputQueueTransmitPkts(t, dut, intf, queue, before.TransmitPkts+ateRx, counterTimeout); !ok {
		t.Logf("Queue %s: transmit-pkts %d did not reach %d within %v", queue, got, before.TransmitPkts+ateRx, counterTimeout)
	}
	after := qoscfg.AwaitOutputQueueCounters(t, dut, intf, queue, counterTimeout)

	var ateDrop uint64
	if ateTx > ateRx {
		ateDrop = ateTx - ateRx
	}
	txPkts := counterDelta(t, queue, "transmit-pkts", before.TransmitPkts, after.TransmitPkts)
	txOctets := counterDelta(t, queue, "transmit-octets", before.TransmitOctets, after.TransmitOctets)
	dropPkts := counterDelta(t, queue, "dropped-pkts", before.DroppedPkts, after.DroppedPkts)
	dropOctets := counterDelta(t, queue, "dropped-octets", before.DroppedOctets, after.DroppedOctets)
	t.Logf("Queue %s: DUT transmit-pkts %d (ATE rx %d), dropped-pkts %d (ATE loss %d), transmit-octets %d, dropped-octets %d",
		queue, txPkts, ateRx, dropPkts, ateDrop, txOctets, dropOctets)

	if !withinTolerance(txPkts, ateRx) {
		t.Errorf("Queue %s: transmit-pkts got %d, want %d (+%.1f%% +%d)", queue, txPkts, ateRx, tolerancePct, counterSlackPkts)
	}
	if !deviations.DequeueDeleteNotCountedAsDrops(dut) {
		if !withinTolerance(dropPkts, ateDrop) {
			t.Errorf("Queue %s: dropped-pkts got %d, want %d (+%.1f%% +%d)", queue, dropPkts, ateDrop, tolerancePct, counterSlackPkts)
		}
		if want := ateDrop * (frameSize - fcsLen); dropOctets < want {
			t.Errorf("Queue %s: dropped-octets got %d, want >= %d", queue, dropOctets, want)
		}
	}
	if !deviations.QOSOctets(dut) {
		if want := ateRx * (frameSize - fcsLen); txOctets < want {
			t.Errorf("Queue %s: transmit-octets got %d, want >= %d", queue, txOctets, want)
		}
	}
}

// counterDelta returns after-before, or 0 (with a log message) if the counter
// decreased.
func counterDelta(t *testing.T, queue, name string, before, after uint64) uint64 {
	t.Helper()
	if after < before {
		t.Logf("Queue %s: %s decreased from %d to %d", queue, name, before, after)
		return 0
	}
	return after - before
}

// withinTolerance reports whether got is at least want and at most want plus
// tolerancePct percent plus counterSlackPkts.
func withinTolerance(got, want uint64) bool {
	return got >= want && float64(got) <= float64(want)*(1+tolerancePct/100)+counterSlackPkts
}

// cleanupDUT removes the QoS and interface configuration added by this test,
// so that the DUT is left clean for later tests. Each step is best effort: a
// failure is logged and the remaining steps still run.
func cleanupDUT(t *testing.T, dut *ondatra.DUTDevice, classes []trafficClass) {
	t.Helper()
	bestEffort := func(desc string, fn func(t testing.TB)) {
		if msg := testt.CaptureFatal(t, fn); msg != nil {
			t.Logf("Cleanup: %s failed (ignored): %s", desc, *msg)
		}
	}

	// Detach the scheduler policy from the egress port before deleting it.
	dp3 := dut.Port(t, "port3")
	bestEffort("delete QoS output interface "+dp3.Name(), func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().Qos().Interface(dp3.Name()).Config())
	})
	bestEffort("delete scheduler policy "+schedulerName, func(t testing.TB) {
		gnmi.Delete(t, dut, gnmi.OC().Qos().SchedulerPolicy(schedulerName).Config())
	})

	// Detach the input classifiers, then delete the classifiers, forwarding
	// groups and queues.
	var forwardingGroups, queues []string
	for _, c := range classes {
		forwardingGroups = append(forwardingGroups, "target-group-"+c.name)
		queues = append(queues, c.queue)
	}
	ingressPorts := []*ondatra.Port{dut.Port(t, "port1"), dut.Port(t, "port2")}
	qoscfg.CleanupQosSetup(t, dut, ingressPorts, []string{ipv4ClassifierName, ipv6ClassifierName}, forwardingGroups, queues)

	// Remove the interface addresses and descriptions set by the test.
	for _, p := range dutPorts {
		dp := dut.Port(t, p.port)
		intfPath := gnmi.OC().Interface(dp.Name())
		subintf := intfPath.Subinterface(0)
		bestEffort("delete IPv4 address on "+dp.Name(), func(t testing.TB) {
			gnmi.Delete(t, dut, subintf.Ipv4().Address(p.attrs.IPv4).Config())
		})
		bestEffort("delete IPv6 address on "+dp.Name(), func(t testing.TB) {
			gnmi.Delete(t, dut, subintf.Ipv6().Address(p.attrs.IPv6).Config())
		})
		bestEffort("delete description on "+dp.Name(), func(t testing.TB) {
			gnmi.Delete(t, dut, intfPath.Description().Config())
		})
	}
}
