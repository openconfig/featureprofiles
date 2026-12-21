// Copyright 2026 Google LLC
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

// Package tacacs_test implements SYS-3.1: AAA and TACACS+ Configuration
// Verification Test Suite, as specified in
// feature/system/aaa/tests/tacacs/README.md.
//
// File layout (in README order):
//
//  1. Flags and constants
//  2. TestMain / TestTacacs (subtest table)
//  3. Test environment setup
//  4. SYS-3.1.1 .. SYS-3.1.5 configuration subtests
//  5. SYS-3.1.6 TACACS+ EOF local fallback (setup, Steps 1-4, cleanup)
//  6. AAA configuration helpers
//  7. Verification helpers
//  8. Core file helpers (gnoi.file.File.Stat)
//  9. Process snapshot helpers
//  10. EOF server and SSH helpers
package tacacs_test

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/helpers"
	"github.com/openconfig/featureprofiles/internal/security/credz"
	fpb "github.com/openconfig/gnoi/file"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/binding"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// =============================================================================
// 1. Flags and constants
// =============================================================================

// Flags describing the testbed-provided TACACS+ "EOF server" used by
// SYS-3.1.6. The EOF server accepts a TACACS+ connection, reads the
// authentication START packet and closes the socket without sending a REPLY.
// It is provided by the testbed (container/VM on the management network, KNE
// pod, or lab server) rather than bound by the test runner, because
// unprivileged runners cannot bind privileged ports and proxied labs often do
// not allow the DUT to reach back into the runner.
var (
	eofServerIPv4 = flag.String("tacacs_eof_server_ipv4", "",
		"IPv4 address of the testbed-provided TACACS+ EOF server, reachable from the DUT. SYS-3.1.6 is skipped if empty.")
	eofServerIPv6 = flag.String("tacacs_eof_server_ipv6", "",
		"IPv6 address of the testbed-provided TACACS+ EOF server, reachable from the DUT. The SYS-3.1.6 IPv6 case is skipped if empty.")
	eofServerPort = flag.Uint("tacacs_eof_server_port", 4949,
		"TCP port of the TACACS+ EOF server. Defaults to an unprivileged port; 49 may be used where the deployment allows it.")
	eofServerStatusURL = flag.String("tacacs_eof_server_status_url", "",
		"HTTP URL returning, as a plain-text integer, the EOF server's count of connections on which a TACACS+ authentication START was received. "+
			"For an EOF server shared by several DUTs, the count must be filtered by the DUT's IPv4 source address. "+
			"Used for the IPv4 case, and for the IPv6 case unless --tacacs_eof_server_status_url_ipv6 is set. SYS-3.1.6 is skipped if empty.")
	eofServerStatusURLIPv6 = flag.String("tacacs_eof_server_status_url_ipv6", "",
		"HTTP URL like --tacacs_eof_server_status_url, used for the IPv6 case. For an EOF server shared by several DUTs, the count must be "+
			"filtered by the DUT's IPv6 source address. Defaults to --tacacs_eof_server_status_url.")
	eofServerEmbedded = flag.Bool("tacacs_eof_server_embedded", false,
		"Run the TACACS+ EOF server inside the test runner on --tacacs_eof_server_port instead of using a testbed-provided one. "+
			"--tacacs_eof_server_ipv4 (and optionally --tacacs_eof_server_ipv6) must then be the runner's addresses as reachable from the DUT; "+
			"the status URL flags are not used.")
)

// embeddedEOF is the EOF server started by the test when
// --tacacs_eof_server_embedded is set.
var embeddedEOF *eofServer

// Test environment setup: loopback addressing (RFC 5737 / RFC 3849).
const (
	loopbackIPv4    = "198.51.100.31"
	loopbackIPv4Len = 32
	loopbackIPv6    = "2001:db8:31::1"
	loopbackIPv6Len = 64
)

// SYS-3.1.1 local user.
const (
	testUser       = "testuser"
	nativeUserRole = "network-admin" // Used only with the set_native_user deviation.
)

// SYS-3.1.2 TACACS+ server. The README example address 192.168.1.1 is
// replaced with an RFC 5737 documentation address as required by the
// featureprofiles style guide (192.168.0.0/16 must not be used).
const (
	serverGroupName = "my_server_group"
	tacacsServer1   = "tacacs_server_1"
	tacacsServerIP  = "192.0.2.1"
	tacacsPort      = 49
	tacacsKey       = "tacacs_password"
	tacacsTimeout   = 4
)

// SYS-3.1.6 TACACS+ EOF test parameters.
const (
	eofGroupName  = "tacacs_eof_group"
	eofServerName = "tacacs_eof_server"
	eofTimeout    = 5

	sshSessions   = 5
	sshLoginLimit = 30 * time.Second
	// sshSessionCommand is a benign, vendor-neutral command used to open and
	// complete an SSH session channel.
	sshSessionCommand = "show version"
	sshProcessName    = "ssh"

	// Core dump settle window (Step 4).
	coreInitialWait  = 15 * time.Second
	corePollInterval = 5 * time.Second
	coreMaxWait      = 60 * time.Second
	maxCoreDirDepth  = 4

	// Processes started at least this long before the Step 2 baseline are
	// treated as long-running daemons.
	longRunningMinAge = 5 * time.Minute

	// Tolerance for start-time / boot-time comparisons. Some platforms derive
	// these values from "now - uptime", which jitters by a small amount
	// between reads without any restart.
	timeJitter = 5 * time.Second
	// Processes that started within this window after boot are treated as
	// system daemons for the disappearance check. Processes started later
	// (for example per-session CLI or management children) may legitimately
	// exit during the test.
	daemonStartWindow = 15 * time.Minute
	// The daemon disappearance check is skipped on a DUT that booted less
	// than this long ago, because boot-time one-shot processes may still be
	// running and exit during the test.
	minUptimeForDaemonCheck = 30 * time.Minute
	// minPlausibleEpochNanos guards against platforms that report boot-time
	// or start-time in a unit other than nanoseconds since epoch (~2001).
	minPlausibleEpochNanos = uint64(1e18)
	// maxStatusBodyBytes bounds the EOF server status response.
	maxStatusBodyBytes = 64
)

const stateTimeout = 2 * time.Minute

// tacacsSourceIPv4 is the loopback IPv4 address used as the TACACS+ source
// address in SYS-3.1.2, set by setupEnvironment.
var tacacsSourceIPv4 string

// Platform-specific core dump directories and file name patterns, matching
// the featureprofiles core file validator (internal/core).
var (
	coreDirByVendor = map[ondatra.Vendor]string{
		ondatra.JUNIPER: "/var/core/",
		ondatra.CISCO:   "/misc/disk1/",
		ondatra.NOKIA:   "/var/core/",
		ondatra.ARISTA:  "/var/core/",
	}
	coreFileByVendor = map[ondatra.Vendor]*regexp.Regexp{
		ondatra.JUNIPER: regexp.MustCompile(`\.tar\.gz$`),
		ondatra.CISCO:   regexp.MustCompile(`/misc/disk1(/coredumps)?/.*\bcore\b.*\.(?:gz|lz4|txt)$`),
		ondatra.NOKIA:   regexp.MustCompile(`/var/core/coredump-.*`),
		ondatra.ARISTA:  regexp.MustCompile(`/var/core/core.*`),
	}
)

// =============================================================================
// 2. TestMain / TestTacacs
// =============================================================================

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// TestTacacs runs every SYS-3.1 subtest in README order. Each subtest
// registers its own cleanup so that the DUT is restored to its baseline AAA
// configuration regardless of pass or fail.
func TestTacacs(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	// Test environment setup.
	tacacsSourceIPv4 = setupEnvironment(t, dut)
	// SYS-3.1.2's server-group is shared by SYS-3.1.2 to SYS-3.1.5; make sure
	// it is removed when the test ends.
	t.Cleanup(func() { removeServerGroup(t, dut, serverGroupName) })

	// The local user password is generated so that it satisfies password
	// complexity rules on every vendor and is safe to embed in a native CLI
	// command; the README value "password" is a placeholder.
	password := cliSafePassword(t)

	subtests := []struct {
		name string
		fn   func(t *testing.T, dut *ondatra.DUTDevice, password string)
	}{
		{"SYS-3.1.1 User Configuration Test", testUserConfiguration},
		{"SYS-3.1.2 TACACS+ Server Configuration Test", testTacacsServerConfiguration},
		{"SYS-3.1.3 AAA Authentication Configuration Test", testAuthenticationConfiguration},
		{"SYS-3.1.4 AAA Authorization Configuration Test", testAuthorizationConfiguration},
		{"SYS-3.1.5 AAA Accounting Configuration Test", testAccountingConfiguration},
		{"SYS-3.1.6 Local Fallback Authentication on Unexpected TACACS+ Server EOF", testLocalFallbackOnTacacsEOF},
	}
	for _, st := range subtests {
		t.Run(st.name, func(t *testing.T) { st.fn(t, dut, password) })
	}
}

