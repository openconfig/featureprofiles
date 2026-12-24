# IPSEC-1.1: IPsec Underlay and Staging Requirements

## Summary

This test profile defines the baseline underlay network and routing
prerequisites required before establishing IPsec tunnels between peer gateways
using OpenConfig (ATE -- DUT1 --- DUT2 -- ATE).

IPsec suite structure:

*   **IPSEC-1.1.x**: Underlay connectivity and routing prerequisites (static
    aggregate anchoring, IPAM endpoint origination, and eBGPv6 reachability).

*   **IPSEC-1.2.x**: IPsec cryptographic artifacts (keychains, IKEv2/ESP
    proposals, policies, traffic selectors, and profiles).

*   **IPSEC-2.0.x**: IPsec base forwarding in DEFAULT (Tunnel Mode and
    Transport Mode) for IP traffic.

*   **IPSEC-2.1 / IPSEC-2.2 / IPSEC-2.3**: IPsec Tunnel Mode with multi-tenant
    VRF separation (`IPSEC-2.1.1`), edge interface rebinding (`IPSEC-2.2.1`),
    and IPsec-to-MPLSoUDP LSP stitching (`IPSEC-2.3.1`, `IPSEC-2.3.2`).

*   **IPSEC-3.0 (IPSEC-3.1 / IPSEC-3.2 / IPSEC-3.3)**: IPsec Transport Mode
    with multi-tenant VRF separation (`IPSEC-3.1.1`), edge interface rebinding
    (`IPSEC-3.2.1`), and IPsec-to-MPLSoUDP LSP stitching (`IPSEC-3.3.1`,
    `IPSEC-3.3.2`).

## Network Requirements

To support IPsec tunnel establishment and subsequent feature validation, each
IPsec gateway (DUT) MUST satisfy the following conceptual network requirements:

### 1. Routing Domain Scope

*   **Default Instance Scope**: All underlay transport, tunnel endpoint, and
    baseline edge interfaces MUST operate within the default routing instance
    (DEFAULT_INSTANCE).

*   **Deferred VRF Separation**: No tenant VRF separation is configured in
    staging; VRF isolation is layered on top of this underlay in later profiles
    (IPSEC-2.1, IPSEC-3.0).

### 2. Edge Attachment

*   **Dual-Stack 802.1Q Edge Subinterfaces**: Each gateway MUST support
    **dual-stack (IPv4 and IPv6)** Layer-3 attachment toward external/client
    networks over IEEE 802.1Q single-tagged VLAN subinterfaces.

### 3. Gateway Identity and Tunnel Endpoint IPAM

*   **Logical Loopback Identity**: Each gateway MUST expose a logical loopback
    interface decoupled from physical port state, configured with:

    *   **IPv4 Router ID**: An IPv4 host address (/32) serving as a stable
        node/router identifier.

    *   **IPv6 Tunnel Endpoint**: An IPv6 host address (/128) serving as an
        IPsec encap/decap endpoint.

*   **Encap/Decap Aggregate Allocation**: Each gateway MUST own an IPv6
    encap/decap aggregate subnet (/64) from which N /128 tunnel endpoint
    addresses are allocated.

*   **Discard Aggregate Anchoring**: Each gateway MUST anchor its local /64
    encap/decap aggregate with a low-preference discard (DROP) static route
    so the aggregate remains stable for BGP origination while preventing
    forwarding loops for unallocated addresses within the block.

### 4. Inter-Gateway Underlay Transport

*   **Static LAG Underlay Link**: Peer gateways MUST connect over a Layer-3
    **static** aggregated interface (STATIC LAG) carrying IPv6 underlay
    control-plane sessions and, in subsequent tests, encapsulated IPsec
    traffic.

### 5. Underlay Control Plane and Route Origination

*   **Inter-Gateway eBGPv6 Session**: Peer gateways MUST establish an IPv6
    unicast eBGP session across the inter-gateway transport link.

