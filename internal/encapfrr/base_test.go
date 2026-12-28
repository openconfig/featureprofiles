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

package encapfrr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

const (
	testInnerDst = "198.51.100.8"
	testInnerSrc = "198.51.100.1"
	testOuterSrc = "198.51.100.111"
	testPeerIP   = "203.0.113.10"
	testDUTMAC   = "02:00:aa:00:00:01"
	testATEMAC   = "02:00:01:01:01:01"
	testTol      = 0.05
)

var testATEPorts = []string{"port1", "port2", "port3", "port4"}

func TestSlotsAndLayouts(t *testing.T) {
	secSubnets := map[string]struct {
		dutIP  netip.Addr
		prefix netip.Prefix
	}{
		"port2": {
			dutIP:  netip.MustParseAddr(dutPort2Sec4Links.IPv4Sec),
			prefix: netip.MustParsePrefix(fmt.Sprintf("%s/%d", dutPort2Sec4Links.IPv4Sec, dutPort2Sec4Links.IPv4LenSec)).Masked(),
		},
		"port3": {
			dutIP:  netip.MustParseAddr(dutPort3Sec4Links.IPv4Sec),
			prefix: netip.MustParsePrefix(fmt.Sprintf("%s/%d", dutPort3Sec4Links.IPv4Sec, dutPort3Sec4Links.IPv4LenSec)).Masked(),
		},
		"port4": {
			dutIP:  netip.MustParseAddr(dutPort4Sec4Links.IPv4Sec),
			prefix: netip.MustParsePrefix(fmt.Sprintf("%s/%d", dutPort4Sec4Links.IPv4Sec, dutPort4Sec4Links.IPv4LenSec)).Masked(),
		},
	}
	rfc2544 := netip.MustParsePrefix("198.18.0.0/15")

	if got, want := len(all4LinkSlots), 8; got != want {
		t.Fatalf("len(all4LinkSlots) = %d, want %d", got, want)
	}

	seenPortMAC := make(map[string]bool)
	seenDummyIP := make(map[string]bool)
	seenMagicIP := make(map[string]bool)
	knownSlots := make(map[staticNHSlot]bool)

	for _, slot := range all4LinkSlots {
		knownSlots[slot] = true
		sub, ok := secSubnets[slot.portID]
		if !ok {
			t.Errorf("slot %+v uses unexpected port %q", slot, slot.portID)
			continue
		}
		if _, err := net.ParseMAC(slot.mac); err != nil {
			t.Errorf("slot %+v has invalid MAC: %v", slot, err)
		}
		pm := slot.portID + "/" + slot.mac
		if seenPortMAC[pm] {
			t.Errorf("duplicate (port, MAC) slot %s", pm)
		}
		seenPortMAC[pm] = true

		dummy := netip.MustParseAddr(slot.dummyIP)
		if !sub.prefix.Contains(dummy) {
			t.Errorf("slot %+v dummyIP %s outside %s", slot, dummy, sub.prefix)
		}
		if dummy == sub.dutIP || dummy == sub.prefix.Addr() {
			t.Errorf("slot %+v dummyIP %s collides with DUT/network IP", slot, dummy)
		}
		if !sub.prefix.Contains(dummy.Next()) {
			t.Errorf("slot %+v dummyIP %s is the subnet broadcast address", slot, dummy)
		}
		if seenDummyIP[slot.dummyIP] {
			t.Errorf("duplicate dummyIP %s", slot.dummyIP)
		}
		seenDummyIP[slot.dummyIP] = true

		magic := netip.MustParseAddr(slot.magicIP)
		if !rfc2544.Contains(magic) {
			t.Errorf("slot %+v magicIP %s outside RFC 2544 %s", slot, magic, rfc2544)
		}
		if seenMagicIP[slot.magicIP] {
			t.Errorf("duplicate magicIP %s", slot.magicIP)
		}
		seenMagicIP[slot.magicIP] = true
	}

	allLayouts := []Layout{
		LayoutBaseline,
		LayoutPartialCumulative,
		LayoutPartialToBackup,
		LayoutBackupIndepA,
		LayoutBackupIndepB,
	}
	if got, want := len(layoutSlotMap), len(allLayouts); got != want {
		t.Fatalf("len(layoutSlotMap) = %d, want %d", got, want)
	}
	for _, layout := range allLayouts {
		slots, ok := layoutSlotMap[layout]
		if !ok {
			t.Fatalf("missing layout %q", layout)
		}
		if len(slots) != 6 {
			t.Errorf("layout %q has %d NHs, want 6", layout, len(slots))
		}
		used := make(map[staticNHSlot]uint64)
		for nh := uint64(11); nh <= 16; nh++ {
			slot, exists := slots[nh]
			if !exists {
				t.Errorf("layout %q missing NH#%d", layout, nh)
				continue
			}
			if !knownSlots[slot] {
				t.Errorf("layout %q NH#%d uses unregistered slot %+v", layout, nh, slot)
			}
			if prev, dup := used[slot]; dup {
				t.Errorf("layout %q assigns both NH#%d and NH#%d to slot %+v", layout, prev, nh, slot)
			}
			used[slot] = nh
		}
	}
}

func assertExpectationValid(t *testing.T, label string, exp StepExpectation, downPorts map[string]bool) {
	t.Helper()
	if len(exp.LoadBalancePercent) != 4 {
		t.Fatalf("%s: len(LoadBalancePercent) = %d, want 4", label, len(exp.LoadBalancePercent))
	}
	var portSum float64
	for i, w := range exp.LoadBalancePercent {
		if w < 0 {
			t.Errorf("%s: negative weight %v on port%d", label, w, i+1)
		}
		portName := testATEPorts[i]
		if downPorts[portName] && w != 0 {
			t.Errorf("%s: down port %s has non-zero expected weight %v", label, portName, w)
		}
		portSum += w
	}
	if math.Abs(portSum-1.0) > 1e-9 {
		t.Errorf("%s: port weights %v sum to %.12f, want 1.0", label, exp.LoadBalancePercent, portSum)
	}
	if len(exp.CapturePorts) == 0 {
		t.Errorf("%s: CapturePorts is empty", label)
	}
	for _, cp := range exp.CapturePorts {
		if downPorts[cp] {
			t.Errorf("%s: attempts to capture on down port %s", label, cp)
		}
		chk, ok := exp.PortChecks[cp]
		if !ok {
			t.Errorf("%s: missing PortCheck for capture port %s", label, cp)
			continue
		}
		if chk.InnerDst == "" {
			t.Errorf("%s: capture port %s has empty InnerDst", label, cp)
		}
		if chk.Idle {
			if len(chk.Rules) != 0 {
				t.Errorf("%s: idle port %s unexpectedly has %d rules", label, cp, len(chk.Rules))
			}
			for i, w := range exp.LoadBalancePercent {
				if testATEPorts[i] == cp && w != 0 {
					t.Errorf("%s: idle port check configured on %s with non-zero weight %v", label, cp, w)
				}
			}
			continue
		}
		if chk.Unencap {
			if len(chk.Rules) != 0 {
				t.Errorf("%s: unencap port %s unexpectedly has %d rules", label, cp, len(chk.Rules))
			}
			continue
		}
		var ruleSum float64
		for _, r := range chk.Rules {
			if r.DstMAC == "" || len(r.OuterIPs) == 0 {
				t.Errorf("%s: port %s rule %q must specify both DstMAC and OuterIPs", label, cp, r.Label)
			}
			if r.WantWeight < 0 {
				t.Errorf("%s: port %s rule %q has negative weight %v", label, cp, r.Label, r.WantWeight)
			}
			ruleSum += r.WantWeight
		}
		if math.Abs(ruleSum-1.0) > 1e-9 {
			t.Errorf("%s: port %s rule weights sum to %.12f, want 1.0", label, cp, ruleSum)
		}
	}
}

