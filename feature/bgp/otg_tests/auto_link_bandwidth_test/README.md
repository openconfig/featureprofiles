# RT-7.51: BGP Auto-Generated Link-Bandwidth Community

## Summary

These tests validate BGP auto-generated link-bandwidth (LBW) extended community
configuration, state, and Weighted Equal-Cost Multi-Path (WCMP / wECMP)
forwarding behavior on a 4-link testbed (`TESTBED_DUT_ATE_4LINKS`) with one
2-member LACP LAG (`LAG-1`, 2x speed) and one single physical link (`port4`, 1x
speed).

The test verifies that the DUT:

*   Auto-generates and attaches a non-transitive LBW extended community (in
    bytes/sec) to IPv4 and IPv6 routes learned from single-hop BGP peers on both
    LAG and single-link interfaces.
*   Programs proportional AFT next-hop weights and load-balances IPv4 and IPv6
    traffic accordingly (`66.7:33.3` at `2:1`, `50:50` at `1:1`) as `LAG-1`
    capacity drops or recovers.
*   Enforces asymmetric hold-down timing (immediate update on member down,
    delayed update on member up).
*   Enforces precedence of peer-advertised LBW and import-policy-set LBW over
    locally auto-generated LBW, and per-neighbor override over a disabled
    peer-group.
*   Generates a non-transitive community (`0x4004`) when `transitive: false` and
    strips it at an external eBGP AS boundary.
*   Supports auto-LBW + WCMP over single-hop confederation (`cbgp`) peers using
    4-byte member-ASNs with zero external eBGP peers, over both native
    dual-stack and RFC 5549 (IPv4-over-IPv6) transports.

## Testbed type

