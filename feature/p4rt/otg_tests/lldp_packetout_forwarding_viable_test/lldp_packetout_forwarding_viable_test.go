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

// Package lldp_packetout_forwarding_viable_test implements P4RT-7.3: LLDP:
// PacketOut on forwarding-viable=false ports.
//
// The test verifies that a DUT keeps transmitting LLDP frames sent by a P4RT
// controller (PacketOut with egress_port metadata) on a port whose
// /interfaces/interface/config/forwarding-viable is false, on a singleton port
// (P4RT-7.3.1) and on an aggregate member port (P4RT-7.3.2), before the drain,
// while drained, and after forwarding-viable is restored to true.
//
// Every README section and step is referenced in the comments below by its
// README name (for example "README: Test environment setup" or "STEP S3").
package lldp_packetout_forwarding_viable_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"flag"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/cisco-open/go-p4/utils"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	p4infopb "github.com/p4lang/p4runtime/go/p4/config/v1"
	p4pb "github.com/p4lang/p4runtime/go/p4/v1"
)

var p4InfoFile = flag.String("p4info_file_location", "../../data/wbb.p4info.pb.txt", "Path to the p4info file.")

// README: Parameters. Every value below equals the README Parameters table.
const (
	testDeadline           = 30 * time.Minute       // test_deadline
	cleanupBudget          = 10 * time.Minute       // cleanup_budget
	cleanupRetries         = 3                      // cleanup_retries
	dutReachabilityTimeout = 120 * time.Second      // dut_reachability_timeout
	rpcTimeout             = 30 * time.Second       // rpc_timeout
	fvStateTimeout         = 60 * time.Second       // fv_state_timeout
	operStateTimeout       = 120 * time.Second      // oper_state_timeout
	p4rtDeviceIDBase       = uint64(1)              // p4rt_device_id
	p4rtElectionIDHigh     = uint64(0)              // p4rt_election_id (high)
	port1P4RTID            = uint32(1001)           // p4rt_port_id port-1
	port2P4RTID            = uint32(1002)           // p4rt_port_id port-2
	packetOutCount         = 50                     // packetout_count (N)
	packetOutInterval      = 100 * time.Millisecond // packetout_pacing: 10 messages/s
	packetRxWait           = 30 * time.Second       // packet_rx_wait
	captureDrainMargin     = 5 * time.Second        // capture_drain_margin
	lldpRxTolerance        = 0                      // lldp_rx_tolerance
	lacpFastTimeout        = 3 * time.Second        // lacp_fast_timeout

	ipv4PrefixLen   = 30
	lldpTTL         = 120
	lldpTablePrio   = 1
	pipelineCookie  = 159
	streamName      = "p4rt73"
	tagPrefix       = "p4rt73"
	subinterfaceIdx = 0

	// PacketOut metadata IDs of the WBB P4Info controller_packet_metadata
	// "packet_out": egress_port (1) and submit_to_ingress (2).
	packetOutEgressPortID      = uint32(1)
	packetOutSubmitToIngressID = uint32(2)

	// README subtest and step IDs.
	subtestSingleton = "P4RT-7.3.1"
	subtestLAG       = "P4RT-7.3.2"
)

// cleanupBackoff is the README cleanup_retries backoff (5 s, 10 s, 20 s).
var cleanupBackoff = []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}

var (
	// README: Controller-generated LLDP frames.
	lldpDstMAC    = net.HardwareAddr{0x01, 0x80, 0xc2, 0x00, 0x00, 0x0e}
	controllerMAC = net.HardwareAddr{0x00, 0xaa, 0x00, 0xaa, 0x00, 0xaa}

	// README: Test environment setup (DUT and ATE addressing).
	dutPort1 = attrs.Attributes{IPv4: "192.0.2.1", IPv4Len: ipv4PrefixLen}
	atePort1 = attrs.Attributes{Name: "atePort1", MAC: "02:00:01:01:01:01", IPv4: "192.0.2.2", IPv4Len: ipv4PrefixLen}
	dutLAG   = attrs.Attributes{IPv4: "192.0.2.5", IPv4Len: ipv4PrefixLen}
	ateLAG   = attrs.Attributes{Name: "ateLAG", MAC: "02:00:02:01:01:01", IPv4: "192.0.2.6", IPv4Len: ipv4PrefixLen}
	// ateLAGMemberMAC is the MAC of the single ATE aggregate member port.
	ateLAGMemberMAC = "02:00:02:01:01:02"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// -----------------------------------------------------------------------------
// README: Verdict rules.
// -----------------------------------------------------------------------------

// verdict is a README step outcome.
type verdict string

const (
	verdictPass   verdict = "PASS"
	verdictFail   verdict = "FAIL"
	verdictNotRun verdict = "NOT RUN"
)

// stepLog records README step verdicts for one subtest and logs each step as
// "P4RT-7.3.<x> STEP <id>: PASS|FAIL|NOT RUN - <reason>".
type stepLog struct {
	subtest string

	mu       sync.Mutex
	verdicts []verdict
}

func newStepLog(subtest string) *stepLog {
	return &stepLog{subtest: subtest}
}

// record logs one step verdict. FAIL steps fail the subtest. NOT RUN steps are
// only logged, because the step that caused them has already failed.
func (l *stepLog) record(t testing.TB, id string, v verdict, format string, args ...any) {
	t.Helper()
	msg := fmt.Sprintf("%s STEP %s: %s - %s", l.subtest, id, v, fmt.Sprintf(format, args...))
	l.mu.Lock()
	l.verdicts = append(l.verdicts, v)
	l.mu.Unlock()
	if v == verdictFail {
		t.Error(msg)
		return
	}
	t.Log(msg)
}

// notRun logs every id as NOT RUN with the same reason.
func (l *stepLog) notRun(t testing.TB, reason string, ids ...string) {
	t.Helper()
	for _, id := range ids {
		l.record(t, id, verdictNotRun, "%s", reason)
	}
}

// summary returns the subtest verdict: PASS only if every step passed.
func (l *stepLog) summary() verdict {
	l.mu.Lock()
	defer l.mu.Unlock()
	return subtestVerdict(l.verdicts)
}

// subtestVerdict implements "A subtest passes only if all of its steps are
// PASS. Any other outcome makes the subtest fail."
func subtestVerdict(vs []verdict) verdict {
	if len(vs) == 0 {
		return verdictFail
	}
	for _, v := range vs {
		if v != verdictPass {
			return verdictFail
		}
	}
	return verdictPass
}

// fvStateMatches implements the README forwarding-viable state rule: false
// must always be reported explicitly, and a missing value for an expected
// default true is accepted only under missing_value_for_defaults. The same
// rule is used for /lldp/state/enabled when its expected value is true.
func fvStateMatches(got, present, want, missingDefaultOK bool) bool {
	if !present {
		return want && missingDefaultOK
	}
	return got == want
}

// -----------------------------------------------------------------------------
// README: Controller-generated LLDP frames and capture counting.
// -----------------------------------------------------------------------------

// packetOutRequest returns the README PacketOut for one LLDP frame: metadata
// egress_port (id 1) = the target port's p4rt_port_id and submit_to_ingress
// (id 2) = 0.
func packetOutRequest(payload []byte, egressPortID uint32) *p4pb.StreamMessageRequest {
	return &p4pb.StreamMessageRequest{
		Update: &p4pb.StreamMessageRequest_Packet{
			Packet: &p4pb.PacketOut{
				Payload: payload,
				Metadata: []*p4pb.PacketMetadata{
					{MetadataId: packetOutEgressPortID, Value: []byte(strconv.FormatUint(uint64(egressPortID), 10))},
					{MetadataId: packetOutSubmitToIngressID, Value: []byte{0}},
				},
			},
		},
	}
}

// stepTag returns the Port ID TLV tag "p4rt73-<step>-<seq>".
func stepTag(step string, seq int) string {
	return fmt.Sprintf("%s-%s-%d", tagPrefix, step, seq)
}

// buildLLDPFrame returns an LLDP frame with destination 01:80:c2:00:00:0e,
// source and Chassis ID (subtype 4, MAC) = src, Port ID (subtype 7, local) =
// portID, TTL 120 and End TLV.
func buildLLDPFrame(src net.HardwareAddr, portID string) ([]byte, error) {
	buf := gopacket.NewSerializeBuffer()
	opts := gopacket.SerializeOptions{FixLengths: true}
	eth := &layers.Ethernet{
		SrcMAC:       src,
		DstMAC:       lldpDstMAC,
		EthernetType: layers.EthernetTypeLinkLayerDiscovery,
	}
	lldp := &layers.LinkLayerDiscovery{
		ChassisID: layers.LLDPChassisID{Subtype: layers.LLDPChassisIDSubTypeMACAddr, ID: []byte(src)},
		PortID:    layers.LLDPPortID{Subtype: layers.LLDPPortIDSubtypeLocal, ID: []byte(portID)},
		TTL:       lldpTTL,
	}
	if err := gopacket.SerializeLayers(buf, opts, eth, lldp); err != nil {
		return nil, fmt.Errorf("serializing LLDP frame %q: %w", portID, err)
	}
	return buf.Bytes(), nil
}

// frameTally is the result of counting the frames of one send step in one
// ATE port capture.
type frameTally struct {
	// bySeq counts frames of this step by sequence number.
	bySeq map[int]int
	// stepFrames is the total number of frames tagged with this step.
	stepFrames int
	// otherStepFrames counts controller LLDP frames tagged with another step.
	otherStepFrames int
	// total is the number of frames of any kind in the capture.
	total int
}

// countLLDPFrames parses a PCAP capture and counts the controller LLDP frames
// (EtherType 0x88cc, destination 01:80:c2:00:00:0e, source src) whose Port ID
// TLV starts with tagPrefix. Frames tagged "<tagPrefix>-<step>-<seq>" are
// counted per sequence number; frames tagged with another step are counted in
// otherStepFrames. All other frames are ignored.
func countLLDPFrames(pcap []byte, src net.HardwareAddr, step string) (frameTally, error) {
	tally := frameTally{bySeq: map[int]int{}}
	if len(pcap) == 0 {
		return tally, nil
	}
	r, err := pcapgo.NewReader(bytes.NewReader(pcap))
	if err != nil {
		return tally, fmt.Errorf("opening capture: %w", err)
	}
	stepPrefix := tagPrefix + "-" + step + "-"
	for {
		data, _, err := r.ReadPacketData()
		if errors.Is(err, io.EOF) {
			return tally, nil
		}
		if err != nil {
			return tally, fmt.Errorf("reading capture: %w", err)
		}
		tally.total++
		pkt := gopacket.NewPacket(data, r.LinkType(), gopacket.Default)
		ethLayer, ok := pkt.Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
		if !ok || ethLayer.EthernetType != layers.EthernetTypeLinkLayerDiscovery {
			continue
		}
		if !bytes.Equal(ethLayer.DstMAC, lldpDstMAC) || !bytes.Equal(ethLayer.SrcMAC, src) {
			continue
		}
		lldpLayer, ok := pkt.Layer(layers.LayerTypeLinkLayerDiscovery).(*layers.LinkLayerDiscovery)
		if !ok {
			continue
		}
		portID := string(lldpLayer.PortID.ID)
		switch {
		case strings.HasPrefix(portID, stepPrefix):
			seq, err := strconv.Atoi(strings.TrimPrefix(portID, stepPrefix))
			if err != nil {
				tally.otherStepFrames++
				continue
			}
			tally.bySeq[seq]++
			tally.stepFrames++
		case strings.HasPrefix(portID, tagPrefix+"-"):
			tally.otherStepFrames++
		}
	}
}

// evaluateSend implements the README send-step pass rules for the target and
// the other ATE port. It returns PASS or FAIL and a reason.
func evaluateSend(target, other frameTally, n, tolerance int) (verdict, string) {
	missing := 0
	duplicates := 0
	for seq := 1; seq <= n; seq++ {
		switch c := target.bySeq[seq]; {
		case c == 0:
			missing++
		case c > 1:
			duplicates++
		}
	}
	unexpectedSeq := 0
	for seq := range target.bySeq {
		if seq < 1 || seq > n {
			unexpectedSeq++
		}
	}
	switch {
	case duplicates > 0:
		return verdictFail, fmt.Sprintf("FAIL (duplicates): %d sequence numbers received more than once", duplicates)
	case other.stepFrames > 0:
		return verdictFail, fmt.Sprintf("FAIL (wrong egress port): %d frames of the step on the other ATE port", other.stepFrames)
	case target.otherStepFrames > 0 || unexpectedSeq > 0:
		return verdictFail, fmt.Sprintf("%d frames tagged with a different step on the target ATE port", target.otherStepFrames+unexpectedSeq)
	case missing > tolerance:
		return verdictFail, fmt.Sprintf("%d of %d frames received on the target ATE port (%d missing, tolerance %d)", n-missing, n, missing, tolerance)
	}
	return verdictPass, fmt.Sprintf("%d of %d unique frames on the target ATE port, 0 on the other ATE port", n-missing, n)
}

// -----------------------------------------------------------------------------
// README: change journal and cleanup helpers.
// -----------------------------------------------------------------------------

// journalEntry is one journaled DUT change: how to revert it and how to verify
// the revert.
type journalEntry struct {
	step   int // README Cleanup step that reverts the change.
	desc   string
	revert func(ctx context.Context) error
	verify func(ctx context.Context) error
	// timeout bounds one revert or verify attempt; zero means a few RPCs
	// (3 x rpc_timeout). Entries that wait for state set a longer bound.
	timeout time.Duration
}

// attemptTimeout returns the bound of one revert or verify attempt.
func (je journalEntry) attemptTimeout() time.Duration {
	if je.timeout > 0 {
		return je.timeout
	}
	return 3 * rpcTimeout
}

// changeJournal records every DUT change before it is applied. Cleanup reverts
// the entries in reverse order.
type changeJournal struct {
	mu      sync.Mutex
	entries []journalEntry
	// notes lists leaves retained by the DUT after their revert (README
	// Cleanup rules), logged by Cleanup Step 9.
	notes []string
}

func (j *changeJournal) note(s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, n := range j.notes {
		if n == s {
			return
		}
	}
	j.notes = append(j.notes, s)
}

func (j *changeJournal) retainedNotes() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.notes...)
}

