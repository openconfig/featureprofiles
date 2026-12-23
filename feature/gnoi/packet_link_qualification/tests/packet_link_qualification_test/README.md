# gNOI-2.4: Concurrent Packet-based Link Qualification on two 100G links

## Summary

Validate that the gNOI `LinkQualification` service can run packet-based link
qualification on two 100G links of 1 DUT concurrently.

## Testbed type

*   [`featureprofiles/topologies/dut_2_loop_100g.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut_2_loop_100g.testbed)

## Procedure

### Test environment setup

```text
+------------------------------+                         +------------------------------+
|      NEAR_END Generator      |                         |       FAR_END Reflector      |
|                              |       100G Link 1       |                              |
|  dut:port1 (lag1)            | <=====================> |  dut:port2 (lag2)            |
|  192.0.2.1/30                |  (PBLQ TX / Loopback)   |  192.0.2.5/30                |
|  2001:db8:1:1::1/126         |                         |  2001:db8:1:2::1/126         |
|  203.0.113.5/30 (LAG)        |                         |  203.0.113.9/30 (LAG)        |
|  2001:db8:1:80::1/126 (LAG)  |                         |  2001:db8:1:81::1/126 (LAG)  |
|                              |       100G Link 2       |                              |
|  dut:port3 (lag3)            | <=====================> |  dut:port4 (lag4)            |
|  192.0.2.9/30                |  (PBLQ TX / Loopback)   |  192.0.2.13/30               |
|  2001:db8:1:3::1/126         |                         |  2001:db8:1:4::1/126         |
|  203.0.113.13/30 (LAG)       |                         |  203.0.113.17/30 (LAG)       |
|  2001:db8:1:82::1/126 (LAG)  |                         |  2001:db8:1:83::1/126 (LAG)  |
+------------------------------+                         +------------------------------+
```

*   `dut:port1 <--> dut:port2` - 100G (`100G-LR4` or `100G-FR`) ports (port 1
    and 2 as singleton and memberlink)
*   `dut:port3 <--> dut:port4` - 100G (`100G-LR4` or `100G-FR`) ports (port 3
    and 4 as singleton and memberlink)
*   The test pairs the DUT ports in port order (`port1` with `port2`, `port3`
    with `port4`). The first port of each pair is the `NEAR_END` generator and
    the second is the `FAR_END` reflector. The speed of each link is the lower
    of its two ports' speeds, read from
    `/interfaces/interface/ethernet/state/negotiated-port-speed` (falling back
    to `/interfaces/interface/ethernet/state/port-speed` or the testbed port
    speed).
*   `lag1` through `lag4` are logical names for the four single-member aggregate
    interfaces created in gNOI-2.4.3 (one per port). The test allocates them in
    that order from the next unused aggregate interface names on the platform
    (for example `Port-Channel1` or `Bundle-Ether1`).
*   Configure the default network instance, and attach the test subinterfaces
    to it where the platform requires explicit attachment.
*   Before the subtests, issue `LinkQualification.List` and delete any existing
    qualifications on the DUT (best effort), waiting for their removal when
    `link_qual_wait_after_delete_required` is set.
*   The singleton and LAG configuration steps register cleanups that revert the
    test-specific configuration of `port1` through `port4` (and remove the LAGs)
    when the subtest ends (see [Cleanup](#cleanup)).

### Test behavior summary

Compared with the single-link packet link qualification tests (gNOI-2.1 to
gNOI-2.3), gNOI-2.4.2 and gNOI-2.4.3 additionally:

*   Qualify both 100G link pairs concurrently, sharing the DUT
    generator `max_pps` and `max_bps` budget between them.
*   Issue one `Create` RPC per interface (4 RPCs), all concurrently, instead of
    one `Create` RPC per DUT, and log the latency of each `Create` RPC.
*   Assert qualification deletion: a `Delete` RPC error (including
    `DEADLINE_EXCEEDED`) fails the test immediately, every ID must report
    `status.code == 0` (`OK`), and `LinkQualification.List` must no longer
    return the deleted IDs. Deletions done by the pre-test cleanup and by the
    [Cleanup](#cleanup) of a failed subtest remain best effort.

The generator capability thresholds of gNOI-2.4.1 are the same as in the other
packet link qualification tests.

### gNOI-2.4.1 - Capabilities, Error Handling, and List/Delete Validation

1.  **Capabilities Validation (`Capabilities` RPC)**:
    *   Connect the ports as per topology and issue
        `gnoi.packet_link_qualification.LinkQualification.Capabilities`.
    *   Validate the `CapabilitiesResponse` fields:
        *   `time` exists.
        *   `max_historical_results_per_interface >= 2`.
        *   `generator.packet_generator`:
            *   `min_mtu > 0` and `min_mtu <= max_mtu`
            *   `max_mtu >= 8184`, or the platform's maximum supported generator
                MTU when lower
            *   `max_bps` >= the link speed under test (`1e11` for 100G), or the
                platform's maximum supported generator rate
                when lower
            *   `max_pps >= 1e8`, or the platform's maximum supported generator
                packet rate when lower
            *   `min_setup_duration >= 1s`
            *   `min_teardown_duration >= 1s`
            *   `min_sample_interval >= 10s`
        *   `reflector` (`pmd_loopback` or `asic_loopback`, at least one):
            *   `min_setup_duration >= 1s`
            *   `min_teardown_duration >= 1s`

2.  **Non-Existent ID Error Handling (`Get` and `Delete` RPCs)**:
    *   Issue `gnoi.packet_link_qualification.LinkQualification.Get` and
        `gnoi.packet_link_qualification.LinkQualification.Delete` requests using
        a non-existent qualification ID.
    *   Verify that the per-ID status code returned in both `GetResponse` and
        `DeleteResponse` is `5` (`NOT_FOUND`, HTTP Mapping: `404 Not Found`).

3.  **List and Delete Validation (`Create`, `List`, and `Delete` RPCs)**:
    *   Configure the first link pair (`port1` and `port2`) as singleton
        interfaces as in gNOI-2.4.2 step 1 and issue
        `gnoi.packet_link_qualification.LinkQualification.Create` for that pair
        only (`port1` generator with `packet_rate` `100000` PPS, `port2`
        reflector), using the packet size, reflector mode, and `RPCSyncedTiming`
        of gNOI-2.4.2 step 2 with a requested duration of `30s`.
    *   Poll `gnoi.packet_link_qualification.LinkQualification.List` every 2
        seconds (for up to 30 seconds) until both qualification IDs are listed,
        then verify that `List` returns both IDs.
    *   Delete both IDs via
        `gnoi.packet_link_qualification.LinkQualification.Delete` and verify
        that each per-ID status code is `0` (`OK`) or `1` (`CANCELLED`, for a
        qualification that was still active). When
        `link_qual_wait_after_delete_required` is set, poll `List` every 5
        seconds (for up to 3 minutes) until the IDs are removed.
    *   Issue `gnoi.packet_link_qualification.LinkQualification.List` again and
        verify that neither qualification ID is listed.

### gNOI-2.4.2 - Concurrent Multi-Link Qualification on Singleton Interfaces

This subtest validates that the gNOI `LinkQualification` service can
concurrently qualify both 100G link pairs (4 interfaces) as singleton Layer 3
interfaces without encountering `DEADLINE_EXCEEDED` gRPC errors during session
creation (`Create`), state monitoring (`List`), or result retrieval (`Get`),
followed by verified qualification deletion (`Delete`).

1.  **Interface Configuration and Pre-Test Baseline**:
    *   Configure `dut:port1`, `dut:port2`, `dut:port3`, and `dut:port4` (100G
        interfaces) as singleton Ethernet interfaces using `gNMI.Set`:
        *   Set `/interfaces/interface/config/type` to `ethernetCsmacd`, set
            `/interfaces/interface/config/enabled` to `true` where the platform
            requires it to be set explicitly, and set
            `/interfaces/interface/config/description` to `PLQ Link <link index>
            Port <port name>`.
        *   Configure dual-stack IPv4 and IPv6 addressing on subinterface `0`
            (`/interfaces/interface/subinterfaces/subinterface/index`). Each
            interface gets its own RFC 5737 `/30` and RFC 3849 `/126` subnet,
            allocated per link, so that the subnets do not overlap in the
            default network instance:
            *   `port1`: IPv4 `192.0.2.1/30` and IPv6 `2001:db8:1:1::1/126`
            *   `port2`: IPv4 `192.0.2.5/30` and IPv6 `2001:db8:1:2::1/126`
            *   `port3`: IPv4 `192.0.2.9/30` and IPv6 `2001:db8:1:3::1/126`
            *   `port4`: IPv4 `192.0.2.13/30` and IPv6 `2001:db8:1:4::1/126`
            *   Enable both address families by setting
                `/interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled`
                to `true` and
                `/interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled`
                to `true` where the platform requires them to be set explicitly.
    *   Verify via `gNMI.Subscribe` that
        `/interfaces/interface/state/oper-status` is `UP` on all 4 interfaces
        (within 5 minutes) before starting link qualification.

2.  **Concurrent Multi-Link Qualification Start (`Create` RPC)**:
    *   Issue one `gnoi.packet_link_qualification.LinkQualification.Create` per
        interface (4 RPCs: the generator and reflector configurations of
        `port1 <--> port2` and `port3 <--> port4`), all concurrently, each with
        a 60 second RPC deadline, to initiate link qualification simultaneously:
        *   **NEAR_END (Generator) Interfaces (`port1`, `port3`)**: Configure
            `PacketGeneratorConfiguration` with values computed per link from
            the link speed and the generator capabilities:
            *   `packet_size`: `1500` bytes, clamped to the range from
                `max(64,min_mtu)` to `max_mtu`.
            *   `packet_rate`: `speed/10/(8*packet_size)` PPS (10% of the link
                speed), capped so that the `PacketGenerator` links qualified
                concurrently on the DUT share its generator `max_pps` and
                `max_bps` budget equally, and so that each link stays within 95%
                of its line rate including 20 bytes of Layer 1 overhead per
                packet; never below 1 PPS.
            *   For example, a DUT that meets the default generator capability
                thresholds of gNOI-2.4.1 (with `min_mtu <= 1500`) sends
                1500-byte packets at `833333` PPS on each 100G link.
        *   On Juniper DUTs, a generator port with a channelized name
            (containing `:`) uses `PacketInjectorConfiguration` instead when the
            DUT reports `generator.packet_injector` capabilities, because
            channelized breakout ports sharing a physical interface cannot run
            `PacketGenerator` concurrently. It injects `10` packets (clamped to
            [`min_injected_packets`, `max_injected_packets`]) sized by the same
            rule from the `packet_injector` MTU limits, in ASIC loopback mode
            unless `loopback_modes` offers PMD but not ASIC loopback, with
            `RPCSyncedTiming` computed the same way from the `packet_injector`
            capabilities.
        *   **FAR_END (Reflector) Interfaces (`port2`, `port4`)**: Configure
            `PmdLoopbackConfiguration` when the reflector capabilities report a
            non-zero `pmd_loopback.min_setup_duration` (or no
            `asic_loopback.min_setup_duration`), otherwise
            `AsicLoopbackConfiguration`, to place the reflector port in loopback
            mode.
        *   **`RPCSyncedTiming`**: The generator and reflector phases are
            synchronized so that generator traffic starts at least `10s` after
            the reflector loopback setup completes:
            *   Generator: `setup_duration` = max(`30s`, generator
                `min_setup_duration`, vendor floor), `pre_sync_duration` =
                max(`10s`, reflector `pre_sync_duration` + reflector
                `setup_duration` + `10s` - generator `setup_duration`),
                `duration` = max(`180s`, 2 x `min_sample_interval`),
                `post_sync_duration: 0s`, and `teardown_duration` = max(`30s`,
                generator `min_teardown_duration`).
            *   Reflector: `pre_sync_duration` = vendor floor (default `0s`),
                `setup_duration` = max(`40s`, reflector `min_setup_duration`,
                vendor floor, generator `setup_duration`), the same `duration`
                as the generator, `post_sync_duration: 30s`, and
                `teardown_duration` = max(`10s`, reflector
                `min_teardown_duration`).
            *   Device minimums come from `LinkQualification.Capabilities` (for
                the reflector, from the selected loopback mode). When either
                endpoint is a Cisco DUT, both setup durations are at least
                `210s` and the reflector `pre_sync_duration` is `30s`, because
                Cisco ports enforce a 180 second carrier-delay up timer.
            *   For example, with device minimums at or below these defaults,
                the generator `pre_sync_duration`/`setup_duration` are
                `20s`/`30s` and the reflector's are `0s`/`40s` (Cisco:
                `40s`/`210s` and `30s`/`210s`).
    *   **Pass/Fail Criteria (`Create`)**: Every `Create` RPC must complete
        before its context deadline expires without returning
        `DEADLINE_EXCEEDED`, and each `CreateResponse.status` must contain an
        entry for its requested generator or reflector qualification ID with
        `status.code == 0` (`OK`).

3.  **Concurrent Active State and Telemetry Verification (`List` RPC)**:
    *   Every 10 seconds, query
        `gnoi.packet_link_qualification.LinkQualification.List` on the DUT with
        a 60 second RPC deadline until all qualification IDs reach
        `QUALIFICATION_STATE_COMPLETED`, within an overall timeout of the
        longest generator or reflector `RPCSyncedTiming` total (sum of all
        phases) plus 120 seconds.
    *   Verify that every qualification ID that has not yet completed is present
        in `ListResponse.results`, and fail immediately if any ID reports
        `QUALIFICATION_STATE_ERROR`.
    *   While a qualification reports `QUALIFICATION_STATE_RUNNING`, verify via
        `gNMI.Subscribe` that `/interfaces/interface/state/oper-status` of its
        generator or reflector port reports `TESTING`, unless
        `skip_plq_interface_oper_status_check` is set.

4.  **Concurrent Result Retrieval and Counter Validation (`Get` RPC)**:
    *   Once all qualification IDs reach `QUALIFICATION_STATE_COMPLETED`, issue
        one `gnoi.packet_link_qualification.LinkQualification.Get` per DUT
        requesting all of its qualification IDs with a 60 second RPC deadline.
    *   Log the generator and reflector `packets_sent`, `packets_received`,
        `packets_error`, and `packets_dropped` counters of each link.
    *   Reflector counters are validated only when `AsicLoopback` is used and
        `plq_reflector_stats_unsupported` is not set, because PMD loopback
        operates at the PHY, before the MAC/ASIC counters.
    *   **Pass/Fail Criteria (`Get`)**:
        *   The `Get` RPC must complete within the context deadline without
            `DEADLINE_EXCEEDED`.
        *   The generator result must report `status.code == 0`, `state ==
            QUALIFICATION_STATE_COMPLETED`, `packets_error == 0`, and
            `packets_dropped == 0`.
        *   The reflector result must always report `status.code == 0` and
            `state == QUALIFICATION_STATE_COMPLETED`; when reflector counters
            are validated it must also report `packets_error == 0` and
            `packets_dropped == 0`.
        *   On the `NEAR_END` generator result, `packets_sent > 0`,
            `packets_received > 0`, and the discrepancy between `packets_sent`
            and `packets_received` must not exceed `0.0001%`.
        *   The generator `packets_sent` must be at least 50% of the expected
            volume (`packet_rate` x `duration`), or at least `packet_count` for
            a `PacketInjector` endpoint.
        *   When reflector counters are validated, reflector `packets_sent > 0`
            and `packets_received > 0`, and the discrepancies between generator
            `packets_sent` and reflector `packets_received` and between
            reflector `packets_sent` and generator `packets_received` must not
            exceed `0.0001%`.

5.  **Qualification Deletion and Interface State Restoration (`Delete` RPC)**:
    *   Issue one `gnoi.packet_link_qualification.LinkQualification.Delete` per
        DUT containing all of its qualification IDs with a 60 second RPC
        deadline.
    *   When `link_qual_wait_after_delete_required` is set, poll
        `LinkQualification.List` every 5 seconds (for up to 3 minutes) until the
        deleted IDs are no longer listed.
    *   Issue `gnoi.packet_link_qualification.LinkQualification.List` and verify
        that none of the deleted qualification IDs is listed.
    *   **Pass/Fail Criteria (`Delete`)**: Every `Delete` RPC must complete
        before its context deadline expires without returning
        `DEADLINE_EXCEEDED`, `DeleteResponse.results` must contain an entry for
        every qualification ID with `status.code == 0` (`OK`), and
        `LinkQualification.List` must not return any of the deleted IDs.
    *   When the subtest ends, revert the singleton interface configuration (see
        [Cleanup](#cleanup)).

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "description": "PLQ Link 0 Port port1",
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
                        "ip": "2001:db8:1:1::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:1::1"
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
          "description": "PLQ Link 0 Port port2",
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
                        "ip": "2001:db8:1:2::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:2::1"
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
          "description": "PLQ Link 1 Port port3",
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
                        "ip": "2001:db8:1:3::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:3::1"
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
          "description": "PLQ Link 1 Port port4",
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
                        "ip": "2001:db8:1:4::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:4::1"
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
  }
}
```

### gNOI-2.4.3 - Concurrent Multi-Link Qualification on Aggregate Member Links

This subtest validates that physical interfaces configured as member links of
static IEEE 802.3ad Link Aggregation Group (LAG) bundles with dual-stack IPv4
and IPv6 subinterfaces can undergo concurrent Packet-Based Link Qualification
across multiple links without gNOI RPC timeouts. Each link pair gets its own
pair of single-member static LAGs, so that both 100G links are qualified
concurrently as LAG member links.

1.  **Aggregate and Member-Link Configuration**:
    *   Remove the singleton Layer 3 configuration (subinterface `0` addresses
        and any default network instance attachment) from `port1` through
        `port4` so that they can be bound as LAG member links.
    *   For each link pair, configure a separate pair of static aggregate
        interfaces with one member each (`lag1`, `lag2` for the first link and
        `lag3`, `lag4` for the second link) using `gNMI.Set`:
        *   Set `/interfaces/interface/config/type` to `ieee8023adLag` and
            `/interfaces/interface/aggregation/config/lag-type` to `STATIC`, set
            `/interfaces/interface/config/enabled` to `true` where the platform
            requires it to be set explicitly, and set
            `/interfaces/interface/config/description` to `PLQ LAG <lag name>`.
        *   Configure dual-stack IPv4 and IPv6 addresses on subinterface `0` of
            each aggregate interface, using RFC 5737 `/30` and RFC 3849 `/126`
            subnets allocated per LAG that do not overlap the singleton subnets:
            *   `lag1`: IPv4 `203.0.113.5/30` and IPv6 `2001:db8:1:80::1/126`
            *   `lag2`: IPv4 `203.0.113.9/30` and IPv6 `2001:db8:1:81::1/126`
            *   `lag3`: IPv4 `203.0.113.13/30` and IPv6 `2001:db8:1:82::1/126`
            *   `lag4`: IPv4 `203.0.113.17/30` and IPv6 `2001:db8:1:83::1/126`
            *   Set
                `/interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled`
                and
                `/interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled`
                to `true` where the platform requires them to be set explicitly.
    *   Bind physical member ports `port1` -> `lag1`, `port2` -> `lag2`, `port3`
        -> `lag3`, and `port4` -> `lag4` by setting
        `/interfaces/interface/ethernet/config/aggregate-id` on each physical
        interface.
    *   Verify via `gNMI.Subscribe` that
        `/interfaces/interface/state/oper-status` is `UP` on all aggregate
        interfaces (`lag1` through `lag4`) and all physical member interfaces
        (`port1` through `port4`) within 5 minutes.

2.  **Concurrent Member-Link Qualification (`Create`, `List`, `Get` RPCs)**:
    *   Issue `gnoi.packet_link_qualification.LinkQualification.Create`
        concurrently across all 4 physical LAG member interfaces (`port1` and
        `port3` as `NEAR_END` generator endpoints; `port2` and `port4` as
        `FAR_END` `AsicLoopback` or `PmdLoopback` endpoints), one request per
        interface, each with a 60 second RPC deadline, using the traffic
        parameters, reflector mode, and `RPCSyncedTiming` computed as in
        gNOI-2.4.2 step 2.
    *   Verify that `Create` succeeds without `DEADLINE_EXCEEDED` and returns
        `status.code == 0` for all 4 member-link qualification IDs.
    *   Poll `gnoi.packet_link_qualification.LinkQualification.List` as in
        gNOI-2.4.2 step 3 and verify that all 4 member-link qualification IDs
        stay listed without entering `QUALIFICATION_STATE_ERROR`, and that
        `/interfaces/interface/state/oper-status` on `port1`, `port2`, `port3`,
        and `port4` is `TESTING` while `state == QUALIFICATION_STATE_RUNNING`
        (unless `skip_plq_interface_oper_status_check` is set).
    *   Once all 4 member-link qualifications transition to
        `QUALIFICATION_STATE_COMPLETED`, invoke
        `gnoi.packet_link_qualification.LinkQualification.Get` for all 4 IDs
        simultaneously with a 60 second RPC deadline.
    *   **Pass/Fail Criteria**:
        *   `Get` completes within the RPC deadline without `DEADLINE_EXCEEDED`.
        *   Every member link meets the result and counter criteria of
            gNOI-2.4.2 step 4: `QUALIFICATION_STATE_COMPLETED` results with
            `status.code == 0` and zero `packets_error` and `packets_dropped`,
            generator loss within `0.0001%`, at least 50% of the expected volume
            delivered, and the reflector counter checks when reflector counters
            are validated.

3.  **Member-Link Qualification Deletion and LAG Removal (`Delete` RPC)**:
    *   Delete all 4 member-link qualification records via one
        `gnoi.packet_link_qualification.LinkQualification.Delete` per DUT with a
        60 second RPC deadline, wait for their removal when
        `link_qual_wait_after_delete_required` is set, and verify with
        `LinkQualification.List` as in gNOI-2.4.2 step 5.
    *   **Pass/Fail Criteria (`Delete`)**: The same as gNOI-2.4.2 step 5: no
        `DEADLINE_EXCEEDED`, per-ID `status.code == 0` (`OK`), and none of the 4
        IDs listed by `LinkQualification.List`.
    *   When the subtest ends, remove the LAG configuration (see
        [Cleanup](#cleanup)).

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "aggregation": {
          "config": {
            "lag-type": "STATIC"
          }
        },
        "config": {
          "description": "PLQ LAG lag1",
          "enabled": true,
          "name": "lag1",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "lag1",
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
                        "ip": "203.0.113.5",
                        "prefix-length": 30
                      },
                      "ip": "203.0.113.5"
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
                        "ip": "2001:db8:1:80::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:80::1"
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
            "lag-type": "STATIC"
          }
        },
        "config": {
          "description": "PLQ LAG lag2",
          "enabled": true,
          "name": "lag2",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "lag2",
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
                        "ip": "203.0.113.9",
                        "prefix-length": 30
                      },
                      "ip": "203.0.113.9"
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
                        "ip": "2001:db8:1:81::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:81::1"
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
            "lag-type": "STATIC"
          }
        },
        "config": {
          "description": "PLQ LAG lag3",
          "enabled": true,
          "name": "lag3",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "lag3",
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
                        "ip": "203.0.113.13",
                        "prefix-length": 30
                      },
                      "ip": "203.0.113.13"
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
                        "ip": "2001:db8:1:82::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:82::1"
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
            "lag-type": "STATIC"
          }
        },
        "config": {
          "description": "PLQ LAG lag4",
          "enabled": true,
          "name": "lag4",
          "type": "iana-if-type:ieee8023adLag"
        },
        "name": "lag4",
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
                        "ip": "203.0.113.17",
                        "prefix-length": 30
                      },
                      "ip": "203.0.113.17"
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
                        "ip": "2001:db8:1:83::1",
                        "prefix-length": 126
                      },
                      "ip": "2001:db8:1:83::1"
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
          "enabled": true,
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag1"
          }
        },
        "name": "port1"
      },
      {
        "config": {
          "enabled": true,
          "name": "port2",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag2"
          }
        },
        "name": "port2"
      },
      {
        "config": {
          "enabled": true,
          "name": "port3",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag3"
          }
        },
        "name": "port3"
      },
      {
        "config": {
          "enabled": true,
          "name": "port4",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "ethernet": {
          "config": {
            "aggregate-id": "lag4"
          }
        },
        "name": "port4"
      }
    ]
  }
}
```

### Cleanup

*   If a subtest fails or ends before its qualification sessions are deleted, a
    registered cleanup issues
    `gnoi.packet_link_qualification.LinkQualification.Delete` for those
    qualification IDs (best effort) and, when
    `link_qual_wait_after_delete_required` is set, waits for them to be removed
    from `gnoi.packet_link_qualification.LinkQualification.List`.
*   Revert all test-specific singleton and LAG configurations via `gNMI.Set`
    when the subtest that applied them ends:
    *   Singleton: replace the configuration of each physical port (`port1`
        through `port4`) with a bare Ethernet interface, removing the test
        description and IPv4/IPv6 subinterface addresses, and remove the default
        network instance attachment where the platform requires explicit
        attachment.
    *   LAG: clear `/interfaces/interface/ethernet/config/aggregate-id` on the
        physical member ports (`port1` through `port4`), remove the default
        network instance attachment of the aggregate subinterfaces where the
        platform requires explicit attachment, and remove the aggregate
        interfaces (`lag1` through `lag4`).

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC
paths used for test setup are not listed here.

```yaml
paths:
  /interfaces/interface/aggregation/config/lag-type:
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/config/aggregate-id:
  /interfaces/interface/ethernet/state/negotiated-port-speed:
  /interfaces/interface/ethernet/state/port-speed:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/config/enabled:
rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
  gnoi:
    packet_link_qualification.LinkQualification.Capabilities:
    packet_link_qualification.LinkQualification.Create:
    packet_link_qualification.LinkQualification.Delete:
    packet_link_qualification.LinkQualification.Get:
    packet_link_qualification.LinkQualification.List:
```

## Required DUT platform

*   FFF
