# IPSEC-3.0: IPsec Transport Mode — Multi-Tenant VRF Separation and LSP Stitching

## Summary

This test profile validates **IPsec Transport Mode** with multi-tenant support
for IP and validates seamless steering between an IPsec-protected UDP tunnel
and a label switched path (MPLSoUDP).

The test profile builds on top of:

*   **[IPSEC-1.1](../staging/README.md)**:

    *   **Tenant VRFs**: Ingress and egress tenant L3VRF instances.

    *   **Provider Underlay**: DEFAULT instance with loopback and eBGPv6.

*   **[IPSEC-1.2](../config/README.md)**:

    *   **Cryptographic Artifacts**: Provisions the full IPsec cryptographic
        artifact.

*   **[IPSEC-2.0.2](../base/README.md)**:

    *   **Base Transport Mode Setup**: Reuses the base IPsec Transport Mode
        configuration and test setup (UDP encapsulation mode on destination
        port 6080).

It validates three forwarding scenarios, with an intermediate edge-interface
reconfiguration (IPSEC-3.2.1) before the LSP tests:

1.  **IPSEC-3.1.1** — Tenant VRF Separation (IPv6 over IPsec Transport Mode)

    *   **Ingress Traffic**: ATE port1 sends plain IPv6 traffic.

    *   **DUT1 Encapsulation and Encryption**: DUT1 encapsulates in UDP (port
        6080) and protects in place with ESP Transport Mode.

    *   **DUT2 Decryption and Forwarding**: DUT2 decrypts ESP, decapsulates
        UDP, and forwards plain IPv6 out VRF EGRESS.

    *   **Egress Verification**: ATE port2 receives plain IPv6 traffic.

    *   **Cleanup**: Clean up IPSEC-3.1.1 routes before transitioning to the
        LSP tests.

2.  **IPSEC-3.2.1** — Reconfigure DUT2 Edge Interface from VRF EGRESS to DEFAULT

    *   **LSP Interface Requirement**: LSPs are utilized to transport packets
        in a shared tenant network. When stitching between the IPsec tunnel and
        the LSP to steer traffic between the two paths, the interface where
        packets enter or exit the LSP path must run in DEFAULT VRF so traffic
        is forwarded via an LSP path instead of tenant VRF IP routing.

    *   **Interface Rebinding**: After IPSEC-3.1.1 cleanup, DUT2 moves its edge
        interface (port5.100) from VRF EGRESS to DEFAULT VRF and reprovisions
        routing on DEFAULT so MPLSoUDP packets can be forwarded between DUT2
        and ATE for IPSEC-3.3.1 and IPSEC-3.3.2.

3.  **IPSEC-3.3.1** — Secure Path to LSP Path Steering (IPsec Transport Mode to MPLSoUDP)

    *   **LSP Forwarding Context**: LSP paths are utilized (with DUT2 edge
        interface in DEFAULT VRF per IPSEC-3.2.1).

    *   **Ingress Traffic**: ATE port1 sends plain IPv6 traffic.

    *   **DUT1 MPLS Imposition and Encryption**: DUT1 imposes MPLS service
        label 10000, encapsulates in UDP (port 6080), and protects in place
        with ESP Transport Mode.

    *   **DUT2 Decryption and Single-Pass Label Swap**: DUT2 decrypts ESP,
        decapsulates UDP, and swaps MPLS label 10000 directly to label 20000
        with outer UDPv6 encapsulation (MPLSoUDP) toward ATE in a single
        forwarding pass in DEFAULT (no tenant IP route needed in DEFAULT).

    *   **Egress Verification**: ATE port2 receives label traffic (MPLSoUDP
        with MPLS label 20000).

4.  **IPSEC-3.3.2** — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Transport Mode)

    *   **Ingress Label Traffic**: ATE port2 sends label traffic (MPLSoUDP with
        MPLS label 20000) destined to DUT2.

    *   **DUT2 Global Decapsulation**: DUT2 strips outer IPv6 + UDP via a
        DEFAULT-level global decapsulation policy.

    *   **DUT2 Label Swap and Tunnel Stitching**: DUT2 matches incoming MPLS
        label 20000 in DEFAULT and swaps to MPLS label 10000 directly into the
        IPsec tunnel (UDP 6080 + ESP Transport Mode).

    *   **DUT1 Decryption and LSP Pop**: DUT1 decrypts ESP, decapsulates UDP,
        and pops MPLS label 10000 into VRF INGRESS.

    *   **Egress Verification**: ATE port1 receives plain IPv6 traffic.

## Network Requirements

To support private-network separation for IP and non-IP flows using IPsec as a
secure transport, each IPsec gateway (DUT) MUST satisfy the following
conceptual network requirements:

### 1. Provider Underlay, Tenant VRF Separation, and LSP Interface Placement

*   **Underlay Isolation**: Each gateway MUST maintain the underlay transport
    and loopback endpoints in DEFAULT.

*   **Tenant VRF Separation**: For tenant IP forwarding (IPSEC-3.1.1), each
    gateway MUST isolate tenant edge attachments into dedicated L3VRF network
    instances so multiple private tenant networks can share the same underlay
    network without leaking tenant routes into DEFAULT.

*   **LSP Edge Interface Placement**: For IPsec-to-LSP stitching (IPSEC-3.2.1,
    IPSEC-3.3.1, and IPSEC-3.3.2), the gateway MUST support rebinding the
    LSP-facing edge interface (DUT2 port5.100) from tenant VRF EGRESS into
    DEFAULT and reprovisioning DEFAULT routing so MPLSoUDP traffic is
    switched/forwarded on the LSP path in DEFAULT.

