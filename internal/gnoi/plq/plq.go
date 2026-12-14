// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package plq

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	plqpb "github.com/openconfig/gnoi/packet_link_qualification"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"
)

const (
	rpcTimeout             = 60 * time.Second
	pollInterval           = 10 * time.Second
	listPollInterval       = 2 * time.Second
	listPresentTimeout     = 30 * time.Second
	deletePollTimeout      = 3 * time.Minute
	minHistResultsReq      = uint32(2)
	listDeleteTestRate     = uint64(100000)
	minCapSetupDuration    = time.Second
	minCapTeardownDuration = time.Second
	minCapSampleInterval   = 10 * time.Second
)

type qualificationSpec struct {
	pair          LinkPair
	genID         string
	refID         string
	traffic       TrafficParams
	durations     Durations
	usePmdReflect bool
}

// Run executes the full suite of gNOI Packet Link Qualification tests for the configured speed and options.
func Run(t *testing.T, cfg Config) {
	t.Helper()
	duts := sortedDUTs(t)
	for _, dut := range duts {
		DeleteAllQualifications(t, dut)
	}

	pairs := DiscoverLinkPairs(t, cfg.TargetSpeed)
	t.Logf("Discovered %d link pair(s) for targetSpeed=%v", len(pairs), cfg.TargetSpeed)

	numPairs := max(cfg.NumLinkPairs, 1)
	if numPairs > len(pairs) {
		t.Fatalf("Config.NumLinkPairs=%d, but only %d link pair(s) were discovered", cfg.NumLinkPairs, len(pairs))
	}
	targetPairs := pairs[:numPairs]

	targetSpeedBPS := SpeedToBPS(cfg.TargetSpeed)
	if targetSpeedBPS == 0 {
		// Capabilities describe the whole DUT, so the fastest link under test sets the bar.
		for _, pair := range targetPairs {
			targetSpeedBPS = max(targetSpeedBPS, pair.SpeedBPS)
		}
	}

	t.Run("Capabilities", func(t *testing.T) {
		TestCapabilitiesResponse(t, duts, targetSpeedBPS)
	})
	t.Run("NonexistingID", func(t *testing.T) {
		TestNonexistingID(t, duts)
	})
	t.Run("ListDelete", func(t *testing.T) {
		ConfigureSingletonLinks(t, targetPairs[:1])
		TestListDelete(t, targetPairs[0])
	})

	if cfg.RunMaxPPSSubtest {
		t.Run("MaxPPS", func(t *testing.T) {
			ConfigureSingletonLinks(t, targetPairs[:1])
			TestMaxPPS(t, targetPairs[0], cfg.TestDuration)
		})
	}

	t.Run("Singleton", func(t *testing.T) {
		ConfigureSingletonLinks(t, targetPairs)
		testLinkPairs(t, "singleton", targetPairs, cfg.TestDuration, specOptionsFromConfig(cfg))
	})

	if cfg.RunLAGSubtest {
		t.Run("MemberLinkLAG", func(t *testing.T) {
			if !ConfigureLAGLinksPerPair(t, targetPairs) {
				t.Skip("Skipping Member-Link LAG subtest on incompatible topology")
			}
			testLinkPairs(t, "lag", targetPairs, cfg.TestDuration, specOptionsFromConfig(cfg))
		})
	}
}

// TestCapabilitiesResponse queries Capabilities once per DUT and validates vendor-aware generator
// and reflector requirements.
func TestCapabilitiesResponse(t *testing.T, duts []*ondatra.DUTDevice, targetSpeedBPS uint64) {
	t.Helper()
	for _, dut := range duts {
		resp := queryCapabilities(t, dut)
		t.Logf("DUT %s CapabilitiesResponse: %v", dut.Name(), resp)
		if resp.GetTime() == nil {
			t.Errorf("DUT %s CapabilitiesResponse.Time is nil", dut.Name())
		}
		if got, want := resp.GetMaxHistoricalResultsPerInterface(), uint64(minHistResultsReq); got < want {
			t.Errorf("DUT %s MaxHistoricalResultsPerInterface: got %d, want >= %d", dut.Name(), got, want)
		}
		validateGeneratorCapabilities(t, dut, resp.GetGenerator().GetPacketGenerator(), targetSpeedBPS)
		validateReflectorCapabilities(t, dut, resp.GetReflector())
	}
}

func validateGeneratorCapabilities(t *testing.T, dut *ondatra.DUTDevice, genCaps *plqpb.PacketGeneratorCapabilities, targetSpeedBPS uint64) {
	t.Helper()
	if genCaps == nil {
		t.Fatalf("DUT %s PacketGenerator capabilities are nil", dut.Name())
	}
	logs, errs := evaluateGeneratorCapabilities(dut.Name(), genCaps, ExpectedMinCapabilities(dut, targetSpeedBPS))
	for _, msg := range logs {
		t.Log(msg)
	}
	for _, msg := range errs {
		t.Error(msg)
	}
}

