# CNTR-1: Basic container lifecycle via `gnoi.Containerz`.

## Summary

Verify the correct behaviour of `gNOI.Containerz` when operating containers.

## Procedure

* Build the test and upgrade container as described below
* Pass the tarballs of the container the test as arguments.

### Build Test Container

The test container is available in the feature profile repository under
`internal/cntrsrv`.

Start by entering in that directory and running the following commands:

```shell
$ cd internal/cntrsrv
$ go mod vendor
$ CGO_ENABLED=0 go build .
$ docker build -f build/Dockerfile.local -t cntrsrv_image:latest .
```

At this point you will have a container image build for the test container.

```shell
$ docker images
REPOSITORY        TAG            IMAGE ID       CREATED         SIZE
cntrsrv_image     latest         8d786a6eebc8   3 minutes ago   21.4MB
```

Now export the container to a tarball.

```shell
$ docker save -o /tmp/cntrsrv.tar cntrsrv_image:latest
$ docker tag cntrsrv_image:latest cntrsrv_image:upgrade
$ docker save -o /tmp/cntrsrv-upgrade.tar cntrsrv_image:upgrade
$ docker rmi cntrsrv_image:latest
```

This is the tarball that will be used during tests.

### Build docker volume sshfs plugin tarball

The `TestPlugins` test suite validates the lifecycle of containerz plugins, specifically using the `vieux/docker-volume-sshfs` plugin as an example. To run these tests, you need to build the plugin's `rootfs.tar.gz` tarball.

Follow these steps:

1.  **Clone the `docker-volume-sshfs` repository:**
    If you haven't already, clone the repository from GitHub:
    ```bash
    git clone https://github.com/vieux/docker-volume-sshfs.git
    cd docker-volume-sshfs
    ```

2.  **Update the `Makefile`:**
    Open the `Makefile` in the `docker-volume-sshfs` directory and add the following target. This target is specifically designed to create a `rootfs.tar.gz` that includes the `config.json` manifest at the root, as expected by the `containerz` plugin system.

    ```makefile
    # ... (other Makefile content) ...

    package-plugin-tarball: rootfs
    	@echo "### Creating rootfs.tar.gz for containerz"
    	@tar -czf rootfs.tar.gz -C ./plugin/rootfs . -C ../ config.json
    	@echo "### rootfs.tar.gz created in project root."

    # ... (ensure there's a blank line after this if it's not the end of the file) ...
    ```
    *   The `-C ./plugin/rootfs .` part adds all files from the `plugin/rootfs` directory to the archive.
    *   The `-C ../ config.json` part adds the `config.json` file (which is in the parent directory of `plugin/rootfs`, i.e., the project root) to the archive's root.

3.  **Build the plugin tarball:**
    Run the new make target from the root of the `docker-volume-sshfs` directory:
    ```bash
    make package-plugin-tarball
    ```
    This command will create a `rootfs.tar.gz` file in the `docker-volume-sshfs` project root directory.

4.  **Provide the path to the test:**
    When running your Go tests, you'll need to provide the absolute path to this generated `rootfs.tar.gz` file using the `--plugin_tar` flag. For example:
    ```bash
    go test -v ./feature/container/containerz/tests/container_lifecycle/... --plugin_tar=/path/to/your/docker-volume-sshfs/rootfs.tar.gz
    ```
    Replace `/path/to/your/docker-volume-sshfs/` with the actual path to where you cloned and built the plugin.

