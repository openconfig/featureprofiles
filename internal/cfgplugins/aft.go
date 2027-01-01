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
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/system"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	defaultAFTRouteTimeout    = 60 * time.Second
	nhgCheckSliceTimeout      = 10 * time.Second
	nhgLookupPollInterval     = 2 * time.Second
	absenceStreamMaxSlice     = 10 * time.Second
	absenceLookupPollInterval = 2 * time.Second
	aftLookupTimeout          = 4 * time.Second
	maxBackupNHGDepth         = 8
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

func isLabelEntryAbsent(val *ygnmi.Value[*oc.NetworkInstance_Afts_LabelEntry]) bool {
	if val == nil {
		return true
	}
	entry, present := val.Val()
	return !present || entry == nil || (entry.Label == nil && entry.NextHopGroup == nil)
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
	// LinkLocalNextHops is used by VerifyRouteNextHops to map an expected
	// non-link-local IPv6 next-hop IP in wantNextHops to the exact IPv6
	// link-local unicast address (fe80::/10) accepted in its place (for example,
	// a peer's EUI-64 address when a NOS installs an IS-IS or eBGP IPv6 next-hop
	// as link-local). Unmapped link-local addresses are never wildcard-matched.
	LinkLocalNextHops map[string]string
	// NextHopInterfaces is used by VerifyRouteNextHops to map an expected
	// next-hop IP in wantNextHops to its expected egress
	// interface-ref/state/interface name. When set for a target, a matching
	// member's interface-ref/state/interface must equal the mapped name; for a
	// non-link-local IPv6 target, this also allows an IPv6 link-local member on
	// that interface to match (provided it also matches LinkLocalNextHops when
	// set).
	NextHopInterfaces map[string]string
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
	lastErr error
}