func evaluateGeneratorCapabilities(dutName string, genCaps *plqpb.PacketGeneratorCapabilities, thresholds CapabilityThresholds) ([]string, []string) {
	var logs, errs []string
	checks := []struct {
		desc string
		got  uint64
		min  uint64
	}{
		{desc: "Generator MaxMtu", got: uint64(genCaps.GetMaxMtu()), min: thresholds.MinMTU},
		{desc: "Generator MaxBps", got: uint64(genCaps.GetMaxBps()), min: thresholds.MinBPS},
		{desc: "Generator MaxPps", got: uint64(genCaps.GetMaxPps()), min: thresholds.MinPPS},
	}
	for _, c := range checks {
		logs = append(logs, fmt.Sprintf("DUT %s capability %s: got %d, want >= %d", dutName, c.desc, c.got, c.min))
		if c.got < c.min {
			errs = append(errs, fmt.Sprintf("DUT %s %s: got %d, want >= %d", dutName, c.desc, c.got, c.min))
		}
	}
	if genCaps.GetMinMtu() == 0 || genCaps.GetMinMtu() > genCaps.GetMaxMtu() {
		errs = append(errs, fmt.Sprintf("DUT %s invalid MTU bounds: min_mtu=%d, max_mtu=%d", dutName, genCaps.GetMinMtu(), genCaps.GetMaxMtu()))
	}

	durationChecks := []struct {
		desc string
		got  time.Duration
		min  time.Duration
	}{
		{desc: "Generator MinSetupDuration", got: protoDuration(genCaps.GetMinSetupDuration()), min: minCapSetupDuration},
		{desc: "Generator MinTeardownDuration", got: protoDuration(genCaps.GetMinTeardownDuration()), min: minCapTeardownDuration},
		{desc: "Generator MinSampleInterval", got: protoDuration(genCaps.GetMinSampleInterval()), min: minCapSampleInterval},
	}
	for _, c := range durationChecks {
		logs = append(logs, fmt.Sprintf("DUT %s capability %s: got %v, want >= %v", dutName, c.desc, c.got, c.min))
		if c.got < c.min {
			errs = append(errs, fmt.Sprintf("DUT %s %s: got %v, want >= %v", dutName, c.desc, c.got, c.min))
		}
	}
	return logs, errs
}

func validateReflectorCapabilities(t *testing.T, dut *ondatra.DUTDevice, refCaps *plqpb.ReflectorCapabilities) {
	t.Helper()
	if refCaps == nil {
		t.Fatalf("DUT %s Reflector capabilities are nil", dut.Name())
	}
	if !reflectorTimingSupported(refCaps) {
		t.Errorf("DUT %s Reflector MinSetupDuration or MinTeardownDuration is not >= 1s for PmdLoopback or AsicLoopback: %v", dut.Name(), refCaps)
	}
}

func reflectorTimingSupported(refCaps *plqpb.ReflectorCapabilities) bool {
	pmdOK := protoDuration(refCaps.GetPmdLoopback().GetMinSetupDuration()) >= minCapSetupDuration &&
		protoDuration(refCaps.GetPmdLoopback().GetMinTeardownDuration()) >= minCapTeardownDuration
	asicOK := protoDuration(refCaps.GetAsicLoopback().GetMinSetupDuration()) >= minCapSetupDuration &&
		protoDuration(refCaps.GetAsicLoopback().GetMinTeardownDuration()) >= minCapTeardownDuration
	return pmdOK || asicOK
}

func preferPmdReflector(refCaps *plqpb.ReflectorCapabilities) bool {
	if refCaps == nil {
		return true
	}
	return refCaps.GetPmdLoopback().GetMinSetupDuration().AsDuration() > 0 || refCaps.GetAsicLoopback().GetMinSetupDuration().AsDuration() == 0
}

// TestNonexistingID verifies Get and Delete return NOT_FOUND (code 5) for an unknown session ID.
func TestNonexistingID(t *testing.T, duts []*ondatra.DUTDevice) {
	t.Helper()
	for idx, dut := range duts {
		verifyNonexistingIDOnDUT(t, dut, idx)
	}
}

func verifyNonexistingIDOnDUT(t *testing.T, dut *ondatra.DUTDevice, idx int) {
	t.Helper()
	id := fmt.Sprintf("non-existent-id-%d-%d", idx, time.Now().UnixNano())
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	client := dut.RawAPIs().GNOI(t).LinkQualification()
	getResp, err := client.Get(ctx, &plqpb.GetRequest{Ids: []string{id}})
	if err != nil {
		t.Fatalf("DUT %s Get(%s) RPC failed: %v", dut.Name(), id, err)
	}
	if got, want := getResp.GetResults()[id].GetStatus().GetCode(), int32(codes.NotFound); got != want {
		t.Errorf("DUT %s Get(%s) status code: got %d, want %d", dut.Name(), id, got, want)
	}

	delResp, err := client.Delete(ctx, &plqpb.DeleteRequest{Ids: []string{id}})
	if err != nil {
		t.Fatalf("DUT %s Delete(%s) RPC failed: %v", dut.Name(), id, err)
	}
	if got, want := delResp.GetResults()[id].GetCode(), int32(codes.NotFound); got != want {
		t.Errorf("DUT %s Delete(%s) status code: got %d, want %d", dut.Name(), id, got, want)
	}
}

// TestListDelete creates qualification sessions on the first link, verifies List returns them,
// deletes them via Delete, and confirms they are removed from List and Get.
func TestListDelete(t *testing.T, pair LinkPair) {
	t.Helper()
	capsA := queryCapabilities(t, pair.A.DUT)
	capsB := queryCapabilities(t, pair.B.DUT)
	dur, err := CalculateDurationsForVendors(pair.A.DUT.Vendor(), pair.B.DUT.Vendor(), capsA.GetGenerator().GetPacketGenerator(), capsB.GetReflector(), 30*time.Second)
	if err != nil {
		t.Fatalf("CalculateDurations failed: %v", err)
	}
	pktSize := choosePacketSize(capsA.GetGenerator().GetPacketGenerator().GetMinMtu(), capsA.GetGenerator().GetPacketGenerator().GetMaxMtu(), defaultTargetPacketSize)
	spec := qualificationSpec{
		pair:          pair,
		genID:         uniqueID("plq-listdel-gen", 0),
		refID:         uniqueID("plq-listdel-ref", 0),
		traffic:       TrafficParams{PacketRate: listDeleteTestRate, PacketSize: pktSize, Duration: dur.Test},
		durations:     dur,
		usePmdReflect: preferPmdReflector(capsB.GetReflector()),
	}

	markCleaned := registerSessionCleanup(t, []qualificationSpec{spec})
	issueCreateBatch(t, []qualificationSpec{spec}, false)

	if pair.A.DUT == pair.B.DUT {
		ids := []string{spec.genID, spec.refID}
		waitForIDsInList(t, pair.A.DUT, ids, true, listPollInterval, listPresentTimeout)
		assertIDsInList(t, pair.A.DUT, ids, true)
	} else {
		waitForIDsInList(t, pair.A.DUT, []string{spec.genID}, true, listPollInterval, listPresentTimeout)
		waitForIDsInList(t, pair.B.DUT, []string{spec.refID}, true, listPollInterval, listPresentTimeout)
		assertIDsInList(t, pair.A.DUT, []string{spec.genID}, true)
		assertIDsInList(t, pair.B.DUT, []string{spec.refID}, true)
	}

	deleteQualificationIDs(t, pair.A.DUT, []string{spec.genID}, true)
	deleteQualificationIDs(t, pair.B.DUT, []string{spec.refID}, true)
	if deviations.LinkQualWaitAfterDeleteRequired(pair.A.DUT) || deviations.LinkQualWaitAfterDeleteRequired(pair.B.DUT) {
		waitForIDsRemoved(t, pair.A.DUT, []string{spec.genID})
		waitForIDsRemoved(t, pair.B.DUT, []string{spec.refID})
	}

	assertIDsInList(t, pair.A.DUT, []string{spec.genID}, false)
	assertIDsInList(t, pair.B.DUT, []string{spec.refID}, false)
	if !t.Failed() {
		markCleaned()
	}
}

