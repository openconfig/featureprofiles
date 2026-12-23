# DP-1.10: Mixed strict priority and WRR traffic test

## Summary

Verify that DUT drops AF3, AF2, AF1, BE1 and BE0 before AF4 before NC1 and
forwards AF3, AF2, AF1, BE1 and BE0 based on weight.

Additionally, verify that when only NC1 is a strict priority queue and AF4,
AF3, AF2, AF1, BE1 and BE0 are all WRR queues with unequal weights, the DUT
shares the oversubscribed egress bandwidth strictly according to the configured
WRR weights, so that queues whose weighted share covers their offered load
(including the heavily weighted AF4 queue) experience zero packet loss.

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

    *   We will use 7 traffic classes NC1, AF4, AF3, AF2, AF1, BE1 and BE0.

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

*   Counters should be also verified for each test case:

    *   /qos/interfaces/interface/output/queues/queue/state/transmit-pkts
    *   /qos/interfaces/interface/output/queues/queue/state/dropped-pkts
    *   transmit-pkts should be equal to the number of Rx pkts on Ixia port
    *   dropped-pkts should be equal to diff between the number of Tx and the
        number Rx pkts on Ixia ports

*   Latency:

    *   Should be < 100000ns

## Procedure

*   Connect DUT port-1 to ATE port-1, DUT port-2 to ATE port-2 and DUT port-3 to
    ATE port-3.

*   Configuration:

    *   Configure strict priority queues for NC1 and AF4 with NC1 having higher
        priority.
    *   Configure WRR for AF3, AF2, AF1, BE1 and BE0 with weight 32, 16, 8, 4
        and 1 respectively.

*   Non-oversubscription traffic test case

    Traffic class | Interface1(line rate %) | Interface2(line rate %) | Rx from interface1(%) | Rx from interface2(%)
    ------------- | ----------------------- | ----------------------- | --------------------- | ---------------------
    NC1           | 0.1                     | 0.9                     | 100                   | 100
    Af4           | 18                      | 20                      | 100                   | 100
    AF3           | 16                      | 16                      | 100                   | 100
    AF2           | 8                       | 8                       | 100                   | 100
    AF1           | 4                       | 4                       | 100                   | 100
    BE0           | 2                       | 2                       | 100                   | 100
    BE1           | 0.5                     | 0.5                     | 100                   | 100

*   Oversubscription traffic test case 1

    Traffic class | Interface1(line rate %) | Interface2(line rate %) | Rx from interface1(%) | Rx from interface2(%)
    ------------- | ----------------------- | ----------------------- | --------------------- | ---------------------
    NC1           | 0.1                     | 0.9                     | 100                   | 100
    Af4           | 50                      | 49                      | 100                   | 100
    AF3           | 20                      | 14                      | 0                     | 0
    AF2           | 14                      | 24                      | 0                     | 0
    AF1           | 12                      | 4                       | 0                     | 0
    BE0           | 1                       | 7                       | 0                     | 0
    BE1           | 1                       | 1                       | 0                     | 0

*   Oversubscription traffic test case 2

    Traffic class | Interface1(line rate %) | Interface2(line rate %) | Aggregate throughput(%)
    ------------- | ----------------------- | ----------------------- | -----------------------
    NC1           | 0.1                     | 0.9                     | 100
    Af4           | 18                      | 20                      | 100
    AF3           | 40                      | 24                      | 50
    AF2           | 8                       | 24                      | 50
    AF1           | 12                      | 4                       | 50
    BE0           | 1                       | 7                       | 50
    BE1           | 1                       | 1                       | 50

### Oversubscription traffic test case 3: one strict priority queue and six WRR queues

This test case validates the first queue model listed in the setup section,
where NC1 is the only strict priority queue and AF4, AF3, AF2, AF1, BE1 and BE0
are all scheduled by a single WRR scheduler with unequal weights. Unlike the
previous test cases, AF4 is not protected by strict priority; it must obtain its
bandwidth purely through its WRR weight while other WRR queues are congested.
The test detects devices that do not program the configured OpenConfig WRR
weights faithfully into the forwarding hardware, which shows up as unexpected
packet loss on a queue whose weighted share is larger than its offered load, or
as a throughput split between the congested queues that does not follow the
configured weights.

#### Topology

