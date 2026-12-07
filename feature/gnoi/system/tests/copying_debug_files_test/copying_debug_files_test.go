// Copyright 2022 Google LLC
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
package copying_debug_files_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	comps "github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/system"
	fpb "github.com/openconfig/gnoi/file"
	hpb "github.com/openconfig/gnoi/healthz"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi/oc"
)

var (
	processName = map[ondatra.Vendor]string{
		ondatra.NOKIA:   "sr_qos_mgr",
		ondatra.ARISTA:  "IpRib",
		ondatra.JUNIPER: "rpd",
		ondatra.CISCO:   "ifmgr",
	}
	components = map[ondatra.Vendor]string{
		ondatra.ARISTA:  "Chassis",
		ondatra.CISCO:   "Rack 0",
		ondatra.JUNIPER: "CHASSIS0",
		ondatra.NOKIA:   "Chassis",
	}
	componentName = map[string]string{}
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// Test cases:
//  0) Crash a process in the software using some specific command.
//  1) Issue gnoi healthz grpc call to chassis.
//  2) Validate the device returns relevant information with STATUS_HEALTHY
//  3) Validate the healthz return contains information to debug offline like core file
// Topology:
//   DUT
//
// Test notes:
// Note: Initiating checkin to experimental
//  - KillProcess system call is used to kill a process.
//  - The healthz call needs to be modified to reflect the right component and its path.
//
//  - gnoi operation commands can be sent and tested using CLI command grpcurl.
//    https://github.com/fullstorydev/grpcurl
//

func TestCopyingDebugFiles(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	gnoiClient := dut.RawAPIs().GNOI(t)
	if _, ok := processName[dut.Vendor()]; !ok {
		t.Fatalf("Please add support for vendor %v in var processName", dut.Vendor())
	}
	pID := system.FindProcessIDByName(t, dut, processName[dut.Vendor()])
	if pID == 0 {
		t.Fatalf("process %v not found on device", processName[dut.Vendor()])
	}
	killProcessRequest := &spb.KillProcessRequest{
		Signal:  spb.KillProcessRequest_SIGNAL_KILL,
		Name:    processName[dut.Vendor()],
		Pid:     uint32(pID),
		Restart: true,
	}
	processKillResponse, err := gnoiClient.System().KillProcess(context.Background(), killProcessRequest)
	if err != nil {
		t.Fatalf("Failed to restart process %v with unexpected err: %v", processName[dut.Vendor()], err)
	}

	t.Logf("gnoiClient.System().KillProcess() response: %v, err: %v", processKillResponse, err)
	t.Logf("Wait 60 seconds for process to restart ...")
	time.Sleep(60 * time.Second)

	ccList := comps.FindComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD)
	t.Logf("Found CONTROLLER_CARD list: %v", ccList)
	var activeCC string
	if deviations.ChassisGetRPCUnsupported(dut) {
		if len(ccList) < 2 {
			switch dut.Vendor() {
			case ondatra.CISCO:
				activeCC = "0/RP0/CPU0"
			}
		} else {
			standbyControllerName, activeControllerName := comps.FindStandbyControllerCard(t, dut, ccList)
			t.Logf("Standby RP: %v, Active RP: %v", standbyControllerName, activeControllerName)
			activeCC = activeControllerName
		}
		componentName = map[string]string{"name": activeCC + "-" + processName[dut.Vendor()]} // example: 0/RP0/CPU0-ifmgr
	} else {
		componentName = map[string]string{"name": components[dut.Vendor()]}
	}
	t.Logf("Component Name: %v", componentName)

	// Define the path once so it's consistent for both Check and Get
	healthPath := &tpb.Path{
		Elem: []*tpb.PathElem{
			{Name: "components"},
			{Name: "component", Key: componentName},
		},
	}
	healthPath.Origin = "openconfig"

	// Trigger an active health check using Check()
	checkReq := &hpb.CheckRequest{
		Path: healthPath,
	}
	t.Logf("Triggering Healthz Check for %v", componentName)
	chkRes, checkErr := gnoiClient.Healthz().Check(context.Background(), checkReq)
	if checkErr != nil {
		t.Logf("Warning: Healthz Check failed (may not be supported for this component): %v", checkErr)
	}
	if chkRes != nil && chkRes.GetStatus() != nil {
		t.Cleanup(func() {
			cleanupHealthzArtifacts(t, dut, healthPath, chkRes)
		})
	}

	// Poll for the results using Get()
	req := &hpb.GetRequest{
		Path: healthPath,
	}

	var validResponse *hpb.GetResponse
	for i := 0; i < 5; i++ {
		validResponse, err = gnoiClient.Healthz().Get(context.Background(), req)
		if err == nil {
			break
		}
		t.Logf("Healthz Get attempt %d failed: %v", i+1, err)
		time.Sleep(30 * time.Second)
	}
	if dut.Vendor() == ondatra.JUNIPER {
		t.Logf("Waiting 120s between Healthz RPC calls for Juniper...")
		time.Sleep(120 * time.Second)
	}
	t.Logf("Error: %v", err)
	switch dut.Vendor() {
	case ondatra.ARISTA:
		t.Log("Skip logging validResponse for Arista")
	default:
		t.Logf("Response: %v", validResponse)
	}
	if err != nil {
		t.Errorf("Unexpected error on healthz get response after restart of %v: %v", processName[dut.Vendor()], err)
	}
}

