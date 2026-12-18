# gNMI-1.31: Telemetry: OpenConfig schema and datatype validation

## Summary

Read-only, non-mutating gNMI telemetry test that validates schema presence, wire-level
`TypedValue` datatypes (`Encoding_PROTO`), OpenConfig YANG domain/range
invariants, and cross-leaf constraints across **82 standard OpenConfig query
paths** (73 unique unkeyed leaf paths plus 6 container subscriptions and 3
keyed variants) using batched `gNMI.Subscribe` (`ONCE` mode).

> **Scope boundary:** This test validates schema presence, gNMI `TypedValue`
> wire types, and OpenConfig YANG format/range/ordering invariants—it does
> **not** verify ground-truth semantic accuracy against an external traffic
> generator or out-of-band CLI oracle. Vendor-native and CLI-over-gNMI paths
> are intentionally excluded from this test.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Read-Only Execution Guarantee

* The test issues **zero** `gNMI.Set`, CLI configuration, or `gRIBI.Flush`
  operations.
* `TestMain` explicitly forces `-push-config=false` before calling
  `fptest.RunTests(m)` so a static binding that includes a `config {}` block
  cannot reset or mutate a pre-configured DUT. Pass `-push-config=false` on the
  command line as well, and use a read-only DUT credential where possible.
* Sensitive telemetry values (hostnames, serial numbers, IP addresses, LLDP
  neighbor identifiers, and descriptions) are **always redacted** to short
  SHA-256 hash tokens (`<redacted:xxxxxxxx>`) in failure logs.

### Prerequisites (Mandatory Pre-Configured State)

This test uses a single Ondatra-managed DUT (`TESTBED_DUT`) and fails any path
that returns zero updates (reporting `data fetched was empty` together with the
exact `sync_response` boolean). Before running, the DUT must be pre-configured
with physical hardware components and active external lab peers covering:

* **Physical platform components:** All 7 OpenConfig component identities under
  `/components/component/state/type` (`CHASSIS`, `STORAGE`, `FAN`,
  `POWER_SUPPLY`, `SENSOR`, `PORT`, `OPERATING_SYSTEM`), plus a `chassis`
  component and temperature sensors. *(Virtual appliances without physical fans
  or PSUs will fail component inventory invariants.)*
* **Optical transceivers:** Populated transceiver channels and `WARNING` /
  `CRITICAL` optical input-power thresholds.
* **Interfaces & IP:** Physical Ethernet interfaces with subinterfaces, IPv4
  addresses, IPv4 ARP neighbors, and IPv6 addresses.
* **LACP:** At least one aggregated interface with member state populated.
* **High Availability:** Active HA group state and mode (`/ha-groups/ha-group`).
* **BGP:** Configured global ASN and at least one BGP neighbor under a network
  instance.
* **NAT:** Populated `/nat/state/counters/total-translation-failures`.
* **LLDP:** Local LLDP system metadata enabled and at least one live LLDP
  neighbor discovered on an external peer link.
* **Active system alarm (fault injection):** Because empty responses fail
  strictly, at least one active alarm entry must exist under
  `/system/alarms/alarm/state/resource` during full-pass qualification.

### Static Binding Example

Save the binding **outside** the `featureprofiles` git checkout (using an
absolute path avoids `gitDirty: true` and `go test` working-directory issues).
Do **not** include a `config {}` block. The `vendor` field is **mandatory**—the
test fails fast if `vendor` is omitted.

```textproto
# proto-file: github.com/openconfig/featureprofiles/blob/main/topologies/proto/binding.proto
# proto-message: openconfig.testing.Binding

options {
  skip_verify: true
  username: "<readonly-username>"
  password: "<readonly-password>"
}

duts {
  id: "dut"
  name: "dut-lab-01"
  vendor: <VENDOR>  # Required: set to a valid ondatra.Device.Vendor enum value
  gnmi {
    target: "192.0.2.1:9339"
    max_recv_msg_size: 67108864
  }
}
```

### Running the Test

```bash
go test -v ./feature/gnmi/tests/telemetry_oc_schema_test/ \
  -binding /absolute/path/to/static_DUT.binding \
  -push-config=false \
  -timeout 15m
```

Optional test flags:

* `-gnmi_origin` — override gNMI path origin (defaults to `"openconfig"`, or `""`
  for platforms whose default origin is empty).
* `-gnmi_batch_timeout` — per-batch `Subscribe ONCE` RPC timeout (default `45s`).
* `-gnmi_inter_batch_delay` — pause between consecutive batches (default `2s`).
* `-gnmi_truncation_cap` — max sample violations printed per path (default `5`).
* `-gnmi_check_timestamps` — enforce Unix nanosecond notification timestamps
  (default `true`).