// =============================================================================
// 3. Test environment setup
// =============================================================================

// setupEnvironment ensures the loopback interface has IPv4 and IPv6
// addresses and returns the loopback IPv4 address used as the TACACS+ source
// address in SYS-3.1.2. Addresses already configured on the loopback (for
// example lab management addresses) are reused, because some platforms allow
// only one primary IPv4 address per interface; only missing address families
// are added (IPv4 /32, IPv6 /64), and only the addresses (and default network
// instance assignment) this test adds are removed on cleanup. The loopback
// interface itself is never deleted. With the
// aaa_tacacs_server_name_source_address_unsupported deviation the source
// address is not used, so the loopback is not touched.
func setupEnvironment(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	if deviations.AAATacacsServerNameSourceAddressUnsupported(dut) {
		t.Log("Test environment setup: aaa_tacacs_server_name_source_address_unsupported: no TACACS+ source address is configured, so the loopback is not changed")
		return ""
	}
	lbName := netutil.LoopbackInterface(t, dut, 0)
	lbPath := gnmi.OC().Interface(lbName)
	orig, lbExisted := gnmi.LookupConfig(t, dut, lbPath.Config()).Val()
	var existingV4, existingV6 string
	if si := orig.GetSubinterface(0); si != nil {
		if v4 := si.GetIpv4(); v4 != nil {
			existingV4 = firstAddress(v4.Address)
		}
		if v6 := si.GetIpv6(); v6 != nil {
			existingV6 = firstAddress(v6.Address)
		}
	}
	if existingV4 != "" && existingV6 != "" {
		t.Logf("Test environment setup: reusing %s addresses %s and %s", lbName, existingV4, existingV6)
		return existingV4
	}

	lb := &oc.Interface{
		Name:        ygot.String(lbName),
		Description: ygot.String("SYS-3.1 loopback"),
		Type:        oc.IETFInterfaces_InterfaceType_softwareLoopback,
	}
	if deviations.InterfaceEnabled(dut) {
		lb.Enabled = ygot.Bool(true)
	}
	si := lb.GetOrCreateSubinterface(0)
	if existingV4 == "" {
		v4 := si.GetOrCreateIpv4()
		if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
			v4.Enabled = ygot.Bool(true)
		}
		v4.GetOrCreateAddress(loopbackIPv4).PrefixLength = ygot.Uint8(loopbackIPv4Len)
	}
	if existingV6 == "" {
		v6 := si.GetOrCreateIpv6()
		if deviations.InterfaceEnabled(dut) {
			v6.Enabled = ygot.Bool(true)
		}
		v6.GetOrCreateAddress(loopbackIPv6).PrefixLength = ygot.Uint8(loopbackIPv6Len)
	}

	assignToDefaultNI := !lbExisted && deviations.ExplicitInterfaceInDefaultVRF(dut)
	t.Cleanup(func() {
		// Remove only what this test added; never delete the loopback
		// interface container.
		if assignToDefaultNI {
			gnmi.Delete(t, dut, gnmi.OC().NetworkInstance(deviations.DefaultNetworkInstance(dut)).Interface(lbName+".0").Config())
		}
		if existingV4 == "" {
			gnmi.Delete(t, dut, lbPath.Subinterface(0).Ipv4().Address(loopbackIPv4).Config())
		}
		if existingV6 == "" {
			gnmi.Delete(t, dut, lbPath.Subinterface(0).Ipv6().Address(loopbackIPv6).Config())
		}
	})
	gnmi.Update(t, dut, lbPath.Config(), lb)
	if assignToDefaultNI {
		fptest.AssignToNetworkInstance(t, dut, lbName, deviations.DefaultNetworkInstance(dut), 0)
	}

	// Wait for added addresses to be reported in state before use.
	if existingV4 == "" {
		gnmi.Await(t, dut, lbPath.Subinterface(0).Ipv4().Address(loopbackIPv4).Ip().State(), stateTimeout, loopbackIPv4)
		existingV4 = loopbackIPv4
	}
	if existingV6 == "" {
		gnmi.Await(t, dut, lbPath.Subinterface(0).Ipv6().Address(loopbackIPv6).Ip().State(), stateTimeout, loopbackIPv6)
	}
	return existingV4
}

