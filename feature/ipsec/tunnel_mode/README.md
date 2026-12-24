# IPSEC-2.1: IPsec Tunnel Mode — Multi-Tenant VRF Separation and LSP Stitching

## Summary

This test profile validates **IPsec Tunnel Mode** with multi-tenant support for
IP and validates seamless steering between an IPsec-protected tunnel and a
label switched path (MPLSoUDP).

The test profile builds on top of:

*   **[IPSEC-1.1](../staging/README.md)**:

    *   **Tenant VRFs**: Ingress and egress tenant L3VRF instances.

    *   **Provider Underlay**: DEFAULT instance with loopback and eBGPv6.

*   **[IPSEC-1.2](../config/README.md)**:

    *   **Cryptographic Artifacts**: Provisions the full IPsec cryptographic
        artifact.

*   **[IPSEC-2.0.1](../base/README.md)**:

    *   **Base Tunnel Mode Setup**: Reuses the base IPsec Tunnel Mode
        configuration and test setup (native route-based IPsec VTI carrying
        plain IPv6 inside ESP Tunnel Mode).

It validates three forwarding scenarios, with an intermediate edge-interface
reconfiguration (IPSEC-2.2.1) before the LSP tests:

1.  **IPSEC-2.1.1** — Tenant VRF Separation (IPv6 over IPsec Tunnel Mode)

    *   **Ingress Traffic**: ATE port1 sends plain IPv6 traffic.

    *   **DUT1 Encryption**: DUT1 encrypts the inner IPv6 packet directly with
        ESP Tunnel Mode.

    *   **DUT2 Decryption and Forwarding**: DUT2 decrypts ESP, performs a VRF
        lookup in VRF EGRESS, and forwards plain IPv6 out VRF EGRESS.

    *   **Egress Verification**: ATE port2 receives plain IPv6 traffic.

    *   **Cleanup**: Clean up IPSEC-2.1.1 routes before transitioning to the
        LSP tests.

2.  **IPSEC-2.2.1** — Reconfigure DUT2 Edge Interface from VRF EGRESS to DEFAULT

    *   **LSP Interface Requirement**: LSPs are utilized to transport packets
        in a shared tenant network. When stitching between the IPsec tunnel and
        the LSP to steer traffic between the two paths, the interface where
        packets enter or exit the LSP path must run in DEFAULT VRF so traffic
        is forwarded via an LSP path instead of tenant VRF IP routing.

    *   **Interface Rebinding**: After IPSEC-2.1.1 cleanup, DUT2 moves its edge
        interface (port5.100) from VRF EGRESS to DEFAULT VRF and reprovisions
        routing on DEFAULT so MPLSoUDP packets can be forwarded between DUT2
        and ATE for IPSEC-2.3.1 and IPSEC-2.3.2.

3.  **IPSEC-2.3.1** — Secure Path to LSP Path Steering (IPsec Tunnel Mode to MPLSoUDP)

    *   **LSP Forwarding Context**: LSP paths are utilized (with DUT2 edge
        interface in DEFAULT VRF per IPSEC-2.2.1).

    *   **Ingress Traffic**: ATE port1 sends plain IPv6 traffic.

    *   **DUT1 Encryption**: DUT1 encrypts the inner IPv6 packet directly with
        ESP Tunnel Mode.

    *   **DUT2 Decryption and MPLSoUDP Encapsulation**: DUT2 decrypts ESP in
        DEFAULT and imposes MPLS service label 10000 + outer UDPv6
        encapsulation (MPLSoUDP) toward ATE.

    *   **Egress Verification**: ATE port2 receives label traffic (MPLSoUDP
        with MPLS label 10000).

4.  **IPSEC-2.3.2** — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Tunnel Mode)

    *   **Ingress Label Traffic**: ATE port2 sends label traffic (MPLSoUDP with
        MPLS label 20000) destined to DUT2.

    *   **DUT2 Global Decapsulation**: DUT2 strips outer IPv6 + UDP via a
        DEFAULT-level global decapsulation policy.

    *   **DUT2 LSP Pop and Tunnel Encryption**: DUT2 matches incoming MPLS
        label 20000 in DEFAULT, pops the label into DEFAULT, and routes the
        inner IPv6 packet into the IPsec Tunnel Mode interface toward DUT1.

    *   **DUT1 Decryption and VRF Lookup**: DUT1 decrypts ESP in DEFAULT,
        performs a VRF lookup in VRF INGRESS, and forwards plain IPv6 out VRF
        INGRESS.

    *   **Egress Verification**: ATE port1 receives plain IPv6 traffic.

