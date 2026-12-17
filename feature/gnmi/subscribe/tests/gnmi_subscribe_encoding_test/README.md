# gNMI-1.32: gNMI Subscribe Default Encoding and Path Wire Conformance

## Summary

This test validates two parts of the `gNMI.Subscribe` contract that a client
relies on before it can trust any telemetry value that it receives:

*   **Negotiation of the default `SubscriptionList.encoding`.** In the upstream
    [`gnmi.proto`][gnmi-proto], `enum Encoding` starts with `JSON = 0`. proto3
    does not serialize a field that holds its default value, so a
    `SubscriptionList` that sets `encoding` to `JSON` and a `SubscriptionList`
    that does not set `encoding` at all are identical on the wire. Both request
    `JSON`, as the [gNMI specification][gnmi-spec] requires when the client
    does not specify an encoding (Section 3.2). Section 2.3 maps `JSON` to the
    `TypedValue.json_val` field. A target that implements `JSON` must therefore
    send every value in `json_val`. A target that does not implement `JSON` must
    reject the subscription with an error status, in the same way that Section
    3.3.1 requires `Unimplemented` for a `GetRequest` with an unsupported
    `encoding`. A target that accepts the subscription and silently sends the
    values in another encoding, for example in the scalar `TypedValue` fields
    that `PROTO` uses, gives the client data in a format that it did not ask
    for, and the client cannot detect the mismatch from the RPC status.
*   **Wire conformance of `gnmi.Path` and `gnmi.PathElem`.** `gnmi.Path`
    defines only the fields `element` (1, deprecated), `origin` (2), `elem` (3)
    and `target` (4). `gnmi.PathElem` defines only the fields `name` (1) and
    `key` (2). Any other field number in a `Notification.prefix`, in an
    `Update.path` or in a `delete` path is an implementation-internal field
    that leaked onto the wire. Standard protobuf decoders keep such fields as
    unknown fields, which inflates the payload size and the memory that the
    client needs for every notification. Strict decoders that reject unknown
    fields cannot decode the `SubscribeResponse` at all.

The test sends the same `ONCE` subscription twice: first with an explicitly
negotiated control encoding (gNMI-1.32.1), and then with `encoding` left at its
default (gNMI-1.32.2). Because the two requests differ only in the encoding,
any difference in the behavior of the DUT is caused by the encoding
negotiation. The subscription covers a leaf without list keys, a container under
one list key, and an IPv4 and an IPv6 address entry under three nested list
keys. This checks both address families and every depth of keyed `PathElem`,
which is where implementation-internal key annotations would appear.

The specification also states that both the client and the target must support
the `JSON` encoding as a minimum (Section 2.3.1). This test does not enforce
that statement: it accepts a target that rejects `JSON` with an error status,
because the defect that it targets is a silent fallback to another encoding,
not the absence of `JSON` support.

[gnmi-proto]: https://github.com/openconfig/gnmi/blob/master/proto/gnmi/gnmi.proto
[gnmi-spec]: https://github.com/openconfig/reference/blob/master/rpc/gnmi/gnmi-specification.md

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

The test only uses the gNMI service of one DUT. No ATE and no DUT ports are
required, and no traffic is sent. The only configuration changes are optional:
a loopback interface with its addresses and its assignment to the default
network instance, or enabling an existing disabled loopback interface. The
cleanup reverts every change.

## Procedure

### Test environment setup

#### Test parameters

The subtests refer to these parameters by name.

*   gNMI client: the test client connects to the DUT gNMI server with the
    address, port, TLS settings and credentials of the testbed.
*   `LOOPBACK_INTF`: the loopback interface of the DUT with index `0`, for
    example `Loopback0` or `lo0`, depending on the interface naming of the DUT.
    Index `0` is used because it is the only loopback index that every target
    supports.
*   `DEFAULT_NI`: the default network instance of the DUT, the network
    instance of type `DEFAULT_INSTANCE`, named `DEFAULT`. A subinterface that
    the test creates is explicitly assigned to this network instance.
*   `LOOPBACK_IPV4`: the IPv4 address of subinterface `0` of `LOOPBACK_INTF`,
    and `LOOPBACK_IPV4_LEN` its prefix length. Either an address that already
    exists on the DUT, or `192.0.2.132` with prefix length `32`, which the test
    adds (see setup step 2).
