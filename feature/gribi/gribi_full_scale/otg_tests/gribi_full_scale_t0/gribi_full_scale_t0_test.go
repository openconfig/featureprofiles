// Copyright 2024 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package gribi_full_scale_t0_test implements TE-14.5: gRIBI Scaling - full scale setup, target T0.
//
// Test structure (per README TE-14.5):
//
//	TestGRIBIFullScaleT0 — configures DUT+ATE once, programs gRIBI once, then runs
//	                        both fixed-size (64B) and IMIX traffic profiles as sub-tests,
//	                        each executing all five traffic scenarios simultaneously in a
//	                        single traffic pass and validates:
//	  1. Zero packet loss per flow.
//	  2. Outer-src IP correctness per scenario (encap → src111, repaired → src222, …).
//	  3. DSCP preservation end-to-end.
//	  4. Encap presence/absence (inner vs outer header inspection via OTG capture).
package gribifullscalet0_test

import (
	"flag"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/ondatra"
)

var (
	enablePacketCapture  = flag.Bool("enable_packet_capture", false, "Enable packet capture and deep packet inspection validation.")
	compactOTGFlows      = flag.Bool("compact_otg_flows", true, "Compact OTG flows to reduce the number of flows due to OTG port limits.")
	monitorHWUtilization = flag.Bool("monitor_hw_utilization", true, "Enable hardware resource utilization monitoring on the DUT.")
)

// ============================================================
// TestMain
// ============================================================

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// ============================================================
// Test
// ============================================================

// TestGRIBIFullScaleT0 validates TE-14.5 by running both fixed-size (64B) and
// IMIX traffic profiles using a table-driven approach. It performs full DUT
// setup once and executes all five traffic scenarios in a single traffic pass
// per sub-test.
func TestGRIBIFullScaleT0(t *testing.T) {
	params := cfgplugins.ScaleParams{
		// gRIBI & System parameters
		GRIBIBatchSize:    256,
		GRIBIBatchTimeout: 20 * time.Second,

		// Default VRF parameters
		NumDefaultNH:   640,
		NumDefaultNHG:  512,
		NumDefaultIPv4: 1_000,
		DefaultNHGLoadBalance: []cfgplugins.NHGLoadBalancingParams{
			{Pct: 40, NumNextHops: 8},
			{Pct: 40, NumNextHops: 16},
			{Pct: 15, NumNextHops: 32},
			{Pct: 5, NumNextHops: 64},
		},
		DefaultNHGWeight: []cfgplugins.NHGWeightParams{
			{Pct: 40, Config: cfgplugins.WCMP1in32},
			{Pct: 40, Config: cfgplugins.WCMP1in64},
			{Pct: 20, Config: cfgplugins.WCMP1in256},
		},

		// Transit VRF parameters
		NumTransitNH:  4_000,
		NumTransitNHG: 2000,
		TransitNHGLoadBalance: []cfgplugins.NHGLoadBalancingParams{
			{Pct: 100, NumNextHops: 2},
		},
		TransitNHGWeight: []cfgplugins.NHGWeightParams{
			{Pct: 100, Config: cfgplugins.ExplicitWeights{Weights: []uint64{1, 63}}},
		},
		NumTransitIPv4: 12_600,

		// Repair VRF parameters
		NumRepairIPv4: 12_600,
		NumRepairNHG:  1_000,

		// Encap / Decap VRF parameters
		NumEncapVRFs:       5,
		NumEncapIPv4PerVRF: 3_150,
		NumEncapIPv6PerVRF: 3_850,
		NumEncapNHPerVRF:   2_000,
		NumEncapNHGPerVRF:  500,
		EncapNHGLoadBalance: []cfgplugins.NHGLoadBalancingParams{
			{Pct: 75, NumNextHops: 4},
			{Pct: 20, NumNextHops: 8},
			{Pct: 3, NumNextHops: 16},
			{Pct: 2, NumNextHops: 32},
		},
		EncapNHGWeight: []cfgplugins.NHGWeightParams{
			{Pct: 75, Config: cfgplugins.WCMP1in16},
			{Pct: 20, Config: cfgplugins.WCMP1in32},
			{Pct: 5, Config: cfgplugins.WCMP1in64},
		},

		// Decap VRF parameters
		NumDecapEntries: func() int {
			if max := deviations.MaxSupportedDecapEntries(ondatra.DUT(t, "dut")); max != 0 {
				return int(max)
			}
			return 50
		}(),
		DecapDestsSubsetPct: 100,

		// OTG / Port parameters
		NumPort2VLANs: 640,

		// Traffic parameters
		TrafficRateMpps: 20_000_000,
		TrafficDuration: 5 * time.Minute,
		TrafficLossTol:  0,
	}
	cfgplugins.RunFullScaleTest(t, params, *enablePacketCapture, *compactOTGFlows, *monitorHWUtilization)
}
