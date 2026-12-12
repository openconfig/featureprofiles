// Copyright 2025 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cfgplugins

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/helpers"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
)

type FeatureType int

// VRFConfig holds input parameters for creating VRFs in a batched way.
type VRFConfig struct {
	VRFCount int
}

const (
	FeatureMplsTracking FeatureType = iota
	FeatureVrfSelectionExtended
	FeatureVrfSelectionDecap
	FeaturePolicyForwarding
	FeatureEnableAFTSummaries
	FeatureNGPR
	FeatureTTLPolicyForwarding
	FeatureQOSIn
	FeatureACLCounters
	FeatureAnPF
	FeatureIngressARP
	FeatureCFM
	FeatureOptimizeFIBAndCounters
	FeatureHierarchicalFIB
	FeatureSecondaryDefaultLookup
	FeatureAnpf
	FeatureHighScale
	FeatureLoadBalanceHashReset
	FeatureLoadBalanceHashPerturb
	FeatureVrfSelectionFallbackDecap
	FeatureEgressURPF

	aristaTcamProfileMplsTracking = `
hardware counter feature traffic-policy in
!
hardware tcam
  profile ancx
    feature acl port ip
        sequence 45
        key size limit 160
        key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control ttl
        action count drop mirror
        packet ipv4 forwarding bridged
        packet ipv4 forwarding routed
        packet ipv4 forwarding routed multicast
        packet ipv4 mpls ipv4 forwarding mpls decap
        packet ipv4 mpls ipv6 forwarding mpls decap
        packet ipv4 non-vxlan forwarding routed decap
        packet ipv4 vxlan eth ipv4 forwarding routed decap
        packet ipv4 vxlan forwarding bridged decap
    feature acl port ip egress mpls-tunnelled-match
        sequence 95
    feature acl port ipv6
        sequence 25
        key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-ops-3b l4-src-port src-ipv6-high src-ipv6-low tcp-control
        action count drop mirror
        packet ipv6 forwarding bridged
        packet ipv6 forwarding routed
        packet ipv6 forwarding routed multicast
        packet ipv6 ipv6 forwarding routed decap
    feature acl port ipv6 egress
        sequence 105
        key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
        action count drop mirror
        packet ipv6 forwarding bridged
        packet ipv6 forwarding routed
    feature acl port mac
        sequence 55
        key size limit 160
        key field dst-mac ether-type src-mac
        action count drop mirror
        packet ipv4 forwarding bridged
        packet ipv4 forwarding routed
        packet ipv4 forwarding routed multicast
        packet ipv4 mpls ipv4 forwarding mpls decap
        packet ipv4 mpls ipv6 forwarding mpls decap
        packet ipv4 non-vxlan forwarding routed decap
        packet ipv4 vxlan forwarding bridged decap
        packet ipv6 forwarding bridged
        packet ipv6 forwarding routed
        packet ipv6 forwarding routed decap
        packet ipv6 forwarding routed multicast
        packet ipv6 ipv6 forwarding routed decap
        packet mpls forwarding bridged decap
        packet mpls ipv4 forwarding mpls
        packet mpls ipv6 forwarding mpls
        packet mpls non-ip forwarding mpls
        packet non-ip forwarding bridged
    feature acl vlan ipv6 egress
        sequence 20
        key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
        action count drop mirror
        packet ipv6 forwarding bridged
        packet ipv6 forwarding routed
    feature counter lfib
        sequence 85
    feature forwarding-destination mpls
        sequence 100
    feature mirror ip
        sequence 80
        key size limit 160
        key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
        action count mirror set-policer
        packet ipv4 forwarding bridged
        packet ipv4 forwarding routed
        packet ipv4 forwarding routed multicast
        packet ipv4 non-vxlan forwarding routed decap
    feature mpls
        sequence 5
        key size limit 160
        action drop redirect set-ecn
        packet ipv4 mpls ipv4 forwarding mpls decap
        packet ipv4 mpls ipv6 forwarding mpls decap
        packet mpls ipv4 forwarding mpls
        packet mpls ipv6 forwarding mpls
        packet mpls non-ip forwarding mpls
    feature mpls pop ingress
        sequence 90
    feature pbr mpls
        sequence 65
        key size limit 160
        key field mpls-inner-ip-tos
        action count drop redirect
        packet mpls ipv4 forwarding mpls
        packet mpls ipv6 forwarding mpls
        packet mpls non-ip forwarding mpls
    feature qos ip
        sequence 75
        key size limit 160
        key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
        action set-dscp set-policer set-tc
        packet ipv4 forwarding routed
        packet ipv4 forwarding routed multicast
        packet ipv4 mpls ipv4 forwarding mpls decap
        packet ipv4 mpls ipv6 forwarding mpls decap
        packet ipv4 non-vxlan forwarding routed decap
    feature qos ipv6
        sequence 70
        key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
        action set-dscp set-policer set-tc
        packet ipv6 forwarding routed
    feature traffic-policy port ipv4
        sequence 45
        key size limit 160
        key field dscp dst-ip-label ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control ttl
        action count drop redirect set-dscp set-tc
        packet ipv4 forwarding routed
    feature traffic-policy port ipv4 egress
        key size limit 160
        key field dscp dst-ip-label ip-frag ip-protocol l4-dst-port-label l4-src-port-label src-ip-label
        action count drop
        packet ipv4 forwarding routed
    feature traffic-policy port ipv6
        sequence 25
        key size limit 160
        key field dst-ipv6-label hop-limit ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
        action count drop redirect set-dscp set-tc
        packet ipv6 forwarding routed
    feature traffic-policy port ipv6 egress
        key size limit 160
        key field dscp dst-ipv6-label ipv6-next-header l4-dst-port-label l4-src-port-label src-ipv6-label
        action count drop
        packet ipv6 forwarding routed
    feature tunnel vxlan
        sequence 50
        key size limit 160
        packet ipv4 vxlan eth ipv4 forwarding routed decap
        packet ipv4 vxlan forwarding bridged decap
  system profile ancx
!
`

	aristaTcamProfileVrfSelectionExtended = `
hardware tcam
   profile vrf-selection-with-extended-hashing
      feature acl port ip
         sequence 45
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control ttl
         action count drop mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      feature acl port ip egress mpls-tunnelled-match
         sequence 95
      feature acl port ipv6
         sequence 25
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-ops-3b l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
      feature acl port ipv6 egress
         sequence 105
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      feature acl port mac
         sequence 55
         key size limit 160
         key field dst-mac ether-type src-mac
         action count drop mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 ipv6 forwarding routed decap
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      feature acl subintf ip
         sequence 40
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
         action count drop
         packet ipv4 forwarding routed
      feature acl subintf ipv6
         sequence 15
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop
         packet ipv6 forwarding routed
      feature acl vlan ip
         sequence 35
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
         action count drop
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan eth ipv4 forwarding routed decap
      feature acl vlan ipv6
         sequence 10
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop
         packet ipv6 forwarding routed
         packet ipv6 ipv6 forwarding routed decap
      feature acl vlan ipv6 egress
         sequence 20
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      feature counter lfib
         sequence 85
      feature forwarding-destination mpls
         sequence 100
      feature load-balance hash extended
         packet all-active
      feature mirror ip
         sequence 80
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror set-policer
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      feature mpls
         sequence 5
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      feature mpls pop ingress
         sequence 90
      feature pbr ip
         sequence 60
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control
         action count redirect
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      feature pbr ipv6
         sequence 30
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count redirect
         packet ipv6 forwarding routed
      feature pbr mpls
         sequence 65
         key size limit 160
         key field mpls-inner-ip-tos
         action count drop redirect
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      feature qos ip
         sequence 75
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action set-dscp set-policer set-tc
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      feature qos ipv6
         sequence 70
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action set-dscp set-policer set-tc
         packet ipv4 ipv6 forwarding routed decap
         packet ipv6 forwarding routed
      feature tunnel vxlan
         sequence 50
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      feature vrf selection
         port qualifier size 8 bits
	  !
	system profile vrf-selection-with-extended-hashing
`

	// Hardware init for devices whose secondary-default-lookup requires MDB profile id 2.
	nokiaSecondaryDefaultLookupGen2cp = `
platform resource-management mdb-profile id 2
system datapath secondary-default-lookup admin-state enable
`

	// Hardware init for devices that already boot on MDB profile id 1. Leave the profile
	// unchanged and only enable secondary-default-lookup.
	nokiaSecondaryDefaultLookupGen3 = `
system datapath secondary-default-lookup admin-state enable
`

	aristaOptimizeFIBAndCounters = `
   ip hardware fib hierarchical next-hop max-level 3
   ip hardware fib next-hop weight-deviation 2.0
   ip hardware fib programmed error action preserved
   hardware fec programmed all
   no hardware counter feature acl out ipv4
   no hardware counter feature acl in
   hardware counter feature ip-in-ip tunnel
   hardware counter feature ip out layer3
   hardware counter feature ip in layer3
   hardware counter feature route ipv4
   `

	aristaTcamProfilePolicyForwarding = `
hardware tcam
  	profile tcam-policy-forwarding
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         sequence 45
         key size limit 160
         key field dscp dst-ip-label ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control ttl
         action count drop redirect set-dscp set-tc set-ttl
         packet ipv4 forwarding routed
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         sequence 25
         key size limit 160
         key field dst-ipv6-label hop-limit ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
         action count drop redirect set-dscp set-tc set-ttl
         packet ipv6 forwarding routed
      !
   system profile tcam-policy-forwarding
    !
    hardware counter feature gre tunnel interface out
    !
    hardware counter feature traffic-policy in
    !
    hardware counter feature traffic-policy out
    !
    hardware counter feature route ipv4
    !
    hardware counter feature nexthop
    !
    `

	aristaTcamProfileCFM = `
      hardware tcam
   profile anPF
      system-rule overriding-action redirect
      !
      feature acl vlan ipv6 egress
         key field forwarding-type
         action count
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      !
      feature cfm
         packet ipv4 forwarding bridged
         packet ipv6 forwarding bridged
         packet non-ip forwarding bridged
      !
      feature flow tracking sampled ipv4
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip vlan vrf
         action count sample
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
      !
      feature interface-policing
         action count police-interface
         packet ipv4 forwarding routed
         packet ipv6 forwarding routed
      !
      feature l2-protocol forwarding
         key size limit 160
         key field dst-mac vlan-tag-format
         action redirect-to-cpu
         packet non-ip forwarding bridged
      !
      feature mirror ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature mpls pop ingress multicast
         packet mpls ipv4 forwarding mpls php
         packet mpls ipv6 forwarding mpls php
      !
      feature qos ip
         sequence 90
         port qualifier size 2 bits
         key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         port qualifier size 2 bits
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         port qualifier size 2 bits
         key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
         action count set-dscp set-policer set-tc
         packet ipv6 forwarding bridged
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         key field dscp dst-ip-label dst-mac ip-frag ip-fragment-offset ip-length ip-protocol ipv4-mc l4-dst-port l4-src-port src-ip-label src-mac tcp-control ttl
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-tc set-ttl
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet mpls ipv4 forwarding bridged
         packet mpls ipv4 forwarding mpls
         packet mpls ipv4 forwarding routed decap
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         key field dst-ipv6-label dst-mac hop-limit ipv6-length ipv6-mc ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-label src-mac tcp-control
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-tc set-ttl
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet mpls ipv6 forwarding bridged
         packet mpls ipv6 forwarding mpls
         packet mpls ipv6 forwarding routed decap
      !
      feature tunnel vxlan
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
   system profile anPF
   `
	aristaEnableAFTSummaries = `
   management api models
      !
      provider aft
         ipv4-unicast
         ipv6-unicast
         route-summary
   agent OpenConfig terminate
   `

	aristaNGPRTcamProfile = `
   hardware tcam
   profile ngpr
      feature acl port mac
         sequence 55
         key size limit 160
         key field dst-mac ether-type src-mac
         action count drop mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature forwarding-destination mpls
         sequence 100
      !
      feature mirror ip
         sequence 80
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror set-policer
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         sequence 5
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature pbr mpls
         sequence 65
         key size limit 160
         key field mpls-inner-ip-tos
         action count drop redirect
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature qos ip
         sequence 75
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count set-dscp set-tc set-unshared-policer
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 gue mpls ipv4 forwarding routed decap
         packet ipv4 gue mpls ipv6 forwarding routed decap
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         sequence 70
         key size limit 160
         key field ipv6-traffic-class
         action count set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding routed
         packet ipv6 gue mpls ipv4 forwarding routed decap
         packet ipv6 gue mpls ipv6 forwarding routed decap
      !
      feature qos mac
         key size limit 160
         key field ether-type forwarding-type ipv6-traffic-class mpls-traffic-class udf-32b-1 udf-32b-2 vlan
         action count set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy cpu ipv4
         sequence 1
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip tcp-control
         action count set-drop-precedence set-policer
      !
      feature traffic-policy cpu ipv6
         sequence 2
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count set-drop-precedence set-policer
      !
      feature traffic-policy port ipv4
         sequence 45
         key size limit 160
         key field dscp dst-ip-label icmp-type-code ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control ttl
         action count drop redirect set-dscp set-tc set-unshared-policer
         packet ipv4 forwarding routed
      !
      feature traffic-policy port ipv4 egress
         key size limit 160
         key field dscp dst-ip-label ip-frag ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control
         action count drop redirect set-tc
         packet ipv4 forwarding routed
         packet mpls ipv4 forwarding mpls
      !
      feature traffic-policy port ipv6
         sequence 25
         key size limit 160
         key field dst-ipv6-label dst-port icmp-type-code ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control hop-limit
         action count drop redirect set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding routed
      !
      feature traffic-policy port ipv6 egress
         key size limit 160
         key field dscp dst-ipv6-label ipv6-next-header l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
         action count drop redirect set-tc
         packet ipv6 forwarding routed
         packet mpls ipv6 forwarding mpls
      !
      feature tunnel vxlan
         sequence 50
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
   !
   system profile ngpr
   !
   !
   hardware counter feature gre tunnel interface out
   !
   hardware counter feature traffic-policy in
   !
   hardware counter feature traffic-policy out
   !
   hardware counter feature route ipv4
   !
   hardware counter feature nexthop
   `

	aristaTcamProfilePreserveTTL = `
      hardware tcam
      profile customProfile
         system-rule overriding-action redirect
         !
         feature cfm
            packet ipv4 forwarding bridged
            packet ipv6 forwarding bridged
            packet non-ip forwarding bridged
         !
         feature flow tracking sampled ipv4
            key size limit 160
            key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip vlan vrf
            action count sample
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
         !
         feature l2-protocol forwarding
            key size limit 160
            key field dst-mac vlan-tag-format
            action redirect-to-cpu
            packet non-ip forwarding bridged
         !
         feature mirror ip
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
            action count mirror
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
            packet ipv4 non-vxlan forwarding routed decap
         !
         feature mpls
            key size limit 160
            action drop redirect set-ecn
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet mpls ipv4 forwarding mpls
            packet mpls ipv6 forwarding mpls
            packet mpls non-ip forwarding mpls
         !
         feature mpls pop ingress
         !
         feature pbr ip
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control
            action count redirect
            packet ipv4 forwarding routed
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
         !
         feature pbr ipv6
            key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
            action count redirect
            packet ipv6 forwarding routed
         !
         feature pbr mpls
            key size limit 160
            key field mpls-inner-ip-tos
            action count drop redirect
            packet mpls ipv4 forwarding mpls
            packet mpls ipv6 forwarding mpls
            packet mpls non-ip forwarding mpls
         !
         feature qos ip
            sequence 90
            key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
            action count set-drop-precedence set-dscp set-policer set-tc
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
         !
         feature qos ipv6
            key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
            action count set-drop-precedence set-dscp set-policer set-tc
            packet ipv6 forwarding routed
         !
         feature qos mac
            key size limit 160
            key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
            action count set-policer set-tc
            packet ipv6 forwarding bridged
            packet mpls forwarding bridged decap
            packet mpls ipv4 forwarding mpls
            packet mpls ipv6 forwarding mpls
            packet mpls non-ip forwarding mpls
            packet non-ip forwarding bridged
         !
         feature traffic-policy port ipv4
            port qualifier size 12 bits
            key field dscp dst-ip-label dst-mac ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port l4-src-port src-ip-label src-mac tcp-control ttl
            action count drop redirect set-dscp set-tc set-ttl
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet mpls ipv4 forwarding bridged
            packet mpls ipv4 forwarding mpls
            packet mpls ipv4 forwarding routed decap
         !
         feature traffic-policy port ipv6
            port qualifier size 12 bits
            key field dst-ipv6-label dst-mac hop-limit ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-label src-mac tcp-control
            action count drop redirect set-dscp set-tc set-ttl
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv6 forwarding bridged
            packet ipv6 forwarding routed
            packet ipv6 forwarding routed decap
            packet mpls ipv6 forwarding bridged
            packet mpls ipv6 forwarding mpls
            packet mpls ipv6 forwarding routed decap
         !
         feature tunnel vxlan
            key size limit 160
            packet ipv4 vxlan eth ipv4 forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
      system profile customProfile
   !
   `
	aristaQOSTcamIn = `
   hardware counter feature qos in
   !
   `

	aristaTCAMACLCounters = `
   hardware tcam
   profile aclCounters
      feature acl port ip
         sequence 45
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control ttl
         action count drop mirror snoop
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      feature acl port ip egress mpls-tunnelled-match
         sequence 95
      feature acl port ipv6
         sequence 25
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-ops-3b l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror snoop
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
      feature acl port ip egress
        sequence 125
        key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
        action count drop mirror snoop
        packet ipv4 forwarding bridged
        packet ipv4 forwarding routed
      feature acl port ipv6 egress
         sequence 105
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror snoop
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      feature acl port mac
         sequence 55
         key size limit 160
         key field dst-mac ether-type src-mac
         action count drop mirror snoop
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      feature acl subintf ip
         sequence 40
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
         action count drop
         packet ipv4 forwarding routed
      feature acl subintf ipv6
         sequence 15
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop
         packet ipv6 forwarding routed
      feature acl vlan ip
         sequence 35
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
         action count drop
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan eth ipv4 forwarding routed decap
      feature acl vlan ipv6
         sequence 10
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop
         packet ipv6 forwarding routed
         packet ipv6 ipv6 forwarding routed decap
      feature acl vlan ipv6 egress
         sequence 20
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count drop mirror
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      feature counter lfib
         sequence 85
      feature forwarding-destination mpls
         sequence 100
      feature mirror ip
         sequence 80
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror set-policer
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      feature mpls
         sequence 5
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      feature mpls pop ingress
         sequence 90
      feature pbr ip
         sequence 60
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control
         action count redirect
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      feature pbr ipv6
         sequence 30
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count redirect
         packet ipv6 forwarding routed
      feature pbr mpls
         sequence 65
         key size limit 160
         key field mpls-inner-ip-tos
         action count drop redirect
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      feature qos ip
         sequence 75
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action set-dscp set-policer set-tc
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      feature qos ipv6
         sequence 70
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action set-dscp set-policer set-tc
         packet ipv6 forwarding routed
      feature tunnel vxlan
         sequence 50
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
	  !
	system profile aclCounters
   !
    hardware counter feature acl in units packets
   !
   hardware counter feature acl out ipv4 units packets
   !
   hardware counter feature acl out ipv6 units packets 
   !
   `

	aristaIngressARP = `
   hardware tcam
   profile ingress-arp
      feature acl port mac
         sequence 55
         key size limit 160
         key field dst-mac ether-type src-mac
         action count drop mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet ipv6 forwarding routed multicast
         packet ipv6 ipv6 forwarding routed decap
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature forwarding-destination mpls
         sequence 100
      !
      feature mirror ip
         sequence 80
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror set-policer
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         sequence 5
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature pbr mpls
         sequence 65
         key size limit 160
         key field mpls-inner-ip-tos
         action count drop redirect
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature qos ip
         sequence 75
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count set-dscp set-tc set-unshared-policer
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         sequence 70
         key size limit 160
         key field ipv6-traffic-class
         action count set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         key field ether-type forwarding-type ipv6-traffic-class mpls-traffic-class udf-32b-1 udf-32b-2 vlan
         action count set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy cpu ipv4
         sequence 1
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip tcp-control
         action count set-drop-precedence set-policer
      !
      feature traffic-policy cpu ipv6
         sequence 2
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count set-drop-precedence set-policer
      !
      feature traffic-policy port ipv4
         sequence 45
         key size limit 160
         key field dscp dst-ip-label icmp-type-code ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control ttl
         action count drop redirect set-dscp set-tc set-unshared-policer
         packet ipv4 forwarding routed
      !
      feature traffic-policy port ipv4 egress
         key size limit 160
         key field dscp dst-ip-label ip-frag ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control
         action count drop redirect set-tc
         packet ipv4 forwarding routed
         packet mpls ipv4 forwarding mpls
      !
      feature traffic-policy port ipv6
         sequence 25
         key size limit 160
         key field dst-ipv6-label icmp-type-code ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
         action count drop redirect set-dscp set-tc set-unshared-policer
         packet ipv6 forwarding routed
      !
      feature traffic-policy port ipv6 egress
         key size limit 160
         key field dscp dst-ipv6-label ipv6-next-header l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
         action count drop redirect set-tc
         packet ipv6 forwarding routed
         packet mpls ipv6 forwarding mpls
      !
      feature tunnel vxlan
         sequence 50
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
   system profile ingress-arp
   !
   `

	aristaAnPF = `
   management api models
   provider smash
      path flexCounters/counterTable/Nexthop 
      path routing/nexthopgroup/entrystatus
      path tunnel/nexthop
      
   hardware tcam
  
   !
   profile anPF-Customer-tcam
      system-rule overriding-action redirect
      !
      feature acl vlan ipv6 egress
         key field forwarding-type
         action count
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      !
      feature cfm
         packet ipv4 forwarding bridged
         packet ipv6 forwarding bridged
         packet non-ip forwarding bridged
      !
      feature flow tracking sampled ipv4
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip vlan vrf
         action count sample
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
      !
      feature interface-policing
         action count police-interface
         packet ipv4 forwarding routed
         packet ipv6 forwarding routed
      !
      feature l2-protocol forwarding
         key size limit 160
         key field dst-mac vlan-tag-format
         action redirect-to-cpu
         packet non-ip forwarding bridged
      !
      feature mirror ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature mpls pop ingress multicast
         packet mpls ipv4 forwarding mpls php
         packet mpls ipv6 forwarding mpls php
      !
      feature qos ip
         sequence 90
         port qualifier size 2 bits
         key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         port qualifier size 2 bits
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         port qualifier size 2 bits
         key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
         action count set-dscp set-policer set-tc
         packet ipv6 forwarding bridged
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         key field dscp dst-ip-label dst-mac ip-frag ip-fragment-offset ip-length ip-protocol ipv4-mc l4-dst-port l4-src-port src-ip-label src-mac tcp-control ttl
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-tc set-ttl
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet mpls ipv4 forwarding bridged
         packet mpls ipv4 forwarding mpls
         packet mpls ipv4 forwarding routed decap
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         key field dst-ipv6-label dst-mac hop-limit ipv6-length ipv6-mc ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-label src-mac tcp-control
         action copy-ttl count drop redirect set-dscp set-fwd-layer-index set-tc set-ttl
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet mpls ipv6 forwarding bridged
         packet mpls ipv6 forwarding mpls
         packet mpls ipv6 forwarding routed decap
   !
   profile anPF-Final
      system-rule overriding-action redirect
      !
      feature acl vlan ipv6 egress
         key field forwarding-type
         action count
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
      !
      feature cfm
         packet ipv4 forwarding bridged
         packet ipv6 forwarding bridged
         packet non-ip forwarding bridged
      !
      feature flow tracking sampled ipv4
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip vlan vrf
         action count sample
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
      !
      feature interface-policing
         action count police-interface
         packet ipv4 forwarding routed
         packet ipv6 forwarding routed
      !
      feature l2-protocol forwarding
         key size limit 160
         key field dst-mac vlan-tag-format
         action redirect-to-cpu
         packet non-ip forwarding bridged
      !
      feature mirror ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature mpls pop ingress multicast
         packet mpls ipv4 forwarding mpls php
         packet mpls ipv6 forwarding mpls php
      !
      feature qos ip
         sequence 90
         port qualifier size 6 bits
         key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature qos ipv6
         port qualifier size 6 bits
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         port qualifier size 6 bits
         key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
         action count set-dscp set-policer set-tc
         packet ipv6 forwarding bridged
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         key field dscp dst-ip dst-mac ether-type ip-frag ip-fragment-offset ip-length ip-protocol ip-type ipv4-mc l4-dst-port l4-src-port src-ip src-mac tcp-control ttl
         action copy-ttl count drop drop-pseudowire redirect set-fwd-layer-index set-policer set-ttl
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet mpls ipv4 forwarding bridged
         packet mpls ipv4 forwarding mpls
         packet mpls ipv4 forwarding routed decap
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         key field dst-mac hop-limit ipv6-length ipv6-mc ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-mac tcp-control
         action copy-ttl count drop drop-pseudowire redirect set-fwd-layer-index set-policer set-ttl
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet mpls ipv6 forwarding bridged
         packet mpls ipv6 forwarding mpls
         packet mpls ipv6 forwarding routed decap
   !
   profile anPF-final
   !
   system profile anPF-Customer-tcam
   `
	aristaAnpfTcamProfile = `
hardware tcam
   profile anPF
      system-rule overriding-action redirect
      !
      feature cfm
         packet ipv4 forwarding bridged
         packet ipv6 forwarding bridged
         packet non-ip forwarding bridged
      !
      feature flow tracking sampled ipv4
         key size limit 160
         key field dst-ip ip-frag ip-protocol l4-dst-port l4-src-port src-ip vlan vrf
         action count sample
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
      !
      feature l2-protocol forwarding
         key size limit 160
         key field dst-mac vlan-tag-format
         action redirect-to-cpu
         packet non-ip forwarding bridged
      !
      feature mirror ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
         action count mirror
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 non-vxlan forwarding routed decap
      !
      feature mpls
         key size limit 160
         action drop redirect set-ecn
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature mpls pop ingress
      !
      feature pbr ip
         key size limit 160
         key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control
         action count redirect
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      !
      feature pbr ipv6
         key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
         action count redirect
         packet ipv6 forwarding routed
      !
      feature pbr mpls
         key size limit 160
         key field mpls-inner-ip-tos
         action count drop redirect
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
      !
      feature qos ip
         sequence 90
         key field dscp dst-ip forwarding-type ip-frag ip-protocol l4-dst-port l4-ops-7b l4-src-port outer-vlan-id src-ip tcp-control vlan-tag-format
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 forwarding routed multicast
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
      !
      feature qos ipv6
         key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
         action count set-drop-precedence set-dscp set-policer set-tc
         packet ipv6 forwarding routed
      !
      feature qos mac
         key size limit 160
         key field forwarding-type ipv6-traffic-class mpls-traffic-class vlan
         action count set-policer set-tc
         packet ipv6 forwarding bridged
         packet mpls forwarding bridged decap
         packet mpls ipv4 forwarding mpls
         packet mpls ipv6 forwarding mpls
         packet mpls non-ip forwarding mpls
         packet non-ip forwarding bridged
      !
      feature traffic-policy port ipv4
         port qualifier size 12 bits
         key field dscp dst-ip-label dst-mac ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port l4-src-port src-ip-label src-mac tcp-control ttl
         action count drop redirect set-dscp set-tc set-ttl
         packet ipv4 forwarding bridged
         packet ipv4 forwarding routed
         packet ipv4 mpls ipv4 forwarding mpls decap
         packet ipv4 non-vxlan forwarding routed decap
         packet mpls ipv4 forwarding bridged
         packet mpls ipv4 forwarding mpls
         packet mpls ipv4 forwarding routed decap
      !
      feature traffic-policy port ipv6
         port qualifier size 12 bits
         key field dst-ipv6-label dst-mac hop-limit ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-label src-mac tcp-control
         action count drop redirect set-dscp set-tc set-ttl
         packet ipv4 mpls ipv6 forwarding mpls decap
         packet ipv6 forwarding bridged
         packet ipv6 forwarding routed
         packet ipv6 forwarding routed decap
         packet mpls ipv6 forwarding bridged
         packet mpls ipv6 forwarding mpls
         packet mpls ipv6 forwarding routed decap
      !
      feature tunnel vxlan
         key size limit 160
         packet ipv4 vxlan eth ipv4 forwarding routed decap
         packet ipv4 vxlan forwarding bridged decap
   !
   system profile anPF
   `
	aristaTcamEgressURPF = `
   hardware tcam
   profile urpf
         feature acl port ip
            sequence 45
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control ttl
            action count drop mirror
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet ipv4 vxlan eth ipv4 forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
         !
         feature acl port ip egress mpls-tunnelled-match
            sequence 95
         !
         feature acl port ipv6
            sequence 25
            key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-ops-3b l4-src-port src-ipv6-high src-ipv6-low tcp-control
            action count drop mirror
            packet ipv6 forwarding bridged
            packet ipv6 forwarding routed
            packet ipv6 forwarding routed multicast
            packet ipv6 ipv6 forwarding routed decap
         !
         feature acl port ipv6 egress
            sequence 105
            key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
            action count drop mirror
            packet ipv6 forwarding bridged
            packet ipv6 forwarding routed
         !
         feature acl port mac
            sequence 55
            key size limit 160
            key field dst-mac ether-type src-mac
            action count drop mirror
            packet ipv4 forwarding bridged
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
            packet ipv6 forwarding bridged
            packet ipv6 forwarding routed
            packet ipv6 forwarding routed decap
            packet ipv6 forwarding routed multicast
            packet ipv6 ipv6 forwarding routed decap
            packet mpls forwarding bridged decap
            packet mpls ipv4 forwarding mpls
            packet mpls ipv6 forwarding mpls
            packet mpls non-ip forwarding mpls
            packet non-ip forwarding bridged
         !
         feature acl subintf ip
            sequence 40
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
            action count drop
            packet ipv4 forwarding routed
         !
         feature acl subintf ipv6
            sequence 15
            key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
            action count drop
            packet ipv6 forwarding routed
         !
         feature acl vlan ip
            sequence 35
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops-18b l4-src-port src-ip tcp-control ttl
            action count drop
            packet ipv4 forwarding routed
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
            packet ipv4 vxlan eth ipv4 forwarding routed decap
         !
         feature acl vlan ipv6
            sequence 10
            key field dst-ipv6 ipv6-next-header l4-dst-port l4-src-port src-ipv6-high src-ipv6-low tcp-control
            action count drop
            packet ipv6 forwarding routed
            packet ipv6 ipv6 forwarding routed decap
         !
         feature acl vlan ipv6 egress
            sequence 20
            key field dst-ipv6 forwarding-type ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
            action count drop mirror
            packet ipv6 forwarding bridged
            packet ipv6 forwarding routed
         !
         feature counter lfib
            sequence 85
         !
         feature forwarding-destination mpls
            sequence 100
         !
         feature mpls
            sequence 5
            key size limit 160
            action drop redirect set-ecn
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet mpls ipv4 forwarding mpls
            packet mpls ipv6 forwarding mpls
            packet mpls non-ip forwarding mpls
         !
         feature mpls pop ingress
            sequence 90
         !
         feature qos ip
            sequence 75
            key size limit 160
            key field dscp dst-ip ip-frag ip-protocol l4-dst-port l4-ops l4-src-port src-ip tcp-control
            action set-dscp set-policer set-tc
            packet ipv4 forwarding routed
            packet ipv4 forwarding routed multicast
            packet ipv4 mpls ipv4 forwarding mpls decap
            packet ipv4 mpls ipv6 forwarding mpls decap
            packet ipv4 non-vxlan forwarding routed decap
         !
         feature qos ipv6
            sequence 70
            key field dst-ipv6 ipv6-next-header ipv6-traffic-class l4-dst-port l4-src-port src-ipv6-high src-ipv6-low
            action set-dscp set-policer set-tc
            packet ipv6 forwarding routed
         !
         feature traffic-policy port ipv4
            sequence 45
            key size limit 160
            key field dscp dst-ip-label ip-frag ip-fragment-offset ip-length ip-protocol l4-dst-port-label l4-src-port-label src-ip-label tcp-control ttl
            action count drop redirect set-dscp set-tc set-ttl
            packet ipv4 forwarding routed
         !
         feature traffic-policy port ipv6
            sequence 25
            key size limit 160
            key field dst-ipv6-label hop-limit ipv6-length ipv6-next-header ipv6-traffic-class l4-dst-port-label l4-src-port-label src-ipv6-label tcp-control
            action count drop redirect set-dscp set-tc set-ttl
            packet ipv6 forwarding routed
         !
         feature tunnel vxlan
            sequence 50
            key size limit 160
            packet ipv4 vxlan eth ipv4 forwarding routed decap
            packet ipv4 vxlan forwarding bridged decap
         !
      system profile urpf
   `
)

