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

package cfgplugins

import (
	"net/netip"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/system"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
)

const (
	defaultAFTRouteTimeout    = 60 * time.Second
	nhgCheckSliceTimeout      = 10 * time.Second
	absenceStreamMaxSlice     = 10 * time.Second
	absenceLookupPollInterval = 2 * time.Second
)

func absenceStreamTimeout(total time.Duration) time.Duration {
	if total <= 0 {
		return 0
	}
	half := total / 2
	if half > absenceStreamMaxSlice {
		return absenceStreamMaxSlice
	}
	return half
}

func isIPv4EntryAbsent(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
	if val == nil {
		return true
	}
	entry, present := val.Val()
	return !present || entry == nil || (entry.Prefix == nil && entry.NextHopGroup == nil)
}

func isIPv6EntryAbsent(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
	if val == nil {
		return true
	}
	entry, present := val.Val()
	return !present || entry == nil || (entry.Prefix == nil && entry.NextHopGroup == nil)
}

// RouteInfo describes a prefix to verify in the DUT's Abstract Forwarding Table (AFT).
type RouteInfo struct {
	VRF         string
	IPType      string
	DefaultName string
}

// VerifyRoutesOptions configures hardware FIB (AFT) verification behavior.
type VerifyRoutesOptions struct {
	// Timeout overrides the default watch timeout (60s).
	Timeout time.Duration
	// Fatal controls whether a verification timeout calls t.Fatalf (true) instead of t.Errorf (false).
	// Defaults to false in VerifyRoutes for backward compatibility with existing callers;
	// new callers should pass Fatal: true to stop immediately before StartTraffic.
	Fatal bool
}

func resolveVerifyOptions(opts []VerifyRoutesOptions) (time.Duration, bool) {
	timeout := defaultAFTRouteTimeout
	fatal := false
	if len(opts) > 0 {
		if opts[0].Timeout > 0 {
			timeout = opts[0].Timeout
		}
		fatal = opts[0].Fatal
	}
	return timeout, fatal
}

func resolveVRFName(dut *ondatra.DUTDevice, vrf, defaultName string) string {
	if vrf == "" || vrf == defaultName || vrf == "DEFAULT" {
		return deviations.DefaultNetworkInstance(dut)
	}
	return vrf
}

// normalizeAFTPrefix canonicalizes IPv4 and IPv6 CIDR prefixes so caller strings
// (for example "2001:DB8::0/64" or "::0/0") match DUT OpenConfig AFT keys.
func normalizeAFTPrefix(route string) string {
	if p, err := netip.ParsePrefix(route); err == nil {
		return p.Masked().String()
	}
	return strings.Replace(route, "::0/", "::/", 1)
}

func reportAFTFailure(t testing.TB, fatal bool, format string, args ...any) {
	t.Helper()
	if fatal {
		t.Fatalf(format, args...)
	}
	t.Errorf(format, args...)
}

type aftRouteWatch struct {
	route   string
	vrf     string
	isIPv4  bool
	v4Watch *gnmi.Watcher[*oc.NetworkInstance_Afts_Ipv4Entry]
	v6Watch *gnmi.Watcher[*oc.NetworkInstance_Afts_Ipv6Entry]
}

