# PLT-1.2: Parent component validation test

## Summary

Validate that the parent components of an entity is correct before and after reboot

- Verify parent component of an interface is a Switch Chip
- Verify that the DUT streams the `parent` leaf of every `PORT` component over
  gNMI `ON_CHANGE` in steady state, across interface and transceiver state
  changes, and after a full chassis reboot (PLT-1.2.2 to PLT-1.2.5).
- [TODO]: Add parent component verification for other hardware entities

### Why PORT parent telemetry matters

A network controller maps each interface to a forwarding chip by following this
chain, which it learns through a gNMI `ON_CHANGE` subscription:

```text
/interfaces/interface[name=<interface>]/state/hardware-port       -> <PORT>
/components/component[name=<PORT>]/state/parent                   -> <INTEGRATED_CIRCUIT>
/components/component[name=<INTEGRATED_CIRCUIT>]/integrated-circuit/state/node-id
```

*   If the DUT does not stream the `parent` leaf of a `PORT` component, the
    controller cannot map the interface to a chip and treats the port as not
    present, even though the link is operationally up on the DUT.
*   One known cause is a DUT that generates `PORT` component `ON_CHANGE`
    notifications from transceiver insertion events. During boot, a transceiver
    event can be processed before the `PORT` component is fully initialized,
    and the `PORT` update is never sent.
*   The issue can affect an arbitrary subset of ports, including ports on the
    same integrated circuit as ports that are reported correctly. For this
    reason PLT-1.2.2 to PLT-1.2.5 validate every `PORT` component in the
    chassis, not only the ports in the testbed binding.

### Subtest overview

| Subtest | Action on the DUT | What is validated | Disruptive |
|---|---|---|---|
| PLT-1.2.1 | None | The parent of DUT port1 and DUT port2 is a switch chip | No |
| PLT-1.2.2 | None | Baseline recorded; every `PORT` parent is streamed in steady state | No |
| PLT-1.2.3 | DUT port1 admin flap and transceiver power cycle | `PORT` parents are never deleted or changed | DUT port1 only |
| PLT-1.2.4 | gNOI reboot of a non-existent component | Request is rejected; nothing reboots; telemetry is intact | No |
| PLT-1.2.5 | gNOI COLD reboot of the whole chassis | Every `PORT` parent is streamed again on a new subscription | Yes |

PLT-1.2.2 to PLT-1.2.5 run in order and share the baseline and subscription
created in PLT-1.2.2.

## Testbed type

*   https://github.com/openconfig/featureprofiles/blob/main/topologies/dut_2links.testbed

## Procedure

* Use DUT port-1 and DUT port-2. No ATE is used.

### PLT-1.2.1 - Validate parent component of an interface:

* Validate that the parent component reported for DUT port1 and port2 is a
  switch chip
* Post-reboot re-validation of DUT port1 and DUT port2 is performed by the
  bound port chain check in PLT-1.2.5.

### Setup for PLT-1.2.2 to PLT-1.2.5

#### Ports and configuration

*   Use DUT `port1` and DUT `port2` from the testbed binding, referred to below
    as DUT port1 and DUT port2. The ATE is not used by these subtests. DUT
    port1 and DUT port2 may be operationally down. When PLT-1.2.3 Step 1 or
    Step 2 runs, it therefore waits for the administrative or transceiver
    state change, and waits for `oper-status` changes only when the baseline
    `oper-status` was `UP`.
*   Interface and component names are resolved at runtime from the testbed
    binding and from telemetry. No naming format is assumed.
*   No DUT configuration is required before PLT-1.2.2 starts. Only PLT-1.2.3
    changes configuration, and it restores `config/enabled` to its baseline
    configuration in its cleanup.
*   Every wait watches a named telemetry leaf (gNMI `Subscribe` or
    `gnmi.Watch`) up to the timeout given in the step, and stops as soon as
    the expected value is observed. No fixed sleep is used, other than a
    retry back-off of up to 30 seconds while the DUT does not accept gNMI
    requests during the PLT-1.2.5 reboot.
*   "gNMI `Get`" below means a one-time read of the given paths (for example
    ondatra `gnmi.Get`, which sends gNMI `Subscribe` with mode `ONCE`).
*   Each gNMI and gNOI request is bounded by 2 minutes. A healthy run takes
    about 5 to 10 minutes; if every wait runs to its limit, the subtests take
    up to about 2 hours, mostly in PLT-1.2.5.

#### Definitions

