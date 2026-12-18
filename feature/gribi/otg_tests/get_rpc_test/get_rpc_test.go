// Copyright 2022 Google LLC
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

package get_rpc_test

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gribi"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	aftpb "github.com/openconfig/gribi/v1/proto/gribi_aft"
	spb "github.com/openconfig/gribi/v1/proto/service"
	"github.com/openconfig/gribigo/client"
	"github.com/openconfig/gribigo/fluent"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	ipv4PrefixLen             = 30
	ipv6PrefixLen             = 126
	nhIndex                   = 1
	nhgIndex                  = 42
	unresolvedNHIndex         = 1001
	unresolvedNHGIndex        = 1042
	staticCIDR                = "198.51.100.192/26"
	unresolvedPrefix          = "203.0.113.0/24"
	unresolvedNextHop         = "192.0.2.254"
	vrfA                      = "VRF-A"
	vrfEmpty                  = "VRF-EMPTY"
	vrfNonExistent            = "VRF-NONEXISTENT"
	clientAInitialElectionLow = 12
	clientBElectionLow        = 11
	scaleCount                = 1000
	scaleV4TunnelPfx          = "100.64.4.0/24"
	scaleV4BackupPfx          = "100.64.5.0/28"
	scaleV6TunnelPfx          = "2001:db8:20::%x/128"
	v6MultiVRFPfx             = "2001:db8:30::%x/128"
	getLatencyBudget          = 5 * time.Second
	baselineTimeout           = time.Minute
	scaleTimeout              = 2 * time.Minute
	modifyBatchSize           = 200
	maxReportedErrors         = 20
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::1",
		IPv6Len: ipv6PrefixLen,
	}
	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:00:01:01:01:01",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:1::2",
		IPv6Len: ipv6PrefixLen,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::1",
		IPv6Len: ipv6PrefixLen,
	}
	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:00:02:01:01:01",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
		IPv6:    "2001:db8:2::2",
		IPv6Len: ipv6PrefixLen,
	}
	ateDstNetCIDR = []string{"198.51.100.0/26", "198.51.100.64/26", "198.51.100.128/26"}
)

// configInterfaceDUT configures the interface with the Addrs.
func configInterfaceDUT(intObj *oc.Interface, a *attrs.Attributes, dut *ondatra.DUTDevice) *oc.Interface {
	intObj.Description = ygot.String(a.Desc)
	intObj.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	if deviations.InterfaceEnabled(dut) {
		intObj.Enabled = ygot.Bool(true)
	}
	s := intObj.GetOrCreateSubinterface(0)
	s4 := s.GetOrCreateIpv4()
	if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
		s4.Enabled = ygot.Bool(true)
	}
	s4a := s4.GetOrCreateAddress(a.IPv4)
	s4a.PrefixLength = ygot.Uint8(ipv4PrefixLen)
	s6 := s.GetOrCreateIpv6()
	if deviations.InterfaceEnabled(dut) {
		s6.Enabled = ygot.Bool(true)
	}
	s6a := s6.GetOrCreateAddress(a.IPv6)
	s6a.PrefixLength = ygot.Uint8(ipv6PrefixLen)
	return intObj
}

// configureDUT configures port1, port2 on the DUT.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	// Ensure the platform-specific default network instance exists before
	// configuring interfaces and programming gRIBI next-hops.
	fptest.ConfigureDefaultNetworkInstance(t, dut)
	d := gnmi.OC()
	batch := new(gnmi.SetBatch)
	p1 := dut.Port(t, "port1")
	intObj1 := &oc.Interface{Name: ygot.String(p1.Name())}
	gnmi.BatchReplace(batch, d.Interface(p1.Name()).Config(), configInterfaceDUT(intObj1, &dutPort1, dut))
	p2 := dut.Port(t, "port2")
	intObj2 := &oc.Interface{Name: ygot.String(p2.Name())}
	gnmi.BatchReplace(batch, d.Interface(p2.Name()).Config(), configInterfaceDUT(intObj2, &dutPort2, dut))
	batch.Set(t, dut)
	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, p1)
		fptest.SetPortSpeed(t, p2)
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
}

// configureATE configures port1, port2 on the ATE.
func configureATE(t *testing.T, ate *ondatra.ATEDevice) gosnappi.Config {
	t.Helper()
	ateConfig := gosnappi.NewConfig()
	ateConfig.Ports().Add().SetName(ate.Port(t, "port1").ID())
	intObj1 := ateConfig.Devices().Add().SetName(ate.Port(t, "port1").ID())
	eth1 := intObj1.Ethernets().Add().SetName(atePort1.Name + ".Eth").SetMac(atePort1.MAC)
	eth1.Connection().SetPortName(intObj1.Name())
	eth1.Ipv4Addresses().Add().SetName(atePort1.Name + ".IPv4").SetAddress(atePort1.IPv4).SetGateway(dutPort1.IPv4).SetPrefix(uint32(atePort1.IPv4Len))
	eth1.Ipv6Addresses().Add().SetName(atePort1.Name + ".IPv6").SetAddress(atePort1.IPv6).SetGateway(dutPort1.IPv6).SetPrefix(uint32(atePort1.IPv6Len))
	ateConfig.Ports().Add().SetName(ate.Port(t, "port2").ID())
	intObj2 := ateConfig.Devices().Add().SetName(ate.Port(t, "port2").ID())
	eth2 := intObj2.Ethernets().Add().SetName(atePort2.Name + ".Eth").SetMac(atePort2.MAC)
	eth2.Connection().SetPortName(intObj2.Name())
	eth2.Ipv4Addresses().Add().SetName(atePort2.Name + ".IPv4").SetAddress(atePort2.IPv4).SetGateway(dutPort2.IPv4).SetPrefix(uint32(atePort2.IPv4Len))
	eth2.Ipv6Addresses().Add().SetName(atePort2.Name + ".IPv6").SetAddress(atePort2.IPv6).SetGateway(dutPort2.IPv6).SetPrefix(uint32(atePort2.IPv6Len))
	return ateConfig
}

// awaitTimeout calls a fluent client Await, adding a timeout to the context.
func awaitTimeout(ctx context.Context, c *fluent.GRIBIClient, t testing.TB, timeout time.Duration) error {
	t.Helper()
	subctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.Await(subctx, t)
}

// testArgs holds the objects and state shared between the subtests.
type testArgs struct {
	ctx            context.Context
	clientA        *fluent.GRIBIClient
	clientB        *fluent.GRIBIClient
	dut            *ondatra.DUTDevice
	gribiStub      spb.GRIBIClient
	leaderEID      gribi.Uint128
	defaultScale   entrySet
	fibExempt      map[entryKey]bool
	defaultAllResp *spb.GetResponse
	vrfAEntries    entrySet
	vrfsCreated    bool
}

// entryKey identifies a gRIBI AFT entry by network instance, entry type and key.
type entryKey struct {
	ni   string
	kind string
	key  string
}

// String returns a string representation of the entryKey,
// including its network instance, entry kind, and key.
func (k entryKey) String() string { return fmt.Sprintf("%s/%s/%s", k.ni, k.kind, k.key) }

const (
	kindIPv4 = "ipv4"
	kindIPv6 = "ipv6"
	kindNHG  = "next_hop_group"
	kindNH   = "next_hop"
)

// entrySet maps entry keys to the expected AFTEntry (as programmed).
type entrySet map[entryKey]*spb.AFTEntry

// ofKind returns a new entrySet containing only entries
// that match the specified entry kind.
func (s entrySet) ofKind(kind string) entrySet {
	out := entrySet{}
	for k, v := range s {
		if k.kind == kind {
			out[k] = v
		}
	}
	return out
}

// mergeSets merges multiple entrySets into a single entrySet.
// If the same key exists in multiple sets, the value from the last set wins.
func mergeSets(sets ...entrySet) entrySet {
	out := entrySet{}
	for _, s := range sets {
		for k, v := range s {
			out[k] = v
		}
	}
	return out
}

