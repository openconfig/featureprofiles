// Copyright 2026 Google LLC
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

package encap_frr_test

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/gopacket/layers"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/deviations"
	baseScenario "github.com/openconfig/featureprofiles/internal/encapfrr"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/samplestream"
	enumspb "github.com/openconfig/gribi/v1/proto/gribi_aft/enums"
	spb "github.com/openconfig/gribi/v1/proto/service"
	gribiclient "github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	// Uniform-mode TTL / Hop Limit contract values (TE-16.2.8-10).
	ttlLow              = 50
	ttlHigh             = 200
	ttlLowEgress        = 49
	ttlHighEgress       = 199
	ttlTransitInnerLow  = 100
	ttlTransitInnerHigh = 220

	// Burst parameters sized to stay strictly under 1 MiB RX capture buffers
	// (matching the 128-byte baseline frame size: 6,000 * 152 B = 0.87 MiB
	// worst-case encapped 8b; 0.73 MiB native 9b/9c; 0.64 MiB decapped 10b)
	// and well under the 4 MiB gRPC cap even with unsliced TX+RX (1.65 MiB).
	ttlFrameSize    = 128
	ttlRatePPS      = 1000
	ttlPktCount     = 1500
	ttlUDPSrcStart  = 49152
	ttlUDPSrcCount  = 1500 // 49152-50651 (1,500 distinct ports)
	ttlSrcIPv4Start = "198.51.100.1"
	ttlSrcIPv4Count = 100 // 198.51.100.1-198.51.100.100 (avoids .111/.222)
	ttlSrcIPv6Start = "2001:db8:100::1"
	ttlSrcIPv6Count = 100 // 2001:db8:100::1-2001:db8:100::64

	dscpEncapNoMatch = 30
	ipv6InnerPrefix  = "2001:db8:138:11::/64"
	ipv6InnerNet     = "2001:db8:138:11::"
	ipv6InnerDst     = "2001:db8:138:11::8"

	flowV4TTL50     = "V4-50"
	flowV4TTL200    = "V4-200"
	flowV6HL50      = "V6-50"
	flowV6HL200     = "V6-200"
	flowTransit44A  = "Transit-4in4-A"
	flowTransit44B  = "Transit-4in4-B"
	flowTransit64A  = "Transit-6in4-A"
	flowTransit64B  = "Transit-6in4-B"
	udpDstV4TTL50   = 50000
	udpDstV4TTL200  = 50001
	udpDstV6HL50    = 50002
	udpDstV6HL200   = 50003
	udpDstTransit4A = 50010
	udpDstTransit4B = 50011
	udpDstTransit6A = 50012
	udpDstTransit6B = 50013

	ttlMaxLossPct  = 2.99
	ttlMaxLossFrac = 0.0299
	ttlShareTol    = 0.05
	// minPerFlowBucketWeight gates the per-flow ">= 1 packet per bucket" check.
	// Smaller buckets (such as NH#11 at 1/16 and NH#12 at 3/16 on TE-16.2.8
	// baseline port-2) are verified in aggregate across all 4 flows via
	// ValidateTTLBucketShares (matching README) to avoid small-sample hash flake.
	minPerFlowBucketWeight = 0.20
	ttlSampleInterval      = 10 * time.Second
	ttlCounterTimeout      = 90 * time.Second
	ttlCounterDelayedTO    = 2 * time.Minute
	ttlReadinessTimeout    = 2 * time.Minute
	ttlFlowStartTimeout    = 15 * time.Second
	ttlFlowStopTimeout     = 30 * time.Second

	ttlVRFPolicyName = "vrf_selection_policy_c"
)

var (
	allTTLPortIDs    = []string{"port1", "port2", "port3", "port4"}
	nativeTTLFlows   = []string{flowV4TTL50, flowV4TTL200, flowV6HL50, flowV6HL200}
	transitTTLFlows  = []string{flowTransit44A, flowTransit44B, flowTransit64A, flowTransit64B}
	allTunnelDstIPs  = []string{gribiIPv4EntryVRF1111, gribiIPv4EntryVRF1112, gribiIPv4EntryVRF2221, gribiIPv4EntryVRF2222}
	ttlEncapIPv4Enum = enumspb.OpenconfigAftTypesEncapsulationHeaderType_OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
)

// configureISISIPv6 enables IPv6 unicast IS-IS (global and Level-2 on port-1,
// metric 200) alongside the baseline IPv4 IS-IS configuration for TE-16.2.8-10.
func configureISISIPv6(dut *ondatra.DUTDevice, globalISIS *oc.NetworkInstance_Protocol_Isis_Global, isisIntfLevel *oc.NetworkInstance_Protocol_Isis_Interface_Level) {
	afv6 := globalISIS.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	afv6.Enabled = ygot.Bool(true)
	if deviations.ISISSingleTopologyRequired(dut) {
		mt := afv6.GetOrCreateMultiTopology()
		mt.SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
		mt.SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
	}
	intfAFv6 := isisIntfLevel.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	intfAFv6.Metric = ygot.Uint32(200)
	if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
		intfAFv6.Enabled = nil
	} else {
		intfAFv6.Enabled = ygot.Bool(true)
	}
}

// addOTGBGPV6Routes advertises 2001:db8:138:11::/64 over the existing IPv4 iBGP
// MP-BGP session using explicit MANUAL/IPV6 next-hop mode (avoids ::ffff:203.0.113.10).
func addOTGBGPV6Routes(portName string, peer gosnappi.BgpV4Peer) {
	v6Routes := peer.V6Routes().Add().SetName(portName + ".BGP6.Route")
	v6Routes.SetNextHopIpv6Address(otgIsisPort1LoopV6).
		SetNextHopAddressType(gosnappi.BgpV6RouteRangeNextHopAddressType.IPV6).
		SetNextHopMode(gosnappi.BgpV6RouteRangeNextHopMode.MANUAL).
		Advanced().SetLocalPreference(100).SetIncludeLocalPreference(true)
	v6Routes.Addresses().Add().SetAddress(ipv6InnerNet).SetPrefix(64).SetCount(1).SetStep(1)
}

// lookupDUTPortMAC queries the DUT's operational Ethernet MAC for portID via
// gNMI, returning an empty string if it is not yet populated.
func lookupDUTPortMAC(t *testing.T, dut *ondatra.DUTDevice, portID string) string {
	t.Helper()
	pName := dut.Port(t, portID).Name()
	if mac, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(pName).Ethernet().MacAddress().State()).Val(); ok && mac != "" {
		t.Logf("Resolved DUT %s (%s) MAC via gNMI: %s", portID, pName, mac)
		return mac
	}
	t.Logf("DUT %s (%s) MAC not yet present via gNMI; will resolve via initial OTG ARP", portID, pName)
	return ""
}

// lookupOTGPort1GatewayMAC resolves DUT port-1's MAC from the OTG IPv4 ARP
// table after an initial protocol-only push when gNMI MAC telemetry was absent.
func lookupOTGPort1GatewayMAC(t *testing.T, otgDev *otg.OTG) string {
	t.Helper()
	if len(otgPortDevices) == 0 {
		t.Fatal("otgPortDevices is empty when resolving gateway MAC")
	}
	eths := otgPortDevices[0].Ethernets().Items()
	if len(eths) == 0 {
		t.Fatal("otgPortDevices[0] has no Ethernet interfaces when resolving gateway MAC")
	}
	ethName := eths[0].Name()
	for _, v := range gnmi.LookupAll(t, otgDev, gnmi.OTG().Interface(ethName).Ipv4NeighborAny().LinkLayerAddress().State()) {
		if mac, ok := v.Val(); ok && mac != "" {
			t.Logf("Resolved DUT port1 MAC via OTG ARP on %s: %s", ethName, mac)
			return mac
		}
	}
	t.Fatalf("Could not resolve DUT port1 gateway MAC on %s via OTG ARP", ethName)
	return ""
}

// addTTLFlows appends the 8 fixed-packet dual-stack TTL flows (TE-16.2.8-10) to
// the single upfront OTG config using TxRx().Port() so cross-AF 6in4/4in4 and
// synthetic magic_mac frames are not dropped by device-level RX tracking.
func addTTLFlows(cfg gosnappi.Config, dstMAC string) {
	rxPorts := []string{"port2", "port3", "port4"}

	newBase := func(name string) gosnappi.Flow {
		f := cfg.Flows().Add().SetName(name)
		f.Metrics().SetEnable(true)
		f.TxRx().Port().SetTxName("port1").SetRxNames(rxPorts)
		f.Size().SetFixed(ttlFrameSize)
		f.Rate().SetPps(ttlRatePPS)
		f.Duration().FixedPackets().SetPackets(ttlPktCount)
		eth := f.Packet().Add().Ethernet()
		eth.Src().SetValue(ateSrcPortMac)
		eth.Dst().SetValue(dstMAC)
		return f
	}
	addUDP := func(f gosnappi.Flow, dstPort uint32) {
		udp := f.Packet().Add().Udp()
		udp.SrcPort().Increment().SetStart(ttlUDPSrcStart).SetStep(1).SetCount(ttlUDPSrcCount)
		udp.DstPort().SetValue(dstPort)
	}
	addNativeV4 := func(name string, ttl, udpDst uint32) {
		f := newBase(name)
		ip4 := f.Packet().Add().Ipv4()
		ip4.Src().Increment().SetStart(ttlSrcIPv4Start).SetStep("0.0.0.1").SetCount(ttlSrcIPv4Count)
		ip4.Dst().SetValue(ipv4InnerDst)
		ip4.Priority().Dscp().Phb().SetValue(dscpEncapA1)
		ip4.TimeToLive().SetValue(ttl)
		addUDP(f, udpDst)
	}
	addNativeV6 := func(name string, hl, udpDst uint32) {
		f := newBase(name)
		ip6 := f.Packet().Add().Ipv6()
		ip6.Src().Increment().SetStart(ttlSrcIPv6Start).SetStep("::1").SetCount(ttlSrcIPv6Count)
		ip6.Dst().SetValue(ipv6InnerDst)
		ip6.TrafficClass().SetValue(dscpEncapA1 << 2)
		ip6.HopLimit().SetValue(hl)
		addUDP(f, udpDst)
	}
	addTransit := func(name string, innerV6 bool, outerTTL, innerTTL, udpDst uint32) {
		f := newBase(name)
		outer := f.Packet().Add().Ipv4()
		outer.Src().SetValue(ipv4OuterSrc111Addr)
		outer.Dst().SetValue(gribiIPv4EntryVRF1111)
		outer.Priority().Dscp().Phb().SetValue(dscpEncapNoMatch)
		outer.TimeToLive().SetValue(outerTTL)
		if innerV6 {
			outer.Protocol().SetValue(uint32(layers.IPProtocolIPv6))
			inner := f.Packet().Add().Ipv6()
			inner.Src().Increment().SetStart(ttlSrcIPv6Start).SetStep("::1").SetCount(ttlSrcIPv6Count)
			inner.Dst().SetValue(ipv6InnerDst)
			inner.TrafficClass().SetValue(dscpEncapNoMatch << 2)
			inner.HopLimit().SetValue(innerTTL)
		} else {
			outer.Protocol().SetValue(uint32(layers.IPProtocolIPv4))
			inner := f.Packet().Add().Ipv4()
			inner.Src().Increment().SetStart(ttlSrcIPv4Start).SetStep("0.0.0.1").SetCount(ttlSrcIPv4Count)
			inner.Dst().SetValue(ipv4InnerDst)
			inner.Priority().Dscp().Phb().SetValue(dscpEncapNoMatch)
			inner.TimeToLive().SetValue(innerTTL)
		}
		addUDP(f, udpDst)
	}

	// Native flow set (TE-16.2.8 and TE-16.2.9).
	addNativeV4(flowV4TTL50, ttlLow, udpDstV4TTL50)
	addNativeV4(flowV4TTL200, ttlHigh, udpDstV4TTL200)
	addNativeV6(flowV6HL50, ttlLow, udpDstV6HL50)
	addNativeV6(flowV6HL200, ttlHigh, udpDstV6HL200)

	// Transit flow set (TE-16.2.10).
	addTransit(flowTransit44A, false, ttlLow, ttlTransitInnerLow, udpDstTransit4A)
	addTransit(flowTransit44B, false, ttlHigh, ttlTransitInnerHigh, udpDstTransit4B)
	addTransit(flowTransit64A, true, ttlLow, ttlTransitInnerLow, udpDstTransit6A)
	addTransit(flowTransit64B, true, ttlHigh, ttlTransitInnerHigh, udpDstTransit6B)
}

type dutOutPktsStream struct {
	leaf      *samplestream.SampleStream[uint64]
	container *samplestream.SampleStream[*oc.Interface_Counters]
}

// newDUTOutPktsStream opens a 10 s gNMI SAMPLE subscription for intfName's
// physical out-pkts counter, honoring InterfaceCountersFromContainer.
func newDUTOutPktsStream(t *testing.T, dut *ondatra.DUTDevice, intfName string) *dutOutPktsStream {
	t.Helper()
	if deviations.InterfaceCountersFromContainer(dut) {
		return &dutOutPktsStream{
			container: samplestream.New(t, dut, gnmi.OC().Interface(intfName).Counters().State(), ttlSampleInterval),
		}
	}
	return &dutOutPktsStream{
		leaf: samplestream.New(t, dut, gnmi.OC().Interface(intfName).Counters().OutPkts().State(), ttlSampleInterval),
	}
}

// lookupDUTOutPktsBatch fetches physical out-pkts counters for portIDs in a
// single gnmi.OCBatch() lookup, honoring InterfaceCountersFromContainer.
func lookupDUTOutPktsBatch(t *testing.T, dut *ondatra.DUTDevice, portIDs []string) map[string]uint64 {
	t.Helper()
	out := make(map[string]uint64, len(portIDs))
	if len(portIDs) == 0 {
		return out
	}
	fromContainer := deviations.InterfaceCountersFromContainer(dut)
	batch := gnmi.OCBatch()
	intfByPID := make(map[string]string, len(portIDs))
	for _, pid := range portIDs {
		intfName := dut.Port(t, pid).Name()
		intfByPID[pid] = intfName
		if fromContainer {
			batch.AddPaths(gnmi.OC().Interface(intfName).Counters())
		} else {
			batch.AddPaths(gnmi.OC().Interface(intfName).Counters().OutPkts())
		}
	}
	root, ok := gnmi.Lookup(t, dut, batch.State()).Val()
	if !ok || root == nil {
		return out
	}
	for pid, intfName := range intfByPID {
		if intf := root.GetInterface(intfName); intf != nil && intf.Counters != nil && intf.Counters.OutPkts != nil {
			out[pid] = intf.Counters.GetOutPkts()
		}
	}
	return out
}

