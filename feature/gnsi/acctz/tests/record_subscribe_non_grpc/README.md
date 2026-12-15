# ACCTZ-3.1: Record Subscribe Non-gRPC

## Summary

Test `gnsi.acctz.v1.AcctzStream.RecordSubscribe` for non-gRPC (`CommandService`) accounting records
over SSH using ephemeral SSH public-key or certificate authentication and local role-based command
authorization (with zero TACACS+ and zero SSH password login).

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

* Ensure gNSI services are enabled and authenticated via mTLS.
* Capture the DUT's exact pre-test AAA configuration baseline and register cleanup before mutating
  AAA or user configuration.
* Provision a permitted local test user (admin role) and a restricted local test user (assigned a
  local deny-command role) with ephemeral SSH public keys or user certificates (via
  `gnsi.Credentialz` and OpenConfig AAA where supported; do not enable SSH password authentication
  or TACACS+), and enable local command authorization.

### Test execution

* Record the DUT's current router time `T0` from `/system/state/current-datetime`.
* For each supported service class in `gnsi.acctz.v1.CommandService.CmdServiceType`
  (`CMD_SERVICE_TYPE_CLI`, and `CMD_SERVICE_TYPE_SHELL` where supported):
  * Connect to the DUT over SSH using the ephemeral SSH key or certificate (recording local and
    remote IP addresses and port numbers where applicable).
  * Run commands that should be permitted as the permitted user and commands that should be denied
    as the restricted user. If command abbreviation is permitted on the platform, at least one
    command and its arguments should be abbreviated.
  * Disconnect.
* Establish a gNSI mTLS connection to the DUT.
* Call `gnsi.acctz.v1.AcctzStream.RecordSubscribe` with `RecordRequest.timestamp = T0`.
* Verify that accurate accounting records are returned for both permitted and denied commands:
  * If start/stop accounting is supported and `session_info.status != SESSION_STATUS_ONCE`, each
    connection's command records should be bracketed by `SESSION_STATUS_LOGIN` and
    `SESSION_STATUS_LOGOUT` records.
  * For each matching `RecordResponse`, verify:
    * `session_info`:
      * `{ip_proto, local_address, local_port, remote_address, remote_port}` match the SSH
        connection when populated.
      * `channel_id` is a non-empty `string` identifying the session/channel (where supported).
      * `tty` is populated and accurate for SSH sessions.
      * `status` matches the session operation (or `SESSION_STATUS_UNSPECIFIED` if none applies).
        When `authn` is populated, `authn.type` equals the SSH key/certificate authentication
        method used and `authn.status` equals the authentication outcome (if `FAIL` or `ERROR`,
        `authn.cause` should be populated).
      * `user.identity` matches the authenticated username.
      * `user.role` matches the user's role if applicable to the platform.
    * `timestamp` is strictly greater than `T0` and distinct across sequential commands.
    * Top-level `service_request` is `cmd_service` (`RecordResponse.cmd_service`):
      * `cmd_service.service_type` matches the service class (`CMD_SERVICE_TYPE_CLI` or
        `CMD_SERVICE_TYPE_SHELL`).
      * `cmd_service.cmd` and `cmd_service.cmd_args` match the executed command and arguments
        (expanded by the DUT if abbreviated), with `{cmd,cmd_args}_istruncated` set to `true` if
        truncated, else `false`.
      * `cmd_service.authz.status` equals `AUTHZ_STATUS_PERMIT` for permitted commands and
        `AUTHZ_STATUS_DENY` for denied commands.
      * If `authz.status` is `AUTHZ_STATUS_PERMIT`, `authz.detail` may be populated; if
        `AUTHZ_STATUS_DENY` or `AUTHZ_STATUS_ERROR`, `authz.detail` must be populated with the
        denial reason.
    * `task_ids` may be populated with platform-specific information.

### Cleanup

* Delete the temporary test users, ephemeral SSH keys, and local deny role.
* Restore the exact pre-test AAA configuration baseline (never restoring TACACS+ fallback lines).

## Canonical OC

```json
{
  "system": {
    "aaa": {
      "authentication": {
        "users": {
          "user": [
            {
              "config": {
                "role": "openconfig-aaa-types:SYSTEM_ROLE_ADMIN",
                "username": "acctztestuser"
              },
              "username": "acctztestuser"
            },
            {
              "config": {
                "username": "failauthuser"
              },
              "username": "failauthuser"
            }
          ]
        }
      }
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
      "RecordResponse.cmd_service": true
```

## Minimum DUT

vRX
