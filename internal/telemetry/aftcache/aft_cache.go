// Copyright 2025 Google LLC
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

// Package aftcache stores a stream of AFT telemetry at full RIB scale in a
// local cache so tests can periodically check convergence conditions, such as
// verifying that all expected prefixes and next hops are present.
//
// Telemetry contract (per OpenConfig openconfig/public#860 and gNMI spec
// Section 2.1.1):
//   - Atomic updates only: ipv4-entry, ipv6-entry, next-hop-group, and
//     next-hop are oc-ext:telemetry-atomic containers. Non-atomic AFT update
//     notifications return an explicit error; atomic notifications carrying
//     deletes are rejected (stricter than gNMI Section 2.1.1, which allows
//     atomic deletes; intentionally matches VerifyAtomicFlagHook, AFT-3.1, and
//     prior gnmi/cache behavior).
//   - Atomic = replace: every AFT entry touched by an atomic notification is
//     replaced as a whole (identified from notification prefix + update path).
//     An atomic notification whose prefix is scoped below an entry key (for
//     example, a single next-hop-group member) still replaces the whole entry
//     per the aftcache contract; such notifications are counted and logged as
//     compliance warnings.
//   - Short-prefix atomic updates: atomic notifications without an entry-level
//     prefix are accepted (entries are identified and replaced from full update
//     paths) and counted/logged as compliance warnings.
//   - Deletes: deletes must be non-atomic; any delete at or below an entry key
//     removes the entire entry (table, wildcard, and ancestor deletes remove
//     all matching entries with existingTS <= delTS).
//   - Deviation-agnostic: test deviations (such as route scale or expected next
//     hops) are handled by callers rather than inside aftcache.
package aftcache

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/gnmi/cache"
	"github.com/openconfig/gnmi/metadata"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ygot/ygot"

	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
)

const (
	// periodicInterval is the time between execution of periodic hooks.
	periodicInterval = 2 * time.Minute
	// periodicDeadline is the deadline for all periodic hooks in a run. Should be < periodicInterval.
	periodicDeadline = 1*time.Minute + 45*time.Second
	// aftBufferSize is the capacity of the channel queueing notifications from
	// the DUT before applying them to the cache. Kept at 4M slots
	// (~30 MiB/session) to avoid backpressure regressions on slow-collector and
	// pre-ListenUntil buffering tests.
	aftBufferSize = 4000000
	// missingPrefixesFile is the name of the file where missing prefixes are written.
	missingPrefixesFile = "missing_prefixes.txt"
	// failingNHPrefixesFile is the name of the file where prefixes with failing next hop validation are written.
	failingNHPrefixesFile = "failing_prefixes.txt"
	// notificationsFile is the name of the file where all gNMI notifications are written.
	notificationsFile = "notifications.txt"
	// mapCompactMinPeak is the minimum high-water mark before shrinking a
	// prefix map whose live count dropped by >= 8x after mass deletions.
	mapCompactMinPeak = 4096
)

var (
	// ErrNotExist is an error returned when expected AFT elements are not found and so AFT is inconsistent.
	ErrNotExist = errors.New("does not exist")
	// ErrUnsupported is an error returned when AFT elements are not supported.
	ErrUnsupported = errors.New("unsupported")
	// errNonAtomicUpdate is returned when a non-atomic update targets an atomic
	// AFT container.
	errNonAtomicUpdate = errors.New("non-atomic AFT update (gNMI spec Section 2.1.1)")
)

// subscriptionPathsForNetworkInstances returns AFT entry paths for
// routeNetworkInstance and the supporting next-hop-group/next-hop paths for
// nextHopNetworkInstance. Some platforms publish those supporting objects in
// a different network instance from the route entries.
func subscriptionPathsForNetworkInstances(routeNetworkInstance, nextHopNetworkInstance string) map[string][]string {
	return map[string][]string{
		"prefix": {
			fmt.Sprintf("network-instances/network-instance[name=%s]/afts/ipv4-unicast/ipv4-entry", routeNetworkInstance),
			fmt.Sprintf("network-instances/network-instance[name=%s]/afts/ipv6-unicast/ipv6-entry", routeNetworkInstance),
		},
		"nhg": {
			fmt.Sprintf("network-instances/network-instance[name=%s]/afts/next-hop-groups/next-hop-group", nextHopNetworkInstance),
		},
		"nh": {
			fmt.Sprintf("network-instances/network-instance[name=%s]/afts/next-hops/next-hop", nextHopNetworkInstance),
		},
	}
}

// AFTData represents an AFT and provides methods for resolving routes.
type AFTData struct {
	// Prefixes contains a map of prefixes to their corresponding next hop group IDs.
	Prefixes map[string]uint64
	// NextHopGroups contains a map of next hop group IDs to their corresponding next hop group data.
	NextHopGroups map[uint64]*aftNextHopGroup
	// NextHops contains a map of next hop IDs to their corresponding next hop data.
	NextHops map[uint64]*aftNextHop
}

// FilterByPrefixes returns a new AFTData containing only the specified prefixes
// and their associated NextHopGroups and NextHops.
func (a *AFTData) FilterByPrefixes(wantPrefixes map[string]bool) *AFTData {
	// Track which prefixes and NHG IDs we want to keep
	filteredPrefixes := make(map[string]uint64, len(wantPrefixes))
	usedNHGIDs := make(map[uint64]bool)

	// Copy only wanted prefixes and track which NHGs are used
	for prefix := range wantPrefixes {
		if nhgID, ok := a.Prefixes[prefix]; ok {
			filteredPrefixes[prefix] = nhgID
			usedNHGIDs[nhgID] = true
		}
	}

	// Filter NextHopGroups to only include those referenced by wantPrefixes
	filteredNHGs := make(map[uint64]*aftNextHopGroup, len(usedNHGIDs))
	usedNHIDs := make(map[uint64]bool)
	for nhgID := range usedNHGIDs {
		if nhg, ok := a.NextHopGroups[nhgID]; ok {
			filteredNHGs[nhgID] = nhg
			// Collect all NH IDs from this NHG
			for _, nhID := range nhg.NHIDs {
				usedNHIDs[nhID] = true
			}
		}
	}

	// Filter NextHops to only include those referenced by the filtered NextHopGroups
	filteredNHs := make(map[uint64]*aftNextHop, len(usedNHIDs))
	for nhID := range usedNHIDs {
		if nh, ok := a.NextHops[nhID]; ok {
			filteredNHs[nhID] = nh
		}
	}

	return &AFTData{
		Prefixes:      filteredPrefixes,
		NextHopGroups: filteredNHGs,
		NextHops:      filteredNHs,
	}
}

// CompareAFTs compares two AFTData snapshots across wantPrefixes and their
// referenced NextHopGroups and NextHops without cloning full prefix maps. When
// the snapshots differ, it returns an error summarizing total mismatch counts
// and up to 10 sample differences per category (prefix, NHG, NH).
func CompareAFTs(aft1, aft2 *AFTData, wantPrefixes map[string]bool) error {
	const maxDiffExamples = 10

	var prefixDiffs int
	var prefixExamples []string
	usedNHGIDs := make(map[uint64]struct{})
	for p := range wantPrefixes {
		nhg1, ok1 := aft1.Prefixes[p]
		nhg2, ok2 := aft2.Prefixes[p]
		if ok1 {
			usedNHGIDs[nhg1] = struct{}{}
		}
		if ok2 {
			usedNHGIDs[nhg2] = struct{}{}
		}
		if ok1 != ok2 || nhg1 != nhg2 {
			prefixDiffs++
			if len(prefixExamples) < maxDiffExamples {
				prefixExamples = append(prefixExamples, fmt.Sprintf("%s: session1=(present=%v, nhg=%d), session2=(present=%v, nhg=%d)", p, ok1, nhg1, ok2, nhg2))
			}
		}
	}

	sortSlices := cmpopts.SortSlices(func(a, b uint64) bool { return a < b })
	var nhgDiffs int
	var nhgExamples []string
	usedNHIDs := make(map[uint64]struct{})
	for nhgID := range usedNHGIDs {
		g1, ok1 := aft1.NextHopGroups[nhgID]
		g2, ok2 := aft2.NextHopGroups[nhgID]
		if ok1 && g1 != nil {
			for _, nhID := range g1.NHIDs {
				usedNHIDs[nhID] = struct{}{}
			}
		}
		if ok2 && g2 != nil {
			for _, nhID := range g2.NHIDs {
				usedNHIDs[nhID] = struct{}{}
			}
		}
		if ok1 != ok2 {
			nhgDiffs++
			if len(nhgExamples) < maxDiffExamples {
				nhgExamples = append(nhgExamples, fmt.Sprintf("NHG %d: session1 present=%v, session2 present=%v", nhgID, ok1, ok2))
			}
			continue
		}
		if diff := cmp.Diff(g1, g2, sortSlices); diff != "" {
			nhgDiffs++
			if len(nhgExamples) < maxDiffExamples {
				nhgExamples = append(nhgExamples, fmt.Sprintf("NHG %d: %s", nhgID, diff))
			}
		}
	}

	var nhDiffs int
	var nhExamples []string
	for nhID := range usedNHIDs {
		nh1, ok1 := aft1.NextHops[nhID]
		nh2, ok2 := aft2.NextHops[nhID]
		if ok1 != ok2 {
			nhDiffs++
			if len(nhExamples) < maxDiffExamples {
				nhExamples = append(nhExamples, fmt.Sprintf("NH %d: session1 present=%v, session2 present=%v", nhID, ok1, ok2))
			}
			continue
		}
		if diff := cmp.Diff(nh1, nh2); diff != "" {
			nhDiffs++
			if len(nhExamples) < maxDiffExamples {
				nhExamples = append(nhExamples, fmt.Sprintf("NH %d: %s", nhID, diff))
			}
		}
	}

	if prefixDiffs == 0 && nhgDiffs == 0 && nhDiffs == 0 {
		return nil
	}

	var parts []string
	if prefixDiffs > 0 {
		parts = append(parts, fmt.Sprintf("%d prefix(es) differ (examples: %s)", prefixDiffs, strings.Join(prefixExamples, "; ")))
	}
	if nhgDiffs > 0 {
		parts = append(parts, fmt.Sprintf("%d NHG(s) differ (examples: %s)", nhgDiffs, strings.Join(nhgExamples, "; ")))
	}
	if nhDiffs > 0 {
		parts = append(parts, fmt.Sprintf("%d NH(s) differ (examples: %s)", nhDiffs, strings.Join(nhExamples, "; ")))
	}
	return fmt.Errorf("afts from two sessions are not consistent: %s", strings.Join(parts, " | "))
}