// canonicalPrefix parses and returns the canonical string representation
// of an IP prefix. If parsing fails, it returns the original string.
func canonicalPrefix(p string) string {
	pfx, err := netip.ParsePrefix(p)
	if err != nil {
		return p
	}
	return pfx.String()
}

// canonicalIP parses and returns the canonical string representation
// of an IP address. If parsing fails, it returns the original string.
func canonicalIP(a string) string {
	ip, err := netip.ParseAddr(a)
	if err != nil {
		return a
	}
	return ip.String()
}

// keyOf returns an entryKey identifying the network instance, entry kind,
// and key of the specified AFT entry. It returns an error for unsupported
// AFT entry types.
func keyOf(e *spb.AFTEntry) (entryKey, error) {
	ni := e.GetNetworkInstance()
	switch v := e.GetEntry().(type) {
	case *spb.AFTEntry_Ipv4:
		return entryKey{ni, kindIPv4, canonicalPrefix(v.Ipv4.GetPrefix())}, nil
	case *spb.AFTEntry_Ipv6:
		return entryKey{ni, kindIPv6, canonicalPrefix(v.Ipv6.GetPrefix())}, nil
	case *spb.AFTEntry_NextHopGroup:
		return entryKey{ni, kindNHG, fmt.Sprint(v.NextHopGroup.GetId())}, nil
	case *spb.AFTEntry_NextHop:
		return entryKey{ni, kindNH, fmt.Sprint(v.NextHop.GetIndex())}, nil
	default:
		return entryKey{}, fmt.Errorf("unexpected AFT entry type %T", v)
	}
}

// clearEmptyWrappers recursively clears ywrapper fields that hold the zero
// value, so that a wrapper encoded as `{}` compares equal to an unset field.
func clearEmptyWrappers(m protoreflect.Message) {
	var toClear []protoreflect.FieldDescriptor
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList():
			if fd.Message() != nil {
				l := v.List()
				for i := 0; i < l.Len(); i++ {
					clearEmptyWrappers(l.Get(i).Message())
				}
			}
		case fd.IsMap():
		case fd.Message() != nil:
			sub := v.Message()
			if fd.Message().ParentFile().Package() == "ywrapper" && proto.Size(sub.Interface()) == 0 {
				toClear = append(toClear, fd)
				return true
			}
			clearEmptyWrappers(sub)
			if proto.Size(sub.Interface()) == 0 {
				toClear = append(toClear, fd)
			}
		}
		return true
	})
	for _, fd := range toClear {
		m.Clear(fd)
	}
}

// normalizeEntry returns a copy of e without rib/fib status, with canonical
// IP addresses and prefixes (RFC 5952 for IPv6) and with zero-value wrappers
// removed.
func normalizeEntry(e *spb.AFTEntry) *spb.AFTEntry {
	c := proto.Clone(e).(*spb.AFTEntry)
	c.RibStatus = spb.AFTEntry_UNAVAILABLE
	c.FibStatus = spb.AFTEntry_UNAVAILABLE
	switch v := c.GetEntry().(type) {
	case *spb.AFTEntry_Ipv4:
		v.Ipv4.Prefix = canonicalPrefix(v.Ipv4.GetPrefix())
	case *spb.AFTEntry_Ipv6:
		v.Ipv6.Prefix = canonicalPrefix(v.Ipv6.GetPrefix())
	case *spb.AFTEntry_NextHop:
		if nh := v.NextHop.GetNextHop(); nh != nil {
			if ip := nh.GetIpAddress(); ip != nil {
				ip.Value = canonicalIP(ip.GetValue())
			}
			if ipip := nh.GetIpInIp(); ipip != nil {
				if s := ipip.GetSrcIp(); s != nil {
					s.Value = canonicalIP(s.GetValue())
				}
				if d := ipip.GetDstIp(); d != nil {
					d.Value = canonicalIP(d.GetValue())
				}
			}
		}
	}
	clearEmptyWrappers(c.ProtoReflect())
	return c
}

// setFromEntries builds the expected entry set from fluent builders.
func setFromEntries(t *testing.T, entries []fluent.GRIBIEntry) entrySet {
	t.Helper()
	out := entrySet{}
	for _, e := range entries {
		pb, err := e.EntryProto()
		if err != nil {
			t.Fatalf("cannot build AFTEntry: %v", err)
		}
		k, err := keyOf(pb)
		if err != nil {
			t.Fatal(err)
		}
		out[k] = pb
	}
	return out
}

// opKey identifies an AFTOperation in client results.
type opKey struct {
	kind string
	key  string
}

// opKeyOfEntry converts a fluent gRIBI entry into an opKey
// using its underlying AFT entry representation.
// It fails the test if the entry cannot be converted.
func opKeyOfEntry(t *testing.T, e fluent.GRIBIEntry) opKey {
	t.Helper()
	pb, err := e.EntryProto()
	if err != nil {
		t.Fatalf("cannot build AFTEntry: %v", err)
	}
	k, err := keyOf(pb)
	if err != nil {
		t.Fatal(err)
	}
	return opKey{k.kind, k.key}
}

// opKeyOfResult extracts the operation kind and key from a gRIBI
// operation result. It returns false if the result is nil or does
// not contain a recognized entry identifier.
func opKeyOfResult(d *client.OpDetailsResults) (opKey, bool) {
	switch {
	case d == nil:
		return opKey{}, false
	case d.NextHopIndex != 0:
		return opKey{kindNH, fmt.Sprint(d.NextHopIndex)}, true
	case d.NextHopGroupID != 0:
		return opKey{kindNHG, fmt.Sprint(d.NextHopGroupID)}, true
	case d.IPv4Prefix != "":
		return opKey{kindIPv4, canonicalPrefix(d.IPv4Prefix)}, true
	case d.IPv6Prefix != "":
		return opKey{kindIPv6, canonicalPrefix(d.IPv6Prefix)}, true
	}
	return opKey{}, false
}

// sendEntries sends entries via c in order, batched, and returns the index of
// the first result produced by these operations.
func sendEntries(t *testing.T, c *fluent.GRIBIClient, entries []fluent.GRIBIEntry) int {
	t.Helper()
	start := len(c.Results(t))
	for i := 0; i < len(entries); i += modifyBatchSize {
		end := min(i+modifyBatchSize, len(entries))
		// In fluent client API, AddEntry is variadic and serves the same
		// purpose as an AddEntries helper.
		c.Modify().AddEntry(t, entries[i:end]...)
	}
	return start
}