const aristaHierarchicalFIB = `
router general
   rib fib fec hierarchical resolution
!
   `

const aristaVrfSelectionDecap = `
vrf selection policy
   next-hop decapsulation vrf
!
`

const aristaVrfSelectionFallbackDecap = `
vrf selection policy
   next-hop fallback decapsulation vrf
!
`

const ciscoHighScale = `no hw-module profile cef cbf forward-class-list 0 5
no hw-module profile cef sropt enable
no hw-module profile cef dark-bw enable
no hw-module profile cef te-tunnel highscale-no-ldp-over-te
no hw-module profile route scale ipv6-unicast connected-prefix high
hw-module profile cef hash ip-field-duplication
hw-module profile pbr vrf-redirect
hw-module profile qos qos-stats-push-collection
hw-module profile cef iptunnel scale
hw-module profile npu-compatibility Q200
hw-module local-station-mac 0010.0010.0010`

const aristaLoadBalanceHashReset = `load-balance policies
   load-balance sand profile default
      default ecmp hash seed
      default ecmp hash polynomial
      default port-channel hash seed
      default port-channel hash polynomial
`

const aristaLoadBalanceHashPerturb = `load-balance policies
   load-balance sand profile default
      ecmp hash seed %d
      ecmp hash polynomial %d
      port-channel hash seed %d
      port-channel hash polynomial %d
`