// sampleFreshTS picks the same-clock timestamp used to distinguish successive
// samples (preferring the DUT's sample timestamp, falling back to host receive
// time if the DUT leaves Timestamp unset).
func sampleFreshTS(sampleTS, recvTS time.Time) time.Time {
	if !sampleTS.IsZero() {
		return sampleTS
	}
	return recvTS
}

// latest returns the most recent present out-pkts sample along with both the
// DUT sample timestamp and the host receive timestamp (avoiding DUT-vs-host
// clock skew when comparing against local time.Now values).
func (s *dutOutPktsStream) latest() (uint64, time.Time, time.Time, bool) {
	if s == nil {
		return 0, time.Time{}, time.Time{}, false
	}
	if s.container != nil {
		all := s.container.All()
		for i := len(all) - 1; i >= 0; i-- {
			if c, ok := all[i].Val(); ok && c != nil && c.OutPkts != nil {
				recvTS := all[i].RecvTimestamp
				if recvTS.IsZero() {
					recvTS = all[i].Timestamp
				}
				return c.GetOutPkts(), all[i].Timestamp, recvTS, true
			}
		}
		return 0, time.Time{}, time.Time{}, false
	}
	all := s.leaf.All()
	for i := len(all) - 1; i >= 0; i-- {
		if v, ok := all[i].Val(); ok {
			recvTS := all[i].RecvTimestamp
			if recvTS.IsZero() {
				recvTS = all[i].Timestamp
			}
			return v, all[i].Timestamp, recvTS, true
		}
	}
	return 0, time.Time{}, time.Time{}, false
}

// close cancels the underlying gNMI SAMPLE subscription.
func (s *dutOutPktsStream) close() {
	if s == nil {
		return
	}
	if s.container != nil {
		s.container.Close()
	}
	if s.leaf != nil {
		s.leaf.Close()
	}
}

type ttlSuiteState struct {
	layoutBaselineVerified bool
	ateResetsFlowsOnStart  bool
	ateResetsPortsOnStart  bool
	dutCountersDirty       bool
	lastBurstStop          time.Time
	lastDUTCounter         map[string]uint64
	uncheckedMinPkts       map[string]uint64
	streams                map[string]*dutOutPktsStream
}

// runTTLFRRSubtests runs the dual-stack FRR TTL / Hop Limit suite
// (TE-16.2.8 through TE-16.2.10) after verifying pre-traffic readiness.
func runTTLFRRSubtests(ctx context.Context, t *testing.T, args *testArgs) {
	state := &ttlSuiteState{
		dutCountersDirty: true,
		lastBurstStop:    time.Now(),
		lastDUTCounter:   make(map[string]uint64, len(allTTLPortIDs)),
		uncheckedMinPkts: make(map[string]uint64, len(allTTLPortIDs)),
		streams:          make(map[string]*dutOutPktsStream, len(allTTLPortIDs)),
	}
	for _, pid := range allTTLPortIDs {
		state.streams[pid] = newDUTOutPktsStream(t, args.dut, args.dut.Port(t, pid).Name())
	}
	defer func() {
		for _, s := range state.streams {
			s.close()
		}
	}()

	// Use the explicit return value rather than t.Failed() so an earlier failure
	// in TE-16.2.1-7 on the shared parent t does not suppress TE-16.2.8-10.
	if !verifyTTLReadiness(t, args) {
		t.Fatal("TE-16.2.8-10 pre-traffic readiness failed; aborting TTL subtests")
	}

	t.Run("TE-16.2.8 - TTL and Hop Limit copy during encapsulation FRR re-encapsulation", func(t *testing.T) {
		runTE1628(ctx, t, args, state)
	})
	t.Run("TE-16.2.9 - TTL and Hop Limit copy during encapsulation FRR decapsulation fallback", func(t *testing.T) {
		runTE1629(ctx, t, args, state)
	})
	t.Run("TE-16.2.10 - TTL and Hop Limit copy during transit pre-encapsulated FRR", func(t *testing.T) {
		runTE16210(ctx, t, args, state)
	})
}

// verifyTTLReadiness validates all TE-16.2.8-10 pre-traffic checks (4 UP ports,
// DUT IPv4/IPv6 state addresses, port-1-only ATE IPv6 ND, DUT port-1 ARP/ND,
// and DEFAULT VRF IPv4/IPv6 AFT routes) and reports whether every check passed.
func verifyTTLReadiness(t *testing.T, args *testArgs) bool {
	t.Helper()
	t.Log("Verifying TE-16.2.8-10 pre-traffic readiness (ports, IPv4/IPv6 addresses, ARP/ND, routes)")
	if !verifyPortStatus(t, args, allTTLPortIDs, true) {
		t.Fatal("Not all 4 DUT ports are UP before TE-16.2.8-10")
	}
	ready := true

	// Verify assigned IPv4 and IPv6 state addresses on all 4 DUT ports concurrently.
	type addrWatch struct {
		label string
		w     *gnmi.Watcher[string]
	}
	var watches []addrWatch
	for _, pid := range allTTLPortIDs {
		pName := args.dut.Port(t, pid).Name()
		sub := gnmi.OC().Interface(pName).Subinterface(0)
		want4 := net.ParseIP(portsIPv4["dut:"+pid])
		want6 := net.ParseIP(portsIPv6["dut:"+pid])
		watches = append(watches,
			addrWatch{
				label: pid + " IPv4 " + want4.String(),
				w: gnmi.WatchAll(t, args.dut, sub.Ipv4().AddressAny().Ip().State(), ttlReadinessTimeout, func(v *ygnmi.Value[string]) bool {
					s, ok := v.Val()
					ip := net.ParseIP(s)
					return ok && ip != nil && ip.Equal(want4)
				}),
			},
			addrWatch{
				label: pid + " IPv6 " + want6.String(),
				w: gnmi.WatchAll(t, args.dut, sub.Ipv6().AddressAny().Ip().State(), ttlReadinessTimeout, func(v *ygnmi.Value[string]) bool {
					s, ok := v.Val()
					ip := net.ParseIP(s)
					return ok && ip != nil && ip.Equal(want6)
				}),
			},
		)
	}
	for _, aw := range watches {
		if _, ok := aw.w.Await(t); !ok {
			t.Errorf("DUT state address missing for %s within %v", aw.label, ttlReadinessTimeout)
			ready = false
		}
	}

	// ATE-side IPv6 ND ONLY on ATE port-1 (port-2..port-4 carry no IPv6 routing protocol).
	if len(otgPortDevices) == 0 {
		t.Error("otgPortDevices is empty; cannot verify ATE port-1 IPv6 ND")
		ready = false
	} else if eths := otgPortDevices[0].Ethernets().Items(); len(eths) == 0 {
		t.Error("otgPortDevices[0] has no Ethernet interfaces; cannot verify ATE port-1 IPv6 ND")
		ready = false
	} else {
		ethName := eths[0].Name()
		if _, ok := gnmi.WatchAll(t, args.otg, gnmi.OTG().Interface(ethName).Ipv6NeighborAny().LinkLayerAddress().State(), ttlReadinessTimeout, func(v *ygnmi.Value[string]) bool {
			mac, present := v.Val()
			return present && mac != ""
		}).Await(t); !ok {
			t.Errorf("ATE %s did not resolve an IPv6 ND neighbor within %v", ethName, ttlReadinessTimeout)
			ready = false
		}
	}

	// DUT-side port-1 IPv4 ARP and any resolved IPv6 ND neighbor (including fe80:: link-local).
	if !deviations.IPNeighborMissing(args.dut) {
		sub1 := gnmi.OC().Interface(args.dut.Port(t, "port1").Name()).Subinterface(0)
		w4 := gnmi.WatchAll(t, args.dut, sub1.Ipv4().NeighborAny().LinkLayerAddress().State(), ttlReadinessTimeout, func(v *ygnmi.Value[string]) bool {
			mac, ok := v.Val()
			return ok && mac != ""
		})
		w6 := gnmi.WatchAll(t, args.dut, sub1.Ipv6().NeighborAny().LinkLayerAddress().State(), ttlReadinessTimeout, func(v *ygnmi.Value[string]) bool {
			mac, ok := v.Val()
			return ok && mac != ""
		})
		if _, ok := w4.Await(t); !ok {
			t.Errorf("DUT port1 IPv4 ARP neighbor link-layer-address not resolved within %v", ttlReadinessTimeout)
			ready = false
		}
		if _, ok := w6.Await(t); !ok {
			t.Errorf("DUT port1 IPv6 ND neighbor link-layer-address not resolved within %v", ttlReadinessTimeout)
			ready = false
		}
	}

	// Confirm DEFAULT VRF AFT contains IPv4 and IPv6 loopback and BGP prefixes.
	if err := baseScenario.AwaitDefaultVRFIPv4Routes(t, args.dut, []string{otgIsisPort1LoopV4 + "/32", ipv4InnerDst + "/32"}); err != nil {
		t.Errorf("DEFAULT VRF IPv4 AFT readiness: %v", err)
		ready = false
	}
	if !awaitDefaultVRFIPv6Routes(t, args.dut, []string{otgIsisPort1LoopV6 + "/128", ipv6InnerPrefix}) {
		ready = false
	}
	return ready
}

// awaitDefaultVRFIPv6Routes watches the default network instance IPv6 AFT until
// each prefix in prefixes has a non-zero next-hop group or the timeout expires.
func awaitDefaultVRFIPv6Routes(t *testing.T, dut *ondatra.DUTDevice, prefixes []string) bool {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	aft := gnmi.OC().NetworkInstance(defNI).Afts()
	allOK := true
	for _, pfxStr := range prefixes {
		want, err := netip.ParsePrefix(pfxStr)
		if err != nil {
			t.Fatalf("Invalid IPv6 prefix %q: %v", pfxStr, err)
		}
		_, ok := gnmi.WatchAll(t, dut, aft.Ipv6EntryAny().State(), ttlReadinessTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			e, present := v.Val()
			if !present || e == nil || e.GetNextHopGroup() == 0 {
				return false
			}
			got, err := netip.ParsePrefix(e.GetPrefix())
			return err == nil && got == want
		}).Await(t)
		if !ok {
			t.Errorf("DEFAULT VRF (%s) IPv6 AFT route %s not installed within %v", defNI, pfxStr, ttlReadinessTimeout)
			allOK = false
		} else {
			t.Logf("Route %s installed in %s IPv6 AFT", pfxStr, defNI)
		}
	}
	return allOK
}

type gribiSnapshot struct {
	v4  map[string]map[netip.Prefix]uint64
	v6  map[string]map[netip.Prefix]uint64
	nh  map[uint64]*spb.AFTEntry
	nhg map[uint64]*spb.AFTEntry
}

// getGRIBISnapshot issues gRIBI.Get across all network instances and indexes
// IPv4, IPv6, next-hop, and next-hop-group entries without calling t.Fatalf,
// making it safe to invoke from t.Cleanup handlers.
func getGRIBISnapshot(client *fluent.GRIBIClient) (*gribiSnapshot, error) {
	resp, err := client.Get().AllNetworkInstances().WithAFT(fluent.AllAFTs).Send()
	if err != nil {
		return nil, err
	}
	snap := &gribiSnapshot{
		v4:  make(map[string]map[netip.Prefix]uint64),
		v6:  make(map[string]map[netip.Prefix]uint64),
		nh:  make(map[uint64]*spb.AFTEntry),
		nhg: make(map[uint64]*spb.AFTEntry),
	}
	for _, e := range resp.GetEntry() {
		ni := e.GetNetworkInstance()
		switch {
		case e.GetIpv4() != nil:
			if p, err := netip.ParsePrefix(e.GetIpv4().GetPrefix()); err == nil {
				if snap.v4[ni] == nil {
					snap.v4[ni] = make(map[netip.Prefix]uint64)
				}
				snap.v4[ni][p] = e.GetIpv4().GetIpv4Entry().GetNextHopGroup().GetValue()
			}
		case e.GetIpv6() != nil:
			if p, err := netip.ParsePrefix(e.GetIpv6().GetPrefix()); err == nil {
				if snap.v6[ni] == nil {
					snap.v6[ni] = make(map[netip.Prefix]uint64)
				}
				snap.v6[ni][p] = e.GetIpv6().GetIpv6Entry().GetNextHopGroup().GetValue()
			}
		case e.GetNextHop() != nil:
			snap.nh[e.GetNextHop().GetIndex()] = e
		case e.GetNextHopGroup() != nil:
			snap.nhg[e.GetNextHopGroup().GetId()] = e
		}
	}
	return snap, nil
}

// fetchGRIBISnapshot returns a gRIBI.Get snapshot, calling t.Fatalf on error.
func fetchGRIBISnapshot(t *testing.T, client *fluent.GRIBIClient) *gribiSnapshot {
	t.Helper()
	snap, err := getGRIBISnapshot(client)
	if err != nil {
		t.Fatalf("gRIBI.Get failed: %v", err)
	}
	return snap
}

// nhgPointsOnlyTo reports whether nhgID exists in snap and references solely wantNH.
func nhgPointsOnlyTo(snap *gribiSnapshot, nhgID, wantNH uint64) bool {
	e, ok := snap.nhg[nhgID]
	if !ok {
		return false
	}
	nhs := e.GetNextHopGroup().GetNextHopGroup().GetNextHop()
	return len(nhs) == 1 && nhs[0].GetIndex() == wantNH
}