### 2. IPsec Transport Mode Profile Attachment

*   **UDP Tunnel Profile Attachment**: Each gateway MUST attach the Transport
    Mode IPsec profile to a logical tunnel interface configured for UDP
    encapsulation on destination port 6080.

*   **Single-Source Encapsulation and In-Place ESP**: The tunnel interface MUST
    serve as the single source of truth for outer IPv6 + UDP encapsulation, and
    ESP Transport Mode MUST protect the UDP header and payload in place
    (changing the outer IPv6 next header from UDP to ESP) without adding a
    second outer IP header or duplicating UDP parameters on static next-hops.

### 3. Multi-Tenant IPsec Transport Mode for IP Traffic Forwarding

*   **Ingress Cross-VRF Steering**: On ingress, a gateway MUST support
    cross-VRF steering from a tenant L3VRF into the UDP-encapsulating IPsec
    tunnel in DEFAULT via a static next-hop group without MPLS encapsulation.

*   **Egress Cross-VRF Lookup**: On egress, after ESP decryption and UDP
    decapsulation expose the inner IPv6 packet in DEFAULT, the gateway MUST
    support cross-VRF static routing into the destination tenant L3VRF with
    zero packet loss.

### 4. Multi-Tenant Egress Steering to an LSP Path — IPv6 to MPLSoUDP

*   **Scoped UDP Traffic Selectors**: Gateways MUST support narrowing Transport
    Mode traffic selectors to UDP destination port 6080 selectors matching
    forward and reverse flows across the /64 IPAM encap/decap subnets.

*   **Ingress MPLS Service Label Imposition**: On ingress, a tenant L3VRF
    static next-hop group MUST support pushing an MPLS service label (10000)
    and forwarding cross-VRF directly into the UDP-encapsulating IPsec
    Transport Mode tunnel.

*   **Egress Single-Pass Label Swap and MPLSoUDP Encapsulation**: On egress
    (with the LSP-facing edge interface in DEFAULT per IPSEC-3.2.1), after ESP
    decryption and UDP decapsulation expose the ingress MPLS service label
    (10000), the gateway MUST match it via a static egress LSP in DEFAULT
    referencing an encapsulating next-hop group to swap directly to the egress
    MPLS label (20000) and outer UDPv6 header (MPLSoUDP) in a single pass,
    without requiring per-tenant IP static routes in DEFAULT.

*   **Arbitrary Remote Tenant Destinations**: The inner destination address
    reached over the LSP path is not limited to directly connected edge
    interface subnets and MAY be any remote tenant prefix behind the LSP peer.
    In this profile, the remote tenant endpoint 2001:CAFE::A/128 behind ATE
    port2

### 5. Multi-Tenant Ingress Steering from an LSP Path — MPLSoUDP to IPv6

*   **Global MPLSoUDP Decapsulation**: On the DEFAULT LSP-facing edge
    interface, the gateway MUST support a DEFAULT-level global MPLSoUDP
    decapsulation policy matching outer IPv6 destination and UDP destination
    port to expose the incoming egress MPLS label (20000) without per-interface
    policy bindings.

*   **Direct LSP-to-Tunnel Stitching**: The gateway MUST support matching the
    exposed MPLS label (20000) via a static egress LSP in DEFAULT that swaps to
    label 10000 and forwards directly into the IPsec Transport Mode tunnel
    without tenant-VRF static routes or duplicate encapsulation headers.

*   **Remote Decryption and Tenant Delivery**: At the remote gateway, ESP
    decryption and UDP decapsulation MUST expose the MPLS label (10000) for a
    static egress LSP to pop into the remote tenant L3VRF (INGRESS) and deliver
    native plain IPv6 with zero packet loss.

## Testbed type

*   [topologies/ate_dut1_4links_dut2_ate.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/ate_dut1_4links_dut2_ate.testbed)

## Topology

This test uses two logical VRF topologies over the same physical testbed, both
built on IPSEC-1.1 underlay staging, IPSEC-1.2 cryptographic artifacts, and an
IPsec Transport Mode

### Topology 1 — Tenant VRF Separation

*   **Tenant VRF Isolation**: Both customer edge attachments are isolated in
    private tenant VRFs.

*   **Tunnel Forwarding**: IPv6 forwarding across Tunnel1 overlay and underlay.

```text
+---------------+      +----------------------------------------+                      +----------------------------------------+      +---------------+
| ATE (port1)   |      |                  DUT1                  |                      |                  DUT2                  |      | ATE (port2)   |
| 2001:1::10/64 |<---->| +------------------------------------+ |                      | +------------------------------------+ |<---->| 2001:3::10/64 |
|               | V100 | | VRF: INGRESS (port5.100)           | |                      | | VRF: EGRESS (port5.100)            | | V100 |               |
|  Plain IPv6   |      | | 0/0, ::/0 -> Tunnel1 (DEFAULT)     | |                      | |                                    | |      |  Plain IPv6   |
+---------------+      | +-----------------+------------------+ |                      | +-----------------^------------------+ |      +---------------+
                       |                   v                    |   IPsec Transport    |                   |                    |
                       | +------------------------------------+ |   (UDP:6080 + ESP)   | +-----------------+------------------+ |
                       | | VRF: DEFAULT                       | |                      | | VRF: DEFAULT                       | |
                       | | Tunnel1                            +=+======================+=+ Tunnel1                            | |
                       | |                                    | |                      | | 2001:3::10/128 -> EGRESS           | |
                       | | lag1.0 (eBGPv6)                    +-+----------------------+-+ lag1.0 (eBGPv6)                    | |
                       | +------------------------------------+ |      STATIC LAG      | +------------------------------------+ |
                       +----------------------------------------+                      +----------------------------------------+
```

