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
	"fmt"
	"math"
	"net/netip"
	"strings"
	"testing"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
)

// TTLBucket identifies an allowed (outerDstIP, dstMAC) bucket on an egress port.
type TTLBucket struct {
	Name       string
	OuterDstIP string
	DstMAC     string
	// WantWeight is the expected fraction of matched packets on this port (0 disables share check).
	WantWeight float64
}

// TTLFlowExpectation defines the expected packet headers and TTL/Hop Limit rules
// for one dual-stack FRR TTL test flow identified by inner destination IP and UDP dst port.
type TTLFlowExpectation struct {
	Name       string
	InnerDstIP string
	IsIPv6     bool
	UDPDstPort uint16

	// ExpectEncap requires an IP-in-IP outer IPv4 header when true, or a single
	// decapsulated IP header when false. Ignored when IgnoreEncap is true.
	ExpectEncap bool
	// IgnoreEncap counts any matching test flow packet regardless of encapsulation
	// state (used on zero-leak ports so leaked encapsulated packets are caught).
	IgnoreEncap bool

	OuterSrcIP     string
	OuterProtocol  layers.IPProtocol
	AllowedBuckets []TTLBucket

	CheckOuterTTL    bool
	AllowedOuterTTLs []uint8
	CheckInnerTTL    bool
	AllowedInnerTTLs []uint8

	ForbiddenOuterDstIPs []string
}

// TTLPortCaptureSpec pairs one port's raw PCAP/PCAPNG bytes with its expected flows.
type TTLPortCaptureSpec struct {
	PortName     string
	PCAPBytes    []byte
	IgnoreSrcMAC string
	Expectations []TTLFlowExpectation
}

// TTLPortCaptureResult records per-flow and per-bucket packet counts and mismatches.
type TTLPortCaptureResult struct {
	MatchedByFlow       map[string]uint64
	MatchedByBucket     map[string]uint64
	MatchedByFlowBucket map[string]map[string]uint64
	TotalMatched        uint64
	TotalSkipped        uint64
	TotalMismatches     uint64
	Mismatches          []string
}

// containsUint8 reports whether vals contains target.
func containsUint8(vals []uint8, target uint8) bool {
	for _, v := range vals {
		if v == target {
			return true
		}
	}
	return false
}

