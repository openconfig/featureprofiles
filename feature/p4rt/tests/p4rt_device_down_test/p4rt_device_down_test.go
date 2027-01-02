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

// Package p4rt_device_down_test implements P4RT-1.3: P4RT behavior when a
// device/node is down. See README.md in this directory for the test plan; every
// step of the README procedure is referenced in the code below by its ID
// (e.g. "P4RT-1.3.1 Step 3").
package p4rt_device_down_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/cisco-open/go-p4/utils"
	"github.com/google/go-cmp/cmp"
	"github.com/open-traffic-generator/snappi/gosnappi"
	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/p4rtutils"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	p4configpb "github.com/p4lang/p4runtime/go/p4/config/v1"
	p4pb "github.com/p4lang/p4runtime/go/p4/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/testing/protocmp"
)

// TestMain is the entry point for the go test runner. Environment setup needs a
// *testing.T and a reserved testbed, so it is performed by setupEnvironment at the
// start of TestP4rtDeviceDown.
func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

const (
	ipv4PrefixLen = 30

	// P4RT openconfig node-id (device_id) values from the README "Test environment setup".
	deviceID1 = uint64(111) // device on Linecard 1 (stays up).
	deviceID2 = uint64(222) // device on Linecard 2 (brought down / up).
	// invalidDeviceID is an unconfigured device_id used in P4RT-1.3.1 Step 6.
	invalidDeviceID = uint64(999)

	// P4RT port ids (/interfaces/interface/config/id) of DUT port-1 and port-2.
	portID1 = uint32(20)
	portID2 = uint32(21)

	electionIDHigh = uint64(0)
	electionIDLow  = uint64(100)
	pipelineCookie = uint64(159)

	// lldpEtherType is the ethertype matched by the AclWbbIngressTableEntry (README Step 3).
	lldpEtherType = uint16(0x88cc)

	// linecardTimeout bounds the gnmi.Await/Watch calls for linecard power transitions.
	// Linecards of some modular DUTs take more than 15 minutes to boot after
	// being powered on.
	linecardTimeout = 25 * time.Minute
	// nodeIDTimeout bounds the gnmi.Await for integrated-circuit node-id state convergence.
	nodeIDTimeout = 2 * time.Minute
	// arbitrationTimeout bounds the wait for a MasterArbitrationUpdate outcome.
	arbitrationTimeout = 30 * time.Second
	// streamTermTimeout bounds the wait for a server-side StreamChannel termination.
	// The wait returns as soon as the termination is observed.
	streamTermTimeout = 30 * time.Second
	// notFoundTimeout bounds how long an RPC to a device that just went down is
	// retried until the P4RT server returns NOT_FOUND (README "subsequent" RPCs).
	notFoundTimeout = 60 * time.Second
	// notFoundPollInterval is the delay between retries within notFoundTimeout.
	notFoundPollInterval = 5 * time.Second
	// p4rtReconnectTimeout bounds retries for P4RT client connection and
	// MasterArbitrationUpdate on an available device after a linecard power
	// transition, allowing transient in-band management routing failover to
	// converge onto a surviving uplink.
	p4rtReconnectTimeout = 60 * time.Second
	// p4rtReconnectInterval is the delay between P4RT reconnect attempts.
	p4rtReconnectInterval = 5 * time.Second
	// nodeIDWatchRetryInterval is the slice interval for disconnect-tolerant
	// node-id state watches.
	nodeIDWatchRetryInterval = 15 * time.Second
)

var (
	// p4InfoFile is the WBB P4Info sent with SetForwardingPipelineConfig.
	p4InfoFile = flag.String("p4info_file_location", "../../data/wbb.p4info.pb.txt", "Path to the p4info file.")

	// invalidDeviceDeviationCodes are the gRPC status codes accepted, with the
	// P4rtDeviceDownRpcNotFoundUnsupported deviation, for the Write and Read RPCs
	// to the unconfigured device_id 999 in P4RT-1.3.1 Step 6. They are the codes
	// observed on the device: NOT_FOUND, PERMISSION_DENIED (the Write is rejected
	// as "Not primary" since the arbitration for device_id 999 was rejected) and
	// FAILED_PRECONDITION.
	invalidDeviceDeviationCodes = []codes.Code{codes.NotFound, codes.PermissionDenied, codes.FailedPrecondition}

	dutPort1 = attrs.Attributes{
		Desc:    "dutPort1",
		IPv4:    "192.0.2.1",
		IPv4Len: ipv4PrefixLen,
	}
	atePort1 = attrs.Attributes{
		Name:    "atePort1",
		MAC:     "02:11:01:00:00:01",
		IPv4:    "192.0.2.2",
		IPv4Len: ipv4PrefixLen,
	}
	dutPort2 = attrs.Attributes{
		Desc:    "dutPort2",
		IPv4:    "192.0.2.5",
		IPv4Len: ipv4PrefixLen,
	}
	atePort2 = attrs.Attributes{
		Name:    "atePort2",
		MAC:     "02:12:01:00:00:01",
		IPv4:    "192.0.2.6",
		IPv4Len: ipv4PrefixLen,
	}
)

// p4rtNode describes one DUT port together with the P4RT integrated circuit
// (NPU) it belongs to and that circuit's parent linecard.
type p4rtNode struct {
	portID string // Ondatra port ID (e.g. "port1"), shared by the DUT and ATE.
	icName string // INTEGRATED_CIRCUIT component carrying the P4RT node-id.
	lcName string // Parent LINECARD component of icName.
}

// streamRef identifies a StreamChannel created by the test so it can be torn
// down when it is no longer needed.
type streamRef struct {
	client   *p4rt_client.P4RTClient
	name     string
	deviceID uint64
}

// testEnv holds the state shared by the P4RT-1.3.x subtests and the cleanup.
type testEnv struct {
	dut    *ondatra.DUTDevice
	ate    *ondatra.ATEDevice
	node1  p4rtNode // device_id = 111 (Linecard 1).
	node2  p4rtNode // device_id = 222 (Linecard 2).
	p4Info *p4configpb.P4Info

	// primary1 is the primary P4RT client of device_id 111.
	primary1 *p4rt_client.P4RTClient
	// streams records every StreamChannel created by the test.
	streams []streamRef
}

// TestP4rtDeviceDown implements P4RT-1.3 from the README:
//   - "Test environment setup" (setupEnvironment)
//   - "P4RT-1.3.1": P4RT server handling of StreamChannel and RPCs for a down device.
//   - "P4RT-1.3.2": P4RT server behavior when the device state transitions.
func TestP4rtDeviceDown(t *testing.T) {
	env := setupEnvironment(t)

	t.Run("P4RT-1.3.1", func(t *testing.T) {
		testDownDevice(t, env)
	})

	t.Run("P4RT-1.3.2", func(t *testing.T) {
		testDeviceStateTransitions(t, env)
	})
}