const nokiaLoadBalanceHashReset = "system load-balancing hash-options hash-seed generate-from-mac"

const nokiaLoadBalanceHashPerturb = "system load-balancing hash-options hash-seed %d"

// juniperLoadBalanceHashReset deletes the explicit ECMP/LAG hash-seed under
// forwarding-options enhanced-hash-key so Junos reverts to deriving the seed
// from the chassis MAC address without disturbing sibling enhanced-hash-key
// stanzas.
const juniperLoadBalanceHashReset = `forwarding-options {
    enhanced-hash-key {
        delete: hash-seed;
    }
}
`

// juniperLoadBalanceHashPerturb sets an explicit ECMP/LAG hash seed on Junos
// (Evolved) PTX platforms.
const juniperLoadBalanceHashPerturb = `forwarding-options {
    enhanced-hash-key {
        hash-seed %d;
    }
}
`

var juniperHashSeedRE = regexp.MustCompile(`\bhash-seed"?\s*:?\s*"?(\d+)\b`)

var (
	aristaTcamProfileMap = map[FeatureType]string{
		FeatureMplsTracking:              aristaTcamProfileMplsTracking,
		FeatureVrfSelectionExtended:      aristaTcamProfileVrfSelectionExtended,
		FeatureVrfSelectionDecap:         aristaVrfSelectionDecap,
		FeatureVrfSelectionFallbackDecap: aristaVrfSelectionFallbackDecap,
		FeaturePolicyForwarding:          aristaTcamProfilePolicyForwarding,
		FeatureEnableAFTSummaries:        aristaEnableAFTSummaries,
		FeatureNGPR:                      aristaNGPRTcamProfile,
		FeatureTTLPolicyForwarding:       aristaTcamProfilePreserveTTL,
		FeatureQOSIn:                     aristaQOSTcamIn,
		FeatureACLCounters:               aristaTCAMACLCounters,
		FeatureAnPF:                      aristaAnPF,
		FeatureIngressARP:                aristaIngressARP,
		FeatureOptimizeFIBAndCounters:    aristaOptimizeFIBAndCounters,
		FeatureCFM:                       aristaTcamProfileCFM,
		FeatureAnpf:                      aristaAnpfTcamProfile,
		FeatureHierarchicalFIB:           aristaHierarchicalFIB,
		FeatureLoadBalanceHashReset:      aristaLoadBalanceHashReset,
		FeatureLoadBalanceHashPerturb:    aristaLoadBalanceHashPerturb,
		FeatureEgressURPF:                aristaTcamEgressURPF,
	}

	// FeatureSecondaryDefaultLookup is intentionally not listed here: its MDB profile id depends
	// on the device and is selected at runtime by the secondary-default-lookup helper below.
	nokiaHardwareInitMap = map[FeatureType]string{
		FeatureLoadBalanceHashReset:   nokiaLoadBalanceHashReset,
		FeatureLoadBalanceHashPerturb: nokiaLoadBalanceHashPerturb,
	}

	ciscoHardwareInitMap = map[FeatureType]string{
		FeatureHighScale: ciscoHighScale,
	}

	juniperHardwareInitMap = map[FeatureType]string{
		FeatureLoadBalanceHashReset:   juniperLoadBalanceHashReset,
		FeatureLoadBalanceHashPerturb: juniperLoadBalanceHashPerturb,
	}
)