// checkBackupNHG asserts that nhgID in snap references wantBackup as its backup NHG.
func checkBackupNHG(t *testing.T, snap *gribiSnapshot, nhgID, wantBackup uint64) {
	t.Helper()
	e, ok := snap.nhg[nhgID]
	if !ok {
		t.Errorf("gRIBI.Get NHG#%d missing", nhgID)
		return
	}
	if got := e.GetNextHopGroup().GetNextHopGroup().GetBackupNextHopGroup().GetValue(); got != wantBackup {
		t.Errorf("gRIBI.Get NHG#%d backup_next_hop_group got %d, want %d", nhgID, got, wantBackup)
	}
}

// isLayoutBaselineIntact reports whether snap reflects an unmodified
// LayoutBaseline programmed by this suite with no leftover override entries.
func isLayoutBaselineIntact(t *testing.T, dut *ondatra.DUTDevice, snap *gribiSnapshot, state *ttlSuiteState) bool {
	t.Helper()
	if !state.layoutBaselineVerified {
		return false
	}
	for _, tmp := range []uint64{1100, 1200, 1201} {
		if _, exists := snap.nh[tmp]; exists {
			t.Logf("LayoutBaseline check: leftover temporary NH#%d found", tmp)
			return false
		}
	}
	if !nhgPointsOnlyTo(snap, 1000, 1000) || !nhgPointsOnlyTo(snap, 1001, 1001) {
		t.Log("LayoutBaseline check: NHG#1000 or NHG#1001 does not point solely to NH#1000/NH#1001")
		return false
	}
	wantPortByNH := map[uint64]string{
		11: dut.Port(t, "port2").Name(),
		12: dut.Port(t, "port2").Name(),
		13: dut.Port(t, "port2").Name(),
		15: dut.Port(t, "port3").Name(),
		14: dut.Port(t, "port4").Name(),
		16: dut.Port(t, "port4").Name(),
	}
	for nhID, wantPort := range wantPortByNH {
		e, ok := snap.nh[nhID]
		if !ok {
			t.Logf("LayoutBaseline check: missing NH#%d", nhID)
			return false
		}
		if gotPort := e.GetNextHop().GetNextHop().GetInterfaceRef().GetInterface().GetValue(); gotPort != "" && gotPort != wantPort {
			t.Logf("LayoutBaseline check: NH#%d interface got %q, want %q", nhID, gotPort, wantPort)
			return false
		}
	}
	return true
}

// ensureLayoutBaselineForTTL reuses LayoutBaseline when verified intact via
// gRIBI.Get; otherwise it flushes all network instances and reprograms it.
func ensureLayoutBaselineForTTL(ctx context.Context, t *testing.T, args *testArgs, state *ttlSuiteState) *gribiSnapshot {
	t.Helper()
	snap := fetchGRIBISnapshot(t, args.client)
	if isLayoutBaselineIntact(t, args.dut, snap, state) {
		t.Log("Reusing intact LayoutBaseline gRIBI state verified via gRIBI.Get")
		return snap
	}
	t.Log("Flushing gRIBI and programming LayoutBaseline for TE-16.2.8-10")
	state.layoutBaselineVerified = false
	if err := baseScenario.FlushAllAndWait(t, args.dut, args.client); err != nil {
		t.Fatalf("FlushAllAndWait failed: %v", err)
	}
	configureGribiRoute(ctx, t, args.dut, args.client, baseScenario.LayoutBaseline)
	state.layoutBaselineVerified = true
	return fetchGRIBISnapshot(t, args.client)
}

// ensureTTLIPv6Entry idempotently adds 2001:db8:138:11::/64 -> NHG#101 in
// ENCAP_TE_VRF_A if it is not already present in snap.
func ensureTTLIPv6Entry(ctx context.Context, t *testing.T, args *testArgs, snap *gribiSnapshot) {
	t.Helper()
	wantPfx := netip.MustParsePrefix(ipv6InnerPrefix)
	if nhgID, ok := snap.v6[niEncapTeVrfA][wantPfx]; ok && nhgID == 101 {
		t.Logf("IPv6Entry %s (%s) -> NHG#101 already present; reusing", ipv6InnerPrefix, niEncapTeVrfA)
		return
	}
	defNI := deviations.DefaultNetworkInstance(args.dut)
	startIdx := len(args.client.Results(t))
	args.client.Modify().AddEntry(t,
		fluent.IPv6Entry().
			WithNetworkInstance(niEncapTeVrfA).
			WithPrefix(ipv6InnerPrefix).
			WithNextHopGroup(101).
			WithNextHopGroupNetworkInstance(defNI),
	)
	if err := awaitTimeout(ctx, t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Failed to ADD IPv6Entry %s: %v", ipv6InnerPrefix, err)
	}
	want := []*gribiclient.OpResult{
		fluent.OperationResult().
			WithIPv6Operation(ipv6InnerPrefix).
			WithOperationType(constants.Add).
			WithProgrammingResult(baseScenario.WantGRIBIProgrammingResult(args.dut)).
			AsResult(),
	}
	if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), startIdx, want); err != nil {
		t.Fatalf("IPv6Entry %s programming check failed: %v", ipv6InnerPrefix, err)
	}
}

// deleteTTLIPv6EntryIfPresent removes 2001:db8:138:11::/64 from ENCAP_TE_VRF_A
// if present, reporting errors via t.Errorf so t.Cleanup is never aborted.
func deleteTTLIPv6EntryIfPresent(ctx context.Context, t *testing.T, args *testArgs) {
	t.Helper()
	snap, err := getGRIBISnapshot(args.client)
	if err != nil {
		t.Errorf("Cleanup: gRIBI.Get failed before deleting IPv6Entry %s: %v", ipv6InnerPrefix, err)
		return
	}
	wantPfx := netip.MustParsePrefix(ipv6InnerPrefix)
	if _, ok := snap.v6[niEncapTeVrfA][wantPfx]; !ok {
		return
	}
	startIdx := len(args.client.Results(t))
	args.client.Modify().DeleteEntry(t,
		fluent.IPv6Entry().WithNetworkInstance(niEncapTeVrfA).WithPrefix(ipv6InnerPrefix),
	)
	if err := awaitTimeout(ctx, t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Errorf("Cleanup: failed to DELETE IPv6Entry %s: %v", ipv6InnerPrefix, err)
		return
	}
	if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), startIdx, nil); err != nil {
		t.Errorf("Cleanup: DELETE IPv6Entry %s failed: %v", ipv6InnerPrefix, err)
	}
}