// firstAddress returns the lowest address key of an OC address map, or "" if
// it is empty.
func firstAddress[T any](addrs map[string]T) string {
	keys := make([]string, 0, len(addrs))
	for k := range addrs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// =============================================================================
// 4. SYS-3.1.1 .. SYS-3.1.5 configuration subtests
// =============================================================================

// testUserConfiguration implements SYS-3.1.1 User Configuration Test.
func testUserConfiguration(t *testing.T, dut *ondatra.DUTDevice, password string) {
	// SYS-3.1.1: create "testuser" with role SYSTEM_ROLE_ADMIN.
	configureLocalUser(t, dut, password)

	// SYS-3.1.1 verification: the user exists with the expected role.
	userPath := gnmi.OC().System().Aaa().Authentication().User(testUser)
	gnmi.Await(t, dut, userPath.Username().State(), stateTimeout, testUser)
	// The role is a union of an identity and a string; implementations may
	// report the admin role in either form.
	var lastRole oc.System_Aaa_Authentication_User_Role_Union
	if _, ok := gnmi.Watch(t, dut, userPath.Role().State(), stateTimeout, func(v *ygnmi.Value[oc.System_Aaa_Authentication_User_Role_Union]) bool {
		role, ok := v.Val()
		lastRole = role
		if deviations.AAAUserRoleStateOCIdentityUnsupported(dut) {
			// The platform reports a native role name; only presence is checked.
			return ok && role != nil
		}
		return ok && isAdminRole(role)
	}).Await(t); !ok {
		t.Errorf("SYS-3.1.1: %s state/role = %v, want SYSTEM_ROLE_ADMIN", testUser, lastRole)
	} else if deviations.AAAUserRoleStateOCIdentityUnsupported(dut) {
		t.Logf("SYS-3.1.1: aaa_user_role_state_oc_identity_unsupported: %s state/role reported as %v", testUser, lastRole)
	}

	// SYS-3.1.1 verification: a hashed password is reported in state. Only
	// checked when OC password leaves are valid (no set_native_user).
	if !deviations.SetNativeUser(dut) {
		if h, ok := gnmi.Lookup(t, dut, userPath.PasswordHashed().State()).Val(); !ok || h == "" {
			t.Errorf("SYS-3.1.1: %s state/password-hashed is not populated", testUser)
		}
	}
}

// isAdminRole reports whether a user role union is SYSTEM_ROLE_ADMIN, in
// either its identity or string form.
func isAdminRole(role oc.System_Aaa_Authentication_User_Role_Union) bool {
	switch r := role.(type) {
	case oc.E_AaaTypes_SYSTEM_DEFINED_ROLES:
		return r == oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN
	case oc.UnionString:
		return strings.HasSuffix(string(r), "SYSTEM_ROLE_ADMIN")
	}
	return false
}

// testTacacsServerConfiguration implements SYS-3.1.2 TACACS+ Server
// Configuration Test. The server-group is kept for SYS-3.1.3 to SYS-3.1.5,
// which use TACACS+ as a method; it is removed by removeServerGroup at the
// start of SYS-3.1.6 and at the end of TestTacacs.
func testTacacsServerConfiguration(t *testing.T, dut *ondatra.DUTDevice, _ string) {
	if deviations.AAAMultipleTacacsServerGroupsUnsupported(dut) {
		t.Skip("SYS-3.1.2: aaa_multiple_tacacs_server_groups_unsupported: the DUT allows only one TACACS server group, so the test server group cannot be added")
	}
	sgPath := gnmi.OC().System().Aaa().ServerGroup(serverGroupName)

	// SYS-3.1.2: TACACS+ server (address, port 49, key, timeout 4) with the
	// loopback IPv4 address as the source address of outgoing TACACS+ packets.
	// With aaa_tacacs_server_name_source_address_unsupported, the server name
	// and source address leaves are not configured or verified.
	nameAndSource := !deviations.AAATacacsServerNameSourceAddressUnsupported(dut)
	server := tacacsServer{
		address:   tacacsServerIP,
		port:      tacacsPort,
		secretKey: tacacsSecretKey(dut),
		timeout:   tacacsTimeout,
	}
	if nameAndSource {
		server.name = tacacsServer1
		server.sourceAddress = tacacsSourceIPv4
	} else {
		t.Log("SYS-3.1.2: aaa_tacacs_server_name_source_address_unsupported: server name and source-address not configured")
	}
	gnmi.Update(t, dut, sgPath.Config(), tacacsServerGroup(serverGroupName, server))

	// SYS-3.1.2 verification.
	srv := sgPath.Server(tacacsServerIP)
	gnmi.Await(t, dut, sgPath.Type().State(), stateTimeout, oc.AaaTypes_AAA_SERVER_TYPE_TACACS)
	gnmi.Await(t, dut, srv.Address().State(), stateTimeout, tacacsServerIP)
	gnmi.Await(t, dut, srv.Timeout().State(), stateTimeout, uint16(tacacsTimeout))
	gnmi.Await(t, dut, srv.Tacacs().Port().State(), stateTimeout, uint16(tacacsPort))
	if nameAndSource {
		gnmi.Await(t, dut, srv.Name().State(), stateTimeout, tacacsServer1)
		gnmi.Await(t, dut, srv.Tacacs().SourceAddress().State(), stateTimeout, tacacsSourceIPv4)
	}
	// The secret key is not verified in state: platforms either omit it,
	// report it hashed in a platform-specific form, or reject the path.
}

// removeServerGroup deletes a server-group configured by this test and
// verifies it is no longer present in configuration. A one-time read is used
// rather than a watch, because some implementations reject streaming
// subscriptions on configuration paths; gNMI Set is synchronous for
// configuration, so no wait is needed.
func removeServerGroup(t *testing.T, dut *ondatra.DUTDevice, name string) {
	t.Helper()
	sgPath := gnmi.OC().System().Aaa().ServerGroup(name)
	if _, ok := gnmi.LookupConfig(t, dut, sgPath.Config()).Val(); !ok {
		return
	}
	gnmi.Delete(t, dut, sgPath.Config())
	if _, ok := gnmi.LookupConfig(t, dut, sgPath.Config()).Val(); ok {
		t.Errorf("server-group %s still present in configuration after deletion", name)
	}
}

// testAuthenticationConfiguration implements SYS-3.1.3 AAA Authentication
// Configuration Test.
func testAuthenticationConfiguration(t *testing.T, dut *ondatra.DUTDevice, _ string) {
	if deviations.AAAAuthenticationMethodConfigUnsupported(dut) {
		t.Skip("SYS-3.1.3: aaa_authentication_method_config_unsupported: /system/aaa/authentication/config/authentication-method cannot be configured on this platform")
	}
	restoreAuthenticationMethodOnCleanup(t, dut)

	// SYS-3.1.3: TACACS+ primary, local fallback.
	want := []oc.System_Aaa_Authentication_AuthenticationMethod_Union{
		oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL,
		oc.AaaTypes_AAA_METHOD_TYPE_LOCAL,
	}
	setAuthenticationMethod(t, dut, want)

	// SYS-3.1.3 verification.
	if deviations.AAAAuthenticationMethodTacacsStateUnsupported(dut) {
		t.Skip("SYS-3.1.3: aaa_authentication_method_tacacs_state_unsupported: the TACACS+ method is not reported in authentication-method state; configuration applied, state verification skipped")
	}
	awaitAuthenticationMethod(t, dut, want)
}

// testAuthorizationConfiguration implements SYS-3.1.4 AAA Authorization
// Configuration Test.
func testAuthorizationConfiguration(t *testing.T, dut *ondatra.DUTDevice, _ string) {
	if deviations.AAAAuthorizationUnsupported(dut) {
		t.Skip("SYS-3.1.4: aaa_authorization_unsupported: /system/aaa/authorization is not supported on this platform")
	}
	authzPath := gnmi.OC().System().Aaa().Authorization()
	orig, existed := gnmi.LookupConfig(t, dut, authzPath.Config()).Val()
	t.Cleanup(func() {
		if existed {
			gnmi.Replace(t, dut, authzPath.Config(), orig)
			return
		}
		gnmi.Delete(t, dut, authzPath.Config())
	})

	// SYS-3.1.4: TACACS+ first, local fallback, for command and
	// configuration-mode events.
	//
	// TODO: The README prose says command authorization should use TACACS+
	// exclusively; openconfig-aaa has a single authorization-method list for
	// all events, so the README YAML ([TACACS_ALL, LOCAL] for both events) is
	// implemented here.
	events := []oc.E_AaaTypes_AAA_AUTHORIZATION_EVENT_TYPE{
		oc.AaaTypes_AAA_AUTHORIZATION_EVENT_TYPE_AAA_AUTHORIZATION_EVENT_COMMAND,
		oc.AaaTypes_AAA_AUTHORIZATION_EVENT_TYPE_AAA_AUTHORIZATION_EVENT_CONFIG,
	}
	authz := &oc.System_Aaa_Authorization{}
	authz.SetAuthorizationMethod([]oc.System_Aaa_Authorization_AuthorizationMethod_Union{
		oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL,
		oc.AaaTypes_AAA_METHOD_TYPE_LOCAL,
	})
	for _, ev := range events {
		authz.GetOrCreateEvent(ev)
	}
	gnmi.Update(t, dut, authzPath.Config(), authz)

	// SYS-3.1.4 verification.
	if _, ok := gnmi.Watch(t, dut, authzPath.AuthorizationMethod().State(), stateTimeout, func(v *ygnmi.Value[[]oc.System_Aaa_Authorization_AuthorizationMethod_Union]) bool {
		got, ok := v.Val()
		return ok && len(got) == 2 &&
			got[0] == oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL &&
			got[1] == oc.AaaTypes_AAA_METHOD_TYPE_LOCAL
	}).Await(t); !ok {
		t.Errorf("SYS-3.1.4: authorization-method state is not [TACACS_ALL, LOCAL]")
	}
	for _, ev := range events {
		gnmi.Await(t, dut, authzPath.Event(ev).EventType().State(), stateTimeout, ev)
	}
}

// testAccountingConfiguration implements SYS-3.1.5 AAA Accounting
// Configuration Test.
func testAccountingConfiguration(t *testing.T, dut *ondatra.DUTDevice, _ string) {
	if deviations.AAAAccountingUnsupported(dut) {
		t.Skip("SYS-3.1.5: aaa_accounting_unsupported: /system/aaa/accounting is not supported on this platform")
	}
	acctPath := gnmi.OC().System().Aaa().Accounting()
	orig, existed := gnmi.LookupConfig(t, dut, acctPath.Config()).Val()
	t.Cleanup(func() {
		if existed {
			gnmi.Replace(t, dut, acctPath.Config(), orig)
			return
		}
		gnmi.Delete(t, dut, acctPath.Config())
	})

	// SYS-3.1.5: TACACS+ accounting, START_STOP records for CLI commands and
	// login sessions.
	//
	// TODO: The README also mentions accounting for system event logs, which
	// has no AAA_ACCOUNTING_EVENT_TYPE in openconfig-aaa and is not part of the
	// README YAML; it is not implemented.
	events := []oc.E_AaaTypes_AAA_ACCOUNTING_EVENT_TYPE{
		oc.AaaTypes_AAA_ACCOUNTING_EVENT_TYPE_AAA_ACCOUNTING_EVENT_COMMAND,
		oc.AaaTypes_AAA_ACCOUNTING_EVENT_TYPE_AAA_ACCOUNTING_EVENT_LOGIN,
	}
	acct := &oc.System_Aaa_Accounting{}
	acct.SetAccountingMethod([]oc.System_Aaa_Accounting_AccountingMethod_Union{
		oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL,
	})
	for _, ev := range events {
		acct.GetOrCreateEvent(ev).SetRecord(oc.Event_Record_START_STOP)
	}
	gnmi.Update(t, dut, acctPath.Config(), acct)

	// SYS-3.1.5 verification.
	if _, ok := gnmi.Watch(t, dut, acctPath.AccountingMethod().State(), stateTimeout, func(v *ygnmi.Value[[]oc.System_Aaa_Accounting_AccountingMethod_Union]) bool {
		got, ok := v.Val()
		return ok && len(got) == 1 && got[0] == oc.AaaTypes_AAA_METHOD_TYPE_TACACS_ALL
	}).Await(t); !ok {
		t.Errorf("SYS-3.1.5: accounting-method state is not [TACACS_ALL]")
	}
	for _, ev := range events {
		gnmi.Await(t, dut, acctPath.Event(ev).EventType().State(), stateTimeout, ev)
		gnmi.Await(t, dut, acctPath.Event(ev).Record().State(), stateTimeout, oc.Event_Record_START_STOP)
	}
}

// =============================================================================
// 5. SYS-3.1.6 Local Fallback Authentication on Unexpected TACACS+ Server EOF
// =============================================================================

// eofCase is one address-family case of SYS-3.1.6.
type eofCase struct {
	name    string
	address string
	// statusURL is the EOF server status URL for this case. For a shared EOF
	// server, its count is filtered by the DUT's source address in the case's
	// address family. Unused with --tacacs_eof_server_embedded.
	statusURL string
}

// eofBaseline holds the SYS-3.1.6 Step 2 baseline state.
type eofBaseline struct {
	bootTime             uint64
	processes            processSnapshot
	sshListener          processInfo
	sshListenerFound     bool
	longRunningCutoff    uint64 // start-time (ns); older processes are long-running.
	daemonCutoff         uint64 // start-time (ns); processes started earlier are system daemons.
	sshCountersSupported bool
	accessAccepts        uint64
	accessRejects        uint64
	tacacsCounters       *oc.System_Aaa_ServerGroup_Server
	cores                coreSnapshot
	eofStatusURL         string
	eofConnections       uint64
	// daemonCheckEnabled is false when the DUT booted recently or reports
	// times in an unexpected unit.
	daemonCheckEnabled bool
	// processAgeChecksEnabled is false when the DUT reports times in an
	// unexpected unit.
	processAgeChecksEnabled bool
}

// testLocalFallbackOnTacacsEOF implements SYS-3.1.6.
func testLocalFallbackOnTacacsEOF(t *testing.T, dut *ondatra.DUTDevice, password string) {
	// SYS-3.1.6 Topology: the EOF server is testbed-provided. The subtest is
	// skipped only when no EOF server is configured at all; a partial
	// configuration is a testbed error and fails the subtest.
	if !*eofServerEmbedded && *eofServerIPv4 == "" && *eofServerIPv6 == "" && *eofServerStatusURL == "" && *eofServerStatusURLIPv6 == "" {
		t.Skip("SYS-3.1.6 skipped: no TACACS+ EOF server configured (--tacacs_eof_server_ipv4 with --tacacs_eof_server_status_url, or --tacacs_eof_server_embedded)")
	}
	if deviations.AAAAuthenticationMethodConfigUnsupported(dut) {
		t.Skip("SYS-3.1.6: aaa_authentication_method_config_unsupported: the authentication-method list [\"tacacs_eof_group\", LOCAL] cannot be configured on this platform")
	}
	if *eofServerIPv4 == "" || (!*eofServerEmbedded && *eofServerStatusURL == "") {
		t.Fatalf("SYS-3.1.6: incomplete EOF server configuration: --tacacs_eof_server_ipv4 is required, plus --tacacs_eof_server_status_url unless --tacacs_eof_server_embedded is set (got ipv4=%q, status_url=%q, embedded=%v)", *eofServerIPv4, *eofServerStatusURL, *eofServerEmbedded)
	}
	if *eofServerStatusURLIPv6 != "" && *eofServerIPv6 == "" {
		t.Fatalf("SYS-3.1.6: incomplete EOF server configuration: --tacacs_eof_server_status_url_ipv6 is set but --tacacs_eof_server_ipv6 is not")
	}
	if *eofServerPort == 0 || *eofServerPort > 65535 {
		t.Fatalf("SYS-3.1.6: --tacacs_eof_server_port=%d is not a valid TCP port", *eofServerPort)
	}
	port := uint16(*eofServerPort)
	if *eofServerEmbedded {
		embeddedEOF = startEOFServer(t, port)
		t.Cleanup(func() { embeddedEOF.stop(); embeddedEOF = nil })
	}
	ipv4 := canonicalAddr(t, *eofServerIPv4, true)
	ipv6 := ""
	if *eofServerIPv6 != "" {
		ipv6 = canonicalAddr(t, *eofServerIPv6, false)
	}

	// SYS-3.1.6 Topology precondition: the EOF server must be the only TACACS+
	// server the DUT contacts, otherwise a pre-existing TACACS+ server may
	// answer first and the EOF condition is never exercised.
	removeServerGroup(t, dut, serverGroupName)
	verifyNoOtherTacacsServerGroups(t, dut)

	// SYS-3.1.6 Cleanup order (README): restore/delete authentication-method,
	// then delete tacacs_eof_group, then remove testuser. t.Cleanup is LIFO,
	// so cleanups are registered in reverse order.
	configureLocalUser(t, dut, password) // Cleanup 3 (runs last).
	sgPath := gnmi.OC().System().Aaa().ServerGroup(eofGroupName)
	t.Cleanup(func() { gnmi.Delete(t, dut, sgPath.Config()) }) // Cleanup 2.
	restoreAuthenticationMethodOnCleanup(t, dut)               // Cleanup 1 (runs first).

	// SYS-3.1.6 Configuration: server-group pointing to the IPv4 EOF server
	// (gNMI UPDATE) and authentication-method ["tacacs_eof_group", LOCAL]
	// (REPLACE scoped only to that leaf-list). /system/aaa is never replaced.
	//
	// TODO: For implementations that do not support a server-group name in
	// authentication-method, add a deviation that uses TACACS_ALL instead
	// (tacacs_eof_group is then the only TACACS+ server-group, enforced by
	// verifyNoOtherTacacsServerGroups above).
	// TODO: Add deviations, when a platform needs them, to disable TACACS+
	// server dead-time/hold-down for tacacs_eof_group and to set the TACACS+
	// network instance or source address (for example a management network
	// instance), as required by the README, and restore them in cleanup
	// after authentication-method and before deleting tacacs_eof_group.
	// Lab TACACS+ server-groups are never deleted or restored by this test:
	// the README requires the testbed to have none other than
	// tacacs_eof_group, which verifyNoOtherTacacsServerGroups enforces.
	gnmi.Update(t, dut, sgPath.Config(), eofServerGroup(dut, ipv4, port))
	wantMethods := []oc.System_Aaa_Authentication_AuthenticationMethod_Union{
		oc.UnionString(eofGroupName),
		oc.AaaTypes_AAA_METHOD_TYPE_LOCAL,
	}
	setAuthenticationMethod(t, dut, wantMethods)

	ipv6StatusURL := *eofServerStatusURLIPv6
	if ipv6StatusURL == "" {
		ipv6StatusURL = *eofServerStatusURL
		if ipv6 != "" && !*eofServerEmbedded {
			t.Log("SYS-3.1.6: --tacacs_eof_server_status_url_ipv6 not set; the IPv6 case uses --tacacs_eof_server_status_url, " +
				"which is only correct if that count is not filtered by the DUT's IPv4 source address")
		}
	}
	cases := []eofCase{
		{name: "IPv4 TACACS+ server", address: ipv4, statusURL: *eofServerStatusURL},
		{name: "IPv6 TACACS+ server", address: ipv6, statusURL: ipv6StatusURL},
	}
	current := ipv4
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.address == "" {
				t.Skip("SYS-3.1.6 Procedure (IPv6 TACACS+ server) skipped: --tacacs_eof_server_ipv6 not provided")
			}
			if tc.address != current {
				switchEOFServer(t, dut, current, tc.address, port)
				current = tc.address
			}
			runEOFProcedure(t, dut, password, tc, port, wantMethods)
		})
	}
}

