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

package gnoiconcurrencyduringgribip4rt_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/google/gopacket"
	"github.com/google/gopacket/layers"
	"github.com/google/gopacket/pcapgo"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	gribipb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ygnmi/ygnmi"
	p4v1pb "github.com/p4lang/p4runtime/go/p4/v1"
)

// configureATE builds the OTG configuration: the 4 dual-stack ports, the B1
// and B2 flows, the TE-1.24.4 reflection flow, and the capture on ATE port3.
func configureATE(t *testing.T, ate *ondatra.ATEDevice, dutPort4MAC string) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	for _, pp := range portPairs {
		pp.ate.AddToOTG(top, ate.Port(t, pp.name), pp.dut)
	}
	addTransitFlow(top, flowTransitV4, false)
	addTransitFlow(top, flowTransitV6, true)

	port1 := ate.Port(t, "port1").ID()
	addRawFlow(top, rawFlowSpec{name: flowLLDP, port: port1, srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS})
	addRawFlow(top, rawFlowSpec{name: flowLLDPStep2, port: port1, srcMAC: atePort1.MAC, dstMAC: lldpDstMAC, etherType: lldpEtherType, size: lldpFrameSize, pps: lldpPPS, count: step2FrameCount})
	addRawFlow(top, rawFlowSpec{name: flowReflection, port: ate.Port(t, "port4").ID(), srcMAC: atePort4.MAC, dstMAC: dutPort4MAC, etherType: reflectionEtherType, size: transitFrameSize, pps: reflectionPPS, count: reflectionFrameCount})

	top.Captures().Add().SetName(capturePort3).SetPortNames([]string{ate.Port(t, "port3").ID()}).SetFormat(gosnappi.CaptureFormat.PCAP)
	return top
}

// addTransitFlow adds a B1 protected transit flow from ATE port1 to port2.
func addTransitFlow(top gosnappi.Config, name string, isIPv6 bool) {
	f := top.Flows().Add().SetName(name)
	f.Metrics().SetEnable(true)
	f.Size().SetFixed(transitFrameSize)
	f.Rate().SetPps(transitPPS)
	f.Duration().Continuous()
	f.Packet().Add().Ethernet().Src().SetValue(atePort1.MAC)
	if isIPv6 {
		f.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv6"}).SetRxNames([]string{atePort2.Name + ".IPv6"})
		v6 := f.Packet().Add().Ipv6()
		v6.Src().SetValue(atePort1.IPv6)
		v6.Dst().SetValue(protectedV6Dst)
		v6.HopLimit().SetValue(transitTTL)
		return
	}
	f.TxRx().Device().SetTxNames([]string{atePort1.Name + ".IPv4"}).SetRxNames([]string{atePort2.Name + ".IPv4"})
	v4 := f.Packet().Add().Ipv4()
	v4.Src().SetValue(atePort1.IPv4)
	v4.Dst().SetValue(protectedV4Dst)
	v4.TimeToLive().SetValue(transitTTL)
}

type rawFlowSpec struct {
	name, port, srcMAC, dstMAC string
	etherType                  uint32
	size                       uint32
	pps                        uint64
	// count is the number of frames to send; 0 sends continuously.
	count uint32
}

// addRawFlow adds a raw Ethernet flow transmitted and received on one port.
func addRawFlow(top gosnappi.Config, s rawFlowSpec) {
	f := top.Flows().Add().SetName(s.name)
	f.Metrics().SetEnable(true)
	f.TxRx().Port().SetTxName(s.port).SetRxNames([]string{s.port})
	eth := f.Packet().Add().Ethernet()
	eth.Src().SetValue(s.srcMAC)
	eth.Dst().SetValue(s.dstMAC)
	eth.EtherType().SetValue(s.etherType)
	f.Size().SetFixed(s.size)
	f.Rate().SetPps(s.pps)
	if s.count == 0 {
		f.Duration().Continuous()
		return
	}
	f.Duration().FixedPackets().SetPackets(s.count)
}

func setFlowState(t *testing.T, ate *ondatra.ATEDevice, flows []string, state gosnappi.StateTrafficFlowTransmitStateEnum) {
	t.Helper()
	cs := gosnappi.NewControlState()
	cs.Traffic().FlowTransmit().SetState(state).SetFlowNames(flows)
	ate.OTG().SetControlState(t, cs)
}