*   **Selective Prefix Origination**: Each gateway MUST selectively originate
    the following IPv6 prefixes into eBGP using explicit prefix-based routing
    policy (rejecting unmatched routes by default):

    *   **Local /64 aggregate** (redistributed from STATIC): propagated as
        an aggregate simulating the gateway's encap/decap IPAM subnet.

    *   **N /128 host routes** (redistributed from DIRECTLY_CONNECTED):
        simulating the multiple individual encap/decap endpoints a gateway can
        host.

    *   **Directly attached IPv6 edge subnet(s)** (redistributed from
        DIRECTLY_CONNECTED): providing baseline remote edge reachability
        across the underlay.

*   **Dynamic Remote Prefix Learning**: Each gateway MUST dynamically learn the
    remote gateway's /64 encap/decap aggregate, /128 decap endpoints, and
    remote edge subnet(s) over eBGP.

*   **Forward-looking tunnel cutover behavior (validated in IPSEC-2.x and IPSEC-3.x)**:
    Decap endpoints are learned dynamically over eBGP in the underlay; when a
    decap point is subsequently selected for IPsec encryption, forwarding for
    protected traffic transitions (swaps) from native underlay routing to be
    routed inside the encrypted IPsec tunnel.

### 6. Baseline Forwarding Readiness

*   **Unencrypted End-to-End Forwarding**: Prior to configuring any IPsec tunnel
    or cryptographic policy, the underlay MUST forward unencrypted IPv6 traffic
    end-to-end between remote edge attachments with zero packet loss.

## Testbed type

*   [topologies/ate_dut1_4links_dut2_ate.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/ate_dut1_4links_dut2_ate.testbed)

## Topology

```text
+--------------------+     +----------------------------------------------------+     +----------------------------------------------------+     +--------------------+
| ATE (Ingress)      |     |             DUT1 (AS 100, RID 1.1.1.1)             |     |             DUT2 (AS 200, RID 2.2.2.2)             |     | ATE (Egress)       |
|                    |     |                                                    |     |                                                    |     |                    |
|                    |     | +------------------------------------------------+ |     | +------------------------------------------------+ |     |                    |
|                    |     | | VRF: DEFAULT (DEFAULT_INSTANCE)                | |     | | VRF: DEFAULT (DEFAULT_INSTANCE)                | |     |                    |
| port1 (VLAN 100)   |     | |                                                | |     | |                                                | |     | port2 (VLAN 100)   |
| 10.1.0.10/24       |     | | port5.100 (V100):                              | |     | |                              port5.100 (V100): | |     | 10.3.0.10/24       |
| 2001:1::10/64      +-----+>|   10.1.0.1/24, 2001:1::1/64                    | |     | |                    10.3.0.2/24, 2001:3::2/64   |<----+-----+ 2001:3::10/64      |
+--------------------+     | |                                                | |     | |                                                | |     +--------------------+
  dot1q VLAN 100           | | Loopback0.0: 1.1.1.1/32, 2001:1:1:1::1/128     | |     | | Loopback0.0: 2.2.2.2/32, 2001:2:2:2::2/128     | |       dot1q VLAN 100
                           | |                                                | |     | |                                                | |
                           | | Encap Subnet (Static -> Null0, AD 254):        | |     | | Decap Subnet (Static -> Null0, AD 254):        | |
                           | |   2001:1:1:1::/64                              | |     | |   2001:2:2:2::/64                              | |
                           | |   Redist: STATIC + CONNECTED -> BGP            | |     | |   Redist: STATIC + CONNECTED -> BGP            | |
                           | |     (2001:1:1:1::/64, ::1/128, 2001:1::/64)    | |     | |     (2001:2:2:2::/64, ::2/128, 2001:3::/64)    | |
                           | |                                                | |     | |                                                | |
                           | | lag1.0 (STATIC LAG, member: port1, untagged)   | |     | | lag1.0 (STATIC LAG, member: port1, untagged)   | |
                           | |   2001:2::1/64 (eBGPv6 -> 2001:2::2)           +-+-----+-+ 2001:2::2/64 (eBGPv6 -> 2001:2::1)           | |
                           | +------------------------------------------------+ | LAG | +------------------------------------------------+ |
                           +----------------------------------------------------+     +----------------------------------------------------+
```