// verifyTTLGRIBIAndAFT performs normative gRIBI.Get verification and guarded
// supplementary gNMI AFT state checks.
func verifyTTLGRIBIAndAFT(t *testing.T, args *testArgs, requireV6 bool) {
	t.Helper()
	snap := fetchGRIBISnapshot(t, args.client)
	checkV4 := func(ni, pfx string, wantNHG uint64) {
		got, ok := snap.v4[ni][netip.MustParsePrefix(pfx)]
		if !ok || got != wantNHG {
			t.Errorf("gRIBI.Get IPv4 %s (%s): got NHG=%d (ok=%v), want %d", pfx, ni, got, ok, wantNHG)
		}
	}
	checkV4(niEncapTeVrfA, gribiIPv4EntryEncapVRF+"/24", 101)
	checkV4(niTEVRF111, gribiIPv4EntryVRF1111+"/32", 1)
	checkV4(niTEVRF111, gribiIPv4EntryVRF1112+"/32", 3)
	checkV4(niTEVRF222, gribiIPv4EntryVRF2221+"/32", 2)
	checkV4(niTEVRF222, gribiIPv4EntryVRF2222+"/32", 4)
	if requireV6 {
		got, ok := snap.v6[niEncapTeVrfA][netip.MustParsePrefix(ipv6InnerPrefix)]
		if !ok || got != 101 {
			t.Errorf("gRIBI.Get IPv6 %s (%s): got NHG=%d (ok=%v), want 101", ipv6InnerPrefix, niEncapTeVrfA, got, ok)
		}
	}

	checkBackupNHG(t, snap, 1, 1000)
	checkBackupNHG(t, snap, 3, 1001)
	checkBackupNHG(t, snap, 2, 2000)
	checkBackupNHG(t, snap, 4, 2000)

	checkNHGWeights := func(nhgID uint64, want map[uint64]uint64) {
		e, ok := snap.nhg[nhgID]
		if !ok {
			t.Errorf("gRIBI.Get NHG#%d missing", nhgID)
			return
		}
		nhs := e.GetNextHopGroup().GetNextHopGroup().GetNextHop()
		got := make(map[uint64]uint64, len(nhs))
		for _, m := range nhs {
			got[m.GetIndex()] = m.GetNextHop().GetWeight().GetValue()
		}
		if len(got) != len(want) {
			t.Errorf("gRIBI.Get NHG#%d members got %v, want %v", nhgID, got, want)
			return
		}
		for nhID, wantW := range want {
			gotW, exists := got[nhID]
			if !exists {
				t.Errorf("gRIBI.Get NHG#%d missing member NH#%d (got %v)", nhgID, nhID, got)
				continue
			}
			// Require exact weights on multi-member weighted NHGs and on singleton
			// NHGs whenever the server populates a non-zero weight.
			if (len(want) > 1 || gotW != 0) && gotW != wantW {
				t.Errorf("gRIBI.Get NHG#%d member NH#%d weight got %d, want %d", nhgID, nhID, gotW, wantW)
			}
		}
	}
	checkNHGWeights(101, map[uint64]uint64{101: 1, 102: 3})
	checkNHGWeights(1, map[uint64]uint64{1: 1, 2: 3})
	checkNHGWeights(11, map[uint64]uint64{11: 1, 12: 3})
	checkNHGWeights(12, map[uint64]uint64{13: 2})
	checkNHGWeights(13, map[uint64]uint64{14: 1})
	checkNHGWeights(14, map[uint64]uint64{15: 1})
	checkNHGWeights(15, map[uint64]uint64{16: 1})
	checkNHGWeights(2, map[uint64]uint64{3: 1})
	checkNHGWeights(3, map[uint64]uint64{4: 1})
	checkNHGWeights(4, map[uint64]uint64{5: 1})
	checkNHGWeights(1000, map[uint64]uint64{1000: 1})
	checkNHGWeights(1001, map[uint64]uint64{1001: 1})
	checkNHGWeights(2000, map[uint64]uint64{2000: 1})

	defNI := deviations.DefaultNetworkInstance(args.dut)
	checkEncapNH := func(nhID uint64, wantDecap bool, wantSrc, wantDst, wantNextNI string) {
		e, ok := snap.nh[nhID]
		if !ok {
			t.Errorf("gRIBI.Get NH#%d missing", nhID)
			return
		}
		nh := e.GetNextHop().GetNextHop()
		if wantSrc != "" && nh.GetEncapsulateHeader() != ttlEncapIPv4Enum {
			t.Errorf("gRIBI.Get NH#%d encapsulate_header got %v, want %v", nhID, nh.GetEncapsulateHeader(), ttlEncapIPv4Enum)
		}
		if wantDecap && nh.GetDecapsulateHeader() != ttlEncapIPv4Enum {
			t.Errorf("gRIBI.Get NH#%d decapsulate_header got %v, want %v", nhID, nh.GetDecapsulateHeader(), ttlEncapIPv4Enum)
		}
		if wantNextNI != "" {
			if gotNI := nh.GetNetworkInstance().GetValue(); gotNI != wantNextNI {
				t.Errorf("gRIBI.Get NH#%d next_hop_network_instance got %q, want %q", nhID, gotNI, wantNextNI)
			}
		}
		if wantSrc != "" {
			gotSrc := strings.Split(nh.GetIpInIp().GetSrcIp().GetValue(), "/")[0]
			gotDst := strings.Split(nh.GetIpInIp().GetDstIp().GetValue(), "/")[0]
			if gotSrc != wantSrc || gotDst != wantDst {
				t.Errorf("gRIBI.Get NH#%d ip_in_ip got (%s -> %s), want (%s -> %s)", nhID, gotSrc, gotDst, wantSrc, wantDst)
			}
		}
	}
	checkEncapNH(101, false, ipv4OuterSrc111Addr, gribiIPv4EntryVRF1111, niTEVRF111)
	checkEncapNH(102, false, ipv4OuterSrc111Addr, gribiIPv4EntryVRF1112, niTEVRF111)
	checkEncapNH(1000, true, ipv4OuterSrc222Addr, gribiIPv4EntryVRF2221, niTEVRF222)
	checkEncapNH(1001, true, ipv4OuterSrc222Addr, gribiIPv4EntryVRF2222, niTEVRF222)
	checkEncapNH(2000, true, "", "", defNI)

	// Supplementary guarded gNMI AFT state check (follows reported NHG pointer).
	aft := gnmi.OC().NetworkInstance(defNI).Afts()
	if !deviations.AFTNextHopGroupBackupNHGUnsupported(args.dut) {
		if entry, ok := gnmi.Lookup(t, args.dut, gnmi.OC().NetworkInstance(niTEVRF111).Afts().Ipv4Entry(gribiIPv4EntryVRF1111+"/32").State()).Val(); ok && entry != nil {
			if nhgID := entry.GetNextHopGroup(); nhgID != 0 {
				if nhg, ok := gnmi.Lookup(t, args.dut, aft.NextHopGroup(nhgID).State()).Val(); ok && nhg != nil {
					if nhg.GetBackupNextHopGroup() == 0 {
						t.Errorf("gNMI AFT NHG#%d (for %s) backup-next-hop-group is 0", nhgID, gribiIPv4EntryVRF1111)
					}
				}
			}
		}
	}
	if entry, ok := gnmi.Lookup(t, args.dut, gnmi.OC().NetworkInstance(niEncapTeVrfA).Afts().Ipv4Entry(gribiIPv4EntryEncapVRF+"/24").State()).Val(); ok && entry != nil {
		if nhgID := entry.GetNextHopGroup(); nhgID != 0 {
			if nhg, ok := gnmi.Lookup(t, args.dut, aft.NextHopGroup(nhgID).State()).Val(); ok && nhg != nil {
				for nhID := range nhg.NextHop {
					nh, ok := gnmi.Lookup(t, args.dut, aft.NextHop(nhID).State()).Val()
					if !ok || nh == nil {
						continue
					}
					if !deviations.AFTNextHopOriginProtocolUnsupported(args.dut) && nh.OriginProtocol == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET {
						t.Errorf("gNMI AFT NH#%d origin-protocol is unset", nhID)
					}
					if !deviations.AFTNextHopEncapsulateHeaderUnsupported(args.dut) {
						if nh.GetEncapsulateHeader() != oc.Aft_EncapsulationHeaderType_IPV4 {
							t.Errorf("gNMI AFT NH#%d encapsulate-header got %v, want IPV4", nhID, nh.GetEncapsulateHeader())
						}
						if nh.GetIpInIp() != nil {
							gotSrc := nh.GetIpInIp().GetSrcIp()
							gotDst := nh.GetIpInIp().GetDstIp()
							if gotSrc != ipv4OuterSrc111Addr || (gotDst != gribiIPv4EntryVRF1111 && gotDst != gribiIPv4EntryVRF1112) {
								t.Errorf("gNMI AFT NH#%d ip-in-ip got (%q -> %q), want %s -> %s|%s",
									nhID, gotSrc, gotDst, ipv4OuterSrc111Addr, gribiIPv4EntryVRF1111, gribiIPv4EntryVRF1112)
							}
						}
					}
				}
			}
		}
	}
	// Check decapsulate-header via gNMI only when present, following the
	// reported TE_VRF_222 backup NHG pointer in case IDs are remapped internally.
	checkedDecapNH := false
	if !deviations.AFTNextHopGroupBackupNHGUnsupported(args.dut) {
		if entry, ok := gnmi.Lookup(t, args.dut, gnmi.OC().NetworkInstance(niTEVRF222).Afts().Ipv4Entry(gribiIPv4EntryVRF2221+"/32").State()).Val(); ok && entry != nil {
			if nhgID := entry.GetNextHopGroup(); nhgID != 0 {
				if nhg, ok := gnmi.Lookup(t, args.dut, aft.NextHopGroup(nhgID).State()).Val(); ok && nhg != nil {
					if bkpID := nhg.GetBackupNextHopGroup(); bkpID != 0 {
						if bkpNHG, ok := gnmi.Lookup(t, args.dut, aft.NextHopGroup(bkpID).State()).Val(); ok && bkpNHG != nil {
							for nhID := range bkpNHG.NextHop {
								if nh, ok := gnmi.Lookup(t, args.dut, aft.NextHop(nhID).State()).Val(); ok && nh != nil && nh.DecapsulateHeader != oc.Aft_EncapsulationHeaderType_UNSET {
									checkedDecapNH = true
									if nh.GetDecapsulateHeader() != oc.Aft_EncapsulationHeaderType_IPV4 {
										t.Errorf("gNMI AFT backup NH#%d decapsulate-header got %v, want IPV4", nhID, nh.GetDecapsulateHeader())
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if !checkedDecapNH {
		if nh2000, ok := gnmi.Lookup(t, args.dut, aft.NextHop(2000).State()).Val(); ok && nh2000 != nil && nh2000.DecapsulateHeader != oc.Aft_EncapsulationHeaderType_UNSET {
			if nh2000.GetDecapsulateHeader() != oc.Aft_EncapsulationHeaderType_IPV4 {
				t.Errorf("gNMI AFT NH#2000 decapsulate-header got %v, want IPV4", nh2000.GetDecapsulateHeader())
			}
		}
	}
}

// hasDSCPs reports whether got contains every DSCP value in want.
func hasDSCPs(got []uint8, want ...uint8) bool {
	if len(got) == 0 {
		return false
	}
	m := make(map[uint8]bool, len(got))
	for _, d := range got {
		m[d] = true
	}
	for _, w := range want {
		if !m[w] {
			return false
		}
	}
	return true
}

// isIPProto reports whether an OpenConfig IPv4 protocol union equals want
// (accepting both numeric 4 and PacketMatchTypes_IP_PROTOCOL_IP_IN_IP; OpenConfig
// defines no separate identity for protocol 41).
func isIPProto(u oc.NetworkInstance_PolicyForwarding_Policy_Rule_Ipv4_Protocol_Union, want uint8) bool {
	switch v := u.(type) {
	case oc.UnionUint8:
		return uint8(v) == want
	case oc.E_PacketMatchTypes_IP_PROTOCOL:
		return want == 4 && v == oc.PacketMatchTypes_IP_PROTOCOL_IP_IN_IP
	default:
		return false
	}
}

// checkVRFSelectionPolicyRules inspects a vrf_selection_policy_c Policy tree
// (from either State or Config) by match and action attributes (handling
// renumbering under pf_require_sequential_order_pbr_rules and
// pf_require_match_default_rule) and returns any mismatch descriptions.
func checkVRFSelectionPolicyRules(pol *oc.NetworkInstance_PolicyForwarding_Policy, defNI string, transitMode bool) []string {
	if pol == nil {
		return []string{"policy object is nil"}
	}
	if !transitMode {
		var foundV4, foundV6 bool
		for _, r := range pol.Rule {
			if r.GetAction().GetNetworkInstance() != niEncapTeVrfA {
				continue
			}
			if v4 := r.GetIpv4(); v4 != nil && v4.Protocol == nil && v4.GetSourceAddress() == "" && hasDSCPs(v4.GetDscpSet(), 10, 18) {
				foundV4 = true
			}
			if v6 := r.GetIpv6(); v6 != nil && v6.Protocol == nil && v6.GetSourceAddress() == "" && hasDSCPs(v6.GetDscpSet(), 10, 18) {
				foundV6 = true
			}
		}
		if !foundV4 || !foundV6 {
			return []string{fmt.Sprintf("%s missing native encap rule (dscp [10,18] -> %s): v4=%v v6=%v", ttlVRFPolicyName, niEncapTeVrfA, foundV4, foundV6)}
		}
		return nil
	}
	var errs []string
	var foundP4, foundP41 bool
	wantSrc := ipv4OuterSrc111Addr + "/32"
	for _, r := range pol.Rule {
		act := r.GetAction()
		if act.GetDecapNetworkInstance() != niDecapTeVrf || act.GetDecapFallbackNetworkInstance() != niTEVRF111 {
			continue
		}
		postNI := act.GetPostDecapNetworkInstance()
		v4 := r.GetIpv4()
		if v4 == nil || len(v4.GetDscpSet()) != 0 || v4.GetSourceAddress() != wantSrc {
			continue
		}
		if isIPProto(v4.Protocol, 4) {
			foundP4 = true
			if postNI != defNI {
				errs = append(errs, fmt.Sprintf("%s proto=4 rule seq=%d post-decap-network-instance got %q, want %q", ttlVRFPolicyName, r.GetSequenceId(), postNI, defNI))
			}
		}
		if isIPProto(v4.Protocol, 41) {
			foundP41 = true
			if postNI != defNI {
				errs = append(errs, fmt.Sprintf("%s proto=41 rule seq=%d post-decap-network-instance got %q, want %q", ttlVRFPolicyName, r.GetSequenceId(), postNI, defNI))
			}
		}
	}
	if !foundP4 || !foundP41 {
		errs = append(errs, fmt.Sprintf("%s missing transit decap-fallback rule (src=%s, no dscp): proto4=%v proto41=%v", ttlVRFPolicyName, wantSrc, foundP4, foundP41))
	}
	return errs
}

// verifyVRFSelectionPolicyRules checks vrf_selection_policy_c rules via gNMI
// State first. If State is absent or incomplete (for example, omitted proto=41
// rules or blank post-decap-network-instance), it logs the gap and falls back
// to LookupConfig plus subsequent data-plane forwarding verification.
func verifyVRFSelectionPolicyRules(t *testing.T, dut *ondatra.DUTDevice, transitMode bool) {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	polPath := gnmi.OC().NetworkInstance(defNI).PolicyForwarding().Policy(ttlVRFPolicyName)
	if statePol, ok := gnmi.Lookup(t, dut, polPath.State()).Val(); ok && statePol != nil {
		errs := checkVRFSelectionPolicyRules(statePol, defNI, transitMode)
		if len(errs) == 0 {
			return
		}
		t.Logf("%s state telemetry incomplete (%s); falling back to config check and data-plane verification", ttlVRFPolicyName, strings.Join(errs, "; "))
	} else {
		t.Logf("%s state telemetry not found in %s; falling back to config check and data-plane verification", ttlVRFPolicyName, defNI)
	}
	cfgPol, ok := gnmi.LookupConfig(t, dut, polPath.Config()).Val()
	if !ok || cfgPol == nil {
		t.Errorf("gNMI.Get %s config not found in %s", ttlVRFPolicyName, defNI)
		return
	}
	if errs := checkVRFSelectionPolicyRules(cfgPol, defNI, transitMode); len(errs) > 0 {
		for _, e := range errs {
			t.Errorf("%s (config)", e)
		}
		return
	}
	t.Logf("%s config verified (transitMode=%v); enforcement will be verified via data-plane forwarding", ttlVRFPolicyName, transitMode)
}

type nhgOverride struct {
	nhgID    uint64
	tmpNHID  uint64
	origNHID uint64
}

// applyDirectBackupOverride batches ADD of temporary decap-only NHs and REPLACE
// of NHG#1000/NHG#1001 (weight: 1) while primary links are UP, verifies via
// gRIBI.Get, and registers a t.Cleanup closure BEFORE Modify() that restores
// ports UP first, replaces overridden NHGs back, and deletes temporary NHs if
// present (avoiding both LIFO hazards and leaks on partial Modify failure).
func applyDirectBackupOverride(ctx context.Context, t *testing.T, args *testArgs, overrides []nhgOverride, downPorts *[]string) {
	t.Helper()
	if !verifyPortStatus(t, args, allTTLPortIDs, true) {
		t.Fatal("All 4 DUT ports must be UP before overriding backup NHGs")
	}
	defNI := deviations.DefaultNetworkInstance(args.dut)
	nhEntries := make([]fluent.GRIBIEntry, 0, len(overrides))
	nhgEntries := make([]fluent.GRIBIEntry, 0, len(overrides))
	for _, ov := range overrides {
		nhEntries = append(nhEntries, fluent.NextHopEntry().
			WithNetworkInstance(defNI).
			WithIndex(ov.tmpNHID).
			WithDecapsulateHeader(fluent.IPinIP).
			WithNextHopNetworkInstance(defNI))
		nhgEntries = append(nhgEntries, fluent.NextHopGroupEntry().
			WithNetworkInstance(defNI).
			WithID(ov.nhgID).
			AddNextHop(ov.tmpNHID, 1))
	}

	cleaned := false
	t.Cleanup(func() {
		if cleaned {
			return
		}
		cleaned = true
		if downPorts != nil && len(*downPorts) > 0 {
			toRestore := append([]string(nil), (*downPorts)...)
			*downPorts = nil
			t.Logf("Override cleanup: restoring ports %v UP before gRIBI REPLACE", toRestore)
			portState(t, args, toRestore, true)
			verifyPortStatus(t, args, toRestore, true)
		}
		preSnap, snapErr := getGRIBISnapshot(args.client)
		if snapErr != nil {
			t.Errorf("Override cleanup: gRIBI.Get failed before REPLACE: %v", snapErr)
		}
		var restoreNHGs []fluent.GRIBIEntry
		for _, ov := range overrides {
			if snapErr == nil && nhgPointsOnlyTo(preSnap, ov.nhgID, ov.origNHID) {
				continue
			}
			restoreNHGs = append(restoreNHGs, fluent.NextHopGroupEntry().
				WithNetworkInstance(defNI).
				WithID(ov.nhgID).
				AddNextHop(ov.origNHID, 1))
		}
		if len(restoreNHGs) > 0 {
			sIdx := len(args.client.Results(t))
			args.client.Modify().ReplaceEntry(t, restoreNHGs...)
			// Decouple cleanup from test ctx; awaitTimeout bounds each call with GRIBIAwaitTimeout.
			if err := awaitTimeout(context.Background(), t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
				t.Errorf("Override cleanup: REPLACE NHGs back failed: %v", err)
			} else if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), sIdx, nil); err != nil {
				t.Errorf("Override cleanup: REPLACE NHGs back error: %v", err)
			}
		}

		curSnap, err := getGRIBISnapshot(args.client)
		if err != nil {
			t.Errorf("Override cleanup: gRIBI.Get failed before deleting temp NHs: %v", err)
			return
		}
		var delNHs []fluent.GRIBIEntry
		for _, ov := range overrides {
			if _, exists := curSnap.nh[ov.tmpNHID]; exists {
				delNHs = append(delNHs, fluent.NextHopEntry().WithNetworkInstance(defNI).WithIndex(ov.tmpNHID))
			}
		}
		if len(delNHs) > 0 {
			sIdx := len(args.client.Results(t))
			args.client.Modify().DeleteEntry(t, delNHs...)
			if err := awaitTimeout(context.Background(), t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
				t.Errorf("Override cleanup: DELETE temp NHs failed: %v", err)
			} else if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), sIdx, nil); err != nil {
				t.Errorf("Override cleanup: DELETE temp NHs error: %v", err)
			}
		}
	})

	startIdx := len(args.client.Results(t))
	args.client.Modify().AddEntry(t, nhEntries...).ReplaceEntry(t, nhgEntries...)
	if err := awaitTimeout(ctx, t, args.client, baseScenario.GRIBIAwaitTimeout); err != nil {
		t.Fatalf("Direct backup override Modify failed: %v", err)
	}
	if err := baseScenario.CheckNewGRIBIResults(args.client.Results(t), startIdx, nil); err != nil {
		t.Fatalf("Direct backup override result error: %v", err)
	}

	snap := fetchGRIBISnapshot(t, args.client)
	var mismatches []string
	for _, ov := range overrides {
		if !nhgPointsOnlyTo(snap, ov.nhgID, ov.tmpNHID) {
			mismatches = append(mismatches, fmt.Sprintf("NHG#%d does not point solely to NH#%d", ov.nhgID, ov.tmpNHID))
		}
	}
	if len(mismatches) > 0 {
		t.Fatalf("gRIBI.Get after override: %s", strings.Join(mismatches, "; "))
	}
}

type ttlPortPlan struct {
	expectations []baseScenario.TTLFlowExpectation
	zeroLeak     bool
	requireUnion bool // If true, require >= 1 pkt/flow across the port instead of every individual bucket.
	checkBuckets []baseScenario.TTLBucket
}

type ttlBurstSpec struct {
	label        string
	flows        []string
	capturePorts []string
	wantWeights  []float64 // [port1, port2, port3, port4]
	portPlans    map[string]ttlPortPlan
}

type flowPair struct {
	tx uint64
	rx uint64
}

type multiFlowTxTarget struct {
	before        map[string]flowPair
	minPkts       uint64
	resetKnown    bool
	sawStart      bool
	observedReset map[string]bool
}

// readMultiFlowCounters reads TX/RX counters for each flow in flowNames and a
// single snapshot of per-port InFrames (reusing ReadTrafficCounters' bounded
// retry and out-pkts presence check). Returns an error instead of synthesizing
// zero so transient lookup misses cannot trigger false counter-reset detection.
func readMultiFlowCounters(t *testing.T, args *testArgs, flowNames []string, allowMissingUnstarted bool) (map[string]flowPair, []uint64, error) {
	t.Helper()
	fcMap := make(map[string]flowPair, len(flowNames))
	var ports []uint64
	for i, fn := range flowNames {
		var wantPorts []string
		if i == 0 {
			wantPorts = atePortNamelist
		}
		allowMissing := allowMissingUnstarted && !args.flowStarted[fn]
		c, err := baseScenario.ReadTrafficCounters(t, args.otg, fn, wantPorts, allowMissing, 3)
		if err != nil {
			return nil, nil, fmt.Errorf("flow %s: %w", fn, err)
		}
		fcMap[fn] = flowPair{tx: c.Tx, rx: c.Rx}
		if i == 0 {
			ports = c.PortInFrames
		}
	}
	if ports == nil {
		ports = make([]uint64, len(atePortNamelist))
	}
	return fcMap, ports, nil
}

// waitForMultiFlowSettled polls OTG flow and port counters at 1 s intervals
// until all flows stop changing and port InFrames/port1 OutFrames stay within
// MaxControlPlaneFramesPerPoll for two consecutive polls. Each flow and port is
// queried individually to avoid multi-path OTGBatch timeouts on some ATEs.
// When txTarget is non-nil (Transmit==true was not observed), it also requires
// each flow to reach txTarget.minPkts transmitted packets for the burst.
func waitForMultiFlowSettled(t *testing.T, otgDev *otg.OTG, flowNames []string, timeout, minElapsed time.Duration, startTime time.Time, txTarget *multiFlowTxTarget) {
	t.Helper()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	var (
		prevFlow     map[string]flowPair
		prevPorts    []uint64
		prevPort1Out uint64
		havePort1Out bool
		stable       int
		lastFlow     map[string]flowPair
		lastPorts    []uint64
		lastReason   = "no complete counter read"
	)
	for time.Now().Before(deadline) {
		<-ticker.C
		curFlow := make(map[string]flowPair, len(flowNames))
		allOK := true
		for _, fn := range flowNames {
			fc, ok := gnmi.Lookup(t, otgDev, gnmi.OTG().Flow(fn).Counters().State()).Val()
			if !ok || fc == nil || fc.OutPkts == nil {
				allOK = false
				lastReason = fmt.Sprintf("flow %s out-pkts unavailable", fn)
				continue
			}
			curFlow[fn] = flowPair{tx: fc.GetOutPkts(), rx: fc.GetInPkts()}
		}
		curPorts := make([]uint64, len(atePortNamelist))
		for i, p := range atePortNamelist {
			in, ok := gnmi.Lookup(t, otgDev, gnmi.OTG().Port(p).Counters().InFrames().State()).Val()
			if !ok {
				allOK = false
				lastReason = fmt.Sprintf("port %s InFrames unavailable", p)
				continue
			}
			curPorts[i] = in
		}
		curPort1Out, okP1Out := gnmi.Lookup(t, otgDev, gnmi.OTG().Port(atePortNamelist[0]).Counters().OutFrames().State()).Val()
		if !allOK {
			stable = 0
			prevFlow = nil
			havePort1Out = false
			continue
		}
		lastFlow = curFlow
		lastPorts = curPorts
		if txTarget != nil {
			for _, fn := range flowNames {
				if txTarget.before[fn].tx > 0 && curFlow[fn].tx < txTarget.before[fn].tx {
					txTarget.observedReset[fn] = true
				}
			}
		}
		if prevFlow != nil {
			settled := true
			reason := ""
			for _, fn := range flowNames {
				if curFlow[fn] != prevFlow[fn] {
					settled = false
					reason = fmt.Sprintf("flow %s still moving (%+v -> %+v)", fn, prevFlow[fn], curFlow[fn])
					break
				}
			}
			if settled {
				for i := range curPorts {
					if curPorts[i] < prevPorts[i] {
						settled = false
						reason = fmt.Sprintf("port %s InFrames reset (%d -> %d)", atePortNamelist[i], prevPorts[i], curPorts[i])
						break
					}
					if d := curPorts[i] - prevPorts[i]; d > baseScenario.MaxControlPlaneFramesPerPoll {
						settled = false
						reason = fmt.Sprintf("port %s InFrames grew by %d", atePortNamelist[i], d)
						break
					}
				}
			}
			if settled && okP1Out && havePort1Out {
				if curPort1Out < prevPort1Out || curPort1Out-prevPort1Out > baseScenario.MaxControlPlaneFramesPerPoll {
					settled = false
					reason = fmt.Sprintf("port1 OutFrames still moving (%d -> %d)", prevPort1Out, curPort1Out)
				}
			}
			if settled && txTarget != nil {
				for _, fn := range flowNames {
					cur := curFlow[fn].tx
					bef := txTarget.before[fn].tx
					txDone := false
					switch {
					case txTarget.observedReset[fn] || bef == 0:
						txDone = cur >= txTarget.minPkts
					case cur >= bef+txTarget.minPkts:
						txDone = true
					case txTarget.resetKnown && txTarget.sawStart && cur >= txTarget.minPkts && cur == bef:
						txDone = true
					}
					if !txDone {
						settled = false
						reason = fmt.Sprintf("flow %s tx=%d has not reached burst target %d (before=%d)", fn, cur, txTarget.minPkts, bef)
						break
					}
				}
			}
			if settled && minElapsed > 0 && time.Since(startTime) < minElapsed {
				settled = false
				reason = fmt.Sprintf("elapsed %v < minElapsed %v", time.Since(startTime).Truncate(time.Millisecond), minElapsed)
			}
			if settled {
				stable++
				if stable >= 2 {
					return
				}
			} else {
				stable = 0
				if reason != "" {
					lastReason = reason
				}
			}
		}
		prevFlow = curFlow
		prevPorts = curPorts
		if okP1Out {
			prevPort1Out = curPort1Out
			havePort1Out = true
		}
	}
	t.Errorf("Flows %v / port counters did not settle within %v: %s (lastFlows=%v lastPorts=%v)", flowNames, timeout, lastReason, lastFlow, lastPorts)
}

// runTTLBurstAndVerify executes sequential per-port capture bursts for one
// TTL sub-case, validating PCAP headers/TTLs/buckets, OTG loss and port ratios,
// and DUT physical out-pkts deltas on the first burst of the sub-case.
func runTTLBurstAndVerify(t *testing.T, args *testArgs, state *ttlSuiteState, spec ttlBurstSpec) {
	t.Helper()
	t.Logf("=== %s: flows=%v capturePorts=%v wantWeights=%v ===", spec.label, spec.flows, spec.capturePorts, spec.wantWeights)

	for idx, capturePort := range spec.capturePorts {
		// Snapshot DUT physical out-pkts on the first burst of this sub-case only.
		// If a prior sequential burst skipped verifyDUTOutPktsDelta (or just
		// preceded the TTL suite), let DUT out-pkts flush and settle before
		// starting capture or snapshotting cBefore so trailing counts do not
		// leak into this burst's delta.
		checkDUT := idx == 0
		if checkDUT && state.dutCountersDirty {
			waitForDUTOutPktsSettled(t, args.dut, state, spec.label, spec.wantWeights)
		}

		cs := gosnappi.NewControlState()
		cs.Port().Capture().SetPortNames([]string{capturePort}).SetState(gosnappi.StatePortCaptureState.START)
		args.otg.SetControlState(t, cs)
		capStopped := false
		stopCap := func() {
			if capStopped {
				return
			}
			capStopped = true
			otgutils.StopCapture(t, args.otg, cs)
		}
		t.Cleanup(stopCap)

		cBefore := make(map[string]uint64, len(allTTLPortIDs))
		haveBefore := make(map[string]bool, len(allTTLPortIDs))
		tBefore := time.Now()
		if checkDUT {
			now := tBefore
			var missingPIDs []string
			for _, pid := range allTTLPortIDs {
				if v, _, recvTS, ok := state.streams[pid].latest(); ok {
					cBefore[pid] = v
					haveBefore[pid] = true
					if !recvTS.IsZero() && recvTS.Before(tBefore) && now.Sub(recvTS) <= 2*ttlSampleInterval {
						tBefore = recvTS
					}
				} else {
					missingPIDs = append(missingPIDs, pid)
				}
			}
			for pid, v := range lookupDUTOutPktsBatch(t, args.dut, missingPIDs) {
				cBefore[pid] = v
				haveBefore[pid] = true
			}
		}

		beforeFlows, beforePorts, err := readMultiFlowCounters(t, args, spec.flows, true)
		if err != nil {
			stopCap()
			t.Errorf("%s (%s): failed reading pre-burst counters: %v", spec.label, capturePort, err)
			continue
		}
		beforePort1Out, haveBeforePort1Out := gnmi.Lookup(t, args.otg, gnmi.OTG().Port(atePortNamelist[0]).Counters().OutFrames().State()).Val()

		// Register Transmit == true watches before START so a fast 1.5s burst
		// cannot finish before the 4th flow is watched. Populated before counter
		// watchers so counter-based start detection can safely cancel them.
		startWatches := make([]*gnmi.Watcher[bool], 0, len(spec.flows))
		for _, fn := range spec.flows {
			startWatches = append(startWatches, gnmi.Watch(t, args.otg, gnmi.OTG().Flow(fn).Transmit().State(), ttlFlowStartTimeout, func(v *ygnmi.Value[bool]) bool {
				tx, ok := v.Val()
				return ok && tx
			}))
		}
		var minMu sync.Mutex
		startWatchesCanceled := false
		sawStartByCounter := false
		cancelStartWatches := func(fromCounter bool) {
			minMu.Lock()
			if fromCounter {
				sawStartByCounter = true
			}
			if startWatchesCanceled {
				minMu.Unlock()
				return
			}
			startWatchesCanceled = true
			minMu.Unlock()
			for _, w := range startWatches {
				w.Cancel()
			}
		}
		t.Cleanup(func() { cancelStartWatches(false) })

		// Watch minimum OutPkts, port InFrames, and port1 OutFrames across
		// [START, STOP] so counter resets are caught even if a 1.5s burst finishes
		// before midFlows is sampled, and so ATEs that omit Transmit==true on
		// re-triggered FixedPackets bursts do not stall for ttlFlowStartTimeout.
		outWatchTimeout := ttlFlowStartTimeout + ttlFlowStopTimeout
		minTx := make(map[string]uint64, len(spec.flows))
		minPorts := append([]uint64(nil), beforePorts...)
		var minWatches []*gnmi.Watcher[uint64]
		for _, fn := range spec.flows {
			beforeTx := beforeFlows[fn].tx
			minTx[fn] = beforeTx
			if beforeTx == 0 {
				continue
			}
			flowName := fn
			minWatches = append(minWatches, gnmi.Watch(t, args.otg, gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), outWatchTimeout, func(v *ygnmi.Value[uint64]) bool {
				cur, ok := v.Val()
				if !ok {
					return false
				}
				minMu.Lock()
				if cur < minTx[flowName] {
					minTx[flowName] = cur
				}
				minMu.Unlock()
				return cur < beforeTx
			}))
		}
		for i, p := range atePortNamelist {
			beforeIn := beforePorts[i]
			if beforeIn == 0 {
				continue
			}
			portIdx := i
			minWatches = append(minWatches, gnmi.Watch(t, args.otg, gnmi.OTG().Port(p).Counters().InFrames().State(), outWatchTimeout, func(v *ygnmi.Value[uint64]) bool {
				cur, ok := v.Val()
				if !ok {
					return false
				}
				minMu.Lock()
				if cur < minPorts[portIdx] {
					minPorts[portIdx] = cur
				}
				minMu.Unlock()
				return cur < beforeIn
			}))
		}
		if haveBeforePort1Out {
			minWatches = append(minWatches, gnmi.Watch(t, args.otg, gnmi.OTG().Port(atePortNamelist[0]).Counters().OutFrames().State(), ttlFlowStartTimeout, func(v *ygnmi.Value[uint64]) bool {
				cur, ok := v.Val()
				if !ok {
					return false
				}
				if (beforePort1Out > 0 && cur < beforePort1Out) || cur >= beforePort1Out+100 {
					cancelStartWatches(true)
					return true
				}
				return false
			}))
		}
		minWatchesCanceled := false
		cancelMinWatches := func() {
			if minWatchesCanceled {
				return
			}
			minWatchesCanceled = true
			for _, w := range minWatches {
				w.Cancel()
			}
		}
		t.Cleanup(cancelMinWatches)

		tStart := time.Now()
		startState := gosnappi.NewControlState()
		startState.Traffic().FlowTransmit().SetFlowNames(spec.flows).SetState(gosnappi.StateTrafficFlowTransmitState.START)
		args.otg.SetControlState(t, startState)
		txStopped := false
		stopTx := func() {
			if txStopped {
				return
			}
			txStopped = true
			// Issue FlowTransmit STOP after FixedPackets completes to re-arm the
			// flows on some ATEs without calling PushConfig.
			args.otg.StopTraffic(t)
		}
		t.Cleanup(stopTx)
		for _, fn := range spec.flows {
			args.flowStarted[fn] = true
		}

		// Await the start watches concurrently (or early cancel once port1
		// OutFrames confirms burst start), capture mid snapshot, then ensure the
		// burst has finished before calling StopTraffic.
		allSawTransmitTrue := len(startWatches) > 0
		anySawTransmitTrue := false
		for i, w := range startWatches {
			if _, ok := w.Await(t); ok {
				anySawTransmitTrue = true
			} else {
				allSawTransmitTrue = false
				minMu.Lock()
				byCounter := sawStartByCounter
				minMu.Unlock()
				if !byCounter {
					t.Logf("%s (%s): flow %s did not report Transmit==true within %v", spec.label, capturePort, spec.flows[i], ttlFlowStartTimeout)
				}
			}
		}
		midFlows, midPorts, midErr := readMultiFlowCounters(t, args, spec.flows, false)
		if midErr != nil {
			t.Logf("%s (%s): mid-burst counter read failed (%v); reusing pre-burst snapshot so missing values do not trigger false reset detection", spec.label, capturePort, midErr)
			midFlows = make(map[string]flowPair, len(beforeFlows))
			for k, v := range beforeFlows {
				midFlows[k] = v
			}
			midPorts = append([]uint64(nil), beforePorts...)
		}
		stopWatches := make([]*gnmi.Watcher[bool], 0, len(spec.flows))
		for _, fn := range spec.flows {
			stopWatches = append(stopWatches, gnmi.Watch(t, args.otg, gnmi.OTG().Flow(fn).Transmit().State(), ttlFlowStopTimeout, func(v *ygnmi.Value[bool]) bool {
				tx, ok := v.Val()
				return ok && !tx
			}))
		}
		for i, w := range stopWatches {
			if _, ok := w.Await(t); !ok {
				t.Errorf("%s (%s): flow %s did not finish transmitting within %v", spec.label, capturePort, spec.flows[i], ttlFlowStopTimeout)
			}
		}
		if !allSawTransmitTrue {
			// When Transmit==true was omitted/canceled early on a re-triggered
			// FixedPackets burst, Transmit==false returns immediately; wait for
			// per-burst OutPkts >= ttlPktCount and settled counters before STOP.
			obsReset := make(map[string]bool, len(spec.flows))
			anyMinReset := false
			minMu.Lock()
			for _, fn := range spec.flows {
				if beforeFlows[fn].tx > 0 && (minTx[fn] < beforeFlows[fn].tx || midFlows[fn].tx < beforeFlows[fn].tx) {
					obsReset[fn] = true
					anyMinReset = true
				}
			}
			for i := range beforePorts {
				if beforePorts[i] > 0 && (minPorts[i] < beforePorts[i] || midPorts[i] < beforePorts[i]) {
					anyMinReset = true
				}
			}
			byCounter := sawStartByCounter
			minMu.Unlock()
			txTarget := &multiFlowTxTarget{
				before:        beforeFlows,
				minPkts:       ttlPktCount,
				resetKnown:    state.ateResetsFlowsOnStart || anyMinReset,
				sawStart:      anySawTransmitTrue || byCounter || anyMinReset,
				observedReset: obsReset,
			}
			waitForMultiFlowSettled(t, args.otg, spec.flows, metricsSettleTimeout, 3*time.Second, tStart, txTarget)
		}
		tStop := time.Now()
		stopTx()
		cancelMinWatches()
		minMu.Lock()
		for _, fn := range spec.flows {
			if beforeFlows[fn].tx > 0 && minTx[fn] < midFlows[fn].tx {
				p := midFlows[fn]
				p.tx = minTx[fn]
				midFlows[fn] = p
			}
		}
		for i := range midPorts {
			if beforePorts[i] > 0 && minPorts[i] < midPorts[i] {
				midPorts[i] = minPorts[i]
			}
		}
		startedByCounter := sawStartByCounter
		minMu.Unlock()
		if allSawTransmitTrue {
			waitForMultiFlowSettled(t, args.otg, spec.flows, metricsSettleTimeout, 0, tStart, nil)
		}
		stopCap()

		pcapBytes := args.otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(capturePort))
		t.Logf("%s (%s): fetched PCAP %d bytes (%.2f MiB)", spec.label, capturePort, len(pcapBytes), float64(len(pcapBytes))/(1024*1024))
		if len(pcapBytes) >= 4*1024*1024 {
			t.Errorf("%s (%s): PCAP reached %d bytes (>= 4 MiB gRPC cap); may be truncated", spec.label, capturePort, len(pcapBytes))
		}

		plan, ok := spec.portPlans[capturePort]
		if !ok {
			t.Fatalf("%s: missing portPlan for %s", spec.label, capturePort)
		}
		ignoreMAC := ""
		if capturePort == atePortNamelist[0] {
			ignoreMAC = ateSrcPortMac
		}
		pcapRes := baseScenario.ValidateTTLPortCapture(t, baseScenario.TTLPortCaptureSpec{
			PortName:     capturePort,
			PCAPBytes:    pcapBytes,
			IgnoreSrcMAC: ignoreMAC,
			Expectations: plan.expectations,
		})
		t.Logf("%s (%s): PCAP matched=%d skipped=%d byFlow=%v byBucket=%v",
			spec.label, capturePort, pcapRes.TotalMatched, pcapRes.TotalSkipped, pcapRes.MatchedByFlow, pcapRes.MatchedByBucket)

		if plan.zeroLeak {
			if pcapRes.TotalMatched != 0 {
				t.Errorf("%s (%s): leaked %d matched test packets (byFlow=%v), want 0", spec.label, capturePort, pcapRes.TotalMatched, pcapRes.MatchedByFlow)
			}
		} else {
			for _, exp := range plan.expectations {
				if plan.requireUnion || len(exp.AllowedBuckets) == 0 {
					if pcapRes.MatchedByFlow[exp.Name] < 1 {
						t.Errorf("%s (%s): flow %s matched 0 packets, want >= 1", spec.label, capturePort, exp.Name)
					}
				} else {
					for _, b := range exp.AllowedBuckets {
						if b.WantWeight >= minPerFlowBucketWeight && pcapRes.MatchedByFlowBucket[exp.Name][b.Name] < 1 {
							t.Errorf("%s (%s): flow %s bucket %s matched 0 packets, want >= 1", spec.label, capturePort, exp.Name, b.Name)
						}
					}
					if pcapRes.MatchedByFlow[exp.Name] < 1 {
						t.Errorf("%s (%s): flow %s matched 0 packets across buckets, want >= 1", spec.label, capturePort, exp.Name)
					}
				}
			}
			if len(plan.checkBuckets) > 0 {
				baseScenario.ValidateTTLBucketShares(t, capturePort, plan.checkBuckets, pcapRes, ttlShareTol)
			}
		}

		afterFlows, afterPorts, err := readMultiFlowCounters(t, args, spec.flows, false)
		if err != nil {
			t.Errorf("%s (%s): failed reading post-burst counters: %v", spec.label, capturePort, err)
			state.dutCountersDirty = true
			state.lastBurstStop = tStop
			continue
		}
		if len(spec.flows) > 0 {
			f0 := spec.flows[0]
			t.Logf("%s (%s): flow %s counters before=(tx=%d,rx=%d) mid=(tx=%d,rx=%d) after=(tx=%d,rx=%d) portsBefore=%v portsMid=%v portsAfter=%v",
				spec.label, capturePort, f0,
				beforeFlows[f0].tx, beforeFlows[f0].rx,
				midFlows[f0].tx, midFlows[f0].rx,
				afterFlows[f0].tx, afterFlows[f0].rx,
				beforePorts, midPorts, afterPorts)
		}
		var anyFlowReset, anyPortReset, anyFlowBefore bool
		allFlowsAtMostBefore := true
		for _, fn := range spec.flows {
			if beforeFlows[fn].tx > 0 {
				anyFlowBefore = true
				if midFlows[fn].tx < beforeFlows[fn].tx || afterFlows[fn].tx < beforeFlows[fn].tx {
					anyFlowReset = true
				}
				if afterFlows[fn].tx > beforeFlows[fn].tx {
					allFlowsAtMostBefore = false
				}
			}
		}
		for i := range afterPorts {
			if i < len(beforePorts) && beforePorts[i] > 0 {
				if (i < len(midPorts) && midPorts[i] < beforePorts[i]) || afterPorts[i] < beforePorts[i] {
					anyPortReset = true
				}
			}
		}
		if anyPortReset {
			state.ateResetsPortsOnStart = true
		}
		if anyFlowReset || (anyPortReset && anyFlowBefore && allFlowsAtMostBefore) {
			state.ateResetsFlowsOnStart = true
		}
		sawBurstStart := anySawTransmitTrue || startedByCounter || anyFlowReset || anyPortReset
		flowReset := anyFlowBefore && allFlowsAtMostBefore && (anyFlowReset || anyPortReset || (state.ateResetsFlowsOnStart && sawBurstStart))

		portReset := anyPortReset || (state.ateResetsPortsOnStart && sawBurstStart)
		var totalTx, totalRx uint64
		var portDeltas []uint64
		for i, fn := range spec.flows {
			b := baseScenario.BurstCounters(
				baseScenario.TrafficCounters{Tx: beforeFlows[fn].tx, Rx: beforeFlows[fn].rx, PortInFrames: beforePorts},
				baseScenario.TrafficCounters{Tx: midFlows[fn].tx, Rx: midFlows[fn].rx, PortInFrames: midPorts},
				baseScenario.TrafficCounters{Tx: afterFlows[fn].tx, Rx: afterFlows[fn].rx, PortInFrames: afterPorts},
			)
			if flowReset {
				totalTx += afterFlows[fn].tx
				totalRx += afterFlows[fn].rx
			} else {
				totalTx += b.Tx
				totalRx += b.Rx
			}
			if i == 0 {
				if portReset {
					portDeltas = append([]uint64(nil), afterPorts...)
				} else {
					portDeltas = b.PortInFrames
				}
			}
		}
		t.Logf("%s (%s): totalTx=%d totalRx=%d portInFrames=%v pcapMatched=%d (flowReset=%v portReset=%v)",
			spec.label, capturePort, totalTx, totalRx, portDeltas, pcapRes.TotalMatched, flowReset, portReset)

		wantTotalTx := uint64(len(spec.flows) * ttlPktCount)
		if totalTx == 0 {
			t.Errorf("%s (%s): totalTx=0", spec.label, capturePort)
		} else {
			if totalTx < wantTotalTx {
				t.Errorf("%s (%s): short burst totalTx=%d, want %d", spec.label, capturePort, totalTx, wantTotalTx)
			}
			if spec.wantWeights[0] > 0 {
				if capturePort == atePortNamelist[0] && pcapRes.TotalMismatches == 0 {
					lossPct, err := baseScenario.ValidateFallbackLoss(totalTx, totalRx, pcapRes.TotalMatched, ttlMaxLossPct, ttlMaxLossPct)
					t.Logf("%s (%s): fallback lossPct=%.2f%%", spec.label, capturePort, lossPct)
					if err != nil {
						t.Errorf("%s (%s): %v", spec.label, capturePort, err)
					}
				} else if capturePort != atePortNamelist[0] {
					if totalRx > totalTx {
						t.Errorf("%s (%s): totalRx=%d > totalTx=%d", spec.label, capturePort, totalRx, totalTx)
					}
					if err := baseScenario.ValidateMinInFrames(totalTx, portDeltas, ttlMaxLossPct); err != nil {
						t.Errorf("%s (%s): %v", spec.label, capturePort, err)
					}
				}
			} else {
				if totalRx > totalTx {
					t.Errorf("%s (%s): totalRx=%d > totalTx=%d", spec.label, capturePort, totalRx, totalTx)
				} else {
					lossPct := float64(totalTx-totalRx) * 100.0 / float64(totalTx)
					t.Logf("%s (%s): lossPct=%.2f%%", spec.label, capturePort, lossPct)
					if lossPct > ttlMaxLossPct+0.01 {
						t.Errorf("%s (%s): lossPct=%.2f%%, want <= %.2f%%", spec.label, capturePort, lossPct, ttlMaxLossPct)
					}
				}
			}
		}

		gotW, err := baseScenario.ValidateTrafficDistribution(portDeltas, spec.wantWeights, ttlShareTol)
		t.Logf("%s (%s): gotRatio=%v wantRatio=%v", spec.label, capturePort, gotW, spec.wantWeights)
		if err != nil {
			t.Errorf("%s (%s): distribution check failed: %v", spec.label, capturePort, err)
		}

		if totalTx > 0 {
			if checkDUT {
				if verifyDUTOutPktsDelta(t, args.dut, state, spec.label, totalTx, spec.wantWeights, cBefore, haveBefore, tBefore, tStop) {
					for _, pid := range allTTLPortIDs {
						if v, _, _, ok := state.streams[pid].latest(); ok {
							if prev, exists := state.lastDUTCounter[pid]; !exists || v > prev {
								state.lastDUTCounter[pid] = v
							}
						}
						delete(state.uncheckedMinPkts, pid)
					}
					state.dutCountersDirty = false
				} else {
					state.dutCountersDirty = true
					state.lastBurstStop = tStop
				}
			} else {
				state.dutCountersDirty = true
				state.lastBurstStop = tStop
				for i, pid := range allTTLPortIDs {
					if i < len(portDeltas) && portDeltas[i] > 200 {
						state.uncheckedMinPkts[pid] += uint64(float64(portDeltas[i]) * 0.90)
					}
				}
			}
		}
	}
}

// waitForDUTOutPktsSettled waits until active-port DUT out-pkts catch up to any
// prior unchecked sequential bursts and stay within 5 frames/s across two fresh
// 10 s SAMPLE ticks. Reads from the already-open SampleStream buffers (no RPCs
// inside the ticker loop, avoiding samplestream.AwaitNext's timeout goroutine leak).
func waitForDUTOutPktsSettled(t *testing.T, dut *ondatra.DUTDevice, state *ttlSuiteState, label string, wantWeights []float64) {
	t.Helper()
	var activePorts []string
	for i, w := range wantWeights {
		if w > 0 {
			activePorts = append(activePorts, allTTLPortIDs[i])
		}
	}
	if len(activePorts) == 0 {
		return
	}
	timeout := ttlCounterTimeout
	if deviations.InterfaceCountersUpdateDelayed(dut) {
		timeout = ttlCounterDelayedTO
	}
	maxCPPerTick := baseScenario.MaxControlPlaneFramesPerPoll * uint64(ttlSampleInterval/time.Second)
	ticker := time.NewTicker(ttlSampleInterval)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	prevVal := make(map[string]uint64, len(activePorts))
	prevTS := make(map[string]time.Time, len(activePorts))
	havePrev := false
	var lastMsg string

	for time.Now().Before(deadline) {
		<-ticker.C
		curVal := make(map[string]uint64, len(activePorts))
		curTS := make(map[string]time.Time, len(activePorts))
		allReady := true
		allCaughtUp := true
		allFresh := true
		same := havePrev
		var parts []string
		for _, pid := range activePorts {
			v, sampleTS, recvTS, ok := state.streams[pid].latest()
			if !ok || (!recvTS.IsZero() && !state.lastBurstStop.IsZero() && recvTS.Before(state.lastBurstStop)) {
				allReady = false
				continue
			}
			freshTS := sampleFreshTS(sampleTS, recvTS)
			curVal[pid] = v
			curTS[pid] = freshTS
			if base, hasBase := state.lastDUTCounter[pid]; hasBase {
				if minAdd := state.uncheckedMinPkts[pid]; minAdd > 0 && v < base+minAdd {
					allCaughtUp = false
				}
			}
			if havePrev {
				if !freshTS.IsZero() && !prevTS[pid].IsZero() && freshTS.Equal(prevTS[pid]) {
					allFresh = false
				}
				if v < prevVal[pid] || v-prevVal[pid] > maxCPPerTick {
					same = false
				}
			}
			parts = append(parts, fmt.Sprintf("%s=%d", pid, v))
		}
		lastMsg = strings.Join(parts, " ")
		if !allReady {
			continue
		}
		if allCaughtUp && havePrev && allFresh && same {
			t.Logf("%s: pre-burst DUT out-pkts settled (%s)", label, lastMsg)
			return
		}
		if !havePrev || allFresh {
			prevVal = curVal
			prevTS = curTS
			havePrev = true
		}
	}
	t.Logf("%s: pre-burst DUT out-pkts did not fully settle within %v (last: %s); proceeding", label, timeout, lastMsg)
}

// verifyDUTOutPktsDelta waits for two consecutive fresh 10 s SAMPLE ticks after
// tStop where every active port's out-pkts delta (and 2-port sum when applicable)
// stays within the single-burst bounds and within 5 frames/s of the prior tick.
// Returns true on verification and false on missing cBefore or timeout.
func verifyDUTOutPktsDelta(t *testing.T, dut *ondatra.DUTDevice, state *ttlSuiteState, label string, tx uint64, wantWeights []float64, cBefore map[string]uint64, haveBefore map[string]bool, tBefore, tStop time.Time) bool {
	t.Helper()
	timeout := ttlCounterTimeout
	if deviations.InterfaceCountersUpdateDelayed(dut) {
		timeout = ttlCounterDelayedTO
	}
	var activePorts []int
	for i, w := range wantWeights {
		if w > 0 {
			activePorts = append(activePorts, i)
		}
	}
	if len(activePorts) == 0 {
		return true
	}
	missingBefore := false
	for _, i := range activePorts {
		pid := allTTLPortIDs[i]
		if !haveBefore[pid] {
			t.Errorf("%s: missing pre-burst DUT out-pkts snapshot for %s", label, pid)
			missingBefore = true
		}
	}
	if missingBefore {
		return false
	}

	// Read from the open SampleStream buffers once per 10 s SAMPLE interval
	// (no RPCs inside the loop) until two consecutive fresh ticks are both in
	// range and within the control-plane settle limit.
	maxCPPerTick := baseScenario.MaxControlPlaneFramesPerPoll * uint64(ttlSampleInterval/time.Second)
	ticker := time.NewTicker(ttlSampleInterval)
	defer ticker.Stop()
	deadline := time.Now().Add(timeout)

	prevDelta := make(map[string]uint64, len(activePorts))
	prevTS := make(map[string]time.Time, len(activePorts))
	havePrev := false
	prevInRange := false
	var lastMsg string

	for time.Now().Before(deadline) {
		<-ticker.C
		now := time.Now()
		elapsed := math.Ceil(now.Sub(tBefore).Seconds())
		cp := uint64(math.Max(100, 5*elapsed))

		curDelta := make(map[string]uint64, len(activePorts))
		curTS := make(map[string]time.Time, len(activePorts))
		allReady := true
		allFresh := true
		allInRange := true
		var sumDelta uint64
		var parts []string
		for _, i := range activePorts {
			pid := allTTLPortIDs[i]
			v, sampleTS, recvTS, ok := state.streams[pid].latest()
			if !ok || (!recvTS.IsZero() && recvTS.Before(tStop)) {
				allReady = false
				continue
			}
			freshTS := sampleFreshTS(sampleTS, recvTS)
			curTS[pid] = freshTS
			if havePrev && !freshTS.IsZero() && !prevTS[pid].IsZero() && freshTS.Equal(prevTS[pid]) {
				allFresh = false
			}
			var d uint64
			if v >= cBefore[pid] {
				d = v - cBefore[pid]
			} else {
				t.Logf("%s: DUT %s out-pkts decreased (%d < cBefore %d); clamping delta to 0", label, pid, v, cBefore[pid])
			}
			curDelta[pid] = d
			sumDelta += d
			w := wantWeights[i]
			var lo, hi uint64
			if w >= 0.999 {
				lo = uint64(math.Floor(float64(tx) * (1 - ttlMaxLossFrac)))
				hi = tx + cp
			} else {
				lo = uint64(math.Floor(float64(tx) * math.Max(0, w-ttlShareTol) * (1 - ttlMaxLossFrac)))
				hi = uint64(math.Ceil(float64(tx)*math.Min(1, w+ttlShareTol))) + cp
			}
			parts = append(parts, fmt.Sprintf("%s=%d[%d,%d]", pid, d, lo, hi))
			if d < lo || d > hi {
				allInRange = false
			}
		}
		if len(activePorts) == 2 && allReady {
			loSum := uint64(math.Floor(float64(tx) * (1 - ttlMaxLossFrac)))
			hiSum := tx + 2*cp
			parts = append(parts, fmt.Sprintf("sum=%d[%d,%d]", sumDelta, loSum, hiSum))
			if sumDelta < loSum || sumDelta > hiSum {
				allInRange = false
			}
		}
		lastMsg = strings.Join(parts, " ")
		if !allReady {
			havePrev = false
			prevInRange = false
			continue
		}
		same := havePrev
		if havePrev {
			for _, i := range activePorts {
				pid := allTTLPortIDs[i]
				if curDelta[pid] < prevDelta[pid] || curDelta[pid]-prevDelta[pid] > maxCPPerTick {
					same = false
					break
				}
			}
		}
		if allInRange && havePrev && prevInRange && allFresh && same {
			t.Logf("%s DUT out-pkts verified (cp=%d): %s", label, cp, lastMsg)
			return true
		}
		if !havePrev || allFresh {
			prevDelta = curDelta
			prevTS = curTS
			prevInRange = allInRange
			havePrev = true
		}
	}
	t.Errorf("%s DUT out-pkts did not stabilize in range within %v (last: %s)", label, timeout, lastMsg)
	return false
}

// nativeEncapExps builds IP-in-IP encapsulated expectations for the 4 native
// flows (strict outer TTL T-1; inner TTL/HL may be T-1 or T).
func nativeEncapExps(outerSrc string, buckets []baseScenario.TTLBucket) []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowV4TTL50, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL50, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv4, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlLowEgress}, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress, ttlLow}},
		{Name: flowV4TTL200, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL200, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv4, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlHighEgress}, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress, ttlHigh}},
		{Name: flowV6HL50, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL50, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv6, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlLowEgress}, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress, ttlLow}},
		{Name: flowV6HL200, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL200, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv6, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlHighEgress}, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress, ttlHigh}},
	}
}