// TestMaxPPS qualifies one link at a time at the device's MaxPps capability with dynamic packet sizing.
// On two-DUT topologies, both DUTs are validated as generators sequentially.
func TestMaxPPS(t *testing.T, pair LinkPair, requestedDuration time.Duration) {
	t.Helper()
	runSingleMaxPPS(t, "a-to-b", pair, requestedDuration)
	if pair.B.DUT != pair.A.DUT {
		reverse := LinkPair{A: pair.B, B: pair.A, SpeedBPS: pair.SpeedBPS}
		runSingleMaxPPS(t, "b-to-a", reverse, requestedDuration)
	}
}

func runSingleMaxPPS(t *testing.T, label string, pair LinkPair, requestedDuration time.Duration) {
	t.Helper()
	t.Run(label, func(t *testing.T) {
		capsGen := queryCapabilities(t, pair.A.DUT)
		capsRef := queryCapabilities(t, pair.B.DUT)

		genCaps := capsGen.GetGenerator().GetPacketGenerator()
		traffic, err := CalculateMaxPPSParams(pair.SpeedBPS, genCaps, requestedDuration)
		if err != nil {
			t.Fatalf("CalculateMaxPPSParams failed: %v", err)
		}
		dur, err := CalculateDurationsForVendors(pair.A.DUT.Vendor(), pair.B.DUT.Vendor(), genCaps, capsRef.GetReflector(), traffic.Duration)
		if err != nil {
			t.Fatalf("CalculateDurations failed: %v", err)
		}
		traffic.Duration = dur.Test
		t.Logf("MaxPPS (%s -> %s): rate=%d pps, size=%d B, targetBps=%d, duration=%v",
			pair.A.Port.Name(), pair.B.Port.Name(), traffic.PacketRate, traffic.PacketSize, traffic.TargetBPS, traffic.Duration)

		spec := qualificationSpec{
			pair:          pair,
			genID:         uniqueID("plq-maxpps-gen", 0),
			refID:         uniqueID("plq-maxpps-ref", 0),
			traffic:       traffic,
			durations:     dur,
			usePmdReflect: preferPmdReflector(capsRef.GetReflector()),
		}
		executeAndValidateSpecs(t, []qualificationSpec{spec}, specOptions{})
	})
}

// TestLinkPairs runs packet link qualification across the provided link pairs.
func TestLinkPairs(t *testing.T, label string, pairs []LinkPair, requestedDuration time.Duration) {
	t.Helper()
	testLinkPairs(t, label, pairs, requestedDuration, specOptions{})
}

// specOptions holds the opt-in Create and Delete behaviors of the Singleton and Member-Link LAG
// subtests. The zero value keeps the default behavior.
type specOptions struct {
	perPortCreate bool
	strictDelete  bool
}

func specOptionsFromConfig(cfg Config) specOptions {
	return specOptions{
		perPortCreate: cfg.PerPortCreate,
		strictDelete:  cfg.StrictDelete,
	}
}

