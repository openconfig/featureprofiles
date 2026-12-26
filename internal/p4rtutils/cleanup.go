// Package p4rtutils provides shared helpers for P4RT featureprofiles tests.
package p4rtutils

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cisco-open/go-p4/p4rt_client"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/gnoi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ygnmi/ygnmi"
	p4V1 "github.com/p4lang/p4runtime/go/p4/v1"
)

const nodeIDDeleteTimeout = 30 * time.Second

type resetKey struct {
	t   *testing.T
	dut string
}

var (
	resetMu             sync.Mutex
	nodeResetRegistered = make(map[resetKey]bool)
	resetExecuted       = make(map[resetKey]bool)
)

// RegisterNodeIDCleanup snapshots the existing OpenConfig integrated-circuit
// node-id for ic and registers a t.Cleanup hook to restore or delete it and
// reset P4RT runtime state (such as stale election IDs) where supported.
// Register this before configuring node-id and before registering stream/client
// cleanups so LIFO execution tears down streams first, node-id second, and
// restarts P4RT at most once per test/DUT last.
func RegisterNodeIDCleanup(t *testing.T, dut *ondatra.DUTDevice, ic string) {
	t.Helper()
	nodeIDCfgPath := gnmi.OC().Component(ic).IntegratedCircuit().NodeId().Config()
	nodeIDStatePath := gnmi.OC().Component(ic).IntegratedCircuit().NodeId().State()
	orig, hasOrig := gnmi.LookupConfig(t, dut, nodeIDCfgPath).Val()

	key := resetKey{t: t, dut: dut.Name()}
	resetMu.Lock()
	shouldRegisterReset := !nodeResetRegistered[key]
	if shouldRegisterReset {
		nodeResetRegistered[key] = true
	}
	resetMu.Unlock()

	if shouldRegisterReset {
		t.Cleanup(func() {
			ResetP4RTState(t, dut)
			resetMu.Lock()
			delete(nodeResetRegistered, key)
			delete(resetExecuted, key)
			resetMu.Unlock()
		})
	}

	t.Cleanup(func() {
		if hasOrig {
			gnmi.Replace(t, dut, nodeIDCfgPath, orig)
			if _, ok := gnmi.Await(t, dut, nodeIDStatePath, nodeIDDeleteTimeout, orig).Val(); !ok {
				t.Logf("Timed out waiting for node-id on %s to restore to %d", ic, orig)
			}
		} else {
			gnmi.Delete(t, dut, nodeIDCfgPath)
			if _, ok := gnmi.Watch(t, dut, nodeIDStatePath, nodeIDDeleteTimeout, func(v *ygnmi.Value[uint64]) bool {
				val, present := v.Val()
				return !present || val == 0
			}).Await(t); !ok {
				t.Logf("Timed out waiting for node-id on %s to clear after delete", ic)
			}
		}
	})
}

// ResetP4RTState restarts the P4RT daemon once per test/DUT on platforms with
// an independent P4RT agent (Arista) so stale highest_election_id and pipeline
// state do not persist across tests on a shared DUT. Cisco (emsd) and Nokia
// (sr_grpc_server) share the gRPC/gNMI process with P4RT, so gnoi.P4RT cannot
// be terminated cleanly there.
func ResetP4RTState(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if dut.Vendor() != ondatra.ARISTA {
		return
	}
	key := resetKey{t: t, dut: dut.Name()}
	resetMu.Lock()
	if resetExecuted[key] {
		resetMu.Unlock()
		return
	}
	resetExecuted[key] = true
	resetMu.Unlock()

	t.Cleanup(func() {
		resetMu.Lock()
		delete(resetExecuted, key)
		resetMu.Unlock()
	})

	t.Logf("Resetting P4RT daemon state on %s", dut.Name())
	gnoi.KillProcess(t, dut, gnoi.P4RT, gnoi.SigTerm, true, true)
	awaitP4RTReady(t, dut)
}

// awaitP4RTReady waits for the DUT's P4RT gRPC server to accept Capabilities
// RPCs after a daemon restart.
func awaitP4RTReady(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	if deviations.P4RTCapabilitiesUnsupported(dut) {
		return
	}
	const (
		timeout       = 2 * time.Minute
		retryInterval = 2 * time.Second
		rpcTimeout    = 10 * time.Second
	)

	client := dut.RawAPIs().P4RT(t)
	// Use context.Background() because ResetP4RTState runs inside t.Cleanup, where t.Context() is already canceled.
	waitCtx, waitCancel := context.WithTimeout(context.Background(), timeout)
	defer waitCancel()
	var lastErr error
	for {
		ctx, cancel := context.WithTimeout(waitCtx, rpcTimeout)
		_, lastErr = client.Capabilities(ctx, &p4V1.CapabilitiesRequest{})
		cancel()
		if lastErr == nil {
			return
		}
		timer := time.NewTimer(retryInterval)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			t.Fatalf("P4RT Capabilities(%q) failed after %v: got err %v, want nil", dut.Name(), timeout, lastErr)
		case <-timer.C:
		}
	}
}

// CleanupClient destroys the named P4RT streams and disconnects the client.
func CleanupClient(t testing.TB, client *p4rt_client.P4RTClient, streamNames ...string) {
	t.Helper()
	if client == nil {
		return
	}
	for _, name := range streamNames {
		s := name
		if err := client.StreamChannelDestroy(&s); err != nil {
			t.Logf("StreamChannelDestroy(%q) returned: %v", s, err)
		}
	}
	client.ServerDisconnect()
}

// RegisterClientCleanup registers a t.Cleanup hook to destroy the named P4RT
// streams and disconnect the client when the test completes.
func RegisterClientCleanup(t testing.TB, client *p4rt_client.P4RTClient, streamNames ...string) {
	t.Helper()
	t.Cleanup(func() {
		CleanupClient(t, client, streamNames...)
	})
}