// nativeDecapExps builds decapsulated port-1 expectations for the 4 native
// flows (strict egress TTL/HL == T-1 and zero residual tunnel outer DSTs).
func nativeDecapExps() []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowV4TTL50, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL50, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowV4TTL200, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL200, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowV6HL50, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL50, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowV6HL200, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL200, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
	}
}

// nativeLeakExps builds encapsulation-agnostic zero-leak expectations for the
// 4 native flows on ports expected to receive 0 test packets.
func nativeLeakExps() []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowV4TTL50, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL50, IgnoreEncap: true},
		{Name: flowV4TTL200, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstV4TTL200, IgnoreEncap: true},
		{Name: flowV6HL50, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL50, IgnoreEncap: true},
		{Name: flowV6HL200, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstV6HL200, IgnoreEncap: true},
	}
}

// transitEncapExps builds IP-in-IP encapsulated expectations for the 4 transit
// flows (strict outer TTL T_out-1; allowed inner TTL/HL supplied by caller).
func transitEncapExps(outerSrc string, buckets []baseScenario.TTLBucket, innerLow, innerHigh []uint8) []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowTransit44A, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4A, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv4, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlLowEgress}, CheckInnerTTL: true, AllowedInnerTTLs: innerLow},
		{Name: flowTransit44B, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4B, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv4, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlHighEgress}, CheckInnerTTL: true, AllowedInnerTTLs: innerHigh},
		{Name: flowTransit64A, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6A, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv6, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlLowEgress}, CheckInnerTTL: true, AllowedInnerTTLs: innerLow},
		{Name: flowTransit64B, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6B, ExpectEncap: true, OuterSrcIP: outerSrc, OuterProtocol: layers.IPProtocolIPv6, AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{ttlHighEgress}, CheckInnerTTL: true, AllowedInnerTTLs: innerHigh},
	}
}

