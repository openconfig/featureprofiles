package ingress_police_two_rate_three_color_test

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
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	trafficRateLowMbps  = 1500
	trafficRateHighMbps = 4000
	burstSize           = 100000
	cirValue            = 1000000000
	pirValue            = 2000000000
	trafficFrameSize    = 512
	trafficDuration     = 20 * time.Second
	lossVariation       = 0.01
	schedulerName       = "group_A_2Gb"
	inputPolicerName    = "input-policer-2Gb"
	queue1              = "QUEUE_1"
	queue2              = "QUEUE_2"
	queue3              = "QUEUE_3"
	targetQueue         = queue3
	targetClass         = "class-default"
	sequenceNumber      = 1
	targetQueueID       = 2
	port1               = "port1"
	port2               = "port2"
	ipv4                = "IPv4"
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "Dut port 1",
		Name:    port1,
		IPv4:    "200.0.0.1",
		IPv4Len: 24,
		IPv6:    "2001:f:d:e::1",
		IPv6Len: 126,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "Dut port 2",
		Name:    port2,
		IPv4:    "100.0.0.1",
		IPv4Len: 24,
		IPv6:    "2001:c:d:e::1",
		IPv6Len: 126,
	}
	atePort1 = attrs.Attributes{
		Desc:    "Ate port 1",
		Name:    port1,
		MAC:     "00:01:12:00:00:01",
		IPv4:    "200.0.0.2",
		IPv4Len: 24,
		IPv6:    "2001:f:d:e::2",
		IPv6Len: 126,
	}
	atePort2 = attrs.Attributes{
		Desc:    "Ate port 2",
		Name:    port2,
		MAC:     "00:01:12:00:00:02",
		IPv4:    "100.0.0.2",
		IPv4Len: 24,
		IPv6:    "2001:c:d:e::2",
		IPv6Len: 126,
	}

	inputInterfaceName string
)

type testCase struct {
	name     string
	flowRate uint64
	lossPct  float32
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestIngressPolicerTwoRateThreeColor(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	configureDUT(t, dut)

	top := gosnappi.NewConfig()
	ap1 := ate.Port(t, port1)
	ap2 := ate.Port(t, port2)

	atePort1.AddToOTG(top, ap1, &dutPort1)
	atePort2.AddToOTG(top, ap2, &dutPort2)

	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, ate.OTG(), top, ipv4)

	testCases := []testCase{
		{name: "DP-2.5.1 Low Traffic", flowRate: trafficRateLowMbps, lossPct: 0},
		{name: "DP-2.5.2 High Traffic", flowRate: trafficRateHighMbps, lossPct: 0.5},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			runTest(t, dut, ate, top, tc)
		})
	}
}