// JuniperLoadBalanceHashSeed queries the active enhanced-hash-key hash-seed on
// a Juniper DUT. It returns (seed, true) when an explicit hash-seed statement
// is configured, or (0, false) when unset (Junos derives the seed from the
// chassis MAC address).
func JuniperLoadBalanceHashSeed(t *testing.T, dut *ondatra.DUTDevice) (int, bool) {
	t.Helper()
	const showCmd = "show configuration forwarding-options enhanced-hash-key hash-seed"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var raw string
	var queried bool
	var lastErr error
	gnmiClient := dut.RawAPIs().GNMI(t)

	cliReq := &gpb.GetRequest{
		Path: []*gpb.Path{{
			Origin: "cli",
			Elem:   []*gpb.PathElem{{Name: showCmd}},
		}},
		Encoding: gpb.Encoding_ASCII,
	}
	if resp, err := gnmiClient.Get(ctx, cliReq); err == nil {
		queried = true
		for _, notif := range resp.GetNotification() {
			for _, upd := range notif.GetUpdate() {
				if s := upd.GetVal().GetAsciiVal(); s != "" {
					raw = s
					break
				}
			}
		}
	} else {
		lastErr = err
	}

	if !queried {
		for _, origin := range []string{"junos", "native", ""} {
			cfgReq := &gpb.GetRequest{
				Path: []*gpb.Path{{
					Origin: origin,
					Elem: []*gpb.PathElem{
						{Name: "configuration"},
						{Name: "forwarding-options"},
						{Name: "enhanced-hash-key"},
					},
				}},
				Type:     gpb.GetRequest_CONFIG,
				Encoding: gpb.Encoding_JSON_IETF,
			}
			resp, err := gnmiClient.Get(ctx, cfgReq)
			if err != nil {
				if strings.Contains(err.Error(), "code = NotFound") {
					queried = true
					break
				}
				lastErr = err
				continue
			}
			queried = true
			for _, notif := range resp.GetNotification() {
				for _, upd := range notif.GetUpdate() {
					if b := upd.GetVal().GetJsonIetfVal(); len(b) > 0 {
						raw = string(b)
						break
					}
					if b := upd.GetVal().GetJsonVal(); len(b) > 0 {
						raw = string(b)
						break
					}
				}
			}
			break
		}
	}

	if !queried {
		res, err := dut.RawAPIs().CLI(t).RunCommand(ctx, showCmd)
		if err != nil {
			t.Fatalf("Unable to query initial Juniper enhanced-hash-key hash-seed via gNMI or CLI: %v (last gNMI error: %v)", err, lastErr)
		}
		raw = res.Output()
	}

	if strings.TrimSpace(raw) == "" {
		return 0, false
	}
	m := juniperHashSeedRE.FindStringSubmatch(raw)
	if len(m) < 2 {
		return 0, false
	}
	seed, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("Unable to parse Juniper enhanced-hash-key hash-seed from %q: %v", raw, err)
	}
	return seed, true
}