// lookupOnce executes a ygnmi.Lookup using ctx and surfaces ctx.Err() even when
// ygnmi returns a nil error, because ygnmi's ONCE receiver stops cleanly on
// codes.DeadlineExceeded and returns an empty Value instead of an error.
func lookupOnce[T any](ctx context.Context, c *ygnmi.Client, q ygnmi.SingletonQuery[T]) (*ygnmi.Value[T], error) {
	val, err := ygnmi.Lookup(ctx, c, q)
	if err != nil {
		return val, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return val, nil
}

func classifyAbsenceLookup(err, ctxErr error, entryAbsent bool) (bool, error) {
	if err != nil {
		if status.Code(err) == codes.NotFound {
			return true, nil
		}
		return false, err
	}
	if ctxErr != nil {
		return false, ctxErr
	}
	return entryAbsent, nil
}

type routeAbsenceLookupFunc func(ctx context.Context, w aftRouteWatch) (bool, error)

// pollRoutesAbsent verifies route removal with fresh, deadline-bounded ONCE
// lookups for routes whose keyed STREAM watch timed out. Some NOS gNMI
// implementations do not emit a full container delete on a keyed AFT STREAM
// subscription that opened before the route was withdrawn; ONCE lookups start
// with a fresh GoStruct and reflect the current DUT AFT state.
func pollRoutesAbsent(t testing.TB, dut *ondatra.DUTDevice, remaining []aftRouteWatch, deadline time.Time) []aftRouteWatch {
	t.Helper()
	lookup := func(ctx context.Context, w aftRouteWatch) (bool, error) {
		c, err := system.YGNMIClient(t, dut)
		if err != nil {
			return false, fmt.Errorf("get ygnmi client: %w", err)
		}
		if w.isIPv4 {
			aft := gnmi.OC().NetworkInstance(w.vrf).Afts().Ipv4Entry(w.route)
			val, lErr := lookupOnce(ctx, c, aft.State())
			return isIPv4EntryAbsent(val), lErr
		}
		aft := gnmi.OC().NetworkInstance(w.vrf).Afts().Ipv6Entry(w.route)
		val, lErr := lookupOnce(ctx, c, aft.State())
		return isIPv6EntryAbsent(val), lErr
	}
	return pollRoutesAbsentWithLookup(t, remaining, deadline, absenceLookupPollInterval, lookup)
}

func pollRoutesAbsentWithLookup(t testing.TB, remaining []aftRouteWatch, deadline time.Time, pollInterval time.Duration, lookup routeAbsenceLookupFunc) []aftRouteWatch {
	t.Helper()
	parentCtx := t.Context()
	checkRemaining := func() {
		stillPresent := make([]aftRouteWatch, 0, len(remaining))
		for i, w := range remaining {
			rem := time.Until(deadline)
			if rem <= 0 || parentCtx.Err() != nil {
				stillPresent = append(stillPresent, remaining[i:]...)
				break
			}
			lookupDeadline := time.Now().Add(aftLookupTimeout)
			if deadline.Before(lookupDeadline) {
				lookupDeadline = deadline
			}
			ctx, cancel := context.WithDeadline(parentCtx, lookupDeadline)
			entryAbsent, err := lookup(ctx, w)
			ctxErr := ctx.Err()
			cancel()

			absent, retryErr := classifyAbsenceLookup(err, ctxErr, entryAbsent)
			if retryErr != nil {
				t.Logf("AFT ONCE lookup for route %s (VRF %q) failed (will retry until deadline): %v", w.route, w.vrf, retryErr)
				w.lastErr = retryErr
				stillPresent = append(stillPresent, w)
				continue
			}
			if absent {
				t.Logf("Route %s removed from AFT for VRF %q", w.route, w.vrf)
				continue
			}
			w.lastErr = nil
			stillPresent = append(stillPresent, w)
		}
		remaining = stillPresent
	}

	checkRemaining()
	if len(remaining) == 0 {
		return nil
	}
	rem := time.Until(deadline)
	if rem <= 0 || parentCtx.Err() != nil {
		return remaining
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	timer := time.NewTimer(rem)
	defer timer.Stop()

	for len(remaining) > 0 {
		select {
		case <-parentCtx.Done():
			return remaining
		case <-timer.C:
			return remaining
		case <-ticker.C:
			checkRemaining()
			if len(remaining) == 0 {
				return nil
			}
			if time.Until(deadline) <= 0 || parentCtx.Err() != nil {
				return remaining
			}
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
					return !isIPv4EntryAbsent(val)
				}
				return isIPv4EntryAbsent(val)
			})
			watches = append(watches, aftRouteWatch{route: normalized, vrf: vrfName, isIPv4: true, v4Watch: w})
		} else {
			aft := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv6Entry(normalized)
			w := gnmi.Watch(t, dut, aft.State(), watchTimeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
				if wantPresent {
					return !isIPv6EntryAbsent(val)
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
			if w.lastErr != nil {
				failed = append(failed, fmt.Sprintf("%s (VRF %s): absence unconfirmed (last lookup error: %v)", w.route, w.vrf, w.lastErr))
				continue
			}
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

func normalizeIPAddress(addr string) string {
	if a, err := netip.ParseAddr(addr); err == nil {
		return a.String()
	}
	return addr
}

func isIPv6LinkLocal(addr string) bool {
	a, err := netip.ParseAddr(addr)
	return err == nil && a.Is6() && !a.Is4In6() && a.IsLinkLocalUnicast()
}

func isIPv6NonLinkLocal(addr string) bool {
	a, err := netip.ParseAddr(addr)
	return err == nil && a.Is6() && !a.Is4In6() && !a.IsLinkLocalUnicast()
}

type nextHopTarget struct {
	ip        string
	isV6NonLL bool
	linkLocal string
	intf      string
}

type observedNextHop struct {
	ip   string
	intf string
}

func (m observedNextHop) String() string {
	switch {
	case m.ip != "" && m.intf != "":
		return m.ip + "@" + m.intf
	case m.ip != "":
		return m.ip
	case m.intf != "":
		return "@" + m.intf
	default:
		return "<unresolved>"
	}
}

func (tgt nextHopTarget) matches(got observedNextHop) bool {
	if got.ip == "" {
		return false
	}
	if tgt.intf != "" && got.intf != tgt.intf {
		return false
	}
	if got.ip == tgt.ip {
		return true
	}
	if !tgt.isV6NonLL || !isIPv6LinkLocal(got.ip) {
		return false
	}
	if tgt.linkLocal != "" {
		return got.ip == tgt.linkLocal
	}
	return tgt.intf != ""
}

func buildNextHopTargets(wantNextHops []string, opt VerifyRoutesOptions) ([]nextHopTarget, error) {
	if len(wantNextHops) == 0 {
		return nil, fmt.Errorf("wantNextHops must not be empty (use VerifyRoutesAbsent to wait for removal)")
	}

	llKeys := make([]string, 0, len(opt.LinkLocalNextHops))
	for k := range opt.LinkLocalNextHops {
		llKeys = append(llKeys, k)
	}
	sort.Strings(llKeys)
	llMap := make(map[string]string, len(opt.LinkLocalNextHops))
	for _, k := range llKeys {
		nk := normalizeIPAddress(k)
		if !isIPv6NonLinkLocal(nk) {
			return nil, fmt.Errorf("LinkLocalNextHops key %q must be a non-link-local IPv6 address", k)
		}
		v := opt.LinkLocalNextHops[k]
		nv := normalizeIPAddress(v)
		if !isIPv6LinkLocal(nv) {
			return nil, fmt.Errorf("LinkLocalNextHops[%q] = %q must be an IPv6 link-local unicast address (fe80::/10)", k, v)
		}
		llMap[nk] = nv
	}

	intfKeys := make([]string, 0, len(opt.NextHopInterfaces))
	for k := range opt.NextHopInterfaces {
		intfKeys = append(intfKeys, k)
	}
	sort.Strings(intfKeys)
	intfMap := make(map[string]string, len(opt.NextHopInterfaces))
	for _, k := range intfKeys {
		intf := opt.NextHopInterfaces[k]
		if intf == "" {
			return nil, fmt.Errorf("NextHopInterfaces[%q] must not be empty", k)
		}
		intfMap[normalizeIPAddress(k)] = intf
	}

	seen := make(map[string]struct{}, len(wantNextHops))
	targets := make([]nextHopTarget, 0, len(wantNextHops))
	for _, raw := range wantNextHops {
		if raw == "" {
			return nil, fmt.Errorf("wantNextHops contains an empty address")
		}
		ip := normalizeIPAddress(raw)
		if _, dup := seen[ip]; dup {
			continue
		}
		seen[ip] = struct{}{}
		targets = append(targets, nextHopTarget{
			ip:        ip,
			isV6NonLL: isIPv6NonLinkLocal(ip),
			linkLocal: llMap[ip],
			intf:      intfMap[ip],
		})
	}
	return targets, nil
}

// matchNextHopMembers enforces strict 1-to-1 set equality between observed
// next-hop-group members and distinct expected targets (no duplicate, missing,
// or extra members, and no wildcarding of fe80::/10).
func matchNextHopMembers(got []observedNextHop, want []nextHopTarget) bool {
	if len(want) == 0 || len(got) != len(want) {
		return false
	}
	seen := make(map[observedNextHop]struct{}, len(got))
	for _, m := range got {
		if m.ip == "" {
			return false
		}
		if _, dup := seen[m]; dup {
			return false
		}
		seen[m] = struct{}{}
	}
	targetOwner := make([]int, len(want))
	for i := range targetOwner {
		targetOwner[i] = -1
	}
	var tryAssign func(gi int, visited []bool) bool
	tryAssign = func(gi int, visited []bool) bool {
		for wi, tgt := range want {
			if visited[wi] || !tgt.matches(got[gi]) {
				continue
			}
			visited[wi] = true
			if targetOwner[wi] == -1 || tryAssign(targetOwner[wi], visited) {
				targetOwner[wi] = gi
				return true
			}
		}
		return false
	}
	for gi := range got {
		if !tryAssign(gi, make([]bool, len(want))) {
			return false
		}
	}
	return true
}

type (
	nhgLookupFunc func(ctx context.Context, id uint64) (*oc.NetworkInstance_Afts_NextHopGroup, bool, error)
	nhLookupFunc  func(ctx context.Context, idx uint64) (*oc.NetworkInstance_Afts_NextHop, bool, error)
)

// resolveActiveNextHopGroup fetches nhgID and, while state/backup-active is
// true, follows state/backup-next-hop-group within the same network instance
// (per openconfig-aft-common) with cycle and depth guards. rootAbsent is true
// only when the starting nhgID itself is absent, letting callers re-check the
// prefix for a NextHopGroup ID reallocation.
func resolveActiveNextHopGroup(ctx context.Context, nhgID uint64, lookup nhgLookupFunc) (nhg *oc.NetworkInstance_Afts_NextHopGroup, activeID uint64, rootAbsent bool, err error) {
	visited := map[uint64]bool{nhgID: true}
	curID := nhgID
	for depth := 0; depth <= maxBackupNHGDepth; depth++ {
		cur, present, lErr := lookup(ctx, curID)
		if lErr != nil {
			return nil, curID, false, lErr
		}
		if !present || cur == nil {
			return nil, curID, depth == 0, nil
		}
		if !cur.GetBackupActive() {
			return cur, curID, false, nil
		}
		backupID := cur.GetBackupNextHopGroup()
		if backupID == 0 {
			return nil, curID, false, fmt.Errorf("next-hop-group %d has backup-active=true without backup-next-hop-group", curID)
		}
		if visited[backupID] {
			return nil, curID, false, fmt.Errorf("next-hop-group %d backup-next-hop-group cycle detected at %d", nhgID, backupID)
		}
		visited[backupID] = true
		curID = backupID
	}
	return nil, curID, false, fmt.Errorf("next-hop-group %d exceeded max backup-next-hop-group chain depth %d", nhgID, maxBackupNHGDepth)
}

func awaitNextHopGroupMembers(t testing.TB, dut *ondatra.DUTDevice, nhgNI string, nhgID uint64, targets []nextHopTarget, timeout time.Duration) (got []string, activeID uint64, populated, ok bool) {
	t.Helper()
	aftsPath := gnmi.OC().NetworkInstance(nhgNI).Afts()
	lookupNHG := func(ctx context.Context, id uint64) (*oc.NetworkInstance_Afts_NextHopGroup, bool, error) {
		c, err := system.YGNMIClient(t, dut)
		if err != nil {
			return nil, false, fmt.Errorf("get ygnmi client: %w", err)
		}
		lctx, cancel := context.WithTimeout(ctx, aftLookupTimeout)
		defer cancel()
		val, err := lookupOnce(lctx, c, aftsPath.NextHopGroup(id).State())
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, false, nil
			}
			return nil, false, err
		}
		if val == nil {
			return nil, false, nil
		}
		nhg, present := val.Val()
		return nhg, present && nhg != nil, nil
	}
	lookupNH := func(ctx context.Context, idx uint64) (*oc.NetworkInstance_Afts_NextHop, bool, error) {
		c, err := system.YGNMIClient(t, dut)
		if err != nil {
			return nil, false, fmt.Errorf("get ygnmi client: %w", err)
		}
		lctx, cancel := context.WithTimeout(ctx, aftLookupTimeout)
		defer cancel()
		val, err := lookupOnce(lctx, c, aftsPath.NextHop(idx).State())
		if err != nil {
			if status.Code(err) == codes.NotFound {
				return nil, false, nil
			}
			return nil, false, err
		}
		if val == nil {
			return nil, false, nil
		}
		nh, present := val.Val()
		return nh, present && nh != nil, nil
	}
	return awaitNextHopGroupMembersWithLookup(t, nhgID, targets, timeout, nhgLookupPollInterval, lookupNHG, lookupNH)
}

func awaitNextHopGroupMembersWithLookup(t testing.TB, nhgID uint64, targets []nextHopTarget, timeout, pollInterval time.Duration, lookupNHG nhgLookupFunc, lookupNH nhLookupFunc) (got []string, activeID uint64, populated, ok bool) {
	t.Helper()
	sliceCtx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()

	activeID = nhgID
	check := func() (matched, stop bool) {
		nhg, curActiveID, rootAbsent, err := resolveActiveNextHopGroup(sliceCtx, nhgID, lookupNHG)
		activeID = curActiveID
		if err != nil {
			if sliceCtx.Err() == nil {
				t.Logf("AFT next-hop-group %d lookup failed (will retry): %v", nhgID, err)
			}
			return false, sliceCtx.Err() != nil
		}
		if rootAbsent {
			return false, true
		}
		if nhg == nil {
			return false, false
		}

		indices := make([]uint64, 0, len(nhg.NextHop))
		for idx := range nhg.NextHop {
			indices = append(indices, idx)
		}
		slices.Sort(indices)

		members := make([]observedNextHop, 0, len(indices))
		desc := make([]string, 0, len(indices))
		for _, idx := range indices {
			if sliceCtx.Err() != nil {
				return false, true
			}
			var m observedNextHop
			nh, present, lErr := lookupNH(sliceCtx, idx)
			if lErr != nil {
				if sliceCtx.Err() == nil {
					t.Logf("AFT next-hop %d (NHG %d) lookup failed (will retry): %v", idx, activeID, lErr)
				}
			} else if present && nh != nil {
				if rawIP := nh.GetIpAddress(); rawIP != "" {
					m.ip = normalizeIPAddress(rawIP)
					populated = true
				}
				m.intf = nh.GetInterfaceRef().GetInterface()
			}
			members = append(members, m)
			desc = append(desc, m.String())
		}
		sort.Strings(desc)
		got = desc
		if matchNextHopMembers(members, targets) {
			return true, true
		}
		return false, false
	}

	matched, stop := check()
	if matched {
		return got, activeID, true, true
	}
	if stop || sliceCtx.Err() != nil {
		return got, activeID, populated, false
	}

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-sliceCtx.Done():
			return got, activeID, populated, false
		case <-ticker.C:
			matched, stop = check()
			if matched {
				return got, activeID, true, true
			}
			if stop {
				return got, activeID, populated, false
			}
		}
	}
}