func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	dp1 := dut.Port(t, port1)
	dp2 := dut.Port(t, port2)
	queues := []string{queue1, queue2, queue3}
	inputInterfaceName = dp1.Name()
	qosBatch := &gnmi.SetBatch{}

	t.Logf("Configuring Hardware Init")
	configureHardwareInit(t, dut)

	t.Logf("Configuring Interfaces")
	configureDUTPort(t, dut, &dutPort1, dp1)
	configureDUTPort(t, dut, &dutPort2, dp2)

	t.Logf("Configuring QOS")
	qos := new(oc.Qos)
	cfgplugins.CreateQueues(t, dut, qos, queues)
	schedulerParams := &cfgplugins.SchedulerParams{
		SchedulerName:  schedulerName,
		PolicerName:    inputPolicerName,
		InterfaceName:  inputInterfaceName,
		ClassName:      targetClass,
		CirValue:       cirValue,
		PirValue:       pirValue,
		BurstSize:      burstSize,
		QueueName:      targetQueue,
		QueueID:        targetQueueID,
		SequenceNumber: sequenceNumber,
	}

	qosPath := gnmi.OC().Qos().Config()
	gnmi.BatchUpdate(qosBatch, qosPath, qos)
	if deviations.QosTwoRateThreeColorPolicerOCUnsupported(dut) {
		t.Cleanup(func() {
			if deviations.QosSchedulerIngressPolicer(dut) {
				if dut.Vendor() == ondatra.ARISTA {
					cliConfig := fmt.Sprintf("interface %s\nno service-policy type qos input %s\n!\nno policy-map type quality-of-service %s\n!\n", inputInterfaceName, schedulerName, schedulerName)
					helpers.GnmiCLIConfig(t, dut, cliConfig)
				}
				gnmi.Delete(t, dut, gnmi.OC().Qos().Config())
				return
			}
			// Detach OC interface policy binding before deleting the CLI policy-map.
			gnmi.Delete(t, dut, gnmi.OC().Qos().Config())
			if dut.Vendor() == ondatra.ARISTA {
				cliConfig := fmt.Sprintf("no policy-map type quality-of-service %s\n!\n", schedulerName)
				helpers.GnmiCLIConfig(t, dut, cliConfig)
			}
		})
		qosBatch.Set(t, dut)
		cfgplugins.NewTwoRateThreeColorScheduler(t, dut, qosBatch, schedulerParams)
		cfgplugins.ApplyQosPolicyOnInterface(t, dut, qosBatch, schedulerParams)
		if !deviations.QosSchedulerIngressPolicer(dut) {
			qosBatch.Set(t, dut)
		}
	} else {
		cfgplugins.NewTwoRateThreeColorScheduler(t, dut, qosBatch, schedulerParams)
		cfgplugins.ApplyQosPolicyOnInterface(t, dut, qosBatch, schedulerParams)
		t.Cleanup(func() {
			gnmi.Delete(t, dut, gnmi.OC().Qos().Config())
		})
		qosBatch.Set(t, dut)
	}
}

func configureHardwareInit(t *testing.T, dut *ondatra.DUTDevice) {
	features := []cfgplugins.FeatureType{
		cfgplugins.FeatureQOSIn,
	}
	if !deviations.QosGetStatePathUnsupported(dut) {
		features = append([]cfgplugins.FeatureType{cfgplugins.FeatureNGPR}, features...)
	}
	for _, feature := range features {
		hardwareInitCfg := cfgplugins.NewDUTHardwareInit(t, dut, feature)
		if hardwareInitCfg != "" {
			cfgplugins.PushDUTHardwareInitConfig(t, dut, hardwareInitCfg)
		}
	}
}

