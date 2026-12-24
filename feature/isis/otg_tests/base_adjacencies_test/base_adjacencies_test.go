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

package base_adjacencies_test

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/check"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/isissession"
	"github.com/openconfig/featureprofiles/internal/otgutils"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/otg"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// EqualToDefault is the same as check.Equal unless the AllowNilForDefaults
// deviation is set, in which case it uses check.EqualOrNil to allow the device
// to return a nil value. This should only be used when `val` is the default
// for this particular query.
func EqualToDefault[T any](query ygnmi.SingletonQuery[T], val T, missingValueForDefaults bool) check.Validator {
	if missingValueForDefaults {
		return check.EqualOrNil(query, val)
	}
	return check.Equal(query, val)
}

// CheckPresence check for the leaf presence only when missingValueForDefaults is false.
func CheckPresence(query ygnmi.SingletonQuery[uint32], missingValueForDefaults bool) check.Validator {
	if !missingValueForDefaults {
		return check.Present[uint32](query)
	}
	return check.Validate(query, func(vgot *ygnmi.Value[uint32]) error {
		return nil
	})
}

// TestBasic configures IS-IS on the DUT and confirms that the various values and defaults propagate
// then configures the ATE as well, waits for the adjacency to form, and checks that numerous
// counters and other values now have sensible values.
func TestBasic(t *testing.T) {
	ts := isissession.MustNew(t).WithISIS()
	// Only push DUT config - no adjacency established yet
	if err := ts.PushDUT(context.Background(), t); err != nil {
		t.Fatalf("Unable to push initial DUT config: %v", err)
	}
	isisRoot := isissession.ISISPath(ts.DUT)
	port1ISIS := isisRoot.Interface(ts.DUTPort1.Name())
	if deviations.ExplicitInterfaceInDefaultVRF(ts.DUT) || deviations.InterfaceRefInterfaceIDFormat(ts.DUT) {
		port1ISIS = isisRoot.Interface(ts.DUTPort1.Name() + ".0")
	}
	// There might be lag between when the instance name is set and when the
	// other parameters are set; we expect the total lag to be under one minute
	// There are about 14 RPCs executed in quick succession in this block.
	// Increasing the wait-time to 1 minute value to accommodate this.

	deadline := time.Now().Add(time.Minute)

	t.Run("read_config", func(t *testing.T) {
		checks := []check.Validator{
			check.Equal(isisRoot.Global().Net().State(), []string{"49.0001.1920.0000.2001.00"}),
			check.Equal(isisRoot.Global().LevelCapability().State(), oc.Isis_LevelType_LEVEL_2),
			check.Equal(port1ISIS.Enabled().State(), true),
			check.Equal(port1ISIS.CircuitType().State(), oc.Isis_CircuitType_POINT_TO_POINT),
		}

		// if MissingIsisInterfaceAfiSafiEnable is set, ignore enable flag check for AFI, SAFI at global level
		// and validate enable at interface level
		if deviations.MissingIsisInterfaceAfiSafiEnable(ts.DUT) {
			checks = append(checks,
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true))
		} else {
			checks = append(checks,
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true))
		}

		for _, vd := range checks {
			t.Run(vd.RelPath(isisRoot), func(t *testing.T) {
				if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
					t.Error(err)
				}
			})
		}
	})

	missingValueForDefaults := deviations.MissingValueForDefaults(ts.DUT)
	t.Run("read_auth", func(t *testing.T) {
		// TODO: Enable these tests once supported
		t.Skip("Authentication not supported")
		l2auth := isisRoot.Level(2).Authentication()
		for _, vd := range []check.Validator{
			check.Equal(isisRoot.Global().AuthenticationCheck().State(), true),
			check.Equal(l2auth.DisableCsnp().State(), false),
			check.Equal(l2auth.DisablePsnp().State(), false),
			check.Equal(l2auth.DisableLsp().State(), false),
		} {
			t.Run(vd.RelPath(isisRoot), func(t *testing.T) {
				if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
					t.Error(err)
				}
			})
		}
	})
	var spfBefore uint32
	t.Run("counters_before_any_adjacencies", func(t *testing.T) {
		if val, err := ygnmi.Lookup(context.Background(), ts.DUTClient, isisRoot.Level(2).SystemLevelCounters().SpfRuns().State()); err != nil {
			t.Errorf("Unable to read spf run counter before adjancencies: %v", err)
		} else {
			v, present := val.Val()
			if present {
				spfBefore = v
			}
		}

		t.Run("packet_counters", func(t *testing.T) {
			pCounts := port1ISIS.Level(2).PacketCounters()
			for _, vd := range []check.Validator{
				EqualToDefault(pCounts.Csnp().Dropped().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Csnp().Processed().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Csnp().Received().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Csnp().Sent().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Psnp().Dropped().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Psnp().Processed().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Psnp().Received().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Psnp().Sent().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Lsp().Dropped().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Lsp().Processed().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Lsp().Received().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Lsp().Retransmit().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Lsp().Sent().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Iih().Dropped().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Iih().Processed().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(pCounts.Iih().Received().State(), uint32(0), missingValueForDefaults),
				// Don't check IIH sent - the device can send hellos even if the other
				// end is offline.
			} {
				t.Run(vd.RelPath(pCounts), func(t *testing.T) {
					if strings.Contains(vd.Path(), "retransmit") && deviations.ISISLspRetransmitCounterUnsupported(ts.DUT) {
						t.Skip("LSP Retransmit Counter Unsupported")
					}
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})

		t.Run("circuit_counters", func(t *testing.T) {
			cCounts := port1ISIS.CircuitCounters()
			for _, vd := range []check.Validator{
				EqualToDefault(cCounts.AdjChanges().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.AdjNumber().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.AuthFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.AuthTypeFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.IdFieldLenMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.LanDisChanges().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.MaxAreaAddressMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.RejectedAdj().State(), uint32(0), missingValueForDefaults),
			} {
				t.Run(vd.RelPath(cCounts), func(t *testing.T) {
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})
		t.Run("level_counters", func(t *testing.T) {
			sysCounts := isisRoot.Level(2).SystemLevelCounters()
			for _, vd := range []check.Validator{
				EqualToDefault(sysCounts.AuthFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.AuthTypeFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.CorruptedLsps().State(), uint32(0), missingValueForDefaults),
				CheckPresence(sysCounts.DatabaseOverloads().State(), missingValueForDefaults),
				EqualToDefault(sysCounts.ExceedMaxSeqNums().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.IdLenMismatch().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.LspErrors().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.MaxAreaAddressMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.OwnLspPurges().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.SeqNumSkips().State(), uint32(0), missingValueForDefaults),
			} {
				t.Run(vd.RelPath(sysCounts), func(t *testing.T) {
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})
	})

	// Form the adjacency
	ts.PushAndStartATE(t)
	systemID, err := ts.AwaitAdjacency()
	if err != nil {
		t.Fatalf("No IS-IS adjacency formed: %v", err)
	}

	// Allow 1 Minute of lag between adjacency appearing and all data being populated
	t.Run("adjacency_state", func(t *testing.T) {
		// There are about 16 RPCs executed in quick succession in this block.
		// Increasing the wait-time value to accommodate this.
		deadline = time.Now().Add(time.Minute)
		adj := port1ISIS.Level(2).Adjacency(systemID)
		for _, vd := range []check.Validator{
			check.Equal(adj.AdjacencyState().State(), oc.Isis_IsisInterfaceAdjState_UP),
			check.Equal(adj.SystemId().State(), systemID),
			check.UnorderedEqual(adj.AreaAddress().State(), []string{isissession.ATEAreaAddress, isissession.DUTAreaAddress}, func(a, b string) bool { return a < b }),
			check.EqualOrNil(adj.DisSystemId().State(), "0000.0000.0000"),
			check.NotEqual(adj.LocalExtendedCircuitId().State(), uint32(0)),
			check.Equal(adj.MultiTopology().State(), false),
			check.Equal(adj.NeighborCircuitType().State(), oc.Isis_LevelType_LEVEL_2),
			check.NotEqual(adj.NeighborExtendedCircuitId().State(), uint32(0)),
			check.Equal(adj.NeighborIpv4Address().State(), isissession.ATEISISAttrs.IPv4),
			check.Predicate(adj.NeighborSnpa().State(), "Need a valid MAC address", func(got string) bool {
				mac, err := net.ParseMAC(got)
				return mac != nil && err == nil
			}),
			check.Equal(adj.Nlpid().State(), []oc.E_Adjacency_Nlpid{oc.Adjacency_Nlpid_IPV4, oc.Adjacency_Nlpid_IPV6}),
			check.Predicate(adj.NeighborIpv6Address().State(), "want a valid IPv6 address", func(got string) bool {
				ip := net.ParseIP(got)
				return ip != nil && ip.To16() != nil
			}),
			check.Present[uint8](adj.Priority().State()),
			check.Present[bool](adj.RestartStatus().State()),
			check.Present[bool](adj.RestartSupport().State()),
			check.Present[bool](adj.RestartSuppress().State()),
			check.NotEqual(adj.UpTimestamp().State(), uint64(0)),
		} {
			t.Run(vd.RelPath(adj), func(t *testing.T) {
				if strings.Contains(vd.Path(), "multi-topology") {
					if deviations.ISISMultiTopologyUnsupported(ts.DUT) {
						t.Skip("Multi-Topology Unsupported")
					}
				}
				if strings.Contains(vd.Path(), "restart-suppress") {
					if deviations.ISISRestartSuppressUnsupported(ts.DUT) {
						t.Skip("Restart-Suppress Unsupported")
					}
				}
				if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
					t.Error(err)
				}
			})
		}

	})

	t.Run("counters_after_adjacency", func(t *testing.T) {
		// Wait for at least one CSNP, PSNP, and LSP to have gone by, then confirm
		// the corresponding processed/received/sent counters are nonzero while all
		// the error and dropped counters remain at 0.
		pCounts := port1ISIS.Level(2).PacketCounters()

		// Note: This is not a subtest because a failure here means checking the
		//   rest of the counters is pointless - none of them will change if we
		//   haven't been exchanging IS-IS messages.
		// There are about 3 RPCs executed in quick succession in this block.
		// Increasing the wait-time value to accommodate this.

		deadline = time.Now().Add(time.Second * 60)
		for _, vd := range []check.Validator{
			check.NotEqual(pCounts.Csnp().Processed().State(), uint32(0)),
			check.NotEqual(pCounts.Lsp().Processed().State(), uint32(0)),
		} {
			t.Run(vd.RelPath(pCounts), func(t *testing.T) {
				if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
					t.Fatalf("No messages in active adjacency after 30s: %v", err)
				}
			})
		}
		// There are about 16 RPCs executed in quick succession in this block.
		// Increasing the wait-time value to accommodate this.

		deadline = time.Now().Add(time.Minute)
		t.Run("packet_counters", func(t *testing.T) {
			pCounts := port1ISIS.Level(2).PacketCounters()
			for _, vd := range []check.Validator{
				check.NotEqual(pCounts.Csnp().Processed().State(), uint32(0)),
				check.NotEqual(pCounts.Csnp().Received().State(), uint32(0)),
				check.NotEqual(pCounts.Csnp().Sent().State(), uint32(0)),
				check.NotEqual(pCounts.Psnp().Sent().State(), uint32(0)),
				check.NotEqual(pCounts.Lsp().Processed().State(), uint32(0)),
				check.NotEqual(pCounts.Lsp().Received().State(), uint32(0)),
				check.NotEqual(pCounts.Lsp().Sent().State(), uint32(0)),
				check.NotEqual(pCounts.Iih().Processed().State(), uint32(0)),
				check.NotEqual(pCounts.Iih().Received().State(), uint32(0)),
				check.NotEqual(pCounts.Iih().Sent().State(), uint32(0)),
				// No dropped messages
				check.Equal(pCounts.Csnp().Dropped().State(), uint32(0)),
				check.Equal(pCounts.Psnp().Dropped().State(), uint32(0)),
				check.Equal(pCounts.Lsp().Dropped().State(), uint32(0)),
				CheckPresence(pCounts.Lsp().Retransmit().State(), missingValueForDefaults),
				check.Equal(pCounts.Iih().Dropped().State(), uint32(0)),
			} {
				t.Run(vd.RelPath(pCounts), func(t *testing.T) {
					if strings.Contains(vd.Path(), "retransmit") && deviations.ISISLspRetransmitCounterUnsupported(ts.DUT) {
						t.Skip("LSP Retransmit Counter Unsupported")
					}
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})

		t.Run("circuit_counters", func(t *testing.T) {
			// Only adjChanges and adjNumber should have gone up - others should still be 0
			cCounts := port1ISIS.CircuitCounters()
			for _, vd := range []check.Validator{
				check.NotEqual(cCounts.AdjChanges().State(), uint32(0)),
				check.NotEqual(cCounts.AdjNumber().State(), uint32(0)),
				EqualToDefault(cCounts.AuthFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.AuthTypeFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.IdFieldLenMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.LanDisChanges().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.MaxAreaAddressMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(cCounts.RejectedAdj().State(), uint32(0), missingValueForDefaults),
			} {
				t.Run(vd.RelPath(cCounts), func(t *testing.T) {
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})

		t.Run("level_counters", func(t *testing.T) {
			// Error counters should still be zero
			sysCounts := isisRoot.Level(2).SystemLevelCounters()
			for _, vd := range []check.Validator{
				EqualToDefault(sysCounts.AuthFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.AuthTypeFails().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.CorruptedLsps().State(), uint32(0), missingValueForDefaults),
				CheckPresence(sysCounts.DatabaseOverloads().State(), missingValueForDefaults),
				EqualToDefault(sysCounts.ExceedMaxSeqNums().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.IdLenMismatch().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.LspErrors().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.MaxAreaAddressMismatches().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.OwnLspPurges().State(), uint32(0), missingValueForDefaults),
				EqualToDefault(sysCounts.SeqNumSkips().State(), uint32(0), missingValueForDefaults),
				check.Predicate(sysCounts.SpfRuns().State(), fmt.Sprintf("want > %v", spfBefore), func(got uint32) bool {
					return got > spfBefore
				}),
			} {
				t.Run(vd.RelPath(sysCounts), func(t *testing.T) {
					if err := vd.AwaitUntil(deadline, ts.DUTClient); err != nil {
						t.Error(err)
					}
				})
			}
		})
	})
}

// TestHelloPadding tests different hello padding modes to confirm they all work.
func TestHelloPadding(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode oc.E_Isis_HelloPaddingType
		skip string
	}{
		{
			name: "disabled",
			mode: oc.Isis_HelloPaddingType_DISABLE,
		}, {
			name: "strict",
			mode: oc.Isis_HelloPaddingType_STRICT,
		}, {
			name: "adaptive",
			mode: oc.Isis_HelloPaddingType_ADAPTIVE,
		}, {
			name: "loose",
			mode: oc.Isis_HelloPaddingType_LOOSE,
			// TODO: Skip based on deviations.
			skip: "Unsupported",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}
			ts := isissession.MustNew(t).WithISIS()
			ts.ConfigISIS(func(isis *oc.NetworkInstance_Protocol_Isis) {
				global := isis.GetOrCreateGlobal()
				global.HelloPadding = tc.mode
			})
			ts.ATEIntf1.Isis().Advanced().SetEnableHelloPadding(tc.mode != oc.Isis_HelloPaddingType_DISABLE)
			if err := ts.PushAndStart(t); err != nil {
				t.Fatalf("Unable to push initial DUT config: %v", err)
			}
			_, err := ts.AwaitAdjacency()
			if err != nil {
				t.Fatalf("No IS-IS adjacency formed: %v", err)
			}
			telemPth := isissession.ISISPath(ts.DUT).Global()
			var vd check.Validator
			missingValueForDefaults := deviations.MissingValueForDefaults(ts.DUT)
			if tc.mode == oc.Isis_HelloPaddingType_STRICT {
				vd = EqualToDefault(telemPth.HelloPadding().State(), oc.Isis_HelloPaddingType_STRICT, missingValueForDefaults)
			} else {
				vd = check.Equal(telemPth.HelloPadding().State(), tc.mode)
			}
			if err := vd.Check(ts.DUTClient); err != nil {
				t.Error(err)
			}
		})
	}
}

// TestAuthentication verifies that with authentication enabled or disabled we can still establish
// an IS-IS session with the ATE.
func TestAuthentication(t *testing.T) {
	const password = "google"
	for _, tc := range []struct {
		name    string
		mode    oc.E_IsisTypes_AUTH_MODE
		enabled bool
	}{
		{name: "enabled:md5", mode: oc.IsisTypes_AUTH_MODE_MD5, enabled: true},
		{name: "enabled:text", mode: oc.IsisTypes_AUTH_MODE_TEXT, enabled: true},
		{name: "disabled", mode: oc.IsisTypes_AUTH_MODE_TEXT, enabled: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := isissession.MustNew(t).WithISIS()
			ts.ConfigISIS(func(isis *oc.NetworkInstance_Protocol_Isis) {
				level := isis.GetOrCreateLevel(2)
				auth := level.GetOrCreateAuthentication()
				auth.Enabled = ygot.Bool(true)
				auth.AuthMode = tc.mode
				auth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
				auth.AuthPassword = ygot.String(password)

				if deviations.ISISExplicitLevelAuthenticationConfig(ts.DUT) {
					auth.DisableCsnp = ygot.Bool(false)
					auth.DisableLsp = ygot.Bool(false)
					auth.DisablePsnp = ygot.Bool(false)
				}

				for _, intf := range isis.Interface {
					if deviations.ISISInterfaceAuthenticationContainerUnsupported(ts.DUT) {
						helloAuth := intf.GetOrCreateLevel(2).GetOrCreateHelloAuthentication()
						helloAuth.Enabled = ygot.Bool(tc.enabled)
						if tc.enabled {
							helloAuth.AuthPassword = ygot.String("google")
							helloAuth.AuthMode = tc.mode
							helloAuth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
						}
					} else {
						intfAuth := intf.GetOrCreateAuthentication()
						intfAuth.Enabled = ygot.Bool(tc.enabled)
						if tc.enabled {
							intfAuth.AuthPassword = ygot.String("google")
							intfAuth.AuthMode = tc.mode
							intfAuth.AuthType = oc.KeychainTypes_AUTH_TYPE_SIMPLE_KEY
						}
					}
				}
			})
			if tc.enabled {
				switch tc.mode {
				case oc.IsisTypes_AUTH_MODE_TEXT:
					ts.ATEIntf1.Isis().Interfaces().Items()[0].Authentication().SetAuthType("password")
					ts.ATEIntf1.Isis().Interfaces().Items()[0].Authentication().SetPassword(password)
				case oc.IsisTypes_AUTH_MODE_MD5:
					ts.ATEIntf1.Isis().Interfaces().Items()[0].Authentication().SetAuthType("md5")
					ts.ATEIntf1.Isis().Interfaces().Items()[0].Authentication().SetMd5(password)
				default:
					t.Fatalf("test case has bad mode: %v", tc.mode)
				}
			}
			if err := ts.PushAndStart(t); err != nil {
				t.Fatalf("Unable to push initial DUT config: %v", err)
			}
			ts.MustAdjacency(t)
		})
	}
}

// TestTraffic has the ATE advertise some routes and verifies that traffic sent to the DUT is routed
// appropriately.
func TestTraffic(t *testing.T) {
	ts := isissession.MustNew(t).WithISIS()
	otg := ts.ATE.OTG()
	targetNetwork := &attrs.Attributes{
		Desc:    "External network (simulated by ATE)",
		IPv4:    "198.51.100.0",
		IPv4Len: 24,
		IPv6:    "2001:db8::198:51:100:0",
		IPv6Len: 112,
	}
	deadNetwork := &attrs.Attributes{
		Desc:    "Unreachable network (traffic to it should blackhole)",
		IPv4:    "203.0.113.0",
		IPv4Len: 24,
		IPv6:    "2001:db8::203:0:113:0",
		IPv6Len: 112,
	}

	ts.ConfigISIS(func(isis *oc.NetworkInstance_Protocol_Isis) {
		// disable global hello padding on the DUT
		global := isis.GetOrCreateGlobal()
		global.HelloPadding = oc.Isis_HelloPaddingType_DISABLE
		// configuring single topology for ISIS global ipv4 AF
		if deviations.ISISSingleTopologyRequired(ts.DUT) {
			afv6 := global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
			afv6.GetOrCreateMultiTopology().SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
			afv6.GetOrCreateMultiTopology().SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
		}
	})
	ts.ATEIntf1.Isis().Advanced().SetEnableHelloPadding(false)

	// We generate traffic entering along port2 and destined for port1
	srcIntf := ts.MustATEInterface(t, "port2")
	dstIntf := ts.MustATEInterface(t, "port1")

	srcIpv4 := srcIntf.Ethernets().Items()[0].Ipv4Addresses().Items()[0]
	// netv4 is a simulated network containing the ipv4 addresses specified by targetNetwork
	netv4 := dstIntf.Isis().V4Routes().Add().SetName("netv4").SetLinkMetric(10).SetOriginType(gosnappi.IsisV4RouteRangeOriginType.EXTERNAL)
	netv4.Addresses().Add().SetAddress(targetNetwork.IPv4).SetPrefix(uint32(targetNetwork.IPv4Len))

	// netv6 is a simulated network containing the ipv6 addresses specified by targetNetwork
	netv6 := dstIntf.Isis().V6Routes().Add().SetName("netv6").SetLinkMetric(10).SetOriginType(gosnappi.IsisV6RouteRangeOriginType.EXTERNAL)
	netv6.Addresses().Add().SetAddress(targetNetwork.IPv6).SetPrefix(uint32(targetNetwork.IPv6Len))

	t.Log("Configuring traffic from ATE through DUT...")

	v4Flow := ts.ATETop.Flows().Add()
	v4Flow.SetName("v4Flow")
	v4Flow.TxRx().Device().SetTxNames([]string{srcIpv4.Name()}).SetRxNames([]string{netv4.Name()})

	v4FlowEth := v4Flow.Packet().Add().Ethernet()
	v4FlowEth.Src().SetValue(isissession.ATETrafficAttrs.MAC)

	v4FlowIp := v4Flow.Packet().Add().Ipv4()
	v4FlowIp.Src().SetValue(isissession.ATETrafficAttrs.IPv4)
	v4FlowIp.Dst().SetValue(targetNetwork.IPv4)

	v4Flow.Metrics().SetEnable(true)

	srcIpv6 := srcIntf.Ethernets().Items()[0].Ipv6Addresses().Items()[0]
	v6Flow := ts.ATETop.Flows().Add()
	v6Flow.SetName("v6Flow")
	v6Flow.TxRx().Device().SetTxNames([]string{srcIpv6.Name()}).SetRxNames([]string{netv6.Name()})

	v6FlowEth := v6Flow.Packet().Add().Ethernet()
	v6FlowEth.Src().SetValue(isissession.ATETrafficAttrs.MAC)

	v6FlowIp := v6Flow.Packet().Add().Ipv6()
	v6FlowIp.Src().SetValue(isissession.ATETrafficAttrs.IPv6)
	v6FlowIp.Dst().SetValue(targetNetwork.IPv6)

	// v6Flow.Duration().FixedPackets().SetPackets(100)
	v6Flow.Rate().SetPps(50)
	v6Flow.Size().SetFixed(128)
	v6Flow.Metrics().SetEnable(true)

	deadFlow := ts.ATETop.Flows().Add()
	deadFlow.SetName("deadFlow")
	deadFlow.TxRx().Device().SetTxNames([]string{srcIpv4.Name()}).SetRxNames([]string{netv4.Name()})

	deadFlowEth := deadFlow.Packet().Add().Ethernet()
	deadFlowEth.Src().SetValue(isissession.ATETrafficAttrs.MAC)

	deadFlowIp := deadFlow.Packet().Add().Ipv4()
	deadFlowIp.Src().SetValue(isissession.ATETrafficAttrs.IPv4)
	deadFlowIp.Dst().SetValue(deadNetwork.IPv4)

	// deadFlow.Duration().FixedPackets().SetPackets(100)
	deadFlow.Rate().SetPps(50)
	deadFlow.Size().SetFixed(128)
	deadFlow.Metrics().SetEnable(true)

	t.Log("Starting protocols on ATE...")
	if err := ts.PushAndStart(t); err != nil {
		t.Fatalf("Unable to push initial DUT config: %v", err)
	}
	ts.MustAdjacency(t)

	gnmi.Watch(t, otg, gnmi.OTG().IsisRouter("devIsis").Counters().Level2().InLsp().State(), 30*time.Second, func(v *ygnmi.Value[uint64]) bool {
		time.Sleep(10 * time.Second)
		val, present := v.Val()
		return present && val >= 1
	}).Await(t)

	time.Sleep(10 * time.Second)
	// TODO: To match the exact IS-IS route prefix once this becomes available in otg

	// otg.Telemetry().IsisRouter("devIsis").LinkStateDatabase().LspsAny().Tlvs().ExtendedIpv4Reachability().Prefix(targetNetwork.IPv4).Watch(
	// 	t, 30*time.Second, func(val *otgtelemetry.QualifiedIsisRouter_LinkStateDatabase_Lsps_Tlvs_ExtendedIpv4Reachability_Prefix) bool {
	// 		return val.IsPresent()
	// 	}).Await(t)

	t.Log("Running traffic for 30s...")
	otg.StartTraffic(t)
	time.Sleep(time.Second * 30)
	otg.StopTraffic(t)

	t.Log("Checking telemetry...")
	otgutils.LogFlowMetrics(t, otg, ts.ATETop)

	v4Loss := ts.GetPacketLoss(t, v4Flow)
	v6Loss := ts.GetPacketLoss(t, v6Flow)
	deadLoss := ts.GetPacketLoss(t, deadFlow)
	if v4Loss > 1 {
		t.Errorf("Got %v%% IPv4 packet loss; expected < 1%%", v4Loss)
	}
	if v6Loss > 1 {
		t.Errorf("Got %v%% IPv6 packet loss; expected < 1%%", v6Loss)
	}
	if deadLoss != 100 {
		t.Errorf("Got %v%% invalid packet loss; expected 100%%", deadLoss)
	}
}

// TestPointToPointCircuitType verifies that the circuit type is set to point-to-point for a
// point-to-point IS-IS session.
func TestPointToPointCircuitType(t *testing.T) {
	ts := isissession.MustNew(t).WithISIS()
	ts.ConfigISIS(func(isis *oc.NetworkInstance_Protocol_Isis) {
		for _, intf := range isis.Interface {
			intf.SetCircuitType(oc.Isis_CircuitType_POINT_TO_POINT)
		}
	})
	if err := ts.PushAndStart(t); err != nil {
		t.Fatalf("Unable to push initial DUT config: %v", err)
	}
	ts.MustAdjacency(t)

	intfName := ts.DUTPort1.Name()
	if deviations.ExplicitInterfaceInDefaultVRF(ts.DUT) || deviations.InterfaceRefInterfaceIDFormat(ts.DUT) {
		intfName = intfName + ".0"
	}
	circuitType := gnmi.Get(t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isissession.ISISName).Isis().Interface(intfName).CircuitType().State())
	if circuitType != oc.Isis_CircuitType_POINT_TO_POINT {
		t.Errorf("Got circuit type %v; want %v", circuitType, oc.Isis_CircuitType_POINT_TO_POINT)
	}
}

// TestISISHelloTimer tests several different hello timer values.
func TestISISHelloTimer(t *testing.T) {
	ts := isissession.MustNew(t).WithISIS()
	if err := ts.PushAndStart(t); err != nil {
		t.Fatalf("Unable to push initial DUT config: %v", err)
	}
	ts.MustAdjacency(t)

	testCases := []struct {
		name            string
		helloInterval   uint32
		helloMultiplier uint8
	}{
		{
			name:            "hello_interval_multiplier_10_3",
			helloInterval:   10,
			helloMultiplier: 3,
		},
		{
			name:            "hello_interval_multiplier_15_3",
			helloInterval:   15,
			helloMultiplier: 3,
		},
		{
			name:            "hello_interval_multiplier_15_5",
			helloInterval:   15,
			helloMultiplier: 5,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			intfName := ts.DUTPort1.Name()
			if deviations.ExplicitInterfaceInDefaultVRF(ts.DUT) || deviations.InterfaceRefInterfaceIDFormat(ts.DUT) {
				intfName = intfName + ".0"
			}
			level2 := 2

			d := &oc.Root{}
			intf := d.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).
				GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isissession.ISISName).
				GetOrCreateIsis().GetOrCreateInterface(intfName)

			timers1 := intf.GetOrCreateLevel(uint8(1)).GetOrCreateTimers()
			timers1.SetHelloInterval(tc.helloInterval)
			timers1.SetHelloMultiplier(tc.helloMultiplier)

			intfLeveL2 := intf.GetOrCreateLevel(uint8(level2))
			intfLeveL2.Enabled = ygot.Bool(true)
			intfLeveL2.GetOrCreateTimers().SetHelloInterval(tc.helloInterval)
			intfLeveL2.GetOrCreateTimers().SetHelloMultiplier(tc.helloMultiplier)

			gnmi.Update(t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).
				Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isissession.ISISName).Isis().Interface(intfName).Config(), intf)

			got := gnmi.Get[*oc.NetworkInstance_Protocol_Isis_Interface_Level_Timers](t, ts.DUT, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(ts.DUT)).
				Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, isissession.ISISName).Isis().Interface(intfName).Level(uint8(level2)).Timers().State())
			if got.GetHelloInterval() != tc.helloInterval {
				t.Errorf("Got hello interval %v; want %v", got.GetHelloInterval(), tc.helloInterval)
			}
			if got.GetHelloMultiplier() != tc.helloMultiplier {
				t.Errorf("Got hello multiplier %v; want %v", got.GetHelloMultiplier(), tc.helloMultiplier)
			}
		})
	}
}

const (
	l1ISISInstance   = "DEFAULT"
	l1AreaID         = "49.0001"
	l1MismatchAreaID = "49.0002"
	l1DUTSysID       = "1920.0000.2001"
	l1ATESysID       = "640000000001"
	l1ATESysIDDotted = "6400.0000.0001"
	l1Plen4          = 30
	l1Plen6          = 126
	l1AdvV4Prefix    = "198.51.100.0"
	l1AdvV4Len       = 24
	l1AdvV4Dst       = "198.51.100.1"
	l1AdvV6Prefix    = "2001:db8:100::"
	l1AdvV6Len       = 64
	l1AdvV6Dst       = "2001:db8:100::1"
	l1DeadV4Dst      = "203.0.113.1"
	l1DeadV6Dst      = "2001:db8:113::1"
	l1RouteMetric    = 10
	l1FlowPps        = 50
	l1FlowSize       = 128
	l1PosMinPkts     = 1500
	l1NegMinPkts     = 750
)

var (
	l1DUTPort1Attrs = attrs.Attributes{
		Desc:    "DUT port 1 connected to ATE port 1 (IS-IS L1)",
		IPv4:    "192.0.2.1",
		IPv6:    "2001:db8::1",
		IPv4Len: l1Plen4,
		IPv6Len: l1Plen6,
	}
	l1ATEPort1Attrs = attrs.Attributes{
		Name:    "atePort1L1",
		Desc:    "ATE port 1 connected to DUT port 1 (IS-IS L1)",
		MAC:     "02:11:01:00:00:01",
		IPv4:    "192.0.2.2",
		IPv6:    "2001:db8::2",
		IPv4Len: l1Plen4,
		IPv6Len: l1Plen6,
	}
	l1DUTPort2Attrs = attrs.Attributes{
		Desc:    "DUT port 2 connected to ATE port 2 (Traffic Ingress)",
		IPv4:    "192.0.2.5",
		IPv6:    "2001:db8::5",
		IPv4Len: l1Plen4,
		IPv6Len: l1Plen6,
	}
	l1ATEPort2Attrs = attrs.Attributes{
		Name:    "atePort2L1",
		Desc:    "ATE port 2 connected to DUT port 2 (Traffic Ingress)",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.6",
		IPv6:    "2001:db8::6",
		IPv4Len: l1Plen4,
		IPv6Len: l1Plen6,
	}
)

func l1ISISInterfaceName(dut *ondatra.DUTDevice, portName string) string {
	if deviations.ExplicitInterfaceInDefaultVRF(dut) || deviations.InterfaceRefInterfaceIDFormat(dut) {
		return portName + ".0"
	}
	return portName
}

func normalizeISISID(id string) string {
	s := strings.ToLower(id)
	s = strings.ReplaceAll(s, ".", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}

func configureDUTInterfacesL1(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("RT-2.1.7 Step 1: Configuring DUT port 1 and DUT port 2 interfaces for dual-stack IPv4/IPv6")
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	for _, pair := range []struct {
		port  *ondatra.Port
		attrs *attrs.Attributes
	}{
		{port: p1, attrs: &l1DUTPort1Attrs},
		{port: p2, attrs: &l1DUTPort2Attrs},
	} {
		intf := pair.attrs.NewOCInterface(pair.port.Name(), dut)
		if deviations.FrBreakoutFix(dut) && pair.port.PMD() == ondatra.PMD100GBASEFR {
			intf.GetOrCreateEthernet().SetAutoNegotiate(false)
			intf.GetOrCreateEthernet().SetDuplexMode(oc.Ethernet_DuplexMode_FULL)
			intf.GetOrCreateEthernet().SetPortSpeed(oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB)
		}
		gnmi.Replace(t, dut, gnmi.OC().Interface(pair.port.Name()).Config(), intf)
	}

	fptest.ConfigureDefaultNetworkInstance(t, dut)
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, p1)
		fptest.SetPortSpeed(t, p2)
	}

	for _, p := range []*ondatra.Port{p1, p2} {
		gnmi.Await(t, dut, gnmi.OC().Interface(p.Name()).OperStatus().State(), time.Minute, oc.Interface_OperStatus_UP)
	}
}

func configureDUTISISL1(t *testing.T, dut *ondatra.DUTDevice, port1Name string) {
	t.Helper()
	t.Log("RT-2.1.7 Step 2: Configuring self-contained DUT IS-IS Level-1 via gNMI Replace")
	dni := deviations.DefaultNetworkInstance(dut)
	isisIntfName := l1ISISInterfaceName(dut, port1Name)

	d := &oc.Root{}
	ni := d.GetOrCreateNetworkInstance(dni)
	prot := ni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, l1ISISInstance)
	prot.Enabled = ygot.Bool(true)

	isis := prot.GetOrCreateIsis()
	global := isis.GetOrCreateGlobal()
	if deviations.ISISInstanceEnabledRequired(dut) {
		global.Instance = ygot.String(l1ISISInstance)
	}
	global.Net = []string{fmt.Sprintf("%s.%s.00", l1AreaID, l1DUTSysID)}
	global.LevelCapability = oc.Isis_LevelType_LEVEL_1
	global.HelloPadding = oc.Isis_HelloPaddingType_DISABLE
	global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	afv6 := global.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST)
	afv6.Enabled = ygot.Bool(true)
	if deviations.ISISSingleTopologyRequired(dut) {
		afv6.GetOrCreateMultiTopology().SetAfiName(oc.IsisTypes_AFI_TYPE_IPV4)
		afv6.GetOrCreateMultiTopology().SetSafiName(oc.IsisTypes_SAFI_TYPE_UNICAST)
	}

	// Configure protocol-level Level-1 with wide metrics; gate enabled leaf on ISISLevelEnabled deviation.
	lvl1 := isis.GetOrCreateLevel(1)
	if deviations.ISISLevelEnabled(dut) {
		lvl1.Enabled = ygot.Bool(true)
	}
	lvl1.MetricStyle = oc.Isis_MetricStyle_WIDE_METRIC

	// Configure DUT port 1 under IS-IS with explicit interface-level Level-1 enabled.
	isisIntf := isis.GetOrCreateInterface(isisIntfName)
	isisIntf.Enabled = ygot.Bool(true)
	isisIntf.CircuitType = oc.Isis_CircuitType_POINT_TO_POINT
	if !deviations.InterfaceRefConfigUnsupported(dut) {
		isisIntf.GetOrCreateInterfaceRef().Interface = ygot.String(port1Name)
		isisIntf.GetOrCreateInterfaceRef().Subinterface = ygot.Uint32(0)
	}
	if !deviations.ISISInterfaceAfiUnsupported(dut) {
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
		isisIntf.GetOrCreateAf(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled = ygot.Bool(true)
	}
	isisIntf.GetOrCreateLevel(1).Enabled = ygot.Bool(true)

	gnmi.Replace(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, l1ISISInstance).Config(), prot)
}

