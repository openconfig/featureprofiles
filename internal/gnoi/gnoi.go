// Copyright 2024 Google LLC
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

// Package gnoi provides utilities for interacting with the gNOI API.
package gnoi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/system"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/testt"
	"github.com/openconfig/ygnmi/ygnmi"
)

var (
	daemonProcessNames = map[ondatra.Vendor]map[Daemon]string{
		ondatra.ARISTA: {
			GRIBI:   "Gribi",
			OCAGENT: "Octa",
			P4RT:    "P4Runtime",
			ROUTING: "Bgp-main",
			ISIS:    "Isis",
			GNPSI:   "Gnpsi",
		},
		ondatra.CISCO: {
			GRIBI:   "emsd",
			OCAGENT: "emsd",
			P4RT:    "emsd",
			ROUTING: "emsd",
		},
		ondatra.JUNIPER: {
			GRIBI:   "rpd",
			OCAGENT: "mgd-api",
			P4RT:    "p4-switch",
			ROUTING: "rpd",
		},
		ondatra.NOKIA: {
			GRIBI:   "sr_grpc_server",
			OCAGENT: "sr_oc_mgmt_server",
			P4RT:    "sr_grpc_server",
			ROUTING: "sr_bgp_mgr",
		},
	}

	// alternateDaemonProcessNames lists version-specific fallback process names
	// checked by KillProcess when the primary name in daemonProcessNames is not
	// running on the device.
	alternateDaemonProcessNames = map[ondatra.Vendor]map[Daemon][]string{
		ondatra.ARISTA: {
			// Newer EOS releases renamed the OpenConfig/gNMI daemon from Octa to OpenConfig.
			OCAGENT: {"OpenConfig"},
		},
	}
)

// Daemon is the type of the daemon on the device.
type Daemon string

const (
	// GRIBI is the gRIBI daemon.
	GRIBI Daemon = "GRIBI"
	// OCAGENT is the OpenConfig agent daemon.
	OCAGENT Daemon = "OCAGENT"
	// P4RT is the P4RT daemon.
	P4RT Daemon = "P4RT"
	// ROUTING is the routing daemon.
	ROUTING Daemon = "ROUTING"
	// ISIS is the Isis daemon
	ISIS Daemon = "ISIS"
	// GNPSI is the gNPSI daemon
	GNPSI Daemon = "GNPSI"
)

// signal type of termination request
const (
	SigTerm        = spb.KillProcessRequest_SIGNAL_TERM
	SigKill        = spb.KillProcessRequest_SIGNAL_KILL
	SigHup         = spb.KillProcessRequest_SIGNAL_HUP
	SigAbort       = spb.KillProcessRequest_SIGNAL_ABRT
	SigUnspecified = spb.KillProcessRequest_SIGNAL_UNSPECIFIED
)