// setupEnvironment implements README "Test environment setup":
//   - Connect ATE port-1 and port-2 to DUT port-1 and port-2 respectively.
//   - Configure P4RT id and node-id (device_id) with two interfaces on different
//     integrated circuits: 1st Linecard device_id = 111, 2nd Linecard device_id = 222.
//   - Verify via gNMI that the oper-status of both components is ACTIVE.
//
// It also registers a t.Cleanup that restores the DUT state modified by the test.
func setupEnvironment(t *testing.T) *testEnv {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	ate := ondatra.ATE(t, "ate")

	// README "Required DUT platform": MFF. Disabling Linecard 2 while device_id 111
	// stays up requires at least two linecards.
	if lcs := components.FindComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD); len(lcs) < 2 {
		t.Skipf("Test requires a modular (MFF) DUT with at least two linecards, found %d: %v", len(lcs), lcs)
	}

	// Test environment setup: select two interfaces on different integrated
	// circuits whose parent linecards are also different, so that disabling
	// Linecard 2 does not affect device_id 111.
	node1, node2 := selectPortsOnDistinctLinecards(t, dut)

	env := &testEnv{
		dut:    dut,
		ate:    ate,
		node1:  node1,
		node2:  node2,
		p4Info: loadP4Info(t),
	}

	// Test environment setup: configure P4RT node-id (device_id) on both ICs.
	// Register P4RT daemon reset before configureDeviceIDs so LIFO runs it
	// last, after streams, port configs, and node-ids are restored/deleted.
	t.Cleanup(func() { p4rtutils.ResetP4RTState(t, dut) })
	configureDeviceIDs(t, dut, node1, node2)

	// Test environment setup: configure DUT port-1/port-2 with P4RT port ids and
	// connect ATE port-1/port-2 to them. env.cleanup is registered after
	// configureDeviceIDs and configureDUT so that Linecard 2 is powered back on
	// before the interface configs and integrated-circuit node-ids are restored
	// (cleanups run in reverse order).
	configureDUT(t, dut, node1.portID, node2.portID)
	t.Cleanup(func() { env.cleanup(t) })
	ate.OTG().PushConfig(t, configureATE(t, ate, node1.portID, node2.portID))

	// Test environment setup: verify via gNMI that the oper-status of both
	// components is ACTIVE. The components of device_id 111 and 222 are their
	// parent linecards and, where the DUT reports it, their integrated circuits
	// (see operStatusComponents). P4RT-1.3.1 Step 1 starts from this state.
	t.Log("Test environment setup: verifying oper-status ACTIVE for both components")
	for _, name := range slices.Concat(operStatusComponents(dut, node1), operStatusComponents(dut, node2)) {
		if got, ok := components.AwaitOperStatus(t, dut, name, linecardTimeout, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE); !ok {
			t.Fatalf("Test environment setup: component %s oper-status got %v, want %v", name, got, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)
		}
	}
	return env
}

// testDownDevice implements README "P4RT-1.3.1 - Verify that the P4RT server
// handles StreamChannel and RPCs for a down device".
func testDownDevice(t *testing.T, env *testEnv) {
	dut := env.dut
	// The StreamChannels opened in P4RT-1.3.1 for the down device_id 222 and the
	// unconfigured device_id 999 are torn down when this subtest ends, so that a
	// session accepted by the server cannot hold the election id used by the
	// P4RT-1.3.2 arbitration for device_id 222.
	t.Cleanup(func() { env.destroyStreams(deviceID2, invalidDeviceID) })

	// P4RT-1.3.1 Step 1 - Disable Linecard 2 and verify status.
	//   * Disable Linecard 2 (device_id = 222) by setting power-admin-state to POWER_DISABLED.
	//   * Verify oper-status of the component transitions to DISABLED or INACTIVE.
	t.Logf("P4RT-1.3.1 Step 1 - Disable Linecard 2 (%s, device_id=%d) and verify status", env.node2.lcName, deviceID2)
	disableLinecard(t, env, env.node2)

	// P4RT-1.3.1 Step 2 - Send MasterArbitrationUpdate and Pipeline Config.
	t.Log("P4RT-1.3.1 Step 2 - Send MasterArbitrationUpdate and Pipeline Config")
	env.primary1 = newP4RTClient(t, dut)
	client2 := newP4RTClient(t, dut)

	// P4RT-1.3.1 Step 2: establish a StreamChannel and send MasterArbitrationUpdate
	// for device_id = 111 (needed to become primary before pushing the pipeline).
	// Retry on transient transport errors while in-band management routing
	// reconverges after disabling Linecard 2.
	if err := env.arbitrateAvailable(t, env.primary1, "p4rt_1_3_1_dev111", deviceID1); err != nil {
		t.Fatalf("P4RT-1.3.1 Step 2: MasterArbitrationUpdate for available device_id %d failed: %v", deviceID1, err)
	}
	// P4RT-1.3.1 Step 2: attempt to establish a StreamChannel and send a
	// MasterArbitrationUpdate for device_id = 222; verify it is rejected or
	// returns NOT_FOUND.
	if err := env.arbitrate(client2, "p4rt_1_3_1_dev222", deviceID2); err == nil {
		if deviations.P4rtDeviceDownRpcNotFoundUnsupported(dut) {
			t.Logf("P4RT-1.3.1 Step 2: MasterArbitrationUpdate for down device_id %d was accepted; allowed by deviation P4rtDeviceDownRpcNotFoundUnsupported", deviceID2)
		} else {
			t.Errorf("P4RT-1.3.1 Step 2: MasterArbitrationUpdate for down device_id %d was accepted, want rejected or NOT_FOUND", deviceID2)
		}
	}

	// P4RT-1.3.1 Step 2: send the WBB P4Info via SetForwardingPipelineConfig for both
	// device_ids; verify success for 111 and NOT_FOUND for 222.
	sfpcCases := []struct {
		desc     string
		client   *p4rt_client.P4RTClient
		deviceID uint64
		wantOK   bool
	}{
		{desc: "available device_id 111", client: env.primary1, deviceID: deviceID1, wantOK: true},
		{desc: "down device_id 222", client: client2, deviceID: deviceID2, wantOK: false},
	}
	for _, tc := range sfpcCases {
		err := setForwardingPipeline(tc.client, tc.deviceID, env.p4Info)
		if tc.wantOK {
			if err != nil {
				t.Fatalf("P4RT-1.3.1 Step 2: SetForwardingPipelineConfig for %s failed: %v", tc.desc, err)
			}
			verifyForwardingPipeline(t, tc.client, tc.deviceID, env.p4Info)
			continue
		}
		verifyNotFound(t, dut, fmt.Sprintf("P4RT-1.3.1 Step 2: SetForwardingPipelineConfig for %s", tc.desc), err)
	}

	// P4RT-1.3.1 Step 3 - Send Write RPC.
	//   * Install the AclWbbIngressTableEntry for LLDP (ethertype 0x88CC) for both device_ids.
	//   * Verify success for device_id 111 and NOT_FOUND for device_id 222.
	t.Log("P4RT-1.3.1 Step 3 - Send Write RPC")
	writeCases := []struct {
		desc     string
		client   *p4rt_client.P4RTClient
		deviceID uint64
		wantOK   bool
	}{
		{desc: "available device_id 111", client: env.primary1, deviceID: deviceID1, wantOK: true},
		{desc: "down device_id 222", client: client2, deviceID: deviceID2, wantOK: false},
	}
	for _, tc := range writeCases {
		// The deletion is registered before the write so that it runs even if the
		// test fails early. For the down device_id the write is expected to fail, so
		// the deletion is best effort.
		t.Cleanup(func() {
			if err := writeLLDPEntry(tc.client, tc.deviceID, p4pb.Update_DELETE); err != nil && tc.wantOK {
				t.Errorf("Cleanup: deleting LLDP entry on device_id %d failed: %v", tc.deviceID, err)
			}
		})
		err := writeLLDPEntry(tc.client, tc.deviceID, p4pb.Update_INSERT)
		if tc.wantOK {
			if err != nil {
				t.Fatalf("P4RT-1.3.1 Step 3: Write for %s failed: %v", tc.desc, err)
			}
			continue
		}
		verifyNotFound(t, dut, fmt.Sprintf("P4RT-1.3.1 Step 3: Write for %s", tc.desc), err)
	}

	// P4RT-1.3.1 Step 4 - Send Read RPC.
	//   * Read back the installed table entries for both device_ids.
	//   * Verify success for device_id 111 and NOT_FOUND for device_id 222.
	t.Log("P4RT-1.3.1 Step 4 - Send Read RPC")
	readCases := []struct {
		desc     string
		client   *p4rt_client.P4RTClient
		deviceID uint64
		wantOK   bool
	}{
		{desc: "available device_id 111", client: env.primary1, deviceID: deviceID1, wantOK: true},
		{desc: "down device_id 222", client: client2, deviceID: deviceID2, wantOK: false},
	}
	for _, tc := range readCases {
		entities, err := readTableEntries(tc.client, tc.deviceID)
		if tc.wantOK {
			if err != nil {
				t.Errorf("P4RT-1.3.1 Step 4: Read for %s failed: %v", tc.desc, err)
			} else if err := verifyLLDPEntryPresent(entities); err != nil {
				t.Errorf("P4RT-1.3.1 Step 4: Read for %s: %v", tc.desc, err)
			}
			continue
		}
		verifyNotFound(t, dut, fmt.Sprintf("P4RT-1.3.1 Step 4: Read for %s", tc.desc), err)
	}

	// P4RT-1.3.1 Step 5 - Verify PacketOut to Down Device.
	//   * Send a PacketOut over the StreamChannel destined for device_id = 222.
	//   * Verify the server drops it or returns an error.
	t.Log("P4RT-1.3.1 Step 5 - Verify PacketOut to Down Device")
	verifyPacketOutToDownDevice(t, env, client2)

	// P4RT-1.3.1 Step 6 - Invalid Device ID.
	//   * Send MasterArbitrationUpdate, SetForwardingPipelineConfig, Write and Read
	//     RPCs to the unconfigured device_id 999.
	//   * Verify they all return NOT_FOUND.
	t.Logf("P4RT-1.3.1 Step 6 - Invalid Device ID (device_id=%d)", invalidDeviceID)
	client3 := newP4RTClient(t, dut)
	invalidCases := []struct {
		rpc  string
		call func() error
		// deviationAllowed is true for the RPCs whose NOT_FOUND check is relaxed by
		// the P4rtDeviceDownRpcNotFoundUnsupported deviation; they must still fail
		// with one of invalidDeviceDeviationCodes.
		deviationAllowed bool
	}{
		{
			rpc:  "MasterArbitrationUpdate",
			call: func() error { return env.arbitrate(client3, "p4rt_1_3_1_dev999", invalidDeviceID) },
		},
		{
			rpc:  "SetForwardingPipelineConfig",
			call: func() error { return setForwardingPipeline(client3, invalidDeviceID, env.p4Info) },
		},
		{
			rpc:              "Write",
			call:             func() error { return writeLLDPEntry(client3, invalidDeviceID, p4pb.Update_INSERT) },
			deviationAllowed: true,
		},
		{
			rpc: "Read",
			call: func() error {
				_, err := readTableEntries(client3, invalidDeviceID)
				return err
			},
			deviationAllowed: true,
		},
	}
	for _, tc := range invalidCases {
		desc := fmt.Sprintf("P4RT-1.3.1 Step 6: %s for invalid device_id %d", tc.rpc, invalidDeviceID)
		err := tc.call()
		if tc.deviationAllowed {
			verifyNotFound(t, dut, desc, err, invalidDeviceDeviationCodes...)
			continue
		}
		if err := p4rtutils.CheckRPCErrorNotFound(err); err != nil {
			t.Errorf("%s: %v", desc, err)
		}
	}
}

