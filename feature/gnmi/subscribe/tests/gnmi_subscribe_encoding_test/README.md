# gNMI-1.32: gNMI Subscribe Default Encoding and Path Wire Conformance

## Summary

This test validates two parts of the `gNMI.Subscribe` contract:

*   **Default encoding.** In [`gnmi.proto`][gnmi-proto], `enum Encoding` starts
    with `JSON = 0`, so a `SubscriptionList` that does not set `encoding`
    requests `JSON`. The [gNMI specification][gnmi-spec] maps `JSON` to the
    `TypedValue.json_val` field (Section 2.3), and requires an `Unimplemented`
    error for an unsupported encoding (Section 3.3.1). The DUT must therefore
    either send every value in `json_val`, or reject the subscription. It must
    not accept the subscription and silently send the values in the scalar
    `TypedValue` fields that `PROTO` uses.
*   **Path wire conformance.** `gnmi.Path` defines only the fields 1 to 4
    (`element`, `origin`, `elem`, `target`) and `gnmi.PathElem` only the fields
    1 and 2 (`name`, `key`). The paths in the notifications that the DUT sends
    must not carry any other field number, for example an
    implementation-internal annotation that leaked onto the wire.

| Check | Fails when the DUT |
| --- | --- |
| Value encoding check (gNMI-1.32.2) | accepts the default (`JSON`) encoding but sends `PROTO` scalar values |
| Path wire-field check (both subtests) | sends a `gnmi.Path` or `gnmi.PathElem` with an undefined field number |

The test sends the same `ONCE` subscription twice: with `encoding` set to
`PROTO` as the control (gNMI-1.32.1), and with `encoding` not set
(gNMI-1.32.2). The subscription covers a leaf without list keys
(`/system/state/hostname`) and a container under a keyed list entry
(`/interfaces/interface[name=<loopback>]/state`).

[gnmi-proto]: https://github.com/openconfig/gnmi/blob/master/proto/gnmi/gnmi.proto
[gnmi-spec]: https://github.com/openconfig/reference/blob/master/rpc/gnmi/gnmi-specification.md

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

The test only uses the gNMI service of one DUT. No ATE and no DUT ports are
required, and no traffic is sent.

## Procedure

### Test environment setup

#### Test parameters

*   `LOOPBACK_INTF`: the loopback interface of the DUT with index `0`, for
    example `Loopback0` or `lo0`, depending on the interface naming of the DUT.
    Index `0` is used because every target supports it.
*   `RPC_DEADLINE`: 30 seconds. The client deadline of every `gNMI.Set` and
    `gNMI.Subscribe` RPC of the test. The test fails at the current step if an
    RPC does not complete within this limit.
*   `STATE_LIMIT`: 60 seconds. The limit of every gNMI watch in the setup and
    the cleanup.

#### Setup steps

The test uses `LOOPBACK_INTF` as it is when it already exists, and creates it
only when it does not exist. It never changes or deletes a loopback interface
that existed before the test.

1.  Read `/interfaces/interface[name=LOOPBACK_INTF]/state` with a `ONCE`
    subscription that uses `encoding` `PROTO`. `LOOPBACK_INTF` exists if the
    DUT returns at least one leaf under this container. Only a read that
    returns no `update`, or that the DUT ends with gRPC status `NOT_FOUND`,
    means that `LOOPBACK_INTF` does not exist.
2.  If `LOOPBACK_INTF` does not exist:
    1.  Send one `gNMI.Set` request with an `update` operation that sets
        `/interfaces/interface[name=LOOPBACK_INTF]/config/name` to
        `LOOPBACK_INTF`, `config/type` to `softwareLoopback` and
        `config/enabled` to `true`. Record that the test created
        `LOOPBACK_INTF`.
    2.  Start a gNMI watch (a `STREAM` subscription) on
        `/interfaces/interface[name=LOOPBACK_INTF]/state/name` with a limit of
        `STATE_LIMIT`. The watch ends when the DUT reports the value
        `LOOPBACK_INTF`. The test fails if the limit expires first.

