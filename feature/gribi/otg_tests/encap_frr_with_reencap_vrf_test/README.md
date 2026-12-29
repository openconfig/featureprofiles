# TE-16.3: encapsulation FRR scenarios

## Summary

Test FRR behaviors with encapsulation scenarios.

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
} // fallback route to redirect to DEFAULT VRF
NHG#1003 (DEFAULT VRF) {
  {NH#1003, DEFAULT VRF}
}
NH#1003 -> {
  network_instance: "DEFAULT"
}

IPv4Entry {138.0.11.0/24 (ENCAP_TE_VRF_A)} -> NHG#101 (DEFAULT VRF) -> {
  {NH#101, DEFAULT VRF, weight:1},
  {NH#102, DEFAULT VRF, weight:3},
  backup_next_hop_group: 2001 // fallback to DEFAULT VRF
}

NHG#2001 (DEFAULT VRF) {
  {NH#2001, DEFAULT VRF}
}
NH#2001 -> {
  network_instance: "DEFAULT"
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
  backup_next_hop_group: 3000 // Go to REPAIR VRF
}
IPv4Entry {192.0.2.101/32 (DEFAULT VRF)} -> NHG#11 (DEFAULT VRF) -> {
  {NH#11, DEFAULT VRF, weight:1,mac_address:magic_mac_1, interface-ref:dut-port-2-interface},
  {NH#12, DEFAULT VRF, weight:3,mac_address:magic_mac_2, interface-ref:dut-port-2-interface},
}
IPv4Entry {192.0.2.102/32 (DEFAUlT VRF)} -> NHG#12 (DEFAULT VRF) -> {
  {NH#13, DEFAULT VRF, weight:2,mac_address:magic_mac_3, interface-ref:dut-port-2-interface},
}

NHG#3000 (DEFAULT VRF) {
  {NH#3000, DEFAULT VRF}
}
NH#3000 -> {
  network_instance: "REPAIR"
}

IPv4Entry {203.0.113.1/32 (REPAIR)} -> NHG#1000 (DEFAULT VRF) -> {
  {NH#1000, DEFAULT VRF}
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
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
  backup_next_hop_group: 3000 // Go to REPAIR VRF
}

IPv4Entry {192.0.2.104/32 (DEFAULT VRF)} -> NHG#14 (DEFAULT VRF) -> {
  {NH#15, DEFAULT VRF, weight:1,mac_address:magic_mac_1, interface-ref:dut-port-3-interface},
}