func TestBaselineAndScenarioInvariants(t *testing.T) {
	if _, err := BaselineExpectation4Links(Layout("nonexistent"), testATEPorts, testInnerDst, false); err == nil {
		t.Error("BaselineExpectation4Links(nonexistent) succeeded, want error")
	}
	if _, err := BaselineExpectation4Links(LayoutBaseline, testATEPorts[:3], testInnerDst, false); err == nil {
		t.Error("BaselineExpectation4Links with 3 ports succeeded, want error")
	}
	if _, err := BaseTestCases4Links(testATEPorts[:3], testInnerDst, false); err == nil {
		t.Error("BaseTestCases4Links with 3 ports succeeded, want error")
	}
	if _, err := ParityTestCases4Links(testATEPorts[:3], testInnerDst, false); err == nil {
		t.Error("ParityTestCases4Links with 3 ports succeeded, want error")
	}
	if _, err := ResolveStepExpectation(Step{ID: "primarySingle"}, testATEPorts[:3], testInnerDst, nil, DeviationOptions{}); err == nil {
		t.Error("ResolveStepExpectation with 3 ports succeeded, want error")
	}

	modes := []struct {
		name string
		opts DeviationOptions
	}{
		{name: "standard"},
		{name: "nokia", opts: DeviationOptions{ReducedECMPOnMixedEncapDecap: true}},
		{name: "arista", opts: DeviationOptions{EncapTunnelShutBackupZeroTraffic: true}},
	}

	for _, allowSec := range []bool{false, true} {
		for layout := range layoutSlotMap {
			exp, err := BaselineExpectation4Links(layout, testATEPorts, testInnerDst, allowSec)
			if err != nil {
				t.Fatalf("BaselineExpectation4Links(%q, allowSec=%v): %v", layout, allowSec, err)
			}
			assertExpectationValid(t, fmt.Sprintf("baseline/%s/sec=%v", layout, allowSec), exp, nil)
		}

		baseCases, err := BaseTestCases4Links(testATEPorts, testInnerDst, allowSec)
		if err != nil {
			t.Fatalf("BaseTestCases4Links(allowSec=%v): %v", allowSec, err)
		}
		parityCases, err := ParityTestCases4Links(testATEPorts, testInnerDst, allowSec)
		if err != nil {
			t.Fatalf("ParityTestCases4Links(allowSec=%v): %v", allowSec, err)
		}
		cases := append(baseCases, parityCases...)
		for _, tc := range cases {
			if _, ok := layoutSlotMap[tc.Layout]; !ok {
				t.Errorf("test %q references unknown layout %q", tc.TestID, tc.Layout)
			}
			if len(tc.Steps) == 0 {
				t.Errorf("test %q has no steps", tc.TestID)
			}
			down := make(map[string]bool)
			var downList []string
			for _, step := range tc.Steps {
				for _, p := range step.DownPortList {
					if p == "port1" {
						t.Errorf("test %q step %q shuts bidirectional port1", tc.TestID, step.ID)
					}
					if down[p] {
						t.Errorf("test %q step %q shuts already-down port %s", tc.TestID, step.ID, p)
					}
					down[p] = true
					downList = append(downList, p)
				}
				for _, mode := range modes {
					opts := mode.opts
					opts.AllowSecondaryT2OuterIP = allowSec
					exp, err := ResolveStepExpectation(step, testATEPorts, tc.TrafficDestIP, downList, opts)
					if err != nil {
						t.Fatalf("ResolveStepExpectation(%s/%s): %v", tc.TestID, step.ID, err)
					}
					label := fmt.Sprintf("%s/%s/%s/sec=%v", tc.TestID, step.ID, mode.name, allowSec)
					assertExpectationValid(t, label, exp, down)
				}
			}
		}
	}
}

func TestResolveStepExpectationDeviationsAndNoMutation(t *testing.T) {
	baseCases, err := BaseTestCases4Links(testATEPorts, testInnerDst, true)
	if err != nil {
		t.Fatalf("BaseTestCases4Links: %v", err)
	}
	parityCases, err := ParityTestCases4Links(testATEPorts, testInnerDst, true)
	if err != nil {
		t.Fatalf("ParityTestCases4Links: %v", err)
	}
	all := append(baseCases, parityCases...)
	stepsByID := make(map[string]Step)
	for _, tc := range all {
		for _, s := range tc.Steps {
			stepsByID[s.ID] = s
		}
	}

	mustResolve := func(stepID string, opts DeviationOptions) StepExpectation {
		t.Helper()
		exp, err := ResolveStepExpectation(stepsByID[stepID], testATEPorts, testInnerDst, nil, opts)
		if err != nil {
			t.Fatalf("ResolveStepExpectation(%q): %v", stepID, err)
		}
		return exp
	}

	arista := DeviationOptions{EncapTunnelShutBackupZeroTraffic: true, AllowSecondaryT2OuterIP: true}
	nokia := DeviationOptions{ReducedECMPOnMixedEncapDecap: true, AllowSecondaryT2OuterIP: true}

	// Arista partialToBackupStep2 keeps port4 at 100% with NH#14=0 and NH#15=1.0.
	got := mustResolve("partialToBackupStep2", arista)
	if diff := cmp.Diff([]float64{0, 0, 0, 1}, got.LoadBalancePercent); diff != "" {
		t.Errorf("arista partialToBackupStep2 weights (-want +got):\n%s", diff)
	}
	p4Rules := got.PortChecks["port4"].Rules
	if len(p4Rules) != 2 || p4Rules[0].WantWeight != 0 || p4Rules[1].WantWeight != 1.0 || p4Rules[1].DstMAC != MagicMAC2 {
		t.Errorf("arista partialToBackupStep2 port4 rules = %+v, want NH#14=0 and NH#15(M2)=1.0", p4Rules)
	}

	// Arista primarySingle -> port3; primaryAll & backupIndep* -> port1 unencap.
	if got := mustResolve("primarySingle", arista); !cmp.Equal(got.LoadBalancePercent, []float64{0, 0, 1, 0}) {
		t.Errorf("arista primarySingle weights = %v, want [0 0 1 0]", got.LoadBalancePercent)
	}
	for _, id := range []string{"primaryAll", "backupIndepT1BkpT2Decap", "backupIndepT1DecapT2Bkp"} {
		got := mustResolve(id, arista)
		if !cmp.Equal(got.LoadBalancePercent, []float64{1, 0, 0, 0}) || !got.PortChecks["port1"].Unencap {
			t.Errorf("arista %s = %+v, want 100%% unencap on port1", id, got)
		}
	}

	// Nokia backupIndep* -> port4 encap with exact MAC and secondary T2 IP allowed.
	gotA := mustResolve("backupIndepT1BkpT2Decap", nokia)
	if !cmp.Equal(gotA.LoadBalancePercent, []float64{0, 0, 0, 1}) || gotA.PortChecks["port4"].Rules[0].DstMAC != MagicMAC1 {
		t.Errorf("nokia backupIndepA = %+v, want 100%% port4 MagicMAC1", gotA)
	}
	gotB := mustResolve("backupIndepT1DecapT2Bkp", nokia)
	wantT2 := []string{gribiIPv4EntryVRF2222, gribiIPv4EntryVRF2225}
	if !cmp.Equal(gotB.LoadBalancePercent, []float64{0, 0, 0, 1}) || !cmp.Equal(gotB.PortChecks["port4"].Rules[0].OuterIPs, wantT2) {
		t.Errorf("nokia backupIndepB = %+v, want 100%% port4 with outer IPs %v", gotB, wantT2)
	}

	// Mutating a resolved standard expectation must not mutate the source Step.
	orig := stepsByID["primaryAll"]
	resolved := mustResolve("primaryAll", DeviationOptions{AllowSecondaryT2OuterIP: true})
	resolved.CapturePorts[0] = "mutated"
	resolved.LoadBalancePercent[3] = 0.5
	resolved.PortChecks["port4"].Rules[0].OuterIPs[0] = "192.0.2.254"
	if orig.Expect.CapturePorts[0] != "port4" || orig.Expect.LoadBalancePercent[3] != 1 || orig.Expect.PortChecks["port4"].Rules[0].OuterIPs[0] != gribiIPv4EntryVRF2221 {
		t.Errorf("mutating resolved expectation modified original step: %+v", orig.Expect)
	}
}

