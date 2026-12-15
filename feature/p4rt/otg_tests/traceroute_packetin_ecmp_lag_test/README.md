# P4RT-5.4: Traceroute: PacketIn Egress Port Validation over ECMP and LAG

## Summary

Verify that when a DUT traps IPv4 (`TTL = 1`) and IPv6 (`HopLimit = 1`)
traceroute packets and punts them to a P4Runtime (`P4RT`) controller via
`PacketIn`, the `ingress_port` and `target_egress_port` metadata accurately
identify the exact physical ingress interface and the exact physical egress
member interface that the DUT forwarding plane selects for an identical flow
with `TTL > 1` or `HopLimit > 1`.

Existing P4RT traceroute PacketIn tests validate either a single egress port
(no ECMP or LAG) or aggregate load-balancing distributions over singleton
interfaces. This test closes both failure modes observed in ECMP and LAG
deployments:

1. **Cross-LAG / Cross-NHG egress port mismatch**: A route resolves over an
   ECMP Next-Hop Group spanning multiple aggregate interfaces (`LAG-1` and
   `LAG-2`), and the punted `PacketIn` reports a `target_egress_port` belonging
   to a different aggregate interface than the one actually traversed by the
   identical forwarded flow.
2. **Intra-LAG member port mismatch**: A multi-member aggregate interface
   (`LAG-1` with two active physical members) hashes a flow to one member port
   in hardware, while the punted `PacketIn` reports a different member port of
   the same aggregate interface (for example, defaulting to the first member).

The test validates per-flow `target_egress_port` accuracy for two traffic
types. In both, the ECMP decision is taken at the resolved level of a
recursive lookup, which is where incorrect egress port reporting has been
observed:

* Normal routed dual-stack traffic to prefixes learned over iBGP, whose BGP
  next hop is resolved by IS-IS to an ECMP route across both egress LAGs.
* Tunneled transit traffic (`4in4` and `6in4` IP-in-IP packets) steered via an
  OpenConfig VRF selection policy into a transit VRF that resolves through a
  hierarchical gRIBI chain, where the ECMP split across the egress LAGs
  happens in the Next-Hop Group of the recursively resolved address.

The test also validates `ingress_port` accuracy when traceroute packets arrive
on individual members of a LAG.

## Testbed type

