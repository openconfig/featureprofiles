// Copyright 2023 Google LLC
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

package gnmi_set_test

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"flag"

	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/schemaless"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"github.com/openconfig/ygot/ytypes"
)

var (
	// These flags skip unwanted test cases that can speed up development or debugging.
	skipRootOp      = flag.Bool("skip_root_op", false, "Skip RootOp test cases.")
	skipContainerOp = flag.Bool("skip_container_op", false, "Skip ContainerOp test cases.")
	skipItemOp      = flag.Bool("skip_item_op", false, "Skip ItemOp test cases.")

	// Experimental flags that will likely become a deviation.
	cannotDeleteVRF = flag.Bool("cannot_delete_vrf", true, "Device cannot delete VRF.") // See "Note about cannotDeleteVRF" below.
)

var (
	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: 30,
		IPv6:    "2001:0db8::192:0:2:1",
		IPv6Len: 126,
	}

	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "192.0.2.5",
		IPv4Len: 30,
		IPv6:    "2001:0db8::192:0:2:5",
		IPv6Len: 126,
	}
)

// Options are optional parameters to pass when deleting configs from the collected running config used in removeStatementsBetweenWords
type Options struct {
	interfaces []string
}

// breakout struct parameters define the speed and number of physical channels
type breakout struct {
	breakoutSpeed       oc.E_IfEthernet_ETHERNET_SPEED
	numPhysicalChannels *uint8
}

// showRunningConfig gets the running config from the router
func showRunningConfig(t testing.TB, dut *ondatra.DUTDevice) string {
	if ondatra.DUT(t, "dut").Vendor() == ondatra.CISCO {
		runningConfig, err := dut.RawAPIs().CLI(t).RunCommand(context.Background(), "show running-config")
		if err != nil {
			t.Fatalf("'show running-config' failed: %v", err)
		}
		return runningConfig.Output()
	}
	return ""
}

// Implementation Note
//
// Tests have three push variants: ItemOp, ContainerOp, and RootOp.
// The forEachPushOp construct allows us to share as much test code as possible, in a way
// that also preserves the baseline config of the DUT to avoid disrupting the management
// plane.
//
// While the test could modify the full config inside forEachPushOp, for each port and
// non-default VRF that Ondatra designates to the test, the test should do a pair of:
//
//   - DeleteInterface/GetOrCreateInterface
//   - DeleteNetworkInstance/GetOrCreateNetworkInstance (except the default VRF)
//
// So we can ensure that the content of these entities are reset to a clean slate and not
// polluted by the baseline.

// Note about cannotDeleteVRF
//
// If a device cannot delete a VRF, the initialization phase of a test will try to replace
// the VRF with an empty instance instead of deleting it, so the test is able to make
// progress.  Tests will still try to delete the VRF during cleanup.

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func TestGetSet(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	// Configuring basic interface and network instance as some devices only populate OC after configuration.
	gnmi.Replace(t, dut, gnmi.OC().Interface(p1.Name()).Config(), dutPort1.NewOCInterface(p1.Name(), dut))
	gnmi.Replace(t, dut, gnmi.OC().Interface(p2.Name()).Config(), dutPort2.NewOCInterface(p2.Name(), dut))
	gnmi.Update(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Config(), &oc.NetworkInstance{
		Name: ygot.String(deviations.DefaultNetworkInstance(dut)),
		Type: oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE,
	})

	scope := defaultPushScope(dut)

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		op.push(t, dut, config, scope)
		// TODO: after push, do a get again to check the config diff.
	})
}

func TestDeleteInterface(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	scope := defaultPushScope(dut)

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	q1 := gnmi.OC().Interface(p1.Name()).Description().State()
	q2 := gnmi.OC().Interface(p2.Name()).Description().State()

	const (
		want1 = "dut:port1"
		want2 = "dut:port2"
	)

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())
		intf1 := config.GetOrCreateInterface(p1.Name())
		intf1.Description = ygot.String(want1)
		intf1.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
		if deviations.InterfaceEnabled(dut) {
			intf1.Enabled = ygot.Bool(true)
		}
		intf2 := config.GetOrCreateInterface(p2.Name())
		intf2.Description = ygot.String(want2)
		intf2.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
		if deviations.InterfaceEnabled(dut) {
			intf2.Enabled = ygot.Bool(true)
		}

		op.push(t, dut, config, scope)

		t.Run("VerifyBeforeDelete", func(t *testing.T) {
			v1, ok := gnmi.Await(t, dut, q1, 60*time.Second, want1).Val()
			if !ok {
				t.Errorf("State got %v, want %v", v1, want1)
			}
			v2, ok := gnmi.Await(t, dut, q2, 60*time.Second, want2).Val()
			if !ok {
				t.Errorf("State got %v, want %v", v2, want2)
			}
		})

		t.Log("Delete Interfaces")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())

		if len(config.Interface) == 0 {
			config.Interface = nil
		}

		op.push(t, dut, config, scope)

		t.Run("VerifyAfterDelete", func(t *testing.T) {
			if v := gnmi.Lookup(t, dut, q1); v.IsPresent() {
				value, _ := v.Val()
				if value != "" {
					t.Errorf("State got unwanted %v", v)
				}
			}
			if v := gnmi.Lookup(t, dut, q2); v.IsPresent() {
				value, _ := v.Val()
				if value != "" {
					t.Errorf("State got unwanted %v", v)
				}
			}
		})
	})
}