*   Connect DUT port-1 to ATE port-1, DUT port-2 to ATE port-2 and DUT port-3 to
    ATE port-3. All 3 links run at the same speed (100G or 400G). DUT port-1 and
    DUT port-2 are ingress ports and DUT port-3 is the congested egress port.
*   Use the following addressing:

    Link                  | DUT IPv4          | ATE IPv4          | DUT IPv6           | ATE IPv6
    --------------------- | ----------------- | ----------------- | ------------------ | ------------------
    DUT port-1/ATE port-1 | 198.51.100.0/31   | 198.51.100.1/31   | 2001:db8::1/126    | 2001:db8::2/126
    DUT port-2/ATE port-2 | 198.51.100.2/31   | 198.51.100.3/31   | 2001:db8::5/126    | 2001:db8::6/126
    DUT port-3/ATE port-3 | 198.51.100.4/31   | 198.51.100.5/31   | 2001:db8::9/126    | 2001:db8::a/126

#### DUT configuration

*   Keep the forwarding groups, queues and DSCP classifiers used by the previous
    test cases:

    Traffic class | Forwarding group | Output queue | IPv4/IPv6 DSCP set
    ------------- | ---------------- | ------------ | ------------------
    NC1           | target-group-NC1 | NC1          | 48-59
    AF4           | target-group-AF4 | AF4          | 32-35
    AF3           | target-group-AF3 | AF3          | 24-27
    AF2           | target-group-AF2 | AF2          | 16-19
    AF1           | target-group-AF1 | AF1          | 8-11
    BE0           | target-group-BE0 | BE0          | 4-7
    BE1           | target-group-BE1 | BE1          | 0-3

    *   `/qos/forwarding-groups/forwarding-group/config/name`
    *   `/qos/forwarding-groups/forwarding-group/config/output-queue`
    *   `/qos/queues/queue/config/name`
    *   `/qos/classifiers/classifier/config/name`
    *   `/qos/classifiers/classifier/config/type`
    *   `/qos/classifiers/classifier/terms/term/config/id`
    *   `/qos/classifiers/classifier/terms/term/conditions/ipv4/config/dscp-set`
    *   `/qos/classifiers/classifier/terms/term/conditions/ipv6/config/dscp-set`
    *   `/qos/classifiers/classifier/terms/term/actions/config/target-group`

*   Create a QoS interface entry for DUT port-1, DUT port-2 and DUT port-3, and
    reference the corresponding device interface using
    `/qos/interfaces/interface/config/interface-id` and
    `/qos/interfaces/interface/interface-ref/config/interface`.

*   Apply the IPv4 classifier `dscp_based_classifier_ipv4` (type `IPV4`) and the
    IPv6 classifier `dscp_based_classifier_ipv6` (type `IPV6`) to the input of
    DUT port-1 and DUT port-2 using
    `/qos/interfaces/interface/input/classifiers/classifier/config/type` and
    `/qos/interfaces/interface/input/classifiers/classifier/config/name`.

*   Replace the scheduler policy `scheduler` with the following 2 schedulers
    using gNMI.Set with REPLACE:

    Scheduler sequence | Priority | Input (queue) | Weight
    ------------------ | -------- | ------------- | ------
    0                  | STRICT   | NC1           | 100
    1                  | (WRR)    | AF4           | 48
    1                  | (WRR)    | AF3           | 32
    1                  | (WRR)    | AF2           | 8
    1                  | (WRR)    | AF1           | 4
    1                  | (WRR)    | BE1           | 1
    1                  | (WRR)    | BE0           | 1

    *   `/qos/scheduler-policies/scheduler-policy/config/name`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/sequence`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/config/priority`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/id`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/input-type`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/queue`
    *   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/config/weight`

*   Apply the scheduler policy and the 7 output queues to DUT port-3 using
    `/qos/interfaces/interface/output/scheduler-policy/config/name` and
    `/qos/interfaces/interface/output/queues/queue/config/name`.

*   Some platforms do not support modifying a scheduler policy while it is
    attached to an interface. On such platforms, the egress scheduler policy may
    be detached from DUT port-3 and reattached after it is replaced, or the
    complete `/qos` configuration may be replaced in a single gNMI.Set
    operation. Either approach must result in the configuration shown in the
    Canonical OC below.

#### Configuration verification