// verifyNoOtherTacacsServerGroups enforces the SYS-3.1.6 testbed
// precondition that no TACACS+ server-group other than tacacs_eof_group is
// configured on the DUT. The test does not remove pre-existing lab TACACS+
// servers itself, because doing so can lock the test runner out of the DUT.
func verifyNoOtherTacacsServerGroups(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	var others []string
	// Configuration is checked rather than state, because some
	// implementations keep reporting a deleted server-group in state.
	for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().System().Aaa().ServerGroupAny().Config()) {
		sg, ok := v.Val()
		if !ok || sg.GetName() == eofGroupName || sg.GetType() != oc.AaaTypes_AAA_SERVER_TYPE_TACACS {
			continue
		}
		others = append(others, sg.GetName())
	}
	if len(others) > 0 {
		sort.Strings(others)
		t.Fatalf("SYS-3.1.6 testbed precondition not met: TACACS+ server-groups %v are configured on the DUT. "+
			"The EOF server must be the only TACACS+ server contacted; remove these groups from the testbed baseline for this test", others)
	}
}

// switchEOFServer implements the SYS-3.1.6 IPv6 procedure server swap:
// servers/server is keyed by address, so add the new entry, delete the
// previous one, and verify the previous entry is gone.
func switchEOFServer(t *testing.T, dut *ondatra.DUTDevice, prev, next string, port uint16) {
	t.Helper()
	sgPath := gnmi.OC().System().Aaa().ServerGroup(eofGroupName)
	// Add the new server before deleting the previous one so that the
	// server-group referenced by authentication-method is never empty.
	gnmi.Update(t, dut, sgPath.Config(), eofServerGroup(dut, next, port))
	gnmi.Delete(t, dut, sgPath.Server(prev).Config())
	if _, ok := gnmi.Watch(t, dut, sgPath.Server(prev).Address().State(), stateTimeout, func(v *ygnmi.Value[string]) bool {
		return !v.IsPresent()
	}).Await(t); !ok {
		t.Fatalf("SYS-3.1.6 IPv6: server entry %s still present in %s after deletion", prev, eofGroupName)
	}
}