func serializePacket(t *testing.T, ls ...gopacket.SerializableLayer) []byte {
	t.Helper()
	buf := gopacket.NewSerializeBuffer()
	opts := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	if err := gopacket.SerializeLayers(buf, opts, ls...); err != nil {
		t.Fatalf("SerializeLayers failed: %v", err)
	}
	return append([]byte(nil), buf.Bytes()...)
}

func mustMAC(t *testing.T, s string) net.HardwareAddr {
	t.Helper()
	m, err := net.ParseMAC(s)
	if err != nil {
		t.Fatalf("ParseMAC(%q): %v", s, err)
	}
	return m
}

func makeEncapFrame(t *testing.T, srcMAC, dstMAC, outerDst, innerDst string) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4}
	outer := &layers.IPv4{Version: 4, TTL: 64, Protocol: layers.IPProtocolIPv4, SrcIP: net.ParseIP(testOuterSrc).To4(), DstIP: net.ParseIP(outerDst).To4()}
	inner := &layers.IPv4{Version: 4, TTL: 63, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(testInnerSrc).To4(), DstIP: net.ParseIP(innerDst).To4()}
	udp := &layers.UDP{SrcPort: 1000, DstPort: 2000}
	if err := udp.SetNetworkLayerForChecksum(inner); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t, eth, outer, inner, udp, gopacket.Payload(bytes.Repeat([]byte{0xab}, 64)))
}

func makeDoubleEncapFrame(t *testing.T, srcMAC, dstMAC, outerDst, middleDst, innerDst string) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4}
	outer := &layers.IPv4{Version: 4, TTL: 64, Protocol: layers.IPProtocolIPv4, SrcIP: net.ParseIP("198.51.100.222").To4(), DstIP: net.ParseIP(outerDst).To4()}
	middle := &layers.IPv4{Version: 4, TTL: 63, Protocol: layers.IPProtocolIPv4, SrcIP: net.ParseIP(testOuterSrc).To4(), DstIP: net.ParseIP(middleDst).To4()}
	inner := &layers.IPv4{Version: 4, TTL: 62, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(testInnerSrc).To4(), DstIP: net.ParseIP(innerDst).To4()}
	udp := &layers.UDP{SrcPort: 1000, DstPort: 2000}
	if err := udp.SetNetworkLayerForChecksum(inner); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t, eth, outer, middle, inner, udp, gopacket.Payload(bytes.Repeat([]byte{0xab}, 64)))
}

func makeUnencapFrame(t *testing.T, srcMAC, dstMAC, srcIP, dstIP string) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4}
	ip := &layers.IPv4{Version: 4, TTL: 64, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(srcIP).To4(), DstIP: net.ParseIP(dstIP).To4()}
	udp := &layers.UDP{SrcPort: 1000, DstPort: 2000}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t, eth, ip, udp, gopacket.Payload([]byte("hello")))
}

func makeARPFrame(t *testing.T) []byte {
	t.Helper()
	eth := &layers.Ethernet{SrcMAC: mustMAC(t, testDUTMAC), DstMAC: mustMAC(t, "ff:ff:ff:ff:ff:ff"), EthernetType: layers.EthernetTypeARP}
	arp := &layers.ARP{
		AddrType:          layers.LinkTypeEthernet,
		Protocol:          layers.EthernetTypeIPv4,
		HwAddressSize:     6,
		ProtAddressSize:   4,
		Operation:         layers.ARPRequest,
		SourceHwAddress:   mustMAC(t, testDUTMAC),
		SourceProtAddress: net.ParseIP("192.0.2.1").To4(),
		DstHwAddress:      make([]byte, 6),
		DstProtAddress:    net.ParseIP("192.0.2.2").To4(),
	}
	return serializePacket(t, eth, arp)
}

