# ACCTZ-2.1: Record Subscribe Partial

## Summary

Test `gnsi.acctz.v1.AcctzStream.RecordSubscribe` with a non-zero `RecordRequest.timestamp` to
verify partial history filtering across permitted and denied mTLS gRPC RPCs authorized via
`gnsi.Authz`.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

* Ensure supported gRPC services (`gNMI`, `gNOI`, `gNSI`, and where supported `gRIBI` and `P4RT`)
  are enabled and authenticated via **mTLS** (`AUTHN_TYPE_TLSCERT`, X.509 / SPIFFE client
  identity), with zero gRPC metadata username/password authentication and zero TACACS+, as
  described in [ACCTZ-1.1 - Record Subscribe Full](../record_subscribe_full/README.md).
* Capture the DUT's baseline `gnsi.Authz` policy via `gnsi.authz.v1.Authz.Get` and register cleanup
  before any mutation.

### ACCTZ-2.1.1 - Record Subscribe Partial

* Execute at least one pre-boundary sentinel RPC (for example, `gNSI.Authz.Get` or
  `gNMI.Capabilities`) over mTLS so an accounting record exists strictly before the subscription
  boundary.
* Pause briefly, then record the DUT's current router time `T_start` from
  `/system/state/current-datetime` (avoiding host/DUT clock skew).
* Pause briefly after recording `T_start` so subsequent test RPC timestamps are strictly greater
  than `T_start`.
* Execute Phase 1 (permitted mTLS gRPC RPCs) and Phase 2 (denied mTLS gRPC RPCs using a surgical
  temporary `gnsi.Authz.Rotate` deny rule scoped strictly to the tested read-only paths, followed
  by immediate baseline restoration) as defined in
  [ACCTZ-1.1 - Record Subscribe Full](../record_subscribe_full/README.md).
* Establish a gNSI mTLS connection to the DUT and call `gnsi.acctz.v1.AcctzStream.RecordSubscribe`
  with `RecordRequest.timestamp = T_start`.
* Verify:
  * Every returned `RecordResponse` has `timestamp > T_start`; the pre-boundary sentinel RPC and
    any record with `timestamp <= T_start` must NOT be returned.
  * At least 2 distinct records are received (`RecordResponse.history_istruncated` is `false`, no
    duplicate identical event is returned on subsequent receives, and sequential test records have
    distinct timestamps).
  * All permitted (`AUTHZ_STATUS_PERMIT`) and denied (`AUTHZ_STATUS_DENY`) gRPC accounting records
    satisfy the field assertions in
    [ACCTZ-1.1 - Record Subscribe Full](../record_subscribe_full/README.md).

### ACCTZ-2.1.2 - AcctzStream RecordSubscribe Timestamp Input Validation

This subtest builds on the populated accounting history from `ACCTZ-2.1.1` and
verifies that the server-streaming
`gnsi.acctz.v1.AcctzStream.RecordSubscribe` RPC validates
`RecordRequest.timestamp` (`google.protobuf.Timestamp`) and rejects out-of-range
nanosecond or second values rather than accepting the subscription with `OK (0)`
and streaming accounting records. Per the `google.protobuf.Timestamp`
specification, `nanos` must be within `[0, 999_999_999]` and `seconds` must be
within `[-62135596800, 253402300799]` (`0001-01-01T00:00:00Z` through
`9999-12-31T23:59:59Z`); failing to reject invalid timestamps masks malformed
collector subscription cursors and can produce unpredictable history replay
behavior.