// awaitAcks waits until every operation in want has reached its wanted
// terminal status among the results starting at index start. Wanted status
// FIB_PROGRAMMED or RIB_PROGRAMMED fails on any FAILED / FIB_FAILED result;
// wanted status FAILED fails on any RIB_PROGRAMMED / FIB_PROGRAMMED result.
func awaitAcks(t *testing.T, c *fluent.GRIBIClient, start int, want map[opKey]spb.AFTResult_Status, timeout time.Duration) {
	t.Helper()
	// All batches have already been queued by sendEntries. Await once for the
	// complete Modify stream, then inspect the accumulated results in one pass.
	if err := awaitTimeout(context.Background(), c, t, timeout); err != nil {
		t.Fatalf("gRIBI client did not complete all Modify operations within %v: %v", timeout, err)
	}
	st := c.Status(t)
	if len(st.SendErrs) > 0 || len(st.ReadErrs) > 0 {
		t.Fatalf("gRIBI client errors while awaiting acks: send=%v read=%v", st.SendErrs, st.ReadErrs)
	}
	results := c.Results(t)
	if start > len(results) {
		t.Fatalf("result start index %d exceeds total result count %d", start, len(results))
	}
	seen := map[opKey]map[spb.AFTResult_Status]bool{}
	for _, r := range results[start:] {
		k, ok := opKeyOfResult(r.Details)
		if !ok {
			continue
		}
		if _, ok := want[k]; !ok {
			continue
		}
		if seen[k] == nil {
			seen[k] = map[spb.AFTResult_Status]bool{}
		}
		seen[k][r.ProgrammingResult] = true
	}
	var problems []string
	for k, expected := range want {
		statuses := seen[k]
		switch expected {
		case spb.AFTResult_FAILED:
			if statuses[spb.AFTResult_RIB_PROGRAMMED] || statuses[spb.AFTResult_FIB_PROGRAMMED] {
				problems = append(problems, fmt.Sprintf("operation %v was programmed, want FAILED (results: %v)", k, statuses))
				continue
			}
			if !statuses[spb.AFTResult_FAILED] {
				problems = append(problems, fmt.Sprintf("operation %v did not return FAILED (results: %v)", k, statuses))
			}
		default:
			if statuses[spb.AFTResult_FAILED] || statuses[spb.AFTResult_FIB_FAILED] {
				problems = append(problems, fmt.Sprintf("operation %v failed, want %s (results: %v)", k, expected, statuses))
				continue
			}
			if !statuses[expected] {
				problems = append(problems, fmt.Sprintf("operation %v did not reach %s (results: %v)", k, expected, statuses))
			}
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		t.Fatalf("%d operations did not reach their expected acknowledgement; first problems:\n%s",
			len(problems), strings.Join(problems[:min(len(problems), maxReportedErrors)], "\n"))
	}
}

// programAndAwait sends entries via c and waits for their wanted acks. Every
// entry not present in override is expected to return wantDefault.
func programAndAwait(t *testing.T, c *fluent.GRIBIClient, entries []fluent.GRIBIEntry, wantDefault spb.AFTResult_Status, override map[opKey]spb.AFTResult_Status, timeout time.Duration) {
	t.Helper()
	want := map[opKey]spb.AFTResult_Status{}
	for _, e := range entries {
		k := opKeyOfEntry(t, e)
		if w, ok := override[k]; ok {
			want[k] = w
		} else {
			want[k] = wantDefault
		}
	}
	start := sendEntries(t, c, entries)
	awaitAcks(t, c, start, want, timeout)
}

// getEntries issues a gRIBI Get via c for ni (all network instances when
// ni is empty) and aft, checks latency, and returns the response.
func getEntries(t *testing.T, c *fluent.GRIBIClient, ni string, aft fluent.AFT) *spb.GetResponse {
	t.Helper()
	get := c.Get().WithAFT(aft)
	if ni == "" {
		get = get.AllNetworkInstances()
	} else {
		get = get.WithNetworkInstance(ni)
	}
	start := time.Now()
	resp, err := get.Send()
	latency := time.Since(start)
	if err != nil {
		t.Fatalf("Get(ni=%q, aft=%v) failed: %v", ni, aft, err)
	}
	t.Logf("Get(ni=%q, aft=%v) returned %d entries in %v", ni, aft, len(resp.GetEntry()), latency)
	if latency > getLatencyBudget {
		t.Errorf("Get(ni=%q, aft=%v) latency %v exceeds %v", ni, aft, latency, getLatencyBudget)
	}
	return resp
}

// rawGet issues a gRIBI Get directly on the stub and reads the stream until
// the server closes it. It is used for requests that the fluent client
// rejects locally (invalid requests) or cannot express (MPLS/MAC/PF AFTs).
func rawGet(ctx context.Context, stub spb.GRIBIClient, req *spb.GetRequest) (*spb.GetResponse, error) {
	stream, err := stub.Get(ctx, req)
	if err != nil {
		return nil, err
	}
	resp := &spb.GetResponse{}
	for {
		got, err := stream.Recv()
		if err == io.EOF {
			return resp, nil
		}
		if err != nil {
			return nil, err
		}
		resp.Entry = append(resp.Entry, got.GetEntry()...)
	}
}

// entryCmpOpts compares AFT entries, ignoring the order of NHG members.
var entryCmpOpts = []cmp.Option{
	protocmp.Transform(),
	protocmp.SortRepeated(func(a, b *aftpb.Afts_NextHopGroup_NextHopKey) bool { return a.GetIndex() < b.GetIndex() }),
}

// checkGetResult applies the README "Get result check": the returned set
// equals want exactly (no missing, extra or duplicate entries), each entry is
// field-for-field equal to the programmed entry, and each entry reports
// rib_status and fib_status PROGRAMMED (fib_status is not checked for keys in
// fibExempt).
func checkGetResult(t *testing.T, desc string, resp *spb.GetResponse, want entrySet, fibExempt map[entryKey]bool) {
	t.Helper()
	var errs []string
	got := map[entryKey]bool{}
	for _, e := range resp.GetEntry() {
		k, err := keyOf(e)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if got[k] {
			errs = append(errs, fmt.Sprintf("duplicate entry %v", k))
			continue
		}
		got[k] = true
		w, ok := want[k]
		if !ok {
			errs = append(errs, fmt.Sprintf("unexpected entry %v", k))
			continue
		}
		if diff := cmp.Diff(normalizeEntry(w), normalizeEntry(e), entryCmpOpts...); diff != "" {
			errs = append(errs, fmt.Sprintf("entry %v differs from programmed (-want +got):\n%s", k, diff))
		}
		if e.GetRibStatus() != spb.AFTEntry_PROGRAMMED {
			errs = append(errs, fmt.Sprintf("entry %v rib_status = %v, want PROGRAMMED", k, e.GetRibStatus()))
		}
		if !fibExempt[k] && e.GetFibStatus() != spb.AFTEntry_PROGRAMMED {
			errs = append(errs, fmt.Sprintf("entry %v fib_status = %v, want PROGRAMMED", k, e.GetFibStatus()))
		}
	}
	var missing []string
	for k := range want {
		if !got[k] {
			missing = append(missing, k.String())
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		errs = append(errs, fmt.Sprintf("%d entries missing, e.g. %v", len(missing), missing[:min(len(missing), maxReportedErrors)]))
	}
	if len(errs) > 0 {
		t.Fatalf("%s: Get result check failed (%d entries returned, %d expected); %d problems, first ones:\n%s",
			desc, len(resp.GetEntry()), len(want), len(errs), strings.Join(errs[:min(len(errs), maxReportedErrors)], "\n"))
	}
}

// getAndCheck issues a Get and applies the Get result check.
func getAndCheck(t *testing.T, desc string, c *fluent.GRIBIClient, ni string, aft fluent.AFT, want entrySet, fibExempt map[entryKey]bool) *spb.GetResponse {
	t.Helper()
	resp := getEntries(t, c, ni, aft)
	checkGetResult(t, desc, resp, want, fibExempt)
	return resp
}

// aftQueryOpts returns GNMI options configured to use ON_CHANGE
// subscription mode for AFT queries on the specified DUT.
func aftQueryOpts(dut *ondatra.DUTDevice) *gnmi.Opts {
	return dut.GNMIOpts().WithYGNMIOpts(ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_ON_CHANGE))
}

// waitForAFTPrefixes waits, using an ON_CHANGE gNMI subscription, until every
// prefix in v4 and v6 is present in the AFT of network instance ni.
func waitForAFTPrefixes(t *testing.T, dut *ondatra.DUTDevice, ni string, v4, v6 []string, timeout time.Duration) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(ni).Afts()
	if len(v4) > 0 {
		remaining := remainingSet(v4)
		_, ok := gnmi.WatchAll(t, aftQueryOpts(dut), afts.Ipv4EntryAny().State(), timeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			if v.IsPresent() {
				delete(remaining, prefixFromPath(v.Path, "ipv4-entry"))
			}
			return len(remaining) == 0
		}).Await(t)
		if !ok {
			t.Fatalf("%d IPv4 prefixes not present in %s AFT within %v, e.g. %v", len(remaining), ni, timeout, sortedErrors(remaining))
		}
	}
	if len(v6) > 0 {
		remaining := remainingSet(v6)
		_, ok := gnmi.WatchAll(t, aftQueryOpts(dut), afts.Ipv6EntryAny().State(), timeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			if v.IsPresent() {
				delete(remaining, prefixFromPath(v.Path, "ipv6-entry"))
			}
			return len(remaining) == 0
		}).Await(t)
		if !ok {
			t.Fatalf("%d IPv6 prefixes not present in %s AFT within %v, e.g. %v", len(remaining), ni, timeout, sortedErrors(remaining))
		}
	}
}