// pollRoutesAbsent verifies route removal with fresh ONCE lookups for routes
// whose keyed STREAM watch timed out. Some NOS gNMI implementations do not emit
// a full container delete on a keyed AFT STREAM subscription that opened before
// the route was withdrawn; ONCE lookups start with a fresh GoStruct and reflect
// the current DUT AFT state.
func pollRoutesAbsent(t testing.TB, dut *ondatra.DUTDevice, remaining []aftRouteWatch, deadline time.Time) []aftRouteWatch {
	t.Helper()
	checkRemaining := func() {
		stillPresent := remaining[:0]
		for _, w := range remaining {
			var absent bool
			if w.isIPv4 {
				aft := gnmi.OC().NetworkInstance(w.vrf).Afts().Ipv4Entry(w.route)
				absent = isIPv4EntryAbsent(gnmi.Lookup(t, dut, aft.State()))
			} else {
				aft := gnmi.OC().NetworkInstance(w.vrf).Afts().Ipv6Entry(w.route)
				absent = isIPv6EntryAbsent(gnmi.Lookup(t, dut, aft.State()))
			}
			if absent {
				t.Logf("Route %s removed from AFT for VRF %q", w.route, w.vrf)
			} else {
				stillPresent = append(stillPresent, w)
			}
		}
		remaining = stillPresent
	}

	checkRemaining()
	if len(remaining) == 0 {
		return nil
	}
	rem := time.Until(deadline)
	if rem <= 0 {
		return remaining
	}

	ticker := time.NewTicker(absenceLookupPollInterval)
	defer ticker.Stop()
	timer := time.NewTimer(rem)
	defer timer.Stop()

	for len(remaining) > 0 {
		select {
		case <-timer.C:
			checkRemaining()
			return remaining
		case <-ticker.C:
			checkRemaining()
		}
	}
	return nil
}

func watchRoutesPresence(t testing.TB, dut *ondatra.DUTDevice, routes map[string]RouteInfo, wantPresent bool, opts ...VerifyRoutesOptions) {
	t.Helper()
	if len(routes) == 0 {
		return
	}
	timeout, fatal := resolveVerifyOptions(opts)
	deadline := time.Now().Add(timeout)
	watchTimeout := timeout
	if !wantPresent {
		watchTimeout = absenceStreamTimeout(timeout)
	}

	// Sort keys for deterministic log and error ordering.
	keys := make([]string, 0, len(routes))
	for r := range routes {
		keys = append(keys, r)
	}
	sort.Strings(keys)

	// Validate IPType upfront before starting any gNMI STREAM watches.
	for _, route := range keys {
		ipType := routes[route].IPType
		if !strings.EqualFold(ipType, IPv4) && !strings.EqualFold(ipType, IPv6) {
			t.Fatalf("unsupported IPType %q for route %s (want %q or %q)", ipType, route, IPv4, IPv6)
		}
	}

	// Start all gNMI STREAM watches concurrently on the test goroutine before awaiting,
	// achieving ~1xRTT total wait without spawning goroutines that call testing.TB methods.
	watches := make([]aftRouteWatch, 0, len(keys))
	cancelWatches := func() {
		for i := range watches {
			if watches[i].v4Watch != nil {
				watches[i].v4Watch.Cancel()
				watches[i].v4Watch = nil
			}
			if watches[i].v6Watch != nil {
				watches[i].v6Watch.Cancel()
				watches[i].v6Watch = nil
			}
		}
	}
	defer cancelWatches()
	for _, route := range keys {
		info := routes[route]
		vrfName := resolveVRFName(dut, info.VRF, info.DefaultName)
		normalized := normalizeAFTPrefix(route)

		if strings.EqualFold(info.IPType, IPv4) {
			aft := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv4Entry(normalized)
			w := gnmi.Watch(t, dut, aft.State(), watchTimeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
				if wantPresent {
					return val != nil && val.IsPresent()
				}
				return isIPv4EntryAbsent(val)
			})
			watches = append(watches, aftRouteWatch{route: normalized, vrf: vrfName, isIPv4: true, v4Watch: w})
		} else {
			aft := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv6Entry(normalized)
			w := gnmi.Watch(t, dut, aft.State(), watchTimeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
				if wantPresent {
					return val != nil && val.IsPresent()
				}
				return isIPv6EntryAbsent(val)
			})
			watches = append(watches, aftRouteWatch{route: normalized, vrf: vrfName, isIPv4: false, v6Watch: w})
		}
	}

	var failed []string
	var remainingAbsent []aftRouteWatch
	for _, w := range watches {
		var ok bool
		if w.v4Watch != nil {
			_, ok = w.v4Watch.Await(t)
		} else {
			_, ok = w.v6Watch.Await(t)
		}
		if !ok {
			if wantPresent {
				failed = append(failed, w.route+" (VRF "+w.vrf+"): not installed")
			} else {
				remainingAbsent = append(remainingAbsent, w)
			}
			continue
		}
		if wantPresent {
			t.Logf("Route %s installed in AFT for VRF %q", w.route, w.vrf)
		} else {
			t.Logf("Route %s removed from AFT for VRF %q", w.route, w.vrf)
		}
	}
	cancelWatches()

	if !wantPresent && len(remainingAbsent) > 0 {
		for _, w := range pollRoutesAbsent(t, dut, remainingAbsent, deadline) {
			failed = append(failed, w.route+" (VRF "+w.vrf+"): still present")
		}
	}

	if len(failed) > 0 {
		action := "installed in"
		if !wantPresent {
			action = "removed from"
		}
		reportAFTFailure(t, fatal, "AFT verification timed out after %v; routes not %s AFT: %s", timeout, action, strings.Join(failed, "; "))
	}
}

