# OC-1.3: Forwarding database MAC learning by VLAN

## Summary

Verify that the device under test (DUT) reports dynamic forwarding database
(FDB) entries for untagged and 802.1Q-tagged traffic. Learn the same source MAC
on two VLANs, then move it on just one VLAN. A subscriber must be able to tell
which physical port learned each (MAC, VLAN) pair, both from updates and from a
new subscription's initial snapshot.

## Testbed type

Use [atedut_4.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed).

### Topology

Connect each automated test equipment (ATE) port to the corresponding DUT port.
Only three links transmit traffic; `atedut_4.testbed` is the smallest available
testbed with at least three links, so port4 acts as a passive VLAN 200 sink.

| ATE port | DUT port | Switching mode | VLANs | Purpose |
| --- | --- | --- | --- | --- |
| port1 | port1 | Access | 100 | Untagged source and VLAN 100 receiver |
| port2 | port2 | Trunk | 100, 200 | Original tagged source |
| port3 | port3 | Trunk | 100, 200 | New source port for VLAN 100 |
| port4 | port4 | Access | 200 | Passive VLAN 200 sink |

## Procedure

### Prerequisites

* Dynamic MAC learning (`fdb/config/mac-learning`) is enabled in the default
  network instance.
* The DUT's FDB does not contain pre-existing entries for the test `(MAC, VLAN)`
  pairs (stale entries left behind by an aborted run fail the initial
  synchronization check until they age out).

### Test environment setup

1. Before changing the DUT, save VLANs 100 and 200 independently, the port
   settings the test will change, and any default network-instance bindings
   for the four ports. Stop if a configuration cannot be decoded completely.
   Detach those bindings. Create the VLANs in the default network instance,
   then configure the access and trunk ports in a separate gNMI Set. Preserve
   unrelated Ethernet settings and leave spanning tree unchanged. Verify
   `switched-vlan` config readback and wait for VLANs and links to come up.
2. Configure continuous 128-byte Ethernet II frames at 10 frames per second per
   flow, with unknown unicast destination `02:00:00:00:00:03` and a minimal IPv4
   header using RFC 5737 documentation addresses (`192.0.2.1` to `192.0.2.2`) so
   OTG sets explicit EtherTypes (`0x0800` untagged, `0x8100` with inner `0x0800`
   tagged). Leave the flows stopped until their respective steps. The test
   checks source learning, not forwarding or packet loss.
3. Start an ON_CHANGE gNMI subscription to the wildcarded `state` leaf paths of
   `fdb/mac-table/entries/entry[mac-address=*][vlan=*]` in the default network
   instance (`state/mac-address`, `state/vlan`, `state/entry-type`,
   `interface/interface-ref/state/interface`, and
   `interface/interface-ref/state/subinterface`). Wait for initial
   synchronization and filter updates by the three target `(mac-address, vlan)`
   keys. Reject existing entries for the test keys so they cannot satisfy the
   learning checks.

Allow up to one minute per convergence check. Match updates by both list keys,
not by the size or order of the MAC table. For each expected entry, check that
its MAC address and VLAN agree with the list keys and the corresponding state
leaves. The subscription uses MAC and VLAN as path keys; it does not require
separate key-leaf updates. Check them if present. Require a DYNAMIC entry and
the ingress interface name. These are physical switchports: accepting
`subinterface` absent or zero is a permissive relaxation of strict
`openconfig-interfaces.yang` (which states only the base interface is specified
for a Layer 2 reference). A nonzero or malformed reference is an error.

When running a single step, first establish any earlier learning steps on the
same subscription. Keep their flows running unless the procedure stops them.

### OC-1.3.1: Learn an untagged source

Send untagged frames from ATE port1 toward ATE port2 with source MAC
`02:00:00:00:00:01`. Verify that the DUT learns this source on DUT port1 in
VLAN 100, and that neither trunk test entry is present yet. Keep this traffic
active for the remaining steps.

### OC-1.3.2: Learn a tagged source on two VLANs

Start two flows on ATE port2 with source MAC `02:00:00:00:00:02`. Tag one
flow with VLAN 100 toward ATE port1 and the other with VLAN 200 toward ATE
port4. Verify that both entries coexist on DUT port2. The untagged source must
remain on DUT port1.