func (j *changeJournal) add(e journalEntry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, e)
}

// reversed returns the journal entries in revert (reverse) order.
func (j *changeJournal) reversed() []journalEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]journalEntry, len(j.entries))
	for i, e := range j.entries {
		out[len(j.entries)-1-i] = e
	}
	return out
}

// readConfig reads a configuration leaf with gNMI Get type CONFIG (README:
// "Configuration leaves are read with Get type CONFIG, so absent means not
// configured through OpenConfig").
func readConfig[T any](ctx context.Context, c *ygnmi.Client, q ygnmi.ConfigQuery[T]) (*ygnmi.Value[T], error) {
	return ygnmi.Lookup(ctx, c, q, ygnmi.WithUseGet())
}

// journalLeaf records the baseline of a config leaf (value or absence, read
// with Get type CONFIG) before the test writes it. On revert, a leaf that was
// absent is deleted and a leaf that was present is written back.
// retainRule reports whether a leaf that was absent at baseline, but is still
// reported by the DUT after its revert, counts as restored (README Cleanup
// rules): a mandatory leaf whose delete the DUT rejects and that keeps the
// value the test wrote, or a leaf that only shows its YANG default. The string
// explains why it was retained.
type retainRule[T any] func(got T, deleteRejected bool) (bool, string)

// journalLeaf records the baseline of a config leaf (value or absence, read
// with Get type CONFIG) before the test writes it. On revert, a leaf that was
// absent is deleted and a leaf that was present is written back. An optional
// retainRule accepts a leaf the DUT keeps after the delete (see retainRule).
func journalLeaf[T any](ctx context.Context, c *ygnmi.Client, j *changeJournal, step int, desc string, q ygnmi.ConfigQuery[T], retain ...retainRule[T]) error {
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	base, err := readConfig(rctx, c, q)
	if err != nil {
		return fmt.Errorf("reading baseline of %s: %w", desc, err)
	}
	baseVal, present := base.Val()
	var mu sync.Mutex
	deleteRejected := false
	j.add(journalEntry{
		step: step,
		desc: desc,
		revert: func(ctx context.Context) error {
			if present {
				_, err := ygnmi.Replace(ctx, c, q, baseVal)
				return err
			}
			// Absent at baseline: delete only if it is present now, so a
			// test that stopped before applying the change does not issue a
			// delete for something that was never written.
			err := deleteIfPresent(ctx, c, q)
			mu.Lock()
			deleteRejected = err != nil
			mu.Unlock()
			return err
		},
		verify: func(ctx context.Context) error {
			cur, err := readConfig(ctx, c, q)
			if err != nil {
				return err
			}
			got, ok := cur.Val()
			if ok && !present {
				mu.Lock()
				rejected := deleteRejected
				mu.Unlock()
				for _, r := range retain {
					if keep, why := r(got, rejected); keep {
						j.note(fmt.Sprintf("%s: retained by DUT (%s), value %v", desc, why, got))
						return nil
					}
				}
			}
			if ok != present {
				return fmt.Errorf("%s: present = %t, baseline present = %t", desc, ok, present)
			}
			if present && !reflect.DeepEqual(got, baseVal) {
				return fmt.Errorf("%s: value = %v, baseline = %v", desc, got, baseVal)
			}
			return nil
		},
	})
	return nil
}

// deleteIfPresent deletes a configuration path only if gNMI Get type CONFIG
// reports it present (README Cleanup rules: every action is idempotent).
func deleteIfPresent[T any](ctx context.Context, c *ygnmi.Client, q ygnmi.ConfigQuery[T]) error {
	cur, err := readConfig(ctx, c, q)
	if err != nil {
		return err
	}
	if !cur.IsPresent() {
		return nil
	}
	_, err = ygnmi.Delete(ctx, c, q)
	return err
}

// callWithTimeout runs fn and returns its error, or a timeout error after
// timeout. It is used for P4RT client calls that do not take a context. The
// goroutine exits as soon as fn returns; the result channel is buffered so it
// never blocks.
func callWithTimeout(timeout time.Duration, desc string, fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(timeout):
		return fmt.Errorf("%s did not complete within %v", desc, timeout)
	}
}

// retryCleanup runs one cleanup action up to cleanupRetries times, each attempt
// bounded by attemptTimeout (rpc_timeout for a single RPC, plus the README
// wait bound, such as fv_state_timeout or oper_state_timeout, when the action
// waits for state), with the README backoff, waiting for the DUT to answer
// before each retry.
func retryCleanup(ctx context.Context, c *ygnmi.Client, desc string, attemptTimeout time.Duration, fn func(ctx context.Context) error) error {
	var err error
	for attempt := 0; attempt < cleanupRetries; attempt++ {
		actx, cancel := context.WithTimeout(ctx, attemptTimeout)
		err = fn(actx)
		cancel()
		if err == nil {
			return nil
		}
		if attempt == cleanupRetries-1 {
			break
		}
		select {
		case <-time.After(cleanupBackoff[attempt]):
		case <-ctx.Done():
			return fmt.Errorf("%s: cleanup budget exhausted: %v (last error: %v)", desc, ctx.Err(), err)
		}
		awaitDUTReachable(ctx, c)
	}
	return fmt.Errorf("%s: %v", desc, err)
}

// awaitDUTReachable waits up to dut_reachability_timeout for the DUT gNMI
// service to answer a read.
func awaitDUTReachable(ctx context.Context, c *ygnmi.Client) {
	rctx, cancel := context.WithTimeout(ctx, dutReachabilityTimeout)
	defer cancel()
	_, _ = ygnmi.Lookup(rctx, c, gnmi.OC().System().BootTime().State())
}

// -----------------------------------------------------------------------------
// Test environment.
// -----------------------------------------------------------------------------

// p4rtSession is one primary P4RT controller connection (one per device ID).
type p4rtSession struct {
	client     *p4rt_client.P4RTClient
	deviceID   uint64
	electionID *p4pb.Uint128
	tableID    uint32
}

// verifyPrimary implements the README entry condition "The P4RT controller
// is primary on every device ID" without sending anything to the DUT: the
// stream must be open (checked by the caller) and any arbitration update the
// DUT sent since setup (for example a preemption by another controller) must
// report status OK. The queued updates are read without blocking.
func verifyPrimary(sess *p4rtSession) error {
	name := streamName
	for {
		_, arb, err := sess.client.StreamChannelGetArbitrationResp(&name, 0)
		if err != nil {
			return fmt.Errorf("device %d: reading arbitration updates: %v", sess.deviceID, err)
		}
		if arb == nil {
			return nil
		}
		if arb.Arb == nil {
			continue
		}
		if s := arb.Arb.GetStatus(); s.GetCode() != 0 {
			return fmt.Errorf("device %d: controller is not primary (arbitration update status code %d: %s)", sess.deviceID, s.GetCode(), s.GetMessage())
		}
	}
}

// testEnv holds the state shared by setup, subtests and cleanup.
type testEnv struct {
	dut      *ondatra.DUTDevice
	ate      *ondatra.ATEDevice
	dutC     *ygnmi.Client
	journal  *changeJournal
	deadline time.Time

	port1, port2 string // DUT port names.
	atePort1ID   string // ATE port IDs.
	atePort2ID   string
	lagName      string
	ni           string

	// sessions maps a DUT port name to the P4RT session of its device ID.
	sessions map[string]*p4rtSession
	// ateConfigured is set once the ATE configuration is pushed.
	ateConfigured bool
	// icByPort maps a DUT port name to the integrated circuit hosting it,
	// and ics lists those integrated circuits in ascending name order.
	icByPort map[string]string
	ics      []string

	// cleanupDeadline is the end of cleanup_budget, set when the first
	// cleanup action starts; all cleanup actions share it.
	cleanupOnce     sync.Once
	cleanupDeadline time.Time

	// Baseline values recorded before any change.
	baseBootTime     uint64
	baseOperStatus   map[string]oc.E_Interface_OperStatus
	baseLLDPState    bool
	baseLLDPPresent  bool
	baseNodeIDs      map[string]*ygnmi.Value[uint64]
	missingDefaultOK bool
}

// withinBudget reports whether need still fits in the remaining test_deadline.
func (e *testEnv) withinBudget(need time.Duration) bool {
	return time.Until(e.deadline) >= need
}

// cleanupContext returns a context bounded by the shared cleanup_budget. The
// budget starts when the first cleanup action runs and is shared by every
// cleanup action, so the whole Cleanup completes within cleanup_budget.
func (e *testEnv) cleanupContext() (context.Context, context.CancelFunc) {
	e.cleanupOnce.Do(func() { e.cleanupDeadline = time.Now().Add(cleanupBudget) })
	return context.WithDeadline(context.Background(), e.cleanupDeadline)
}

