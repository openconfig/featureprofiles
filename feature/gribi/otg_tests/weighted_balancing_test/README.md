# TE-3.2: Traffic Balancing According to Weights

## Canonical OC

```json
{}
```

# Summary

Ensure that traffic splits within a `NextHopGroup` are correctly honoured.

# Procedure

*   Configure ATE port-1 connected to DUT port-1 (`/30` untagged), and ATE
    ports 2-4 connected to DUT ports 2-4 using 802.1Q VLAN subinterfaces (`/30`
    each: 3 VLANs on port-2, 2 VLANs on port-3, 2 VLANs on port-4) to host 7
    distinct next-hop IPs and MACs across ports 2-4. Connect to gRIBI with
    persistence `PRESERVE`, make it become leader and flush all entries before
    each case.

*   Via gRIBI, install an `IPv4Entry` for 203.0.113.0/24 pointing to a
    `NextHopGroup` id 10.

*   Install next-hops corresponding to ATE ports 2-4 from the DUT mapped
    to IPv4 addresses, e.g., 192.0.2.6/30 corresponding to ATE port 2 VLAN 10.
    For the following cases, verify per-port traffic distribution and—when
    multiple next hops share a physical egress port—per-next-hop traffic
    distribution via OTG destination MAC egress tracking (ensuring traffic with
    sufficient entropy - mixed IPv4 source and destination ports):

    *   With NHG 10 containing 1 next hop, 100% of traffic is forwarded to the
        installed next-hop.
    *   With NHG 10 containing 2 next hops with no associated weights assigned,
        50% of traffic is forwarded to each next-hop.
    *   With NHG 10 containing 3 next hops across ports 2-4 with no associated
        weights assigned, 33.33% of traffic is forwarded to each next-hop.
    *   With NHG 10 containing 7 next hops across ports 2-4 (3 on port 2, 2 on
        port 3, 2 on port 4) with no associated weights assigned, 14.29% of
        traffic is forwarded to each next-hop (verified per next-hop MAC via
        egress tracking as well as 42.86% on port 2, 28.57% on port 3, 28.57% on
        port 4).
    *   With NHG 10 containing 2 next-hops, specify and validate the following
        ratios:

        *   Weight 1:1 - 50% per-NH.
        *   Weight 2:1 - 66% traffic to NH1, 33% to NH2.
        *   Weight 9:1 - 90% traffic to NH1, 10% to NH2.
        *   Weight 31:1 - ~96.9% traffic to NH1, ~3.1% to NH2.
        *   Weight 63:1 - ~98.4% traffic to NH1, ~1.6% to NH2.

*   Validate that weights of:

    *   <64K are supported
    *   \>64K are correctly balanced if the device supports it.

*   With NHG10 containing 3 next-hops across ports 2-4, with a weight of 1
    assigned to each, sequentially remove each next-hop by turning down the port
    at the ATE (invalidates nexthop), ensure that traffic is rebalanced across
    remaining NHs until only one NH remains.

# Telemetry Parameter Coverage

*   TODO:
    /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight

# Protocol/RPC

*   gRIBI:
    *   Modify()
        *   ModifyRequest:
            *   AFTOperation:
                *   next\_hop\_group
                    *   NextHopGroupKey: id
                    *   NextHopGroup: weight

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
```