*   **Baseline `PORT` list:** every `PORT` component whose
    `/components/component/state/parent` in PLT-1.2.2 Step 1 is a component of
    type `INTEGRATED_CIRCUIT`, with that parent value. `PORT` components with
    another parent, or none, are not forwarding ports and are not included.
*   **PLT-1.2 subscription:** the `ON_CHANGE` subscription opened in PLT-1.2.2
    Step 3. PLT-1.2.3 and PLT-1.2.4 observe it, and it is closed in PLT-1.2.5
    Step 2.
*   **Post-reboot subscription:** a new subscription with the same request,
    opened in PLT-1.2.5 Step 3.
*   **Full path:** the notification `prefix` joined with the update or
    `delete` path.
    All comparisons use the full path, so the prefix format chosen by the DUT
    does not matter.

#### Common checks

The subtests refer to these checks by name.

**PORT parent check:** applies to every `PORT` component in the baseline `PORT`
list.

| Leaf | Pass condition |
|---|---|
| `/components/component/state/parent` | Every received value equals the baseline value, and no `delete` is received for the leaf or for any of its ancestors (for example the whole `PORT` component) |

**Bound port chain check:** applies to DUT port1 and DUT port2. Values are
compared with the PLT-1.2.2 Step 1 baseline.

| Leaf | Expected value | Checked when |
|---|---|---|
| `/interfaces/interface/state/hardware-port` | Baseline `PORT` component | Always |
| `/components/component/state/parent` of that `PORT` | Baseline `INTEGRATED_CIRCUIT` component | Always |
| `/components/component/integrated-circuit/state/node-id` of that `INTEGRATED_CIRCUIT` | Baseline `node-id` | A `node-id` was recorded |
| `/interfaces/interface/state/oper-status` | `UP` | The baseline value was `UP` |

### PLT-1.2.2 - Validate ON_CHANGE PORT parent telemetry in steady state

Record the baseline and prove that the DUT streams `PORT` component telemetry
before any disruption. If this subtest fails, a failure in PLT-1.2.5 cannot be
attributed to the reboot.

#### Step 1 - Record the baseline

*   For DUT port1 and DUT port2, use gNMI `Get` to record:
    *   `/interfaces/interface/state/hardware-port`, which is the `PORT`
        component name.
    *   `/components/component/state/parent` of that `PORT` component, which is
        the `INTEGRATED_CIRCUIT` component name.
    *   `/components/component/integrated-circuit/state/node-id` of that
        `INTEGRATED_CIRCUIT` component, if present.
    *   `/interfaces/interface/state/admin-status` and
        `/interfaces/interface/state/oper-status`.
*   For DUT port1, also record its transceiver and that transceiver's state:
    *   The transceiver is `/interfaces/interface/state/transceiver`. If it is
        not reported, use the `TRANSCEIVER` component whose
        `/components/component/state/parent` is the `PORT` component of DUT
        port1 and whose `/components/component/state/empty` is `false`. An
        absent `empty` leaf is treated as its default value, `false`.
    *   `/components/component/transceiver/state/enabled` of that transceiver,
        fetched with an explicit gNMI `Get`, unless the DUT cannot set
        `/components/component/transceiver/config/enabled` (PLT-1.2.3 Step 2
        is then skipped), and if present.
*   Use one wildcard gNMI `Get` on `/components/component` (the whole
    component subtree) and one on `/interfaces/interface` to record the
    chassis-wide baseline, including the DUT port1 and DUT port2 values above.
    Do not issue one `Get` per component.
    *   Build the baseline `PORT` list from `/components/component/state/type`
        and `/components/component/state/parent`: `PORT` components whose
        parent is a component of type `INTEGRATED_CIRCUIT`.
    *   For each `CONTROLLER_CARD` component, record
        `/components/component/state/redundant-role`,
        `/components/component/state/oper-status`,
        `/components/component/state/switchover-ready`, and
        `/components/component/state/boot-time`. If `boot-time` is not
        reported, record the deprecated
        `/components/component/state/last-reboot-time` instead.
*   Record `/system/state/boot-time`.

#### Step 2 - Log scale information

Log the following values. They are warnings only and do not fail the test.

| Value | Warn if |
|---|---|
| Number of `LINECARD` components | Less than 2 |
| Number of baseline `PORT` components with a populated transceiver, which is a `TRANSCEIVER` component whose `/components/component/state/parent` is the `PORT` and whose `/components/component/state/empty` is `false` or not reported | Less than 16 |
| Highest number of baseline `PORT` components that share one `INTEGRATED_CIRCUIT` parent | Less than 2 |

