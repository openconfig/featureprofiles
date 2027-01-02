# RT-2.20: IS-IS Level-1/Level-2 ATT Bit Signaling and Default Route Installation

## Summary

Validates IS-IS Attached (ATT) bit (`ATTACHED_DEFAULT`) signaling on a
`LEVEL_1_2` router and default-route (`0.0.0.0/0`, `::/0`) installation and
withdrawal on a `LEVEL_1`-only router across dual-stack IPv4 and IPv6.

## Testbed type

*   [`featureprofiles/topologies/atedut_2.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)

## Topology

```mermaid
flowchart LR
    subgraph ATE
        ATE1["ATE port-1"]
        ATE2["ATE port-2"]
    end
    subgraph DUT
        DUT1["DUT port-1"]
        DUT2["DUT port-2"]
    end
    ATE1 <-->|"IS-IS Level 1"| DUT1
    ATE2 <-->|"IS-IS Level 2 (RT-2.20.1-.2) / Traffic ingress (RT-2.20.3-.4)"| DUT2
```

| Port   | DUT IPv4 / IPv6                     | ATE IPv4 / IPv6                     | ATE NET                     |
| ------ | ----------------------------------- | ----------------------------------- | --------------------------- |
| port-1 | `192.0.2.1/30`, `2001:db8:1::1/126` | `192.0.2.2/30`, `2001:db8:1::2/126` | `49.0001.6400.0000.0001.00` |
| port-2 | `192.0.2.5/30`, `2001:db8:2::1/126` | `192.0.2.6/30`, `2001:db8:2::2/126` | `49.0002.6400.0000.0002.00` |

*   DUT NET: `49.0001.1920.0000.2001.00` (Area `49.0001`, System ID
    `1920.0000.2001`, L1 LSP `1920.0000.2001.00-00`). ATE System IDs:
    `6400.0000.0001` (port-1, L1 LSP `6400.0000.0001.00-00`) and
    `6400.0000.0002` (port-2, L2 only).
*   Advertised L2 prefixes (ATE port-2, RT-2.20.1–.2): `198.51.100.0/24` and
    `2001:db8:100::/64` (metric 10). Unadvertised external destinations
    (RT-2.20.3–.4): `203.0.113.1` and `2001:db8:203::1`.

## Procedure

### Test environment setup

*   Configure DUT and ATE interfaces from the table above and verify both DUT
    ports reach operational status `UP`.
*   Use DUT IS-IS instance `DEFAULT` with IPv4/IPv6 unicast, `WIDE_METRIC`,
    hello padding `DISABLE`, and `POINT_TO_POINT` circuits; omit `attached-bit`
    config to validate default dynamic behavior.
*   Wait for IPv4 ARP and IPv6 ND resolution on active ATE ports before traffic.
    Traffic runs from ATE port-2 (50 pps, 128-byte frames): 30s with < 1% loss
    in RT-2.20.3 and 15s with 100% loss in RT-2.20.4.

### RT-2.20.1 - L1/L2 router sets ATT bit when inter-area L2 adjacency is UP

*   Configuration:
    *   Configure DUT as `LEVEL_1_2` (see Canonical OC): global Level 1 and
        Level 2 enabled, port-1 L1 enabled / L2 disabled, port-2 L2 enabled / L1
        disabled.
    *   Start ATE port-1 (`LEVEL_1`, Area `49.0001`) and ATE port-2 (`LEVEL_2`,
        Area `49.0002` advertising its L2 prefixes).
*   Verification:
    *   Verify DUT config readback (`LEVEL_1_2`, NET, IPv4/IPv6 unicast,
        `WIDE_METRIC`, `POINT_TO_POINT`, per-port level states, and
        `suppress-bit` false where populated).
    *   Verify DUT port-1 Level-1 adjacency (`LEVEL_1`, Area `49.0001`) and
        port-2 Level-2 adjacency (`LEVEL_2`, Area `49.0002`) reach `UP`.
    *   Verify `ATTACHED_DEFAULT` is set in DUT's Level-1 `00-00` LSP on both
        DUT OpenConfig LSDB and ATE port-1 OTG LSDB.

### RT-2.20.2 - L1/L2 router clears ATT bit when inter-area L2 goes DOWN and re-sets on recovery

*   Configuration:
    *   Continuing from RT-2.20.1, stop ATE port-2's Level-2 IS-IS session (with
        deferred restoration on cleanup), then restart it after verifying ATT
        bit clearance.
*   Verification:
    *   Verify DUT port-2 Level-2 adjacency leaves `UP` while port-1 Level-1
        stays continuously `UP`.
    *   Verify `ATTACHED_DEFAULT` clears from DUT's Level-1 `00-00` LSP on both
        DUT OpenConfig LSDB and ATE port-1 OTG LSDB.
    *   After restarting ATE port-2, verify port-2 Level-2 returns to `UP` while
        port-1 Level-1 stays `UP`, and `ATTACHED_DEFAULT` is re-set on both DUT
        and ATE LSDBs.

### RT-2.20.3 - L1-only router installs dual-stack default routes when peer sets ATT bit

*   Configuration:
    *   Verify no pre-existing `0.0.0.0/0` or `::/0` routes exist in the DUT AFT
        (fail fast if a baseline static default route is present in the default
        network instance rather than deleting it, to avoid disrupting management
        connectivity).
    *   Configure DUT as `LEVEL_1`-only (delta from Canonical OC: `LEVEL_1`,
        Level 1 enabled globally and on port-1, IS-IS disabled on port-2).
    *   Start ATE port-1 as a same-area `LEVEL_1_2` router with
        `enable_attached_bit` true (no specific routes for external
        destinations).
*   Verification:
    *   Verify DUT config readback (`LEVEL_1`, NET, IPv4/IPv6 unicast,
        `WIDE_METRIC`, `POINT_TO_POINT`, global/port-1 Level 1 enabled, and
        `ignore-bit` false where populated).
    *   Verify DUT port-1 Level-1 adjacency reaches `UP` (`LEVEL_1_2` or
        `LEVEL_1`, Area `49.0001`) and DUT Level-1 LSDB shows `ATTACHED_DEFAULT`
        on ATE port-1's `00-00` LSP.
    *   Verify `0.0.0.0/0` (next-hop ATE port-1 IPv4) and `::/0` (next-hop ATE
        port-1 global or link-local IPv6) are installed in the DUT AFT with
        origin `ISIS`.
    *   Send IPv4 and IPv6 traffic from ATE port-2 to the external destinations
        (30s) and verify ATE port-1 receives both flows with < 1% loss.

### RT-2.20.4 - L1-only router withdraws default routes when peer clears ATT bit

*   Configuration:
    *   Continuing from RT-2.20.3, reconfigure ATE port-1 with
        `enable_attached_bit` false and restart ATE protocols.
*   Verification:
    *   Verify DUT port-1 Level-1 adjacency is `UP`, `ATTACHED_DEFAULT` is
        absent from ATE port-1's `00-00` LSP in DUT Level-1 LSDB, and no
        `ISIS`-originated `0.0.0.0/0` or `::/0` remains in the DUT AFT.
    *   Re-send both external IPv4 and IPv6 flows from ATE port-2 (15s) and
        verify 100% loss.

### Cleanup

*   After each subtest (including on early failure), stop ATE traffic and
    protocols, restore any stopped ATE session or link state, and delete DUT
    IS-IS config.

## Canonical OC

```json
{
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
                    "hello-padding": "DISABLE",
                    "level-capability": "LEVEL_1_2",
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ]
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
                        "interface-id": "eth1"
                      },
                      "interface-id": "eth1",
                      "levels": {
                        "level": [
                          {
                            "config": {
                              "enabled": true,
                              "level-number": 1
                            },
                            "level-number": 1
                          },
                          {
                            "config": {
                              "enabled": false,
                              "level-number": 2
                            },
                            "level-number": 2
                          }
                        ]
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
                        "interface-id": "eth2"
                      },
                      "interface-id": "eth2",
                      "levels": {
                        "level": [
                          {
                            "config": {
                              "enabled": false,
                              "level-number": 1
                            },
                            "level-number": 1
                          },
                          {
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
                        "enabled": true,
                        "level-number": 1,
                        "metric-style": "WIDE_METRIC"
                      },
                      "level-number": 1
                    },
                    {
                      "config": {
                        "enabled": true,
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
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## Config paths
  /interfaces/interface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /network-instances/network-instance/protocols/protocol/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/config/hello-padding:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/enabled:

  ## State paths
  /interfaces/interface/state/oper-status:
  /network-instances/network-instance/protocols/protocol/isis/global/state/net:
  /network-instances/network-instance/protocols/protocol/isis/global/state/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/lsp-bit/attached-bit/state/suppress-bit:
  /network-instances/network-instance/protocols/protocol/isis/global/lsp-bit/attached-bit/state/ignore-bit:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/state/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/lsp-id:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/flags:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/sequence-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/pdu-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/state/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/area-address:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
```