* `-gnmi_bgp_local_addr_ip_only` — require BGP `transport/state/local-address`
  to be an `oc-inet:ip-address` and reject interface names (default `false`).

> **Note on startup log noise:** During Ondatra `Reserve()`, `internal/rundata`
> and `internal/core` may log non-fatal warnings when probing optional
> platform/core paths on some platforms. These do not affect test execution.

### gNMI-1.31.1: Batched `Subscribe ONCE` Execution & Split Fallback

1. Partition the 82 OpenConfig paths across 8 batches (8–12 paths per batch)
   using raw `gNMI.Subscribe` with `Mode: ONCE` and `Encoding: PROTO`.
2. If a multi-path batch fails with `InvalidArgument`, `Unimplemented`,
   `NotFound`, `PermissionDenied`, or `FailedPrecondition` before
   `sync_response: true`, automatically retry each path in that batch
   individually so one unsupported path does not mask sibling paths.
3. Never abort early on individual path failures; record all outcomes and flush
   a deterministic, redacted end-of-run summary before the test deadline.

### gNMI-1.31.2: Strict Wire-Type & Domain Invariant Validation

For each returned update across the 9 domains (`system`, `platform`,
`transceiver`, `interfaces`, `lacp`, `ha_groups`, `bgp`, `nat`, `lldp`):

* Enforce exact gNMI `TypedValue` oneof matching OpenConfig YANG (e.g.,
  `uint_val` for unsigned integers, rejecting `int_val`/`string_val`;
  `double_val` for `decimal64`, rejecting deprecated `float_val`/`decimal_val`
  and `NaN`/`±Inf`; valid UTF-8 for `string_val`).
* Allow empty `""` on schema-legal optional `type string` metadata leaves
  (`description`, `software-version`, `serial-no`, `part-no`, `mfg-name`,
  `port-description`, `system-description`); fail strictly on empty
  `identityref`, enum, key-name, or identifier leaves.
* Enforce strict `oc-yang:mac-address` (`^[0-9a-fA-F]{2}(:[0-9a-fA-F]{2}){5}$`),
  non-empty `oc-yang:phys-address`, `oc-inet:ip-address` / `ipv4-address` /
  `ipv6-address` (across direct leaves, container child leaves and leaf-lists,
  local leafrefs, and IP-typed list keys, with no zone identifier and automatic
  redaction), BGP `local-address` union (when an IP address, must match the
  `neighbor-address` IPv4/IPv6 family with no zone identifier; otherwise must
  match an observed DUT interface under `/interfaces/interface[name=...]`, or
  fail unconditionally when `-gnmi_bgp_local_addr_ip_only=true`), integer
  sub-widths (`percentage` `0..100`, IPv4 `prefix-length` `0..32`, IPv6
  `prefix-length` `0..128`, `uint16`, `uint32`), and compiled
  `ondatra/gnmi/oc` enum/identity sets with module-qualified prefixes.
* Also execute 6 container subscriptions (`/system/state`,
  `/components/component/storage`, `/components/component[name=chassis]/state`,
  `/components/component[name=*]/state/temperature`,
  `/interfaces/interface/subinterfaces/subinterface`,
  `/lacp/interfaces/interface/members/member/state`) and validate every emitted
  child leaf against `ondatra/gnmi/oc`.
* Keyed query variants exercised in code:
  * `/system/cpus/cpu[index=0]/state/total/instant` and `[index=ALL]`
  * `/components/component/transceiver/thresholds/threshold[severity=WARNING]`
    and `[severity=CRITICAL]` for both `input-power-lower` and
    `input-power-upper`.

### gNMI-1.31.3: Cross-Leaf & Global Invariants

* All 7 required component identities (`CHASSIS`, `STORAGE`, `FAN`,
  `POWER_SUPPLY`, `SENSOR`, `PORT`, `OPERATING_SYSTEM`) appear under
  `/components/component/state/type`.
* Mount-point capacity: `utilized <= size` per mount point.
* Component memory capacity: `utilized <= available` per component
  (`openconfig-platform.yang` defines `available` as installed/allocated bytes).
* Transceiver optical input-power threshold ordering (direction-aware):
  `lower_crit <= lower_warn <= upper_warn <= upper_crit`.

#### Canonical OC

This test does not modify device configuration; no config payload is pushed to the DUT:

```json
{}
```

### Related Tests

* `gNMI-1.28` (`feature/gnmi/tests/telemetry_interfaces_test`) — config-mutating
  interface validation test.