func configureDUTPort(t *testing.T, dut *ondatra.DUTDevice, attrs *attrs.Attributes, p *ondatra.Port) {
	t.Helper()
	d := gnmi.OC()
	i := attrs.NewOCInterface(p.Name(), dut)
	gnmi.Replace(t, dut, d.Interface(p.Name()).Config(), i)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		cfgplugins.AssignToNetworkInstance(t, dut, p.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
}

func configureFlows(config *gosnappi.Config, tc testCase, flowName string) {
	(*config).Flows().Clear()
	flow := (*config).Flows().Add().SetName(flowName)
	flow.Metrics().SetEnable(true)
	flow.TxRx().Device().SetTxNames([]string{fmt.Sprintf("%s.%s", port1, ipv4)}).SetRxNames([]string{fmt.Sprintf("%s.%s", port2, ipv4)})
	flow.Size().SetFixed(trafficFrameSize)
	flow.Rate().SetMbps(tc.flowRate)
	flow.Duration().SetFixedSeconds(gosnappi.NewFlowFixedSeconds().SetSeconds(float32(trafficDuration.Seconds())))

	eth := flow.Packet().Add().Ethernet()
	eth.Src().SetValue(atePort1.MAC)

	ipv4 := flow.Packet().Add().Ipv4()
	ipv4.Src().SetValue(atePort1.IPv4)
	ipv4.Dst().SetValue(atePort2.IPv4)
}

func runTest(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice, config gosnappi.Config, tc testCase) {
	abs := func(num int) int {
		if num < 0 {
			return -num
		}
		return num
	}

	otg := ate.OTG()
	flowName := strings.ReplaceAll(tc.name, " ", "_")
	configureFlows(&config, tc, flowName)
	otg.PushConfig(t, config)

	otg.StartProtocols(t)
	otgutils.WaitForARP(t, otg, config, ipv4)

	var (
		initConformingPkts, initConformingOctets uint64
		initExceedingPkts, initExceedingOctets   uint64
		initViolatingPkts, initViolatingOctets   uint64
	)
	if !deviations.QosGetStatePathUnsupported(dut) {
		schedPath := gnmi.OC().Qos().Interface(inputInterfaceName).Input().SchedulerPolicy().Scheduler(sequenceNumber)
		if sched, present := gnmi.Lookup(t, dut, schedPath.State()).Val(); present {
			initConformingPkts = sched.GetConformingPkts()
			initConformingOctets = sched.GetConformingOctets()
			initExceedingPkts = sched.GetExceedingPkts()
			initExceedingOctets = sched.GetExceedingOctets()
			initViolatingPkts = sched.GetViolatingPkts()
			initViolatingOctets = sched.GetViolatingOctets()
		}
	}

	otg.StartTraffic(t)
	defer otg.StopTraffic(t)
	expectedOutPkts := tc.flowRate * 1000000 * uint64(trafficDuration.Seconds()) / (trafficFrameSize * 8)
	waitForTraffic(t, otg, flowName, expectedOutPkts, trafficDuration*2)
	otg.StopTraffic(t)

	otgutils.LogFlowMetrics(t, otg, config)
	otgutils.LogPortMetrics(t, otg, config)

	flowMetrics := gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flowName).State())
	sentPackets := flowMetrics.GetCounters().GetOutPkts()
	receivedPackets := flowMetrics.GetCounters().GetInPkts()

	if sentPackets == 0 {
		t.Errorf("No packets transmitted")
	}

	if receivedPackets == 0 {
		t.Errorf("No packets received")
	}
	lostPackets := abs(int(receivedPackets - sentPackets))
	switch tc.lossPct {
	case 0:
		if lostPackets != 0 {
			t.Errorf("Expected 0 lost packets, but got %d out of %d lost packets", lostPackets, sentPackets)
		}
	default:
		expectedLostPackets := int(float32(sentPackets) * tc.lossPct)
		lostPacketsVariation := int(float64(expectedLostPackets) * lossVariation)
		if lostPackets < expectedLostPackets-lostPacketsVariation || lostPackets > expectedLostPackets+lostPacketsVariation {
			t.Errorf("Expected lost packets to be within [%d, %d], but got %d", expectedLostPackets-lostPacketsVariation, expectedLostPackets+lostPacketsVariation, lostPackets)
		}
	}

	if !deviations.QosGetStatePathUnsupported(dut) {
		validateSchedulerCounters(t, dut, inputInterfaceName, tc, uint64(lostPackets), initConformingPkts, initConformingOctets, initExceedingPkts, initExceedingOctets, initViolatingPkts, initViolatingOctets)
	} else {
		t.Logf("Skipping scheduler counters validation as QosGetStatePathUnsupported is true")
	}
}

func waitForTraffic(t *testing.T, otg *otg.OTG, flowName string, expectedOutPkts uint64, timeout time.Duration) {
	outPktsPath := gnmi.OTG().Flow(flowName).Counters().OutPkts().State()
	expectedOutPktsMargin := expectedOutPkts * 95 / 100
	if _, okOut := gnmi.Watch(t, otg, outPktsPath, timeout, func(val *ygnmi.Value[uint64]) bool {
		outPkts, present := val.Val()
		return present && outPkts >= expectedOutPktsMargin
	}).Await(t); !okOut {
		t.Fatalf("Traffic for flow %s did not reach expected output packets %d within %v", flowName, expectedOutPktsMargin, timeout)
	}

	transmitPath := gnmi.OTG().Flow(flowName).Transmit().State()
	checkState := func(val *ygnmi.Value[bool]) bool {
		transmitState, present := val.Val()
		return present && !transmitState
	}
	_, ok := gnmi.Watch(t, otg, transmitPath, timeout, checkState).Await(t)

	if !ok {
		t.Errorf("Traffic for flow %s did not stop within the timeout of %d", flowName, timeout)
	} else {
		t.Logf("Traffic for flow %s has stopped", flowName)
	}
}