func buildOTGL1Config(t *testing.T, ate *ondatra.ATEDevice, areaID string, includeDeadFlows bool) (gosnappi.Config, []string) {
	t.Helper()
	top := gosnappi.NewConfig()
	p1 := ate.Port(t, "port1")
	p2 := ate.Port(t, "port2")

	dev1 := l1ATEPort1Attrs.AddToOTG(top, p1, &l1DUTPort1Attrs)
	dev2 := l1ATEPort2Attrs.AddToOTG(top, p2, &l1DUTPort2Attrs)

	isisRouter := dev1.Isis().SetSystemId(l1ATESysID).SetName("atePort1IsisL1")
	isisRouter.Basic().SetHostname(isisRouter.Name()).SetEnableWideMetric(true).SetLearnedLspFilter(true)
	// Explicitly disable ATT bit (OTG defaults enable_attached_bit to true) so the L1 DUT does not
	// install a default route that would forward the negative blackhole flows.
	isisRouter.Advanced().
		SetAreaAddresses([]string{strings.ReplaceAll(areaID, ".", "")}).
		SetEnableHelloPadding(false).
		SetEnableAttachedBit(false)

	isisIntf := isisRouter.Interfaces().Add().
		SetEthName(dev1.Ethernets().Items()[0].Name()).
		SetName("atePort1IsisL1Intf").
		SetNetworkType(gosnappi.IsisInterfaceNetworkType.POINT_TO_POINT).
		SetLevelType(gosnappi.IsisInterfaceLevelType.LEVEL_1).
		SetMetric(l1RouteMetric)
	// Disable auto-adjust area so ATE strictly advertises the configured Area ID (critical for RT-2.1.8).
	isisIntf.Advanced().SetAutoAdjustMtu(true).SetAutoAdjustArea(false).SetAutoAdjustSupportedProtocols(true)

	netV4 := isisRouter.V4Routes().Add().SetName("l1NetV4").SetLinkMetric(l1RouteMetric).SetOriginType(gosnappi.IsisV4RouteRangeOriginType.EXTERNAL)
	netV4.Addresses().Add().SetAddress(l1AdvV4Prefix).SetPrefix(l1AdvV4Len)

	netV6 := isisRouter.V6Routes().Add().SetName("l1NetV6").SetLinkMetric(l1RouteMetric).SetOriginType(gosnappi.IsisV6RouteRangeOriginType.EXTERNAL)
	netV6.Addresses().Add().SetAddress(l1AdvV6Prefix).SetPrefix(l1AdvV6Len)

	srcV4 := dev2.Ethernets().Items()[0].Ipv4Addresses().Items()[0].Name()
	srcV6 := dev2.Ethernets().Items()[0].Ipv6Addresses().Items()[0].Name()

	addFlow := func(name, txName, rxName string, isV6 bool, dstIP string) {
		flow := top.Flows().Add().SetName(name)
		flow.TxRx().Device().SetTxNames([]string{txName}).SetRxNames([]string{rxName})
		flow.Rate().SetPps(l1FlowPps)
		flow.Size().SetFixed(l1FlowSize)
		flow.Metrics().SetEnable(true)
		eth := flow.Packet().Add().Ethernet()
		eth.Src().SetValue(l1ATEPort2Attrs.MAC)
		if isV6 {
			ip6 := flow.Packet().Add().Ipv6()
			ip6.Src().SetValue(l1ATEPort2Attrs.IPv6)
			ip6.Dst().SetValue(dstIP)
		} else {
			ip4 := flow.Packet().Add().Ipv4()
			ip4.Src().SetValue(l1ATEPort2Attrs.IPv4)
			ip4.Dst().SetValue(dstIP)
		}
	}

	flowNames := []string{"l1V4PosFlow", "l1V6PosFlow"}
	addFlow("l1V4PosFlow", srcV4, netV4.Name(), false, l1AdvV4Dst)
	addFlow("l1V6PosFlow", srcV6, netV6.Name(), true, l1AdvV6Dst)

	if includeDeadFlows {
		addFlow("l1V4DeadFlow", srcV4, netV4.Name(), false, l1DeadV4Dst)
		addFlow("l1V6DeadFlow", srcV6, netV6.Name(), true, l1DeadV6Dst)
		flowNames = append(flowNames, "l1V4DeadFlow", "l1V6DeadFlow")
	}

	return top, flowNames
}