// transitDecapExps builds decapsulated port-1 expectations for the 4 transit
// flows (strict egress TTL/HL == T_out-1 and zero residual tunnel outer DSTs).
func transitDecapExps() []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowTransit44A, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4A, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowTransit44B, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4B, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowTransit64A, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6A, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlLowEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
		{Name: flowTransit64B, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6B, ExpectEncap: false, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{ttlHighEgress}, ForbiddenOuterDstIPs: allTunnelDstIPs},
	}
}

// transitLeakExps builds encapsulation-agnostic zero-leak expectations for the
// 4 transit flows on ports expected to receive 0 test packets.
func transitLeakExps() []baseScenario.TTLFlowExpectation {
	return []baseScenario.TTLFlowExpectation{
		{Name: flowTransit44A, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4A, IgnoreEncap: true},
		{Name: flowTransit44B, InnerDstIP: ipv4InnerDst, UDPDstPort: udpDstTransit4B, IgnoreEncap: true},
		{Name: flowTransit64A, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6A, IgnoreEncap: true},
		{Name: flowTransit64B, InnerDstIP: ipv6InnerDst, IsIPv6: true, UDPDstPort: udpDstTransit6B, IgnoreEncap: true},
	}
}

// runTE1628 implements README TE-16.2.8 (Baseline, 8a, 8b).
func runTE1628(ctx context.Context, t *testing.T, args *testArgs, state *ttlSuiteState) {
	// Prerequisites: confirm LayoutBaseline, add shared IPv6 encap entry, and
	// verify gRIBI/AFT and native encap policy-forwarding rules.
	snap := ensureLayoutBaselineForTTL(ctx, t, args, state)
	ensureTTLIPv6Entry(ctx, t, args, snap)
	verifyTTLGRIBIAndAFT(t, args, true)
	verifyVRFSelectionPolicyRules(t, args.dut, false)

	var downPorts []string
	t.Cleanup(func() {
		if len(downPorts) > 0 {
			portState(t, args, downPorts, true)
			verifyPortStatus(t, args, downPorts, true)
		}
	})

	p2BaseBuckets := []baseScenario.TTLBucket{
		{Name: "NH#11", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC1, WantWeight: 1.0 / 16.0},
		{Name: "NH#12", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC2, WantWeight: 3.0 / 16.0},
		{Name: "NH#13", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC3, WantWeight: 12.0 / 16.0},
	}
	p3T2Bucket := []baseScenario.TTLBucket{
		{Name: "NH#15", OuterDstIP: gribiIPv4EntryVRF1112, DstMAC: baseScenario.MagicMAC1, WantWeight: 1.0},
	}
	p4T1Backup := []baseScenario.TTLBucket{
		{Name: "NH#14", OuterDstIP: gribiIPv4EntryVRF2221, DstMAC: baseScenario.MagicMAC1, WantWeight: 1.0},
	}
	p4AllBackup := []baseScenario.TTLBucket{
		{Name: "NH#14", OuterDstIP: gribiIPv4EntryVRF2221, DstMAC: baseScenario.MagicMAC1, WantWeight: 0.25},
		{Name: "NH#16", OuterDstIP: gribiIPv4EntryVRF2222, DstMAC: baseScenario.MagicMAC2, WantWeight: 0.75},
	}

	// Step 1: TE-16.2.8 Baseline (all 4 ports UP).
	t.Run("Baseline", func(t *testing.T) {
		t.Log("Description: All 4 ports UP; verify 25%/75% native encap TTL/HL across port-2 and port-3.")
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.8 Baseline",
			flows:        nativeTTLFlows,
			capturePorts: allTTLPortIDs,
			wantWeights:  []float64{0, 0.25, 0.75, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeLeakExps(), zeroLeak: true},
				"port2": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p2BaseBuckets), checkBuckets: p2BaseBuckets},
				"port3": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p3T2Bucket)},
				"port4": {expectations: nativeLeakExps(), zeroLeak: true},
			},
		})
	})

	zeroBackup := deviations.EncapTunnelShutBackupNhgZeroTraffic(args.dut)
	step8aLinkDown := false

	// Step 2: TE-16.2.8 Sub-case 8a — Single-tunnel FRR re-encapsulation.
	t.Run("8a Single-tunnel FRR re-encapsulation", func(t *testing.T) {
		t.Log("Description: Shut down port-2; verify T1 fails over to backup NH#14 on port-4 with uniform-mode TTL/HL.")
		downPorts = append(downPorts, "port2")
		portState(t, args, []string{"port2"}, false)
		if !verifyPortStatus(t, args, []string{"port2"}, false) {
			t.Fatal("port2 failed to go DOWN")
		}
		step8aLinkDown = true
		if zeroBackup {
			runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
				label:        "TE-16.2.8 8a (zero-backup deviation)",
				flows:        nativeTTLFlows,
				capturePorts: []string{"port1", "port3", "port4"},
				wantWeights:  []float64{0, 0, 1.0, 0},
				portPlans: map[string]ttlPortPlan{
					"port1": {expectations: nativeLeakExps(), zeroLeak: true},
					"port3": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p3T2Bucket)},
					"port4": {expectations: nativeLeakExps(), zeroLeak: true},
				},
			})
			return
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.8 8a",
			flows:        nativeTTLFlows,
			capturePorts: []string{"port1", "port3", "port4"},
			wantWeights:  []float64{0, 0, 0.75, 0.25},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeLeakExps(), zeroLeak: true},
				"port3": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p3T2Bucket)},
				"port4": {expectations: nativeEncapExps(ipv4OuterSrc222Addr, p4T1Backup)},
			},
		})
	})

	// Step 3: TE-16.2.8 Sub-case 8b — All-tunnels FRR re-encapsulation.
	t.Run("8b All-tunnels FRR re-encapsulation", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 8b backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		if !step8aLinkDown {
			t.Skip("Skipping 8b because prerequisite port-2 shutdown in 8a did not complete")
		}
		t.Log("Description: Keeping port-2 DOWN, shut down port-3; verify 25%/75% NH#14/NH#16 split on port-4 with uniform-mode TTL/HL.")
		downPorts = append(downPorts, "port3")
		portState(t, args, []string{"port3"}, false)
		if !verifyPortStatus(t, args, []string{"port3"}, false) {
			t.Fatal("port3 failed to go DOWN")
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.8 8b",
			flows:        nativeTTLFlows,
			capturePorts: []string{"port1", "port4"},
			wantWeights:  []float64{0, 0, 0, 1.0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeLeakExps(), zeroLeak: true},
				"port4": {expectations: nativeEncapExps(ipv4OuterSrc222Addr, p4AllBackup), checkBuckets: p4AllBackup},
			},
		})
	})
}