func buildPCAP(t *testing.T, snaplen uint32, frames [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := pcapgo.NewWriter(&buf)
	if err := w.WriteFileHeader(65535, layers.LinkTypeEthernet); err != nil {
		t.Fatalf("WriteFileHeader: %v", err)
	}
	for _, f := range frames {
		ci := gopacket.CaptureInfo{Timestamp: time.Unix(1, 0), CaptureLength: len(f), Length: len(f)}
		if err := w.WritePacket(ci, f); err != nil {
			t.Fatalf("WritePacket: %v", err)
		}
	}
	out := buf.Bytes()
	// Patch the 4-byte little-endian snaplen at PCAP global header offset 16.
	binary.LittleEndian.PutUint32(out[16:20], snaplen)
	return out
}

func buildPCAPNG(t *testing.T, frames [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := pcapgo.NewNgWriter(&buf, layers.LinkTypeEthernet)
	if err != nil {
		t.Fatalf("NewNgWriter: %v", err)
	}
	for _, f := range frames {
		ci := gopacket.CaptureInfo{Timestamp: time.Unix(1, 0), CaptureLength: len(f), Length: len(f)}
		if err := w.WritePacket(ci, f); err != nil {
			t.Fatalf("WritePacket: %v", err)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	return buf.Bytes()
}

func repeatFrame(frame []byte, n int) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		out[i] = frame
	}
	return out
}

func TestValidateEncapBuckets(t *testing.T) {
	filter := CaptureFilter{IgnoreSrcMAC: testATEMAC, IgnorePeerIP: testPeerIP}
	rules := []BucketRule{
		{Label: "NH#14_T1Bkp", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
		{Label: "NH#13_T1", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.25},
		{Label: "NH#15_T2", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.75},
	}

	t.Run("valid_with_small_snaplen_arp_and_own_ate_skipped", func(t *testing.T) {
		var frames [][]byte
		frames = append(frames, makeARPFrame(t))
		frames = append(frames, makeUnencapFrame(t, testATEMAC, testDUTMAC, testInnerSrc, testInnerDst))
		frames = append(frames, makeUnencapFrame(t, testDUTMAC, testATEMAC, "192.0.2.1", testPeerIP))
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 75)...)
		pcapData := buildPCAP(t, 64, frames)
		if _, err := ValidateEncapBuckets(pcapData, "valid", testInnerDst, rules, filter, testTol); err != nil {
			t.Fatalf("ValidateEncapBuckets failed unexpectedly: %v", err)
		}
	})

	t.Run("valid_pcapng", func(t *testing.T) {
		var frames [][]byte
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 75)...)
		chk := PortCheck{Desc: "pcapng", InnerDst: testInnerDst, Rules: rules}
		if _, err := ValidatePortCapture(buildPCAPNG(t, frames), chk, filter, testTol); err != nil {
			t.Fatalf("ValidatePortCapture(pcapng) failed unexpectedly: %v", err)
		}
	})

	t.Run("single_packet_backup_leak_rejected", func(t *testing.T) {
		var frames [][]byte
		frames = append(frames, makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF2221, testInnerDst))
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 75)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, frames), "leak", testInnerDst, rules, filter, testTol)
		if err == nil || !strings.Contains(err.Error(), `bucket "NH#14_T1Bkp" got 1 packet(s), want 0`) {
			t.Fatalf("got err=%v, want backup leak error", err)
		}
	})

	t.Run("sub_5pct_bucket_requires_nonzero_packets", func(t *testing.T) {
		subRules := []BucketRule{
			{Label: "NH#12", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 63.0},
			{Label: "NH#13", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 63.0},
			{Label: "NH#15", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 48.0 / 63.0},
		}
		var missing [][]byte
		missing = append(missing, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 12)...)
		missing = append(missing, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF1112, testInnerDst), 48)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, missing), "missing-nh12", testInnerDst, subRules, filter, testTol)
		if err == nil || !strings.Contains(err.Error(), `bucket "NH#12" got 0 packets`) {
			t.Fatalf("got err=%v, want zero-packet error for 3/63 bucket", err)
		}

		present := append(missing, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1111, testInnerDst), 3)...)
		if _, err := ValidateEncapBuckets(buildPCAP(t, 65535, present), "present-nh12", testInnerDst, subRules, filter, testTol); err != nil {
			t.Fatalf("expected valid 3:12:48 split, got %v", err)
		}
	})

	t.Run("unexpected_mac_and_unencap_aggregated", func(t *testing.T) {
		var frames [][]byte
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF1111, testInnerDst), 2)...)
		frames = append(frames, repeatFrame(makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst), 3)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 75)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, frames), "agg", testInnerDst, rules, filter, testTol)
		if err == nil {
			t.Fatal("got nil, want aggregated error")
		}
		if !strings.Contains(err.Error(), "3 unexpected unencapsulated") || !strings.Contains(err.Error(), "outerDst=203.0.113.1 dstMAC=02:00:00:00:00:01: 2") {
			t.Fatalf("error did not aggregate both mismatches: %v", err)
		}
	})

	t.Run("control_plane_only_rejected", func(t *testing.T) {
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, [][]byte{makeARPFrame(t)}), "cp-only", testInnerDst, rules, filter, testTol)
		if err == nil || !strings.Contains(err.Error(), "got 0 matching IP-in-IP packets") {
			t.Fatalf("got err=%v, want 0 matching packets error", err)
		}
	})

	t.Run("all_packets_to_zero_weight_bucket_rejected", func(t *testing.T) {
		frames := repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF2221, testInnerDst), 50)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, frames), "all-leak", testInnerDst, rules, filter, testTol)
		if err == nil || !strings.Contains(err.Error(), `bucket "NH#14_T1Bkp" got 50 packet(s), want 0`) {
			t.Fatalf("got err=%v, want zero-weight bucket leak error", err)
		}
	})

	t.Run("small_bucket_proportional_bounds", func(t *testing.T) {
		subRules := []BucketRule{
			{Label: "NH#11", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0 / 16.0},
			{Label: "NH#12", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 16.0},
			{Label: "NH#13", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 16.0},
		}
		// NH#11 at 1% when expecting 6.25% (< 0.5x = 3.125%) must fail even within +/-20%.
		var starved [][]byte
		starved = append(starved, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF1111, testInnerDst), 4)...)
		starved = append(starved, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1111, testInnerDst), 76)...)
		starved = append(starved, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 320)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, starved), "small-starved", testInnerDst, subRules, filter, 0.2)
		if err == nil || !strings.Contains(err.Error(), "outside proportional range") {
			t.Fatalf("got err=%v, want proportional range error for starved 6.25%% bucket", err)
		}
	})

	t.Run("medium_bucket_proportional_bounds", func(t *testing.T) {
		// NH#13 at 6.25% when expecting 25% (< 0.5x = 12.5%) must fail even though |0.0625-0.25| = 0.1875 < 0.20.
		var starved25 [][]byte
		starved25 = append(starved25, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		starved25 = append(starved25, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 375)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, starved25), "starved-25", testInnerDst, rules, filter, 0.2)
		if err == nil || !strings.Contains(err.Error(), "outside proportional range [12.50%, 50.00%]") {
			t.Fatalf("got err=%v, want proportional range error for starved 25%% bucket", err)
		}

		// WantWeight == tolerance (20%) starved to 5% (< 0.5x = 10%) must also fail.
		rules20 := []BucketRule{
			{Label: "NH#13_T1", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.2},
			{Label: "NH#15_T2", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.8},
		}
		var starved20 [][]byte
		starved20 = append(starved20, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 20)...)
		starved20 = append(starved20, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 380)...)
		_, err = ValidateEncapBuckets(buildPCAP(t, 65535, starved20), "starved-20", testInnerDst, rules20, filter, 0.2)
		if err == nil || !strings.Contains(err.Error(), "outside proportional range [10.00%, 40.00%]") {
			t.Fatalf("got err=%v, want proportional range error for starved 20%% bucket", err)
		}
	})

	t.Run("double_encap_rejected_even_with_valid_packets_present", func(t *testing.T) {
		var frames [][]byte
		frames = append(frames, repeatFrame(makeDoubleEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF2225, gribiIPv4EntryVRF1112, testInnerDst), 5)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), 25)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), 75)...)
		_, err := ValidateEncapBuckets(buildPCAP(t, 65535, frames), "double-encap", testInnerDst, rules, filter, testTol)
		if err == nil || !strings.Contains(err.Error(), "unexpected double-encapsulated IP-in-IP packet(s)") || !strings.Contains(err.Error(), "outerDsts=203.0.113.102->203.0.113.2") {
			t.Fatalf("got err=%v, want double-encap error identifying outer->middle tunnel hop", err)
		}
	})

	t.Run("empty_pcap_rejected", func(t *testing.T) {
		if _, err := ValidateEncapBuckets(nil, "empty", testInnerDst, rules, filter, testTol); err == nil {
			t.Fatal("got nil for empty pcap, want error")
		}
	})
}

func TestValidateUnencapPackets(t *testing.T) {
	filter := CaptureFilter{IgnoreSrcMAC: testATEMAC, IgnorePeerIP: testPeerIP}

	t.Run("valid_ignoring_own_tx_and_bgp", func(t *testing.T) {
		frames := [][]byte{
			makeARPFrame(t),
			makeUnencapFrame(t, testATEMAC, testDUTMAC, testInnerSrc, testInnerDst),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, "203.0.113.11", testPeerIP),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, testPeerIP, "203.0.113.11"),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst),
		}
		chk := PortCheck{Desc: "unencap", InnerDst: testInnerDst, Unencap: true}
		matched, err := ValidatePortCapture(buildPCAP(t, 65535, frames), chk, filter, testTol)
		if err != nil {
			t.Fatalf("ValidatePortCapture failed unexpectedly: %v", err)
		}
		if matched != 1 {
			t.Fatalf("matched = %d, want 1", matched)
		}
	})

	t.Run("own_tx_only_rejected", func(t *testing.T) {
		frames := [][]byte{
			makeUnencapFrame(t, testATEMAC, testDUTMAC, testInnerSrc, testInnerDst),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, "203.0.113.11", testPeerIP),
		}
		_, err := ValidateUnencapPackets(buildPCAP(t, 65535, frames), "own-tx", testInnerDst, filter)
		if err == nil || !strings.Contains(err.Error(), "got 0 unencapsulated data packets") {
			t.Fatalf("got err=%v, want 0 unencapsulated packets error", err)
		}
	})

	t.Run("stray_encap_aggregated", func(t *testing.T) {
		frames := [][]byte{
			makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF2221, testInnerDst),
			makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF2221, testInnerDst),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst),
		}
		_, err := ValidateUnencapPackets(buildPCAP(t, 65535, frames), "stray", testInnerDst, filter)
		if err == nil || !strings.Contains(err.Error(), "outerDst=203.0.113.100: 2") {
			t.Fatalf("got err=%v, want aggregated stray encap error", err)
		}
	})

	t.Run("stray_double_encap_rejected", func(t *testing.T) {
		frames := [][]byte{
			makeDoubleEncapFrame(t, testDUTMAC, testATEMAC, gribiIPv4EntryVRF2221, gribiIPv4EntryVRF1111, testInnerDst),
			makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst),
		}
		_, err := ValidateUnencapPackets(buildPCAP(t, 65535, frames), "stray-double", testInnerDst, filter)
		if err == nil || !strings.Contains(err.Error(), "outerDst=203.0.113.100->203.0.113.1: 1") {
			t.Fatalf("got err=%v, want stray double-encap error", err)
		}
	})
}