func runOTGFlowsAndWaitL1(t *testing.T, otgClient *otg.OTG, flowNames []string, minTxPkts uint64, timeout time.Duration) {
	t.Helper()
	otgClient.StartTraffic(t)
	stopped := false
	defer func() {
		if !stopped {
			otgClient.StopTraffic(t)
		}
	}()
	for _, flowName := range flowNames {
		if _, ok := gnmi.Watch(t, otgClient, gnmi.OTG().Flow(flowName).Counters().OutPkts().State(), timeout, func(v *ygnmi.Value[uint64]) bool {
			gotPkts, present := v.Val()
			return present && gotPkts >= minTxPkts
		}).Await(t); !ok {
			t.Fatalf("Flow %s did not transmit %d packets within %v", flowName, minTxPkts, timeout)
		}
	}
	otgClient.StopTraffic(t)
	stopped = true
	for _, flowName := range flowNames {
		if _, ok := gnmi.Watch(t, otgClient, gnmi.OTG().Flow(flowName).Transmit().State(), time.Minute, func(v *ygnmi.Value[bool]) bool {
			tx, present := v.Val()
			return present && !tx
		}).Await(t); !ok {
			t.Errorf("Flow %s did not stop transmitting within 1 minute", flowName)
		}
	}
}

func verifyAFTIPv4RouteL1(t *testing.T, dut *ondatra.DUTDevice, prefix, wantNH string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	_, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(prefix).State(), time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
		entry, present := val.Val()
		if !present || entry == nil || entry.GetPrefix() != prefix {
			return false
		}
		if entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS {
			return false
		}
		nhgVal := gnmi.Lookup(t, dut, afts.NextHopGroup(entry.GetNextHopGroup()).State())
		nhg, nhgPresent := nhgVal.Val()
		if !nhgPresent || nhg == nil {
			return false
		}
		for idx := range nhg.NextHop {
			nhVal := gnmi.Lookup(t, dut, afts.NextHop(idx).State())
			if nh, nhPresent := nhVal.Val(); nhPresent && nh != nil && nh.GetIpAddress() == wantNH {
				return true
			}
		}
		return false
	}).Await(t)
	if !ok {
		t.Errorf("IPv4 AFT entry %s via ISIS with next-hop %s was not installed", prefix, wantNH)
	}
}