// runEOFProcedure implements SYS-3.1.6 Steps 1-4 for one TACACS+ server
// address.
func runEOFProcedure(t *testing.T, dut *ondatra.DUTDevice, password string, tc eofCase, port uint16, wantMethods []oc.System_Aaa_Authentication_AuthenticationMethod_Union) {
	address := tc.address
	// Step 1 - Verify configuration, keyed by tacacs_eof_group and address.
	srv := gnmi.OC().System().Aaa().ServerGroup(eofGroupName).Server(address)
	gnmi.Await(t, dut, srv.Address().State(), stateTimeout, address)
	gnmi.Await(t, dut, srv.Timeout().State(), stateTimeout, uint16(eofTimeout))
	gnmi.Await(t, dut, srv.Tacacs().Port().State(), stateTimeout, port)
	if deviations.AAAAuthenticationMethodTacacsStateUnsupported(dut) {
		t.Log("SYS-3.1.6 Step 1: aaa_authentication_method_tacacs_state_unsupported: authentication-method state not verified; the EOF server connection count verifies TACACS+ is used")
	} else {
		awaitAuthenticationMethod(t, dut, wantMethods)
	}

	// Step 2 - Confirm the EOF server is listening, before recording the
	// baseline. The probe sends no TACACS+ data, so the EOF server does not
	// count it; probing before the baseline is only a test-side safeguard
	// that keeps it out of the Step 4 comparison.
	confirmEOFServerListening(t, address, port)

	// Step 2 - Record baseline state.
	base := recordEOFBaseline(t, dut, address, tc.statusURL)

	// Step 4 core dump check is deferred so that it always runs, even if an
	// SSH login or an earlier Step 4 validation fails.
	defer verifyNoNewCoreFiles(t, dut, base.cores)

	// Step 3 - Trigger the TACACS+ EOF condition.
	succeeded := triggerEOFLogins(t, dut, password, address, port)

	// Step 4 - Validate behavior.
	verifyEOFBehavior(t, dut, address, base, succeeded)
}

// recordEOFBaseline implements SYS-3.1.6 Step 2 - Record baseline state.
func recordEOFBaseline(t *testing.T, dut *ondatra.DUTDevice, address, statusURL string) eofBaseline {
	t.Helper()
	b := eofBaseline{eofStatusURL: statusURL}
	b.bootTime = gnmi.Get(t, dut, gnmi.OC().System().BootTime().State())
	b.processes = snapshotProcesses(t, dut)
	// Process age thresholds use the DUT's clock (current-datetime) so they
	// are comparable with the DUT-reported start-times.
	dutNow := dutCurrentTime(t, dut)
	b.longRunningCutoff = uint64(dutNow.Add(-longRunningMinAge).UnixNano())
	b.daemonCutoff = b.bootTime + uint64(daemonStartWindow.Nanoseconds())
	b.processAgeChecksEnabled = b.bootTime >= minPlausibleEpochNanos
	switch {
	case !b.processAgeChecksEnabled:
		t.Logf("SYS-3.1.6 Step 2: boot-time %d is not in nanoseconds since epoch; process age checks will be skipped", b.bootTime)
	case uint64(dutNow.UnixNano()) < b.bootTime+uint64(minUptimeForDaemonCheck.Nanoseconds()):
		t.Logf("SYS-3.1.6 Step 2: DUT booted less than %v ago; the daemon disappearance check will be skipped", minUptimeForDaemonCheck)
	default:
		b.daemonCheckEnabled = true
	}
	b.sshListener, b.sshListenerFound = oldestProcessMatching(b.processes, sshProcessName)
	if !deviations.SSHServerCountersUnsupported(dut) {
		c, ok := gnmi.Lookup(t, dut, gnmi.OC().System().SshServer().Counters().State()).Val()
		if ok && c.AccessAccepts != nil && c.AccessRejects != nil {
			b.sshCountersSupported = true
			b.accessAccepts, b.accessRejects = c.GetAccessAccepts(), c.GetAccessRejects()
		} else {
			t.Errorf("SYS-3.1.6 Step 2: /system/ssh-server/state/counters access-accepts and access-rejects are not reported; " +
				"set the ssh_server_counters_unsupported deviation if the platform does not support them")
		}
	}
	srv := gnmi.OC().System().Aaa().ServerGroup(eofGroupName).Server(address)
	if s, ok := gnmi.Lookup(t, dut, srv.State()).Val(); ok {
		b.tacacsCounters = s
	}
	b.cores, _ = listCoreFiles(t, dut)
	b.eofConnections = eofConnectionCount(t, statusURL)
	t.Logf("SYS-3.1.6 Step 2 baseline: boot-time=%d ssh-listener=%+v accepts=%d rejects=%d cores=%d eof-connections=%d",
		b.bootTime, b.sshListener, b.accessAccepts, b.accessRejects, len(b.cores), b.eofConnections)
	return b
}

// triggerEOFLogins implements SYS-3.1.6 Step 3: sequentially open
// sshSessions SSH sessions as testuser. Each login sends a TACACS+ START to the
// EOF server, which closes the connection without a REPLY; the DUT is
// expected to fall back to LOCAL. Returns the number of successful logins.
func triggerEOFLogins(t *testing.T, dut *ondatra.DUTDevice, password, address string, port uint16) int {
	t.Helper()
	t.Logf("SYS-3.1.6 Step 3: opening %d SSH sessions as %q with TACACS+ server %s:%d", sshSessions, testUser, address, port)
	succeeded := 0
	for i := 1; i <= sshSessions; i++ {
		if err := sshLogin(t, dut, password); err != nil {
			t.Errorf("SYS-3.1.6 Step 4: SSH login %d/%d as %q failed or exceeded %v: %v", i, sshSessions, testUser, sshLoginLimit, err)
			continue
		}
		succeeded++
	}
	return succeeded
}

// verifyEOFBehavior implements SYS-3.1.6 Step 4 (all checks except the core
// dump check, which is deferred in runEOFProcedure).
func verifyEOFBehavior(t *testing.T, dut *ondatra.DUTDevice, address string, base eofBaseline, succeeded int) {
	t.Helper()

	// Each SSH login completed successfully within sshLoginLimit.
	if succeeded != sshSessions {
		t.Errorf("SYS-3.1.6 Step 4: %d/%d SSH logins succeeded via LOCAL fallback, want %d", succeeded, sshSessions, sshSessions)
	}

	// EOF server observed at least sshSessions new connections relative to this
	// case's baseline.
	if got := eofConnectionCount(t, base.eofStatusURL); got < base.eofConnections+sshSessions {
		t.Errorf("SYS-3.1.6 Step 4: EOF server connection count is %d (baseline %d), want at least %d new connections (TACACS+ path not exercised)", got, base.eofConnections, sshSessions)
	}

	// SSH server counters, where supported.
	if base.sshCountersSupported {
		counters := gnmi.OC().System().SshServer().Counters()
		want := base.accessAccepts + sshSessions
		if _, ok := gnmi.Watch(t, dut, counters.AccessAccepts().State(), stateTimeout, func(v *ygnmi.Value[uint64]) bool {
			got, ok := v.Val()
			return ok && got >= want
		}).Await(t); !ok {
			t.Errorf("SYS-3.1.6 Step 4: ssh-server access-accepts did not reach %d (baseline %d + %d)", want, base.accessAccepts, sshSessions)
		}
		// access-rejects must stay unchanged (README). This assumes no other
		// SSH logins reach the DUT during the test and that the platform does
		// not count the client's initial "none" authentication probe.
		if got := gnmi.Get(t, dut, counters.AccessRejects().State()); got != base.accessRejects {
			t.Errorf("SYS-3.1.6 Step 4: ssh-server access-rejects changed from %d to %d, want unchanged", base.accessRejects, got)
		}
	}

	// TACACS+ server counters, where supported.
	verifyTacacsCounters(t, dut, address, base.tacacsCounters)

	// DUT responsive to gNMI and boot-time unchanged.
	if got := gnmi.Get(t, dut, gnmi.OC().System().BootTime().State()); !withinJitter(got, base.bootTime) {
		t.Errorf("SYS-3.1.6 Step 4: boot-time changed from %d to %d (more than %v), DUT rebooted", base.bootTime, got, timeJitter)
	}

	// Process stability.
	verifyProcessesStable(t, dut, base)
}