// KillProcess terminates the daemon on the DUT.
func KillProcess(t *testing.T, dut *ondatra.DUTDevice, daemon Daemon, signal spb.KillProcessRequest_Signal, restart bool, waitForRestart bool) {
	t.Helper()

	candidates, err := daemonProcessCandidates(dut.Vendor(), daemon)
	if err != nil {
		t.Fatalf("Daemon %s not defined for vendor %s", daemon, dut.Vendor().String())
	}
	pList := gnmi.GetAll[*oc.System_Process](t, dut, gnmi.OC().System().ProcessAny().State())
	daemonName, pid := resolveProcessCandidate(candidates, func(name string) uint64 {
		for _, proc := range pList {
			if proc.GetName() == name {
				return proc.GetPid()
			}
		}
		return 0
	})
	if pid == 0 {
		t.Fatalf("process %s not found on device", strings.Join(candidates, " or "))
	}

	gnoiClient := dut.RawAPIs().GNOI(t)
	killProcessRequest := &spb.KillProcessRequest{
		Signal:  signal,
		Name:    daemonName,
		Pid:     uint32(pid),
		Restart: restart,
	}
	_, err = gnoiClient.System().KillProcess(context.Background(), killProcessRequest)
	if err != nil {
		t.Logf("Error: %v in executing the kill process %v", err.Error(), daemonName)
		if daemon == OCAGENT && waitForRestart {
			t.Logf("Tolerating expected disconnect/error during %s self-restart; waiting for agent to restart", daemonName)
		} else {
			if signal == SigTerm {
				t.Logf("Retrying with SIGNAL_KILL (cold restart)...")
				currentPid := system.FindProcessIDByName(t, dut, daemonName)
				if currentPid != 0 {
					killProcessRequest.Pid = uint32(currentPid)
				}
				killProcessRequest.Signal = SigKill
				_, err = gnoiClient.System().KillProcess(context.Background(), killProcessRequest)
			}
			if err != nil {
				t.Fatalf("Failed to kill process %v: %v", daemonName, err)
			}
		}
	}

	if waitForRestart {
		// Retry gNMI WatchAll on transient stream/connection errors while the
		// daemon is restarting and rebinding its gRPC port (mirrors
		// AwaitSwitchoverReady). Besides OCAGENT, some vendors serve gNMI from
		// the same process as other daemons, so the stream can drop for any
		// daemon.
		const retryBackoff = 5 * time.Second
		deadline := time.Now().Add(2 * time.Minute)
		for {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				t.Fatalf("Timed out waiting for process %s to restart with a new PID", daemonName)
			}
			var restarted bool
			errMsg := testt.CaptureFatal(t, func(t testing.TB) {
				_, restarted = gnmi.WatchAll(
					t,
					dut.GNMIOpts().WithYGNMIOpts(
						ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
						ygnmi.WithSampleInterval(10*time.Second),
					),
					gnmi.OC().System().ProcessAny().State(),
					remaining,
					func(p *ygnmi.Value[*oc.System_Process]) bool {
						val, ok := p.Val()
						if !ok {
							return false
						}
						return val.GetName() == daemonName && val.GetPid() != pid
					},
				).Await(t)
			})
			if errMsg == nil {
				if restarted {
					break
				}
				t.Fatalf("Timed out waiting for process %s to restart with a new PID", daemonName)
			}
			if time.Until(deadline) <= retryBackoff {
				t.Fatalf("Error waiting for process %s to restart with a new PID: %s", daemonName, *errMsg)
			}
			t.Logf("Waiting for process %s to restart interrupted, retrying: %s", daemonName, *errMsg)
			time.Sleep(retryBackoff)
		}
	}
}

// FetchProcessName returns the primary name of the daemon on the DUT based on the vendor.
func FetchProcessName(dut *ondatra.DUTDevice, daemon Daemon) (string, error) {
	daemons, ok := daemonProcessNames[dut.Vendor()]
	if !ok {
		return "", fmt.Errorf("unsupported vendor: %s", dut.Vendor().String())
	}
	d, ok := daemons[daemon]
	if !ok {
		return "", fmt.Errorf("daemon %s not defined for vendor %s", daemon, dut.Vendor().String())
	}
	return d, nil
}

// daemonProcessCandidates returns the primary process name followed by any
// version-specific alternate names for daemon on vendor.
func daemonProcessCandidates(vendor ondatra.Vendor, daemon Daemon) ([]string, error) {
	daemons, ok := daemonProcessNames[vendor]
	if !ok {
		return nil, fmt.Errorf("unsupported vendor: %s", vendor.String())
	}
	primary, ok := daemons[daemon]
	if !ok {
		return nil, fmt.Errorf("daemon %s not defined for vendor %s", daemon, vendor.String())
	}
	candidates := []string{primary}
	if alternates, ok := alternateDaemonProcessNames[vendor]; ok {
		candidates = append(candidates, alternates[daemon]...)
	}
	return candidates, nil
}

// resolveProcessCandidate returns the first candidate name for which findPID
// reports a non-zero PID, stopping immediately on the first match.
func resolveProcessCandidate(candidates []string, findPID func(string) uint64) (string, uint64) {
	for _, candidate := range candidates {
		if pid := findPID(candidate); pid != 0 {
			return candidate, pid
		}
	}
	return "", 0
}

