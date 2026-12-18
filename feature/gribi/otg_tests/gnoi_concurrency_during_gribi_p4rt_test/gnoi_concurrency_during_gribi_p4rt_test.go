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

// Package gnoiconcurrencyduringgribip4rt_test implements TE-1.24: gNOI
// Operations During gRIBI and P4RT Programming.
package gnoiconcurrencyduringgribip4rt_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/cisco-open/go-p4/utils"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	"github.com/openconfig/featureprofiles/internal/system"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	fpb "github.com/openconfig/gnoi/file"
	hpb "github.com/openconfig/gnoi/healthz"
	plqpb "github.com/openconfig/gnoi/packet_link_qualification"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/gnoigo"
	gribipb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	p4v1pb "github.com/p4lang/p4runtime/go/p4/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	ipv4PrefixLen = 30
	ipv6PrefixLen = 126

	p4rtDeviceID                  = uint64(1)
	p4rtElectionLow               = uint64(1)
	p4rtStreamName                = "te-1-24-primary"
	p4rtCookie                    = uint64(159)
	packetInQueueSize             = 100000
	packetInIngressPortID         = uint32(1)
	packetOutSubmitToIngressID    = uint32(2)
	actionTrap                    = "acl_wbb_ingress_trap"
	actionCopy                    = "acl_wbb_ingress_copy"
	gribiElectionLow              = uint64(1)
	lldpEtherType                 = 0x88cc
	gdpEtherType                  = 0x6007
	reflectionEtherType           = 0x88b5
	lldpDstMAC                    = "01:80:c2:00:00:0e"
	packetOutSrcMAC               = "02:00:00:00:00:aa"
	protectedV4Prefix             = "198.51.100.0/24"
	protectedV6Prefix             = "2001:db8:100::/64"
	protectedV4Dst                = "198.51.100.1"
	protectedV6Dst                = "2001:db8:100::1"
	nhProtectedV4                 = uint64(1)
	nhProtectedV6                 = uint64(2)
	nhChurnV4                     = uint64(100)
	nhChurnV6                     = uint64(101)
	nhgProtectedV4                = uint64(10)
	nhgProtectedV6                = uint64(11)
	nhgChurnV4                    = uint64(100)
	nhgChurnV6                    = uint64(101)
	churnPrefixCount              = 2000
	churnOpsPerRequest            = 100
	churnRequestsPerSecond        = 10
	churnMaxInFlight              = 10
	churnPhaseTimeout             = 2 * time.Minute
	churnAbortGrace               = 30 * time.Second
	maxGRIBIAckLatency            = 5 * time.Second
	gribiLatencyFloor             = 50 * time.Millisecond
	p4rtLatencyFloor              = 20 * time.Millisecond
	p4rtChurnInterval             = time.Second
	packetOutPerSecond            = 10
	packetOutMaxConsecutiveErrors = 10
	packetOutStepTimeout          = time.Minute
	transitFrameSize              = 512
	transitPPS                    = 5000
	transitTTL                    = 64
	lldpFrameSize                 = 128
	lldpPPS                       = 10
	step2FrameCount               = 300
	step2TransitFrameCount        = 30 * transitPPS
	reflectionPPS                 = 1000
	reflectionFrameCount          = 60000
	windowForwarding              = "forwarding"
	windowBaseline                = "baseline"
	windowSystem                  = "system"
	windowFile                    = "file"
	windowQualification           = "qualification"
	flowReflection                = "port4Reflection"
	capturePort3                  = "port3Capture"
	baselineWindow                = 120 * time.Second
	stableProcessInterval         = 60 * time.Second
	counterSampleInterval         = 10 * time.Second
	maxSampleGap                  = 20 * time.Second
	clockSampleInterval           = time.Second
	drainTimeout                  = 10 * time.Second
	flowStatsTimeout              = time.Minute
	rpcTimeout                    = time.Minute
	gnoiRPCTimeout                = 60 * time.Second
	longGNOIRPCTimeout            = 300 * time.Second
	healthzRetryInterval          = 10 * time.Second
	healthzBusyTimeout            = 300 * time.Second
	ackTimeout                    = 60 * time.Second
	portUpTimeout                 = 2 * time.Minute
	maxClockSkew                  = 5 * time.Second
	maxLoggedErrors               = 5
	systemIterations              = 20
	pingCount                     = 5
	fileCycles                    = 5
	fileSize                      = 10 * 1024 * 1024
	fileChunkSize                 = 64 * 1024
	filePermissions               = 644
	plqID                         = "te-1-24-4-port4"
	plqDuration                   = 120 * time.Second
	plqPollPeriod                 = 5 * time.Second
	plqRPCTimeout                 = 30 * time.Second
	port4UpTimeout                = 120 * time.Second
)

var (
	p4InfoFile = flag.String("p4info_file_location", "../../../p4rt/data/wbb.p4info.pb.txt", "Path to the WBB p4info file.")
	fileDir    = flag.String("file_dir", "", "Platform-specific absolute directory writable through gNOI File; defaults per vendor if empty.")
	// The README sets a 300 s Healthz.Check deadline;
	healthzCheckTimeout = flag.Duration("healthz_check_timeout", longGNOIRPCTimeout, "Deadline of each gnoi.healthz.Healthz.Check RPC.")

	wbbTableID = p4rtutils.WbbTableMap["acl_wbb_ingress_table"]

	dutPort1 = attrs.Attributes{
		Desc:    "Transit Ingress Port 1",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::1",
		IPv6Len: ipv6PrefixLen,
		ID:      1,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "Protected Transit Egress Port 2",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::1",
		IPv6Len: ipv6PrefixLen,
		ID:      2,
	}
	dutPort3 = attrs.Attributes{
		Desc:    "Churn Next Hop and PacketOut Egress Port 3",
		IPv4:    "192.0.2.9",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::1",
		IPv6Len: ipv6PrefixLen,
		ID:      3,
	}
	dutPort4 = attrs.Attributes{
		Desc:    "Dedicated Non-Transit Port 4",
		IPv4:    "192.0.2.13",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:4::1",
		IPv6Len: ipv6PrefixLen,
		ID:      4,
	}

	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:00:02:01:01:01",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort3 = attrs.Attributes{
		Name:    "atePort3",
		MAC:     "02:00:03:01:01:01",
		IPv4:    "192.0.2.10",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:3::2",
		IPv6Len: ipv6PrefixLen,
	}
	atePort4 = attrs.Attributes{
		Name:    "atePort4",
		MAC:     "02:00:04:01:01:01",
		IPv4:    "192.0.2.14",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:4::2",
		IPv6Len: ipv6PrefixLen,
	}

	portPairs = []struct {
		name     string
		dut, ate *attrs.Attributes
	}{
		{"port1", &dutPort1, &atePort1},
		{"port2", &dutPort2, &atePort2},
		{"port3", &dutPort3, &atePort3},
		{"port4", &dutPort4, &atePort4},
	}
	samplePortNames = []string{"port1", "port2", "port3"}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// testArgs is the state shared by the test cases.
type testArgs struct {
	dut          *ondatra.DUTDevice
	ate          *ondatra.ATEDevice
	gnoi         gnoigo.Clients
	ni           string
	otgConfig    gosnappi.Config
	p4rt         *p4rtSession
	gribi        *gribiSession
	hc           *healthzTarget
	s0           *stabilitySnapshot
	s1           *gnmiMonitor
	packetOut    *p4v1pb.StreamMessageRequest
	churnBatches [][]fluent.GRIBIEntry
	baseline     *latencyBaseline
	cleanup      func(func())
}

var healthzProcessName = map[ondatra.Vendor]string{
	ondatra.NOKIA:   "sr_qos_mgr",
	ondatra.ARISTA:  "IpRib",
	ondatra.JUNIPER: "rpd",
	ondatra.CISCO:   "ifmgr",
}

type healthzTarget struct {
	name           string
	path           *tpb.Path
	checkSupported bool
	cooldown       time.Duration
	lastRound      time.Time
}

var transientProcessName = regexp.MustCompile(`^(kworker/|sshd\b|bash$|sh$|exec$|systemd-userwork\b|inotifywait$)`)
var stabilityComponentTypes = []oc.E_PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT{
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CHASSIS,
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD,
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN,
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT,
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD,
	oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_POWER_SUPPLY,
}

// setupEnvironment implements the README "Test environment setup".
// flows is the union of the OTG flows of all test cases.
func setupEnvironment(t *testing.T, flows []flowSpec) *testArgs {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	env := &testArgs{
		dut:     dut,
		ate:     ondatra.ATE(t, "ate"),
		gnoi:    dut.RawAPIs().GNOI(t),
		ni:      deviations.DefaultNetworkInstance(dut),
		cleanup: t.Cleanup,
	}

	var names []string
	for _, pp := range portPairs {
		names = append(names, dut.Port(t, pp.name).Name())
	}

	t.Log("configure interfaces on DUT")
	mustConfigureDUT(t, dut, names)
	t.Log("Verify all 4 DUT interfaces report oper-status UP via gNMI.Subscribe ON_CHANGE")
	awaitPortsUp(t, dut, names)

	t.Log("Disable on-box LLDP")
	disableLLDP(t, dut)

	t.Log("Configure the P4RT node-id of the integrated circuit hosting DUT port1 to port4")
	configureP4RTNodeIDs(t, dut)

	t.Log("Establish the primary P4RT session, record P_pre/E_pre, and push the WBB pipeline")
	env.p4rt = newP4RTSession(t, dut)
	env.p4rt.savePreTestState(t)
	t.Cleanup(func() {
		env.p4rt.restore(t)
	})
	env.p4rt.pushPipeline(t)

	t.Log("Establish the gRIBI session (SINGLE_PRIMARY, PRESERVE, RIB_AND_FIB_ACK) and flush DEFAULT")
	env.gribi = newGRIBISession(t, dut)
	t.Cleanup(func() { flushAndVerifyEmpty(t, env.gribi, env.ni) })
	if err := env.gribi.flush(env.ni); err != nil {
		t.Fatal(err)
	}

	t.Log("Select the Healthz target HC and verify it is healthy")
	env.hc = newHealthzTarget(t, dut)
	env.hc.initialCheck(t, env.gnoi)

	t.Log("Capture the stability snapshot S0")
	env.s0 = captureStability(t, dut)

	t.Log("Start OTG protocols and resolve ARP and ND on all 4 links")
	env.otgConfig = configureATE(t, env, flows)
	env.ate.OTG().PushConfig(t, env.otgConfig)
	t.Cleanup(func() { env.ate.OTG().StopProtocols(t) })
	env.ate.OTG().StartProtocols(t)
	otgutils.WaitForARP(t, env.ate.OTG(), env.otgConfig, "IPv4")
	otgutils.WaitForARP(t, env.ate.OTG(), env.otgConfig, "IPv6")

	env.churnBatches = churnBatches(env.ni)

	payload, err := lldpPacketOutPayload()
	if err != nil {
		t.Fatalf("Could not build the PacketOut LLDP frame: %v", err)
	}
	env.packetOut = packetOutMessage(payload)

	return env
}

// saveConfig records the pre-test value of q and registers its restoration:
// Replace with the recorded value, or Delete if q was not configured.
func saveConfig[T any](t *testing.T, dut *ondatra.DUTDevice, q ygnmi.ConfigQuery[T]) {
	t.Helper()
	v, present := gnmi.Lookup(t, dut, q).Val()
	t.Cleanup(func() {
		if present {
			gnmi.Replace(t, dut, q, v)
			return
		}
		gnmi.Delete(t, dut, q)
	})
}

func mustConfigureDUT(t *testing.T, dut *ondatra.DUTDevice, names []string) {
	t.Helper()
	ni := deviations.DefaultNetworkInstance(dut)
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	for i, pp := range portPairs {
		q := gnmi.OC().Interface(names[i]).Config()
		saveConfig(t, dut, q)
		intf := pp.dut.NewOCInterface(names[i], dut)
		intf.SetId(pp.dut.ID)
		gnmi.Replace(t, dut, q, intf)
		if deviations.ExplicitPortSpeed(dut) {
			fptest.SetPortSpeed(t, dut.Port(t, pp.name))
		}
		if deviations.ExplicitInterfaceInDefaultVRF(dut) {
			saveConfig(t, dut, gnmi.OC().NetworkInstance(ni).Interface(names[i]+".0").Config())
			fptest.AssignToNetworkInstance(t, dut, names[i], ni, 0)
		}
	}
}

func configureP4RTNodeIDs(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	nodes := p4rtutils.P4RTNodesByPort(t, dut)
	ids := make(map[string]uint64)
	var ics []string
	for _, pp := range portPairs {
		ic, ok := nodes[pp.name]
		if !ok || ic == "" {
			t.Fatalf("No P4RT integrated circuit found for DUT %s", pp.name)
		}
		if _, ok := ids[ic]; !ok {
			ids[ic] = p4rtDeviceID + uint64(len(ics))
			ics = append(ics, ic)
		}
	}
	if len(ics) > 1 {
		t.Logf("DUT port1 to port4 are hosted by %d integrated circuits %v; only the ports of %s (node-id %d) are reachable through the P4RT session", len(ics), ics, ics[0], p4rtDeviceID)
	}
	for _, ic := range ics {
		saveConfig(t, dut, gnmi.OC().Component(ic).IntegratedCircuit().NodeId().Config())
		gnmi.Replace(t, dut, gnmi.OC().Component(ic).Config(), &oc.Component{
			Name:              ygot.String(ic),
			IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(ids[ic])},
		})
	}
}

func disableLLDP(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	q := gnmi.OC().Lldp().Enabled().Config()
	saveConfig(t, dut, q)
	gnmi.Replace(t, dut, q, false)
}

func awaitPortsUp(t *testing.T, dut *ondatra.DUTDevice, names []string) {
	t.Helper()
	opts := dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
	for _, n := range names {
		gnmi.Await(t, opts, gnmi.OC().Interface(n).OperStatus().State(), portUpTimeout, oc.Interface_OperStatus_UP)
	}
}

func flushAndVerifyEmpty(t *testing.T, s *gribiSession, ni string) {
	t.Helper()
	if err := s.flush(ni); err != nil {
		t.Errorf("cleanup: %v", err)
		return
	}
	entries, err := s.get(ni)
	if err != nil {
		t.Errorf("cleanup: %v", err)
		return
	}
	if len(entries) != 0 {
		t.Errorf("cleanup: gRIBI.Get(%s) returned %d entries after Flush, want 0", ni, len(entries))
	}
}

// programProtectedEntries programs the protected gRIBI entries and the churn
// next hops, and awaits the acknowledgements once after the full sequence.
func (env *testArgs) programProtectedEntries(t *testing.T) {
	t.Helper()
	ni := env.ni
	ribOnly := deviations.UnreferencedAftFibAckUnsupported(env.dut)
	steps := []struct {
		entries  []fluent.GRIBIEntry
		ribFinal bool
	}{
		{entries: []fluent.GRIBIEntry{
			fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(nhProtectedV4).WithIPAddress(atePort2.IPv4),
			fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(nhProtectedV6).WithIPAddress(atePort2.IPv6),
		}},
		{entries: []fluent.GRIBIEntry{
			fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(nhChurnV4).WithIPAddress(atePort3.IPv4),
			fluent.NextHopEntry().WithNetworkInstance(ni).WithIndex(nhChurnV6).WithIPAddress(atePort3.IPv6),
		}, ribFinal: ribOnly},
		{entries: []fluent.GRIBIEntry{
			fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(nhgProtectedV4).AddNextHop(nhProtectedV4, 1),
			fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(nhgProtectedV6).AddNextHop(nhProtectedV6, 1),
		}},
		{entries: []fluent.GRIBIEntry{
			fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(nhgChurnV4).AddNextHop(nhChurnV4, 1),
			fluent.NextHopGroupEntry().WithNetworkInstance(ni).WithID(nhgChurnV6).AddNextHop(nhChurnV6, 1),
		}, ribFinal: ribOnly},
		{entries: []fluent.GRIBIEntry{
			fluent.IPv4Entry().WithNetworkInstance(ni).WithPrefix(protectedV4Prefix).WithNextHopGroup(nhgProtectedV4),
			fluent.IPv6Entry().WithNetworkInstance(ni).WithPrefix(protectedV6Prefix).WithNextHopGroup(nhgProtectedV6),
		}},
	}
	var reqs []*gribiRequest
	for _, s := range steps {
		req, err := env.gribi.send(s.entries, gribipb.AFTOperation_ADD, s.ribFinal)
		if err != nil {
			t.Fatalf("gRIBI.Modify ADD failed: %v", err)
		}
		reqs = append(reqs, req)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ackTimeout)
	defer cancel()
	if err := env.gribi.await(ctx, reqs...); err != nil {
		t.Fatal(err)
	}
	for _, req := range reqs {
		want := gribipb.AFTResult_FIB_PROGRAMMED
		if req.ribFinal {
			want = gribipb.AFTResult_RIB_PROGRAMMED
		}
		for _, r := range env.gribi.collect(req) {
			if r.status != want && r.status != gribipb.AFTResult_FIB_PROGRAMMED {
				t.Fatalf("gRIBI operation %d: got %v (%s), want %v", r.id, r.status, r.errMsg, want)
			}
		}
	}
}