// awaitFlowStopped waits until the flow stops transmitting and returns its
// transmitted frame count.
func awaitFlowStopped(t *testing.T, ate *ondatra.ATEDevice, flow string, timeout time.Duration) uint64 {
	t.Helper()
	if _, ok := gnmi.Watch(t, ate.OTG(), gnmi.OTG().Flow(flow).Transmit().State(), timeout, func(v *ygnmi.Value[bool]) bool {
		tx, present := v.Val()
		return present && !tx
	}).Await(t); !ok {
		t.Errorf("OTG flow %s did not stop transmitting within %v", flow, timeout)
	}
	return gnmi.Get(t, ate.OTG(), gnmi.OTG().Flow(flow).Counters().OutPkts().State())
}

// lldpPacketOutPayload builds the B3 LLDP frame.
func lldpPacketOutPayload() ([]byte, error) {
	src, err := net.ParseMAC(packetOutSrcMAC)
	if err != nil {
		return nil, err
	}
	dst, err := net.ParseMAC(lldpDstMAC)
	if err != nil {
		return nil, err
	}
	buf := gopacket.NewSerializeBuffer()
	if err := gopacket.SerializeLayers(buf, gopacket.SerializeOptions{FixLengths: true},
		&layers.Ethernet{SrcMAC: src, DstMAC: dst, EthernetType: layers.EthernetTypeLinkLayerDiscovery},
		&layers.LinkLayerDiscovery{
			ChassisID: layers.LLDPChassisID{Subtype: layers.LLDPChassisIDSubTypeMACAddr, ID: src},
			PortID:    layers.LLDPPortID{Subtype: layers.LLDPPortIDSubtypeIfaceName, ID: []byte("te-1-24")},
			TTL:       120,
		},
	); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// packetOutMessage returns the B3 PacketOut with egress_port = "3" and
// submit_to_ingress = 0.
func packetOutMessage(payload []byte) *p4v1pb.StreamMessageRequest {
	msg := p4rtutils.PacketOutWithEgressPortGet(payload, packetOutEgressPortID, false)
	pkt := msg.GetPacket()
	pkt.Metadata = append(pkt.Metadata, &p4v1pb.PacketMetadata{MetadataId: packetOutSubmitToIngressID, Value: []byte{0}})
	return msg
}

// lldpEntryInfo returns the protected LLDP punt entry.
func lldpEntryInfo(typ p4v1pb.Update_Type) *p4rtutils.ACLWbbIngressTableEntryInfo {
	return &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, EtherType: lldpEtherType, EtherTypeMask: 0xffff, Priority: 1, Action: actionTrap}
}

// churnEntryInfos returns the 7 B4 churn entries: 6 traceroute entries and 1
// ND/GDP entry.
func churnEntryInfos(typ p4v1pb.Update_Type, action string) []*p4rtutils.ACLWbbIngressTableEntryInfo {
	var infos []*p4rtutils.ACLWbbIngressTableEntryInfo
	for _, ipv6 := range []bool{false, true} {
		for ttl := uint8(0); ttl <= 2; ttl++ {
			info := &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, TTL: ttl, TTLMask: 0xff, Priority: 1, Action: action}
			if ipv6 {
				info.IsIpv6 = 1
			} else {
				info.IsIpv4 = 1
			}
			infos = append(infos, info)
		}
	}
	return append(infos, &p4rtutils.ACLWbbIngressTableEntryInfo{Type: typ, EtherType: gdpEtherType, EtherTypeMask: 0xffff, Priority: 1, Action: action})
}

// expectedEntries maps the key of each expected acl_wbb_ingress_table entry to
// its action ID.
func expectedEntries(infos []*p4rtutils.ACLWbbIngressTableEntryInfo) map[string]uint32 {
	want := make(map[string]uint32, len(infos))
	for _, u := range p4rtutils.ACLWbbIngressTableEntryGet(infos) {
		te := u.GetEntity().GetTableEntry()
		want[tableEntryKey(te)] = te.GetAction().GetAction().GetActionId()
	}
	return want
}