#### Shared definitions

*   **Subscription list `SUBLIST-ENC`**: a `SubscriptionList` with these
    fields. The two subtests send it unchanged, except for `encoding`.
    *   `mode`: `ONCE`.
    *   `prefix`: `origin` set to `openconfig`, and `target` set to the same
        target value that the test framework uses for its own gNMI requests to
        the DUT.
    *   `updates_only`, `allow_aggregation` and `use_models`: not set.
    *   2 `Subscription` messages, with paths relative to the prefix:
        *   `S-HOST`: `/system/state/hostname`.
        *   `S-INTF`: `/interfaces/interface[name=LOOPBACK_INTF]/state`.
*   **Run procedure for `SUBLIST-ENC`**: open a new `gNMI.Subscribe` RPC with
    the client deadline `RPC_DEADLINE`, send one `SubscribeRequest` with
    `subscribe` set to `SUBLIST-ENC`, and receive until the DUT terminates the
    RPC or `RPC_DEADLINE` expires. Do not cancel the RPC from the client.
    Record every `SubscribeResponse`, the gRPC status at termination, and the
    `TypedValue` field that each `Update.val` uses. Assign each `update` to
    `S-HOST` or `S-INTF` by its full path (`Notification.prefix` followed by
    `Update.path`).
*   **Compared leaves**: the subtests compare only these two leaves. Other
    leaves that the DUT returns under `S-INTF` are allowed and are not compared.
    *   `/system/state/hostname`.
    *   `/interfaces/interface[name=LOOPBACK_INTF]/state/name`, which must be
        `LOOPBACK_INTF`.
*   **Path wire-field check**: examine `Notification.prefix`, the `path` of
    every `Update`, and every `Path` in `Notification.delete` of every received
    notification. The check passes if every `gnmi.Path` carries only the field
    numbers 1 to 4 and every `gnmi.PathElem` carries only the field numbers 1
    and 2. In other words, no `gnmi.Path` and no `gnmi.PathElem` may contain an
    unknown field after decoding with the upstream `gnmi.proto`. When the check
    fails, log the number of occurrences per message type and field number,
    for example `Path` field 5, `PathElem` field 3 or `PathElem` field 4.

#### Notes for the implementation

*   Send the requests of gNMI-1.32.1 and gNMI-1.32.2 with a raw gNMI client.
    Client libraries that always set `encoding`, or that decode values into
    typed structures, hide the `TypedValue` field that the DUT used and the
    unknown fields of the received paths. In Go, the unknown fields of a decoded
    message are available with `ProtoReflect().GetUnknown()`.
*   No deviation may skip or relax gNMI-1.32.2 or the path wire-field check. A
    DUT that silently falls back to `PROTO`, or that sends undefined path
    fields, must fail.

### gNMI-1.32.1 - Subscribe ONCE with encoding PROTO (control)

This subtest records the reference value of the hostname and shows that the DUT
serves `SUBLIST-ENC` correctly when the encoding is set explicitly. A failure in
gNMI-1.32.2 is only attributed to the default encoding if this subtest passes.

1.  Set `encoding` of `SUBLIST-ENC` to `PROTO`.
2.  Run the run procedure for `SUBLIST-ENC`.
3.  Verify the response:
    *   The DUT sends at least one `update` for `S-HOST` and for `S-INTF`, then
        exactly one `SubscribeResponse` with `sync_response` set to `true`, and
        then terminates the RPC with gRPC status `OK`.
    *   Every `Update.val` uses a scalar field of `TypedValue` (`string_val`,
        `int_val`, `uint_val`, `bool_val`, `bytes_val`, `double_val` or
        `leaflist_val`). No `Update.val` uses `json_val` or `json_ietf_val`.
    *   `/system/state/hostname` is a non-empty string. Record it as `HOSTNAME`.
    *   `/interfaces/interface[name=LOOPBACK_INTF]/state/name` is
        `LOOPBACK_INTF`.
    *   The path wire-field check passes.