// testDeviceStateTransitions implements README "P4RT-1.3.2 - Verify P4RT server
// behavior when device state transitions".
func testDeviceStateTransitions(t *testing.T, env *testEnv) {
	// P4RT-1.3.2 Step 1 - State Transition (Down to Up).
	//   * Re-enable Linecard 2 (device_id = 222) via gNMI.
	//   * Verify oper-status of the component transitions back to ACTIVE.
	//   * Verify the P4RT server now accepts Mastership, SetForwardingPipelineConfig,
	//     Write and Read for device_id = 222.
	t.Logf("P4RT-1.3.2 Step 1 - State Transition (Down to Up): re-enabling Linecard 2 (%s)", env.node2.lcName)
	enableLinecard(t, env, env.node2)

	client2 := newP4RTClient(t, env.dut)
	// P4RT-1.3.2 Step 1: Mastership (MasterArbitrationUpdate) is accepted.
	if err := env.arbitrateAvailable(t, client2, "p4rt_1_3_2_dev222", deviceID2); err != nil {
		t.Fatalf("P4RT-1.3.2 Step 1: MasterArbitrationUpdate for re-enabled device_id %d failed: %v", deviceID2, err)
	}
	// P4RT-1.3.2 Step 1: SetForwardingPipelineConfig is accepted.
	if err := setForwardingPipeline(client2, deviceID2, env.p4Info); err != nil {
		t.Fatalf("P4RT-1.3.2 Step 1: SetForwardingPipelineConfig for re-enabled device_id %d failed: %v", deviceID2, err)
	}
	verifyForwardingPipeline(t, client2, deviceID2, env.p4Info)
	// P4RT-1.3.2 Step 1: Write is accepted. The deletion is registered before the
	// write so that it runs even if the test fails early. Linecard 2 is powered off
	// again in Step 2, so the entry is deleted once the linecard is back up.
	t.Cleanup(func() { env.restoreDevice2(t) })
	if err := writeLLDPEntry(client2, deviceID2, p4pb.Update_INSERT); err != nil {
		t.Fatalf("P4RT-1.3.2 Step 1: Write for re-enabled device_id %d failed: %v", deviceID2, err)
	}
	// P4RT-1.3.2 Step 1: Read is accepted and returns the installed entry.
	entities, err := readTableEntries(client2, deviceID2)
	if err != nil {
		t.Errorf("P4RT-1.3.2 Step 1: Read for re-enabled device_id %d failed: %v", deviceID2, err)
	} else if err := verifyLLDPEntryPresent(entities); err != nil {
		t.Errorf("P4RT-1.3.2 Step 1: Read for re-enabled device_id %d: %v", deviceID2, err)
	}

	// P4RT-1.3.2 Step 2 - Device goes down mid-operation (Up to Down).
	//   * While device_id = 222 is up (client2 is its primary), disable Linecard 2 via gNMI.
	//   * Verify subsequent Read and Write RPCs to device_id = 222 fail with NOT_FOUND.
	t.Logf("P4RT-1.3.2 Step 2 - Device goes down mid-operation (Up to Down): disabling Linecard 2 (%s)", env.node2.lcName)
	disableLinecard(t, env, env.node2)

	// The Write modifies the LLDP entry installed in Step 1. While device_id 222
	// is up this MODIFY succeeds, so only a NOT_FOUND caused by the device being
	// down satisfies the check; an INSERT would instead fail as a duplicate
	// entry even if the device were up.
	writeDevice2 := func() error { return writeLLDPEntry(client2, deviceID2, p4pb.Update_MODIFY) }
	readDevice2 := func() error {
		_, err := readTableEntries(client2, deviceID2)
		return err
	}
	if deviations.P4rtDeviceDownRpcNotFoundUnsupported(env.dut) {
		// The device keeps serving Write and Read for device_id 222 from the
		// supervisor after its linecard is powered off, so neither RPC is
		// expected to fail. Log the returned statuses instead of verifying them.
		writeErr := writeDevice2()
		readErr := readDevice2()
		t.Logf("P4RT-1.3.2 Step 2: Write (MODIFY) for down device_id %d returned %v and Read returned %v; NOT_FOUND checks skipped by deviation P4rtDeviceDownRpcNotFoundUnsupported", deviceID2, writeErr, readErr)
		return
	}

	// P4RT-1.3.2 Step 2: subsequent Write fails with NOT_FOUND. The P4RT server
	// may reflect the linecard state change asynchronously, so the RPC is retried
	// until it returns NOT_FOUND or notFoundTimeout expires.
	if err := awaitRPCStatus(writeDevice2, p4rtutils.CheckRPCErrorNotFound); err != nil {
		t.Errorf("P4RT-1.3.2 Step 2: Write for down device_id %d: %v", deviceID2, err)
	}
	// P4RT-1.3.2 Step 2: subsequent Read fails with NOT_FOUND.
	if err := awaitRPCStatus(readDevice2, p4rtutils.CheckRPCErrorNotFound); err != nil {
		t.Errorf("P4RT-1.3.2 Step 2: Read for down device_id %d: %v", deviceID2, err)
	}
	// Linecard 2 is re-enabled by the cleanup registered in setupEnvironment.
}

