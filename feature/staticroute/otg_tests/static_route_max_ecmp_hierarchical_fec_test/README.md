# RT-1.112: Static Route Maximum ECMP with Hierarchical FEC Resolution

## Summary

Validate that a static route configured with more than 128 equal-cost next-hops is fully programmed in the FIB when hierarchical FEC/FIB resolution is enabled on the DUT. This test validates that the AFT next-hop-group contains every configured next-hop (not capped at 128), that traffic is load-balanced across all next-hops over both routed subinterfaces and LAG subinterfaces, and that the AFT and forwarding plane are updated correctly when the ECMP width is increased past, and reduced back to, 128 next-hops.

## Testbed type

* `featureprofiles/topologies/atedut_4.testbed`

## Procedure

### Topology

```text
+----------------------------------------+       +--------------------------------------+
|                  DUT                   |       |                 ATE                  |
|                                        |       |                                      |
|  Hierarchical FEC enabled              |       |                                      |
|  203.0.113.1/32, 2001:db8:203::1/128   |       |                                      |
|  -> 256 ECMP next-hops                 |       |                                      |
|                                        |       |                                      |
|  <DUT_PORT1> (traffic ingress)         |       |  <ATE_PORT1> (traffic source)        |
|  192.0.2.1/30, 2001:db8::1/126---------+-------+- 192.0.2.2/30, 2001:db8::2/126       |
|                                        |       |                                      |
|  <DUT_PORT2> (ECMP egress,             |       |  <ATE_PORT2> (256 emulated           |
|   LAG1 member in RT-1.112.3)           |       |   next-hops, one per VLAN)           |
|  256 subinterfaces, VLAN 101-356       |       |  VLAN 101-356                        |
|  100.64.0.0/22 (.1 per /30)            |       |  100.64.0.0/22 (.2 per /30)          |
|  2001:db8:100:<i>::1/64----------------+-------+- 2001:db8:100:<i>::2/64              |
|                                        |       |                                      |
|  <DUT_PORT3> (LAG1 member,             |       |  <ATE_PORT3> (LAG1 member,           |
|   RT-1.112.3 only)---------------------+-------+- RT-1.112.3 only)                    |
+----------------------------------------+       +--------------------------------------+
```

### Test environment setup

*   Connect DUT Ports `1` through `4` to ATE Ports `1` through `4`. DUT Port `4` is not used.
*   Enable hierarchical FEC/FIB resolution on the DUT using `cfgplugins.NewDUTHardwareInit(t, dut, cfgplugins.FeatureHierarchicalFIB)` followed by `cfgplugins.PushDUTHardwareInitConfig`. There is no OpenConfig path for this knob. Vendors without a hardware-init entry for this feature use their default resolution behavior.
*   **Traffic source:** Configure DUT Port `1` with IPv4 `192.0.2.1/30` and IPv6 `2001:db8::1/126`. Configure ATE Port `1` with IPv4 `192.0.2.2` and IPv6 `2001:db8::2`.
*   **ECMP egress (`N = 256`):** On DUT Port `2`, configure `N` routed subinterfaces `i = 1..N`, each single-tagged with VLAN ID `100 + i` using `/interfaces/interface/subinterfaces/subinterface/vlan/match/single-tagged/config/vlan-id`. The subinterface index equals its VLAN ID (`101` to `356`).
    *   IPv4: subinterface `i` uses the `/30` at offset `4 * (i - 1)` within `100.64.0.0/22`. The DUT uses the first host address and the ATE uses the second (e.g., subinterface `1` is DUT `100.64.0.1/30`, ATE `100.64.0.2`; subinterface `256` is DUT `100.64.3.253/30`, ATE `100.64.3.254`).
    *   IPv6: subinterface `i` uses DUT `2001:db8:100:<i>::1/64` and ATE `2001:db8:100:<i>::2`, where `<i>` is `i` in hexadecimal.
    *   On ATE Port `2`, emulate one device per VLAN `100 + i` with the matching IPv4/IPv6 addresses. Each device is one ECMP next-hop.
*   **Destination prefixes:** IPv4 `203.0.113.1/32` and IPv6 `2001:db8:203::1/128`.
*   **Traffic profile:** From ATE Port `1`, send IPv4 and IPv6 flows to the destination prefixes at 2000 packets per second each, well below line rate. For ECMP hashing entropy, each flow uses 253 incrementing source addresses (`198.51.100.1` onwards for IPv4, `2001:db8:198::1` onwards for IPv6) and pseudo-random UDP source and destination ports (1009 and 1013 values). Enable ATE egress tracking on the low-order 9 bits of the received VLAN ID, which hold every VLAN ID `101` to `356`, so packets received on each next-hop (VLAN) can be counted.
*   Wait until all subinterfaces are oper `UP` and every next-hop is ARP / ND resolved before each validation.