// remainingSet creates a set of canonicalized IP prefixes
// from the provided prefix list.
func remainingSet(prefixes []string) map[string]bool {
	out := map[string]bool{}
	for _, p := range prefixes {
		out[canonicalPrefix(p)] = true
	}
	return out
}

// sortedErrors returns up to maxReportedErrors keys from the input map
// in sorted order.
func sortedErrors(s map[string]bool) []string {
	var out []string
	for p := range s {
		out = append(out, p)
	}
	sort.Strings(out)
	return out[:min(len(out), maxReportedErrors)]
}

// prefixFromPath returns the canonical "prefix" key of the list element
// named elem in path p, or "" if absent.
func prefixFromPath(p *gpb.Path, elem string) string {
	for _, e := range p.GetElem() {
		if e.GetName() == elem {
			return canonicalPrefix(e.GetKey()["prefix"])
		}
	}
	return ""
}

// prefixesOf returns the prefixes belonging to the specified entry kind
// from the given entrySet.
func prefixesOf(s entrySet, kind string) []string {
	var out []string
	for k := range s {
		if k.kind == kind {
			out = append(out, k.key)
		}
	}
	return out
}

// aftNHGMatches reports whether AFT next-hop-group aftID in afts matches the
// gRIBI NextHopGroup want (README "AFT consistency check").
func aftNHGMatches(afts *oc.NetworkInstance_Afts, aftID uint64, want *aftpb.Afts_NextHopGroupKey) bool {
	// The prefix's next-hop-group leaf is the AFT's internal ID. It is not
	// necessarily the gRIBI programmed ID (some implementations allocate a
	// large opaque internal ID, e.g. 1297036744222310500, for gRIBI NHG 100).
	// Locate the AFT group by its internal ID, then validate programmed-id.
	var g *oc.NetworkInstance_Afts_NextHopGroup
	for _, candidate := range afts.NextHopGroup {
		if candidate.GetId() == aftID {
			g = candidate
			break
		}
	}
	if g == nil || g.GetProgrammedId() != want.GetId() {
		return false
	}
	wantMembers := want.GetNextHopGroup().GetNextHop()
	if len(g.NextHop) != len(wantMembers) {
		return false
	}
	got := map[uint64]uint64{}
	for aftNHIndex, m := range g.NextHop {
		// AFT NHG member index references the AFT NH internal ID. Resolve it
		// to programmed-index before comparing with the gRIBI NH index.
		var nh *oc.NetworkInstance_Afts_NextHop
		for _, candidate := range afts.NextHop {
			if candidate.GetIndex() == aftNHIndex {
				nh = candidate
				break
			}
		}
		if nh == nil {
			return false
		}
		got[nh.GetProgrammedIndex()] = m.GetWeight()
	}
	for _, m := range wantMembers {
		if w, ok := got[m.GetIndex()]; !ok || w != m.GetNextHop().GetWeight().GetValue() {
			return false
		}
	}
	return true
}

// aftNHMismatch returns a description of the first attribute of the gRIBI
// NextHop want that differs in AFT next-hop got, or "" if they match.
func aftNHMismatch(dut *ondatra.DUTDevice, got *oc.NetworkInstance_Afts_NextHop, want *aftpb.Afts_NextHop) string {
	if v := want.GetIpAddress(); v != nil && canonicalIP(got.GetIpAddress()) != canonicalIP(v.GetValue()) {
		return fmt.Sprintf("ip-address = %q, want %q", got.GetIpAddress(), v.GetValue())
	}
	if h := want.GetEncapsulateHeader(); h != 0 && !deviations.AFTNextHopEncapsulateHeaderUnsupported(dut) {
		if g, w := got.GetEncapsulateHeader().String(), encapName(h.String()); g != w {
			return fmt.Sprintf("encapsulate-header = %s, want %s", g, w)
		}
	}
	if ipip := want.GetIpInIp(); ipip != nil {
		if g, w := canonicalIP(got.GetIpInIp().GetSrcIp()), canonicalIP(ipip.GetSrcIp().GetValue()); g != w {
			return fmt.Sprintf("ip-in-ip/src-ip = %q, want %q", g, w)
		}
		if g, w := canonicalIP(got.GetIpInIp().GetDstIp()), canonicalIP(ipip.GetDstIp().GetValue()); g != w {
			return fmt.Sprintf("ip-in-ip/dst-ip = %q, want %q", g, w)
		}
	}
	if h := want.GetDecapsulateHeader(); h != 0 {
		if g, w := got.GetDecapsulateHeader().String(), encapName(h.String()); g != w {
			return fmt.Sprintf("decapsulate-header = %s, want %s", g, w)
		}
	}
	if v := want.GetNetworkInstance(); v != nil && got.GetNetworkInstance() != v.GetValue() {
		return fmt.Sprintf("network-instance = %q, want %q", got.GetNetworkInstance(), v.GetValue())
	}
	return ""
}

// encapName converts a gRIBI encapsulation header enum name to the OC name.
func encapName(gribiName string) string {
	return strings.TrimPrefix(gribiName, "OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_")
}