// awaitFV waits up to fv_state_timeout for
// /interfaces/interface/state/forwarding-viable to match want, using the
// README forwarding-viable state rule.
func (e *testEnv) awaitFV(ctx context.Context, port string, want bool) error {
	wctx, cancel := context.WithTimeout(ctx, fvStateTimeout)
	defer cancel()
	last, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Interface(port).ForwardingViable().State(), func(v *ygnmi.Value[bool]) error {
		got, present := v.Val()
		if fvStateMatches(got, present, want, e.missingDefaultOK) {
			return nil
		}
		return ygnmi.Continue
	}).Await()
	if err != nil {
		got, present := false, false
		if last != nil {
			got, present = last.Val()
		}
		return fmt.Errorf("%s forwarding-viable state = %v (present %t), want %v within %v: %v", port, got, present, want, fvStateTimeout, err)
	}
	return nil
}

// setFV sets /interfaces/interface/config/forwarding-viable on port.
func (e *testEnv) setFV(ctx context.Context, port string, v bool) error {
	sctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	if _, err := ygnmi.Update(sctx, e.dutC, gnmi.OC().Interface(port).ForwardingViable().Config(), v); err != nil {
		return fmt.Errorf("setting forwarding-viable=%v on %s: %v", v, port, err)
	}
	return nil
}

// awaitOperUp waits up to oper_state_timeout for oper-status UP on intf.
func (e *testEnv) awaitOperUp(ctx context.Context, intf string) error {
	wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
	defer cancel()
	_, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Interface(intf).OperStatus().State(), func(v *ygnmi.Value[oc.E_Interface_OperStatus]) error {
		if s, ok := v.Val(); ok && s == oc.Interface_OperStatus_UP {
			return nil
		}
		return ygnmi.Continue
	}).Await()
	if err != nil {
		return fmt.Errorf("%s oper-status not UP within %v: %v", intf, operStateTimeout, err)
	}
	return nil
}

// awaitMemberInSync waits up to oper_state_timeout for the LACP member port2
// of lag1 to be IN_SYNC (and, when full is true, collecting and distributing).
func (e *testEnv) awaitMemberInSync(ctx context.Context, full bool) error {
	wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
	defer cancel()
	_, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Lacp().Interface(e.lagName).Member(e.port2).State(), func(v *ygnmi.Value[*oc.Lacp_Interface_Member]) error {
		m, ok := v.Val()
		if !ok || m.GetSynchronization() != oc.Lacp_LacpSynchronizationType_IN_SYNC {
			return ygnmi.Continue
		}
		if full && (!m.GetCollecting() || !m.GetDistributing()) {
			return ygnmi.Continue
		}
		return nil
	}).Await()
	if err != nil {
		return fmt.Errorf("LACP member %s of %s not IN_SYNC within %v: %v", e.port2, e.lagName, operStateTimeout, err)
	}
	return nil
}

// errStateLeft is returned by an observation predicate when a watched state
// leaves its required value.
var errStateLeft = errors.New("state left the required value")

// observeStable watches q for window and fails if ok(value) is false at any
// time during the window.
func observeStable[T any](ctx context.Context, c *ygnmi.Client, q ygnmi.SingletonQuery[T], window time.Duration, ok func(T, bool) bool) error {
	wctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	_, err := ygnmi.Watch(wctx, c, q, func(v *ygnmi.Value[T]) error {
		if !ok(v.Val()) {
			return errStateLeft
		}
		return ygnmi.Continue
	}).Await()
	if errors.Is(err, errStateLeft) {
		return err
	}
	if wctx.Err() != nil {
		// The window expired with no transition: the state stayed stable.
		return nil
	}
	return err
}

// streamTerminated reports a P4RT stream termination without blocking.
func streamTerminated(client *p4rt_client.P4RTClient) error {
	if client.StreamTermErr == nil {
		return nil
	}
	select {
	case ste := <-client.StreamTermErr:
		if ste == nil {
			return errors.New("P4RT stream terminated")
		}
		return fmt.Errorf("P4RT stream terminated: %v", ste.StreamErr)
	default:
		return nil
	}
}

// -----------------------------------------------------------------------------
// README: Test environment setup.
// -----------------------------------------------------------------------------

func TestLLDPPacketOutForwardingViable(t *testing.T) {
	ctx := t.Context()
	e := &testEnv{
		dut:            ondatra.DUT(t, "dut"),
		ate:            ondatra.ATE(t, "ate"),
		journal:        &changeJournal{},
		deadline:       time.Now().Add(testDeadline),
		baseOperStatus: map[string]oc.E_Interface_OperStatus{},
		baseNodeIDs:    map[string]*ygnmi.Value[uint64]{},
		sessions:       map[string]*p4rtSession{},
		icByPort:       map[string]string{},
	}
	// README: Connect DUT port-1 to ATE port-1 and DUT port-2 to ATE port-2.
	e.port1 = e.dut.Port(t, "port1").Name()
	e.port2 = e.dut.Port(t, "port2").Name()
	e.atePort1ID = e.ate.Port(t, "port1").ID()
	e.atePort2ID = e.ate.Port(t, "port2").ID()
	e.ni = deviations.DefaultNetworkInstance(e.dut)
	e.missingDefaultOK = deviations.MissingValueForDefaults(e.dut)

	dutC, err := ygnmi.NewClient(e.dut.RawAPIs().GNMI(t), ygnmi.WithTarget(e.dut.Name()))
	if err != nil {
		t.Fatalf("FAIL (setup): creating gNMI client: %v", err)
	}
	e.dutC = dutC

	// README: Record the DUT baseline before any change. If the baseline
	// cannot be read, the test stops with FAIL (setup) before any
	// configuration is pushed.
	e.recordBaseline(ctx, t)

	// README: Register cleanup before any configuration is pushed (Cleanup
	// Steps 4-9 run last; Steps 1-2 are registered again at the end of setup
	// so that they run before the P4RT cleanups of Step 3).
	t.Cleanup(func() { e.cleanupRevertAndVerify(t) })
	undrainOnce := &sync.Once{}
	ateStopOnce := &sync.Once{}
	t.Cleanup(func() { undrainOnce.Do(func() { e.cleanupUndrain(t) }) })
	t.Cleanup(func() { ateStopOnce.Do(func() { e.cleanupStopATE(t) }) })
	t.Log("README Setup: cleanup registered before any configuration is pushed")

	e.configureDUT(ctx, t)
	e.configureATE(t)
	e.verifySetupState(ctx, t)
	e.configureP4RT(ctx, t)

	// README: Cleanup Steps 1 and 2 run first: registered last (LIFO).
	t.Cleanup(func() { undrainOnce.Do(func() { e.cleanupUndrain(t) }) })
	t.Cleanup(func() { ateStopOnce.Do(func() { e.cleanupStopATE(t) }) })

	t.Run(subtestSingleton, func(t *testing.T) { e.testSingletonDrain(t) })
	t.Run(subtestLAG, func(t *testing.T) { e.testAggregateMemberDrain(t) })
}

// recordBaseline implements README "Record the DUT baseline".
func (e *testEnv) recordBaseline(ctx context.Context, t *testing.T) {
	t.Helper()
	// Every read has its own rpc_timeout context, so a slow read (for
	// example the integrated-circuit discovery below) never consumes the
	// budget of the next one.
	rctx := func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, rpcTimeout) }

	c1, cancel1 := rctx()
	bt, err := ygnmi.Get(c1, e.dutC, gnmi.OC().System().BootTime().State())
	cancel1()
	if err != nil {
		t.Fatalf("FAIL (setup): reading /system/state/boot-time: %v", err)
	}
	e.baseBootTime = bt

	for _, p := range []string{e.port1, e.port2} {
		c2, cancel2 := rctx()
		s, err := ygnmi.Get(c2, e.dutC, gnmi.OC().Interface(p).OperStatus().State())
		cancel2()
		if err != nil {
			t.Fatalf("FAIL (setup): reading oper-status of %s: %v", p, err)
		}
		e.baseOperStatus[p] = s
	}

	c3, cancel3 := rctx()
	lv, err := ygnmi.Lookup(c3, e.dutC, gnmi.OC().Lldp().Enabled().State())
	cancel3()
	if err != nil {
		t.Fatalf("FAIL (setup): reading /lldp/state/enabled: %v", err)
	}
	e.baseLLDPState, e.baseLLDPPresent = lv.Val()

	// README: an aggregate interface name that is not present in the
	// baseline is chosen for lag1.
	e.lagName = netutil.NextAggregateInterface(t, e.dut)
	t.Logf("README Setup: baseline recorded (boot-time %d, oper-status %v, /lldp/state/enabled %v present %t); lag1 = %s, network instance = %s",
		e.baseBootTime, e.baseOperStatus, e.baseLLDPState, e.baseLLDPPresent, e.lagName, e.ni)

	// README: Configure P4RT - discover the integrated circuit hosting each
	// DUT port (hardware-port -> component parent -> type
	// INTEGRATED_CIRCUIT), and record the baseline node-id (value or absent,
	// Get type CONFIG) of each one before any change.
	nodes := p4rtutils.P4RTNodesByPort(t, e.dut)
	seen := map[string]bool{}
	for portID, portName := range map[string]string{"port1": e.port1, "port2": e.port2} {
		ic, ok := nodes[portID]
		if !ok {
			t.Fatalf("FAIL (setup): no integrated circuit found for DUT %s (%s)", portID, portName)
		}
		e.icByPort[portName] = ic
		if !seen[ic] {
			seen[ic] = true
			e.ics = append(e.ics, ic)
		}
	}
	sort.Strings(e.ics)
	for _, ic := range e.ics {
		c4, cancel4 := rctx()
		base, err := readConfig(c4, e.dutC, gnmi.OC().Component(ic).IntegratedCircuit().NodeId().Config())
		cancel4()
		if err != nil {
			t.Fatalf("FAIL (setup): reading baseline node-id of %s: %v", ic, err)
		}
		e.baseNodeIDs[ic] = base
	}
	t.Logf("README Setup: integrated circuits %v (by port %v), baseline node-id recorded", e.ics, e.icByPort)
}