// ValidateTTLPortCapture inspects every packet in spec.PCAPBytes in memory via
// pcapgo (reusing forEachPacket and isIgnoredSrcMAC from base.go, writing no
// temporary files) and validates every matching packet against spec.Expectations.
func ValidateTTLPortCapture(t testing.TB, spec TTLPortCaptureSpec) *TTLPortCaptureResult {
	t.Helper()
	res := &TTLPortCaptureResult{
		MatchedByFlow:       make(map[string]uint64, len(spec.Expectations)),
		MatchedByBucket:     make(map[string]uint64),
		MatchedByFlowBucket: make(map[string]map[string]uint64, len(spec.Expectations)),
	}
	for _, exp := range spec.Expectations {
		res.MatchedByFlow[exp.Name] = 0
		res.MatchedByFlowBucket[exp.Name] = make(map[string]uint64)
		for _, b := range exp.AllowedBuckets {
			res.MatchedByBucket[b.Name] = 0
		}
	}
	if len(spec.PCAPBytes) == 0 {
		return res
	}

	type parsedBucket struct {
		name     string
		outerDst netip.Addr
		dstMAC   string
	}
	type parsedExp struct {
		exp      TTLFlowExpectation
		innerDst netip.Addr
		outerSrc netip.Addr
		buckets  []parsedBucket
	}

	parsed := make([]parsedExp, 0, len(spec.Expectations))
	allForbidden := make(map[netip.Addr]bool)
	for _, exp := range spec.Expectations {
		inAddr, err := netip.ParseAddr(exp.InnerDstIP)
		if err != nil {
			t.Fatalf("Port %s flow %s: invalid InnerDstIP %q: %v", spec.PortName, exp.Name, exp.InnerDstIP, err)
		}
		pe := parsedExp{exp: exp, innerDst: inAddr}
		if exp.ExpectEncap && !exp.IgnoreEncap {
			if exp.OuterSrcIP != "" {
				pe.outerSrc, err = netip.ParseAddr(exp.OuterSrcIP)
				if err != nil {
					t.Fatalf("Port %s flow %s: invalid OuterSrcIP %q: %v", spec.PortName, exp.Name, exp.OuterSrcIP, err)
				}
			}
			for _, b := range exp.AllowedBuckets {
				pb := parsedBucket{name: b.Name, dstMAC: strings.ToLower(b.DstMAC)}
				if b.OuterDstIP != "" {
					pb.outerDst, err = netip.ParseAddr(b.OuterDstIP)
					if err != nil {
						t.Fatalf("Port %s flow %s bucket %s: invalid OuterDstIP %q: %v", spec.PortName, exp.Name, b.Name, b.OuterDstIP, err)
					}
				}
				pe.buckets = append(pe.buckets, pb)
			}
		}
		for _, fip := range exp.ForbiddenOuterDstIPs {
			fa, err := netip.ParseAddr(fip)
			if err != nil {
				t.Fatalf("Port %s flow %s: invalid ForbiddenOuterDstIP %q: %v", spec.PortName, exp.Name, fip, err)
			}
			allForbidden[fa] = true
		}
		parsed = append(parsed, pe)
	}

	const maxLoggedMismatches = 10
	recordMismatch := func(msg string) {
		res.TotalMismatches++
		if len(res.Mismatches) < maxLoggedMismatches {
			res.Mismatches = append(res.Mismatches, msg)
		}
	}

	var pktIdx uint64
	err := forEachPacket(spec.PCAPBytes, func(pkt gopacket.Packet) {
		pktIdx++
		if pkt == nil || isIgnoredSrcMAC(pkt, spec.IgnoreSrcMAC) {
			res.TotalSkipped++
			return
		}

		var dstMAC string
		if eth, ok := pkt.Layer(layers.LayerTypeEthernet).(*layers.Ethernet); ok && eth != nil {
			dstMAC = strings.ToLower(eth.DstMAC.String())
		}

		var (
			outerV4      *layers.IPv4
			innerV4      *layers.IPv4
			singleV6     *layers.IPv6
			innerV6      *layers.IPv6
			udp          *layers.UDP
			extraIPLayer bool
			lastIPDst    netip.Addr
			lastIPIsV6   bool
			hasLastIP    bool
		)
		recordLayers := func(ls []gopacket.Layer) {
			for _, layer := range ls {
				switch l := layer.(type) {
				case *layers.IPv4:
					if dst, ok := netip.AddrFromSlice(l.DstIP); ok {
						lastIPDst, lastIPIsV6, hasLastIP = dst, false, true
					}
					if outerV4 == nil && singleV6 == nil {
						outerV4 = l
					} else if outerV4 != nil && innerV4 == nil && innerV6 == nil {
						innerV4 = l
					} else {
						extraIPLayer = true
					}
				case *layers.IPv6:
					if dst, ok := netip.AddrFromSlice(l.DstIP); ok {
						lastIPDst, lastIPIsV6, hasLastIP = dst, true, true
					}
					if outerV4 == nil && singleV6 == nil {
						singleV6 = l
					} else if outerV4 != nil && innerV4 == nil && innerV6 == nil {
						innerV6 = l
					} else {
						extraIPLayer = true
					}
				case *layers.UDP:
					udp = l
				}
			}
		}
		recordLayers(pkt.Layers())

		if outerV4 != nil && innerV4 == nil && innerV6 == nil &&
			(outerV4.Protocol == layers.IPProtocolIPv4 || outerV4.Protocol == layers.IPProtocolIPv6) {
			nextType := layers.LayerTypeIPv4
			if outerV4.Protocol == layers.IPProtocolIPv6 {
				nextType = layers.LayerTypeIPv6
			}
			innerPkt := gopacket.NewPacket(outerV4.Payload, nextType, gopacket.Default)
			recordLayers(innerPkt.Layers())
		}

		if outerV4 != nil && len(allForbidden) > 0 {
			if outDst, ok := netip.AddrFromSlice(outerV4.DstIP); ok && allForbidden[outDst] {
				recordMismatch(fmt.Sprintf("pkt#%d: unexpected residual outer IPv4 dst %s (proto=%d, ttl=%d)",
					pktIdx, outDst, outerV4.Protocol, outerV4.TTL))
				res.TotalMatched++
				return
			}
		}

		if udp == nil {
			res.TotalSkipped++
			return
		}
		udpDst := uint16(udp.DstPort)
		if extraIPLayer {
			for _, pe := range parsed {
				if pe.exp.UDPDstPort != udpDst {
					continue
				}
				if hasLastIP && (pe.exp.IsIPv6 != lastIPIsV6 || pe.innerDst != lastIPDst) {
					continue
				}
				res.MatchedByFlow[pe.exp.Name]++
				res.TotalMatched++
				if !pe.exp.IgnoreEncap {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: unexpected extra/nested IP layer", pktIdx, pe.exp.Name))
				}
				return
			}
			res.TotalSkipped++
			return
		}

		isEncap := outerV4 != nil && (innerV4 != nil || innerV6 != nil ||
			outerV4.Protocol == layers.IPProtocolIPv4 || outerV4.Protocol == layers.IPProtocolIPv6)

		var (
			payloadDst  netip.Addr
			payloadIsV6 bool
			payloadTTL  uint8
			hasPayload  bool
		)
		if isEncap {
			if innerV4 != nil {
				payloadDst, hasPayload = netip.AddrFromSlice(innerV4.DstIP)
				payloadTTL = innerV4.TTL
			} else if innerV6 != nil {
				payloadDst, hasPayload = netip.AddrFromSlice(innerV6.DstIP)
				payloadIsV6 = true
				payloadTTL = innerV6.HopLimit
			}
		} else if outerV4 != nil {
			payloadDst, hasPayload = netip.AddrFromSlice(outerV4.DstIP)
			payloadTTL = outerV4.TTL
		} else if singleV6 != nil {
			payloadDst, hasPayload = netip.AddrFromSlice(singleV6.DstIP)
			payloadIsV6 = true
			payloadTTL = singleV6.HopLimit
		}
		if !hasPayload {
			res.TotalSkipped++
			return
		}

		for _, pe := range parsed {
			if pe.exp.UDPDstPort != udpDst || pe.exp.IsIPv6 != payloadIsV6 || pe.innerDst != payloadDst {
				continue
			}
			res.MatchedByFlow[pe.exp.Name]++
			res.TotalMatched++

			if pe.exp.IgnoreEncap {
				return
			}
			if pe.exp.ExpectEncap {
				if !isEncap || outerV4 == nil {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: expected IP-in-IP encap, got unencapsulated dst=%s ttl=%d",
						pktIdx, pe.exp.Name, payloadDst, payloadTTL))
					return
				}
				if pe.exp.OuterProtocol != 0 && outerV4.Protocol != pe.exp.OuterProtocol {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: outer proto got %d, want %d",
						pktIdx, pe.exp.Name, outerV4.Protocol, pe.exp.OuterProtocol))
				}
				if pe.outerSrc.IsValid() {
					gotSrc, _ := netip.AddrFromSlice(outerV4.SrcIP)
					if gotSrc != pe.outerSrc {
						recordMismatch(fmt.Sprintf("pkt#%d flow %s: outer src got %s, want %s",
							pktIdx, pe.exp.Name, gotSrc, pe.outerSrc))
					}
				}
				if len(pe.buckets) > 0 {
					gotDst, _ := netip.AddrFromSlice(outerV4.DstIP)
					matchedBucket := ""
					for _, b := range pe.buckets {
						if (!b.outerDst.IsValid() || gotDst == b.outerDst) && (b.dstMAC == "" || dstMAC == b.dstMAC) {
							matchedBucket = b.name
							break
						}
					}
					if matchedBucket == "" {
						recordMismatch(fmt.Sprintf("pkt#%d flow %s: unexpected (outerDst=%s, dstMAC=%s)",
							pktIdx, pe.exp.Name, gotDst, dstMAC))
					} else {
						res.MatchedByBucket[matchedBucket]++
						res.MatchedByFlowBucket[pe.exp.Name][matchedBucket]++
					}
				}
				if pe.exp.CheckOuterTTL && !containsUint8(pe.exp.AllowedOuterTTLs, outerV4.TTL) {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: outer TTL got %d, want one of %v",
						pktIdx, pe.exp.Name, outerV4.TTL, pe.exp.AllowedOuterTTLs))
				}
				if pe.exp.CheckInnerTTL && !containsUint8(pe.exp.AllowedInnerTTLs, payloadTTL) {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: inner TTL/HL got %d, want one of %v",
						pktIdx, pe.exp.Name, payloadTTL, pe.exp.AllowedInnerTTLs))
				}
			} else {
				if isEncap {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: expected decapsulated packet, got outer dst=%s proto=%d ttl=%d",
						pktIdx, pe.exp.Name, outerV4.DstIP, outerV4.Protocol, outerV4.TTL))
					return
				}
				if pe.exp.CheckInnerTTL && !containsUint8(pe.exp.AllowedInnerTTLs, payloadTTL) {
					recordMismatch(fmt.Sprintf("pkt#%d flow %s: decapsulated TTL/HL got %d, want one of %v",
						pktIdx, pe.exp.Name, payloadTTL, pe.exp.AllowedInnerTTLs))
				}
			}
			return
		}
		res.TotalSkipped++
	})
	if err != nil {
		t.Errorf("Port %s: failed reading PCAP capture (%d bytes): %v", spec.PortName, len(spec.PCAPBytes), err)
	}
	for _, m := range res.Mismatches {
		t.Errorf("Port %s PCAP validation failure: %s", spec.PortName, m)
	}
	if res.TotalMismatches > uint64(len(res.Mismatches)) {
		t.Errorf("Port %s PCAP validation: %d additional mismatches omitted", spec.PortName, res.TotalMismatches-uint64(len(res.Mismatches)))
	}
	return res
}

