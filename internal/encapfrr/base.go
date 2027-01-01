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

// Package encapfrr contains 4-link topology layouts, gRIBI AFT baseline
// programming, table-driven FRR scenarios, and in-memory PCAP and counter
// validators for gRIBI IP-in-IP encapsulation Fast Reroute (FRR) tests.
package encapfrr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gribi/v1/proto/service"
	gribiclient "github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/constants"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

const (
	plenIPv4Sec = 29

	// MagicMAC1 is the first per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC1 = "02:00:00:00:00:01"
	// MagicMAC2 is the second per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC2 = "02:00:00:00:00:02"
	// MagicMAC3 is the third per-port synthetic destination MAC used by 4-link FRR tests.
	MagicMAC3 = "02:00:00:00:00:03"

	// MaxIdlePortRatio caps the share of total received frames allowed on a port
	// whose expected traffic weight is 0. This leaves headroom for background
	// control-plane frames (IS-IS, BGP, ARP, LLDP) while catching data-plane
	// leaks that the broader wECMP tolerance would otherwise mask.
	MaxIdlePortRatio = 0.03

	// minActiveWeightFactor and maxActiveWeightFactor bound every active weight
	// (want > 0) proportionally so an absolute tolerance (such as +/-0.20)
	// cannot mask a failed rebalance on small or medium ECMP shares (for
	// example, port2 staying at 1/64 instead of rising to 4/64, port3 staying
	// at 4/64 instead of rising to 16/64 when NHG#12 leaks to Tunnel 2, or a
	// 20% bucket starving near 0%) while tolerating hardware hash skew on small
	// packet samples.
	minActiveWeightFactor = 0.5
	maxActiveWeightFactor = 2.0

	// maxUserLoopbackSubif excludes kernel-internal loopback subinterfaces such
	// as Junos lo0.16384.
	maxUserLoopbackSubif = 16384

	// minPCAPSnaplen raises small or zero snaplen values reported in some OTG
	// PCAP headers so pcapgo does not reject full-length captured frames.
	minPCAPSnaplen = 1 << 18

	// maxEncapInspectionDepth bounds nested IP-in-IP peeling when checking for
	// double-encapsulated or unexpected encapsulated packets.
	maxEncapInspectionDepth = 4

	// counterLookupRetryDelay spaces bounded retries in ReadTrafficCounters
	// when a transient OTG gNMI lookup returns no value.
	counterLookupRetryDelay = 200 * time.Millisecond

	// GRIBIAwaitTimeout bounds how long each gRIBI Modify batch waits for FIB
	// ACKs. Multi-entry batches right after a flush can take ~2 minutes on
	// some platforms.
	GRIBIAwaitTimeout = 3 * time.Minute

	// postFlushAFTWaitTimeout bounds how long FlushAllAndWait polls OpenConfig
	// AFT telemetry for flushed base DEFAULT-VRF prefixes to be withdrawn.
	postFlushAFTWaitTimeout = 15 * time.Second

	// postFlushPollInterval spaces AFT withdrawal lookups after a gRIBI flush.
	postFlushPollInterval = 500 * time.Millisecond

	// postFlushFIBSettleDelay gives asynchronous hardware FIB teardown a brief
	// window after AFT withdrawal before reusing the same NH/NHG IDs.
	postFlushFIBSettleDelay = 3 * time.Second

	// postFlushRetrySettleDelay adds extra drain time before retrying base
	// NH/NHG programming after a transient post-flush timeout.
	postFlushRetrySettleDelay = 5 * time.Second

	// maxBaseProgramAttempts bounds how many times ConfigureBaseGribiRoutes4Links
	// attempts programming on a transient post-flush timeout. Non-timeout errors
	// fail immediately on attempt 1.
	maxBaseProgramAttempts = 2

	maskLen32             = "32"
	gribiIPv4EntryDefVRF1 = "192.0.2.101"
	gribiIPv4EntryDefVRF2 = "192.0.2.102"
	gribiIPv4EntryDefVRF3 = "192.0.2.103"
	gribiIPv4EntryDefVRF4 = "192.0.2.104"
	gribiIPv4EntryDefVRF5 = "192.0.2.105"
	gribiIPv4EntryVRF1111 = "203.0.113.1"
	gribiIPv4EntryVRF1112 = "203.0.113.2"
	gribiIPv4EntryVRF2221 = "203.0.113.100"
	gribiIPv4EntryVRF2222 = "203.0.113.101"
	gribiIPv4EntryVRF2225 = "203.0.113.102"
	noMatchEncapDest      = "20.0.0.1"
)

// Layout identifies a next-hop-to-port assignment on TESTBED_DUT_ATE_4LINKS.
type Layout string

const (
	// LayoutBaseline assigns NH#11..13 to port2, NH#15 to port3, and backups
	// NH#14 and NH#16 to port4.
	LayoutBaseline Layout = "baseline"
	// LayoutPartialCumulative places the three T1 primary next-hops on three
	// separate egress ports (NH#11 on port2, NH#12 on port3, NH#13 on port4)
	// alongside NH#14 and NH#15 on port4 and NH#16 on port3, enabling a
	// monotonic 3->2->1 T1 primary failure sequence without flushing gRIBI.
	LayoutPartialCumulative Layout = "partialCumulative"
	// LayoutPartialToBackup places NH#12..13 on port2, NH#11 and NH#16 on port3,
	// and NH#14..15 on port4, enabling a monotonic 3->1->0 T1 primary failure
	// sequence that proves T1 backup NH#14 stays idle until the last primary
	// next-hop goes down while T2 primary NH#15 stays active on port4.
	LayoutPartialToBackup Layout = "partialToBackup"
	// LayoutBackupIndepA places NH#12, NH#13, and NH#15 on port2, NH#11 and
	// NH#16 on port3, and NH#14 on port4 so shutting port2 and port3 sends T1
	// to backup (port4) and T2 to decap fallback (port1).
	LayoutBackupIndepA Layout = "backupIndepA"
	// LayoutBackupIndepB places NH#11..13 on port2, NH#14 and NH#15 on port3,
	// and NH#16 on port4 so shutting port2 and port3 sends T1 to decap fallback
	// (port1) and T2 to backup (port4).
	LayoutBackupIndepB Layout = "backupIndepB"
)

type staticNHSlot struct {
	portID  string
	mac     string
	dummyIP string // Secondary /29 subnet IP for deviations.GRIBIMACOverrideWithStaticARP.
	magicIP string // /32 RFC 2544 static-route IP for deviations.GRIBIMACOverrideStaticARPStaticRoute.
}

var (
	pcapngMagic = []byte{0x0a, 0x0d, 0x0d, 0x0a}

	slotP2M1 = staticNHSlot{portID: "port2", mac: MagicMAC1, dummyIP: "192.0.2.34", magicIP: "198.18.192.1"}
	slotP2M2 = staticNHSlot{portID: "port2", mac: MagicMAC2, dummyIP: "192.0.2.35", magicIP: "198.18.192.2"}
	slotP2M3 = staticNHSlot{portID: "port2", mac: MagicMAC3, dummyIP: "192.0.2.36", magicIP: "198.18.192.3"}
	slotP3M1 = staticNHSlot{portID: "port3", mac: MagicMAC1, dummyIP: "192.0.2.42", magicIP: "198.18.192.4"}
	slotP3M2 = staticNHSlot{portID: "port3", mac: MagicMAC2, dummyIP: "192.0.2.43", magicIP: "198.18.192.5"}
	slotP4M1 = staticNHSlot{portID: "port4", mac: MagicMAC1, dummyIP: "192.0.2.50", magicIP: "198.18.192.6"}
	slotP4M2 = staticNHSlot{portID: "port4", mac: MagicMAC2, dummyIP: "192.0.2.51", magicIP: "198.18.192.7"}
	slotP4M3 = staticNHSlot{portID: "port4", mac: MagicMAC3, dummyIP: "192.0.2.52", magicIP: "198.18.192.8"}

	all4LinkSlots = []staticNHSlot{
		slotP2M1, slotP2M2, slotP2M3,
		slotP3M1, slotP3M2,
		slotP4M1, slotP4M2, slotP4M3,
	}

	dutPort2Sec4Links = attrs.Attributes{Desc: "dutPort2Sec", IPv4Sec: "192.0.2.33", IPv4LenSec: plenIPv4Sec}
	dutPort3Sec4Links = attrs.Attributes{Desc: "dutPort3Sec", IPv4Sec: "192.0.2.41", IPv4LenSec: plenIPv4Sec}
	dutPort4Sec4Links = attrs.Attributes{Desc: "dutPort4Sec", IPv4Sec: "192.0.2.49", IPv4LenSec: plenIPv4Sec}

	layoutSlotMap = map[Layout]map[uint64]staticNHSlot{
		LayoutBaseline: {
			11: slotP2M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP3M1, 16: slotP4M2,
		},
		LayoutPartialCumulative: {
			11: slotP2M1, 12: slotP3M1, 13: slotP4M3,
			14: slotP4M1, 15: slotP4M2, 16: slotP3M2,
		},
		LayoutPartialToBackup: {
			11: slotP3M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP4M2, 16: slotP3M2,
		},
		LayoutBackupIndepA: {
			11: slotP3M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP4M1, 15: slotP2M1, 16: slotP3M2,
		},
		LayoutBackupIndepB: {
			11: slotP2M1, 12: slotP2M2, 13: slotP2M3,
			14: slotP3M2, 15: slotP3M1, 16: slotP4M2,
		},
	}
)

func configStaticARPs(portName string, ipToMAC map[string]string) *oc.Interface {
	i := &oc.Interface{Name: ygot.String(portName)}
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	s4 := i.GetOrCreateSubinterface(0).GetOrCreateIpv4()
	for ipv4Addr, macAddr := range ipToMAC {
		n4 := s4.GetOrCreateNeighbor(ipv4Addr)
		n4.LinkLayerAddress = ygot.String(macAddr)
	}
	return i
}

// StaticARPWithSpecificIP4Links configures secondary /29 subnets and static ARP
// entries for all 8 pre-allocated 4-link (port, MAC) slots across port2, port3,
// and port4. Secondary IPv4 subnets are committed before static ARP entries to
// avoid duplicate path updates on Cisco IOS-XR.
func StaticARPWithSpecificIP4Links(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	secAddrs := map[string]*attrs.Attributes{
		"port2": &dutPort2Sec4Links,
		"port3": &dutPort3Sec4Links,
		"port4": &dutPort4Sec4Links,
	}
	arpsByPort := make(map[string]map[string]string)
	for _, slot := range all4LinkSlots {
		if arpsByPort[slot.portID] == nil {
			arpsByPort[slot.portID] = make(map[string]string)
		}
		arpsByPort[slot.portID][slot.dummyIP] = slot.mac
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.Update(t, dut, gnmi.OC().Interface(portName).Config(), secAddrs[portID].NewOCInterface(portName, dut))
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.Update(t, dut, gnmi.OC().Interface(portName).Config(), configStaticARPs(portName, arpsByPort[portID]))
	}
}

