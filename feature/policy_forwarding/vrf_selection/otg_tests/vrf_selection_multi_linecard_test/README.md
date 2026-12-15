# RT-3.6: VRF Selection Policy Hardware Programming Across Multiple Linecards

## Summary

On a modular DUT, a VRF selection policy bound to ingress interfaces on several
linecards must be programmed into the forwarding hardware of every one of those
linecards. It must still be programmed after the chassis reboots and after a
single linecard reboots while the rest of the chassis stays up. This test binds
one policy to ingress ports on at least two linecards and checks, per ingress
port, that matched traffic is steered into the VRF:

* at baseline (RT-3.6.1),
* after a chassis cold reboot (RT-3.6.2), and
* after a cold reboot of a single ingress linecard (RT-3.6.3), which covers the
  common failure where the control plane does not re-push the existing policy
  to a late-joining linecard.

## Testbed type

* [`featureprofiles/topologies/atedut_4.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

## Procedure

### Test environment setup

```mermaid
graph LR
A1[ATE ingress1, ingress2] <-->|Ingress, policy bound| D1[DUT ingress1, ingress2]
D3[DUT egress_default] <-->|Egress DEFAULT| A3[ATE egress_default]
D4[DUT egress_vrf] <-->|Egress VRF-1| A4[ATE egress_vrf]
```

* Resolve the parent `LINECARD` of each of port1..port4 (`hardware-port`, then
  `/components/component/state/parent` up to a `LINECARD`). Skip the test unless
  port1..port4 span at least 2 linecards.
* Assign port roles dynamically from the resolved linecards:
  * Select 2 ingress ports (`ingress1`, `ingress2`, both in `DEFAULT`) on **2
    distinct linecards** (for example, `port1` and the first port on a different
    linecard).
  * Assign the remaining 2 ports as the `DEFAULT` egress (`egress_default`) and
    the `VRF-1` egress (`egress_vrf`). In the Canonical OC example below,
    `port1` and `port2` are the ingress ports, `port3` is `egress_default`, and
    `port4` is `egress_vrf`.
* For each port N (1..4): DUT `192.0.2.(4N-3)/30` and `2001:db8:0:N::1/126`, ATE
  `192.0.2.(4N-2)` and `2001:db8:0:N::2`. The egress next hops are the ATE
  addresses of `egress_default` and `egress_vrf` (for example `192.0.2.10` /
  `2001:db8:0:3::2` for `port3` and `192.0.2.14` / `2001:db8:0:4::2` for
  `port4`).
* Create network instance `VRF-1` (`L3VRF`) and assign subinterface 0 of
  `egress_vrf` to it
  (`/network-instances/network-instance[name=VRF-1]/interfaces/interface/config/{interface,subinterface}`).
  Subinterface 0 of `ingress1`, `ingress2`, and `egress_default` stays in
  `DEFAULT`.
* Static routes:
  * `VRF-1`: `198.51.100.0/24` and `2001:db8:100::/48` via the ATE IPv4/IPv6
    addresses of `egress_vrf`.
  * `DEFAULT`: `198.51.100.0/24`, `203.0.113.0/24`, `2001:db8:100::/48`, and
    `2001:db8:200::/48` via the ATE IPv4/IPv6 addresses of `egress_default`.
  * The matched flow destinations (`198.51.100.0/24` and `2001:db8:100::/48`)
    are routed in both instances, so traffic that bypasses the policy is
    delivered to `egress_default` instead of `egress_vrf`.
* Policy `CLUSTER_FACING_POLICY` (`VRF_SELECTION_POLICY`) in `DEFAULT`:
  * rule `10`: IPv4 `source-address 198.18.1.1/32` -> `VRF-1`
  * rule `20`: IPv6 `source-address 2001:db8:10::1/128` -> `VRF-1`
* Bind the policy with `apply-vrf-selection-policy` to subinterface 0 of
  `ingress1` and `ingress2`.
* Devices that do not support IPv4 and IPv6 rules in one
  `VRF_SELECTION_POLICY` (deviation `mixed_af_policy_forwarding_unsupported`)
  configure rule `10` only. On them the `IPV6-MATCH` flows follow the
  `DEFAULT` route and are expected on `egress_default`, rule `20` is not checked
  in state, and the expected totals become 20,000 on `egress_vrf` and 60,000 on
  `egress_default`.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": { "enabled": true, "name": "port1", "type": "iana-if-type:ethernetCsmacd" },
        "name": "port1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": { "index": 0 },
              "index": 0
            }
          ]
        }
      },
      {
        "config": { "enabled": true, "name": "port4", "type": "iana-if-type:ethernetCsmacd" },
        "name": "port4",
        "subinterfaces": {
          "subinterface": [
            {
              "config": { "index": 0 },
              "index": 0
            }
          ]
        }
      }
    ]
  },
  "network-instances": {
    "network-instance": [
      {
        "config": { "name": "VRF-1", "type": "openconfig-network-instance-types:L3VRF" },
        "name": "VRF-1",
        "interfaces": {
          "interface": [
            {
              "config": { "id": "port4.0", "interface": "port4", "subinterface": 0 },
              "id": "port4.0"
            }
          ]
        }
      },
      {
        "config": { "name": "DEFAULT", "type": "openconfig-network-instance-types:DEFAULT_INSTANCE" },
        "name": "DEFAULT",
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "config": { "apply-vrf-selection-policy": "CLUSTER_FACING_POLICY", "interface-id": "port1" },
                "interface-id": "port1",
                "interface-ref": { "config": { "interface": "port1", "subinterface": 0 } }
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "config": { "policy-id": "CLUSTER_FACING_POLICY", "type": "openconfig-policy-forwarding:VRF_SELECTION_POLICY" },
                "policy-id": "CLUSTER_FACING_POLICY",
                "rules": {
                  "rule": [
                    {
                      "action": { "config": { "network-instance": "VRF-1" } },
                      "config": { "sequence-id": 10 },
                      "ipv4": { "config": { "source-address": "198.18.1.1/32" } },
                      "sequence-id": 10
                    },
                    {
                      "action": { "config": { "network-instance": "VRF-1" } },
                      "config": { "sequence-id": 20 },
                      "ipv6": { "config": { "source-address": "2001:db8:10::1/128" } },
                      "sequence-id": 20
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
```

### RT-3.6.1 - Policy programmed on every ingress linecard

* Wait for `apply-vrf-selection-policy == CLUSTER_FACING_POLICY` in state on
  both ingress ports, and for ARP/ND.
* From each ingress port N (selected from port1..port4) send 4 flows of 10,000
  packets of 512 bytes at 1,000 pps: `IPV4-MATCH` (src `198.18.1.1`, dst
  `198.51.100.1`) and `IPV6-MATCH` (src `2001:db8:10::1`, dst
  `2001:db8:100::1`) expected on `egress_vrf`; `IPV4-NOMATCH` (src
  `192.0.2.(4N-2)`, dst `203.0.113.1`) and `IPV6-NOMATCH` (src
  `2001:db8:0:N::2`, dst `2001:db8:200::1`) expected on `egress_default`. Each
  flow's only receiver is its expected egress port.
* All 8 flows (2 ingress ports x 4 flows) are sent concurrently.
* Verify for every flow `Tx == 10,000` and `Rx == Tx`. Verify that ATE
  `egress_default` and `egress_vrf` each received the expected total of 40,000
  packets (2 ingress ports x 2 flows x 10,000), allowing +1% for ARP/ND/LLDP
  packets and -0.1% for ATE port counter undercounting (`[39,960, 40,400]`).
  Loss is checked exactly per flow; because each flow's only receiver is its
  expected egress port, the upper bound of the port totals detects misdelivery.
  A failure names the ingress port and its linecard.

### RT-3.6.2 - Policy programmed after chassis reboot

* Issue a gNOI `System.Reboot` `COLD` for the chassis.
* Wait up to 20 minutes for `/system/state/boot-time` to advance, then up to
  10 minutes for every linecard hosting port1..port4 (ingress and egress) to be
  `ACTIVE`, and up to 10 minutes for all ports to be `UP`.
* Verify that the configuration set with gNMI persisted across the reboot
  without any explicit save operation:
  * the bindings (`apply-vrf-selection-policy == CLUSTER_FACING_POLICY` on both
    ingress ports), and
  * the policy body: rules `10` and `20` are present in state with their
    `source-address` and `network-instance` (`VRF-1`).
  A missing binding or rule is reported as a configuration persistence failure,
  not as a traffic failure.
* Push no DUT configuration and no ATE configuration; only restart ATE protocols
  and wait for ARP/ND. Re-pushing ATE configuration bounces the links, which can
  re-program the policy and hide a linecard that missed it during boot.
* Repeat the traffic checks of RT-3.6.1.

### RT-3.6.3 - Policy re-programmed after a single linecard reboot

* Select one ingress linecard `LC`, preferring one that hosts neither
  `egress_default` nor `egress_vrf` so that the egress ports stay up; if every
  ingress linecard hosts an egress port, use the first ingress linecard.
* Record `/components/component[name=LC]/state/last-reboot-time` and issue a
  gNOI `System.Reboot` `COLD` with `subcomponents = [LC]`.
* Wait up to 5 minutes for `LC` to leave `ACTIVE`, then up to 10 minutes for it
  to return to `ACTIVE` with a `last-reboot-time` greater than the recorded
  value, then up to 10 minutes for every port hosted on `LC` to be `UP`. A `last-reboot-time`
  that has already advanced also counts as `LC` having left `ACTIVE`, in case
  the linecard reboots faster than its `oper-status` transition is streamed.
* Verify the bindings and rules `10` and `20` are present in state as in
  RT-3.6.2.
* Push no DUT configuration and no ATE configuration; only restart ATE protocols
  and wait for ARP/ND.
* Repeat the traffic checks of RT-3.6.1.

### Cleanup

* Remove the configuration added by the test, whether it passes or fails:
  * stop ATE traffic;
  * delete `CLUSTER_FACING_POLICY` and its bindings, the static routes, and
    `VRF-1` (including the `egress_vrf` membership);
  * restore the interface configuration of port1..4 to its pre-test state,
    which removes the IPv4/IPv6 addressing and network-instance membership
    added by the test without deleting interface or subinterface configuration
    that existed before the test.
* Platform hardware-initialization configuration that VRF selection requires
  (for example a TCAM profile) is a baseline prerequisite: it is applied
  idempotently during setup and is not reverted.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/type:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/state/hardware-port:
  /interfaces/interface/state/oper-status:
  /components/component/state/parent:
    platform_type: ["PORT", "INTEGRATED_CIRCUIT"]
  /components/component/state/type:
    platform_type: ["LINECARD"]
  /components/component/state/oper-status:
    platform_type: ["LINECARD"]
  /components/component/state/last-reboot-time:
    platform_type: ["LINECARD"]
  /system/state/boot-time:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/state/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/state/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/state/source-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/state/network-instance:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/interface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/interface-ref/config/subinterface:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/state/apply-vrf-selection-policy:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
      replace: true
      update: true
      delete: true
    gNMI.Subscribe:
      on_change: true
  gnoi:
    system.System.Reboot:
    system.System.Time:
```

## Required DUT platform

* MFF - A modular form factor device with at least 2 `LINECARD` components hosting
  the ingress ports.
