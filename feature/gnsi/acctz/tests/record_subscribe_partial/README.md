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
  gnsi:
    acctz.v1.AcctzStream.RecordSubscribe:
      "RecordRequest.timestamp!=0": true
      "RecordResponse.grpc_service": true
    authz.v1.Authz.Get:
    authz.v1.Authz.Rotate:
```

## Minimum DUT

vRX
