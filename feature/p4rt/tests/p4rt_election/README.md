# P4RT-2.1: P4RT Election

## Summary

Validate how the P4Runtime (P4RT) server elects a primary controller and handles
failover. Verify that the primary can read and write, while secondary clients
can only read. After a successful election, verify that the primary can close
its `StreamChannel` and reconnect without leaving AAA sessions or P4RT server
client entries behind.

## Testbed type

*   [`TESTBED_DUT_2LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut_2links.testbed)

### Topology

The test uses one DUT and two reserved ports. All RPCs run over the management
network. No traffic generator or data-plane cabling is required.

```text
+---------------------+                         +--------------------------+
| Ondatra test runner |   Management network    | DUT                      |
|                     |                         |                          |
| P4RT clients        |<---- StreamChannel ---->| P4Runtime server         |
|                     |                         |                          |
| gNMI client         |------ Set / Get ------->| gNMI server              |
| gNMI observer       |<----- Subscribe ------->|                          |
|                     |                         |                          |
+---------------------+                         | FAP (device ID 1)        |
                                                |   +-- port1 (port ID 10) |
                                                | port2 (reserved)         |
                                                +--------------------------+
```

The test identifies the FAP through `port1`. The IDs shown match the example
in **Canonical OC**. For Test-10 and Test-11, only one P4RT connection is open
at a time. The independent gNMI observer stays connected across both tests to
track AAA sessions and P4RT server client entries.

## Procedure

### Test environment setup

#### Setup 1 — Configure the P4RT device and port IDs

1.  Identify the integrated circuit (FAP) for `port1`. Save the original
    node and interface ID configuration and register cleanup before changing
    each leaf. Leave unrelated configuration and the P4RT daemon intact.
2.  Use `gNMI.Set` to configure the integrated circuit's `node-id` as the P4RT
    `device_id` and assign an `id` to the interface. See **Canonical OC** for
    an example using device ID `1` and port ID `10`. Wait up to `30 seconds`
    per leaf for the operational IDs to match. On cleanup, allow the same
    budget per leaf to restore its original value or absence.
3.  Run the tests on one FAP. **TODO:** Enable P4RT on a second FAP and verify
    that the same scenarios work independently on each FAP.

#### Setup 2 — Establish client roles and verify access

1.  Use an isolated device and default role. For Tests 1–7, provision a
    compatible WBB ingress ACL pipeline before testing table access. Do not
    replace a live pipeline: `VERIFY_AND_COMMIT` clears forwarding state.
    On a fresh device, the first reserved pair uses IDs `100` and `90`.
    Reserve a higher `p4rt_election_epoch` (high 64 bits) for a subsequent run
    if the server retains election history. Use disjoint ID ranges per case.
2.  Send a `MasterArbitrationUpdate` on the higher-ID stream first and await
    `OK`. Then connect the lower-ID client and require `ALREADY_EXISTS` on its
    live stream. Verify the device, default role and winning ID on each
    notification. Allow up to `10 seconds` per RPC or arbitration event.
    For each explicit disconnect in Tests 4 and 6, half-close the stream and
    require EOF with gRPC status `OK` and no `StreamError` within `5 seconds`.
    This leaves the shared transport open and does not prove resource release.
3.  For table access, check that both GDP keys (EtherType `0x6007`, priorities
    `1` and `2`) are free. Use `Write` to insert a priority-`1` trap entry as
    primary. Read `acl_wbb_ingress_table` through EOF and verify the entry and
    action. `Read` has no election ID: it checks access for the default role,
    whereas `Write` carries the individual controller's election ID.
4.  With the secondary connected, attempt a valid insert at
    priority `2` with the secondary's ID. Require `PERMISSION_DENIED`. A
    timeout, invalid request or any other error fails the check. After denial,
    read the table through EOF and fail if the priority-`2` key is present.
    Delete the fixture and any test-owned probe using an authorized writer.
    When no primary is present, verify the retained fixture is still readable
    before restoring a primary for cleanup. If an insert result is ambiguous,
    verify the key, action and test-specific metadata before deleting the
    entry. Test-8 uses pipeline RPCs instead.
5.  When both clients are present, have the primary reassert its current ID
    after the access checks. Require `OK` on the primary and `ALREADY_EXISTS`
    on the original secondary, both reporting the same winning ID. A denied
    write alone does not prove the secondary stream is still connected.

#### Setup 3 — Record the cleanup baseline (Test-10 and Test-11)

Run these two tests in sequence on the same device and default role, without
another controller competing for that role. Do not open a P4RT connection until
the observer has recorded the baseline.

1.  **Reserve election IDs.** For a device and role with no election history,
    use `1` and `2`. Otherwise, let `H` be the highest ID recorded by the
    exclusive test controller across all runs. Reserve `H + 1` and `H + 2`.
    If the history is unknown, select a fresh device and role rather than
    assuming that disconnecting resets the highest ID.
2.  **Start an independent observer.** Use `gNMI.Subscribe` to monitor the two
    inventories below. Filter by P4RT service, controller source address and
    identity to exclude the observer and unrelated clients.
3.  **Capture the baseline.** Wait for initial synchronization. Record the set
    of IDs and the count for each inventory, even if nonempty. Retain both
    snapshots through Test-11.

| Resource | Required state | Example native path (SR Linux) |
| --- | --- | --- |
| Active P4RT AAA sessions | Session ID, application (`srlinux-p4rt`), remote host and user | `/system/aaa/sessions/session` |
| Registered P4RT clients | Client ID and peer information for the P4RT server | `/system/grpc-server/p4rt-server/client` |

These are native examples, not OpenConfig paths. Confirm both OpenConfig
mappings before implementing the inventory checks. A transport connection count
alone cannot establish that either resource was released.

Allow up to `30 seconds` per telemetry watch for initial synchronization,
live entries or cleanup. This proposed budget allows for asynchronous updates.
Stop waiting once the condition holds. Fail the check if the subscription fails
or the expected state does not arrive. Missing telemetry is not an empty
inventory.

#### Setup 4 — Shared StreamChannel checks (Test-10 and Test-11)

Apply the following checks once per test with its assigned election ID:

1.  **Connect and arbitrate.** Dial a new gRPC connection owned exclusively by
    the test and retain its close handle. A new client on a shared transport
    is not a new connection. Open `/p4.v1.P4Runtime/StreamChannel` and send a
    `MasterArbitrationUpdate`. Verify that the response contains the configured
    device ID, the requested election ID and status `OK`.
2.  **Identify live resources.** While the stream is open, verify that a new
    AAA session and a new server client entry appear relative to the baseline
    from `Setup 3`. Record their IDs separately.
3.  **Half-close the stream.** Start a `5-second` timer and close only the
    request side (`END_STREAM`). Keep the connection open and read until EOF.
    Require final gRPC status `OK` and no `StreamError`. If the timer expires
    before EOF, cancel the stream and fail the check. Record elapsed time and
    terminal status. The timer bounds a stalled receive; it is not a P4Runtime
    latency guarantee.
4.  **Disconnect and verify cleanup.** Close the underlying connection even if
    the stream check failed. Keep the observer running until both ID sets and
    counts match their original baselines or the cleanup watch expires. Report
    residual AAA session IDs and client IDs separately. A clean inventory
    cannot override a failed stream check.

### Test Cases at a Glance

1.  **`P4RT-2.1.1` (Test-1) — Become primary:** Verify read/write access for
    the client with the higher election ID.
2.  **`P4RT-2.1.2` (Test-2) — Remain secondary:** Verify read-only access for
    the client with the lower election ID.
3.  **`P4RT-2.1.3` (Test-3) — Replace the primary:** Raise the secondary's
    election ID and verify that the two clients exchange roles.
4.  **`P4RT-2.1.4` (Test-4) — Replace the primary after failure:** Have the
    secondary claim the disconnected primary's election ID.
5.  **`P4RT-2.1.5` (Test-5) — No primary after disconnect:** Verify that the
    secondary remains read-only without a new arbitration request.
6.  **`P4RT-2.1.6` (Test-6) — Reconnect a primary:** Verify read/write access
    for a new primary with a higher election ID.
7.  **`P4RT-2.1.7` (Test-7) — Duplicate election ID:** Verify termination of
    the stream that attempts to reuse an active primary's election ID.
8.  **`P4RT-2.1.8` (Test-8) — Unset election ID:** Verify read-only pipeline
    access when neither client supplies an election ID.
9.  **`P4RT-2.1.9` (Test-9) — Long evolution:** Rotate the primary role across
    five clients and verify access after each handover.
10. **`P4RT-2.1.10` (Test-10) — Graceful close (SC-1):** Verify EOF, final
    status and release of both resources after successful arbitration.
11. **`P4RT-2.1.11` (Test-11) — Graceful reconnect (SC-2):** Repeat the close
    checks on a fresh connection against the original baseline.

---

### P4RT-2.1.1 - Become primary (Test-1)

1.  Connect two clients with different election IDs as described in `Setup 2`.
2.  Verify that the client with the higher election ID receives a successful
    `MasterArbitrationUpdate` response and can read and write.

### P4RT-2.1.2 - Fail to become primary (Test-2)

1.  Connect two clients with different election IDs as described in `Setup 2`.
2.  Verify that the client with the lower election ID receives a
    `MasterArbitrationUpdate` response as the secondary.
3.  Verify that the secondary can read but cannot write.

### P4RT-2.1.3 - Replace the primary (Test-3)

1.  Connect two clients as described in `Setup 2`. Verify that the client with
    the lower election ID receives an arbitration response and has read-only
    access.
2.  Send a `MasterArbitrationUpdate` from the secondary with an
    election ID higher than the current primary's ID.
3.  Verify that both clients receive the new highest `election_id`
    and that their arbitration status and access change as follows:

    | Client | New role | Arbitration status | Access |
    | --- | --- | --- | --- |
    | Former secondary | Primary | `google.rpc.OK` | Read and write |
    | Former primary | Secondary | `google.rpc.ALREADY_EXISTS` | Read only |

Also verify direct takeover by a new higher-ID client. Separately, lower the
primary's ID on its existing stream, verify `NOT_FOUND` with the former
winning ID and read-only access, then reclaim that ID for cleanup.

### P4RT-2.1.4 - Replace the primary after failure (Test-4)

1.  Connect two clients as described in `Setup 2`. Verify primary read/write
    access and close the primary's stream.
2.  Wait for the surviving secondary's `NOT_FOUND` notification with the
    former primary's ID. Only then send a `MasterArbitrationUpdate` on that
    same stream using the disconnected primary's election ID.
3.  Verify that the former secondary becomes primary and can read and write.

### P4RT-2.1.5 - Fail to become primary after primary disconnect (Test-5)

**TODO:** Verify the secondary's behavior without a new arbitration request.

1.  Connect two clients as described in `Setup 2`. Verify primary read/write
    access and close the primary's stream.
2.  Verify that the secondary receives a `MasterArbitrationUpdate` with status
    `google.rpc.NOT_FOUND` and can read but cannot write.

### P4RT-2.1.6 - Reconnect the primary (Test-6)

1.  Connect two clients as described in `Setup 2`. Verify primary read/write
    access and close the primary's stream.
2.  Keep the secondary connected. After its `NOT_FOUND` notification, connect
    a new client with a higher election ID than the former primary.
3.  Verify that the new client becomes primary and can read and write. Verify
    that the secondary receives the new winning ID and stays read-only.
4.  In a separate run, disconnect the primary, connect a lower-ID client and
    verify `NOT_FOUND` and read-only access. Close that client and reconnect
    with the former primary's ID. Verify read/write access.

### P4RT-2.1.7 - Double primary (Test-7)

1.  Connect two clients as described in `Setup 2`. Verify that the primary can
    read and write.
2.  **TODO:** Send a `MasterArbitrationUpdate` from the secondary using the
    active primary's election ID. Verify that the secondary's stream terminates
    with `google.rpc.INVALID_ARGUMENT`.
3.  Connect a new client using the active primary's election ID. Verify that
    the new client's stream terminates with `google.rpc.INVALID_ARGUMENT`.

### P4RT-2.1.8 - Unset election ID (Test-8)

1.  With no other clients active for the device, connect two clients and omit
    `election_id` from both arbitration requests. An explicit ID of `0` is a
    set election ID, not an unset one.
2.  For each client, require `NOT_FOUND` in the arbitration response and a
    successful `GetForwardingPipelineConfig`. Send a valid WBB configuration
    using `SetForwardingPipelineConfig` with action `VERIFY` and no election
    ID. Require `PERMISSION_DENIED`, not a transport or validation failure.
    `VERIFY` tests authorization without committing the pipeline.
3.  With the existing `p4rt_unsetelectionid_primary_allowed` exception, expect
    the first client to receive `OK` and pass both RPCs. The second stream
    must terminate with `INVALID_ARGUMENT`.

### P4RT-2.1.9 - Long evolution (Test-9)

**TODO:** Verify access after successive changes of primary across five clients.

Use the WBB pipeline from `Setup 2`. Reserve ten consecutive election IDs above
any previously used for this device and role. The numbers `1` through `10` in
this test denote positions in that range, not absolute election IDs.

1.  Connect five clients to the same `device_id` using positions `1` through
    `5`. Verify that the client at position `5` can read and write.
2.  In each row below, send a `MasterArbitrationUpdate` from the indicated
    client with its new ID. Verify that the new primary can read and write and
    that the former primary can read but cannot write before continuing.

    | Original position | New primary position | Former primary position |
    | --- | --- | --- |
    | `1` | `6` | `5` |
    | `2` | `7` | `6` |
    | `3` | `8` | `7` |
    | `4` | `9` | `8` |
    | `5` | `10` | `9` |

### P4RT-2.1.10 - Gracefully close a primary StreamChannel (Test-10)

**TODO (SC-1):** Verify that an elected primary can end its stream cleanly and
release both server-side resources.

1.  Complete `Setup 3` and use the first reserved election ID.
2.  Run `Setup 4` steps 1–4. Require EOF with status `OK` within `5 seconds`
    and both inventories back at baseline within `30 seconds` of disconnect.
3.  Keep the observer and original baseline for Test-11.

### P4RT-2.1.11 - Reconnect the primary on a fresh transport (Test-11)

**TODO (SC-2):** Verify cleanup after a second successful election on the same
device and role. Unlike Test-6, this test checks resource release, not table
access.

1.  After Test-10 passes, use the second, higher election ID from `Setup 3`.
2.  Repeat `Setup 4` steps 1–4 on a fresh connection. Require the same stream
    and cleanup results against the **original** baseline. Do not capture a
    new baseline after Test-10.

### Cleanup

On completion or early failure, perform cleanup in this order:

1.  **Release P4RT resources.** Delete test-owned entries before closing the
    last authorized writer. Close remaining test streams and owned connections.
    For Test-10 and Test-11, collect the cleanup results from `Setup 4` before
    stopping the observer or changing DUT configuration.
2.  **Stop telemetry.** Close the independent gNMI subscription after the last
    inventory comparison.
3.  **Restore the DUT.** Restore the original interface and integrated circuit
    configuration saved in `Setup 1`. Remove only settings added by the test.

## Canonical OC

The example below configures the P4RT node and port IDs from `Setup 1`.
Replace `ASIC0` and `Ethernet1` with the component and interface names for
`port1` on the DUT. The `uint64` node ID is encoded as a JSON string.

```json
{
  "components": {
    "component": [
      {
        "name": "ASIC0",
        "config": {
          "name": "ASIC0"
        },
        "integrated-circuit": {
          "config": {
            "node-id": "1"
          }
        }
      }
    ]
  },
  "interfaces": {
    "interface": [
      {
        "name": "Ethernet1",
        "config": {
          "name": "Ethernet1",
          "type": "iana-if-type:ethernetCsmacd",
          "id": 10
        }
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

Election cases use `p4.v1.P4Runtime.StreamChannel` for arbitration. Access
checks use `Read`, `Write`, `GetForwardingPipelineConfig` and, in Test-8,
`SetForwardingPipelineConfig`. Test-10 and Test-11 additionally require the
independent observer in `Setup 3`. Native examples are not OpenConfig paths.

```yaml
paths:
  # TODO: Verify OpenConfig state paths for P4RT AAA sessions and registered
  # P4RT clients. If new leaves are needed, link the public model proposal.
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/config/id:
  /interfaces/interface/state/id:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
  # p4runtime:
  #   p4.v1.P4Runtime.StreamChannel:
  #   p4.v1.P4Runtime.Read:
  #   p4.v1.P4Runtime.Write:
  #   p4.v1.P4Runtime.GetForwardingPipelineConfig:
  #   p4.v1.P4Runtime.SetForwardingPipelineConfig:
```

## Required DUT platform

*   A DUT that supports P4Runtime primary election and gNMI configuration of
    the integrated circuit and interface IDs on one FAP.
*   Test-10 and Test-11 also require observable P4RT AAA sessions and registered
    server clients. Both inventories must identify the test controller.