// configureDUT implements the README DUT configuration bullets. Every change
// is journaled before it is applied.
func (e *testEnv) configureDUT(ctx context.Context, t *testing.T) {
	t.Helper()
	j := e.journal
	c := e.dutC
	must := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("FAIL (setup): %s: %v", what, err)
		}
	}
	set := func(what string, fn func(ctx context.Context) error) {
		t.Helper()
		sctx, cancel := context.WithTimeout(ctx, rpcTimeout)
		defer cancel()
		must(fn(sctx), what)
	}

	// Journal the port leaves written below (Cleanup Step 8 reverts them):
	// type, enabled and id on DUT port-1 and port-2, forwarding-viable on
	// DUT port-1 and port-2 (written by the drain/undrain steps), and port
	// speed only under the explicit_port_speed deviation. type is mandatory
	// on some DUTs once an interface is configured: if it was absent at
	// baseline and the DUT rejects its delete while keeping ethernetCsmacd,
	// it counts as restored (README Cleanup rules). forwarding-viable that
	// only shows its YANG default true also counts as restored.
	keepType := retainRule[oc.E_IETFInterfaces_InterfaceType](func(got oc.E_IETFInterfaces_InterfaceType, rejected bool) (bool, string) {
		return rejected && got == oc.IETFInterfaces_InterfaceType_ethernetCsmacd, "mandatory leaf, delete rejected"
	})
	keepFVDefault := retainRule[bool](func(got bool, _ bool) (bool, string) {
		return got, "YANG default true"
	})
	for _, p := range []string{e.port1, e.port2} {
		path := gnmi.OC().Interface(p)
		must(journalLeaf(ctx, c, j, 8, p+" config/type", path.Type().Config(), keepType), "journal type")
		must(journalLeaf(ctx, c, j, 8, p+" config/enabled", path.Enabled().Config()), "journal enabled")
		must(journalLeaf(ctx, c, j, 8, p+" config/id", path.Id().Config()), "journal id")
		must(journalLeaf(ctx, c, j, 8, p+" config/forwarding-viable", path.ForwardingViable().Config(), keepFVDefault), "journal forwarding-viable")
		if deviations.ExplicitPortSpeed(e.dut) {
			must(journalLeaf(ctx, c, j, 8, p+" ethernet/config/port-speed", path.Ethernet().PortSpeed().Config()), "journal port-speed")
		}
	}

	// README: Configure DUT port-1 (singleton): type ethernetCsmacd,
	// enabled true, id 1001. forwarding-viable is not written in setup (its
	// state must already be true, checked by the subtest entry conditions);
	// some DUTs accept the leaf only when it is changed by a step.
	p1 := &oc.Interface{
		Name:    ygot.String(e.port1),
		Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
		Enabled: ygot.Bool(true),
		Id:      ygot.Uint32(port1P4RTID),
	}
	if deviations.ExplicitPortSpeed(e.dut) {
		p1.GetOrCreateEthernet().PortSpeed = fptest.GetIfSpeed(t, e.dut.Port(t, "port1"))
	}
	set("configuring DUT port-1", func(ctx context.Context) error {
		_, err := ygnmi.Update(ctx, c, gnmi.OC().Interface(e.port1).Config(), p1)
		return err
	})
	t.Logf("README Setup: DUT port-1 %s type ethernetCsmacd, enabled true, id %d (forwarding-viable not written)", e.port1, port1P4RTID)

	// README: Configure aggregate lag1 with DUT port-2 as its member. The
	// aggregate is journaled as one entry because it is created by the test
	// (absent at baseline); Cleanup Step 7 removes it in either order. The
	// DUT port-2 subinterface configuration is recorded first (read only), so
	// that Cleanup Step 7 restores it after the aggregate is removed if the DUT
	// removed it when port-2 joined lag1.
	must(e.journalMemberSubinterfaces(ctx), "record port-2 subinterfaces")
	must(e.journalAggregate(ctx), "journal aggregate")
	e.configureAggregate(ctx, t)
	t.Logf("README Setup: %s ieee8023adLag, lag-type LACP, min-links 1, LACP ACTIVE/FAST, enabled true; member %s type ethernetCsmacd, id %d (forwarding-viable not written)", e.lagName, e.port2, port2P4RTID)

	// README: subinterface 0 IPv4 (enabled true) on DUT port-1 and lag1
	// (Cleanup Step 6 removes them). Whether subinterface 0 exists on DUT
	// port-1 is journaled first, so Cleanup Step 6 deletes it after its IPv4
	// leaves if the test created it.
	must(e.journalSubinterfaceCreation(ctx, e.port1), "journal port-1 subinterface 0")
	for _, a := range []struct {
		intf string
		at   attrs.Attributes
	}{{e.port1, dutPort1}, {e.lagName, dutLAG}} {
		v4 := gnmi.OC().Interface(a.intf).Subinterface(subinterfaceIdx).Ipv4()
		// ipv4/config/enabled is written unless the DUT uses the existing
		// ipv4_missing_enabled deviation (the DUT enables IPv4 with the
		// address and does not support the leaf).
		writeV4Enabled := !deviations.IPv4MissingEnabled(e.dut)
		if writeV4Enabled {
			must(journalLeaf(ctx, c, j, 6, a.intf+" ipv4/config/enabled", v4.Enabled().Config()), "journal ipv4 enabled")
		}
		must(journalLeaf(ctx, c, j, 6, a.intf+" ipv4 address "+a.at.IPv4, v4.Address(a.at.IPv4).Config()), "journal ipv4 address")
		// Subinterface 0 is written as one entry, with its key leaf
		// config/index, so that DUTs that require the list entry to exist
		// before its children accept it.
		si := &oc.Interface_Subinterface{Index: ygot.Uint32(subinterfaceIdx)}
		siV4 := si.GetOrCreateIpv4()
		if writeV4Enabled {
			siV4.Enabled = ygot.Bool(true)
		}
		siV4.GetOrCreateAddress(a.at.IPv4).PrefixLength = ygot.Uint8(a.at.IPv4Len)
		set("configuring subinterface 0 IPv4 "+a.at.IPv4CIDR()+" on "+a.intf, func(ctx context.Context) error {
			_, err := ygnmi.Update(ctx, c, gnmi.OC().Interface(a.intf).Subinterface(subinterfaceIdx).Config(), si)
			return err
		})
		t.Logf("README Setup: %s subinterface %d (index %d) IPv4 enabled, %s", a.intf, subinterfaceIdx, subinterfaceIdx, a.at.IPv4CIDR())
	}

	// README: subinterface 0 in network instance DEFAULT (Cleanup Step 5).
	if deviations.ExplicitInterfaceInDefaultVRF(e.dut) {
		for _, intf := range []string{e.port1, e.lagName} {
			id := fmt.Sprintf("%s.%d", intf, subinterfaceIdx)
			binding := gnmi.OC().NetworkInstance(e.ni).Interface(id)
			must(journalLeaf(ctx, c, j, 5, "network-instance "+e.ni+" interface "+id, binding.Config()), "journal network-instance binding")
			set("binding "+id+" to network instance "+e.ni, func(ctx context.Context) error {
				_, err := ygnmi.Update(ctx, c, binding.Config(), &oc.NetworkInstance_Interface{
					Id:           ygot.String(id),
					Interface:    ygot.String(intf),
					Subinterface: ygot.Uint32(subinterfaceIdx),
				})
				return err
			})
			t.Logf("README Setup: %s bound to network instance %s", id, e.ni)
		}
	}

	// README: Disable on-box LLDP and verify /lldp/state/enabled = false
	// (Cleanup Step 4 restores it).
	must(journalLeaf(ctx, c, j, 4, "/lldp/config/enabled", gnmi.OC().Lldp().Enabled().Config()), "journal lldp enabled")
	set("disabling on-box LLDP", func(ctx context.Context) error {
		_, err := ygnmi.Replace(ctx, c, gnmi.OC().Lldp().Enabled().Config(), false)
		return err
	})
	must(e.awaitLLDPState(ctx, false), "verifying /lldp/state/enabled = false")
	t.Log("README Setup: on-box LLDP disabled, /lldp/state/enabled = false")
}

// journalSubinterfaceCreation records whether subinterface 0 exists on intf
// (gNMI Get type CONFIG) before the test writes its IPv4 leaves, which create
// it when it is absent. Cleanup Step 6 deletes it if it was absent at baseline
// (after the IPv4 leaves are reverted), and Step 9 verifies it exists only if
// it existed at baseline.
func (e *testEnv) journalSubinterfaceCreation(ctx context.Context, intf string) error {
	c := e.dutC
	q := gnmi.OC().Interface(intf).Subinterface(subinterfaceIdx).Config()
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	base, err := readConfig(rctx, c, q)
	if err != nil {
		return fmt.Errorf("reading baseline subinterface %d of %s: %v", subinterfaceIdx, intf, err)
	}
	present := base.IsPresent()
	desc := fmt.Sprintf("%s subinterface %d (present at baseline: %t)", intf, subinterfaceIdx, present)
	e.journal.add(journalEntry{
		step: 6,
		desc: desc,
		revert: func(ctx context.Context) error {
			if present {
				return nil
			}
			return deleteIfPresent(ctx, c, q)
		},
		verify: func(ctx context.Context) error {
			cur, err := readConfig(ctx, c, q)
			if err != nil {
				return err
			}
			if cur.IsPresent() != present {
				return fmt.Errorf("%s: present = %t", desc, cur.IsPresent())
			}
			return nil
		},
	})
	return nil
}

// journalMemberSubinterfaces records the DUT port-2 subinterface configuration
// (gNMI Get type CONFIG, read only). The test never writes it, but adding a
// port to an aggregate can make some DUTs remove configuration from that port.
// After the aggregate is removed (Cleanup Step 7), any recorded leaf that is
// missing or different is written back with a merge (Update) and verified;
// nothing is deleted from DUT port-2.
func (e *testEnv) journalMemberSubinterfaces(ctx context.Context) error {
	c := e.dutC
	port := e.port2
	q := gnmi.OC().Interface(port).SubinterfaceMap().Config()
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	base, err := readConfig(rctx, c, q)
	if err != nil {
		return fmt.Errorf("reading baseline subinterfaces of %s: %v", port, err)
	}
	baseVal, _ := base.Val()
	diff := func(ctx context.Context) ([]string, error) {
		cur, err := readConfig(ctx, c, q)
		if err != nil {
			return nil, err
		}
		curVal, _ := cur.Val()
		return missingSubinterfaceLeaves(baseVal, curVal)
	}
	e.journal.add(journalEntry{
		step: 7,
		desc: fmt.Sprintf("%s subinterfaces recorded at baseline (%d)", port, len(baseVal)),
		// One read plus one Update per recorded subinterface.
		timeout: time.Duration(len(baseVal)+2) * rpcTimeout,
		revert: func(ctx context.Context) error {
			missing, err := diff(ctx)
			if err != nil || len(missing) == 0 {
				return err
			}
			for idx, si := range baseVal {
				if _, err := ygnmi.Update(ctx, c, gnmi.OC().Interface(port).Subinterface(idx).Config(), si); err != nil {
					return fmt.Errorf("restoring %s subinterface %d: %v", port, idx, err)
				}
			}
			return nil
		},
		verify: func(ctx context.Context) error {
			missing, err := diff(ctx)
			if err != nil {
				return err
			}
			if len(missing) > 0 {
				return fmt.Errorf("%s subinterface leaves missing or changed from baseline: %s", port, strings.Join(missing, "; "))
			}
			return nil
		},
	})
	return nil
}