// programLLDPEntry inserts the protected LLDP punt entry and verifies it is
// the only non-const entry.
func (env *testArgs) programLLDPEntry(t *testing.T) {
	t.Helper()
	if err := env.p4rt.write(p4rtutils.ACLWbbIngressTableEntryGet([]*p4rtutils.ACLWbbIngressTableEntryInfo{
		lldpEntryInfo(p4v1pb.Update_INSERT)})); err != nil {
		t.Fatalf("P4Runtime.Write INSERT of the LLDP entry failed: %v", err)
	}
	entries, err := env.p4rt.readNonConst()
	if err == nil {
		err = checkEntries(entries, expectedEntries([]*p4rtutils.ACLWbbIngressTableEntryInfo{
			lldpEntryInfo(p4v1pb.Update_INSERT),
		}))
	}
	if err != nil {
		t.Fatalf("P4Runtime.Read of the protected LLDP entry: %v", err)
	}
}

// verifyProgrammedState verifies the gRIBI.Get entry set defined in W8 and
// that the DEFAULT AFT contains none of the churn prefixes.
func (env *testArgs) verifyProgrammedState(t *testing.T) {
	t.Helper()
	entries, err := env.gribi.get(env.ni)
	if err != nil {
		t.Fatal(err)
	}
	type want struct{ fib bool }
	wantEntries := map[string]want{
		fmt.Sprintf("NH %d", nhProtectedV4):   {fib: true},
		fmt.Sprintf("NH %d", nhProtectedV6):   {fib: true},
		fmt.Sprintf("NH %d", nhChurnV4):       {},
		fmt.Sprintf("NH %d", nhChurnV6):       {},
		fmt.Sprintf("NHG %d", nhgProtectedV4): {fib: true},
		fmt.Sprintf("NHG %d", nhgProtectedV6): {fib: true},
		fmt.Sprintf("NHG %d", nhgChurnV4):     {},
		fmt.Sprintf("NHG %d", nhgChurnV6):     {},
		protectedV4Prefix:                     {fib: true},
		protectedV6Prefix:                     {fib: true},
	}
	seen := make(map[string]bool)
	for _, e := range entries {
		var key string
		switch {
		case e.GetNextHop() != nil:
			key = fmt.Sprintf("NH %d", e.GetNextHop().GetIndex())
		case e.GetNextHopGroup() != nil:
			key = fmt.Sprintf("NHG %d", e.GetNextHopGroup().GetId())
		case e.GetIpv4() != nil:
			key = e.GetIpv4().GetPrefix()
		case e.GetIpv6() != nil:
			key = e.GetIpv6().GetPrefix()
		default:
			t.Errorf("gRIBI.Get returned unexpected entry %v", e)
			continue
		}
		w, ok := wantEntries[key]
		if !ok {
			t.Errorf("gRIBI.Get returned unexpected entry %s", key)
			continue
		}
		seen[key] = true
		if w.fib && e.GetFibStatus() != gribipb.AFTEntry_PROGRAMMED {
			t.Errorf("gRIBI.Get %s fib_status got %v, want PROGRAMMED", key, e.GetFibStatus())
		}
		if !w.fib && e.GetRibStatus() != gribipb.AFTEntry_PROGRAMMED {
			t.Errorf("gRIBI.Get %s rib_status got %v, want PROGRAMMED", key, e.GetRibStatus())
		}
	}
	for k := range wantEntries {
		if !seen[k] {
			t.Errorf("gRIBI.Get did not return entry %s", k)
		}
	}

	churn := churnPrefixes()
	afts := gnmi.OC().NetworkInstance(env.ni).Afts()
	for _, v := range gnmi.LookupAll(t, env.dut, afts.Ipv4EntryAny().State()) {
		if e, ok := v.Val(); ok && churn[e.GetPrefix()] {
			t.Errorf("churn prefix %s is still present in the DEFAULT AFT", e.GetPrefix())
		}
	}
	for _, v := range gnmi.LookupAll(t, env.dut, afts.Ipv6EntryAny().State()) {
		if e, ok := v.Val(); ok && churn[e.GetPrefix()] {
			t.Errorf("churn prefix %s is still present in the DEFAULT AFT", e.GetPrefix())
		}
	}
}

// verifyProtectedAFT verifies via gNMI that the protected prefixes reference
// next-hop-groups with the expected programmed-id and next hop.
func (env *testArgs) verifyProtectedAFT(t *testing.T) map[string]uint64 {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(env.ni).Afts()
	v4, ok := gnmi.Watch(t, env.dut, afts.Ipv4Entry(protectedV4Prefix).State(), ackTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		e, present := v.Val()
		return present && e.NextHopGroup != nil
	}).Await(t)
	if !ok {
		t.Fatalf("AFT entry %s not present", protectedV4Prefix)
	}
	v6, ok := gnmi.Watch(t, env.dut, afts.Ipv6Entry(protectedV6Prefix).State(), ackTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		e, present := v.Val()
		return present && e.NextHopGroup != nil
	}).Await(t)
	if !ok {
		t.Fatalf("AFT entry %s not present", protectedV6Prefix)
	}
	v4Entry, _ := v4.Val()
	v6Entry, _ := v6.Val()
	for _, c := range []struct {
		prefix     string
		nhg        uint64
		programmed uint64
		nhIP       string
	}{
		{protectedV4Prefix, v4Entry.GetNextHopGroup(), nhgProtectedV4, atePort2.IPv4},
		{protectedV6Prefix, v6Entry.GetNextHopGroup(), nhgProtectedV6, atePort2.IPv6},
	} {
		if got := gnmi.Get(t, env.dut, afts.NextHopGroup(c.nhg).State()).GetProgrammedId(); got != c.programmed {
			t.Errorf("for AFT prefix %s, next-hop-group %d programmed-id got %d, want %d", c.prefix, c.nhg, got, c.programmed)
		}
		if got, _, ok := system.AwaitNextHopGroupMembers(t, env.dut, env.ni, c.nhg, []string{c.nhIP}, ackTimeout); !ok {
			t.Errorf("for AFT prefix %s, next-hop-group %d next hops got %v, want [%s]", c.prefix, c.nhg, got, c.nhIP)
		}
	}

	return map[string]uint64{
		protectedV4Prefix: v4Entry.GetNextHopGroup(),
		protectedV6Prefix: v6Entry.GetNextHopGroup(),
	}
}

// newHealthzTarget selects HC: the CHASSIS component, or the active
// CONTROLLER_CARD on platforms that do not support Healthz against the chassis.
func newHealthzTarget(t *testing.T, dut *ondatra.DUTDevice) *healthzTarget {
	t.Helper()
	var name string
	if deviations.ChassisGetRPCUnsupported(dut) {
		cards := components.FindComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD)
		switch len(cards) {
		case 0:
			t.Fatal("No CONTROLLER_CARD component found")
		case 1:
			name = cards[0]
		default:
			_, name = components.FindStandbyControllerCard(t, dut, cards)
		}
		// Some platforms implement Healthz against per-RP process components.
		if p, ok := healthzProcessName[dut.Vendor()]; ok {
			name += "-" + p
		}
	} else {
		chassis := components.FindComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CHASSIS)
		if len(chassis) == 0 {
			t.Fatal("No CHASSIS component found")
		}
		name = chassis[0]
	}
	p := components.GetSubcomponentPath(name, deviations.GNOISubcomponentPath(dut))
	if deviations.SkipOrigin(dut) {
		p.Origin = ""
	}
	t.Logf("Healthz target HC: %s", name)
	return &healthzTarget{name: name, path: p, cooldown: time.Duration(deviations.HealthzRPCCooldownSecs(dut)) * time.Second}
}

// check issues Healthz.Check for the target HC, handling in-progress checks and retries.
func (h *healthzTarget) check(t *testing.T, c hpb.HealthzClient) (*hpb.CheckResponse, error) {
	t.Helper()
	busyDeadline := time.Now().Add(healthzBusyTimeout)
	for {
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), *healthzCheckTimeout)
		resp, err := c.Check(ctx, &hpb.CheckRequest{Path: h.path})
		cancel()
		st, _ := status.FromError(err)
		switch {
		case st.Code() == codes.DeadlineExceeded:
			// The DUT keeps running a Check that the client abandoned, which
			// makes later Checks report "in progress".
			return resp, fmt.Errorf("no response within %v (the DUT may still be running this Check; increase -healthz_check_timeout if the platform needs longer): %w", *healthzCheckTimeout, err)
		case st.Code() != codes.FailedPrecondition || !strings.Contains(st.Message(), "in progress"):
			if err == nil {
				t.Logf("Healthz.Check(%s) completed in %v", h.name, time.Since(start).Round(time.Second))
			}
			return resp, err
		case time.Now().Add(healthzRetryInterval).After(busyDeadline):
			return resp, fmt.Errorf("another Healthz request was still in progress after %v: %w", healthzBusyTimeout, err)
		}
		t.Logf("Healthz.Check(%s): another Healthz request is in progress, retrying in %v", h.name, healthzRetryInterval)
		time.Sleep(healthzRetryInterval)
	}
}

// initialCheck issues Healthz.Check, logging and continuing if active Check is
// unsupported for HC, then Healthz.Get, which must report STATUS_HEALTHY.
func (h *healthzTarget) initialCheck(t *testing.T, gnoi gnoigo.Clients) {
	t.Helper()
	defer func() { h.lastRound = time.Now() }()
	resp, err := h.check(t, gnoi.Healthz())
	switch status.Code(err) {
	case codes.OK:
		h.checkSupported = true
		if got := resp.GetStatus().GetStatus(); got != hpb.Status_STATUS_HEALTHY {
			t.Errorf("unexpected Healthz.Check(%s) status: got %v, want %v; response: %v", h.name, got, hpb.Status_STATUS_HEALTHY, resp.GetStatus())
		}
	case codes.Unimplemented, codes.NotFound:
		t.Logf("Healthz.Check is not supported for %s: %v", h.name, err)
	default:
		t.Fatalf("Healthz.Check(%s) failed: %v", h.name, err)
	}
	h.get(t, gnoi.Healthz(), "Initial Healthz")
}

// get issues Healthz.Get for HC, which must report STATUS_HEALTHY. On failure
// the full component status, including subcomponents, is reported.
func (h *healthzTarget) get(t *testing.T, c hpb.HealthzClient, label string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	resp, err := c.Get(ctx, &hpb.GetRequest{Path: h.path})
	if err != nil {
		t.Errorf("health check %s: Healthz.Get(%s) failed: %v", label, h.name, err)
		return
	}
	if got := resp.GetComponent().GetStatus(); got != hpb.Status_STATUS_HEALTHY {
		t.Errorf("health check %s: Healthz.Get(%s) status got %v, want %v; component: %v", label, h.name, got, hpb.Status_STATUS_HEALTHY, resp.GetComponent())
	}
}

// checkNoNewUnhealthy reports s or any of its subcomponents that is
// STATUS_UNHEALTHY and was created after t2 (DUT time in ns).
func checkNoNewUnhealthy(t *testing.T, label, name string, s *hpb.ComponentStatus, t2 uint64) {
	t.Helper()
	if s.GetStatus() == hpb.Status_STATUS_UNHEALTHY && uint64(s.GetCreated().AsTime().UnixNano()) > t2 {
		t.Errorf("health check %s: Healthz.List(%s) reports STATUS_UNHEALTHY %q created at %v, after T2: %v", label, name, s.GetId(), s.GetCreated().AsTime(), s)
	}
	for _, sub := range s.GetSubcomponents() {
		checkNoNewUnhealthy(t, label, name, sub, t2)
	}
}

// round executes one Healthz round (Check if supported, Get, and List) after
// honoring the platform Healthz cooldown.
func (h *healthzTarget) round(t *testing.T, env *testArgs, label string, t2 uint64) {
	t.Helper()
	if wait := h.cooldown - time.Since(h.lastRound); wait > 0 {
		t.Logf("%s: waiting %v for the platform Healthz cooldown", label, wait)
		awaitDUTClock(t, env.dut, wait)
	}
	defer func() { h.lastRound = time.Now() }()
	t.Logf("%s for %s", label, h.name)
	if h.checkSupported {
		resp, err := h.check(t, env.gnoi.Healthz())
		if err != nil {
			t.Errorf("health check %s: Healthz.Check(%s) failed: %v", label, h.name, err)
		} else if got := resp.GetStatus().GetStatus(); got != hpb.Status_STATUS_HEALTHY {
			t.Errorf("health check %s: Healthz.Check(%s) status got %v, want %v; response: %v", label, h.name, got, hpb.Status_STATUS_HEALTHY, resp.GetStatus())
		}
	}
	h.get(t, env.gnoi.Healthz(), label)
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	list, err := env.gnoi.Healthz().List(ctx, &hpb.ListRequest{Path: h.path, IncludeAcknowledged: true})
	cancel()
	if err != nil {
		t.Errorf("health check %s: Healthz.List(%s) failed: %v", label, h.name, err)
		return
	}
	for _, s := range list.GetStatuses() {
		checkNoNewUnhealthy(t, label, h.name, s, t2)
	}
}

// dutTime returns the DUT time via gnoi.system.System.Time.
func (env *testArgs) dutTime(t *testing.T) (uint64, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	resp, err := env.gnoi.System().Time(ctx, &spb.TimeRequest{})
	if err != nil {
		return 0, fmt.Errorf("System.Time failed: %w", err)
	}
	return resp.GetTime(), nil
}

// systemIteration runs one System RPC iteration (Time, Ping, Traceroute) and
// returns the DUT time it read.
func (env *testArgs) systemIteration(t *testing.T, i int, prevTime uint64) uint64 {
	t.Helper()
	now, err := env.dutTime(t)
	if err != nil {
		t.Errorf("iteration %d: %v", i, err)
		return prevTime
	}
	dt := gnmi.Get(t, env.dut, gnmi.OC().System().CurrentDatetime().State())
	if now <= prevTime {
		t.Errorf("iteration %d: System.Time %d is not later than the previous value %d", i, now, prevTime)
	}
	if cur, err := time.Parse(time.RFC3339, dt); err != nil {
		t.Errorf("iteration %d: cannot parse current-datetime %q: %v", i, dt, err)
	} else if skew := cur.Sub(time.Unix(0, int64(now))).Abs(); skew > maxClockSkew {
		t.Errorf("iteration %d: System.Time differs from current-datetime %s by %v, want at most %v", i, dt, skew, maxClockSkew)
	}

	for _, p := range []struct {
		dst   string
		proto tpb.L3Protocol
	}{{atePort4.IPv4, tpb.L3Protocol_IPV4}, {atePort4.IPv6, tpb.L3Protocol_IPV6}} {
		if err := env.ping(p.dst, p.proto); err != nil {
			t.Errorf("iteration %d: %v", i, err)
		}
	}
	if err := env.traceroute(); err != nil {
		t.Errorf("iteration %d: %v", i, err)
	}
	return now
}

// ping runs System.Ping and verifies its final summary.
func (env *testArgs) ping(dst string, proto tpb.L3Protocol) error {
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	stream, err := env.gnoi.System().Ping(ctx, &spb.PingRequest{Destination: dst, Count: pingCount, L3Protocol: proto})
	if err != nil {
		return fmt.Errorf("System.Ping(%s) failed: %w", dst, err)
	}
	var summary *spb.PingResponse
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("System.Ping(%s) failed: %w", dst, err)
		}
		if resp.GetSent() != 0 {
			summary = resp
		}
	}
	if summary.GetSent() != pingCount || summary.GetReceived() != pingCount {
		return fmt.Errorf("System.Ping(%s) summary sent %d, received %d, want %d each", dst, summary.GetSent(), summary.GetReceived(), pingCount)
	}
	return nil
}

// traceroute runs System.Traceroute with max_ttl 1 and verifies the hop-1
// responses.
func (env *testArgs) traceroute() error {
	req := &spb.TracerouteRequest{Destination: atePort4.IPv4, MaxTtl: 1, L3Protocol: tpb.L3Protocol_IPV4, L4Protocol: spb.TracerouteRequest_ICMP}
	if deviations.TraceRouteL4ProtocolUDP(env.dut) {
		req.L4Protocol = spb.TracerouteRequest_UDP
		req.Destination = dutPort4.IPv4
	}
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	stream, err := env.gnoi.System().Traceroute(ctx, req)
	if err != nil {
		return fmt.Errorf("System.Traceroute(%s) failed: %w", req.GetDestination(), err)
	}
	hops := 0
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("System.Traceroute(%s) failed: %w", req.GetDestination(), err)
		}
		if resp.GetHop() != 1 {
			continue
		}
		hops++
		if resp.GetAddress() != req.GetDestination() {
			return fmt.Errorf("System.Traceroute(%s) hop 1 address got %q, want %q", req.GetDestination(), resp.GetAddress(), req.GetDestination())
		}
	}
	if hops == 0 {
		return fmt.Errorf("System.Traceroute(%s) returned no hop-1 response", req.GetDestination())
	}
	return nil
}

// uniqueFileName returns a per-run file name so that a file left by another
// run or user is never overwritten or deleted by this test.
func uniqueFileName() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("te_1_24_gnoi_blob_%d.bin", time.Now().UnixNano())
	}
	return fmt.Sprintf("te_1_24_gnoi_blob_%x.bin", b)
}

