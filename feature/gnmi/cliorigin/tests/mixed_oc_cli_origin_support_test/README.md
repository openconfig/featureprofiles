# gNMI-1.12: Mixed OpenConfig/CLI Origin

## Summary

Verify that a DUT supports OpenConfig (OC) and CLI configuration in the same
`gNMI.Set` (`SetRequest`), with OpenConfig using `replace` and CLI using
`update` (note: using `update` for CLI means stale CLI configuration may remain
after the commit). Extending the original QoS baseline test (`gNMI-1.12.1`),
this suite also verifies that the DUT accepts multiple separate `origin: "cli"`
`update` operations in one `SetRequest`, atomically rolls back failing
mixed-origin commits, and never degrades its CLI command parser into a
restricted mode across repeated transactions. Empty-path `origin: "cli"`
`replace` is intentionally omitted because some NOSes treat it as a
full-configuration replace.

### Subtest Overview

Each entry below shows the subtest ID, what it sends, how many times it runs,
and the expected result:

*   **gNMI-1.12.1 — QoS baseline (original test; 1 run; ~30 s):**
    *   **Sends:** OC `replace` (`/qos`; root skipped) + 1 CLI or native-model
        `update`.
    *   **Expects:** `OK` and healthy CLI (subject to the native-model
        exemption).
    *   **Runs on:** Platforms with CLI/native QoS queue naming (skipped
        otherwise).
*   **gNMI-1.12.2 — Dual-stack push with 2 CLI updates (2 runs; ~30 s):**
    *   **Sends:** OC `replace` (`Loopback1`) + 2 separate CLI `update`s (IPv4
        and IPv6 ACLs), then repeats the exact same push once for idempotency.
    *   **Expects:** `OK` and healthy CLI.
    *   **Runs on:** Platforms supporting `origin: "cli"` ACLs.
*   **gNMI-1.12.3 — Repeated valid pushes (15 runs; ~1–3 min):**
    *   **Sends:** Same as `1.12.2` with a unique comment line each run (so
        every run is a real commit), plus 1 CLI-only `update` per run.
    *   **Expects:** `OK` and healthy CLI after every run.
    *   **Runs on:** Same as `1.12.2`.
*   **gNMI-1.12.4 — Rollback on failure and recovery (21 runs; ~2–4 min):**
    *   **Case A (10 runs):** Commit-invalid OC `replace` (`Loopback2` duplicate
        IPv4, `203.0.113.0/24` on platforms allowing duplicate `/32` loopbacks,
        or the required QoS forwarding-group `leafref` fault on platforms
        allowing only one loopback per routing instance) + 2 valid CLI
        `update`s -> expects commit error and full rollback.
    *   **Case B (10 runs):** Valid `Loopback1` OC `replace` + 1 valid and 1
        invalid CLI `update` -> expects validation error and full rollback.
    *   **Case C (1 run):** Valid mixed-origin push + 1 CLI-only `update` ->
        expects `OK` and unchanged `/system/state/boot-time`.
    *   **Runs on:** Same as `1.12.2`.

### Execution Constraints

*   **Runtime budget:** ~5–10 minutes typical (well under the 60-minute limit;
    no soak or reboot). Expose iteration counts (`15` for `gNMI-1.12.3`; `10`
    per rollback case in `gNMI-1.12.4`, `20` failing iterations total) as
    configurable constants or flags so the repro threshold can be tuned within
    the 60-minute budget.
*   **Traffic:** Not applicable. Control- and management-plane test only; test
    ACLs are defined but **not** attached to any interface.
*   **Waits and bounded clients:** No static `sleep`. Avoid unbounded,
    fatal-on-error wrappers (`gnmi.LookupConfig`, `gnmi.Delete`, `dut.CLI()`,
    and `dut.RawAPIs().CLI(t)`) on any non-fatal or cleanup path, because they
    accept no `context.Context` timeout and call `t.Fatalf` on error. Instead,
    use context-bounded `ygnmi.*` calls (for example, `ygnmi.Watch` for
    positive `state` convergence, batched `ygnmi.Lookup` for negative/unchanged
    `state` checks, `ygnmi.Lookup` with `ygnmi.WithUseGet()` on targets
    requiring `gNMI.Get` `type: CONFIG` for `config` leaves — or `Subscribe`
    `ONCE` without `ygnmi.WithUseGet()` otherwise — and `ygnmi.Delete` / raw
    `gNMI.Set` for deletions) plus `dut.RawAPIs().BindingDUT().DialCLI(ctx)`
    for exec CLI calls. Reuse a single
    `dut.RawAPIs().BindingDUT().DialGNMI(ctx)` client across the test and
    cleanup, re-dialing only if the client is `nil` or disconnected. Because
    `ygnmi.Lookup` over `Subscribe` `ONCE` (without `ygnmi.WithUseGet()`) can
    swallow `context.DeadlineExceeded` and return `present=false, err=nil`,
    callers **must** also check `ctx.Err() != nil` after `ygnmi.Lookup` so a
    timed-out or unresponsive DUT never false-passes an absence check.
*   **DUT safety:** Root-level OC `replace` stays skipped, empty-path
    `origin: "cli"` `replace` and empty-path `delete` are never sent, ACL names
    are test-scoped (`GNMI-TEST-*`), failures abort remaining subtests
    (**fail-fast**), and cleanup never reboots the DUT or kills daemons.

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

```text
+-----+
| DUT |  (single DUT; no physical links or ATE)
+-----+
```

## Procedure

```text
Setup --> [1.12.1 QoS (self-cleaned)]
      --> [1.12.2 Dual-Stack Base] --> [1.12.3 Repeat Valid (15x)]
      --> [1.12.4 Rollback & Recovery (10x + 10x + 1x)] --> Cleanup
```

