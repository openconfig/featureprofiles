// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
// Package telemetry_interfaces_test implements "gNMI-1.28"
package telemetry_interfaces_test

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

// vendorSubIntfIndexMap maps vendor to the subinterface index used for testing.
var vendorSubIntfIndexMap = map[ondatra.Vendor]uint32{
	ondatra.JUNIPER: 0,
	ondatra.CISCO:   100,
	ondatra.NOKIA:   100,
	ondatra.ARISTA:  100,
}

// TestMain sets up the test environment.
func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

func testTelemetryInterfacesStateCounters(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	p := gnmi.OC()

	intfStatePassedCounters := make(map[string][]any)
	intfStateFailedCounters := make(map[string]string)

	for _, port := range ports {
		t.Logf("\n\n Iteration on port %s on DUT %s: \n\n", port, dut.Name())

		inOctets := p.Interface(port).Counters().InOctets().State()
		outOctets := p.Interface(port).Counters().OutOctets().State()
		inUnicastPkts := p.Interface(port).Counters().InUnicastPkts().State()
		outUnicastPkts := p.Interface(port).Counters().OutUnicastPkts().State()
		inBroadcastPkts := p.Interface(port).Counters().InBroadcastPkts().State()
		outBroadcastPkts := p.Interface(port).Counters().OutBroadcastPkts().State()
		inMulticastPkts := p.Interface(port).Counters().InMulticastPkts().State()
		outMulticastPkts := p.Interface(port).Counters().OutMulticastPkts().State()
		inDiscards := p.Interface(port).Counters().InDiscards().State()
		outDiscards := p.Interface(port).Counters().OutDiscards().State()
		inErrors := p.Interface(port).Counters().InErrors().State()
		outErrors := p.Interface(port).Counters().OutErrors().State()

		inOctetsKey := strings.Join([]string{port, "in-octets"}, ":")
		outOctetsKey := strings.Join([]string{port, "out-octets"}, ":")
		inUnicastPktsKey := strings.Join([]string{port, "in-unicast-pkts"}, ":")
		outUnicastPktsKey := strings.Join([]string{port, "out-unicast-pkts"}, ":")
		inBroadcastPktsKey := strings.Join([]string{port, "in-broadcast-pkts"}, ":")
		outBroadcastPktsKey := strings.Join([]string{port, "out-broadcast-pkts"}, ":")
		inMulticastPktsKey := strings.Join([]string{port, "in-multicast-pkts"}, ":")
		outMulticastPktsKey := strings.Join([]string{port, "out-multicast-pkts"}, ":")
		inDiscardsKey := strings.Join([]string{port, "in-discards"}, ":")
		outDiscardsKey := strings.Join([]string{port, "out-discards"}, ":")
		inErrorsKey := strings.Join([]string{port, "in-errors"}, ":")
		outErrorsKey := strings.Join([]string{port, "out-errors"}, ":")

		/* intfStatePassed: Key: port:leaf, Value: []any{isLeafPresent, leafValue} */
		intfStatePassedCounters[inOctetsKey] = []any{gnmi.Lookup(t, dut, inOctets).IsPresent()}
		intfStatePassedCounters[outOctetsKey] = []any{gnmi.Lookup(t, dut, outOctets).IsPresent()}
		intfStatePassedCounters[inUnicastPktsKey] = []any{gnmi.Lookup(t, dut, inUnicastPkts).IsPresent()}
		intfStatePassedCounters[outUnicastPktsKey] = []any{gnmi.Lookup(t, dut, outUnicastPkts).IsPresent()}
		intfStatePassedCounters[inBroadcastPktsKey] = []any{gnmi.Lookup(t, dut, inBroadcastPkts).IsPresent()}
		intfStatePassedCounters[outBroadcastPktsKey] = []any{gnmi.Lookup(t, dut, outBroadcastPkts).IsPresent()}
		intfStatePassedCounters[inMulticastPktsKey] = []any{gnmi.Lookup(t, dut, inMulticastPkts).IsPresent()}
		intfStatePassedCounters[outMulticastPktsKey] = []any{gnmi.Lookup(t, dut, outMulticastPkts).IsPresent()}
		intfStatePassedCounters[inDiscardsKey] = []any{gnmi.Lookup(t, dut, inDiscards).IsPresent()}
		intfStatePassedCounters[outDiscardsKey] = []any{gnmi.Lookup(t, dut, outDiscards).IsPresent()}
		intfStatePassedCounters[inErrorsKey] = []any{gnmi.Lookup(t, dut, inErrors).IsPresent()}
		intfStatePassedCounters[outErrorsKey] = []any{gnmi.Lookup(t, dut, outErrors).IsPresent()}

		for leaf, value := range intfStatePassedCounters {
			if value[0].(bool) && strings.Contains(leaf, port) {
				switch leaf {
				case inOctetsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inOctets))
				case outOctetsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outOctets))
				case inUnicastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inUnicastPkts))
				case outUnicastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outUnicastPkts))
				case inBroadcastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inBroadcastPkts))
				case outBroadcastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outBroadcastPkts))
				case inMulticastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inMulticastPkts))
				case outMulticastPktsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outMulticastPkts))
				case inDiscardsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inDiscards))
				case outDiscardsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outDiscards))
				case inErrorsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, inErrors))
				case outErrorsKey:
					intfStatePassedCounters[leaf] = append(intfStatePassedCounters[leaf], gnmi.Get(t, dut, outErrors))
				}

				// Check if the leaf value is present or not. nil, '', 0 or empty slice is considered as not present.
				if intfStatePassedCounters[leaf][1] == nil || (reflect.ValueOf(intfStatePassedCounters[leaf][1]).Kind() == reflect.Slice && reflect.ValueOf(intfStatePassedCounters[leaf][1]).Len() == 0) {
					intfStateFailedCounters[leaf] = fmt.Sprintf("value: '%v' is not as expected", intfStatePassedCounters[leaf][1])
				} else {
					t.Logf("[PASSED]: leaf: '%v' value: '%v' is as expected", leaf, intfStatePassedCounters[leaf][1])
				}
			} else if !value[0].(bool) && strings.Contains(leaf, port) {
				intfStateFailedCounters[leaf] = "is not present"
			}
		}
	}

	t.Logf("\n\n")
	for leaf, value := range intfStateFailedCounters {
		t.Errorf("[FAILED]: leaf: '%v' %v", leaf, value)
	}
	t.Logf("\n\n")
}