// fileCycle runs one Put/Stat/Get/Remove/Stat cycle with a new random payload.
func (env *testArgs) fileCycle(filePath string) error {
	payload := make([]byte, fileSize)
	if _, err := rand.Read(payload); err != nil {
		return fmt.Errorf("generating payload: %w", err)
	}
	digest := sha256.Sum256(payload)
	if err := env.filePut(filePath, payload, digest[:]); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	stat, err := env.gnoi.File().Stat(ctx, &fpb.StatRequest{Path: filePath})
	cancel()
	if err != nil {
		return fmt.Errorf("File.Stat(%s) failed: %w", filePath, err)
	}
	if len(stat.GetStats()) != 1 || stat.GetStats()[0].GetSize() != fileSize {
		return fmt.Errorf("File.Stat(%s) got %v, want one StatInfo with size %d", filePath, stat.GetStats(), fileSize)
	}
	if err := env.fileGet(filePath, digest[:]); err != nil {
		return err
	}
	if err := env.fileRemove(filePath); err != nil {
		return err
	}
	if err := env.fileStat(filePath); status.Code(err) != codes.NotFound {
		return fmt.Errorf("%s path=%q after Remove: got %v, want %v; RPC error: %v", fpb.File_Stat_FullMethodName, filePath, status.Code(err), codes.NotFound, err)
	}
	return nil
}

func (env *testArgs) filePut(filePath string, payload, digest []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), longGNOIRPCTimeout)
	defer cancel()
	stream, err := env.gnoi.File().Put(ctx)
	if err != nil {
		return fmt.Errorf("File.Put(%s) failed: %w", filePath, err)
	}
	reqs := []*fpb.PutRequest{{Request: &fpb.PutRequest_Open{Open: &fpb.PutRequest_Details{RemoteFile: filePath, Permissions: filePermissions}}}}
	for off := 0; off < len(payload); off += fileChunkSize {
		reqs = append(reqs, &fpb.PutRequest{Request: &fpb.PutRequest_Contents{Contents: payload[off:min(off+fileChunkSize, len(payload))]}})
	}
	reqs = append(reqs, &fpb.PutRequest{Request: &fpb.PutRequest_Hash{Hash: &tpb.HashType{Method: tpb.HashType_SHA256, Hash: digest}}})
	for _, r := range reqs {
		if err := stream.Send(r); err != nil {
			return fmt.Errorf("File.Put(%s) send failed: %w", filePath, err)
		}
	}
	if _, err := stream.CloseAndRecv(); err != nil {
		return fmt.Errorf("File.Put(%s) failed: %w", filePath, err)
	}
	return nil
}

func (env *testArgs) fileGet(filePath string, wantDigest []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), longGNOIRPCTimeout)
	defer cancel()
	stream, err := env.gnoi.File().Get(ctx, &fpb.GetRequest{RemoteFile: filePath})
	if err != nil {
		return fmt.Errorf("File.Get(%s) failed: %w", filePath, err)
	}
	h := sha256.New()
	h512 := sha512.New()
	hMD5 := md5.New()
	w := io.MultiWriter(h, h512, hMD5)
	size := 0
	var hash *tpb.HashType
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("File.Get(%s) failed: %w", filePath, err)
		}
		if c := resp.GetContents(); c != nil {
			size += len(c)
			w.Write(c)
		}
		if resp.GetHash() != nil {
			hash = resp.GetHash()
		}
	}
	got := h.Sum(nil)
	if size != fileSize || string(got) != string(wantDigest) {
		return fmt.Errorf("File.Get(%s) returned %d bytes with SHA-256 %x, want %d bytes with SHA-256 %x", filePath, size, got, fileSize, wantDigest)
	}
	// The final hash may use any method the DUT supports; verify it against the
	// received bytes independently of the SHA-256 check above.
	var computed []byte
	switch hash.GetMethod() {
	case tpb.HashType_SHA256:
		computed = got
	case tpb.HashType_SHA512:
		computed = h512.Sum(nil)
	case tpb.HashType_MD5:
		computed = hMD5.Sum(nil)
	default:
		return fmt.Errorf("File.Get(%s) final hash method got %v, want SHA256, SHA512, or MD5", filePath, hash.GetMethod())
	}
	if string(hash.GetHash()) != string(computed) {
		return fmt.Errorf("File.Get(%s) final %v hash %x does not match the received bytes %x", filePath, hash.GetMethod(), hash.GetHash(), computed)
	}
	return nil
}

func (env *testArgs) fileStat(filePath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	_, err := env.gnoi.File().Stat(ctx, &fpb.StatRequest{Path: filePath})
	return err
}

func (env *testArgs) fileRemove(filePath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gnoiRPCTimeout)
	defer cancel()
	if _, err := env.gnoi.File().Remove(ctx, &fpb.RemoveRequest{RemoteFile: filePath}); err != nil {
		return fmt.Errorf("File.Remove(%s) failed: %w", filePath, err)
	}
	return nil
}

// plqListState returns the state of plqID in LinkQualification.List and
// whether it is present.
func (env *testArgs) plqListState() (plqpb.QualificationState, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), plqRPCTimeout)
	defer cancel()
	resp, err := env.gnoi.LinkQualification().List(ctx, &plqpb.ListRequest{})
	if err != nil {
		return 0, false, fmt.Errorf("LinkQualification.List failed: %w", err)
	}
	for _, r := range resp.GetResults() {
		if r.GetId() == plqID {
			return r.GetState(), true, nil
		}
	}
	return 0, false, nil
}

func (env *testArgs) plqDelete() error {
	ctx, cancel := context.WithTimeout(context.Background(), plqRPCTimeout)
	defer cancel()
	resp, err := env.gnoi.LinkQualification().Delete(ctx, &plqpb.DeleteRequest{Ids: []string{plqID}})
	if err != nil {
		return fmt.Errorf("LinkQualification.Delete failed: %w", err)
	}
	if code := codes.Code(resp.GetResults()[plqID].GetCode()); code != codes.OK {
		return fmt.Errorf("LinkQualification.Delete result for %s got %v, want %v", plqID, code, codes.OK)
	}
	return nil
}

// awaitPLQRemoved verifies that plqID is no longer in LinkQualification.List
// after Delete. Platforms with LinkQualWaitAfterDeleteRequired acknowledge
// Delete before the result leaves List, so they are polled for up to
// port4UpTimeout.
func (env *testArgs) awaitPLQRemoved() error {
	deadline := time.Now().Add(port4UpTimeout)
	for {
		state, ok, err := env.plqListState()
		if err == nil && !ok {
			return nil
		}
		if !deviations.LinkQualWaitAfterDeleteRequired(env.dut) || time.Now().After(deadline) || state == plqpb.QualificationState_QUALIFICATION_STATE_ERROR {
			return fmt.Errorf("LinkQualification.List still contains %s after Delete (state %v, err: %v)", plqID, state, err)
		}
		time.Sleep(plqPollPeriod)
	}
}

// awaitPLQState polls LinkQualification.List every plqPollPeriod until plqID
// reports want, failing on QUALIFICATION_STATE_ERROR.
func (env *testArgs) awaitPLQState(t *testing.T, want plqpb.QualificationState, timeout time.Duration) {
	t.Helper()
	ticker := time.NewTicker(plqPollPeriod)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)
	for {
		state, ok, err := env.plqListState()
		switch {
		case err != nil:
			t.Errorf("checking link qualification state: %v", err)
		case !ok:
			t.Fatalf("LinkQualification.List does not contain %s", plqID)
		case state == plqpb.QualificationState_QUALIFICATION_STATE_ERROR:
			t.Fatalf("Qualification %s reports %v", plqID, state)
		case state == want:
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("Qualification %s did not report %v within %v (last state %v)", plqID, want, timeout, state)
		}
		<-ticker.C
	}
}

// awaitPort4Up waits until DUT port4 reports oper-status UP.
func (env *testArgs) awaitPort4Up(t *testing.T) {
	t.Helper()
	port4 := env.dut.Port(t, "port4").Name()
	if _, ok := gnmi.Watch(t, env.dut, gnmi.OC().Interface(port4).OperStatus().State(), port4UpTimeout, func(v *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		s, present := v.Val()
		return present && s == oc.Interface_OperStatus_UP
	}).Await(t); !ok {
		t.Errorf("port %s on the DUT did not return to oper-status UP within %v", port4, port4UpTimeout)
	}
}

// gribiRequest tracks one ModifyRequest and the AFTOperations it carries.
type gribiRequest struct {
	sentAt    time.Time
	ribFinal  bool
	ops       []*gribiOp
	remaining int
	done      chan struct{}
}

// gribiOp is the client-side state of one AFTOperation.
type gribiOp struct {
	id     uint64
	req    *gribiRequest
	status gribipb.AFTResult_Status
	fibAt  time.Time
	final  bool
	errMsg string
}

// gribiOpResult is a copy of the outcome of one AFTOperation.
type gribiOpResult struct {
	id      uint64
	sentAt  time.Time
	status  gribipb.AFTResult_Status
	latency time.Duration
	errMsg  string
}

type gribiSession struct {
	client       gribipb.GRIBIClient
	stream       gribipb.GRIBI_ModifyClient
	cancel       context.CancelFunc
	electionID   *gribipb.Uint128
	sendMu       sync.Mutex
	mu           sync.Mutex
	nextID       uint64
	ops          map[uint64]*gribiOp
	recvErr      error
	recvDone     chan struct{}
	closed       bool
	cancelReason string
	once         sync.Once
}

// newGRIBISession opens the Modify stream, negotiates SINGLE_PRIMARY,
// PRESERVE, and RIB_AND_FIB_ACK, and becomes the primary client.
func newGRIBISession(t *testing.T, dut *ondatra.DUTDevice) *gribiSession {
	t.Helper()
	client := dut.RawAPIs().GRIBI(t)
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.Modify(ctx)
	if err != nil {
		cancel()
		t.Fatalf("gRIBI.Modify() failed: %v", err)
	}
	s := &gribiSession{
		client:     client,
		stream:     stream,
		cancel:     cancel,
		electionID: &gribipb.Uint128{High: 0, Low: gribiElectionLow},
		ops:        make(map[uint64]*gribiOp),
		recvDone:   make(chan struct{}),
	}
	t.Cleanup(s.close)
	if err := s.negotiate(); err != nil {
		t.Fatalf("gRIBI session setup failed: %v", err)
	}
	go s.receive()
	return s
}

// recvWithTimeout receives one ModifyResponse, bounded by timeout.
func (s *gribiSession) recvWithTimeout(timeout time.Duration) (*gribipb.ModifyResponse, error) {
	type result struct {
		resp *gribipb.ModifyResponse
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := s.stream.Recv()
		ch <- result{resp, err}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.resp, r.err
	case <-timer.C:
		return nil, fmt.Errorf("no ModifyResponse within %v", timeout)
	}
}

func (s *gribiSession) negotiate() error {
	if err := s.stream.Send(&gribipb.ModifyRequest{
		Params: &gribipb.SessionParameters{
			Redundancy:  gribipb.SessionParameters_SINGLE_PRIMARY,
			Persistence: gribipb.SessionParameters_PRESERVE,
			AckType:     gribipb.SessionParameters_RIB_AND_FIB_ACK,
		},
	}); err != nil {
		return fmt.Errorf("sending SessionParameters: %w", err)
	}
	resp, err := s.recvWithTimeout(rpcTimeout)
	if err != nil {
		return fmt.Errorf("receiving SessionParameters result: %w", err)
	}
	if got := resp.GetSessionParamsResult().GetStatus(); got != gribipb.SessionParametersResult_OK {
		return fmt.Errorf("SessionParameters result got %v, want %v", got, gribipb.SessionParametersResult_OK)
	}
	// The DUT keeps the highest election ID it has seen (for example from a
	// previous run), so if it reports a higher ID, retry with that ID + 1.
	for attempt := 0; ; attempt++ {
		if err := s.stream.Send(&gribipb.ModifyRequest{ElectionId: s.electionID}); err != nil {
			return fmt.Errorf("sending election ID: %w", err)
		}
		resp, err = s.recvWithTimeout(rpcTimeout)
		if err != nil {
			return fmt.Errorf("receiving election ID result: %w", err)
		}
		got := resp.GetElectionId()
		if proto.Equal(got, s.electionID) {
			return nil
		}
		if attempt > 0 || compareElectionIDs(got, s.electionID) < 0 {
			return fmt.Errorf("client is not primary: server election ID got %v, want %v", got, s.electionID)
		}
		next, ok := incrementElectionID(got)
		if !ok {
			return fmt.Errorf("cannot exceed server election ID %v", got)
		}
		s.electionID = next
	}
}

// compareElectionIDs returns -1, 0, or 1 if a is lower than, equal to, or
// higher than b.
func compareElectionIDs(a, b *gribipb.Uint128) int {
	switch {
	case a.GetHigh() != b.GetHigh():
		return cmp.Compare(a.GetHigh(), b.GetHigh())
	default:
		return cmp.Compare(a.GetLow(), b.GetLow())
	}
}

// incrementElectionID returns id + 1, or false if id is the maximum value.
func incrementElectionID(id *gribipb.Uint128) (*gribipb.Uint128, bool) {
	switch {
	case id.GetLow() < math.MaxUint64:
		return &gribipb.Uint128{High: id.GetHigh(), Low: id.GetLow() + 1}, true
	case id.GetHigh() < math.MaxUint64:
		return &gribipb.Uint128{High: id.GetHigh() + 1}, true
	default:
		return nil, false
	}
}

// receive processes ModifyResponses until the stream ends. It runs in its own
// goroutine and never uses *testing.T.
func (s *gribiSession) receive() {
	defer close(s.recvDone)
	for {
		resp, err := s.stream.Recv()
		if err != nil {
			s.mu.Lock()
			s.recvErr = err
			s.mu.Unlock()
			return
		}
		now := time.Now()
		s.mu.Lock()
		for _, r := range resp.GetResult() {
			op, ok := s.ops[r.GetId()]
			if !ok || op.final {
				continue
			}
			op.status = r.GetStatus()
			switch r.GetStatus() {
			case gribipb.AFTResult_RIB_PROGRAMMED:
				if op.req.ribFinal {
					s.finishLocked(op)
				}
			case gribipb.AFTResult_FIB_PROGRAMMED:
				op.fibAt = now
				s.finishLocked(op)
			case gribipb.AFTResult_FAILED, gribipb.AFTResult_FIB_FAILED:
				op.errMsg = r.GetErrorDetails().GetErrorMessage()
				s.finishLocked(op)
			}
		}
		s.mu.Unlock()
	}
}

func (s *gribiSession) finishLocked(op *gribiOp) {
	op.final = true
	op.req.remaining--
	if op.req.remaining == 0 {
		close(op.req.done)
	}
}

// send sends one ModifyRequest carrying an operation of type op for each
// entry. It is safe for concurrent use.
func (s *gribiSession) send(entries []fluent.GRIBIEntry, op gribipb.AFTOperation_Operation, ribFinal bool) (*gribiRequest, error) {
	req := &gribiRequest{ribFinal: ribFinal, remaining: len(entries), done: make(chan struct{})}
	mr := &gribipb.ModifyRequest{}
	s.mu.Lock()
	for _, e := range entries {
		p, err := e.OpProto()
		if err != nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("building AFTOperation: %w", err)
		}
		s.nextID++
		p.Id = s.nextID
		p.Op = op
		p.ElectionId = s.electionID
		mr.Operation = append(mr.Operation, p)
		o := &gribiOp{id: p.GetId(), req: req}
		s.ops[o.id] = o
		req.ops = append(req.ops, o)
	}
	s.mu.Unlock()

	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	req.sentAt = time.Now()
	if err := s.stream.Send(mr); err != nil {
		return nil, fmt.Errorf("sending ModifyRequest: %w", err)
	}
	return req, nil
}

// await waits until every operation of reqs has a final result.
func (s *gribiSession) await(ctx context.Context, reqs ...*gribiRequest) error {
	for _, r := range reqs {
		select {
		case <-r.done:
		case <-s.recvDone:
			select {
			case <-r.done:
			default:
				return fmt.Errorf("gRIBI Modify stream closed while awaiting acknowledgements: %v", s.streamErr())
			}
		case <-ctx.Done():
			return fmt.Errorf("gRIBI acknowledgements not received: %w", ctx.Err())
		}
	}
	return nil
}

// collect returns the results of the operations of reqs and stops tracking
// them.
func (s *gribiSession) collect(reqs ...*gribiRequest) []gribiOpResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res []gribiOpResult
	for _, r := range reqs {
		for _, op := range r.ops {
			or := gribiOpResult{id: op.id, sentAt: r.sentAt, status: op.status, errMsg: op.errMsg}
			if !op.fibAt.IsZero() {
				or.latency = op.fibAt.Sub(r.sentAt)
			}
			res = append(res, or)
			delete(s.ops, op.id)
		}
	}
	return res
}

// streamErr returns the error that ended the Modify stream, or nil if it is
// still open.
func (s *gribiSession) streamErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recvErr
}

// streamHealthy checks if the Modify stream is still healthy,
// returning an error if it has been closed or cancelled.
func (s *gribiSession) streamHealthy() error {
	select {
	case <-s.recvDone:
		s.mu.Lock()
		reason := s.cancelReason
		s.mu.Unlock()
		if reason != "" {
			return fmt.Errorf("gRIBI Modify stream cancelled by the test (%s): %v", reason, s.streamErr())
		}
		return fmt.Errorf("gRIBI Modify stream closed by the DUT: %v", s.streamErr())
	default:
		return nil
	}
}