// verifyTacacsCounters checks, where supported, that connection-opens
// increased and at least one supported failure counter (connection-aborts,
// connection-closes, connection-failures or errors-received) increased. Counters may
// be updated asynchronously, so the server state is watched until the
// expected increases are observed. Only leaves reported in the baseline are
// checked.
func verifyTacacsCounters(t *testing.T, dut *ondatra.DUTDevice, address string, before *oc.System_Aaa_ServerGroup_Server) {
	t.Helper()
	if before == nil {
		t.Log("SYS-3.1.6 Step 4: TACACS+ server state not reported; skipping counter check")
		return
	}
	opensOK := before.ConnectionOpens != nil
	// Implementations may account a server-side EOF as an abort, a close, a
	// failure or a received error; any of them increasing is accepted.
	failLeaves := []struct {
		name   string
		before *uint64
		get    func(*oc.System_Aaa_ServerGroup_Server) *uint64
	}{
		{"connection-aborts", before.ConnectionAborts, func(a *oc.System_Aaa_ServerGroup_Server) *uint64 { return a.ConnectionAborts }},
		{"connection-closes", before.ConnectionCloses, func(a *oc.System_Aaa_ServerGroup_Server) *uint64 { return a.ConnectionCloses }},
		{"connection-failures", before.ConnectionFailures, func(a *oc.System_Aaa_ServerGroup_Server) *uint64 { return a.ConnectionFailures }},
		{"errors-received", before.ErrorsReceived, func(a *oc.System_Aaa_ServerGroup_Server) *uint64 { return a.ErrorsReceived }},
	}
	var supportedFail []string
	for _, l := range failLeaves {
		if l.before != nil {
			supportedFail = append(supportedFail, l.name)
		}
	}
	if !opensOK && len(supportedFail) == 0 {
		t.Log("SYS-3.1.6 Step 4: TACACS+ server counters not supported; skipping counter check")
		return
	}
	satisfied := func(a *oc.System_Aaa_ServerGroup_Server) bool {
		if opensOK && (a.ConnectionOpens == nil || a.GetConnectionOpens() <= before.GetConnectionOpens()) {
			return false
		}
		if len(supportedFail) == 0 {
			return true
		}
		for _, l := range failLeaves {
			if l.before != nil {
				if v := l.get(a); v != nil && *v > *l.before {
					return true
				}
			}
		}
		return false
	}
	last := before
	srv := gnmi.OC().System().Aaa().ServerGroup(eofGroupName).Server(address)
	if _, ok := gnmi.Watch(t, dut, srv.State(), stateTimeout, func(v *ygnmi.Value[*oc.System_Aaa_ServerGroup_Server]) bool {
		a, ok := v.Val()
		if !ok {
			return false
		}
		last = a
		return satisfied(a)
	}).Await(t); !ok {
		t.Errorf("SYS-3.1.6 Step 4: TACACS+ counters did not show the aborted sessions within %v (connection-opens %d -> %d; none of the supported failure counters %v increased: aborts %d -> %d, closes %d -> %d, failures %d -> %d, errors-received %d -> %d)",
			stateTimeout, before.GetConnectionOpens(), last.GetConnectionOpens(), supportedFail,
			before.GetConnectionAborts(), last.GetConnectionAborts(), before.GetConnectionCloses(), last.GetConnectionCloses(),
			before.GetConnectionFailures(), last.GetConnectionFailures(), before.GetErrorsReceived(), last.GetErrorsReceived())
	}
}

// verifyProcessesStable checks that the SSH server listener kept its PID and
// start-time, no process was restarted (PID reused), and no system daemon
// disappeared. A system daemon is a process that started within
// daemonStartWindow of boot and at least longRunningMinAge before the
// baseline; later processes (for example per-session CLI children) may exit
// legitimately. SSH-named processes other than the listener are excluded as
// they may be per-session children.
func verifyProcessesStable(t *testing.T, dut *ondatra.DUTDevice, base eofBaseline) {
	t.Helper()
	after := snapshotProcesses(t, dut)
	if base.sshListenerFound {
		got, ok := after[base.sshListener.pid]
		if !ok || !withinJitter(got.startTime, base.sshListener.startTime) {
			t.Errorf("SYS-3.1.6 Step 4: SSH server process %q (pid %d, start-time %d) crashed or restarted; now %+v (present=%v)",
				base.sshListener.name, base.sshListener.pid, base.sshListener.startTime, got, ok)
		}
	} else {
		t.Logf("SYS-3.1.6 Step 4: no process name containing %q reported; relying on the core file check", sshProcessName)
	}
	if !base.processAgeChecksEnabled {
		t.Log("SYS-3.1.6 Step 4: process age checks skipped; relying on the SSH listener and core file checks")
		return
	}
	if restarted := restartedProcesses(base.processes, after, base.longRunningCutoff); len(restarted) > 0 {
		t.Errorf("SYS-3.1.6 Step 4: processes restarted during the test:\n%s", strings.Join(restarted, "\n"))
	}
	if !base.daemonCheckEnabled {
		return
	}
	cutoff := base.longRunningCutoff
	if base.daemonCutoff < cutoff {
		cutoff = base.daemonCutoff
	}
	if gone := disappearedProcesses(base.processes, after, cutoff, sshProcessName); len(gone) > 0 {
		t.Errorf("SYS-3.1.6 Step 4: long-running processes disappeared during the test:\n%s", strings.Join(gone, "\n"))
	}
}

// verifyNoNewCoreFiles implements the SYS-3.1.6 Step 4 core dump check: wait
// for asynchronous core generation to settle, then require that no new (or
// rewritten) core file appeared relative to the Step 2 baseline.
func verifyNoNewCoreFiles(t *testing.T, dut *ondatra.DUTDevice, baseline coreSnapshot) {
	t.Helper()
	settled, ok := awaitCoreFilesSettled(t, dut)
	if !ok {
		t.Logf("SYS-3.1.6 Step 4: core file listing did not stabilize within %v; using the last listing", coreMaxWait)
	}
	if added := newCoreFiles(baseline, settled); len(added) > 0 {
		t.Errorf("SYS-3.1.6 Step 4: new core dump files found:\n%s", strings.Join(added, "\n"))
	}
}

// =============================================================================
// 6. AAA configuration helpers
// =============================================================================

// tacacsServer describes one TACACS+ server inside a server-group.
type tacacsServer struct {
	name          string
	address       string
	port          uint16
	secretKey     string
	timeout       uint16
	sourceAddress string
}

// tacacsServerGroup builds a TACACS+ server-group.
func tacacsServerGroup(name string, servers ...tacacsServer) *oc.System_Aaa_ServerGroup {
	sg := (&oc.System_Aaa{}).GetOrCreateServerGroup(name)
	sg.SetType(oc.AaaTypes_AAA_SERVER_TYPE_TACACS)
	for _, s := range servers {
		srv := sg.GetOrCreateServer(s.address)
		if s.name != "" {
			srv.SetName(s.name)
		}
		srv.SetTimeout(s.timeout)
		tac := srv.GetOrCreateTacacs()
		tac.SetPort(s.port)
		tac.SetSecretKey(s.secretKey)
		if s.sourceAddress != "" {
			tac.SetSourceAddress(s.sourceAddress)
		}
	}
	return sg
}

// eofServerGroup builds tacacs_eof_group with a single EOF server. As in
// SYS-3.1.2, the server name is not configured when the
// aaa_tacacs_server_name_source_address_unsupported deviation is set.
func eofServerGroup(dut *ondatra.DUTDevice, address string, port uint16) *oc.System_Aaa_ServerGroup {
	s := tacacsServer{
		address:   address,
		port:      port,
		secretKey: tacacsSecretKey(dut),
		timeout:   eofTimeout,
	}
	if !deviations.AAATacacsServerNameSourceAddressUnsupported(dut) {
		s.name = eofServerName
	}
	return tacacsServerGroup(eofGroupName, s)
}

// tacacsSecretKey returns the TACACS+ key to configure on the DUT: tacacsKey,
// or its Cisco type-7 encrypted form when the
// aaa_tacacs_secret_key_plaintext_unsupported deviation is set.
func tacacsSecretKey(dut *ondatra.DUTDevice) string {
	if deviations.AAATacacsSecretKeyPlaintextUnsupported(dut) {
		return ciscoType7(tacacsKey)
	}
	return tacacsKey
}

// ciscoType7Xlat is the fixed translation table of the reversible Cisco
// type-7 password encoding.
const ciscoType7Xlat = "dsfd;kfoA,.iyewrkldJKDHSUBsgvca69834ncxv9873254k;fg87"

// ciscoType7 returns the Cisco type-7 encrypted form of key with seed 2: the
// two-digit decimal seed followed by each byte of key XORed with the
// translation table (starting at the seed), as two uppercase hex digits.
func ciscoType7(key string) string {
	const seed = 2
	var b strings.Builder
	fmt.Fprintf(&b, "%02d", seed)
	for i := 0; i < len(key); i++ {
		fmt.Fprintf(&b, "%02X", key[i]^ciscoType7Xlat[(seed+i)%len(ciscoType7Xlat)])
	}
	return b.String()
}

// setAuthenticationMethod replaces only the
// /system/aaa/authentication/config/authentication-method leaf-list.
func setAuthenticationMethod(t *testing.T, dut *ondatra.DUTDevice, methods []oc.System_Aaa_Authentication_AuthenticationMethod_Union) {
	t.Helper()
	gnmi.Replace(t, dut, gnmi.OC().System().Aaa().Authentication().AuthenticationMethod().Config(), methods)
}

// restoreAuthenticationMethodOnCleanup records the current
// authentication-method and registers a cleanup that restores it, or deletes
// it if it was not set.
func restoreAuthenticationMethodOnCleanup(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	path := gnmi.OC().System().Aaa().Authentication().AuthenticationMethod()
	orig, existed := gnmi.LookupConfig(t, dut, path.Config()).Val()
	t.Cleanup(func() {
		if existed {
			gnmi.Replace(t, dut, path.Config(), orig)
			return
		}
		gnmi.Delete(t, dut, path.Config())
	})
}

