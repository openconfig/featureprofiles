Skip to content
Search CLs
Search CLs

Automated readability review (groupagent-readability) is rolling out across google3. Learn more at go/readability-agent.
CL 1045811067
by
szarecki
 
Pending
third_party/openconfig/featureprofiles/feature/interface/otg_tests/telemetry_kp4_fec_uncorrectable_blocks_test/README.md
Diff view:
Ignore:

File 2 of 3
/dev/null
Snapshot #2 - Dec 16, 8:16 PMtext
# gNMI-1.31: Telemetry: Host/ASIC KP4 FEC Uncorrectable Blocks
## Summary
This test validates support for the OpenConfig Ethernet **host/ASIC-side** KP4
(RS544) Forward Error Correction (FEC) uncorrectable block counter:
*   `/interfaces/interface/ethernet/state/counters/fec-uncorrectable-blocks`
This counter explicitly observes KP4 FEC decoding performed on the **DUT
ASIC/host**, **not** on the optical transceiver. Interfaces where FEC is
terminated inside the transceiver (such as coherent ZR/ZR+ optics, or modules
like `ETH_100GBASE_DR` and `ETH_100GBASE_FR` that terminate FEC on the
transceiver and connect to the ASIC over 4x25G NRZ SerDes) are out of scope.
In `openconfig-if-ethernet.yang`, this leaf is a `yang:counter64` representing
the number of FEC blocks/codewords that could not be corrected by the FEC
decoder—specifically IEEE 802.3 Clause 119.3.3 (`FEC_uncorrected_cw_counter`),
and IEEE 802.3df Clause 172.3.3 for 800GE interfaces.
The test verifies:
1.  Presence and `yang:counter64` encoding of `fec-uncorrectable-blocks` on a
    qualifying PAM4 (non-ZR/ZR+, non-NRZ) Ethernet interface operating with its
    default (unconfigured) host/ASIC KP4/RS544 FEC mode.
2.  Support for gNMI `SAMPLE` subscriptions at a 30-second interval.
3.  Stable (equal, non-increasing) counter values across 3 consecutive samples
    on a clean, operationally `UP` link.
4.  Monotonicity and post-recovery stability of the counter across an OTG-side
    link flap (`DOWN` to `UP`), with 3 consecutive 30-second samples collected
    after `oper-status` returns to `UP`.
No IP addressing, subinterfaces, or Layer 3 traffic are used in this test.
### Limitation on Error Insertion and Hardware Dependency
Neither OpenConfig nor the Open Traffic Generator (OTG / `gosnappi`) API
currently provides a standard, vendor-neutral mechanism to inject PCS/RS-FEC
codeword or symbol errors into a live Ethernet link:
*   OpenConfig defines no RPC or configuration leaf to trigger FEC error
    injection.
*   The OTG API exposes Layer 1 link-state control (`UP`/`DOWN`) and port
    reboot, but no PCS, BER, symbol-error, or FEC codeword error-injection
    fields.
*   Vendor-specific ATE APIs (such as legacy IxNetwork APIs) are excluded to
    keep this test portable and vendor-neutral.
Because no portable error-injection API is available, an OTG-side link flap is
used as the physical-layer perturbation. Whether `fec-uncorrectable-blocks`
strictly increments during a clean link flap is hardware-dependent and varies by
DUT ASIC, PHY, SerDes, and optical transceiver implementation:
*   On some optics and ASICs, loss of signal (LOS) triggers immediate receiver
    squelching before corrupted symbols reach the RS-FEC decoder, so the
    uncorrectable codeword counter remains unchanged.
*   On other hardware combinations, uncorrectable codewords may be counted
    during link loss or re-lock transitions, causing the counter to increment.