// ValidateTTLBucketShares checks aggregate intra-port bucket ratios against WantWeight
// using both absolute tolerance tol and the baseline 0.5x-2.0x active-weight band.
func ValidateTTLBucketShares(t testing.TB, portName string, buckets []TTLBucket, res *TTLPortCaptureResult, tol float64) {
	t.Helper()
	var total uint64
	for _, b := range buckets {
		total += res.MatchedByBucket[b.Name]
	}
	if total == 0 {
		t.Errorf("Port %s: 0 matched packets across intra-port buckets", portName)
		return
	}
	for _, b := range buckets {
		if b.WantWeight <= 0 {
			continue
		}
		cnt := res.MatchedByBucket[b.Name]
		got := float64(cnt) / float64(total)
		minRel := b.WantWeight * minActiveWeightFactor
		maxRel := math.Min(1.0, b.WantWeight*maxActiveWeightFactor)
		t.Logf("Port %s bucket %s: %d/%d (%.4f, want %.4f +/- %.2f, rel [%.4f, %.4f])",
			portName, b.Name, cnt, total, got, b.WantWeight, tol, minRel, maxRel)
		if math.Abs(got-b.WantWeight) > tol || got < minRel || got > maxRel {
			t.Errorf("Port %s bucket %s share got %.4f (%d/%d), want %.4f +/- %.2f and in [%.4f, %.4f]",
				portName, b.Name, got, cnt, total, b.WantWeight, tol, minRel, maxRel)
		}
	}
}