// configureLocalUser creates testuser with role SYSTEM_ROLE_ADMIN and the
// given password, and registers a cleanup that removes it.
//
// By default the user is configured through
// /system/aaa/authentication/users/user/config. With the set_native_user
// deviation (for example when gNSI Credentialz is enabled and the OC
// password/password-hashed leaves are invalid), the password is set through
// gnsi.Credentialz.RotateAccountCredentials, or native CLI on Arista.
func configureLocalUser(t *testing.T, dut *ondatra.DUTDevice, password string) {
	t.Helper()
	userPath := gnmi.OC().System().Aaa().Authentication().User(testUser)
	if !deviations.SetNativeUser(dut) {
		// Restore a pre-existing testuser instead of deleting it.
		orig, existed := gnmi.LookupConfig(t, dut, userPath.Config()).Val()
		t.Cleanup(func() {
			if existed {
				gnmi.Replace(t, dut, userPath.Config(), orig)
				return
			}
			gnmi.Delete(t, dut, userPath.Config())
		})
		gnmi.Update(t, dut, userPath.Config(), &oc.System_Aaa_Authentication_User{
			Username: ygot.String(testUser),
			Password: ygot.String(password),
			Role:     oc.AaaTypes_SYSTEM_DEFINED_ROLES_SYSTEM_ROLE_ADMIN,
		})
		return
	}
	switch dut.Vendor() {
	case ondatra.ARISTA:
		t.Cleanup(func() { helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("no username %s", testUser)) })
		helpers.GnmiCLIConfig(t, dut, fmt.Sprintf("username %s privilege 15 role %s secret %s", testUser, nativeUserRole, password))
	default:
		// credz.SetupUser creates the user with its role via OC and registers
		// its own cleanup; the password is then set via gNSI Credentialz.
		credz.SetupUser(t, dut, testUser)
		credz.RotateUserPassword(t, dut, testUser, password, credz.GenerateVersion(), uint64(time.Now().Unix()))
	}
}

// =============================================================================
// 7. Verification helpers
// =============================================================================

// awaitAuthenticationMethod waits until
// /system/aaa/authentication/state/authentication-method equals want, in
// order.
func awaitAuthenticationMethod(t *testing.T, dut *ondatra.DUTDevice, want []oc.System_Aaa_Authentication_AuthenticationMethod_Union) {
	t.Helper()
	wantStr := methodStrings(want)
	var last []string
	path := gnmi.OC().System().Aaa().Authentication().AuthenticationMethod().State()
	if _, ok := gnmi.Watch(t, dut, path, stateTimeout, func(v *ygnmi.Value[[]oc.System_Aaa_Authentication_AuthenticationMethod_Union]) bool {
		got, ok := v.Val()
		last = methodStrings(got)
		return ok && cmp.Equal(last, wantStr)
	}).Await(t); !ok {
		t.Fatalf("authentication-method state = %v, want %v", last, wantStr)
	}
}

// methodStrings renders an authentication method list as strings.
func methodStrings(methods []oc.System_Aaa_Authentication_AuthenticationMethod_Union) []string {
	var out []string
	for _, m := range methods {
		switch v := m.(type) {
		case oc.UnionString:
			out = append(out, string(v))
		case oc.E_AaaTypes_AAA_METHOD_TYPE:
			out = append(out, v.String())
		default:
			out = append(out, fmt.Sprintf("%v", v))
		}
	}
	return out
}

// =============================================================================
// 8. Core file helpers (gnoi.file.File.Stat)
// =============================================================================

// coreFile is one core dump file on the DUT.
type coreFile struct {
	path         string
	size         uint64
	lastModified uint64 // Nanoseconds since epoch.
}

// coreSnapshot is a set of core dump files keyed by path.
type coreSnapshot map[string]coreFile

// listCoreFiles lists the platform-specific core dump directory using
// gnoi.file.File.Stat, traversing subdirectories recursively (for example
// /var/core/re0/ or /misc/disk1/coredumps/). It returns the core dump files
// (entries matching the platform core file pattern) and every file found,
// including files that do not (yet) match the pattern, such as a core still
// being written under a temporary name.
func listCoreFiles(t *testing.T, dut *ondatra.DUTDevice) (cores, all coreSnapshot) {
	t.Helper()
	root, ok := coreDirByVendor[dut.Vendor()]
	if !ok {
		t.Fatalf("no core dump directory defined for vendor %v", dut.Vendor())
	}
	pattern := coreFileByVendor[dut.Vendor()]
	client := dut.RawAPIs().GNOI(t).File()
	cores, all = coreSnapshot{}, coreSnapshot{}
	record := func(st *fpb.StatInfo) coreFile {
		f := coreFile{path: st.GetPath(), size: st.GetSize(), lastModified: st.GetLastModified()}
		all[f.path] = f
		return f
	}
	var walk func(path string, depth int)
	walk = func(path string, depth int) {
		resp, err := client.Stat(t.Context(), &fpb.StatRequest{Path: path})
		if err != nil {
			// An entry below the root can disappear between the parent listing
			// and this Stat (for example a temporary file renamed while a core
			// is being archived); skip it.
			if depth > 0 && status.Code(err) == codes.NotFound {
				return
			}
			t.Fatalf("gnoi.file.File.Stat(%q): %v", path, err)
		}
		for _, st := range resp.GetStats() {
			// Entries matching the core file pattern are recorded directly from
			// the parent listing, avoiding one Stat RPC per core file.
			if pattern.MatchString(st.GetPath()) {
				cores[st.GetPath()] = record(st)
				continue
			}
			// Stat on a regular file returns a single entry with the same path.
			if st.GetPath() == path {
				record(st)
				continue
			}
			// Any other entry may be a subdirectory.
			if depth < maxCoreDirDepth {
				walk(st.GetPath(), depth+1)
				continue
			}
			record(st)
		}
	}
	walk(root, 0)
	return cores, all
}

// awaitCoreFilesSettled waits for asynchronous core generation (for example
// .tar.gz or .core.gz archiving) to finish and returns the settled core files.
// Core files are only observable via gnoi.file.File.Stat (no gNMI path to
// Watch), so timed polling is required: wait coreInitialWait, then list every
// corePollInterval until two consecutive listings of the whole core directory
// (all files, not only pattern matches, so that a core still being written
// under a temporary name is noticed) are identical in (path, size,
// last_modified), capped at coreMaxWait including the initial wait. Returns
// false if the listings did not settle.
func awaitCoreFilesSettled(t *testing.T, dut *ondatra.DUTDevice) (coreSnapshot, bool) {
	t.Helper()
	deadline := time.Now().Add(coreMaxWait)
	time.Sleep(coreInitialWait)
	cores, prevAll := listCoreFiles(t, dut)
	for !time.Now().Add(corePollInterval).After(deadline) {
		time.Sleep(corePollInterval)
		var curAll coreSnapshot
		cores, curAll = listCoreFiles(t, dut)
		if cmp.Equal(curAll, prevAll, cmp.AllowUnexported(coreFile{})) {
			return cores, true
		}
		prevAll = curAll
	}
	return cores, false
}