// StaticARPWithMagicUniversalIP4Links programs 8 dedicated /32 interface static
// routes and static ARP entries covering all pre-allocated 4-link (port, MAC)
// slots across port2, port3, and port4.
func StaticARPWithMagicUniversalIP4Links(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	sb := &gnmi.SetBatch{}
	sp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Protocol(
		oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut),
	)
	arpsByPort := make(map[string]map[string]string)
	for _, slot := range all4LinkSlots {
		portName := dut.Port(t, slot.portID).Name()
		pfx := slot.magicIP + "/" + maskLen32
		s := &oc.NetworkInstance_Protocol_Static{
			Prefix: ygot.String(pfx),
			NextHop: map[string]*oc.NetworkInstance_Protocol_Static_NextHop{
				"0": {
					Index: ygot.String("0"),
					InterfaceRef: &oc.NetworkInstance_Protocol_Static_NextHop_InterfaceRef{
						Interface: ygot.String(portName),
					},
				},
			},
		}
		gnmi.BatchUpdate(sb, sp.Static(pfx).Config(), s)
		if arpsByPort[portName] == nil {
			arpsByPort[portName] = make(map[string]string)
		}
		arpsByPort[portName][slot.magicIP] = slot.mac
	}
	for _, portID := range []string{"port2", "port3", "port4"} {
		portName := dut.Port(t, portID).Name()
		gnmi.BatchUpdate(sb, gnmi.OC().Interface(portName).Config(), configStaticARPs(portName, arpsByPort[portName]))
	}
	sb.Set(t, dut)
}

func nextHopEntryForSlot(t *testing.T, dut *ondatra.DUTDevice, nhIndex uint64, slot staticNHSlot) fluent.GRIBIEntry {
	t.Helper()
	nh := fluent.NextHopEntry().
		WithNetworkInstance(deviations.DefaultNetworkInstance(dut)).
		WithIndex(nhIndex).
		WithMacAddress(slot.mac).
		WithInterfaceRef(dut.Port(t, slot.portID).Name())
	switch {
	case deviations.GRIBIMACOverrideStaticARPStaticRoute(dut):
		return nh.WithIPAddress(slot.magicIP)
	case deviations.GRIBIMACOverrideWithStaticARP(dut):
		return nh.WithIPAddress(slot.dummyIP)
	default:
		return nh
	}
}

func opResultMatches(got, want *gribiclient.OpResult) bool {
	if got == nil || want == nil {
		return false
	}
	if got.ClientError != "" || got.ServerError != "" {
		return false
	}
	if got.ProgrammingResult != want.ProgrammingResult {
		return false
	}
	if want.Details != nil {
		if got.Details == nil || *got.Details != *want.Details {
			return false
		}
	}
	return true
}

func formatOpResult(r *gribiclient.OpResult) string {
	if r == nil {
		return "<nil>"
	}
	return r.String()
}

// WantGRIBIProgrammingResult returns the expected gRIBI programming result for
// dut, accepting InstalledInRIB when gribi_riback_only is enabled.
func WantGRIBIProgrammingResult(dut *ondatra.DUTDevice) fluent.ProgrammingResult {
	if deviations.GRIBIRIBAckOnly(dut) {
		return fluent.InstalledInRIB
	}
	return fluent.InstalledInFIB
}

