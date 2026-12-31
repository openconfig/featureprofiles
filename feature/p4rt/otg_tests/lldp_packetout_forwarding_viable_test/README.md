# P4RT-7.3: LLDP: PacketOut on forwarding-viable=false ports

## Summary

Verify that a DUT continues to transmit LLDP frames sent by a P4RT controller
(P4RT `PacketOut` targeting a specific egress port) on a port whose
`/interfaces/interface/config/forwarding-viable` is set to `false` (a "drain"
of the port), on a singleton port and on one member of a LACP aggregate, both
while the port is drained and after `forwarding-viable` is restored to `true`.

The expected behavior is defined by the `forwarding-viable` leaf in
`openconfig-if-sdn-ext.yang`:

* Rule 1: aggregate `min-links` is evaluated on `oper-status` and is not
  affected by `forwarding-viable`.
* Rule 2: L2 protocols such as LLDP must be processed normally on transmit on
  ports with `forwarding-viable=false`.
* Rule 3: L3 packets must not be transmitted on such a port.
* Rule 6: Rule 3 applies even when the drained interface is the last resort
  for a destination; L3 packets for that destination are dropped.

A DUT that stops transmitting controller-generated LLDP on a drained port
causes the LLDP adjacency to time out on the peer, which in turn blocks the
undrain workflow of the link. This test detects that failure deterministically
on a single DUT with an ATE.

## Testbed type