// verifyPacketOutToDownDevice implements P4RT-1.3.1 Step 5. A new StreamChannel
// is opened for device_id 222, a MasterArbitrationUpdate followed by a PacketOut
// whose egress_port is DUT port-2 (on the disabled Linecard 2) is sent, and the
// test verifies the server either returns an error or drops the packet (no frame
// received on ATE port-2).
func verifyPacketOutToDownDevice(t *testing.T, env *testEnv, client *p4rt_client.P4RTClient) {
	t.Helper()
	const streamName = "p4rt_1_3_1_packetout_dev222"
	atePort2Name := env.ate.Port(t, env.node2.portID).ID()
	rxBefore, rxBeforeOK := gnmi.Lookup(t, env.ate.OTG(), gnmi.OTG().Port(atePort2Name).Counters().InFrames().State()).Val()

	// A server that accepted the Step 2 arbitration for device_id 222 keeps that
	// StreamChannel open with the same election id, and would reject the new
	// stream's arbitration as a duplicate election id instead of handling the
	// PacketOut. Tear the Step 2 stream down first so that the PacketOut is sent.
	env.destroyStreams(deviceID2)
	p4rtutils.DrainStreamTermErr(client.StreamTermErr)
	params := streamParams(streamName, deviceID2)
	if err := client.StreamChannelCreate(params); err != nil {
		t.Fatalf("P4RT-1.3.1 Step 5: could not create StreamChannel %q: %v", streamName, err)
	}
	env.streams = append(env.streams, streamRef{client: client, name: streamName, deviceID: deviceID2})
	name := streamName
	sendErr := client.StreamChannelSendMsg(&name, &p4pb.StreamMessageRequest{
		Update: &p4pb.StreamMessageRequest_Arbitration{
			Arbitration: &p4pb.MasterArbitrationUpdate{
				DeviceId:   deviceID2,
				ElectionId: electionID(),
			},
		},
	})
	if sendErr == nil {
		sendErr = client.StreamChannelSendMsg(&name, p4rtutils.PacketOutWithEgressPortGet(lldpFrame(), portID2, false))
	}
	// The server may report the error by terminating the StreamChannel.
	termErr := p4rtutils.StreamTermErrForStream(client.StreamTermErr, streamName, streamTermTimeout)
	if termErr != nil || sendErr != nil {
		// The server returned an error for the PacketOut to the down device.
		t.Logf("P4RT-1.3.1 Step 5: PacketOut to down device_id %d returned an error (send: %v, stream: %v)", deviceID2, sendErr, termErr)
		return
	}
	// No error returned: verify the server dropped the packet, i.e. nothing was
	// received on ATE port-2 which is connected to DUT port-2 on Linecard 2.
	rxAfter, rxAfterOK := gnmi.Lookup(t, env.ate.OTG(), gnmi.OTG().Port(atePort2Name).Counters().InFrames().State()).Val()
	if rxBeforeOK && rxAfterOK && rxAfter > rxBefore {
		t.Errorf("P4RT-1.3.1 Step 5: PacketOut to down device_id %d was neither rejected nor dropped: ATE %s in-frames increased %d -> %d", deviceID2, atePort2Name, rxBefore, rxAfter)
		return
	}
	t.Logf("P4RT-1.3.1 Step 5: PacketOut to down device_id %d was accepted and dropped: ATE %s in-frames %d -> %d", deviceID2, atePort2Name, rxBefore, rxAfter)
}

// operStatusComponents returns the components whose oper-status represents the
// state of the device_id on node, in the order they are verified: the linecard
// being power cycled, followed by the integrated circuit carrying the node-id.
// The integrated circuit is omitted on DUTs whose
// /components/component/state/oper-status for INTEGRATED_CIRCUIT does not track
// the component state (deviation OperStatusForIcUnsupported); on those DUTs the
// parent linecard is the component whose oper-status is verified, and the
// integrated-circuit node-id state (awaitNodeID) still confirms it is back.
func operStatusComponents(dut *ondatra.DUTDevice, node p4rtNode) []string {
	if deviations.OperStatusForIcUnsupported(dut) {
		return []string{node.lcName}
	}
	return []string{node.lcName, node.icName}
}

// disableLinecard implements P4RT-1.3.1 Step 1 and the disable action of
// P4RT-1.3.2 Step 2: it verifies that powering off the linecard will not sever
// the DUT's sole operational in-band management uplink, sets power-admin-state
// to POWER_DISABLED, and verifies (tolerating transient gNMI disconnects during
// redundant management failover) that the oper-status of the components for the
// device_id (see operStatusComponents) transition to DISABLED or INACTIVE. An
// integrated circuit that is removed from the component tree while its linecard
// is powered off also satisfies the check, since it is no longer operational.
func disableLinecard(t *testing.T, env *testEnv, node p4rtNode) {
	t.Helper()
	mgmtLCs, err := components.InBandManagementLinecards(t, env.dut)
	if err != nil {
		t.Fatalf("Refusing to disable linecard %s: failed to verify in-band management linecards: %v", node.lcName, err)
	}
	if _, safe := mgmtLCs.DisableSafetyRank(node.lcName); !safe {
		t.Fatalf("Refusing to disable linecard %s: no other linecard hosts an operational in-band management uplink (active=%v, configured=%v); powering it off could sever DUT management", node.lcName, mgmtLCs.Active, mgmtLCs.Configured)
	}
	const lcType = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD
	components.SetPowerAdminState(t, env.dut, node.lcName, lcType, oc.Platform_ComponentPowerType_POWER_DISABLED)
	if got, ok := components.AwaitPowerAdminState(t, env.dut, node.lcName, lcType, oc.Platform_ComponentPowerType_POWER_DISABLED, linecardTimeout); !ok {
		t.Fatalf("Linecard %s power-admin-state: got %v, want %v", node.lcName, got, oc.Platform_ComponentPowerType_POWER_DISABLED)
	}
	want := []oc.E_PlatformTypes_COMPONENT_OPER_STATUS{oc.PlatformTypes_COMPONENT_OPER_STATUS_DISABLED, oc.PlatformTypes_COMPONENT_OPER_STATUS_INACTIVE}
	for _, name := range operStatusComponents(env.dut, node) {
		t.Logf("Verifying oper-status of component %s transitions to DISABLED or INACTIVE", name)
		var got oc.E_PlatformTypes_COMPONENT_OPER_STATUS
		var ok bool
		if name == node.lcName {
			got, ok = components.AwaitOperStatusWithRetry(t, env.dut, name, linecardTimeout, want...)
		} else {
			got, ok = components.AwaitOperStatusOrAbsentWithRetry(t, env.dut, name, linecardTimeout, want...)
		}
		if !ok {
			t.Fatalf("Component %s oper-status got %v, want DISABLED or INACTIVE", name, got)
		}
	}
}

