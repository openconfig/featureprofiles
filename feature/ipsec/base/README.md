# IPSEC-2.0: IPsec Base Forwarding Requirements (Tunnel Mode and Transport Mode)

## Summary

This test profile builds on:

*   **[IPSEC-1.1](../staging/README.md)**:

    *   **Underlay Staging**: VRF-free underlay and eBGPv6 reachability between
        DUTs.

*   **[IPSEC-1.2](../config/README.md)**:

    *   **Cryptographic Artifacts**: IPsec cryptographic artifacts and profile
        binding.

This test validates base IPsec-protected IP forwarding across a route-based
logical tunnel interface in which Host and IPSec gateways are in the same
network-instance DEFAULT (global-VRF).

It validates two IPsec encapsulation models for transporting IPv6 user traffic
over the same underlay:

1.  **IPSEC-2.0.1 — IPsec Tunnel Mode (TUNNEL)**

    *   **Native IPsec VTI**: Native IPsec VTI where ESP encapsulates and
        protects the entire inner packet directly.

2.  **IPSEC-2.0.2 — IPsec Transport Mode (TRANSPORT)**

    *   **Tunnel-over-Transport**: Tunnel-over-Transport where the logical
        tunnel interface applies an independent outer UDP encapsulation before
        ESP Transport Mode protects it in place.

## Network Requirements

To support base IPsec forwarding in DEFAULT, each DUT (IPsec gateway) MUST
satisfy the following conceptual network requirements:

### 1. Orthogonality of IPsec Mode and Tunnel Interface Encapsulation

Gateways MUST treat the following two OpenConfig dimensions as distinct and
independent:

*   **IPsec Mode**:

    *   **ESP Protection Mode**: openconfig-security-types:IPSEC_MODE
        (TUNNEL or TRANSPORT) defines how ESP protects an IP packet.

*   **Tunnel Interface Encapsulation Mode**:

    *   **Tunnel Mode (TUNNEL)**: When using
        openconfig-security-types:IPSEC_MODE: TUNNEL, there is no need to
        define openconfig-if-tunnel:TUNNEL_ENCAP_MODE as the original packet
        is encapsulated and protected over IP.

    *   **Transport Mode (TRANSPORT)**: When using
        openconfig-security-types:IPSEC_MODE: TRANSPORT:

        *   **Outer Encapsulation**: openconfig-if-tunnel:TUNNEL_ENCAP_MODE
            (IP, GRE, or UDP) defines the outer tunnel encapsulation
            applied by the logical tunnel interface prior to IPsec protection
            when using IPsec Transport Mode.

        *   **IP Payloads**: openconfig-if-tunnel:TUNNEL_ENCAP_MODE (IP,
            GRE, or UDP) could be used with IPsec Tunnel when the payload
            is IP.

        *   **Non-IP Payloads**: openconfig-if-tunnel:TUNNEL_ENCAP_MODE
            (GRE or UDP) should be used with IPsec Transport when the
            payload is not IP.

### 2. Route-Based Tunnel Interface and Profile Binding

*   **VRF-Aware Tunnel Provisioning**: Each gateway MUST support provisioning a
    VRF-aware, IPv6-enabled logical tunnel interface (iana-if-type:tunnel) —
    operating in DEFAULT for base validation and supporting separation
    between overlay tenant VRFs and the underlay routing instance
    (underlay-network-instance) in later profiles — sourced from its local
    loopback encap endpoint and destined to the remote gateway's eBGP-learned
    decap endpoint.

*   **Profile Binding and Telemetry**: Each gateway MUST support attaching a
    reusable IPsec profile from
    /interfaces/interface/ipsec/config/ipsec-profile to the logical tunnel
    interface, profile binding, and operational status in state telemetry.

### 3. IPsec Tunnel Mode (IPSEC-2.0.1)

*   **ESP Tunnel Mode**: The gateway MUST support IPsec ESP Tunnel Mode on a
    native route-based IPsec VTI with tunnel-intf-mode omitted.

*   **Encapsulation and Protection**: The encapsulating gateway MUST encrypt
    and authenticate the entire inner IPv6 packet inside ESP (Next Header =
    41) and prepend a new outer IPv6 header (Next Header = 50, ESP) between
    the configured tunnel source and destination endpoints. The decapsulating
    gateway MUST authenticate and decrypt ESP, strip the outer IPv6 and ESP
    headers, and forward the inner IPv6 packet in the next-network-instance
    defined.

