# ACCTZ-1.1: Record Subscribe Full

## Summary

Test `gnsi.acctz.v1.AcctzStream.RecordSubscribe` for full history replay (`RecordRequest.timestamp = 0`)
covering permitted and denied gRPC RPCs authenticated over mTLS and authorized via `gnsi.Authz`.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

* Configure the DUT so supported gRPC services (`gNMI`, `gNOI`, `gNSI`, and where supported
  `gRIBI` and `P4RT`) are enabled and authenticated via **mTLS** (`AUTHN_TYPE_TLSCERT`, X.509 /
  SPIFFE client identity). Do not use gRPC metadata username/password authentication or TACACS+.
* Capture the DUT's baseline `gnsi.Authz` policy via `gnsi.authz.v1.Authz.Get` (synthesizing a
  clean allow-all baseline policy if none is installed, and stripping any stale test deny rule from
  a prior interrupted run). Register cleanup before any policy mutation so the baseline policy is
  always restored.

### Test execution

* **Phase 1 (Permitted RPCs):** For each supported service type in
  `gnsi.acctz.v1.GrpcService.GrpcServiceType` (`gNMI`, `gNOI`, `gNSI`, and where supported `gRIBI`
  and `P4RT`), connect over mTLS (alternating IPv4 and IPv6 where supported) and invoke read-only
  RPCs permitted by the baseline `gnsi.Authz` policy, including at least one RPC carrying request
  arguments (for example, `gNMI.Capabilities`, `gNMI.Get`, `gNOI.System.Ping` or
  `gNOI.System.Time`, `gNSI.Authz.Get`, `gRIBI.Get`, and `P4Runtime.Capabilities`). Pause for at
  least 1 second after the first RPC so its timestamp differs from subsequent RPCs.
* **Phase 2 (Denied RPCs via `gnsi.Authz`):** Apply a surgical temporary `gnsi.Authz` policy via
  `gnsi.authz.v1.Authz.Rotate` adding a `deny_rules` entry scoped strictly to the tested read-only
  RPC paths (never denying `Authz.Rotate`, `gNMI.{Get,Set,Subscribe}`, or
  `AcctzStream.RecordSubscribe`). Re-invoke the same RPCs over mTLS, assert that each returns
  `PERMISSION_DENIED`, and immediately restore the baseline `gnsi.Authz` policy. (Alternatively, a
  separate deny-all SPIFFE client certificate may be used where supported.)
* Establish a gNSI mTLS connection to the DUT.
* Call `gnsi.acctz.v1.AcctzStream.RecordSubscribe` with `RecordRequest.timestamp = 0`; this may
  return historical records that preceded the start of this test.
* Verify that `RecordResponse.history_istruncated` is `false`.
* Verify that accurate accounting records are returned for all permitted and denied RPCs executed
  during this test:
  * If start/stop accounting is supported, each session's accounting may be bracketed by
    `SESSION_STATUS_LOGIN` and `SESSION_STATUS_LOGOUT` records.
  * For each matching `RecordResponse`, verify:
    * `session_info`:
      * `{ip_proto, local_address, local_port, remote_address, remote_port}` match the connection
        when populated.
      * `channel_id` is a non-empty `string` identifying the session/channel (where supported).
      * `tty` is omitted for gRPC sessions.
      * `status` equals `SESSION_STATUS_ONCE` for per-RPC gRPC accounting (or the corresponding
        session operation enum). When `authn` is populated, `authn.type` equals
        `AUTHN_TYPE_TLSCERT` and `authn.status` equals `AUTHN_STATUS_SUCCESS` (if `FAIL` or `ERROR`,
        `authn.cause` should be populated).
      * `user.identity` matches the authenticated mTLS client certificate identity (SPIFFE ID or
        X.509 principal per `acctz.proto`).
      * `user.role` matches the user's role if applicable to the platform.
    * `timestamp` is greater than `RecordRequest.timestamp` and distinct across sequential test RPCs.
    * Top-level `service_request` is `grpc_service` (`RecordResponse.grpc_service`):
      * `grpc_service.service_type` matches the gRPC service invoked.
      * `grpc_service.rpc_name` matches the full gRPC method path invoked.
      * `grpc_service.payload` (`oneof payload { proto_val, string_val }`) matches the request
        payload when populated, with `payload_istruncated` set to `true` if truncated, else `false`.
      * `grpc_service.authz.status` equals `AUTHZ_STATUS_PERMIT` for Phase 1 and
        `AUTHZ_STATUS_DENY` for Phase 2.
      * If `authz.status` is `AUTHZ_STATUS_PERMIT`, `authz.detail` may be populated; if
        `AUTHZ_STATUS_DENY` or `AUTHZ_STATUS_ERROR`, `authz.detail` must be populated with the
        denial reason.
    * `task_ids` may be populated with platform-specific information.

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
rpcs:
  gnsi:
    acctz.v1.AcctzStream.RecordSubscribe:
      "RecordRequest.timestamp=0": true
      "RecordResponse.grpc_service": true
    authz.v1.Authz.Get:
    authz.v1.Authz.Rotate:
```

## Minimum DUT

vRX