* `HA-1.0` (`feature/ha_groups/tests/telemetry_high_availability_test`) — two-DUT
  config-mutating HA failover telemetry test.

## OpenConfig Path and RPC Coverage

```yaml
paths:
  # System
  /system/alarms/alarm/state/resource:
  /system/cpus/cpu/state/total/instant:
  /system/mount-points/mount-point/state/size:
  /system/mount-points/mount-point/state/utilized:
  /system/processes/process/state/cpu-utilization:
  /system/state/hostname:
  /system/state/up-time:

  # Platform & Components
  /components/component/state/description:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/memory/available:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/memory/utilized:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/mfg-name:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/name:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/oper-status:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/part-no:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/serial-no:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/software-version:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]
  /components/component/state/temperature/instant:
    platform_type: ["SENSOR"]
  /components/component/state/type:
    platform_type: ["CHASSIS", "FAN", "OPERATING_SYSTEM", "PORT", "POWER_SUPPLY", "SENSOR", "STORAGE"]

  # Transceivers
  /components/component/transceiver/physical-channels/channel/state/input-power/instant:
    platform_type: ["TRANSCEIVER"]
  /components/component/transceiver/thresholds/threshold/state/input-power-lower:
    platform_type: ["TRANSCEIVER"]
  /components/component/transceiver/thresholds/threshold/state/input-power-upper:
    platform_type: ["TRANSCEIVER"]

  # Interfaces & Subinterfaces
  /interfaces/interface/ethernet/state/hw-mac-address:
  /interfaces/interface/ethernet/state/mac-address:
  /interfaces/interface/ethernet/state/port-speed:
  /interfaces/interface/state/admin-status:
  /interfaces/interface/state/counters/in-broadcast-pkts:
  /interfaces/interface/state/counters/in-discards:
  /interfaces/interface/state/counters/in-errors:
  /interfaces/interface/state/counters/in-multicast-pkts:
  /interfaces/interface/state/counters/in-octets:
  /interfaces/interface/state/counters/in-unicast-pkts:
  /interfaces/interface/state/counters/out-broadcast-pkts:
  /interfaces/interface/state/counters/out-discards:
  /interfaces/interface/state/counters/out-errors:
  /interfaces/interface/state/counters/out-multicast-pkts:
  /interfaces/interface/state/counters/out-octets:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/state/description:
  /interfaces/interface/state/ifindex:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/state/type:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv4/neighbors/neighbor/state/link-layer-address:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/state/description:
  /interfaces/interface/subinterfaces/subinterface/state/ifindex:
  /interfaces/interface/subinterfaces/subinterface/state/oper-status:

  # LACP
  /lacp/interfaces/interface/members/member/state/distributing:
  /lacp/interfaces/interface/members/member/state/oper-key:
  /lacp/interfaces/interface/members/member/state/partner-id:
  /lacp/interfaces/interface/members/member/state/partner-key:
  /lacp/interfaces/interface/members/member/state/partner-port-num:
  /lacp/interfaces/interface/members/member/state/port-num:
  /lacp/interfaces/interface/members/member/state/system-id:

  # High Availability
  /ha-groups/ha-group/state/ha-mode:
  /ha-groups/ha-group/state/ha-state:

  # BGP
  /network-instances/network-instance/protocols/protocol/bgp/global/state/as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/enabled:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/neighbor-address:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/peer-as:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/state/session-state:
  /network-instances/network-instance/protocols/protocol/bgp/neighbors/neighbor/transport/state/local-address:

  # NAT
  /nat/state/counters/total-translation-failures:

  # LLDP
  /lldp/interfaces/interface/neighbors/neighbor/state/chassis-id:
  /lldp/interfaces/interface/neighbors/neighbor/state/chassis-id-type:
  /lldp/interfaces/interface/neighbors/neighbor/state/port-id:
  /lldp/interfaces/interface/neighbors/neighbor/state/port-id-type:
  /lldp/interfaces/interface/neighbors/neighbor/state/system-name:
  /lldp/interfaces/interface/state/port-description:
  /lldp/state/chassis-id:
  /lldp/state/chassis-id-type:
  /lldp/state/system-description:
  /lldp/state/system-name:

  # Note: Container subscriptions (/system/state, /components/component/storage,
  # /components/component[name=chassis]/state, /components/component[name=*]/state/temperature,
  # /interfaces/interface/subinterfaces/subinterface,
  # /lacp/interfaces/interface/members/member/state) are omitted above because
  # validate_readme_spec permits leaf and leaf-list paths only.

rpcs:
  gnmi:
    gNMI.Subscribe:
```
## Cleanup

No cleanup is required as this test is strictly read-only and does not modify any device configuration or state.
