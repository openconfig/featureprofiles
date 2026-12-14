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

// Package telemetry_under_churn_test implements gNMI-1.30: gNMI Telemetry
// Performance under Dynamic Control Plane Churn.
package telemetry_under_churn_test

import (
	"context"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	dutAS       = 64496
	ateAS       = 64497
	peerGroupV4 = "BGP-PEER-GROUP-V4"
	peerGroupV6 = "BGP-PEER-GROUP-V6"
	allowPolicy = "ALLOW"

	baselineRouteCount = 100
	ipv4RouteStart     = "198.51.100.1"
	ipv6RouteStart     = "2001:db8:100::1"
	// Covering routes advertised by ATE port2 over BGP, so that prefixes
	// transiently removed by gRIBI add/delete churn still forward to port2.
	ipv4CoverAddr = "198.51.100.0"
	ipv4CoverLen  = 24
	ipv6CoverAddr = "2001:db8:100::"
	ipv6CoverLen  = 64

	nhIDv4          = 1001
	nhIDv6          = 1002
	nhgV4A          = 2001
	nhgV4B          = 2002
	nhgV6A          = 3001
	nhgV6B          = 3002
	initialNHWeight = 1

	addDeleteSubset = 10

	sampleInterval   = 10 * time.Second
	cadenceTolerance = 2500 * time.Millisecond
	tsFmt            = "15:04:05.000"
	// Longest a source timestamp may stay unchanged; matches the refresh wait in awaitCounterRefresh.
	maxStaleTimestamp = 6 * sampleInterval
	churnDuration     = 2 * time.Minute
	// Upper bounds only; the waits return as soon as the streamed samples show the condition.
	warmupTimeout = 4 * sampleInterval
	settleTimeout = 4 * sampleInterval
	// BGP/ND packets the DUT keeps counting after test traffic stops.
	settleNoisePkts = 100

	trafficPPS          = 5000
	frameSize           = 512
	counterTolerancePct = 1.0

	flowIPv4 = "flowIPv4"
	flowIPv6 = "flowIPv6"

	inUnicastLeaf  = "in-unicast-pkts"
	outUnicastLeaf = "out-unicast-pkts"
	inOctetsLeaf   = "in-octets"
	outOctetsLeaf  = "out-octets"

	operStatusTimeout = 2 * time.Minute
	bgpTimeout        = 3 * time.Minute
	aftTimeout        = 2 * time.Minute
	syncTimeout       = 2 * time.Minute
	gribiTimeout      = 2 * time.Minute
	flowStatsTimeout  = time.Minute
)

// gNMI-1.30.2 scale and churn parameters.
const (
	scaledRouteCount     = 10000
	scaledIPv4RouteStart = "198.18.0.1"
	scaledIPv6RouteStart = "2001:db8:200::1"
	scaledIPv4CoverAddr  = "198.18.0.0"
	scaledIPv4CoverLen   = 16
	scaledIPv6CoverAddr  = "2001:db8:200::"
	scaledIPv6CoverLen   = 64

	ecmpNHBaseV4 = 1101
	ecmpNHBaseV6 = 1201
	nhgV4All     = 2101
	nhgV4Alt     = 2102
	nhgV6All     = 3101
	nhgV6Alt     = 3102

	churnBatchSize     = 1000
	targetChurnRate    = 1000
	scaledGRIBITimeout = 5 * time.Minute

	// Churn legitimately skews ECMP (ALT omits port2, trimmed ALL omits port4).
	minECMPSharePct = 10.0
)

