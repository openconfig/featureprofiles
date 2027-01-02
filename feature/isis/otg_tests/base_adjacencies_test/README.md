# RT-2.1: Base IS-IS Process and Adjacencies

## Summary

Base IS-IS functionality and adjacency establishment.

## Testbed type

*  [`featureprofiles/topologies/atedut_2.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)

## Procedure

### Test environment setup

*   DUT has an ingress port and 1 egress port.

    ```
                             |         |
        [ ATE Port 1 ] ----  |   DUT   | ---- [ ATE Port 2 ]
                             |         |
    ```

### RT-2.1.1 Basic fields test

*   Configure DUT:port1 for an IS-IS session with ATE:port1.
*   Read back the configuration to ensure that all fields are readable and
    have been set properly (or correctly have their default value).
*   Check that all relevant counters are readable and are 0 since the
    adjacency has not yet been established.
*   Push ATE configuration for the other end of the adjacency, and wait for
    the adjacency to form.
*   Check that the various state fields of the adjacency (including
    `up-timestamp`) are reported correctly.
*   Check that error counters are still 0 and that packet counters have all
    increased.

### RT-2.1.2 Hello padding test

*   Configure IS-IS between DUT:port1 and ATE:port1 for each possible value
    of hello padding (DISABLED, STRICT, etc.)
*   Confirm in each case that that adjacency forms and the correct values
    are reported back by the device.

### RT-2.1.3 Authentication test

*   Configure IS-IS between DUT:port1 and ATE:port1 With authentication
    disabled, then enabled in TEXT mode, then enabled in MD5 mode.
*   Confirm in each case that that adjacency forms and the correct values
    are reported back by the device.

### RT-2.1.4 P2P Circuit Type

*   Configuration:
    *   Configure ISIS for ATE port-1 and DUT port-1.
    *   Configure both DUT and ATE interfaces as ISIS type point-to-point.
*   Verification:
    *   Verify that ISIS adjacency is coming up.
    *   Verify the output of streaming telemetry path displaying the interface circuit-type as point-to-point.

### RT-2.1.5 Routing test

*   Configure ISIS level authentication  and hello authentication.
*   Ensure that IPv4 and IPv6 prefixes that are advertised as attached
    prefixes within each LSP are correctly installed into the DUT
    routing table, by ensuring that packets are received to the attached
    prefix when forwarded from ATE port-1.
*   Ensure that IPv4 and IPv6 prefixes that are advertised as part of an
    (emulated) neighboring system are installed into the DUT routing
    table, and validate that packets are sent and received to them.
*   With a known LSP content, ensure that the telemetry received from the
    device for the LSP matches the expected content.

### RT-2.1.6 ISIS Hello Timer

*   Baseline Configuration on the DUT:
    *   Set the hello-interval to a standard value (10 seconds).
    *   Set the hello-multiplier to its default (3).
    *   Check that the streaming telemetry values are reported correctly by the DUT.
*   Adjusting Hello-Interval configuration on the DUT:
    *   Change the hello-interval to a different value (15 seconds) in the DUT.
    *   Verify that IS-IS adjacency is coming up in the DUT.
    *   Verify that the updated Hello-Interval time is reflected in isis adjacency output in the ATE.
    *   Verify that the correct streaming telemetry values are reported correctly by the DUT.
*   Adjusting Hello-Multiplier configuration on the DUT:
    *   Change the hello-multiplier to a different value (5) the DUT.
    *   Verify that IS-IS adjacency is coming up in the DUT.
    *   Verify that the updated Hello-Multiplier is reflected in isis adjacency output in the ATE.
    *   Verify that the correct streaming telemetry values are reported correctly by the DUT.

### RT-2.1.7 Level-1 Adjacency, Telemetry, and Dual-Stack Routing

*   Configuration:
    *   Configure DUT port-1 (`192.0.2.1/30`, `2001:db8::1/126`) and port-2
        (`192.0.2.5/30`, `2001:db8::5/126`) with matching ATE addresses
        (`192.0.2.2/30`, `2001:db8::2/126` and `192.0.2.6/30`,
        `2001:db8::6/126`).
    *   Configure IS-IS on the DUT as `LEVEL_1` (Area `49.0001`, NET
        `49.0001.1920.0000.2001.00`, `WIDE_METRIC`, hello padding `DISABLE`,
        IPv4/IPv6 unicast) with Level 1 explicitly enabled globally and on
        port-1 (`POINT_TO_POINT`). Leave IS-IS disabled on port-2.
    *   Configure ATE port-1 as a same-area `LEVEL_1` point-to-point peer (NET
        `49.0001.6400.0000.0001.00`, ATT bit disabled) advertising
        `198.51.100.0/24` and `2001:db8:100::/64` (metric 10).
*   Verification:
    *   Verify DUT config readback (`LEVEL_1`, NET, IPv4/IPv6 unicast, global
        and port-1 Level 1 enabled, `WIDE_METRIC`, `POINT_TO_POINT`) and confirm
        0 active adjacencies before starting ATE.
    *   Start ATE port-1 and verify DUT port-1 Level-1 adjacency reaches `UP`
        (`LEVEL_1`, Area `49.0001`, IPv4/IPv6 neighbor addresses, `IPV4`/`IPV6`
        NLPIDs, `up-timestamp` > 0).
    *   Verify ATE port-1's Level-1 `00-00` LSP appears in the DUT Level-1 LSDB,
        active adjacency count is 1, Level-1 IIH/LSP sent and received counters
        are > 0, and Level-1 SPF runs increased.
    *   Verify `198.51.100.0/24` and `2001:db8:100::/64` are installed in the
        DUT AFT with origin `ISIS` via ATE port-1.
    *   Send dual-stack traffic from ATE port-2 (50 pps, 128-byte frames, 30s):
        verify < 1% loss to advertised prefixes (`198.51.100.1`,
        `2001:db8:100::1`) and 100% loss to unadvertised prefixes
        (`203.0.113.1`, `2001:db8:113::1`).

### RT-2.1.8 Level-1 Area-ID Mismatch Negative Test

*   Configuration:
    *   Keep the DUT `LEVEL_1` configuration from RT-2.1.7.
    *   Reconfigure ATE port-1 to a mismatched area (`49.0002`) while keeping
        its System ID and advertised prefixes.
*   Verification:
    *   Verify DUT port-1 forms no Level-1 adjacency (`adj-number` stays 0 over
        30s) and neither `198.51.100.0/24` nor `2001:db8:100::/64` is present
        in the DUT AFT.
    *   Send dual-stack traffic from ATE port-2 to `198.51.100.1` and
        `2001:db8:100::1` (15s) and verify 100% loss.
    *   Restore ATE port-1 area to `49.0001` and verify Level-1 adjacency
        returns to `UP` and both prefixes are reinstalled in the DUT AFT with
        origin `ISIS`.

## Canonical OC

```json
{
  "openconfig-network-instance:network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "protocols": {
          "protocol": [
            {
              "identifier": "openconfig-policy-types:ISIS",
              "name": "DEFAULT",
              "isis": {
                "global": {
                  "config": {
                    "net": [
                      "49.0001.1920.0000.0001.00"
                    ]
                  }
                },
                "interfaces": {
                  "interface": [
                    {
                      "config": {
                        "enabled": true,
                        "interface-id": "eth1"
                      },
                      "interface-id": "eth1"
                    }
                  ]
                }
              }
            }
          ]
        }
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## Config paths
  /interfaces/interface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /network-instances/network-instance/protocols/protocol/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/global/config/authentication-check:
  /network-instances/network-instance/protocols/protocol/isis/global/config/net:
  /network-instances/network-instance/protocols/protocol/isis/global/config/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/config/hello-padding:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/config/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/authentication/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/authentication/config/auth-mode:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/authentication/config/auth-password:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/authentication/config/auth-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/config/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/timers/config/csnp-interval:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/timers/config/lsp-pacing-interval:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/level-number:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/timers/config/hello-interval:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/timers/config/hello-multiplier:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/hello-authentication/config/auth-mode:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/hello-authentication/config/auth-password:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/hello-authentication/config/auth-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/hello-authentication/config/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/config/enabled:


  ## State paths
  /interfaces/interface/state/oper-status:
  /network-instances/network-instance/protocols/protocol/isis/global/state/net:
  /network-instances/network-instance/protocols/protocol/isis/global/state/level-capability:
  /network-instances/network-instance/protocols/protocol/isis/global/afi-safi/af/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/state/metric-style:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/state/circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/state/interface-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/afi-safi/af/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/state/enabled:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/system-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/state/afi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/state/metric:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/afi-safi/af/state/safi-name:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/csnp/state/dropped:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/csnp/state/processed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/csnp/state/received:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/csnp/state/sent:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/iih/state/dropped:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/iih/state/processed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/iih/state/received:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/iih/state/retransmit:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/iih/state/sent:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/lsp/state/dropped:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/lsp/state/processed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/lsp/state/received:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/lsp/state/retransmit:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/lsp/state/sent:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/psnp/state/dropped:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/psnp/state/processed:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/psnp/state/received:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/psnp/state/retransmit:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/packet-counters/psnp/state/sent:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/timers/state/hello-interval:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/timers/state/hello-multiplier:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/adj-changes:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/adj-number:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/auth-fails:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/auth-type-fails:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/id-field-len-mismatches:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/lan-dis-changes:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/circuit-counters/state/rejected-adj:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/adjacency-state:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/area-address:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/dis-system-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/local-extended-circuit-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/multi-topology:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-circuit-type:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-extended-circuit-id:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-ipv4-address:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-ipv6-address:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/neighbor-snpa:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/nlpid:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/priority:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/restart-status:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/restart-support:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/restart-suppress:
  /network-instances/network-instance/protocols/protocol/isis/interfaces/interface/levels/level/adjacencies/adjacency/state/up-timestamp:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/auth-fails:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/auth-type-fails:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/corrupted-lsps:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/database-overloads:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/exceed-max-seq-nums:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/id-len-mismatch:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/lsp-errors:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/max-area-address-mismatches:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/own-lsp-purges:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/seq-num-skips:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/system-level-counters/state/spf-runs:
        ###For LSDB - Examples of paths
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/lsp-id:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/maximum-area-addresses:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/pdu-type:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/state/sequence-number:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/state/type:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/area-address/state/address:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/hostname/state/hostname:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/ipv4-interface-addresses/state/address:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/ipv6-interface-addresses/state/address:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/ipv4-te-router-id/state/router-id:
  /network-instances/network-instance/protocols/protocol/isis/levels/level/link-state-database/lsp/tlvs/tlv/ipv6-te-router-id/state/router-id:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/origin-protocol:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:

rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
```

## Minimum DUT platform requirement

* MFF - A modular form factor device containing LINECARDs, FABRIC and redundant CONTROLLER_CARD components
* FFF - fixed form factor
* vRX - virtual router device
