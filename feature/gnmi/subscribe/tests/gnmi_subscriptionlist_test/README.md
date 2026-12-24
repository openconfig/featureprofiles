# gNMI-2: gnmi_subscriptionlist_test

## Summary

This test validates how the DUT gNMI server processes the `SubscriptionList`
message of the `gNMI.Subscribe` RPC and enforces the `Subscribe` RPC state
machine. The test verifies that the DUT:

*   Accepts a single `SubscribeRequest` whose `SubscriptionList` carries many
    `Subscription` messages with a different `SubscriptionMode` per path, sends
    an `update` for the required paths listed in gNMI-2.1, and then sends a
    `SubscribeResponse` with `sync_response` set to `true` (gNMI-2.1).
*   Honors a change of the per-path `SubscriptionMode`, including the
    `sample_interval` of `SAMPLE` subscriptions (gNMI-2.2).
*   Rejects a `SubscriptionList` that contains zero `Subscription` messages in
    `ONCE`, `STREAM` and `POLL` mode (gNMI-2.3).
*   Keeps reading client messages on a `STREAM` subscription after the initial
    `sync_response`, and rejects a `Poll` message on that subscription
    (gNMI-2.4).
*   Rejects a `Subscribe` RPC whose first message is not a `SubscriptionList`
    (gNMI-2.5).
*   Keeps serving all other active subscriptions while it rejects invalid
    requests.

The [gNMI Specification][gnmi-spec] describes the `subscription` field of the
`SubscriptionList` as the set of paths of the subscription (Section 3.5.1.2),
and describes the `Poll` message only for subscriptions whose
`SubscriptionList.mode` is `POLL` (Section 3.5.1.5.3). This test requires the
DUT to terminate a request that breaks these rules with a gRPC error status. A
DUT that accepts an empty `SubscriptionList` returns what looks like a valid but
empty telemetry snapshot, which hides client defects. A DUT that stops reading
the client side of a `STREAM` subscription leaves the RPC open until the client
deadline expires, so the client never learns about its protocol violation and
server resources stay allocated.

[gnmi-spec]: https://github.com/openconfig/reference/blob/master/rpc/gnmi/gnmi-specification.md

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

The test only uses the gNMI service of one DUT. No ATE and no DUT ports are
required, and no traffic is sent.

The DUT must meet these requirements, which the topology file does not express:

*   The gNMI server must accept at least 5 concurrent `Subscribe` RPCs from the
    test client: the 4 sentinels plus the RPC under test.
*   The test credentials must allow `gNMI.Set` on `/system/config/motd-banner`.
*   The DUT must send `ON_CHANGE` updates for `/system/state/motd-banner`.
    Setup step 5 verifies this before any subtest runs.

## Procedure

### Test environment setup

#### Test parameters

The subtests refer to these parameters by name.

*   gNMI client: the test client connects to the DUT gNMI server with the
    address, port, TLS settings and credentials of the testbed.
*   Path `origin`: `openconfig` on every subscribed path.
*   `SubscriptionList.prefix`: only `target` is set, to the same target value
    that the test framework uses for its own gNMI requests to the DUT.
*   `SubscriptionList.encoding`: `PROTO` if it is listed in
    `CapabilityResponse.supported_encodings`, otherwise `JSON_IETF`. The test
    fails if neither encoding is listed. If the `gNMI.Capabilities` RPC returns
    gRPC status `UNIMPLEMENTED`, `PROTO` is used.
*   `SubscriptionList.updates_only`: `false`.
*   List keys in subscribed paths: the wildcard `*` for every key, for example
    `/interfaces/interface[name=*]/state/oper-status`.
*   `SYNC_LIMIT`: 300 seconds. The maximum time from sending a
    `SubscriptionList` to receiving its `sync_response` in gNMI-2.1 and
    gNMI-2.2.
*   `CONTROL_LIMIT`: 30 seconds. The client deadline of every
    `gNMI.Capabilities` RPC, every `ONCE` read of a single leaf and every
    `gNMI.Set` RPC in the setup, the shared check procedures and the cleanup.
    The test fails at the current step if one of these RPCs does not complete
    within this limit.
