# RT-2.13: Weighted-ECMP for IS-IS

## Summary

This is to ensure that,

*   Implementations can be configured for weighted equal cost multipath (ECMP)
    routing for IS-IS neighbors that are one hop away.

*   When WECMP is enabled, traffic destined to an IS-IS route represented by a
    multipath set of next-hop interfaces will be unequally distributed across
    the interfaces based on their bandwidth.

## Testbed type

[TESTBED_DUT_ATE_4LINKS](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Topology

LAG1 is made up of 2x100G ports (`port2`, `port3`), and LAG2 is made up of 1x100G port (`port4`). `port1` is a 1x100G singleton interface.

```mermaid
graph LR;
A[ATE1:INT] <-- IS-IS --> B[INT:DUT];
C[DUT:LAG1] <-- IS-IS --> D[LAG1:ATE2];
E[DUT:LAG2] <-- IS-IS --> F[LAG2:ATE2];
```

## Procedure

### Test environment setup

*   Configure 1 interface with 100GE port (`port1`) between DUT and ATE1.
*   Configure 2 aggregate interfaces between DUT and ATE2:
    *   `LAG1` with 2 100GE ports (`port2`, `port3`).
    *   `LAG2` with 1 100GE port (`port4`).
*   Configure IPv4 and IPv6 L2 adjacencies between DUT and ATE interfaces.
    Therefore, DUT will have:
    * 1xIS-IS adjacency with ATE1 `DUT:INT<->ATE1:INT`
    * 2xIS-IS adjacencies between DUT and ATE2:
        * `DUT:LAG1<->ATE2:LAG1`
        * `DUT:LAG2<->ATE2:LAG2`

    * Set ISIS parameters as
        * /network-instances/network-instance/protocols/protocol/isis/global/
            * afi-safi/af/config/afi-name: IPV4, IPV6
            * afi-safi/af/config/safi-name: UNICAST
            * afi-safi/af/config/enabled: true
            * config/level-capability = LEVEL_2
        * /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style = WIDE_METRIC


*   Attach a network with an IPv4 and an IPv6 prefix to ATE2 and have it
    advertise these prefixes over its ISIS peering with the DUT. The DUT in turn
    should advertise these prefixes with ATE1

    *   Please use `IPv4 prefix = 100.0.1.0/24` and `IPv6 prefix =
        2001:db8:64:64::/64`

*   Similarly, attach a different network to ATE1 with IPv4 and IPv6 prefixes
    and advertise the same over ISIS with the DUT.

    *   Please use `IPv4 prefix = 100.0.2.0/24` and `IPv6 prefix =
        2001:db8:64:65::/64`

*   On the DUT, enable WECMP loadbalancing for multipath IS-IS routes and set
    the load-balancing-weight to use LAG bandwidth.

    *   /network-instances/network-instance/protocols/protocol/isis/global/config/weighted-ecmp
        set to Enabled

    *   /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/config/load-balancing-weight
        set to Auto

## RT-2.13.1: Equal distribution of traffic

*   Disable one of the member interfaces (`port3`) in `ATE2:LAG1` so both `LAG1`
    and `LAG2` have equal bandwidth (1x100G each).

*   Start flows from IPv4 addresses in `198.18.0.0/32` (512 IPs) to `100.0.1.0/24`

*   Start flows from IPv6 addresses in `2001:db8:99::/128` (512 IPs) to
    `2010:db8:64:64::/64`


### Verification

*   Ensure that the DUT has learnt the routes for prefixes `100.0.1.0/24` and
    `2010:db8:64:64::/64` over ISIS. Following paths:

    *   /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address

*   Ensure that the DUT has learnt routes to the IPv4 and IPv6
    addresses of ATE2. It is expected that these prefixes are reachable via 2
    different Next-Hop addresses corresponding to the `LAG1` and `LAG2`
    interfaces on ATE2.

*   It is expected that the IS-IS instance in DUT will equally distribute the
    traffic received on `DUT:INT` over the LAG bundles corresponding to
    `ATE2:LAG1` and `ATE2:LAG2` when both LAG bundles have the same
    bandwidth available.

    *   Traffic distribution between `DUT:LAG1` and `DUT:LAG2` is expected
        to be ~50% each of the total traffic received on `DUT:INT`.

    *   Check for the following paths

        *   /network-instances/network-instance/protocols/protocol/isis/global/state/weighted-ecmp,
            should be true

        *   /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/state/load-balancing-weight,
            should be auto

        *   /interfaces/interface/state/counters/out-pkts

        *   /interfaces/interface/state/counters/in-pkts

## RT-2.13.2: Unequal distribution of traffic

*   Stop traffic from RT-2.13.1 and re-enable the member interface (`port3`) in
    `ATE2:LAG1` so `LAG1` has 2x100G and `LAG2` has 1x100G.

*   Restart flows from IPv4 addresses in `198.18.0.0/32` (512 IPs) to `100.0.1.0/24`

*   Restart flows from IPv6 addresses in `2001:db8:99::/128` (512 IPs) to
    `2010:db8:64:64::/64`


### Verification

*   It is expected that the IS-IS instance in DUT will unequally distribute the
    traffic received from `ATE1:INT` over the LAG bundles corresponding to
    `ATE2:LAG1` and `ATE2:LAG2`.

    *   Traffic on `DUT:LAG1` is expected to be ~66.7% while traffic on `DUT:LAG2`
        is expected to be ~33.3% of the total traffic received on `DUT:INT`.
        If the traffic is not unequally shared between the DUT LAG
        bundles towards ATE2 then this test is a failure.

    *   Check for the following paths

        *   /interfaces/interface/state/counters/out-pkts

        *   /interfaces/interface/state/counters/in-pkts

### Cleanup

*   Stop all ATE traffic flows and OTG protocols.
*   Restore the disabled member interface (`port3`) in `LAG1` to `UP` state and revert the modified weighted-ECMP configurations so the DUT is returned to its baseline operational state.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Config Paths ##
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/global/config/weighted-ecmp:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/config/load-balancing-weight:
  /network-instances/network-instance/protocols/protocol/isis/global/config/max-ecmp-paths:
    value: 2
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/ip-prefix:
  /routing-policy/defined-sets/prefix-sets/prefix-set/prefixes/prefix/config/masklength-range:
    value: exact
  /routing-policy/policy-definitions/policy-definition/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/config/name:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/prefix-set:
  /routing-policy/policy-definitions/policy-definition/statements/statement/conditions/match-prefix-set/config/match-set-options:
  /routing-policy/policy-definitions/policy-definition/statements/statement/actions/config/policy-result:
    value: ACCEPT_ROUTE

  ## State Paths ##
  /network-instances/network-instance/protocols/protocol/isis/global/state/weighted-ecmp:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/weighted-ecmp/state/load-balancing-weight:
  /interfaces/interface/state/counters/out-pkts:
  /interfaces/interface/state/counters/in-pkts:

rpcs:
  gnmi:
    gNMI.Subscribe:
    gNMI.Set:
```