*   `LOOPBACK_IPV6`: the IPv6 address of subinterface `0` of `LOOPBACK_INTF`,
    and `LOOPBACK_IPV6_LEN` its prefix length. Either an address that already
    exists on the DUT, or `2001:db8::132` with prefix length `128`, which the
    test adds (see setup step 2).
*   `CONTROL_ENCODING`: `PROTO` if it is listed in
    `CapabilityResponse.supported_encodings`, otherwise `JSON_IETF`. The test
    fails if neither encoding is listed.
*   `RPC_DEADLINE`: 30 seconds. The client deadline of every
    `gNMI.Capabilities`, `gNMI.Set` and `gNMI.Subscribe` RPC of the test,
    counted from opening the RPC. The test fails at the current step if an RPC
    does not complete within this limit.
*   `STATE_LIMIT`: 60 seconds. The maximum time for a configuration change to
    be reflected in the state paths of the DUT, in setup step 3 and in the
    cleanup.

The client never waits with a fixed sleep. Every wait ends on a specific gNMI
response, on RPC termination, or on one of the limits above.

#### Setup steps

1.  Send a `gNMI.Capabilities` request and select `CONTROL_ENCODING`. Record
    whether `JSON` is listed in `supported_encodings`, for the test log only.
    This value does not change the pass criteria.
2.  Prepare `LOOPBACK_INTF` so that it is administratively enabled and has
    exactly known IPv4 and IPv6 address entries. Existing configuration is
    kept, and every change that the test makes is recorded so that the cleanup
    reverts it:
    1.  Read `/interfaces/interface[name=LOOPBACK_INTF]/state/name`,
        `/interfaces/interface[name=LOOPBACK_INTF]/state/enabled`,
        `/interfaces/interface[name=LOOPBACK_INTF]/subinterfaces/subinterface[index=0]/state/index`,
        and the `ip` and `prefix-length` leaves of
        `/interfaces/interface[name=LOOPBACK_INTF]/subinterfaces/subinterface[index=0]/ipv4/addresses/address[ip=*]/state`
        and of the corresponding `ipv6` path, each with a `ONCE` subscription
        that uses `CONTROL_ENCODING`. A read that returns no `update`, or that
        the DUT ends with gRPC status `NOT_FOUND`, means that the entry does not
        exist.
    2.  If the IPv4 read returns at least one address, record the lowest
        address in lexicographic order as `LOOPBACK_IPV4` with its prefix
        length as `LOOPBACK_IPV4_LEN`. Otherwise, set `LOOPBACK_IPV4` to
        `192.0.2.132` and `LOOPBACK_IPV4_LEN` to `32`, and record that the test
        adds this address. Apply the same rule to IPv6 with `2001:db8::132` and
        prefix length `128`.
    3.  If any entry has to be added, or if `LOOPBACK_INTF` exists with
        `state/enabled` set to `false`, send one `gNMI.Set` request with
        `update` operations. `update` is used instead of `replace` so that any
        configuration that already exists on the interface is kept. The
        request contains only the parts that apply:
        *   If `LOOPBACK_INTF` does not exist: the interface, with
            `/interfaces/interface/config/name` set to `LOOPBACK_INTF`,
            `/interfaces/interface/config/type` set to `softwareLoopback` and
            `/interfaces/interface/config/enabled` set to `true`.
        *   If `LOOPBACK_INTF` exists and is disabled:
            `/interfaces/interface[name=LOOPBACK_INTF]/config/enabled` set to
            `true`. Without this change, the interface cannot reach the
            operational status `UP` that setup step 3 waits for.
        *   If subinterface `0` does not exist: subinterface `0`, and its
            explicit assignment to `DEFAULT_NI` with
            `/network-instances/network-instance[name=DEFAULT_NI]/interfaces/interface[id=LOOPBACK_INTF.0]/config/id`
            set to `LOOPBACK_INTF.0`, `config/interface` set to
            `LOOPBACK_INTF` and `config/subinterface` set to `0`. The
            network-instance assignment of an existing subinterface `0` is not
            changed.
        *   The IPv4 and IPv6 address entries that do not exist yet.

        Record each of these changes for the cleanup. The Canonical OC section
        below shows the configuration for a DUT on which nothing exists yet.
