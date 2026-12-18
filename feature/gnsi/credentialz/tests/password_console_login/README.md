# Credentialz-1: Password console login

## Summary

Test that `gnsi.Credentialz` properly sets a local account password for a user,
updates OpenConfig password telemetry, and enforces authentication for valid and
invalid credentials. Local user passwords remain required for break-glass serial console recovery even
when SSH password login is disabled and TACACS+ is not used.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

* Ensure gNSI services are enabled and authenticated via mTLS.
* Create local user `testuser` via OpenConfig AAA (`/system/aaa/authentication/users/user`).
* Rotate the password for `testuser` using `gnsi.credentialz.v1.Credentialz.RotateAccountCredentials`
  (`PasswordRequest`) with explicit `version` and `created_on` metadata, where the password meets
  the following restrictions:
  * Must be 24-32 characters long.
  * Must use 4 of the 5 character classes (`[a-z]`, `[A-Z]`, `[0-9]`, `[!@#$%^&*(){}[]\:;'"]`, `[ ]`).
* **Verification transport note:** Serial console login is the normative target for verifying
  break-glass local password authentication because SSH password login is disabled by default on
  hardened devices. Where interactive serial-console login automation is not yet available in the
  testbed binding, automation may temporarily enable SSH password authentication alongside
  `public-key` during test setup (capturing the exact pre-test SSH authentication policy
  beforehand and restoring the exact pre-test baseline in cleanup). Note that this interim SSH
  workaround only verifies `gnsi.Credentialz` password rotation and OpenConfig password telemetry;
  it does not validate the serial console authentication path itself.

### Test cases

Perform the following tests and assert the expected result (execute Case 1 first and fail fast if
positive authentication fails so negative cases cannot falsely pass):

* Case 1: Success
  * Authenticate with username `testuser` and the rotated password created in setup.
  * Assert that authentication succeeds.
  * Verify OpenConfig state telemetry matches the `version` and `created_on` values set by
    `RotateAccountCredentials`:
    * `/system/aaa/authentication/users/user/state/password-version`
    * `/system/aaa/authentication/users/user/state/password-created-on`
* Case 2: Failure (incorrect password)
  * Authenticate with username `testuser` and an incorrect password (for example, `notthepassword`).
  * Assert that authentication is explicitly rejected (not a transport or deadline timeout).
* Case 3: Failure (invalid username)
  * Authenticate with an invalid username (for example, `notadmin`) and the valid password created
    for `testuser` in setup.
  * Assert that authentication is explicitly rejected (not a transport or deadline timeout).

### Cleanup

* Delete test user `testuser`.
* If SSH authentication settings were temporarily modified during setup, restore the exact pre-test
  SSH authentication protocol baseline so password-based SSH authentication is never left enabled
  on hardened devices.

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

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test. OC paths used for test
setup are not listed here.

```yaml
paths:
  ## State Paths ##
  /system/aaa/authentication/users/user/state/password-version:
  /system/aaa/authentication/users/user/state/password-created-on:

rpcs:
  gnsi:
    credentialz.v1.Credentialz.RotateAccountCredentials:
```

## Minimum DUT platform requirement

* KNE