// cancelStream cancels the Modify stream from the test and records why. Only
// the first reason is kept.
func (s *gribiSession) cancelStream(reason string) {
	s.mu.Lock()
	if s.cancelReason == "" {
		s.cancelReason = reason
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *gribiSession) close() {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.cancel()
		<-s.recvDone
	})
}

// flush flushes ni using the client's election ID, falling back to override.
func (s *gribiSession) flush(ni string) error {
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	resp, err := s.client.Flush(ctx, &gribipb.FlushRequest{
		NetworkInstance: &gribipb.FlushRequest_Name{Name: ni},
		Election:        &gribipb.FlushRequest_Id{Id: s.electionID},
	})
	if err != nil {
		resp, err = s.client.Flush(ctx, &gribipb.FlushRequest{
			NetworkInstance: &gribipb.FlushRequest_Name{Name: ni},
			Election:        &gribipb.FlushRequest_Override{Override: &gribipb.Empty{}},
		})
	}
	if err != nil {
		return fmt.Errorf("gRIBI.Flush(%s) failed: %w", ni, err)
	}
	if resp.GetResult() != gribipb.FlushResponse_OK {
		return fmt.Errorf("gRIBI.Flush(%s) result got %v, want %v", ni, resp.GetResult(), gribipb.FlushResponse_OK)
	}
	return nil
}

// get returns all AFT entries of ni via gRIBI.Get.
func (s *gribiSession) get(ni string) ([]*gribipb.AFTEntry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	stream, err := s.client.Get(ctx, &gribipb.GetRequest{
		NetworkInstance: &gribipb.GetRequest_Name{Name: ni},
		Aft:             gribipb.AFTType_ALL,
	})
	if err != nil {
		return nil, fmt.Errorf("gRIBI.Get(%s) failed: %w", ni, err)
	}
	var entries []*gribipb.AFTEntry
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, fmt.Errorf("gRIBI.Get(%s) receive failed: %w", ni, err)
		}
		entries = append(entries, resp.GetEntry()...)
	}
}

// p4rtSession is the primary P4RT controller session.
type p4rtSession struct {
	client            *p4rt_client.P4RTClient
	stream            string
	electionID        *p4v1pb.Uint128
	arbBase           uint64
	pPre              *p4v1pb.ForwardingPipelineConfig
	ePre              []*p4v1pb.TableEntry
	pipelineInstalled bool
}

// newP4RTSession opens the StreamChannel and completes primary arbitration.
func newP4RTSession(t *testing.T, dut *ondatra.DUTDevice) *p4rtSession {
	t.Helper()
	client := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
	if err := client.P4rtClientSet(dut.RawAPIs().P4RT(t)); err != nil {
		t.Fatalf("Could not initialize P4RT client: %v", err)
	}
	s := &p4rtSession{
		client:     client,
		stream:     p4rtStreamName,
		electionID: &p4v1pb.Uint128{High: 0, Low: p4rtElectionLow},
	}
	t.Cleanup(s.close)
	params := &p4rt_client.P4RTStreamParameters{
		Name:        s.stream,
		DeviceId:    p4rtDeviceID,
		ElectionIdH: s.electionID.GetHigh(),
		ElectionIdL: s.electionID.GetLow(),
	}
	if err := p4rtutils.StreamArbitrate(client, params, rpcTimeout); err != nil {
		t.Fatalf("P4RT primary arbitration failed: %v", err)
	}
	st := client.StreamChannelGet(&s.stream)
	if st == nil {
		t.Fatalf("P4RT stream %q not found after arbitration", s.stream)
	}
	st.SetPacketQSize(packetInQueueSize)
	s.arbBase = st.GetArbCounters().RxArbCntr
	return s
}

func (s *p4rtSession) close() {
	name := s.stream
	s.client.StreamChannelDestroy(&name)
}

func (s *p4rtSession) write(updates []*p4v1pb.Update) error {
	return s.client.Write(&p4v1pb.WriteRequest{
		DeviceId:   p4rtDeviceID,
		ElectionId: s.electionID,
		Updates:    updates,
		Atomicity:  p4v1pb.WriteRequest_CONTINUE_ON_ERROR,
	})
}

// readNonConst returns the non-const entries of acl_wbb_ingress_table.
func (s *p4rtSession) readNonConst() ([]*p4v1pb.TableEntry, error) {
	return s.readNonConstTables([]uint32{wbbTableID})
}

// readNonConstTables returns the non-const, non-default entries of tableIDs.
func (s *p4rtSession) readNonConstTables(tableIDs []uint32) ([]*p4v1pb.TableEntry, error) {
	var entries []*p4v1pb.TableEntry
	for _, id := range tableIDs {
		entities, err := p4rtutils.ReadTableEntries(s.client, p4rtDeviceID, id)
		if err != nil {
			return nil, fmt.Errorf("reading table %d: %w", id, err)
		}
		for _, e := range entities {
			if te := e.GetTableEntry(); te != nil && !te.GetIsConst() && !te.GetIsDefaultAction() {
				entries = append(entries, te)
			}
		}
	}
	return entries, nil
}

// pipelineTableIDs returns the IDs of the tables defined by cfg.
func pipelineTableIDs(cfg *p4v1pb.ForwardingPipelineConfig) []uint32 {
	var ids []uint32
	for _, tbl := range cfg.GetP4Info().GetTables() {
		ids = append(ids, tbl.GetPreamble().GetId())
	}
	return ids
}

// entryTableIDs returns the sorted, unique table IDs of entries.
func entryTableIDs(entries []*p4v1pb.TableEntry) []uint32 {
	var ids []uint32
	for _, e := range entries {
		ids = append(ids, e.GetTableId())
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// deleteEntries deletes entries from acl_wbb_ingress_table.
func (s *p4rtSession) deleteEntries(entries []*p4v1pb.TableEntry) error {
	return s.writeEntries(entries, p4v1pb.Update_DELETE)
}

func (s *p4rtSession) writeEntries(entries []*p4v1pb.TableEntry, typ p4v1pb.Update_Type) error {
	if len(entries) == 0 {
		return nil
	}
	updates := make([]*p4v1pb.Update, 0, len(entries))
	for _, e := range entries {
		updates = append(updates, &p4v1pb.Update{
			Type:   typ,
			Entity: &p4v1pb.Entity{Entity: &p4v1pb.Entity_TableEntry{TableEntry: e}},
		})
	}
	return s.write(updates)
}

// savePreTestState records the pre-test pipeline and non-const table entries.
func (s *p4rtSession) savePreTestState(t *testing.T) {
	t.Helper()
	resp, err := s.client.GetForwardingPipelineConfig(&p4v1pb.GetForwardingPipelineConfigRequest{
		DeviceId:     p4rtDeviceID,
		ResponseType: p4v1pb.GetForwardingPipelineConfigRequest_ALL,
	})
	switch status.Code(err) {
	case codes.OK:
	case codes.FailedPrecondition, codes.NotFound:
		t.Logf("No pre-test P4RT pipeline configured: %v", err)
		return
	default:
		t.Fatalf("P4Runtime.GetForwardingPipelineConfig failed: %v", err)
	}
	if cfg := resp.GetConfig(); cfg.GetP4Info() == nil && len(cfg.GetP4DeviceConfig()) == 0 {
		t.Log("No pre-test P4RT pipeline configured")
		return
	}
	s.pPre = resp.GetConfig()
	tableIDs := pipelineTableIDs(s.pPre)
	if len(tableIDs) == 0 {
		t.Fatal("Pre-test P4RT pipeline has no p4info tables; cannot record its entries before replacing it")
	}
	entries, err := s.readNonConstTables(tableIDs)
	if err != nil {
		t.Fatalf("P4Runtime.Read of pre-test table entries failed: %v", err)
	}
	s.ePre = entries
	t.Logf("Recorded pre-test P4RT pipeline and %d non-const entries across %d tables", len(entries), len(tableIDs))
}

// pushPipeline pushes the WBB pipeline and removes any non-const entries the
// platform installed, adding them to E_pre.
func (s *p4rtSession) pushPipeline(t *testing.T) {
	t.Helper()
	p4Info, err := utils.P4InfoLoad(p4InfoFile)
	if err != nil {
		t.Fatalf("Could not load p4info file %q: %v", *p4InfoFile, err)
	}
	if err := s.client.SetForwardingPipelineConfig(p4rtutils.SetForwardingPipelineConfigGet(p4rtDeviceID, s.electionID, p4Info, p4rtCookie)); err != nil {
		t.Fatalf("P4Runtime.SetForwardingPipelineConfig failed: %v", err)
	}
	s.pipelineInstalled = true
	entries, err := s.readNonConst()
	if err != nil {
		t.Fatalf("P4Runtime.Read of acl_wbb_ingress_table failed: %v", err)
	}
	if len(entries) == 0 {
		return
	}
	t.Logf("Deleting %d platform-installed non-const acl_wbb_ingress_table entries", len(entries))
	s.ePre = append(s.ePre, entries...)
	if err := s.deleteEntries(entries); err != nil {
		t.Fatalf("P4Runtime.Write DELETE of platform-installed entries failed: %v", err)
	}
	if entries, err = s.readNonConst(); err != nil || len(entries) != 0 {
		t.Fatalf("P4Runtime.Read after DELETE: got %d non-const entries (err: %v), want 0", len(entries), err)
	}
}

// restore deletes all non-const entries, re-pushes P_pre if it was present,
// and re-inserts E_pre.
func (s *p4rtSession) restore(t *testing.T) {
	t.Helper()

	if !s.pipelineInstalled {
		t.Log("Cleanup: the test P4RT pipeline was not installed; leaving the pre-test P4RT state untouched")
		return
	}

	if entries, err := s.readNonConst(); err != nil {
		t.Errorf("cleanup: P4Runtime.Read failed: %v", err)
	} else if err := s.deleteEntries(entries); err != nil {
		t.Errorf("cleanup: P4Runtime.Write DELETE failed: %v", err)
	}
	if s.pPre != nil {
		if err := s.client.SetForwardingPipelineConfig(&p4v1pb.SetForwardingPipelineConfigRequest{
			DeviceId:   p4rtDeviceID,
			ElectionId: s.electionID,
			Action:     p4v1pb.SetForwardingPipelineConfigRequest_VERIFY_AND_COMMIT,
			Config:     s.pPre,
		}); err != nil {
			t.Errorf("cleanup: re-pushing pre-test P4RT pipeline failed: %v", err)
		}
	}
	if len(s.ePre) == 0 {
		return
	}
	tableIDs := entryTableIDs(s.ePre)
	current, err := s.readNonConstTables(tableIDs)
	if err != nil {
		t.Errorf("cleanup: P4Runtime.Read failed: %v", err)
		return
	}
	present := entryKeySet(current)
	var missing []*p4v1pb.TableEntry
	for _, e := range s.ePre {
		if !present[tableEntryKey(e)] {
			missing = append(missing, e)
		}
	}
	if err := s.writeEntries(missing, p4v1pb.Update_INSERT); err != nil {
		t.Errorf("cleanup: re-inserting pre-test entries failed: %v", err)
	}
	if current, err = s.readNonConstTables(tableIDs); err != nil {
		t.Errorf("cleanup: P4Runtime.Read failed: %v", err)
		return
	}
	got, want := entryKeySet(current), entryKeySet(s.ePre)
	if len(got) != len(want) {
		t.Errorf("cleanup: tables %v have %d non-const entries, want %d (E_pre)", tableIDs, len(got), len(want))
	}
	for _, e := range s.ePre {
		if !got[tableEntryKey(e)] {
			t.Errorf("cleanup: pre-test entry of table %d not restored: %v", e.GetTableId(), e.GetMatch())
		}
	}
}

// streamHealthy reports an error if the StreamChannel was closed or the
// client lost primary arbitration (README W6 - P4RT session).
func (s *p4rtSession) streamHealthy() error {
	if err := p4rtutils.StreamTermErr(s.client.StreamTermErr); err != nil {
		return fmt.Errorf("P4RT StreamChannel terminated: %w", err)
	}
	name := s.stream
	st := s.client.StreamChannelGet(&name)
	if st == nil {
		return fmt.Errorf("P4RT StreamChannel %q is closed", s.stream)
	}
	if got := st.GetArbCounters().RxArbCntr; got != s.arbBase {
		return fmt.Errorf("P4RT arbitration changed: received %d arbitration updates after setup, want 0", got-s.arbBase)
	}
	return nil
}

// packetCounters returns the PacketIn counters of the StreamChannel.
func (s *p4rtSession) packetCounters() p4rt_client.P4RTPacketCounters {
	name := s.stream
	st := s.client.StreamChannelGet(&name)
	if st == nil {
		return p4rt_client.P4RTPacketCounters{}
	}
	return *st.GetPacketCounters()
}

// packetIns returns the queued PacketIn messages, waiting up to timeout until
// the stream has received minSeq messages in total.
func (s *p4rtSession) packetIns(minSeq uint64, timeout time.Duration) []*p4rt_client.P4RTPacketInfo {
	name := s.stream
	_, pkts, _ := s.client.StreamChannelGetPackets(&name, minSeq, timeout)
	return pkts
}

// tableEntryKey returns a deterministic key of the match fields and priority
// of a table entry.
func tableEntryKey(e *p4v1pb.TableEntry) string {
	k := &p4v1pb.TableEntry{TableId: e.GetTableId(), Priority: e.GetPriority(), Match: slices.Clone(e.GetMatch())}
	sort.Slice(k.Match, func(i, j int) bool { return k.Match[i].GetFieldId() < k.Match[j].GetFieldId() })
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(k)
	if err != nil {
		return k.String()
	}
	return string(b)
}

func entryKeySet(entries []*p4v1pb.TableEntry) map[string]bool {
	set := make(map[string]bool, len(entries))
	for _, e := range entries {
		set[tableEntryKey(e)] = true
	}
	return set
}

// operEvent is an oper-status update received on S1.
type operEvent struct {
	at    time.Time
	intf  string
	value string
}

// gnmiMonitor is the persistent gNMI.Subscribe STREAM subscription S1.
type gnmiMonitor struct {
	cancel context.CancelFunc
	done   chan struct{}
	synced chan struct{}
	once   sync.Once

	mu          sync.Mutex
	err         error
	closing     bool
	syncedSet   bool
	windowStart time.Time
	operLatest  map[string]string
	operEvents  []operEvent
	sampleLast  map[string]time.Time
	sampleGap   map[string]time.Duration
	nhgValue    map[string]uint64
	nhgChanges  []string
	nhgBaseline map[string]uint64
}

// monitorReport summarizes S1 over one measurement window.
type monitorReport struct {
	err        error
	operEvents []operEvent
	operLatest map[string]string
	maxGap     map[string]time.Duration
	nhgChanges []string
}

func gnmiPath(elems ...*gpb.PathElem) *gpb.Path {
	return &gpb.Path{Origin: "openconfig", Elem: elems}
}

func elem(name string, keys ...string) *gpb.PathElem {
	e := &gpb.PathElem{Name: name}
	if len(keys) == 2 {
		e.Key = map[string]string{keys[0]: keys[1]}
	}
	return e
}

// newGNMIMonitor creates and starts a new gNMI monitor for the specified DUT,
// perational ports, sample ports, network instance, and next-hop group baseline.
func newGNMIMonitor(t *testing.T, dut *ondatra.DUTDevice, operPorts, samplePorts []string, ni string, nhgBaseline map[string]uint64) *gnmiMonitor {
	t.Helper()
	var subs []*gpb.Subscription
	for _, p := range operPorts {
		subs = append(subs, &gpb.Subscription{
			Path: gnmiPath(elem("interfaces"), elem("interface", "name", p), elem("state"), elem("oper-status")),
			Mode: gpb.SubscriptionMode_ON_CHANGE,
		})
	}
	for _, p := range samplePorts {
		for _, leaf := range []string{"in-pkts", "out-pkts"} {
			subs = append(subs, &gpb.Subscription{
				Path:              gnmiPath(elem("interfaces"), elem("interface", "name", p), elem("state"), elem("counters"), elem(leaf)),
				Mode:              gpb.SubscriptionMode_SAMPLE,
				SampleInterval:    uint64(counterSampleInterval.Nanoseconds()),
				SuppressRedundant: false,
			})
		}
	}
	for _, a := range []struct{ afi, entry, prefix string }{
		{"ipv4-unicast", "ipv4-entry", protectedV4Prefix},
		{"ipv6-unicast", "ipv6-entry", protectedV6Prefix},
	} {
		subs = append(subs, &gpb.Subscription{
			Path: gnmiPath(elem("network-instances"), elem("network-instance", "name", ni), elem("afts"),
				elem(a.afi), elem(a.entry, "prefix", a.prefix), elem("state"), elem("next-hop-group")),
			Mode: gpb.SubscriptionMode_ON_CHANGE,
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	sub, err := dut.RawAPIs().GNMI(t).Subscribe(ctx)
	if err != nil {
		cancel()
		t.Fatalf("gNMI.Subscribe (S1) failed: %v", err)
	}
	m := &gnmiMonitor{
		cancel:      cancel,
		done:        make(chan struct{}),
		synced:      make(chan struct{}),
		operLatest:  make(map[string]string),
		sampleLast:  make(map[string]time.Time),
		sampleGap:   make(map[string]time.Duration),
		nhgValue:    make(map[string]uint64),
		nhgBaseline: nhgBaseline,
	}
	if err := sub.Send(&gpb.SubscribeRequest{Request: &gpb.SubscribeRequest_Subscribe{Subscribe: &gpb.SubscriptionList{
		Mode:         gpb.SubscriptionList_STREAM,
		Encoding:     gpb.Encoding_PROTO,
		Subscription: subs,
	}}}); err != nil {
		cancel()
		t.Fatalf("Sending S1 SubscribeRequest failed: %v", err)
	}
	go m.receive(sub)
	timer := time.NewTimer(rpcTimeout)
	defer timer.Stop()
	select {
	case <-m.synced:
	case <-m.done:
		t.Fatalf("S1 closed before sync_response: %v", m.report(time.Now()).err)
	case <-timer.C:
		m.close()
		t.Fatalf("S1 did not send sync_response within %v", rpcTimeout)
	}
	if err := m.checkInitialNHG(); err != nil {
		m.close()
		t.Fatalf("S1 initial state: %v", err)
	}
	return m
}

// checkInitialNHG verifies that the initial next-hop-group values match the baseline.
func (m *gnmiMonitor) checkInitialNHG() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(m.nhgBaseline)) {
		want := m.nhgBaseline[k]
		got, ok := m.nhgValue[k]
		if !ok {
			return fmt.Errorf("no initial next-hop-group value received for %s, want %d", k, want)
		}
		if got != want {
			return fmt.Errorf("initial next-hop-group of %s got %d, want verified baseline %d", k, got, want)
		}
	}
	return nil
}

// receive processes SubscribeResponses until the stream ends. It runs in its
// own goroutine and never uses *testing.T.
func (m *gnmiMonitor) receive(sub gpb.GNMI_SubscribeClient) {
	defer close(m.done)
	for {
		resp, err := sub.Recv()
		if err != nil {
			m.mu.Lock()
			if !m.closing {
				m.err = err
			}
			m.mu.Unlock()
			return
		}
		now := time.Now()
		if resp.GetSyncResponse() {
			m.mu.Lock()
			if !m.syncedSet {
				m.syncedSet = true
				close(m.synced)
			}
			m.mu.Unlock()
			continue
		}
		n := resp.GetUpdate()
		if n == nil {
			continue
		}
		m.mu.Lock()
		for _, u := range n.GetUpdate() {
			m.handleUpdateLocked(now, append(slices.Clone(n.GetPrefix().GetElem()), u.GetPath().GetElem()...), u.GetVal())
		}
		for _, d := range n.GetDelete() {
			m.handleDeleteLocked(append(slices.Clone(n.GetPrefix().GetElem()), d.GetElem()...))
		}
		m.mu.Unlock()
	}
}

func keyOf(elems []*gpb.PathElem, name, key string) string {
	for _, e := range elems {
		if e.GetName() == name {
			return e.GetKey()[key]
		}
	}
	return ""
}

func (m *gnmiMonitor) handleUpdateLocked(now time.Time, elems []*gpb.PathElem, val *gpb.TypedValue) {
	if len(elems) == 0 {
		return
	}
	switch leaf := elems[len(elems)-1].GetName(); leaf {
	case "oper-status":
		intf := keyOf(elems, "interface", "name")
		v := typedString(val)
		m.operLatest[intf] = v
		if m.syncedSet {
			m.operEvents = append(m.operEvents, operEvent{at: now, intf: intf, value: v})
		}
	case "in-pkts", "out-pkts":
		k := keyOf(elems, "interface", "name") + "|" + leaf
		if last, ok := m.sampleLast[k]; ok && !m.windowStart.IsZero() && now.After(m.windowStart) {
			m.sampleGap[k] = max(m.sampleGap[k], now.Sub(last))
		}
		m.sampleLast[k] = now
	case "next-hop-group":
		k := keyOf(elems, "ipv4-entry", "prefix") + keyOf(elems, "ipv6-entry", "prefix")
		v, ok := typedUint(val)
		if !ok {
			m.nhgChanges = append(m.nhgChanges, fmt.Sprintf("%s next-hop-group has an unparseable value %v", k, val))
			return
		}
		if old, seen := m.nhgValue[k]; seen && old != v {
			m.nhgChanges = append(m.nhgChanges, fmt.Sprintf("%s next-hop-group changed from %d to %d", k, old, v))
		}
		m.nhgValue[k] = v
	}
}

func (m *gnmiMonitor) handleDeleteLocked(elems []*gpb.PathElem) {
	k := keyOf(elems, "ipv4-entry", "prefix") + keyOf(elems, "ipv6-entry", "prefix")
	if k == protectedV4Prefix || k == protectedV6Prefix {
		m.nhgChanges = append(m.nhgChanges, fmt.Sprintf("%s next-hop-group deleted", k))
		delete(m.nhgValue, k)
	}
}

func typedString(v *gpb.TypedValue) string {
	if s := v.GetStringVal(); s != "" {
		return s
	}
	return strings.Trim(string(v.GetJsonIetfVal())+string(v.GetJsonVal()), `"`)
}

// typedUint returns the unsigned value of v and whether it could be parsed.
func typedUint(v *gpb.TypedValue) (uint64, bool) {
	switch x := v.GetValue().(type) {
	case *gpb.TypedValue_UintVal:
		return x.UintVal, true
	case *gpb.TypedValue_IntVal:
		if x.IntVal >= 0 {
			return uint64(x.IntVal), true
		}
		return 0, false
	}
	var u uint64
	if _, err := fmt.Sscan(strings.Trim(string(v.GetJsonIetfVal())+string(v.GetJsonVal()), `"`), &u); err != nil {
		return 0, false
	}
	return u, true
}

// beginWindow resets the per-window state of S1.
func (m *gnmiMonitor) beginWindow() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.windowStart = time.Now()
	m.operEvents = nil
	m.nhgChanges = nil
	m.sampleGap = make(map[string]time.Duration)
}

// report returns the S1 state of the current window ending at end.
func (m *gnmiMonitor) report(end time.Time) monitorReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := monitorReport{
		err:        m.err,
		operEvents: slices.Clone(m.operEvents),
		operLatest: make(map[string]string, len(m.operLatest)),
		maxGap:     make(map[string]time.Duration, len(m.sampleLast)),
		nhgChanges: slices.Clone(m.nhgChanges),
	}
	for _, k := range slices.Sorted(maps.Keys(m.nhgBaseline)) {
		got, ok := m.nhgValue[k]
		switch {
		case !ok:
			r.nhgChanges = append(r.nhgChanges, fmt.Sprintf("%s next-hop-group: no S1 value, want verified baseline %d", k, m.nhgBaseline[k]))
		case got != m.nhgBaseline[k]:
			r.nhgChanges = append(r.nhgChanges, fmt.Sprintf("%s next-hop-group is %d, want verified baseline %d", k, got, m.nhgBaseline[k]))
		}
	}
	for k, v := range m.operLatest {
		r.operLatest[k] = v
	}
	for k, last := range m.sampleLast {
		r.maxGap[k] = max(m.sampleGap[k], end.Sub(last))
	}
	select {
	case <-m.done:
		if r.err == nil {
			r.err = errors.New("S1 subscription ended")
		}
	default:
	}
	return r
}

func (m *gnmiMonitor) close() {
	m.once.Do(func() {
		m.mu.Lock()
		m.closing = true
		m.mu.Unlock()
		m.cancel()
		<-m.done
	})
}

// componentState is the stability state of one component.
type componentState struct {
	oper              oc.E_PlatformTypes_COMPONENT_OPER_STATUS
	lastReboot        uint64
	lastRebootPresent bool
}

type processState struct {
	name      string
	startTime uint64
}

// stabilitySnapshot is the DUT stability snapshot S0.
type stabilitySnapshot struct {
	bootTime   uint64
	processes  map[uint64]processState
	components map[string]componentState
}

func readProcesses(t *testing.T, dut *ondatra.DUTDevice) map[uint64]processState {
	t.Helper()
	procs := make(map[uint64]processState)
	for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().System().ProcessAny().State()) {
		p, ok := v.Val()
		if !ok || p == nil || p.GetName() == "" || p.Pid == nil || p.StartTime == nil {
			continue
		}
		procs[p.GetPid()] = processState{name: p.GetName(), startTime: p.GetStartTime()}
	}
	return procs
}

