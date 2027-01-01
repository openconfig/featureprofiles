// Copyright 2027 Google LLC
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
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

const (
	ttlTestSrcMAC     = "02:00:01:01:01:01"
	ttlTestDUTMAC     = "00:1a:11:00:00:01"
	ttlTestOuterSrc   = "198.51.100.111"
	ttlTestOuterSrc2  = "198.51.100.222"
	ttlTestOuterDst1  = "203.0.113.1"
	ttlTestOuterDst2  = "203.0.113.2"
	ttlTestInnerV4Src = "198.51.100.1"
	ttlTestInnerV4Dst = "198.51.100.8"
	ttlTestInnerV6Src = "2001:db8:1::1"
	ttlTestInnerV6Dst = "2001:db8:2::8"
)

type recordingTB struct {
	testing.TB
	errors []string
	fatals []string
	logs   []string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Logf(format string, args ...any) {
	r.logs = append(r.logs, fmt.Sprintf(format, args...))
}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func (r *recordingTB) Fatalf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.fatals = append(r.fatals, msg)
	panic(fatalSentinel{msg})
}

type fatalSentinel struct{ msg string }

func runExpectFatal(tb *recordingTB, fn func()) (panicked bool) {
	defer func() {
		if rec := recover(); rec != nil {
			if _, ok := rec.(fatalSentinel); ok {
				panicked = true
				return
			}
			panic(rec)
		}
	}()
	fn()
	return false
}

func makeTTLFrame4in4(t *testing.T, srcMAC, dstMAC, outerSrc, outerDst string, outerTTL uint8, innerDst string, innerTTL uint8, udpDst uint16, vlanID uint16) []byte {
	t.Helper()
	outer := &layers.IPv4{
		Version:  4,
		TTL:      outerTTL,
		Protocol: layers.IPProtocolIPv4,
		SrcIP:    net.ParseIP(outerSrc).To4(),
		DstIP:    net.ParseIP(outerDst).To4(),
	}
	inner := &layers.IPv4{
		Version:  4,
		TTL:      innerTTL,
		Protocol: layers.IPProtocolUDP,
		SrcIP:    net.ParseIP(ttlTestInnerV4Src).To4(),
		DstIP:    net.ParseIP(innerDst).To4(),
	}
	udp := &layers.UDP{SrcPort: 49152, DstPort: layers.UDPPort(udpDst)}
	if err := udp.SetNetworkLayerForChecksum(inner); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	ls := []gopacket.SerializableLayer{}
	if vlanID != 0 {
		ls = append(ls,
			&layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeDot1Q},
			&layers.Dot1Q{VLANIdentifier: vlanID, Type: layers.EthernetTypeIPv4},
		)
	} else {
		ls = append(ls, &layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4})
	}
	ls = append(ls, outer, inner, udp, gopacket.Payload([]byte("ttl-payload")))
	return serializePacket(t, ls...)
}

func makeTTLFrame6in4(t *testing.T, srcMAC, dstMAC, outerSrc, outerDst string, outerTTL uint8, innerDst string, innerHL uint8, udpDst uint16) []byte {
	t.Helper()
	outer := &layers.IPv4{
		Version:  4,
		TTL:      outerTTL,
		Protocol: layers.IPProtocolIPv6,
		SrcIP:    net.ParseIP(outerSrc).To4(),
		DstIP:    net.ParseIP(outerDst).To4(),
	}
	inner := &layers.IPv6{
		Version:    6,
		HopLimit:   innerHL,
		NextHeader: layers.IPProtocolUDP,
		SrcIP:      net.ParseIP(ttlTestInnerV6Src).To16(),
		DstIP:      net.ParseIP(innerDst).To16(),
	}
	udp := &layers.UDP{SrcPort: 49152, DstPort: layers.UDPPort(udpDst)}
	if err := udp.SetNetworkLayerForChecksum(inner); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t,
		&layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4},
		outer, inner, udp, gopacket.Payload([]byte("ttl-v6-payload")),
	)
}