// RestartRoutingProcess restarts the routing daemon on the DUT via gNOI and waits for it to restart.
// If the device does not support restarting the routing process via gNOI, the test is skipped.
func RestartRoutingProcess(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if deviations.RoutingRestartViaGnoiUnsupported(dut) {
		t.Skip("Skipping routing restart via gNOI due to deviation")
	}
	KillProcess(t, dut, ROUTING, SigTerm, true, true)
}

// SwitchControlProcessor triggers a switchover to the standby controller card
// following the gNOI-3.3 supervisor switchover pattern. It returns false
// without sending any RPC when the DUT reports fewer than two controller cards,
// since a switchover is not possible. On success it returns true together with
// the names of the previously active and previously standby controller cards.
func SwitchControlProcessor(t *testing.T, dut *ondatra.DUTDevice) (switched bool, prevActive, prevStandby string) {
	t.Helper()
	cards := components.FindComponentsByType(t, dut, oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD)
	if len(cards) < 2 {
		t.Logf("DUT reports %d controller card(s) %v; supervisor switchover is not applicable", len(cards), cards)
		return false, "", ""
	}
	standby, active := components.FindStandbyControllerCard(t, dut, cards)
	gnmi.Await(t, dut, gnmi.OC().Component(active).SwitchoverReady().State(), 30*time.Minute, true)
	req := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(standby, deviations.GNOISubcomponentPath(dut)),
	}
	t.Logf("SwitchControlProcessorRequest: %v", req)
	if _, err := dut.RawAPIs().GNOI(t).System().SwitchControlProcessor(context.Background(), req); err != nil {
		t.Fatalf("SwitchControlProcessor(%v) failed: %v", req, err)
	}
	t.Logf("Successfully triggered SwitchControlProcessor from %q to %q", active, standby)
	return true, active, standby
}

// switchoverRetryBackoff is the delay before re-subscribing after the gNMI
// stream is reset while control processors converge after a switchover.
const switchoverRetryBackoff = 30 * time.Second

// AwaitSwitchoverReady waits up to timeout for component's switchover-ready
// state to be true. The gNMI stream may be reset while control processors
// converge after a switchover, so a failed Await is retried after
// switchoverRetryBackoff until timeout expires.
func AwaitSwitchoverReady(t *testing.T, dut *ondatra.DUTDevice, component string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		errMsg := testt.CaptureFatal(t, func(t testing.TB) {
			gnmi.Await(t, dut, gnmi.OC().Component(component).SwitchoverReady().State(), time.Until(deadline), true)
		})
		if errMsg == nil {
			return
		}
		if time.Until(deadline) <= switchoverRetryBackoff {
			t.Fatalf("Component %s not switchover-ready within %v: %s", component, timeout, *errMsg)
		}
		t.Logf("Waiting for %s switchover-ready interrupted, retrying: %s", component, *errMsg)
		time.Sleep(switchoverRetryBackoff)
	}
}

// RebootSubcomponentRequest returns a gNOI System.Reboot request with method
// COLD, no delay and the given message, targeting the single subcomponent
// name. useNameOnly is the value of deviations.GNOISubcomponentPath(dut).
func RebootSubcomponentRequest(name, message string, useNameOnly bool) *spb.RebootRequest {
	return &spb.RebootRequest{
		Method:        spb.RebootMethod_COLD,
		Delay:         0,
		Message:       message,
		Subcomponents: []*tpb.Path{components.GetSubcomponentPath(name, useNameOnly)},
		Force:         false,
	}
}

// RebootSubcomponent sends the request built by RebootSubcomponentRequest
// using sys and returns the RPC error, so that callers can either require
// success or assert on a specific error code.
func RebootSubcomponent(ctx context.Context, sys spb.SystemClient, name, message string, useNameOnly bool) error {
	_, err := sys.Reboot(ctx, RebootSubcomponentRequest(name, message, useNameOnly))
	return err
}