### Topology 2 — IPsec-to-LSP Stitching with DUT2 Edge in DEFAULT

*   **DUT2 Interface Rebinding**: IPSEC-3.2.1 moves DUT2 edge interface from
    tenant VRF EGRESS to DEFAULT, so MPLSoUDP traffic on the LSP-facing
    interface is switched/forwarded via LSP paths.

```text
+---------------+      +----------------------------------------+                      +----------------------------------------+      +-----------------+
| ATE (port1)   |      |                  DUT1                  |                      |                  DUT2                  |      | ATE (port2)     |
| 2001:1::10/64 |<---->| +------------------------------------+ |                      | +------------------------------------+ |<---->| 2001:3::10/64   |
|               | V100 | | VRF: INGRESS (port5.100)           | |                      | | VRF: DEFAULT (port5.100)           | | V100 | (2001:CAFE::A)  |
|  Plain IPv6   |      | | 0/0, ::/0 -> MPLS 10000 + Tunnel1  | |                      | | 2.2.2:                             | |      |   MPLSoUDP      |
+---------------+      | +-----------------+------------------+ |   IPsec Transport    | |   LSP in:10000 -> MPLS 20000+UDP   | |      | (Label 20000)   |
                       |                   ^                    |   (UDP:6080 + ESP,   | |   2001:3::100/128 -> 2001:3::10    | |      +-----------------+
                       |                   v                    |     MPLS 10000)      | |                                    | |
                       | +------------------------------------+ |                      | | 2.2.3:                             | |
                       | | VRF: DEFAULT                       | |                      | |   DECAP 2001:2:2:2::200:6080       | |
                       | | 2.2.3: LSP in:10000 -> INGRESS     | |                      | |   LSP in:20000 -> 10000 + Tunnel1  | |
                       | | Tunnel1                            +=+======================+=+ Tunnel1                            | |
                       | | lag1.0 (eBGPv6)                    +-+----------------------+-+ lag1.0 (eBGPv6)                    | |
                       | +------------------------------------+ |      STATIC LAG      | +------------------------------------+ |
                       +----------------------------------------+                      +----------------------------------------+
```

### Packet Headers per Interface

#### IPSEC-3.1.1 — Tenant VRF Separation (IPv6 over IPsec Transport Mode)

```text
1. ATE:port1 (Tx) ---> DUT1:port5.100 (Rx, VRF: INGRESS) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
        |
        |  DUT1 VRF INGRESS: default static route forwards cross-VRF into Tunnel1 in DEFAULT (no MPLS)
        |  DUT1 Tunnel1 (UDP encapsulation, port 6080):
        |    wraps inner IPv6 in Outer IPv6 (2001:1:1:1::1 -> 2001:2:2:2::2) + UDP(dst=6080)
        v
2. DUT1:Tunnel1 (pre-encryption, VRF: DEFAULT) — UDP-Encapsulated IPv6
   +----------------------------------+----------+--------------------------+---------+
   | Outer IPv6 (NH=17, UDP)          | UDP      | Inner IPv6               | Payload |
   | 2001:1:1:1::1 -> 2001:2:2:2::2   | dst=6080 | 2001:1::10 -> 2001:3::10 |         |
   +----------------------------------+----------+--------------------------+---------+
        |
        |  DUT1 IPsec ESP Transport Mode:
        |    reuses Tunnel1 Outer IPv6 header in place (NH=17 -> NH=50),
        |    inserts ESP directly after Outer IPv6, and encrypts UDP(dst=6080) | Inner IPv6
        v
3. DUT1:lag1.0 (Tx) ---> DUT2:lag1.0 (Rx, VRF: DEFAULT) — IPsec Transport Mode (ESP)
   +-----+----------------------------------+----------+=====================================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: UDP (dst=6080) |                         | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2   | SPI, Seq | Inner IPv6 (2001:1::10 -> 2001:3::10) | Payload     | NH=17    |
   |     |                                  |          |                                                     | + ICV    |
   +-----+----------------------------------+----------+=====================================================+----------+
        |
        |  DUT2 Tunnel1: decrypts ESP (restoring UDP dst=6080 + Inner IPv6),
        |    decapsulates Outer IPv6 + UDP(dst=6080), and routes inner IPv6 via
        |    DEFAULT cross-VRF lookup 2001:3::10/128 -> VRF EGRESS -> connected 2001:3::/64
        v
4. DUT2:port5.100 (Tx, VRF: EGRESS) ---> ATE:port2 (Rx, 1000/1000 plain IPv6, 0% loss)
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
```

#### IPSEC-3.3.1 — Secure Path to LSP Path Steering (IPsec Transport Mode to MPLSoUDP)

*   **Ingress Traffic**: ATE sends plain IPv6 into DUT1 VRF INGRESS.

*   **DUT1 MPLS and IPsec Encapsulation**: DUT1 pushes MPLS label 10000 into
    the UDP-encapsulating IPsec Transport Mode tunnel.

*   **DUT2 Decryption and MPLSoUDP Forwarding**: DUT2 decrypts, swaps to MPLS
    label 20000 with outer UDPv6 in DEFAULT, and forwards out DUT2.