// checkEntries compares read entries with the expected entries.
func checkEntries(got []*p4v1pb.TableEntry, want map[string]uint32) error {
	if len(got) != len(want) {
		return fmt.Errorf("P4Runtime.Read returned %d non-const entries, want %d", len(got), len(want))
	}
	for _, e := range got {
		action, ok := want[tableEntryKey(e)]
		if !ok {
			return fmt.Errorf("P4Runtime.Read returned unexpected entry %v", e)
		}
		if gotAction := e.GetAction().GetAction().GetActionId(); gotAction != action {
			return fmt.Errorf("entry %v action got %d, want %d", e.GetMatch(), gotAction, action)
		}
	}
	return nil
}

// latencySample is the latency of one gRIBI operation or P4RT write.
type latencySample struct {
	sentAt  time.Time
	latency time.Duration
}

// p99 returns the 99th percentile latency of the samples sent in [from, to].
// If from is zero, all samples are used.
func p99(samples []latencySample, from, to time.Time) (time.Duration, int) {
	var lat []time.Duration
	for _, s := range samples {
		if from.IsZero() || (!s.sentAt.Before(from) && !s.sentAt.After(to)) {
			lat = append(lat, s.latency)
		}
	}
	if len(lat) == 0 {
		return 0, 0
	}
	slices.Sort(lat)
	idx := int(math.Ceil(0.99*float64(len(lat)))) - 1
	return lat[max(idx, 0)], len(lat)
}

// errorLog records errors found by a background worker.
type errorLog struct {
	count int
	first []string
}

func (l *errorLog) add(format string, args ...any) {
	l.count++
	if len(l.first) < maxLoggedErrors {
		l.first = append(l.first, fmt.Sprintf(format, args...))
	}
}

func (l *errorLog) String() string {
	return fmt.Sprintf("%d error(s), first: %s", l.count, strings.Join(l.first, "; "))
}

// gribiChurnStats collects the B5 results.
type gribiChurnStats struct {
	mu       sync.Mutex
	cycles   int
	ops      int
	failures errorLog
	samples  []latencySample
	fatal    error
}

func (s *gribiChurnStats) record(results []gribiOpResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range results {
		s.ops++
		if r.status != gribipb.AFTResult_FIB_PROGRAMMED {
			s.failures.add("operation %d: got %v (%s), want FIB_PROGRAMMED", r.id, r.status, r.errMsg)
			continue
		}
		if r.latency > maxGRIBIAckLatency {
			s.failures.add("operation %d: ack latency %v exceeds %v", r.id, r.latency, maxGRIBIAckLatency)
		}
		s.samples = append(s.samples, latencySample{sentAt: r.sentAt, latency: r.latency})
	}
}

// churnBatches returns the B5 ModifyRequest batches: 20 IPv4 batches followed
// by 20 IPv6 batches of churnOpsPerRequest entries each.
func churnBatches(ni string) [][]fluent.GRIBIEntry {
	var v4, v6 []fluent.GRIBIEntry
	for i := 0; i < churnPrefixCount; i++ {
		v4 = append(v4, fluent.IPv4Entry().WithNetworkInstance(ni).
			WithPrefix(fmt.Sprintf("100.%d.%d.0/24", 64+i/256, i%256)).WithNextHopGroup(nhgChurnV4))
		v6 = append(v6, fluent.IPv6Entry().WithNetworkInstance(ni).
			WithPrefix(fmt.Sprintf("2001:db8:%x::/64", 0x1000+i)).WithNextHopGroup(nhgChurnV6))
	}
	var batches [][]fluent.GRIBIEntry
	for _, entries := range [][]fluent.GRIBIEntry{v4, v6} {
		for start := 0; start < len(entries); start += churnOpsPerRequest {
			batches = append(batches, entries[start:min(start+churnOpsPerRequest, len(entries))])
		}
	}
	return batches
}

// churnPrefixes returns the set of the 4,000 B5 churn prefixes.
func churnPrefixes() map[string]bool {
	set := make(map[string]bool, 2*churnPrefixCount)
	for i := 0; i < churnPrefixCount; i++ {
		set[fmt.Sprintf("100.%d.%d.0/24", 64+i/256, i%256)] = true
		set[fmt.Sprintf("2001:db8:%x::/64", 0x1000+i)] = true
	}
	return set
}

