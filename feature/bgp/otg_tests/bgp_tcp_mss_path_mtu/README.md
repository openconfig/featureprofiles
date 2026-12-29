# RT-1.21: BGP TCP MSS and PMTUD

## Summary

This test validates neighbor-level TCP maximum segment size (MSS) and Path MTU
Discovery (PMTUD) for IPv4 and IPv6 eBGP and iBGP sessions:

*   **TCP MSS (`RT-1.21.1`):** Configuration and state of
    `transport/config/tcp-mss` and `transport/state/tcp-mss` at the neighbor
    level on directly connected IPv4 and IPv6 eBGP and iBGP sessions at a
    5040-byte MTU. `transport/state/tcp-mss` reports the configured MSS (applied
    configuration, in the same way as `timers/state/hold-time`); when no MSS is
    configured, any reported value must fall in the valid TCP MSS range for the
    port MTU. Bulk BGP UPDATE messages span multiple TCP segments, and packet
    capture verifies the DUT advertises MSS 4096 both when it opens the TCP
    connection (SYN) and when it accepts it (SYN-ACK), and sends no segment with
    more than 4096 bytes of payload. The capture runs twice so that both roles
    are deterministic: once with `transport/config/passive-mode` on the DUT
    neighbors, and once with all ATE BGP peers in passive mode.
*   **PMTUD (`RT-1.21.2`):** Configuration and state of
    `transport/config/mtu-discovery` and `transport/state/mtu-discovery` at the
    neighbor level across an intermediate transit router (`DUT1`) with a lower
    egress L3 MTU (1440 bytes). Packet capture verifies `DUT2` discovers the
    1440-byte path MTU via ICMPv4 Fragmentation Needed / ICMPv6 Packet Too Big
    without IP fragmentation and sets `DF=1` on IPv4 data segments.

Peer-group-level TCP MSS and PMTUD configuration and inheritance are out of
scope here and may be added in a follow-up PR if needed.

## Testbed type

