# TE-11.4: gRIBI BACKUP_ACTIVATE Hardware Convergence & FIB ACK Verification

## Summary

Validate that the software-driven/external gRIBI `BACKUP_ACTIVATE` AFT operation triggers immediate dataplane failover to the configured `backup_next_hop_group` (configured as a fallback to `REPAIR_VRF` with decapsulation and re-encapsulation into `TRANSIT_VRF`), and verify that the `FIB_PROGRAMMED` status in `ModifyResponse` correlates with hardware ASIC path switching within the expected convergence threshold ($\le 1\text{ s}$) during failover and recovery. In addition, validate telemetry on operational state leaves (`backup-active`), query feedback via the gRIBI `Get` RPC, graceful restoration upon deletion (`op: DELETE`), dual-stack (IPv4 and IPv6) forwarding behaviors, hierarchical tunnel group activation across multiple egress trunks, and robust exception handling. This includes rejecting operations on non-existent groups, groups lacking a backup path, deletion of active groups, reverse deletion of inactive triggers, AFT state and identifier reclamation, local gRIBI process restart resilience, Non-Stop Routing (NSR) supervisor switchover synchronization, asynchronous late-binding of backup next-hop groups, and transit and encap prefix-scale failover convergence validation.

## Feature Interactions & Architectural Dependencies

`BACKUP_ACTIVATE` is a trigger, not the mechanism that creates the backup path. All primary and backup `NextHop` and `NextHopGroup` entries, including the primary group's `backup_next_hop_group` reference, must first be installed in the `DEFAULT` network instance through ordinary gRIBI `ADD` operations and acknowledged with `RIB_AND_FIB_ACK`. In accordance with WBB gRIBI forwarding designs, the backup NHG points to a next-hop that falls back to `REPAIR_VRF` (`network_instance: "REPAIR_VRF"`), where a matching route performs decapsulation and re-encapsulation (`decap + re-encap`) into `TRANSIT_VRF`. The backup NHG and repair pipeline are therefore programmed and available in the FIB before activation; `BACKUP_ACTIVATE` selects that already-installed backup group for forwarding. Removing the trigger restores the primary group, while deleting referenced groups is expected to fail until the trigger is removed.

Implementations supporting NSR must preserve and synchronize the gRIBI ownership, NHG relationship, active backup-trigger state, and resulting RIB/FIB programming status to the standby process or control-plane component. A switchover or process restart must reconcile the persisted trigger and both NHGs; it must not transiently select the primary path, lose the backup relationship, or report `FIB_PROGRAMMED` before hardware programming is complete. The restart scenario in TE-11.4.5 verifies this behavior and requires forwarding continuity and no duplicate or orphaned AFT entries.

The software-driven activation should achieve a failover convergence that is of the same order of magnitude as the platform's existing automatic FRR.

The mechanism complements physical link-down or BFD-driven FRR by handling gray failures, remote blackholes, and VIP drains detected by external probers while the local carrier remains up. Hardware forwarding must remain decoupled from the gRIBI process lifecycle, and deleting an NHG must remove the entry from operational AFT state (`/network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id`) and allow immediate reuse of the deleted identifier without stale state.

## Topology

```text
+-------------------+                 +-------------------+
|                   |                 |                   |
|                   |  DUT Port 1     |  ATE Port 1       |
|                   |=================|  (Ingress Source) |
|                   |                 |                   |
|                   |  DUT Port 2     |  ATE Port 2       |
|      DUT          |=================|  (Primary Trunk1) |
|                   |                 |                   |
|                   |  DUT Port 3     |  ATE Port 3       |
|                   |=================|  (Backup Trunk2)  |
|                   |                 |                   |
|                   |  DUT Port 4     |  ATE Port 4       |
|                   |=================|  (Backup TG Path) |
|                   |                 |                   |
+-------------------+                 +-------------------+
        DUT                                 ATE
```

* Connect ATE port-1 to DUT port-1 (ingress traffic source).
* Connect ATE port-2 to DUT port-2 (primary egress path / trunk 1).
* Connect ATE port-3 to DUT port-3 (backup egress path / trunk 2).
* Connect ATE port-4 to DUT port-4 (alternate / backup TG path / trunk 3).

Configure the following IP addresses on interfaces:

| Link | DUT | ATE |
| --- | --- | --- |
| Port 1 | `198.51.100.1/30`, `2001:db8:1::1/126` | `198.51.100.2/30`, `2001:db8:1::2/126` |
| Port 2 | `198.51.100.5/30`, `2001:db8:2::1/126` | `198.51.100.6/30`, `2001:db8:2::2/126` |
| Port 3 | `198.51.100.9/30`, `2001:db8:3::1/126` | `198.51.100.10/30`, `2001:db8:3::2/126` |
| Port 4 | `198.51.100.13/30`, `2001:db8:4::1/126` | `198.51.100.14/30`, `2001:db8:4::2/126` |

* Destination prefixes:
  * IPv4 data destination: `192.0.2.0/24` (target host: `192.0.2.1`)
  * IPv6 data destination: `2001:db8:feed::/64` (target host: `2001:db8:feed::1`)
  * Transit tunnel destination IPs: `198.18.193.1/32`, `198.18.193.2/32`, `198.19.0.0/16` (scaled transit `/32` pool for TE-11.4.8), and `198.18.194.0/24` (per-encap-NHG tunnel destination `/32` pool for TE-11.4.9)
  * Scaled encap prefix pools (TE-11.4.9): `100.64.0.0/10` (IPv4 `/24` prefixes) and `2001:db8:a000::/48` (IPv6 `/64` prefixes)
* Network instances / VRFs:
  * `DEFAULT` (all gRIBI `NextHop` and `NextHopGroup` entries are programmed in `DEFAULT`)
  * `TRANSIT_VRF` (non-default L3 VRF for primary and backup transit tunnel route resolution)
  * `REPAIR_VRF` (non-default L3 VRF for backup NHG fallback and `decap + re-encap` resolution)
  * `ENCAP_TE_VRF` (non-default L3 VRF holding the scaled encap prefixes of TE-11.4.9; created only for that subtest, with DSCP `10` traffic from DUT port-1 steered into it by a VRF selection policy)

## Testbed Type

`TESTBED_DUT_ATE_4LINKS`

## Procedure

### Test environment setup