#### Step 3 - Open the PLT-1.2 subscription

*   Send one gNMI `SubscribeRequest` with these values:
    *   `subscribe.mode`: `STREAM`
    *   `subscribe.encoding`: `PROTO`
    *   `subscribe.updates_only`: `false`
    *   `subscribe.prefix.origin`: `openconfig`
    *   `subscribe.prefix.target`: the DUT name
    *   One `subscription` entry with `mode`: `ON_CHANGE` for each of these
        paths, with wildcards for all list keys:
        *   `/components/component/state/type`
        *   `/components/component/state/parent`
        *   `/components/component/state/oper-status`
        *   `/components/component/state/redundant-role`
        *   `/components/component/integrated-circuit/state/node-id`
        *   `/interfaces/interface/state/hardware-port`
        *   `/interfaces/interface/state/oper-status`
*   Wait up to 5 minutes for the `sync_response`.

#### Step 4 - Validate the steady-state telemetry

Using only the notifications received before the `sync_response`:

*   Every `PORT` component in the baseline `PORT` list has a
    `/components/component/state/parent` value.
*   The PORT parent check passes.
*   The bound port chain check passes.

#### Pass/Fail criteria

*   **Pass:** All Step 4 validations pass.
*   **Fail:** The baseline `PORT` list is empty; DUT port1 or DUT port2 has no
    `hardware-port`, or its `PORT` component is not in the baseline `PORT`
    list; `/system/state/boot-time` is not reported; no `sync_response` is
    received within 5 minutes; or any Step 4 validation fails.

#### Cleanup

*   No configuration is changed.
*   Keep the PLT-1.2 subscription open for PLT-1.2.3 to PLT-1.2.5.

### PLT-1.2.3 - Validate PORT parent is preserved across interface and transceiver state changes

A `PORT` component and its `parent` do not depend on the operational state of
the interface or the transceiver. Change both on DUT port1 while observing the
PLT-1.2 subscription, and verify that no `PORT` parent is deleted or changed.

#### Step 1 - Flap the interface admin state

*   If the baseline `admin-status` of DUT port1 is not `UP`, log it and skip
    this step, so that the port is left in its original state.
*   Set `/interfaces/interface/config/enabled` of DUT port1 to `false` with
    gNMI `Set` `UPDATE` of that leaf alone. If the DUT rejects it, because
    some devices reject an interface config without its mandatory `type`,
    repeat the update with `/interfaces/interface/config/name` and
    `/interfaces/interface/config/type` (`ethernetCsmacd`) included, and use
    that form for every later `Set` of this leaf.
*   Wait up to 2 minutes for `/interfaces/interface/state/admin-status` of DUT
    port1 to be `DOWN`. If the baseline `oper-status` of DUT port1 was `UP`,
    also wait up to 2 minutes for `/interfaces/interface/state/oper-status` to
    be `DOWN`.
*   Restore `/interfaces/interface/config/enabled` of DUT port1 to its baseline
    configuration, as described in Cleanup.
*   Wait up to 2 minutes for `admin-status` to be `UP`. If the baseline
    `oper-status` of DUT port1 was `UP`, also wait up to 2 minutes for it to
    be `UP`.

#### Step 2 - Power cycle the transceiver

*   Use the transceiver of DUT port1 recorded in PLT-1.2.2 Step 1. If there is
    none, log it and skip this step.
*   If the DUT cannot set `/components/component/transceiver/config/enabled`,
    log it and skip this step.
*   If `/components/component/transceiver/state/enabled` of the transceiver
    was `false` in the PLT-1.2.2 baseline, log it and skip this step, so that
    the transceiver is left in its original state.
*   If `/components/component/transceiver/state/enabled` was not recorded in
    the baseline and the baseline `oper-status` of DUT port1 was not `UP`, log
    it and skip this step, because the transceiver change cannot be observed.
*   Set `/components/component/transceiver/config/enabled` of the transceiver
    to `false` with gNMI `Set` `UPDATE` of that leaf alone. If the DUT rejects
    it, repeat the update with `/components/component/config/name` included,
    and use that form for every later `Set` of this leaf.
