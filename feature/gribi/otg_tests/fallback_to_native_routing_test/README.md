# TE-1.21: gRIBI Tunnel Fallback to Native Routing

## Summary

This test verifies that when a gRIBI client explicitly redirects existing gRIBI
tunnel routes to a next hop that falls back to the default network instance,
the DUT forwards the traffic using the underlying native BGP or IS-IS route.

Traffic from ATE `port1` is steered by a VRF selection policy into the
non-default network instance `ENCAP_TE_VRF_A`. There, gRIBI `IPv4Entry` and
`IPv6Entry` routes for `1,000` BGP-learned or `1,000` IS-IS-learned prefixes
initially point to an IP-in-IP encapsulation next hop, so the traffic leaves the
DUT encapsulated towards ATE `port2`. A gRIBI `Modify` then `REPLACE`s the
entries so that they reference a fallback next-hop group whose only next hop
carries `network_instance: DEFAULT`. The DUT must then forward the original,
unencapsulated packets according to the native BGP route (ATE `port3`) or IS-IS
route (ATE `port4`) in `DEFAULT`, with at most `1 s` of traffic loss, while gNMI
AFT telemetry and `gRIBI.Get` reflect the updated gRIBI intent. Two negative
subtests verify that fallback traffic is dropped when `DEFAULT` has no route for
the destination, and when the native route is withdrawn while fallback is
active.

The fallback is expressed entirely through gRIBI. The fallback next hop sets
only `network_instance` (`/afts/next-hops/next-hop/state/network-instance`,
"the network-instance within which the next-hop should be resolved"), with no
`ip_address`, `interface_ref`, `encapsulate_header`, `encap_header` or
`decapsulate_header`, which instructs the DUT to look up the packet in the
`DEFAULT` network instance. This is the same next hop that RT-14.2 and TE-16.2
use to redirect `ENCAP_TE_VRF_A` traffic to `DEFAULT`. No decapsulation is
involved, because the traffic received on DUT `port1` is native IPv4 and IPv6.
The policy-forwarding leaf `decap-fallback-network-instance` is not used by this
test: it is only meaningful together with `decap-network-instance`, for received
tunneled traffic.

TE-1.21 complements TE-1.22 (the DUT must not fall back autonomously when a
gRIBI next hop fails) and TE-1.23 (gRIBI precedence over BGP for the same prefix
in the same network instance, and reversion on gRIBI `DELETE`). TE-1.21 covers
the explicit, controller-requested fallback from a gRIBI tunnel in a non-default
network instance to native routing in `DEFAULT`.

## Testbed type