// missingSubinterfaceLeaves returns every leaf of base ("<index> <path> = <value>")
// that is missing from cur or has a different value in cur. Leaves present only
// in cur are ignored.
func missingSubinterfaceLeaves(base, cur map[uint32]*oc.Interface_Subinterface) ([]string, error) {
	var missing []string
	for idx, bsi := range base {
		bLeaves, err := leafValues(bsi)
		if err != nil {
			return nil, err
		}
		cLeaves := map[string]string{}
		if csi, ok := cur[idx]; ok {
			if cLeaves, err = leafValues(csi); err != nil {
				return nil, err
			}
		}
		for p, v := range bLeaves {
			if cLeaves[p] != v {
				missing = append(missing, fmt.Sprintf("%d %s = %s", idx, p, v))
			}
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// leafValues returns the leaves of s as a map from leaf path to value string.
func leafValues(s ygot.GoStruct) (map[string]string, error) {
	ns, err := ygot.TogNMINotifications(s, 0, ygot.GNMINotificationsConfig{UsePathElem: true})
	if err != nil {
		return nil, fmt.Errorf("rendering leaves: %v", err)
	}
	out := map[string]string{}
	for _, n := range ns {
		for _, u := range n.GetUpdate() {
			var parts []string
			for _, el := range append(append(n.GetPrefix().GetElem()[:0:0], n.GetPrefix().GetElem()...), u.GetPath().GetElem()...) {
				part := el.GetName()
				keys := make([]string, 0, len(el.GetKey()))
				for k, v := range el.GetKey() {
					keys = append(keys, k+"="+v)
				}
				sort.Strings(keys)
				for _, k := range keys {
					part += "[" + k + "]"
				}
				parts = append(parts, part)
			}
			out["/"+strings.Join(parts, "/")] = fmt.Sprintf("%v", u.GetVal().GetValue())
		}
	}
	return out, nil
}

// journalAggregate journals lag1, its LACP entry and the member aggregate-id
// as one entry. Cleanup Step 7 removes the aggregate member-first and, if the
// DUT rejects that order, aggregate-first.
func (e *testEnv) journalAggregate(ctx context.Context) error {
	c := e.dutC
	memberAgg := gnmi.OC().Interface(e.port2).Ethernet().AggregateId()
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	base, err := readConfig(rctx, c, memberAgg.Config())
	if err != nil {
		return fmt.Errorf("reading baseline aggregate-id of %s: %v", e.port2, err)
	}
	baseAgg, baseAggPresent := base.Val()

	restoreMember := func(ctx context.Context) error {
		if baseAggPresent {
			_, err := ygnmi.Replace(ctx, c, memberAgg.Config(), baseAgg)
			return err
		}
		return deleteIfPresent(ctx, c, memberAgg.Config())
	}
	deleteLAG := func(ctx context.Context) error {
		lacpPath := gnmi.OC().Lacp().Interface(e.lagName).Config()
		lagPath := gnmi.OC().Interface(e.lagName).Config()
		// The LACP entry references lag1, so it is deleted first. Some DUTs
		// accept deleting the LACP entry only after the aggregate interface is
		// deleted (or remove it together with the aggregate); in that case lag1
		// is deleted first and the LACP delete is retried, which succeeds if
		// Get then shows the LACP entry absent.
		if lacpErr := deleteIfPresent(ctx, c, lacpPath); lacpErr != nil {
			if err := deleteIfPresent(ctx, c, lagPath); err != nil {
				return fmt.Errorf("LACP entry first: %v; %s first: %v", lacpErr, e.lagName, err)
			}
			return deleteIfPresent(ctx, c, lacpPath)
		}
		return deleteIfPresent(ctx, c, lagPath)
	}
	awaitMemberReleased := func(ctx context.Context) error {
		wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
		defer cancel()
		_, err := ygnmi.Watch(wctx, c, memberAgg.State(), func(v *ygnmi.Value[string]) error {
			if s, ok := v.Val(); !ok || s == "" || (baseAggPresent && s == baseAgg) {
				return nil
			}
			return ygnmi.Continue
		}).Await()
		return err
	}

	e.journal.add(journalEntry{
		step: 7,
		// Member release wait (oper_state_timeout) plus up to six RPCs
		// (member, LACP and lag1 in either order).
		timeout: operStateTimeout + 6*rpcTimeout,
		desc:    "aggregate " + e.lagName + " with member " + e.port2,
		revert: func(ctx context.Context) error {
			// Order A: member aggregate-id first, wait until released, then
			// the LACP entry and lag1.
			errA := restoreMember(ctx)
			if errA == nil {
				errA = awaitMemberReleased(ctx)
			}
			if errA == nil {
				errA = deleteLAG(ctx)
			}
			if errA == nil {
				return nil
			}
			// Order B: LACP entry and lag1 first, then the member.
			if err := deleteLAG(ctx); err != nil {
				return fmt.Errorf("member-first: %v; aggregate-first: %v", errA, err)
			}
			return restoreMember(ctx)
		},
		verify: func(ctx context.Context) error {
			// Some DUTs remove an aggregate asynchronously: wait (Watch,
			// oper_state_timeout) until lag1 is gone, then confirm with Get.
			wctx, wcancel := context.WithTimeout(ctx, operStateTimeout)
			// lag1 is gone when its configuration leaves are gone. Some DUTs
			// keep reporting operational state for a removed aggregate for a
			// while, even in a Get type CONFIG, so presence is judged from
			// config/type and aggregation/config/lag-type only.
			lagType := gnmi.OC().Interface(e.lagName).Type().Config()
			lagLACP := gnmi.OC().Interface(e.lagName).Aggregation().LagType().Config()
			_, werr := ygnmi.Watch(wctx, c, lagType, func(v *ygnmi.Value[oc.E_IETFInterfaces_InterfaceType]) error {
				if !v.IsPresent() {
					return nil
				}
				return ygnmi.Continue
			}).Await()
			wcancel()
			t1, err := readConfig(ctx, c, lagType)
			if err != nil {
				return err
			}
			t2, err := readConfig(ctx, c, lagLACP)
			if err != nil {
				return err
			}
			if t1.IsPresent() || t2.IsPresent() {
				residue := ""
				if lag, lerr := readConfig(ctx, c, gnmi.OC().Interface(e.lagName).Config()); lerr == nil {
					if v, ok := lag.Val(); ok {
						if js, jerr := ygot.EmitJSON(v, &ygot.EmitJSONConfig{Format: ygot.RFC7951}); jerr == nil {
							if len(js) > 800 {
								js = js[:800] + "..."
							}
							residue = strings.Join(strings.Fields(js), " ")
						}
					}
				}
				return fmt.Errorf("%s configuration still present after waiting up to %v (watch: %v); DUT still reports: %s", e.lagName, operStateTimeout, werr, residue)
			}
			cur, err := readConfig(ctx, c, memberAgg.Config())
			if err != nil {
				return err
			}
			got, ok := cur.Val()
			if ok != baseAggPresent || (ok && got != baseAgg) {
				return fmt.Errorf("%s aggregate-id = %q (present %t), baseline %q (present %t)", e.port2, got, ok, baseAgg, baseAggPresent)
			}
			return nil
		},
	})
	return nil
}

// configureAggregate implements README "Configure aggregate lag1 with DUT
// port-2 as its member".
func (e *testEnv) configureAggregate(ctx context.Context, t *testing.T) {
	t.Helper()
	// lag1: type ieee8023adLag, lag-type LACP, min-links 1, enabled true.
	lag := &oc.Interface{
		Name:    ygot.String(e.lagName),
		Type:    oc.IETFInterfaces_InterfaceType_ieee8023adLag,
		Enabled: ygot.Bool(true),
	}
	agg := lag.GetOrCreateAggregation()
	agg.LagType = oc.IfAggregate_AggregationType_LACP
	agg.MinLinks = ygot.Uint16(1)

	// LACP: lacp-mode ACTIVE, interval FAST.
	lacp := &oc.Lacp_Interface{
		Name:     ygot.String(e.lagName),
		LacpMode: oc.Lacp_LacpActivityType_ACTIVE,
		Interval: oc.Lacp_LacpPeriodType_FAST,
	}

	// DUT port-2: type ethernetCsmacd (mandatory on some DUTs in the same
	// request), aggregate-id lag1, enabled true, id 1002 (forwarding-viable
	// is not written in setup).
	member := &oc.Interface{
		Name:    ygot.String(e.port2),
		Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
		Enabled: ygot.Bool(true),
		Id:      ygot.Uint32(port2P4RTID),
	}
	member.GetOrCreateEthernet().AggregateId = ygot.String(e.lagName)
	if deviations.ExplicitPortSpeed(e.dut) {
		member.GetOrCreateEthernet().PortSpeed = fptest.GetIfSpeed(t, e.dut.Port(t, "port2"))
	}

	sctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	if deviations.AggregateAtomicUpdate(e.dut) {
		// The DUT requires the aggregate and its members in one update.
		root := &oc.Root{}
		root.GetOrCreateLacp().AppendInterface(lacp)
		root.AppendInterface(lag)
		root.AppendInterface(member)
		if _, err := ygnmi.Update(sctx, e.dutC, gnmi.OC().Config(), root); err != nil {
			t.Fatalf("FAIL (setup): configuring %s atomically: %v", e.lagName, err)
		}
		return
	}
	batch := &ygnmi.SetBatch{}
	ygnmi.BatchUpdate(batch, gnmi.OC().Interface(e.lagName).Config(), lag)
	ygnmi.BatchUpdate(batch, gnmi.OC().Lacp().Interface(e.lagName).Config(), lacp)
	ygnmi.BatchUpdate(batch, gnmi.OC().Interface(e.port2).Config(), member)
	if _, err := batch.Set(sctx, e.dutC); err != nil {
		t.Fatalf("FAIL (setup): configuring %s: %v", e.lagName, err)
	}
}

// awaitLLDPState waits up to oper_state_timeout for /lldp/state/enabled to
// match want using the README default-true rule. On timeout the last value
// observed (or its absence) is reported.
func (e *testEnv) awaitLLDPState(ctx context.Context, want bool) error {
	wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
	defer cancel()
	last, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Lldp().Enabled().State(), func(v *ygnmi.Value[bool]) error {
		got, present := v.Val()
		if fvStateMatches(got, present, want, e.missingDefaultOK) {
			return nil
		}
		return ygnmi.Continue
	}).Await()
	if err != nil {
		lastVal := "no value received"
		if last != nil {
			if got, present := last.Val(); present {
				lastVal = fmt.Sprintf("last value %v", got)
			} else {
				lastVal = "leaf absent"
			}
		}
		return fmt.Errorf("/lldp/state/enabled not %v within %v (%s): %v", want, operStateTimeout, lastVal, err)
	}
	return nil
}

// configureATE implements README "Configure the ATE", including the captures
// on ATE port-1 and port-2 added before the configuration is pushed.
func (e *testEnv) configureATE(t *testing.T) {
	t.Helper()
	top := gosnappi.NewConfig()

	// ATE port-1: MAC 02:00:01:01:01:01, IPv4 192.0.2.2/30.
	atePort1.AddToOTG(top, e.ate.Port(t, "port1"), &dutPort1)

	// ATE port-2: one-member LACP aggregate (ACTIVE, interval FAST), MAC
	// 02:00:02:01:01:01, IPv4 192.0.2.6/30.
	top.Ports().Add().SetName(e.atePort2ID)
	lag := top.Lags().Add().SetName(ateLAG.Name)
	lag.Protocol().Lacp().SetActorKey(1).SetActorSystemPriority(1).SetActorSystemId(ateLAG.MAC)
	lagPort := lag.Ports().Add().SetPortName(e.atePort2ID)
	lagPort.Ethernet().SetMac(ateLAGMemberMAC).SetName(ateLAG.Name + ".member")
	lagPort.Lacp().
		SetActorActivity(gosnappi.LagPortLacpActorActivity.ACTIVE).
		SetActorPortNumber(1).
		SetActorPortPriority(1).
		SetLacpduPeriodicTimeInterval(1) // FAST: 1 s.
	dev := top.Devices().Add().SetName(ateLAG.Name + ".dev")
	eth := dev.Ethernets().Add().SetName(ateLAG.Name + ".Eth").SetMac(ateLAG.MAC)
	eth.Connection().SetLagName(lag.Name())
	eth.Ipv4Addresses().Add().SetName(ateLAG.Name + ".IPv4").
		SetAddress(ateLAG.IPv4).SetGateway(dutLAG.IPv4).SetPrefix(uint32(ateLAG.IPv4Len))

	// Packet captures on ATE port-1 and port-2 (software filter on
	// EtherType 0x88cc, see countLLDPFrames).
	for _, p := range []string{e.atePort1ID, e.atePort2ID} {
		top.Captures().Add().SetName("capture-" + p).SetPortNames([]string{p}).SetFormat(gosnappi.CaptureFormat.PCAP)
	}

	e.ate.OTG().PushConfig(t, top)
	e.ateConfigured = true
	e.ate.OTG().StartProtocols(t)
	t.Logf("README Setup: ATE port-1 %s %s, ATE port-2 LACP aggregate (ACTIVE, FAST) %s %s, captures on both ports",
		atePort1.MAC, atePort1.IPv4CIDR(), ateLAG.MAC, ateLAG.IPv4CIDR())
}

// verifySetupState implements README "Verify DUT port-1, port-2 and lag1
// oper-status is UP, and LACP member port-2 has synchronization IN_SYNC,
// collecting true and distributing true".
func (e *testEnv) verifySetupState(ctx context.Context, t *testing.T) {
	t.Helper()
	for _, intf := range []string{e.port1, e.port2, e.lagName} {
		if err := e.awaitOperUp(ctx, intf); err != nil {
			t.Fatalf("FAIL (setup): %v", err)
		}
	}
	if err := e.awaitMemberInSync(ctx, true); err != nil {
		t.Fatalf("FAIL (setup): %v", err)
	}
	t.Logf("README Setup: %s, %s, %s oper-status UP; %s IN_SYNC, collecting, distributing", e.port1, e.port2, e.lagName, e.port2)
}

// configureP4RT implements README "Configure P4RT".
func (e *testEnv) configureP4RT(ctx context.Context, t *testing.T) {
	t.Helper()
	p4info, err := utils.P4InfoLoad(p4InfoFile)
	if err != nil {
		t.Fatalf("FAIL (setup): loading P4Info %q: %v", *p4InfoFile, err)
	}

	// p4rt_election_id: high 0, low chosen at run time.
	electionID := &p4pb.Uint128{High: p4rtElectionIDHigh, Low: uint64(time.Now().Unix())}

	// Device IDs 1, 2, ... in ascending integrated-circuit name order (the
	// integrated circuits were discovered in recordBaseline).
	sessionByIC := map[string]*p4rtSession{}
	for i, ic := range e.ics {
		deviceID := p4rtDeviceIDBase + uint64(i)
		nodeID := gnmi.OC().Component(ic).IntegratedCircuit().NodeId()

		// Cleanup Step 3: restore node-id and reset P4RT runtime state
		// with the standard P4RT cleanup. Registered before node-id is
		// set so that it runs after the stream and entry cleanups (LIFO).
		p4rtutils.RegisterNodeIDCleanup(t, e.dut, ic)

		sctx, cancel := context.WithTimeout(ctx, rpcTimeout)
		// The node-id is written as one component entry with config/name,
		// because some DUTs require the list key when a child leaf is
		// written. A config/name that was absent at baseline is journaled
		// (Cleanup Step 8); if the DUT rejects its delete and keeps the
		// component name, it is logged as retained by the DUT.
		keepName := retainRule[string](func(got string, rejected bool) (bool, string) {
			return rejected && got == ic, "list key leaf, delete rejected"
		})
		if err := journalLeaf(ctx, e.dutC, e.journal, 8, ic+" component config/name", gnmi.OC().Component(ic).Name().Config(), keepName); err != nil {
			cancel()
			t.Fatalf("FAIL (setup): journal %s component config/name: %v", ic, err)
		}
		_, err = ygnmi.Update(sctx, e.dutC, gnmi.OC().Component(ic).Config(), &oc.Component{
			Name:              ygot.String(ic),
			IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(deviceID)},
		})
		cancel()
		if err != nil {
			t.Fatalf("FAIL (setup): setting node-id %d on %s: %v", deviceID, ic, err)
		}
		wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
		_, err = ygnmi.Watch(wctx, e.dutC, nodeID.State(), func(v *ygnmi.Value[uint64]) error {
			if got, ok := v.Val(); ok && got == deviceID {
				return nil
			}
			return ygnmi.Continue
		}).Await()
		cancel()
		if err != nil {
			t.Fatalf("FAIL (setup): node-id state of %s is not %d: %v", ic, deviceID, err)
		}

		sess, err := e.openP4RTSession(t, deviceID, electionID, p4info)
		if err != nil {
			t.Fatalf("FAIL (setup): %v", err)
		}
		sessionByIC[ic] = sess
	}
	for port, ic := range e.icByPort {
		e.sessions[port] = sessionByIC[ic]
	}

	// Verify /interfaces/interface/state/id (1001 and 1002).
	for port, want := range map[string]uint32{e.port1: port1P4RTID, e.port2: port2P4RTID} {
		wctx, cancel := context.WithTimeout(ctx, operStateTimeout)
		_, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Interface(port).Id().State(), func(v *ygnmi.Value[uint32]) error {
			if got, ok := v.Val(); ok && got == want {
				return nil
			}
			return ygnmi.Continue
		}).Await()
		cancel()
		if err != nil {
			t.Fatalf("FAIL (setup): %s state/id is not %d: %v", port, want, err)
		}
	}
	// No P4RT interface ID is configured on lag1; if the DUT reports one, it
	// must differ from the port-1 and port-2 IDs.
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	lagID, err := ygnmi.Lookup(rctx, e.dutC, gnmi.OC().Interface(e.lagName).Id().State())
	cancel()
	if err != nil {
		t.Fatalf("FAIL (setup): reading %s state/id: %v", e.lagName, err)
	}
	if id, ok := lagID.Val(); ok {
		if id == port1P4RTID || id == port2P4RTID {
			t.Fatalf("FAIL (setup): %s reports P4RT interface ID %d, equal to a DUT port ID (%d, %d)", e.lagName, id, port1P4RTID, port2P4RTID)
		}
		t.Logf("README Setup: %s reports P4RT interface ID %d (assigned by the DUT, differs from %d and %d)", e.lagName, id, port1P4RTID, port2P4RTID)
	}
	t.Logf("README Setup: node-id state verified on %v; %s state/id %d, %s state/id %d", e.ics, e.port1, port1P4RTID, e.port2, port2P4RTID)
}