### Interfaces

#### ATE

| Interface | VLAN ID | IPv4 Address | IPv6 Address | Description |
| :--- | :--- | :--- | :--- | :--- |
| port1 | 100 | 10.1.0.10/24 | 2001:1::10/64 | Dual-stack ingress OTG peer |
| port2 | 100 | 10.3.0.10/24 | 2001:3::10/64 | Dual-stack egress OTG peer  |

#### DUT1

| Interface | Subinterface | VLAN ID | Network Instance | IPv4 Address | IPv6 Address | Description |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Loopback0 | 0 | N/A | DEFAULT | 1.1.1.1/32 | 2001:1:1:1::1/128 | Tunnel decap endpoint |
| port5 | 100 | 100 | DEFAULT | 10.1.0.1/24 | 2001:1::1/64 | Dual-stack routed dot1q edge subinterface ATE |
| lag1 (member port1) | 0 | N/A | DEFAULT | N/A | 2001:2::1/64 | inter-DUT LAG towards DUT2 |

#### DUT2

| Interface | Subinterface | VLAN ID | Network Instance | IPv4 Address | IPv6 Address | Description |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| Loopback0 | 0 | N/A | DEFAULT | 2.2.2.2/32 | 2001:2:2:2::2/128 | Tunnel decap endpoint |
| port5 | 100 | 100 | DEFAULT | 10.3.0.2/24 | 2001:3::2/64 | Dual-stack routed dot1q edge subinterface ATE |
| lag1 (member port1) | 0 | N/A | DEFAULT | N/A | 2001:2::2/64 | inter-DUT LAG towards DUT1 |


### IPAM & Static Routes

| Device | Network Instance | Prefix | Next-Hop | Admin Distance (preference) | Description |
| :--- | :--- | :--- | :--- | :--- | :--- |
| DUT1 | DEFAULT | 2001:1:1:1::/64 | Null0 (DROP) | 254 | DUT1 encap aggregate subnet  with a static route to Null0 |
| DUT2 | DEFAULT | 2001:2:2:2::/64 | Null0 (DROP) | 254 | DUT2 encap aggregate subnet  with a static route to Null0 |

### BGP & Redistribution

| Device | Network Instance | ASN | Router ID | Peer Address | Peer ASN | AFI/SAFI | Policy / Redistribution |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| DUT1 | DEFAULT | 100 | 1.1.1.1 | 2001:2::2 | 200 | IPV6_UNICAST | Peer-group EBGP-INTER-DUT-V6 allowing connected and static redistribution via REDIST-IPAM-STATIC-V6 |
| DUT2 | DEFAULT | 200 | 2.2.2.2 | 2001:2::1 | 100 | IPV6_UNICAST | Peer-group EBGP-INTER-DUT-V6 allowing connected and static redistribution via REDIST-IPAM-STATIC-V6 |

## Procedure

### IPSEC-1.1.1 - Underlay Staging, IPAM Route Origination, and Baseline Forwarding

*   **Step 1 - Provision baseline configuration** on DUT1 and DUT2 via
    gNMI.Set and on ATE:port1 and ATE:port2 via OTG, instantiating the
    Topology tables and Canonical OC below:

    *   **Routing Instance**: Operate solely in the DEFAULT (DEFAULT_INSTANCE) network instance.

    *   **Edge Subinterfaces**: Configure dual-stack (IPv4 + IPv6) single-tagged VLAN 100 edge DUT subinterfaces.

    *   **Loopback Interface**: Configure dual-stack Loopback0.

    *   **Aggregate Discard Routes**: Configure low-preference discard (DROP) routes to advertise /64 encap/decap aggregate routes on both DUTs.

    *   **Underlay LAG and eBGPv6**: Configure the inter-DUT STATIC LAG interface as underlay using IPv6 addresses and configure eBGPv6 peering between the DUTs with prefix filtering.