*   [`featureprofiles/topologies/dutdutate.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dutdutate.testbed)
    (`TESTBED_DUT_DUT_ATE_2LINKS`)

## Topology

```mermaid
graph LR
    ATE["ATE port-1<br/>Feeder (AS 64502)<br/>iBGP Rx (AS 64500)<br/>eBGP Rx (AS 64501)"] <-->|"port-1"| DUT1["DUT1<br/>RT-1.21.1: DUT under test (AS 64500, MTU 5040)<br/>RT-1.21.2: L3 transit bottleneck (L3 MTU 1440)"]
    DUT1 <-->|"port-2 to port-1 (MTU 1500)"| DUT2["DUT2<br/>RT-1.21.2: DUT under test (AS 64500)"]
```

### DUT and OTG properties

<!-- mdformat off(reason: standard GFM table rendering) -->
| Device | Port   | Role / Peer Group                  | IPv4            | IPv6                | AS    |
| :----- | :----- | :--------------------------------- | :-------------- | :------------------ | :---- |
| ATE    | Port 1 | Feeder (`FEEDER-PEERS`, eBGP)      | 192.0.2.2/29    | 2001:db8:1::2/125   | 64502 |
| ATE    | Port 1 | iBGP Rx (`IBGP-PEERS`, Rx-only)    | 192.0.2.3/29    | 2001:db8:1::3/125   | 64500 |
| ATE    | Port 1 | eBGP Rx (`EBGP-PEERS`, Rx-only)    | 192.0.2.4/29    | 2001:db8:1::4/125   | 64501 |
| DUT1   | Port 1 | Access / L3 transit bottleneck     | 192.0.2.1/29    | 2001:db8:1::1/125   | 64500 |
| DUT1   | Port 2 | Transit link to DUT2               | 192.0.2.9/30    | 2001:db8:2::1/126   | -     |
| DUT2   | Port 1 | PMTUD DUT under test               | 192.0.2.10/30   | 2001:db8:2::2/126   | 64500 |
<!-- mdformat on -->

## Procedure

### Initial Setup

*   Connect `ATE:port1` to `DUT1:port1` and `DUT1:port2` to `DUT2:port1`.
*   Snapshot and configure `DUT1:port1`, `DUT1:port2`, and `DUT2:port1` per the
    table above at default MTU (1500 bytes).

### RT-1.21.1: Neighbor-level TCP MSS

*   Configure an accept-all routing policy (`ACCEPT-ALL`) and BGP (AS `64500`,
    router ID `192.0.2.1`) on `DUT1` with three peer groups for AS grouping:
    *   `FEEDER-PEERS` (AS `64502`): `192.0.2.2` and `2001:db8:1::2`.
    *   `IBGP-PEERS` (AS `64500`): `192.0.2.3` and `2001:db8:1::3`.
    *   `EBGP-PEERS` (AS `64501`): `192.0.2.4` and `2001:db8:1::4`.
*   Configure the three matching emulated ATE devices on `ATE:port1` (default
    MTU 1500) peering directly with `DUT1:port1` (`192.0.2.1` /
    `2001:db8:1::1`), keep the Feeder route ranges withdrawn, and verify all six
    sessions are `ESTABLISHED`.
*   **Default TCP MSS:** If `DUT1` reports `transport/state/tcp-mss` for the
    four `Rx` neighbors before an MSS is configured (unless skipped by
    `skip_tcp_negotiated_mss_check`), verify the value is at least 536 for IPv4
    and 1220 for IPv6, and at most the DUT port MTU minus 40 bytes for IPv4 or
    60 bytes for IPv6 (1460 and 1440 for a 1500-byte MTU).
*   Set the MTU of `DUT1:port1` and `ATE:port1` to 5040 bytes, restart OTG
    protocols with routes withdrawn, and verify all six sessions are
    `ESTABLISHED`.
*   Record `state/established-transitions` for the four `Rx` neighbors,
    configure `transport/config/tcp-mss` to 4096 on all four `Rx` neighbors, and
    record (informational only, not pass/fail) whether any `Rx` session resets
    within 30 seconds of the change.
*   Administratively disable the four `Rx` BGP neighbors on `DUT1`, verify the
    two `Feeder` sessions are `ESTABLISHED`, advertise 2000 IPv4 prefixes
    (`100.64.0.0/24` onwards) and 2000 IPv6 prefixes (`2001:db8:100::/64`
    onwards) from `Feeder` (all with the same path attributes), and verify
    `DUT1` reports 2000 received prefixes from each `Feeder` neighbor.
*   **Pass 1, `DUT1` passive:** Configure `transport/config/passive-mode: true`
    on the four `Rx` neighbors so the ATE peers open the TCP connections, then
    run the capture steps below. `DUT1` must send a SYN-ACK and no SYN.
*   **Pass 2, `DUT1` active:** Disable the four `Rx` neighbors on `DUT1` again,
    remove `transport/config/passive-mode` from them, restart OTG protocols with
    all ATE BGP peers in passive mode (OTG requires all BGP peers on a port to
    be either passive or active), advertise the `Feeder` prefixes again and wait
    until `DUT1` reports 2000 received prefixes from each `Feeder` neighbor,
    then run the capture steps below. `DUT1` must send a SYN and no SYN-ACK.
*   Capture steps for each pass: start a packet capture on `ATE:port1`,
    re-enable the four `Rx` BGP neighbors on `DUT1`, and verify:
    *   All four `Rx` sessions reach `ESTABLISHED`, and
        `transport/state/tcp-mss` reports 4096 (`ON_CHANGE`) for all four `Rx`
        neighbors.
    *   All four `Rx` peers receive all 2000 IPv4 or 2000 IPv6 prefixes from
        `DUT1`, and all six sessions remain `ESTABLISHED` with no extra resets
        during route transfer.
    *   After stopping the capture, for each of the four `Rx` neighbors:
        *   At least one TCP segment of the expected handshake kind for the pass
            (SYN-ACK in pass 1, SYN in pass 2) from `DUT1` is captured, `DUT1`
            sends none of the other kind, and every TCP SYN or SYN-ACK from
            `DUT1` carries MSS option 4096.
        *   The captured TCP segments from `DUT1` carry at least the bulk NLRI
            bytes of the 2000 prefixes.
        *   No BGP TCP segment between `DUT1` and the ATE peer, in either
            direction, has more than 4096 bytes of payload, and zero IPv4 or
            IPv6 fragments are sent by `DUT1`.
*   Withdraw the prefixes, remove `transport/config/tcp-mss` from the four `Rx`
    neighbors, remove the 5040-byte MTU configuration from `DUT1:port1` (waiting
    for default MTU state), stop OTG protocols, and remove BGP and `ACCEPT-ALL`
    routing policy from `DUT1` so `DUT1` returns to a stateless L3 transit
    router.

### RT-1.21.2: Neighbor-level PMTUD

*   Configure static routes on `DUT2` to `192.0.2.0/29` (next-hop `192.0.2.9`)
    and `2001:db8:1::/125` (next-hop `2001:db8:2::1`), an accept-all routing
    policy (`ACCEPT-ALL`), and BGP (AS `64500`, router ID `192.0.2.10`) with the
    same three peer groups (`ebgp-multihop` TTL 2 on `FEEDER-PEERS` and
    `EBGP-PEERS` neighbors).
*   Configure the three emulated ATE devices on `ATE:port1` (default MTU 1500,
    gateway `DUT1:port1`) peering with `DUT2:port1` (`192.0.2.10` /
    `2001:db8:2::2`) and verify all six sessions reach `ESTABLISHED`.
*   Administratively disable the four `Rx` BGP neighbors on `DUT2`. While
    `DUT1:port1` is still at default 1500-byte MTU, advertise 2000 IPv4 prefixes
    (`100.64.0.0/24` onwards) and 2000 IPv6 prefixes (`2001:db8:100::/64`
    onwards) from `Feeder` and wait until `DUT2` reports 2000 received prefixes
    from each `Feeder` peer.
*   Set IPv4 and IPv6 L3 MTU symmetrically to 1440 bytes on `DUT1:port1`
    (`subinterface 0` `ipv4/config/mtu` and `ipv6/config/mtu`, leaving L2 MTU
    and all other ports at defaults) and wait for `ipv4/state/mtu` and
    `ipv6/state/mtu` to report 1440.
*   Configure `transport/config/mtu-discovery: true` on all four `Rx` neighbors
    on `DUT2` (`192.0.2.3`, `2001:db8:1::3`, `192.0.2.4`, `2001:db8:1::4`).
*   Start a packet capture on `ATE:port1`, re-enable the four `Rx` BGP neighbors
    on `DUT2`, and verify:
    *   All four `Rx` sessions reach `ESTABLISHED` and report
        `transport/state/mtu-discovery: true`.
    *   All four `Rx` peers receive all 2000 IPv4 or 2000 IPv6 prefixes, and all
        six sessions remain `ESTABLISHED` with no extra resets during route
        transfer.
*   Stop the capture and verify for each of the four `DUT2 -> Rx` sessions:
    *   BGP TCP segments carry at least the bulk NLRI bytes of the 2000
        prefixes.
    *   The largest IP packet is strictly greater than 1280 bytes and at most
        1440 bytes.
    *   Zero IPv4 or IPv6 fragments are sent.
    *   IPv4 data segments carry `DF=1`.

### Cleanup

*   Remove neighbor-level `transport/config/mtu-discovery` from `DUT2`.
*   Remove the L3 MTU override from `DUT1:port1` (restoring default 1500-byte
    MTU) before withdrawing the `Feeder` prefixes.
*   Stop OTG protocols.
*   Remove BGP configuration, `ACCEPT-ALL` routing policy, and static routes
    from `DUT2`, and restore pre-test interface configurations on `DUT1` and
    `DUT2`.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config Parameter Coverage
  /interfaces/interface/config/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/mtu:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/multihop-ttl:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/mtu-discovery:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/passive-mode:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/tcp-mss:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:

  ## Telemetry Parameter Coverage
  /interfaces/interface/state/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv4/state/mtu:
  /interfaces/interface/subinterfaces/subinterface/ipv6/state/mtu:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/state/prefixes/received:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/established-transitions:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/mtu-discovery:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/tcp-mss:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
      replace: true
      update: true
      delete: true
    gNMI.Subscribe:
      on_change: true
```

## Canonical OC

The block below illustrates the neighbor-level leaves validated across
`RT-1.21.1` (`tcp-mss: 4096` on `DUT1` at port MTU 5040, with
`passive-mode: true` during the `DUT1` passive pass) and `RT-1.21.2`
(`mtu-discovery: true` on `DUT2` with `ebgp-multihop` TTL 2). Each subtest
configures only its own transport leaves on the four `Rx` neighbors.

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "port1",
        "config": {
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd",
          "mtu": 5040
        }
      }
    ]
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
                    "as": 64500,
                    "router-id": "192.0.2.1"
                  }
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "peer-group-name": "IBGP-PEERS",
                      "config": {
                        "peer-group-name": "IBGP-PEERS",
                        "peer-as": 64500
                      }
                    },
                    {
                      "peer-group-name": "EBGP-PEERS",
                      "config": {
                        "peer-group-name": "EBGP-PEERS",
                        "peer-as": 64501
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
                          "tcp-mss": 4096,
                          "mtu-discovery": true,
                          "passive-mode": true
                        }
                      }
                    },
                    {
                      "neighbor-address": "2001:db8:1::3",
                      "config": {
                        "neighbor-address": "2001:db8:1::3",
                        "peer-group": "IBGP-PEERS"
                      },
                      "transport": {
                        "config": {
                          "tcp-mss": 4096,
                          "mtu-discovery": true,
                          "passive-mode": true
                        }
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
                          "tcp-mss": 4096,
                          "mtu-discovery": true,
                          "passive-mode": true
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
                      },
                      "transport": {
                        "config": {
                          "tcp-mss": 4096,
                          "mtu-discovery": true,
                          "passive-mode": true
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
