### **1. General Coding & Contribution Guidelines**

**Source:** `CONTRIBUTING.md`

*   **License Requirement:** All code must be Apache 2.0 licensed, and authors
    must sign the Google CLA.
*   **Go Code Style:**

    *   Follow
        [Go Code Review Comments](https://github.com/golang/go/wiki/CodeReviewComments),
        [Effective Go](https://go.dev/doc/effective_go), and
        [Google Go Style Guide](https://google.github.io/styleguide/go/) for
        writing readable Go code with a consistent look and feel.

    *   Tests should follow
        [Testing on the Toilet](https://testing.googleblog.com/) best practices.

    *   Use
        [Table Driven Tests](https://github.com/golang/go/wiki/TableDrivenTests),
        but **do not** run test cases in parallel.

*   **Directory Structure:**

    *   Directory names must **not** contain hyphens (`-`).
    *   Tests must be nested under `tests/` or `otg_tests/` directories.
    *   Organization format:
        `feature/<featurename>/[<sub-feature>/]<tests|otg_tests|kne_tests>/<test_name>/<test_name>.go`.
    *   Adding sub-feature folders is preferred over creating new feature
        folders.  Before adding a new feature folder, scan the existing
        folders for a suitable match
    *   If a new top level feature is introduced, `.github/CODEOWNERS`
        must also be updated to specify who the owners of the feature
        will be.

*   **Code Should Follow The Test README:**

    *   The test `README.md` should be structured following the
        [test plan template]([url]\(https://github.com/openconfig/featureprofiles/blob/main/doc/test-requirements-template.md\)).

    *   Each step in the test plan README should correspond to a comment or
        `t.Log`in the code. Steps not covered by code should have a TODO comment
        in the test code.

    *   In the PR, please mention any corrections made to the test README for
        errors that were discovered when implementing the code.

*   **File Types:**

    *   Source code, text-formatted protos, and device configs must **not** be
        executable.
    *   Only scripts (Shell, Python, Perl) may be executable.

*   **Test Code Structure:**

    *   Test code must follow the steps documented in the test `README.md`.
    *   Environment setup code should be placed in a function named
        setupEnvironment and called from TestMain
    *   Use `t.Run` for subtests so output clearly reflects passed/failed steps.
    *   **Banning Legacy ATE / IxNetwork APIs (CRITICAL / HIGH PRIORITY):**
        *   **Anti-pattern:** Using the deprecated Ondatra legacy ATE / IxNetwork API (`ate.Topology()`, `ate.Traffic()`, `ate.Actions()`, `ondatra.New*Header`, `DialIxNetwork`, `github.com/openconfig/ondatra/ixnet` or `github.com/openconfig/ondatra/binding/ixweb` imports) or adding/modifying tests under `ate_tests/` directories. Legacy ATE / IxNetwork APIs are strictly banned in all tests and `internal/` helpers.
        *   **Correction:** Use the Open Traffic Generator (OTG) API (`ate.OTG()` and `github.com/open-traffic-generator/snappi/gosnappi`) under `otg_tests/` (or `tests/` for non-traffic tests).
        *   **BAD (Do not do this):**
            ```go
            topo := ate.Topology().New()
            topo.AddInterface("port1").WithPort(ate.Port(t, "port1"))
            topo.Push(t).StartProtocols(t)
            flow := ate.Traffic().NewFlow("f1").WithHeaders(ondatra.NewEthernetHeader(), ondatra.NewIPv4Header())
            ate.Traffic().Start(t, flow)
            ```
        *   **GOOD (Do this instead):**
            ```go
            cfg := gosnappi.NewConfig()
            cfg.Ports().Add().SetName("port1")
            flow := cfg.Flows().Add().SetName("f1")
            flow.TxRx().Port().SetTxName("port1")
            flow.Packet().Add().Ethernet()
            flow.Packet().Add().Ipv4()
            ate.OTG().PushConfig(t, cfg)
            ate.OTG().StartProtocols(t)
            otgutils.WaitForARP(t, ate.OTG(), cfg, "IPv4")
            ate.OTG().StartTraffic(t)
            ```
    *   **Eliminating Polling Loops and Static Sleeps (CRITICAL / HIGH PRIORITY):**
        *   **Anti-pattern:** Relying on static `time.Sleep` calls, or building custom `for` loops that poll telemetry state with `time.Sleep(pollInterval)`.
        *   **Correction:** The use of `gnmi.Watch` with `.Await(t)` is mandatory to detect desired states in real-time. Custom polling loops are banned.
        *   **BAD (Do not do this):**
            ```go
            for {
                val := gnmi.Get(t, dut, path)
                if val == expected { break }
                time.Sleep(2 * time.Second)
            }
            ```
        *   **GOOD (Do this instead):**
            ```go
            gnmi.Watch(t, dut, path, timeout, func(val *ygnmi.Value[Type]) bool {
                v, present := val.Val()
                return present && v == expected
            }).Await(t)
            ```
    *   **Querying Counters:** Always use a `gnmi.Watch` loop to wait for a specific counter value to be reached before querying it.
    *   All variables used as denominators in arithmetic operations (especially dynamic metric counters like `txPackets`) must be explicitly checked against zero before division to prevent runtime panics.
    *   **OTG Start Protocols:** Prior to invoking OTG start protocols, explicitly call `WaitForARP` function to maintain test stability.
      
        *   **OTG traffic neighbor resolution:** For tests that configure and
                start OTG (traffic generator) protocols and traffic, ensure neighbor
                resolution (ARP for IPv4 or ND for IPv6) has completed before
                starting traffic. Specifically:

                - After `StartProtocols(t)` and before `StartTraffic(t)`, call the
                    appropriate helper: `otgutils.WaitForARP(t, otg, config, "IPv4")`
                    or `otgutils.WaitForARP(t, otg, config, "IPv6")` depending on the
                    address family used by the flows.
                - If a helper function calls `StartTraffic()`, the caller must ensure
                    the matching `WaitForARP(...)` has already completed; do not rely on
                    `StartTraffic()` to implicitly resolve neighbors.
                - For dual-stack tests that send both IPv4 and IPv6 traffic, wait for
                    both families before starting traffic.

                This prevents initial packets from being dropped due to unresolved
                neighbor entries and makes traffic validation deterministic.

    *   **OTG Flow Entropy for Load-Balancing Tests (ECMP / WCMP / LAG) (CRITICAL / HIGH PRIORITY):**
        *   **Anti-pattern:** Asserting ECMP, WCMP, or LAG traffic load-balancing ratios (for example, 40%–60% split or weighted next-hop tolerances) using low-entropy or lockstep OTG traffic flows. Because hardware forwarding cores and ingress ports use different hash seeds and polynomials, low-entropy or lockstep flows can pass on one ingress port / ASIC core while severely skewing on another, causing port-dependent failures that escape single-run sanity checks. Common forms include:
            - Using a single fixed source/destination IP pair or only a small number of distinct 5-tuples (for example, 1–2 destination IPs and ~100 packets).
            - Incrementing L4 `SrcPort` and `DstPort` (or L3 and L4 fields) in lockstep with identical `SetStep(1)` and equal or non-coprime `SetCount` values (for example, `SrcPort` `10000..10099` and `DstPort` `20000..20099` with `SetStep(1)` and `SetCount(100)`, or overlapping `SrcPort`/`DstPort` or `SrcIP`/`DstIP` ranges where `src == dst` cancels out under symmetric XOR hashing). When counts share a common factor (such as 2 destination IPs with port count 100), fields lock together by parity and produce far fewer distinct 5-tuples than expected.
            - Using wall-clock-seeded RNG (`time.Now().UnixNano()`) for `SetValues(...)` lists (non-reproducible across runs), or relying solely on IPv6 `FlowLabel` without L3/L4 5-tuple entropy (not all ATEs support IPv6 flow labels).
        *   **Correction:** For any flow used to assert ECMP, WCMP, or LAG load distribution, generate high, deterministic 5-tuple entropy across thousands of distinct flows and transmit enough packets during the measurement window so sampling variance is well below the balance tolerance (at least 1,000 packets per smallest expected egress bucket — typically >= 10,000 packets per flow for ±2%–5% hardware ECMP/WCMP checks; on KNE/vDUTs, moderate PPS or use `deviations.WeightedEcmpFixedPacketVerification(dut)` where required to avoid software CPU drops):
            - **Break lockstep coupling with pairwise-coprime counts and distinct coprime steps (no `uint16` overflow):** Prefer a UDP header by default (default `gosnappi` `Tcp()` leaves all TCP flags `0`, which strict stateless ACLs/CoPP filters can drop; if TCP is required by the test plan, set valid TCP flags). Use pairwise-coprime `SetCount` values (primes coprime to each other and to the IP address counts, such as `53` and `59`, or `1009` and `1013` with small coprime steps) and distinct coprime `SetStep` values over disjoint, non-reserved port ranges (for example, `DstPort` in the IANA ephemeral range `49152..65535` and `SrcPort` in `10000..32767`, avoiding BFD `3784`/`3785`/`4784`, VXLAN `4789`, GUE `6080`, MPLS-in-UDP `6635`, GRE-in-UDP `4754`/`4755`, sFlow `6343`, and traceroute `33434..33534`). Always ensure `start + (count - 1) * step <= 65535` so ports never overflow `uint16` or wrap into `0..1023`. Prefer `Increment()` over large `SetValues(...)` lists (and if using deterministic fixed-seed `rand.New(rand.NewSource(seed))` `SetValues` lists of coprime lengths, size them conservatively when configuring multiple concurrent flow groups to stay within ATE hardware value-list memory and per-flow modifier limits).
            - **Vary L3 addresses safely when topology and policy rules allow:** Increment `Src` and/or `Dst` IP addresses with counts coprime to the L4 port counts only within routed/permitted host ranges — excluding network (`.0`), broadcast (`.255`), DUT local interface IPs, uRPF-disallowed ranges, IPv6 subnet-router anycast (`::0`), and addresses outside ACL/PBF/VRF-selection/route match filters — and keep `Src`/`Dst` ranges disjoint. For IPv6, match `SetStep` to host (`::1`) vs. prefix granularity as required. When topology, uRPF, `/30`/`/31` links, or `/32`/`/128` host routes pin L3 addresses, high non-lockstep L4 entropy alone is sufficient.
            - **Encapsulated traffic (IP-in-IP, GRE, MPLS-in-UDP, GUE, VXLAN, MPLS):** Never vary protocol-demux outer UDP `DstPort` (for example, GUE `6080`, MPLS-in-UDP `6635`, VXLAN `4789`, GRE-in-UDP `4754`), as doing so breaks decapsulation/matching across vendors. Apply entropy to the fields the DUT actually hashes on: outer UDP `SrcPort` and/or outer IPs for transit UDP-encapsulated tunnels (or MPLS labels / Entropy Label within ASIC parse depth for transit MPLS), and the inner 5-tuple for decapsulated or inner-hash-enabled paths.
            - **IPv6 `FlowLabel` portability:** Always include L3/L4 5-tuple entropy on IPv6 flows; if additionally varying `FlowLabel`, guard it with `!deviations.ATEIPv6FlowLabelUnsupported(ate)`.
            - **Scope:** Do not flag:
                - Single-flow tests or negative tests that intentionally send zero-entropy traffic (for example, ordered single-flow delivery or verifying no hashing without entropy).
                - Per-field hash verification tests that intentionally vary only one field at a time to test that field in isolation (for example, IPv6 `FlowLabel`-only or `SrcIP`-only hashing subtests).
                - Protocol-constrained tests whose README mandates pure L2, ICMP, raw IP-in-IP, GRE without L4, or MPLS-only payloads where UDP/TCP headers cannot be injected.
                - Deterministic replay or hash-polarization tests that intentionally replay a fixed flow set across hash-seed perturbations.
        *   **BAD (Do not do this):**
            ```go
            // Only 2 destination IPs + lockstep +1 UDP ports (count 100 is divisible by 2):
            // emits only 100 distinct 5-tuples with even/odd ports pinned to each dst IP,
            // which can polarize on specific ASIC hash seeds/cores.
            ip4 := flow.Packet().Add().Ipv4()
            ip4.Src().SetValue("198.51.100.2")
            ip4.Dst().SetValues([]string{"203.0.113.1", "203.0.113.2"})
            udp := flow.Packet().Add().Udp()
            udp.SrcPort().Increment().SetStart(10000).SetStep(1).SetCount(100)
            udp.DstPort().Increment().SetStart(20000).SetStep(1).SetCount(100)
            ```
        *   **GOOD (Do this instead):**
            ```go
            // Pairwise-coprime counts (253, 2, 53, 59) and distinct coprime port steps
            // (257, 271) over disjoint, non-reserved port ranges (10000..23364 and
            // 49152..64870, both <= 65535) break lockstep correlation, vary both port
            // octets, and use Increment() to stay within ATE value-list memory limits.
            ip4 := flow.Packet().Add().Ipv4()
            // Vary Src only when routed/permitted by uRPF and ACL/PBF; use SetValue on /30 or /31 links.
            ip4.Src().Increment().SetStart("198.51.100.2").SetStep("0.0.0.1").SetCount(253)
            ip4.Dst().Increment().SetStart("203.0.113.1").SetStep("0.0.0.1").SetCount(2)
            udp := flow.Packet().Add().Udp()
            udp.SrcPort().Increment().SetStart(10000).SetStep(257).SetCount(53)
            udp.DstPort().Increment().SetStart(49152).SetStep(271).SetCount(59)
            ```

*   **Handling Stale Process PID Telemetry Post-Reset:**
    *   **Anti-pattern:** Querying a process PID from telemetry and immediately attempting to kill or restart it without retrying on failure. Telemetry may briefly report a stale PID right after a device startup or reset, leading to intermittent failures.
    *   **Correction:** Implement a retry loop with a backoff when attempting to kill or restart a process based on telemetry-derived PIDs, allowing the telemetry state to refresh.
    *   **BAD (Do not do this):**
        ```go
        pid := system.FindProcessIDByName(t, dut, "SandL3Unicast")
        _, err := dut.RawAPIs().GNOI(t).System().KillProcess(ctx, &spb.KillProcessRequest{Pid: uint32(pid)})
        if err != nil {
            t.Fatalf("Failed to restart process: %v", err)
        }
        ```
        **GOOD (Do this instead):**
        ```go
        for attempt := 1; attempt <= maxAttempts; attempt++ {
            pid := system.FindProcessIDByName(t, dut, "SandL3Unicast")
            _, err := dut.RawAPIs().GNOI(t).System().KillProcess(ctx, &spb.KillProcessRequest{Pid: uint32(pid)})
            if err == nil {
                return
            }
            time.Sleep(retryBackoff)
        }
        ```

*   **BGP Session State Verification:**
    *   **Anti-pattern:** Watching only for `oc.Bgp_Neighbor_SessionState_ACTIVE` when verifying that a BGP session has left the `ESTABLISHED` state (e.g., during graceful restart or teardown), which can cause timeouts on platforms that transition to `IDLE` or `CONNECT` instead.
    *   **Correction:** Watch for a combination of `ACTIVE`, `CONNECT`, and `IDLE` states to ensure the session state transition is reliably detected across all vendors.
    *   **BAD (Do not do this):**
        ```go
        gnmi.Watch(t, dut, nbrPath.SessionState().State(), 2*time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
            currState, ok := val.Val()
            return ok && currState == oc.Bgp_Neighbor_SessionState_ACTIVE
        }).Await(t)
        ```
    *   **GOOD (Do this instead):**
        ```go
        gnmi.Watch(t, dut, nbrPath.SessionState().State(), 2*time.Minute, func(val *ygnmi.Value[oc.E_Bgp_Neighbor_SessionState]) bool {
            currState, ok := val.Val()
            return ok && (currState == oc.Bgp_Neighbor_SessionState_ACTIVE ||
                currState == oc.Bgp_Neighbor_SessionState_CONNECT ||
                currState == oc.Bgp_Neighbor_SessionState_IDLE)
        }).Await(t)
        ```

*   **Enums:**

    *   Do not use numerical enum values (e.g., `6`). Use the ygot-generated
        constants (e.g., `telemetry.PacketMatchTypes_IP_PROTOCOL_IP_TCP`).

*   **Network Assignments:**

    *   **IPv4:** Use RFC 5737 blocks (`192.0.2.0/24`, `198.51.100.0/24`,
        `203.0.113.0/24`) or `100.64.0.0/10`, `198.18.0.0/15`.
    *   **IPv6:** Use RFC 3849 (`2001:DB8::/32`), sub-divided for control/data
        planes.
    *   **ASNs:** Use RFC 5398 (`64496-64511` or `65536-65551`).
    *   **Do not use:** `1.1.1.1`, `8.8.8.8`, or common local private ranges
        like `192.168.0.0/16`.

*   **Configuration & Cleanup**
    *   **Mandatory State Reversion:** Tests must always leave the system in the exact original state it was in prior to the test execution, regardless of whether the test passes or fails. This requirement applies to both standard gNMI `Set` configurations and raw/native CLI commands (e.g., using `helpers.GnmiCLIConfig`). The PR MUST include corresponding cleanup operations to revert any changes made during the test.
    *   **OTG Interface State Reversion:**
        - **Anti-pattern:** Modifying Open Traffic Generator (OTG) port link states (e.g., setting link state to DOWN) without a deferred cleanup. If the test fails or times out mid-run prior to sequential restoration, the OTG port is left disabled, potentially breaking subsequent tests.
        - **Correction:** OTG interfaces MUST be explicitly guaranteed to be brought back UP via deferred cleanup functions immediately after modifying them. 
        - **BAD (Do not do this):**

        ```go
        portAction := gosnappi.NewControlState()
        portAction.Port().Link().SetPortNames([]string{atePort.ID()}).SetState(gosnappi.StatePortLinkState.DOWN)
        ate.OTG().SetControlState(t, portAction)
        
        // ... mid-run test execution that might panic or fail ...
        
        // If a failure occurs above, this code is never reached and the port remains DOWN.
        portAction.Port().Link().SetState(gosnappi.StatePortLinkState.UP)
        ate.OTG().SetControlState(t, portAction)
        ```
        - **GOOD (Do this instead):**

        ```go
        portAction := gosnappi.NewControlState()
        portAction.Port().Link().SetPortNames([]string{atePort.ID()}).SetState(gosnappi.StatePortLinkState.DOWN)
        ate.OTG().SetControlState(t, portAction)
        
        // Immediately defer the restoration to UP
        defer func() {
            restoreAction := gosnappi.NewControlState()
            restoreAction.Port().Link().SetPortNames([]string{atePort.ID()}).SetState(gosnappi.StatePortLinkState.UP)
            ate.OTG().SetControlState(t, restoreAction)
        }()
        ```
    *   **OTG Port Capture Cleanup:**
        - **Anti-pattern:** Starting an Open Traffic Generator (OTG) port packet
          capture (`gosnappi.StatePortCaptureState.START` or
          `otgutils.StartCapture`) without stopping it, or stopping it
          sequentially without a `defer` / `t.Cleanup()`. If the test omits
          stopping capture or fails/aborts mid-run (e.g., via `t.Fatalf`) prior
          to sequential cleanup, the capture session remains active on the
          ATE/Ixia port, exhausting hardware capture slot limits across subtests
          or subsequent tests.
        - **Correction:** Use the centralized helpers
          `cs := otgutils.StartCapture(t, ate.OTG())` (which automatically
          registers a `t.Cleanup()` fallback) and idempotent
          `otgutils.StopCapture(t, ate.OTG(), cs)` (or
          `packetvalidationhelpers.StartCapture` /
          `packetvalidationhelpers.StopCapture` when using `CaptureConfig`).
          Whenever an OTG port capture is started, register
          `defer otgutils.StopCapture(t, ate.OTG(), cs)` immediately after
          starting capture (unless inside a `for` loop without `t.Run`, where
          `defer` would accumulate across iterations and
          `otgutils.StartCapture`'s `t.Cleanup()` plus explicit per-iteration
          `otgutils.StopCapture(t, ate.OTG(), cs)` should be used instead), in
          addition to calling `otgutils.StopCapture(t, ate.OTG(), cs)` before
          reading `.pcap` bytes with `GetCapture`.
        - **BAD (Do not do this):**

        ```go
        cs := gosnappi.NewControlState()
        cs.Port().Capture().SetPortNames([]string{atePort.ID()}).SetState(gosnappi.StatePortCaptureState.START)
        ate.OTG().SetControlState(t, cs)

        ate.OTG().StartTraffic(t)
        // ... wait for traffic/protocol packets ...
        ate.OTG().StopTraffic(t)

        // Missing capture STOP entirely, or calling STOP sequentially without defer
        // where an earlier t.Fatalf would leave the capture session open.
        bytes := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(atePort.ID()))
        ```
        - **GOOD (Do this instead):**

        ```go
        cs := otgutils.StartCapture(t, ate.OTG())
        defer otgutils.StopCapture(t, ate.OTG(), cs)

        ate.OTG().StartTraffic(t)
        // ... wait for traffic/protocol packets ...
        ate.OTG().StopTraffic(t)

        // Explicitly stop capture before downloading pcap bytes if read in the same function,
        // while the defer above guarantees cleanup if any step fails early.
        otgutils.StopCapture(t, ate.OTG(), cs)
        bytes := ate.OTG().GetCapture(t, gosnappi.NewCaptureRequest().SetPortName(atePort.ID()))
        ```
    *   **OTG PCAP Packet Validation:**
        - **Anti-pattern:** Validating an OTG port capture by inspecting only
          the first packet (`packet := <-packetSource.Packets()`), or calling
          `t.Fatalf` on the first packet that does not match the expected
          shape. Port captures are unfiltered, so periodic DUT control-plane
          frames (LLDP, ARP, IPv6 Neighbor Discovery, LACP, routing protocol
          hellos) routinely arrive between `StartCapture` and the first data
          packet. This causes intermittent failures even when OTG flow
          counters report 0% loss. A related anti-pattern is adding the
          capture configuration (for example, `enableCapture(t, config, ...)`
          or `config.Captures().Add()`) *after* `otgConfig.PushConfig(t,
          config)`. The capture is then not part of the pushed configuration,
          and behavior differs from sibling subtests in the same file.
        - **Correction:** Add the capture configuration to the OTG config
          *before* `PushConfig`. When parsing the PCAP, iterate over all
          packets (`for packet := range packetSource.Packets()`). Skip
          packets that do not belong to the flow under test, matching on
          flow-identifying fields such as destination IP, protocol, or
          label. Assert on the matched packets, and call `t.Fatalf` after the
          loop if no matching packet was found. Fail immediately only on
          positive evidence of a defect, for example a GRE layer still
          present after decapsulation.
        - **BAD (Do not do this):**

        ```go
        otgConfig.PushConfig(t, config)
        enableCapture(t, config, "port2") // Too late: not part of the pushed config.
        // ...
        packet := <-packetSource.Packets() // May be an LLDP/ARP/ND frame.
        if ipv6 := packet.Layer(layers.LayerTypeIPv6); ipv6 == nil {
            t.Fatalf("Decapsulated IPv6 traffic is not received")
        }
        ```
        - **GOOD (Do this instead):**

        ```go
        enableCapture(t, config, "port2")
        otgConfig.PushConfig(t, config)
        // ...
        for packet := range packetSource.Packets() {
            ipv6, ok := packet.Layer(layers.LayerTypeIPv6).(*layers.IPv6)
            if !ok || ipv6.DstIP.String() != wantDstIP {
                continue // Control-plane or unrelated packet.
            }
            if packet.Layer(layers.LayerTypeGRE) != nil {
                t.Fatalf("GRE header still present after decapsulation")
            }
            // ... validate TTL / traffic class / DSCP on the matched packet ...
            return
        }
        t.Fatalf("No decapsulated IPv6 packet with dst %s found in capture", wantDstIP)
        ```
    *   **SSH and AAA State:** Pay special attention to AAA and SSH configurations. If a test modifies SSH authentication (e.g., `management ssh authentication protocol password`), the cleanup routine MUST explicitly negate that specific command (e.g., `management ssh \n no authentication protocol`) rather than relying on generic default commands that might wipe baseline lab configurations.
    *   **Ephemeral Daemon State Cleanup (CRITICAL / HIGH PRIORITY):**
        - **Anti-pattern:** Reverting only OpenConfig/gNMI config leaves (or omitting teardown of gRPC/P4RT/gRIBI/gNSI sessions) when a test creates ephemeral, in-memory, or out-of-band runtime state in device daemons. Under central reservation, DUTs are reused across tests without restarting these daemons, so stale election IDs, active streams/sessions, programmed entries, or security state leak into subsequent tests.
        - **Ephemeral Daemons & Runtime State Requiring Cleanup:** Reviewers MUST flag tests that interact with any of the following daemons/services without tearing down sessions and resetting runtime state in `t.Cleanup()`:
            - **P4RT (`gnoi.P4RT` — e.g., `P4Runtime`, `p4-switch`, `emsd`, `sr_grpc_server`):** Holds `highest_election_id`, open `StreamChannel` arbitration sessions, forwarding pipeline config, and table entries that persist even after deleting `/components/component/integrated-circuit/config/node-id`.
            - **gRIBI (`gnoi.GRIBI` — e.g., `Gribi` / `GribiRoute`, `rpd`, `emsd`, `sr_grpc_server`):** Holds active client sessions, `highest_election_id`, and programmed AFT/RIB entries.
            - **gNSI (`certz`, `authz`, `credentialz`, `acctz`):** Holds out-of-band TLS certificates, trust bundles, gRPC authorization policies, and credentials outside OpenConfig config containers.
            - **Routing, Forwarding, System & Container Daemons (`gnoi.ROUTING`, `gnoi.ISIS`, `gnoi.GNPSI`, `gnoi.OCAGENT`, `SandL3Unicast`, `containerz`):** Hold dynamic protocol/gNPSI sessions, non-config runtime forwarding state, deployed containers, or temporary files on the device.
        - **Correction:** Register teardown in `t.Cleanup()` in LIFO order so clients/streams and dynamic entries are cleaned up first, config leaves second, and standalone daemon resets last where required. For P4RT tests, call `p4rtutils.RegisterNodeIDCleanup(t, dut, p4rtNode)` before pushing `/components/component/integrated-circuit/config/node-id` and `p4rtutils.RegisterClientCleanup(t, client, streamName)` right after `P4rtClientSet`; for gRIBI tests, flush programmed entries (`gribi.FlushAll` / `client.FlushAll(t)`) and close client sessions (`client.Close(t)`) in `t.Cleanup()`.
        - **BAD (Do not do this):**
            ```go
            gnmi.Replace(t, dut, gnmi.OC().Component(p4rtNode).Config(), &oc.Component{
                Name:              ygot.String(p4rtNode),
                IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(deviceID)},
            })
            c := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
            if err := c.P4rtClientSet(dut.RawAPIs().P4RT(t)); err != nil {
                t.Fatalf("Could not initialize p4rt client: %v", err)
            }
            // Missing RegisterNodeIDCleanup, RegisterClientCleanup, and ResetP4RTState.
            ```
        - **GOOD (Do this instead):**
            ```go
            p4rtutils.RegisterNodeIDCleanup(t, dut, p4rtNode)
            gnmi.Replace(t, dut, gnmi.OC().Component(p4rtNode).Config(), &oc.Component{
                Name:              ygot.String(p4rtNode),
                IntegratedCircuit: &oc.Component_IntegratedCircuit{NodeId: ygot.Uint64(deviceID)},
            })
            c := p4rt_client.NewP4RTClient(&p4rt_client.P4RTClientParameters{})
            if err := c.P4rtClientSet(dut.RawAPIs().P4RT(t)); err != nil {
                t.Fatalf("Could not initialize p4rt client: %v", err)
            }
            p4rtutils.RegisterClientCleanup(t, c, streamName)
            ```
    *   **Use `t.Cleanup()`:** All cleanup operations, whether for gNMI configurations or raw CLI commands, must be registered using `t.Cleanup()` to guarantee they are executed even if the test fails or panics early.
    *   **README Cleanup Specification:** All test plan `README.md` files must explicitly include a cleanup/teardown step (or `### Cleanup` section) specifying that any state or configuration modified during the test (e.g., disabled interfaces, drained links, altered protocol states) is reverted and the DUT is restored to its baseline operational state upon test completion. Reviewers must flag `README.md` test plans that leave interfaces or protocols in a degraded/disabled state without an explicit cleanup step.
    
*   **Bug references:**

    * References to bugs may be made using deviations.  Accessible URL format should be used, such as https://issuetracker.google.com/xxxx format links in the internal/deviations/deviations.textproto file.
    * TODO items in a README may be documented.  It is preferred to reference to GitHub repositories or other publicly accessible URLs.  Bug tracking URLs may be used as a last resort.
    * Internal project tracking bugs should not be referenced in README or test code.

### **2. README Guidelines**
**Source:** `doc/test-requirements-template.md`

    *   The test `README.md` should be structured following the
        [test plan template]([url]\(https://github.com/openconfig/featureprofiles/blob/main/doc/test-requirements-template.md\)).

    *   READMEs should include the following verification patterns:
    1. Routing, control plane programming and resilience.  For example, tests should not only verify that control plane state can be established, but also that it survives changes such as links going down, adjacencies change, rapid addition and removal of entries.  
    2. Operations & State Changes should be defined in the README.  For example, setting Port and Linecard admin states Up/Down under high traffic load.  Admin down of the individual aggregate interface members.  
    3. High availability should be tested by performing active/standby failover between redundant controller cards if the author deems high availability is in scope.
    4. Minimal scale should be part of all tests.  This involves using two or more of the entities being tested.  (control plane adjacencies, interfaces, traffic flows, configuration values).
    5. Larger scale and performance tests should be dedicated, separate tests as they may take significant resources and time to execute.  Making them separate tests allows them to be scheduled appropriately in constrained test environments.  
    6.  Checking TTL, DSCP, ECN preservation across encapsulation and decapsulation.
    7.  Checking traffic load balancing performance for encapsulated traffic, especially IP-in-IP and MPLSoUDP.
    8. Validation of traffic changes needed for network maintenance.  Control plane changes should be introduced which validate shifting traffic off of links, aggregates using control plane changes.
    9. Telemetry must be validated to confirm counters are streamed at the expected intervals.  Doing a simple one time Get is not sufficient.  Tests using gRIBI should validate device returns complete and accurate routing entries during a gRIBI Get() response and through gNMI AFT reporting, matching the programmed state.
    10. Some tests may include coverage for software stability.  These should trigger and validate that the DUT reconciles its internal state without data plane traffic loss, restores connections, and remains stable during concurrent rotations without core dumps. 
    11. Tests with high scale should validate hardware resource management using the `/components/component/integrated-circuit/utilization/resources` model.
  
    *   Strictly scoped feature tests are permitted, but are not the only tests in scope for the featureprofiles repository.  Multidimensional tests may be created containing a group of features that interact.  For example, QoS, aggregate interfaces, ACLs and policy-forwarding.  Which features are chosen is at the discretion of the test author.  

        
### **3. Deviation Guidelines**

**Source:** `internal/deviations/README.md`

*   **When to use:** Use deviations to allow alternate OC paths or CLI commands
    to achieve the *same* operational intent. Do not use them to skip validation
    or change the intent of the test.
*   **Implementation Steps:**
    1.  Define the deviation in `proto/metadata.proto`.
    2.  Generate Go code using `make proto/metadata_go_proto/metadata.pb.go`.
    3.  Add an accessor function in `internal/deviations/deviations.go`. This
        must accept `*ondatra.DUTDevice`.
    5.  Add a comment to the accessor function containing a URL link to an
        issue tracker which tracks removal of the deviation.  The format should
        be `https://issuetracker.google.com/issues/xxxxx`.  If the issue is not
        tracked at Google, another URL could be used.
    7.  Enable the deviation in the test's `metadata.textproto` file.

*   **Usage in Tests:** Access deviations via `deviations.DeviationName(dut)`.


### **4. Configuration Plugins (`cfgplugins`) Guidelines**

**Source:** `internal/cfgplugins/README.md`

*   **Purpose:** Use `cfgplugins` to generate reusable configuration snippets
    for the DUT.
*   **Implementation:**
    *   Functions should align with the `/feature` folder structure.
    *   Use a struct to pass configuration parameters.
    *   **Function Signature:** Must be `(t *testing.T, dut *ondatra.DUTDevice,
        sb *gnmi.SetBatch, cfg MyConfigStruct) *gnmi.SetBatch`.
*   **Workflow:**
    *   The plugin appends config to the `*gnmi.SetBatch` object.
    *   The **calling test code** is responsible for executing `batch.Set(t,
        dut)` to apply the config.
*   **Deviations:** Deviations that affect configuration generation should be
    implemented *inside* the `cfgplugins` function, not in the test file.

### **5. Performance & Execution Optimizations**

To achieve high-velocity test execution and prevent pipeline bottlenecks, reviewers MUST flag the following performance anti-patterns and suggest the provided alternatives:

*   **Batching gNMI Operations (Avoid "N+1" Queries):**
    *   **Anti-pattern:** Using serial `gnmi.Get` calls inside a loop to query multiple ports or leaves. The "N+1" query pattern is a major contributor to setup and execution slowness.
    *   **Correction:** Use `gnmi.OCBatch()` to aggregate paths and perform a single RPC call. 
    *   *Example Correction:* 
        ```go
        batch := gnmi.OCBatch()
        for _, p := range ports {
            batch.AddPaths(gnmi.OC().Interface(p).OperStatus())
        }
        results := gnmi.Get(t, dut, batch.State())
        ```
*   **Sequential Validations:**
    *   **Anti-pattern:** Verifying hundreds of neighbors or telemetry counters sequentially in a loop, which leads to idle device time.
    *   **Correction:** Use `errgroup.Group` to issue gNMI telemetry requests concurrently. This collapses the total latency from `N×RTT` to `≈1×RTT`.
*   **Setup Redundancy:**
    *   **Anti-pattern:** Performing a full teardown and rebuild for every subtest, especially when significant overlap exists between tests.
    *   **Correction:** Group related functional checks using `t.Run` to reduce redundant environment setup cycles. Use a `SetupDUTOnce()` pattern to check existing configurations and skip expensive `gnmi.Replace` and reboot phases if the DUT is already in the desired state.
*   **Eliminating Static Sleeps (CRITICAL / HIGH PRIORITY):**
    *   **Anti-pattern:** Relying on static `time.Sleep` calls based on legacy assumptions. **This is a critical performance issue that must be avoided and flagged as high priority.**
    *   **Correction:** The use of `gnmi.Watch` is mandatory to detect desired states in real-time. Wait times should not be hardcoded, as static sleeps become a fixed tax on the pipeline.

### **6. Testbed & Topology Guidelines (CRITICAL / HIGH PRIORITY)**

**Source:** `topologies/`

To preserve hardware device availability in lab pools and prevent scheduling bottlenecks, test authors MUST choose the simplest homogeneous single-DUT topology needed for the test, and reviewers MUST flag overly complex, high-link-count, DUT-DUT, mixed-speed, or unnecessarily ATE-backed topologies in `README.md`, `metadata.textproto`, `testregistry.textproto`, and `topologies/*.testbed`:

*   **Require Active ATE Usage for `TESTBED_DUT_ATE_*` (No DUT-Only Tests in ATE Testbeds):**
    *   **Anti-pattern:** Declaring `TESTBED_DUT_ATE_*` (such as `TESTBED_DUT_ATE_2LINKS` / `atedut_2.testbed` or `TESTBED_DUT_ATE_4LINKS` / `atedut_4.testbed`) in `metadata.textproto` when the test and its called helpers never actually use an ATE, or building an unused `gosnappi` config (for example, `ateSrc.AddToOTG(...)`) without pushing or starting it on an ATE, or referencing peer IP strings without an external peer. Under Central Reservation, `TESTBED_DUT_ATE_*` phases hold 2–4 Ixia + OCS ports idle for the test's full runtime.
    *   **Correction:** Always set `testbed: TESTBED_DUT` (`dut.testbed`) for pure DUT tests (gNMI, gNOI, gNSI, attestz, health) that do not access `dut.Port(...)` or `dut.Ports()`. Use `TESTBED_DUT_2LINKS` (`dut_2links.testbed`) for DUT-only port-configuration, breakout, or switchover tests that access `dut.Port(...)` / `dut.Ports()` without requiring an ATE. Reserve `TESTBED_DUT_ATE_*` strictly for tests that actively acquire or drive an ATE outside comments via `ondatra.ATE(...)`, `ondatra.ATEs(...)`, `.OTG()`, or ATE-owning helpers (`isissession`, `isisscale`, `gribifullscale`, `cfgplugins.NewBGPSession`).

*   **Use `TESTBED_DUT_2LINKS` (Not `TESTBED_DUT_ATE_*` or `TESTBED_DUT`) When DUT Ports Are Needed Without ATE:**
    *   **Anti-pattern:** Selecting `TESTBED_DUT_ATE_2LINKS` only because a test configures `dut.Port(...)` or checks `OperStatus == UP`, `AdminStatus == UP`, or optical RX input power on `dut.Port(...)`, or assuming `TESTBED_DUT` (`dut.testbed`) provides DUT ports. `dut.testbed` (`TESTBED_DUT`) has 0 ports in its topology definition, while `atedut_2.testbed` consumes 2 Ixia ports solely to keep links up.
    *   **Correction:** If a test does not access `dut.Port(...)` or `dut.Ports()`, use `TESTBED_DUT`. If a test touches `dut.Port(...)` or `dut.Ports()` (even for config/telemetry only without waiting for physical link-up), declare `TESTBED_DUT_2LINKS` (`dut_2links.testbed`) because `TESTBED_DUT` has 0 ports in its topology definition.

*   **Match Declared Link & Topology Size to Minimum Code Requirements (No Oversized `4LINKS` or Deprecated `8LINKS`):**
    *   **Anti-pattern:** Declaring `TESTBED_DUT_ATE_4LINKS` when the Go test only configures `port1`–`port2` or iterates `dut.Ports()` without requiring 4+ physical links, declaring deprecated 8-link topologies (`TESTBED_DUT_ATE_8LINKS`, `TESTBED_DUT_ATE_8LINKS_LAG`, `TESTBED_DUT_DUT_ATE_8LINKS`), or leaving `metadata.textproto` `testbed` out of sync with the testbed specified in `README.md`.
    *   **Correction:** Size `metadata.textproto` `testbed` strictly to the highest `portN` and peer requirement actually exercised in `.go` code (for example, use `TESTBED_DUT_2LINKS` when `dut.Port(...)` / `dut.Ports()` loops work with 2 ports and no ATE, and `TESTBED_DUT_ATE_2LINKS` when only `port1`–`port2` use ATE), never use deprecated 8-link testbeds, and ensure `metadata.textproto` matches `README.md`.

*   **Avoid Complex and High-Link-Count Topologies (e.g., 8-Link+ Testbeds):**
    *   **Anti-pattern:** Selecting complex multi-device or high-link-count topologies (such as removed/deprecated 8-link+ testbeds like `TESTBED_DUT_ATE_8LINKS`, `TESTBED_DUT_ATE_8LINKS_LAG`, `TESTBED_DUT_DUT_ATE_8LINKS`, or remaining large testbeds like `dut_8_loop_2_ate.testbed` / `TESTBED_DUT_8_LOOP_2_ATE` or `atedut_9_lag.testbed` / `TESTBED_DUT_ATE_9LINKS_LAG`) for functional tests that do not strictly require that link or device count. High-link-count topologies severely limit matching testbed availability across labs, increase reservation contention, and cause avoidable scheduling failures.
    *   **Correction:** Always choose the minimal topology capable of validating the feature under test (for example, `dut.testbed` / `TESTBED_DUT`, `dut_2links.testbed` / `TESTBED_DUT_2LINKS`, `atedut_2.testbed` / `TESTBED_DUT_ATE_2LINKS`, or `atedut_4.testbed` / `TESTBED_DUT_ATE_4LINKS`). Reserve high-port-count topologies strictly for dedicated scale or wide-ECMP/LAG tests that cannot be verified on fewer links, keep those tests separate from baseline functional tests, and justify the link count in `README.md`.

*   **Avoid DUT-DUT (Multi-DUT) Topologies:**
    *   **Anti-pattern:** Selecting or introducing DUT-to-DUT topologies (such as `dutdut.testbed` / `TESTBED_DUT_DUT_4LINKS`, `dutdutate.testbed` / `TESTBED_DUT_DUT_ATE_2LINKS`, or `ate_dut1_4links_dut2_ate.testbed` / `TESTBED_ATE_DUT1_4LINKS_DUT2_ATE`) when the feature under test can be validated with a single DUT. Requiring two physical DUTs doubles hardware consumption, compounds lab reservation contention, and blocks execution on single-DUT testbeds.
    *   **Correction:** Prefer a single-DUT topology (`dut.testbed`, `dut_2links.testbed`, `atedut_2.testbed`, or `atedut_4.testbed`), modeling peer protocol interactions or traffic flows with the ATE/OTG (`otg_tests`) or single-DUT loopback links where applicable. Only use a DUT-DUT topology when direct DUT-to-DUT behavior cannot be emulated with an ATE/OTG or loopback (such as genuine multi-device interoperability or physical hardware-to-hardware handoff), and explicitly justify requiring the second DUT in `README.md`.

*   **Avoid Mixed-Speed Topologies (Keep Per-Speed Tests Separate):**
    *   **Anti-pattern:** Combining multiple port speeds or heterogeneous optics/PMDs in a single testbed or monolithic test suite (such as `dut_400zr_100g_4links.testbed` / `TESTBED_DUT_400ZR_100G_4LINKS` or `dut_400fr_100g_4links.testbed` / `TESTBED_DUT_400FR_100G_4LINKS`), or introducing new mixed-speed `.testbed` files. Mixed-speed topologies sharply shrink the pool of eligible lab devices and block execution when a DUT only has a single port speed populated.
    *   **Correction:** Always keep testbeds single-speed and split multi-speed coverage into separate, standalone test suites (separate test directories, `README.md`, `metadata.textproto`, and `testregistry.textproto` entries) per speed tier (for example, separate 100G, 400G, and 800G tests backed by single-speed topologies such as `dut_400zr.testbed` / `TESTBED_DUT_400ZR`, `dut_800zr.testbed` / `TESTBED_DUT_800ZR`, or dedicated single-speed loop/ATE testbeds, sharing common helpers in `internal/`). Reviewers MUST flag new or updated tests introducing mixed-speed testbeds or combined multi-speed suites and require splitting them into separate single-speed tests unless cross-speed interaction on the same DUT is explicitly the behavior under test and cannot be verified independently.

### **7. Style Guide Evolution (Learning from Fixes)**

**Source:** `.gemini/styleguide.md`

This style guide is meant to grow from real bugs. When a pull request fixes a
defect that a reviewer could have caught earlier, Gemini Code Assist MUST look
for the general rule behind the fix and propose a patch to this file. The goal
is to catch the same class of issue in future PRs without anyone having to ask.

*   **When to propose a style guide patch:** Propose one when **all** of the
    following are true:
    *   The PR fixes a bug, a flaky or intermittent test failure, a test
        reliability problem, or a resource leak. Signals include a PR title or
        description with words like "fix", "flaky", "intermittent", or "root
        cause", a linked issue, or a diff that mostly changes existing test
        logic rather than adding new coverage.
    *   The root cause is a **reusable anti-pattern** that could appear in
        other tests or helpers. One-off typos, wrong constants, or
        device-specific behavior do not qualify.
    *   No existing section of this style guide already covers the
        anti-pattern. If a section does cover it, do not propose a patch.
        Instead, cite that section and flag any other files in the PR that
        still contain the anti-pattern.
*   **How to propose the patch:**
    *   Post one review comment titled
        **"Suggested style guide learning"** with `MEDIUM` severity, so that
        the `comment_severity_threshold` in `.gemini/config.yaml` does not
        filter it out.
    *   In one sentence, state the general rule and the root cause from this
        PR that motivates it.
    *   Include a ready-to-apply unified diff against `.gemini/styleguide.md`
        in a fenced `diff` block. Add the rule to the most relevant existing
        section. Create a new numbered section only if no existing section
        fits.
    *   Match the existing format: a bold rule title, an **Anti-pattern:**
        bullet, a **Correction:** bullet, and short **BAD (Do not do this):**
        and **GOOD (Do this instead):** Go snippets taken from (but simpler
        than) the code in the PR. Use concrete helper, function, and OC path
        names from this repository.
    *   Ask the author to add the diff to the current PR, or to open a
        follow-up PR that links to this one. If `.gemini/styleguide.md` is
        already part of the PR diff, use a GitHub `suggestion` block on that
        file instead of a `diff` block.
*   **Quality bar for proposed rules:**
    *   Write rules that are general and can be checked from code alone. "Do
        not inspect only the first captured packet" is a good rule. "Fix
        decap_gre_ipv4_test" is not.
    *   Keep each rule short. Do not repeat or contradict existing rules.
        Extend an existing rule rather than adding a near-duplicate.
    *   Do not propose more than one style guide patch per PR. If a PR has
        several root causes, combine them into one diff.
*   **Example:** A PR that fixed intermittent `Decapsulated IPv6 traffic is
    not received` failures did so by iterating over all captured packets
    instead of only the first, skipping control-plane frames, and moving
    `enableCapture` before `PushConfig`. That PR should have been accompanied
    by the **OTG PCAP Packet Validation** rule in Section 1 under
    Configuration & Cleanup.