func buildCliSetRequest(config string) *gpb.SetRequest {
	gpbSetRequest := &gpb.SetRequest{
		Update: []*gpb.Update{
			{
				Path: &gpb.Path{
					Origin: "cli",
					Elem:   []*gpb.PathElem{},
				},
				Val: &gpb.TypedValue{
					Value: &gpb.TypedValue_AsciiVal{
						AsciiVal: config,
					},
				},
			},
		},
	}
	return gpbSetRequest
}

func NewDUTHardwareInit(t *testing.T, dut *ondatra.DUTDevice, feature FeatureType) string {
	switch dut.Vendor() {
	case ondatra.ARISTA:
		if strings.ToLower(dut.Model()) == "ceos" {
			return ""
		}
		return aristaTcamProfileMap[feature]
	case ondatra.NOKIA:
		return nokiaHardwareInitMap[feature]
	case ondatra.CISCO:
		return ciscoHardwareInitMap[feature]
	case ondatra.JUNIPER:
		return juniperHardwareInitMap[feature]
	default:
		return ""
	}
}

// nokiaChassisTypeRE matches the "Chassis Type" line in the `show version` output.
var nokiaChassisTypeRE = regexp.MustCompile(`(?m)^Chassis Type\s*:\s*(.+?)\s*$`)