// checkAFTConsistency applies the README "AFT consistency check" to network
// instance ni. getEntries is the Get result for ni; ref holds every gRIBI
// entry (in any network instance) that ni's entries may reference.
func checkAFTConsistency(t *testing.T, dut *ondatra.DUTDevice, ni string, getEntries []*spb.AFTEntry, ref entrySet, v4PfxList, v6PfxList []string) {
	t.Helper()
	cache := map[string]*oc.NetworkInstance_Afts{}
	aftOf := func(n string) *oc.NetworkInstance_Afts {
		if a, ok := cache[n]; ok {
			return a
		}
		a := gnmi.Get(t, dut, gnmi.OC().NetworkInstance(n).Afts().State())
		cache[n] = a
		return a
	}
	afts := aftOf(ni)
	backupUnsupported := deviations.AFTNextHopGroupBackupNHGUnsupported(dut)
	var errs []string

	// Prefix sets with origin-protocol GRIBI equal the Get IPv4/IPv6 prefixes.
	aftV4 := map[string]*oc.NetworkInstance_Afts_Ipv4Entry{}
	for p, e := range afts.Ipv4Entry {
		if e.GetOriginProtocol() == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_GRIBI {
			aftV4[canonicalPrefix(p)] = e
		}
	}
	aftV6 := map[string]*oc.NetworkInstance_Afts_Ipv6Entry{}
	for p, e := range afts.Ipv6Entry {
		if e.GetOriginProtocol() == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_GRIBI {
			aftV6[canonicalPrefix(p)] = e
		}
	}
	type prefixRef struct {
		key      entryKey
		nhg      uint64
		nhgNI    string
		aftNHG   uint64
		aftNHGNI string
	}
	var prefixes []prefixRef
	wantV4, wantV6 := map[string]bool{}, map[string]bool{}
	referencedByPrefix := map[entryKey]bool{}
	for _, e := range getEntries {
		k, err := keyOf(e)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		var (
			nhg      uint64
			nhgNI    string
			aftNHG   uint64
			aftNHGNI string
			inAFT    bool
		)
		switch v := e.GetEntry().(type) {
		case *spb.AFTEntry_Ipv4:
			wantV4[k.key] = true
			nhg, nhgNI = v.Ipv4.GetIpv4Entry().GetNextHopGroup().GetValue(), v.Ipv4.GetIpv4Entry().GetNextHopGroupNetworkInstance().GetValue()
			if a, ok := aftV4[k.key]; ok {
				aftNHG, aftNHGNI, inAFT = a.GetNextHopGroup(), a.GetNextHopGroupNetworkInstance(), true
			}
		case *spb.AFTEntry_Ipv6:
			wantV6[k.key] = true
			nhg, nhgNI = v.Ipv6.GetIpv6Entry().GetNextHopGroup().GetValue(), v.Ipv6.GetIpv6Entry().GetNextHopGroupNetworkInstance().GetValue()
			if a, ok := aftV6[k.key]; ok {
				aftNHG, aftNHGNI, inAFT = a.GetNextHopGroup(), a.GetNextHopGroupNetworkInstance(), true
			}
		default:
			continue
		}
		// An unset next_hop_group_network_instance refers to the local network instance.
		if nhgNI == "" {
			nhgNI = ni
		}
		if inAFT {
			prefixes = append(prefixes, prefixRef{k, nhg, nhgNI, aftNHG, aftNHGNI})
		}
		referencedByPrefix[entryKey{nhgNI, kindNHG, fmt.Sprint(nhg)}] = true
	}
	for p := range wantV4 {
		if _, ok := aftV4[p]; !ok {
			errs = append(errs, fmt.Sprintf("IPv4 prefix %s returned by Get is missing from AFT (origin-protocol GRIBI)", p))
		}
	}
	for p := range aftV4 {
		if !wantV4[p] {
			errs = append(errs, fmt.Sprintf("AFT has GRIBI IPv4 prefix %s not returned by Get", p))
		}
	}
	for p := range wantV6 {
		if _, ok := aftV6[p]; !ok {
			errs = append(errs, fmt.Sprintf("IPv6 prefix %s returned by Get is missing from AFT (origin-protocol GRIBI)", p))
		}
	}
	for p := range aftV6 {
		if !wantV6[p] {
			errs = append(errs, fmt.Sprintf("AFT has GRIBI IPv6 prefix %s not returned by Get", p))
		}
	}
	verifyAFTNHGCoverage(t, dut, ni, v4PfxList, v6PfxList)
	// Backup-only or unreferenced NHGs (and NHs used only by them) are not
	// required to appear in the AFT when backup NHGs are not reported in AFT
	// telemetry, or when they were never installed as a backup.
	referencedAsBackup := map[entryKey]bool{}
	for k, e := range ref {
		if k.kind == kindNHG {
			if b := e.GetNextHopGroup().GetNextHopGroup().GetBackupNextHopGroup(); b != nil {
				referencedAsBackup[entryKey{k.ni, kindNHG, fmt.Sprint(b.GetValue())}] = true
			}
		}
	}
	nhUsers := map[entryKey][]entryKey{}
	for k, e := range ref {
		if k.kind != kindNHG {
			continue
		}
		for _, m := range e.GetNextHopGroup().GetNextHopGroup().GetNextHop() {
			nk := entryKey{k.ni, kindNH, fmt.Sprint(m.GetIndex())}
			nhUsers[nk] = append(nhUsers[nk], k)
		}
	}
	for _, e := range getEntries {
		k, err := keyOf(e)
		if err != nil {
			continue
		}
		switch v := e.GetEntry().(type) {
		case *spb.AFTEntry_NextHopGroup:
			var matches []*oc.NetworkInstance_Afts_NextHopGroup
			for id, g := range afts.NextHopGroup {
				if aftNHGMatches(afts, id, v.NextHopGroup) {
					matches = append(matches, g)
				}
			}
			b := v.NextHopGroup.GetNextHopGroup().GetBackupNextHopGroup()
			if b == nil || b.GetValue() == 0 || backupUnsupported {
				continue
			}
			backup, ok := ref[entryKey{ni, kindNHG, fmt.Sprint(b.GetValue())}]
			if !ok {
				errs = append(errs, fmt.Sprintf("%v: backup NHG %d not found in gRIBI entries", k, b.GetValue()))
				continue
			}
			for _, g := range matches {
				if !aftNHGMatches(afts, g.GetBackupNextHopGroup(), backup.GetNextHopGroup()) {
					errs = append(errs, fmt.Sprintf("%v: AFT next-hop-group %d backup-next-hop-group %d does not match gRIBI NHG %d", k, g.GetId(), g.GetBackupNextHopGroup(), b.GetValue()))
				}
			}
		case *spb.AFTEntry_NextHop:
			for _, nh := range afts.NextHop {
				if nh.GetProgrammedIndex() != v.NextHop.GetIndex() {
					continue
				}
				if m := aftNHMismatch(dut, nh, v.NextHop.GetNextHop()); m != "" {
					errs = append(errs, fmt.Sprintf("%v: AFT next-hop %d %s", k, nh.GetIndex(), m))
				}
			}
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		t.Fatalf("AFT consistency check for %s failed; %d problems, first ones:\n%s", ni, len(errs), strings.Join(errs[:min(len(errs), maxReportedErrors)], "\n"))
	}
}

// verifyAFTNHGCoverage verifies that all IPv4 and IPv6 AFT entries
// reference valid next-hop-group IDs in the specified network instance.
func verifyAFTNHGCoverage(t *testing.T, dut *ondatra.DUTDevice, ni string, v4PfxList, v6PfxList []string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(ni).Afts()
	var nhgIDs []uint64
	// Verify all baseline IPv4 prefixes.
	for _, prefix := range v4PfxList {
		nhgID := gnmi.Get(t, dut, afts.Ipv4Entry(prefix).State()).GetNextHopGroup()
		if nhgID == 0 {
			t.Errorf("AFT next-hop-group for IPv4 prefix %s in network instance %s: got 0, want non-zero", prefix, ni)
			continue
		}
		nhgIDs = append(nhgIDs, nhgID)
	}
	// Verify all baseline IPv6 prefixes.
	for _, prefix := range v6PfxList {
		nhgID := gnmi.Get(t, dut, afts.Ipv6Entry(prefix).State()).GetNextHopGroup()
		if nhgID == 0 {
			t.Errorf("AFT next-hop-group for IPv6 prefix %s in network instance %s: got 0, want non-zero", prefix, ni)
			continue
		}
		nhgIDs = append(nhgIDs, nhgID)
	}
	// Verify that every referenced next-hop group exists and has members.
	for _, id := range nhgIDs {
		val, ok := gnmi.Watch(t, dut, afts.NextHopGroup(id).State(), time.Minute,
			func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHopGroup]) bool {
				nhg, present := v.Val()
				return present && len(nhg.NextHop) > 0
			},
		).Await(t)
		if !ok {
			t.Errorf("AFT next-hop-group %d in network instance %s not present or has no members", id, ni)
			continue
		}
		if nhg, present := val.Val(); !present || len(nhg.NextHop) == 0 {
			t.Errorf("AFT next-hop-group %d in network instance %s has no members", id, ni)
		}
	}
}

// checkSessionsAlive verifies that neither gRIBI client observed its Modify
// stream being closed or erroring.
func checkSessionsAlive(t *testing.T, args *testArgs) {
	t.Helper()
	for name, c := range map[string]*fluent.GRIBIClient{"gRIBI-A": args.clientA, "gRIBI-B": args.clientB} {
		st := c.Status(t)
		if len(st.SendErrs) > 0 || len(st.ReadErrs) > 0 {
			t.Fatalf("%s Modify session is not healthy: send errors %v, read errors %v", name, st.SendErrs, st.ReadErrs)
		}
	}
}

// validateNotPrimaryFlushError verifies that a Flush operation from a
// non-primary gRIBI client returns a FailedPrecondition status with
// exactly one NOT_PRIMARY FlushResponseError detail.
func validateNotPrimaryFlushError(t *testing.T, flushErr error) {
	t.Helper()
	s, ok := status.FromError(flushErr)
	if !ok {
		t.Fatalf("received invalid error from server, got: %v", flushErr)
	}
	if got, want := s.Code(), codes.FailedPrecondition; got != want {
		t.Fatalf("Flush error code = %s (%v), want %s", got, flushErr, want)
	}
	if len(s.Details()) != 1 {
		t.Fatalf("Flush error has %d details, want 1: %v", len(s.Details()), flushErr)
	}
	gotD, ok := s.Details()[0].(*spb.FlushResponseError)
	if !ok {
		t.Fatalf("Flush error detail type = %T, want *FlushResponseError", s.Details()[0])
	}
	wantD := &spb.FlushResponseError{Status: spb.FlushResponseError_NOT_PRIMARY}
	if !proto.Equal(gotD, wantD) {
		t.Fatalf("Flush error detail = %v, want %v", gotD, wantD)
	}
}

