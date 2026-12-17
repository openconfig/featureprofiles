# RT-1.34: BGP route-distance configuration

## Summary

BGP default-route-distance, external-route-distance and internal-route-distance (administrative distance) configuration.

## Testbed type

*   https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed

## Procedure

### Applying configuration

For each section of configuration below, prepare a gnmi.SetBatch  with all the configuration items appended to one SetBatch. Then apply the configuration to the DUT in one gnmi.Set using the `replace` option

#### Initial Setup:

*   Connect DUT port-1, 2 and 3 to ATE port-1, 2 and 3
*   Configure IPv4/IPv6 addresses on the ports
*   Create an IPv4 network i.e. ```ipv4-network-1 = 192.168.10.0/24``` attached to ATE port-1 and port-2
*   Create an IPv6 network i.e. ```ipv6-network-1 = 2024:db8:64:64::/64``` attached to ATE port-1 and port-2
*   Configure IPv4 and IPv6 IS-IS between DUT Port-1 and ATE Port-1
    *   /network-instances/network-instance/protocols/protocol/isis/global/config
    *   Advertise ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64``` from ATE to DUT over the IPv4 and IPv6 IS-IS session on port-1

### RT-1.34.1 [TODO:https://github.com/openconfig/featureprofiles/issues/3050]
#### Validate traffic with modified eBGP Route-Distance of 5
*   Configure IPv4 and IPv6 eBGP between DUT Port-2 and ATE Port-2
    *   /network-instances/network-instance/protocols/protocol/bgp/global/config
    *   /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/
    *   Advertise ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64``` from ATE to DUT over the IPv4 and IPv6 eBGP session on port-2
*   Configure Route-Distance of eBGP session on port-2 to 5
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/external-route-distance 
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 5 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/external-route-distance
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Verify that the traffic is received on port-2 of the ATE

### RT-1.34.2 [TODO:https://github.com/openconfig/featureprofiles/issues/3050]
#### Validate traffic with modified eBGP Route-Distance of 250
*   Configure Route-Distance of eBGP session on port-2 to 250
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/external-route-distance 
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 250 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/external-route-distance
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Verify that the traffic is received on port-1 of the ATE

### RT-1.34.3 [TODO:https://github.com/openconfig/featureprofiles/issues/3050]
#### Validate traffic with modified iBGP Route-Distance of 5
*   Replace IPv4 and IPv6 eBGP with IPv4 and IPv6 iBGP between DUT Port-2 and ATE Port-2
    *   /network-instances/network-instance/protocols/protocol/bgp/global/config
    *   /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/
    *   Advertise ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64``` from ATE to DUT over the IPv4 and IPv6 iBGP session on port-2
*   Configure Route-Distance of iBGP session on port-2 to 5
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 5 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/internal-route-distance
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Validate that the traffic is received on port-2 of the ATE

### RT-1.34.4 [TODO:https://github.com/openconfig/featureprofiles/issues/3050]
#### Validate traffic with modified iBGP Route-Distance of 250
*   Configure Route-Distance of iBGP session on port-2 to 250
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 250 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/internal-route-distance
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Validate that the traffic is received on port-1 of the ATE

### RT-1.34.5 [TODO:https://github.com/openconfig/featureprofiles/issues/4233]
#### Validate traffic with modified eBGP Route-Distance of 9
*   Configure eBGP Route-Distance to 9 at DUT and eBGP session on ATE port-2
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 9 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/internal-route-distance
*   Advertise ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64``` from OTG port 2 over eBGP
*   Configure static route for same ipv4, ipv6 prefix with next-hop towards port-1 and Route-Distance 13
*   Disable isis on port-1
*   Shut-down eBGP session from OTG
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Validate that the traffic is received on port-1 (towards static) of the ATE
*   Wait for 10s
*   Enable eBGP session back from OTG
*   Validate that the traffic is received on port-2 (eBGP peer) of the ATE 

### RT-1.34.6 [TODO:https://github.com/openconfig/featureprofiles/issues/4233]
#### Validate traffic with modified eBGP Route-Distance of 9 and iBGP Route-Distance of 250
*   Remove static route configuration
*   Configure eBGP Route-Distance to 9 at DUT and eBGP session on ATE port-2
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance
*   Configure iBGP Route-Distance to 250 at DUT and iBGP session on ATE port-1
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance
*   Validate using gNMI Subscribe with mode 'ONCE' that the correct Route-Distance value of 9 and 250 is reported:
    *   /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/internal-route-distance
*   Advertise ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
    *   From OTG port 1 over iBGP with one ASN on as-path
    *   From OTG port 2 over eBGP with six ASN on the path
*   Generate traffic from ATE port-3 towards ```ipv4-network-1 = 192.168.10.0/24``` and ```ipv6-network-1 = 2024:db8:64:64::/64```
*   Validate that the traffic is received on port-1 (iBGP peer) of the ATE
*   Shut down iBGP session on port-1
*   Validate that the traffic is received on port-2 (eBGP peer) of the ATE

### Shared Next-Hop Test Environment Setup (RT-1.34.7–RT-1.34.12)

`RT-1.34.7`–`RT-1.34.12` validate arbitration between eBGP
(`external-route-distance = 9`) and floating static routes (`preference = 13`)
that share the **exact same next-hop IP addresses** (including 2-peer ECMP,
mixed route ownership, default static preference precedence, dynamic preference
inversion, selective BGP prefix withdrawal, physical link flaps, and invalid
route-distance rejection).

#### Topology and Addressing Plan

```text
+-------------+     port-1 (Unused Routed Link)        +-------------+
|             |----------------------------------------|             |
|             |     port-2 (eBGP / Shared NH #1)       |             |
|     ATE     |----------------------------------------|     DUT     |
|             |     port-3 (Traffic Source)            |  AS 64500   |
|             |----------------------------------------|             |
|             |     port-4 (eBGP / Shared NH #2)       |             |
+-------------+----------------------------------------|             |
                                                       +-------------+
```

All configurations are applied in the `DEFAULT` network instance
(`network-instance[name=DEFAULT]`) on `subinterface 0` of each port using
`gNMI.Set` (`REPLACE`) with a single `gnmi.SetBatch` per configuration phase.
Incremental `gNMI.Set` (`REPLACE`) updates MUST be scoped to the modified child
container (for example, individual `interfaces/interface`,
`routing-policy/policy-definitions/policy-definition`,
`protocols/protocol[identifier=BGP]`, or `protocols/protocol[identifier=STATIC]`
subtrees) rather than replacing the entire `DEFAULT` network instance.

| Link | Role | DUT IPv4 / IPv6 | ATE IPv4 / IPv6 | Protocol / ASN |
| :--- | :--- | :--- | :--- | :--- |
| DUT port connected to ATE port 1 | Unused Routed Link (0 data packets expected) | `192.0.2.1/30` / `2001:db8::1/126` | `192.0.2.2/30` / `2001:db8::2/126` | Routed interface only |
| DUT port connected to ATE port 2 | Primary eBGP Peer & Shared Next-Hop #1 | `192.0.2.5/30` / `2001:db8::5/126` | `192.0.2.6/30` / `2001:db8::6/126` | eBGP: DUT AS `64500`, ATE AS `64501` |
| DUT port connected to ATE port 3 | OTG Traffic Source | `192.0.2.9/30` / `2001:db8::9/126` | `192.0.2.10/30` / `2001:db8::a/126` | Routed ingress interface |
| DUT port connected to ATE port 4 | Secondary eBGP Peer & Shared Next-Hop #2 (ECMP) | `192.0.2.13/30` / `2001:db8::d/126` | `192.0.2.14/30` / `2001:db8::e/126` | eBGP: DUT AS `64500`, ATE AS `64501` |

*   **DUT Protocol Identifiers**:
    *   `BGP`: `identifier = BGP`, `name = BGP`, `as = 64500`, `router-id =
        192.0.2.5`, AFI-SAFIs `IPV4_UNICAST` and `IPV6_UNICAST` enabled.
    *   `STATIC`: `identifier = STATIC`, `name = DEFAULT`.
    *   **Routing Policy**: Define `ALLOW` via
        `/routing-policy/policy-definitions/policy-definition/config/name`
        (`ALLOW`) with statement `id-1` setting
        `/routing-policy/policy-definitions/policy-definition/statements/statement/actions/config/policy-result`
        to `ACCEPT_ROUTE`, applied as `import-policy` and `export-policy` on BGP
        peer groups `BGP-PEER-GROUP-V4` and `BGP-PEER-GROUP-V6`.
*   **Destination Prefix Sets (`10` IPv4 + `10` IPv6)**:
    *   **Shared Prefix Set (`5` IPv4 + `5` IPv6)**:
        *   IPv4: `198.51.100.0/24`, `198.18.1.0/24`, `198.18.2.0/24`,
            `198.18.3.0/24`, `198.18.4.0/24`
        *   IPv6: `2001:db8:64:64::/64`, `2001:db8:64:1::/64`,
            `2001:db8:64:2::/64`, `2001:db8:64:3::/64`, `2001:db8:64:4::/64`
    *   **eBGP-Only Prefix Set (`3` IPv4 + `3` IPv6)**:
        *   IPv4: `198.18.5.0/24`, `198.18.6.0/24`, `198.18.7.0/24`
        *   IPv6: `2001:db8:64:5::/64`, `2001:db8:64:6::/64`,
            `2001:db8:64:7::/64`
    *   **Static-Only Prefix Set (`2` IPv4 + `2` IPv6)**:
        *   IPv4: `198.18.8.0/24`, `198.18.9.0/24`
        *   IPv6: `2001:db8:64:8::/64`, `2001:db8:64:9::/64`
*   **Traffic & Verification Rules**:
    *   Resolve IPv4 ARP and IPv6 Neighbor Discovery (ND) on all active ATE
        ports before starting traffic.
    *   Do **not** use static sleeps (`time.Sleep`) to wait for protocol or FIB
        convergence. Always gate traffic generation on `gNMI.Subscribe`
        (`ON_CHANGE` with a `60s` timeout) verifying protocol session state,
        route-distance/preference state, and AFT `origin-protocol` / next-hop
        state.
    *   Generate separate IPv4 and IPv6 OTG flows from ATE port 3 (`192.0.2.10`
        / `2001:db8::a`) sweeping across all three prefix groups (`Shared`,
        `eBGP-Only`, `Static-Only`) (`512`-byte fixed frames, `100` pps per
        flow, UDP source/destination port sweep for ECMP hashing).
    *   Validate traffic using **per-flow OTG metrics** (`FramesTx > 0`,
        `FramesRx`, loss percentage `<= 1%`) and verify unselected ports receive
        no data traffic.

### RT-1.34.7
#### Validate eBGP Route Preference over Static Route with Shared Next-Hop (IPv4 and IPv6, 2-Peer ECMP)

This subtest verifies that when a DUT learns IPv4 and IPv6 prefixes over eBGP
with `external-route-distance = 9` and simultaneously has floating static routes
for the exact same prefixes pointing to the **same shared next-hop IP
addresses** with `preference = 13`, the DUT installs the eBGP-learned routes in
the RIB/AFT rather than the static routes. Because both routes resolve to the
identical egress next-hops, egress port packet counters alone cannot distinguish
the winning protocol; therefore, this subtest pairs per-prefix AFT
`origin-protocol` and next-hop telemetry with per-flow data-plane verification
across mixed route ownership (shared, eBGP-only, and static-only prefixes),
2-peer ECMP, single-peer failover, full eBGP teardown, and eBGP recovery.

##### Step 1 - Establish Dual eBGP Peers (Ports 2 & 4) with External Route-Distance 9

*   Enable all four DUT interfaces via `/interfaces/interface/config/enabled`
    (`true`) and configure IPv4 and IPv6 addresses on `subinterface 0` per the
    addressing table above.
*   Configure the `ALLOW` routing policy and dual IPv4/IPv6 eBGP peers on DUT
    port 2 (`192.0.2.5`, `2001:db8::5`, AS `64500`) ↔ ATE port 2 (`192.0.2.6`,
    `2001:db8::6`, AS `64501`) and DUT port 4 (`192.0.2.13`, `2001:db8::d`, AS
    `64500`) ↔ ATE port 4 (`192.0.2.14`, `2001:db8::e`, AS `64501`):
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/config/as`
        = `64500`
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/config/router-id`
        = `192.0.2.5`
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/afi-safi-name`
        (`IPV4_UNICAST`, `IPV6_UNICAST`) and `enabled = true`
    *   `/network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/use-multiple-paths/config/enabled`
        = `true`
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ebgp/config/maximum-paths`
        = `2`
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/external-route-distance`
        = `9`
*   From **both** ATE port 2 and ATE port 4 over eBGP, advertise:
    *   The `5` IPv4 + `5` IPv6 **Shared Prefixes** (`198.51.100.0/24`,
        `198.18.1.0/24`–`198.18.4.0/24`; `2001:db8:64:64::/64`,
        `2001:db8:64:1::/64`–`2001:db8:64:4::/64`).
    *   The `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes**
        (`198.18.5.0/24`–`198.18.7.0/24`;
        `2001:db8:64:5::/64`–`2001:db8:64:7::/64`).

##### Step 2 - Configure Floating Static Routes Sharing the Same Next-Hops

*   Enable the `STATIC` protocol (`identifier = STATIC`, `name = DEFAULT`) via
    `/network-instances/network-instance/protocols/protocol/config/enabled`
    (`true`).
*   Configure static routes with `preference = 13` and two ECMP next-hops
    sharing the exact eBGP peer IPs (`index = "0"` → `192.0.2.6` / `2001:db8::6`
    on ATE port 2, and `index = "1"` → `192.0.2.14` / `2001:db8::e` on ATE port
    4) for:
    *   All `5` IPv4 + `5` IPv6 **Shared Prefixes** (`198.51.100.0/24`,
        `198.18.1.0/24`–`198.18.4.0/24`; `2001:db8:64:64::/64`,
        `2001:db8:64:1::/64`–`2001:db8:64:4::/64`).
    *   All `2` IPv4 + `2` IPv6 **Static-Only Prefixes**
        (`198.18.8.0/24`–`198.18.9.0/24`;
        `2001:db8:64:8::/64`–`2001:db8:64:9::/64`).
    *   OC paths:
        *   `/network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix`
        *   `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index`
            (`"0"`, `"1"`)
        *   `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop`
            (`192.0.2.6` / `192.0.2.14` and `2001:db8::6` / `2001:db8::e`)
        *   `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference`
            = `13`
*   Push configuration using `gNMI.Set` (`REPLACE`).

##### Step 3 - Validate Steady-State Control-Plane, AFT Ownership, and ECMP Forwarding

*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) for:
    *   `session-state` = `ESTABLISHED` for all four BGP neighbors (`192.0.2.6`,
        `2001:db8::6`, `192.0.2.14`, `2001:db8::e`).
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/external-route-distance`
        = `9`.
    *   Static route `prefix`, `next-hop`, and `preference` = `13` state leaves
        match configured values.
    *   AFT `origin-protocol` verification across all `10` IPv4 and `10` IPv6
        prefixes:
        *   `5` IPv4 + `5` IPv6 **Shared Prefixes**: `origin-protocol` = `BGP`
            (NOT `STATIC`), next-hop group contains `192.0.2.6` & `192.0.2.14`
            (IPv4) and `2001:db8::6` & `2001:db8::e` (IPv6).
        *   `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes**: `origin-protocol` =
            `BGP`.
        *   `2` IPv4 + `2` IPv6 **Static-Only Prefixes**: `origin-protocol` =
            `STATIC`.
*   Generate dual-stack OTG flows from ATE port 3 sweeping across all three
    prefix groups (`Shared`, `eBGP-Only`, `Static-Only`) with varied L4 ports.
*   **Pass criteria**: Per-flow packet loss is `<= 1%` across all flows; traffic
    load-balances across ATE port 2 and ATE port 4 (each receiving `40%`–`60%`
    of packets); ATE port 1 receives no data traffic.

##### Step 4 - Validate Partial Single-Peer eBGP Shutdown (Port 4 Down, Port 2 Up)

*   Shut down only the IPv4 and IPv6 eBGP peers on ATE port 4 (keep ATE port 2
    eBGP active).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) for port 4
    `session-state != ESTABLISHED`.
*   Verify AFT state:
    *   `5` IPv4 + `5` IPv6 **Shared Prefixes** remain `origin-protocol = BGP`
        (resolving only to `192.0.2.6` / `2001:db8::6`; static next-hop on port
        4 must NOT be preferred or mixed into the active BGP entry).
    *   `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes** remain `origin-protocol =
        BGP` (resolving only to `192.0.2.6` / `2001:db8::6`).
    *   `2` IPv4 + `2` IPv6 **Static-Only Prefixes** remain `origin-protocol =
        STATIC` across both ports 2 and 4.
*   Send dual-stack traffic from ATE port 3 and validate **per-RX-port flow
    metrics** (separate per-port RX flows or per-port packet verification for
    each prefix group so `Static-Only` traffic egressing ATE port 4 cannot mask
    a leak onto port 4): verify `Shared` and `eBGP-Only` flows egress **only**
    ATE port 2 (`<= 1%` loss, `0` packets received on ATE port 4), while
    `Static-Only` flows continue ECMP across ports 2 and 4 (`<= 1%` loss).

##### Step 5 - Validate Full Failover to Shared Next-Hop Static Routes (Both eBGP Peers Down)

*   Shut down the remaining IPv4 and IPv6 eBGP peers on ATE port 2 (leaving
    physical links UP so ARP/ND remains resolved).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) for port 2
    `session-state != ESTABLISHED` and AFT state convergence:
    *   `5` IPv4 + `5` IPv6 **Shared Prefixes**: `origin-protocol` transitions
        to `STATIC` (resolving to both `192.0.2.6`/`192.0.2.14` and
        `2001:db8::6`/`2001:db8::e`).
    *   `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes**: entries are withdrawn from
        AFT.
    *   `2` IPv4 + `2` IPv6 **Static-Only Prefixes**: remain `origin-protocol =
        STATIC`.
*   Send dual-stack traffic from ATE port 3 → verify `Shared` and `Static-Only`
    flows are received across ATE ports 2 and 4 (`<= 1%` loss), while
    `eBGP-Only` flows experience `100%` loss (dropped).

##### Step 6 - Validate Full Failback to eBGP Preference on Recovery

*   Re-enable IPv4 and IPv6 eBGP peers on both ATE port 2 and ATE port 4 and
    re-advertise all `Shared` and `eBGP-Only` prefixes.
*   Ensure IPv4 ARP and IPv6 ND are resolved on both ATE port 2 and ATE port 4,
    and wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) for all four BGP
    neighbors to return to `ESTABLISHED` and AFT state convergence:
    *   `5` IPv4 + `5` IPv6 **Shared Prefixes**: `origin-protocol` reverts to
        `BGP` with **both** ECMP next-hops (`192.0.2.6` & `192.0.2.14` for IPv4;
        `2001:db8::6` & `2001:db8::e` for IPv6) installed in AFT (confirming
        static routes for the shared next-hops are **not** preferred over eBGP
        after session recovery).
    *   `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes**: reinstalled with
        `origin-protocol = BGP` and **both** ECMP next-hops (`192.0.2.6` &
        `192.0.2.14`; `2001:db8::6` & `2001:db8::e`).
    *   `2` IPv4 + `2` IPv6 **Static-Only Prefixes**: remain `origin-protocol =
        STATIC`.
*   Send dual-stack traffic from ATE port 3 → verify per-flow loss `<= 1%`
    across all three prefix sets with ECMP across ATE ports 2 and 4.

### RT-1.34.8
#### Default Static Route Preference vs. eBGP Route-Distance 9 (Negative)

*(Builds directly on `RT-1.34.7` with eBGP AD `9` and shared-nexthop static
routes active. Requires the platform's default static route preference to be
`< 9`, typically `1` or `5`.)*

*   In a **single atomic `gnmi.SetBatch`**, delete the explicit `preference`
    leaf for **both** ECMP next-hops (`index = "0"` and `index = "1"`) across
    all `5` IPv4 and `5` IPv6 **Shared Prefixes** via `gNMI.Set` (`DELETE`) on
    `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference`,
    reverting them to the platform's default static route preference (`< 9`).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify that for
    all `5` IPv4 and `5` IPv6 **Shared Prefixes**, AFT `origin-protocol`
    transitions to `STATIC` (confirming default static preference `< 9` takes
    precedence over eBGP AD `9`).
*   In a **single atomic `gnmi.SetBatch`**, re-apply
    `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference`
    = `13` for **both** ECMP next-hops (`index = "0"` and `index = "1"`) across
    all `5` IPv4 and `5` IPv6 **Shared Prefixes** via `gNMI.Set` (`REPLACE`)
    without bouncing BGP.
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify that all
    `5` IPv4 and `5` IPv6 **Shared Prefixes** immediately revert to AFT
    `origin-protocol = BGP` while per-flow traffic from ATE port 3 continues
    with `<= 1%` loss.

### RT-1.34.9
#### Dynamic Shared Next-Hop Static Preference Inversion (13 to 5 to 13)

*(Builds directly on `RT-1.34.8`.)*

*   While eBGP (`external-route-distance = 9`) remains `ESTABLISHED`, update
    `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference`
    from `13` to `5` for **both** ECMP next-hops (`index = "0"` and `index =
    "1"`) across all `5` IPv4 and `5` IPv6 **Shared Prefixes** in a **single
    atomic `gnmi.SetBatch`** via `gNMI.Set` (`REPLACE`).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify:
    *   Static route `state/preference` = `5`.
    *   AFT `origin-protocol` transitions from `BGP` to `STATIC` for all `5`
        IPv4 and `5` IPv6 **Shared Prefixes** without dropping traffic (`<= 1%`
        loss).
*   Update static `preference` back to `13` for **both** ECMP next-hops
    (`index = "0"` and `index = "1"`) across all `5` IPv4 and `5` IPv6 **Shared
    Prefixes** in a **single atomic `gnmi.SetBatch`** via `gNMI.Set`
    (`REPLACE`).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify:
    *   Static route `state/preference` = `13`.
    *   AFT `origin-protocol` reverts from `STATIC` to `BGP` for all `5` IPv4
        and `5` IPv6 **Shared Prefixes** with `<= 1%` traffic loss.

### RT-1.34.10
#### Selective eBGP Prefix Withdrawal on Shared Next-Hop (Session Up)

*(Builds directly on `RT-1.34.9`.)*

*   Without tearing down the eBGP sessions, withdraw `3` of the `5` **Shared
    Prefixes** (`198.18.2.0/24`–`198.18.4.0/24` and
    `2001:db8:64:2::/64`–`2001:db8:64:4::/64`) from both ATE port 2 and ATE port
    4.
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify:
    *   All four BGP neighbors remain `session-state = ESTABLISHED`.
    *   The `3` withdrawn IPv4 + `3` withdrawn IPv6 prefixes transition to AFT
        `origin-protocol = STATIC`.
    *   The `2` non-withdrawn IPv4 + `2` non-withdrawn IPv6 shared prefixes
        (`198.51.100.0/24`, `198.18.1.0/24`; `2001:db8:64:64::/64`,
        `2001:db8:64:1::/64`) remain `origin-protocol = BGP`.
*   Send dual-stack traffic from ATE port 3 → verify `<= 1%` loss across all `5`
    IPv4 and `5` IPv6 shared prefixes.
*   Re-advertise the `3` withdrawn IPv4 and `3` withdrawn IPv6 prefixes from ATE
    ports 2 and 4; wait via `gNMI.Subscribe` for AFT `origin-protocol` to revert
    to `BGP` for all `5` IPv4 and `5` IPv6 shared prefixes with `<= 1%` traffic
    loss.

### RT-1.34.11
#### Physical Link Flap on Shared Next-Hop Interface (Negative)

*(Builds directly on `RT-1.34.10`.)*

*   Administratively disable DUT ports 2 and 4 via
    `/interfaces/interface/config/enabled = false` (with deferred restoration to
    `true`).
*   Wait via `gNMI.Subscribe` (`ON_CHANGE`, timeout `60s`) and verify:
    *   Both DUT interfaces reach `oper-status = DOWN` and all four eBGP
        sessions leave `ESTABLISHED`.
    *   All `10` IPv4 and `10` IPv6 prefixes (both eBGP and static routes
        resolving to the downed next-hops) are **removed from the AFT** (no
        stale static route remains installed).
    *   Traffic sent from ATE port 3 experiences `100%` drop.
*   Re-enable DUT ports 2 and 4, verify IPv4 ARP and IPv6 ND re-resolve on both
    ATE port 2 and ATE port 4, and wait via `gNMI.Subscribe` (`ON_CHANGE`,
    timeout `60s`) for:
    *   Both DUT interfaces to reach `oper-status = UP` and all four BGP
        neighbors to re-establish (`session-state = ESTABLISHED`).
    *   All `5` IPv4 + `5` IPv6 **Shared Prefixes** to converge to AFT
        `origin-protocol = BGP` with **both** ECMP next-hops (`192.0.2.6` &
        `192.0.2.14` for IPv4; `2001:db8::6` & `2001:db8::e` for IPv6)
        installed (ensuring static routes installed earlier during link-up do
        **not** remain preferred over eBGP).
    *   All `3` IPv4 + `3` IPv6 **eBGP-Only Prefixes** (`origin-protocol = BGP`)
        and `2` IPv4 + `2` IPv6 **Static-Only Prefixes** (`origin-protocol =
        STATIC`) to resolve to **both** ECMP next-hops in AFT.
*   Send dual-stack traffic from ATE port 3 → verify per-flow loss `<= 1%`
    across all `10` IPv4 and `10` IPv6 prefixes with ECMP across ATE ports 2 and
    4.

### RT-1.34.12
#### Invalid Route-Distance Configuration Rejection (Negative)

*(Builds directly on `RT-1.34.11`.)*

*   On platforms with the `bgp_distance_oc_path_unsupported` deviation (where
    `external-route-distance` is configured via CLI fallback rather than
    OpenConfig), skip the OpenConfig `gNMI.Set` rejection check below.
*   Attempt an error-returning `gNMI.Set` (`REPLACE`) call (for example,
    `ygnmi.Replace` rather than `gnmi.Replace`, which fatals on error) setting
    `/network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/external-route-distance`
    to an out-of-range value (`0`, where valid administrative distance is
    `1`–`255`).
*   **Pass criteria**:
    *   The DUT rejects the `gNMI.Set` RPC with a non-OK gNMI error (e.g.,
        `InvalidArgument`).
    *   `/network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/external-route-distance`
        remains `9`.
    *   All four eBGP neighbors remain `ESTABLISHED`, AFT `origin-protocol` for
        the `5` IPv4 + `5` IPv6 **Shared Prefixes** remains `BGP`, and
        continuous dual-stack traffic from ATE port 3 experiences `<= 1%` loss.

### Cleanup (RT-1.34.7–RT-1.34.12)

*   Stop all OTG traffic flows and protocols on the ATE.
*   Delete all static routes, BGP protocol configuration, and routing policies
    added during `RT-1.34.7`–`RT-1.34.12`, and restore all modified DUT
    interfaces to their baseline operational state.

## Canonical OC

```json
{
  "openconfig-routing-policy:routing-policy": {
    "policy-definitions": {
      "policy-definition": [
        {
          "name": "ALLOW",
          "config": {
            "name": "ALLOW"
          },
          "statements": {
            "statement": [
              {
                "name": "id-1",
                "config": {
                  "name": "id-1"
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
  "openconfig-network-instance:network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "config": {
          "name": "DEFAULT",
          "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "openconfig-policy-types:BGP",
              "name": "BGP",
              "config": {
                "identifier": "openconfig-policy-types:BGP",
                "name": "BGP",
                "enabled": true
              },
              "bgp": {
                "global": {
                  "config": {
                    "as": 64500,
                    "router-id": "192.0.2.5"
                  },
                  "default-route-distance": {
                    "config": {
                      "external-route-distance": 9
                    }
                  },
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                        "config": {
                          "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                          "enabled": true
                        },
                        "use-multiple-paths": {
                          "ebgp": {
                            "config": {
                              "maximum-paths": 2
                            }
                          }
                        }
                      },
                      {
                        "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                        "config": {
                          "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                          "enabled": true
                        },
                        "use-multiple-paths": {
                          "ebgp": {
                            "config": {
                              "maximum-paths": 2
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
                      "peer-group-name": "BGP-PEER-GROUP-V4",
                      "config": {
                        "peer-group-name": "BGP-PEER-GROUP-V4"
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                              "enabled": true
                            },
                            "use-multiple-paths": {
                              "config": {
                                "enabled": true
                              }
                            },
                            "apply-policy": {
                              "config": {
                                "import-policy": [
                                  "ALLOW"
                                ],
                                "export-policy": [
                                  "ALLOW"
                                ]
                              }
                            }
                          }
                        ]
                      }
                    },
                    {
                      "peer-group-name": "BGP-PEER-GROUP-V6",
                      "config": {
                        "peer-group-name": "BGP-PEER-GROUP-V6"
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                              "enabled": true
                            },
                            "use-multiple-paths": {
                              "config": {
                                "enabled": true
                              }
                            },
                            "apply-policy": {
                              "config": {
                                "import-policy": [
                                  "ALLOW"
                                ],
                                "export-policy": [
                                  "ALLOW"
                                ]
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
                      "neighbor-address": "192.0.2.6",
                      "config": {
                        "neighbor-address": "192.0.2.6",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP-V4"
                      },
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
                      }
                    },
                    {
                      "neighbor-address": "2001:db8::6",
                      "config": {
                        "neighbor-address": "2001:db8::6",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP-V6"
                      },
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
                      }
                    },
                    {
                      "neighbor-address": "192.0.2.14",
                      "config": {
                        "neighbor-address": "192.0.2.14",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP-V4"
                      },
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
                      }
                    },
                    {
                      "neighbor-address": "2001:db8::e",
                      "config": {
                        "neighbor-address": "2001:db8::e",
                        "peer-as": 64501,
                        "peer-group": "BGP-PEER-GROUP-V6"
                      },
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
                      }
                    }
                  ]
                }
              }
            },
            {
              "identifier": "openconfig-policy-types:STATIC",
              "name": "DEFAULT",
              "config": {
                "identifier": "openconfig-policy-types:STATIC",
                "name": "DEFAULT",
                "enabled": true
              },
              "static-routes": {
                "static": [
                  {
                    "prefix": "198.51.100.0/24",
                    "config": {
                      "prefix": "198.51.100.0/24"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "index": "0",
                          "config": {
                            "index": "0",
                            "next-hop": "192.0.2.6",
                            "preference": 13
                          }
                        },
                        {
                          "index": "1",
                          "config": {
                            "index": "1",
                            "next-hop": "192.0.2.14",
                            "preference": 13
                          }
                        }
                      ]
                    }
                  },
                  {
                    "prefix": "2001:db8:64:64::/64",
                    "config": {
                      "prefix": "2001:db8:64:64::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "index": "0",
                          "config": {
                            "index": "0",
                            "next-hop": "2001:db8::6",
                            "preference": 13
                          }
                        },
                        {
                          "index": "1",
                          "config": {
                            "index": "1",
                            "next-hop": "2001:db8::e",
                            "preference": 13
                          }
                        }
                      ]
                    }
                  }
                ]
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

The below yaml defines the OC paths intended to be covered by this test. OC
paths used for test setup are not listed here.

```yaml
paths:
  ## Config paths
  ### Route-Distance
  /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/external-route-distance:
  /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/config/internal-route-distance:

  ### BGP Multipath
  /network-instances/network-instance/protocols/protocol/bgp/peer-groups/peer-group/afi-safis/afi-safi/use-multiple-paths/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/use-multiple-paths/ebgp/config/maximum-paths:

  ### Static Routes
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/preference:

  ### Interfaces
  /interfaces/interface/config/enabled:

  ## State paths
  ### Route-Distance
  /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/internal-route-distance:
  /network-instances/network-instance/protocols/protocol/bgp/global/default-route-distance/state/external-route-distance:

  ### BGP
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:

  ### Static Routes
  /network-instances/network-instance/protocols/protocol/static-routes/static/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-hop:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/preference:

  ### AFT
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:

  ### Interfaces
  /interfaces/interface/state/oper-status:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```

## Required DUT platform

*   FFF