func TestReuseIP(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	aggs := nextAggregates(t, dut, 2)
	agg1 := aggs[0]
	agg2 := aggs[1]

	t.Logf("Using dut:agg1 = %q, dut:agg2 = %q", agg1, agg2)

	scope := &pushScope{
		interfaces: []string{
			p1.Name(),
			p2.Name(),
			agg1,
			agg2,
		},
	}

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(agg1)
		configMember(config.GetOrCreateInterface(p1.Name()), agg1, dut)
		configAggregate(config.GetOrCreateInterface(agg1), &ip1, dut)

		config.DeleteInterface(p2.Name())
		config.DeleteInterface(agg2)
		configMember(config.GetOrCreateInterface(p2.Name()), agg2, dut)
		configAggregate(config.GetOrCreateInterface(agg2), &ip2, dut)

		op.push(t, dut, config, scope)

		t.Run("VerifyBeforeReuse", func(t *testing.T) {
			verifyMember(t, p1, agg1)
			verifyAggregate(t, dut, agg1, &ip1)

			verifyMember(t, p2, agg2)
			verifyAggregate(t, dut, agg2, &ip2)
		})

		t.Log("Modify Interfaces")

		config.Interface[p1.Name()].Ethernet.AggregateId = nil
		config.DeleteInterface(agg1)
		config.DeleteInterface(agg2)
		configAggregate(config.GetOrCreateInterface(agg2), &ip1, dut)

		op.push(t, dut, config, scope)

		t.Run("VerifyAfterReuse", func(t *testing.T) {
			verifyAggregate(t, dut, agg2, &ip1)
		})

		t.Log("Cleanup")

		config.Interface[p2.Name()].Ethernet.AggregateId = nil
		config.DeleteInterface(agg2)

		op.push(t, dut, config, scope)
	})
}

func TestSwapIPs(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	scope := defaultPushScope(dut)

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())
		ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
		ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)

		op.push(t, dut, config, scope)

		t.Run("VerifyBeforeSwap", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)
		})

		t.Log("Modify Interfaces")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())
		ip2.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
		ip1.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)

		op.push(t, dut, config, scope)

		t.Run("VerifyAfterSwap", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip2)
			verifyInterface(t, dut, p2.Name(), &ip1)
		})
	})
}

func TestDeleteNonExistingVRF(t *testing.T) {
	const vrf = "GREEN"

	dut := ondatra.DUT(t, "dut")
	scope := &pushScope{
		interfaces:       nil,
		networkInstances: []string{vrf},
	}

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		config.DeleteNetworkInstance(vrf)
		op.push(t, dut, config, scope)
	})
}

func TestDeleteNonDefaultVRF(t *testing.T) {
	const vrf = "BLUE"

	dut := ondatra.DUT(t, "dut")
	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	scope := &pushScope{
		interfaces:       []string{p1.Name(), p2.Name()},
		networkInstances: []string{vrf},
	}

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())

		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			op.push(t, dut, config, scope)
		} else {
			ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
			ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)
		}

		config.DeleteNetworkInstance(vrf)
		ni := config.GetOrCreateNetworkInstance(vrf)
		ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF

		id1 := attachInterface(dut, ni, p1.Name(), 0)
		id2 := attachInterface(dut, ni, p2.Name(), 0)

		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			op.push(t, dut, config, scope)
			ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
			ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)
		}
		op.push(t, dut, config, scope)

		t.Run("Verify", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)
			verifyAttachment(t, dut, vrf, id1, p1.Name())
			verifyAttachment(t, dut, vrf, id2, p2.Name())
		})

		t.Log("Cleanup")
		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			config.DeleteInterface(p1.Name())
			config.DeleteInterface(p2.Name())
		}
		config.DeleteNetworkInstance(vrf)
		op.push(t, dut, config, scope)

		t.Run("VerifyAfterCleanup", func(t *testing.T) {
			if v := gnmi.Lookup(t, dut, gnmi.OC().NetworkInstance(vrf).Config()); v.IsPresent() {
				t.Errorf("State got unwanted %v", v)
			}
		})
	})
}

func TestMoveInterface(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	t.Run("DefaultToNonDefaultVRF", func(t *testing.T) {
		testMoveInterfaceBetweenVRF(t, dut, deviations.DefaultNetworkInstance(dut), "BLUE")
	})
	t.Run("NonDefaultToNonDefaultVRF", func(t *testing.T) {
		testMoveInterfaceBetweenVRF(t, dut, "RED", "BLUE")
	})
}

