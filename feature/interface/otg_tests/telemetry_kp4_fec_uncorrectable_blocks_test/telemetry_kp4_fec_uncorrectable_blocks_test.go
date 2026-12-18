// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//		http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package telemetry_kp4_fec_uncorrectable_blocks_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	sampleInterval          = 30 * time.Second
	sampleIntervalTolerance = 5 * time.Second
	operStatusTimeout       = 2 * time.Minute
	sampleWaitTimeout       = 300 * time.Second
	expectedSamples         = 3
	testDescription         = "Host/ASIC KP4 FEC uncorrectable blocks telemetry"
)

var (
	supportedSpeeds = map[ondatra.Speed]bool{
		ondatra.Speed100Gb: true,
		ondatra.Speed400Gb: true,
		ondatra.Speed800Gb: true,
	}
	allowedKP4FECModes = map[oc.E_IfEthernet_INTERFACE_FEC]bool{
		oc.IfEthernet_INTERFACE_FEC_FEC_RS544:                     true,
		oc.IfEthernet_INTERFACE_FEC_FEC_RS544_LOW_LATENCY:         true,
		oc.IfEthernet_INTERFACE_FEC_FEC_RS544_2X_INTERLEAVE:       true,
		oc.IfEthernet_INTERFACE_FEC_FEC_RS544_2X_INTERLEAVE_CL172: true,
		oc.IfEthernet_INTERFACE_FEC_FEC_RS544_2X_INTERLEAVE_ETC:   true,
	}
	disallowedPMDs = map[oc.E_TransportTypes_ETHERNET_PMD_TYPE]bool{
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_400GBASE_ZR:    true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_800GBASE_ZR:    true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_DR:    true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_FR:    true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_LR4:   true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_SR4:   true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_CWDM4: true,
		oc.TransportTypes_ETHERNET_PMD_TYPE_ETH_100GBASE_PSM4:  true,
	}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

type fecSample struct {
	val        *ygnmi.Value[uint64]
	receivedAt time.Time
}

// fecSampleStream collects fresh gNMI SAMPLE updates via ygnmi.Watch without
// static sleeps or returning stale cached values when an interval is missed.
type fecSampleStream struct {
	cancel     context.CancelFunc
	notify     chan struct{}
	mu         sync.Mutex
	samples    []fecSample
	nonPresent int
	err        error
}

func newFECSampleStream(t *testing.T, dut *ondatra.DUTDevice, intfName string, interval time.Duration) *fecSampleStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		cancel()
		t.Fatalf("Unable to create ygnmi client for %s: %v", dut.ID(), err)
	}
	s := &fecSampleStream{
		cancel: cancel,
		notify: make(chan struct{}, 1),
	}
	q := gnmi.OC().Interface(intfName).Ethernet().Counters().FecUncorrectableBlocks().State()
	watcher := ygnmi.Watch(ctx, c, q, func(v *ygnmi.Value[uint64]) error {
		if !v.IsPresent() {
			s.mu.Lock()
			s.nonPresent++
			s.mu.Unlock()
			return ygnmi.Continue
		}
		s.mu.Lock()
		s.samples = append(s.samples, fecSample{
			val:        v,
			receivedAt: time.Now(),
		})
		s.mu.Unlock()
		select {
		case s.notify <- struct{}{}:
		default:
		}
		return ygnmi.Continue
	}, ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE), ygnmi.WithSampleInterval(interval))
	go func() {
		_, watchErr := watcher.Await()
		if errors.Is(watchErr, context.Canceled) || ctx.Err() != nil {
			return
		}
		if watchErr == nil {
			watchErr = errors.New("ygnmi.Watch stopped unexpectedly")
		}
		s.mu.Lock()
		s.err = watchErr
		s.mu.Unlock()
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}()
	return s
}

func (s *fecSampleStream) close() {
	s.cancel()
}

