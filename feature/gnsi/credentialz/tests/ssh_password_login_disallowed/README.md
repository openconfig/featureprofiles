# Credentialz-2: SSH Password Login Disallowed

## Summary

Test that `gnsi.Credentialz` enforces the hardened post-TACACS SSH authentication posture:
disallowing password-based SSH authentication (`AUTHENTICATION_TYPE_PUBKEY` only), permitting
certificate-based SSH authentication (`TrustedUserCA` and `AuthorizedPrincipals`), updating SSH
reject/accept telemetry counters, and accounting the authenticated session via `gnsi.Acctz`.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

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
                "username": "testuser"
              },
              "username": "testuser"
            }
          ]
        }
      }
    }
  }
}
```

## Procedure

### Test environment setup

* Ensure gNSI services are enabled and authenticated via mTLS.
* Record the DUT's current router time (`T0`) for `gnsi.Acctz` record filtering to avoid host/DUT
  clock skew.
* Create an SSH CA keypair with `ssh-keygen -f /tmp/ca`.
* Create a user keypair with `ssh-keygen -t ed25519` (or `rsa` where required by platform).
* Sign the user public key into a certificate using the CA:
  `ssh-keygen -s /tmp/ca -I testuser -n my_principal -V +52w user.pub` (creating the `-cert.pub`
  certificate).
* Configure DUT `TrustedUserCAKeys` using `gnsi.credentialz.v1.Credentialz.RotateHostParameters`
  with the CA public key.
* Create local user `testuser` and rotate its password using
  `gnsi.credentialz.v1.Credentialz.RotateAccountCredentials` with a password meeting:
  * 24-32 characters long.
  * 4 of the 5 character classes (`[a-z]`, `[A-Z]`, `[0-9]`, `[!@#$%^&*(){}[]\|:;'"]`, `[ ]`).
* Capture the DUT's pre-test SSH authentication types policy, then set DUT SSH authentication types
  to permit only public key (`AUTHENTICATION_TYPE_PUBKEY`) using
  `gnsi.credentialz.v1.Credentialz.RotateHostParameters`.
* Set DUT `AuthorizedUsers` for `testuser` with principal `my_principal` using
  `gnsi.credentialz.v1.Credentialz.RotateAccountCredentials`.

### Test cases

Perform the following tests and assert the expected result:

* Case 1: Failure (SSH password authentication disallowed)
  * Attempt to authenticate with `testuser` and the password created above via SSH.
  * Assert that authentication is explicitly rejected (not a transport or deadline timeout).
  * Ensure that SSH access reject telemetry counters are incremented:
    * `/system/ssh-server/state/counters/access-rejects`
    * `/system/ssh-server/state/counters/last-access-reject`
* Case 2: Success (Console login — optional where serial console bindings are unavailable)
  * On testbeds with authenticated serial console bindings, authenticate with `testuser` and the
    password created above via serial console and assert that authentication succeeds (confirming
    password authentication was disallowed only for SSH).
  * Note: Serial console login does not traverse the SSH server and does not increment
    `/system/ssh-server/state/counters/*`.
* Case 3: Success (SSH user certificate authentication allowed and accounted)
  * Authenticate via SSH with `testuser` and the CA-signed user certificate created above, and run
    a read-only CLI command (for example, `show version`).
  * Assert that authentication and command execution succeed.
  * Ensure that SSH access accept telemetry counters are incremented:
    * `/system/ssh-server/state/counters/access-accepts`
    * `/system/ssh-server/state/counters/last-access-accept`
  * Subscribe to `gnsi.acctz.v1.AcctzStream.RecordSubscribe` with `RecordRequest.timestamp = T0`
    and assert that a `CommandService` accounting record is emitted for the SSH session with the
    certificate principal `my_principal`. Per `acctz.proto`, `session_info.user.identity` may hold
    the local username (`testuser`) while `session_info.user.ssh_principal` holds `my_principal`,
    or `session_info.user.identity` may carry `my_principal` directly.

### Cleanup

* Delete test user `testuser`.
* Restore the DUT's pre-test SSH authentication types baseline (do not unconditionally enable
  `AUTHENTICATION_TYPE_PASSWORD` or `AUTHENTICATION_TYPE_KBDINTERACTIVE` on hardened deployments
  where SSH password authentication is disabled).

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC paths used for test
setup are not listed here.

```yaml
paths:
  ## State Paths ##
  /system/ssh-server/state/counters/access-rejects:
  /system/ssh-server/state/counters/last-access-reject:
  /system/ssh-server/state/counters/access-accepts:
  /system/ssh-server/state/counters/last-access-accept:

rpcs:
  gnsi:
    acctz.v1.AcctzStream.RecordSubscribe:
    credentialz.v1.Credentialz.RotateAccountCredentials:
    credentialz.v1.Credentialz.RotateHostParameters:
```

## Minimum DUT platform requirement

N/A