func testMoveInterfaceBetweenVRF(t *testing.T, dut *ondatra.DUTDevice, firstVRF, secondVRF string) {
	defaultVRF := deviations.DefaultNetworkInstance(dut)

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")
	var id1, id2 string

	scope := &pushScope{
		interfaces:       []string{p1.Name(), p2.Name()},
		networkInstances: []string{firstVRF, secondVRF},
	}

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())
		if deviations.ReorderCallsForVendorCompatibilty(dut) && firstVRF != defaultVRF {
			// With deviations, IP config occurs after attaching interface to VRF.
		} else {
			ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
			ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)
		}

		if firstVRF != defaultVRF {
			config.DeleteNetworkInstance(firstVRF)
			ni := config.GetOrCreateNetworkInstance(firstVRF)
			ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF
			// add interface to firstVRF
			if deviations.ReorderCallsForVendorCompatibilty(dut) {
				id1 = attachInterface(dut, ni, p1.Name(), 0)
				id2 = attachInterface(dut, ni, p2.Name(), 0)
				op.push(t, dut, config, scope)
				ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
				ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)
			}
		}

		if !deviations.ReorderCallsForVendorCompatibilty(dut) {
			firstni := config.GetOrCreateNetworkInstance(firstVRF)
			id1 = attachInterface(dut, firstni, p1.Name(), 0)
			id2 = attachInterface(dut, firstni, p2.Name(), 0)
		}

		config.DeleteNetworkInstance(secondVRF)
		if *cannotDeleteVRF {
			ni := config.GetOrCreateNetworkInstance(secondVRF)
			ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF
		}

		op.push(t, dut, config, scope)

		t.Run("VerifyBeforeMove", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)
			// verify the added interface to first Non default VRF
			if !deviations.ReorderCallsForVendorCompatibilty(dut) || firstVRF != defaultVRF {
				verifyAttachment(t, dut, firstVRF, id1, p1.Name())
				verifyAttachment(t, dut, firstVRF, id2, p2.Name())
			}
			// We don't check /network-instances/network-instance/vlans/vlan/members because
			// these are for L2 switched ports, not L3 routed ports.
		})

		t.Log("Modify Attachment")

		if firstVRF != defaultVRF {
			// It is not necessary to explicitly remove the interface attachments since the VRF
			// is being deleted.
			// delete interface before deleting NI
			if deviations.ReorderCallsForVendorCompatibilty(dut) {
				config.DeleteInterface(p1.Name())
				config.DeleteInterface(p2.Name())
			}
			config.DeleteNetworkInstance(firstVRF)
		} else {
			// Delete interface from default NI before modifying the attachement
			if deviations.ReorderCallsForVendorCompatibilty(dut) {
				config.DeleteInterface(p1.Name())
				config.DeleteInterface(p2.Name())
			} else {
				// Remove just the interface attachments but keep the VRF.
				firstni := config.GetOrCreateNetworkInstance(firstVRF)
				firstni.DeleteInterface(id1)
				firstni.DeleteInterface(id2)
			}
		}
		op.push(t, dut, config, scope)

		secondni := config.GetOrCreateNetworkInstance(secondVRF)
		secondni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF
		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			id1 = attachInterface(dut, secondni, p1.Name(), 0)
			id2 = attachInterface(dut, secondni, p2.Name(), 0)
			op.push(t, dut, config, scope)
			ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
			ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)
		} else {
			attachInterface(dut, secondni, p1.Name(), 0)
			attachInterface(dut, secondni, p2.Name(), 0)
		}
		op.push(t, dut, config, scope)

		t.Run("VerifyAfterMove", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)
			verifyAttachment(t, dut, secondVRF, id1, p1.Name())
			verifyAttachment(t, dut, secondVRF, id2, p2.Name())
		})

		t.Log("Cleanup")
		// delete interface before deleting NI
		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			config.DeleteInterface(p1.Name())
			config.DeleteInterface(p2.Name())
		}
		config.DeleteNetworkInstance(secondVRF)

		op.push(t, dut, config, scope)
	})
}

func TestStaticProtocol(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	if deviations.SkipContainerOp(dut) {
		*skipContainerOp = true
	}
	if deviations.StaticRouteNextHopInterfaceRefUnsupported(dut) {
		t.Skip()
	}
	defaultVRF := deviations.DefaultNetworkInstance(dut)
	staticName := deviations.StaticProtocolName(dut)

	const (
		otherVRF  = "BLUE"
		unusedVRF = "RED"
		prefix1   = "198.51.100.0/24"
		prefix2   = "203.0.113.0/24"
		nhip1     = "192.0.2.2"
		nhip2     = "192.0.2.6"
	)

	p1 := dut.Port(t, "port1")
	p2 := dut.Port(t, "port2")

	sp := gnmi.OC().NetworkInstance(otherVRF).
		Protocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)
	q1 := sp.Static(prefix1).NextHop("0").InterfaceRef().Interface().State()
	q2 := sp.Static(prefix2).NextHop("0").InterfaceRef().Interface().State()

	scope := &pushScope{
		interfaces:       []string{p1.Name(), p2.Name()},
		networkInstances: []string{defaultVRF, otherVRF, unusedVRF},
	}

	forEachPushOp(t, dut, func(t *testing.T, op pushOp, config *oc.Root) {
		t.Log("Initialize")

		config.DeleteInterface(p1.Name())
		config.DeleteInterface(p2.Name())
		ip1.ConfigOCInterface(config.GetOrCreateInterface(p1.Name()), dut)
		ip2.ConfigOCInterface(config.GetOrCreateInterface(p2.Name()), dut)

		config.DeleteNetworkInstance(otherVRF)
		otherni := config.GetOrCreateNetworkInstance(otherVRF)
		otherni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF

		id1 := attachInterface(dut, otherni, p1.Name(), 0)
		id2 := attachInterface(dut, otherni, p2.Name(), 0)

		protocol := otherni.GetOrCreateProtocol(oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_STATIC, staticName)

		nh1 := protocol.GetOrCreateStatic(prefix1).GetOrCreateNextHop("0")
		nh1.NextHop = oc.UnionString(nhip1)
		nh1.GetOrCreateInterfaceRef().Interface = ygot.String(p1.Name())

		nh2 := protocol.GetOrCreateStatic(prefix2).GetOrCreateNextHop("0")
		nh2.NextHop = oc.UnionString(nhip2)
		nh2.GetOrCreateInterfaceRef().Interface = ygot.String(p2.Name())

		ni := config.GetOrCreateNetworkInstance(defaultVRF)
		ni.DeleteInterface(id1)
		ni.DeleteInterface(id2)

		// Avoid cascading failure when trying to remove unusedVRF leftover from
		// TestMoveInterface.
		config.DeleteNetworkInstance(unusedVRF)
		if *cannotDeleteVRF {
			ni := config.GetOrCreateNetworkInstance(unusedVRF)
			ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF
		}

		op.push(t, dut, config, scope)

		t.Run("VerifyBeforeModify", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)

			v1 := gnmi.Lookup(t, dut, q1)
			if deviations.SkipStaticNexthopCheck(dut) {

				q2 := sp.Static(prefix1).NextHopAny().InterfaceRef().Interface().State()
				val := gnmi.LookupAll(t, dut, q2)
				if len(val) > 0 {
					v1 = val[0]
				} else {
					t.Fatalf("Did not receive output for static nexthop lookup")
				}
			}
			if got, ok := v1.Val(); !ok || got != p1.Name() {
				t.Errorf("State got %v, want %v", v1, p1.Name())
			} else {
				t.Logf("Verified %v", v1)
			}
			v2 := gnmi.Lookup(t, dut, q2)
			if deviations.SkipStaticNexthopCheck(dut) {

				q3 := sp.Static(prefix2).NextHopAny().InterfaceRef().Interface().State()
				val := gnmi.LookupAll(t, dut, q3)
				if len(val) > 0 {
					v2 = val[0]
				} else {
					t.Fatalf("Did not receive output for static nexthop lookup")
				}
			}
			if got, ok := v2.Val(); !ok || got != p2.Name() {
				t.Errorf("State got %v, want %v", v2, p2.Name())
			} else {
				t.Logf("Verified %v", v2)
			}
		})

		t.Log("Modify Static Protocol")

		nh1.NextHop = oc.UnionString(nhip2)
		nh1.InterfaceRef.Interface = ygot.String(p2.Name())
		nh2.NextHop = oc.UnionString(nhip1)
		nh2.InterfaceRef.Interface = ygot.String(p1.Name())

		op.push(t, dut, config, scope)

		t.Run("VerifyAfterModify", func(t *testing.T) {
			verifyInterface(t, dut, p1.Name(), &ip1)
			verifyInterface(t, dut, p2.Name(), &ip2)

			v1 := gnmi.Lookup(t, dut, q1)
			if deviations.SkipStaticNexthopCheck(dut) {

				q2 := sp.Static(prefix1).NextHopAny().InterfaceRef().Interface().State()
				val := gnmi.LookupAll(t, dut, q2)
				if len(val) > 0 {
					v1 = val[0]
				} else {
					t.Fatalf("Did not receive output for static nexthop lookup")
				}
			}
			if got, ok := v1.Val(); !ok || got != p2.Name() {
				t.Errorf("State got %v, want %v", v1, p2.Name())
			} else {
				t.Logf("Verified %v", v1)
			}
			v2 := gnmi.Lookup(t, dut, q2)
			if deviations.SkipStaticNexthopCheck(dut) {

				q3 := sp.Static(prefix2).NextHopAny().InterfaceRef().Interface().State()
				val := gnmi.LookupAll(t, dut, q3)
				if len(val) > 0 {
					v2 = val[0]
				} else {
					t.Fatalf("Did not receive output for static nexthop lookup")
				}
			}
			if got, ok := v2.Val(); !ok || got != p1.Name() {
				t.Errorf("State got %v, want %v", v2, p1.Name())
			} else {
				t.Logf("Verified %v", v2)
			}
		})

		t.Log("Cleanup")
		// delete interface before deleting NI
		if deviations.ReorderCallsForVendorCompatibilty(dut) {
			config.DeleteInterface(p1.Name())
			config.DeleteInterface(p2.Name())
		}
		config.DeleteNetworkInstance(otherVRF)
		config.DeleteNetworkInstance(unusedVRF)
		op.push(t, dut, config, scope)
	})
}