*   **Pass**: All verifications of step 3 succeed.
*   **Fail**: Any verification of step 3 does not succeed.

### gNMI-1.32.2 - Subscribe ONCE with encoding not set (JSON)

This subtest sends the same subscription without `encoding`. proto3 does not
serialize a field that has its default value, so this request is identical on
the wire to a request with `encoding` set to `JSON`. Rejecting `JSON` is
accepted. Silently changing the encoding is not.

1.  Leave `encoding` of `SUBLIST-ENC` unset.
2.  Run the run procedure for `SUBLIST-ENC`.
3.  Exactly one of these outcomes must apply:
    *   **Outcome A - JSON accepted**: the DUT sends at least one `update` for
        `S-HOST` and for `S-INTF`, then exactly one `SubscribeResponse` with
        `sync_response` set to `true`, and then terminates the RPC with gRPC
        status `OK`. Every `Update.val` uses `json_val` and contains valid JSON
        as per RFC 7159. No `Update.val` uses a scalar field of `TypedValue` or
        `json_ietf_val`. After decoding the JSON, `/system/state/hostname` is
        `HOSTNAME`, and `/interfaces/interface[name=LOOPBACK_INTF]/state/name`
        is `LOOPBACK_INTF`. If the DUT sends the `state` container of `S-INTF`
        as one JSON object instead of one `update` per leaf, read `name` from
        that object. Its member name can have a module prefix, for example
        `openconfig-interfaces:name`.
    *   **Outcome B - JSON rejected**: the DUT terminates the RPC with gRPC
        status `UNIMPLEMENTED` or `INVALID_ARGUMENT`, without sending any
        `SubscribeResponse` that carries an `update`.
4.  Run the path wire-field check on every notification received in step 2,
    whatever the outcome of step 3.

*   **Pass**: Outcome A or Outcome B applies, and the path wire-field check
    passes.
*   **Fail**: Any of these:
    *   The RPC ends with gRPC status `OK` and at least one `Update.val` uses a
        scalar field of `TypedValue` (`string_val`, `uint_val`, `bool_val` or
        another `PROTO` field) or `json_ietf_val`.
    *   A received `gnmi.Path` or `gnmi.PathElem` carries an undefined field
        number, for example `Path` field 5 or `PathElem` fields 3 and 4.
    *   The RPC ends with gRPC status `OK` without an `update` for `S-HOST` or
        `S-INTF`, or without a `sync_response`.
    *   The RPC ends with any other gRPC status, for example `NOT_FOUND`,
        `INTERNAL` or `DEADLINE_EXCEEDED`.
    *   The DUT sends `update` messages and then ends the RPC with an error
        status.

### Cleanup

Cleanup runs even if the setup or a subtest fails.

1.  Cancel every `Subscribe` RPC of the test that is still open.
2.  Only if the test created `LOOPBACK_INTF` in setup step 2: send a
    `gNMI.Set` request that deletes
    `/interfaces/interface[name=LOOPBACK_INTF]`, and start a gNMI watch on
    `/interfaces/interface[name=LOOPBACK_INTF]/state/name` with a limit of
    `STATE_LIMIT`. The watch ends when the leaf is no longer present. The test
    fails if the limit expires first.

## Canonical OC

This configuration is applied only when `LOOPBACK_INTF` does not exist on the
DUT. It is shown here with `Loopback0` as the name of `LOOPBACK_INTF`.

```json
{
  "interfaces": {
    "interface": [
      {
        "config": {
          "enabled": true,
          "name": "Loopback0",
          "type": "softwareLoopback"
        },
        "name": "Loopback0"
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## State paths read by gNMI-1.32.1 and gNMI-1.32.2 ##
  /system/state/hostname:
  /interfaces/interface/state/name:

  ## Config paths used by the setup and the cleanup ##
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:

rpcs:
  gnmi:
    gNMI.Set:
      update: true
      delete: true
    gNMI.Subscribe:
      once: true
      stream: true
```

## Required DUT platform

*   FFF - fixed form factor
*   MFF - modular form factor
*   vRX - virtual router device