1. Configure the DUT and ATE interfaces according to the topology with IPv4 and IPv6 addressing, and create the `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` network instances.
2. Ensure that DUT ports 1 through 4 are operationally `UP` at `/interfaces/interface/state/oper-status`.
3. Establish a gRIBI client connection with the DUT using `persistence = PRESERVE` and `redundancy = SINGLE_PRIMARY`.
4. Negotiate the election ID and establish leadership.
5. Send a gRIBI `Flush` RPC targeting network instances `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` to clear stale forwarding entries.

### TE-11.4.1: gRIBI BACKUP_ACTIVATE with FIB ACK and traffic failover (IPv4)

Validate that issuing a gRIBI `BACKUP_ACTIVATE` operation on a primary next-hop group triggers fallback to `REPAIR_VRF` (which performs `decap + re-encap` into the backup transit tunnel in `TRANSIT_VRF`), switches IPv4 traffic within the expected convergence window, returns `FIB_PROGRAMMED`, updates `backup-active` telemetry, and restores primary-path forwarding upon deletion.

1. Program the following `NextHop` and `NextHopGroup` entries in network instance `DEFAULT` via gRIBI (reusing the standard WBB FNT `DEFAULT` / `TRANSIT_VRF` / `REPAIR_VRF` forwarding hierarchy):
   * `NextHop#1`: egress interface DUT port-2, next-hop IP `198.51.100.6`, MAC `00:1A:11:00:00:01`.
   * `NextHop#2`: egress interface DUT port-3, next-hop IP `198.51.100.10`, MAC `00:1A:11:00:00:02`.
   * `NextHop#20`: fallback to `network_instance: "REPAIR_VRF"`.
   * `NextHop#30`: `decap + re-encap` with `decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`, `encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`, `ip_in_ip { src_ip: 198.51.100.1, dst_ip: 198.18.193.2 }`, and `network_instance: "TRANSIT_VRF"`.
   * `NextHop#40`: IP-in-IP decap with `decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4` and fallback to `network_instance: "DEFAULT"`.
   * `NextHop#100`: IP-in-IP encap with `encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`, `ip_in_ip { src_ip: 198.51.100.1, dst_ip: 198.18.193.1 }`, and `network_instance: "TRANSIT_VRF"`.
   * `NextHopGroup#20` (backup NHG): `NextHop#20` with weight 1 (fallback to `REPAIR_VRF`).
   * `NextHopGroup#10` (primary transit NHG): `NextHop#1` with weight 1 and `backup_next_hop_group: 20`.
   * `NextHopGroup#40` (decap fallback NHG): `NextHop#40` with weight 1.
   * `NextHopGroup#30` (repair `decap + re-encap` NHG): `NextHop#30` with weight 1 and `backup_next_hop_group: 40`.
   * `NextHopGroup#50` (backup transit NHG): `NextHop#2` with weight 1 and `backup_next_hop_group: 40`.
   * `NextHopGroup#100` (ingress encap NHG): `NextHop#100` with weight 1.
   Program the following IPv4 prefix entries with `next_hop_group_network_instance: "DEFAULT"`:
   * In `DEFAULT`: IPv4 entry `192.0.2.0/24` pointing to `NextHopGroup#100`.
   * In `TRANSIT_VRF`: IPv4 entry `198.18.193.1/32` pointing to `NextHopGroup#10`, and IPv4 entry `198.18.193.2/32` pointing to `NextHopGroup#50`.
   * In `REPAIR_VRF`: IPv4 entry `198.18.193.1/32` pointing to `NextHopGroup#30`.
2. Send every AFT operation with `ack_type: RIB_AND_FIB_ACK` and verify that it returns `FIB_PROGRAMMED`.
3. Subscribe via gNMI to `.../afts/next-hop-groups/next-hop-group[id=10]/state/backup-active` and verify the initial value is `false`.
4. Send continuous IPv4 UDP/TCP traffic at a fixed rate of `1,000 packets per second (pps)` from ATE port-1 to `192.0.2.1`. Verify 100% egresses via ATE port-2 (encapsulated with outer destination `198.18.193.1`) with zero packet loss and no traffic egresses via ATE port-3.
5. Send a gRIBI `ModifyRequest` with `op: ADD`, `network_instance: "DEFAULT"`, `entry: backup_activate { next_hop_group: 10 }`, and `ack_type: RIB_AND_FIB_ACK`. Verify `ModifyResponse` returns `RIB_PROGRAMMED` and `FIB_PROGRAMMED`.
6. Verify the hardware forwarding ASIC switches `NextHopGroup#10` to its backup `NextHopGroup#20` (falling back to `REPAIR_VRF`, where `198.18.193.1/32` performs `decap + re-encap` to `198.18.193.2` in `TRANSIT_VRF` via `NextHopGroup#30`): 100% of traffic shifts to ATE port-3 (`NextHopGroup#50`) and traffic on ATE port-2 ceases. Estimate dataplane convergence time from packet loss: `Convergence Time (ms) = ((Tx Packets - Rx Packets) / Packet Rate (pps)) * 1000`. At `1,000 pps`, `1,000` dropped packets correspond to approximately `1 s` of convergence time. Verify that convergence time is within the target `1 s` threshold (`<= 1,000` dropped packets at `1,000 pps`).
7. Verify via gNMI (`Get` / `Subscribe`) that `.../afts/next-hop-groups/next-hop-group[id=10]/state/backup-active` reports `true`. Send a gRIBI `GetRequest` with `aft: BACKUP_ACTIVATE` or `all: {}` and verify the returned AFT entry contains `backup_activate: { next_hop_group: 10 }` with `rib_status: PROGRAMMED` and `fib_status: PROGRAMMED`.
8. Send a gRIBI `ModifyRequest` with `op: DELETE`, `network_instance: "DEFAULT"`, `entry: backup_activate { next_hop_group: 10 }`, and `ack_type: RIB_AND_FIB_ACK`. Verify `FIB_PROGRAMMED`, restoration to ATE port-2 within the `1 s` convergence threshold (`<= 1,000` dropped packets at `1,000 pps`), and gNMI `backup-active: false`.

### TE-11.4.2: gRIBI BACKUP_ACTIVATE with FIB ACK and traffic failover (IPv6)

Validate dual-stack support by executing the `BACKUP_ACTIVATE` lifecycle for IPv6 routing and traffic forwarding with `REPAIR_VRF` fallback.