// gNMI-1.30.3 gRIBI session drop parameters.
const (
	preDropChurn    = time.Minute
	observeDuration = time.Minute
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "DUT to ATE link 1",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::1",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "DUT to ATE link 2",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:00:02:01:01:01",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::1",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort3 = attrs.Attributes{
		Desc:    "DUT to ATE link 3",
		IPv4:    "192.0.2.10",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort3 = attrs.Attributes{
		Name:    "atePort3",
		MAC:     "02:00:03:01:01:01",
		IPv4:    "192.0.2.9",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::1",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort4 = attrs.Attributes{
		Desc:    "DUT to ATE link 4",
		IPv4:    "192.0.2.14",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:4::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort4 = attrs.Attributes{
		Name:    "atePort4",
		MAC:     "02:00:04:01:01:01",
		IPv4:    "192.0.2.13",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:4::1",
		IPv6Len: ipv6PrefixLen,
	}

	// egressATEs are the ECMP next-hops of gNMI-1.30.2, in NH index order.
	egressATEs = []*attrs.Attributes{&atePort2, &atePort3, &atePort4}

	baselineCover = routeCover{v4Addr: ipv4CoverAddr, v4Len: ipv4CoverLen, v6Addr: ipv6CoverAddr, v6Len: ipv6CoverLen}
	scaledCover   = routeCover{v4Addr: scaledIPv4CoverAddr, v4Len: scaledIPv4CoverLen, v6Addr: scaledIPv6CoverAddr, v6Len: scaledIPv6CoverLen}
)

// routeCover is the pair of covering prefixes an ATE port advertises over BGP.
type routeCover struct {
	v4Addr string
	v4Len  uint32
	v6Addr string
	v6Len  uint32
}

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// TestTelemetryUnderChurn implements gNMI-1.30.
func TestTelemetryUnderChurn(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	t.Run("gNMI-1.30.1 Baseline gNMI Telemetry under gRIBI Churn (Single Link)", func(t *testing.T) {
		testBaselineTelemetryUnderChurn(t, dut, ate)
	})
	t.Run("gNMI-1.30.2 Scaled gNMI Telemetry under High gRIBI Churn (4 Links)", func(t *testing.T) {
		testScaledTelemetryUnderChurn(t, dut, ate)
	})
	t.Run("gNMI-1.30.3 Telemetry Stability during gRIBI Session Disconnect", func(t *testing.T) {
		testGRIBIDisconnect(t, dut, ate)
	})
}

func testBaselineTelemetryUnderChurn(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	ni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	t.Log("Step 1/2 - Generate DUT configuration and push it using gNMI Set REPLACE.")
	configureDUT(t, dut, []dutPortConfig{{port: p1, attr: &dutPort1}, {port: p2, attr: &dutPort2}})
	configureDUTBGP(t, dut, &atePort1, &atePort2)

	top := configureATE(t, ate)
	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	t.Cleanup(func() { ate.OTG().StopProtocols(t) })
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")

	t.Log("Step 3 - Wait for interface oper-status UP and BGP sessions ESTABLISHED.")
	awaitOperStatusUp(t, dut, p1, p2)
	awaitBGPEstablished(t, dut, atePort1.IPv4, atePort1.IPv6, atePort2.IPv4, atePort2.IPv6)

	t.Logf("Step 4 - Establish SAMPLE subscriptions (%v) for interface counters and AFTs.", sampleInterval)
	counterMon := startMonitor(t, dut, "interface-counters", counterSubscriptions(p1.Name(), p2.Name()))
	t.Cleanup(counterMon.stop)
	aftMon := startMonitor(t, dut, "afts", aftSubscriptions(ni))
	t.Cleanup(aftMon.stop)
	for _, m := range []*subscriptionMonitor{counterMon, aftMon} {
		if !m.awaitSync(syncTimeout) {
			t.Fatalf("%s subscription did not receive sync_response within %v: %v", m.name, syncTimeout, m.err())
		}
	}

	t.Logf("Step 5 - Inject %d IPv4 and %d IPv6 routes via gRIBI towards port2.", baselineRouteCount, baselineRouteCount)
	gc := newGRIBIChurner(t, dut)
	gc.programBaseline(t)

	t.Log("Step 6 - Wait for programmed prefixes to be present in the AFT.")
	awaitAFTPrefixes(t, dut, ni, aftMon, gc.v4Prefixes, gc.v6Prefixes)

	t.Log("Step 7 - Start ATE traffic from port1 to port2 matching the gRIBI routes.")
	ingress := []counterLeaf{{p1.Name(), inUnicastLeaf}}
	egress := []counterLeaf{{p2.Name(), outUnicastLeaf}}
	leaves := []counterLeaf{ingress[0], egress[0]}
	baseStart := time.Now()
	awaitCounterRefresh(t, dut, counterMon, leaves, baseStart, "baseline")
	base := snapshotCounters(t, counterMon, leaves)

	trafficStart := time.Now()
	stopTraffic := startTraffic(t, ate)
	awaitTrafficInCounters(t, counterMon, leaves, trafficStart)

	t.Logf("Step 8 - Continuous gRIBI churn for %v.", churnDuration)
	churnStart := time.Now()
	gc.churn(t, churnDuration)
	churnStop := time.Now()
	gc.verifyNoFailures(t)

	stopTraffic()
	trafficStop := time.Now()
	awaitCountersSettled(t, dut, counterMon, leaves, trafficStop)

	t.Log("Step 9 - Validate telemetry and traffic.")
	validateSubscriptionStability(t, counterMon, aftMon)
	validateAFTNextHops(t, aftMon)
	validateOnTimeDelivery(t, dut, counterMon, leaves, churnStart, churnStop)
	totalTx, totalRx := validateLossless(t, ate, top)
	validateDataAccuracy(t, counterMon, base, ingress, egress, totalTx, totalRx, trafficStop)
}

// scaledEnv is the gNMI-1.30.2 topology after Steps 1-6, shared with gNMI-1.30.3.
type scaledEnv struct {
	top        gosnappi.Config
	counterMon *subscriptionMonitor
	aftMon     *subscriptionMonitor
	gc         *ecmpChurner
}

// setupScaled runs gNMI-1.30.2 Steps 1-6; teardown is registered on t.
func setupScaled(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) *scaledEnv {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")

	t.Log("Step 1/2 - Generate DUT configuration for 4 links and push it using gNMI Set REPLACE.")
	configureDUT(t, dut, []dutPortConfig{{port: p1, attr: &dutPort1}, {port: p2, attr: &dutPort2}, {port: p3, attr: &dutPort3}, {port: p4, attr: &dutPort4}})
	configureDUTBGP(t, dut, &atePort1, &atePort2, &atePort3, &atePort4)

	top := configureATEScaled(t, ate)
	ate.OTG().PushConfig(t, top)
	ate.OTG().StartProtocols(t)
	t.Cleanup(func() { ate.OTG().StopProtocols(t) })
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv4")
	otgutils.WaitForARP(t, ate.OTG(), top, "IPv6")

	t.Log("Step 3 - Wait for interface oper-status UP and BGP sessions ESTABLISHED on all 4 links.")
	awaitOperStatusUp(t, dut, p1, p2, p3, p4)
	awaitBGPEstablished(t, dut,
		atePort1.IPv4, atePort1.IPv6, atePort2.IPv4, atePort2.IPv6,
		atePort3.IPv4, atePort3.IPv6, atePort4.IPv4, atePort4.IPv6)

	t.Logf("Step 4 - Establish SAMPLE subscriptions (%v) for interface counters and AFTs.", sampleInterval)
	counterMon := startMonitor(t, dut, "interface-counters", counterSubscriptions(p1.Name(), p2.Name(), p3.Name(), p4.Name()))
	t.Cleanup(counterMon.stop)
	aftMon := startMonitor(t, dut, "afts", aftSubscriptions(ni))
	t.Cleanup(aftMon.stop)
	for _, m := range []*subscriptionMonitor{counterMon, aftMon} {
		if !m.awaitSync(syncTimeout) {
			t.Fatalf("%s subscription did not receive sync_response within %v: %v", m.name, syncTimeout, m.err())
		}
	}

	t.Logf("Step 5 - Program %d IPv4 and %d IPv6 routes via gRIBI with ECMP across port2, port3 and port4.", scaledRouteCount, scaledRouteCount)
	gc := newECMPChurner(t, dut)
	gc.programBaseline(t)

	t.Log("Step 6 - Wait for the scaled prefixes to be present in the AFT.")
	awaitAFTPrefixes(t, dut, ni, aftMon, gc.v4Prefixes, gc.v6Prefixes)
	awaitAllAFTPrefixes(t, aftMon, gc.v4Prefixes, gc.v6Prefixes)

	return &scaledEnv{top: top, counterMon: counterMon, aftMon: aftMon, gc: gc}
}

// testScaledTelemetryUnderChurn implements gNMI-1.30.2.
func testScaledTelemetryUnderChurn(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")

	env := setupScaled(t, dut, ate)
	top, counterMon, aftMon, gc := env.top, env.counterMon, env.aftMon, env.gc

	t.Log("Step 7 - Start ATE traffic from port1 load-balanced to port2, port3 and port4.")
	ingress := []counterLeaf{{p1.Name(), inUnicastLeaf}}
	egress := []counterLeaf{{p2.Name(), outUnicastLeaf}, {p3.Name(), outUnicastLeaf}, {p4.Name(), outUnicastLeaf}}
	leaves := []counterLeaf{ingress[0], egress[0], egress[1], egress[2]}
	baseStart := time.Now()
	awaitCounterRefresh(t, dut, counterMon, leaves, baseStart, "baseline")
	base := snapshotCounters(t, counterMon, leaves)

	trafficStart := time.Now()
	stopTraffic := startTraffic(t, ate)
	awaitTrafficInCounters(t, counterMon, leaves, trafficStart)

	t.Logf("Step 8 - High-rate gRIBI ECMP churn for %v.", churnDuration)
	churnStart := time.Now()
	gc.churn(t, churnDuration)
	churnStop := time.Now()
	gc.verifyNoFailures(t)

	stopTraffic()
	trafficStop := time.Now()
	awaitCountersSettled(t, dut, counterMon, leaves, trafficStop)

	t.Log("Step 9 - Validate telemetry and traffic.")
	validateSubscriptionStability(t, counterMon, aftMon)
	validateAFTNextHops(t, aftMon)
	validateOnTimeDelivery(t, dut, counterMon, leaves, churnStart, churnStop)
	totalTx, totalRx := validateLossless(t, ate, top)
	validateDataAccuracy(t, counterMon, base, ingress, egress, totalTx, totalRx, trafficStop)
	validateECMPDistribution(t, counterMon, base, egress, trafficStop)
}

// testGRIBIDisconnect implements gNMI-1.30.3.
func testGRIBIDisconnect(t *testing.T, dut *ondatra.DUTDevice, ate *ondatra.ATEDevice) {
	ni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	p3 := dut.Port(t, "port3")
	p4 := dut.Port(t, "port4")

	t.Log("Setting up the gNMI-1.30.2 scaled topology.")
	env := setupScaled(t, dut, ate)
	top, counterMon, aftMon, gc := env.top, env.counterMon, env.aftMon, env.gc

	ingress := []counterLeaf{{p1.Name(), inUnicastLeaf}}
	egress := []counterLeaf{{p2.Name(), outUnicastLeaf}, {p3.Name(), outUnicastLeaf}, {p4.Name(), outUnicastLeaf}}
	pkts := []counterLeaf{ingress[0], egress[0], egress[1], egress[2]}
	ingressOct := []counterLeaf{{p1.Name(), inOctetsLeaf}}
	egressOct := []counterLeaf{{p2.Name(), outOctetsLeaf}, {p3.Name(), outOctetsLeaf}, {p4.Name(), outOctetsLeaf}}
	streamed := append(append(append([]counterLeaf{}, pkts...), ingressOct...), egressOct...)
	baseStart := time.Now()
	awaitCounterRefresh(t, dut, counterMon, streamed, baseStart, "baseline")
	base := snapshotCounters(t, counterMon, streamed)

	t.Logf("Step 1 - Run scaled traffic and gRIBI churn for %v, then drop the gRIBI session.", preDropChurn)
	trafficStart := time.Now()
	stopTraffic := startTraffic(t, ate)
	awaitTrafficInCounters(t, counterMon, streamed, trafficStart)
	gc.churn(t, preDropChurn)
	gc.verifyNoFailures(t)
	withdrawCoverRoutes(t, ate)
	gc.dropMidBatch(t)
	dropTime := time.Now()
	// Preserved routes outlive the dropped session; a new session's initial flush removes them.
	t.Cleanup(func() {
		newGRIBISession(t, dut, scaledGRIBITimeout)
	})

	t.Logf("Step 2 - Observe the gNMI subscriptions for %v after the gRIBI session drop.", observeDuration)
	// Deliberate observation window, not a wait for a state.
	time.Sleep(observeDuration)
	stopTraffic()
	trafficStop := time.Now()
	awaitCountersSettled(t, dut, counterMon, pkts, trafficStop)

	t.Log("Step 3 - Validate telemetry stability across the gRIBI session drop.")
	validateTelemetryIsolation(t, counterMon, aftMon)
	validateAFTNextHops(t, aftMon)
	validateOnTimeDelivery(t, dut, counterMon, streamed, dropTime, trafficStop)
	totalTx, totalRx := validateLossless(t, ate, top)
	validateDataAccuracy(t, counterMon, base, ingress, egress, totalTx, totalRx, trafficStop)
	totalTxOct, totalRxOct := flowOctets(t, ate)
	validateDataAccuracy(t, counterMon, base, ingressOct, egressOct, totalTxOct, totalRxOct, trafficStop)
	t.Log("Validating Route Persistence.")
	validateRoutePersistence(t, dut, ni, gc.v4Prefixes, gc.v6Prefixes)
}

// validateRoutePersistence opens a new AFT subscription, so only state the DUT
// holds now counts, and checks that every programmed prefix is present in it.
func validateRoutePersistence(t *testing.T, dut *ondatra.DUTDevice, ni string, v4, v6 []string) {
	t.Helper()
	mon := startMonitor(t, dut, "afts-persistence", aftSubscriptions(ni))
	t.Cleanup(mon.stop)
	if !mon.awaitSync(syncTimeout) {
		t.Fatalf("%s subscription did not receive sync_response within %v: %v", mon.name, syncTimeout, mon.err())
	}
	all := append(append([]string{}, v4...), v6...)
	if missing := mon.missingAFTPrefixes(all); len(missing) > 0 {
		t.Errorf("Route Persistence: %d of %d programmed prefixes missing from the AFT after the gRIBI session drop (first: %s)", len(missing), len(all), missing[0])
	} else {
		t.Logf("Route Persistence: all %d programmed prefixes are present in the AFT after the gRIBI session drop.", len(all))
	}
	validateAFTNextHops(t, mon)
}

// startTraffic starts the ATE traffic and returns a function that stops it at
// most once; the same function is registered as cleanup.
func startTraffic(t *testing.T, ate *ondatra.ATEDevice) (stop func()) {
	t.Helper()
	var once sync.Once
	stop = func() { once.Do(func() { ate.OTG().StopTraffic(t) }) }
	t.Cleanup(stop)
	ate.OTG().StartTraffic(t)
	return stop
}

// validateTelemetryIsolation checks the gNMI-1.30.3 Telemetry Isolation and No Sync Loss criteria.
func validateTelemetryIsolation(t *testing.T, mons ...*subscriptionMonitor) {
	t.Helper()
	t.Log("Validating Telemetry Isolation and No Sync Loss.")
	checkSubscriptionsIntact(t, "Telemetry Isolation / No Sync Loss", "by the gRIBI session drop", mons...)
}

// checkSubscriptionsIntact reports streams that errored or saw other than one sync_response.
func checkSubscriptionsIntact(t *testing.T, criterion, cause string, mons ...*subscriptionMonitor) {
	t.Helper()
	for _, m := range mons {
		if err := m.err(); err != nil {
			t.Errorf("%s: %s subscription was disrupted %s: %v", criterion, m.name, cause, err)
		}
		if got := m.syncs(); got != 1 {
			t.Errorf("%s: %s subscription received %d sync_responses, want exactly 1", criterion, m.name, got)
		}
	}
}

// dutPortConfig pairs a DUT port with the attributes configured on it.
type dutPortConfig struct {
	port *ondatra.Port
	attr *attrs.Attributes
}

// configureDUT replaces the interface configuration of the given ports, in order.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice, ports []dutPortConfig) {
	t.Helper()
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	b := &gnmi.SetBatch{}
	restore := &gnmi.SetBatch{}
	restoreNI := &gnmi.SetBatch{}
	var routedPorts []string
	for _, pc := range ports {
		p := pc.port
		intfPath := gnmi.OC().Interface(p.Name())
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			bindPath := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Interface(p.Name() + ".0")
			if orig, ok := gnmi.Lookup(t, dut, bindPath.Config()).Val(); ok {
				gnmi.BatchReplace(restoreNI, bindPath.Config(), orig)
			} else {
				gnmi.BatchDelete(restoreNI, bindPath.Config())
			}
		}
		if orig, ok := gnmi.Lookup(t, dut, intfPath.Config()).Val(); ok {
			gnmi.BatchReplace(restore, intfPath.Config(), orig)
			if hasIPAddress(orig) {
				routedPorts = append(routedPorts, p.Name())
			}
		} else {
			// Physical ports cannot be deleted; reset to a bare enabled interface.
			gnmi.BatchReplace(restore, intfPath.Config(), &oc.Interface{
				Name:    ygot.String(p.Name()),
				Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
				Enabled: ygot.Bool(true),
			})
		}
		intf := pc.attr.NewOCInterface(p.Name(), dut)
		// Some devices do not support the OpenConfig
		// IPv4 subinterface config/enabled leaf.
		if deviations.IPv4MissingEnabled(dut) {
			intf.GetOrCreateSubinterface(0).
				GetOrCreateIpv4().Enabled = nil
		}
		gnmi.BatchReplace(b, intfPath.Config(), intf)
	}
	t.Cleanup(func() {
		// The binding references subinterface 0, so it goes before the interface is replaced.
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			restoreNI.Set(t, dut)
		}
		restore.Set(t, dut)
		if !deviations.InterfaceReplaceResetsSwitchport(dut) {
			return
		}
		for _, name := range routedPorts {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("interface %s\n no switchport\n", name))
		}
	})
	b.Set(t, dut)

	for _, pc := range ports {
		p := pc.port
		// Interface REPLACE resets the port back to switchport mode.
		if deviations.InterfaceReplaceResetsSwitchport(dut) {
			helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("interface %s\n no switchport\n", p.Name()))
		}
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, p)
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			fptest.AssignToNetworkInstance(t, dut, p.Name(), deviations.DefaultNetworkInstance(dut), 0)
		}
	}
}

