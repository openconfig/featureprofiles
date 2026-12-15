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

This subtest verifies that the weighted-ECMP weight of a LAG bundle follows the
bandwidth of its *active* members when one member is placed Not-In-Service
(NIS) on the DUT, and that the traffic split across the LAG bundles stays within
a 2% deviation of the active bandwidth ratio.

A member is placed in NIS by setting `forwarding-viable` to `false` on the DUT.
The member stays administratively enabled, operationally `UP` and part of its
LAG bundle, but the DUT must stop transmitting L3 traffic on it and must exclude
it from the effective bandwidth of the bundle
(`/interfaces/interface/aggregation/state/lag-speed`). Because
`load-balancing-weight` is set to `auto`, the IS-IS weight of each LAG bundle is
derived from that effective bandwidth, so the DUT must re-compute the multipath
weights whenever a member enters or leaves NIS.

This subtest differs from RT-2.13.1 and RT-2.13.2 in three ways:

*   Bandwidth is removed by draining the member from the DUT while the link
    stays up, instead of bringing the link down from the ATE.
*   The traffic split must meet an explicit accuracy limit. A split that is only
    approximately proportional, for example 65.97% / 34.03% for an expected
    66.67% / 33.33%, fails.
*   The `lag-speed`, the state of the drained member, and the AFT next-hop
    weights are verified together with the traffic split.

This subtest covers the case of two equal LAG bundles of two members each, in
which placing one member in NIS changes the active bandwidth ratio of the
bundles to 2:1. That case needs five DUT ports (one ingress port and four LAG
members), which this 4-link testbed does not have, so it is covered in two
phases:

*   The drain phase verifies that placing a member in NIS lowers the weight of
    the LAG bundle that holds it, so the 2:1 ratio becomes 1:1.
*   The restore phase verifies the accuracy of a 2:1 split in which the larger
    LAG bundle hashes across two active members and the smaller LAG bundle has
    one active member, which is the forwarding state of the case above.

The deviation of each LAG bundle is computed as follows, using floating-point
values (do not truncate shares to integer percentages):

*   `expected share (%) = lag-speed(LAG) / (lag-speed(LAG1) + lag-speed(LAG2)) x 100`
*   `observed share (%) = packets received on the LAG / packets received on LAG1 and LAG2 x 100`
*   `deviation (%) = |observed share - expected share| / expected share x 100`

A deviation of up to `2.0%` is allowed for each LAG bundle. The resulting
acceptance ranges are:

State                        | Expected share (`LAG1` / `LAG2`) | Accepted `LAG1` share | Accepted `LAG2` share
---------------------------- | -------------------------------- | --------------------- | ---------------------
`port3` in NIS (1:1)         | 50.00% / 50.00%                  | 49.00% - 51.00%       | 49.00% - 51.00%
`port3` restored (2:1)       | 66.67% / 33.33%                  | 65.33% - 68.00%       | 32.67% - 34.00%

### Place a LAG1 member in NIS

*   Stop traffic from RT-2.13.2. Keep the weighted-ECMP configuration from the
    test environment setup (`weighted-ecmp` set to `true` and
    `load-balancing-weight` set to `auto` on `LAG1` and `LAG2`), and keep all
    member interfaces (`port2`, `port3` and `port4`) enabled, so that `LAG1`
    has 2x100G and `LAG2` has 1x100G of active bandwidth.

*   Verify the baseline state before the drain:

    *   `/interfaces/interface[name=port3]/state/forwarding-viable` is `true`.

    *   `/interfaces/interface[name=Port-Channel1]/aggregation/state/lag-speed`
        is `200000` (Mbps) and
        `/interfaces/interface[name=Port-Channel2]/aggregation/state/lag-speed`
        is `100000` (Mbps).

*   Place DUT `port3`, a member of `LAG1`, in NIS by setting
    `/interfaces/interface[name=port3]/config/forwarding-viable` to `false`
    using gNMI `Set`. Do not change the `enabled` or `aggregate-id` leaves of
    `port3`.

### Canonical OC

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

### Verification with the LAG1 member in NIS

*   Verify the state of the drained member and of the LAG bundles using gNMI
    `Subscribe`:

    *   `/interfaces/interface[name=port3]/state/forwarding-viable` is `false`.

    *   `/interfaces/interface[name=port3]/state/oper-status` stays `UP`. NIS
        must not bring the link down.

    *   `/interfaces/interface[name=Port-Channel1]/aggregation/state/member`
        still lists `port3`.

    *   `/interfaces/interface[name=Port-Channel1]/aggregation/state/lag-speed`
        drops to `100000` (Mbps), and
        `/interfaces/interface[name=Port-Channel2]/aggregation/state/lag-speed`
        stays `100000` (Mbps). The expected share is now 50% for each LAG
        bundle.

    *   `/network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/state/load-balancing-weight`
        stays `auto` for `Port-Channel1` and `Port-Channel2`.

    *   `/network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state`
        stays `UP` on `Port-Channel1` and `Port-Channel2`, with no transition
        reported while `port3` enters NIS.