```text
1. ATE:port1 (Tx) ---> DUT1:port5.100 (Rx, VRF: INGRESS)
   +-------------------+----------+----------------------------+---------+
   | Eth               | 802.1Q   | IPv6                       | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:CAFE::A |         |
   +-------------------+----------+----------------------------+---------+
        |
        |  DUT1 VRF INGRESS: default static route pushes MPLS(10000, BoS=1) and forwards cross-VRF into Tunnel1 in DEFAULT
        |  DUT1 Tunnel1 (UDP encapsulation, port 6080):
        |    wraps MPLS(10000) | Inner IPv6 in Outer IPv6 (2001:1:1:1::1 -> 2001:2:2:2::2) + UDP(dst=6080)
        v
2. DUT1:Tunnel1 (pre-encryption, VRF: DEFAULT)
   +---------------------------------+----------+--------------+----------------------------+---------+
   | Outer IPv6 (NH=17, UDP)         | UDP      | MPLS         | Inner IPv6                 | Payload |
   | 2001:1:1:1::1 -> 2001:2:2:2::2  | dst=6080 | 10000, BoS=1 | 2001:1::10 -> 2001:CAFE::A |         |
   +---------------------------------+----------+--------------+----------------------------+---------+
        |
        |  DUT1 IPsec ESP Transport Mode:
        |    reuses Tunnel1 Outer IPv6 header in place (NH=17 -> NH=50),
        |    inserts ESP directly after Outer IPv6, and encrypts UDP | MPLS | Inner IPv6
        |    -> routed via underlay out DUT1:lag1.0
        v
3. DUT1:lag1.0 (Tx) ---> DUT2:lag1.0 (Rx, VRF: DEFAULT)
   IPsec ESP Transport Mode (reuses Tunnel1 Outer IPv6; no additional outer headers):
   +-----+---------------------------------+----------+================================================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)         | ESP Hdr  | Encrypted: UDP (dst=6080) | MPLS (10000, BoS=1) |              | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2  | SPI, Seq | Inner IPv6 (2001:1::10 -> 2001:CAFE::A) | Payload              | NH=17    |
   |     |                                 |          |                                                                | + ICV    |
   +-----+---------------------------------+----------+================================================================+----------+
        |
        |  DUT2 Tunnel1: decrypts ESP (restoring NH=17 UDP + MPLS 10000 + Inner IPv6)
        |    and strips Tunnel1 Outer IPv6 + UDP(dst=6080) -> exposes MPLS(10000, BoS=1)
        |  DUT2 DEFAULT static egress LSP: matches incoming label 10000 -> encapsulating next-hop group
        |    swaps MPLS(10000 -> 20000, BoS=1) + UDP(dport=6080) + Outer IPv6 toward 2001:3::100/128
        |    -> routed to 2001:3::10 out DUT2:port5.100 (single pass, no tenant IP route in DEFAULT)
        v
4. DUT2:port5.100 (Tx, VRF: DEFAULT) ---> ATE:port2 (Rx, PCAP verified)
   +-------------------+----------+----------------------------------+----------+--------------+----------------------------+---------+
   | Eth               | 802.1Q   | Outer IPv6                       | UDP      | MPLS         | Inner IPv6                 | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:2:2:2::2 -> 2001:3::100     | dst=6080 | 20000, BoS=1 | 2001:1::10 -> 2001:CAFE::A |         |
   +-------------------+----------+----------------------------------+----------+--------------+----------------------------+---------+
```

#### IPSEC-3.3.2 — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Transport Mode)

*   **Return Path Context**: Unidirectional return path (with DUT2 in DEFAULT).

*   **Ingress Label Traffic**: ATE sends pre-encapsulated MPLSoUDP (label
    20000) into DUT2 DEFAULT VRF.

*   **DUT2 Decapsulation and Label Swap**: DUT2 decapsulates the outer IPv6 +
    UDP headers and swaps label 20000 to label 10000.

*   **DUT2 Tunnel Injection**: DUT2 forwards the MPLS label 10000 into the
    IPsec Transport Mode tunnel.

*   **DUT1 Decryption and Tenant Delivery**: DUT1 decrypts, pops MPLS label
    10000 into VRF INGRESS, and delivers plain IPv6 to ATE port1.