// hasIPAddress reports whether subinterface 0 of intf has an IPv4 or IPv6 address, i.e. the port was routed.
func hasIPAddress(intf *oc.Interface) bool {
	sub := intf.GetSubinterface(0)
	if sub == nil {
		return false
	}
	if v4 := sub.GetIpv4(); v4 != nil && len(v4.Address) > 0 {
		return true
	}
	if v6 := sub.GetIpv6(); v6 != nil && len(v6.Address) > 0 {
		return true
	}
	return false
}

// configureDUTBGP replaces the ALLOW policy and BGP configuration with eBGP
// IPv4 and IPv6 sessions towards the given ATE peers.
func configureDUTBGP(t *testing.T, dut *ondatra.DUTDevice, peers ...*attrs.Attributes) {
	t.Helper()

	if len(peers) == 0 {
		t.Fatalf("configureDUTBGP: peers list cannot be empty")
	}

	root := &oc.Root{}

	pd := root.GetOrCreateRoutingPolicy().
		GetOrCreatePolicyDefinition(allowPolicy)

	st, err := pd.AppendNewStatement("id-1")
	if err != nil {
		t.Fatalf("AppendNewStatement() failed: %v", err)
	}
	st.GetOrCreateActions().PolicyResult =
		oc.RoutingPolicy_PolicyResultType_ACCEPT_ROUTE

	ni := deviations.DefaultNetworkInstance(dut)
	bgpName := deviations.DefaultBgpInstanceName(dut)

	proto := root.GetOrCreateNetworkInstance(ni).
		GetOrCreateProtocol(
			oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP,
			bgpName,
		)

	bgp := proto.GetOrCreateBgp()
	g := bgp.GetOrCreateGlobal()
	g.As = ygot.Uint32(dutAS)
	g.RouterId = ygot.String(dutPort1.IPv4)

	g.GetOrCreateAfiSafi(
		oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
	).Enabled = ygot.Bool(true)

	g.GetOrCreateAfiSafi(
		oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
	).Enabled = ygot.Bool(true)

	for pgName, afi := range map[string]oc.E_BgpTypes_AFI_SAFI_TYPE{
		peerGroupV4: oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
		peerGroupV6: oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
	} {
		pg := bgp.GetOrCreatePeerGroup(pgName)
		pg.PeerAs = ygot.Uint32(ateAS)

		if deviations.RoutePolicyUnderAFIUnsupported(dut) {
			ap := pg.GetOrCreateApplyPolicy()
			ap.SetImportPolicy([]string{allowPolicy})
			ap.SetExportPolicy([]string{allowPolicy})
			continue
		}

		af := pg.GetOrCreateAfiSafi(afi)
		af.Enabled = ygot.Bool(true)

		ap := af.GetOrCreateApplyPolicy()
		ap.SetImportPolicy([]string{allowPolicy})
		ap.SetExportPolicy([]string{allowPolicy})
	}

	type bgpNbr struct {
		addr string
		pg   string
		afi  oc.E_BgpTypes_AFI_SAFI_TYPE
	}

	var nbrs []bgpNbr
	for _, p := range peers {
		nbrs = append(nbrs,
			bgpNbr{
				addr: p.IPv4,
				pg:   peerGroupV4,
				afi:  oc.BgpTypes_AFI_SAFI_TYPE_IPV4_UNICAST,
			},
			bgpNbr{
				addr: p.IPv6,
				pg:   peerGroupV6,
				afi:  oc.BgpTypes_AFI_SAFI_TYPE_IPV6_UNICAST,
			},
		)
	}

	for _, n := range nbrs {
		nbr := bgp.GetOrCreateNeighbor(n.addr)
		nbr.PeerAs = ygot.Uint32(ateAS)
		nbr.Enabled = ygot.Bool(true)
		nbr.PeerGroup = ygot.String(n.pg)
		nbr.GetOrCreateAfiSafi(n.afi).Enabled = ygot.Bool(true)
	}

	bgpPath := gnmi.OC().
		NetworkInstance(ni).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, bgpName)

	policyPath := gnmi.OC().
		RoutingPolicy().
		PolicyDefinition(allowPolicy)

	if !deviations.BgpConfigLookupUnsupported(dut) {
		origBGP := gnmi.Lookup(t, dut, bgpPath.Config())
		origPolicy := gnmi.Lookup(t, dut, policyPath.Config())

		t.Cleanup(func() {
			cb := &gnmi.SetBatch{}

			if v, ok := origBGP.Val(); ok {
				gnmi.BatchReplace(cb, bgpPath.Config(), v)
			} else {
				gnmi.BatchDelete(cb, bgpPath.Config())
			}

			if v, ok := origPolicy.Val(); ok {
				gnmi.BatchReplace(cb, policyPath.Config(), v)
			} else {
				gnmi.BatchDelete(cb, policyPath.Config())
			}

			cb.Set(t, dut)
		})
	} else {
		// Cleanup assumes the testbed has no pre-existing BGP
		// configuration or ALLOW policy that needs to be preserved.
		t.Cleanup(func() {
			cb := &gnmi.SetBatch{}
			gnmi.BatchDelete(cb, bgpPath.Config())
			gnmi.BatchDelete(cb, policyPath.Config())
			cb.Set(t, dut)
		})
	}

	b := &gnmi.SetBatch{}
	gnmi.BatchReplace(b, policyPath.Config(), pd)
	gnmi.BatchReplace(b, bgpPath.Config(), proto)
	b.Set(t, dut)
}

// configureATE builds the OTG config: port1/port2 devices with eBGP peers,
// covering routes advertised from port2 and IPv4/IPv6 flows port1->port2.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	d1 := atePort1.AddToOTG(top, ate.Port(t, "port1"), &dutPort1)
	d2 := atePort2.AddToOTG(top, ate.Port(t, "port2"), &dutPort2)
	addATEBGP(d1, &atePort1, &dutPort1, nil)
	addATEBGP(d2, &atePort2, &dutPort2, &baselineCover)

	v4 := addFlow(top, flowIPv4, &atePort1, "IPv4", []string{atePort2.Name + ".IPv4"})
	ip4 := v4.Packet().Add().Ipv4()
	ip4.Src().SetValue(atePort1.IPv4)
	ip4.Dst().Increment().SetStart(ipv4RouteStart).SetStep("0.0.0.1").SetCount(baselineRouteCount)

	v6 := addFlow(top, flowIPv6, &atePort1, "IPv6", []string{atePort2.Name + ".IPv6"})
	ip6 := v6.Packet().Add().Ipv6()
	ip6.Src().SetValue(atePort1.IPv6)
	ip6.Dst().Increment().SetStart(ipv6RouteStart).SetStep("::1").SetCount(baselineRouteCount)
	return top
}