// VerifyRoutes watches the DUT's OpenConfig AFT concurrently until all specified
// IPv4/IPv6 routes are installed in hardware forwarding.
func VerifyRoutes(t *testing.T, dut *ondatra.DUTDevice, routesToAdvertise map[string]RouteInfo, opts ...VerifyRoutesOptions) {
	t.Helper()
	watchRoutesPresence(t, dut, routesToAdvertise, true, opts...)
}

// VerifyRoutesAbsent watches the DUT's OpenConfig AFT concurrently until all specified
// IPv4/IPv6 routes are removed (for route withdrawals, policy rejections, gRIBI flushes,
// and Graceful Restart stale-route expiry).
func VerifyRoutesAbsent(t *testing.T, dut *ondatra.DUTDevice, routes map[string]RouteInfo, opts ...VerifyRoutesOptions) {
	t.Helper()
	watchRoutesPresence(t, dut, routes, false, opts...)
}

func watchPrefixNHG(t testing.TB, dut *ondatra.DUTDevice, vrfName, prefix, ipType string, timeout time.Duration, prevNHG uint64) (nhgID uint64, nhgNI string, ok bool) {
	t.Helper()
	normalized := normalizeAFTPrefix(prefix)
	switch {
	case strings.EqualFold(ipType, IPv4):
		aft := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv4Entry(normalized)
		val, found := gnmi.Watch(t, dut, aft.State(), timeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			e, present := v.Val()
			if !present || e == nil || e.GetNextHopGroup() == 0 {
				return false
			}
			return prevNHG == 0 || e.GetNextHopGroup() != prevNHG
		}).Await(t)
		if !found {
			if val != nil {
				if e, present := val.Val(); present && e != nil && e.GetNextHopGroup() != 0 {
					nhgNI = e.GetNextHopGroupNetworkInstance()
					if nhgNI == "" {
						nhgNI = vrfName
					}
					return e.GetNextHopGroup(), nhgNI, false
				}
			}
			return 0, "", false
		}
		e, _ := val.Val()
		nhgNI = e.GetNextHopGroupNetworkInstance()
		if nhgNI == "" {
			nhgNI = vrfName
		}
		return e.GetNextHopGroup(), nhgNI, true

	case strings.EqualFold(ipType, IPv6):
		aft := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv6Entry(normalized)
		val, found := gnmi.Watch(t, dut, aft.State(), timeout, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			e, present := v.Val()
			if !present || e == nil || e.GetNextHopGroup() == 0 {
				return false
			}
			return prevNHG == 0 || e.GetNextHopGroup() != prevNHG
		}).Await(t)
		if !found {
			if val != nil {
				if e, present := val.Val(); present && e != nil && e.GetNextHopGroup() != 0 {
					nhgNI = e.GetNextHopGroupNetworkInstance()
					if nhgNI == "" {
						nhgNI = vrfName
					}
					return e.GetNextHopGroup(), nhgNI, false
				}
			}
			return 0, "", false
		}
		e, _ := val.Val()
		nhgNI = e.GetNextHopGroupNetworkInstance()
		if nhgNI == "" {
			nhgNI = vrfName
		}
		return e.GetNextHopGroup(), nhgNI, true

	default:
		t.Fatalf("unsupported IPType %q for route %s (want %q or %q)", ipType, prefix, IPv4, IPv6)
		return 0, "", false
	}
}

