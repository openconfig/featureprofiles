# Pathz-1: Path-level Authorization (1-4) tests

## Summary

Test gNSI Pathz API behaviors and path-level authorization enforcement.

## Testbed type

* [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Baseline Setup

#### DUT service setup

Configure the DUT to enable the following services (that are using gRPC) and
use mTLS for authentication:

* gNMI
* gNSI

The support of SPIFFE-ID should NOT require explicitly pre-configured local
users in the DUT config.

#### Client certs

Prepare the following client certs with the specified SPIFFE ID:

* `gnmi_admin` with `spiffe://test-realm.foo.bar/role/admin`
* `gnmi_reader` with `spiffe://test-realm.foo.bar/role/reader`
* `gnmi_unauthorized` with `spiffe://test-realm.foo.bar/role/unauthorized`

#### Pathz Authorization Policy

The policy used for enforcement tests is defined below.

```json
{
  "rules": [
    {
      "id": "allow-reader-read-system",
      "user": "spiffe://test-realm.foo.bar/role/reader",
      "path": {
        "elem": [
          {"name": "system"}
        ]
      },
      "action": "ACTION_PERMIT",
      "mode": "MODE_READ"
    },
    {
      "id": "deny-reader-write-system",
      "user": "spiffe://test-realm.foo.bar/role/reader",
      "path": {
        "elem": [
          {"name": "system"}
        ]
      },
      "action": "ACTION_DENY",
      "mode": "MODE_WRITE"
    },
    {
      "id": "allow-admin-write-interfaces",
      "group": "admin-group",
      "path": {
        "elem": [
          {"name": "interfaces"},
          {"name": "interface"}
        ]
      },
      "action": "ACTION_PERMIT",
      "mode": "MODE_WRITE"
    },
    {
      "id": "deny-admin-write-port1",
      "user": "spiffe://test-realm.foo.bar/role/admin",
      "path": {
        "elem": [
          {"name": "interfaces"},
          {"name": "interface", "key": {"name": "<DUT_PORT1>"}}
        ]
      },
      "action": "ACTION_DENY",
      "mode": "MODE_WRITE"
    }
  ],
  "groups": [
    {
      "name": "admin-group",
      "users": [
        {"name": "spiffe://test-realm.foo.bar/role/admin"}
      ]
    }
  ]
}
```

### Pathz-1.1: Policy Rotation and Freshness Verification

This test verifies the rotation mechanism of the Pathz policy and the
correctness of the telemetry reporting the policy status.

#### Procedure:

1.  **Initial Push**:
    *   Use `gNSI.Pathz.Rotate` to push the baseline Pathz policy.
    *   Set `version` to `v1` and `created_on` to a valid timestamp (e.g., `100`).
    *   Do **not** finalize yet.
2.  **Telemetry Verification (Sandbox)**:
    *   Verify that the sandbox policy version and creation time are updated in telemetry:
        *   `/system/gnmi-pathz-policies/policies/policy[instance=SANDBOX]/state/version` should be `v1`.
        *   `/system/gnmi-pathz-policies/policies/policy[instance=SANDBOX]/state/created-on` should match the pushed timestamp.
3.  **Rollback on Disconnect**:
    *   Close the gRPC session without sending `Finalize`.
    *   Verify that the sandbox policy is cleared or rolled back.
4.  **Finalize Rotation**:
    *   Start a new rotation, push the policy (`v1`), and send `Finalize`.
    *   Verify that the active policy is now updated:
        *   `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/version` should be `v1`.
        *   `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/created-on` should match the timestamp.
5.  **Get Verification**:
    *   Call `gNSI.Pathz.Get` and verify that the returned policy matches the pushed `v1` policy.
6.  **Force Overwrite**:
    *   Attempt to push the same policy version `v1` without changing the version string. The rotation should fail with an error.
    *   Push the policy again with the same version string `v1` but set `force_overwrite` to `true`. The rotation should succeed and can be finalized.

### Pathz-1.2: Path-level Authorization Enforcement

This test verifies that the DUT enforces the Pathz policy correctly using the
"Best Match" algorithm.

#### Procedure:

1.  **Push Policy**:
    *   Ensure the baseline Pathz policy is active (from Pathz-1).
2.  **Verify Reader Access (Read Permitted, Write Denied)**:
    *   Use `gnmi_reader` to perform a `gNMI.Get` on `/system/config/hostname`.
        *   Expect: **Success** (allowed by `allow-reader-read-system`).
        *   Telemetry check: `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path[name=/system/config/hostname]/state/reads/access-accepts` increments.
    *   Use `gnmi_reader` to perform a `gNMI.Set` (update) on `/system/config/hostname`.
        *   Expect: **Permission Denied** (blocked by `deny-reader-write-system`).
        *   Telemetry check: `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path[name=/system/config/hostname]/state/writes/access-rejects` increments.
3.  **Verify Admin Group Access (Group Permit, Specific User Deny)**:
    *   Use `gnmi_admin` (member of `admin-group`) to perform a `gNMI.Set` (update) on `/interfaces/interface[name=<DUT_PORT2>]/config/description`.
        *   Expect: **Success** (allowed by `allow-admin-write-interfaces` via group membership).
    *   Use `gnmi_admin` to perform a `gNMI.Set` (update) on `/interfaces/interface[name=<DUT_PORT1>]/config/description`.
        *   Expect: **Permission Denied** (blocked by `deny-admin-write-port1` which overrides the group permit because user-specific rule is more specific).
4.  **Verify Default Deny**:
    *   Use `gnmi_unauthorized` to perform any `gNMI.Get` or `gNMI.Set`.
        *   Expect: **Permission Denied** (implicit deny).

### Pathz-1.3: Pathz Policy Verification via Probe RPC

This test verifies the `gNSI.Pathz.Probe` RPC functionality.

#### Procedure:

1.  **Probe Active Policy**:
    *   Use `gNSI.Pathz.Probe` to check access for `spiffe://test-realm.foo.bar/role/reader` to `/system` with `MODE_READ`.
        *   Expect: `action: ACTION_PERMIT` in the response.
    *   Use `gNSI.Pathz.Probe` to check access for `spiffe://test-realm.foo.bar/role/reader` to `/system` with `MODE_WRITE`.
        *   Expect: `action: ACTION_DENY` in the response.
2.  **Probe Sandbox Policy (During Rotation)**:
    *   Start a rotation and push a new policy that denies all access to `/system` for `spiffe://test-realm.foo.bar/role/reader`.
    *   Before finalization, call `gNSI.Pathz.Probe` specifying `policy_instance: POLICY_INSTANCE_SANDBOX`.
        *   Expect: `action: ACTION_DENY` for `MODE_READ` on `/system`.
    *   Call `gNSI.Pathz.Probe` specifying `policy_instance: POLICY_INSTANCE_ACTIVE`.
        *   Expect: `action: ACTION_PERMIT` (still using active `v1` policy).
    *   Abort the rotation.

### Pathz-1.4: Policy Removal via CLI

This test verifies that a Pathz policy can be removed from the device using vendor-native CLI commands, and that this removal is correctly reflected in the gNSI Pathz service.

#### Procedure:

1.  **Push Policy**:
    *   Use `gNSI.Pathz.Rotate` to push a test Pathz policy and finalize it.
2.  **Verify Policy Active**:
    *   Call `gNSI.Pathz.Get` and verify that the returned policy is active.
3.  **Removal via CLI**:
    *   Access the DUT via vendor-native CLI (using console or SSH).
    *   Execute the vendor-specific command to remove the Pathz policy.
4.  **Verify Policy Cleared**:
    *   Call `gNSI.Pathz.Get` and verify that no policy is returned (or an empty policy is returned, or the RPC returns an error indicating no policy is configured).

### Pathz-1.5: Pathz Probe Input Validation

This test verifies that the `gnsi.pathz.v1.Pathz.Probe` RPC strictly validates
mandatory request fields and enum values, failing closed with an
`INVALID_ARGUMENT (3)` gRPC error rather than returning `OK (0)` with
`ACTION_DENY`. Silently returning `OK` (`ACTION_DENY`) for malformed probe
requests masks client request construction errors as legitimate policy denials
during security auditing and pre-deployment policy verification.

#### Procedure:

1.  **Baseline Active Policy Setup and gNMI Subscription Verification**:
    *   Record the DUT's pre-test active Pathz policy via `gNSI.Pathz.Get`
        (`POLICY_INSTANCE_ACTIVE`, if set), then use `gNSI.Pathz.Rotate` to
        push and finalize the baseline Pathz policy defined in `Baseline Setup`
        using a unique version string (`version = "v1-probe-validation"`,
        `created_on = 1700000000` Unix seconds, or `force_overwrite = true`)
        over the DUT management gRPC endpoint (applicable over both IPv4 and
        IPv6 management transport).
    *   Use `gNMI.Subscribe` (`ON_CHANGE` / `SAMPLE` with bounded timeout; no
        static sleep) to verify that:
        *   `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/instance`
            equals `ACTIVE`.
        *   `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/version`
            equals `"v1-probe-validation"`.
        *   `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/created-on`
            matches `UploadRequest.created_on` in represented time
            (`oc-types:timeticks64` nanoseconds since Unix epoch, i.e.,
            `1700000000000000000`).
    *   Confirm positive baseline behavior with both an unkeyed and a keyed
        `gnmi.Path`:
        *   Call `gNSI.Pathz.Probe` with
            `user = "spiffe://test-realm.foo.bar/role/reader"`,
            `path = /system/state/hostname`
            (`elem: [{name: "system"}, {name: "state"}, {name: "hostname"}]`),
            `mode = MODE_READ (1)`, and
            `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
            *   Expect: gRPC status `OK (0)` with `action = ACTION_PERMIT` and
                `version = "v1-probe-validation"`.
        *   Call `gNSI.Pathz.Probe` with
            `user = "spiffe://test-realm.foo.bar/role/admin"`,
            `path = /interfaces/interface[name=<DUT_PORT1>]/config/description`
            (where `<DUT_PORT1>` is a literal placeholder interface name
            matching the `deny-admin-write-port1` rule in `Baseline Setup`, not
            a physical port acquired via `dut.Port(...)` on `dut.testbed`),
            `mode = MODE_WRITE (2)`, and
            `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
            *   Expect: gRPC status `OK (0)` with `action = ACTION_DENY` and
                `version = "v1-probe-validation"`.
    *   Record baseline counter values under
        `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/reads/access-accepts`,
        `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/reads/access-rejects`,
        `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/writes/access-accepts`,
        and
        `/system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/writes/access-rejects`.
2.  **Unspecified and Undefined `Mode` Validation**:
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`,
        `path = /system/state/hostname`, `mode = MODE_UNSPECIFIED (0)`, and
        `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)`
            (including `ACTION_DENY`) is a test failure.
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`,
        `path = /system/state/hostname`, an undefined enum value `mode = 99`
        (outside `{MODE_READ (1), MODE_WRITE (2)}`), and
        `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)`
            (including `ACTION_DENY`) is a test failure.