func TestValidateTrafficDistribution(t *testing.T) {
	if _, err := ValidateTrafficDistribution([]uint64{9, 380, 1140, 1}, []float64{0, 0.25, 0.75, 0}, testTol); err != nil {
		t.Errorf("idle port at ~0.59%% should pass, got: %v", err)
	}
	if _, err := ValidateTrafficDistribution([]uint64{75, 350, 1075, 0}, []float64{0, 0.25, 0.75, 0}, testTol); err == nil {
		t.Error("idle port at 5% should fail, got nil")
	}
	if _, err := ValidateTrafficDistribution([]uint64{0, 0, 75, 1425}, []float64{0, 1.0 / 64.0, 3.0 / 64.0, 60.0 / 64.0}, testTol); err == nil {
		t.Error("active port with 0 frames should fail, got nil")
	}
	// LayoutPartialCumulative step-1: port2 must grow from 1/64 (1.56%) to 4/64 (6.25%).
	// Staying stuck at 1.56% must fail the proportional bound even though |0.0625-0.0156| < 0.2.
	if _, err := ValidateTrafficDistribution([]uint64{6, 24, 0, 1506}, []float64{0, 0.0625, 0, 0.9375}, testTol); err == nil {
		t.Error("port2 stuck at 1.56% when expecting 6.25% should fail proportional check, got nil")
	}
	// LayoutPartialToBackup step-1: port3 must grow to 25% (NH#11 absorbing NH#12 and NH#13).
	// If NH#11 only absorbs NH#12 (6.25%) while NHG#12 leaks to Tunnel 2 on port4 (93.75%),
	// |0.0625-0.25| = 0.1875 < 0.20, so the proportional 0.5x guard must reject it.
	if _, err := ValidateTrafficDistribution([]uint64{6, 0, 100, 1494}, []float64{0, 0, 0.25, 0.75}, testTol); err == nil || !strings.Contains(err.Error(), "outside proportional range [12.50%, 50.00%]") {
		t.Errorf("port3 at 6.25%% when expecting 25%% should fail proportional check, got: %v", err)
	}
	// Normal hardware variance on 25%:75% (e.g. 22.6%:77.4%) must still pass.
	if _, err := ValidateTrafficDistribution([]uint64{6, 0, 362, 1232}, []float64{0, 0, 0.25, 0.75}, testTol); err != nil {
		t.Errorf("25%%:75%% split with normal hardware variance should pass, got: %v", err)
	}
	// Active weight equal to tolerance (20%) starving near 0% must fail proportional check.
	if _, err := ValidateTrafficDistribution([]uint64{0, 0, 10, 1590}, []float64{0, 0, 0.20, 0.80}, testTol); err == nil || !strings.Contains(err.Error(), "outside proportional range [10.00%, 40.00%]") {
		t.Errorf("port3 at 0.625%% when expecting 20%% should fail proportional check, got: %v", err)
	}
	// Hardware hash skew on 1/64 (1.56%) up to ~2.59% (40/1542) must still pass within [0.5x, 2.0x].
	if _, err := ValidateTrafficDistribution([]uint64{5, 1496, 40, 1}, []float64{0, 63.0 / 64.0, 1.0 / 64.0, 0}, testTol); err != nil {
		t.Errorf("1/64 bucket at 2.59%% hardware skew should pass proportional bound, got: %v", err)
	}
	if _, err := ValidateTrafficDistribution([]uint64{0, 0, 0, 0}, []float64{0, 0.25, 0.75, 0}, testTol); err == nil {
		t.Error("zero total frames should fail, got nil")
	}
	if _, err := ValidateTrafficDistribution([]uint64{10, 20}, []float64{0, 0.25, 0.75, 0}, testTol); err == nil {
		t.Error("mismatched slice lengths should fail, got nil")
	}
}

func TestIsValidLoopbackUnicastIP(t *testing.T) {
	cases := []struct {
		ip     string
		wantV4 bool
		want   bool
	}{
		{ip: "203.0.113.11", wantV4: true, want: true},
		{ip: "203.0.113.11", wantV4: false, want: false},
		{ip: net.IPv4(127, 0, 0, 1).String(), wantV4: true, want: false},
		{ip: net.IPv4(169, 254, 0, 1).String(), wantV4: true, want: false},
		{ip: net.IPv4zero.String(), wantV4: true, want: false},
		{ip: net.IPv4allsys.String(), wantV4: true, want: false},
		{ip: "2001:db8::1", wantV4: false, want: true},
		{ip: "2001:db8::1", wantV4: true, want: false},
		{ip: net.IPv6loopback.String(), wantV4: false, want: false},
		{ip: "fe80::1", wantV4: false, want: false},
		{ip: net.IPv6unspecified.String(), wantV4: false, want: false},
		{ip: net.IPv6linklocalallnodes.String(), wantV4: false, want: false},
		{ip: "not-an-ip", wantV4: true, want: false},
	}
	for _, tc := range cases {
		if got := isValidLoopbackUnicastIP(tc.ip, tc.wantV4); got != tc.want {
			t.Errorf("isValidLoopbackUnicastIP(%q, wantV4=%v) = %v, want %v", tc.ip, tc.wantV4, got, tc.want)
		}
	}
}

func TestLoopbackSubifSelectionAndAllocation(t *testing.T) {
	loopbackV4 := net.IPv4(127, 0, 0, 1).String()
	loopbackV6 := net.IPv6loopback.String()

	t.Run("prefers_dual_stack_candidate", func(t *testing.T) {
		idx, v4, v6, ok := selectLoopbackCandidate([]loopbackSubifAddrs{
			{index: 0, v4: loopbackV4, v6: loopbackV6},
			{index: 10, v4: "203.0.113.10", v6: ""},
			{index: 100, v4: "203.0.113.100", v6: "2001:db8::100"},
		})
		if !ok || idx != 100 || v4 != "203.0.113.100" || v6 != "2001:db8::100" {
			t.Errorf("got (%d, %q, %q, %v), want (100, 203.0.113.100, 2001:db8::100, true)", idx, v4, v6, ok)
		}
	})

	t.Run("falls_back_to_v4_only_when_no_dual_stack", func(t *testing.T) {
		idx, v4, v6, ok := selectLoopbackCandidate([]loopbackSubifAddrs{
			{index: 0, v4: loopbackV4},
			{index: 100, v4: "203.0.113.100"},
		})
		if !ok || idx != 100 || v4 != "203.0.113.100" || v6 != "" {
			t.Errorf("got (%d, %q, %q, %v), want (100, 203.0.113.100, \"\", true)", idx, v4, v6, ok)
		}
	})

	t.Run("rejects_non_unicast_only_candidates", func(t *testing.T) {
		if idx, v4, v6, ok := selectLoopbackCandidate([]loopbackSubifAddrs{
			{index: 0, v4: loopbackV4, v6: loopbackV6},
		}); ok {
			t.Errorf("got (%d, %q, %q, true), want ok=false", idx, v4, v6)
		}
	})

	t.Run("next_free_subif_prefers_zero_when_not_excluded", func(t *testing.T) {
		idx, ok := nextFreeLoopbackSubif(map[uint32]bool{100: true}, map[uint32]bool{0: true})
		if !ok || idx != 0 {
			t.Errorf("got (%d, %v), want (0, true)", idx, ok)
		}
	})

	t.Run("next_free_subif_skips_excluded_and_existing_when_zero_excluded", func(t *testing.T) {
		idx, ok := nextFreeLoopbackSubif(map[uint32]bool{0: true, 1: true}, map[uint32]bool{0: true, 2: true})
		if !ok || idx != 3 {
			t.Errorf("got (%d, %v), want (3, true)", idx, ok)
		}
	})

	t.Run("extracts_ni_name_and_loopback_subif_from_interface_state", func(t *testing.T) {
		p := &gpb.Path{
			Elem: []*gpb.PathElem{
				{Name: "network-instances"},
				{Name: "network-instance", Key: map[string]string{"name": "MGMT"}},
				{Name: "interfaces"},
				{Name: "interface", Key: map[string]string{"id": "lo0.0"}},
				{Name: "state"},
			},
		}
		if got := networkInstanceNameFromPath(p); got != "MGMT" {
			t.Errorf("networkInstanceNameFromPath() = %q, want MGMT", got)
		}
		if got := interfaceIDFromPath(p); got != "lo0.0" {
			t.Errorf("interfaceIDFromPath() = %q, want lo0.0", got)
		}
		subif, matched := loopbackSubifFromNIInterface(&oc.NetworkInstance_Interface{Id: ygot.String("lo0.0")}, "", "lo0")
		if !matched || subif != 0 {
			t.Errorf("loopbackSubifFromNIInterface(id=lo0.0) = (%d, %v), want (0, true)", subif, matched)
		}
		subif, matched = loopbackSubifFromNIInterface(&oc.NetworkInstance_Interface{}, "lo0.100", "lo0")
		if !matched || subif != 100 {
			t.Errorf("loopbackSubifFromNIInterface(pathID=lo0.100) = (%d, %v), want (100, true)", subif, matched)
		}
		subif, matched = loopbackSubifFromNIInterface(&oc.NetworkInstance_Interface{Interface: ygot.String("Loopback0"), Subinterface: ygot.Uint32(7)}, "", "Loopback0")
		if !matched || subif != 7 {
			t.Errorf("loopbackSubifFromNIInterface(subif=7) = (%d, %v), want (7, true)", subif, matched)
		}
		if _, matched := loopbackSubifFromNIInterface(&oc.NetworkInstance_Interface{Id: ygot.String("et-0/0/1.0")}, "", "lo0"); matched {
			t.Errorf("loopbackSubifFromNIInterface(et-0/0/1.0) matched unexpectedly")
		}
	})
}

