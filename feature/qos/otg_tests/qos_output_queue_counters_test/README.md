# DP-1.4: QoS Interface Output Queue Counters

## Summary

*   Validate QoS interface output queue counters.
*   Validate that the output queue counters (`transmit-pkts`,
    `transmit-octets`, `dropped-pkts`, and `dropped-octets`) for IPv4 and IPv6
    traffic are streamed at the subscribed gNMI `SAMPLE` interval with fresh
    timestamps and fresh values. Telemetry collectors build rate graphs and
    alerts from consecutive samples of these counters; late, skipped, or stale
    updates produce false flat lines and spikes even when traffic is forwarded
    correctly, and a single gNMI `Get` cannot detect this.
*   Streaming of `dropped-pkts` and `dropped-octets` while they are actively
    incrementing requires egress oversubscription from 2 or more ingress
    ports, which `atedut_2.testbed` cannot provide. That scenario is out of
    scope for this test and is to be covered by an oversubscribed
    `atedut_4.testbed` QoS test.

## Testbed type

*   [topologies/atedut_2.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)

## Procedure

### Topology

```text
+-----------------------------------+       +----------------------------------+
|               DUT                 |       |               ATE                |
|                                   |       |                                  |
|  <DUT_PORT1> (ingress, classifier)|       |  <ATE_PORT1> (traffic source)    |
|  198.51.100.0/31, 2001:db8::1/126-+-------+- 198.51.100.1/31, 2001:db8::2/126|
|                                   |       |                                  |
|  <DUT_PORT2> (egress, scheduler,  |       |  <ATE_PORT2> (traffic sink)      |
|   output queue counters)          |       |                                  |
|  198.51.100.2/31, 2001:db8::5/126-+-------+- 198.51.100.3/31, 2001:db8::6/126|
+-----------------------------------+       +----------------------------------+
```

### Applying configuration

Read the original interface and QoS configuration with `gNMI.Get` before
changing each section. Replace only the fields and list entries used by the
test. Preserve unrelated configuration. Reuse queues whose names and any required
IDs match. For existing QoS interfaces, compare the requested interface
reference, classifier bindings, scheduler name and output queues. Add only
missing bindings. Leave unrelated fields untouched. Other named QoS objects
must match exactly. Verify both reused and new objects and fail before the
QoS Set on a conflicting binding.

For each section of configuration below, prepare a `gnmi.SetBatch` with all the
configuration items appended to one `SetBatch`. Then apply the configuration to
the DUT in one `gnmi.Set` using `replace` for the new or changed entries.
When `explicit_interface_in_default_vrf` is required, use a separate `Update`
for each missing default network-instance assignment. Retain existing ones.

### Initial Setup:

*   Connect `<DUT_PORT1>` and `<DUT_PORT2>` to `<ATE_PORT1>` and `<ATE_PORT2>`:
    *   `<DUT_PORT1>` (`port1`, `198.51.100.0/31`, `2001:db8::1/126`) <->
        `<ATE_PORT1>` (`port1`, `198.51.100.1/31`, `2001:db8::2/126`): Ingress
        link where traffic is classified into forwarding groups.
    *   `<DUT_PORT2>` (`port2`, `198.51.100.2/31`, `2001:db8::5/126`) <->
        `<ATE_PORT2>` (`port2`, `198.51.100.3/31`, `2001:db8::6/126`): Egress
        link where the scheduler policy is applied and all output queue
        counters in this test are read.

##### Configure DUT interfaces

*   Configure IPv4 and IPv6 addresses on `<DUT_PORT1>` and `<DUT_PORT2>`:
    *   `/interfaces/interface/config/enabled`
    *   `/interfaces/interface/config/name`
    *   `/interfaces/interface/config/description`
    *   `/interfaces/interface/config/type`
    *   `/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip`
    *   `/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length`
    *   `/interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip`
    *   `/interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length`
*   When required for default network-instance assignment, set the interface
    ID, interface and subinterface under:
    *   `/network-instances/network-instance/interfaces/interface/config/id`
    *   `/network-instances/network-instance/interfaces/interface/config/interface`
    *   `/network-instances/network-instance/interfaces/interface/config/subinterface`