func (s *fecSampleStream) streamErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *fecSampleStream) awaitFreshSamples(count int, afterTime time.Time, timeout time.Duration) ([]fecSample, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		s.mu.Lock()
		var fresh []fecSample
		for _, sample := range s.samples {
			if afterTime.IsZero() || sample.receivedAt.After(afterTime) {
				fresh = append(fresh, sample)
				if len(fresh) == count {
					s.mu.Unlock()
					return fresh, nil
				}
			}
		}
		streamErr := s.err
		nonPresent := s.nonPresent
		s.mu.Unlock()
		if streamErr != nil {
			return fresh, fmt.Errorf("SAMPLE subscription ended prematurely after %d/%d samples (ignored %d non-present updates): %w", len(fresh), count, nonPresent, streamErr)
		}
		select {
		case <-s.notify:
		case <-timer.C:
			s.mu.Lock()
			nonPresent = s.nonPresent
			s.mu.Unlock()
			var details []string
			for i, sample := range fresh {
				v, _ := sample.val.Val()
				details = append(details, fmt.Sprintf("#%d=%d(dev=%v,recv=%v)", i+1, v, sample.val.Timestamp, sample.receivedAt))
			}
			return fresh, fmt.Errorf("timed out after %v waiting for %d fresh SAMPLE reports (got %d [%s], ignored %d non-present updates)", timeout, count, len(fresh), strings.Join(details, ", "), nonPresent)
		}
	}
}

func setOTGPortLinkState(t *testing.T, ate *ondatra.ATEDevice, port *ondatra.Port, state gosnappi.StatePortLinkStateEnum) {
	t.Helper()
	action := gosnappi.NewControlState()
	action.Port().Link().SetPortNames([]string{port.ID()}).SetState(state)
	ate.OTG().SetControlState(t, action)
}

func lookupOptionalFECMode(t *testing.T, dut *ondatra.DUTDevice, intfName string) (oc.E_IfEthernet_INTERFACE_FEC, bool) {
	t.Helper()
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("Unable to create ygnmi client for %s: %v", dut.ID(), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	q := gnmi.OC().Interface(intfName).Ethernet().FecMode().State()
	val, err := ygnmi.Lookup(ctx, c, q)
	if err != nil {
		if st, ok := status.FromError(err); ok {
			switch st.Code() {
			case codes.InvalidArgument, codes.NotFound, codes.Unimplemented:
				t.Logf("/interfaces/interface[name=%s]/ethernet/state/fec-mode is unsupported (%v); continuing", intfName, err)
				return oc.IfEthernet_INTERFACE_FEC_UNSET, false
			}
		}
		t.Fatalf("Lookup of /interfaces/interface[name=%s]/ethernet/state/fec-mode failed: %v", intfName, err)
	}
	return val.Val()
}

func setupDUTAndOTG(t *testing.T, dut *ondatra.DUTDevice, dp1 *ondatra.Port, ate *ondatra.ATEDevice, ap1 *ondatra.Port) {
	t.Helper()
	// Step 1: Select dut:port1 <-> ate:port1 and validate port speed tier.
	t.Logf("Step 1 (Setup): Validating selected port %s <-> %s (speed: %v, PMD: %v)", dp1.Name(), ap1.ID(), dp1.Speed(), dp1.PMD())
	if dp1.Speed() != 0 && !supportedSpeeds[dp1.Speed()] {
		t.Fatalf("Unsupported port speed %v on %s; want 100GE (PAM4 breakout), 400GE, or 800GE", dp1.Speed(), dp1.Name())
	}
	// Step 2: Capture baseline interface config, register cleanup, and apply
	// minimal DUT config (description + enabled only; leave fec-mode at default).
	intfPath := gnmi.OC().Interface(dp1.Name())
	origDesc := gnmi.Lookup(t, dut, intfPath.Description().Config())
	origEnabled := gnmi.Lookup(t, dut, intfPath.Enabled().Config())
	t.Cleanup(func() {
		t.Logf("Cleanup: Restoring baseline description and enabled config on %s", dp1.Name())
		if desc, present := origDesc.Val(); present {
			gnmi.Update(t, dut, intfPath.Description().Config(), desc)
		} else {
			gnmi.Delete(t, dut, intfPath.Description().Config())
		}
		if enabled, present := origEnabled.Val(); present {
			gnmi.Update(t, dut, intfPath.Enabled().Config(), enabled)
		} else {
			gnmi.Delete(t, dut, intfPath.Enabled().Config())
		}
	})
	t.Logf("Step 2 (Setup): Updating type=ethernetCsmacd, description, and enabled=true on %s (leaving fec-mode unconfigured)", dp1.Name())
	intfCfg := &oc.Interface{}
	intfCfg.SetName(dp1.Name())
	intfCfg.SetType(oc.IETFInterfaces_InterfaceType_ethernetCsmacd)
	intfCfg.SetDescription(testDescription)
	intfCfg.SetEnabled(true)
	gnmi.Update(t, dut, intfPath.Config(), intfCfg)
	// Push minimal port-only OTG config (no subinterfaces, IP addresses, or L3 traffic).
	t.Logf("Step 2 (Setup): Pushing minimal port-only OTG config for %s", ap1.ID())
	cfg := gosnappi.NewConfig()
	cfg.Ports().Add().SetName(ap1.ID())
	ate.OTG().PushConfig(t, cfg)
	if !deviations.ATEPortLinkStateOperationsUnsupported(ate) {
		setOTGPortLinkState(t, ate, ap1, gosnappi.StatePortLinkState.UP)
	}
	// Step 3: Verify oper-status UP, host/ASIC KP4 (RS544) FEC mode, and non-ZR/ZR+, non-NRZ PMD.
	t.Logf("Step 3 (Setup): Waiting for %s oper-status to be UP (timeout %v)", dp1.Name(), operStatusTimeout)
	gnmi.Await(t, dut, intfPath.OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP)
	t.Logf("Step 3 (Setup): Checking default host/ASIC FEC mode on %s when supported", dp1.Name())
	if fecMode, present := lookupOptionalFECMode(t, dut, dp1.Name()); !present {
		t.Logf("/interfaces/interface[name=%s]/ethernet/state/fec-mode is not present; continuing", dp1.Name())
	} else if !allowedKP4FECModes[fecMode] {
		t.Fatalf("Interface %s reports fec-mode %v; want an active PAM4 RS544 (KP4) mode (not FEC_DISABLED, FEC_FC, or FEC_RS528)", dp1.Name(), fecMode)
	} else {
		t.Logf("Verified %s ethernet/state/fec-mode = %v", dp1.Name(), fecMode)
	}
	t.Logf("Step 3 (Setup): Checking transceiver ethernet-pmd when supported on %s", dp1.Name())

	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("Unable to create ygnmi client for %s: %v", dut.ID(), err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	trVal, err := ygnmi.Lookup(ctx, c, intfPath.Transceiver().State())
	if err != nil {
		t.Logf("Transceiver telemetry not supported on %s: %v; skipping PMD check", dp1.Name(), err)
		return
	}
	trName, trPresent := trVal.Val()
	if !trPresent || trName == "" {
		t.Logf("Transceiver reference not present on %s; skipping transceiver ethernet-pmd check", dp1.Name())
		return
	}
	pmdVal, err := ygnmi.Lookup(ctx, c, gnmi.OC().Component(trName).Transceiver().EthernetPmd().State())
	if err != nil {
		t.Logf("Transceiver %s ethernet-pmd telemetry not supported: %v; skipping PMD check", trName, err)
		return
	}
	pmd, pmdPresent := pmdVal.Val()
	if !pmdPresent {
		t.Logf("Transceiver %s ethernet-pmd telemetry not present; skipping PMD check", trName)
		return
	}

	if disallowedPMDs[pmd] || strings.Contains(pmd.String(), "ZR") {
		t.Fatalf("Transceiver %s on %s has disallowed PMD %v (ZR/ZR+ or NRZ-host-SerDes PMDs are excluded)", trName, dp1.Name(), pmd)
	}
	t.Logf("Verified transceiver %s on %s has allowed PMD %v", trName, dp1.Name(), pmd)
}

func validateSampleReports(t *testing.T, samples []fecSample, label string) []uint64 {
	t.Helper()
	if len(samples) != expectedSamples {
		t.Fatalf("%s: got %d SAMPLE reports, want %d", label, len(samples), expectedSamples)
	}
	vals := make([]uint64, 0, len(samples))
	for i, s := range samples {
		v, present := s.val.Val()
		if !present {
			t.Fatalf("%s: sample %d fec-uncorrectable-blocks leaf is not present", label, i+1)
		}
		vals = append(vals, v)
		t.Logf("%s: sample %d = %d (device ts: %v, recv ts: %v)", label, i+1, v, s.val.Timestamp, s.receivedAt)
		if i > 0 {
			interval := sampleDelta(samples[i-1], s)
			minInterval := sampleInterval - sampleIntervalTolerance
			maxInterval := sampleInterval + sampleIntervalTolerance
			if interval < minInterval || interval > maxInterval {
				t.Errorf("%s: interval between sample %d and %d = %v, want within [%v, %v]", label, i, i+1, interval, minInterval, maxInterval)
			}
		}
	}
	return vals
}

func sampleDelta(prev, cur fecSample) time.Duration {
	if !prev.val.Timestamp.IsZero() && !cur.val.Timestamp.IsZero() && cur.val.Timestamp.After(prev.val.Timestamp) {
		return cur.val.Timestamp.Sub(prev.val.Timestamp)
	}
	return cur.receivedAt.Sub(prev.receivedAt)
}

// TestKP4FECUncorrectableBlocks validates presence, 30s SAMPLE streaming,
// clean-link stability, and post-flap monotonicity/stability of the host/ASIC
// Ethernet KP4 FEC uncorrectable block counter (gNMI-1.31).
func TestKP4FECUncorrectableBlocks(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	dp1 := dut.Port(t, "port1")
	ate := ondatra.ATE(t, "ate")
	ap1 := ate.Port(t, "port1")
	setupDUTAndOTG(t, dut, dp1, ate, ap1)
	var (
		stream     *fecSampleStream
		baseline   uint64
		baselineOK bool
	)
	t.Cleanup(func() {
		if stream != nil {
			stream.close()
		}
	})
	t.Run("gNMI-1.31.1: Clean link SAMPLE telemetry stability", func(t *testing.T) {
		intfPath := gnmi.OC().Interface(dp1.Name())
		// Step 1: Confirm oper-status is UP.
		t.Logf("gNMI-1.31.1 Step 1: Confirming %s oper-status is UP", dp1.Name())
		gnmi.Await(t, dut, intfPath.OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP)
		// Step 2: Start 30s SAMPLE subscription for fec-uncorrectable-blocks.
		t.Logf("gNMI-1.31.1 Step 2: Starting SAMPLE (%v) subscription for fec-uncorrectable-blocks on %s", sampleInterval, dp1.Name())
		stream = newFECSampleStream(t, dut, dp1.Name(), sampleInterval)
		// Step 3: Wait for 3 consecutive SAMPLE reports.
		t.Logf("gNMI-1.31.1 Step 3: Waiting for %d consecutive SAMPLE reports (timeout %v)", expectedSamples, sampleWaitTimeout)
		samples, err := stream.awaitFreshSamples(expectedSamples, time.Time{}, sampleWaitTimeout)
		if err != nil {
			t.Fatalf("gNMI-1.31.1: Failed collecting clean-link SAMPLE reports: %v", err)
		}
		// Step 4: Validate presence, interval spacing, and equality across all 3 reports.
		t.Log("gNMI-1.31.1 Step 4: Validating presence, 30s interval, and clean-link stability")
		vals := validateSampleReports(t, samples, "gNMI-1.31.1")
		if vals[0] != vals[1] || vals[1] != vals[2] {
			t.Fatalf("gNMI-1.31.1: fec-uncorrectable-blocks changed on a clean stable link: r1=%d, r2=%d, r3=%d", vals[0], vals[1], vals[2])
		}
		baseline = vals[2]
		baselineOK = true
		t.Logf("gNMI-1.31.1: Passed; baseline_uncorrectable_blocks = %d", baseline)
	})
	t.Run("gNMI-1.31.2: OTG-side link flap and post-recovery counter behavior", func(t *testing.T) {
		if deviations.ATEPortLinkStateOperationsUnsupported(ate) {
			t.Skip("Skipping gNMI-1.31.2: ATE does not support port link-state operations")
		}
		if !baselineOK {
			t.Fatalf("Cannot run gNMI-1.31.2 without a valid baseline from gNMI-1.31.1")
		}
		intfPath := gnmi.OC().Interface(dp1.Name())
		// Step 1: Keep the 30s SAMPLE subscription active, or re-establish it if interrupted.
		if stream == nil || stream.streamErr() != nil {
			if stream != nil {
				t.Logf("gNMI-1.31.2 Step 1: Existing SAMPLE subscription interrupted (%v); re-establishing", stream.streamErr())
				stream.close()
			}
			stream = newFECSampleStream(t, dut, dp1.Name(), sampleInterval)
		} else {
			t.Log("gNMI-1.31.2 Step 1: Reusing active 30s SAMPLE subscription from gNMI-1.31.1")
		}
		var portRestored bool
		t.Cleanup(func() {
			if !portRestored {
				t.Logf("Cleanup: Ensuring OTG port %s link state is restored to UP", ap1.ID())
				setOTGPortLinkState(t, ate, ap1, gosnappi.StatePortLinkState.UP)
			}
		})
		t.Logf("gNMI-1.31.2 Step 2: Setting OTG port %s link state DOWN", ap1.ID())
		setOTGPortLinkState(t, ate, ap1, gosnappi.StatePortLinkState.DOWN)
		// Step 3: Wait for DUT oper-status DOWN.
		t.Logf("gNMI-1.31.2 Step 3: Waiting for %s oper-status to transition DOWN", dp1.Name())
		gnmi.Await(t, dut, intfPath.OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_DOWN)
		// Step 4: Restore ate:port1 link state UP.
		t.Logf("gNMI-1.31.2 Step 4: Restoring OTG port %s link state UP", ap1.ID())
		setOTGPortLinkState(t, ate, ap1, gosnappi.StatePortLinkState.UP)
		portRestored = true
		// Step 5: Wait for DUT oper-status UP.
		t.Logf("gNMI-1.31.2 Step 5: Waiting for %s oper-status to return UP", dp1.Name())
		gnmi.Await(t, dut, intfPath.OperStatus().State(), operStatusTimeout, oc.Interface_OperStatus_UP)
		recoveryTime := time.Now()
		// Step 6: Wait for 3 consecutive SAMPLE reports emitted after oper-status returns UP.
		t.Logf("gNMI-1.31.2 Step 6: Waiting for %d fresh SAMPLE reports after recovery at %v", expectedSamples, recoveryTime)
		samples, err := stream.awaitFreshSamples(expectedSamples, recoveryTime, sampleWaitTimeout)
		if err != nil {
			t.Fatalf("gNMI-1.31.2: Failed collecting post-flap SAMPLE reports: %v", err)
		}
		// Step 7: Log observability on whether counter strictly incremented across the flap.
		vals := validateSampleReports(t, samples, "gNMI-1.31.2")
		incremented := false
		for _, v := range vals {
			if v > baseline {
				incremented = true
			}
		}
		t.Logf("gNMI-1.31.2 Step 7: Counter strictly incremented across OTG link flap: %t (baseline=%d, post=%v)", incremented, baseline, vals)
		// Step 8: Validate monotonicity (>= baseline) and post-recovery stability (p1 == p2 == p3).
		// TODO: Add strict increment verification (post_error > baseline) once OTG exposes
		// portable Layer 1 / RS-FEC codeword or symbol error injection.
		t.Log("gNMI-1.31.2 Step 8: Validating post-flap monotonicity and post-recovery stability")
		for i, v := range vals {
			if v < baseline {
				t.Errorf("gNMI-1.31.2: Post-flap sample %d decreased below baseline: got %d, baseline %d", i+1, v, baseline)
			}
		}
		if vals[0] != vals[1] || vals[1] != vals[2] {
			t.Errorf("gNMI-1.31.2: fec-uncorrectable-blocks changed after link stabilized UP: p1=%d, p2=%d, p3=%d", vals[0], vals[1], vals[2])
		}
	})
}