```text
1. ATE:port2 (Tx) ---> DUT2:port5.100 (Rx, VRF: DEFAULT) — Pre-Encapsulated IPv6oMPLSoUDP (destined to DUT2)
   +-------------------+----------+-----------------------------------+----------+--------------+----------------------------+---------+
   | Eth               | 802.1Q   | Outer IPv6 (NH=17, UDP)           | UDP      | MPLS         | Inner IPv6                 | Payload |
   | ATE:p2 -> DUT2:p5 | VLAN 100 | 2001:FFFF::200 -> 2001:2:2:2::200 | dst=6080 | 20000, BoS=1 | 2001:CAFE::A -> 2001:1::10 |         |
   +-------------------+----------+-----------------------------------+----------+--------------+----------------------------+---------+
        |
        |  DUT2 DEFAULT global decap policy (2001:2:2:2::200:6080): strips Outer IPv6 + UDP -> exposes MPLS(20000, BoS=1)
        |  DUT2 DEFAULT static egress LSP: matches incoming label 20000 -> swaps to label 10000 directly into Tunnel1
        |  DUT2 Tunnel1 (UDP encapsulation, port 6080):
        |    wraps MPLS(10000) | Inner IPv6 in Outer IPv6 (2001:2:2:2::2 -> 2001:1:1:1::1) + UDP(dst=6080)
        v
2. DUT2:Tunnel1 (pre-encryption, VRF: DEFAULT)
   +---------------------------------+----------+--------------+----------------------------+---------+
   | Outer IPv6 (NH=17, UDP)         | UDP      | MPLS         | Inner IPv6                 | Payload |
   | 2001:2:2:2::2 -> 2001:1:1:1::1  | dst=6080 | 10000, BoS=1 | 2001:CAFE::A -> 2001:1::10 |         |
   +---------------------------------+----------+--------------+----------------------------+---------+
        |
        |  DUT2 IPsec ESP Transport Mode:
        |    reuses Tunnel1 Outer IPv6 header in place (NH=17 -> NH=50),
        |    inserts ESP directly after Outer IPv6, and encrypts UDP | MPLS | Inner IPv6
        |    -> routed via underlay out DUT2:lag1.0
        v
3. DUT2:lag1.0 (Tx) ---> DUT1:lag1.0 (Rx, VRF: DEFAULT)
   IPsec ESP Transport Mode (reuses Tunnel1 Outer IPv6; no additional outer headers):
   +-----+---------------------------------+----------+================================================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)         | ESP Hdr  | Encrypted: UDP (dst=6080) | MPLS (10000, BoS=1) |              | ESP Trlr |
   |     | 2001:2:2:2::2 -> 2001:1:1:1::1  | SPI, Seq | Inner IPv6 (2001:CAFE::A -> 2001:1::10) | Payload              | NH=17    |
   |     |                                 |          |                                                                | + ICV    |
   +-----+---------------------------------+----------+================================================================+----------+
        |
        |  DUT1 Tunnel1: decrypts ESP (restoring NH=17 UDP + MPLS 10000 + Inner IPv6)
        |    and strips Tunnel1 Outer IPv6 + UDP(dst=6080) -> exposes MPLS(10000, BoS=1)
        |  DUT1 DEFAULT static egress LSP: matches incoming label 10000 and pops MPLS label into VRF INGRESS
        |  DUT1 VRF INGRESS: connected 2001:1::/64 on DUT1:port5.100 -> native IPv6 to ATE:port1
        v
4. DUT1:port5.100 (Tx, VRF: INGRESS) ---> ATE:port1 (Rx, 1000/1000 plain IPv6 + PCAP verified)
   +-------------------+----------+----------------------------+---------+
   | Eth               | 802.1Q   | Inner IPv6                 | Payload |
   | DUT1:p5 -> ATE:p1 | VLAN 100 | 2001:CAFE::A -> 2001:1::10 |         |
   +-------------------+----------+----------------------------+---------+
```

## Procedure

### Test Flow (IPSEC-3.1.1, IPSEC-3.2.1, IPSEC-3.3.1, and IPSEC-3.3.2)

*   **Baseline Setup (IPSEC-1.1 + Tenant VRFs + IPSEC-1.2 + IPSEC-2.0.2)**:

    *   **Underlay and Tenant VRFs**: Apply [IPSEC-1.1](../staging/README.md)
        underlay staging in DEFAULT on DUT1 and DUT2, placing customer edge
        interfaces (port5.100) into private tenant VRFs (INGRESS on DUT1,
        EGRESS on DUT2).

    *   **Crypto Artifacts and Tunnel Setup**: Provision
        [IPSEC-1.2](../config/README.md) cryptographic artifacts and configure
        the logical IPsec tunnel interface in DEFAULT for UDP encapsulation on
        destination port 6080 with the Transport Mode IPsec profile attached on
        both DUTs.

    *   **Control-Plane and Tunnel Verification**: Verify inter-DUT eBGPv6
        reaches ESTABLISHED and the tunnel interface is operationally UP in UDP
        encapsulation mode (port 6080) using IPsec Transport Mode on both DUTs.

*   **IPSEC-3.1.1 — Tenant VRF Separation (IPv6 over IPsec Transport Mode)**:

    > [!IMPORTANT]
    > **Goal**: Validate baseline cross-VRF IPv6 forwarding across the
    > UDP-encapsulated IPsec Transport Mode tunnel (`DEFAULT`) without MPLS
    > encapsulation, before introducing MPLS service labels for overlapping
    > tenant IP space in `IPSEC-3.3.1` and `IPSEC-3.3.2`.

    *   **DUT1 Ingress Steering**: On DUT1 in VRF INGRESS, configure default
        static routes (0.0.0.0/0 and ::/0) pointing cross-VRF to the IPsec
        tunnel in DEFAULT without MPLS encapsulation.

    *   **DUT2 Egress VRF Lookup**: On DUT2 in DEFAULT, install a cross-VRF
        lookup static route for 2001:3::10/128 into VRF EGRESS.

    *   **Traffic Verification**: Transmit 1000 plain IPv6 packets from ATE
        port1 to ATE port2 across the tunnel and verify 0% packet loss.

    *   **Route Cleanup**: Clean up the IPSEC-3.1.1 static routes before
        transitioning to the LSP tests.

*   **IPSEC-3.2.1 — Reconfigure DUT2 Edge Interface from VRF EGRESS to DEFAULT**:

    *   **Interface Move and Routing Reprovisioning**: Remove DUT2 port5.100
        from tenant VRF EGRESS, rebind port5.100 (2001:3::2/64) to DEFAULT, and
        reprovision routing on DEFAULT so LSP and MPLSoUDP forwarding for
        IPSEC-3.3.1 and IPSEC-3.3.2 operates in DEFAULT.