// setLinecardPowerEnabledWithRetry sets the linecard power-admin-state to
// POWER_ENABLED, retrying across transient gNMI disconnects (for example, when
// re-enabling immediately after a redundant management uplink failover).
func setLinecardPowerEnabledWithRetry(t *testing.T, dut *ondatra.DUTDevice, lcName string) {
	t.Helper()
	const lcType = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD
	deadline := time.Now().Add(p4rtReconnectTimeout)
	var lastErr error
	for attempt := 1; ; attempt++ {
		err := components.TrySetPowerAdminState(t, dut, lcName, lcType, oc.Platform_ComponentPowerType_POWER_ENABLED)
		if err == nil {
			return
		}
		lastErr = err
		if time.Now().Add(p4rtReconnectInterval).After(deadline) {
			t.Fatalf("Setting linecard %s power-admin-state to POWER_ENABLED failed after %v (%d attempts): %v", lcName, p4rtReconnectTimeout, attempt, lastErr)
		}
		t.Logf("Transient error setting linecard %s to POWER_ENABLED (attempt %d), retrying in %v: %v", lcName, attempt, p4rtReconnectInterval, err)
		time.Sleep(p4rtReconnectInterval)
	}
}

// enableLinecard implements the re-enable action of P4RT-1.3.2 Step 1 (also used
// by cleanup): sets the linecard power-admin-state to POWER_ENABLED, verifies the
// components for the device_id (see operStatusComponents) return to ACTIVE, and
// verifies the integrated-circuit node-id state reconverges to device_id 222
// before any P4RT RPC is issued.
func enableLinecard(t *testing.T, env *testEnv, node p4rtNode) {
	t.Helper()
	const lcType = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD
	setLinecardPowerEnabledWithRetry(t, env.dut, node.lcName)
	if got, ok := components.AwaitPowerAdminState(t, env.dut, node.lcName, lcType, oc.Platform_ComponentPowerType_POWER_ENABLED, linecardTimeout); !ok {
		t.Fatalf("Linecard %s power-admin-state: got %v, want %v", node.lcName, got, oc.Platform_ComponentPowerType_POWER_ENABLED)
	}
	for _, name := range operStatusComponents(env.dut, node) {
		t.Logf("Verifying oper-status of component %s transitions to ACTIVE", name)
		if got, ok := components.AwaitOperStatusWithRetry(t, env.dut, name, linecardTimeout, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE); !ok {
			t.Fatalf("Component %s oper-status got %v, want %v", name, got, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)
		}
	}
	awaitNodeID(t, env.dut, node.icName, deviceID2)
}

// restoreDevice2 is the cleanup of the LLDP table entry installed on device_id 222
// in P4RT-1.3.2 Step 1. Linecard 2 is powered off again in P4RT-1.3.2 Step 2, so
// it is re-enabled first if it was left disabled. The power cycle may have removed
// the entry, so it is deleted only if it is still installed. Streams still open for
// device_id 222 are torn down first so that the new arbitration does not clash
// with their election id.
func (e *testEnv) restoreDevice2(t *testing.T) {
	t.Helper()
	e.enableLinecardIfDisabled(t)
	e.destroyStreams(deviceID2)
	e.deleteLLDPEntryIfPresent(t, deviceID2)
}

// enableLinecardIfDisabled re-enables Linecard 2 if it was left disabled. If it
// is already POWER_ENABLED (e.g. a re-enable earlier in the test timed out
// before the linecard came up), it waits for the linecard to become ACTIVE and
// reports an error if it does not, so that a DUT left with Linecard 2 down is
// flagged explicitly instead of being silently handed back.
func (e *testEnv) enableLinecardIfDisabled(t *testing.T) {
	t.Helper()
	lc2 := gnmi.OC().Component(e.node2.lcName)
	var powerState oc.E_Platform_ComponentPowerType
	var powerOK bool
	if errMsg := testt.CaptureFatal(t, func(t testing.TB) {
		powerState, powerOK = gnmi.Lookup(t, e.dut, lc2.Linecard().PowerAdminState().State()).Val()
	}); errMsg != nil {
		t.Logf("Cleanup: transient gNMI error querying %s power-admin-state, waiting for gNMI reachability: %s", e.node2.lcName, *errMsg)
		components.AwaitGNMIReachable(t, e.dut, p4rtReconnectTimeout)
		powerState, powerOK = gnmi.Lookup(t, e.dut, lc2.Linecard().PowerAdminState().State()).Val()
	}
	if powerOK && powerState == oc.Platform_ComponentPowerType_POWER_DISABLED {
		t.Logf("Cleanup: re-enabling Linecard %s", e.node2.lcName)
		enableLinecard(t, e, e.node2)
		return
	}
	if got, ok := gnmi.Lookup(t, e.dut, lc2.OperStatus().State()).Val(); ok && got == oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE {
		return
	}
	t.Logf("Cleanup: Linecard %s is POWER_ENABLED but not ACTIVE, waiting for it to come up", e.node2.lcName)
	if got, ok := components.AwaitOperStatusWithRetry(t, e.dut, e.node2.lcName, linecardTimeout, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE); !ok {
		t.Errorf("Cleanup: Linecard %s oper-status got %v, want %v; the DUT is left with this linecard down and needs manual recovery", e.node2.lcName, got, oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE)
	}
}

// cleanup restores the DUT state modified by the test: it re-enables Linecard 2
// if it was left disabled and tears down every StreamChannel created by the test.
// The LLDP table entries are deleted by the cleanups registered right before the
// writes that install them.
func (e *testEnv) cleanup(t *testing.T) {
	t.Log("Cleanup: restoring DUT state")
	e.enableLinecardIfDisabled(t)
	e.destroyStreams()
}

// deleteLLDPEntryIfPresent deletes the LLDP table entry from deviceID if a Read
// still returns it. Per the P4Runtime spec, a Read that fails with
// FAILED_PRECONDITION means no forwarding pipeline config is set on the device,
// so it holds no table entries.
func (e *testEnv) deleteLLDPEntryIfPresent(t *testing.T, deviceID uint64) {
	t.Helper()
	c := newP4RTClient(t, e.dut)
	if err := e.arbitrateAvailable(t, c, fmt.Sprintf("p4rt_cleanup_dev%d", deviceID), deviceID); err != nil {
		t.Errorf("Cleanup: MasterArbitrationUpdate for device_id %d failed: %v", deviceID, err)
		return
	}
	entities, err := readTableEntries(c, deviceID)
	if err != nil {
		if p4rtutils.CheckRPCErrorCode(err, codes.FailedPrecondition) != nil {
			t.Errorf("Cleanup: Read for device_id %d failed: %v", deviceID, err)
		}
		return
	}
	if verifyLLDPEntryPresent(entities) != nil {
		// The entry is no longer installed.
		return
	}
	if err := writeLLDPEntry(c, deviceID, p4pb.Update_DELETE); err != nil {
		t.Errorf("Cleanup: deleting LLDP entry on device_id %d failed: %v", deviceID, err)
	}
}

// destroyStreams tears down the StreamChannels created by the test that are still
// open and belong to one of deviceIDs, or all of them when no deviceIDs are given.
func (e *testEnv) destroyStreams(deviceIDs ...uint64) {
	for _, s := range e.streams {
		if len(deviceIDs) > 0 && !slices.Contains(deviceIDs, s.deviceID) {
			continue
		}
		name := s.name
		if s.client.StreamChannelGet(&name) != nil {
			s.client.StreamChannelDestroy(&name)
		}
	}
}