// configureATEScaled builds the OTG config for gNMI-1.30.2: 4 devices with
// eBGP peers, covering routes advertised from port2-4 and IPv4/IPv6 flows
// from port1 to the scaled routes, received on port2-4.
func configureATEScaled(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	d1 := atePort1.AddToOTG(top, ate.Port(t, "port1"), &dutPort1)
	addATEBGP(d1, &atePort1, &dutPort1, nil)
	var rxV4, rxV6 []string
	for _, p := range []struct {
		id       string
		ate, dut *attrs.Attributes
	}{
		{"port2", &atePort2, &dutPort2},
		{"port3", &atePort3, &dutPort3},
		{"port4", &atePort4, &dutPort4},
	} {
		d := p.ate.AddToOTG(top, ate.Port(t, p.id), p.dut)
		addATEBGP(d, p.ate, p.dut, &scaledCover)
		rxV4 = append(rxV4, p.ate.Name+".IPv4")
		rxV6 = append(rxV6, p.ate.Name+".IPv6")
	}

	v4 := addFlow(top, flowIPv4, &atePort1, "IPv4", rxV4)
	ip4 := v4.Packet().Add().Ipv4()
	ip4.Src().SetValue(atePort1.IPv4)
	ip4.Dst().Increment().SetStart(scaledIPv4RouteStart).SetStep("0.0.0.1").SetCount(scaledRouteCount)

	v6 := addFlow(top, flowIPv6, &atePort1, "IPv6", rxV6)
	ip6 := v6.Packet().Add().Ipv6()
	ip6.Src().SetValue(atePort1.IPv6)
	ip6.Dst().Increment().SetStart(scaledIPv6RouteStart).SetStep("::1").SetCount(scaledRouteCount)
	return top
}

// withdrawCoverRoutes withdraws the covering routes of the egress ATEs so
// that forwarding after the gRIBI drop depends on the PRESERVEd gRIBI routes only.
func withdrawCoverRoutes(t *testing.T, ate *ondatra.ATEDevice) {
	t.Helper()
	var names []string
	for _, a := range egressATEs {
		names = append(names, a.Name+".BGP4.routes", a.Name+".BGP6.routes")
	}
	cs := gosnappi.NewControlState()
	cs.Protocol().Route().SetNames(names).SetState(gosnappi.StateProtocolRouteState.WITHDRAW)
	ate.OTG().SetControlState(t, cs)
	t.Log("Withdrew BGP covering routes; forwarding now relies on gRIBI routes only.")
}

// addATEBGP adds eBGP IPv4/IPv6 peers to dev; a non-nil cover is advertised.
func addATEBGP(dev gosnappi.Device, ate, dut *attrs.Attributes, cover *routeCover) {
	bgp := dev.Bgp().SetRouterId(ate.IPv4)
	v4Peer := bgp.Ipv4Interfaces().Add().SetIpv4Name(ate.Name + ".IPv4").Peers().Add().SetName(ate.Name + ".BGP4.peer")
	v4Peer.SetPeerAddress(dut.IPv4).SetAsNumber(ateAS).SetAsType(gosnappi.BgpV4PeerAsType.EBGP)
	v6Peer := bgp.Ipv6Interfaces().Add().SetIpv6Name(ate.Name + ".IPv6").Peers().Add().SetName(ate.Name + ".BGP6.peer")
	v6Peer.SetPeerAddress(dut.IPv6).SetAsNumber(ateAS).SetAsType(gosnappi.BgpV6PeerAsType.EBGP)
	if cover == nil {
		return
	}
	v4Peer.V4Routes().Add().SetName(ate.Name + ".BGP4.routes").
		SetNextHopIpv4Address(ate.IPv4).
		SetNextHopAddressType(gosnappi.BgpV4RouteRangeNextHopAddressType.IPV4).
		SetNextHopMode(gosnappi.BgpV4RouteRangeNextHopMode.MANUAL).
		Addresses().Add().SetAddress(cover.v4Addr).SetPrefix(cover.v4Len).SetCount(1)
	v6Peer.V6Routes().Add().SetName(ate.Name + ".BGP6.routes").
		SetNextHopIpv6Address(ate.IPv6).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL).
		Addresses().Add().SetAddress(cover.v6Addr).SetPrefix(cover.v6Len).SetCount(1)
}

func addFlow(top gosnappi.Config, name string, src *attrs.Attributes, family string, rx []string) gosnappi.Flow {
	f := top.Flows().Add().SetName(name)
	f.Metrics().SetEnable(true)
	f.TxRx().Device().SetTxNames([]string{src.Name + "." + family}).SetRxNames(rx)
	f.Size().SetFixed(frameSize)
	f.Rate().SetPps(trafficPPS)
	f.Duration().Continuous()
	f.Packet().Add().Ethernet().Src().SetValue(src.MAC)
	return f
}

func awaitOperStatusUp(t *testing.T, dut *ondatra.DUTDevice, ports ...*ondatra.Port) {
	t.Helper()
	for _, p := range ports {
		if _, ok := gnmi.Await(t, dut, gnmi.OC().Interface(p.Name()).OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP).Val(); !ok {
			t.Fatalf("Interface %s oper-status did not become UP within %v", p.Name(), operStatusTimeout)
		}
	}
}

func awaitBGPEstablished(t *testing.T, dut *ondatra.DUTDevice, neighbors ...string) {
	t.Helper()
	bgp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP, deviations.DefaultBgpInstanceName(dut)).Bgp()
	for _, n := range neighbors {
		if _, ok := gnmi.Await(t, dut, bgp.Neighbor(n).SessionState().State(), bgpTimeout, oc.Bgp_Neighbor_SessionState_ESTABLISHED).Val(); !ok {
			t.Fatalf("BGP neighbor %s did not reach ESTABLISHED within %v", n, bgpTimeout)
		}
	}
}

// awaitAFTPrefixes waits for the first and last prefix of each family.
func awaitAFTPrefixes(t *testing.T, dut *ondatra.DUTDevice, ni string, aftMon *subscriptionMonitor, v4, v6 []string) {
	t.Helper()
	if len(v4) == 0 || len(v6) == 0 {
		t.Fatalf("awaitAFTPrefixes: need at least one IPv4 and one IPv6 prefix, got %d IPv4 and %d IPv6", len(v4), len(v6))
	}

	if deviations.AftEntryStateWatchUnsupported(dut) {
		// Read the prefixes from the AFT SAMPLE subscription.
		awaitAFTPrefixSet(t, aftMon, []string{v4[0], v4[len(v4)-1], v6[0], v6[len(v6)-1]}, aftTimeout)
		return
	}

	// Other vendors: watch the AFT entries with ygnmi.
	afts := gnmi.OC().NetworkInstance(ni).Afts()

	for _, p := range []string{v4[0], v4[len(v4)-1]} {
		_, ok := gnmi.Watch(
			t,
			dut,
			afts.Ipv4Entry(p).State(),
			aftTimeout,
			func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
				e, present := v.Val()
				return present && e.GetPrefix() == p
			},
		).Await(t)

		if !ok {
			t.Fatalf("IPv4 prefix %s not present in AFT within %v", p, aftTimeout)
		}
	}

	for _, p := range []string{v6[0], v6[len(v6)-1]} {
		_, ok := gnmi.Watch(
			t,
			dut,
			afts.Ipv6Entry(p).State(),
			aftTimeout,
			func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
				e, present := v.Val()
				return present && e.GetPrefix() == p
			},
		).Await(t)

		if !ok {
			t.Fatalf("IPv6 prefix %s not present in AFT within %v", p, aftTimeout)
		}
	}
}

// buildPrefixes returns count consecutive host prefixes starting at start.
func buildPrefixes(t *testing.T, start string, count int) []string {
	t.Helper()
	addr, err := netip.ParseAddr(start)
	if err != nil {
		t.Fatalf("netip.ParseAddr(%q) failed: %v", start, err)
	}
	out := make([]string, 0, count)
	for range count {
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()).String())
		addr = addr.Next()
	}
	return out
}

func checkCounterDelta(t *testing.T, desc string, before, after, want uint64) {
	t.Helper()
	if after < before {
		t.Errorf("%s: counter decreased from %d to %d", desc, before, after)
		return
	}
	if want == 0 {
		t.Errorf("%s: ATE reference packet count is 0", desc)
		return
	}
	got := after - before
	diffPct := math.Abs(float64(got)-float64(want)) * 100 / float64(want)
	if diffPct > counterTolerancePct {
		t.Errorf("%s: gNMI delta %d differs from ATE count %d by %.3f%%, want <= %.1f%%", desc, got, want, diffPct, counterTolerancePct)
		return
	}
	t.Logf("%s: gNMI delta %d vs ATE count %d (diff %.3f%%)", desc, got, want, diffPct)
}