// testLinkPairs runs packet link qualification across pairs with the opt-in behaviors in opts.
func testLinkPairs(t *testing.T, label string, pairs []LinkPair, requestedDuration time.Duration, opts specOptions) {
	t.Helper()
	capsByDUT := make(map[*ondatra.DUTDevice]*plqpb.CapabilitiesResponse)
	genCountByDUT := make(map[*ondatra.DUTDevice]int)
	useInjectorByIdx := make([]bool, len(pairs))
	for i, pair := range pairs {
		if _, ok := capsByDUT[pair.A.DUT]; !ok {
			capsByDUT[pair.A.DUT] = queryCapabilities(t, pair.A.DUT)
		}
		if _, ok := capsByDUT[pair.B.DUT]; !ok {
			capsByDUT[pair.B.DUT] = queryCapabilities(t, pair.B.DUT)
		}
		useInjectorByIdx[i] = shouldUseInjector(pair.A, capsByDUT[pair.A.DUT])
		if !useInjectorByIdx[i] {
			genCountByDUT[pair.A.DUT]++
		}
	}

	specs := make([]qualificationSpec, 0, len(pairs))
	for i, pair := range pairs {
		capsA := capsByDUT[pair.A.DUT]
		refCaps := capsByDUT[pair.B.DUT].GetReflector()

		var (
			traffic TrafficParams
			dur     Durations
			err     error
		)
		if useInjectorByIdx[i] {
			injCaps := capsA.GetGenerator().GetPacketInjector()
			traffic, err = CalculateInjectorParams(injCaps, requestedDuration)
			if err != nil {
				t.Fatalf("CalculateInjectorParams(%s pair %d) failed: %v", label, i, err)
			}
			dur, err = CalculateInjectorDurationsForVendors(pair.A.DUT.Vendor(), pair.B.DUT.Vendor(), injCaps, refCaps, traffic.Duration)
			if err != nil {
				t.Fatalf("CalculateInjectorDurations(%s pair %d) failed: %v", label, i, err)
			}
			traffic.Duration = dur.Test
			t.Logf("%s pair[%d] %s:%s -> %s:%s (PacketInjector): count=%d, size=%d B, loopback=%v",
				label, i, pair.A.DUT.Name(), pair.A.Port.Name(), pair.B.DUT.Name(), pair.B.Port.Name(),
				traffic.PacketCount, traffic.PacketSize, traffic.InjectorLoopback)
		} else {
			genCaps := capsA.GetGenerator().GetPacketGenerator()
			concurrentOnGenDUT := genCountByDUT[pair.A.DUT]

			traffic, err = CalculateRateAndSize(pair.SpeedBPS, genCaps, concurrentOnGenDUT, requestedDuration)
			if err != nil {
				t.Fatalf("CalculateRateAndSize(%s pair %d) failed: %v", label, i, err)
			}
			dur, err = CalculateDurationsForVendors(pair.A.DUT.Vendor(), pair.B.DUT.Vendor(), genCaps, refCaps, traffic.Duration)
			if err != nil {
				t.Fatalf("CalculateDurations(%s pair %d) failed: %v", label, i, err)
			}
			traffic.Duration = dur.Test
			t.Logf("%s pair[%d] %s:%s -> %s:%s: rate=%d pps, size=%d B, targetBps=%d",
				label, i, pair.A.DUT.Name(), pair.A.Port.Name(), pair.B.DUT.Name(), pair.B.Port.Name(),
				traffic.PacketRate, traffic.PacketSize, traffic.TargetBPS)
		}

		specs = append(specs, qualificationSpec{
			pair:          pair,
			genID:         uniqueID("plq-"+label+"-gen", i),
			refID:         uniqueID("plq-"+label+"-ref", i),
			traffic:       traffic,
			durations:     dur,
			usePmdReflect: preferPmdReflector(refCaps),
		})
	}

	executeAndValidateSpecs(t, specs, opts)
}

func shouldUseInjector(ep LinkEndpoint, capsResp *plqpb.CapabilitiesResponse) bool {
	if ep.DUT == nil || ep.Port == nil {
		return false
	}
	return isChannelizedJuniperInjector(ep.DUT.Vendor(), ep.Port.Name(), capsResp)
}

func isChannelizedJuniperInjector(vendor ondatra.Vendor, portName string, capsResp *plqpb.CapabilitiesResponse) bool {
	if capsResp == nil {
		return false
	}
	// Channelized Juniper breakout ports sharing a physical interface cannot run PacketGenerator concurrently.
	return vendor == ondatra.JUNIPER &&
		strings.Contains(portName, ":") &&
		capsResp.GetGenerator().GetPacketInjector() != nil
}

func executeAndValidateSpecs(t *testing.T, specs []qualificationSpec, opts specOptions) {
	t.Helper()
	markCleaned := registerSessionCleanup(t, specs)
	issueCreateBatch(t, specs, opts.perPortCreate)
	pollUntilCompleted(t, specs)
	verifyResults(t, specs)
	if !opts.strictDelete {
		deleteSpecs(t, specs)
		markCleaned()
		return
	}
	if deleteSpecsAndVerify(t, specs) {
		markCleaned()
	}
}

func registerSessionCleanup(t *testing.T, specs []qualificationSpec) func() {
	t.Helper()
	var sessionsDeleted bool
	t.Cleanup(func() {
		if !sessionsDeleted {
			deleteSpecs(t, specs)
		}
	})
	return func() {
		sessionsDeleted = true
	}
}

// createCall is one LinkQualification Create RPC: the configurations and IDs sent to one DUT.
type createCall struct {
	dut     *ondatra.DUTDevice
	dutName string
	cfgs    []*plqpb.QualificationConfiguration
	ids     []string
}

// createEntry is one interface qualification to create on a DUT.
type createEntry struct {
	dut *ondatra.DUTDevice
	cfg *plqpb.QualificationConfiguration
	id  string
}

// planCreateCalls groups entries by DUT in first-seen order. By default each DUT gets one Create
// RPC carrying all of its interfaces; with perPortCreate each interface gets its own Create RPC.
func planCreateCalls(entries []createEntry, perPortCreate bool) []createCall {
	var duts []*ondatra.DUTDevice
	byDUT := make(map[*ondatra.DUTDevice]*createCall)
	for _, e := range entries {
		c, ok := byDUT[e.dut]
		if !ok {
			c = &createCall{dut: e.dut}
			byDUT[e.dut] = c
			duts = append(duts, e.dut)
		}
		c.cfgs = append(c.cfgs, e.cfg)
		c.ids = append(c.ids, e.id)
	}
	var calls []createCall
	for _, dut := range duts {
		c := byDUT[dut]
		if !perPortCreate {
			calls = append(calls, *c)
			continue
		}
		for i := range c.cfgs {
			calls = append(calls, createCall{dut: dut, cfgs: c.cfgs[i : i+1], ids: c.ids[i : i+1]})
		}
	}
	return calls
}