// flushNI flushes all gRIBI entries owned by the specified client
// in the given network instance and verifies that the flush succeeds.
func flushNI(t *testing.T, args *testArgs, ni string) {
	t.Helper()
	resp, err := gribi.Flush(args.clientA, args.leaderEID, ni)
	if err != nil {
		t.Fatalf("Flush(%s) failed: %v", ni, err)
	}
	if got, want := resp.GetResult(), spb.FlushResponse_OK; got != want {
		t.Fatalf("Flush(%s) result = %s, want %s", ni, got, want)
	}
}

// testBaseline implements TE-5.1.1.
func testBaseline(t *testing.T, args *testArgs) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(args.dut)
	baseline := []fluent.GRIBIEntry{
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(nhIndex).WithIPAddress(atePort2.IPv4),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(nhgIndex).AddNextHop(nhIndex, 1),
	}
	for _, p := range ateDstNetCIDR {
		baseline = append(baseline, fluent.IPv4Entry().WithNetworkInstance(dni).WithPrefix(p).WithNextHopGroup(nhgIndex))
	}
	want := setFromEntries(t, baseline)
	t.Logf("Programming %v via gRIBI-A", ateDstNetCIDR)
	programAndAwait(t, args.clientA, baseline, spb.AFTResult_FIB_PROGRAMMED, nil, baselineTimeout)
	waitForAFTPrefixes(t, args.dut, dni, ateDstNetCIDR, nil, baselineTimeout)
	t.Log("Programming the same entries via non-leader gRIBI-B; every operation must be FAILED")
	programAndAwait(t, args.clientB, baseline, spb.AFTResult_FAILED, nil, baselineTimeout)
	t.Log("Flush from non-leader gRIBI-B must fail with NOT_PRIMARY")
	_, flushErr := gribi.Flush(args.clientB, gribi.Uint128{Low: clientBElectionLow}, dni)
	if flushErr == nil {
		t.Fatal("Flush from non-leader gRIBI-B unexpectedly succeeded")
	}
	validateNotPrimaryFlushError(t, flushErr)
	for _, c := range []struct {
		name   string
		client *fluent.GRIBIClient
	}{{"gRIBI-A", args.clientA}, {"gRIBI-B", args.clientB}} {
		getAndCheck(t, c.name+" Get(all, IPV4)", c.client, "", fluent.IPv4, want.ofKind(kindIPv4), nil)
		getAndCheck(t, c.name+" Get(all, ALL)", c.client, "", fluent.AllAFTs, want, nil)
	}
	t.Logf("Configuring static route %s and verifying it is not returned by Get", staticCIDR)
	batch := &gnmi.SetBatch{}
	cfgplugins.ConfigureStaticRoute(t, args.dut, batch, cfgplugins.ConfigureStaticRouteParams{
		NetworkInstance: dni,
		Prefix:          staticCIDR,
		Index:           "0",
		NextHop:         atePort2.IPv4,
	})
	batch.Set(t, args.dut)
	staticPath := gnmi.OC().NetworkInstance(dni).Afts().Ipv4Entry(staticCIDR)
	if _, ok := gnmi.Watch(t, aftQueryOpts(args.dut), staticPath.State(), baselineTimeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		return v.IsPresent()
	}).Await(t); !ok {
		t.Fatalf("static route %s not present in %s AFT within %v", staticCIDR, dni, baselineTimeout)
	}
	getAndCheck(t, "gRIBI-A Get(all, IPV4) with static route", args.clientA, "", fluent.IPv4, want.ofKind(kindIPv4), nil)
	waitForAFTPrefixes(t, args.dut, dni, ateDstNetCIDR, nil, baselineTimeout)
	getAndCheck(t, "gRIBI-A Get(all, ALL) with static route", args.clientA, "", fluent.AllAFTs, want, nil)
	t.Logf("Programming %s via unresolvable next-hop %s", unresolvedPrefix, unresolvedNextHop)
	unresolved := []fluent.GRIBIEntry{
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(unresolvedNHIndex).WithIPAddress(unresolvedNextHop),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(unresolvedNHGIndex).AddNextHop(unresolvedNHIndex, 1),
		fluent.IPv4Entry().WithNetworkInstance(dni).WithPrefix(unresolvedPrefix).WithNextHopGroup(unresolvedNHGIndex),
	}
	programAndAwait(t, args.clientA, unresolved, spb.AFTResult_FIB_PROGRAMMED, nil, baselineTimeout)
	want = mergeSets(want, setFromEntries(t, unresolved))
	getAndCheck(t, "gRIBI-A Get(all, IPV4) with unresolvable NH", args.clientA, "", fluent.IPv4, want.ofKind(kindIPv4), nil)
	getAndCheck(t, "gRIBI-A Get(all, ALL) with unresolvable NH", args.clientA, "", fluent.AllAFTs, want, nil)
}

// buildScaleEntries returns the TE-5.1.2 entries in programming order, the
// ack overrides and the fib_status exemptions.
func buildScaleEntries(t *testing.T, dut *ondatra.DUTDevice) ([]fluent.GRIBIEntry, map[opKey]spb.AFTResult_Status, map[entryKey]bool, []string, []string) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(dut)
	p1 := dut.Port(t, "port1").Name()
	p2 := dut.Port(t, "port2").Name()
	nh31 := fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(31)
	if deviations.DecapNHWithNextHopNIUnsupported(dut) {
		nh31 = nh31.WithIPAddress(atePort1.IPv4).WithSubinterfaceRef(p1, 0)
	} else {
		nh31 = nh31.WithDecapsulateHeader(fluent.IPinIP)
		if !deviations.DecapNHWithNextHopNIUnsupported(dut) {
			nh31 = nh31.WithNextHopNetworkInstance(dni)
		}
	}
	nh32 := fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(32)
	if deviations.GribiEncapHeaderUnsupported(dut) {
		nh32 = nh32.WithIPAddress(atePort2.IPv4).WithSubinterfaceRef(p2, 0)
	} else {
		nh32 = nh32.WithEncapsulateHeader(fluent.IPinIP).
			WithIPinIP(dutPort2.IPv4, atePort2.IPv4).
			WithNextHopNetworkInstance(dni)
	}
	backupOmitted := deviations.AFTNextHopGroupBackupNHGUnsupported(dut)
	nhg300 := fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(300).AddNextHop(30, 1).AddNextHop(10, 3)
	if !backupOmitted {
		nhg300 = nhg300.WithBackupNHG(301)
	}
	entries := []fluent.GRIBIEntry{
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(10).WithIPAddress(atePort2.IPv4),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(20).WithIPAddress(atePort2.IPv6),
		fluent.NextHopEntry().WithNetworkInstance(dni).WithIndex(30).WithIPAddress(atePort1.IPv4),
		nh31,
		nh32,
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(301).AddNextHop(31, 1),
		nhg300,
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(100).AddNextHop(10, 1),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(200).AddNextHop(20, 1),
		fluent.NextHopGroupEntry().WithNetworkInstance(dni).WithID(302).AddNextHop(32, 1),
	}
	var (
		v4PfxList []string
		v6PfxList []string
	)
	for i := 1; i <= scaleCount; i++ {
		v4Pfx := netip.AddrFrom4([4]byte{100, 64, byte(i / 256), byte(i % 256)}).String() + "/32"
		v4PfxList = append(v4PfxList, v4Pfx)
		entries = append(entries, fluent.IPv4Entry().WithNetworkInstance(dni).WithPrefix(v4Pfx).WithNextHopGroup(100))
	}
	for i := 1; i <= scaleCount; i++ {
		v6Pfx := fmt.Sprintf(scaleV6TunnelPfx, i)
		v6PfxList = append(v6PfxList, v6Pfx)
		entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(dni).WithPrefix(v6Pfx).WithNextHopGroup(200))
	}
	entries = append(entries,
		fluent.IPv4Entry().WithNetworkInstance(dni).WithPrefix(scaleV4TunnelPfx).WithNextHopGroup(300),
		fluent.IPv4Entry().WithNetworkInstance(dni).WithPrefix(scaleV4BackupPfx).WithNextHopGroup(302),
	)
	override := map[opKey]spb.AFTResult_Status{}
	fibExempt := map[entryKey]bool{}
	if backupOmitted && deviations.UnreferencedAftFibAckUnsupported(dut) {
		override[opKey{kindNH, "31"}] = spb.AFTResult_RIB_PROGRAMMED
		override[opKey{kindNHG, "301"}] = spb.AFTResult_RIB_PROGRAMMED
		fibExempt[entryKey{dni, kindNH, "31"}] = true
		fibExempt[entryKey{dni, kindNHG, "301"}] = true
	}
	return entries, override, fibExempt, v4PfxList, v6PfxList
}