type prefixRecord struct {
	nhgID          uint64
	ts             int64
	hasNHG         bool
	hasStatePrefix bool
}

type nhgRecord struct {
	data *aftNextHopGroup
	ts   int64
}

type nhRecord struct {
	data *aftNextHop
	ts   int64
}

// aftCache stores compact typed AFT state parsed directly on notification
// arrival, avoiding retention of raw *gnmipb.Notification trees in memory.
type aftCache struct {
	mu            sync.RWMutex
	target        string
	defaultNI     string // Network instance for route entries.
	nextHopNI     string // Network instance for supporting next-hop groups and next hops.
	prefixesV4    map[string]prefixRecord
	prefixesV6    map[string]prefixRecord
	peakV4        int
	peakV6        int
	nextHopGroups map[uint64]nhgRecord
	nextHops      map[uint64]nhRecord
	nhgSeen       map[uint64]struct{} // scratch map reused by replaceNHG under mu.Lock

	leafCount              int64
	addCount               int64
	updateCount            int64
	delCount               int64
	shortPrefixAtomicCount int64
	deepPrefixAtomicCount  int64
}

// aftNextHopGroup represents an AFT next hop group.
type aftNextHopGroup struct {
	// NHIDs contains the next hop IDs that are part of this next hop group.
	NHIDs []uint64
	// NHWeights contains the weights of the next hops in this next hop group.
	NHWeights map[uint64]uint64
	// Conditionals contains the conditionals that are part of this next hop group.
	Conditionals []*aftNextHopGroupConditional
}

// aftNextHopGroupConditional represents a condition for an AFT next hop group.
type aftNextHopGroupConditional struct {
	// DSCP contains the DSCP bits that are part of this conditional.
	DSCP []uint8
	// NHGID contains the next hop group ID that is part of this conditional.
	NHGID uint64
}

// aftNextHop represents an AFT next hop.
type aftNextHop struct {
	// IntfName contains the interface name of the next hop.
	IntfName string
	// IP contains the IP address of the next hop.
	IP string
	// LSPName contains the LSP name of the next hop.
	LSPName string
}

// snapshotNHDataLocked returns a defensive copy of the small NextHopGroups and
// NextHops tables while c.mu is held for reading, enforcing the same weight
// completeness and empty-NH omission checks as ToAFT.
func (c *aftCache) snapshotNHDataLocked() (*AFTData, error) {
	nhgs := make(map[uint64]*aftNextHopGroup, len(c.nextHopGroups))
	for id, rec := range c.nextHopGroups {
		if rec.data == nil {
			continue
		}
		if len(rec.data.NHIDs) != len(rec.data.NHWeights) {
			return nil, fmt.Errorf("missing weights for NHG %d: got %d NHIDs and %d weights", id, len(rec.data.NHIDs), len(rec.data.NHWeights))
		}
		var conds []*aftNextHopGroupConditional
		if len(rec.data.Conditionals) > 0 {
			conds = make([]*aftNextHopGroupConditional, 0, len(rec.data.Conditionals))
			for _, cd := range rec.data.Conditionals {
				conds = append(conds, &aftNextHopGroupConditional{
					NHGID: cd.NHGID,
					DSCP:  slices.Clone(cd.DSCP),
				})
			}
		}
		nhgs[id] = &aftNextHopGroup{
			NHIDs:        slices.Clone(rec.data.NHIDs),
			NHWeights:    maps.Clone(rec.data.NHWeights),
			Conditionals: conds,
		}
	}

	nhs := make(map[uint64]*aftNextHop, len(c.nextHops))
	for id, rec := range c.nextHops {
		if rec.data == nil {
			continue
		}
		// Match prior parseNH ErrNotExist behavior: omit next hops with no IP,
		// LSP, or interface.
		if rec.data.IP == "" && rec.data.LSPName == "" && rec.data.IntfName == "" {
			continue
		}
		cp := *rec.data
		nhs[id] = &cp
	}

	return &AFTData{
		NextHopGroups: nhgs,
		NextHops:      nhs,
	}, nil
}

// withView executes fn under c.mu.RLock so internal periodic hooks can inspect
// cached prefix maps without copying millions of entries. Callers must not
// mutate the supplied maps or retain references to them after fn returns.
func (c *aftCache) withView(fn func(v4, v6 map[string]prefixRecord) error) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return fn(c.prefixesV4, c.prefixesV6)
}

// ToAFT materializes an AFTData snapshot directly from the compact typed maps.
func (ss *AFTStreamSession) ToAFT(_ *testing.T, _ *ondatra.DUTDevice) (*AFTData, error) {
	c := ss.Cache
	c.mu.RLock()
	defer c.mu.RUnlock()

	prefixes := make(map[string]uint64, len(c.prefixesV4)+len(c.prefixesV6))
	for prefix, rec := range c.prefixesV4 {
		if !rec.hasNHG || !rec.hasStatePrefix {
			return nil, fmt.Errorf("missing required fields for IPv4 prefix %s (hasPrefix=%v, hasNHG=%v)", prefix, rec.hasStatePrefix, rec.hasNHG)
		}
		prefixes[prefix] = rec.nhgID
	}
	for prefix, rec := range c.prefixesV6 {
		if !rec.hasNHG || !rec.hasStatePrefix {
			return nil, fmt.Errorf("missing required fields for IPv6 prefix %s (hasPrefix=%v, hasNHG=%v)", prefix, rec.hasStatePrefix, rec.hasNHG)
		}
		prefixes[prefix] = rec.nhgID
	}

	nhData, err := c.snapshotNHDataLocked()
	if err != nil {
		return nil, err
	}
	nhData.Prefixes = prefixes
	return nhData, nil
}

// logMetadata sends cache metadata to the test log.
func (c *aftCache) logMetadata(t *testing.T, start time.Time, prefix string) {
	c.mu.RLock()
	leafCount := c.leafCount
	addCount := c.addCount
	updateCount := c.updateCount
	delCount := c.delCount
	shortPrefixCount := c.shortPrefixAtomicCount
	deepPrefixCount := c.deepPrefixAtomicCount
	c.mu.RUnlock()

	msg := fmt.Sprintf("%s After %v: %s:%d %s:%d %s:%d %s:%d ",
		prefix,
		time.Since(start).Truncate(time.Millisecond),
		metadata.LeafCount, leafCount,
		metadata.AddCount, addCount,
		metadata.UpdateCount, updateCount,
		metadata.DelCount, delCount,
	)
	t.Log(msg)
	if shortPrefixCount > 0 {
		t.Logf("%s WARNING: received %d atomic AFT update notification(s) without an entry-level prefix (gNMI spec Section 2.1.1 compliance warning)", prefix, shortPrefixCount)
	}
	if deepPrefixCount > 0 {
		t.Logf("%s WARNING: received %d atomic AFT update notification(s) with prefix scoped below the entry key (replaced whole entry per aftcache contract)", prefix, deepPrefixCount)
	}
}

func (a *AFTData) isCNHG(nhgID uint64) (bool, error) {
	// Assume we've already checked the nhgID exists.
	if len(a.NextHopGroups[nhgID].NHIDs) > 0 && len(a.NextHopGroups[nhgID].Conditionals) > 0 {
		return false, fmt.Errorf("the NHG has both NHs and conditionals. not clear if CNHG or leaf NHG")
	}
	if len(a.NextHopGroups[nhgID].Conditionals) > 0 {
		return true, nil
	}
	// If the NHG has no NHs and no conditionals, treat it as a leaf NHG.
	return false, nil
}