5.  **SSHFS Plugin Test: Runtime Configuration:**

    The `TestPlugin` test for the `vieux/docker-volume-sshfs` plugin (CNTR-1.7) requires a runtime configuration JSON file that includes SSH credentials and specific options.

    A default configuration file, `test_sshfs_config.json`, is now provided in the `testdata/` directory (i.e., at `feature/container/containerz/tests/container_lifecycle/testdata/test_sshfs_config.json`). This file is pre-configured for a local SSH server setup with the following default environment variables:
    *   `SSH_HOST`: `localhost`
    *   `SSH_USER`: `testuser`
    *   `SSH_PASSWORD`: `testpass`
    *   `SSHFS_OPTS`: `allow_other,reconnect`

    **Customization:**
    If you want to customize your local SSH testing environment (e.g., with a different hostname, user, password, or SSH options), you can:
    *   Copy the provided `testdata/test_sshfs_config.json` to a new location.
    *   Modify the `env` section in your copied file with your specific credentials and options. The file should still be based on the original `config.json` from the `vieux/docker-volume-sshfs` plugin.
    *   Update the test flag to point to your custom configuration file.

    The JSON structure (like `description`, `entrypoint`, `interface`, `mounts`, etc.) should mirror the original `config.json` from the plugin, with the `env` array modified as needed. The provided `test_sshfs_config.json` already includes these base settings along with the test-specific environment variables:

    By using this provided configuration file (or a customized version), you'll have the necessary runtime settings for the `vieux/docker-volume-sshfs` plugin, allowing the `TestPlugin` (CNTR-1.7) to execute correctly.

## CNTR-1.1: Deploy and Start a Container

