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

For each section of configuration below, prepare a `gnmi.SetBatch` with all the
configuration items appended to one `SetBatch`. Then apply the configuration to
the DUT in one `gnmi.Set` using the `replace` option.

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
*   Configure `<ATE_PORT1>` with gateways `198.51.100.0` and `2001:db8::1`, and
    `<ATE_PORT2>` with gateways `198.51.100.2` and `2001:db8::5`.

##### Configure QoS classifiers, queues, and scheduler-policy

*   Configure queues `NC1`, `AF4`, `AF3`, `AF2`, `AF1`, `BE0`, and `BE1`, and
    forwarding-groups `target-group-<QUEUE>` -> `<QUEUE>` for each queue:
    *   `/qos/queues/queue/config/name`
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

### DP-1.4.1
#### Testing output queue counter presence and increment
---

*   Configure ATE port-1 connected to DUT port-1, and ATE port-2 connected to
    DUT port-2, with the relevant IPv4 addresses.
*   Send the traffic with forwarding class NC1, AF4, AF3, AF2, AF1 and BE1 over
    the DUT.
*   Verify that the following telemetry paths exist on the QoS output interface
    of the DUT.
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts`
    *   `/qos/interfaces/interface/output/queues/queue/state/dropped-octets`
*   Start traffic and subscribe to packet counters every 30s. Collect 10 or more
    samples and verify if counters are being incremented for the below path.
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`

### DP-1.4.2
#### Testing output queue counters stream at the subscribed sample interval (IPv4 and IPv6)
---

*   For each forwarding class (`NC1` `DSCP 56`, `AF4` `DSCP 32`, `AF3`
    `DSCP 24`, `AF2` `DSCP 16`, `AF1` `DSCP 8`, `BE0` `DSCP 4`, and `BE1`
    `DSCP 0`), create one IPv4 flow to `198.51.100.3` and one IPv6 flow to
    `2001:db8::6` from `<ATE_PORT1>` to `<ATE_PORT2>`, keeping the combined
    offered load **`<= 50%`** of the `<DUT_PORT2>` line rate so that no queue
    is congested.
*   Before starting traffic, take a baseline `gNMI.Get` of `transmit-pkts`,
    `transmit-octets`, `dropped-pkts`, and `dropped-octets` for every output
    queue on `<DUT_PORT2>`.
*   Wait for ARP (IPv4) and neighbor discovery (IPv6) to resolve on
    `<ATE_PORT1>` and `<ATE_PORT2>`, then start traffic and keep it running
    for both subscription windows.
*   Run the **Streaming Subscription** for every output queue on `<DUT_PORT2>`
    at `sample_interval = 10s` and `30s`.
*   Validate the **Standard Streaming Cadence Verification** for every output
    queue on `<DUT_PORT2>`, and that for queues carrying traffic,
    `transmit-pkts` and `transmit-octets` **strictly increase** between every
    pair of consecutive updates (an unchanged value means a stale update).
*   Stop traffic. Wait for the counters to stabilize by reading
    `transmit-pkts` for every output queue on `<DUT_PORT2>` at a fixed
    `5s` interval, either with `gNMI.Get` or with a `SAMPLE` mode subscription
    (`sample_interval = 5s`, `suppress_redundant = false`), until two
    consecutive reads return the same value, with a timeout of `60s`. Do not
    rely on a default `TARGET_DEFINED` or `ON_CHANGE` subscription for this
    wait, because it does not emit a second identical value once the counters
    stop changing. Then read the final counter values.
*   Validate that every IPv4 and IPv6 flow has **0% packet loss**, and that
    for each queue the `transmit-pkts` delta (final value minus pre-traffic
    baseline) is **`>=`** the sum of packets received on `<ATE_PORT2>` for the
    IPv4 and IPv6 flows mapped to that queue, and the `dropped-pkts` delta is
    `0`.

### Cleanup

*   **ATE Cleanup**: Stop all active OTG traffic flows on `<ATE_PORT1>` and
    `<ATE_PORT2>`, and close all gNMI subscriptions.
*   **DUT Configuration Teardown**: Using `gNMI.Set` with `delete`, remove the
    configuration in the following order so that no object is deleted while
    it is still referenced:
    1.  Detach the QoS interface bindings: the input classifiers on
        `<DUT_PORT1>` and the output queues and `scheduler` scheduler-policy on
        `<DUT_PORT2>` (`/qos/interfaces/interface`).
    2.  Delete the `scheduler` scheduler-policy, the
        `dscp_based_classifier_ipv4` and `dscp_based_classifier_ipv6`
        classifiers, the forwarding-groups, and the queues.
    3.  Remove only the IPv4 and IPv6 addresses on subinterface `0` of
        `<DUT_PORT1>` and `<DUT_PORT2>`. Do not delete the physical
        interfaces.

    This restores the DUT to its pre-test baseline state.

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
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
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
  /qos/interfaces/interface/output/queues/queue/config/name:
  /qos/interfaces/interface/output/scheduler-policy/config/name:
  /qos/queues/queue/config/name:
  /qos/scheduler-policies/scheduler-policy/config/name:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/priority:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight:

  ## State paths
  /qos/classifiers/classifier/state/name:
  /qos/classifiers/classifier/state/type:
  /qos/classifiers/classifier/terms/term/actions/state/target-group:
  /qos/classifiers/classifier/terms/term/conditions/ipv4/state/dscp-set:
  /qos/classifiers/classifier/terms/term/conditions/ipv6/state/dscp-set:
  /qos/classifiers/classifier/terms/term/state/id:
  /qos/forwarding-groups/forwarding-group/state/name:
  /qos/forwarding-groups/forwarding-group/state/output-queue:
  /qos/interfaces/interface/input/classifiers/classifier/state/name:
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
      Delete:
    gNMI.Subscribe:
      sample: true
```

## Required DUT platform

*   FFF