// Test Utilities for the Test Plan

var (
	ip1 = attrs.Attributes{IPv4: "192.0.2.1", IPv4Len: 30}
	ip2 = attrs.Attributes{IPv4: "192.0.2.5", IPv4Len: 30}
)

const (
	ethernetCsmacd = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	ieee8023adLag  = oc.IETFInterfaces_InterfaceType_ieee8023adLag
)

var numRE = regexp.MustCompile(`(\d+)`)

// runJuniperCLI runs Junos CLI commands over SSH and returns the output.
//
// Configuration pushed with gNMI (including origin "cli") is stored in the Junos dynamic
// config-namespace, which cannot read or remove statements of the committed (static)
// configuration, so the CLI is used instead.  Commands run by root over SSH start in the
// shell, so they are wrapped with "cli -c".
func runJuniperCLI(t *testing.T, dut *ondatra.DUTDevice, cmds ...string) string {
	t.Helper()
	cmd := "cli -c '" + strings.ReplaceAll(strings.Join(cmds, "; "), "'", `'\''`) + "'"
	t.Logf("Running CLI command: %s", cmd)
	res, err := dut.RawAPIs().CLI(t).RunCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("CLI command %q failed: %v", cmd, err)
	}
	if res.Error() != "" {
		t.Fatalf("CLI command %q failed: %s, output:\n%s", cmd, res.Error(), res.Output())
	}
	return res.Output()
}

// runJuniperConfigCLI applies Junos configuration-mode commands and commits them.  The commit
// is retried while the configuration database is locked, for example by a gNMI commit that is
// still in progress.
func runJuniperConfigCLI(t *testing.T, dut *ondatra.DUTDevice, cmds ...string) {
	t.Helper()
	const attempts = 12
	for i := 1; ; i++ {
		out := runJuniperCLI(t, dut, append(append([]string{"configure private"}, cmds...), "commit and-quit")...)
		t.Logf("CLI output:\n%s", out)
		if strings.Contains(out, "commit complete") && !strings.Contains(out, "error:") {
			return
		}
		if i == attempts || !strings.Contains(out, "configuration database locked") {
			t.Fatalf("CLI config %q did not commit, output:\n%s", cmds, out)
		}
		t.Logf("Configuration database locked, retrying in 10s (attempt %d of %d)", i, attempts)
		time.Sleep(10 * time.Second)
	}
}

// juniperDescription is a committed CLI description of an interface: the configuration path
// of the statement (for example "interfaces et-0/0/1 description" or
// "groups <group> interfaces et-0/0/1 description") and its value as shown by "display set".
type juniperDescription struct {
	path  string
	value string
}

// juniperInterfaceDescriptions returns the committed CLI descriptions of the given interfaces,
// whether configured directly or inherited from a configuration group, using one CLI command.
func juniperInterfaceDescriptions(t *testing.T, dut *ondatra.DUTDevice, intfs ...string) []juniperDescription {
	t.Helper()
	wanted := map[string]bool{}
	for _, intf := range intfs {
		wanted[intf] = true
	}
	var descs []juniperDescription
	for _, line := range strings.Split(runJuniperCLI(t, dut, "show configuration | display set | match description"), "\n") {
		f := strings.Fields(line)
		i := 1 // set interfaces <intf> description <value>
		if len(f) > 3 && f[1] == "groups" {
			i = 3 // set groups <group> interfaces <intf> description <value>
		}
		if len(f) < i+4 || f[0] != "set" || f[i] != "interfaces" || !wanted[f[i+1]] || f[i+2] != "description" {
			continue
		}
		path := strings.Join(f[1:i+3], " ")
		descs = append(descs, juniperDescription{
			path:  path,
			value: strings.TrimPrefix(strings.TrimSpace(line), "set "+path+" "),
		})
	}
	return descs
}

// removeJuniperInterfaceDescriptions deletes the committed CLI descriptions of the given
// interfaces on Junos and restores them when the test finishes.
//
// On Junos, the committed CLI configuration (including configuration inherited from groups)
// takes precedence over OpenConfig configuration pushed through gNMI.  A baseline description
// would therefore mask the description set by the test and would remain in state after the
// test deletes the interface config.
func removeJuniperInterfaceDescriptions(t *testing.T, dut *ondatra.DUTDevice, intfs ...string) {
	t.Helper()
	descs := juniperInterfaceDescriptions(t, dut, intfs...)
	if len(descs) == 0 {
		t.Logf("No CLI configured description found on %v", intfs)
		return
	}
	var delCmds, restoreCmds []string
	for _, d := range descs {
		t.Logf("Removing CLI configured description: %s %s", d.path, d.value)
		delCmds = append(delCmds, "delete "+d.path)
		restoreCmds = append(restoreCmds, "set "+d.path+" "+d.value)
	}
	// Registered before the change so the original descriptions are restored even if it fails.
	t.Cleanup(func() {
		t.Logf("Restoring CLI configured descriptions: %v", restoreCmds)
		runJuniperConfigCLI(t, dut, restoreCmds...)
	})
	runJuniperConfigCLI(t, dut, delCmds...)
}

// nextAggregates is like netutil.NextAggregateInterface but obtains multiple
// aggregate interfaces.
func nextAggregates(t *testing.T, dut *ondatra.DUTDevice, n int) []string {
	// netutil.NextAggregateInterface does not reserve an aggregate interface,
	// so it will return the same aggregate interface when called repeatedly.
	firstAgg := netutil.NextAggregateInterface(t, dut)
	start, err := strconv.Atoi(numRE.FindString(firstAgg))
	if err != nil {
		t.Fatalf("Cannot extract integer from %q: %v", firstAgg, err)
	}
	aggs := []string{firstAgg}
	for i := start + 1; i < start+n; i++ {
		agg := numRE.ReplaceAllStringFunc(firstAgg, func(_ string) string {
			return strconv.Itoa(i)
		})
		//some aggregate interface after firstAgg may already be present in the system.
		_, present := gnmi.Lookup(t, dut, gnmi.OC().Interface(agg).Name().State()).Val()
		if !present {
			aggs = append(aggs, agg)
		} else {
			n++
		}
	}
	return aggs
}

// configMember configures an interface as a member of aggID interface.
func configMember(i *oc.Interface, aggID string, dut *ondatra.DUTDevice) {
	if deviations.InterfaceEnabled(dut) {
		i.Enabled = ygot.Bool(true)
	}

	i.Type = ethernetCsmacd
	e := i.GetOrCreateEthernet()
	e.AggregateId = ygot.String(aggID)
}

// configAggregate configures an interface as a STATIC LAG interface.
func configAggregate(i *oc.Interface, a *attrs.Attributes, dut *ondatra.DUTDevice) {
	a.ConfigOCInterface(i, dut)

	// Overrides for LAG specific settings.
	i.Ethernet = nil
	i.Type = ieee8023adLag
	g := i.GetOrCreateAggregation()
	g.LagType = oc.IfAggregate_AggregationType_STATIC
}

// verifyMember verifies an interface as a member of aggID interface.
func verifyMember(t testing.TB, p *ondatra.Port, aggID string) {
	t.Helper()
	q := gnmi.OC().Interface(p.Name()).Ethernet().AggregateId().State()
	v, ok := gnmi.Await(t, p.Device(), q, 60*time.Second, aggID).Val()
	if !ok {
		t.Errorf("State got %v, want %v", v, aggID)
	}
}

// verifyAggregate verifies an interface as a STATIC LAG aggregate.
func verifyAggregate(t testing.TB, dev gnmi.DeviceOrOpts, aggID string, a *attrs.Attributes) {
	t.Helper()
	q := gnmi.OC().Interface(aggID).Aggregation().LagType().State()
	const want = oc.IfAggregate_AggregationType_STATIC
	v, ok := gnmi.Await(t, dev, q, 60*time.Second, want).Val()
	if !ok {
		t.Errorf("State got %v, want %v", v, want)
	}
	verifyInterface(t, dev, aggID, a)
}

// verifyInterface verifies the IP address configured on the interface.
func verifyInterface(t testing.TB, dev gnmi.DeviceOrOpts, name string, a *attrs.Attributes) {
	t.Helper()
	q := gnmi.OC().Interface(name).Subinterface(0).Ipv4().Address(a.IPv4).PrefixLength().State()
	v, ok := gnmi.Await(t, dev, q, 100*time.Second, a.IPv4Len).Val()
	if !ok {
		t.Errorf("State got %v, want %v", v, a.IPv4Len)
	} else {
		t.Logf("Verified %v", v)
	}
}

