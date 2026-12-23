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

package fptest

import "testing"

func TestNetworkInstanceInterfaceID(t *testing.T) {
	for _, tc := range []struct {
		name         string
		subinterface uint32
		want         string
	}{
		{"ethernet-1/1", 0, "ethernet-1/1.0"},
		{"et-0/0/4", 123, "et-0/0/4.123"},
	} {
		if got := NetworkInstanceInterfaceID(tc.name, tc.subinterface); got != tc.want {
			t.Errorf("NetworkInstanceInterfaceID(%q, %d) = %q, want %q", tc.name, tc.subinterface, got, tc.want)
		}
	}
}