// VerifyRouteNextHops watches the DUT's OpenConfig AFT until prefix resolves to a
// NextHopGroup containing exactly the IP addresses in wantNextHops.
//
// Unlike VerifyRoutes (which only checks prefix presence), VerifyRouteNextHops detects
// both in-place NHG updates and NHG ID reallocations during failover, ECMP rebalance,
// MED/LocalPref switches, and gRIBI leader overwrites.
func VerifyRouteNextHops(t *testing.T, dut *ondatra.DUTDevice, vrf, prefix, ipType string, wantNextHops []string, opts ...VerifyRoutesOptions) {
	t.Helper()
	timeout, fatal := resolveVerifyOptions(opts)
	vrfName := resolveVRFName(dut, vrf, "")
	normalized := normalizeAFTPrefix(prefix)
	deadline := time.Now().Add(timeout)

	nhgID, nhgNI, ok := watchPrefixNHG(t, dut, vrfName, normalized, ipType, timeout, 0)
	if !ok || nhgID == 0 {
		reportAFTFailure(t, fatal, "Route %s in VRF %q did not install with a non-zero NextHopGroup within %v", normalized, vrfName, timeout)
		return
	}

	var lastGot []string
	var lastPopulated bool
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		sliceDur := min(rem, nhgCheckSliceTimeout)
		gotIPs, populated, matched := system.AwaitNextHopGroupMembers(t, dut, nhgNI, nhgID, wantNextHops, sliceDur)
		lastGot, lastPopulated = gotIPs, populated
		if matched {
			t.Logf("Route %s (VRF %q, NHG %d in %q) converged to next-hops %v", normalized, vrfName, nhgID, nhgNI, gotIPs)
			return
		}
		// The DUT may have switched the prefix to a new NextHopGroup ID; watch briefly for a change.
		rem = time.Until(deadline)
		if rem <= 0 {
			break
		}
		if nextID, nextNI, changed := watchPrefixNHG(t, dut, vrfName, normalized, ipType, min(rem, 5*time.Second), nhgID); changed && nextID != 0 {
			t.Logf("Route %s switched from NHG %d to NHG %d (in %q); re-checking next-hop members", normalized, nhgID, nextID, nextNI)
			nhgID, nhgNI = nextID, nextNI
		}
	}

	if !lastPopulated {
		reportAFTFailure(t, fatal, "Route %s (VRF %q, NHG %d in %q) returned no next-hop ip-addresses within %v (want %v)", normalized, vrfName, nhgID, nhgNI, timeout, wantNextHops)
		return
	}
	reportAFTFailure(t, fatal, "Route %s (VRF %q, NHG %d in %q) next-hops got %v, want %v within %v", normalized, vrfName, nhgID, nhgNI, lastGot, wantNextHops, timeout)
}