*   **IPSEC-3.3.1 — Secure Path to LSP Path Steering (IPsec Transport Mode to MPLSoUDP)**:

    > [!IMPORTANT]
    > **Goal**: Support overlapping/duplicated tenant IP address space by
    > distinguishing tenants with an MPLS service label (`10000`), avoiding
    > tenant IP routes in `DEFAULT`. Because native IPsec Tunnel Mode carries
    > IP payloads only, the labeled packet is encapsulated in a UDP tunnel
    > interface (`tunnel-intf-dst-port: 6080`) and protected in place with
    > IPsec ESP Transport Mode.

    *   **Scoped UDP Traffic Selectors**: Narrow the Transport Mode
        traffic-selector policy on both DUTs to UDP port 6080 selectors
        matching forward (2001:1:1:1::/64 any port -> 2001:2:2:2::/64 port
        6080) and reverse (2001:2:2:2::/64 any port -> 2001:1:1:1::/64 port
        6080) flows.

    *   **DUT1 MPLS Label Imposition**: On DUT1 in VRF INGRESS, update the
        ingress next-hop group to push MPLS label 10000 and forward cross-VRF
        directly into the tunnel in DEFAULT.

    *   **DUT2 Single-Pass LSP Swap and MPLSoUDP Encapsulation**: On DUT2 in
        DEFAULT, install underlay static route 2001:3::100/128 -> 2001:3::10,
        configure an encapsulating next-hop group imposing MPLS label 20000 and
        outer UDPv6 (2001:2:2:2::2 -> 2001:3::100, destination port 6080), and
        configure a static egress LSP matching incoming label 10000 referencing
        that next-hop group directly (single-pass swap without requiring a
        tenant IP route in DEFAULT).

    *   **Traffic and Header Verification**: Transmit 1000 plain IPv6 packets
        destined to 2001:CAFE::A from ATE port1, capture on ATE port2, and
        verify 0% loss with headers:

        *   **Outer Transport**: Outer IPv6 (2001:2:2:2::2 -> 2001:3::100), UDP
            (destination port 6080).

        *   **MPLS Header**: MPLS (label 20000, BoS=1).

        *   **Inner Payload**: Inner IPv6 (2001:1::10 -> 2001:CAFE::A).

*   **IPSEC-3.3.2 — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Transport Mode)**:

    *   **DUT2 Global Decap and LSP Stitching**: Retaining the scoped UDP port
        6080 traffic selectors and DUT2 port5.100 in DEFAULT, configure on DUT2
        a DEFAULT-level global MPLSoUDP decapsulation policy matching
        2001:2:2:2::200/128 on UDP port 6080 and a DEFAULT static egress LSP
        matching incoming label 20000 to swap to label 10000 directly into the
        IPsec tunnel.

    *   **DUT1 LSP Pop into Tenant VRF**: On DUT1 in DEFAULT, configure a
        static egress LSP matching incoming label 10000 to pop into tenant VRF
        INGRESS.

    *   **Traffic and Decapsulation Verification**: Transmit 1000
        pre-encapsulated IPv6oMPLSoUDP packets destined to DUT2
        (2001:2:2:2::200, UDP port 6080, MPLS label 20000) from ATE port2,
        capture on ATE port1, and verify 0% loss (1000/1000) with plain inner
        IPv6 (2001:CAFE::A -> 2001:1::10) frames and zero packets retaining
        outer UDP or MPLS headers.

### Canonical OC — IPSEC-3.1.1 (Topology 1)

#### DUT1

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
            "ipsec-profile": "CRYPTO-PROFILE-TRANSPORT"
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
          "name": "INGRESS",
          "type": "openconfig-network-instance-types:L3VRF"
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
        "name": "INGRESS",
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
                      "prefix": "0.0.0.0/0"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-INGRESS"
                      }
                    },
                    "prefix": "0.0.0.0/0"
                  },
                  {
                    "config": {
                      "prefix": "::/0"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-INGRESS"
                      }
                    },
                    "prefix": "::/0"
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
                "config": {
                  "name": "NHG-INGRESS"
                },
                "name": "NHG-INGRESS",
                "next-hops": {
                  "next-hop": [
                    {
                      "config": {
                        "index": "NH-INGRESS"
                      },
                      "index": "NH-INGRESS"
                    }
                  ]
                }
              }
            ]
          },
          "next-hops": {
            "next-hop": [
              {
                "config": {
                  "index": "NH-INGRESS",
                  "next-network-instance": "DEFAULT"
                },
                "index": "NH-INGRESS",
                "interface-ref": {
                  "config": {
                    "interface": "Tunnel1"
                  }
                }
              }
            ]
          }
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
              "name": "CHILD-SA-POLICY-TRANSPORT",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TRANSPORT"
            },
            "name": "CHILD-SA-POLICY-TRANSPORT"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TRANSPORT",
              "name": "CRYPTO-PROFILE-TRANSPORT"
            },
            "name": "CRYPTO-PROFILE-TRANSPORT"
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
              "name": "TS-POLICY-TRANSPORT"
            },
            "name": "TS-POLICY-TRANSPORT",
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

