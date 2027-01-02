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

package aftcache

import (
	"testing"

	gnmipb "github.com/openconfig/gnmi/proto/gnmi"
)

func TestAFTCacheSeparateNetworkInstances(t *testing.T) {
	for _, encoding := range []string{"entry-prefix", "full-paths", "grouped-full-paths"} {
		t.Run(encoding, func(t *testing.T) {
			c := newAFTCache("dut", "VRF-A")
			c.nextHopNI = "DEFAULT"
			responses := []*gnmipb.SubscribeResponse{
				prefixNotification("VRF-A", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
				prefixNotification("VRF-A", "ipv6-unicast", "ipv6-entry", "2001:db8::1/128", 10, 100, true),
				nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true),
				nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true),
				// Reused keys in other instances must not overwrite subscribed entries.
				prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 999, 200, true),
				prefixNotification("DEFAULT", "ipv6-unicast", "ipv6-entry", "2001:db8::1/128", 999, 200, true),
				nhgNotification("VRF-A", 10, map[uint64]uint64{999: 1}, 200, true),
				nhNotification("VRF-A", 1, "192.0.2.99", "Ethernet99", 200, true),
			}
			if encoding != "entry-prefix" {
				var grouped []*gnmipb.Update
				for _, resp := range responses {
					n := resp.GetUpdate()
					for _, u := range n.Update {
						u.Path.Elem = append(append([]*gnmipb.PathElem{}, n.Prefix.Elem...), u.Path.Elem...)
					}
					n.Prefix.Elem = nil
					grouped = append(grouped, n.Update...)
				}
				if encoding == "grouped-full-paths" {
					responses = []*gnmipb.SubscribeResponse{notif(200, true, nil, grouped)}
				}
			}
			for _, resp := range responses {
				if err := c.addAFTNotification(resp); err != nil {
					t.Fatalf("addAFTNotification(): %v", err)
				}
			}
			ss := &AFTStreamSession{Cache: c}
			aft, err := ss.ToAFT(t, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, prefix := range []string{"198.51.100.1/32", "2001:db8::1/128"} {
				if got := aft.Prefixes[prefix]; got != 10 {
					t.Errorf("Prefixes[%q] = %d, want 10", prefix, got)
				}
				nhs, err := aft.resolveNHGCBF(prefix, aft.Prefixes[prefix], 0)
				if err != nil || len(nhs) != 1 || nhs[0].IP != "192.0.2.2" {
					t.Errorf("resolveNHGCBF(%q) = %v, %v, want next hop 192.0.2.2", prefix, nhs, err)
				}
			}
			// Non-atomic updates from unselected instances are ignored.
			for _, resp := range []*gnmipb.SubscribeResponse{
				prefixNotification("DEFAULT", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 999, 300, false),
				nhNotification("VRF-A", 1, "192.0.2.99", "Ethernet99", 300, false),
			} {
				if err := c.addAFTNotification(resp); err != nil {
					t.Errorf("unselected non-atomic notification: %v", err)
				}
			}
		})
	}
}

func TestAFTCacheSeparateNetworkInstanceDeletes(t *testing.T) {
	for _, ni := range []string{"VRF-A", "DEFAULT", "OTHER", "*"} {
		for _, scope := range []string{"instance", "afts", "tables", "entries"} {
			t.Run(ni+"/"+scope, func(t *testing.T) {
				c := newAFTCache("dut", "VRF-A")
				c.nextHopNI = "DEFAULT"
				for _, resp := range []*gnmipb.SubscribeResponse{
					prefixNotification("VRF-A", "ipv4-unicast", "ipv4-entry", "198.51.100.1/32", 10, 100, true),
					prefixNotification("VRF-A", "ipv6-unicast", "ipv6-entry", "2001:db8::1/128", 10, 100, true),
					nhgNotification("DEFAULT", 10, map[uint64]uint64{1: 1}, 100, true),
					nhNotification("DEFAULT", 1, "192.0.2.2", "Ethernet1", 100, true),
				} {
					if err := c.addAFTNotification(resp); err != nil {
						t.Fatal(err)
					}
				}
				var paths []*gnmipb.Path
				switch scope {
				case "instance":
					paths = []*gnmipb.Path{{Elem: aftPath(ni)[:2]}}
				case "afts":
					paths = []*gnmipb.Path{{Elem: aftPath(ni)}}
				default:
					for _, elems := range [][]*gnmipb.PathElem{
						{pathElem("ipv4-unicast"), pathElem("ipv4-entry", "prefix", "198.51.100.1/32")},
						{pathElem("ipv6-unicast"), pathElem("ipv6-entry", "prefix", "2001:db8::1/128")},
						{pathElem("next-hop-groups"), pathElem("next-hop-group", "id", "10")},
						{pathElem("next-hops"), pathElem("next-hop", "index", "1")},
					} {
						if scope == "tables" {
							elems = elems[:1]
						}
						paths = append(paths, &gnmipb.Path{Elem: aftPath(ni, elems...)})
					}
				}
				if err := c.addAFTNotification(notif(200, false, nil, nil, paths...)); err != nil {
					t.Fatal(err)
				}
				wantPrefixes, wantNH := 1, 1
				if ni == "VRF-A" || ni == "*" {
					wantPrefixes = 0
				}
				if ni == "DEFAULT" || ni == "*" {
					wantNH = 0
				}
				if len(c.prefixesV4) != wantPrefixes || len(c.prefixesV6) != wantPrefixes || len(c.nextHopGroups) != wantNH || len(c.nextHops) != wantNH {
					t.Errorf("remaining v4/v6/NHG/NH = %d/%d/%d/%d, want %d/%d/%d/%d", len(c.prefixesV4), len(c.prefixesV6), len(c.nextHopGroups), len(c.nextHops), wantPrefixes, wantPrefixes, wantNH, wantNH)
				}
			})
		}
	}
}