// VerifyRouteNextHopCount watches the DUT's OpenConfig AFT until prefix resolves to a
// NextHopGroup with at least wantMinCount next-hops (useful for ECMP/WECMP convergence).
func VerifyRouteNextHopCount(t *testing.T, dut *ondatra.DUTDevice, vrf, prefix, ipType string, wantMinCount int, opts ...VerifyRoutesOptions) {
	t.Helper()
	if wantMinCount <= 0 {
		t.Fatalf("VerifyRouteNextHopCount: wantMinCount must be > 0, got %d (use VerifyRoutesAbsent to wait for removal)", wantMinCount)
	}
	timeout, fatal := resolveVerifyOptions(opts)
	vrfName := resolveVRFName(dut, vrf, "")
	normalized := normalizeAFTPrefix(prefix)
	deadline := time.Now().Add(timeout)

	nhgID, nhgNI, ok := watchPrefixNHG(t, dut, vrfName, normalized, ipType, timeout, 0)
	if !ok || nhgID == 0 {
		reportAFTFailure(t, fatal, "Route %s in VRF %q did not install with a non-zero NextHopGroup within %v", normalized, vrfName, timeout)
		return
	}

	var lastCount int
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		sliceDur := min(rem, nhgCheckSliceTimeout)
		nhgPath := gnmi.OC().NetworkInstance(nhgNI).Afts().NextHopGroup(nhgID).State()
		_, matched := gnmi.Watch(t, dut, nhgPath, sliceDur, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_NextHopGroup]) bool {
			nhg, present := v.Val()
			if !present || nhg == nil {
				return false
			}
			lastCount = len(nhg.NextHop)
			return lastCount >= wantMinCount
		}).Await(t)
		if matched {
			t.Logf("Route %s (VRF %q, NHG %d in %q) converged with %d next-hops (want >= %d)", normalized, vrfName, nhgID, nhgNI, lastCount, wantMinCount)
			return
		}
		rem = time.Until(deadline)
		if rem <= 0 {
			break
		}
		if nextID, nextNI, changed := watchPrefixNHG(t, dut, vrfName, normalized, ipType, min(rem, 5*time.Second), nhgID); changed && nextID != 0 {
			nhgID, nhgNI = nextID, nextNI
		}
	}

	reportAFTFailure(t, fatal, "Route %s (VRF %q, NHG %d in %q) next-hop count got %d, want >= %d within %v", normalized, vrfName, nhgID, nhgNI, lastCount, wantMinCount, timeout)
}

// VerifyMPLSLabels watches the DUT's OpenConfig MPLS AFT concurrently until all specified
// MPLS label entries are installed.
func VerifyMPLSLabels(t *testing.T, dut *ondatra.DUTDevice, vrf string, labels []uint32, opts ...VerifyRoutesOptions) {
	t.Helper()
	if len(labels) == 0 {
		return
	}
	timeout, fatal := resolveVerifyOptions(opts)
	vrfName := resolveVRFName(dut, vrf, "")

	type labelWatch struct {
		label uint32
		watch *gnmi.Watcher[*oc.NetworkInstance_Afts_LabelEntry]
	}
	watches := make([]labelWatch, 0, len(labels))
	defer func() {
		for _, w := range watches {
			if w.watch != nil {
				w.watch.Cancel()
			}
		}
	}()
	for _, lbl := range labels {
		aft := gnmi.OC().NetworkInstance(vrfName).Afts().LabelEntry(oc.UnionUint32(lbl))
		w := gnmi.Watch(t, dut, aft.State(), timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]) bool {
			return val.IsPresent()
		})
		watches = append(watches, labelWatch{label: lbl, watch: w})
	}

	var failed []uint32
	for _, w := range watches {
		if _, ok := w.watch.Await(t); !ok {
			failed = append(failed, w.label)
			continue
		}
		t.Logf("MPLS label %d installed in AFT for VRF %q", w.label, vrfName)
	}
	if len(failed) > 0 {
		reportAFTFailure(t, fatal, "MPLS labels %v not installed in AFT for VRF %q within %v", failed, vrfName, timeout)
	}
}

