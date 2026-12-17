# DP-1.14: QoS basic test

## Summary

Verify that DUT supports QoS config and forward QoS traffic correctly.

## QoS traffic test setup:

*   Topology:

    *   2 input interfaces and 1 output interface with the same port speed. The
        interface can be a physical interface or LACP bundle interface with the
        same aggregated speed.

    ```
      ATE port 1
          |
         DUT--------ATE port 3
          |
      ATE port 2
    ```

*   Traffic classes:

    *   We will use 7 traffic classes NC1, AF4, AF3, AF2, AF1, BE0 and BE1.

*   Traffic types:

    *   All the traffic tests apply to both IPv4 and IPv6 traffic.

*   Queue types:

    *   NC1 will have strict priority queues
        *   AF4/AF3/AF2/AF1/BE1/BE0 will use WRR queues.
    *   NC1 and AF4 will have strict priority queues with NC1 having higher
        priority.
        *   AF3, AF2, AF1, BE1 and BE0 will use WRR queues.

*   Test results should be independent of the location of interfaces. For
    example, 2 input interfaces and output interface could be located on

    *   Same ASIC-based forwarding engine
    *   Different ASIC-based forwarding engine on same line card
    *   Different ASIC-based forwarding engine on different line cards

*   Test results should be the same for port speeds 100G and 400G.

## Procedure

*   Connect DUT port-1 to ATE port-1, DUT port-2 to ATE port-2 and DUT port-3 to
    ATE port-3.

*   Configuration:

    *   Configure strict priority queues for NC1.
    *   Configure WRR for AF4, AF3, AF2, AF1, BE0 and BE1 with weight 48, 12, 8, 4, 1
        and 1 respectively.

*   Counters should be verified for each test case:

    *   /qos/interfaces/interface/output/queues/queue/state/transmit-pkts
    *   /qos/interfaces/interface/output/queues/queue/state/dropped-pkts
    *   transmit-pkts should be equal to the number of Rx pkts on Ixia port
    *   dropped-pkts should be equal to diff between the number of Tx and the
        number Rx pkts on Ixia ports

*   Latency:

    *   Should be < 100000ns

*   Non-oversubscription traffic test case 1 with 80% of aggregated linerate

     Traffic class | Interface1(line rate %) | Interface2(line rate %) | Rx from interface1(%) | Rx from interface2(%)
    ------------- | ----------------------- | ----------------------- | --------------------- | ---------------------
    NC1           | 3                       | 3                       | 100                   | 100
    Af4           | 24                      | 24                      | 100                   | 100
    AF3           | 6                       | 6                       | 100                   | 100
    AF2           | 4                       | 4                       | 100                   | 100
    AF1           | 2                       | 2                       | 100                   | 100
    BE0           | 0.5                     | 0.5                     | 100                   | 100
    BE1           | 0.5                     | 0.5                     | 100                   | 100

*   Non-oversubscription traffic test case 2 with 98% of aggregated linerate

     Traffic class | Interface1(line rate %) | Interface2(line rate %) | Rx from interface1(%) | Rx from interface2(%)
    ------------- | ----------------------- | ----------------------- | --------------------- | ---------------------
    NC1           | 5                       | 4                       | 100                   | 100
    Af4           | 30                      | 30                      | 100                   | 100
    AF3           | 7.5                     | 7.5                     | 100                   | 100
    AF2           | 4                       | 4                       | 100                   | 100
    AF1           | 2                       | 2                       | 100                   | 100
    BE0           | 0.5                     | 0.5                     | 100                   | 100
    BE1           | 0.5                     | 0.5                     | 100                   | 100

*   Verify that there is no traffic loss

####   DP-1.14.1

*   Run this subtest after the non-oversubscribed 80% and 98% traffic cases
    above (which remain strictly non-oversubscribed with no traffic loss).

*   Generate non-zero egress queue drops across all 7 traffic classes (`NC1`,
    `AF4`, `AF3`, `AF2`, `AF1`, `BE0`, and `BE1`):

    *   For each queue individually, send a short oversubscribed burst from
        both input interfaces toward the output interface (for example, 60%
        line rate on port-1 and 60% line rate on port-2, totaling 120% toward
        port-3, for ~3-5 seconds) so that every queue, including strict
        priority queues, experiences congestion and drops packets.

    *   Verify that `dropped-pkts > 0` and `dropped-octets > 0` are reported on
        all 7 egress queues.

