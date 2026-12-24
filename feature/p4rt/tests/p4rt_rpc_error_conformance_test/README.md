# P4RT-1.5: P4RT StreamChannel and Read RPC Error Conformance

## Summary

This test checks that the P4Runtime (P4RT) server reports request errors
instead of completing the RPC with `OK`. It covers two server defects:

1.  **Malformed `StreamChannel` frame ends the stream with `OK`.** When the
    server receives a frame that cannot be parsed as a
    `p4.v1.StreamMessageRequest`, it must report the error, normally by ending
    the stream with an error status (the
    [gRPC status codes](https://github.com/grpc/grpc/blob/master/doc/statuscodes.md)
    use `INTERNAL` for a request that cannot be parsed). It must not treat the
    parse failure as a normal client half-close and end the stream with `OK`.
    This applies to the first frame of a stream and to any later frame,
    including after the client has become the primary controller.
2.  **`Read` with an invalid entity returns `OK` with an empty response.** The
    [P4Runtime specification](https://p4lang.github.io/p4runtime/spec/v1.3.0/P4Runtime-Spec.html)
    requires an error (`INVALID_ARGUMENT`) when the `entity` oneof of an
    `Entity` is not set. An entity that refers to an ID that is not in the
    configured P4Info is also invalid and must return an error. An empty `OK`
    response would hide a stale or mistyped ID as an empty table.

The defect is the `OK` result. Any error status from the server is accepted, so
that devices that report the error with a different valid code do not fail.
The code is logged when it differs from the preferred one. For `StreamChannel`,
a `StreamMessageResponse` with `error` set is also accepted (see **Reported
error** in Terms).

The test uses a WBB P4Info
([`feature/p4rt/data/wbb.p4info.pb.txt`](https://github.com/openconfig/featureprofiles/blob/main/feature/p4rt/data/wbb.p4info.pb.txt)),
whose only table is `acl_wbb_ingress_table` (table ID `33554691`). It does not
need an ATE or traffic.

## Testbed type

*   [`featureprofiles/topologies/dut_2links.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut_2links.testbed)

## Topology

*   1 DUT. No ATE, and no traffic is sent.
*   DUT `port1` and DUT `port2` are the DUT ports of `dut_2links.testbed`.
    They only host P4RT interface IDs. Setup Step 3 sets `config/id` and,
    only if missing, `config/name`, `config/type` and `config/enabled`. No IP
    address is configured, and link state is not checked.

## Procedure

### Test environment setup

The setup prepares one P4RT device with a known set of table entries, so that a
valid `Read` returns those entries and an invalid `Read` can be told apart from
an empty table. It does not change any existing configuration or table entry.

**DUT pre-condition:** the P4RT gRPC service is enabled and accepts
connections on the address and port that the test framework uses for P4RT.
The test does not enable it, because that is device management configuration
outside this test. If the service does not answer (Steps 1 and 3), setup fails
with "P4RT service not reachable"; this is not a result of P4RT-1.5.1 to
P4RT-1.5.7.

1.  **Check that no controller is connected.** Before any change, send a
    `Read` with `device_id = 0` and `entities = [table_entry {}]`. If it ends
    with `UNAVAILABLE` or does not answer within 30 seconds, the P4RT service
    does not answer: if an integrated circuit has a non-zero `node-id`, setup
    fails (nothing has been changed); otherwise repeat the check after Step 3,
    because some servers start only once a P4RT device is configured. Any
    other status shows that the service answers. An `UNAVAILABLE` without a
    connection-level failure is checked again with `device_id` = a non-zero
    `node-id`, if one exists, because some servers answer `UNAVAILABLE` for
    an unknown `device_id`. Then, for every integrated circuit
    that has a non-zero `/components/component/integrated-circuit/state/node-id`
    (`node-id` 0 is the unset default on some devices), open
    a `StreamChannel` stream and send `MasterArbitrationUpdate` with that
    `device_id` and `election_id = {high: 0, low: 1}`, once without a role and
    once with `role.name = "sdn_controller"` (the role of the WBB P4Info;
    `role.name` was added in P4Runtime 1.4.0, and a server that does not know
    it answers as for the probe without a role). Close each probe stream
    before the next step.
    *   Skip the test if any response has `status.code = ALREADY_EXISTS`, or if
        no response arrives within 30 seconds. A controller may be connected,
        and the test must not disturb it. A probe stream that ends with an
        error (for example, an integrated circuit without a P4RT service) is
        logged.
    *   A probe with election ID `{high: 0, low: 1}` cannot take over a
        connected controller.
2.  **Choose the election ID.** `<eid>` is `{high: 0, low: 100}`, the value
    that other featureprofiles P4RT tests use. A higher `election_id` in the
    probe response is only logged: the test never raises the election ID, so
    that it cannot lock out other controllers.
3.  **Configure P4RT IDs with gNMI.** Find the integrated circuit `<ic-port1>`
    that hosts DUT `port1` (`/interfaces/interface/state/hardware-port`, then
    `/components/component/state/parent` with
    `/components/component/state/type` = `INTEGRATED_CIRCUIT`). Skip the test,
    logging the component names, if the parent is not an integrated circuit.
    *   If `<ic-port1>` already has a non-zero `node-id`, that value is
        `<device-id>`.
        Run Step 4 (pipeline check) now, before any gNMI write, so that a DUT
        with another pipeline is skipped without any change, and do not repeat
        Step 4 after this step. If the P4RT service did not answer in Step 1,
        Step 4 runs after the reachability check below instead.
    *   Record the `/interfaces/interface/config` container of DUT `port1` and
        DUT `port2`, the `/components/component/config` container of
        `<ic-port1>`, and the values of
        `/components/component/integrated-circuit/state/node-id` and
        `/interfaces/interface/state/id`, so that Cleanup can restore and
        verify them.
    *   If `<ic-port1>` has no non-zero `node-id`, configure
        `/components/component/integrated-circuit/config/node-id` = the lowest
        unused positive value, and `/components/component/config/name` if it is
        not set. `<device-id>` is the `node-id` of `<ic-port1>`.
    *   If DUT `port1`, or DUT `port2` when it is on the same integrated
        circuit, has no non-zero `/interfaces/interface/config/id`, configure
        the lowest
        unused positive value. If that interface has no `config/type`, also
        configure `config/type` = `iana-if-type:ethernetCsmacd`, `config/name`
        if it is absent and, with the `interface_enabled` deviation,
        `config/enabled` = `true` if it is absent.
    *   Use one `gNMI.Set` with `UPDATE` on only these leaves. Wait up to 2
        minutes until the matching `state` leaves have the configured values.
    *   If the P4RT service did not answer in Step 1, repeat the check with
        `device_id = <device-id>` for up to 2 minutes. If it still does not
        answer, setup fails; Cleanup restores the gNMI configuration.
    *   The Canonical OC shows the case where none of these leaves existed and
        both ports are on `<ic-port1>`; `NPU0` stands for `<ic-port1>`.
4.  **Check the pipeline.** Send `GetForwardingPipelineConfig` for
    `<device-id>`. An empty P4Info, `FAILED_PRECONDITION` or `NOT_FOUND` means
    no pipeline is committed. A committed P4Info is accepted if it is a WBB
    P4Info: it has table `33554691` (`acl_wbb_ingress_table`) and actions
    `16777479` (`acl_wbb_ingress_copy`) and `16777480` (`acl_wbb_ingress_trap`),
    as every WBB P4Info version has. Skip the test for any other committed
    P4Info. Any other gRPC error is a setup test error.
5.  **Become the primary controller.** Open a `StreamChannel` stream (the
    **primary stream**) and send `MasterArbitrationUpdate` with
    `device_id = <device-id>` and `election_id = <eid>`.
    *   If `status.code = ALREADY_EXISTS`, a controller connected after Step 1:
        skip the test at once.
    *   Any other status than `OK` (for example `NOT_FOUND` because the server
        remembers a higher election ID): skip the test. The election ID is
        never raised.
    *   `<eid>` is used for every `Write` and `SetForwardingPipelineConfig` in
        this test.
6.  **Push the pipeline if needed.** If no pipeline is committed, send
    `SetForwardingPipelineConfig` with `action = VERIFY_AND_COMMIT` and
    `feature/p4rt/data/wbb.p4info.pb.txt`. A committed WBB P4Info is used as it
    is. Read the committed P4Info with `GetForwardingPipelineConfig`; it is the
    reference for the unknown IDs in P4RT-1.5.6 and P4RT-1.5.7.
7.  **Prepare the table entries.** Send a table read and record the returned
    entries as the **baseline entries**. The test never changes them. In this
    test, two entries are the same if they have the same match fields,
    priority and action; other fields, such as counter data, are ignored. The
    table has room for as many entries as its `size` in the committed P4Info
    minus the number of baseline entries. Within that room, install each of
    these entries that is not already present:
    *   **T1:** `is_ipv4` = `0x01`, `ttl` = `0x00` mask `0xff`.
    *   **T2:** `is_ipv6` = `0x01`, `ttl` = `0x00` mask `0xff`.

    Both use action `acl_wbb_ingress_copy` (ID `16777479`) and `priority = 1`.
    They match only packets with TTL or hop limit 0, which a router never
    receives as valid traffic, and the copy action does not stop a packet from
    being forwarded. If the device rejects both T1 and T2 and there are no
    baseline entries, install **F1** instead: `is_ipv4` = `0x01`, `ttl` =
    `0x01` mask `0xff`, action `acl_wbb_ingress_copy`, `priority = 1`. The
    **expected entries** are the baseline entries plus the entries the test
    installed. Skip the test if the expected entries are empty.
8.  **Record health data.** Record the PID of the P4RT server process: the
    `pid` key of the `/system/processes/process` entry whose
    `/system/processes/process/state/name` is the per-vendor P4RT process name
    of the featureprofiles daemon map (`/system/processes/process/state/pid`
    has the same value), and the
    `/system/processes/process[pid=<PID>]/state/start-time` of each recorded
    PID. Skip the PID check if the vendor has no entry. Log
    `/system/state/software-version`, so that a failure can be reported
    against the software release, and the offset of
    `/system/state/current-datetime` from the test host clock, so that
    start-times can be logged in host time.

### Terms

*   **Table read:** a `Read` with `entities = [table_entry {}]`, keeping only
    the returned entries whose `table_id` is `33554691`. Setup, HEALTH and
    Cleanup use only this form, because some servers do not support a `Read`
    of one specific table.
*   **Raw client:** a P4RT client on its own gRPC connection that can send a
    given byte sequence unchanged as a request message (standard
    `application/grpc+proto` framing, no compression). A send that fails inside
    the client (encoding or connection setup) is a test error. If a send
    reports that the stream has already ended, the final status is read from
    the stream and judged as a server result. P4RT-1.5.1 Step 2 shows that
    messages sent by the raw client reach the server.
*   **Malformed payloads:** no protobuf parser can accept these bytes.

    Payload | Bytes | Why it cannot be parsed
    ------- | ----- | -----------------------
    P-A | `ff ff ff ff` | Unterminated field tag. This is the payload of the original failure.
    P-B | `ff ff ff ff 0f` | Field tag with wire type 7, which does not exist.
    P-C | `0a 0a 08 e7 07` | Field 1 declares 10 bytes, but only 3 follow.

    The truncated content of P-C names `device_id` 999, so that a parser that
    wrongly accepts it cannot act on the test's device.

*   **Final status:** the status that the server sends when it ends the RPC. A
    normal end of stream means `OK`. A status created by the client (send
    error, client timeout or cancel) is never the server's final status.
*   **Error status:** any final status other than `OK`. A stream reset or
    connection close by the server also counts as an error status; a server
    crash is caught by HEALTH.
*   **Reported error** (for a malformed `StreamChannel` frame): within 10
    seconds of the send, either the stream ends with an error status, or the
    server sends a `StreamMessageResponse` with `error` set (with a
    `canonical_code` other than `0`) and keeps the stream open. In the second
    form the test keeps reading until 10 seconds after the send: if the stream
    then ends with `OK`, it is the defect (logged as "error reported, then
    OK"); if it is still open, the test cancels it. The defect is a stream
    that ends with `OK` (with or without an earlier `error`), or that neither
    ends nor reports an error within 10 seconds.
    *   **Frame parsed:** an error status is not a reported error if the
        server's reaction shows that it parsed the malformed frame, which no
        conforming parser can do: a `MasterArbitrationUpdate` for another
        `device_id` than `<device-id>` received on the stream after the send
        (an update for `<device-id>` can be a normal arbitration notification
        and is only logged) or, for P-C, a final status that only an
        arbitration for the `device_id` 999 named by its truncated content can
        produce (`NOT_FOUND`, `FAILED_PRECONDITION`, `ALREADY_EXISTS` or
        `PERMISSION_DENIED`). This is a failure.
*   **Stop rule:** as soon as the raw client sees a connection-level failure
    or `UNAVAILABLE` on any raw client stream (GOAWAY, connection reset, or a
    server crash or restart, which ends streams with `UNAVAILABLE`), the
    primary stream ends, or a new raw client connection cannot be set up, the
    test sends no more malformed payloads in the current subtest and runs
    HEALTH at once. The payload that caused it is still judged. Payloads not
    sent are reported as not run (logged). If HEALTH passes, the test
    continues with the next subtest.
*   **HEALTH:** run at the end of every subtest. It runs these checks in this
    order and passes if all of them pass:
    1.  The **current primary stream** (opened in setup Step 5, or after
        P4RT-1.5.3 in its last Step 4) has not been ended by the server, and
        every `MasterArbitrationUpdate` received on it has `status.code = OK`.
        If there is no current primary stream, this check fails.
    2.  Every recorded P4RT server process PID is still present, if PIDs were
        recorded (a DUT can run more than one process with the name; a new
        PID alone is not a failure), and its start-time is not more than 60
        seconds later than recorded (a later start-time means a restart with
        the same PID; setup reads each start-time twice, 5 seconds apart, and
        skips this check for a PID whose start-time is not stable). On a
        restart, log
        `/system/processes/process[pid=<PID>]/state/start-time` of each new
        process in DUT and host time, and the last malformed payload sent
        before it, so that a report can show which request preceded the
        restart. A gNMI read error is repeated once after 5 seconds. If the
        primary stream ended with `UNAVAILABLE` or a connection-level failure
        and no restart is seen, HEALTH reports "P4RT service reset without a
        process restart".
    3.  A table read returns `OK`, and its entries are the expected entries
        (same match fields, priority and action; other fields and order are
        ignored). A table read that ends with `UNAVAILABLE`,
        `DEADLINE_EXCEEDED` or a connection-level failure is repeated once
        after 5 seconds. With the `p4rt_explicit_table_entry_per_controller`
        deviation, if a new primary stream was opened since the last HEALTH,
        first send `INSERT` for each expected entry; `ALREADY_EXISTS` for an
        entry is accepted.
    4.  A `Write` `INSERT` of a test-installed entry (a baseline entry if none
        was installed), with only its match fields, priority and action,
        returns `ALREADY_EXISTS` for that update (a top-level `UNKNOWN` with a
        `p4.v1.Error` detail whose `canonical_code` is `6`, or a top-level
        `ALREADY_EXISTS`). `PERMISSION_DENIED` or `FAILED_PRECONDITION` means
        the test no longer owns the device; `OK` means the entry was missing.
        On a correct server this check changes no entry; if it returns `OK`,
        the entry is installed again, and Cleanup removes it if the test
        installed it.

    If HEALTH fails, the failure is reported in the subtest and handled in one
    of two ways:
    *   **Service failure:** the P4RT process PID changed or is missing, gNMI
        or P4RT does not answer, or the primary stream ended with
        `UNAVAILABLE` or a connection-level failure.
        1.  The test never sends a malformed payload again. Every
            malformed-payload subtest (P4RT-1.5.1 to P4RT-1.5.4) or P4RT-1.5.3
            payload that has not run yet is reported as a **failure** with
            "not run: a P4RT service failure was detected in P4RT-1.5.x" and
            the last malformed payload sent before it, because a P4RT server
            must keep running after a request it cannot parse. Other
            "not run" cases (time limit, stop rule, raw client not validated)
            are only logged.
        2.  The test waits up to 5 minutes for gNMI and P4RT to respond again.
            If they do not, it reports the test error "P4RT or gNMI service
            did not recover; manual recovery needed" and goes to Cleanup.
        3.  After the first service failure, if Recovery setup (at most 8
            minutes) can end before 35 minutes have passed since setup Step 1
            started, the test runs **Recovery
            setup**: become primary again with `<eid>` (as in setup Step 5,
            on a new stream for each attempt, for up to 30 seconds); if
            `GetForwardingPipelineConfig` shows that no pipeline is committed
            now, commit the WBB P4Info again (as in setup Step 6); with the
            `p4rt_explicit_table_entry_per_controller` deviation, `INSERT` the
            expected entries (`ALREADY_EXISTS` accepted); send a table read
            and take its entries, other than the test-installed entries, as
            the new baseline entries (a T1, T2 or F1 entry that was not a
            pre-test entry counts as test-installed; baseline entries that the
            service failure removed are logged, and the test does not restore
            them); install the missing test entries again (T1, T2 or F1, as in
            setup Step 7); and check that a table read returns the expected
            entries.
            If Recovery setup succeeds, the subtests that send no malformed
            payload (P4RT-1.5.5 to P4RT-1.5.7) still run, so that the `Read`
            checks are made on every DUT. Otherwise, or after a second service
            failure, the remaining subtests are not run (logged) and the test
            goes to Cleanup.
    *   **Ownership failure:** only checks 1, 3 or 4 failed for another
        reason (for example, the primary stream lost ownership). The test
        becomes primary again with `<eid>` (on a new stream for each attempt,
        for up to 30 seconds), inserts the expected entries
        (`ALREADY_EXISTS` accepted) and repeats the table read. If the
        expected entries are returned, the next subtest runs; otherwise the
        failure is handled as a service failure.
*   **Logging:** for every malformed request, log the payload, the RPC, the
    stream number, the final status code and message (or the `error` of a
    reported error), and the time until the RPC ended or reported the error;
    record the time of every malformed send. For every `Read` in P4RT-1.5.5 to
    P4RT-1.5.7, log the number of entities and each entity; an `Entity` with
    an unset `entity` oneof is shown as `Entity{} (entity oneof unset)`.
    Log the reason for every row, payload or subtest that does not run, and
    every error code that differs from the preferred one.

### P4RT-1.5.1 - Malformed payload on unary and server-streaming RPCs

**Goal:** show the reference behavior for the other RPC types, and show that the
raw client delivers payloads to the server, so that later results come from the
server.

1.  Using the raw client, send P-A as a `Read` request. Unless the
    `p4rt_capabilities_unsupported` deviation is set, also send P-A as a
    `Capabilities` request.
2.  Using the raw client, open a `StreamChannel` stream, send a valid
    `MasterArbitrationUpdate` with `device_id = <device-id>` and an election
    ID one lower than `<eid>` (as a 128-bit value) as pre-encoded bytes, wait
    up to 10 seconds for the arbitration response, then half-close the stream.
3.  Run HEALTH.

**Pass:**

*   Step 1: each RPC ends with an error status, and `Read` returns no response
    message.
*   Step 2: an arbitration response for `<device-id>` is received with a status
    other than `OK` (the client is a backup). The way the stream ends after the
    half-close is only logged.
*   HEALTH passes.

Step 2 shows that the raw client delivers valid messages. If Step 2 gets no
arbitration response, the raw client is not validated: P4RT-1.5.1 is reported
as a test error, and P4RT-1.5.2 and P4RT-1.5.4 are reported as not run.
P4RT-1.5.3 needs no separate check, because its Step 2 arbitration validates
the raw client.

### P4RT-1.5.2 - Malformed first frame on a new StreamChannel

**Goal:** reproduce the original defect with three different parse failures,
as the first frame and as a later frame on a stream that is not the primary.

1.  For each of P-A, P-B and P-C, 5 times: using the raw client, open a new
    `StreamChannel` stream, send the payload as the first and only message, and
    wait up to 10 seconds for a reported error. Do not send an arbitration or
    half-close the stream.
2.  For each of P-A, P-B and P-C, once: using the raw client, open a new
    `StreamChannel` stream and send the valid backup arbitration of P4RT-1.5.1
    Step 2. After its response arrives (status other than `OK`), send the
    payload as the second message, and wait up to 10 seconds for a reported
    error. If no arbitration response arrives within 10 seconds, report this
    payload as not run (logged).
3.  Run HEALTH.

**Pass:** every Step 1 and Step 2 stream has a reported error (not "frame
parsed"), no `MasterArbitrationUpdate` or `PacketIn` is received on a Step 1
stream, and HEALTH passes.

**Fail:**

*   A stream ends with `OK`. This is the defect: the parse failure was treated
    as a normal half-close.
*   A stream neither ends nor reports an error within 10 seconds: the server
    silently accepted the frame. Servers report a parse failure at once, well
    before any idle timeout.
*   The server's reaction shows that it parsed the frame (see **Reported
    error**).

### P4RT-1.5.3 - Malformed frame on the primary StreamChannel

**Goal:** show that a parse failure is reported on a stream that is already the
primary controller, and that the server then releases ownership.

For each of P-A, P-B and P-C:

1.  Half-close the primary stream, and cancel it if it is still open after 30
    seconds. How it ends is only logged. If the server ends it with an error
    status other than `CANCELLED`, run HEALTH check 2 at once and log the
    result, so that a restart is matched with this event.
2.  Using the raw client, open a `StreamChannel` stream and become primary with
    `<eid>`. Retry for up to 30 seconds, on a new stream for each attempt,
    because the server can take a short time to release the old primary. If no
    attempt gets `OK`, report this payload as not run (logged) and go to
    Step 4.
3.  Send the payload on this primary stream and wait up to 10 seconds as
    defined for a reported error, then cancel the stream if it is still open.
4.  With the primary client, open a new primary stream with `<eid>`, retrying
    for up to 30 seconds on a new stream for each attempt.
5.  Run HEALTH.

**Pass:** for each payload that runs, the Step 3 stream has a reported error
(not "frame parsed"), Step 4 gets `status.code = OK`, and HEALTH passes.
`PacketIn` messages on the Step 3 stream are ignored.

**Fail:** the Step 3 stream ends with `OK`, neither ends nor reports an error
within 10 seconds, or shows that the frame was parsed, or every Step 4 attempt
is rejected (the server still treats the failed stream as the primary
controller).

### P4RT-1.5.4 - Concurrent malformed StreamChannel streams

**Goal:** show that the server handles several malformed streams at the same
time while a primary controller is connected, and keeps its P4RT state when
the client connection that carried the malformed payloads closes.

1.  Using the raw client, open 5 `StreamChannel` streams at the same time and
    send P-A as the first and only message on each.
2.  Close the raw client connection, which carried every malformed payload of
    the test. Wait up to 15 seconds for the current primary stream to end (a
    wait for an event, not a fixed delay), and log the result.
3.  Run HEALTH.

**Pass:** all 5 streams have a reported error, the primary stream stays open
after Step 2, and HEALTH passes.

**Fail:** a stream ends with `OK`, or neither ends nor reports an error within
10 seconds, or HEALTH fails after Step 2 (for example, the server dropped the
primary stream or lost the pipeline when the raw client connection closed).
Closing a client connection is a normal client action, so a correct server
keeps its other connections and its P4RT state.

### P4RT-1.5.5 - Read with an unset entity oneof

**Goal:** check the specification rule that an `Entity` must have its `entity`
oneof set.

1.  Send `Read` with `device_id = <device-id>` and `entities = [Entity{}]`.
2.  Run HEALTH.

**Pass:** the `Read` ends with an error status, no entity is returned, and
HEALTH passes. A code other than `INVALID_ARGUMENT` is logged.

**Fail:** `OK`, with or without an empty response. This is the defect.

### P4RT-1.5.6 - Read with unknown entity IDs

**Goal:** check that IDs that are not in the committed P4Info are rejected.

1.  Send one `Read` for each row below that applies. Before using an ID,
    confirm that it is not in the committed P4Info; skip the row (logged) if it
    is.
    *   Rows R1-R3 run only if a `Read` of `table_entry {table_id: 33554691}`
        returns `OK`.
    *   Rows R4-R5 run only if a `Read` of `counter_entry {}` returns `OK`.
    *   Row R6 runs only if a `Read` of
        `direct_counter_entry {table_entry {table_id: 33554691}}` returns `OK`.

    Row | Entity in the `Read` | Why the ID is invalid
    --- | -------------------- | ---------------------
    R1 | `table_entry {table_id: 3735928559}` | Unknown table ID (`0xdeadbeef`)
    R2 | `table_entry {table_id: 50331647}` | Valid table prefix, not assigned
    R3 | `table_entry {table_id: 16777479}` | Action ID used as a table ID
    R4 | `counter_entry {counter_id: 3735928559}` | Unknown counter ID
    R5 | `counter_entry {counter_id: 318767103}` | Valid counter prefix, not assigned
    R6 | `direct_counter_entry {table_entry {table_id: 3735928559}}` | Unknown table ID

2.  Run HEALTH.

**Pass:** every row that runs ends with an error status and returns no entity,
and HEALTH passes. A row that does not run is logged with the reason. If no row
can run, the subtest is reported as skipped.

**Fail:** a row returns `OK`, with or without an empty response. This is the
defect.

### P4RT-1.5.7 - Read with valid and invalid entities in one request

**Goal:** check that the server validates every entity in a request, not only
the first one.

1.  Send these two `Read` requests. The valid entity is first on purpose.
    *   **M1:** `[table_entry {table_id: 33554691}, table_entry {table_id:
        3735928559}]`. Run M1 only if rows R1-R3 of P4RT-1.5.6 can run.
    *   **M2:** `[table_entry {}, Entity{}]`.
2.  Run HEALTH.

**Pass:** each request ends with an error status, any entities returned before
the error are expected entries, and HEALTH passes.

**Fail:** `OK`, even if all expected entries are returned. This is the defect.

### Cleanup

Cleanup runs at the end of the test, whether it passes or fails, and also when
the test is skipped after setup made a change. Each step runs even if an
earlier step fails. It undoes the test's changes, except the two listed below.

1.  Close the raw client streams and connection. Then, if the current primary
    stream is open, send the HEALTH check 4 ownership `INSERT` and log the
    result (`ALREADY_EXISTS` means the test still owns the device). This shows
    whether closing a separate client connection changed the primary role. If
    this step closed the raw client connection (P4RT-1.5.4 Step 2 did not),
    first wait up to 2 seconds for the primary stream to end; a primary stream
    that ends with `UNAVAILABLE` or a connection-level failure is reported as
    a DUT failure.
2.  Steps 2 and 3 run only if setup Step 5 got `status.code = OK`, so Cleanup
    never takes ownership of a DUT that the test did not own.
    *   First run HEALTH check 2 (P4RT process PIDs). If a recorded PID is
        gone, log `state/start-time` of the new process and report the DUT
        failure "the P4RT server restarted after the last HEALTH check"; it
        is handled like a HEALTH service failure below.
    *   If the current primary stream is not open, or it received a
        `MasterArbitrationUpdate` with a status other than `OK` after it became
        primary, close it and become primary again with
        `<eid>`, on a new stream for each attempt, for up to 30 seconds. With
        the `p4rt_explicit_table_entry_per_controller` deviation, if this
        opened a new primary stream, first `INSERT` the baseline entries
        (`ALREADY_EXISTS` accepted).
    *   If setup Step 7 did not record the baseline entries, skip the delete
        and the table-read check below (logged).
    *   Delete only the entries that the test installed (T1, T2 or F1). Each
        `DELETE` carries the entry as installed (match fields, priority and
        action), which every P4Runtime server accepts. A `DELETE` that
        returns `NOT_FOUND` is accepted. If a `DELETE` returns
        `PERMISSION_DENIED` or `FAILED_PRECONDITION`, become primary again as
        above and repeat the `DELETE` once. If the current primary stream
        ended with `UNAVAILABLE` or a connection-level failure while a
        `DELETE` was processed, report the DUT failure "the P4RT service
        reset while processing a DELETE Write".
    *   Verify with a table read that the entries are exactly the baseline
        entries (after a Recovery setup, the new baseline entries). After a
        Recovery setup, if the entries differ from the entries recorded in
        setup Step 7, report it as a Cleanup error: the service failure
        changed pre-test entries.
    *   If a `DELETE` or the table read returns `FAILED_PRECONDITION` and
        `GetForwardingPipelineConfig` shows that no pipeline is committed, the
        server holds no entry, so the entries are not reported as a Cleanup
        error. After a P4RT service failure this is only logged. Otherwise it
        is reported as the DUT failure "device_id has no forwarding pipeline
        although the test never removed it", because P4Runtime forwarding
        state must not be lost without a pipeline change. A WBB pipeline or
        pre-test entries that existed before the test and are gone are still
        Cleanup errors.
3.  Close the primary stream. Repeat the probe of setup Step 1 (no role), on a
    new stream each time, for up to 30 seconds until the response does not
    have `status.code = ALREADY_EXISTS` (`NOT_FOUND`, or `OK` on a server
    that does not remember election IDs, both mean there is no other primary
    controller). Close each probe stream.
4.  Restore the gNMI configuration, without deleting anything that existed
    before the test:
    *   In one `gNMI.Set`, restore every `node-id` and interface `id` leaf
        that setup Step 3 set: put back a non-zero value that it had before
        the test; a value that was absent or 0 (the unset default) is restored
        by deleting the leaf, and both absent and 0 are accepted when it is
        verified. For a port
        that setup Step 3 changed and that had no `config` container before
        the test, delete `/interfaces/interface[name=<port>]` instead, if it
        contains the test's ID: the entry did not exist before the test, so
        every leaf in it, including defaults that the device adds, was created
        by the test. If the device rejects this delete, delete single leaves
        instead. The component entry of `<ic-port1>` is never deleted as a
        whole, because its other config may have no OpenConfig mapping.
    *   Then delete each `config/type` and `config/enabled` leaf that setup
        Step 3 created, one `gNMI.Set` per leaf. A list key (`config/name`)
        is never deleted on its own. A `gNMI.Set` that returns `UNAVAILABLE`
        or does not answer is repeated for up to 5 minutes.
    *   Wait up to 2 minutes until the `node-id` and interface `id` state
        leaves have the values recorded in setup Step 3. Verify with
        `gNMI.Get` that each `node-id`, `id`, `type` and `enabled` leaf that
        setup Step 3 set has its recorded value, or is absent if it was
        absent. After a whole-entry delete only the `id` or `node-id` is
        verified, because a device may fill in default leaves.

A failed Cleanup verification is reported as a test error that starts with
`Cleanup:`, so that a DUT left in a changed state is visible. It is not a
failure of the behavior under test. Only lines that start with `Cleanup:` are
Cleanup errors; informational lines start with `Cleanup Step N:` or
`Cleanup note:`. A P4RT server restart or lost P4RT state that Cleanup finds
is reported as a DUT failure, not as a Cleanup error.

Two changes cannot be reverted through P4Runtime and are logged:

*   If no pipeline was committed before the test, the WBB P4Info stays
    committed, with no entries installed by the test.
*   The server may remember `<eid>` = `{high: 0, low: 100}` as the highest
    election ID it has accepted. Other featureprofiles P4RT tests use the same
    value.

Pre-test entries that a P4RT service failure removes are not restored by the
test; Cleanup reports them.

### Time limit

Every RPC and wait has a limit of at most 30 seconds, except
`SetForwardingPipelineConfig` and the gNMI state waits (2 minutes each) and the
HEALTH recovery wait (5 minutes). No new subtest or P4RT-1.5.3 payload starts
after 35 minutes, and Recovery setup (at most 8 minutes) starts only if it can
end before then, so the test, including Cleanup, ends within 60 minutes.
The test framework run-time limit is set to 90 minutes, so that a hard limit
can never stop the test while Cleanup is running.

## Canonical OC

```json
{
  "components": {
    "component": [
      {
        "name": "NPU0",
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
        "name": "port1",
        "config": {
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true,
          "id": 1
        }
      },
      {
        "name": "port2",
        "config": {
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true,
          "id": 2
        }
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # P4RT device ID of the integrated circuit
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  # Resolution of the integrated circuit that hosts a port
  /components/component/state/parent:
    platform_type: ["PORT"]
  /components/component/state/type:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/state/hardware-port:
  /components/component/config/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  # Interface configuration and P4RT interface IDs
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/id:
  /interfaces/interface/state/type:
  /interfaces/interface/state/enabled:
  /interfaces/interface/state/id:
  # P4RT server process health
  /system/processes/process/state/name:
  /system/processes/process/state/pid:
  /system/processes/process/state/start-time:
  /system/state/software-version:
  /system/state/current-datetime:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
  # TODO: list the P4Runtime RPCs below when the RPC coverage schema supports
  # APIs outside github.com/openconfig.
  # p4runtime:
  #   p4.v1.P4Runtime.Capabilities:
  #   p4.v1.P4Runtime.GetForwardingPipelineConfig:
  #   p4.v1.P4Runtime.Read:
  #   p4.v1.P4Runtime.SetForwardingPipelineConfig:
  #   p4.v1.P4Runtime.StreamChannel:
  #   p4.v1.P4Runtime.Write:
```

## Required DUT platform

*   FFF
