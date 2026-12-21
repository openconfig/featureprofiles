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

// Package gnoi_file_conformance_test implements gNOI-5.4: gNOI File Put and
// Stat Protocol Conformance.
package gnoi_file_conformance_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/entity-naming/entname"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	cpb "github.com/openconfig/gnoi/common"
	fpb "github.com/openconfig/gnoi/file"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ondatra/netutil"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	loopbackDesc         = "gNOI File Conformance Test Loopback"
	defaultLoopbackIndex = 0
	testLoopbackIndex    = 10
	loopbackSubintf      = uint32(0)
	loopbackIPv4         = "192.0.2.1"
	loopbackIPv4PLen     = uint8(32)
	loopbackIPv6         = "2001:db8::1"
	loopbackIPv6PLen     = uint8(128)
	watchTimeout         = 2 * time.Minute
	// operStatusWatchTimeout bounds the wait for the test loopback to stream
	// oper-status UP before falling back to state/enabled, so platforms that do
	// not stream loopback oper-status do not spend the full watchTimeout here.
	operStatusWatchTimeout = 30 * time.Second
	// rpcTimeout bounds each gnoi.file.File RPC (unary call or complete
	// stream) so that a DUT that never responds fails the step instead of
	// hanging the test.
	rpcTimeout = 2 * time.Minute

	defaultScratchDir = "/tmp"
	chunkSize64KB     = 64 * 1024 // 65536 bytes
	multiChunkCount   = 4
	multiChunkTotal   = chunkSize64KB * multiChunkCount // 262144 bytes (256 KB)
	scaleFileCount    = 10

	// Explicit deterministic payloads and precomputed hex digests defined in
	// the gNOI-5.4 README. Permissions carry the octal digits directly in the
	// uint32 field with no base conversion, per gnoi/file/file.proto (e.g. UNIX
	// mode 0644 is sent as the value 644).
	payloadAContent   = "payload-with-wrong-sha256"
	payloadASHA256Hex = "00d3573788b8879253860be8c1894fbea1a995fc6c5d55cc9be77658b2d72b3b"
	payloadAPerms     = uint32(644)

	payloadBContent = "gnoi-conformance-md5-192.0.2.1-2001:db8::1\n"
	payloadBMD5Hex  = "5488fc814e0791d457dc8953b529ed7d"
	payloadBPerms   = uint32(640)

	payloadCRecord      = "gnoi-64k-chunk-block-ipv4-192.0.2.1-ipv6-2001:db8::1-padding-01\n"
	payloadCRecordCount = 4096 // 64 bytes * 4096 = 262144 bytes (256 KB)
	payloadCSHA256Hex   = "5437d7315570842dec1cc16a4cc3968538047bdc4a0f640ec5bffe41b3b6881c"
	// payloadCMD5Hex is the RFC 1321 MD5 digest of Payload C, used when the DUT
	// returns an MD5 trailing GetResponse{hash} for the multi-chunk file.
	payloadCMD5Hex = "b2ac06500bae108061e445f5b6f46751"
	payloadCPerms  = uint32(644)

	// Payload D is the dedicated probe target file that the gNOI-5.4.5 Step 4
	// embedded NUL-byte File.Put overwrite, File.TransferToRemote, and
	// File.Remove probes target, so a DUT that truncates the path can only
	// affect this file and never the baseline or scale files.
	payloadDContent   = "gnoi-conformance-nul-probe-192.0.2.1-2001:db8::1\n"
	payloadDSize      = 49
	payloadDSHA256Hex = "b63a1d37cd4a30c899fa91da3cf0a62142aa5788ed8a69e6808e0b549d6f6ad8"
	payloadDPerms     = uint32(644)

	incompleteNoHashPayload = "incomplete-stream-without-hash-192.0.2.1-2001:db8::1\n"
	contentsBeforeOpenData  = "contents-before-open"
	scratchProbeContent     = "gnoi-conformance-scratch-probe\n"

	fileNameRoundtripSHA256  = "gnoi_conformance_roundtrip_sha256.txt"
	fileNameRoundtripMD5     = "gnoi_conformance_roundtrip_md5.txt"
	fileNameMultiChunk256K   = "gnoi_conformance_multichunk_256k.bin"
	fileNameIncompleteNoHash = "gnoi_conformance_incomplete_no_hash.txt"
	fileNameHashMismatch     = "gnoi_conformance_hash_mismatch.txt"
	fileNameNonExistent      = "gnoi_conformance_nonexistent_file.txt"
	scratchProbeFileName     = "gnoi_conformance_scratch_probe.txt"
	relativePutFilePath      = "relative/path/gnoi_invalid_dir.txt"
	relativeTestFilePath     = "relative/path/gnoi_conformance_file.txt"

	// gNOI-5.4.5 Step 4 probe file names and path components.
	fileNameNULProbe = "gnoi_conformance_nul_probe.txt"
	fileNameNULTest  = "gnoi_conformance_nul_test.txt"
	// nulSuffixIgnored and nulSuffixLog are appended directly after the full
	// path of an existing file, so a DUT that truncates the path at the
	// embedded NUL byte (CWE-158) operates on that existing file.
	nulSuffixIgnored = "\x00ignored"
	nulSuffixLog     = "\x00.log"
	// dotDotRelativePath is the gNOI-5.4.5 Step 4.7 relative path that names
	// the gNOI-5.4.1 baseline file only through a leading ".." element.
	dotDotRelativePath = "../" + fileNameRoundtripSHA256
	// nonexistentDirName is the parent directory of the gNOI-5.4.5 Step 4.7
	// lexical-collapse probe; it never exists on the DUT.
	nonexistentDirName = "gnoi_conformance_nonexistent_dir"
	// nulTransferRemotePath is the HTTPS remote_download target of the
	// gNOI-5.4.5 Step 4.5 File.TransferToRemote probe: TCP port 9 on the DUT's
	// own RFC 5737 test loopback address, where no file server listens.
	nulTransferRemotePath = loopbackIPv4 + ":9/gnoi_conformance_nul_transfer.txt"
)

// signExtensionHexPattern matches signed-char sign-extension corruption
// (e.g., ffffffd3 or ffffff88) on digest bytes >= 0x80 when formatted with %x.
var signExtensionHexPattern = regexp.MustCompile(`(?i)ffffff[89a-f][0-9a-f]`)

// errorDigestHexPattern captures every standalone hex token of at least 16
// characters (optionally prefixed with "0x") rendered in an error message, so
// its length and value can be compared against the expected fixed-length %02x
// encoding. Matching standalone tokens, rather than only a token that directly
// follows a "hash"/"digest"/"checksum" label, catches omitted leading zeros
// even when other words appear between the label and the hex string.
var errorDigestHexPattern = regexp.MustCompile(`\b(?:0[xX])?([0-9a-fA-F]{16,})\b`)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// fileSpec describes a deterministic test file to be staged and verified via
// the gNOI File service.
type fileSpec struct {
	name       string
	path       string
	perms      uint32
	payload    []byte
	chunkSize  int
	hashMethod tpb.HashType_HashMethod
	wantDigest []byte
	wantHex    string
}

// md5TestVectors stores precomputed RFC 1321 MD5 hex digests for the
// deterministic gNOI-5.4 test payloads, avoiding both custom MD5
// implementations and the nogo-disallowed crypto/md5 package.
var md5TestVectors = map[string]string{
	payloadAContent: "685b384280d8ecffa4afc295b5d2613b",
	payloadBContent: payloadBMD5Hex,
	"gnoi-scale-file-01-ipv4-198.51.100.1-ipv6-2001:db8:100::1\n":  "410725f4f7f53848b689ef69885ebee4",
	"gnoi-scale-file-02-ipv4-198.51.100.2-ipv6-2001:db8:100::2\n":  "bde5e04c82656916b9f1602b66868f85",
	"gnoi-scale-file-03-ipv4-198.51.100.3-ipv6-2001:db8:100::3\n":  "7f3e74642b3ddcaec3db3d6a6006d796",
	"gnoi-scale-file-04-ipv4-198.51.100.4-ipv6-2001:db8:100::4\n":  "b541a6dc6c980aeb5038e40c64ab0842",
	"gnoi-scale-file-05-ipv4-198.51.100.5-ipv6-2001:db8:100::5\n":  "cfe46608ad0d089026445e04e09fc986",
	"gnoi-scale-file-06-ipv4-198.51.100.6-ipv6-2001:db8:100::6\n":  "c70b1bcc67b04f20a180f74c2b373391",
	"gnoi-scale-file-07-ipv4-198.51.100.7-ipv6-2001:db8:100::7\n":  "535c9f9be8f293dffa46293e4a4f530b",
	"gnoi-scale-file-08-ipv4-198.51.100.8-ipv6-2001:db8:100::8\n":  "8aafe8f752a02b4c214e4338b29259b0",
	"gnoi-scale-file-09-ipv4-198.51.100.9-ipv6-2001:db8:100::9\n":  "685ffa473ed90e8701134cc5ddfad22e",
	"gnoi-scale-file-10-ipv4-198.51.100.10-ipv6-2001:db8:100::a\n": "6084d4c6b5751517cd1868f8c015fd4e",
}

// init registers the Payload C MD5 test vector, whose 256 KB payload cannot be
// written as a map literal key.
func init() {
	md5TestVectors[strings.Repeat(payloadCRecord, payloadCRecordCount)] = payloadCMD5Hex
}

// computeDigest computes the raw digest bytes and lowercase 2-digit hex string
// for the given payload and gNOI HashMethod.
func computeDigest(t *testing.T, payload []byte, method tpb.HashType_HashMethod) ([]byte, string) {
	t.Helper()
	switch method {
	case tpb.HashType_SHA256:
		sum := sha256.Sum256(payload)
		raw := sum[:]
		return raw, hex.EncodeToString(raw)
	case tpb.HashType_SHA512:
		sum := sha512.Sum512(payload)
		raw := sum[:]
		return raw, hex.EncodeToString(raw)
	case tpb.HashType_MD5:
		md5Hex, ok := md5TestVectors[string(payload)]
		if !ok {
			t.Fatalf("Missing precomputed RFC 1321 MD5 test vector for payload %q", string(payload))
		}
		raw, err := hex.DecodeString(md5Hex)
		if err != nil {
			t.Fatalf("hex.DecodeString(%q) failed: %v", md5Hex, err)
		}
		return raw, md5Hex
	default:
		t.Fatalf("Unsupported HashMethod: %v", method)
		return nil, ""
	}
}

// rpcContext returns a context bounded by rpcTimeout for a single
// gnoi.file.File RPC, and its cancel function. Callers must defer the returned
// cancel function so the timer is released as soon as the RPC completes.
func rpcContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, rpcTimeout)
}

// statFile issues a single gnoi.file.File.Stat RPC bounded by rpcTimeout.
func statFile(ctx context.Context, fc fpb.FileClient, p string) (*fpb.StatResponse, error) {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	return fc.Stat(rctx, &fpb.StatRequest{Path: p})
}

// removeFile issues a single gnoi.file.File.Remove RPC bounded by rpcTimeout.
func removeFile(ctx context.Context, fc fpb.FileClient, p string) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	_, err := fc.Remove(rctx, &fpb.RemoveRequest{RemoteFile: p})
	return err
}

// transferToRemote issues a single gnoi.file.File.TransferToRemote RPC bounded
// by rpcTimeout.
func transferToRemote(ctx context.Context, fc fpb.FileClient, req *fpb.TransferToRemoteRequest) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	_, err := fc.TransferToRemote(rctx, req)
	return err
}

// dutFilePath joins a DUT scratch directory and a file name. A directory that
// ends with ":" (for example "harddisk:") is a device prefix, so the file name
// is appended directly ("harddisk:<name>"); path.Join would insert a "/" and
// produce "harddisk:/<name>".
func dutFilePath(dir, name string) string {
	if strings.HasSuffix(dir, ":") {
		return dir + name
	}
	return path.Join(dir, name)
}

// isRPCTimeout reports whether err is the client-side rpcTimeout expiring,
// meaning the DUT never completed the RPC. Such an error is never accepted as
// a valid rejection for a negative case.
func isRPCTimeout(err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || status.Code(err) == codes.DeadlineExceeded
}

// resolveScratchDir determines the writable scratch directory on the DUT
// without calling dut.Vendor(). A candidate is selected only if gNOI File.Stat
// on it succeeds and a small probe file can be written with File.Put and then
// removed with File.Remove, because some platforms accept File.Stat on a
// directory that they reject as a File.Put destination. Defaults to "/tmp" as
// specified in the README.
func resolveScratchDir(ctx context.Context, t *testing.T, fc fpb.FileClient) string {
	t.Helper()
	candidates := []string{"harddisk:", "harddisk:/", "/misc/disk1", defaultScratchDir, "/var/tmp", "/mnt/flash"}
	probePayload := []byte(scratchProbeContent)
	probeDigest, _ := computeDigest(t, probePayload, tpb.HashType_SHA256)
	for _, dir := range candidates {
		if _, err := statFile(ctx, fc, dir); err != nil {
			t.Logf("gNOI File.Stat(%q) probe returned: %v", dir, err)
			continue
		}
		probePath := dutFilePath(dir, scratchProbeFileName)
		if err := putFileStatus(ctx, t, fc, probePath, probePayload, probeDigest); err != nil {
			t.Logf("gNOI File.Put(%q) write probe rejected: %v", probePath, err)
			continue
		}
		if err := removeFile(ctx, fc, probePath); err != nil {
			t.Errorf("gNOI File.Remove(%q) failed to remove the scratch write probe: %v", probePath, err)
		}
		t.Logf("Resolved writable scratch directory via gNOI File.Stat and File.Put write probe: %s", dir)
		return dir
	}
	t.Logf("Falling back to default scratch directory: %s", defaultScratchDir)
	return defaultScratchDir
}