* [`TESTBED_DUT_ATE_4LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Procedure

### Test environment setup

#### Topology

```text
                                 +--- [DUT port-2 (ID 11)] <===> [ATE port-2] ---+
                                 |               (LAG-1: Port-Channel1)          |
[ATE port-1] <===> [DUT port-1] -+--- [DUT port-3 (ID 12)] <===> [ATE port-3] ---+---> [ATE LAG-1]
                    (ID 10)      |
                                 +--- [DUT port-4 (ID 13)] <===> [ATE port-4] -------> [ATE LAG-2]
                                                 (LAG-2: Port-Channel2)
```

* Connect 4 homogeneous links between the DUT and ATE:
  * **Ingress singleton link**: `DUT port connected to ATE port 1` (`port1`)
    `<--->` `ATE port 1`.
  * **Egress LAG-1 (`Port-Channel1`, 2 active physical members)**:
    * `DUT port connected to ATE port 2` (`port2`) `<--->` `ATE port 2`.
    * `DUT port connected to ATE port 3` (`port3`) `<--->` `ATE port 3`.
  * **Egress LAG-2 (`Port-Channel2`, 1 active physical member)**:
    * `DUT port connected to ATE port 4` (`port4`) `<--->` `ATE port 4`.
* Note on topology sizing: `TESTBED_DUT_ATE_4LINKS` is the minimal topology
  that simultaneously exercises both cross-LAG ECMP Next-Hop Group selection
  (`Port-Channel1` vs `Port-Channel2`) and intra-LAG physical member hashing
  (`port2` vs `port3` within `Port-Channel1`).
* On modular (MFF) DUTs, place `port2` and `port3` on different linecards
  where the testbed allows it, so that the two members of `Port-Channel1` are
  owned by different integrated circuits. Incorrect egress port reporting has
  been observed on multi-linecard systems where LAG members span linecards.

#### Addressing, LAG, and P4RT Port Mapping

1. Configure interfaces and LACP aggregate bundles on the DUT via `gNMI.Set`
   (`REPLACE`):
   * `DUT port connected to ATE port 1` (`port1`, subinterface `0`):
     * IPv4: `192.0.2.1/30`, IPv6: `2001:db8:1::1/126`.
     * P4RT port ID (`/interfaces/interface[name=port1]/config/id`): `10`.
   * `DUT port connected to ATE port 2` (`port2`):
     * LAG membership
       (`/interfaces/interface[name=port2]/ethernet/config/aggregate-id`):
       `Port-Channel1`.
     * P4RT port ID (`/interfaces/interface[name=port2]/config/id`): `11`.
   * `DUT port connected to ATE port 3` (`port3`):
     * LAG membership
       (`/interfaces/interface[name=port3]/ethernet/config/aggregate-id`):
       `Port-Channel1`.
     * P4RT port ID (`/interfaces/interface[name=port3]/config/id`): `12`.
   * `DUT port connected to ATE port 4` (`port4`):
     * LAG membership
       (`/interfaces/interface[name=port4]/ethernet/config/aggregate-id`):
       `Port-Channel2`.
     * P4RT port ID (`/interfaces/interface[name=port4]/config/id`): `13`.
   * Aggregate interface `Port-Channel1` (`type = ieee8023adLag`,
     `lag-type = LACP`, `min-links = 1`, subinterface `0`):
     * IPv4: `192.0.2.5/30`, IPv6: `2001:db8:2::1/126`.
   * Aggregate interface `Port-Channel2` (`type = ieee8023adLag`,
     `lag-type = LACP`, `min-links = 1`, subinterface `0`):
     * IPv4: `192.0.2.9/30`, IPv6: `2001:db8:3::1/126`.
   * Configure LACP (`interval = FAST`, `lacp-mode = ACTIVE`) on
     `Port-Channel1` and `Port-Channel2` via
     `/lacp/interfaces/interface/config/name`,
     `/lacp/interfaces/interface/config/interval`, and
     `/lacp/interfaces/interface/config/lacp-mode`.
   * Bind `port1.0`, `Port-Channel1.0`, and `Port-Channel2.0` to the `DEFAULT`
     network instance.
   * Disable LLDP globally (`/lldp/config/enabled = false`) to avoid extraneous
     control packets during capture.
2. Configure the corresponding ATE interfaces and LACP LAGs via OTG:
   * `ATE port 1`: IPv4 `192.0.2.2/30` (gateway `192.0.2.1`), IPv6
     `2001:db8:1::2/126` (gateway `2001:db8:1::1`), MAC `02:00:01:01:01:01`.
   * `ATE LAG-1` (members `ATE port 2` and `ATE port 3`, LACP active): IPv4
     `192.0.2.6/30` (gateway `192.0.2.5`), IPv6 `2001:db8:2::2/126` (gateway
     `2001:db8:2::1`), MAC `02:00:01:01:01:02`.
   * `ATE LAG-2` (member `ATE port 4`, LACP active): IPv4 `192.0.2.10/30`
     (gateway `192.0.2.9`), IPv6 `2001:db8:3::2/126` (gateway
     `2001:db8:3::1`), MAC `02:00:01:01:01:03`.
   * On both `ATE LAG-1` and `ATE LAG-2`, run IS-IS level 2 (point-to-point,
     wide metrics, IPv4 and IPv6 unicast) and advertise the same anycast
     addresses `198.18.255.1/32` and `2001:db8:18f::1/128` with link metric
     `10` from both devices. This makes the DUT's IGP route to these addresses
     ECMP across `Port-Channel1` and `Port-Channel2`.
   * On `ATE LAG-1`, run iBGP (AS `64500`) with the DUT over IPv4
     (`192.0.2.6` to `192.0.2.5`) and IPv6 (`2001:db8:2::2` to
     `2001:db8:2::1`). Advertise `198.18.0.0/24` with BGP next hop
     `198.18.255.1` and `2001:db8:180::/64` with BGP next hop
     `2001:db8:18f::1` (manual next-hop mode). The BGP next hop is not
     directly connected, so the DUT must resolve it recursively through the
     IS-IS ECMP route.
3. Configure the P4RT integrated-circuit node IDs on the DUT:
   * Use `p4rtutils.P4RTNodesByPort` to find the `INTEGRATED_CIRCUIT`
     component that owns each of `port1`, `port2`, `port3`, and `port4`. The
     helper reads `/interfaces/interface/state/hardware-port` for each port,
     reads the immediate `/components/component/state/parent` of that
     hardware port, and keeps the parent only if its
     `/components/component/state/type` is `INTEGRATED_CIRCUIT`. It does not
     walk further up the component tree and silently omits a port whose
     immediate parent is not an integrated circuit, so assert that all four
     ports (`port1` to `port4`) are present in the returned map and fail the
     setup otherwise. On a fixed form factor DUT this is usually a single
     component; on a modular DUT the ports can belong to several components
     on different linecards.
   * Assign each distinct component a unique node ID, starting at `1`, via
     `/components/component[name=<IC>]/integrated-circuit/config/node-id`.
     The P4RT port IDs (`10` to `13`) are unique across the whole DUT, so
     `PacketIn` metadata can be compared regardless of which component sends
     the message.
4. Validate interface, LACP, and P4RT mapping readiness via `gNMI.Subscribe`
   (`ON_CHANGE` / streaming watch, avoiding static sleeps):
   * Confirm `/interfaces/interface/state/oper-status` is `UP` for `port1`,
     `port2`, `port3`, `port4`, `Port-Channel1`, and `Port-Channel2`.
   * Confirm LACP members `port2`, `port3` (under `Port-Channel1`) and `port4`
     (under `Port-Channel2`) report `collecting = true`, `distributing = true`,
     and `synchronization = IN_SYNC` under
     `/lacp/interfaces/interface/members/member/state/`.
   * Confirm `/components/component[name=<IC>]/integrated-circuit/state/node-id`
     reflects the assigned node ID for every component found in step 3, and
     `/interfaces/interface/state/id` reflects `10`, `11`, `12`, and `13` on
     `port1`, `port2`, `port3`, and `port4`, respectively.
5. Configure routing in the `DEFAULT` network instance:
   * IS-IS level 2 on `Port-Channel1` and `Port-Channel2` (point-to-point,
     wide metrics, IPv4 and IPv6 unicast). Platforms that carry IPv6 in a
     single IS-IS topology may use the `isis_single_topology_required`
     deviation, and platforms that need the `<interface>.<subinterface>`
     format for IS-IS `interface-id` may use the
     `interface_ref_interface_id_format` deviation.
   * Set the same IS-IS level 2 metric, `10`, for IPv4 and IPv6 unicast on
     both `Port-Channel1` and `Port-Channel2`
     (`.../isis/interfaces/interface/levels/level/afi-safi/af/config/metric`).
     `Port-Channel1` has twice the bandwidth of `Port-Channel2`, so a DUT
     that derives the IS-IS metric from interface bandwidth would otherwise
     prefer `Port-Channel1` and remove the ECMP split that the test needs.
     Platforms that do not support the interface `afi-safi` container
     (`isis_interface_afi_unsupported`) keep their default interface metric,
     which must still be equal on both LAGs; platforms that need the
     interface address families to be enabled explicitly use
     `missing_isis_interface_afi_safi_enable`. The AFT check below confirms
     the resulting ECMP.
   * iBGP (local AS `64500`, router-id `192.0.2.1`) with neighbors
     `192.0.2.6` (`IPV4_UNICAST`) and `2001:db8:2::2` (`IPV6_UNICAST`), peer
     AS `64500`, and `default-import-policy = ACCEPT_ROUTE` on each
     neighbor's address family so the advertised prefixes are accepted
     without a routing policy.
   * Reverse-direction static routes toward `ATE port 1` (used by
     `P4RT-5.4.5`): `198.18.2.0/24` -> next hop `192.0.2.2` and
     `2001:db8:182::/64` -> next hop `2001:db8:1::2`. Both next hops are
     directly connected, so no recursive resolution (`recurse`) is needed and
     the leaf is left at its default.
   * The test destinations (`198.18.0.0/24`, `2001:db8:180::/64`,
     `198.18.2.0/24`, and `2001:db8:182::/64`) do not overlap the tunnel source
     address used by the tunneled transit subtests (`198.51.100.111`), so
     reverse-path checks on `port1` cannot drop tunneled probes.
   * Start OTG protocols and wait for IPv4 ARP and IPv6 ND resolution on all
     ATE links before sending traffic.
   * Verify via `gNMI.Subscribe` (`ON_CHANGE`):
     * IS-IS adjacencies on `Port-Channel1` and `Port-Channel2` reach `UP` on
       `/network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state`.
     * Both BGP neighbors reach `ESTABLISHED` on
       `/network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state`.
     * `198.18.0.0/24` and `2001:db8:180::/64` are present in the `DEFAULT`
       AFT (`.../afts/ipv4-unicast/ipv4-entry/state/prefix` and
       `.../afts/ipv6-unicast/ipv6-entry/state/prefix`).
     * Following `state/next-hop-group` from the AFT entry for
       `198.18.255.1/32` (and `2001:db8:18f::1/128`) to
       `.../afts/next-hop-groups/next-hop-group[id=<reported id>]` and its
       next hops, the group contains exactly two next hops, checked through
       `.../afts/next-hops/next-hop/state/ip-address`:
       * IPv4: the two addresses are exactly `192.0.2.6` and `192.0.2.10`.
       * IPv6: IS-IS uses link-local next hops for IPv6 (RFC 5308), not the
         global addresses `2001:db8:2::2` and `2001:db8:3::2`. Expect two
         distinct addresses in `fe80::/10`, which must equal the
         `.../adjacencies/adjacency/state/neighbor-ipv6-address` values of
         the IS-IS adjacencies on `Port-Channel1` and `Port-Channel2`.
       * The `.../afts/next-hops/next-hop/interface-ref/state/interface`
         values are `Port-Channel1` and `Port-Channel2`. Platforms that do
         not report the interface name in AFT skip the interface check via
         the `skip_interface_name_check` deviation; the IP address checks
         still apply.
       * Next-hop-group IDs are read from the AFT, never assumed.
6. Configure the non-default transit network instance:
   * Create network instance `TE_VRF_111` (`type = L3VRF`) via
     `/network-instances/network-instance[name=TE_VRF_111]/config/name` and
     `/network-instances/network-instance[name=TE_VRF_111]/config/type`.
   * The VRF selection policy that steers tunneled transit traffic into
     `TE_VRF_111` is not applied during environment setup. It is configured
     and applied only inside the tunneled transit subtests (`P4RT-5.4.3` and
     `P4RT-5.4.4`), as described in
     [Tunneled transit prerequisites](#tunneled-transit-prerequisites), so
     that the normal routed subtests (`P4RT-5.4.1` and `P4RT-5.4.2`) exercise
     plain `DEFAULT` network instance forwarding without any policy-forwarding
     lookup.
7. Establish P4RT and gRIBI sessions:
   * For every node ID assigned in step 3, connect a primary P4RT client
     (`device_id = <node ID>`, with an election ID higher than any election
     ID already used on that device), complete
     `MasterArbitrationUpdate`, commit `wbb.p4info.pb.txt` via
     `P4Runtime.SetForwardingPipelineConfig` (`action = VERIFY_AND_COMMIT`),
     and program the two traceroute trap rules in `acl_wbb_ingress_table` via
     `P4Runtime.Write` (`Update.Type = INSERT`). Build the table entries with
     the shared helper `p4rtutils.ACLWbbIngressTableEntryGet` from
     [p4rtutils](https://github.com/openconfig/featureprofiles/blob/main/internal/p4rtutils/p4rtutils.go)
     (the same helper used by `P4RT-5.1` and `P4RT-5.3`) rather than
     hardcoding P4Info match field IDs. The two entries are:
     * IPv4 traceroute trap: `is_ipv4 = 0x1`, `ttl = 0x1` (`mask = 0xFF`),
       `priority = 1`, action `acl_wbb_ingress_trap`.
     * IPv6 traceroute trap: `is_ipv6 = 0x1`, `ttl = 0x1` (`mask = 0xFF`),
       `priority = 1`, action `acl_wbb_ingress_trap`.
   * `PacketIn` messages are collected from the stream channels of all
     connected devices.
   * Connect a primary gRIBI client (`SINGLE_PRIMARY`, `PRESERVE`,
     `RIB_AND_FIB_ACK`) and become leader with an election ID one higher than
     the current election ID reported by the DUT (for example, with the
     `gribi.BecomeLeader` helper), rather than a hardcoded value, so the
     client becomes primary even if an earlier session used a higher ID.
     To start from a clean AFT state, run `gRIBI.Flush` on `TE_VRF_111`
     first and then on `DEFAULT`, because entries in `TE_VRF_111` reference
     Next-Hop Groups in `DEFAULT`.
   * Installing the TTL 1 / HopLimit 1 trap rules must not disturb the DUT's
     own control plane. After the trap rules are installed, re-confirm that
     both BGP sessions are still `ESTABLISHED` and both IS-IS adjacencies are
     still `UP`, and repeat this check at the start of every subtest.

### PacketIn validation rules

The following rules apply to every subtest below.

* **Dedicated probe source MAC:** All probes in `P4RT-5.4.1` to `P4RT-5.4.4`
  use source MAC `00:01:00:02:00:03`. `P4RT-5.4.5` uses `00:01:00:02:00:12`
  for probes sent on `ATE port 2` and `00:01:00:02:00:13` for probes sent on
  `ATE port 3`. Only `PacketIn` messages whose payload carries one of these
  source MACs are treated as probe `PacketIn` messages. Others (for example,
  IS-IS, BGP, or neighbor discovery packets) are ignored.
* **Flow correlation:** Decode the payload of every probe `PacketIn` and
  identify the probe flow it belongs to using the flow key defined by the
  subtest (for example, destination IP, TCP source port, and IPv6 Flow Label;
  or outer destination IP and inner TCP source port for tunneled probes).
  Compare the `ingress_port` and `target_egress_port` metadata of each
  `PacketIn` against the expected values **for that specific flow**, never
  against the set of ports seen across all flows.
* **Unmatched messages:** A probe `PacketIn` that does not match any flow key
  defined by the running subtest fails the subtest.
* **DUT ingress counters:** Before and after each `TTL = 1` / `HopLimit = 1`
  transmission, read `/interfaces/interface/state/counters/in-pkts` on the
  DUT ingress port(s) of the subtest. Counters are streamed with a
  `TARGET_DEFINED` or `SAMPLE` subscription (not `ON_CHANGE`). Do not wait
  for the counter to stop changing: LACP `FAST` (1 packet per second) and
  IS-IS and BGP packets keep it incrementing on the `Port-Channel1` members
  used in `P4RT-5.4.5`. Instead, use `gNMI.Watch` on that subscription until
  `in-pkts >= baseline + expectedProbes` (with a timeout, for example `60`
  seconds; a timeout fails the check). This proves the probes reached the
  DUT, so any missing `PacketIn` is a DUT failure rather than an ATE
  transmit problem.
* **Leak checks:** The "`0` probe packets leak" checks use the OTG per-flow
  receive counters. Every `TTL = 1` / `HopLimit = 1` probe flow has flow
  metrics enabled and lists as receive ports the ATE ports a leaked probe
  would reach (`ATE port 2`, `ATE port 3`, and `ATE port 4` for
  `P4RT-5.4.1` to `P4RT-5.4.4`; `ATE port 1` for `P4RT-5.4.5`). After
  traffic stops, each probe flow must report receive `in-pkts == 0`
  (`InPkts == 0`). When capture is available, the capture must also
  contain `0` probe packets.
* **Delivery tolerance:** Control-plane rate limiting can drop a small number
  of punted packets. A subtest meets the delivery requirement when at least
  `158` of the `160` transmitted `TTL = 1` / `HopLimit = 1` probes
  (`98.75%`) are received as probe `PacketIn` messages **and** at least `3`
  of the `5` probes of every individual flow are received.
* **Strict metadata:** Every probe `PacketIn` that matches a flow must carry
  both `ingress_port` (`metadata_id = 1`) and `target_egress_port`
  (`metadata_id = 2`), and both values must equal the expected values for its
  flow. A single mismatching `PacketIn` fails the subtest, regardless of the
  delivery tolerance.
* **Egress ground truth without capture:** `P4RT-5.4.1` to `P4RT-5.4.4`
  determine each flow's physical egress port from OTG packet capture on
  `ATE port 2`, `ATE port 3`, and `ATE port 4`. If the ATE cannot capture on
  LAG member ports, transmit the `TTL = 64` / `HopLimit = 64` flows one at a
  time instead, with at least `100` packets per flow (for example, `100`
  packets at `100 pps`) so the flow clears control-plane background traffic
  (LACP, IS-IS, and BGP). Take `P_actual` as the DUT port (`port2`, `port3`,
  or `port4`) whose `/interfaces/interface/state/counters/out-pkts` increased
  by at least that flow's packet count, while each of the other two ports
  increased by less than `10%` of it.

### P4RT-5.4.1 - Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv4 ECMP over LAGs

This subtest validates that P4RT `PacketIn` metadata accurately reports the
exact physical egress port for normal IPv4 unicast packets routed in the
`DEFAULT` network instance to `198.18.0.0/24`. That prefix is learned over
iBGP with next hop `198.18.255.1`, which IS-IS resolves to an ECMP route
across `Port-Channel1` (2 members) and `Port-Channel2` (1 member).

* Step 1 - Define deterministic IPv4 probe flows
  * Construct `32` distinct IPv4 TCP flows `f_1 .. f_32` from `ATE port 1`
    with source MAC `00:01:00:02:00:03`, source IP `192.0.2.2`, DSCP `19`
    (TOS `0x4C`, the traffic class used by production traceroute probes), TCP
    destination port `3896`, a unique destination IP `198.18.0.i`
    (`198.18.0.1 .. 198.18.0.32`), and a unique TCP source port `3888 + i`
    (`3889 .. 3920`).
  * Varying both the destination IP (L3) and the TCP source port (L4) keeps
    each flow uniquely identifiable by its 5-tuple and provides hash entropy
    for implementations whose default ECMP or LAG hash excludes L4 fields, and
    reduces the risk of hash polarization between the ECMP stage
    (`Port-Channel1` vs `Port-Channel2`) and the LAG member stage (`port2` vs
    `port3`).
* Step 2 - Establish data-plane egress port ground truth (`TTL = 64`)
  * Enable OTG packet capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`
    (with guaranteed capture stop cleanup).
  * Transmit `10` packets per flow `f_i` (`320` packets total, frame size `256`
    bytes, rate `100 pps`) from `ATE port 1` with `IPv4 TTL = 64`.
  * Stop traffic and capture, parse the received PCAPs on `ATE port 2`,
    `ATE port 3`, and `ATE port 4`, and map each flow `f_i` to its observed
    physical egress port `P_actual(f_i)` (`port2` -> P4RT ID `11`, `port3` ->
    P4RT ID `12`, or `port4` -> P4RT ID `13`).
  * Verify `0%` packet loss across all `32` flows, verify that every packet of
    a given flow `f_i` consistently egresses the same single physical port,
    and verify that the `32` flows exercise **all three physical egress ports**
    (`ATE port 2`, `ATE port 3`, and `ATE port 4`), confirming coverage of both
    inter-LAG ECMP (`Port-Channel1` vs `Port-Channel2`) and intra-LAG member
    hashing (`port2` vs `port3`).
* Step 3 - Transmit identical IPv4 traceroute probe flows (`TTL = 1`)
  * Drain any stale `PacketIn` messages from the P4RT stream channels and
    record the `in-pkts` counter of `port1`.
  * Start OTG packet capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `f_i` (`160` packets total, frame size `256`
    bytes, rate `50 pps`) from `ATE port 1` using the **exact same L2/L3/L4
    headers** as Step 2 (`src MAC = 00:01:00:02:00:03`, `src IP = 192.0.2.2`,
    `dst IP = 198.18.0.i`, `DSCP = 19`, `TCP dst port = 3896`,
    `TCP src port = 3888 + i`), changing only **`IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); ingress port:
  `port1`; flow key: destination IP and TCP source port)
  * **Pass**:
    * The `in-pkts` counter of `port1` increased by at least `160`.
    * The delivery requirement is met, and every probe `PacketIn` carries
      `IPv4 TTL == 1` in its payload.
    * `0` `TTL = 1` probe packets are forwarded out of `ATE port 2`,
      `ATE port 3`, or `ATE port 4`.
    * Every probe `PacketIn` reports `ingress_port == "10"`.
    * For **every flow `f_i` (`i = 1 .. 32`)**, every `PacketIn` of that flow
      reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(f_i)` recorded in Step 2 (exact match on both LAG selection
      and physical member port within `Port-Channel1`).
  * **Fail**:
    * Any `PacketIn` of flow `f_i` reports a `target_egress_port` that differs
      from `P_actual(f_i)` (either wrong LAG or wrong member port within
      `Port-Channel1`), any probe `PacketIn` is missing metadata or matches no
      flow, the delivery or counter requirement is not met, or any `TTL = 1`
      packet leaks out an egress port.

### P4RT-5.4.2 - Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv6 ECMP over LAGs

This subtest is the IPv6 counterpart to `P4RT-5.4.1`, verifying per-flow
`target_egress_port` accuracy for normal IPv6 unicast flows to
`2001:db8:180::/64`, learned over iBGP with next hop `2001:db8:18f::1`, which
IS-IS resolves to an ECMP route across both LAGs, when `HopLimit = 1`.

* Step 1 - Define deterministic IPv6 probe flows
  * Construct `32` distinct IPv6 TCP flows `g_1 .. g_32` from `ATE port 1`
    with source MAC `00:01:00:02:00:03`, source IPv6 `2001:db8:1::2`, Traffic
    Class `0x4C`, TCP destination port `3896`, a unique destination IPv6
    `2001:db8:180::<i in hex>` (`2001:db8:180::1 .. 2001:db8:180::20`), a
    unique TCP source port `3888 + i` (`3889 .. 3920`), and a unique IPv6 Flow
    Label `48800 + i` (`48801 .. 48832`).
  * Varying the destination IPv6 address, TCP source port, and Flow Label
    mirrors IPv6 traceroute entropy and provides hash diversity even on
    implementations whose default hash excludes L4 fields or the Flow Label.
* Step 2 - Establish data-plane egress port ground truth (`HopLimit = 64`)
  * Enable OTG packet capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`
    (with guaranteed capture stop cleanup).
  * Transmit `10` packets per flow `g_i` (`320` packets total, frame size `256`
    bytes, rate `100 pps`) from `ATE port 1` with `IPv6 HopLimit = 64`.
  * Stop traffic and capture, parse the received PCAPs, and record the observed
    physical egress port `P_actual(g_i)` for every flow `g_i`.
  * Verify `0%` packet loss, per-flow egress consistency, and that all three
    physical egress ports (`ATE port 2`, `ATE port 3`, and `ATE port 4`)
    receive flows.
* Step 3 - Transmit identical IPv6 traceroute probe flows (`HopLimit = 1`)
  * Drain any stale `PacketIn` messages, record the `in-pkts` counter of
    `port1`, and enable OTG packet capture on `ATE port 2`, `ATE port 3`, and
    `ATE port 4`.
  * Transmit `5` packets per flow `g_i` (`160` packets total, frame size `256`
    bytes, rate `50 pps`) from `ATE port 1` using the **exact same headers** as
    Step 2 (including identical source MAC, destination IPv6, 5-tuple, and
    IPv6 Flow Label `48800 + i`), changing only **`IPv6 HopLimit = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); ingress port:
  `port1`; flow key: destination IPv6, TCP source port, and IPv6 Flow Label)
  * **Pass**:
    * The `in-pkts` counter of `port1` increased by at least `160`.
    * The delivery requirement is met, and every probe `PacketIn` carries
      `IPv6 HopLimit == 1` in its payload.
    * `0` `HopLimit = 1` probe packets leak to `ATE port 2`, `ATE port 3`, or
      `ATE port 4`.
    * Every probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `g_i` (`i = 1 .. 32`)**, every `PacketIn` of that flow
      reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(g_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of flow `g_i` reports a `target_egress_port` mismatching
      `P_actual(g_i)` (wrong LAG or wrong member port within
      `Port-Channel1`), any probe `PacketIn` lacks metadata or matches no flow,
      the delivery or counter requirement is not met, or any `HopLimit = 1`
      packet leaks to the ATE egress ports.

### Tunneled transit prerequisites

`P4RT-5.4.3` and `P4RT-5.4.4` share the VRF selection policy and hierarchical
gRIBI state below. Each of the two subtests applies these prerequisites at its
start and removes them at its end (see
[Tunneled transit teardown](#tunneled-transit-teardown)), so that either
subtest can run on its own (for example, `P4RT-5.4.4` alone via a test filter)
and neither depends on state left behind by the other. Every setup operation
is idempotent (`gNMI.Set` `REPLACE` for configuration, `gRIBI.Modify` `ADD`
for AFT entries).

1. Configure and apply the VRF selection policy:
   * Create VRF selection policy `vrf_selection_policy_transit`
     (`type = VRF_SELECTION_POLICY`) under the `DEFAULT` network instance
     `policy-forwarding`:
     * `sequence-id = 1`: match IPv4 `protocol = 4` (IPv4-in-IPv4) and
       `source-address = 198.51.100.111/32` -> action
       `network-instance = TE_VRF_111`.
     * `sequence-id = 2`: match IPv4 `protocol = 41` (IPv6-in-IPv4) and
       `source-address = 198.51.100.111/32` -> action
       `network-instance = TE_VRF_111`.
     * `sequence-id = 3`: default catch-all rule with no match criteria ->
       action `network-instance = DEFAULT`. Platforms that require the
       default rule to match IPv4 and IPv6 ethertypes explicitly may use the
       `pf_require_match_default_rule` deviation.
   * Apply `vrf_selection_policy_transit` to `port1` subinterface `0`:
     * Set
       `/network-instances/network-instance[name=DEFAULT]/policy-forwarding/interfaces/interface[interface-id=port1]/config/apply-vrf-selection-policy`.
     * Also set the binding's `interface-ref`
       (`.../policy-forwarding/interfaces/interface/interface-ref/config/interface = port1`
       and `.../interface-ref/config/subinterface = 0`) so the binding
       identifies the subinterface explicitly.
     * Some implementations require the `interface-id` key to use the
       `<interface>.<subinterface>` format (for example, `port1.0`) together
       with `interface-ref`. Such platforms may use the
       `interface_id_format_required_for_policy_forwarding` deviation, or the
       more general `interface_ref_interface_id_format` deviation; the
       intent of the binding does not change.
     * Verify the applied policy via `gNMI.Get` on
       `.../policy-forwarding/interfaces/interface/state/apply-vrf-selection-policy`.
   * Note on the catch-all rule: some implementations reject a VRF selection
     policy in which a rule with no match criteria coexists with
     protocol-specific IPv4 rules (for example, reporting conflicting
     matches). Such implementations may express the default rule differently
     by using a deviation (for example, an explicit match-all rule or an
     implicit default network instance fallback), provided that unmatched
     traffic is still forwarded in the `DEFAULT` network instance.
2. Program hierarchical gRIBI AFT entries using `gRIBI.Modify` (`ADD`, with
   `RIB_AND_FIB_ACK`), bottom-up. Expect `FIB_PROGRAMMED` for every
   operation. Platforms that do not acknowledge Next-Hop or Next-Hop-Group
   entries until an IPv4 entry references them
   (`unreferenced_aft_fib_ack_unsupported`) may send the whole chain in one
   batched `Modify` and check `FIB_PROGRAMMED` on the IPv4 entries only.
   The top-level entry has a single recursive next hop (with a
   backup Next-Hop Group), and the ECMP split across the two LAGs happens in
   the Next-Hop Group of the recursively resolved address. All next hops below
   are IP-only; the DUT resolves the egress interface, so no `interface-ref`
   is programmed:
   * `DEFAULT` VRF, resolved level (ECMP across both LAGs):
     * `NextHop(index = 11)`: `ip-address = 192.0.2.6` (`ATE LAG-1`).
     * `NextHop(index = 12)`: `ip-address = 192.0.2.10` (`ATE LAG-2`).
     * `NextHopGroup(id = 11)`: `{NextHop(index = 11), weight = 1}` and
       `{NextHop(index = 12), weight = 1}`.
     * `IPv4Entry(prefix = 192.0.2.101/32)` -> `NextHopGroup(id = 11)`.
   * `DEFAULT` VRF, backup:
     * `NextHop(index = 1000)`: `network-instance = DEFAULT` (look up the
       packet in the `DEFAULT` network instance). Platforms that require a
       backup next hop without an interface to also decapsulate may use the
       `backup_nhg_requires_vrf_with_decap` deviation.
     * `NextHopGroup(id = 1000)`: `{NextHop(index = 1000), weight = 1}`.
   * `DEFAULT` VRF, top level:
     * `NextHop(index = 1)`: `ip-address = 192.0.2.101` (recursive lookup in
       `DEFAULT`).
     * `NextHopGroup(id = 1)`: `{NextHop(index = 1), weight = 1}`,
       `backup-next-hop-group = 1000`. The backup is never activated during
       the test because the primary path stays viable; it is present so that
       the programmed hierarchy matches deployed traceroute paths.
   * `TE_VRF_111`:
     * `IPv4Entry(prefix = 203.0.113.0/24)` -> `NextHopGroup(id = 1)`
       (`next-hop-group-network-instance = DEFAULT`). A `/24` tunnel
       destination prefix is used so that the probe flows can vary the outer
       destination address (`203.0.113.1 .. 203.0.113.32`) for outer-header
       hash entropy.
3. Validate the installation through `gRIBI.Get` and through gNMI AFT
   telemetry (`gNMI.Subscribe`, `ON_CHANGE`). AFT next-hop-group IDs are
   assigned by the device and may differ from the gRIBI IDs, so traverse the
   AFT dynamically instead of addressing groups by gRIBI ID:
   * Read
     `/network-instances/network-instance[name=TE_VRF_111]/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.0/24]/state/next-hop-group`
     to get the AFT group ID `X`, and confirm that
     `.../ipv4-entry[prefix=203.0.113.0/24]/state/next-hop-group-network-instance`
     equals `DEFAULT` (the group lives in the `DEFAULT` network instance) and
     that
     `/network-instances/network-instance[name=DEFAULT]/afts/next-hop-groups/next-hop-group[id=X]/state/programmed-id`
     equals `1`.
   * Read `.../next-hop-group[id=X]/state/backup-next-hop-group` to get `Y`,
     and confirm `.../next-hop-group[id=Y]/state/programmed-id` equals
     `1000`. Platforms that do not report the backup group in AFT telemetry
     skip this check via the `aft_next_hop_group_backup_nhg_unsupported`
     deviation.
   * Read
     `/network-instances/network-instance[name=DEFAULT]/afts/ipv4-unicast/ipv4-entry[prefix=192.0.2.101/32]/state/next-hop-group`
     to get `Z`. Confirm `.../next-hop-group[id=Z]/state/programmed-id`
     equals `11` and that the group lists exactly two next hops
     (`.../next-hop-group[id=Z]/next-hops/next-hop/state/index`). For each
     listed index, read
     `/network-instances/network-instance[name=DEFAULT]/afts/next-hops/next-hop[index=<index>]/state/ip-address`
     and `.../next-hop[index=<index>]/interface-ref/state/interface`. The
     two IP addresses must be `192.0.2.6` and `192.0.2.10`, and the two
     interfaces must be `Port-Channel1` and `Port-Channel2`. Platforms using
     `skip_interface_name_check` skip the interface check only.

### Tunneled transit teardown

At the end of `P4RT-5.4.3` and of `P4RT-5.4.4` (whether the subtest passed or
failed), remove the prerequisites so the next subtest starts clean:

1. Remove the `vrf_selection_policy_transit` binding from `port1` and delete
   the policy via `gNMI.Set`.
2. Run `gRIBI.Flush` on `TE_VRF_111` first and then on `DEFAULT`.
3. Confirm via `gNMI.Subscribe` that
   `/network-instances/network-instance[name=TE_VRF_111]/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.0/24]/state/prefix`
   and the `DEFAULT` entry for `192.0.2.101/32` are no longer present.

### P4RT-5.4.3 - Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 4in4 Transit Traffic via gRIBI Recursive NHG over LAGs

This subtest validates per-flow P4RT `PacketIn` `target_egress_port` accuracy
for IPv4-in-IPv4 (`4in4`, IP protocol `4`) transit packets steered by the VRF
selection policy into `TE_VRF_111` and resolved through the hierarchical gRIBI
chain, where the ECMP split across `Port-Channel1` and `Port-Channel2` happens
in the Next-Hop Group of the recursively resolved address (`192.0.2.101`).

* Step 1 - Apply the tunneled transit prerequisites
  * Apply all steps in
    [Tunneled transit prerequisites](#tunneled-transit-prerequisites) and
    confirm they are installed before sending traffic.
* Step 2 - Establish `4in4` transit data-plane ground truth (`outer TTL = 64`)
  * Construct `32` distinct `4in4` transit flows `t4_1 .. t4_32`:
    * Ethernet: `src MAC = 00:01:00:02:00:03`.
    * Outer IPv4 header: `src IP = 198.51.100.111`, unique
      `dst IP = 203.0.113.i` (`203.0.113.1 .. 203.0.113.32`, all within the
      `TE_VRF_111` prefix `203.0.113.0/24`), `protocol = 4`, `DSCP = 18`,
      `outer TTL = 64`.
    * Inner IPv4 + TCP header: `src IP = 198.51.100.20`,
      `dst IP = 198.51.100.10`, `inner TTL = 64`, `TCP dst port = 3896`,
      unique `TCP src port = 3888 + i` (`3889 .. 3920`).
    * Varying the outer destination address provides hash entropy for
      implementations that hash transit IP-in-IP traffic only on the outer
      IPv4 header, while the inner TCP source port adds entropy for
      implementations that hash on inner headers.
  * Enable OTG capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`,
    transmit `10` packets per flow (`320` packets total, frame size `300`
    bytes, rate `100 pps`) from `ATE port 1`, stop traffic and capture, and
    record the exact physical receive port `P_actual(t4_i)` for every flow
    `t4_i`.
  * Verify `0%` packet loss, outer IPv4 header preservation (no decapsulation,
    outer `TTL` decremented to `63`), and that all three physical egress ports
    (`ATE port 2`, `ATE port 3`, and `ATE port 4`) receive flows.
* Step 3 - Transmit identical `4in4` traceroute probe flows (`outer TTL = 1`)
  * Drain stale `PacketIn` messages, record the `in-pkts` counter of `port1`,
    and enable OTG capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `t4_i` (`160` packets total, frame size `300`
    bytes, rate `50 pps`) from `ATE port 1` with **identical Ethernet, outer,
    and inner headers** to Step 2 except **`outer IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); ingress port:
  `port1`; flow key: outer destination IP and inner TCP source port)
  * **Pass**:
    * The `in-pkts` counter of `port1` increased by at least `160`.
    * The delivery requirement is met, every probe `PacketIn` carries
      `outer IPv4 TTL == 1` in its payload, and `0` probe packets leak out
      `ATE port 2`, `ATE port 3`, or `ATE port 4`.
    * Every probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `t4_i` (`i = 1 .. 32`)**, every `PacketIn` of that flow
      reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(t4_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of a `4in4` flow reports a `target_egress_port`
      mismatching `P_actual(t4_i)`, any probe `PacketIn` lacks metadata or
      matches no flow, the delivery or counter requirement is not met, or any
      probe leaks out an egress interface.
* Step 5 - Tear down
  * Apply [Tunneled transit teardown](#tunneled-transit-teardown).

### P4RT-5.4.4 - Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 6in4 Transit Traffic via gRIBI Recursive NHG over LAGs

This subtest is the IPv6-payload counterpart to `P4RT-5.4.3`, validating
per-flow `target_egress_port` accuracy for IPv6-in-IPv4 (`6in4`, IP protocol
`41`) transit packets steered into `TE_VRF_111` and resolved through the same
hierarchical gRIBI chain, with the ECMP split across `Port-Channel1` and
`Port-Channel2` at the recursively resolved level.

* Step 1 - Apply the tunneled transit prerequisites
  * Apply all steps in
    [Tunneled transit prerequisites](#tunneled-transit-prerequisites) and
    confirm they are installed before sending traffic. Because `P4RT-5.4.3`
    tears its state down, this subtest always installs the state itself.
* Step 2 - Establish `6in4` transit data-plane ground truth (`outer TTL = 64`)
  * Construct `32` distinct `6in4` transit flows `t6_1 .. t6_32`:
    * Ethernet: `src MAC = 00:01:00:02:00:03`.
    * Outer IPv4 header: `src IP = 198.51.100.111`, unique
      `dst IP = 203.0.113.i` (`203.0.113.1 .. 203.0.113.32`), `protocol = 41`,
      `DSCP = 18`, `outer TTL = 64`.
    * Inner IPv6 + TCP header: `src IPv6 = 2001:db8:200::20`,
      `dst IPv6 = 2001:db8:200::10`, `inner HopLimit = 64`,
      `Traffic Class = 0x48`, unique `Flow Label = 48800 + i`,
      `TCP dst port = 3896`, unique `TCP src port = 3888 + i` (`3889 .. 3920`).
  * Enable OTG capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`,
    transmit `10` packets per flow (`320` packets total, frame size `300`
    bytes, rate `100 pps`) from `ATE port 1`, stop traffic and capture, and
    record the exact physical receive port `P_actual(t6_i)` for every flow
    `t6_i`.
  * Verify `0%` packet loss, outer IPv4 header preservation (outer `TTL = 63`),
    and that all three physical egress ports (`ATE port 2`, `ATE port 3`, and
    `ATE port 4`) receive flows.
* Step 3 - Transmit identical `6in4` traceroute probe flows (`outer TTL = 1`)
  * Drain stale `PacketIn` messages, record the `in-pkts` counter of `port1`,
    and enable OTG capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `t6_i` (`160` packets total, frame size `300`
    bytes, rate `50 pps`) from `ATE port 1` with **identical Ethernet, outer,
    and inner headers** to Step 2 except **`outer IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); ingress port:
  `port1`; flow key: outer destination IP, inner TCP source port, and inner
  IPv6 Flow Label)
  * **Pass**:
    * The `in-pkts` counter of `port1` increased by at least `160`.
    * The delivery requirement is met, every probe `PacketIn` carries
      `outer IPv4 TTL == 1` in its payload, and `0` probe packets leak out
      `ATE port 2`, `ATE port 3`, or `ATE port 4`.
    * Every probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `t6_i` (`i = 1 .. 32`)**, every `PacketIn` of that flow
      reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(t6_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of a `6in4` flow reports a `target_egress_port`
      mismatching `P_actual(t6_i)`, any probe `PacketIn` lacks metadata or
      matches no flow, the delivery or counter requirement is not met, or any
      probe leaks out an egress interface.
* Step 5 - Tear down
  * Apply [Tunneled transit teardown](#tunneled-transit-teardown).

### P4RT-5.4.5 - Traceroute PacketIn Ingress Port Validation for Traffic Arriving on LAG Members

The previous subtests only send probes into the DUT on the singleton port
`port1`. This subtest reverses the direction so that probes arrive on each
individual member of `Port-Channel1`, and verifies that `ingress_port`
identifies the exact physical member port, not the aggregate interface or a
different member. The two members are tested one after the other with
disjoint flow keys and distinct source MACs, so every `PacketIn` can be
attributed to exactly one member.

* Step 1 - Confirm the LAG members can transmit
  * Confirm on the DUT that `port2` and `port3` are `collecting = true` and
    `distributing = true` members of `Port-Channel1`
    (`/lacp/interfaces/interface/members/member/state/`), and that the OTG
    LACP state for `ATE port 2` and `ATE port 3` shows both members active.
  * Discover the destination MAC for the probes from the OTG neighbor tables
    of `ATE LAG-1`: after OTG ARP and ND complete, read the link-layer address
    that `ATE LAG-1` resolved for `192.0.2.5` (IPv4) and `2001:db8:2::1`
    (IPv6). This is the MAC address of `Port-Channel1`.
  * The probes below are port-level (raw) OTG flows transmitted on a single
    physical member port, not LAG-level flows, so that the ATE does not choose
    the member. For each phase below, confirm that the OTG transmit counter of
    the sending port and the DUT `in-pkts` counter of the matching DUT member
    (`port2` or `port3`) both increase by the number of packets sent. This
    proves the raw transmission used the intended active member.
  * Fallback when the ATE cannot transmit port-level flows on an active LAG
    member: send the same flows as LAG-level flows from `ATE LAG-1`, and
    force the member by administratively disabling the other DUT member for
    the duration of each phase:
    * Disable the other member with a leaf-level `gNMI.Set` `UPDATE` of
      `/interfaces/interface[name=<member>]/config/enabled = false` (`port3`
      during Phase A, `port2` during Phase B), and register a deferred
      cleanup that re-enables it immediately after the update. Phase B's
      member is disabled only after Phase A's traffic has stopped and Phase
      A's member has been restored.
    * Before sending any traffic, wait on both sides of the LAG:
      * DUT: the disabled member reports
        `/interfaces/interface/state/oper-status = DOWN` and is no longer
        `collecting` or `distributing` in `Port-Channel1`.
      * OTG: the LACP member state of the matching ATE port (`ATE port 3`
        during Phase A, `ATE port 2` during Phase B) is no longer
        `collecting` or `distributing`, and the sending ATE port is still
        `collecting` and `distributing`. This keeps `ATE LAG-1` from
        hashing probes onto the disabled member.
    * At the end of the phase, re-enable the member with a leaf-level
      `UPDATE` and wait until the DUT member is `UP`, `collecting`, and
      `distributing` and the OTG LACP member state of the matching ATE port
      is `collecting` and `distributing` again before starting the next
      phase.
    * The `in-pkts` check on the sending member still applies.
* Step 2 - Define per-member probe flows (disjoint flow keys)
  * **Phase A, `ATE port 2`** (source MAC `00:01:00:02:00:12`, destination MAC
    equal to the discovered MAC address of `Port-Channel1`), flows
    `i = 1 .. 8`:
    * IPv4: `src IP = 192.0.2.6`, `dst IP = 198.18.2.i`
      (`198.18.2.1 .. 198.18.2.8`), TCP destination port `3896`, TCP source
      port `3888 + i`.
    * IPv6: `src IPv6 = 2001:db8:2::2`, `dst IPv6 = 2001:db8:182::<i in hex>`
      (`2001:db8:182::1 .. ::8`), TCP destination port `3896`, TCP source port
      `3888 + i`, Flow Label `48800 + i`.
  * **Phase B, `ATE port 3`** (source MAC `00:01:00:02:00:13`, destination MAC
    equal to the discovered MAC address of `Port-Channel1`), flows
    `i = 9 .. 16`:
    * IPv4: `dst IP = 198.18.2.i` (`198.18.2.9 .. 198.18.2.16`), otherwise as
      in Phase A.
    * IPv6: `dst IPv6 = 2001:db8:182::<i in hex>` (`2001:db8:182::9 .. ::10`),
      otherwise as in Phase A.
  * Each phase has `8` IPv4 and `8` IPv6 flows (`32` flows in total). Both
    destination ranges route out `port1` via the reverse-direction static
    routes configured during setup.
* Step 3 - Confirm forwarding with `TTL = 64` / `HopLimit = 64`
  * Enable OTG capture on `ATE port 1`.
  * Run Phase A: transmit `10` packets per Phase A flow from `ATE port 2`
    (frame size `256` bytes, rate `100 pps`), then stop Phase A traffic and
    wait until the OTG transmit state is stopped.
  * Only then run Phase B the same way from `ATE port 3`, and stop Phase B
    traffic.
  * Stop traffic and stop the `ATE port 1` capture before Step 4, so that
    `TTL = 64` packets cannot appear in the Step 4 capture.
  * Verify from the `ATE port 1` capture that all packets of every flow arrive
    (`0%` loss), with the source MAC rewritten by the DUT.
* Step 4 - Transmit traceroute probes (`TTL = 1` / `HopLimit = 1`)
  * Start a new OTG capture on `ATE port 1`.
  * Run Phase A: drain stale `PacketIn` messages, record the `in-pkts` counter
    of `port2`, transmit `5` packets per Phase A flow (frame size `256` bytes,
    rate `50 pps`) with identical headers except `IPv4 TTL = 1` /
    `IPv6 HopLimit = 1`, stop Phase A traffic and wait until the OTG transmit
    state is stopped, and collect all `PacketIn` messages.
  * Only after Phase A traffic has stopped, run Phase B the same way on
    `ATE port 3`, recording the `in-pkts` counter of `port3`.
  * Stop traffic and stop the `ATE port 1` capture.
* Step 5 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key:
  destination IP, TCP source port, and IPv6 Flow Label where applicable)
  * **Pass**:
    * The `in-pkts` counter of `port2` increased by at least `80` during
      Phase A, and that of `port3` by at least `80` during Phase B.
    * The delivery requirement is met across both phases (at least `158` of
      the `160` probes, and at least `3` of `5` probes per flow), and every
      probe `PacketIn` carries `IPv4 TTL == 1` or `IPv6 HopLimit == 1` in
      its payload.
    * `0` probe packets reach `ATE port 1` (OTG per-flow receive counters, and
      the `ATE port 1` capture; see the leak-check rule).
    * Every `PacketIn` of a Phase A flow carries source MAC
      `00:01:00:02:00:12` and reports `ingress_port == "11"`, and every
      `PacketIn` of a Phase B flow carries source MAC `00:01:00:02:00:13` and
      reports `ingress_port == "12"`.
    * Every probe `PacketIn` reports `target_egress_port == "10"`.
  * **Fail**:
    * Any `PacketIn` reports an `ingress_port` other than the physical member
      its flow was sent on (including the aggregate interface or the other
      member), any `target_egress_port` other than `"10"`, missing metadata,
      a probe that matches no flow, unmet delivery or counter requirements, or
      a probe leaked to `ATE port 1`.

### Cleanup

Upon completion of all subtests (whether passing or failing), restore the DUT
and ATE to their baseline operational states:

1. Stop any active OTG traffic streams and OTG port packet captures.
2. Delete both IPv4 and IPv6 traceroute `acl_wbb_ingress_table` entries on
   every P4RT device via `P4Runtime.Write` (`Update.Type = DELETE`) and close
   the P4RT stream channels.
3. Run `gRIBI.Flush` on `TE_VRF_111` first and then on `DEFAULT`, and close the
   gRIBI client session.
4. Remove the remaining configuration via `gNMI.Set`, in this order so that
   nothing is deleted while another object still references it:
   1. Any remaining `vrf_selection_policy_transit` interface binding, then
      the policy itself.
   2. The `TE_VRF_111` network instance.
   3. The BGP, IS-IS, and static route protocol configuration in `DEFAULT`.
   4. The `DEFAULT` network instance interface bindings for `port1`,
      `Port-Channel1`, and `Port-Channel2` (including the
      `<interface>.<subinterface>` form, for example `port1.0`, on platforms
      that use it).
   5. The `aggregate-id` on `port2`, `port3`, and `port4`.
   6. The LACP configuration and the aggregate interfaces `Port-Channel1` and
      `Port-Channel2`.
   7. Re-enable LLDP (`/lldp/config/enabled = true`).

## Canonical OC

The following JSON is the complete DUT configuration used by the test. The
`policy-forwarding` portion (`vrf_selection_policy_transit` and its binding
to `port1`) is present only while `P4RT-5.4.3` and `P4RT-5.4.4` run, as
described in [Tunneled transit prerequisites](#tunneled-transit-prerequisites).
On a DUT with several integrated circuits, one `component` entry with a unique
`node-id` is present for each of them.

```json
{
  "components": {
    "component": [
      {
        "config": {
          "name": "P4RT_NODE"
        },
        "integrated-circuit": {
          "config": {
            "node-id": "1"
          }
        },
        "name": "P4RT_NODE"
      }
    ]
  },
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "dutPort1",
          "enabled": true,
          "id": 10,
          "name": "port1",
          "type": "ethernetCsmacd"
        },
        "name": "port1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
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
                        "ip": "2001:db8:1::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1::1"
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
          "description": "dutPort2",
          "enabled": true,
          "id": 11,
          "name": "port2",
          "type": "ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel1"
          }
        },
        "name": "port2"
      },
      {
        "config": {
          "description": "dutPort3",
          "enabled": true,
          "id": 12,
          "name": "port3",
          "type": "ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel1"
          }
        },
        "name": "port3"
      },
      {
        "config": {
          "description": "dutPort4",
          "enabled": true,
          "id": 13,
          "name": "port4",
          "type": "ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "Port-Channel2"
          }
        },
        "name": "port4"
      },
      {
        "aggregation": {
          "config": {
            "lag-type": "LACP",
            "min-links": 1
          }
        },
        "config": {
          "description": "dutLag1",
          "enabled": true,
          "name": "Port-Channel1",
          "type": "ieee8023adLag"
        },
        "name": "Port-Channel1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.5",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.5"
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
                        "ip": "2001:db8:2::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:2::1"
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
        "aggregation": {
          "config": {
            "lag-type": "LACP",
            "min-links": 1
          }
        },
        "config": {
          "description": "dutLag2",
          "enabled": true,
          "name": "Port-Channel2",
          "type": "ieee8023adLag"
        },
        "name": "Port-Channel2",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 0
              },
              "index": 0,
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "192.0.2.9",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.9"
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
                        "ip": "2001:db8:3::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:3::1"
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
  "lacp": {
    "interfaces": {
      "interface": [
        {
          "config": {
            "interval": "FAST",
            "lacp-mode": "ACTIVE",
            "name": "Port-Channel1"
          },
          "name": "Port-Channel1"
        },
        {
          "config": {
            "interval": "FAST",
            "lacp-mode": "ACTIVE",
            "name": "Port-Channel2"
          },
          "name": "Port-Channel2"
        }
      ]
    }
  },
  "lldp": {
    "config": {
      "enabled": false
    }
  },
  "network-instances": {
    "network-instance": [
      {
        "config": {
          "name": "DEFAULT",
          "type": "DEFAULT_INSTANCE"
        },
        "interfaces": {
          "interface": [
            {
              "config": {
                "id": "port1",
                "interface": "port1",
                "subinterface": 0
              },
              "id": "port1"
            },
            {
              "config": {
                "id": "Port-Channel1",
                "interface": "Port-Channel1",
                "subinterface": 0
              },
              "id": "Port-Channel1"
            },
            {
              "config": {
                "id": "Port-Channel2",
                "interface": "Port-Channel2",
                "subinterface": 0
              },
              "id": "Port-Channel2"
            }
          ]
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "config": {
                  "apply-vrf-selection-policy": "vrf_selection_policy_transit",
                  "interface-id": "port1"
                },
                "interface-id": "port1",
                "interface-ref": {
                  "config": {
                    "interface": "port1",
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
                  "policy-id": "vrf_selection_policy_transit",
                  "type": "VRF_SELECTION_POLICY"
                },
                "policy-id": "vrf_selection_policy_transit",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "network-instance": "TE_VRF_111"
                        }
                      },
                      "config": {
                        "sequence-id": 1
                      },
                      "sequence-id": 1,
                      "ipv4": {
                        "config": {
                          "protocol": 4,
                          "source-address": "198.51.100.111/32"
                        }
                      }
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "TE_VRF_111"
                        }
                      },
                      "config": {
                        "sequence-id": 2
                      },
                      "sequence-id": 2,
                      "ipv4": {
                        "config": {
                          "protocol": 41,
                          "source-address": "198.51.100.111/32"
                        }
                      }
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "DEFAULT"
                        }
                      },
                      "config": {
                        "sequence-id": 3
                      },
                      "sequence-id": 3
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
                "identifier": "BGP",
                "name": "BGP"
              },
              "identifier": "BGP",
              "name": "BGP",
              "bgp": {
                "global": {
                  "afi-safis": {
                    "afi-safi": [
                      {
                        "afi-safi-name": "IPV4_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV4_UNICAST",
                          "enabled": true
                        }
                      },
                      {
                        "afi-safi-name": "IPV6_UNICAST",
                        "config": {
                          "afi-safi-name": "IPV6_UNICAST",
                          "enabled": true
                        }
                      }
                    ]
                  },
                  "config": {
                    "as": 64500,
                    "router-id": "192.0.2.1"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV4_UNICAST",
                            "apply-policy": {
                              "config": {
                                "default-import-policy": "ACCEPT_ROUTE"
                              }
                            },
                            "config": {
                              "afi-safi-name": "IPV4_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "192.0.2.6",
                        "peer-as": 64500
                      },
                      "neighbor-address": "192.0.2.6"
                    },
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "IPV6_UNICAST",
                            "apply-policy": {
                              "config": {
                                "default-import-policy": "ACCEPT_ROUTE"
                              }
                            },
                            "config": {
                              "afi-safi-name": "IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "2001:db8:2::2",
                        "peer-as": 64500
                      },
                      "neighbor-address": "2001:db8:2::2"
                    }
                  ]
                }
              }
            },
            {
              "config": {
                "enabled": true,
                "identifier": "ISIS",
                "name": "DEFAULT"
              },
              "identifier": "ISIS",
              "name": "DEFAULT",
              "isis": {
                "global": {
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
                  },
                  "config": {
                    "level-capability": "LEVEL_2",
                    "net": [
                      "49.0001.1920.0000.2001.00"
                    ]
                  }
                },
                "interfaces": {
                  "interface": [
                    {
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
                      },
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "Port-Channel1"
                      },
                      "interface-id": "Port-Channel1",
                      "interface-ref": {
                        "config": {
                          "interface": "Port-Channel1",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "IPV4",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV4",
                                    "safi-name": "UNICAST",
                                    "metric": 10
                                  }
                                },
                                {
                                  "afi-name": "IPV6",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV6",
                                    "safi-name": "UNICAST",
                                    "metric": 10
                                  }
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
                    },
                    {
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
                      },
                      "config": {
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "Port-Channel2"
                      },
                      "interface-id": "Port-Channel2",
                      "interface-ref": {
                        "config": {
                          "interface": "Port-Channel2",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
                            "afi-safi": {
                              "af": [
                                {
                                  "afi-name": "IPV4",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV4",
                                    "safi-name": "UNICAST",
                                    "metric": 10
                                  }
                                },
                                {
                                  "afi-name": "IPV6",
                                  "safi-name": "UNICAST",
                                  "config": {
                                    "afi-name": "IPV6",
                                    "safi-name": "UNICAST",
                                    "metric": 10
                                  }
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
                        "enabled": true,
                        "level-number": 2,
                        "metric-style": "WIDE_METRIC"
                      },
                      "level-number": 2
                    }
                  ]
                }
              }
            },
            {
              "config": {
                "identifier": "STATIC",
                "name": "STATIC"
              },
              "identifier": "STATIC",
              "name": "STATIC",
              "static-routes": {
                "static": [
                  {
                    "config": {
                      "prefix": "198.18.2.0/24"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "192.0.2.2"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "198.18.2.0/24"
                  },
                  {
                    "config": {
                      "prefix": "2001:db8:182::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "2001:db8:1::2"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:db8:182::/64"
                  }
                ]
              }
            }
          ]
        }
      },
      {
        "config": {
          "name": "TE_VRF_111",
          "type": "L3VRF"
        },
        "name": "TE_VRF_111"
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /components/component/config/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/state/parent:
    platform_type: ["PORT", "INTEGRATED_CIRCUIT"]
  /components/component/state/type:
    platform_type: ["PORT", "INTEGRATED_CIRCUIT"]
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/aggregation/config/min-links:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/id:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/state/counters/in-pkts:
  /interfaces/interface/state/counters/out-pkts:
  /interfaces/interface/state/hardware-port:
  /interfaces/interface/state/id:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /lacp/interfaces/interface/config/interval:
  /lacp/interfaces/interface/config/lacp-mode:
  /lacp/interfaces/interface/config/name:
  /lacp/interfaces/interface/members/member/state/collecting:
  /lacp/interfaces/interface/members/member/state/distributing:
  /lacp/interfaces/interface/members/member/state/interface:
  /lacp/interfaces/interface/members/member/state/synchronization:
  /lldp/config/enabled:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/programmed-id:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/state/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/router-id:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/apply-policy/config/default-import-policy:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/afi-safi-name:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/config/enabled:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-ipv6-address:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/metric:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:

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
  # p4runtime:
  #   P4Runtime.SetForwardingPipelineConfig:
  #   P4Runtime.Write:
  #   P4Runtime.StreamChannel:
```

## Required DUT platform

* FFF
* MFF, with the members of `Port-Channel1` on different linecards where the
  testbed allows it