// testScale implements TE-5.1.2.
func testScale(t *testing.T, args *testArgs) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(args.dut)
	flushNI(t, args, dni)
	if resp := getEntries(t, args.clientA, dni, fluent.AllAFTs); len(resp.GetEntry()) != 0 {
		t.Fatalf("Get(%s, ALL) after Flush returned %d entries, want 0", dni, len(resp.GetEntry()))
	}
	entries, override, fibExempt, v4PfxList, v6PfxList := buildScaleEntries(t, args.dut)
	t.Logf("Programming %d AFTOperations in %s via gRIBI-A", len(entries), dni)
	programAndAwait(t, args.clientA, entries, spb.AFTResult_FIB_PROGRAMMED, override, scaleTimeout)
	want := setFromEntries(t, entries)
	waitForAFTPrefixes(t, args.dut, dni, prefixesOf(want, kindIPv4), prefixesOf(want, kindIPv6), scaleTimeout)
	respA := getAndCheck(t, "gRIBI-A Get(DEFAULT, ALL)", args.clientA, dni, fluent.AllAFTs, want, fibExempt)
	getAndCheck(t, "gRIBI-B Get(DEFAULT, ALL)", args.clientB, dni, fluent.AllAFTs, want, fibExempt)
	checkAFTConsistency(t, args.dut, dni, respA.GetEntry(), want, v4PfxList, v6PfxList)
	args.defaultScale = want
	args.fibExempt = fibExempt
	args.defaultAllResp = respA
}

// testAFTFiltering implements TE-5.1.3.
func testAFTFiltering(t *testing.T, args *testArgs) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(args.dut)
	union := map[entryKey]*spb.AFTEntry{}
	for _, f := range []struct {
		aft  fluent.AFT
		name string
		kind string
	}{
		{fluent.IPv4, "IPV4", kindIPv4},
		{fluent.IPv6, "IPV6", kindIPv6},
		{fluent.NextHopGroup, "NEXTHOP_GROUP", kindNHG},
		{fluent.NextHop, "NEXTHOP", kindNH},
	} {
		resp := getAndCheck(t, "gRIBI-A Get(DEFAULT, "+f.name+")", args.clientA, dni, f.aft, args.defaultScale.ofKind(f.kind), args.fibExempt)
		for _, e := range resp.GetEntry() {
			k, err := keyOf(e)
			if err != nil {
				t.Fatal(err)
			}
			union[k] = e
		}
	}
	all := map[entryKey]*spb.AFTEntry{}
	for _, e := range args.defaultAllResp.GetEntry() {
		k, err := keyOf(e)
		if err != nil {
			t.Fatal(err)
		}
		all[k] = e
	}
	if len(union) != len(all) {
		t.Errorf("union of per-type Get responses has %d entries, Get(ALL) has %d", len(union), len(all))
	}
	for k, a := range all {
		u, ok := union[k]
		if !ok {
			t.Errorf("entry %v returned by Get(ALL) but by no per-type Get", k)
			continue
		}
		if diff := cmp.Diff(a, u, entryCmpOpts...); diff != "" {
			t.Errorf("entry %v differs between Get(ALL) and per-type Get (-all +per-type):\n%s", k, diff)
		}
	}
	for _, f := range []struct {
		aft         spb.AFTType
		unsupported bool
	}{
		{spb.AFTType_MPLS, deviations.GribiGetMPLSAFTUnsupported(args.dut)},
		{spb.AFTType_MAC, deviations.GribiGetMACAFTUnsupported(args.dut)},
		{spb.AFTType_POLICY_FORWARDING, deviations.PolicyForwardingToNextHopOcUnsupported(args.dut)},
	} {
		resp, err := rawGet(args.ctx, args.gribiStub, &spb.GetRequest{
			NetworkInstance: &spb.GetRequest_Name{Name: dni},
			Aft:             f.aft,
		})
		switch {
		case f.unsupported:
			if got := status.Code(err); got != codes.Unimplemented {
				t.Errorf("Get(DEFAULT, %s): got code %s (err %v), want %s", f.aft, got, err, codes.Unimplemented)
			}
		case err != nil:
			t.Errorf("Get(DEFAULT, %s) failed: %v, want status OK", f.aft, err)
		case len(resp.GetEntry()) != 0:
			t.Errorf("Get(DEFAULT, %s) returned %d entries, want 0", f.aft, len(resp.GetEntry()))
		}
	}
	checkSessionsAlive(t, args)
}

// ensureVRFs creates VRF-A and VRF-EMPTY (gNMI UPDATE, idempotent) and waits
// until both are reported in state, so that gRIBI accepts them.
func ensureVRFs(t *testing.T, args *testArgs) {
	t.Helper()
	d := gnmi.OC()
	for _, name := range []string{vrfA, vrfEmpty} {
		gnmi.Update(t, args.dut, d.NetworkInstance(name).Config(), &oc.NetworkInstance{
			Name: ygot.String(name),
			Type: oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF,
		})
	}
	args.vrfsCreated = true
	// The requirement is to create the network instances with gNMI Set.
	// Do not require /state/type to be populated: some NOS releases accept
	// the config but do not expose network-instance type in state. Verify the
	// configured objects instead; the subsequent gRIBI Modify/Get and AFT
	// checks prove that the VRF is operational for this test.
	deadline := time.Now().Add(baselineTimeout)
	for {
		present := map[string]bool{}
		for _, name := range []string{vrfA, vrfEmpty} {
			v := gnmi.Lookup(t, args.dut, d.NetworkInstance(name).Config())
			if ni, ok := v.Val(); ok && ni.GetType() == oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF {
				present[name] = true
			}
		}
		if present[vrfA] && present[vrfEmpty] {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("network instances %s and %s not configured as L3VRF within %v (configured L3VRFs: %v)", vrfA, vrfEmpty, baselineTimeout, present)
		}
		time.Sleep(time.Second)
	}
}

// testMultiVRF implements TE-5.1.4.
func testMultiVRF(t *testing.T, args *testArgs) {
	t.Helper()
	ensureVRFs(t, args)
	dni := deviations.DefaultNetworkInstance(args.dut)
	var (
		entries   []fluent.GRIBIEntry
		v6PfxList []string
	)
	for i := 1; i <= scaleCount; i++ {
		entries = append(entries, fluent.IPv6Entry().WithNetworkInstance(vrfA).WithPrefix(fmt.Sprintf(v6MultiVRFPfx, i)).WithNextHopGroup(200).WithNextHopGroupNetworkInstance(dni))
	}
	t.Logf("Programming %d IPv6 entries in %s via gRIBI-A", len(entries), vrfA)
	programAndAwait(t, args.clientA, entries, spb.AFTResult_FIB_PROGRAMMED, nil, scaleTimeout)

	vrfWant := setFromEntries(t, entries)
	waitForAFTPrefixes(t, args.dut, vrfA, nil, prefixesOf(vrfWant, kindIPv6), scaleTimeout)

	vrfResp := getAndCheck(t, "gRIBI-A Get(VRF-A, ALL)", args.clientA, vrfA, fluent.AllAFTs, vrfWant, nil)
	getAndCheck(t, "gRIBI-A Get(DEFAULT, ALL)", args.clientA, dni, fluent.AllAFTs, args.defaultScale, args.fibExempt)
	getAndCheck(t, "gRIBI-A Get(all, ALL)", args.clientA, "", fluent.AllAFTs, mergeSets(args.defaultScale, vrfWant), args.fibExempt)

	checkAFTConsistency(t, args.dut, vrfA, vrfResp.GetEntry(), mergeSets(args.defaultScale, vrfWant), nil, v6PfxList)
	args.vrfAEntries = vrfWant
}