## Network Requirements

To support private-network separation for IP and non-IP flows using IPsec
Tunnel Mode as a secure transport, each IPsec gateway (DUT) MUST satisfy the
following conceptual network requirements:

### 1. Provider Underlay, Tenant VRF Separation, and LSP Interface Placement

*   **Underlay Isolation**: Each gateway MUST maintain the underlay transport
    and loopback endpoints in DEFAULT.

*   **Tenant VRF Separation**: For tenant IP forwarding (IPSEC-2.1.1), each
    gateway MUST isolate tenant edge attachments into dedicated L3VRF network
    instances so multiple private tenant networks can share the same underlay
    network without leaking tenant routes into DEFAULT.

*   **LSP Edge Interface Placement**: For IPsec-to-LSP stitching (IPSEC-2.2.1,
    IPSEC-2.3.1, and IPSEC-2.3.2), the gateway MUST support rebinding the
    LSP-facing edge interface (DUT2 port5.100) from tenant VRF EGRESS into
    DEFAULT and reprovisioning DEFAULT routing so MPLSoUDP traffic is
    switched/forwarded on the LSP path in DEFAULT.

### 2. IPsec Tunnel Mode Profile Attachment

*   **Native VTI Profile Attachment**: Each gateway MUST attach the Tunnel Mode
    IPsec profile to a native route-based logical tunnel interface (VTI) with
    no additional outer tunnel encapsulation mode configured.

*   **Direct ESP Tunnel Protection**: Across all scenarios, the inter-gateway
    tunnel MUST carry plain inner IPv6 packets directly protected by ESP Tunnel
    Mode (inner IPv6 encrypted inside ESP, with a new outer IPv6 header between
    the tunnel source and destination loopbacks).

### 3. Multi-Tenant IPsec Tunnel Mode for IP Traffic Forwarding

*   **Ingress Cross-VRF Steering**: On ingress, a gateway MUST support
    cross-VRF static routing from a tenant L3VRF directly into the IPsec tunnel
    interface residing in DEFAULT using VRF recursion (without requiring an IP
    next-hop address).

*   **Egress Cross-VRF Lookup**: On egress, after ESP Tunnel Mode decryption
    exposes the inner IPv6 packet in DEFAULT, the gateway MUST support
    cross-VRF lookup into the destination tenant L3VRF (without specifying a
    static IP next-hop) to deliver plain IPv6 traffic with zero packet loss.

### 4. Multi-Tenant Egress Steering to an LSP Path — IPv6 to MPLSoUDP

*   **Egress MPLSoUDP Encapsulation**: After decrypting ESP Tunnel Mode on the
    DEFAULT tunnel interface (with the LSP-facing edge interface in DEFAULT per
    IPSEC-2.2.1), the egress gateway MUST support steering decrypted plain
    inner IPv6 traffic in DEFAULT via a static next-hop group that imposes an
    MPLS service label (10000) and an outer UDPv6 header (MPLSoUDP) resolved
    recursively in DEFAULT.

*   **Arbitrary Remote Tenant Destinations**: The inner destination address
    reached over the LSP path is not limited to directly connected edge
    interface subnets and MAY be any remote tenant prefix behind the LSP peer.
    In this profile, the remote tenant endpoint 2001:CAFE::A/128 behind ATE
    port2 (decoupled from the port2 underlay address 2001:3::10/64) illustrates
    forwarding and return traffic for arbitrary tenant routes behind the LSP
    edge.

### 5. Multi-Tenant Ingress Steering from an LSP Path — MPLSoUDP to IPv6

*   **Global MPLSoUDP Decapsulation**: On the DEFAULT LSP-facing edge
    interface, the gateway MUST support a DEFAULT-level global MPLSoUDP
    decapsulation policy matching outer IPv6 destination and UDP destination
    port to expose the incoming MPLS label (20000) without per-interface policy
    bindings.

*   **LSP Pop and Tunnel Steering**: The gateway MUST support matching the
    exposed MPLS label (20000) via a static egress LSP in DEFAULT, popping the
    label to perform an inner IPv6 lookup in DEFAULT, and routing the inner
    IPv6 packet into the IPsec Tunnel Mode interface toward the remote gateway.

*   **Remote Decryption and Tenant Delivery**: At the remote gateway, ESP
    decryption MUST expose the inner IPv6 packet in DEFAULT for a cross-VRF
    lookup into the remote tenant L3VRF (INGRESS), delivering native plain IPv6
    with zero packet loss.

