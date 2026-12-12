# DP-2.9: Next-hop policy-tag 1r2c ingress policing scale and cross-core LAG

## Summary

Validate high-scale provisioning and hardware profile sharing for next-hop `policy-tag` 1-rate 2-color (1r2c) ingress policers across `250` logical attachments on a single ingress port × `64` destination labels (`16,000` policers sharing `16` rate/burst profiles on one forwarding pipeline), verify streamed counter accuracy at scale, and validate multi-core LAG rate enforcement.

Builds on the baseline functional scenarios verified in [`DP-2.8`](https://github.com/openconfig/featureprofiles/tree/main/feature/qos/nh_indexed_policer/otg_tests/nh_indexed_policer_test).

## Testbed type

* [`featureprofiles/topologies/atedut_4.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

```text
# DP-2.9.1 (Single-port single-core scale: 250 VLAN subinterfaces on port1):
ATE port1 <---- (port1.100-port1.349 -> VRF_1..VRF_8) ----> DUT port1

# DP-2.9.2 (Multi-core LAG: port1 + port2 bundled in Port-Channel1.500):
ATE port1 <---- (LAG Port-Channel1 / VLAN 500)       ----> DUT port1
ATE port2 <---- (LAG Port-Channel1 / VLAN 500)       ----> DUT port2

# Egress uplinks (both subtests):
DUT port3 <---- (Egress uplink 1: MPLS-in-UDP NHs)  ----> ATE port3
DUT port4 <---- (Egress uplink 2: ECMP uplink)       ----> ATE port4
```

## Procedure

### Test environment setup

* **Topology & Addressing:**
  * For **DP-2.9.1 (Single-port scale & profile deduplication):** Configure `port1` with `250` VLAN subinterfaces (`port1.100`–`port1.349`), assigned across non-default `L3VRF` network instances (`VRF_1`–`VRF_8`), using distinct `/30` subnets carved from RFC 6598 (`100.64.0.0/16`) and `/126` subnets carved from RFC 3849 (`2001:db8:2::/48`), while `policy-forwarding` policies/bindings and `DEFAULT`-scoped gRIBI next-hops reside in `DEFAULT`.
  * For **DP-2.9.2 (Multi-core LAG):** Remove the scaled subinterfaces and bundle DUT `port1` and `port2` (chosen across distinct forwarding cores/pipelines where supported by DUT hardware) into an LACP aggregate interface (`Port-Channel1`) with VLAN subinterface `Port-Channel1.500` in `VRF_1` (`L3VRF`), using `100.64.10.0/30` and `2001:db8:3::/126`, and bundle ATE `port1` + `port2` into the peer LAG.
  * Configure DUT `port3` (`192.0.2.12/30`, `2001:db8:1::c/126`) and `port4` (`192.0.2.16/30`, `2001:db8:1::10/126`) as egress uplinks in `DEFAULT` connected to ATE `port3` (`192.0.2.14`, `2001:db8:1::e`) and ATE `port4` (`192.0.2.18`, `2001:db8:1::12`).
* **gRIBI Next-Hop Labels:**
  * Install `64` MPLS-in-UDP encapsulation gRIBI next-hops (`cluster-01` .. `cluster-64`) in `DEFAULT` resolving over ATE `port3` and `port4`, plus `64` matching IPv4 `/24` (`198.18.0.0/16`) and IPv6 `/48` (`2001:db8:1000::/36`) routes in `VRF_1`–`VRF_8` resolving to those `DEFAULT` next-hops via `gRIBI.Modify`. Start ATE protocols and wait for ARP/ND resolution before sending traffic.

#### Canonical OC

> Note: Pending upstream schema additions (`policer-profiles`/`policers`/`policy-counters` conforming & exceeding counters in PR #1612, and `apply-nh-policer-policy` coexistence) — as well as `next-hop/policy-tag` where `oc` ygot bindings lag `openconfig/public` — are documented in the `TODO` section below and omitted from this baseline JSON block until all bindings land.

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
      },
      {
        "aggregation": {
          "config": {
            "lag-type": "LACP"
          }
        },
        "config": {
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
                "index": 500
              },
              "index": 500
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
                  "policy-id": "nhp-scale-100",
                  "type": "MATCH_ACTION_POLICY"
                },
                "policy-counters": {
                  "policy-counter": [
                    {
                      "config": {
                        "name": "nhp-100-cluster-01"
                      },
                      "name": "nhp-100-cluster-01"
                    }
                  ]
                },
                "policy-id": "nhp-scale-100",
                "rules": {
                  "rule": [
                    {
                      "action": {
                        "config": {
                          "count": "nhp-100-cluster-01"
                        }
                      },
                      "config": {
                        "sequence-id": 10
                      },
                      "ipv4": {
                        "config": {
                          "destination-address": "198.18.0.0/24"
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

#### TODO: https://github.com/openconfig/public/pull/1612 - Scale policer profiles, policer instances, and multi-core LAG semantics

> Note: This test's target behavior for a LAG spanning multiple packet-processing cores is proportional policing, whose aggregate throughput equals `cir`. Platforms that allocate independent per-core token buckets (which the [PR #1612](https://github.com/openconfig/public/pull/1612) policer description permits) require a tracked deviation (`N × cir`).

```json
{
  "openconfig-qos:qos": {
    "policer-profiles": {
      "policer-profile": [
        {
          "name": "scale-prof-1gbps",
          "config": { "name": "scale-prof-1gbps" },
          "one-rate-two-color": {
            "config": {
              "cir": "1000000000",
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
          "name": "nhp-100-cluster-01",
          "config": {
            "name": "nhp-100-cluster-01",
            "policer-profile": "scale-prof-1gbps"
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
          "interfaces": {
            "interface": [
              {
                "interface-id": "Port-Channel1.500",
                "config": {
                  "interface-id": "Port-Channel1.500",
                  "apply-nh-policer-policy": "nhp-lag-500"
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

### DP-2.9.1 - Attachment × destination-label scale (250 × 64 on one port) and profile sharing

1. Configure `250` unique subinterfaces on single ingress port `port1` (`port1.100`–`port1.349`), each bound via `apply-nh-policer-policy` to a per-subinterface `MATCH_ACTION_POLICY` with `64` rules matching `cluster-01` .. `cluster-64` (`16,000` total policer instances and `16,000` `policy-counter` entries on a single forwarding pipeline/core).
2. Map the `16,000` policer instances across a shared set of `16` distinct `1r2c` `policer-profile` rate/burst templates (`0.5 Gbps` to `8 Gbps`, `bc = 1000000`) so identical `{cir, bc}` values share hardware rate-profile capacity.
3. Verify `gNMI.Set` acceptance (and `gRIBI.Modify` AFT status) and confirm via `gNMI.Get` that all `250` policies, `16,000` rules/policers, and `64` AFT `state/policy-tag` entries are committed without error. Subscribe (`SAMPLE`, 10s interval) to `/components/component/integrated-circuit/utilization/resources/resource/state/{name,used,free,max-limit,high-watermark}` (`INTEGRATED_CIRCUIT`) before and after programming to confirm hardware policer/counter resource usage increases as expected and stays within `max-limit`.
4. Send sampled concurrent fixed `1500`-byte dual-stack IPv4 and IPv6 flows across a representative subset of `(port1.k, cluster-m)` pairs (covering low/mid/high attachments `port1.100`, `port1.225`, `port1.349` and labels `cluster-01`, `cluster-32`, `cluster-64`) at `2×` each pair's configured `cir`, measured over a 30s steady-state window. Keep total offered load below 80% of `port1` line rate, running sampled pairs in batches if needed.
5. **Validation criteria:**
   * **Pass:** All `250 × 64` rules commit cleanly on one ingress port with zero gNMI errors; integrated-circuit resource utilization (`used <= max-limit`, `free` consistent) stays healthy with no exhaustion; each sampled `(port1.k, cluster-m)` flow is metered at its configured `cir` (±1%), and corresponding `conforming-{pkts,bytes}` and `exceeding-{pkts,bytes}` telemetry leaves increment accurately without counter loss.
   * **Fail:** Config push fails below `250 × 64` scale, hardware resource exhaustion occurs (`used` hits `max-limit` or allocation fails), shared rate profiles mis-apply rates across policers, or sampled flows deviate from configured `cir` by >1%.

### DP-2.9.2 - Multi-core LAG policing behavior (with and without proportional policing)

1. Bind `Port-Channel1.500` (with member links `port1` and `port2` spanning `N = 2` distinct ASIC packet-processing cores when supported on the DUT; or two links on the same core as control) to `nhp-lag-500` with `cluster-01` set to `cir = 2 Gbps`, `bc = 1000000`.
2. Configure ATE `Port-Channel1` to hash balanced fixed `1500`-byte dual-stack IPv4/IPv6 flows evenly across both LAG members (`5-tuple` entropy, offered total `6.0 Gbps` = `3.0 Gbps` per member link) over a 30s steady-state window.
3. Record ATE `port3` aggregate Rx rate and DUT `nhp-500-cluster-01` `conforming-*` / `exceeding-*` counters.
4. **Validation criteria:**
   * **Pass (North-star / Proportional policing):** Aggregate egress throughput across the LAG holds at **`1 × cir = 2.0 Gbps` (±2%)** even when member links span `N` independent forwarding cores, and `policy-counter` telemetry (`conforming-*` + `exceeding-*`) reflects the aggregate offered traffic (`6.0 Gbps`).
   * **Pass (Deviation — Per-core non-proportional policing):** If the DUT software release does not yet support cross-core proportional policing and enables an explicit deviation in test metadata, each spanned forwarding core independently enforces `cir`: expect `N × cir` (±2%), where `N` is the number of cores the LAG members span per the testbed binding (`N = 2` → `4.0 Gbps`; same-core control `N = 1` → `2.0 Gbps`), and `policy-counter` telemetry equals the sum across active member cores.
   * **Fail:** Throughput drops below `cir`, exceeds `1 × cir` without an active per-core non-proportional deviation (or exceeds `N × cir` with the deviation), or `policy-counter` telemetry drops/miscounts offered packets and bytes.

### DP-2.9.3 - Cleanup and resource reclamation

1. Remove `apply-nh-policer-policy` bindings and delete the `250` subinterfaces (`port1.100`–`port1.349`), `Port-Channel1.500`, `MATCH_ACTION_POLICY` policies, `policer` instances, `policer-profile` templates, and `64` AFT `policy-tag` entries so the DUT is restored to its baseline operational state.
2. **Validation criteria:**
   * **Pass:** `gNMI.Get` confirms zero leftover `nhp-*` policies, policers, or test subinterfaces, modified ports/LAG interfaces return to baseline state, and integrated-circuit resource utilization (`used`) returns to baseline.
   * **Fail:** Stale policer/policy/subinterface state remains on the DUT or integrated-circuit hardware resources fail to reclaim after deletion.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # Interface, LAG & subinterface configuration
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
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
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:

  # AFT next-hop policy-tag & rule match (merged in openconfig/public via PR #1590 & PR #1592)
  /network-instances/network-instance/afts/next-hops/next-hop/state/policy-tag:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/next-hop/config/policy-tag:

  # Hardware resource utilization
  /components/component/integrated-circuit/utilization/resources/resource/state/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/used:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/free:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/max-limit:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/high-watermark:
    platform_type: ["INTEGRATED_CIRCUIT"]

  # TODO: Finalize PR #1612 (https://github.com/openconfig/public/pull/1612) to add policer-profiles (with one-rate-two-color), policers, action/policer, per-core bucket scope, and color counters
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

  # TODO: https://github.com/openconfig/public/pull/TBD - Allow concurrent apply-nh-policer-policy alongside apply-forwarding-policy on an interface (placeholder PR)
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
    gRIBI.Modify:
```

## Required DUT platform

* FFF - fixed form factor
* MFF - modular form factor