func issueCreateBatch(t *testing.T, specs []qualificationSpec, perPortCreate bool) {
	t.Helper()
	entries := make([]createEntry, 0, 2*len(specs))
	for _, s := range specs {
		entries = append(entries,
			createEntry{dut: s.pair.A.DUT, cfg: buildGeneratorConfig(s), id: s.genID},
			createEntry{dut: s.pair.B.DUT, cfg: buildReflectorConfig(s), id: s.refID})
	}
	calls := planCreateCalls(entries, perPortCreate)

	// Resolve DUT names and gNOI clients on the test goroutine; t must not be used inside the RPC
	// goroutines.
	clients := make(map[*ondatra.DUTDevice]plqpb.LinkQualificationClient)
	for i := range calls {
		calls[i].dutName = calls[i].dut.Name()
		if _, ok := clients[calls[i].dut]; !ok {
			clients[calls[i].dut] = calls[i].dut.RawAPIs().GNOI(t).LinkQualification()
		}
	}
	t.Logf("Issuing %d concurrent LinkQualification Create RPC(s) (perPortCreate=%v)", len(calls), perPortCreate)
	outcomes := runCreateCalls(calls, clients, rpcTimeout)

	// Log each Create latency: RPCSyncedTiming phases start when each Create is received, so skew
	// between Create RPCs must stay well within the generator/reflector sync buffer.
	var errs []error
	for i, c := range calls {
		t.Logf("DUT %s Create(%v) completed in %v", c.dutName, c.ids, outcomes[i].latency.Round(time.Millisecond))
		if outcomes[i].err != nil {
			errs = append(errs, outcomes[i].err)
		}
	}
	if len(errs) > 0 {
		for _, err := range errs[:len(errs)-1] {
			t.Error(err)
		}
		t.Fatal(errs[len(errs)-1])
	}
}

// createOutcome is the result of one Create RPC issued by runCreateCalls.
type createOutcome struct {
	latency time.Duration
	err     error
}

// runCreateCalls issues every call concurrently, each with its own timeout, using the client of
// the call's DUT. outcomes[i] holds the latency and error (RPC error or non-OK per-ID status) of
// calls[i]. It does not use testing.T, so it is safe to run from any goroutine.
func runCreateCalls(calls []createCall, clients map[*ondatra.DUTDevice]plqpb.LinkQualificationClient, timeout time.Duration) []createOutcome {
	outcomes := make([]createOutcome, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Add(1)
		go func(i int, c createCall, client plqpb.LinkQualificationClient) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			start := time.Now()
			resp, err := client.Create(ctx, &plqpb.CreateRequest{Interfaces: c.cfgs})
			outcomes[i].latency = time.Since(start)
			if err != nil {
				outcomes[i].err = fmt.Errorf("DUT %s Create(%v) failed within %v: %w", c.dutName, c.ids, timeout, err)
				return
			}
			outcomes[i].err = validateCreateResponse(c.dutName, c.ids, resp)
		}(i, c, clients[c.dut])
	}
	wg.Wait()
	return outcomes
}

// validateCreateResponse checks that resp reports an OK status for every requested ID.
func validateCreateResponse(dutName string, wantIDs []string, resp *plqpb.CreateResponse) error {
	for _, id := range wantIDs {
		st, ok := resp.GetStatus()[id]
		if !ok {
			return fmt.Errorf("DUT %s CreateResponse missing status for id %q", dutName, id)
		}
		if st.GetCode() != int32(codes.OK) {
			return fmt.Errorf("DUT %s Create(%s) error code=%d msg=%q", dutName, id, st.GetCode(), st.GetMessage())
		}
	}
	return nil
}

func pollUntilCompleted(t *testing.T, specs []qualificationSpec) {
	t.Helper()
	maxTimeout := time.Duration(0)
	pendingByDUT := make(map[*ondatra.DUTDevice]map[string]LinkEndpoint)
	for _, s := range specs {
		if s.durations.PollTimeout > maxTimeout {
			maxTimeout = s.durations.PollTimeout
		}
		if pendingByDUT[s.pair.A.DUT] == nil {
			pendingByDUT[s.pair.A.DUT] = make(map[string]LinkEndpoint)
		}
		if pendingByDUT[s.pair.B.DUT] == nil {
			pendingByDUT[s.pair.B.DUT] = make(map[string]LinkEndpoint)
		}
		pendingByDUT[s.pair.A.DUT][s.genID] = s.pair.A
		pendingByDUT[s.pair.B.DUT][s.refID] = s.pair.B
	}

	ctx, cancel := context.WithTimeout(context.Background(), maxTimeout)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	verifiedOper := make(map[string]bool)
	for {
		done := checkAllPendingStates(ctx, t, pendingByDUT, verifiedOper)
		if done {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Timed out after %v waiting for link qualifications to complete: %v", maxTimeout, ctx.Err())
		case <-ticker.C:
		}
	}
}

func checkAllPendingStates(ctx context.Context, t *testing.T, pendingByDUT map[*ondatra.DUTDevice]map[string]LinkEndpoint, verifiedOper map[string]bool) bool {
	t.Helper()
	allDone := true
	for dut, idMap := range pendingByDUT {
		if len(idMap) == 0 {
			continue
		}
		rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
		listResp, err := dut.RawAPIs().GNOI(t).LinkQualification().List(rpcCtx, &plqpb.ListRequest{})
		cancel()
		if err != nil {
			t.Fatalf("DUT %s List() failed during poll: %v", dut.Name(), err)
		}

		byID := make(map[string]*plqpb.ListResult, len(listResp.GetResults()))
		for _, res := range listResp.GetResults() {
			byID[res.GetId()] = res
		}
		if !evaluateDUTListResults(ctx, t, dut, idMap, byID, verifiedOper) {
			allDone = false
		}
	}
	return allDone
}

func evaluateDUTListResults(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, idMap map[string]LinkEndpoint, byID map[string]*plqpb.ListResult, verifiedOper map[string]bool) bool {
	t.Helper()
	dutDone := true
	for id, ep := range idMap {
		res, ok := byID[id]
		if !ok {
			t.Fatalf("DUT %s ListResponse missing active qualification id %q", dut.Name(), id)
		}
		switch res.GetState() {
		case plqpb.QualificationState_QUALIFICATION_STATE_ERROR:
			t.Fatalf("DUT %s qualification %q (%s) entered ERROR state: %s", dut.Name(), id, ep.Port.Name(), fetchErrorDetail(ctx, t, dut, id))
		case plqpb.QualificationState_QUALIFICATION_STATE_RUNNING:
			dutDone = false
			if !verifiedOper[id] && checkRunningOperStatus(t, ep) {
				verifiedOper[id] = true
			}
		case plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED:
			delete(idMap, id)
		default:
			dutDone = false
		}
	}
	return dutDone
}