// resolveNHGCBF returns the possible next hops for a specific next-hop group
// ID and DSCP value.
func (a *AFTData) resolveNHGCBF(prefix string, nhgID uint64, dscp uint8) ([]*aftNextHop, error) {
	visited := map[uint64]bool{} // Track NHGs we've seen in case of circular references.
	for {
		if _, ok := a.NextHopGroups[nhgID]; !ok {
			return nil, fmt.Errorf("missing reference for prefix %s, NHG %d not found: %w", prefix, nhgID, ErrNotExist)
		}
		isCNHG, err := a.isCNHG(nhgID)
		if err != nil {
			return nil, fmt.Errorf("error in prefix %s, error reading NHG %d: %v", prefix, nhgID, err)
		}
		if !isCNHG {
			// This is a leaf, non-conditional NHG node. Terminate.
			break
		}
		// We look up each ID in visited and add all IDs to visited. This should always terminate.
		if _, ok := visited[nhgID]; ok {
			return nil, fmt.Errorf("circular reference for prefix %s, NHG %d already seen", prefix, nhgID)
		}
		visited[nhgID] = true
		match := false
		for _, c := range a.NextHopGroups[nhgID].Conditionals {
			for _, d := range c.DSCP {
				if d == dscp {
					if match {
						// We already matched a different conditional. Undefined behavior.
						return nil, fmt.Errorf("undefined behavior for prefix %s, multiple conditionals apply", prefix)
					}
					match = true
					nhgID = c.NHGID
					break
				}
			}
		}
		if !match {
			return nil, nil // No conditionals matched. Return empty NH slice (nil).
		}
	}
	nhIDs := a.NextHopGroups[nhgID].NHIDs
	nhs := make([]*aftNextHop, 0, len(nhIDs))
	for _, nhID := range nhIDs {
		nh, ok := a.NextHops[nhID]
		if !ok {
			return nil, fmt.Errorf("missing reference for prefix %s, NH %d not found, %w", prefix, nhID, ErrNotExist)
		}
		nhs = append(nhs, nh)
	}
	return nhs, nil
}

// elemAt indexes into the virtual concatenation of a followed by b without
// allocating a combined slice.
func elemAt(a, b []*gnmipb.PathElem, idx int) *gnmipb.PathElem {
	if idx < len(a) {
		return a[idx]
	}
	return b[idx-len(a)]
}

// findAFTInPath scans the virtual concatenation (a + b) to find "afts" and an
// optional network-instance name, returning (aftIdx, niName) or (-1, "") if
// not found.
func findAFTInPath(a, b []*gnmipb.PathElem) (int, string) {
	total := len(a) + len(b)
	var niName string
	for i := 0; i < total; i++ {
		e := elemAt(a, b, i)
		switch e.GetName() {
		case "network-instance":
			if k := e.GetKey(); k != nil {
				niName = k["name"]
			}
		case "afts":
			return i, niName
		}
	}
	return -1, niName
}

func (c *aftCache) matchesNI(niName, table string) bool {
	if table == "" {
		return c.matchesNI(niName, "ipv4-unicast") || c.matchesNI(niName, "next-hops")
	}
	wantNI := c.defaultNI
	if table == "next-hop-groups" || table == "next-hops" {
		wantNI = c.nextHopNI
	}
	return niName == "" || niName == "*" || wantNI == "" || niName == wantNI
}

func isAFTTable(table string) bool {
	switch table {
	case "ipv4-unicast", "ipv6-unicast", "next-hop-groups", "next-hops":
		return true
	default:
		return false
	}
}

func (c *aftCache) hasMatchingAFTUpdate(prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update) bool {
	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		aftIdx, niName := findAFTInPath(prefixElems, uElems)
		if aftIdx < 0 || len(prefixElems)+len(uElems) < aftIdx+2 || !c.matchesNI(niName, elemAt(prefixElems, uElems, aftIdx+1).GetName()) {
			continue
		}
		if isAFTTable(elemAt(prefixElems, uElems, aftIdx+1).GetName()) {
			return true
		}
	}
	return false
}

func (c *aftCache) addAFTNotification(n *gnmipb.SubscribeResponse) error {
	if n.GetSyncResponse() {
		return nil
	}

	update := n.GetUpdate()
	if update == nil {
		return fmt.Errorf("SubscribeResponse missing Update: %v", n)
	}

	ts := update.GetTimestamp()
	prefixElems := update.GetPrefix().GetElem()
	updates := update.GetUpdate()
	deletes := update.GetDelete()
	atomic := update.GetAtomic()
	if atomic && len(deletes) > 0 {
		return errors.New("atomic deletes unsupported")
	}

	if len(updates) > 0 {
		if atomic {
			return c.applyAtomicUpdates(prefixElems, updates, ts)
		}
		if c.hasMatchingAFTUpdate(prefixElems, updates) {
			return fmt.Errorf("%w: atomic AFT container requires atomic=true", errNonAtomicUpdate)
		}
	}
	if len(deletes) > 0 {
		c.applyDeletes(prefixElems, deletes, ts)
	}
	return nil
}

type aftEntryKey struct {
	table string
	key   string
}

func extractEntryKey(table string, entryElem *gnmipb.PathElem) string {
	switch table {
	case "ipv4-unicast", "ipv6-unicast":
		return entryElem.GetKey()["prefix"]
	case "next-hop-groups":
		return entryElem.GetKey()["id"]
	case "next-hops":
		return entryElem.GetKey()["index"]
	default:
		return ""
	}
}

func (c *aftCache) applyAtomicUpdates(prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update, ts int64) error {
	// Fast path: prefix already identifies the AFT table and entry key
	// (standard for atomic per-entry updates).
	if aftIdx, niName := findAFTInPath(prefixElems, nil); aftIdx >= 0 && len(prefixElems) >= aftIdx+3 {
		if !c.matchesNI(niName, prefixElems[aftIdx+1].GetName()) {
			return nil
		}
		table := prefixElems[aftIdx+1].GetName()
		if !isAFTTable(table) {
			return nil
		}
		key := extractEntryKey(table, prefixElems[aftIdx+2])
		if key == "" {
			return fmt.Errorf("atomic AFT update for %s missing entry key in prefix", table)
		}
		deepPrefix := len(prefixElems) > aftIdx+3
		return c.replaceEntry(table, key, prefixElems, updates, ts, deepPrefix, false)
	}

	// Short/empty-prefix atomic path: first scan without allocating to check
	// whether every update targets a single (table, key) entry (the common case
	// for senders that omit Notification.prefix).
	var firstTable, firstKey string
	allSameEntry := true
	hasMatchingAFT := false
	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		aftIdx, niName := findAFTInPath(prefixElems, uElems)
		if aftIdx < 0 || len(prefixElems)+len(uElems) < aftIdx+2 || !c.matchesNI(niName, elemAt(prefixElems, uElems, aftIdx+1).GetName()) {
			allSameEntry = false
			continue
		}
		table := elemAt(prefixElems, uElems, aftIdx+1).GetName()
		if !isAFTTable(table) {
			allSameEntry = false
			continue
		}
		hasMatchingAFT = true
		if len(prefixElems)+len(uElems) < aftIdx+3 {
			return fmt.Errorf("atomic AFT update for %s missing entry element", table)
		}
		key := extractEntryKey(table, elemAt(prefixElems, uElems, aftIdx+2))
		if key == "" {
			return fmt.Errorf("atomic AFT update for %s missing entry key", table)
		}
		if firstKey == "" {
			firstTable, firstKey = table, key
		} else if table != firstTable || key != firstKey {
			allSameEntry = false
		}
	}
	if !hasMatchingAFT {
		return nil
	}
	if allSameEntry {
		return c.replaceEntry(firstTable, firstKey, prefixElems, updates, ts, false, true)
	}

	// Multi-entry or mixed short-prefix fallback: group updates by (table, key)
	// in encounter order so every touched entry is replaced as a whole.
	grouped := make(map[aftEntryKey][]*gnmipb.Update)
	var order []aftEntryKey
	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		aftIdx, niName := findAFTInPath(prefixElems, uElems)
		if aftIdx < 0 || len(prefixElems)+len(uElems) < aftIdx+3 || !c.matchesNI(niName, elemAt(prefixElems, uElems, aftIdx+1).GetName()) {
			continue
		}
		table := elemAt(prefixElems, uElems, aftIdx+1).GetName()
		if !isAFTTable(table) {
			continue
		}
		key := extractEntryKey(table, elemAt(prefixElems, uElems, aftIdx+2))
		if key == "" {
			continue
		}
		ek := aftEntryKey{table: table, key: key}
		if _, exists := grouped[ek]; !exists {
			order = append(order, ek)
		}
		grouped[ek] = append(grouped[ek], u)
	}
	if len(order) == 0 {
		return nil
	}

	c.mu.Lock()
	c.shortPrefixAtomicCount++
	c.mu.Unlock()

	staleOnly := true
	for _, ek := range order {
		err := c.replaceEntry(ek.table, ek.key, prefixElems, grouped[ek], ts, false, false)
		if err != nil {
			if errors.Is(err, cache.ErrStale) {
				continue
			}
			return err
		}
		staleOnly = false
	}
	if staleOnly {
		return cache.ErrStale
	}
	return nil
}