#### DUT2

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "IPsec Tunnel 1 to DUT1",
          "enabled": true,
          "name": "Tunnel1",
          "type": "iana-if-type:tunnel"
        },
        "name": "Tunnel1",
        "openconfig-if-ipsec:ipsec": {
          "config": {
            "ipsec-profile": "CRYPTO-PROFILE-TRANSPORT"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:1:1:1::1",
            "src": "2001:2:2:2::2",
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
                      "prefix": "2001:3::10/128"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "EGRESS"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:3::10/128"
                  }
                ]
              }
            }
          ]
        }
      },
      {
        "config": {
          "name": "EGRESS",
          "type": "openconfig-network-instance-types:L3VRF"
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
        "name": "EGRESS"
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
              "name": "CHILD-SA-POLICY-TRANSPORT",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TRANSPORT"
            },
            "name": "CHILD-SA-POLICY-TRANSPORT"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TRANSPORT",
              "name": "CRYPTO-PROFILE-TRANSPORT"
            },
            "name": "CRYPTO-PROFILE-TRANSPORT"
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
              "name": "TS-POLICY-TRANSPORT"
            },
            "name": "TS-POLICY-TRANSPORT",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": "ANY",
                    "local-prefix": "2001:2:2:2::/64",
                    "remote-port": "ANY",
                    "remote-prefix": "2001:1:1:1::/64"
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

### Canonical OC — IPSEC-3.3.1 and IPSEC-3.3.2 Merged (Topology 2)