*   `WILDCARD_READ_LIMIT`: 60 seconds. The client deadline of every `ONCE`
    read over all interfaces or all components in setup step 2. The size of
    these responses grows with the number of interfaces and components of the
    DUT, so a modular form factor DUT needs more time than a single leaf read.
    The test fails at the current step if one of these reads does not complete
    within this limit.
*   `RPC_DEADLINE`: 20 seconds. The client deadline of every RPC opened by the
    shared check procedures and gNMI-2.4, counted from opening the RPC.
*   `REJECT_DEADLINE`: 10 seconds. The client deadline of every RPC in
    gNMI-2.3 step 2 and gNMI-2.5 step 1, counted from opening the RPC. A
    compliant DUT terminates these RPCs within `RESPONSE_LIMIT`, so 10 seconds
    leaves twice that margin before the RPC is treated as hanging.
*   `RESPONSE_LIMIT`: 5 seconds. The maximum time for the DUT to send the
    `sync_response` of a valid request in the shared check procedures and
    gNMI-2.4, and to terminate an RPC after an invalid message is sent.
*   `SAMPLE_INTERVAL`: 10 seconds (10000000000 nanoseconds). The
    `sample_interval` of every `SAMPLE` subscription.
*   `REPEAT`: 10 repetitions per request type in gNMI-2.3 and gNMI-2.4, and 5
    repetitions per request type in gNMI-2.5.
*   Sentinel subscriptions: 4 concurrent `STREAM` subscriptions that stay open
    for the whole test. They show that rejecting an invalid request on one RPC
    does not affect other RPCs, while keeping the number of extra concurrent
    streams small.
*   `motd-banner` values: when the test sets the banner, it adds any delimiter
    characters that the DUT requires at the start and at the end of the text.
    The text of the values set by the test does not contain these delimiter
    characters. Values are compared after this normalization: remove leading
    and trailing whitespace, remove the delimiter characters at the start and
    at the end of the value if present, and remove leading and trailing
    whitespace again. Delimiter characters inside the text, for example in an
    existing banner, are kept.
*   `in-octets` updates: a `SubscribeResponse` contains an `update` for
    `/interfaces/interface/state/counters/in-octets` of an interface if it
    carries this leaf for that interface, either as its own `update` or
    inside an `update` for the `counters` container of that interface.
*   Deprecated `SubscribeResponse.error` field: a `SubscribeResponse` that
    carries only this field is not counted as a received message. Only the
    gRPC status of the RPC is evaluated.
*   Total test duration limit: 60 minutes. The test fails if it runs longer.
    If every RPC runs into its limit, the test takes about 38 minutes.

The client never waits with a fixed sleep. Every wait ends on a specific gNMI
response, on RPC termination, or on one of the limits above.

#### Setup steps

1.  Send a `gNMI.Capabilities` request and select the encoding.
2.  Read the following baseline values, each with a `ONCE` subscription.
    `gNMI.Get` is not used, because not every gNMI server implements it, and
    because a target may answer a wildcard `gNMI.Get` with one JSON value at
    the parent path.
    *   `/system/state/hostname`. The value must be a non-empty string. Record
        it as `HOSTNAME`.
    *   `/system/config/motd-banner`. Record the value as `ORIGINAL_MOTD`, or
        record that the leaf is not present.
    *   `/system/state/motd-banner`. Record the value as `ORIGINAL_MOTD_STATE`,
        or record that the leaf is not present. Cleanup step 3 compares the
        restored state with this value, because the format of the config and
        state values can differ.
    *   `/interfaces/interface[name=*]/state/type` in one request.
    *   `/interfaces/interface[name=*]/state/name`. Record as `INTF_LIST` the
        names of the interfaces with the type `ethernetCsmacd`
        (`iana-if-type:ethernetCsmacd`, with or without the module prefix), so
        that internal and pseudo interfaces, which may not report status
        leaves, are not required in gNMI-2.1 step 3. If no interface has this
        type, record all names. Record the length of `INTF_LIST` as `N_INTF`.
        `N_INTF` must be at least 1.
    *   `/interfaces/interface[name=*]/state/counters/in-octets` in one
        request. If no interface returns a value, or if the DUT is known to
        report interface counters only for a subscription to the `counters`
        container, read `/interfaces/interface[name=*]/state/counters` in one
        request instead and use the `in-octets` leaves of the result. Some
        targets answer a `ONCE` read of a counter leaf but stream the counters
        only for a subscription to the container. Record the path used as
        `IN_OCTETS_SUB`.
        Record as `INTF_A` the first interface in `INTF_LIST`, in
        lexicographic order, that returns an `in-octets` value, so that
        gNMI-2.2 measures a physical Ethernet interface rather than a
        loopback, aggregate or other logical interface. If no interface in
        `INTF_LIST` returns a value, use the first interface name in
        lexicographic order that returns an `in-octets` value. The test fails
        if no interface returns a value with either path.
    *   `/components/component[name=*]/state/type`. If at least 2 components
        have the type `CONTROLLER_CARD`
        (`openconfig-platform-types:CONTROLLER_CARD`, with or without the
        module prefix), the DUT is treated as MFF. Otherwise, it is treated as
        FFF or vRX. The threshold is 2 because a fixed form factor DUT can
        report one `CONTROLLER_CARD` component.