// VerifyAFTSummaryCount watches the DUT's AFT summary counters until at least minCount
// entries for protocol and ipType are installed in hardware (for scale tests with >50 routes).
//
// When deviations.AFTSummaryOCUnsupported(dut) is true, it automatically falls back to
// streaming deduplicated prefixes via WatchAll on Ipv4EntryAny/Ipv6EntryAny.
func VerifyAFTSummaryCount(t *testing.T, dut *ondatra.DUTDevice, vrf, ipType string, protocol oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE, minCount uint64, opts ...VerifyRoutesOptions) {
	t.Helper()
	if minCount == 0 {
		return
	}
	timeout, fatal := resolveVerifyOptions(opts)
	vrfName := resolveVRFName(dut, vrf, "")

	if !deviations.AFTSummaryOCUnsupported(dut) {
		var lastCount uint64
		var ok bool
		switch {
		case strings.EqualFold(ipType, IPv4):
			q := gnmi.OC().NetworkInstance(vrfName).Afts().AftSummaries().Ipv4Unicast().Protocol(protocol).Counters().AftEntries().State()
			_, ok = gnmi.Watch(t, dut, q, timeout, func(val *ygnmi.Value[uint64]) bool {
				c, present := val.Val()
				if !present {
					return false
				}
				lastCount = c
				return c >= minCount
			}).Await(t)
		case strings.EqualFold(ipType, IPv6):
			q := gnmi.OC().NetworkInstance(vrfName).Afts().AftSummaries().Ipv6Unicast().Protocol(protocol).Counters().AftEntries().State()
			_, ok = gnmi.Watch(t, dut, q, timeout, func(val *ygnmi.Value[uint64]) bool {
				c, present := val.Val()
				if !present {
					return false
				}
				lastCount = c
				return c >= minCount
			}).Await(t)
		default:
			t.Fatalf("unsupported IPType %q (want %q or %q)", ipType, IPv4, IPv6)
		}
		if !ok {
			reportAFTFailure(t, fatal, "AFT summary %s count for protocol %v in VRF %q got %d, want >= %d within %v", ipType, protocol, vrfName, lastCount, minCount, timeout)
			return
		}
		t.Logf("AFT summary %s count for protocol %v in VRF %q reached %d (want >= %d)", ipType, protocol, vrfName, lastCount, minCount)
		return
	}

	// Fallback when AFT summaries are unsupported: track unique prefixes via WatchAll
	// so duplicate gNMI updates never inflate the count.
	seen := make(map[string]struct{}, min(minCount, 10000))
	var ok bool
	switch {
	case strings.EqualFold(ipType, IPv4):
		q := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv4EntryAny().State()
		_, ok = gnmi.WatchAll(t, dut, q, timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			e, present := val.Val()
			if !present || e == nil || e.GetPrefix() == "" {
				return false
			}
			if protocol == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET || e.GetOriginProtocol() == protocol {
				seen[normalizeAFTPrefix(e.GetPrefix())] = struct{}{}
			}
			return uint64(len(seen)) >= minCount
		}).Await(t)
	case strings.EqualFold(ipType, IPv6):
		q := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv6EntryAny().State()
		_, ok = gnmi.WatchAll(t, dut, q, timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			e, present := val.Val()
			if !present || e == nil || e.GetPrefix() == "" {
				return false
			}
			if protocol == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET || e.GetOriginProtocol() == protocol {
				seen[normalizeAFTPrefix(e.GetPrefix())] = struct{}{}
			}
			return uint64(len(seen)) >= minCount
		}).Await(t)
	default:
		t.Fatalf("unsupported IPType %q (want %q or %q)", ipType, IPv4, IPv6)
	}
	if !ok {
		reportAFTFailure(t, fatal, "AFT %s entry count for protocol %v in VRF %q got %d unique prefixes, want >= %d within %v", ipType, protocol, vrfName, len(seen), minCount, timeout)
		return
	}
	t.Logf("AFT %s entry count for protocol %v in VRF %q reached %d unique prefixes (want >= %d)", ipType, protocol, vrfName, len(seen), minCount)
}
