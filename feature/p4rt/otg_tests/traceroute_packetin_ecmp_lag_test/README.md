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

The test validates per-flow `target_egress_port` accuracy across both normal
routed dual-stack traffic (IPv4 and IPv6 prefixes in the `DEFAULT` network
instance that resolve through a recursive next hop whose route is ECMP across
the egress LAGs) and tunneled transit traffic (`4in4` and `6in4` IP-in-IP
packets steered via an OpenConfig VRF selection policy into a transit VRF that
resolves through a hierarchical gRIBI Next-Hop Group, where the ECMP split
across the egress LAGs happens at the recursively resolved level). In both
cases the ECMP decision is taken at the resolved level of a recursive lookup,
which is where incorrect egress port reporting has been observed.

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
3. Configure the P4RT integrated-circuit node ID on the DUT via `gNMI.Set` on
   `/components/component[name=P4RT_NODE]/integrated-circuit/config/node-id`
   with value `1` (where `P4RT_NODE` is the `INTEGRATED_CIRCUIT` component
   owning `port1` through `port4`).
4. Validate interface, LACP, and P4RT mapping readiness via `gNMI.Subscribe`
   (`ON_CHANGE` / streaming watch, avoiding static sleeps):
   * Confirm `/interfaces/interface/state/oper-status` is `UP` for `port1`,
     `port2`, `port3`, `port4`, `Port-Channel1`, and `Port-Channel2`.
   * Confirm LACP members `port2`, `port3` (under `Port-Channel1`) and `port4`
     (under `Port-Channel2`) report `collecting = true`, `distributing = true`,
     and `synchronization = IN_SYNC` under
     `/lacp/interfaces/interface/members/member/state/`.
   * Confirm
     `/components/component[name=P4RT_NODE]/integrated-circuit/state/node-id`
     equals `1` and `/interfaces/interface/state/id` reflects `10`, `11`, `12`,
     and `13` on `port1`, `port2`, `port3`, and `port4`, respectively.
5. Configure recursive static routes in the `DEFAULT` network instance so that
   normal routed traffic resolves in two steps, with the ECMP split across the
   egress LAGs taken at the resolved level:
   * Resolving routes (ECMP across both LAGs):
     * `198.18.255.1/32` with two next hops: index `0` -> `192.0.2.6`
       (`ATE LAG-1`) and index `1` -> `192.0.2.10` (`ATE LAG-2`).
     * `2001:db8:18f::1/128` with two next hops: index `0` ->
       `2001:db8:2::2` (`ATE LAG-1`) and index `1` -> `2001:db8:3::2`
       (`ATE LAG-2`).
   * Recursive destination routes (single, non-connected next hop):
     * `198.18.0.0/24` -> next hop `198.18.255.1`.
     * `2001:db8:180::/64` -> next hop `2001:db8:18f::1`.
   * Reverse-direction routes toward `ATE port 1` (used by `P4RT-5.4.5`):
     * `198.18.2.0/24` -> next hop `192.0.2.2` (`ATE port 1`).
     * `2001:db8:182::/64` -> next hop `2001:db8:1::2` (`ATE port 1`).
   * The test destinations (`198.18.0.0/24`, `2001:db8:180::/64`,
     `198.18.2.0/24`, and `2001:db8:182::/64`) do not overlap any tunnel
     source address used by the tunneled transit subtests (`198.51.100.111`),
     so reverse-path checks on `port1` cannot drop tunneled probes.
   * Start OTG protocols and wait for IPv4 ARP and IPv6 ND resolution on all
     ATE links before sending traffic.
   * Verify route installation via `gNMI.Subscribe` (`ON_CHANGE`) on
     `/network-instances/network-instance[name=DEFAULT]/afts/ipv4-unicast/ipv4-entry[prefix=198.18.0.0/24]/state/prefix`,
     `/network-instances/network-instance[name=DEFAULT]/afts/ipv6-unicast/ipv6-entry[prefix=2001:db8:180::/64]/state/prefix`,
     and confirm that the next-hop-group of
     `/network-instances/network-instance[name=DEFAULT]/afts/ipv4-unicast/ipv4-entry[prefix=198.18.255.1/32]/state/next-hop-group`
     contains two next hops whose
     `/network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface`
     values are `Port-Channel1` and `Port-Channel2` (and likewise for
     `2001:db8:18f::1/128`).