func readComponentStates(t *testing.T, dut *ondatra.DUTDevice, names []string) map[string]componentState {
	t.Helper()
	states := make(map[string]componentState, len(names))
	for _, n := range names {
		c := gnmi.OC().Component(n)
		oper, _ := gnmi.Lookup(t, dut, c.OperStatus().State()).Val()
		lastReboot, present := gnmi.Lookup(t, dut, c.LastRebootTime().State()).Val()
		states[n] = componentState{oper: oper, lastReboot: lastReboot, lastRebootPresent: present}
	}
	return states
}

// captureStability captures S0: boot-time, the stable process set (identical
// name, pid, and start-time in two reads taken 60 s apart), and the oper-status
// and last-reboot-time of the monitored components.
func captureStability(t *testing.T, dut *ondatra.DUTDevice) *stabilitySnapshot {
	t.Helper()
	s0 := &stabilitySnapshot{
		bootTime:  gnmi.Get(t, dut, gnmi.OC().System().BootTime().State()),
		processes: make(map[uint64]processState),
	}
	first := readProcesses(t, dut)
	awaitDUTClock(t, dut, stableProcessInterval)
	second := readProcesses(t, dut)
	ignored := 0
	for pid, p := range first {
		if transientProcessName.MatchString(p.name) {
			ignored++
			continue
		}
		if q, ok := second[pid]; ok && q == p {
			s0.processes[pid] = p
		}
	}
	if ignored > 0 {
		t.Logf("S0: ignoring %d known transient helper processes", ignored)
	}
	if len(s0.processes) == 0 {
		t.Fatal("No stable process found in /system/processes/process")
	}
	var names []string
	for _, typ := range stabilityComponentTypes {
		names = append(names, components.FindComponentsByType(t, dut, typ)...)
	}
	s0.components = readComponentStates(t, dut, names)
	t.Logf("S0: boot-time %d, %d stable processes, %d components", s0.bootTime, len(s0.processes), len(s0.components))
	return s0
}

// verifyStability compares the current DUT state with S0 (README W9 - Stability).
func verifyStability(t *testing.T, dut *ondatra.DUTDevice, s0 *stabilitySnapshot) []error {
	t.Helper()
	var errs []error
	if got := gnmi.Get(t, dut, gnmi.OC().System().BootTime().State()); got != s0.bootTime {
		errs = append(errs, fmt.Errorf("/system/state/boot-time got %d, want %d", got, s0.bootTime))
	}
	procs := readProcesses(t, dut)
	for pid, want := range s0.processes {
		if got, ok := procs[pid]; !ok || got != want {
			errs = append(errs, fmt.Errorf("stable process %q (pid %d, start-time %d) not present with the same pid and start-time", want.name, pid, want.startTime))
		}
	}
	names := make([]string, 0, len(s0.components))
	for n := range s0.components {
		names = append(names, n)
	}
	sort.Strings(names)
	current := readComponentStates(t, dut, names)
	for _, n := range names {
		if got, want := current[n], s0.components[n]; got != want {
			errs = append(errs, fmt.Errorf("component %s state got %+v, want %+v", n, got, want))
		}
	}
	return errs
}

// awaitDUTClock waits until the DUT clock (/system/state/current-datetime,
// sampled via gNMI) has advanced by d.
func awaitDUTClock(t *testing.T, dut *ondatra.DUTDevice, d time.Duration) {
	t.Helper()
	if d <= 0 {
		return
	}
	var start time.Time
	_, ok := gnmi.Watch(t, system.SampleGNMIOpts(dut, clockSampleInterval), gnmi.OC().System().CurrentDatetime().State(), d+time.Minute, func(v *ygnmi.Value[string]) bool {
		s, present := v.Val()
		if !present {
			return false
		}
		now, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return false
		}
		if start.IsZero() {
			start = now
		}
		return now.Sub(start) >= d
	}).Await(t)
	if !ok {
		t.Fatalf("DUT clock did not advance by %v", d)
	}
}

// OTG configuration and the background load B1-B5.

// flowRole is the README role of an OTG flow.
type flowRole int

const (
	// roleTransit is a B1 protected transit flow from ATE port1 to port2.
	roleTransit flowRole = iota
	// roleLLDP is a B2 LLDP PacketIn flow.
	roleLLDP
	// roleReflection is the TE-1.24.4 reflection flow on ATE port4.
	roleReflection
)

// flowSpec is one OTG flow used by a test case.
type flowSpec struct {
	name string
	// window is the measurement window that uses the flow.
	window string
	role   flowRole
	// txPort is the ATE port; raw Ethernet flows are also received on it.
	txPort string
	// ipv6 selects an IPv6 transit flow, otherwise IPv4.
	ipv6 bool
	// srcMAC, dstMAC, and etherType define raw Ethernet flows. An empty dstMAC
	// is the MAC address of the DUT port facing txPort.
	srcMAC, dstMAC string
	etherType      uint32
	size           uint32
	pps            uint64
	// count is the number of frames to send; 0 sends continuously.
	count uint32
}

// windowFlows returns the B1 and B2 flows of window in flows.
func windowFlows(flows []flowSpec, window string) []flowSpec {
	var out []flowSpec
	for _, f := range flows {
		if f.window == window && (f.role == roleTransit || f.role == roleLLDP) {
			out = append(out, f)
		}
	}
	return out
}

// flowByRole returns the first flow of flows with role.
func flowByRole(t *testing.T, flows []flowSpec, role flowRole) flowSpec {
	t.Helper()
	for _, f := range flows {
		if f.role == role {
			return f
		}
	}
	t.Fatalf("No flow with role %d in %v", role, flows)
	return flowSpec{}
}

func flowNames(flows []flowSpec) []string {
	var names []string
	for _, f := range flows {
		names = append(names, f.name)
	}
	return names
}

// configureATE builds the OTG configuration: the 4 dual-stack ports, the
// flows of all test cases, and the capture on ATE port3.
func configureATE(t *testing.T, env *testArgs, flows []flowSpec) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	for _, pp := range portPairs {
		pp.ate.AddToOTG(top, env.ate.Port(t, pp.name), pp.dut)
	}
	added := make(map[string]bool)
	for _, f := range flows {
		if added[f.name] {
			continue
		}
		added[f.name] = true
		if f.role == roleTransit {
			addTransitFlow(top, f)
			continue
		}
		if f.dstMAC == "" {
			f.dstMAC = gnmi.Get(t, env.dut, gnmi.OC().Interface(env.dut.Port(t, f.txPort).Name()).Ethernet().MacAddress().State())
		}
		addRawFlow(top, env.ate.Port(t, f.txPort).ID(), f)
	}
	// README Background load B3: packet capture on ATE port3.
	top.Captures().Add().SetName(capturePort3).SetPortNames([]string{env.ate.Port(t, "port3").ID()}).SetFormat(gosnappi.CaptureFormat.PCAP)
	return top
}

// addTransitFlow adds a B1 protected transit flow from ATE port1 to port2.
// README Background load B1.
func addTransitFlow(top gosnappi.Config, s flowSpec) {
	f := top.Flows().Add().SetName(s.name)
	f.Metrics().SetEnable(true)
	f.Size().SetFixed(s.size)
	f.Rate().SetPps(s.pps)
	if s.count == 0 {
		f.Duration().Continuous()
	} else {
		f.Duration().FixedPackets().SetPackets(s.count)
	}
	f.Packet().Add().Ethernet().Src().SetValue(atePort1.MAC)
	if s.ipv6 {
		f.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv6"}).SetRxNames([]string{atePort2.Name + ".IPv6"})
		v6 := f.Packet().Add().Ipv6()
		v6.Src().SetValue(atePort1.IPv6)
		v6.Dst().SetValue(protectedV6Dst)
		v6.HopLimit().SetValue(transitTTL)
		return
	}
	f.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv4"}).SetRxNames([]string{atePort2.Name + ".IPv4"})
	v4 := f.Packet().Add().Ipv4()
	v4.Src().SetValue(atePort1.IPv4)
	v4.Dst().SetValue(protectedV4Dst)
	v4.TimeToLive().SetValue(transitTTL)
}

// addRawFlow adds a raw Ethernet flow transmitted and received on port.
func addRawFlow(top gosnappi.Config, port string, s flowSpec) {
	f := top.Flows().Add().SetName(s.name)
	f.Metrics().SetEnable(true)
	f.TxRx().Port().SetTxName(port).SetRxNames([]string{port})
	eth := f.Packet().Add().Ethernet()
	eth.Src().SetValue(s.srcMAC)
	eth.Dst().SetValue(s.dstMAC)
	eth.EtherType().SetValue(s.etherType)
	f.Size().SetFixed(s.size)
	f.Rate().SetPps(s.pps)
	if s.count == 0 {
		f.Duration().Continuous()
		return
	}
	f.Duration().FixedPackets().SetPackets(s.count)
}

func setFlowState(t *testing.T, ate *ondatra.ATEDevice, flows []string, state gosnappi.StateTrafficFlowTransmitStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetState(state).SetFlowNames(flows)
	ate.OTG().SetControlState(t, cs)
}

// awaitFlowStopped waits until the flow stops transmitting and returns its
// transmitted frame count.
func awaitFlowStopped(t *testing.T, ate *ondatra.ATEDevice, flow string, timeout time.Duration) uint64 {
	t.Helper()
	if _, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flow).Transmit().State(), timeout, func(v *ygnmi.Value[bool]) bool {
		tx, present := v.Val()
		return present && !tx
	}).Await(t); !ok {
		t.Errorf("traffic on OTG flow %s did not stop within %v", flow, timeout)
	}
	return gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flow).Counters().OutPkts().State())
}