*   If `/components/component/transceiver/state/enabled` was recorded in the
    baseline, wait up to 2 minutes for it to be `false` or no longer reported,
    because some devices remove the transceiver state while the transceiver is
    disabled. If the baseline `oper-status` of DUT port1 was `UP`, also wait
    up to 2 minutes for `/interfaces/interface/state/oper-status` to be any
    value other than `UP`, for example `DOWN` or `LOWER_LAYER_DOWN`.
*   Restore `/components/component/transceiver/config/enabled` to its baseline
    configuration, as described in Cleanup.
*   If `/components/component/transceiver/state/enabled` was recorded in the
    baseline, wait up to 2 minutes for it to be `true`. If the baseline
    `oper-status` of DUT port1 was `UP`, also wait up to 2 minutes for it to
    be `UP`.

#### Step 3 - Validate the PORT parent telemetry

*   The PORT parent check passes on the PLT-1.2 subscription for all
    notifications received during Steps 1 and 2.
*   A gNMI `Get` of `/interfaces/interface/state/hardware-port` of DUT port1
    and of `/components/component/state/parent` of its `PORT` component returns
    the baseline values.

#### Pass/Fail criteria

*   **Pass:** All Step 3 validations pass.
*   **Fail:** A `PORT` parent is deleted or changes value; the `Get` in Step 3
    returns a different or missing value; DUT port1 or its transceiver does
    not reach an expected state within 2 minutes; a required gNMI `Set` is
    rejected; or the PLT-1.2 subscription ends.

#### Cleanup

*   Before Step 1 or Step 2 changes it, record the baseline configuration of
    `/interfaces/interface/config/enabled` of DUT port1 or
    `/components/component/transceiver/config/enabled` of its transceiver. If
    it cannot be read, restoring it means setting it to `true`.
*   Restoring a leaf to its baseline configuration means: if the leaf was
    configured, set it to its baseline value; otherwise delete the leaf and
    wait up to 2 minutes for the DUT to report the interface or transceiver
    enabled again (`admin-status` `UP` for the interface;
    `transceiver/state/enabled` `true`, or the interface `oper-status` `UP` if
    that leaf is not reported, for the transceiver). If the delete fails or the
    DUT does not report it enabled again, set the leaf to `true`.
*   If Step 1 had to include `/interfaces/interface/config/name` and
    `/interfaces/interface/config/type`, they are left in place after
    restoring `enabled`: `config/name` is the list key and `config/type` is
    mandatory in YANG.
*   Once a gNMI `Set` of a leaf to `false` succeeds, the leaf is restored to its
    baseline configuration regardless of the result: by Step 1 or Step 2
    itself, or, if the test ends before the step restores it, by a cleanup
    action. If that cleanup fails, report it and set the leaf to `true`.
*   Steps 1 and 2 run only when the interface or transceiver is enabled in the
    baseline, or, for Step 2, when `transceiver/state/enabled` is not reported
    and DUT port1 is `UP`. Nothing is changed when a step is skipped or when
    the `Set` to `false` fails.

### PLT-1.2.4 - Validate that a reboot request for a non-existent component is rejected

Verify that an invalid reboot request is rejected without restarting any
component or disrupting the `PORT` component telemetry.

#### Step 1 - Send an invalid reboot request

*   Issue a gNOI `System.Reboot` RPC with these values:
    *   `method`: `COLD`
    *   `delay`: `0`
    *   `message`: `PLT-1.2.4 invalid subcomponent reboot`
    *   `subcomponents`: one path with `origin` `openconfig` and elements
        `components`, `component[name=PLT-1.2.4-NONEXISTENT-COMPONENT]`.
        Devices that only accept the component name as the subcomponent path
        receive that form instead.

#### Step 2 - Validate the result

*   The RPC returns gRPC status code `INVALID_ARGUMENT` or `NOT_FOUND`.
*   gNMI `Get` of `/system/state/boot-time`, and of the
    `/components/component/state/boot-time` (or `last-reboot-time`) recorded
    for every `CONTROLLER_CARD` component, returns the PLT-1.2.2 baseline
    values.
*   The PLT-1.2 subscription is still open, and the PORT parent check passes
    for the notifications received since Step 1.

#### Pass/Fail criteria

*   **Pass:** All Step 2 validations pass.
*   **Fail:** The RPC succeeds or returns another status code, any boot time
    changes, or the PLT-1.2 subscription closes or fails the PORT parent check.

#### Cleanup

*   No configuration is changed.

### PLT-1.2.5 - Validate ON_CHANGE PORT parent telemetry after a full chassis reboot

