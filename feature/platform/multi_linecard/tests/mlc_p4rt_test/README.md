# PLT-2.2: Multi-linecard readiness: per-chip P4Runtime and packet I/O

## Summary

Checks that every forwarding chip can be programmed as an independent P4Runtime device on the chassis endpoint and that punted packets are delivered on the stream of the chip that owns the ingress port.

This test is part of the multi-linecard readiness suite. See
[the suite README](../../README.md) for the topology, flags, naming
conventions and the full requirement descriptions.

## Testbed type

*   [`TESTBED_DUT_ATE_4LINKS`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_4.testbed)

Place one DUT port on each forwarding chip of two different linecards.

## Procedure

Each subtest is named after the requirement it checks:

*   `MLC-P4RT-001`
*   `MLC-P4RT-002`
*   `MLC-DP-002`
*   `MLC-P4RT-003`
*   `MLC-P4RT-004`

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /components/component/integrated-circuit/config/node-id:
    platform_type: ["INTEGRATED_CIRCUIT"]
  /interfaces/interface/config/id:
  /interfaces/interface/state/id:
  /interfaces/interface/state/counters/in-pkts:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Subscribe:
  # TODO: Uncomment p4runtime RPCs once validated by validate_readme_spec.
  # p4runtime:
  #   p4runtime.P4Runtime.StreamChannel:
  #   p4runtime.P4Runtime.SetForwardingPipelineConfig:
  #   p4runtime.P4Runtime.GetForwardingPipelineConfig:
  #   p4runtime.P4Runtime.Write:
  #   p4runtime.P4Runtime.Read:
```

#### Canonical OC

```json
{
  "components": {
    "component": [
      {
        "config": {
          "name": "SwitchChip0/0"
        },
        "integrated-circuit": {
          "config": {
            "node-id": "1000"
          }
        },
        "name": "SwitchChip0/0"
      }
    ]
  },
  "interfaces": {
    "interface": [
      {
        "config": {
          "id": 1,
          "name": "Ethernet1/1/1"
        },
        "name": "Ethernet1/1/1"
      }
    ]
  }
}
```

## Cleanup

*   Close all active P4Runtime StreamChannel connections.

## Required DUT platform

*   Modular chassis with at least two linecards and at least two forwarding
    integrated circuits per linecard, physical or emulated.