// sendPaced sends one ModifyRequest per batch at churnRequestsPerSecond with
// at most churnMaxInFlight requests awaiting acknowledgement.
func sendPaced(ctx context.Context, s *gribiSession, batches [][]fluent.GRIBIEntry, op gribipb.AFTOperation_Operation) ([]*gribiRequest, error) {
	ticker := time.NewTicker(time.Second / churnRequestsPerSecond)
	defer ticker.Stop()
	inFlight := make(chan struct{}, churnMaxInFlight)
	var reqs []*gribiRequest
	for i, b := range batches {
		if i > 0 {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return reqs, ctx.Err()
			}
		}
		select {
		case inFlight <- struct{}{}:
		case <-ctx.Done():
			return reqs, ctx.Err()
		case <-s.recvDone:
			return reqs, s.streamHealthy()
		}
		req, err := s.send(b, op, false)
		if err != nil {
			return reqs, err
		}
		reqs = append(reqs, req)
		go func() {
			select {
			case <-req.done:
			case <-s.recvDone:
			case <-ctx.Done():
			}
			<-inFlight
		}()
	}
	return reqs, nil
}

// runGRIBIChurn runs B5 cycles until stop is closed; the current cycle is
// always completed. It never uses *testing.T.
func runGRIBIChurn(ctx context.Context, s *gribiSession, batches [][]fluent.GRIBIEntry, stop <-chan struct{}, stats *gribiChurnStats) {
	for {
		select {
		case <-stop:
			return
		default:
		}
		for _, op := range []gribipb.AFTOperation_Operation{gribipb.AFTOperation_ADD, gribipb.AFTOperation_DELETE} {
			reqs, err := sendPaced(ctx, s, batches, op)
			if err == nil {
				actx, cancel := context.WithTimeout(ctx, churnAckTimeout)
				err = s.await(actx, reqs...)
				cancel()
			}
			stats.record(s.collect(reqs...))
			if err != nil {
				stats.mu.Lock()
				stats.fatal = fmt.Errorf("gRIBI churn %v: %w", op, err)
				stats.mu.Unlock()
				return
			}
		}
		stats.mu.Lock()
		stats.cycles++
		stats.mu.Unlock()
	}
}

// p4rtChurnStats collects the B4 results.
type p4rtChurnStats struct {
	mu        sync.Mutex
	cycles    int
	writes    int
	writeErrs errorLog
	readErrs  errorLog
	samples   []latencySample
}

func (s *p4rtChurnStats) recordWrite(start time.Time, err error, step string) {
	lat := time.Since(start)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	if err != nil {
		s.writeErrs.add("%s: %v", step, err)
		return
	}
	s.samples = append(s.samples, latencySample{sentAt: start, latency: lat})
}