// lldpPacketOutPayload builds the B3 LLDP frame.
// README Background load B3: Chassis ID, Port ID, TTL, and End TLVs.
func lldpPacketOutPayload() ([]byte, error) {
	src, err := net.ParseMAC(packetOutSrcMAC)
	if err != nil {
		return nil, err
	}
	dst, err := net.ParseMAC(lldpDstMAC)
	if err != nil {
		return nil, err
	}
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true},
		&layers.Ethernet{SrcMAC: src, DstMAC: dst, EthernetType: layers.EthernetTypeLinkLayerDiscovery},
		&layers.LinkLayerDiscovery{
			ChassisID: layers.LLDPChassisID{Subtype: layers.LLDPChassisIDSubTypeMACAddr, ID: src},
			PortID:    layers.LLDPPortID{Subtype: layers.LLDPPortIDSubtypeIfaceName, ID: []byte("te-1-24")},
			TTL:       120,
		},
	); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// packetOutMessage returns the B3 PacketOut with egress_port = "3" and
// submit_to_ingress = 0.
// README Background load B3: PacketOut metadata.
func packetOutMessage(payload []byte) *p4v1pb.StreamMessageRequest {
	msg := p4rtutils.PacketOutWithEgressPortGet(payload, dutPort3.ID, false)
	pkt := msg.GetPacket()
	pkt.Metadata = append(pkt.Metadata, &p4v1pb.PacketMetadata{MetadataId: packetOutSubmitToIngressID, Value: []byte{0}})
	return msg
}

// lldpEntryInfo returns the protected LLDP punt entry.
func lldpEntryInfo(typ p4v1pb.Update_Type) *p4rtutils.ACLWbbIngressTableEntryInfo {
	return &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, EtherType: lldpEtherType, EtherTypeMask: 0xffff, Priority: 1, Action: actionTrap}
}

// churnEntryInfos returns the 7 B4 churn entries: 6 traceroute entries and 1
// ND/GDP entry.
// README Background load B4: the 7 churn entries.
func churnEntryInfos(typ p4v1pb.Update_Type, action string) []*p4rtutils.ACLWbbIngressTableEntryInfo {
	var infos []*p4rtutils.ACLWbbIngressTableEntryInfo
	for _, ipv6 := range []bool{false, true} {
		for ttl := uint8(0); ttl <= 2; ttl++ {
			info := &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, TTL: ttl, TTLMask: 0xff, Priority: 1, Action: action}
			if ipv6 {
				info.IsIpv6 = 1
			} else {
				info.IsIpv4 = 1
			}
			infos = append(infos, info)
		}
	}
	return append(infos, &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, EtherType: gdpEtherType, EtherTypeMask: 0xffff, Priority: 1, Action: action})
}

// expectedEntries maps the key of each expected acl_wbb_ingress_table entry to
// its action ID.
func expectedEntries(infos []*p4rtutils.ACLWbbIngressTableEntryInfo) map[string]uint32 {
	want := make(map[string]uint32, len(infos))
	for _, u := range p4rtutils.ACLWbbIngressTableEntryGet(infos) {
		te := u.GetEntity().GetTableEntry()
		want[tableEntryKey(te)] = te.GetAction().GetAction().GetActionId()
	}
	return want
}

// checkEntries compares read entries with the expected entries.
func checkEntries(got []*p4v1pb.TableEntry, want map[string]uint32) error {
	if len(got) != len(want) {
		return fmt.Errorf("P4Runtime.Read returned %d non-const entries, want %d", len(got), len(want))
	}
	for _, e := range got {
		action, ok := want[tableEntryKey(e)]
		if !ok {
			return fmt.Errorf("P4Runtime.Read returned unexpected entry %v", e)
		}
		if gotAction := e.GetAction().GetAction().GetActionId(); gotAction != action {
			return fmt.Errorf("entry %v action got %d, want %d", e.GetMatch(), gotAction, action)
		}
	}
	return nil
}

// latencySample is the latency of one gRIBI operation or P4RT write.
type latencySample struct {
	sentAt  time.Time
	latency time.Duration
}

// p99 returns the 99th percentile latency of the samples sent in [from, to].
// If from is zero, all samples are used.
func p99(samples []latencySample, from, to time.Time) (time.Duration, int) {
	var lat []time.Duration
	for _, s := range samples {
		if from.IsZero() || (!s.sentAt.Before(from) && !s.sentAt.After(to)) {
			lat = append(lat, s.latency)
		}
	}
	if len(lat) == 0 {
		return 0, 0
	}
	slices.Sort(lat)
	idx := int(math.Ceil(0.99*float64(len(lat)))) - 1
	return lat[max(idx, 0)], len(lat)
}

// errorLog records errors found by a background worker.
type errorLog struct {
	count int
	first []string
}

func (l *errorLog) add(format string, args ...any) {
	l.count++
	if len(l.first) < maxLoggedErrors {
		l.first = append(l.first, fmt.Sprintf(format, args...))
	}
}

func (l *errorLog) String() string {
	return fmt.Sprintf("%d error(s), first: %s", l.count, strings.Join(l.first, "; "))
}

// gribiChurnStats collects the B5 results evaluated by README W4 and W10.
type gribiChurnStats struct {
	mu       sync.Mutex
	cycles   int
	ops      int
	failures errorLog
	samples  []latencySample
	fatal    error
}

func (s *gribiChurnStats) record(results []gribiOpResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range results {
		s.ops++
		if r.status != gribipb.AFTResult_FIB_PROGRAMMED {
			s.failures.add("operation %d: got %v (%s), want FIB_PROGRAMMED", r.id, r.status, r.errMsg)
			continue
		}
		if r.latency > maxGRIBIAckLatency {
			s.failures.add("operation %d: ack latency %v exceeds %v", r.id, r.latency, maxGRIBIAckLatency)
		}
		s.samples = append(s.samples, latencySample{sentAt: r.sentAt, latency: r.latency})
	}
}

// churnBatches returns the B5 ModifyRequest batches: 20 IPv4 batches followed
// by 20 IPv6 batches of churnOpsPerRequest entries each.
// README Background load B5: 2,000 IPv4 /24 and 2,000 IPv6 /64 churn prefixes.
func churnBatches(ni string) [][]fluent.GRIBIEntry {
	var v4, v6 []fluent.GRIBIEntry
	for i := 0; i < churnPrefixCount; i++ {
		v4 = append(v4, fluent.IPv4Entry().WithNetworkInstance(ni).
			WithPrefix(fmt.Sprintf("100.%d.%d.0/24", 64+i/256, i%256)).WithNextHopGroup(nhgChurnV4))
		v6 = append(v6, fluent.IPv6Entry().WithNetworkInstance(ni).
			WithPrefix(fmt.Sprintf("2001:db8:%x::/64", 0x1000+i)).WithNextHopGroup(nhgChurnV6))
	}
	var batches [][]fluent.GRIBIEntry
	for _, entries := range [][]fluent.GRIBIEntry{v4, v6} {
		for start := 0; start < len(entries); start += churnOpsPerRequest {
			batches = append(batches, entries[start:min(start+churnOpsPerRequest, len(entries))])
		}
	}
	return batches
}

// churnPrefixes returns the set of the 4,000 B5 churn prefixes.
func churnPrefixes() map[string]bool {
	set := make(map[string]bool, 2*churnPrefixCount)
	for i := 0; i < churnPrefixCount; i++ {
		set[fmt.Sprintf("100.%d.%d.0/24", 64+i/256, i%256)] = true
		set[fmt.Sprintf("2001:db8:%x::/64", 0x1000+i)] = true
	}
	return set
}

// sendPaced sends one ModifyRequest per batch at churnRequestsPerSecond with
// at most churnMaxInFlight requests awaiting acknowledgement.
// README Background load B5: 10 requests/s, at most 10 awaiting acknowledgement.
func sendPaced(ctx context.Context, s *gribiSession, batches [][]fluent.GRIBIEntry, op gribipb.AFTOperation_Operation) ([]*gribiRequest, error) {
	ticker := time.NewTicker(time.Second / churnRequestsPerSecond)
	defer ticker.Stop()
	inFlight := make(chan struct{}, churnMaxInFlight)
	var reqs []*gribiRequest
	for i, b := range batches {
		if i > 0 {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return reqs, ctx.Err()
			}
		}
		select {
		case inFlight <- struct{}{}:
		case <-ctx.Done():
			return reqs, ctx.Err()
		case <-s.recvDone:
			return reqs, s.streamHealthy()
		}
		if err := ctx.Err(); err != nil {
			return reqs, err
		}
		req, err := s.send(b, op, false)
		if err != nil {
			return reqs, err
		}
		reqs = append(reqs, req)
		go func() {
			select {
			case <-req.done:
			case <-s.recvDone:
			case <-ctx.Done():
			}
			<-inFlight
		}()
	}
	return reqs, nil
}

// runGRIBIChurn runs B5 cycles until stop is closed, finishing the current
// cycle unless a phase fails. It never uses *testing.T.
// README Background load B5: 40 ADD requests, then 40 DELETE requests once
// every ADD is acknowledged.
func runGRIBIChurn(ctx context.Context, s *gribiSession, batches [][]fluent.GRIBIEntry, stop <-chan struct{}, stats *gribiChurnStats) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		for _, op := range []gribipb.AFTOperation_Operation{gribipb.AFTOperation_ADD, gribipb.AFTOperation_DELETE} {
			phaseCtx, cancel := context.WithTimeout(ctx, churnPhaseTimeout)
			// A blocked Send only observes cancellation of the Modify stream.
			// Only a phase deadline cancels the shared stream: a cancelled
			// window (subtest cleanup) must leave it usable by later subtests.
			phaseExpired := func() bool { return errors.Is(phaseCtx.Err(), context.DeadlineExceeded) }
			expiredReason := fmt.Sprintf("%v phase exceeded %v", op, churnPhaseTimeout)
			stopCancelStream := context.AfterFunc(phaseCtx, func() {
				if phaseExpired() {
					s.cancelStream(expiredReason)
				}
			})
			reqs, err := sendPaced(phaseCtx, s, batches, op)
			if err == nil {
				err = s.await(phaseCtx, reqs...)
			}
			stopCancelStream()
			if phaseErr := phaseCtx.Err(); phaseErr != nil {
				if phaseExpired() {
					s.cancelStream(expiredReason)
				}
				err = fmt.Errorf("sending or awaiting Modify requests: %w", phaseErr)
			}
			cancel()
			stats.record(s.collect(reqs...))
			if err != nil {
				stats.mu.Lock()
				stats.fatal = fmt.Errorf("gRIBI churn %v: %w", op, err)
				stats.mu.Unlock()
				return
			}
		}
		stats.mu.Lock()
		stats.cycles++
		stats.mu.Unlock()
	}
}

// p4rtChurnStats collects the B4 results evaluated by README W5 and W10.
type p4rtChurnStats struct {
	mu        sync.Mutex
	cycles    int
	writes    int
	writeErrs errorLog
	readErrs  errorLog
	samples   []latencySample
}

func (s *p4rtChurnStats) recordWrite(start time.Time, err error, step string) {
	lat := time.Since(start)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if err != nil {
		s.writeErrs.add("%s: %v", step, err)
		return
	}
	s.samples = append(s.samples, latencySample{sentAt: start, latency: lat})
}