func makeTTLFrameDecapV4(t *testing.T, srcMAC, dstMAC, dstIP string, ttl uint8, udpDst uint16) []byte {
	t.Helper()
	ip := &layers.IPv4{
		Version:  4,
		TTL:      ttl,
		Protocol: layers.IPProtocolUDP,
		SrcIP:    net.ParseIP(ttlTestInnerV4Src).To4(),
		DstIP:    net.ParseIP(dstIP).To4(),
	}
	udp := &layers.UDP{SrcPort: 49152, DstPort: layers.UDPPort(udpDst)}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t,
		&layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv4},
		ip, udp, gopacket.Payload([]byte("decap-v4")),
	)
}

func makeTTLFrameDecapV6(t *testing.T, srcMAC, dstMAC, dstIP string, hl uint8, udpDst uint16) []byte {
	t.Helper()
	ip := &layers.IPv6{
		Version:    6,
		HopLimit:   hl,
		NextHeader: layers.IPProtocolUDP,
		SrcIP:      net.ParseIP(ttlTestInnerV6Src).To16(),
		DstIP:      net.ParseIP(dstIP).To16(),
	}
	udp := &layers.UDP{SrcPort: 49152, DstPort: layers.UDPPort(udpDst)}
	if err := udp.SetNetworkLayerForChecksum(ip); err != nil {
		t.Fatalf("SetNetworkLayerForChecksum: %v", err)
	}
	return serializePacket(t,
		&layers.Ethernet{SrcMAC: mustMAC(t, srcMAC), DstMAC: mustMAC(t, dstMAC), EthernetType: layers.EthernetTypeIPv6},
		ip, udp, gopacket.Payload([]byte("decap-v6")),
	)
}