// validateCadence checks that SAMPLE updates received in [from, to] arrive one
// interval apart by both receive time and DUT timestamp, with no samples
// missing and no growing delay between the DUT timestamp and receive time.
// Receive-time checks catch a target that stalls and then bursts buffered updates.
// Intervals where the counter grew by no more than noise are checked by receive time only.
func validateCadence(t *testing.T, dut *ondatra.DUTDevice, intf string, samples []leafSample, from, to time.Time, noise uint64) {
	t.Helper()
	var window []leafSample
	var failed bool
	for _, s := range samples {
		if !s.received.Before(from) && !s.received.After(to) {
			window = append(window, s)
		}
	}
	if len(window) == 0 {
		t.Errorf("%s: no samples received in %v (telemetry starvation)", intf, to.Sub(from).Round(time.Second))
		logSampleSequence(t, intf, samples)
		return
	}
	// Gap checks catch interior misses; these catch a missing sample at either edge.
	if lead := window[0].received.Sub(from); lead > sampleInterval+cadenceTolerance {
		t.Errorf("%s: first sample arrived %v after the window start, want <= %v (telemetry starvation)", intf, lead, sampleInterval+cadenceTolerance)
		failed = true
	}
	if tail := to.Sub(window[len(window)-1].received); tail > sampleInterval+cadenceTolerance {
		t.Errorf("%s: last sample arrived %v before the window end, want <= %v (telemetry starvation)", intf, tail, sampleInterval+cadenceTolerance)
		failed = true
	}
	lastAdvance := window[0].received
	if deviations.StaleCounterTimestamp(dut) {
		t.Logf("%s: stale_counter_timestamp deviation applies: strict %v DUT timestamp cadence is not enforced; an unchanged timestamp is accepted for up to %v", intf, sampleInterval, maxStaleTimestamp)
	}
	// DUT and test clocks are unsynchronized, so drift is measured against the first sample.
	baseSkew := window[0].received.Sub(window[0].timestamp)
	for i := 1; i < len(window); i++ {
		rxGap := window[i].received.Sub(window[i-1].received)
		if rxGap < sampleInterval-cadenceTolerance || rxGap > sampleInterval+cadenceTolerance {
			t.Errorf("%s: sample notification receive time gap %v at %v, want %v +/- %v", intf, rxGap, window[i].received, sampleInterval, cadenceTolerance)
			failed = true
		}
		// With the stale_counter_timestamp deviation, SAMPLE notifications
		// arrive every 10s but can carry the same source timestamp until the
		// next counter refresh.
		if deviations.StaleCounterTimestamp(dut) {
			switch {
			case window[i].timestamp.Before(window[i-1].timestamp):
				t.Errorf("%s: DUT timestamp went backwards from %v to %v at %v", intf, window[i-1].timestamp, window[i].timestamp, window[i].received)
				failed = true
			case window[i].timestamp.After(window[i-1].timestamp):
				lastAdvance = window[i].received
			case window[i].received.Sub(lastAdvance) > maxStaleTimestamp:
				t.Errorf("%s: DUT timestamp unchanged for %v at %v, want a refresh within %v", intf, window[i].received.Sub(lastAdvance), window[i].received, maxStaleTimestamp)
				failed = true
			}
			continue
		}
		// An idle counter carries its last-change timestamp, so only receive cadence applies.
		if quiet(window, i, noise) {
			continue
		}
		tsGap := window[i].timestamp.Sub(window[i-1].timestamp)
		if tsGap < sampleInterval-cadenceTolerance || tsGap > sampleInterval+cadenceTolerance {
			t.Errorf("%s: sample DUT timestamp gap %v at %v, want %v +/- %v", intf, tsGap, window[i].received, sampleInterval, cadenceTolerance)
			failed = true
		}
		if drift := window[i].received.Sub(window[i].timestamp) - baseSkew; drift < -cadenceTolerance || drift > cadenceTolerance {
			t.Errorf("%s: receive time drifted %v from the DUT timestamp at %v, want within +/- %v", intf, drift, window[i].received, cadenceTolerance)
			failed = true
		}
	}
	if failed {
		t.Logf(
			"%s: validation window is %s - %s (received at)",
			intf,
			from.UTC().Format(tsFmt),
			to.UTC().Format(tsFmt),
		)
		logSampleSequence(t, intf, samples)
		return
	}
	t.Logf("%s: validated cadence of %d samples", intf, len(window))
}

// quiet reports whether the counter was idle across the interval ending at sample i or an adjacent one.
func quiet(w []leafSample, i int, noise uint64) bool {
	idle := func(j int) bool {
		return j >= 1 && j < len(w) && w[j].value-w[j-1].value <= noise
	}
	return idle(i-1) || idle(i) || idle(i+1)
}

// idleNoise is the per-interval growth BGP/ND chatter can add to an otherwise idle counter.
func idleNoise(leaf string) uint64 {
	if leaf == inOctetsLeaf || leaf == outOctetsLeaf {
		return settleNoisePkts * frameSize
	}
	return settleNoisePkts
}

// logSampleSequence prints every sample with DUT timestamp, receive time and value.
func logSampleSequence(t *testing.T, intf string, samples []leafSample) {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "%s sample sequence:\n  %-3s %-14s %-14s %-8s %-8s %s\n", intf, "#", "DUT timestamp", "received at", "ts gap", "rx gap", "value")
	for i, s := range samples {
		tsGap, rxGap := "-", "-"
		if i > 0 {
			tsGap = s.timestamp.Sub(samples[i-1].timestamp).Round(time.Millisecond).String()
			rxGap = s.received.Sub(samples[i-1].received).Round(time.Millisecond).String()
		}
		fmt.Fprintf(&b, "  %-3d %-14s %-14s %-8s %-8s %d\n", i+1, s.timestamp.UTC().Format(tsFmt), s.received.UTC().Format(tsFmt), tsGap, rxGap, s.value)
	}
	t.Log(b.String())
}

// counterLeaf identifies one streamed counter leaf of an interface.
type counterLeaf struct {
	intf string
	leaf string
}

// snapshotCounters returns the latest streamed sample of each leaf.
func snapshotCounters(t *testing.T, mon *subscriptionMonitor, leaves []counterLeaf) map[counterLeaf]leafSample {
	t.Helper()
	out := map[counterLeaf]leafSample{}
	for _, l := range leaves {
		s, ok := mon.latest(l.intf, l.leaf)
		if !ok {
			t.Fatalf("No baseline %s sample received for %s", l.leaf, l.intf)
		}
		out[l] = s
	}
	return out
}

func validateSubscriptionStability(t *testing.T, counterMon, aftMon *subscriptionMonitor) {
	t.Helper()
	t.Log("Validating Subscription Stability.")
	checkSubscriptionsIntact(t, "Subscription Stability", "during churn", counterMon, aftMon)
}

func validateOnTimeDelivery(t *testing.T, dut *ondatra.DUTDevice, mon *subscriptionMonitor, leaves []counterLeaf, from, to time.Time) {
	t.Helper()
	t.Log("Validating On-time Delivery.")

	for _, l := range leaves {
		validateCadence(t, dut, l.intf+" "+l.leaf, mon.samplesFor(l.intf, l.leaf), from, to, idleNoise(l.leaf))
	}
}

// validateLossless checks Tx == Rx per flow and returns the ATE totals.
func validateLossless(t *testing.T, ate *ondatra.ATEDevice, top gosnappi.Config) (totalTx, totalRx uint64) {
	t.Helper()
	t.Log("Validating lossless forwarding.")
	otgutils.LogFlowMetrics(t, ate.OTG(), top)
	for _, f := range []string{flowIPv4, flowIPv6} {
		tx, rx := otgutils.GetFlowStats(t, ate.OTG(), f, flowStatsTimeout)
		totalTx += tx
		totalRx += rx
		if tx == 0 {
			t.Errorf("Lossless Validation: flow %s transmitted no packets", f)
			continue
		}
		switch {
		case rx > tx:
			t.Errorf("Lossless Validation: flow %s rx=%d exceeds tx=%d (duplicated packets)", f, rx, tx)
		case rx < tx:
			t.Errorf("Lossless Validation: flow %s tx=%d rx=%d (loss %.4f%%)", f, tx, rx, float64(tx-rx)*100/float64(tx))
		}
	}
	return totalTx, totalRx
}

// flowOctets returns the ATE Tx and Rx octet totals of both flows.
func flowOctets(t *testing.T, ate *ondatra.ATEDevice) (tx, rx uint64) {
	t.Helper()
	for _, f := range []string{flowIPv4, flowIPv6} {
		c := gnmi.OTG().Flow(f).Counters()
		tx += gnmi.Get(t, ate.OTG(), c.OutOctets().State())
		rx += gnmi.Get(t, ate.OTG(), c.InOctets().State())
	}
	return tx, rx
}

// validateECMPDistribution checks that every egress port carried a minimum share of the egress packets.
func validateECMPDistribution(t *testing.T, mon *subscriptionMonitor, base map[counterLeaf]leafSample, egress []counterLeaf, trafficStop time.Time) {
	t.Helper()
	t.Log("Validating ECMP Distribution.")
	deltas := make([]uint64, len(egress))
	var total uint64
	for i, l := range egress {
		s, ok := mon.latest(l.intf, l.leaf)
		if !ok || !s.received.After(trafficStop) || s.value < base[l].value {
			t.Errorf("ECMP Distribution: no valid final sample for %s %s", l.intf, l.leaf)
			return
		}
		deltas[i] = s.value - base[l].value
		total += deltas[i]
	}
	if total == 0 {
		t.Errorf("ECMP Distribution: no egress packets counted")
		return
	}
	for i, l := range egress {
		pct := float64(deltas[i]) * 100 / float64(total)
		if pct < minECMPSharePct {
			t.Errorf("ECMP Distribution: %s carried %.1f%% of egress packets, want >= %.1f%%", l.intf, pct, minECMPSharePct)
			continue
		}
		t.Logf("ECMP Distribution: %s carried %.1f%% of egress packets", l.intf, pct)
	}
}

// validateDataAccuracy compares the summed ingress and egress counter deltas
// with the ATE Tx and Rx totals.
func validateDataAccuracy(t *testing.T, mon *subscriptionMonitor, base map[counterLeaf]leafSample, ingress, egress []counterLeaf, totalTx, totalRx uint64, trafficStop time.Time) {
	t.Helper()
	t.Log("Validating Data Accuracy.")
	final := map[counterLeaf]leafSample{}
	for _, l := range append(append([]counterLeaf{}, ingress...), egress...) {
		s, ok := mon.latest(l.intf, l.leaf)
		if !ok || !s.received.After(trafficStop) {
			t.Errorf("Data Accuracy: no counter sample received for %s %s after traffic stopped", l.intf, l.leaf)
			return
		}
		final[l] = s
	}
	for _, g := range []struct {
		leaves []counterLeaf
		want   uint64
	}{{ingress, totalTx}, {egress, totalRx}} {
		var names []string
		var before, after uint64
		for _, l := range g.leaves {
			names = append(names, l.intf)
			before += base[l].value
			after += final[l].value
		}
		checkCounterDelta(t, fmt.Sprintf("Data Accuracy: %s %s", strings.Join(names, "+"), g.leaves[0].leaf), before, after, g.want)
	}
}

// gribiSession is a SINGLE_PRIMARY, PRESERVE gRIBI session that is leader
// and starts from an empty RIB.
type gribiSession struct {
	c       *fluent.GRIBIClient
	ni      string
	timeout time.Duration
	stopped bool
}