3.  Use `gNMI.Set` with `replace` to set `/system/config/motd-banner` to
    `gNMI-2 baseline`. Run the motd-banner state check with value
    `gNMI-2 baseline`.
4.  Open 4 `Subscribe` RPCs named `SENTINEL-1` to `SENTINEL-4`, without a
    client deadline. Each RPC sends one `SubscriptionList` with `mode` set to
    `STREAM` and these two `Subscription` messages:
    *   `/system/state/boot-time` with `mode` set to `SAMPLE` and
        `sample_interval` set to `SAMPLE_INTERVAL`. The value of this leaf
        does not change during the test, but a `SAMPLE` subscription reports
        it every `SAMPLE_INTERVAL`, so its updates show that the sentinel is
        still served.
    *   `/system/state/motd-banner` with `mode` set to `ON_CHANGE`.

    Each sentinel must send an `update` for both paths and then
    `sync_response` set to `true` within 30 seconds.

    The 4 sentinels are open concurrently with each other and with every RPC
    of the subtests. They have no client deadline because they must stay open
    for the whole test, and cleanup step 1 cancels them.
5.  Run the sentinel liveness check with value `gNMI-2 setup liveness`. This
    verifies that each sentinel receives `ON_CHANGE` updates for
    `/system/state/motd-banner` and `SAMPLE` updates for
    `/system/state/boot-time` before any invalid request is sent, so that a
    later liveness failure can be attributed to the subtest. If this check
    fails, the test reports the failure and continues with the subtests, so
    that their other checks are still evaluated.

#### Shared check procedures

*   **motd-banner state check with value `<V>`**: After the response of the
    preceding `gNMI.Set` is received, start a gNMI watch on
    `/system/state/motd-banner` with a limit of 10 seconds. The watch ends when
    the DUT reports the value `<V>`. If `<V>` is "not present", the watch ends
    when the DUT sends a `delete` notification for the leaf, when it reports
    the value `""` after the normalization of `motd-banner` values, or when it
    sends the `sync_response` of the watch without an `update` for the leaf.
    If the limit expires first, read the leaf once with a `ONCE`
    subscription, bounded by `CONTROL_LIMIT`. A target may remove the leaf
    without sending a `delete` notification on an open subscription, and this
    read still detects the removal. The check passes if the watch ends, or if
    the `ONCE` read returns `<V>` (or no value or `""` for "not present").
*   **Probe check**: Open a new `Subscribe` RPC and send one `SubscriptionList`
    with `mode` set to `ONCE` and one `Subscription` for
    `/system/state/hostname`. The check passes if, within `RESPONSE_LIMIT`, the
    DUT sends an `update` with the value `HOSTNAME`, then `sync_response` set to
    `true`, and then closes the RPC with gRPC status `OK`.
