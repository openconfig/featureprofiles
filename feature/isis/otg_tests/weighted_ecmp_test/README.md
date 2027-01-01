# RT-2.13: Weighted-ECMP for IS-IS

## Summary

This is to ensure that,

*   Implementations can be configured for weighted equal cost multipath (ECMP)
    routing for IS-IS neighbors that are one hop away.

*   When WECMP is enabled, traffic destined to an IS-IS route represented by a
    multipath set of next-hop interfaces will be unequally distributed across
    the interfaces based on their bandwidth.

*   When a member of a LAG bundle is placed Not-In-Service (NIS) on the DUT by
    setting `forwarding-viable` to `false`, the weighted-ECMP weight of that
    LAG bundle follows the bandwidth of its remaining active members, and the
    traffic split across the LAG bundles stays within a 2% deviation of the
    active bandwidth ratio.

## Testbed type

[TESTBED_DUT_ATE_4LINKS](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Topology

LAG1 is made up of 2x100G ports (`port2`, `port3`), and LAG2 is made up of 1x100G port (`port4`). `port1` is a 1x100G singleton interface.

```mermaid
graph LR;
A[ATE1:INT] <-- IS-IS --> B[INT:DUT];
C[DUT:LAG1] <-- IS-IS --> D[LAG1:ATE2];
E[DUT:LAG2] <-- IS-IS --> F[LAG2:ATE2];
```

## Procedure

### Test environment setup

*   Configure 1 interface with 100GE port (`port1`) between DUT and ATE1.
*   Configure 2 aggregate interfaces between DUT and ATE2:
    *   `LAG1` with 2 100GE ports (`port2`, `port3`).
    *   `LAG2` with 1 100GE port (`port4`).
*   Configure IPv4 and IPv6 L2 adjacencies between DUT and ATE interfaces.
    Therefore, DUT will have:
    * 1xIS-IS adjacency with ATE1 `DUT:INT<->ATE1:INT`
    * 2xIS-IS adjacencies between DUT and ATE2:
        * `DUT:LAG1<->ATE2:LAG1`
        * `DUT:LAG2<->ATE2:LAG2`

    * Set ISIS parameters as
        * /network-instances/network-instance/protocols/protocol/isis/global/
            * afi-safi/af/config/afi-name: IPV4, IPV6
            * afi-safi/af/config/safi-name: UNICAST
            * afi-safi/af/config/enabled: true
            * config/level-capability = LEVEL_2
        * /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style = WIDE_METRIC


*   Attach a network with an IPv4 and an IPv6 prefix to ATE2 and have it
    advertise these prefixes over its ISIS peering with the DUT. The DUT in turn
    should advertise these prefixes with ATE1

    *   Please use `IPv4 prefix = 100.64.1.0/24` and `IPv6 prefix =
        2001:db8:64:64::/64`

*   Similarly, attach a different network to ATE1 with IPv4 and IPv6 prefixes
    and advertise the same over ISIS with the DUT.

    *   Please use `IPv4 prefix = 100.64.2.0/24` and `IPv6 prefix =
        2001:db8:64:65::/64`

*   On the DUT, enable WECMP loadbalancing for multipath IS-IS routes and set
    the load-balancing-weight to use LAG bandwidth.

    *   /network-instances/network-instance/protocols/protocol/isis/global/config/weighted-ecmp
        set to `true`

    *   /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/config/load-balancing-weight
        set to `auto`

#### Canonical OC

```json
{
  "openconfig-interfaces:interfaces": {
    "interface": [
      {
        "config": {
          "enabled": true,
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.1",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.1"
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::1"
                    }
                  ]
                }
              }
            }
          ]
        }
      },
      {
        "config": {
          "enabled": true,
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel1"
          }
        },
        "name": "port2"
      },
      {
        "config": {
          "enabled": true,
          "name": "port3",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel1"
          }
        },
        "name": "port3"
      },
      {
        "config": {
          "enabled": true,
          "name": "port4",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        },
        "name": "port4"
      },
      {
        "aggregation": {
          "config": {
            "lag-type": "STATIC"
          }
        },
        "config": {
          "enabled": true,
          "name": "Port-Channel1",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "Port-Channel1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.5",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.5"
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::5",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::5"
                    }
                  ]
                }
              }
            }
          ]
        }
      },
      {
        "aggregation": {
          "config": {
            "lag-type": "STATIC"
          }
        },
        "config": {
          "enabled": true,
          "name": "Port-Channel2",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "Port-Channel2",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.9",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.9"
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::9",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::9"
                    }
                  ]
                }
              }
            }
          ]
        }
      }
    ]
  },
  "openconfig-network-instance:network-instances": {
    "network-instance": [
      {
        "config": {
          "name": "DEFAULT"
        },
        "name": "DEFAULT",
        "protocols": {
          "protocol": [
            {
              "config": {
                "enabled": true,
                "identifier": "openconfig-policy-types:ISIS",
                "name": "DEFAULT"
              },
              "identifier": "openconfig-policy-types:ISIS",
              "isis": {
                "global": {
                  "afi-safi": {
                    "af": [
                      {
                        "afi-name": "openconfig-isis-types:IPV4",
                        "config": {
                          "afi-name": "openconfig-isis-types:IPV4",
                          "enabled": true,
                          "safi-name": "openconfig-isis-types:UNICAST"
                        },
                        "safi-name": "openconfig-isis-types:UNICAST"
                      },
                      {
                        "afi-name": "openconfig-isis-types:IPV6",
                        "config": {
                          "afi-name": "openconfig-isis-types:IPV6",
                          "enabled": true,
                          "safi-name": "openconfig-isis-types:UNICAST"
                        },
                        "safi-name": "openconfig-isis-types:UNICAST"
                      }
                    ]
                  },
                  "config": {
                    "level-capability": "LEVEL_2",
                    "max-ecmp-paths": 2,
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ],
                    "weighted-ecmp": true
                  },
                  "lsp-bit": {
                    "overload-bit": {
                      "config": {
                        "set-bit": false
                      }
                    }
                  }
                },
                "interfaces": {
                  "interface": [
                    {
                      "afi-safi": {
                        "af": [
                          {
                            "afi-name": "openconfig-isis-types:IPV4",
                            "config": {
                              "afi-name": "openconfig-isis-types:IPV4",
                              "enabled": true,
                              "safi-name": "openconfig-isis-types:UNICAST"
                            },
                            "safi-name": "openconfig-isis-types:UNICAST"
                          },
                          {
                            "afi-name": "openconfig-isis-types:IPV6",
                            "config": {
                              "afi-name": "openconfig-isis-types:IPV6",
                              "enabled": true,
                              "safi-name": "openconfig-isis-types:UNICAST"
                            },
                            "safi-name": "openconfig-isis-types:UNICAST"
                          }
                        ]
                      },
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "Port-Channel1"
                      },
                      "interface-id": "Port-Channel1",
                      "interface-ref": {
                        "config": {
                          "interface": "Port-Channel1",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "openconfig-isis-types:IPV4",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV4",
                                    "enabled": true,
                                    "metric": 10,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                },
                                {
                                  "afi-name": "openconfig-isis-types:IPV6",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV6",
                                    "enabled": true,
                                    "metric": 10,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                }
                              ]
                            },
                            "config": {
                              "enabled": true,
                              "level-number": 2
                            },
                            "level-number": 2
                          }
                        ]
                      },
                      "weighted-ecmp": {
                        "config": {
                          "load-balancing-weight": "auto"
                        }
                      }
                    },
                    {
                      "afi-safi": {
                        "af": [
                          {
                            "afi-name": "openconfig-isis-types:IPV4",
                            "config": {
                              "afi-name": "openconfig-isis-types:IPV4",
                              "enabled": true,
                              "safi-name": "openconfig-isis-types:UNICAST"
                            },
                            "safi-name": "openconfig-isis-types:UNICAST"
                          },
                          {
                            "afi-name": "openconfig-isis-types:IPV6",
                            "config": {
                              "afi-name": "openconfig-isis-types:IPV6",
                              "enabled": true,
                              "safi-name": "openconfig-isis-types:UNICAST"
                            },
                            "safi-name": "openconfig-isis-types:UNICAST"
                          }
                        ]
                      },
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "Port-Channel2"
                      },
                      "interface-id": "Port-Channel2",
                      "interface-ref": {
                        "config": {
                          "interface": "Port-Channel2",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "openconfig-isis-types:IPV4",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV4",
                                    "enabled": true,
                                    "metric": 10,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                },
                                {
                                  "afi-name": "openconfig-isis-types:IPV6",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV6",
                                    "enabled": true,
                                    "metric": 10,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                }
                              ]
                            },
                            "config": {
                              "enabled": true,
                              "level-number": 2
                            },
                            "level-number": 2
                          }
                        ]
                      },
                      "weighted-ecmp": {
                        "config": {
                          "load-balancing-weight": "auto"
                        }
                      }
                    }
                  ]
                },
                "levels": {
                  "level": [
                    {
                      "config": {
                        "level-number": 2,
                        "metric-style": "WIDE_METRIC"
                      },
                      "level-number": 2
                    }
                  ]
                }
              },
              "name": "DEFAULT"
            }
          ]
        }
      }
    ]
  },
  "openconfig-routing-policy:routing-policy": {
    "policy-definitions": {
      "policy-definition": [
        {
          "config": {
            "name": "PERMIT-ALL"
          },
          "name": "PERMIT-ALL",
          "statements": {
            "statement": [
              {
                "actions": {
                  "config": {
                    "policy-result": "ACCEPT_ROUTE"
                  }
                },
                "config": {
                  "name": "20"
                },
                "name": "20"
              }
            ]
          }
        }
      ]
    }
  }
}
```

## RT-2.13.1: Equal distribution of traffic

*   Disable one of the member interfaces (`port3`) in `ATE2:LAG1` so both `LAG1`
    and `LAG2` have equal bandwidth (1x100G each).

*   Start flows from IPv4 addresses in `198.18.0.0/23` (512 IPs) to `100.64.1.0/24`

*   Start flows from IPv6 addresses in `2001:db8:99::/119` (512 IPs) to
    `2001:db8:64:64::/64`


### Verification

*   Ensure that the DUT has learnt the routes for prefixes `100.64.1.0/24` and
    `2001:db8:64:64::/64` over ISIS. Following paths:

    *   /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address

*   Ensure that the DUT has learnt routes to the IPv4 and IPv6
    addresses of ATE2. It is expected that these prefixes are reachable via 2
    different Next-Hop addresses corresponding to the `LAG1` and `LAG2`
    interfaces on ATE2.

*   It is expected that the IS-IS instance in DUT will equally distribute the
    traffic received on `DUT:INT` over the LAG bundles corresponding to
    `ATE2:LAG1` and `ATE2:LAG2` when both LAG bundles have the same
    bandwidth available.

    *   Traffic distribution between `DUT:LAG1` and `DUT:LAG2` is expected
        to be ~50% each of the total traffic received on `DUT:INT`.

    *   Check for the following paths

        *   /network-instances/network-instance/protocols/protocol/isis/global/state/weighted-ecmp,
            should be true

        *   /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/state/load-balancing-weight,
            should be auto

        *   /interfaces/interface/state/counters/out-pkts

        *   /interfaces/interface/state/counters/in-pkts

## RT-2.13.2: Unequal distribution of traffic

*   Stop traffic from RT-2.13.1 and re-enable the member interface (`port3`) in
    `ATE2:LAG1` so `LAG1` has 2x100G and `LAG2` has 1x100G.

*   Restart flows from IPv4 addresses in `198.18.0.0/23` (512 IPs) to `100.64.1.0/24`

*   Restart flows from IPv6 addresses in `2001:db8:99::/119` (512 IPs) to
    `2001:db8:64:64::/64`


### Verification

*   It is expected that the IS-IS instance in DUT will unequally distribute the
    traffic received from `ATE1:INT` over the LAG bundles corresponding to
    `ATE2:LAG1` and `ATE2:LAG2`.

    *   Traffic on `DUT:LAG1` is expected to be ~66.7% while traffic on `DUT:LAG2`
        is expected to be ~33.3% of the total traffic received on `DUT:INT`.
        If the traffic is not unequally shared between the DUT LAG
        bundles towards ATE2 then this test is a failure.

    *   Check for the following paths

        *   /interfaces/interface/state/counters/out-pkts

        *   /interfaces/interface/state/counters/in-pkts

## RT-2.13.3: Weighted distribution with a LAG member in NIS

This subtest verifies that when a LAG member is placed Not-In-Service (NIS) on
the DUT, IS-IS weighted-ECMP re-computes the weight of its LAG bundle from the
remaining active bandwidth, and that the traffic split across the LAG bundles
stays within a 2% deviation of the active bandwidth ratio.

A member is placed in NIS by setting `forwarding-viable` to `false`. The member
stays administratively enabled and operationally `UP`, but the DUT must not
transmit L3 packets, including IS-IS PDUs, on it, and the `lag-speed` of its
LAG bundle must exclude it. Because `load-balancing-weight` is `auto`, the
weight of each LAG bundle follows its `lag-speed`. A DUT may omit
`forwarding-viable` (default `true`) and `load-balancing-weight` (default
`auto`) from telemetry while they hold their default values; treat a missing
value as the default.

RT-2.13.1 and RT-2.13.2 only require an approximately proportional split. This
subtest sets an explicit accuracy limit, so that for an expected 66.67% /
33.33% split, a 65.97% / 34.03% split fails.

On this 4-link testbed, the two phases of this subtest verify NIS weight
reduction and 2:1 hashing accuracy separately:

*   Drain phase: placing `port3` in NIS lowers the weight of `LAG1`, so the
    active bandwidth ratio of `LAG1` to `LAG2` changes from 2:1 to 1:1.
*   Restore phase: after `port3` returns to service, the 2:1 split, with `LAG1`
    hashing across two active members and `LAG2` on one, meets the same
    accuracy limit. No member is in NIS during this phase.

A 2:1 split while a member is in NIS, for example with two LAG bundles of two
members each and one member in NIS, needs five DUT ports
(`TESTBED_DUT_ATE_5LINKS`) and is not covered by this subtest.

### Traffic and measurement

These rules apply to both phases:

*   Use the flows of RT-2.13.1 with fixed 1500-byte frames at 10% of the
    `port1` line rate, which does not congest any active member link in either
    phase. Also vary the UDP source and destination ports across at least
    5,000 values each, so that each flow has more than 100,000 distinct
    5-tuples. With less entropy, hashing granularity alone can exceed a 2%
    deviation.
*   Run each phase in two 60-second windows, one for IPv4 and one for IPv6, so
    that each address family is evaluated on its own. Start the windows of a
    phase only after the state checks of that phase pass.
*   Use the delta of every counter over the window (the value at the end minus
    the value at the start), including the ATE LAG RX frame counters, which are
    cumulative across windows.
*   Compute the shares and the deviation of each LAG bundle with floating-point
    values. Do not truncate shares to integer percentages.
    *   `expected share (%) = lag-speed(LAG) / (lag-speed(LAG1) + lag-speed(LAG2)) x 100`
    *   `observed share (%) = frames received on ATE2:LAG / frames received on ATE2:LAG1 and ATE2:LAG2 x 100`
    *   `deviation (%) = |observed share - expected share| / expected share x 100`
*   The expected `lag-speed` of a LAG bundle is the sum of the port speeds of
    its members that are `UP` and forwarding-viable, so that the checks do not
    depend on the port speed of the testbed.
*   The deviation of each LAG bundle must be `2.0%` or less. With members of
    equal speed, the accepted ranges are:

Phase                             | Expected share (`LAG1` / `LAG2`) | Accepted `LAG1` share | Accepted `LAG2` share
--------------------------------- | -------------------------------- | --------------------- | ---------------------
Drain (`port3` in NIS, 1:1)       | 50.00% / 50.00%                  | 49.00% - 51.00%       | 49.00% - 51.00%
Restore (`port3` in service, 2:1) | 66.67% / 33.33%                  | 65.33% - 68.00%       | 32.67% - 34.00%

### Drain phase: place a LAG1 member in NIS

*   Stop the traffic of RT-2.13.2. Keep the configuration of the test
    environment setup, with all members of `LAG1` and `LAG2` enabled, so that
    the active bandwidth ratio of `LAG1` to `LAG2` is 2:1.
*   Before changing `port3`, start an `ON_CHANGE` subscription to
    `adjacency-state` of the IS-IS adjacencies on `LAG1` and `LAG2`, and keep it
    until the end of the restore phase, so that a short flap during the drain
    or the restore is not missed. If the DUT cannot stream `adjacency-state`,
    record the `up-timestamp` of each adjacency instead.
*   Place DUT `port3`, a member of `LAG1`, in NIS by setting
    `/interfaces/interface[name=port3]/config/forwarding-viable` to `false`
    using gNMI `Set`. Do not change the `enabled` or `aggregate-id` leaves of
    `port3`.

#### Canonical OC

```json
{
  "openconfig-interfaces:interfaces": {
    "interface": [
      {
        "config": {
          "forwarding-viable": false,
          "name": "port3"
        },
        "name": "port3"
      }
    ]
  }
}
```

#### Verification with port3 in NIS

*   `/interfaces/interface[name=port3]/state/forwarding-viable` is `false` and
    `/interfaces/interface[name=port3]/state/oper-status` stays `UP`.
*   `/interfaces/interface/aggregation/state/lag-speed` of `LAG1` drops to the
    port speed of `port2`, and the `lag-speed` of `LAG2` stays at the port
    speed of `port4`. For example, both are `100000` Mbps with 100G ports.
*   The AFT reflects the re-computed weights. For each of `100.64.1.0/24` and
    `2001:db8:64:64::/64`:
    *   Re-read the next-hop group of the prefix from
        `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group`
        or
        `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group`.
        Do not reuse the next-hop group read before the drain, because its ID
        can change when the weights change.
    *   Map each next hop of the group to its LAG bundle with
        `/network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface`,
        and read its weight from
        `/network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight`.
    *   The ratio of the `LAG1` weight to the `LAG2` weight is 1:1, within 2%.
*   The IS-IS adjacencies on `LAG1` and `LAG2` stay `UP`: the subscription
    reports no transition, or the `up-timestamp` of each adjacency is
    unchanged.
*   In each traffic window (IPv4 and IPv6):
    *   The deviation of each LAG bundle is `2.0%` or less, so `LAG1` and
        `LAG2` each carry between 49.00% and 51.00% of the traffic.
    *   `port3` carries no test traffic. Over the window, the delta of
        `/interfaces/interface[name=port3]/state/counters/out-unicast-pkts` on
        the DUT is at most 10 packets, and the delta of frames received on ATE
        `port3` is at most 10 frames. Only L2 control frames, such as LLDP, may
        be sent on a member in NIS.
    *   Traffic loss is 0% for each flow.

### Restore phase: return the LAG1 member to service

*   Stop traffic. Return `port3` to service by setting
    `/interfaces/interface[name=port3]/config/forwarding-viable` to `true`
    using gNMI `Set`.

#### Verification with port3 in service

*   `/interfaces/interface[name=port3]/state/forwarding-viable` is `true` and
    `/interfaces/interface[name=port3]/state/oper-status` is `UP`.
*   The `lag-speed` of `LAG1` returns to the sum of the port speeds of `port2`
    and `port3`, and the `lag-speed` of `LAG2` is unchanged.
*   The AFT weight ratio of `LAG1` to `LAG2`, read as in the drain phase after
    re-reading the next-hop group of each prefix, is 2:1, within 2%.
*   The IS-IS adjacencies on `LAG1` and `LAG2` are still `UP`, with no
    transition since the subscription started, or with an unchanged
    `up-timestamp`.
*   In each traffic window (IPv4 and IPv6):
    *   The deviation of each LAG bundle is `2.0%` or less, so `LAG1` carries
        between 65.33% and 68.00% and `LAG2` between 32.67% and 34.00% of the
        traffic. For example, a 65.97% / 34.03% split fails.
    *   `port3` forwards test traffic again: the delta of
        `/interfaces/interface[name=port3]/state/counters/out-unicast-pkts` on
        the DUT is greater than zero.
    *   Traffic loss is 0% for each flow.

### Cleanup

*   Stop all ATE traffic flows and OTG protocols.
*   Restore the disabled member interface (`port3`) in `LAG1` to `UP` state and revert the modified weighted-ECMP configurations so the DUT is returned to its baseline operational state.
*   Set `/interfaces/interface[name=port3]/config/forwarding-viable` back to
    `true`. Register this as a test cleanup so that it also runs when
    RT-2.13.3 fails before `port3` is returned to service.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config Paths ##
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/global/config/weighted-ecmp:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/config/load-balancing-weight:
  /network-instances/network-instance/protocols/protocol/isis/global/config/max-ecmp-paths:
    value: 2
  /interfaces/interface/config/forwarding-viable:
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/ip-prefix:
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/masklength-range:
    value: exact
  /routing-policy/policy-definitions/policy-definition/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/prefix-set:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/match-set-options:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/config/policy-result:
    value: ACCEPT_ROUTE

  ## State Paths ##
  /network-instances/network-instance/protocols/protocol/isis/global/state/weighted-ecmp:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/state/load-balancing-weight:
  /interfaces/interface/state/counters/out-pkts:
  /interfaces/interface/state/counters/in-pkts:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/state/forwarding-viable:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/aggregation/state/lag-speed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/up-timestamp:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:

rpcs:
  gnmi:
    gNMI.Subscribe:
      on_change: true
    gNMI.Set:
```
