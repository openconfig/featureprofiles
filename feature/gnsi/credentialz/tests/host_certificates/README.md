# Credentialz-3: Host Certificates

## Summary

Test that `gnsi.Credentialz` properly fetches the DUT's SSH host public key, rotates a CA-signed
SSH host certificate, presents that signed host certificate during SSH handshakes without requiring
password authentication, and updates OpenConfig host certificate telemetry.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

* Ensure gNSI services are enabled and authenticated via mTLS.
* Generate an ephemeral SSH CA keypair for signing the DUT's host certificate.
* Fetch the DUT's existing SSH host public keys using `gnsi.credentialz.v1.Credentialz.GetPublicKeys`
  and select a supported host public key (asserting that at least one host public key is present on
  the DUT).
* Sign the selected DUT host public key with the test CA to create a host certificate, and push
  the signed host certificate to the DUT using
  `gnsi.credentialz.v1.Credentialz.RotateHostParameters` (`ServerKeysRequest`) with explicit
  `version` and `created_on` metadata (reusing the DUT's existing host private key).

### Test cases

Perform the following test and assert the expected result:

* Case 1: Success
  * Initiate an SSH handshake to the DUT (inspecting the server's presented host key/certificate in
    the SSH handshake callback; no SSH password authentication is required) and assert that the
    host key/certificate returned matches the signed host certificate pushed in setup (verifying
    the CA signature on the presented certificate where supported).
  * Verify that OpenConfig telemetry values match the `version` and `created_on` values set by
    `RotateHostParameters`:
    * `/system/ssh-server/state/active-host-certificate-version`
    * `/system/ssh-server/state/active-host-certificate-created-on`

### Cleanup

* Restore the DUT's pre-test SSH host certificate unconditionally upon test completion so the DUT is
  not left presenting an ephemeral test-CA-signed host certificate. Where `gnsi.Credentialz` cannot
  read back an existing host certificate, clear or re-rotate the test certificate to the platform's
  baseline state via `RotateHostParameters` or platform teardown.

## Canonical OC

```json
{
  "system": {
    "ssh-server": {
      "config": {
        "enable": true,
        "protocol-version": "V2"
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
  /system/ssh-server/state/active-host-certificate-version:
  /system/ssh-server/state/active-host-certificate-created-on:

rpcs:
  gnsi:
    credentialz.v1.Credentialz.GetPublicKeys:
    credentialz.v1.Credentialz.RotateHostParameters:
```

## Minimum DUT platform requirement

N/A