3.  Start a gNMI watch with a limit of `STATE_LIMIT`. The watch ends when the
    DUT reports `/interfaces/interface[name=LOOPBACK_INTF]/state/oper-status`
    as `UP`, and reports `LOOPBACK_IPV4` with `LOOPBACK_IPV4_LEN` and
    `LOOPBACK_IPV6` with `LOOPBACK_IPV6_LEN` in the `state` containers of the
    address entries. The test fails if the limit expires first.

#### Shared definitions

*   **Subscription list `SUBLIST-ENC`**: a `SubscriptionList` with these
    fields. The two subtests send it unchanged, except for `encoding`.
    *   `mode`: `ONCE`.
    *   `prefix`: `origin` set to `openconfig`, and `target` set to the same
        target value that the test framework uses for its own gNMI requests to
        the DUT.
    *   `updates_only` and `allow_aggregation`: not set (`false`). `use_models`:
        not set.
    *   `encoding`: set by each subtest.
    *   4 `Subscription` messages, with paths relative to the prefix:
        *   `S-HOST`: `/system/state/hostname`, a leaf without list keys.
        *   `S-INTF`: `/interfaces/interface[name=LOOPBACK_INTF]/state`, a
            container under one list key.
        *   `S-IPV4`:
            `/interfaces/interface[name=LOOPBACK_INTF]/subinterfaces/subinterface[index=0]/ipv4/addresses/address[ip=LOOPBACK_IPV4]/state`,
            a container under three nested list keys.
        *   `S-IPV6`:
            `/interfaces/interface[name=LOOPBACK_INTF]/subinterfaces/subinterface[index=0]/ipv6/addresses/address[ip=LOOPBACK_IPV6]/state`,
            the IPv6 counterpart of `S-IPV4`.
*   **Run procedure for `SUBLIST-ENC`**: open a new `gNMI.Subscribe` RPC with
    the client deadline `RPC_DEADLINE`, and send one `SubscribeRequest` with
    `subscribe` set to `SUBLIST-ENC`. Do not cancel the RPC from the client.
    Receive until the DUT terminates the RPC or `RPC_DEADLINE` expires. For
    each `update`, build the full path from `Notification.prefix` and
    `Update.path`, and assign the `update` to the subscription whose path
    contains it, including the list keys. Record every `SubscribeResponse` in
    order, the gRPC status and message at termination, and the `TypedValue`
    field that each `Update.val` uses.
*   **Expected values**: the leaves that each subtest compares. Other leaves
    that the DUT returns under the subscribed containers are allowed and are
    not compared.
    *   `S-HOST`: `/system/state/hostname` is a non-empty string.
    *   `S-INTF`: `/interfaces/interface[name=LOOPBACK_INTF]/state/name` is
        `LOOPBACK_INTF`, and
        `/interfaces/interface[name=LOOPBACK_INTF]/state/oper-status` is `UP`.
    *   `S-IPV4`: the `state/ip` leaf of the address entry is `LOOPBACK_IPV4`,
        and its `state/prefix-length` leaf is `LOOPBACK_IPV4_LEN`.
    *   `S-IPV6`: the `state/ip` leaf of the address entry is `LOOPBACK_IPV6`,
        and its `state/prefix-length` leaf is `LOOPBACK_IPV6_LEN`.
*   **Path wire-field check**: decode every `SubscribeResponse` with the
    upstream `gnmi.proto`, and examine `Notification.prefix`, the `path` of
    every `Update` in `Notification.update`, and every `Path` in
    `Notification.delete`. The check passes if no `gnmi.Path` and no
    `gnmi.PathElem` in these messages carries an unknown field. This means
    that every `gnmi.Path` uses only the field numbers 1 to 4 and every
    `gnmi.PathElem` uses only the field numbers 1 and 2. For example, in Go the
    unknown-field set `ProtoReflect().GetUnknown()` must be empty for every
    `gnmi.Path` and every `gnmi.PathElem`. This is equivalent to scanning the
    serialized bytes of these messages for other field numbers. When the check
    fails, log the number of occurrences per message type and field number,
    for example `Path` field 5, `PathElem` field 3 or `PathElem` field 4.