func fetchErrorDetail(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, id string) string {
	t.Helper()
	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	resp, err := dut.RawAPIs().GNOI(t).LinkQualification().Get(rpcCtx, &plqpb.GetRequest{Ids: []string{id}})
	if err != nil {
		return fmt.Sprintf("Get(%q) failed: %v", id, err)
	}
	qr := resp.GetResults()[id]
	if qr == nil {
		return "result missing in GetResponse"
	}
	return fmt.Sprintf("state=%v code=%d msg=%q", qr.GetState(), qr.GetStatus().GetCode(), qr.GetStatus().GetMessage())
}

func checkRunningOperStatus(t *testing.T, ep LinkEndpoint) bool {
	t.Helper()
	if deviations.SkipPlqInterfaceOperStatusCheck(ep.DUT) {
		return true
	}
	got, ok := gnmi.Lookup(t, ep.DUT, gnmi.OC().Interface(ep.Port.Name()).OperStatus().State()).Val()
	if !ok {
		t.Errorf("DUT %s interface %s missing OperStatus during QUALIFICATION_STATE_RUNNING", ep.DUT.Name(), ep.Port.Name())
		return false
	}
	if want := oc.Interface_OperStatus_TESTING; got != want {
		t.Errorf("DUT %s interface %s OperStatus during RUNNING: got %v, want %v", ep.DUT.Name(), ep.Port.Name(), got, want)
		return false
	}
	return true
}

func buildGeneratorConfig(s qualificationSpec) *plqpb.QualificationConfiguration {
	return newGeneratorQualificationConfig(s.genID, s.pair.A.Port.Name(), s.traffic, s.durations)
}

func newGeneratorQualificationConfig(id, intfName string, traffic TrafficParams, durations Durations) *plqpb.QualificationConfiguration {
	cfg := &plqpb.QualificationConfiguration{
		Id:            id,
		InterfaceName: intfName,
		Timing: &plqpb.QualificationConfiguration_Rpc{
			Rpc: &plqpb.RPCSyncedTiming{
				Duration:         durationpb.New(durations.Test),
				PreSyncDuration:  durationpb.New(durations.GenPreSync),
				SetupDuration:    durationpb.New(durations.GenSetup),
				PostSyncDuration: durationpb.New(durations.GenPostSync),
				TeardownDuration: durationpb.New(durations.GenTeardown),
			},
		},
	}
	if traffic.UseInjector {
		inj := &plqpb.PacketInjectorConfiguration{
			PacketCount: traffic.PacketCount,
			PacketSize:  traffic.PacketSize,
		}
		if traffic.InjectorLoopback == plqpb.PacketInjectorLoopbackMode_PACKET_INJECTOR_LOOPBACK_MODE_PMD {
			inj.LoopbackMode = &plqpb.PacketInjectorConfiguration_PmdLoopback{
				PmdLoopback: &plqpb.PmdLoopbackConfiguration{},
			}
		} else {
			inj.LoopbackMode = &plqpb.PacketInjectorConfiguration_AsicLoopback{
				AsicLoopback: &plqpb.AsicLoopbackConfiguration{},
			}
		}
		cfg.EndpointType = &plqpb.QualificationConfiguration_PacketInjector{
			PacketInjector: inj,
		}
		return cfg
	}
	cfg.EndpointType = &plqpb.QualificationConfiguration_PacketGenerator{
		PacketGenerator: &plqpb.PacketGeneratorConfiguration{
			PacketRate: traffic.PacketRate,
			PacketSize: traffic.PacketSize,
		},
	}
	return cfg
}

func buildReflectorConfig(s qualificationSpec) *plqpb.QualificationConfiguration {
	cfg := &plqpb.QualificationConfiguration{
		Id:            s.refID,
		InterfaceName: s.pair.B.Port.Name(),
		Timing: &plqpb.QualificationConfiguration_Rpc{
			Rpc: &plqpb.RPCSyncedTiming{
				Duration:         durationpb.New(s.durations.Test),
				PreSyncDuration:  durationpb.New(s.durations.RefPreSync),
				SetupDuration:    durationpb.New(s.durations.RefSetup),
				PostSyncDuration: durationpb.New(s.durations.RefPostSync),
				TeardownDuration: durationpb.New(s.durations.RefTeardown),
			},
		},
	}
	if s.usePmdReflect {
		cfg.EndpointType = &plqpb.QualificationConfiguration_PmdLoopback{
			PmdLoopback: &plqpb.PmdLoopbackConfiguration{},
		}
	} else {
		cfg.EndpointType = &plqpb.QualificationConfiguration_AsicLoopback{
			AsicLoopback: &plqpb.AsicLoopbackConfiguration{},
		}
	}
	return cfg
}

func verifyResults(t *testing.T, specs []qualificationSpec) {
	t.Helper()
	idsByDUT := make(map[*ondatra.DUTDevice][]string)
	for _, s := range specs {
		idsByDUT[s.pair.A.DUT] = append(idsByDUT[s.pair.A.DUT], s.genID)
		idsByDUT[s.pair.B.DUT] = append(idsByDUT[s.pair.B.DUT], s.refID)
	}

	resultsByDUT := make(map[*ondatra.DUTDevice]map[string]*plqpb.QualificationResult)
	for dut, ids := range idsByDUT {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		getResp, err := dut.RawAPIs().GNOI(t).LinkQualification().Get(ctx, &plqpb.GetRequest{Ids: ids})
		cancel()
		if err != nil {
			t.Fatalf("DUT %s Get(%v) failed: %v", dut.Name(), ids, err)
		}
		resultsByDUT[dut] = getResp.GetResults()
	}

	for _, s := range specs {
		genRes := resultsByDUT[s.pair.A.DUT][s.genID]
		refRes := resultsByDUT[s.pair.B.DUT][s.refID]
		// PMD loopback operates at the PHY before MAC/ASIC counters, so reflector packet counts may be unavailable.
		validateRef := !s.usePmdReflect && !deviations.PLQReflectorStatsUnsupported(s.pair.B.DUT)
		t.Logf("Link %s:%s -> %s:%s results: gen={sent:%d rx:%d err:%d drop:%d}, ref={sent:%d rx:%d err:%d drop:%d}",
			s.pair.A.DUT.Name(), s.pair.A.Port.Name(),
			s.pair.B.DUT.Name(), s.pair.B.Port.Name(),
			genRes.GetPacketsSent(), genRes.GetPacketsReceived(), genRes.GetPacketsError(), genRes.GetPacketsDropped(),
			refRes.GetPacketsSent(), refRes.GetPacketsReceived(), refRes.GetPacketsError(), refRes.GetPacketsDropped())

		if err := ValidateStatsPair(genRes, refRes, s.traffic, validateRef); err != nil {
			t.Errorf("Link %s:%s -> %s:%s validation failed: %v",
				s.pair.A.DUT.Name(), s.pair.A.Port.Name(),
				s.pair.B.DUT.Name(), s.pair.B.Port.Name(), err)
		}
	}
}

// deleteSpecs removes the qualifications of specs on a best-effort basis. It is the default
// normal-path deletion and the failure-path cleanup; Config.StrictDelete uses deleteSpecsAndVerify.
func deleteSpecs(t *testing.T, specs []qualificationSpec) {
	t.Helper()
	for dut, ids := range qualificationIDsByDUT(specs) {
		deleteQualificationIDsBestEffort(t, dut, ids)
		if deviations.LinkQualWaitAfterDeleteRequired(dut) {
			waitForIDsRemoved(t, dut, ids)
		}
	}
}

// deleteSpecsAndVerify deletes the qualifications of specs with one Delete RPC per DUT and
// asserts the deletion. deleteQualificationIDs fails the test immediately if a Delete RPC errors
// (for example with DEADLINE_EXCEEDED) and fails it if an ID does not report OK; the qualifications
// have completed, so CANCELLED is not accepted. assertIDsInList then fails the test if List still
// returns a deleted ID, after waiting for the removal when link_qual_wait_after_delete_required is
// set. It reports whether all deletions were confirmed.
func deleteSpecsAndVerify(t *testing.T, specs []qualificationSpec) bool {
	t.Helper()
	ok := true
	for dut, ids := range qualificationIDsByDUT(specs) {
		// On a Delete RPC error deleteQualificationIDs ends the test; the registered session cleanup
		// still retries a best-effort Delete on every DUT.
		if !deleteQualificationIDs(t, dut, ids, false) {
			ok = false
		}
		if deviations.LinkQualWaitAfterDeleteRequired(dut) {
			waitForIDsRemoved(t, dut, ids)
		}
		if !assertIDsInList(t, dut, ids, false) {
			ok = false
		}
	}
	return ok
}

// deleteIDs issues one Delete RPC for ids bounded by timeout. rpcErr is set if the RPC fails;
// otherwise statusErrs holds the per-ID failures (codes.Canceled is accepted when allowCanceled is
// set and reported in canceled).
func deleteIDs(client plqpb.LinkQualificationClient, dutName string, ids []string, allowCanceled bool, timeout time.Duration) (canceled []string, rpcErr error, statusErrs []error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	delResp, err := client.Delete(ctx, &plqpb.DeleteRequest{Ids: ids})
	if err != nil {
		return nil, fmt.Errorf("DUT %s Delete(%v) failed within %v: %w", dutName, ids, timeout, err), nil
	}
	canceled, statusErrs = validateDeleteResults(dutName, ids, delResp, allowCanceled)
	return canceled, nil, statusErrs
}

// pollListState polls List every interval, each call bounded by rpcTimeout, until every ID in ids
// is present (wantPresent) or absent (!wantPresent), or timeout expires. On timeout it returns the
// IDs still in the wrong state according to the last successful List (all IDs if none succeeded)
// and the last List error.
func pollListState(client plqpb.LinkQualificationClient, ids []string, wantPresent bool, interval, timeout, rpcTimeout time.Duration) (ok bool, wrong []string, lastErr error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	target := make(map[string]bool, len(ids))
	for _, id := range ids {
		target[id] = true
	}
	var lastResp *plqpb.ListResponse
	for {
		rpcCtx, rpcCancel := context.WithTimeout(ctx, rpcTimeout)
		listResp, err := client.List(rpcCtx, &plqpb.ListRequest{})
		rpcCancel()
		if err == nil {
			lastResp = listResp
			if idsMatchListState(listResp, target, wantPresent) {
				return true, nil, nil
			}
		}
		lastErr = err
		select {
		case <-ctx.Done():
			if lastResp == nil {
				return false, append([]string(nil), ids...), lastErr
			}
			return false, idsNotInListState(lastResp, ids, wantPresent), lastErr
		case <-ticker.C:
		}
	}
}

func qualificationIDsByDUT(specs []qualificationSpec) map[*ondatra.DUTDevice][]string {
	idsByDUT := make(map[*ondatra.DUTDevice][]string)
	for _, s := range specs {
		idsByDUT[s.pair.A.DUT] = append(idsByDUT[s.pair.A.DUT], s.genID)
		idsByDUT[s.pair.B.DUT] = append(idsByDUT[s.pair.B.DUT], s.refID)
	}
	return idsByDUT
}

// DeleteAllQualifications removes any pre-existing qualification sessions on a DUT.
func DeleteAllQualifications(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	listResp, err := dut.RawAPIs().GNOI(t).LinkQualification().List(ctx, &plqpb.ListRequest{})
	if err != nil {
		t.Logf("DUT %s List() during pre-clean returned: %v", dut.Name(), err)
		return
	}
	var ids []string
	for _, res := range listResp.GetResults() {
		ids = append(ids, res.GetId())
	}
	if len(ids) == 0 {
		return
	}
	deleteQualificationIDsBestEffort(t, dut, ids)
	if deviations.LinkQualWaitAfterDeleteRequired(dut) {
		waitForIDsRemoved(t, dut, ids)
	}
}