// testNegative implements TE-5.1.5. checkAll controls whether the final
// all-network-instance Get result check (which requires TE-5.1.4) runs.
func testNegative(t *testing.T, args *testArgs, checkAll bool) {
	t.Helper()
	dni := deviations.DefaultNetworkInstance(args.dut)
	if resp := getEntries(t, args.clientA, vrfEmpty, fluent.AllAFTs); len(resp.GetEntry()) != 0 {
		t.Errorf("Get(%s, ALL) returned %d entries, want 0", vrfEmpty, len(resp.GetEntry()))
	}
	for _, tc := range []struct {
		desc string
		req  *spb.GetRequest
	}{
		{"unset network_instance", &spb.GetRequest{Aft: spb.AFTType_ALL}},
		{"empty network_instance name", &spb.GetRequest{NetworkInstance: &spb.GetRequest_Name{Name: ""}, Aft: spb.AFTType_ALL}},
		{"aft INVALID", &spb.GetRequest{NetworkInstance: &spb.GetRequest_Name{Name: dni}, Aft: spb.AFTType_INVALID}},
	} {
		_, err := rawGet(args.ctx, args.gribiStub, tc.req)
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Errorf("Get with %s: got code %s (err %v), want %s", tc.desc, got, err, codes.InvalidArgument)
		}
	}
	_, err := rawGet(args.ctx, args.gribiStub, &spb.GetRequest{
		NetworkInstance: &spb.GetRequest_Name{Name: vrfNonExistent},
		Aft:             spb.AFTType_ALL,
	})
	if got := status.Code(err); got != codes.InvalidArgument && got != codes.NotFound {
		t.Errorf("Get(%s, ALL): got code %s (err %v), want %s or %s", vrfNonExistent, got, err, codes.InvalidArgument, codes.NotFound)
	}
	checkSessionsAlive(t, args)
	if !checkAll {
		t.Skip("Skipping the 3,012-entry Get(all, ALL) check because TE-5.1.4 did not pass")
	}
	getAndCheck(t, "gRIBI-A Get(all, ALL) after negative requests", args.clientA, "", fluent.AllAFTs,
		mergeSets(args.defaultScale, args.vrfAEntries), args.fibExempt)
}

// testCleanup implements the README cleanup step.
func testCleanup(t *testing.T, args *testArgs) {
	t.Helper()
	// Flushing VRF-A first removes the entries referencing NHG 200 in DEFAULT.
	if args.vrfsCreated {
		flushNI(t, args, vrfA)
	} else {
		t.Logf("%s was not created; skipping its Flush", vrfA)
	}
	flushNI(t, args, deviations.DefaultNetworkInstance(args.dut))
	if resp := getEntries(t, args.clientA, "", fluent.AllAFTs); len(resp.GetEntry()) != 0 {
		t.Fatalf("Get(all, ALL) after cleanup Flush returned %d entries, want 0", len(resp.GetEntry()))
	}
}

func TestElectionID(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ctx := context.Background()
	gribic := dut.RawAPIs().GRIBI(t)
	// Platforms that need vendor pre-config to program gRIBI decapsulation
	// next-hops (NextHop 31 in TE-5.1.2) get it before any other config.
	if deviations.VendorPreConfigRequired(dut) && !deviations.DecapNHWithNextHopNIUnsupported(dut) {
		cfgplugins.ConfigureFallbackDecapVrfSelection(t, dut)
	}
	configureDUT(t, dut)
	ate := ondatra.ATE(t, "ate")
	ateConfig := configureATE(t, ate)
	ate.OTG().PushConfig(t, ateConfig)
	ate.OTG().StartProtocols(t)
	// gRIBI-A: PRESERVE persistence, SINGLE_PRIMARY, RIB_AND_FIB_ACK. Connected
	// first and made leader with an election ID above any known to the DUT.
	clientA := fluent.NewClient()
	clientA.Connection().WithStub(gribic).WithPersistence().WithInitialElectionID(clientAInitialElectionLow, 0).
		WithRedundancyMode(fluent.ElectedPrimaryClient).WithFIBACK()
	clientA.Start(ctx, t)
	t.Cleanup(func() { clientA.Stop(t) })
	clientA.StartSending(ctx, t)
	if err := awaitTimeout(ctx, clientA, t, time.Minute); err != nil {
		t.Fatalf("Await got error during session negotiation for gRIBI-A: %v", err)
	}
	leaderEID := gribi.BecomeLeader(t, clientA)
	// gRIBI-B: same parameters with a lower election ID; never primary.
	clientB := fluent.NewClient()
	clientB.Connection().WithStub(gribic).WithPersistence().WithInitialElectionID(clientBElectionLow, 0).
		WithRedundancyMode(fluent.ElectedPrimaryClient).WithFIBACK()
	clientB.Start(ctx, t)
	t.Cleanup(func() { clientB.Stop(t) })
	clientB.StartSending(ctx, t)
	if err := awaitTimeout(ctx, clientB, t, time.Minute); err != nil {
		t.Fatalf("Await got error during session negotiation for gRIBI-B: %v", err)
	}
	var gotEID *spb.Uint128
	for _, r := range clientB.Results(t) {
		if r.CurrentServerElectionID != nil {
			gotEID = r.CurrentServerElectionID
		}
	}
	if gotEID == nil {
		t.Fatal("gRIBI-B did not receive the current server election ID in ModifyResponse")
	}
	if gotEID.GetLow() != leaderEID.Low || gotEID.GetHigh() != leaderEID.High {
		t.Fatalf("gRIBI-B observed election ID %v, want gRIBI-A election ID %+v", gotEID, leaderEID)
	}
	// Registered after the client Stop cleanups so that it runs before them.
	t.Cleanup(func() {
		if _, err := clientA.Flush().WithElectionOverride().WithAllNetworkInstances().Send(); err != nil {
			t.Errorf("Cleanup Flush(override, all) failed: %v", err)
		}
		sp := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).
			Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, deviations.StaticProtocolName(dut))
		gnmi.Delete(t, dut, sp.Static(staticCIDR).Config())
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(vrfA).Config())
		gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(vrfEmpty).Config())
	})
	resp, err := clientA.Flush().WithElectionOverride().WithAllNetworkInstances().Send()
	if err != nil {
		t.Fatalf("Flush(override, all) of pre-existing entries failed: %v", err)
	}
	if got, want := resp.GetResult(), spb.FlushResponse_OK; got != want {
		t.Fatalf("Flush(override, all) result = %s, want %s", got, want)
	}
	args := &testArgs{
		ctx:       ctx,
		clientA:   clientA,
		clientB:   clientB,
		dut:       dut,
		gribiStub: gribic,
		leaderEID: leaderEID,
	}
	t.Run("TE-5.1.1", func(t *testing.T) { testBaseline(t, args) })
	scaleOK := t.Run("TE-5.1.2", func(t *testing.T) { testScale(t, args) })
	t.Run("TE-5.1.3", func(t *testing.T) {
		if !scaleOK {
			t.Skip("Skipping because TE-5.1.2 did not pass")
		}
		testAFTFiltering(t, args)
	})
	vrfOK := t.Run("TE-5.1.4", func(t *testing.T) {
		if !scaleOK {
			t.Skip("Skipping because TE-5.1.2 did not pass")
		}
		testMultiVRF(t, args)
	}) && scaleOK
	t.Run("TE-5.1.5", func(t *testing.T) { testNegative(t, args, vrfOK) })
	t.Run("Cleanup", func(t *testing.T) { testCleanup(t, args) })
}