#### DUT1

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
            "ipsec-profile": "CRYPTO-PROFILE-TRANSPORT"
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
        "mpls": {
          "lsps": {
            "static-lsps": {
              "static-lsp": [
                {
                  "config": {
                    "name": "LSP-INGRESS"
                  },
                  "egress": {
                    "config": {
                      "incoming-label": 10000
                    },
                    "lsp-next-hops": {
                      "lsp-next-hop": [
                        {
                          "config": {
                            "index": 0,
                            "next-network-instance": "INGRESS"
                          },
                          "index": 0
                        }
                      ]
                    }
                  },
                  "name": "LSP-INGRESS"
                }
              ]
            }
          }
        },
        "name": "DEFAULT"
      },
      {
        "config": {
          "name": "INGRESS",
          "type": "openconfig-network-instance-types:L3VRF"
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
        "name": "INGRESS",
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
                      "prefix": "0.0.0.0/0"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-INGRESS"
                      }
                    },
                    "prefix": "0.0.0.0/0"
                  },
                  {
                    "config": {
                      "prefix": "::/0"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-INGRESS"
                      }
                    },
                    "prefix": "::/0"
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
                "config": {
                  "name": "NHG-INGRESS"
                },
                "name": "NHG-INGRESS",
                "next-hops": {
                  "next-hop": [
                    {
                      "config": {
                        "index": "NH-INGRESS"
                      },
                      "index": "NH-INGRESS"
                    }
                  ]
                }
              }
            ]
          },
          "next-hops": {
            "next-hop": [
              {
                "config": {
                  "index": "NH-INGRESS",
                  "next-network-instance": "DEFAULT"
                },
                "encap-headers": {
                  "encap-header": [
                    {
                      "config": {
                        "index": 0,
                        "type": "openconfig-aft-types:MPLS"
                      },
                      "index": 0,
                      "mpls": {
                        "config": {
                          "label": 10000
                        }
                      }
                    }
                  ]
                },
                "index": "NH-INGRESS",
                "interface-ref": {
                  "config": {
                    "interface": "Tunnel1"
                  }
                }
              }
            ]
          }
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
              "name": "CHILD-SA-POLICY-TRANSPORT",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TRANSPORT"
            },
            "name": "CHILD-SA-POLICY-TRANSPORT"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TRANSPORT",
              "name": "CRYPTO-PROFILE-TRANSPORT"
            },
            "name": "CRYPTO-PROFILE-TRANSPORT"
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
              "name": "TS-POLICY-TRANSPORT"
            },
            "name": "TS-POLICY-TRANSPORT",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": "ANY",
                    "local-prefix": "2001:1:1:1::/64",
                    "protocol": 17,
                    "remote-port": 6080,
                    "remote-prefix": "2001:2:2:2::/64"
                  },
                  "id": 1
                },
                {
                  "config": {
                    "id": 2,
                    "local-port": 6080,
                    "local-prefix": "2001:1:1:1::/64",
                    "protocol": 17,
                    "remote-port": "ANY",
                    "remote-prefix": "2001:2:2:2::/64"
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

#### DUT2


```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "IPsec Tunnel 1 to DUT1",
          "enabled": true,
          "name": "Tunnel1",
          "type": "iana-if-type:tunnel"
        },
        "name": "Tunnel1",
        "openconfig-if-ipsec:ipsec": {
          "config": {
            "ipsec-profile": "CRYPTO-PROFILE-TRANSPORT"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:1:1:1::1",
            "src": "2001:2:2:2::2",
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
                "id": "port5.100",
                "interface": "port5",
                "subinterface": 100
              },
              "id": "port5.100"
            }
          ]
        },
        "mpls": {
          "lsps": {
            "static-lsps": {
              "static-lsp": [
                {
                  "config": {
                    "name": "LSP-EGRESS"
                  },
                  "egress": {
                    "config": {
                      "incoming-label": 10000
                    },
                    "lsp-next-hops": {
                      "lsp-next-hop": [
                        {
                          "config": {
                            "index": 0,
                            "next-hop-group": "NHG-EGRESS"
                          },
                          "index": 0
                        }
                      ]
                    }
                  },
                  "name": "LSP-EGRESS"
                },
                {
                  "config": {
                    "name": "LSP-RETURN"
                  },
                  "egress": {
                    "config": {
                      "incoming-label": 20000
                    },
                    "lsp-next-hops": {
                      "lsp-next-hop": [
                        {
                          "config": {
                            "index": 0,
                            "interface": "Tunnel1",
                            "push-label": 10000
                          },
                          "index": 0
                        }
                      ]
                    }
                  },
                  "name": "LSP-RETURN"
                }
              ]
            }
          }
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "config": {
            "global-decap-policy": "DECAP-EGRESS"
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "DECAP-EGRESS"
                },
                "policy-id": "DECAP-EGRESS",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "decapsulate-mpls-in-udp": true
                        }
                      },
                      "config": {
                        "sequence-id": 1
                      },
                      "ipv6": {
                        "config": {
                          "destination-address": "2001:2:2:2::200/128",
                          "protocol": 17
                        }
                      },
                      "sequence-id": 1,
                      "transport": {
                        "config": {
                          "destination-port": 6080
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
                      "prefix": "2001:3::100/128"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "2001:3::10"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:3::100/128"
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
                "config": {
                  "name": "NHG-EGRESS"
                },
                "name": "NHG-EGRESS",
                "next-hops": {
                  "next-hop": [
                    {
                      "config": {
                        "index": "NH-EGRESS"
                      },
                      "index": "NH-EGRESS"
                    }
                  ]
                }
              }
            ]
          },
          "next-hops": {
            "next-hop": [
              {
                "config": {
                  "index": "NH-EGRESS",
                  "next-hop": "2001:3::100",
                  "recurse": true
                },
                "encap-headers": {
                  "encap-header": [
                    {
                      "config": {
                        "index": 0,
                        "type": "openconfig-aft-types:MPLS"
                      },
                      "index": 0,
                      "mpls": {
                        "config": {
                          "label": 20000
                        }
                      }
                    },
                    {
                      "config": {
                        "index": 1,
                        "type": "openconfig-aft-types:UDPV6"
                      },
                      "index": 1,
                      "udp-v6": {
                        "config": {
                          "dst-ip": "2001:3::100",
                          "dst-udp-port": 6080,
                          "ip-ttl": 64,
                          "src-ip": "2001:2:2:2::2"
                        }
                      }
                    }
                  ]
                },
                "index": "NH-EGRESS"
              }
            ]
          }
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
              "name": "CHILD-SA-POLICY-TRANSPORT",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TRANSPORT"
            },
            "name": "CHILD-SA-POLICY-TRANSPORT"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TRANSPORT",
              "name": "CRYPTO-PROFILE-TRANSPORT"
            },
            "name": "CRYPTO-PROFILE-TRANSPORT"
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
              "name": "TS-POLICY-TRANSPORT"
            },
            "name": "TS-POLICY-TRANSPORT",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": 6080,
                    "local-prefix": "2001:2:2:2::/64",
                    "protocol": 17,
                    "remote-port": "ANY",
                    "remote-prefix": "2001:1:1:1::/64"
                  },
                  "id": 1
                },
                {
                  "config": {
                    "id": 2,
                    "local-port": "ANY",
                    "local-prefix": "2001:2:2:2::/64",
                    "protocol": 17,
                    "remote-port": 6080,
                    "remote-prefix": "2001:1:1:1::/64"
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

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # Staging paths are covered by IPSEC-1.1 (feature/ipsec/staging/README.md).
  # Keychain, IKEv2, and IPsec artifact paths are covered by IPSEC-1.2 (feature/ipsec/config/README.md).
  # IPsec Transport Mode Tunnel1 paths are covered by IPSEC-2.0.2 (feature/ipsec/base/README.md).
  /interfaces/interface/ipsec/config/ipsec-profile:
  /interfaces/interface/ipsec/state/ipsec-profile:
  /interfaces/interface/tunnel/config/dst:
  /interfaces/interface/tunnel/config/src:
  /interfaces/interface/tunnel/config/tunnel-intf-dst-port:
  /interfaces/interface/tunnel/config/tunnel-intf-mode:
  /interfaces/interface/tunnel/ipv6/config/enabled:
  /interfaces/interface/tunnel/state/dst:
  /interfaces/interface/tunnel/state/src:
  /interfaces/interface/tunnel/state/tunnel-intf-dst-port:
  /interfaces/interface/tunnel/state/tunnel-intf-mode:
  /interfaces/interface/tunnel/ipv6/state/enabled:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/config/name:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/config/incoming-label:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/index:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/interface:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/next-hop-group:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/next-network-instance:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/push-label:
  /network-instances/network-instance/policy-forwarding/config/global-decap-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decapsulate-mpls-in-udp:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/destination-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/transport/config/destination-port:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hop-group/config/name:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-network-instance:
  /network-instances/network-instance/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/static/next-hops/next-hop/config/next-network-instance:
  /network-instances/network-instance/static/next-hops/next-hop/config/recurse:
  /network-instances/network-instance/static/next-hops/next-hop/interface-ref/config/interface:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/config/index:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/config/type:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/mpls/config/label:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/udp-v6/config/src-ip:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/udp-v6/config/dst-ip:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/udp-v6/config/dst-udp-port:
  /network-instances/network-instance/static/next-hops/next-hop/encap-headers/encap-header/udp-v6/config/ip-ttl:
  /network-instances/network-instance/static/next-hop-groups/next-hop-group/config/name:
  /network-instances/network-instance/static/next-hop-groups/next-hop-group/next-hops/next-hop/config/index:
  /security/ipsec/ipsec-policies/ipsec-policy/state/mode:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/config/name:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/id:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/local-port:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/local-prefix:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/protocol:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/remote-port:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/remote-prefix:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```

## Cleanup

All configurations and state changes introduced during this test (including the
tenant L3VRFs, logical tunnel interfaces, static routes, next-hop groups,
policy-forwarding decap policies, static LSPs, and cryptographic
profiles/policies) must be completely reverted, restoring the DUTs to their
baseline operational state.

## Required Minimum DUT platform

*   FFF - fixed form factor
*   MFF - modular form factor