* [`TESTBED_DUT_ATE_4LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

Four links are the minimum single-DUT topology for the behavior under test:

* DUT port-1 (singleton) verifies the drain behavior without any aggregate
  logic involved.
* DUT port-2 and port-3 (two-member LACP aggregate) reproduce a drain of one
  member of a two-member aggregate. Two members are required to verify that
  controller LLDP is still sent on the drained member and is not moved to the
  other member (wrong-egress check), and that L3 traffic shifts to the
  remaining member.
* DUT port-4 (independent L3 source) is never drained. L3 traffic is always
  sourced from a port that is not under test, and its receive counter is the
  control that proves drained-port counters are fresh.

Alternatives considered and rejected:

| Alternative | Why rejected |
| :--- | :--- |
| `TESTBED_DUT_ATE_2LINKS` with one-member aggregates | Cannot reproduce a one-of-two member drain, cannot detect controller LLDP moved to another member, and cannot verify L3 shifting to a remaining member. |
| `TESTBED_DUT_ATE_2LINKS` without a separate L3 source | The L3 non-transmission check would have to source traffic from a port under test, and no control counter would be available to prove counter freshness. |
| Three links | No three-link DUT-ATE testbed exists. |
| More than four links | Adds no coverage for this behavior and reduces testbed availability. |

## Topology

```text
                     +---------------------------+
 ATE port-1 ---------| DUT port-1 (singleton)    |  IPv4 192.0.2.1/30   IPv6 2001:db8::1/126
                     |                           |
 ATE port-2 ----\    | DUT port-2 \              |
                 LAG | DUT port-3 / lag1 (LACP)  |  IPv4 192.0.2.5/30   IPv6 2001:db8::5/126
 ATE port-3 ----/    |                           |
                     |                           |
 ATE port-4 ---------| DUT port-4 (L3 source)    |  IPv4 192.0.2.9/30   IPv6 2001:db8::9/126
                     +---------------------------+
                                 |
                       P4RT controller (test)
```

## Parameters

All waits are bounded. No fixed sleeps are used; every wait is a gNMI
`Subscribe`/`Watch` with a deadline, an ATE counter poll bounded by a
deadline, or a P4RT stream read bounded by a deadline. The sum of worst-case
waits (about 30 minutes) is below `test_deadline`.

| Parameter | Value | Meaning |
| :--- | :--- | :--- |
| `test_deadline` | 60 min | Overall test budget. A step that cannot start within the remaining budget is reported `SKIPPED (budget)`. |
| `cleanup_budget` | 10 min | Time reserved after `test_deadline` for Cleanup. `test_deadline` + `cleanup_budget` must be lower than the test runner timeout, so that cleanup always completes. |
| `cleanup_retries` | 3 | Maximum attempts for each cleanup action (backoff 5 s, 10 s, 20 s), all within `cleanup_budget`. |
| `dut_reachability_timeout` | 120 s | Maximum wait for the DUT gNMI and P4RT services to answer before a cleanup action is retried. |
| `rpc_timeout` | 30 s | Context timeout for every gNMI `Get`/`Set` and every P4RT unary RPC (`Write`, `Read`, `SetForwardingPipelineConfig`). |
| `fv_state_timeout` | 60 s | Maximum wait for `/interfaces/interface/state/forwarding-viable` to match the configured value. |
| `oper_state_timeout` | 120 s | Maximum wait for interface/aggregate `oper-status` and LACP member state. |
| `arp_nd_timeout` | 60 s | Maximum wait for IPv4 ARP and IPv6 ND resolution. |
| `p4rt_device_id` | 1 | P4RT device ID configured on the integrated circuit(s) hosting DUT port-1, port-2 and port-3. |
| `p4rt_election_id` | high 0, low 100 | Election ID of the primary P4RT controller. |
| `p4rt_port_id` | port-1 = 10, port-2 = 11, port-3 = 12, port-4 = 13 | Values of `/interfaces/interface/config/id`, used as P4RT `egress_port` metadata. |
| `packetout_count` (N) | 50 | Number of LLDP `PacketOut` messages sent per target port per send step. |
| `packetout_pacing` | 10 messages/s | Controller send rate (each send step takes 5 s). |
| `packet_rx_wait` | 30 s | Maximum wait, after the last message of a send step, for the matching frames to be seen on the ATE port. |
| `lldp_rx_tolerance` | 0 | Number of LLDP frames allowed to be missing per send step. Default is 0: all N frames must be received. |
| `l3_rate` | 1,000 frames/s per flow | Rate of each IPv4 and IPv6 L3 flow. |
| `l3_duration` | 20 s | Duration of each L3 traffic step. |
| `l3_leak_tolerance` | 0.1% of transmitted frames | Maximum fraction of a flow allowed to egress a port with `forwarding-viable=false`. Traffic starts only after the state has converged. |
| `l3_balance_tolerance` | 10% | Allowed deviation from an equal per-member share (50%) on the aggregate in the baseline. |
| `counter_refresh_timeout` | 30 s | Maximum wait for a control counter to reflect at least 99.9% of the transmitted frames before a drained-port counter is trusted (see Verdict rules). |

## Verdict rules

These rules apply to every step and every subtest.

* Each step is logged as `P4RT-7.3.<x> STEP <id>: PASS|FAIL|SKIPPED|NOT VERIFIED - <reason>`.
* LLDP frames are counted only from ATE port captures, by matching every
  captured frame on EtherType `0x88cc`, destination MAC `01:80:c2:00:00:0e`,
  the controller source MAC `00:aa:00:aa:00:aa` and the Port ID TLV tag
  `p4rt73-<step>-<seq>`. Generic port receive counters are never used,
  because LACP and other control frames would hide missing frames. Each send
  step uses its own capture window, and the captures are configured before
  the ATE configuration is pushed. No L3 traffic runs during a capture window.
* Every PacketOut send step captures on all of ATE port-1, ATE port-2 and ATE
  port-3. A send step passes only if:
  * the target ATE port received all N unique sequence numbers of the step
    (at most `lldp_rx_tolerance` missing);
  * no sequence number was received more than once (otherwise
    `FAIL (duplicates)`);
  * no frame tagged with a different step was received;
  * every non-target ATE port received zero frames of the step (otherwise
    `FAIL (wrong egress port)`), which detects a DUT that re-hashes or floods
    controller LLDP to another port;
  * no P4RT stream termination was observed.
* A drained-port counter is trusted only after it is proven fresh. Before the
  delta of `/interfaces/interface/state/counters/out-unicast-pkts` on a
  drained port is evaluated, a control counter named in the step must reflect
  at least 99.9% of the transmitted frames within `counter_refresh_timeout`.
  If the control counter does not refresh in time, the step is
  `NOT VERIFIED`. The ATE-side receive count is always the primary L3
  oracle; the DUT counter is a second, independent check.
* After every `forwarding-viable` change,
  `/interfaces/interface/state/forwarding-viable` must equal the configured
  value within `fv_state_timeout`. A missing or mismatched value is `FAIL`.
* Any error on gNMI `Set`, P4RT `Write`, P4RT `SetForwardingPipelineConfig`,
  arbitration or aggregate configuration is `FAIL`. Only `OK` is accepted. A
  P4RT stream that terminates, or a call that does not complete within its
  timeout, is `FAIL`.
* If L3 traffic is still transmitted on a port with `forwarding-viable=false`
  (above `l3_leak_tolerance`), the L3 step is `FAIL` (Rule 3) and the LLDP
  step on that port in the same drained period is `NOT VERIFIED`, because the
  drain did not take effect.
* If a baseline step fails, the remaining steps of the same subtest are
  `SKIPPED (setup)`, never Pass.
* Partial execution (for example "k of N messages sent") is `SKIPPED` with
  the count, never Pass.
* A failed step does not skip later independent steps. The undrain step
  always runs.
* Transmit direction is always judged from what the ATE receives; DUT-side
  LLDP transmit counters are never a pass criterion.
* A subtest passes only if all of its steps are `PASS`. Any `FAIL` or
  `NOT VERIFIED` makes the subtest fail. Otherwise any `SKIPPED` makes the
  subtest skipped.
* Platform differences in setup are handled only with existing deviations. No
  deviation may skip or relax a verification step.

## Procedure

### Test environment setup

* Connect DUT port-1 to ATE port-1, DUT port-2 to ATE port-2, DUT port-3 to
  ATE port-3 and DUT port-4 to ATE port-4.
* Port and object names used in this README:

  | README name | Testbed ID / value |
  | :--- | :--- |
  | DUT port-1 .. DUT port-4 | DUT `port1` .. `port4` |
  | ATE port-1 .. ATE port-4 | ATE `port1` .. `port4` |
  | `lag1` | First aggregate interface name not present in the DUT baseline |
  | Network instance | `DEFAULT` (name given by the existing `default_network_instance` deviation) |
  | Subinterface | index `0` on DUT port-1, `lag1` and DUT port-4 |

* Record the DUT baseline with gNMI `Get` before any change. Configuration
  leaves are read with `Get` type `CONFIG`, so "absent" means "not configured
  through OpenConfig". Cleanup restores and verifies against this baseline:
  * The full intended configuration subtree of DUT port-1 through port-4
    (`/interfaces/interface[name=<port>]`), including subinterfaces, port
    speed and any network-instance interface binding, or the fact that no
    configuration exists for the port.
  * `/lldp/config/enabled`.
  * `/components/component/integrated-circuit/config/node-id` on each
    integrated circuit hosting DUT port-1, port-2 and port-3 (value or absent).
  * `/interfaces/interface/state/oper-status` of DUT port-1 through port-4.
  * The number of LLDP neighbors on every DUT interface other than DUT port-1
    through port-4 (`/lldp/interfaces/interface/neighbors/neighbor`).
  * `/system/state/boot-time`, used to detect a DUT reboot or crash during the
    test.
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
    `/interfaces/interface/config/id` = `10`,
    `/interfaces/interface/config/forwarding-viable` = `true`.
  * Subinterface `0` in network instance `DEFAULT`: IPv4 `192.0.2.1/30`
    (`/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip`,
    `.../config/prefix-length` = `30`) and IPv6 `2001:db8::1/126`
    (`/interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip`,
    `.../config/prefix-length` = `126`).
* Configure aggregate `lag1` with DUT port-2 and port-3 as members:
  * `lag1`: `/interfaces/interface/config/type` = `ieee8023adLag`,
    `/interfaces/interface/aggregation/config/lag-type` = `LACP`,
    `/interfaces/interface/aggregation/config/min-links` = `1`.
  * `/lacp/interfaces/interface/config/lacp-mode` = `ACTIVE`,
    `/lacp/interfaces/interface/config/interval` = `FAST`.
  * DUT port-2 and port-3: `/interfaces/interface/ethernet/config/aggregate-id`
    = `lag1`, `/interfaces/interface/config/id` = `11` and `12`,
    `/interfaces/interface/config/forwarding-viable` = `true`.
  * `lag1` subinterface `0` in network instance `DEFAULT`: IPv4
    `192.0.2.5/30` and IPv6 `2001:db8::5/126`.
* Configure DUT port-4 (L3 source): `/interfaces/interface/config/id` = `13`,
  subinterface `0` in network instance `DEFAULT`: IPv4 `192.0.2.9/30` and IPv6
  `2001:db8::9/126`.
* Disable on-box LLDP: set `/lldp/config/enabled` = `false` and verify
  `/lldp/state/enabled` = `false`, so that only controller-generated LLDP
  frames are present on the wire.
* Configure the ATE:
  * ATE port-1: MAC `02:00:01:01:01:01`, IPv4 `192.0.2.2/30`, IPv6
    `2001:db8::2/126`.
  * ATE port-2 and port-3: LACP `ACTIVE`, interval `FAST`, aggregate MAC
    `02:00:02:01:01:01`, IPv4 `192.0.2.6/30` and IPv6 `2001:db8::6/126`.
  * ATE port-4: MAC `02:00:04:01:01:01`, IPv4 `192.0.2.10/30`, IPv6
    `2001:db8::a/126`.
  * Packet captures on ATE port-1, port-2 and port-3, added before the
    configuration is pushed. Where the ATE supports a capture filter, filter
    on EtherType `0x88cc`; otherwise filter in software.
  * L3 flows (not started): frame size `512` bytes, rate `l3_rate`, UDP
    destination port `5000`, UDP source port `10000` to `10999` (1,000 values,
    for aggregate hashing), destination MAC resolved by ARP/ND:
    * `flow-p1-v4`: ATE port-4 to `192.0.2.2`; `flow-p1-v6`: ATE port-4 to
      `2001:db8::2`.
    * `flow-lag-v4`: ATE port-4 to `192.0.2.6`; `flow-lag-v6`: ATE port-4 to
      `2001:db8::6`.
* Verify DUT port-1 through port-4 and `lag1`
  `/interfaces/interface/state/oper-status` is `UP`, and LACP members port-2
  and port-3 have
  `/lacp/interfaces/interface/members/member/state/synchronization` =
  `IN_SYNC`, `collecting` = `true` and `distributing` = `true`, within
  `oper_state_timeout`.
* L3 readiness check, used before every L3 traffic run: within
  `arp_nd_timeout`, the ATE has resolved its DUT next hops, and the DUT
  reports the ATE neighbor with `Watch` on
  `/interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address`
  (for `192.0.2.2` on DUT port-1, `192.0.2.6` on `lag1`) and
  `/interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/state/link-layer-address`
  (for `2001:db8::2` on DUT port-1, `2001:db8::6` on `lag1`). For runs on a
  drained port, the check is done before the drain. If the check fails, the
  L3 step is `SKIPPED (setup)`.
* Configure P4RT:
  * Set `/components/component/integrated-circuit/config/node-id` =
    `p4rt_device_id` on the integrated circuit hosting DUT port-1, port-2 and
    port-3. If these ports are hosted on more than one integrated circuit,
    assign device IDs `1`, `2`, `3`, ... in ascending integrated-circuit name
    order, and open one primary controller connection per device ID, each with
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
re-applies it once; if it is still not met, the subtest is `SKIPPED (setup)`.
This keeps a failure in one subtest from affecting the next.

* `/interfaces/interface/state/forwarding-viable` = `true` on DUT port-1,
  port-2 and port-3.
* `lag1` `oper-status` = `UP`, and DUT port-2 and port-3 are LACP members with
  `synchronization` = `IN_SYNC`.
* `/lldp/state/enabled` = `false`.
* The P4RT controller is primary on every device ID, and the LLDP table entry
  is present (`Read`).

### P4RT-7.3.1 - Singleton port drain/undrain

This subtest verifies that controller LLDP is still transmitted on a drained
singleton port (Rule 2), that L3 is not transmitted on it (Rule 3, Rule 6),
and that controller LLDP is transmitted after the port is undrained.

* STEP S1 - Baseline PacketOut. Send N LLDP `PacketOut` messages with
  `egress_port` = `10` (port-1). Pass if N matching frames are captured on ATE
  port-1 and none on ATE port-2 or port-3. On failure, STEP S2 to S7 are
  `SKIPPED (setup)`.
* STEP S2 - Baseline L3. Run the L3 readiness check, then run `flow-p1-v4`
  and `flow-p1-v6` for `l3_duration`. Pass if each flow has 0% loss. This
  proves the L3 check in STEP S4 can see traffic. On failure, STEP S3 to S7
  are `SKIPPED (setup)`.
* STEP S3 - Drain port-1. Set `forwarding-viable` = `false` on DUT port-1 and
  verify the state is `false` on DUT port-1, and still `true` on DUT port-2,
  port-3 and port-4, within `fv_state_timeout`.
* STEP S4 - Verify L3 is not transmitted (Rule 3, Rule 6: DUT port-1 is the
  only path, the last resort, to `192.0.2.2` and `2001:db8::2`). Run
  `flow-p1-v4` and `flow-p1-v6` for `l3_duration`. Control counter: DUT port-4
  `/interfaces/interface/state/counters/in-unicast-pkts`, which must reflect
  at least 99.9% of the transmitted frames within `counter_refresh_timeout`.
  Pass if, for each flow, the frames received on ATE port-1 and the increase
  of `/interfaces/interface/state/counters/out-unicast-pkts` on DUT port-1 are
  each no more than `l3_leak_tolerance` of the transmitted frames. On failure,
  STEP S5 is `NOT VERIFIED`.
* STEP S5 - PacketOut on the drained port (Rule 2). Send N LLDP `PacketOut`
  messages with `egress_port` = `10`. Pass if N matching frames are captured
  on ATE port-1 and none on ATE port-2 or port-3. Fail if fewer are received;
  zero frames received is the expected signature of a DUT that suppresses
  controller LLDP on drained ports.
* STEP S6 - Undrain port-1. Set `forwarding-viable` = `true` and verify the
  state is `true` within `fv_state_timeout`.
* STEP S7 - PacketOut after undrain. Same as STEP S5 with the port undrained.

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
          "id": 10,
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

This subtest verifies that controller LLDP is still transmitted on a drained
member of a LACP aggregate and is not moved to the other member (Rule 2), that
the aggregate stays `UP` (Rule 1), that L3 is not transmitted on the drained
member (Rule 3), and that controller LLDP is transmitted after the member is
undrained.

* STEP L1 - Baseline.
  * Verify `lag1` `oper-status` = `UP` and both members `IN_SYNC`.
  * Send N LLDP `PacketOut` messages to each member (`egress_port` = `11`,
    then `12`, in separate capture windows). Pass if each window has N
    matching frames on its target ATE port (ATE port-2, then ATE port-3) and
    none on the other two ATE ports.
  * Run the L3 readiness check, then run `flow-lag-v4` and `flow-lag-v6`. Pass
    if each flow has 0% loss and each member carries 50% +/-
    `l3_balance_tolerance` of the egress traffic, from
    `/interfaces/interface/state/counters/out-unicast-pkts` on DUT port-2 and
    port-3.
  * On failure, STEP L2 to L7 are `SKIPPED (setup)`.
* STEP L2 - Drain one member. Set `forwarding-viable` = `false` on DUT port-2;
  verify the state is `false` on port-2 and still `true` on port-3 within
  `fv_state_timeout`.
* STEP L3 - Aggregate state with one member drained (Rule 1). `lag1`
  `oper-status` remains `UP`, and DUT port-2 `oper-status` remains `UP` with
  LACP `synchronization` = `IN_SYNC`.
* STEP L4 - L3 with one member drained (Rule 3). Run `flow-lag-v4` and
  `flow-lag-v6`. Control counter: DUT port-3 `out-unicast-pkts`, which must
  reflect at least 99.9% of the transmitted frames within
  `counter_refresh_timeout`. Pass if each flow has 0% loss, DUT port-3 carries
  the traffic, and the increase of `out-unicast-pkts` on DUT port-2 is no more
  than `l3_leak_tolerance` of the transmitted frames. On failure, STEP L5 is
  `NOT VERIFIED`.
* STEP L5 - PacketOut on the drained member (Rule 2). Send N LLDP `PacketOut`
  messages with `egress_port` = `11`. Pass if N matching frames are captured
  on ATE port-2 and none on ATE port-1 or port-3 (a DUT that moves controller
  LLDP to the non-drained member fails here with `FAIL (wrong egress port)`).
* STEP L6 - Undrain the member. Set `forwarding-viable` = `true` on DUT
  port-2 and verify the state is `true` within `fv_state_timeout`.
* STEP L7 - PacketOut after undrain. Same as STEP L5 with the member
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
          "id": 11,
          "forwarding-viable": false
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag1"
          }
        }
      },
      {
        "name": "port3",
        "config": {
          "name": "port3",
          "type": "iana-if-type:ethernetCsmacd",
          "id": 12,
          "forwarding-viable": true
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
runs whether the test passes, fails, is skipped, or stops part way through
(including a failure during setup or a panic in test code).

#### Cleanup levels

* Subtest restore: each subtest registers its own restore before its first
  change. When a subtest ends for any reason, its restore sets
  `/interfaces/interface/config/forwarding-viable` = `true` on every port the
  subtest drained, stops the ATE flows and captures it started, and verifies
  the `forwarding-viable` state. A failure in one subtest therefore never
  leaves a port drained for the next subtest.
* Test cleanup: registered before the first configuration change of setup.
  It reverts every journaled change and verifies the DUT health, as described
  below.

#### Cleanup rules

* Cleanup has its own reserved budget (`cleanup_budget`). Every action is
  bounded by `rpc_timeout` and retried up to `cleanup_retries` times. If the
  DUT does not answer, the action waits up to `dut_reachability_timeout` for
  gNMI or P4RT to answer before the next attempt.
* Every action is idempotent: reverting a change that was never applied, or
  deleting something that is already absent, counts as success once a gNMI
  `Get` (or P4RT `Read`) confirms the expected end state.
* A journaled leaf that was absent in the baseline (`Get` type `CONFIG`) is
  deleted on revert; it is never written back with a default value. A leaf
  that was present is written back with its baseline value.
* Every action runs even if an earlier action failed. All failures are
  collected and reported together.
* Cleanup reverts only the journaled changes. It never replaces a whole
  interface or system subtree, so configuration the test did not write is
  never removed.
* Cleanup never reboots the DUT, restarts processes or applies a full
  configuration replace.

#### Cleanup steps

The steps follow configuration dependencies, so that no step is rejected
because another object still references what it removes.

* Step 1 - Stop all ATE traffic, captures and protocols (including ATE LACP).
* Step 2 - Undrain: set `/interfaces/interface/config/forwarding-viable` =
  `true` on DUT port-1, port-2 and port-3 and verify the state within
  `fv_state_timeout`. This comes first so that no port is left drained even if
  a later step fails.
* Step 3 - Remove P4RT runtime state, in this order:
  * Delete every table entry written by the test with `Write` (`DELETE`) and
    verify with `Read`, while the stream is still open, that no test-written
    entry remains.
  * Close every P4RT `StreamChannel` opened by the test, so that no
    arbitration session or election ID is left active.
  * Only after every stream is closed, restore
    `/components/component/integrated-circuit/config/node-id` to its baseline
    value, or delete it if it was absent at baseline. This is done before the
    port `id` leaves are reverted in Step 8.
* Step 4 - Restore LLDP: set `/lldp/config/enabled` to its baseline value (or
  delete it if it was absent at baseline).
* Step 5 - Remove network-instance bindings added by the test for DUT port-1,
  `lag1` and DUT port-4
  (`/network-instances/network-instance/interfaces/interface`), and verify
  with `Get` that each binding is gone before their subinterfaces or
  interfaces are changed.
* Step 6 - Remove the IPv4 and IPv6 addresses added by the test on DUT
  port-1, `lag1` and DUT port-4.
* Step 7 - Remove the aggregate, in this order: remove
  `/interfaces/interface/ethernet/config/aggregate-id` from DUT port-2 and
  port-3; wait (`Watch`, `oper_state_timeout`) until
  `/interfaces/interface/ethernet/state/aggregate-id` is empty on both; then
  delete the `lag1` LACP configuration, delete interface `lag1`, and verify
  that `lag1` no longer exists.
* Step 8 - Restore the remaining journaled port leaves on DUT port-1 through
  port-4 (for example `/interfaces/interface/config/id`, type, description,
  enabled and port speed) to their baseline values, or delete them if they
  were absent at baseline.
* Step 9 - Verify the post-state and DUT health:
  * `/interfaces/interface/state/forwarding-viable` is `true` on DUT port-1,
    port-2 and port-3.
  * Every journaled leaf read with gNMI `Get` equals its baseline value (or is
    absent if it was absent), and `lag1` no longer exists.
  * The intended configuration of DUT port-1 through port-4 equals the
    baseline subtree recorded in setup.
  * `/interfaces/interface/state/oper-status` of DUT port-1 through port-4
    returns to its baseline value within `oper_state_timeout`.
  * `/lldp/state/enabled` equals its baseline value. If LLDP was enabled at
    baseline, the number of LLDP neighbors on DUT interfaces other than DUT
    port-1 through port-4 returns to its baseline count within
    `oper_state_timeout`.
  * `/components/component/integrated-circuit/config/node-id` equals its
    baseline value (or is absent).
  * `/system/state/boot-time` is unchanged from the baseline (the DUT did not
    reboot or crash during the test).
  * If any check cannot be read or does not match, the test reports
    `FAIL (cleanup not verified)` and lists every mismatched leaf with its
    baseline and current value, so the DUT can be recovered before it is
    reused. This failure is reported even if every subtest passed.

## Non-mutation checks

* DUT port-4 (the L3 source) is never drained; its `oper-status` remains `UP`
  and its `forwarding-viable` state remains `true` throughout the test
  (checked in STEP S3). It keeps receiving traffic while DUT port-1 is
  drained (control counter in STEP S4).
* A drain of one port never changes `forwarding-viable` state on any other
  port (checked in STEP S3 and STEP L2).
* `/system/state/boot-time` is unchanged at the end of the test (checked in
  Cleanup Step 9).
* The test changes configuration only on DUT port-1 through port-4, the new
  `lag1` aggregate and its LACP entry, the network-instance bindings of the
  test interfaces, the global LLDP enable leaf, and the P4RT `node-id`, and
  every one of these changes is journaled and reverted. No other
  configuration (for example hostname, management interfaces, LLDP timers or
  other aggregates) is modified.

## Out of scope

* On-box (DUT-generated) LLDP, LLDP receive and P4RT `PacketIn`, LACP
  protocol behavior, all-members aggregate drain, P4RT controller reconnect,
  and repeated drain/undrain cycles.
* DUT reboot, control-processor switchover, and software upgrade or downgrade.
* Scale and soak (many drained ports, high LLDP rates, long durations).

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config paths
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/config/forwarding-viable:
  /interfaces/interface/config/id:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/aggregation/config/min-links:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /lacp/interfaces/interface/config/interval:
  /lacp/interfaces/interface/config/lacp-mode:
  /lacp/interfaces/interface/config/name:
  /lldp/config/enabled:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:

  ## State paths
  /interfaces/interface/ethernet/state/aggregate-id:
  /interfaces/interface/state/counters/in-unicast-pkts:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/state/forwarding-viable:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address:
  /interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/state/link-layer-address:
  /lacp/interfaces/interface/members/member/state/collecting:
  /lacp/interfaces/interface/members/member/state/distributing:
  /lacp/interfaces/interface/members/member/state/synchronization:
  /lldp/state/enabled:
  /system/state/boot-time:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
  # P4Runtime RPCs exercised by this test (P4Runtime is not part of the
  # OpenConfig RPC schema used for coverage parsing):
  #   P4Runtime.StreamChannel (MasterArbitrationUpdate, PacketOut)
  #   P4Runtime.SetForwardingPipelineConfig
  #   P4Runtime.Write (INSERT, DELETE)
  #   P4Runtime.Read
```

## Required DUT platform

* FFF
* MFF (when DUT port-1, port-2 and port-3 are hosted on more than one
  integrated circuit, one P4RT device ID and primary controller connection is
  used per integrated circuit, as described in Test environment setup)