// CheckNewGRIBIResults verifies that no operation result in results[startIdx:]
// failed (FAILED, FIB_FAILED, ClientError, or ServerError) and that every
// expected operation in wants appears in results[startIdx:].
func CheckNewGRIBIResults(results []*gribiclient.OpResult, startIdx int, wants []*gribiclient.OpResult) error {
	if startIdx < 0 || startIdx > len(results) {
		return fmt.Errorf("invalid gRIBI results start index %d (len=%d)", startIdx, len(results))
	}
	newResults := results[startIdx:]
	var errs []string
	for i, r := range newResults {
		if r == nil {
			errs = append(errs, fmt.Sprintf("new result[%d] is nil", i))
			continue
		}
		if r.ClientError != "" || r.ServerError != "" ||
			r.ProgrammingResult == spb.AFTResult_FAILED ||
			r.ProgrammingResult == spb.AFTResult_FIB_FAILED {
			errs = append(errs, fmt.Sprintf("failed gRIBI operation result: %s", formatOpResult(r)))
		}
	}
	for _, want := range wants {
		found := false
		for _, r := range newResults {
			if opResultMatches(r, want) {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, fmt.Sprintf("missing expected gRIBI result in results[%d:] (%d new results): %s",
				startIdx, len(newResults), formatOpResult(want)))
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

// IsTransientGRIBITimeout reports whether a gRIBI Modify batch failed solely
// because of server-side FIB_FAILED timeouts with no client await error and
// zero non-timeout errors. Client-side await errors (including deadlines) and
// permanent errors (such as FAILED, ClientError, or non-timeout FIB_FAILED)
// return false so the caller fails immediately instead of retrying.
func IsTransientGRIBITimeout(awaitErr error, newResults []*gribiclient.OpResult) bool {
	// A client-side await error (including context.DeadlineExceeded) leaves
	// unanswered operations in the gribigo client's pending queue, which Flush
	// does not clear, so retrying on the same client would only wait out
	// another timeout. Retry only server-reported FIB_FAILED timeouts.
	if awaitErr != nil {
		return false
	}
	sawTimeout := false
	for _, r := range newResults {
		if r == nil || r.ClientError != "" {
			return false
		}
		isFail := r.ServerError != "" ||
			r.ProgrammingResult == spb.AFTResult_FAILED ||
			r.ProgrammingResult == spb.AFTResult_FIB_FAILED
		if !isFail {
			continue
		}
		if r.ProgrammingResult == spb.AFTResult_FIB_FAILED &&
			strings.Contains(strings.ToLower(r.ServerError), "timeout") {
			sawTimeout = true
			continue
		}
		return false
	}
	return sawTimeout
}

// FlushAllAndWait flushes all gRIBI entries across all network instances, polls
// OpenConfig AFT state until the flushed base DEFAULT-VRF prefixes disappear,
// and waits a brief settle window so asynchronous FIB teardown completes before
// reusing the same NH/NHG IDs.
func FlushAllAndWait(t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient) error {
	t.Helper()
	if _, err := client.Flush().WithElectionOverride().WithAllNetworkInstances().Send(); err != nil {
		return fmt.Errorf("could not remove all gribi entries, got error: %w", err)
	}
	defNI := deviations.DefaultNetworkInstance(dut)
	basePrefixes := []string{
		gribiIPv4EntryDefVRF1 + "/" + maskLen32,
		gribiIPv4EntryDefVRF2 + "/" + maskLen32,
		gribiIPv4EntryDefVRF3 + "/" + maskLen32,
		gribiIPv4EntryDefVRF4 + "/" + maskLen32,
		gribiIPv4EntryDefVRF5 + "/" + maskLen32,
	}
	deadline := time.Now().Add(postFlushAFTWaitTimeout)
	for {
		var stillPresent []string
		for _, pfx := range basePrefixes {
			if gnmi.Lookup(t, dut, gnmi.OC().NetworkInstance(defNI).Afts().Ipv4Entry(pfx).State()).IsPresent() {
				stillPresent = append(stillPresent, pfx)
			}
		}
		if len(stillPresent) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Logf("Prefixes still present in %s AFT after flush wait (%v): %s; continuing after settle",
				defNI, postFlushAFTWaitTimeout, strings.Join(stillPresent, ", "))
			break
		}
		time.Sleep(postFlushPollInterval)
	}
	time.Sleep(postFlushFIBSettleDelay)
	return nil
}

type baseProgramError struct {
	err              error
	transientTimeout bool
}

func programBaseGRIBIBatch(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient, slots map[uint64]staticNHSlot) *baseProgramError {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	startIdx := len(client.Results(t))
	client.Modify().AddEntry(t,
		nextHopEntryForSlot(t, dut, 11, slots[11]),
		nextHopEntryForSlot(t, dut, 12, slots[12]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(11).AddNextHop(11, 1).AddNextHop(12, 3),

		nextHopEntryForSlot(t, dut, 13, slots[13]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(12).AddNextHop(13, 2),

		nextHopEntryForSlot(t, dut, 14, slots[14]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(13).AddNextHop(14, 1),

		nextHopEntryForSlot(t, dut, 15, slots[15]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(14).AddNextHop(15, 1),

		nextHopEntryForSlot(t, dut, 16, slots[16]),
		fluent.NextHopGroupEntry().WithNetworkInstance(defNI).WithID(15).AddNextHop(16, 1),
	)
	awaitErr := awaitTimeout(ctx, t, client, GRIBIAwaitTimeout)
	results := client.Results(t)
	resErr := CheckNewGRIBIResults(results, startIdx, nil)
	if awaitErr != nil || resErr != nil {
		msg := fmt.Sprintf("NH/NHG programming failed: %v", resErr)
		if awaitErr != nil && resErr != nil {
			msg = fmt.Sprintf("Could not program NH/NHG entries via client: %v (%v)", awaitErr, resErr)
		} else if awaitErr != nil {
			msg = fmt.Sprintf("Could not program NH/NHG entries via client: %v", awaitErr)
		}
		return &baseProgramError{
			err:              errors.New(msg),
			transientTimeout: IsTransientGRIBITimeout(awaitErr, results[startIdx:]),
		}
	}

	startIdx = len(client.Results(t))
	client.Modify().AddEntry(t,
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF1+"/"+maskLen32).WithNextHopGroup(11),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF2+"/"+maskLen32).WithNextHopGroup(12),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF3+"/"+maskLen32).WithNextHopGroup(13),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF4+"/"+maskLen32).WithNextHopGroup(14),
		fluent.IPv4Entry().WithNetworkInstance(defNI).WithPrefix(gribiIPv4EntryDefVRF5+"/"+maskLen32).WithNextHopGroup(15),
	)
	awaitErr = awaitTimeout(ctx, t, client, GRIBIAwaitTimeout)
	defaultVRFIPList := []string{
		gribiIPv4EntryDefVRF1,
		gribiIPv4EntryDefVRF2,
		gribiIPv4EntryDefVRF3,
		gribiIPv4EntryDefVRF4,
		gribiIPv4EntryDefVRF5,
	}
	wants := make([]*gribiclient.OpResult, 0, len(defaultVRFIPList))
	for _, ip := range defaultVRFIPList {
		wants = append(wants, fluent.OperationResult().
			WithIPv4Operation(ip+"/"+maskLen32).
			WithOperationType(constants.Add).
			WithProgrammingResult(WantGRIBIProgrammingResult(dut)).
			AsResult())
	}
	results = client.Results(t)
	resErr = CheckNewGRIBIResults(results, startIdx, wants)
	if awaitErr != nil || resErr != nil {
		msg := fmt.Sprintf("Default VRF IPv4 programming failed: %v", resErr)
		if awaitErr != nil && resErr != nil {
			msg = fmt.Sprintf("Could not program IPv4 entries via client: %v (%v)", awaitErr, resErr)
		} else if awaitErr != nil {
			msg = fmt.Sprintf("Could not program IPv4 entries via client: %v", awaitErr)
		}
		return &baseProgramError{
			err:              errors.New(msg),
			transientTimeout: IsTransientGRIBITimeout(awaitErr, results[startIdx:]),
		}
	}
	return nil
}

// ConfigureBaseGribiRoutes4Links installs NH#11..NH#16, NHG#11..NHG#15, and
// 192.0.2.101..105/32 in the DEFAULT VRF according to the requested 4-link layout.
// If the first attempt hits a transient post-flush FIB timeout (with zero
// non-timeout errors), it flushes, waits for FIB drain, and retries once; any
// non-timeout error or second failure fails the test immediately.
func ConfigureBaseGribiRoutes4Links(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, client *fluent.GRIBIClient, layout Layout) {
	t.Helper()
	if layout == "" {
		layout = LayoutBaseline
	}
	slots, ok := layoutSlotMap[layout]
	if !ok {
		t.Fatalf("Unknown 4-link FRR layout: %q", layout)
	}
	for attempt := 1; attempt <= maxBaseProgramAttempts; attempt++ {
		err := programBaseGRIBIBatch(ctx, t, dut, client, slots)
		if err == nil {
			return
		}
		if attempt < maxBaseProgramAttempts && err.transientTimeout {
			t.Logf("Transient gRIBI timeout during base route programming (attempt %d/%d): %v; flushing and retrying",
				attempt, maxBaseProgramAttempts, err.err)
			if flushErr := FlushAllAndWait(t, dut, client); flushErr != nil {
				t.Fatalf("Failed to flush gRIBI entries before retry: %v", flushErr)
			}
			time.Sleep(postFlushRetrySettleDelay)
			continue
		}
		t.Fatalf("%v", err.err)
	}
}

// BucketRule maps matching IP-in-IP (outerDstIP, dstMAC) packets to an expected
// relative share of the encapsulated data packets captured on a single port.
type BucketRule struct {
	Label      string
	OuterIPs   []string
	DstMAC     string
	WantWeight float64
	Tolerance  float64 // Optional per-bucket absolute tolerance override when > 0.
}

// PortCheck specifies the expected packet format and bucket distribution for a
// single captured ATE port.
type PortCheck struct {
	Desc      string
	InnerDst  string
	Unencap   bool
	Idle      bool
	Tolerance float64 // Optional per-port absolute tolerance override when > 0.
	Rules     []BucketRule
}

// CaptureFilter identifies non-DUT-forwarded or control-plane frames to skip
// while validating a PCAP capture.
type CaptureFilter struct {
	// IgnoreSrcMAC skips frames transmitted with this Ethernet source MAC (for
	// example, the ATE's own ingress TX frames on bidirectional port1).
	IgnoreSrcMAC string
	// IgnorePeerIP skips IPv4 packets whose source or destination matches this
	// control-plane loopback IP (for example, iBGP traffic on port1).
	IgnorePeerIP string
}

// StepExpectation holds the expected 4-port load-balance ratios and per-port
// PCAP checks for a baseline check or a single failure step.
type StepExpectation struct {
	CapturePorts       []string
	LoadBalancePercent []float64
	Tolerance          float64 // Optional per-step port distribution tolerance override when > 0.
	PortChecks         map[string]PortCheck
}

// Step describes one cumulative port-shutdown stage inside a TestCase.
type Step struct {
	ID           string
	Desc         string
	DownPortList []string
	Expect       StepExpectation
}

// TestCase describes a 4-link FRR scenario and its ordered failure steps.
type TestCase struct {
	Desc          string
	TestID        string
	Layout        Layout
	TrafficDestIP string
	Steps         []Step
}

// DeviationOptions selects platform-specific forwarding expectations for
// ResolveStepExpectation.
type DeviationOptions struct {
	ReducedECMPOnMixedEncapDecap     bool
	EncapTunnelShutBackupZeroTraffic bool
	AllowSecondaryT2OuterIP          bool
}

func normalizeCounts(xs []uint64) ([]float64, uint64) {
	var sum uint64
	for _, x := range xs {
		sum += x
	}
	ys := make([]float64, len(xs))
	if sum == 0 {
		return ys, 0
	}
	for i, x := range xs {
		ys[i] = float64(x) / float64(sum)
	}
	return ys, sum
}

// ValidateTrafficDistribution compares per-port received frame counts against
// wantWeights, returning the normalized ratios. Ports with wantWeight == 0 are
// bounded by MaxIdlePortRatio, and ports with wantWeight > 0 must receive at
// least one frame and fall within both +/-tolerance and [0.5x, 2.0x] of want.
func ValidateTrafficDistribution(inFrames []uint64, wantWeights []float64, tolerance float64) ([]float64, error) {
	if len(inFrames) != len(wantWeights) {
		return nil, fmt.Errorf("port count mismatch: got %d frame counters, want %d weights", len(inFrames), len(wantWeights))
	}
	gotWeights, sum := normalizeCounts(inFrames)
	if sum == 0 {
		return gotWeights, fmt.Errorf("total received frames is 0 (inFrames=%v, want=%v)", inFrames, wantWeights)
	}

	var errs []string
	for i, want := range wantWeights {
		if want == 0 && gotWeights[i] > MaxIdlePortRatio {
			errs = append(errs, fmt.Sprintf("port%d expected idle (want 0) but got %d/%d frames (%.2f%% > %.2f%% max)",
				i+1, inFrames[i], sum, gotWeights[i]*100, MaxIdlePortRatio*100))
		}
		if want > 0 && inFrames[i] == 0 {
			errs = append(errs, fmt.Sprintf("port%d got 0/%d frames (want ~%.2f%%)", i+1, sum, want*100))
		}
		if want > 0 && inFrames[i] > 0 {
			minShare := want * minActiveWeightFactor
			maxShare := want * maxActiveWeightFactor
			if maxShare > 1 {
				maxShare = 1
			}
			if gotWeights[i] < minShare || gotWeights[i] > maxShare {
				errs = append(errs, fmt.Sprintf("port%d share %.2f%% outside proportional range [%.2f%%, %.2f%%] for weight %.2f%% (%d/%d frames)",
					i+1, gotWeights[i]*100, minShare*100, maxShare*100, want*100, inFrames[i], sum))
			}
		}
		if math.Abs(gotWeights[i]-want) > tolerance {
			errs = append(errs, fmt.Sprintf("port%d ratio %.4f outside tolerance +/-%.4f of want %.4f (%d/%d frames)",
				i+1, gotWeights[i], tolerance, want, inFrames[i], sum))
		}
	}
	if len(errs) > 0 {
		return gotWeights, errors.New(strings.Join(errs, "; "))
	}
	return gotWeights, nil
}

func openPCAP(pcapData []byte) (gopacket.PacketDataSource, layers.LinkType, error) {
	if len(pcapData) == 0 {
		return nil, layers.LinkTypeNull, errors.New("empty pcap capture")
	}
	if bytes.HasPrefix(pcapData, pcapngMagic) {
		r, err := pcapgo.NewNgReader(bytes.NewReader(pcapData), pcapgo.DefaultNgReaderOptions)
		if err != nil {
			return nil, layers.LinkTypeNull, fmt.Errorf("opening pcapng capture: %w", err)
		}
		return r, r.LinkType(), nil
	}
	r, err := pcapgo.NewReader(bytes.NewReader(pcapData))
	if err != nil {
		return nil, layers.LinkTypeNull, fmt.Errorf("opening pcap capture: %w", err)
	}
	if r.Snaplen() < minPCAPSnaplen {
		r.SetSnaplen(minPCAPSnaplen)
	}
	return r, r.LinkType(), nil
}

func forEachPacket(pcapData []byte, fn func(gopacket.Packet)) error {
	src, linkType, err := openPCAP(pcapData)
	if err != nil {
		return err
	}
	for {
		data, _, err := src.ReadPacketData()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading pcap packet: %w", err)
		}
		fn(gopacket.NewPacket(data, linkType, gopacket.Default))
	}
}

func isIgnoredSrcMAC(packet gopacket.Packet, ignoreSrcMAC string) bool {
	if ignoreSrcMAC == "" {
		return false
	}
	ethLayer := packet.Layer(layers.LayerTypeEthernet)
	if ethLayer == nil {
		return false
	}
	eth, ok := ethLayer.(*layers.Ethernet)
	return ok && strings.EqualFold(eth.SrcMAC.String(), ignoreSrcMAC)
}

func formatCountMap(counts map[string]uint64) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s: %d", k, counts[k]))
	}
	return strings.Join(parts, ", ")
}

func matchBucketRule(outerDst, dstMAC string, rules []BucketRule) (int, bool) {
	for i, rule := range rules {
		if rule.DstMAC != "" && !strings.EqualFold(dstMAC, rule.DstMAC) {
			continue
		}
		for _, wantIP := range rule.OuterIPs {
			if outerDst == wantIP {
				return i, true
			}
		}
	}
	return -1, false
}

// ValidatePortCapture validates an in-memory PCAP or PCAPNG capture against check
// and returns the count of matching test packets for unencap or encap checks.
func ValidatePortCapture(pcapData []byte, check PortCheck, filter CaptureFilter, tolerance float64) (uint64, error) {
	if check.Idle {
		return 0, ValidateIdlePort(pcapData, check.Desc, check.InnerDst, filter)
	}
	if check.Unencap {
		return ValidateUnencapPackets(pcapData, check.Desc, check.InnerDst, filter)
	}
	tol := tolerance
	if check.Tolerance > 0 {
		tol = check.Tolerance
	}
	return ValidateEncapBuckets(pcapData, check.Desc, check.InnerDst, check.Rules, filter, tol)
}

// ValidateIdlePort verifies that pcapData contains zero test packets (neither
// unencapsulated nor IP-in-IP encapsulated) targeting innerDst. Control-plane
// frames (ARP, IS-IS, BGP, LLDP, etc.) and empty captures are allowed.
func ValidateIdlePort(pcapData []byte, desc, innerDst string, filter CaptureFilter) error {
	if innerDst == "" {
		return fmt.Errorf("%s: empty destination IP", desc)
	}
	if len(pcapData) == 0 {
		return nil
	}
	var unencapCount uint64
	unexpectedEncap := make(map[string]uint64)
	err := forEachPacket(pcapData, func(packet gopacket.Packet) {
		if isIgnoredSrcMAC(packet, filter.IgnoreSrcMAC) {
			return
		}
		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ipLayer == nil {
			return
		}
		ipPacket, ok := ipLayer.(*layers.IPv4)
		if !ok {
			return
		}
		srcIP := ipPacket.SrcIP.String()
		dstIP := ipPacket.DstIP.String()
		if filter.IgnorePeerIP != "" && (srcIP == filter.IgnorePeerIP || dstIP == filter.IgnorePeerIP) {
			return
		}
		if dstIP == innerDst {
			unencapCount++
			return
		}
		if ipPacket.Protocol == layers.IPProtocolIPv4 {
			if chain, found := nestedIPv4EncapChain(ipPacket, innerDst); found {
				hops := append([]string{dstIP}, chain...)
				unexpectedEncap["outerDst="+strings.Join(hops, "->")]++
			}
		}
	})
	if err != nil {
		return fmt.Errorf("%s: %w", desc, err)
	}
	var errs []string
	if unencapCount > 0 {
		errs = append(errs, fmt.Sprintf("got %d unexpected unencapsulated packet(s) to DstIP %s", unencapCount, innerDst))
	}
	if len(unexpectedEncap) > 0 {
		errs = append(errs, fmt.Sprintf("got unexpected IP-in-IP packet(s) for inner DstIP %s [%s]", innerDst, formatCountMap(unexpectedEncap)))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s: %s", desc, strings.Join(errs, "; "))
	}
	return nil
}