func verifyAFTIPv6RouteL1(t *testing.T, dut *ondatra.DUTDevice, prefix, wantGlobalNH string) {
	t.Helper()
	afts := gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Afts()
	_, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(prefix).State(), time.Minute, func(val *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
		entry, present := val.Val()
		if !present || entry == nil || entry.GetPrefix() != prefix {
			return false
		}
		if entry.GetOriginProtocol() != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS {
			return false
		}
		nhgVal := gnmi.Lookup(t, dut, afts.NextHopGroup(entry.GetNextHopGroup()).State())
		nhg, nhgPresent := nhgVal.Val()
		if !nhgPresent || nhg == nil {
			return false
		}
		for idx := range nhg.NextHop {
			nhVal := gnmi.Lookup(t, dut, afts.NextHop(idx).State())
			if nh, nhPresent := nhVal.Val(); nhPresent && nh != nil {
				ip := net.ParseIP(nh.GetIpAddress())
				if ip != nil && (nh.GetIpAddress() == wantGlobalNH || ip.IsLinkLocalUnicast()) {
					return true
				}
			}
		}
		return false
	}).Await(t)
	if !ok {
		t.Errorf("IPv6 AFT entry %s via ISIS pointing to ATE port 1 (%s or link-local) was not installed", prefix, wantGlobalNH)
	}
}