// openP4RTSession opens the StreamChannel, arbitrates as primary, pushes the
// P4Info and installs (and reads back) the LLDP table entry.
func (e *testEnv) openP4RTSession(t *testing.T, deviceID uint64, electionID *p4pb.Uint128, p4info *p4infopb.P4Info) (*p4rtSession, error) {
	t.Helper()
	client := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
	if err := client.P4rtClientSet(e.dut.RawAPIs().P4RT(t)); err != nil {
		return nil, fmt.Errorf("initializing P4RT client: %v", err)
	}
	// Cleanup Step 3: close the StreamChannel (runs after the table entry
	// delete registered below, LIFO).
	p4rtutils.RegisterClientCleanup(t, client, streamName)

	// Open the StreamChannel and send MasterArbitrationUpdate; verify the
	// controller becomes primary.
	params := &p4rt_client.P4RTStreamParameters{
		Name:        streamName,
		DeviceId:    deviceID,
		ElectionIdH: electionID.GetHigh(),
		ElectionIdL: electionID.GetLow(),
	}
	if err := p4rtutils.StreamArbitrate(client, params, rpcTimeout); err != nil {
		return nil, fmt.Errorf("arbitration on device %d: %v", deviceID, err)
	}

	// Push the P4Info with SetForwardingPipelineConfig (VERIFY_AND_COMMIT).
	if err := callWithTimeout(rpcTimeout, "SetForwardingPipelineConfig", func() error {
		return client.SetForwardingPipelineConfig(p4rtutils.SetForwardingPipelineConfigGet(deviceID, electionID, p4info, pipelineCookie))
	}); err != nil {
		return nil, fmt.Errorf("SetForwardingPipelineConfig on device %d: %v", deviceID, err)
	}

	sess := &p4rtSession{client: client, deviceID: deviceID, electionID: electionID}

	// Install the LLDP table entry (acl_wbb_ingress_table, ether_type
	// 0x88cc mask 0xffff, priority 1, action acl_wbb_ingress_trap).
	updates := lldpTableEntry(p4pb.Update_INSERT)
	sess.tableID = updates[0].GetEntity().GetTableEntry().GetTableId()
	if err := e.writeTableEntry(sess, updates); err != nil {
		return nil, fmt.Errorf("installing LLDP table entry on device %d: %v", deviceID, err)
	}
	// Cleanup Step 3: delete the entry and verify with Read while the
	// stream is still open (registered after the client cleanup, so it runs
	// first).
	t.Cleanup(func() { e.cleanupTableEntry(t, sess) })

	// Verify the entry with Read (server-streaming).
	n, err := readTableEntries(sess)
	if err != nil {
		return nil, fmt.Errorf("reading LLDP table entry on device %d: %v", deviceID, err)
	}
	if n == 0 {
		return nil, fmt.Errorf("LLDP table entry not found by Read on device %d", deviceID)
	}
	t.Logf("README Setup: P4RT device %d primary (election ID high %d low %d), P4Info pushed (VERIFY_AND_COMMIT), LLDP table entry installed and read back",
		deviceID, electionID.GetHigh(), electionID.GetLow())
	return sess, nil
}

// lldpTableEntry returns the README LLDP table entry update.
func lldpTableEntry(op p4pb.Update_Type) []*p4pb.Update {
	return p4rtutils.ACLWbbIngressTableEntryGet([]*p4rtutils.ACLWbbIngressTableEntryInfo{{
		Type:          op,
		EtherType:     0x88cc,
		EtherTypeMask: 0xffff,
		Priority:      lldpTablePrio,
	}})
}

// writeTableEntry writes updates with P4RT Write, bounded by rpc_timeout.
func (e *testEnv) writeTableEntry(sess *p4rtSession, updates []*p4pb.Update) error {
	return callWithTimeout(rpcTimeout, "P4RT Write", func() error {
		return sess.client.Write(&p4pb.WriteRequest{
			DeviceId:   sess.deviceID,
			ElectionId: sess.electionID,
			Updates:    updates,
			Atomicity:  p4pb.WriteRequest_CONTINUE_ON_ERROR,
		})
	})
}

