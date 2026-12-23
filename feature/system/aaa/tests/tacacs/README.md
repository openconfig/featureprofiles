# SYS-3.1: AAA and TACACS+ Configuration Verification Test Suite


## Summary

This test suite aims to thoroughly validate the correct implementation  of the AAA (Authentication, Authorization, and Accounting) framework with TACACS+ and local authentication on a device. 

## Testbed type

*  [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Procedure

### Test environment setup

#### Configuration

*   Configure the loopback interface with IPv4 and IPv6 address and netmasks of /32, /64 respectively

### SYS-3.1.1 User Configuration Test

*   Create a user on the DUT with the following parameters:
    ```yaml
    system:  
    aaa:  
        authentication:  
        users:  
            - user:  
            config:  
                username: "testuser" 
                password: "password"
                role: SYSTEM_ROLE_ADMIN
    ```
*   Verification:
    *   Get  the device configuration via gNMI and verify the successful creation of the "testuser" account with the specified parameters.

### SYS-3.1.2 TACACS+ Server Configuration Test

*   Configuration:   
    *   Configure a TACACS server on the DUT as below:
        *   Host IP: 192.168.1.1
        *   Port: 49
        *   Key: tacacs_password
        *   Timeout: 4
    *   Configure the source IP address of a selected interface for all outgoing TACACS+ packets as the loopback interface.
    ```yaml
    system:  
    aaa:  
        server-groups:  
        server-group:  
            config:  
            name: "my_server_group"  
            servers:  
            - server:  
                config:  
                name: "tacacs_server_1"  
                address: 192.168.1.1 
                timeout: 4  
                tacacs:  
                config:  
                    port: 49  
                    source-address: dut_loopback_address  
                    secret-key: tacacs_password
    ```
*   Verification:
    *   Get the device configuration via gNMI and verify that the TACACS+ server has been successfully created with the correct parameters.

### SYS-3.1.3 AAA Authentication Configuration Test

*   Configuration:
    *   Configure the DUT to use TACACS+ as the primary authentication method and local authentication as a fallback option.
    ```yaml
    system:  
    aaa:  
        authentication:  
        config:  
            authentication-method: [TACACS_ALL, LOCAL] 
    ```
*   Verification:
    *   Use gNMI to get the device's current configuration and verify that the authentication settings match the intended design.

### SYS-3.1.4 AAA Authorization Configuration Test

*   Configuration:
    *   Configure command authorization to exclusively utilize the TACACS+ server.
    *   Configure authorization for configuration mode to primarily use the TACACS+ server and fall back to local authorization if the TACACS+ server is unavailable or does not respond.
    ```yaml
    system:  
    aaa:  
        authorization:  
        config:  
            authorization-method: [TACACS_ALL, LOCAL]  
        events:  
            config:  
                - event-type: AAA_AUTHORIZATION_EVENT_COMMAND  
                - event-type: AAA_AUTHORIZATION_EVENT_CONFIG
    ```
*   Verification:
    *   Use gNMI to Get the device's current configuration and verify its alignment with the intended authorization settings..

### SYS-3.1.5 AAA Accounting Configuration Test

*   Configuration:
    *   Activate accounting for command line interface (CLI) commands on the device under test (DUT).
    *   Activate accounting for login sessions on the DUT.
    *   Activate accounting for system event logs on the DUT.
    ```yaml
    system:  
    aaa:  
        accounting:  
        config:  
            name: "my_server_group"  
            accounting-method: TACACS_ALL  
        events:  
            config:  
            - event-type: AAA_ACCOUNTING_EVENT_COMMAND  
                record: START_STOP 
            - event-type: AAA_ACCOUNTING_EVENT_LOGIN  
                record: START_STOP 
    ```
*   Verification:
    *   Use gNMI to get the device's configuration and validate that the accounting settings are correctly implemented as intended.

### SYS-3.1.6 Local Fallback Authentication on Unexpected TACACS+ Server EOF

SYS-3.1.3 configures TACACS+ as the primary authentication method and local
authentication as the fallback, but only verifies that configuration through
gNMI. This subtest exercises the runtime behavior of that fallback chain when
the TACACS+ server terminates the TCP session abruptly (EOF) in the middle of an
authentication exchange, without returning a TACACS+ REPLY packet. A transient
TACACS+ connection reset or EOF must be handled gracefully by the DUT: the
authentication attempt toward the server must fail cleanly, the DUT must fall
through to the next configured method (LOCAL), the SSH login of a valid local
user must succeed, and the SSH server process on the DUT must remain stable
(no crash, abort, restart, or core dump).

#### Topology and TACACS+ EOF server

*   Testbed: [`featureprofiles/topologies/dut.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)
    (`TESTBED_DUT`), the same DUT-only testbed used by the rest of SYS-3.1. No
    ATE ports are used by this subtest.
*   The misbehaving TACACS+ server ("EOF server") is a peer that is provided
    by the testbed environment rather than bound by the Ondatra test runner
    itself, because unprivileged test runners cannot bind privileged ports
    and proxied labs often do not allow the DUT to reach back into the runner.
    Acceptable deployments include a container or VM on the lab management
    network, a KNE pod in the same topology, or a lab-provided server. The
    EOF server:
    *   Listens on a configurable TCP port. The port is passed to the test as a
        flag (for example `--tacacs_eof_server_port`), defaulting to the
        unprivileged port `4949`; the standard TACACS+ port `49` may be used
        when the deployment allows it. The same value is configured on the DUT
        in `tacacs/config/port`.
    *   Is reachable from the DUT at an IPv4 address and, if the lab supports
        it, an IPv6 address, passed to the test as flags (for example
        `--tacacs_eof_server_ipv4` and `--tacacs_eof_server_ipv6`). This README
        uses the documentation addresses `192.0.2.10` and `2001:db8::10` as
        placeholders. If no IPv6 address is provided, the IPv6 TACACS+ server
        case is skipped with an explicit log message.
    *   Accepts each incoming TCP connection from the DUT, reads the complete
        TACACS+ authentication START packet, and then closes the connection
        cleanly without sending any TACACS+ REPLY, producing an "unexpected
        EOF from server" condition on the DUT. To guarantee a clean close
        (TCP FIN) rather than a reset (TCP RST), the EOF server must:
        *   Read the 12-byte TACACS+ header, take the body length from the
            header's `length` field, and read exactly that many body bytes, so
            that no unread data remains in the socket receive buffer. Closing
            a socket with unread data causes most TCP stacks to send an RST,
            which exercises a different (connection reset) error path on the
            DUT instead of the end-of-file path under test.
        *   Close the connection with an orderly shutdown (for example
            `shutdown(SHUT_WR)` followed by `close()`), without setting
            `SO_LINGER` with a zero timeout.
    *   Exposes a count (for example through a simple status endpoint) of the
        connections on which a complete TACACS+ authentication START (header
        type `0x01`, authentication) was received, so the test can confirm
        that the DUT actually attempted TACACS+ authentication. Connections
        without an authentication START, such as TACACS+ accounting or
        authorization traffic from the DUT or a bare TCP connection that
        sends no data, are not counted. The count is incremented before the
        connection is closed (TCP FIN), so it already includes a connection
        by the time the DUT observes the EOF.
    *   Where it is shared by several DUTs, exposes the count per source
        address. The status query passed to the test (for example
        `--tacacs_eof_server_status_url`) must return the count for the DUT
        under test only, filtered by the DUT's source address in the address
        family of the case being run: the DUT's IPv4 source address in the
        IPv4 case and its IPv6 source address in the IPv6 case. A query
        pinned to the DUT's IPv4 address returns no connections for the IPv6
        case.
*   TACACS+ server reachability on the DUT: the EOF server must be the only
    TACACS+ server the DUT contacts during this subtest, otherwise a
    pre-existing TACACS+ server may answer (for example with a REJECT) before
    the EOF server is tried, and the EOF condition is never exercised.
    *   With `authentication-method: ["tacacs_eof_group", LOCAL]` other
        server-groups are not contacted, but they would be with an
        equivalent method such as `TACACS_ALL` (see below). The testbed
        baseline must therefore not contain any TACACS+ server-group other
        than `tacacs_eof_group`. Before configuring this subtest, the test
        reads `/system/aaa/server-groups/server-group/config` and fails
        immediately if another server-group of type `TACACS` is present. The
        test does not delete and later restore lab TACACS+ server-groups over
        gNMI, because replaying them can lose secrets or native
        network-instance configuration and lock the test runner out of the
        DUT.
    *   Implementations that do not support a server-group name as an entry in
        `authentication-method` must use an equivalent method (for example
        `TACACS_ALL`) with `tacacs_eof_group` as the only configured TACACS+
        server-group, through a documented deviation.
    *   Implementations that place a TACACS+ server in a "dead" state after a
        failure (dead-time / hold-down) must disable that behavior for
        `tacacs_eof_group` during this subtest, so that every SSH login
        contacts the EOF server, and restore it during cleanup.
    *   The DUT must be able to reach the EOF server from the network instance
        used for TACACS+ (for example the management network instance), with
        any required source address or network-instance configuration applied
        through the platform's documented mechanism (and restored during
        cleanup if it was changed for this subtest).
*   SSH transport: all SSH logins in this subtest use the standard Ondatra SSH
    target for the DUT (the same target used by the binding for SSH/CLI access,
    for example as returned by the `credz.GetDutTarget` helper). The address
    family of the TACACS+ server is independent of the SSH transport: the
    IPv4 and IPv6 cases below change only the TACACS+ server address that the
    DUT connects to, not the address used to reach the DUT over SSH.

#### Configuration

*   Ensure the local user `testuser` with role `SYSTEM_ROLE_ADMIN` from
    SYS-3.1.1 is present on the DUT. This user is the local fallback identity
    used to log in after the TACACS+ attempt fails.
    *   Use `/system/aaa/authentication/users/user/config/password` to set the
        password when OC password configuration is allowed.
    *   When the gNSI server is enabled and Credentialz is supported, the OC
        `password` and `password-hashed` leaves are invalid (see
        `openconfig-gnsi-credentialz.yang`). In that case, create the user
        with the role through OC (or through the native model when the
        `set_native_user` deviation is set) and set the password using
        `gnsi.Credentialz.RotateAccountCredentials`.
*   Configure a TACACS+ server-group named `tacacs_eof_group` with a single
    server pointing to the IPv4 address of the EOF server:
    *   Server name: `tacacs_eof_server`
    *   Address: `192.0.2.10`
    *   Port: `4949` (the configured EOF server port)
    *   Secret key: `tacacs_password`
    *   Timeout: `5` seconds
*   Configure the authentication method list so that the TACACS+ server-group
    is tried first and local authentication is the fallback:
    `authentication-method: ["tacacs_eof_group", LOCAL]`.
*   Push the configuration using gNMI.Set with UPDATE only. Do not REPLACE the
    `/system/aaa` subtree, because that would wipe pre-existing lab users and
    AAA configuration and can lock the test runner out of the DUT. If REPLACE
    is required by an implementation, it must be scoped to exactly these
    nodes:
    *   `/system/aaa/server-groups/server-group[name=tacacs_eof_group]`
    *   `/system/aaa/authentication/users/user[username=testuser]`
    *   `/system/aaa/authentication/config/authentication-method`
*   Before applying the configuration, record whether
    `/system/aaa/authentication/config/authentication-method` was already set
    and, if so, its value, so it can be restored during cleanup.

#### Canonical OC

```json
{
  "system": {
    "aaa": {
      "authentication": {
        "config": {
          "authentication-method": [
            "tacacs_eof_group",
            "LOCAL"
          ]
        },
        "users": {
          "user": [
            {
              "config": {
                "password": "password",
                "role": "SYSTEM_ROLE_ADMIN",
                "username": "testuser"
              },
              "username": "testuser"
            }
          ]
        }
      },
      "server-groups": {
        "server-group": [
          {
            "config": {
              "name": "tacacs_eof_group",
              "type": "TACACS"
            },
            "name": "tacacs_eof_group",
            "servers": {
              "server": [
                {
                  "address": "192.0.2.10",
                  "config": {
                    "address": "192.0.2.10",
                    "name": "tacacs_eof_server",
                    "timeout": 5
                  },
                  "tacacs": {
                    "config": {
                      "port": 4949,
                      "secret-key": "tacacs_password"
                    }
                  }
                }
              ]
            }
          }
        ]
      }
    }
  }
}
```

#### Procedure (IPv4 TACACS+ server)

*   Step 1 - Verify configuration
    *   Use gNMI Get on the server entry keyed by server-group
        `tacacs_eof_group` and address `192.0.2.10`:
        `/system/aaa/server-groups/server-group/servers/server/state/address`,
        `/system/aaa/server-groups/server-group/servers/server/state/timeout`,
        and
        `/system/aaa/server-groups/server-group/servers/server/tacacs/state/port`.
        Verify that the address `192.0.2.10`, the configured EOF server port,
        and timeout `5` are applied.
    *   Use gNMI Get on
        `/system/aaa/authentication/state/authentication-method` to verify the
        method list is exactly `["tacacs_eof_group", LOCAL]` in that order, or
        the equivalent method list configured through the deviation described
        under Topology and TACACS+ EOF server (for example
        `[TACACS_ALL, LOCAL]`). Where the
        `aaa_authentication_method_tacacs_state_unsupported` deviation is set,
        skip this check; the EOF server connection count in Step 4 confirms
        that the TACACS+ method is used.
*   Step 2 - Record baseline state
    *   Before recording the baseline, confirm the EOF server is listening on
        `192.0.2.10` at the configured port (for example with a bare TCP
        connection from the test runner). The probe sends no TACACS+ data, so
        the EOF server does not count it; running it before the baseline is
        only a test-side safeguard that keeps it out of the Step 4
        comparison.
    *   Record `/system/state/boot-time`.
    *   Record a snapshot of all processes using
        `/system/processes/process/state/name`,
        `/system/processes/process/state/pid`, and
        `/system/processes/process/state/start-time`.
    *   Where supported (skip when the `ssh_server_counters_unsupported`
        deviation is set), record
        `/system/ssh-server/state/counters/access-accepts` and
        `/system/ssh-server/state/counters/access-rejects`.
    *   Where supported, record the TACACS+ server counters
        `/system/aaa/server-groups/server-group/servers/server/state/connection-opens`,
        `/system/aaa/server-groups/server-group/servers/server/state/connection-aborts`,
        `/system/aaa/server-groups/server-group/servers/server/state/connection-closes`,
        `/system/aaa/server-groups/server-group/servers/server/state/connection-failures`,
        and
        `/system/aaa/server-groups/server-group/servers/server/state/errors-received`.
    *   Record the baseline list of core dump files on the DUT using
        `gnoi.file.File.Stat` on the platform-specific core dump directory,
        traversing it recursively (calling `File.Stat` on each returned
        subdirectory, as `internal/core/core.go` does) so that cores stored in
        subdirectories such as `re0/` or `coredumps/` are included. Match
        files using the same per-vendor directory and an equivalent file name
        pattern to the one used by the featureprofiles core file validator. The baseline ensures that
        pre-existing core files are not attributed to this test.
    *   Record the EOF server's current connection count as the baseline
        (for a shared EOF server, the count for the DUT's source address in
        the address family of this case). The EOF server is persistent
        across the IPv4 and IPv6 cases
        (and may serve other tests), so its count is cumulative; the baseline
        ensures each case is validated only on the connections it generates.
*   Step 3 - Trigger the TACACS+ EOF condition
    *   Sequentially open 5 SSH sessions to the DUT using the standard Ondatra
        SSH target, as `testuser` with the fallback password. For each
        session, open a session channel, wait for the session to be
        established, and then close it.
    *   Each SSH login triggers a TACACS+ authentication START toward the EOF
        server, which closes the connection without a REPLY. The DUT is
        expected to treat this as a TACACS+ failure and fall back to LOCAL.
*   Step 4 - Validate behavior
    *   The core dump check at the end of this step (settle window and
        comparison against the Step 2 baseline) is always executed, even if
        one or more SSH logins fail or an earlier validation in this step
        fails, so that a crash which causes a login failure is still reported
        as a core dump.
    *   Each of the 5 SSH logins completes successfully within 30 seconds.
    *   The EOF server's connection count has increased by at least 5
        relative to the Step 2 baseline, confirming the TACACS+ EOF path was
        exercised in this case and not bypassed. Connections counted in a
        previous case (for example IPv4) must not be credited to the current
        case.
    *   Where supported (skip when the `ssh_server_counters_unsupported`
        deviation is set), use `gnmi.Watch` on
        `/system/ssh-server/state/counters/access-accepts` until it increases
        by at least 5 relative to the baseline;
        `/system/ssh-server/state/counters/access-rejects` must not increase.
    *   Where supported, the TACACS+ server counters reflect the aborted
        sessions (`connection-opens` increases, and at least one of
        `connection-aborts`, `connection-closes`, `connection-failures` or
        `errors-received` increases, since implementations may account a
        server-side EOF under any of them).
    *   The DUT remains responsive to gNMI, and `/system/state/boot-time` is
        unchanged.
    *   Compare the process snapshot against the baseline: no long-running
        process (in particular the SSH server process, matched in a
        vendor-neutral way by a process name containing `ssh`) has disappeared
        or has a changed `start-time`, apart from short-lived per-session child
        processes. This confirms the SSH server did not crash, abort, or
        restart while handling the TACACS+ EOF.
    *   Allow core file generation to settle before taking the post-test core
        snapshot, because some platforms write and compress core files (for
        example into `.tar.gz` or `.core.gz` archives) asynchronously after
        the process terminates:
        *   Wait an initial 15 seconds after the last SSH session closes
            before the first listing, so that back-to-back listings cannot
            complete before core generation or archiving starts.
        *   Then take the recursive `gnoi.file.File.Stat` listing every 5
            seconds, recording `(path, size, last_modified)` for each matching
            file.
        *   Accept the listing as settled only when two consecutive listings
            taken 5 seconds apart are identical in all three fields.
        *   The total settle window, including the initial wait, is capped at
            60 seconds. If the listings have not stabilized by then, use the
            last listing for the comparison and log that the settle window
            expired.
    *   Compare the settled recursive `gnoi.file.File.Stat` listing of the
        platform-specific core dump directory against the Step 2 baseline. No
        new core dump file may be present. An abnormal termination of the SSH
        server (or any other process) while handling the TACACS+ EOF
        typically leaves a core file even if the process is restarted quickly
        enough to escape the process snapshot comparison, so this check is the
        authoritative crash signal.

#### Procedure (IPv6 TACACS+ server)

*   Skip this case with an explicit log message if no IPv6 EOF server address
    is provided for the testbed.
*   Because `servers/server` is keyed by `address`, switch the server-group to
    the IPv6 EOF server by first adding a new server entry with address
    `2001:db8::10` (name `tacacs_eof_server`, the configured EOF server port,
    timeout `5`, same secret key) and then deleting the existing server entry
    `/system/aaa/server-groups/server-group[name=tacacs_eof_group]/servers/server[address=192.0.2.10]`.
    Adding before deleting ensures the server-group referenced by
    `authentication-method` is never empty. Alternatively, REPLACE only the
    `server-group[name=tacacs_eof_group]/servers` container with the single
    IPv6 server entry.
*   Verify with gNMI Get on the server entry keyed by server-group
    `tacacs_eof_group` and address `2001:db8::10`
    (`/system/aaa/server-groups/server-group/servers/server/state/address`),
    and verify that no server entry with address `192.0.2.10` remains in
    `tacacs_eof_group`.
*   Repeat Steps 2 through 4 (confirming in Step 2 that the EOF server is
    listening on `2001:db8::10` at the configured port), re-recording every
    baseline in Step 2 (including the EOF server's connection count, queried
    for the DUT's IPv6 source address when the server is shared, and the core
    dump listing) so that the IPv6 case cannot pass on connections or state
    from the IPv4 case. The SSH sessions still use the standard Ondatra SSH
    target for the DUT; only the TACACS+ server address family changes. All
    pass criteria are identical to the IPv4 case.

#### Cleanup

Cleanup is registered so that it runs regardless of pass or fail, and is
performed in the following order so that the authentication method list
never references a deleted server-group:

*   Restore `/system/aaa/authentication/config/authentication-method`:
    *   If it was set before this subtest, restore the recorded value.
    *   If it was not set before this subtest, delete
        `/system/aaa/authentication/config/authentication-method`.
*   Restore any native or global settings changed for this subtest through
    the platform's documented mechanism, such as TACACS+ dead-time or
    hold-down, or the TACACS+ network instance or source address, to the
    values recorded before the subtest.
*   Delete the `/system/aaa/server-groups/server-group[name=tacacs_eof_group]`
    server-group.
*   Remove `testuser` if it was created by this test (through OC, the native
    model, or gNSI Credentialz, matching how it was created).
*   Stop or release the EOF server if it was started for this test.

#### Pass/Fail criteria

*   **Pass**: All SSH logins for both the IPv4 and IPv6 (when available)
    TACACS+ server cases succeed via LOCAL fallback; where supported,
    `access-accepts` increases by at least 5 per case with no increase in
    `access-rejects`; the EOF server's connection count increases by at least
    5 per case relative to that case's baseline;
    `boot-time` is unchanged; no SSH server process restart or crash is
    observed; and the settled recursive `gnoi.file.File.Stat` listing shows
    no new core dump files relative to the baseline.
*   **Fail**: Any SSH login is rejected, hangs, or times out; the SSH server
    process crashes, aborts, or restarts; the recursive
    `gnoi.file.File.Stat` listing reports any new core dump file in the
    platform core dump directory; the DUT reboots or stops responding to
    gNMI; or the EOF server counts fewer than 5 new connections from the DUT
    relative to that case's baseline (TACACS+ path not exercised).

## OpenConfig Path and RPC Coverage

The below yaml defines the OC paths intended to be covered by this test.

```yaml
paths:
  ## Config paths
  /system/aaa/authentication/users/user/config/username:
  /system/aaa/authentication/users/user/config/password:
  /system/aaa/authentication/users/user/config/password-hashed:
  /system/aaa/authentication/users/user/config/role:
  /system/aaa/authorization/config/authorization-method:
  /system/aaa/accounting/config/accounting-method:
  /system/aaa/accounting/events/event/config/event-type:
  /system/aaa/accounting/events/event/config/record:
  /system/aaa/server-groups/server-group/servers/server/config/address:
  /system/aaa/server-groups/server-group/servers/server/config/timeout:
  /system/aaa/server-groups/server-group/servers/server/tacacs/config/port:
  /system/aaa/server-groups/server-group/servers/server/tacacs/config/secret-key:
  /system/aaa/server-groups/server-group/servers/server/tacacs/config/secret-key-hashed:
  /system/aaa/server-groups/server-group/servers/server/tacacs/config/source-address:
  /system/aaa/authentication/config/authentication-method:
  /system/aaa/server-groups/server-group/config/name:
  /system/aaa/server-groups/server-group/config/type:
  /system/aaa/server-groups/server-group/servers/server/config/name:

  ## State paths
  /system/aaa/authentication/users/user/state/username:
  /system/aaa/authentication/users/user/state/password-hashed:
  /system/aaa/authentication/users/user/state/role:
  /system/aaa/authorization/state/authorization-method:
  /system/aaa/accounting/state/accounting-method:
  /system/aaa/accounting/events/event/state/event-type:
  /system/aaa/accounting/events/event/state/record:
  /system/aaa/server-groups/server-group/servers/server/state/address:
  /system/aaa/server-groups/server-group/servers/server/state/timeout:
  /system/aaa/server-groups/server-group/servers/server/tacacs/state/port:
  /system/aaa/server-groups/server-group/servers/server/tacacs/state/secret-key:
  /system/aaa/server-groups/server-group/servers/server/tacacs/state/secret-key-hashed:
  /system/aaa/server-groups/server-group/servers/server/tacacs/state/source-address:
  /system/aaa/authentication/state/authentication-method:
  /system/aaa/server-groups/server-group/servers/server/state/connection-opens:
  /system/aaa/server-groups/server-group/servers/server/state/connection-aborts:
  /system/aaa/server-groups/server-group/servers/server/state/connection-closes:
  /system/aaa/server-groups/server-group/servers/server/state/connection-failures:
  /system/aaa/server-groups/server-group/servers/server/state/errors-received:
  /system/ssh-server/state/counters/access-accepts:
  /system/ssh-server/state/counters/access-rejects:
  /system/processes/process/state/name:
  /system/processes/process/state/pid:
  /system/processes/process/state/start-time:
  /system/state/boot-time:


rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
  gnoi:
    file.File.Stat:
  gnsi:
    credentialz.v1.Credentialz.RotateAccountCredentials:
```

## Minimum DUT platform requirement

* VRX