## Testbed type

*   [topologies/ate_dut1_4links_dut2_ate.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/ate_dut1_4links_dut2_ate.testbed)

## Topology

This test uses two logical VRF topologies over the same physical testbed, both
built on IPSEC-1.1 underlay staging, IPSEC-1.2 cryptographic artifacts, and a
native route-based IPsec Tunnel Mode interface:

### Topology 1 — Tenant VRF Separation

Both customer edge attachments (DUT1:port5.100 and DUT2:port5.100) are isolated
in private tenant VRFs (INGRESS on DUT1, EGRESS on DUT2) for multi-tenant plain
IPv6 forwarding across Tunnel1:

```text
+---------------+      +----------------------------------------+                      +----------------------------------------+      +---------------+
| ATE (port1)   |      |                  DUT1                  |                      |                  DUT2                  |      | ATE (port2)   |
| 2001:1::10/64 |<---->| +------------------------------------+ |                      | +------------------------------------+ |<---->| 2001:3::10/64 |
|               | V100 | | VRF: INGRESS (port5.100)           | |                      | | VRF: EGRESS (port5.100)            | | V100 |               |
|  Plain IPv6   |      | | 0/0, ::/0 -> Tunnel1 (DEFAULT)     | |                      | |                                    | |      |  Plain IPv6   |
+---------------+      | +-----------------+------------------+ |                      | +-----------------^------------------+ |      +---------------+
                       |                   v                    |     IPsec Tunnel     |                   |                    |
                       | +------------------------------------+ |   Mode (ESP VTI)     | +-----------------+------------------+ |
                       | | VRF: DEFAULT                       | |                      | | VRF: DEFAULT                       | |
                       | | Tunnel1                            +=+======================+=+ Tunnel1                            | |
                       | |                                    | |                      | | 2001:3::10/128 -> VRF EGRESS       | |
                       | | lag1.0 (eBGPv6)                    +-+----------------------+-+ lag1.0 (eBGPv6)                    | |
                       | +------------------------------------+ |      STATIC LAG      | +------------------------------------+ |
                       +----------------------------------------+                      +----------------------------------------+
```

### Topology 2 — IPsec-to-LSP Stitching with DUT2 Edge in DEFAULT

*   **DUT2 Interface Rebinding**: IPSEC-2.2.1 moves DUT2:port5.100 from tenant
    VRF EGRESS to DEFAULT, so MPLSoUDP traffic on the LSP-facing interface is
    switched/forwarded via LSP paths in DEFAULT.

```text
+---------------+      +----------------------------------------+                      +------------------------------------------+      +-----------------+
| ATE (port1)   |      |                  DUT1                  |                      |                   DUT2                   |      | ATE (port2)     |
| 2001:1::10/64 |<---->| +------------------------------------+ |                      | +--------------------------------------+ |<---->| 2001:3::10/64   |
|               | V100 | | VRF: INGRESS (port5.100)           | |                      | | VRF: DEFAULT (port5.100)             | | V100 | (2001:CAFE::A)  |
|  Plain IPv6   |      | | 0/0, ::/0 -> Tunnel1 (DEFAULT)     | |                      | | 2.1.2:                               | |      |   MPLSoUDP      |
+---------------+      | +-----------------+------------------+ |     IPsec Tunnel     | |   2001:CAFE::A/128 -> MPLS 10000+UDP | |      | (2.1.2: 10k,    |
                       |                   ^                    |   Mode (ESP VTI,     | |   2001:3::100/128 -> 2001:3::10      | |      |  2.1.3: 20k)    |
                       |                   v                    |     plain IPv6)      | | 2.1.3:                               | |      +-----------------+
                       | +------------------------------------+ |                      | |   DECAP 2001:2:2:2::200:6080         | |
                       | | VRF: DEFAULT                       | |                      | |   LSP in:20000 -> DEFAULT            | |
                       | | 2.1.3: 2001:1::10/128 -> INGRESS   | |                      | |   2001:1::10/128 -> Tunnel1          | |
                       | | Tunnel1                            +=+======================+=+ Tunnel1                              | |
                       | | lag1.0 (eBGPv6)                    +-+----------------------+-+ lag1.0 (eBGPv6)                      | |
                       | +------------------------------------+ |      STATIC LAG      | +--------------------------------------+ |
                       +----------------------------------------+                      +------------------------------------------+
```

### Packet Headers per Interface