func TestBurstCounters(t *testing.T) {
	tests := []struct {
		name   string
		before TrafficCounters
		mid    TrafficCounters
		after  TrafficCounters
		want   TrafficCounters
	}{
		{
			name:   "first_burst_subtracts_preexisting_control_frames",
			before: TrafficCounters{Tx: 0, Rx: 0, PortInFrames: []uint64{3, 0, 0, 0}},
			mid:    TrafficCounters{Tx: 300, Rx: 300, PortInFrames: []uint64{4, 75, 225, 0}},
			after:  TrafficCounters{Tx: 1525, Rx: 1525, PortInFrames: []uint64{9, 396, 1130, 0}},
			want:   TrafficCounters{Tx: 1525, Rx: 1525, PortInFrames: []uint64{6, 396, 1130, 0}},
		},
		{
			name:   "cumulative_counters_across_bursts",
			before: TrafficCounters{Tx: 1526, Rx: 1526, PortInFrames: []uint64{9, 396, 1130, 0}},
			mid:    TrafficCounters{Tx: 1826, Rx: 1826, PortInFrames: []uint64{11, 396, 1355, 75}},
			after:  TrafficCounters{Tx: 3050, Rx: 3050, PortInFrames: []uint64{15, 396, 2274, 380}},
			want:   TrafficCounters{Tx: 1524, Rx: 1524, PortInFrames: []uint64{6, 0, 1144, 380}},
		},
		{
			name:   "resetting_counters_even_when_after_exceeds_before",
			before: TrafficCounters{Tx: 1525, Rx: 1525, PortInFrames: []uint64{9, 396, 1130, 0}},
			mid:    TrafficCounters{Tx: 300, Rx: 300, PortInFrames: []uint64{1, 0, 225, 75}},
			after:  TrafficCounters{Tx: 1526, Rx: 1526, PortInFrames: []uint64{3, 0, 1145, 381}},
			want:   TrafficCounters{Tx: 1526, Rx: 1526, PortInFrames: []uint64{3, 0, 1145, 381}},
		},
		{
			name:   "port1_fallback_burst_on_cumulative_counters",
			before: TrafficCounters{Tx: 13714, Rx: 10000, PortInFrames: []uint64{1600, 796, 9158, 2275}},
			mid:    TrafficCounters{Tx: 14014, Rx: 10000, PortInFrames: []uint64{1900, 797, 9159, 2275}},
			after:  TrafficCounters{Tx: 15237, Rx: 10000, PortInFrames: []uint64{3160, 803, 9165, 2275}},
			want:   TrafficCounters{Tx: 1523, Rx: 0, PortInFrames: []uint64{1560, 7, 7, 0}},
		},
		{
			name:   "second_flow_first_burst_with_cumulative_ports",
			before: TrafficCounters{Tx: 0, Rx: 0, PortInFrames: []uint64{4696, 806, 9170, 2284}},
			mid:    TrafficCounters{Tx: 300, Rx: 0, PortInFrames: []uint64{4996, 807, 9171, 2284}},
			after:  TrafficCounters{Tx: 1524, Rx: 0, PortInFrames: []uint64{6234, 815, 9179, 2284}},
			want:   TrafficCounters{Tx: 1524, Rx: 0, PortInFrames: []uint64{1538, 9, 9, 0}},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := BurstCounters(tc.before, tc.mid, tc.after)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("BurstCounters() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestMissingCountersError(t *testing.T) {
	allPorts := []bool{true, true, true, true}
	if err := missingCountersError("encapFlow", true, false, testATEPorts, allPorts); err != nil {
		t.Errorf("all counters present: got err=%v, want nil", err)
	}
	if err := missingCountersError("encapFlow", false, true, testATEPorts, allPorts); err != nil {
		t.Errorf("first-burst missing flow allowed: got err=%v, want nil", err)
	}
	if err := missingCountersError("encapFlow", false, false, testATEPorts, allPorts); err == nil || !strings.Contains(err.Error(), `flow "encapFlow"`) {
		t.Errorf("missing required flow: got err=%v, want flow error", err)
	}
	if err := missingCountersError("encapFlow", true, false, testATEPorts, []bool{true, false, true, true}); err == nil || !strings.Contains(err.Error(), `port "port2" InFrames`) {
		t.Errorf("missing port2 counter: got err=%v, want port2 error", err)
	}
	if err := missingCountersError("encapFlow", false, true, testATEPorts, []bool{true, true, false, true}); err == nil || !strings.Contains(err.Error(), `port "port3" InFrames`) {
		t.Errorf("missing port3 even when allowMissingFlow=true: got err=%v, want port3 error", err)
	}
}

func TestRebalanceTightTolerance(t *testing.T) {
	filter := CaptureFilter{IgnoreSrcMAC: testATEMAC, IgnorePeerIP: testPeerIP}
	parityCases, err := ParityTestCases4Links(testATEPorts, testInnerDst, false)
	if err != nil {
		t.Fatalf("ParityTestCases4Links: %v", err)
	}
	var step1, step2 Step
	for _, tc := range parityCases {
		for _, s := range tc.Steps {
			switch s.ID {
			case "partialCumulativeStep1":
				step1 = s
			case "partialCumulativeStep2":
				step2 = s
			}
		}
	}

	// Verify partialCumulativeStep2 (25:75 expected) rejects un-rebalanced splits
	// (18.75:81.25 and 20:80) and accepts healthy splits (25:75 and 24:76).
	exp2, err := ResolveStepExpectation(step2, testATEPorts, testInnerDst, []string{"port3", "port2"}, DeviationOptions{})
	if err != nil {
		t.Fatalf("ResolveStepExpectation(step2): %v", err)
	}
	p4Check := exp2.PortChecks["port4"]
	makeSplit := func(nh13, nh15 int) []byte {
		var frames [][]byte
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC3, gribiIPv4EntryVRF1111, testInnerDst), nh13)...)
		frames = append(frames, repeatFrame(makeEncapFrame(t, testDUTMAC, MagicMAC2, gribiIPv4EntryVRF1112, testInnerDst), nh15)...)
		return buildPCAP(t, 65535, frames)
	}
	for _, bad := range []struct {
		name       string
		nh13, nh15 int
	}{
		{name: "18.75_to_81.25", nh13: 1875, nh15: 8125},
		{name: "20_to_80", nh13: 2000, nh15: 8000},
	} {
		if _, err := ValidatePortCapture(makeSplit(bad.nh13, bad.nh15), p4Check, filter, testTol); err == nil {
			t.Errorf("partialCumulativeStep2 %s passed unexpectedly, want tolerance failure", bad.name)
		}
	}
	for _, good := range []struct {
		name       string
		nh13, nh15 int
	}{
		{name: "25_to_75", nh13: 2500, nh15: 7500},
		{name: "24_to_76", nh13: 2400, nh15: 7600},
	} {
		if _, err := ValidatePortCapture(makeSplit(good.nh13, good.nh15), p4Check, filter, testTol); err != nil {
			t.Errorf("partialCumulativeStep2 %s failed unexpectedly: %v", good.name, err)
		}
	}

	// Verify partialCumulativeStep1 port2 rejects staying stuck at 1/64 (1.56%)
	// when 4/64 (6.25%) is expected.
	exp1, err := ResolveStepExpectation(step1, testATEPorts, testInnerDst, []string{"port3"}, DeviationOptions{})
	if err != nil {
		t.Fatalf("ResolveStepExpectation(step1): %v", err)
	}
	if _, err := ValidateTrafficDistribution([]uint64{0, 156, 0, 9844}, exp1.LoadBalancePercent, exp1.Tolerance); err == nil {
		t.Error("partialCumulativeStep1 port2 stuck at 1.56% passed unexpectedly, want failure")
	}
	if _, err := ValidateTrafficDistribution([]uint64{0, 625, 0, 9375}, exp1.LoadBalancePercent, exp1.Tolerance); err != nil {
		t.Errorf("partialCumulativeStep1 healthy split failed unexpectedly: %v", err)
	}
	// Verify cumulative down ports exclude port3 from idle capture checks in step 2.
	for _, cp := range exp2.CapturePorts {
		if cp == "port3" || cp == "port2" {
			t.Errorf("partialCumulativeStep2 CapturePorts unexpectedly includes down port %s", cp)
		}
	}
}

func TestFallbackLossAccounting(t *testing.T) {
	filter := CaptureFilter{IgnoreSrcMAC: testATEMAC, IgnorePeerIP: testPeerIP}

	// 940 matching unencap packets + 50 control-plane frames out of 1000 Tx = 6% loss.
	var frames [][]byte
	frames = append(frames, repeatFrame(makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst), 940)...)
	frames = append(frames, repeatFrame(makeARPFrame(t), 50)...)
	matched, err := ValidateUnencapPackets(buildPCAP(t, 65535, frames), "fallback-loss", testInnerDst, filter)
	if err != nil {
		t.Fatalf("ValidateUnencapPackets failed unexpectedly: %v", err)
	}
	if matched != 940 {
		t.Fatalf("matched = %d, want 940 (control-plane frames must be excluded)", matched)
	}
	if lossPct, err := ValidateFallbackLoss(1000, 0, matched, 2.99, 2.99); err == nil {
		t.Fatalf("6%% fallback loss with 50 control-plane frames passed unexpectedly (lossPct=%.2f%%)", lossPct)
	}

	// Excess Rx above maxExcessPct must fail.
	if _, err := ValidateFallbackLoss(1000, 300, 750, 2.99, 2.99); err == nil || !strings.Contains(err.Error(), "excess rx") {
		t.Fatalf("expected excess rx error, got %v", err)
	}

	// Healthy combined Rx (250 on port1 + 745 on ports 2-4 = 0.5% loss) must pass.
	if lossPct, err := ValidateFallbackLoss(1000, 745, 250, 2.99, 2.99); err != nil {
		t.Fatalf("healthy fallback burst failed unexpectedly: err=%v lossPct=%.2f%%", err, lossPct)
	}
}

func TestCheckNewGRIBIResults(t *testing.T) {
	wantAdd := fluent.OperationResult().
		WithIPv4Operation(gribiIPv4EntryDefVRF1 + "/" + maskLen32).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.InstalledInFIB).
		AsResult()

	// Result recorded before the flush (before startIdx) must not satisfy the post-flush check.
	priorResults := []*client.OpResult{wantAdd}
	if err := CheckNewGRIBIResults(priorResults, len(priorResults), []*client.OpResult{wantAdd}); err == nil {
		t.Fatal("stale pre-flush result satisfied CheckNewGRIBIResults, want error")
	}

	// FIB_FAILED after startIdx must fail even when wants is nil.
	fibFailed := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FIB_FAILED,
		Details: &client.OpDetailsResults{
			Type:       constants.Add,
			IPv4Prefix: gribiIPv4EntryDefVRF1 + "/" + maskLen32,
		},
	}
	if err := CheckNewGRIBIResults([]*client.OpResult{wantAdd, fibFailed}, 1, nil); err == nil || !strings.Contains(err.Error(), "failed gRIBI operation result") {
		t.Fatalf("FIB_FAILED after startIdx: got err=%v, want failure", err)
	}

	// FAILED after startIdx must fail even when wants is nil.
	aftFailed := fluent.OperationResult().
		WithIPv4Operation(gribiIPv4EntryDefVRF1 + "/" + maskLen32).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.ProgrammingFailed).
		AsResult()
	if err := CheckNewGRIBIResults([]*client.OpResult{wantAdd, aftFailed}, 1, nil); err == nil || !strings.Contains(err.Error(), "failed gRIBI operation result") {
		t.Fatalf("FAILED after startIdx: got err=%v, want failure", err)
	}

	// ServerError after startIdx must fail.
	serverErr := &client.OpResult{ServerError: "permission denied"}
	if err := CheckNewGRIBIResults([]*client.OpResult{wantAdd, serverErr}, 1, nil); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("ServerError after startIdx: got err=%v, want failure", err)
	}

	// Fresh InstalledInFIB after startIdx must pass.
	if err := CheckNewGRIBIResults([]*client.OpResult{wantAdd, wantAdd}, 1, []*client.OpResult{wantAdd}); err != nil {
		t.Fatalf("fresh post-flush result failed unexpectedly: %v", err)
	}
}

