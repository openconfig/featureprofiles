# DP-2.8: Next-hop policy-tag 1r2c ingress policing and counter telemetry

## Summary

Validate ingress 1-rate 2-color (1r2c) traffic policing indexed by the combination of ingress subinterface and destination next-hop `policy-tag` (`MATCH_ACTION_POLICY`), using OpenConfig QoS policer profiles, policer instances, and persistent policy counters across both IPv4 and IPv6 traffic flows. It also covers coexistence with an existing traffic policy and workload mobility: a prefix moving to another cluster's next-hop group, and a next hop replaced by a new one with a different tag.

**Relationship to existing tests:** [`DP-2.2`](https://github.com/openconfig/featureprofiles/tree/main/feature/qos/ingress_policer/otg_tests/ingress_police_nhg) (`ingress_police_nhg`) is the closest existing test in `featureprofiles`, but it models policing with legacy `/qos/classifiers/.../next-hop-group` and `/qos/scheduler-policies` (with an open `TODO` to migrate to policy forwarding). This feature requires a new test because rate enforcement is bound through policy-forwarding `MATCH_ACTION_POLICY`, matches on gRIBI AFT `next-hop/policy-tag` via `/qos/policer-profiles` and `/qos/policers`, supports concurrent coexistence with an existing `apply-forwarding-policy`, and streams color-specific `policy-counter` telemetry.

## Testbed type

* [`featureprofiles/topologies/atedut_4.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

```text
ATE port1 <---- (dut_subif_1, dut_subif_2: VLAN 100, 101) ----> DUT port1
ATE port2 <---- (dut_subif_3: VLAN 200)                      ----> DUT port2
DUT port3 <---- (egress link to cluster-a / cluster-unpoliced) -> ATE port3
DUT port4 <---- (egress link to cluster-b / cluster-c)         -> ATE port4
```

## Procedure

### Test environment setup

* **DUT and ATE interface configuration:**
  * Configure DUT `port1` with IEEE 802.1Q VLAN subinterfaces `port1.100` (attachment `100`) and `port1.101` (attachment `101`), and DUT `port2` with VLAN subinterface `port2.200` (attachment `200`).
  * Assign ingress subinterfaces to non-default `L3VRF` network instances: `port1.100` and `port2.200` in `VRF_1` (`L3VRF`), and `port1.101` in `VRF_2` (`L3VRF`), while `policy-forwarding` policies/bindings and gRIBI AFT next-hops live in `DEFAULT`.
  * Configure DUT `port3` and `port4` as IPv4/IPv6 uplink interfaces in the `DEFAULT` network instance connected to ATE `port3` and `port4`.
  * Assign a distinct RFC 5737 IPv4 `/30` and RFC 3849 IPv6 `/126` per link (DUT lower IP, ATE higher IP) and verify interface `oper-status` is `UP`:
    * `port1.100` (`VRF_1`): `192.0.2.0/30` (`DUT .1`, `ATE .2`) and `2001:db8:1::/126` (`DUT ::1`, `ATE ::2`)
    * `port1.101` (`VRF_2`): `192.0.2.4/30` (`DUT .5`, `ATE .6`) and `2001:db8:1::4/126` (`DUT ::5`, `ATE ::6`)
    * `port2.200` (`VRF_1`): `192.0.2.8/30` (`DUT .9`, `ATE .10`) and `2001:db8:1::8/126` (`DUT ::9`, `ATE ::a`)
    * `port3` (`DEFAULT`): `192.0.2.12/30` (`DUT .13`, `ATE .14`) and `2001:db8:1::c/126` (`DUT ::d`, `ATE ::e`)
    * `port4` (`DEFAULT`): `192.0.2.16/30` (`DUT .17`, `ATE .18`) and `2001:db8:1::10/126` (`DUT ::11`, `ATE ::12`)
* **ATE neighbor & MPLS-in-UDP gRIBI baseline (following `TE-18.1` / `DP-2.2` encap pattern):**
  * Start ATE protocols and wait for ARP (IPv4) and ND (IPv6) neighbor resolution across all links before starting any traffic flow.
  * Install gRIBI underlay IPv6 next-hops in `DEFAULT` via ATE `port3` (`2001:db8:1::e`) and ATE `port4` (`2001:db8:1::12`) reaching tunnel destination endpoints (`2001:db8:10::10/128`, `2001:db8:10::11/128`, `2001:db8:10::12/128`, `2001:db8:10::13/128` via `port3`; `2001:db8:20::10/128`, `2001:db8:20::12/128` via `port4`), so a single MPLS-in-UDP encap next-hop can carry both IPv4 and IPv6 inner packets:
    * `2001:db8:100::/48` and `198.51.100.0/24` (installed in `VRF_1` & `VRF_2`) -> NHG `101` (`DEFAULT`) -> **2 ECMP encap Next-Hops** `{NH 1001a (MPLS label 1001, outer dst 2001:db8:10::10, egress port3), NH 1001b (MPLS label 1002, outer dst 2001:db8:10::11, egress port3)}`, **both tagged `policy-tag: "cluster-a"`** (verifies policing keys on `policy-tag`, not per next-hop).
    * `2001:db8:200::/48` and `203.0.113.0/24` (installed in `VRF_1` & `VRF_2`) -> NHG `102` (`DEFAULT`) -> Next-Hop `1002` (MPLS-in-UDP, outer dst `2001:db8:20::10`, egress `port4`, `policy-tag: "cluster-b"`).
    * `2001:db8:300::/48` and `198.18.1.0/24` (installed in `VRF_1`) -> NHG `103` (`DEFAULT`) -> Next-Hop `1003` (MPLS-in-UDP, outer dst `2001:db8:10::12`, egress `port3`, `policy-tag: "cluster-unpoliced"`).
    * `2001:db8:400::/48` and `198.18.2.0/24` (installed in `VRF_1`) -> NHG `104` (`DEFAULT`) -> Next-Hop `1004` (MPLS-in-UDP, outer dst `2001:db8:20::12`, egress `port4`, `policy-tag: "cluster-c"`).
    * `2001:db8:500::/48` and `198.18.3.0/24` (installed in `VRF_1`) -> NHG `105` (`DEFAULT`) -> Next-Hop `1005` (MPLS-in-UDP, outer dst `2001:db8:10::13`, egress `port3`, **no `policy-tag`**).
* **Rate measurement:** Compute every `Gbps` throughput check from ATE Rx frames per second × the `1500`-byte ingress frame size × 8. Egress packets carry an extra MPLS-in-UDP header (outer IPv6 + UDP + MPLS label), so raw egress bit rates read about 3% high and are not used for the ±1% checks.

#### Canonical OC

> Note: Pending upstream schema additions (`policer-profiles`/`policers`/`policy-counters` conforming & exceeding counters in PR #1629, and `apply-nh-policer-policy` coexistence in PR #1630) — as well as `next-hop/policy-tag` where `oc` ygot bindings lag `openconfig/public` — are documented in the `TODO` section below and omitted from this baseline JSON block until all bindings land.

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "enabled": true,
          "name": "port1"
        },
        "name": "port1",
        "subinterfaces": {
          "subinterface": [
            {
              "config": {
                "enabled": true,
                "index": 100
              },
              "index": 100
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
          "type": "DEFAULT_INSTANCE"
        },
        "name": "DEFAULT",
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "config": {
                  "apply-forwarding-policy": "prefix-traffic-policy-100",
                  "interface-id": "port1.100"
                },
                "interface-id": "port1.100"
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "config": {
                  "policy-id": "prefix-traffic-policy-100",
                  "type": "MATCH_ACTION_POLICY"
                },
                "policy-counters": {
                  "policy-counter": [
                    {
                      "config": {
                        "name": "tp-100-prefix-counter"
                      },
                      "name": "tp-100-prefix-counter"
                    }
                  ]
                },
                "policy-id": "prefix-traffic-policy-100",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "count": "tp-100-prefix-counter"
                        }
                      },
                      "config": {
                        "sequence-id": 10
                      },
                      "ipv4": {
                        "config": {
                          "destination-address": "198.51.100.0/24"
                        }
                      },
                      "sequence-id": 10
                    }
                  ]
                }
              }
            ]
          }
        }
      },
      {
        "config": {
          "name": "VRF_1",
          "type": "openconfig-network-instance-types:L3VRF"
        },
        "interfaces": {
          "interface": [
            {
              "config": {
                "id": "port1.100",
                "interface": "port1",
                "subinterface": 100
              },
              "id": "port1.100"
            }
          ]
        },
        "name": "VRF_1"
      }
    ]
  }
}
```

#### TODO: https://github.com/openconfig/public/pull/1629 - Proposed QoS policer profiles, policer instances, and policy counters

Target configuration incorporating [PR #1590](https://github.com/openconfig/public/pull/1590), [PR #1592](https://github.com/openconfig/public/pull/1592), [PR #1629](https://github.com/openconfig/public/pull/1629) (with `one-rate-two-color`, using `bc = 1000000` bytes so burst credit does not skew steady-state ±1% checks), and per-interface `apply-nh-policer-policy` coexistence ([PR #1630](https://github.com/openconfig/public/pull/1630)):

```json
{
  "openconfig-qos:qos": {
    "policer-profiles": {
      "policer-profile": [
        {
          "name": "100-cluster-a",
          "config": { "name": "100-cluster-a" },
          "one-rate-two-color": {
            "config": {
              "cir": "1000000000",
              "bc": 1000000
            },
            "exceed-action": {
              "config": { "drop": true }
            }
          }
        },
        {
          "name": "100-cluster-b",
          "config": { "name": "100-cluster-b" },
          "one-rate-two-color": {
            "config": {
              "cir": "2000000000",
              "bc": 1000000
            },
            "exceed-action": {
              "config": { "drop": true }
            }
          }
        }
      ]
    },
    "policers": {
      "policer": [
        {
          "name": "nhp-100-cluster-a",
          "config": {
            "name": "nhp-100-cluster-a",
            "policer-profile": "100-cluster-a"
          }
        },
        {
          "name": "nhp-100-cluster-b",
          "config": {
            "name": "nhp-100-cluster-b",
            "policer-profile": "100-cluster-b"
          }
        }
      ]
    }
  },
  "openconfig-network-instance:network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "policy-forwarding": {
          "policies": {
            "policy": [
              {
                "policy-id": "nhp-100",
                "config": {
                  "policy-id": "nhp-100",
                  "type": "MATCH_ACTION_POLICY"
                },
                "policy-counters": {
                  "policy-counter": [
                    {
                      "name": "nhp-100-cluster-a",
                      "config": { "name": "nhp-100-cluster-a" }
                    },
                    {
                      "name": "nhp-100-cluster-b",
                      "config": { "name": "nhp-100-cluster-b" }
                    }
                  ]
                },
                "rules": {
                  "rule": [
                    {
                      "sequence-id": 10,
                      "config": { "sequence-id": 10 },
                      "next-hop": {
                        "config": { "policy-tag": "cluster-a" }
                      },
                      "action": {
                        "config": {
                          "policer": "nhp-100-cluster-a",
                          "count": "nhp-100-cluster-a"
                        }
                      }
                    },
                    {
                      "sequence-id": 20,
                      "config": { "sequence-id": 20 },
                      "next-hop": {
                        "config": { "policy-tag": "cluster-b" }
                      },
                      "action": {
                        "config": {
                          "policer": "nhp-100-cluster-b",
                          "count": "nhp-100-cluster-b"
                        }
                      }
                    }
                  ]
                }
              }
            ]
          },
          "interfaces": {
            "interface": [
              {
                "interface-id": "port1.100",
                "config": {
                  "interface-id": "port1.100",
                  "apply-nh-policer-policy": "nhp-100"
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

### DP-2.8.1 - Next-hop policy-tag programming and per-label 1r2c policing (IPv4 and IPv6)

1. Program the gRIBI AFT next-hop entries with their `policy-tag` strings via `gRIBI.Modify` as specified in Test environment setup.
2. Push the QoS `policer-profile`, `policer`, and `MATCH_ACTION_POLICY` (`nhp-100`) configuration on `port1.100` (`cluster-a` at `cir = 1 Gbps`, `cluster-b` at `cir = 2 Gbps`) via `gNMI.Set` (`replace`).
3. Confirm through `gRIBI.Get` and a gNMI `Subscribe` (`ON_CHANGE`) to `/network-instances/network-instance[name="DEFAULT"]/afts/next-hops/next-hop/state/policy-tag` that all tagged next-hops (`1001a`, `1001b`, `1002`, `1003`, `1004`) report their expected tag strings.
4. From ATE `port1` (VLAN `100`, landing on `port1.100` in `VRF_1`), transmit simultaneous fixed `1500`-byte frame IPv4 and IPv6 UDP flows with varied 5-tuples (hashing across ECMP next-hops `1001a` and `1001b` toward `cluster-a`; ATE `port3` tracks Rx per next hop by outer IPv6 destination `2001:db8:10::10` / `2001:db8:10::11` or MPLS label `1001` / `1002`) and measure over a steady-state 30s window after initial ramp:
   * **Sub-rate phase:** 0.4 Gbps IPv4 + 0.4 Gbps IPv6 toward `cluster-a` (`0.8 Gbps` total < `1 Gbps` CIR); 0.75 Gbps IPv4 + 0.75 Gbps IPv6 toward `cluster-b` (`1.5 Gbps` total < `2 Gbps` CIR).
   * **Oversubscribed phase:** 1.0 Gbps IPv4 + 1.0 Gbps IPv6 toward `cluster-a` (`2.0 Gbps` total > `1 Gbps` CIR, split across both ECMP next-hops `1001a`/`1001b`); 1.5 Gbps IPv4 + 1.5 Gbps IPv6 toward `cluster-b` (`3.0 Gbps` total > `2 Gbps` CIR).
5. **Validation criteria:**
   * **Pass:** In the sub-rate phase, ATE `port3` and `port4` observe 0% packet loss for both IPv4 and IPv6, and `exceeding-pkts` / `exceeding-bytes` remain `0` while `conforming-pkts` / `conforming-bytes` match offered traffic. In the oversubscribed phase, `port3` receives `1.0 Gbps` (±1%) aggregate across both ECMP next-hops `1001a` and `1001b` for `cluster-a`, with each next hop carrying 40–60% of that traffic, `port4` receives `2.0 Gbps` (±1%) total for `cluster-b`, and `policy-counter` `conforming-*` + `exceeding-*`, streamed through a gNMI `Subscribe` (`SAMPLE`, 10s interval) that delivers an update every interval, equal offered packets/bytes within 1%.
   * **Fail:** Either label deviates from configured `cir` by >1%, the two ECMP next-hops for `cluster-a` are policed independently (`2 × cir`) instead of sharing one `policy-tag` token bucket, either ECMP next-hop carries less than 40% of `cluster-a` traffic, IPv4 and IPv6 traffic fail to share one bucket per `<interface, label>`, or AFT `state/policy-tag` is missing.

### DP-2.8.2 - Untagged and unmatched-policy-tag next-hop forwarding

1. Keep `nhp-100` bound to `port1.100` (no rule matching `"cluster-unpoliced"`, and no rule for untagged `NH 1005`).
2. From ATE `port1` (VLAN `100`, `VRF_1`), simultaneously transmit fixed `1500`-byte IPv4/IPv6 flows toward NHG `103` (`policy-tag: "cluster-unpoliced"`, `1.0 Gbps`) and NHG `105` (untagged `NH 1005`, `1.0 Gbps`) while continuing oversubscribed traffic toward `cluster-a` (`1 Gbps` CIR).
3. **Validation criteria:**
   * **Pass:** Both `cluster-unpoliced` (unused `policy-tag`) and `NH 1005` (untagged) IPv4 and IPv6 flows experience 0% packet loss at ATE `port3`, while `cluster-a` continues enforcing at `1.0 Gbps` (±1%).
   * **Fail:** Unpoliced or untagged traffic is dropped or rate-limited, or interferes with existing policed labels.

### DP-2.8.3 - Per-interface isolation across subinterfaces and VRFs sharing the same next hops

1. Keep gRIBI NHGs `101` (`cluster-a`) and `102` (`cluster-b`) in the `DEFAULT` network instance.
2. Bind separate `MATCH_ACTION_POLICY` instances to `port1.100` (`nhp-100`, `cluster-a = 1 Gbps`, attached in `VRF_1`), `port2.200` (`nhp-200`, `cluster-a = 3 Gbps`, attached in `VRF_1`), and `port1.101` (`nhp-101`, `cluster-a = 0.5 Gbps`, attached in `VRF_2`).
3. Simultaneously send `2.0 Gbps` (dual-stack IPv4 + IPv6) on `port1.100`, `4.0 Gbps` on `port2.200`, and `1.0 Gbps` on `port1.101` toward `cluster-a`.
4. **Validation criteria:**
   * **Pass:** `port3` egress rate matches `1.0 Gbps + 3.0 Gbps + 0.5 Gbps = 4.5 Gbps` (±1%), and stopping traffic on `port1.100` causes `port2.200` (`3 Gbps`) and `port1.101` (`0.5 Gbps`) to continue undisturbed with independent `policy-counter` increments.
   * **Fail:** Traffic on one subinterface or VRF shares token buckets or counters with another subinterface pointing to the same next-hop `policy-tag`.

### DP-2.8.4 - Hitless mid-traffic rate update and persistent counter stability across rule churn

1. Configure `100-cluster-c` (`cir = 1 Gbps`, `bc = 1000000`), `nhp-100-cluster-c`, and policy-counter `nhp-100-cluster-c`. With `1.5 Gbps` steady fixed `1500`-byte dual-stack traffic running on `port1.100` to `cluster-a` (`cir = 1 Gbps`) and `1.0 Gbps` to `cluster-b` (`cir = 2 Gbps`), record initial `conforming-*` and `exceeding-*` counter baselines for `nhp-100-cluster-a` and `nhp-100-cluster-b`.
2. Perform a `gNMI.Set` update that:
   * Changes `100-cluster-a` `one-rate-two-color/config/cir` from `1000000000` (1 Gbps) to `2000000000` (2 Gbps).
   * Inserts rule sequence `5` (`policy-tag: "cluster-c"`, `policer: "nhp-100-cluster-c"`, `count: "nhp-100-cluster-c"`), re-ordering/updating the rule list without removing `cluster-a` or `cluster-b`.
3. Also start `1.5 Gbps` dual-stack traffic toward `cluster-c` (`198.18.2.1` / `2001:db8:400::1`) over a steady-state 30s window.
4. **Validation criteria:**
   * **Pass:** `cluster-b` traffic (`1.0 Gbps`) experiences **0 packet loss** during the update; `cluster-a` Rx throughput transitions cleanly from `1.0 Gbps` to `1.5 Gbps` (0% loss after convergence); `cluster-c` holds at `1.0 Gbps` (±1%); `nhp-100-cluster-a` and `nhp-100-cluster-b` counters remain monotonic without reset across the rule addition.
   * **Fail:** Any packet loss on `cluster-b`, counter reset on `nhp-100-cluster-b`, or failure of `cluster-a` / `cluster-c` to enforce their updated `cir`.

### DP-2.8.5 - Concurrent coexistence with `apply-forwarding-policy` (`MATCH_ACTION_POLICY`)

1. Configure a standard `MATCH_ACTION_POLICY` (`prefix-traffic-policy-100`) matching destination prefix `198.51.100.0/24` / `2001:db8:100::/48` with a `3 Gbps` policer (`tp-100-prefix-policer`, `bc = 1000000`, counter `tp-100-prefix-counter`) and bind it on `port1.100` via `apply-forwarding-policy` alongside `apply-nh-policer-policy: "nhp-100"` (`cluster-a` set to `1 Gbps`).
2. Send `2.0 Gbps` fixed `1500`-byte dual-stack IPv4+IPv6 traffic toward `cluster-a` (`198.51.100.1` / `2001:db8:100::1`) — below the `3 Gbps` prefix policy and above the `1 Gbps` NH policer — over a 30s steady-state window.
3. Reverse the rates (`prefix-traffic-policy-100` set to `0.5 Gbps`, `nhp-100` `cluster-a` set to `2.0 Gbps`) and send `1.5 Gbps` — above the `0.5 Gbps` prefix policy and below the `2.0 Gbps` NH policer.
4. Change `prefix-traffic-policy-100`'s rule to count only (remove its policer and keep `count: "tp-100-prefix-counter"`), and send `3.0 Gbps` toward `cluster-a`.
5. **Validation criteria:**
   * **Pass:** In steps 2 and 3, the stricter (lower) policy governs ATE `port3` Rx throughput (`1.0 Gbps` ±1% in step 2; `0.5 Gbps` ±1% in step 3), and **both** `tp-100-prefix-counter` and `nhp-100-cluster-a` record final post-drop color (`conforming-*` + `exceeding-*` matches offered traffic). Both counters record each packet's final color: a packet dropped by either policer counts as exceeding on both. In step 3, both counters show about `0.5 Gbps` conforming and `1.0 Gbps` exceeding. In step 4, `nhp-100-cluster-a` still holds `port3` Rx at `2.0 Gbps` (±1%), and `tp-100-prefix-counter` `packets` / `bytes` still increment for the matched traffic.
   * **Fail:** One policy overwrites or bypasses the other, order sensitivity causes the looser rate to prevail, exceeding counters fail to reflect drops enforced by the stricter policer, or the count-only rule stops counting while the next-hop policer is active.
   * **TODO:** add a check with traffic above both policers' rates once the expected output for that case is agreed (exactly the lower rate, or possibly less).

### DP-2.8.6 - Rule removal and policy cleanup

1. Remove the `cluster-a` rule from `nhp-100` (`gNMI.Set` replace) while transmitting `3.0 Gbps` dual-stack traffic to `cluster-a` and `3.0 Gbps` to `cluster-b` (with `apply-forwarding-policy` unbound).
2. Confirm `cluster-a` passes unpoliced (`3.0 Gbps`, 0% loss) while `cluster-b` remains policed (`2.0 Gbps`).
3. Remove `apply-nh-policer-policy` and delete `nhp-100` policies, policers, and policer profiles.
4. **Validation criteria:**
   * **Pass:** All traffic passes unpoliced after policy cleanup, and DUT gNMI config state reflects removal cleanly with no residual rate limits.
   * **Fail:** Residual rate-limiting persists after rule or policy deletion.

### DP-2.8.7 - Workload mobility: prefix moves to another cluster

1. Re-apply the DP-2.8.1 baseline: `nhp-100` bound to `port1.100` via `apply-nh-policer-policy` (`cluster-a` at `cir = 1 Gbps`, `cluster-b` at `cir = 2 Gbps`, `bc = 1000000`), with no `apply-forwarding-policy`.
2. Send `3.0 Gbps` dual-stack traffic from ATE `port1` (VLAN `100`) toward `198.51.100.1` / `2001:db8:100::1` (NHG `101`, `cluster-a`, egress `port3`).
3. With traffic running, use `gRIBI.Modify` to `REPLACE` the `VRF_1` entries `198.51.100.0/24` and `2001:db8:100::/48` so they point at NHG `102` (`cluster-b`, egress `port4`). Make no gNMI change.
4. After the rate settles, measure over a 30s steady-state window. Then `REPLACE` both entries back to NHG `101` and measure again.
5. Install `198.18.4.0/24` and `2001:db8:600::/48` in `VRF_1` pointing at NHG `101`, and send `1.0 Gbps` to each of the two `cluster-a` prefixes (`2.0 Gbps` total).
6. **Validation criteria:**
   * **Pass:** Before the move, `port3` receives `1.0 Gbps` (±1%). After the move, `port4` receives `2.0 Gbps` (±1%), `nhp-100-cluster-b` counters increase and `nhp-100-cluster-a` counters stop increasing. After moving back, `port3` returns to `1.0 Gbps` (±1%). In step 5, both prefixes share the single `cluster-a` bucket: combined `port3` Rx is `1.0 Gbps` (±1%). No counter resets at any point.
   * **Fail:** Policing stays with the old cluster after the move, the moved traffic is unpoliced in steady state, the two `cluster-a` prefixes are policed separately (`2 × cir`), or a counter resets.

### DP-2.8.8 - Next hop replaced with a new tag

Next hops are immutable: a next hop's tag is never changed in place. To move a next hop to another cluster, the controller deletes it and creates a new next hop, which may have the same destination but a different tag. This subtest models that sequence.

1. Re-apply the DP-2.8.1 baseline (`cluster-a` at `cir = 1 Gbps`, `cluster-b` at `cir = 2 Gbps` on `port1.100`).
2. Send `0.5 Gbps` dual-stack traffic toward `198.51.100.1` / `2001:db8:100::1` (NHG `101`, `cluster-a`, egress `port3`) and `3.0 Gbps` toward `203.0.113.1` / `2001:db8:200::1` (NHG `102`, `cluster-b`, egress `port4`).
3. With traffic running, use `gRIBI.Modify` to add next hop `1006` with the same MPLS-in-UDP encapsulation, outer destination (`2001:db8:20::10`) and egress (`port4`) as next hop `1002` but `policy-tag: "cluster-a"`, then `REPLACE` NHG `102` to reference next hop `1006`, then delete next hop `1002`.
4. After the rate settles, measure over a 30s steady-state window.
5. **Validation criteria:**
   * **Pass:** Before the change, `port4` receives `2.0 Gbps` (±1%). After it, NHG `102` traffic is policed by the `cluster-a` bucket: combined `cluster-a` Rx across `port3` and `port4` is `1.0 Gbps` (±1%), `nhp-100-cluster-a` counters increase and `nhp-100-cluster-b` counters stop increasing. AFT telemetry and `gRIBI.Get` show next hop `1006` with `policy-tag` `cluster-a` and no next hop `1002`.
   * **Fail:** Traffic through the new next hop is still policed by `cluster-b` or is unpoliced in steady state, the AFT still shows next hop `1002`, or a counter resets.

### DP-2.8.9 - Cleanup

1. Remove the remaining `apply-nh-policer-policy` bindings (`port1.100`, `port2.200`, `port1.101`), then delete the `nhp-100`, `nhp-200` and `nhp-101` policies (`nhp-200` and `nhp-101` come from DP-2.8.3), `prefix-traffic-policy-100`, and every remaining policer, policer profile and policy counter created by this test (including `tp-100-prefix-policer`).
2. Delete the gRIBI entries, then remove the test subinterfaces, interface addresses and `VRF_1`/`VRF_2` network instances so the DUT is restored to its baseline operational state.
3. **Validation criteria:**
   * **Pass:** `gNMI.Get` shows none of the test's policies, policers, policer profiles, policy counters, interface bindings, subinterfaces, VRFs or gRIBI entries remain.
   * **Fail:** Any test state remains on the DUT.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # Interface & subinterface configuration
  /interfaces/interface/config/name:
  /interfaces/interface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/vlan/match/single-tagged/config/vlan-id:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/state/oper-status:

  # Policy-forwarding base & counters (merged in openconfig/public)
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/count:
  /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/config/name:
  /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/packets:
  /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/bytes:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/destination-address:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/destination-address:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-forwarding-policy:

  # AFT next-hop policy-tag (merged in openconfig/public via PR #1590)
  /network-instances/network-instance/afts/next-hops/next-hop/state/policy-tag:
  # TODO: https://github.com/openconfig/public/pull/1592 - uncomment once the rule match on next-hop policy-tag is in the OpenConfig models used to validate this README
  # /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/next-hop/config/policy-tag:

  # TODO: Finalize PR #1629 (https://github.com/openconfig/public/pull/1629) to add policer-profiles (with one-rate-two-color), policers, action/policer, and color counters
  # /qos/policer-profiles/policer-profile/config/name:
  # /qos/policer-profiles/policer-profile/one-rate-two-color/config/cir:
  # /qos/policer-profiles/policer-profile/one-rate-two-color/config/bc:
  # /qos/policer-profiles/policer-profile/one-rate-two-color/exceed-action/config/drop:
  # /qos/policers/policer/config/name:
  # /qos/policers/policer/config/policer-profile:
  # /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/policer:
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/conforming-pkts:
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/conforming-bytes:
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/exceeding-pkts:
  # /network-instances/network-instance/policy-forwarding/policies/policy/policy-counters/policy-counter/state/counters/exceeding-bytes:

  # TODO: https://github.com/openconfig/public/pull/1630 - Allow concurrent apply-nh-policer-policy alongside apply-forwarding-policy on an interface
  # /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-nh-policer-policy:

rpcs:
  gnmi:
    gNMI.Set:
      replace: true
      update: true
      delete: true
    gNMI.Get:
    gNMI.Subscribe:
      on_change: true
      sample: true
  gribi:
    gRIBI.Get:
    gRIBI.Modify:
```

## Required DUT platform

* FFF - fixed form factor
* MFF - modular form factor
