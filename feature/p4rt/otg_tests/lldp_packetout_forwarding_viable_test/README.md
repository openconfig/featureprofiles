# P4RT-7.3: LLDP: PacketOut on forwarding-viable=false ports

## Summary

Verify that a DUT continues to transmit LLDP frames sent by a P4RT controller
(P4RT `PacketOut` targeting a specific egress port) on a port whose
`/interfaces/interface/config/forwarding-viable` is set to `false` (a "drain"
of the port), on a singleton port and on an aggregate member port, both while
the port is drained and after `forwarding-viable` is restored to `true`.

The expected behavior is defined by the `forwarding-viable` leaf in
`openconfig-if-sdn-ext.yang`:

* Rule 1: aggregate `min-links` is evaluated on `oper-status` and is not
  affected by `forwarding-viable`.
* Rule 2: L2 protocols such as LLDP must be processed normally on transmit on
  ports with `forwarding-viable=false`.

A DUT that stops transmitting controller-generated LLDP on a drained port
causes the LLDP adjacency to time out on the peer, which in turn blocks the
undrain workflow of the link. This test detects that failure deterministically
on a single DUT with an ATE.

## Testbed type

* [`TESTBED_DUT_ATE_2LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)

Two links cover the two port types under test: DUT port-1 is a singleton
port, and DUT port-2 is the member of a one-member LACP aggregate.

## Topology

```text
                     +---------------------------+
 ATE port-1 ---------| DUT port-1 (singleton)    |  IPv4 192.0.2.1/30
                     |                           |
 ATE port-2 ---------| DUT port-2 -- lag1 (LACP) |  IPv4 192.0.2.5/30
                     +---------------------------+
                                 |
                       P4RT controller (test)
```

## Parameters

All waits are bounded. No fixed sleeps are used; every wait is a gNMI
`Subscribe`/`Watch` with a deadline, an ATE counter poll bounded by a
deadline, or a P4RT stream read bounded by a deadline. The sum of worst-case
waits (about 15 minutes) is below `test_deadline`.

| Parameter | Value | Meaning |
| :--- | :--- | :--- |
| `test_deadline` | 30 min | Overall test budget. A step that cannot start or complete within the remaining budget is `FAIL (budget)`. |
| `cleanup_budget` | 10 min | Time reserved after `test_deadline` for Cleanup. `test_deadline` + `cleanup_budget` must be lower than the test runner timeout, so that cleanup always completes. |
| `cleanup_retries` | 3 | Maximum attempts for each cleanup action (backoff 5 s, 10 s, 20 s), all within `cleanup_budget`. |
| `dut_reachability_timeout` | 120 s | Maximum wait for the DUT gNMI and P4RT services to answer before a cleanup action is retried. |
| `rpc_timeout` | 30 s | Context timeout for every gNMI `Get`/`Set`, every P4RT unary RPC (`Write`, `SetForwardingPipelineConfig`) and every P4RT server-streaming `Read` (the stream must reach its end within the timeout). |
| `fv_state_timeout` | 60 s | Maximum wait for `/interfaces/interface/state/forwarding-viable` to match the configured value. |
| `oper_state_timeout` | 120 s | Maximum wait for interface/aggregate `oper-status`, LACP member state, `/lldp/state/enabled` and the removal of `lag1` in Cleanup. |
| `p4rt_device_id` | 1 | P4RT device ID configured on the integrated circuit(s) hosting DUT port-1 and port-2. |
| `p4rt_election_id` | high 0, low chosen at run time | Election ID of the primary P4RT controller. The low value is chosen at run time (for example, derived from the current time) so that it is higher than any election ID left on the DUT by an earlier session. |
| `p4rt_port_id` | port-1 = 1001, port-2 = 1002 | Values of `/interfaces/interface/config/id`, used as P4RT `egress_port` metadata. The values are outside the range of aggregate interface numbers, so an ID that a DUT assigns automatically to `lag1` (for example its aggregate number) cannot be equal to them. |
| `packetout_count` (N) | 50 | Number of LLDP `PacketOut` messages sent per send step. |
| `packetout_pacing` | 10 messages/s | Controller send rate (each send step takes 5 s). |
| `packet_rx_wait` | 30 s | Maximum wait, after the last message of a send step, for the target ATE port receive counter to show at least as many frames as were sent. The same bound applies to the capture arming frame. |
| `capture_drain_margin` | 5 s | Time the capture stays open after the target ATE port receive counter shows at least as many frames as were sent, so that frames still in flight are captured. Observed as a bounded ATE counter poll, not a sleep. |
| `lldp_rx_tolerance` | 0 | Number of LLDP frames allowed to be missing per send step. Default is 0: all N frames must be received. |
| `lacp_fast_timeout` | 3 s | LACP short timeout (3 x the `FAST` 1 s period). STEP L4 observes the drained member for at least this long. |

## Verdict rules

These rules apply to every step and every subtest.

* Each step is logged as `P4RT-7.3.<x> STEP <id>: PASS|FAIL|NOT RUN - <reason>`.
* LLDP frames are counted for pass/fail only from ATE port captures, by
  matching every captured frame on EtherType `0x88cc`, destination MAC
  `01:80:c2:00:00:0e`, the controller source MAC `00:aa:00:aa:00:aa` and the
  Port ID TLV tag `p4rt73-<step>-<seq>`. Generic port receive counters are
  never used for pass/fail counting, because LACP and other control frames
  would hide missing frames. Each send step uses its own capture window, and
  the captures are configured before the ATE configuration is pushed. A
  capture window is started before the first `PacketOut` of the step. It is
  stopped when the target ATE port receive counter has increased by at least
  the number of messages sent in the step and a further
  `capture_drain_margin` has elapsed (so that frames still in flight are
  captured), or when `packet_rx_wait` expires. The port receive counter is
  used only to trigger `StopCapture`; the captured frames are read
  (`GetCapture`) only after the capture is stopped, and only the captured
  frames decide the verdict.
* Capture arming: after the capture window is started, the controller sends
  one arming LLDP `PacketOut` (Port ID `p4rt73arm-<step>`, never counted) and
  waits, bounded by `packet_rx_wait`, until the target ATE port receive
  counter shows it; then the N frames of the step are sent.
* If the target ATE port capture holds no frame of any kind while the target
  ATE port receive counter rose by at least the number of messages sent, the
  step is `FAIL (ATE capture empty)`, with the counter values, so that an ATE
  capture problem is not reported as frames missing on the wire. It is never
  reported as `PASS`.
* Every PacketOut send step captures on both ATE port-1 and ATE port-2. A
  send step passes only if:
  * the target ATE port received all N unique sequence numbers of the step
    (at most `lldp_rx_tolerance` missing);
  * no sequence number was received more than once (otherwise
    `FAIL (duplicates)`);
  * no frame tagged with a different step was received;
  * the other ATE port received zero frames of the step (otherwise
    `FAIL (wrong egress port)`);
  * no P4RT stream termination was observed.
* After every `forwarding-viable` change,
  `/interfaces/interface/state/forwarding-viable` must equal the configured
  value within `fv_state_timeout`. A value of `false` must always be reported
  explicitly; a missing or `true` value when `false` was configured is `FAIL`.
  When `true` is expected, a missing value is accepted only on a DUT that uses
  the existing `missing_value_for_defaults` deviation (the leaf is omitted when
  it equals its default `true`); otherwise a missing value is `FAIL`. The same
  rule applies to `/lldp/state/enabled` when its expected value is the
  default `true`.
* Any error on gNMI `Set`, P4RT `Write`, P4RT `SetForwardingPipelineConfig`,
  arbitration or aggregate configuration is `FAIL`. Only `OK` is accepted. A
  P4RT stream that terminates, or a call that does not complete within its
  timeout, is `FAIL`.
* If a baseline step fails, that step is `FAIL` and the remaining steps of the
  same subtest are logged as `NOT RUN`; the subtest fails.
* Partial execution (for example "k of N messages sent") is `FAIL` with the
  count.
* A step that cannot start or complete within the remaining `test_deadline`
  is `FAIL (budget)`.
* A failed step does not skip later independent steps. The undrain step
  always runs.
* Transmit direction is always judged from what the ATE receives; DUT-side
  LLDP transmit counters are never a pass criterion. For diagnosis only, each
  send step logs the change of the DUT egress port
  `/interfaces/interface/state/counters/out-pkts` and of the target ATE port
  receive counter during the step, so that a DUT that does not transmit can
  be told apart from an ATE that does not capture.
* A subtest passes only if all of its steps are `PASS`. Any other outcome
  makes the subtest fail; no outcome is reported as skipped, so a skip can
  never hide a real defect.
* Platform differences in setup are handled only with existing deviations. No
  deviation may skip or relax a verification step.

## Procedure

### Test environment setup

* Connect DUT port-1 to ATE port-1 and DUT port-2 to ATE port-2.
* Port and object names used in this README:

  | README name | Testbed ID / value |
  | :--- | :--- |
  | DUT port-1, DUT port-2 | DUT `port1`, `port2` |
  | ATE port-1, ATE port-2 | ATE `port1`, `port2` |
  | `lag1` | First aggregate interface name not present in the DUT baseline |
  | Network instance | `DEFAULT` (name given by the existing `default_network_instance` deviation) |
  | Subinterface | index `0` on DUT port-1 and `lag1` |

* Record the DUT baseline with gNMI `Get` before any change. Configuration
  leaves are read with `Get` type `CONFIG`, so "absent" means "not configured
  through OpenConfig". Cleanup restores and verifies against this baseline:
  * The baseline value, or the absence, of every configuration leaf the test
    writes on DUT port-1, port-2, `lag1` and the network-instance bindings
    (the change journal described below).
  * `/lldp/config/enabled`.
  * `/components/component/integrated-circuit/config/node-id` on each
    integrated circuit hosting DUT port-1 and port-2 (value or absent).
  * `/interfaces/interface/state/oper-status` of DUT port-1 and port-2.
  * `/system/state/boot-time`, used to detect a DUT reboot or crash during the
    test.
  * Whether subinterface `0` exists on DUT port-1
    (`/interfaces/interface/subinterfaces/subinterface/config/index`), because
    writing its IPv4 leaves creates it when it is absent.
  * The subinterface configuration of DUT port-2
    (`/interfaces/interface/subinterfaces/subinterface`), read only. The test
    does not write it, but adding a port to an aggregate can make some DUTs
    remove configuration from that port.
  * An aggregate interface name that is not present in the baseline is chosen
    for `lag1`, so no existing aggregate is modified.
  * If the baseline cannot be read, the test stops with `FAIL (setup)` before
    any configuration is pushed.
* Register cleanup before any configuration is pushed, so that cleanup runs
  even if setup fails part way.
* Every DUT configuration change made by the test is first recorded in a
  change journal: the exact path written, and its baseline value or the fact
  that it was absent. The change is applied only after it is journaled.
  Cleanup reverts exactly the journaled changes, in reverse order, so a test
  that stops at any point (including part way through setup) reverts only
  what it actually changed. Configuration the test never wrote, including
  configuration not visible through OpenConfig, is never touched.
* Configure DUT port-1 (singleton):
  * `/interfaces/interface/config/type` = `ethernetCsmacd`,
    `/interfaces/interface/config/enabled` = `true`,
    `/interfaces/interface/config/id` = `1001`.
  * `/interfaces/interface/config/forwarding-viable` is not written in setup
    on DUT port-1 or port-2. Its state must already be `true` (subtest entry
    conditions); it is written only by the drain and undrain steps, so that a
    DUT that rejects the leaf on a port fails at the step that needs it (STEP
    S2 or L2, `FAIL` with the DUT error), not in setup.
  * Subinterface `0` in network instance `DEFAULT`, written as one entry with
    `/interfaces/interface/subinterfaces/subinterface/config/index` = `0`,
    `/interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled` =
    `true` (not written on a DUT that uses the existing `ipv4_missing_enabled`
    deviation, which enables IPv4 with the address) and IPv4 `192.0.2.1/30`
    (`/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip`,
    `.../config/prefix-length` = `30`).
* Configure aggregate `lag1` with DUT port-2 as its member:
  * `lag1`: `/interfaces/interface/config/type` = `ieee8023adLag`,
    `/interfaces/interface/aggregation/config/lag-type` = `LACP`,
    `/interfaces/interface/aggregation/config/min-links` = `1`.
  * `/lacp/interfaces/interface/config/lacp-mode` = `ACTIVE`,
    `/lacp/interfaces/interface/config/interval` = `FAST`.
  * DUT port-2: `/interfaces/interface/config/type` = `ethernetCsmacd`,
    `/interfaces/interface/ethernet/config/aggregate-id` = `lag1`,
    `/interfaces/interface/config/enabled` = `true`,
    `/interfaces/interface/config/id` = `1002`, in the same request (some DUTs
    require `type` whenever an interface is configured).
  * `lag1` (`/interfaces/interface/config/enabled` = `true`) subinterface `0`
    (`config/index` = `0`, one entry as for DUT port-1) in network instance
    `DEFAULT`, with IPv4 `enabled` = `true` (as for DUT port-1): IPv4
    `192.0.2.5/30`.
* Disable on-box LLDP: set `/lldp/config/enabled` = `false` and verify
  `/lldp/state/enabled` = `false` within `oper_state_timeout` (on timeout the
  last value, or its absence, is reported together with the `Get` type
  `CONFIG` readback of `/lldp/config/enabled` and the change of
  `/lldp/interfaces/interface/state/counters/frame-out` on DUT port-1 and
  port-2 during the wait, as a diagnostic only, never a pass criterion), so
  that only controller-generated LLDP frames are present on the wire.
* Configure the ATE:
  * ATE port-1: MAC `02:00:01:01:01:01`, IPv4 `192.0.2.2/30`.
  * ATE port-2: one-member LACP aggregate (`ACTIVE`, interval `FAST`), MAC
    `02:00:02:01:01:01`, IPv4 `192.0.2.6/30`.
  * Packet captures on ATE port-1 and port-2, added before the configuration
    is pushed. Where the ATE supports a capture filter, filter on EtherType
    `0x88cc`; otherwise filter in software.
* Verify DUT port-1, port-2 and `lag1`
  `/interfaces/interface/state/oper-status` is `UP`, and LACP member port-2
  has `/lacp/interfaces/interface/members/member/state/synchronization` =
  `IN_SYNC`, `collecting` = `true` and `distributing` = `true`, within
  `oper_state_timeout`.
* Configure P4RT:
  * Discover the integrated circuit hosting each DUT port from
    `/interfaces/interface/state/hardware-port`, the parent of that port
    component (`/components/component/state/parent`) and its type
    (`/components/component/state/type` = `INTEGRATED_CIRCUIT`).
  * Set `/components/component/integrated-circuit/config/node-id` =
    `p4rt_device_id` on the integrated circuit hosting DUT port-1 and port-2
    (written as one component entry with `/components/component/config/name`,
    because some DUTs require the list key when a child leaf is written),
    and verify `/components/component/integrated-circuit/state/node-id` and
    `/interfaces/interface/state/id` (`1001` and `1002`). No P4RT interface
    ID is configured on `lag1`; if the DUT reports one in
    `/interfaces/interface/state/id` for `lag1`, it must differ from `1001`
    and `1002`, otherwise the test stops with `FAIL (setup)`.
    If these ports are hosted on more than one integrated circuit, assign
    device IDs `1`, `2`, ... in ascending integrated-circuit name order, and
    open one primary controller connection per device ID, each with
    `p4rt_election_id`.
  * Open the P4RT `StreamChannel`, send `MasterArbitrationUpdate` with
    `p4rt_election_id` and verify the controller becomes primary.
  * Push the P4Info with `SetForwardingPipelineConfig` (`VERIFY_AND_COMMIT`).
  * Install the LLDP table entry with `Write` (`INSERT`) and verify it with
    `Read`: table `acl_wbb_ingress_table`, match `ether_type` = `0x88cc`
    (mask `0xffff`), `priority` = `1`, action `acl_wbb_ingress_trap`.
* Controller-generated LLDP frames: destination MAC `01:80:c2:00:00:0e`, source
  MAC `00:aa:00:aa:00:aa`, EtherType `0x88cc`, Chassis ID TLV subtype 4 (MAC)
  `00:aa:00:aa:00:aa`, Port ID TLV subtype 7 (local) `p4rt73-<step>-<seq>`
  (`<seq>` = 1 to N), TTL TLV `120`, End TLV. `PacketOut` metadata:
  `egress_port` = the target port's `p4rt_port_id`, `submit_to_ingress` = `0`.
* Any setup failure stops the test with `FAIL (setup)`; no subtest is
  reported as Pass.

### Subtest entry conditions

Before its first step, each subtest checks its entry conditions with gNMI
`Get`/`Watch` and P4RT `Read`. If a condition is not met, the subtest restore
re-applies it once; if it is still not met, the subtest fails with
`FAIL (entry condition)` and its steps are logged as `NOT RUN`.

* `/interfaces/interface/state/forwarding-viable` = `true` on DUT port-1 and
  port-2 (a missing value is accepted only under `missing_value_for_defaults`,
  as described in Verdict rules).
* `lag1` `oper-status` = `UP`, and DUT port-2 is a LACP member with
  `synchronization` = `IN_SYNC`.
* `/lldp/state/enabled` = `false`.
* The P4RT controller is primary on every device ID (its `StreamChannel` is
  open and every arbitration update the DUT sent since setup, read without
  sending any message, reports status `OK`), and the LLDP table entry
  is present (`Read`).

### P4RT-7.3.1 - Singleton port drain/undrain

This subtest verifies that controller LLDP is transmitted on a singleton port
before the drain, while the port is drained (Rule 2), and after the port is
undrained.

* STEP S1 - Baseline PacketOut. Send N LLDP `PacketOut` messages with
  `egress_port` = `1001` (port-1). Pass if N matching frames are captured on
  ATE port-1 and none on ATE port-2. On failure, STEP S2 to S5 are `NOT RUN`.
* STEP S2 - Drain port-1. Set `forwarding-viable` = `false` on DUT port-1 and
  verify the state is `false` on DUT port-1, and still `true` on DUT port-2,
  within `fv_state_timeout`.
* STEP S3 - PacketOut on the drained port (Rule 2). Send N LLDP `PacketOut`
  messages with `egress_port` = `1001`. Pass if N matching frames are
  captured on ATE port-1 and none on ATE port-2. Fail if fewer are received;
  zero frames received is the expected signature of a DUT that suppresses
  controller LLDP on drained ports.
* STEP S4 - Undrain port-1. Set `forwarding-viable` = `true` and verify the
  state is `true` within `fv_state_timeout`.
* STEP S5 - PacketOut after undrain. Same as STEP S3 with the port undrained.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "port1",
        "config": {
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd",
          "id": 1001,
          "forwarding-viable": false
        }
      }
    ]
  },
  "lldp": {
    "config": {
      "enabled": false
    }
  }
}
```

### P4RT-7.3.2 - Aggregate member drain/undrain

This subtest verifies that controller LLDP is transmitted on an aggregate
member port before the drain, while the member is drained (Rule 2), and after
the member is undrained, and that the aggregate stays `UP` while its member
is drained (Rule 1).

* STEP L1 - Baseline. Verify `lag1` `oper-status` = `UP` and DUT port-2
  `IN_SYNC`. Send N LLDP `PacketOut` messages with `egress_port` = `1002`
  (port-2). Pass if N matching frames are captured on ATE port-2 and none on
  ATE port-1. On failure, STEP L2 to L6 are `NOT RUN`.
* STEP L2 - Drain the member. Set `forwarding-viable` = `false` on DUT port-2
  and verify the state is `false` on DUT port-2, and still `true` on DUT
  port-1, within `fv_state_timeout`.
* STEP L3 - Aggregate state with the member drained (Rule 1). `lag1`
  `oper-status` remains `UP`, and DUT port-2 `oper-status` remains `UP` with
  LACP `synchronization` = `IN_SYNC`.
* STEP L4 - PacketOut on the drained member (Rule 2). Send N LLDP `PacketOut`
  messages with `egress_port` = `1002`. Pass if N matching frames are
  captured on ATE port-2 and none on ATE port-1, and if, after the send, DUT
  port-2 LACP `synchronization` stays `IN_SYNC` and `lag1` `oper-status` stays
  `UP` for at least `lacp_fast_timeout` (observed with `Subscribe`
  `ON_CHANGE`, no transition allowed). Fail if fewer frames are received;
  zero frames received is the expected signature of a DUT that suppresses
  controller LLDP on drained ports.
* STEP L5 - Undrain the member. Set `forwarding-viable` = `true` on DUT port-2
  and verify the state is `true` within `fv_state_timeout`.
* STEP L6 - PacketOut after undrain. Same as STEP L4 with the member
  undrained.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "lag1",
        "config": {
          "name": "lag1",
          "type": "iana-if-type:ieee8023adLag"
        },
        "aggregation": {
          "config": {
            "lag-type": "LACP",
            "min-links": 1
          }
        }
      },
      {
        "name": "port2",
        "config": {
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd",
          "id": 1002,
          "forwarding-viable": false
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag1"
          }
        }
      }
    ]
  },
  "lacp": {
    "interfaces": {
      "interface": [
        {
          "name": "lag1",
          "config": {
            "name": "lag1",
            "interval": "FAST",
            "lacp-mode": "ACTIVE"
          }
        }
      ]
    }
  }
}
```

### Cleanup

Cleanup returns the DUT to its recorded baseline configuration and a healthy
state, so that it can be reused by the next test without manual recovery. It
runs whether the test passes, fails, or stops part way through
(including a failure during setup or a panic in test code).

#### Cleanup levels

* Subtest restore: each subtest registers its own restore before its first
  change. When a subtest ends for any reason, its restore sets
  `/interfaces/interface/config/forwarding-viable` = `true` on the port the
  subtest drained if its state is not already `true`, stops the ATE captures
  it started, and verifies the `forwarding-viable` state. A failure in one
  subtest therefore never leaves a port drained for the next subtest.
* Test cleanup: registered before the first configuration change of setup.
  It reverts every journaled change and verifies the DUT health, as described
  below.

#### Cleanup rules

* Cleanup has its own reserved budget (`cleanup_budget`). Every RPC of an
  action is bounded by `rpc_timeout`, every wait by its own timeout
  (`fv_state_timeout` or `oper_state_timeout`), and each action is retried
  up to `cleanup_retries` times. If the
  DUT does not answer, the action waits up to `dut_reachability_timeout` for
  gNMI or P4RT to answer before the next attempt.
* Every action is idempotent: reverting a change that was never applied, or
  deleting something that is already absent, counts as success once a gNMI
  `Get` (or P4RT `Read`) confirms the expected end state.
* A journaled leaf that was absent in the baseline (`Get` type `CONFIG`) is
  deleted on revert; it is never written back with a default value. A leaf
  that was present is written back with its baseline value.
* A leaf that was absent in the baseline but that the DUT still reports after
  its revert counts as restored only in these cases, each logged as "retained
  by DUT": `/interfaces/interface/config/type` when the DUT rejects its delete
  as a mandatory leaf and it keeps the value the test wrote
  (`ethernetCsmacd`); `/components/component/config/name` when the DUT
  rejects its delete as the list key and it keeps the component name;
  `/interfaces/interface/config/forwarding-viable` when it only shows its
  YANG default `true`; and the `lag1` subinterface `0`
  `ipv4/config/enabled` when it only shows its YANG default `false` after
  `lag1` is removed. Any other mismatch is a cleanup failure.
* Every action runs even if an earlier action failed. All failures are
  collected and reported together.
* Cleanup reverts only the journaled changes. It never replaces a whole
  interface or system subtree, so configuration the test did not write is
  never removed.
* Cleanup never reboots the DUT or applies a full configuration replace. The
  only process-level action allowed is the standard P4RT runtime reset used
  by existing P4RT tests (restoring `node-id` and, on platforms with a
  standalone P4RT agent, restarting that agent so that stale election IDs and
  pipeline state do not leak into the next test).

#### Cleanup steps

The steps follow configuration dependencies, so that no step is rejected
because another object still references what it removes.

* Step 1 - Stop all ATE captures and protocols (including ATE LACP).
* Step 2 - Undrain: on DUT port-1 and port-2 whose
  `/interfaces/interface/state/forwarding-viable` is not `true`, set
  `/interfaces/interface/config/forwarding-viable` = `true` and verify the
  state within `fv_state_timeout`; a port whose state is already `true` is not
  written. This comes first so that no port is left drained even if
  a later step fails. It is a safety step only: Step 8 then reverts the
  journaled `forwarding-viable` leaf to its baseline, which means deleting it
  when it was absent at baseline.
* Step 3 - Remove P4RT runtime state, in this order:
  * Delete every table entry written by the test with `Write` (`DELETE`) and
    verify with `Read`, while the stream is still open, that no test-written
    entry remains.
  * Close every P4RT `StreamChannel` opened by the test, so that no
    arbitration session or election ID is left active.
  * Only after every stream is closed, restore
    `/components/component/integrated-circuit/config/node-id` to its baseline
    value, or delete it if it was absent at baseline, and reset P4RT runtime
    state with the standard P4RT cleanup used by existing P4RT tests. This is
    done before the port `id` leaves are reverted in Step 8.
* Step 4 - Restore LLDP: set `/lldp/config/enabled` to its baseline value (or
  delete it if it was absent at baseline).
* Step 5 - Remove network-instance bindings added by the test for DUT port-1
  and `lag1` (`/network-instances/network-instance/interfaces/interface`), and
  verify with `Get` that each binding is gone before their subinterfaces or
  interfaces are changed.
* Step 6 - Remove the IPv4 addresses added by the test on DUT port-1 and
  `lag1`, then delete subinterface `0` of DUT port-1 if it was absent at
  baseline. The `lag1` IPv4 leaves are created with `lag1` by the test, so
  they are deleted (never written back, even if the DUT reported a default
  for them once `lag1` existed) and are verified absent (or, for
  `ipv4/config/enabled`, showing only its YANG default `false`), with the
  same wait as the removal of `lag1` (`Watch`, `oper_state_timeout`, then
  `Get`).
* Step 7 - Remove the aggregate. On a DUT with the
  `aggregate_atomic_update` deviation (which creates `lag1` and its member in
  one gNMI `Set`), the removal is first sent as one gNMI `Set`: restore DUT
  port-2 `/interfaces/interface/ethernet/config/aggregate-id` to its baseline
  (delete it if it was absent), delete DUT port-2
  `/interfaces/interface/config/forwarding-viable` if it was absent at
  baseline, and delete the `lag1` LACP configuration and interface `lag1`; if
  the DUT rejects that `Set`, the two orders below are used. Otherwise, either
  order is accepted, whichever the DUT
  accepts: remove `/interfaces/interface/ethernet/config/aggregate-id` from
  DUT port-2 and wait (`Watch`, `oper_state_timeout`) until
  `/interfaces/interface/ethernet/state/aggregate-id` is empty, then delete
  the `lag1` LACP configuration and interface `lag1`; or delete the `lag1`
  LACP configuration and interface `lag1` first, then remove the member
  `aggregate-id`. The `lag1` LACP configuration is deleted before interface
  `lag1`, or after it if the DUT rejects that order (a LACP configuration
  that the DUT removed together with `lag1` counts as deleted). In both cases
  verify (`Watch` until `lag1` `/interfaces/interface/config/type` is gone,
  within `oper_state_timeout`, then `Get`) that `lag1` no longer has
  configuration (`config/type` and `aggregation/config/lag-type` absent; if a
  DUT still reports them, a `Get` type `CONFIG` of
  `/interfaces/interface[name=lag1]` decides: `lag1` is removed when none of
  the returned leaves is under a `config` container, and the operational
  state the DUT still reports for the removed aggregate is logged as
  "retained by DUT") and that DUT port-2 has its baseline
  `aggregate-id` (none if it was absent at baseline). If `lag1`
  configuration remains, what the DUT still reports for `lag1` is logged with
  the failure. Then, if any DUT
  port-2 subinterface leaf recorded at baseline is missing or different (for
  example removed by the DUT when port-2 joined `lag1`), write the baseline
  subinterfaces back with a merge (`Update`) and verify them. Nothing is
  deleted from DUT port-2 in this step.
* Step 8 - Restore the remaining journaled port leaves on DUT port-1 and
  port-2 (`/interfaces/interface/config/forwarding-viable`, `id`, type,
  enabled and port speed) and the component `config/name` written with the
  `node-id` to their baseline values, or delete them if they
  were absent at baseline.
* Step 9 - Verify the post-state and DUT health:
  * `/interfaces/interface/state/forwarding-viable` is `true` on DUT port-1
    and port-2 (a missing value is accepted only under
    `missing_value_for_defaults`).
  * Every journaled leaf read with gNMI `Get` equals its baseline value (or is
    absent if it was absent, except the leaves retained by the DUT as
    described in Cleanup rules, which are logged), and `lag1` no longer
    exists. Only journaled leaves and the recorded DUT port-2 subinterface
    configuration (below) are compared; no other configuration is checked.
  * Subinterface `0` of DUT port-1 exists only if it existed at baseline, and
    every DUT port-2 subinterface leaf recorded at baseline is present with
    its baseline value.
  * `/interfaces/interface/state/oper-status` of DUT port-1 and port-2
    returns to its baseline value within `oper_state_timeout`.
  * `/lldp/state/enabled` equals its baseline value (a missing value for a
    baseline of `true` is accepted only under `missing_value_for_defaults`).
  * `/components/component/integrated-circuit/config/node-id` equals its
    baseline value (or is absent).
  * `/system/state/boot-time` is unchanged from the baseline (the DUT did not
    reboot or crash during the test).
  * If any check cannot be read or does not match, the test reports
    `FAIL (cleanup not verified)` and lists every mismatched leaf with its
    baseline and current value, so the DUT can be recovered before it is
    reused. This failure is reported even if every subtest passed.

## Non-mutation checks

* A drain of one port never changes `forwarding-viable` state on the other
  port (checked in STEP S2 and STEP L2).
* `/system/state/boot-time` is unchanged at the end of the test (checked in
  Cleanup Step 9).
* The test changes configuration only on DUT port-1 and port-2, the new
  `lag1` aggregate and its LACP entry, the network-instance bindings of the
  test interfaces, the global LLDP enable leaf, and the P4RT `node-id`, and
  every one of these changes is journaled and reverted. No other
  configuration (for example hostname, management interfaces, LLDP timers or
  other aggregates) is modified.

## Out of scope

* L3 forwarding behavior on drained ports (covered by RT-5.4), multi-member
  aggregates, on-box (DUT-generated) LLDP, LLDP receive and P4RT `PacketIn`,
  LACP protocol behavior, P4RT controller reconnect, and repeated
  drain/undrain cycles.
* DUT reboot, control-processor switchover, and software upgrade or downgrade.
* Scale and soak (many drained ports, high LLDP rates, long durations).

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config paths
  /components/component/config/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/forwarding-viable:
  /interfaces/interface/config/id:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/aggregation/config/min-links:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /lacp/interfaces/interface/config/interval:
  /lacp/interfaces/interface/config/lacp-mode:
  /lacp/interfaces/interface/config/name:
  /lldp/config/enabled:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:

  ## State paths
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/state/parent:
    platform_type: ["PORT"]
  /components/component/state/type:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/ethernet/state/aggregate-id:
  /interfaces/interface/state/counters/out-pkts:
  /interfaces/interface/state/forwarding-viable:
  /interfaces/interface/state/hardware-port:
  /interfaces/interface/state/id:
  /interfaces/interface/state/oper-status:
  /lacp/interfaces/interface/members/member/state/collecting:
  /lacp/interfaces/interface/members/member/state/distributing:
  /lacp/interfaces/interface/members/member/state/synchronization:
  /lldp/interfaces/interface/state/counters/frame-out:
  /lldp/state/enabled:
  /system/state/boot-time:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
  # P4Runtime RPCs exercised by this test, kept as comments because the README
  # checker only validates RPCs from OpenConfig repositories:
  # p4runtime:
  #   p4.v1.P4Runtime.StreamChannel:
  #   p4.v1.P4Runtime.SetForwardingPipelineConfig:
  #   p4.v1.P4Runtime.Write:
  #   p4.v1.P4Runtime.Read: (server-streaming)
```

## Required DUT platform

* FFF
* MFF (when DUT port-1 and port-2 are hosted on more than one integrated
  circuit, one P4RT device ID and primary controller connection is used per
  integrated circuit, as described in Test environment setup)
