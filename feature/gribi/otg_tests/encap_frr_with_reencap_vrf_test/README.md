# TE-16.3: encapsulation FRR scenarios

## Summary

Test FRR behaviors with encapsulation scenarios.

## Topology

-   ATE port-1 <------> port-1 DUT (bidirectional: test ingress + IS-IS/iBGP + DEFAULT VRF fallback egress)
-   DUT port-2 <------> port-2 ATE (Tunnel 1 primary egress in baseline LayoutToday: NH#11..13 via magic_mac..magic_mac_3; shifted across port2/port3/port4 in partial-primary and backup-independence layouts)
-   DUT port-3 <------> port-3 ATE (Tunnel 2 primary egress in baseline LayoutToday: NH#15; hosts NH#11 or NH#14/NH#16 in alternate layouts)
-   DUT port-4 <------> port-4 ATE (shared backup egress in baseline LayoutToday: NH#14 via magic_mac, NH#16 via magic_mac_2; hosts NH#15 in partialPrimary1of3)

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

# Magic destination MAC addresses
* magic_mac = 02:00:00:00:00:01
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
  {NH#11, DEFAULT VRF, weight:1,mac_address:magic_mac, interface-ref:dut-port-2-interface},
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
  {NH#14, DEFAULT VRF, weight:1,mac_address:magic_mac, interface-ref:dut-port-4-interface},
}

// 203.0.113.2 is the tunnel IP address. Note that the NHG#3 is different than NHG#1.

IPv4Entry {203.0.113.2/32 (TE_VRF_111)} -> NHG#3 (DEFAULT VRF) -> {
  {NH#4, DEFAULT VRF, weight:1,ip_address=192.0.2.104},
  backup_next_hop_group: 3000 // Go to REPAIR VRF
}

IPv4Entry {192.0.2.104/32 (DEFAULT VRF)} -> NHG#14 (DEFAULT VRF) -> {
  {NH#15, DEFAULT VRF, weight:1,mac_address:magic_mac, interface-ref:dut-port-3-interface},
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

*   Install a BGP route resolved by ISIS in default VRF to route 138.0.11.8
    traffic out of bidirectional DUT port-1.

## Procedure

At the start of each of the following scenarios, ensure:

*   All ports are up and baseline is reset as above (for the active 4-link layout).
*   Send packets to DUT port-1. The outer v4 header has the destination
    addresses 138.0.11.8.
*   Validate that traffic is encapsulated to 203.0.113.1 and 203.0.113.2, and is
    distributed per the hierarchical weights (25% on DUT port-2 across
    magic_mac, magic_mac_2, magic_mac_3 in 1:3:12 ratio and 75% on DUT port-3 in
    baseline LayoutToday).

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

1.  Shutdown DUT port-2.
2.  Validate that corresponding traffic that was encapped to 203.0.113.1 should
    now be encapped with 203.0.113.100 out of DUT port-4 (25%), while 75%
    continues out of DUT port-3.

#### Test-2, primary and backup encap unviable for single tunnel

Tests that if the primary NHGs of both the encap tunnel and its backup tunnel
are unviable, then the traffic for that tunnel is not encapped. Instead, that
fraction of traffic should be forwarded according to the BGP/IS-IS routes in the
DEFAULT VRF.

1.  Shutdown DUT port-2 and port-4.
2.  Validate that corresponding traffic (25% of the total traffic) that was
    encapped to 203.0.113.1 are no longer encapped, and forwarded per BGP-ISIS
    routes (in the default VRF) out of DUT port-1, while 75% continues out of
    DUT port-3.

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

1.  Validate that all traffic is distributed per the hierarchical weights.
2.  Shutdown DUT port-2.
3.  Validate that corresponding traffic (25% of the total traffic) that was
    encapped to 203.0.113.1 are no longer encapped, and forwarded per BGP-ISIS
    routes (in the default VRF) out of DUT port-1, while 75% continues out of
    DUT port-3.

#### Test-4, primary encap unviable but backup encap viable for all tunnels

Tests that if the primary NHG for all encap tunnels are unviable, then the
traffic is re-encaped into the specified backup tunnels. This test ensures that
the device does not withdraw this IPv4Entry and sends this traffic to routing.

1.  Shutdown DUT port-2 and port-3.
2.  Validate on shared backup DUT port-4 that traffic is encapsulated to
    203.0.113.100 (`magic_mac`, 25%), and 203.0.113.101 or 203.0.113.102
    (`magic_mac_2`, 75%) per the weights, with 203.0.113.101 and 203.0.113.102
    both valid for the TE_VRF_222 backup path.

#### Test-5, primary and backup encap unviable for all tunnels

Tests that if the primary NHGs of both the encap tunnel and its backup tunnel
are unviable for all tunnels in the encap NHG, then the traffic for that cluster
prefix is not encapped. Instead, that traffic should be forwarded according to
the BGP/IS-IS routes in the DEFAULT VRF. This stresses the double failure
handling, and ensures that the fallback to DEFAULT is activated through the
backup NHGs of the tunnels instead of withdrawing the IPv4Entry.

1.  Shutdown DUT port-2, port-3, and port-4.
2.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the default VRF.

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

1.  Validate that all traffic is distributed per the hierarchical weights.
2.  Shutdown DUT port-2 and port-3.
3.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the default VRF.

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

1.  Validate that all traffic is distributed per the hierarchical weights.
2.  Shutdown DUT port-2 and port-3.
3.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the default VRF.

#### Test-9, no match in TE_VRF_111

Tests that if the primary encaps point to tunnels that do not exist, then the
traffic should be routed to the `DEFAULT` VRF for further lookup.

1.  Validate that all traffic is distributed per the hierarchical weights.
2.  Update NHG#101 to the following:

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

1.  Validate that all traffic is no longer encapsulated, and is all egressing
    out of DUT port-1 per the BGP-ISIS routes in the default VRF.

#### Partial T1 Primary Loss (2 of 3 NHs unviable & 1 of 3 NHs unviable)

Validate hierarchical wECMP reconvergence when only a subset of Tunnel 1 primary
next-hops (`NH#11..NH#13`) fail, ensuring traffic stays on surviving primary
next-hops rather than spilling to backup:

1.  `partialPrimary2of3` (`LayoutPartial2of3`): place `NH#11` (`magic_mac`) and
    `NH#15` (`magic_mac_2`) on `port3`, and `NH#12..NH#13` on `port2`. Shutdown
    `port2` and validate via `port3` PCAP that `25%` converges onto surviving
    primary `NH#11` (`203.0.113.1`, `magic_mac`) while `75%` remains on
    `NH#15` (`203.0.113.2`, `magic_mac_2`).
2.  `partialPrimary1of3` (`LayoutPartial1of3`): place `NH#11` (`magic_mac`) and
    `NH#16` on `port3`, `NH#12..NH#13` on `port2`, and `NH#14..NH#15` on `port4`.
    Shutdown `port3` and validate via `port2` PCAP (`25%` total, `1:3` ratio
    across `magic_mac_2`/`magic_mac_3`, `0` on `magic_mac`) and `port4` PCAP
    (`75%` on `203.0.113.2`/`magic_mac_2`, `0` backup packets on `203.0.113.100`).

#### Independent Backup Failure Isolation

Validate that Tunnel 1 and Tunnel 2 backup NHGs (`NH#14` vs `NH#16`) operate
independently by separating them across `port3` and `port4` in dedicated
subtest layouts:

1.  `backupIndepT1BkpT2Decap` (`LayoutBackupIndepA`): shut `port2+port3` and
    validate `25%` T1 backup encap (`203.0.113.100`) out of `port4` while `75%`
    T2 traffic decapsulates out of `port1`.
2.  `backupIndepT1DecapT2Bkp` (`LayoutBackupIndepB`): shut `port2+port3` and
    validate `25%` T1 traffic decapsulates out of `port1` while `75%` T2 backup
    encap (`203.0.113.101` / `203.0.113.102`) exits `port4`.

### Cleanup

*   Restore all disabled DUT/ATE interfaces (`port2`, `port3`, `port4`) back to
    the `UP` state via `t.Cleanup` after each subtest and verify operational
    status returns to `UP`.
*   Stop all active OTG packet capture sessions via `defer` / `t.Cleanup` and
    remove temporary PCAP files.
*   Flush all programmed gRIBI AFT entries (IPv4 entries, NextHopGroups, and
    NextHops) across `DEFAULT`, `ENCAP_TE_VRF_A`, `TE_VRF_111`, `TE_VRF_222`,
    and `REPAIR_VRF` via `gRIBI.Flush` to restore the DUT to its baseline
    operational state.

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
