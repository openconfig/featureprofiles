# RT-5.7: Aggregate Not Viable All
[TODO: test automation/coding; issue https://github.com/openconfig/featureprofiles/issues/1655]
## Summary

Test forwarding-viable with LAG and routing

Ensure that when --all LAG member-- become set with forwarding-viable == FALSE

-   forwarding-viable=false impact --only-- transmit traffic on all member port
-   All member ports set with forwarding-viable=false can receive all type of traffic \
    and forward it normally (same as with forwarding-viable=true)
-   ISIS adjacency is established on LAG port w/ all member set to forwarding-viable \
    == FALSE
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
-   Ensure that the ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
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
-   Ensure that the ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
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
-   Ensure that the ISIS adjacency is UP on DUT LAG_2 and ATE LAG_2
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
and `gRIBI.Get` (zero static sleeps).

### Test Environment and Concrete Addressing for RT-5.7.3

Using `TESTBED_DUT_ATE_4LINKS` (`topologies/atedut_4.testbed`):

| Logical LAG | OC Interface | Member Links (DUT ↔ ATE) | DUT IPv4 / IPv6 (Subint `0`) | ATE IPv4 / IPv6 | LACP `system-id-mac` |
| :--- | :--- | :--- | :--- | :--- | :--- |
| `LAG_1` | `Port-Channel1` | `DUT port-1` ↔ `ATE port-1` | `192.0.2.1/30`, `2001:db8::1/126` | `192.0.2.2/30`, `2001:db8::2/126` | `00:00:00:00:00:01` |
| `LAG_2` | `Port-Channel2` | `DUT port-2` ↔ `ATE port-2`, `DUT port-3` ↔ `ATE port-3` | `192.0.2.5/30`, `2001:db8::5/126` | `192.0.2.6/30`, `2001:db8::6/126` | `00:00:00:00:00:02` |
| `LAG_3` | `Port-Channel3` | `DUT port-4` ↔ `ATE port-4` | `192.0.2.9/30`, `2001:db8::9/126` | `192.0.2.10/30`, `2001:db8::a/126` | `00:00:00:00:00:03` |

*   **Interfaces & LACP (`DEFAULT` NI, `DEFAULT_INSTANCE`)**:
    *   `Port-Channel1..3`: `type=iana-if-type:ieee8023adLag`, `enabled=true`,
        `lag-type=LACP`, `min-links=1`, LACP `system-priority=1`,
        `lacp-mode=ACTIVE`, `interval=FAST`; subinterface `0` dual-stack IPv4
        and IPv6 enabled (`.../subinterface/config/index=0`,
        `.../ipv4|ipv6/config/enabled=true`) and bound to `DEFAULT`.
    *   `DUT port-1..4`: `type=iana-if-type:ethernetCsmacd`, `enabled=true`,
        `forwarding-viable=true`, `aggregate-id` per table, baseline
        `/interfaces/interface/hold-time/config/up=0` and `.../config/down=0`.
    *   `Loopback0`: `192.0.2.21/32` and `2001:db8::21/128` (bound to `DEFAULT`).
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
*   **iBGP (`DEFAULT` NI, ASN `64501`, accept-all policy)**:
    *   4 neighbors (`.../bgp/global/config/as=64501`, `peer-as=64501`) over
        `LAG_2` (`192.0.2.6`, `2001:db8::6`) and `LAG_3` (`192.0.2.10`,
        `2001:db8::a`) for `IPV4_UNICAST` and `IPV6_UNICAST`.
    *   `pfx3` (`ATE LAG_2` & `ATE LAG_3`, 100 IPv4 + 100 IPv6, NH
        `203.0.113.1` / `2001:db8:200:0::1` resolving over IS-IS `pfx2`):
        `198.18.0.0/24`–`198.18.99.0/24` and
        `2001:db8:300:0::/64`–`2001:db8:300:63::/64`.
*   **gRIBI (`DEFAULT` NI, Election ID `1`, `PRESERVE`, `FIB_ACK`)**:
    *   NextHops: `NH#1` (`Port-Channel2`, `192.0.2.6`), `NH#2`
        (`Port-Channel3`, `192.0.2.10`), `NH#3` (`Port-Channel2`,
        `2001:db8::6`), `NH#4` (`Port-Channel3`, `2001:db8::a`).
    *   20 NHGs: IPv4 `NHG#10`–`NHG#19` (`NH#1`+`NH#2`) and IPv6
        `NHG#20`–`NHG#29` (`NH#3`+`NH#4`), with even NHGs weighted `1:1` and odd
        NHGs weighted `2:1` favoring `LAG_2`.
    *   `pfx4` (100 IPv4 + 100 IPv6, 10 prefixes/NHG):
        `198.18.100.0/24`–`198.18.199.0/24` and
        `2001:db8:400:0::/64`–`2001:db8:400:63::/64`.
*   **OTG Traffic Profile (8 Flows, `512`-Byte UDP `src 10000-10999`, `dst
    20000-20999`)**:
    *   Complete `WaitForARP` (IPv4 & IPv6) before starting traffic. Offer `10%`
        of a single member link's line rate across the 6 forward flows combined
        and `10%` across the 2 reverse flows combined. Assert `TxFrames >=
        10,000` per flow before computing `(Tx - Rx) / Tx * 100`.

| Flow Name | Direction | Source IP Range | Destination IP Range | Min 5-Tuples |
| :--- | :--- | :--- | :--- | :--- |
| `ipv4_isis_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `198.51.100.1`–`.254` | `203.0.113.1`, `198.19.0.1`–`.98.1` | `4,096` |
| `ipv6_isis_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `2001:db8:100::1`–`::ff` | `2001:db8:200:0::1`–`:63::1` | `4,096` |
| `ipv4_bgp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `198.51.100.1`–`.254` | `198.18.0.1`–`198.18.99.1` | `4,096` |
| `ipv6_bgp_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `2001:db8:100::1`–`::ff` | `2001:db8:300:0::1`–`:63::1` | `4,096` |
| `ipv4_gribi_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `198.51.100.1`–`.254` | `198.18.100.1`–`198.18.199.1` | `4,096` |
| `ipv6_gribi_fwd` | `ATE LAG_1` → `LAG_2`/`LAG_3` | `2001:db8:100::1`–`::ff` | `2001:db8:400:0::1`–`:63::1` | `4,096` |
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
    (`prefixes/installed == 0`), while viable `LAG_3` maintains IS-IS `UP` and
    iBGP `ESTABLISHED` (`prefixes/installed == 100` for IPv4 & IPv6);
    `gRIBI.Get` and gNMI AFT (`.../afts/.../next-hop-group`, `.../weight`,
    `.../interface-ref/state/interface`) match programmed ECMP/WCMP NHGs.
*   **Check V1b (Full L2 + L3 Convergence While Viable via `gNMI.Subscribe`
    `Await`)**: `/interfaces/interface/state/oper-status=UP`, `admin-status=UP`,
    LACP `activity=ACTIVE`, `aggregatable/collecting/distributing=true`,
    `synchronization=IN_SYNC`, non-empty `system-id`/`partner-id`,
    `lag-speed > 0`; IS-IS `adjacency-state=UP`; iBGP
    `session-state=ESTABLISHED` and `prefixes/installed == 100`
    (`prefixes/received == 100`) for IPv4 & IPv6; `gRIBI.Get` & gNMI AFT match
    programmed NHGs.
*   **Check V2a (Forward Transition Window — Zero Blackhole & Egress
    Isolation)**: Evaluated against the **pre-transition** (pre-recovery /
    pre-expiry / pre-re-add) OTG snapshot for the **6 forward flows only**,
    gated via gNMI counter `Watch` until `DUT port-4` `out-unicast-pkts`
    advances by `>= 10,000` packets post-convergence (no static sleep). Assert:
    (1) `0%` loss across all 6 forward flows; (2) `0` routed forward frames
    received on `ATE port-2` and `ATE port-3`, and `100%` received on
    `ATE port-4`; (3) `DUT port-2` and `DUT port-3`
    `out-unicast-pkts`/`out-octets` deltas `< 0.1%` of offered forward traffic
    and `out-discards` delta `== 0` on `DUT port-2..4`.
*   **Check V2b (Post-Convergence Reverse Ingress Verification)**: Take a
    **fresh OTG counter snapshot after `LAG_2` LACP reaches `UP`/`IN_SYNC`** on
    both `DUT port-2` and `DUT port-3` (excluding drops while ports were down
    or converging), gate via gNMI counter `Watch` until `DUT port-2` and
    `DUT port-3` `in-unicast-pkts` advance, and assert `0%` steady-state loss on
    `ipv4_rev_lag2` and `ipv6_rev_lag2` with `in-unicast-pkts`/`in-octets`
    advancing ~`50:50` (`±10%`) across both `DUT port-2` and `DUT port-3`.
*   **Check V3 (Viable ECMP/WCMP Distribution)**: Take a post-convergence OTG
    snapshot and assert `0%` loss on all 8 flows, ~`50:50` (`±5%`) split across
    `LAG_2` and `LAG_3` for IS-IS, iBGP, and even `1:1` gRIBI NHGs, and
    ~`66.7:33.3` (`±5%`) for odd `2:1` gRIBI NHGs, with `LAG_2` traffic balanced
    across active viable member(s).

### RT-5.7.3.1: LAG Member Port Flap Recovery While Retaining forwarding-viable=FALSE

Leaves `LAG_2` UP with all members `forwarding-viable=false` as the entry state
for `RT-5.7.3.2`.

*   **Step 1 - Baseline**: Run **Check V1b** on `LAG_1..3` (`forwarding-viable`
    = `true`, `Port-Channel2` `aggregation/state/member` has `DUT port-2..3`,
    `lag-speed == 2 × port-speed`). Start all 8 OTG flows and verify
    **Check V3**.
*   **Step 2 - Flap `LAG_2` Members Down**: Set OTG link state `DOWN` on
    `ATE port-2` and `ATE port-3` (with deferred restoration to `UP`). `Await`
    `oper-status=DOWN` on `DUT port-2`, `DUT port-3`, `Port-Channel2`, IS-IS
    down, and `LAG_2` BGP `prefixes/installed == 0` (while `LAG_3` stays `UP` /
    `100` prefixes). Clear OTG counters and verify `100%` forward egress on
    `LAG_3` with `0%` steady-state loss.
*   **Step 3 - Set `forwarding-viable=false` While Down**: Push `gNMI.Set`
    (`UNION_REPLACE`) setting `/interfaces/interface/config/forwarding-viable` =
    `false` on `DUT port-2` and `DUT port-3`.

#### Canonical OC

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
            "lag-type": "LACP"
          }
        }
      },
      {
        "name": "Port-2",
        "config": {
          "name": "Port-2",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true,
          "forwarding-viable": false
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
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        }
      }
    ]
  }
}
```

    *   `Await` `state/forwarding-viable == false` and
        `ethernet/state/aggregate-id == Port-Channel2` on `DUT port-2..3`.
*   **Step 4 - Recover Links & Validate Zero Blackhole**: Snapshot OTG forward
    counters with continuous forward traffic running, then set `ATE port-2` and
    `ATE port-3` link state `UP`. Run **Check V1a** on `LAG_2` (asserting
    `state/forwarding-viable == false` on `DUT port-2..3`, LACP `IN_SYNC`,
    `lag-speed == 0`, and IS-IS/iBGP down on `LAG_2`), verify **Check V2a**
    against the pre-recovery snapshot, then take a fresh post-convergence
    snapshot and verify **Check V2b** (fail on any forward loss, egress leakage,
    reverse ingress drop, or L2/LACP failure).

### RT-5.7.3.2: Dynamically Adding an UP All-Unviable LAG to gRIBI ECMP/WCMP NHGs & Stepwise Restore

Builds on `RT-5.7.3.1` (`LAG_2` UP, all members `forwarding-viable=false`,
IS-IS/iBGP down on `LAG_2`).

*   **Step 1 - Remove `LAG_2` from Active gRIBI ECMP/WCMP NHGs**: Update all 20
    gRIBI NHGs (`NHG#10`–`NHG#29`) via `gRIBI.Modify` to reference only
    `NH#2`/`NH#4` (`Port-Channel3`). `Await` `FIB_ACK` and gRIBI/AFT resolving
    solely via `Port-Channel3`. Verify `100%` forward egress on `LAG_3` (`0%`
    loss).
*   **Step 2 - Re-Add UP All-Unviable `LAG_2` to gRIBI ECMP/WCMP NHGs**:
    Snapshot OTG forward counters and re-add `NH#1`/`NH#3` (`Port-Channel2`,
    `1:1` and `2:1` weights) to all 20 NHGs via `gRIBI.Modify`. `Await`
    `FIB_ACK`, run **Check V1a** on `LAG_2`, verify **Check V2a** against the
    pre-re-add snapshot, and verify **Check V2b**.
*   **Step 3 - Stepwise Viability Restore (Re-Enabling L3 Protocols & ECMP)**:
    *   Set `DUT port-2` `forwarding-viable=true` (`DUT port-3` stays `false`),
        `Await` **Check V1b** on `LAG_2` (`lag-speed == 1 × port-speed`, IS-IS
        `UP`, and iBGP `ESTABLISHED` with `100` prefixes re-established via
        viable `DUT port-2`), verify `0` routed egress frames on `ATE port-3`,
        and verify **Check V3** across `DUT port-2` and `LAG_3`.
    *   Set `DUT port-3` `forwarding-viable=true`.

#### Canonical OC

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
            "lag-type": "LACP"
          }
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
          "forwarding-viable": true
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        }
      }
    ]
  }
}
```

    *   `Await` `state/forwarding-viable == true` on `DUT port-2..3`, `lag-speed
        == 2 × port-speed`, and verify **Check V3**.

### RT-5.7.3.3: Negative Test - Total ECMP Viability Loss (`LAG_2` and `LAG_3` Unviable)

Builds from `RT-5.7.3.2`.

*   **Step 1**: Set `forwarding-viable=false` on `DUT port-2`, `DUT port-3`, and
    `DUT port-4`; `Await` `state/forwarding-viable == false` on all three and
    `lag-speed == 0` on `Port-Channel2` and `Port-Channel3`.
*   **Step 2**: Confirm L2/LACP (`oper-status=UP`, `IN_SYNC`, `collecting=true`,
    `distributing=true`) stays UP and gRIBI NHGs remain programmed while IS-IS
    (`INIT`/`DOWN`/absent) and iBGP (`!= ESTABLISHED`) go down on both unviable
    `LAG_2` and `LAG_3` (per `openconfig-if-sdn-ext.yang`), `0` routed forward
    frames arrive on `ATE port-2..4` (`100%` forward drop, zero egress leakage),
    and **Check V2b** passes (`0%` loss on `ipv4_rev_lag2`/`ipv6_rev_lag2`).
*   **Step 3**: Restore `DUT port-4` (`LAG_3`) `forwarding-viable=true` (keeping
    `LAG_2` unviable), `Await` **Check V1b** on `LAG_3` and **Check V1a** on
    `LAG_2`, take a post-restore OTG snapshot, and verify **Check V2a** and
    **Check V2b**.

### RT-5.7.3.4: Negative Test - Staggered Single-Member Recovery into an Unviable LAG

Builds from `RT-5.7.3.3` (`LAG_2` unviable, `LAG_3` viable).

*   **Step 1**: Set `ATE port-2` and `ATE port-3` link state `DOWN` (with
    deferred restore) and `Await` `oper-status=DOWN` on `DUT port-2`,
    `DUT port-3`, and `Port-Channel2`.
*   **Step 2**: Snapshot OTG forward counters, bring only `ATE port-2` `UP`,
    `Await` **Check V1a** on `DUT port-2`/`Port-Channel2` (`lag-speed == 0`,
    LACP `IN_SYNC`, IS-IS/iBGP down on `LAG_2`), and verify **Check V2a**.
*   **Step 3**: Snapshot OTG forward counters, bring `ATE port-3` `UP`
    (member-join into already-UP unviable LAG), `Await` `DUT port-3`
    `oper-status=UP` & LACP `IN_SYNC`/`collecting`/`distributing` (**Check V1a**
    on both members), verify **Check V2a**, then take a fresh post-convergence
    snapshot and verify **Check V2b**.

### RT-5.7.3.5: Negative Test - Hold-Time Dampening Window (`hold-time up`) With Unviable Members

Builds from `RT-5.7.3.4`.

*   **Step 1**: Set `forwarding-viable=true` and `hold-time/config/up=5000` on
    `DUT port-2..3`; `Await` **Check V1b** on `LAG_2` and
    `hold-time/state/up == 5000`, and verify **Check V3**.
*   **Step 2**: Flap `ATE port-2..3` `DOWN` (`Await` `oper-status=DOWN`) then
    immediately `UP`. While `DUT port-2..3` remain held `DOWN` during the
    `5000` ms dampening window, set `forwarding-viable=false` on both and
    `Await` `state/forwarding-viable == false`.
*   **Step 3**: Snapshot OTG forward counters before timer expiry; `Await`
    **Check V1a** on `LAG_2` (`lag-speed == 0`) upon hold-timer expiry and
    verify **Check V2a** against the pre-expiry snapshot, then take a fresh
    post-convergence snapshot and verify **Check V2b**. Reset
    `hold-time/config/up=0` on `DUT port-2..3` (`Await` `state/up == 0`).

### RT-5.7.3.6: Negative Test - DUT Admin-Down Flap (`enabled=false` → `true`) Preserving Unviable State

Builds from `RT-5.7.3.5` (`LAG_2` unviable, `LAG_3` viable).

*   **Step 1**: Set `/interfaces/interface/config/enabled=false` on `DUT port-2`
    and `DUT port-3`; `Await` `state/enabled=false`, `admin-status=DOWN`,
    `oper-status=DOWN` on `DUT port-2..3` and `Port-Channel2`.
*   **Step 2**: Snapshot OTG forward counters, set `enabled=true` on
    `DUT port-2..3` (without changing `forwarding-viable`), `Await`
    **Check V1a** on `LAG_2` with `state/forwarding-viable == false` (not reset
    by admin toggle) and `lag-speed == 0`, verify **Check V2a** against the
    pre-enable snapshot, then take a fresh post-convergence snapshot and verify
    **Check V2b**.

### RT-5.7.3.7: Negative Test - Idempotent `forwarding-viable=false` Re-Push & Final Restore

Builds from `RT-5.7.3.6`.

*   **Step 1**: Snapshot OTG counters and re-push `forwarding-viable=false` on
    already-unviable `DUT port-2..3` via `gNMI.Set`. Verify zero RPC errors,
    LACP on `LAG_2` and IS-IS/iBGP on `LAG_3` stay continuously up without
    flapping (**Check V1a**), and verify **Check V2a** and **Check V2b**.
*   **Step 2**: Restore `forwarding-viable=true` on `DUT port-2..3`, `Await`
    **Check V1b** on `LAG_2` (`lag-speed == 2 × port-speed`), and verify
    **Check V3**.

### Cleanup

*   Stop all 8 OTG flows and protocols. Ensure via `t.Cleanup()`/`defer` that
    all ATE ports are `UP`, all DUT interfaces (`DUT port-1..4`,
    `Port-Channel1..3`) have `enabled=true`, `forwarding-viable=true`, and
    `hold-time` `up=0`/`down=0`, all gRIBI entries are flushed via
    `gRIBI.Flush`, and all test configs are reverted to baseline.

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
  /interfaces/interface/aggregation/state/member:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/state/aggregate-id:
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
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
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
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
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
      union_replace: true
    gNMI.Subscribe:
      on_change: true

  gribi:
    gRIBI.Flush:
    gRIBI.Get:
    gRIBI.Modify:

```

## Required DUT platform

*   vRX if the vendor implementation supports gRIBI `FIB_ACK` and
    `forwarding-viable` forwarding simulation, otherwise FFF.