* [`TESTBED_DUT_ATE_4LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Procedure

### Test environment setup

```text
                     +---------------------------+
  [ ATE port1 ] -----| port1               port2 |----- [ ATE port2 ]
  (traffic source)   |                           |      (gRIBI IP-in-IP tunnel path)
                     |            DUT            |
                     |         (AS 65537)  port3 |----- [ ATE port3 ]
                     |                           |      (IS-IS + eBGP AS 65536: native BGP path)
                     |         loopback0   port4 |----- [ ATE port4 ]
                     |                           |      (IS-IS: native IS-IS path)
                     +---------------------------+
```

* Throughout this test, `DEFAULT` denotes the DUT's default network instance
  (type `DEFAULT_INSTANCE`), whatever name the platform uses for it. The same
  name is used in OC paths and in all gRIBI `network_instance` fields.
* Connect DUT `port1` to ATE `port1`, DUT `port2` to ATE `port2`, DUT `port3` to
  ATE `port3` and DUT `port4` to ATE `port4`. All four links run at the same
  speed of at least `10 Gbps`. Each ATE port uses a MAC address whose last octet
  is unique, which the traffic measurement relies on. Configure the following
  addresses:
  * **Link 1 (Traffic Source)**: DUT `port1` `192.0.2.1/30` and
    `2001:db8:1::1/126`; ATE `port1` `192.0.2.2/30` and `2001:db8:1::2/126`, MAC
    `02:00:01:01:01:01`.
  * **Link 2 (gRIBI Tunnel Path)**: DUT `port2` `192.0.2.5/30` and
    `2001:db8:2::1/126`; ATE `port2` `192.0.2.6/30` and `2001:db8:2::2/126`, MAC
    `02:00:02:01:01:02`.
  * **Link 3 (Native BGP Path, BGP over IS-IS)**: DUT `port3` `192.0.2.9/30` and
    `2001:db8:3::1/126`; ATE `port3` `192.0.2.10/30` and `2001:db8:3::2/126`,
    MAC `02:00:03:01:01:03`.
  * **Link 4 (Native IS-IS Path)**: DUT `port4` `192.0.2.13/30` and
    `2001:db8:4::1/126`; ATE `port4` `192.0.2.14/30` and `2001:db8:4::2/126`,
    MAC `02:00:04:01:01:04`.
  * **DUT `loopback0`**: `198.51.100.1/32` and `2001:db8:100::1/128`. It is the
    eBGP session source and the outer source address of the gRIBI tunnel.
  * **ATE `port3` loopback**: `198.51.100.2/32` and `2001:db8:100::2/128`,
    configured on the emulated router behind ATE `port3`.
  * The tunnel endpoint `198.51.100.10` is not configured on any device. It is
    only programmed by gRIBI (see the base gRIBI objects below).
* Configure the following network instances. All DUT interfaces, including
  `loopback0`, are in `DEFAULT`.
  * `ENCAP_TE_VRF_A` (type `L3VRF`) contains only the gRIBI `IPv4Entry` and
    `IPv6Entry` routes under test. It has no interfaces, no
    `fallback-network-instance` and no default route, so a packet whose
    destination has no gRIBI entry in `ENCAP_TE_VRF_A` is dropped. Traffic can
    therefore only reach a native route through the explicit gRIBI fallback
    next hop.
  * `TE_VRF_111` (type `L3VRF`) contains only the gRIBI route for the tunnel
    endpoint `198.51.100.10/32`, in which the outer IP-in-IP header is looked
    up.
* Configure the policy-forwarding policy `vrf_selection_policy` (type
  `VRF_SELECTION_POLICY`) in `DEFAULT` and apply it to DUT `port1` with
  `apply-vrf-selection-policy`:
  * Rule `1`: IPv4 `source-address` `192.0.2.2/32` and `protocol` `17` (UDP),
    action `network-instance` `ENCAP_TE_VRF_A`.
  * Rule `2`: IPv6 `source-address` `2001:db8:1::2/128` and `protocol` `17`
    (UDP), action `network-instance` `ENCAP_TE_VRF_A`.
  * Rule `3`: no match criteria, action `network-instance` `DEFAULT`.
  * All test flows are UDP. Matching on UDP keeps control-plane traffic from
    ATE `port1`, such as IPv6 Neighbor Discovery, in `DEFAULT`.
* Configure IS-IS in `DEFAULT` (Level 2 only, wide metrics, area `49.0001`,
  IPv4 and IPv6 unicast):
  * DUT NET `49.0001.1920.0000.2001.00`, with point-to-point interfaces `port3`
    and `port4`, and `loopback0` as a passive interface.
  * The emulated router behind ATE `port3` (system ID `1920.0000.2010`)
    advertises its loopback `198.51.100.2/32` and `2001:db8:100::2/128`.
  * The emulated router behind ATE `port4` (system ID `1920.0000.2014`)
    advertises the IS-IS prefixes listed below.
* Configure eBGP between DUT `loopback0` (AS `65537`, router-id
  `198.51.100.1`) and the ATE `port3` loopback (AS `65536`), using the
  permissive routing policy `ACCEPT_ALL` (`policy-result = ACCEPT_ROUTE`) as
  import and export policy:
  * An IPv4 session between `198.51.100.1` and `198.51.100.2` for IPv4-Unicast,
    and an IPv6 session between `2001:db8:100::1` and `2001:db8:100::2` for
    IPv6-Unicast.
  * On the DUT, source each session from `loopback0` by setting
    `transport/config/local-address` either to the `loopback0` address of the
    session's address family or to the interface name `loopback0` (the leaf
    accepts both forms), and set `ebgp-multihop` `enabled = true` with
    `multihop-ttl = 2`. The sessions are established over the IS-IS-learned
    loopback routes, so the BGP next hops (`198.51.100.2` and
    `2001:db8:100::2`) resolve through IS-IS to ATE `port3`.
* Advertise the following routes. All ranges are disjoint. IPv4 ranges step by
  `0.0.1.0`; IPv6 ranges are consecutive `/64` prefixes (the fourth hextet
  increments by 1).

  | Origin | Advertised by | IPv4 prefixes | IPv6 prefixes | OTG route ranges |
  | --- | --- | --- | --- | --- |
  | BGP | ATE `port3` (next hop: ATE `port3` loopback) | `1,000`: `100.64.0.0/24` to `100.67.231.0/24` | `1,000`: `2001:db8:1000::/64` to `2001:db8:1000:3e7::/64` | `bgp-v4-withdraw` (`100.64.0.0/24` only), `bgp-v4-main` (the other `999` IPv4 prefixes), `bgp-v6` |
  | IS-IS | ATE `port4` | `1,000`: `100.68.0.0/24` to `100.71.231.0/24` | `1,000`: `2001:db8:2000::/64` to `2001:db8:2000:3e7::/64` | `isis-v4`, `isis-v6` |
  | None (negative test) | Not advertised | `100.72.0.0/24` | `2001:db8:3000::/64` | None |

* Apply the DUT configuration shown in [Canonical OC](#canonical-oc) with
  `gNMI.Set`. Start the OTG protocols and resolve IPv4 ARP and IPv6 Neighbor
  Discovery on all 4 ports before starting any traffic. Then verify, using
  `gNMI.Subscribe` (`ON_CHANGE`):
  * All 4 DUT ports and `loopback0` report `oper-status` `UP`.
  * The IS-IS adjacencies on DUT `port3` and `port4` report `adjacency-state`
    `UP`.
  * Both eBGP sessions report `session-state` `ESTABLISHED`, and each reports
    `prefixes/received = 1,000` for its AFI-SAFI.
  * The `DEFAULT` AFT contains all `2,000` BGP prefixes with
    `origin-protocol = BGP` and all `2,000` IS-IS prefixes with
    `origin-protocol = ISIS`, and contains no entry whose prefix covers
    `100.72.0.1` or `2001:db8:3000::1` (longest-prefix match, including
    `0.0.0.0/0` and `::/0`).
  * Where a platform does not support streaming telemetry for one of these
    paths (for example IS-IS adjacency state), the same condition is verified
    with `gNMI.Get` within the same time limit.
* Establish a single gRIBI `Modify` stream to the DUT that is used for the whole
  test, with session parameters `redundancy = SINGLE_PRIMARY`,
  `persistence = PRESERVE` and `ack_type = RIB_AND_FIB_ACK`. Become the primary
  client: send a `ModifyRequest` containing only
  `election_id = {high: 0, low: 1}` to learn the highest election ID known to
  the DUT from `ModifyResponse.election_id` (gRIBI specification section
  4.1.2.1), then send that value incremented by 1, and use it for all subsequent
  operations. Execute `gRIBI.Flush` for all network instances
  (`network_instance.all`, with the session's election ID or with election
  override) and verify with `gRIBI.Get` (`network_instance.all`, `aft = ALL`)
  that no gRIBI entries are present.
* **gRIBI result evaluation**: the same `Modify` stream, object IDs and prefixes
  are reused across subtests, so every batch of operations is evaluated only on
  the `AFTResult`s of the operations sent in that batch (matched by operation
  ID); results of earlier batches must never satisfy a check. A batch passes
  only if each of its operations has a `FIB_PROGRAMMED` result and none of its
  results is `FAILED` or `FIB_FAILED`. Each batch is awaited with a bounded
  deadline (for example `2 min`), and `T_prog` is computed from the receive
  timestamps of that batch's results.
* **Base gRIBI objects**: the tunnel subtests (TE-1.21.1 to TE-1.21.4) start by
  programming the following entries with `ADD` operations, in the order NH,
  NHG, `IPv4Entry`, and await `FIB_PROGRAMMED` for all of them:

  ```text
  // Network instance DEFAULT
  NH#10  -> { ip_address: "192.0.2.6" }              // ATE port2
  NHG#10 -> { {NH#10, weight: 1} }

  // Network instance TE_VRF_111
  IPv4Entry {198.51.100.10/32} -> NHG#10 (next_hop_group_network_instance: "DEFAULT")
  ```

  `NH#10` resolves through ARP to the MAC address of ATE `port2`; no MAC
  override is programmed. A platform that needs a static ARP entry for gRIBI
  next hops must map `192.0.2.6` to the MAC address of ATE `port2`, because the
  `rx(port2)` attribution relies on the destination MAC address of the received
  frames.

* **Tunnel gRIBI objects** (network instance `DEFAULT`), programmed in the same
  batch as the entries that reference them. gRIBI IP-in-IP next hops carry only
  the outer source and destination addresses, so no outer TTL or DSCP is
  programmed (TTL and DSCP handling across encapsulation is covered by
  TE-16.1).

  ```text
  NH#1   -> {
    encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4
    ip_in_ip {
      src_ip: "198.51.100.1"                       // DUT loopback0
      dst_ip: "198.51.100.10"                      // tunnel endpoint
    }
    network_instance: "TE_VRF_111"                 // lookup of the outer header
  }
  NHG#1  -> { {NH#1, weight: 1} }
  ```

* **Fallback gRIBI objects** (network instance `DEFAULT`), programmed in the
  same batch as the operations that reference them:

  ```text
  NH#2   -> { network_instance: "DEFAULT" }        // look up the packet in DEFAULT
  NHG#2  -> { {NH#2, weight: 1} }
  ```

* **Traffic profile**: all flows below are defined once in the OTG
  configuration, so that no configuration push restarts the emulated protocols
  during the test; each subtest starts and stops only the flows it names. Every
  flow is transmitted from ATE `port1` with `512`-byte frames at `10,000 fps`,
  carries a UDP header (source port `49152`, destination port `50000`) with
  inner IPv4 `TTL = 64` or IPv6 `Hop Limit = 64`, and has the receive ports
  `port2`, `port3` and `port4`. Flows with `1,000` destinations advance the
  destination address on every frame, so each destination prefix receives `10`
  frames per second. The same OTG configuration also defines packet captures on
  ATE `port2`, `port3` and `port4` (captures cannot be added later without a
  configuration push). Each capture step starts and stops capture only on the
  port it names, so capture never runs on more than one port at a time.

  | Flow | Source | Destinations |
  | --- | --- | --- |
  | `Flow-BGP-v4` | `192.0.2.2` | `100.64.0.1` to `100.67.231.1` (`1,000` addresses, step `0.0.1.0`) |
  | `Flow-BGP-v6` | `2001:db8:1::2` | `2001:db8:1000::1` to `2001:db8:1000:3e7::1` (`1,000` addresses, fourth hextet incremented by 1) |
  | `Flow-ISIS-v4` | `192.0.2.2` | `100.68.0.1` to `100.71.231.1` (`1,000` addresses, step `0.0.1.0`) |
  | `Flow-ISIS-v6` | `2001:db8:1::2` | `2001:db8:2000::1` to `2001:db8:2000:3e7::1` (`1,000` addresses, fourth hextet incremented by 1) |
  | `Flow-NoRoute-v4` | `192.0.2.2` | `100.72.0.1` |
  | `Flow-NoRoute-v6` | `2001:db8:1::2` | `2001:db8:3000::1` |
  | `Flow-Withdraw-v4` | `192.0.2.2` | `100.64.0.1` |
  | `Flow-Control-v4` | `192.0.2.2` | `100.64.1.1` |

* **Measurement definitions** (the counters used in pass/fail criteria are read
  after traffic has been stopped and the transmit state of every flow reports
  stopped):
  * `tx` and `rx`: per-flow transmitted and received frames from OTG flow
    metrics, where `rx` is summed over `port2`, `port3` and `port4`. The number
    of lost frames of a flow is `tx - rx`.
  * `rx(portN)`: per-flow frames received on ATE `portN`, attributed with OTG
    egress tracking on the last octet of the received Ethernet destination MAC
    address (bit offset `40`, length `8`), which is `02`, `03` or `04` for ATE
    `port2`, `port3` or `port4`. Control-plane frames (IS-IS, BGP, ARP, ND) are
    not flow frames and are therefore never counted.
  * A port without an egress-tracking entry for a flow has `rx(portN) = 0`.
  * Traffic windows are defined by transmitted frame counts, not by elapsed
    time. Every wait is an event-driven `gNMI.Subscribe` watch on the OTG flow
    counter `out-pkts`, and a stopped flow is detected by a watch on the OTG
    flow `transmit` state; fixed sleeps and polling loops are not used. If a
    started flow does not reach the frame count of its window within twice the
    nominal duration, the test fails, so no criterion can pass with `tx = 0`.
  * `tx` and `rx` count only the frames of the current window.
  * Steady-state window: start the flows, keep them running until every started
    flow reports `tx >= 300,000` frames (`30 s` at `10,000 fps`), then stop
    them.
  * Transition run: start the flow; when it reports `tx >= 100,000` frames
    (`10 s`), perform the gRIBI operation; when the AFT convergence condition of
    the subtest is met, record its `tx` as `tx_conv`, keep the flow running
    until `tx >= tx_conv + 100,000` frames, then stop it.
  * Every criterion that expects `rx = 0` also requires that `in-pkts` of DUT
    `port1` (`/interfaces/interface/state/counters/in-pkts`) increased during
    the window by at least the summed `tx` of the window's flows, which proves
    that the frames reached the DUT and were dropped by it.
  * `T_prog`: time from sending the first `ModifyRequest` of a batch to
    receiving the last `FIB_PROGRAMMED` `AFTResult` of that batch.
  * Data-plane convergence time of a flow: its lost frames divided by its rate
    (`10,000 fps`).
* **AFT validation at scale**: conditions over many AFT entries are evaluated
  from one streaming subscription per AFT table (the `afts` container of
  `ENCAP_TE_VRF_A`, and the `ipv4-unicast` and `ipv6-unicast` tables of
  `DEFAULT`), not with one RPC per prefix. The next-hop-group and next hop
  referenced by the gRIBI entries are read once by key.
* **Baseline isolation check**: with no gRIBI entries programmed, run one
  steady-state window with `Flow-BGP-v4`, `Flow-BGP-v6`, `Flow-ISIS-v4` and
  `Flow-ISIS-v6`. Every flow must have `rx = 0` (`100%` loss), including the
  DUT `port1` `in-pkts` condition. On platforms that report it,
  `state/matched-pkts` of rules `1` and `2` of `vrf_selection_policy` must
  increase by at least the summed IPv4 and IPv6 `tx`, respectively. Together
  with the encapsulated forwarding verified in Step 3 of the common fallback
  procedure, this proves that the VRF selection policy steers the traffic into
  `ENCAP_TE_VRF_A` and that the DUT does not fall back to `DEFAULT`
  implicitly.

### Common fallback procedure (TE-1.21.1 to TE-1.21.4)

TE-1.21.1 to TE-1.21.4 each run the following procedure with the parameters
listed in the subtest:

* `<entries>`: the `1,000` prefixes programmed as `IPv4Entry` or `IPv6Entry` in
  `ENCAP_TE_VRF_A`.
* `<flow>`: the OTG flow whose destinations lie in `<entries>`.
* `<native-port>`: the ATE port of the native route; `<other-port>`: the other
  native ATE port.
* `<native-protocol>`: the expected `origin-protocol` of the native routes for
  `<entries>` in the `DEFAULT` AFT.

* **Subtest cleanup** is registered when the subtest starts, so that it also
  runs when any step fails: stop the flows and packet captures started by the
  subtest, and execute `gRIBI.Flush` for all network instances. Step 8 performs
  the same flush explicitly and validates its result.
* **Step 1 - Program the gRIBI tunnel routes**:
  * Program the base gRIBI objects.
  * Send `ADD` operations for `NH#1`, `NHG#1` and the `1,000` `<entries>`, in
    that order and without waiting for acknowledgements between objects:

    ```text
    IPv4Entry or IPv6Entry {<entries> (ENCAP_TE_VRF_A)} -> NHG#1 (next_hop_group_network_instance: "DEFAULT")  // 1,000 entries
    ```

* **Step 2 - Validate the initial gRIBI programming**:
  * Await the results once, after the complete sequence has been sent (some
    platforms defer the NH and NHG acknowledgement until the objects are
    referenced by an entry). Every operation must return `FIB_PROGRAMMED` and
    `T_prog` must be `<= 10 s`. Any `FAILED` or `FIB_FAILED` result fails the
    test.
  * Verify via `gNMI.Subscribe` (`ON_CHANGE`) that, within `30 s` of the last
    `FIB_PROGRAMMED` result:
    * All `1,000` `<entries>` are present in the `ENCAP_TE_VRF_A` AFT with
      `origin-protocol = GRIBI`, `next-hop-group-network-instance = DEFAULT` and
      a `next-hop-group` that identifies a `DEFAULT` AFT next-hop-group
      reporting `state/programmed-id = 1`. The AFT `state/id` is
      device-assigned and is not required to equal the gRIBI ID.
    * That next-hop-group has exactly one member, with `weight = 1`, whose AFT
      next hop reports `state/programmed-index = 1`,
      `ip-in-ip/state/src-ip = 198.51.100.1`,
      `ip-in-ip/state/dst-ip = 198.51.100.10` and
      `state/encapsulate-header = IPV4`. On platforms that do not report
      `state/encapsulate-header` in AFT telemetry, this leaf is not checked;
      the encapsulation is still verified by the `ip-in-ip` leaves and by the
      packet capture in Step 3.
    * The native routes for `<entries>` are still present in the `DEFAULT` AFT
      with `origin-protocol = <native-protocol>`.
  * Issue `gRIBI.Get` (`aft = ALL`) for `ENCAP_TE_VRF_A` and verify that it
    returns exactly the `1,000` `<entries>`, each pointing to `NextHopGroup 1`
    in `DEFAULT`, with `rib_status = PROGRAMMED` and
    `fib_status = PROGRAMMED`.
* **Step 3 - Validate forwarding through the gRIBI tunnel**:
  * Start packet capture on ATE `port2`, then run one steady-state window with
    `<flow>`, stopping the capture as soon as `<flow>` reports `tx >= 5,000`
    frames.
  * Pass criteria:
    * `0` lost frames, `rx(port2) = rx` and `rx(port3) = rx(port4) = 0`.
    * Every captured flow frame on ATE `port2` is an IP-in-IP packet with outer
      source `198.51.100.1`, outer destination `198.51.100.10` and outer IP
      protocol `4` (inner IPv4 packet) or `41` (inner IPv6 packet), and its
      inner destination lies in `<entries>`. The capture contains at least
      `1,000` such frames.
* **Step 4 - Send the explicit fallback `Modify`**:
  * Start a transition run with `<flow>`. When `<flow>` reports
    `tx >= 100,000` frames, send the following operations on the same `Modify`
    stream, without waiting for acknowledgements between objects: `ADD` for the
    fallback gRIBI objects `NH#2` and `NHG#2`, followed by `REPLACE` operations
    (gRIBI specification section 4.1.3) for all `1,000` `<entries>` in
    `ENCAP_TE_VRF_A` that change `next_hop_group` from `1` to `2`. All other
    fields of the entries are unchanged.

    ```text
    NH#2   -> { network_instance: "DEFAULT" }
    NHG#2  -> { {NH#2, weight: 1} }
    IPv4Entry or IPv6Entry {<entries> (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")  // REPLACE, 1,000 entries
    ```

* **Step 5 - Validate the fallback intent in gRIBI and AFT telemetry**:
  * Every operation returns `FIB_PROGRAMMED`, and `T_prog` is `<= 10 s`. Any
    `FAILED` or `FIB_FAILED` result fails the test.
  * Verify via `gNMI.Subscribe` (`ON_CHANGE`) that, within `30 s` of the last
    `FIB_PROGRAMMED` result (the AFT convergence condition of this procedure):
    * All `1,000` `<entries>` in the `ENCAP_TE_VRF_A` AFT report
      `origin-protocol = GRIBI`, `next-hop-group-network-instance = DEFAULT`
      and a `next-hop-group` that identifies a `DEFAULT` AFT next-hop-group
      reporting `state/programmed-id = 2`.
    * That next-hop-group has exactly one member, with `weight = 1`, whose AFT
      next hop reports `state/programmed-index = 2` and
      `state/network-instance = DEFAULT`, and reports no `state/ip-address`, no
      `state/encapsulate-header`, no `ip-in-ip` addresses and no
      `encap-headers/encap-header` entry. On platforms that do not report
      `state/encapsulate-header` in AFT telemetry, its absence carries no
      information; the other conditions, the `gRIBI.Get` check of
      `NextHop 2` below and the packet capture in Step 7 verify that `NH#2`
      performs no encapsulation.
    * The native routes for `<entries>` are still present in the `DEFAULT` AFT
      with `origin-protocol = <native-protocol>`, and the next hops of their
      next-hop-groups report `interface-ref/state/interface` equal to the DUT
      port connected to ATE `<native-port>`.
  * Issue `gRIBI.Get` (`aft = ALL`) for `ENCAP_TE_VRF_A` and verify that it
    returns exactly the `1,000` `<entries>`, each pointing to `NextHopGroup 2`
    in `DEFAULT`, with `rib_status = PROGRAMMED` and
    `fib_status = PROGRAMMED`. Issue `gRIBI.Get` (`aft = ALL`) for `DEFAULT`
    and verify that `NextHop 2` is returned with `network_instance = DEFAULT`
    and no other forwarding attribute.
* **Step 6 - Transition pass/fail criteria** (the transition run ends when
  `<flow>` reports `tx >= tx_conv + 100,000` frames):
  * `<flow>` loses at most `10,000` frames (data-plane convergence time
    `<= 1 s`).
* **Step 7 - Validate forwarding over the native route**:
  * Start packet capture on ATE `<native-port>`, then run one steady-state
    window with `<flow>`, stopping the capture as soon as `<flow>` reports
    `tx >= 5,000` frames.
  * Pass criteria:
    * `0` lost frames, `rx(<native-port>) = rx`, `rx(port2) = 0` and
      `rx(<other-port>) = 0`.
    * Every captured flow frame on ATE `<native-port>` is an unencapsulated
      IPv4 or IPv6 packet carrying UDP whose destination lies in `<entries>`.
      The capture contains at least `1,000` such frames and no IP-in-IP frame
      (outer IP protocol `4` or `41`).
* **Step 8 - Subtest cleanup**:
  * Execute `gRIBI.Flush` for all network instances. Verify via `gRIBI.Get`
    that no gRIBI entries remain, and via `gNMI.Subscribe` that the
    `ENCAP_TE_VRF_A` AFT contains no entries.

### TE-1.21.1 - Fallback from gRIBI Tunnel to Native IPv4 BGP Route

Run the common fallback procedure with:

* `<entries>`: `1,000` `IPv4Entry` prefixes `100.64.0.0/24` to
  `100.67.231.0/24`.
* `<flow>`: `Flow-BGP-v4`.
* `<native-port>`: `port3`; `<other-port>`: `port4`.
* `<native-protocol>`: `BGP` (next hop `198.51.100.2`, resolved through IS-IS
  on Link 3).

### TE-1.21.2 - Fallback from gRIBI Tunnel to Native IPv6 BGP Route

Run the common fallback procedure with:

* `<entries>`: `1,000` `IPv6Entry` prefixes `2001:db8:1000::/64` to
  `2001:db8:1000:3e7::/64`.
* `<flow>`: `Flow-BGP-v6`.
* `<native-port>`: `port3`; `<other-port>`: `port4`.
* `<native-protocol>`: `BGP` (next hop `2001:db8:100::2`, resolved through IS-IS
  on Link 3).

### TE-1.21.3 - Fallback from gRIBI Tunnel to Native IPv4 IS-IS Route

Run the common fallback procedure with:

* `<entries>`: `1,000` `IPv4Entry` prefixes `100.68.0.0/24` to
  `100.71.231.0/24`.
* `<flow>`: `Flow-ISIS-v4`.
* `<native-port>`: `port4`; `<other-port>`: `port3`.
* `<native-protocol>`: `ISIS`.

### TE-1.21.4 - Fallback from gRIBI Tunnel to Native IPv6 IS-IS Route

Run the common fallback procedure with:

* `<entries>`: `1,000` `IPv6Entry` prefixes `2001:db8:2000::/64` to
  `2001:db8:2000:3e7::/64`.
* `<flow>`: `Flow-ISIS-v6`.
* `<native-port>`: `port4`; `<other-port>`: `port3`.
* `<native-protocol>`: `ISIS`.

### TE-1.21.5 - Negative Test: Fallback without a Native Route

* **Subtest cleanup** is registered when the subtest starts, so that it also
  runs when any step fails: stop the flows started by the subtest, and execute
  `gRIBI.Flush` for all network instances. Step 4 performs the same flush
  explicitly and validates its result.
* **Step 1 - Verify that no native route exists**:
  * Verify, from one read of the `ipv4-unicast` and `ipv6-unicast` AFT tables
    of `DEFAULT`, that no entry's prefix covers `100.72.0.1` or
    `2001:db8:3000::1` (longest-prefix match, including `0.0.0.0/0` and
    `::/0`). An absent value is a successful result; an RPC error fails the
    test.
* **Step 2 - Program the fallback entries**:
  * Send `ADD` operations for `NH#2`, `NHG#2` and the following entries, in that
    order and without waiting for acknowledgements between objects:

    ```text
    IPv4Entry {100.72.0.0/24 (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")
    IPv6Entry {2001:db8:3000::/64 (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")
    IPv4Entry {100.64.1.0/24 (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")  // positive control
    ```

  * Every operation returns `FIB_PROGRAMMED`. The fallback next hop is valid
    even though the lookup in `DEFAULT` has no match for the first two entries,
    and a valid next hop must not cause a `FAILED` result (gRIBI specification
    section 4.1.3.2).
  * Verify via `gNMI.Subscribe` (`ON_CHANGE`) that, within `30 s`, all three
    entries are present in the `ENCAP_TE_VRF_A` AFT with
    `origin-protocol = GRIBI` and a `next-hop-group` that identifies a
    `DEFAULT` AFT next-hop-group reporting `state/programmed-id = 2`, and via
    `gRIBI.Get` that all three entries are returned with
    `fib_status = PROGRAMMED`.
* **Step 3 - Validate that the traffic without a native route is dropped**:
  * Run one steady-state window with `Flow-NoRoute-v4`, `Flow-NoRoute-v6` and
    `Flow-Control-v4`.
  * Pass criteria:
    * `Flow-NoRoute-v4` and `Flow-NoRoute-v6` each have `rx = 0`, including
      the DUT `port1` `in-pkts` condition; that is, `100%` of this traffic is
      dropped by the DUT and `rx(port2) = rx(port3) = rx(port4) = 0`.
    * `Flow-Control-v4` has `0` lost frames and `rx(port3) = rx`, which proves
      that the same fallback next hop forwards traffic when `DEFAULT` has a
      route.
* **Step 4 - Subtest cleanup**:
  * Execute `gRIBI.Flush` for all network instances and verify via `gRIBI.Get`
    that no gRIBI entries remain.

### TE-1.21.6 - Negative Test: Native Route Withdrawal during Fallback

* **Subtest cleanup** is registered when the subtest starts, so that it also
  runs when any step fails: stop the flows started by the subtest, re-advertise
  the OTG route range `bgp-v4-withdraw` (re-advertising an advertised range is
  harmless), and execute `gRIBI.Flush` for all network instances. Step 5
  performs the same flush explicitly and validates its result.
* **Step 1 - Program the fallback entries and verify native forwarding**:
  * Send `ADD` operations for `NH#2`, `NHG#2` and the following entries, in that
    order and without waiting for acknowledgements between objects, and await
    `FIB_PROGRAMMED` for all of them:

    ```text
    IPv4Entry {100.64.0.0/24 (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")
    IPv4Entry {100.64.1.0/24 (ENCAP_TE_VRF_A)} -> NHG#2 (next_hop_group_network_instance: "DEFAULT")
    ```

  * Run one steady-state window with `Flow-Withdraw-v4` and `Flow-Control-v4`.
    Pass criteria: both flows have `0` lost frames and `rx(port3) = rx`.
* **Step 2 - Withdraw the native BGP route**:
  * Withdraw the OTG route range `bgp-v4-withdraw` (`100.64.0.0/24`) on ATE
    `port3`. The BGP sessions stay up.
  * Verify via `gNMI.Subscribe` (`ON_CHANGE`) that, within `30 s`:
    * The DUT's IPv4 neighbor `198.51.100.2` reports
      `prefixes/received = 999`.
    * No entry of the `DEFAULT` AFT covers `100.64.0.1` any more
      (longest-prefix match), while `100.64.1.0/24` is still present with
      `origin-protocol = BGP`.
    * Both gRIBI entries are still present in the `ENCAP_TE_VRF_A` AFT with
      `origin-protocol = GRIBI` and a `next-hop-group` that identifies a
      `DEFAULT` AFT next-hop-group reporting `state/programmed-id = 2`; the
      gRIBI intent is unchanged.
* **Step 3 - Validate that the traffic for the withdrawn prefix is dropped**:
  * Run one steady-state window with `Flow-Withdraw-v4` and `Flow-Control-v4`.
  * Pass criteria: `Flow-Withdraw-v4` has `rx = 0` (`100%` loss on all ATE
    ports); `Flow-Control-v4` has `0` lost frames and `rx(port3) = rx`.
* **Step 4 - Re-advertise the native BGP route**:
  * Re-advertise the OTG route range `bgp-v4-withdraw` on ATE `port3`, and
    verify via `gNMI.Subscribe` (`ON_CHANGE`) that, within `30 s`,
    `prefixes/received` of neighbor `198.51.100.2` returns to `1,000` and
    `100.64.0.0/24` is present in the `DEFAULT` AFT with
    `origin-protocol = BGP`.
  * Run one steady-state window with `Flow-Withdraw-v4` and `Flow-Control-v4`.
    Pass criteria: both flows have `0` lost frames and `rx(port3) = rx`; that
    is, fallback forwarding resumes without any gRIBI operation.
* **Step 5 - Subtest cleanup**:
  * Execute `gRIBI.Flush` for all network instances and verify via `gRIBI.Get`
    that no gRIBI entries remain.

### Cleanup

These actions are registered during setup so that they also run if the test
aborts, and they run in the listed order (the gRIBI flush runs before
`ENCAP_TE_VRF_A` and `TE_VRF_111` are deleted):

* Stop all OTG traffic flows, packet captures and protocols.
* Execute `gRIBI.Flush` for all network instances (with the session's election
  ID or with election override) so that no gRIBI state remains, then close the
  gRIBI session.
* Revert all DUT configuration applied by this test to the pre-test baseline:
  the VRF selection policy and its interface binding, the network instances
  `ENCAP_TE_VRF_A` and `TE_VRF_111`, the BGP and IS-IS configuration, the
  routing policy `ACCEPT_ALL`, `loopback0` and the interface configuration.

## Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "Traffic Source Port 1",
          "enabled": true,
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port1",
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
          "description": "gRIBI Tunnel Egress Port 2",
          "enabled": true,
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port2",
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
        "config": {
          "description": "Native BGP Egress Port 3",
          "enabled": true,
          "name": "port3",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port3",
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
      },
      {
        "config": {
          "description": "Native IS-IS Egress Port 4",
          "enabled": true,
          "name": "port4",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port4",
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
                        "ip": "192.0.2.13",
                        "prefix-length": 30
                      },
                      "ip": "192.0.2.13"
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
                        "ip": "2001:db8:4::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:4::1"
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
          "description": "eBGP and gRIBI Tunnel Source Loopback",
          "enabled": true,
          "name": "loopback0",
          "type": "iana-if-type:softwareLoopback"
        },
        "name": "loopback0",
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
                        "ip": "198.51.100.1",
                        "prefix-length": 32
                      },
                      "ip": "198.51.100.1"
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
                        "ip": "2001:db8:100::1",
                        "prefix-length": 128
                      },
                      "ip": "2001:db8:100::1"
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
                  "apply-vrf-selection-policy": "vrf_selection_policy",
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
                  "policy-id": "vrf_selection_policy",
                  "type": "VRF_SELECTION_POLICY"
                },
                "policy-id": "vrf_selection_policy",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 1
                      },
                      "ipv4": {
                        "config": {
                          "protocol": 17,
                          "source-address": "192.0.2.2/32"
                        }
                      },
                      "sequence-id": 1
                    },
                    {
                      "action": {
                        "config": {
                          "network-instance": "ENCAP_TE_VRF_A"
                        }
                      },
                      "config": {
                        "sequence-id": 2
                      },
                      "ipv6": {
                        "config": {
                          "protocol": 17,
                          "source-address": "2001:db8:1::2/128"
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
                    "as": 65537,
                    "router-id": "198.51.100.1"
                  }
                },
                "neighbors": {
                  "neighbor": [
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                            "apply-policy": {
                              "config": {
                                "export-policy": [
                                  "ACCEPT_ALL"
                                ],
                                "import-policy": [
                                  "ACCEPT_ALL"
                                ]
                              }
                            },
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV4_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "198.51.100.2",
                        "peer-as": 65536
                      },
                      "ebgp-multihop": {
                        "config": {
                          "enabled": true,
                          "multihop-ttl": 2
                        }
                      },
                      "neighbor-address": "198.51.100.2",
                      "transport": {
                        "config": {
                          "local-address": "198.51.100.1"
                        }
                      }
                    },
                    {
                      "afi-safis": {
                        "afi-safi": [
                          {
                            "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                            "apply-policy": {
                              "config": {
                                "export-policy": [
                                  "ACCEPT_ALL"
                                ],
                                "import-policy": [
                                  "ACCEPT_ALL"
                                ]
                              }
                            },
                            "config": {
                              "afi-safi-name": "openconfig-bgp-types:IPV6_UNICAST",
                              "enabled": true
                            }
                          }
                        ]
                      },
                      "config": {
                        "enabled": true,
                        "neighbor-address": "2001:db8:100::2",
                        "peer-as": 65536
                      },
                      "ebgp-multihop": {
                        "config": {
                          "enabled": true,
                          "multihop-ttl": 2
                        }
                      },
                      "neighbor-address": "2001:db8:100::2",
                      "transport": {
                        "config": {
                          "local-address": "2001:db8:100::1"
                        }
                      }
                    }
                  ]
                }
              },
              "config": {
                "identifier": "openconfig-policy-types:BGP",
                "name": "BGP"
              },
              "identifier": "openconfig-policy-types:BGP",
              "name": "BGP"
            },
            {
              "config": {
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
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "port3"
                      },
                      "interface-id": "port3",
                      "interface-ref": {
                        "config": {
                          "interface": "port3",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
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
                        "circuit-type": "POINT_TO_POINT",
                        "enabled": true,
                        "interface-id": "port4"
                      },
                      "interface-id": "port4",
                      "interface-ref": {
                        "config": {
                          "interface": "port4",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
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
                        "enabled": true,
                        "interface-id": "loopback0",
                        "passive": true
                      },
                      "interface-id": "loopback0",
                      "interface-ref": {
                        "config": {
                          "interface": "loopback0",
                          "subinterface": 0
                        }
                      },
                      "levels": {
                        "level": [
                          {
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
          "name": "ENCAP_TE_VRF_A",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "ENCAP_TE_VRF_A"
      },
      {
        "config": {
          "name": "TE_VRF_111",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "name": "TE_VRF_111"
      }
    ]
  },
  "routing-policy": {
    "policy-definitions": {
      "policy-definition": [
        {
          "config": {
            "name": "ACCEPT_ALL"
          },
          "name": "ACCEPT_ALL",
          "statements": {
            "statement": [
              {
                "actions": {
                  "config": {
                    "policy-result": "ACCEPT_ROUTE"
                  }
                },
                "config": {
                  "name": "accept_all_stmt"
                },
                "name": "accept_all_stmt"
              }
            ]
          }
        }
      ]
    }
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
  /interfaces/interface/state/counters/in-pkts:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/programmed-id:
  /network-instances/network-instance/afts/next-hops/next-hop/encap-headers/encap-header/state/type:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/dst-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/src-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/afts/next-hops/next-hop/state/network-instance:
  /network-instances/network-instance/afts/next-hops/next-hop/state/programmed-index:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/protocol:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/state/matched-pkts:
  /network-instances/network-instance/protocols/protocol/bgp/global/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/as:
  /network-instances/network-instance/protocols/protocol/bgp/global/config/router-id:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/apply-policy/config/export-policy:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/apply-policy/config/import-policy:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/afi-safis/afi-safi/state/prefixes/received:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/config/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/ebgp-multihop/config/multihop-ttl:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/config/local-address:
  /network-instances/network-instance/protocols/protocol/config/identifier:
  /network-instances/network-instance/protocols/protocol/config/name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/passive:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /routing-policy/policy-definitions/policy-definition/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/config/policy-result:
  /routing-policy/policy-definitions/policy-definition/statements/statement/config/name:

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

* FFF