### gNMI-1.32.1 - Subscribe ONCE with the control encoding

This subtest establishes the reference behavior: the DUT must serve
`SUBLIST-ENC` correctly when the client requests an encoding that the DUT
advertises in its capabilities. It records the reference value of the hostname,
and it shows that the `gnmi.Path` and `gnmi.PathElem` messages are clean for an
explicitly negotiated encoding. A failure in gNMI-1.32.2 can only be attributed
to the default encoding if this subtest passes.

1.  Set `encoding` of `SUBLIST-ENC` to `CONTROL_ENCODING`.
2.  Run the run procedure for `SUBLIST-ENC`.
3.  Verify the response:
    *   The DUT sends at least one `update` for each of `S-HOST`, `S-INTF`,
        `S-IPV4` and `S-IPV6`, then exactly one `SubscribeResponse` with
        `sync_response` set to `true` after the last `update`, and then
        terminates the RPC with gRPC status `OK`.
    *   The compared leaves have the expected values. Record the value of
        `/system/state/hostname` as `HOSTNAME`.
    *   If `CONTROL_ENCODING` is `PROTO`, every `Update.val` uses one of the
        scalar fields of `TypedValue` (`string_val`, `int_val`, `uint_val`,
        `bool_val`, `bytes_val`, `double_val` or `leaflist_val`), and none uses
        `json_val` or `json_ietf_val`. If `CONTROL_ENCODING` is `JSON_IETF`,
        every `Update.val` uses `json_ietf_val`.
    *   The path wire-field check passes.

*   **Pass**: All verifications of step 3 succeed.
*   **Fail**: Any verification of step 3 does not succeed. This includes an RPC
    that is still open when `RPC_DEADLINE` expires (`DEADLINE_EXCEEDED`).

### gNMI-1.32.2 - Subscribe ONCE with the default encoding (JSON)

This subtest sends the same subscription with `encoding` left at its default,
which is how a client that does not set the field, or that explicitly selects
`JSON`, requests `JSON`. It verifies that the DUT either encodes the values as
requested or rejects the request, and never silently changes the encoding.

1.  Leave `encoding` of `SUBLIST-ENC` unset, so that the field is not
    serialized in the request. Setting it explicitly to `JSON` produces the same
    bytes on the wire.
2.  Run the run procedure for `SUBLIST-ENC`.
3.  Classify the result. Exactly one of these outcomes must apply:
    *   **Outcome A - JSON accepted**: the DUT sends at least one `update` for
        each of `S-HOST`, `S-INTF`, `S-IPV4` and `S-IPV6`, then exactly one
        `SubscribeResponse` with `sync_response` set to `true` after the last
        `update`, and then terminates the RPC with gRPC status `OK`. Every
        `Update.val` uses `json_val`, and none uses a scalar field of
        `TypedValue` or `json_ietf_val`. Each `json_val` is valid JSON as per
        RFC 7159. After decoding the JSON, the compared leaves have the
        expected values, and `/system/state/hostname` is `HOSTNAME`. If the DUT
        sends a container as one JSON object instead of one `update` per leaf,
        the compared leaves are looked up inside that object.
    *   **Outcome B - JSON rejected**: the DUT terminates the RPC with gRPC
        status `UNIMPLEMENTED` or `INVALID_ARGUMENT` within `RPC_DEADLINE`,
        without sending any `SubscribeResponse` that carries an `update`.
4.  Run the path wire-field check on every notification received in step 2,
    whatever the outcome of step 3. A run that fails step 3 then still reports
    any leaked `gnmi.Path` or `gnmi.PathElem` fields. With Outcome B the DUT
    sends no notification, so the check passes trivially.

*   **Pass**: Outcome A or Outcome B applies, and the path wire-field check
    passes.