Before sending traffic, verify that the DUT reports exactly the configured
scheduler parameters. A mismatch here indicates that the configuration was not
translated as intended and the traffic results below would be invalid.

*   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/state/priority`
    is `STRICT` for sequence 0, whose only input is NC1, and is not set for
    sequence 1.
*   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/weight`
    is exactly 48 for AF4, 32 for AF3, 8 for AF2, 4 for AF1, 1 for BE1 and 1 for
    BE0 in sequence 1.
*   The weight of the NC1 input is not validated. With a single strict priority
    queue the weight has no scheduling effect, and some platforms interpret the
    weight of a strict priority input as a priority level with a restricted
    range.
*   `/qos/scheduler-policies/scheduler-policy/schedulers/scheduler/inputs/input/state/queue`
    matches the configured queue for each input.
*   `/qos/interfaces/interface/output/scheduler-policy/state/name` is
    `scheduler` on DUT port-3.

#### Traffic

*   Configure ATE flows from ATE port-1 and ATE port-2 towards ATE port-3 with a
    fixed frame size of 1000 bytes, a fixed rate and continuous transmission for
    at least 60 seconds. The total offered load is 120.1% of the DUT port-3
    line rate, which forces the WRR scheduler to arbitrate between the 6 WRR
    queues.
*   Run the test case twice: once with IPv4 flows destined to 198.51.100.5 and
    once with IPv6 flows destined to 2001:db8::a. IPv6 flows carry the 6-bit
    DSCP value in the upper 6 bits of the Traffic Class field (Traffic Class =
    DSCP << 2, with the ECN bits set to 0).
*   Enable latency measurement on the ATE flows in store-and-forward mode.
*   Record the queue counters on DUT port-3 before starting traffic so that the
    per-run delta can be calculated.

Traffic class | DSCP | Interface1(line rate %) | Interface2(line rate %) | Expected aggregate egress throughput(% of line rate) | Expected aggregate Rx(% of offered) | Rx from interface1(%) | Rx from interface2(%)
------------- | ---- | ----------------------- | ----------------------- | ---------------------------------------------------- | ----------------------------------- | --------------------- | ---------------------
NC1           | 56   | 0.05                    | 0.05                    | 0.1                                                  | 100                                 | 100                   | 100
AF4           | 32   | 20                      | 20                      | 40                                                   | 100                                 | 100                   | 100
AF3           | 24   | 20                      | 20                      | 40                                                   | 100                                 | 100                   | 100
AF2           | 16   | 5                       | 5                       | 10                                                   | 100                                 | 100                   | 100
AF1           | 8    | 5                       | 5                       | 6.6                                                  | 66                                  | Not checked           | Not checked
BE1           | 0    | 5                       | 5                       | 1.65                                                 | 16.5                                | Not checked           | Not checked
BE0           | 4    | 5                       | 5                       | 1.65                                                 | 16.5                                | Not checked           | Not checked

For the traffic classes that are expected to drop (AF1, BE1 and BE0), only the
aggregate egress throughput across both ingress interfaces is validated. How a
congested queue's bandwidth is divided between the 2 ingress interfaces depends
on the DUT's ingress arbitration (for example, virtual output queue fairness
across forwarding engines) and is outside the scope of this test case.

The expected egress throughput is derived as follows:

1.  NC1 is served first by the strict priority scheduler and consumes 0.1% of
    the line rate, leaving 99.9% for the WRR queues whose weights sum to 94.
2.  The weighted share of AF4 is 48/94 x 99.9% = 51.01%, which is more than
    its offered 40%, so AF4 is fully served. The remaining 59.9% is shared by
    weights summing to 46.
3.  The weighted share of AF3 is 32/46 x 59.9% = 41.67%, which is more than
    its offered 40%, so AF3 is fully served. The remaining 19.9% is shared by
    weights summing to 14.
4.  The weighted share of AF2 is 8/14 x 19.9% = 11.37%, which is more than its
    offered 10%, so AF2 is fully served. The remaining 9.9% is shared by
    weights summing to 6.
5.  AF1 receives 4/6 x 9.9% = 6.6% and BE1 and BE0 each receive 1/6 x 9.9% =
    1.65%.