Using the
[`gnoi.Containerz`](https://github.com/openconfig/gnoi/tree/main/containerz) API
(reference implementation to be available
[`openconfig/containerz`](https://github.com/openconfig/containerz), deploy a
container to the DUT. Using `gnoi.Containerz` start the container.

The container should expose a simple health API. The test succeeds if is
possible to connect to the container via the gRPC API to determine its health.

## CNTR-1.2: Retrieve a running container's logs.

Using the container started as part of CNTR-1.1, retrieve the logs from the
container and ensure non-zero contents are returned when using
`gnoi.Containerz.Log`.

## CNTR-1.3: List the running containers on a DUT

Using the container started as part of CNTR-1.1, validate that the container is
included in the listed set of containers when calling `gnoi.Containerz.List`.

## CNTR-1.4: Stop a container running on a DUT.

Using the container started as part of CNTR-1.2, validate that the container can
be stopped, and is subsequently no longer listed in the `gnoi.Containerz.List`
API.

## CNTR-1.5: Create a volume on the DUT.

Validate the the DUT is capable of creating a volume, reading it back
and removing it. 

## CNTR-1.6: Upgrade a container on the DUT.

Using the same container started as part of CNTR-1.1, validate that the container
can be upgraded to the new version of the image identified by a different tag
than the current running container image. 

## CNTR-1.7: Start a plugin on the DUT

This test validates the complete lifecycle of the `vieux/docker-volume-sshfs` plugin on the DUT.
Using the tarball from 'Build docker volume sshfs plugin tarball', the test installs and activates the plugin via `gnoi.Containerz.StartPlugin`, then verifies its presence and state using `gnoi.Containerz.ListPlugins`.
Subsequently, the plugin is stopped using `gnoi.Containerz.StopPlugin` and removed with `gnoi.Containerz.RemovePlugin`.

## CNTR-1.8: Container Persistence On Cold Reboot

1.  **Setup**:
    *   Using `gnoi.Containerz.CreateVolume`, create a volume.
    *   Using `gnoi.Containerz.Deploy`, load a container image.
    *   Using `gnoi.Containerz.Start`, start a container that mounts the created volume.
2.  **Verify Setup**: Verify the container is in a `RUNNING` state and the volume exists.
2.  **Cold Reboot**: Trigger a cold reboot using `gnoi.System.Reboot`.
3.  **Verify Recovery**: After the cold reboot, verify that the container is still `RUNNING` and the volume still exists using `gnoi.Containerz`.

## CNTR-1.9: Container Capabilities Management

Validate that `gnoi.Containerz.StartContainer` accurately applies Linux capabilities (via `CapAdd` and `CapDrop` / `StartContainerRequest.cap`) to container instances running on the target. Verify that elevated capabilities are granted, default capabilities can be dropped, invalid capabilities are rejected, and instances are cleanly cleaned up without orphaned state.

### Positive Test 1: Elevated Capabilities (`CAP_SYS_ADMIN`, `CAP_NET_RAW`)

1.  **Start Container with Elevated Capabilities**:
    *   Issue `gnoi.Containerz.StartContainer` with:
        *   `image_name`: `cntrsrv_image`
        *   `tag`: `latest`
        *   `cmd`: `./cntrsrv`
        *   `instance_name`: `test-cap-elevated`
        *   `ports`: `[{ internal: 60061, external: 60061 }]`
        *   `cap`:
            *   `add`: `["CAP_SYS_ADMIN", "CAP_NET_RAW"]`
    *   Verify that the RPC succeeds and returns `StartOK` containing
        `instance_name: "test-cap-elevated"`.
2.  **Verify Running State**:
    *   Call `gnoi.Containerz.ListContainer` and confirm `test-cap-elevated`
        transitions to `status: RUNNING`.
3.  **Cleanup**:
    *   Stop the container using `gnoi.Containerz.StopContainer` with
        `instance_name: "test-cap-elevated"` and `force: true`.
    *   Remove the container using `gnoi.Containerz.RemoveContainer` with
        `name: "test-cap-elevated"` and `force: true`.

### Positive Test 2: Capability Dropping (`CAP_NET_RAW`)

1.  **Start Container with Dropped Capabilities**:
    *   Issue `gnoi.Containerz.StartContainer` with:
        *   `image_name`: `cntrsrv_image`
        *   `tag`: `latest`
        *   `cmd`: `./cntrsrv`
        *   `instance_name`: `test-cap-dropped`
        *   `ports`: `[{ internal: 60062, external: 60062 }]`
        *   `cap`:
            *   `remove`: `["CAP_NET_RAW"]`
    *   Verify that the RPC succeeds and returns `StartOK` containing
        `instance_name: "test-cap-dropped"`.
2.  **Verify Running State**:
    *   Call `gnoi.Containerz.ListContainer` and confirm `test-cap-dropped`
        transitions to `status: RUNNING`.
3.  **Cleanup**:
    *   Stop the container using `gnoi.Containerz.StopContainer` with
        `instance_name: "test-cap-dropped"` and `force: true`.
    *   Remove the container using `gnoi.Containerz.RemoveContainer` with
        `name: "test-cap-dropped"` and `force: true`.

### Negative Test: Invalid Capability Rejection

1.  **Start Container with Invalid Capability**:
    *   Issue `gnoi.Containerz.StartContainer` with:
        *   `image_name`: `cntrsrv_image`
        *   `tag`: `latest`
        *   `instance_name`: `test-cap-invalid`
        *   `cap`:
            *   `add`: `["CAP_NONEXISTENT_PRIVILEGE"]`
2.  **Verify Error Response**:
    *   Verify that `gnoi.Containerz.StartContainer` fails and returns a
        gRPC error with status code `INVALID_ARGUMENT`, `FAILED_PRECONDITION`,
        or `INTERNAL`.
3.  **Verify No Orphaned State**:
    *   Call `gnoi.Containerz.ListContainer` with `all = true` and assert
        that no container instance named `test-cap-invalid` exists on
        the target.

## CNTR-1.10: Volume Mount Driver Option Matrix and Reflection

Validate that `gnoi.Containerz.CreateVolume` supports the standard OpenConfig
`repeated string options` format across diverse Linux filesystem mount flag
combinations (`rbind`, `rslave`, `rprivate`, `ro`, `bind`, `private`, `slave`). Verify that
`gnoi.Containerz.ListVolume` accurately reflects all configured mount options
and volumes are cleanly deleted.

### Procedure for Each Option Combination

Iterate over the following specification-compliant option combinations:

*   **Combination A (`rbind, rslave`)**: `options: ["rbind", "rslave"]`,
    `mountpoint: "/tmp"`, `type: "none"`
*   **Combination B (`rbind, rprivate`)**: `options: ["rbind", "rprivate"]`,
    `mountpoint: "/tmp"`, `type: "none"`
*   **Combination C (`bind, rslave, ro`)**:
    `options: ["bind", "rslave", "ro"]`, `mountpoint: "/tmp"`, `type: "none"`
*   **Combination D (`bind, slave, ro`)**:
    `options: ["bind", "slave", "ro"]`, `mountpoint: "/tmp"`, `type: "none"`
*   **Combination E (`bind, slave`)**: `options: ["bind", "slave"]`,
    `mountpoint: "/tmp"`, `type: "none"`
*   **Combination F (`bind, private`)**: `options: ["bind", "private"]`,
    `mountpoint: "/tmp"`, `type: "none"`
*   **Combination G (`bind, ro`)**: `options: ["bind", "ro"]`, `mountpoint:
    "/tmp"`, `type: "none"`
*   **Combination H (`bind`)**: `options: ["bind"]`, `mountpoint: "/tmp"`,
    `type: "none"`

For each combination:

1.  **Pre-test State Cleanup**:
    *   Call `gnoi.Containerz.RemoveVolume` for `name:
        "test-vol-<combination_name>"` with `force: true` to ensure no stale
        volume exists from prior runs (ignore `NOT_FOUND` errors).
2.  **Create Volume with Multi-Element Options**:
    *   Call `gnoi.Containerz.CreateVolume` with:
        *   `name`: `test-vol-<combination_name>`
        *   `driver`: `DS_LOCAL`
        *   `labels`: `{ "fnt_test": "volume_matrix", "combination":
            "<combination_name>" }`
        *   `local_mount_options`:
            *   `type`: `TYPE_NONE`
            *   `mountpoint`: `/tmp`
            *   `options`: `<combination_options>`
    *   Verify that the RPC succeeds and returns
        `CreateVolumeResponse.name == "test-vol-<combination_name>"`.
3.  **Verify Option Reflection via ListVolume**:
    *   Call `gnoi.Containerz.ListVolume` filtering by `name:
        ["test-vol-<combination_name>"]`.
    *   For the returned volume in the response stream, verify:
        *   `name` matches `test-vol-<combination_name>`.
        *   `driver` equals `local`.
        *   `options["type"]` equals `none`.
        *   `options["device"]` equals `/tmp`.
        *   `options["o"]` (or driver option field) accurately reflects and
            preserves all configured mount flags (`rbind`, `rslave`, `rprivate`,
            `ro`, `bind`, `private`, `slave`).
        *   `labels` match the input labels.
4.  **Remove Volume and Verify Deletion**:
    *   Call `gnoi.Containerz.RemoveVolume` with `name:
        "test-vol-<combination_name>"` and `force: true`.
    *   Verify that the removal RPC succeeds.
    *   Call `gnoi.Containerz.ListVolume` filtering by `name:
        ["test-vol-<combination_name>"]` and verify that the stream produces no
        matching volume.

## CNTR-1.11: Comprehensive Container Capabilities Matrix

Validate that `gnoi.Containerz.StartContainer` accepts the 38 standard Linux
capabilities defined by OpenConfig `containerz.proto` and Linux
`capabilities(7)`, and supports dropping each of the 14 default capabilities
listed in `containerz.proto`.

### Procedure

1.  **Deploy Test Image**: Using `gnoi.Containerz.Deploy`, deploy the test
    container image (`cntrsrv_image:latest`) to the DUT.

The test then iterates through the 38 standard Linux capabilities across
administrative, networking, and filesystem/process groups:

*   **Administrative Capabilities (16)**: `CAP_SYS_ADMIN`, `CAP_SYS_MODULE`,
    `CAP_SYS_RAWIO`, `CAP_SYS_PTRACE`, `CAP_SYS_PACCT`, `CAP_SYS_BOOT`,
    `CAP_SYS_NICE`, `CAP_SYS_RESOURCE`, `CAP_SYS_TIME`, `CAP_SYS_TTY_CONFIG`,
    `CAP_SYSLOG`, `CAP_WAKE_ALARM`, `CAP_BLOCK_SUSPEND`, `CAP_AUDIT_CONTROL`,
    `CAP_AUDIT_READ`, `CAP_AUDIT_WRITE`
*   **Networking Capabilities (4)**: `CAP_NET_ADMIN`, `CAP_NET_RAW`,
    `CAP_NET_BIND_SERVICE`, `CAP_NET_BROADCAST`
*   **Filesystem & Process Capabilities (18)**: `CAP_CHOWN`, `CAP_DAC_OVERRIDE`,
    `CAP_DAC_READ_SEARCH`, `CAP_FOWNER`, `CAP_FSETID`, `CAP_KILL`,
    `CAP_SETGID`, `CAP_SETUID`, `CAP_SETPCAP`, `CAP_LINUX_IMMUTABLE`,
    `CAP_IPC_LOCK`, `CAP_IPC_OWNER`, `CAP_SYS_CHROOT`, `CAP_MKNOD`, `CAP_LEASE`,
    `CAP_SETFCAP`, `CAP_MAC_ADMIN`, `CAP_MAC_OVERRIDE`

#### Subtest 1: Elevated Capability Granting (`CapAdd`)

For each capability `CAP_NAME` in the 38-capability catalog:

1.  **Start Container with Capability**:
    *   Call `gnoi.Containerz.StartContainer` with `instance_name:
        "test-cap-add-<cap_name_lower>"` and `cap: { add: ["<CAP_NAME>"] }`.
    *   Verify that `StartContainer` succeeds and returns `StartOK` containing
        the expected `instance_name`.
2.  **Verify Running State**:
    *   Verify via `gnoi.Containerz.ListContainer` that the container
        transitions to `status: RUNNING`.
3.  **Stop and Remove Container**:
    *   Stop and remove the container instance using
        `gnoi.Containerz.StopContainer` (`force: true`) and
        `gnoi.Containerz.RemoveContainer` (`force: true`).

#### Subtest 2: Default Capability Dropping (`CapDrop`)

For each of the 14 default capabilities defined in `containerz.proto`
(`CAP_NET_RAW`, `CAP_SYS_CHROOT`, `CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_FOWNER`,
`CAP_FSETID`, `CAP_KILL`, `CAP_MKNOD`, `CAP_NET_BIND_SERVICE`, `CAP_SETFCAP`,
`CAP_SETGID`, `CAP_SETPCAP`, `CAP_SETUID`, `CAP_AUDIT_WRITE`):

1.  **Start Container with Dropped Capability**:
    *   Call `gnoi.Containerz.StartContainer` with `instance_name:
        "test-cap-drop-<cap_name_lower>"` and `cap: { remove: ["<CAP_NAME>"] }`.
    *   Verify that `StartContainer` succeeds and returns `StartOK` containing
        the expected `instance_name`.
2.  **Verify Running State**:
    *   Verify via `gnoi.Containerz.ListContainer` that the container
        transitions to `status: RUNNING`.
3.  **Stop and Remove Container**:
    *   Stop and remove the container instance using
        `gnoi.Containerz.StopContainer` (`force: true`) and
        `gnoi.Containerz.RemoveContainer` (`force: true`).

### Cleanup

Ensure every created container instance is stopped and removed (including via
deferred cleanup if any subtest fails early), and remove the deployed
`cntrsrv_image:latest` image using `gnoi.Containerz.RemoveImage` to restore the
DUT to its baseline state.

## Canonical OC

<!-- This test does not require any specific OpenConfig configuration, so this section is empty to satisfy the validator. -->
```json
{}
```

## OpenConfig Path and RPC Coverage

The below yaml defines the RPCs intended to be covered by this test.

```yaml
rpcs:
  gnoi:
    containerz.Containerz.Deploy:
    containerz.Containerz.RemoveImage:
    containerz.Containerz.StartContainer:
    containerz.Containerz.StopContainer:
    containerz.Containerz.RemoveContainer:
    containerz.Containerz.Log:
    containerz.Containerz.ListContainer:
    containerz.Containerz.CreateVolume:
    containerz.Containerz.RemoveVolume:
    containerz.Containerz.ListVolume:
    containerz.Containerz.UpdateContainer:
    containerz.Containerz.StartPlugin:
    containerz.Containerz.ListPlugins:
    containerz.Containerz.StopPlugin:
    containerz.Containerz.RemovePlugin:
    system.System.Reboot:
```