func (c *aftCache) replaceEntry(table, key string, prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update, ts int64, deepPrefix, shortPrefix bool) error {
	switch table {
	case "ipv4-unicast":
		return c.replacePrefix(false, key, prefixElems, updates, ts, deepPrefix, shortPrefix)
	case "ipv6-unicast":
		return c.replacePrefix(true, key, prefixElems, updates, ts, deepPrefix, shortPrefix)
	case "next-hop-groups":
		return c.replaceNHG(key, prefixElems, updates, ts, deepPrefix, shortPrefix)
	case "next-hops":
		return c.replaceNH(key, prefixElems, updates, ts, deepPrefix, shortPrefix)
	default:
		return nil
	}
}

func (c *aftCache) replacePrefix(isV6 bool, prefix string, prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update, ts int64, deepPrefix, shortPrefix bool) error {
	var nhgID uint64
	var gotNHG bool
	var gotStatePrefix bool

	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		total := len(prefixElems) + len(uElems)
		if total < 2 {
			continue
		}
		if elemAt(prefixElems, uElems, total-2).GetName() != "state" {
			continue
		}
		last := elemAt(prefixElems, uElems, total-1).GetName()
		switch last {
		case "next-hop-group":
			nhgID = u.GetVal().GetUintVal()
			gotNHG = true
		case "prefix":
			if val := u.GetVal().GetStringVal(); val != prefix {
				return fmt.Errorf("prefix mismatch: key=%q state=%q", prefix, val)
			}
			gotStatePrefix = true
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if deepPrefix {
		c.deepPrefixAtomicCount++
	}
	if shortPrefix {
		c.shortPrefixAtomicCount++
	}
	m := c.prefixesV4
	if isV6 {
		m = c.prefixesV6
	}
	if old, ok := m[prefix]; ok {
		if ts < old.ts {
			return cache.ErrStale
		}
		if ts == old.ts && old.hasNHG == gotNHG && old.nhgID == nhgID && old.hasStatePrefix == gotStatePrefix {
			return cache.ErrStale
		}
	} else {
		c.leafCount++
		c.addCount++
	}
	m[prefix] = prefixRecord{nhgID: nhgID, ts: ts, hasNHG: gotNHG, hasStatePrefix: gotStatePrefix}
	if isV6 {
		if len(m) > c.peakV6 {
			c.peakV6 = len(m)
		}
	} else {
		if len(m) > c.peakV4 {
			c.peakV4 = len(m)
		}
	}
	c.updateCount += int64(len(updates))
	return nil
}

func (c *aftCache) replaceNHG(idStr string, prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update, ts int64, deepPrefix, shortPrefix bool) error {
	nhgID, err := strconv.ParseUint(idStr, 10, 64)
	if err != nil {
		return err
	}

	// Detect conditional next-hop-groups (unsupported per prior parseNHG
	// behavior).
	isConditional := false
	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		total := len(prefixElems) + len(uElems)
		for i := 0; i < total; i++ {
			if elemAt(prefixElems, uElems, i).GetName() == "condition" {
				isConditional = true
				break
			}
		}
		if isConditional {
			break
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if deepPrefix {
		c.deepPrefixAtomicCount++
	}
	if shortPrefix {
		c.shortPrefixAtomicCount++
	}

	oldRec, exists := c.nextHopGroups[nhgID]
	if exists && ts < oldRec.ts {
		return cache.ErrStale
	}
	if isConditional {
		if exists {
			delete(c.nextHopGroups, nhgID)
			c.leafCount--
			c.delCount++
		}
		return nil
	}

	nhg := &aftNextHopGroup{
		NHWeights: make(map[uint64]uint64),
	}
	// Per gNMI Section 2.1, update paths within a single Notification MUST be
	// unique; c.nhgSeen is a low-cost scratch guard against non-compliant
	// senders sending duplicate member index leaves.
	if c.nhgSeen == nil {
		c.nhgSeen = make(map[uint64]struct{})
	}
	defer clear(c.nhgSeen)

	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		total := len(prefixElems) + len(uElems)
		if total < 2 {
			continue
		}
		parent := elemAt(prefixElems, uElems, total-2).GetName()
		last := elemAt(prefixElems, uElems, total-1).GetName()
		if parent != "state" {
			continue
		}
		switch last {
		case "id":
			if gotID := u.GetVal().GetUintVal(); gotID != nhgID {
				return fmt.Errorf("NHG id mismatch between prefix (%d) and update (%d)", nhgID, gotID)
			}
		case "index":
			if total < 3 || elemAt(prefixElems, uElems, total-3).GetName() != "next-hop" {
				continue
			}
			id := u.GetVal().GetUintVal()
			if keyStr := elemAt(prefixElems, uElems, total-3).GetKey()["index"]; keyStr != "" {
				keyID, err := strconv.ParseUint(keyStr, 10, 64)
				if err != nil {
					return err
				}
				if keyID != id {
					return fmt.Errorf("NHG %d member index mismatch between path key (%d) and value (%d)", nhgID, keyID, id)
				}
			}
			if _, ok := c.nhgSeen[id]; !ok {
				c.nhgSeen[id] = struct{}{}
				nhg.NHIDs = append(nhg.NHIDs, id)
			}
		case "weight":
			// Locate enclosing next-hop[index=...] key element.
			var nhKeyStr string
			for i := total - 3; i >= 0; i-- {
				e := elemAt(prefixElems, uElems, i)
				if e.GetName() == "next-hop" {
					nhKeyStr = e.GetKey()["index"]
					break
				}
			}
			if nhKeyStr == "" {
				return fmt.Errorf("missing next-hop index key for weight in NHG %d", nhgID)
			}
			memberNHID, err := strconv.ParseUint(nhKeyStr, 10, 64)
			if err != nil {
				return err
			}
			nhg.NHWeights[memberNHID] = u.GetVal().GetUintVal()
		}
	}

	if !exists {
		c.leafCount++
		c.addCount++
	}
	c.nextHopGroups[nhgID] = nhgRecord{data: nhg, ts: ts}
	c.updateCount += int64(len(updates))
	return nil
}

func (c *aftCache) replaceNH(idxStr string, prefixElems []*gnmipb.PathElem, updates []*gnmipb.Update, ts int64, deepPrefix, shortPrefix bool) error {
	nhID, err := strconv.ParseUint(idxStr, 10, 64)
	if err != nil {
		return err
	}

	nh := &aftNextHop{}
	for _, u := range updates {
		uElems := u.GetPath().GetElem()
		total := len(prefixElems) + len(uElems)
		if total < 2 {
			continue
		}
		parent := elemAt(prefixElems, uElems, total-2).GetName()
		last := elemAt(prefixElems, uElems, total-1).GetName()
		if parent != "state" {
			continue
		}
		switch last {
		case "index":
			if gotID := u.GetVal().GetUintVal(); gotID != nhID {
				return fmt.Errorf("NH index mismatch between prefix (%d) and update (%d)", nhID, gotID)
			}
		case "ip-address":
			nh.IP = u.GetVal().GetStringVal()
		case "lsp-name":
			nh.LSPName = u.GetVal().GetStringVal()
		case "interface":
			if total >= 3 && elemAt(prefixElems, uElems, total-3).GetName() == "interface-ref" {
				nh.IntfName = u.GetVal().GetStringVal()
			}
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if deepPrefix {
		c.deepPrefixAtomicCount++
	}
	if shortPrefix {
		c.shortPrefixAtomicCount++
	}

	oldRec, exists := c.nextHops[nhID]
	if exists && ts < oldRec.ts {
		return cache.ErrStale
	}

	if !exists {
		c.leafCount++
		c.addCount++
	}
	c.nextHops[nhID] = nhRecord{data: nh, ts: ts}
	c.updateCount += int64(len(updates))
	return nil
}

func shouldDelete(existingTS, delTS int64) bool {
	return existingTS <= delTS
}

func deleteOlder[K comparable, V any](m map[K]V, ts int64, tsOf func(V) int64) int64 {
	var deleted int64
	for k, v := range m {
		if shouldDelete(tsOf(v), ts) {
			delete(m, k)
			deleted++
		}
	}
	return deleted
}

func deleteOne[K comparable, V any](m map[K]V, key K, ts int64, tsOf func(V) int64) int64 {
	if v, ok := m[key]; ok && shouldDelete(tsOf(v), ts) {
		delete(m, key)
		return 1
	}
	return 0
}

func prefixRecordTS(r prefixRecord) int64 { return r.ts }
func nhgRecordTS(r nhgRecord) int64       { return r.ts }
func nhRecordTS(r nhRecord) int64         { return r.ts }

// compactPrefixMap reclaims Go map bucket memory after mass deletions
// (golang/go#20135), both when a map empties completely and when a large table
// shrinks by >= 8x (real routers retain a handful of connected/local routes
// even after full BGP withdrawal).
func compactPrefixMap(m map[string]prefixRecord, peak *int) map[string]prefixRecord {
	if len(m) == 0 {
		if *peak > 0 {
			*peak = 0
			return make(map[string]prefixRecord)
		}
		return m
	}
	if *peak >= mapCompactMinPeak && len(m) <= *peak/8 {
		*peak = len(m)
		// maps.Clone keeps the source capacity; copy into a right-sized map so
		// the old buckets can be freed.
		n := make(map[string]prefixRecord, len(m))
		for k, v := range m {
			n[k] = v
		}
		return n
	}
	return m
}

func isAFTAncestorDelete(prefixElems, dElems []*gnmipb.PathElem, defaultNI string) bool {
	total := len(prefixElems) + len(dElems)
	if total == 0 {
		return true
	}
	if elemAt(prefixElems, dElems, 0).GetName() != "network-instances" {
		return false
	}
	if total == 1 {
		return true
	}
	if total == 2 {
		e := elemAt(prefixElems, dElems, 1)
		if e.GetName() != "network-instance" {
			return false
		}
		niName := e.GetKey()["name"]
		return niName == "" || niName == "*" || defaultNI == "" || niName == defaultNI
	}
	return false
}

func (c *aftCache) recordDeletesLocked(n int64) {
	c.leafCount -= n
	c.delCount += n
}

func (c *aftCache) applyDeletes(prefixElems []*gnmipb.PathElem, deletes []*gnmipb.Path, ts int64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var deletedV4, deletedV6 bool
	for _, d := range deletes {
		dElems := d.GetElem()
		aftIdx, niName := findAFTInPath(prefixElems, dElems)
		if aftIdx < 0 {
			if isAFTAncestorDelete(prefixElems, dElems, c.defaultNI) || isAFTAncestorDelete(prefixElems, dElems, c.nextHopNI) {
				c.updateCount++
				c.deleteAllMatchingLocked(ts, niName)
			}
			continue
		}
		total := len(prefixElems) + len(dElems)
		var table string
		if total > aftIdx+1 {
			table = elemAt(prefixElems, dElems, aftIdx+1).GetName()
		}
		if !c.matchesNI(niName, table) {
			continue
		}
		c.updateCount++

		// Subtree delete of entire afts container.
		if total == aftIdx+1 {
			c.deleteAllMatchingLocked(ts, niName)
			continue
		}

		// Per gNMI spec Section 2.1.1, any delete at or below an atomic entry
		// key removes the entire entry; table-level and wildcard deletes remove
		// all matching entries in that table.
		isTableDelete := func(entryElem, keyName string) (string, bool, bool) {
			if total == aftIdx+2 {
				return "", true, true
			}
			e := elemAt(prefixElems, dElems, aftIdx+2)
			if e.GetName() != entryElem {
				return "", false, false
			}
			key := e.GetKey()[keyName]
			if key == "" || key == "*" {
				return "", total == aftIdx+3, true
			}
			return key, false, true
		}

		switch table {
		case "ipv4-unicast":
			key, wholeTable, ok := isTableDelete("ipv4-entry", "prefix")
			if !ok {
				continue
			}
			var n int64
			if wholeTable {
				n = deleteOlder(c.prefixesV4, ts, prefixRecordTS)
			} else if key != "" {
				n = deleteOne(c.prefixesV4, key, ts, prefixRecordTS)
			}
			if n > 0 {
				c.recordDeletesLocked(n)
				deletedV4 = true
			}

		case "ipv6-unicast":
			key, wholeTable, ok := isTableDelete("ipv6-entry", "prefix")
			if !ok {
				continue
			}
			var n int64
			if wholeTable {
				n = deleteOlder(c.prefixesV6, ts, prefixRecordTS)
			} else if key != "" {
				n = deleteOne(c.prefixesV6, key, ts, prefixRecordTS)
			}
			if n > 0 {
				c.recordDeletesLocked(n)
				deletedV6 = true
			}

		case "next-hop-groups":
			key, wholeTable, ok := isTableDelete("next-hop-group", "id")
			if !ok {
				continue
			}
			var n int64
			if wholeTable {
				n = deleteOlder(c.nextHopGroups, ts, nhgRecordTS)
			} else if key != "" {
				nhgID, err := strconv.ParseUint(key, 10, 64)
				if err != nil {
					continue
				}
				n = deleteOne(c.nextHopGroups, nhgID, ts, nhgRecordTS)
			}
			if n > 0 {
				c.recordDeletesLocked(n)
				if len(c.nextHopGroups) == 0 {
					c.nextHopGroups = make(map[uint64]nhgRecord)
				}
			}

		case "next-hops":
			key, wholeTable, ok := isTableDelete("next-hop", "index")
			if !ok {
				continue
			}
			var n int64
			if wholeTable {
				n = deleteOlder(c.nextHops, ts, nhRecordTS)
			} else if key != "" {
				nhID, err := strconv.ParseUint(key, 10, 64)
				if err != nil {
					continue
				}
				n = deleteOne(c.nextHops, nhID, ts, nhRecordTS)
			}
			if n > 0 {
				c.recordDeletesLocked(n)
				if len(c.nextHops) == 0 {
					c.nextHops = make(map[uint64]nhRecord)
				}
			}
		}
	}

	if deletedV4 {
		c.prefixesV4 = compactPrefixMap(c.prefixesV4, &c.peakV4)
	}
	if deletedV6 {
		c.prefixesV6 = compactPrefixMap(c.prefixesV6, &c.peakV6)
	}
}

func deleteOlderForNI[K comparable, V any](m map[K]V, ts int64, tsOf func(V) int64, matches bool) int64 {
	if !matches {
		return 0
	}
	return deleteOlder(m, ts, tsOf)
}

func (c *aftCache) deleteAllMatchingLocked(ts int64, niName string) {
	if n := deleteOlderForNI(c.prefixesV4, ts, prefixRecordTS, c.matchesNI(niName, "ipv4-unicast")); n > 0 {
		c.recordDeletesLocked(n)
		c.prefixesV4 = compactPrefixMap(c.prefixesV4, &c.peakV4)
	}
	if n := deleteOlderForNI(c.prefixesV6, ts, prefixRecordTS, c.matchesNI(niName, "ipv6-unicast")); n > 0 {
		c.recordDeletesLocked(n)
		c.prefixesV6 = compactPrefixMap(c.prefixesV6, &c.peakV6)
	}
	if n := deleteOlderForNI(c.nextHopGroups, ts, nhgRecordTS, c.matchesNI(niName, "next-hop-groups")); n > 0 {
		c.recordDeletesLocked(n)
		if len(c.nextHopGroups) == 0 {
			c.nextHopGroups = make(map[uint64]nhgRecord)
		}
	}
	if n := deleteOlderForNI(c.nextHops, ts, nhRecordTS, c.matchesNI(niName, "next-hops")); n > 0 {
		c.recordDeletesLocked(n)
		if len(c.nextHops) == 0 {
			c.nextHops = make(map[uint64]nhRecord)
		}
	}
}

func newAFTCache(target, defaultNI string) *aftCache {
	return &aftCache{
		target:        target,
		defaultNI:     defaultNI,
		nextHopNI:     defaultNI,
		prefixesV4:    make(map[string]prefixRecord),
		prefixesV6:    make(map[string]prefixRecord),
		nextHopGroups: make(map[uint64]nhgRecord),
		nextHops:      make(map[uint64]nhRecord),
		nhgSeen:       make(map[uint64]struct{}),
	}
}

type aftSubscriptionResponse struct {
	notification *gnmipb.SubscribeResponse
	err          error
}

// aftSubscribe subscribes to a gNMI client and creates a channel to read from the subscription
// stream asynchronously.
// TODO: Split out the watching logic into a blocking function.
// This is somewhat bad practice. I was surprised that this function spawned a goroutine.
// Functions should not return if they spawn goroutines. (Assume the caller will cancel the context
// on return.)
func aftSubscribe(ctx context.Context, t *testing.T, c gnmipb.GNMIClient, dut *ondatra.DUTDevice, subscriptionPaths map[string][]string) <-chan *aftSubscriptionResponse {
	sub, err := c.Subscribe(ctx)
	if err != nil {
		t.Fatalf("error in Subscribe(): %v", err)
	}
	req, err := checkForRoutesRequest(dut, subscriptionPaths)
	if err != nil {
		t.Fatalf("error preparing subscribe request: %v", err)
	}
	t.Logf("Sending subscribe request: %v", req)
	if err := sub.Send(req); err != nil {
		t.Fatalf("error sending subscribe request %v: %v", req, err)
	}

	buffer := make(chan *aftSubscriptionResponse, aftBufferSize)
	// Don't need to close the buffer channel. We don't need that signal, the stream stopping logic is with the consumer.
	go func() {
		for {
			n, err := sub.Recv()
			resp := &aftSubscriptionResponse{n, err}
			select {
			case buffer <- resp:
			case <-ctx.Done():
				// Context cancellation also makes sub.Recv() return an error. We rely on the out channel's
				// buffer filling up or random chance (select picks a random available case) to hit
				// <-ctx.Done() and return.
				return
			}
		}
	}()
	return buffer
}

// AFTStreamSession represents a single gNMI AFT streaming session and cached AFT state. It contains
// a subscription that can be used across multiple calls to ListenUntil().
type AFTStreamSession struct {
	buffer            <-chan *aftSubscriptionResponse
	Cache             *aftCache
	start             time.Time
	notifications     []*gnmipb.SubscribeResponse
	missingPrefixes   []string
	failingNHPrefixes []string
	debugMode         bool
}

func (ss *AFTStreamSession) sessionPrefix() string {
	return fmt.Sprintf("[%s-%d]", ss.Cache.target, ss.start.UnixNano())
}

// NewAFTStreamSession constructs an AFTStreamSession. It subscribes to a given gNMI client.
func NewAFTStreamSession(ctx context.Context, t *testing.T, c gnmipb.GNMIClient, dut *ondatra.DUTDevice) *AFTStreamSession {
	defaultNetworkInstance := deviations.DefaultNetworkInstance(dut)
	return NewAFTStreamSessionForNetworkInstances(ctx, t, c, dut, defaultNetworkInstance, defaultNetworkInstance)
}

// NewAFTStreamSessionForNetworkInstances constructs an AFT stream session for
// route entries in routeNetworkInstance and next-hop-group/next-hop objects in
// nextHopNetworkInstance.
func NewAFTStreamSessionForNetworkInstances(ctx context.Context, t *testing.T, c gnmipb.GNMIClient, dut *ondatra.DUTDevice, routeNetworkInstance, nextHopNetworkInstance string) *AFTStreamSession {
	subscriptionPaths := subscriptionPathsForNetworkInstances(routeNetworkInstance, nextHopNetworkInstance)
	cache := newAFTCache(dut.Name(), routeNetworkInstance)
	cache.nextHopNI = nextHopNetworkInstance
	return &AFTStreamSession{
		buffer:        aftSubscribe(ctx, t, c, dut, subscriptionPaths),
		Cache:         cache,
		notifications: []*gnmipb.SubscribeResponse{},
		debugMode:     false,
	}
}

// WithDebug enables the storage of all gNMI notifications for debugging purposes.
// Warning: This will significantly increase memory usage.
func (ss *AFTStreamSession) WithDebug() *AFTStreamSession {
	ss.debugMode = true
	return ss
}

// NotificationHook is a function that will be called when each notification is received, before updating the AFT cache.
type NotificationHook struct {
	// Description is a human readable description of the hook.
	Description string
	// NotificationFunc is the function that will be called when each notification is received.
	NotificationFunc func(c *aftCache, n *gnmipb.SubscribeResponse) error
}

// PeriodicHook is a function that will be called on a regular interval with the current AFT cache.
type PeriodicHook struct {
	Description  string
	PeriodicFunc func(ss *AFTStreamSession) (bool, error)
}

// loggingPeriodicHook prints AFT stats to the log on a regular interval during an AFT stream.
func loggingPeriodicHook(t *testing.T, start time.Time) PeriodicHook {
	return PeriodicHook{
		Description: "Log stream stats",
		PeriodicFunc: func(ss *AFTStreamSession) (bool, error) {
			ss.Cache.logMetadata(t, start, ss.sessionPrefix())
			return false, nil
		},
	}
}

func (ss *AFTStreamSession) loggingFinal(t *testing.T) {
	prefix := ss.sessionPrefix()
	ss.Cache.logMetadata(t, ss.start, prefix)
	t.Logf("%s After %v: Finished streaming.", prefix, time.Since(ss.start).Truncate(time.Millisecond))
	if len(ss.missingPrefixes) > 0 {
		filename, err := writeMissingPrefixes(t, ss.missingPrefixes, ss.Cache.target, ss.start)
		if err != nil {
			t.Errorf("%s error writing missing prefixes: %v", prefix, err)
		} else {
			t.Logf("%s Wrote missing prefixes to %s", prefix, filename)
		}
	}
	if len(ss.failingNHPrefixes) > 0 {
		filename, err := writeFailingNHPrefixes(t, ss.failingNHPrefixes, ss.Cache.target, ss.start)
		if err != nil {
			t.Errorf("%s error writing failing NH prefixes: %v", prefix, err)
		} else {
			t.Logf("%s Wrote failing NH prefixes to %s", prefix, filename)
		}
	}
	if len(ss.notifications) > 0 {
		filename, err := writeNotifications(t, ss.notifications, ss.Cache.target, ss.start)
		if err != nil {
			t.Errorf("%s error writing notifications: %v", prefix, err)
		} else {
			t.Logf("%s Wrote all received notifications to %s", prefix, filename)
		}
	}
	clear(ss.missingPrefixes)
	ss.missingPrefixes = nil
	clear(ss.failingNHPrefixes)
	ss.failingNHPrefixes = nil
	ss.notifications = nil
}

// ListenUntil updates AFT with notifications from a gNMI client in streaming mode, and stops
// listening based on the stoppingCondition hook.
func (ss *AFTStreamSession) ListenUntil(ctx context.Context, t *testing.T, timeout time.Duration, stoppingCondition PeriodicHook) {
	t.Helper()
	ss.ListenUntilPreUpdateHook(ctx, t, timeout, nil, stoppingCondition)
}

// ListenUntilPreUpdateHook updates AFT with notifications from a gNMI client in streaming mode,
// and stops listening based on the stoppingCondition hook. It also runs the preUpdateHooks before updating the AFT cache.
func (ss *AFTStreamSession) ListenUntilPreUpdateHook(ctx context.Context, t *testing.T, timeout time.Duration, preUpdateHooks []NotificationHook, stoppingCondition PeriodicHook) {
	t.Helper()
	ss.start = time.Now()
	defer ss.loggingFinal(t) // Print stats one more time before exiting even in case of fatal error.
	phs := []PeriodicHook{loggingPeriodicHook(t, ss.start), stoppingCondition}
	ss.listenUntil(ctx, t, timeout, preUpdateHooks, phs)
}

func (ss *AFTStreamSession) listenUntil(ctx context.Context, t *testing.T, timeout time.Duration, preUpdateHooks []NotificationHook, periodicHooks []PeriodicHook) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	periodicTicker := time.NewTicker(periodicInterval)
	defer periodicTicker.Stop()
	for {
		select {
		case resp := <-ss.buffer:
			if resp.err != nil {
				// Context cancellation can hit this code path from the stream sending a context cancellation error.
				t.Fatalf("error from gNMI stream: %v", resp.err)
			}
			// Only store notifications if debug mode is enabled.
			if ss.debugMode {
				ss.notifications = append(ss.notifications, resp.notification)
			}
			for _, hook := range preUpdateHooks {
				err := hook.NotificationFunc(ss.Cache, resp.notification)
				if err != nil {
					t.Fatalf("error in notificationHook %q: %v", hook.Description, err)
				}
			}
			err := ss.Cache.addAFTNotification(resp.notification)
			switch {
			case errors.Is(err, cache.ErrStale):
				continue
			case err != nil:
				t.Fatalf("error updating AFT cache with response %v: %v", resp.notification, err)
			}
		case <-periodicTicker.C:
			s := time.Now()
			for _, hook := range periodicHooks {
				done, err := hook.PeriodicFunc(ss)
				if err != nil {
					t.Fatalf("error in PeriodicHook %q: %v", hook.Description, err)
				}
				if done {
					return
				}
			}
			d := time.Since(s)
			if d > periodicDeadline {
				// If periodic hooks take too long, we can't guarantee we can catch up on processing
				// notifications and the test may slow down artificially. The periodic hooks should be
				// optimized or the parameters (periodicInterval, periodicDeadline) should be tuned.
				t.Fatalf("periodic hooks took %v, exceeding deadline of %v", d.Truncate(time.Millisecond), periodicDeadline)
			}
		case <-ctx.Done():
			t.Fatalf("context cancelled: %v", ctx.Err())
			return
		}
	}
}

// DeletionStoppingCondition returns a PeriodicHook which can be used to check if all given prefixes have been deleted.
func DeletionStoppingCondition(t *testing.T, _ *ondatra.DUTDevice, wantDeletePrefixes map[string]bool) PeriodicHook {
	return PeriodicHook{
		Description: "Route delete stopping condition",
		PeriodicFunc: func(ss *AFTStreamSession) (bool, error) {
			prefix := ss.sessionPrefix()
			nRem := 0
			if err := ss.Cache.withView(func(v4, v6 map[string]prefixRecord) error {
				if len(wantDeletePrefixes) < len(v4)+len(v6) {
					for p := range wantDeletePrefixes {
						if strings.Contains(p, ":") {
							if _, ok := v6[p]; ok {
								nRem++
							}
						} else if _, ok := v4[p]; ok {
							nRem++
						}
					}
					return nil
				}
				for p := range v4 {
					if _, ok := wantDeletePrefixes[p]; ok {
						nRem++
					}
				}
				for p := range v6 {
					if _, ok := wantDeletePrefixes[p]; ok {
						nRem++
					}
				}
				return nil
			}); err != nil {
				return false, err
			}
			t.Logf("%s Got %d deleted prefixes out of %d wanted prefixes to delete so far.", prefix, len(wantDeletePrefixes)-nRem, len(wantDeletePrefixes))
			if nRem > 0 {
				return false, nil
			}
			t.Logf("%s Finished checking for deleted routes: %s", prefix, time.Now().String())
			return true, nil
		},
	}
}

// InitialSyncStoppingCondition returns a PeriodicHook which can be used to check if all wanted prefixes have been received with given next hop IP addresses.
func InitialSyncStoppingCondition(t *testing.T, _ *ondatra.DUTDevice, wantPrefixes, wantIPV4NHs, wantIPV6NHs map[string]bool) PeriodicHook {
	var (
		nhFailMu    sync.Mutex
		nhFailCount = make(map[*AFTStreamSession]int)
	)
	const nhFailLimit = 20
	const maxSamplePrefixes = 10
	return PeriodicHook{
		Description: "Initial sync stopping condition",
		PeriodicFunc: func(ss *AFTStreamSession) (bool, error) {
			prefix := ss.sessionPrefix()
			start := time.Now()
			nPrefixes := len(wantPrefixes)

			var (
				nGot           int
				nCorrect       int
				diffs          map[string]int
				checkPrefixDur time.Duration
				checkNHDur     time.Duration
			)

			// Inspect prefixes and next hops under a single read lock without
			// cloning the 2M-3M prefix map; release the lock before logging.
			if err := ss.Cache.withView(func(v4, v6 map[string]prefixRecord) error {
				checkPrefixStart := time.Now()
				clear(ss.missingPrefixes)
				ss.missingPrefixes = ss.missingPrefixes[:0]
				for p := range wantPrefixes {
					var (
						rec prefixRecord
						ok  bool
					)
					if strings.Contains(p, ":") {
						rec, ok = v6[p]
					} else {
						rec, ok = v4[p]
					}
					if ok {
						if !rec.hasNHG || !rec.hasStatePrefix {
							return fmt.Errorf("missing required fields for prefix %s (hasPrefix=%v, hasNHG=%v)", p, rec.hasStatePrefix, rec.hasNHG)
						}
						nGot++
					} else {
						ss.missingPrefixes = append(ss.missingPrefixes, p)
					}
				}
				checkPrefixDur = time.Since(checkPrefixStart)
				if nGot < nPrefixes {
					return nil
				}
				// All prefixes are present; release the diagnostic slice.
				clear(ss.missingPrefixes)
				ss.missingPrefixes = nil

				// Snapshot only the small NHG/NH tables (reusing exact ToAFT
				// validation and resolveNHGCBF logic).
				nhData, err := ss.Cache.snapshotNHDataLocked()
				if err != nil {
					return err
				}

				checkNHStart := time.Now()
				diffs = make(map[string]int)
				clear(ss.failingNHPrefixes)
				ss.failingNHPrefixes = ss.failingNHPrefixes[:0]
				type nhgEvalKey struct {
					nhgID  uint64
					isIPv6 bool
				}
				nhgDiffMemo := make(map[nhgEvalKey]string, len(nhData.NextHopGroups)*2)

				for p := range wantPrefixes {
					isV6 := strings.Contains(p, ":")
					var nhgID uint64
					if isV6 {
						nhgID = v6[p].nhgID
					} else {
						nhgID = v4[p].nhgID
					}
					key := nhgEvalKey{nhgID: nhgID, isIPv6: isV6}
					diff, cached := nhgDiffMemo[key]
					if !cached {
						resolved, err := nhData.resolveNHGCBF(p, nhgID, 0)
						got := map[string]bool{}
						switch {
						// Skip the check if NH is not found, retry on next periodic hook. Report missing NHs after timeout.
						case errors.Is(err, ErrNotExist):
						case err != nil:
							return fmt.Errorf("error resolving next hops for prefix %v: %w", p, err)
						default:
							for _, r := range resolved {
								got[r.IP] = true
							}
						}
						want := wantIPV4NHs
						if isV6 {
							want = wantIPV6NHs
						}
						diff = cmp.Diff(want, got)
						nhgDiffMemo[key] = diff
					}
					if diff == "" {
						nCorrect++
						continue
					}
					ss.failingNHPrefixes = append(ss.failingNHPrefixes, p)
					diffs[diff]++
				}
				checkNHDur = time.Since(checkNHStart)
				if nCorrect == nPrefixes {
					clear(ss.failingNHPrefixes)
					ss.failingNHPrefixes = nil
				}
				return nil
			}); err != nil {
				return false, err
			}

			t.Logf("%s Got %d out of %d wanted prefixes so far.", prefix, nGot, nPrefixes)
			t.Logf("%s InitialSyncStoppingCondition: Stage: Check Prefixes took %.2f seconds", prefix, checkPrefixDur.Seconds())
			if nGot < nPrefixes {
				t.Logf("%s %d missing prefixes", prefix, len(ss.missingPrefixes))
				for _, p := range ss.missingPrefixes[:min(maxSamplePrefixes, len(ss.missingPrefixes))] {
					t.Logf("%s Example missing prefix: %s", prefix, p)
				}
				return false, nil
			}

			for k, v := range diffs {
				t.Logf("%s %d mismatches of (-want +got):\n%s", prefix, v, k)
			}
			t.Logf("%s Got %d of %d correct NH so far.", prefix, nCorrect, nPrefixes)
			t.Logf("%s InitialSyncStoppingCondition: Stage: Check Next Hops took %.2f seconds", prefix, checkNHDur.Seconds())
			if nCorrect != nPrefixes {
				nhFailMu.Lock()
				nhFailCount[ss]++
				tries := nhFailCount[ss]
				nhFailMu.Unlock()
				if tries >= nhFailLimit {
					return false, fmt.Errorf("after %d tries, next hop validation still fails", nhFailLimit)
				}
				t.Logf("%s %d prefixes with failing next hop validation", prefix, len(ss.failingNHPrefixes))
				for _, p := range ss.failingNHPrefixes[:min(maxSamplePrefixes, len(ss.failingNHPrefixes))] {
					t.Logf("%s Example prefix with failing next hop validation: %s", prefix, p)
				}
				return false, nil
			}
			t.Logf("%s Initial sync stopping condition took %.2f sec", prefix, time.Since(start).Seconds())
			return true, nil
		},
	}
}

// AssertNextHopCount returns a PeriodicHook which can be used to check if all the given prefixes
// resolve to the expected number of next hops.
func AssertNextHopCount(t *testing.T, _ *ondatra.DUTDevice, wantPrefixes map[string]bool, wantNHCount int) PeriodicHook {
	return PeriodicHook{
		Description: "Assert next hop count",
		PeriodicFunc: func(ss *AFTStreamSession) (bool, error) {
			prefix := ss.sessionPrefix()
			nPrefixes := len(wantPrefixes)
			var (
				nGot           int
				nCorrect       int
				checkPrefixDur time.Duration
				checkNHDur     time.Duration
				mismatchPrefix string
				mismatchCount  int
			)

			if err := ss.Cache.withView(func(v4, v6 map[string]prefixRecord) error {
				checkPrefixStart := time.Now()
				for p := range wantPrefixes {
					var (
						rec prefixRecord
						ok  bool
					)
					if strings.Contains(p, ":") {
						rec, ok = v6[p]
					} else {
						rec, ok = v4[p]
					}
					if ok {
						if !rec.hasNHG || !rec.hasStatePrefix {
							return fmt.Errorf("missing required fields for prefix %s (hasPrefix=%v, hasNHG=%v)", p, rec.hasStatePrefix, rec.hasNHG)
						}
						nGot++
					}
				}
				checkPrefixDur = time.Since(checkPrefixStart)
				if nGot < nPrefixes {
					return nil
				}

				nhData, err := ss.Cache.snapshotNHDataLocked()
				if err != nil {
					return err
				}

				checkNHStart := time.Now()
				type nhCountResult struct {
					missing bool
					count   int
				}
				nhCountMemo := make(map[uint64]nhCountResult, len(nhData.NextHopGroups))
				for p := range wantPrefixes {
					var nhgID uint64
					if strings.Contains(p, ":") {
						nhgID = v6[p].nhgID
					} else {
						nhgID = v4[p].nhgID
					}
					res, cached := nhCountMemo[nhgID]
					if !cached {
						resolved, err := nhData.resolveNHGCBF(p, nhgID, 0)
						switch {
						case errors.Is(err, ErrNotExist):
							res = nhCountResult{missing: true}
						case err != nil:
							return fmt.Errorf("error resolving next hops for prefix %v: %w", p, err)
						default:
							res = nhCountResult{count: len(resolved)}
						}
						nhCountMemo[nhgID] = res
					}
					if res.missing {
						continue
					}
					if res.count != wantNHCount {
						mismatchPrefix = p
						mismatchCount = res.count
						checkNHDur = time.Since(checkNHStart)
						return nil
					}
					nCorrect++
				}
				checkNHDur = time.Since(checkNHStart)
				return nil
			}); err != nil {
				return false, err
			}

			t.Logf("%s Got %d out of %d wanted prefixes so far.", prefix, nGot, nPrefixes)
			t.Logf("%s AssertNextHopCount: Stage: Check Prefixes took %.2f seconds", prefix, checkPrefixDur.Seconds())
			if nGot < nPrefixes {
				return false, nil
			}
			defer func() {
				t.Logf("verified %d of %d prefixes in AssertNextHopCount.", nCorrect, len(wantPrefixes))
			}()
			defer func() {
				t.Logf("%s AssertNextHopCount: Stage: Check Next Hops took %.2f seconds", prefix, checkNHDur.Seconds())
			}()
			if mismatchPrefix != "" {
				t.Logf("prefix %s has %d next hops, want %d", mismatchPrefix, mismatchCount, wantNHCount)
				return false, nil
			}
			if nCorrect != nPrefixes {
				return false, nil
			}
			return true, nil
		},
	}
}

// VerifyAtomicFlagHook returns a NotificationHook which verifies that the atomic flag is set to true.
func VerifyAtomicFlagHook(t *testing.T) NotificationHook {
	t.Helper()
	return NotificationHook{
		Description: "Atomic update hook",
		NotificationFunc: func(c *aftCache, n *gnmipb.SubscribeResponse) error {
			if n.GetUpdate() == nil {
				return nil
			}
			atomicFlag := n.GetUpdate().GetAtomic()
			if n.GetUpdate().GetDelete() != nil {
				if atomicFlag {
					return fmt.Errorf("atomic flag is set to true for delete operation. Notification: %v", n.GetUpdate())
				}
				return nil
			}
			if !atomicFlag {
				return fmt.Errorf("atomic flag is not set to true. Notification: %v", n.GetUpdate())
			}
			return nil
		},
	}
}

func checkForRoutesRequest(dut *ondatra.DUTDevice, subscriptionPaths map[string][]string) (*gnmipb.SubscribeRequest, error) {
	subReq := &gnmipb.SubscribeRequest_Subscribe{
		Subscribe: &gnmipb.SubscriptionList{
			Mode:     gnmipb.SubscriptionList_STREAM,
			Prefix:   &gnmipb.Path{Origin: "openconfig", Target: dut.Name()},
			Encoding: gnmipb.Encoding_PROTO,
		},
	}
	for _, paths := range subscriptionPaths {
		for _, p := range paths {
			pp, err := ygot.StringToPath(p, ygot.StructuredPath)
			if err != nil {
				return nil, fmt.Errorf("failed to parse path: %v", err)
			}
			subReq.Subscribe.Subscription = append(subReq.Subscribe.Subscription, &gnmipb.Subscription{Path: pp, Mode: gnmipb.SubscriptionMode_ON_CHANGE})
		}
	}
	return &gnmipb.SubscribeRequest{Request: subReq}, nil
}

// getTestLogPath returns a path to a file in a directory suitable for test logs.
// If running under Bazel, it uses the undeclared outputs directory.
// Otherwise, it uses the test's temporary directory.
func getTestLogPath(t *testing.T, filename string) string {
	if outDir := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR"); outDir != "" {
		return filepath.Join(outDir, filename)
	}
	return filepath.Join(t.TempDir(), filename)
}

func writeMissingPrefixes(t *testing.T, missingPrefixes []string, target string, startTime time.Time) (string, error) {
	path := getTestLogPath(t, fmt.Sprintf("%s_%d_%s", target, startTime.UnixNano(), missingPrefixesFile))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, p := range missingPrefixes {
		if _, err := fmt.Fprintln(f, p); err != nil {
			return "", err
		}
	}
	return path, nil
}

func writeFailingNHPrefixes(t *testing.T, failingNHPrefixes []string, target string, startTime time.Time) (string, error) {
	path := getTestLogPath(t, fmt.Sprintf("%s_%d_%s", target, startTime.UnixNano(), failingNHPrefixesFile))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, p := range failingNHPrefixes {
		if _, err := fmt.Fprintln(f, p); err != nil {
			return "", err
		}
	}
	return path, nil
}

func writeNotifications(t *testing.T, notifications []*gnmipb.SubscribeResponse, target string, startTime time.Time) (string, error) {
	path := getTestLogPath(t, fmt.Sprintf("%s_%d_%s", target, startTime.UnixNano(), notificationsFile))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, n := range notifications {
		if _, err := fmt.Fprintln(f, n.String()); err != nil {
			return "", err
		}
	}
	return path, nil
}

// Notifications return the AFT stream notifications.
func (ss *AFTStreamSession) Notifications() []*gnmipb.SubscribeResponse {
	return ss.notifications
}

// notificationMatch tracks whether the expected update/delete notifications have been observed in the gNMI stream.
type notificationMatch struct {
	updateFound bool
	deleteFound bool
}

// NotificationExpectation defines prefixes that should appear as UPDATE and/or DELETE notifications in the gNMI stream.
type NotificationExpectation struct {
	AddPrefix        string
	DeletePrefix     string
	NotificationWait time.Duration
}

// WaitForNotification returns a PeriodicHook that waits for the expected update
// and/or delete notifications specified in NotificationExpectation. The hook
// completes successfully once all requested notifications are observed.
func WaitForNotification(t *testing.T, cfg NotificationExpectation) PeriodicHook {
	t.Helper()
	start := time.Now()
	return PeriodicHook{
		Description: "Wait for notification",
		PeriodicFunc: func(ss *AFTStreamSession) (bool, error) {
			match := notificationMatch{
				updateFound: cfg.AddPrefix == "",
				deleteFound: cfg.DeletePrefix == "",
			}
			for _, resp := range ss.Notifications() {
				update := resp.GetUpdate()
				if update == nil {
					// Ignore SubscribeResponse messages that do not contain an Update,
					// such as SyncResponse.
					continue
				}
				if !match.updateFound && hasUpdateNotification(update, cfg.AddPrefix) {
					match.updateFound = true
				}
				if !match.deleteFound && hasDeleteNotification(update, cfg.DeletePrefix) {
					match.deleteFound = true
				}
				if match.updateFound && match.deleteFound {
					return true, nil
				}
			}
			if time.Since(start) > cfg.NotificationWait {
				return false, fmt.Errorf("timed out waiting for update(%q) delete(%q)", cfg.AddPrefix, cfg.DeletePrefix)
			}
			return false, nil
		},
	}
}

// pathHasPrefixKey returns true if path contains the supplied route-prefix key.
func pathHasPrefixKey(path *gnmipb.Path, prefix string) bool {
	if path == nil {
		return false
	}
	for _, elem := range path.GetElem() {
		for _, keyVal := range elem.GetKey() {
			if keyVal == prefix {
				return true
			}
		}
	}
	return false
}

// hasUpdateNotification returns true if the specified prefix appears in the
// notification prefix or in any UPDATE path. For atomic containers in
// Subscribe and Get responses, gNMI section 3.5.2.5 permits a server to place
// the list key in Notification.Prefix and make the UPDATE path relative to
// that prefix. Checking both locations handles this encoding as well as
// notifications with the key directly in an UPDATE path.
func hasUpdateNotification(update *gnmipb.Notification, prefix string) bool {
	if len(update.GetUpdate()) == 0 {
		return false
	}
	if pathHasPrefixKey(update.GetPrefix(), prefix) {
		return true
	}
	for _, upd := range update.GetUpdate() {
		if pathHasPrefixKey(upd.GetPath(), prefix) {
			return true
		}
	}
	return false
}

// hasDeleteNotification returns true if the specified prefix appears in the
// notification prefix or in any DELETE path. For atomic containers in
// Subscribe and Get responses, gNMI section 3.5.2.5 permits a server to place
// the list key in Notification.Prefix and make the DELETE path relative to
// that prefix. Checking both locations handles this encoding as well as
// notifications with the key directly in a DELETE path.
func hasDeleteNotification(update *gnmipb.Notification, prefix string) bool {
	if len(update.GetDelete()) == 0 {
		return false
	}
	if pathHasPrefixKey(update.GetPrefix(), prefix) {
		return true
	}
	for _, del := range update.GetDelete() {
		if pathHasPrefixKey(del, prefix) {
			return true
		}
	}
	return false
}