// readTableEntries returns the number of entries in the LLDP table, read with
// the server-streaming P4RT Read until end of stream within rpc_timeout.
func readTableEntries(sess *p4rtSession) (int, error) {
	var n int
	err := callWithTimeout(rpcTimeout, "P4RT Read", func() error {
		entities, err := p4rtutils.ReadTableEntries(sess.client, sess.deviceID, sess.tableID)
		n = len(entities)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// -----------------------------------------------------------------------------
// README: Subtest entry conditions.
// -----------------------------------------------------------------------------

// checkEntryConditions verifies the README entry conditions. If a condition is
// not met it re-applies it once; if it is still not met it returns an error.
func (e *testEnv) checkEntryConditions(ctx context.Context) error {
	check := func() error {
		// forwarding-viable = true on DUT port-1 and port-2.
		for _, p := range []string{e.port1, e.port2} {
			if err := e.awaitFV(ctx, p, true); err != nil {
				return err
			}
		}
		// lag1 oper-status UP, port-2 LACP IN_SYNC.
		if err := e.awaitOperUp(ctx, e.lagName); err != nil {
			return err
		}
		if err := e.awaitMemberInSync(ctx, false); err != nil {
			return err
		}
		// /lldp/state/enabled = false.
		if err := e.awaitLLDPState(ctx, false); err != nil {
			return fmt.Errorf("/lldp/state/enabled is not false: %v", err)
		}
		// P4RT controller primary on every device ID (stream open, not
		// terminated) and LLDP table entry present (Read).
		for port, sess := range e.sessions {
			name := streamName
			if sess.client.StreamChannelGet(&name) == nil {
				return fmt.Errorf("P4RT stream for %s is not open", port)
			}
			if err := streamTerminated(sess.client); err != nil {
				return err
			}
			if err := verifyPrimary(sess); err != nil {
				return fmt.Errorf("P4RT controller for %s: %v", port, err)
			}
			n, err := readTableEntries(sess)
			if err != nil {
				return fmt.Errorf("reading LLDP table entry for %s: %v", port, err)
			}
			if n == 0 {
				return fmt.Errorf("LLDP table entry for %s is not present", port)
			}
		}
		return nil
	}
	if err := check(); err == nil {
		return nil
	}
	// Re-apply once: forwarding-viable true where the state is not true, and
	// on-box LLDP disabled.
	for _, p := range []string{e.port1, e.port2} {
		if err := e.undrainIfNeeded(ctx, p); err != nil {
			return err
		}
	}
	sctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	_, err := ygnmi.Replace(sctx, e.dutC, gnmi.OC().Lldp().Enabled().Config(), false)
	cancel()
	if err != nil {
		return fmt.Errorf("re-applying /lldp/config/enabled = false: %v", err)
	}
	return check()
}

// -----------------------------------------------------------------------------
// PacketOut send step (STEP S1, S3, S5, L1, L4, L6).
// -----------------------------------------------------------------------------

// sendStepBudget is the worst-case duration of one send step.
const sendStepBudget = packetOutCount*packetOutInterval + 2*packetRxWait + captureDrainMargin + 2*rpcTimeout

// packetOutStep sends N controller LLDP frames to egressPortID and evaluates
// the ATE captures on the target and the other ATE port.
func (e *testEnv) packetOutStep(t *testing.T, step, egressPort string, egressPortID uint32, targetATE, otherATE string) (verdict, string) {
	t.Helper()
	if !e.withinBudget(sendStepBudget) {
		return verdictFail, "FAIL (budget): step cannot complete within test_deadline"
	}
	sess := e.sessions[egressPort]
	otg := e.ate.OTG()

	// Build the N frames of the step ("p4rt73-<step>-<seq>", seq = 1..N).
	frames := make([][]byte, 0, packetOutCount)
	for seq := 1; seq <= packetOutCount; seq++ {
		f, err := buildLLDPFrame(controllerMAC, stepTag(step, seq))
		if err != nil {
			return verdictFail, err.Error()
		}
		frames = append(frames, f)
	}

	// Start the capture window before the first PacketOut.
	inFrames := gnmi.OTG().Port(targetATE).Counters().InFrames().State()
	// Diagnosis only (README Verdict rules): DUT egress port out-pkts before
	// the step; never a pass criterion.
	dutOut := gnmi.OC().Interface(egressPort).Counters().OutPkts().State()
	dctx, dcancel := context.WithTimeout(t.Context(), rpcTimeout)
	dutOutBase, dutOutErr := ygnmi.Get(dctx, e.dutC, dutOut)
	dcancel()
	cs := otgutils.StartCapture(t, otg)

	// Capture arming check (README Verdict rules): one untagged arming
	// PacketOut, then wait (bounded by packet_rx_wait) until the target ATE
	// port receive counter shows it, before the N frames of the step. The
	// arming frame is not tagged p4rt73-<step>-<seq> and is never counted.
	armBase := gnmi.Get(t, otg, inFrames)
	if armFrame, err := buildLLDPFrame(controllerMAC, tagPrefix+"arm-"+step); err == nil {
		name := streamName
		if err := sess.client.StreamChannelSendMsg(&name, packetOutRequest(armFrame, egressPortID)); err == nil {
			_, armed := gnmi.Watch(t, otg, inFrames, packetRxWait, func(v *ygnmi.Value[uint64]) bool {
				got, ok := v.Val()
				return ok && got > armBase
			}).Await(t)
			t.Logf("%s capture arming frame seen by the ATE port counter: %t", step, armed)
		}
	}
	baseIn := gnmi.Get(t, otg, inFrames)

	// Send at packetout_pacing; every StreamChannel send is checked.
	sent := 0
	var sendErr error
	ticker := time.NewTicker(packetOutInterval)
	for _, f := range frames {
		name := streamName
		if err := sess.client.StreamChannelSendMsg(&name, packetOutRequest(f, egressPortID)); err != nil {
			sendErr = err
			break
		}
		sent++
		<-ticker.C
	}
	ticker.Stop()

	// Stop the capture when the target ATE port receive counter has
	// increased by at least the number of messages sent and a further
	// capture_drain_margin has elapsed (frames still in flight are captured),
	// or when packet_rx_wait expires. The counter only triggers StopCapture;
	// it is never used for pass/fail counting, which comes only from the
	// capture contents read after the capture is stopped.
	_, reached := gnmi.Watch(t, otg, inFrames, packetRxWait, func(v *ygnmi.Value[uint64]) bool {
		got, ok := v.Val()
		return ok && got >= baseIn+uint64(sent)
	}).Await(t)
	if reached {
		// capture_drain_margin: a bounded ATE counter poll that never
		// matches, so it returns when the margin expires.
		gnmi.Watch(t, otg, inFrames, captureDrainMargin, func(*ygnmi.Value[uint64]) bool { return false }).Await(t)
	}
	otgutils.StopCapture(t, otg, cs)

	if sendErr != nil {
		return verdictFail, fmt.Sprintf("%d of %d PacketOut messages sent: %v", sent, packetOutCount, sendErr)
	}
	if err := streamTerminated(sess.client); err != nil {
		return verdictFail, err.Error()
	}

	// Diagnosis only: change of the DUT egress port out-pkts and of the
	// target ATE port receive counter during the step.
	dctx, dcancel = context.WithTimeout(t.Context(), rpcTimeout)
	dutOutEnd, dutOutEndErr := ygnmi.Get(dctx, e.dutC, dutOut)
	dcancel()
	ateInDelta := gnmi.Get(t, otg, inFrames) - baseIn
	dutOutDelta := "not readable"
	if dutOutErr == nil && dutOutEndErr == nil {
		dutOutDelta = fmt.Sprintf("+%d", dutOutEnd-dutOutBase)
	}
	t.Logf("%s diagnostic (not a pass criterion): DUT %s out-pkts %s (includes the arming frame), ATE %s in-frames +%d, %d PacketOut sent", step, egressPort, dutOutDelta, targetATE, ateInDelta, sent)

	targetTally, err := countLLDPFrames(otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(targetATE)), controllerMAC, step)
	if err != nil {
		return verdictFail, fmt.Sprintf("parsing capture on %s: %v", targetATE, err)
	}
	if targetTally.total == 0 && ateInDelta >= uint64(sent) {
		// The ATE port counted the frames but its capture holds no frame at
		// all: the capture, not the DUT, is at fault. Still FAIL, with the
		// cause named.
		return verdictFail, fmt.Sprintf("FAIL (ATE capture empty): capture on %s holds 0 frames while the ATE port counted +%d frames and the DUT %s out-pkts changed %s for %d PacketOut sent", targetATE, ateInDelta, egressPort, dutOutDelta, sent)
	}
	otherTally, err := countLLDPFrames(otg.GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(otherATE)), controllerMAC, step)
	if err != nil {
		return verdictFail, fmt.Sprintf("parsing capture on %s: %v", otherATE, err)
	}
	return evaluateSend(targetTally, otherTally, packetOutCount, lldpRxTolerance)
}

// drainStep sets forwarding-viable on port and verifies the state on port and
// on otherPort (which must stay true).
func (e *testEnv) drainStep(ctx context.Context, port, otherPort string, v bool) (verdict, string) {
	if !e.withinBudget(2 * fvStateTimeout) {
		return verdictFail, "FAIL (budget): step cannot complete within test_deadline"
	}
	if err := e.setFV(ctx, port, v); err != nil {
		return verdictFail, err.Error()
	}
	if err := e.awaitFV(ctx, port, v); err != nil {
		return verdictFail, err.Error()
	}
	if otherPort != "" {
		if err := e.awaitFV(ctx, otherPort, true); err != nil {
			return verdictFail, err.Error()
		}
	}
	return verdictPass, fmt.Sprintf("%s forwarding-viable state = %v", port, v)
}

// registerSubtestRestore implements README "Subtest restore": when the subtest
// ends for any reason, set forwarding-viable true on the drained port and
// verify the state. Captures are stopped by their own cleanup.
func (e *testEnv) registerSubtestRestore(t *testing.T, port string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout+fvStateTimeout)
		defer cancel()
		if err := e.undrainIfNeeded(ctx, port); err != nil {
			t.Errorf("subtest restore: %v", err)
		}
	})
}

// undrainIfNeeded sets forwarding-viable true on port only if its state is not
// already true (README forwarding-viable state rule), then verifies the state.
// A port the test never drained is not written.
func (e *testEnv) undrainIfNeeded(ctx context.Context, port string) error {
	rctx, cancel := context.WithTimeout(ctx, rpcTimeout)
	cur, err := ygnmi.Lookup(rctx, e.dutC, gnmi.OC().Interface(port).ForwardingViable().State())
	cancel()
	if err != nil {
		return fmt.Errorf("reading %s forwarding-viable state: %v", port, err)
	}
	if got, present := cur.Val(); fvStateMatches(got, present, true, e.missingDefaultOK) {
		return nil
	}
	if err := e.setFV(ctx, port, true); err != nil {
		return err
	}
	return e.awaitFV(ctx, port, true)
}

// -----------------------------------------------------------------------------
// README: P4RT-7.3.1 - Singleton port drain/undrain.
// -----------------------------------------------------------------------------

func (e *testEnv) testSingletonDrain(t *testing.T) {
	ctx := t.Context()
	log := newStepLog(subtestSingleton)
	steps := []string{"S1", "S2", "S3", "S4", "S5"}

	// README: Subtest restore, registered before the first change.
	e.registerSubtestRestore(t, e.port1)

	// README: Subtest entry conditions.
	if err := e.checkEntryConditions(ctx); err != nil {
		log.record(t, "ENTRY", verdictFail, "FAIL (entry condition): %v", err)
		log.notRun(t, "entry condition not met", steps...)
		return
	}

	// STEP S1 - Baseline PacketOut: egress_port 1001, N frames on ATE port-1,
	// none on ATE port-2. On failure, STEP S2 to S5 are NOT RUN.
	v, reason := e.packetOutStep(t, "S1", e.port1, port1P4RTID, e.atePort1ID, e.atePort2ID)
	log.record(t, "S1", v, "%s", reason)
	if v != verdictPass {
		log.notRun(t, "baseline STEP S1 failed", steps[1:]...)
		return
	}

	// STEP S2 - Drain port-1: forwarding-viable false on port-1, port-2
	// still true.
	v, reason = e.drainStep(ctx, e.port1, e.port2, false)
	log.record(t, "S2", v, "%s", reason)

	// STEP S3 - PacketOut on the drained port (Rule 2): N frames on ATE
	// port-1, none on ATE port-2. Zero frames is the signature of a DUT
	// that suppresses controller LLDP on drained ports.
	v, reason = e.packetOutStep(t, "S3", e.port1, port1P4RTID, e.atePort1ID, e.atePort2ID)
	log.record(t, "S3", v, "%s", reason)

	// STEP S4 - Undrain port-1 (always runs).
	v, reason = e.drainStep(ctx, e.port1, "", true)
	log.record(t, "S4", v, "%s", reason)

	// STEP S5 - PacketOut after undrain: same as STEP S3.
	v, reason = e.packetOutStep(t, "S5", e.port1, port1P4RTID, e.atePort1ID, e.atePort2ID)
	log.record(t, "S5", v, "%s", reason)

	t.Logf("%s: %s", subtestSingleton, log.summary())
}

// -----------------------------------------------------------------------------
// README: P4RT-7.3.2 - Aggregate member drain/undrain.
// -----------------------------------------------------------------------------