func newGRIBISession(t *testing.T, dut *ondatra.DUTDevice, timeout time.Duration) *gribiSession {
	t.Helper()
	// t.Context() is canceled before Cleanup runs, but gRIBI teardown needs a live session.
	ctx := context.WithoutCancel(t.Context())
	c := fluent.NewClient()
	conn := c.Connection().WithStub(dut.RawAPIs().GRIBI(t)).
		WithRedundancyMode(fluent.ElectedPrimaryClient).
		WithPersistence().
		WithInitialElectionID(1, 0)
	if !deviations.GRIBIRIBAckOnly(dut) {
		conn.WithFIBACK()
	}
	s := &gribiSession{
		c:       c,
		ni:      deviations.GribiDefaultNetworkInstance(dut),
		timeout: timeout,
	}
	c.Start(ctx, t)
	t.Cleanup(func() { s.stop(t) })
	c.StartSending(ctx, t)
	s.await(t)
	gribi.BecomeLeader(t, c)
	t.Cleanup(func() {
		if s.stopped {
			return
		}
		if err := gribi.FlushAll(s.c); err != nil {
			t.Errorf("gRIBI FlushAll failed: %v", err)
		}
	})
	if err := gribi.FlushAll(c); err != nil {
		t.Fatalf("gRIBI FlushAll failed: %v", err)
	}
	return s
}

// stop closes the client once; dropMidBatch uses it too, so teardown skips a dead client.
func (s *gribiSession) stop(t *testing.T) {
	t.Helper()
	if s.stopped {
		return
	}
	s.stopped = true
	s.c.Stop(t)
}

func (s *gribiSession) await(t *testing.T) {
	t.Helper()
	// Detached like the session context, so this also works during Cleanup.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), s.timeout)
	defer cancel()
	if err := s.c.Await(ctx, t); err != nil {
		t.Fatalf("gRIBI Await failed: %v", err)
	}
}

func (s *gribiSession) verifyNoFailures(t *testing.T) {
	t.Helper()

	results := s.c.Results(t)
	statusCounts := make(map[string]int)

	var failed int

	for _, r := range results {
		status := r.ProgrammingResult.String()
		statusCounts[status]++

		if r.ProgrammingResult != spb.AFTResult_FAILED && r.ProgrammingResult != spb.AFTResult_FIB_FAILED {
			continue
		}
		failed++
		if failed <= 10 {
			t.Errorf("gRIBI programming failure: status=%s, result=%v", status, r)
		}
	}
	t.Logf("gRIBI programming results: total=%d, status counts=%v", len(results), statusCounts)

	if failed > 0 {
		t.Errorf("%d gRIBI operations failed", failed)
	}
}

// ecmpChurner churns the gNMI-1.30.2 scaled routes over ECMP next-hops on port2-4.
type ecmpChurner struct {
	*gribiSession
	v4Prefixes []string
	v6Prefixes []string
	blockAlt   []bool // per churnBatchSize prefix block: routed via the ALT NHG
	trimmed    bool   // ALL NHG currently without its last member
}

func newECMPChurner(t *testing.T, dut *ondatra.DUTDevice) *ecmpChurner {
	t.Helper()
	return &ecmpChurner{
		gribiSession: newGRIBISession(t, dut, scaledGRIBITimeout),
		v4Prefixes:   buildPrefixes(t, scaledIPv4RouteStart, scaledRouteCount),
		v6Prefixes:   buildPrefixes(t, scaledIPv6RouteStart, scaledRouteCount),
		blockAlt:     make([]bool, scaledRouteCount/churnBatchSize),
	}
}

func (ec *ecmpChurner) nhEntries() []fluent.GRIBIEntry {
	var es []fluent.GRIBIEntry
	for i, a := range egressATEs {
		es = append(es,
			fluent.NextHopEntry().WithNetworkInstance(ec.ni).WithIndex(ecmpNHBaseV4+uint64(i)).WithIPAddress(a.IPv4),
			fluent.NextHopEntry().WithNetworkInstance(ec.ni).WithIndex(ecmpNHBaseV6+uint64(i)).WithIPAddress(a.IPv6))
	}
	return es
}

// nhgEntries returns, per family, ALL = {p2,p3,p4} (or {p2,p3} when trimmed)
// and ALT = {p3,p4}.
func (ec *ecmpChurner) nhgEntries() []fluent.GRIBIEntry {
	allMembers := len(egressATEs)
	if ec.trimmed {
		allMembers--
	}
	var es []fluent.GRIBIEntry
	for _, f := range []struct{ all, alt, nhBase uint64 }{
		{nhgV4All, nhgV4Alt, ecmpNHBaseV4},
		{nhgV6All, nhgV6Alt, ecmpNHBaseV6},
	} {
		all := fluent.NextHopGroupEntry().WithNetworkInstance(ec.ni).WithID(f.all)
		for i := 0; i < allMembers; i++ {
			all.AddNextHop(f.nhBase+uint64(i), 1)
		}
		alt := fluent.NextHopGroupEntry().WithNetworkInstance(ec.ni).WithID(f.alt)
		for i := 1; i < len(egressATEs); i++ {
			alt.AddNextHop(f.nhBase+uint64(i), 1)
		}
		es = append(es, all, alt)
	}
	return es
}

// blockEntries returns the IPv4 and IPv6 entries of prefix block b.
func (ec *ecmpChurner) blockEntries(b int) []fluent.GRIBIEntry {
	v4NHG, v6NHG := uint64(nhgV4All), uint64(nhgV6All)
	if ec.blockAlt[b] {
		v4NHG, v6NHG = nhgV4Alt, nhgV6Alt
	}
	lo, hi := b*churnBatchSize, (b+1)*churnBatchSize
	var es []fluent.GRIBIEntry
	for _, p := range ec.v4Prefixes[lo:hi] {
		es = append(es, fluent.IPv4Entry().WithNetworkInstance(ec.ni).WithPrefix(p).
			WithNextHopGroup(v4NHG).WithNextHopGroupNetworkInstance(ec.ni))
	}
	for _, p := range ec.v6Prefixes[lo:hi] {
		es = append(es, fluent.IPv6Entry().WithNetworkInstance(ec.ni).WithPrefix(p).
			WithNextHopGroup(v6NHG).WithNextHopGroupNetworkInstance(ec.ni))
	}
	return es
}

// programBaseline installs the ECMP next-hops, NHGs and all prefix blocks.
func (ec *ecmpChurner) programBaseline(t *testing.T) {
	t.Helper()
	// A next-hop alone is not FIB-acked until an NHG references it, so install them together.
	ec.c.Modify().AddEntry(t, append(ec.nhEntries(), ec.nhgEntries()...)...)
	ec.await(t)
	for b := range ec.blockAlt {
		ec.c.Modify().AddEntry(t, ec.blockEntries(b)...)
		ec.await(t)
	}
	ec.verifyNoFailures(t)
}

// churn rotates NHG reassignment of a prefix block, ECMP member removal and
// re-add, and delete/re-add of a prefix block until d elapses.
func (ec *ecmpChurner) churn(t *testing.T, d time.Duration) {
	t.Helper()
	ops := map[string]int{}
	var entries, b int
	start := time.Now()
	for i := 0; time.Since(start) < d; i++ {
		switch i % 3 {
		case 0:
			ec.blockAlt[b] = !ec.blockAlt[b]
			es := ec.blockEntries(b)
			ec.c.Modify().AddEntry(t, es...)
			ec.await(t)
			entries += len(es)
			b = (b + 1) % len(ec.blockAlt)
			ops["nhg-shift"]++
		case 1:
			ec.trimmed = !ec.trimmed
			es := ec.nhgEntries()
			ec.c.Modify().AddEntry(t, es...)
			ec.await(t)
			entries += len(es)
			ops["nhg-member"]++
		case 2:
			es := ec.blockEntries(b)
			ec.c.Modify().DeleteEntry(t, es...)
			ec.await(t)
			ec.c.Modify().AddEntry(t, es...)
			ec.await(t)
			entries += 2 * len(es)
			b = (b + 1) % len(ec.blockAlt)
			ops["add-delete"]++
		}
	}
	elapsed := time.Since(start)
	rate := float64(entries) / elapsed.Seconds()
	t.Logf("gRIBI churn completed: %v, %d entry operations in %v (%.0f ops/s, target %d ops/s)",
		ops, entries, elapsed.Round(time.Second), rate, targetChurnRate)
	if rate < targetChurnRate {
		t.Errorf("gRIBI churn rate %.0f ops/s is below the target %d ops/s", rate, targetChurnRate)
	}
}

// dropMidBatch queues unacknowledged NHG shifts for every block and an ECMP
// member change, then closes the connection without awaiting or flushing,
// simulating a gRIBI controller crash under load. Replaces only, so no route gap.
func (ec *ecmpChurner) dropMidBatch(t *testing.T) {
	t.Helper()
	for b := range ec.blockAlt {
		ec.blockAlt[b] = !ec.blockAlt[b]
		ec.c.Modify().AddEntry(t, ec.blockEntries(b)...)
	}
	ec.trimmed = !ec.trimmed
	ec.c.Modify().AddEntry(t, ec.nhgEntries()...)
	ec.stop(t)
	t.Log("gRIBI session dropped with unacknowledged batches in flight and no flush.")
}

// gribiChurner churns the gNMI-1.30.1 baseline routes over a single next-hop on port2.
type gribiChurner struct {
	*gribiSession
	v4Prefixes []string
	v6Prefixes []string
	v4NHG      uint64
	v6NHG      uint64
	weight     uint64
}

func newGRIBIChurner(t *testing.T, dut *ondatra.DUTDevice) *gribiChurner {
	t.Helper()
	return &gribiChurner{
		gribiSession: newGRIBISession(t, dut, gribiTimeout),
		v4Prefixes:   buildPrefixes(t, ipv4RouteStart, baselineRouteCount),
		v6Prefixes:   buildPrefixes(t, ipv6RouteStart, baselineRouteCount),
		v4NHG:        nhgV4A,
		v6NHG:        nhgV6A,
		weight:       initialNHWeight,
	}
}