// runTE1629 implements README TE-16.2.9 (9a, 9b, 9c).
func runTE1629(ctx context.Context, t *testing.T, args *testArgs, state *ttlSuiteState) {
	// Prerequisites: confirm LayoutBaseline (including NHG#2/NHG#4 -> 2000) and
	// idempotently add the shared IPv6 encap entry.
	snap := ensureLayoutBaselineForTTL(ctx, t, args, state)
	ensureTTLIPv6Entry(ctx, t, args, snap)
	checkBackupNHG(t, snap, 2, 2000)
	checkBackupNHG(t, snap, 4, 2000)

	var downPorts []string
	t.Cleanup(func() {
		if len(downPorts) > 0 {
			portState(t, args, downPorts, true)
			verifyPortStatus(t, args, downPorts, true)
		}
		cleanupCtx, cancel := context.WithTimeout(context.Background(), baseScenario.GRIBIAwaitTimeout)
		defer cancel()
		deleteTTLIPv6EntryIfPresent(cleanupCtx, t, args)
	})

	p3T2Bucket := []baseScenario.TTLBucket{
		{Name: "NH#15", OuterDstIP: gribiIPv4EntryVRF1112, DstMAC: baseScenario.MagicMAC1, WantWeight: 1.0},
	}
	reducedECMP := deviations.ReducedEcmpSetOnMixedEncapDecapNh(args.dut)
	zeroBackup := deviations.EncapTunnelShutBackupNhgZeroTraffic(args.dut)
	step9aLinkDown := false

	// Step 1: TE-16.2.9 Sub-case 9a — Single-tunnel double failure (NHG#2000).
	t.Run("9a Single-tunnel double failure", func(t *testing.T) {
		t.Log("Description: Shut down port-2 and port-4; verify T1 decapsulates via NHG#2000 to port-1 (T-1) while T2 stays on port-3.")
		downPorts = append(downPorts, "port2", "port4")
		portState(t, args, []string{"port2", "port4"}, false)
		if !verifyPortStatus(t, args, []string{"port2", "port4"}, false) {
			t.Fatal("port2/port4 failed to go DOWN")
		}
		step9aLinkDown = true
		if reducedECMP || zeroBackup {
			runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
				label:        "TE-16.2.9 9a (reduced-ecmp/zero-backup)",
				flows:        nativeTTLFlows,
				capturePorts: []string{"port1", "port3"},
				wantWeights:  []float64{0, 0, 1.0, 0},
				portPlans: map[string]ttlPortPlan{
					"port1": {expectations: nativeLeakExps(), zeroLeak: true},
					"port3": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p3T2Bucket)},
				},
			})
			return
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.9 9a",
			flows:        nativeTTLFlows,
			capturePorts: []string{"port1", "port3"},
			wantWeights:  []float64{0.25, 0, 0.75, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeDecapExps()},
				"port3": {expectations: nativeEncapExps(ipv4OuterSrc111Addr, p3T2Bucket)},
			},
		})
	})

	// Step 2: TE-16.2.9 Sub-case 9b — All-tunnels double failure (NHG#2000).
	t.Run("9b All-tunnels double failure", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 9b backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		if !step9aLinkDown {
			t.Skip("Skipping 9b because prerequisite port-2/port-4 shutdown in 9a did not complete")
		}
		t.Log("Description: Keeping port-2 and port-4 DOWN, shut down port-3; verify 100% decapsulated port-1 egress with strict TTL/HL == T-1.")
		downPorts = append(downPorts, "port3")
		portState(t, args, []string{"port3"}, false)
		if !verifyPortStatus(t, args, []string{"port3"}, false) {
			t.Fatal("port3 failed to go DOWN")
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.9 9b",
			flows:        nativeTTLFlows,
			capturePorts: []string{"port1"},
			wantWeights:  []float64{1.0, 0, 0, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeDecapExps()},
			},
		})
	})

	// Step 3: TE-16.2.9 Sub-case 9c — All-tunnels direct backup-to-routing (NHG#1000/NHG#1001).
	t.Run("9c All-tunnels direct backup-to-routing", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 9c backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		t.Log("Description: Restore port-2..4 UP, override NHG#1000/1001 to NH#1200/1201, shut down port-2 and port-3; verify 100% decapsulated port-1 egress (T-1) and 0 leak on port-4.")
		portState(t, args, []string{"port2", "port3", "port4"}, true)
		if !verifyPortStatus(t, args, []string{"port2", "port3", "port4"}, true) {
			t.Fatal("port2-port4 failed to return UP before 9c")
		}
		downPorts = nil
		applyDirectBackupOverride(ctx, t, args, []nhgOverride{
			{nhgID: 1000, tmpNHID: 1200, origNHID: 1000},
			{nhgID: 1001, tmpNHID: 1201, origNHID: 1001},
		}, &downPorts)

		downPorts = append(downPorts, "port2", "port3")
		portState(t, args, []string{"port2", "port3"}, false)
		if !verifyPortStatus(t, args, []string{"port2", "port3"}, false) {
			t.Fatal("port2/port3 failed to go DOWN")
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.9 9c",
			flows:        nativeTTLFlows,
			capturePorts: []string{"port1", "port4"},
			wantWeights:  []float64{1.0, 0, 0, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: nativeDecapExps()},
				"port4": {expectations: nativeLeakExps(), zeroLeak: true},
			},
		})
	})
	if zeroBackup && !t.Failed() {
		t.Skip("Skipping TE-16.2.9 under encap_tunnel_shut_backup_nhg_zero_traffic (zero FRR/decap TTL checks ran)")
	}
}