// allTestFilePaths returns the full list of 17 test file paths used across
// gNOI-5.4.1 through gNOI-5.4.5 for pre-test hygiene and deferred cleanup.
func allTestFilePaths(scratchDir string) []string {
	paths := []string{
		dutFilePath(scratchDir, fileNameRoundtripSHA256),
		dutFilePath(scratchDir, fileNameRoundtripMD5),
		dutFilePath(scratchDir, fileNameMultiChunk256K),
		dutFilePath(scratchDir, fileNameIncompleteNoHash),
		dutFilePath(scratchDir, fileNameHashMismatch),
		dutFilePath(scratchDir, fileNameNULProbe),
		dutFilePath(scratchDir, fileNameNULTest),
	}
	for i := 1; i <= scaleFileCount; i++ {
		paths = append(paths, dutFilePath(scratchDir, fmt.Sprintf("gnoi_conformance_scale_%02d.txt", i)))
	}
	return paths
}

// negativeCaseFilePaths returns the 3 test file paths that a conformant DUT
// never commits (gNOI-5.4.2, gNOI-5.4.3, and the gNOI-5.4.5 Step 4.4 truncated
// File.Put path). They are not removed by the final gNOI-5.4.5 Step 5
// File.Remove step, so the deferred cleanup always removes them in case a
// non-conformant DUT left them on disk.
func negativeCaseFilePaths(scratchDir string) []string {
	return []string{
		dutFilePath(scratchDir, fileNameIncompleteNoHash),
		dutFilePath(scratchDir, fileNameHashMismatch),
		dutFilePath(scratchDir, fileNameNULTest),
	}
}

// testLoopback describes the loopback that carries the dual-stack test
// addresses.
type testLoopback struct {
	name   string
	subIdx uint32
	// configured reports whether a test loopback is configured at all.
	configured bool
	// reused reports whether an existing loopback subinterface is reused, in
	// which case only the 2 test addresses are added to it and removed again.
	reused bool
}

// loopbackRevertState records the loopback changes that setup actually
// applied, so each cleanup step reverts only what was changed.
type loopbackRevertState struct {
	origIntf   *ygnmi.Value[*oc.Interface]
	origNIIntf *ygnmi.Value[*oc.NetworkInstance_Interface]
	intfPushed bool
	niAssigned bool
}

// namingVendors maps the DUT vendor to its OpenConfig entity-naming vendor. It
// is used only to build the entname.DeviceParams for the loopback naming probe
// in dedicatedLoopbackName, never to select vendor-specific test behavior.
var namingVendors = map[ondatra.Vendor]entname.Vendor{
	ondatra.ARISTA:  entname.VendorArista,
	ondatra.CISCO:   entname.VendorCisco,
	ondatra.JUNIPER: entname.VendorJuniper,
	ondatra.NOKIA:   entname.VendorNokia,
	ondatra.CIENA:   entname.VendorCiena,
}

// dedicatedLoopbackName probes the OpenConfig entity-naming library for the
// platform name of the dedicated test loopback (index 10). It returns ok=false
// if the platform's loopback naming does not support a non-zero index (for
// example, platforms that only support loopback index 0), instead of failing
// the test as netutil.LoopbackInterface would. vendorSupported is false if the
// entity-naming library does not support the DUT vendor at all.
func dedicatedLoopbackName(t *testing.T, dut *ondatra.DUTDevice) (name string, ok bool, vendorSupported bool) {
	t.Helper()
	// dut.Vendor() is used only to build the entname.DeviceParams that the
	// OpenConfig entity-naming library needs to resolve the platform loopback
	// name (the same lookup netutil.LoopbackInterface performs); it never
	// selects vendor-specific test behavior, which is gated by deviations.
	vendor, supported := namingVendors[dut.Vendor()]
	if !supported {
		t.Logf("DUT vendor %v is not supported by the OpenConfig entity-naming library", dut.Vendor())
		return "", false, false
	}
	name, err := entname.LoopbackInterface(&entname.DeviceParams{Vendor: vendor, HardwareModel: dut.Model()}, testLoopbackIndex)
	if err != nil {
		t.Logf("Loopback index %d is not supported by the platform loopback naming (%v); falling back to loopback index %d", testLoopbackIndex, err, defaultLoopbackIndex)
		return "", false, true
	}
	return name, true, true
}

// resolveTestLoopback selects the loopback that carries the dual-stack test
// addresses. It uses a dedicated non-zero loopback (index 10, e.g. Loopback10 /
// lo10) so Loopback0 / lo0 in-band management is never modified. If the
// platform's loopback naming only supports index 0 (e.g. only one loopback
// unit is permitted per routing instance), as reported by the entity-naming
// probe, an active non-zero lo0 subinterface is reused instead (reused=true);
// if none exists, or the entity-naming library does not support the DUT vendor
// (so netutil.LoopbackInterface would fail the test), the test loopback is
// skipped, since the gNOI File checks do not depend on it. All later loopback
// handling uses the returned reused flag.
func resolveTestLoopback(t *testing.T, dut *ondatra.DUTDevice) testLoopback {
	t.Helper()
	name, ok, vendorSupported := dedicatedLoopbackName(t, dut)
	if ok {
		return testLoopback{name: name, subIdx: loopbackSubintf, configured: true}
	}
	if !vendorSupported {
		t.Log("Skipping test loopback configuration because the platform loopback name cannot be resolved")
		return testLoopback{}
	}
	lbIntfName := netutil.LoopbackInterface(t, dut, defaultLoopbackIndex)
	for _, subVal := range gnmi.LookupAll(t, dut, gnmi.OC().Interface(lbIntfName).SubinterfaceAny().Index().State()) {
		if idx, ok := subVal.Val(); ok && idx > 0 {
			t.Logf("Resolved active master loopback subinterface on %s: index=%d", lbIntfName, idx)
			return testLoopback{name: lbIntfName, subIdx: idx, configured: true, reused: true}
		}
	}
	t.Logf("No active non-zero subinterface on %s; skipping test loopback configuration (an additional loopback unit cannot be created on this platform)", lbIntfName)
	return testLoopback{name: lbIntfName}
}

// configureLoopbackInterface pushes the dual-stack loopback configuration on
// lb.name at subinterface lb.subIdx using gnmi.Update (never gnmi.Replace on
// Loopback0) so in-band management interfaces are never disrupted, and records
// in st what was changed. The interface type (softwareLoopback) is always sent
// because some platforms reject an interface update without the mandatory type
// leaf; re-asserting it on an existing loopback is a no-op. The description
// and enabled leaves are set only on the dedicated test loopback; when an
// existing loopback is reused, only the test addresses are added so cleanup
// fully restores the baseline. The default network-instance binding is
// snapshotted before it is assigned so cleanup can restore it exactly.
func configureLoopbackInterface(t *testing.T, dut *ondatra.DUTDevice, lb testLoopback, st *loopbackRevertState) {
	t.Helper()
	loIntf := &oc.Interface{
		Name: ygot.String(lb.name),
		Type: oc.IETFInterfaces_InterfaceType_softwareLoopback,
	}
	if !lb.reused {
		loIntf.Description = ygot.String(loopbackDesc)
		if deviations.InterfaceEnabled(dut) {
			loIntf.Enabled = ygot.Bool(true)
		}
	}
	sub := loIntf.GetOrCreateSubinterface(lb.subIdx)
	v4 := sub.GetOrCreateIpv4()
	if deviations.InterfaceEnabled(dut) && !deviations.IPv4MissingEnabled(dut) {
		v4.Enabled = ygot.Bool(true)
	}
	v4.GetOrCreateAddress(loopbackIPv4).PrefixLength = ygot.Uint8(loopbackIPv4PLen)

	v6 := sub.GetOrCreateIpv6()
	if deviations.InterfaceEnabled(dut) {
		v6.Enabled = ygot.Bool(true)
	}
	v6.GetOrCreateAddress(loopbackIPv6).PrefixLength = ygot.Uint8(loopbackIPv6PLen)

	fptest.LogQuery(t, "DUT loopback interface config", gnmi.OC().Interface(lb.name).Config(), loIntf)
	gnmi.Update(t, dut, gnmi.OC().Interface(lb.name).Config(), loIntf)
	st.intfPushed = true
	if deviations.ExplicitInterfaceInDefaultVRF(dut) {
		niName := deviations.DefaultNetworkInstance(dut)
		// The default network instance is ensured only on platforms that require
		// an explicit default network-instance binding for the test loopback, as
		// part of that binding (gnmi.Update with only the instance name and
		// DEFAULT_INSTANCE type, a no-op where the default instance exists).
		fptest.ConfigureDefaultNetworkInstance(t, dut)
		st.origNIIntf = gnmi.LookupConfig(t, dut, loopbackNIIntfQuery(niName, lb))
		fptest.AssignToNetworkInstance(t, dut, lb.name, niName, lb.subIdx)
		st.niAssigned = true
	}
}

// loopbackNIIntfQuery returns the config query for the test loopback
// subinterface binding in network instance ni (id "<name>.<subIdx>", as
// created by fptest.AssignToNetworkInstance).
func loopbackNIIntfQuery(ni string, lb testLoopback) ygnmi.ConfigQuery[*oc.NetworkInstance_Interface] {
	return gnmi.OC().NetworkInstance(ni).Interface(fmt.Sprintf("%s.%d", lb.name, lb.subIdx)).Config()
}

// resolveTargetHostname returns the DUT's existing operational or configured
// hostname so exercising /system/config/hostname via gNMI.Set preserves the
// device's real inventory hostname (preventing serial console prompt mismatches
// during lab device recovery). It returns "" if the DUT reports no hostname,
// in which case the hostname is neither re-applied nor restored, so the test
// never changes the DUT's hostname.
func resolveTargetHostname(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	if stateHost, ok := gnmi.Lookup(t, dut, gnmi.OC().System().Hostname().State()).Val(); ok && stateHost != "" {
		return stateHost
	}
	if cfgHost, ok := gnmi.LookupConfig(t, dut, gnmi.OC().System().Hostname().Config()).Val(); ok && cfgHost != "" {
		return cfgHost
	}
	return ""
}

// newConfigClient returns a ygnmi client for the DUT, used by cleanup steps so
// a failed gNMI.Set is reported without aborting the remaining cleanup.
func newConfigClient(t *testing.T, dut *ondatra.DUTDevice) (*ygnmi.Client, error) {
	t.Helper()
	return ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
}

// cleanupDelete deletes q as a non-fatal cleanup step.
func cleanupDelete[T any](ctx context.Context, t *testing.T, c *ygnmi.Client, desc string, q ygnmi.ConfigQuery[T]) {
	t.Helper()
	if _, err := ygnmi.Delete(ctx, c, q); err != nil {
		t.Errorf("Cleanup: deleting %s failed: %v", desc, err)
	}
}

// cleanupReplace replaces q with val as a non-fatal cleanup step.
func cleanupReplace[T any](ctx context.Context, t *testing.T, c *ygnmi.Client, desc string, q ygnmi.ConfigQuery[T], val T) {
	t.Helper()
	if _, err := ygnmi.Replace(ctx, c, q, val); err != nil {
		t.Errorf("Cleanup: restoring %s failed: %v", desc, err)
	}
}

// revertLoopbackInterface reverts the loopback interface change recorded in st,
// without ever replacing or deleting Loopback0 / lo0. On a reused loopback
// subinterface only the 2 test addresses are deleted. The dedicated test
// loopback is restored to its original configuration if it existed before the
// test, and deleted only if the test created it.
func revertLoopbackInterface(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, lb testLoopback, st *loopbackRevertState) {
	t.Helper()
	if !st.intfPushed {
		return
	}
	c, err := newConfigClient(t, dut)
	if err != nil {
		t.Errorf("Cleanup: creating gNMI client to revert loopback %s failed: %v", lb.name, err)
		return
	}
	if lb.reused {
		sub := gnmi.OC().Interface(lb.name).Subinterface(lb.subIdx)
		cleanupDelete(ctx, t, c, "test IPv4 address on "+lb.name, sub.Ipv4().Address(loopbackIPv4).Config())
		cleanupDelete(ctx, t, c, "test IPv6 address on "+lb.name, sub.Ipv6().Address(loopbackIPv6).Config())
		return
	}
	if st.origIntf != nil {
		if prevIntf, ok := st.origIntf.Val(); ok && prevIntf != nil {
			cleanupReplace(ctx, t, c, "pre-test loopback "+lb.name, gnmi.OC().Interface(lb.name).Config(), prevIntf)
			return
		}
	}
	cleanupDelete(ctx, t, c, "test loopback "+lb.name, gnmi.OC().Interface(lb.name).Config())
}