// attachInterface attaches an interface name and subinterface sub to a network instance.
func attachInterface(dut *ondatra.DUTDevice, ni *oc.NetworkInstance, name string, sub int) string {
	id := name // Possibly vendor specific?  May have to use sub.
	niface := ni.GetOrCreateInterface(id)
	niface.Interface = ygot.String(name)
	niface.Subinterface = ygot.Uint32(uint32(sub))
	if deviations.InterfaceRefInterfaceIDFormat(dut) {
		id = fmt.Sprintf("%s.%d", id, sub)
	}
	return id
}

// verifyAttachment verifies that an interface is attached to a VRF.  The id identifies
// the attachment returned by attachInterface, and name is the interface name.
func verifyAttachment(t testing.TB, dev gnmi.DeviceOrOpts, vrf string, id string, name string) {
	t.Helper()
	q := gnmi.OC().NetworkInstance(vrf).Interface(id).Interface().State()
	v, ok := gnmi.Await(t, dev, q, 60*time.Second, name).Val()
	if !ok {
		t.Errorf("State got %v, want %v", v, name)
	} else {
		t.Logf("Verified %v", v)
	}
}

// Test Utilities for Config Push

// defaultPushScope builds a push scope that includes the Ondatra reserved DUT ports and
// the default network instance.  This excludes the DUT ports that are not part of the
// testbed reservation.
func defaultPushScope(dut *ondatra.DUTDevice) *pushScope {
	var interfaces []string
	for _, port := range dut.Ports() {
		interfaces = append(interfaces, port.Name())
	}

	return &pushScope{
		interfaces:       interfaces,
		networkInstances: []string{deviations.DefaultNetworkInstance(dut)},
	}
}

// baselineConfig and baselineConfigOnce let us remember the baseline configuration when the
// test first starts and only initialize once in forEachPushOp.
var (
	baselineConfig     *oc.Root
	baselineConfigOnce sync.Once
)

// forEachPushOp calls a test function with item, container and root push strategies and
// its own copy of the baseline config to modify.  The test function can modify and push
// this config as many times as it wants.
func forEachPushOp(
	t *testing.T,
	dut *ondatra.DUTDevice,
	f func(t *testing.T, op pushOp, config *oc.Root),
) {
	if dut.Vendor() == ondatra.JUNIPER {
		var intfs []string
		for _, p := range dut.Ports() {
			intfs = append(intfs, p.Name())
		}
		removeJuniperInterfaceDescriptions(t, dut, intfs...)
	}
	baselineConfigOnce.Do(func() {
		baselineConfig = fptest.GetDeviceConfig(t, dut)
		for _, ni := range baselineConfig.NetworkInstance {
			for _, p := range ni.Protocol {
				if p.Bgp != nil {
					if p.Identifier != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_BGP {
						p.Bgp = nil
					} else if p.Bgp.Global != nil {
						p.Bgp.Global.UseMultiplePaths = nil
					}
				}
				if p.Identifier != oc.PolicyTypes_INSTALL_PROTOCOL_TYPE_ISIS {
					p.Isis = nil
				}
			}
			if ni.Type != oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE {
				ni.Mpls = nil
			}
			ni.SegmentRouting = nil
		}
		if baselineConfig.System != nil && baselineConfig.System.Ntp != nil {
			for _, s := range baselineConfig.System.Ntp.Server {
				s.Port = nil
			}
		}
		for _, i := range baselineConfig.Interface {
			if i.Type != oc.IETFInterfaces_InterfaceType_ieee8023adLag {
				i.Aggregation = nil
			}
			if i.Type != oc.IETFInterfaces_InterfaceType_l3ipvlan {
				i.RoutedVlan = nil
			}
			if i.Type != oc.IETFInterfaces_InterfaceType_ethernetCsmacd && i.Type != oc.IETFInterfaces_InterfaceType_ieee8023adLag {
				i.Ethernet = nil
			}
		}
		if baselineConfig.System != nil {
			baselineConfig.System.Utilization = nil
		}
		if baselineConfig.Acl != nil {
			for k, as := range baselineConfig.Acl.AclSet {
				if as.GetName() == "default-control-plane-acl" {
					delete(baselineConfig.Acl.AclSet, k)
				}
			}
		}
		baselineConfig.Sampling = nil
		baselineConfig.RoutingPolicy = nil
		baselineConfig.Qos = nil
	})

	for _, op := range []pushOp{
		itemOp{baselineConfig}, containerOp{baselineConfig}, rootOp{baselineConfig},
	} {
		t.Run(op.string(), func(t *testing.T) {
			if op.shouldSkip() {
				t.Skip()
			}
			config := fptest.CopyDeviceConfig(t, dut, baselineConfig)
			f(t, op, config)
		})
	}
}

// pushScope describe the config scope that the test case wants to modify.  This is for
// itemOp only; rootOp and containerOp ignore this.
type pushScope struct {
	interfaces       []string
	networkInstances []string
}

// pushOp describes a push operation.
type pushOp interface {
	string() string
	shouldSkip() bool
	push(t testing.TB, dev gnmi.DeviceOrOpts, config *oc.Root, scope *pushScope)
}

// rootOp pushes config using replace at root.
type rootOp struct{ base *oc.Root }

func (rootOp) string() string   { return "RootOp" }
func (rootOp) shouldSkip() bool { return *skipRootOp }

func (op rootOp) push(t testing.TB, dev gnmi.DeviceOrOpts, config *oc.Root, _ *pushScope) {
	t.Helper()
	fptest.WriteQuery(t, "RootOp", gnmi.OC().Config(), config)
	dut := ondatra.DUT(t, "dut")
	if deviations.AddMissingBaseConfigViaCli(dut) {
		if ondatra.DUT(t, "dut").Vendor() == ondatra.CISCO {
			addMissingConfigForRootReplace(t, dev, config)
		}
	} else {
		gnmi.Replace(t, dev, gnmi.OC().Config(), config)
	}
}