*   Verify that the AFT reflects the re-computed weights, for both address
    families:

    *   Read the next-hop group of `100.64.1.0/24` from
        `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry[prefix=100.64.1.0/24]/state/next-hop-group`,
        and the next-hop group of `2001:db8:64:64::/64` from
        `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry[prefix=2001:db8:64:64::/64]/state/next-hop-group`.

    *   Map each next hop of the group to its egress LAG bundle using
        `/network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface`,
        and read its weight from
        `/network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight`.

    *   The ratio of the `Port-Channel1` weight to the `Port-Channel2` weight
        must be 1:1, within 2%.

*   Restart the flows of RT-2.13.1 in two consecutive measurement windows of 60
    seconds each, so that each address family is evaluated on its own:

    *   Window 1 (IPv4): flows from the 512 IPv4 addresses in `198.18.0.0/23`
        to `100.64.1.0/24`.

    *   Window 2 (IPv6): flows from the 512 IPv6 addresses in
        `2001:db8:99::/119` to `2001:db8:64:64::/64`.

    *   In both windows, vary the UDP source port and the UDP destination port
        across at least 5,000 values each, so that each flow offers more than
        100,000 distinct 5-tuples to the hashing function. This much entropy
        is needed to measure a 2% deviation reliably.

    *   Send fixed-size frames at 10% of the `port1` line rate, which cannot
        congest any active member link in either state of this subtest.

*   For each window, compute the observed share of each LAG bundle from the
    frames received on `ATE2:LAG1` and `ATE2:LAG2`, and from the deltas of
    `/interfaces/interface/state/counters/out-unicast-pkts` on DUT
    `Port-Channel1` and `Port-Channel2`. The test passes this step only if
    all of the following are true, for both IPv4 and IPv6:

    *   The deviation of each LAG bundle is `2.0%` or less, so each of
        `Port-Channel1` and `Port-Channel2` carries between `49.00%` and
        `51.00%` of the traffic. If either LAG bundle is outside this range,
        the test fails.

    *   DUT `port3` does not forward test traffic. The delta of
        `/interfaces/interface[name=port3]/state/counters/out-unicast-pkts`
        is at most `0.1%` of the frames sent by `ATE1:INT` during the window,
        and `port2` carries the whole share of `Port-Channel1`.

    *   Traffic loss is 0% for each flow.

### Restore the LAG1 member from NIS

*   Stop traffic. Return `port3` to service by setting
    `/interfaces/interface[name=port3]/config/forwarding-viable` to `true`
    using gNMI `Set`.

*   Verify the restored state using gNMI `Subscribe`:

    *   `/interfaces/interface[name=port3]/state/forwarding-viable` is `true`
        and `/interfaces/interface[name=port3]/state/oper-status` is `UP`.

    *   `/interfaces/interface[name=Port-Channel1]/aggregation/state/lag-speed`
        returns to `200000` (Mbps), and
        `/interfaces/interface[name=Port-Channel2]/aggregation/state/lag-speed`
        stays `100000` (Mbps). The expected shares are now 66.67% for
        `Port-Channel1` and 33.33% for `Port-Channel2`.

    *   The AFT weight ratio of `Port-Channel1` to `Port-Channel2`, read from
        the same paths as in the NIS verification, is 2:1, within 2%.

    *   The IS-IS adjacencies on `Port-Channel1` and `Port-Channel2` stay `UP`.

### Verification after restoring the LAG1 member

*   Repeat the IPv4 and IPv6 measurement windows with the same flows.

*   For each window, compute the observed shares from the same ATE and DUT
    counters. The test passes this step only if all of the following are true,
    for both IPv4 and IPv6:

    *   The deviation of each LAG bundle is `2.0%` or less: `Port-Channel1`
        carries between `65.33%` and `68.00%` of the traffic and
        `Port-Channel2` carries between `32.67%` and `34.00%`. If either LAG
        bundle is outside its range, the test fails. For example, a split of
        65.97% / 34.03% fails.

    *   Both `port2` and `port3` forward test traffic (the delta of
        `/interfaces/interface/state/counters/out-unicast-pkts` is greater
        than zero on both members).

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
  /interfaces/interface/aggregation/state/member:
  /interfaces/interface/aggregation/state/lag-speed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:

rpcs:
  gnmi:
    gNMI.Subscribe:
    gNMI.Set:
```