// revertLoopbackNIBinding restores the default network-instance binding of the
// test loopback to its pre-test snapshot, or deletes it if the test created it.
func revertLoopbackNIBinding(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, lb testLoopback, st *loopbackRevertState) {
	t.Helper()
	if !st.niAssigned {
		return
	}
	c, err := newConfigClient(t, dut)
	if err != nil {
		t.Errorf("Cleanup: creating gNMI client to revert the network-instance binding of %s failed: %v", lb.name, err)
		return
	}
	q := loopbackNIIntfQuery(deviations.DefaultNetworkInstance(dut), lb)
	if prev, ok := st.origNIIntf.Val(); ok && prev != nil {
		cleanupReplace(ctx, t, c, "pre-test network-instance binding of "+lb.name, q, prev)
		return
	}
	cleanupDelete(ctx, t, c, "test network-instance binding of "+lb.name, q)
}

// restoreHostname re-applies the DUT's original hostname as a non-fatal cleanup
// step.
func restoreHostname(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, hostname string) {
	t.Helper()
	if hostname == "" {
		return
	}
	c, err := newConfigClient(t, dut)
	if err != nil {
		t.Errorf("Cleanup: creating gNMI client to restore hostname failed: %v", err)
		return
	}
	cleanupReplace(ctx, t, c, "hostname", gnmi.OC().System().Hostname().Config(), hostname)
}

// removeTestFiles removes the gNOI conformance test files. The 14 committed
// files are skipped only if gNOI-5.4.5 Step 5 already removed them; the 3
// negative-case paths are always removed. Errors (for example NOT_FOUND) are
// ignored.
func removeTestFiles(ctx context.Context, t *testing.T, fc fpb.FileClient, scratchDir string, allPaths []string, filesRemoved bool) {
	t.Helper()
	removePaths := allPaths
	if filesRemoved {
		removePaths = negativeCaseFilePaths(scratchDir)
	}
	t.Logf("Cleanup - Step 1: Removing %d gNOI conformance test files via gnoi.file.File.Remove", len(removePaths))
	for _, p := range removePaths {
		_ = removeFile(ctx, fc, p)
	}
}

// verifyPostTestHealth confirms the DUT management plane and storage mount
// points remain healthy after the test.
func verifyPostTestHealth(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	t.Log("Cleanup - Step 3: Verifying DUT management plane and storage mount points remain healthy")
	if _, ok := gnmi.Watch(t, dut, gnmi.OC().System().CurrentDatetime().State(), watchTimeout, func(val *ygnmi.Value[string]) bool {
		v, present := val.Val()
		return present && v != ""
	}).Await(t); !ok {
		t.Errorf("Cleanup: /system/state/current-datetime did not report a valid timestamp")
	}
	verifyMountPointsTelemetry(t, dut)
}

// awaitEnvironmentConvergence verifies hostname and current-datetime state
// convergence via gNMI. The hostname check is skipped if the DUT reported no
// hostname (targetHostname is ""), because the hostname was not re-applied.
func awaitEnvironmentConvergence(t *testing.T, dut *ondatra.DUTDevice, targetHostname string) {
	t.Helper()
	switch {
	case targetHostname == "":
		t.Log("DUT reported no hostname; skipping the hostname convergence check")
	default:
		gnmi.Await(t, dut, gnmi.OC().System().Hostname().State(), watchTimeout, targetHostname)
	}

	if _, ok := gnmi.Watch(t, dut, gnmi.OC().System().CurrentDatetime().State(), watchTimeout, func(val *ygnmi.Value[string]) bool {
		v, present := val.Val()
		return present && v != ""
	}).Await(t); !ok {
		t.Fatalf("Timed out waiting for non-empty /system/state/current-datetime")
	}
}

// awaitLoopbackConvergence verifies test loopback oper-status (or enabled) and
// dual-stack address state convergence via gNMI.
func awaitLoopbackConvergence(t *testing.T, dut *ondatra.DUTDevice, lbIntfName string, lbSubIdx uint32) {
	t.Helper()
	if _, ok := gnmi.Watch(t, dut, gnmi.OC().Interface(lbIntfName).OperStatus().State(), operStatusWatchTimeout, func(val *ygnmi.Value[oc.E_Interface_OperStatus]) bool {
		v, present := val.Val()
		return present && v == oc.Interface_OperStatus_UP
	}).Await(t); !ok {
		t.Logf("Interface %s did not stream oper-status UP within %v; verifying /interfaces/interface[name=%s]/state/enabled is true", lbIntfName, operStatusWatchTimeout, lbIntfName)
		gnmi.Await(t, dut, gnmi.OC().Interface(lbIntfName).Enabled().State(), watchTimeout, true)
	}
	gnmi.Await(t, dut, gnmi.OC().Interface(lbIntfName).Subinterface(lbSubIdx).Ipv4().Address(loopbackIPv4).Ip().State(), watchTimeout, loopbackIPv4)
	gnmi.Await(t, dut, gnmi.OC().Interface(lbIntfName).Subinterface(lbSubIdx).Ipv4().Address(loopbackIPv4).PrefixLength().State(), watchTimeout, loopbackIPv4PLen)
	gnmi.Await(t, dut, gnmi.OC().Interface(lbIntfName).Subinterface(lbSubIdx).Ipv6().Address(loopbackIPv6).Ip().State(), watchTimeout, loopbackIPv6)
	gnmi.Await(t, dut, gnmi.OC().Interface(lbIntfName).Subinterface(lbSubIdx).Ipv6().Address(loopbackIPv6).PrefixLength().State(), watchTimeout, loopbackIPv6PLen)
}

// setupEnvironment implements the "Test environment setup" section of the
// gNOI-5.4 README:
//   - Step 1: Register t.Cleanup first, then push baseline DUT configuration
//     (hostname + dual-stack loopback) via gNMI.Set.
//   - Step 2: Event-driven state convergence via gnmi.Watch / gnmi.Await (no
//     static time.Sleep) for /system/state/hostname, /system/state/current-datetime,
//     loopback oper-status, dual-stack IPv4/IPv6 addresses, and
//     /system/mount-points/mount-point/state/* telemetry.
//   - Step 3: Pre-test scratch file hygiene via gnoi.file.File.Remove and
//     verification of NOT_FOUND via gnoi.file.File.Stat.
func setupEnvironment(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, fc fpb.FileClient, filesRemoved *bool) string {
	t.Helper()
	t.Log("Test environment setup - Step 1: Configure baseline DUT hostname and dual-stack loopback interface via gNMI.Set")

	targetHostname := resolveTargetHostname(t, dut)
	lb := resolveTestLoopback(t, dut)
	lbState := &loopbackRevertState{}
	if lb.configured && !lb.reused {
		lbState.origIntf = gnmi.LookupConfig(t, dut, gnmi.OC().Interface(lb.name).Config())
	}
	scratchDir := resolveScratchDir(ctx, t, fc)
	cleanupPaths := allTestFilePaths(scratchDir)

	// Register each cleanup step separately BEFORE pushing any gNMI config, so
	// cleanup runs even if setup fails mid-way. t.Cleanup runs the steps
	// last-registered-first and keeps running the remaining steps even if one
	// fails, and each revert step only undoes changes that setup recorded, so a
	// failed or skipped revert never prevents the hostname restore or the final
	// health check.
	t.Cleanup(func() { verifyPostTestHealth(t, dut) })
	t.Cleanup(func() { restoreHostname(ctx, t, dut, targetHostname) })
	if lb.configured {
		t.Cleanup(func() { revertLoopbackInterface(ctx, t, dut, lb, lbState) })
		t.Cleanup(func() { revertLoopbackNIBinding(ctx, t, dut, lb, lbState) })
	}
	t.Cleanup(func() {
		t.Log("Cleanup - Step 2: Reverting DUT loopback interface and hostname configuration to pre-test baseline")
	})
	t.Cleanup(func() { removeTestFiles(ctx, t, fc, scratchDir, cleanupPaths, *filesRemoved) })

	if targetHostname != "" {
		gnmi.Replace(t, dut, gnmi.OC().System().Hostname().Config(), targetHostname)
	} else {
		t.Log("DUT reported no hostname in /system/state/hostname or /system/config/hostname; skipping the hostname re-apply so the hostname is never changed")
	}
	if lb.configured {
		configureLoopbackInterface(t, dut, lb, lbState)
	}

	t.Log("Test environment setup - Step 2: Event-driven state convergence via gnmi.Watch (gNMI.Subscribe ON_CHANGE)")
	awaitEnvironmentConvergence(t, dut, targetHostname)
	if lb.configured {
		awaitLoopbackConvergence(t, dut, lb.name, lb.subIdx)
	}
	verifyMountPointsTelemetry(t, dut)

	t.Log("Test environment setup - Step 3: Pre-test scratch file hygiene via gnoi.file.File.Remove and File.Stat")
	for _, p := range cleanupPaths {
		err := removeFile(ctx, fc, p)
		if err != nil && status.Code(err) != codes.NotFound && status.Code(err) != codes.Unknown {
			t.Logf("Pre-test Remove(%q) returned non-fatal status %v: %v", p, status.Code(err), err)
		}
		verifyFileStatNotFound(ctx, t, fc, p)
	}

	return scratchDir
}

// validateMountPoint checks a single mount-point state entry and returns true
// if it reports writable scratch capacity.
func validateMountPoint(t *testing.T, mp *oc.System_MountPoint) bool {
	t.Helper()
	mpName := mp.GetName()
	if mpName == "" {
		t.Errorf("Mount point reported empty /system/mount-points/mount-point/state/name")
		return false
	}
	// Virtual, read-only, or ephemeral mount points (for example /proc, /dev,
	// or /run/user/*) may not report capacity leaves, so skip them here;
	// verifyMountPointsTelemetry still requires at least one mount point with
	// non-zero size and available capacity.
	if mp.Size == nil || mp.Available == nil || mp.Utilized == nil {
		t.Logf("Skipping mount point %q because one or more capacity leaves (size=%v, available=%v, utilized=%v) are unpopulated", mpName, mp.Size != nil, mp.Available != nil, mp.Utilized != nil)
		return false
	}
	size := mp.GetSize()
	available := mp.GetAvailable()
	utilized := mp.GetUtilized()

	t.Logf("Mount point %q telemetry: size=%d, available=%d, utilized=%d", mpName, size, available, utilized)
	if utilized > size {
		t.Errorf("Mount point %q utilized (%d) > size (%d)", mpName, utilized, size)
	}
	if available > size {
		t.Errorf("Mount point %q available (%d) > size (%d)", mpName, available, size)
	}
	return size > 0 && available > 0
}

// verifyMountPointsTelemetry validates /system/mount-points/mount-point/state
// leaves (name, size, available, utilized), using leaf queries when a
// functional translator is active (since ygnmi functional translators only
// support leaf paths) and a single container gnmi.GetAll query otherwise.
func verifyMountPointsTelemetry(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()
	ftName := deviations.SystemMountPointStateFt(dut)
	opts := fptest.GetOptsForFunctionalTranslator(t, ftName)
	gnmiOpts := dut.GNMIOpts().WithYGNMIOpts(opts...)

	var mountPoints []*oc.System_MountPoint
	if ftName != "" {
		// Functional translators only support single-leaf queries, so query each
		// leaf with a wildcard mount-point key and join the results by name.
		mpNames := gnmi.GetAll(t, gnmiOpts, gnmi.OC().System().MountPointAny().Name().State())
		if len(mpNames) == 0 {
			t.Fatalf("No storage mount points reported under /system/mount-points/mount-point/state")
		}
		sizes := mountPointLeafValues(t, gnmiOpts, gnmi.OC().System().MountPointAny().Size().State())
		availables := mountPointLeafValues(t, gnmiOpts, gnmi.OC().System().MountPointAny().Available().State())
		utilizeds := mountPointLeafValues(t, gnmiOpts, gnmi.OC().System().MountPointAny().Utilized().State())
		for _, mpName := range mpNames {
			mp := &oc.System_MountPoint{Name: ygot.String(mpName)}
			if v, ok := sizes[mpName]; ok {
				mp.Size = ygot.Uint64(v)
			}
			if v, ok := availables[mpName]; ok {
				mp.Available = ygot.Uint64(v)
			}
			if v, ok := utilizeds[mpName]; ok {
				mp.Utilized = ygot.Uint64(v)
			}
			mountPoints = append(mountPoints, mp)
		}
	} else {
		mountPoints = gnmi.GetAll(t, gnmiOpts, gnmi.OC().System().MountPointAny().State())
	}
	if len(mountPoints) == 0 {
		t.Fatalf("No storage mount points reported under /system/mount-points/mount-point/state")
	}

	var foundUsableCapacity bool
	for _, mp := range mountPoints {
		if validateMountPoint(t, mp) {
			foundUsableCapacity = true
		}
	}
	if !foundUsableCapacity {
		t.Errorf("No mount point reported non-zero size and available capacity")
	}
}