func formatNHGLabel(nhgID, activeID uint64) string {
	if activeID != 0 && activeID != nhgID {
		return fmt.Sprintf("NHG %d (active backup NHG %d)", nhgID, activeID)
	}
	return fmt.Sprintf("NHG %d", nhgID)
}

// VerifyRouteNextHops watches the DUT's OpenConfig AFT until prefix resolves to a
// NextHopGroup containing exactly one member next-hop for each distinct address
// in wantNextHops (strict set equality; duplicate or extra members do not match).
//
// When the resolved NextHopGroup reports state/backup-active as true, it follows
// state/backup-next-hop-group (in the same network instance) rather than reading
// the inactive primary members. IPv6 link-local (fe80::/10) next-hops are never
// wildcard-matched: callers must list the exact link-local address in
// wantNextHops, or configure LinkLocalNextHops and/or NextHopInterfaces in opts.
//
// Unlike VerifyRoutes (which only checks prefix presence), VerifyRouteNextHops detects
// both in-place NHG updates and NHG ID reallocations during failover, ECMP rebalance,
// MED/LocalPref switches, and gRIBI leader overwrites.
func VerifyRouteNextHops(t *testing.T, dut *ondatra.DUTDevice, vrf, prefix, ipType string, wantNextHops []string, opts ...VerifyRoutesOptions) {
	t.Helper()
	timeout, fatal := resolveVerifyOptions(opts)
	var opt VerifyRoutesOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	targets, err := buildNextHopTargets(wantNextHops, opt)
	if err != nil {
		t.Fatalf("VerifyRouteNextHops: %v", err)
	}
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
	lastActiveID := nhgID
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			break
		}
		sliceDur := min(rem, nhgCheckSliceTimeout)
		gotIPs, activeID, populated, matched := awaitNextHopGroupMembers(t, dut, nhgNI, nhgID, targets, sliceDur)
		lastActiveID = activeID
		if populated {
			lastGot = gotIPs
			lastPopulated = true
		} else if !lastPopulated && len(gotIPs) > 0 {
			lastGot = gotIPs
		}
		if matched {
			t.Logf("Route %s (VRF %q, %s in %q) converged to next-hops %v", normalized, vrfName, formatNHGLabel(nhgID, activeID), nhgNI, gotIPs)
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
			lastActiveID = nextID
			lastGot = nil
			lastPopulated = false
		}
	}

	if !lastPopulated {
		reportAFTFailure(t, fatal, "Route %s (VRF %q, %s in %q) returned no next-hop ip-addresses within %v (want %v)", normalized, vrfName, formatNHGLabel(nhgID, lastActiveID), nhgNI, timeout, wantNextHops)
		return
	}
	reportAFTFailure(t, fatal, "Route %s (VRF %q, %s in %q) next-hops got %v, want %v within %v", normalized, vrfName, formatNHGLabel(nhgID, lastActiveID), nhgNI, lastGot, wantNextHops, timeout)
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
			return !isLabelEntryAbsent(val)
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