// NokiaChassisType returns the chassis type that the DUT reports in `show version`.
func NokiaChassisType(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	// Use the gNMI CLI origin so the command runs in the device CLI rather than the DUT's shell.
	resp := helpers.ExecuteShowCLI(t, dut, "show version")
	var sb strings.Builder
	for _, n := range resp.GetNotification() {
		for _, u := range n.GetUpdate() {
			sb.WriteString(u.GetVal().GetAsciiVal())
		}
	}
	out := sb.String()
	m := nokiaChassisTypeRE.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("Could not find 'Chassis Type' in show version output of %s:\n%s", dut.Name(), out)
	}
	return m[1]
}

// NokiaSecondaryDefaultLookupConfig returns the hardware init CLI that enables
// secondary-default-lookup for the DUT's chassis type, and whether a chassis reboot is required
// for it to take effect.
//   - Chassis types that require MDB profile id 2: the id differs from the default, so a reboot
//     is required.
//   - Chassis types that already boot on MDB profile id 1, including mixed hardware: the profile
//     is left unchanged and no reboot is required.
//
// Chassis types without a known profile mapping fail the test rather than guessing a profile id.
func NokiaSecondaryDefaultLookupConfig(t *testing.T, dut *ondatra.DUTDevice) (string, bool) {
	t.Helper()
	chassisType := strings.ToLower(NokiaChassisType(t, dut))
	switch {
	// Match mixed-hardware chassis types first: their names also contain the single-hardware name.
	case strings.Contains(chassisType, "gen2cp-3"):
		return nokiaSecondaryDefaultLookupGen3, false
	case strings.Contains(chassisType, "gen2cp"):
		return nokiaSecondaryDefaultLookupGen2cp, true
	case strings.Contains(chassisType, "gen3"):
		return nokiaSecondaryDefaultLookupGen3, false
	default:
		t.Fatalf("Unsupported chassis type %q on %s for secondary-default-lookup: no MDB profile mapping is known", chassisType, dut.Name())
		return "", false
	}
}