// ValidateFallbackLoss compares combined received test packets (flowRxPkts on
// ports 2-4 plus PCAP-matched packets on port1) against flowTxPkts, rejecting
// both excessive loss (> maxLossPct) and unexpectedly high packet counts
// (> maxExcessPct above flowTxPkts).
func ValidateFallbackLoss(flowTxPkts, flowRxPkts, port1MatchedPkts uint64, maxLossPct, maxExcessPct float64) (float64, error) {
	if flowTxPkts == 0 {
		return 0, fmt.Errorf("fallback traffic accounting failed: flowTx=0 (flowRx=%d port1Matched=%d)", flowRxPkts, port1MatchedPkts)
	}
	totalRx := flowRxPkts + port1MatchedPkts
	if totalRx > flowTxPkts {
		excessPct := float64(totalRx-flowTxPkts) * 100.0 / float64(flowTxPkts)
		if excessPct > maxExcessPct {
			return 0, fmt.Errorf("fallback traffic excess rx: totalRx=%d > flowTx=%d (+%.2f%%, max +%.2f%%; flowRx=%d port1Matched=%d)",
				totalRx, flowTxPkts, excessPct, maxExcessPct, flowRxPkts, port1MatchedPkts)
		}
		return 0, nil
	}
	lossPct := float64(flowTxPkts-totalRx) * 100.0 / float64(flowTxPkts)
	if lossPct > maxLossPct {
		return lossPct, fmt.Errorf("fallback traffic loss pct got %.2f%%, want <= %.2f%% (flowTx=%d flowRx=%d port1Matched=%d totalRx=%d)",
			lossPct, maxLossPct, flowTxPkts, flowRxPkts, port1MatchedPkts, totalRx)
	}
	return lossPct, nil
}

// ValidateMinInFrames is a one-sided loss floor for capture bursts that cannot
// do exact fallback accounting (non-port1 capture bursts in steps where port1
// carries decapsulated fallback traffic). It requires the sum of per-port
// InFrames deltas to be at least flowTxPkts reduced by maxLossPct. Raw InFrames
// also count control-plane frames, which can only raise the sum, so the check
// never fails a healthy burst and still catches large data-plane loss. Exact
// fallback loss accounting stays on the port1 capture burst
// (ValidateFallbackLoss).
func ValidateMinInFrames(flowTxPkts uint64, portInFrames []uint64, maxLossPct float64) error {
	if flowTxPkts == 0 {
		return fmt.Errorf("InFrames loss floor check failed: flowTx=0 (portInFrames=%v)", portInFrames)
	}
	var sum uint64
	for _, v := range portInFrames {
		sum += v
	}
	floor := float64(flowTxPkts) * (1 - maxLossPct/100.0)
	if float64(sum) < floor {
		lossPct := float64(flowTxPkts-sum) * 100.0 / float64(flowTxPkts)
		return fmt.Errorf("InFrames loss floor check failed: sum(portInFrames)=%d < %.0f (flowTx=%d, loss>=%.2f%%, max %.2f%%; portInFrames=%v)",
			sum, floor, flowTxPkts, lossPct, maxLossPct, portInFrames)
	}
	return nil
}

// nestedIPv4EncapChain peels additional IP-in-IP headers inside cur (up to
// maxEncapInspectionDepth) and returns any intermediate outer destination IPs
// leading to wantDst when wantDst appears inside a nested IPv4 header.
func nestedIPv4EncapChain(cur *layers.IPv4, wantDst string) ([]string, bool) {
	var chain []string
	for depth := 0; cur != nil && cur.Protocol == layers.IPProtocolIPv4 && depth < maxEncapInspectionDepth; depth++ {
		nextPkt := gopacket.NewPacket(cur.Payload, cur.NextLayerType(), gopacket.Default)
		nextLayer := nextPkt.Layer(layers.LayerTypeIPv4)
		if nextLayer == nil {
			return nil, false
		}
		nextIP, ok := nextLayer.(*layers.IPv4)
		if !ok {
			return nil, false
		}
		if nextIP.DstIP.String() == wantDst {
			return chain, true
		}
		chain = append(chain, nextIP.DstIP.String())
		cur = nextIP
	}
	return nil, false
}

// ValidateEncapBuckets verifies that every data packet matching innerDst in
// pcapData is single-layer IP-in-IP encapsulated into one of rules and matches
// each rule's expected relative share within both its effective tolerance
// (rule.Tolerance if > 0, else tolerance) and [0.5x, 2.0x] of WantWeight
// (capped at 100%). Rules with WantWeight == 0 reject even a single packet,
// rules with WantWeight > 0 require at least one packet, and
// double-encapsulated packets wrapping innerDst are explicitly rejected. All
// mismatches are aggregated into a single error.
func ValidateEncapBuckets(pcapData []byte, desc, innerDst string, rules []BucketRule, filter CaptureFilter, tolerance float64) (uint64, error) {
	if innerDst == "" {
		return 0, fmt.Errorf("%s: empty inner destination IP", desc)
	}
	if len(rules) == 0 {
		return 0, fmt.Errorf("%s: no bucket rules configured", desc)
	}

	counts := make([]uint64, len(rules))
	wantWeights := make([]float64, len(rules))
	for i, r := range rules {
		wantWeights[i] = r.WantWeight
	}
	var unencapCount uint64
	unexpectedEncap := make(map[string]uint64)
	doubleEncap := make(map[string]uint64)

	err := forEachPacket(pcapData, func(packet gopacket.Packet) {
		if isIgnoredSrcMAC(packet, filter.IgnoreSrcMAC) {
			return
		}
		ethLayer := packet.Layer(layers.LayerTypeEthernet)
		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ethLayer == nil || ipLayer == nil {
			return
		}
		outerIP, ok := ipLayer.(*layers.IPv4)
		if !ok {
			return
		}
		outerDst := outerIP.DstIP.String()
		if outerDst == innerDst {
			unencapCount++
			return
		}
		if outerIP.Protocol != layers.IPProtocolIPv4 {
			return
		}
		innerPkt := gopacket.NewPacket(outerIP.Payload, outerIP.NextLayerType(), gopacket.Default)
		innerLayer := innerPkt.Layer(layers.LayerTypeIPv4)
		if innerLayer == nil {
			return
		}
		innerIP, ok := innerLayer.(*layers.IPv4)
		if !ok {
			return
		}
		eth, ok := ethLayer.(*layers.Ethernet)
		if !ok {
			return
		}
		dstMAC := eth.DstMAC.String()
		if innerIP.DstIP.String() != innerDst {
			if chain, found := nestedIPv4EncapChain(innerIP, innerDst); found {
				hops := append([]string{outerDst, innerIP.DstIP.String()}, chain...)
				doubleEncap[fmt.Sprintf("outerDsts=%s dstMAC=%s", strings.Join(hops, "->"), dstMAC)]++
			}
			return
		}
		idx, matched := matchBucketRule(outerDst, dstMAC, rules)
		if !matched {
			unexpectedEncap[fmt.Sprintf("outerDst=%s dstMAC=%s", outerDst, dstMAC)]++
			return
		}
		counts[idx]++
	})
	if err != nil {
		return 0, fmt.Errorf("%s: %w", desc, err)
	}

	var errs []string
	if unencapCount > 0 {
		errs = append(errs, fmt.Sprintf("got %d unexpected unencapsulated packet(s) to inner DstIP %s", unencapCount, innerDst))
	}
	if len(doubleEncap) > 0 {
		errs = append(errs, fmt.Sprintf("got unexpected double-encapsulated IP-in-IP packet(s) to inner DstIP %s [%s]", innerDst, formatCountMap(doubleEncap)))
	}
	if len(unexpectedEncap) > 0 {
		errs = append(errs, fmt.Sprintf("got unexpected IP-in-IP packet(s) [%s]", formatCountMap(unexpectedEncap)))
	}

	gotWeights, total := normalizeCounts(counts)
	if total == 0 {
		errs = append(errs, fmt.Sprintf("got 0 matching IP-in-IP packets for inner DstIP %s", innerDst))
	} else {
		for i, r := range rules {
			if r.WantWeight == 0 && counts[i] > 0 {
				errs = append(errs, fmt.Sprintf("bucket %q got %d packet(s), want 0", r.Label, counts[i]))
			}
			if r.WantWeight > 0 && counts[i] == 0 {
				errs = append(errs, fmt.Sprintf("bucket %q got 0 packets out of %d (want ~%.2f%%)", r.Label, total, r.WantWeight*100))
			}
			if r.WantWeight > 0 && counts[i] > 0 {
				minShare := r.WantWeight * minActiveWeightFactor
				maxShare := r.WantWeight * maxActiveWeightFactor
				if maxShare > 1 {
					maxShare = 1
				}
				if gotWeights[i] < minShare || gotWeights[i] > maxShare {
					errs = append(errs, fmt.Sprintf("bucket %q share %.2f%% outside proportional range [%.2f%%, %.2f%%] for weight %.2f%% (%d/%d packets)",
						r.Label, gotWeights[i]*100, minShare*100, maxShare*100, r.WantWeight*100, counts[i], total))
				}
			}
			tol := tolerance
			if r.Tolerance > 0 {
				tol = r.Tolerance
			}
			if math.Abs(gotWeights[i]-r.WantWeight) > tol {
				errs = append(errs, fmt.Sprintf("bucket %q ratio %.4f outside tolerance +/-%.4f of want %.4f (%d/%d packets)",
					r.Label, gotWeights[i], tol, r.WantWeight, counts[i], total))
			}
		}
	}
	if len(errs) > 0 {
		return total, fmt.Errorf("%s: %s", desc, strings.Join(errs, "; "))
	}
	return total, nil
}

