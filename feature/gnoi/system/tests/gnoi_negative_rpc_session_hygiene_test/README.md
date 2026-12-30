# gNOI-5.5: gNOI Negative RPC Error-Path and Management Session Hygiene

## Summary

*   **Objective**: Validate that gNOI RPCs terminating on error paths
    (`UNIMPLEMENTED`, zero-message client half-close, out-of-order first
    message, and client cancel) return a correct and prompt gRPC status, and
    that the Device Under Test (DUT) releases every management-plane session
    and gRPC connection allocated for them.
*   **Interfaces Used**: gNOI (`system.System`, `file.File`, `os.OS`,
    `containerz.Containerz`, `diag.Diag`, `certificate.CertificateManagement`,
    `bootconfig.BootConfig`) and gNMI (`gNMI.Get` and `gNMI.Subscribe`).
*   **Expected Outcome Summary**:
    *   Every probed RPC ends within `120` seconds with a status from its
        documented accepted set. `OK` is never returned for a zero-message or
        out-of-order stream, except where an in-band error is explicitly
        allowed (`os.OS.Install`, `containerz.Containerz.Deploy`).
    *   After every probe, the DUT's authenticated management session set and
        gRPC connection set return to the pre-probe baseline within
        `<settle_timeout>` (`30` seconds at a `5`-second sample interval)
        (zero leaked entries), including after a repeated and
        concurrent burst of `142` error-path RPCs.
    *   The management plane stays usable: no RPC returns `RESOURCE_EXHAUSTED`
        or `UNAVAILABLE`, `/system/state/boot-time` and `/system/state/hostname`
        are unchanged, and positive control RPCs succeed throughout the test.

This test validates that the gRPC management server hosting gNOI on the DUT
handles gNOI RPCs that terminate on an error path correctly and releases every
management-plane resource it allocated for those RPCs.

Management-plane session resources on the DUT are finite and are shared by
gNMI, gNOI, and gNSI on the same gRPC server. A DUT that leaks one session per
error-path RPC eventually rejects all new management RPCs with
`RESOURCE_EXHAUSTED`. Every probe below is therefore followed by an explicit
check that the DUT returned to its pre-probe baseline, and the subtests share a
cumulative ledger so that leaks are also asserted across the whole test.

The test is non-disruptive: it pushes no configuration, triggers no reboot or
software activation, and leaves no files, containers, boot configuration, or
certificates changed on the DUT. Before and after the test it compares the
OpenConfig configuration subtrees that the probed services could affect,
software versions, boot configuration, container images, and management-server
continuity. It restores the boot configuration if a probe changed it. It never
pushes OpenConfig configuration, so a configuration difference is reported for
the lab operator rather than reverted.
Every wait in the test is bounded, so an unresponsive RPC can never stall the
run. On a DUT that fails the session hygiene checks, leaked sessions cannot be
released by the test; the residual state is bounded and reported as described
under `Residual state on failure`.

## Testbed type