*   **Fail**: Neither outcome applies, or the path wire-field check fails. This
    includes:
    *   An RPC that ends with gRPC status `OK` and has at least one
        `Update.val` in a scalar field of `TypedValue`, which is a silent
        fallback to `PROTO`, or in `json_ietf_val`.
    *   A notification whose `gnmi.Path` or `gnmi.PathElem` carries a field
        number outside the ranges of the path wire-field check, for example
        `Path` field 5 or `PathElem` fields 3 and 4.
    *   An RPC that ends with gRPC status `OK` without an `update` for one of
        the subscriptions, although gNMI-1.32.1 returned it.
    *   A missing `sync_response`.
    *   Any other gRPC status, for example `NOT_FOUND`, `INTERNAL` or
        `DEADLINE_EXCEEDED`.
    *   An RPC that sends `update` messages and then ends with an error status.

### Cleanup

Cleanup runs even if setup or a subtest fails, so that the DUT always returns to
its baseline state.

1.  Cancel every `Subscribe` RPC of the test that is still open.
2.  Revert every configuration change that setup step 2 made, in one
    `gNMI.Set` request. Skip this step if setup step 2 did not change
    anything. The request contains only the operations that apply, in this
    order:
    1.  If the test assigned subinterface `0` to `DEFAULT_NI`, `delete`
        `/network-instances/network-instance[name=DEFAULT_NI]/interfaces/interface[id=LOOPBACK_INTF.0]`.
        This assignment is removed first, because a target can reject the
        deletion of an interface that a network instance still references.
    2.  If the test created `LOOPBACK_INTF`, `delete`
        `/interfaces/interface[name=LOOPBACK_INTF]`. This also removes its
        subinterface and its address entries.
    3.  Otherwise, `delete` only the address entries that the test added, for
        example
        `/interfaces/interface[name=LOOPBACK_INTF]/subinterfaces/subinterface[index=0]/ipv4/addresses/address[ip=192.0.2.132]`
        and the corresponding `ipv6` entry for `2001:db8::132`, and `delete`
        subinterface `0` if the test created it. If the test enabled
        `LOOPBACK_INTF`, also `update`
        `/interfaces/interface[name=LOOPBACK_INTF]/config/enabled` to `false`.
3.  Start a gNMI watch with a limit of `STATE_LIMIT`. The watch ends when every
    entry that was deleted in step 2 is absent from the state paths of the DUT
    and, if the test enabled `LOOPBACK_INTF`,
    `/interfaces/interface[name=LOOPBACK_INTF]/state/enabled` is `false` again.
    The test fails if the limit expires first.

## Canonical OC

This configuration is applied only when `LOOPBACK_INTF`, its subinterface `0`
and its addresses do not exist on the DUT. It is shown here with `Loopback0` as
the name of `LOOPBACK_INTF` and `DEFAULT` as the name of `DEFAULT_NI`. When the
DUT already has a loopback address of an address family, the test uses that
address and does not apply the corresponding part of this configuration. When
subinterface `0` already exists, the test does not change its network-instance
assignment.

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
        "name": "Loopback0",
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
                        "ip": "192.0.2.132",
                        "prefix-length": 32
                      },
                      "ip": "192.0.2.132"
                    }
                  ]
                }
              },
              "ipv6": {
                "addresses": {
                  "address": [
                    {
                      "config": {
                        "ip": "2001:db8::132",
                        "prefix-length": 128
                      },
                      "ip": "2001:db8::132"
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
        "config": {
          "name": "DEFAULT"
        },
        "interfaces": {
          "interface": [
            {
              "config": {
                "id": "Loopback0.0",
                "interface": "Loopback0",
                "subinterface": 0
              },
              "id": "Loopback0.0"
            }
          ]
        },
        "name": "DEFAULT"
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## State paths subscribed with ONCE in gNMI-1.32.1 and gNMI-1.32.2 ##
  /system/state/hostname:
  /interfaces/interface/state/name:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/state/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/state/prefix-length:

  ## Paths used by the setup and the cleanup ##
  /interfaces/interface/state/enabled:
  /interfaces/interface/subinterfaces/subinterface/state/index:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:

rpcs:
  gnmi:
    gNMI.Capabilities:
    gNMI.Set:
      update: true
      delete: true
    gNMI.Subscribe:
      once: true
```

## Required DUT platform

*   FFF - fixed form factor
*   MFF - modular form factor
*   vRX - virtual router device