func (e *testEnv) testAggregateMemberDrain(t *testing.T) {
	ctx := t.Context()
	log := newStepLog(subtestLAG)
	steps := []string{"L1", "L2", "L3", "L4", "L5", "L6"}

	// README: Subtest restore, registered before the first change.
	e.registerSubtestRestore(t, e.port2)

	// README: Subtest entry conditions.
	if err := e.checkEntryConditions(ctx); err != nil {
		log.record(t, "ENTRY", verdictFail, "FAIL (entry condition): %v", err)
		log.notRun(t, "entry condition not met", steps...)
		return
	}

	// STEP L1 - Baseline: lag1 UP, port-2 IN_SYNC, then N frames with
	// egress_port 1002 on ATE port-2, none on ATE port-1. On failure, STEP L2
	// to L6 are NOT RUN.
	v, reason := verdictPass, ""
	if err := e.awaitOperUp(ctx, e.lagName); err != nil {
		v, reason = verdictFail, err.Error()
	} else if err := e.awaitMemberInSync(ctx, false); err != nil {
		v, reason = verdictFail, err.Error()
	} else {
		v, reason = e.packetOutStep(t, "L1", e.port2, port2P4RTID, e.atePort2ID, e.atePort1ID)
	}
	log.record(t, "L1", v, "%s", reason)
	if v != verdictPass {
		log.notRun(t, "baseline STEP L1 failed", steps[1:]...)
		return
	}

	// STEP L2 - Drain the member: forwarding-viable false on port-2,
	// port-1 still true.
	v, reason = e.drainStep(ctx, e.port2, e.port1, false)
	log.record(t, "L2", v, "%s", reason)

	// STEP L3 - Aggregate state with the member drained (Rule 1): lag1 UP,
	// port-2 UP and IN_SYNC.
	v, reason = verdictPass, "lag1 UP, port-2 UP and IN_SYNC"
	if !e.withinBudget(3 * operStateTimeout) {
		v, reason = verdictFail, "FAIL (budget): step cannot complete within test_deadline"
	} else {
		for _, intf := range []string{e.lagName, e.port2} {
			if err := e.awaitOperUp(ctx, intf); err != nil {
				v, reason = verdictFail, err.Error()
			}
		}
		if err := e.awaitMemberInSync(ctx, false); err != nil {
			v, reason = verdictFail, err.Error()
		}
	}
	log.record(t, "L3", v, "%s", reason)

	// STEP L4 - PacketOut on the drained member (Rule 2): N frames on ATE
	// port-2, none on ATE port-1; then port-2 stays IN_SYNC and lag1 stays
	// UP for at least lacp_fast_timeout (Subscribe ON_CHANGE).
	v, reason = e.memberPacketOutStep(ctx, t, "L4")
	log.record(t, "L4", v, "%s", reason)

	// STEP L5 - Undrain the member (always runs).
	v, reason = e.drainStep(ctx, e.port2, "", true)
	log.record(t, "L5", v, "%s", reason)

	// STEP L6 - PacketOut after undrain: same as STEP L4 (frames and the
	// lacp_fast_timeout LACP/lag1 stability check) with the member undrained.
	v, reason = e.memberPacketOutStep(ctx, t, "L6")
	log.record(t, "L6", v, "%s", reason)

	t.Logf("%s: %s", subtestLAG, log.summary())
}

// memberPacketOutStep implements STEP L4 (and STEP L6, "same as STEP L4"):
// send N controller LLDP frames with egress_port 1002 and require N frames on
// ATE port-2 and none on ATE port-1; then require DUT port-2 LACP
// synchronization to stay IN_SYNC and lag1 oper-status to stay UP for at least
// lacp_fast_timeout after the send (Subscribe ON_CHANGE, no transition).
func (e *testEnv) memberPacketOutStep(ctx context.Context, t *testing.T, step string) (verdict, string) {
	t.Helper()
	v, reason := e.packetOutStep(t, step, e.port2, port2P4RTID, e.atePort2ID, e.atePort1ID)
	// Both states are observed concurrently over the same lacp_fast_timeout
	// window that starts right after the send.
	var syncErr, lagErr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		syncErr = observeStable(ctx, e.dutC, gnmi.OC().Lacp().Interface(e.lagName).Member(e.port2).Synchronization().State(), lacpFastTimeout,
			func(s oc.E_Lacp_LacpSynchronizationType, ok bool) bool {
				return ok && s == oc.Lacp_LacpSynchronizationType_IN_SYNC
			})
	}()
	go func() {
		defer wg.Done()
		lagErr = observeStable(ctx, e.dutC, gnmi.OC().Interface(e.lagName).OperStatus().State(), lacpFastTimeout,
			func(s oc.E_Interface_OperStatus, ok bool) bool {
				return ok && s == oc.Interface_OperStatus_UP
			})
	}()
	wg.Wait()
	if syncErr != nil {
		v, reason = verdictFail, fmt.Sprintf("%s; %s LACP synchronization left IN_SYNC within %v: %v", reason, e.port2, lacpFastTimeout, syncErr)
	}
	if lagErr != nil {
		v, reason = verdictFail, fmt.Sprintf("%s; %s left oper-status UP within %v: %v", reason, e.lagName, lacpFastTimeout, lagErr)
	}
	if v == verdictPass {
		reason = fmt.Sprintf("%s; %s IN_SYNC and %s UP for %v after the send", reason, e.port2, e.lagName, lacpFastTimeout)
	}
	return v, reason
}

// -----------------------------------------------------------------------------
// README: Cleanup.
// -----------------------------------------------------------------------------

// cleanupStopATE implements Cleanup Step 1: stop all ATE captures and
// protocols (captures are also stopped by their own per-step cleanup).
func (e *testEnv) cleanupStopATE(t *testing.T) {
	if !e.ateConfigured {
		return
	}
	t.Log("README Cleanup Step 1: stopping ATE protocols")
	e.ate.OTG().StopProtocols(t)
}

// cleanupUndrain implements Cleanup Step 2: set forwarding-viable true on DUT
// port-1 and port-2 and verify the state. It is a safety step; Step 8 then
// reverts the journaled forwarding-viable leaf to its baseline.
func (e *testEnv) cleanupUndrain(t *testing.T) {
	ctx, cancel := e.cleanupContext()
	defer cancel()
	t.Log("README Cleanup Step 2: undrain DUT port-1 and port-2 where the state is not true")
	for _, p := range []string{e.port1, e.port2} {
		if err := retryCleanup(ctx, e.dutC, "Cleanup Step 2: undrain "+p, 2*rpcTimeout+fvStateTimeout, func(ctx context.Context) error {
			return e.undrainIfNeeded(ctx, p)
		}); err != nil {
			t.Errorf("README Cleanup Step 2: %v", err)
		}
	}
}

// cleanupTableEntry implements the first part of Cleanup Step 3: delete the
// LLDP table entry and verify with Read while the stream is still open.
func (e *testEnv) cleanupTableEntry(t *testing.T, sess *p4rtSession) {
	ctx, cancel := e.cleanupContext()
	defer cancel()
	t.Logf("README Cleanup Step 3: delete LLDP table entry on device %d and verify with Read", sess.deviceID)
	if err := retryCleanup(ctx, e.dutC, "Cleanup Step 3: delete LLDP table entry", 3*rpcTimeout, func(context.Context) error {
		if err := e.writeTableEntry(sess, lldpTableEntry(p4pb.Update_DELETE)); err != nil {
			if n, rerr := readTableEntries(sess); rerr == nil && n == 0 {
				return nil // Already absent: idempotent success.
			}
			return err
		}
		n, err := readTableEntries(sess)
		if err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("%d LLDP table entries remain on device %d", n, sess.deviceID)
		}
		return nil
	}); err != nil {
		t.Errorf("README Cleanup Step 3: %v", err)
	}
}

// cleanupRevertAndVerify implements Cleanup Steps 4-9: revert every journaled
// change in reverse order (Step 4 LLDP, Step 5 network-instance bindings, Step
// 6 IPv4 addresses, Step 7 aggregate, Step 8 port leaves), then verify the
// post-state and DUT health (Step 9).
func (e *testEnv) cleanupRevertAndVerify(t *testing.T) {
	ctx, cancel := e.cleanupContext()
	defer cancel()
	var failures []string

	// Steps 4-8: reverse-order journal revert. Each revert is confirmed
	// with gNMI Get before the next one starts (for example, Step 5 verifies
	// that each network-instance binding is gone before Step 6 changes the
	// subinterfaces), so a revert of something already absent counts as
	// success once Get confirms the end state. Every action runs even if an
	// earlier action failed.
	for _, entry := range e.journal.reversed() {
		t.Logf("README Cleanup Step %d: revert %s", entry.step, entry.desc)
		if err := retryCleanup(ctx, e.dutC, "revert "+entry.desc, entry.attemptTimeout(), func(ctx context.Context) error {
			revertErr := entry.revert(ctx)
			if verr := entry.verify(ctx); verr != nil {
				if revertErr != nil {
					return fmt.Errorf("%v (revert: %v)", verr, revertErr)
				}
				return verr
			}
			return nil
		}); err != nil {
			failures = append(failures, err.Error())
		}
	}

	// Step 9 - Verify the post-state and DUT health. Every check has its own
	// timeout (rpc_timeout for a read, fv_state_timeout or oper_state_timeout
	// for a wait).
	t.Log("README Cleanup Step 9: verifying post-state and DUT health")
	read := func() (context.Context, context.CancelFunc) { return context.WithTimeout(ctx, rpcTimeout) }
	for _, p := range []string{e.port1, e.port2} {
		if err := e.awaitFV(ctx, p, true); err != nil {
			failures = append(failures, err.Error())
		}
	}
	for _, entry := range e.journal.reversed() {
		vctx, vcancel := context.WithTimeout(ctx, entry.attemptTimeout())
		err := entry.verify(vctx)
		vcancel()
		if err != nil {
			failures = append(failures, err.Error())
		}
	}
	for p, want := range e.baseOperStatus {
		wctx, wcancel := context.WithTimeout(ctx, operStateTimeout)
		_, err := ygnmi.Watch(wctx, e.dutC, gnmi.OC().Interface(p).OperStatus().State(), func(v *ygnmi.Value[oc.E_Interface_OperStatus]) error {
			if s, ok := v.Val(); ok && s == want {
				return nil
			}
			return ygnmi.Continue
		}).Await()
		wcancel()
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s oper-status did not return to baseline %v: %v", p, want, err))
		}
	}
	lctx, lcancel := read()
	lv, err := ygnmi.Lookup(lctx, e.dutC, gnmi.OC().Lldp().Enabled().State())
	lcancel()
	if err != nil {
		failures = append(failures, fmt.Sprintf("reading /lldp/state/enabled: %v", err))
	} else if got, present := lv.Val(); present != e.baseLLDPPresent || got != e.baseLLDPState {
		if !(e.baseLLDPState && fvStateMatches(got, present, true, e.missingDefaultOK)) {
			failures = append(failures, fmt.Sprintf("/lldp/state/enabled = %v (present %t), baseline %v (present %t)", got, present, e.baseLLDPState, e.baseLLDPPresent))
		}
	}
	for ic, base := range e.baseNodeIDs {
		nctx, ncancel := read()
		cur, err := readConfig(nctx, e.dutC, gnmi.OC().Component(ic).IntegratedCircuit().NodeId().Config())
		ncancel()
		if err != nil {
			failures = append(failures, fmt.Sprintf("reading node-id of %s: %v", ic, err))
			continue
		}
		got, ok := cur.Val()
		want, wantOK := base.Val()
		if ok != wantOK || got != want {
			failures = append(failures, fmt.Sprintf("%s node-id = %d (present %t), baseline %d (present %t)", ic, got, ok, want, wantOK))
		}
	}
	bctx, bcancel := read()
	bt, err := ygnmi.Get(bctx, e.dutC, gnmi.OC().System().BootTime().State())
	bcancel()
	if err != nil {
		failures = append(failures, fmt.Sprintf("reading /system/state/boot-time: %v", err))
	} else if bt != e.baseBootTime {
		failures = append(failures, fmt.Sprintf("/system/state/boot-time = %d, baseline %d (DUT rebooted or crashed)", bt, e.baseBootTime))
	}

	for _, n := range e.journal.retainedNotes() {
		t.Logf("README Cleanup Step 9: %s", n)
	}
	if len(failures) > 0 {
		t.Errorf("FAIL (cleanup not verified):\n  %s", strings.Join(failures, "\n  "))
		return
	}
	t.Log("README Cleanup Step 9: DUT restored to baseline and healthy")
}
