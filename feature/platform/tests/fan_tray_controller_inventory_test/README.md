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
with fan tray controllers report them populated. Optionally, the exact total
number of `FAN_TRAY_CONTROLLER` components can also be checked by setting a
test parameter.

Hardware inventory positions are static while the DUT is in steady state, so
a single gNMI `Subscribe` snapshot with mode `ONCE` is sufficient to evaluate
them. Streaming
interval validation does not apply to this test.

The test is read-only. It performs no gNMI `Set` and changes no state on the
DUT.

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Parameters

| Parameter | Kind | Default | Description |
| :-------- | :--- | :------ | :---------- |
| `arg_num_fan_tray_controllers` | Command-line flag defined by this test (optional) | `-1` | Optional exact total number of components of type `FAN_TRAY_CONTROLLER` on the DUT, populated and empty combined. The default `-1` means that the exact count is not checked; the check for empty `FAN_TRAY_CONTROLLER` positions always runs and needs no parameter. A value of `0` or more also requires the total count to equal this value. Any value less than `-1` is invalid, and PLT-1.4.1 is reported as Failed without issuing any RPC. |
| `rpc_timeout` | Test constant (not a flag) | `180s` | Upper bound for the single gNMI `Subscribe` with mode `ONCE` for `/components/component`, from the request until the final `sync_response`. Large modular chassis can need more than a minute to return the full inventory, so the bound leaves margin while staying far below the per-test run time. |

## Result strings

Every log line and verdict reason used by the test is defined once here and
reused verbatim in the procedure and in the Pass and Fail criteria.

| ID | Result | Exact string |
| :- | :----- | :----------- |
| R1 | Failed | `FAN_TRAY_CONTROLLER positions reported as empty: {count} [{name}, ...]` |
| R2 | Failed | `invalid arg_num_fan_tray_controllers {value}: must be -1 or >= 0` |
| R3 | Failed | `component inventory not verified: {reason}` |
| R4 | Passed | `FAN_TRAY_CONTROLLER components: got {got}, want {want}` |
| R5 | Passed | `FAN_TRAY_CONTROLLER components: got 0, want 0 (no FAN_TRAY_CONTROLLER components reported)` |
| R6 | Failed | `FAN_TRAY_CONTROLLER components: got {got} [{name} (empty={empty}), ...], want {want}` |
| R7 | Passed | `FAN_TRAY_CONTROLLER components: {got} reported, none empty (exact count not checked)` |
| L1 | Log | `FAN_TRAY_CONTROLLER component: {name} (empty={empty})` |
| L2 | Log | `components without type: {count} [{name}, ...]` |
| L3 | Log | `FAN_TRAY components: populated {count} [{name}, ...], empty {count} [{name}, ...]` |
| L4 | Log | `noncompliant data not used by the verdict: {count} errors, first: {detail}` |

The `{reason}` in R3 is exactly one of the following, listed in the order in
which they are evaluated in Setup step 3:

*   `timeout after {rpc_timeout}`
*   `get error: {err}`
*   `schema decode error at {path}: {err}`
*   `no components returned`
*   `no component reports state/type`

In R1, R6 and L1 to L3, `{name}` is the value of
`/components/component/state/name`, or the list key `name` of the component
when the DUT does not report the `state/name` leaf. In R6 and L1, `{empty}`
is `true` or `false` as reported by the DUT, or `false (absent)` when the DUT
does not report the leaf, so that a reported `false` can be distinguished
from the default value.

R1 lists every `FAN_TRAY_CONTROLLER` component reported as empty. R1 and R6
are single lines. When `got` is `0` and `want` is greater than `0`, the
component list is printed as `[]`, which is intentional and shows that no
`FAN_TRAY_CONTROLLER` component was reported.

In L4, `{count}` is the number of noncompliant items that do not affect the
verdict and `{detail}` is the path and error of the first one.

In L2, `{count}` is the number of components without `state/type`; at most
the first 20 names are listed, followed by `, ...` when the list is
truncated.

L4 is expected on all platforms, because devices also report vendor
extensions that are outside the OpenConfig schema. It is informational only
and never changes the verdict.

## Procedure

### Test environment setup

The setup steps run in the order below. The first step that produces a
verdict ends the test with that verdict.

*   Setup step 1 - Validate the parameter before contacting the DUT.
    *   If `arg_num_fan_tray_controllers` is less than `-1`, report PLT-1.4.1
        as Failed with R2. No RPC is issued to the DUT.
    *   Otherwise, continue with Setup step 2. With the default `-1`, the
        exact count is not checked in PLT-1.4.1 Step 3; the check for empty
        positions always runs.
