# IPSEC-1.2: IPsec Cryptographic Configuration Requirements

## Summary

This test profile defines the OpenConfig provisioning and state telemetry
requirements for IPsec cryptographic configuration artifacts on a single DUT
(TESTBED_DUT), decoupled from underlay routing ([IPSEC-1.1](../staging/README.md)),
tunnel establishment, and data-plane forwarding
([IPSEC-2.0](../base/README.md), [IPSEC-2.1](../tunnel_mode/README.md),
[IPSEC-3.0](../transport_mode/README.md)).

## Network Requirements

To establish and manage IPsec tunnels via OpenConfig, an IPsec gateway (DUT)
MUST satisfy the following conceptual configuration and telemetry requirements:

### 1. Decoupled Credential Management (Keychain)

*   **Reusable PSK Keychain**: The gateway MUST support storing pre-shared key
    (PSK) material in a named, reusable keychain independent of individual
    IKEv2 policies.

*   **Secret Protection in Telemetry**: Operational state telemetry for
    configured keys MUST protect secret material: state/secret-key MUST be
    populated without exposing the configured secret in clear text (unless the
    key's crypto-algorithm is explicitly CRYPTO_NONE).

### 2. IKEv2 Control-Plane Negotiation (Proposal and Policy)

*   **Proposal and Policy Separation**: The gateway MUST separate cryptographic
    transform suites (**IKEv2 Proposal**: encryption, integrity, PRF, and
    Diffie-Hellman group) from session and peer parameters (**IKEv2 Policy**).

*   **IKEv2 Policy Capabilities**: An IKEv2 policy MUST support:

    *   **Proposal Binding and Lifetime**: Binding to an IKEv2 proposal and
        configurable IKE SA lifetime (Future).

    *   **Peer Identities**: Explicit local and remote peer identities
        (local-id, remote-id).

    *   **PSK Keychain Authentication**: PSK authentication referencing a
        configured keychain.

    *   **Dead Peer Detection (DPD)**: Dead Peer Detection with configurable
        probe interval, timeout, and recovery action (e.g., session restart).

### 3. Data-Plane Protection Transform (IPsec Proposal)

*   **Reusable Transform Proposal**: The gateway MUST support reusable IPsec
    transform proposals specifying the security protocol and authenticated
    encryption cipher suite.

### 4. Flow Classification (Traffic-Selector Policy)

*   **Traffic Selector Matching**: The gateway MUST support reusable
    traffic-selector policies per
    [RFC 4301](https://datatracker.ietf.org/doc/html/rfc4301) and
    [RFC 7296](https://datatracker.ietf.org/doc/html/rfc7296) matching local
    and remote prefixes, L4 protocol, and L4 source/destination ports to
    constrain which traffic is negotiated and protected by a Child SA.

*   **Tunnel Mode Selector**: The gateway MUST support a traffic-selector
    policy in tunnel mode. It is predefined to be Any-Any traffic as we rely on
    routing to direct traffic to the tunnel and all traffic is candidate for
    encryption when using tunnel mode.

*   **Transport Mode Selector**: The gateway MUST support a traffic-selector
    policy in transport mode with matching on UDP port as minimum as either the
    traffic will be self encapsulated in a UDP tunnel at ingress or it already
    ingresses the DUT as a UDP packet.

### 5. Child SA Policy and Composable IPsec Profile

*   **Child SA Policy**: The gateway MUST support a Child SA policy combining
    an IPsec proposal, a traffic-selector policy, IPsec encapsulation mode
    (TUNNEL or TRANSPORT per
    [RFC 4301](https://datatracker.ietf.org/doc/html/rfc4301)), Perfect Forward
    Secrecy (PFS) Diffie-Hellman group, and dual rekey lifetimes (time-based in
    seconds and volume-based in packets).

*   **Composable IPsec Profile**: The gateway MUST expose a top-level **IPsec
    Profile** composing an IKEv2 policy and a Child SA policy into a single
    reusable construct that can be attached to tunnel interfaces in downstream
    forwarding tests (IPSEC-2.x and IPSEC-3.x).

### 6. Standalone Provisioning and State Telemetry Fidelity

*   **Peer-Independent Provisioning and Telemetry**: All cryptographic
    artifacts MUST be independently configurable via OpenConfig (gNMI.Set)
    and reflected accurately in operational state telemetry (gNMI.Get) on a
    single DUT without requiring an active peer or established tunnel session.

## Testbed type

*   [topologies/dut.testbed](https://github.com/openconfig/featureprofiles/blob/main/topologies/dut.testbed)

## Configuration Artifacts

### Keychain

| Keychain Name | Key ID | Secret Key | Role |
| :--- | :--- | :--- | :--- |
| IPSEC-KEY-CHAIN | 1 | MySuperSecretPsk123 | Pre-shared key (PSK) keychain for IKEv2 authentication |

### IKEv2 Proposal & Policy

| Proposal Name | Encryption | Integrity | PRF | DH Group |
| :--- | :--- | :--- | :--- | :--- |
| IKE-PROPOSAL | AES_256_CBC | HMAC_SHA_256 | PRF_HMAC_SHA2_256 | DH_GROUP_14 |

| Policy Name | Proposal | Lifetime | Local ID | Remote ID | DPD (Interval / Timeout / Action) | Auth Method | Keychain |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| IKE-POLICY | IKE-PROPOSAL | 28800s | 2001:1:1:1::1 | 2001:2:2:2::2 | 10s / 30s / RESTART | PRE_SHARED_KEY | IPSEC-KEY-CHAIN |

### IPsec Proposal, Traffic-Selector Policy, Policy & Profile

| Proposal Name | Protocol | Encryption |
| :--- | :--- | :--- |
| ESP-PROPOSAL | IPPROTO_ESP | AES_256_GCM_128 |

| TS Policy | Selector ID | Protocol | Local Prefix | Remote Prefix | Local Port | Remote Port |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| TS-POLICY-TUNNEL | 1 | Omitted (all protocols) | ::/0 | ::/0 | ANY | ANY |
| TS-POLICY-TUNNEL | 2 | Omitted (all protocols) | 0.0.0.0/0 | 0.0.0.0/0 | ANY | ANY |
| TS-POLICY-TRANSPORT | 1 | 17 (UDP) | 2001:1:1:1::1/128 | 2001:2:2:2::2/128 | 6080 | 6080 |

| IPsec Policy | Proposal | TS Policy | Mode | PFS Group | Lifetime Seconds | Lifetime Packets |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| CHILD-SA-POLICY-TUNNEL | ESP-PROPOSAL | TS-POLICY-TUNNEL | TUNNEL | DH_GROUP_14 | 3600 | 10000000 |
| CHILD-SA-POLICY-TRANSPORT | ESP-PROPOSAL | TS-POLICY-TRANSPORT | TRANSPORT | DH_GROUP_14 | 3600 | 10000000 |

| IPsec Profile | IKE Policy | IPsec Policy |
| :--- | :--- | :--- |
| CRYPTO-PROFILE-TUNNEL | IKE-POLICY | CHILD-SA-POLICY-TUNNEL |
| CRYPTO-PROFILE-TRANSPORT | IKE-POLICY | CHILD-SA-POLICY-TRANSPORT |

## Procedure

### IPSEC-1.2.1 - Cryptographic Artifact Provisioning and Telemetry Validation

*   **Step 1 - Provision and validate keychain**:

    *   **Keychain Configuration**: Configure keychain with key and
        secret-key on DUT.

    *   **Secret Masking Verification**: Verify keychain is present, non-empty,
        and the secret key is **not** returned in clear text.

*   **Step 2 - Provision and validate IKEv2 proposal and policy**:

    *   **IKEv2 Proposal**: Configure and verify the IKEv2 proposal
        (encryption, integrity, PRF, DH).

    *   **IKEv2 Policy**: Configure and verify the IKEv2 policy (proposal,
        lifetimes, local/remote IDs, DPD, PSK).

*   **Step 3 - Provision and validate IPsec proposal and Tunnel Mode artifacts**:

    *   **IPsec Proposal**: Configure and verify the shared IPsec ESP proposal
        (ESP-PROPOSAL).

    *   **Tunnel Mode Traffic Selectors**: Configure and verify the Tunnel Mode
        traffic-selector policy (TS-POLICY-TUNNEL, any-to-any inner IPv6 and
        IPv4).

    *   **Tunnel Mode Child SA Policy and Profile**: Configure and verify the
        Tunnel Mode Child SA policy (CHILD-SA-POLICY-TUNNEL: ESP-PROPOSAL,
        TS-POLICY-TUNNEL, mode: TUNNEL, PFS group, and time/packet
        lifetimes) and IPsec profile (CRYPTO-PROFILE-TUNNEL binding
        IKE-POLICY and CHILD-SA-POLICY-TUNNEL).

*   **Step 4 - Provision and validate Transport Mode artifacts**:

    *   **Transport Mode Traffic Selectors**: Configure and verify the
        Transport Mode traffic-selector policy (TS-POLICY-TRANSPORT) with UDP
        (17) protocol and port (6080) matching between local and remote
        endpoints.

    *   **Transport Mode Child SA Policy and Profile**: Configure and verify
        the Transport Mode Child SA policy (CHILD-SA-POLICY-TRANSPORT:
        ESP-PROPOSAL, TS-POLICY-TRANSPORT, mode: TRANSPORT, PFS group,
        and time/packet lifetimes) and IPsec profile
        (CRYPTO-PROFILE-TRANSPORT binding IKE-POLICY and
        CHILD-SA-POLICY-TRANSPORT).

#### Canonical OC

```json
{
  "keychains": {
    "keychain": [
      {
        "config": {
          "name": "IPSEC-KEY-CHAIN"
        },
        "keys": {
          "key": [
            {
              "config": {
                "key-id": "1",
                "secret-key": "MySuperSecretPsk123"
              },
              "key-id": "1"
            }
          ]
        },
        "name": "IPSEC-KEY-CHAIN"
      }
    ]
  },
  "security": {
    "openconfig-security-ike:ikev2": {
      "policies": {
        "policy": [
          {
            "authentication": {
              "config": {
                "auth-method": "openconfig-security-types:PRE_SHARED_KEY"
              },
              "psk": {
                "config": {
                  "key-chain": "IPSEC-KEY-CHAIN"
                }
              }
            },
            "config": {
              "ike-proposal": "IKE-PROPOSAL",
              "lifetime": 28800,
              "local-id": "2001:1:1:1::1",
              "name": "IKE-POLICY",
              "remote-id": "2001:2:2:2::2"
            },
            "dead-peer-detection": {
              "config": {
                "action": "openconfig-security-types:RESTART",
                "interval": 10,
                "timeout": 30
              }
            },
            "name": "IKE-POLICY"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "dh-group": "openconfig-security-types:DH_GROUP_14",
              "encryption-algorithm": "openconfig-keychain-types:AES_256_CBC",
              "integrity-algorithm": "openconfig-keychain-types:HMAC_SHA_256",
              "name": "IKE-PROPOSAL",
              "prf-algorithm": "openconfig-security-types:PRF_HMAC_SHA2_256"
            },
            "name": "IKE-PROPOSAL"
          }
        ]
      }
    },
    "openconfig-security-ipsec:ipsec": {
      "ipsec-policies": {
        "ipsec-policy": [
          {
            "config": {
              "ipsec-proposal": "ESP-PROPOSAL",
              "lifetime-packets": "10000000",
              "lifetime-seconds": "3600",
              "mode": "openconfig-security-types:TUNNEL",
              "name": "CHILD-SA-POLICY-TUNNEL",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TUNNEL"
            },
            "name": "CHILD-SA-POLICY-TUNNEL"
          },
          {
            "config": {
              "ipsec-proposal": "ESP-PROPOSAL",
              "lifetime-packets": "10000000",
              "lifetime-seconds": "3600",
              "mode": "openconfig-security-types:TRANSPORT",
              "name": "CHILD-SA-POLICY-TRANSPORT",
              "pfs-group": "openconfig-security-types:DH_GROUP_14",
              "traffic-selector-policy": "TS-POLICY-TRANSPORT"
            },
            "name": "CHILD-SA-POLICY-TRANSPORT"
          }
        ]
      },
      "ipsec-profiles": {
        "ipsec-profile": [
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TUNNEL",
              "name": "CRYPTO-PROFILE-TUNNEL"
            },
            "name": "CRYPTO-PROFILE-TUNNEL"
          },
          {
            "config": {
              "ike-policy": "IKE-POLICY",
              "ipsec-policy": "CHILD-SA-POLICY-TRANSPORT",
              "name": "CRYPTO-PROFILE-TRANSPORT"
            },
            "name": "CRYPTO-PROFILE-TRANSPORT"
          }
        ]
      },
      "proposals": {
        "proposal": [
          {
            "config": {
              "encryption-algorithm": "openconfig-keychain-types:AES_256_GCM_128",
              "name": "ESP-PROPOSAL",
              "protocol": "openconfig-security-types:IPPROTO_ESP"
            },
            "name": "ESP-PROPOSAL"
          }
        ]
      },
      "traffic-selector-policies": {
        "traffic-selector-policy": [
          {
            "config": {
              "name": "TS-POLICY-TUNNEL"
            },
            "name": "TS-POLICY-TUNNEL",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": "ANY",
                    "local-prefix": "::/0",
                    "remote-port": "ANY",
                    "remote-prefix": "::/0"
                  },
                  "id": 1
                },
                {
                  "config": {
                    "id": 2,
                    "local-port": "ANY",
                    "local-prefix": "0.0.0.0/0",
                    "remote-port": "ANY",
                    "remote-prefix": "0.0.0.0/0"
                  },
                  "id": 2
                }
              ]
            }
          },
          {
            "config": {
              "name": "TS-POLICY-TRANSPORT"
            },
            "name": "TS-POLICY-TRANSPORT",
            "traffic-selectors": {
              "traffic-selector": [
                {
                  "config": {
                    "id": 1,
                    "local-port": 6080,
                    "local-prefix": "2001:1:1:1::1/128",
                    "protocol": 17,
                    "remote-port": 6080,
                    "remote-prefix": "2001:2:2:2::2/128"
                  },
                  "id": 1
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

## Vendor CLI Translation Reference — DUT1 (Informative)

> **Reference only**: This test provisions and validates all artifacts
> exclusively through OpenConfig. The table below shows the equivalent DUT1
> configuration (local 2001:1:1:1::1 ↔ remote DUT2 2001:2:2:2::2) across
> vendors for translation reference.

| Artifact | Arista (EOS) | Cisco (IOS-XR) | Juniper (Junos) | Nokia (SR Linux) |
| :--- | :--- | :--- | :--- | :--- |
| **PSK Keychain**<br>IPSEC-KEY-CHAIN | <pre>ip security<br>   profile CRYPTO-PROFILE-TUNNEL<br>      shared-key MySuperSecretPsk123<br>   !<br>   profile CRYPTO-PROFILE-TRANSPORT<br>      shared-key MySuperSecretPsk123<br>   !<br>!</pre>**Notes:**<ul><li>No standalone keychain stanza; PSK is attached directly to each IPsec profile.</li><li>PSK authentication is inferred from shared-key.</li></ul> | <pre>crypto ikev2 keyring IPSEC-KEY-CHAIN<br> peer DUT2<br>  address 2001:2:2:2::2/128<br>  pre-shared-key MySuperSecretPsk123<br> !<br>!</pre>**Notes:**<ul><li>Reusable keyring scoped per remote peer (DUT2).</li><li>Attached to the IKEv2 profile via keyring.</li></ul> | <pre>security {<br>  ike {<br>    policy IKE-POLICY {<br>      pre-shared-key ascii-text<br>        "MySuperSecretPsk123";<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>No standalone reusable keychain; PSK is defined directly inside ike policy.</li></ul> | <pre>interface ipsec0 {<br>  subinterface 0 {<br>    tunnel { ipsec { dynamic-keying {<br>      profile CRYPTO-PROFILE-TUNNEL<br>      pre-shared-key "MySuperSecretPsk123"<br>    } } }<br>  }<br>}</pre>**Notes:**<ul><li>PSK is configured under the tunnel dynamic-keying stanza rather than a global keychain.</li><li>Allows distinct per-tunnel PSKs sharing the same IPsec profile.</li></ul> |
| **IKEv2 Proposal**<br>IKE-PROPOSAL | <pre>ip security<br>   ike policy IKE-POLICY<br>      encryption aes256<br>      integrity sha256<br>      dh-group 14<br>   !<br>!</pre>**Notes:**<ul><li>Proposal transforms are combined directly inside ike policy.</li><li>PRF is derived from the integrity algorithm (sha256).</li></ul> | <pre>crypto ikev2 proposal IKE-PROPOSAL<br> encryption aes-cbc-256<br> integrity sha256<br> prf sha256<br> group 14<br>!</pre>**Notes:**<ul><li>Standalone proposal object matching OC separation.</li><li>Explicitly configures encryption, integrity, prf, and group.</li></ul> | <pre>security {<br>  ike {<br>    proposal IKE-PROPOSAL {<br>      authentication-method pre-shared-keys;<br>      encryption-algorithm aes-256-cbc;<br>      authentication-algorithm sha-256;<br>      dh-group group14;<br>      lifetime-seconds 28800;<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Standalone proposal object referenced by ike policy.</li><li>Auth method and IKE SA lifetime are configured on the proposal.</li></ul> | <pre>security {<br>  ike {<br>    ike-sa {<br>      policy IKE-POLICY {<br>        version ikev2<br>        authentication psk<br>        encryption-algorithm aes-256-cbc<br>        integrity-algorithm sha-256<br>        dh-group 14<br>      }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Phase 1 transforms are combined directly inside ike-sa policy.</li><li>PRF is derived from the integrity algorithm (sha-256).</li></ul> |
| **IKEv2 Policy**<br>IKE-POLICY | <pre>ip security<br>   ike policy IKE-POLICY<br>      ike-lifetime 8 hours<br>      local-id 2001:1:1:1::1<br>      remote-id 2001:2:2:2::2<br>   !<br>   profile CRYPTO-PROFILE-TUNNEL<br>      dpd 10 30 clear<br>   !<br>   profile CRYPTO-PROFILE-TRANSPORT<br>      dpd 10 30 clear<br>   !<br>!</pre>**Notes:**<ul><li>Lifetime and DUT1/DUT2 peer IDs live in ike policy.</li><li>DPD is configured on each profile (uses clear action).</li></ul> | <pre>crypto ikev2 policy IKE-POLICY<br> match fvrf any<br> proposal IKE-PROPOSAL<br>!<br>crypto ikev2 profile IKE-POLICY<br> match identity remote address<br>   2001:2:2:2::2/128<br> identity local address 2001:1:1:1::1<br> authentication local pre-share<br> authentication remote pre-share<br> keyring IPSEC-KEY-CHAIN<br> lifetime 28800<br> dpd 10 30 periodic<br>!</pre>**Notes:**<ul><li>Split across ikev2 policy (binds proposal) and ikev2 profile (IDs, auth, keyring, lifetime, DPD).</li><li>Matches DUT1 local (2001:1:1:1::1) and DUT2 remote (2001:2:2:2::2).</li></ul> | <pre>security {<br>  ike {<br>    policy IKE-POLICY {<br>      proposals IKE-PROPOSAL;<br>    }<br>    gateway IKE-GW-DUT2 {<br>      ike-policy IKE-POLICY;<br>      version v2-only;<br>      local-address 2001:1:1:1::1;<br>      address 2001:2:2:2::2;<br>      local-identity inet6 2001:1:1:1::1;<br>      remote-identity inet6 2001:2:2:2::2;<br>      dead-peer-detection {<br>        always-send;<br>        interval 10;<br>        threshold 3;<br>      }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Split across ike policy (proposal + PSK) and ike gateway (peer IDs, IKEv2, DPD).</li><li>DPD timeout 30s maps to interval 10 × threshold 3.</li></ul> | <pre>security {<br>  ike {<br>    ike-sa {<br>      policy IKE-POLICY {<br>        ike-lifetime 28800<br>        local-id "2001:1:1:1::1"<br>        remote-id "2001:2:2:2::2"<br>      }<br>    }<br>  }<br>  ipsec {<br>    profile CRYPTO-PROFILE-TUNNEL {<br>      dpd { enabled true; interval 10; threshold 3; action restart }<br>    }<br>    profile CRYPTO-PROFILE-TRANSPORT {<br>      dpd { enabled true; interval 10; threshold 3; action restart }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Lifetime and DUT1/DUT2 IDs live in ike-sa policy.</li><li>DPD lives in each ipsec profile; timeout 30s maps to interval 10 × threshold 3.</li></ul> |
| **IPsec Proposal**<br>ESP-PROPOSAL | <pre>ip security<br>   sa policy CHILD-SA-POLICY-TUNNEL<br>      esp encryption aes256gcm128<br>   !<br>   sa policy CHILD-SA-POLICY-TRANSPORT<br>      esp encryption aes256gcm128<br>   !<br>!</pre>**Notes:**<ul><li>Combined directly inside each sa policy.</li><li>AES-256-GCM-128 is AEAD; no separate esp integrity line.</li></ul> | <pre>crypto ipsec transform-set ESP-PROPOSAL-TUNNEL<br> transform esp-gcm-256<br> mode tunnel<br>!<br>crypto ipsec transform-set ESP-PROPOSAL-TRANSPORT<br> transform esp-gcm-256<br> mode transport<br>!</pre>**Notes:**<ul><li>IOS-XR sets mode (tunnel vs. transport) on the transform-set, requiring one transform-set per mode.</li><li>AEAD cipher requires no separate integrity transform.</li></ul> | <pre>security {<br>  ipsec {<br>    proposal ESP-PROPOSAL {<br>      protocol esp;<br>      encryption-algorithm aes-256-gcm;<br>      lifetime-seconds 3600;<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Standalone ipsec proposal shared by both Tunnel and Transport policies.</li><li>AEAD cipher requires omitting authentication-algorithm; time lifetime is set here.</li></ul> | <pre>security {<br>  ike {<br>    child-sa {<br>      policy CHILD-SA-POLICY-TUNNEL {<br>        protocol esp<br>        encryption-algorithm aes-256-gcm<br>      }<br>      policy CHILD-SA-POLICY-TRANSPORT {<br>        protocol esp<br>        encryption-algorithm aes-256-gcm<br>      }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Combined directly inside each child-sa policy.</li><li>AEAD cipher provides combined confidentiality and integrity.</li></ul> |
| **Traffic-Selector Policy**<br>TS-POLICY-TUNNEL<br>TS-POLICY-TRANSPORT | *(No standalone CLI stanza)*<br><br>**Notes:**<ul><li>Route-based VTI derives traffic selectors from tunnel endpoints and encapsulation mode (tunnel vs. transport).</li></ul> | <pre>ipv6 access-list TS-POLICY-TUNNEL<br> 10 permit ipv6 any any<br>!<br>ipv4 access-list TS-POLICY-TUNNEL-V4<br> 10 permit ipv4 any any<br>!<br>ipv6 access-list TS-POLICY-TRANSPORT<br> 10 permit udp host 2001:1:1:1::1 eq 6080<br>   host 2001:2:2:2::2 eq 6080<br>!</pre>**Notes:**<ul><li>Tunnel Mode uses any-to-any inner selectors (::/0, 0.0.0.0/0); Transport Mode matches DUT1 ↔ DUT2 UDP 6080.</li><li>Route-based VTI deployments may otherwise derive selectors from tunnel endpoints.</li></ul> | <pre>security {<br>  ipsec {<br>    vpn CRYPTO-PROFILE-TUNNEL {<br>      traffic-selector TS-TUNNEL-V6 {<br>        local-ip ::/0;<br>        remote-ip ::/0;<br>      }<br>      traffic-selector TS-TUNNEL-V4 {<br>        local-ip 0.0.0.0/0;<br>        remote-ip 0.0.0.0/0;<br>      }<br>    }<br>    vpn CRYPTO-PROFILE-TRANSPORT {<br>      traffic-selector TS-TRANSPORT-1 {<br>        local-ip 2001:1:1:1::1/128;<br>        remote-ip 2001:2:2:2::2/128;<br>      }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Defined under each ipsec vpn (any-to-any for Tunnel Mode; DUT1 ↔ DUT2 /128 for Transport Mode).</li><li>L4 protocol/port (UDP/6080) enforcement is handled via firewall/security policy.</li></ul> | *(No standalone CLI stanza)*<br><br>**Notes:**<ul><li>Prefix/protocol/port selectors are attached to the IPsec policy/tunnel where supported, or derived from route-based tunnel endpoints.</li></ul> |
| **Child SA Policy**<br>CHILD-SA-POLICY-TUNNEL<br>CHILD-SA-POLICY-TRANSPORT | <pre>ip security<br>   sa policy CHILD-SA-POLICY-TUNNEL<br>      pfs dh-group 14<br>      sa lifetime 1 hours<br>   !<br>   sa policy CHILD-SA-POLICY-TRANSPORT<br>      pfs dh-group 14<br>      sa lifetime 1 hours<br>   !<br>   profile CRYPTO-PROFILE-TUNNEL<br>      mode tunnel<br>   !<br>   profile CRYPTO-PROFILE-TRANSPORT<br>      mode transport<br>   !<br>!</pre>**Notes:**<ul><li>PFS and time lifetime live in sa policy; mode (tunnel vs. transport) lives in profile.</li><li>Packet-count lifetime (10000000) is not configurable in EOS CLI.</li></ul> | <pre>crypto ipsec profile CRYPTO-PROFILE-TUNNEL<br> set transform-set ESP-PROPOSAL-TUNNEL<br> set pfs group14<br> set security-association<br>   lifetime seconds 3600<br>!<br>crypto ipsec profile CRYPTO-PROFILE-TRANSPORT<br> set transform-set ESP-PROPOSAL-TRANSPORT<br> set pfs group14<br> set security-association<br>   lifetime seconds 3600<br>!</pre>**Notes:**<ul><li>PFS and lifetime live on each ipsec profile; mode (tunnel vs. transport) lives on the referenced transform-set.</li><li>Packet-count lifetime is N/A (IOS-XR uses seconds/kilobytes).</li></ul> | <pre>security {<br>  ipsec {<br>    policy CHILD-SA-POLICY-TUNNEL {<br>      proposals ESP-PROPOSAL;<br>      perfect-forward-secrecy { keys group14; }<br>    }<br>    policy CHILD-SA-POLICY-TRANSPORT {<br>      proposals ESP-PROPOSAL;<br>      perfect-forward-secrecy { keys group14; }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>PFS lives in ipsec policy; time lifetime lives in ipsec proposal.</li><li>Packet-count lifetime is N/A (Junos uses seconds/kilobytes).</li></ul> | <pre>security {<br>  ike {<br>    child-sa {<br>      policy CHILD-SA-POLICY-TUNNEL {<br>        pfs-dh-group 14<br>        lifetime { time 3600; packets 10000000 }<br>      }<br>      policy CHILD-SA-POLICY-TRANSPORT {<br>        pfs-dh-group 14<br>        lifetime { time 3600; packets 10000000 }<br>      }<br>    }<br>  }<br>  ipsec {<br>    profile CRYPTO-PROFILE-TUNNEL { mode tunnel }<br>    profile CRYPTO-PROFILE-TRANSPORT { mode transport }<br>  }<br>}</pre>**Notes:**<ul><li>PFS and both time/packet lifetimes live in each child-sa policy.</li><li>IPsec encapsulation mode (tunnel vs. transport) lives in each ipsec profile.</li></ul> |
| **IPsec Profile**<br>CRYPTO-PROFILE-TUNNEL<br>CRYPTO-PROFILE-TRANSPORT | <pre>ip security<br>   profile CRYPTO-PROFILE-TUNNEL<br>      ike-policy IKE-POLICY<br>      sa-policy CHILD-SA-POLICY-TUNNEL<br>      connection start<br>      mode tunnel<br>      shared-key MySuperSecretPsk123<br>      dpd 10 30 clear<br>   !<br>   profile CRYPTO-PROFILE-TRANSPORT<br>      ike-policy IKE-POLICY<br>      sa-policy CHILD-SA-POLICY-TRANSPORT<br>      connection start<br>      mode transport<br>      shared-key MySuperSecretPsk123<br>      dpd 10 30 clear<br>   !<br>!</pre>**Notes:**<ul><li>Each profile binds IKE-POLICY, its mode-specific sa-policy, mode, PSK, and DPD for DUT1.</li></ul> | <pre>crypto ipsec profile CRYPTO-PROFILE-TUNNEL<br> set ikev2-profile IKE-POLICY<br> set transform-set ESP-PROPOSAL-TUNNEL<br> set pfs group14<br> set security-association<br>   lifetime seconds 3600<br>!<br>crypto ipsec profile CRYPTO-PROFILE-TRANSPORT<br> set ikev2-profile IKE-POLICY<br> set transform-set ESP-PROPOSAL-TRANSPORT<br> set pfs group14<br> set security-association<br>   lifetime seconds 3600<br>!</pre>**Notes:**<ul><li>Each profile binds IKE-POLICY and its mode-specific transform-set for attachment to DUT1 tunnel interfaces.</li></ul> | <pre>security {<br>  ipsec {<br>    vpn CRYPTO-PROFILE-TUNNEL {<br>      ike {<br>        gateway IKE-GW-DUT2;<br>        ipsec-policy CHILD-SA-POLICY-TUNNEL;<br>      }<br>      establish-tunnels immediately;<br>    }<br>    vpn CRYPTO-PROFILE-TRANSPORT {<br>      ike {<br>        gateway IKE-GW-DUT2;<br>        ipsec-policy CHILD-SA-POLICY-TRANSPORT;<br>      }<br>      establish-tunnels immediately;<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Each ipsec vpn binds IKE-GW-DUT2 with its respective CHILD-SA-POLICY (equivalent to the OC profiles).</li></ul> | <pre>security {<br>  ipsec {<br>    profile CRYPTO-PROFILE-TUNNEL {<br>      ike-policy IKE-POLICY<br>      sa-policy CHILD-SA-POLICY-TUNNEL<br>      mode tunnel<br>      connection-role initiator<br>      dpd { enabled true; interval 10; threshold 3; action restart }<br>    }<br>    profile CRYPTO-PROFILE-TRANSPORT {<br>      ike-policy IKE-POLICY<br>      sa-policy CHILD-SA-POLICY-TRANSPORT<br>      mode transport<br>      connection-role initiator<br>      dpd { enabled true; interval 10; threshold 3; action restart }<br>    }<br>  }<br>}</pre>**Notes:**<ul><li>Each profile binds IKE-POLICY, its mode-specific sa-policy, mode, role, and DPD; attached to DUT1's tunnel interface with its PSK.</li></ul> |

## OpenConfig Path and RPC Coverage

```yaml
paths:
  /keychains/keychain/config/name:
  /keychains/keychain/state/name:
  /keychains/keychain/keys/key/config/key-id:
  /keychains/keychain/keys/key/state/key-id:
  /keychains/keychain/keys/key/config/secret-key:
  /keychains/keychain/keys/key/state/secret-key:
  /keychains/keychain/keys/key/state/crypto-algorithm:
  /security/ikev2/proposals/proposal/config/name:
  /security/ikev2/proposals/proposal/config/encryption-algorithm:
  /security/ikev2/proposals/proposal/config/integrity-algorithm:
  /security/ikev2/proposals/proposal/config/prf-algorithm:
  /security/ikev2/proposals/proposal/config/dh-group:
  /security/ikev2/proposals/proposal/state/name:
  /security/ikev2/proposals/proposal/state/encryption-algorithm:
  /security/ikev2/proposals/proposal/state/integrity-algorithm:
  /security/ikev2/proposals/proposal/state/prf-algorithm:
  /security/ikev2/proposals/proposal/state/dh-group:
  /security/ikev2/policies/policy/config/name:
  /security/ikev2/policies/policy/config/ike-proposal:
  /security/ikev2/policies/policy/config/lifetime:
  /security/ikev2/policies/policy/config/local-id:
  /security/ikev2/policies/policy/config/remote-id:
  /security/ikev2/policies/policy/state/name:
  /security/ikev2/policies/policy/state/ike-proposal:
  /security/ikev2/policies/policy/state/lifetime:
  /security/ikev2/policies/policy/state/local-id:
  /security/ikev2/policies/policy/state/remote-id:
  /security/ikev2/policies/policy/dead-peer-detection/config/interval:
  /security/ikev2/policies/policy/dead-peer-detection/config/timeout:
  /security/ikev2/policies/policy/dead-peer-detection/config/action:
  /security/ikev2/policies/policy/dead-peer-detection/state/interval:
  /security/ikev2/policies/policy/dead-peer-detection/state/timeout:
  /security/ikev2/policies/policy/dead-peer-detection/state/action:
  /security/ikev2/policies/policy/authentication/config/auth-method:
  /security/ikev2/policies/policy/authentication/state/auth-method:
  /security/ikev2/policies/policy/authentication/psk/config/key-chain:
  /security/ikev2/policies/policy/authentication/psk/state/key-chain:
  /security/ipsec/proposals/proposal/config/name:
  /security/ipsec/proposals/proposal/config/protocol:
  /security/ipsec/proposals/proposal/config/encryption-algorithm:
  /security/ipsec/proposals/proposal/state/name:
  /security/ipsec/proposals/proposal/state/protocol:
  /security/ipsec/proposals/proposal/state/encryption-algorithm:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/config/name:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/state/name:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/id:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/protocol:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/local-prefix:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/remote-prefix:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/local-port:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/config/remote-port:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/id:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/protocol:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/local-prefix:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/remote-prefix:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/local-port:
  /security/ipsec/traffic-selector-policies/traffic-selector-policy/traffic-selectors/traffic-selector/state/remote-port:
  /security/ipsec/ipsec-policies/ipsec-policy/config/name:
  /security/ipsec/ipsec-policies/ipsec-policy/config/ipsec-proposal:
  /security/ipsec/ipsec-policies/ipsec-policy/config/traffic-selector-policy:
  /security/ipsec/ipsec-policies/ipsec-policy/config/mode:
  /security/ipsec/ipsec-policies/ipsec-policy/config/pfs-group:
  /security/ipsec/ipsec-policies/ipsec-policy/config/lifetime-seconds:
  /security/ipsec/ipsec-policies/ipsec-policy/config/lifetime-packets:
  /security/ipsec/ipsec-policies/ipsec-policy/state/name:
  /security/ipsec/ipsec-policies/ipsec-policy/state/ipsec-proposal:
  /security/ipsec/ipsec-policies/ipsec-policy/state/traffic-selector-policy:
  /security/ipsec/ipsec-policies/ipsec-policy/state/mode:
  /security/ipsec/ipsec-policies/ipsec-policy/state/pfs-group:
  /security/ipsec/ipsec-policies/ipsec-policy/state/lifetime-seconds:
  /security/ipsec/ipsec-policies/ipsec-policy/state/lifetime-packets:
  /security/ipsec/ipsec-profiles/ipsec-profile/config/name:
  /security/ipsec/ipsec-profiles/ipsec-profile/config/ike-policy:
  /security/ipsec/ipsec-profiles/ipsec-profile/config/ipsec-policy:
  /security/ipsec/ipsec-profiles/ipsec-profile/state/name:
  /security/ipsec/ipsec-profiles/ipsec-profile/state/ike-policy:
  /security/ipsec/ipsec-profiles/ipsec-profile/state/ipsec-policy:

rpcs:
  gnmi:
    gNMI.Set:
    gNMI.Get:
```

## Cleanup

All configurations and state changes introduced during this test (including
keychains, IKEv2 proposals/policies, IPsec proposals/policies, traffic-selector
policies, and IPsec profiles) must be completely reverted, restoring the DUT to
its baseline operational state.

## Required Minimum DUT platform

*   KNE