// containerOp pushes config using replace of containers of lists directly under root in
// the same SetRequest.
type containerOp struct{ base *oc.Root }

func (containerOp) string() string   { return "ContainerOp" }
func (containerOp) shouldSkip() bool { return *skipContainerOp }

func (op containerOp) push(t testing.TB, dev gnmi.DeviceOrOpts, config *oc.Root, _ *pushScope) {
	t.Helper()
	fptest.WriteQuery(t, "ContainerOp", gnmi.OC().Config(), config)

	batch := &gnmi.SetBatch{}
	if deviations.AddMissingBaseConfigViaCli(ondatra.DUT(t, "dut")) {
		if ondatra.DUT(t, "dut").Vendor() == ondatra.CISCO {
			supContainerConfig := addMissingConfigForContainerReplace(t, dev)
			for port, data := range supContainerConfig {
				gnmi.Update(t, ondatra.DUT(t, "dut"), gnmi.OC().Component(port).Config(), &oc.Component{
					Name: ygot.String(port),
				})
				bmode := &oc.Component_Port_BreakoutMode{}
				gp := bmode.GetOrCreateGroup(0)
				gp.BreakoutSpeed = data.breakoutSpeed
				gp.NumBreakouts = ygot.Uint8(*data.numPhysicalChannels + 1)
				bmp := gnmi.OC().Component(port).Port().BreakoutMode()
				gnmi.BatchReplace(batch, bmp.Config(), bmode)
				// Also set Name for each breakout child port to satisfy leafref constraints
				for i := 0; i < int(*data.numPhysicalChannels); i++ {
					childPortName := fmt.Sprintf("%s/%d", port, i)
					gnmi.Update(t, ondatra.DUT(t, "dut"), gnmi.OC().Component(childPortName).Config(), &oc.Component{
						Name: ygot.String(childPortName),
					})
				}
			}
		}
	}
	gnmi.BatchReplace(batch, interfacesQuery, &Interfaces{Interface: config.Interface})
	gnmi.BatchReplace(batch, networkInstancesQuery, &NetworkInstances{NetworkInstance: config.NetworkInstance})
	batch.Set(t, dev)
}

// itemOp pushes individual configuration items in the same SetRequest.
type itemOp struct{ base *oc.Root }

func (itemOp) string() string   { return "ItemOp" }
func (itemOp) shouldSkip() bool { return *skipItemOp }

func (op itemOp) push(t testing.TB, dev gnmi.DeviceOrOpts, config *oc.Root, scope *pushScope) {
	t.Helper()
	fptest.WriteQuery(t, "ItemOp", gnmi.OC().Config(), config)

	batch := &gnmi.SetBatch{}
	var out strings.Builder
	fmt.Fprintln(&out, "ItemOp SetRequest:")

	for _, iname := range scope.interfaces {
		iface := config.GetInterface(iname)
		if iface != nil {
			fmt.Fprintf(&out, "  - Replace interface: %s\n", iname)
			gnmi.BatchReplace(batch, gnmi.OC().Interface(iname).Config(), iface)
		} else {
			fmt.Fprintf(&out, "  - Delete interface: %s\n", iname)
			gnmi.BatchDelete(batch, gnmi.OC().Interface(iname).Config())
		}
	}

	for _, niname := range scope.networkInstances {
		ni := config.GetNetworkInstance(niname)
		if ni != nil {
			fmt.Fprintf(&out, "  - Replace network-instance: %s\n", niname)
			gnmi.BatchReplace(batch, gnmi.OC().NetworkInstance(niname).Config(), ni)
		} else {
			fmt.Fprintf(&out, "  - Delete network-instance: %s\n", niname)
			gnmi.BatchDelete(batch, gnmi.OC().NetworkInstance(niname).Config())
		}
	}

	t.Log(out.String())
	batch.Set(t, dev)
}

// Reusable container queries.  These are the ygnmi queries representing the uncompressed
// paths.  Normally, the ygnmi queries only provides the compressed paths.
var (
	interfacesQuery       ygnmi.ConfigQuery[*Interfaces]       // Path: /interfaces
	networkInstancesQuery ygnmi.ConfigQuery[*NetworkInstances] // Path: /network-instances
)

func init() {
	// TODO(wenovus): Remove this workaround using ygnmi's Map() API once
	// SetBatch is fixed for Map() API.
	interfacesQuery = ygnmi.NewConfigQuery[*Interfaces](
		"",
		false,
		true,
		true,
		false,
		false,
		false,
		createPS("/interfaces"),
		func(vgs ygot.ValidatedGoStruct) (*Interfaces, bool) {
			return new(Interfaces), true
		},
		func() ygot.ValidatedGoStruct {
			return nil
		},
		func() *ytypes.Schema { return nil },
		nil,
		nil,
	)
	networkInstancesQuery = ygnmi.NewConfigQuery[*NetworkInstances](
		"",
		false,
		true,
		true,
		false,
		false,
		false,
		createPS("/network-instances"),
		func(vgs ygot.ValidatedGoStruct) (*NetworkInstances, bool) {
			return new(NetworkInstances), true
		},
		func() ygot.ValidatedGoStruct {
			return nil
		},
		func() *ytypes.Schema { return nil },
		nil,
		nil,
	)
}

func createPS(path string) ygnmi.PathStruct {
	root := ygnmi.NewDeviceRootBase()
	root.PutCustomData(ygnmi.OriginOverride, "openconfig")

	var ps ygnmi.PathStruct = root
	protoPath, err := ygot.StringToStructuredPath(path)
	if err != nil {
		panic(err)
	}
	for _, elem := range protoPath.Elem {
		keys := map[string]interface{}{}
		for key, val := range elem.Key {
			keys[key] = val
		}
		ps = ygnmi.NewNodePath([]string{elem.Name}, keys, ps)
	}

	return ps
}

type Interfaces struct {
	Interface map[string]*oc.Interface `path:"interface" module:"openconfig-interfaces"`
}

func (*Interfaces) IsYANGGoStruct() {}

type NetworkInstances struct {
	NetworkInstance map[string]*oc.NetworkInstance `path:"network-instance" module:"openconfig-network-instance"`
}

func (*NetworkInstances) IsYANGGoStruct() {}

func removeStatementsBetweenWords(inputStr, startWord, endWord string, opts ...*Options) string {
	lines := strings.Split(inputStr, "\n")
	result := []string{}
	betweenWords := false
	var start bool
	for _, line := range lines {
		if strings.HasPrefix(line, startWord) {
			if len(opts) != 0 {
				for _, opt := range opts {
					for _, intf := range opt.interfaces {
						if strings.Contains(line, intf) {
							start = true
							betweenWords = true
							continue
						}
					}
				}
			} else {
				start = true
				betweenWords = true
				continue
			}
		}
		if strings.HasPrefix(line, endWord) {
			betweenWords = false
			if start == true {
				start = false
				continue
			}
		}
		if !betweenWords {
			result = append(result, line)
		}
	}
	return strings.Join(result, "\n")
}

func addMissingConfigForContainerReplace(t testing.TB, dev gnmi.DeviceOrOpts) map[string]breakout {
	intfsState := gnmi.GetAll(t, dev, gnmi.OC().InterfaceAny().State())
	breakoutPortsMap := make(map[string]breakout) // which holds map of optic: {BreakoutSpeed:10, NumBreakouts:4}
	port := make(map[string]uint8)
	var trackspeed oc.E_IfEthernet_ETHERNET_SPEED

	for _, intf := range intfsState {
		t.Logf("interface: %v", intf)
		if intf.HardwarePort == nil || intf.PhysicalChannel == nil {
			continue
		}
		hwp := intf.GetHardwarePort()
		t.Logf("Got hardware port: %s", hwp)
		hwpSplit := strings.Split(hwp, "Port")
		if len(hwpSplit) > 1 {
			hwp = hwpSplit[1]
			t.Logf("Got split hardware port: %s", hwp)
		} else {
			t.Log("Could not split hardware port")
		}

		name := intf.GetName()
		t.Logf("Getting port name: %s", hwp)
		nameSplit := strings.Split(name, "GigE")
		if len(nameSplit) > 1 {
			name = nameSplit[1]
			t.Logf("Got split name: %s", name)
		} else {
			t.Log("Could not split name")
		}

		channel := strconv.Itoa(int(intf.GetPhysicalChannel()[0]))

		if hwp+"/"+(channel) == name {
			var speed oc.E_IfEthernet_ETHERNET_SPEED

			_, keyExists := breakoutPortsMap[intf.GetHardwarePort()]
			if !keyExists && speed == oc.IfEthernet_ETHERNET_SPEED_UNSET {
				if intf.GetEthernet().PortSpeed.String() == "SPEED_100GB" {
					trackspeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_100GB
				} else if intf.GetEthernet().PortSpeed.String() == "SPEED_10GB" {
					trackspeed = oc.IfEthernet_ETHERNET_SPEED_SPEED_10GB
				}
			}

			numChannels := make([]*uint8, len(intf.GetPhysicalChannel()))
			truncated := uint8(intf.GetPhysicalChannel()[0])
			numChannels[0] = &truncated

			_, keyExists = port[intf.GetHardwarePort()]
			if !keyExists {
				breakoutPortsMap[intf.GetHardwarePort()] = breakout{numPhysicalChannels: numChannels[0], breakoutSpeed: trackspeed}
				port[intf.GetHardwarePort()] = 0
			}

			if port[intf.GetHardwarePort()] < *numChannels[0] {
				breakoutPortsMap[intf.GetHardwarePort()] = breakout{numPhysicalChannels: numChannels[0], breakoutSpeed: trackspeed}
				port[intf.GetHardwarePort()] = *numChannels[0]
			}
		}
	}
	return breakoutPortsMap
}

func addMissingConfigForRootReplace(t testing.TB, dev gnmi.DeviceOrOpts, config *oc.Root) {
	batch := &gnmi.SetBatch{}
	running := showRunningConfig(t, ondatra.DUT(t, "dut"))
	// editing config while removing NI and interface since it will be part of another replace call
	data := "hostname " + strings.Split(running, "hostname ")[1]
	modifiedStr := strings.Replace(data, "\r\n", "\n", -1)
	// remove interface config from the running configure
	fileString := removeStatementsBetweenWords(modifiedStr, "interface ", "!", &Options{interfaces: []string{"HundredGigE", "FourHundredGigE", "TenGigE", "Bundle-Ether", "Loopback", "MgmtEth0", "FortyGigE", "PTP0/RP"}})
	// remove router static config from the running config
	fileString = removeStatementsBetweenWords(fileString, "router static ", "!")
	// need to explicitly remove configured NI "BLUE" since it is still present in running config and will overwrite config parameter which doesn't set it
	fileString = removeStatementsBetweenWords(fileString, "vrf BLUE", "!")
	cliPath, err := schemaless.NewConfig[string]("", "cli")
	if err != nil {
		t.Fatalf("Failed to create CLI ygnmi query: %v", err)
	}
	gnmi.BatchReplace(batch, cliPath, fileString)
	gnmi.BatchReplace(batch, gnmi.OC().Config(), config)
	batch.Set(t, dev)
}