// ValidateUnencapPackets verifies that pcapData contains at least one
// unencapsulated IPv4 packet destined to wantDst and zero IP-in-IP encapsulated
// packets whose inner destination is wantDst, returning the count of matching
// unencapsulated packets. All mismatches are aggregated into a single error.
func ValidateUnencapPackets(pcapData []byte, desc, wantDst string, filter CaptureFilter) (uint64, error) {
	if wantDst == "" {
		return 0, fmt.Errorf("%s: empty destination IP", desc)
	}

	var matched uint64
	unexpectedEncap := make(map[string]uint64)

	err := forEachPacket(pcapData, func(packet gopacket.Packet) {
		if isIgnoredSrcMAC(packet, filter.IgnoreSrcMAC) {
			return
		}
		ipLayer := packet.Layer(layers.LayerTypeIPv4)
		if ipLayer == nil {
			return
		}
		ipPacket, ok := ipLayer.(*layers.IPv4)
		if !ok {
			return
		}
		srcIP := ipPacket.SrcIP.String()
		dstIP := ipPacket.DstIP.String()
		if filter.IgnorePeerIP != "" && (srcIP == filter.IgnorePeerIP || dstIP == filter.IgnorePeerIP) {
			return
		}
		if ipPacket.Protocol == layers.IPProtocolIPv4 {
			if chain, found := nestedIPv4EncapChain(ipPacket, wantDst); found {
				hops := append([]string{dstIP}, chain...)
				unexpectedEncap["outerDst="+strings.Join(hops, "->")]++
				return
			}
		}
		if dstIP == wantDst {
			matched++
		}
	})
	if err != nil {
		return 0, fmt.Errorf("%s: %w", desc, err)
	}

	var errs []string
	if len(unexpectedEncap) > 0 {
		errs = append(errs, fmt.Sprintf("got unexpected IP-in-IP packet(s) for inner DstIP %s [%s]", wantDst, formatCountMap(unexpectedEncap)))
	}
	if matched == 0 {
		errs = append(errs, fmt.Sprintf("got 0 unencapsulated data packets for DstIP %s", wantDst))
	}
	if len(errs) > 0 {
		return matched, fmt.Errorf("%s: %s", desc, strings.Join(errs, "; "))
	}
	return matched, nil
}

func t2BackupOuterIPs(allowSecondary bool) []string {
	if allowSecondary {
		return []string{gribiIPv4EntryVRF2222, gribiIPv4EntryVRF2225}
	}
	return []string{gribiIPv4EntryVRF2222}
}

func t2BackupLabel(allowSecondary bool, macLabel string) string {
	if allowSecondary {
		return fmt.Sprintf("NH#16_T2Bkp(203.0.113.101/.102,%s)", macLabel)
	}
	return fmt.Sprintf("NH#16_T2Bkp(203.0.113.101,%s)", macLabel)
}

func cloneStepExpectation(in StepExpectation) StepExpectation {
	out := StepExpectation{
		CapturePorts:       append([]string(nil), in.CapturePorts...),
		LoadBalancePercent: append([]float64(nil), in.LoadBalancePercent...),
		Tolerance:          in.Tolerance,
		PortChecks:         make(map[string]PortCheck, len(in.PortChecks)),
	}
	for port, chk := range in.PortChecks {
		rules := make([]BucketRule, len(chk.Rules))
		for i, r := range chk.Rules {
			r.OuterIPs = append([]string(nil), r.OuterIPs...)
			rules[i] = r
		}
		chk.Rules = rules
		out.PortChecks[port] = chk
	}
	return out
}

func addIdlePortChecks(exp *StepExpectation, atePortNamelist, downPorts []string, innerDst string) {
	down := make(map[string]bool, len(downPorts))
	for _, p := range downPorts {
		down[p] = true
	}
	captured := make(map[string]bool, len(exp.CapturePorts))
	for _, p := range exp.CapturePorts {
		captured[p] = true
	}
	for i := 0; i < len(atePortNamelist) && i < len(exp.LoadBalancePercent); i++ {
		p := atePortNamelist[i]
		if exp.LoadBalancePercent[i] == 0 && !down[p] && !captured[p] {
			exp.CapturePorts = append(exp.CapturePorts, p)
			if exp.PortChecks == nil {
				exp.PortChecks = make(map[string]PortCheck)
			}
			exp.PortChecks[p] = PortCheck{
				Desc:     fmt.Sprintf("%s idle (zero test packets)", p),
				InnerDst: innerDst,
				Idle:     true,
			}
		}
	}
}

// BaselineExpectation4Links returns the pre-failure expected port weights and
// per-port PCAP checks for the given 4-link layout.
func BaselineExpectation4Links(layout Layout, atePortNamelist []string, innerDst string, allowSecondaryT2OuterIP bool) (StepExpectation, error) {
	if len(atePortNamelist) < 4 {
		return StepExpectation{}, fmt.Errorf("need at least 4 ATE port names, got %d", len(atePortNamelist))
	}
	p2, p3, p4 := atePortNamelist[1], atePortNamelist[2], atePortNamelist[3]
	t2BkpIPs := t2BackupOuterIPs(allowSecondaryT2OuterIP)
	t2BkpLbl := t2BackupLabel(allowSecondaryT2OuterIP, "MagicMAC2")

	var exp StepExpectation
	switch layout {
	case LayoutBaseline:
		exp = StepExpectation{
			LoadBalancePercent: []float64{0, 0.25, 0.75, 0},
			CapturePorts:       []string{p2, p3},
			PortChecks: map[string]PortCheck{
				p2: {
					Desc:     "Baseline port2 T1 MAC distribution (1:3:12)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0 / 16.0},
						{Label: "NH#12_T1(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 16.0},
						{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 16.0},
					},
				},
				p3: {
					Desc:     "Baseline port3 T2 primary (NH#15)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
					},
				},
			},
		}
	case LayoutPartialCumulative:
		exp = StepExpectation{
			LoadBalancePercent: []float64{0, 1.0 / 64.0, 3.0 / 64.0, 60.0 / 64.0},
			CapturePorts:       []string{p2, p3, p4},
			PortChecks: map[string]PortCheck{
				p2: {
					Desc:     "PartialCumulative baseline port2 (NH#11)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
					},
				},
				p3: {
					Desc:     "PartialCumulative baseline port3 (NH#12, NH#16 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#12_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
						{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0},
					},
				},
				p4: {
					Desc:     "PartialCumulative baseline port4 (NH#13:NH#15 = 1:4, NH#14 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
						{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.2},
						{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.8},
					},
				},
			},
		}
	case LayoutPartialToBackup:
		exp = StepExpectation{
			LoadBalancePercent: []float64{0, 15.0 / 64.0, 1.0 / 64.0, 48.0 / 64.0},
			CapturePorts:       []string{p2, p3, p4},
			PortChecks: map[string]PortCheck{
				p2: {
					Desc:     "PartialToBackup baseline port2 (NH#12:NH#13 = 3:12)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#12_T1(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 0.2},
						{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.8},
					},
				},
				p3: {
					Desc:     "PartialToBackup baseline port3 (NH#11, NH#16 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
						{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0},
					},
				},
				p4: {
					Desc:     "PartialToBackup baseline port4 (NH#15, NH#14 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
						{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 1.0},
					},
				},
			},
		}
	case LayoutBackupIndepA:
		exp = StepExpectation{
			LoadBalancePercent: []float64{0, 63.0 / 64.0, 1.0 / 64.0, 0},
			CapturePorts:       []string{p2, p3},
			PortChecks: map[string]PortCheck{
				p2: {
					Desc:     "BackupIndepA baseline port2 (NH#12:NH#13:NH#15 = 3:12:48)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#12_T1(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 63.0},
						{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 63.0},
						{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 48.0 / 63.0},
					},
				},
				p3: {
					Desc:     "BackupIndepA baseline port3 (NH#11, NH#16 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
						{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0},
					},
				},
			},
		}
	case LayoutBackupIndepB:
		exp = StepExpectation{
			LoadBalancePercent: []float64{0, 0.25, 0.75, 0},
			CapturePorts:       []string{p2, p3},
			PortChecks: map[string]PortCheck{
				p2: {
					Desc:     "BackupIndepB baseline port2 T1 MAC distribution (1:3:12)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0 / 16.0},
						{Label: "NH#12_T1(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC2, WantWeight: 3.0 / 16.0},
						{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 12.0 / 16.0},
					},
				},
				p3: {
					Desc:     "BackupIndepB baseline port3 (NH#15, NH#14 idle)",
					InnerDst: innerDst,
					Rules: []BucketRule{
						{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC2, WantWeight: 0},
						{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
					},
				},
			},
		}
	default:
		return StepExpectation{}, fmt.Errorf("unknown 4-link FRR layout: %q", layout)
	}
	addIdlePortChecks(&exp, atePortNamelist, nil, innerDst)
	return exp, nil
}

// BaseTestCases4Links returns Test-1 through Test-7 on LayoutBaseline.
func BaseTestCases4Links(atePortNamelist []string, innerDst string, allowSecondaryT2OuterIP bool) ([]*TestCase, error) {
	if len(atePortNamelist) < 4 {
		return nil, fmt.Errorf("need at least 4 ATE port names, got %d", len(atePortNamelist))
	}
	p1, p3, p4 := atePortNamelist[0], atePortNamelist[2], atePortNamelist[3]
	t2BkpIPs := t2BackupOuterIPs(allowSecondaryT2OuterIP)
	t2BkpLbl := t2BackupLabel(allowSecondaryT2OuterIP, "MagicMAC2")

	t2PrimaryOnP3 := PortCheck{
		Desc:     "port3 T2 primary (NH#15)",
		InnerDst: innerDst,
		Rules: []BucketRule{
			{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
		},
	}
	unencapOnP1 := func(dst string) PortCheck {
		return PortCheck{
			Desc:     "port1 unencapsulated DEFAULT VRF fallback",
			InnerDst: dst,
			Unencap:  true,
		}
	}

	return []*TestCase{
		{
			Desc:          "Test-1: primary encap unviable but backup encap viable for single tunnel",
			TestID:        "primarySingle",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primarySingle",
				DownPortList: []string{"port2"},
				Expect: StepExpectation{
					CapturePorts:       []string{p4, p3},
					LoadBalancePercent: []float64{0, 0, 0.75, 0.25},
					PortChecks: map[string]PortCheck{
						p4: {
							Desc:     "Test-1 port4 T1 backup (NH#14, NH#16 idle)",
							InnerDst: innerDst,
							Rules: []BucketRule{
								{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 1.0},
								{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0},
							},
						},
						p3: t2PrimaryOnP3,
					},
				},
			}},
		},
		{
			Desc:          "Test-2: primary and backup encap unviable for single tunnel",
			TestID:        "primaryBackupSingle",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primaryBackupSingle",
				DownPortList: []string{"port2", "port4"},
				Expect: StepExpectation{
					CapturePorts:       []string{p3, p1},
					LoadBalancePercent: []float64{0.25, 0, 0.75, 0},
					PortChecks: map[string]PortCheck{
						p3: t2PrimaryOnP3,
						p1: unencapOnP1(innerDst),
					},
				},
			}},
		},
		{
			Desc:          "Test-3: primary encap unviable with backup to routing for single tunnel",
			TestID:        "primaryBackupRoutingSingle",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primaryBackupRoutingSingle",
				DownPortList: []string{"port2"},
				Expect: StepExpectation{
					CapturePorts:       []string{p3, p1},
					LoadBalancePercent: []float64{0.25, 0, 0.75, 0},
					PortChecks: map[string]PortCheck{
						p3: t2PrimaryOnP3,
						p1: unencapOnP1(innerDst),
					},
				},
			}},
		},
		{
			Desc:          "Test-4: primary encap unviable but backup encap viable for all tunnels",
			TestID:        "primaryAll",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primaryAll",
				DownPortList: []string{"port2", "port3"},
				Expect: StepExpectation{
					CapturePorts:       []string{p4},
					LoadBalancePercent: []float64{0, 0, 0, 1},
					PortChecks: map[string]PortCheck{
						p4: {
							Desc:     "Test-4 port4 shared backup distribution (NH#14:NH#16 = 1:3)",
							InnerDst: innerDst,
							Rules: []BucketRule{
								{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0.25},
								{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0.75},
							},
						},
					},
				},
			}},
		},
		{
			Desc:          "Test-5: primary and backup encap unviable for all tunnels",
			TestID:        "primaryBackupAll",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primaryBackupAll",
				DownPortList: []string{"port2", "port3", "port4"},
				Expect: StepExpectation{
					CapturePorts:       []string{p1},
					LoadBalancePercent: []float64{1, 0, 0, 0},
					PortChecks: map[string]PortCheck{
						p1: unencapOnP1(innerDst),
					},
				},
			}},
		},
		{
			Desc:          "Test-6: primary encap unviable with backup to routing for all tunnels",
			TestID:        "primaryBackupRoutingAll",
			Layout:        LayoutBaseline,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "primaryBackupRoutingAll",
				DownPortList: []string{"port2", "port3"},
				Expect: StepExpectation{
					CapturePorts:       []string{p1},
					LoadBalancePercent: []float64{1, 0, 0, 0},
					PortChecks: map[string]PortCheck{
						p1: unencapOnP1(innerDst),
					},
				},
			}},
		},
		{
			Desc:          "Test-7: no match in encap VRF",
			TestID:        "encapNoMatch",
			Layout:        LayoutBaseline,
			TrafficDestIP: noMatchEncapDest,
			Steps: []Step{{
				ID: "encapNoMatch",
				Expect: StepExpectation{
					CapturePorts:       []string{p1},
					LoadBalancePercent: []float64{1, 0, 0, 0},
					PortChecks: map[string]PortCheck{
						p1: unencapOnP1(noMatchEncapDest),
					},
				},
			}},
		},
	}, nil
}

