# RT-1.21: BGP PMTUD

## Summary

This test validates that the router supports Path MTU Discovery (PMTUD) for BGP
sessions:

*   Configuration and state of PMTUD (`transport/config/mtu-discovery` and
    `transport/state/mtu-discovery`) at the neighbor level and at the peer-group
    level.
*   A value set on a neighbor overrides the peer-group value for that neighbor
    only, while other neighbors in the peer group inherit the peer-group value,
    and removing the neighbor override restores peer-group inheritance.
*   IPv4 and IPv6 iBGP and eBGP sessions.
*   Dataplane verification across both subtests that PMTUD lowers TCP segment
    size without IP fragmentation when an intermediate transit router (`DUT1`)
    reports a smaller egress L3 MTU (stepped down symmetrically from 1440 to
    1360 bytes so each PMTUD-enabled phase triggers fresh ICMPv4 Fragmentation
    Needed / ICMPv6 Packet Too Big discovery), and that a neighbor-level
    `mtu-discovery: false` override disables PMTUD for that neighbor while
    sibling peer-group members keep using PMTUD.

TCP MSS configuration and validation is covered by RT-1.22 (`bgp_tcp_mss`).

## Testbed type

*   [`featureprofiles/topologies/dutdutate.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dutdutate.testbed)
    (`TESTBED_DUT_DUT_ATE_2LINKS`)

## Topology

```mermaid
graph LR
    ATE["ATE port-1<br/>Feeder (MTU 1500, AS 64502)<br/>iBGP Rx (MTU 1500, AS 64500)<br/>eBGP Rx (MTU 1500, AS 64501)"] <-->|"port-1 (L3 MTU 1440..1360)"| DUT1["DUT1<br/>L3 transit only"]
    DUT1 <-->|"port-2 (MTU 1500) to port-1 (MTU 1500)"| DUT2["DUT2 (DUT under test)<br/>AS 64500"]
```

### DUT and OTG properties

<!-- mdformat off(reason: standard GFM table rendering in Critique and Code Search) -->
| Device | Port | Role / Peer Group | IPv4 | IPv6 | MTU | AS |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| ATE | Port 1 | Feeder (`FEEDER-PEERS`, eBGP multihop) | `192.0.2.2/29` | `2001:db8:1::2/125` | 1500 | 64502 |
| ATE | Port 1 | iBGP Rx (`IBGP-PEERS`, receive-only) | `192.0.2.3/29` | `2001:db8:1::3/125` | 1500 | 64500 |
| ATE | Port 1 | eBGP Rx (`EBGP-PEERS`, receive-only, eBGP multihop) | `192.0.2.4/29` | `2001:db8:1::4/125` | 1500 | 64501 |
| DUT1 | Port 1 | L3 transit (stepped egress L3 bottleneck) | `192.0.2.1/29` | `2001:db8:1::1/125` | 1500 (L3 stepped 1440..1360) | — |
| DUT1 | Port 2 | L3 transit | `192.0.2.9/30` | `2001:db8:2::1/126` | 1500 | — |
| DUT2 | Port 1 | DUT under test | `192.0.2.10/30` | `2001:db8:2::2/126` | 1500 | 64500 |
<!-- mdformat on -->

## Procedure

### Initial Setup

*   Connect `ATE:port1` to `DUT1:port1` and `DUT1:port2` to `DUT2:port1`.
*   Configure `DUT1` interfaces per the table above with default MTUs. `DUT1`
    runs no routing protocols; both subnets are directly connected.
*   Configure `DUT2:port1` (default MTU) and static routes in the `DEFAULT`
    network instance to `192.0.2.0/29` (next-hop `192.0.2.9`) and
    `2001:db8:1::/125` (next-hop `2001:db8:2::1`).
*   Configure an accept-all routing policy (`ACCEPT-ALL`) on `DUT2`.
*   Configure BGP on `DUT2` (AS `64500`) with three peer groups using
    `ACCEPT-ALL` for import and export:
    *   `FEEDER-PEERS` (AS `64502`): IPv4 `192.0.2.2` and IPv6 `2001:db8:1::2`
        with `ebgp-multihop` (`enabled: true`, `multihop-ttl: 2`).
    *   `IBGP-PEERS` (AS `64500`): IPv4 `192.0.2.3` and IPv6 `2001:db8:1::3`.
    *   `EBGP-PEERS` (AS `64501`): IPv4 `192.0.2.4` and IPv6 `2001:db8:1::4`
        with `ebgp-multihop` (`enabled: true`, `multihop-ttl: 2`).
*   Configure the matching three emulated ATE devices on `ATE:port1` (default
    MTU 1500) with gateway `DUT1:port1` (`192.0.2.1` / `2001:db8:1::1`) and
    verify all six BGP sessions reach `ESTABLISHED`.
*   Bring down the four receive-only `Rx` BGP peers on `ATE:port1`. While
    `DUT1:port1` is still at its default 1500-byte MTU, advertise 2000 IPv4
    prefixes (`100.64.0.0/24` onwards) and 2000 IPv6 prefixes
    (`2001:db8:100::/64` onwards) from the `Feeder` peers and wait until `DUT2`
    reports 2000 received prefixes from each `Feeder` peer
    (`afi-safis/afi-safi/state/prefixes/received`).

### RT-1.21.1: Neighbor-level PMTUD

*   Set IPv4 and IPv6 L3 MTU to 1440 bytes on `DUT1:port1` (`subinterface 0`
    `ipv4/config/mtu` and `ipv6/config/mtu`, leaving L2 MTU and all other ports
    at their defaults) and wait for `ipv4/state/mtu` and `ipv6/state/mtu` to
    report 1440.
*   Configure `transport/config/mtu-discovery: true` on all four receive-only
    neighbors on `DUT2` (`192.0.2.3`, `2001:db8:1::3`, `192.0.2.4`,
    `2001:db8:1::4`).
*   Start a packet capture on `ATE:port1`, bring up the four `Rx` BGP peers, and
    verify they reach `ESTABLISHED` and report
    `transport/state/mtu-discovery: true`.
*   `DUT2` immediately floods the pre-loaded prefixes to `iBGP Rx` and `eBGP Rx`
    (default MTU 1500, advertising 1460/1440 MSS). Outbound 1500-byte packets
    hit `DUT1:port1` (L3 MTU 1440), triggering ICMPv4 Fragmentation Needed /
    ICMPv6 Packet Too Big back to `DUT2`.
*   Verify:
    *   All four `Rx` peers receive all 2000 IPv4 or 2000 IPv6 prefixes.
    *   All six BGP sessions remain `ESTABLISHED` with no extra session resets
        during route transfer.
    *   In the `ATE:port1` capture, for each of the four `DUT2 -> Rx` sessions,
        BGP TCP segments carry the bulk UPDATE payload, the largest IP packet is
        strictly greater than 1280 bytes and at most 1440 bytes, zero IPv4 or
        IPv6 fragments are sent, and IPv4 data segments carry `DF=1`.
*   Remove neighbor-level `transport/config/mtu-discovery`.

### RT-1.21.2: Peer-group-level PMTUD and neighbor override

Each PMTUD-enabled sub-step below lowers `DUT1:port1` IPv4 and IPv6 L3 MTU
symmetrically by another 40 bytes (`1400`, then `1360`) before bringing the `Rx`
sessions up under packet capture so `DUT2` cannot reuse a cached PMTU from an
earlier phase.

*   **Peer-group inheritance (L3 MTU 1400):** Bring down the four `Rx` peers,
    set `DUT1:port1` IPv4/IPv6 L3 MTU to 1400 bytes, configure
    `transport/config/mtu-discovery: true` on `IBGP-PEERS` and `EBGP-PEERS`,
    start capture, and bring up the four `Rx` peers. Verify:
    *   `transport/state/mtu-discovery: true` on both peer groups and all four
        `Rx` neighbors.
    *   All four `Rx` peers receive all 2000 prefixes with no extra flaps, and
        the capture shows PMTUD discovery (`1280 < maxPacket <= 1400`, zero
        fragments, `DF=1` on IPv4).
*   **Neighbor-level override (L3 MTU default 1500):** Bring down the four `Rx`
    peers, restore `DUT1:port1` IPv4/IPv6 L3 MTU symmetrically to default 1500
    bytes (so `DUT2`'s `DF=0` IPv4 packets do not depend on `DUT1` transit IPv4
    fragmentation, while keeping IPv4 and IPv6 MTUs equal on single-IP-MTU
    platforms), keep `mtu-discovery: true` on both peer groups, and configure
    `transport/config/mtu-discovery: false` on `192.0.2.3` and `192.0.2.4`.
    Start capture and bring up all four `Rx` peers. Verify:
    *   `transport/state/mtu-discovery` is `false` on `192.0.2.3` and
        `192.0.2.4`, and `true` on `2001:db8:1::3`, `2001:db8:1::4`,
        `IBGP-PEERS`, and `EBGP-PEERS`.
    *   All four `Rx` peers receive all 2000 prefixes with no extra flaps.
    *   For `2001:db8:1::3` and `2001:db8:1::4` (inheriting `true`), the capture
        shows PMTUD remains active (`1280 < maxPacket <= 1500`, zero fragments).
    *   For `192.0.2.3` and `192.0.2.4` (overridden to `false`), the capture
        shows IPv4 PMTUD is disabled (`DF=0` on data segments, or a conservative
        non-PMTUD packet size `<= 1280` bytes; never `> 1280`-byte packets with
        `DF=1`).
*   **Restore peer-group inheritance (L3 MTU 1360):** Remove
    `transport/config/mtu-discovery` from `192.0.2.3` and `192.0.2.4`, bring
    down the four `Rx` peers, set `DUT1:port1` IPv4/IPv6 L3 MTU to 1360 bytes,
    start capture, and bring all four `Rx` peers up. Verify:
    *   `192.0.2.3` and `192.0.2.4` report `transport/state/mtu-discovery: true`
        again.
    *   All four `Rx` peers receive all 2000 prefixes with no extra flaps on any
        session, and the capture shows fresh PMTUD discovery
        (`1280 < maxPacket <= 1360`, zero fragments, `DF=1` on IPv4).

### Cleanup

*   Remove `transport/config/mtu-discovery` from `IBGP-PEERS` and `EBGP-PEERS`.
*   Remove the L3 MTU override from `DUT1:port1` (restoring default 1500-byte
    MTU) before withdrawing the `Feeder` prefixes.
*   Stop ATE protocols.
*   Remove BGP configuration, `ACCEPT-ALL` routing policy, and static routes
    from `DUT2`.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config Parameter Coverage
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/mtu:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/multihop-ttl:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/mtu-discovery:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/transport/config/mtu-discovery:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:

  ## Telemetry Parameter Coverage
  /interfaces/interface/subinterfaces/subinterface/ipv4/state/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv6/state/mtu:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/state/prefixes/received:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/established-transitions:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/mtu-discovery:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/transport/state/mtu-discovery:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
```

## Canonical OC

```json
{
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
                    "as": 64500,
                    "router-id": "192.0.2.10"
                  }
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "peer-group-name": "IBGP-PEERS",
                      "config": {
                        "peer-group-name": "IBGP-PEERS",
                        "peer-as": 64500
                      },
                      "transport": {
                        "config": {
                          "mtu-discovery": true
                        }
                      }
                    },
                    {
                      "peer-group-name": "EBGP-PEERS",
                      "config": {
                        "peer-group-name": "EBGP-PEERS",
                        "peer-as": 64501
                      },
                      "transport": {
                        "config": {
                          "mtu-discovery": true
                        }
                      }
                    }
                  ]
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "neighbor-address": "192.0.2.3",
                      "config": {
                        "neighbor-address": "192.0.2.3",
                        "peer-group": "IBGP-PEERS"
                      },
                      "transport": {
                        "config": {
                          "mtu-discovery": false
                        }
                      }
                    },
                    {
                      "neighbor-address": "2001:db8:1::3",
                      "config": {
                        "neighbor-address": "2001:db8:1::3",
                        "peer-group": "IBGP-PEERS"
                      }
                    },
                    {
                      "neighbor-address": "192.0.2.4",
                      "config": {
                        "neighbor-address": "192.0.2.4",
                        "peer-group": "EBGP-PEERS"
                      },
                      "ebgp-multihop": {
                        "config": {
                          "enabled": true,
                          "multihop-ttl": 2
                        }
                      },
                      "transport": {
                        "config": {
                          "mtu-discovery": false
                        }
                      }
                    },
                    {
                      "neighbor-address": "2001:db8:1::4",
                      "config": {
                        "neighbor-address": "2001:db8:1::4",
                        "peer-group": "EBGP-PEERS"
                      },
                      "ebgp-multihop": {
                        "config": {
                          "enabled": true,
                          "multihop-ttl": 2
                        }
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

## Minimum DUT platform requirement

vRX - virtual router device
