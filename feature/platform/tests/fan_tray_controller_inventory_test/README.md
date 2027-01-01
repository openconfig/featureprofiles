# PLT-1.4: Fan Tray Controller Inventory Consistency

## Summary

Validate that the DUT reports only the `FAN_TRAY_CONTROLLER` components that
physically exist in its chassis.

In the OpenConfig platform model, every entry under `/components/component`
is a claim about the hardware of the DUT. An entry with
`/components/component/state/empty` set to `true` claims that a component
position exists but is not populated. If the DUT reports
`FAN_TRAY_CONTROLLER` entries for positions that do not exist, inventory and
health-monitoring systems count controller slots that are not there. A
healthy chassis then appears to have unpopulated slots, and no physical action
can clear the condition.

This test reads the component inventory of the DUT once and fails when any
`FAN_TRAY_CONTROLLER` component is reported as an empty position. The check
needs no platform-specific input, so the same procedure applies to every
platform: platforms without fan tray controllers report none, and platforms
with fan tray controllers report them populated.

Hardware inventory positions are static while the DUT is in steady state, so
a single gNMI `Subscribe` snapshot with mode `ONCE` is sufficient to evaluate
them. Streaming interval validation does not apply to this test.

The test is read-only. It performs no gNMI `Set` and changes no state on the
DUT.

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Parameters

The test has no command-line parameters.

| Parameter | Kind | Value | Description |
| :-------- | :--- | :---- | :---------- |
| `rpc_timeout` | Test constant (not a flag) | `300s` | Upper bound for the single gNMI `Subscribe` with mode `ONCE` for `/components/component[name=*]`, from the request until the `sync_response`. Large modular chassis can need more than two minutes to return the full inventory, so the bound leaves margin while staying far below the per-test run time. |

## Result strings

Every verdict reason and log line produced by the test is defined once here
and reused verbatim in the procedure and in the Pass and Fail criteria.

| ID | Result | Exact string |
| :- | :----- | :----------- |
| R1 | Failed | `FAN_TRAY_CONTROLLER positions reported as empty: {count} [{name}, ...]` |
| R2 | Failed | `component inventory not verified: {reason}` |
| R3 | Passed | `FAN_TRAY_CONTROLLER components: {count} reported, none empty` |
| L1 | Log | `FAN_TRAY_CONTROLLER component: {name} (empty={empty})` |
| L2 | Log | `FAN_TRAY components: populated {count} [{name}, ...], empty {count} [{name}, ...]` |
| L3 | Log | `noncompliant data not used by the verdict: {count} errors, first: {detail}` |

The `{reason}` in R2 is exactly one of the following, listed in the order in
which they are evaluated in Setup step 2:

*   `timeout after {rpc_timeout}`
*   `subscribe error: {err}`
*   `stream closed without sync_response`
*   `schema decode error at {path}: {err}`
*   `no components returned`
*   `no component reports state/type`

In R1, L1 and L2, `{name}` is the value of
`/components/component/state/name`, or the list key `name` of the component
when the DUT does not report the `state/name` leaf. In L1, `{empty}` is
`true` or `false` as reported by the DUT, or `false (absent)` when the DUT
does not report the leaf, so that a reported `false` can be distinguished
from the default value.

R1 lists every `FAN_TRAY_CONTROLLER` component reported as empty and is a
single line.

In L3, `{count}` is the number of noncompliant items that do not affect the
verdict and `{detail}` is the path and error of the first one. These include
vendor extensions outside the OpenConfig schema and `state/type` values that
are not defined in the model on components other than
`FAN_TRAY_CONTROLLER` (Setup step 2). L3 is expected on all platforms. It is
informational only and never changes the verdict.

## Procedure

### Test environment setup

The setup steps run in the order below. The first step that produces a
verdict ends the test with that verdict.