// ParityTestCases4Links returns the 4-link parity scenarios covering monotonic
// partial T1 primary failures (3->2->1 and 3->1->0 without flushing gRIBI) and
// independent per-tunnel backup failures (LayoutBackupIndepA and LayoutBackupIndepB).
func ParityTestCases4Links(atePortNamelist []string, innerDst string, allowSecondaryT2OuterIP bool) ([]*TestCase, error) {
	if len(atePortNamelist) < 4 {
		return nil, fmt.Errorf("need at least 4 ATE port names, got %d", len(atePortNamelist))
	}
	p1, p2, p3, p4 := atePortNamelist[0], atePortNamelist[1], atePortNamelist[2], atePortNamelist[3]
	t2BkpIPs := t2BackupOuterIPs(allowSecondaryT2OuterIP)
	t2BkpLbl := t2BackupLabel(allowSecondaryT2OuterIP, "MagicMAC2")

	return []*TestCase{
		{
			Desc:          "Partial T1 primary cumulative loss (3->2->1): rebalance without backup",
			TestID:        "partialPrimaryCumulative",
			Layout:        LayoutPartialCumulative,
			TrafficDestIP: innerDst,
			Steps: []Step{
				{
					ID:           "partialCumulativeStep1",
					Desc:         "step-1: shut port3 (NH#12 down, 3->2)",
					DownPortList: []string{"port3"},
					Expect: StepExpectation{
						CapturePorts:       []string{p2, p4},
						LoadBalancePercent: []float64{0, 0.0625, 0, 0.9375},
						Tolerance:          0.035,
						PortChecks: map[string]PortCheck{
							p2: {
								Desc:     "PartialCumulative step-1 port2 (NH#11 absorbs NHG#11)",
								InnerDst: innerDst,
								Rules: []BucketRule{
									{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
								},
							},
							p4: {
								Desc:      "PartialCumulative step-1 port4 (NH#13:NH#15 = 1:4, zero T1 backup leak)",
								InnerDst:  innerDst,
								Tolerance: 0.035,
								Rules: []BucketRule{
									{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
									{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.2},
									{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.8},
								},
							},
						},
					},
				},
				{
					ID:           "partialCumulativeStep2",
					Desc:         "step-2: also shut port2 (NH#11 down, 2->1)",
					DownPortList: []string{"port2"},
					Expect: StepExpectation{
						CapturePorts:       []string{p4},
						LoadBalancePercent: []float64{0, 0, 0, 1},
						PortChecks: map[string]PortCheck{
							p4: {
								Desc:      "PartialCumulative step-2 port4 (NH#13:NH#15 = 1:3, zero T1 backup leak)",
								InnerDst:  innerDst,
								Tolerance: 0.04,
								Rules: []BucketRule{
									{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
									{Label: "NH#13_T1(MagicMAC3)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC3, WantWeight: 0.25},
									{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.75},
								},
							},
						},
					},
				},
			},
		},
		{
			Desc:          "Partial T1 primary loss to backup (3->1->0): backup fires only after last primary fails",
			TestID:        "partialPrimaryToBackup",
			Layout:        LayoutPartialToBackup,
			TrafficDestIP: innerDst,
			Steps: []Step{
				{
					ID:           "partialToBackupStep1",
					Desc:         "step-1: shut port2 (NH#12 and NH#13 down, 3->1)",
					DownPortList: []string{"port2"},
					Expect: StepExpectation{
						CapturePorts:       []string{p3, p4},
						LoadBalancePercent: []float64{0, 0, 0.25, 0.75},
						Tolerance:          0.04,
						PortChecks: map[string]PortCheck{
							p3: {
								Desc:     "PartialToBackup step-1 port3 (NH#11 carries all T1, NH#16 idle)",
								InnerDst: innerDst,
								Rules: []BucketRule{
									{Label: "NH#11_T1(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1111}, DstMAC: MagicMAC1, WantWeight: 1.0},
									{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 0},
								},
							},
							p4: {
								Desc:     "PartialToBackup step-1 port4 (NH#15 only, zero T1 backup leak)",
								InnerDst: innerDst,
								Rules: []BucketRule{
									{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
									{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 1.0},
								},
							},
						},
					},
				},
				{
					ID:           "partialToBackupStep2",
					Desc:         "step-2: also shut port3 (NH#11 down, 1->0)",
					DownPortList: []string{"port3"},
					Expect: StepExpectation{
						CapturePorts:       []string{p4},
						LoadBalancePercent: []float64{0, 0, 0, 1},
						PortChecks: map[string]PortCheck{
							p4: {
								Desc:      "PartialToBackup step-2 port4 (T1 backup NH#14 : T2 primary NH#15 = 1:3)",
								InnerDst:  innerDst,
								Tolerance: 0.04,
								Rules: []BucketRule{
									{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0.25},
									{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 0.75},
								},
							},
						},
					},
				},
			},
		},
		{
			Desc:          "Backup independence: T1 backup (port4) viable while T2 primary and backup unviable (decap port1)",
			TestID:        "backupIndepT1BkpT2Decap",
			Layout:        LayoutBackupIndepA,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "backupIndepT1BkpT2Decap",
				DownPortList: []string{"port2", "port3"},
				Expect: StepExpectation{
					CapturePorts:       []string{p4, p1},
					LoadBalancePercent: []float64{0.75, 0, 0, 0.25},
					PortChecks: map[string]PortCheck{
						p4: {
							Desc:     "BackupIndepA port4 T1 backup (NH#14)",
							InnerDst: innerDst,
							Rules: []BucketRule{
								{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 1.0},
							},
						},
						p1: {
							Desc:     "BackupIndepA port1 T2 unencapsulated DEFAULT VRF fallback",
							InnerDst: innerDst,
							Unencap:  true,
						},
					},
				},
			}},
		},
		{
			Desc:          "Backup independence: T1 primary and backup unviable (decap port1) while T2 backup (port4) viable",
			TestID:        "backupIndepT1DecapT2Bkp",
			Layout:        LayoutBackupIndepB,
			TrafficDestIP: innerDst,
			Steps: []Step{{
				ID:           "backupIndepT1DecapT2Bkp",
				DownPortList: []string{"port2", "port3"},
				Expect: StepExpectation{
					CapturePorts:       []string{p4, p1},
					LoadBalancePercent: []float64{0.25, 0, 0, 0.75},
					PortChecks: map[string]PortCheck{
						p4: {
							Desc:     "BackupIndepB port4 T2 backup (NH#16)",
							InnerDst: innerDst,
							Rules: []BucketRule{
								{Label: t2BkpLbl, OuterIPs: t2BkpIPs, DstMAC: MagicMAC2, WantWeight: 1.0},
							},
						},
						p1: {
							Desc:     "BackupIndepB port1 T1 unencapsulated DEFAULT VRF fallback",
							InnerDst: innerDst,
							Unencap:  true,
						},
					},
				},
			}},
		},
	}, nil
}

// ResolveStepExpectation returns a copy of step.Expect adjusted for any active
// platform deviations in opts without mutating step, and adds idle-port PCAP
// checks for any UP port whose expected weight is 0. downPorts should contain
// all ports currently shut down (including ports brought down by prior steps in
// a multi-step scenario); if nil, step.DownPortList is used.
func ResolveStepExpectation(step Step, atePortNamelist []string, innerDst string, downPorts []string, opts DeviationOptions) (StepExpectation, error) {
	if len(atePortNamelist) < 4 {
		return StepExpectation{}, fmt.Errorf("need at least 4 ATE port names, got %d", len(atePortNamelist))
	}
	p1, p3, p4 := atePortNamelist[0], atePortNamelist[2], atePortNamelist[3]

	var exp StepExpectation
	resolved := false
	if opts.EncapTunnelShutBackupZeroTraffic {
		switch step.ID {
		case "primarySingle", "primaryBackupSingle", "primaryBackupRoutingSingle":
			exp = StepExpectation{
				CapturePorts:       []string{p3},
				LoadBalancePercent: []float64{0, 0, 1, 0},
				PortChecks: map[string]PortCheck{
					p3: {
						Desc:     step.ID + " port3 T2 primary (backup NHG zero-traffic deviation)",
						InnerDst: innerDst,
						Rules: []BucketRule{
							{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
						},
					},
				},
			}
			resolved = true
		case "partialToBackupStep2":
			exp = StepExpectation{
				CapturePorts:       []string{p4},
				LoadBalancePercent: []float64{0, 0, 0, 1},
				PortChecks: map[string]PortCheck{
					p4: {
						Desc:     "PartialToBackup step-2 port4 T2 primary only (backup NHG zero-traffic deviation)",
						InnerDst: innerDst,
						Rules: []BucketRule{
							{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 0},
							{Label: "NH#15_T2(MagicMAC2)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC2, WantWeight: 1.0},
						},
					},
				},
			}
			resolved = true
		case "primaryAll", "backupIndepT1BkpT2Decap", "backupIndepT1DecapT2Bkp":
			exp = StepExpectation{
				CapturePorts:       []string{p1},
				LoadBalancePercent: []float64{1, 0, 0, 0},
				PortChecks: map[string]PortCheck{
					p1: {
						Desc:     step.ID + " port1 unencapsulated fallback (backup NHG zero-traffic deviation)",
						InnerDst: innerDst,
						Unencap:  true,
					},
				},
			}
			resolved = true
		}
	}

	if !resolved && opts.ReducedECMPOnMixedEncapDecap {
		switch step.ID {
		case "primaryBackupSingle", "primaryBackupRoutingSingle":
			exp = StepExpectation{
				CapturePorts:       []string{p3},
				LoadBalancePercent: []float64{0, 0, 1, 0},
				PortChecks: map[string]PortCheck{
					p3: {
						Desc:     step.ID + " port3 T2 primary (reduced mixed ECMP deviation)",
						InnerDst: innerDst,
						Rules: []BucketRule{
							{Label: "NH#15_T2(MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF1112}, DstMAC: MagicMAC1, WantWeight: 1.0},
						},
					},
				},
			}
			resolved = true
		case "backupIndepT1BkpT2Decap":
			exp = StepExpectation{
				CapturePorts:       []string{p4},
				LoadBalancePercent: []float64{0, 0, 0, 1},
				PortChecks: map[string]PortCheck{
					p4: {
						Desc:     "BackupIndepA port4 T1 backup (reduced mixed ECMP deviation)",
						InnerDst: innerDst,
						Rules: []BucketRule{
							{Label: "NH#14_T1Bkp(203.0.113.100,MagicMAC1)", OuterIPs: []string{gribiIPv4EntryVRF2221}, DstMAC: MagicMAC1, WantWeight: 1.0},
						},
					},
				},
			}
			resolved = true
		case "backupIndepT1DecapT2Bkp":
			exp = StepExpectation{
				CapturePorts:       []string{p4},
				LoadBalancePercent: []float64{0, 0, 0, 1},
				PortChecks: map[string]PortCheck{
					p4: {
						Desc:     "BackupIndepB port4 T2 backup (reduced mixed ECMP deviation)",
						InnerDst: innerDst,
						Rules: []BucketRule{
							{
								Label:      t2BackupLabel(opts.AllowSecondaryT2OuterIP, "MagicMAC2"),
								OuterIPs:   t2BackupOuterIPs(opts.AllowSecondaryT2OuterIP),
								DstMAC:     MagicMAC2,
								WantWeight: 1.0,
							},
						},
					},
				},
			}
			resolved = true
		}
	}

	if !resolved {
		exp = cloneStepExpectation(step.Expect)
	}
	effectiveDown := downPorts
	if len(effectiveDown) == 0 {
		effectiveDown = step.DownPortList
	}
	addIdlePortChecks(&exp, atePortNamelist, effectiveDown, innerDst)
	return exp, nil
}

// AwaitPortOperStatus watches a DUT interface until its operational status
// matches wantStatus or the 2-minute timeout expires.
func AwaitPortOperStatus(t *testing.T, dut *ondatra.DUTDevice, portLabel, intfName string, wantStatus oc.E_Interface_OperStatus) (oc.E_Interface_OperStatus, bool) {
	t.Helper()
	t.Logf("Checking OperStatus for port %s", portLabel)
	val, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(intfName).OperStatus().State(), 2*time.Minute, func(val *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		v, present := val.Val()
		return present && v == wantStatus
	}).Await(t)
	var got oc.E_Interface_OperStatus
	if val != nil {
		got, _ = val.Val()
	}
	return got, ok
}

func awaitTimeout(ctx context.Context, t testing.TB, c *fluent.GRIBIClient, timeout time.Duration) error {
	t.Helper()
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

func isValidLoopbackUnicastIP(raw string, wantV4 bool) bool {
	ip := net.ParseIP(raw)
	if ip == nil {
		return false
	}
	if (ip.To4() != nil) != wantV4 {
		return false
	}
	return !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() && !ip.IsMulticast()
}

func firstValidLoopbackV4(addrs []*ygnmi.Value[*oc.Interface_Subinterface_Ipv4_Address]) string {
	for _, v := range addrs {
		if addr, ok := v.Val(); ok && isValidLoopbackUnicastIP(addr.GetIp(), true) {
			return addr.GetIp()
		}
	}
	return ""
}

func firstValidLoopbackV6(addrs []*ygnmi.Value[*oc.Interface_Subinterface_Ipv6_Address]) string {
	for _, v := range addrs {
		if addr, ok := v.Val(); ok && isValidLoopbackUnicastIP(addr.GetIp(), false) {
			return addr.GetIp()
		}
	}
	return ""
}

func networkInstanceNameFromPath(p *gpb.Path) string {
	for _, elem := range p.GetElem() {
		if elem.GetName() == "network-instance" {
			return elem.GetKey()["name"]
		}
	}
	return ""
}

func interfaceIDFromPath(p *gpb.Path) string {
	for _, elem := range p.GetElem() {
		if elem.GetName() == "interface" {
			return elem.GetKey()["id"]
		}
	}
	return ""
}

func loopbackSubifFromNIInterface(niIntf *oc.NetworkInstance_Interface, pathID, loopbackIntfName string) (uint32, bool) {
	if niIntf == nil {
		return 0, false
	}
	id := niIntf.GetId()
	if id == "" {
		id = pathID
	}
	if niIntf.GetInterface() != loopbackIntfName && id != loopbackIntfName && !strings.HasPrefix(id, loopbackIntfName+".") {
		return 0, false
	}
	if niIntf.Subinterface != nil {
		return niIntf.GetSubinterface(), true
	}
	if idxStr, hasDot := strings.CutPrefix(id, loopbackIntfName+"."); hasDot {
		if idx, err := strconv.ParseUint(idxStr, 10, 32); err == nil {
			return uint32(idx), true
		}
	}
	if id == loopbackIntfName || niIntf.GetInterface() == loopbackIntfName {
		return 0, true
	}
	return 0, false
}

func nonDefaultNILoopbackSubifs(t *testing.T, dut *ondatra.DUTDevice, loopbackIntfName string) map[uint32]bool {
	t.Helper()
	excluded := make(map[uint32]bool)
	defNI := deviations.DefaultNetworkInstance(dut)
	for _, intfVal := range gnmi.LookupAll(t, dut, gnmi.OC().NetworkInstanceAny().InterfaceAny().State()) {
		niName := networkInstanceNameFromPath(intfVal.Path)
		if niName == "" || niName == defNI || niName == "**iid" {
			continue
		}
		niIntf, ok := intfVal.Val()
		if !ok {
			continue
		}
		if subif, matched := loopbackSubifFromNIInterface(niIntf, interfaceIDFromPath(intfVal.Path), loopbackIntfName); matched {
			excluded[subif] = true
		}
	}
	return excluded
}

type loopbackSubifAddrs struct {
	index uint32
	v4    string
	v6    string
}

func selectLoopbackCandidate(candidates []loopbackSubifAddrs) (uint32, string, string, bool) {
	var fallback loopbackSubifAddrs
	var haveFallback bool
	for _, c := range candidates {
		if !isValidLoopbackUnicastIP(c.v4, true) {
			continue
		}
		if isValidLoopbackUnicastIP(c.v6, false) {
			return c.index, c.v4, c.v6, true
		}
		if !haveFallback {
			fallback = c
			haveFallback = true
		}
	}
	if haveFallback {
		return fallback.index, fallback.v4, "", true
	}
	return 0, "", "", false
}

func nextFreeLoopbackSubif(excluded, existing map[uint32]bool) (uint32, bool) {
	if !excluded[0] {
		return 0, true
	}
	for idx := uint32(1); idx < maxUserLoopbackSubif; idx++ {
		if !excluded[idx] && !existing[idx] {
			return idx, true
		}
	}
	return 0, false
}

// ResolveOrCreateLoopback ensures a loopback interface is available for the test,
// populating loopAttrs with its active IPv4/IPv6 addresses and returning the
// interface name and subinterface index. It prefers subinterface 0 when not bound
// to a non-default network instance, then falls back to another non-kernel
// (<16384) loopback subinterface in the default network instance (such as a
// pre-configured lo0.100 on Juniper). When no eligible subinterface has a valid
// unicast IPv4 address, it configures loopAttrs on subinterface 0 (when not
// excluded) or on the lowest unused non-excluded subinterface, without picking
// up non-unicast addresses such as 127.0.0.1.
func ResolveOrCreateLoopback(t *testing.T, dut *ondatra.DUTDevice, loopAttrs *attrs.Attributes) (string, uint32) {
	t.Helper()
	loopbackIntfName := netutil.LoopbackInterface(t, dut, 0)
	if _, ok := gnmi.Lookup(t, dut, gnmi.OC().Interface(loopbackIntfName).State()).Val(); !ok {
		return helpers.GetOrCreateLoopback(t, dut, 0, 0, loopAttrs), 0
	}

	excludedSubifs := nonDefaultNILoopbackSubifs(t, dut, loopbackIntfName)
	existingSubifs := make(map[uint32]bool)
	var nonZeroSubifs []uint32
	for _, idxVal := range gnmi.LookupAll(t, dut, gnmi.OC().Interface(loopbackIntfName).SubinterfaceAny().Index().State()) {
		idx, ok := idxVal.Val()
		if !ok {
			continue
		}
		existingSubifs[idx] = true
		// Skip unit 0 (handled explicitly first), kernel-internal subinterfaces (e.g. Junos lo0.16384),
		// and any subinterface assigned to a non-default / management network instance.
		if idx == 0 || idx >= maxUserLoopbackSubif || excludedSubifs[idx] {
			continue
		}
		nonZeroSubifs = append(nonZeroSubifs, idx)
	}
	sort.Slice(nonZeroSubifs, func(i, j int) bool { return nonZeroSubifs[i] < nonZeroSubifs[j] })

	var candidateIndices []uint32
	if !excludedSubifs[0] {
		candidateIndices = append(candidateIndices, 0)
	}
	candidateIndices = append(candidateIndices, nonZeroSubifs...)

	candidates := make([]loopbackSubifAddrs, 0, len(candidateIndices))
	for _, idx := range candidateIndices {
		sub := gnmi.OC().Interface(loopbackIntfName).Subinterface(idx)
		candidates = append(candidates, loopbackSubifAddrs{
			index: idx,
			v4:    firstValidLoopbackV4(gnmi.LookupAll(t, dut, sub.Ipv4().AddressAny().State())),
			v6:    firstValidLoopbackV6(gnmi.LookupAll(t, dut, sub.Ipv6().AddressAny().State())),
		})
	}
	if idx, v4, v6, ok := selectLoopbackCandidate(candidates); ok {
		loopAttrs.IPv4 = v4
		if v6 != "" {
			loopAttrs.IPv6 = v6
			t.Logf("Reusing existing loopback %s.%d addresses IPv4=%s IPv6=%s", loopbackIntfName, idx, loopAttrs.IPv4, loopAttrs.IPv6)
		} else {
			t.Logf("Reusing existing loopback %s.%d IPv4=%s", loopbackIntfName, idx, loopAttrs.IPv4)
		}
		return loopbackIntfName, idx
	}

	targetIdx, ok := nextFreeLoopbackSubif(excludedSubifs, existingSubifs)
	if !ok {
		t.Fatalf("No available loopback subinterface on %s outside non-default network instances", loopbackIntfName)
	}
	if !existingSubifs[targetIdx] {
		loopCfg := *loopAttrs
		loopCfg.Subinterface = targetIdx
		loIntf := loopCfg.NewOCInterface(loopbackIntfName, dut)
		loIntf.Type = oc.IETFInterfaces_InterfaceType_softwareLoopback
		gnmi.Update(t, dut, gnmi.OC().Interface(loopbackIntfName).Config(), loIntf)
		t.Logf("Created loopback subinterface %s.%d with IPv4=%s IPv6=%s", loopbackIntfName, targetIdx, loopAttrs.IPv4, loopAttrs.IPv6)
		return loopbackIntfName, targetIdx
	}

	lo := gnmi.OC().Interface(loopbackIntfName).Subinterface(targetIdx)
	gnmi.Update(t, dut, lo.Ipv4().Address(loopAttrs.IPv4).PrefixLength().Config(), uint8(loopAttrs.IPv4Len))
	t.Logf("Configured missing unicast IPv4 loopback address %s on %s.%d", loopAttrs.IPv4, loopbackIntfName, targetIdx)
	if v6 := firstValidLoopbackV6(gnmi.LookupAll(t, dut, lo.Ipv6().AddressAny().State())); v6 != "" {
		loopAttrs.IPv6 = v6
	} else {
		gnmi.Update(t, dut, lo.Ipv6().Address(loopAttrs.IPv6).PrefixLength().Config(), uint8(loopAttrs.IPv6Len))
		t.Logf("Configured missing unicast IPv6 loopback address %s on %s.%d", loopAttrs.IPv6, loopbackIntfName, targetIdx)
	}
	return loopbackIntfName, targetIdx
}

// TrafficCounters holds flow TX/RX packet counters alongside per-port received
// frame counters for a 4-link testbed snapshot.
type TrafficCounters struct {
	Tx           uint64
	Rx           uint64
	PortInFrames []uint64
}

// MaxControlPlaneFramesPerPoll is the largest per-port InFrames increase
// between two 1-second counter polls that is still treated as background
// control-plane traffic (IS-IS, BGP, ARP, LLDP) once a burst has stopped.
// Test traffic runs at 1000 pps, so frames still draining from a burst move
// the counters far more than this.
const MaxControlPlaneFramesPerPoll = 5

// MetricsSettled reports whether the counters in cur show that a traffic
// burst has fully drained since prev. Flow Tx and Rx must not change at all.
// Each port InFrames counter may grow by at most maxCtrlFrames to allow for
// background control-plane frames. When the counters have not settled, the
// returned string says which counter is still moving.
func MetricsSettled(prev, cur TrafficCounters, maxCtrlFrames uint64) (bool, string) {
	if cur.Tx != prev.Tx || cur.Rx != prev.Rx {
		return false, fmt.Sprintf("flow counters still moving (tx %d->%d, rx %d->%d)", prev.Tx, cur.Tx, prev.Rx, cur.Rx)
	}
	if len(cur.PortInFrames) != len(prev.PortInFrames) {
		return false, fmt.Sprintf("port counter count changed (%d->%d)", len(prev.PortInFrames), len(cur.PortInFrames))
	}
	for i := range cur.PortInFrames {
		if cur.PortInFrames[i] < prev.PortInFrames[i] {
			return false, fmt.Sprintf("port index %d InFrames went backwards (%d->%d)", i, prev.PortInFrames[i], cur.PortInFrames[i])
		}
		if d := cur.PortInFrames[i] - prev.PortInFrames[i]; d > maxCtrlFrames {
			return false, fmt.Sprintf("port index %d InFrames grew by %d in one poll (allowed control-plane budget %d)", i, d, maxCtrlFrames)
		}
	}
	return true, ""
}

// QuickBaselineExpectation trims a full baseline expectation to a single
// capture burst on fallbackPort (port1). It is used when the same layout was
// already fully PCAP-verified earlier in the run. The trimmed check still
// catches a failed or partial gRIBI install: such traffic falls back to the
// DEFAULT VRF and shows up as test packets on the idle port1 capture, as flow
// loss, or as a wrong port InFrames split.
func QuickBaselineExpectation(full StepExpectation, fallbackPort string) (StepExpectation, error) {
	chk, ok := full.PortChecks[fallbackPort]
	if !ok || !chk.Idle {
		return StepExpectation{}, fmt.Errorf("baseline has no idle check on fallback port %s", fallbackPort)
	}
	return StepExpectation{
		CapturePorts:       []string{fallbackPort},
		LoadBalancePercent: append([]float64(nil), full.LoadBalancePercent...),
		PortChecks:         map[string]PortCheck{fallbackPort: chk},
		Tolerance:          full.Tolerance,
	}, nil
}

func missingCountersError(flowName string, gotFlow, allowMissingFlow bool, portNames []string, gotPort []bool) error {
	var missing []string
	if !gotFlow && !allowMissingFlow {
		missing = append(missing, fmt.Sprintf("flow %q", flowName))
	}
	for i, p := range portNames {
		if i >= len(gotPort) || !gotPort[i] {
			missing = append(missing, fmt.Sprintf("port %q InFrames", p))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("unavailable OTG counters: %s", strings.Join(missing, ", "))
}

// flowPktCounters returns flow TX and RX packet counts when the OTG out-pkts
// leaf is present. A flow counters container without out-pkts is treated as
// unavailable, so a partial update cannot read as TX=0 and trigger a false
// counter-reset detection in BurstCounters. in-pkts may be absent: RX=0 is a
// legitimate value (for example, port1 fallback bursts that are counted from
// the capture), and a missing in-pkts can only surface as a loss or RX>TX
// failure, never hide loss.
func flowPktCounters(outPkts, inPkts *uint64) (tx, rx uint64, ok bool) {
	if outPkts == nil {
		return 0, 0, false
	}
	if inPkts != nil {
		rx = *inPkts
	}
	return *outPkts, rx, true
}

// ReadTrafficCounters reads flow TX/RX counters and per-port InFrames from OTG,
// retrying up to attempts times when any required counter is transiently
// unavailable. Set allowMissingFlow only for a flow's first pre-transmit
// snapshot (before its first START, when some OTG controllers do not yet emit a
// flow counter row and 0 is guaranteed exact). Returns an error if any required
// counter remains unavailable after retries.
func ReadTrafficCounters(t testing.TB, otgDev *otg.OTG, flowName string, portNames []string, allowMissingFlow bool, attempts int) (TrafficCounters, error) {
	t.Helper()
	if attempts < 1 {
		attempts = 1
	}
	c := TrafficCounters{
		PortInFrames: make([]uint64, len(portNames)),
	}
	gotFlow := false
	gotPort := make([]bool, len(portNames))

	for attempt := 0; attempt < attempts; attempt++ {
		if !gotFlow {
			if fc, ok := gnmi.Lookup(t, otgDev, gnmi.OTG().Flow(flowName).Counters().State()).Val(); ok && fc != nil {
				if tx, rx, ok := flowPktCounters(fc.OutPkts, fc.InPkts); ok {
					c.Tx, c.Rx = tx, rx
					gotFlow = true
				}
			}
		}
		for i, p := range portNames {
			if !gotPort[i] {
				if in, ok := gnmi.Lookup(t, otgDev, gnmi.OTG().Port(p).Counters().InFrames().State()).Val(); ok {
					c.PortInFrames[i] = in
					gotPort[i] = true
				}
			}
		}
		if err := missingCountersError(flowName, gotFlow, allowMissingFlow, portNames, gotPort); err == nil {
			return c, nil
		}
		if attempt+1 < attempts {
			time.Sleep(counterLookupRetryDelay)
		}
	}

	return c, missingCountersError(flowName, gotFlow, allowMissingFlow, portNames, gotPort)
}

func saturatingSub(a, b uint64) uint64 {
	if a >= b {
		return a - b
	}
	return 0
}

// BurstCounters computes per-burst TX, RX, and per-port received frame deltas
// from complete snapshots taken immediately before flow START, shortly after
// START (early in the burst), and after STOP once metrics stabilize.
//
// Some OTG controllers keep cumulative flow and port counters across per-flow
// FlowTransmit START calls with flow_names, whereas others reset counters to
// zero on every START. Detecting a reset via a mid-burst or post-burst drop
// below the pre-burst baseline keeps per-burst loss and port-distribution
// checks accurate under both behaviors without requiring mid-test PushConfig or
// StartProtocols calls.
func BurstCounters(before, mid, after TrafficCounters) TrafficCounters {
	flowReset := before.Tx > 0 && (mid.Tx < before.Tx || after.Tx < before.Tx)
	var out TrafficCounters
	if flowReset {
		out.Tx = after.Tx
		out.Rx = after.Rx
	} else {
		out.Tx = saturatingSub(after.Tx, before.Tx)
		out.Rx = saturatingSub(after.Rx, before.Rx)
	}

	n := len(after.PortInFrames)
	out.PortInFrames = make([]uint64, n)
	var beforeSum, midSum, afterSum uint64
	portDecreased := false
	for i := 0; i < n; i++ {
		var b, m uint64
		if i < len(before.PortInFrames) {
			b = before.PortInFrames[i]
		}
		if i < len(mid.PortInFrames) {
			m = mid.PortInFrames[i]
		}
		a := after.PortInFrames[i]
		beforeSum += b
		midSum += m
		afterSum += a
		if m < b || a < b {
			portDecreased = true
		}
	}
	portReset := beforeSum > 0 && (portDecreased || midSum < beforeSum || afterSum < beforeSum)
	for i := 0; i < n; i++ {
		var b uint64
		if i < len(before.PortInFrames) {
			b = before.PortInFrames[i]
		}
		if portReset {
			out.PortInFrames[i] = after.PortInFrames[i]
		} else {
			out.PortInFrames[i] = saturatingSub(after.PortInFrames[i], b)
		}
	}
	return out
}

// AwaitDefaultVRFIPv4Routes waits for each BGP-advertised prefix to appear in
// the DEFAULT VRF AFT with a non-zero next-hop group, returning an error if any
// prefix is missing when the timeout expires.
func AwaitDefaultVRFIPv4Routes(t *testing.T, dut *ondatra.DUTDevice, prefixes []string) error {
	t.Helper()
	defNI := deviations.DefaultNetworkInstance(dut)
	var missing []string
	for _, prefix := range prefixes {
		aft := gnmi.OC().NetworkInstance(defNI).Afts().Ipv4Entry(prefix)
		if _, ok := gnmi.Watch(t, dut, aft.State(), 60*time.Second, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			entry, present := val.Val()
			return present && entry.GetNextHopGroup() != 0
		}).Await(t); !ok {
			missing = append(missing, prefix)
		} else {
			t.Logf("Route %s installed in %s AFT", prefix, defNI)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("default VRF (%s) AFT routes not programmed within timeout: %s", defNI, strings.Join(missing, ", "))
	}
	return nil
}