func (gc *gribiChurner) nhgEntries() []fluent.GRIBIEntry {
	var es []fluent.GRIBIEntry
	for _, n := range []struct{ nhg, nh uint64 }{
		{nhgV4A, nhIDv4}, {nhgV4B, nhIDv4}, {nhgV6A, nhIDv6}, {nhgV6B, nhIDv6},
	} {
		es = append(es, fluent.NextHopGroupEntry().WithNetworkInstance(gc.ni).WithID(n.nhg).AddNextHop(n.nh, gc.weight))
	}
	return es
}

func (gc *gribiChurner) routeEntries(v4, v6 []string) []fluent.GRIBIEntry {
	var es []fluent.GRIBIEntry
	for _, p := range v4 {
		es = append(es, fluent.IPv4Entry().WithNetworkInstance(gc.ni).WithPrefix(p).
			WithNextHopGroup(gc.v4NHG).WithNextHopGroupNetworkInstance(gc.ni))
	}
	for _, p := range v6 {
		es = append(es, fluent.IPv6Entry().WithNetworkInstance(gc.ni).WithPrefix(p).
			WithNextHopGroup(gc.v6NHG).WithNextHopGroupNetworkInstance(gc.ni))
	}
	return es
}

// programBaseline installs the next-hops, both NHG pairs and all routes.
func (gc *gribiChurner) programBaseline(t *testing.T) {
	t.Helper()
	gc.c.Modify().AddEntry(t,
		fluent.NextHopEntry().WithNetworkInstance(gc.ni).WithIndex(nhIDv4).WithIPAddress(atePort2.IPv4),
		fluent.NextHopEntry().WithNetworkInstance(gc.ni).WithIndex(nhIDv6).WithIPAddress(atePort2.IPv6),
	)
	gc.c.Modify().AddEntry(t, gc.nhgEntries()...)
	gc.c.Modify().AddEntry(t, gc.routeEntries(gc.v4Prefixes, gc.v6Prefixes)...)
	gc.await(t)
	gc.verifyNoFailures(t)
}

// churn cycles NHG weight updates, entry swaps between pre-programmed NHGs
// and add/delete of a prefix subset until d elapses.
func (gc *gribiChurner) churn(t *testing.T, d time.Duration) {
	t.Helper()
	ops := map[string]int{}
	for i, deadline := 0, time.Now().Add(d); time.Now().Before(deadline); i++ {
		switch i % 3 {
		case 0:
			// ADD of an existing NHG is an implicit replace in gRIBI.
			gc.weight = gc.weight%2 + 1
			gc.c.Modify().AddEntry(t, gc.nhgEntries()...)
			gc.await(t)
			ops["nhg-update"]++
		case 1:
			gc.v4NHG = swapNHG(gc.v4NHG, nhgV4A, nhgV4B)
			gc.v6NHG = swapNHG(gc.v6NHG, nhgV6A, nhgV6B)
			gc.c.Modify().AddEntry(t, gc.routeEntries(gc.v4Prefixes, gc.v6Prefixes)...)
			gc.await(t)
			ops["entry-swap"]++
		case 2:
			subset := gc.routeEntries(gc.v4Prefixes[:addDeleteSubset], gc.v6Prefixes[:addDeleteSubset])
			gc.c.Modify().DeleteEntry(t, subset...)
			gc.await(t)
			gc.c.Modify().AddEntry(t, subset...)
			gc.await(t)
			ops["add-delete"]++
		}
	}
	t.Logf("gRIBI churn completed: %v", ops)
}

func swapNHG(cur, a, b uint64) uint64 {
	if cur == a {
		return b
	}
	return a
}

// leafSample is one streamed value of a single counter leaf.
type leafSample struct {
	timestamp time.Time
	received  time.Time
	value     uint64
}

// subscriptionMonitor runs a raw gNMI STREAM subscription in the background,
// so per-notification timestamps and sync_responses can be inspected.
type subscriptionMonitor struct {
	name   string
	cancel context.CancelFunc
	done   chan struct{}

	mu          sync.Mutex
	syncCount   int
	streamErr   error
	samples     map[string][]leafSample
	aftPrefixes map[string]struct{}
	aftNHGs     map[string]struct{} // next-hop-group state/id values
	aftNHs      map[string]struct{} // next-hop state/index values
	updated     chan struct{}       // closed and replaced whenever the monitor receives data or fails
}

func counterSubscriptions(intfs ...string) []*gpb.Subscription {
	var subs []*gpb.Subscription
	for _, intf := range intfs {
		subs = append(subs, &gpb.Subscription{
			Path: &gpb.Path{Elem: []*gpb.PathElem{
				{Name: "interfaces"},
				{Name: "interface", Key: map[string]string{"name": intf}},
				{Name: "state"},
				{Name: "counters"},
			}},
			Mode:           gpb.SubscriptionMode_SAMPLE,
			SampleInterval: uint64(sampleInterval.Nanoseconds()),
		})
	}
	return subs
}

func aftSubscriptions(ni string) []*gpb.Subscription {
	return []*gpb.Subscription{{
		Path: &gpb.Path{
			Elem: []*gpb.PathElem{
				{Name: "network-instances"},
				{
					Name: "network-instance",
					Key:  map[string]string{"name": ni},
				},
				{Name: "afts"},
			},
		},
		Mode:           gpb.SubscriptionMode_SAMPLE,
		SampleInterval: uint64(sampleInterval.Nanoseconds()),
	}}
}

func startMonitor(t *testing.T, dut *ondatra.DUTDevice, name string, subs []*gpb.Subscription) *subscriptionMonitor {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	stream, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
	if err != nil {
		cancel()
		t.Fatalf("%s: Subscribe() failed: %v", name, err)
	}
	req := &gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Prefix:       &gpb.Path{Origin: "openconfig", Target: dut.Name()},
		Mode:         gpb.SubscriptionList_STREAM,
		Encoding:     gpb.Encoding_PROTO,
		Subscription: subs,
	}}}
	if err := stream.Send(req); err != nil {
		cancel()
		t.Fatalf("%s: sending SubscribeRequest failed: %v", name, err)
	}
	m := &subscriptionMonitor{
		name:        name,
		cancel:      cancel,
		done:        make(chan struct{}),
		samples:     map[string][]leafSample{},
		aftPrefixes: map[string]struct{}{},
		aftNHGs:     map[string]struct{}{},
		aftNHs:      map[string]struct{}{},
		updated:     make(chan struct{}),
	}
	go func() {
		defer close(m.done)
		for {
			resp, err := stream.Recv()
			if err != nil {
				if ctx.Err() == nil {
					m.mu.Lock()
					m.streamErr = fmt.Errorf("stream terminated: %w", err)
					m.notifyLocked()
					m.mu.Unlock()
				}
				return
			}
			if subErr := resp.GetError(); subErr != nil {
				m.mu.Lock()
				m.streamErr = fmt.Errorf(
					"server returned gNMI subscription error: code=%d message=%q",
					subErr.GetCode(),
					subErr.GetMessage(),
				)
				m.notifyLocked()
				m.mu.Unlock()
				return
			}
			if resp.GetSyncResponse() {
				m.mu.Lock()
				m.syncCount++
				m.notifyLocked()
				m.mu.Unlock()
				continue
			}
			if n := resp.GetUpdate(); n != nil {
				m.record(n, time.Now())
			}
		}
	}()
	return m
}

func (m *subscriptionMonitor) stop() {
	m.cancel()
	<-m.done
}

// notifyLocked wakes waitFor callers; m.mu must be held.
func (m *subscriptionMonitor) notifyLocked() {
	close(m.updated)
	m.updated = make(chan struct{})
}

// waitFor blocks until cond holds, the stream fails, or timeout elapses,
// re-evaluating cond whenever the monitor receives data.
func (m *subscriptionMonitor) waitFor(timeout time.Duration, cond func() bool) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		m.mu.Lock()
		changed := m.updated
		m.mu.Unlock()
		if cond() {
			return true
		}
		if m.err() != nil {
			return false
		}
		select {
		case <-changed:
		case <-timer.C:
			return cond()
		}
	}
}

// aftPrefixFromUpdate extracts an IPv4 or IPv6 AFT prefix from a gNMI update.
func aftPrefixFromUpdate(n *gpb.Notification, u *gpb.Update) string {
	if n == nil || u == nil {
		return ""
	}

	// A gNMI update path can be relative to the notification prefix.
	elems := append(
		append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...),
		u.GetPath().GetElem()...,
	)

	for _, elem := range elems {
		switch elem.GetName() {
		case "ipv4-entry", "ipv6-entry":
			if prefix := elem.GetKey()["prefix"]; prefix != "" {
				return prefix
			}
		}
	}

	// Also support an update delivered directly to the state/prefix leaf.
	if len(elems) > 0 && elems[len(elems)-1].GetName() == "prefix" {
		if val := u.GetVal(); val != nil {
			return val.GetStringVal()
		}
	}

	return ""
}

// aftListKey returns the key value of the first list element named list in the update path.
func aftListKey(n *gpb.Notification, u *gpb.Update, list, key string) string {
	elems := append(
		append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...),
		u.GetPath().GetElem()...,
	)
	for _, e := range elems {
		if e.GetName() == list {
			return e.GetKey()[key]
		}
	}
	return ""
}

// aftDeletedEntry returns the AFT list name and key that a delete path removes.
// A path that continues into a nested keyed list deletes a member, not the entry.
func aftDeletedEntry(elems []*gpb.PathElem) (list, key string) {
	for i, e := range elems {
		var k string
		switch e.GetName() {
		case "ipv4-entry", "ipv6-entry":
			k = e.GetKey()["prefix"]
		case "next-hop-group":
			k = e.GetKey()["id"]
		case "next-hop":
			k = e.GetKey()["index"]
		default:
			continue
		}
		if k == "" {
			continue
		}
		for _, rest := range elems[i+1:] {
			if len(rest.GetKey()) > 0 {
				return "", ""
			}
		}
		return e.GetName(), k
	}
	return "", ""
}