*   Configure `<ATE_PORT1>` with gateways `198.51.100.0` and `2001:db8::1`, and
    `<ATE_PORT2>` with gateways `198.51.100.2` and `2001:db8::5`.

##### Configure QoS classifiers, queues, and scheduler-policy

*   Configure queues `NC1`, `AF4`, `AF3`, `AF2`, `AF1`, `BE0`, and `BE1`, and
    forwarding-groups `target-group-<QUEUE>` -> `<QUEUE>` for each queue:
    *   `/qos/queues/queue/config/name`
    *   `/qos/queues/queue/config/queue-id` when `qos_queue_requires_id` is
        enabled. Assign IDs 1 through 7 in classifier term order (BE1 to NC1).
    *   `/qos/forwarding-groups/forwarding-group/config/name`
    *   `/qos/forwarding-groups/forwarding-group/config/output-queue`
*   Configure IPv4 classifier `dscp_based_classifier_ipv4` and IPv6 classifier
    `dscp_based_classifier_ipv6` with the following terms, and bind both under
    `/qos/interfaces/interface/input/classifiers` on `<DUT_PORT1>`:

    | Term | DSCP set                  | Target group        |
    | ---- | ------------------------- | ------------------- |
    | 0    | 0, 1, 2, 3                | `target-group-BE1`  |
    | 1    | 4, 5, 6, 7                | `target-group-BE0`  |
    | 2    | 8, 9, 10, 11              | `target-group-AF1`  |
    | 3    | 16, 17, 18, 19            | `target-group-AF2`  |
    | 4    | 24, 25, 26, 27            | `target-group-AF3`  |
    | 5    | 32, 33, 34, 35            | `target-group-AF4`  |
    | 6    | 48-59                     | `target-group-NC1`  |

    *   `/qos/classifiers/classifier/config/name`
    *   `/qos/classifiers/classifier/config/type`
    *   `/qos/classifiers/classifier/terms/term/config/id`
    *   `/qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set`
    *   `/qos/classifiers/classifier/terms/term/conditions/ipv6/config/dscp-set`
    *   `/qos/classifiers/classifier/terms/term/actions/config/target-group`
    *   `/qos/interfaces/interface/config/interface-id`
    *   `/qos/interfaces/interface/interface-ref/config/interface`
    *   `/qos/interfaces/interface/input/classifiers/classifier/config/name`
    *   `/qos/interfaces/interface/input/classifiers/classifier/config/type`
*   Configure scheduler-policy `scheduler` with sequence `0` (`STRICT`: `NC1`
    weight `200`, `AF4` weight `100`) and sequence `1` (weighted round robin:
    `AF3` weight `32`, `AF2` weight `16`, `AF1` weight `8`, `BE0` weight `4`,
    `BE1` weight `1`), and attach it with all 7 output queues under
    `/qos/interfaces/interface/output` on `<DUT_PORT2>`:
    *   `/qos/scheduler-policies/scheduler-policy/config/name`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/priority`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight`
    *   `/qos/interfaces/interface/output/queues/queue/config/name`
    *   `/qos/interfaces/interface/output/scheduler-policy/config/name`

##### Verify QoS state

*   Check both classifier names and types, term IDs, DSCP sets, target groups,
    and the input classifier bindings on `<DUT_PORT1>`.
*   Check the seven queue names and forwarding-group mappings, the output
    queues and scheduler-policy binding on `<DUT_PORT2>`, and the scheduler
    name, sequences, strict priority, input IDs, types, queues and weights.
    Use the platform's queue names and interface keys. Where the existing
    scheduler input weight limit applies, the strict weights are `100` and `99`.

Use the physical egress interface for output queue and scheduler state. If
configuration uses a `.0` key, use that key for configuration readback and
cleanup. Limit concurrent requests and give each component a shared 60-second
deadline. Divide remaining time among the remaining batches of checks so a
missing leaf cannot consume the full budget. Give the first batch two shares,
because it also covers convergence after the Set. Report unresolved paths,
including checks that could not start before the deadline.

For Cisco and Arista DUTs with `qos_get_state_path_unsupported`, read only
these `config` leaves once with `gNMI.Get` after the successful Set, because at
least one of the two platforms does not return their `state`:

*   `/qos/classifiers/classifier/config/name`
*   `/qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set`
*   `/qos/interfaces/interface/input/classifiers/classifier/config/name`
*   `/qos/interfaces/interface/output/scheduler-policy/config/name`
*   `/qos/forwarding-groups/forwarding-group/config/name`
*   `/qos/forwarding-groups/forwarding-group/config/output-queue`
*   `/qos/queues/queue/config/name`
*   `/qos/scheduler-policies/scheduler-policy/config/name`

This confirms configuration, not operational state. Verify every other leaf
from `state`. Never substitute config for a failed state watch. Both subtests
still read and stream the output queue counters from `state` with the same
validation criteria.

##### Configure Streaming Subscription and Standard Streaming Cadence Verification

Subtest `DP-1.4.2` references the following subscription and verification
criteria:

*   **Streaming Subscription**: Open a gNMI `Subscribe` RPC with
    `mode = STREAM`, subscription `mode = SAMPLE`,
    `suppress_redundant = false`, and `updates_only = false` on `<DUT_PORT2>`
    for the queues under test, on the following leaves:
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-octets`

    Because `suppress_redundant = false`, the DUT must send every leaf on
    every sample interval even when its value has not changed. For example,
    `dropped-pkts` and `dropped-octets` that stay at `0` (or any constant
    value) must still be streamed on every interval.

    Run the subscription twice: once with `sample_interval = 10s` and once
    with `sample_interval = 30s`. For each run:
    *   Start timing only after the `sync_response` is received; the updates
        before `sync_response` are the initial synchronization and are not
        counted.
    *   Collect until **at least `10` post-sync updates** are received for
        every (queue, leaf) pair, with a timeout of `16 x sample_interval`
        (`160s` for `10s`, `480s` for `30s`). Faster (queue, leaf) streams may
        deliver more than `10` updates while waiting for the slowest one to
        reach `10`; all received post-sync updates are validated.
    *   For every update, record the gNMI `Notification.timestamp`, the
        client receive time (`recv_time`, taken when the test client reads
        the `SubscribeResponse`), and the value.
*   **Standard Streaming Cadence Verification**: For each queue under test and
    each of the 4 leaves, using only the post-sync updates (the first gap is
    measured between the 1st and 2nd post-sync updates):
    *   **At least `10` post-sync updates** are received before the
        `16 x sample_interval` timeout.
    *   `Notification.timestamp` **strictly increases** between consecutive
        updates (no repeated or decreasing timestamps).
    *   The gap between consecutive `Notification.timestamp` values is within
        `sample_interval +/- 50%` (**`5s`–`15s`** for `10s`, **`15s`–`45s`**
        for `30s`). A larger gap means an interval was skipped or delivered
        late; a smaller gap means the update does not follow the requested
        interval.
    *   The gap between consecutive `recv_time` values is also within
        `sample_interval +/- 50%`. This catches a DUT that stalls and then
        sends a burst of buffered updates whose `Notification.timestamp`
        values still look evenly spaced.
    *   The delivery lag drift is bounded: for each update compute
        `lag = recv_time - Notification.timestamp`, and verify that
        `lag - min(lag)` across the run stays **`<= 50%` of
        `sample_interval`**. Using the drift from the minimum lag, rather
        than the absolute lag, removes any constant clock offset between the
        DUT and the test client.
    *   No counter value decreases between consecutive updates.
    *   When `qos_drop_counter_unchanged_timestamp_allowed` is enabled, if
        `dropped-pkts` or `dropped-octets` stays `0` and unchanged from the
        previous sample, skip only the `Notification.timestamp` gap and lag
        drift checks for that sample; keep `recv_time` intervals, minimum
        update counts, non-zero drop counters, and all transmit checks strict.

### DP-1.4.1
#### Testing output queue counter presence and increment
---

*   Use the dual-stack setup above. Both subtests share one continuous traffic
    run. Before starting it, configure the 14 flows and take the baseline
    described in DP-1.4.2. Use all seven classes: NC1, AF4, AF3, AF2, AF1,
    BE0 and BE1.
*   Verify that the following telemetry paths exist on the QoS output interface
    of the DUT. Check all 28 leaves within one 60-second deadline. An explicit
    zero is present; an absent counter is not. Report unresolved paths and do
    not start traffic if presence or the baseline Get fails.
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-octets`
*   After ARP and IPv6 neighbor discovery resolve, start traffic and verify
    every flow is transmitting. In a separate `30s` SAMPLE window, collect at
    least `10` updates per queue within `480s` after `sync_response`. Verify
    that the following counter strictly increases at every consecutive pair
    of post-sync updates on each queue:
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`

### DP-1.4.2
#### Testing output queue counters stream at the subscribed sample interval (IPv4 and IPv6)
---

*   For each forwarding class (`NC1` `DSCP 56`, `AF4` `DSCP 32`, `AF3`
    `DSCP 24`, `AF2` `DSCP 16`, `AF1` `DSCP 8`, `BE0` `DSCP 4`, and `BE1`
    `DSCP 0`), create one IPv4 flow to `198.51.100.3` and one IPv6 flow to
    `2001:db8::6` from `<ATE_PORT1>` to `<ATE_PORT2>`. Offer 3% of the slower
    link's line rate per flow (42% combined), keeping the combined load
    **`<= 50%`** of the `<DUT_PORT2>` line rate so that no queue is congested.
*   Before starting traffic, take a baseline `gNMI.Get` of `transmit-pkts`,
    `transmit-octets`, `dropped-pkts`, and `dropped-octets` for every output
    queue on `<DUT_PORT2>`.
*   Wait for ARP (IPv4) and neighbor discovery (IPv6) to resolve on
    `<ATE_PORT1>` and `<ATE_PORT2>`, then start traffic and keep it running
    throughout DP-1.4.1 and both DP-1.4.2 subscription windows. Do not restart
    traffic or reset the baseline between windows.
*   Run the **Streaming Subscription** for every output queue on `<DUT_PORT2>`
    at `sample_interval = 10s` and `30s`.
*   Validate the **Standard Streaming Cadence Verification** for every output
    queue on `<DUT_PORT2>`, and that for queues carrying traffic,
    `transmit-pkts` and `transmit-octets` **strictly increase** between every
    pair of consecutive updates (an unchanged value means a stale update).
*   Stop traffic and confirm all 14 OTG flows explicitly report transmission
    stopped within one shared `60s` deadline. A missing state is not a stop.
    Collect the final per-flow OTG packet counts and sum the
    received packets per queue. Wait for the counters to stabilize by reading
    `transmit-pkts` for every output queue on `<DUT_PORT2>` at a fixed
    `5s` interval, either with `gNMI.Get` or with a `SAMPLE` mode subscription
    (`sample_interval = 5s`, `suppress_redundant = false`), until two
    consecutive reads return the same value and the increase from the baseline
    covers the packets received for that queue. Time out after `60s`. Do not
    rely on a default `TARGET_DEFINED` or `ON_CHANGE` subscription for this
    wait, because it does not emit a second identical value once the counters
    stop changing. Read the final counter values. Both baseline and final
    snapshots use one `gNMI.Get` of type `STATE` each, with all 28 explicit
    paths. A missing leaf is an error, even for an expected zero.
*   Validate that every IPv4 and IPv6 flow has **0% packet loss**, and that
    for each queue the `transmit-pkts` delta (final value minus pre-traffic
    baseline) is **`>=`** the sum of packets received on `<ATE_PORT2>` for the
    IPv4 and IPv6 flows mapped to that queue. Require both `dropped-pkts` and
    `dropped-octets` deltas to be `0`. Check that the `transmit-octets` delta
    is at least the sum of received packets times frame size across the two
    flows. For the Nokia 7250 IXR-10e-gen2cp (J2C+) with `qos_octets`, these
    untagged queues exclude the two MAC addresses and EtherType. Require at
    least `received packets × (frame size − 14)` bytes on that platform.
    J3 and other platforms retain the full-frame requirement. Never infer
    the accounting mode from observed counters. Reject decreases before
    computing unsigned deltas. All streaming, packet and drop checks apply
    unchanged.

### Cleanup

*   **ATE Cleanup**: Stop all active OTG traffic flows on `<ATE_PORT1>` and
    `<ATE_PORT2>`, and close all gNMI subscriptions.
*   **DUT Configuration Teardown**: Register cleanup before each change.
    After a successful Set, restore the affected configuration even if a later
    step fails. Only remove objects created by this test. Use `gNMI.Set` with
    `delete` or `replace` in this order:
    1.  Detach only the test-created QoS interface bindings: the input classifiers on
        `<DUT_PORT1>` and the output queues and `scheduler` scheduler-policy on
        `<DUT_PORT2>` (`/qos/interfaces/interface`). When the parent existed
        before the test, remove only the child entries added by the test.
    2.  Delete the `scheduler` scheduler-policy, the
        `dscp_based_classifier_ipv4` and `dscp_based_classifier_ipv6`
        classifiers, the forwarding-groups, and the queues.
    3.  Remove any default network-instance interface assignments added by
        this test. Leave pre-existing assignments in place.
    4.  Restore the original description, enabled state and any speed
        configured by the test on both ports. Restore the affected IPv4 and
        IPv6 addresses and enabled settings on subinterface `0`. Delete only
        fields or addresses that were absent before setup. If the test created
        subinterface `0`, remove it. Never delete a physical interface or its
        identifying name or mandatory type. Reject a conflicting configured
        type before applying the interface Set.

## Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "port1",
        "config": {"description": "DUT port 1 to ATE port 1", "enabled": true, "name": "port1", "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {
          "subinterface": [
            {
              "index": 0,
              "config": {"index": 0},
              "ipv4": {"addresses": {"address": [{"ip": "198.51.100.0", "config": {"ip": "198.51.100.0", "prefix-length": 31}}]}},
              "ipv6": {"addresses": {"address": [{"ip": "2001:db8::1", "config": {"ip": "2001:db8::1", "prefix-length": 126}}]}}
            }
          ]
        }
      },
      {
        "name": "port2",
        "config": {"description": "DUT port 2 to ATE port 2", "enabled": true, "name": "port2", "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {
          "subinterface": [
            {
              "index": 0,
              "config": {"index": 0},
              "ipv4": {"addresses": {"address": [{"ip": "198.51.100.2", "config": {"ip": "198.51.100.2", "prefix-length": 31}}]}},
              "ipv6": {"addresses": {"address": [{"ip": "2001:db8::5", "config": {"ip": "2001:db8::5", "prefix-length": 126}}]}}
            }
          ]
        }
      }
    ]
  },
  "qos": {
    "classifiers": {
      "classifier": [
        {
          "name": "dscp_based_classifier_ipv4",
          "config": {"name": "dscp_based_classifier_ipv4", "type": "IPV4"},
          "terms": {
            "term": [
              {"id": "0", "config": {"id": "0"}, "conditions": {"ipv4": {"config": {"dscp-set": [0, 1, 2, 3]}}}, "actions": {"config": {"target-group": "target-group-BE1"}}},
              {"id": "1", "config": {"id": "1"}, "conditions": {"ipv4": {"config": {"dscp-set": [4, 5, 6, 7]}}}, "actions": {"config": {"target-group": "target-group-BE0"}}},
              {"id": "2", "config": {"id": "2"}, "conditions": {"ipv4": {"config": {"dscp-set": [8, 9, 10, 11]}}}, "actions": {"config": {"target-group": "target-group-AF1"}}},
              {"id": "3", "config": {"id": "3"}, "conditions": {"ipv4": {"config": {"dscp-set": [16, 17, 18, 19]}}}, "actions": {"config": {"target-group": "target-group-AF2"}}},
              {"id": "4", "config": {"id": "4"}, "conditions": {"ipv4": {"config": {"dscp-set": [24, 25, 26, 27]}}}, "actions": {"config": {"target-group": "target-group-AF3"}}},
              {"id": "5", "config": {"id": "5"}, "conditions": {"ipv4": {"config": {"dscp-set": [32, 33, 34, 35]}}}, "actions": {"config": {"target-group": "target-group-AF4"}}},
              {"id": "6", "config": {"id": "6"}, "conditions": {"ipv4": {"config": {"dscp-set": [48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59]}}}, "actions": {"config": {"target-group": "target-group-NC1"}}}
            ]
          }
        },
        {
          "name": "dscp_based_classifier_ipv6",
          "config": {"name": "dscp_based_classifier_ipv6", "type": "IPV6"},
          "terms": {
            "term": [
              {"id": "0", "config": {"id": "0"}, "conditions": {"ipv6": {"config": {"dscp-set": [0, 1, 2, 3]}}}, "actions": {"config": {"target-group": "target-group-BE1"}}},
              {"id": "1", "config": {"id": "1"}, "conditions": {"ipv6": {"config": {"dscp-set": [4, 5, 6, 7]}}}, "actions": {"config": {"target-group": "target-group-BE0"}}},
              {"id": "2", "config": {"id": "2"}, "conditions": {"ipv6": {"config": {"dscp-set": [8, 9, 10, 11]}}}, "actions": {"config": {"target-group": "target-group-AF1"}}},
              {"id": "3", "config": {"id": "3"}, "conditions": {"ipv6": {"config": {"dscp-set": [16, 17, 18, 19]}}}, "actions": {"config": {"target-group": "target-group-AF2"}}},
              {"id": "4", "config": {"id": "4"}, "conditions": {"ipv6": {"config": {"dscp-set": [24, 25, 26, 27]}}}, "actions": {"config": {"target-group": "target-group-AF3"}}},
              {"id": "5", "config": {"id": "5"}, "conditions": {"ipv6": {"config": {"dscp-set": [32, 33, 34, 35]}}}, "actions": {"config": {"target-group": "target-group-AF4"}}},
              {"id": "6", "config": {"id": "6"}, "conditions": {"ipv6": {"config": {"dscp-set": [48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59]}}}, "actions": {"config": {"target-group": "target-group-NC1"}}}
            ]
          }
        }
      ]
    },
    "forwarding-groups": {
      "forwarding-group": [
        {"name": "target-group-NC1", "config": {"name": "target-group-NC1", "output-queue": "NC1"}},
        {"name": "target-group-AF4", "config": {"name": "target-group-AF4", "output-queue": "AF4"}},
        {"name": "target-group-AF3", "config": {"name": "target-group-AF3", "output-queue": "AF3"}},
        {"name": "target-group-AF2", "config": {"name": "target-group-AF2", "output-queue": "AF2"}},
        {"name": "target-group-AF1", "config": {"name": "target-group-AF1", "output-queue": "AF1"}},
        {"name": "target-group-BE0", "config": {"name": "target-group-BE0", "output-queue": "BE0"}},
        {"name": "target-group-BE1", "config": {"name": "target-group-BE1", "output-queue": "BE1"}}
      ]
    },
    "interfaces": {
      "interface": [
        {
          "interface-id": "port1",
          "config": {"interface-id": "port1"},
          "interface-ref": {"config": {"interface": "port1"}},
          "input": {
            "classifiers": {
              "classifier": [
                {"type": "IPV4", "config": {"name": "dscp_based_classifier_ipv4", "type": "IPV4"}},
                {"type": "IPV6", "config": {"name": "dscp_based_classifier_ipv6", "type": "IPV6"}}
              ]
            }
          }
        },
        {
          "interface-id": "port2",
          "config": {"interface-id": "port2"},
          "interface-ref": {"config": {"interface": "port2"}},
          "output": {
            "queues": {
              "queue": [
                {"name": "NC1", "config": {"name": "NC1"}},
                {"name": "AF4", "config": {"name": "AF4"}},
                {"name": "AF3", "config": {"name": "AF3"}},
                {"name": "AF2", "config": {"name": "AF2"}},
                {"name": "AF1", "config": {"name": "AF1"}},
                {"name": "BE0", "config": {"name": "BE0"}},
                {"name": "BE1", "config": {"name": "BE1"}}
              ]
            },
            "scheduler-policy": {"config": {"name": "scheduler"}}
          }
        }
      ]
    },
    "queues": {
      "queue": [
        {"name": "NC1", "config": {"name": "NC1"}},
        {"name": "AF4", "config": {"name": "AF4"}},
        {"name": "AF3", "config": {"name": "AF3"}},
        {"name": "AF2", "config": {"name": "AF2"}},
        {"name": "AF1", "config": {"name": "AF1"}},
        {"name": "BE0", "config": {"name": "BE0"}},
        {"name": "BE1", "config": {"name": "BE1"}}
      ]
    },
    "scheduler-policies": {
      "scheduler-policy": [
        {
          "name": "scheduler",
          "config": {"name": "scheduler"},
          "schedulers": {
            "scheduler": [
              {
                "sequence": 0,
                "config": {"priority": "STRICT", "sequence": 0},
                "inputs": {
                  "input": [
                    {"id": "NC1", "config": {"id": "NC1", "input-type": "QUEUE", "queue": "NC1", "weight": "200"}},
                    {"id": "AF4", "config": {"id": "AF4", "input-type": "QUEUE", "queue": "AF4", "weight": "100"}}
                  ]
                }
              },
              {
                "sequence": 1,
                "config": {"sequence": 1},
                "inputs": {
                  "input": [
                    {"id": "AF3", "config": {"id": "AF3", "input-type": "QUEUE", "queue": "AF3", "weight": "32"}},
                    {"id": "AF2", "config": {"id": "AF2", "input-type": "QUEUE", "queue": "AF2", "weight": "16"}},
                    {"id": "AF1", "config": {"id": "AF1", "input-type": "QUEUE", "queue": "AF1", "weight": "8"}},
                    {"id": "BE0", "config": {"id": "BE0", "input-type": "QUEUE", "queue": "BE0", "weight": "4"}},
                    {"id": "BE1", "config": {"id": "BE1", "input-type": "QUEUE", "queue": "BE1", "weight": "1"}}
                  ]
                }
              }
            ]
          }
        }
      ]
    }
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## Config paths
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/config/port-speed:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /qos/classifiers/classifier/config/name:
  /qos/classifiers/classifier/config/type:
  /qos/classifiers/classifier/terms/term/actions/config/target-group:
  /qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set:
  /qos/classifiers/classifier/terms/term/conditions/ipv6/config/dscp-set:
  /qos/classifiers/classifier/terms/term/config/id:
  /qos/forwarding-groups/forwarding-group/config/name:
  /qos/forwarding-groups/forwarding-group/config/output-queue:
  /qos/interfaces/interface/config/interface-id:
  /qos/interfaces/interface/input/classifiers/classifier/config/name:
  /qos/interfaces/interface/input/classifiers/classifier/config/type:
  /qos/interfaces/interface/interface-ref/config/interface:
  /qos/interfaces/interface/interface-ref/config/subinterface:
  /qos/interfaces/interface/output/queues/queue/config/name:
  /qos/interfaces/interface/output/scheduler-policy/config/name:
  /qos/queues/queue/config/name:
  /qos/queues/queue/config/queue-id:
  /qos/scheduler-policies/scheduler-policy/config/name:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/priority:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight:

  ## State paths
  /components/component/state/description:
    platform_type: ["CHASSIS"]
  /components/component/state/type:
    platform_type: ["CHASSIS"]
  /interfaces/interface/state/oper-status:
  /qos/classifiers/classifier/state/name:
  /qos/classifiers/classifier/state/type:
  /qos/classifiers/classifier/terms/term/actions/state/target-group:
  /qos/classifiers/classifier/terms/term/conditions/ipv4/state/dscp-set:
  /qos/classifiers/classifier/terms/term/conditions/ipv6/state/dscp-set:
  /qos/classifiers/classifier/terms/term/state/id:
  /qos/forwarding-groups/forwarding-group/state/name:
  /qos/forwarding-groups/forwarding-group/state/output-queue:
  /qos/interfaces/interface/input/classifiers/classifier/state/name:
  /qos/interfaces/interface/input/classifiers/classifier/state/type:
  /qos/interfaces/interface/output/queues/queue/state/dropped-octets:
  /qos/interfaces/interface/output/queues/queue/state/dropped-pkts:
  /qos/interfaces/interface/output/queues/queue/state/name:
  /qos/interfaces/interface/output/queues/queue/state/transmit-octets:
  /qos/interfaces/interface/output/queues/queue/state/transmit-pkts:
  /qos/interfaces/interface/output/scheduler-policy/state/name:
  /qos/queues/queue/state/name:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/id:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/input-type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/queue:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/weight:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/priority:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/sequence:
  /qos/scheduler-policies/scheduler-policy/state/name:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
      Replace:
      Update:
      Delete:
    gNMI.Subscribe:
      sample: true
```

## Required DUT platform

*   FFF