func aftPathElemKey(path *gpb.Path, elemName, keyName string) string {
	elems := path.GetElem()
	for i := len(elems) - 1; i >= 0; i-- {
		if elems[i].GetName() != elemName {
			continue
		}
		if v := elems[i].GetKey()[keyName]; v != "" && v != "*" {
			return v
		}
	}
	return ""
}

func updateProtocolSummaryCount(counts map[string]uint64, val *ygnmi.Value[uint64]) uint64 {
	if val != nil {
		if protoKey := aftPathElemKey(val.Path, "protocol", "origin-protocol"); protoKey != "" {
			if _, after, ok := strings.Cut(protoKey, ":"); ok && after != "" {
				protoKey = after
			}
			if c, present := val.Val(); present {
				counts[protoKey] = c
			} else {
				delete(counts, protoKey)
			}
		}
	}
	var total uint64
	for _, c := range counts {
		total += c
	}
	return total
}

func updateSeenAFTPrefix(seen map[string]struct{}, path *gpb.Path, elemName, statePrefix string, absent bool, originProto, wantProto oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE) {
	rawPrefix := statePrefix
	if rawPrefix == "" {
		rawPrefix = aftPathElemKey(path, elemName, "prefix")
	}
	if rawPrefix == "" {
		return
	}
	key := normalizeAFTPrefix(rawPrefix)
	if absent {
		delete(seen, key)
		return
	}
	if wantProto == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET || originProto == wantProto {
		seen[key] = struct{}{}
		return
	}
	delete(seen, key)
}