*   Setup step 1 - Read the component inventory.
    *   The DUT is booted, has completed initialization, and is reachable via
        gNMI. No configuration is pushed to the DUT.
    *   Issue exactly one gNMI `Subscribe` RPC with a `SubscriptionList` of
        mode `ONCE`, bounded by `rpc_timeout`:
        *   path: `/components/component[name=*]` (wildcard list key, so every
            component is returned)
        *   origin: `openconfig`
        *   encoding: `PROTO`
    *   A subscription with mode `ONCE` returns the current state followed by
        a `sync_response`, after which the DUT closes the RPC. The snapshot is
        complete only when the `sync_response` has been received; data
        received before a stream that closes without it is not evaluated.
        This is the read mode used by the gNMI-1.4 inventory test on every
        platform. Some platforms accept gNMI `Get` only with `type: CONFIG`,
        so `Get` with `type: STATE` is not used.
    *   No `STREAM` or `POLL` subscription is opened and no further RPC is
        issued, so every check below evaluates the same snapshot.
*   Setup step 2 - Check that the snapshot can be evaluated. Evaluate the
    conditions in the order below and report PLT-1.4.1 as Failed with R2 and
    the reason of the first condition that matches:
    *   The `sync_response` is not received within `rpc_timeout`, including
        a `DEADLINE_EXCEEDED` status: `timeout after {rpc_timeout}`. This is
        checked before any other error so that a timeout is never reported
        as a generic error.
    *   The `Subscribe` RPC returns any other error, including `NOT_FOUND`:
        `subscribe error: {err}`.
    *   The DUT closes the stream without sending a `sync_response`:
        `stream closed without sync_response`. A truncated snapshot is never
        evaluated.
    *   A leaf used by the verdict, `/components/component/state/name`,
        `/components/component/state/type` or
        `/components/component/state/empty`, cannot be decoded against the
        OpenConfig schema in one of the following cases:
        `schema decode error at {path}: {err}`.
        *   Wire-type error, on any component: the gNMI value has the wrong
            type for the leaf. `state/name` and `state/type` must be string
            values and `state/empty` must be a boolean value.
        *   `FAN_TRAY_CONTROLLER` error: any of the three leaves of a component
            whose `state/type` is `FAN_TRAY_CONTROLLER` cannot be decoded, or
            a `state/type` value that names `FAN_TRAY_CONTROLLER`, with or
            without the module prefix, cannot be decoded.
    *   Other noncompliant data does not affect the verdict and is logged
        with L3. This includes a `state/type` value that is not defined in
        the model on a component other than `FAN_TRAY_CONTROLLER`, and leaves
        outside the OpenConfig schema that the DUT also reports. Decoding
        comes before the checks below because they need the decoded
        components.
    *   The decoded response contains no components:
        `no components returned`.
    *   No component in the decoded response reports
        `/components/component/state/type`:
        `no component reports state/type`. Without any `type` leaf, the
        selection below would find 0 components and could pass without
        checking anything.

### PLT-1.4.1 - Fan tray controller empty positions

This subtest checks that the DUT reports no `FAN_TRAY_CONTROLLER` component
as an empty position. It runs only when the setup produced no verdict.

*   Step 1 - Select the `FAN_TRAY_CONTROLLER` components.
    *   From the inventory snapshot, select every component whose
        `/components/component/state/type` is the identity
        `FAN_TRAY_CONTROLLER` from module `openconfig-platform-types`. Match
        the value with or without the module prefix, that is both
        `openconfig-platform-types:FAN_TRAY_CONTROLLER` and
        `FAN_TRAY_CONTROLLER`.
    *   Keep populated and empty components together. An empty entry claims
        that a controller position exists but is not populated, which is the
        condition checked in Step 3. Populated components are logged for
        context and do not change the verdict.
    *   For each selected component, log L1 with its name and
        `/components/component/state/empty`. The name is
        `/components/component/state/name`, or the list key `name` when the
        DUT does not report the `state/name` leaf. An absent `empty` leaf is
        treated as its default value, `false`, and logged as `false (absent)`.
    *   Components that do not report `/components/component/state/type` are
        not selected.
    *   On a DUT with more than one chassis, select components across all
        chassis.

*   Step 2 - Log the fan tray population for context.
    *   Select every component whose `/components/component/state/type` is
        the identity `FAN_TRAY` from module `openconfig-platform-types`, with
        or without the module prefix.
    *   Log L2 with the populated components (`empty` is `false` or absent)
        and the empty components. This step is informational only and does
        not affect the verdict.

*   Step 3 - Evaluate the selected components.
    *   If any selected component reports `/components/component/state/empty`
        as `true`, report the subtest as Failed with R1, listing every such
        component. An absent `empty` leaf is not an empty position.
    *   Otherwise, report the subtest as Passed with R3, where `{count}` is
        the number of components selected in Step 1.