// selectSafeNodePair chooses an ordered pair (node1, node2) on distinct
// integrated circuits and distinct parent linecards where powering off
// node2.lcName will not sever the DUT's sole operational in-band management
// uplink. Pairs whose node2.lcName has a lower DisableSafetyRank (preferring a
// linecard with no active management uplinks) are chosen first; ties keep the
// deterministic sorted order of nodes.
func selectSafeNodePair(nodes []p4rtNode, mgmtLCs *components.ManagementLinecardState) (p4rtNode, p4rtNode, int, bool) {
	var best1, best2 p4rtNode
	bestRank := 0
	found := false
	for i := range nodes {
		for j := range nodes {
			if i == j || nodes[i].icName == nodes[j].icName || nodes[i].lcName == nodes[j].lcName {
				continue
			}
			rank, safe := mgmtLCs.DisableSafetyRank(nodes[j].lcName)
			if !safe {
				continue
			}
			if !found || rank < bestRank {
				best1, best2 = nodes[i], nodes[j]
				bestRank = rank
				found = true
			}
		}
	}
	return best1, best2, bestRank, found
}

// selectPortsOnDistinctLinecards selects two DUT ports whose P4RT integrated
// circuits are different and whose parent linecards are also different, as
// required by "Test environment setup", while avoiding selecting a node2
// linecard that hosts the DUT's sole operational in-band management uplink.
// Ports are evaluated in sorted order so the selection is deterministic.
func selectPortsOnDistinctLinecards(t *testing.T, dut *ondatra.DUTDevice) (p4rtNode, p4rtNode) {
	t.Helper()
	portToIC := p4rtutils.P4RTNodesByPort(t, dut)

	var ports []string
	for port, ic := range portToIC {
		if ic != "" {
			ports = append(ports, port)
		}
	}
	sort.Strings(ports)

	lcByIC := make(map[string]string)
	nodes := make([]p4rtNode, 0, len(ports))
	for _, port := range ports {
		ic := portToIC[port]
		if _, ok := lcByIC[ic]; !ok {
			lc, err := components.LinecardParent(t, dut, ic)
			if err != nil {
				t.Fatalf("Failed to find parent linecard for integrated circuit %s (port %s): %v", ic, port, err)
			}
			lcByIC[ic] = lc
		}
		nodes = append(nodes, p4rtNode{portID: port, icName: ic, lcName: lcByIC[ic]})
	}

	mgmtLCs, err := components.InBandManagementLinecards(t, dut)
	if err != nil {
		t.Fatalf("Failed to discover in-band management linecards: %v", err)
	}
	node1, node2, rank, ok := selectSafeNodePair(nodes, mgmtLCs)
	if !ok {
		t.Fatalf("Test requires two DUT ports on integrated circuits with different parent linecards where Linecard 2 can be safely powered off; P4RT nodes by port: %v, candidates: %+v, active mgmt linecards: %v, configured mgmt linecards: %v", portToIC, nodes, mgmtLCs.Active, mgmtLCs.Configured)
	}
	t.Logf("Selected node1 (stays up): %+v; node2 (power-cycled, management safety rank %d): %+v", node1, rank, node2)
	return node1, node2
}

// configureDeviceIDs implements the "Test environment setup" step "Configure P4RT
// node-id (device_id)": it sets /components/component/integrated-circuit/config/node-id
// to 111 and 222 on the integrated circuits of node1 and node2 in one gNMI
// SetRequest and waits for the state leaves to reflect the configured values.
//
// Before the push it registers a t.Cleanup that restores the node-ids configured
// on the DUT before the test: the previous value is put back where there was one,
// otherwise the leaf is deleted.
func configureDeviceIDs(t *testing.T, dut *ondatra.DUTDevice, node1, node2 p4rtNode) {
	t.Helper()
	type nodeIDConfig struct {
		ic     string
		id     uint64
		orig   uint64
		origOK bool
	}
	var cfgs []nodeIDConfig
	for _, d := range []struct {
		node p4rtNode
		id   uint64
	}{{node: node1, id: deviceID1}, {node: node2, id: deviceID2}} {
		orig, ok := gnmi.LookupConfig(t, dut, gnmi.OC().Component(d.node.icName).IntegratedCircuit().NodeId().Config()).Val()
		cfgs = append(cfgs, nodeIDConfig{ic: d.node.icName, id: d.id, orig: orig, origOK: ok})
	}

	t.Cleanup(func() {
		t.Log("Cleanup: restoring integrated-circuit node-ids")
		batch := &gnmi.SetBatch{}
		for _, c := range cfgs {
			path := gnmi.OC().Component(c.ic).IntegratedCircuit().NodeId().Config()
			if c.origOK {
				gnmi.BatchReplace(batch, path, c.orig)
			} else {
				gnmi.BatchDelete(batch, path)
			}
		}
		batch.Set(t, dut)
	})

	batch := &gnmi.SetBatch{}
	for _, c := range cfgs {
		t.Logf("Test environment setup: configuring node-id %d on integrated circuit %s", c.id, c.ic)
		gnmi.BatchReplace(batch, gnmi.OC().Component(c.ic).Config(), &oc.Component{
			Name:              ygot.String(c.ic),
			IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(c.id)},
		})
	}
	batch.Set(t, dut)
	awaitNodeID(t, dut, node1.icName, deviceID1)
	awaitNodeID(t, dut, node2.icName, deviceID2)
}

// awaitNodeID waits for /components/component/integrated-circuit/state/node-id of
// ic to report id, tolerating transient gNMI disconnects.
func awaitNodeID(t *testing.T, dut *ondatra.DUTDevice, ic string, id uint64) {
	t.Helper()
	query := gnmi.OC().Component(ic).IntegratedCircuit().NodeId().State()
	val, ok := components.WatchWithRetry(t, dut, query, nodeIDTimeout, nodeIDWatchRetryInterval, func(v *ygnmi.Value[uint64]) bool {
		got, present := v.Val()
		return present && got == id
	})
	if !ok {
		var got uint64
		if val != nil {
			got, _ = val.Val()
		}
		t.Fatalf("Component %s integrated-circuit node-id state got %v, want %d", ic, got, id)
	}
}

// configureInterfaceDUT returns the interface config for the given attributes
// with the P4RT port id set (/interfaces/interface/config/id).
func configureInterfaceDUT(dut *ondatra.DUTDevice, name string, id uint32, a *attrs.Attributes) *oc.Interface {
	i := &oc.Interface{
		Name:        ygot.String(name),
		Id:          ygot.Uint32(id),
		Description: ygot.String(a.Desc),
		Type:        oc.IETFInterfaces_InterfaceType_ethernetCsmacd,
	}
	if deviations.InterfaceEnabled(dut) {
		i.Enabled = ygot.Bool(true)
	}
	s4 := i.GetOrCreateSubinterface(0).GetOrCreateIpv4()
	if deviations.InterfaceEnabled(dut) {
		s4.Enabled = ygot.Bool(true)
	}
	s4.GetOrCreateAddress(a.IPv4).PrefixLength = ygot.Uint8(a.IPv4Len)
	return i
}