*   **Inner Traffic Selectors**: Tunnel Mode selectors match the inner IP
    packet. The gateway MUST support any-to-any selectors (::/0 <-> ::/0 and
    0.0.0.0/0 <-> 0.0.0.0/0, any protocol and port) — and implicit any-to-any
    when traffic-selector-policy is omitted — so all routed IP traffic
    entering the tunnel is protected.

### 4. IPsec Transport Mode over Tunnel Encapsulation (IPSEC-2.0.2)

*   **ESP Transport Mode**: The gateway MUST support IPsec ESP Transport Mode
    as defined in [RFC 7296](https://datatracker.ietf.org/doc/html/rfc7296)
    using USE_TRANSPORT_MODE and protecting a logical tunnel interface per
    [RFC 3884](https://datatracker.ietf.org/doc/html/rfc3884).

*   **Outer Tunnel Encapsulation**: Because Transport Mode protects only the
    upper-layer payload of an existing IP packet and does not add an outer IP
    header, carrying routed inner IP traffic requires an independent outer
    tunnel encapsulation (tunnel-intf-mode):

    *   **UDP Encapsulation (openconfig-if-tunnel:UDP)**: UDP tunnel
        encapsulation with configurable destination port (default 6080 per
        [draft-ietf-intarea-gue](https://datatracker.ietf.org/doc/draft-ietf-intarea-gue/)).

*   **Encapsulation and Protection**:

    *   **Outer UDP Encapsulation**: When configured with UDP tunnel
        encapsulation, the encapsulating gateway MUST wrap the inner IPv6
        packet in an outer IPv6 header (Next Header = 17) and UDP header.

    *   **In-Place ESP Protection**: After UDP encapsulation, the encapsulating
        gateway MUST insert ESP Transport Mode immediately after the outer IPv6
        header (Next Header = 50, ESP trailer Next Header = 17), encrypting
        the UDP header together with the inner IPv6 packet in place. The
        decapsulating gateway MUST decrypt ESP, decapsulate the outer IPv6 and
        UDP headers on the tunnel interface, and forward the inner IPv6 packet.

*   **Outer Traffic Selectors**:

    *   **IPAM Aggregate Matching**: Transport Mode selectors match the outer
        tunnel packet across the local and remote IPAM encap/decap /64
        aggregates (any L4 protocol and port), protecting all tunneled IPv6
        traffic between the encap/decap subnets.

    *   **UDP Port Matching**: The gateway MUST support traffic selector
        matching on the UDP destination port.

    *   **Default Selector Policy**: The gateway MUST support an implicit
        any-to-any traffic selector policy (all prefixes, all protocols, all
        ports) when traffic-selector-policy is omitted.

### 5. Underlay-to-Tunnel Route Cutover and Forwarding

*   **Static Override over eBGP**: Once the IPsec tunnel is operationally UP
    and a static route steers that remote edge prefix into the tunnel
    interface, the gateway MUST prefer the static route over eBGP —
    transitioning the AFT entry from origin-protocol: BGP to
    origin-protocol: STATIC — and forward end-to-end IPv6 traffic across the
    encrypted tunnel.

## Testbed type

*   [topologies/ate_dut1_4links_dut2_ate.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/ate_dut1_4links_dut2_ate.testbed)

## Topology

Uses the VRF-free DEFAULT-only two-DUT topology from
[IPSEC-1.1](../staging/README.md), adding Tunnel1 in DEFAULT between
Loopback0.0 endpoints (2001:1:1:1::1 <-> 2001:2:2:2::2) with
CRYPTO-PROFILE attached and a 2001:3::/64 -> Tunnel1 static route on DUT1
in DEFAULT (overriding the 2001:3::/64 route learned from DUT2 via
eBGPv6):

```text
+------------------+     +----------------------------------------------------+                    +----------------------------------------------------+     +--------------------+
| ATE (Ingress)    |     |             DUT1 (AS 100, RID 1.1.1.1)             |                    |             DUT2 (AS 200, RID 2.2.2.2)             |     | ATE (Egress)       |
|                  |     |                                                    |                    |                                                    |     |                    |
|                  |     | +------------------------------------------------+ |                    | +------------------------------------------------+ |     |                    |
|                  |     | | VRF: DEFAULT (DEFAULT_INSTANCE)                | |                    | | VRF: DEFAULT (DEFAULT_INSTANCE)                | |     |                    |
| port1 (VLAN 100) |     | | port5.100 (V100): 2001:1::1/64                 | |                    | |                port5.100 (V100): 2001:3::2/64  |<----+-----+ 2001:3::10/64      |
| 2001:1::10/64    +-----+>|                                                | |   IPsec Tunnel1    | |                                                | |     +--------------------+
+------------------+     | | Tunnel1 (DEFAULT, IPv6 enabled)                +=+===CRYPTO-PROFILE===+=+ Tunnel1 (DEFAULT, IPv6 enabled)                | |       dot1q VLAN 100
  dot1q VLAN 100         | |   src: 2001:1:1:1::1 -> dst: 2001:2:2:2::2     | |  2.0.1: TUNNEL     | |   src: 2001:2:2:2::2 -> dst: 2001:1:1:1::1     | |
                         | |   2001:3::/64 -> Tunnel1 (overrides BGP)       | |  2.0.2: TRANSPORT  | |   (inner routes via connected 2001:3::/64)     | |
                         | |                                                | |                    | |                                                | |
                         | | Loopback0.0: 1.1.1.1/32, 2001:1:1:1::1/128     | |                    | | Loopback0.0: 2.2.2.2/32, 2001:2:2:2::2/128     | |
                         | | lag1.0: 2001:2::1/64 (eBGPv6 -> 2001:2::2)     +-+--------------------+-- 2001:2::2/64 (eBGPv6 -> 2001:2::1) :lag1.0      | |
                         | +------------------------------------------------+ |   STATIC LAG (p1)  | +------------------------------------------------+ |
                         +----------------------------------------------------+                    +----------------------------------------------------+
```

### Packet Frames per Segment

#### IPSEC-2.0.1 — IPsec Tunnel Mode (TUNNEL)

```text
1. ATE:port1 ---> DUT1:port5.100 (VRF: DEFAULT) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
        |
        |  DUT1: 2001:3::/64 -> Tunnel1 (CRYPTO-PROFILE, mode: TUNNEL)
        |    IPsec Tunnel Mode encrypts the full inner IPv6 packet and prepends
        |    a new Outer IPv6 header (2001:1:1:1::1 -> 2001:2:2:2::2) + ESP.
        v
2. DUT1:lag1.0 ---> DUT2:lag1.0 (VRF: DEFAULT) — IPsec Tunnel Mode (ESP)
   +-----+----------------------------------+----------+=============================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: Inner IPv6 (2001:1::10 ->        | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2   | SPI, Seq | 2001:3::10) | Payload  [Next Hdr = 41 IPv6] | + ICV    |
   +-----+----------------------------------+----------+=============================================+----------+
        |
        |  DUT2: Tunnel1 decrypts ESP, verifies inner IPv6 against TS-POLICY (any-to-any),
        |    strips Outer IPv6 + ESP, and routes inner IPv6 via connected 2001:3::/64.
        v
3. DUT2:port5.100 ---> ATE:port2 (VRF: DEFAULT) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
```

#### IPSEC-2.0.2 — IPsec Transport Mode (TRANSPORT) using UDP encapsulation

```text
1. ATE:port1 ---> DUT1:port5.100 (VRF: DEFAULT) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
        |
        |  DUT1: 2001:3::/64 -> Tunnel1 (tunnel-intf-mode: UDP, tunnel-intf-dst-port: 6080)
        |    Tunnel1 encapsulates the inner IPv6 packet with Outer IPv6
        |    (2001:1:1:1::1 -> 2001:2:2:2::2) + UDP (dst=6080) before encryption.
        v
2. DUT1:Tunnel1 (pre-encryption, VRF: DEFAULT) — UDP-Encapsulated IPv6
   +----------------------------------+----------+--------------------------+---------+
   | Outer IPv6 (NH=17, UDP)          | UDP      | Inner IPv6               | Payload |
   | 2001:1:1:1::1 -> 2001:2:2:2::2   | dst=6080 | 2001:1::10 -> 2001:3::10 |         |
   +----------------------------------+----------+--------------------------+---------+
        |
        |  DUT1: IPsec Transport Mode (CRYPTO-PROFILE, mode: TRANSPORT)
        |    Inserts ESP immediately after the Outer IPv6 header, encrypting
        |    the UDP (dst=6080) tunnel header and Inner IPv6 payload.
        v
3. DUT1:lag1.0 ---> DUT2:lag1.0 (VRF: DEFAULT) — IPsec Transport Mode (ESP)
   +-----+----------------------------------+----------+=====================================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: UDP (dst=6080) |                         | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2   | SPI, Seq | Inner IPv6 (2001:1::10 -> 2001:3::10) | Payload     | NH=17    |
   |     |                                  |          |                                                     | + ICV    |
   +-----+----------------------------------+----------+=====================================================+----------+
        |
        |  DUT2: Tunnel1 decrypts ESP (restoring UDP dst=6080 + Inner IPv6), verifies
        |    Outer IPv6 endpoints against TS-POLICY (2001:1:1:1::/64 <-> 2001:2:2:2::/64,
        |    protocol omitted (all protocols), port ANY), decapsulates UDP tunnel header, and routes inner IPv6
        |    via connected 2001:3::/64.
        v
4. DUT2:port5.100 ---> ATE:port2 (VRF: DEFAULT) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
```

### Tunnel and Mode Comparison

| Test | Tunnel1 VRF | Tunnel1 Encap Mode | DUT1 Tunnel1 (src -> dst) | DUT2 Tunnel1 (src -> dst) | IPsec Profile | CHILD-SA-POLICY Mode | TS-POLICY | OTG Flow (ATE:port1 -> ATE:port2) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| IPSEC-2.0.1 | DEFAULT | IPsec (native) | 2001:1:1:1::1 -> 2001:2:2:2::2 | 2001:2:2:2::2 -> 2001:1:1:1::1 | CRYPTO-PROFILE | openconfig-security-types:TUNNEL | Any-to-any (::/0 <-> ::/0, 0.0.0.0/0 <-> 0.0.0.0/0, protocol omitted, port: ANY) | 2001:1::10 -> 2001:3::10 (VLAN 100, 1000 pkts, 0% loss) |
| IPSEC-2.0.2 | DEFAULT | UDP (tunnel-intf-dst-port: 6080) | 2001:1:1:1::1 -> 2001:2:2:2::2 | 2001:2:2:2::2 -> 2001:1:1:1::1 | CRYPTO-PROFILE | openconfig-security-types:TRANSPORT | IPAM /64 subnets (2001:1:1:1::/64 <-> 2001:2:2:2::/64, protocol omitted, port: ANY) | 2001:1::10 -> 2001:3::10 (VLAN 100, 1000 pkts, 0% loss) |

## Procedure

### IPSEC-2.0.1 - IPsec Tunnel Mode (TUNNEL)

*   **Step 1 - Establish baseline underlay**:

    *   **Staging Config**: Apply the VRF-free IPSEC-1.1 staging
        configuration on DUTs.

    *   **eBGP Convergence**: Wait for inter-DUT eBGPv6 to be in state
        established.

    *   **Initial BGP Route**: Verify DUT1 initially installs the remote edge
        via BGP.

*   **Step 2 - Provision Tunnel Mode artifacts and tunnel interface**:

    *   **Tunnel Mode Config**: Apply IPSEC-1.2 for cryptographic artifacts
        in TUNNEL mode.

*   **Step 3 - Validate control-plane and tunnel state**:

    *   **eBGP Stability**: Verify inter-DUT eBGPv6 remains established.

    *   **Initial Tunnel State**: Verify tunnel interface state.

    *   **Profile Attachment**: Apply the crypto profile.

    *   **Protected Tunnel State**: Verify tunnel interface state.

*   **Step 4 - Validate end-to-end encrypted forwarding**:

    *   **Traffic Generation**: Transmit the baseline IPv6 OTG flow
        (ate_port1_to_port2_v6).

    *   **Loss Verification**: Verify 0% packet loss (1000 transmitted,
        1000 received).

*   **Step 5 - Revert cryptographic artifacts**:

    *   **Profile Detachment**: Remove crypto profile from tunnel interface.

### IPSEC-2.0.2 - IPsec Transport Mode (TRANSPORT) using UDP encapsulation

*   **Step 6 - Reconfigure tunnel and policy for Transport Mode**:

    *   **Underlay Retention**: Retaining previous configuration from the
        IPSEC-1.1 underlay.

    *   **Transport Mode Artifacts**: Apply IPSEC-1.2 for cryptographic
        artifacts in TRANSPORT mode.

    *   **UDP Tunnel Configuration**: Configure Tunnel1 with UDP outer
        encapsulation and UDP destination port 6080.

    *   **Scoped Traffic Selectors**: Configure TS-POLICY to be different
        from Any-to-Any, scoped to the IPAM encap/decap aggregates on both
        DUTs.

*   **Step 7 - Validate control-plane and tunnel state**:

    *   **eBGP Stability**: Verify inter-DUT eBGPv6 remains established.

    *   **Initial Tunnel State**: Verify tunnel interface state.

    *   **Profile Attachment**: Apply the crypto profile.

    *   **Protected Tunnel State**: Verify tunnel interface state.

*   **Step 8 - Validate end-to-end encrypted forwarding**:

    *   **Traffic Generation**: Transmit the baseline IPv6 OTG flow
        (ate_port1_to_port2_v6).

    *   **Loss Verification**: Verify 0% packet loss (1000 transmitted,
        1000 received).

*   **Step 9 - Revert cryptographic artifacts**:

    *   **Profile Detachment**: Remove crypto profile from tunnel interface.

#### DUT1

##### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "IPsec Tunnel 1 to DUT2",
          "enabled": true,
          "name": "Tunnel1",
          "type": "iana-if-type:tunnel"
        },
        "name": "Tunnel1",
        "openconfig-if-ipsec:ipsec": {
          "config": {
            "ipsec-profile": "CRYPTO-PROFILE"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:2:2:2::2",
            "src": "2001:1:1:1::1"
          },
          "ipv6": {
            "config": {
              "enabled": true
            }
          }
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
                "id": "Tunnel1",
                "interface": "Tunnel1"
              },
              "id": "Tunnel1"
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
                      "prefix": "2001:3::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0"
                          },
                          "index": "0",
                          "interface-ref": {
                            "config": {
                              "interface": "Tunnel1"
                            }
                          }
                        }
                      ]
                    },
                    "prefix": "2001:3::/64"
                  }
                ]
              }
            }
          ]
        }
      }
    ]
  },
  "security": {
    "openconfig-security-ike:ikev2": {
      "policies": {
        "policy": [
          {
            "config": {
              "ike-proposal": "IKE-PROPOSAL",
              "name": "IKE-POLICY"
            },
            "name": "IKE-POLICY"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "name": "IKE-PROPOSAL"
            },
            "name": "IKE-PROPOSAL"
          }
        ]
      }
    },
    "openconfig-security-ipsec:ipsec": {
      "ipsec-policies": {
        "ipsec-policy": [
          {
            "config": {
              "ipsec-proposal": "ESP-PROPOSAL",
              "lifetime-packets": "10000000",
              "lifetime-seconds": "3600",
              "mode": "openconfig-security-types:TUNNEL",
              "name": "CHILD-SA-POLICY",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY"
            },
            "name": "CHILD-SA-POLICY"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY",
              "name": "CRYPTO-PROFILE"
            },
            "name": "CRYPTO-PROFILE"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "encryption-algorithm": "openconfig-keychain-types:AES_256_GCM_128",
              "name": "ESP-PROPOSAL",
              "protocol": "openconfig-security-types:IPPROTO_ESP"
            },
            "name": "ESP-PROPOSAL"
          }
        ]
      },
      "traffic-selector-policies": {
        "traffic-selector-policy": [
          {
            "config": {
              "name": "TS-POLICY"
            },
            "name": "TS-POLICY",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": "ANY",
                    "local-prefix": "::/0",
                    "remote-port": "ANY",
                    "remote-prefix": "::/0"
                  },
                  "id": 1
                },
                {
                  "config": {
                    "id": 2,
                    "local-port": "ANY",
                    "local-prefix": "0.0.0.0/0",
                    "remote-port": "ANY",
                    "remote-prefix": "0.0.0.0/0"
                  },
                  "id": 2
                }
              ]
            }
          }
        ]
      }
    }
  }
}
```

### IPSEC-2.0.2 - IPsec Transport Mode (TRANSPORT)

*   **Step 1 - Reconfigure tunnel and policy for Transport Mode**: Retaining
    the IPSEC-1.1 underlay and DUT1 static route 2001:3::/64 -> Tunnel1
    from IPSEC-2.0.1, configure Tunnel1 with UDP outer encapsulation
    (tunnel-intf-mode: UDP, tunnel-intf-dst-port: 6080), switch CHILD-SA-POLICY to
    TRANSPORT mode, and scope TS-POLICY to the IPAM encap/decap /64
    aggregates on both DUTs per the comparison table and Canonical OC below.

*   **Step 2 - Validate control-plane and tunnel state**: Verify
    CHILD-SA-POLICY reports TRANSPORT mode, Tunnel1 is operationally UP
    with tunnel-intf-mode: UDP, tunnel-intf-dst-port: 6080, and CRYPTO-PROFILE
    attached on both DUTs, and 2001:3::/64 in DUT1 DEFAULT IPv6 AFT
    remains origin-protocol: STATIC.

*   **Step 3 - Validate end-to-end encrypted forwarding**: Re-run the baseline
    IPv6 OTG flow (ate_port1_to_port2_v6, 1000 fixed packets) from
    ATE:port1 to ATE:port2 and verify 0% packet loss (1000 transmitted,
    1000 received).

#### DUT1

##### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "IPsec Tunnel 1 to DUT2",
          "enabled": true,
          "name": "Tunnel1",
          "type": "iana-if-type:tunnel"
        },
        "name": "Tunnel1",
        "openconfig-if-ipsec:ipsec": {
          "config": {
            "ipsec-profile": "CRYPTO-PROFILE"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:2:2:2::2",
            "src": "2001:1:1:1::1",
            "tunnel-intf-dst-port": 6080,
            "tunnel-intf-mode": "openconfig-if-tunnel:UDP"
          },
          "ipv6": {
            "config": {
              "enabled": true
            }
          }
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
                "id": "Tunnel1",
                "interface": "Tunnel1"
              },
              "id": "Tunnel1"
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
                      "prefix": "2001:3::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0"
                          },
                          "index": "0",
                          "interface-ref": {
                            "config": {
                              "interface": "Tunnel1"
                            }
                          }
                        }
                      ]
                    },
                    "prefix": "2001:3::/64"
                  }
                ]
              }
            }
          ]
        }
      }
    ]
  },
  "security": {
    "openconfig-security-ike:ikev2": {
      "policies": {
        "policy": [
          {
            "config": {
              "ike-proposal": "IKE-PROPOSAL",
              "name": "IKE-POLICY"
            },
            "name": "IKE-POLICY"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "name": "IKE-PROPOSAL"
            },
            "name": "IKE-PROPOSAL"
          }
        ]
      }
    },
    "openconfig-security-ipsec:ipsec": {
      "ipsec-policies": {
        "ipsec-policy": [
          {
            "config": {
              "ipsec-proposal": "ESP-PROPOSAL",
              "lifetime-packets": "10000000",
              "lifetime-seconds": "3600",
              "mode": "openconfig-security-types:TRANSPORT",
              "name": "CHILD-SA-POLICY",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY"
            },
            "name": "CHILD-SA-POLICY"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY",
              "name": "CRYPTO-PROFILE"
            },
            "name": "CRYPTO-PROFILE"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "encryption-algorithm": "openconfig-keychain-types:AES_256_GCM_128",
              "name": "ESP-PROPOSAL",
              "protocol": "openconfig-security-types:IPPROTO_ESP"
            },
            "name": "ESP-PROPOSAL"
          }
        ]
      },
      "traffic-selector-policies": {
        "traffic-selector-policy": [
          {
            "config": {
              "name": "TS-POLICY"
            },
            "name": "TS-POLICY",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": "ANY",
                    "local-prefix": "2001:1:1:1::/64",
                    "remote-port": "ANY",
                    "remote-prefix": "2001:2:2:2::/64"
                  },
                  "id": 1
                }
              ]
            }
          }
        ]
      }
    }
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/config/name:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/type:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/ipsec/config/ipsec-profile:
  /interfaces/interface/ipsec/state/ipsec-profile:
  /interfaces/interface/tunnel/config/src:
  /interfaces/interface/tunnel/config/dst:
  /interfaces/interface/tunnel/config/tunnel-intf-mode:
  /interfaces/interface/tunnel/config/tunnel-intf-dst-port:
  /interfaces/interface/tunnel/state/src:
  /interfaces/interface/tunnel/state/dst:
  /interfaces/interface/tunnel/state/tunnel-intf-mode:
  /interfaces/interface/tunnel/state/tunnel-intf-dst-port:
  /interfaces/interface/tunnel/ipv6/config/enabled:
  /interfaces/interface/tunnel/ipv6/state/enabled:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/state/interface:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/interface-ref/config/interface:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/interface-ref/state/interface:
  /security/ipsec/ipsec-policies/ipsec-policy/config/mode:
  /security/ipsec/ipsec-policies/ipsec-policy/state/mode:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```

## Cleanup

All configurations and state changes introduced during this test (including the
logical tunnel interfaces, static routes, underlay staging configuration, and
cryptographic profiles/policies) must be completely reverted, restoring the
DUTs to their baseline operational state.

## Required Minimum DUT platform

*   KNE - containerized router device