func PushDUTHardwareInitConfig(t *testing.T, dut *ondatra.DUTDevice, hardwareInitConf string) {
	if hardwareInitConf == "" {
		t.Logf("No hardware init config provided")
		return
	}
	gnmiClient := dut.RawAPIs().GNMI(t)
	t.Log("Pushing hardware init config")
	gpbSetRequest := buildCliSetRequest(hardwareInitConf)
	if _, err := gnmiClient.Set(context.Background(), gpbSetRequest); err != nil {
		t.Fatalf("Failed to set hardware init config: %v", err)
	}
}

// ConfigureLoadbalance configures baseline DUT settings across all platforms.
func ConfigureLoadbalance(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		if deviations.LoadBalancePolicyOCUnsupported(dut) {
			loadBalanceCliConfig := `
			load-balance policies
         load-balance sand profile default
		 	fields ipv4 outer dst-ip protocol src-ip
            fields ipv6 outer dst-ip flow-label next-header src-ip
            fields l4 outer dst-port src-port
            no fields mpls
            packet-type gue outer-ip
			`
			helpers.GnmiCLIConfig(t, dut, loadBalanceCliConfig)
		} else {
			// TODO: Implement OC commands once Load Balance Policy configuration is supported.
			// Currently, OC does not provide support for configuring Load Balance Policies.
			t.Log("Falling back to CLI since OC does not support Load Balance Policy configuration yet.")
		}
	default:
		t.Fatalf("Unsupported vendor: %v", dut.Vendor())
	}
}