// newCoreFiles returns sorted paths of core files in current that are absent
// from baseline or were rewritten (different size or last-modified time).
func newCoreFiles(baseline, current coreSnapshot) []string {
	var out []string
	for p, cur := range current {
		if base, ok := baseline[p]; !ok || base != cur {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// =============================================================================
// 9. Process snapshot helpers
// =============================================================================

// processInfo is the identity of a process from
// /system/processes/process/state.
type processInfo struct {
	name      string
	pid       uint64
	startTime uint64
}

// processSnapshot maps PID to process identity.
type processSnapshot map[uint64]processInfo

// snapshotProcesses returns all processes reported by the DUT.
func snapshotProcesses(t *testing.T, dut *ondatra.DUTDevice) processSnapshot {
	t.Helper()
	snap := processSnapshot{}
	for _, p := range gnmi.GetAll(t, dut, gnmi.OC().System().ProcessAny().State()) {
		snap[p.GetPid()] = processInfo{name: p.GetName(), pid: p.GetPid(), startTime: p.GetStartTime()}
	}
	return snap
}

// oldestProcessMatching returns the longest-running process whose name
// contains substr (case-insensitive): for daemons that fork a child per
// session (such as an SSH server) this is the long-running listener.
func oldestProcessMatching(snap processSnapshot, substr string) (processInfo, bool) {
	var best processInfo
	found := false
	for _, p := range snap {
		if !strings.Contains(strings.ToLower(p.name), strings.ToLower(substr)) {
			continue
		}
		if !found || p.startTime < best.startTime || (p.startTime == best.startTime && p.pid < best.pid) {
			best, found = p, true
		}
	}
	return best, found
}

// restartedProcesses returns long-running processes (start-time before
// cutoff) still present by PID whose start-time changed by more than
// timeJitter, which indicates a restart with PID reuse. Short-lived processes
// are ignored because their PID may legitimately be reused. Names are not
// compared because some processes change their title (setproctitle).
func restartedProcesses(before, after processSnapshot, cutoff uint64) []string {
	var out []string
	for pid, b := range before {
		if b.startTime < minPlausibleEpochNanos || b.startTime >= cutoff {
			continue
		}
		if a, ok := after[pid]; ok && !withinJitter(a.startTime, b.startTime) {
			out = append(out, fmt.Sprintf("pid %d: %q start-time %d -> %q start-time %d", pid, b.name, b.startTime, a.name, a.startTime))
		}
	}
	sort.Strings(out)
	return out
}

// disappearedProcesses returns long-running processes (start-time before
// cutoff) that are no longer present by PID, skipping names that contain
// excludeSubstr (case-insensitive).
func disappearedProcesses(before, after processSnapshot, cutoff uint64, excludeSubstr string) []string {
	var out []string
	for pid, b := range before {
		if b.startTime < minPlausibleEpochNanos || b.startTime >= cutoff {
			continue
		}
		if excludeSubstr != "" && strings.Contains(strings.ToLower(b.name), strings.ToLower(excludeSubstr)) {
			continue
		}
		if _, ok := after[pid]; !ok {
			out = append(out, fmt.Sprintf("pid %d: %q (start-time %d) disappeared", pid, b.name, b.startTime))
		}
	}
	sort.Strings(out)
	return out
}

// dutCurrentTime returns the DUT's current time from
// /system/state/current-datetime, falling back to the runner's clock if it is
// not reported or cannot be parsed.
func dutCurrentTime(t *testing.T, dut *ondatra.DUTDevice) time.Time {
	t.Helper()
	if s, ok := gnmi.Lookup(t, dut, gnmi.OC().System().CurrentDatetime().State()).Val(); ok {
		if ts, err := time.Parse(time.RFC3339, s); err == nil {
			return ts
		}
		t.Logf("cannot parse current-datetime %q; using the runner's clock", s)
	}
	return time.Now()
}

// withinJitter reports whether two nanosecond timestamps differ by at most
// timeJitter.
func withinJitter(a, b uint64) bool {
	d := int64(a) - int64(b)
	if d < 0 {
		d = -d
	}
	return d <= timeJitter.Nanoseconds()
}

// =============================================================================
// 10. EOF server and SSH helpers
// =============================================================================

// sshLogin opens one SSH session to the DUT using the standard Ondatra SSH
// target (binding DialSSH), opens a session channel by running a benign
// command, waits for it to complete and closes the connection.
func sshLogin(t *testing.T, dut *ondatra.DUTDevice, password string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), sshLoginLimit)
	defer cancel()
	start := time.Now()
	client, err := dut.RawAPIs().BindingDUT().DialSSH(ctx, binding.PasswordAuth{User: testUser, Password: password})
	if err != nil {
		return fmt.Errorf("SSH authentication: %w", err)
	}
	defer client.Close()
	res, err := client.RunCommand(ctx, sshSessionCommand)
	if err != nil {
		return fmt.Errorf("SSH session channel (%q): %w", sshSessionCommand, err)
	}
	if e := res.Error(); e != "" {
		return fmt.Errorf("SSH command %q failed: %s", sshSessionCommand, e)
	}
	// Enforce the limit explicitly in case the binding does not honor the
	// context deadline.
	if d := time.Since(start); d > sshLoginLimit {
		return fmt.Errorf("SSH session took %v, want <= %v", d, sshLoginLimit)
	}
	return nil
}

// confirmEOFServerListening verifies that the EOF server accepts TCP
// connections on address:port.
func confirmEOFServerListening(t *testing.T, address string, port uint16) {
	t.Helper()
	target := net.JoinHostPort(address, strconv.Itoa(int(port)))
	conn, err := net.DialTimeout("tcp", target, 10*time.Second)
	if err != nil {
		t.Fatalf("SYS-3.1.6 Step 2: EOF server is not listening on %s: %v", target, err)
	}
	conn.Close()
}

// eofConnectionCount returns the EOF server's cumulative count of
// connections on which a TACACS+ authentication START was received, read
// from statusURL (the case's per-address-family status URL), or from the
// embedded EOF server.
func eofConnectionCount(t *testing.T, statusURL string) uint64 {
	t.Helper()
	if embeddedEOF != nil {
		return embeddedEOF.authenStarts.Load()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		t.Fatalf("EOF server status request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("EOF server status %s: %v", statusURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("EOF server status %s returned HTTP %d", statusURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxStatusBodyBytes))
	if err != nil {
		t.Fatalf("EOF server status read: %v", err)
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(body)), 10, 64)
	if err != nil {
		t.Fatalf("EOF server status %q is not an integer connection count: %v", body, err)
	}
	return n
}

// TACACS+ packet constants (RFC 8907).
const (
	tacacsHeaderLen        = 12
	tacacsTypeAuthen       = 0x01
	tacacsMaxBodyLen       = 64 * 1024
	eofServerReadTimeout   = 30 * time.Second
	eofServerListenNetwork = "tcp"
)

// eofServer is a TACACS+ "EOF server" run inside the test runner. For each
// connection it reads one complete TACACS+ packet (12-byte header plus the
// body length from the header, so no unread data remains), counts it if it
// is an authentication START, and then closes the connection with an orderly
// shutdown (TCP FIN) without sending any REPLY, producing an "unexpected EOF
// from server" condition on the DUT.
type eofServer struct {
	ln           net.Listener
	authenStarts atomic.Uint64
	wg           sync.WaitGroup
}

// startEOFServer listens on all addresses of the runner at port and serves
// connections until stop is called.
func startEOFServer(t *testing.T, port uint16) *eofServer {
	t.Helper()
	ln, err := net.Listen(eofServerListenNetwork, net.JoinHostPort("", strconv.Itoa(int(port))))
	if err != nil {
		t.Fatalf("SYS-3.1.6: starting embedded EOF server on port %d: %v", port, err)
	}
	s := &eofServer{ln: ln}
	s.wg.Add(1)
	go s.serve(t)
	t.Logf("SYS-3.1.6: embedded TACACS+ EOF server listening on %s", ln.Addr())
	return s
}

func (s *eofServer) serve(t *testing.T) {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				t.Logf("SYS-3.1.6: embedded EOF server accept: %v", err)
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(t, conn)
		}()
	}
}

// handle reads one TACACS+ packet and closes the connection cleanly.
func (s *eofServer) handle(t *testing.T, conn net.Conn) {
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(eofServerReadTimeout)); err != nil {
		return
	}
	hdr := make([]byte, tacacsHeaderLen)
	if _, err := io.ReadFull(conn, hdr); err != nil {
		// Bare TCP connections (for example the listening probe) send no
		// TACACS+ data and are not counted.
		return
	}
	bodyLen := binary.BigEndian.Uint32(hdr[8:12])
	if bodyLen > tacacsMaxBodyLen {
		t.Logf("SYS-3.1.6: embedded EOF server: TACACS+ body length %d too large from %s", bodyLen, conn.RemoteAddr())
		return
	}
	if _, err := io.CopyN(io.Discard, conn, int64(bodyLen)); err != nil {
		return
	}
	if hdr[1] == tacacsTypeAuthen {
		n := s.authenStarts.Add(1)
		t.Logf("SYS-3.1.6: embedded EOF server: authentication START #%d from %s; closing without REPLY", n, conn.RemoteAddr())
	}
	// Orderly shutdown so the DUT sees a FIN (end of file), not a reset.
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
}

// stop closes the listener and waits for in-flight connections.
func (s *eofServer) stop() {
	s.ln.Close()
	s.wg.Wait()
}

// canonicalAddr validates that s is an IPv4 (wantV4) or IPv6 address and
// returns its canonical text form so that it matches the form reported in
// DUT state.
func canonicalAddr(t *testing.T, s string, wantV4 bool) string {
	t.Helper()
	a, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatalf("invalid EOF server address %q: %v", s, err)
	}
	if wantV4 && !a.Is4() {
		t.Fatalf("EOF server address %q is not an IPv4 address", s)
	}
	if !wantV4 && (!a.Is6() || a.Is4In6()) {
		t.Fatalf("EOF server address %q is not an IPv6 address", s)
	}
	return a.String()
}

// cliSafePassword returns a 24-character password with lowercase, uppercase,
// digit and symbol characters, restricted to symbols that need no quoting in
// vendor CLIs (used by the set_native_user path).
func cliSafePassword(t *testing.T) string {
	t.Helper()
	classes := []string{"abcdefghijkmnopqrstuvwxyz", "ABCDEFGHJKLMNPQRSTUVWXYZ", "23456789", "_-.+="}
	all := strings.Join(classes, "")
	pick := func(set string) byte {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			t.Fatalf("generating password: %v", err)
		}
		return set[n.Int64()]
	}
	var b strings.Builder
	for _, c := range classes {
		b.WriteByte(pick(c))
	}
	for b.Len() < 24 {
		b.WriteByte(pick(all))
	}
	return b.String()
}