Run `gNMI-1.12.1` independently with its own self-cleanup and `t.Cleanup()` so
skipping it does not skip `gNMI-1.12.2`–`1.12.4` (and vice versa). Run
`gNMI-1.12.2` through `gNMI-1.12.4` under a single parent test sharing one
`t.Cleanup()` so they sequentially reuse the `Loopback1` and
`GNMI-TEST-LOOPBACK-*` state created in `gNMI-1.12.2`. If `gNMI-1.12.2` fails,
any **Check A** fails, an expected-failure RPC returns `OK`, any negative check
detects an unexpected mutation, or any RPC returns a liveness error
(`UNAVAILABLE`, `DEADLINE_EXCEEDED`), **stop the current loop and skip all
remaining subtests** (still running [Cleanup](#cleanup)).

### Test environment setup

#### Shared Test Objects (`gNMI-1.12.2`–`gNMI-1.12.4`)

All addresses use RFC 5737 (IPv4) or RFC 3849 (IPv6) documentation space.
`Loopback1` and `Loopback2` are logical placeholders (see
[Platform Deviations and Compatibility](#platform-deviations-and-compatibility)).
Subtest-only objects are defined inside `gNMI-1.12.1` (QoS) and `gNMI-1.12.4`
(rollback canaries).

*   **`Loopback1`** (`iana-if-type:softwareLoopback`, subinterface `0`):
    *   IPv4: `203.0.113.1/32`
    *   IPv6: `2001:db8:ff::1/128`
*   **`GNMI-TEST-LOOPBACK-V4`** (unattached IPv4 CLI ACL; all IPv4 protocols):
    *   Seq `10`: permit IPv4 `192.0.2.0/24` -> `203.0.113.1/32`
    *   Seq `20`: permit IPv4 `198.51.100.0/24` -> `203.0.113.1/32`
*   **`GNMI-TEST-LOOPBACK-V6`** (unattached IPv6 CLI ACL; all IPv6 protocols):
    *   Seq `10`: permit IPv6 `2001:db8:1::/64` -> `2001:db8:ff::1/128`
    *   Seq `20`: permit IPv6 `2001:db8:2::/64` -> `2001:db8:ff::1/128`

#### RPC, Error, and Timing Conventions

OpenConfig mutations use standard `origin: "openconfig"` with RFC 7951
`json_ietf_val` encoding `config` containers (not `state` containers); config
snapshots use `gNMI.Get` (`type: CONFIG`) or `gNMI.Subscribe` `ONCE` on `config`
leaves only (never `state` leaves).

*   **CLI `gNMI.Set`:** Use `origin: "cli"`, empty `path.elem: []`, and
    `val.ascii_val`. When sending IPv4 and IPv6 ACL operations together, encode
    them as **two separate** `Update` entries in `SetRequest.update`, both with
    `origin: "cli"` and `path.elem: []`, via a raw `SetRequest` — do not merge
    both into one `ascii_val` or use a batch helper that deduplicates identical
    paths. Never send `SetRequest.replace` or `SetRequest.delete` with an empty
    `path.elem` (including `origin: "cli"`).
*   **CLI `gNMI.Get`:** Use `origin: "cli"`, `path.elem[0].name = "<command>"`,
    `encoding: ASCII`, `type: ALL` for operational commands (including **Check
    A**). For **Check C**, on platforms that store gNMI-pushed CLI filters in a
    separate config namespace not shown by operational `show` commands,
    `origin: "cli"`, `path.elem: []`, `encoding: ASCII`, `type: CONFIG` is also
    permitted (never reuse `type: CONFIG` for **Check A**).
*   **CLI ACL syntax:** Vendor-specific CLI strings for creating/deleting ACLs,
    adding a non-forwarding comment/remark line (with an incremental ACL header
    + new sequence line so `update` merges), and injecting a syntactically
    invalid ACL line belong in the test implementation per platform.
*   **Timeouts:** `30 s` per `gNMI.Set`, `gNMI.Get`, `ygnmi.Lookup`,
    `ygnmi.Delete`, and `BindingDUT().DialCLI(ctx)` / `DialGNMI(ctx)` call;
    `60 s` per `gNMI.Subscribe` (`ygnmi.Watch`).
*   **Sequence blocks:** Each subtest uses a wide, disjoint ACL sequence block
    (`<= 65535` so values also fit `uint16` ACL sequence limits): `1.12.2` base
    ACEs `10`, `20`; `1.12.3` mixed `1000+i` and CLI-only `10000+i`; `1.12.4`
    Case A `20000+i`, Case B `30000+i`, Case C `50000`–`50001`, and invalid
    entry `60000`. Custom overrides stay collision-free up to `<= 8999` for
    `1.12.3` and `<= 9999` per case for `1.12.4`.
*   **Rejected-RPC validation (`1.12.4`):** Always **fail** (never treat as a
    valid rejection) on `OK`, `UNKNOWN`, or transport/auth/liveness codes
    `UNAVAILABLE`, `DEADLINE_EXCEEDED`, `CANCELLED`, `UNAUTHENTICATED`, and
    `PERMISSION_DENIED`.

#### Reusable Checks

*   **Check A — CLI Health Probe:** Run two read-only commands via `gNMI.Get`
    (`origin: "cli"`, `30 s` timeout each): (1) the vendor operational command
    that lists IP interface status (a parser-backed command, not a lightweight
    or emergency-allowlisted command such as `show version` or
    `show running-config`, which some NOSes allow even when the CLI parser is
    unavailable), and (2) the vendor software-version command. Also run command
    (1) over the exec CLI transport via
    `dut.RawAPIs().BindingDUT().DialCLI(ctx)` (bounded by the `30 s` context;
    do not use `dut.CLI()` or `dut.RawAPIs().CLI(t)`) at least once at the end
    of each subtest when available (catches parser failures limited to
    interactive/exec routes).
    *   **Pass:** Every command succeeds (`OK` for `gNMI.Get`), output
        (`ascii_val` or exec CLI stdout) is non-empty, command (1) contains a
        valid structural marker (for example, an interface table header or
        loopback/management interface entry), and neither output contains a
        restricted/degraded/emergency-mode message, an unavailable parser error,
        or a command-rejected/invalid-input message.
    *   **Mandatory scope:** Required in `gNMI-1.12.2`–`1.12.4` (use
        `BindingDUT().DialCLI(ctx)` if `gNMI.Get` `origin: "cli"` is
        unavailable). Skipping the probe is allowed **only** in `gNMI-1.12.1`
        on platforms running a native-model-only deviation without an
        `origin: "cli"` `Get` handler.
*   **Check B — Verify `Loopback1`:**
    *   For positive `state` checks (`1.12.2`, `1.12.3`, `1.12.4` Case C), use a
        batched context-bounded `gNMI.Subscribe` (`ygnmi.Watch`, `60 s`
        timeout) targeting explicit `.../state/<leaf>` paths (avoiding wildcard
        `/*/` segments); for negative `state` checks (`1.12.4` Cases A/B), use
        a single batched context-bounded `ygnmi.Lookup` (`gNMI.Subscribe`
        `ONCE`, `30 s` timeout) so an unexpected mutation fails immediately
        without waiting per leaf. Read `config` leaves via context-bounded
        `ygnmi.Lookup` (`30 s` timeout), passing `ygnmi.WithUseGet()` on
        targets requiring `gNMI.Get` `type: CONFIG` for `config` (or omitting
        it for `Subscribe` `ONCE` otherwise), checking `ctx.Err() != nil` after
        each call.
    *   Confirm
        `/interfaces/interface[name=Loopback1]/subinterfaces/subinterface[index=0]/config/index`
        = `0` (or the dedicated `index=<n>` on single-loopback platforms), IPv4
        `.../ipv4/addresses/address[ip=203.0.113.1]/state/ip` = `203.0.113.1`
        (`state/prefix-length` = `32`), and IPv6
        `.../ipv6/addresses/address[ip=2001:db8:ff::1]/state/ip` =
        `2001:db8:ff::1` (`state/prefix-length` = `128`). In `1.12.2`, also
        verify the matching `config/ip` and `config/prefix-length` leaves for
        both families.
*   **Check C — Verify ACLs `<list>`:** Query each named ACL via `gNMI.Get`
    (`origin: "cli"`, `type: ALL`) using the vendor operational ACL display
    command. Use `BindingDUT().DialCLI(ctx)` if needed; on platforms that keep
    gNMI-pushed CLI filters in a separate config namespace, query `gNMI.Get`
    (`origin: "cli"`, `path.elem: []`, `encoding: ASCII`, `type: CONFIG`) and
    extract the named ACL/filter block; or fall back to ACL running-config
    output **only** if a platform omits comment/remark lines from operational
    ACL output (including when confirming a forbidden remark is absent). Never
    reuse a `type: CONFIG` or running-config fallback for **Check A** (which
    must stay on `type: ALL` / `BindingDUT().DialCLI(ctx)`).
    *   Use substring/line matching (since comment lines accumulate in
        `1.12.3`), and match the platform's canonical display format (for
        example, `host <ip>` vs `/32`/`/128`, CIDR vs wildcard mask, and
        compressed IPv6).
    *   **Absent** means empty output for that ACL, a vendor "not found"
        message, or gRPC `NOT_FOUND`. Transport/parser errors must **fail**,
        never pass as absent.

#### Platform Deviations and Compatibility

*   **Loopback allocation:** On multi-loopback platforms, resolve `Loopback1`
    and `Loopback2` via `netutil.LoopbackInterface(t, dut, 1)` and `2` —
    **never** target index `0` (baseline/management loopback). On
    single-loopback platforms (where the helper only supports index `0`), use
    dedicated non-zero subinterfaces and scope `replace`, `delete`, **Check B**,
    and absence checks strictly to
    `/interfaces/interface[name=<lo>]/subinterfaces/subinterface[index=<n>]` —
    **never** `replace` or `delete` the parent loopback container or
    subinterface `0`.
*   **Single loopback subinterface per routing instance:** If a platform permits
    only one loopback subinterface per routing instance (and baseline
    subinterface `0` already occupies the default routing instance):
    *   In `gNMI-1.12.2`, create `Loopback1`'s dedicated non-zero subinterface
        **and** a temporary, test-scoped non-default `L3VRF` network instance
        named `GNMI-TEST-VRF` (`config/name` = `GNMI-TEST-VRF`, `config/type` =
        `openconfig-network-instance-types:L3VRF`) containing the interface
        binding for `Loopback1`'s dedicated subinterface **atomically in one
        `SetRequest`**, so the subinterface is never committed into the default
        routing instance. *(Subsequent subinterface-scoped `replace` calls in
        `gNMI-1.12.3`–`1.12.4` preserve that binding.)* Populate
        `config/id` (formatted as `<intf>.<subintf>` when
        `interface_ref_interface_id_format` is enabled), `config/interface`, and
        `config/subinterface` on the network-instance interface entry.
    *   In [Cleanup](#cleanup), delete `GNMI-TEST-VRF` (only if
        `createdTestVRF` is `true`) **and** `Loopback1`'s dedicated subinterface
        (only if `createdLoopback1` is `true`) **atomically in one
        `SetRequest`** — do **not** detach the subinterface from
        `GNMI-TEST-VRF` in a separate preceding `SetRequest`, because detaching
        it first drops it back into the default routing instance and fails
        commit-check.
    *   Continue rejecting `UNKNOWN` and do **not** skip `gNMI-1.12.4` Case A.
        Instead, use the required alternate schema-valid, commit-invalid scoped
        OC `replace` on
        `/qos/forwarding-groups/forwarding-group[name=GNMI-TEST-ROLLBACK-FG]`
        setting `config/name` = `GNMI-TEST-ROLLBACK-FG` and nonexistent
        `config/output-queue` = `GNMI-TEST-NO-SUCH-QUEUE` (violating the
        `output-queue` `leafref` to `/qos/queues/queue/config/name`).
*   **Duplicate `/32` loopback acceptance (`gNMI-1.12.4` Case A):** On platforms
    that accept duplicate `/32` IPv4 addresses across distinct loopbacks at
    commit time (for example, IOS-XR), configure `Loopback2` with an RFC 5737
    network address (all-zero host bits, `203.0.113.0/24`) instead of
    `203.0.113.1/32` to trigger a schema-valid commit-engine failure.
*   **Structured `INTERNAL` rejection status (`gNMI-1.12.4`):** Do **not**
    accept `UNKNOWN` or gate error codes behind ad-hoc flags. On platforms that
    return gRPC `INTERNAL` for rejected mixed-origin commits or CLI syntax
    errors (for example, IOS-XR returning a `cisco-grpc:errors` payload with
    `error-type: "application"` and `error-tag: "operation-failed"`), accept
    `INTERNAL` **only** when the typed `proto/metadata.proto` deviation
    `gnmi_set_mixed_origin_internal_error` *(TODO: add to
    `proto/metadata.proto` with a companion vendor bug link in the
    implementation PR)* is enabled **and** the error message contains the
    platform's structured config-rejection marker with no disconnect or
    parser-unavailable indicator. Continue rejecting blank, unstructured,
    disconnect, or parser-unavailable `INTERNAL` errors and all `UNKNOWN`
    errors.
*   **Case-insensitive `gNMI.Get` `origin: "cli"` commands (`Check C`):** On
    platforms whose `gNMI.Get` `origin: "cli"` handler lowercases
    `path.elem[0].name` while ACL names remain case-sensitive, query the
    family-wide ACL listing command and extract the exact-case ACL stanza
    (checking non-indented lines for restricted-mode errors so remarks inside
    unrelated ACLs do not trigger false positives, and also checking the
    extracted stanza itself).
*   **Empty-path `origin: "cli"` `replace` omitted:** Under gNMI Section 3.4.3,
    an empty-path `replace` replaces the origin root and executes a
    full-configuration replace on some NOSes (including IOS-XR). It is
    intentionally omitted here so standard runs cannot overwrite baseline
    management configuration.
*   **Default network-instance binding (`explicit_interface_in_default_vrf`,
    `default_network_instance`, `interface_ref_interface_id_format`):** Where
    required on multi-loopback-per-RI platforms, bind `Loopback1` and
    `Loopback2` to the platform default network instance (defaults to `DEFAULT`;
    overridden via `default_network_instance` where a platform uses another
    name; format interface entry `id` as `<intf>.<subintf>` when
    `interface_ref_interface_id_format` or `explicit_interface_in_default_vrf`
    is enabled) so duplicate-IPv4 validation
    triggers in the same routing instance, and detach both `Loopback1` and
    `Loopback2` (if present) before deleting them in [Cleanup](#cleanup). *(On
    single-loopback-per-RI platforms, `Loopback1` binds to `GNMI-TEST-VRF`
    instead, as specified above.)*
*   **Explicit interface admin-enable (`interface_enabled`):** Per
    `proto/metadata.proto`, when enabled, explicitly set `config/enabled` =
    `true` on the interface, IPv4, and IPv6 containers.
*   **Omit IPv4 `enabled` leaf (`ipv4_missing_enabled`):** Per
    `proto/metadata.proto`, this deviation is the inverse — the device omits
    support for
    `/interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled`, so
    **suppress/omit** configuring that leaf even when `interface_enabled` is
    enabled.
*   **QoS queue ID (`qos_queue_requires_id`):** Apply in `gNMI-1.12.1` when the
    platform requires `/qos/queues/queue/config/queue-id`.
*   **Native-model origin (`gNMI-1.12.1`):** On platforms using a native-model
    origin deviation instead of `origin: "cli"` for QoS queue naming, delete the
    native-model entry during cleanup and apply the **Check A** exemption only
    when `origin: "cli"` `Get` is unavailable.

#### Pre-Flight Setup

Steps 1, 2, 4, and 5 apply to `gNMI-1.12.2`–`1.12.4` only so `gNMI-1.12.1` stays
independent (`gNMI-1.12.1` runs only step 3 — including its own baseline
**Check A** subject to the native-model-only exemption — and step 6).

1.  *(`gNMI-1.12.2`–`1.12.4`)* Read and save baseline `/system/state/boot-time`.
2.  *(`gNMI-1.12.2`–`1.12.4`)* Run **Check A**. Abort immediately if the
    baseline probe fails.
3.  *(`gNMI-1.12.1` only)* Run baseline **Check A** (subject to the
    native-model-only exemption) and abort immediately if the baseline probe
    fails; then read and save the baseline OpenConfig
    `/qos` **`config`** subtree (note if it was absent/empty) and baseline CLI
    queue names (if applicable) before making any changes.
4.  *(`gNMI-1.12.2`–`1.12.4`)* Remove any leftover `GNMI-TEST-*` ACLs, issuing
    one `origin: "cli"` `update` per ACL only if present (or ignoring "not
    found" errors so an absent ACL does not abort removal of others). Abort
    (**fail fast**) if deletion hits a transport or CLI liveness error
    (`UNAVAILABLE` or `DEADLINE_EXCEEDED`).
5.  *(`gNMI-1.12.2`–`1.12.4`)* Using context-bounded `ygnmi.Lookup` calls
    (`30 s` timeout, with `ygnmi.WithUseGet()` for `config` where required, and
    checking `ctx.Err() != nil` after each call):
    *   Check in both `config` and `state` whether `Loopback1` (only the
        dedicated non-zero subinterface on single-loopback platforms),
        `GNMI-TEST-VRF` (on single-loopback-per-RI platforms, or leaf-level
        `.../config/name` and `.../state/name`; guarded by `createdTestVRF` in
        `gNMI-1.12.2`), and `Loopback2` (on
        multi-loopback-per-RI platforms; dedicated non-zero subinterface only on
        single-loopback platforms) already exist.
    *   On single-loopback-per-RI platforms using the alternate `gNMI-1.12.4`
        Case A fault, check in **`config` only** whether `GNMI-TEST-ROLLBACK-FG`
        and `GNMI-TEST-NO-SUCH-QUEUE` already exist (matching `gNMI-1.12.1` step
        5; do not require `/qos/.../state/*`).
    *   If any checked object already exists with unrelated baseline
        configuration, **fail fast** with a precondition error rather than
        overwriting active baseline configuration.
6.  Register the corresponding [Cleanup](#cleanup) hook via `t.Cleanup()`
    (`gNMI-1.12.1` registers an independent `t.Cleanup()` running cleanup step 3
    and its own final **Check A**; `gNMI-1.12.2`–`1.12.4` share one
    `t.Cleanup()` running cleanup steps 1, 2, 4, and 5).

---

### gNMI-1.12.1 - QoS Mixed-Origin Replace (Existing)

Preserves the original `gNMI-1.12` test, where OpenConfig QoS references a
traffic class and queue named via CLI (or a native-model origin deviation). Skip
this subtest on platforms without a CLI/native-model-dependent QoS queue-naming
mapping.

*   **Active variant:** `/qos` subtree replace. The root-level replace variant
    from the original test remains **skipped** (`TODO`).

#### Steps

1.  Delete any leftover forwarding group **before** the queue (respecting the
    `output-queue` `leafref` to `/qos/queues/queue/config/name`):
    *   `/qos/forwarding-groups/forwarding-group[name=target-group-TEST]`
    *   `/qos/queues/queue[name=TEST]`

    Confirm both are absent in **`config` only** via context-bounded
    `ygnmi.Lookup` (`30 s`, using `ygnmi.WithUseGet()` where required, and
    checking `ctx.Err() != nil`), matching step 5 below.
2.  Retrieve the currently-running OpenConfig `/qos` `config` subtree (and CLI
    config, if applicable).
3.  Send a no-op `gNMI.Set` `replace` of the unmodified `/qos` `config` subtree
    and confirm `OK` (skip if baseline `/qos` was absent and the platform does
    not accept an empty `/qos` replace). *(Root-level no-op check is skipped.)*
4.  Mark `qosDirty = true` and send a single mixed-origin `SetRequest`
    containing:
    *   **OC `replace`** on `/qos` (the retrieved `/qos` modified to set
        `/qos/queues/queue[name=TEST]/config/name` = `TEST`,
        `/qos/forwarding-groups/forwarding-group[name=target-group-TEST]/config/name`
        = `target-group-TEST`, and
        `/qos/forwarding-groups/forwarding-group[name=target-group-TEST]/config/output-queue`
        = `TEST`; include `/qos/queues/queue/config/queue-id` (for example, `0`)
        when `qos_queue_requires_id` is enabled).
    *   **CLI `update`** naming traffic class `target-group-TEST` and queue
        `TEST` (or the equivalent native-model `update`).
5.  Verify `config` leaves via context-bounded `ygnmi.Lookup` (`30 s`, using
    `ygnmi.WithUseGet()` where required), matching the original `gNMI-1.12`
    contract (do not require `/qos/.../state/*` leaves for these unattached QoS
    objects): queue `TEST` has `config/name` = `TEST`, and forwarding group
    `target-group-TEST` has `config/name` = `target-group-TEST` and
    `config/output-queue` = `TEST`.
6.  Run **Check A** (subject to the `1.12.1` native-model-only exemption).
7.  **Self-cleanup:** Delete `target-group-TEST`, delete `TEST` (and any
    native-model queue entry), restore baseline CLI queue names **before** (or
    in the same mixed-origin `SetRequest` as) restoring the baseline `/qos`
    `config` snapshot from pre-flight step 3 (omit the snapshot `replace` if
    baseline `/qos` was absent/empty). Clear `qosDirty = false`.

Arista Example (original root-level illustration; `/qos` is used when active):

```textproto
SetRequest:
prefix:  {
  target:  "device-name"
}
replace:  {
  path:  {
    origin:  "openconfig"
  }
  val:  {
    json_ietf_val:  "{\n  full config omitted \n}"
  }
}
update:  {
  path:  {
    origin:  "cli"
  }
  val:  {
    ascii_val:  "qos traffic-class 0 name target-group-TEST\nqos tx-queue 0 name TEST"
  }
}
```

TODO: Support other vendor CLIs and place examples here.

#### Canonical OC

```json
{
  "qos": {
    "forwarding-groups": {
      "forwarding-group": [
        {
          "config": {
            "name": "target-group-TEST",
            "output-queue": "TEST"
          },
          "name": "target-group-TEST"
        }
      ]
    },
    "queues": {
      "queue": [
        {
          "config": {
            "name": "TEST"
          },
          "name": "TEST"
        }
      ]
    }
  }
}
```

#### Pass/Fail Criteria

*   **Pass:** No-op and mixed-origin `/qos` `SetRequest`s return `OK`, all QoS
    `config` leaves match, **Check A** passes, and `/qos` is restored.
*   **Fail:** Any RPC fails, any leaf is missing/mismatched, **Check A** fails,
    or `/qos` cleanup fails.

---

### gNMI-1.12.2 - Dual-Stack Mixed-Origin Push (Multiple CLI Updates)

Skip `gNMI-1.12.2`–`1.12.4` on platforms that do not support `origin: "cli"` ACL
configuration. Verifies that one `SetRequest` can combine an OpenConfig
`replace` with **two separate** `origin: "cli"` `update` operations (IPv4 and
IPv6 ACLs) and that re-pushing the same request is idempotent. **Keeps
`Loopback1` (plus `GNMI-TEST-VRF` when used) and both ACLs in place for
`gNMI-1.12.3`–`1.12.4`.**

#### Steps

1.  Mark `createdLoopback1 = true` (and `createdTestVRF = true` on
    single-loopback-per-RI platforms) — since pre-flight step 5 confirmed they
    were absent — and send one atomic `SetRequest` containing:
    *   **OC `replace`** on `/interfaces/interface[name=Loopback1]` (or the
        dedicated subinterface path on single-loopback platforms) matching the
        Canonical OC below (`/interfaces/interface/config/name`, `config/type`,
        `subinterface[index=0]/config/index`, IPv4 `config/ip` &
        `config/prefix-length`, IPv6 `config/ip` & `config/prefix-length`).
    *   **OC `update` (network-instance binding, when required):**
        *   On single-loopback-per-RI platforms, create
            `/network-instances/network-instance[name=GNMI-TEST-VRF]`
            (`config/name` = `GNMI-TEST-VRF`, `config/type` =
            `openconfig-network-instance-types:L3VRF`) and bind `Loopback1`'s
            dedicated subinterface (setting `config/id` formatted as
            `<intf>.<subintf>` when `interface_ref_interface_id_format` is
            enabled, `config/interface`, and `config/subinterface`) in this
            **same** `SetRequest`.
        *   Otherwise, when `explicit_interface_in_default_vrf` is enabled,
            assign `Loopback1` to the platform default network instance (using
            `<intf>.<subintf>` ID format, which applies for both
            `explicit_interface_in_default_vrf` and
            `interface_ref_interface_id_format`).
    *   **CLI `update` #1:** Create `GNMI-TEST-LOOPBACK-V4` (base seq `10`,
        `20`).
    *   **CLI `update` #2:** Create `GNMI-TEST-LOOPBACK-V6` (base seq `10`,
        `20`).
2.  Verify `gNMI.Set` returns `OK` (`30 s`).
3.  Run **Check A**, **Check B** (including `config` and `state` IPv4/IPv6
    leaves), and **Check C** on `GNMI-TEST-LOOPBACK-V4` and
    `GNMI-TEST-LOOPBACK-V6` (confirm base seq `10` and `20`).
4.  **Idempotent repeat:** Re-send the identical `SetRequest` (with the same seq
    `10` and `20` lines) once, verify `OK`, and repeat step 3.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "name": "Loopback1",
          "type": "iana-if-type:softwareLoopback"
        },
        "name": "Loopback1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "203.0.113.1",
                        "prefix-length": 32
                      },
                      "ip": "203.0.113.1"
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8:ff::1",
                        "prefix-length": 128
                      },
                      "ip": "2001:db8:ff::1"
                    }
                  ]
                }
              }
            }
          ]
        }
      }
    ]
  }
}
```

#### Pass/Fail Criteria

*   **Pass:** Both `SetRequest`s return `OK`, and **Checks A, B, and C** pass
    after each push.
*   **Fail:** Either `SetRequest` fails, any leaf or ACL entry is
    missing/mismatched, or **Check A** fails.

---

### gNMI-1.12.3 - Repeated Valid Mixed-Origin Push

Reuses `gNMI-1.12.2` state. Verifies that back-to-back mixed-origin commits do
not leak CLI parser resources or degrade CLI operational or config paths. Each
iteration adds a new comment sequence number so the DUT commits a real diff.

#### Steps

For **`i = 1..15`** (no reload; fail-fast on **Check A** or liveness error):

1.  Send one `SetRequest`: `Loopback1` OC `replace` (identical to
    `gNMI-1.12.2`) + CLI `update` #1 adding seq `1000+i` comment
    `gnmi-1-12-iter-<i>` to `GNMI-TEST-LOOPBACK-V4` + CLI `update` #2 adding the
    same comment to `GNMI-TEST-LOOPBACK-V6`. Verify `OK`.
2.  Run **Check A**, then **Check B**, then **Check C** on both ACLs (confirm
    `gnmi-1-12-iter-<i>` and base seq `10`/`20` are present).
3.  Send a CLI-only `update` adding seq `10000+i` comment `gnmi-1-12-cli-<i>` to
    `GNMI-TEST-LOOPBACK-V4`, verify `OK`, and confirm `gnmi-1-12-cli-<i>` via
    **Check C** (confirms the CLI write path stays healthy).
4.  *(Optional, informational)* At `i = 1` and the final iteration (default
    `i = 15`), if exposed under
    `/system/processes/process` (keyed by `pid`), log `state/pid`, `state/name`,
    `state/start-time`, and `state/memory-usage` for the CLI parser process. Do
    not fail if omitted by the platform.

#### Pass/Fail Criteria

*   **Pass:** All 15 mixed-origin and 15 CLI-only RPCs return `OK`, and **Checks
    A, B, and C** pass on every iteration.
*   **Fail:** Any RPC fails, any expected state/comment is missing, or **Check
    A** fails.

---

### gNMI-1.12.4 - Atomic Rollback on Failure and Recovery

Reuses `gNMI-1.12.2`–`1.12.3` state. Validates gNMI Section 3.4.1 transaction
atomicity and parser-session cleanup on commit/validation failure without
touching global configuration.

Accepted rejection codes for Cases A and B: `INVALID_ARGUMENT`,
`FAILED_PRECONDITION`, or `ABORTED` *(or `INTERNAL` **only** when the typed
`proto/metadata.proto` deviation `gnmi_set_mixed_origin_internal_error` is
enabled and the message contains the platform's structured config-rejection
marker with no disconnect or parser-unavailable indicator; see
[Platform Deviations and Compatibility](#platform-deviations-and-compatibility))*.
Fail on `OK`, `UNKNOWN`, any liveness/auth error, or any unaccepted code (no
ad-hoc flag override).

#### Case A — OC Commit Failure (`i = 1..10`, fail-fast)

1.  **Send** one `SetRequest` containing:
    *   **OC `replace` (fault):** On platforms allowing two loopbacks in the
        default routing instance, configure schema-valid `Loopback2`
        (`iana-if-type:softwareLoopback`, subinterface `0`, IPv4 only; or the
        dedicated subinterface on single-loopback platforms) with duplicate IPv4
        `203.0.113.1/32` *(hits the commit engine, unlike early syntax errors
        such as `/33`; use `203.0.113.0/24` on platforms that accept duplicate
        `/32` loopbacks — see
        [Platform Deviations and Compatibility](#platform-deviations-and-compatibility))*,
        plus the OC `update` assigning `Loopback2` to the platform default
        network instance when `explicit_interface_in_default_vrf` is enabled.
        On single-loopback-per-RI platforms, instead send the required
        alternate OC `replace` on
        `/qos/forwarding-groups/forwarding-group[name=GNMI-TEST-ROLLBACK-FG]`
        with `config/name` = `GNMI-TEST-ROLLBACK-FG` and nonexistent
        `config/output-queue` = `GNMI-TEST-NO-SUCH-QUEUE`.
    *   **CLI `update` #1 (valid, must roll back):** Create
        `GNMI-TEST-ROLLBACK-V4` (seq `10`: permit IPv4 `192.0.2.0/24` ->
        `203.0.113.1/32`, all IPv4 protocols).
    *   **CLI `update` #2 (valid, must roll back):** Add seq `20000+i` comment
        `canary-rb-a-<i>` to `GNMI-TEST-LOOPBACK-V6`.
2.  **Expect:** Accepted rejection code (not `OK`, `UNKNOWN`, or liveness/auth
    error).
3.  **Verify:**
    *   Run **Check A** immediately.
    *   Confirm the Case A OC fault object is absent using separate
        context-bounded `ygnmi.Lookup` calls (`30 s` timeout, with
        `ygnmi.WithUseGet()` for `config` where required, and checking
        `ctx.Err() != nil` after each call; do not batch an absent key with
        `Loopback1`, as a target may return `NOT_FOUND` for the whole batch):
        check `Loopback2` (dedicated subinterface only on single-loopback
        platforms, plus its default network-instance binding when
        `explicit_interface_in_default_vrf` is enabled) in both `config` and
        `state`, or check `GNMI-TEST-ROLLBACK-FG` in **`config` only** when
        using the alternate fault (matching `gNMI-1.12.1` step 5).
    *   Run **Check B** (`ONCE`).
    *   Run **Check C** on `GNMI-TEST-ROLLBACK-V4` (absent) and
        `GNMI-TEST-LOOPBACK-V6` (`canary-rb-a-<i>` absent, base seq `10`/`20`
        intact).

#### Case B — CLI Syntax Failure (`i = 1..10`, fail-fast)

1.  **Send** one `SetRequest` containing:
    *   **OC `replace` (valid, must roll back):** Change `Loopback1` single IPv4
        to `198.51.100.1/32` (avoids secondary-IP limits; keep IPv6
        `2001:db8:ff::1/128`).
    *   **CLI `update` #1 (valid, staged first, must roll back):** Add seq
        `30000+i` comment `canary-rb-b-<i>` to `GNMI-TEST-LOOPBACK-V6`.
    *   **CLI `update` #2 (fault):** Add a syntactically invalid ACL entry (for
        example, `60000 invalid-keyword-gnmi-test`) inside
        `GNMI-TEST-LOOPBACK-V4`.
2.  **Expect:** Accepted rejection code (not `OK`, `UNKNOWN`, or liveness/auth
    error).
3.  **Verify:**
    *   Run **Check A** immediately.
    *   Confirm `198.51.100.1` is absent from `Loopback1` using separate
        leaf-level context-bounded `ygnmi.Lookup` calls (`30 s` timeout, with
        `ygnmi.WithUseGet()` for `config` where required, and checking
        `ctx.Err() != nil`) on
        `/interfaces/interface[name=Loopback1]/subinterfaces/subinterface[index=0]/ipv4/addresses/address[ip=198.51.100.1]/config/ip`
        and `.../state/ip` (using the dedicated subinterface on single-loopback
        platforms; avoid querying the `address/state` container alone, as some
        targets emit a default/zero-valued stub without `ip` for a missing keyed
        address under an existing interface), then run **Check B** (`ONCE`,
        `203.0.113.1/32` and `2001:db8:ff::1/128` intact).
    *   Run **Check C** on `GNMI-TEST-LOOPBACK-V4` (invalid line absent, base
        seq `10`/`20` intact) and `GNMI-TEST-LOOPBACK-V6` (`canary-rb-b-<i>`
        absent, base seq `10`/`20` intact).

#### Case C — Post-Failure Recovery (1 run)

1.  Send 1 valid mixed-origin `SetRequest`: `Loopback1` OC `replace` (identical
    to `gNMI-1.12.2`) + **two separate** CLI `update`s adding seq `50000`
    comment `post-negative-ok` to `GNMI-TEST-LOOPBACK-V4` and
    `GNMI-TEST-LOOPBACK-V6`. Expect `OK`.
2.  Send 1 valid CLI-only `update` adding seq `50001` comment
    `post-negative-cli-ok` to `GNMI-TEST-LOOPBACK-V4`. Expect `OK`.
3.  Run **Check A** (including `BindingDUT().DialCLI(ctx)` when available),
    **Check B**, and **Check C** (confirm `post-negative-ok` on both ACLs,
    `post-negative-cli-ok` on `GNMI-TEST-LOOPBACK-V4`, and base seq `10`/`20`
    intact).
4.  Confirm `/system/state/boot-time` equals the pre-flight baseline.

#### Pass/Fail Criteria

*   **Pass:** All 20 invalid RPCs fail with an accepted rejection code and zero
    partial state persists; Case C RPCs return `OK` and apply cleanly; **Checks
    A, B, and C** pass; and `/system/state/boot-time` is unchanged.
*   **Fail:** Any invalid RPC returns `OK`, `UNKNOWN`, a liveness/auth error,
    or any unaccepted gRPC status code; any canary object/IP/comment persists;
    base ACL entries or prior `Loopback1` state change; Case C fails; **Check
    A, B, or C** fails; or `/system/state/boot-time` changed.

---

### Cleanup

Runs unconditionally via `t.Cleanup()` even on early failure. Use non-fatal
logging (`t.Errorf` / `t.Logf`) and exclusively context-bounded, non-fatal
helpers derived from `context.Background()` with per-call timeouts —
`ygnmi.Lookup` (with `ygnmi.WithUseGet()` for `config` where required, and
checking `ctx.Err() != nil` after each call), `ygnmi.Delete`, `ygnmi.Watch`, raw
`gNMI.Set` / `gNMI.Get`, the reused `dut.RawAPIs().BindingDUT().DialGNMI(ctx)`
client (re-dialing only if `nil` or disconnected), and
`dut.RawAPIs().BindingDUT().DialCLI(ctx)`. Do **not** call `gnmi.LookupConfig`,
`gnmi.Delete`, `dut.CLI()`, or `dut.RawAPIs().CLI(t)` inside cleanup (they lack
context timeouts and call `t.Fatalf`), so one failed or slow step never hangs
or skips remaining restorations. If step 1 ACL deletion returns gRPC
`UNAVAILABLE` (DUT transport unreachable), skip remaining OpenConfig/CLI
cleanup RPCs and run a single bounded final **Check A**; if `origin: "cli"` ACL
deletion returns `DEADLINE_EXCEEDED` (CLI parser unresponsive while OpenConfig
may still respond), stop remaining ACL deletes and still attempt bounded
(`30 s`) OpenConfig loopback/VRF/forwarding-group detach and delete before the
final **Check A**. (In step 4, stop remaining **Check C** queries on a liveness
error.) Do **not** reboot the DUT or kill system daemons.

Steps 1, 2, 4, and 5 apply to `gNMI-1.12.2`–`1.12.4` only so `gNMI-1.12.1` stays
independent; `gNMI-1.12.1` runs only step 3 plus its own final **Check A**
(subject to the native-model-only exemption).

1.  *(`gNMI-1.12.2`–`1.12.4`)* Delete `GNMI-TEST-LOOPBACK-V4`,
    `GNMI-TEST-LOOPBACK-V6`, and `GNMI-TEST-ROLLBACK-V4` using one bounded
    (`30 s`) `origin: "cli"` `update` per ACL (only if present, or ignoring "not
    found" errors).
2.  *(`gNMI-1.12.2`–`1.12.4`)* Using bounded (`30 s`) `ygnmi.Delete` or raw
    `gNMI.Set` `Delete` (ignoring gRPC `NOT_FOUND` if already absent):
    *   On single-loopback-per-RI platforms, if `createdTestVRF` or
        `createdLoopback1` is `true`, delete
        `/network-instances/network-instance[name=GNMI-TEST-VRF]` (only if
        `createdTestVRF` is `true`) **and** `Loopback1`'s dedicated subinterface
        (only if `createdLoopback1` is `true`) **atomically in one
        `SetRequest`** — do **not** detach the subinterface first, because
        detaching drops it back into the default routing instance and fails
        commit-check. Also delete `GNMI-TEST-ROLLBACK-FG` in a separate bounded
        request (if present, ignoring `NOT_FOUND`).
    *   Otherwise, if `explicit_interface_in_default_vrf` is enabled, detach
        `Loopback2` (if used and present) and `Loopback1` (only if
        `createdLoopback1` is `true`) from the platform default network
        instance, then delete `Loopback2` (if used and present) and `Loopback1`
        only if `createdLoopback1` is `true` (only the dedicated subinterface on
        single-loopback platforms).
3.  *(`gNMI-1.12.1` only)* If `qosDirty` is `true`, run `gNMI-1.12.1`
    self-cleanup (step 7) using bounded (`30 s`) `ygnmi.Delete` / raw `gNMI.Set`
    calls. Always finish with `gNMI-1.12.1`'s own final **Check A** (subject to
    the native-model-only exemption).
4.  *(`gNMI-1.12.2`–`1.12.4`)* Confirm absence of `Loopback1` (only if
    `createdLoopback1` is `true`, scoped to the dedicated subinterface on
    single-loopback platforms and the parent interface on multi-loopback
    platforms), `GNMI-TEST-VRF` (only if `createdTestVRF` is `true`, or
    leaf-level `.../config/name` and `.../state/name`), and
    `Loopback2` (when used) in `state` via separate bounded `ygnmi.Watch`
    (`60 s`) checks and in `config` via separate bounded `ygnmi.Lookup` (`30 s`,
    with `ygnmi.WithUseGet()` where required, checking `ctx.Err() != nil`). When
    the alternate Case A fault was used, confirm absence of
    `GNMI-TEST-ROLLBACK-FG` in **`config` only** via a separate bounded
    `ygnmi.Lookup` (`30 s`, with `ygnmi.WithUseGet()` where required, checking
    `ctx.Err() != nil`). When `explicit_interface_in_default_vrf` is enabled,
    detachment from the platform default network instance (via
    `default_network_instance`, not hardcoded to `DEFAULT`) is handled in step
    2. Also confirm absence of all `GNMI-TEST-*` ACLs via **Check C**.
5.  *(`gNMI-1.12.2`–`1.12.4`)* Run a final **Check A** (including
    `BindingDUT().DialCLI(ctx)` when available) to confirm the DUT is returned
    healthy.

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC
paths used only for test setup, deviations, or optional diagnostics are not
listed as mandatory entries.

```yaml
paths:
  ## Config paths
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /qos/forwarding-groups/forwarding-group/config/name:
  /qos/forwarding-groups/forwarding-group/config/output-queue:
  /qos/queues/queue/config/name:

  ## State paths
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/prefix-length:
  /system/state/boot-time:

  ## Deviation paths (only when corresponding deviation is enabled):
  # /interfaces/interface/config/enabled
  # /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled  (omitted when ipv4_missing_enabled is enabled)
  # /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled
  # /network-instances/network-instance/config/name
  # /network-instances/network-instance/config/type
  # /network-instances/network-instance/state/name
  # /network-instances/network-instance/interfaces/interface/config/id
  # /network-instances/network-instance/interfaces/interface/config/interface
  # /network-instances/network-instance/interfaces/interface/config/subinterface
  # /qos/queues/queue/config/queue-id

  ## Optional / informational diagnostic paths (not mandatory):
  # /system/processes/process/state/memory-usage
  # /system/processes/process/state/name
  # /system/processes/process/state/pid
  # /system/processes/process/state/start-time

rpcs:
  gnmi:
    # OpenConfig ("openconfig") and native-model deviations also apply.
    gNMI.Get:
      origin: "cli"
    gNMI.Set:
      origin: "cli"
    gNMI.Subscribe:
```

## Required DUT platform

*   vRX - virtual router device (minimum DUT-type; also applies to FFF and MFF
    devices, as this is a control-plane-only test with no traffic or
    physical-layer requirements).