*   [`featureprofiles/topologies/atedut_4.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)
    (`TESTBED_DUT_ATE_4LINKS`)

All egress member ports (`port2`, `port3`, and `port4`) must have the same port
speed so that `LAG-1` (2 members) vs. `port4` (1 link) yields a deterministic
`2:1` baseline and `1:1` degraded ratio.

## Topology

Traffic flows left to right (`ATE port1` -> `DUT` -> `LAG-1` / `port4`); BGP
route advertisements flow right to left. `ATE port1` also hosts a receive-only
BGP observer (never advertising `P1`/`P2`) to verify emitted extended
communities directly on the wire.

### Physical Wiring & LACP LAG

```mermaid
graph LR
    subgraph LEFT["ATE (Ingress / Observer)"]
        AP1["ate:port1<br/>192.0.2.130/25 (src pool .131-.250)<br/>2001:db8:0:1::2/64 (pool ::3-::7a)"]
    end

    subgraph MID["DUT"]
        DP1["dut:port1<br/>192.0.2.129/25<br/>2001:db8:0:1::1/64"]
        subgraph DL1["DUT LAG-1 (192.0.2.1/30, 2001:db8::1/126)"]
            DP2["dut:port2"]
            DP3["dut:port3"]
        end
        DP4["dut:port4 (single link)<br/>192.0.2.5/30<br/>2001:db8::5/126"]
    end

    subgraph RIGHT["ATE (Egress Peers)"]
        subgraph AL1["ATE LAG-1 (192.0.2.2/30, 2001:db8::2/126)"]
            AP2["ate:port2"]
            AP3["ate:port3"]
        end
        AP4["ate:port4 (single link)<br/>192.0.2.6/30<br/>2001:db8::6/126"]
    end

    AP1 <-->|"1x link"| DP1
    DP2 <-->|"1x link"| AP2
    DP3 <-.->|"1x link (toggled for 1:1 / 2:1)"| AP3
    DP4 <-->|"1x link"| AP4
```

### Logical BGP — eBGP Mode (`RT-7.51.1`–`RT-7.51.7`)

*   DUT: AS `65501`, Router ID `192.0.2.1`.
*   `ATE port1` Observer: iBGP AS `65501` (reconfigured to external eBGP AS
    `65500` in `RT-7.51.7b`).
*   `ATE Peer 1` (`LAG-1`): eBGP AS `65502`, advertises `P1` (`198.51.100.0/24`)
    and `P2` (`2001:db8:100::/48`).
*   `ATE Peer 2` (`port4`): eBGP AS `65503`, advertises `P1` (`198.51.100.0/24`)
    and `P2` (`2001:db8:100::/48`).

### Logical BGP — Confederation / `cbgp` Mode (`RT-7.51.8`)

*   Confederation Identifier: `65500` (zero external eBGP peers).
*   DUT & `ATE port1` iBGP Observer: 4-byte sub-AS `4209967105`.
*   `ATE Peer 1` (`LAG-1`): `cbgp` 4-byte sub-AS `4209967106`, advertises `P1`
    and `P2` with explicit `LOCAL_PREF = 100`.
*   `ATE Peer 2` (`port4`): `cbgp` 4-byte sub-AS `4209967107`, advertises `P1`
    and `P2` with explicit `LOCAL_PREF = 100`.

## Procedure

### Initial Setup

1.  Configure `LAG-1` (`port2` + `port3`) using active LACP on both DUT and ATE,
    and configure `port1` and `port4` as routed interfaces with dual-stack IPv4
    and IPv6 addresses.
2.  Verify `port2`, `port3`, and `port4` report equal speed `S`; compute
    `unitBW = S_Gbps * 1e9 / 8` bytes/sec (1x) and `fullBW = 2 * unitBW` (2x).
3.  Configure an `ALLOW_ALL` (`ACCEPT_ROUTE`) policy and attach it as import and
    export policy on eBGP/cbgp peer groups (RFC 8212).
4.  Configure BGP on the DUT with `maximum-paths = 2`,
    `allow-multiple-as = true`, `link-bandwidth-ext-community/enabled = true`,
    and peer groups `EBGP-V4` / `EBGP-V6` with
    `auto-link-bandwidth/import/config/{enabled: true, transitive: false, hold-down-time: 0}`.
5.  Establish all 4 eBGP sessions (`LAG-1` and `port4`, IPv4 and IPv6) and both
    iBGP observer sessions on `port1` (`send-community-type: [STANDARD, EXTENDED]`).
6.  For data-plane checks, send high-entropy UDP flows from `ATE port1` (varying
    source IP across `120` connected addresses, destination IP across `254`
    addresses in `P1`/`P2`, and UDP src/dst ports across `1000` values) one
    address family at a time. Assert packet loss `<= 0.5%`, AFT `next-hop-group`
    weight ratio within `+/- 2%`, and `LAG-1 : port4` traffic split within
    `+/- 5%`.

### RT-7.51.1: Baseline wECMP Forwarding

*   **RT-7.51.1a (IPv4) & RT-7.51.1b (IPv6):** With `LAG-1` (2x) and `port4`
    (1x) both healthy and Peer 1 & Peer 2 advertising `P1` and `P2` without LBW
    communities, verify peer-group `auto-link-bandwidth` state, AFT next-hop
    weights are `2:1`, and traffic splits `66.7%` to `LAG-1` and `33.3%` to
    `port4` (`+/- 5%`).

### RT-7.51.2: Dynamic wECMP Re-balancing

*   **RT-7.51.2a (IPv4) & RT-7.51.2b (IPv6) — Link Down (`2:1 -> 1:1`):**
    Disable DUT `port3` (`enabled: false`). Verify `port3` `oper-status`
    transitions to `DOWN`, BGP remains `ESTABLISHED`, AFT weights update to
    `1:1`, and traffic splits `50% : 50%` (`+/- 5%`).
*   **RT-7.51.2c (IPv4) & RT-7.51.2d (IPv6) — Link Restore (`1:1 -> 2:1`):**
    Re-enable DUT `port3` (`enabled: true`). Wait for `port3` `UP` and LACP
    `distributing`, then verify AFT weights return to `2:1` and traffic returns
    to `66.7% : 33.3%` (`+/- 5%`).

### RT-7.51.3: Capacity Building from 1-Member LAG

*   **RT-7.51.3a (IPv4 & IPv6) — 1-Member Baseline (`1:1`):** Start with `LAG-1`
    having 1 active member (`port2` up, `port3` disabled) and `port4` up. Verify
    AFT weights are `1:1` and both IPv4 and IPv6 traffic split `50% : 50%`.
*   **RT-7.51.3b (IPv4 & IPv6) — Capacity Addition (`1:1 -> 2:1`):** Enable
    `port3` on `LAG-1`. Wait for LACP `distributing`, then verify AFT weights
    update to `2:1` and both IPv4 and IPv6 traffic re-balance to `66.7% : 33.3%`.

### RT-7.51.4: Hold-Down Timer Impact on Forwarding

Configure `hold-down-time: 30` on `EBGP-V4` and `EBGP-V6` **before** disabling
`port3` so asymmetric behavior (immediate down, delayed up) is verified for both
IPv4 and IPv6:

*   **RT-7.51.4a (IPv4) & RT-7.51.4d (IPv6) — Link Down (Immediate):** Disable
    `port3`. Verify AFT weights and traffic shift to `50% : 50%` immediately
    (within `<= 10s`).
*   **RT-7.51.4b (IPv4) & RT-7.51.4e (IPv6) — Link Up (Delayed):** Re-enable
    `port3`. Once `port3` is `distributing` in LACP, verify AFT weights and
    traffic stay at `50% : 50%` during the `30s` hold-down window (checked at
    `t = +10s` and `+20s` after LACP recovery), and return to `66.7% : 33.3%`
    after the timer expires (`t > 30s`).
*   **RT-7.51.4c (IPv4) & RT-7.51.4f (IPv6) — Transient Flap:** With
    `hold-down-time` still `30`, disable `port3`, verify immediate shift to
    `50% : 50%` while down (holding for at least `5s`), then re-enable `port3`.
    Verify `50% : 50%` holds during the `30s` window after LACP recovery
    (`t = +10s` and `+20s`) and returns to `66.7% : 33.3%` after expiration.

### RT-7.51.5: Precedence Over Auto-Generated LBW

Starting from `LAG-1` (auto 2x) and `port4` (auto 1x), verify both peer-advertised
and import-policy LBW override auto-generated LBW by flipping the traffic split
from `66.7:33.3` to `33.3:66.7`:

*   **RT-7.51.5a (IPv4) & RT-7.51.5b (IPv6) — Peer-Advertised Precedence:**
    Peer 2 (`port4`) advertises `P1`/`P2` with a static non-transitive LBW
    community of `4 * unitBW` bytes/sec (`AS 23456`), while Peer 1 (`LAG-1`)
    advertises without LBW. Verify AFT weights flip to `1:2` (`LAG-1 : port4`)
    and traffic splits `33.3% : 66.7%` (`+/- 5%`).
*   **RT-7.51.5c (IPv4) & RT-7.51.5d (IPv6) — Import-Policy Precedence:**
    Neither peer advertises LBW. Attach import policy `SET_LBW_4X` on Peer 2
    (`port4`) adding OpenConfig `link-bandwidth:23456:<4*S>G` (bits/sec,
    encoding `4 * unitBW` bytes/sec on the wire). Verify AFT weights flip to
    `1:2` and traffic splits `33.3% : 66.7%` (`+/- 5%`).

### RT-7.51.6: Configuration Precedence (Neighbor vs. Peer-Group)

*   **RT-7.51.6a (IPv4) & RT-7.51.6b (IPv6) — Neighbor Override:** With `LAG-1`
    (2x) and `port4` (1x):
    1.  Configure `auto-link-bandwidth/import/config/enabled: false` on
        `EBGP-V4`/`EBGP-V6` with no neighbor override. Verify peer-group
        `auto-link-bandwidth` state reports disabled, the `port1` iBGP observer
        receives `P1` and `P2` with **no** LBW extended community, AFT weights
        are `1:1`, and traffic splits `50% : 50%` (plain ECMP negative control).
    2.  Keep peer-group `enabled: false`, and configure
        `auto-link-bandwidth/import/config/enabled: true` on both Peer 1 and
        Peer 2 neighbors. Verify neighbor `auto-link-bandwidth` state reports
        enabled, the `port1` iBGP observer receives `P1` and `P2` with the
        `0x4004` LBW extended community, AFT weights shift to `2:1`, and traffic
        splits `66.7% : 33.3%` (`+/- 5%`).

### RT-7.51.7: Transitive Flag Configuration (`transitive: false`)

With `transitive: false` on `EBGP-V4`/`EBGP-V6`:

*   **RT-7.51.7a (iBGP Observer, IPv4 & IPv6) — Non-Transitive Encoding:** On the
    `ATE port1` **iBGP** observer (AS `65501`), inspect received prefixes `P1`
    and `P2` via OTG telemetry. Verify each carries a
    `NonTransitive_2OctetAsType` LBW extended community (`0x4004`) matching the
    best path's runtime bandwidth (`fullBW` or `unitBW`, `+/- 1%`) and no
    `Transitive_2OctetAsType` (`0x0004`) LBW community.
*   **RT-7.51.7b (eBGP Observer, IPv4 & IPv6) — Boundary Stripping:** Switch the
    `ATE port1` observer to external **eBGP** (AS `65500`). Verify `P1` and `P2`
    are received with **no** LBW extended community.

### RT-7.51.8: Confederation (`cbgp`) Auto-Link-Bandwidth

Reconfigure DUT BGP with `confederation/config/identifier = 65500`, local 4-byte
sub-AS `4209967105`, `member-as = [4209967106, 4209967107]`, **zero external
eBGP peers**, `allow-multiple-as = true`, and
`link-bandwidth-ext-community/enabled = true`. Peer 1 (`4209967106`, `LAG-1`)
and Peer 2 (`4209967107`, `port4`) advertise `P1` and `P2` with explicit
`LOCAL_PREF = 100` and no LBW community (no DUT inbound `LOCAL_PREF` rewrite).

*   **RT-7.51.8a (Native IPv4 `cbgp`) & RT-7.51.8b (Native IPv6 `cbgp`):** Over
    separate IPv4 and IPv6 `cbgp` sessions, verify `2:1` baseline
    (`66.7% : 33.3%`), `port3` down (`50% : 50%`), `port3` restore
    (`66.7% : 33.3%`), matching AFT weight ratios, and `0x4004` LBW (`AS_TRANS`
    `23456`) + `LOCAL_PREF = 100` on the `port1` iBGP observer (`4209967105`).
*   **RT-7.51.8c (RFC 5549 IPv4-over-IPv6 `cbgp`):** Remove IPv4 `cbgp` sessions
    and enable `ipv4-unicast` with `extended-next-hop-encoding: true` on the
    IPv6 `cbgp` sessions. Advertise `P1` with IPv6 next-hop and explicit
    `LOCAL_PREF = 100`. Verify `2:1` (`66.7% : 33.3%`), `port3` down
    (`50% : 50%`), and `port3` restore (`66.7% : 33.3%`).

### Cleanup

Restore the DUT and ATE to their baseline operational state upon completion:

*   Stop all OTG traffic flows and BGP/LACP protocols.
*   Re-enable any administratively disabled interfaces (e.g., `port3`).
*   Remove temporary `hold-down-time`, per-neighbor `auto-link-bandwidth`
    overrides, and `SET_LBW_4X` import policies, and restore baseline UCMP
    configuration.

## Canonical OC

```json
{
  "routing-policy": {
    "policy-definitions": {
      "policy-definition": [
        {
          "name": "ALLOW_ALL",
          "config": {
            "name": "ALLOW_ALL"
          },
          "statements": {
            "statement": [
              {
                "name": "accept-all",
                "config": {
                  "name": "accept-all"
                },
                "actions": {
                  "config": {
                    "policy-result": "ACCEPT_ROUTE"
                  }
                }
              }
            ]
          }
        }
      ]
    }
  },
  "network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "config": {
          "name": "DEFAULT"
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "BGP",
              "name": "BGP",
              "config": {
                "identifier": "BGP",
                "name": "BGP"
              },
              "bgp": {
                "global": {
                  "config": {
                    "as": 65501,
                    "router-id": "192.0.2.1"
                  },
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "IPV4_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV4_UNICAST",
                          "enabled": true
                        },
                        "use-multiple-paths": {
                          "ebgp": {
                            "config": {
                              "maximum-paths": 2,
                              "allow-multiple-as": true
                            },
                            "link-bandwidth-ext-community": {
                              "config": {
                                "enabled": true
                              }
                            }
                          }
                        }
                      },
                      {
                        "afi-safi-name": "IPV6_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV6_UNICAST",
                          "enabled": true
                        },
                        "use-multiple-paths": {
                          "ebgp": {
                            "config": {
                              "maximum-paths": 2,
                              "allow-multiple-as": true
                            },
                            "link-bandwidth-ext-community": {
                              "config": {
                                "enabled": true
                              }
                            }
                          }
                        }
                      }
                    ]
                  }
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "peer-group-name": "EBGP-V4",
                      "config": {
                        "peer-group-name": "EBGP-V4",
                        "send-community-type": ["STANDARD", "EXTENDED"]
                      },
                      "auto-link-bandwidth": {
                        "import": {
                          "config": {
                            "enabled": true,
                            "hold-down-time": 0,
                            "transitive": false
                          }
                        }
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV4_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV4_UNICAST",
                              "enabled": true
                            },
                            "apply-policy": {
                              "config": {
                                "import-policy": ["ALLOW_ALL"],
                                "export-policy": ["ALLOW_ALL"]
                              }
                            },
                            "use-multiple-paths": {
                              "config": {
                                "enabled": true
                              }
                            }
                          }
                        ]
                      }
                    },
                    {
                      "peer-group-name": "EBGP-V6",
                      "config": {
                        "peer-group-name": "EBGP-V6",
                        "send-community-type": ["STANDARD", "EXTENDED"]
                      },
                      "auto-link-bandwidth": {
                        "import": {
                          "config": {
                            "enabled": true,
                            "hold-down-time": 0,
                            "transitive": false
                          }
                        }
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV6_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV6_UNICAST",
                              "enabled": true
                            },
                            "apply-policy": {
                              "config": {
                                "import-policy": ["ALLOW_ALL"],
                                "export-policy": ["ALLOW_ALL"]
                              }
                            },
                            "use-multiple-paths": {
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
                "neighbors": {
                  "neighbor": [
                    {
                      "neighbor-address": "192.0.2.2",
                      "config": {
                        "neighbor-address": "192.0.2.2",
                        "enabled": true,
                        "peer-as": 65502,
                        "peer-group": "EBGP-V4"
                      }
                    },
                    {
                      "neighbor-address": "192.0.2.6",
                      "config": {
                        "neighbor-address": "192.0.2.6",
                        "enabled": true,
                        "peer-as": 65503,
                        "peer-group": "EBGP-V4"
                      }
                    },
                    {
                      "neighbor-address": "2001:db8::2",
                      "config": {
                        "neighbor-address": "2001:db8::2",
                        "enabled": true,
                        "peer-as": 65502,
                        "peer-group": "EBGP-V6"
                      }
                    },
                    {
                      "neighbor-address": "2001:db8::6",
                      "config": {
                        "neighbor-address": "2001:db8::6",
                        "enabled": true,
                        "peer-as": 65503,
                        "peer-group": "EBGP-V6"
                      }
                    }
                  ]
                }
              }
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
  # configuration
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/ethernet/config/aggregate-id:
  /lacp/interfaces/interface/config/interval:
  /lacp/interfaces/interface/config/lacp-mode:
  /lacp/interfaces/interface/config/system-id-mac:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/ipv4-unicast/config/extended-next-hop-encoding:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ebgp/config/allow-multiple-as:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ebgp/config/maximum-paths:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ebgp/link-bandwidth-ext-community/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ibgp/config/maximum-paths:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ibgp/link-bandwidth-ext-community/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/confederation/config/identifier:
  /network-instances/network-instance/protocols/protocol/bgp/global/confederation/config/member-as:
  /network-instances/network-instance/protocols/protocol/bgp/global/use-multiple-paths/ebgp/config/allow-multiple-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/apply-policy/config/import-policy:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/auto-link-bandwidth/import/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/auto-link-bandwidth/import/config/transitive:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/apply-policy/config/export-policy:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/apply-policy/config/import-policy:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/config/send-community-type:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/ipv4-unicast/config/extended-next-hop-encoding:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/use-multiple-paths/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/config/hold-down-time:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/config/transitive:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/config/send-community-type:
  /routing-policy/defined-sets/bgp-defined-sets/ext-community-sets/ext-community-set/config/ext-community-member:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/bgp-actions/set-ext-community/config/method:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/bgp-actions/set-ext-community/config/options:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/bgp-actions/set-ext-community/reference/config/ext-community-set-refs:

  # telemetry
  /interfaces/interface/ethernet/state/negotiated-port-speed:
  /interfaces/interface/ethernet/state/port-speed:
  /interfaces/interface/state/oper-status:
  /lacp/interfaces/interface/members/member/state/distributing:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/protocols/protocol/bgp/global/confederation/state/identifier:
  /network-instances/network-instance/protocols/protocol/bgp/global/confederation/state/member-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/auto-link-bandwidth/import/state/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/state/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/state/hold-down-time:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/auto-link-bandwidth/import/state/transitive:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```

## Minimum DUT platform requirement

FFF - fixed form factor