Per [RFC 4301](https://datatracker.ietf.org/doc/html/rfc4301) (Section 3.2) and
[RFC 4303](https://datatracker.ietf.org/doc/html/rfc4303) (Section 3.1.2),
IPsec **Tunnel Mode** encrypts the entire inner IPv6 packet directly inside ESP
(Next Header 41 inside the ESP trailer) and prepends a new outer IPv6 header
(Next Header 50, ESP) between the local and remote tunnel endpoints. Across all
three subtests, the inter-DUT tunnel carries plain IPv6 inside ESP Tunnel Mode
without outer UDP encapsulation:

*   **IPSEC-2.1.1 (Tenant VRF Separation)**: DUT1 steers plain IPv6 from
    VRF INGRESS cross-VRF directly into the IPsec tunnel in DEFAULT. ESP Tunnel
    Mode encrypts the inner IPv6 packet and prepends outer IPv6
    (2001:1:1:1::1 -> 2001:2:2:2::2, Next Header 50). On DUT2, the tunnel
    decrypts ESP and exposes the inner IPv6 packet in DEFAULT, where a
    cross-VRF lookup into VRF EGRESS forwards plain IPv6 out DUT2 port5.100 to
    ATE port2.

*   **IPSEC-2.3.1 (Secure Path to LSP Path Steering)**: After IPSEC-2.2.1 moves DUT2
    port5.100 to DEFAULT, DUT1 encrypts plain IPv6 across the IPsec Tunnel Mode
    interface. On DUT2, after ESP decryption exposes the inner IPv6 packet in
    DEFAULT, the static route for 2001:CAFE::A/128 points to an encapsulating
    next-hop group in DEFAULT that imposes MPLS service label 10000 and outer
    UDPv6 (2001:2:2:2::2 -> 2001:3::100, destination port 6080), resolving
    recursively via 2001:3::100/128 -> 2001:3::10 out DUT2 port5.100 (DEFAULT)
    to ATE port2.

*   **IPSEC-2.3.2 (LSP Path to Secure Path Steering)**: With DUT2 port5.100 in DEFAULT per
    IPSEC-2.2.1, DUT2 strips the outer IPv6 + UDP headers of the incoming
    ATE-side MPLSoUDP packet (MPLS label 20000) via its DEFAULT-level global
    decapsulation policy, matches a static egress LSP in DEFAULT to pop MPLS
    label 20000 into DEFAULT, and routes the exposed inner IPv6 packet
    (2001:1::10/128) directly into the IPsec Tunnel Mode interface toward DUT1.
    On DUT1, ESP decryption exposes the inner IPv6 packet in DEFAULT, where a
    cross-VRF lookup into VRF INGRESS delivers plain IPv6 out DUT1 port5.100 to
    ATE port1.

#### IPSEC-2.1.1 — Tenant VRF Separation (IPv6 over IPsec Tunnel Mode)

```text
1. ATE:port1 (Tx) ---> DUT1:port5.100 (Rx, VRF: INGRESS) — Plain IPv6
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
        |
        |  DUT1 VRF INGRESS: default static route forwards cross-VRF into Tunnel1 in DEFAULT
        |  DUT1 Tunnel1 (IPsec ESP Tunnel Mode):
        |    encrypts inner IPv6 and prepends Outer IPv6 (2001:1:1:1::1 -> 2001:2:2:2::2, NH=50)
        v
2. DUT1:lag1.0 (Tx) ---> DUT2:lag1.0 (Rx, VRF: DEFAULT) — IPsec Tunnel Mode (ESP)
   +-----+----------------------------------+----------+=============================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: Inner IPv6 (2001:1::10 ->        | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2   | SPI, Seq | 2001:3::10) | Payload  [Next Hdr = 41 IPv6] | + ICV    |
   +-----+----------------------------------+----------+=============================================+----------+
        |
        |  DUT2 Tunnel1: decrypts ESP and strips Outer IPv6 + ESP -> exposes plain Inner IPv6 in DEFAULT
        |  DUT2 DEFAULT: 2001:3::10/128 -> VRF lookup in VRF EGRESS -> connected 2001:3::/64
        v
3. DUT2:port5.100 (Tx, VRF: EGRESS) ---> ATE:port2 (Rx, 1000/1000 plain IPv6, 0% loss)
   +-------------------+----------+--------------------------+---------+
   | Eth               | 802.1Q   | IPv6                     | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:1::10 -> 2001:3::10 |         |
   +-------------------+----------+--------------------------+---------+
```

#### IPSEC-2.3.1 — Secure Path to LSP Path Steering (IPsec Tunnel Mode to MPLSoUDP)

Unidirectional path (after IPSEC-2.2.1 moves DUT2 port5.100 to DEFAULT): ATE
port1 sends plain IPv6 into DUT1 VRF INGRESS, DUT1 encrypts plain IPv6 across
the IPsec Tunnel Mode interface, and DUT2 decrypts ESP in DEFAULT, imposes MPLS
label 10000 with outer UDPv6 in DEFAULT, and forwards out DUT2 port5.100 to ATE
port2.

```text
1. ATE:port1 (Tx) ---> DUT1:port5.100 (Rx, VRF: INGRESS)
   +-------------------+----------+----------------------------+---------+
   | Eth               | 802.1Q   | IPv6                       | Payload |
   | ATE:p1 -> DUT1:p5 | VLAN 100 | 2001:1::10 -> 2001:CAFE::A |         |
   +-------------------+----------+----------------------------+---------+
        |
        |  DUT1 VRF INGRESS: default static route forwards cross-VRF into Tunnel1 in DEFAULT
        |  DUT1 Tunnel1 (IPsec ESP Tunnel Mode):
        |    encrypts inner IPv6 and prepends Outer IPv6 (2001:1:1:1::1 -> 2001:2:2:2::2, NH=50)
        v
2. DUT1:lag1.0 (Tx) ---> DUT2:lag1.0 (Rx, VRF: DEFAULT) — IPsec Tunnel Mode (ESP)
   +-----+----------------------------------+----------+===============================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: Inner IPv6 (2001:1::10 ->          | ESP Trlr |
   |     | 2001:1:1:1::1 -> 2001:2:2:2::2   | SPI, Seq | 2001:CAFE::A) | Payload  [Next Hdr = 41 IPv6] | + ICV    |
   +-----+----------------------------------+----------+===============================================+----------+
        |
        |  DUT2 Tunnel1: decrypts ESP and strips Outer IPv6 + ESP -> exposes plain Inner IPv6 in DEFAULT
        |  DUT2 DEFAULT: 2001:CAFE::A/128 pushes MPLS(10000, BoS=1) + UDP(dport=6080) + Outer IPv6
        |    toward 2001:3::100/128 -> routed to 2001:3::10 out DUT2:port5.100
        v
3. DUT2:port5.100 (Tx, VRF: DEFAULT) ---> ATE:port2 (Rx, PCAP verified)
   +-------------------+----------+----------------------------------+----------+--------------+----------------------------+---------+
   | Eth               | 802.1Q   | Outer IPv6                       | UDP      | MPLS         | Inner IPv6                 | Payload |
   | DUT2:p5 -> ATE:p2 | VLAN 100 | 2001:2:2:2::2 -> 2001:3::100     | dst=6080 | 10000, BoS=1 | 2001:1::10 -> 2001:CAFE::A |         |
   +-------------------+----------+----------------------------------+----------+--------------+----------------------------+---------+
```

#### IPSEC-2.3.2 — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Tunnel Mode)

Unidirectional return path (with DUT2 port5.100 in DEFAULT per IPSEC-2.2.1):
ATE port2 sends pre-encapsulated MPLSoUDP (label 20000) into DUT2 DEFAULT, DUT2
decapsulates the outer IPv6 + UDP headers, pops MPLS label 20000 in DEFAULT,
and encrypts the inner IPv6 packet across the IPsec Tunnel Mode interface to
DUT1, where DUT1 decrypts ESP and performs a cross-VRF lookup into VRF INGRESS
to deliver plain IPv6 to ATE port1.

```text
1. ATE:port2 (Tx) ---> DUT2:port5.100 (Rx, VRF: DEFAULT) — Pre-Encapsulated IPv6oMPLSoUDP (destined to DUT2)
   +-------------------+----------+-----------------------------------+----------+--------------+----------------------------+---------+
   | Eth               | 802.1Q   | Outer IPv6 (NH=17, UDP)           | UDP      | MPLS         | Inner IPv6                 | Payload |
   | ATE:p2 -> DUT2:p5 | VLAN 100 | 2001:FFFF::200 -> 2001:2:2:2::200 | dst=6080 | 20000, BoS=1 | 2001:CAFE::A -> 2001:1::10 |         |
   +-------------------+----------+-----------------------------------+----------+--------------+----------------------------+---------+
        |
        |  DUT2 DEFAULT global decap policy (2001:2:2:2::200:6080): strips Outer IPv6 + UDP -> exposes MPLS(20000, BoS=1)
        |  DUT2 DEFAULT static egress LSP: matches incoming label 20000 and pops MPLS label in DEFAULT
        |  DUT2 DEFAULT: 2001:1::10/128 -> Tunnel1 (IPsec ESP Tunnel Mode)
        v
2. DUT2:lag1.0 (Tx) ---> DUT1:lag1.0 (Rx, VRF: DEFAULT) — IPsec Tunnel Mode (ESP)
   +-----+----------------------------------+----------+=============================================+----------+
   | Eth | Outer IPv6 (NH=50, ESP)          | ESP Hdr  | Encrypted: Inner IPv6 (2001:CAFE::A ->      | ESP Trlr |
   |     | 2001:2:2:2::2 -> 2001:1:1:1::1   | SPI, Seq | 2001:1::10) | Payload  [Next Hdr = 41 IPv6] | + ICV    |
   +-----+----------------------------------+----------+=============================================+----------+
        |
        |  DUT1 Tunnel1: decrypts ESP and strips Outer IPv6 + ESP -> exposes plain Inner IPv6 in DEFAULT
        |  DUT1 DEFAULT: 2001:1::10/128 -> VRF lookup in VRF INGRESS -> connected 2001:1::/64
        v
3. DUT1:port5.100 (Tx, VRF: INGRESS) ---> ATE:port1 (Rx, 1000/1000 plain IPv6 + PCAP verified)
   +-------------------+----------+----------------------------+---------+
   | Eth               | 802.1Q   | Inner IPv6                 | Payload |
   | DUT1:p5 -> ATE:p1 | VLAN 100 | 2001:CAFE::A -> 2001:1::10 |         |
   +-------------------+----------+----------------------------+---------+
```

## Procedure

### Test Flow (IPSEC-2.1.1, IPSEC-2.2.1, IPSEC-2.3.1, and IPSEC-2.3.2)

*   **Baseline Setup (IPSEC-1.1 + Tenant VRFs + IPSEC-1.2 + IPSEC-2.0.1)**:

    *   **Underlay and Tenant VRFs**: Apply [IPSEC-1.1](../staging/README.md)
        underlay staging in DEFAULT on DUT1 and DUT2, placing customer edge
        interfaces (port5.100) into private tenant VRFs (INGRESS on DUT1,
        EGRESS on DUT2).

    *   **Crypto Artifacts and Tunnel Setup**: Provision
        [IPSEC-1.2](../config/README.md) cryptographic artifacts and configure
        the native route-based IPsec tunnel interface in DEFAULT (with no
        additional outer encapsulation mode) with the Tunnel Mode IPsec profile
        attached on both DUTs.

    *   **Control-Plane and Tunnel Verification**: Verify inter-DUT eBGPv6
        reaches ESTABLISHED and the tunnel interface is operationally UP using
        IPsec Tunnel Mode on both DUTs.

*   **IPSEC-2.1.1 — Tenant VRF Separation (IPv6 over IPsec Tunnel Mode)**:

    > [!IMPORTANT]
    > **Goal**: Isolate tenant edge traffic (`INGRESS`/`EGRESS`) from provider
    > underlay routing (`DEFAULT`) while validating IPsec Tunnel Mode
    > establishment and cross-VRF lookup. Because the tunnel interface terminates
    > in `DEFAULT`, tenant prefixes are shared in `DEFAULT` and overlapping
    > tenant IP address space is not supported here; overlapping IP space using
    > MPLS labels is covered separately in
    > [IPSEC-3.3.1 / IPSEC-3.3.2](../transport_mode/README.md).

    > [!TIP]
    > Overlapping tenant IP space can also be supported in Tunnel Mode without
    > MPLS labels by placing the logical tunnel interface directly inside a
    > dedicated tenant `network-instance` and resolving its outer tunnel
    > endpoints in the provider underlay via
    > `/interfaces/interface/tunnel/config/underlay-network-instance`.

    *   **DUT1 Ingress Steering**: On DUT1 in VRF INGRESS, configure default
        static routes (0.0.0.0/0 and ::/0) pointing cross-VRF directly into the
        IPsec tunnel in DEFAULT via VRF recursion.

    *   **DUT2 Egress VRF Lookup**: On DUT2 in DEFAULT, install a cross-VRF
        lookup static route for 2001:3::10/128 into VRF EGRESS.

    *   **Traffic Verification**: Transmit 1000 plain IPv6 packets from ATE
        port1 to ATE port2 across the tunnel and verify 0% packet loss.

    *   **Route Cleanup**: Clean up the IPSEC-2.1.1 static routes before
        transitioning to the LSP tests.

*   **IPSEC-2.2.1 — Reconfigure DUT2 Edge Interface from VRF EGRESS to DEFAULT**:

    *   **Interface Move and Routing Reprovisioning**: Remove DUT2 port5.100
        from tenant VRF EGRESS, rebind port5.100 (2001:3::2/64) to DEFAULT, and
        reprovision routing on DEFAULT so LSP and MPLSoUDP forwarding for
        IPSEC-2.3.1 and IPSEC-2.3.2 operates in DEFAULT.

*   **IPSEC-2.3.1 — Secure Path to LSP Path Steering (IPsec Tunnel Mode to MPLSoUDP)**:

    *   **DUT2 MPLSoUDP Encapsulation**: Retaining DUT1's VRF INGRESS cross-VRF
        default routes into the IPsec tunnel in DEFAULT, install on DUT2 in
        DEFAULT static route 2001:3::100/128 -> 2001:3::10 and route
        2001:CAFE::A/128 to an encapsulating next-hop group imposing MPLS label
        10000 and outer UDPv6 (2001:2:2:2::2 -> 2001:3::100, destination port
        6080).

    *   **Traffic and Header Verification**: Transmit 1000 plain IPv6 packets
        destined to 2001:CAFE::A from ATE port1, capture on ATE port2, and
        verify 0% loss with headers:

        *   **Outer Transport**: Outer IPv6 (2001:2:2:2::2 -> 2001:3::100), UDP
            (destination port 6080).

        *   **MPLS Header**: MPLS (label 10000, BoS=1).

        *   **Inner Payload**: Inner IPv6 (2001:1::10 -> 2001:CAFE::A).

*   **IPSEC-2.3.2 — LSP Path to Secure Path Steering (MPLSoUDP to IPsec Tunnel Mode)**:

    *   **DUT2 Decap, LSP Pop, and Tunnel Routing**: Retaining DUT2 port5.100
        in DEFAULT, configure on DUT2 a DEFAULT-level global MPLSoUDP
        decapsulation policy matching 2001:2:2:2::200/128 on UDP port 6080, a
        DEFAULT static egress LSP matching incoming label 20000 to pop into
        DEFAULT, and a DEFAULT static route for 2001:1::10/128 pointing to the
        IPsec tunnel interface.

    *   **DUT1 Egress VRF Lookup**: On DUT1 in DEFAULT, install a cross-VRF
        lookup static route for 2001:1::10/128 into VRF INGRESS.

    *   **Traffic and Decapsulation Verification**: Transmit 1000
        pre-encapsulated IPv6oMPLSoUDP packets destined to DUT2
        (2001:2:2:2::200, UDP port 6080, MPLS label 20000) from ATE port2,
        capture on ATE port1, and verify 0% loss (1000/1000) with plain inner
        IPv6 (2001:CAFE::A -> 2001:1::10) frames and zero packets retaining
        outer UDP or MPLS headers.

### Canonical OC — IPSEC-2.1.1 (Topology 1)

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
            "ipsec-profile": "CRYPTO-PROFILE-TUNNEL"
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
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "DEFAULT"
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
                    "prefix": "0.0.0.0/0"
                  },
                  {
                    "config": {
                      "prefix": "::/0"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "DEFAULT"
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
                    "prefix": "::/0"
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
              "name": "CHILD-SA-POLICY-TUNNEL",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TUNNEL"
            },
            "name": "CHILD-SA-POLICY-TUNNEL"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TUNNEL",
              "name": "CRYPTO-PROFILE-TUNNEL"
            },
            "name": "CRYPTO-PROFILE-TUNNEL"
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
              "name": "TS-POLICY-TUNNEL"
            },
            "name": "TS-POLICY-TUNNEL",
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
            "ipsec-profile": "CRYPTO-PROFILE-TUNNEL"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:1:1:1::1",
            "src": "2001:2:2:2::2"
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
              "mode": "openconfig-security-types:TUNNEL",
              "name": "CHILD-SA-POLICY-TUNNEL",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TUNNEL"
            },
            "name": "CHILD-SA-POLICY-TUNNEL"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TUNNEL",
              "name": "CRYPTO-PROFILE-TUNNEL"
            },
            "name": "CRYPTO-PROFILE-TUNNEL"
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
              "name": "TS-POLICY-TUNNEL"
            },
            "name": "TS-POLICY-TUNNEL",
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