Accordingly, this test enforces monotonic non-decreasing behavior and
post-recovery stability across the flap rather than requiring a strict counter
increment.
## Testbed type
*   [`topologies/atedut_2.testbed`](https://github.com/openconfig/featureprofiles/blob/main/topologies/atedut_2.testbed)
    (`TESTBED_DUT_ATE_2LINKS`)
```text
+-----+               +-----+
|     | port1   port1 |     |
| DUT +---------------+ ATE |
|     |               |     |
+-----+               +-----+
```
A single link (`dut:port1` to `ate:port1`) is exercised; `dut:port2` and
`ate:port2` are unused. The ATE/OTG port is actively driven for link-state flap
control (`DOWN` to `UP`).
### Link, Speed, and PMD Requirements
A single qualifying port speed is used per test run, with KP4 (RS544) FEC
terminated and observed on the **ASIC/host** (not on the optical transceiver):
*   **Supported speeds**: 400GE, 800GE, or PAM4 100GE breakout (using 50 Gbps
    PAM4 SerDes). Legacy 4x25G NRZ 100GE links are **not** in scope.
*   **Allowed non-ZR/ZR+ PAM4 PMDs** (examples from
    `openconfig-transport-types.yang`): `ETH_400GBASE_DR4`,
    `ETH_400GBASE_FR4`, `ETH_400GBASE_LR4`, `ETH_400GBASE_LR8`,
    `ETH_400GMSA_PSM4`, `ETH_800GBASE_DR8`, `ETH_800GBASE_2XDR4`,
    `ETH_800GBASE_2XFR4`, `ETH_800GBASE_2XLR4`, `ETH_800GBASE_2XPLR4`.
*   **Disallowed PMDs**: `ETH_400GBASE_ZR`, `ETH_800GBASE_ZR`, any ZR+ coherent
    optics, and NRZ-host-SerDes PMDs including `ETH_100GBASE_DR`,
    `ETH_100GBASE_FR` (which implement FEC on the transceiver and use 4x25G NRZ
    SerDes connecting to the ASIC), `100GBASE-LR4`, `100GBASE-SR4`,
    `100GBASE-CWDM4`, and `100GBASE-PSM4`.
*   **Disallowed FEC modes (NRZ)**: `FEC_FC` (IEEE 802.3 Clause 74) and
    `FEC_RS528` (IEEE 802.3 Clause 91).
## Procedure
### Test environment setup
1.  Select `dut:port1` connected to `ate:port1` meeting the PAM4, non-ZR/ZR+,
    non-NRZ speed and PMD requirements above.
2.  Configure the DUT interface minimally via `gNMI.Set` (`UPDATE` or
    `REPLACE`):
    *   Set `/interfaces/interface/config/type` to
        `iana-if-type:ethernetCsmacd` (mandatory on some implementations when
        updating interface config).
    *   Set `/interfaces/interface/config/description` to a test description
        (for example,
        `"Host/ASIC KP4 FEC uncorrectable blocks telemetry test"`).
    *   Set `/interfaces/interface/config/enabled` to `true`.
    *   Leave `/interfaces/interface/ethernet/config/fec-mode` **unconfigured**
        so the DUT uses its default FEC mode.
    *   Do **not** configure subinterfaces, IPv4/IPv6 addresses, or Layer 3
        traffic flows.
3.  Verify link and FEC preconditions before starting telemetry validation:
    *   Confirm `/interfaces/interface/state/oper-status` on `dut:port1` is
        `UP`.
    *   When supported by the DUT, read
        `/interfaces/interface/ethernet/state/fec-mode` on `dut:port1` via
        `gNMI.Get` and verify it reports an active PAM4 RS544 (KP4) FEC mode:
        one of `FEC_RS544`, `FEC_RS544_LOW_LATENCY`, `FEC_RS544_2X_INTERLEAVE`,
        `FEC_RS544_2X_INTERLEAVE_CL172`, or `FEC_RS544_2X_INTERLEAVE_ETC`. Fail
        if it reports `FEC_DISABLED`, `FEC_FC`, or `FEC_RS528`. If this leaf is
        not reported by the DUT, log a message and continue.
    *   When transceiver telemetry is supported, read
        `/components/component/transceiver/state/ethernet-pmd` for the
        transceiver associated with `dut:port1` and verify it is not
        `ETH_400GBASE_ZR`, `ETH_800GBASE_ZR`, ZR+, or an NRZ PMD
        (`ETH_100GBASE_DR`, `ETH_100GBASE_FR`, `100GBASE-LR4`, `100GBASE-SR4`,
        `100GBASE-CWDM4`, `100GBASE-PSM4`; note that `ETH_100GBASE_DR` and
        `ETH_100GBASE_FR` implement FEC on the transceiver and use 4x25G NRZ on
        the SerDes connecting to the ASIC).
### gNMI-1.31.1 - Clean Link SAMPLE Telemetry Stability
This subtest verifies that `fec-uncorrectable-blocks` is present, streams on a
30-second `SAMPLE` subscription, and remains stable on a clean, error-free link.
1.  Confirm `/interfaces/interface/state/oper-status` on `dut:port1` is `UP`.
2.  Start a gNMI `Subscribe` (`STREAM`, `SAMPLE` mode, `sample_interval` =
    `30s`) for
    `/interfaces/interface/ethernet/state/counters/fec-uncorrectable-blocks` on
    `dut:port1`.
3.  Wait for 3 consecutive sample reports (`r1`, `r2`, `r3`, approximately 90
    seconds total) while `dut:port1` remains operationally `UP`.
4.  **Pass/Fail criteria**:
    *   **Pass**:
        *   The `fec-uncorrectable-blocks` leaf is present and encoded as
            `uint64` (`yang:counter64`).
        *   All 3 reports are received at approximately the configured 30-second
            sample interval.
        *   All 3 reports have equal values (`r1 == r2 == r3`), confirming the
            counter does not increment on a clean, stable link.
        *   Record this value as `baseline_uncorrectable_blocks`.
    *   **Fail**:
        *   The leaf is missing, not encoded as `uint64`, fewer than 3 sample
            reports arrive within the expected window, or the counter value
            changes across `r1`, `r2`, and `r3` on a clean link.
### gNMI-1.31.2 - OTG-Side Link Flap and Post-Recovery Counter Behavior
This subtest perturbs the link from the OTG side and verifies that
`fec-uncorrectable-blocks` continues streaming cleanly, never decreases, and
stabilizes after recovery. As documented in the Summary, a clean link flap may
or may not increment the counter depending on DUT ASIC and optic LOS squelch
behavior, because neither OpenConfig nor OTG provides a standard FEC codeword
error-injection API.
1.  Keep the 30-second `SAMPLE` subscription from `gNMI-1.31.1` active (or
    re-establish it before proceeding if the stream was interrupted).
2.  Using OTG link-state control, set `ate:port1` link state to `DOWN`.
    *   Immediately register cleanup to guarantee `ate:port1` is restored to
        `UP` even if subsequent steps fail or abort early.
3.  Wait for DUT `/interfaces/interface/state/oper-status` on `dut:port1` to
    transition to `DOWN`.
4.  Using OTG link-state control, restore `ate:port1` link state to `UP`.
5.  Wait for DUT `/interfaces/interface/state/oper-status` on `dut:port1` to
    return to `UP`.
6.  After `oper-status` returns to `UP`, wait for the next 3 consecutive
    `SAMPLE` reports (`p1`, `p2`, `p3`, approximately 90 seconds total) for
    `/interfaces/interface/ethernet/state/counters/fec-uncorrectable-blocks`.
7.  Log whether any post-flap report strictly exceeded
    `baseline_uncorrectable_blocks` for hardware observability.
8.  **Pass/Fail criteria**:
    *   **Pass**:
        *   All 3 post-flap reports (`p1`, `p2`, `p3`) are present and encoded
            as `uint64` (`yang:counter64`).
        *   Each post-flap report is greater than or equal to the pre-flap
            baseline (`p1 >= baseline_uncorrectable_blocks`,
            `p2 >= baseline_uncorrectable_blocks`,
            `p3 >= baseline_uncorrectable_blocks`), confirming counter
            monotonicity across the link flap. A strictly higher value is
            accepted and expected on hardware that exposes uncorrectable
            codewords during link loss or re-lock, but is not required to pass.
        *   Once `oper-status` is back to `UP`, the 3 post-flap reports have
            equal values (`p1 == p2 == p3`), confirming stability after link
            recovery.
    *   **Fail**:
        *   The leaf is missing, not encoded as `uint64`, fewer than 3 sample
            reports arrive after `oper-status` returns to `UP`, any post-flap
            report is less than `baseline_uncorrectable_blocks`, or the value
            continues changing across `p1`, `p2`, and `p3` after the link is
            stable and `UP`.
#### TODO: Strict FEC Counter Increment Verification
Once the Open Traffic Generator (OTG) API supports portable Layer 1 / RS-FEC
codeword or symbol error injection—or a vendor-neutral optical impairment
methodology is defined for `openconfig/featureprofiles`—extend this test with
a subtest that injects uncorrectable FEC codewords and asserts a strict counter
increment (`post_error > baseline_uncorrectable_blocks`).
### Cleanup
1.  Ensure the OTG port `ate:port1` link state is restored to `UP` (must be
    guarded by deferred cleanup / `t.Cleanup()` in automated test code).
2.  Revert any DUT interface configuration changes made during setup
    (`/interfaces/interface/config/description` and
    `/interfaces/interface/config/enabled`, if changed) so the DUT is returned
    to its baseline operational state.
## Canonical OC
`fec-mode` is intentionally omitted to leave the DUT at its default FEC
configuration. No IP addressing or subinterfaces are configured.
```json
{
  "openconfig-interfaces:interfaces": {
    "interface": [
      {
        "config": {
          "description": "Host/ASIC KP4 FEC uncorrectable blocks telemetry test",
          "enabled": true,
          "name": "port1",
          "type": "iana-if-type:ethernetCsmacd"
        },
        "name": "port1"
      }
    ]
  }
}
```
## OpenConfig Path and RPC Coverage
The following YAML stanza defines the OpenConfig paths and RPCs intended to be
covered by this test.
```yaml
paths:
  /components/component/transceiver/state/ethernet-pmd:
    platform_type: ["TRANSCEIVER"]
  /interfaces/interface/config/description:
  /interfaces/interface/config/enabled:
  /interfaces/interface/config/type:
  /interfaces/interface/ethernet/state/counters/fec-uncorrectable-blocks:
  /interfaces/interface/ethernet/state/fec-mode:
  /interfaces/interface/state/oper-status:
rpcs:
  gnmi:
    gNMI.Get:
    gNMI.Set:
    gNMI.Subscribe:
      mode: sample
      sample_interval: 30s
```
## Required DUT platform
*   FFF - fixed form factor (minimum requirement; may also run on MFF testbeds).
Navigated to file //depot/google3/third_party/openconfig/featureprofiles/feature/interface/otg_tests/telemetry_kp4_fec_uncorrectable_blocks_test/README.md
