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