// RebootChassisRequest returns a gNOI System.Reboot request with method COLD,
// no delay, no subcomponents (the whole chassis), force set, and the given
// message. Force is set because some devices reject a COLD chassis reboot over
// gNOI without it; the gNOI-3.1 complete chassis reboot test does the same.
func RebootChassisRequest(message string) *spb.RebootRequest {
	return &spb.RebootRequest{
		Method:  spb.RebootMethod_COLD,
		Delay:   0,
		Message: message,
		Force:   true,
	}
}

// RebootChassis sends the request built by RebootChassisRequest using sys and
// returns the RPC error. The device may reset the connection before it
// replies, so callers typically tolerate codes.Unavailable and
// codes.DeadlineExceeded and verify the reboot from /system/state/boot-time.
func RebootChassis(ctx context.Context, sys spb.SystemClient, message string) error {
	_, err := sys.Reboot(ctx, RebootChassisRequest(message))
	return err
}

// InitiateSupervisorSwitchover triggers a gNOI SwitchControlProcessor RPC to the requested target supervisor.
func InitiateSupervisorSwitchover(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, standbySupervisor string) *spb.SwitchControlProcessorResponse {
	t.Helper()
	gnoiClient := dut.RawAPIs().GNOI(t)
	useNameOnly := deviations.GNOISubcomponentPath(dut)
	switchoverRequest := &spb.SwitchControlProcessorRequest{
		ControlProcessor: components.GetSubcomponentPath(standbySupervisor, useNameOnly),
	}
	t.Logf("switchoverRequest: %v", switchoverRequest)
	switchoverResponse, err := gnoiClient.System().SwitchControlProcessor(ctx, switchoverRequest)
	if err != nil {
		t.Fatalf("Failed to perform control processor switchover with unexpected err: %v", err)
	}
	t.Logf("gnoiClient.System().SwitchControlProcessor() response: %v, err: %v", switchoverResponse, err)

	want := standbySupervisor
	got := ""
	if useNameOnly {
		if len(switchoverResponse.GetControlProcessor().GetElem()) > 0 {
			got = switchoverResponse.GetControlProcessor().GetElem()[0].GetName()
		}
	} else {
		if len(switchoverResponse.GetControlProcessor().GetElem()) > 1 {
			got = switchoverResponse.GetControlProcessor().GetElem()[1].GetKey()["name"]
		}
	}
	if got != want {
		t.Fatalf("switchoverResponse.GetControlProcessor() card name: got %v, want %v", got, want)
	}
	if got, want := switchoverResponse.GetVersion(), ""; got == want {
		t.Errorf("switchoverResponse.GetVersion(): got %v, want non-empty version", got)
	}
	if got := switchoverResponse.GetUptime(); got == 0 {
		t.Errorf("switchoverResponse.GetUptime(): got %v, want > 0", got)
	}
	return switchoverResponse
}

// WaitForSwitchoverCompletion polls gNMI CurrentDatetime until the newly promoted supervisor responds or maxSwitchoverTime exceeds.
func WaitForSwitchoverCompletion(t *testing.T, dut *ondatra.DUTDevice, startSwitchover time.Time, maxSwitchoverTime time.Duration) {
	t.Helper()
	t.Logf("Wait for new active RP to boot up by polling the telemetry output.")
	for {
		var currentTime string
		t.Logf("Time elapsed %.2f seconds since switchover started.", time.Since(startSwitchover).Seconds())
		time.Sleep(30 * time.Second)
		if errMsg := testt.CaptureFatal(t, func(t testing.TB) {
			currentTime = gnmi.Get(t, dut, gnmi.OC().System().CurrentDatetime().State())
		}); errMsg != nil {
			t.Logf("Got testt.CaptureFatal errMsg: %s, keep polling ...", *errMsg)
		} else {
			t.Logf("RP switchover has completed successfully with received time: %v", currentTime)
			break
		}
		if time.Since(startSwitchover) >= maxSwitchoverTime {
			t.Fatalf("time.Since(startSwitchover): got %v, want < %v", time.Since(startSwitchover), maxSwitchoverTime)
		}
	}
	t.Logf("RP switchover time: %.2f seconds", time.Since(startSwitchover).Seconds())
}