### OC-1.3.3: Move only the VLAN 100 entry

Stop the VLAN 100 flow on ATE port2. Send the same tagged source on ATE port3
toward ATE port1. Keep VLAN 200 traffic on ATE port2. Verify that the original
subscription converges to the following state, then verify the same result on
an independent, freshly synchronized subscription. At that point, check that
the original stream is still open and still reports all three bindings.

| Source MAC | VLAN | Expected DUT interface |
| --- | --- | --- |
| `02:00:00:00:00:01` | 100 | port1 |
| `02:00:00:00:00:02` | 100 | port3 |
| `02:00:00:00:00:02` | 200 | port2 |

### Cleanup

Register cleanup before each change so that a lost response does not prevent
restoration. Close subscriptions, stop ATE traffic, restore port settings,
restore existing VLANs or remove newly created ones, then reattach the original
network-instance bindings. Attempt each cleanup even if an earlier one fails.

## Canonical OC

Substitute the bound interface names and the DUT's default network instance
name for the examples below. The example shows the desired configuration,
not a root-level replace. Replace only the individual VLAN entries and each
port's `switched-vlan` subtree. Update port enablement and speed only as needed.

```json
{
  "openconfig-network-instance:network-instances": {
    "network-instance": [{
      "name": "DEFAULT",
      "config": {"name": "DEFAULT"},
      "vlans": {
        "vlan": [
          {"vlan-id": 100, "config": {"vlan-id": 100, "name": "vlan100"}},
          {"vlan-id": 200, "config": {"vlan-id": 200, "name": "vlan200"}}
        ]
      }
    }]
  },
  "openconfig-interfaces:interfaces": {
    "interface": [
      {
        "name": "port1",
        "config": {"name": "port1", "type": "iana-if-type:ethernetCsmacd", "enabled": true},
        "openconfig-if-ethernet:ethernet": {
          "openconfig-vlan:switched-vlan": {"config": {"interface-mode": "ACCESS", "access-vlan": 100}}
        }
      },
      {
        "name": "port2",
        "config": {"name": "port2", "type": "iana-if-type:ethernetCsmacd", "enabled": true},
        "openconfig-if-ethernet:ethernet": {
          "openconfig-vlan:switched-vlan": {"config": {"interface-mode": "TRUNK", "trunk-vlans": [100, 200]}}
        }
      },
      {
        "name": "port3",
        "config": {"name": "port3", "type": "iana-if-type:ethernetCsmacd", "enabled": true},
        "openconfig-if-ethernet:ethernet": {
          "openconfig-vlan:switched-vlan": {"config": {"interface-mode": "TRUNK", "trunk-vlans": [100, 200]}}
        }
      },
      {
        "name": "port4",
        "config": {"name": "port4", "type": "iana-if-type:ethernetCsmacd", "enabled": true},
        "openconfig-if-ethernet:ethernet": {
          "openconfig-vlan:switched-vlan": {"config": {"interface-mode": "ACCESS", "access-vlan": 200}}
        }
      }
    ]
  }
}
```

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /interfaces/interface/ethernet/switched-vlan/config/access-vlan:
  /interfaces/interface/ethernet/switched-vlan/config/interface-mode:
  /interfaces/interface/ethernet/switched-vlan/config/trunk-vlans:
  /network-instances/network-instance/fdb/mac-table/entries/entry/interface/interface-ref/state/interface:
  /network-instances/network-instance/fdb/mac-table/entries/entry/interface/interface-ref/state/subinterface:
  /network-instances/network-instance/fdb/mac-table/entries/entry/state/entry-type:
  /network-instances/network-instance/fdb/mac-table/entries/entry/state/mac-address:
  /network-instances/network-instance/fdb/mac-table/entries/entry/state/vlan:
  /network-instances/network-instance/vlans/vlan/config/name:
  /network-instances/network-instance/vlans/vlan/config/vlan-id:
  /network-instances/network-instance/vlans/vlan/state/name:
  /network-instances/network-instance/vlans/vlan/state/status:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
      update: true
      replace: true
      delete: true
    gNMI.Subscribe:
      on_change: true
      once: true
```

## Required DUT platform

FFF or MFF with OpenConfig switched VLAN support, dynamic MAC learning and
ON_CHANGE FDB telemetry.