func queryCapabilities(t *testing.T, dut *ondatra.DUTDevice) *plqpb.CapabilitiesResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	resp, err := dut.RawAPIs().GNOI(t).LinkQualification().Capabilities(ctx, &plqpb.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("DUT %s Capabilities() failed: %v", dut.Name(), err)
	}
	return resp
}

// deleteQualificationIDs deletes ids on dut and fails the test if the Delete RPC errors or returns
// a non-OK per-ID status (codes.Canceled is accepted when allowCanceled is set). It reports whether
// every ID was deleted.
func deleteQualificationIDs(t *testing.T, dut *ondatra.DUTDevice, ids []string, allowCanceled bool) bool {
	t.Helper()
	if len(ids) == 0 {
		return true
	}
	canceled, rpcErr, errs := deleteIDs(dut.RawAPIs().GNOI(t).LinkQualification(), dut.Name(), ids, allowCanceled, rpcTimeout)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	for _, id := range canceled {
		t.Logf("DUT %s Delete(%s) canceled active qualification (code=%s)", dut.Name(), id, codes.Canceled)
	}
	for _, verr := range errs {
		t.Error(verr)
	}
	return len(errs) == 0
}

func validateDeleteResults(dutName string, ids []string, delResp *plqpb.DeleteResponse, allowCanceled bool) ([]string, []error) {
	var canceled []string
	var errs []error
	results := delResp.GetResults()
	for _, id := range ids {
		st, ok := results[id]
		if !ok {
			errs = append(errs, fmt.Errorf("DUT %s DeleteResponse missing status for id %q", dutName, id))
			continue
		}
		code := codes.Code(st.GetCode())
		switch {
		case code == codes.OK:
		case allowCanceled && code == codes.Canceled:
			canceled = append(canceled, id)
		default:
			errs = append(errs, fmt.Errorf("DUT %s Delete(%s) code: got %d (%s), want OK", dutName, id, st.GetCode(), code))
		}
	}
	return canceled, errs
}

func deleteQualificationIDsBestEffort(t *testing.T, dut *ondatra.DUTDevice, ids []string) {
	t.Helper()
	if len(ids) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	_, err := dut.RawAPIs().GNOI(t).LinkQualification().Delete(ctx, &plqpb.DeleteRequest{Ids: ids})
	if err != nil {
		t.Logf("DUT %s Delete(%v) during cleanup returned: %v", dut.Name(), ids, err)
	}
}

// assertIDsInList fails the test unless a single List on dut reports every ID in ids as present
// (wantPresent) or absent (!wantPresent). It reports whether the check passed.
func assertIDsInList(t *testing.T, dut *ondatra.DUTDevice, ids []string, wantPresent bool) bool {
	t.Helper()
	wrong, err := listIDsInWrongState(dut.RawAPIs().GNOI(t).LinkQualification(), ids, wantPresent, rpcTimeout)
	if err != nil {
		t.Fatalf("DUT %s List() failed: %v", dut.Name(), err)
	}
	for _, id := range wrong {
		t.Errorf("DUT %s List() presence for id %q: got %v, want %v", dut.Name(), id, !wantPresent, wantPresent)
	}
	return len(wrong) == 0
}

// listIDsInWrongState issues one List RPC bounded by timeout and returns the IDs in ids whose
// presence differs from wantPresent, or the List error. It does not use testing.T.
func listIDsInWrongState(client plqpb.LinkQualificationClient, ids []string, wantPresent bool, timeout time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	listResp, err := client.List(ctx, &plqpb.ListRequest{})
	if err != nil {
		return nil, err
	}
	return idsNotInListState(listResp, ids, wantPresent), nil
}

func waitForIDsRemoved(t *testing.T, dut *ondatra.DUTDevice, ids []string) {
	t.Helper()
	waitForIDsInList(t, dut, ids, false, 5*time.Second, deletePollTimeout)
}

// waitForIDsInList polls List on dut every interval until every ID in ids is present (wantPresent)
// or absent (!wantPresent), or timeout expires. It reports whether the wanted state was reached and
// logs the IDs still in the wrong state on timeout.
func waitForIDsInList(t *testing.T, dut *ondatra.DUTDevice, ids []string, wantPresent bool, interval, timeout time.Duration) bool {
	t.Helper()
	ok, wrong, lastErr := pollListState(dut.RawAPIs().GNOI(t).LinkQualification(), ids, wantPresent, interval, timeout, rpcTimeout)
	if !ok {
		t.Logf("DUT %s List() wait (wantPresent=%v) timed out after %v; IDs not yet in wanted state: %v; last error: %v",
			dut.Name(), wantPresent, timeout, wrong, lastErr)
	}
	return ok
}

// idsNotInListState returns the IDs whose presence in listResp differs from wantPresent.
func idsNotInListState(listResp *plqpb.ListResponse, ids []string, wantPresent bool) []string {
	listed := make(map[string]bool, len(listResp.GetResults()))
	for _, r := range listResp.GetResults() {
		listed[r.GetId()] = true
	}
	var wrong []string
	for _, id := range ids {
		if listed[id] != wantPresent {
			wrong = append(wrong, id)
		}
	}
	return wrong
}

func idsMatchListState(listResp *plqpb.ListResponse, target map[string]bool, wantPresent bool) bool {
	listed := make(map[string]bool, len(listResp.GetResults()))
	for _, r := range listResp.GetResults() {
		listed[r.GetId()] = true
	}
	for id := range target {
		if listed[id] != wantPresent {
			return false
		}
	}
	return true
}

func uniqueID(prefix string, idx int) string {
	return fmt.Sprintf("%s-%d-%d", prefix, idx, time.Now().UnixNano())
}