func TestChassisComponentArtifacts(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	gnoiClient := dut.RawAPIs().GNOI(t)
	componentName := map[string]string{"name": components[dut.Vendor()]}
	// Execute Healthz Check RPC for the chassis component.
	chkReq := &hpb.CheckRequest{
		Path: &tpb.Path{
			Elem: []*tpb.PathElem{
				{
					Name: "components",
				},
				{
					Name: "component",
					Key:  componentName,
				},
			},
		},
	}
	chkReq.Path.Origin = "openconfig"
	t.Logf("Executing Healthz Check RPC for component %v", componentName["name"])
	chkRes, err := gnoiClient.Healthz().Check(context.Background(), chkReq)
	if err != nil {
		t.Fatalf("Unexpected error on executing Healthz Check RPC: %v", err)
	}
	t.Cleanup(func() {
		cleanupHealthzArtifacts(t, dut, chkReq.GetPath(), chkRes)
	})
	// Fetch artifact related metadata that was returned in the Check Response.
	artifacts := chkRes.GetStatus().GetArtifacts()
	if len(artifacts) == 0 {
		t.Fatalf("Artifacts received for component %v after executing Healthz Check RPC - want non-nil, got nil", componentName["name"])
	}
	t.Logf("Artifacts received for component %v: %v", componentName["name"], artifacts)
	// Fetch artifact details by executing ArtifactRequest and passing the artifact ID along.
	for _, artifact := range artifacts {
		artID := artifact.GetId()
		t.Logf("Executing ArtifactRequest for artifact ID %v", artID)
		artReq := &hpb.ArtifactRequest{
			Id: artID,
		}
		// Verify that a valid response is received.
		artRes, err := gnoiClient.Healthz().Artifact(context.Background(), artReq)
		if err != nil {
			t.Fatalf("Unexpected error on executing Healthz Artifact RPC: %v", err)
		}
		h1, err := artRes.Header()
		t.Logf("Header of artifact %v: %v", artID, h1)
		if err != nil {
			t.Fatalf("Unexpected error when fetching the header of artifact %v: %v", artID, err)
		}
	}
}

func cleanupHealthzArtifacts(t *testing.T, dut *ondatra.DUTDevice, healthPath *tpb.Path, chkRes *hpb.CheckResponse) {
	t.Helper()
	if chkRes == nil || chkRes.GetStatus() == nil {
		return
	}
	gnoiClient := dut.RawAPIs().GNOI(t)
	ackSucceeded := false
	if eventID := strings.TrimSpace(chkRes.GetStatus().GetId()); eventID != "" {
		t.Logf("Acknowledging Healthz event %v to free device storage...", eventID)
		ackReq := &hpb.AcknowledgeRequest{
			Path: healthPath,
			Id:   eventID,
		}
		if _, ackErr := gnoiClient.Healthz().Acknowledge(context.Background(), ackReq); ackErr != nil {
			t.Logf("Warning: Failed to acknowledge Healthz event %v: %v", ackReq.Id, ackErr)
		} else {
			ackSucceeded = true
		}
	} else {
		t.Logf("Healthz Check response has empty event ID; skipping Acknowledge RPC")
	}
	if ackSucceeded {
		return
	}
	rawDir := strings.TrimSpace(deviations.HealthzArtifactCleanupDir(dut))
	if rawDir == "" {
		return
	}
	cleanupDir := filepath.Clean(rawDir)
	if !filepath.IsAbs(cleanupDir) || cleanupDir == "/" {
		t.Logf("Warning: Skipping manual sweep with invalid cleanup directory %q", rawDir)
		return
	}
	for _, artifact := range chkRes.GetStatus().GetArtifacts() {
		if artifact == nil {
			continue
		}
		artID := strings.TrimSpace(artifact.GetId())
		if artID == "" || artID == "." || artID == ".." {
			t.Logf("Warning: Skipping invalid artifact ID %q", artifact.GetId())
			continue
		}
		remotePath := artID
		if !filepath.IsAbs(remotePath) {
			remotePath = filepath.Join(cleanupDir, remotePath)
		}
		remotePath = filepath.Clean(remotePath)
		rel, err := filepath.Rel(cleanupDir, remotePath)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Logf("Warning: Skipping artifact path %q outside cleanup directory %q", remotePath, cleanupDir)
			continue
		}
		if _, rmErr := gnoiClient.File().Remove(context.Background(), &fpb.RemoveRequest{RemoteFile: remotePath}); rmErr != nil {
			t.Logf("Warning: Manual sweep failed to remove artifact %v: %v", artID, rmErr)
		} else {
			t.Logf("Manual Sweep: Successfully removed artifact %v from disk to prevent storage leak", artID)
		}
	}
}