1. Using the `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` tunnel hierarchy from TE-11.4.1 (or equivalent IPv6 next-hops `NextHop#11` on DUT port-2 and `NextHop#12` on DUT port-3 in `DEFAULT`, where primary `NextHopGroup#110` references `backup_next_hop_group: 120` configured to fall back to `REPAIR_VRF`, and `REPAIR_VRF` performs `decap + re-encap` into `TRANSIT_VRF` towards ATE port-3), program IPv6 entry `2001:db8:feed::/64` in `DEFAULT` pointing to the ingress/primary group (`NextHopGroup#100` / `NextHopGroup#110`).
2. Verify each AFT operation returns `FIB_PROGRAMMED`.
3. Send continuous IPv6 traffic at `1,000 pps` from ATE port-1 to `2001:db8:feed::1` and verify 100% egresses via ATE port-2.
4. Send a gRIBI `ModifyRequest` with `op: ADD`, `network_instance: "DEFAULT"`, `entry: backup_activate { next_hop_group: 10 }` (or `110`), and `ack_type: RIB_AND_FIB_ACK`. Verify `FIB_PROGRAMMED`, traffic shift to ATE port-3 via the `REPAIR_VRF` fallback path within the `1 s` convergence threshold (`<= 1,000` dropped packets at `1,000 pps`), and gNMI `backup-active: true`.
5. Send a gRIBI `ModifyRequest` with `op: DELETE` for `backup_activate`. Verify `FIB_PROGRAMMED`, restoration to ATE port-2 within the `1 s` convergence threshold, and telemetry `backup-active: false`.

### TE-11.4.3: Hierarchical encap and transit tunnel activation validation

Validate `BACKUP_ACTIVATE` behavior in hierarchical encapsulation and transit tunnel fast-reroute environments across all four testbed ports.

1. Configure the hierarchical forwarding pipeline via gRIBI. All `NextHop` (`301, 302, 303, 310, 401, 402, 403`) and `NextHopGroup` (`300, 310, 320, 400, 402, 410`) objects are defined in `DEFAULT`, while prefix routes are installed in `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` with `next_hop_group_network_instance: "DEFAULT"`:
   * In `DEFAULT`, configure:
     * `NextHop#301`: IP-in-IP encap with `src_ip: 198.51.100.1`, `dst_ip: 198.18.193.1`, and `network_instance: "TRANSIT_VRF"`.
     * `NextHop#302`: IP-in-IP encap with `src_ip: 198.51.100.1`, `dst_ip: 198.18.193.2`, and `network_instance: "TRANSIT_VRF"`.
     * `NextHop#303`: IP-in-IP `decap + re-encap` (`decapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`, `encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`) with `src_ip: 198.51.100.1`, `dst_ip: 198.18.193.1`, forwarding via DUT port-3 (`198.51.100.10`).
     * `NextHop#310`: VRF fallback with `network_instance: "REPAIR_VRF"`.
     * `NextHop#401`: egress via DUT port-2 to `198.51.100.6`.
     * `NextHop#402`: egress via DUT port-3 to `198.51.100.10`.
     * `NextHop#403`: egress via DUT port-4 to `198.51.100.14`.
     * `NextHopGroup#310` (backup VRF-fallback group in `DEFAULT`): contains `NextHop#310` (`network_instance: "REPAIR_VRF"`).
     * `NextHopGroup#300` (primary tunnel group in `DEFAULT`): contains `NextHop#301` with `backup_next_hop_group: 310`.
     * `NextHopGroup#320` (repair tunnel group in `DEFAULT`): contains `NextHop#302`.
     * `NextHopGroup#402` (repair transit group in `DEFAULT`): contains `NextHop#303` / `NextHop#402`.
     * `NextHopGroup#400` (primary transit group in `DEFAULT`): contains `NextHop#401` with `backup_next_hop_group: 310` (fallback to `REPAIR_VRF`).
     * `NextHopGroup#410` (backup transit group in `DEFAULT`): contains `NextHop#403`.
   * Configure prefix routes pointing back to the NextHopGroups in `DEFAULT`:
     * In `DEFAULT`: point `192.0.2.0/24` to `NextHopGroup#300`.
     * In `TRANSIT_VRF`: point `198.18.193.1/32` to `NextHopGroup#400` and `198.18.193.2/32` to `NextHopGroup#410`.
     * In `REPAIR_VRF`: point `198.18.193.1/32` to `NextHopGroup#402` (`decap + re-encap` towards ATE port-3) and `192.0.2.0/24` to `NextHopGroup#320` (re-encapsulating to `198.18.193.2/32` in `TRANSIT_VRF` towards ATE port-4).
2. Verify all entries are confirmed with `FIB_PROGRAMMED`.
3. Send traffic at `1,000 pps` from ATE port-1 to `192.0.2.1` and verify egress on ATE port-2 with an IP-in-IP outer destination of `198.18.193.1`.
4. Activate `backup_activate` for `NextHopGroup#400` with `op: ADD` and `ack_type: RIB_AND_FIB_ACK`. Verify `FIB_PROGRAMMED`, fallback to `REPAIR_VRF` and failover to `NextHopGroup#402` via ATE port-3 while retaining outer destination `198.18.193.1`, convergence within `1 s` (`<= 1,000` dropped packets at `1,000 pps`), and `backup-active: true`.
5. Activate `backup_activate` for `NextHopGroup#300`. Verify `FIB_PROGRAMMED`, fallback to `REPAIR_VRF` and failover via `NextHopGroup#320` and `NextHopGroup#410` to ATE port-4 with outer destination `198.18.193.2` within the `1 s` convergence threshold.
6. Delete `backup_activate` for `NextHopGroup#300` and `NextHopGroup#400`. Verify `FIB_PROGRAMMED` and restoration to the primary path on ATE port-2 within the `1 s` convergence threshold.

### TE-11.4.4: Negative scenarios

