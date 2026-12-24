# RT-5.7: Aggregate Not Viable All
[TODO: test automation/coding; issue https://github.com/openconfig/featureprofiles/issues/1655]
## Summary

Test forwarding-viable with LAG and routing

Ensure that when --all LAG member-- become set with forwarding-viable == FALSE

-   forwarding-viable=false impact --only-- transmit traffic on all member port
-   All member ports set with forwarding-viable=false can receive all type of traffic \
    and forward it normally (same as with forwarding-viable=true)
-   ISIS adjacency goes down (times out / is not established) on a LAG port
    when all members are set to forwarding-viable == FALSE (per
    `openconfig-if-sdn-ext.yang`)
-   Traffic that normally egress LAG with all members set to forwarding-viable == FALSE \
    is forwarded by the next best egress interface/LAG.

## Testbed type

*   [`featureprofiles/topologies/atedut_4.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)
    (`TESTBED_DUT_ATE_4LINKS`)

## Procedure

```
                                               LAG_2
+------------+            +-------------+ p2     .    p2   +--------------+
|  ATE       |            |             +-------;-:--------+   ATE        |
|            |            |             + - - - + + - - - -|              |
|            |            |             +-------+-+--------+     .-------.|
|.-------.   |            |             | p3    : ;   p3   |    (  pfx2   )
(  pfx1   )  |     .      |             |        '         |     `-------'|
|`-------'   | p1 ; : p1  |     DUT     |                  |     .-------.|
|            |----+-+-----|             |                  |    (  pfx3   )
|            |    | |     |             | p4     .    p4   |     `-------'|
|            |    | |     |             +-------;-:--------+     .-------.|
|            |    : ;     |             |       | |        |    (  pfx4   )
|            |     '      |             +-------+-+--------+     `-------'|
|            |  LAG_1     |             |                  |              |
+------------+            +-------------+                  +--------------+
                                                LAG_3

```

- Connect ATE port-1 to DUT port-1, and ATE ports 2 through 4 to DUT ports 2-4
- Configure ATE and DUT ports 1 to be LAG_1 w/ LACP running.
- Configure ATE and DUT ports 2-3 to be LAG_2 w/ LACP running.
- Configure ATE and DUT ports 4 to be LAG_3 w/ LACP running.
- Establish ISIS adjacencies on LAG_1, LAG_2, LAG_3.
  1. Advertise one network prefix (pfx1) from ATE LAG_1
  1. Advertise one network prefix (pfx2) from ATE LAG_2 and ATE LAG_3.
- Establish iBGP between ATE and DUT over LGA using LAG interface IPs and 
  advertise prefix pfx3 with BGP NH from pfx2 range.
- Programm via gRIBI route for prefix pfx4 with NHG pointing to NH LAG_2 & backup 
  to NHG pointing to NH LAG_3(all ports are forwarding-viable at this point) 
  with equal weight.

## RT-5.7.1: For ISIS cost of LAG_2 lower than ISIS cost of LAG_3:
#### Run traffic:
-   From prefix pfx1 to all three: pfx2, pfx3, pfx4
-   From prefix pfx2 to: pfx1

#### RT-5.7.1.1: Make the forwarding-viable transitions from TRUE --> FALSE on port 3 within LAG_2 on the DUT
-   Ensure that only DUT port 2 of LAG_2 ports has bidirectional traffic.
-   Ensure there is no traffic transmitted out of DUT port 3
-   Ensure that traffic is received on all ports 2-3 and delivered to ATE port1
-   Ensure there are no packet losses in steady state (no congestion).
-   Ensure there is no traffic received on DUT LAG_3
-   Ensure there is no traffic transmitted on DUT LAG_3
-   Ensure that the total bandwidth computation for the bundle interface does not include links where "forwarding viable" is set to false.

#### RT-5.7.1.2: Verify forwarding-viable behavior on an aggregate interface with all members down or set with forwarding-viable=FALSE.
-   Ensure ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
-   Set with forwarding-viable=FALSE on port 2 (All Ports now on LAG_2 are set with FV=false)
-   Ensure that the ISIS adjacency goes down (times out) on DUT LAG_2 and ATE LAG_2
-   Ensure there is no layer3 traffic transmitted out of DUT ports 2-3 (LAG_2)
-   Ensure that traffic is received on all ports 2-3 and delivered to ATE LAG_1
-   Ensure there are no packet losses in steady state (no congestion) for 
    traffic from ATE LAG_2 to ATE LAG_1 (pfx_1).
-   Ensure there are no packet losses in steady state (no congestion) for 
    traffic from ATE LAG_1 to ATE LAG_3 (pfx_2, pfx3).
-   Ensure there is no traffic received on DUT LAG_3
-   Ensure that traffic from ATE port1 to pfx2, pfx3 are transmitted via DUT LAG3
-   Ensure that traffic from ATE port1 to pfx4 are transmitted out through backup NHG pointing to NH LAG3
-   Ensure that the aggregatable, collecting, distributing states are true and Synchronization is IN_SYNC for all member ports that are set to forwarding unviable. 

#### RT-5.7.1.3: Make the forwarding-viable transitions from FALSE --> TRUE on port 3 within LAG_2 on the DUT
-   Ensure that only DUT port 3 of LAG_2 ports has bidirectional traffic.
-   Ensure there is no traffic transmitted out of DUT port 2
-   Ensure that traffic is received on all ports 2-3 and delivered to ATE port1
-   Ensure there are no packet losses in steady state (no congestion).
-   Ensure there is no traffic received on DUT LAG_3
-   Ensure there is no traffic transmitted on DUT LAG_3

#### RT-5.7.1.4: Verify forwarding-viable behavior on an aggregate interface with some members are down with all member are set with forwarding-viable=FALSE.
-   Ensure ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
-   Set with forwarding-viable=FALSE on port 2 and make down other ports on LAG_2
    (All Ports now on LAG_2 are set with FV=false and some ports are down)
-   Ensure that the ISIS adjacency goes down (times out) on DUT LAG_2 and ATE LAG_2
-   Ensure there is no layer3 traffic transmitted out of DUT ports 2-3 (LAG_2)
-   Ensure that traffic is received on port 3 and delivered to ATE LAG_1
-   Ensure there are no packet losses in steady state (no congestion) for 
    traffic from ATE LAG_2 to ATE LAG_1 (pfx_1).
-   Ensure there are no packet losses in steady state (no congestion) for 
    traffic from ATE LAG_1 to ATE LAG_3 (pfx_2, pfx3).
-   Ensure there is no traffic received on DUT LAG_3
-   Ensure that traffic from ATE port1 to pfx2, pfx3 are transmitted via DUT LAG3
-   Ensure that traffic from ATE port1 to pfx4 are transmitted out through NHG pointing to NH LAG3

    
## RT-5.7.2: For ISIS cost of LAG_2 equal to ISIS cost of LAG_3
#### Run traffic:
-   From prefix pfx1 to all three: pfx2, pfx3, pfx4
-   From prefix pfx2 to: pfx1

#### RT-5.7.2.1: Make the forwarding-viable transitions from TRUE --> FALSE on port 3 within LAG_2 on the DUT
-   Ensure that only DUT port 2 of LAG_2 and all ports of LAG_3 (port 4) have bidirectional
    traffic. 
-   The traffic split between LAG_2 and LAG_3 should be 50:50
-   Ensure there is no traffic transmitted out of DUT port 3
-   Ensure that traffic is received on all ports 2-3 and port 4 and delivered to ATE port1
-   Ensure there are no packet losses in steady state (no congestion)

#### RT-5.7.2.2: Verify forwarding-viable behavior on an aggregate interface with all are set with forwarding-viable=FALSE.
-   Ensure ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
-   Set with forwarding-viable=FALSE on port 2 (All Ports now on LAG_2 are set with FV=false)
-   Ensure that the ISIS adjacency goes down (times out) on DUT LAG_2 and ATE LAG_2
-   Ensure there is no traffic transmitted out of DUT ports 2-3 (LAG_2)
-   Ensure that traffic received on all ports 2-3 and port 4 is delivered to ATE LAG_1
-   Ensure there are no packet losses in steady state (no congestion) for
    traffic from ATE LAG_2, LAG_3 to ATE LAG_1 (pfx_1).
-   Ensure there are no packet losses in steady state (no congestion) for
    traffic from ATE LAG_1 to ATE LAG_3 (pfx_2, pfx3).
-   Ensure that traffic from ATE port1 to pfx2, pfx3 are transmitted via DUT LAG3
-   Ensure that traffic from ATE port1 to pfx4 are transmitted out through NHG pointing to NH LAG3

#### RT-5.7.2.3: Make the forwarding-viable transitions from FALSE --> TRUE on port 3 within LAG_2 on the DUT
-   Ensure that only DUT port 3 of LAG_2 and all ports of LAG_3 (port 4) have bidirectional traffic.
-   Ensure there is no traffic transmitted out of DUT port 2
-   Ensure that traffic received on all ports 2-3 and port 4 is delivered to ATE port1
-   Ensure there are no packet losses in steady state (no congestion).

#### RT-5.7.2.4: Verify forwarding-viable behavior on an aggregate interface with some members are down with all member are set with forwarding-viable=FALSE.
-   Ensure ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
-   Set with forwarding-viable=FALSE and make down other ports on LAG_2
    (All Ports now on LAG_2 are set with FV=false and some ports are down)
-   Ensure that the ISIS adjacency times out on DUT LAG_2 and ATE LAG_2
-   Ensure there is no traffic transmitted out of DUT ports 2-3 (LAG_2)
-   Ensure that traffic received on port 3 and port 4 is delivered to ATE LAG_1
-   Ensure there are no packet losses in steady state (no congestion) for
    traffic from ATE LAG_2, LAG_3 to ATE LAG_1 (pfx_1).
-   Ensure there are no packet losses in steady state (no congestion) for
    traffic from ATE LAG_1 to ATE LAG_3 (pfx_2, pfx3).
-   Ensure that traffic from ATE port1 to pfx2, pfx3 are transmitted via DUT LAG3
-   Ensure that traffic from ATE port1 to pfx4 are transmitted out through NH pointing to LAG3

## RT-5.7.3: ECMP Next-Hop Group Addition and Recovery for an Unviable LAG (All Members forwarding-viable=FALSE)

The sequential subtests below validate that when all members of `LAG_2` are
configured with `forwarding-viable=false` while `LAG_2` is absent from ECMP/WCMP
next-hop groups (due to peer link flap, staggered member recovery, hold-time
dampening, DUT admin flap, or dynamic gRIBI ECMP NHG addition), L2 control
(LACP) stays UP while IS-IS/iBGP do not transmit over unviable `LAG_2` (per
`openconfig-if-sdn-ext.yang` rules 2, 3, and 5), ingress traffic on both `LAG_2`
members forwards normally once LACP is UP, zero routed L3 egress traffic leaks
on `LAG_2`, and `100%` of forward IPv4/IPv6 traffic egresses via viable `LAG_3`
with `0%` loss. All convergence checks use `gNMI.Subscribe` (`Watch`/`Await`)
and `gRIBI.Get` (no static sleeps for protocol/config convergence; timed traffic
dwell windows are used only to collect statistically valid traffic statistics).

### Test Environment and Concrete Addressing for RT-5.7.3

Using `TESTBED_DUT_ATE_4LINKS` (`topologies/atedut_4.testbed`):

| Logical LAG | OC Interface | Member Links (DUT ↔ ATE) | DUT IPv4 / IPv6 (Subint `0`) | ATE IPv4 / IPv6 | LACP `system-id-mac` |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `LAG_1` | `Port-Channel1` | `DUT port-1` ↔ `ATE port-1` | `192.0.2.1/30`, `2001:db8::1/126` | `192.0.2.2/30`, `2001:db8::2/126` | `00:00:00:00:00:01` |
| `LAG_2` | `Port-Channel2` | `DUT port-2` ↔ `ATE port-2`, `DUT port-3` ↔ `ATE port-3` | `192.0.2.5/30`, `2001:db8::5/126` | `192.0.2.6/30`, `2001:db8::6/126` | `00:00:00:00:00:02` |
| `LAG_3` | `Port-Channel3` | `DUT port-4` ↔ `ATE port-4` | `192.0.2.9/30`, `2001:db8::9/126` | `192.0.2.10/30`, `2001:db8::a/126` | `00:00:00:00:00:03` |

*   **Interfaces, LACP, & Static Neighbor Resolution (`DEFAULT` NI,
    `DEFAULT_INSTANCE`)**:
    *   `Port-Channel1..3`: `type=iana-if-type:ieee8023adLag`, `enabled=true`,
        `lag-type=LACP`, `min-links=1`, LACP `system-priority=1`,
        `lacp-mode=ACTIVE`, `interval=FAST`; subinterface `0` dual-stack IPv4
        and IPv6 enabled (`.../subinterface/config/index=0`,
        `.../ipv4|ipv6/config/enabled=true`) and bound to `DEFAULT`.
    *   `DUT port-1..4`: `type=iana-if-type:ethernetCsmacd`, `enabled=true`,
        `forwarding-viable=true`, `aggregate-id` per table, baseline
        `/interfaces/interface/hold-time/config/up=0` and `.../config/down=0`.
    *   `Loopback0`: `192.0.2.21/32` and `2001:db8::21/128` (bound to `DEFAULT`).
    *   **Post-Flap ARP/ND Deadlock Prevention on `LAG_2`**: Because
        `openconfig-if-sdn-ext.yang` Rule 3 suppresses L3 TX (including ICMPv6
        NS and ARP requests) on unviable interfaces, configure ATE `LAG_2` with
        deterministic MAC `02:00:00:00:00:02` and configure static IPv4 ARP
        (`192.0.2.6` → `02:00:00:00:00:02`) and static IPv6 ND (`2001:db8::6` →
        `02:00:00:00:00:02`) on DUT `Port-Channel2.0`
        (`.../ipv4|ipv6/neighbors/neighbor/config/{ip,link-layer-address}`) — or
        equivalently set gRIBI NextHop `mac-address` (`02:00:00:00:00:02`) with
        `interface-ref` (`Port-Channel2`, subinterface `0`). This guarantees
        `NH#1`/`NH#3` remain L2-resolved after `Port-Channel2` flaps while
        unviable (preventing a false pass from unresolved ARP/ND). For reverse
        flows (`ipv4_rev_lag2`, `ipv6_rev_lag2`), pin the OTG Ethernet
        destination MAC to DUT `Port-Channel2`'s MAC learned during Step 1
        baseline `WaitForARP` so reverse ingress traffic does not stall on ATE
        ARP/ND re-resolution after `LAG_2` flaps.
*   **IS-IS (`DEFAULT` NI, Level 2, `WIDE_METRIC`, `POINT_TO_POINT`)**:
    *   DUT NET `49.0001.1920.0000.2001.00` (`.../isis/global/config/net`); ATE
        NETs `49.0001.1920.0000.2002.00` (`LAG_1`), `...2003.00` (`LAG_2`),
        `...2004.00` (`LAG_3`); equal Level-2 metric `10` on `Port-Channel2` and
        `Port-Channel3` (`.../afi-safi/af/config/metric=10`) for `IPV4_UNICAST`
        and `IPV6_UNICAST`.
    *   `pfx1` (`ATE LAG_1`): `198.51.100.0/24` and `2001:db8:100::/64`.
    *   `pfx2` (`ATE LAG_2` & `ATE LAG_3`, 100 IPv4 + 100 IPv6):
        `203.0.113.0/24`, `198.19.0.0/24`–`198.19.98.0/24`, and
        `2001:db8:200:0::/64`–`2001:db8:200:63::/64`.
*   **iBGP (`DEFAULT` NI, ASN `64501`, accept-all policy, `LAG_2` & `LAG_3` only)**:
    *   4 neighbors (`.../bgp/global/config/as=64501`, `peer-as=64501`) over
        `LAG_2` (`192.0.2.6`, `2001:db8::6`) and `LAG_3` (`192.0.2.10`,
        `2001:db8::a`) for `IPV4_UNICAST` and `IPV6_UNICAST` (no BGP peer on
        `LAG_1`).
    *   `pfx3` (`ATE LAG_2` & `ATE LAG_3`, 100 IPv4 + 100 IPv6, NH
        `203.0.113.1` / `2001:db8:200:0::1` resolving recursively over IS-IS
        ECMP `pfx2`): `198.18.0.0/24`–`198.18.99.0/24` and
        `2001:db8:300:0::/64`–`2001:db8:300:63::/64`. Because BGP
        `maximum-paths` defaults to `1` for identical routes, verify
        `prefixes/received == 100` per neighbor, `sum(prefixes/installed) >=
        100` across `LAG_2` and `LAG_3`, and AFT ECMP resolution over `LAG_2`
        and `LAG_3`.
*   **gRIBI (`DEFAULT` NI, Election ID `1`, `SINGLE_PRIMARY`, `PRESERVE`,
    `RIB_AND_FIB_ACK`)**:
    *   NextHops: `NH#1` (`Port-Channel2`, subinterface `0`, `192.0.2.6`),
        `NH#2` (`Port-Channel3`, subinterface `0`, `192.0.2.10`), `NH#3`
        (`Port-Channel2`, subinterface `0`, `2001:db8::6`), `NH#4`
        (`Port-Channel3`, subinterface `0`, `2001:db8::a`). (If static ARP/ND is
        not used on `Port-Channel2.0`, set `mac-address=02:00:00:00:00:02` on
        `NH#1` and `NH#3`.)
    *   20 NHGs (10 prefixes/NHG, split by weight class):
        *   `1:1` ECMP NHGs: IPv4 `NHG#10`–`NHG#14` (`NH#1`+`NH#2`, weight
            `1:1`) and IPv6 `NHG#20`–`NHG#24` (`NH#3`+`NH#4`, weight `1:1`).
        *   `2:1` WCMP NHGs favoring `LAG_2`: IPv4 `NHG#15`–`NHG#19`
            (`NH#1`+`NH#2`, weight `2:1`) and IPv6 `NHG#25`–`NHG#29`
            (`NH#3`+`NH#4`, weight `2:1`).
    *   `pfx4` (100 IPv4 + 100 IPv6):
        *   `1:1` ECMP range (50 IPv4 + 50 IPv6):
            `198.18.100.0/24`–`198.18.149.0/24` and
            `2001:db8:400:0::/64`–`2001:db8:400:31::/64`.
        *   `2:1` WCMP range (50 IPv4 + 50 IPv6):
            `198.18.150.0/24`–`198.18.199.0/24` and
            `2001:db8:400:32::/64`–`2001:db8:400:63::/64`.
*   **OTG Traffic Profile (10 Flows, `512`-Byte UDP `src 10000-10999`, `dst
    20000-20999`)**:
    *   Complete `WaitForARP` (IPv4 & IPv6) during baseline setup before
        starting traffic and record DUT `Port-Channel2`'s MAC for the reverse
        flows. Configure the 8 forward flows with physical `RxNames`
        (`ATE port-2`, `ATE port-3`, `ATE port-4`) and `rx_name` tagged flow
        metrics (or compare OTG port `in-frames` minus `lacp-in-pkts`) so
        per-port routed L3 Rx checks exclude L2 LACP PDUs and isolate
        individual LAG member ports. Offer `10%` of a single member link's line
        rate across the 8 forward flows combined and `10%` across the 2 reverse
        flows combined. Sustain a `10`–`30s` dwell window with `TxFrames >=
        10,000` per flow; whenever a check stops/drains all 10 OTG flows for
        exact `(Tx - Rx) / Tx * 100` verification, explicitly restart all 10
        flows before the next transition snapshot or active-traffic check.

| Flow Name | Direction | Source IP Range | Destination IP Range | Min 5-Tuples |
| :--- | :--- | :--- | :--- | :--- |
| `ipv4_isis_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `198.51.100.1`–`.254` | `203.0.113.1`, `198.19.0.1`–`.98.1` | `4,096` |
| `ipv6_isis_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `2001:db8:100::1`–`::ff` | `2001:db8:200:0::1`–`:63::1` | `4,096` |
| `ipv4_bgp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `198.51.100.1`–`.254` | `198.18.0.1`–`198.18.99.1` | `4,096` |
| `ipv6_bgp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `2001:db8:100::1`–`::ff` | `2001:db8:300:0::1`–`:63::1` | `4,096` |
| `ipv4_gribi_ecmp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` (`1:1`) | `198.51.100.1`–`.254` | `198.18.100.1`–`198.18.149.1` | `4,096` |
| `ipv6_gribi_ecmp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` (`1:1`) | `2001:db8:100::1`–`::ff` | `2001:db8:400:0::1`–`:31::1` | `4,096` |
| `ipv4_gribi_wcmp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` (`2:1`) | `198.51.100.1`–`.254` | `198.18.150.1`–`198.18.199.1` | `4,096` |
| `ipv6_gribi_wcmp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` (`2:1`) | `2001:db8:100::1`–`::ff` | `2001:db8:400:32::1`–`:63::1` | `4,096` |
| `ipv4_rev_lag2` | `ATE LAG_2` → `ATE LAG_1` | `203.0.113.1`–`.254` | `198.51.100.1`–`.254` | `1,000` |
| `ipv6_rev_lag2` | `ATE LAG_2` → `ATE LAG_1` | `2001:db8:200:0::1`–`::ff` | `2001:db8:100::1`–`::ff` | `1,000` |

#### Shared Verification Checklists (Referenced Below)

*   **Check V1a (L2 + gRIBI Convergence While `LAG_2` Unviable via
    `gNMI.Subscribe` `Await`)**: On `LAG_2` (`Port-Channel2` and active
    members), `/interfaces/interface/state/oper-status=UP`, `admin-status=UP`,
    LACP `activity=ACTIVE`, `aggregatable/collecting/distributing=true`,
    `synchronization=IN_SYNC`, non-empty `system-id`/`partner-id`, and
    `lag-speed == 0`; per `openconfig-if-sdn-ext.yang` rules 2, 3, and 5, IS-IS
    on `LAG_2` is `INIT`/`DOWN`/absent and iBGP on `LAG_2` is not `ESTABLISHED`
    (`prefixes/installed == 0` or absent), while viable `LAG_3` maintains IS-IS
    `UP` and iBGP `ESTABLISHED` (`prefixes/received == 100` and
    `prefixes/installed == 100` for IPv4 & IPv6); `gRIBI.Get` and gNMI AFT
    (resolving route `.../afts/.../next-hop-group` to
    `.../afts/next-hop-groups/next-hop-group/state/{id,programmed-id}`,
    `.../weight`, and `.../afts/next-hops/next-hop/state/ip-address`, with
    `.../interface-ref/state/interface` optional where populated) match
    programmed ECMP/WCMP NHGs.
*   **Check V1b (Full L2 + L3 Convergence While Viable via `gNMI.Subscribe`
    `Await`)**: On specified LAG(s),
    `/interfaces/interface/state/oper-status=UP`, `admin-status=UP`, LACP
    `activity=ACTIVE`, `aggregatable/collecting/distributing=true`,
    `synchronization=IN_SYNC`, non-empty `system-id`/`partner-id`,
    `lag-speed > 0`, and IS-IS `adjacency-state=UP`; on iBGP peer LAG(s)
    (`LAG_2` and `LAG_3` only — not peerless `LAG_1`), iBGP
    `session-state=ESTABLISHED`, `prefixes/received == 100` per peer for IPv4 &
    IPv6, `sum(prefixes/installed) >= 100` across active iBGP peers, and AFT
    `pfx3` entries resolve over IS-IS `pfx2`; `gRIBI.Get` & gNMI AFT (via route
    `next-hop-group` / `programmed-id`, `weight`, and `ip-address`, with
    `interface-ref` optional) match programmed NHGs.
*   **Check V2a (Forward Transition Window — Zero Blackhole & Egress
    Isolation)**: Evaluated against the **pre-transition** (pre-recovery /
    pre-expiry / pre-re-add) OTG counter snapshot for the **8 forward flows
    only**. After convergence, sustain a `10`–`30s` dwell window and confirm via
    gNMI counter `Watch` that `DUT port-4` `out-unicast-pkts` advances by `>=
    10,000` packets (and `TxFrames >= 10,000` per flow). Keep traffic running
    through `Check V2a` (allowing `< 0.01%` bounded live in-flight skew) when
    chained into `Check V2b` or another transition step, and perform a single
    `stop/drain` at the end of `Check V2b` to assert exact `0%` loss across the
    8 forward flows against the pre-transition snapshot (if `Check V2a` runs
    standalone with `stop/drain`, restart all 10 flows before the next step).
    Assert: (1) `0%` loss across all 8 forward flows; (2) `0` routed L3 forward
    frames received on `ATE port-2` and `ATE port-3`, and `100%` received on
    `ATE port-4`, measured via physical `RxNames` + `rx_name` tagged flow
    metrics (or OTG port `in-frames` minus `lacp-in-pkts`, excluding L2 LACP
    PDUs); (3) `DUT port-2` and `DUT port-3` `out-unicast-pkts`/`out-octets`
    deltas `< 0.1%` of offered forward traffic, and `out-discards` delta `== 0`
    on viable `DUT port-4`.
*   **Check V2b (Post-Convergence Reverse Ingress Verification)**: With all 10
    flows running, take a **fresh OTG counter snapshot after `LAG_2` LACP
    reaches `UP`/`IN_SYNC`** on both `DUT port-2` and `DUT port-3` (excluding
    drops while ports were down or converging), sustain a `10`–`30s` dwell
    window gated via gNMI counter `Watch` until `DUT port-2` and `DUT port-3`
    `in-unicast-pkts` advance and `TxFrames >= 10,000` on both `ipv4_rev_lag2`
    and `ipv6_rev_lag2`, then **stop/drain** all 10 flows and assert exact `0%`
    steady-state loss on `ipv4_rev_lag2` and `ipv6_rev_lag2` (plus exact `0%`
    forward loss when chained from `Check V2a`) with `in-unicast-pkts` /
    `in-octets` advancing ~`50:50` (`±10%`) across both `DUT port-2` and
    `DUT port-3`. Restart all 10 OTG flows before the next transition step.
*   **Check V3 (Viable ECMP/WCMP Distribution)**: With traffic running, take a
    post-convergence OTG snapshot, dwell `10`–`30s` (`TxFrames >= 10,000` per
    flow), **stop/drain**, and assert `0%` loss across all 10 flows. Measure
    egress load-sharing ratios **per traffic class** using physical `RxNames` +
    `rx_name` tagged flow metrics (or isolated per-class traffic windows):
    ~`50:50` (`±5%`) across `LAG_2` and `LAG_3` for IS-IS
    (`ipv4/ipv6_isis_fwd`), iBGP (`ipv4/ipv6_bgp_fwd`), and `1:1` gRIBI
    (`ipv4/ipv6_gribi_ecmp_fwd`), and ~`66.7:33.3` (`±5%`) for `2:1` gRIBI
    (`ipv4/ipv6_gribi_wcmp_fwd`), with `LAG_2` egress balanced ~`50:50` (`±10%`)
    across active viable member(s).
    Restart all 10 OTG flows after `Check V3` before any subsequent step.

### RT-5.7.3.1: LAG Member Port Flap Recovery While Retaining forwarding-viable=FALSE

Leaves `LAG_2` UP with all members `forwarding-viable=false` as the entry state
for `RT-5.7.3.2`.

*   **Step 1 - Baseline**: Run **Check V1b** (L2/LACP and IS-IS on `LAG_1..3`;
    iBGP on `LAG_2..3`; gRIBI/AFT ECMP/WCMP across `LAG_2..3`;
    `forwarding-viable=true`, `DUT port-2..3` `ethernet/state/aggregate-id ==
    Port-Channel2`, `Port-Channel2` `lag-speed == 2 × port-speed`). Complete
    `WaitForARP`, pin `ipv4_rev_lag2`/`ipv6_rev_lag2` destination MAC to DUT
    `Port-Channel2`'s MAC, start all 10 OTG flows, verify **Check V3**, and
    restart all 10 flows.
*   **Step 2 - Flap `LAG_2` Members Down**: With all 10 flows running, set OTG
    link state `DOWN` on `ATE port-2` and `ATE port-3` (with deferred
    restoration to `UP`). `Await` `oper-status=DOWN` on `DUT port-2` and
    `DUT port-3`, `oper-status` in `{DOWN, LOWER_LAYER_DOWN}` on
    `Port-Channel2`, IS-IS down, and `LAG_2` BGP `prefixes/installed == 0` or
    absent (while `LAG_3` stays `UP` / `100` prefixes received and installed).
    Take a fresh post-convergence OTG counter snapshot (delta), dwell
    `10`–`30s`, and verify `100%` forward egress on `LAG_3` with `0%`
    steady-state loss (keeping traffic running into Steps 3–4).
*   **Step 3 - Set `forwarding-viable=false` While Down**: Push a targeted
    `gNMI.Set` (`UPDATE`/`REPLACE`) setting only
    `/interfaces/interface[name=Port-2]/config/forwarding-viable=false` and
    `/interfaces/interface[name=Port-3]/config/forwarding-viable=false` (do not
    send a partial `Port-Channel2` container via `UNION_REPLACE`, which could
    overwrite subinterfaces/IP config). `Await` `state/forwarding-viable ==
    false` and `ethernet/state/aggregate-id == Port-Channel2` on
    `DUT port-2..3`.
*   **Step 4 - Recover Links & Validate Zero Blackhole**: Snapshot OTG forward
    counters with continuous traffic running, then set `ATE port-2` and
    `ATE port-3` link state `UP`. Run **Check V1a** on `LAG_2` (asserting
    `state/forwarding-viable == false` on `DUT port-2..3`, LACP `IN_SYNC`,
    `lag-speed == 0`, and IS-IS/iBGP down on `LAG_2`), verify **Check V2a**
    against the pre-recovery snapshot (keeping traffic running), then take a
    fresh post-convergence snapshot and verify **Check V2b** (single
    `stop/drain` verifying exact `0%` forward and reverse loss; fail on any
    forward loss, egress leakage, reverse ingress drop, or L2/LACP failure).

### RT-5.7.3.2: Dynamically Adding an UP All-Unviable LAG to gRIBI ECMP/WCMP NHGs & Stepwise Restore

Builds on `RT-5.7.3.1` (`LAG_2` UP, all members `forwarding-viable=false`,
IS-IS/iBGP down on `LAG_2`).

*   **Step 1 - Remove `LAG_2` from Active gRIBI ECMP/WCMP NHGs**: Restart all
    10 OTG flows and update all 20 gRIBI NHGs (`NHG#10`–`NHG#29`) via
    `gRIBI.Modify` to reference only `NH#2`/`NH#4` (`Port-Channel3`). `Await`
    `FIB_PROGRAMMED` and gRIBI/AFT resolving solely via `Port-Channel3`. Take a
    post-convergence OTG snapshot, dwell `10`–`30s`, and verify `100%` forward
    egress on `LAG_3` (`0%` loss), keeping flows running into Step 2.
*   **Step 2 - Re-Add UP All-Unviable `LAG_2` to gRIBI ECMP/WCMP NHGs**:
    Snapshot OTG forward counters with continuous traffic running and re-add
    `NH#1`/`NH#3` (`Port-Channel2`, `1:1` on `NHG#10..14`/`NHG#20..24` and
    `2:1` on `NHG#15..19`/`NHG#25..29`) via `gRIBI.Modify`. `Await`
    `FIB_PROGRAMMED`, run **Check V1a** on `LAG_2`, verify **Check V2a** against
    the pre-re-add snapshot, and chain into **Check V2b** (single `stop/drain`).
*   **Step 3 - Stepwise Viability Restore (Re-Enabling L3 Protocols & ECMP)**:
    *   Restart all 10 OTG flows, push a targeted `gNMI.Set` (`UPDATE`/
        `REPLACE`) setting `DUT port-2` `forwarding-viable=true` (`DUT port-3`
        stays `false`), `Await` **Check V1b** on `LAG_2` (`lag-speed == 1 ×
        port-speed`, IS-IS `UP`, iBGP `ESTABLISHED` with `prefixes/received ==
        100` on `LAG_2` and `sum(prefixes/installed) >= 100` across `LAG_2..3`),
        verify `0` routed L3 egress frames on `ATE port-3` via physical
        `RxNames` + `rx_name` tagged flow metrics (or `ATE port-3` `in-frames`
        minus `lacp-in-pkts`), and verify **Check V3** across `DUT port-2` and
        `LAG_3`.
    *   Restart all 10 OTG flows, push a targeted `gNMI.Set` (`UPDATE`/
        `REPLACE`) setting `DUT port-3` `forwarding-viable=true`, `Await`
        `state/forwarding-viable == true` on `DUT port-2..3` and `lag-speed ==
        2 × port-speed`, and verify **Check V3**.

### RT-5.7.3.3: Negative Test - Total ECMP Viability Loss (`LAG_2` and `LAG_3` Unviable)

Builds from `RT-5.7.3.2`.

*   **Step 1**: Push targeted `gNMI.Set` setting `forwarding-viable=false` on
    `DUT port-2`, `DUT port-3`, and `DUT port-4`; `Await`
    `state/forwarding-viable == false` on all three and `lag-speed == 0` on
    `Port-Channel2` and `Port-Channel3`.
*   **Step 2**: Restart all 10 OTG flows (stopped after `RT-5.7.3.2`
    **Check V3**), take a fresh post-Step-1 OTG delta snapshot, and confirm
    L2/LACP (`oper-status=UP`, `IN_SYNC`, `collecting=true`,
    `distributing=true`) stays UP and gRIBI NHGs remain programmed while IS-IS
    (`INIT`/`DOWN`/absent) and iBGP (`!= ESTABLISHED`, `prefixes/installed == 0`
    or absent) go down on both unviable `LAG_2` and `LAG_3` (per
    `openconfig-if-sdn-ext.yang`), `0` routed L3 forward frames arrive on
    `ATE port-2..4` via physical `RxNames` + `rx_name` tagged flow metrics (or
    `in-frames` minus `lacp-in-pkts`, `100%` forward drop, zero egress leakage),
    and **Check V2b** passes (`0%` loss on `ipv4_rev_lag2`/`ipv6_rev_lag2`).
*   **Step 3**: Restore `DUT port-4` (`LAG_3`) `forwarding-viable=true` (keeping
    `LAG_2` unviable), `Await` **Check V1b** on `LAG_3` and **Check V1a** on
    `LAG_2`, restart all 10 OTG flows, take a fresh post-restore OTG snapshot,
    and verify **Check V2a** chained into **Check V2b**.

### RT-5.7.3.4: Negative Test - Staggered Single-Member Recovery into an Unviable LAG

Builds from `RT-5.7.3.3` (`LAG_2` unviable, `LAG_3` viable).

*   **Step 1**: Restart all 10 OTG flows, set `ATE port-2` and `ATE port-3` link
    state `DOWN` (with deferred restore), and `Await` `oper-status=DOWN` on
    `DUT port-2` and `DUT port-3`, and `oper-status` in
    `{DOWN, LOWER_LAYER_DOWN}` on `Port-Channel2`.
*   **Step 2**: Snapshot OTG forward counters with traffic running, bring only
    `ATE port-2` `UP`, `Await` **Check V1a** on `DUT port-2`/`Port-Channel2`
    (`lag-speed == 0`, LACP `IN_SYNC`, IS-IS/iBGP down on `LAG_2`), and verify
    **Check V2a** (keeping traffic running into Step 3).
*   **Step 3**: Snapshot OTG forward counters with traffic running, bring
    `ATE port-3` `UP` (member-join into already-UP unviable LAG), `Await`
    `DUT port-3` `oper-status=UP` & LACP `IN_SYNC`/`collecting`/`distributing`
    (**Check V1a** on both members), verify **Check V2a**, then take a fresh
    post-convergence snapshot and verify **Check V2b** (single `stop/drain`).

### RT-5.7.3.5: Negative Test - Hold-Time Dampening Window (`hold-time up`) With Unviable Members

Builds from `RT-5.7.3.4`.

*   **Step 1**: Restart all 10 OTG flows, set `forwarding-viable=true` and
    `hold-time/config/up=20000` (`20s`, within `15`-`30s`) on `DUT port-2..3`;
    `Await` **Check V1b** on `LAG_2` and `hold-time/state/up == 20000`, verify
    **Check V3**, and restart all 10 flows.
*   **Step 2**: Flap `ATE port-2..3` `DOWN` (`Await` `oper-status=DOWN` on
    `DUT port-2..3` and `{DOWN, LOWER_LAYER_DOWN}` on `Port-Channel2`) then
    immediately `UP`. While `DUT port-2..3` remain held `DOWN` during the
    `20000` ms dampening window, push a targeted `gNMI.Set` setting
    `forwarding-viable=false` on both and `Await` `state/forwarding-viable ==
    false`.
*   **Step 3**: Snapshot OTG forward counters with traffic running before timer
    expiry; `Await` **Check V1a** on `LAG_2` (`lag-speed == 0`) upon hold-timer
    expiry and verify **Check V2a** against the pre-expiry snapshot, then take a
    fresh post-convergence snapshot and verify **Check V2b** (single
    `stop/drain`). Reset `hold-time/config/up=0` on `DUT port-2..3` (`Await`
    `state/up == 0`).

### RT-5.7.3.6: Negative Test - DUT Admin-Down Flap (`enabled=false` → `true`) Preserving Unviable State

Builds from `RT-5.7.3.5` (`LAG_2` unviable, `LAG_3` viable).

*   **Step 1**: Restart all 10 OTG flows, set
    `/interfaces/interface/config/enabled=false` on `DUT port-2` and
    `DUT port-3`; `Await` `state/enabled=false`, `admin-status=DOWN`,
    `oper-status=DOWN` on `DUT port-2..3`, and `oper-status` in
    `{DOWN, LOWER_LAYER_DOWN}` on `Port-Channel2`.
*   **Step 2**: Snapshot OTG forward counters with traffic running, set
    `enabled=true` on `DUT port-2..3` (without changing `forwarding-viable`),
    `Await` **Check V1a** on `LAG_2` with `state/forwarding-viable == false`
    (not reset by admin toggle) and `lag-speed == 0`, verify **Check V2a**
    against the pre-enable snapshot, then take a fresh post-convergence snapshot
    and verify **Check V2b** (single `stop/drain`).

### RT-5.7.3.7: Negative Test - Idempotent `forwarding-viable=false` Re-Push & Final Restore

Builds from `RT-5.7.3.6`.

*   **Step 1**: Restart all 10 OTG flows, snapshot OTG counters, and re-push
    `forwarding-viable=false` on already-unviable `DUT port-2..3` via targeted
    `gNMI.Set`. Verify zero RPC errors, LACP on `LAG_2` and IS-IS/iBGP on
    `LAG_3` stay continuously up without flapping (**Check V1a**), and verify
    **Check V2a** chained into **Check V2b** (single `stop/drain`).
*   **Step 2**: Restart all 10 OTG flows, restore `forwarding-viable=true` on
    `DUT port-2..3`, `Await` **Check V1b** on `LAG_2` (`lag-speed == 2 ×
    port-speed`), and verify **Check V3**.

### Cleanup

*   Stop all 10 OTG flows and protocols, then flush all gRIBI entries via
    `gRIBI.Flush` **before** tearing down DUT interfaces/protocols. Ensure via
    `t.Cleanup()`/`defer` that all ATE ports are `UP`, all DUT interfaces
    (`DUT port-1..4`, `Port-Channel1..3`) have `enabled=true`,
    `forwarding-viable=true`, and `hold-time` `up=0`/`down=0`, and all test
    configs are reverted to baseline.

## Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "Port-Channel2",
        "config": {
          "name": "Port-Channel2",
          "type": "iana-if-type:ieee8023adLag",
          "enabled": true
        },
        "aggregation": {
          "config": {
            "lag-type": "LACP",
            "min-links": 1
          }
        },
        "subinterfaces": {
          "subinterface": [
            {
              "index": 0,
              "config": {
                "index": 0
              },
              "ipv4": {
                "config": {
                  "enabled": true
                },
                "addresses": {
                  "address": [
                    {
                      "ip": "192.0.2.5",
                      "config": {
                        "ip": "192.0.2.5",
                        "prefix-length": 30
                      }
                    }
                  ]
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "ip": "192.0.2.6",
                      "config": {
                        "ip": "192.0.2.6",
                        "link-layer-address": "02:00:00:00:00:02"
                      }
                    }
                  ]
                }
              },
              "ipv6": {
                "config": {
                  "enabled": true
                },
                "addresses": {
                  "address": [
                    {
                      "ip": "2001:db8::5",
                      "config": {
                        "ip": "2001:db8::5",
                        "prefix-length": 126
                      }
                    }
                  ]
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "ip": "2001:db8::6",
                      "config": {
                        "ip": "2001:db8::6",
                        "link-layer-address": "02:00:00:00:00:02"
                      }
                    }
                  ]
                }
              }
            }
          ]
        }
      },
      {
        "name": "Port-2",
        "config": {
          "name": "Port-2",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true,
          "forwarding-viable": true
        },
        "hold-time": {
          "config": {
            "up": 0,
            "down": 0
          }
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        }
      },
      {
        "name": "Port-3",
        "config": {
          "name": "Port-3",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true,
          "forwarding-viable": false
        },
        "hold-time": {
          "config": {
            "up": 0,
            "down": 0
          }
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        }
      }
    ]
  },
  "lacp": {
    "config": {
      "system-priority": 1
    },
    "interfaces": {
      "interface": [
        {
          "name": "Port-Channel2",
          "config": {
            "name": "Port-Channel2",
            "lacp-mode": "ACTIVE",
            "interval": "FAST",
            "system-id-mac": "00:00:00:00:00:02",
            "system-priority": 1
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
          "name": "DEFAULT",
          "type": "DEFAULT_INSTANCE"
        },
        "interfaces": {
          "interface": [
            {
              "id": "Port-Channel2.0",
              "config": {
                "id": "Port-Channel2.0",
                "interface": "Port-Channel2",
                "subinterface": 0
              }
            }
          ]
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "ISIS",
              "name": "ISIS",
              "config": {
                "identifier": "ISIS",
                "name": "ISIS"
              },
              "isis": {
                "global": {
                  "config": {
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ],
                    "level-capability": "LEVEL_2"
                  },
                  "afi-safi": {
                    "af": [
                      {
                        "afi-name": "IPV4",
                        "safi-name": "UNICAST",
                        "config": {
                          "afi-name": "IPV4",
                          "safi-name": "UNICAST",
                          "enabled": true
                        }
                      },
                      {
                        "afi-name": "IPV6",
                        "safi-name": "UNICAST",
                        "config": {
                          "afi-name": "IPV6",
                          "safi-name": "UNICAST",
                          "enabled": true
                        }
                      }
                    ]
                  }
                },
                "levels": {
                  "level": [
                    {
                      "level-number": 2,
                      "config": {
                        "level-number": 2,
                        "metric-style": "WIDE_METRIC"
                      }
                    }
                  ]
                },
                "interfaces": {
                  "interface": [
                    {
                      "interface-id": "Port-Channel2",
                      "config": {
                        "interface-id": "Port-Channel2",
                        "enabled": true,
                        "circuit-type": "POINT_TO_POINT"
                      },
                      "levels": {
                        "level": [
                          {
                            "level-number": 2,
                            "config": {
                              "level-number": 2,
                              "enabled": true
                            },
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "IPV4",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV4",
                                    "safi-name": "UNICAST",
                                    "enabled": true,
                                    "metric": 10
                                  }
                                },
                                {
                                  "afi-name": "IPV6",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV6",
                                    "safi-name": "UNICAST",
                                    "enabled": true,
                                    "metric": 10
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
            },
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
                    "as": 64501,
                    "router-id": "192.0.2.21"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "neighbor-address": "192.0.2.6",
                      "config": {
                        "neighbor-address": "192.0.2.6",
                        "peer-as": 64501
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV4_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV4_UNICAST",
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
                        "peer-as": 64501
                      },
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV6_UNICAST",
                            "config": {
                              "afi-safi-name": "IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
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

The below yaml defines the OC paths and RPC intended to be covered by this test.

```yaml
paths:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/aggregation/state/lag-speed:
  ## Config forwarding Viable to True/false
  /interfaces/interface/config/forwarding-viable:
  ## Define Lag type
  /interfaces/interface/aggregation/config/lag-type:
  ## Configure LACP
  /lacp/config/system-priority:
  /lacp/interfaces/interface/config/name:
  /lacp/interfaces/interface/config/lacp-mode:
  /lacp/interfaces/interface/config/interval:
  /lacp/interfaces/interface/config/system-id-mac:
  /lacp/interfaces/interface/config/system-priority:
  ## Additional RT-5.7.3 config, telemetry, LACP, protocol, and AFT coverage
  /interfaces/interface/aggregation/config/min-links:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/state/aggregate-id:
  /interfaces/interface/ethernet/state/port-speed:
  /interfaces/interface/hold-time/config/down:
  /interfaces/interface/hold-time/config/up:
  /interfaces/interface/hold-time/state/down:
  /interfaces/interface/hold-time/state/up:
  /interfaces/interface/state/admin-status:
  /interfaces/interface/state/counters/in-octets:
  /interfaces/interface/state/counters/in-unicast-pkts:
  /interfaces/interface/state/counters/out-discards:
  /interfaces/interface/state/counters/out-octets:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/state/enabled:
  /interfaces/interface/state/forwarding-viable:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/config/link-layer-address:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/neighbors/neighbor/config/link-layer-address:
  /lacp/interfaces/interface/members/member/state/activity:
  /lacp/interfaces/interface/members/member/state/aggregatable:
  /lacp/interfaces/interface/members/member/state/collecting:
  /lacp/interfaces/interface/members/member/state/distributing:
  /lacp/interfaces/interface/members/member/state/partner-id:
  /lacp/interfaces/interface/members/member/state/synchronization:
  /lacp/interfaces/interface/members/member/state/system-id:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/programmed-id:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/subinterface:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/state/prefixes/installed:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/state/prefixes/received:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/metric:


rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true

  gribi:
    gRIBI.Flush:
    gRIBI.Get:
    gRIBI.Modify:

```

## Required DUT platform

*   vRX if the vendor implementation supports gRIBI `RIB_AND_FIB_ACK`
    (`FIB_PROGRAMMED`) and `forwarding-viable` forwarding simulation, otherwise
    FFF.