### Canonical OC — IPSEC-2.3.1 and IPSEC-2.3.2 Merged (Topology 2)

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
            "ipsec-profile": "CRYPTO-PROFILE-TUNNEL"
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
                      "prefix": "2001:1::10/128"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "INGRESS"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:1::10/128"
                  }
                ]
              }
            }
          ]
        }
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
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "DEFAULT"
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
                    "prefix": "0.0.0.0/0"
                  },
                  {
                    "config": {
                      "prefix": "::/0"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "openconfig-local-routing-network-instance:next-network-instance": "DEFAULT"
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
                    "prefix": "::/0"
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
              "name": "CHILD-SA-POLICY-TUNNEL",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TUNNEL"
            },
            "name": "CHILD-SA-POLICY-TUNNEL"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TUNNEL",
              "name": "CRYPTO-PROFILE-TUNNEL"
            },
            "name": "CRYPTO-PROFILE-TUNNEL"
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
              "name": "TS-POLICY-TUNNEL"
            },
            "name": "TS-POLICY-TUNNEL",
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
            "ipsec-profile": "CRYPTO-PROFILE-TUNNEL"
          }
        },
        "openconfig-if-tunnel:tunnel": {
          "config": {
            "dst": "2001:1:1:1::1",
            "src": "2001:2:2:2::2"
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
                      "incoming-label": 20000
                    },
                    "lsp-next-hops": {
                      "lsp-next-hop": [
                        {
                          "config": {
                            "index": 0,
                            "next-network-instance": "DEFAULT"
                          },
                          "index": 0
                        }
                      ]
                    }
                  },
                  "name": "LSP-EGRESS"
                }
              ]
            }
          }
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "config": {
            "global-decap-policy": "DECAP-MPLSOUDP"
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "DECAP-MPLSOUDP"
                },
                "policy-id": "DECAP-MPLSOUDP",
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
                      "prefix": "2001:CAFE::A/128"
                    },
                    "next-hop-group": {
                      "config": {
                        "name": "NHG-MPLSOUDP-EGRESS"
                      }
                    },
                    "prefix": "2001:CAFE::A/128"
                  },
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
                  },
                  {
                    "config": {
                      "prefix": "2001:1::10/128"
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
                    "prefix": "2001:1::10/128"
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
                  "name": "NHG-MPLSOUDP-EGRESS"
                },
                "name": "NHG-MPLSOUDP-EGRESS",
                "next-hops": {
                  "next-hop": [
                    {
                      "config": {
                        "index": "NH-MPLSOUDP-EGRESS"
                      },
                      "index": "NH-MPLSOUDP-EGRESS"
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
                  "index": "NH-MPLSOUDP-EGRESS",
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
                          "label": 10000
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
                "index": "NH-MPLSOUDP-EGRESS"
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
              "mode": "openconfig-security-types:TUNNEL",
              "name": "CHILD-SA-POLICY-TUNNEL",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TUNNEL"
            },
            "name": "CHILD-SA-POLICY-TUNNEL"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TUNNEL",
              "name": "CRYPTO-PROFILE-TUNNEL"
            },
            "name": "CRYPTO-PROFILE-TUNNEL"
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
              "name": "TS-POLICY-TUNNEL"
            },
            "name": "TS-POLICY-TUNNEL",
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

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # Staging paths are covered by IPSEC-1.1 (feature/ipsec/staging/README.md).
  # Keychain, IKEv2, and IPsec artifact paths are covered by IPSEC-1.2 (feature/ipsec/config/README.md).
  # IPsec Tunnel Mode Tunnel1 paths are covered by IPSEC-2.0.1 (feature/ipsec/base/README.md).
  /interfaces/interface/ipsec/config/ipsec-profile:
  /interfaces/interface/ipsec/state/ipsec-profile:
  /interfaces/interface/tunnel/config/dst:
  /interfaces/interface/tunnel/config/src:
  /interfaces/interface/tunnel/ipv6/config/enabled:
  /interfaces/interface/tunnel/state/dst:
  /interfaces/interface/tunnel/state/src:
  /interfaces/interface/tunnel/ipv6/state/enabled:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/config/name:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/config/incoming-label:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/index:
  /network-instances/network-instance/mpls/lsps/static-lsps/static-lsp/egress/lsp-next-hops/lsp-next-hop/config/next-network-instance:
  /network-instances/network-instance/policy-forwarding/config/global-decap-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decapsulate-mpls-in-udp:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/destination-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/transport/config/destination-port:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hop-group/config/name:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-network-instance:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-network-instance:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/interface-ref/config/interface:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/static/next-hops/next-hop/config/recurse:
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
*   vRX - virtual router device