// runTE16210 implements README TE-16.2.10 (Baseline, 10a, 10b).
func runTE16210(ctx context.Context, t *testing.T, args *testArgs, state *ttlSuiteState) {
	// Prerequisites: confirm LayoutBaseline, transit decap-fallback policy rules,
	// and absence of 203.0.113.1/32 from DECAP_TE_VRF.
	snap := ensureLayoutBaselineForTTL(ctx, t, args, state)
	verifyVRFSelectionPolicyRules(t, args.dut, true)
	if _, present := snap.v4[niDecapTeVrf][netip.MustParsePrefix(gribiIPv4EntryVRF1111+"/32")]; present {
		t.Errorf("gRIBI.Get: %s/32 unexpectedly present in %s", gribiIPv4EntryVRF1111, niDecapTeVrf)
	}

	var downPorts []string
	t.Cleanup(func() {
		if len(downPorts) > 0 {
			portState(t, args, downPorts, true)
			verifyPortStatus(t, args, downPorts, true)
		}
	})

	p2UnionBuckets := []baseScenario.TTLBucket{
		{Name: "NH#11", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC1},
		{Name: "NH#12", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC2},
		{Name: "NH#13", OuterDstIP: gribiIPv4EntryVRF1111, DstMAC: baseScenario.MagicMAC3},
	}
	p4T1Backup := []baseScenario.TTLBucket{
		{Name: "NH#14", OuterDstIP: gribiIPv4EntryVRF2221, DstMAC: baseScenario.MagicMAC1, WantWeight: 1.0},
	}

	// Step 1: TE-16.2.10 Baseline — Pure transit sanity check (all 4 ports UP).
	t.Run("Baseline pure transit", func(t *testing.T) {
		t.Log("Description: All 4 ports UP; verify 100% transit forwarding on port-2 ({M1,M2,M3} union) with outer T_out-1 and strict inner T_in.")
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.10 Baseline",
			flows:        transitTTLFlows,
			capturePorts: allTTLPortIDs,
			wantWeights:  []float64{0, 1.0, 0, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: transitLeakExps(), zeroLeak: true},
				"port2": {expectations: transitEncapExps(ipv4OuterSrc111Addr, p2UnionBuckets, []uint8{ttlTransitInnerLow}, []uint8{ttlTransitInnerHigh}), requireUnion: true},
				"port3": {expectations: transitLeakExps(), zeroLeak: true},
				"port4": {expectations: transitLeakExps(), zeroLeak: true},
			},
		})
	})

	zeroBackup := deviations.EncapTunnelShutBackupNhgZeroTraffic(args.dut)
	step10aLinkDown := false

	// Step 2: TE-16.2.10 Sub-case 10a — Transit FRR decap-and-re-encapsulation.
	t.Run("10a Transit FRR re-encapsulation", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 10a backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		t.Log("Description: Shut down port-2; verify 100% transit re-encap onto port-4 NH#14 with outer T_out-1 and inner T_out-1 or T_in.")
		downPorts = append(downPorts, "port2")
		portState(t, args, []string{"port2"}, false)
		if !verifyPortStatus(t, args, []string{"port2"}, false) {
			t.Fatal("port2 failed to go DOWN")
		}
		step10aLinkDown = true
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.10 10a",
			flows:        transitTTLFlows,
			capturePorts: []string{"port1", "port3", "port4"},
			wantWeights:  []float64{0, 0, 0, 1.0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: transitLeakExps(), zeroLeak: true},
				"port3": {expectations: transitLeakExps(), zeroLeak: true},
				"port4": {expectations: transitEncapExps(ipv4OuterSrc222Addr, p4T1Backup, []uint8{ttlLowEgress, ttlTransitInnerLow}, []uint8{ttlHighEgress, ttlTransitInnerHigh})},
			},
		})
	})

	// Step 3: TE-16.2.10 Sub-case 10b — Double failure (NHG#2000).
	t.Run("10b Transit FRR decap double failure", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 10b (double) backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		if !step10aLinkDown {
			t.Skip("Skipping 10b (double) because prerequisite port-2 shutdown in 10a did not complete")
		}
		t.Log("Description: Keeping port-2 DOWN, shut down port-4; verify 100% decapsulated port-1 egress with strict TTL/HL == T_out-1.")
		downPorts = append(downPorts, "port4")
		portState(t, args, []string{"port4"}, false)
		if !verifyPortStatus(t, args, []string{"port4"}, false) {
			t.Fatal("port4 failed to go DOWN")
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.10 10b (double)",
			flows:        transitTTLFlows,
			capturePorts: []string{"port1", "port3"},
			wantWeights:  []float64{1.0, 0, 0, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: transitDecapExps()},
				"port3": {expectations: transitLeakExps(), zeroLeak: true},
			},
		})
	})

	// Step 4: TE-16.2.10 Sub-case 10b — Direct backup-to-routing (NHG#1000 -> NH#1100).
	t.Run("10b Transit FRR decap direct backup-to-routing", func(t *testing.T) {
		if zeroBackup {
			t.Skip("Skipping 10b (direct) backup-NHG TTL assertions under encap_tunnel_shut_backup_nhg_zero_traffic")
		}
		t.Log("Description: Restore port-2 and port-4 UP, override NHG#1000 to NH#1100, shut down port-2; verify 100% decapsulated port-1 egress (T_out-1) and 0 leak on port-3/port-4.")
		portState(t, args, []string{"port2", "port4"}, true)
		if !verifyPortStatus(t, args, []string{"port2", "port4"}, true) {
			t.Fatal("port2/port4 failed to return UP before 10b direct")
		}
		downPorts = nil
		applyDirectBackupOverride(ctx, t, args, []nhgOverride{
			{nhgID: 1000, tmpNHID: 1100, origNHID: 1000},
		}, &downPorts)

		downPorts = append(downPorts, "port2")
		portState(t, args, []string{"port2"}, false)
		if !verifyPortStatus(t, args, []string{"port2"}, false) {
			t.Fatal("port2 failed to go DOWN")
		}
		runTTLBurstAndVerify(t, args, state, ttlBurstSpec{
			label:        "TE-16.2.10 10b (direct)",
			flows:        transitTTLFlows,
			capturePorts: []string{"port1", "port3", "port4"},
			wantWeights:  []float64{1.0, 0, 0, 0},
			portPlans: map[string]ttlPortPlan{
				"port1": {expectations: transitDecapExps()},
				"port3": {expectations: transitLeakExps(), zeroLeak: true},
				"port4": {expectations: transitLeakExps(), zeroLeak: true},
			},
		})
	})
}