func (s *p4rtChurnStats) recordRead(entries []*p4v1pb.TableEntry, err error, want map[string]uint32, step string) {
	if err == nil {
		err = checkEntries(entries, want)
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readErrs.add("%s: %v", step, err)
}

// runP4RTChurn runs one B4 cycle per second until stop is closed; the current
// cycle is always completed. It never uses *testing.T.
// README Background load B4: one cycle per second; a cycle longer than 1 s is
// followed immediately by the next.
func runP4RTChurn(ctx context.Context, s *p4rtSession, modifyUnsupported bool, stop <-chan struct{}, stats *p4rtChurnStats) {
	afterModify := expectedEntries(append(churnEntryInfos(p4v1pb.Update_INSERT, actionCopy), lldpEntryInfo(p4v1pb.Update_INSERT)))
	afterDelete := expectedEntries([]*p4rtutils.ACLWbbIngressTableEntryInfo{lldpEntryInfo(p4v1pb.Update_INSERT)})
	write := func(typ p4v1pb.Update_Type, action, step string) {
		start := time.Now()
		stats.recordWrite(start, s.write(p4rtutils.ACLWbbIngressTableEntryGet(churnEntryInfos(typ, action))), step)
	}
	ticker := time.NewTicker(p4rtChurnInterval)
	defer ticker.Stop()
	for {
		// README Background load B4 cycle step 1: INSERT with acl_wbb_ingress_trap.
		write(p4v1pb.Update_INSERT, actionTrap, "INSERT")
		// README Background load B4 cycle step 2: MODIFY to acl_wbb_ingress_copy,
		// or DELETE + INSERT on platforms without MODIFY support.
		if modifyUnsupported {
			write(p4v1pb.Update_DELETE, actionTrap, "DELETE before re-INSERT")
			write(p4v1pb.Update_INSERT, actionCopy, "re-INSERT with copy action")
		} else {
			write(p4v1pb.Update_MODIFY, actionCopy, "MODIFY")
		}
		// README Background load B4 cycle step 3: Read (8 non-const entries).
		entries, err := s.readNonConst()
		stats.recordRead(entries, err, afterModify, "Read after MODIFY")
		// README Background load B4 cycle step 4: DELETE.
		write(p4v1pb.Update_DELETE, actionCopy, "DELETE")
		// README Background load B4 cycle step 5: Read (protected LLDP entry only).
		entries, err = s.readNonConst()
		stats.recordRead(entries, err, afterDelete, "Read after DELETE")
		stats.mu.Lock()
		stats.cycles++
		stats.mu.Unlock()
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// packetOutStats collects the B3 results.
type packetOutStats struct {
	mu   sync.Mutex
	sent int
	errs errorLog
}

// runPacketOut sends packetOutPerSecond PacketOut messages per second until
// stop is closed or limit messages were sent (limit 0 means no limit). It
// never uses *testing.T.
// README Background load B3: PacketOut on P4Runtime.StreamChannel.
func runPacketOut(ctx context.Context, s *p4rtSession, msg *p4v1pb.StreamMessageRequest, limit int, stop <-chan struct{}, stats *packetOutStats) {
	ticker := time.NewTicker(time.Second / packetOutPerSecond)
	defer ticker.Stop()
	name := s.stream
	consecutiveErrs := 0
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err := s.client.StreamChannelSendMsg(&name, msg)
		stats.mu.Lock()
		if err != nil {
			stats.errs.add("PacketOut: %v", err)
			consecutiveErrs++
		} else {
			stats.sent++
			consecutiveErrs = 0
		}
		done := limit > 0 && stats.sent >= limit
		if consecutiveErrs >= packetOutMaxConsecutiveErrors {
			stats.errs.add("PacketOut: giving up after %d consecutive send errors", consecutiveErrs)
			done = true
		}
		stats.mu.Unlock()
		if done {
			return
		}
	}
}

// windowSpec defines a measurement window.
type windowSpec struct {
	name           string
	churn          bool
	flows          []flowSpec
	packetOutLimit int
}

// loadWindow is a running measurement window.
type loadWindow struct {
	env           *testArgs
	spec          windowSpec
	cancel        context.CancelFunc
	stopChurn     chan struct{}
	stopPktOut    chan struct{}
	churnWG       sync.WaitGroup
	pktOutDone    chan struct{}
	pktOutStarted bool
	stopOnce      sync.Once
	captureCS     gosnappi.ControlState
	pktInBase     uint64
	gribiStats    *gribiChurnStats
	p4rtStats     *p4rtChurnStats
	pktOutStats   *packetOutStats
}

// windowResult holds the data collected when a window is stopped.
type windowResult struct {
	end           time.Time
	transit       map[string][2]uint64
	lldpTx        uint64
	packetIns     int
	packetInDrops uint64
	packetOuts    int
	packetOutErrs errorLog
	captured      int
	gribiStats    *gribiChurnStats
	p4rtStats     *p4rtChurnStats
	gribiErr      error
	p4rtErr       error
	s1            monitorReport
}

// startWindow starts the background load B1-B5 of spec.
func (env *testArgs) startWindow(t *testing.T, spec windowSpec) *loadWindow {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &loadWindow{
		env:         env,
		spec:        spec,
		cancel:      cancel,
		stopChurn:   make(chan struct{}),
		stopPktOut:  make(chan struct{}),
		pktOutDone:  make(chan struct{}),
		gribiStats:  &gribiChurnStats{},
		p4rtStats:   &p4rtChurnStats{},
		pktOutStats: &packetOutStats{},
	}
	t.Cleanup(func() { w.abort(t) })
	t.Logf("%s: starting background load (churn: %v)", spec.name, spec.churn)

	env.p4rt.packetIns(0, 0)
	w.pktInBase = env.p4rt.packetCounters().RxPktCntr
	env.s1.beginWindow()
	// Background load B1, B2, and the B3 capture on ATE port3.
	w.captureCS = env.startTraffic(t, spec.flows)
	// Background load B3: 10 PacketOut messages per second.
	go func() {
		defer close(w.pktOutDone)
		runPacketOut(ctx, env.p4rt, env.packetOut, spec.packetOutLimit, w.stopPktOut, w.pktOutStats)
	}()
	w.pktOutStarted = true
	// uses B1-B3 only; every other window also starts B4 and B5.
	if spec.churn {
		w.churnWG.Add(2)
		// Background load B4: P4RT churn.
		go func() {
			defer w.churnWG.Done()
			runP4RTChurn(ctx, env.p4rt, deviations.P4RTModifyTableEntryUnsupported(env.dut), w.stopChurn, w.p4rtStats)
		}()
		// Background load B5: gRIBI churn.
		go func() {
			defer w.churnWG.Done()
			runGRIBIChurn(ctx, env.gribi, env.churnBatches, w.stopChurn, w.gribiStats)
		}()
	}
	return w
}

// startTraffic starts the OTG packet capture on ATE port3 (README B3) and the
// B1 and B2 flows of a window, and returns the capture control state.
func (env *testArgs) startTraffic(t *testing.T, flows []flowSpec) gosnappi.ControlState {
	t.Helper()
	names := flowNames(flows)
	t.Logf("Starting the ATE port3 capture and traffic %v", names)
	cs := otgutils.StartCapture(t, env.ate.OTG())
	// If a later step fails, still stop the flows of this window.
	t.Cleanup(func() {
		setFlowState(t, env.ate, names, gosnappi.StateTrafficFlowTransmitState.STOP)
	})
	setFlowState(t, env.ate, names, gosnappi.StateTrafficFlowTransmitState.START)
	return cs
}

// stopTraffic stops the B1 and B2 flows of a window, waits drainTimeout
// (README: 10 s), and stops the ATE port3 capture.
func (env *testArgs) stopTraffic(t *testing.T, flows []flowSpec, captureCS gosnappi.ControlState) {
	t.Helper()
	names := flowNames(flows)
	t.Logf("Stopping traffic %v", names)
	setFlowState(t, env.ate, names, gosnappi.StateTrafficFlowTransmitState.STOP)
	t.Logf("Waiting %v before stopping the ATE port3 capture", drainTimeout)
	time.Sleep(drainTimeout)
	otgutils.StopCapture(t, env.ate.OTG(), captureCS)
	otgutils.LogFlowMetrics(t, env.ate.OTG(), env.otgConfig)
}

// abort stops all background workers without waiting for cycles to finish.
// A worker blocked in a gRIBI Send ignores the window context, so if the
// workers do not exit within churnAbortGrace, the gRIBI Modify stream is
// cancelled as a last resort.
func (w *loadWindow) abort(t *testing.T) {
	t.Helper()
	w.cancel()
	w.stopOnce.Do(func() {
		close(w.stopChurn)
		close(w.stopPktOut)
	})
	churnDone := make(chan struct{})
	go func() {
		w.churnWG.Wait()
		close(churnDone)
	}()
	select {
	case <-churnDone:
	case <-time.After(churnAbortGrace):
		t.Errorf("cleanup: %s churn workers did not stop within %v; cancelling the gRIBI Modify stream", w.spec.name, churnAbortGrace)
		w.env.gribi.cancelStream(fmt.Sprintf("%s churn workers did not stop within %v during cleanup", w.spec.name, churnAbortGrace))
		select {
		case <-churnDone:
		case <-time.After(churnAbortGrace):
			t.Errorf("cleanup: %s churn workers still running after cancelling the gRIBI Modify stream; abandoning them", w.spec.name)
			return
		}
	}
	if !w.pktOutStarted {
		return
	}
	select {
	case <-w.pktOutDone:
	case <-time.After(churnAbortGrace):
		t.Errorf("cleanup: %s PacketOut sender did not stop within %v; abandoning it", w.spec.name, churnAbortGrace)
	}
}

// stop implements README "To stop a window": B5 and B4 finish their current
// cycle, then B3, B1, and B2 are stopped, and after 10 s the capture is
// stopped. It then collects the data evaluated by W1-W10.
func (w *loadWindow) stop(t *testing.T) *windowResult {
	t.Helper()
	env := w.env
	t.Logf("%s: stopping background load", w.spec.name)
	w.stopOnce.Do(func() {
		close(w.stopChurn)
		w.churnWG.Wait()
		close(w.stopPktOut)
	})
	<-w.pktOutDone
	env.stopTraffic(t, w.spec.flows, w.captureCS)
	r := &windowResult{
		end:        time.Now(),
		transit:    make(map[string][2]uint64),
		gribiStats: w.gribiStats,
		p4rtStats:  w.p4rtStats,
	}
	w.pktOutStats.mu.Lock()
	r.packetOuts, r.packetOutErrs = w.pktOutStats.sent, w.pktOutStats.errs
	w.pktOutStats.mu.Unlock()

	for _, f := range w.spec.flows {
		if f.role == roleTransit {
			tx, rx := otgutils.GetFlowStats(t, env.ate.OTG(), f.name, flowStatsTimeout)
			r.transit[f.name] = [2]uint64{tx, rx}
		}
	}
	r.lldpTx = awaitFlowStopped(t, env.ate, flowByRole(t, w.spec.flows, roleLLDP).name, flowStatsTimeout)
	r.packetIns = countLLDPPacketIns(env.p4rt.packetIns(w.pktInBase+r.lldpTx, drainTimeout))
	r.packetInDrops = env.p4rt.packetCounters().RxPktCntrDrop

	port3 := env.ate.Port(t, "port3").ID()
	r.captured = countCapturedPacketOuts(t, env.ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(port3)))

	r.gribiErr = env.gribi.streamHealthy()
	r.p4rtErr = env.p4rt.streamHealthy()
	r.s1 = env.s1.report(r.end)
	w.cancel()
	return r
}

// README W2: countLLDPPacketIns counts the B2 LLDP PacketIns (EtherType 0x88cc, source
// MAC of ATE port1, ingress_port "1").
func countLLDPPacketIns(pkts []*p4rt_client.P4RTPacketInfo) int {
	n := 0
	for _, p := range pkts {
		eth, ok := gopacket.NewPacket(p.Pkt.GetPayload(), layers.LayerTypeEthernet, gopacket.Default).Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
		if !ok || eth.EthernetType != layers.EthernetTypeLinkLayerDiscovery || !strings.EqualFold(eth.SrcMAC.String(), atePort1.MAC) {
			continue
		}
		for _, md := range p.Pkt.GetMetadata() {
			if md.GetMetadataId() == packetInIngressPortID && string(md.GetValue()) == fmt.Sprint(dutPort1.ID) {
				n++
				break
			}
		}
	}
	return n
}

// README W3: countCapturedPacketOuts counts the B3 frames (EtherType 0x88cc, source MAC
// 02:00:00:00:00:aa) in a pcap capture.
func countCapturedPacketOuts(t *testing.T, capture []byte) int {
	t.Helper()
	r, err := pcapgo.NewReader(bytes.NewReader(capture))
	if err != nil {
		t.Errorf("could not parse ATE port3 capture: %v", err)
		return 0
	}
	n := 0
	for {
		data, _, err := r.ReadPacketData()
		if err == io.EOF {
			return n
		}
		if err != nil {
			t.Errorf("could not read ATE port3 capture: %v", err)
			return n
		}
		eth, ok := gopacket.NewPacket(data, layers.LayerTypeEthernet, gopacket.Default).Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
		if ok && eth.EthernetType == layers.EthernetTypeLinkLayerDiscovery && strings.EqualFold(eth.SrcMAC.String(), packetOutSrcMAC) {
			n++
		}
	}
}

// latencyBaseline holds L99_gribi_base and L99_p4rt_base.
type latencyBaseline struct {
	gribi, p4rt time.Duration
}

// dataplaneValidation is a README data-plane window criterion evaluated on
// the result of a window.
type dataplaneValidation struct {
	name     string
	validate func(t *testing.T, r *windowResult)
}

// dataplaneValidations returns the README W1-W3 data-plane validations.
func dataplaneValidations() []dataplaneValidation {
	return []dataplaneValidation{
		{name: "W1 Transit", validate: validateW1Transit},
		{name: "W2 PacketIn", validate: validateW2PacketIn},
		{name: "W3 PacketOut", validate: validateW3PacketOut},
	}
}

// validateW1Transit checks README W1 - Transit: frames_rx == frames_tx for
// each B1 flow.
func validateW1Transit(t *testing.T, r *windowResult) {
	t.Helper()
	if len(r.transit) == 0 {
		t.Error("No B1 transit flow ran in the window")
	}
	for f, c := range r.transit {
		if tx, rx := c[0], c[1]; tx == 0 || rx != tx {
			t.Errorf("flow %s: frames_rx %d, frames_tx %d, want frames_rx == frames_tx > 0", f, rx, tx)
		}
	}
}

// validateW2PacketIn checks README W2 - PacketIn: LLDP PacketIns equal the B2
// frames_tx.
func validateW2PacketIn(t *testing.T, r *windowResult) {
	t.Helper()
	if r.lldpTx == 0 || uint64(r.packetIns) != r.lldpTx {
		t.Errorf("unexpected LLDP PacketIn count: got %d, want %d (B2 frames_tx)", r.packetIns, r.lldpTx)
	} else {
		t.Logf("LLDP PacketIns got %d, want %d (B2 frames_tx)", r.packetIns, r.lldpTx)
	}
	if r.packetInDrops != 0 {
		t.Errorf("the P4RT client dropped %d PacketIns because its queue was full", r.packetInDrops)
	}
}

// validateW3PacketOut checks README W3 - PacketOut: frames captured on ATE
// port3 equal PacketOuts sent.
func validateW3PacketOut(t *testing.T, r *windowResult) {
	t.Helper()
	if r.packetOutErrs.count != 0 {
		t.Errorf("errors sending PacketOut messages: %v", r.packetOutErrs.String())
	}
	if r.packetOuts == 0 || r.captured != r.packetOuts {
		t.Errorf("captured %d PacketOut frames on ATE port3, want %d (PacketOuts sent)", r.captured, r.packetOuts)
	}
}

// windowCriteria selects the criteria evaluated for a window.
type windowCriteria struct {
	dataplane           []dataplaneValidation
	churn               bool
	latency             *latencyBaseline
	gnoiStart, gnoiEnd  time.Time
	allowedPort4Changes []string
}

// verifyWindow evaluates the test criteria for a given window based on the specified windowCriteria.
func (env *testArgs) verifyWindow(t *testing.T, r *windowResult, c windowCriteria) {
	t.Helper()
	check := func(name string, f func()) {
		t.Logf("Checking README %s", name)
		f()
	}
	// W1-W3: the data-plane validations of the test case.
	for _, v := range c.dataplane {
		check(v.name, func() { v.validate(t, r) })
	}
	if c.churn {
		// W4 - gRIBI and W5 - P4RT writes (windows with B4 and B5).
		check("W4 gRIBI", func() { verifyGRIBIChurn(t, r) })
		check("W5 P4RT writes", func() { verifyP4RTChurn(t, r) })
	}
	// W6 - P4RT session: StreamChannel open, no arbitration change.
	check("W6 P4RT session", func() {
		if r.p4rtErr != nil {
			t.Errorf("check W6 (P4RT session): %v", r.p4rtErr)
		}
	})
	// W7 - gNMI and ports: evaluated from S1.
	check("W7 gNMI and ports", func() { env.verifyS1(t, r.s1, c.allowedPort4Changes) })
	if !c.churn {
		return
	}
	// W8 - Post-churn state: gRIBI.Get entry set and no churn prefix in the AFT.
	check("W8 Post-churn state", func() { env.verifyProgrammedState(t) })
	// W9 - Stability: compared with S0.
	check("W9 Stability", func() {
		for _, err := range verifyStability(t, env.dut, env.s0) {
			t.Errorf("check W9 (stability): %v", err)
		}
	})
	if c.latency != nil {
		// W10 - Latency (TE-1.24.2, TE-1.24.3, and TE-1.24.4 only).
		check("W10 Latency", func() { verifyLatency(t, r, c) })
	}
}

// verifyGRIBIChurn evaluates W4 - gRIBI.
func verifyGRIBIChurn(t *testing.T, r *windowResult) {
	t.Helper()
	s := r.gribiStats
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fatal != nil {
		t.Errorf("gRIBI churn aborted: %v", s.fatal)
	}
	if r.gribiErr != nil {
		t.Error(r.gribiErr)
	}
	if s.cycles == 0 {
		t.Errorf("no complete gRIBI churn cycle ran (%d operations)", s.ops)
	}
	if s.failures.count != 0 {
		t.Errorf("gRIBI churn: %v", s.failures.String())
	}
	t.Logf("gRIBI churn: %d cycles, %d operations", s.cycles, s.ops)
}

// verifyP4RTChurn evaluates W5 - P4RT writes.
func verifyP4RTChurn(t *testing.T, r *windowResult) {
	t.Helper()
	s := r.p4rtStats
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cycles == 0 {
		t.Error("No complete P4RT churn cycle ran")
	}
	if s.writeErrs.count != 0 {
		t.Errorf("errors from P4Runtime.Write: %v", s.writeErrs.String())
	}
	if s.readErrs.count != 0 {
		t.Errorf("errors from P4Runtime.Read: %v", s.readErrs.String())
	}
	t.Logf("P4RT churn: %d cycles, %d writes", s.cycles, s.writes)
}

// verifyS1 evaluates W7 - gNMI and ports.
func (env *testArgs) verifyS1(t *testing.T, s1 monitorReport, allowedPort4Changes []string) {
	t.Helper()
	if s1.err != nil {
		t.Errorf("subscription S1 closed: %v", s1.err)
	}
	port4 := env.dut.Port(t, "port4").Name()
	for _, e := range s1.operEvents {
		if e.intf == port4 && slices.Contains(allowedPort4Changes, e.value) {
			continue
		}
		if e.value != "UP" {
			t.Errorf("interface %s reported oper-status %s at %v", e.intf, e.value, e.at.Format(time.RFC3339))
		}
	}
	for _, pp := range portPairs {
		name := env.dut.Port(t, pp.name).Name()
		if got := s1.operLatest[name]; got != "UP" {
			t.Errorf("interface %s latest oper-status got %q, want UP", name, got)
		}
	}
	if len(s1.maxGap) != 2*len(samplePortNames) {
		t.Errorf("subscription S1 received SAMPLE updates for %d counter leaves, want %d", len(s1.maxGap), 2*len(samplePortNames))
	}
	for k, gap := range s1.maxGap {
		if gap > maxSampleGap {
			t.Errorf("subscription S1 counter %s: SAMPLE updates %v apart, want at most %v", k, gap, maxSampleGap)
		}
	}
	for _, c := range s1.nhgChanges {
		t.Errorf("protected AFT entry changed: %s", c)
	}
}

// verifyLatency evaluates W10 - Latency.
func verifyLatency(t *testing.T, r *windowResult, c windowCriteria) {
	t.Helper()
	r.gribiStats.mu.Lock()
	gribiP99, gribiN := p99(r.gribiStats.samples, c.gnoiStart, c.gnoiEnd)
	r.gribiStats.mu.Unlock()
	r.p4rtStats.mu.Lock()
	p4rtP99, p4rtN := p99(r.p4rtStats.samples, c.gnoiStart, c.gnoiEnd)
	r.p4rtStats.mu.Unlock()

	gribiBound := max(2*c.latency.gribi, c.latency.gribi+gribiLatencyFloor)
	p4rtBound := max(2*c.latency.p4rt, c.latency.p4rt+p4rtLatencyFloor)
	t.Logf("p99 gRIBI ack latency %v over %d operations (bound %v); p99 P4RT write latency %v over %d writes (bound %v)", gribiP99, gribiN, gribiBound, p4rtP99, p4rtN, p4rtBound)
	if gribiN == 0 || p4rtN == 0 {
		t.Errorf("no gRIBI (%d) or P4RT (%d) operation was sent while gNOI RPCs ran", gribiN, p4rtN)
	}
	if gribiP99 > gribiBound {
		t.Errorf("p99 gRIBI ack latency got %v, want <= %v", gribiP99, gribiBound)
	}
	if p4rtP99 > p4rtBound {
		t.Errorf("p99 P4RT write latency got %v, want <= %v", p4rtP99, p4rtBound)
	}
}

// testBaseline implements TE-1.24.1.
func testBaseline(t *testing.T, env *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	t.Log("Step 1 - Program Protected Baseline Entries")
	env.programProtectedEntries(t)
	env.programLLDPEntry(t)
	env.verifyProgrammedState(t)
	nhgBaseline := env.verifyProtectedAFT(t)

	t.Log("Step 1 - Open the persistent gNMI subscription S1")
	var operPorts, samplePorts []string
	for _, pp := range portPairs {
		operPorts = append(operPorts, env.dut.Port(t, pp.name).Name())
	}
	for _, p := range samplePortNames {
		samplePorts = append(samplePorts, env.dut.Port(t, p).Name())
	}
	env.s1 = newGNMIMonitor(t, env.dut, operPorts, samplePorts, env.ni, nhgBaseline)
	env.cleanup(env.s1.close)

	t.Log("verify Protected Forwarding and Packet I/O Without Churn")
	step2Flows := windowFlows(flows, windowForwarding)
	t.Logf("Starting Step 2 window for protected forwarding and packet I/O: %v", step2Flows)
	w := env.startWindow(t, windowSpec{
		name:           "TE-1.24.1 Step 2",
		flows:          step2Flows,
		packetOutLimit: step2FrameCount,
	})
	for _, f := range step2Flows {
		awaitFlowStopped(t, env.ate, f.name, 2*time.Minute)
	}
	select {
	case <-w.pktOutDone:
	case <-time.After(packetOutStepTimeout):
		t.Errorf("the PacketOut sender did not finish within %v of the flows stopping", packetOutStepTimeout)
	}
	r := w.stop(t)
	if r.lldpTx != step2FrameCount || r.packetOuts != step2FrameCount {
		t.Errorf("baseline sent %d LLDP frames and %d PacketOuts, want %d each", r.lldpTx, r.packetOuts, step2FrameCount)
	}
	for f, c := range r.transit {
		if c[0] != step2TransitFrameCount {
			t.Errorf("flow %s sent %d frames, want %d", f, c[0], step2TransitFrameCount)
		}
	}
	env.verifyWindow(t, r, windowCriteria{dataplane: dpVal})

	t.Log("measure the No-gNOI Baseline T_base")
	w = env.startWindow(t, windowSpec{name: "measure the No-gNOI Baseline T_base", churn: true, flows: windowFlows(flows, windowBaseline)})
	awaitDUTClock(t, env.dut, baselineWindow)
	r = w.stop(t)
	env.verifyWindow(t, r, windowCriteria{dataplane: dpVal, churn: true})

	r.gribiStats.mu.Lock()
	gribiP99, gribiN := p99(r.gribiStats.samples, time.Time{}, time.Time{})
	r.gribiStats.mu.Unlock()
	r.p4rtStats.mu.Lock()
	p4rtP99, p4rtN := p99(r.p4rtStats.samples, time.Time{}, time.Time{})
	r.p4rtStats.mu.Unlock()
	if gribiN == 0 || p4rtN == 0 {
		t.Fatalf("baseline has %d gRIBI and %d P4RT latency samples, want > 0 each", gribiN, p4rtN)
	}
	env.baseline = &latencyBaseline{gribi: gribiP99, p4rt: p4rtP99}
	t.Logf("L99_gribi_base = %v (%d operations), L99_p4rt_base = %v (%d writes)", gribiP99, gribiN, p4rtP99, p4rtN)
}

// testSystemAndHealthz implements TE-1.24.2.
func testSystemAndHealthz(t *testing.T, env *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	if env.baseline == nil {
		t.Fatal("did not measure the latency baseline")
	}
	if env.hc == nil {
		t.Fatal("The Healthz target HC was not selected in setupEnvironment")
	}
	t.Log("start the Background Load")
	w := env.startWindow(t, windowSpec{name: "TE-1.24.2", churn: true, flows: windowFlows(flows, windowSystem)})

	t.Log("execute System and Healthz gNOI RPCs")
	gnoiStart := time.Now()
	t2, err := env.dutTime(t)
	if err != nil {
		t.Errorf("recording T2: %v", err)
	}
	env.hc.round(t, env, "Healthz round 1", t2)
	var prevTime uint64
	for i := 1; i <= systemIterations; i++ {
		prevTime = env.systemIteration(t, i, prevTime)
	}
	env.hc.round(t, env, "Healthz round 2", t2)
	gnoiEnd := time.Now()

	t.Log("stop the Background Load")
	r := w.stop(t)
	t.Log("verify the window criteria")
	env.verifyWindow(t, r, windowCriteria{dataplane: dpVal, churn: true, latency: env.baseline, gnoiStart: gnoiStart, gnoiEnd: gnoiEnd})
}

// testFileService implements TE-1.24.3.
func testFileService(t *testing.T, env *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	if env.baseline == nil {
		t.Fatal("did not measure the latency baseline")
	}
	if *fileDir == "" {
		switch env.dut.Vendor() {
		case ondatra.CISCO:
			*fileDir = "harddisk:/"
		case ondatra.ARISTA:
			*fileDir = "/mnt/flash"
		default:
			t.Fatalf("No default gNOI File directory for vendor %s; set -file_dir to an absolute writable directory on the DUT", env.dut.Vendor())
		}
	}
	filePath := path.Join(*fileDir, uniqueFileName())
	t.Logf("gNOI File test path: %s", filePath)

	t.Log("start the Background Load")
	w := env.startWindow(t, windowSpec{
		name:  "TE-1.24.3",
		churn: true,
		flows: windowFlows(flows, windowFile),
	})
	gnoiStart := time.Now()
	if err := env.fileStat(filePath); status.Code(err) != codes.NotFound {
		t.Errorf("checking file absence before the first cycle: %s path=%q: got %v, want %v; RPC error: %v", fpb.File_Stat_FullMethodName, filePath, status.Code(err), codes.NotFound, err)
	}

	t.Cleanup(func() {
		if env.fileStat(filePath) == nil {
			if err := env.fileRemove(filePath); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})

	t.Log("Step 2 - Execute File Lifecycle Cycles Under Churn")
	for i := 1; i <= fileCycles; i++ {
		if err := env.fileCycle(filePath); err != nil {
			t.Errorf("file cycle %d: %v", i, err)
		}
	}
	gnoiEnd := time.Now()

	t.Log("stop the Background Load")
	r := w.stop(t)
	t.Log("verify the window criteria")
	env.verifyWindow(t, r, windowCriteria{dataplane: dpVal, churn: true, latency: env.baseline, gnoiStart: gnoiStart, gnoiEnd: gnoiEnd})
}

// testLinkQualification implements TE-1.24.4.
func testLinkQualification(t *testing.T, env *testArgs, flows []flowSpec, dpVal []dataplaneValidation) {
	if env.baseline == nil {
		t.Fatal("did not measure the latency baseline")
	}
	port4 := env.dut.Port(t, "port4").Name()
	reflection := flowByRole(t, flows, roleReflection)
	t.Cleanup(func() {
		if _, ok, err := env.plqListState(); err == nil && ok {
			if err := env.plqDelete(); err != nil {
				t.Errorf("cleanup: %v", err)
			} else if err := env.awaitPLQRemoved(); err != nil {
				t.Errorf("cleanup: %v", err)
			}
			env.awaitPort4Up(t)
		}
	})

	t.Log("prepare the Qualification")
	w := env.startWindow(t, windowSpec{name: "TE-1.24.4", churn: true, flows: windowFlows(flows, windowQualification)})
	gnoiStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), plqRPCTimeout)
	caps, err := env.gnoi.LinkQualification().Capabilities(ctx, &plqpb.CapabilitiesRequest{})
	cancel()
	if err != nil {
		t.Fatalf("LinkQualification.Capabilities failed: %v", err)
	}
	cfg := &plqpb.QualificationConfiguration{Id: plqID, InterfaceName: port4}
	var setup, teardown time.Duration
	pmd := caps.GetReflector().GetPmdLoopback() != nil
	switch {
	case pmd:
		cfg.EndpointType = &plqpb.QualificationConfiguration_PmdLoopback{PmdLoopback: &plqpb.PmdLoopbackConfiguration{}}
		setup = caps.GetReflector().GetPmdLoopback().GetMinSetupDuration().AsDuration()
		teardown = caps.GetReflector().GetPmdLoopback().GetMinTeardownDuration().AsDuration()
	case caps.GetReflector().GetAsicLoopback() != nil:
		cfg.EndpointType = &plqpb.QualificationConfiguration_AsicLoopback{AsicLoopback: &plqpb.AsicLoopbackConfiguration{}}
		setup = caps.GetReflector().GetAsicLoopback().GetMinSetupDuration().AsDuration()
		teardown = caps.GetReflector().GetAsicLoopback().GetMinTeardownDuration().AsDuration()
	default:
		t.Fatalf("LinkQualification.Capabilities reports neither pmd_loopback nor asic_loopback: %v", caps)
	}
	cfg.Timing = &plqpb.QualificationConfiguration_Rpc{Rpc: &plqpb.RPCSyncedTiming{
		PreSyncDuration:  durationpb.New(0),
		SetupDuration:    durationpb.New(setup),
		Duration:         durationpb.New(plqDuration),
		PostSyncDuration: durationpb.New(0),
		TeardownDuration: durationpb.New(teardown),
	}}
	t.Logf("reflector pmd_loopback: %v, setup %v, teardown %v", pmd, setup, teardown)
	if _, ok, err := env.plqListState(); err != nil {
		t.Fatal(err)
	} else if ok {
		if err := env.plqDelete(); err != nil {
			t.Fatal(err)
		}
		if err := env.awaitPLQRemoved(); err != nil {
			t.Fatal(err)
		}
	}
	mac := gnmi.Get(t, env.dut, gnmi.OC().Interface(port4).Ethernet().MacAddress().State())
	t.Logf("DUT %s MAC address: %s", port4, mac)

	t.Log("run the Qualification on DUT port4 Under Churn")
	ctx, cancel = context.WithTimeout(context.Background(), plqRPCTimeout)
	created, err := env.gnoi.LinkQualification().Create(ctx, &plqpb.CreateRequest{Interfaces: []*plqpb.QualificationConfiguration{cfg}})
	cancel()
	createdAt := time.Now()
	if err != nil {
		t.Fatalf("LinkQualification.Create failed: %v", err)
	}
	if code := codes.Code(created.GetStatus()[plqID].GetCode()); code != codes.OK {
		t.Fatalf("LinkQualification.Create status for %s got %v, want %v", plqID, code, codes.OK)
	}
	env.awaitPLQState(t, plqpb.QualificationState_QUALIFICATION_STATE_RUNNING, setup+time.Minute)
	runningAt := time.Now()
	t.Cleanup(func() {
		setFlowState(t, env.ate, []string{reflection.name}, gosnappi.StateTrafficFlowTransmitState.STOP)
	})
	setFlowState(t, env.ate, []string{reflection.name}, gosnappi.StateTrafficFlowTransmitState.START)
	env.awaitPLQState(t, plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED, setup+plqDuration+teardown+time.Minute-time.Since(createdAt))
	completedAt := time.Now()

	ctx, cancel = context.WithTimeout(context.Background(), plqRPCTimeout)
	got, err := env.gnoi.LinkQualification().Get(ctx, &plqpb.GetRequest{Ids: []string{plqID}})
	cancel()
	if err != nil {
		t.Errorf("failed to get qualification: LinkQualification.Get: %v", err)
	} else {
		res := got.GetResults()[plqID]
		if res.GetState() != plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED || codes.Code(res.GetStatus().GetCode()) != codes.OK || res.GetInterfaceName() != port4 {
			t.Errorf("unexpected LinkQualification.Get(%s) result: got state %v, status %v, interface %q; want COMPLETED, OK, %q", plqID, res.GetState(), res.GetStatus(), res.GetInterfaceName(), port4)
		}
	}
	if err := env.plqDelete(); err != nil {
		t.Error(err)
	} else if err := env.awaitPLQRemoved(); err != nil {
		t.Error(err)
	}
	gnoiEnd := time.Now()

	if pmd {
		if tx, rx := otgutils.GetFlowStats(t, env.ate.OTG(), reflection.name, flowStatsTimeout); tx != uint64(reflection.count) || rx != tx {
			t.Errorf("reflection flow frames_tx %d, frames_rx %d, want %d each", tx, rx, reflection.count)
		}
	} else {
		tx := awaitFlowStopped(t, env.ate, reflection.name, flowStatsTimeout)
		rx := gnmi.Get(t, env.ate.OTG(), gnmi.OTG().Flow(reflection.name).Counters().InPkts().State())
		t.Logf("asic_loopback reflection flow: frames_tx %d, frames_rx %d (informational)", tx, rx)
	}
	env.awaitPort4Up(t)

	t.Log("stop the background load")
	r := w.stop(t)

	t.Log("verify port4 oper-status changes")
	allowedPort4Changes := []string{"TESTING", "UP"}
	if deviations.SkipPlqInterfaceOperStatusCheck(env.dut) {
		// The DUT does not report TESTING during the qualification, so port4
		// may report any oper-status until it returns to UP.
		allowedPort4Changes = nil
		for v := oc.Interface_OperStatus_UP; v <= oc.Interface_OperStatus_LOWER_LAYER_DOWN; v++ {
			allowedPort4Changes = append(allowedPort4Changes, v.String())
		}
	} else {
		sawTesting := false
		for _, e := range r.s1.operEvents {
			if e.intf == port4 && e.value == "TESTING" && !e.at.Before(runningAt.Add(-plqPollPeriod)) && !e.at.After(completedAt) {
				sawTesting = true
			}
		}
		if !sawTesting {
			t.Errorf("port %s on the DUT did not report oper-status TESTING while the qualification was running", port4)
		}
	}
	env.verifyWindow(t, r, windowCriteria{
		dataplane:           dpVal,
		churn:               true,
		latency:             env.baseline,
		gnoiStart:           gnoiStart,
		gnoiEnd:             gnoiEnd,
		allowedPort4Changes: allowedPort4Changes,
	})
}

func TestGNOIConcurrencyDuringGRIBIAndP4RT(t *testing.T) {
	type testCase struct {
		Name                string
		Description         string
		flowSpecs           []flowSpec
		dataplaneValidation []dataplaneValidation
		testFunc            func(t *testing.T, testArgs *testArgs, flows []flowSpec, dpVal []dataplaneValidation)
	}

	testCases := []testCase{
		{
			Name:        "TE-1.24.1 Baseline Forwarding, Packet I/O, and Programming Latency",
			Description: "Program the protected gRIBI and P4RT entries, verify forwarding and packet I/O without churn (Step 2), and measure the no-gNOI latency baseline T_base (Step 3).",
			flowSpecs: []flowSpec{
				{name: "forwardingIPv4", window: windowForwarding, role: roleTransit, txPort: "port1", size: transitFrameSize, pps: transitPPS, count: step2TransitFrameCount},
				{name: "forwardingIPv6", window: windowForwarding, role: roleTransit, txPort: "port1", ipv6: true, size: transitFrameSize, pps: transitPPS, count: step2TransitFrameCount},
				{name: "forwardingLLDP", window: windowForwarding, role: roleLLDP, txPort: "port1", srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS, count: step2FrameCount},
				{name: "baselineIPv4", window: windowBaseline, role: roleTransit, txPort: "port1", size: transitFrameSize, pps: transitPPS},
				{name: "baselineIPv6", window: windowBaseline, role: roleTransit, txPort: "port1", ipv6: true, size: transitFrameSize, pps: transitPPS},
				{name: "baselineLLDP", window: windowBaseline, role: roleLLDP, txPort: "port1", srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS},
			},
			dataplaneValidation: dataplaneValidations(),
			testFunc:            testBaseline,
		},
		{
			Name:        "TE-1.24.2 System and Healthz gNOI Operations Under gRIBI/P4RT Churn",
			Description: "Run 20 System Time/Ping/Traceroute iterations and 2 Healthz rounds under the background load B1-B5.",
			flowSpecs: []flowSpec{
				{name: "systemIPv4", window: windowSystem, role: roleTransit, txPort: "port1", size: transitFrameSize, pps: transitPPS},
				{name: "systemIPv6", window: windowSystem, role: roleTransit, txPort: "port1", ipv6: true, size: transitFrameSize, pps: transitPPS},
				{name: "systemLLDP", window: windowSystem, role: roleLLDP, txPort: "port1", srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS},
			},
			dataplaneValidation: dataplaneValidations(),
			testFunc:            testSystemAndHealthz,
		},
		{
			Name:        "TE-1.24.3 File Service gNOI Operations During gRIBI/P4RT Programming",
			Description: "Run 5 File Put/Stat/Get/Remove cycles of a 10 MiB payload under the background load B1-B5.",
			flowSpecs: []flowSpec{
				{name: "fileIPv4", window: windowFile, role: roleTransit, txPort: "port1", size: transitFrameSize, pps: transitPPS},
				{name: "fileIPv6", window: windowFile, role: roleTransit, txPort: "port1", ipv6: true, size: transitFrameSize, pps: transitPPS},
				{name: "fileLLDP", window: windowFile, role: roleLLDP, txPort: "port1", srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS},
			},
			dataplaneValidation: dataplaneValidations(),
			testFunc:            testFileService,
		},
		{
			Name:        "TE-1.24.4 Non-Transit Port gNOI Link Qualification Isolation",
			Description: "Run a packet link qualification on DUT port4 under the background load B1-B5 without affecting port1-port3.",
			flowSpecs: []flowSpec{
				{name: "qualificationIPv4", window: windowQualification, role: roleTransit, txPort: "port1", size: transitFrameSize, pps: transitPPS},
				{name: "qualificationIPv6", window: windowQualification, role: roleTransit, txPort: "port1", ipv6: true, size: transitFrameSize, pps: transitPPS},
				{name: "qualificationLLDP", window: windowQualification, role: roleLLDP, txPort: "port1", srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS},
				{name: flowReflection, role: roleReflection, txPort: "port4", srcMAC: atePort4.MAC, etherType: reflectionEtherType, size: transitFrameSize, pps: reflectionPPS, count: reflectionFrameCount},
			},
			dataplaneValidation: dataplaneValidations(),
			testFunc:            testLinkQualification,
		},
	}

	var flows []flowSpec
	for _, tc := range testCases {
		flows = append(flows, tc.flowSpecs...)
	}
	args := setupEnvironment(t, flows)
	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Log(tc.Description)
			tc.testFunc(t, args, tc.flowSpecs, tc.dataplaneValidation)
		})
	}
}
