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

### Credentialz-3.2: CanGenerateKey Input Validation

This subtest verifies that the `gnsi.credentialz.v1.Credentialz.CanGenerateKey`
RPC validates `CanGenerateKeyRequest.key_params` (`KeyGen` enum) and does not
report `can_generate = true` for unspecified or undefined key generation
algorithms. Before triggering on-device SSH host key generation via
`RotateHostParameters`, clients rely on `CanGenerateKey` to accurately report
supported algorithms; returning `can_generate = true` for
`KEY_GEN_SSH_KEY_UNSPECIFIED` or unknown enum values misleads credential
managers into issuing invalid key-generation requests.

1.  **Baseline State Snapshot via gNMI Subscribe**:
    *   Establish a gNSI mTLS connection to the DUT management gRPC endpoint
        (applicable over both IPv4 and IPv6 management transport).
    *   Record the baseline host public keys returned by
        `gnsi.credentialz.v1.Credentialz.GetPublicKeys`.
    *   Use `gNMI.Subscribe` (`ON_CHANGE` / `SAMPLE` with bounded timeout; no
        static sleep) to record baseline telemetry values for
        `/system/ssh-server/state/active-host-certificate-version` and
        `/system/ssh-server/state/active-host-certificate-created-on`.
2.  **Baseline Defined `KeyGen` Capability Matrix**:
    *   Call `gnsi.credentialz.v1.Credentialz.CanGenerateKey` for each of the
        7 standard SSH `KeyGen` enum values:
        *   `KEY_GEN_SSH_KEY_TYPE_RSA_2048 (1)`
        *   `KEY_GEN_SSH_KEY_TYPE_ECDSA_P_256 (2)`
        *   `KEY_GEN_SSH_KEY_TYPE_ECDSA_P_521 (3)`
        *   `KEY_GEN_SSH_KEY_TYPE_EDDSA_ED25519 (4)`
        *   `KEY_GEN_SSH_KEY_TYPE_RSA_4096 (5)`
        *   `KEY_GEN_SSH_KEY_TYPE_RSA_3072 (6)`
        *   `KEY_GEN_SSH_KEY_TYPE_ECDSA_P_384 (7)`
    *   Verify the DUT responds to each call with gRPC status `OK (0)` and a
        valid boolean `CanGenerateKeyResponse.can_generate` reflecting the
        device's actual key-generation capability for that algorithm (or
        `UNIMPLEMENTED (12)` if on-device key generation capability queries are
        not implemented; if `UNIMPLEMENTED (12)` is returned for all defined
        algorithms, skip Steps 3–4 or accept `UNIMPLEMENTED (12)` as the pass
        status in Steps 3–4).
3.  **Unspecified `KeyGen` (`KEY_GEN_SSH_KEY_UNSPECIFIED`) Validation**:
    *   Call `gnsi.credentialz.v1.Credentialz.CanGenerateKey` with an empty
        `CanGenerateKeyRequest{}` (so
        `key_params = KEY_GEN_SSH_KEY_UNSPECIFIED (0)`).
    *   **Pass Criteria**: When `CanGenerateKey` is implemented on the DUT, the
        DUT MUST either reject the request with gRPC status
        `INVALID_ARGUMENT (3)` OR return gRPC status `OK (0)` with
        `CanGenerateKeyResponse.can_generate == false` (or `UNIMPLEMENTED (12)`
        only if the RPC was `UNIMPLEMENTED (12)` in Step 2).
    *   **Fail Criteria**: Returning gRPC status `OK (0)` with
        `CanGenerateKeyResponse.can_generate == true`.
4.  **Negative and Undefined `KeyGen` Enum Value Validation**:
    *   Call `gnsi.credentialz.v1.Credentialz.CanGenerateKey` with a negative
        enum value (`key_params = -1`) and with an out-of-range undefined
        `KeyGen` enum value (`key_params = 999`).
    *   **Pass Criteria**: When `CanGenerateKey` is implemented on the DUT, for
        both requests the DUT MUST either reject the request with gRPC status
        `INVALID_ARGUMENT (3)` OR return gRPC status `OK (0)` with
        `CanGenerateKeyResponse.can_generate == false` (or `UNIMPLEMENTED (12)`
        only if the RPC was `UNIMPLEMENTED (12)` in Step 2).
    *   **Fail Criteria**: Returning gRPC status `OK (0)` with
        `CanGenerateKeyResponse.can_generate == true` for either value.
5.  **Post-Validation Integrity**:
    *   Re-invoke `gnsi.credentialz.v1.Credentialz.GetPublicKeys` and query
        `/system/ssh-server/state/active-host-certificate-version` and
        `/system/ssh-server/state/active-host-certificate-created-on` via
        `gNMI.Get` to confirm that the read-only `CanGenerateKey` queries did
        not alter the DUT's SSH host keys or active host certificate state.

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
  gnmi:
    gNMI.Get:
    gNMI.Subscribe:
      on_change: true
  gnsi:
    credentialz.v1.Credentialz.CanGenerateKey:
    credentialz.v1.Credentialz.GetPublicKeys:
    credentialz.v1.Credentialz.RotateHostParameters:
```

## Required DUT platform

* KNE or physical DUT supporting gNSI Credentialz.