func testTelemetryInterfacesState(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	p := gnmi.OC()

	intfStatePassed := make(map[string][]any)
	intfStateFailed := make(map[string]string)

	for _, port := range ports {
		t.Logf("\n\n Iteration on port %s on DUT %s: \n\n", port, dut.Name())
		lastChange := p.Interface(port).LastChange().State()
		operStatus := p.Interface(port).OperStatus().State()
		adminStatus := p.Interface(port).AdminStatus().State()
		description := p.Interface(port).Description().State()

		lastChangeKey := strings.Join([]string{port, "last-change"}, ":")
		operStatusKey := strings.Join([]string{port, "oper-status"}, ":")
		adminStatusKey := strings.Join([]string{port, "admin-status"}, ":")
		descriptionKey := strings.Join([]string{port, "description"}, ":")

		/* intfStatePassed: Key: port:leaf, Value: []any{isLeafPresent, leafValue} */
		intfStatePassed[lastChangeKey] = []any{gnmi.Lookup(t, dut, lastChange).IsPresent()}
		intfStatePassed[operStatusKey] = []any{gnmi.Lookup(t, dut, operStatus).IsPresent()}
		intfStatePassed[adminStatusKey] = []any{gnmi.Lookup(t, dut, adminStatus).IsPresent()}
		intfStatePassed[descriptionKey] = []any{gnmi.Lookup(t, dut, description).IsPresent()}

		for leaf, value := range intfStatePassed {
			if value[0].(bool) && strings.Contains(leaf, port) {
				switch leaf {
				case lastChangeKey:
					intfStatePassed[leaf] = append(intfStatePassed[leaf], gnmi.Get(t, dut, lastChange))
				case operStatusKey:
					intfStatePassed[leaf] = append(intfStatePassed[leaf], gnmi.Get(t, dut, operStatus))
				case adminStatusKey:
					intfStatePassed[leaf] = append(intfStatePassed[leaf], gnmi.Get(t, dut, adminStatus))
				case descriptionKey:
					intfStatePassed[leaf] = append(intfStatePassed[leaf], gnmi.Get(t, dut, description))
				}
				// Check if the leaf value is present or not. nil, '', 0 or empty slice is considered as not present.
				if intfStatePassed[leaf][1] == nil || (reflect.ValueOf(intfStatePassed[leaf][1]).Kind() == reflect.Slice && reflect.ValueOf(intfStatePassed[leaf][1]).Len() == 0) {
					intfStateFailed[leaf] = fmt.Sprintf("value: '%v' is not as expected", intfStatePassed[leaf][1])
				} else {
					t.Logf("[PASSED]: leaf: '%v' value: '%v' is as expected", leaf, intfStatePassed[leaf][1])
				}
			} else if !value[0].(bool) && strings.Contains(leaf, port) {
				// intfStateFailed[leaf] = "is not present"
				// FIX: Skip failure for missing descriptions if the platform does not provide a default value.
				if strings.HasSuffix(leaf, "description") && deviations.MissingValueForDefaults(dut) {
					t.Logf("[SKIPPED]: leaf: '%v' is not present (expected on this platform)", leaf)
				} else {
					intfStateFailed[leaf] = "is not present"
				}
			}
		}
	}

	t.Logf("\n\n")
	for leaf, value := range intfStateFailed {
		t.Errorf("[FAILED]: leaf: '%v' %v", leaf, value)
	}
	t.Logf("\n\n")
}