// configureDUT implements the "Test environment setup" DUT side: it configures
// DUT port-1 and port-2 with IPv4 addresses and P4RT port ids 20 and 21.
//
// Before the push it registers a t.Cleanup that restores the interface config
// present on the DUT before the test: the previous config is put back where there
// was one, otherwise the interface config is deleted.
func configureDUT(t *testing.T, dut *ondatra.DUTDevice, port1ID, port2ID string) {
	t.Helper()
	d := gnmi.OC()
	p1 := dut.Port(t, port1ID)
	p2 := dut.Port(t, port2ID)

	type intfConfig struct {
		name   string
		orig   *oc.Interface
		origOK bool
	}
	var cfgs []intfConfig
	for _, p := range []*ondatra.Port{p1, p2} {
		orig, ok := gnmi.LookupConfig(t, dut, d.Interface(p.Name()).Config()).Val()
		// Some DUTs report aggregation config (e.g. min-links) on non-LAG
		// interfaces. The aggregation container is only valid when the interface
		// type is ieee8023adLag, so replaying it would be rejected by the DUT.
		if ok && orig.GetType() != oc.IETFInterfaces_InterfaceType_ieee8023adLag {
			orig.Aggregation = nil
		}
		// Likewise, some DUTs report routed-vlan config on non-VLAN interfaces.
		// The routed-vlan container is only valid when the interface type is
		// l3ipvlan, so replaying it would be rejected by the DUT.
		if ok && orig.GetType() != oc.IETFInterfaces_InterfaceType_l3ipvlan {
			orig.RoutedVlan = nil
		}
		cfgs = append(cfgs, intfConfig{name: p.Name(), orig: orig, origOK: ok})
	}

	// On DUTs that need it (deviation ExplicitInterfaceInDefaultVRF), the test
	// assigns subinterface 0 of each port to the default network instance. The
	// network-instance interface entry references that subinterface, so the DUT
	// rejects restoring an interface config without it while the reference
	// exists. The entries added by the test are therefore deleted in the same
	// SetRequest as the interface restore (gNMI processes deletes first).
	ni := deviations.DefaultNetworkInstance(dut)
	var niIntfIDs []string
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		for _, p := range []*ondatra.Port{p1, p2} {
			id := p.Name() + ".0"
			if _, ok := gnmi.LookupConfig(t, dut, d.NetworkInstance(ni).Interface(id).Config()).Val(); !ok {
				niIntfIDs = append(niIntfIDs, id)
			}
		}
	}

	t.Cleanup(func() {
		t.Log("Cleanup: restoring DUT interface configs")
		batch := &gnmi.SetBatch{}
		for _, id := range niIntfIDs {
			gnmi.BatchDelete(batch, d.NetworkInstance(ni).Interface(id).Config())
		}
		for _, c := range cfgs {
			if c.origOK {
				gnmi.BatchReplace(batch, d.Interface(c.name).Config(), c.orig)
			} else {
				gnmi.BatchDelete(batch, d.Interface(c.name).Config())
			}
		}
		batch.Set(t, dut)
	})

	gnmi.Replace(t, dut, d.Interface(p1.Name()).Config(), configureInterfaceDUT(dut, p1.Name(), portID1, &dutPort1))
	gnmi.Replace(t, dut, d.Interface(p2.Name()).Config(), configureInterfaceDUT(dut, p2.Name(), portID2, &dutPort2))

	if deviations.ExplicitPortSpeed(dut) {
		fptest.SetPortSpeed(t, p1)
		fptest.SetPortSpeed(t, p2)
	}
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		fptest.AssignToNetworkInstance(t, dut, p1.Name(), deviations.DefaultNetworkInstance(dut), 0)
		fptest.AssignToNetworkInstance(t, dut, p2.Name(), deviations.DefaultNetworkInstance(dut), 0)
	}
}

// configureATE implements the "Test environment setup" ATE side: ATE port-1 and
// port-2 connected to DUT port-1 and port-2 respectively.
func configureATE(t *testing.T, ate *ondatra.ATEDevice, port1ID, port2ID string) gosnappi.Config {
	t.Helper()
	top := gosnappi.NewConfig()
	atePort1.AddToOTG(top, ate.Port(t, port1ID), &dutPort1)
	atePort2.AddToOTG(top, ate.Port(t, port2ID), &dutPort2)
	return top
}

// loadP4Info loads the WBB P4Info sent in P4RT-1.3.1 Step 2 and P4RT-1.3.2 Step 1.
func loadP4Info(t *testing.T) *p4configpb.P4Info {
	t.Helper()
	p4Info, err := utils.P4InfoLoad(p4InfoFile)
	if err != nil {
		t.Fatalf("Errors seen when loading p4info file: %v", err)
	}
	return p4Info
}

// newP4RTClient returns a P4RT client using the DUT's P4RT connection, retrying
// on transient dial failures (for example, during in-band management failover).
func newP4RTClient(t *testing.T, dut *ondatra.DUTDevice) *p4rt_client.P4RTClient {
	t.Helper()
	deadline := time.Now().Add(p4rtReconnectTimeout)
	var lastErr string
	for attempt := 1; ; attempt++ {
		client := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
		var setErr error
		errMsg := testt.CaptureFatal(t, func(t testing.TB) {
			setErr = client.P4rtClientSet(dut.RawAPIs().P4RT(t))
		})
		if errMsg == nil {
			if setErr != nil {
				t.Fatalf("Could not initialize P4RT client: %v", setErr)
			}
			return client
		}
		lastErr = *errMsg
		if time.Now().Add(p4rtReconnectInterval).After(deadline) {
			t.Fatalf("Could not fetch P4RT client after %v (%d attempts): %s", p4rtReconnectTimeout, attempt, lastErr)
		}
		t.Logf("Transient error fetching P4RT client (attempt %d), retrying in %v: %s", attempt, p4rtReconnectInterval, lastErr)
		time.Sleep(p4rtReconnectInterval)
	}
}

// electionID returns the election id used by every primary client of the test.
func electionID() *p4pb.Uint128 {
	return &p4pb.Uint128{High: electionIDHigh, Low: electionIDLow}
}

// streamParams returns StreamChannel parameters for deviceID.
func streamParams(name string, deviceID uint64) *p4rt_client.P4RTStreamParameters {
	return &p4rt_client.P4RTStreamParameters{
		Name:        name,
		DeviceId:    deviceID,
		ElectionIdH: electionIDHigh,
		ElectionIdL: electionIDLow,
	}
}

func (e *testEnv) recordStream(client *p4rt_client.P4RTClient, name string, deviceID uint64) {
	ref := streamRef{client: client, name: name, deviceID: deviceID}
	if !slices.Contains(e.streams, ref) {
		e.streams = append(e.streams, ref)
	}
}

// isTransientP4RTError reports whether err is a transient transport, dial, or
// timeout failure (e.g., while in-band management routing reconverges onto a
// surviving uplink after powering off a linecard). Non-transient P4RT server
// rejections such as NOT_FOUND or PERMISSION_DENIED return false.
func isTransientP4RTError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if s, ok := status.FromError(err); ok {
		return s.Code() == codes.Unavailable || s.Code() == codes.DeadlineExceeded
	}
	return false
}

// arbitrate opens the StreamChannel name for deviceID on client, sends a
// MasterArbitrationUpdate and returns nil if the client became primary, or the
// error (gRPC status when reported by the server) otherwise.
func (e *testEnv) arbitrate(client *p4rt_client.P4RTClient, name string, deviceID uint64) error {
	p4rtutils.DrainStreamTermErr(client.StreamTermErr)
	e.recordStream(client, name, deviceID)
	return p4rtutils.StreamArbitrate(client, streamParams(name, deviceID), arbitrationTimeout)
}