1. Target non-existent `NextHopGroup#999999` with `op: ADD`, `network_instance: "DEFAULT"`, `entry: backup_activate { next_hop_group: 999999 }`, and `ack_type: RIB_AND_FIB_ACK`. Verify rejection with `FAILED`, with no forwarding-table or telemetry changes.
2. Target non-existent `NextHopGroup#999999` with `op: DELETE`, `network_instance: "DEFAULT"`, `entry: backup_activate { next_hop_group: 999999 }`, and `ack_type: RIB_AND_FIB_ACK`. Verify rejection with `FAILED`, with no forwarding-table or telemetry changes.
3. Program `NextHop#501` in `NextHopGroup#500` (in `DEFAULT`) without a `backup_next_hop_group`. Activate `backup_activate` for group 500 and verify `FAILED`; traffic must continue via `NextHop#501` without disruption.
4. In `DEFAULT`, program `NextHop#601` in `NextHopGroup#600` with `backup_next_hop_group: 610`, where group 610 contains `NextHop#602` configured with `network_instance: "REPAIR_VRF"`. Activate backup for group 600 and verify `FIB_PROGRAMMED`. Attempt to delete group 600 while backup activation remains active; verify dependency validation rejects the deletion (`FAILED`) without inconsistent forwarding state. Delete `backup_activate` first, then verify group 600 and `NextHop#601` can be deleted successfully.
   After deletion, verify via gNMI (`Get` / `Subscribe`) that `/network-instances/network-instance[name=DEFAULT]/afts/next-hop-groups/next-hop-group[id=600]/state/id` and `/network-instances/network-instance[name=DEFAULT]/afts/next-hops/next-hop[index=601]/state/index` are removed from operational AFT state, and verify via gRIBI `Get` that `NextHopGroup#600` and `NextHop#601` are absent. Re-program `NextHop#601` and `NextHopGroup#600` reusing the same IDs with `ack_type: RIB_AND_FIB_ACK` and verify `FIB_PROGRAMMED` to confirm the AFT identifiers and associated forwarding resources were cleanly reclaimed.

### TE-11.4.5: gRIBI process restart during active backup

Validate that a local device process restart while `BACKUP_ACTIVATE` is active reconciles the control-plane state without data-plane traffic loss or core dumps.

1. Program the IPv4 forwarding entries and primary/backup next-hop groups from TE-11.4.1, activate `backup_activate` for `NextHopGroup#10`, and verify `FIB_PROGRAMMED`, `backup-active: true`, and traffic forwarding via ATE port-3.
2. Start continuous IPv4 traffic at `1,000 pps` from ATE port-1 to `192.0.2.1`, record packet loss and forwarding counters, and trigger a restart of the device's local gRIBI process while preserving the DUT and ASIC state.
3. Verify the process returns to service and reconciles the persisted gRIBI and `BACKUP_ACTIVATE` state. The active backup remains installed, `backup-active` reports `true` after reconciliation, and traffic continues via ATE port-3 with zero packet loss.
4. Verify there are no core dumps, unexpected process crashes, stale or duplicate AFT entries, or inconsistent RIB/FIB status. Issue a gRIBI `Get` and confirm the active `backup_activate` entry is `PROGRAMMED` in both RIB and FIB.
5. Delete `backup_activate` and verify `FIB_PROGRAMMED`, `backup-active: false`, and recovery of traffic to the primary path on ATE port-2 within the `1 s` convergence threshold.

### TE-11.4.6: High availability and Non-Stop Routing supervisor switchover

Validate that active `BACKUP_ACTIVATE` state is synchronized across redundant supervisors and that traffic remains on the backup path during a switchover.

1. Verify redundant controller cards report `PRIMARY` and `SECONDARY` through `/components/component/state/redundant-role`, and that the standby supervisor is ready.
2. Under continuous traffic at `1,000 pps`, activate `backup_activate` for `NextHopGroup#10`. Verify `FIB_PROGRAMMED`, `backup-active: true`, and forwarding via ATE port-3.
3. Issue the gNOI `system.System.SwitchControlProcessor` RPC and verify that the standby supervisor assumes the `PRIMARY` role.
4. Verify that traffic remains on the backup path with zero loss or only the vendor-documented sub-second NSR convergence loss, without reverting to the primary path.
5. Connect a gRIBI client to the new supervisor and issue `gRIBI.Get`. Verify the active trigger remains `PROGRAMMED` in both RIB and FIB and telemetry continues to report `backup-active: true`.
6. Delete the trigger from the new supervisor and verify `FIB_PROGRAMMED`, restoration to ATE port-2 within the `1 s` convergence threshold, and `backup-active: false`.

### TE-11.4.7: Asynchronous late binding of backup next-hop groups

Validate that a backup NHG can be attached after primary forwarding is already active without disrupting traffic, and then immediately activated via `BACKUP_ACTIVATE`.

1. In `DEFAULT`, program `NextHop#701` (DUT port-2) and `NextHopGroup#700` without a backup reference, bind `198.18.193.1/32` in `TRANSIT_VRF` to group 700 (with `192.0.2.0/24` in `DEFAULT` encapsulating to `198.18.193.1` in `TRANSIT_VRF`), and verify `FIB_PROGRAMMED`, primary forwarding via ATE port-2, an unpopulated backup reference, and `backup-active: false`.
2. While traffic continues at `1,000 pps`, program `NextHop#702` (`network_instance: "REPAIR_VRF"`) and `NextHopGroup#720` in `DEFAULT` (with `198.18.193.1/32` in `REPAIR_VRF` performing `decap + re-encap` to `198.18.193.2/32` in `TRANSIT_VRF` towards ATE port-3), then update group 700 to add `backup_next_hop_group: 720`. Verify `FIB_PROGRAMMED`, zero traffic loss on the active primary path, telemetry showing backup group 720, and `backup-active: false`.
3. Activate `backup_activate` for group 700 and verify `FIB_PROGRAMMED`, traffic shift to ATE port-3 within the `1 s` convergence threshold (`<= 1,000` dropped packets at `1,000 pps`), and `backup-active: true`.
4. Delete the trigger and verify `FIB_PROGRAMMED`, restoration to ATE port-2 within the `1 s` convergence threshold, and `backup-active: false`.

### TE-11.4.8: Transit prefix-scale BACKUP_ACTIVATE failover convergence

Validate `BACKUP_ACTIVATE` functional correctness and failover/restoration convergence under scaled transit prefix fan-out so that prefix-dependent reprogramming latency is exercised and bounded (unlike the single-prefix cases in TE-11.4.1–TE-11.4.7). Execute the generalized procedure below across two scale points — a smaller baseline scale point and a larger worst-case scale point — enforcing `< 5 s` worst-case failover and restoration convergence at both points:

| Scale Point | Primary Transit NHGs Triggered (`N`) | `/32` Prefixes on `NextHopGroup#800` (`P0`) | `/32` Prefixes per Additional NHG `NextHopGroup#801`–`#(800+N-1)` (`Prest`) | Total Transit & Repair `/32` Prefixes | Convergence Bound (Failover & Restoration) |
| --- | --- | --- | --- | --- | --- |
| Point 1 (Baseline scale) | `1` (`NextHopGroup#800`) | `2,000` | `0` | `2,000` | `< 5 s` (`< 5,000` dropped packets/flow at `1,000 pps`) |
| Point 2 (Worst-case scale) | `10` (`NextHopGroup#800`–`#809`) | `4,400` | `1,400` | `17,000` | `< 5 s` (`< 5,000` dropped packets/flow at `1,000 pps`) |

For each scale point `(N, P0, Prest)`:

1. **Setup scaled transit forwarding hierarchy:** Record the `used` and `free` values of every `INTEGRATED_CIRCUIT` resource at `/components/component/integrated-circuit/utilization/resources/resource/state/` as the pre-programming baseline. Then, reusing the `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` forwarding model from TE-11.4.1 (`NextHop#1` via DUT port-2, `NextHop#2` via DUT port-3, `NextHopGroup#20` falling back to `REPAIR_VRF`, `NextHopGroup#30` performing `decap + re-encap` to `198.18.193.2/32`, and `NextHopGroup#50` egressing via DUT port-3):
   * In `DEFAULT`, program `N` primary transit NHGs (`NextHopGroup#800` through `NextHopGroup#(800 + N - 1)`), each containing `NextHop#1` (weight 1) and `backup_next_hop_group: 20`.
   * In `TRANSIT_VRF` and `REPAIR_VRF`, program `/32` IPv4 prefixes from `198.19.0.0/16` (avoiding `198.18.193.0/24`) in gRIBI batches of up to `500` operations with `ack_type: RIB_AND_FIB_ACK`:
     * For `NextHopGroup#800`: program `P0` sequential `/32` prefixes starting at `198.19.0.0/32` (`198.19.0.0/32`–`198.19.7.207/32` for Point 1; `198.19.0.0/32`–`198.19.17.47/32` for Point 2) in `TRANSIT_VRF` pointing to `NextHopGroup#800`, and the matching `P0` `/32` prefixes in `REPAIR_VRF` pointing to `NextHopGroup#30`.
     * When `N > 1`, for each additional NHG `NextHopGroup#(800 + i)` (`i = 1..N-1`): program `Prest` sequential `/32` prefixes starting at `198.19.(20 * i).0/32` in `TRANSIT_VRF` pointing to `NextHopGroup#(800 + i)`, and the matching `Prest` `/32` prefixes in `REPAIR_VRF` pointing to `NextHopGroup#30`.
   * In `DEFAULT`, program ingress encap NHs and NHGs (`NextHop#810`–`NextHop#812` for Point 1; `NextHop#810`–`NextHop#814` for Point 2, with matching `NextHopGroup#810`–`#814`) and dual-stack data prefix entries (`192.0.2.16/28` IPv4 and `2001:db8:feed:10::/64` IPv6 split into per-flow `/32` and `/128` entries) encapsulating into representative sampled transit `/32` destinations spanning the first, middle, and last installed prefixes of `NextHopGroup#800` (and, when `N > 1`, the first and last installed prefixes of `NextHopGroup#(800 + N - 1)`).
   * Verify all AFT entries return `FIB_PROGRAMMED`, and subscribe via gNMI to `.../afts/next-hop-groups/next-hop-group[id=800..(800+N-1)]/state/backup-active`, confirming initial value `false`.
2. **Establish baseline traffic:** Start continuous IPv4 and IPv6 traffic flows from ATE port-1 at `1,000 pps` per flow targeting all sampled prefixes for the active scale point. Verify 100% egresses via ATE port-2 with zero packet loss.
3. **Trigger failover (`op: ADD`) and verify `< 5 s` convergence:** Send a single gRIBI `ModifyRequest` containing `N` `op: ADD` `backup_activate` operations for `NextHopGroup#800` through `NextHopGroup#(800 + N - 1)` (`network_instance: "DEFAULT"`, `ack_type: RIB_AND_FIB_ACK`). Record RPC latency to first and last `FIB_PROGRAMMED` responses. Verify all `N` operations return `FIB_PROGRAMMED`, gNMI `backup-active: true` for all `N` NHGs, and 100% traffic failover to ATE port-3 across all monitored flows (traffic on ATE port-2 ceases). Estimate and log dataplane failover convergence time per flow (`Convergence Time (ms) = ((Tx Packets - Rx Packets) / Packet Rate (pps)) * 1000`), and verify worst-case (maximum across all monitored prefixes) convergence time is `< 5 s` (`< 5,000` dropped packets per flow at `1,000 pps`).
4. **Restore primary path (`op: DELETE`) and verify `< 5 s` convergence:** Send a single gRIBI `ModifyRequest` containing `N` `op: DELETE` `backup_activate` operations for `NextHopGroup#800` through `NextHopGroup#(800 + N - 1)` (`network_instance: "DEFAULT"`, `ack_type: RIB_AND_FIB_ACK`). Verify all `N` operations return `FIB_PROGRAMMED`, gNMI `backup-active: false` for all `N` NHGs, 100% traffic restoration to ATE port-2 across all monitored flows, and worst-case restoration convergence time `< 5 s` (`< 5,000` dropped packets per flow at `1,000 pps`).
5. **Flush between scale points:** Stop traffic and flush `DEFAULT`, `TRANSIT_VRF`, and `REPAIR_VRF` before advancing to the next scale point. Verify no process crashes, core dumps, or stale AFT entries, and that the `INTEGRATED_CIRCUIT` resource `used` / `free` values return to the pre-programming baseline (no leaked FIB or next-hop-group resources). Log per-flow and worst-case convergence times for both scale points so scaling behavior between Point 1 and Point 2 (and progress toward prefix-independent hardware switchover) is directly observable.

### TE-11.4.9: Encap prefix-scale BACKUP_ACTIVATE failover convergence (ENCAP_TE_VRF fallback to DEFAULT)

Validate `BACKUP_ACTIVATE` functional correctness and failover/restoration convergence at the ingress encapsulation stage, complementing the transit-stage coverage of TE-11.4.8. In the encapsulation VRF (`ENCAP_TE_VRF`), many dual-stack cluster prefixes reference a single tunnel-group NHG whose next-hop performs IP-in-IP encapsulation into `TRANSIT_VRF`. The backup of such an encap NHG is a plain VRF fallback to `DEFAULT` (no decapsulation is required because the packet has not been encapsulated yet), so once the backup is activated the affected prefixes must be forwarded natively according to the `DEFAULT` routing table. Because every prefix referencing the activated NHG is affected, this subtest exercises the prefix-dependent reprogramming latency at the encap stage and bounds it. Execute the generalized procedure below across two scale points, enforcing `< 5 s` worst-case failover and restoration convergence at both points:

| Scale Point | Encap NHGs Triggered (`N`) | Prefixes on `NextHopGroup#900` (`P0`, IPv4 `/24` + IPv6 `/64`) | Prefixes per Additional NHG `NextHopGroup#901`–`#(900+N-1)` (`Prest`, IPv4 `/24` + IPv6 `/64`) | Total `ENCAP_TE_VRF` Prefixes | Convergence Bound (Failover & Restoration) |
| --- | --- | --- | --- | --- | --- |
| Point 1 (Baseline scale) | `1` (`NextHopGroup#900`) | `320` (`160` + `160`) | `0` | `320` | `< 5 s` (`< 5,000` dropped packets/flow at `1,000 pps`) |
| Point 2 (Worst-case scale) | `100` (`NextHopGroup#900`–`#999`) | `1,300` (`650` + `650`) | `160` (`80` + `80`) | `17,140` | `< 5 s` (`< 5,000` dropped packets/flow at `1,000 pps`) |

Subtest setup (performed once, before the first scale point):

1. **Create the encap VRF and the native fallback routes (gNMI):** Create the `ENCAP_TE_VRF` network instance (`L3VRF`, no interfaces). In `DEFAULT`, configure static routes `100.64.0.0/10` via `198.51.100.14` and `2001:db8:a000::/48` via `2001:db8:4::2` (ATE port-4); they stand in for the BGP / IS-IS routes that carry the traffic natively once an encap NHG has fallen back to `DEFAULT`.
2. **Steer ingress traffic into the encap VRF (gNMI):** In `DEFAULT`, configure the VRF selection policy `vrf_selection_policy_encap` (`type: VRF_SELECTION_POLICY`) with rule `1` matching IPv4 `dscp-set: [10]` and rule `2` matching IPv6 `dscp-set: [10]`, both with `action/network-instance: ENCAP_TE_VRF`, followed by rule `3` with no match condition and `action/network-instance: DEFAULT`; apply it to DUT port-1 via `apply-vrf-selection-policy`. While `ENCAP_TE_VRF` is still empty, send a short IPv4 probe flow to `100.64.0.1` and a short IPv6 probe flow to `2001:db8:a000::1` from ATE port-1 with DSCP `0` (not matched by rules `1`–`2`) and verify both egress natively via ATE port-4, confirming the `DEFAULT` fallback routes before any encap state is programmed.
3. **Record the hardware resource baseline (gNMI):** Record the `used` and `free` values of every `INTEGRATED_CIRCUIT` resource at `/components/component/integrated-circuit/utilization/resources/resource/state/` to compare against after each flush.

For each scale point `(N, P0, Prest)`:

1. **Program the scaled encap hierarchy (gRIBI):** Program all `NextHop` and `NextHopGroup` entries in `DEFAULT`, sending every operation with `ack_type: RIB_AND_FIB_ACK` in gRIBI batches of up to `500` operations:
   * `NextHop#1000`: VRF fallback with `network_instance: "DEFAULT"`. `NextHopGroup#1000` (autoback fallback NHG): `NextHop#1000` with weight 1.
   * `NextHop#1` (egress interface DUT port-2, next-hop IP `198.51.100.6`, as in TE-11.4.1) and `NextHopGroup#1010` (transit NHG): `NextHop#1` with weight 1. The transit endpoints are deliberately kept on a single primary path without a backup so that the encap-stage trigger is the only failover mechanism exercised.
   * For `i = 0..N-1`: `NextHop#(900 + i)`: IP-in-IP encap with `encapsulate_header: OPENCONFIGAFTTYPESENCAPSULATIONHEADERTYPE_IPV4`, `ip_in_ip { src_ip: 198.51.100.1, dst_ip: 198.18.194.(1 + i) }`, and `network_instance: "TRANSIT_VRF"`. `NextHopGroup#(900 + i)` (encap tunnel-group NHG): `NextHop#(900 + i)` with weight 1 and `backup_next_hop_group: 1000`. A distinct tunnel destination per NHG prevents the implementation from collapsing the `N` groups into one shared forwarding object.
   * In `TRANSIT_VRF`: IPv4 entries `198.18.194.(1 + i)/32` for `i = 0..N-1`, each pointing to `NextHopGroup#1010`.
   * In `ENCAP_TE_VRF` (all entries with `next_hop_group_network_instance: "DEFAULT"`): allocate IPv4 `/24` prefixes sequentially from `100.64.0.0/24` and IPv6 `/64` prefixes sequentially from `2001:db8:a000::/64`. The first `P0 / 2` prefixes of each family point to `NextHopGroup#900` (`100.64.0.0/24`–`100.64.159.0/24` and `2001:db8:a000::/64`–`2001:db8:a000:9f::/64` for Point 1; `100.64.0.0/24`–`100.66.137.0/24` and `2001:db8:a000::/64`–`2001:db8:a000:289::/64` for Point 2). When `N > 1`, each additional `NextHopGroup#(900 + i)` (`i = 1..N-1`) receives the next `Prest / 2` prefixes of each family, so Point 2 ends at `100.97.121.0/24` and `2001:db8:a000:2179::/64`.
   * Verify every operation returns `FIB_PROGRAMMED`. Via gRIBI `Get` (`network_instance: "ENCAP_TE_VRF"`) and gNMI AFT telemetry (`.../afts/ipv4-unicast/ipv4-entry/state/next-hop-group` and `.../afts/ipv6-unicast/ipv6-entry/state/next-hop-group`), verify that the number of installed entries per family equals `(P0 + (N - 1) * Prest) / 2` and that the sampled prefixes used in step 2 reference the expected NHG. Subscribe via gNMI to `.../afts/next-hop-groups/next-hop-group[id=900..(900+N-1)]/state/backup-active` and confirm the initial value `false`.
