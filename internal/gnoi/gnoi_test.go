// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package gnoi

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	spb "github.com/openconfig/gnoi/system"
	tpb "github.com/openconfig/gnoi/types"
	"github.com/openconfig/ondatra"
	"google.golang.org/protobuf/testing/protocmp"
)

func TestRebootSubcomponentRequest(t *testing.T) {
	tests := []struct {
		desc        string
		useNameOnly bool
		wantPath    *tpb.Path
	}{{
		desc: "openconfig path",
		wantPath: &tpb.Path{
			Origin: "openconfig",
			Elem: []*tpb.PathElem{
				{Name: "components"},
				{Name: "component", Key: map[string]string{"name": "CC0"}},
			},
		},
	}, {
		desc:        "name only",
		useNameOnly: true,
		wantPath:    &tpb.Path{Elem: []*tpb.PathElem{{Name: "CC0"}}},
	}}
	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			want := &spb.RebootRequest{
				Method:        spb.RebootMethod_COLD,
				Message:       "msg",
				Subcomponents: []*tpb.Path{tc.wantPath},
			}
			got := RebootSubcomponentRequest("CC0", "msg", tc.useNameOnly)
			if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
				t.Errorf("RebootSubcomponentRequest() diff (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRebootChassisRequest(t *testing.T) {
	want := &spb.RebootRequest{
		Method:  spb.RebootMethod_COLD,
		Message: "msg",
		Force:   true,
	}
	got := RebootChassisRequest("msg")
	if diff := cmp.Diff(want, got, protocmp.Transform()); diff != "" {
		t.Errorf("RebootChassisRequest() diff (-want +got):\n%s", diff)
	}
	if len(got.GetSubcomponents()) != 0 {
		t.Errorf("RebootChassisRequest() has subcomponents %v, want none", got.GetSubcomponents())
	}
}

func TestDaemonProcessCandidates(t *testing.T) {
	tests := []struct {
		name    string
		vendor  ondatra.Vendor
		daemon  Daemon
		want    []string
		wantErr bool
	}{
		{
			name:   "arista_ocagent_has_openconfig_fallback",
			vendor: ondatra.ARISTA,
			daemon: OCAGENT,
			want:   []string{"Octa", "OpenConfig"},
		},
		{
			name:   "arista_gribi_unchanged",
			vendor: ondatra.ARISTA,
			daemon: GRIBI,
			want:   []string{"Gribi"},
		},
		{
			name:   "arista_p4rt_unchanged",
			vendor: ondatra.ARISTA,
			daemon: P4RT,
			want:   []string{"P4Runtime"},
		},
		{
			name:   "cisco_ocagent_unchanged",
			vendor: ondatra.CISCO,
			daemon: OCAGENT,
			want:   []string{"emsd"},
		},
		{
			name:   "juniper_ocagent_unchanged",
			vendor: ondatra.JUNIPER,
			daemon: OCAGENT,
			want:   []string{"mgd-api"},
		},
		{
			name:   "nokia_ocagent_unchanged",
			vendor: ondatra.NOKIA,
			daemon: OCAGENT,
			want:   []string{"sr_oc_mgmt_server"},
		},
		{
			name:    "unsupported_vendor",
			vendor:  ondatra.Vendor(999),
			daemon:  OCAGENT,
			wantErr: true,
		},
		{
			name:    "undefined_daemon_for_vendor",
			vendor:  ondatra.CISCO,
			daemon:  ISIS,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := daemonProcessCandidates(tc.vendor, tc.daemon)
			if (err != nil) != tc.wantErr {
				t.Fatalf("daemonProcessCandidates(%v, %v) err = %v, wantErr %v", tc.vendor, tc.daemon, err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("daemonProcessCandidates(%v, %v) mismatch (-want +got):\n%s", tc.vendor, tc.daemon, diff)
			}
		})
	}
}

func TestResolveProcessCandidate(t *testing.T) {
	tests := []struct {
		name        string
		candidates  []string
		running     map[string]uint64
		wantName    string
		wantPID     uint64
		wantQueried []string
	}{
		{
			name:        "primary_octa_running_short_circuits",
			candidates:  []string{"Octa", "OpenConfig"},
			running:     map[string]uint64{"Octa": 1234},
			wantName:    "Octa",
			wantPID:     1234,
			wantQueried: []string{"Octa"},
		},
		{
			name:        "octa_absent_falls_back_to_openconfig",
			candidates:  []string{"Octa", "OpenConfig"},
			running:     map[string]uint64{"OpenConfig": 5678},
			wantName:    "OpenConfig",
			wantPID:     5678,
			wantQueried: []string{"Octa", "OpenConfig"},
		},
		{
			name:        "neither_running_returns_zero",
			candidates:  []string{"Octa", "OpenConfig"},
			running:     map[string]uint64{},
			wantName:    "",
			wantPID:     0,
			wantQueried: []string{"Octa", "OpenConfig"},
		},
		{
			name:        "single_candidate_non_arista_vendor",
			candidates:  []string{"mgd-api"},
			running:     map[string]uint64{"mgd-api": 4242},
			wantName:    "mgd-api",
			wantPID:     4242,
			wantQueried: []string{"mgd-api"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var queried []string
			gotName, gotPID := resolveProcessCandidate(tc.candidates, func(name string) uint64 {
				queried = append(queried, name)
				return tc.running[name]
			})
			if gotName != tc.wantName || gotPID != tc.wantPID {
				t.Errorf("resolveProcessCandidate(%v) = (%q, %d), want (%q, %d)", tc.candidates, gotName, gotPID, tc.wantName, tc.wantPID)
			}
			if diff := cmp.Diff(tc.wantQueried, queried); diff != "" {
				t.Errorf("resolveProcessCandidate(%v) queried mismatch (-want +got):\n%s", tc.candidates, diff)
			}
		})
	}
}