func (s *p4rtChurnStats) recordRead(entries []*p4v1pb.TableEntry, err error, want map[string]uint32, step string) {
	if err == nil {
		err = checkEntries(entries, want)
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readErrs.add("%s: %v", step, err)
}

// runP4RTChurn runs one B4 cycle per second until stop is closed; the current
// cycle is always completed. It never uses *testing.T.
func runP4RTChurn(ctx context.Context, s *p4rtSession, modifyUnsupported bool, stop <-chan struct{}, stats *p4rtChurnStats) {
	afterModify := expectedEntries(append(churnEntryInfos(p4v1pb.Update_INSERT, actionCopy), lldpEntryInfo(p4v1pb.Update_INSERT)))
	afterDelete := expectedEntries([]*p4rtutils.ACLWbbIngressTableEntryInfo{lldpEntryInfo(p4v1pb.Update_INSERT)})
	write := func(typ p4v1pb.Update_Type, action, step string) {
		start := time.Now()
		stats.recordWrite(start, s.write(p4rtutils.ACLWbbIngressTableEntryGet(churnEntryInfos(typ, action))), step)
	}
	ticker := time.NewTicker(p4rtChurnInterval)
	defer ticker.Stop()
	for {
		write(p4v1pb.Update_INSERT, actionTrap, "INSERT")
		if modifyUnsupported {
			write(p4v1pb.Update_DELETE, actionTrap, "DELETE before re-INSERT")
			write(p4v1pb.Update_INSERT, actionCopy, "re-INSERT with copy action")
		} else {
			write(p4v1pb.Update_MODIFY, actionCopy, "MODIFY")
		}
		entries, err := s.readNonConst()
		stats.recordRead(entries, err, afterModify, "Read after MODIFY")
		write(p4v1pb.Update_DELETE, actionCopy, "DELETE")
		entries, err = s.readNonConst()
		stats.recordRead(entries, err, afterDelete, "Read after DELETE")
		stats.mu.Lock()
		stats.cycles++
		stats.mu.Unlock()
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// packetOutStats collects the B3 results.
type packetOutStats struct {
	mu   sync.Mutex
	sent int
	errs errorLog
}

// runPacketOut sends packetOutPerSecond PacketOut messages per second until
// stop is closed or limit messages were sent (limit 0 means no limit). It
// never uses *testing.T.
func runPacketOut(ctx context.Context, s *p4rtSession, msg *p4v1pb.StreamMessageRequest, limit int, stop <-chan struct{}, stats *packetOutStats) {
	ticker := time.NewTicker(time.Second / packetOutPerSecond)
	defer ticker.Stop()
	name := s.stream
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		err := s.client.StreamChannelSendMsg(&name, msg)
		stats.mu.Lock()
		if err != nil {
			stats.errs.add("PacketOut: %v", err)
		} else {
			stats.sent++
		}
		done := limit > 0 && stats.sent >= limit
		stats.mu.Unlock()
		if done {
			return
		}
	}
}

// windowSpec defines a measurement window.
type windowSpec struct {
	name string
	// churn starts B4 and B5.
	churn bool
	// lldpFlow is the B2 flow.
	lldpFlow string
	// packetOutLimit limits the number of B3 PacketOuts (0 means no limit).
	packetOutLimit int
}

// loadWindow is a running measurement window.
type loadWindow struct {
	env  *testEnv
	spec windowSpec

	cancel      context.CancelFunc
	stopChurn   chan struct{}
	stopPktOut  chan struct{}
	churnWG     sync.WaitGroup
	pktOutDone  chan struct{}
	stopOnce    sync.Once
	captureCS   gosnappi.ControlState
	pktInBase   uint64
	port3InBase uint64

	gribiStats  *gribiChurnStats
	p4rtStats   *p4rtChurnStats
	pktOutStats *packetOutStats
}

// windowResult holds the data collected when a window is stopped.
type windowResult struct {
	end           time.Time
	transit       map[string][2]uint64
	lldpTx        uint64
	packetIns     int
	packetInDrops uint64
	packetOuts    int
	packetOutErrs errorLog
	captured      int
	gribiStats    *gribiChurnStats
	p4rtStats     *p4rtChurnStats
	gribiErr      error
	p4rtErr       error
	s1            monitorReport
}

func (env *testEnv) transitFlows() []string {
	return []string{flowTransitV4, flowTransitV6}
}

// startWindow starts the background load of spec.
func (env *testEnv) startWindow(t *testing.T, spec windowSpec) *loadWindow {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &loadWindow{
		env:         env,
		spec:        spec,
		cancel:      cancel,
		stopChurn:   make(chan struct{}),
		stopPktOut:  make(chan struct{}),
		pktOutDone:  make(chan struct{}),
		gribiStats:  &gribiChurnStats{},
		p4rtStats:   &p4rtChurnStats{},
		pktOutStats: &packetOutStats{},
	}
	t.Cleanup(w.abort)
	t.Logf("%s: starting background load (churn: %v)", spec.name, spec.churn)

	env.p4rt.packetIns(0, 0)
	w.pktInBase = env.p4rt.packetCounters().RxPktCntr
	w.port3InBase = gnmi.Get(t, env.ate.OTG(), gnmi.OTG().Port(env.ate.Port(t, "port3").ID()).Counters().InFrames().State())
	env.s1.beginWindow()
	w.captureCS = otgutils.StartCapture(t, env.ate.OTG())
	flows := append(env.transitFlows(), spec.lldpFlow)
	t.Cleanup(func() { setFlowState(t, env.ate, flows, gosnappi.StateTrafficFlowTransmitState.STOP) })
	setFlowState(t, env.ate, flows, gosnappi.StateTrafficFlowTransmitState.START)

	go func() {
		defer close(w.pktOutDone)
		runPacketOut(ctx, env.p4rt, env.packetOut, spec.packetOutLimit, w.stopPktOut, w.pktOutStats)
	}()
	if spec.churn {
		w.churnWG.Add(2)
		go func() {
			defer w.churnWG.Done()
			runP4RTChurn(ctx, env.p4rt, deviations.P4RTModifyTableEntryUnsupported(env.dut), w.stopChurn, w.p4rtStats)
		}()
		go func() {
			defer w.churnWG.Done()
			runGRIBIChurn(ctx, env.gribi, env.churnBatches, w.stopChurn, w.gribiStats)
		}()
	}
	return w
}

// abort stops all background workers without waiting for cycles to finish.
func (w *loadWindow) abort() {
	w.cancel()
	w.stopOnce.Do(func() {
		close(w.stopChurn)
		close(w.stopPktOut)
	})
	w.churnWG.Wait()
	<-w.pktOutDone
}

// stop stops the window as described in the README (B5 and B4 finish their
// current cycle, then B3, B1, and B2 are stopped) and collects the results.
func (w *loadWindow) stop(t *testing.T) *windowResult {
	t.Helper()
	env := w.env
	t.Logf("%s: stopping background load", w.spec.name)
	w.stopOnce.Do(func() {
		close(w.stopChurn)
		w.churnWG.Wait()
		close(w.stopPktOut)
	})
	<-w.pktOutDone
	setFlowState(t, env.ate, append(env.transitFlows(), w.spec.lldpFlow), gosnappi.StateTrafficFlowTransmitState.STOP)
	r := &windowResult{
		end:        time.Now(),
		transit:    make(map[string][2]uint64),
		gribiStats: w.gribiStats,
		p4rtStats:  w.p4rtStats,
	}
	w.pktOutStats.mu.Lock()
	r.packetOuts, r.packetOutErrs = w.pktOutStats.sent, w.pktOutStats.errs
	w.pktOutStats.mu.Unlock()

	for _, f := range env.transitFlows() {
		tx, rx := otgutils.GetFlowStats(t, env.ate.OTG(), f, flowStatsTimeout)
		r.transit[f] = [2]uint64{tx, rx}
	}
	r.lldpTx = awaitFlowStopped(t, env.ate, w.spec.lldpFlow, flowStatsTimeout)
	r.packetIns = countLLDPPacketIns(env.p4rt.packetIns(w.pktInBase+r.lldpTx, drainTimeout))
	r.packetInDrops = env.p4rt.packetCounters().RxPktCntrDrop

	port3 := env.ate.Port(t, "port3").ID()
	gnmi.Watch(t, env.ate.OTG(), gnmi.OTG().Port(port3).Counters().InFrames().State(), drainTimeout, func(v *ygnmi.Value[uint64]) bool {
		got, ok := v.Val()
		return ok && got >= w.port3InBase+uint64(r.packetOuts)
	}).Await(t)
	otgutils.StopCapture(t, env.ate.OTG(), w.captureCS)
	r.captured = countCapturedPacketOuts(t, env.ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(port3)))

	r.gribiErr = env.gribi.streamHealthy()
	r.p4rtErr = env.p4rt.streamHealthy()
	r.s1 = env.s1.report(r.end)
	w.cancel()
	return r
}

// countLLDPPacketIns counts the B2 LLDP PacketIns (EtherType 0x88cc, source
// MAC of ATE port1, ingress_port "1").
func countLLDPPacketIns(pkts []*p4rt_client.P4RTPacketInfo) int {
	n := 0
	for _, p := range pkts {
		eth, ok := gopacket.NewPacket(p.Pkt.GetPayload(), layers.LayerTypeEthernet, gopacket.Default).Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
		if !ok || eth.EthernetType != layers.EthernetTypeLinkLayerDiscovery || !strings.EqualFold(eth.SrcMAC.String(), atePort1.MAC) {
			continue
		}
		for _, md := range p.Pkt.GetMetadata() {
			if md.GetMetadataId() == packetInIngressPortID && string(md.GetValue()) == fmt.Sprint(dutPort1.ID) {
				n++
				break
			}
		}
	}
	return n
}

// countCapturedPacketOuts counts the B3 frames (EtherType 0x88cc, source MAC
// 02:00:00:00:00:aa) in a pcap capture.
func countCapturedPacketOuts(t *testing.T, capture []byte) int {
	t.Helper()
	r, err := pcapgo.NewReader(bytes.NewReader(capture))
	if err != nil {
		t.Errorf("Could not parse ATE port3 capture: %v", err)
		return 0
	}
	n := 0
	for {
		data, _, err := r.ReadPacketData()
		if err == io.EOF {
			return n
		}
		if err != nil {
			t.Errorf("Could not read ATE port3 capture: %v", err)
			return n
		}
		eth, ok := gopacket.NewPacket(data, layers.LayerTypeEthernet, gopacket.Default).Layer(layers.LayerTypeEthernet).(*layers.Ethernet)
		if ok && eth.EthernetType == layers.EthernetTypeLinkLayerDiscovery && strings.EqualFold(eth.SrcMAC.String(), packetOutSrcMAC) {
			n++
		}
	}
}

// latencyBaseline holds L99_gribi_base and L99_p4rt_base.
type latencyBaseline struct {
	gribi, p4rt time.Duration
}

// windowCriteria selects the criteria evaluated for a window.
type windowCriteria struct {
	// churn evaluates W4, W5, W8, and W9.
	churn bool
	// latency evaluates W10 over the operations sent in [gnoiStart, gnoiEnd].
	latency             *latencyBaseline
	gnoiStart, gnoiEnd  time.Time
	allowedPort4Changes []string
}

// verifyWindow evaluates the window criteria W1-W10.
func (env *testEnv) verifyWindow(t *testing.T, r *windowResult, c windowCriteria) {
	t.Helper()
	t.Run("W1 Transit", func(t *testing.T) {
		for _, f := range env.transitFlows() {
			tx, rx := r.transit[f][0], r.transit[f][1]
			if tx == 0 || rx != tx {
				t.Errorf("Flow %s: frames_rx %d, frames_tx %d, want frames_rx == frames_tx > 0", f, rx, tx)
			}
		}
	})
	t.Run("W2 PacketIn", func(t *testing.T) {
		if r.lldpTx == 0 || uint64(r.packetIns) != r.lldpTx {
			t.Errorf("LLDP PacketIns got %d, want %d (B2 frames_tx)", r.packetIns, r.lldpTx)
		}
		if r.packetInDrops != 0 {
			t.Errorf("P4RT client dropped %d PacketIns because its queue was full", r.packetInDrops)
		}
	})
	t.Run("W3 PacketOut", func(t *testing.T) {
		if r.packetOutErrs.count != 0 {
			t.Errorf("PacketOut errors: %v", r.packetOutErrs.String())
		}
		// The P4RT client library discards StreamError messages, so a rejected
		// PacketOut is detected as a missing frame in the capture.
		if r.packetOuts == 0 || r.captured != r.packetOuts {
			t.Errorf("PacketOut frames captured on ATE port3 got %d, want %d (PacketOuts sent)", r.captured, r.packetOuts)
		}
	})
	if c.churn {
		t.Run("W4 gRIBI", func(t *testing.T) { verifyGRIBIChurn(t, r) })
		t.Run("W5 P4RT writes", func(t *testing.T) { verifyP4RTChurn(t, r) })
	}
	t.Run("W6 P4RT session", func(t *testing.T) {
		if r.p4rtErr != nil {
			t.Error(r.p4rtErr)
		}
	})
	t.Run("W7 gNMI and ports", func(t *testing.T) { env.verifyS1(t, r.s1, c.allowedPort4Changes) })
	if !c.churn {
		return
	}
	t.Run("W8 Post-churn state", func(t *testing.T) { env.verifyProgrammedState(t) })
	t.Run("W9 Stability", func(t *testing.T) {
		for _, err := range verifyStability(t, env.dut, env.s0) {
			t.Error(err)
		}
	})
	if c.latency != nil {
		t.Run("W10 Latency", func(t *testing.T) { verifyLatency(t, r, c) })
	}
}

func verifyGRIBIChurn(t *testing.T, r *windowResult) {
	t.Helper()
	s := r.gribiStats
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fatal != nil {
		t.Errorf("gRIBI churn aborted: %v", s.fatal)
	}
	if r.gribiErr != nil {
		t.Error(r.gribiErr)
	}
	if s.cycles == 0 {
		t.Errorf("No complete gRIBI churn cycle ran (%d operations)", s.ops)
	}
	if s.failures.count != 0 {
		t.Errorf("gRIBI churn: %v", s.failures.String())
	}
	t.Logf("gRIBI churn: %d cycles, %d operations", s.cycles, s.ops)
}

func verifyP4RTChurn(t *testing.T, r *windowResult) {
	t.Helper()
	s := r.p4rtStats
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cycles == 0 {
		t.Error("No complete P4RT churn cycle ran")
	}
	if s.writeErrs.count != 0 {
		t.Errorf("P4Runtime.Write: %v", s.writeErrs.String())
	}
	if s.readErrs.count != 0 {
		t.Errorf("P4Runtime.Read: %v", s.readErrs.String())
	}
	t.Logf("P4RT churn: %d cycles, %d writes", s.cycles, s.writes)
}

// verifyS1 evaluates W7.
func (env *testEnv) verifyS1(t *testing.T, s1 monitorReport, allowedPort4Changes []string) {
	t.Helper()
	if s1.err != nil {
		t.Errorf("S1 subscription closed: %v", s1.err)
	}
	port4 := env.dut.Port(t, "port4").Name()
	for _, e := range s1.operEvents {
		if e.intf == port4 && slices.Contains(allowedPort4Changes, e.value) {
			continue
		}
		if e.value != "UP" {
			t.Errorf("Interface %s reported oper-status %s at %v", e.intf, e.value, e.at.Format(time.RFC3339))
		}
	}
	for _, pp := range portPairs {
		name := env.dut.Port(t, pp.name).Name()
		if got := s1.operLatest[name]; got != "UP" {
			t.Errorf("Interface %s latest oper-status got %q, want UP", name, got)
		}
	}
	if len(s1.maxGap) != 2*len(samplePortNames) {
		t.Errorf("S1 received SAMPLE updates for %d counter leaves, want %d", len(s1.maxGap), 2*len(samplePortNames))
	}
	for k, gap := range s1.maxGap {
		if gap > maxSampleGap {
			t.Errorf("S1 counter %s: SAMPLE updates %v apart, want at most %v", k, gap, maxSampleGap)
		}
	}
	for _, c := range s1.nhgChanges {
		t.Errorf("Protected AFT entry changed: %s", c)
	}
}

// verifyLatency evaluates W10.
func verifyLatency(t *testing.T, r *windowResult, c windowCriteria) {
	t.Helper()
	r.gribiStats.mu.Lock()
	gribiP99, gribiN := p99(r.gribiStats.samples, c.gnoiStart, c.gnoiEnd)
	r.gribiStats.mu.Unlock()
	r.p4rtStats.mu.Lock()
	p4rtP99, p4rtN := p99(r.p4rtStats.samples, c.gnoiStart, c.gnoiEnd)
	r.p4rtStats.mu.Unlock()

	gribiBound := max(2*c.latency.gribi, c.latency.gribi+gribiLatencyFloor)
	p4rtBound := max(2*c.latency.p4rt, c.latency.p4rt+p4rtLatencyFloor)
	t.Logf("p99 gRIBI ack latency %v over %d operations (bound %v); p99 P4RT write latency %v over %d writes (bound %v)", gribiP99, gribiN, gribiBound, p4rtP99, p4rtN, p4rtBound)
	if gribiN == 0 || p4rtN == 0 {
		t.Errorf("No gRIBI (%d) or P4RT (%d) operation was sent while gNOI RPCs ran", gribiN, p4rtN)
	}
	if gribiP99 > gribiBound {
		t.Errorf("p99 gRIBI ack latency got %v, want <= %v", gribiP99, gribiBound)
	}
	if p4rtP99 > p4rtBound {
		t.Errorf("p99 P4RT write latency got %v, want <= %v", p4rtP99, p4rtBound)
	}
}