IPv4Entry {203.0.113.2/32 (REPAIR)} -> NHG#1001 (DEFAULT VRF) -> {
  {NH#1001, DEFAULT VRF}
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
NHG#1001 (DEFAULT VRF) {
  {NH#1001, DEFAULT VRF},
  {NH#1003, DEFAULT VRF}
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
NH#1003 -> {
  decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.0.113.102"
    src_ip: "ipv4_outer_src_222"
  }
  network_instance: "TE_VRF_222"
}

IPv4Entry {203.0.113.101/32 (TE_VRF_222)} -> NHG#4 (DEFAULT VRF) -> {
  {NH#5, DEFAULT VRF, weight:1,ip_address=192.0.2.105},
  backup_next_hop_group: 2000 // decap and fallback to DEFAULT VRF
}
IPv4Entry {203.0.113.102/32 (TE_VRF_222)} -> NHG#4 (DEFAULT VRF) -> {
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
| `LayoutBaseline` (Test-1..9) | NH#11 (M1), NH#12 (M2), NH#13 (M3) | NH#15 (M1) | NH#14 (M1), NH#16 (M2) |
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

Unless otherwise specified, all the tests below should use traffic with
`dscp_encap_a_1`.

#### Baseline AFT telemetry validation

Before running the scenarios below, install the baseline gRIBI AFTs and
validate via gNMI that:

1.  The IPv4Entry `138.0.11.0/24` in `ENCAP_TE_VRF_A` is present and points
    to a next-hop-group.
2.  Every next-hop in that next-hop-group (NH#101 and NH#102) reports
    `next-hop/state/encapsulate-header` as `IPV4`.
3.  Every next-hop in that next-hop-group reports
    `next-hop/state/origin-protocol` as `GRIBI`.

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
    `203.0.113.100` (`magic_mac_1`, 25%) and `203.0.113.101` or `203.0.113.102`
    (`magic_mac_2`, 75% combined) per the weights, with `203.0.113.101` and
    `203.0.113.102` both valid for the `TE_VRF_222` backup path.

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

1.  In `ENCAP_TE_VRF_A`, Add an 0/0 static route pointing to the DEFAULT VRF
    using gNMI.
2.  Send traffic with destination address 20.0.0.1, which should produce no
    match in `ENCAP_TE_VRF_A`.
3.  Validate that the traffic is routed per the BGP-ISIS routes (in the DEFAULT
    VRF) out of DUT port-1.

#### Test-8, no match in TE_VRF_222

Tests that if the re-encaps point to tunnels that do not exist, then the traffic
should be routed to the `DEFAULT` VRF for further lookup.

1.  Update `NHG#1000` and `NHG#1001` to the following:

```
NHG#1000 (Default VRF) { {NH#1000, DEFAULT VRF} }

NH#1000 -> {
  decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.100.113.100" // This route does not exist in TE_VRF_222
    src_ip: "ipv4_outer_src_222"
  }
  network_instance: "TE_VRF_222"
}

NHG#1001 (Default VRF) { {NH#1001, DEFAULT VRF} }

NH#1001 -> {
  decapsulate_header: OPENCONFIGAFTTYPESDECAPSULATIONHEADERTYPE_IPV4
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.100.113.101" // This route does not exist in TE_VRF_222
    src_ip: "ipv4_outer_src_222"
  }
  network_instance: "TE_VRF_222"
}
```

1.  Using `LayoutBaseline`, shut down port-2 and port-3.
2.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the DEFAULT VRF.

#### Test-9, no match in TE_VRF_111

Tests that if the primary encaps point to tunnels that do not exist, then the
traffic should be routed to the `DEFAULT` VRF for further lookup.

1.  Update NHG#101 to the following:

```
NHG#101 (DEFAULT VRF) -> {
  {NH#101, DEFAULT VRF, weight:1},
  {NH#102, DEFAULT VRF, weight:3},
  backup_next_hop_group: 2001 // fallback to DEFAULT VRF
}

NH#101 -> {
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.100.113.1" // This route does not exist in TE_VRF_111
    src_ip: "ipv4_outer_src_111"
  }
  network_instance: "TE_VRF_111"
}
NH#102 -> {
  encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
  ip_in_ip {
    dst_ip: "203.100.113.2" // This route does not exist in TE_VRF_111
    src_ip: "ipv4_outer_src_111"
  }
  network_instance: "TE_VRF_111"
}
```

2.  Using `LayoutBaseline`, shut down port-2 and port-3.
3.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the DEFAULT VRF.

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
leak and switches to `NH#14` (via `REPAIR_VRF`) only after that final primary
link goes down, while Tunnel 2 primary `NH#15` stays active on port-4.

1.  Validate baseline: port-2 `15/64` (`NH#12` 20%, `NH#13` 80%), port-3 `1/64`
    (`NH#11`, `NH#16` = 0), port-4 `48/64` (`NH#15`, `NH#14` = 0).
2.  **Step 1 (3->1):** Shut down port-2 (`NH#12` and `NH#13`, 23.44%). Validate
    `[0, 0, 0.25, 0.75]`: port-3 carries `NH#11` (100%, `NH#16` = 0), and port-4
    carries `NH#15` (100%) with strictly 0 packets on `NH#14`.
3.  **Step 2 (1->0):** Keeping port-2 down and without flushing gRIBI, also shut
    down port-3 (`NH#11`). Validate `[0, 0, 0, 1]`: port-4 carries `NH#14`
    (`203.0.113.100`, `magic_mac_1`, 25%) and `NH#15` (`203.0.113.2`,
    `magic_mac_2`, 75%). Under `encap_tunnel_shut_backup_nhg_zero_traffic`,
    expect `NH#14` = 0 and `NH#15` = 100% on port-4.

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
    *   Under `encap_tunnel_shut_backup_nhg_zero_traffic`, expect `[1, 0, 0, 0]`
        unencapsulated on port-1.

#### Backup independence: T1 primary and backup unviable, T2 backup viable

Uses `LayoutBackupIndepB` to verify the symmetric case where Tunnel 1 loses both
primary and backup while Tunnel 2's backup stays UP.

1.  Validate baseline: port-2 `25%` (`NH#11:NH#12:NH#13 = 1:3:12`), port-3 `75%`
    (`NH#15`, `NH#14` = 0).
2.  Shut down port-2 and port-3. Validate `[0.25, 0, 0, 0.75]`: port-4 carries
    Tunnel 2 backup `NH#16` (`203.0.113.101` or `203.0.113.102`, `magic_mac_2`),
    and port-1 carries unencapsulated Tunnel 1 fallback traffic.
    *   Under `reduced_ecmp_set_on_mixed_encap_decap_nh`, expect `[0, 0, 0, 1]`
        on port-4 (`NH#16`).
    *   Under `encap_tunnel_shut_backup_nhg_zero_traffic`, expect `[1, 0, 0, 0]`
        unencapsulated on port-1.

### Cleanup

*   Each subtest registers a `t.Cleanup` handler that brings all ports shut down
    during the subtest back UP in one operation and verifies their DUT
    `OperStatus` returns to `UP`.
*   Each per-port OTG capture is stopped idempotently after traffic completes
    (and guarded by `t.Cleanup`) and parsed in memory via `pcapgo` without
    writing temporary PCAP files.
*   At the end of `TestEncapFrr`, a deferred `gRIBI.Flush` clears all programmed
    gRIBI entries before stopping the gRIBI client.

  #### Canonical OC
```json
{}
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
  /interfaces/interface/state/oper-status:
  /network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/origin-protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/decap-fallback-network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/state/dscp-set:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
  gribi:
    gRIBI.Flush:
    gRIBI.Get:
    gRIBI.Modify:
```

## Required DUT platform

-   vRX

## Canonical OC
```json
{}
```   