*   Setup step 2 - Read the component inventory.
    *   The DUT is booted, has completed initialization, and is reachable via
        gNMI. No configuration is pushed to the DUT.
    *   Issue exactly one gNMI `Subscribe` RPC with a `SubscriptionList` of
        mode `ONCE`, bounded by `rpc_timeout`:
        *   path: `/components/component` (no list key, so every component is
            returned)
        *   origin: `openconfig`
        *   encoding: `PROTO`
    *   A subscription with mode `ONCE` returns the current state followed by
        a `sync_response`, after which the DUT closes the RPC. It is the read
        mode used by the gNMI-1.4 inventory test on every platform. Some
        platforms accept gNMI `Get` only with `type: CONFIG`, so `Get` with
        `type: STATE` is not used. A request that returns `NOT_FOUND` for the
        path is treated as a response with no components.
    *   No `STREAM` or `POLL` subscription is opened and no further RPC is
        issued, so every check below evaluates the same snapshot.
*   Setup step 3 - Check that the snapshot can be evaluated. Evaluate the
    conditions in the order below and report PLT-1.4.1 as Failed with R3 and
    the reason of the first condition that matches:
    *   The request does not complete within `rpc_timeout`, including a
        `DEADLINE_EXCEEDED` status: `timeout after {rpc_timeout}`. This is
        checked before any other error so that a timeout is never reported
        as a generic error.
    *   The request returns any other error, other than `NOT_FOUND`, which is
        handled as described in Setup step 2: `get error: {err}`.
    *   A leaf used by the verdict, `/components/component/state/name`,
        `/components/component/state/type` or
        `/components/component/state/empty`, cannot be decoded against the
        OpenConfig schema, for example because it carries a value that is not
        defined in the model: `schema decode error at {path}: {err}`. Other
        noncompliant data, such as leaves outside the OpenConfig schema that
        the DUT also reports, does not affect the verdict and is logged with
        L4. Decoding comes
        before the checks below because they need the decoded components.
    *   The decoded response contains no components:
        `no components returned`.
    *   No component in the decoded response reports
        `/components/component/state/type`:
        `no component reports state/type`. Without any `type` leaf, the
        selection below would find 0 components and could pass without
        checking anything.

### PLT-1.4.1 - Fan tray controller empty positions

This subtest checks that the DUT reports no `FAN_TRAY_CONTROLLER` component
as an empty position, and, when `arg_num_fan_tray_controllers` is `0` or
more, that the total number of `FAN_TRAY_CONTROLLER` components equals it. It
runs only when the setup produced no verdict.

*   Step 1 - Select the `FAN_TRAY_CONTROLLER` components.
    *   From the inventory snapshot, select every component whose
        `/components/component/state/type` is the identity
        `FAN_TRAY_CONTROLLER` from module `openconfig-platform-types`. Match
        the value with or without the module prefix, that is both
        `openconfig-platform-types:FAN_TRAY_CONTROLLER` and
        `FAN_TRAY_CONTROLLER`.
    *   Keep populated and empty components together. An empty entry claims
        that a controller position exists but is not populated, which is the
        condition checked in Step 3. Populated components are kept so that the
        optional exact count also detects a platform reporting controllers it
        does not have.
    *   For each selected component, log L1 with its name and
        `/components/component/state/empty`. The name is
        `/components/component/state/name`, or the list key `name` when the
        DUT does not report the `state/name` leaf. An absent `empty` leaf is
        treated as its default value, `false`, and logged as `false (absent)`.
    *   Components that do not report `/components/component/state/type` are
        excluded from the count and listed with L2. They do not change the
        verdict.
    *   On a DUT with more than one chassis, count components across all
        chassis. When set, `arg_num_fan_tray_controllers` is the total for the
        DUT.

*   Step 2 - Log the fan tray population for context.
    *   Select every component whose `/components/component/state/type` is
        the identity `FAN_TRAY` from module `openconfig-platform-types`, with
        or without the module prefix.
    *   Log L3 with the populated components (`empty` is `false` or absent)
        and the empty components. This step is informational only and does
        not affect the verdict.