#### Canonical OC

The JSON below shows one VLAN subinterface and a static route with three of the `N = 256` next-hops. The test generates all `N` subinterfaces and next-hops in the same form.

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "port2",
        "config": {
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd",
          "enabled": true
        },
        "subinterfaces": {
          "subinterface": [
            {
              "index": 101,
              "config": {
                "index": 101,
                "enabled": true
              },
              "vlan": {
                "match": {
                  "single-tagged": {
                    "config": {
                      "vlan-id": 101
                    }
                  }
                }
              },
              "ipv4": {
                "addresses": {
                  "address": [
                    {
                      "ip": "100.64.0.1",
                      "config": {
                        "ip": "100.64.0.1",
                        "prefix-length": 30
                      }
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "ip": "2001:db8:100:1::1",
                      "config": {
                        "ip": "2001:db8:100:1::1",
                        "prefix-length": 64
                      }
                    }
                  ]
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
        "name": "DEFAULT",
        "config": {
          "name": "DEFAULT"
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "openconfig-policy-types:STATIC",
              "name": "STATIC",
              "config": {
                "identifier": "openconfig-policy-types:STATIC",
                "name": "STATIC"
              },
              "static-routes": {
                "static": [
                  {
                    "prefix": "203.0.113.1/32",
                    "config": {
                      "prefix": "203.0.113.1/32"
                    },
                    "next-hops": {
                      "next-hop": [
                        {
                          "index": "0",
                          "config": {
                            "index": "0",
                            "next-hop": "100.64.0.2"
                          }
                        },
                        {
                          "index": "1",
                          "config": {
                            "index": "1",
                            "next-hop": "100.64.0.6"
                          }
                        },
                        {
                          "index": "255",
                          "config": {
                            "index": "255",
                            "next-hop": "100.64.3.254"
                          }
                        }
                      ]
                    }
                  }
                ]
              }
            }
          ]
        }
      }
    ]
  }
}
```

### RT-1.112.1: IPv4 Static Route with 256 ECMP Next-Hops over Subinterfaces

*   **Step 1:** Configure static route `203.0.113.1/32` in the default network-instance with `N = 256` next-hops (indices `0` to `255`), each set to the IPv4 address of ATE subinterface `i`, using `/network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix` and `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop`. Push the configuration using gNMI `Set` with `REPLACE`.
*   **Step 2:** Validate static route state:
    *   Verify `/network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-hop` returns `256` next-hops for `203.0.113.1/32`.
*   **Step 3:** Validate AFT programming:
    *   Read the next-hop-group ID from `/network-instances/network-instance/afts/ipv4-unicast/ipv4-entry[prefix=203.0.113.1/32]/state/next-hop-group`.
    *   Verify `/network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop` for that next-hop-group contains **exactly 256** next-hops, all with equal `state/weight`.
    *   Verify the set of `/network-instances/network-instance/afts/next-hops/next-hop/state/ip-address` values equals the 256 configured next-hop addresses, each with `interface-ref/state/interface` set to DUT Port `2` and `interface-ref/state/subinterface` set to the matching subinterface index.
*   **Step 4:** Start IPv4 traffic from ATE Port `1` to `203.0.113.1` for 60 seconds, then stop traffic.
*   **Step 5:** Validate forwarding:
    *   Verify total packet loss is at most 1%.
    *   Verify **every one** of the 256 VLANs (next-hops) received a non-zero number of packets. The test fails if any next-hop receives no traffic (in particular, if traffic reaches only 128 of the 256 next-hops).

### RT-1.112.2: IPv6 Static Route with 256 ECMP Next-Hops over Subinterfaces

*   **Step 1:** Configure static route `2001:db8:203::1/128` with `N = 256` next-hops (indices `0` to `255`), each set to the IPv6 address of ATE subinterface `i`. Push the configuration using gNMI `Set` with `REPLACE`.
*   **Step 2:** Validate the static route state returns `256` next-hops.
*   **Step 3:** Validate AFT programming:
    *   Read the next-hop-group ID from `/network-instances/network-instance/afts/ipv6-unicast/ipv6-entry[prefix=2001:db8:203::1/128]/state/next-hop-group`.
    *   Verify the next-hop-group contains **exactly 256** equal-weight next-hops whose `ip-address` values match the configured IPv6 next-hops.
*   **Step 4:** Start IPv6 traffic from ATE Port `1` to `2001:db8:203::1` for 60 seconds, then stop traffic.
*   **Step 5:** Validate packet loss is at most 1% and **every one** of the 256 VLANs received a non-zero number of packets.

### RT-1.112.3: IPv4 and IPv6 256-way ECMP over LAG Subinterfaces

*   **Step 1:** Remove the subinterfaces from DUT Port `2` and configure DUT Ports `2` and `3` as members of a static Layer 3 LAG (`LAG1`):
    *   Set `/interfaces/interface/config/type` to `iana-if-type:ieee8023adLag` and `/interfaces/interface/aggregation/config/lag-type` to `STATIC`.
    *   Set `/interfaces/interface/ethernet/config/aggregate-id` to `LAG1` on DUT Ports `2` and `3`.
    *   Configure a matching LAG on ATE Ports `2` and `3`.
*   **Step 2:** Configure the same `N = 256` VLAN subinterfaces and IPv4/IPv6 addressing from the test environment setup on `LAG1` (DUT and ATE).
*   **Step 3:** Configure static routes `203.0.113.1/32` and `2001:db8:203::1/128`, each with 256 next-hops pointing to the ATE `LAG1` subinterface addresses. Push the configuration using gNMI `Set` with `REPLACE`.
*   **Step 4:** Validate AFT programming for both prefixes:
    *   Verify each next-hop-group contains **exactly 256** equal-weight next-hops whose `ip-address` values match the configured next-hops.
    *   Verify each next-hop `interface-ref/state/interface` is `LAG1` and `interface-ref/state/subinterface` is the matching subinterface index.
*   **Step 5:** Start IPv4 and IPv6 traffic from ATE Port `1` for 60 seconds, then stop traffic.
*   **Step 6:** Validate forwarding:
    *   Verify packet loss is at most 1% for each address family.
    *   Verify **every one** of the 256 VLANs received a non-zero number of packets for each address family.
    *   Verify each `LAG1` member port (DUT Ports `2` and `3`) transmitted at least 10% of the test traffic (`/interfaces/interface/state/counters/out-unicast-pkts`).
*   **Step 7:** Remove the static routes, `LAG1` subinterfaces and LAG configuration, and restore the DUT Port `2` subinterfaces from the test environment setup.

### RT-1.112.4: Increase and Decrease ECMP Width Across 128 Next-Hops

Run IPv4 and IPv6 traffic from ATE Port `1` throughout this subtest. After each step, wait for the AFT to converge and for traffic to stop arriving on VLANs that are not next-hops, then measure the ATE counters over a 30 second window (counter deltas between the start and end of the window) before validating. At every step, verify packet loss is at most 1% over the measurement window.

*   **Step 1:** Configure `203.0.113.1/32` and `2001:db8:203::1/128` with 64 next-hops (subinterfaces `1` to `64`) using gNMI `Set` with `REPLACE`.
    *   Verify the AFT next-hop-group of each prefix has 64 next-hops matching config.
    *   Verify VLANs `101` to `164` each receive traffic.
*   **Step 2:** Add next-hops for subinterfaces `65` to `128` using gNMI `Set` with `UPDATE`.
    *   Verify the AFT has 128 next-hops and VLANs `101` to `228` each receive traffic.
*   **Step 3:** Add the next-hop for subinterface `129` using gNMI `Set` with `UPDATE`.
    *   Verify the AFT has **129** next-hops and VLANs `101` to `229` each receive traffic.
*   **Step 4:** Add next-hops for subinterfaces `130` to `256` using gNMI `Set` with `UPDATE`.
    *   Verify the AFT has 256 next-hops and all 256 VLANs receive traffic.
*   **Step 5:** Delete next-hops for subinterfaces `129` to `256` using gNMI `Set` with `DELETE`.
    *   Verify the AFT has 128 next-hops and none of them are the removed next-hops.
    *   Verify VLANs `101` to `228` each receive traffic and VLANs `229` to `356` receive none.
*   **Step 6:** Stop traffic.

### Cleanup

*   On test completion, pass or fail, revert all state and configuration changed by the test and restore the DUT to its baseline operational state, using `t.Cleanup` registered before each change:
    *   Delete the static routes `203.0.113.1/32` and `2001:db8:203::1/128`.
    *   Delete the VLAN subinterfaces from DUT Port `2` and `LAG1`, delete `LAG1` and remove the `aggregate-id` of DUT Ports `2` and `3`.
    *   Remove the IPv4/IPv6 addressing from DUT Port `1`.
    *   Restore the hierarchical FEC/FIB resolution setting to its value before the test.
    *   Stop ATE traffic and protocols.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  ## Interface Config Paths ##
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/vlan/match/single-tagged/config/vlan-id:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:

  ## Static Route Config Paths ##
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:

  ## Interface State Paths ##
  /interfaces/interface/state/oper-status:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/subinterfaces/subinterface/state/oper-status:

  ## Static Route and AFT State Paths ##
  /network-instances/network-instance/protocols/protocol/static-routes/static/state/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/state/next-hop:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/subinterface:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
```

## Required DUT platform

*   **FFF**