1.  **Clock-Synchronized Baseline `AcctzStream.RecordSubscribe` Verification**:
    *   Read the DUT's current system clock via `gNMI.Get` on
        `/system/state/current-datetime` (avoiding static sleeps and client/DUT
        clock skew).
    *   Establish gNSI mTLS connections to the DUT management gRPC endpoint
        (over both IPv4 and IPv6 management transport where available).
    *   Invoke `gnsi.acctz.v1.AcctzStream.RecordSubscribe` with a valid recent
        timestamp (`RecordRequest.timestamp.seconds` set to the DUT's
        `current-datetime` minus 60 seconds and
        `RecordRequest.timestamp.nanos = 0`).
    *   Verify the subscription stream opens cleanly by awaiting initial server
        headers (`Header()`) or receiving with a short bounded timeout: either
        receiving headers/records or reaching the bounded timeout while silent
        (per `acctz.proto`, the server remains silent when no newer records
        exist) without a terminal `INVALID_ARGUMENT (3)`, `OUT_OF_RANGE (11)`,
        or `RESOURCE_EXHAUSTED (8)` error satisfies the check. Cancel the
        stream cleanly from the client.
2.  **Out-of-Range `Timestamp` Validation Matrix**:
    *   Invoke `gnsi.acctz.v1.AcctzStream.RecordSubscribe` for each of the
        following invalid `RecordRequest.timestamp` values, and attempt to
        receive from the returned server stream with a bounded timeout of `5s`:
        *   **Exact upper `nanos` boundary + 1**:
            `{seconds: 1700000000, nanos: 1000000000}` (`1_000_000_000`)
        *   **Far out-of-range positive `nanos`**:
            `{seconds: 1700000000, nanos: 2000000000}` (`2_000_000_000`)
        *   **Negative `nanos`**:
            `{seconds: 1700000000, nanos: -1}` (`< 0`)
        *   **Out-of-range negative `seconds`**:
            `{seconds: -62135596801, nanos: 0}` (before `0001-01-01T00:00:00Z`)
        *   **Out-of-range positive `seconds`**:
            `{seconds: 253402300800, nanos: 0}` (after `9999-12-31T23:59:59Z`)
    *   **Pass Criteria**: For every invalid timestamp above, the DUT MUST
        immediately reject the request with terminal gRPC status
        `INVALID_ARGUMENT (3)` or `OUT_OF_RANGE (11)` and stream `0`
        `RecordResponse` messages.
    *   **Fail Criteria**: The DUT accepts any request with gRPC status
        `OK (0)`, streams one or more `RecordResponse` messages, or leaves the
        stream silently open until the `5s` client timeout
        (`DEADLINE_EXCEEDED`).
3.  **Sequential Burst Resilience and Post-Validation Integrity**:
    *   Issue `10` sequential invalid-timestamp
        `gnsi.acctz.v1.AcctzStream.RecordSubscribe` calls cycling through the
        invalid values in Step 2 and verify all `10` immediately terminate with
        `INVALID_ARGUMENT (3)` or `OUT_OF_RANGE (11)` and `0` streamed records.
    *   Cancel and close all test `AcctzStream` streams and gNSI client
        connections.
    *   Re-invoke a valid `gnsi.acctz.v1.AcctzStream.RecordSubscribe` call using
        the baseline timestamp from Step 1, await initial server headers
        (`Header()`) or receive with a short bounded timeout (accepting
        headers/records or silent bounded timeout without a terminal
        `INVALID_ARGUMENT (3)`, `OUT_OF_RANGE (11)`, or `RESOURCE_EXHAUSTED (8)`
        error), and cancel cleanly to confirm zero AAA or accounting session
        leaks.

### Cleanup

* Ensure the DUT's baseline `gnsi.Authz` policy is restored unconditionally.

## Canonical OC

```json
{
  "system": {
    "grpc-servers": {
      "grpc-server": [
        {
          "config": {
            "enable": true,
            "name": "DEFAULT"
          },
          "name": "DEFAULT"
        }
      ]
    }
  }
}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC paths used for test
setup are not listed here.

```yaml
paths:
  # Accounting does not currently support telemetry paths; see https://github.com/openconfig/gnsi/issues/97
  /system/state/current-datetime:
rpcs:
  gnmi:
    gNMI.Get:
  gnsi:
    acctz.v1.AcctzStream.RecordSubscribe:
      "RecordRequest.timestamp!=0": true
      "RecordResponse.grpc_service": true
    authz.v1.Authz.Get:
    authz.v1.Authz.Rotate:
```

## Required DUT platform

vRX