*   Verify periodic telemetry using gNMI `Subscribe` (`STREAM`, `SAMPLE` mode)
    concurrently across the 7 unique egress queues (rather than sequentially
    per flow):

    *   Run twice with a 30-second subscription window—once with a `SAMPLE`
        interval of 10 seconds and once with a `SAMPLE` interval of 15 seconds—
        for the following telemetry paths:

        *   `/qos/interfaces/interface/output/queues/queue/state/transmit-pkts`
        *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets`
        *   `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts`
        *   `/qos/interfaces/interface/output/queues/queue/state/dropped-octets`

    *   Ensure each queue counter streams periodic samples at the selected
        `SAMPLE` interval (at least `(30s / interval) - 1` samples: `>= 2` for
        the 10-second interval and `>= 1` for the 15-second interval).

    *   *(Note: Generating non-zero drop counters verifies real drop-counter
        streaming without requiring platforms to disable default zero
        suppression or restart telemetry daemons mid-test.)*

### Cleanup

*   **ATE cleanup:** Stop all active OTG traffic flows on ATE port-1 and ATE
    port-2, stop emulated protocols if started, and close all gNMI
    subscriptions.

*   **DUT configuration teardown:** Remove the configuration applied during the
    test (registered via `t.Cleanup()` so cleanup runs even on failure) using
    `gNMI.Set` with `delete` in dependency order so no object is deleted while
    still referenced:

    1.  Detach QoS interface bindings (`/qos/interfaces/interface`): input
        classifiers on DUT port-1 and port-2, and output queues and
        scheduler-policy on DUT port-3.
    2.  Delete the test scheduler-policy, IPv4/IPv6 classifiers,
        forwarding-groups, and queues (including any ECN/queue-management
        profile configured for platform deviations).
    3.  Remove only the IPv4 and IPv6 addresses configured on the test
        subinterfaces of DUT port-1, port-2, and port-3. Do not delete the
        physical interfaces.

*   Verify that all modified interface and QoS state is reverted and the DUT is
    restored to its pre-test baseline operational state.

## Config parameter coverage

*   Classifiers

    *   /qos/classifiers/classifier/config/name
    *   /qos/classifiers/classifier/config/type
    *   /qos/classifiers/classifier/terms/term/actions/config/target-group
    *   /qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set
    *   qos/classifiers/classifier/terms/term/conditions/ipv6/config/dscp-set
    *   /qos/classifiers/classifier/terms/term/config/id

*   Forwarding Groups

    *   /qos/forwarding-groups/forwarding-group/config/name
    *   /qos/forwarding-groups/forwarding-group/config/output-queue

*   Queue

    *   /qos/queues/queue/config/name

*   Interfaces

    *   /qos/interfaces/interface/input/classifiers/classifier/config/name
    *   /qos/interfaces/interface/output/queues/queue/config/name
    *   /qos/interfaces/interface/output/scheduler-policy/config/name

*   Scheduler policy

    *   /qos/scheduler-policies/scheduler-policy/config/name
    *   /qos/scheduler-policies/scheduler
        -policy/schedulers/scheduler/config/priority
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/type
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue
    *   /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight

## Telemetry parameter coverage

*   /qos/interfaces/interface/output/queues/queue/state/transmit-pkts
*   /qos/interfaces/interface/output/queues/queue/state/transmit-octets
*   /qos/interfaces/interface/output/queues/queue/state/dropped-pkts
*   /qos/interfaces/interface/output/queues/queue/state/dropped-octets

## Protocol/RPC Parameter Coverage

* gNMI
  * Get
  * Subscribe

## Required DUT platform

* FFF

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC
paths used for test setup are not listed here.

```yaml
paths:
  ## Config paths:
  /qos/forwarding-groups/forwarding-group/config/name:
  /qos/forwarding-groups/forwarding-group/config/output-queue:
  /qos/queues/queue/config/name:
  /qos/classifiers/classifier/config/name:
  /qos/classifiers/classifier/config/type:
  /qos/classifiers/classifier/terms/term/actions/config/target-group:
  /qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set:
  /qos/classifiers/classifier/terms/term/conditions/ipv6/config/dscp-set:
  /qos/classifiers/classifier/terms/term/config/id:
  /qos/interfaces/interface/output/queues/queue/config/name:
  /qos/interfaces/interface/input/classifiers/classifier/config/name:
  /qos/interfaces/interface/output/scheduler-policy/config/name:
  /qos/scheduler-policies/scheduler-policy/config/name:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/priority:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight:

  ## State paths:
  /qos/forwarding-groups/forwarding-group/state/name:
  /qos/forwarding-groups/forwarding-group/state/output-queue:
  /qos/queues/queue/state/name:
  /qos/classifiers/classifier/state/name:
  /qos/classifiers/classifier/state/type:
  /qos/classifiers/classifier/terms/term/actions/state/target-group:
  /qos/classifiers/classifier/terms/term/conditions/ipv4/state/dscp-set:
  /qos/classifiers/classifier/terms/term/conditions/ipv6/state/dscp-set:
  /qos/classifiers/classifier/terms/term/state/id:
  /qos/interfaces/interface/output/queues/queue/state/name:
  /qos/interfaces/interface/input/classifiers/classifier/state/name:
  /qos/interfaces/interface/output/scheduler-policy/state/name:
  /qos/scheduler-policies/scheduler-policy/state/name:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/priority:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/sequence:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/id:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/input-type:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/queue:
  /qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/weight:

rpcs:
  gnmi:
    gNMI.Set:
      Replace: