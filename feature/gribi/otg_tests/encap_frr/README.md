# TE-16.2: encapsulation FRR scenarios

## Summary

Validate Fast Reroute (FRR) behavior for IP-in-IP encapsulated traffic
programmed via gRIBI with policy-forwarding VRF selection. Coverage includes
primary tunnel failover to a backup re-encapsulation tunnel, fallback
decapsulation to `DEFAULT` VRF BGP/IS-IS routing (via both double failure and
direct backup-to-routing), and unmatched encapsulation-VRF lookup fallback. The
test also verifies uniform-mode IPv4 Time-To-Live (TTL) and IPv6 Hop Limit
propagation (`T - 1`, single logical hop) across both `< 128` and `>= 128`
values during FRR re-encapsulation, FRR decapsulation fallback, and transit
pre-encapsulated FRR.

## Testbed type

*   [`TESTBED_DUT_ATE_8LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_8.testbed)

An 8-link single-DUT topology is required so every forwarding role can be
isolated simultaneously (logical Ondatra port IDs `port1`–`port8`, referred to
below as `port-1`–`port-8`; out-of-band management is separate). Standard L3 MTU
(`>= 1500` bytes) is sufficient because `256`- to `512`-byte test frames remain
well below MTU after adding a `20`-byte outer IPv4 header. Representative DUT
interface names `Ethernet1` and `Ethernet8` appear in `## Canonical OC` (and
`Loopback0` is configured in `Setup 3` and referenced by IP in
`## Canonical OC`); actual names vary by platform (for example, `lo0`).

## Procedure

### Test environment setup

#### Setup 1 — Physical Wiring (DUT to ATE)

Connect 8 point-to-point links between the DUT and ATE. Each link has a single
role (see `Setup 2` for failover behavior and `Setup 9` for exact WCMP weights):

1.  **Link 1 — Ingress (`DUT port-1` ↔ `ATE port-1`):** Carries all incoming
    test traffic from the ATE into the DUT. Hosts `vrf_selection_policy_c`.
2.  **Link 2 — Tunnel 1 primary (`DUT port-2` ↔ `ATE port-2`):** First egress
    link for primary Tunnel 1 (`NH#11`).
3.  **Link 3 — Tunnel 1 primary (`DUT port-3` ↔ `ATE port-3`):** Second egress
    link for primary Tunnel 1 (`NH#12`).
4.  **Link 4 — Tunnel 1 primary (`DUT port-4` ↔ `ATE port-4`):** Third egress
    link for primary Tunnel 1 (`NH#13`).
5.  **Link 5 — Tunnel 1 backup (`DUT port-5` ↔ `ATE port-5`):** Egress link for
    re-encapsulated Tunnel 1 backup traffic (`NH#14`).
6.  **Link 6 — Tunnel 2 primary (`DUT port-6` ↔ `ATE port-6`):** Egress link
    for primary Tunnel 2 (`NH#15`).
7.  **Link 7 — Tunnel 2 backup (`DUT port-7` ↔ `ATE port-7`):** Egress link for
    re-encapsulated Tunnel 2 backup traffic (`NH#16`).
8.  **Link 8 — `DEFAULT` VRF fallback (`DUT port-8` ↔ `ATE port-8`):** Connects
    the DUT to the IS-IS and iBGP peer on `ATE port-8` and carries all traffic
    that falls back to `DEFAULT` (after decapsulation or unmatched lookup).

---

#### Setup 2 — How Traffic Is Forwarded and Fails Over

Every packet enters `DUT port-1` and is classified by `vrf_selection_policy_c`.
Depending on the packet headers, it follows one of three paths:

1.  **Native traffic matching encapsulation (`TE-16.2.1` through `TE-16.2.9`):**
    Native IPv4 or IPv6 packets arriving with DSCP `10` or `18` are directed to
    `ENCAP_TE_VRF_A`. There, `138.0.11.0/24` (IPv4) or `2001:db8:138:11::/64`
    (IPv6) points to `NHG#101`, which splits traffic `1:3` across two primary
    tunnels resolved in `TE_VRF_111`:
    *   **Tunnel 1 (`25%` of traffic, via `NH#101`):** The DUT encapsulates the
        packet with outer source `198.51.100.111` and outer destination
        `203.0.113.1`, then looks up `203.0.113.1/32` in `TE_VRF_111` (`NHG#1`):
        *   *Primary path:* Forwarded across `DUT port-2` and `DUT port-3` via
            next-hop `192.0.2.101`, and across `DUT port-4` via next-hop
            `192.0.2.102` (exact hierarchical shares in `Setup 9`).
        *   *First backup (`NHG#1000`):* If `DUT port-2`, `port-3`, and `port-4`
            are all down, the DUT decapsulates the Tunnel 1 header,
            re-encapsulates the packet with outer source `198.51.100.222` and
            outer destination `203.0.113.100` in `TE_VRF_222`, and sends it out
            `DUT port-5`.
        *   *Second backup (`NHG#2000`):* If `DUT port-5` is also down, the DUT
            decapsulates the packet and routes the inner packet in the `DEFAULT`
            VRF out `DUT port-8` using BGP/IS-IS routes.
    *   **Tunnel 2 (`75%` of traffic, via `NH#102`):** The DUT encapsulates the
        packet with outer source `198.51.100.111` and outer destination
        `203.0.113.2`, then looks up `203.0.113.2/32` in `TE_VRF_111` (`NHG#3`):
        *   *Primary path:* Forwarded out `DUT port-6` (`75%`) via next-hop
            `192.0.2.104`.
        *   *First backup (`NHG#1001`):* If `DUT port-6` is down, the DUT
            decapsulates and re-encapsulates the packet with outer source
            `198.51.100.222` and outer destination `203.0.113.101` in
            `TE_VRF_222`, and sends it out `DUT port-7`.
        *   *Second backup (`NHG#2000`):* If `DUT port-7` is also down, the DUT
            decapsulates the packet and routes the inner packet in the `DEFAULT`
            VRF out `DUT port-8` using BGP/IS-IS routes.
2.  **Native traffic with no match in `ENCAP_TE_VRF_A` (`TE-16.2.7`):** Packets
    with DSCP `10` destined to a prefix not present in `ENCAP_TE_VRF_A` (such as
    `20.0.0.1`) match the default entry (`0.0.0.0/0`) pointing to `NHG#1003`.
    `NHG#1003` redirects the packet to the `DEFAULT` VRF, where it exits without
    encapsulation out `DUT port-8`.
3.  **Pre-encapsulated transit traffic (`TE-16.2.10`):** Already-encapsulated
    4in4 (IP protocol `4`) or 6in4 (IP protocol `41`) packets arriving with
    outer source `198.51.100.111`, outer destination `203.0.113.1`, and DSCP
    `30` match the `vrf_selection_policy_c` rules for `(proto 4/41,
    src 198.51.100.111/32, any DSCP)` (canonically rules `11` and `12`). Because
    `203.0.113.1/32` is absent from `DECAP_TE_VRF`, the ingress decapsulation
    lookup misses and the packet falls back to `TE_VRF_111` unchanged, entering
    the same Tunnel 1 primary and backup paths (`NHG#1`) described in point 1.
> **Direct backup-to-routing override (`TE-16.2.3`, `TE-16.2.6`, `TE-16.2.9`
> Sub-case 9c, and `TE-16.2.10` Sub-case 10b single-failure run):** In those
> subtests, `NHG#1000` (and `NHG#1001` in `TE-16.2.6` and `TE-16.2.9` Sub-case
> 9c) is explicitly replaced to reference a decap-only next-hop (`NH#1100`,
> `NH#1200`, or `NH#1201`), skipping the backup tunnel in path 1 or 3 so a
> single primary failure sends traffic straight to the `DEFAULT` VRF out
> `DUT port-8`.

---

#### Setup 3 — Interface and Loopback IP Addressing

Configure all 8 DUT interfaces and `Loopback0` in the `DEFAULT` VRF via targeted
`gNMI.Set` calls (see `Setup 9` safety guardrails):

*   **Interface base:** Set `/interfaces/interface/config/name`, `type`
    (`ethernetCsmacd` for `port-1`–`port-8`; `softwareLoopback` for
    `Loopback0`), optional `description`, and `enabled = true`.
*   **Subinterface & address families:** Create `subinterface 0`
    (`/interfaces/interface/subinterfaces/subinterface/config/index = 0`) and
    set `.../ipv4/config/enabled = true` and `.../ipv6/config/enabled = true`.
*   **Addresses:** Assign dual-stack RFC 5737 IPv4 (`/30`) and RFC 3849 IPv6
    (`/126`) addresses using `.../ipv4/addresses/address/config/{ip,prefix-length}`
    and `.../ipv6/addresses/address/config/{ip,prefix-length}` (listed in full
    under `## OpenConfig Path and RPC Coverage`).
*   **ATE gateways:** Configure each ATE port with its paired DUT link address
    as its IPv4 and IPv6 default gateway.

Physical point-to-point links:

*   **Link 1 (`port-1`, ingress):** Configure `DUT port-1` with IPv4
    `192.0.2.1/30` and IPv6 `2001:db8::192:0:2:1/126`. Configure `ATE port-1`
    with IPv4 `192.0.2.2/30` and IPv6 `2001:db8::192:0:2:2/126`.
*   **Link 2 (`port-2`, Tunnel 1 primary):** Configure `DUT port-2` with IPv4
    `192.0.2.5/30` and IPv6 `2001:db8::192:0:2:5/126`. Configure `ATE port-2`
    with IPv4 `192.0.2.6/30` and IPv6 `2001:db8::192:0:2:6/126`.
*   **Link 3 (`port-3`, Tunnel 1 primary):** Configure `DUT port-3` with IPv4
    `192.0.2.9/30` and IPv6 `2001:db8::192:0:2:9/126`. Configure `ATE port-3`
    with IPv4 `192.0.2.10/30` and IPv6 `2001:db8::192:0:2:a/126`.
*   **Link 4 (`port-4`, Tunnel 1 primary):** Configure `DUT port-4` with IPv4
    `192.0.2.13/30` and IPv6 `2001:db8::192:0:2:d/126`. Configure `ATE port-4`
    with IPv4 `192.0.2.14/30` and IPv6 `2001:db8::192:0:2:e/126`.
*   **Link 5 (`port-5`, Tunnel 1 backup):** Configure `DUT port-5` with IPv4
    `192.0.2.17/30` and IPv6 `2001:db8::192:0:2:11/126`. Configure `ATE port-5`
    with IPv4 `192.0.2.18/30` and IPv6 `2001:db8::192:0:2:12/126`.
*   **Link 6 (`port-6`, Tunnel 2 primary):** Configure `DUT port-6` with IPv4
    `192.0.2.21/30` and IPv6 `2001:db8::192:0:2:15/126`. Configure `ATE port-6`
    with IPv4 `192.0.2.22/30` and IPv6 `2001:db8::192:0:2:16/126`.
*   **Link 7 (`port-7`, Tunnel 2 backup):** Configure `DUT port-7` with IPv4
    `192.0.2.25/30` and IPv6 `2001:db8::192:0:2:19/126`. Configure `ATE port-7`
    with IPv4 `192.0.2.26/30` and IPv6 `2001:db8::192:0:2:1a/126`.
*   **Link 8 (`port-8`, BGP/IS-IS egress):** Configure `DUT port-8` with IPv4
    `192.0.2.29/30` and IPv6 `2001:db8::192:0:2:1d/126`. Configure `ATE port-8`
    with IPv4 `192.0.2.30/30` and IPv6 `2001:db8::192:0:2:1e/126`.

Loopback interfaces (in the `DEFAULT` VRF):

*   **DUT `Loopback0` (`type = softwareLoopback`, `subinterface 0`):** Assign
    IPv4 `203.0.113.11/32` and IPv6 `2001:db8::203:0:113:1/128` (the `:1` IPv6
    suffix vs. `.11` IPv4 suffix is intentional to match existing test code).
    Used as the iBGP router ID and local peer address.
*   **`ATE port-8` loopback:** Assign IPv4 `203.0.113.10/32` and IPv6
    `2001:db8::203:0:113:10/128`, bound to `ATE port-8` (default gateway
    `192.0.2.29` / `2001:db8::192:0:2:1d`). Advertised to the DUT over IS-IS and
    used as the iBGP peer and recursive next-hop.

---

#### Setup 4 — Network Instances (VRFs)

Create the following 6 network instances via `gNMI.Set` using
`/network-instances/network-instance/config/name` and
`/network-instances/network-instance/config/type`:

*   **`DEFAULT` (type `DEFAULT_INSTANCE`):** Hosts all physical and loopback
    interfaces, IS-IS, iBGP, all gRIBI next-hop and next-hop-group objects, and
    the fallback routes exiting `DUT port-8`.
*   **`DECAP_TE_VRF` (type `L3VRF`):** Used for ingress IP-in-IP decapsulation
    lookups. It is intentionally left empty in the baseline so incoming transit
    packets miss and fall back to `TE_VRF_111` or `TE_VRF_222`.
*   **`ENCAP_TE_VRF_A` (type `L3VRF`):** Populated via gRIBI with
    `138.0.11.0/24` (and `2001:db8:138:11::/64` in `TE-16.2.8`–`TE-16.2.9`)
    plus a default fallback entry (`0.0.0.0/0`). Serves traffic with DSCP `10`
    or `18`.
*   **`ENCAP_TE_VRF_B` (type `L3VRF`):** Defined for policy completeness to
    match DSCP `20` or `28`; left empty in the baseline.
*   **`TE_VRF_111` (type `L3VRF`):** Populated via gRIBI with primary tunnel
    destinations `203.0.113.1/32` (Tunnel 1) and `203.0.113.2/32` (Tunnel 2).
*   **`TE_VRF_222` (type `L3VRF`):** Populated via gRIBI with backup tunnel
    destinations `203.0.113.100/32` (Tunnel 1 backup) and `203.0.113.101/32`
    (Tunnel 2 backup).

---

#### Setup 5 — Pre-Traffic Readiness Checks (gNMI)

After executing the single `PushConfig` and `StartProtocols` call with the full
OTG configuration (including `Setup 7` IS-IS/iBGP and `Setup 9`/`10` flows and
captures, run once after `Setup 3`–`7` or `Setup 3`–`4`), verify the following
states using `gNMI.Subscribe` (`ON_CHANGE`, bounded by a `1`–`2` min timeout;
no static sleeps):

1.  **Interface operational status:** Confirm `DUT port-1` through `DUT port-8`
    all report `UP` on `/interfaces/interface/state/oper-status`, and confirm
    assigned addresses on
    `/interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip`
    and
    `/interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip`.
2.  **IPv4 ARP resolution:** Confirm neighbor MAC addresses are populated on
    `/interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address`
    for `DUT port-1` and `DUT port-8` (strictly required for
    forwarding/routing; `DUT port-2`–`port-7` are optional because gRIBI
    next-hops use `magic_mac`).
3.  **IPv6 ND resolution:** Confirm neighbor MAC addresses are populated on
    `/interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/state/link-layer-address`
    for `DUT port-1` and `DUT port-8` (required for `TE-16.2.8`–`TE-16.2.10`;
    `DUT port-2`–`port-7` carry only IPv4-encapsulated packets addressed to
    `magic_mac` and do not require IPv6 ND).

---

#### Setup 6 — Policy Variables and VRF Selection Policy

Apply `vrf_selection_policy_c` (`type = VRF_SELECTION_POLICY`) to `DUT port-1`
via
`/network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy`
(also populating
`/network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/interface`
and `subinterface = 0` where supported). OpenConfig `source-address` uses
`inet:ipv4-prefix`, so `ipv4_outer_src_111` and `ipv4_outer_src_222` must be
programmed with `/32` prefixes (as shown in `## Canonical OC`).

The policy uses the following constants:

*   **`dscp_encap_a_1 = 10` and `dscp_encap_a_2 = 18`:** DSCP values that direct
    traffic into `ENCAP_TE_VRF_A`.
*   **`dscp_encap_b_1 = 20` and `dscp_encap_b_2 = 28`:** DSCP values that direct
    traffic into `ENCAP_TE_VRF_B`.
*   **`dscp_encap_no_match = 30`:** DSCP value that does not match any
    encapsulation VRF (used for transit packets in `TE-16.2.10`).
*   **`ipv4_outer_src_111 = 198.51.100.111`:** Outer IPv4 source address for
    primary tunnels in `TE_VRF_111`.
*   **`ipv4_outer_src_222 = 198.51.100.222`:** Outer IPv4 source address for
    backup re-encapsulation tunnels in `TE_VRF_222`.
*   **`magic_mac = 02:00:00:00:00:01`:** Static destination MAC address placed
    on gRIBI egress next-hops.

> **Legacy values:** `138.0.11.0/24` (`138.0.11.8`) and `20.0.0.1` are retained
> for compatibility with existing test code. All tunnel endpoints and newly
> added prefixes use RFC 5737 (`192.0.2.0/24`, `198.51.100.0/24`,
> `203.0.113.0/24`) and RFC 3849 (`2001:db8::/32`). iBGP uses RFC 5398 ASN
> `64501` (existing test code currently uses private ASN `65501` and should be
> aligned in a coordinated code update).

`vrf_selection_policy_c` rules (in `DEFAULT`, evaluated top-down by
`sequence-id`; see `## Canonical OC` for exact OpenConfig JSON schema). On
platforms enabling `pf_require_sequential_order_pbr_rules` or
`pf_require_match_default_rule` in `metadata.textproto`, rules `10`–`16` may be
renumbered (`910`–`916`) and rule `17` split into explicit IPv4/IPv6 EtherType
rules (`917`–`918`); always locate and verify rules by match/action attributes
rather than relying solely on canonical `sequence-id`:

*   **Rules `1` (proto `4`) and `2` (proto `41`):** IPv4 `source-address =
    198.51.100.222/32`, `dscp-set = [10, 18]` → `decap-network-instance =
    DECAP_TE_VRF`, `post-decap-network-instance = ENCAP_TE_VRF_A`,
    `decap-fallback-network-instance = TE_VRF_222` (the three action leaf names
    are abbreviated below as `decap`, `post-decap`, and `decap-fallback`).
*   **Rules `3` (proto `4`) and `4` (proto `41`):** IPv4 `source-address =
    198.51.100.111/32`, `dscp-set = [10, 18]` → `decap = DECAP_TE_VRF`,
    `post-decap = ENCAP_TE_VRF_A`, `decap-fallback = TE_VRF_111`.
*   **Rules `5` (proto `4`) and `6` (proto `41`):** IPv4 `source-address =
    198.51.100.222/32`, `dscp-set = [20, 28]` → `decap = DECAP_TE_VRF`,
    `post-decap = ENCAP_TE_VRF_B`, `decap-fallback = TE_VRF_222`.
*   **Rules `7` (proto `4`) and `8` (proto `41`):** IPv4 `source-address =
    198.51.100.111/32`, `dscp-set = [20, 28]` → `decap = DECAP_TE_VRF`,
    `post-decap = ENCAP_TE_VRF_B`, `decap-fallback = TE_VRF_111`.
*   **Rules `9` (proto `4`) and `10` (proto `41`):** IPv4 `source-address =
    198.51.100.222/32` (any DSCP) → `decap = DECAP_TE_VRF`,
    `post-decap = DEFAULT`, `decap-fallback = TE_VRF_222`.
*   **Rules `11` (proto `4`) and `12` (proto `41`):** IPv4 `source-address =
    198.51.100.111/32` (any DSCP) → `decap = DECAP_TE_VRF`,
    `post-decap = DEFAULT`, `decap-fallback = TE_VRF_111` (used in
    `TE-16.2.10`).
*   **Rule `13` (IPv4) and rule `14` (IPv6):** `dscp-set = [10, 18]` →
    `network-instance = ENCAP_TE_VRF_A`.
*   **Rule `15` (IPv4) and rule `16` (IPv6):** `dscp-set = [20, 28]` →
    `network-instance = ENCAP_TE_VRF_B`.
*   **Rule `17` (catch-all):** No match fields → `network-instance = DEFAULT`.

---

#### Setup 7 — Baseline Routing (IS-IS and iBGP)

`TE-16.2.1`–`TE-16.2.7` require only the IPv4 IS-IS and IPv4 iBGP configuration
below. `TE-16.2.8`–`TE-16.2.10` additionally require IPv6 IS-IS unicast and the
IPv6 iBGP neighbor and prefix. Platform-specific routing deviations (such as
interface-level IS-IS AFI-SAFI settings or using an interface name for iBGP
`transport/config/local-address` — including the matching IPv6 deviation where
`use_interface_name_for_ibgp_neighbor_transport_ipv4_local_address` applies)
follow `metadata.textproto`.

1.  **IS-IS (`DUT port-8` ↔ `ATE port-8`):** Configure IS-IS in `DEFAULT`
    (instance `DEFAULT`, Level-2, point-to-point, wide metric style, DUT
    interface metric `200`, IPv4 unicast enabled, plus IPv6 unicast for
    `TE-16.2.8`–`TE-16.2.10`) using DUT NET `49.0001.1920.0000.2001.00` and ATE
    system ID `6400.0000.0001`. From `ATE port-8`, advertise its loopback
    prefixes (`203.0.113.10/32`, and `2001:db8::203:0:113:10/128` for
    `TE-16.2.8`–`TE-16.2.10`) with link metric `10`. Wait via `gNMI.Subscribe`
    (`ON_CHANGE`, `1`–`2` min timeout) on
    `/network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state`
    until the adjacency reports `UP`. (With OTG, `ATE port-8` reaches DUT
    `Loopback0` via its `DUT port-8` default gateway from `Setup 3`; if using a
    router peer instead, advertise `Loopback0` passively in IS-IS.)
2.  **iBGP (`DEFAULT` VRF):** Configure AS `64501`, router ID `203.0.113.11`,
    peer group `BGP-PEER-GROUP1`, and `IPV4_UNICAST` (plus `IPV6_UNICAST` for
    `TE-16.2.8`–`TE-16.2.10`) between:
    *   **IPv4 neighbor:** DUT `Loopback0` (`203.0.113.11`) ↔ `ATE port-8`
        loopback (`203.0.113.10`).
    *   **IPv6 neighbor (`TE-16.2.8`–`TE-16.2.10`):** DUT `Loopback0`
        (`2001:db8::203:0:113:1`) ↔ `ATE port-8` loopback
        (`2001:db8::203:0:113:10`).
3.  **Session readiness:** Wait via `gNMI.Subscribe` (`ON_CHANGE`, `1`–`2` min
    timeout) on
    `/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state`
    until the required iBGP session(s) report `ESTABLISHED`.
4.  **Advertised prefixes (`ATE port-8`):** Advertise `138.0.11.8/32` and
    `20.0.0.1/32` over IPv4 iBGP (next-hop `203.0.113.10`,
    `local-preference = 100`), and `2001:db8:138:11::/64` over IPv6 iBGP
    (next-hop `2001:db8::203:0:113:10`, `local-preference = 100`, for
    `TE-16.2.8`–`TE-16.2.10`), resolved recursively via IS-IS out `DUT port-8`.
5.  **Route-installation readiness:** Before sending traffic, wait via
    `gNMI.Subscribe` (`ON_CHANGE` or `SAMPLE`, `1`–`2` min timeout) on `DEFAULT`
    VRF paths
    `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix`
    and
    `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group`
    (plus
    `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix`
    and
    `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group`
    for `TE-16.2.8`–`TE-16.2.10`) until the advertised ATE loopbacks and iBGP
    prefixes are installed in the FIB.

---

#### Setup 8 — Baseline gRIBI AFTs

Establish a device-wide gRIBI client session (each `AFTOperation` targets its
own `network_instance`; all `NH` and `NHG` objects live in `DEFAULT`) with
`persistence = PRESERVE`, `redundancy = SINGLE_PRIMARY`, leader election ID
incremented past any prior session (starting from `{high: 0, low: 1}`), and
`FIB_ACK` requested. Flush existing entries across all network instances with
`gRIBI.Flush`, then `ADD` the baseline AFT hierarchy **bottom-up** via
`gRIBI.Modify` so every referenced `NH` and `NHG` is installed before the
entry referencing it:

1.  `NH#11`–`NH#16` → `NHG#11`–`NHG#15` → `DEFAULT` `/32` entries
    (`192.0.2.101/32`–`192.0.2.105/32`).
2.  `NH#2000` → `NHG#2000` (decap fallback to `DEFAULT`).
3.  `NH#3`, `NH#5` → `NHG#2`, `NHG#4` → `TE_VRF_222` `/32` entries
    (`203.0.113.100/32`, `203.0.113.101/32`).
4.  `NH#1000`, `NH#1001` → `NHG#1000`, `NHG#1001` (backup re-encap).
5.  `NH#1`, `NH#2`, `NH#4` → `NHG#1`, `NHG#3` → `TE_VRF_111` `/32` entries
    (`203.0.113.1/32`, `203.0.113.2/32`).
6.  `NH#101`, `NH#102`, `NH#1003` → `NHG#101`, `NHG#1003` → `ENCAP_TE_VRF_A`
    entries (`138.0.11.0/24`, `0.0.0.0/0`).

Await `FIB_PROGRAMMED` ACKs for all operations (treat errors as fatal), and
confirm the programmed state via `gRIBI.Get`. For `TE-16.2.8`–`TE-16.2.10`
(optional/recommended for `TE-16.2.1`–`TE-16.2.7`, preserving original test
requirements), also confirm gNMI AFT `state` telemetry (`prefix`,
`next-hop-group`, `id`, `weight`, `backup-next-hop-group`,
`ip-in-ip/state/{src-ip,dst-ip}`, `ip-address`, `mac-address`,
`network-instance`, `encapsulate-header`, `decapsulate-header`,
`origin-protocol`; if a platform remaps gRIBI IDs to internal IDs in gNMI AFT
`state`, verify exact IDs via `gRIBI.Get` and follow the reported
`next-hop-group` pointer in gNMI). On platforms requiring static ARP for gRIBI
MAC override (`magic_mac`), install the platform's standard static ARP/dummy
next-hop entry alongside `NH#11`–`NH#16` per `metadata.textproto` (see `Setup 2`
for how each VRF and backup chain forwards traffic):

```text
IPv4Entry {0.0.0.0/0 (ENCAP_TE_VRF_A)} -> NHG#1003 (DEFAULT VRF) -> {
  {NH#1003, DEFAULT VRF, weight:1},
} // fallback route to redirect to DEFAULT VRF
NH#1003 -> {
  network_instance: "DEFAULT"
}

IPv4Entry {138.0.11.0/24 (ENCAP_TE_VRF_A)} -> NHG#101 (DEFAULT VRF) -> {
  {NH#101, DEFAULT VRF, weight:1},
  {NH#102, DEFAULT VRF, weight:3},
}
NH#101 -> {
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.0.113.1"
    src_ip: "ipv4_outer_src_111"
  }
  network_instance: "TE_VRF_111"
}
NH#102 -> {
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.0.113.2"
    src_ip: "ipv4_outer_src_111"
  }
  network_instance: "TE_VRF_111"
}

IPv4Entry {203.0.113.1/32 (TE_VRF_111)} -> NHG#1 (DEFAULT VRF) -> {
  {NH#1, DEFAULT VRF, weight:1, ip_address: 192.0.2.101},
  {NH#2, DEFAULT VRF, weight:3, ip_address: 192.0.2.102},
  backup_next_hop_group: 1000 // re-encap to 203.0.113.100
}
IPv4Entry {192.0.2.101/32 (DEFAULT VRF)} -> NHG#11 (DEFAULT VRF) -> {
  {NH#11, DEFAULT VRF, weight:1, mac_address: magic_mac, interface-ref: DUT port-2},
  {NH#12, DEFAULT VRF, weight:3, mac_address: magic_mac, interface-ref: DUT port-3},
}
IPv4Entry {192.0.2.102/32 (DEFAULT VRF)} -> NHG#12 (DEFAULT VRF) -> {
  {NH#13, DEFAULT VRF, weight:2, mac_address: magic_mac, interface-ref: DUT port-4},
}

NHG#1000 (DEFAULT VRF) {
  {NH#1000, DEFAULT VRF, weight:1}
}
NH#1000 -> {
  decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.0.113.100"
    src_ip: "ipv4_outer_src_222"
  }
  network_instance: "TE_VRF_222"
}

IPv4Entry {203.0.113.100/32 (TE_VRF_222)} -> NHG#2 (DEFAULT VRF) -> {
  {NH#3, DEFAULT VRF, weight:1, ip_address: 192.0.2.103},
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
IPv4Entry {192.0.2.103/32 (DEFAULT VRF)} -> NHG#13 (DEFAULT VRF) -> {
  {NH#14, DEFAULT VRF, weight:1, mac_address: magic_mac, interface-ref: DUT port-5},
}

// 203.0.113.2 is the tunnel 2 IP address. NHG#3 is distinct from NHG#1.
IPv4Entry {203.0.113.2/32 (TE_VRF_111)} -> NHG#3 (DEFAULT VRF) -> {
  {NH#4, DEFAULT VRF, weight:1, ip_address: 192.0.2.104},
  backup_next_hop_group: 1001 // re-encap to 203.0.113.101
}
IPv4Entry {192.0.2.104/32 (DEFAULT VRF)} -> NHG#14 (DEFAULT VRF) -> {
  {NH#15, DEFAULT VRF, weight:1, mac_address: magic_mac, interface-ref: DUT port-6},
}
NHG#1001 (DEFAULT VRF) {
  {NH#1001, DEFAULT VRF, weight:1}
}
NH#1001 -> {
  decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.0.113.101"
    src_ip: "ipv4_outer_src_222"
  }
  network_instance: "TE_VRF_222"
}
IPv4Entry {203.0.113.101/32 (TE_VRF_222)} -> NHG#4 (DEFAULT VRF) -> {
  {NH#5, DEFAULT VRF, weight:1, ip_address: 192.0.2.105},
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
IPv4Entry {192.0.2.105/32 (DEFAULT VRF)} -> NHG#15 (DEFAULT VRF) -> {
  {NH#16, DEFAULT VRF, weight:1, mac_address: magic_mac, interface-ref: DUT port-7},
}

NHG#2000 (DEFAULT VRF) {
  {NH#2000, DEFAULT VRF, weight:1}
}
NH#2000 -> {
  decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  network_instance: "DEFAULT"
}
```

---

#### Setup 9 — Shared Subtest Procedures, Defaults, and Safety Guardrails

1.  **Configuration safety (preventing device-unready state):** Apply all
    `gNMI.Set` calls using targeted `UPDATE`, `REPLACE`, or `DELETE` (cleanup)
    on specific leaf or list-entry paths only. **Never** `REPLACE` or `DELETE`
    `/interfaces`, `/system`, `/network-instances`, or the `DEFAULT` network
    instance root, and **never** modify out-of-band management, gNMI/gRIBI/SSH,
    or AAA configuration.
2.  **Link-down / link-up procedure and protected ports:** **Never** shut down
    `port-1` (ingress), `port-8` (IS-IS/iBGP), `Loopback0`, or the management
    interface. To fail one or more egress links (`port-2`–`port-7`), **first**
    register a deferred restore to `UP` (before sending the link-down call, so a
    partial failure still restores every port), then issue a single batched call
    setting `/interfaces/interface/config/enabled = false` on the DUT or the
    paired ATE OTG port link state to `DOWN`. Watch
    `/interfaces/interface/state/oper-status` **concurrently** across all
    toggled ports via `gNMI.Subscribe` (`ON_CHANGE`, bounded by a `1`–`2` min
    timeout; no static sleeps) until all report `DOWN` (and `UP` on restore).
3.  **Subtest isolation, baseline reuse, and gRIBI verbs:** Because gRIBI uses
    `persistence = PRESERVE`, flush all gRIBI entries across **all** network
    instances (`gRIBI.Flush`) and install a clean baseline on initial setup,
    standalone subtest runs, or after any detected drift/failure. When running
    subtests sequentially within one suite (across `TE-16.2.1`–`TE-16.2.10`),
    you may verify the baseline is intact via `gRIBI.Get` and reuse it instead
    of flushing and reinstalling every time (keeping suite runtime well under 60
    minutes):
    *   `TE-16.2.1`–`TE-16.2.7` and `TE-16.2.10` require all 8 DUT interfaces
        `UP` and the `Setup 8` baseline AFTs (`TE-16.2.10` transit packets never
        enter `ENCAP_TE_VRF_A`, so it does not require `IPv6Entry` there).
    *   `TE-16.2.8` and `TE-16.2.9` additionally require an idempotent
        `IPv6Entry {2001:db8:138:11::/64}` in `ENCAP_TE_VRF_A` pointing to
        `NHG#101` (install if absent so either subtest can run standalone).
    *   Use explicit gRIBI `AFTOperation` verbs: `ADD` new temporary `NH`s
        (`NH#1100`, `NH#1200`, `NH#1201`) and await `FIB_PROGRAMMED`, then
        `REPLACE` existing `NHG#1000` / `NHG#1001` (never `ADD` an existing
        NHG) and await `FIB_PROGRAMMED`. Only modify `NHG#1000` / `NHG#1001`
        while their primary links are `UP` (never while active). On teardown,
        `REPLACE` `NHG#1000` / `NHG#1001` back to `NH#1000` / `NH#1001` **and
        await `FIB_PROGRAMMED`** before issuing `DELETE` on the temporary `NH`s.
        Because `defer` runs LIFO, place port restoration and gRIBI restoration
        inside a single deferred closure (or register gRIBI restoration *before*
        port restoration) so early failure brings primary ports `UP` *before*
        mutating `NHG#1000` / `NHG#1001`.
4.  **Authoritative baseline WCMP weights (`NHG#101`, all ports `UP`, `+/- 2%`
    absolute share tolerance for `TE-16.2.1`–`TE-16.2.7`):**
    *   **Tunnel 1 (`203.0.113.1`, `25%`):** `DUT port-2` = `1.5625%` (must
        still receive `> 0` packets, even though `1.5625% - 2% < 0`),
        `DUT port-3` = `4.6875%`, `DUT port-4` = `18.75%`.
    *   **Tunnel 2 (`203.0.113.2`, `75%`):** `DUT port-6` = `75%`.
5.  **Default baseline traffic (`TE-16.2.1`–`TE-16.2.7`):** Unless otherwise
    stated, send native IPv4 from `ATE port-1` with source IPs cycled across
    `198.51.100.1`–`198.51.100.100`, destination `138.0.11.8`, DSCP `10`
    (`dscp_encap_a_1`), UDP source ports cycled across `49152`–`59151` (`10,000`
    distinct 5-tuples so `+/- 2%` holds reliably at `> 4.6` sigma), UDP
    destination port `50000`, `512`-byte frame size, `1,000` pps, `10,000`
    packets (`10` s). Confirm `0%` steady-state loss, encapsulation to outer
    `203.0.113.1` (`25%`) and `203.0.113.2` (`75%`) with outer
    `src = 198.51.100.111`, and the hierarchical weights above before triggering
    a failure. *(Existing `TE-16.2.1`–`TE-16.2.7` test code currently uses a
    lighter burst and looser loss/weight tolerance until aligned with this
    canonical baseline.)*
6.  **Single-push OTG setup:** Pre-configure **all** OTG flows, routing
    protocols (`Setup 7`), and PCAP captures (`ATE port-2`–`port-8`) **once**
    before calling `PushConfig` and `StartProtocols`. Do not call `PushConfig`
    between traffic runs (it tears down IS-IS/iBGP/ARP/ND and adds minutes of
    overhead; if unavoidable, re-verify `Setup 5` and `Setup 7` via
    `gNMI.Subscribe`). If an ATE cannot capture concurrently on ports sharing a
    hardware resource group, repeat identical runs sequentially per port.
7.  **Per-run counter and capture procedure:** Transmit traffic **after**
    `oper-status == DOWN` settles so `0%` loss measures steady-state post-FRR
    forwarding. For `TE-16.2.8`–`TE-16.2.10` (gNMI `out-pkts` `SAMPLE` checks
    are optional/recommended for `TE-16.2.1`–`TE-16.2.7` to keep their original
    requirements intact):
    *   Read baseline `C_before` (via `gNMI.Subscribe` `SAMPLE` or `gNMI.Get`)
        on `/interfaces/interface/state/counters/out-pkts` (and optionally
        subinterface `.../ipv4/state/counters/out-pkts` and
        `.../ipv6/state/counters/out-pkts` where supported; note IS-IS runs over
        ISO/CLNS and increments only physical `out-pkts`, not IPv4/IPv6
        subinterface counters).
    *   Register deferred `StopCapture`, start capture, transmit the fixed
        packet burst, wait for transmission to complete, stop traffic, and call
        `StopCapture` **before** `GetCapture`.
    *   Wait via `gNMI.Subscribe` (`SAMPLE`, `sample_interval = 10` s, at least
        one post-traffic sample tick, bounded by a `1`–`2` min timeout) until
        DUT egress counters settle and confirm counter updates stream across
        ticks. On inactive-but-`UP` ports (such as `DUT port-5` or `DUT port-7`
        during direct backup-to-routing), confirm `0` leaked data packets via
        OTG flow RX or port frame counter delta (excluding control-plane
        frames).
    *   Inspect all captured packets (if an ATE's PCAP buffer truncates, inspect
        every captured packet while verifying `0%` loss and WCMP shares from OTG
        flow/port counters). Filter encapsulated packets by **outer** IP
        protocol (`4`/`41`), **inner** destination IP, and **inner** UDP
        destination port (and decapsulated packets by single-header destination
        IP and UDP destination port) to skip control-plane frames (LLDP, ARP,
        ND, IS-IS, BGP). Assert `tx_pkts > 0`, require at least `1` matched
        packet per expected flow and active egress port (unless a subtest
        specifies a port union), and fail on any mismatched packet.
8.  **Platform deviations and related tests:** Platform-specific deviations
    (such as `reduced_ecmp_set_on_mixed_encap_decap_nh`,
    `encap_tunnel_shut_backup_nhg_zero_traffic` [verify backup-NHG traffic on
    tunnel shutdown for affected platforms], `ipv4_missing_enabled`,
    `explicit_interface_in_default_vrf`, `default_network_instance`, and
    `backup_nhg_requires_vrf_with_decap`) are defined in `metadata.textproto`.
    Note that `/system/state/boot-time` and `/system/state/current-datetime` in
    `## OpenConfig Path and RPC Coverage` are retained from the original README
    for pre-existing startup checks; no reboot is required by this test plan.
    For related coverage outside `TE-16.2`, see `TE-16.1` (`basic_encap_test`,
    non-FRR encap and ECN/DSCP), `TE-17.1` (`vrf_policy_driven_te`, ingress
    decap), and `TE-16.3` (`encap_frr_with_reencap_vrf_test`, repair-VRF FRR;
    note `TE-16.3` uses `Test-8`/`Test-9` for unresolvable-tunnel lookups, not
    TTL, and repair-VRF TTL is out of scope here).

---

#### Setup 10 — Shared TTL Contract and Test Flows (`TE-16.2.8`–`TE-16.2.10`)

*   **Uniform-mode TTL/Hop Limit contract:** Every FRR path acts as a single
    logical hop across the full usable 8-bit range (tested via `64` for `< 128`
    and `200` for `>= 128`):
    *   *Native encap and FRR re-encap (`TE-16.2.8`):* Outer IPv4 `TTL` must
        equal `T - 1` (`63` or `199`). Canonically, inner IPv4 `TTL` / IPv6
        `Hop Limit` also equals `T - 1` (`63` or `199`); platforms that leave
        the inner header untouched on IP-in-IP outer push (`inner == T`,
        matching `TE-16.1` which checks outer only) must document a deviation.
    *   *Native FRR decap fallback (`TE-16.2.9`):* The single decapsulated
        egress IPv4 `TTL` or IPv6 `Hop Limit` must equal `T - 1` (`63` or
        `199`).
    *   *Transit FRR (`TE-16.2.10`, `T_out < T_in`):* Transit flows use
        realistic `T_out < T_in` pairs (`64/100` and `200/220`), mirroring real
        tunnels where outer `TTL` decrements across intermediate hops without
        requiring hardware to inflate inner `TTL` above its incoming value. On
        decap fallback (`10b`), the single exposed header must equal `T_out - 1`
        (`63` or `199`). On decap-and-re-encap (`10a`), outer `TTL` must equal
        `T_out - 1` (`63` or `199`); canonically inner also equals `T_out - 1`
        (platforms optimizing `decap + encap` as an atomic outer-header swap may
        preserve `inner == T_in` via explicit deviation).
    *   *Common failure signatures:* Resetting to a fixed default (`64`, `255`),
        clamping `>= 128` values (`127`), leaving outer unchanged (`64`, `200`),
        double-decrementing (`62`, `198`), or on decap keeping `T_in` /
        `T_in - 1` (`100`/`99` or `220`/`219`).
    *   *Safety and scope note:* All chosen values (`64`, `100`, `200`, `220`)
        stay well above `2` to avoid CPU-bound TTL-expiry punts. `TTL <= 2`,
        boundary values (`127`/`128`/`255`), `T_out > T_in` TTL inflation,
        ECN/DSCP, scale, and negative tests are intentionally out of scope.
*   **Common flow parameters:**
    *   *Transmission mode:* Transmit the 4 flows in a set **concurrently** from
        `ATE port-1` by default (distinguished by unique UDP destination port,
        so bounded PCAP buffers interleave all 4 flows). If ATE limits force
        sequential transmission, start, stop, and fetch PCAP **per flow**.
    *   *Frame size and rate:* Use `256`-byte ingress frames (`276`-byte egress
        after adding a `20`-byte outer IPv4 header in `TE-16.2.8` and
        `TE-16.2.9` Sub-case 9a, `256`-byte egress after transit swap in
        `TE-16.2.10` Sub-case 10a, and `236`-byte egress after transit decap in
        Sub-case 10b; well above the `86`-byte max header [`14` Eth + `20` outer
        IPv4 + `40` inner IPv6 + `8` UDP + `4` FCS] plus OTG Packet Group ID
        [PGID]). Send `1,000` pps and `5,000` packets **per flow** (`4,000` pps
        aggregate and `5` s per run when concurrent; `20,000` packets per 4-flow
        set: `10,000` IPv4 and `10,000` IPv6; `~4.7`–`5.5` MB raw frame bytes,
        or `~5.8` MB with PCAP per-packet headers).
    *   *Entropy (5-tuples):* Cycle UDP source ports across `49152`–`54151`
        (`5,000` distinct 5-tuples per OTG flow), and cycle source IPs across
        `198.51.100.1`–`198.51.100.100` (IPv4, avoiding `.111`/`.222`) or
        `2001:db8:100::1`–`2001:db8:100::64` (IPv6; `0x64 = 100`).
    *   *Tolerance:* Use `+/- 5%` **absolute** share tolerance in
        `TE-16.2.8`–`TE-16.2.10`. In `TE-16.2.8` baseline, both `DUT port-2`
        (`1.5625%`) and `DUT port-3` (`4.6875%`) must still receive `> 0`
        packets even though `share - 5% < 0`; for `TE-16.2.10` baseline, see the
        outer-only hashing union rule in step 2.
*   **Cross-AF and `magic_mac` OTG tracking note:** All flows egress with
    `magic_mac` on `DUT port-2`–`port-7`, and `V6-64`/`V6-200` and
    `Transit 6in4-A/B` also switch outer address family across encap/decap. Use
    port-based flow endpoints (`TxRx().Port()` with resolved `DUT port-1`
    destination MAC) and verify cross-AF PGID/payload flow tracking so RX
    counters do not drop packets on `magic_mac` or outer-AF change. If falling
    back to port-level RX counters (which aggregate all 4 flows), compute
    per-flow `25%`/`75%` shares from PCAP filtered by unique UDP destination
    port.
*   **Native TTL flow set (`TE-16.2.8` and `TE-16.2.9`, DSCP `10`):**
    *   **`V4-64`:** IPv4 `src = 198.51.100.1`–`.100`, `dst = 138.0.11.8`, UDP
        destination port `50000`, `TTL = 64`.
    *   **`V4-200`:** IPv4 `src = 198.51.100.1`–`.100`, `dst = 138.0.11.8`, UDP
        destination port `50001`, `TTL = 200`.
    *   **`V6-64`:** IPv6 `src = 2001:db8:100::1`–`::64`,
        `dst = 2001:db8:138:11::8`, UDP destination port `50002`,
        `Hop Limit = 64`.
    *   **`V6-200`:** IPv6 `src = 2001:db8:100::1`–`::64`,
        `dst = 2001:db8:138:11::8`, UDP destination port `50003`,
        `Hop Limit = 200`.
*   **Transit pre-encapsulated TTL flow set (`TE-16.2.10`, outer `src =
    198.51.100.111`, outer `dst = 203.0.113.1`, outer and inner DSCP `30`):**
    DSCP `30` matches the `any DSCP` transit rules (`post-decap = DEFAULT`,
    canonically rules `11`–`12`); Tunnel 2 transit (`203.0.113.2`) is omitted as
    symmetric to Tunnel 1:
    *   **`Transit 4in4-A`:** outer `TTL = 64` (proto `4`), inner IPv4
        `src = 198.51.100.1`–`.100`, `dst = 138.0.11.8`, inner UDP destination
        port `50010`, `TTL = 100`.
    *   **`Transit 4in4-B`:** outer `TTL = 200` (proto `4`), inner IPv4
        `src = 198.51.100.1`–`.100`, `dst = 138.0.11.8`, inner UDP destination
        port `50011`, `TTL = 220`.
    *   **`Transit 6in4-A`:** outer `TTL = 64` (proto `41`), inner IPv6
        `src = 2001:db8:100::1`–`::64`, `dst = 2001:db8:138:11::8`, inner UDP
        destination port `50012`, `Hop Limit = 100`.
    *   **`Transit 6in4-B`:** outer `TTL = 200` (proto `41`), inner IPv6
        `src = 2001:db8:100::1`–`::64`, `dst = 2001:db8:138:11::8`, inner UDP
        destination port `50013`, `Hop Limit = 220`.

---

### Test Cases at a Glance

1.  **`TE-16.2.1` (Test-1) — Single-tunnel FRR re-encapsulation:** Native IPv4
    traffic; shut down `DUT port-2`–`port-4`; verify `25%` fails over to
    `DUT port-5` (Tunnel 1 backup) and `75%` stays on `DUT port-6` (Tunnel 2).
2.  **`TE-16.2.2` (Test-2) — Single-tunnel double failure (decap):** Native
    IPv4 traffic; shut down `DUT port-2`–`port-5`; verify `25%` is decapsulated
    out `DUT port-8` and `75%` stays on `DUT port-6`.
3.  **`TE-16.2.3` (Test-3) — Single-tunnel backup to routing (decap):** Native
    IPv4 traffic; point `NHG#1000` to `NH#1100` (decap) and shut down
    `DUT port-2`–`port-4`; verify `25%` exits decapsulated out `DUT port-8` and
    `75%` stays on `DUT port-6`.
4.  **`TE-16.2.4` (Test-4) — All-tunnels FRR re-encapsulation:** Native IPv4
    traffic; shut down `DUT port-2`–`port-4` and `port-6`; verify `25%` exits
    `DUT port-5` (Tunnel 1 backup) and `75%` exits `DUT port-7` (Tunnel 2
    backup).
5.  **`TE-16.2.5` (Test-5) — All-tunnels double failure (decap):** Native IPv4
    traffic; shut down `DUT port-2`–`port-7`; verify `100%` exits decapsulated
    out `DUT port-8`.
6.  **`TE-16.2.6` (Test-6) — All-tunnels backup to routing (decap):** Native
    IPv4 traffic; point `NHG#1000` and `NHG#1001` to decap next-hops and shut
    down `DUT port-2`–`port-4` and `port-6`; verify `100%` exits decapsulated
    out `DUT port-8`.
7.  **`TE-16.2.7` (Test-7) — No match in encapsulation VRF:** Native IPv4
    traffic to `20.0.0.1` with no link failure; verify `100%` exits
    unencapsulated out `DUT port-8` via `DEFAULT`.
8.  **`TE-16.2.8` (Test-8) — TTL and Hop Limit copy during FRR
    re-encapsulation:** Native IPv4 and IPv6 traffic (`64` and `200`); shut down
    `DUT port-2`–`port-4` (`8a`) and then also `DUT port-6` (`8b`); verify outer
    (and canonically inner) TTL/Hop Limit equal `T - 1` (`63` and `199`).
9.  **`TE-16.2.9` (Test-9) — TTL and Hop Limit copy during FRR decapsulation
    fallback:** Native IPv4 and IPv6 traffic (`64` and `200`) across
    single-tunnel double failure (`9a`), all-tunnels double failure (`9b`), and
    all-tunnels direct backup-to-routing (`9c`); verify decapsulated egress
    TTL/Hop Limit on `DUT port-8` equals `T - 1` (`63` and `199`).
10. **`TE-16.2.10` (Test-10) — TTL and Hop Limit copy during transit FRR:**
    Pre-encapsulated 4in4 and 6in4 transit traffic with realistic distinct
    `T_out < T_in` values (`64/100` and `200/220`); trigger FRR re-encapsulation
    (`10a`, `DUT port-5`) and decap fallback via double failure and direct
    backup-to-routing (`10b`, `DUT port-8`); verify `T_out - 1` (`63` and
    `199`).

---

### TE-16.2.1 - Primary encap unviable, backup encap viable for single tunnel (Test-1)

Verify that if the primary NHG for an encapsulation tunnel is unviable, traffic
for that tunnel is re-encapsulated into its specified backup tunnel.

1.  Verify baseline traffic per `Setup 9`, then shut down `DUT port-2`,
    `DUT port-3`, and `DUT port-4` and wait for `oper-status == DOWN`.
2.  Validate with `0%` packet loss that the `25%` (`+/- 2%`) of traffic
    previously encapsulated to `203.0.113.1` is now encapsulated with outer
    destination `203.0.113.100` (outer source `198.51.100.222`) and egresses
    `DUT port-5`, while the remaining `75%` (`+/- 2%`) continues to be
    encapsulated to `203.0.113.2` (outer source `198.51.100.111`) out
    `DUT port-6`.
3.  Re-enable `DUT port-2`, `DUT port-3`, and `DUT port-4` and wait for
    `oper-status == UP`.

### TE-16.2.2 - Primary and backup encap unviable for single tunnel (Test-2)

Verify that if the primary NHGs of both the encapsulation tunnel and its backup
tunnel are unviable, traffic for that tunnel is decapsulated and forwarded using
BGP/IS-IS routes in the `DEFAULT` VRF.

1.  Verify baseline traffic per `Setup 9`, then shut down `DUT port-2`,
    `DUT port-3`, `DUT port-4`, and `DUT port-5` and wait for
    `oper-status == DOWN`.
2.  Validate with `0%` packet loss that the `25%` (`+/- 2%`) of traffic
    previously encapsulated to `203.0.113.1` is no longer encapsulated and is
    forwarded per BGP/IS-IS routes in the `DEFAULT` VRF out `DUT port-8`, while
    the remaining `75%` (`+/- 2%`) continues to `203.0.113.2` (outer source
    `198.51.100.111`) out `DUT port-6`. *(On platforms enabling
    `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `100%` on `DUT port-6`
    and `0` data packets on `DUT port-8`.)*
3.  Re-enable `DUT port-2`, `DUT port-3`, `DUT port-4`, and `DUT port-5` and
    wait for `oper-status == UP`.

### TE-16.2.3 - Primary encap unviable with backup to routing for single tunnel (Test-3)

Verify that if the primary NHG of an encapsulation tunnel is unviable and its
backup specifies fallback to routing, traffic for that tunnel is decapsulated
and forwarded using BGP/IS-IS routes in the `DEFAULT` VRF.

1.  Verify baseline traffic per `Setup 9`. With `DUT port-2`–`port-4` `UP`,
    `ADD` `NH#1100` (decapsulate to `DEFAULT` VRF, await `FIB_PROGRAMMED`) and
    `REPLACE` `NHG#1000` (await `FIB_PROGRAMMED`) via `gRIBI.Modify`:

    ```text
    NH#1100 -> {
      decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
      network_instance: "DEFAULT"
    }
    NHG#1000 (DEFAULT VRF) {
      {NH#1100, DEFAULT VRF, weight:1}
    }
    ```

2.  Validate that all traffic is still distributed per the baseline hierarchical
    weights.
3.  Shut down `DUT port-2`, `DUT port-3`, and `DUT port-4` and wait for
    `oper-status == DOWN` per `Setup 9`.
4.  Validate with `0%` packet loss that the `25%` (`+/- 2%`) of traffic
    previously encapsulated to `203.0.113.1` is no longer encapsulated and is
    forwarded per BGP/IS-IS routes in the `DEFAULT` VRF out `DUT port-8`, the
    remaining `75%` (`+/- 2%`) continues to `203.0.113.2` (outer source
    `198.51.100.111`) out `DUT port-6`, and `0` data packets leak to
    `DUT port-5`. *(On platforms enabling
    `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `100%` on `DUT port-6`
    and `0` data packets on `DUT port-8` and `DUT port-5`.)*
5.  Via deferred teardown (`Setup 9`), re-enable `DUT port-2`–`port-4` and wait
    for `oper-status == UP`; `REPLACE` `NHG#1000` back to `NH#1000` (await
    `FIB_PROGRAMMED`), then `DELETE` `NH#1100` (await `FIB_PROGRAMMED`).

### TE-16.2.4 - Primary encap unviable, backup encap viable for all tunnels (Test-4)

Verify that if the primary NHGs for all encapsulation tunnels are unviable,
traffic is re-encapsulated into the specified backup tunnels. This ensures the
DUT does not withdraw the `IPv4Entry` and send the traffic to native routing.

1.  Verify baseline traffic per `Setup 9`, then shut down `DUT port-2`,
    `DUT port-3`, `DUT port-4`, and `DUT port-6` and wait for
    `oper-status == DOWN`.
2.  Validate with `0%` packet loss that traffic is encapsulated to
    `203.0.113.100` (`25%`, `+/- 2%`, out `DUT port-5`) and `203.0.113.101`
    (`75%`, `+/- 2%`, out `DUT port-7`) with outer source `198.51.100.222`.
3.  Re-enable `DUT port-2`, `DUT port-3`, `DUT port-4`, and `DUT port-6` and
    wait for `oper-status == UP`.

### TE-16.2.5 - Primary and backup encap unviable for all tunnels (Test-5)

Verify that if the primary NHGs of both the encapsulation tunnel and its backup
tunnel are unviable for all tunnels in the encapsulation NHG, all traffic for
the prefix is decapsulated and forwarded according to BGP/IS-IS routes in the
`DEFAULT` VRF. This exercises double-failure handling and ensures fallback to
`DEFAULT` is activated through the tunnel backup NHGs (`NHG#2000`) rather than
withdrawing the `IPv4Entry`.

1.  Verify baseline traffic per `Setup 9`, then shut down `DUT port-2`,
    `DUT port-3`, `DUT port-4`, `DUT port-5`, `DUT port-6`, and `DUT port-7` and
    wait for `oper-status == DOWN`.
2.  Validate with `0%` packet loss that `100%` of traffic is no longer
    encapsulated and egresses `DUT port-8` per BGP/IS-IS routes in the `DEFAULT`
    VRF.
3.  Re-enable `DUT port-2`–`port-7` and wait for `oper-status == UP`.

### TE-16.2.6 - Primary encap unviable with backup to routing for all tunnels (Test-6)

Verify that if the primary NHGs for all encapsulation tunnels are unviable and
their backups specify fallback to routing, all traffic for the prefix is
decapsulated and forwarded according to BGP/IS-IS routes in the `DEFAULT` VRF.
This exercises simultaneous failover to routing across all tunnels through
`NHG#1000` and `NHG#1001` rather than withdrawing the `IPv4Entry`.

1.  Verify baseline traffic per `Setup 9`. With `DUT port-2`–`port-4` and
    `DUT port-6` `UP`, `ADD` `NH#1200` and `NH#1201` (decapsulate to `DEFAULT`
    VRF, await `FIB_PROGRAMMED`) and `REPLACE` `NHG#1000` and `NHG#1001` (await
    `FIB_PROGRAMMED`) via `gRIBI.Modify`:

    ```text
    NH#1200 -> {
      decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
      network_instance: "DEFAULT"
    }
    NHG#1000 (DEFAULT VRF) {
      {NH#1200, DEFAULT VRF, weight:1}
    }

    NH#1201 -> {
      decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
      network_instance: "DEFAULT"
    }
    NHG#1001 (DEFAULT VRF) {
      {NH#1201, DEFAULT VRF, weight:1}
    }
    ```

2.  Validate that all traffic is still distributed per the baseline hierarchical
    weights.
3.  Shut down `DUT port-2`, `DUT port-3`, `DUT port-4`, and `DUT port-6` and
    wait for `oper-status == DOWN` per `Setup 9`.
4.  Validate with `0%` packet loss that `100%` of traffic is no longer
    encapsulated and egresses `DUT port-8` per BGP/IS-IS routes in the `DEFAULT`
    VRF, and `0` data packets leak to `DUT port-5` or `DUT port-7`.
5.  Via deferred teardown (`Setup 9`), re-enable `DUT port-2`–`port-4` and
    `DUT port-6` and wait for `oper-status == UP`; `REPLACE` `NHG#1000` and
    `NHG#1001` back to `NH#1000` and `NH#1001` (await `FIB_PROGRAMMED`), then
    `DELETE` `NH#1200` and `NH#1201` (await `FIB_PROGRAMMED`).

### TE-16.2.7 - No match in encap VRF (Test-7)

Verify that when a packet has no specific lookup match in `ENCAP_TE_VRF_A`, it
is redirected to the `DEFAULT` VRF for lookup and forwarded without
encapsulation.

1.  Verify the `138.0.11.8` baseline traffic per `Setup 9`, and confirm the
    `0.0.0.0/0` fallback route in `ENCAP_TE_VRF_A` pointing to `DEFAULT`
    (`NHG#1003`) is present via `gRIBI.Get` (having received `FIB_PROGRAMMED` in
    `Setup 8`).
2.  Send native IPv4 traffic from `ATE port-1` with DSCP `10` and destination
    address `20.0.0.1` (no specific match in `ENCAP_TE_VRF_A`; advertised via
    iBGP from `ATE port-8` and resolved via IS-IS out `DUT port-8`).
3.  Validate with `0%` packet loss that the traffic is not encapsulated and
    egresses `DUT port-8` per the BGP/IS-IS route in the `DEFAULT` VRF.

### TE-16.2.8 - TTL and Hop Limit copy during encapsulation FRR re-encapsulation (Test-8)

Verify that when native IPv4 and IPv6 traffic is encapsulated into an IP-in-IP
tunnel and FRR re-encapsulates it into a backup tunnel after a primary NHG
failure, the DUT obeys the uniform-mode TTL/Hop Limit contract (`Setup 10`,
`T - 1` across `64 -> 63` and `200 -> 199`) to preserve traceroute visibility.

1.  **Ensure IPv6 Encapsulation Entry:**
    *   Confirm all 8 DUT interfaces are `UP` and the `Setup 8` baseline AFTs
        are installed. Idempotently `ADD` `IPv6Entry` in `ENCAP_TE_VRF_A` via
        `gRIBI.Modify` (reusing baseline `NHG#101`, awaiting `FIB_PROGRAMMED`)
        if not already present:

        ```text
        IPv6Entry {2001:db8:138:11::/64 (ENCAP_TE_VRF_A)} -> NHG#101 (DEFAULT VRF) -> {
          {NH#101, DEFAULT VRF, weight:1},
          {NH#102, DEFAULT VRF, weight:3},
        }
        ```

    *   Verify the programmed state via `gRIBI.Get`, confirm via `gNMI.Get` that
        the native IPv4 and IPv6 encap rules (canonically `13` and `14`) have no
        `protocol` or `source-address` match, report `dscp-set = [10, 18]` on
        `/network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/dscp-set`
        and `.../ipv6/state/dscp-set`, and report `ENCAP_TE_VRF_A` on
        `/network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/network-instance`.
        Also confirm via `gNMI.Subscribe` (`ON_CHANGE` or `SAMPLE`) / `gNMI.Get`
        (following `Setup 8`'s ID-remapping note if applicable) that:
        *   `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group`
            (`138.0.11.0/24`) and
            `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group`
            (`2001:db8:138:11::/64`) in `ENCAP_TE_VRF_A` reference `NHG#101`.
        *   `/network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group`
            reports `1000` for `NHG#1` and `1001` for `NHG#3`.
        *   `NH#101` and `NH#102` report
            `/network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header`
            as `IPV4` and
            `/network-instances/network-instance/afts/next-hops/next-hop/state/origin-protocol`
            as `GRIBI`.
        *   `NH#1000` and `NH#1001` report both
            `/network-instances/network-instance/afts/next-hops/next-hop/state/decapsulate-header`
            and `encapsulate-header` as `IPV4`.
2.  **Baseline Primary Encapsulation Check (All Ports Up):**
    *   Following `Setup 9`, capture on `ATE port-2`–`port-4` and `ATE port-6`,
        and transmit the 4 native TTL flows concurrently (`Setup 10`: `V4-64`,
        `V4-200`, `V6-64`, `V6-200`).
    *   Confirm `0%` packet loss, baseline hierarchical WCMP distribution
        (`+/- 5%` absolute, with `> 0` matched packets on `DUT port-2` and
        `DUT port-3`), and that every matched packet carries outer
        `src = 198.51.100.111`, outer `dst = 203.0.113.1` (`port-2`–`port-4`) or
        `203.0.113.2` (`port-6`), outer IPv4 protocol `4` (`V4-*`) or `41`
        (`V6-*`), outer `TTL == 63` (`V4-64` / `V6-64`) or `199` (`V4-200` /
        `V6-200`), and inner TTL/Hop Limit matching `Setup 10` (canonically
        `63` / `199`).
3.  **Sub-case 8a — Single-Tunnel FRR Re-Encapsulation:**
    *   Shut down `DUT port-2`–`port-4` (`Setup 9`).
    *   Record `C_before`, capture on `ATE port-5` and `ATE port-6`, transmit
        the 4 native TTL flows, stop traffic/captures before `GetCapture`, and
        wait for egress counters on `DUT port-5` and `DUT port-6` to settle.
        (Because both 4in4 and 6in4 egress with an outer IPv4 header, all
        `20,000` packets carry outer IPv4.)
4.  **Sub-case 8b — All-Tunnels FRR Re-Encapsulation:**
    *   With `DUT port-2`–`port-4` still `DOWN` from Sub-case 8a, additionally
        shut down `DUT port-6` (`Setup 9`) to activate `NHG#1001`
        (`203.0.113.101` out `DUT port-7`) alongside `NHG#1000`.
    *   Record `C_before`, capture on `ATE port-5` and `ATE port-7`, transmit
        the 4 native TTL flows, stop traffic/captures before `GetCapture`, and
        wait for egress counters on `DUT port-5` and `DUT port-7` to settle.
5.  **Pass/Fail Criteria:**
    *   **Pass:**
        *   `0%` total packet loss across all 4 flows in both sub-cases.
        *   In Sub-case 8a, per flow, `25%` (`+/- 5%`) egresses `DUT port-5`
            with outer `src = 198.51.100.222`, `dst = 203.0.113.100`, and `75%`
            (`+/- 5%`) egresses `DUT port-6` with outer `src = 198.51.100.111`,
            `dst = 203.0.113.2`.
        *   In Sub-case 8b, per flow, `25%` (`+/- 5%`) egresses `DUT port-5` to
            `203.0.113.100` and `75%` (`+/- 5%`) egresses `DUT port-7` to
            `203.0.113.101` (both with outer `src = 198.51.100.222`).
        *   Outer IPv4 protocol is `4` for `V4-64` / `V4-200` and `41` for
            `V6-64` / `V6-200`.
        *   Every matched packet satisfies the `Setup 10` uniform-mode contract:
            outer `TTL == 63` (`V4-64` / `V6-64`) or `199` (`V4-200` /
            `V6-200`), and inner TTL/Hop Limit canonically `63` / `199` (or
            `64` / `200` only under explicit outer-push deviation).
        *   Physical `out-pkts` deltas (including up to `+200` control-plane
            frames per port, i.e., `1%` of `20,000`): `4,000`–`6,200` on
            `DUT port-5`, `14,000`–`16,200` on `DUT port-6` (`8a`) or
            `DUT port-7` (`8b`), and `20,000`–`20,400` combined.
    *   **Fail:** Any packet loss, missing matched packets, wrong outer header
        or tunnel share, or any TTL/Hop Limit failure signature listed in
        `Setup 10`.
6.  **Subtest Cleanup:**
    *   Via deferred teardown, stop active captures and restore
        `DUT port-2`–`port-4` and `DUT port-6` to `UP` (`Setup 9`).
        `IPv6Entry {2001:db8:138:11::/64}` is intentionally retained for
        `TE-16.2.9` and removed in `TE-16.2.9` step 6 (or suite `Cleanup`).

### TE-16.2.9 - TTL and Hop Limit copy during encapsulation FRR decapsulation fallback (Test-9)

Verify that when native IPv4 and IPv6 traffic fails over to a backup NHG that
decapsulates the tunnel header and falls back to `DEFAULT` VRF routing — via
single-tunnel double failure (`9a`), all-tunnels double failure (`9b`), and
all-tunnels direct backup-to-routing (`9c`) — the decapsulated packet obeys the
`Setup 10` uniform-mode contract (`T - 1`). Sub-cases are ordered so
`NHG#1000` and `NHG#1001` are never mutated while active, and `9c` covers all
tunnels so `100%` of traffic egresses `DUT port-8` even on platforms that prune
mixed encap/decap WCMP members.

1.  **Prerequisite Check:**
    *   Confirm all 8 DUT interfaces are `UP`, the `Setup 8` baseline AFTs are
        installed (`NHG#2` and `NHG#4` referencing
        `backup_next_hop_group: 2000`), and IS-IS plus both IPv4 and IPv6 iBGP
        sessions on `DUT port-8` (`Setup 7`) are `UP` / `ESTABLISHED` with
        routes installed.
    *   Idempotently `ADD` `IPv6Entry {2001:db8:138:11::/64}` in
        `ENCAP_TE_VRF_A` pointing to `NHG#101` (`FIB_PROGRAMMED`) if not already
        present from `TE-16.2.8` (enabling standalone execution).
2.  **Sub-case 9a — Single-Tunnel Double Failure (`NHG#2000`):**
    *   Shut down `DUT port-2`–`port-5` (`Setup 9`).
    *   Record `C_before` on `DUT port-8` and `DUT port-6`, capture on
        `ATE port-8` and `ATE port-6`, transmit the 4 native TTL flows
        (`Setup 10`), stop traffic/captures before `GetCapture`, and wait for
        counters to settle.
3.  **Sub-case 9b — All-Tunnels Double Failure (`NHG#2000`):**
    *   With `DUT port-2`–`port-5` already `DOWN` from Sub-case 9a, additionally
        shut down `DUT port-6`–`port-7` so `DUT port-2`–`port-7` are all `DOWN`
        (`Setup 9`).
    *   Record `C_before` on `DUT port-8`, capture on `ATE port-8`, transmit the
        4 native TTL flows, stop traffic/capture before `GetCapture`, and wait
        for counters to settle.
4.  **Sub-case 9c — All-Tunnels Direct Backup-to-Routing (`NHG#1000` and
    `NHG#1001`):**
    *   Re-enable `DUT port-2`–`port-7` and wait for `oper-status == UP` (so
        `NHG#1000` and `NHG#1001` are updated while inactive).
    *   `ADD` `NH#1200` and `NH#1201` (`FIB_PROGRAMMED`) and `REPLACE`
        `NHG#1000 -> {NH#1200, DEFAULT VRF, weight:1}` and
        `NHG#1001 -> {NH#1201, DEFAULT VRF, weight:1}` (`FIB_PROGRAMMED`) per
        `TE-16.2.6`. Confirm via `gRIBI.Get` / `gNMI.Get` that `NH#1200` and
        `NH#1201` report `decapsulate-header = IPV4` and `encapsulate-header` is
        absent or `UNSET`.
    *   Shut down `DUT port-2`–`port-4` and `DUT port-6` (leaving `DUT port-5`
        and `DUT port-7` `UP`, `Setup 9`).
    *   Record `C_before` on `DUT port-8` (plus baseline counters on
        `ATE port-5` and `ATE port-7` for the leak check), capture on
        `ATE port-8`, transmit the 4 native TTL flows, stop traffic/capture
        before `GetCapture`, and wait for counters to settle.
5.  **Pass/Fail Criteria:**
    *   **Pass:**
        *   `0%` total packet loss across all 4 flows in all three sub-cases.
        *   In Sub-case 9a, per flow, `25%` (`+/- 5%`) egresses `DUT port-8` and
            `75%` (`+/- 5%`) egresses `DUT port-6`. *(On platforms enabling
            `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `100%` on
            `DUT port-6` and `0` data packets on `DUT port-8`; decapsulated TTL
            validation is then covered by Sub-cases 9b and 9c.)* In Sub-cases 9b
            and 9c, `100%` egresses `DUT port-8` (and `0` data packets leak to
            `DUT port-5` or `DUT port-7` in Sub-case 9c).
        *   Every matched packet on `ATE port-8` is **decapsulated** (single
            IPv4 header `dst = 138.0.11.8` or single IPv6 header
            `dst = 2001:db8:138:11::8`; no outer IP-in-IP header) with TTL/Hop
            Limit `== 63` (`V4-64` / `V6-64`) or `199` (`V4-200` / `V6-200`).
        *   In Sub-case 9a, every matched packet on `ATE port-6` remains
            encapsulated to outer `src = 198.51.100.111`, `dst = 203.0.113.2`
            (proto `4` for `V4-*`, `41` for `V6-*`) with outer `TTL == 63` or
            `199` (and inner TTL/Hop Limit matching `Setup 10`).
        *   DUT `out-pkts` deltas (physical mandatory; subinterface IPv4/IPv6
            optional where supported; includes up to `+200` physical / `+100`
            per-AF control-plane frames):
            *   Sub-case 9a: `DUT port-8` `4,000`–`6,200` physical (optional:
                `2,000`–`3,100` IPv4, `2,000`–`3,100` IPv6), `DUT port-6`
                `14,000`–`16,200` physical, and `20,000`–`20,400` combined.
                *(Under `reduced_ecmp_set_on_mixed_encap_decap_nh`: `DUT port-6`
                `20,000`–`20,200` physical.)*
            *   Sub-cases 9b and 9c (`100%`): `DUT port-8` `20,000`–`20,200`
                physical (optional: `10,000`–`10,100` IPv4, `10,000`–`10,100`
                IPv6).
    *   **Fail:** Residual outer IPv4 header on `ATE port-8`, any TTL/Hop Limit
        failure signature (`Setup 10`), missing matched packets, traffic leaking
        to `DUT port-5` or `DUT port-7` in Sub-case 9c, or packet loss.
6.  **Subtest Cleanup:**
    *   Via deferred teardown (`Setup 9`), stop active captures, restore
        `DUT port-2`–`port-7` to `UP`, `REPLACE` `NHG#1000` and `NHG#1001` back
        to `NH#1000` and `NH#1001` (await `FIB_PROGRAMMED`), `DELETE` `NH#1200`
        and `NH#1201` if present (await `FIB_PROGRAMMED`), and `DELETE`
        `IPv6Entry {2001:db8:138:11::/64}` from `ENCAP_TE_VRF_A` (await
        `FIB_PROGRAMMED`).

### TE-16.2.10 - TTL and Hop Limit copy during transit pre-encapsulated FRR (Test-10)

Verify outer-to-inner uniform-mode TTL and Hop Limit propagation (`Setup 10`)
when **already-encapsulated** transit 4in4 and 6in4 packets arrive with
realistic **distinct** outer TTL (`T_out`) and inner TTL/Hop Limit (`T_in`)
values (`T_out < T_in`: `64/100` and `200/220`) and trigger FRR. Using distinct
`T_out < T_in` pairs distinguishes genuine outer-to-inner copy (`T_out - 1`)
from leaving the inner header untouched (`T_in` / `T_in - 1`), without requiring
hardware to inflate inner TTL above its incoming value.

1.  **Prerequisite Check:**
    *   Confirm all 8 DUT interfaces are `UP`, the `Setup 8` baseline AFTs are
        installed (`NHG#1000 -> {NH#1000, DEFAULT VRF, weight:1}`; no
        `IPv6Entry` in `ENCAP_TE_VRF_A` is required), and IS-IS plus dual-stack
        iBGP are `UP` / `ESTABLISHED` with routes installed (`Setup 7`).
    *   Confirm via `gNMI.Get` on `vrf_selection_policy_c` rule `state` leaves
        (`protocol`, `source-address`, `decap-network-instance`,
        `post-decap-network-instance`, `decap-fallback-network-instance`) that
        the rules matching `(protocol = 4/41, source-address =
        198.51.100.111/32, no dscp-set)` (canonically `sequence-id` `11` and
        `12`) set `decap-network-instance = DECAP_TE_VRF`,
        `post-decap-network-instance = DEFAULT`, and
        `decap-fallback-network-instance = TE_VRF_111`.
    *   Confirm via `gRIBI.Get` that `203.0.113.1/32` is **not** installed in
        `DECAP_TE_VRF`, so matching transit packets miss ingress decap and fall
        back to `TE_VRF_111` → `203.0.113.1/32` → `NHG#1` unchanged.
2.  **Baseline Pure-Transit Sanity Check (All Ports Up):**
    *   Capture on `ATE port-2`–`port-4` and transmit the 4 transit TTL flows
        concurrently (`Setup 10`: `Transit 4in4-A/B`, `Transit 6in4-A/B`).
    *   Confirm `100%` of packets (`0%` loss) egress across the **union**
        `{DUT port-2, DUT port-3, DUT port-4}` (requiring at least `1` matched
        packet per flow across the union, not per individual port) with outer
        `src = 198.51.100.111`, outer `dst = 203.0.113.1`, outer
        `TTL == T_out - 1` (`63` for `*-A`, `199` for `*-B`), and inner TTL/Hop
        Limit unchanged (`100` for `*-A`, `220` for `*-B`). (When the DUT hashes
        on inner L3/L4 fields, traffic splits `6.25%` / `18.75%` / `75%`
        `+/- 5%` absolute; do not fail solely if outer-only hashing concentrates
        transit flows on one member of the set.)
3.  **Sub-case 10a — Transit FRR Decap-and-Re-Encapsulation:**
    *   Shut down `DUT port-2`–`port-4` (`Setup 9`).
    *   Record `C_before` on `DUT port-5`, capture on `ATE port-5`, transmit the
        4 transit TTL flows, stop traffic/capture before `GetCapture`, and wait
        for counters to settle.
4.  **Sub-case 10b — Transit FRR Decap-to-DEFAULT Fallback:**
    *   **Double failure (`NHG#2000`):** With `DUT port-2`–`port-4` already
        `DOWN`, additionally shut down `DUT port-5` (`Setup 9`). Record
        `C_before` on `DUT port-8`, capture on `ATE port-8`, transmit the 4
        transit TTL flows, stop traffic/capture before `GetCapture`, and wait
        for counters to settle.
    *   **Single failure with direct backup-to-routing (`NHG#1000`):** Re-enable
        `DUT port-2`–`port-5` and wait for `oper-status == UP` (so `NHG#1000` is
        updated while inactive). `ADD` `NH#1100` (`FIB_PROGRAMMED`) and
        `REPLACE` `NHG#1000 -> {NH#1100, DEFAULT VRF, weight:1}`
        (`FIB_PROGRAMMED`) per `TE-16.2.3` (verify via `gRIBI.Get` / `gNMI.Get`
        that `decapsulate-header = IPV4` and `encapsulate-header` is absent or
        `UNSET`). Shut down `DUT port-2`–`port-4` (leaving `DUT port-5` `UP`,
        `Setup 9`). Record `C_before` on `DUT port-8` (plus baseline counters on
        `ATE port-5` for the leak check), capture on `ATE port-8`, transmit the
        4 transit TTL flows, stop traffic/capture before `GetCapture`, and wait
        for counters to settle.
5.  **Pass/Fail Criteria:**
    *   **Pass:**
        *   **Sub-case 10a (FRR decap-and-re-encapsulation):** `100%` of packets
            (`0%` loss) egress `DUT port-5` with outer `src = 198.51.100.222`,
            `dst = 203.0.113.100` (proto `4` for `4in4-*`, proto `41` for
            `6in4-*`). Every matched packet carries outer `TTL == 63` (`*-A`) or
            `199` (`*-B`); canonically inner TTL/Hop Limit also equals `63`
            (`*-A`, not `99`) or `199` (`*-B`, not `219`, `127`, or `64`), with
            `inner == T_in` (`100` / `220`) permitted only under explicit atomic
            outer-header-swap deviation. `DUT port-5` physical `out-pkts` delta
            is `20,000`–`20,200` (includes up to `+200` control-plane frames).
        *   **Sub-case 10b (FRR decap-to-DEFAULT, both runs):** `100%` of
            packets (`0%` loss) egress `DUT port-8` **decapsulated** (single
            IPv4 `dst = 138.0.11.8` or single IPv6 `dst = 2001:db8:138:11::8`;
            no outer IP-in-IP header), and `0` data packets leak to `DUT port-5`
            during the single-failure run. Every matched packet strictly carries
            TTL/Hop Limit `== 63` (`*-A`, not `100` or `99`) or `199` (`*-B`,
            not `220`, `219`, `127`, or `64`). `DUT port-8` `out-pkts` delta per
            run is `20,000`–`20,200` physical (optional: `10,000`–`10,100` IPv4
            and `10,000`–`10,100` IPv6 subinterface).
    *   **Fail:** Any TTL/Hop Limit failure signature (`Setup 10`), residual
        outer IPv4 header in Sub-case 10b, traffic leaking to `DUT port-5` in
        the single-failure run, missing matched packets, or packet loss.
6.  **Subtest Cleanup:**
    *   Via deferred teardown (`Setup 9`), stop active captures, restore
        `DUT port-2`–`port-5` to `UP`, `REPLACE`
        `NHG#1000 -> {NH#1000, DEFAULT VRF, weight:1}` (await `FIB_PROGRAMMED`),
        and `DELETE` `NH#1100` if present (await `FIB_PROGRAMMED`).

### Cleanup

Upon completion (or early failure) of the test suite, execute deferred teardown
in the **exact dependency order** below (ignoring `NOT_FOUND` on partial-setup
failures, and obeying `Setup 9` item 1 safety guardrails) so the DUT and ATE
never end up in an unready state:

1.  **Stop OTG traffic, captures, and protocols:** Stop all active OTG traffic
    streams, port packet captures (`ATE port-2`–`port-8`), and OTG protocols
    (`StopProtocols`).
2.  **Restore interfaces:** Administratively enable all test-modified DUT
    interfaces (`/interfaces/interface/config/enabled = true` on
    `port-2`–`port-7`) and restore paired ATE OTG port link states to `UP` (if
    modified). Wait via `gNMI.Subscribe` (`ON_CHANGE`, `1`–`2` min timeout) on
    `/interfaces/interface/state/oper-status` until `port-1`–`port-8` all report
    `UP`.
3.  **Flush gRIBI before disconnecting:** Because `persistence = PRESERVE`
    retains routes after a client disconnects, if the gRIBI session dropped
    reconnect as leader first, then flush all gRIBI AFT entries across **all**
    network instances via `gRIBI.Flush` (including `ENCAP_TE_VRF_A`,
    `TE_VRF_111`, `TE_VRF_222`, and `DEFAULT`), verify the flush succeeds, and
    close the gRIBI client session.
4.  **Revert temporary gNMI configuration in dependency order:** Unbind
    `vrf_selection_policy_c` from `DUT port-1` first → delete the policy →
    remove test BGP and IS-IS configuration (including the IPv6 BGP neighbor) →
    remove any deviation-created static ARP entries, secondary IPs, or static
    routes → delete all non-default `L3VRF` instances created by the test →
    remove any `DEFAULT` interface bindings added under
    `explicit_interface_in_default_vrf` → delete only the test IPv4/IPv6
    address and description entries added to `DUT port-1`–`port-8` (never the
    physical `/interfaces/interface` list entry itself) and remove `Loopback0`
    if created by the test (keeping physical interfaces `enabled = true`).

## Canonical OC

The JSON below shows the core `network-instances` baseline (the 6 VRFs,
`vrf_selection_policy_c` binding on `Ethernet1` with representative rules for
transit, dual-stack encap, and default fallback, IS-IS on `Ethernet8`, and
dual-stack iBGP in `DEFAULT`). The `interfaces` container (`Ethernet1`–
`Ethernet8` and `Loopback0` addresses) is omitted here and defined in `Setup 3`
(optional `interface-ref` binding follows `Setup 6`).

```json
{
  "network-instances": {
    "network-instance": [
      {
        "config": {
          "name": "DEFAULT",
          "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "config": {
                  "apply-vrf-selection-policy": "vrf_selection_policy_c",
                  "interface-id": "Ethernet1"
                },
                "interface-id": "Ethernet1"
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "vrf_selection_policy_c",
                  "type": "openconfig-policy-forwarding:VRF_SELECTION_POLICY"
                },
                "policy-id": "vrf_selection_policy_c",
                "rules": {
                  "rule": [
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
                          "dscp-set": [
                            10,
                            18
                          ]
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
                          "dscp-set": [
                            10,
                            18
                          ]
                        }
                      },
                      "sequence-id": 14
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
              "bgp": {
                "global": {
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                        "config": {
                          "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                          "enabled": true
                        }
                      },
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
                    "as": 64501,
                    "router-id": "203.0.113.11"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "203.0.113.10",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP1"
                      },
                      "neighbor-address": "203.0.113.10",
                      "transport": {
                        "config": {
                          "local-address": "203.0.113.11"
                        }
                      }
                    },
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
                        "neighbor-address": "2001:db8::203:0:113:10",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP1"
                      },
                      "neighbor-address": "2001:db8::203:0:113:10",
                      "transport": {
                        "config": {
                          "local-address": "2001:db8::203:0:113:1"
                        }
                      }
                    }
                  ]
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "config": {
                        "peer-as": 64501,
                        "peer-group-name": "BGP-PEER-GROUP1"
                      },
                      "peer-group-name": "BGP-PEER-GROUP1"
                    }
                  ]
                }
              },
              "config": {
                "enabled": true,
                "identifier": "openconfig-policy-types:BGP",
                "name": "BGP"
              },
              "identifier": "openconfig-policy-types:BGP",
              "name": "BGP"
            },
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
                    "instance": "DEFAULT",
                    "level-capability": "LEVEL_2",
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ]
                  }
                },
                "interfaces": {
                  "interface": [
                    {
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "Ethernet8"
                      },
                      "interface-id": "Ethernet8",
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "openconfig-isis-types:IPV4",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV4",
                                    "metric": 200,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                },
                                {
                                  "afi-name": "openconfig-isis-types:IPV6",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV6",
                                    "metric": 200,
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
      },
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
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/state/counters/out-pkts:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address:
  /interfaces/interface/subinterfaces/subinterface/ipv4/state/counters/out-pkts:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/state/link-layer-address:
  /interfaces/interface/subinterfaces/subinterface/ipv6/state/counters/out-pkts:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/dst-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/src-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/state/decapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/afts/next-hops/next-hop/state/mac-address:
  /network-instances/network-instance/afts/next-hops/next-hop/state/network-instance:
  /network-instances/network-instance/afts/next-hops/next-hop/state/origin-protocol:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decap-fallback-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/decap-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/post-decap-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/decap-fallback-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/decap-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/post-decap-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/state/dscp-set:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/router-id:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-group:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/local-address:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/config/peer-group-name:
  /network-instances/network-instance/protocols/protocol/config/enabled:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/config/instance:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/metric:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /system/state/boot-time:
  /system/state/current-datetime:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
      sample: true
  gribi:
    gRIBI.Flush:
    gRIBI.Get:
    gRIBI.Modify:
```

## Required DUT platform

*   vRX

*(Use `FFF` or `MFF` when the virtual implementation does not support gRIBI
`FIB_ACK` or ASIC-level IP-in-IP backup NHG encapsulation/decapsulation TTL
propagation.)*