func testTelemetryInterfacesAggregation(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	if len(ports) < 2 {
		t.Fatalf("Aggregation test requires at least two physical member interfaces, got %d", len(ports))
	}
	p := gnmi.OC()
	lagName := netutil.NextAggregateInterface(t, dut)
	lag := &oc.Interface{
		Name: ygot.String(lagName),
		Type: oc.IETFInterfaces_InterfaceType_ieee8023adLag,
		Aggregation: &oc.Interface_Aggregation{
			LagType: oc.IfAggregate_AggregationType_STATIC,
		},
	}
	originalAggregateIDs := make(map[string]string, len(ports))
	for _, port := range ports {
		aggregateID := p.Interface(port).Ethernet().AggregateId().Config()
		if id, present := gnmi.Lookup(t, dut, aggregateID).Val(); present {
			originalAggregateIDs[port] = id
		}
	}
	// Register the LAG cleanup first so it runs after member cleanup.
	t.Cleanup(func() {
		gnmi.Delete(t, dut, p.Interface(lagName).Config())
	})
	for _, port := range ports {
		aggregateID := p.Interface(port).Ethernet().AggregateId().Config()
		t.Cleanup(func() {
			if id, present := originalAggregateIDs[port]; present {
				gnmi.Update(t, dut, aggregateID, id)
			} else {
				gnmi.Delete(t, dut, aggregateID)
			}
		})
	}

	if !t.Run("test_interfaces_aggregation_config", func(t *testing.T) {
		// lag-type is configured on the logical aggregate interface, not a physical member.
		config := &oc.Root{
			Interface: map[string]*oc.Interface{lagName: lag},
		}
		for _, port := range ports {
			member := &oc.Interface{
				Name: ygot.String(port),
				Type: oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
				Ethernet: &oc.Interface_Ethernet{
					AggregateId: ygot.String(lagName),
				},
			}
			if deviations.InterfaceEnabled(dut) {
				member.Enabled = ygot.Bool(true)
			}
			config.Interface[port] = member
		}
		if deviations.AggregateAtomicUpdate(dut) {
			// Some platforms require the LAG and its members in one root update.
			gnmi.Update(t, dut, p.Config(), config)
			return
		}
		gnmi.Update(t, dut, p.Interface(lagName).Config(), lag)
		for _, port := range ports {
			gnmi.Update(t, dut, p.Interface(port).Config(), config.Interface[port])
		}
	}) {
		return
	}

	t.Run("test_interfaces_aggregation_state", func(t *testing.T) {
		lagType := p.Interface(lagName).Aggregation().LagType().Config()
		if got, ok := gnmi.Await(t, dut, lagType, time.Minute, oc.IfAggregate_AggregationType_STATIC).Val(); !ok {
			t.Errorf("%s aggregation/config/lag-type got %v, want STATIC", lagName, got)
		} else {
			t.Logf("%s aggregation/config/lag-type got %v", lagName, got)
		}

		members := p.Interface(lagName).Aggregation().Member().State()
		wantMembers := slices.Clone(ports)
		slices.Sort(wantMembers)
		value, ok := gnmi.Watch(t, dut, members, time.Minute, func(value *ygnmi.Value[[]string]) bool {
			got, present := value.Val()
			got = slices.Clone(got)
			slices.Sort(got)
			return present && slices.Equal(got, wantMembers)
		}).Await(t)
		var got []string
		var present bool
		if value != nil {
			got, present = value.Val()
		}
		t.Logf("%s aggregation/state/member got %v (present=%t), want %v", lagName, got, present, ports)
		if !ok {
			t.Errorf("%s aggregation/state/member did not contain the expected members", lagName)
		}
	})
}

