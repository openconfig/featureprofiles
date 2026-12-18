# P4RT-5.3: Traceroute: PacketIn With VRF Selection

## Summary

Test FRR behaviors with VRF selection scenarios.

## Topology

-   ATE port-1 <------> port-1 DUT (test ingress + NH#15 for 203.0.113.2)
-   DUT port-2 <------> port-2 ATE (NH#11 for 203.0.113.1)
-   DUT port-3 <------> port-3 ATE (NH#12 for 203.0.113.1)
-   DUT port-4 <------> port-4 ATE (NH#13 for 203.0.113.1 + backup NH#14, NH#16 + IS-IS/iBGP + DEFAULT VRF egress)

## Baseline setup

*   Setup equivalent to [TE-17.1 vrf_policy_driven_te](https://github.com/openconfig/featureprofiles/blob/main/feature/gribi/otg_tests/vrf_policy_driven_te/README.md) mapped onto 4 links (`NH#11` on port-2, `NH#12` on port-3, `NH#13`/`NH#14`/`NH#16` on port-4, `NH#15` on port-1), including gRIBI programming.

*   Install a BGP route resolved by ISIS in default VRF to route traffic out of DUT port-4 for 203.0.113.0.

*   Enable the P4RT server on the device.

*   Connect a P4RT client and configure the forwarding pipeline. Install P4RT table entries required for traceroute.
	These are located in [p4rt_utils.go] (https://github.com/openconfig/featureprofiles/blob/main/internal/p4rtutils/p4rtutils.go)
	p4rtutils.ACLWbbIngressTableEntryGet(packetIO.GetTableEntry(delete, isIPv4))


## Procedure

At the start of each of the following scenarios, ensure:

*   All ports are up and baseline is reset as above.

Unless otherwise specified, all the tests below should use traffic with
`dscp_encap_a_1` referenced int he VRF selection policy.

Each flow sends 1,000 packets. Tests 1 and 3 split the 50 packets per second
across four flows to increase the hash sample size. UDP source and destination
ports use separate, deterministically shuffled lists of distinct
values from 1024 through 65535. Outer and inner UDP headers use different
seeds, so their port sequences do not advance in lockstep. IP addresses, DSCP,
protocols, and TTL/Hop-Limit remain fixed as required by each policy scenario.
Weighted egress distribution is still checked against the agreed 0.02
absolute tolerance, inclusive at both boundaries. The comparison adds the
tolerance to the smaller ratio to avoid floating-point cancellation at an
exact 2-percentage-point difference; no additional tolerance is added.
PacketIn delivery and metadata checks remain enabled.

OTG transmit-counter verification allows up to three minutes per flow for
statistics snapshots to become available. Missing telemetry is reported
separately from an observed short transmit count. After stopping traffic,
counters must remain unchanged for two seconds within another bounded
three-minute wait; resets and short final counts fail before PacketIn
validation. These waits do not change traffic volume or acceptance thresholds.

### Test-1

Tests that traceroute with TTL=1 for a packet that would match the VRF
selection policy for encap has target_egress_port set based on the
encap VRF.

*   Send packets to DUT port-1 with outer packet header TTL=1. The outer v4 header has the destination
    addresses 138.0.11.8. verify that packets with TTL=1 are received by the client.

*   Verify that the punted packets have both ingress_port and target_egress_port metadata set.

The distribution of packets should have target_egress_port set with port2 1.56% of
the time, port3 4.68%, port4 18.75% and port1 75%.

### Test-2

Tests that traceroute with TTL=1 for a packet that would match the VRF
selection policy for default has target_egress_port set based on the
default VRF.

*   Send packets to DUT port-1 with packet TTL=1. The v4 header has the destination
    address 203.0.113.0.  Verify that packets with TTL=1 are received by the client.
*   Verify that the packets have both ingress_port and target_egress_port metadata set.
target_egress_port should be dut port 4.


### Test-3

Tests that a packet punted due to TTL=1 for a packet that would
otherwise hit a transit VRF has target_egress_port set based on that
transit VRF.

*   Send 4in4 (IP protocol 4) and 6in4 (IP protocol 41) packets to DUT port-1 where
    *   The outer v4 header has the destination address 203.0.113.1.
    *   The outer v4 header has the source address ipv4_outer_src_111.
    *   The outer v4 header has DSCP value has `dscp_encap_no_match` and `dscp_encap_match`
	*   The outer v4 header has TTL=1
*  Verify that the punted packets have both ingress_port and
   target_egress_port metadata set.  target_egress_port should be set
   to on DUT port-2, port-3, and port-4 per the heirarchical weight.

### Test-4 (TBD)

Tests that traceroute respects transit FRR.

### Test-5 (TBD)

Tests that traceroute respects transit FRR when the backup is also unviable.

### Test-6

Tests that traceroute respects decap rules.

1.  Using gRIBI to install the following entries in the `DECAP_TE_VRF`:

    ```
    IPv4Entry {192.51.100.1/24 (DECAP_TE_VRF)} -> NHG#3001 (DEFAULT VRF) -> {
        {NH#3001, DEFAULT VRF, weight:1}
    }
    NH#3001 -> {
        decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
    }

    ```

2.  Apply vrf selection policy `vrf_selection_policy_w` to DUT port-1.

3.  Send the following 6in4 and 4in4 flows to DUT port-1:

    ```
    * inner_src: `ipv4_inner_src`
    * inner_dst: `ipv4_inner_encap_match`
    * dscp: `dscp_encap_no_match`
    * outer_src: `ipv4_outer_src_111`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_no_match`
    * proto: `4`
	* outer TTL: `1`

    * inner_src: `ipv6_inner_src`
    * inner_dst: `ipv6_inner_encap_match`
    * dscp: `dscp_encap_no_match`
    * outer_src: `ipv4_outer_src_111`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_no_match`
    * proto: `41`
	* outer TTL: `1`
    ```

4.  Verify that all punted packets:
    *   Have ingress_port and target_egress_port metadata set
    *   target_egress_port is set to DUT port-4 per the hierarchical weight.

6.  Change the subnet mask from /24 and repeat the test for the masks  /32, /22, and /28 and verify again that the packets are punted correctly.


### Test-7 (TBD)

Encap failure cases (TBD on confirmation)

### Test-8 (TBD)

Tests that traceroute for a packet with a route lookup miss has an unset target_egress_port.

### Test-9, decap the encap

1.  Using gRIBI to install the following entries in the `DECAP_TE_VRF`:

    ```
    IPv4Entry {192.51.100.1/24 (DECAP_TE_VRF)} -> NHG#3001 (DEFAULT VRF) -> {
        {NH#3001, DEFAULT VRF, weight:1}
    }
    NH#3001 -> {
        decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
    }
    ```

2.  Apply vrf selection policy `vrf_selection_policy_w` to DUT port-1.

3.  Send the following packets to DUT port-1:

    ```
    * inner_src: `ipv4_inner_src`
    * inner_dst: `ipv4_inner_encap_match`
    * dscp: `dscp_encap_a_1`
    * outer_src: `ipv4_outer_src_222`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_a_1`
    * proto: `4`
    * outer TTL: '1'
    ```

    ```
    * inner_src: `ipv6_inner_src`
    * inner_dst: `ipv6_inner_encap_match`
    * dscp: `dscp_encap_a_1`
    * outer_src: `ipv4_outer_src_111`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_a_1`
    * proto: `41`
	* outer TTL: `1`
    ```

4.  We should expect that all punted packets:
    *   Have ingress_port and target_egress_port metadata set
    *   target_egress_port is set to DUT port-2, port-3, port-4 and port-1 per the hierarchical weight.

5.  Send the following packets to DUT port -1

    ```
    * inner_src: `ipv4_inner_src`
    * inner_dst: `ipv4_inner_encap_match`
    * dscp: `dscp_encap_b_1`
    * outer_src: `ipv4_outer_src_111`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_b_1`
    * proto: `4`

    * inner_src: `ipv6_inner_src`
    * inner_dst: `ipv6_inner_encap_match`
    * dscp: `dscp_encap_b_1`
    * outer_src: `ipv4_outer_src_222`
    * outer_dst: `ipv4_outer_decap_match`
    * dscp: `dscp_encap_b_1`
    * proto: `41`
    ```

6.  Verify that all punted packets:
    *   Have ingress_port and target_egress_port metadata set
    *   target_egress_port is set to DUT port-2, port-3, port-4 and port-1 per the hierarchical weight.

## Config Parameter Coverage

*   network-instances/network-instance/name
*   network-instances/network-instance/policy-forwarding/policies/policy/policy-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/sequence-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/post-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-fallback-network-instance

## Telemetry Parameter Coverage

*   network-instances/network-instance/name
*   network-instances/network-instance/policy-forwarding/policies/policy/policy-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/sequence-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/post-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-fallback-network-instance

## Canonical OC

```json
{
  "components": {
    "component": [
      {
        "config": {
          "name": "P4RT_NODE"
        },
        "integrated-circuit": {
          "config": {
            "node-id": "1"
          }
        },
        "name": "P4RT_NODE"
      }
    ]
  },
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "dutPort1",
          "enabled": true,
          "id": 10,
          "name": "port1",
          "type": "ethernetCsmacd"
        },
        "name": "port1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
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
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::192:0:2:1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::192:0:2:1"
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
          "description": "dutPort2",
          "enabled": true,
          "id": 11,
          "name": "port2",
          "type": "ethernetCsmacd"
        },
        "name": "port2",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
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
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::192:0:2:5",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::192:0:2:5"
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
          "description": "dutPort3",
          "enabled": true,
          "id": 12,
          "name": "port3",
          "type": "ethernetCsmacd"
        },
        "name": "port3",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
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
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::192:0:2:9",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::192:0:2:9"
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
          "description": "dutPort4",
          "enabled": true,
          "id": 13,
          "name": "port4",
          "type": "ethernetCsmacd"
        },
        "name": "port4",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.13",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.13"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::192:0:2:d",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::192:0:2:d"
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
          "description": "Loopback ip",
          "enabled": true,
          "name": "lo0",
          "type": "softwareLoopback"
        },
        "name": "lo0",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "203.0.113.11",
                        "prefix-length": 32
                      },
                      "ip": "203.0.113.11"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::203:0:113:1",
                        "prefix-length": 128
                      },
                      "ip": "2001:db8::203:0:113:1"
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
          "name": "DECAP_TE_VRF",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "DECAP_TE_VRF"
      },
      {
        "config": {
          "name": "ENCAP_TE_VRF_A",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "ENCAP_TE_VRF_A"
      },
      {
        "config": {
          "name": "ENCAP_TE_VRF_B",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "ENCAP_TE_VRF_B"
      },
      {
        "config": {
          "name": "ENCAP_TE_VRF_C",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "ENCAP_TE_VRF_C"
      },
      {
        "config": {
          "name": "ENCAP_TE_VRF_D",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "ENCAP_TE_VRF_D"
      },
      {
        "config": {
          "name": "TE_VRF_111",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "TE_VRF_111"
      },
      {
        "config": {
          "name": "TE_VRF_222",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "TE_VRF_222"
      },
      {
        "config": {
          "name": "REPAIR_VRF",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "REPAIR_VRF"
      },
      {
        "config": {
          "name": "DEFAULT",
          "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"
        },
        "interfaces": {
          "interface": [
            {
              "config": {
                "id": "port1",
                "interface": "port1",
                "subinterface": 0
              },
              "id": "port1"
            },
            {
              "config": {
                "id": "port2",
                "interface": "port2",
                "subinterface": 0
              },
              "id": "port2"
            },
            {
              "config": {
                "id": "port3",
                "interface": "port3",
                "subinterface": 0
              },
              "id": "port3"
            },
            {
              "config": {
                "id": "port4",
                "interface": "port4",
                "subinterface": 0
              },
              "id": "port4"
            },
            {
              "config": {
                "id": "lo0",
                "interface": "lo0",
                "subinterface": 0
              },
              "id": "lo0"
            }
          ]
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "config": {
                  "apply-vrf-selection-policy": "vrf_selection_policy_c",
                  "interface-id": "port1"
                },
                "interface-id": "port1",
                "interface-ref": {
                  "config": {
                    "interface": "port1",
                    "subinterface": 0
                  }
                }
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "vrf_selection_policy_c",
                  "type": "VRF_SELECTION_POLICY"
                },
                "policy-id": "vrf_selection_policy_c",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 1
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [10, 18],
                          "protocol": 4,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 1
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 2
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [10, 18],
                          "protocol": 41,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 2
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 3
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [10, 18],
                          "protocol": 4,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 3
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 4
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [10, 18],
                          "protocol": 41,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 4
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 5
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [20, 28],
                          "protocol": 4,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 5
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 6
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [20, 28],
                          "protocol": 41,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 6
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 7
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [20, 28],
                          "protocol": 4,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 7
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 8
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [20, 28],
                          "protocol": 41,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 8
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 9
                      },
                      "ipv4": {
                        "config": {
                          "protocol": 4,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 9
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_222",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 10
                      },
                      "ipv4": {
                        "config": {
                          "protocol": 41,
                          "source-address": "198.51.100.222/32"
                        }
                      },
                      "sequence-id": 10
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 11
                      },
                      "ipv4": {
                        "config": {
                          "protocol": 4,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 11
                    },
                    {
                      "action": {
                        "config": {
                          "decap-fallback-network-instance": "TE_VRF_111",
                          "decap-network-instance": "DECAP_TE_VRF",
                          "post-decap-network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 12
                      },
                      "ipv4": {
                        "config": {
                          "protocol": 41,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 12
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 13
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [10, 18]
                        }
                      },
                      "sequence-id": 13
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 14
                      },
                      "ipv6": {
                        "config": {
                          "dscp-set": [10, 18]
                        }
                      },
                      "sequence-id": 14
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 15
                      },
                      "ipv4": {
                        "config": {
                          "dscp-set": [20, 28]
                        }
                      },
                      "sequence-id": 15
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_B"
                        }
                      },
                      "config": {
                        "sequence-id": 16
                      },
                      "ipv6": {
                        "config": {
                          "dscp-set": [20, 28]
                        }
                      },
                      "sequence-id": 16
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 17
                      },
                      "sequence-id": 17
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
              "config": {
                "enabled": true,
                "identifier": "ISIS",
                "name": "DEFAULT"
              },
              "identifier": "ISIS",
              "isis": {
                "global": {
                  "afi-safi": {
                    "af": [
                      {
                        "afi-name": "IPV4",
                        "config": {
                          "afi-name": "IPV4",
                          "enabled": true,
                          "safi-name": "UNICAST"
                        },
                        "safi-name": "UNICAST"
                      },
                      {
                        "afi-name": "IPV6",
                        "config": {
                          "afi-name": "IPV6",
                          "enabled": true,
                          "safi-name": "UNICAST"
                        },
                        "safi-name": "UNICAST"
                      }
                    ]
                  },
                  "config": {
                    "level-capability": "LEVEL_2",
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ]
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
                            "afi-name": "IPV4",
                            "config": {
                              "afi-name": "IPV4",
                              "enabled": true,
                              "safi-name": "UNICAST"
                            },
                            "safi-name": "UNICAST"
                          },
                          {
                            "afi-name": "IPV6",
                            "config": {
                              "afi-name": "IPV6",
                              "enabled": true,
                              "safi-name": "UNICAST"
                            },
                            "safi-name": "UNICAST"
                          }
                        ]
                      },
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "port4"
                      },
                      "interface-id": "port4",
                      "interface-ref": {
                        "config": {
                          "interface": "port4",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "IPV4",
                                  "config": {
                                    "afi-name": "IPV4",
                                    "enabled": true,
                                    "metric": 20,
                                    "safi-name": "UNICAST"
                                  },
                                  "safi-name": "UNICAST"
                                },
                                {
                                  "afi-name": "IPV6",
                                  "config": {
                                    "afi-name": "IPV6",
                                    "enabled": true,
                                    "metric": 20,
                                    "safi-name": "UNICAST"
                                  },
                                  "safi-name": "UNICAST"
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
            },
            {
              "bgp": {
                "global": {
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "IPV4_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV4_UNICAST",
                          "enabled": true
                        }
                      },
                      {
                        "afi-safi-name": "IPV6_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV6_UNICAST",
                          "enabled": true
                        }
                      }
                    ]
                  },
                  "config": {
                    "as": 65501,
                    "router-id": "203.0.113.11"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV4_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV4_UNICAST",
                              "enabled": true
                            }
                          },
                          {
                            "afi-safi-name": "IPV6_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "203.0.113.10",
                        "peer-as": 65501,
                        "peer-group": "BGP-PEER-GROUP1"
                      },
                      "neighbor-address": "203.0.113.10",
                      "transport": {
                        "config": {
                          "local-address": "203.0.113.11"
                        }
                      }
                    }
                  ]
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "config": {
                        "peer-as": 65501,
                        "peer-group-name": "BGP-PEER-GROUP1"
                      },
                      "peer-group-name": "BGP-PEER-GROUP1"
                    }
                  ]
                }
              },
              "config": {
                "identifier": "BGP",
                "name": "BGP"
              },
              "identifier": "BGP",
              "name": "BGP"
            }
          ]
        }
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decap-fallback-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decap-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/decap-fallback-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/state/dscp-set:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/router-id:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/local-address:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
  gribi:
    gRIBI.Flush:
    gRIBI.Get:
    gRIBI.Modify:
```

## Config parameter coverage