*   [`dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)
    (`TESTBED_DUT`)

### Topology

The test uses a single standalone DUT with no ATE and no DUT data-plane ports.
The test client reaches the DUT's gRPC management server, which hosts gNMI and
gNOI, over the management transport provided by the testbed.

```mermaid
graph LR
    Client["Test Client (gNMI / gNOI)"] ===|"gRPC management transport"| DUT["DUT gRPC management server (gNMI, gNOI)"]
```

No IP addressing or data-plane traffic is used. IPv4 and IPv6 data-plane
counterparts are therefore not applicable; the management transport address
family is the one provided by the testbed.

## Procedure

### Test environment setup

#### Test parameters

| Parameter | Value |
| --- | --- |
| `<rpc_timeout>` | `120` seconds per gNOI RPC (each unary call, and each complete client-streaming or bidirectional-streaming exchange) |
| `<gnmi_timeout>` | `120` seconds per `gNMI.Get` of one `<config_subtrees>` path (snapshot and comparison), and `60` seconds for every other `gNMI.Get` |
| `<config_subtrees>` | `/system/config`, `/system/grpc-servers`, and `/system/aaa`, each read with data type `CONFIG`; a path whose read the DUT denies with `PERMISSION_DENIED` is not compared (Setup Step 1), and values of sensitive leaves are never logged (see `Sensitive leaves`) |
| `<unresponsive_limit>` | `3` gNOI RPCs or gNOI channel dials in total (not only consecutive ones, counted across every concurrent channel) that do not end within `<rpc_timeout>`; reaching it trips the circuit breaker |
| `<leak_stop_threshold>` | `16` leaked sessions or leaked connections recorded in the ledger (unattributed connections are not counted); reaching it trips the circuit breaker |
| `<probe_budget>` | The smaller of `300` x `<effective_interval>` (`25` minutes at a `5`-second interval) and, when the harness reports a test deadline, the time from Setup Step 1 to that deadline minus `<rpc_timeout>`, `<invariant_budget>`, and `<cleanup_budget>` (Setup Step 2), measured from Setup Step 1; reaching it trips the circuit breaker |
| `<invariant_budget>` | `10` minutes: total time allowed for gNOI-5.5.3 Steps 5 to 8 |
| `<cleanup_budget>` | `15` minutes: total time allowed for Cleanup |
| `<settle_timeout>` | The larger of `30` seconds and `4` x `<effective_interval>` (for the oracle, the longest oracle stream interval), per session and connection convergence check. Every oracle wait bounded by `<settle_timeout>` or `<sentinel_gap>` also allows a completion margin: half of the longest oracle stream interval (the silence that completes the last sample) plus the re-check period (a quarter of the shortest oracle stream interval) |
| `<poll_interval>` | `<settle_timeout>` / `6` (`5` seconds at a `30`-second `<settle_timeout>`) between calls of the bounded gNOI poll (see `No static waits`) |
| `<sample_interval>` | `5` seconds requested gNMI `SAMPLE` interval for convergence watches; `<effective_interval>` is the larger of this value and the interval the DUT actually streams at, measured from steady-state samples of the sentinel (Setup Step 2) |
| `<repeat_factor>` | `5` sequential passes in gNOI-5.5.3 |
| `<burst_channels>` | `4` concurrent gRPC channels in gNOI-5.5.3 |
| `<leak_budget>` | `0` leaked sessions and `0` leaked connections |
| `<max_residual>` | `82`: upper bound of sessions a defective DUT can retain when the repetition steps of gNOI-5.5.3 are suppressed; it covers the at most `82` RPCs issued before those steps (breakdown under `Residual state on failure`) |
| `<baseline_session_limit>` | `16` sessions for the test client identity at the start of the test (headroom guard) |
| `<burst_total>` | `142` error-path RPCs issued by the repetition steps of gNOI-5.5.3 |
| `<sentinel_gap>` | `3` x `<effective_interval>` (`15` seconds when the DUT honours the requested `5`-second interval): longest allowed gap between sentinel samples; for an oracle stream, `3` x that stream's interval |
| `<staging_tolerance>` | `10` megabytes (the unit of `/system/mount-points/mount-point/state/available`): largest allowed decrease of free space on the OS staging mount point |
| `<scratch_dir>` | The first of `harddisk:`, `harddisk:/`, `/misc/disk1`, `/tmp`, `/var/tmp`, and `/mnt/flash` (the gNOI-5.4 candidate order) to which `<probe_file>` can be written with `file.File.Put`, in which `file.File.Stat` then lists it, and from which it can be removed with `file.File.Remove` (Setup Step 6) |
| `<probe_file>` | `<scratch_dir>/gnoi_conformance_scratch_probe.txt` with contents `"scratch-probe"` |
| `<bert_op_id>` | `"gnoi-conformance-nonexistent-bert-op"` |
| `<nonexistent_file>` | `<scratch_dir>/gnoi_conformance_nonexistent_file.txt` |
| `<cancel_file>` | `<scratch_dir>/gnoi_conformance_cancel_after_open.txt` |
| File absence rule | A file in `<scratch_dir>` is absent when `file.File.Stat` on `<scratch_dir>` returns `OK` and does not list it. The status and message that `file.File.Stat` returns for the missing file itself are not used, because `gnoi/file/file.proto` only requires an error and DUTs report it with different status codes |
| `<nonexistent_version>` | `"0.0.0-gnoi-conformance-nonexistent"` |
| `<undefined_method>` | `/gnoi.system.System/GnoiConformanceUndefinedMethod`: a method that no gNOI service defines (U9) |
| `<ping_destination>` | `192.0.2.1` (RFC 5737 documentation address) |
| `<ping_count>` | `60` echo requests, `1` second apart: keeps the gNOI visibility stream of gNOI-5.5.1 Step 1 open; the client cancels it once the check is done |
| Sensitive leaves | Leaves of `<config_subtrees>` whose name contains `password`, `secret`, or `key` (for example `secret-key` or `password`). They are compared like every other leaf, but their values are logged as `<redacted>`. A JSON value that cannot be unpacked into leaves is compared by its SHA-256 digest and never logged in clear |

When `<scratch_dir>` ends with `":"` or `"/"` (for example `"harddisk:"` or
`"harddisk:/"`), file paths are formed as `<scratch_dir><filename>` with no
extra `/`; otherwise `<scratch_dir>` and `<filename>` are joined with a single
`/`.

#### Execution rules

*   **RPC deadline**: every gNOI RPC is bounded by `<rpc_timeout>`. A DUT that
    does not end the RPC within this deadline fails that probe. A client-side
    `DEADLINE_EXCEEDED` is never accepted as a valid result, and the session
    and connection checks for that probe still run.
*   **Continue after a failure or no response**: a probe that fails or does
    not end within `<rpc_timeout>` is recorded in the ledger as failed, its
    channel is closed, the oracle is applied, and the test continues with the
    next probe. A probe failure never stops the subtest on its own, and no
    probe is ever retried. The only repeated RPC in the test is the bounded
    gNOI poll described under `No static waits`.
*   **Circuit breaker**: the test stops sending probes when any of these
    occurs: `<unresponsive_limit>` gNOI RPCs or channel dials in total have
    not ended within
    `<rpc_timeout>`; a liveness signal fails (a positive control
    `system.System.Time` does not return `OK`, the sentinel subscription is
    interrupted, or the oracle subscription ends or delivers no sample for
    `3` x that stream's interval, so that a leak verdict cannot be given); the ledger reaches `<leak_stop_threshold>`
    leaked entries; or `<probe_budget>` has elapsed. It records the reason
    (`circuit breaker tripped`, `leak stop threshold reached`, or
    `probe budget exhausted`), skips every remaining probe step, and proceeds
    directly to gNOI-5.5.3 Steps 5 to 8 and then Cleanup. The leak stop
    bounds the sessions a defective DUT keeps after the test, and the probe
    budget guarantees that Steps 5 to 8 and Cleanup finish before the harness
    timeout.
*   **Early stop**: whenever this README says the test stops (an
    authorization denial, `oracle invalid`, the headroom guard, or the circuit
    breaker), the remaining probe steps are skipped, but gNOI-5.5.3 Steps 5 to
    8 (when their baselines were recorded) and Cleanup always run, so the DUT
    state is still verified and the boot configuration is still restored.
*   **Dedicated channel per probe**: each probe opens a new gRPC channel to the
    DUT's gNOI service and closes it when the probe completes, so the session
    and connection created by the probe can be attributed to it. The only
    exception is the gNOI-5.5.3 concurrent burst, which runs `8` probes in
    order on each of its `4` channels and applies the oracle to the burst as
    a whole.
*   **Stream handling**: for streaming probes, the test sends exactly the
    messages listed for the probe, half-closes its request stream
    (`END_STREAM`), and then reads until the DUT ends the RPC. The install
    lock release check and N3 read the DUT's first answer before closing, as
    their steps describe. Except in the explicit client-cancel probes, the
    test never cancels an RPC before the DUT returns a final status, because a
    client-initiated cancel exercises a different server teardown path.
*   **Authorization denials are setup failures**: a `PERMISSION_DENIED` or
    `UNAUTHENTICATED` result from any probe means the test client is not
    authorized for that service. The test stops with a setup failure; such a
    result is never counted as a valid rejection. The only exception is U9
    (gNOI-5.5.1 Step 3), where `PERMISSION_DENIED` from a default-deny
    authorization policy is a valid rejection of an undefined method.
*   **gNMI deadline**: every `gNMI.Get` is bounded by `<gnmi_timeout>`. A
    configuration subtree read can be large and slow on some platforms, so it
    has a longer deadline than other reads; exceeding the deadline fails the
    step rather than being retried.
*   **Sample interval honoured by the DUT**: some platforms enforce a minimum
    `SAMPLE` interval larger than `<sample_interval>` and stream at that
    minimum instead. Every interval-based limit in this test (the sentinel gap,
    `<settle_timeout>`, the presence rule, and the second-snapshot spacing of
    the leaked session rule) therefore uses
    `<effective_interval>`, never the requested value, so a slower streaming
    cadence is not mistaken for a management server restart. Each oracle
    stream has its own interval, because an oracle stream can sample more
    slowly than the sentinel (for example, a native-schema session stream):
    Setup Step 4 measures it from that stream's warm-up samples (never less
    than `<effective_interval>`), and every per-stream limit (the half
    interval that separates its samples, the presence rule, and its stall
    gap) uses that stream's own interval, so that a slower stream or a
    warm-up spike on one stream never affects another stream. The oracle-wide
    waits (`<settle_timeout>` of its convergence checks and the
    second-snapshot spacing) use the longest oracle stream interval.
*   **No static waits**: all convergence checks on gNMI state are
    `gNMI.Subscribe` watches with a predicate and an explicit timeout. A
    convergence check that only a gNOI RPC can answer (the `<cancel_file>`
    removal check of N2) uses a bounded poll instead: the RPC is issued every
    `<poll_interval>` until `<cancel_file>` is absent under the file absence
    rule or `<settle_timeout>` expires, which is at most `7` calls. No static
    sleep or fixed wait is used anywhere else in the test.
*   **Expected runtime**: on a DUT that passes, at an `<effective_interval>`
    of `5` seconds, Setup takes about `1` minute, gNOI-5.5.1 about `2`
    minutes, gNOI-5.5.2 about `3` minutes, gNOI-5.5.3 about `3` minutes, and
    Cleanup less than `1` minute: about `10` minutes in total. Most of this
    time is spent in the per-probe convergence watches, so the runtime grows
    roughly in proportion to `<effective_interval>`. The worst case on any DUT
    is bounded: probing stops at `<probe_budget>`, one in-flight RPC can add
    `<rpc_timeout>`, gNOI-5.5.3 Steps 5 to 8 are bounded by
    `<invariant_budget>`, and Cleanup by `<cleanup_budget>` (`52` minutes in
    total at a `5`-second interval). Setup Step 2 caps `<probe_budget>` so
    that this worst case fits in the test deadline, so Cleanup can always
    complete. The test harness timeout must be at least `60` minutes.

#### Session and connection oracle

The same oracle is used after every probe.

*   **State reader**: all state reads use a single long-lived gNMI client that
    is created before any baseline is recorded and is never re-dialed during
    the test. Every oracle snapshot is a sample of the oracle subscription:
    one long-lived `gNMI.Subscribe` `STREAM` subscription in `SAMPLE` mode at
    `<sample_interval>` per schema origin (the connection list uses the
    OpenConfig origin; the session set uses the origin named by the
    deviation below), each carrying its origin once in the request prefix.
    The OpenConfig subscription also samples `/system/state/current-datetime`
    as a heartbeat, so that it keeps streaming when the connection list is
    empty; a subscription that ends, or that stays silent for longer than
    `<sentinel_gap>` (`3` x that stream's interval) after delivering data,
    invalidates the oracle. Liveness counts any notification, while the list
    samples (connection or session entries) and the heartbeat samples of a
    stream are tracked separately, so that a heartbeat that the DUT samples
    out of phase with the list never merges into, or closes, a list sample.
    The
    oracle subscription is opened on that client at the start of Setup Step 4,
    before the baseline is recorded, and kept open until gNOI-5.5.3 Step 8, so
    its own sessions and connections are part of the baseline and are never
    counted as leaked. The
    oracle never opens a new subscription per probe. When the DUT does not
    accept the connection list path and no session source is available, no
    oracle subscription is opened and every connection and session check is
    reported as not run (never as passed); the subtests are then reported as
    skipped, not passed (see their `Skipped` criteria).
*   **Connection set**: the entries under
    `/system/grpc-servers/grpc-server/connections/connection` for the selected
    gNOI `grpc-server`, keyed by `state/address` and `state/port`. When
    connection attribution is available (Setup Step 4), only entries whose
    `state/address` equals `<client_address>` are considered, so connections
    opened by other management clients of the DUT are never counted. A
    **leaked connection** is any considered entry that was **not** present in
    the pre-probe snapshot and is present in `2` consecutive snapshots taken
    at least `<effective_interval>` apart after `<settle_timeout>`. When
    connection attribution is unavailable, such an entry is recorded and
    logged as an `unattributed connection` instead of a leaked connection and
    does not fail the test, because another management client behind the same
    address (for example, a shared proxy) could have opened it; the session
    set remains the primary oracle. The test
    learns `<client_address>` from the DUT instead of assuming its own local
    address, because the DUT may see a proxy or translated address.
    Convergence is detected with
    `gNMI.Subscribe` in `SAMPLE` mode at `<sample_interval>` (not `ON_CHANGE`,
    because removal of a list entry is not streamed reliably in `ON_CHANGE`
    mode on every platform). The connection checks run only when Setup Step 4
    observes the test's own connection in this list; support is detected from
    the DUT itself, so no deviation is needed. Before the oracle subscription
    opens, a one-off `gNMI.Get` of this list for `<gnoi_server>` confirms
    that the DUT accepts the path; a rejected path is left out of the
    subscription, so that it never causes the session set to be rejected, and
    is treated as a list that is not populated. When the list is not
    populated, the test logs `connection-table check NOT RUN: list not
    populated` and still runs every other validation.
*   **Session set**: the active authenticated management sessions reported by the session
    source (see below) whose username equals the test client identity. The
    test client identity is learned in Setup Step 4 as the username of the
    oracle subscription's own new session. Because other management clients
    can open sessions in the same window, when more than `1` username
    results the test opens a short-lived marker `gNMI.Subscribe` channel and
    keeps only the candidate usernames that also open a new session while
    the marker is open (repeated at most twice); the marker channel is
    closed before the baseline is recorded. If no single username results,
    the test logs `client identity unavailable` and every new session counts. This
    is the primary oracle of the test: when a DUT leaks the authenticated
    session of an RPC, the gRPC connection is usually still closed together
    with the channel, so the connection set alone cannot detect the leak.
    OpenConfig does not currently model this session table (see the TODO in
    `OpenConfig Path and RPC Coverage`). The session set is therefore read
    from the native-schema gNMI path named by the deviation
    `grpc_aaa_session_state_native_path` (the origin and path of a list that
    reports a session ID and a username, in a leaf named `username`,
    `user-name`, or `user`, for each active session), sampled by
    the same long-lived oracle subscription as the connection set. When the
    deviation is empty (the default), no session source is available: the
    test logs `session-table check NOT RUN: no session source`, reports every
    session check as not run (never as passed), and still runs every other
    validation. Because the session set is the primary oracle, gNOI-5.5.1,
    gNOI-5.5.2, and gNOI-5.5.3 are then reported as skipped rather than
    passed when nothing fails, even when the connection checks ran. The
    deviation is left empty only on a platform that cannot
    expose its authenticated session state through any gNMI path, and must be
    set on every platform that can.
*   **Leaked session rule**: a session counts as leaked only if its ID (a) is
    absent from the pre-probe snapshot, (b) is present in `2` consecutive
    snapshots taken at least `<effective_interval>` apart after
    `<settle_timeout>`, and (c) belongs to the test client identity. Sessions
    created by unary `gNMI.Get` reads (for example the configuration
    snapshots) last only for the read and are excluded by condition (b).
    Session IDs are compared as sets, never
    as counts or maximum values, because IDs may wrap.
*   **Presence rule**: an entry is present in a snapshot until the oracle
    stream that carries it has delivered a list sample that started at least
    `1.5` x that stream's interval after the entry was last seen or, on the
    OpenConfig stream (whose connection list is not streamed while it is
    empty), a heartbeat sample that started at least `3` x its interval after
    it. Absence is therefore always decided from a fresh sample on that
    stream; a stalled stream never makes an entry look released, because a
    gap longer than `<sentinel_gap>` invalidates the oracle instead (see
    `State reader`). A probe counts as converged only once every oracle
    stream has delivered a sample at least its own interval after the
    probe's last channel closed, and the second snapshot of condition (b)
    holds only entries seen in a sample received after the first snapshot.
    If no such sample arrives within `<sentinel_gap>` plus `1.5` x the
    longest oracle stream interval (for the heartbeat rule below) and the
    completion margin (see `<settle_timeout>`), no leak verdict is given and
    the oracle is treated as stalled. Here a sample is one complete `SAMPLE` cycle of
    one kind of data on a stream (its list entries, or its heartbeat): a DUT
    may split one cycle into several notifications, so notifications of the
    same kind that arrive less than half of that stream's interval apart,
    and less than half an interval after the sample's first notification,
    belong to the same sample. A sample is complete once no notification of
    its kind has arrived for half of that stream's interval, or the next
    sample has started. On the OpenConfig stream, a heartbeat sample that
    started at least `1.5` x its interval after a given time also counts as
    a sample of that stream after that time, so that an empty connection list
    or a list that the DUT samples out of phase with the heartbeat never
    stalls convergence. A notification without updates is ignored. A partly
    received sample therefore never decides convergence, absence, or the
    second snapshot.
*   **Ledger**: the test keeps a cumulative ledger of every probe, including
    the gNOI RPCs issued during setup, its result, and any leaked connection
    or session ID. Each subtest appends to the ledger, and gNOI-5.5.3 asserts
    the cumulative totals. Every leaked session ID is logged so that a lab
    operator can recover the DUT.
*   **Management server continuity (sentinel)**: a dedicated long-lived
    `gNMI.Subscribe` `STREAM` subscription on `/system/state/current-datetime`
    (`SAMPLE` mode, `<sample_interval>`) is opened in Setup Step 2 and kept
    open until gNOI-5.5.3 Step 5. A restart of the DUT's gRPC management
    server would both disrupt other clients and silently release leaked
    sessions, which would hide a leak. The sentinel therefore must receive
    samples continuously, with no stream error, end of stream, or reconnect,
    and with no gap longer than `<sentinel_gap>`.
*   **AAA admission counters (optional)**: on platforms that populate
    `/system/grpc-servers/grpc-server/authz-policy-counters/rpcs/rpc/state/access-accepts`
    for `<gnoi_server>`, the counter for each gNOI RPC name the test called increases
    between the end of Setup Step 7 and the end of gNOI-5.5.2 by at least the
    number of calls the test made to that RPC in that interval. A larger
    increase is expected, because other management clients can call the same
    RPC. This confirms that the probes reached authenticated admission on the
    DUT rather than being rejected earlier. The check is informational: a
    smaller increase is logged as `admission counter below expected`, a
    decrease is logged as a counter reset, and neither fails the test.
    Platforms that do not populate these counters skip this check.

#### Setup execution steps

The setup records every baseline through gNMI before the first gNOI RPC that
the ledger covers (Step 5) is sent, so that sessions opened by setup RPCs are
also covered by the oracle. The only earlier gNOI RPCs are the positive
`gnoi.system.System.Time` calls of Steps 3 and 4, which are part of the
baseline.

*   **Step 1 - Record DUT baseline via `gNMI.Get`**:
    *   Read `/system/state/hostname`, `/system/state/boot-time`, and
        `/system/state/current-datetime`, and store them for the final
        invariant check.
    *   Take a `gNMI.Get` snapshot (data type `CONFIG`, OpenConfig origin in
        the request prefix; `JSON_IETF` and `JSON` values are unpacked into
        leaves) of each path in
        `<config_subtrees>`, each bounded by `<gnmi_timeout>`, and store them
        as `<config_snapshot>`. A subtree for which the DUT returns
        `NOT_FOUND` is recorded as empty, and an empty `<config_snapshot>` is
        logged. A subtree for which the DUT returns `PERMISSION_DENIED` (for
        example, when an authorization policy blocks `/system/aaa`) is
        recorded as not readable and logged as `configuration comparison NOT
        RUN`; it is left out of the comparisons in gNOI-5.5.3 Step 5 and
        Cleanup, which never fail because of it, and gNOI-5.5.3 is then
        reported as skipped rather than passed.
*   **Step 2 - Start the management server sentinel**:
    *   Open the sentinel subscription described in the oracle above on a
        dedicated channel and wait, bounded by `<rpc_timeout>`, for `3`
        steady-state samples: samples received after the `sync_response`
        (when the DUT sends no `sync_response`, the samples after the first
        one). Set `<effective_interval>` to the larger of the `2` gaps
        between them (never less than `<sample_interval>`), so that the
        initial sample and startup jitter do not inflate it. Gaps before
        those steady-state samples are not counted against
        `<sentinel_gap>`. When the DUT
        sends no `sync_response`, the test waits the full `<rpc_timeout>`
        before it uses the samples after the first one.
    *   **Runtime guard**: when the harness reports a test deadline, cap
        `<probe_budget>` so that `<probe_budget>`, `<rpc_timeout>`,
        `<invariant_budget>`, and `<cleanup_budget>`, counted from Step 1,
        fit before the deadline, and log the capped value. If the deadline
        leaves no time to probe (the capped `<probe_budget>` has already
        elapsed), the test stops with the setup failure `insufficient test
        timeout` before any gNOI RPC is sent. A `SAMPLE` interval longer
        than `<sample_interval>` therefore shortens probing instead of
        aborting the test: once `<probe_budget>` is reached, the remaining
        probes are skipped (see `Circuit breaker`) and the affected subtests
        are reported as skipped, not passed.
*   **Step 3 - Discover the gRPC server instance hosting gNOI via `gNMI.Get`**:
    *   Read `/system/grpc-servers/grpc-server/state/name`,
        `/system/grpc-servers/grpc-server/state/services`,
        `/system/grpc-servers/grpc-server/state/enable`, and
        `/system/grpc-servers/grpc-server/state/port`.
    *   Select the `grpc-server` whose `state/port` equals the gNOI port used
        by the testbed binding. If no instance or more than `1` instance
        matches, select among the candidates (all instances when none
        matched) the instance whose `state/services` contains `GNMI`;
        OpenConfig has no gNOI service identity, and gNOI is served by the
        gRPC server that hosts gNMI. This filter is skipped when it would
        leave no candidate (for example, when no candidate reports
        `state/services`). If more than `1` instance still matches, select the
        instance whose
        `/system/grpc-servers/grpc-server/state/counters/connection-accepts`
        increases (watched with `gNMI.Subscribe` in `SAMPLE` mode at
        `<sample_interval>`, bounded by `<settle_timeout>`), or whose
        `/system/grpc-servers/grpc-server/connections/connection` list holds
        more entries than before (read once after that watch), while the test
        holds a newly opened gNOI channel that has
        completed `gnoi.system.System.Time`. If this does not select exactly
        `1` instance, repeat the observation once with another new channel
        and select the instance common to both observations (or the instance
        selected by the second observation when the first selected none).
        Each channel is closed before Step 4.
    *   **Validation**: exactly `1` instance is selected and its
        `state/enable` is `true`; otherwise the test stops with a setup
        failure. This instance name is referred to as `<gnoi_server>`.
*   **Step 4 - Learn the client address, record the session and connection
    baseline, initialize the ledger, and apply the headroom guard**:
    *   Open the oracle subscription described under `State reader` and wait
        for its first sample (a `sync_response` also counts) and then until
        every oracle stream has started `3` samples (heartbeat samples on the
        OpenConfig stream, session samples on the native-schema stream),
        bounded by the larger of `<settle_timeout>` and `<rpc_timeout>`, so
        that a slowly sampling stream is not cut off. The gap between the
        last `2` of them is that stream's interval (never less than
        `<effective_interval>`; see `Sample interval honoured by the DUT`);
        gaps during this warm-up are not counted as an oracle stall. If a
        stream ends, or any stream has not started `3` samples within that
        bound (including a stream that delivers no data), the test stops with
        a setup failure. All
        connection and session sets below are taken
        from its samples. A one-off `gNMI.Get` of the session table taken
        just before the subscription opens identifies the subscription's own
        new session; its username is the test client identity (see
        `Session set`).
    *   **Client address**: record the connection set for `<gnoi_server>`,
        open a new gNOI channel, complete `gnoi.system.System.Time`, and
        record the connection set again while the channel is still open. When
        every new entry has the same `state/address`, that address is
        `<client_address>`, the address at which the DUT sees the test client.
        If the new entries have different addresses, repeat this observation
        once with another new channel; then
        `<client_address>` is the address common to the new entries of both
        observations. Close each channel before continuing. If no new entry
        appears, the connection list is not populated and the connection
        checks are not run (see the oracle above). If new entries appear but
        no single address results, connection attribution is unavailable: the
        test logs `connection attribution unavailable`, considers every entry
        of the connection set, and records new entries as unattributed
        connections (see the oracle above).
    *   Record the connection set for `<gnoi_server>` and the session set for
        the test client identity, as defined in the oracle above, before any
        further gNOI RPC is sent and once every oracle stream has delivered a
        sample at least `2.5` x its own interval after the observation
        channels of Steps 3 and 4 closed (bounded by `<settle_timeout>` plus
        `1.5` x the longest oracle stream interval and the completion
        margin), so that their entries are not part of the baseline.
    *   Initialize the ledger with zero probes and zero leaked entries.
    *   **Headroom guard** (only when the session set is available):
        OpenConfig does not model a gRPC session limit, so the test bounds its
        starting point instead. If the baseline session set for the test
        client identity holds more than `<baseline_session_limit>` sessions,
        the test fails with the reason `baseline session count above limit`
        (possibly residual sessions from an earlier failing run), logs the
        baseline session IDs, and sends no probe. A DUT that already
        holds many sessions is therefore never driven further toward lockout,
        and sessions left by an earlier failing run are reported rather than
        hidden by a skipped test. When the test client identity is unavailable,
        every session in the baseline counts toward this limit.
*   **Step 5 - Confirm gNOI reachability and authorization for
    `system.System`**:
    *   Invoke `gnoi.system.System.Time` with `TimeRequest{}`.
    *   **Validation**: the RPC returns `OK` with a non-zero `time` (nanoseconds
        since the Unix epoch).
*   **Step 6 - Discover `<scratch_dir>` and clean up stale test files**:
    *   For each candidate `harddisk:`, `harddisk:/`, `/misc/disk1`, `/tmp`,
        `/var/tmp`, and `/mnt/flash` in that order (as in gNOI-5.4), write `<probe_file>` with `file.File.Put`
        (open with `permissions: 644`, contents, and its SHA-256 `hash`
        message); if it returns `OK`, invoke `file.File.Stat` on the
        candidate, then remove `<probe_file>` with `file.File.Remove`.
        Select the first candidate for which all three succeed and
        `file.File.Stat` lists `<probe_file>`, which shows that the file
        absence rule can be trusted there. Some
        platforms accept `file.File.Stat` on a directory that they reject as
        a `file.File.Put` destination, and N2 writes into `<scratch_dir>`. If
        no candidate qualifies, the test stops with a setup failure. An
        authorization denial, `UNAVAILABLE`, `RESOURCE_EXHAUSTED`, or no end
        within `<rpc_timeout>` on any candidate also stops the test with a
        setup failure (see `Authorization denials are setup failures`),
        because it shows a server or session failure rather than an unusable
        directory.
    *   Invoke `file.File.Remove` on `<cancel_file>`, ignoring its status (a
        status other than `OK` or `NOT_FOUND` is logged), and verify with the
        file absence rule that `<cancel_file>` is absent.
        This removes any file left by an earlier interrupted run, so that the
        later cancel check cannot fail because of a stale file.
*   **Step 7 - Per-service authorization precondition and non-mutation
    snapshots**:
    *   Invoke one read-only RPC per probed service and record the result:

        | Service | Precondition RPC | Recorded for non-mutation checks |
        | --- | --- | --- |
        | `file.File` | `Stat{path: <scratch_dir>}` | Set of entries in `<scratch_dir>` whose name begins with `gnoi_conformance_` (recorded only when the RPC returns `OK`; otherwise the checks against it are reported as not run) |
        | `os.OS` | `Verify{}` | `VerifyResponse.version` as `<running_version>`, and `VerifyResponse.verify_standby` (when present) as `<standby_snapshot>` |
        | `containerz.Containerz` | `ListImage{}` and `ListContainer{all: true}` | Set of image name and tag pairs, and set of container instance names and states (each recorded only when the RPC returns `OK`) |
        | `bootconfig.BootConfig` | `GetBootConfig{}` | `GetBootConfigResponse.boot_config` message as `<bootconfig_snapshot>` (recorded only when the RPC returns `OK`) |
        | `certificate.CertificateManagement` | `GetCertificates{}` | Set of certificate IDs (recorded only when the RPC returns `OK`) |
        | `diag.Diag` | `GetBERTResult{bert_operation_id: <bert_op_id>}` | Not recorded |

    *   **Optional staging space snapshot**: record
        `/system/mount-points/mount-point/state/available` for every mount
        point as `<mount_snapshot>`. On platforms that report mount-point state
        only through a functional translator, the deviation
        `system_mount_point_state_ft` names it. When the read fails or no
        mount point reports the leaf, the reason is logged, no
        `<mount_snapshot>` is recorded, and the staging space checks are not
        run.
    *   **Validation**: every precondition RPC returns a status other than
        `PERMISSION_DENIED`, `UNAUTHENTICATED`, `UNAVAILABLE`, and
        `RESOURCE_EXHAUSTED`, and ends within `<rpc_timeout>`; otherwise the
        test stops with a setup failure. Any other status, including
        `UNIMPLEMENTED`, is acceptable here, except for `os.OS.Verify`, which
        must return `OK` with a non-empty `version`, because P3, N1b, the
        install lock release check, and gNOI-5.5.3 Step 7 compare against
        `<running_version>`; otherwise the test stops with a setup failure.
        This guarantees that every later
        negative result comes from the gNOI service itself rather than from
        authorization performed before a session is created.
*   **Step 8 - Apply the oracle to the setup RPCs**:
    *   Apply the oracle to all gNOI RPCs issued in Steps 5 to 7 against the
        baseline from Step 4 and append the results to the ledger. Setup RPCs
        that leak are reported like any other probe. The
        `gnoi.system.System.Time` calls in Steps 3 and 4 are positive RPCs
        issued before the baseline exists and are therefore not part of the
        ledger.

### gNOI-5.5.1 - Positive Controls and Unary Error-Path Session Hygiene

This subtest first proves that the oracle works, using successful RPCs that must
release their sessions, and then verifies that unary gNOI RPCs in optional or
legacy services end with a well-defined status and release the session and
connection allocated for each call, even when the service or method is not
implemented. Every request is read-only or has no effect (the gNOI
visibility check of Step 1 only sends ICMP echo requests to
`<ping_destination>` and cancels them): no BERT can start
without ports, and certificate queries do not change state.

*   **Step 1 - Oracle visibility check** (skipped only when no session source
    is available, see `Session set`):
    *   Open a new gRPC channel and start a `gNMI.Subscribe` `STREAM`
        subscription on `/system/state/current-datetime` at a
        `<sample_interval>` sample interval.
    *   **Validation**: within `<settle_timeout>` of opening the channel
        (this includes the dial and the first subscription response), the
        session set contains at least `1` new session for the test client
        identity.
    *   Cancel the subscription and close the channel.
    *   **Validation**: within `<settle_timeout>`, that session is no longer
        present. An entry counts as present until a sample of its oracle
        stream received at least `1.5` x that stream's interval after the
        entry was last seen no longer contains it (see `Presence rule`), and
        only a sample received after the channel closed counts, so the test
        waits up to that much longer (plus the completion margin, see
        `<settle_timeout>`). If the oracle subscription
        stops or stalls during either wait, the step fails.
    *   **gNOI visibility**: on a new gNOI channel, start
        `system.System.Ping` with `PingRequest{destination:
        <ping_destination>, count: <ping_count>, interval: 1 s}`, so that a
        gNOI stream stays open.
    *   **Validation**: within `<settle_timeout>` of opening the gNOI channel,
        the session set contains at least `1` new session for the test client
        identity. This proves that
        gNOI sessions are recorded under the learned identity, so a gNOI
        session leak cannot be filtered out.
    *   Cancel the stream from the client and close the channel.
    *   **Validation**: that session is no longer present, with the same
        wait and oracle rules as above.
    *   If `system.System.Ping` ends before a session is observed (for
        example with `UNIMPLEMENTED`), the gNOI visibility check is reported
        as not run (never as passed) and the test continues; an authorization
        denial stops the test as a setup failure, and `UNAVAILABLE`,
        `RESOURCE_EXHAUSTED`, `DEADLINE_EXCEEDED`, or no end within
        `<rpc_timeout>` fails the step.
*   **Step 2 - Positive control probes**, each on its own channel:
    *   **P1**: `system.System.Time` with `TimeRequest{}`: expected `OK`.
    *   **P2**: `file.File.Stat` with `StatRequest{path: <scratch_dir>}`:
        expected `OK`.
    *   **P3**: `os.OS.Verify` with `VerifyRequest{}`: expected `OK` with
        `version` equal to `<running_version>`.
    *   Apply the oracle after each control probe and append the results to the
        ledger. If Step 1 cannot observe the test's own session appear and then
        disappear, or any control
        probe fails or shows a non-zero delta, the oracle is invalid and the
        test stops with the error `oracle invalid` (Cleanup still runs) rather
        than continuing with checks that would pass vacuously.
*   **Step 3 - Unary error-path probes**, each on its own channel. U1 and U2
    repeat the `file.File.TransferToRemote` cases of gNOI-5.4 (U2 names
    `<nonexistent_file>` as `local_path` instead of an existing file, because
    this test creates no files). gNOI-5.4 owns their status semantics, so they
    accept the same results as gNOI-5.4: any status other than `OK`, except
    the results that this test never accepts (`DEADLINE_EXCEEDED` or no end
    within `<rpc_timeout>`, `UNAVAILABLE`, `RESOURCE_EXHAUSTED`, and
    authorization denials):

    | Probe ID | RPC | Request | Accepted result |
    | --- | --- | --- | --- |
    | U1 | `file.File.TransferToRemote` | `TransferToRemoteRequest{}` (no `local_path`, no `remote_download`) | Any status other than `OK`, as in gNOI-5.4 (for example `INVALID_ARGUMENT`, `NOT_FOUND`, or `UNIMPLEMENTED`) |
    | U2 | `file.File.TransferToRemote` | `TransferToRemoteRequest{local_path: <nonexistent_file>}` (no `remote_download`) | Any status other than `OK`, as in gNOI-5.4 (for example `INVALID_ARGUMENT`, `NOT_FOUND`, or `UNIMPLEMENTED`) |
    | U3 | `diag.Diag.GetBERTResult` | `GetBERTResultRequest{bert_operation_id: <bert_op_id>}` | `INVALID_ARGUMENT`, `NOT_FOUND`, `FAILED_PRECONDITION`, `UNIMPLEMENTED`, or `OK` with `per_port_responses` empty or with every `per_port_responses[*].status` other than `BERT_STATUS_OK` |
    | U4a | `diag.Diag.StartBERT` | `StartBERTRequest{}` (no `bert_operation_id`, no `per_port_requests`) | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `UNIMPLEMENTED`, or `OK` with `per_port_responses` empty |
    | U4b | `diag.Diag.StartBERT` | `StartBERTRequest{bert_operation_id: <bert_op_id>}` (no `per_port_requests`) | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `UNIMPLEMENTED`, or `OK` with `per_port_responses` empty |
    | U5 | `diag.Diag.StopBERT` | `StopBERTRequest{bert_operation_id: <bert_op_id>}` | `INVALID_ARGUMENT`, `NOT_FOUND`, `FAILED_PRECONDITION`, `UNIMPLEMENTED`, or `OK` with `per_port_responses` empty or with every `per_port_responses[*].status` other than `BERT_STATUS_OK` |
    | U6 | `certificate.CertificateManagement.GetCertificates` | `GetCertificatesRequest{}` | `OK`, `UNIMPLEMENTED` |
    | U7 | `certificate.CertificateManagement.CanGenerateCSR` | `CanGenerateCSRRequest{key_type: KT_RSA, certificate_type: CT_X509, key_size: 2048}` | `OK`, `UNIMPLEMENTED` |
    | U8 | `certificate.CertificateManagement.CanGenerateCSR` | `CanGenerateCSRRequest{key_type: 99, certificate_type: 99, key_size: 0}` (undefined enum values) | `INVALID_ARGUMENT`, `UNIMPLEMENTED`, or `OK` with `can_generate` equal to `false` |
    | U9 | `<undefined_method>` (defined by no gNOI service) | empty message | `UNIMPLEMENTED`; `PERMISSION_DENIED` from a default-deny authorization policy |

*   **Step 4 - BERT safety stop**: if U4a or U4b returns `OK` with a non-empty
    `per_port_responses`, immediately invoke `diag.Diag.StopBERT` with the
    returned `bert_operation_id` and the ports listed in
    `per_port_responses`, record that request for Cleanup, and fail the step,
    because a BERT was started without any requested port.
*   **Step 5 - Close the channel and apply the oracle** after each unary probe,
    and append the results to the ledger.
*   **Validation (pass/fail criteria)**:
    *   **Pass**: Step 1 observes the gNMI session (and, when the check runs,
        the gNOI session) appear and disappear; P1 to P3
        return `OK`; U1 to U9 end within `<rpc_timeout>` with results from
        their accepted sets; and after every probe the connection and session
        deltas equal `<leak_budget>`, with the session check run (otherwise
        see `Skipped`).
    *   **Fail**: `oracle invalid`; any probe returns `DEADLINE_EXCEEDED`,
        `UNAVAILABLE`, `RESOURCE_EXHAUSTED`, or another result outside its
        accepted set; U8 returns `OK` with `can_generate` equal to `true`; a
        BERT was started; or a leaked connection or session is detected.
    *   **Skipped**: when nothing fails but the session check did not run (no
        session source, see `Session set`) or probing stopped before every
        probe of this subtest ran (see `Circuit breaker`), the subtest is
        reported as skipped with the reason, never as passed, because its
        session hygiene was not verified. Connection checks that ran are
        still applied, and a leaked connection still fails the subtest.

### gNOI-5.5.2 - Streaming RPC Error-Path Handling and Session Hygiene

Building on gNOI-5.5.1, this subtest covers streaming RPCs. Each streaming gNOI
RPC below defines a mandatory first request message. The subtest verifies three
error paths on these RPCs: the client half-closes its request stream
(`END_STREAM`) with zero messages, the client sends a wrong first message, and
the client cancels the RPC after a valid first message. In every case the DUT
must end the RPC with an error, or with the in-band error that its table
allows, rather than report success, must not change DUT
state recorded in Setup Step 7, and must release the session allocated when the
stream was opened.

N1a repeats gNOI-5.4.5 Step 1 (data before the open message), and Z1 is the
zero-message variant of gNOI-5.4.2 (a stream closed without the trailing
hash). gNOI-5.4 owns their status and file semantics, so they accept the same
results as gNOI-5.4: any status other than `OK`, except `UNIMPLEMENTED`
(`file.File.Put` is implemented: Setup Step 6 used it) and the results that
this test never accepts (`DEADLINE_EXCEEDED` or no end within
`<rpc_timeout>`, `UNAVAILABLE`, `RESOURCE_EXHAUSTED`, and authorization
denials). They are repeated here only to apply the session and connection
oracle to these exit paths. N2 (client cancel) has no gNOI-5.4 counterpart.

*   **Step 1 - Zero-message half-close**: open each streaming RPC on its own
    channel, half-close immediately with zero request messages, then read until
    the DUT ends the RPC:

    | Probe ID | RPC | Streaming type | Accepted result | Explicit failure |
    | --- | --- | --- | --- | --- |
    | Z1 | `file.File.Put` | client-streaming | Any status other than `OK` or `UNIMPLEMENTED`, as in gNOI-5.4 (for example `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, or `UNKNOWN`). Per `gnoi/file/file.proto`, a final message carrying the hash must be sent, and if no checksum is received the target must treat the operation as incomplete. | `OK` (`PutResponse{}`); `UNIMPLEMENTED` |
    | Z2 | `system.System.SetPackage` | client-streaming | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED`; no `package` message was sent. `gnoi/system/system.proto` uses the same wording as for `file.File.Put` (if no checksum is received, the target must treat the operation as incomplete), so `ABORTED` is accepted as for Z1. | `OK` |
    | Z3 | `os.OS.Install` | bidirectional-streaming | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED`, or `OK` with exactly `1` `InstallResponse` whose `install_error.type` is `UNSPECIFIED`, `PARSE_FAIL`, or `INCOMPATIBLE`. Per `gnoi/os/os.proto`, the target answers a `TransferRequest` with `TransferReady` or `InstallError`, and no `TransferRequest` was sent. | `OK` with zero `InstallResponse` messages; any other status, including `INTERNAL` and `UNKNOWN`; any other `install_error` type, including `INSTALL_IN_PROGRESS` |
    | Z4 | `containerz.Containerz.Deploy` | bidirectional-streaming | `INVALID_ARGUMENT`, or `OK` with a `DeployResponse` whose `image_transfer_error.code` is `3` (`INVALID_ARGUMENT`); `UNIMPLEMENTED` only if Containerz is not supported. Per `gnoi/containerz/containerz.proto`, `InvalidArgument` is returned if no image file is associated with the transfer. | `OK` without `image_transfer_error` |
    | Z5 | `bootconfig.BootConfig.SetBootConfigVerified` | bidirectional-streaming | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED`; no `set`, `rollback`, or `finalize` request was sent. | `OK` |

    `bootconfig.BootConfig.SetBootConfigVerified` is the streaming RPC defined
    in `gnoi/bootconfig/bootconfig.proto` (added after gNOI release `v0.8.0`;
    it is distinct from the unary `SetBootConfig`). A DUT whose gNOI version
    predates it returns `UNIMPLEMENTED`, which is accepted, and must still
    release the session. Containerz counts as not supported (for Z4 and N1d)
    when `containerz.Containerz.ListImage` returned `UNIMPLEMENTED` in Setup
    Step 7.

*   **Step 2 - Out-of-order first message**: on its own channel, send the
    listed message, half-close, and read until the DUT ends the RPC:

    | Probe ID | RPC | First and only message | Accepted result | Explicit failure | Non-mutation check |
    | --- | --- | --- | --- | --- | --- |
    | N1a | `file.File.Put` | `PutRequest{contents: "contents-before-open"}` | Any status other than `OK` or `UNIMPLEMENTED`, as in gNOI-5.4 (for example `INVALID_ARGUMENT` or `FAILED_PRECONDITION`) | `OK`; `UNIMPLEMENTED`; no end within `<rpc_timeout>` | `file.File.Stat` on `<scratch_dir>` lists no `gnoi_conformance_*` entry beyond those recorded in Setup Step 7, and no entry of `20` bytes (the length of `contents-before-open`) that is new or whose size or `last_modified` changed compared with a `file.File.Stat` snapshot of `<scratch_dir>` taken just before the probe (DUT clock only); if that snapshot cannot be taken, the check fails |
    | N1b | `system.System.SetPackage` | `SetPackageRequest{contents: "unexpected-package-bytes"}` | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED` (as Z2) | `OK` | `os.OS.Verify` returns `<running_version>` |
    | N1c | `os.OS.Install` | `InstallRequest{transfer_content: "unexpected-os-content"}` | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED`, or `OK` with exactly `1` `InstallResponse` whose `install_error.type` is `UNSPECIFIED`, `PARSE_FAIL`, or `INCOMPATIBLE` (as Z3; no `TransferRequest` was sent) | `OK` with zero `InstallResponse` messages; any other status, including `INTERNAL` and `UNKNOWN`; any other `install_error` type, including `INSTALL_IN_PROGRESS` | Install lock released (Step 4) |
    | N1d | `containerz.Containerz.Deploy` | `DeployRequest{content: "unexpected-image-chunk"}` | `INVALID_ARGUMENT`, or `OK` with `image_transfer_error.code` `3`; `UNIMPLEMENTED` only if Containerz is not supported | `OK` without `image_transfer_error` | `containerz.Containerz.ListImage` returns the same set as Setup Step 7 |
    | N1e | `bootconfig.BootConfig.SetBootConfigVerified` | `SetBootConfigVerifiedRequest{}` (`set_request` oneof unset) | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED` | `OK` | `GetBootConfig` `boot_config` equals `<bootconfig_snapshot>` field by field |
    | N1f | `bootconfig.BootConfig.SetBootConfigVerified` | `SetBootConfigVerifiedRequest{finalize: {}}` | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED` | `OK` | `GetBootConfig` `boot_config` equals `<bootconfig_snapshot>` field by field |
    | N1g | `bootconfig.BootConfig.SetBootConfigVerified` | `SetBootConfigVerifiedRequest{rollback: {reason: "gnoi-conformance-rollback-without-set"}}` | `INVALID_ARGUMENT`, `FAILED_PRECONDITION`, `ABORTED`, `UNIMPLEMENTED` | `OK` | `GetBootConfig` `boot_config` equals `<bootconfig_snapshot>` field by field |

*   **Step 3 - Client cancel after a valid first message**:
    *   **N2 (`file.File.Put`)**: open `file.File.Put`, send
        `PutRequest{open: {remote_file: <cancel_file>, permissions: 644}}` and
        one `PutRequest{contents: "cancel-after-open-192.0.2.1-2001:db8::1"}`,
        then cancel the RPC from the client (`RST_STREAM CANCEL`) without
        sending `PutRequest{hash}`. If the DUT ends the RPC before the client
        cancels it (a send fails), the test reports the DUT's final status
        instead, so that an early rejection is never masked as `CANCELLED`.
        *   **Accepted**: the client observes `CANCELLED`.
        *   **Non-mutation check**: `<cancel_file>` is absent under the file
            absence rule within `<settle_timeout>` (bounded poll every
            `<poll_interval>`), because
            `gnoi/file/file.proto` requires the target to remove a partially
            transmitted file when no checksum is received.
    *   **N3 (`os.OS.Install`)**: open `os.OS.Install`, send
        `InstallRequest{transfer_request: {version: <nonexistent_version>}}`,
        wait for the first `InstallResponse` (`transfer_ready` or
        `install_error`), then cancel the RPC from the client.
        *   **Accepted**: the client observes `CANCELLED`; or the DUT answers
            with `install_error` instead of `transfer_ready` (the test then
            closes the channel); or the DUT returns `UNIMPLEMENTED` because it
            does not implement `os.OS.Install` (as Z3 accepts).
        *   **Non-mutation check**: install lock released (Step 4).
        *   **Optional staging space check**: when `<mount_snapshot>` was
            recorded, `/system/mount-points/mount-point/state/available` on
            every mount point has not decreased by more than
            `<staging_tolerance>` compared with `<mount_snapshot>`; a larger
            decrease is reported as `staging space not released`. If the
            mount points cannot be read at this point although
            `<mount_snapshot>` was recorded, the check fails with
            `staging space not verified`.
*   **Step 4 - Install lock release check (after Z3, N1c, and N3)**:
    *   Open `os.OS.Install` and send
        `InstallRequest{transfer_request: {version: <running_version>}}`.
        Read responses until the DUT sends `validated`, `transfer_ready`, or
        `install_error` (`sync_progress` and `transfer_progress` messages may
        arrive first, for example while a modular DUT syncs the image to its
        standby control card). Then half-close, send nothing else, and read
        until the DUT ends the RPC.
    *   **Validation**: the DUT answers with `validated` (the running image
        is already present) or `transfer_ready`; both show that no install is
        in progress. An `install_error` of type `INSTALL_IN_PROGRESS` means
        the install lock is still held and fails the check. Any other
        `install_error` type is logged and does not fail the check. If the DUT
        ends the RPC with `UNIMPLEMENTED` before answering, it does not
        implement `os.OS.Install` and therefore holds no install lock, which
        passes the check; any other status before an answer fails the check.
        After the answer, the final status of the half-closed RPC is not
        judged, except that `UNAVAILABLE`, `RESOURCE_EXHAUSTED`,
        `DEADLINE_EXCEEDED`, or no end within `<rpc_timeout>` fails the
        check.
*   **Step 5 - Close each channel and apply the oracle** after every probe in
    Steps 1 to 4, and append the results to the ledger.
*   **Validation (pass/fail criteria)**:
    *   **Pass**: every probe ends within `<rpc_timeout>` with a result from its
        accepted set, every non-mutation check holds, the install lock is
        released, and after every probe the connection and session deltas
        equal `<leak_budget>`, with the session check run (otherwise see
        `Skipped`).
    *   **Fail**: any probe ends with its explicit failure result or another
        result outside its accepted set (including `DEADLINE_EXCEEDED`); any probe
        does not end within `<rpc_timeout>` after the client half-closes;
        `UNAVAILABLE` or `RESOURCE_EXHAUSTED` is returned; a non-mutation check
        fails; the install lock is held; a partial `<cancel_file>` remains; or
        a leaked connection or session is detected.
    *   **Skipped**: as in gNOI-5.5.1, when nothing fails but the session
        check did not run or probing stopped before every probe of this
        subtest ran, the subtest is reported as skipped with the reason, never
        as passed.

### gNOI-5.5.3 - Bounded Repetition, Post-Test DUT Invariants, and Cumulative Ledger

Building on gNOI-5.5.1 and gNOI-5.5.2, this subtest first adds a small amount of
scale, because a single probe can miss a leak when teardown is asynchronous and
some teardown defects only appear when several calls overlap. It then confirms
that the whole sequence left the DUT healthy and unchanged. The repetition steps
are bounded so that a DUT that does leak stays far from session exhaustion, and
the invariant steps always run, even when the repetition steps are skipped.

*   **Step 1 - Escalation stop**: run Steps 2 to 4 only if the ledger records
    zero leaked connections, zero leaked sessions, and zero probe failures
    (including any RPC that did not end within `<rpc_timeout>`) for Setup,
    gNOI-5.5.1, and gNOI-5.5.2. Otherwise skip Steps 2 to 4 with the logged
    reason `failure already detected; repetition suppressed to bound residual
    state and runtime`, and continue with Step 5. Steps 2 to 4 are also
    skipped after an early stop (see `Early stop`), with the stop reason
    logged. Repeating probes on a DUT
    that is already known to fail would only add residual sessions and up to
    `<rpc_timeout>` per unresponsive probe without adding diagnostic value.
    The headroom guard in Setup Step 4 has already confirmed that the DUT
    started with at most `<baseline_session_limit>` sessions for the test
    client identity, Steps 2 to 4 only run when no session has leaked so far,
    and the oracle runs after every pass and after the burst. A defective DUT
    can therefore retain at most one pass (`22` probes, `1` control, and up
    to `2` BERT safety stops: `25`) or the burst (`32` probes and up to `8`
    BERT safety stops: `40`) of additional sessions, at most `56` for that
    identity in total.
*   **Step 2 - Sequential repetition**:
    *   Run the `22` error-path probes U1 to U3, U4a, U4b, U5 to U9, Z1 to Z5,
        and N1a to N1g in order, `<repeat_factor>` (`5`) times, for `110`
        error-path RPCs. N2 and N3 are not repeated.
    *   After each full pass of `22` probes, run `1` positive control
        `system.System.Time` (`5` controls in total), then apply the oracle
        to the pass and append the results to the ledger. The gNOI-5.5.1
        Step 4 BERT safety stop is applied immediately after every StartBERT
        probe that starts a BERT.
        If a pass records any leaked entry or probe failure, the remaining
        passes and Step 3 are skipped with the reason `repetition failure`.
    *   Within a pass, the oracle is applied once to the whole pass rather
        than after each probe, and the per-probe non-mutation checks of
        gNOI-5.5.2 are not repeated; Step 7 verifies the final state.
*   **Step 3 - Concurrent burst** (only when all `5` passes were clean):
    *   Open `<burst_channels>` (`4`) gRPC channels at the same time. On each
        channel, run the `8` unary probes U1 to U3, U4a, U4b, and U5 to U7 in
        order, for `32` concurrent error-path RPCs. As in Step 2, the
        gNOI-5.5.1 Step 4 BERT safety stop is applied immediately after every
        StartBERT probe that starts a BERT.
    *   A burst probe that fails its accepted set, and a burst channel that
        cannot be opened, each count as a failed burst probe (reason
        `repetition failure`).
*   **Step 4 - Apply the oracle to the burst** after Step 3 completes and
    append the results to the ledger.
*   **Step 5 - Verify no reboot, no management server restart, and no
    configuration change**:
    *   Steps 5 to 8 together are bounded by `<invariant_budget>`; any check
        still pending when it expires is reported as not completed and fails
        the test.
    *   `/system/state/boot-time` equals the value recorded in Setup Step 1.
    *   `/system/state/hostname` equals the value recorded in Setup Step 1.
    *   The sentinel subscription from Setup Step 2 has received samples
        continuously, with no stream error, end of stream, or reconnect, and
        no gap longer than `<sentinel_gap>`. Any interruption fails the test
        with the reason `management server restarted`.
    *   A `gNMI.Get` (data type `CONFIG`) of each path in `<config_subtrees>`,
        bounded by `<gnmi_timeout>`, equals `<config_snapshot>` field by
        field. Every differing path is logged with its baseline and current
        value (values of sensitive leaves as `<redacted>`). A path whose read
        is denied with `PERMISSION_DENIED`, in Setup Step 1 or here, is not
        compared and is logged as `configuration comparison NOT RUN`.
    *   A management server restart is detected by the sentinel; no
        process-level check is made, because OpenConfig does not link a
        `grpc-server` to the process that hosts it.
*   **Step 6 - Verify management plane liveness**:
    *   `gnoi.system.System.Time` returns `OK`.
    *   `gNMI.Get` on `/system/state/current-datetime` returns a value that,
        parsed as RFC 3339, is strictly later than the value recorded in Setup
        Step 1.
*   **Step 7 - Verify non-mutation snapshots**:
    *   `os.OS.Verify` returns `<running_version>`, and `verify_standby`
        equals `<standby_snapshot>` on platforms that report it.
    *   When Steps 2 to 4 ran, the gNOI-5.5.2 Step 4 install lock release
        check passes again, because the repeated Z3 and N1c probes could
        leave the install lock held.
    *   `GetBootConfig` `boot_config` equals `<bootconfig_snapshot>` field by
        field.
    *   The `ListImage` set, the `ListContainer` set, and the
        `GetCertificates` set equal the Setup Step 7 snapshots (each only if it
        was recorded).
    *   `file.File.Stat` on `<scratch_dir>` returns `OK`, does not list
        `<cancel_file>` (file absence rule), and lists no `gnoi_conformance_*`
        entry beyond those recorded in Setup Step 7.
    *   Optional: `/system/mount-points/mount-point/state/available` has not
        decreased by more than `<staging_tolerance>` on any mount point
        compared with `<mount_snapshot>`; if the mount points cannot be read
        although `<mount_snapshot>` was recorded, the check fails with
        `staging space not verified`.
*   **Step 8 - Verify the cumulative ledger and final state**:
    *   The cumulative ledger records `0` leaked connections and `0` leaked
        sessions across Setup, gNOI-5.5.1, gNOI-5.5.2, and Steps 2 to 4 of
        this subtest.
    *   The connection set for `<gnoi_server>` (only entries with
        `<client_address>` when attribution is available) and the session set
        for the test client identity contain no entry that is absent from the
        baselines recorded in Setup Step 4, applying the leaked session and
        leaked connection rules of the oracle (settle and `2` snapshots).
        Baseline entries that have since closed, including the sentinel
        connection, are ignored. If the oracle subscription ended during the
        test, this step fails because earlier leak checks are invalid.
*   **Validation (pass/fail criteria)**:
    *   **Pass**: when Steps 2 to 4 run, all `<burst_total>` (`142`)
        error-path RPCs end within `<rpc_timeout>` with results from their
        accepted sets and all `5` controls return `OK`; no RPC in this test
        returned `RESOURCE_EXHAUSTED` or `UNAVAILABLE`; and every check in
        Steps 5 to 8 holds, including the session check and the comparison
        of every `<config_subtrees>` path (otherwise see `Skipped`).
    *   **Fail**: a repeated or burst probe fails its accepted set (reason
        `repetition failure`); `boot-time`, `hostname`, or any configuration
        leaf changed; the management server restarted; any liveness RPC fails;
        any non-mutation snapshot differs; or the ledger records any leaked
        entry (reason `session leak`).
    *   **Skipped**: when Steps 2 to 4 were skipped (early stop or escalation
        stop) or did not complete (probing stopped, for example at
        `<probe_budget>`, before all `<burst_total>` RPCs were issued), when
        the session check did not run (no session source), or
        when a `<config_subtrees>` path could not be compared, Steps 5 to 8
        still run and any failure among them fails the subtest. If they all
        hold, the subtest is reported as skipped, with the reason and the list
        of steps or checks that did not run (for example, Step 7 when the
        Setup Step 7 snapshots were not recorded), because part of it was not
        verified. A summary of the steps that ran is always logged.

### Cleanup

*   The test pushes no OpenConfig configuration, and Cleanup never pushes any.
    Cleanup restores only the boot configuration (if a probe changed it),
    removes test files, and reports any remaining difference from the
    baseline recorded in Setup Step 1 (`<config_snapshot>`).
*   Arrange a cleanup procedure before the first gNOI RPC is sent. It always
    runs when the test completes (whether it passes, fails, or stops early).
    Cleanup opens fresh gNMI and gNOI connections instead of reusing the
    test's long-lived clients, which may be unusable if the management plane
    stopped responding or restarted. Each step below is bounded by
    `<rpc_timeout>` or `<gnmi_timeout>`, runs even if an earlier step failed,
    and the whole procedure is bounded by `<cleanup_budget>`; any step still
    pending when the budget expires is reported as not completed, except
    step 6, which sends no RPC and always runs, so the subscriptions and
    channels are always closed. Cleanup:
    1.  Invokes `diag.Diag.StopBERT` for every request recorded by the BERT
        safety stop (gNOI-5.5.1 Step 4 and gNOI-5.5.3 Steps 2 and 3), with its
        `bert_operation_id` and ports, so no BERT remains running. A status
        other than `OK` or `NOT_FOUND` fails the test, because a BERT may
        still be running.
    2.  If `<bootconfig_snapshot>` was recorded and `GetBootConfig` no longer
        matches it field by field, invokes
        `bootconfig.BootConfig.SetBootConfig` with
        `SetBootConfigRequest{boot_config: <bootconfig_snapshot>}` (with
        `dynamic_vendor_config` and `dynamic_oc_config` cleared) and verifies
        that `GetBootConfig` then matches `<bootconfig_snapshot>`, with or
        without those two dynamic fields. The test still fails in this case.
        If `GetBootConfig` fails, the boot configuration is reported as not
        verified, the test fails, and `SetBootConfig` is not invoked.
    3.  Invokes `file.File.Remove` on `<cancel_file>` and `<probe_file>`,
        ignoring `NOT_FOUND`. If `file.File.Remove` returns a status other than
        `OK` or `NOT_FOUND`, that file must be absent under the file absence
        rule; otherwise the
        test fails because the file may remain on the DUT.
    4.  If any `os.OS.Install` probe was sent and an install lock release
        check (gNOI-5.5.2 Step 4 or gNOI-5.5.3 Step 7) did not pass or did
        not run, repeats that check once; the test fails if that check does not
        pass (the install lock is still held, or the DUT gives no conclusive
        answer).
    5.  Takes a `gNMI.Get` (data type `CONFIG`) of each path in
        `<config_subtrees>`, bounded by `<gnmi_timeout>`, and compares it
        field by field with `<config_snapshot>`. It never pushes
        configuration: the probed RPCs cannot change OpenConfig
        configuration, so a difference more likely comes from another client,
        and reverting it could remove configuration that the test did not
        create. Every differing path is logged with its baseline and current
        value (values of sensitive leaves as `<redacted>`) so that the lab
        operator can review it, and the test fails. A path whose read is
        denied with `PERMISSION_DENIED` is logged as not compared and does
        not fail the test.
    6.  Closes the sentinel and oracle subscriptions and every gRPC channel
        opened by the test.
    7.  Confirms through `gNMI.Get` that `/system/state/current-datetime` is
        still served and that `/system/state/boot-time` equals the value
        recorded in Setup Step 1, so the DUT remains healthy and available to
        later tests.

#### Residual state on failure

Leaked management sessions cannot be released through any standard gNMI or
gNOI RPC without restarting the DUT's gRPC management server, which this test
does not do because it would disrupt other clients. On a DUT that fails the
session hygiene checks, the leaked entries therefore remain after the test.
The leak stop (`<leak_stop_threshold>`, see `Circuit breaker`) ends probing
once `16` leaked entries are recorded, so normally at most `16` entries plus
those found by the last oracle check remain. Independently of the leak stop,
the escalation stop in gNOI-5.5.3 Step 1 bounds them to at most
`<max_residual>` (`82`) entries before the repetition steps. Every leaked
session ID is logged so that the lab operator can recover the DUT. On a DUT
that passes, no residual state remains.

The bound covers every RPC issued before the repetition steps (some RPCs
share a channel; each is counted). The positive RPCs of gNOI-5.5.3 Steps 5 to
8 and of Cleanup are not included:

| Phase | RPCs | Count (at most) |
| --- | --- | --- |
| Setup | `System.Time` in Step 3 (up to `2`), Step 4 (up to `2`), and Step 5; up to `2` marker `gNMI.Subscribe` channels in Step 4; in Step 6 up to `6` `File.Put`, up to `6` `File.Stat`, and up to `6` `File.Remove` for the scratch probe, plus `File.Remove` on `<cancel_file>` and `File.Stat` on `<scratch_dir>`; `7` precondition RPCs in Step 7 | `34` |
| gNOI-5.5.1 | Step 1 gNMI subscription and gNOI `System.Ping` stream, P1 to P3, U1 to U9, up to `2` BERT safety stops | `17` |
| gNOI-5.5.2 | Z1 to Z5, N1a to N1g, N2 plus up to `7` removal polls, N3, `3` install lock checks, `7` non-mutation reads (including the N1a snapshot taken before the probe) | `31` |
| **Total** | | **`82`** |

The long-lived oracle subscriptions are part of the baseline and are not
included in this bound.

## Canonical OC

<!-- This test pushes no OpenConfig configuration; this block is empty to satisfy the validator. -->
```json
{}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths and RPCs intended to be covered by this
test.