*   Step 3 - Evaluate the selected components, in the order below.
    *   If any selected component reports `/components/component/state/empty`
        as `true`, report the subtest as Failed with R1, listing every such
        component. An absent `empty` leaf is not an empty position. This
        check always runs and needs no parameter.
    *   Let `got` be the number of components selected in Step 1 and `want` be
        `arg_num_fan_tray_controllers`.
    *   If `want` is `-1` (default), report the subtest as Passed with R7.
    *   If `got` equals `want` and is greater than `0`, report the subtest as
        Passed with R4.
    *   If `got` and `want` are both `0`, report the subtest as Passed with
        R5.
    *   If `got` differs from `want`, report the subtest as Failed with R6,
        listing every selected component.

#### Pass and Fail criteria

| Condition | Result |
| :-------- | :----- |
| `arg_num_fan_tray_controllers` is less than `-1` | Failed with R2; no RPC issued |
| Setup request does not complete within `rpc_timeout` | Failed with R3 `timeout after {rpc_timeout}` |
| Setup request returns any other error, other than `NOT_FOUND` | Failed with R3 `get error: {err}` |
| A leaf used by the verdict (`state/name`, `state/type` or `state/empty`) cannot be decoded against the OpenConfig schema | Failed with R3 `schema decode error at {path}: {err}` |
| Decoded response contains no components | Failed with R3 `no components returned` |
| No component reports `/components/component/state/type` | Failed with R3 `no component reports state/type` |
| Any `FAN_TRAY_CONTROLLER` component reports `state/empty` as `true` | Failed with R1 |
| No empty `FAN_TRAY_CONTROLLER` component and `arg_num_fan_tray_controllers` is `-1` (default) | Passed with R7 |
| No empty `FAN_TRAY_CONTROLLER` component and the number of `FAN_TRAY_CONTROLLER` components equals `arg_num_fan_tray_controllers`, which is greater than `0` | Passed with R4 |
| No `FAN_TRAY_CONTROLLER` components reported and `arg_num_fan_tray_controllers` is `0` | Passed with R5 |
| No empty `FAN_TRAY_CONTROLLER` component and the number of `FAN_TRAY_CONTROLLER` components differs from `arg_num_fan_tray_controllers` (`0` or more) | Failed with R6 |

Examples, using illustrative component names `fan-ctl-0` to `fan-ctl-2`. Each
result string below is a single line; long lines are wrapped here only for
readability:

*   The platform has no fan tray controllers and the DUT reports 3
    `FAN_TRAY_CONTROLLER` components with `empty` set to `true` (no parameter
    set): Failed with R1:

    ```text
    FAN_TRAY_CONTROLLER positions reported as empty: 3 [fan-ctl-0, fan-ctl-1,
    fan-ctl-2]
    ```

*   The platform has 2 fan tray controllers and the DUT reports both with
    `empty` set to `false` (no parameter set): Passed with R7:

    ```text
    FAN_TRAY_CONTROLLER components: 2 reported, none empty (exact count not
    checked)
    ```

*   The DUT reports no `FAN_TRAY_CONTROLLER` components (no parameter set):
    Passed with R7:

    ```text
    FAN_TRAY_CONTROLLER components: 0 reported, none empty (exact count not
    checked)
    ```

*   `arg_num_fan_tray_controllers` is `0` and the DUT reports 3
    `FAN_TRAY_CONTROLLER` components with `empty` set to `false`: Failed with
    R6:

    ```text
    FAN_TRAY_CONTROLLER components: got 3 [fan-ctl-0 (empty=false),
    fan-ctl-1 (empty=false), fan-ctl-2 (empty=false)], want 0
    ```

*   `arg_num_fan_tray_controllers` is `0` and the DUT reports no
    `FAN_TRAY_CONTROLLER` components: Passed with R5:

    ```text
    FAN_TRAY_CONTROLLER components: got 0, want 0 (no FAN_TRAY_CONTROLLER
    components reported)
    ```

*   `arg_num_fan_tray_controllers` is `2` and the DUT reports none: Failed
    with R6:

    ```text
    FAN_TRAY_CONTROLLER components: got 0 [], want 2
    ```

*   The DUT reports components but none of them reports
    `/components/component/state/type`: Failed with R3:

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
        subscription of Setup step 2.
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

*   MFF - A modular form factor device containing fan trays and, where the
    platform has them, fan tray controllers.
*   FFF - A fixed form factor device.
*   vRX - A virtual device.

On every platform type, the check for empty `FAN_TRAY_CONTROLLER` positions
runs without any parameter. `arg_num_fan_tray_controllers` is needed only to
also check the exact total count.