// watchL1LSDBDualModeL1 watches Level-1 LSDB entries concurrently with default (TARGET_DEFINED)
// and periodic SAMPLE (5s) gNMI streams, cancelling both as soon as either satisfies pred.
func watchL1LSDBDualModeL1(
	ctx context.Context,
	dutClient *ygnmi.Client,
	q ygnmi.WildcardQuery[*oc.NetworkInstance_Protocol_Isis_Level_Lsp],
	timeout time.Duration,
	pred func(streamName string, v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) bool,
) (bool, []string) {
	watchCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type streamSpec struct {
		name string
		opts []ygnmi.Option
	}
	streams := []streamSpec{
		{name: "target-defined"},
		{
			name: "sample-5s",
			opts: []ygnmi.Option{
				ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
				ygnmi.WithSampleInterval(5 * time.Second),
			},
		},
	}

	var mu sync.Mutex
	matched := false
	streamErrs := make([]string, len(streams))
	var wg sync.WaitGroup

	for i, s := range streams {
		wg.Add(1)
		go func(idx int, spec streamSpec) {
			defer wg.Done()
			_, err := ygnmi.WatchAll(watchCtx, dutClient, q, func(v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) error {
				if pred(spec.name, v) {
					mu.Lock()
					matched = true
					mu.Unlock()
					cancel()
					return nil
				}
				return ygnmi.Continue
			}, spec.opts...).Await()
			if err != nil {
				mu.Lock()
				streamErrs[idx] = fmt.Sprintf("%s=%v", spec.name, err)
				mu.Unlock()
			}
		}(i, s)
	}

	wg.Wait()
	return matched, streamErrs
}