func (m *subscriptionMonitor) aftNHGCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.aftNHGs)
}

func (m *subscriptionMonitor) aftNHCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.aftNHs)
}

// validateAFTNextHops checks that NHG ids and NH indexes were streamed.
// IDs are not compared with the gRIBI ones, as the DUT may assign its own.
func validateAFTNextHops(t *testing.T, aftMon *subscriptionMonitor) {
	t.Helper()
	t.Log("Validating AFT next-hop-group and next-hop state.")
	if aftMon.aftNHGCount() == 0 {
		t.Errorf("AFT: no /afts/next-hop-groups/next-hop-group/state/id streamed")
	}
	if aftMon.aftNHCount() == 0 {
		t.Errorf("AFT: no /afts/next-hops/next-hop/state/index streamed")
	}
}

func (m *subscriptionMonitor) record(n *gpb.Notification, recv time.Time) {
	ts := time.Unix(0, n.GetTimestamp())

	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifyLocked()

	for _, d := range n.GetDelete() {
		elems := append(
			append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...),
			d.GetElem()...,
		)
		list, key := aftDeletedEntry(elems)
		switch list {
		case "ipv4-entry", "ipv6-entry":
			delete(m.aftPrefixes, key)
		case "next-hop-group":
			delete(m.aftNHGs, key)
		case "next-hop":
			delete(m.aftNHs, key)
		}
	}

	for _, u := range n.GetUpdate() {
		if prefix := aftPrefixFromUpdate(n, u); prefix != "" {
			m.aftPrefixes[prefix] = struct{}{}
		}
		if id := aftListKey(n, u, "next-hop-group", "id"); id != "" {
			m.aftNHGs[id] = struct{}{}
		}
		if idx := aftListKey(n, u, "next-hop", "index"); idx != "" {
			m.aftNHs[idx] = struct{}{}
		}

		elems := append(
			append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...),
			u.GetPath().GetElem()...,
		)

		if len(elems) == 0 {
			continue
		}

		leaf := elems[len(elems)-1].GetName()

		switch leaf {
		case inUnicastLeaf, outUnicastLeaf, inOctetsLeaf, outOctetsLeaf:
		default:
			continue
		}

		intf := interfaceKey(elems)
		if intf == "" {
			continue
		}

		k := leafKey(intf, leaf)

		m.samples[k] = append(
			m.samples[k],
			leafSample{
				timestamp: ts,
				received:  recv,
				value:     u.GetVal().GetUintVal(),
			},
		)
	}
}

func leafKey(intf, leaf string) string {
	return intf + "/" + leaf
}

func interfaceKey(elems []*gpb.PathElem) string {
	for _, e := range elems {
		if e.GetName() == "interface" {
			return e.GetKey()["name"]
		}
	}
	return ""
}

func (m *subscriptionMonitor) awaitSync(timeout time.Duration) bool {
	return m.waitFor(timeout, func() bool { return m.syncs() > 0 })
}

// waitForSamples blocks until pred holds for the samples of every leaf, or timeout.
func (m *subscriptionMonitor) waitForSamples(leaves []counterLeaf, timeout time.Duration, pred func([]leafSample) bool) bool {
	return m.waitFor(timeout, func() bool {
		for _, l := range leaves {
			if !pred(m.samplesFor(l.intf, l.leaf)) {
				return false
			}
		}
		return true
	})
}

// movingSince reports whether the latest sample, received after t0, shows the counter increasing.
func movingSince(t0 time.Time) func([]leafSample) bool {
	return func(s []leafSample) bool {
		n := len(s)
		return n >= 2 && s[n-1].received.After(t0) && s[n-1].value > s[n-2].value
	}
}

// stoppedSince reports whether the two latest samples, both received after t0, differ by no more than the noise bound.
func stoppedSince(t0 time.Time) func([]leafSample) bool {
	return func(s []leafSample) bool {
		n := len(s)
		return n >= 2 &&
			s[n-2].received.After(t0) &&
			s[n-1].received.After(t0) &&
			s[n-1].value <= s[n-2].value+settleNoisePkts
	}
}

// awaitTrafficInCounters waits until every leaf streams a sample with fresh,
// traffic-driven values; idle counters carry their last-change timestamp.
func awaitTrafficInCounters(t *testing.T, mon *subscriptionMonitor, leaves []counterLeaf, since time.Time) {
	t.Helper()
	t.Log("Waiting for traffic to show in the streamed counters.")
	if !mon.waitForSamples(leaves, warmupTimeout, movingSince(since)) {
		t.Fatalf("Traffic not reflected in streamed counters within %v", warmupTimeout)
	}
	t.Logf("Traffic visible in streamed counters after %v.", time.Since(since).Round(time.Second))
}

// awaitCounterRefresh waits until every requested counter has a newer DUT
// timestamp received after the supplied time. It is a no-op unless the
// stale_counter_timestamp deviation applies.
//
// Such devices deliver SAMPLE notifications every 10 seconds while the
// underlying counter snapshot is refreshed less frequently. Repeated
// notifications with the same DUT timestamp must not be treated as fresh
// counter snapshots.
func awaitCounterRefresh(t *testing.T, dut *ondatra.DUTDevice, mon *subscriptionMonitor, leaves []counterLeaf, since time.Time, stage string) {
	t.Helper()
	if !deviations.StaleCounterTimestamp(dut) {
		return
	}
	before := make(map[counterLeaf]time.Time, len(leaves))
	for _, l := range leaves {
		samples := mon.samplesFor(l.intf, l.leaf)
		found := false
		for i := len(samples) - 1; i >= 0; i-- {
			if !samples[i].received.After(since) {
				before[l] = samples[i].timestamp
				found = true
				break
			}
		}
		if !found {
			t.Fatalf(
				"%s: no counter sample received before boundary for %s/%s",
				stage, l.intf, l.leaf,
			)
		}
	}
	// Fresh counter timestamps arrive roughly 30 seconds apart on affected
	// devices; maxStaleTimestamp bounds the wait for the next source refresh.
	allFresh := func() bool {
		for _, l := range leaves {
			current, ok := mon.latest(l.intf, l.leaf)
			if !ok || !current.received.After(since) || !current.timestamp.After(before[l]) {
				return false
			}
		}
		return true
	}
	if mon.waitFor(maxStaleTimestamp, allFresh) {
		t.Logf("%s: received fresh counter timestamps for all %d leaves", stage, len(leaves))
		return
	}
	if err := mon.err(); err != nil {
		t.Fatalf("%s: counter subscription failed while waiting for refresh: %v", stage, err)
	}
	t.Fatalf("%s: counters did not receive a new DUT timestamp within %v", stage, maxStaleTimestamp)
}

// awaitCountersSettled waits until every leaf has a fresh counter snapshot
// after traffic stops. With the stale-counter-timestamp deviation a new source
// timestamp is required because SAMPLE notifications can repeat the previous counter value.
func awaitCountersSettled(t *testing.T, dut *ondatra.DUTDevice, mon *subscriptionMonitor, leaves []counterLeaf, since time.Time) {
	t.Helper()

	t.Log("Waiting for streamed counters to settle after traffic stopped.")

	if deviations.StaleCounterTimestamp(dut) {
		awaitCounterRefresh(t, dut, mon, leaves, since, "after traffic stopped")
		t.Log("Counter snapshots refreshed after traffic stopped.")
		return
	}

	if !mon.waitForSamples(leaves, settleTimeout, stoppedSince(since)) {
		t.Errorf("Streamed counters did not settle within %v after traffic stopped", settleTimeout)
		return
	}
	t.Logf("Streamed counters settled %v after traffic stopped.", time.Since(since).Round(time.Second))
}

func (m *subscriptionMonitor) syncs() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.syncCount
}

func (m *subscriptionMonitor) err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.streamErr
}

func (m *subscriptionMonitor) samplesFor(intf, leaf string) []leafSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]leafSample(nil), m.samples[leafKey(intf, leaf)]...)
}

func (m *subscriptionMonitor) missingAFTPrefixes(prefixes []string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var missing []string
	for _, p := range prefixes {
		if _, ok := m.aftPrefixes[p]; !ok {
			missing = append(missing, p)
		}
	}
	return missing
}

// awaitAllAFTPrefixes waits until every programmed prefix has been streamed in the AFT.
func awaitAllAFTPrefixes(t *testing.T, aftMon *subscriptionMonitor, v4, v6 []string) {
	t.Helper()
	all := append(append([]string{}, v4...), v6...)
	awaitAFTPrefixSet(t, aftMon, all, scaledGRIBITimeout)
}

// awaitAFTPrefixSet waits until every prefix has been streamed in the AFT.
func awaitAFTPrefixSet(t *testing.T, aftMon *subscriptionMonitor, prefixes []string, timeout time.Duration) {
	t.Helper()
	if aftMon.waitFor(timeout, func() bool { return len(aftMon.missingAFTPrefixes(prefixes)) == 0 }) {
		t.Logf("All %d expected prefixes present in the AFT stream.", len(prefixes))
		return
	}
	if err := aftMon.err(); err != nil {
		t.Fatalf("AFT subscription failed: %v", err)
	}
	missing := aftMon.missingAFTPrefixes(prefixes)
	if len(missing) == 0 {
		return
	}
	t.Fatalf("%d of %d expected prefixes not seen in the AFT within %v (first: %s)", len(missing), len(prefixes), timeout, missing[0])
}

func (m *subscriptionMonitor) latest(intf, leaf string) (leafSample, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.samples[leafKey(intf, leaf)]
	if len(s) == 0 {
		return leafSample{}, false
	}
	return s[len(s)-1], true
}
