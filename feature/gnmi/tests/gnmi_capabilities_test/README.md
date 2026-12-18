# gNMI-1.31: gNMI Capabilities Conformance

## Summary

This test validates that the `CapabilityResponse` returned by the DUT gNMI
server conforms to the
[gNMI specification](https://github.com/openconfig/reference/blob/master/rpc/gnmi/gnmi-specification.md)
sections 2.6.1 (The ModelData message) and 3.2 (Capability Discovery),
including 3.2.2 (`CapabilityResponse`), and to the `ModelData` and `Encoding`
definitions in
[`gnmi.proto`](https://github.com/openconfig/gnmi/blob/master/proto/gnmi/gnmi.proto).

Clients, controllers and conformance tools use the `Capabilities` RPC to
discover which YANG modules and encodings a target supports. A malformed
response breaks capability negotiation even when the data paths work. This
test checks the `gNMI_version`, `supported_models` and `supported_encodings`
fields of the `CapabilityResponse`.

The test is read-only and pushes no configuration. The following items are
intentionally not applicable:

*   **ATE and traffic**: `Capabilities` is a management-plane RPC; there is no
    data-plane behavior to validate.
*   **IP addresses and interface configuration**: the test configures nothing.
    List paths use wildcard keys, for example `[name=*]`.
*   **Waits and sleeps**: every check is an immediate gNMI request with a
    deadline. `time.Sleep` must not be used anywhere in the test.
*   **Streaming cadence**: telemetry update intervals are covered by the gNMI
    telemetry tests, not by this test.

## Testbed type

*   [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)
*   A single DUT with no ATE and no DUT data-plane ports. The test reaches the
    DUT gNMI service over the management gRPC connection provided by the
    testbed binding.

## Procedure

### Test at a glance

| Subtest     | What it checks                                       |
| ----------- | ---------------------------------------------------- |
| gNMI-1.31.1 | `Capabilities` works and the reply is complete       |
| gNMI-1.31.2 | Bare model names; OC versions X.Y.Z; core publisher  |
| gNMI-1.31.3 | 7 core OpenConfig modules listed by exact name       |
| gNMI-1.31.4 | Those core modules actually return data              |
| gNMI-1.31.5 | Only standard encodings (0 to 4); `JSON_IETF` listed |
| gNMI-1.31.6 | Each advertised encoding works for Get and Subscribe |
| gNMI-1.31.7 | Bad encodings are rejected; server stays up          |
| gNMI-1.31.8 | Replies are stable and the DUT is healthy afterwards |

### Test environment setup

#### Constants and definitions

Names in capital letters are used throughout the procedure.

**Time limits**

*   `RPC_DEADLINE` = 30 seconds. The maximum time for a single request.
*   `WILDCARD_DEADLINE` = 60 seconds. The maximum time for reading a path
    with a wildcard key such as `[name=*]`, which can return many values.
*   `BOOT_TIME_TOLERANCE` = 10 seconds (10,000,000,000 nanoseconds). How much
    `boot-time` may drift without being treated as a reboot.

**Format rules**

| Name         | Pattern                      | Matches             | Does not match      |
| ------------ | ---------------------------- | ------------------- | ------------------- |
| `SEMVER_RE`  | `^\d+\.\d+\.\d+$`            | `3.3.0`             | `2024-09-24`, `1.0` |
| `REVDATE_RE` | `^\d{4}-\d{2}-\d{2}$`        | `2024-09-24`        | `3.3.0`             |
| `YANG_ID_RE` | `^[A-Za-z_][A-Za-z0-9_.-]*$` | `openconfig-system` | `http://x:y`        |

*   `SEMVER_RE` deliberately rejects suffixes such as `1.0.0-beta`;
    OpenConfig versions never use them.
*   `YANG_ID_RE` is the RFC 7950 rule for a YANG module name.
*   `BARE(name)` is the part of `name` after the last `:`. For example,
    `BARE("http://openconfig.net/yang/system:openconfig-system")` is
    `openconfig-system`. A name without `:` is returned unchanged.
*   `OC_ORG` = `OpenConfig working group`. This is the publisher named in the
    `organization` statement of every core OpenConfig module. It is compared
    ignoring case and leading or trailing whitespace.

**Encodings** (values of the `gnmi.Encoding` enum)

| Name                | Values                                                   |
| ------------------- | -------------------------------------------------------- |
| `STD_ENCODINGS`     | `JSON` 0, `BYTES` 1, `PROTO` 2, `ASCII` 3, `JSON_IETF` 4 |
| `DATA_ENCODINGS`    | `JSON` 0, `PROTO` 2, `JSON_IETF` 4                       |
| `INVALID_ENCODINGS` | `5`, `100` (not defined in `gnmi.Encoding`)              |

*   `STD_ENCODINGS` are exactly the keys of the generated `gnmi.Encoding_name`
    map.

**Module lists**

*   `REQUIRED_CORE_MODULES` (7 modules, must be advertised):
    `openconfig-system`, `openconfig-interfaces`,
    `openconfig-network-instance`, `openconfig-platform`, `openconfig-acl`,
    `openconfig-lldp`, `openconfig-lacp`.
*   `REPORTED_CORE_MODULES` (6 modules, logged only):
    `openconfig-if-ip`, `openconfig-if-ethernet`, `openconfig-if-aggregate`,
    `openconfig-bgp`, `openconfig-routing-policy`, `openconfig-qos`.

**Load settings**

| Name                       | Value      | Used in     |
| -------------------------- | ---------- | ----------- |
| `SEQ_ITERATIONS`           | 20         | gNMI-1.31.8 |
| `CONCURRENT_CLIENTS`       | 4          | gNMI-1.31.8 |
| `CALLS_PER_CLIENT`         | 10         | gNMI-1.31.8 |
| `SENTINEL_SAMPLE_INTERVAL` | 10 seconds | gNMI-1.31.7 |

#### Execution rules

*   **Subtests**: run every subtest with `t.Run`. A failed check is reported
    with `t.Error` and does not skip later subtests, so every subtest runs
    even on a non-conformant DUT.
*   **Request rule**:
    *   Every path in every gNMI request uses `origin` `openconfig`.
    *   Every unary request, and every connection that the test dials itself
        (gNMI-1.31.8 step 2), has a deadline of `RPC_DEADLINE`.
    *   Every `Subscribe` stream has a deadline of `RPC_DEADLINE`
        (`WILDCARD_DEADLINE` for wildcard paths). The only exception is the
        sentinel stream in gNMI-1.31.7, which is cancelled at the end of that
        subtest.
    *   A stream is cancelled as soon as its expected final response
        (`sync_response`, error or EOF) arrives.
    *   A request rejected for exceeding a server limit (`RESOURCE_EXHAUSTED`),
        or a connection that cannot be established in gNMI-1.31.8, still fails
        the check, but with a distinct message. This keeps a rate or
        connection limit from being mistaken for a `Capabilities` defect.
    *   The test never needs more concurrent sessions or requests than vendor
        defaults allow.
*   **State read rule** (how state leaves are read, unless a step says
    otherwise):
    *   Each path is read with its own `gNMI.Subscribe` request, with `mode`
        `ONCE` and `encoding` `READ_ENC` (defined in setup step 3). This is
        the read pattern featureprofiles tests use on every vendor. `Get` is
        tested separately in gNMI-1.31.6.
    *   Values are decoded against the OpenConfig schema. Identity values
        (such as `DEFAULT_INSTANCE`) are accepted with or without their module
        prefix (RFC 7951). Path elements in a response may also carry a YANG
        module prefix (for example `openconfig-system:system`); the prefix is
        ignored when decoding.
    *   Paths are not batched: a request with more than 1 path fails as a
        whole when 1 path is rejected, which would hide which module is not
        served.
    *   Every read result falls into one of 3 classes:

        | Class       | Meaning                                                              |
        | ----------- | -------------------------------------------------------------------- |
        | Present     | At least 1 update with a decoded value                               |
        | Not present | No update before `sync_response`, `NOT_FOUND`, or no-value update    |
        | Error       | Any other error code, an undecodable single-leaf value, or a timeout |

    *   A not-present result caused by an update with no value is logged.
    *   For wildcard paths, updates that cannot be decoded are logged as
        warnings, and the checks apply to the decoded values.
*   **Comparison rule** (used by gNMI-1.31.7 and gNMI-1.31.8): two
    `CapabilityResponse` messages are equal when:
    *   their `gNMI_version` values are equal,
    *   their `supported_models`, sorted by `{name, organization, version}`,
        are equal, and
    *   their `supported_encodings` are equal as multisets.
*   **Rejection rule** (used by gNMI-1.31.7 steps 2 to 4):
    *   Expected: the request fails with `UNIMPLEMENTED` or
        `INVALID_ARGUMENT`.
    *   Any other error code returned by the server also counts as rejected,
        with a warning that cites the gNMI specification.
    *   `NOT_FOUND` does not count as rejected: it shows that the server
        accepted the request, including its encoding, and looked up data
        that does not exist. It is handled like an `OK` response.
    *   The check fails only on an `OK` or `NOT_FOUND` response, a delivered
        update, or expiry of the test's own deadline (`DEADLINE_EXCEEDED`
        raised by the client context). A server that does not answer has
        not rejected the request.
*   **Setup failure rule**:
    *   If `Capabilities` fails in setup step 2: gNMI-1.31.1 step 1 reports
        it, and gNMI-1.31.2, gNMI-1.31.3 and gNMI-1.31.5 through gNMI-1.31.8
        each stop with `t.Fatal`, because there is no `CAP_0`. `READ_ENC` is
        set to `PROTO`, and gNMI-1.31.4 still runs.
    *   If the hostname read in setup step 4 is not present, an error or
        empty: the whole test stops with `t.Fatal`, because gNMI-1.31.4,
        gNMI-1.31.6 and gNMI-1.31.8 compare against `HOSTNAME`.
    *   If the boot-time read in setup step 4 is not present, an error or not
        greater than 0: only gNMI-1.31.8 step 3 fails.
*   **Numeric enum values**: the values in `INVALID_ENCODINGS` are the only
    numeric enum values in the test, because undefined values have no
    generated names. All other encodings use the generated `gnmi.Encoding`
    constants.

#### Setup steps

*   Step 1 - Use the baseline DUT configuration only (see Canonical OC). The
    baseline must enable the gNMI service and OpenConfig model support on the
    gNMI server. The test sends no `gNMI.Set` request and no CLI
    configuration. Obtain the Ondatra default gNMI client for the DUT.
*   Step 2 - Send `gNMI.Capabilities` with an empty `CapabilityRequest{}` and
    store the response as `CAP_0`. No subtest before gNMI-1.31.7 sends
    another `Capabilities` request.
*   Step 3 - Before any assertion, compute these values from
    `CAP_0.supported_encodings`. Setup step 4 and gNMI-1.31.4 through
    gNMI-1.31.8 use them, so each of those subtests can also run on its own:
    *   `ADV_STD`: the advertised values that are keys of
        `gnmi.Encoding_name`.
    *   `ADV_DATA_ENC`: the values in both `ADV_STD` and `DATA_ENCODINGS`.
    *   `NON_ADV_STD_ENC`: the values in `STD_ENCODINGS` that are not in
        `ADV_STD`.
    *   `TESTED_INVALID_ENC`: the values in `INVALID_ENCODINGS` that are not
        advertised. Log any value of `INVALID_ENCODINGS` that is advertised
        and therefore skipped.
    *   `READ_ENC`: `PROTO` if `PROTO` is in `ADV_STD`, otherwise `JSON_IETF`.
*   Step 4 - Read these leaves using the state read rule:
    *   `/system/state/hostname`, stored as `HOSTNAME`. Must be present and
        non-empty.
    *   `/system/state/software-version`, logged only, to identify the
        software release. A missing value or error is logged and does not fail
        the test.
    *   `/system/state/boot-time`, stored as `BOOT_TIME_0` (nanoseconds since
        the Unix epoch). Must be present and greater than 0.

### gNMI-1.31.1 - Baseline CapabilityResponse

This control subtest confirms that `Capabilities` works and that the reply
carries the mandatory content, so that a failure in a later subtest points to
the content of the reply rather than to connectivity or authentication.

*   Step 1 - Verify that the `Capabilities` request in setup step 2 returned
    `OK` and a non-nil `CAP_0`.
*   Step 2 - Verify that `CAP_0.gNMI_version` matches `SEMVER_RE`.
*   Step 3 - Verify that `CAP_0.supported_models` has at least 1 entry and
    that no entry has an empty `name`.
*   Step 4 - Verify that `CAP_0.supported_encodings` has at least 1 value.
*   Step 5 - Log `gNMI_version`, the number of models, and every encoding as
    a raw integer with its name, where the name is defined.

**Pass when**

*   `Capabilities` returns `OK` and a non-nil reply.
*   `gNMI_version` looks like `X.Y.Z`, for example `0.10.0`.
*   At least 1 model and at least 1 encoding are listed.
*   No model has an empty name.

**Fails when** any of the above is not true.

### gNMI-1.31.2 - ModelData Naming and Versioning

Clients look up modules by name and compare versions. Every OpenConfig and
IETF entry must therefore use the bare YANG module name, and every OpenConfig
module must report its OpenConfig version (`X.Y.Z`, from its
`openconfig-extensions:openconfig-version` statement). `gnmi.proto` defines
`ModelData.version` as a semantic version, so a YANG revision date is not
valid for an OpenConfig module.

Entries are classified by `BARE(name)`, so the classification also works for
names that are malformed. Each kind of problem has its own counter, so a
prefixed name does not hide a bad version on the same entry.

*   Step 1 - Classify every entry in `CAP_0.supported_models`:
    *   **OpenConfig module**: `BARE(name)` starts with `openconfig-`.
    *   **IETF module**: `BARE(name)` starts with `ietf-`.
    *   **Vendor-native module**: everything else.
*   Step 2 - Name check (OpenConfig and IETF modules): the `name` must match
    `YANG_ID_RE`. A name with `:` or `/`, or one starting with `http://`,
    `https://` or `urn:`, does not match.
    *   Count each failing entry in `malformed_name_entries`.
    *   Of those, count the OpenConfig entries whose name contains `:` in
        `namespace_prefixed_entries`. Example:
        `http://openconfig.net/yang/system:openconfig-system`.
    *   Log vendor-native names that do not match as warnings only; they are
        outside the OpenConfig scope of this test.
*   Step 3 - Version check (OpenConfig modules): the `version` must match
    `SEMVER_RE`, for example `3.3.0`. Modules whose `BARE(name)` ends with
    `-deviations` or `-augments` are skipped, because they are not published
    OpenConfig models.
    *   Count each failing entry in `oc_non_semver_entries`.
    *   Of those, count the entries whose `version` is a date (matches
        `REVDATE_RE`, for example `2024-09-24`) in
        `oc_revision_date_entries`.
*   Step 4 - Publisher check (core modules): for every entry whose
    `BARE(name)` is in `REQUIRED_CORE_MODULES` or `REPORTED_CORE_MODULES`, the
    `organization` must equal `OC_ORG`. The gNMI specification defines
    `organization` as the publisher of the model.
    *   Count each failing entry in `oc_wrong_org_entries`.
    *   Log the `organization` of other OpenConfig modules without checking it.
*   Step 5 - Log the `version` of every IETF and vendor-native module without
    checking it; the specification defines no version format for them.
*   Step 6 - Log the total number of entries and every counter. For each
    counter above 0, log up to 20 offending `{name, organization, version}`
    entries.

**Pass when**

*   Every OpenConfig and IETF model name is a bare module name, for example
    `openconfig-system`, with no `http://...:` prefix
    (`malformed_name_entries` = 0).
*   Every OpenConfig model version looks like `X.Y.Z`, not a date such as
    `2024-09-24` (`oc_non_semver_entries` = 0). Models ending in
    `-deviations` or `-augments` are excluded.
*   Every core OpenConfig model names `OpenConfig working group` as its
    publisher (`oc_wrong_org_entries` = 0).

**Fails when** any of the above is not true. The log lists up to 20
offending models for each failed rule.

### gNMI-1.31.3 - Core OpenConfig Modules Advertised by Exact Name

Clients find a module by comparing `ModelData.name` with the module name.
Matching on a substring, a suffix or a name with the prefix stripped lets a
wrong name pass unnoticed, so this subtest requires an exact match. Names and
versions were already checked in gNMI-1.31.2, so this subtest checks presence
only.

*   Step 1 - For each module in `REQUIRED_CORE_MODULES` and
    `REPORTED_CORE_MODULES`, search `CAP_0.supported_models` for an entry whose
    `name` is exactly the module name (case-sensitive). Substring, suffix,
    prefix-stripping and case-insensitive matching are not allowed.
*   Step 2 - Log a table with the columns `module`, `set` (required or
    reported), `found`, `version` and `organization`.
*   Step 3 - Log `exact_name_matches_required = <N>/7` and
    `exact_name_matches_reported = <M>/6`. Reported modules are logged only,
    because some implementations let the operator choose which OpenConfig
    models are loaded.

**Pass when**

*   Every module in `REQUIRED_CORE_MODULES` is listed under its exact name.

**Fails when** any required module is missing or listed under a different
name, for example
`http://openconfig.net/yang/system:openconfig-system`.

### gNMI-1.31.4 - Advertised Core Modules Are Served

An advertised module must also return data. This subtest reads 1
representative leaf for each module in `REQUIRED_CORE_MODULES`, using
the state read rule. It does not depend on gNMI-1.31.3 or on `CAP_0`, because
whether data is served does not depend on how the module is named. Wildcard
paths use `WILDCARD_DEADLINE`.

*   Step 1 - Tier A (the data always exists, so a value **must** be
    returned):
    *   **openconfig-system**: read `/system/state/hostname`.
        Pass if it equals `HOSTNAME`.
    *   **openconfig-interfaces**: read
        `/interfaces/interface[name=*]/state/oper-status`.
        Pass if at least 1 interface is returned and every value is one of
        `UP`, `DOWN`, `TESTING`, `UNKNOWN`, `DORMANT`, `NOT_PRESENT` or
        `LOWER_LAYER_DOWN`.
    *   **openconfig-network-instance** (2 reads; some implementations do not
        serve the `network-instance/state` container, so the step uses only
        leaves that every implementation of the list must serve):
        *   1a: read the name of every network instance from these leaves, in
            this order, and stop at the first read that returns the default
            network instance (the name returned by the
            `DefaultNetworkInstance` deviation):
            1.  `/network-instances/network-instance[name=*]/name` (the YANG
                list key).
            2.  `/network-instances/network-instance[name=*]/state/name`.
            3.  `/network-instances/network-instance[name=*]/config/name`.

            Implementations differ in which of these leaves they serve, so
            any 1 of them is accepted. Fail if none of the 3 reads returns the
            default network instance; log the result of every read.
        *   1b: read `/network-instances/network-instance[name=*]/state/type`.
            If it returns no data or an error, read
            `/network-instances/network-instance[name=*]/config/type` instead.
            If types are returned, exactly 1 instance must have the type
            `DEFAULT_INSTANCE`, and it must be the default network instance.
            If neither read returns a type, log it; it does not fail the
            test.
    *   **openconfig-platform**: read
        `/components/component[name=*]/state/type`.
        Pass if at least 1 component has the type `CHASSIS`.
*   Step 2 - Tier B (the data exists only if the feature is configured, so
    **"no data" is also a pass**; an error is a fail):
    *   **openconfig-lldp**: read `/lldp/state/enabled`.
        If returned, it must be `true` or `false`.
    *   **openconfig-acl**: read
        `/acl/acl-sets/acl-set[name=*][type=*]/state/name`.
        If returned, every name must be non-empty.
    *   **openconfig-lacp**: read
        `/lacp/interfaces/interface[name=*]/state/name`.
        If returned, every name must be non-empty.
    *   Why an error fails: `UNIMPLEMENTED` or `INVALID_ARGUMENT` means the
        server rejects a path of a module it says it supports. These paths are
        list keys or a top-level leaf, so any server that implements the
        module accepts them.

**Pass when**

*   Every Tier A read returns the expected value.
*   Every Tier B read returns either valid data or no data.

**Fails when** a Tier A read returns no data, an error or a wrong value, or a
Tier B read returns an error or an invalid value.

### gNMI-1.31.5 - Supported Encodings Enum Conformance

`supported_encodings` is a list of `gnmi.Encoding` values. Strongly typed
clients reject values that `gnmi.Encoding` does not define, so every
advertised value, not only the one a client plans to use, must be standard.

*   Step 1 - Verify that every value in `CAP_0.supported_encodings` is a key
    of `gnmi.Encoding_name` (do not compare against hard-coded numbers). Log
    every failing value as a raw integer.
*   Step 2 - Verify that `JSON_IETF` (4) is advertised. It is the encoding
    featureprofiles tests use for OpenConfig `Set` and `Get`.
*   Step 3 - Log the values computed in setup step 3, and any value that is
    listed more than once. Duplicates are logged only.

**Pass when**

*   Every advertised value is one of `STD_ENCODINGS` (0 to 4).
*   `JSON_IETF` is advertised.

**Fails when** any value is outside 0 to 4 (for example `42`), or `JSON_IETF`
is missing.

### gNMI-1.31.6 - Advertised Data Encodings Are Usable

An advertised encoding must work when a client asks for it. This subtest
reads the hostname with every advertised data encoding, using both `Get` and
`Subscribe`, and checks that the value comes back in a `TypedValue` field that
is valid for that encoding. Each check is reported under its own name, for
example `Get/JSON_IETF` or `Subscribe/PROTO`, so a failure shows both the
request type and the encoding.

*   Step 1 - Verify that `ADV_DATA_ENC` has at least 1 encoding, so this
    subtest cannot pass without testing anything.
*   Step 2 - `Get` check: for each encoding `E` in `ADV_DATA_ENC`, send
    `gNMI.Get` for the hostname with `encoding` `E`, trying the request
    shapes of `GET_TARGETS` in order, until 1 shape returns `OK` with at
    least 1 update:

    | Order | Path                      | `type`   |
    | ----- | ------------------------- | -------- |
    | 1     | `/system/config/hostname` | `CONFIG` |
    | 2     | `/system/state/hostname`  | `STATE`  |
    | 3     | `/system/state/hostname`  | `ALL`    |

    *   Why several shapes: the hostname always exists (setup step 4), but
        the configured leaf `/system/config/hostname` is not present when
        the hostname is set outside the OpenConfig configuration, and some
        implementations reject every `Get` with `type` `STATE`, whatever the
        encoding. No single shape works on every target, so the encoding is
        tested with the first shape that serves the hostname.
    *   A shape that returns an error, or `OK` with no update, is logged, and
        the next shape is tried. The check fails if no shape returns the
        hostname, except for the `NOT_FOUND` rule below; the failure lists
        the result of every shape.
    *   **Reference Get shape**: before the per-encoding checks, try every
        encoding in `ADV_DATA_ENC` (`READ_ENC` first) with every shape of
        `GET_TARGETS`, in order. The reference Get shape is the first shape
        that returns `OK` with at least 1 update. If no shape does, it is the
        first shape that returns `NOT_FOUND`. gNMI-1.31.7 steps 2 and 3 use
        it.
    *   **`NOT_FOUND` rule**: `NOT_FOUND` shows that the server accepted
        encoding `E` and looked up the hostname, which is not in its
        OpenConfig data for that shape (for example, a hostname set outside
        the OpenConfig configuration on a target that serves `Get` only with
        `type` `CONFIG`). If no shape returns the hostname with `E`, at least
        1 shape returned `NOT_FOUND` with `E`, and no shape returns the
        hostname with any advertised encoding, the `Get` check for `E`
        passes and the field and value checks below are skipped; log it.
        The value and field of `E` are still checked by step 3. If a shape
        returns the hostname with another encoding, `E` was not accepted on a
        shape that serves the hostname, and the check fails.
    *   The value must be in a field that is valid for `E`:

        | Encoding    | Valid `TypedValue` fields          |
        | ----------- | ---------------------------------- |
        | `JSON`      | `json_val`, or a scalar field      |
        | `JSON_IETF` | `json_ietf_val`, or a scalar field |
        | `PROTO`     | A scalar field (`string_val` here) |

    *   A scalar field is one of `string_val`, `int_val`, `uint_val`,
        `bool_val`, `double_val`, `decimal_val` or `leaflist_val`. The JSON
        fields carry JSON-encoded data; for a single leaf such as `hostname`,
        many implementations return the plain scalar value instead, which
        `gnmi.proto` allows ("the type of the value being included in the
        Update determines which field should be populated"). Log which form
        was returned. Any other field (for example `bytes_val`, `ascii_val`
        or `any_val`) fails the check.
    *   Decode every update against the OpenConfig schema at that update's
        path (config paths included). The decoded hostname must equal
        `HOSTNAME`. This accepts a value
        returned at the leaf or at a parent container, with or without module
        prefixes on member names and path elements.
*   Step 3 - `Subscribe` check: for each encoding `E` in `ADV_DATA_ENC`, send
    `gNMI.Subscribe` with `mode` `ONCE`, `encoding` `E` and 1 subscription for
    `/system/state/hostname`.
    *   At least 1 update must arrive that follows the field and decoding
        rules of step 2.
    *   A response with `sync_response` set to `true` must follow, within
        `RPC_DEADLINE`.

**Pass when**

*   At least 1 data encoding is advertised.
*   For every advertised data encoding, `Get` returns the hostname in a valid
    field and the value equals `HOSTNAME`, or the `NOT_FOUND` rule applies;
    and `Subscribe` returns the hostname in a valid field with the value
    `HOSTNAME`.
*   Every `Subscribe` ends with `sync_response`.

**Fails when** no data encoding is advertised, no `Get` request shape returns
the hostname for an advertised encoding and the `NOT_FOUND` rule does not
apply, a `Subscribe` request fails, the value is in a field that is not valid
for the encoding or differs from `HOSTNAME`, or `sync_response` is missing.

### gNMI-1.31.7 - Unsupported and Invalid Encodings Are Rejected

The gNMI specification (section 3.3.1) requires a target to answer a
`GetRequest` with an encoding it does not support with the error
`UNIMPLEMENTED` (named "Unimplemented" in the specification). This subtest
also accepts `INVALID_ARGUMENT`, because the gRPC or protobuf layers of some
servers reject an unknown enum value before the gNMI handler runs. Other
codes are handled by the rejection rule.

A sentinel stream stays open for the whole subtest. If the gNMI server crashes
or restarts while handling these requests, the sentinel stream breaks. Unary
requests alone would not show a restart, because gRPC reconnects
transparently and some test bindings retry `UNAVAILABLE` automatically.

*   Step 1 - Open the sentinel stream: send `gNMI.Subscribe` with `mode`
    `STREAM`, `encoding` `READ_ENC`, and 1 subscription for
    `/system/state/hostname` with `mode` `SAMPLE` and `sample_interval`
    `SENTINEL_SAMPLE_INTERVAL`.
    *   `sync_response` must arrive within `RPC_DEADLINE`.
    *   Keep the stream open and keep receiving on it until step 6. The
        regular samples also stop idle timeouts from closing it.
*   Step 2 - Non-advertised standard encodings: for each encoding `E` in
    `NON_ADV_STD_ENC`, send `gNMI.Get` with the reference Get shape
    (gNMI-1.31.6 step 2) and `encoding` `E`. The same request was accepted
    with an advertised encoding (it returned the hostname, or `NOT_FOUND`),
    so a rejection can only be caused by the encoding.
    *   If gNMI-1.31.6 did not run or found no reference Get shape, find it
        with the same procedure as gNMI-1.31.6 step 2.
    *   If no shape works, log a warning that steps 2 and 3 cannot be
        evaluated, and skip them. gNMI-1.31.6 step 2 reports that failure.
    *   `PROTO` or `JSON_IETF`: the request must be rejected. An `OK` or
        `NOT_FOUND` reply fails the check, because the target accepts an
        encoding it does not advertise.
    *   `JSON`, `BYTES` or `ASCII`: a rejection is expected, but an `OK` or
        `NOT_FOUND` reply is only a warning. `JSON` (0) is the protobuf
        default and is often treated as "not set", and `BYTES` and `ASCII`
        have no defined format for OpenConfig leaves.
*   Step 3 - Undefined encodings with `Get`: for each value `N` in
    `TESTED_INVALID_ENC`, send `gNMI.Get` with the reference Get shape and
    `encoding` `N`. The request must be rejected; `OK` or `NOT_FOUND` fails
    the check. This also guards the `NOT_FOUND` rule of gNMI-1.31.6: a
    target that answers `NOT_FOUND` whatever the encoding fails here.
*   Step 4 - Undefined encoding with `Subscribe`: if `100` is in
    `TESTED_INVALID_ENC`, send `gNMI.Subscribe` with `mode` `ONCE`, `encoding`
    `100` and 1 subscription for `/system/state/hostname`.
    *   No update may arrive.
    *   The stream must end with an error or EOF within `RPC_DEADLINE`; both
        count as a rejection.
*   Step 5 - Server health: send `gNMI.Capabilities` with an empty
    `CapabilityRequest{}`. It must return `OK`, and the reply must equal
    `CAP_0` under the comparison rule.
*   Step 6 - Sentinel check: the sentinel stream from step 1 must still be
    open, with no error received. Then cancel it.

**Pass when**

*   The sentinel stream opens (gets `sync_response`) and is still open at
    the end.
*   Every non-advertised `PROTO` or `JSON_IETF` request is rejected.
*   Every undefined-encoding request (`5`, `100`) is rejected, with no data
    returned.
*   `Capabilities` still returns `OK` with an unchanged reply.

Warnings (not failures): an `OK` or `NOT_FOUND` reply for `JSON`, `BYTES` or
`ASCII`, a rejection code other than `UNIMPLEMENTED` or `INVALID_ARGUMENT`,
and steps 2 and 3 not evaluated because no reference Get shape exists.

**Fails when** any pass condition is not met, including when a request in
steps 2 to 4 runs into the test's own deadline.

### gNMI-1.31.8 - Repeatability, Concurrency and DUT Health

While its configuration does not change, a target must return the same
capabilities on every request, including when several clients ask at once,
and after it has handled the invalid requests in gNMI-1.31.7.

*   Step 1 - Repeated requests: send `SEQ_ITERATIONS` `gNMI.Capabilities`
    requests back to back, with no delay. Each must return `OK`, and each
    reply must equal `CAP_0` under the comparison rule.
*   Step 2 - Concurrent clients: open `CONCURRENT_CLIENTS` new gNMI
    connections to the DUT (see the implementation notes). Run the clients at
    the same time. Each client sends its `CALLS_PER_CLIENT` `Capabilities`
    requests one after another, so at most `CONCURRENT_CLIENTS` requests are
    in flight at any time.
    *   A connection counts as established when its dial succeeds and its
        first `Capabilities` request returns `OK`.
    *   Every connection must be established, and every request must return
        `OK` with a reply equal to `CAP_0` under the comparison rule.
    *   This shows that new client connections and sessions are accepted end
        to end after gNMI-1.31.7.
*   Step 3 - DUT health: read `/system/state/boot-time` and
    `/system/state/hostname` using the state read rule.
    *   `boot-time` must be present and within `BOOT_TIME_TOLERANCE` of
        `BOOT_TIME_0`, which shows the DUT did not reboot.
    *   The hostname must still equal `HOSTNAME`.

**Pass when**

*   All `SEQ_ITERATIONS` + `CONCURRENT_CLIENTS` × `CALLS_PER_CLIENT` (60)
    requests return `OK` and equal `CAP_0`.
*   Every new connection is established.
*   `boot-time` is present and has not moved by more than
    `BOOT_TIME_TOLERANCE`, and the hostname is unchanged.

**Fails when** any of the above is not true.

### Implementation notes for the test code

*   **State reads (single leaf and wildcard)**: send a raw `gNMI.Subscribe`
    with `mode` `ONCE` and `encoding` `READ_ENC` on the default client, with
    a context that has the applicable deadline, and decode each update
    separately with `ytypes.SetNode` into an `oc.Root`, after removing any
    YANG module prefix from path element names. Do not use the Ondatra
    `gnmi.Get` or `gnmi.Lookup` helpers: they call `t.Fatalf` on any error
    and have no deadline, which would stop a subtest at the first error. Do
    not use `ygnmi.Lookup` or `ygnmi.LookupAll` either: they reject
    module-prefixed path elements, abort on an update with no value, and
    drop undecodable updates without reporting them.
*   **Network-instance reads in gNMI-1.31.4**: the list key leaf
    `network-instance/name` decodes into `oc.Root` like a state leaf. The
    `oc.Root` schema prefers state, so `ytypes.SetNode` ignores values at
    config paths; decode the `config/name` and `config/type` reads with the
    `ytypes.PreferShadowPath` option.
*   **JSON subtrees at a container path**: a `JSON` or `JSON_IETF` update
    may carry an object at a container path, for example
    `{"hostname": "dut"}` at `/system/state`. `oc.Root` has no `state` or
    `config` containers, so decode such an object member by member at
    path + member name (module prefixes removed), recursing into nested
    objects. A member that holds a list of objects is logged as not decoded.
    The update counts as decoded if at least 1 member decodes.
*   **Error classification**: use `status.FromError` to detect `NOT_FOUND`
    (wrapped gRPC errors are unwrapped). An update with a path but no value is
    not present; a single-leaf value that cannot be decoded is an error.
*   **`JSON` values in gNMI-1.31.6**: `ytypes.SetNode` rejects `json_val`.
    Decode the `json_val` bytes with the same decoder as `JSON_IETF`, for
    example by moving them into `json_ietf_val` first. Member names with or
    without a module prefix are accepted.
*   **Default client**: the Ondatra default gNMI client from
    `dut.RawAPIs().GNMI(t)` is shared with other tests. Use it, but do not
    close it.
*   **New connections in gNMI-1.31.8**: dial each with
    `introspect.DUTDialer(t, dut, introspect.GNMI).Dial(ctx)`, create a client
    with `gpb.NewGNMIClient(conn)`, and register
    `t.Cleanup(func() { conn.Close() })`.
*   **Cleanup registration**: register each cleanup on the `t` of the subtest
    that creates the resource, so the resource is released when that subtest
    ends. Register the sentinel stream's `cancel` right after creating its
    context.
*   **Goroutines**: goroutines that read the sentinel stream or send the
    concurrent requests in gNMI-1.31.8 must not call `t.Error` or `t.Fatal`.
    They send results over buffered channels.
    *   Concurrent requests: the subtest waits for all goroutines (for
        example with a `sync.WaitGroup`), then makes the assertions.
    *   Sentinel: gNMI-1.31.7 step 6 checks the result channel without
        blocking, cancels the context, then waits for the goroutine to exit.
    *   No goroutine blocks or outlives its subtest.

### Cleanup

*   The test changes no configuration and no operational state, so nothing
    needs to be rolled back. Requests with unsupported or undefined encodings
    leave nothing behind on the DUT.
*   Every `Subscribe` stream is cancelled, and every connection the test dials
    itself is closed, through `t.Cleanup()` on the subtest that created it.
    This happens even when a subtest fails. The shared Ondatra default client
    is not closed.
*   The DUT is verified to be in its original state by gNMI-1.31.7 step 6 (the
    gNMI server did not restart) and gNMI-1.31.8 steps 2 and 3 (new
    connections work, the DUT did not reboot, and the hostname is unchanged).

### Runtime

| Scenario                 | Time              |
| ------------------------ | ----------------- |
| Typical                  | About 3 min       |
| Worst case               | About 34 min      |
| Framework overhead       | Up to about 5 min |
| Recommended test timeout | 45 min            |

The worst case assumes every request hits its deadline: at most 50
sequential requests, 1 batch of `CONCURRENT_CLIENTS` connection dials, and
`CONCURRENT_CLIENTS` clients that each send `CALLS_PER_CLIENT` requests in
sequence. Framework overhead covers the default client connection and any
data collection done by the test framework.

## Canonical OC

This test pushes no configuration. The JSON below documents the baseline
configuration that the test requires on the DUT before it starts (setup
step 1); the test does not send it.

*   `hostname`: the test reads it back as `HOSTNAME` and compares against it
    in gNMI-1.31.4, gNMI-1.31.6 and gNMI-1.31.8. The value `dut` is an
    example.
*   `grpc-servers`: the gNMI service must be enabled. The server name is the
    value returned by the `DefaultNiGnmiServerName` deviation (`DEFAULT`
    unless overridden), and the port is the gNMI port used by the testbed
    binding (`9339` by default).

```json
{
  "system": {
    "config": {
      "hostname": "dut"
    },
    "grpc-servers": {
      "grpc-server": [
        {
          "config": {
            "enable": true,
            "name": "DEFAULT",
            "port": 9339,
            "services": [
              "GNMI"
            ]
          },
          "name": "DEFAULT"
        }
      ]
    }
  }
}
```

## OpenConfig Path and RPC Coverage

This yaml stanza defines the OC paths intended to be covered by this test. OC
paths used for test environment setup are not required to be listed here. This
content is parsed by automation to derive the test coverage.

```yaml
paths:
  /system/state/hostname:
  /system/config/hostname:
  /system/state/boot-time:
  /interfaces/interface/state/oper-status:
  /network-instances/network-instance/name:
  /network-instances/network-instance/state/name:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/state/type:
  /network-instances/network-instance/config/type:
  /components/component/state/type:
    platform_type: ["CHASSIS"]
  /lldp/state/enabled:
  /acl/acl-sets/acl-set/state/name:
  /lacp/interfaces/interface/state/name:

rpcs:
  gnmi:
    gNMI.Capabilities:
    gNMI.Get:
    gNMI.Subscribe:
      sample: true
```

## Required DUT platform

*   FFF - fixed form factor. The test is platform-independent and is also
    valid on MFF and vRX devices.