// TestLevel1AdjacencyAndRouting implements RT-2.1.7 (Level-1 adjacency, telemetry, and dual-stack routing)
// and RT-2.1.8 (Level-1 Area-ID mismatch negative test) without relying on deprecated isissession.
func TestLevel1AdjacencyAndRouting(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")
	otgClient := ate.OTG()
	dutPort1 := dut.Port(t, "port1")
	dni := deviations.DefaultNetworkInstance(dut)
	isisIntfName := l1ISISInterfaceName(dut, dutPort1.Name())
	isisRoot := gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, l1ISISInstance).Isis()
	port1ISIS := isisRoot.Interface(isisIntfName)
	missingValueForDefaults := deviations.MissingValueForDefaults(dut)

	// Cleanup registered before mutating DUT/ATE state (RT-2.1.7 Step 7 & RT-2.1.8 Step 5).
	otgStarted := false
	dutISISConfigured := false
	t.Cleanup(func() {
		t.Log("Cleanup: Stopping ATE protocols and deleting DUT IS-IS Level-1 configuration")
		if otgStarted {
			otgClient.StopProtocols(t)
		}
		if dutISISConfigured {
			gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(dni).Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS, l1ISISInstance).Config())
		}
	})

	// RT-2.1.7 Step 1 & Step 2: Configure DUT interfaces and self-contained IS-IS Level-1 before starting ATE.
	configureDUTInterfacesL1(t, dut)
	configureDUTISISL1(t, dut, dutPort1.Name())
	dutISISConfigured = true

	dutClient, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.ID()))
	if err != nil {
		t.Fatalf("Unable to create ygnmi client for %v: %v", dut, err)
	}

	var spfBefore uint32
	t.Run("RT-2.1.7_Level1_Adjacency_Telemetry_And_Routing", func(t *testing.T) {
		// Step 3: Verify configuration readback and pre-adjacency baseline counters.
		t.Log("RT-2.1.7 Step 3: Verifying DUT IS-IS Level-1 configuration state and pre-adjacency counters")
		deadline := time.Now().Add(time.Minute)
		configChecks := []check.Validator{
			check.Equal(isisRoot.Global().Net().State(), []string{fmt.Sprintf("%s.%s.00", l1AreaID, l1DUTSysID)}),
			check.Equal(isisRoot.Global().LevelCapability().State(), oc.Isis_LevelType_LEVEL_1),
			check.Equal(port1ISIS.Enabled().State(), true),
			check.Equal(port1ISIS.CircuitType().State(), oc.Isis_CircuitType_POINT_TO_POINT),
			EqualToDefault(port1ISIS.Level(1).Enabled().State(), true, missingValueForDefaults),
		}
		if !deviations.ISISMetricStyleTelemetryUnsupported(dut) {
			configChecks = append(configChecks, check.Equal(isisRoot.Level(1).MetricStyle().State(), oc.Isis_MetricStyle_WIDE_METRIC))
		}
		if deviations.ISISLevelEnabled(dut) {
			configChecks = append(configChecks, check.Equal(isisRoot.Level(1).Enabled().State(), true))
		}
		if deviations.MissingIsisInterfaceAfiSafiEnable(dut) {
			configChecks = append(configChecks,
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(port1ISIS.Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		} else {
			configChecks = append(configChecks,
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV4, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
				check.Equal(isisRoot.Global().Af(oc.IsisTypes_AFI_TYPE_IPV6, oc.IsisTypes_SAFI_TYPE_UNICAST).Enabled().State(), true),
			)
		}
		for _, vd := range configChecks {
			if err := vd.AwaitUntil(deadline, dutClient); err != nil {
				t.Errorf("Config state readback failed for %s: %v", vd.Path(), err)
			}
		}

		if val := gnmi.Lookup(t, dut, isisRoot.Level(1).SystemLevelCounters().SpfRuns().State()); val.IsPresent() {
			spfBefore, _ = val.Val()
		}
		pCounts := port1ISIS.Level(1).PacketCounters()
		logL1DropCounters := func(stage string) {
			if pcVal, err := ygnmi.Lookup(context.Background(), dutClient, pCounts.State()); err == nil && pcVal.IsPresent() {
				if pc, _ := pcVal.Val(); pc != nil {
					t.Logf("RT-2.1.7 Level-1 packet drop counters (%s): iih=%d lsp=%d csnp=%d psnp=%d",
						stage,
						pc.GetIih().GetDropped(),
						pc.GetLsp().GetDropped(),
						pc.GetCsnp().GetDropped(),
						pc.GetPsnp().GetDropped(),
					)
				}
			}
		}
		if err := EqualToDefault(port1ISIS.CircuitCounters().AdjNumber().State(), uint32(0), missingValueForDefaults).AwaitUntil(deadline, dutClient); err != nil {
			t.Errorf("Baseline counter check failed for adj-number: %v", err)
		}
		logL1DropCounters("pre-adjacency")

		// Step 4: Configure and start ATE port 1 IS-IS Level-1 session and resolve ARP/ND.
		t.Log("RT-2.1.7 Step 4: Starting ATE port 1 IS-IS Level-1 session (matching Area 49.0001) and resolving ARP/ND")
		top, flowNames := buildOTGL1Config(t, ate, l1AreaID, true)
		otgClient.PushConfig(t, top)
		otgClient.StartProtocols(t)
		otgStarted = true
		otgutils.WaitForARP(t, otgClient, top, "IPv4")
		otgutils.WaitForARP(t, otgClient, top, "IPv6")

		// Step 5: Verify Level-1 adjacency state, LSDB entry, and counters.
		t.Log("RT-2.1.7 Step 5: Verifying Level-1 adjacency UP state, LSDB entry, and healthy counters")
		adjQuery := port1ISIS.Level(1).AdjacencyAny().AdjacencyState().State()
		gotAdj, ok := gnmi.WatchAll(t, dut, adjQuery, 2*time.Minute, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			state, present := v.Val()
			return present && state == oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t)
		if !ok {
			t.Fatalf("IS-IS Level-1 adjacency did not reach UP on %s", isisIntfName)
		}
		sysID := l1ATESysIDDotted
		if gotAdj != nil && gotAdj.Path != nil {
			for _, elem := range gotAdj.Path.GetElem() {
				if id, exists := elem.GetKey()["system-id"]; exists && id != "" {
					sysID = id
				}
			}
		}

		if normalizeISISID(sysID) != normalizeISISID(l1ATESysIDDotted) {
			t.Errorf("Unexpected Level-1 neighbor system-id on %s: got %s, want %s", isisIntfName, sysID, l1ATESysIDDotted)
		}

		deadline = time.Now().Add(time.Minute)
		adj := port1ISIS.Level(1).Adjacency(sysID)
		for _, vd := range []check.Validator{
			check.Equal(adj.AdjacencyState().State(), oc.Isis_IsisInterfaceAdjState_UP),
			check.Equal(adj.SystemId().State(), sysID),
			check.Equal(adj.NeighborCircuitType().State(), oc.Isis_LevelType_LEVEL_1),
			check.Predicate(adj.AreaAddress().State(), fmt.Sprintf("want area %s", l1AreaID), func(areas []string) bool {
				return slices.Contains(areas, l1AreaID)
			}),
			check.Equal(adj.NeighborIpv4Address().State(), l1ATEPort1Attrs.IPv4),
			check.Predicate(adj.NeighborIpv6Address().State(), "want valid IPv6 address", func(got string) bool {
				ip := net.ParseIP(got)
				return ip != nil && ip.To16() != nil
			}),
			check.Predicate(adj.Nlpid().State(), "want IPV4 and IPV6 NLPIDs", func(got []oc.E_Adjacency_Nlpid) bool {
				return slices.Contains(got, oc.Adjacency_Nlpid_IPV4) && slices.Contains(got, oc.Adjacency_Nlpid_IPV6)
			}),
			check.NotEqual(adj.UpTimestamp().State(), uint64(0)),
		} {
			if err := vd.AwaitUntil(deadline, dutClient); err != nil {
				t.Errorf("Level-1 adjacency telemetry check failed for %s: %v", vd.Path(), err)
			}
		}

		// Verify ATE port 1 Level-1 LSP appears in DUT Level-1 LSDB.
		wantATELSP := normalizeISISID(l1ATESysIDDotted + ".00-00")
		var lsdbMu sync.Mutex
		seenLSPs := map[string]struct{}{}
		var matchedLSDBLog string
		var matchedLSDB bool
		ok, streamErrs := watchL1LSDBDualModeL1(context.Background(), dutClient, isisRoot.Level(1).LspAny().State(), time.Minute, func(streamName string, v *ygnmi.Value[*oc.NetworkInstance_Protocol_Isis_Level_Lsp]) bool {
			var lspKey string
			if v != nil && v.Path != nil {
				for _, elem := range v.Path.GetElem() {
					if id, exists := elem.GetKey()["lsp-id"]; exists && id != "" {
						lspKey = id
					}
				}
			}
			lsp, present := v.Val()
			if !present || lsp == nil {
				return false
			}
			if lspKey == "" {
				lspKey = lsp.GetLspId()
			}
			if lspKey != "" {
				lsdbMu.Lock()
				seenLSPs[lspKey] = struct{}{}
				lsdbMu.Unlock()
			}
			id := lsp.GetLspId()
			if id == "" {
				id = lspKey
			}
			if normalizeISISID(id) != wantATELSP {
				return false
			}
			if !deviations.ISISLspMetadataLeafsUnsupported(dut) && lsp.GetPduType() != oc.Lsp_PduType_UNSET && lsp.GetPduType() != oc.Lsp_PduType_LEVEL_1 {
				return false
			}
			lsdbMu.Lock()
			if !matchedLSDB {
				matchedLSDB = true
				matchedLSDBLog = fmt.Sprintf("[%s] key=%s lsp-id=%s pdu-type=%v seq=%d", streamName, lspKey, lsp.GetLspId(), lsp.GetPduType(), lsp.GetSequenceNumber())
			}
			lsdbMu.Unlock()
			return true
		})
		if !ok {
			keys := make([]string, 0, len(seenLSPs))
			for k := range seenLSPs {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			t.Errorf("ATE port 1 Level-1 LSP (%s.00-00) not found in DUT Level-1 LSDB (seen keys: %v; streamErrs: %v)", l1ATESysIDDotted, keys, streamErrs)
		} else {
			t.Logf("Matched DUT Level-1 LSDB entry: %s", matchedLSDBLog)
		}

		// Verify post-adjacency counters.
		deadline = time.Now().Add(time.Minute)
		for _, vd := range []check.Validator{
			check.Equal(port1ISIS.CircuitCounters().AdjNumber().State(), uint32(1)),
			check.NotEqual(pCounts.Iih().Sent().State(), uint32(0)),
			check.NotEqual(pCounts.Iih().Received().State(), uint32(0)),
			check.NotEqual(pCounts.Lsp().Sent().State(), uint32(0)),
			check.NotEqual(pCounts.Lsp().Received().State(), uint32(0)),
			check.Predicate(isisRoot.Level(1).SystemLevelCounters().SpfRuns().State(), fmt.Sprintf("want > %d", spfBefore), func(got uint32) bool {
				return got > spfBefore
			}),
		} {
			if err := vd.AwaitUntil(deadline, dutClient); err != nil {
				t.Errorf("Post-adjacency Level-1 counter check failed for %s: %v", vd.Path(), err)
			}
		}
		logL1DropCounters("post-adjacency")

		// Step 6: Verify dual-stack AFT route installation and run end-to-end traffic.
		t.Log("RT-2.1.7 Step 6: Verifying dual-stack IPv4/IPv6 AFT routes and running traffic")
		verifyAFTIPv4RouteL1(t, dut, fmt.Sprintf("%s/%d", l1AdvV4Prefix, l1AdvV4Len), l1ATEPort1Attrs.IPv4)
		verifyAFTIPv6RouteL1(t, dut, fmt.Sprintf("%s/%d", l1AdvV6Prefix, l1AdvV6Len), l1ATEPort1Attrs.IPv6)

		runOTGFlowsAndWaitL1(t, otgClient, flowNames, l1PosMinPkts, 2*time.Minute)
		otgutils.LogFlowMetrics(t, otgClient, top)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V4PosFlow", 0, 0.99)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V6PosFlow", 0, 0.99)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V4DeadFlow", 100, 100)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V6DeadFlow", 100, 100)
	})

	t.Run("RT-2.1.8_Level1_Area_ID_Mismatch_Negative", func(t *testing.T) {
		// Step 1: Reconfigure ATE port 1 with mismatched Area ID 49.0002.
		t.Log("RT-2.1.8 Step 1: Reconfiguring ATE port 1 with mismatched Area ID 49.0002")
		otgClient.StopProtocols(t)
		mismatchTop, mismatchFlows := buildOTGL1Config(t, ate, l1MismatchAreaID, false)
		otgClient.PushConfig(t, mismatchTop)
		otgClient.StartProtocols(t)
		otgutils.WaitForARP(t, otgClient, mismatchTop, "IPv4")
		otgutils.WaitForARP(t, otgClient, mismatchTop, "IPv6")

		// Wait for prior adjacency to tear down before the 30-second negative observation window.
		if _, ok := gnmi.Watch(t, dut, port1ISIS.CircuitCounters().AdjNumber().State(), time.Minute, func(v *ygnmi.Value[uint32]) bool {
			n, present := v.Val()
			return !present || n == 0
		}).Await(t); !ok {
			t.Fatalf("Previous Level-1 adjacency did not clear after Area-ID change on ATE port 1")
		}

		// Step 2: Observe over a 30-second window that no Level-1 adjacency reaches UP.
		t.Log("RT-2.1.8 Step 2: Verifying Level-1 adjacency does not form under mismatched Area ID over 30s window")
		if _, formed := gnmi.WatchAll(t, dut, port1ISIS.Level(1).AdjacencyAny().AdjacencyState().State(), 30*time.Second, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			state, present := v.Val()
			return present && state == oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t); formed {
			t.Errorf("Unexpected IS-IS Level-1 adjacency reached UP under mismatched Area ID %s", l1MismatchAreaID)
		}
		if err := EqualToDefault(port1ISIS.CircuitCounters().AdjNumber().State(), uint32(0), missingValueForDefaults).Check(dutClient); err != nil {
			t.Errorf("Expected 0 active adjacencies under mismatched Area ID: %v", err)
		}

		// Step 3: Verify dual-stack routes are absent from AFT and traffic suffers 100% loss.
		t.Log("RT-2.1.8 Step 3: Verifying L1 routes are absent from AFT and traffic drops 100%")
		afts := gnmi.OC().NetworkInstance(dni).Afts()
		v4CIDR := fmt.Sprintf("%s/%d", l1AdvV4Prefix, l1AdvV4Len)
		v6CIDR := fmt.Sprintf("%s/%d", l1AdvV6Prefix, l1AdvV6Len)
		if _, ok := gnmi.Watch(t, dut, afts.Ipv4Entry(v4CIDR).State(), 30*time.Second, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv4Entry]) bool {
			return !v.IsPresent()
		}).Await(t); !ok {
			t.Errorf("IPv4 route %s still present in AFT during Level-1 Area-ID mismatch", v4CIDR)
		}
		if _, ok := gnmi.Watch(t, dut, afts.Ipv6Entry(v6CIDR).State(), 30*time.Second, func(v *ygnmi.Value[*oc.NetworkInstance_Afts_Ipv6Entry]) bool {
			return !v.IsPresent()
		}).Await(t); !ok {
			t.Errorf("IPv6 route %s still present in AFT during Level-1 Area-ID mismatch", v6CIDR)
		}

		runOTGFlowsAndWaitL1(t, otgClient, mismatchFlows, l1NegMinPkts, time.Minute)
		otgutils.LogFlowMetrics(t, otgClient, mismatchTop)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V4PosFlow", 100, 100)
		otgutils.ExpectedTrafficLoss(t, otgClient, "l1V6PosFlow", 100, 100)

		// Step 4: Restore matching Area ID 49.0001 and verify adjacency + route recovery.
		t.Log("RT-2.1.8 Step 4: Restoring matching Area ID 49.0001 and verifying Level-1 adjacency and route recovery")
		otgClient.StopProtocols(t)
		recoverTop, _ := buildOTGL1Config(t, ate, l1AreaID, false)
		otgClient.PushConfig(t, recoverTop)
		otgClient.StartProtocols(t)
		otgutils.WaitForARP(t, otgClient, recoverTop, "IPv4")
		otgutils.WaitForARP(t, otgClient, recoverTop, "IPv6")

		if _, ok := gnmi.WatchAll(t, dut, port1ISIS.Level(1).AdjacencyAny().AdjacencyState().State(), 2*time.Minute, func(v *ygnmi.Value[oc.E_Isis_IsisInterfaceAdjState]) bool {
			state, present := v.Val()
			return present && state == oc.Isis_IsisInterfaceAdjState_UP
		}).Await(t); !ok {
			t.Fatalf("Level-1 adjacency failed to recover after restoring matching Area ID %s", l1AreaID)
		}
		verifyAFTIPv4RouteL1(t, dut, v4CIDR, l1ATEPort1Attrs.IPv4)
		verifyAFTIPv6RouteL1(t, dut, v6CIDR, l1ATEPort1Attrs.IPv6)
	})
}
