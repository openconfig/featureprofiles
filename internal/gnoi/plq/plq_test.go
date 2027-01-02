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
	"testing"
	"time"

	plqpb "github.com/openconfig/gnoi/packet_link_qualification"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"
)

func secs(s int64) *durationpb.Duration { return &durationpb.Duration{Seconds: s} }

func TestSpeedToBPS(t *testing.T) {
	tests := []struct {
		speed ondatra.Speed
		want  uint64
	}{
		{ondatra.Speed100Gb, 100_000_000_000},
		{ondatra.Speed400Gb, 400_000_000_000},
		{ondatra.Speed800Gb, 800_000_000_000},
		{ondatra.Speed(1600), 1_600_000_000_000},
		{0, 0},
	}
	for _, tc := range tests {
		if got := SpeedToBPS(tc.speed); got != tc.want {
			t.Errorf("SpeedToBPS(%v) = %d, want %d", tc.speed, got, tc.want)
		}
	}
}

func TestParsePortSpeed(t *testing.T) {
	tests := []struct {
		speed oc.E_IfEthernet_ETHERNET_SPEED
		want  uint64
	}{
		{oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB, 100_000_000_000},
		{oc.IfEthernet_ETHERNET_SPEED_SPEED_400GB, 400_000_000_000},
		{oc.IfEthernet_ETHERNET_SPEED_SPEED_800GB, 800_000_000_000},
		{oc.IfEthernet_ETHERNET_SPEED_SPEED_1600GB, 1_600_000_000_000},
	}
	for _, tc := range tests {
		if got := ParsePortSpeed(tc.speed); got != tc.want {
			t.Errorf("ParsePortSpeed(%v) = %d, want %d", tc.speed, got, tc.want)
		}
	}
}

func TestComputeMinCapabilities(t *testing.T) {
	tests := []struct {
		desc                      string
		targetBPS                 uint64
		mtuDev                    uint32
		ppsDev, bpsDev            uint64
		wantMTU, wantPPS, wantBPS uint64
	}{
		{
			desc:      "100G defaults",
			targetBPS: 100_000_000_000,
			wantMTU:   8184, wantPPS: 100_000_000, wantBPS: 100_000_000_000,
		},
		{
			desc:      "400G link raises max_bps bar",
			targetBPS: 400_000_000_000,
			wantMTU:   8184, wantPPS: 100_000_000, wantBPS: 400_000_000_000,
		},
		{
			desc:      "1600G link raises max_bps bar",
			targetBPS: 1_600_000_000_000,
			wantMTU:   8184, wantPPS: 100_000_000, wantBPS: 1_600_000_000_000,
		},
		{
			desc:      "target below default keeps 1e11",
			targetBPS: 10_000_000_000,
			wantMTU:   8184, wantPPS: 100_000_000, wantBPS: 100_000_000_000,
		},
		{
			desc:      "Cisco 88xx deviations",
			targetBPS: 400_000_000_000,
			mtuDev:    577, ppsDev: 40_929_000, bpsDev: 188_928_264_000,
			wantMTU: 577, wantPPS: 40_929_000, wantBPS: 188_928_264_000,
		},
		{
			desc:      "max_bps derived from mtu and pps deviations",
			targetBPS: 400_000_000_000,
			mtuDev:    577, ppsDev: 13_643_000,
			wantMTU: 577, wantPPS: 13_643_000, wantBPS: 62_976_088_000,
		},
		{
			desc:      "derived max_bps above target keeps target",
			targetBPS: 400_000_000_000,
			mtuDev:    8184, ppsDev: 100_000_000,
			wantMTU: 8184, wantPPS: 100_000_000, wantBPS: 400_000_000_000,
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got := computeMinCapabilities(tc.targetBPS, tc.mtuDev, tc.ppsDev, tc.bpsDev)
			want := CapabilityThresholds{MinMTU: tc.wantMTU, MinPPS: tc.wantPPS, MinBPS: tc.wantBPS}
			if got != want {
				t.Errorf("computeMinCapabilities() = %+v, want %+v", got, want)
			}
		})
	}
}

