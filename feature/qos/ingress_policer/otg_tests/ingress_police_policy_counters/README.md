# DP-2.7: Policer counters for policy-forwarding rules

## Summary

Verify that a DUT reports conforming and exceeding packet and byte counters for
policers which are applied by policy-forwarding rules.

A policy-forwarding policy of type `MATCH_ACTION_POLICY` is applied to the input
of a subinterface. Each rule polices the traffic it matches with a named policer
and counts it with a named policy-counter. The test covers:

*   A policer and a policy-counter which are shared by an IPv4 rule and an IPv6
    rule.
*   A policer and a policy-counter which are used by a single rule.
*   Rules which match on a destination prefix and rules which match on a
    next-hop-group.
*   Streaming of the counters with a gNMI `SAMPLE` subscription.
*   Counter behavior when rules are removed.

This test validates telemetry. It checks the policer rate only coarsely, see
DP-2.7.3 to DP-2.7.5. The `packets` and `bytes` counters of a policy-counter
are not in the scope of this test.

## Testbed type

*   [`featureprofiles/topologies/atedut_2.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)

## Procedure

### Test environment setup

#### Interfaces

DUT port1 and ATE port1 use a subinterface with VLAN ID 100. DUT port2 and ATE
port2 are untagged. The ports must have a speed of at least 10 Gbps, because
DP-2.7.6 sends 6 Gbps from ATE port1.

| Device | Port  | Subinterface | IPv4 address | IPv6 address        |
| ------ | ----- | ------------ | ------------ | ------------------- |
| DUT    | port1 | 100          | 192.0.2.1/30 | 2001:db8:0:1::1/126 |
| ATE    | port1 | 100          | 192.0.2.2/30 | 2001:db8:0:1::2/126 |
| DUT    | port2 | 0            | 192.0.2.5/30 | 2001:db8:0:2::1/126 |
| ATE    | port2 | 0            | 192.0.2.6/30 | 2001:db8:0:2::2/126 |

#### Routing

Configure the following static routes in the default network instance of the
DUT. All destinations are reached through ATE port2. It is not necessary to
configure the destination networks on the ATE.

| Destination       | Next hop                         |
| ----------------- | -------------------------------- |
| 198.51.100.0/26   | 192.0.2.6                        |
| 2001:db8:100::/64 | 2001:db8:0:2::2                  |
| 198.51.100.64/26  | 192.0.2.6                        |
| 198.51.100.128/26 | next-hop-group `NHG-FALLBACK-V4` |
| 2001:db8:300::/64 | next-hop-group `NHG-FALLBACK-V6` |

Configure two static next-hop-groups:

*   `NHG-FALLBACK-V4` with one next-hop, 192.0.2.6.
*   `NHG-FALLBACK-V6` with one next-hop, 2001:db8:0:2::2.

#### Policers

Configure one policer profile and three policers which reference it.

*   Policer profile `profile-1g` is a single rate policer:
    *   `cir` is 1,000,000,000 bps.
    *   `bc` is 1,500,000 bytes.
    *   The exceed action is `drop`.
    *   `pir` and `be` are not configured.
*   Policers `policer-shared`, `policer-single` and `policer-fallback` reference
    policer profile `profile-1g`.

#### Policy

Configure policy `policer-policy` of type `MATCH_ACTION_POLICY` with three
policy-counters and five rules. Apply the policy to the input of DUT
port1.100.

| Rule | Match                                 | Policer            | Policy-counter |
| ---- | ------------------------------------- | ------------------ | -------------- |
| 10   | IPv4 destination 198.51.100.0/26      | `policer-shared`   | `shared-100`   |
| 20   | IPv6 destination 2001:db8:100::/64    | `policer-shared`   | `shared-100`   |
| 30   | IPv4 destination 198.51.100.64/26     | `policer-single`   | `single-200`   |
| 40   | IPv4 next-hop-group `NHG-FALLBACK-V4` | `policer-fallback` | `fallback-300` |
| 50   | IPv6 next-hop-group `NHG-FALLBACK-V6` | `policer-fallback` | `fallback-300` |

Rules 10 and 20 share one policer, so the IPv4 and IPv6 traffic is policed in
aggregate. Rules 40 and 50 also share one policer.

#### Traffic flows

All flows are sent from ATE port1.100 and are received on ATE port2. All flows
use a frame size of 1000 bytes and a fixed duration of 30 seconds, unless a
subtest specifies a different duration.

| Flow               | Source          | Destination     | Rule | Policy-counter |
| ------------------ | --------------- | --------------- | ---- | -------------- |
| `flow-shared-v4`   | 192.0.2.2       | 198.51.100.1    | 10   | `shared-100`   |
| `flow-shared-v6`   | 2001:db8:0:1::2 | 2001:db8:100::1 | 20   | `shared-100`   |
| `flow-single-v4`   | 192.0.2.2       | 198.51.100.65   | 30   | `single-200`   |
| `flow-fallback-v4` | 192.0.2.2       | 198.51.100.129  | 40   | `fallback-300` |
| `flow-fallback-v6` | 2001:db8:0:1::2 | 2001:db8:300::1 | 50   | `fallback-300` |

#### Counter validation

The subtests use the following steps to validate the counters of a
policy-counter against the flows which are counted by it.

1.  Before the traffic starts, read `conforming-pkts`, `conforming-bytes`,
    `exceeding-pkts` and `exceeding-bytes` of all three policy-counters. The
    DUT must report the counters within 60 seconds.
2.  After the traffic stops, read the counters every 30 seconds until two
    consecutive reads return the same values and the increase of
    `conforming-pkts` plus `exceeding-pkts` accounts for the frames sent by the
    ATE, with a tolerance of 1%. The test fails if this is not the case after
    150 seconds.
3.  Compare the increase of each counter with the ATE flow statistics:
    *   `conforming-pkts` must be equal to the sum of the frames received by the
        ATE for the flows, with a tolerance of 1%.
    *   `exceeding-pkts` must be equal to the sum of the frames lost (sent minus
        received) for the flows, with a tolerance of 1%. If no frames are lost,
        `exceeding-pkts` must not increase.
    *   `conforming-bytes` must be equal to the increase of `conforming-pkts`
        multiplied by the frame size, with a tolerance of 3%. The tolerance
        allows for platforms which count a different number of layer 2 header
        bytes.
    *   `exceeding-bytes` must be equal to the increase of `exceeding-pkts`
        multiplied by the frame size, with a tolerance of 3%.
4.  The counters of a policy-counter which does not count any flow of the
    subtest must not increase.

### DP-2.7.1 - Generate and push the configuration

*   During test setup before running the subtests, generate the DUT
    configuration described in the test environment setup and push it to the DUT
    using gNMI Set with the replace option, verifying that the DUT accepts it.
*   In this subtest, verify that the DUT reports `conforming-pkts`,
    `conforming-bytes`, `exceeding-pkts` and `exceeding-bytes` for all three
    policy-counters within 60 seconds.

The Canonical OC below contains the static next-hop-groups, the static routes
which use them, the policy-counters, rules 10, 20 and 30 and the application of
the policy to the interface. The following configuration is not defined in the
public OpenConfig data models yet and is left out of the Canonical OC:

*   The policer profile, the policers and the `policer` action of all rules.
*   The next-hop-group match of rules 40 and 50, and therefore rules 40 and 50.

#### TODO: https://github.com/openconfig/public/pull/1612 - Add policer-profiles, policers, the policer rule action and policer counters

#### TODO: Add a policy-forwarding rule match on next-hop-group to the OpenConfig data models

#### Canonical OC

```json
{
  "network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "config": {
          "name": "DEFAULT"
        },
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "interface-id": "port1.100",
                "config": {
                  "interface-id": "port1.100",
                  "apply-forwarding-policy": "policer-policy"
                }
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "policy-id": "policer-policy",
                "config": {
                  "policy-id": "policer-policy",
                  "type": "MATCH_ACTION_POLICY"
                },
                "policy-counters": {
                  "policy-counter": [
                    {
                      "name": "shared-100",
                      "config": {
                        "name": "shared-100"
                      }
                    },
                    {
                      "name": "single-200",
                      "config": {
                        "name": "single-200"
                      }
                    },
                    {
                      "name": "fallback-300",
                      "config": {
                        "name": "fallback-300"
                      }
                    }
                  ]
                },
                "rules": {
                  "rule": [
                    {
                      "sequence-id": 10,
                      "config": {
                        "sequence-id": 10
                      },
                      "ipv4": {
                        "config": {
                          "destination-address": "198.51.100.0/26"
                        }
                      },
                      "action": {
                        "config": {
                          "count": "shared-100"
                        }
                      }
                    },
                    {
                      "sequence-id": 20,
                      "config": {
                        "sequence-id": 20
                      },
                      "ipv6": {
                        "config": {
                          "destination-address": "2001:db8:100::/64"
                        }
                      },
                      "action": {
                        "config": {
                          "count": "shared-100"
                        }
                      }
                    },
                    {
                      "sequence-id": 30,
                      "config": {
                        "sequence-id": 30
                      },
                      "ipv4": {
                        "config": {
                          "destination-address": "198.51.100.64/26"
                        }
                      },
                      "action": {
                        "config": {
                          "count": "single-200"
                        }
                      }
                    }
                  ]
                }
              }
            ]
          }
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "STATIC",
              "name": "STATIC",
              "config": {
                "identifier": "STATIC",
                "name": "STATIC"
              },
              "static-routes": {
                "static": [
                  {
                    "prefix": "198.51.100.128/26",
                    "config": {
                      "prefix": "198.51.100.128/26"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-FALLBACK-V4"
                      }
                    }
                  },
                  {
                    "prefix": "2001:db8:300::/64",
                    "config": {
                      "prefix": "2001:db8:300::/64"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-FALLBACK-V6"
                      }
                    }
                  }
                ]
              }
            }
          ]
        },
        "static": {
          "next-hop-groups": {
            "next-hop-group": [
              {
                "name": "NHG-FALLBACK-V4",
                "config": {
                  "name": "NHG-FALLBACK-V4"
                },
                "next-hops": {
                  "next-hop": [
                    {
                      "index": "NHG-FALLBACK-V4-0",
                      "config": {
                        "index": "NHG-FALLBACK-V4-0"
                      }
                    }
                  ]
                }
              },
              {
                "name": "NHG-FALLBACK-V6",
                "config": {
                  "name": "NHG-FALLBACK-V6"
                },
                "next-hops": {
                  "next-hop": [
                    {
                      "index": "NHG-FALLBACK-V6-0",
                      "config": {
                        "index": "NHG-FALLBACK-V6-0"
                      }
                    }
                  ]
                }
              }
            ]
          },
          "next-hops": {
            "next-hop": [
              {
                "index": "NHG-FALLBACK-V4-0",
                "config": {
                  "index": "NHG-FALLBACK-V4-0",
                  "next-hop": "192.0.2.6"
                }
              },
              {
                "index": "NHG-FALLBACK-V6-0",
                "config": {
                  "index": "NHG-FALLBACK-V6-0",
                  "next-hop": "2001:db8:0:2::2"
                }
              }
            ]
          }
        }
      }
    ]
  }
}
```

### DP-2.7.2 - Traffic below the policer rate

*   Send all five flows at the same time, at 100 Mbps per flow.
*   Verify that the ATE reports no packet loss on any flow.
*   Validate the counters of `shared-100` against `flow-shared-v4` and
    `flow-shared-v6`.
*   Validate the counters of `single-200` against `flow-single-v4`.
*   Validate the counters of `fallback-300` against `flow-fallback-v4` and
    `flow-fallback-v6`.

### DP-2.7.3 - Shared policer above the policer rate

*   Send `flow-shared-v4` and `flow-shared-v6` at the same time, at 1 Gbps per
    flow. The total rate is 2 Gbps and the policer rate is 1 Gbps.
*   Verify that the ATE reports a packet loss between 48% and 52% for the sum
    of the two flows.
*   Validate the counters of `shared-100` against `flow-shared-v4` and
    `flow-shared-v6`. The policy-counter must report the sum of the IPv4 and
    IPv6 traffic.

### DP-2.7.4 - Single rule policer above the policer rate

*   Send `flow-single-v4` at 2 Gbps.
*   Verify that the ATE reports a packet loss between 48% and 52% for the
    flow.
*   Validate the counters of `single-200` against `flow-single-v4`.

### DP-2.7.5 - Next-hop-group policer above the policer rate

*   Send `flow-fallback-v4` and `flow-fallback-v6` at the same time, at 1 Gbps
    per flow.
*   Verify that the ATE reports a packet loss between 48% and 52% for the sum
    of the two flows.
*   Validate the counters of `fallback-300` against `flow-fallback-v4` and
    `flow-fallback-v6`.

### DP-2.7.6 - Streaming of the counters with a SAMPLE subscription

*   Send all five flows at the same time for 300 seconds. Use the rates of
    DP-2.7.3, DP-2.7.4 and DP-2.7.5.
*   Immediately after starting the flows, create a gNMI Subscribe RPC with mode
    `STREAM`. Subscribe to `conforming-pkts`, `conforming-bytes`,
    `exceeding-pkts` and `exceeding-bytes` of all policy-counters of policy
    `policer-policy`. Use subscription mode `SAMPLE` with a `sample_interval`
    of 30 seconds.
*   Verify that the first update of all counters is received within 60 seconds,
    and that a sample interval in which every counter is greater than its
    pre-traffic value is received within 120 seconds of creating the
    subscription. Keep the subscription open for 150 seconds after that sample
    interval.
*   Verify that the DUT does not close the Subscribe RPC and does not return an
    error.
*   Verify that the DUT sends an update for each of the four counters of each of
    the three policy-counters in every sample interval, and that the updates of
    consecutive sample intervals are 30 seconds apart, with a tolerance of 10
    seconds.
*   Starting from the first sample interval in which every counter is greater
    than its pre-traffic value, verify that each counter value is greater than
    the value of the previous sample interval.
*   After the traffic stops, create a new gNMI Subscribe RPC and wait for the
    counters as described in step 2 of the counter validation. The test fails
    if the counters are not stable after 210 seconds, which includes 60
    seconds for the first update of the new subscription.

### DP-2.7.7 - Counters when rules are removed

*   Create a gNMI Subscribe RPC as described in DP-2.7.6. Keep it open until
    the last verification of the counters on the subscription.
*   Record the counters of `shared-100`.
*   Delete rule 20 using gNMI Set. Rule 10 still references policer
    `policer-shared` and policy-counter `shared-100`.
*   Send `flow-shared-v4` at 100 Mbps.
*   Verify that no counter value of `shared-100` which is received on the
    subscription is lower than the recorded value.
*   After the traffic stops and the counter values are stable, verify that
    `conforming-pkts` of `shared-100` increased by the number of frames which
    the ATE received for `flow-shared-v4`, with a tolerance of 1%.
*   Delete rule 10 and policy-counter `shared-100` using gNMI Set.
*   Wait for two sample intervals, so that updates which the DUT collected
    before the delete are received.
*   Verify that in each of the next two sample intervals the DUT sends an update
    for the counters of `single-200` and `fallback-300`, and no update for the
    counters of `shared-100`. The DUT may send a delete for the counters of
    `shared-100`. The delete is not validated, because gNMI does not require it
    on a `SAMPLE` subscription.
*   Verify that the DUT does not close the Subscribe RPC and does not return an
    error.
*   Verify that a new gNMI Subscribe RPC with mode `ONCE` returns the counters
    of `single-200` and `fallback-300`, and does not return the counters of
    `shared-100`.

### Cleanup

*   Stop the traffic and the protocols on the ATE.
*   Remove policy `policer-policy` from DUT port1.100 and delete the policy.
*   Delete the policers and the policer profile.
*   Delete the static routes and the static next-hop-groups.
*   Delete the subinterface and the IP addresses of the DUT ports.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # policy-forwarding policy, policy-counters and rules
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/config/name:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/destination-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/destination-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/count:

  # application of the policy to the interface
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-forwarding-policy:

  # TODO: Add policer-profiles, policers, the policer rule action and policer counters, see [public#1612](https://github.com/openconfig/public/pull/1612)
  # /qos/policer-profiles/policer-profile/config/name
  # /qos/policer-profiles/policer-profile/two-rate-three-color/config/cir
  # /qos/policer-profiles/policer-profile/two-rate-three-color/config/bc
  # /qos/policer-profiles/policer-profile/two-rate-three-color/exceed-action/config/drop
  # /qos/policers/policer/config/name
  # /qos/policers/policer/config/policer-profile
  # /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/policer
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/conforming-pkts
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/conforming-bytes
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/exceeding-pkts
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/exceeding-bytes

  # TODO: Add a policy-forwarding rule match on next-hop-group. The path below is provisional, there is no pull request yet.
  # /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/next-hop-group-name

rpcs:
  gnmi:
    gNMI.Set:
      replace: true
      delete: true
    gNMI.Subscribe:
      sample: true
      once: true
```

## Required DUT platform

*   FFF