func TestValidateTTLPortCapture(t *testing.T) {
	t.Run("empty_pcap", func(t *testing.T) {
		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:     "port1",
			Expectations: []TTLFlowExpectation{{Name: "V4-50", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50000}},
		})
		if len(rec.errors) != 0 || res.TotalMatched != 0 || res.TotalMismatches != 0 {
			t.Fatalf("got matched=%d mismatches=%d errors=%v, want all zero", res.TotalMatched, res.TotalMismatches, rec.errors)
		}
	})

	t.Run("malformed_pcap", func(t *testing.T) {
		rec := &recordingTB{TB: t}
		ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port1",
			PCAPBytes: []byte{0x01, 0x02, 0x03},
		})
		if len(rec.errors) == 0 || !strings.Contains(rec.errors[0], "failed reading PCAP") {
			t.Fatalf("expected PCAP read error, got %v", rec.errors)
		}
	})

	t.Run("invalid_spec_ip_fatals", func(t *testing.T) {
		rec := &recordingTB{TB: t}
		if !runExpectFatal(rec, func() {
			ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
				PortName:     "port1",
				PCAPBytes:    buildPCAP(t, 65535, [][]byte{makeARPFrame(t)}),
				Expectations: []TTLFlowExpectation{{Name: "bad", InnerDstIP: "not-an-ip", UDPDstPort: 50000}},
			})
		}) {
			t.Fatal("expected Fatal on invalid InnerDstIP")
		}
	})

	t.Run("encap_4in4_and_6in4_with_vlan_and_relaxed_inner", func(t *testing.T) {
		buckets := []TTLBucket{
			{Name: "NH#11", OuterDstIP: ttlTestOuterDst1, DstMAC: strings.ToUpper(MagicMAC1), WantWeight: 0.5},
			{Name: "NH#15", OuterDstIP: ttlTestOuterDst2, DstMAC: MagicMAC2, WantWeight: 0.5},
		}
		frames := [][]byte{
			makeARPFrame(t),
			// 4in4 with inner decremented (49), VLAN-tagged, uppercase MAC in bucket spec.
			makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 49, 50000, 100),
			// 4in4 with inner preserved (50).
			makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC2, ttlTestOuterSrc, ttlTestOuterDst2, 49, ttlTestInnerV4Dst, 50, 50000, 0),
			// 6in4 with inner HopLimit preserved (100) for transit 10a.
			makeTTLFrame6in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV6Dst, 100, 50012),
			// 6in4 with inner HopLimit copied (49) for transit 10a.
			makeTTLFrame6in4(t, ttlTestDUTMAC, MagicMAC2, ttlTestOuterSrc, ttlTestOuterDst2, 49, ttlTestInnerV6Dst, 49, 50012),
			// Unrelated UDP dst port must be skipped.
			makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 64, ttlTestInnerV4Dst, 64, 59999, 0),
		}
		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port2",
			PCAPBytes: buildPCAPNG(t, frames),
			Expectations: []TTLFlowExpectation{
				{
					Name: "V4-50", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50000,
					ExpectEncap: true, OuterSrcIP: ttlTestOuterSrc, OuterProtocol: layers.IPProtocolIPv4,
					AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{49},
					CheckInnerTTL: true, AllowedInnerTTLs: []uint8{49, 50},
				},
				{
					Name: "Transit-6in4-A", InnerDstIP: ttlTestInnerV6Dst, IsIPv6: true, UDPDstPort: 50012,
					ExpectEncap: true, OuterSrcIP: ttlTestOuterSrc, OuterProtocol: layers.IPProtocolIPv6,
					AllowedBuckets: buckets, CheckOuterTTL: true, AllowedOuterTTLs: []uint8{49},
					CheckInnerTTL: true, AllowedInnerTTLs: []uint8{49, 100},
				},
			},
		})
		if len(rec.errors) != 0 || res.TotalMatched != 4 || res.MatchedByBucket["NH#11"] != 2 || res.MatchedByBucket["NH#15"] != 2 || res.TotalSkipped != 2 {
			t.Fatalf("unexpected result: matched=%d skipped=%d buckets=%v errors=%v", res.TotalMatched, res.TotalSkipped, res.MatchedByBucket, rec.errors)
		}
	})

	t.Run("encap_mismatches_and_cap", func(t *testing.T) {
		badOuterTTL := makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 63, ttlTestInnerV4Dst, 50, 50000, 0)
		badInnerTTL := makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 48, 50000, 0)
		badOuterSrc := makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc2, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 49, 50000, 0)
		badBucket := makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC2, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 49, 50000, 0)
		unencap := makeTTLFrameDecapV4(t, ttlTestDUTMAC, MagicMAC1, ttlTestInnerV4Dst, 49, 50000)

		frames := append(repeatFrame(badOuterTTL, 12), badInnerTTL, badOuterSrc, badBucket, unencap)
		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port4",
			PCAPBytes: buildPCAP(t, 65535, frames),
			Expectations: []TTLFlowExpectation{{
				Name: "V4-50", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50000,
				ExpectEncap: true, OuterSrcIP: ttlTestOuterSrc, OuterProtocol: layers.IPProtocolIPv4,
				AllowedBuckets: []TTLBucket{{Name: "NH#14", OuterDstIP: ttlTestOuterDst1, DstMAC: MagicMAC1}},
				CheckOuterTTL:  true, AllowedOuterTTLs: []uint8{49},
				CheckInnerTTL: true, AllowedInnerTTLs: []uint8{49, 50},
			}},
		})
		if res.TotalMismatches != 16 || len(res.Mismatches) != 10 {
			t.Fatalf("got TotalMismatches=%d len(Mismatches)=%d, want 16 and 10", res.TotalMismatches, len(res.Mismatches))
		}
		if len(rec.errors) != 11 || !strings.Contains(rec.errors[10], "6 additional mismatches omitted") {
			t.Fatalf("expected 10 errors + omitted summary, got %d: %v", len(rec.errors), rec.errors)
		}
	})

	t.Run("decap_ignores_tx_echo_before_forbidden_outer_dst", func(t *testing.T) {
		// TX echo on port-1 carries the forbidden outer tunnel dst (203.0.113.1),
		// but must be ignored first because eth.src == ATE port-1 MAC.
		txEcho := makeTTLFrame4in4(t, strings.ToUpper(ttlTestSrcMAC), ttlTestDUTMAC, ttlTestOuterSrc, ttlTestOuterDst1, 50, ttlTestInnerV4Dst, 100, 50010, 0)
		rxDecapV4 := makeTTLFrameDecapV4(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestInnerV4Dst, 49, 50010)
		rxDecapV6 := makeTTLFrameDecapV6(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestInnerV6Dst, 199, 50013)

		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:     "port1",
			IgnoreSrcMAC: ttlTestSrcMAC,
			PCAPBytes:    buildPCAP(t, 65535, [][]byte{txEcho, rxDecapV4, rxDecapV6}),
			Expectations: []TTLFlowExpectation{
				{Name: "T4A", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50010, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{49}, ForbiddenOuterDstIPs: []string{ttlTestOuterDst1}},
				{Name: "T6B", InnerDstIP: ttlTestInnerV6Dst, IsIPv6: true, UDPDstPort: 50013, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{199}, ForbiddenOuterDstIPs: []string{ttlTestOuterDst1}},
			},
		})
		if len(rec.errors) != 0 || res.TotalMatched != 2 || res.TotalSkipped != 1 {
			t.Fatalf("got matched=%d skipped=%d errors=%v, want 2/1/none", res.TotalMatched, res.TotalSkipped, rec.errors)
		}
	})

	t.Run("decap_rejects_residual_encap_and_wrong_ttl", func(t *testing.T) {
		forbidden := makeTTLFrame4in4(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 100, 50010, 0)
		unexpectedEncap := makeTTLFrame4in4(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestOuterSrc, ttlTestOuterDst2, 49, ttlTestInnerV4Dst, 49, 50010, 0)
		wrongTTL := makeTTLFrameDecapV4(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestInnerV4Dst, 99, 50010)
		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port1",
			PCAPBytes: buildPCAP(t, 65535, [][]byte{forbidden, unexpectedEncap, wrongTTL}),
			Expectations: []TTLFlowExpectation{
				{Name: "T4A", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50010, CheckInnerTTL: true, AllowedInnerTTLs: []uint8{49}, ForbiddenOuterDstIPs: []string{ttlTestOuterDst1}},
			},
		})
		if res.TotalMismatches != 3 {
			t.Fatalf("got %d mismatches (%v), want 3", res.TotalMismatches, res.Mismatches)
		}
	})

	t.Run("ignore_encap_catches_both_leaks", func(t *testing.T) {
		encapLeak := makeTTLFrame4in4(t, ttlTestDUTMAC, MagicMAC1, ttlTestOuterSrc, ttlTestOuterDst1, 49, ttlTestInnerV4Dst, 49, 50000, 0)
		decapLeak := makeTTLFrameDecapV6(t, ttlTestDUTMAC, ttlTestSrcMAC, ttlTestInnerV6Dst, 49, 50002)
		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port3",
			PCAPBytes: buildPCAP(t, 65535, [][]byte{encapLeak, decapLeak}),
			Expectations: []TTLFlowExpectation{
				{Name: "V4-50", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50000, IgnoreEncap: true},
				{Name: "V6-50", InnerDstIP: ttlTestInnerV6Dst, IsIPv6: true, UDPDstPort: 50002, IgnoreEncap: true},
			},
		})
		if res.TotalMatched != 2 || res.TotalMismatches != 0 || len(rec.errors) != 0 {
			t.Fatalf("got matched=%d mismatches=%d errors=%v, want 2/0/none", res.TotalMatched, res.TotalMismatches, rec.errors)
		}
	})

	t.Run("extra_nested_ip_layer_checks_inner_dst", func(t *testing.T) {
		outer := &layers.IPv4{Version: 4, TTL: 49, Protocol: layers.IPProtocolIPv4, SrcIP: net.ParseIP(ttlTestOuterSrc).To4(), DstIP: net.ParseIP(ttlTestOuterDst1).To4()}
		mid := &layers.IPv4{Version: 4, TTL: 49, Protocol: layers.IPProtocolIPv4, SrcIP: net.ParseIP(ttlTestOuterSrc2).To4(), DstIP: net.ParseIP(ttlTestOuterDst2).To4()}
		makeTriple := func(innerDst string) []byte {
			inner := &layers.IPv4{Version: 4, TTL: 50, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(ttlTestInnerV4Src).To4(), DstIP: net.ParseIP(innerDst).To4()}
			udp := &layers.UDP{SrcPort: 49152, DstPort: 50000}
			if err := udp.SetNetworkLayerForChecksum(inner); err != nil {
				t.Fatalf("SetNetworkLayerForChecksum: %v", err)
			}
			return serializePacket(t,
				&layers.Ethernet{SrcMAC: mustMAC(t, ttlTestDUTMAC), DstMAC: mustMAC(t, MagicMAC1), EthernetType: layers.EthernetTypeIPv4},
				outer, mid, inner, udp, gopacket.Payload([]byte("triple")),
			)
		}
		// Outer IPv6 wrapping inner IPv4 targeting the test flow.
		v6Outer := &layers.IPv6{Version: 6, HopLimit: 49, NextHeader: layers.IPProtocolIPv4, SrcIP: net.ParseIP(ttlTestInnerV6Src).To16(), DstIP: net.ParseIP(ttlTestInnerV6Dst).To16()}
		v4Inner := &layers.IPv4{Version: 4, TTL: 50, Protocol: layers.IPProtocolUDP, SrcIP: net.ParseIP(ttlTestInnerV4Src).To4(), DstIP: net.ParseIP(ttlTestInnerV4Dst).To4()}
		udp4 := &layers.UDP{SrcPort: 49152, DstPort: 50000}
		if err := udp4.SetNetworkLayerForChecksum(v4Inner); err != nil {
			t.Fatalf("SetNetworkLayerForChecksum: %v", err)
		}
		v4in6 := serializePacket(t,
			&layers.Ethernet{SrcMAC: mustMAC(t, ttlTestDUTMAC), DstMAC: mustMAC(t, MagicMAC1), EthernetType: layers.EthernetTypeIPv6},
			v6Outer, v4Inner, udp4, gopacket.Payload([]byte("4in6")),
		)

		matchingTriple := makeTriple(ttlTestInnerV4Dst)
		unrelatedTriple := makeTriple("192.0.2.99")

		rec := &recordingTB{TB: t}
		res := ValidateTTLPortCapture(rec, TTLPortCaptureSpec{
			PortName:  "port4",
			PCAPBytes: buildPCAP(t, 65535, [][]byte{matchingTriple, unrelatedTriple, v4in6}),
			Expectations: []TTLFlowExpectation{
				{Name: "V4-50", InnerDstIP: ttlTestInnerV4Dst, UDPDstPort: 50000, ExpectEncap: true},
			},
		})
		if res.TotalMatched != 2 || res.TotalMismatches != 2 || res.TotalSkipped != 1 {
			t.Fatalf("got matched=%d mismatches=%d skipped=%d (%v), want 2/2/1", res.TotalMatched, res.TotalMismatches, res.TotalSkipped, res.Mismatches)
		}
	})
}

func TestValidateTTLBucketShares(t *testing.T) {
	t.Run("zero_total_errors", func(t *testing.T) {
		rec := &recordingTB{TB: t}
		ValidateTTLBucketShares(rec, "port4", []TTLBucket{{Name: "NH#14", WantWeight: 0.25}}, &TTLPortCaptureResult{MatchedByBucket: map[string]uint64{}}, 0.05)
		if len(rec.errors) != 1 {
			t.Fatalf("expected 1 error, got %v", rec.errors)
		}
	})

	t.Run("valid_25_75_and_ignores_zero_weight", func(t *testing.T) {
		rec := &recordingTB{TB: t}
		buckets := []TTLBucket{
			{Name: "NH#14", WantWeight: 0.25},
			{Name: "NH#16", WantWeight: 0.75},
			{Name: "unweighted", WantWeight: 0},
		}
		res := &TTLPortCaptureResult{MatchedByBucket: map[string]uint64{"NH#14": 1500, "NH#16": 4500}}
		ValidateTTLBucketShares(rec, "port4", buckets, res, 0.05)
		if len(rec.errors) != 0 {
			t.Fatalf("unexpected errors: %v", rec.errors)
		}
	})

	t.Run("fails_relative_band_on_small_bucket", func(t *testing.T) {
		// 1/16 = 0.0625; got 15/1000 = 0.015 is within +/-0.05 abs tol,
		// but below 0.5 * 0.0625 = 0.03125 relative floor.
		rec := &recordingTB{TB: t}
		buckets := []TTLBucket{
			{Name: "NH#11", WantWeight: 1.0 / 16.0},
			{Name: "NH#12", WantWeight: 3.0 / 16.0},
			{Name: "NH#13", WantWeight: 12.0 / 16.0},
		}
		res := &TTLPortCaptureResult{MatchedByBucket: map[string]uint64{"NH#11": 15, "NH#12": 200, "NH#13": 785}}
		ValidateTTLBucketShares(rec, "port2", buckets, res, 0.05)
		if len(rec.errors) != 1 || !strings.Contains(rec.errors[0], "NH#11") {
			t.Fatalf("expected NH#11 relative-band error, got %v", rec.errors)
		}
	})
}