func TestChoosePacketSize(t *testing.T) {
	tests := []struct {
		minMTU, maxMTU, preferred, want uint32
	}{
		{64, 8184, 1500, 1500},
		{64, 577, 1500, 577},
		{0, 9000, 1500, 1500},
		{2000, 9000, 1500, 2000},
		{32, 8184, 40, 64},
	}
	for _, tc := range tests {
		if got := choosePacketSize(tc.minMTU, tc.maxMTU, tc.preferred); got != tc.want {
			t.Errorf("choosePacketSize(%d, %d, %d) = %d, want %d", tc.minMTU, tc.maxMTU, tc.preferred, got, tc.want)
		}
	}
}

func TestCalculateRateAndSize(t *testing.T) {
	defaultCaps := &plqpb.PacketGeneratorCapabilities{
		MinMtu: 64, MaxMtu: 8184, MaxPps: 100_000_000, MaxBps: 400_000_000_000,
		MinSampleInterval: secs(10),
	}
	cisco8202Caps := &plqpb.PacketGeneratorCapabilities{
		MinMtu: 64, MaxMtu: 577, MaxPps: 13_643_000, MaxBps: 62_976_088_000,
	}
	tests := []struct {
		desc     string
		speed    uint64
		caps     *plqpb.PacketGeneratorCapabilities
		links    int
		duration time.Duration
		want     TrafficParams
	}{
		{
			desc: "400G link, 10% of line rate", speed: 400_000_000_000, caps: defaultCaps, links: 2, duration: 180 * time.Second,
			want: TrafficParams{PacketRate: 3_333_333, PacketSize: 1500, TargetBPS: 3_333_333 * 12000, Duration: 180 * time.Second},
		},
		{
			desc: "1600G link, 10% of line rate", speed: 1_600_000_000_000,
			caps:  &plqpb.PacketGeneratorCapabilities{MinMtu: 64, MaxMtu: 8184, MaxPps: 100_000_000, MaxBps: 1_600_000_000_000, MinSampleInterval: secs(10)},
			links: 1, duration: 60 * time.Second,
			want: TrafficParams{PacketRate: 13_333_333, PacketSize: 1500, TargetBPS: 13_333_333 * 12000, Duration: 60 * time.Second},
		},
		{
			desc: "100G link", speed: 100_000_000_000, caps: defaultCaps, links: 2, duration: 180 * time.Second,
			want: TrafficParams{PacketRate: 833_333, PacketSize: 1500, TargetBPS: 833_333 * 12000, Duration: 180 * time.Second},
		},
		{
			desc: "Cisco 8202 budget shared by 2 links", speed: 400_000_000_000, caps: cisco8202Caps, links: 2, duration: 180 * time.Second,
			want: TrafficParams{PacketRate: 6_821_500, PacketSize: 577, TargetBPS: 6_821_500 * 577 * 8, Duration: 180 * time.Second},
		},
		{
			desc: "default duration is raised to 2x min_sample_interval", speed: 100_000_000_000,
			caps:  &plqpb.PacketGeneratorCapabilities{MinMtu: 64, MaxMtu: 8184, MaxPps: 100_000_000, MaxBps: 400_000_000_000, MinSampleInterval: secs(45)},
			links: 1,
			want:  TrafficParams{PacketRate: 833_333, PacketSize: 1500, TargetBPS: 833_333 * 12000, Duration: 90 * time.Second},
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got, err := CalculateRateAndSize(tc.speed, tc.caps, tc.links, tc.duration)
			if err != nil {
				t.Fatalf("CalculateRateAndSize() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("CalculateRateAndSize() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCalculateRateAndSizeErrors(t *testing.T) {
	caps := &plqpb.PacketGeneratorCapabilities{MinMtu: 64, MaxMtu: 8184, MaxPps: 100_000_000}
	tests := []struct {
		desc  string
		speed uint64
		caps  *plqpb.PacketGeneratorCapabilities
		links int
	}{
		{"zero speed", 0, caps, 1},
		{"nil caps", 100_000_000_000, nil, 1},
		{"zero max_mtu", 100_000_000_000, &plqpb.PacketGeneratorCapabilities{MaxPps: 1}, 1},
		{"zero links", 100_000_000_000, caps, 0},
	}
	for _, tc := range tests {
		if _, err := CalculateRateAndSize(tc.speed, tc.caps, tc.links, 0); err == nil {
			t.Errorf("CalculateRateAndSize(%s) = nil error, want error", tc.desc)
		}
	}
}

func TestCalculateDurationsForVendors(t *testing.T) {
	genCaps := &plqpb.PacketGeneratorCapabilities{MinSetupDuration: secs(25), MinTeardownDuration: secs(15), MinSampleInterval: secs(10)}
	refCaps := &plqpb.ReflectorCapabilities{AsicLoopback: &plqpb.AsicLoopbackCapabilities{MinSetupDuration: secs(25), MinTeardownDuration: secs(15)}}
	tests := []struct {
		desc      string
		genVendor ondatra.Vendor
		genCaps   *plqpb.PacketGeneratorCapabilities
		want      Durations
	}{
		{
			desc: "defaults", genVendor: ondatra.NOKIA, genCaps: genCaps,
			want: Durations{
				GenPreSync: 20 * time.Second, RefPreSync: 0,
				GenSetup: 30 * time.Second, RefSetup: 40 * time.Second,
				Test:        180 * time.Second,
				GenPostSync: 0, RefPostSync: 30 * time.Second,
				GenTeardown: 30 * time.Second, RefTeardown: 15 * time.Second,
				PollTimeout: 265*time.Second + 120*time.Second,
			},
		},
		{
			desc: "Cisco carrier-delay floors", genVendor: ondatra.CISCO, genCaps: genCaps,
			want: Durations{
				GenPreSync: 40 * time.Second, RefPreSync: 30 * time.Second,
				GenSetup: 210 * time.Second, RefSetup: 210 * time.Second,
				Test:        180 * time.Second,
				GenPostSync: 0, RefPostSync: 30 * time.Second,
				GenTeardown: 30 * time.Second, RefTeardown: 15 * time.Second,
				PollTimeout: 465*time.Second + 120*time.Second,
			},
		},
		{
			desc: "generator minimum above reflector setup keeps phases coupled", genVendor: ondatra.JUNIPER,
			genCaps: &plqpb.PacketGeneratorCapabilities{MinSetupDuration: secs(60), MinTeardownDuration: secs(1), MinSampleInterval: secs(10)},
			want: Durations{
				GenPreSync: 10 * time.Second, RefPreSync: 0,
				GenSetup: 60 * time.Second, RefSetup: 60 * time.Second,
				Test:        180 * time.Second,
				GenPostSync: 0, RefPostSync: 30 * time.Second,
				GenTeardown: 30 * time.Second, RefTeardown: 15 * time.Second,
				PollTimeout: 285*time.Second + 120*time.Second,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got, err := CalculateDurationsForVendors(tc.genVendor, tc.genVendor, tc.genCaps, refCaps, 180*time.Second)
			if err != nil {
				t.Fatalf("CalculateDurationsForVendors() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("CalculateDurationsForVendors() = %+v, want %+v", got, tc.want)
			}
			// Generator traffic must start at least defaultSyncBuffer after reflector setup ends.
			if genStart, refReady := got.GenPreSync+got.GenSetup, got.RefPreSync+got.RefSetup; genStart < refReady+defaultSyncBuffer {
				t.Errorf("generator traffic starts at %v, before reflector ready at %v + %v", genStart, refReady, defaultSyncBuffer)
			}
		})
	}
}

func TestCalculateDurationsErrors(t *testing.T) {
	genCaps := &plqpb.PacketGeneratorCapabilities{}
	if _, err := CalculateDurations(nil, &plqpb.ReflectorCapabilities{}, 0); err == nil {
		t.Error("CalculateDurations(nil genCaps) = nil error, want error")
	}
	if _, err := CalculateDurations(genCaps, nil, 0); err == nil {
		t.Error("CalculateDurations(nil refCaps) = nil error, want error")
	}
	if _, err := CalculateDurations(genCaps, &plqpb.ReflectorCapabilities{}, 0); err == nil {
		t.Error("CalculateDurations(refCaps without loopback timing) = nil error, want error")
	}
}

func okResult(sent, rx uint64) *plqpb.QualificationResult {
	return &plqpb.QualificationResult{
		State:           plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED,
		Status:          &statuspb.Status{Code: int32(codes.OK)},
		PacketsSent:     sent,
		PacketsReceived: rx,
	}
}

func TestValidateStatsPair(t *testing.T) {
	traffic := TrafficParams{PacketRate: 1000, Duration: 10 * time.Second}
	failedRef := &plqpb.QualificationResult{
		State:  plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED,
		Status: &statuspb.Status{Code: int32(codes.Internal), Message: "reflector failed"},
	}
	erroredRef := &plqpb.QualificationResult{State: plqpb.QualificationState_QUALIFICATION_STATE_ERROR}
	tests := []struct {
		desc              string
		gen, ref          *plqpb.QualificationResult
		expected          TrafficParams
		validateReflector bool
		wantErr           bool
	}{
		{
			desc: "healthy with reflector counters", gen: okResult(10000, 10000), ref: okResult(10000, 10000),
			expected: traffic, validateReflector: true,
		},
		{
			desc: "healthy without reflector counters", gen: okResult(10000, 10000), ref: okResult(0, 0),
			expected: traffic,
		},
		{
			desc: "reflector status error without reflector counters", gen: okResult(10000, 10000),
			ref: failedRef, expected: traffic, wantErr: true,
		},
		{
			desc: "reflector state not COMPLETED without reflector counters", gen: okResult(10000, 10000),
			ref: erroredRef, expected: traffic, wantErr: true,
		},
		{
			desc: "missing reflector result without reflector counters", gen: okResult(10000, 10000),
			expected: traffic, wantErr: true,
		},
		{
			desc: "missing reflector result with reflector counters", gen: okResult(10000, 10000),
			expected: traffic, validateReflector: true, wantErr: true,
		},
		{
			desc: "reflector status error with reflector counters", gen: okResult(10000, 10000),
			ref: failedRef, expected: traffic, validateReflector: true, wantErr: true,
		},
		{
			desc: "generator and reflector status and state valid", gen: okResult(10000, 10000),
			ref: okResult(10000, 10000), expected: traffic, validateReflector: true,
		},
		{
			desc: "generator status error", ref: okResult(10000, 10000), expected: traffic,
			gen: &plqpb.QualificationResult{
				State:       plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED,
				Status:      &statuspb.Status{Code: int32(codes.FailedPrecondition), Message: "generator failed"},
				PacketsSent: 10000, PacketsReceived: 10000,
			},
			validateReflector: true, wantErr: true,
		},
		{
			desc: "generator state not COMPLETED", ref: okResult(10000, 10000), expected: traffic,
			gen: &plqpb.QualificationResult{
				State:       plqpb.QualificationState_QUALIFICATION_STATE_RUNNING,
				PacketsSent: 10000, PacketsReceived: 10000,
			},
			validateReflector: true, wantErr: true,
		},
		{
			desc: "missing generator result", ref: okResult(10000, 10000), expected: traffic,
			wantErr: true,
		},
		{
			desc: "generator loss above tolerance", gen: okResult(10000, 9000), ref: okResult(0, 0),
			expected: traffic, wantErr: true,
		},
		{
			desc: "generator below 50% of expected volume", gen: okResult(4000, 4000), ref: okResult(0, 0),
			expected: traffic, wantErr: true,
		},
		{
			desc: "generator drops", ref: okResult(0, 0), expected: traffic, wantErr: true,
			gen: &plqpb.QualificationResult{
				State: plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED, PacketsSent: 10000, PacketsReceived: 10000, PacketsDropped: 1,
			},
		},
		{
			desc: "reflector loss above tolerance", gen: okResult(10000, 10000), ref: okResult(10000, 9000),
			expected: traffic, validateReflector: true, wantErr: true,
		},
		{
			desc: "injector below packet_count", gen: okResult(5, 5), ref: okResult(0, 0),
			expected: TrafficParams{UseInjector: true, PacketCount: 10}, wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			err := ValidateStatsPair(tc.gen, tc.ref, tc.expected, tc.validateReflector)
			if gotErr := err != nil; gotErr != tc.wantErr {
				t.Errorf("ValidateStatsPair() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestValidateDeleteResults(t *testing.T) {
	resp := &plqpb.DeleteResponse{Results: map[string]*statuspb.Status{
		"ok":       {Code: int32(codes.OK)},
		"canceled": {Code: int32(codes.Canceled)},
		"notfound": {Code: int32(codes.NotFound)},
	}}
	tests := []struct {
		desc          string
		ids           []string
		allowCanceled bool
		wantCanceled  int
		wantErrs      int
	}{
		{"all OK", []string{"ok"}, false, 0, 0},
		{"canceled allowed", []string{"ok", "canceled"}, true, 1, 0},
		{"canceled not allowed", []string{"canceled"}, false, 0, 1},
		{"not found is an error", []string{"notfound"}, true, 0, 1},
		{"missing status is an error", []string{"absent"}, true, 0, 1},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			canceled, errs := validateDeleteResults("dut", tc.ids, resp, tc.allowCanceled)
			if len(canceled) != tc.wantCanceled || len(errs) != tc.wantErrs {
				t.Errorf("validateDeleteResults() = %d canceled, %d errors (%v); want %d canceled, %d errors", len(canceled), len(errs), errs, tc.wantCanceled, tc.wantErrs)
			}
		})
	}
}

func TestValidateCreateResponse(t *testing.T) {
	resp := &plqpb.CreateResponse{Status: map[string]*statuspb.Status{
		"gen": {Code: int32(codes.OK)},
		"ref": {Code: int32(codes.OK)},
		"bad": {Code: int32(codes.InvalidArgument), Message: "unsupported"},
	}}
	tests := []struct {
		desc    string
		ids     []string
		wantErr bool
	}{
		{"all OK", []string{"gen", "ref"}, false},
		{"non-OK status", []string{"gen", "bad"}, true},
		{"missing status", []string{"missing"}, true},
	}
	for _, tc := range tests {
		if err := validateCreateResponse("dut", tc.ids, resp); (err != nil) != tc.wantErr {
			t.Errorf("validateCreateResponse(%s) error = %v, wantErr %v", tc.desc, err, tc.wantErr)
		}
	}
}

func TestPlanCreateCalls(t *testing.T) {
	dut1, dut2 := &ondatra.DUTDevice{}, &ondatra.DUTDevice{}
	cfg := func(id string) *plqpb.QualificationConfiguration {
		return &plqpb.QualificationConfiguration{Id: id}
	}
	// Two link pairs on dut1 (single-DUT topology) followed by a generator on dut2.
	entries := []createEntry{
		{dut: dut1, cfg: cfg("gen0"), id: "gen0"},
		{dut: dut1, cfg: cfg("ref0"), id: "ref0"},
		{dut: dut1, cfg: cfg("gen1"), id: "gen1"},
		{dut: dut1, cfg: cfg("ref1"), id: "ref1"},
		{dut: dut2, cfg: cfg("gen2"), id: "gen2"},
	}
	type call struct {
		dut *ondatra.DUTDevice
		ids []string
	}
	tests := []struct {
		desc          string
		perPortCreate bool
		want          []call
	}{
		{
			desc: "one Create per DUT",
			want: []call{
				{dut1, []string{"gen0", "ref0", "gen1", "ref1"}},
				{dut2, []string{"gen2"}},
			},
		},
		{
			desc:          "one Create per interface",
			perPortCreate: true,
			want: []call{
				{dut1, []string{"gen0"}},
				{dut1, []string{"ref0"}},
				{dut1, []string{"gen1"}},
				{dut1, []string{"ref1"}},
				{dut2, []string{"gen2"}},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got := planCreateCalls(entries, tc.perPortCreate)
			if len(got) != len(tc.want) {
				t.Fatalf("planCreateCalls() returned %d calls, want %d", len(got), len(tc.want))
			}
			for i, c := range got {
				if c.dut != tc.want[i].dut {
					t.Errorf("call %d: wrong DUT", i)
				}
				if len(c.cfgs) != len(c.ids) {
					t.Errorf("call %d: %d configs for %d IDs", i, len(c.cfgs), len(c.ids))
				}
				for j, id := range c.ids {
					if j >= len(tc.want[i].ids) || id != tc.want[i].ids[j] {
						t.Errorf("call %d: IDs %v, want %v", i, c.ids, tc.want[i].ids)
						break
					}
					if c.cfgs[j].GetId() != id {
						t.Errorf("call %d: config %d has ID %q, want %q", i, j, c.cfgs[j].GetId(), id)
					}
				}
			}
		})
	}
}

func TestIDsNotInListState(t *testing.T) {
	resp := &plqpb.ListResponse{Results: []*plqpb.ListResult{{Id: "a"}, {Id: "b"}}}
	if got := idsNotInListState(resp, []string{"a", "c"}, false); len(got) != 1 || got[0] != "a" {
		t.Errorf("idsNotInListState(wantPresent=false) = %v, want [a]", got)
	}
	if got := idsNotInListState(resp, []string{"a", "c"}, true); len(got) != 1 || got[0] != "c" {
		t.Errorf("idsNotInListState(wantPresent=true) = %v, want [c]", got)
	}
	if got := idsNotInListState(nil, []string{"a"}, true); len(got) != 1 || got[0] != "a" {
		t.Errorf("idsNotInListState(nil response) = %v, want [a]", got)
	}
}

func TestValidateResultStatusUnsetStatusIsOK(t *testing.T) {
	res := &plqpb.QualificationResult{State: plqpb.QualificationState_QUALIFICATION_STATE_COMPLETED}
	if err := validateResultStatus("reflector", res); err != nil {
		t.Errorf("validateResultStatus(unset status, COMPLETED) = %v, want nil", err)
	}
}

func TestIDsMatchListState(t *testing.T) {
	resp := &plqpb.ListResponse{Results: []*plqpb.ListResult{{Id: "a"}, {Id: "b"}}}
	tests := []struct {
		desc        string
		ids         []string
		wantPresent bool
		want        bool
	}{
		{"all present", []string{"a", "b"}, true, true},
		{"one missing", []string{"a", "c"}, true, false},
		{"all absent", []string{"c", "d"}, false, true},
		{"one still listed", []string{"a", "c"}, false, false},
	}
	for _, tc := range tests {
		target := make(map[string]bool)
		for _, id := range tc.ids {
			target[id] = true
		}
		if got := idsMatchListState(resp, target, tc.wantPresent); got != tc.want {
			t.Errorf("idsMatchListState(%s) = %v, want %v", tc.desc, got, tc.want)
		}
	}
}

func TestLinkAndLAGAddresses(t *testing.T) {
	tests := []struct {
		desc           string
		got            func() (interfaceAddressing, interfaceAddressing, error)
		wantA4, wantB4 string
		wantA6, wantB6 string
	}{
		{
			desc:   "single-DUT link 0",
			got:    func() (interfaceAddressing, interfaceAddressing, error) { return linkAddresses(0, true, "p1", "p2") },
			wantA4: "192.0.2.1", wantB4: "192.0.2.5", wantA6: "2001:db8:1:1::1", wantB6: "2001:db8:1:2::1",
		},
		{
			desc:   "single-DUT link 1",
			got:    func() (interfaceAddressing, interfaceAddressing, error) { return linkAddresses(1, true, "p3", "p4") },
			wantA4: "192.0.2.9", wantB4: "192.0.2.13", wantA6: "2001:db8:1:3::1", wantB6: "2001:db8:1:4::1",
		},
		{
			desc:   "single-DUT LAG set 0",
			got:    func() (interfaceAddressing, interfaceAddressing, error) { return lagAddresses(true, "lag1", "lag2", 0) },
			wantA4: "203.0.113.5", wantB4: "203.0.113.9", wantA6: "2001:db8:1:80::1", wantB6: "2001:db8:1:81::1",
		},
		{
			desc:   "single-DUT LAG set 1",
			got:    func() (interfaceAddressing, interfaceAddressing, error) { return lagAddresses(true, "lag3", "lag4", 1) },
			wantA4: "203.0.113.13", wantB4: "203.0.113.17", wantA6: "2001:db8:1:82::1", wantB6: "2001:db8:1:83::1",
		},
		{
			desc: "two-DUT LAG set 0",
			got: func() (interfaceAddressing, interfaceAddressing, error) {
				return lagAddresses(false, "lag1", "lag1", 0)
			},
			wantA4: "203.0.113.1", wantB4: "203.0.113.2", wantA6: "2001:db8:1:7f::1", wantB6: "2001:db8:1:7f::2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			a, b, err := tc.got()
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if a.ipv4 != tc.wantA4 || b.ipv4 != tc.wantB4 || a.ipv6 != tc.wantA6 || b.ipv6 != tc.wantB6 {
				t.Errorf("got A=%s/%s B=%s/%s, want A=%s/%s B=%s/%s", a.ipv4, a.ipv6, b.ipv4, b.ipv6, tc.wantA4, tc.wantA6, tc.wantB4, tc.wantB6)
			}
			if a.ipv4Len != 30 || a.ipv6Len != 126 {
				t.Errorf("got prefix lengths /%d and /%d, want /30 and /126", a.ipv4Len, a.ipv6Len)
			}
		})
	}
}

func TestAddressErrors(t *testing.T) {
	if _, _, err := lagAddresses(true, "a", "b", -1); err == nil {
		t.Error("lagAddresses(lagIdx=-1) = nil error, want error")
	}
	if _, _, err := lagAddresses(true, "a", "b", 31); err == nil {
		t.Error("lagAddresses(lagIdx=31) = nil error, want subnet slot overflow error")
	}
	if _, _, err := linkAddresses(-1, true, "a", "b"); err == nil {
		t.Error("linkAddresses(idx=-1) = nil error, want error")
	}
}

func TestIsChannelizedJuniperInjector(t *testing.T) {
	withInjector := &plqpb.CapabilitiesResponse{Generator: &plqpb.GeneratorCapabilities{PacketInjector: &plqpb.PacketInjectorCapabilities{}}}
	tests := []struct {
		desc   string
		vendor ondatra.Vendor
		port   string
		caps   *plqpb.CapabilitiesResponse
		want   bool
	}{
		{"Juniper channelized port with injector", ondatra.JUNIPER, "et-0/0/1:2", withInjector, true},
		{"Juniper non-channelized port", ondatra.JUNIPER, "et-0/0/1", withInjector, false},
		{"Juniper without injector capabilities", ondatra.JUNIPER, "et-0/0/1:2", &plqpb.CapabilitiesResponse{}, false},
		{"other vendor", ondatra.ARISTA, "Ethernet1/1:2", withInjector, false},
		{"nil capabilities", ondatra.JUNIPER, "et-0/0/1:2", nil, false},
	}
	for _, tc := range tests {
		if got := isChannelizedJuniperInjector(tc.vendor, tc.port, tc.caps); got != tc.want {
			t.Errorf("isChannelizedJuniperInjector(%s) = %v, want %v", tc.desc, got, tc.want)
		}
	}
}

func TestInjectorHelpers(t *testing.T) {
	if got := clampInjectedPacketCount(0, 0, 10); got != 10 {
		t.Errorf("clampInjectedPacketCount(0, 0, 10) = %d, want 10", got)
	}
	if got := clampInjectedPacketCount(20, 100, 10); got != 20 {
		t.Errorf("clampInjectedPacketCount(20, 100, 10) = %d, want 20", got)
	}
	if got := clampInjectedPacketCount(0, 5, 10); got != 5 {
		t.Errorf("clampInjectedPacketCount(0, 5, 10) = %d, want 5", got)
	}
	pmdOnly := []plqpb.PacketInjectorLoopbackMode{plqpb.PacketInjectorLoopbackMode_PACKET_INJECTOR_LOOPBACK_MODE_PMD}
	if got := chooseInjectorLoopbackMode(pmdOnly); got != plqpb.PacketInjectorLoopbackMode_PACKET_INJECTOR_LOOPBACK_MODE_PMD {
		t.Errorf("chooseInjectorLoopbackMode(PMD only) = %v, want PMD", got)
	}
	both := append(pmdOnly, plqpb.PacketInjectorLoopbackMode_PACKET_INJECTOR_LOOPBACK_MODE_ASIC)
	if got := chooseInjectorLoopbackMode(both); got != plqpb.PacketInjectorLoopbackMode_PACKET_INJECTOR_LOOPBACK_MODE_ASIC {
		t.Errorf("chooseInjectorLoopbackMode(PMD and ASIC) = %v, want ASIC", got)
	}
}