#### Pass and Fail criteria

| Condition | Result |
| :-------- | :----- |
| `sync_response` not received within `rpc_timeout` | Failed with R2 `timeout after {rpc_timeout}` |
| `Subscribe` RPC returns any other error, including `NOT_FOUND` | Failed with R2 `subscribe error: {err}` |
| Stream closes without `sync_response` | Failed with R2 `stream closed without sync_response` |
| Wire-type error on a verdict leaf (`state/name`, `state/type` or `state/empty`) of any component, or a decode error on a verdict leaf of a `FAN_TRAY_CONTROLLER` component | Failed with R2 `schema decode error at {path}: {err}` |
| `state/type` value not defined in the model on a component other than `FAN_TRAY_CONTROLLER` | Logged with L3; no effect on the verdict |
| Decoded response contains no components | Failed with R2 `no components returned` |
| No component reports `/components/component/state/type` | Failed with R2 `no component reports state/type` |
| Any `FAN_TRAY_CONTROLLER` component reports `state/empty` as `true` | Failed with R1 |
| No `FAN_TRAY_CONTROLLER` component reports `state/empty` as `true`, including when none is reported | Passed with R3 |

Examples, using illustrative component names `fan-ctl-0` to `fan-ctl-2`. Each
result string below is a single line; long lines are wrapped here only for
readability:

*   The platform has no fan tray controllers and the DUT reports 3
    `FAN_TRAY_CONTROLLER` components with `empty` set to `true`: Failed with
    R1:

    ```text
    FAN_TRAY_CONTROLLER positions reported as empty: 3 [fan-ctl-0, fan-ctl-1,
    fan-ctl-2]
    ```

*   The platform has 2 fan tray controllers and the DUT reports both with
    `empty` set to `false`: Passed with R3:

    ```text
    FAN_TRAY_CONTROLLER components: 2 reported, none empty
    ```

*   The DUT reports no `FAN_TRAY_CONTROLLER` components: Passed with R3:

    ```text
    FAN_TRAY_CONTROLLER components: 0 reported, none empty
    ```

*   The DUT reports components but none of them reports
    `/components/component/state/type`: Failed with R2:

    ```text
    component inventory not verified: no component reports state/type
    ```

### Cleanup

*   The test issues at most one gNMI `Subscribe` request with mode `ONCE` and
    makes no configuration or operational changes to the DUT, so there is no
    state to restore. The DUT is left exactly as it was before the test.
*   This holds for every outcome, including Passed, Failed, a setup
    failure, an `rpc_timeout` expiry, or a test run that is aborted at any
    point. No step modifies the DUT, so stopping at any step cannot leave the
    DUT in a partially changed state.
*   Non-mutation guarantees that the test implementation must keep:
    *   No gNMI `Set` (replace, update, or delete) on any path.
    *   No gNOI operation, including reboot, file, or component operations.
    *   No interface, protocol, or hardware component state change.
    *   No CLI or vendor-native configuration commands.
    *   No gNMI `Subscribe` in `STREAM` or `POLL` mode; only the single `ONCE`
        subscription of Setup step 1.
    *   Every gNMI request is bounded by `rpc_timeout`, so the test never holds
        an open session on the DUT after it ends.

## Canonical OC

This test pushes no configuration to the DUT, so the Canonical OC is empty.

```json
{}
```

## OpenConfig Path and RPC Coverage

The following YAML defines the OC paths intended to be covered by this test.

```yaml
paths:
  /components/component/state/name:
    platform_type: ["FAN_TRAY", "FAN_TRAY_CONTROLLER"]
  /components/component/state/type:
    platform_type: ["FAN_TRAY", "FAN_TRAY_CONTROLLER"]
  /components/component/state/empty:
    platform_type: ["FAN_TRAY", "FAN_TRAY_CONTROLLER"]

rpcs:
  gnmi:
    gNMI.Subscribe:
      once: true
```

## Required DUT platform

*   FFF - A fixed form factor device. This is the minimum; modular form
    factor (MFF) devices are also supported.

The check runs without any parameter. Run the test on a fully populated
chassis: a fan tray controller position that physically exists but has no
controller installed is also reported as empty and fails R1.