Reboot the whole chassis and verify that every `PORT` parent in the baseline
`PORT` list is streamed again on a new subscription. A full chassis reboot
re-initializes every controller card, linecard, transceiver and `PORT`
component, so the boot-time ordering of transceiver and `PORT` events is
exercised on every platform, including fixed form factor devices.

Only leaves present in the PLT-1.2.2 baseline are required after the reboot,
which keeps the validation vendor-neutral. For example, a management `PORT`
without a `parent`, or an `INTEGRATED_CIRCUIT` without a `node-id`, is not
expected to report it after the reboot either.

#### Step 1 - Reboot the whole chassis

*   Issue a gNOI `System.Reboot` RPC with these values:
    *   `method`: `COLD`
    *   `delay`: `0`
    *   `message`: `PLT-1.2.5 full chassis reboot`
    *   `subcomponents`: not set (the whole chassis)
    *   `force`: `true`, because some devices reject a `COLD` chassis reboot
        over gNOI without it
*   The device may reset the gNOI connection, or stop responding, before it
    replies. A response with gRPC status code `UNAVAILABLE` or
    `DEADLINE_EXCEEDED` (after 2 minutes) is therefore accepted; Step 2
    verifies that the reboot occurred.

#### Step 2 - Confirm the restart

All waits in this step share one 30 minute budget that starts when the reboot
RPC is sent, which allows for modular chassis. The waits must tolerate gNMI
disconnects while the device reboots.

*   Wait for the DUT to accept gNMI requests by watching
    `/system/state/current-datetime`.
*   Verify the reboot: wait for `/system/state/boot-time` to be newer than its
    baseline value. This is the authoritative signal that the chassis
    rebooted.
*   Close the PLT-1.2 subscription and ignore any notification it received
    after the reboot RPC. Log whether it reported termination. This is
    diagnostic only and not a pass criterion: the subscription only receives
    data, so without gRPC keepalives a client may not detect that the device
    rebooted.

#### Step 3 - Open the post-reboot subscription

*   Open a new gNMI connection to the DUT, because cached connections from
    before the reboot are no longer valid.
*   Send a new `SubscribeRequest` identical to the PLT-1.2 subscription on that
    connection.
*   Wait up to 5 minutes for the `sync_response`.
*   Collect notifications from the initial synchronization and later updates
    for up to 15 minutes from the time the request was sent. Stop early only
    when all of these have reached their expected values, not merely been
    received (for example, the initial synchronization may report DUT port1
    `oper-status` `DOWN` while the port is still coming up):
    *   A `/components/component/state/parent` value for every `PORT`
        component in the baseline `PORT` list.
    *   The bound port chain check passes, including `oper-status` `UP` for a
        port whose baseline `oper-status` was `UP`.
    *   Controller card recovery, as defined in Cleanup.

#### Step 4 - Validate the PORT parent telemetry

*   Every `PORT` component in the baseline `PORT` list has a
    `/components/component/state/parent` value on the post-reboot
    subscription.
*   The PORT parent check passes on the post-reboot subscription.
*   For the `PORT` components without a `parent` after 15 minutes, use one
    wildcard gNMI `Get` on `/components/component` to classify each failure:

    | Result for the `PORT` | Reported failure |
    |---|---|
    | `parent` present, subscription still open | Parent present in the data tree, but the `ON_CHANGE` update was not streamed |
    | `parent` present, subscription ended | Parent present in the data tree; the post-reboot subscription ended before it was received |
    | No `parent` | Parent missing after reboot |
    | The `Get` fails | Parent not streamed; classification unavailable |

*   Log the `PORT` components without a `parent`, grouped by their baseline
    `INTEGRATED_CIRCUIT` parent.

#### Step 5 - Validate the bound port chain

*   The bound port chain check passes on the post-reboot subscription.

#### Pass/Fail criteria

*   **Pass:** `/system/state/boot-time` advances within 30 minutes of the
    reboot RPC, all Step 4 and Step 5 validations pass, and the Cleanup
    checks pass.
*   **Fail:** Any of the following:
    *   The reboot RPC returns a gRPC status code other than `OK`,
        `UNAVAILABLE` or `DEADLINE_EXCEEDED`.
    *   The DUT does not accept gNMI requests, or `/system/state/boot-time`
        does not advance, within 30 minutes of the reboot RPC.
    *   The new gNMI connection cannot be opened within 2 minutes, no
        `sync_response` is received on the post-reboot subscription within
        5 minutes, or that subscription ends before the collection completes.
    *   Any baseline `PORT` component does not stream a `parent`, even if gNMI
        `Get` returns it.
    *   The PORT parent check or the bound port chain check fails.
    *   Controller card recovery is not observed within the Cleanup wait.
    *   A `CONTROLLER_CARD` reported `switchover-ready` `true` in the baseline,
        and after the reboot not exactly one `CONTROLLER_CARD` reports
        `PRIMARY`, or that card does not report `switchover-ready` `true`
        within 30 minutes.