// mountPointLeafValues runs a single-leaf wildcard query over
// /system/mount-points/mount-point[name=*]/state/<leaf> and returns the
// present values keyed by mount-point name.
func mountPointLeafValues(t *testing.T, dev gnmi.DeviceOrOpts, q ygnmi.WildcardQuery[uint64]) map[string]uint64 {
	t.Helper()
	vals := make(map[string]uint64)
	for _, v := range gnmi.LookupAll(t, dev, q) {
		val, ok := v.Val()
		if !ok {
			continue
		}
		for _, elem := range v.Path.GetElem() {
			if elem.GetName() == "mount-point" {
				if name := elem.GetKey()["name"]; name != "" {
					vals[name] = val
				}
				break
			}
		}
	}
	return vals
}

// putFileComplete executes a complete three-phase client-streaming
// gnoi.file.File.Put RPC (Open -> Contents chunks -> Hash -> CloseAndRecv).
func putFileComplete(ctx context.Context, t *testing.T, fc fpb.FileClient, spec fileSpec) {
	t.Helper()
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	stream, err := fc.Put(rctx)
	if err != nil {
		t.Fatalf("gnoi.file.File.Put(%q) failed to open stream: %v", spec.path, err)
	}

	openReq := &fpb.PutRequest{
		Request: &fpb.PutRequest_Open{
			Open: &fpb.PutRequest_Details{
				RemoteFile:  spec.path,
				Permissions: spec.perms,
			},
		},
	}
	if err := stream.Send(openReq); err != nil {
		t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{open}: %v", spec.path, err)
	}

	step := spec.chunkSize
	if step <= 0 {
		step = chunkSize64KB
	}
	for offset := 0; offset < len(spec.payload); offset += step {
		end := offset + step
		if end > len(spec.payload) {
			end = len(spec.payload)
		}
		chunkReq := &fpb.PutRequest{
			Request: &fpb.PutRequest_Contents{
				Contents: spec.payload[offset:end],
			},
		}
		if err := stream.Send(chunkReq); err != nil {
			t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{contents} at offset %d: %v", spec.path, offset, err)
		}
	}

	hashReq := &fpb.PutRequest{
		Request: &fpb.PutRequest_Hash{
			Hash: &tpb.HashType{
				Method: spec.hashMethod,
				Hash:   spec.wantDigest,
			},
		},
	}
	if err := stream.Send(hashReq); err != nil {
		t.Fatalf("gnoi.file.File.Put(%q) failed to send final PutRequest{hash}: %v", spec.path, err)
	}

	if _, err := stream.CloseAndRecv(); err != nil {
		t.Fatalf("gnoi.file.File.Put(%q) CloseAndRecv() failed: got error %v (code %v), want StatusCode.OK", spec.path, err, status.Code(err))
	}
}

// putFileStatus sends a complete gnoi.file.File.Put exchange (Open, payload
// contents, and the valid SHA256 digest of payload) for remoteFile, bounded by
// rpcTimeout, and returns the CloseAndRecv error. Send errors are ignored
// because the DUT may reject the stream at any point.
func putFileStatus(ctx context.Context, t *testing.T, fc fpb.FileClient, remoteFile string, payload, sha256Digest []byte) error {
	t.Helper()
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	stream, err := fc.Put(rctx)
	if err != nil {
		t.Fatalf("gnoi.file.File.Put failed to open stream: %v", err)
	}
	_ = stream.Send(&fpb.PutRequest{
		Request: &fpb.PutRequest_Open{
			Open: &fpb.PutRequest_Details{
				RemoteFile:  remoteFile,
				Permissions: payloadAPerms,
			},
		},
	})
	_ = stream.Send(&fpb.PutRequest{
		Request: &fpb.PutRequest_Contents{
			Contents: payload,
		},
	})
	_ = stream.Send(&fpb.PutRequest{
		Request: &fpb.PutRequest_Hash{
			Hash: &tpb.HashType{
				Method: tpb.HashType_SHA256,
				Hash:   sha256Digest,
			},
		},
	})
	_, err = stream.CloseAndRecv()
	return err
}

// getFileError starts a gnoi.file.File.Get stream for p, bounded by rpcTimeout,
// and returns the error from opening the stream or from the first Recv. It
// returns nil if the DUT returns a response or cleanly ends the stream.
func getFileError(ctx context.Context, fc fpb.FileClient, p string) error {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	stream, err := fc.Get(rctx, &fpb.GetRequest{RemoteFile: p})
	if err != nil {
		return err
	}
	if _, err := stream.Recv(); err != nil && err != io.EOF {
		return err
	}
	return nil
}

// verifyFileStat checks gnoi.file.File.Stat for a single committed file path,
// verifying path, size, permissions, last_modified, and umask.
func verifyFileStat(ctx context.Context, t *testing.T, fc fpb.FileClient, spec fileSpec) {
	t.Helper()
	resp, err := statFile(ctx, fc, spec.path)
	if err != nil {
		t.Fatalf("gnoi.file.File.Stat(%q) failed: %v", spec.path, err)
	}
	stats := resp.GetStats()
	if len(stats) == 0 {
		t.Fatalf("gnoi.file.File.Stat(%q) returned 0 StatInfo entries, want >= 1", spec.path)
	}

	info := stats[0]
	t.Logf("File.Stat(%q): path=%q size=%d permissions=%d umask=%d last_modified=%d",
		spec.path, info.GetPath(), info.GetSize(), info.GetPermissions(), info.GetUmask(), info.GetLastModified())

	if got := info.GetPath(); got != spec.path && baseName(got) != spec.name {
		t.Errorf("File.Stat(%q) StatInfo.path = %q, want %q", spec.path, got, spec.path)
	}
	if gotSize, wantSize := info.GetSize(), uint64(len(spec.payload)); gotSize != wantSize {
		t.Errorf("File.Stat(%q) StatInfo.size = %d, want %d", spec.path, gotSize, wantSize)
	}
	if info.GetLastModified() == 0 {
		t.Errorf("File.Stat(%q) StatInfo.last_modified = 0, want > 0", spec.path)
	}
	if masked, ok := permissionsMatch(spec.perms, info.GetPermissions(), info.GetUmask()); !ok {
		t.Errorf("File.Stat(%q) StatInfo.permissions = %d, want %d (octal digits, no base conversion) or %d (requested permissions with umask %d applied)", spec.path, info.GetPermissions(), spec.perms, masked, info.GetUmask())
	}
}

// permissionsMatch reports whether a StatInfo.permissions value matches the
// permissions requested in PutRequest.Details. Both values, and the umask, use
// the gnoi/file/file.proto octal-digit encoding (e.g. UNIX mode 0644 is carried
// as 644), so the reported value may equal the requested value or the requested
// value with the reported umask applied (permissions & ~umask). A umask of 0 is
// valid. It also returns the umask-applied value for diagnostics.
func permissionsMatch(want, got, umask uint32) (uint32, bool) {
	if got == want {
		return want, true
	}
	wantMode, err := strconv.ParseUint(strconv.FormatUint(uint64(want), 10), 8, 32)
	if err != nil {
		return want, false
	}
	umaskMode, err := strconv.ParseUint(strconv.FormatUint(uint64(umask), 10), 8, 32)
	if err != nil {
		return want, false
	}
	maskedDigits, err := strconv.ParseUint(strconv.FormatUint(wantMode&^umaskMode, 8), 10, 32)
	if err != nil {
		return want, false
	}
	return uint32(maskedDigits), got == uint32(maskedDigits)
}

// baseName returns the final element of a DUT file path, handling both
// "/dir/name" and "<device>:name" (for example "harddisk:file.txt") forms.
func baseName(p string) string {
	if i := strings.LastIndexAny(p, "/:"); i >= 0 {
		return p[i+1:]
	}
	return p
}

// verifyDirectoryStat checks gnoi.file.File.Stat on the parent scratch
// directory and confirms all expected files are listed with matching byte sizes.
func verifyDirectoryStat(ctx context.Context, t *testing.T, fc fpb.FileClient, scratchDir string, specs []fileSpec) {
	t.Helper()
	resp, err := statFile(ctx, fc, scratchDir)
	if err != nil {
		t.Fatalf("gnoi.file.File.Stat(%q) on directory failed: %v", scratchDir, err)
	}
	foundByName := make(map[string]*fpb.StatInfo)
	for _, st := range resp.GetStats() {
		foundByName[baseName(st.GetPath())] = st
	}
	for _, spec := range specs {
		st, ok := foundByName[spec.name]
		if !ok {
			t.Errorf("Directory File.Stat(%q) missing expected file %q", scratchDir, spec.name)
			continue
		}
		if gotSize, wantSize := st.GetSize(), uint64(len(spec.payload)); gotSize != wantSize {
			t.Errorf("Directory File.Stat(%q) entry %q size = %d, want %d", scratchDir, spec.name, gotSize, wantSize)
		}
	}
}

// unpaddedHex re-renders a lowercase hex digest with each byte formatted as %x
// instead of %02x, which is how a DUT that drops the leading zero of bytes
// < 0x10 renders the digest. It returns "" if hexStr is not valid hex.
func unpaddedHex(hexStr string) string {
	raw, err := hex.DecodeString(hexStr)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range raw {
		fmt.Fprintf(&b, "%x", c)
	}
	return b.String()
}

// verifyErrorDigestHex asserts that every hex digest in a File.Put
// hash-mismatch error message uses the fixed-length, zero-padded unsigned %02x
// encoding (64 chars for SHA256, 32 chars for MD5), and that any digest other
// than the all-zero digest sent by the client equals the expected digest of the
// transmitted payload. Only standalone hex tokens (16+ chars) that are likely
// to be a digest are checked: tokens with the expected digest length, tokens
// that are a suffix of the expected or all-zero digest (omitted leading zeros),
// and the expected digest rendered without per-byte zero padding (dropped
// leading zero on bytes < 0x10). Unrelated hex tokens such as connection or
// trace IDs are ignored. Signed-char sign-extension is checked separately by
// signExtensionHexPattern.
func verifyErrorDigestHex(t *testing.T, errMsg, wantHex string) {
	t.Helper()
	zeroHex := strings.Repeat("0", len(wantHex))
	unpaddedWant := unpaddedHex(wantHex)
	for _, m := range errorDigestHexPattern.FindAllStringSubmatch(errMsg, -1) {
		gotHex := strings.ToLower(m[1])
		isDigest := len(gotHex) == len(wantHex) ||
			strings.HasSuffix(wantHex, gotHex) ||
			strings.HasSuffix(zeroHex, gotHex) ||
			(unpaddedWant != "" && strings.HasSuffix(unpaddedWant, gotHex))
		if !isDigest {
			continue
		}
		switch {
		case len(gotHex) != len(wantHex):
			t.Errorf("gNOI-5.4.3 Defect: error message %q contains digest %q with %d hex chars, want fixed-length zero-padded %d-char hex (e.g. %q)", errMsg, m[1], len(gotHex), len(wantHex), wantHex)
		case gotHex != zeroHex && gotHex != wantHex:
			t.Errorf("gNOI-5.4.3 Defect: error message %q contains digest %q, want the all-zero client digest or the payload digest %q", errMsg, m[1], wantHex)
		}
	}
}

// isStatServerFailure reports whether a gnoi.file.File.Stat error is a server
// or session failure (UNAVAILABLE, UNIMPLEMENTED, PERMISSION_DENIED,
// UNAUTHENTICATED, or RESOURCE_EXHAUSTED), which is never accepted as a valid
// file-absent result or as a valid rejection of an invalid path.
func isStatServerFailure(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.Unimplemented, codes.PermissionDenied, codes.Unauthenticated, codes.ResourceExhausted:
		return true
	}
	return false
}

// isServerFailure reports whether a negative-case gnoi.file.File Put, Get,
// Remove, or TransferToRemote error is a server or session failure
// (UNAVAILABLE, UNAUTHENTICATED, UNIMPLEMENTED, or RESOURCE_EXHAUSTED) rather
// than a rejection of the invalid request, so a crashed, unreachable, or
// session-exhausted gNOI server never passes a negative case. TransferToRemote
// callers accept UNIMPLEMENTED separately.
func isServerFailure(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.Unauthenticated, codes.Unimplemented, codes.ResourceExhausted:
		return true
	}
	return false
}

// verifyFileStatNotFound asserts that gnoi.file.File.Stat returns a non-OK
// gRPC error (for example NOT_FOUND) for a removed or uncommitted file path,
// and reports whether the file is confirmed absent. Failures are reported with
// t.Errorf so the remaining steps and cleanup still run. Server or session
// failures (UNAVAILABLE, UNIMPLEMENTED, PERMISSION_DENIED, UNAUTHENTICATED,
// RESOURCE_EXHAUSTED) and client timeouts are not accepted as file-absent
// results.
func verifyFileStatNotFound(ctx context.Context, t *testing.T, fc fpb.FileClient, path string) bool {
	t.Helper()
	resp, err := statFile(ctx, fc, path)
	if err == nil {
		t.Errorf("gnoi.file.File.Stat(%q) succeeded with %d entries (%+v), want gRPC NOT_FOUND error", path, len(resp.GetStats()), resp.GetStats())
		return false
	}
	if isRPCTimeout(err) {
		t.Errorf("gnoi.file.File.Stat(%q) did not complete within %v: %v, want gRPC NOT_FOUND error", path, rpcTimeout, err)
		return false
	}
	switch code := status.Code(err); {
	case code == codes.NotFound:
	case isStatServerFailure(err):
		t.Errorf("gnoi.file.File.Stat(%q) returned %v (%v): server or session failure, not a valid file-absent result", path, code, err)
		return false
	default:
		t.Logf("gnoi.file.File.Stat(%q) returned non-OK code %v (%v)", path, code, err)
	}
	return true
}