func testTelemetryInterfacesStateRate(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	p := gnmi.OC()

	// The test expects the OpenConfig interface state rate leaves documented in
	// telemetry_interfaces_test/README.md. IOS XR platforms whose OCIF schema
	// omits these leaves declare state_path_unsupported in this test's metadata.
	if deviations.StatePathsUnsupported(dut) {
		t.Skip("State/Rate telemetry paths are not supported on this platform.")
	}

	intfStateRatePassed := make(map[string][]any)
	intfStateRateFailed := make(map[string]string)

	for _, port := range ports {
		t.Logf("\n\n Iteration on port %s on DUT %s: \n\n", port, dut.Name())
		inRate := p.Interface(port).InRate().State()
		outRate := p.Interface(port).OutRate().State()

		inRateKey := strings.Join([]string{port, "in-rate"}, ":")
		outRateKey := strings.Join([]string{port, "out-rate"}, ":")

		/* intfStatePassed: Key: port:leaf, Value: []any{isLeafPresent, leafValue} */
		intfStateRatePassed[inRateKey] = []any{gnmi.Lookup(t, dut, inRate).IsPresent()}
		intfStateRatePassed[outRateKey] = []any{gnmi.Lookup(t, dut, outRate).IsPresent()}

		for leaf, value := range intfStateRatePassed {
			if value[0].(bool) && strings.Contains(leaf, port) {
				switch leaf {
				case inRateKey:
					intfStateRatePassed[leaf] = append(intfStateRatePassed[leaf], gnmi.Get(t, dut, inRate))
				case outRateKey:
					intfStateRatePassed[leaf] = append(intfStateRatePassed[leaf], gnmi.Get(t, dut, outRate))
				}
				// Check if the leaf value is present or not. nil, '', 0 or empty slice is considered as not present.
				if intfStateRatePassed[leaf][1] == nil || reflect.ValueOf(intfStateRatePassed[leaf][1]).IsZero() || (reflect.ValueOf(intfStateRatePassed[leaf][1]).Kind() == reflect.Slice && reflect.ValueOf(intfStateRatePassed[leaf][1]).Len() == 0) {
					intfStateRateFailed[leaf] = fmt.Sprintf("value: '%v' is not as expected", intfStateRatePassed[leaf][1])
				} else {
					t.Logf("[PASSED]: leaf: '%v' value: '%v' is as expected", leaf, intfStateRatePassed[leaf][1])
				}
			} else if !value[0].(bool) && strings.Contains(leaf, port) {
				intfStateRateFailed[leaf] = "is not present"
			}
		}
	}

	t.Logf("\n\n")
	for leaf, value := range intfStateRateFailed {
		t.Errorf("[FAILED]: leaf: '%v' %v", leaf, value)
	}
	t.Logf("\n\n")
}