// arbitrateAvailable runs MasterArbitrationUpdate for a device_id that is
// expected to be available, retrying across p4rtReconnectTimeout on transient
// transport, dial, or timeout errors (e.g., gRPC Unavailable or arbitration
// timeout during in-band management failover after powering off another
// linecard). Each attempt uses a fresh stream name because go-p4's
// StreamChannelDestroy removes streams asynchronously and reusing a name can
// race with the exiting receive goroutine.
func (e *testEnv) arbitrateAvailable(t *testing.T, client *p4rt_client.P4RTClient, name string, deviceID uint64) error {
	t.Helper()
	deadline := time.Now().Add(p4rtReconnectTimeout)
	for attempt := 1; ; attempt++ {
		attemptName := fmt.Sprintf("%s_attempt%d", name, attempt)
		err := e.arbitrate(client, attemptName, deviceID)
		if err == nil {
			return nil
		}
		if client.StreamChannelGet(&attemptName) != nil {
			client.StreamChannelDestroy(&attemptName)
		}
		if !isTransientP4RTError(err) {
			return err
		}
		if time.Now().Add(p4rtReconnectInterval).After(deadline) {
			return fmt.Errorf("arbitration for device_id %d failed after %v (%d attempts): %w", deviceID, p4rtReconnectTimeout, attempt, err)
		}
		t.Logf("Transient P4RT error during arbitration for device_id %d (attempt %d, stream %q), retrying in %v: %v", deviceID, attempt, attemptName, p4rtReconnectInterval, err)
		time.Sleep(p4rtReconnectInterval)
	}
}

// setForwardingPipeline sends the WBB P4Info via SetForwardingPipelineConfig
// (VERIFY_AND_COMMIT) to deviceID.
func setForwardingPipeline(client *p4rt_client.P4RTClient, deviceID uint64, p4Info *p4configpb.P4Info) error {
	return client.SetForwardingPipelineConfig(p4rtutils.SetForwardingPipelineConfigGet(deviceID, electionID(), p4Info, pipelineCookie))
}

// verifyForwardingPipeline verifies with GetForwardingPipelineConfig that the
// P4Info pushed by a successful SetForwardingPipelineConfig is in effect.
func verifyForwardingPipeline(t *testing.T, client *p4rt_client.P4RTClient, deviceID uint64, want *p4configpb.P4Info) {
	t.Helper()
	resp, err := client.GetForwardingPipelineConfig(&p4pb.GetForwardingPipelineConfigRequest{
		DeviceId:     deviceID,
		ResponseType: p4pb.GetForwardingPipelineConfigRequest_P4INFO_AND_COOKIE,
	})
	if err != nil {
		t.Fatalf("GetForwardingPipelineConfig for device_id %d failed: %v", deviceID, err)
	}
	if diff := cmp.Diff(want, resp.GetConfig().GetP4Info(), protocmp.Transform()); diff != "" {
		t.Errorf("GetForwardingPipelineConfig for device_id %d: P4Info diff (-want +got):\n%s", deviceID, diff)
	}
}

// lldpUpdate returns the AclWbbIngressTableEntry update for LLDP
// (ethertype 0x88CC) used in P4RT-1.3.1 Step 3 and P4RT-1.3.2.
func lldpUpdate(updateType p4pb.Update_Type) *p4pb.Update {
	return p4rtutils.ACLWbbIngressTableEntryGet([]*p4rtutils.ACLWbbIngressTableEntryInfo{{
		Type:          updateType,
		EtherType:     lldpEtherType,
		EtherTypeMask: 0xFFFF,
		Priority:      1,
	}})[0]
}

// writeLLDPEntry sends a Write RPC with the LLDP AclWbbIngressTableEntry to deviceID.
func writeLLDPEntry(client *p4rt_client.P4RTClient, deviceID uint64, updateType p4pb.Update_Type) error {
	return client.Write(&p4pb.WriteRequest{
		DeviceId:   deviceID,
		ElectionId: electionID(),
		Updates:    []*p4pb.Update{lldpUpdate(updateType)},
		Atomicity:  p4pb.WriteRequest_CONTINUE_ON_ERROR,
	})
}

// readTableEntries sends a Read RPC for the acl_wbb_ingress_table entries of deviceID.
func readTableEntries(client *p4rt_client.P4RTClient, deviceID uint64) ([]*p4pb.Entity, error) {
	return p4rtutils.ReadTableEntries(client, deviceID, p4rtutils.WbbTableMap["acl_wbb_ingress_table"])
}

// awaitRPCStatus calls rpc until check accepts its returned error or
// notFoundTimeout expires, and returns nil on success or the last mismatch
// otherwise. It is used for RPCs sent right after a device goes down, which the
// P4RT server may reflect asynchronously; the expected status is unchanged.
func awaitRPCStatus(rpc func() error, check func(error) error) error {
	deadline := time.Now().Add(notFoundTimeout)
	for {
		err := check(rpc())
		if err == nil {
			return nil
		}
		if time.Now().Add(notFoundPollInterval).After(deadline) {
			return fmt.Errorf("expected status not received within %v: %w", notFoundTimeout, err)
		}
		time.Sleep(notFoundPollInterval)
	}
}

// verifyNotFound verifies that err, returned by an RPC sent to a down or
// unconfigured device_id, is a NOT_FOUND gRPC status. If the
// P4rtDeviceDownRpcNotFoundUnsupported deviation is set, a different status is
// logged instead of reported as an error. If deviationCodes is not empty, the
// deviation only accepts a gRPC status with one of those codes.
func verifyNotFound(t *testing.T, dut *ondatra.DUTDevice, desc string, err error, deviationCodes ...codes.Code) {
	t.Helper()
	notFoundErr := p4rtutils.CheckRPCErrorNotFound(err)
	if notFoundErr == nil {
		return
	}
	if !deviations.P4rtDeviceDownRpcNotFoundUnsupported(dut) {
		t.Errorf("%s: %v", desc, notFoundErr)
		return
	}
	if len(deviationCodes) > 0 {
		if err := checkRPCErrorCodeIn(err, deviationCodes); err != nil {
			t.Errorf("%s (deviation P4rtDeviceDownRpcNotFoundUnsupported): %v", desc, err)
			return
		}
	}
	t.Logf("%s: %v; allowed by deviation P4rtDeviceDownRpcNotFoundUnsupported", desc, notFoundErr)
}

// checkRPCErrorCodeIn returns nil if err is a gRPC status whose code is one of
// want, and an error otherwise (including when the RPC succeeded).
func checkRPCErrorCodeIn(err error, want []codes.Code) error {
	for _, c := range want {
		if p4rtutils.CheckRPCErrorCode(err, c) == nil {
			return nil
		}
	}
	return fmt.Errorf("got %v, want a gRPC status with one of the codes %v", err, want)
}

// verifyLLDPEntryPresent verifies the LLDP AclWbbIngressTableEntry is among the
// entities returned by a Read RPC.
func verifyLLDPEntryPresent(entities []*p4pb.Entity) error {
	want := lldpUpdate(p4pb.Update_INSERT).GetEntity()
	for _, e := range entities {
		if cmp.Equal(e, want, protocmp.Transform(), protocmp.IgnoreFields(&p4pb.TableEntry{}, "meter_config", "counter_data")) {
			return nil
		}
	}
	return fmt.Errorf("LLDP table entry not found in Read response: got %v, want %v", entities, want)
}

// lldpFrame returns a minimal LLDP Ethernet frame used as PacketOut payload in
// P4RT-1.3.1 Step 5.
func lldpFrame() []byte {
	return []byte{
		0x01, 0x80, 0xc2, 0x00, 0x00, 0x0e, // Destination MAC: LLDP nearest bridge.
		0x02, 0x00, 0x00, 0x00, 0x00, 0x01, // Source MAC (locally administered).
		0x88, 0xcc, // EtherType: LLDP.
		0x02, 0x07, 0x04, 0x02, 0x00, 0x00, 0x00, 0x00, 0x01, // Chassis ID TLV (MAC).
		0x04, 0x02, 0x07, 0x31, // Port ID TLV (locally assigned "1").
		0x06, 0x02, 0x00, 0x78, // TTL TLV (120s).
		0x00, 0x00, // End of LLDPDU TLV.
	}
}