Note that the weighted share of AF3 (41.67%) is about 4.2% above its offered
load (40%). The NC1 load is kept at 0.1% of the line rate to preserve this
margin. The margin is small by design: it makes the test case sensitive to a
DUT that programs a lower effective weight for AF3 than configured, which shows
up as AF3 packet loss. AF3 drops in this test case must therefore be treated as
a scheduler weight programming defect, not as measurement noise.

#### Verification

*   For each traffic class, calculate the per-run delta of the following DUT
    port-3 queue counters and compare them with the ATE counters. Consistent
    with the previous test cases, octet counters are compared with `>=` because
    platforms differ in whether they include Layer 1 and FCS framing overhead in
    queue octet counters.
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-pkts` is
        greater than or equal to the packets received on ATE port-3 for that
        traffic class. The NC1 queue can additionally carry DUT generated
        control plane traffic (for example LLDP or routing protocol packets).
    *   `/qos/interfaces/interface/output/queues/queue/state/transmit-octets` is
        greater than or equal to the octets received on ATE port-3 for that
        traffic class.
    *   For NC1, AF4, AF3 and AF2,
        `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts` is 0.
    *   For AF1, BE1 and BE0,
        `/qos/interfaces/interface/output/queues/queue/state/dropped-pkts` and
        `/qos/interfaces/interface/output/queues/queue/state/dropped-octets` are
        greater than or equal to the difference between the packets and octets
        transmitted by ATE port-1 and ATE port-2 and received on ATE port-3 for
        that traffic class.
*   Collect the average latency of every flow from the ATE flow metrics. The
    average latency of NC1 flows is used for the pass/fail decision. The latency
    of the WRR flows, including AF4, is recorded for information only, because
    WRR queues are not guaranteed to have low latency under oversubscription.

#### Pass/Fail criteria

The test case passes only if all of the following are true for both the IPv4
run and the IPv6 run:

*   The scheduler state values match the configured values listed in the
    configuration verification step.
*   NC1, AF4, AF3 and AF2 have exactly 0 dropped packets on DUT port-3 and the
    packets received on ATE port-3 equal the packets transmitted by ATE port-1
    and ATE port-2. Any packet loss on these queues fails the test.
*   AF1, BE1 and BE0 have non-zero dropped packets and their aggregate egress
    throughput is within the larger of +/-5% (relative) of the expected
    aggregate egress throughput in the table above or +/-0.5% of the DUT
    port-3 line rate. For example, AF1 must be within 6.1% to 7.1% of the line
    rate, and BE1 and BE0 must each be within 1.15% to 2.15% of the line rate.
    This confirms that the bandwidth is split according to the configured
    weights while tolerating the scheduling granularity of very small weights.
*   The DUT queue counters satisfy the relationships listed in the verification
    step for every traffic class.
*   The average latency of NC1 flows, measured in store-and-forward mode, is
    greater than 0 and less than 100000ns.

#### Cleanup

*   Stop all ATE flows and restore the scheduler policy `scheduler` on the DUT
    to the configuration used by the previous test cases, so that the DUT is
    left in its baseline state regardless of whether the test case passed or
    failed. On platforms that do not support modifying an attached scheduler
    policy, detach and reattach the policy, or replace the complete `/qos`
    configuration, as described in the DUT configuration step.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "name": "port1"
        },
        "name": "port1"
      },
      {
        "config": {
          "name": "port2"
        },
        "name": "port2"
      },
      {
        "config": {
          "name": "port3"
        },
        "name": "port3"
      }
    ]
  },
  "qos": {
    "classifiers": {
      "classifier": [
        {
          "config": {
            "name": "dscp_based_classifier_ipv4",
            "type": "IPV4"
          },
          "name": "dscp_based_classifier_ipv4",
          "terms": {
            "term": [
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-BE1"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [0, 1, 2, 3]
                    }
                  }
                },
                "config": {
                  "id": "0"
                },
                "id": "0"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-BE0"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [4, 5, 6, 7]
                    }
                  }
                },
                "config": {
                  "id": "1"
                },
                "id": "1"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF1"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [8, 9, 10, 11]
                    }
                  }
                },
                "config": {
                  "id": "2"
                },
                "id": "2"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF2"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [16, 17, 18, 19]
                    }
                  }
                },
                "config": {
                  "id": "3"
                },
                "id": "3"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF3"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [24, 25, 26, 27]
                    }
                  }
                },
                "config": {
                  "id": "4"
                },
                "id": "4"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF4"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [32, 33, 34, 35]
                    }
                  }
                },
                "config": {
                  "id": "5"
                },
                "id": "5"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-NC1"
                  }
                },
                "conditions": {
                  "ipv4": {
                    "config": {
                      "dscp-set": [48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59]
                    }
                  }
                },
                "config": {
                  "id": "6"
                },
                "id": "6"
              }
            ]
          }
        },
        {
          "config": {
            "name": "dscp_based_classifier_ipv6",
            "type": "IPV6"
          },
          "name": "dscp_based_classifier_ipv6",
          "terms": {
            "term": [
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-BE1"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [0, 1, 2, 3]
                    }
                  }
                },
                "config": {
                  "id": "0"
                },
                "id": "0"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-BE0"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [4, 5, 6, 7]
                    }
                  }
                },
                "config": {
                  "id": "1"
                },
                "id": "1"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF1"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [8, 9, 10, 11]
                    }
                  }
                },
                "config": {
                  "id": "2"
                },
                "id": "2"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF2"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [16, 17, 18, 19]
                    }
                  }
                },
                "config": {
                  "id": "3"
                },
                "id": "3"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF3"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [24, 25, 26, 27]
                    }
                  }
                },
                "config": {
                  "id": "4"
                },
                "id": "4"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-AF4"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [32, 33, 34, 35]
                    }
                  }
                },
                "config": {
                  "id": "5"
                },
                "id": "5"
              },
              {
                "actions": {
                  "config": {
                    "target-group": "target-group-NC1"
                  }
                },
                "conditions": {
                  "ipv6": {
                    "config": {
                      "dscp-set": [48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59]
                    }
                  }
                },
                "config": {
                  "id": "6"
                },
                "id": "6"
              }
            ]
          }
        }
      ]
    },
    "forwarding-groups": {
      "forwarding-group": [
        {
          "config": {
            "name": "target-group-AF1",
            "output-queue": "AF1"
          },
          "name": "target-group-AF1"
        },
        {
          "config": {
            "name": "target-group-AF2",
            "output-queue": "AF2"
          },
          "name": "target-group-AF2"
        },
        {
          "config": {
            "name": "target-group-AF3",
            "output-queue": "AF3"
          },
          "name": "target-group-AF3"
        },
        {
          "config": {
            "name": "target-group-AF4",
            "output-queue": "AF4"
          },
          "name": "target-group-AF4"
        },
        {
          "config": {
            "name": "target-group-BE0",
            "output-queue": "BE0"
          },
          "name": "target-group-BE0"
        },
        {
          "config": {
            "name": "target-group-BE1",
            "output-queue": "BE1"
          },
          "name": "target-group-BE1"
        },
        {
          "config": {
            "name": "target-group-NC1",
            "output-queue": "NC1"
          },
          "name": "target-group-NC1"
        }
      ]
    },
    "interfaces": {
      "interface": [
        {
          "config": {
            "interface-id": "port1"
          },
          "input": {
            "classifiers": {
              "classifier": [
                {
                  "config": {
                    "name": "dscp_based_classifier_ipv4",
                    "type": "IPV4"
                  },
                  "type": "IPV4"
                },
                {
                  "config": {
                    "name": "dscp_based_classifier_ipv6",
                    "type": "IPV6"
                  },
                  "type": "IPV6"
                }
              ]
            }
          },
          "interface-id": "port1",
          "interface-ref": {
            "config": {
              "interface": "port1"
            }
          }
        },
        {
          "config": {
            "interface-id": "port2"
          },
          "input": {
            "classifiers": {
              "classifier": [
                {
                  "config": {
                    "name": "dscp_based_classifier_ipv4",
                    "type": "IPV4"
                  },
                  "type": "IPV4"
                },
                {
                  "config": {
                    "name": "dscp_based_classifier_ipv6",
                    "type": "IPV6"
                  },
                  "type": "IPV6"
                }
              ]
            }
          },
          "interface-id": "port2",
          "interface-ref": {
            "config": {
              "interface": "port2"
            }
          }
        },
        {
          "config": {
            "interface-id": "port3"
          },
          "interface-id": "port3",
          "interface-ref": {
            "config": {
              "interface": "port3"
            }
          },
          "output": {
            "queues": {
              "queue": [
                {
                  "config": {
                    "name": "AF1"
                  },
                  "name": "AF1"
                },
                {
                  "config": {
                    "name": "AF2"
                  },
                  "name": "AF2"
                },
                {
                  "config": {
                    "name": "AF3"
                  },
                  "name": "AF3"
                },
                {
                  "config": {
                    "name": "AF4"
                  },
                  "name": "AF4"
                },
                {
                  "config": {
                    "name": "BE0"
                  },
                  "name": "BE0"
                },
                {
                  "config": {
                    "name": "BE1"
                  },
                  "name": "BE1"
                },
                {
                  "config": {
                    "name": "NC1"
                  },
                  "name": "NC1"
                }
              ]
            },
            "scheduler-policy": {
              "config": {
                "name": "scheduler"
              }
            }
          }
        }
      ]
    },
    "queues": {
      "queue": [
        {
          "config": {
            "name": "AF1"
          },
          "name": "AF1"
        },
        {
          "config": {
            "name": "AF2"
          },
          "name": "AF2"
        },
        {
          "config": {
            "name": "AF3"
          },
          "name": "AF3"
        },
        {
          "config": {
            "name": "AF4"
          },
          "name": "AF4"
        },
        {
          "config": {
            "name": "BE0"
          },
          "name": "BE0"
        },
        {
          "config": {
            "name": "BE1"
          },
          "name": "BE1"
        },
        {
          "config": {
            "name": "NC1"
          },
          "name": "NC1"
        }
      ]
    },
    "scheduler-policies": {
      "scheduler-policy": [
        {
          "config": {
            "name": "scheduler"
          },
          "name": "scheduler",
          "schedulers": {
            "scheduler": [
              {
                "config": {
                  "priority": "STRICT",
                  "sequence": 0
                },
                "inputs": {
                  "input": [
                    {
                      "config": {
                        "id": "NC1",
                        "input-type": "QUEUE",
                        "queue": "NC1",
                        "weight": "100"
                      },
                      "id": "NC1"
                    }
                  ]
                },
                "sequence": 0
              },
              {
                "config": {
                  "sequence": 1
                },
                "inputs": {
                  "input": [
                    {
                      "config": {
                        "id": "AF4",
                        "input-type": "QUEUE",
                        "queue": "AF4",
                        "weight": "48"
                      },
                      "id": "AF4"
                    },
                    {
                      "config": {
                        "id": "AF3",
                        "input-type": "QUEUE",
                        "queue": "AF3",
                        "weight": "32"
                      },
                      "id": "AF3"
                    },
                    {
                      "config": {
                        "id": "AF2",
                        "input-type": "QUEUE",
                        "queue": "AF2",
                        "weight": "8"
                      },
                      "id": "AF2"
                    },
                    {
                      "config": {
                        "id": "AF1",
                        "input-type": "QUEUE",
                        "queue": "AF1",
                        "weight": "4"
                      },
                      "id": "AF1"
                    },
                    {
                      "config": {
                        "id": "BE1",
                        "input-type": "QUEUE",
                        "queue": "BE1",
                        "weight": "1"
                      },
                      "id": "BE1"
                    },
                    {
                      "config": {
                        "id": "BE0",
                        "input-type": "QUEUE",
                        "queue": "BE0",
                        "weight": "1"
                      },
                      "id": "BE0"
                    }
                  ]
                },
                "sequence": 1
              }
            ]
          }
        }
      ]
    }
  }
}
```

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
  /qos/interfaces/interface/config/interface-id:
  /qos/interfaces/interface/interface-ref/config/interface:
  /qos/interfaces/interface/input/classifiers/classifier/config/type:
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
  /qos/interfaces/interface/state/interface-id:
  /qos/interfaces/interface/interface-ref/state/interface:
  /qos/interfaces/interface/input/classifiers/classifier/state/type:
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
  /qos/interfaces/interface/output/queues/queue/state/transmit-pkts:
  /qos/interfaces/interface/output/queues/queue/state/transmit-octets:
  /qos/interfaces/interface/output/queues/queue/state/dropped-pkts:
  /qos/interfaces/interface/output/queues/queue/state/dropped-octets:

rpcs:
  gnmi:
    gNMI.Set:
      Replace:
    gNMI.Subscribe:
      sample: true
```