func testTelemetryInterfacesStateSubinterface(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	p := gnmi.OC()

	subIntfIndex := uint32(100)
	if index, ok := vendorSubIntfIndexMap[dut.Vendor()]; ok {
		subIntfIndex = index
	}
	description := "test description"

	for _, port := range ports {
		t.Logf("\n\n Iteration on port %s on DUT %s: \n\n", port, dut.Name())

		i := &oc.Interface_Subinterface{Index: ygot.Uint32(subIntfIndex)}
		if deviations.RequireRoutedSubinterface0(dut) {
			i.GetOrCreateIpv4().Enabled = ygot.Bool(true)
		}
		gnmi.Update(t, dut, p.Interface(port).Subinterface(subIntfIndex).Config(), i)
		t.Cleanup(func() {
			gnmi.Delete(t, dut, p.Interface(port).Subinterface(subIntfIndex).Config())
		})
		time.Sleep(2 * time.Minute)

		subIntf := p.Interface(port).Subinterface(subIntfIndex)
		if gnmi.Lookup(t, dut, subIntf.Index().State()).IsPresent() {
			indexValue := gnmi.Get(t, dut, subIntf.Index().State())
			if indexValue == subIntfIndex {

				t.Logf("\n\n [PASSED]: port: '%s' subinterface: '%v' index value: '%v' is as expected \n\n", port, subIntfIndex, indexValue)
			} else {
				t.Errorf("\n\n [FAILED]: Subinterface index value got: '%v' expected: '%v' on port '%s' subinterface: '%v'\n\n", indexValue, subIntfIndex, port, subIntfIndex)
			}
		} else {
			t.Errorf("\n\n [FAILED]: leaf: Subinterface index is not present on port %s subinterface: '%v'\n\n", port, subIntfIndex)
		}

		if gnmi.Lookup(t, dut, subIntf.OperStatus().State()).IsPresent() {
			operStatusValue := gnmi.Get(t, dut, subIntf.OperStatus().State())
			t.Logf("\n\n [PASSED]: port: '%s' subinterface: '%v' oper-status value: '%v' is present \n\n", port, subIntfIndex, operStatusValue)
		} else {
			t.Errorf("\n\n [FAILED]: leaf: Subinterface oper-status is not present on port %s subinterface: '%v'\n\n", port, subIntfIndex)
		}

		if !deviations.SubinterfaceIfindexUnsupported(dut) {
			if ifindexValue, ok := gnmi.Lookup(t, dut, subIntf.Ifindex().State()).Val(); ok {
				t.Logf("\n\n [PASSED]: port: '%s' subinterface: '%v' ifindex value: '%v' is present \n\n", port, subIntfIndex, ifindexValue)
			} else {
				t.Errorf("\n\n [FAILED]: leaf: Subinterface ifindex is not present on port %s subinterface: '%v'\n\n", port, subIntfIndex)
			}
		}

		if nameValue, ok := gnmi.Lookup(t, dut, subIntf.Name().State()).Val(); ok {
			if nameValue != "" {
				t.Logf("\n\n [PASSED]: port: '%s' subinterface: '%v' name value: '%s' is present \n\n", port, subIntfIndex, nameValue)
			} else {
				t.Errorf("\n\n [FAILED]: Subinterface name value is empty on port '%s' subinterface: '%v'\n\n", port, subIntfIndex)
			}
		} else {
			t.Errorf("\n\n [FAILED]: leaf: Subinterface name is not present on port %s subinterface: '%v'\n\n", port, subIntfIndex)
		}

		subinterface := p.Interface(port).Subinterface(subIntfIndex)

		// Include Index in the payload for vendors (e.g. Junos) that require the
		// list key to be present in the data tree, not just the path.
		si := &oc.Interface_Subinterface{
			Index:       ygot.Uint32(subIntfIndex),
			Description: ygot.String(description),
		}
		if deviations.RequireRoutedSubinterface0(dut) {
			si.GetOrCreateIpv4().Enabled = ygot.Bool(true)
		}
		gnmi.Update(t, dut, p.Interface(port).Subinterface(subIntfIndex).Config(), si)

		time.Sleep(2 * time.Minute)

		if gnmi.Lookup(t, dut, subinterface.Description().State()).IsPresent() {
			descriptionValue := gnmi.Get(t, dut, subinterface.Description().State())
			if descriptionValue == description {
				t.Logf("\n\n [PASSED]: port: '%s' subinterface: '%v' description value: '%v' is as expected \n\n", port, subIntfIndex, descriptionValue)
			} else {
				t.Errorf("\n\n [FAILED]: Subinterface description value got: '%v' expected: 'test-description' on port '%s' subinterface: '%v' \n\n", descriptionValue, port, subIntfIndex)
			}
		} else {
			t.Errorf("\n\n [FAILED]: leaf: Subinterface description is not present on port %s subinterface: '%v' \n\n", port, subinterface)
		}
	}
}

func testTelemetryInterfacesConfig(t *testing.T, dut *ondatra.DUTDevice, ports []string) {
	t.Helper()
	p := gnmi.OC()
	macAddressConfig := "00:00:00:00:00:01"
	for index, port := range ports {
		t.Logf("\n\n Iteration on port %s on DUT %s: \n\n", port, dut.Name())

		t.Run("test_telemetry_interfaces_config_enabled", func(t *testing.T) {
			i := &oc.Interface{Name: ygot.String(port)}
			if deviations.ExplicitPortSpeed(dut) {
				fptest.SetPortSpeed(t, dut.Port(t, "port"+strconv.Itoa(index+1)))
			}
			i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
			i.Enabled = ygot.Bool(true)
			gnmi.Update(t, dut, p.Interface(port).Config(), i)
			time.Sleep(2 * time.Minute)

			enabledValue := gnmi.Get(t, dut, p.Interface(port).Enabled().State())
			if enabledValue == true {
				t.Logf("\n\n [PASSED]: port: '%s' enabled value: '%v' is as expected \n\n", port, enabledValue)
			} else {
				t.Errorf("\n\n [FAILED]: Interface enabled value got: '%v' expected: 'true' on port '%s' \n\n", enabledValue, port)
			}
		})

		t.Run("test_telemetry_interfaces_config_type", func(t *testing.T) {
			i := &oc.Interface{Name: ygot.String(port)}
			if deviations.ExplicitPortSpeed(dut) {
				fptest.SetPortSpeed(t, dut.Port(t, "port"+strconv.Itoa(index+1)))
			}
			i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
			gnmi.Update(t, dut, p.Interface(port).Config(), i)
			time.Sleep(2 * time.Minute)

			intfTypeValue := gnmi.Get(t, dut, p.Interface(port).Type().State())
			if intfTypeValue == oc.IETFInterfaces_InterfaceType_ethernetCsmacd {
				t.Logf("\n\n [PASSED]: port: '%s' interface type value: '%v' is as expected \n\n", port, intfTypeValue)
			} else {
				t.Errorf("\n\n [FAILED]: Interface type value got: '%v' expected: '%v' on port '%s' \n\n", intfTypeValue, oc.IETFInterfaces_InterfaceType_ethernetCsmacd, port)
			}
		})

		t.Run("test_telemetry_interfaces_config_mac_address", func(t *testing.T) {
			macState := p.Interface(port).Ethernet().MacAddress().State()
			macAddress := gnmi.Get(t, dut, macState)
			t.Logf("macAddress: %s", macAddress)
			macConfig := p.Interface(port).Ethernet().MacAddress().Config()
			originalMACConfig := gnmi.Lookup(t, dut, macConfig)
			t.Cleanup(func() {
				// Restore configuration presence, rather than configuring the original
				// operational MAC. An explicit override prevents XR bundle membership.
				if configuredMAC, present := originalMACConfig.Val(); present {
					gnmi.Update(t, dut, macConfig, configuredMAC)
				} else {
					gnmi.Delete(t, dut, macConfig)
				}
				if _, ok := gnmi.Watch(t, dut, macState, 2*time.Minute, func(value *ygnmi.Value[string]) bool {
					got, present := value.Val()
					return present && got == macAddress
				}).Await(t); !ok {
					t.Errorf("%s operational MAC address did not return to %q", port, macAddress)
				}
			})

			i := &oc.Interface{Name: ygot.String(port)}
			if deviations.ExplicitPortSpeed(dut) {
				fptest.SetPortSpeed(t, dut.Port(t, "port"+strconv.Itoa(index+1)))
			}
			i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
			i.Ethernet = &oc.Interface_Ethernet{
				MacAddress: ygot.String(macAddressConfig),
			}
			gnmi.Update(t, dut, p.Interface(port).Config(), i)
			time.Sleep(2 * time.Minute)

			macAddressValue := gnmi.Get(t, dut, macState)
			if macAddressValue == macAddressConfig {
				t.Logf("\n\n [PASSED]: port: '%s' mac address value: '%v' is as expected \n\n", port, macAddressValue)
			} else {
				t.Errorf("\n\n [FAILED]: Interface mac address value got: '%v' expected: '%v' on port '%s' \n\n", macAddressValue, macAddressConfig, port)
			}
		})
	}
}