*   **Step 2 - Validate operational state** on DUT1 and DUT2 via
    gNMI.Subscribe:

    *   **Network Instance**: Verify the DEFAULT network instance is present and edge subinterfaces are bound.

    *   **Edge Interfaces**: Verify edge interfaces are operationally UP with VLAN 100.

    *   **LAG Interface**: Verify lag1 is operationally UP with one member.

    *   **Aggregate Advertisement**: Verify encap/decap /64 aggregates are installed and advertised to peer DUTs.

    *   **eBGPv6 Learning**: Verify inter-DUT eBGPv6 reaches ESTABLISHED, and each DUT learns the remote DUT's /64 aggregate, /128 endpoint route, and remote IPv6 edge /64 prefix in BGP.

*   **Step 3 - Validate baseline forwarding readiness**:

    *   **Traffic Generation**: Send an IPv6 OTG flow (ate_port1_to_port2_v6, 1000 fixed packets) from ATE:port1 to ATE:port2.

    *   **Loss Verification**: Verify 0% packet loss (1000 transmitted, 1000 received).

#### DUT1

##### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "DUT1 Port 5 Ingress Subinterface to ATE Port 1",
          "enabled": true,
          "name": "port5",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port5",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 100
              },
              "index": 100,
              "openconfig-if-ip:ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "10.1.0.1",
                        "prefix-length": 24
                      },
                      "ip": "10.1.0.1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "openconfig-if-ip:ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:1::1",
                        "prefix-length": 64
                      },
                      "ip": "2001:1::1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "openconfig-vlan:vlan": {
                "match": {
                  "single-tagged": {
                    "config": {
                      "vlan-id": 100
                    }
                  }
                }
              }
            }
          ]
        }
      },
      {
        "config": {
          "description": "DUT1 Loopback0",
          "enabled": true,
          "name": "Loopback0",
          "type": "iana-if-type:softwareLoopback"
        },
        "name": "Loopback0",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "openconfig-if-ip:ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "1.1.1.1",
                        "prefix-length": 32
                      },
                      "ip": "1.1.1.1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "openconfig-if-ip:ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:1:1:1::1",
                        "prefix-length": 128
                      },
                      "ip": "2001:1:1:1::1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              }
            }
          ]
        }
      },
      {
        "config": {
          "description": "DUT1 Port 1 Inter-DUT LAG Member to DUT2",
          "enabled": true,
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port1",
        "openconfig-if-ethernet:ethernet": {
          "config": {
            "aggregate-id": "lag1"
          }
        }
      },
      {
        "config": {
          "description": "DUT1 Inter-DUT LAG Interface to DUT2",
          "enabled": true,
          "name": "lag1",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "lag1",
        "openconfig-if-aggregate:aggregation": {
          "config": {
            "lag-type": "STATIC"
          }
        },
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "openconfig-if-ip:ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:2::1",
                        "prefix-length": 64
                      },
                      "ip": "2001:2::1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              }
            }
          ]
        }
      }
    ]
  },
  "network-instances": {
    "network-instance": [
      {
        "config": {
          "name": "DEFAULT",
          "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"
        },
        "interfaces": {
          "interface": [
            {
              "config": {
                "id": "port5.100",
                "interface": "port5",
                "subinterface": 100
              },
              "id": "port5.100"
            }
          ]
        },
        "name": "DEFAULT",
        "protocols": {
          "protocol": [
            {
              "config": {
                "identifier": "openconfig-policy-types:STATIC",
                "name": "DEFAULT"
              },
              "identifier": "openconfig-policy-types:STATIC",
              "name": "DEFAULT",
              "static-routes": {
                "static": [
                  {
                    "config": {
                      "prefix": "2001:1:1:1::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "openconfig-local-routing:DROP",
                            "preference": 254
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:1:1:1::/64"
                  }
                ]
              }
            },
            {
              "bgp": {
                "global": {
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                        "config": {
                          "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                          "enabled": true
                        }
                      }
                    ]
                  },
                  "config": {
                    "as": 100,
                    "router-id": "1.1.1.1"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "2001:2::2",
                        "peer-as": 200,
                        "peer-group": "EBGP-INTER-DUT-V6"
                      },
                      "neighbor-address": "2001:2::2"
                    }
                  ]
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                            "apply-policy": {
                              "config": {
                                "export-policy": [
                                  "PERMIT-ALL"
                                ],
                                "import-policy": [
                                  "PERMIT-ALL"
                                ]
                              }
                            },
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "peer-as": 200,
                        "peer-group-name": "EBGP-INTER-DUT-V6"
                      },
                      "peer-group-name": "EBGP-INTER-DUT-V6"
                    }
                  ]
                }
              },
              "config": {
                "enabled": true,
                "identifier": "openconfig-policy-types:BGP",
                "name": "DEFAULT"
              },
              "identifier": "openconfig-policy-types:BGP",
              "name": "DEFAULT"
            },
            {
              "config": {
                "identifier": "openconfig-policy-types:DIRECTLY_CONNECTED",
                "name": "DEFAULT"
              },
              "identifier": "openconfig-policy-types:DIRECTLY_CONNECTED",
              "name": "DEFAULT"
            }
          ]
        },
        "table-connections": {
          "table-connection": [
            {
              "address-family": "openconfig-types:IPV6",
              "config": {
                "address-family": "openconfig-types:IPV6",
                "default-import-policy": "REJECT_ROUTE",
                "disable-metric-propagation": false,
                "dst-protocol": "openconfig-policy-types:BGP",
                "import-policy": [
                  "REDIST-IPAM-STATIC-V6"
                ],
                "src-protocol": "openconfig-policy-types:STATIC"
              },
              "dst-protocol": "openconfig-policy-types:BGP",
              "src-protocol": "openconfig-policy-types:STATIC"
            },
            {
              "address-family": "openconfig-types:IPV6",
              "config": {
                "address-family": "openconfig-types:IPV6",
                "default-import-policy": "REJECT_ROUTE",
                "disable-metric-propagation": false,
                "dst-protocol": "openconfig-policy-types:BGP",
                "import-policy": [
                  "REDIST-IPAM-STATIC-V6"
                ],
                "src-protocol": "openconfig-policy-types:DIRECTLY_CONNECTED"
              },
              "dst-protocol": "openconfig-policy-types:BGP",
              "src-protocol": "openconfig-policy-types:DIRECTLY_CONNECTED"
            }
          ]
        },
        "tables": {
          "table": [
            {
              "address-family": "openconfig-types:IPV6",
              "config": {
                "address-family": "openconfig-types:IPV6",
                "protocol": "openconfig-policy-types:STATIC"
              },
              "protocol": "openconfig-policy-types:STATIC"
            },
            {
              "address-family": "openconfig-types:IPV6",
              "config": {
                "address-family": "openconfig-types:IPV6",
                "protocol": "openconfig-policy-types:DIRECTLY_CONNECTED"
              },
              "protocol": "openconfig-policy-types:DIRECTLY_CONNECTED"
            },
            {
              "address-family": "openconfig-types:IPV6",
              "config": {
                "address-family": "openconfig-types:IPV6",
                "protocol": "openconfig-policy-types:BGP"
              },
              "protocol": "openconfig-policy-types:BGP"
            }
          ]
        }
      }
    ]
  },
  "routing-policy": {
    "defined-sets": {
      "prefix-sets": {
        "prefix-set": [
          {
            "config": {
              "mode": "IPV6",
              "name": "IPAM-STATIC-V6"
            },
            "name": "IPAM-STATIC-V6",
            "prefixes": {
              "prefix": [
                {
                  "config": {
                    "ip-prefix": "2001:1:1:1::/64",
                    "masklength-range": "exact"
                  },
                  "ip-prefix": "2001:1:1:1::/64",
                  "masklength-range": "exact"
                },
                {
                  "config": {
                    "ip-prefix": "2001:1:1:1::1/128",
                    "masklength-range": "exact"
                  },
                  "ip-prefix": "2001:1:1:1::1/128",
                  "masklength-range": "exact"
                },
                {
                  "config": {
                    "ip-prefix": "2001:1::/64",
                    "masklength-range": "exact"
                  },
                  "ip-prefix": "2001:1::/64",
                  "masklength-range": "exact"
                }
              ]
            }
          }
        ]
      }
    },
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
                  "name": "accept-all"
                },
                "name": "accept-all"
              }
            ]
          }
        },
        {
          "config": {
            "name": "REDIST-IPAM-STATIC-V6"
          },
          "name": "REDIST-IPAM-STATIC-V6",
          "statements": {
            "statement": [
              {
                "actions": {
                  "config": {
                    "policy-result": "ACCEPT_ROUTE"
                  }
                },
                "conditions": {
                  "match-prefix-set": {
                    "config": {
                      "match-set-options": "ANY",
                      "prefix-set": "IPAM-STATIC-V6"
                    }
                  }
                },
                "config": {
                  "name": "match-ipam-v6"
                },
                "name": "match-ipam-v6"
              },
              {
                "actions": {
                  "config": {
                    "policy-result": "REJECT_ROUTE"
                  }
                },
                "config": {
                  "name": "reject-others"
                },
                "name": "reject-others"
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

```yaml
paths:
  /interfaces/interface/config/name:
  /interfaces/interface/config/description:
  /interfaces/interface/config/type:
  /interfaces/interface/state/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/aggregation/state/lag-type:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/ethernet/state/aggregate-id:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/vlan/match/single-tagged/config/vlan-id:
  /interfaces/interface/subinterfaces/subinterface/vlan/match/single-tagged/state/vlan-id:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/state/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/state/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/prefix-length:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/state/name:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/interfaces/interface/state/interface:
  /network-instances/network-instance/interfaces/interface/state/subinterface:
  /network-instances/network-instance/protocols/protocol/config/enabled:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/router-id:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/config/peer-group-name:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/apply-policy/config/import-policy:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/apply-policy/config/export-policy:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-group:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/rib/afi-safis/afi-safi/ipv6-unicast/loc-rib/routes/route/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/preference:
  /network-instances/network-instance/table-connections/table-connection/config/src-protocol:
  /network-instances/network-instance/table-connections/table-connection/config/dst-protocol:
  /network-instances/network-instance/table-connections/table-connection/config/address-family:
  /network-instances/network-instance/table-connections/table-connection/config/import-policy:
  /network-instances/network-instance/table-connections/table-connection/config/default-import-policy:
  /network-instances/network-instance/table-connections/table-connection/config/disable-metric-propagation:
  /network-instances/network-instance/table-connections/table-connection/state/import-policy:
  /routing-policy/defined-sets/prefix-sets/prefix-set/config/name:
  /routing-policy/defined-sets/prefix-sets/prefix-set/config/mode:
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/ip-prefix:
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/masklength-range:
  /routing-policy/policy-definitions/policy-definition/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/prefix-set:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/match-set-options:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/config/policy-result:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```

## Cleanup

All configurations and state changes introduced during this test (including the
static LAG interfaces, loopback interfaces, edge VLAN subinterfaces, static
routes, routing policies, and eBGPv6 configurations) must be completely
reverted, restoring the DUTs to their baseline operational state.

## Required Minimum DUT platform

*   KNE