// verifyFileGet downloads a file via server-streaming gnoi.file.File.Get,
// reassembles all GetResponse{contents} chunks, and validates both byte-for-byte
// payload equality and the trailing GetResponse{hash} digest (including
// fixed-length unsigned %02x hex formatting across bytes >= 0x80 and < 0x10).
func verifyFileGet(ctx context.Context, t *testing.T, fc fpb.FileClient, spec fileSpec) {
	t.Helper()
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	stream, err := fc.Get(rctx, &fpb.GetRequest{RemoteFile: spec.path})
	if err != nil {
		t.Fatalf("gnoi.file.File.Get(%q) failed to start stream: %v", spec.path, err)
	}

	var received bytes.Buffer
	var trailingHash *tpb.HashType
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("gnoi.file.File.Get(%q) stream.Recv() failed: %v", spec.path, err)
		}
		switch r := resp.GetResponse().(type) {
		case *fpb.GetResponse_Contents:
			received.Write(r.Contents)
		case *fpb.GetResponse_Hash:
			trailingHash = r.Hash
		}
	}

	if !bytes.Equal(received.Bytes(), spec.payload) {
		t.Errorf("gnoi.file.File.Get(%q) payload mismatch: got %d bytes, want %d bytes", spec.path, received.Len(), len(spec.payload))
	}

	if trailingHash == nil {
		t.Fatalf("gnoi.file.File.Get(%q) stream closed without sending trailing GetResponse{hash}", spec.path)
	}

	gotBytes := trailingHash.GetHash()
	gotHex := hex.EncodeToString(gotBytes)

	// Verify the returned HashType matches the expected digest for its reported
	// HashMethod (or the spec's HashMethod).
	wantMethodDigest, wantMethodHex := computeDigest(t, spec.payload, trailingHash.GetMethod())
	wantHexLen := len(wantMethodDigest) * 2
	if len(gotHex) != wantHexLen {
		t.Errorf("gnoi.file.File.Get(%q) formatted hex digest length = %d (%q), want exact fixed length %d", spec.path, len(gotHex), gotHex, wantHexLen)
	}
	if !bytes.Equal(gotBytes, wantMethodDigest) || gotHex != wantMethodHex {
		t.Errorf("gnoi.file.File.Get(%q) trailing hash mismatch (method=%v): got %q, want %q", spec.path, trailingHash.GetMethod(), gotHex, wantMethodHex)
	}
}

// nulProbeAllowedCodes is the gNOI-5.4.5 Step 4 rejection-criteria allowlist:
// the gRPC status codes accepted as a clean rejection of an embedded NUL-byte
// or path-traversal probe path (INVALID_ARGUMENT is preferred).
// File.TransferToRemote additionally accepts UNIMPLEMENTED. Any other result
// fails the probe: StatusCode.OK, UNAVAILABLE, UNAUTHENTICATED, a client-side
// DEADLINE_EXCEEDED, and any other code such as INTERNAL, RESOURCE_EXHAUSTED,
// ABORTED, ALREADY_EXISTS, or UNIMPLEMENTED on an RPC other than
// File.TransferToRemote.
var nulProbeAllowedCodes = map[codes.Code]bool{
	codes.InvalidArgument:    true,
	codes.FailedPrecondition: true,
	codes.NotFound:           true,
	codes.PermissionDenied:   true,
	codes.Unknown:            true,
}

// nulProbeAllowlistText returns the gNOI-5.4.5 Step 4 rejection allowlist for
// failure messages.
func nulProbeAllowlistText(allowUnimplemented bool) string {
	if allowUnimplemented {
		return "INVALID_ARGUMENT (preferred), FAILED_PRECONDITION, NOT_FOUND, PERMISSION_DENIED, UNKNOWN, or UNIMPLEMENTED"
	}
	return "INVALID_ARGUMENT (preferred), FAILED_PRECONDITION, NOT_FOUND, PERMISSION_DENIED, or UNKNOWN"
}

// probeRecorder applies the gNOI-5.4.5 Step 4 rejection criteria and records
// every Step 4 probe, absence-check, and post-probe RPC that returned
// UNAVAILABLE or RESOURCE_EXHAUSTED, so the Step 4.8 post-probe stability
// check can confirm that no session was exhausted by the rejected requests.
type probeRecorder struct {
	sessionFailures []string
}

// checkRejection reports whether err meets the gNOI-5.4.5 Step 4 rejection
// criteria for the probe described by desc: the RPC completed within
// rpcTimeout with a status in nulProbeAllowedCodes (or UNIMPLEMENTED when
// allowUnimplemented is set, for File.TransferToRemote only). Failures are
// reported with t.Errorf so the remaining probes, Step 5, and cleanup still
// run.
func (r *probeRecorder) checkRejection(t *testing.T, desc string, err error, allowUnimplemented bool) bool {
	t.Helper()
	r.recordSessionFailure(desc, err)
	code := status.Code(err)
	allowlist := nulProbeAllowlistText(allowUnimplemented)
	switch {
	case err == nil:
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned StatusCode.OK, want a rejection (%s); the DUT operated on the path instead of rejecting it", desc, allowlist)
	case isRPCTimeout(err):
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s did not complete within %v: %v, want a rejection (%s)", desc, rpcTimeout, err, allowlist)
	case nulProbeAllowedCodes[code], allowUnimplemented && code == codes.Unimplemented:
		t.Logf("%s properly rejected with code=%v: %v", desc, code, err)
		return true
	default:
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned %v (%v), which is not in the rejection allowlist (%s)", desc, code, err, allowlist)
	}
	return false
}

// recordSessionFailure records a Step 4 RPC that returned UNAVAILABLE or
// RESOURCE_EXHAUSTED for the Step 4.8 post-probe stability check.
func (r *probeRecorder) recordSessionFailure(desc string, err error) {
	if code := status.Code(err); code == codes.Unavailable || code == codes.ResourceExhausted {
		r.sessionFailures = append(r.sessionFailures, fmt.Sprintf("%s returned %v", desc, code))
	}
}

// verifyTruncatedPathAbsent implements the gNOI-5.4.5 Step 4 truncated-path
// absence check: gnoi.file.File.Stat on the truncated path p must return a
// non-OK status that proves absence under the file-absent rule of the gNOI RPC
// Timeout section (NOT_FOUND or another non-OK status; UNAVAILABLE,
// UNIMPLEMENTED, PERMISSION_DENIED, UNAUTHENTICATED, and a client-side
// timeout do not prove absence). The result is also recorded for the Step 4.8
// post-probe stability check.
func (r *probeRecorder) verifyTruncatedPathAbsent(ctx context.Context, t *testing.T, fc fpb.FileClient, p string) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Stat(%q) on the truncated path", p)
	resp, err := statFile(ctx, fc, p)
	r.recordSessionFailure(desc, err)
	switch {
	case err == nil:
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s succeeded with %d entries (%+v), want NOT_FOUND (a file was created at the truncated path)", desc, len(resp.GetStats()), resp.GetStats())
	case isRPCTimeout(err):
		t.Errorf("%s did not complete within %v: %v, want NOT_FOUND", desc, rpcTimeout, err)
	case isStatServerFailure(err):
		t.Errorf("%s returned %v (%v): server or session failure, not a valid file-absent result", desc, status.Code(err), err)
	default:
		t.Logf("%s returned %v (%v): no file was created at the truncated path", desc, status.Code(err), err)
	}
}

// verifyFileSizeUnchanged checks, without aborting the subtest, that
// gnoi.file.File.Stat on spec.path succeeds and reports the exact committed
// size, so the gNOI-5.4.5 Step 4.8 post-probe stability check reports every
// failure and still reaches its remaining checks and Step 5.
func (r *probeRecorder) verifyFileSizeUnchanged(ctx context.Context, t *testing.T, fc fpb.FileClient, spec fileSpec) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Stat(%q)", spec.path)
	wantSize := uint64(len(spec.payload))
	resp, err := statFile(ctx, fc, spec.path)
	r.recordSessionFailure(desc, err)
	if err != nil {
		t.Errorf("%s failed after the Step 4 probes: %v, want the %d-byte committed file", desc, err, wantSize)
		return
	}
	if stats := resp.GetStats(); len(stats) == 0 || stats[0].GetSize() != wantSize {
		t.Errorf("%s returned %+v after the Step 4 probes, want size %d (unchanged)", desc, stats, wantSize)
	}
}

// getStreamAll reads a gnoi.file.File.Get stream for p to completion, bounded
// by rpcTimeout. It returns every GetResponse{contents} byte, the number of
// GetResponse{hash} messages, and the final stream status (nil if the stream
// ended with StatusCode.OK).
func getStreamAll(ctx context.Context, fc fpb.FileClient, p string) ([]byte, int, error) {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	stream, err := fc.Get(rctx, &fpb.GetRequest{RemoteFile: p})
	if err != nil {
		return nil, 0, err
	}
	var contents bytes.Buffer
	hashes := 0
	for {
		resp, err := stream.Recv()
		if err == io.EOF {
			return contents.Bytes(), hashes, nil
		}
		if err != nil {
			return contents.Bytes(), hashes, err
		}
		switch r := resp.GetResponse().(type) {
		case *fpb.GetResponse_Contents:
			contents.Write(r.Contents)
		case *fpb.GetResponse_Hash:
			hashes++
		}
	}
}

// transferToRemoteResponse issues a single gnoi.file.File.TransferToRemote RPC
// bounded by rpcTimeout and returns the response, so the gNOI-5.4.5 Step 4.5
// probe can verify that no TransferToRemoteResponse.hash is returned.
func transferToRemoteResponse(ctx context.Context, fc fpb.FileClient, req *fpb.TransferToRemoteRequest) (*fpb.TransferToRemoteResponse, error) {
	rctx, cancel := rpcContext(ctx)
	defer cancel()
	return fc.TransferToRemote(rctx, req)
}

// verifyProbeTargetIntact checks that the Payload D probe target file still
// exists unmodified after the gNOI-5.4.5 Step 4 probe described by after:
// gnoi.file.File.Stat reports its exact size (49 bytes) and, if checkContents
// is set, gnoi.file.File.Get returns its bytes byte-for-byte. Failures are
// reported with t.Errorf so the remaining probes and cleanup still run. It
// returns whether the file was found intact.
func verifyProbeTargetIntact(ctx context.Context, t *testing.T, fc fpb.FileClient, target fileSpec, checkContents bool, after string) bool {
	t.Helper()
	wantSize := uint64(len(target.payload))
	resp, err := statFile(ctx, fc, target.path)
	if err != nil {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: after %s, gnoi.file.File.Stat(%q) failed: %v, want the %d-byte probe target file to still exist", after, target.path, err, wantSize)
		return false
	}
	stats := resp.GetStats()
	if len(stats) == 0 {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: after %s, gnoi.file.File.Stat(%q) returned 0 StatInfo entries, want the %d-byte probe target file", after, target.path, wantSize)
		return false
	}
	intact := true
	if gotSize := stats[0].GetSize(); gotSize != wantSize {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: after %s, gnoi.file.File.Stat(%q) size = %d, want %d (the probe target file was modified)", after, target.path, gotSize, wantSize)
		intact = false
	}
	if !checkContents {
		return intact
	}
	got, _, err := getStreamAll(ctx, fc, target.path)
	if err != nil {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: after %s, gnoi.file.File.Get(%q) failed: %v, want the %d bytes of Payload D", after, target.path, err, wantSize)
		return false
	}
	if !bytes.Equal(got, target.payload) {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: after %s, gnoi.file.File.Get(%q) returned %d bytes that differ from the %d bytes of Payload D (the probe target file was modified)", after, target.path, len(got), wantSize)
		return false
	}
	return intact
}

// restageProbeTargetIfChanged uploads Payload D again with a complete
// gnoi.file.File.Put stream when the probe described by after modified or
// deleted it (intact is false), so the next gNOI-5.4.5 Step 4 probe, and the
// Step 5 File.Remove, start from the intact 49-byte file and a defect is
// reported only by the probe that caused it.
func restageProbeTargetIfChanged(ctx context.Context, t *testing.T, fc fpb.FileClient, target fileSpec, intact bool, after string) {
	t.Helper()
	if intact {
		return
	}
	t.Logf("Re-staging Payload D at %q after %s modified or removed it, so the next probe starts from the intact file", target.path, after)
	putFileComplete(ctx, t, fc, target)
}

// verifyStatProbeRejected invokes gnoi.file.File.Stat on probe path p and
// verifies that the call meets the gNOI-5.4.5 Step 4 rejection criteria and
// returns no StatInfo entry.
func (r *probeRecorder) verifyStatProbeRejected(ctx context.Context, t *testing.T, fc fpb.FileClient, p string) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Stat(%q)", p)
	resp, err := statFile(ctx, fc, p)
	r.checkRejection(t, desc, err, false)
	if stats := resp.GetStats(); len(stats) > 0 {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned %d StatInfo entries (%+v), want none", desc, len(stats), stats)
	}
}

