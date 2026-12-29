# P4RT-2.1: P4RT Election

## Summary

Validate how the P4Runtime (P4RT) server elects a primary controller and handles
failover. Verify that the primary can read and write, while secondary clients
can only read. Planned checks cover graceful close and reconnect, rejection of
requests before arbitration, and the ability to establish a new primary after
repeated rejected and valid connections. A successful reconnect is a
functional check, not a count of server-side resources.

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
|                     |<----- Subscribe ------->|                          |
|                     |                         |                          |
+---------------------+                         | FAP (device ID 1)        |
                                                |   +-- port1 (port ID 10) |
                                                | port2 (reserved)         |
                                                +--------------------------+
```

The test identifies the FAP through `port1`. The IDs shown match the example
in **Canonical OC**. Tests 10 and 11 use one test-owned P4RT connection at a
time. The gNMI client is independent of those connections.

Steps marked **TODO** describe planned coverage, not checks performed by the
current implementation.

## Procedure

### Test environment setup

#### Setup 1 — Configure the P4RT device and port IDs

1.  Identify the integrated circuit (FAP) for `port1`. Register node ID
    cleanup before configuring the device.
2.  Use `gNMI.Set` to configure the component name and `node-id`, and the
    interface name, type and `id`. See **Canonical OC** for an example using
    device ID `1` and port ID `10`.
3.  **TODO:** Preserve unrelated configuration. Save whether the interface
    `id` was configured and its original value before changing it. Verify
    both operational IDs after setup and restoration as described in Cleanup.
    Allow `30 seconds` per leaf for convergence.
4.  Run on one FAP. **TODO:** Verify the scenarios independently on a second
    FAP. Post-test cleanup is described under **Cleanup**.

#### Setup 2 — Establish client roles and verify access

1.  Use an isolated DUT and the default role. Table access checks require a
    compatible WBB ingress ACL pipeline. The current test can install the
    pipeline using `VERIFY_AND_COMMIT`, which clears forwarding state. Use
    only a test-owned environment where this is safe.
    **TODO:** Reserve disjoint election ID ranges above any retained highest
    ID for the device and role, and reuse a compatible installed pipeline.
2.  For a two-client election, establish the primary first (`OK`), then
    connect a secondary with a lower ID (`ALREADY_EXISTS`).
    **TODO:** Check the device, default role and highest election ID on each
    notification. Bound each RPC or event wait to `10 seconds`. For explicit
    disconnects in Tests 4 and 6, require a clean half-close and EOF with
    status `OK` within `5 seconds`. This does not prove transport cleanup.
3.  **TODO:** Check that both GDP keys (EtherType `0x6007`, priorities
    `1` and `2`) are free. Use `Write` to insert a priority-`1` trap entry as
    primary. Read `acl_wbb_ingress_table` through EOF and verify the entry and
    action. `Read` has no election ID: it checks access for the default role,
    whereas `Write` carries the individual controller's election ID.
4.  **TODO:** With the secondary connected, attempt a valid insert at
    priority `2` with the secondary's ID. Require `PERMISSION_DENIED`. A
    timeout, invalid request or any other error fails the check. After denial,
    read the table through EOF and fail if the priority-`2` key is present.
    Delete the fixture and any test-owned probe using an authorized writer.
    When no primary is present, require `Read` to complete through EOF without
    an RPC error. An empty result is valid; do not require the old primary's
    entries to persist. If an insert result is ambiguous, verify the key,
    action and test-specific metadata before deleting the entry. Test-8 uses
    pipeline RPCs instead.
5.  **TODO:** After checking access with both clients connected, have the
    secondary send another `MasterArbitrationUpdate` on its existing stream.
    Use another unused ID below the primary's (for example, `90` to `91`
    while the primary uses `100`). Require an
    `ALREADY_EXISTS` response on that stream with the primary's ID.
    Do not wait for a notification on the unchanged primary's stream.

#### Setup 3 — Isolate the StreamChannel checks (Tests 10 and 11)

**TODO:** Use an isolated test device and role without competing controllers.
Reserve increasing election IDs above the highest ID previously used for that
pair. Establish a successful primary arbitration as a control before testing
rejection paths. Verify the device and election IDs and status `OK`.

Use a fresh, independently closable gRPC connection for each case. Opening a
new stream on a cached connection is not sufficient. Keep only one connection
under test open at a time. Run Tests 10 and 11 as ordered subtests of one
parent Go test. Register device cleanup on the parent only. Close individual
streams and connections promptly; do not restore the node ID, run framework
P4RT cleanup or restart the service between the two subtests.

#### Setup 4 — Verify stream completion (Tests 10 and 11)

**TODO:** Attempt to half-close the request side (`END_STREAM`) and continue
receiving. Bound completion to `5 seconds` from the half-close attempt.
Record the response type, terminal gRPC status and elapsed time. Close the
owned transport on every exit.

*   For a valid primary, require clean EOF with final status `OK` and no
    `StreamError`.
*   For the rejection cases in Tests 10 and 11, require a prompt,
    request-specific `StreamError` with `canonical_code != OK` followed by
    stream completion, or a request-specific non-OK terminal application
    status. Accept the latter even if the server closes before `CloseSend()`
    finishes. Verify the final receive status; neither a local send error
    nor a silent `OK` proves rejection. This is a test requirement, not a
    claim that every server must emit an in-band error.
*   Fail the check if the stream stops responding, the deadline expires, the
    client cancels the RPC or the transport fails. Stop on the first failure
    and preserve the evidence.

### Test Cases at a Glance

1.  **`P4RT-2.1.1` (Test-1) — Become primary:** Verify read/write access for
    the client with the higher election ID.
2.  **`P4RT-2.1.2` (Test-2) — Remain secondary:** Verify read-only access for
    the client with the lower election ID.
3.  **`P4RT-2.1.3` (Test-3) — Replace the primary:** Raise the secondary's
    election ID and verify that the two clients exchange roles.
4.  **`P4RT-2.1.4` (Test-4) — Replace the primary after failure (TODO):**
    Have the secondary claim the disconnected primary's election ID.
5.  **`P4RT-2.1.5` (Test-5) — No primary after disconnect (TODO):** Verify
    that the secondary remains read-only without a new arbitration request.
6.  **`P4RT-2.1.6` (Test-6) — Reconnect a primary:** Verify read/write access
    for a new primary with a higher election ID.
7.  **`P4RT-2.1.7` (Test-7) — Duplicate election ID:** Verify termination of
    the stream that attempts to reuse an active primary's election ID.
8.  **`P4RT-2.1.8` (Test-8) — Unset election ID:** Verify read-only pipeline
    access when neither client supplies an election ID.
9.  **`P4RT-2.1.9` (Test-9) — Long evolution (TODO):** Rotate the primary
    role across five clients and verify access after each handover.
10. **`P4RT-2.1.10` (Test-10) — Stream completion (TODO):** Compare graceful
    closure after arbitration with four pre-arbitration rejection cases.
11. **`P4RT-2.1.11` (Test-11) — Repeated connections (TODO):** Check that a
    fresh primary can still arbitrate after repeated rejected and valid
    connections.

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

**TODO:** Implement the following same-stream promotion sequence.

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

The existing cases cover direct takeover by a new higher-ID client and a
primary lowering its own ID on its existing stream. In the latter case, verify
`NOT_FOUND` and read-only access. **TODO:** Verify the retained winning ID and
reclaim it before deleting any retained test entry.

### P4RT-2.1.4 - Replace the primary after failure (Test-4)

**TODO:** Implement takeover on the surviving secondary stream.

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

1.  **TODO:** Connect two clients as described in `Setup 2`. Verify primary
    read/write access and close the primary's stream.
2.  **TODO:** Keep the secondary connected. After its `NOT_FOUND` notification,
    connect a client with a higher election ID than the former primary.
3.  **TODO:** Verify the new primary can read and write and the secondary
    receives the new winning ID and stays read-only.
4.  In a separate run, disconnect the primary, connect a lower-ID client and
    verify `NOT_FOUND` and read-only access. Close that client and reconnect
    with the former primary's ID. Verify read/write access.

### P4RT-2.1.7 - Double primary (Test-7)

1.  Connect the primary. **TODO:** Establish a separate lower-ID secondary
    and verify primary read/write access before the duplicate-ID checks.
2.  **TODO:** Send a `MasterArbitrationUpdate` from the secondary using the
    active primary's election ID. Verify that the secondary's stream terminates
    with `google.rpc.INVALID_ARGUMENT`.
3.  Connect a new client using the active primary's election ID. Verify that
    the new client's stream terminates with `google.rpc.INVALID_ARGUMENT`.

### P4RT-2.1.8 - Unset election ID (Test-8)

1.  With no other clients active for the device, connect two clients and omit
    `election_id` from both arbitration requests. An explicit ID of `0` is a
    set election ID, not an unset one.
2.  Expect `NOT_FOUND` for each client and a successful
    `GetForwardingPipelineConfig`. Attempt `SetForwardingPipelineConfig` with
    valid WBB P4Info, `VERIFY_AND_COMMIT` and no election ID. Require rejection
    for a non-primary. **TODO:** Check specifically for `PERMISSION_DENIED`;
    a transport or validation error does not establish read-only access.
3.  On platforms where the first client with an unset ID becomes primary,
    expect `OK` and successful Get and Set calls for that client. Require the
    second stream to terminate with `INVALID_ARGUMENT`. A successful commit
    clears forwarding state, so the isolation requirement in `Setup 2` applies.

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

### P4RT-2.1.10 - Stream completion before and after arbitration (Test-10)

**TODO:** Use the successful arbitration and graceful close from Setups 3 and
4 as a control. Verify each rejection case independently on a fresh stream,
before any `MasterArbitrationUpdate`. Apply the half-close and completion
criteria in `Setup 4`, including early server termination. Only 10a leaves
the update unset. Cases 10b–10d must contain non-empty, representative data
for the selected message type, not a default or empty message.

| Case | `StreamMessageRequest.update` | Condition |
| --- | --- | --- |
| 10a | Unset | No `update` member selected |
| 10b | `packet` | `PacketOut` before arbitration |
| 10c | `digest_ack` | `DigestListAck` before arbitration |
| 10d | `other` | `google.protobuf.Any` with an unrecognized `type_url` |

Verify that a fresh, valid primary can still arbitrate with status `OK` after
these cases. A successful control cannot override a failed rejection check.

### P4RT-2.1.11 - Verify continued service after repeated connections (Test-11)

**TODO:** Run immediately after Test-10 succeeds under the same parent test.
Use sequential, independently owned connections, not concurrent sessions.
Close each connection before opening the next. Stop on the first failure. Do
not retry an unresponsive stream or reset the server.

1.  For each rejection case in Test-10 (`10a`–`10d`), use at least `150`
    fresh connections. On each, send that case's request with the same
    payload as Test-10 before any `MasterArbitrationUpdate`. Apply the
    rejection and completion criteria in `Setup 4`.
2.  Use at least `150` fresh connections for valid reconnects. On each,
    perform valid primary arbitration and graceful closure as in Setups 3
    and 4.
3.  On a separate fresh connection, require successful arbitration (`OK`)
    for the same device and role with the next reserved ID, then close
    cleanly.

Record the completed count for each case and the final result.

### Cleanup

On completion or early failure, perform cleanup in this order:

1.  **Release P4RT resources.** Delete test-owned entries with an authorized
    writer before final teardown. **TODO:** If test-owned entries still exist
    with no primary, restore a primary before deleting them. Close remaining
    streams and test-owned connections, including on early failure.
2.  **Restore configuration.** Restore a previously configured node ID to
    its saved value. If originally absent, delete the test node ID and accept
    an absent or zero operational node ID. **TODO:** For the interface,
    restore only the `id` leaf to its saved value, or delete that leaf if it
    was originally absent and accept an absent or zero operational `id`.
    Verify the original operational state. Do not delete the interface or
    replace unrelated configuration during cleanup.
3.  **Complete shared-DUT cleanup.** Allow the framework's registered P4RT
    cleanup, including a supported post-test daemon reset, only after all
    checks and configuration restoration. A reset must not mask a failed
    close or reconnect. For Tests 10 and 11, run this cleanup once when the
    parent exits, including on early failure.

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
checks use `Read` and `Write`. Both the shared access checks and Test-8 use
`GetForwardingPipelineConfig` and `SetForwardingPipelineConfig`. The planned
reconnect check uses P4Runtime arbitration rather than vendor-specific session
or client inventories.

```yaml
paths:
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
*   Tests 10 and 11 require an isolated test environment and a client that can
    independently half-close streams, receive errors and close the transport.