6. Configure the non-default transit network instance:
   * Create network instance `TE_VRF_111` (`type = L3VRF`) via
     `/network-instances/network-instance[name=TE_VRF_111]/config/name` and
     `/network-instances/network-instance[name=TE_VRF_111]/config/type`.
   * The VRF selection policy that steers tunneled transit traffic into
     `TE_VRF_111` is not applied during environment setup. It is configured
     and applied to `port1` only for the tunneled transit subtests
     (`P4RT-5.4.3` and `P4RT-5.4.4`), as described in
     [Tunneled transit prerequisites](#tunneled-transit-prerequisites), so
     that the normal routed subtests (`P4RT-5.4.1` and `P4RT-5.4.2`) exercise
     plain `DEFAULT` network instance forwarding without any policy-forwarding
     lookup.
7. Establish P4RT and gRIBI sessions:
   * Connect a primary P4RT client (`device_id = 1`,
     `election_id = {high: 0, low: 100}`), complete `MasterArbitrationUpdate`,
     commit `wbb.p4info.pb.txt` via `P4Runtime.SetForwardingPipelineConfig`
     (`action = VERIFY_AND_COMMIT`), and program the two traceroute trap rules
     in `acl_wbb_ingress_table` via `P4Runtime.Write` (`Update.Type = INSERT`).
     Build the table entries with the shared helper
     `p4rtutils.ACLWbbIngressTableEntryGet` from
     [p4rtutils](https://github.com/openconfig/featureprofiles/blob/main/internal/p4rtutils/p4rtutils.go)
     (the same helper used by `P4RT-5.1` and `P4RT-5.3`) rather than
     hardcoding P4Info match field IDs, so that the entries always match the
     committed `wbb.p4info.pb.txt`. The two entries are:
     * IPv4 traceroute trap: `is_ipv4 = 0x1`, `ttl = 0x1` (`mask = 0xFF`),
       `priority = 1`, action `acl_wbb_ingress_trap`.
     * IPv6 traceroute trap: `is_ipv6 = 0x1`, `ttl = 0x1` (`mask = 0xFF`),
       `priority = 1`, action `acl_wbb_ingress_trap`.
   * Connect a primary gRIBI client (`SINGLE_PRIMARY`, `PRESERVE`,
     `FIB_ACK`, `election_id = {high: 0, low: 1}`), become leader, and execute
     `gRIBI.Flush` on `DEFAULT` and `TE_VRF_111` to start from a clean AFT
     state.

### PacketIn validation rules

The following rules apply to every subtest below.

* **Flow correlation:** Decode the payload of every `PacketIn` message and
  identify the probe flow it belongs to using the flow key defined by the
  subtest (for example, destination IP, TCP source port, and IPv6 Flow Label;
  or outer destination IP and inner TCP source port for tunneled probes).
  Compare the `ingress_port` and `target_egress_port` metadata of each
  `PacketIn` against the expected values **for that specific flow**, never
  against the set of ports seen across all flows.
* **Unmatched messages:** A `PacketIn` whose payload carries a probe source
  address but does not match any defined flow key fails the subtest.
  `PacketIn` messages from unrelated traffic (for example, protocol packets
  with other source addresses) are ignored.
* **Delivery tolerance:** Control-plane rate limiting can drop a small number
  of punted packets. A subtest meets the delivery requirement when at least
  `99%` of the transmitted `TTL = 1` / `HopLimit = 1` probes are received as
  `PacketIn` messages (`158` of `160` for subtests with `32` flows) **and** at
  least `3` of the `5` probes of every individual flow are received.
* **Strict metadata:** Every received `PacketIn` that matches a flow must
  carry both `ingress_port` (`metadata_id = 1`) and `target_egress_port`
  (`metadata_id = 2`), and both values must equal the expected values for its
  flow. A single mismatching `PacketIn` fails the subtest, regardless of the
  delivery tolerance.

### P4RT-5.4.1 - Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv4 ECMP over LAGs

This subtest validates that P4RT `PacketIn` metadata accurately reports the
exact physical egress port for normal IPv4 unicast packets routed in the
`DEFAULT` network instance to `198.18.0.0/24`, whose recursive next hop
(`198.18.255.1`) resolves to an ECMP group of two LAGs (`Port-Channel1` with 2
members and `Port-Channel2` with 1 member).

* Step 1 - Define deterministic IPv4 probe flows
  * Construct `32` distinct IPv4 TCP flows `f_1 .. f_32` from `ATE port 1`
    with source IP `192.0.2.2`, DSCP `19` (TOS `0x4C`, the traffic class used
    by production traceroute probes), TCP destination port `3896`, a unique
    destination IP `198.18.0.i` (`198.18.0.1 .. 198.18.0.32`, all within
    `198.18.0.0/24`), and a unique TCP source port `3888 + i`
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
  * Drain any stale `PacketIn` messages from the P4RT stream channel.
  * Start OTG packet capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `f_i` (`160` packets total, frame size `256`
    bytes, rate `50 pps`) from `ATE port 1` using the **exact same L2/L3/L4
    headers** as Step 2 (`src IP = 192.0.2.2`, `dst IP = 198.18.0.i`,
    `DSCP = 19`, `TCP dst port = 3896`, `TCP src port = 3888 + i`), changing
    only **`IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages received on
    the primary P4RT stream channel.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key:
  destination IP and TCP source port)
  * **Pass**:
    * The delivery requirement is met, and every received probe `PacketIn`
      carries `IPv4 TTL == 1` in its payload.
    * `0` `TTL = 1` probe packets are forwarded out of `ATE port 2`,
      `ATE port 3`, or `ATE port 4`.
    * Every received probe `PacketIn` reports `ingress_port == "10"`.
    * For **every flow `f_i` (`i = 1 .. 32`)**, every received `PacketIn` of
      that flow reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(f_i)` recorded in Step 2 (exact match on both LAG selection
      and physical member port within `Port-Channel1`).
  * **Fail**:
    * Any `PacketIn` of flow `f_i` reports a `target_egress_port` that differs
      from `P_actual(f_i)` (either wrong LAG or wrong member port within
      `Port-Channel1`), any probe `PacketIn` is missing metadata or matches no
      flow, the delivery requirement is not met, or any `TTL = 1` packet leaks
      out an egress port.

### P4RT-5.4.2 - Per-Flow Traceroute PacketIn Egress Port Validation for Normal Routed IPv6 ECMP over LAGs

This subtest is the IPv6 counterpart to `P4RT-5.4.1`, verifying per-flow
`target_egress_port` accuracy for normal IPv6 unicast flows to
`2001:db8:180::/64`, whose recursive next hop (`2001:db8:18f::1`) resolves to
an ECMP group across the two LAGs, when `HopLimit = 1`.

* Step 1 - Define deterministic IPv6 probe flows
  * Construct `32` distinct IPv6 TCP flows `g_1 .. g_32` from `ATE port 1`
    with source IPv6 `2001:db8:1::2`, Traffic Class `0x4C`, TCP destination
    port `3896`, a unique destination IPv6 `2001:db8:180::<i in hex>`
    (`2001:db8:180::1 .. 2001:db8:180::20`, all within
    `2001:db8:180::/64`), a unique TCP source port `3888 + i`
    (`3889 .. 3920`), and a unique IPv6 Flow Label `48800 + i`
    (`48801 .. 48832`).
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
  * Drain any stale `PacketIn` messages from the P4RT stream channel and enable
    OTG packet capture on `ATE port 2`, `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `g_i` (`160` packets total, frame size `256`
    bytes, rate `50 pps`) from `ATE port 1` using the **exact same headers** as
    Step 2 (including identical destination IPv6, 5-tuple, and IPv6 Flow
    Label `48800 + i`), changing only **`IPv6 HopLimit = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages on the
    primary P4RT stream channel.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key:
  destination IPv6, TCP source port, and IPv6 Flow Label)
  * **Pass**:
    * The delivery requirement is met, and every received probe `PacketIn`
      carries `IPv6 HopLimit == 1` in its payload.
    * `0` `HopLimit = 1` probe packets leak to `ATE port 2`, `ATE port 3`, or
      `ATE port 4`.
    * Every received probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `g_i` (`i = 1 .. 32`)**, every received `PacketIn` of that
      flow reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(g_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of flow `g_i` reports a `target_egress_port` mismatching
      `P_actual(g_i)` (wrong LAG or wrong member port within
      `Port-Channel1`), any probe `PacketIn` lacks metadata or matches no flow,
      the delivery requirement is not met, or any `HopLimit = 1` packet leaks
      to the ATE egress ports.

### Tunneled transit prerequisites

`P4RT-5.4.3` and `P4RT-5.4.4` share the VRF selection policy and recursive
gRIBI state below. Each of the two subtests applies these prerequisites itself
at its start. Every operation is idempotent (`gNMI.Set` `REPLACE` for
configuration, `gRIBI.Modify` `ADD` for AFT entries, which succeeds when the
entry already exists with identical content). This makes it possible to run
either subtest on its own (for example, `P4RT-5.4.4` alone via a test filter)
without depending on state left behind by the other subtest.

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
       action `network-instance = DEFAULT`.
   * Apply `vrf_selection_policy_transit` to `port1` via
     `/network-instances/network-instance[name=DEFAULT]/policy-forwarding/interfaces/interface[interface-id=port1]/config/apply-vrf-selection-policy`,
     and verify the applied policy via `gNMI.Get`.
   * Note on the catch-all rule: some implementations reject a VRF selection
     policy in which a rule with no match criteria coexists with
     protocol-specific IPv4 rules (for example, reporting conflicting
     matches). Such implementations may express the default rule differently
     by using a deviation (for example, an explicit match-all rule or an
     implicit default network instance fallback), provided that unmatched
     traffic is still forwarded in the `DEFAULT` network instance. The intent
     of the test does not change.
2. Program hierarchical gRIBI AFT entries for `TE_VRF_111` using
   `gRIBI.Modify` (`ADD`, requesting `FIB_PROGRAMMED` ACK), bottom-up. The
   top-level entry has a single recursive next hop (with a backup Next-Hop
   Group), and the ECMP split across the two LAGs happens in the Next-Hop
   Group of the recursively resolved address:
   * `DEFAULT` VRF, resolved level (ECMP across both LAGs):
     * `NextHop(index = 11)`: `ip-address = 192.0.2.6`,
       `interface-ref = Port-Channel1`, `subinterface = 0`.
     * `NextHop(index = 12)`: `ip-address = 192.0.2.10`,
       `interface-ref = Port-Channel2`, `subinterface = 0`.
     * `NextHopGroup(id = 11)`: `{NextHop(index = 11), weight = 1}` and
       `{NextHop(index = 12), weight = 1}`.
     * `IPv4Entry(prefix = 192.0.2.101/32)` -> `NextHopGroup(id = 11)`.
   * `DEFAULT` VRF, backup:
     * `NextHop(index = 1000)`: `network-instance = DEFAULT` (look up the
       packet in the `DEFAULT` network instance).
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
3. Validate the installation via `gRIBI.Get` and `gNMI.Subscribe`
   (`ON_CHANGE`) on:
   * `/network-instances/network-instance[name=TE_VRF_111]/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.0/24]/state/prefix`
   * `/network-instances/network-instance[name=TE_VRF_111]/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.0/24]/state/next-hop-group`
   * `/network-instances/network-instance[name=DEFAULT]/afts/ipv4-unicast/ipv4-entry[prefix=192.0.2.101/32]/state/prefix`
   * `/network-instances/network-instance[name=DEFAULT]/afts/next-hop-groups/next-hop-group[id=1]/state/backup-next-hop-group`
     (equals `1000`)
   * `/network-instances/network-instance[name=DEFAULT]/afts/next-hop-groups/next-hop-group[id=11]/state/id`,
     with exactly two next hops whose
     `/network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface`
     values are `Port-Channel1` and `Port-Channel2`.

### P4RT-5.4.3 - Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 4in4 Transit Traffic via gRIBI Recursive NHG over LAGs

This subtest validates per-flow P4RT `PacketIn` `target_egress_port` accuracy
for IPv4-in-IPv4 (`4in4`, IP protocol `4`) transit packets steered by the VRF
selection policy into `TE_VRF_111` and resolved through the hierarchical gRIBI
chain, where the ECMP split across `Port-Channel1` and `Port-Channel2` happens
in the Next-Hop Group of the recursively resolved address (`192.0.2.101`).

* Step 1 - Apply the tunneled transit prerequisites
  * Apply all steps in
    [Tunneled transit prerequisites](#tunneled-transit-prerequisites)
    (VRF selection policy on `port1` and recursive gRIBI entries for
    `TE_VRF_111`), and confirm they are installed before sending traffic.
* Step 2 - Establish `4in4` transit data-plane ground truth (`outer TTL = 64`)
  * Construct `32` distinct `4in4` transit flows `t4_1 .. t4_32`:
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
  * Drain stale `PacketIn` messages and enable OTG capture on `ATE port 2`,
    `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `t4_i` (`160` packets total, frame size `300`
    bytes, rate `50 pps`) from `ATE port 1` with **identical outer and inner
    headers** to Step 2 except **`outer IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages on the
    primary P4RT stream channel.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key: outer
  destination IP and inner TCP source port)
  * **Pass**:
    * The delivery requirement is met, every received probe `PacketIn`
      carries `outer IPv4 TTL == 1` in its payload, and `0` probe packets
      leak out `ATE port 2`, `ATE port 3`, or `ATE port 4`.
    * Every received probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `t4_i` (`i = 1 .. 32`)**, every received `PacketIn` of that
      flow reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(t4_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of a `4in4` flow reports a `target_egress_port`
      mismatching `P_actual(t4_i)`, any probe `PacketIn` lacks metadata or
      matches no flow, the delivery requirement is not met, or any probe leaks
      out an egress interface.

### P4RT-5.4.4 - Per-Flow Traceroute PacketIn Egress Port Validation for Tunneled 6in4 Transit Traffic via gRIBI Recursive NHG over LAGs

This subtest is the IPv6-payload counterpart to `P4RT-5.4.3`, validating
per-flow `target_egress_port` accuracy for IPv6-in-IPv4 (`6in4`, IP protocol
`41`) transit packets steered into `TE_VRF_111` and resolved through the same
hierarchical gRIBI chain, with the ECMP split across `Port-Channel1` and
`Port-Channel2` at the recursively resolved level.

* Step 1 - Apply the tunneled transit prerequisites
  * Apply all steps in
    [Tunneled transit prerequisites](#tunneled-transit-prerequisites). The
    operations are idempotent, so this succeeds whether `P4RT-5.4.3` ran
    first (state already present) or `P4RT-5.4.4` runs on its own (state
    installed fresh). Confirm via `gNMI.Get` on
    `/network-instances/network-instance[name=TE_VRF_111]/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.0/24]/state/next-hop-group`
    that the recursive entry is programmed before sending traffic.
* Step 2 - Establish `6in4` transit data-plane ground truth (`outer TTL = 64`)
  * Construct `32` distinct `6in4` transit flows `t6_1 .. t6_32`:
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
  * Drain stale `PacketIn` messages and enable OTG capture on `ATE port 2`,
    `ATE port 3`, and `ATE port 4`.
  * Transmit `5` packets per flow `t6_i` (`160` packets total, frame size `300`
    bytes, rate `50 pps`) from `ATE port 1` with **identical outer and inner
    headers** to Step 2 except **`outer IPv4 TTL = 1`**.
  * Stop traffic and capture, and collect all `PacketIn` messages on the
    primary P4RT stream channel.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key: outer
  destination IP, inner TCP source port, and inner IPv6 Flow Label)
  * **Pass**:
    * The delivery requirement is met, every received probe `PacketIn`
      carries `outer IPv4 TTL == 1` in its payload, and `0` probe packets
      leak out `ATE port 2`, `ATE port 3`, or `ATE port 4`.
    * Every received probe `PacketIn` reports `ingress_port == "10"` and, for
      **every flow `t6_i` (`i = 1 .. 32`)**, every received `PacketIn` of that
      flow reports a `target_egress_port` equal to the P4RT port ID of
      `P_actual(t6_i)` recorded in Step 2.
  * **Fail**:
    * Any `PacketIn` of a `6in4` flow reports a `target_egress_port`
      mismatching `P_actual(t6_i)`, any probe `PacketIn` lacks metadata or
      matches no flow, the delivery requirement is not met, or any probe leaks
      out an egress interface.

### P4RT-5.4.5 - Traceroute PacketIn Ingress Port Validation for Traffic Arriving on LAG Members

The previous subtests only send probes into the DUT on the singleton port
`port1`. This subtest reverses the direction so that probes arrive on each
individual member of `Port-Channel1`, and verifies that `ingress_port`
identifies the exact physical member port, not the aggregate interface or a
different member.

* Step 1 - Define probe flows per LAG member
  * For each of `ATE port 2` and `ATE port 3`, define port-level (not
    LAG-level) OTG flows transmitted only on that physical port, with
    destination MAC equal to the MAC address of `Port-Channel1`, so that the
    ATE does not select the member:
    * IPv4: `src IP = 192.0.2.6`, unique `dst IP = 198.18.2.i`
      (`198.18.2.1 .. 198.18.2.8`), TCP destination port `3896`, unique TCP
      source port `3888 + i`.
    * IPv6: `src IPv6 = 2001:db8:2::2`, unique
      `dst IPv6 = 2001:db8:182::<i in hex>` (`2001:db8:182::1 .. ::8`), TCP
      destination port `3896`, unique TCP source port `3888 + i`, unique
      Flow Label `48800 + i`.
  * This gives `8` IPv4 and `8` IPv6 flows per member port (`32` flows in
    total). Both destination ranges route out `port1` via the reverse-direction
    static routes configured during setup.
* Step 2 - Confirm forwarding with `TTL = 64` / `HopLimit = 64`
  * Transmit `10` packets per flow from its member port and verify `0%` loss
    with all packets received on `ATE port 1`.
* Step 3 - Transmit traceroute probes (`TTL = 1` / `HopLimit = 1`)
  * Drain stale `PacketIn` messages, then transmit `5` packets per flow with
    identical headers except `IPv4 TTL = 1` / `IPv6 HopLimit = 1`, and collect
    all `PacketIn` messages.
* Step 4 - Validation with pass/fail criteria (see
  [PacketIn validation rules](#packetin-validation-rules); flow key:
  destination IP, TCP source port, and IPv6 Flow Label where applicable)
  * **Pass**:
    * The delivery requirement is met (at least `99%` of the `160` probes, and
      at least `3` of `5` probes per flow), and `0` probes are forwarded to
      `ATE port 1`.
    * Every `PacketIn` for a flow sent on `ATE port 2` reports
      `ingress_port == "11"`, and every `PacketIn` for a flow sent on
      `ATE port 3` reports `ingress_port == "12"`.
    * Every probe `PacketIn` reports `target_egress_port == "10"`.
  * **Fail**:
    * Any `PacketIn` reports an `ingress_port` other than the physical member
      the probe was sent on (including the aggregate interface or the other
      member), any `target_egress_port` other than `"10"`, missing metadata,
      a probe that matches no flow, unmet delivery, or a probe leaked to
      `ATE port 1`.

### Cleanup

Upon completion of all subtests (whether passing or failing), restore the DUT
and ATE to their baseline operational states:

1. Stop any active OTG traffic streams and OTG port packet captures.
2. Delete both IPv4 and IPv6 traceroute `acl_wbb_ingress_table` entries via
   `P4Runtime.Write` (`Update.Type = DELETE`) and close the P4RT stream
   channel.
3. Flush all gRIBI AFT entries in `TE_VRF_111` and `DEFAULT` via `gRIBI.Flush`
   and close the gRIBI client session.
4. Remove the `vrf_selection_policy_transit` interface binding, policy
   forwarding configuration, `TE_VRF_111` network instance, static routes,
   LACP and aggregate interfaces (`Port-Channel1`, `Port-Channel2`), and
   re-enable LLDP (`/lldp/config/enabled = true`) via `gNMI.Set`.

## Canonical OC

The following JSON is the complete DUT configuration used by the test. The
`policy-forwarding` portion (`vrf_selection_policy_transit` and its binding
to `port1`) is present only while `P4RT-5.4.3` and `P4RT-5.4.4` run, as
described in [Tunneled transit prerequisites](#tunneled-transit-prerequisites).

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
                "interface-id": "port1"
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
                      "ipv4": {
                        "config": {
                          "protocol": 4,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 1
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
                      "ipv4": {
                        "config": {
                          "protocol": 41,
                          "source-address": "198.51.100.111/32"
                        }
                      },
                      "sequence-id": 2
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
                "identifier": "STATIC",
                "name": "STATIC"
              },
              "identifier": "STATIC",
              "name": "STATIC",
              "static-routes": {
                "static": [
                  {
                    "config": {
                      "prefix": "198.18.255.1/32"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "192.0.2.6"
                          },
                          "index": "0"
                        },
                        {
                          "config": {
                            "index": "1",
                            "next-hop": "192.0.2.10"
                          },
                          "index": "1"
                        }
                      ]
                    },
                    "prefix": "198.18.255.1/32"
                  },
                  {
                    "config": {
                      "prefix": "198.18.0.0/24"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "198.18.255.1"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "198.18.0.0/24"
                  },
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
                      "prefix": "2001:db8:18f::1/128"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "2001:db8:2::2"
                          },
                          "index": "0"
                        },
                        {
                          "config": {
                            "index": "1",
                            "next-hop": "2001:db8:3::2"
                          },
                          "index": "1"
                        }
                      ]
                    },
                    "prefix": "2001:db8:18f::1/128"
                  },
                  {
                    "config": {
                      "prefix": "2001:db8:180::/64"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "config": {
                            "index": "0",
                            "next-hop": "2001:db8:18f::1"
                          },
                          "index": "0"
                        }
                      ]
                    },
                    "prefix": "2001:db8:180::/64"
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
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/state/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/aggregation/config/min-links:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/id:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/config/aggregate-id:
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
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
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
  /network-instances/network-instance/policy-forwarding/interfaces/interface/state/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:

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
  # p4runtime:
  #   P4Runtime.SetForwardingPipelineConfig:
  #   P4Runtime.Write:
  #   P4Runtime.StreamChannel:
```

## Required DUT platform

* FFF