2. **Establish baseline traffic:** Start continuous IPv4 and IPv6 flows from ATE port-1 at `1,000 pps` per flow, each marked with DSCP `10` so that `vrf_selection_policy_encap` steers it into `ENCAP_TE_VRF`, targeting host `.1` / `::1` of representative sampled prefixes: the first, middle, and last prefix of each family installed for `NextHopGroup#900` and, when `N > 1`, the first and last prefix of each family installed for `NextHopGroup#(900 + N - 1)` (`6` flows for Point 1, `10` flows for Point 2). Verify 100% of every flow egresses via ATE port-2 IP-in-IP encapsulated with outer source `198.51.100.1` and the outer destination `198.18.194.(1 + i)` of the NHG that the sampled prefix references, with zero packet loss and no traffic on ATE port-4.
3. **Trigger failover (`op: ADD`) and verify `< 5 s` convergence:** Send a single gRIBI `ModifyRequest` containing `N` `op: ADD` `backup_activate` operations for `NextHopGroup#900` through `NextHopGroup#(900 + N - 1)` (`network_instance: "DEFAULT"`, `ack_type: RIB_AND_FIB_ACK`). Record the RPC latency to the first and last `FIB_PROGRAMMED` responses. Verify all `N` operations return `FIB_PROGRAMMED`, gNMI `backup-active: true` for all `N` NHGs, and that 100% of every monitored flow now egresses via ATE port-4 as native (unencapsulated) IPv4 / IPv6 with DSCP `10` preserved, following the `DEFAULT` static routes, while traffic on ATE port-2 ceases. Estimate and log the dataplane failover convergence time per flow (`Convergence Time (ms) = ((Tx Packets - Rx Packets) / Packet Rate (pps)) * 1000`), and verify that the worst case across all monitored prefixes is `< 5 s` (`< 5,000` dropped packets per flow at `1,000 pps`).
4. **Restore primary path (`op: DELETE`) and verify `< 5 s` convergence:** Send a single gRIBI `ModifyRequest` containing `N` `op: DELETE` `backup_activate` operations for the same NHGs (`network_instance: "DEFAULT"`, `ack_type: RIB_AND_FIB_ACK`). Verify all `N` operations return `FIB_PROGRAMMED`, gNMI `backup-active: false` for all `N` NHGs, that 100% of every monitored flow is again IP-in-IP encapsulated via ATE port-2 with the expected outer destination, and that the worst-case restoration convergence time is `< 5 s` (`< 5,000` dropped packets per flow at `1,000 pps`).
5. **Flush between scale points:** Stop traffic and flush `DEFAULT`, `TRANSIT_VRF`, and `ENCAP_TE_VRF` before advancing to the next scale point. Verify via gRIBI `Get` that no AFT entries remain in `ENCAP_TE_VRF`, that there are no process crashes or core dumps, and that the `INTEGRATED_CIRCUIT` resource `used` / `free` values return to the baseline recorded during subtest setup (no leaked FIB or next-hop-group resources). Log per-flow and worst-case convergence times for both scale points so scaling behavior between Point 1 and Point 2, and relative to the transit-stage results of TE-11.4.8, is directly observable.

Subtest teardown (after the last scale point): remove the `vrf_selection_policy_encap` binding from DUT port-1, delete the policy, delete the two static routes from `DEFAULT`, and delete `ENCAP_TE_VRF`, restoring the shared baseline used by the other subtests.

#### Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "Ethernet1/1",
        "config": {"name": "Ethernet1/1", "enabled": true, "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {"subinterface": [{"index": 0, "config": {"index": 0, "enabled": true}}]}
      }
    ]
  },
  "network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "config": {"name": "DEFAULT", "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"},
        "policy-forwarding": {
          "interfaces": {
            "interface": [
              {
                "interface-id": "Ethernet1/1.0",
                "config": {"interface-id": "Ethernet1/1.0", "apply-vrf-selection-policy": "vrf_selection_policy_encap"},
                "interface-ref": {"config": {"interface": "Ethernet1/1", "subinterface": 0}}
              }
            ]
          },
          "policies": {
            "policy": [
              {
                "policy-id": "vrf_selection_policy_encap",
                "config": {"policy-id": "vrf_selection_policy_encap", "type": "openconfig-policy-forwarding:VRF_SELECTION_POLICY"},
                "rules": {
                  "rule": [
                    {"sequence-id": 1, "config": {"sequence-id": 1}, "ipv4": {"config": {"dscp-set": [10]}}, "action": {"config": {"network-instance": "ENCAP_TE_VRF"}}},
                    {"sequence-id": 2, "config": {"sequence-id": 2}, "ipv6": {"config": {"dscp-set": [10]}}, "action": {"config": {"network-instance": "ENCAP_TE_VRF"}}},
                    {"sequence-id": 3, "config": {"sequence-id": 3}, "action": {"config": {"network-instance": "DEFAULT"}}}
                  ]
                }
              }
            ]
          }
        },
        "protocols": {
          "protocol": [
            {
              "identifier": "openconfig-policy-types:STATIC",
              "name": "DEFAULT",
              "config": {"identifier": "openconfig-policy-types:STATIC", "name": "DEFAULT"},
              "static-routes": {
                "static": [
                  {"prefix": "100.64.0.0/10", "config": {"prefix": "100.64.0.0/10"}, "next-hops": {"next-hop": [{"index": "0", "config": {"index": "0", "next-hop": "198.51.100.14"}}]}},
                  {"prefix": "2001:db8:a000::/48", "config": {"prefix": "2001:db8:a000::/48"}, "next-hops": {"next-hop": [{"index": "0", "config": {"index": "0", "next-hop": "2001:db8:4::2"}}]}}
                ]
              }
            }
          ]
        }
      },
      {"name": "ENCAP_TE_VRF", "config": {"name": "ENCAP_TE_VRF", "type": "openconfig-network-instance-types:L3VRF"}}
    ]
  }
}
```

### Cleanup

1. Stop all OTG traffic flows.
2. Delete any active `backup_activate` entries and send a gRIBI `Flush` RPC targeting `DEFAULT`, `TRANSIT_VRF`, `REPAIR_VRF`, and (if still present) `ENCAP_TE_VRF` to remove all programmed AFT entries.
3. Remove the `vrf_selection_policy_encap` binding from DUT port-1, delete the policy, and delete the static routes added to `DEFAULT` by TE-11.4.9 if the subtest teardown did not complete.
4. Revert interface IP configurations and remove non-default network instances (`TRANSIT_VRF`, `REPAIR_VRF`, `ENCAP_TE_VRF`) so the DUT returns to its baseline operational state.

## Canonical OC

```json
{
  "interfaces": {
    "interface": [
      {
        "name": "Ethernet1/1",
        "config": {"name": "Ethernet1/1", "enabled": true, "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {"subinterface": [{"index": 0, "config": {"index": 0, "enabled": true}, "ipv4": {"addresses": {"address": [{"ip": "198.51.100.1", "config": {"ip": "198.51.100.1", "prefix-length": 30}}]}}, "ipv6": {"addresses": {"address": [{"ip": "2001:db8:1::1", "config": {"ip": "2001:db8:1::1", "prefix-length": 126}}]}}}]}
      },
      {
        "name": "Ethernet1/2",
        "config": {"name": "Ethernet1/2", "enabled": true, "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {"subinterface": [{"index": 0, "config": {"index": 0, "enabled": true}, "ipv4": {"addresses": {"address": [{"ip": "198.51.100.5", "config": {"ip": "198.51.100.5", "prefix-length": 30}}]}}, "ipv6": {"addresses": {"address": [{"ip": "2001:db8:2::1", "config": {"ip": "2001:db8:2::1", "prefix-length": 126}}]}}}]}
      },
      {
        "name": "Ethernet1/3",
        "config": {"name": "Ethernet1/3", "enabled": true, "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {"subinterface": [{"index": 0, "config": {"index": 0, "enabled": true}, "ipv4": {"addresses": {"address": [{"ip": "198.51.100.9", "config": {"ip": "198.51.100.9", "prefix-length": 30}}]}}, "ipv6": {"addresses": {"address": [{"ip": "2001:db8:3::1", "config": {"ip": "2001:db8:3::1", "prefix-length": 126}}]}}}]}
      },
      {
        "name": "Ethernet1/4",
        "config": {"name": "Ethernet1/4", "enabled": true, "type": "iana-if-type:ethernetCsmacd"},
        "subinterfaces": {"subinterface": [{"index": 0, "config": {"index": 0, "enabled": true}, "ipv4": {"addresses": {"address": [{"ip": "198.51.100.13", "config": {"ip": "198.51.100.13", "prefix-length": 30}}]}}, "ipv6": {"addresses": {"address": [{"ip": "2001:db8:4::1", "config": {"ip": "2001:db8:4::1", "prefix-length": 126}}]}}}]}
      }
    ]
  },
  "network-instances": {
    "network-instance": [
      {
        "name": "DEFAULT",
        "config": {"name": "DEFAULT", "type": "openconfig-network-instance-types:DEFAULT_INSTANCE"},
        "interfaces": {"interface": [
          {"id": "Ethernet1/1.0", "config": {"id": "Ethernet1/1.0", "interface": "Ethernet1/1", "subinterface": 0}},
          {"id": "Ethernet1/2.0", "config": {"id": "Ethernet1/2.0", "interface": "Ethernet1/2", "subinterface": 0}},
          {"id": "Ethernet1/3.0", "config": {"id": "Ethernet1/3.0", "interface": "Ethernet1/3", "subinterface": 0}},
          {"id": "Ethernet1/4.0", "config": {"id": "Ethernet1/4.0", "interface": "Ethernet1/4", "subinterface": 0}}
        ]}
      },
      {"name": "TRANSIT_VRF", "config": {"name": "TRANSIT_VRF", "type": "openconfig-network-instance-types:L3VRF"}},
      {"name": "REPAIR_VRF", "config": {"name": "REPAIR_VRF", "type": "openconfig-network-instance-types:L3VRF"}}
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/config/name:
  /interfaces/interface/config/type:
  /interfaces/interface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/config/index:
  /interfaces/interface/subinterfaces/subinterface/config/enabled:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv4/addresses/address/config/prefix-length:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/ip:
  /interfaces/interface/subinterfaces/subinterface/ipv6/addresses/address/config/prefix-length:
  /network-instances/network-instance/config/name:
  /network-instances/network-instance/config/type:
  /network-instances/network-instance/interfaces/interface/config/id:
  /network-instances/network-instance/interfaces/interface/config/interface:
  /network-instances/network-instance/interfaces/interface/config/subinterface:
  /interfaces/interface/state/oper-status:
  /interfaces/interface/subinterfaces/subinterface/state/oper-status:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/prefix:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv4-unicast/ipv4-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/prefix:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group:
  /network-instances/network-instance/afts/ipv6-unicast/ipv6-entry/state/next-hop-group-network-instance:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/id:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-next-hop-group:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/next-hops/next-hop/state/weight:
  /network-instances/network-instance/afts/next-hops/next-hop/state/index:
  /network-instances/network-instance/afts/next-hops/next-hop/state/ip-address:
  /network-instances/network-instance/afts/next-hops/next-hop/state/mac-address:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/interface:
  /network-instances/network-instance/afts/next-hops/next-hop/interface-ref/state/subinterface:
  /network-instances/network-instance/afts/next-hops/next-hop/state/network-instance:
  /network-instances/network-instance/afts/next-hops/next-hop/state/decapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/state/encapsulate-header:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/src-ip:
  /network-instances/network-instance/afts/next-hops/next-hop/ip-in-ip/state/dst-ip:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/interface-id:
  /network-instances/network-instance/policy-forwarding/interfaces/interface/config/apply-vrf-selection-policy:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/policy-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/config/type:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/config/sequence-id:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv4/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/ipv6/config/dscp-set:
  /network-instances/network-instance/policy-forwarding/policies/policy/rules/rule/action/config/network-instance:
  /network-instances/network-instance/protocols/protocol/static-routes/static/config/prefix:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/index:
  /network-instances/network-instance/protocols/protocol/static-routes/static/next-hops/next-hop/config/next-hop:
  /components/component/state/redundant-role:
    platform_type: ["CONTROLLER_CARD"]
  /components/component/integrated-circuit/utilization/resources/resource/state/name:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/used:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /components/component/integrated-circuit/utilization/resources/resource/state/free:
    platform_type: ["INTEGRATED_CIRCUIT"]
  # Backup activation state and structural list, see https://github.com/openconfig/public/pull/1541
  /network-instances/network-instance/afts/next-hop-groups/next-hop-group/state/backup-active:
  /network-instances/network-instance/afts/backup-activations/backup-activation/state/next-hop-group:
rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
      on_change: true
    gNMI.Get:
  gribi:
    gRIBI.Modify:
    gRIBI.Flush:
    gRIBI.Get:
  gnoi:
    system.System.KillProcess:
    system.System.SwitchControlProcessor:
```

## Minimum DUT Platform Requirement

MFF for subtests requiring redundant controller-card switchover (TE-11.4.6); vRX or FFF for all other subtests.