func TestIsTransientGRIBITimeout(t *testing.T) {
	okNH := fluent.OperationResult().
		WithNextHopOperation(11).
		WithOperationType(constants.Add).
		WithProgrammingResult(fluent.InstalledInFIB).
		AsResult()
	fibTimeout := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FIB_FAILED,
		ServerError:       "timeout",
	}
	fibTimeoutUpper := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FIB_FAILED,
		ServerError:       "FIB ACK Timeout",
	}
	fibNegAck := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FIB_FAILED,
		ServerError:       "negative ack from platform",
	}
	aftFailed := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FAILED,
		ServerError:       "timeout",
	}
	clientErr := &client.OpResult{
		ProgrammingResult: spb.AFTResult_FIB_FAILED,
		ServerError:       "timeout",
		ClientError:       "stream closed",
	}

	tests := []struct {
		desc       string
		awaitErr   error
		newResults []*client.OpResult
		want       bool
	}{
		{
			desc:       "server FIB_FAILED timeout only",
			newResults: []*client.OpResult{okNH, fibTimeout},
			want:       true,
		},
		{
			desc:       "server FIB_FAILED timeout case-insensitive",
			newResults: []*client.OpResult{fibTimeoutUpper},
			want:       true,
		},
		{
			desc:       "client deadline exceeded does not retry",
			awaitErr:   fmt.Errorf("await failed: %w", context.DeadlineExceeded),
			newResults: []*client.OpResult{okNH},
			want:       false,
		},
		{
			desc:       "client deadline exceeded with server FIB_FAILED timeout does not retry",
			awaitErr:   context.DeadlineExceeded,
			newResults: []*client.OpResult{fibTimeout},
			want:       false,
		},
		{
			desc:       "non-timeout FIB_FAILED negative ack fails immediately",
			newResults: []*client.OpResult{okNH, fibNegAck},
			want:       false,
		},
		{
			desc:       "mixed timeout and permanent FIB_FAILED fails immediately",
			newResults: []*client.OpResult{fibTimeout, fibNegAck},
			want:       false,
		},
		{
			desc:       "FAILED status does not retry even with timeout text",
			newResults: []*client.OpResult{aftFailed},
			want:       false,
		},
		{
			desc:       "ClientError does not retry",
			newResults: []*client.OpResult{clientErr},
			want:       false,
		},
		{
			desc:       "context canceled does not retry",
			awaitErr:   context.Canceled,
			newResults: []*client.OpResult{okNH},
			want:       false,
		},
		{
			desc:       "other await error does not retry",
			awaitErr:   errors.New("transport broken"),
			newResults: []*client.OpResult{fibTimeout},
			want:       false,
		},
		{
			desc:       "nil result does not retry",
			awaitErr:   context.DeadlineExceeded,
			newResults: []*client.OpResult{nil},
			want:       false,
		},
		{
			desc:       "all FIB_PROGRAMMED without await timeout does not retry",
			newResults: []*client.OpResult{okNH},
			want:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			if got := IsTransientGRIBITimeout(tc.awaitErr, tc.newResults); got != tc.want {
				t.Errorf("IsTransientGRIBITimeout() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidateIdlePort(t *testing.T) {
	filter := CaptureFilter{IgnoreSrcMAC: testATEMAC, IgnorePeerIP: testPeerIP}

	// Empty capture passes.
	if err := ValidateIdlePort(nil, "empty-idle", testInnerDst, filter); err != nil {
		t.Fatalf("empty idle capture failed unexpectedly: %v", err)
	}

	// Control-plane-only frames (ARP, BGP peer traffic, ignored ATE TX) pass.
	cpFrames := [][]byte{
		makeARPFrame(t),
		makeUnencapFrame(t, testDUTMAC, testATEMAC, "192.0.2.1", testPeerIP),
		makeUnencapFrame(t, testATEMAC, testDUTMAC, testInnerSrc, testInnerDst),
	}
	if err := ValidateIdlePort(buildPCAP(t, 65535, cpFrames), "cp-only-idle", testInnerDst, filter); err != nil {
		t.Fatalf("control-plane-only idle capture failed unexpectedly: %v", err)
	}

	// A single unencapsulated test packet fails.
	unencapLeak := append(append([][]byte(nil), cpFrames...), makeUnencapFrame(t, testDUTMAC, testATEMAC, testInnerSrc, testInnerDst))
	if err := ValidateIdlePort(buildPCAP(t, 65535, unencapLeak), "unencap-leak", testInnerDst, filter); err == nil || !strings.Contains(err.Error(), "1 unexpected unencapsulated") {
		t.Fatalf("idle port with 1 unencap test packet: got err=%v, want error", err)
	}

	// A single encapsulated test packet fails.
	encapLeak := append(append([][]byte(nil), cpFrames...), makeEncapFrame(t, testDUTMAC, MagicMAC1, gribiIPv4EntryVRF1111, testInnerDst))
	if err := ValidateIdlePort(buildPCAP(t, 65535, encapLeak), "encap-leak", testInnerDst, filter); err == nil || !strings.Contains(err.Error(), "unexpected IP-in-IP") {
		t.Fatalf("idle port with 1 encap test packet: got err=%v, want error", err)
	}
}

func TestMetricsSettled(t *testing.T) {
	prev := TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{100, 200, 300, 400}}
	tests := []struct {
		desc string
		cur  TrafficCounters
		want bool
	}{
		{"no change", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{100, 200, 300, 400}}, true},
		{"control-plane frames on port1 and port4", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{103, 200, 300, 401}}, true},
		{"control-plane frames at budget", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{105, 200, 300, 400}}, true},
		{"flow tx still moving", TrafficCounters{Tx: 1001, Rx: 1000, PortInFrames: []uint64{100, 200, 300, 400}}, false},
		{"flow rx still moving", TrafficCounters{Tx: 1000, Rx: 1010, PortInFrames: []uint64{100, 200, 300, 400}}, false},
		{"port1 fallback burst still draining", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{350, 200, 300, 400}}, false},
		{"counter went backwards", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{100, 199, 300, 400}}, false},
		{"port count changed", TrafficCounters{Tx: 1000, Rx: 1000, PortInFrames: []uint64{100, 200, 300}}, false},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			got, reason := MetricsSettled(prev, tc.cur, MaxControlPlaneFramesPerPoll)
			if got != tc.want {
				t.Errorf("MetricsSettled() = %v (%q), want %v", got, reason, tc.want)
			}
			if !got && reason == "" {
				t.Errorf("MetricsSettled() returned false without a reason")
			}
		})
	}
}

func TestQuickBaselineExpectation(t *testing.T) {
	ports := []string{"port1", "port2", "port3", "port4"}
	for _, layout := range []Layout{LayoutBaseline, LayoutPartialCumulative, LayoutPartialToBackup, LayoutBackupIndepA, LayoutBackupIndepB} {
		t.Run(string(layout), func(t *testing.T) {
			full, err := BaselineExpectation4Links(layout, ports, "198.51.100.1", true)
			if err != nil {
				t.Fatalf("BaselineExpectation4Links(%q): %v", layout, err)
			}
			quick, err := QuickBaselineExpectation(full, "port1")
			if err != nil {
				t.Fatalf("QuickBaselineExpectation(%q): %v", layout, err)
			}
			if diff := cmp.Diff([]string{"port1"}, quick.CapturePorts); diff != "" {
				t.Errorf("CapturePorts mismatch (-want +got):\n%s", diff)
			}
			if !quick.PortChecks["port1"].Idle {
				t.Errorf("port1 check is not idle: %+v", quick.PortChecks["port1"])
			}
			if diff := cmp.Diff(full.LoadBalancePercent, quick.LoadBalancePercent); diff != "" {
				t.Errorf("LoadBalancePercent mismatch (-want +got):\n%s", diff)
			}
			if len(quick.PortChecks) != 1 {
				t.Errorf("got %d port checks, want 1", len(quick.PortChecks))
			}
		})
	}
	if _, err := QuickBaselineExpectation(StepExpectation{PortChecks: map[string]PortCheck{"port1": {Unencap: true}}}, "port1"); err == nil {
		t.Errorf("QuickBaselineExpectation() with non-idle port1 check: got nil error, want error")
	}
}

func TestFlowPktCounters(t *testing.T) {
	u64 := func(v uint64) *uint64 { return &v }
	tests := []struct {
		desc   string
		out    *uint64
		in     *uint64
		wantTx uint64
		wantRx uint64
		wantOK bool
	}{
		{desc: "out=nil, in=nil", out: nil, in: nil, wantOK: false},
		{desc: "out=nil, in=5", out: nil, in: u64(5), wantOK: false},
		{desc: "out=100, in=nil", out: u64(100), in: nil, wantTx: 100, wantRx: 0, wantOK: true},
		{desc: "out=100, in=97", out: u64(100), in: u64(97), wantTx: 100, wantRx: 97, wantOK: true},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			gotTx, gotRx, gotOK := flowPktCounters(tc.out, tc.in)
			if gotTx != tc.wantTx || gotRx != tc.wantRx || gotOK != tc.wantOK {
				t.Errorf("flowPktCounters() = (%d, %d, %v), want (%d, %d, %v)", gotTx, gotRx, gotOK, tc.wantTx, tc.wantRx, tc.wantOK)
			}
		})
	}
}

func TestValidateMinInFrames(t *testing.T) {
	tests := []struct {
		desc       string
		tx         uint64
		inFrames   []uint64
		maxLossPct float64
		wantErr    bool
	}{
		{desc: "50% loss fails", tx: 7000, inFrames: []uint64{3500, 0, 0, 0}, maxLossPct: 2.99, wantErr: true},
		{desc: "4.3% loss fails", tx: 7000, inFrames: []uint64{6700, 0, 0, 0}, maxLossPct: 2.99, wantErr: true},
		{desc: "2.86% loss passes", tx: 7000, inFrames: []uint64{6800, 0, 0, 0}, maxLossPct: 2.99, wantErr: false},
		{desc: "split burst passes", tx: 7148, inFrames: []uint64{1765, 0, 5388, 0}, maxLossPct: 2.99, wantErr: false},
		{desc: "tx plus control-plane frames passes", tx: 7000, inFrames: []uint64{7006, 0, 0, 1}, maxLossPct: 2.99, wantErr: false},
		{desc: "zero tx fails", tx: 0, inFrames: []uint64{10, 0, 0, 0}, maxLossPct: 2.99, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			err := ValidateMinInFrames(tc.tx, tc.inFrames, tc.maxLossPct)
			if (err != nil) != tc.wantErr {
				t.Errorf("ValidateMinInFrames(%d, %v, %.2f) error = %v, wantErr %v", tc.tx, tc.inFrames, tc.maxLossPct, err, tc.wantErr)
			}
		})
	}
}