// CreateVRFs creates multiple VRFs on the DUT in a single GNMI SetBatch. Returns a slice of all created VRF names (including the default NI).
func CreateVRFs(t *testing.T, dut *ondatra.DUTDevice, vrfBatch *gnmi.SetBatch, cfg VRFConfig) []string {
	t.Helper()
	droot := new(oc.Root)
	vrfs := []string{deviations.DefaultNetworkInstance(dut)}

	// DEFAULT NI
	ni := droot.GetOrCreateNetworkInstance(deviations.DefaultNetworkInstance(dut))
	ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_DEFAULT_INSTANCE

	gnmi.BatchUpdate(vrfBatch, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Config(), ni)

	// VRFs
	for i := 1; i <= cfg.VRFCount; i++ {
		name := fmt.Sprintf("VRF_%04d", i)
		vrfs = append(vrfs, name)
		ni := droot.GetOrCreateNetworkInstance(name)
		ni.Type = oc.NetworkInstanceTypes_NETWORK_INSTANCE_TYPE_L3VRF
		gnmi.BatchReplace(vrfBatch, gnmi.OC().NetworkInstance(name).Config(), ni)
	}

	return vrfs
}

func EnableHardwareCounters(t *testing.T, dut *ondatra.DUTDevice, feature string) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		counterCli := fmt.Sprintf(`
         hardware counter feature %s
         clear counters`, feature)
		helpers.GnmiCLIConfig(t, dut, counterCli)
	default:
		t.Fatalf("Unsupported vendor: %v", dut.Vendor())
	}
}

// BackUpConfig saves the current running configuration from the DUT into the specified file on local flash storage.
func BackUpConfig(t *testing.T, dut *ondatra.DUTDevice, fileName string) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		t.Logf("Saving running-config to flash:%s", fileName)
		cmd := fmt.Sprintf("copy running-config flash:%s", fileName)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cli, err := dut.RawAPIs().BindingDUT().DialCLI(ctx)
		if err != nil {
			t.Fatalf("BackUpConfig: SSH dial: %v", err)
		}
		if _, err := cli.RunCommand(ctx, cmd); err != nil {
			t.Fatalf("BackUpConfig: %v", err)
		}
	default:
		t.Fatalf("BackUpConfig: unsupported vendor %v", dut.Vendor())
	}
}

// RestoreRunningConfigCLI restores the DUT configuration using the specified file on local flash storage.
func RestoreRunningConfigCLI(t *testing.T, dut *ondatra.DUTDevice, fileName string) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		cmd := fmt.Sprintf("configure replace flash:%s", fileName)
		deadline := time.Now().Add(2 * time.Minute)
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cli, err := dut.RawAPIs().BindingDUT().DialCLI(ctx)
			if err != nil {
				cancel()
				if time.Now().After(deadline) {
					t.Fatalf("Timed out waiting for SSH during config restore: %v", err)
				}
				t.Logf("SSH not ready for config restore, retrying: %v", err)
				time.Sleep(15 * time.Second)
				continue
			}
			result, runErr := cli.RunCommand(ctx, cmd)
			cancel()
			if runErr == nil {
				output := result.Output()
				if strings.Contains(output, "system not yet initialized") {
					t.Logf("DUT not fully initialized yet, retrying config restore...")
					if time.Now().After(deadline) {
						t.Fatalf("Timed out waiting for DUT initialization: %v", output)
					}
					time.Sleep(15 * time.Second)
					continue
				}
				t.Logf("Successfully restored DUT config from flash:%s", fileName)
				return
			}
			errStr := runErr.Error()
			if strings.Contains(errStr, "system not yet initialized") {
				t.Logf("DUT not fully initialized yet, retrying config restore...")
				if time.Now().After(deadline) {
					t.Fatalf("Timed out waiting for DUT initialization: %v", errStr)
				}
				time.Sleep(15 * time.Second)
				continue
			}
			t.Fatalf("Failed to restore DUT config via SSH CLI: %v", errStr)
		}
	default:
		t.Fatalf("RestoreRunningConfigCLI: unsupported vendor %v", dut.Vendor())
	}
}

// ConfigureAnpfHardwareTcam configures ANPF hardware TCAM profile on the DUT.
func ConfigureAnpfHardwareTcam(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	switch dut.Vendor() {
	case ondatra.ARISTA:
		helpers.GnmiCLIConfig(t, dut, aristaAnpfTcamProfile)
	default:
		t.Fatalf("Unsupported vendor: %v", dut.Vendor())
	}
}