// VerifyAFTSummaryCount watches the DUT's AFT summary counters until at least minCount
// entries for protocol and ipType are installed in hardware (for scale tests with >50 routes).
// Passing oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET sums entries across all origin protocols.
//
// Prerequisite: on platforms that require explicit AFT summary enablement (such as Arista),
// callers must first fetch NewDUTHardwareInit(t, dut, FeatureEnableAFTSummaries) and apply it
// with PushDUTHardwareInitConfig (when non-empty) during DUT setup.
//
// When deviations.AFTSummaryOCUnsupported(dut) is true, it automatically falls back to
// streaming deduplicated prefixes via WatchAll on Ipv4EntryAny/Ipv6EntryAny, removing
// withdrawn entries and entries whose origin-protocol no longer matches.
func VerifyAFTSummaryCount(t *testing.T, dut *ondatra.DUTDevice, vrf, ipType string, protocol oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE, minCount uint64, opts ...VerifyRoutesOptions) {
	t.Helper()
	isV4 := strings.EqualFold(ipType, IPv4)
	isV6 := strings.EqualFold(ipType, IPv6)
	if !isV4 && !isV6 {
		t.Fatalf("unsupported IPType %q (want %q or %q)", ipType, IPv4, IPv6)
	}
	if minCount == 0 {
		return
	}
	timeout, fatal := resolveVerifyOptions(opts)
	vrfName := resolveVRFName(dut, vrf, "")

	if !deviations.AFTSummaryOCUnsupported(dut) {
		var lastCount uint64
		var ok bool
		summaries := gnmi.OC().NetworkInstance(vrfName).Afts().AftSummaries()
		if protocol == oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_UNSET {
			var q ygnmi.WildcardQuery[uint64]
			if isV4 {
				q = summaries.Ipv4Unicast().ProtocolAny().Counters().AftEntries().State()
			} else {
				q = summaries.Ipv6Unicast().ProtocolAny().Counters().AftEntries().State()
			}
			counts := make(map[string]uint64)
			_, ok = gnmi.WatchAll(t, dut, q, timeout, func(val *ygnmi.Value[uint64]) bool {
				lastCount = updateProtocolSummaryCount(counts, val)
				return lastCount >= minCount
			}).Await(t)
		} else {
			var q ygnmi.SingletonQuery[uint64]
			if isV4 {
				q = summaries.Ipv4Unicast().Protocol(protocol).Counters().AftEntries().State()
			} else {
				q = summaries.Ipv6Unicast().Protocol(protocol).Counters().AftEntries().State()
			}
			_, ok = gnmi.Watch(t, dut, q, timeout, func(val *ygnmi.Value[uint64]) bool {
				if val == nil {
					return false
				}
				c, present := val.Val()
				if !present {
					return false
				}
				lastCount = c
				return c >= minCount
			}).Await(t)
		}
		if !ok {
			reportAFTFailure(t, fatal, "AFT summary %s count for protocol %v in VRF %q got %d, want >= %d within %v", ipType, protocol, vrfName, lastCount, minCount, timeout)
			return
		}
		t.Logf("AFT summary %s count for protocol %v in VRF %q reached %d (want >= %d)", ipType, protocol, vrfName, lastCount, minCount)
		return
	}

	// Fallback when AFT summaries are unsupported: track live unique prefixes via WatchAll
	// so duplicate updates, withdrawals, and origin-protocol changes never inflate the count.
	seen := make(map[string]struct{}, min(minCount, 10000))
	var ok bool
	if isV4 {
		q := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv4EntryAny().State()
		_, ok = gnmi.WatchAll(t, dut, q, timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			if val == nil {
				return false
			}
			var statePrefix string
			var originProto oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE
			if e, present := val.Val(); present && e != nil {
				statePrefix = e.GetPrefix()
				originProto = e.GetOriginProtocol()
			}
			updateSeenAFTPrefix(seen, val.Path, "ipv4-entry", statePrefix, isIPv4EntryAbsent(val), originProto, protocol)
			return uint64(len(seen)) >= minCount
		}).Await(t)
	} else {
		q := gnmi.OC().NetworkInstance(vrfName).Afts().Ipv6EntryAny().State()
		_, ok = gnmi.WatchAll(t, dut, q, timeout, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			if val == nil {
				return false
			}
			var statePrefix string
			var originProto oc.E_PolicyTypes_INSTALL_PROTOCOL_TYPE
			if e, present := val.Val(); present && e != nil {
				statePrefix = e.GetPrefix()
				originProto = e.GetOriginProtocol()
			}
			updateSeenAFTPrefix(seen, val.Path, "ipv6-entry", statePrefix, isIPv6EntryAbsent(val), originProto, protocol)
			return uint64(len(seen)) >= minCount
		}).Await(t)
	}
	if !ok {
		reportAFTFailure(t, fatal, "AFT %s entry count for protocol %v in VRF %q got %d unique prefixes, want >= %d within %v", ipType, protocol, vrfName, len(seen), minCount, timeout)
		return
	}
	t.Logf("AFT %s entry count for protocol %v in VRF %q reached %d unique prefixes (want >= %d)", ipType, protocol, vrfName, len(seen), minCount)
}