*   **POLL probe check**: Open a new `Subscribe` RPC with a client deadline of
    30 seconds instead of `RPC_DEADLINE`, because this check allows up to 4
    times `RESPONSE_LIMIT`. Send one `SubscriptionList` with `mode` set to
    `POLL` and one `Subscription` for `/system/state/hostname`. The gNMI
    specification requires updates only after a `Poll` message, while some
    implementations, such as the
    [openconfig/gnmi reference implementation](https://github.com/openconfig/gnmi/blob/master/subscribe/subscribe.go),
    also send the current value and a `sync_response` after the
    `SubscriptionList`. Wait up to `RESPONSE_LIMIT` for this initial snapshot.
    If it arrives, it must contain an `update` with the value `HOSTNAME`
    followed by `sync_response` set to `true`. If no message arrives within
    `RESPONSE_LIMIT`, continue without it. Then send a `SubscribeRequest` with
    `poll` set to an empty `Poll` message 3 times, each time after the
    previous `sync_response` was received (the first time after the initial
    snapshot or after the `RESPONSE_LIMIT` wait). The check passes if, after
    each `Poll`, the DUT sends an `update` with the value `HOSTNAME` and then
    `sync_response` set to `true` within `RESPONSE_LIMIT`, and the initial
    snapshot, if sent, is complete. Cancel the RPC from the client at the end.
*   **Sentinel liveness check with value `<V>`**: Use `gNMI.Set` with `replace`
    to set `/system/config/motd-banner` to `<V>`. Record the time the `gNMI.Set`
    request is sent as `T_REQ` and the time its response is received as
    `T_SET`. The check passes if all of the following are true:
    *   Each of the 4 sentinels receives an `update` for
        `/system/state/motd-banner` with the value `<V>` after `T_REQ` and no
        later than 10 seconds after `T_SET`.
    *   Each of the 4 sentinels receives at least one `update` for
        `/system/state/boot-time` with a client receive time after `T_REQ`
        and no later than `SAMPLE_INTERVAL` plus 3 seconds after `T_SET`. The
        client receive time is used instead of `Notification.timestamp`. An
        update received after `T_REQ` shows that the sentinel is still served
        after all requests of the preceding subtest steps. The window ends
        relative to `T_SET`, so that a `gNMI.Set` that takes several seconds
        to commit does not shorten it.
    *   None of the 4 sentinel RPCs has terminated.

### gNMI-2.1 - Subscribe to many paths with a SubscriptionMode per path

This subtest establishes the baseline: a single `SubscriptionList` that mixes
`ON_CHANGE` and `TARGET_DEFINED` subscriptions over all interfaces and
components of the DUT.

1.  Build the `SubscriptionList` named `SUBLIST-A` with `mode` set to `STREAM`
    and one `Subscription` per path:
    *   Every path under the `## State Paths: SubscriptionMode: ON_CHANGE ##`
        comment of the coverage section, with `mode` set to `ON_CHANGE`.
    *   Every path under the
        `## State Paths: SubscriptionMode: TARGET_DEFINED ##` comment of the
        coverage section, with `mode` set to `TARGET_DEFINED`.
    *   Only on MFF DUTs, every path under the `MFF only` comments of the
        coverage section, with the mode that the comment states.

    *   Only if `IN_OCTETS_SUB` is `/interfaces/interface/state/counters`:
        replace the 13 `/interfaces/interface/state/counters/...` paths of the
        `TARGET_DEFINED` group with one `Subscription` for
        `/interfaces/interface[name=*]/state/counters` with `mode` set to
        `TARGET_DEFINED`. The `counters` container contains these 13 leaves.
        Replacing them, instead of adding the container to them, keeps any two
        `Subscription` messages of `SUBLIST-A` from overlapping, so that the
        DUT does not reject the list or send each counter twice.

    Component paths are subscribed with `component[name=*]`. The
    `platform_type` in the coverage section names the component type that each
    path applies to.
2.  Open a new `Subscribe` RPC and send one `SubscribeRequest` with `subscribe`
    set to `SUBLIST-A`.
3.  Receive until the DUT sends `sync_response` set to `true`. Before the
    `sync_response`, the DUT must send:
    *   An `update` for `/interfaces/interface/state/admin-status` and for
        `/interfaces/interface/state/oper-status` for each of the `N_INTF`
        interfaces in `INTF_LIST`.
    *   An `update` for `/interfaces/interface/state/counters/in-octets` of
        `INTF_A`, as defined by the `in-octets` updates test parameter.

    The other subscribed paths are not required to return an `update`,
    because their presence depends on the hardware and configuration of the
    DUT, for example transceivers or LACP members.
4.  Cancel the RPC from the client.

*   **Pass**: The DUT accepts `SUBLIST-A`, the `sync_response` arrives within
    `SYNC_LIMIT`, and all updates listed in step 3 arrive before it.
*   **Fail**: Any pass condition is not met.

### gNMI-2.2 - Change the SubscriptionMode of each path in the SubscriptionList

This subtest reuses `SUBLIST-A` from gNMI-2.1 and only changes the per-path
modes, to verify that the DUT honors the mode of each `Subscription` message.

1.  Build the `SubscriptionList` named `SUBLIST-B` from `SUBLIST-A`:
    *   Change every `ON_CHANGE` subscription to `TARGET_DEFINED`.
    *   Change every `TARGET_DEFINED` subscription to `SAMPLE` with
        `sample_interval` set to `SAMPLE_INTERVAL`.
2.  Open a new `Subscribe` RPC, send `SUBLIST-B`, and apply the checks of
    gNMI-2.1 step 3.
3.  On the same RPC, wait for the `SubscribeResponse` messages after the
    `sync_response` that contain an `update` for
    `/interfaces/interface/state/counters/in-octets` of `INTF_A`, as defined by
    the `in-octets` updates test parameter. Discard the
    first of these messages, because a target may send the first sample after
    the `sync_response` at any time within the first `SAMPLE_INTERVAL`. Record
    the client receive time of each of the next 3 messages, with a limit of
    5.5 times `SAMPLE_INTERVAL` after the `sync_response`. The client receive
    time is used instead of `Notification.timestamp`, because
    some DUTs set the timestamp to the time the value last changed, which does
    not move while the counter value is constant. Cancel the RPC from the
    client.
4.  Open a new `Subscribe` RPC and send `SUBLIST-A` again, to verify that the
    DUT accepts the original modes after the `SUBLIST-B` RPC was cancelled.
    Apply the checks of gNMI-2.1 step 3, then cancel the RPC from the client.

*   **Pass**: Steps 2 and 4 meet the gNMI-2.1 pass criteria. In step 3, the 3
    recorded updates arrive within 5.5 times `SAMPLE_INTERVAL`, and both
    differences
    between consecutive receive times are between `SAMPLE_INTERVAL` minus 3
    seconds and `SAMPLE_INTERVAL` plus 3 seconds.
*   **Fail**: Any pass condition is not met.

### gNMI-2.3 - Reject a SubscriptionList with zero Subscription messages

This subtest verifies that the DUT validates the content of the
`SubscriptionList`, not only the presence of the `subscribe` field of the
`SubscribeRequest`.

1.  Run the probe check and the POLL probe check, to show that the DUT accepts
    valid `ONCE` and `POLL` subscriptions before the invalid ones are sent.
2.  For each `mode` in `ONCE`, `STREAM` and `POLL`, repeat the following
    `REPEAT` times:
    1.  Open a new `Subscribe` RPC.
    2.  Send one `SubscribeRequest` with `subscribe` set to a
        `SubscriptionList` with that `mode` and an empty `subscription` list.
        Do not close the client side of the RPC.
    3.  Receive until the RPC terminates or `REJECT_DEADLINE` expires. Record
        the gRPC status, the number of `SubscribeResponse` messages received,
        and the time from sending the request to termination.
3.  Run the sentinel liveness check with value `gNMI-2.3 liveness`.
4.  Run the probe check.

*   **Pass**: Both checks of step 1 pass. All 30 RPCs of step 2 are terminated
    by the DUT with gRPC status `INVALID_ARGUMENT` within `RESPONSE_LIMIT`
    after the request, without any `SubscribeResponse` message. The checks of
    steps 3 and 4 pass.
*   **Fail**: Any pass condition is not met. This includes an RPC that the DUT
    closes with gRPC status `OK` and zero messages.

### gNMI-2.4 - Reject a Poll message on an active STREAM subscription

The POLL probe check in gNMI-2.3 step 1 showed that the DUT accepts `Poll` on
a `POLL` subscription. This subtest verifies that the DUT keeps reading the
client side of a `STREAM` subscription after the initial `sync_response` and
terminates the RPC when it receives a `Poll` message.

1.  For each of these `STREAM` variants, repeat the following `REPEAT` times:
    *   Variant A: `/system/state/hostname` with `mode` set to `ON_CHANGE`.
    *   Variant B: `/system/state/boot-time` with `mode` set to `SAMPLE` and
        `sample_interval` set to `SAMPLE_INTERVAL`.
    *   Variant C: `/system/state/hostname` with `mode` set to
        `TARGET_DEFINED`.

    For each repetition:

    1.  Open a new `Subscribe` RPC and send one `SubscriptionList` with `mode`
        set to `STREAM` and the `Subscription` of the variant.
    2.  Wait for an `update` for the subscribed path and then `sync_response`
        set to `true`.
    3.  Send a `SubscribeRequest` with `poll` set to an empty `Poll` message.
        Do not close the client side of the RPC.
    4.  Receive until the RPC terminates or `RPC_DEADLINE` expires. Record the
        gRPC status, every `SubscribeResponse` received after the `Poll`, and
        the time from sending the `Poll` to termination.
2.  Run the sentinel liveness check with value `gNMI-2.4 liveness`.
3.  Run the probe check.

A `SubscribeResponse` with `sync_response` set to `true` after the `Poll` means
that the DUT answered the `Poll`. For variant A, an `update` after the `Poll`
also means that the DUT answered the `Poll`, because `/system/state/hostname`
does not change during the test. For variants B and C, `update` messages after
the `Poll` can be regular samples and are ignored.

*   **Pass**: In all 30 RPCs of step 1, the `sync_response` arrives within
    `RESPONSE_LIMIT` after the `SubscriptionList`, the DUT terminates the RPC
    with gRPC status `INVALID_ARGUMENT`, `FAILED_PRECONDITION` or
    `UNIMPLEMENTED` within `RESPONSE_LIMIT` after the `Poll`, and the DUT does
    not answer the `Poll`. The checks of steps 2 and 3 pass.
*   **Fail**: Any pass condition is not met. This includes an RPC that stays
    open until `RPC_DEADLINE` expires (`DEADLINE_EXCEEDED`).

### gNMI-2.5 - Reject a first message that is not a SubscriptionList

The first message of every `Subscribe` RPC must carry a `SubscriptionList`.
This subtest verifies that the DUT rejects the two other forms of a first
message.

1.  For each of these first messages, repeat the following `REPEAT` times:
    *   Message A: a `SubscribeRequest` with neither `subscribe` nor `poll`
        set.
    *   Message B: a `SubscribeRequest` with `poll` set to an empty `Poll`
        message.

    For each repetition:

    1.  Open a new `Subscribe` RPC and send the message. Do not close the
        client side of the RPC.
    2.  Receive until the RPC terminates or `REJECT_DEADLINE` expires. Record
        the gRPC status, the number of `SubscribeResponse` messages received,
        and the time from sending the message to termination.
2.  Run the sentinel liveness check with value `gNMI-2.5 liveness`.
3.  Run the probe check.

*   **Pass**: All 10 RPCs of step 1 are terminated by the DUT with gRPC status
    `INVALID_ARGUMENT` within `RESPONSE_LIMIT` after the message, without any
    `SubscribeResponse` message. The checks of steps 2 and 3 pass.
*   **Fail**: Any pass condition is not met.

### Cleanup

Cleanup runs even if setup or a subtest fails, so that the DUT always returns
to its baseline state. Step 1 cancels whatever RPCs are open. Steps 2 and 3 run
whenever setup step 3 was attempted. Each RPC in cleanup is bounded by
`CONTROL_LIMIT`, and each cleanup step runs even if a previous cleanup step
fails, so that a stuck RPC cannot prevent the DUT from returning to its
baseline state. Cleanup step 3 can take up to 40 seconds: the 10 second watch
of the motd-banner state check plus its `ONCE` read.

1.  Cancel `SENTINEL-1` to `SENTINEL-4` and every other `Subscribe` RPC that is
    still open, so that no subscription of this test stays active on the DUT.
2.  Restore `/system/config/motd-banner` with `gNMI.Set`. If `ORIGINAL_MOTD`
    was recorded, `replace` the leaf with `ORIGINAL_MOTD` exactly as read in
    setup step 2, without adding delimiter characters. If the leaf was not
    present, `delete` it.
3.  Run the motd-banner state check with value `ORIGINAL_MOTD_STATE`, or with
    value "not present" if `/system/state/motd-banner` was not present at
    setup. The test fails if the leaf does not return to its baseline within
    the limit of the check.

## Canonical OC

The only configuration that this test applies is the `motd-banner` leaf, which
the setup sets to `gNMI-2 baseline`. The sentinel liveness checks change only
its value, and the cleanup restores the original value.

```json
{
  "system": {
    "config": {
      "motd-banner": "gNMI-2 baseline"
    }
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## State Paths: SubscriptionMode: TARGET_DEFINED ##
  /interfaces/interface/state/counters/in-unicast-pkts:
  /interfaces/interface/state/counters/in-broadcast-pkts:
  /interfaces/interface/state/counters/in-multicast-pkts:
  /interfaces/interface/state/counters/out-unicast-pkts:
  /interfaces/interface/state/counters/out-broadcast-pkts:
  /interfaces/interface/state/counters/out-multicast-pkts:
  /interfaces/interface/state/counters/in-octets:
  /interfaces/interface/state/counters/out-octets:
  /interfaces/interface/state/counters/in-discards:
  /interfaces/interface/state/counters/out-discards:
  /interfaces/interface/state/counters/in-errors:
  /interfaces/interface/state/counters/out-errors:
  /interfaces/interface/state/counters/in-fcs-errors:
  /qos/interfaces/interface/output/queues/queue/state/transmit-pkts:
  /qos/interfaces/interface/output/queues/queue/state/transmit-octets:
  /qos/interfaces/interface/output/queues/queue/state/dropped-pkts:

  ## State Paths: MFF only: SubscriptionMode: TARGET_DEFINED ##
  /components/component/integrated-circuit/backplane-facing-capacity/state/available-pct:
    platform_type: [ "INTEGRATED_CIRCUIT" ]
  /components/component/integrated-circuit/backplane-facing-capacity/state/consumed-capacity:
    platform_type: [ "INTEGRATED_CIRCUIT" ]
  /components/component/integrated-circuit/backplane-facing-capacity/state/total:
    platform_type: [ "INTEGRATED_CIRCUIT" ]

  ## State Paths: SubscriptionMode: ON_CHANGE ##
  /interfaces/interface/state/admin-status:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/state/last-change:
  /interfaces/interface/state/physical-channel:
  /interfaces/interface/state/transceiver:
  /interfaces/interface/state/hardware-port:
  /interfaces/interface/state/id:
  /interfaces/interface/state/forwarding-viable:
  /interfaces/interface/ethernet/state/mac-address:
  /interfaces/interface/ethernet/state/port-speed:
  /lacp/interfaces/interface/members/member/state/interface:
  /components/component/integrated-circuit/state/node-id:
    platform_type: [ "INTEGRATED_CIRCUIT" ]
  /components/component/state/parent:
    platform_type: [ "INTEGRATED_CIRCUIT" ]
  /components/component/state/oper-status:
    platform_type: [ "INTEGRATED_CIRCUIT" ]

  ## State Paths: MFF only: SubscriptionMode: ON_CHANGE ##
  /components/component/integrated-circuit/backplane-facing-capacity/state/total-operational-capacity:
    platform_type: [ "INTEGRATED_CIRCUIT" ]

  ## Paths used by the setup, the shared checks and gNMI-2.3 to gNMI-2.5 ##
  /system/state/hostname:
  /system/state/boot-time:
  /system/config/motd-banner:
  /system/state/motd-banner:
  /interfaces/interface/state/name:
  /interfaces/interface/state/type:
  /components/component/state/type:
    platform_type: [ "CONTROLLER_CARD" ]

rpcs:
  gnmi:
    gNMI.Capabilities:
    gNMI.Set:
      replace: true
      delete: true
    gNMI.Subscribe:
      once: true
      stream: true
      poll: true
      on_change: true
      target_defined: true
      sample: true
```

## Required DUT platform

*   FFF - fixed form factor
*   MFF - modular form factor. The paths marked `MFF only` in the coverage
    section are subscribed only on this platform.
*   vRX - virtual router device