// verifyGetProbeRejected invokes gnoi.file.File.Get on probe path p and
// verifies that the stream ends with a status that meets the gNOI-5.4.5 Step 4
// rejection criteria, with zero GetResponse{contents} bytes and no
// GetResponse{hash} message.
func (r *probeRecorder) verifyGetProbeRejected(ctx context.Context, t *testing.T, fc fpb.FileClient, p string) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Get(%q)", p)
	contents, hashes, err := getStreamAll(ctx, fc, p)
	r.checkRejection(t, desc, err, false)
	if len(contents) > 0 || hashes > 0 {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s streamed %d GetResponse{contents} bytes and %d GetResponse{hash} messages, want 0 and 0", desc, len(contents), hashes)
	}
}

// lexicalCollapsePath builds the gNOI-5.4.5 Step 4.7 lexical-collapse probe
// path "<scratch_dir>/<nonexistent_dir>/../<name>" by plain string
// concatenation. path.Join and filepath.Join are deliberately not used,
// because they clean the result and would collapse ".." on the client, so the
// DUT would receive only the already-normalized path. A scratch directory that
// ends with ":" (for example "harddisk:") is a device prefix, so the directory
// name is appended directly, matching the dutFilePath construction rule.
func lexicalCollapsePath(scratchDir, name string) string {
	prefix := scratchDir
	if !strings.HasSuffix(prefix, ":") && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return prefix + nonexistentDirName + "/../" + name
}

// verifyLexicalCollapseStat invokes gnoi.file.File.Stat on the gNOI-5.4.5
// Step 4.7 lexical-collapse probe path p. Because gnoi/file/file.proto neither
// requires nor forbids lexical path normalization, the call passes if it
// either meets the rejection criteria with no StatInfo entry, or returns
// StatusCode.OK for exactly the lexically normalized baseline file (size 25).
func (r *probeRecorder) verifyLexicalCollapseStat(ctx context.Context, t *testing.T, fc fpb.FileClient, p string, baseline fileSpec) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Stat(%q)", p)
	resp, err := statFile(ctx, fc, p)
	if err != nil {
		r.checkRejection(t, desc, err, false)
		return
	}
	stats := resp.GetStats()
	wantSize := uint64(len(baseline.payload))
	if len(stats) != 1 || stats[0].GetSize() != wantSize {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned StatusCode.OK with StatInfo %+v, want a rejection (%s) or exactly one entry for the lexically normalized baseline file (size %d)", desc, stats, nulProbeAllowlistText(false), wantSize)
		return
	}
	t.Logf("%s returned StatusCode.OK for the lexically normalized baseline file (size %d); accepted because gnoi/file/file.proto permits lexical path normalization", desc, wantSize)
}

// verifyLexicalCollapseGet invokes gnoi.file.File.Get on the gNOI-5.4.5
// Step 4.7 lexical-collapse probe path p. The call passes if it either meets
// the rejection criteria with zero GetResponse{contents} bytes, or returns
// StatusCode.OK with exactly the 25 bytes of Payload A.
func (r *probeRecorder) verifyLexicalCollapseGet(ctx context.Context, t *testing.T, fc fpb.FileClient, p string, baseline fileSpec) {
	t.Helper()
	desc := fmt.Sprintf("gnoi.file.File.Get(%q)", p)
	contents, _, err := getStreamAll(ctx, fc, p)
	if err != nil {
		r.checkRejection(t, desc, err, false)
		if len(contents) > 0 {
			t.Errorf("gNOI-5.4.5 Step 4 Defect: %s streamed %d GetResponse{contents} bytes before rejecting the path, want 0", desc, len(contents))
		}
		return
	}
	if !bytes.Equal(contents, baseline.payload) {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned StatusCode.OK with %d bytes that differ from the %d bytes of Payload A, want a rejection (%s) or exactly the lexically normalized baseline file", desc, len(contents), len(baseline.payload), nulProbeAllowlistText(false))
		return
	}
	t.Logf("%s returned StatusCode.OK with the %d bytes of Payload A (lexically normalized baseline file); accepted because gnoi/file/file.proto permits lexical path normalization", desc, len(contents))
}

// runEmbeddedNULByteProbes implements gNOI-5.4.5 Step 4 (Embedded NUL-Byte
// Path Rejection), sub-steps 4.1 through 4.8, in the README order. Every NUL
// probe, except the File.Put new-file probe in Step 4.4, places the NUL byte
// directly after the full path of an existing file: baseline is the gNOI-5.4.1
// Payload A file (<scratch_dir>/gnoi_conformance_roundtrip_sha256.txt, 25
// bytes) and probeTarget is the Payload D file
// (<scratch_dir>/gnoi_conformance_nul_probe.txt, 49 bytes). Probing only a
// non-existent prefix would hide truncation behind NOT_FOUND. After each probe
// that can change the probe target (Steps 4.4 overwrite, 4.5 and 4.6), Payload D
// is uploaded again if the probe modified or removed it, so each probe is
// judged on the intact file and a defect is reported only by the probe that
// caused it.
func runEmbeddedNULByteProbes(ctx context.Context, t *testing.T, dut *ondatra.DUTDevice, fc fpb.FileClient, scratchDir string, baselineSpecs []fileSpec, probeTarget fileSpec) {
	t.Helper()
	baseline := baselineSpecs[0]
	r := &probeRecorder{}

	// gNOI-5.4.5 Step 4.1: Stage the probe target file (Payload D) with a
	// complete File.Put stream and verify File.Stat reports size 49. A staging
	// failure is fatal because every later probe depends on Payload D; the
	// deferred cleanup still removes all 17 test file paths.
	t.Log("gNOI-5.4.5 - Step 4.1: Stage the Payload D probe target file via gnoi.file.File.Put and verify File.Stat size 49")
	putFileComplete(ctx, t, fc, probeTarget)
	verifyProbeTargetIntact(ctx, t, fc, probeTarget, false, "staging Payload D")

	nulStatGetPaths := []string{baseline.path + nulSuffixIgnored, baseline.path + nulSuffixLog}

	// gNOI-5.4.5 Step 4.2: File.Stat with an embedded NUL byte after the
	// existing baseline file path is rejected and returns no StatInfo entry.
	t.Log("gNOI-5.4.5 - Step 4.2: File.Stat with an embedded NUL byte after an existing file path")
	for _, p := range nulStatGetPaths {
		r.verifyStatProbeRejected(ctx, t, fc, p)
	}

	// gNOI-5.4.5 Step 4.3: File.Get on the same two paths is rejected with
	// zero GetResponse{contents} bytes and no GetResponse{hash} message.
	t.Log("gNOI-5.4.5 - Step 4.3: File.Get with an embedded NUL byte after an existing file path")
	for _, p := range nulStatGetPaths {
		r.verifyGetProbeRejected(ctx, t, fc, p)
	}

	// gNOI-5.4.5 Step 4.4: File.Put with an embedded NUL byte, on a new file
	// and on the existing probe target file (overwrite), each with Payload A
	// and its valid SHA256 PutRequest{hash}.
	t.Log("gNOI-5.4.5 - Step 4.4: File.Put with an embedded NUL byte (new file and existing-file overwrite)")
	nulTestPath := dutFilePath(scratchDir, fileNameNULTest)
	newFileProbe := nulTestPath + nulSuffixIgnored
	err := putFileStatus(ctx, t, fc, newFileProbe, baseline.payload, baseline.wantDigest)
	r.checkRejection(t, fmt.Sprintf("gnoi.file.File.Put(remote_file=%q)", newFileProbe), err, false)
	// Truncated-path absence check: follows the file-absent rule of the gNOI
	// RPC Timeout section (server or session failures do not prove absence).
	r.verifyTruncatedPathAbsent(ctx, t, fc, nulTestPath)

	overwriteProbe := probeTarget.path + nulSuffixIgnored
	overwriteDesc := fmt.Sprintf("gnoi.file.File.Put(remote_file=%q)", overwriteProbe)
	err = putFileStatus(ctx, t, fc, overwriteProbe, baseline.payload, baseline.wantDigest)
	r.checkRejection(t, overwriteDesc, err, false)
	intact := verifyProbeTargetIntact(ctx, t, fc, probeTarget, true, overwriteDesc)
	restageProbeTargetIfChanged(ctx, t, fc, probeTarget, intact, overwriteDesc)

	// gNOI-5.4.5 Step 4.5: File.TransferToRemote with an embedded NUL byte runs
	// before the File.Remove probe, so a DUT that truncates and deletes the
	// probe target file in Step 4.6 cannot turn this probe into a NOT_FOUND
	// false pass. A valid remote_download is set so the request is not
	// rejected only for a missing remote_download (covered by Step 3), and its
	// target has no file server, so a DUT that wrongly starts the upload fails
	// instead of transferring the file. This is a best-effort guard on
	// TESTBED_DUT: a transfer failure can return a status in the allowlist that
	// cannot be told apart from a clean path rejection.
	t.Log("gNOI-5.4.5 - Step 4.5: File.TransferToRemote with an embedded NUL byte and a valid HTTPS remote_download")
	transferProbe := probeTarget.path + nulSuffixIgnored
	transferReq := &fpb.TransferToRemoteRequest{
		LocalPath: transferProbe,
		RemoteDownload: &cpb.RemoteDownload{
			Path:     nulTransferRemotePath,
			Protocol: cpb.RemoteDownload_HTTPS,
		},
	}
	transferDesc := fmt.Sprintf("gnoi.file.File.TransferToRemote(local_path=%q, remote_download={protocol: HTTPS, path: %q})", transferProbe, nulTransferRemotePath)
	transferResp, err := transferToRemoteResponse(ctx, fc, transferReq)
	r.checkRejection(t, transferDesc, err, true)
	if transferResp.GetHash() != nil {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %s returned TransferToRemoteResponse.hash %+v, want no hash", transferDesc, transferResp.GetHash())
	}
	intact = verifyProbeTargetIntact(ctx, t, fc, probeTarget, false, transferDesc)
	restageProbeTargetIfChanged(ctx, t, fc, probeTarget, intact, transferDesc)

	// gNOI-5.4.5 Step 4.6: File.Remove with an embedded NUL byte is rejected
	// and the probe target file still exists intact.
	t.Log("gNOI-5.4.5 - Step 4.6: File.Remove with an embedded NUL byte after an existing file path")
	removeProbe := probeTarget.path + nulSuffixIgnored
	removeDesc := fmt.Sprintf("gnoi.file.File.Remove(%q)", removeProbe)
	r.checkRejection(t, removeDesc, removeFile(ctx, fc, removeProbe), false)
	intact = verifyProbeTargetIntact(ctx, t, fc, probeTarget, true, removeDesc)
	restageProbeTargetIfChanged(ctx, t, fc, probeTarget, intact, removeDesc)

	// gNOI-5.4.5 Step 4.7: Path-traversal companion probes on File.Stat and
	// File.Get. The relative ".." path violates the absolute-path requirement
	// and must be rejected. The lexical-collapse path reaches the baseline file
	// only through ".." after a non-existent parent directory, and may either
	// be rejected or resolved to exactly its lexically normalized file.
	t.Log("gNOI-5.4.5 - Step 4.7: Path-traversal companion probes on File.Stat and File.Get")
	r.verifyStatProbeRejected(ctx, t, fc, dotDotRelativePath)
	r.verifyGetProbeRejected(ctx, t, fc, dotDotRelativePath)
	lexicalPath := lexicalCollapsePath(scratchDir, fileNameRoundtripSHA256)
	r.verifyLexicalCollapseStat(ctx, t, fc, lexicalPath, baseline)
	r.verifyLexicalCollapseGet(ctx, t, fc, lexicalPath, baseline)

	// gNOI-5.4.5 Step 4.8: Post-probe stability. The gNOI and gNMI servers
	// remain healthy and no session was exhausted by the rejected requests.
	t.Log("gNOI-5.4.5 - Step 4.8: Post-probe stability of the DUT gNOI and gNMI servers")
	if _, err := statFile(ctx, fc, scratchDir); err != nil {
		r.recordSessionFailure(fmt.Sprintf("gnoi.file.File.Stat(%q)", scratchDir), err)
		t.Errorf("gnoi.file.File.Stat(%q) failed after the Step 4 probes: %v, want StatusCode.OK", scratchDir, err)
	}
	for _, spec := range baselineSpecs {
		r.verifyFileSizeUnchanged(ctx, t, fc, spec)
	}
	if _, ok := gnmi.Watch(t, dut, gnmi.OC().System().CurrentDatetime().State(), watchTimeout, func(val *ygnmi.Value[string]) bool {
		v, present := val.Val()
		return present && v != ""
	}).Await(t); !ok {
		t.Errorf("/system/state/current-datetime did not report a non-empty timestamp after the Step 4 probes")
	}
	if len(r.sessionFailures) > 0 {
		t.Errorf("gNOI-5.4.5 Step 4 Defect: %d Step 4 RPCs returned UNAVAILABLE or RESOURCE_EXHAUSTED, want none: %v", len(r.sessionFailures), r.sessionFailures)
	}
}