3.  **Unspecified, Undefined, and Inactive Sandbox `PolicyInstance` Validation**:
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`,
        `path = /system/state/hostname`, `mode = MODE_READ (1)`, and
        `policy_instance = POLICY_INSTANCE_UNSPECIFIED (0)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)` is a
            test failure.
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`,
        `path = /system/state/hostname`, `mode = MODE_READ (1)`, and an
        undefined enum value `policy_instance = 99`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)` is a
            test failure.
    *   With no active `gNSI.Pathz.Rotate` stream open, call `gNSI.Pathz.Probe`
        with `user = "spiffe://test-realm.foo.bar/role/reader"`,
        `path = /system/state/hostname`, `mode = MODE_READ (1)`, and
        `policy_instance = POLICY_INSTANCE_SANDBOX (2)`.
        *   Expect: gRPC status `FAILED_PRECONDITION (9)`, `NOT_FOUND (5)`, or
            `INVALID_ARGUMENT (3)`. Returning `OK (0)` is a test failure.
4.  **Empty `user` Validation**:
    *   Call `gNSI.Pathz.Probe` with `user = ""`,
        `path = /system/state/hostname`, `mode = MODE_READ (1)`, and
        `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)` is a
            test failure.
5.  **Missing and Empty `gnmi.Path` Validation**:
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`, an omitted `path`
        field (`nil`), `mode = MODE_READ (1)`, and
        `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)`
            (including `ACTION_DENY`) is a test failure.
    *   Call `gNSI.Pathz.Probe` with
        `user = "spiffe://test-realm.foo.bar/role/reader"`, an empty
        `gnmi.Path{}` (`elem` length `0`), `mode = MODE_READ (1)`, and
        `policy_instance = POLICY_INSTANCE_ACTIVE (1)`.
        *   Expect: gRPC status `INVALID_ARGUMENT (3)`. Returning `OK (0)`
            (including `ACTION_DENY`) is a test failure.