func validateSchedulerCounters(t *testing.T, dut *ondatra.DUTDevice, intf string, tc testCase, droppedPackets, prevConformingPkts, prevConformingOctets, prevExceedingPkts, prevExceedingOctets, prevViolatingPkts, prevViolatingOctets uint64) {
	schedPath := gnmi.OC().Qos().Interface(intf).Input().SchedulerPolicy().Scheduler(sequenceNumber)
	var (
		deltaConformingPkts, deltaConformingOctets uint64
		deltaExceedingPkts, deltaExceedingOctets   uint64
		deltaViolatingPkts, deltaViolatingOctets   uint64
		sawValidSample                             bool
	)

	_, ok := gnmi.Watch(t, dut, schedPath.State(), 45*time.Second, func(val *ygnmi.Value[*oc.Qos_Interface_Input_SchedulerPolicy_Scheduler]) bool {
		sched, present := val.Val()
		if !present || sched == nil {
			return false
		}
		if sched.ConformingPkts == nil || *sched.ConformingPkts < prevConformingPkts ||
			sched.ConformingOctets == nil || *sched.ConformingOctets < prevConformingOctets ||
			sched.ExceedingPkts == nil || *sched.ExceedingPkts < prevExceedingPkts ||
			sched.ExceedingOctets == nil || *sched.ExceedingOctets < prevExceedingOctets {
			return false
		}
		if (droppedPackets > 0 || prevViolatingPkts > 0) && (sched.ViolatingPkts == nil || *sched.ViolatingPkts < prevViolatingPkts) {
			return false
		}
		if (droppedPackets > 0 || prevViolatingOctets > 0) && (sched.ViolatingOctets == nil || *sched.ViolatingOctets < prevViolatingOctets) {
			return false
		}

		sawValidSample = true
		deltaConformingPkts = sched.GetConformingPkts() - prevConformingPkts
		deltaConformingOctets = sched.GetConformingOctets() - prevConformingOctets
		deltaExceedingPkts = sched.GetExceedingPkts() - prevExceedingPkts
		deltaExceedingOctets = sched.GetExceedingOctets() - prevExceedingOctets
		deltaViolatingPkts = sched.GetViolatingPkts() - prevViolatingPkts
		deltaViolatingOctets = sched.GetViolatingOctets() - prevViolatingOctets

		return deltaConformingPkts > 0 && deltaConformingOctets > 0 &&
			deltaExceedingPkts > 0 && deltaExceedingOctets > 0 &&
			deltaViolatingPkts == droppedPackets &&
			(droppedPackets == 0 || deltaViolatingOctets > 0)
	}).Await(t)

	if !ok && !sawValidSample {
		t.Fatalf("Scheduler counters for %s did not return valid monotonic leaves within 45s", intf)
	}

	t.Logf("Scheduler counter deltas for %s at %.1fGbps: conforming=%d pkts/%d octets, exceeding=%d pkts/%d octets, violating=%d pkts/%d octets (expected dropped=%d)",
		intf, float64(tc.flowRate)/1000.0, deltaConformingPkts, deltaConformingOctets, deltaExceedingPkts, deltaExceedingOctets, deltaViolatingPkts, deltaViolatingOctets, droppedPackets)

	if !ok {
		t.Errorf("Scheduler counters did not match expected values within 45s")
		if deltaConformingPkts == 0 || deltaConformingOctets == 0 {
			t.Errorf("Expected non-zero conforming packets and octets, got pkts=%d octets=%d", deltaConformingPkts, deltaConformingOctets)
		}
		if deltaExceedingPkts == 0 || deltaExceedingOctets == 0 {
			t.Errorf("Expected non-zero exceeding packets and octets, got pkts=%d octets=%d", deltaExceedingPkts, deltaExceedingOctets)
		}
		if deltaViolatingPkts != droppedPackets {
			t.Errorf("Expected %d violating packets, got %d", droppedPackets, deltaViolatingPkts)
		}
		if droppedPackets > 0 && deltaViolatingOctets == 0 {
			t.Errorf("Expected non-zero violating octets for %d dropped packets, got 0", droppedPackets)
		}
	}
}