// TestTelemetryInterfaces tests interfaces oc paths.
func TestTelemetryInterfaces(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	// Keep the exact interface name from the binding. IOS XR validates the
	// interface name case-sensitively and rejects a lowercased form.
	port1 := dut.Port(t, "port1").Name()
	port2 := dut.Port(t, "port2").Name()

	// Ensure the test interface is explicitly enabled and configured with its mandatory base schema type upfront.
	p := gnmi.OC()
	i := &oc.Interface{
		Name:    ygot.String(port1),
		Type:    oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
		Enabled: ygot.Bool(true),
	}
	if deviations.RequireRoutedSubinterface0(dut) {
		i.GetOrCreateSubinterface(0).GetOrCreateIpv4().Enabled = ygot.Bool(true)
	}
	gnmi.Update(t, dut, p.Interface(port1).Config(), i)
	time.Sleep(2 * time.Minute)

	// Test cases.
	type testCase struct {
		name     string
		ports    []string
		testFunc func(t *testing.T, dut *ondatra.DUTDevice, ports []string)
	}

	testCases := []testCase{
		{
			name:     "TEST1: Test_Telemetry_Interfaces_State",
			ports:    []string{port1},
			testFunc: testTelemetryInterfacesState,
		},
		{
			name:     "TEST2: Test_Telemetry_Interfaces_State_Counters",
			ports:    []string{port1},
			testFunc: testTelemetryInterfacesStateCounters,
		},
		{
			name:     "TEST3: Test_Telemetry_Interfaces_State_Rate",
			ports:    []string{port1},
			testFunc: testTelemetryInterfacesStateRate,
		},
		{
			name:     "TEST4: Test_Telemetry_Interfaces_State_Subinterface",
			ports:    []string{port1},
			testFunc: testTelemetryInterfacesStateSubinterface,
		},
		{
			name:     "TEST5: Test_Telemetry_Interfaces_Config",
			ports:    []string{port1},
			testFunc: testTelemetryInterfacesConfig,
		},
		{
			name:     "TEST6: Test_Telemetry_Interfaces_Aggregation",
			ports:    []string{port1, port2},
			testFunc: testTelemetryInterfacesAggregation,
		},
	}

	// Run the test cases.
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Logf("Description: %s", tc.name)
			tc.testFunc(t, dut, tc.ports)
		})
	}
}