6.  **Sequential Burst Resilience, Post-Validation Integrity, and Cleanup**:
    *   Send a burst of `25` sequential malformed `gNSI.Pathz.Probe` requests
        cycling through `mode = 99`, omitted `path`, `user = ""`, and
        `policy_instance = 0`. Verify every request returns
        `INVALID_ARGUMENT (3)` without AAA session exhaustion or gRPC server
        degradation.
    *   Re-invoke the baseline positive `gNSI.Pathz.Probe` calls from Step 1
        and verify they still return `OK (0)` with the expected `action` and
        `version = "v1-probe-validation"`.
    *   Verify via `gNMI.Get` that
        `/system/gnmi-pathz-policies/policies/policy[instance=ACTIVE]/state/version`
        remains `"v1-probe-validation"` and that the rejected malformed `Probe`
        requests did not increment the recorded `gnmi-pathz-policy-counters`
        leaves.
    *   Restore the DUT's pre-test Pathz policy state upon test completion so
        the DUT returns to its baseline operational state.

## Canonical OC

```json
{
  "system": {
    "config": {
      "hostname": "dut"
    }
  }
}
```

<!-- disableFinding(LINE_OVER_80) -->
## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths and RPCs intended to be covered by this test.

```yaml
paths:
  /system/gnmi-pathz-policies/policies/policy/state/instance:
  /system/gnmi-pathz-policies/policies/policy/state/version:
  /system/gnmi-pathz-policies/policies/policy/state/created-on:
  /system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/reads/access-accepts:
  /system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/reads/access-rejects:
  /system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/writes/access-accepts:
  /system/grpc-servers/grpc-server/gnmi-pathz-policy-counters/paths/path/state/writes/access-rejects:

rpcs:
  gnsi:
    pathz.v1.Pathz.Rotate:
    pathz.v1.Pathz.Probe:
    pathz.v1.Pathz.Get:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
```

## Required DUT platform

* KNE or physical DUT supporting gNSI Pathz.