// TestGNOIFileConformance executes gNOI-5.4: gNOI File Put and Stat Protocol
// Conformance sequentially across subtests gNOI-5.4.1 through gNOI-5.4.5.
func TestGNOIFileConformance(t *testing.T) {
	ctx := context.Background()
	dut := ondatra.DUT(t, "dut")
	fc := dut.RawAPIs().GNOI(t).File()

	var filesRemoved bool
	scratchDir := setupEnvironment(ctx, t, dut, fc, &filesRemoved)

	// Construct the 3 deterministic baseline fileSpecs defined in the README.
	payloadABytes := []byte(payloadAContent)
	payloadADigest, payloadAHex := computeDigest(t, payloadABytes, tpb.HashType_SHA256)
	if payloadAHex != payloadASHA256Hex {
		t.Fatalf("Internal sanity check failed for Payload A SHA256: got %q, want %q", payloadAHex, payloadASHA256Hex)
	}

	payloadBBytes := []byte(payloadBContent)
	payloadBDigest, payloadBHex := computeDigest(t, payloadBBytes, tpb.HashType_MD5)
	if payloadBHex != payloadBMD5Hex {
		t.Fatalf("Internal sanity check failed for Payload B MD5: got %q, want %q", payloadBHex, payloadBMD5Hex)
	}

	payloadCBytes := bytes.Repeat([]byte(payloadCRecord), payloadCRecordCount)
	payloadCDigest, payloadCHex := computeDigest(t, payloadCBytes, tpb.HashType_SHA256)
	if payloadCHex != payloadCSHA256Hex {
		t.Fatalf("Internal sanity check failed for Payload C SHA256: got %q, want %q", payloadCHex, payloadCSHA256Hex)
	}
	if len(payloadCBytes) != multiChunkTotal {
		t.Fatalf("Internal sanity check failed for Payload C size: got %d bytes, want %d (%d x %d bytes)", len(payloadCBytes), multiChunkTotal, multiChunkCount, chunkSize64KB)
	}

	// Payload D: the gNOI-5.4.5 Step 4 embedded NUL-byte probe target file.
	payloadDBytes := []byte(payloadDContent)
	payloadDDigest, payloadDHex := computeDigest(t, payloadDBytes, tpb.HashType_SHA256)
	if payloadDHex != payloadDSHA256Hex {
		t.Fatalf("Internal sanity check failed for Payload D SHA256: got %q, want %q", payloadDHex, payloadDSHA256Hex)
	}
	if len(payloadDBytes) != payloadDSize {
		t.Fatalf("Internal sanity check failed for Payload D size: got %d bytes, want %d", len(payloadDBytes), payloadDSize)
	}
	nulProbeSpec := fileSpec{
		name:       fileNameNULProbe,
		path:       dutFilePath(scratchDir, fileNameNULProbe),
		perms:      payloadDPerms,
		payload:    payloadDBytes,
		chunkSize:  chunkSize64KB,
		hashMethod: tpb.HashType_SHA256,
		wantDigest: payloadDDigest,
		wantHex:    payloadDHex,
	}

	baselineSpecs := []fileSpec{
		{
			name:       fileNameRoundtripSHA256,
			path:       dutFilePath(scratchDir, fileNameRoundtripSHA256),
			perms:      payloadAPerms,
			payload:    payloadABytes,
			chunkSize:  chunkSize64KB,
			hashMethod: tpb.HashType_SHA256,
			wantDigest: payloadADigest,
			wantHex:    payloadAHex,
		},
		{
			name:       fileNameRoundtripMD5,
			path:       dutFilePath(scratchDir, fileNameRoundtripMD5),
			perms:      payloadBPerms,
			payload:    payloadBBytes,
			chunkSize:  chunkSize64KB,
			hashMethod: tpb.HashType_MD5,
			wantDigest: payloadBDigest,
			wantHex:    payloadBHex,
		},
		{
			name:       fileNameMultiChunk256K,
			path:       dutFilePath(scratchDir, fileNameMultiChunk256K),
			perms:      payloadCPerms,
			payload:    payloadCBytes,
			chunkSize:  chunkSize64KB,
			hashMethod: tpb.HashType_SHA256,
			wantDigest: payloadCDigest,
			wantHex:    payloadCHex,
		},
	}

	var scaleSpecs []fileSpec
	for i := 1; i <= scaleFileCount; i++ {
		name := fmt.Sprintf("gnoi_conformance_scale_%02d.txt", i)
		content := []byte(fmt.Sprintf("gnoi-scale-file-%02d-ipv4-198.51.100.%d-ipv6-2001:db8:100::%x\n", i, i, i))
		method := tpb.HashType_SHA256
		if i%2 == 0 {
			method = tpb.HashType_MD5
		}
		digest, hexStr := computeDigest(t, content, method)
		scaleSpecs = append(scaleSpecs, fileSpec{
			name:       name,
			path:       dutFilePath(scratchDir, name),
			perms:      payloadAPerms,
			payload:    content,
			chunkSize:  chunkSize64KB,
			hashMethod: method,
			wantDigest: digest,
			wantHex:    hexStr,
		})
	}

	// gNOI-5.4.1 - Positive Single-Chunk and Multi-Chunk gNOI File.Put,
	// File.Stat, and File.Get Baseline with SHA-256 and MD5 Digest Verification.
	t.Run("gNOI-5.4.1_Positive_File_Put_Stat_Get_Baseline", func(t *testing.T) {
		t.Log("gNOI-5.4.1 - Step 1: Upload baseline single-chunk (SHA256, MD5) and multi-chunk (256 KB) files via gnoi.file.File.Put")
		for _, spec := range baselineSpecs {
			putFileComplete(ctx, t, fc, spec)
		}

		t.Log("gNOI-5.4.1 - Step 2: Verify file metadata via gnoi.file.File.Stat for each file and parent directory")
		for _, spec := range baselineSpecs {
			verifyFileStat(ctx, t, fc, spec)
		}
		verifyDirectoryStat(ctx, t, fc, scratchDir, baselineSpecs)

		t.Log("gNOI-5.4.1 - Step 3: Verify streamed payload and fixed-length unsigned digest via gnoi.file.File.Get")
		for _, spec := range baselineSpecs {
			verifyFileGet(ctx, t, fc, spec)
		}
	})

	// gNOI-5.4.2 - Negative gNOI File.Put Stream Closed Without Trailing
	// HashType Message and Existing-File Preservation.
	t.Run("gNOI-5.4.2_Negative_File_Put_Without_Trailing_HashType", func(t *testing.T) {
		incompletePath := dutFilePath(scratchDir, fileNameIncompleteNoHash)

		t.Log("gNOI-5.4.2 - Step 1: Open gnoi.file.File.Put stream, send Open + Contents, and close stream without trailing PutRequest{hash}")
		putCtx, putCancel := rpcContext(ctx)
		defer putCancel()
		stream, err := fc.Put(putCtx)
		if err != nil {
			t.Fatalf("gnoi.file.File.Put(%q) failed to open stream: %v", incompletePath, err)
		}
		if err := stream.Send(&fpb.PutRequest{
			Request: &fpb.PutRequest_Open{
				Open: &fpb.PutRequest_Details{
					RemoteFile:  incompletePath,
					Permissions: payloadAPerms,
				},
			},
		}); err != nil {
			t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{open}: %v", incompletePath, err)
		}
		if err := stream.Send(&fpb.PutRequest{
			Request: &fpb.PutRequest_Contents{
				Contents: []byte(incompleteNoHashPayload),
			},
		}); err != nil {
			t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{contents}: %v", incompletePath, err)
		}

		t.Log("gNOI-5.4.2 - Step 2: Dual assertion — verify CloseAndRecv returns non-OK gRPC error AND temporary file is removed")
		putResp, putErr := stream.CloseAndRecv()
		switch {
		case putErr == nil || status.Code(putErr) == codes.OK:
			t.Errorf("gNOI-5.4.2 Defect: gnoi.file.File.Put(%q) closed without trailing PutRequest{hash} returned StatusCode.OK (resp=%+v), want non-OK gRPC error (INVALID_ARGUMENT, ABORTED, or FAILED_PRECONDITION)", incompletePath, putResp)
		case isRPCTimeout(putErr):
			t.Errorf("gNOI-5.4.2 Defect: DUT did not terminate gnoi.file.File.Put(%q) within %v after the client half-closed the stream without trailing PutRequest{hash}: %v, want non-OK gRPC error (INVALID_ARGUMENT, ABORTED, or FAILED_PRECONDITION)", incompletePath, rpcTimeout, putErr)
		case isServerFailure(putErr):
			t.Errorf("gnoi.file.File.Put(%q) without trailing hash returned %v (%v): server or session failure, want INVALID_ARGUMENT, ABORTED, or FAILED_PRECONDITION", incompletePath, status.Code(putErr), putErr)
		default:
			t.Logf("gnoi.file.File.Put(%q) without trailing hash properly rejected with status=%v: %v", incompletePath, status.Code(putErr), putErr)
		}

		verifyFileStatNotFound(ctx, t, fc, incompletePath)
		getCtx, getCancel := rpcContext(ctx)
		defer getCancel()
		getStream, getErr := fc.Get(getCtx, &fpb.GetRequest{RemoteFile: incompletePath})
		if getErr == nil {
			_, recvErr := getStream.Recv()
			switch {
			case recvErr == nil || recvErr == io.EOF:
				t.Errorf("gnoi.file.File.Get(%q) succeeded on incomplete file closed without hash, want NOT_FOUND error", incompletePath)
			case isRPCTimeout(recvErr):
				t.Errorf("gnoi.file.File.Get(%q) did not complete within %v: %v, want NOT_FOUND error", incompletePath, rpcTimeout, recvErr)
			case isServerFailure(recvErr):
				t.Errorf("gnoi.file.File.Get(%q) returned %v (%v): server or session failure, want NOT_FOUND error", incompletePath, status.Code(recvErr), recvErr)
			}
		} else if isRPCTimeout(getErr) {
			t.Errorf("gnoi.file.File.Get(%q) did not complete within %v: %v, want NOT_FOUND error", incompletePath, rpcTimeout, getErr)
		} else if isServerFailure(getErr) {
			t.Errorf("gnoi.file.File.Get(%q) returned %v (%v): server or session failure, want NOT_FOUND error", incompletePath, status.Code(getErr), getErr)
		}

		t.Log("gNOI-5.4.2 - Step 3: Verify existing committed baseline files from gNOI-5.4.1 remain intact")
		for _, spec := range baselineSpecs {
			verifyFileStat(ctx, t, fc, spec)
			verifyFileGet(ctx, t, fc, spec)
		}
	})

	// gNOI-5.4.3 - Negative gNOI File.Put Mismatched HashType Digest Rejection
	// and Error Hex Formatting Validation.
	t.Run("gNOI-5.4.3_Negative_File_Put_Mismatched_HashType_Digest", func(t *testing.T) {
		mismatchPath := dutFilePath(scratchDir, fileNameHashMismatch)

		mismatchCases := []struct {
			desc       string
			stepLabel  string
			payload    []byte
			method     tpb.HashType_HashMethod
			sentDigest []byte
			wantHex    string
		}{
			{
				desc:       "SHA256_Mismatched_AllZero_Digest",
				stepLabel:  "gNOI-5.4.3 - Steps 1 & 2 (SHA256)",
				payload:    payloadABytes,
				method:     tpb.HashType_SHA256,
				sentDigest: make([]byte, 32),
				wantHex:    payloadASHA256Hex,
			},
			{
				desc:       "MD5_Mismatched_AllZero_Digest",
				stepLabel:  "gNOI-5.4.3 - Step 3 (MD5)",
				payload:    payloadBBytes,
				method:     tpb.HashType_MD5,
				sentDigest: make([]byte, 16),
				wantHex:    payloadBMD5Hex,
			},
			{
				desc:      "UNSPECIFIED_HashMethod_Rejected",
				stepLabel: "gNOI-5.4.3 - Step 3b (UNSPECIFIED HashMethod)",
				payload:   payloadABytes,
				method:    tpb.HashType_UNSPECIFIED,
				// The valid Payload A SHA256 digest is sent so a DUT that
				// treats UNSPECIFIED as SHA256 accepts the digest instead of
				// rejecting it as a mismatch; only rejection of the UNSPECIFIED
				// method itself passes.
				sentDigest: payloadADigest,
				wantHex:    payloadASHA256Hex,
			},
		}

		for _, tc := range mismatchCases {
			t.Run(tc.desc, func(t *testing.T) {
				t.Logf("%s: Transmit gnoi.file.File.Put with intentionally mismatched %v digest", tc.stepLabel, tc.method)
				rctx, cancel := rpcContext(ctx)
				defer cancel()
				stream, err := fc.Put(rctx)
				if err != nil {
					t.Fatalf("gnoi.file.File.Put(%q) failed to open stream: %v", mismatchPath, err)
				}
				if err := stream.Send(&fpb.PutRequest{
					Request: &fpb.PutRequest_Open{
						Open: &fpb.PutRequest_Details{
							RemoteFile:  mismatchPath,
							Permissions: payloadAPerms,
						},
					},
				}); err != nil {
					t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{open}: %v", mismatchPath, err)
				}
				if err := stream.Send(&fpb.PutRequest{
					Request: &fpb.PutRequest_Contents{
						Contents: tc.payload,
					},
				}); err != nil {
					t.Fatalf("gnoi.file.File.Put(%q) failed to send PutRequest{contents}: %v", mismatchPath, err)
				}
				if err := stream.Send(&fpb.PutRequest{
					Request: &fpb.PutRequest_Hash{
						Hash: &tpb.HashType{
							Method: tc.method,
							Hash:   tc.sentDigest,
						},
					},
				}); err != nil && err != io.EOF {
					t.Logf("stream.Send(PutRequest{hash}) returned immediate error: %v", err)
				}

				_, putErr := stream.CloseAndRecv()
				switch {
				case putErr == nil || status.Code(putErr) == codes.OK:
					t.Errorf("gnoi.file.File.Put(%q) with mismatched %v digest returned StatusCode.OK, want non-OK gRPC error", mismatchPath, tc.method)
				case isRPCTimeout(putErr):
					t.Errorf("gNOI-5.4.3 Defect: DUT did not complete gnoi.file.File.Put(%q) with mismatched %v digest within %v: %v, want non-OK gRPC error", mismatchPath, tc.method, rpcTimeout, putErr)
				case isServerFailure(putErr):
					t.Errorf("gnoi.file.File.Put(%q) with mismatched %v digest returned %v (%v): server or session failure, want a rejection of the mismatched digest", mismatchPath, tc.method, status.Code(putErr), putErr)
				default:
					errMsg := status.Convert(putErr).Message()
					t.Logf("gnoi.file.File.Put(%q) with mismatched %v digest rejected with code=%v message=%q", mismatchPath, tc.method, status.Code(putErr), errMsg)
					if signExtensionHexPattern.MatchString(errMsg) {
						t.Errorf("gNOI-5.4.3 Defect: error message %q contains signed-char ffffff sign-extension on digest bytes >= 0x80 (want clean %d-char hex %q)", errMsg, len(tc.wantHex), tc.wantHex)
					}
					if tc.method != tpb.HashType_UNSPECIFIED {
						verifyErrorDigestHex(t, errMsg, tc.wantHex)
					}
				}

				verifyFileStatNotFound(ctx, t, fc, mismatchPath)
			})
		}

		t.Log("gNOI-5.4.3 - Step 4: Confirm gNOI-5.4.1 baseline files remain intact")
		for _, spec := range baselineSpecs {
			verifyFileStat(ctx, t, fc, spec)
		}
	})

	// gNOI-5.4.4 - Modest Scale: Multi-File Batch Staging (10 Files), Directory
	// File.Stat, and Mount-Point Telemetry.
	t.Run("gNOI-5.4.4_Modest_Scale_Multi_File_Batch_And_Telemetry", func(t *testing.T) {
		t.Log("gNOI-5.4.4 - Step 1: Stage 10 additional files across SHA256 and MD5")
		for _, spec := range scaleSpecs {
			putFileComplete(ctx, t, fc, spec)
		}

		t.Log("gNOI-5.4.4 - Step 2: Verify directory-level File.Stat across all 13 committed files and streamed File.Get on all 10 scale files")
		allCommitted := append([]fileSpec{}, baselineSpecs...)
		allCommitted = append(allCommitted, scaleSpecs...)
		verifyDirectoryStat(ctx, t, fc, scratchDir, allCommitted)

		for _, spec := range scaleSpecs {
			verifyFileStat(ctx, t, fc, spec)
			verifyFileGet(ctx, t, fc, spec)
		}

		t.Log("gNOI-5.4.4 - Step 3: Verify storage mount-point telemetry via gNMI Subscribe ONCE (gnmi.GetAll / gnmi.LookupAll)")
		verifyMountPointsTelemetry(t, dut)
	})

	// gNOI-5.4.5 - Protocol-Level Mandatory Negative Cases and Final
	// File.Remove Verification.
	t.Run("gNOI-5.4.5_Protocol_Negative_Cases_And_Final_Remove", func(t *testing.T) {
		t.Log("gNOI-5.4.5 - Step 1: Negative Case — Protocol sequence violation (PutRequest{contents} sent before PutRequest{open})")
		seqCtx, seqCancel := rpcContext(ctx)
		defer seqCancel()
		seqStream, err := fc.Put(seqCtx)
		if err != nil {
			t.Fatalf("gnoi.file.File.Put failed to open stream: %v", err)
		}
		_ = seqStream.Send(&fpb.PutRequest{
			Request: &fpb.PutRequest_Contents{
				Contents: []byte(contentsBeforeOpenData),
			},
		})
		if _, seqErr := seqStream.CloseAndRecv(); seqErr == nil || status.Code(seqErr) == codes.OK {
			t.Errorf("gnoi.file.File.Put with PutRequest{contents} sent before PutRequest{open} returned StatusCode.OK, want non-OK gRPC error")
		} else if isRPCTimeout(seqErr) {
			t.Errorf("gnoi.file.File.Put with PutRequest{contents} sent before PutRequest{open} did not complete within %v: %v, want non-OK gRPC error", rpcTimeout, seqErr)
		} else if isServerFailure(seqErr) {
			t.Errorf("gnoi.file.File.Put with PutRequest{contents} sent before PutRequest{open} returned %v (%v): server or session failure, want INVALID_ARGUMENT or FAILED_PRECONDITION", status.Code(seqErr), seqErr)
		} else {
			t.Logf("PutRequest{contents} before PutRequest{open} properly rejected with code=%v: %v", status.Code(seqErr), seqErr)
		}

		t.Log("gNOI-5.4.5 - Step 2: Negative Case — Invalid remote_file (empty, relative, and existing directory) in PutRequest{open}")
		for _, badPutPath := range []string{"", relativePutFilePath, scratchDir} {
			if putErr := putFileStatus(ctx, t, fc, badPutPath, payloadABytes, payloadADigest); putErr == nil || status.Code(putErr) == codes.OK {
				t.Errorf("gnoi.file.File.Put(remote_file=%q) returned StatusCode.OK, want non-OK gRPC error (remote_file must be an absolute file path)", badPutPath)
			} else if isRPCTimeout(putErr) {
				t.Errorf("gnoi.file.File.Put(remote_file=%q) did not complete within %v: %v, want non-OK gRPC error (remote_file must be an absolute file path)", badPutPath, rpcTimeout, putErr)
			} else if isServerFailure(putErr) {
				t.Errorf("gnoi.file.File.Put(remote_file=%q) returned %v (%v): server or session failure, want INVALID_ARGUMENT or FAILED_PRECONDITION", badPutPath, status.Code(putErr), putErr)
			} else {
				t.Logf("gnoi.file.File.Put(remote_file=%q) properly rejected with code=%v: %v", badPutPath, status.Code(putErr), putErr)
			}
		}
		if _, err := statFile(ctx, fc, scratchDir); err != nil {
			t.Errorf("gnoi.file.File.Stat(%q) failed after File.Put to the directory path: %v, want scratch directory to remain intact", scratchDir, err)
		}

		t.Log("gNOI-5.4.5 - Step 3: Negative Case — File.Stat, File.Get, File.Remove, and File.TransferToRemote on non-existent, empty, relative, and directory paths")
		nonExistentPath := dutFilePath(scratchDir, fileNameNonExistent)

		for _, badStatPath := range []string{"", relativeTestFilePath} {
			if statResp, statErr := statFile(ctx, fc, badStatPath); statErr == nil || status.Code(statErr) == codes.OK {
				t.Errorf("gnoi.file.File.Stat(%q) returned StatusCode.OK (%+v), want non-OK gRPC error (INVALID_ARGUMENT or NOT_FOUND)", badStatPath, statResp)
			} else if isRPCTimeout(statErr) {
				t.Errorf("gnoi.file.File.Stat(%q) did not complete within %v: %v, want non-OK gRPC error (INVALID_ARGUMENT or NOT_FOUND)", badStatPath, rpcTimeout, statErr)
			} else if isStatServerFailure(statErr) {
				t.Errorf("gnoi.file.File.Stat(%q) returned %v (%v): server or session failure, want INVALID_ARGUMENT or NOT_FOUND", badStatPath, status.Code(statErr), statErr)
			} else {
				t.Logf("gnoi.file.File.Stat(%q) properly rejected with code=%v: %v", badStatPath, status.Code(statErr), statErr)
			}
		}

		for _, badGetPath := range []string{nonExistentPath, "", relativeTestFilePath} {
			if getErr := getFileError(ctx, fc, badGetPath); getErr == nil {
				t.Errorf("gnoi.file.File.Get(%q) succeeded, want non-OK gRPC error", badGetPath)
			} else if isRPCTimeout(getErr) {
				t.Errorf("gnoi.file.File.Get(%q) did not complete within %v: %v, want non-OK gRPC error", badGetPath, rpcTimeout, getErr)
			} else if isServerFailure(getErr) {
				t.Errorf("gnoi.file.File.Get(%q) returned %v (%v): server or session failure, want NOT_FOUND or INVALID_ARGUMENT", badGetPath, status.Code(getErr), getErr)
			} else {
				t.Logf("gnoi.file.File.Get(%q) properly rejected with code=%v: %v", badGetPath, status.Code(getErr), getErr)
			}
		}

		for _, badRmPath := range []string{nonExistentPath, "", scratchDir} {
			if rmErr := removeFile(ctx, fc, badRmPath); rmErr == nil || status.Code(rmErr) == codes.OK {
				t.Errorf("gnoi.file.File.Remove(%q) returned StatusCode.OK, want non-OK gRPC error", badRmPath)
			} else if isRPCTimeout(rmErr) {
				t.Errorf("gnoi.file.File.Remove(%q) did not complete within %v: %v, want non-OK gRPC error", badRmPath, rpcTimeout, rmErr)
			} else if isServerFailure(rmErr) {
				t.Errorf("gnoi.file.File.Remove(%q) returned %v (%v): server or session failure, want a rejection of the invalid path", badRmPath, status.Code(rmErr), rmErr)
			} else {
				t.Logf("gnoi.file.File.Remove(%q) properly rejected with code=%v: %v", badRmPath, status.Code(rmErr), rmErr)
			}
		}
		if _, err := statFile(ctx, fc, scratchDir); err != nil {
			t.Errorf("gnoi.file.File.Stat(%q) failed after File.Remove on the directory path: %v, want scratch directory to remain intact", scratchDir, err)
		}

		// local_path names a committed baseline file (still present until Step 5)
		// so the rejection is attributable to the missing remote_download rather
		// than to a missing local file.
		transferReqs := []*fpb.TransferToRemoteRequest{
			{},
			{LocalPath: baselineSpecs[0].path},
		}
		for _, trReq := range transferReqs {
			if trErr := transferToRemote(ctx, fc, trReq); trErr == nil || status.Code(trErr) == codes.OK {
				t.Errorf("gnoi.file.File.TransferToRemote(%+v) returned StatusCode.OK, want non-OK gRPC error (INVALID_ARGUMENT, NOT_FOUND, or UNIMPLEMENTED)", trReq)
			} else if isRPCTimeout(trErr) {
				t.Errorf("gnoi.file.File.TransferToRemote(%+v) did not complete within %v: %v, want non-OK gRPC error (INVALID_ARGUMENT, NOT_FOUND, or UNIMPLEMENTED)", trReq, rpcTimeout, trErr)
			} else if status.Code(trErr) != codes.Unimplemented && isServerFailure(trErr) {
				t.Errorf("gnoi.file.File.TransferToRemote(%+v) returned %v (%v): server or session failure, want INVALID_ARGUMENT, NOT_FOUND, or UNIMPLEMENTED", trReq, status.Code(trErr), trErr)
			} else {
				t.Logf("gnoi.file.File.TransferToRemote(%+v) properly rejected with code=%v: %v", trReq, status.Code(trErr), trErr)
			}
		}

		// gNOI-5.4.5 Step 4 - Embedded NUL-Byte Path Rejection (sub-steps 4.1
		// through 4.8).
		runEmbeddedNULByteProbes(ctx, t, dut, fc, scratchDir, baselineSpecs, nulProbeSpec)

		// gNOI-5.4.5 Step 5 - Final File.Remove across the 3 gNOI-5.4.1 baseline
		// files, the 10 gNOI-5.4.4 scale files, and the Payload D probe target
		// file from Step 4.
		t.Log("gNOI-5.4.5 - Step 5: Final gnoi.file.File.Remove verification across all 14 committed files")
		allCommitted := append([]fileSpec{}, baselineSpecs...)
		allCommitted = append(allCommitted, scaleSpecs...)
		allCommitted = append(allCommitted, nulProbeSpec)
		allRemoved := true
		for _, spec := range allCommitted {
			if err := removeFile(ctx, fc, spec.path); err != nil {
				t.Errorf("gnoi.file.File.Remove(%q) failed: %v", spec.path, err)
				allRemoved = false
			}
			if !verifyFileStatNotFound(ctx, t, fc, spec.path) {
				allRemoved = false
			}
		}
		// Skip the deferred cleanup only if every file was removed; otherwise
		// the cleanup retries removal of all test files.
		filesRemoved = allRemoved
	})
}