```yaml
paths:
  # DUT baseline and invariants
  /system/state/hostname:
  /system/state/boot-time:
  /system/state/current-datetime:

  # gRPC management server discovery and connection cleanup
  /system/grpc-servers/grpc-server/state/name:
  /system/grpc-servers/grpc-server/state/services:
  /system/grpc-servers/grpc-server/state/enable:
  /system/grpc-servers/grpc-server/state/port:
  /system/grpc-servers/grpc-server/state/counters/connection-accepts:
  /system/grpc-servers/grpc-server/connections/connection/state/address:
  /system/grpc-servers/grpc-server/connections/connection/state/port:

  # Optional: AAA admission counters per probed RPC
  /system/grpc-servers/grpc-server/authz-policy-counters/rpcs/rpc/state/access-accepts:

  # Optional: staging space check
  /system/mount-points/mount-point/state/available:

  # TODO: Propose an OpenConfig state leaf exposing active authenticated
  # sessions per gRPC server (link the openconfig/public pull request here
  # once filed).

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Subscribe:
  gnoi:
    system.System.Time:
    system.System.Ping:
    system.System.SetPackage:
    file.File.Put:
    file.File.Stat:
    file.File.Remove:
    file.File.TransferToRemote:
    os.OS.Install:
    os.OS.Verify:
    containerz.Containerz.Deploy:
    containerz.Containerz.ListImage:
    containerz.Containerz.ListContainer:
    diag.Diag.StartBERT:
    diag.Diag.StopBERT:
    diag.Diag.GetBERTResult:
    certificate.CertificateManagement.GetCertificates:
    certificate.CertificateManagement.CanGenerateCSR:
    bootconfig.BootConfig.GetBootConfig:
    bootconfig.BootConfig.SetBootConfig:
    bootconfig.BootConfig.SetBootConfigVerified:
```

## Required DUT platform

*   FFF
*   MFF (the test exercises the gRPC server on the active control card only)
