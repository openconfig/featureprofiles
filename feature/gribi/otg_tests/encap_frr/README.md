# TE-16.2: encapsulation FRR scenarios

## Summary

Test FRR behaviors with encapsulation scenarios. Also verify uniform-mode IPv4
Time-To-Live (TTL) and IPv6 Hop Limit propagation (`T - 1`, across `50` and
`200`) during FRR re-encapsulation (`TE-16.2.8`), FRR decapsulation fallback
(`TE-16.2.9`), and transit pre-encapsulated FRR (`TE-16.2.10`).

## Testbed type

*   [`TESTBED_DUT_ATE_4LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Topology

-   ATE port-1 <------> port-1 DUT (bidirectional, always UP: test ingress,
    DEFAULT VRF IS-IS L2 + iBGP, and unencapsulated DEFAULT VRF fallback egress)
-   DUT port-2 <------> port-2 ATE (egress)
-   DUT port-3 <------> port-3 ATE (egress)
-   DUT port-4 <------> port-4 ATE (egress)

## Baseline setup

*   Apply the following vrf selection policy to DUT port-1

```
# DSCP value that will be matched to ENCAP_TE_VRF_A
* dscp_encap_a_1 = 10
* dscp_encap_a_2 = 18

# DSCP value that will be matched to ENCAP_TE_VRF_B
* dscp_encap_b_1 = 20
* dscp_encap_b_2 = 28

# DSCP value that will NOT be matched to any VRF for encapsulation.
* dscp_encap_no_match = 30

# Magic source IP addresses used in VRF selection policy
* ipv4_outer_src_111 = 198.51.100.111
* ipv4_outer_src_222 = 198.51.100.222

# Magic destination MAC addresses (distinguish co-located next-hops per port)
* magic_mac_1 = 02:00:00:00:00:01
* magic_mac_2 = 02:00:00:00:00:02
* magic_mac_3 = 02:00:00:00:00:03
```

```
network-instances {
    network-instance {
        name: DEFAULT
        policy-forwarding {
            policies {
                policy {
                    policy-id: "vrf_selection_policy_c"
                    rules {
                        rule {
                            sequence-id: 1
                            ipv4 {
                                protocol: 4
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_A"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 2
                            ipv4 {
                                protocol: 41
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_A"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 3
                            ipv4 {
                                protocol: 4
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_A"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 4
                            ipv4 {
                                protocol: 41
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_A"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 5
                            ipv4 {
                                protocol: 4
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_B"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 6
                            ipv4 {
                                protocol: 41
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_B"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 7
                            ipv4 {
                                protocol: 4
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_B"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 8
                            ipv4 {
                                protocol: 41
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "ENCAP_TE_VRF_B"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 9
                            ipv4 {
                                protocol: 4
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "DEFAULT"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 10
                            ipv4 {
                                protocol: 41
                                source-address: "ipv4_outer_src_222"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "DEFAULT"
                                decap-fallback-network-instance: "TE_VRF_222"
                            }
                        }
                        rule {
                            sequence-id: 11
                            ipv4 {
                                protocol: 4
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "DEFAULT"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 12
                            ipv4 {
                                protocol: 41
                                source-address: "ipv4_outer_src_111"
                            }
                            action {
                                decap-network-instance: "DECAP_TE_VRF"
                                post-network-instance: "DEFAULT"
                                decap-fallback-network-instance: "TE_VRF_111"
                            }
                        }
                        rule {
                            sequence-id: 13
                            ipv4 {
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                            }
                            action {
                                network-instance: "ENCAP_TE_VRF_A"
                            }
                        }
                        rule {
                            sequence-id: 14
                            ipv6 {
                                dscp-set: [dscp_encap_a_1, dscp_encap_a_2]
                            }
                            action {
                                network-instance: "ENCAP_TE_VRF_A"
                            }
                        }
                        rule {
                            sequence-id: 15
                            ipv4 {
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                            }
                            action {
                                network-instance: "ENCAP_TE_VRF_B"
                            }
                        }
                        rule {
                            sequence-id: 16
                            ipv6 {
                                dscp-set: [dscp_encap_b_1, dscp_encap_b_2]
                            }
                            action {
                                network-instance: "ENCAP_TE_VRF_B"
                            }
                        }
                        rule {
                            sequence-id: 17
                            action {
                                network-instance: "DEFAULT"
                            }
                        }
                    }
                }
            }
        }
    }
}
```

*   Using gRIBI, install the following gRIBI AFTs, and validate the specified
    behavior.

```
IPv4Entry {0.0.0.0/0 (ENCAP_TE_VRF_A)} -> NHG#1003 (DEFAULT VRF) -> {
  {NH#1003, DEFAULT VRF},
} // fallback routeto reidirect to DEFAULT vrf
NHG#1003 (DEFAULT VRF) {
  {NH#1003, DEFAULT VRF}
}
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
  {NH#1, DEFAULT VRF, weight:1,ip_address=192.0.2.101},
  {NH#2, DEFAULT VRF, weight:3,ip_address=192.0.2.102},
  backup_next_hop_group: 1000 // re-encap to 203.0.113.100
}
IPv4Entry {192.0.2.101/32 (DEFAULT VRF)} -> NHG#11 (DEFAULT VRF) -> {
  {NH#11, DEFAULT VRF, weight:1,mac_address:magic_mac_1, interface-ref:dut-port-2-interface},
  {NH#12, DEFAULT VRF, weight:3,mac_address:magic_mac_2, interface-ref:dut-port-2-interface},
}
IPv4Entry {192.0.2.102/32 (DEFAUlT VRF)} -> NHG#12 (DEFAULT VRF) -> {
  {NH#13, DEFAULT VRF, weight:2,mac_address:magic_mac_3, interface-ref:dut-port-2-interface},
}

NHG#1000 (DEFAULT VRF) {
  {NH#1000, DEFAULT VRF}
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
  {NH#3, DEFAULT VRF, weight:1,ip_address=192.0.2.103},
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
IPv4Entry {192.0.2.103/32 (DEFAULT VRF)} -> NHG#13 (DEFAULT VRF) -> {
  {NH#14, DEFAULT VRF, weight:1,mac_address:magic_mac_1, interface-ref:dut-port-4-interface},
}

// 203.0.113.2 is the tunnel IP address. Note that the NHG#3 is different than NHG#1.

IPv4Entry {203.0.113.2/32 (TE_VRF_111)} -> NHG#3 (DEFAULT VRF) -> {
  {NH#4, DEFAULT VRF, weight:1,ip_address=192.0.2.104},
  backup_next_hop_group: 1001 // re-encap to 203.0.113.101
}
IPv4Entry {192.0.2.104/32 (DEFAULT VRF)} -> NHG#14 (DEFAULT VRF) -> {
  {NH#15, DEFAULT VRF, weight:1,mac_address:magic_mac_1, interface-ref:dut-port-3-interface},
}
NHG#1001 (DEFAULT VRF) {
  {NH#1001, DEFAULT VRF}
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
  {NH#5, DEFAULT VRF, weight:1,ip_address=192.0.2.105},
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
IPv4Entry {192.0.2.105/32 (DEFAULT VRF)} -> NHG#15 (DEFAULT VRF) -> {
  {NH#16, DEFAULT VRF, weight:1,mac_address:magic_mac_2, interface-ref:dut-port-4-interface},
}

NHG#2000 (DEFAULT VRF) {
  {NH#2000, DEFAULT VRF}
}
NH#2000 -> {
  decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  network_instance: "DEFAULT"
}
```

*   Install BGP routes resolved by IS-IS in the DEFAULT VRF to route
    `138.0.11.8/32` and `20.0.0.1/32` traffic out of bidirectional DUT port-1.
*   Pre-allocate 8 `(port, MAC)` slots across `port-2`, `port-3`, and `port-4`
    once at setup so subtests can reassign `NH#11..NH#16` purely via gRIBI
    without changing DUT interface or static ARP config (secondary `/29`
    subnets `192.0.2.33/29`, `192.0.2.41/29`, `192.0.2.49/29` with neighbors
    `.34-.36`, `.42-.43`, `.50-.52` for `gribi_mac_override_with_static_arp`;
    dedicated `/32` RFC 2544 static routes `198.18.192.1/32`..`198.18.192.8/32`
    for `gribi_mac_override_static_arp_static_route`).

| Layout | port-2 | port-3 | port-4 |
| :--- | :--- | :--- | :--- |
| `LayoutBaseline` (Test-1..7) | NH#11 (M1), NH#12 (M2), NH#13 (M3) | NH#15 (M1) | NH#14 (M1), NH#16 (M2) |
| `LayoutPartialCumulative` (3->2->1) | NH#11 (M1) | NH#12 (M1), NH#16 (M2) | NH#14 (M1), NH#15 (M2), NH#13 (M3) |
| `LayoutPartialToBackup` (3->1->0) | NH#12 (M2), NH#13 (M3) | NH#11 (M1), NH#16 (M2) | NH#14 (M1), NH#15 (M2) |
| `LayoutBackupIndepA` | NH#15 (M1), NH#12 (M2), NH#13 (M3) | NH#11 (M1), NH#16 (M2) | NH#14 (M1) |
| `LayoutBackupIndepB` | NH#11 (M1), NH#12 (M2), NH#13 (M3) | NH#15 (M1), NH#14 (M2) | NH#16 (M2) |

Here `M1`, `M2`, and `M3` denote `magic_mac_1`, `magic_mac_2`, and
`magic_mac_3`.

## Procedure

At the start of each of the following scenarios, ensure:

*   All 4 ports are UP, and gRIBI entries are flushed and reprogrammed for that
    scenario's layout.
*   On every scenario (after flushing and reprogramming gRIBI and before
    injecting any failure), verify all new gRIBI operation results added since
    the flush contain no errors, send 1000 pps packets to DUT port-1 with
    destination `138.0.11.8`, and validate that traffic is encapsulated to
    `203.0.113.1` and `203.0.113.2` and distributed per the hierarchical weights
    across both port counters and per-port `(outerDstIP, dstMAC)` PCAP buckets
    (with zero packets on any co-located backup next-hop).
*   The first time a layout runs, every port in that baseline is PCAP-verified.
    Later scenarios on the same layout still run a baseline after the flush and
    reprogram, but with a single `port-1` capture burst: zero test packets on
    `port-1`, flow loss within limits, and port-counter ratios within
    tolerance. A failed or partial gRIBI install falls back to the DEFAULT VRF
    on `port-1`, so this still catches it while keeping the run time bounded.
*   Traffic runs at 1000 pps for a 6-second burst (~6,000 packets; 1/64 share
    ≈ 94 packets) using 128-byte frames so single-port captures stay well under
    4 MiB. Before reading post-burst snapshots, it waits until flow
    TX/RX stop changing and each port `InFrames` counter grows by no more than
    5 frames per 1-second poll (background BGP, IS-IS, ARP, and LLDP frames),
    for two polls in a row. If the counters do not settle within 20 seconds,
    the burst fails and reports which counter was still moving.
*   Because `port-1` is also the OTG Tx port, it is excluded from flow
    `RxNames`. Whenever fallback traffic is expected on `port-1`, loss is
    computed on the `port-1` capture by adding PCAP-matched test packets on
    `port-1` (excluding BGP, IS-IS, ARP, and LLDP control-plane frames) to the
    flow `Rx` count on ports 2-4 and comparing against flow `Tx`, failing on
    excessive loss or excess `Rx` (> `2.99%` above/below `Tx`). For other capture
    bursts in fallback steps, the sum of per-port `InFrames` must be at least
    the flow `Tx` minus the loss budget (control-plane frames can only raise
    this sum).
*   Any UP port with expected weight `0` (even if not otherwise captured) is
    captured and must carry zero test packets (control-plane frames are
    ignored). Port-counter ratios on idle ports remain capped at 3%.
*   Default weight tolerance is `±5%` (tightened from `±20%`), with tighter
    per-step/per-bucket limits on rebalance transitions (`±3.5%` on
    `partialCumulativeStep1` ports and port-4 buckets, `±4%` on
    `partialCumulativeStep2` port-4 buckets, `partialToBackupStep1` ports, and
    `partialToBackupStep2` port-4 buckets) so a router that fails to rebalance
    cannot pass. Every active weight (`> 0`) is additionally bounded within
    `0.5x–2.0x` of its expected share (capped at 100%).

#### Test-1, primary encap unviable but backup encap viable for single tunnel

Tests that if the primary NHG for an encap tunnel is unviable, then the traffic
for that tunnel is re-encaped into its specified backup tunnel.

1.  Using `LayoutBaseline`, shut down port-2.
2.  Validate that Tunnel 1 traffic (25%) is re-encapsulated to `203.0.113.100`
    (`magic_mac_1`) on port-4 with zero packets on `NH#16`, while Tunnel 2
    traffic (75%) remains encapsulated to `203.0.113.2` (`magic_mac_1`) on
    port-3.

#### Test-2, primary and backup encap unviable for single tunnel

Tests that if the primary NHGs of both the encap tunnel and its backup tunnel
are unviable, then the traffic for that tunnel is not encapped. Instead, that
fraction of traffic should be forwarded according to the BGP/IS-IS routes in the
DEFAULT VRF.

1.  Using `LayoutBaseline`, shut down port-2 and port-4.
2.  Validate that corresponding traffic (25% of the total traffic) that was
    encapped to `203.0.113.1` is no longer encapped, and is forwarded per
    BGP-ISIS routes (in the DEFAULT VRF) out of DUT port-1, while Tunnel 2
    traffic (75%) remains encapsulated to `203.0.113.2` (`magic_mac_1`) on
    port-3.

#### Test-3, primary encap unviable with backup to routing for single tunnel

Tests that if the primary NHGs of both the encap tunnel is unviable, and its
backup specifies fallback to routing, then the traffic for that tunnel is not
encapped. Instead, that fraction of traffic should be forwarded according to the
BGP/IS-IS routes in the DEFAULT VRF.

1.  Update `NHG#1000` to the following:

```
NHG#1000 (Default VRF) {
        {NH#1000, DEFAULT VRF}
}
NH#1000 -> {
  decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
  network_instance: "DEFAULT"
}
```

1.  Using `LayoutBaseline`, shut down port-2.
2.  Validate that corresponding traffic (25% of the total traffic) that was
    encapped to `203.0.113.1` is no longer encapped, and is forwarded per
    BGP-ISIS routes (in the DEFAULT VRF) out of DUT port-1, while Tunnel 2
    traffic (75%) remains encapsulated to `203.0.113.2` (`magic_mac_1`) on
    port-3.

#### Test-4, primary encap unviable but backup encap viable for all tunnels

Tests that if the primary NHG for all encap tunnels are unviable, then the
traffic is re-encaped into the specified backup tunnels. This test ensures that
the device does not withdraw this IPv4Entry and sends this traffic to routing.

1.  Using `LayoutBaseline`, shut down port-2 and port-3.
2.  Validate that 100% of traffic egresses port-4, encapsulated to
    `203.0.113.100` (`magic_mac_1`, 25%) and `203.0.113.101` (`magic_mac_2`,
    75%) per the weights.

#### Test-5, primary and backup encap unviable for all tunnels

Tests that if the primary NHGs of both the encap tunnel and its backup tunnel
are unviable for all tunnels in the encap NHG, then the traffic for that cluster
prefix is not encapped. Instead, that traffic should be forwarded according to
the BGP/IS-IS routes in the DEFAULT VRF. This stresses the double failure
handling, and ensures that the fallback to DEFAULT is activated through the
backup NHGs of the tunnels instead of withdrawing the IPv4Entry.

1.  Using `LayoutBaseline`, shut down port-2, port-3, and port-4.
2.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the DEFAULT VRF.

#### Test-6, primary encap unviable with backup to routing for all tunnels

Tests that if the primary NHGs of both the encap tunnel is unviable, and its
backup specifies fallback to routing, for all tunnels in the encap NHG, then the
traffic for that cluster prefix is not encapped. Instead, that traffic should be
forwarded according to the BGP/IS-IS routes in the DEFAULT VRF. This stresses
the double failure handling, and ensures that the fallback to DEFAULT is
activated through the backup NHGs of the tunnels instead of withdrawing the
IPv4Entry.

1.  Update `NHG#1000` and `NHG#1001` to the following: 

```
NHG#1000 (Default VRF) { {NH#1000, DEFAULT VRF} }

NH#1000 -> { 
  decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
  network_instance: "DEFAULT"
}

NHG#1001 (Default VRF) { {NH#1001, DEFAULT VRF} }

NH#1001 -> {
  decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
  network_instance: "DEFAULT"
}
```

1.  Using `LayoutBaseline`, shut down port-2 and port-3.
2.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the DEFAULT VRF.

#### Test-7, no match in encap VRF

Test that if there is no lookup match in the encap VRF, then the traffic should
be routed to the DEFAULT VRF for further lookup.

1.  In `ENCAP_TE_VRF_A`, Add an 0/0 static route pointing to the DEFAULT VRF.
2.  Send traffic with destination address 20.0.0.1, which should produce no
    match in `ENCAP_TE_VRF_A`.
3.  Validate that the traffic is routed per the BGP-ISIS routes (in the DEFAULT
    VRF) out of DUT port-1.

#### Partial T1 primary cumulative loss (3->2->1)

Uses `LayoutPartialCumulative` to place all three Tunnel 1 primary next-hops on
separate physical egress ports and fail them cumulatively without flushing
gRIBI. Each dropped link carries more than the 2.99% loss threshold so
blackholing cannot pass silently.

1.  Validate baseline: port-2 `1/64` (`NH#11`, `magic_mac_1`), port-3 `3/64`
    (`NH#12`, `magic_mac_1`; `NH#16` = 0), port-4 `60/64` (`NH#13` `magic_mac_3`
    20%, `NH#15` `magic_mac_2` 80%, `NH#14` = 0).
2.  **Step 1 (3->2):** Shut down port-3 (`NH#12`, 4.69% of total traffic, and
    idle `NH#16`). Validate `[0, 0.0625, 0, 0.9375]`: `NH#11` carries 100% of
    port-2 (all of `NHG#11`), port-4 carries `NH#13` (20%) and `NH#15` (80%),
    and `NH#14` receives strictly 0 packets.
3.  **Step 2 (2->1):** Keeping port-3 down and without flushing gRIBI, also shut
    down port-2 (`NH#11`, 6.25% of total traffic, exhausting `NHG#11`). Validate
    `[0, 0, 0, 1]`: port-4 carries `NH#13` (25%) and `NH#15` (75%), and `NH#14`
    receives strictly 0 packets.

#### Partial T1 primary loss to backup (3->1->0)

Uses `LayoutPartialToBackup` to verify monotonically (without flushing gRIBI)
that Tunnel 1 squeezes onto its last surviving primary next-hop with zero backup
leak and switches to `NH#14` only after that final primary link goes down, while
Tunnel 2 primary `NH#15` stays active on port-4.

1.  Validate baseline: port-2 `15/64` (`NH#12` 20%, `NH#13` 80%), port-3 `1/64`
    (`NH#11`, `NH#16` = 0), port-4 `48/64` (`NH#15`, `NH#14` = 0).
2.  **Step 1 (3->1):** Shut down port-2 (`NH#12` and `NH#13`, 23.44%). Validate
    `[0, 0, 0.25, 0.75]`: port-3 carries `NH#11` (100%, `NH#16` = 0), and port-4
    carries `NH#15` (100%) with strictly 0 packets on `NH#14`.
3.  **Step 2 (1->0):** Keeping port-2 down and without flushing gRIBI, also shut
    down port-3 (`NH#11`). Validate `[0, 0, 0, 1]`: port-4 carries `NH#14`
    (`203.0.113.100`, `magic_mac_1`, 25%) and `NH#15` (`203.0.113.2`,
    `magic_mac_2`, 75%).

Note on the 4-link physical limit: with `port-1` kept as the ingress and
`DEFAULT` VRF routing/decap link and `port-2..port-4` as the three egress links,
a single continuous `3->2->1->0` run with each Tunnel 1 primary next-hop on its
own egress port and `NH#14` on a separate live egress port requires at least 5
links (6 if `NH#15` also has its own port). Pairing `3->2->1` and `3->1->0`
covers every transition without adding a fifth link.

#### Backup independence: T1 backup viable, T2 primary and backup unviable

Uses `LayoutBackupIndepA` to verify that Tunnel 1 and Tunnel 2 repair decisions
are independent when Tunnel 2 loses both primary and backup while Tunnel 1's
backup stays UP.

1.  Validate baseline: port-2 `63/64` (`NH#12` `3/63`, `NH#13` `12/63`, `NH#15`
    `48/63`), port-3 `1/64` (`NH#11`, `NH#16` = 0).
2.  Shut down port-2 and port-3. Validate `[0.75, 0, 0, 0.25]`: port-4 carries
    Tunnel 1 backup `NH#14` (`203.0.113.100`, `magic_mac_1`), and port-1 carries
    unencapsulated Tunnel 2 fallback traffic.
    *   Under `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `[0, 0, 0, 1]`
        on port-4 (`NH#14`).

#### Backup independence: T1 primary and backup unviable, T2 backup viable

Uses `LayoutBackupIndepB` to verify the symmetric case where Tunnel 1 loses both
primary and backup while Tunnel 2's backup stays UP.

1.  Validate baseline: port-2 `25%` (`NH#11:NH#12:NH#13 = 1:3:12`), port-3 `75%`
    (`NH#15`, `NH#14` = 0).
2.  Shut down port-2 and port-3. Validate `[0.25, 0, 0, 0.75]`: port-4 carries
    Tunnel 2 backup `NH#16` (`203.0.113.101`, `magic_mac_2`), and port-1 carries
    unencapsulated Tunnel 1 fallback traffic.
    *   Under `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `[0, 0, 0, 1]`
        on port-4 (`NH#16`).

### Shared setup for FRR TTL / Hop Limit tests (`TE-16.2.8`–`TE-16.2.10`)

`TE-16.2.1`–`TE-16.2.7` (`Test-1`–`Test-7` above) and the 4-link parity
scenarios keep their baseline parameters unchanged. `TE-16.2.8`–`TE-16.2.10`
run on the same 4-link topology using **`LayoutBaseline`** and inherit all
baseline `Procedure` rules except where refined below. Unless noted otherwise,
every `"DEFAULT"` reference uses `default_network_instance`, every link-down
waits for DUT `oper-status == DOWN`, and every link-restore waits for DUT
`oper-status == UP`.

#### `LayoutBaseline` port mapping

All three TTL subtests use `LayoutBaseline` (`M1`–`M3` denote
`magic_mac_1`–`magic_mac_3`, as defined in the baseline layout section above):

*   **`port-2`:** `NH#11 (M1)`, `NH#12 (M2)`, and `NH#13 (M3)` (Tunnel 1
    primary).
*   **`port-3`:** `NH#15 (M1)` (Tunnel 2 primary).
*   **`port-4`:** `NH#14 (M1)` (Tunnel 1 backup) and `NH#16 (M2)` (Tunnel 2
    backup).

#### Addressing, IPv6 IS-IS, and MP-BGP (`port-1`)

*   **Reuse existing addresses:** `port-1` link (`192.0.2.1/30` ↔
    `192.0.2.2/30`, `2001:db8::192:0:2:1/126` ↔ `2001:db8::192:0:2:2/126`),
    DUT loopback (`203.0.113.11/32` — or the DUT's pre-existing loopback
    address if already provisioned — and `2001:db8::203:0:113:1/128`), and
    `ATE port-1` loopback (`203.0.113.10/32`, `2001:db8::203:0:113:10/128`).
*   **IPv6 IS-IS:** Enable `IPV6` `UNICAST` in DUT IS-IS (global and Level-2 on
    `port-1`, metric `200`) to learn `2001:db8::203:0:113:10/128` from
    `ATE port-1`.
*   **MP-BGP over existing IPv4 iBGP:** Reuse `203.0.113.11` ↔ `203.0.113.10`
    (AS `65501`, `BGP-PEER-GROUP1`), which already enables `IPV4_UNICAST` and
    `IPV6_UNICAST` on DUT and OTG; do not add a separate IPv6 iBGP neighbor.
    From `ATE port-1`'s `BgpV4Peer`, advertise `2001:db8:138:11::/64` over
    `IPV6_UNICAST` with `SetNextHopMode(MANUAL)`,
    `SetNextHopAddressType(IPV6)`, next-hop `2001:db8::203:0:113:10` (prevents
    OTG's `LOCAL_IP` default from sending IPv4-mapped `::ffff:203.0.113.10`),
    and `local-preference = 100`, resolved recursively via IPv6 IS-IS out
    bidirectional `DUT port-1`.

#### Pre-traffic readiness waits (no static sleeps)

Before sending traffic, verify:

1.  All 4 DUT ports report `oper-status == UP` with assigned IPv4/IPv6 state
    addresses.
2.  **ATE-side neighbors:** IPv4 ARP via `otgutils.WaitForARP(..., "IPv4")`;
    IPv6 ND **only on `ATE port-1`** (e.g., `port-1`-only config or
    `atePort1.Eth` `Ipv6NeighborAny`). Do **not** call
    `otgutils.WaitForARP(..., "IPv6")` across all 4 ports because
    `port-2`–`port-4` carry only IPv4-encapsulated traffic and run no IPv6
    routing protocol.
3.  **DUT-side `port-1` neighbors:** IPv4 ARP and **any** resolved IPv6 ND
    `link-layer-address` (including link-local `fe80::...`, used by IPv6 IS-IS
    instead of global `2001:db8::192:0:2:2`), guarded by `ip_neighbor_missing`.
4.  **Sessions and routes:** Via `gNMI.Subscribe` (`ON_CHANGE`, `1`–`2` min
    timeout), IS-IS adjacency `UP` on `port-1` and iBGP `ESTABLISHED` (DUT and
    OTG); `DEFAULT` VRF AFT contains `203.0.113.10/32`,
    `2001:db8::203:0:113:10/128`, `138.0.11.8/32`, and `2001:db8:138:11::/64`.

#### gRIBI session, updates, and verification

*   **Session parameters:** `persistence = PRESERVE`,
    `redundancy = SINGLE_PRIMARY`, election ID incremented past any prior
    session, and **`RIB_AND_FIB_ACK`**. Await `FIB_PROGRAMMED` on every
    `AFTOperation` (or `RIB_PROGRAMMED` under `gribi_riback_only`), treating
    errors as fatal.
*   **`LayoutBaseline` reuse vs. reprogram:** Reuse existing state between
    `TE-16.2.8`–`TE-16.2.10` **only** when `gRIBI.Get` confirms `NH#11`–`NH#16`
    match `LayoutBaseline`, `NHG#1000 -> NH#1000`, `NHG#1001 -> NH#1001`, and
    none of `NH#1100`, `NH#1200`, or `NH#1201` remain (note: the preceding
    parity subtest leaves `LayoutBackupIndepB`). Otherwise flush all network
    instances and reprogram bottom-up.
*   **Native IPv6 encap entry (`TE-16.2.8` and `TE-16.2.9` only):**
    `IPv6Entry {2001:db8:138:11::/64 (ENCAP_TE_VRF_A)} -> NHG#101 (DEFAULT)`.
    Idempotently `ADD` if not already present; may be retained from `TE-16.2.8`
    into `TE-16.2.9` and deleted (if present) in `TE-16.2.9` cleanup.
*   **Direct backup-to-routing override (`9c` and `10b`):** Use temporary
    decap-only next-hops (`decapsulate_header =
    OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`,
    `network_instance = "DEFAULT"`): `NH#1200`/`NH#1201` in `9c` and `NH#1100`
    in `10b`.
    *   *Apply (with primary links `UP`):* `ADD NH#<tmp>` and `REPLACE` (or
        `ADD` to overwrite an existing NHG, per `gribi.proto:174-182`)
        `NHG#<id>` with `weight: 1` (may be batched in one `gRIBI.Modify` RPC).
        Verify via `gRIBI.Get`.
    *   *Teardown order:* (1) restore links `UP`, (2) `REPLACE` `NHG#1000` /
        `NHG#1001` back to `NH#1000` / `NH#1001` (`weight: 1`), (3) `DELETE`
        temporary `NH#<tmp>` if present. Because Go `t.Cleanup` runs LIFO,
        register gRIBI restore **before** port restore (or put all three steps
        in one `t.Cleanup` closure).
*   **Normative AFT check:** `gRIBI.Get` is **normative** for entries, NHG IDs,
    weights, `backup_next_hop_group`, `encapsulate_header`,
    `decapsulate_header`, and `ip_in_ip`. Supplementary gNMI AFT `state` checks
    follow reported `next-hop-group` pointers (if remapped internally), honor
    the AFT deviations below, and check `decapsulate-header` only when present.

#### Uniform-mode TTL / Hop Limit contract

Uses uniform-mode TTL terminology per RFC 3443 / `TE-16.1` (IP-in-IP per
RFC 2003 / RFC 4213). Test values are **`50`** (`< 128`, avoiding `64 -> 63`
default-reset false passes and distinct from transit inner `100`) and **`200`**
(`>= 128`). Out of scope: `TTL <= 2`, `127`/`128`/`255`, `T_out > T_in`
inflation, ECN/DSCP, and negative tests.

*   **Native encap / FRR re-encap** *(applies to `TE-16.2.8` baseline, `8a`,
    `8b`; and `9a` `port-3`)*: Outer IPv4 TTL must strictly equal `T - 1`
    (`49` or `199`). Inner TTL / Hop Limit may be `T - 1` or unchanged `T`
    (`49`/`50`, `199`/`200`) with no deviation required.
*   **Pure transit (`T_out < T_in`)** *(applies to `TE-16.2.10` baseline)*:
    Outer IPv4 TTL must strictly equal `T_out - 1` (`49` or `199`). Inner TTL /
    Hop Limit must strictly equal `T_in` (`100` or `220`).
*   **Transit FRR re-encap (`T_out < T_in`)** *(applies to `TE-16.2.10`
    `10a`)*: Outer IPv4 TTL must strictly equal `T_out - 1` (`49` or `199`).
    Inner TTL / Hop Limit may be `T_out - 1` or unchanged `T_in` (`49`/`100`,
    `199`/`220`) with no deviation required.
*   **Decapsulation egress (`port-1`)** *(applies to `TE-16.2.9` `9a`–`9c` and
    `TE-16.2.10` `10b`)*: Outer header is stripped. Remaining inner TTL / Hop
    Limit must strictly equal `T - 1` / `T_out - 1` (`49` or `199`).

*Common failure signatures:* default reset (`64`, `63`, `255`), `>= 128` clamp
(`127`), unchanged outer (`50`, `200`), double-decrement (`48`, `198`),
`T_in - 1` (`99`, `219`) in `10a`/`10b`, or unmodified `T` / `T_in` (`50`,
`100`, `200`, `220`) after decap in `TE-16.2.9` / `10b`.

#### Traffic flows, burst size, and PCAP rules

*   **OTG configuration (`PushConfig`):** Pre-configure all protocols,
    captures (`port-1`–`port-4`), and flows upfront; never call `PushConfig`
    between bursts, and start only the active 4 flows via `SetFlowNames`.
    `TxRx().Device()` resolves `DUT port-1`'s MAC in one `PushConfig`. If using
    `TxRx().Port()` (e.g., for `magic_mac` or cross-AF 4in4/6in4 headers), read
    `/interfaces/interface/ethernet/state/mac-address` via `gNMI.Get` before the
    single `PushConfig`, or run one startup protocol-only `PushConfig` +
    `StartProtocols` + `WaitForARP` before pushing the full flow config once and
    re-verifying readiness.
*   **Burst sizing (`< 1 MiB` RX buffer and `< 4 MiB` TX + RX PCAP):**
    Configure each flow with `Duration().FixedPackets().SetPackets(1500)` at
    `1,000` pps and send all 4 flows in a set concurrently (`6,000` packets
    total: `3,000` IPv4 + `3,000` IPv6; `4,000` pps; `1.5` s) using `128`-byte
    ingress frames (matching the `128`-byte baseline; `108` B after decap
    `>= 64` B; max `148` B egress after adding a `20`-byte outer IPv4 header;
    well above the `86`-byte max header
    `[14 Eth + 20 outer IPv4 + 40 inner IPv6 + 8 UDP + 4 FCS]`). This fits both
    `1 MiB` (`1,048,576` B) default per-port RX capture buffers without slicing
    and the `4 MiB` (`4,194,304` B) unary gRPC `GetCapture` limit even when an
    ATE captures both TX and RX on `port-1`:
    *   `9b` / `9c` (`port-1` TX + RX): `12,000 × 144 + 24` = **`1.65 MiB`**
        (`0.82 MiB` PCAP / `0.73 MiB` raw wire RX-only).
    *   `10b` (`port-1` TX + RX): `6,000 × (144 + 124) + 24` = **`1.53 MiB`**
        (`1.76 MiB` if pre-encap TX is `148` B; `0.71 MiB` PCAP / `0.64 MiB`
        raw 8-byte-aligned RX-only).
    *   `8b` (`port-4` RX-only): `6,000 × 164 + 24` = **`0.94 MiB`**
        (`0.87 MiB` raw 8-byte-aligned RX-only).
    *   Where supported, also set `Capture.SetPacketSize(128)` (per-packet byte
        snaplen `>= 86` B — do **not** use `CaptureRequest` packet-count
        `CaptureSlice`) and an Ethernet `eth.src != ATE port-1 MAC` filter on
        `port-1` (note: OTG `Capture.Field.mask` polarity is unspecified in the
        model schema, default `"00"`, and some ATE backends use wildcard
        polarity where `0` = compare and `1` = ignore, i.e., `000000000000` for
        an exact 48-bit MAC match while `ffffffffffff` ignores all bits; verify
        mask polarity against the target ATE backend before enabling a hardware
        filter). On ATE capture cards with a `1 MiB` default per-port buffer,
        `port-1` still requires RX-only capture or that `eth.src !=` filter to
        fit `1 MiB` (`12,000` TX + RX frames at `128` B = `1.46 MiB` overflows).
*   **Entropy:** Cycle UDP source ports across `49152`–`50651` (`1,500`
    distinct 5-tuples/flow) and **inner** source IPs across
    `198.51.100.1`–`198.51.100.100` (IPv4, avoiding `.111`/`.222`) or
    `2001:db8:100::1`–`2001:db8:100::64` (IPv6).
*   **Native flow set (`TE-16.2.8` and `TE-16.2.9`, DSCP `10`, no outer
    header):**
    *   `V4-50`: IPv4 `dst = 138.0.11.8`, UDP `dst = 50000`, `TTL = 50`.
    *   `V4-200`: IPv4 `dst = 138.0.11.8`, UDP `dst = 50001`, `TTL = 200`.
    *   `V6-50`: IPv6 `dst = 2001:db8:138:11::8`, UDP `dst = 50002`, `HL = 50`.
    *   `V6-200`: IPv6 `dst = 2001:db8:138:11::8`, UDP `dst = 50003`,
        `HL = 200`.
*   **Transit flow set (`TE-16.2.10`, fixed outer IPv4 `src = 198.51.100.111`,
    `dst = 203.0.113.1`, outer and inner DSCP `30`):**
    *   `Transit-4in4-A`: outer proto `4`, `TTL = 50`; inner IPv4
        `dst = 138.0.11.8`, UDP `dst = 50010`, `TTL = 100`.
    *   `Transit-4in4-B`: outer proto `4`, `TTL = 200`; inner IPv4
        `dst = 138.0.11.8`, UDP `dst = 50011`, `TTL = 220`.
    *   `Transit-6in4-A`: outer proto `41`, `TTL = 50`; inner IPv6
        `dst = 2001:db8:138:11::8`, UDP `dst = 50012`, `HL = 100`.
    *   `Transit-6in4-B`: outer proto `41`, `TTL = 200`; inner IPv6
        `dst = 2001:db8:138:11::8`, UDP `dst = 50013`, `HL = 220`.

*   **PCAP inspection rules:**
    *   Compute loss and **cross-port** `25%`/`75%` shares from OTG flow/port
        counters (plus untruncated `port-1` PCAP match counts per the baseline
        rule); **never** compute cross-port shares from truncated PCAPs.
    *   Use untruncated per-port PCAP `(outerDstIP, dstMAC)` buckets for
        intra-port splits (`port-2` baseline `NH#11`/`12`/`13`, `port-4` `8b`
        `NH#14`/`16`) and TTL checks. Require `>= 1` matched packet per flow
        per expected bucket (or across the MAC union in `TE-16.2.10` baseline),
        and fail on any mismatched packet.
    *   On `port-1`, exclude TX echoes **first** using
        `eth.src != ATE port-1 MAC` (safer than `== DUT port-1 MAC` when a
        platform uses a chassis MAC). Then fail on matched test packets of
        **any** encapsulation state on steps expecting `0` packets, and
        explicitly assert no outer IP-in-IP header on decap steps.
    *   If an ATE cannot capture concurrently on ports sharing a card/resource
        group, run identical bursts sequentially per port.

#### Counters, tolerances, and `out-pkts` bounds

*   **Inherited baseline limits:** Baseline settle polling (`5` frames/s, `20` s
    max), steady-state loss/excess `<= 2.99%` (`loss = 0.0299`), share
    tolerance `±5%` (`4.47σ` per flow, `8.94σ` aggregate; `~94` packets on the
    `1/64` aggregate baseline share), `0` matched test packets on idle ports,
    and ignoring BGP/IS-IS/ARP/ND/LLDP control-plane frames apply to every
    burst below.
*   **Per-burst counter lifecycle:** If a prior sequential capture burst skipped
    the `out-pkts` check, wait for active-port DUT `out-pkts` to catch up to
    those unchecked bursts and stay within `5` frames/s across two consecutive
    fresh `10` s `SAMPLE` ticks before starting capture and snapshotting
    `C_before` (prevents delayed counter updates from leaking into the next
    sub-case's delta). Snapshot `C_before` before traffic. Start
    only the active 4 flows via `SetFlowNames`. Wait for each flow's
    `Flow().Transmit().State()` to transition `true -> false` (or per-burst
    `OutPkts >= 1500` if `true` is not observed) before calling `FlowTransmit`
    `STOP` (`StopTraffic`) to re-arm `FixedPackets` flows without `PushConfig`.
    Let RX counters settle (baseline `5` frames/s across two `1` s polls, `20` s
    max), then call `StopCapture` and `GetCapture`. Verify DUT physical
    `/interfaces/interface/state/counters/out-pkts` deltas via
    `gNMI.Subscribe` (`SAMPLE`, `10` s interval, `1`–`2` min timeout): after
    traffic stops, wait across at least one full `10` s interval until
    `C_after - C_before` is in range and stays unchanged (within the `5`
    frames/s control-plane settle threshold on active control-plane ports such
    as `port-1`) for two consecutive ticks.
*   **Single-burst `out-pkts` formula** *(never sum across sequential per-port
    capture bursts)*: Let `tx` be actual transmitted packets (nominal `6,000`),
    `loss = 0.0299`, and `cp = max(100, 5 × elapsed_s)` per-port control-plane
    allowance (`elapsed_s` seconds from `C_before` to `C_after`):
    *   `100%` port: `[tx × (1 - loss), tx + cp]` (e.g., `tx = 6,000`,
        `elapsed_s = 30` s → `[5,821, 6,150]`).
    *   Share `s` (`0.25` or `0.75`, `±0.05`):
        `[tx × (s - 0.05) × (1 - loss), tx × (s + 0.05) + cp]`; combined across
        two active ports: `[tx × (1 - loss), tx + 2 × cp]`.
    *   Optional per-AF (`IPv4`/`IPv6`) subinterface `out-pkts` (**`port-1`
        decap egress only**, where supported; `port-2`–`port-4` carry outer
        IPv4-encapsulated packets only): substitute `tx_af` (nominal `3,000`)
        and `cp_af = cp / 2`.

#### Deviations, safety rules, and related tests

*   **Base configuration:** `default_network_instance`,
    `static_protocol_name`, `vendor_pre_config_required`, and
    `backup_nhg_requires_vrf_with_decap`. Use the platform's default VRF name
    for all `"DEFAULT"` references (gNMI, policy-forwarding
    `post-decap-network-instance`, and gRIBI `network_instance` /
    `next_hop_network_instance`), and inherit these baseline setup deviations.
*   **Link-down and neighbor discovery:**
    `ate_port_link_state_operations_unsupported` and `ip_neighbor_missing`.
    Shut down the **ATE** port by default; toggle DUT `config/enabled = false`
    only under the link-state deviation (matching `portState()`). Guard the DUT
    `port-1` neighbor wait with `ip_neighbor_missing`.
*   **Interface keys (`<intf>.0` scoped per container, including cleanup):**
    *   `explicit_interface_in_default_vrf`: `DEFAULT` VRF + IS-IS.
    *   `interface_ref_interface_id_format`: IS-IS + policy-forwarding.
    *   `interface_id_format_required_for_policy_forwarding`: policy-forwarding
        only.
*   **IS-IS and BGP:** `isis_single_topology_required`,
    `missing_isis_interface_afi_safi_enable`, `isis_level_enabled`,
    `isis_instance_enabled_required`, `isis_interface_afi_unsupported`, and
    `use_interface_name_for_ibgp_neighbor_transport_ipv4_local_address`.
    Single-topology sets `isis/global/afi-safi/af[IPV6, UNICAST]/multi-topology`
    to `IPV4`/`UNICAST`. In `encap_frr`,
    `missing_isis_interface_afi_safi_enable` means **omit**
    `levels/level/afi-safi/af/config/enabled` (do not set `true`).
*   **gRIBI and AFT telemetry:** `gribi_riback_only`,
    `unreferenced_aft_fib_ack_unsupported`,
    `aft_next_hop_origin_protocol_unsupported`,
    `aft_next_hop_encapsulate_header_unsupported`,
    `aft_next_hop_group_backup_nhg_unsupported`,
    `gribi_mac_override_with_static_arp`, and
    `gribi_mac_override_static_arp_static_route`. Accept `RIB_PROGRAMMED` under
    `gribi_riback_only`, and `RIB_PROGRAMMED` (no error) on unreferenced
    temporary NH `ADD`/`DELETE`. Guard gNMI AFT `origin-protocol`,
    `encapsulate-header` plus `ip-in-ip/state/{src-ip,dst-ip}`,
    `backup-next-hop-group`, and `mac-address`.
*   **Policy forwarding rules:** `pf_require_sequential_order_pbr_rules` and
    `pf_require_match_default_rule`. Rules `10`–`16` may be renumbered
    (`910`–`916`) and rule `17` split (`917`–`918`); match rules by
    match/action attributes rather than relying solely on `sequence-id`.
*   **Counters:** `default_subinterface_ip_counters_unsupported`,
    `subinterface_packet_counters_missing`,
    `default_subinterface_packet_counters_missing`,
    `interface_counters_from_container`, and
    `interface_counters_update_delayed`. Honor these when reading physical or
    optional subinterface `out-pkts`.
*   **Mixed encap/decap ECMP (`reduced_ecmp_set_on_mixed_encap_decap_nh`):**
    In `9a`, expect `100%` on `port-3` and `0` matched test packets on `port-1`
    (decapsulation TTL is still verified by `9b` and `9c`).
*   **Backup NHG shut (`encap_tunnel_shut_backup_nhg_zero_traffic`):** On
    affected platforms, **zero** traffic goes to the backup NHG when an encap
    tunnel is shut. Require explicit `t.Skip` (never a silent pass) wherever no
    FRR TTL check runs:
    *   *`8a`:* Expect `100%` on `port-3` and `0` matched test packets on
        `port-4`.
    *   *`8b`:* Call explicit `t.Skip` (IPv4 falls back via `ENCAP_TE_VRF_A`
        `0.0.0.0/0 -> NHG#1003` to `port-1`; IPv6 drops unless
        `::/0 -> NHG#1003` is also installed).
    *   *`TE-16.2.9` (`9a`, `9b`, and `9c`):* Call explicit `t.Skip` for `9b`,
        `9c`, and `TE-16.2.9` itself (since zero FRR/decap TTL checks run under
        this deviation; if `9a` is run before skipping `TE-16.2.9`, expect
        `100%` on `port-3` and `0` matched test packets on `port-1`).
    *   *`10a` and `10b`:* Call explicit `t.Skip` (`TE_VRF_111` has no second
        tunnel or default route, so transit FRR traffic blackholes).

*   **`ChassisReboot` note:** `/system/state/boot-time` and
    `/system/state/current-datetime` in `## OpenConfig Path and RPC Coverage`
    remain for the existing platform-specific startup `ChassisReboot`
    workaround in `encap_frr_test.go`; `TE-16.2.8`–`TE-16.2.10` need no extra
    reboot.
*   **Safety guardrails:** Never shut down `port-1`, the loopback, or
    management; never replace or delete `/interfaces`, `/system`,
    `/network-instances`, or the `DEFAULT` root; register deferred port
    restoration before issuing link-down.
*   **Related tests:** Non-FRR encap: `TE-16.1` (`basic_encap_test`); ingress
    decap: `TE-17.1` (`vrf_policy_driven_te`); repair-VRF FRR: `TE-16.3`
    (`encap_frr_with_reencap_vrf_test`, where `Test-8` and `Test-9` cover
    unresolvable-tunnel lookups, not TTL).

---

### Test cases: `TE-16.2.8`–`TE-16.2.10`

*Expected results below assume normal forwarding; see the **Deviations** section
above for `reduced_ecmp_set_on_mixed_encap_decap_nh` and
`encap_tunnel_shut_backup_nhg_zero_traffic` overrides.*

#### TE-16.2.8 - TTL and Hop Limit copy during encapsulation FRR re-encapsulation

Verifies uniform-mode TTL/Hop Limit propagation when native IPv4/IPv6 traffic
is encapsulated and re-encapsulated onto backup tunnels (`50 -> 49`,
`200 -> 199`). Uses the **Native** flow set.

*   **Prerequisites:** Confirm `LayoutBaseline` and all 4 DUT ports `UP`.
    Idempotently `ADD` the shared IPv6 encap entry (`2001:db8:138:11::/64 ->
    NHG#101`) if absent. Verify via `gRIBI.Get` (plus guarded gNMI AFT `state`)
    and `gNMI.Get` on `vrf_selection_policy_c` native IPv4/IPv6 encap rules
    (`dscp-set = [10, 18]` → `ENCAP_TE_VRF_A`, no `protocol`/`source-address`);
    if `policy-forwarding` `state` is absent or incomplete, log the gap and fall
    back to `config` lookup (`LookupConfig`) plus data-plane forwarding checks.
*   **Steps:**
    1.  **Baseline:** All 4 ports `UP`; capture `port-1`–`port-4`; send flows.
    2.  **Sub-case 8a (single-tunnel FRR):** Shut down `port-2`; capture
        `port-1`, `port-3`, `port-4`; send flows.
    3.  **Sub-case 8b (all-tunnels FRR):** Keeping `port-2` `DOWN`, shut down
        `port-3`; capture `port-1`, `port-4`; send flows.
*   **Expected results** *(outer proto `4` for `V4-*`, `41` for `V6-*`; TTL
    follows the **Native encap / FRR re-encap** rule; `out-pkts` follows the
    single-burst formula)*:
    *   **Baseline:** `port-2` receives `25%` (outer `203.0.113.1`, src
        `198.51.100.111`; `NH#11:NH#12:NH#13 = 1:3:12`, i.e., `1/64`, `3/64`,
        `12/64` of total traffic in **aggregate** across all 4 flows). `port-3`
        receives `75%` (outer `203.0.113.2`, `M1`, src `198.51.100.111`). Must
        be `0` matched test packets on `port-1` and `port-4`.
    *   **Sub-case 8a:** `port-4` receives `25%` (outer `203.0.113.100`, `M1`,
        src `198.51.100.222`). `port-3` receives `75%` (outer `203.0.113.2`,
        `M1`, src `198.51.100.111`). Must be `0` matched test packets on
        `port-1` and on `port-4` `NH#16` (`M2`).
    *   **Sub-case 8b:** `port-4` receives `100%`, split in PCAP as `25%`
        `(203.0.113.100, M1)` and `75%` `(203.0.113.101, M2)` (both outer src
        `198.51.100.222`). Must be `0` matched test packets on `port-1`.

*   **Cleanup:** Restore `port-2` and `port-3` `UP`. Retain
    `2001:db8:138:11::/64` for `TE-16.2.9` (or delete in suite cleanup).

#### TE-16.2.9 - TTL and Hop Limit copy during encapsulation FRR decapsulation fallback

Verifies native IPv4/IPv6 traffic failing over to `DEFAULT` VRF decapsulation
on `port-1` carries strict `TTL`/`Hop Limit == T - 1` (`49` / `199`). Uses the
**Native** flow set.

*   **Prerequisites:** Confirm `LayoutBaseline` (`NHG#2`/`NHG#4` →
    `backup_next_hop_group: 2000`), all 4 DUT ports `UP`, and IS-IS + MP-BGP
    routes installed. Idempotently `ADD` the shared IPv6 encap entry if absent.
*   **Steps:**
    1.  **Sub-case 9a (single-tunnel double failure):** Shut down `port-2` and
        `port-4`; capture `port-1`, `port-3`; send flows.
    2.  **Sub-case 9b (all-tunnels double failure):** Keeping `port-2` and
        `port-4` `DOWN`, shut down `port-3`; capture `port-1`; send flows.
    3.  **Sub-case 9c (all-tunnels direct backup-to-routing):** Restore
        `port-2`–`port-4` `UP`. Apply the direct backup-to-routing override:
        `NHG#1000 -> NH#1200` and `NHG#1001 -> NH#1201`. Shut down `port-2` and
        `port-3` (leave `port-4` `UP` for leak check); capture `port-1`,
        `port-4`; send flows.
*   **Expected results** *(`port-1` egress is decapsulated — single IPv4
    `138.0.11.8` or IPv6 `2001:db8:138:11::8`, no outer IP-in-IP; `out-pkts`
    follows the single-burst formula, optional per-AF on `port-1`)*:
    *   **Sub-case 9a:** `port-1` receives `25%` decapsulated (**Decapsulation
        egress** TTL rule). `port-3` receives `75%` encapsulated (outer
        `203.0.113.2`, `M1`, src `198.51.100.111`; **Native encap / FRR
        re-encap** TTL rule). `port-2` and `port-4` are `DOWN`.
    *   **Sub-case 9b:** `port-1` receives `100%` decapsulated (**Decapsulation
        egress** TTL rule). `port-2`–`port-4` are `DOWN`.
    *   **Sub-case 9c:** `port-1` receives `100%` decapsulated (**Decapsulation
        egress** TTL rule). Must be `0` matched test packets on `port-4`.

*   **Cleanup:** Follow the shared teardown order: restore `port-2`–`port-4`
    `UP`, restore `NHG#1000 -> NH#1000` and `NHG#1001 -> NH#1001` (`weight: 1`),
    `DELETE` `NH#1200`, `NH#1201`, and `2001:db8:138:11::/64` if present.

#### TE-16.2.10 - TTL and Hop Limit copy during transit pre-encapsulated FRR

Verifies uniform-mode TTL/Hop Limit propagation when already-encapsulated
4in4/6in4 transit packets arrive with `T_out < T_in` (`50/100`, `200/220`) and
trigger FRR. Uses the **Transit** flow set (`50/100` → `*-A`, `200/220` →
`*-B`).

*   **Prerequisites:** Confirm `LayoutBaseline` (`NHG#1000 -> NH#1000`; no
    `IPv6Entry` needed in `ENCAP_TE_VRF_A`), all 4 DUT ports `UP`, and IS-IS +
    MP-BGP routes installed. Confirm via `gNMI.Get` that the
    `vrf_selection_policy_c` rules matching `(protocol = 4 [or IP_IN_IP] / 41,
    source-address = 198.51.100.111/32, no dscp-set)` (canonically `11`, `12`)
    set `decap-network-instance = DECAP_TE_VRF`,
    `post-decap-network-instance = DEFAULT`, and
    `decap-fallback-network-instance = TE_VRF_111` (if `policy-forwarding`
    `state` is absent or incomplete, log the gap and fall back to `config`
    lookup plus data-plane forwarding checks). Confirm via `gRIBI.Get`
    that `203.0.113.1/32` is **absent** from `DECAP_TE_VRF`.
*   **Steps:**
    1.  **Baseline (pure transit):** All 4 ports `UP`; capture
        `port-1`–`port-4`; send flows.
    2.  **Sub-case 10a (transit FRR re-encap):** Shut down `port-2`; capture
        `port-1`, `port-3`, `port-4`; send flows.
    3.  **Sub-case 10b — double failure (`NHG#2000`):** Keeping `port-2`
        `DOWN`, shut down `port-4`; capture `port-1`, `port-3`; send flows.
    4.  **Sub-case 10b — direct backup-to-routing (`NHG#1000`):** Restore
        `port-2` and `port-4` `UP`. Apply the direct backup-to-routing
        override: `NHG#1000 -> NH#1100`. Shut down `port-2` (leave `port-3` and
        `port-4` `UP` for leak checks); capture `port-1`, `port-3`, `port-4`;
        send flows.
*   **Expected results** *(outer proto `4` for `4in4-*`, `41` for `6in4-*`;
    `port-1` egress is decapsulated to `138.0.11.8` / `2001:db8:138:11::8`;
    `out-pkts` follows the single-burst formula, optional per-AF on `port-1`)*:
    *   **Baseline:** `port-2` receives `100%` across the `{M1, M2, M3}` union
        (do not fail if outer-only hashing picks one MAC), outer
        `198.51.100.111 -> 203.0.113.1` (**Pure transit** TTL rule). Must be
        `0` matched test packets on `port-1`, `port-3`, and `port-4`.
    *   **Sub-case 10a:** `port-4` receives `100%` (outer `203.0.113.100`,
        `M1`, src `198.51.100.222`; **Transit FRR re-encap** TTL rule). Must be
        `0` matched test packets on `port-1`, `port-3`, and `port-4` `M2`.
    *   **Sub-case 10b (double failure):** `port-1` receives `100%`
        decapsulated (**Decapsulation egress** TTL rule). Must be `0` matched
        test packets on `port-3`.
    *   **Sub-case 10b (direct backup-to-routing):** `port-1` receives `100%`
        decapsulated (**Decapsulation egress** TTL rule). Must be `0` matched
        test packets on `port-3` and `port-4`.

*   **Cleanup:** Follow the shared teardown order: restore `port-2` and
    `port-4` `UP`, restore `NHG#1000 -> NH#1000` (`weight: 1`), and `DELETE`
    `NH#1100` if present.

### Cleanup

*   Each subtest registers a `t.Cleanup` handler that brings all ports shut down
    during the subtest back UP in one operation and verifies their DUT
    `OperStatus` returns to `UP` (see the shared LIFO teardown order above for
    temporary backup-NHG overrides).
*   Each per-port OTG capture is stopped idempotently after traffic completes
    (and guarded by `t.Cleanup`) and parsed in memory via `pcapgo` without
    writing temporary PCAP files.
*   At the end of `TestEncapFrr`, a deferred `gRIBI.Flush` **must complete**
    (clearing all programmed gRIBI entries) **before** deleting any temporary
    VRF or stopping the gRIBI client.
*   When reverting temporary gNMI configuration in dependency order:
    *   Unbind `vrf_selection_policy_c` before deleting the policy; remove test
        BGP/IS-IS config, deviation static ARP/secondary `/29`/static routes,
        and all 8 `L3VRF` instances created by
        `vrfpolicy.BuildVRFSelectionPolicyC` (`DECAP_TE_VRF`, `ENCAP_TE_VRF_A`,
        `ENCAP_TE_VRF_B`, `ENCAP_TE_VRF_C`, `ENCAP_TE_VRF_D`, `TE_VRF_111`,
        `TE_VRF_222`, `REPAIR_VRF`).
    *   Delete **only** IP addresses **added by the test** on the resolved DUT
        loopback (such as a pre-existing system `lo0`); never delete a
        pre-existing loopback IP, the loopback itself, or physical
        `/interfaces/interface` entries.
    *   On platforms requiring `<intf>.0` interface keys, delete the exact
        `<intf>.0` keys per deviation scope (`explicit_interface_in_default_vrf`
        → `DEFAULT` VRF + IS-IS; `interface_ref_interface_id_format` → IS-IS +
        policy-forwarding; `interface_id_format_required_for_policy_forwarding`
        → policy-forwarding only).

#### Canonical OC

*Canonical excerpt for `port-1` (`Ethernet1`), `Loopback0`, and `TE-16.2.8`–`10`
policy/routing additions (`port-2`–`port-4` and remaining policy rules/VRFs
omitted). `isis.global.config.instance` is set under
`isis_instance_enabled_required`; `isis.levels.level.config.enabled`
(`isis_level_enabled`) is omitted; `/interfaces/interface/config/description`
in the YAML coverage below is inherited from baseline setup.*

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "enabled": true,
          "name": "Ethernet1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "Ethernet1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.1",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::192:0:2:1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8::192:0:2:1"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              }
            }
          ]
        }
      },
      {
        "config": {
          "enabled": true,
          "name": "Loopback0",
          "type": "iana-if-type:softwareLoopback"
        },
        "name": "Loopback0",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "203.0.113.11",
                        "prefix-length": 32
                      },
                      "ip": "203.0.113.11"
                    }
                  ]
                },
                "config": {
                  "enabled": true
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::203:0:113:1",
                        "prefix-length": 128
                      },
                      "ip": "2001:db8::203:0:113:1"
                    }
                  ]
                },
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
                "interface-id": "Ethernet1",
                "interface-ref": {
                  "config": {
                    "interface": "Ethernet1",
                    "subinterface": 0
                  }
                }
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "vrf_selection_policy_c",
                  "type": "VRF_SELECTION_POLICY"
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
                    "as": 65501,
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
                        "enabled": true,
                        "neighbor-address": "203.0.113.10",
                        "peer-as": 65501,
                        "peer-group": "BGP-PEER-GROUP1"
                      },
                      "neighbor-address": "203.0.113.10",
                      "transport": {
                        "config": {
                          "local-address": "203.0.113.11"
                        }
                      }
                    }
                  ]
                },
                "peer-groups": {
                  "peer-group": [
                    {
                      "config": {
                        "peer-as": 65501,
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
                        "interface-id": "Ethernet1"
                      },
                      "interface-id": "Ethernet1",
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "openconfig-isis-types:IPV4",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV4",
                                    "enabled": true,
                                    "metric": 200,
                                    "safi-name": "openconfig-isis-types:UNICAST"
                                  },
                                  "safi-name": "openconfig-isis-types:UNICAST"
                                },
                                {
                                  "afi-name": "openconfig-isis-types:IPV6",
                                  "config": {
                                    "afi-name": "openconfig-isis-types:IPV6",
                                    "enabled": true,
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
## Config Parameter Coverage

*   network-instances/network-instance/name
*   network-instances/network-instance/policy-forwarding/policies/policy/policy-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/sequence-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/post-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-fallback-network-instance

## Telemetry Parameter Coverage

*   network-instances/network-instance/name
*   network-instances/network-instance/policy-forwarding/policies/policy/policy-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/sequence-id
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/protocol
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/dscp-set
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/source-address
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/post-network-instance
*   network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/decap-fallback-network-instance

## OpenConfig Path and RPC Coverage
```yaml
paths:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/state/mac-address:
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
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/dst-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/src-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/state/decapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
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
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/enabled:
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

-   vRX

*(Use `FFF` or `MFF` when the virtual platform does not support gRIBI
`RIB_AND_FIB_ACK` or ASIC-level IP-in-IP backup NHG TTL propagation.)*