#### Cleanup

*   No configuration is changed.
*   Controller card recovery is observed on the post-reboot subscription in
    parallel with Steps 3 to 5. Recovery means every `CONTROLLER_CARD`
    component that was `ACTIVE` in the baseline reports
    `/components/component/state/oper-status` as `ACTIVE`, and, if a
    `CONTROLLER_CARD` reported `/components/component/state/redundant-role`
    `PRIMARY` in the baseline, exactly one `CONTROLLER_CARD` reports `PRIMARY`,
    and, if one reported `SECONDARY` in the baseline, exactly one reports
    `SECONDARY`. Devices without `CONTROLLER_CARD` components skip this check.
*   If recovery is not observed when Step 5 completes, keep watching the
    post-reboot subscription for up to 5 more minutes. If that subscription
    has ended, or the test ends before Step 5 completes once
    `/system/state/boot-time` has advanced, use gNMI instead, with a 5 minute
    timeout and tolerating disconnects: watch `oper-status` of the
    baseline-`ACTIVE` cards, then watch
    `/components/component/state/redundant-role` of the `CONTROLLER_CARD`
    components until the `PRIMARY` and `SECONDARY` counts above are met. This
    cleanup runs regardless of the result.
*   If a `CONTROLLER_CARD` reported `/components/component/state/switchover-ready`
    `true` in the baseline, wait up to 30 minutes, which allows for modular
    chassis, for the `CONTROLLER_CARD` that reports `redundant-role` `PRIMARY`
    after the reboot (taken from the recovery check) to report
    `switchover-ready` `true`. Roles can swap after a cold reboot, so the card
    is selected after the reboot, not from the baseline. If not exactly one
    card reports `PRIMARY`, report it and skip the wait. This wait uses a
    separate gNMI watch that tolerates disconnects, and runs regardless of the
    result once `/system/state/boot-time` has advanced, so that the next test
    starts with a redundant system that is ready for switchover.
*   Close the post-reboot subscription.

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths and RPC intended to be covered by this test.

```yaml
paths:
  ## State paths
  /components/component/state/parent:
    platform_type: ["PORT", "TRANSCEIVER"]
  /components/component/state/type:
    platform_type: ["CONTROLLER_CARD", "INTEGRATED_CIRCUIT", "LINECARD", "PORT", "TRANSCEIVER"]
  /components/component/state/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/state/empty:
    platform_type: ["TRANSCEIVER"]
  /components/component/state/oper-status:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/state/redundant-role:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/state/switchover-ready:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/state/boot-time:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/state/last-reboot-time:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/transceiver/state/enabled:
    platform_type: ["TRANSCEIVER"]
  /interfaces/interface/state/hardware-port:
  /interfaces/interface/state/transceiver:
  /interfaces/interface/state/admin-status:
  /interfaces/interface/state/oper-status:
  /system/state/boot-time:
  /system/state/current-datetime:
  ## Config paths
  /components/component/config/name:
    platform_type: ["TRANSCEIVER"]
  /components/component/transceiver/config/enabled:
    platform_type: ["TRANSCEIVER"]
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
  gnoi:
    system.System.Reboot:
```

#### Canonical OC
```json
{
  "components": {
    "component": [
      {
        "config": {
          "name": "Ethernet-1/1-Port"
        },
        "name": "Ethernet-1/1-Port",
        "state": {
          "parent": "SwitchChip1/0"
        }
      },
      {
        "config": {
          "name": "SwitchChip1/0"
        },
        "name": "SwitchChip1/0"
      }
    ]
  },
  "interfaces": {
    "interface": [
      {
        "config": {
          "name": "ethernet-1/1"
        },
        "name": "ethernet-1/1",
        "state": {
          "hardware-port": "Ethernet-1/1-Port"
        }
      }
    ]
  }
}
```

## Minimum DUT Platform Requirement

- FFF
- PLT-1.2.5 runs on all form factors; on modular devices the full chassis
  reboot takes the longest, up to the 30 minute budget in Step 2.
