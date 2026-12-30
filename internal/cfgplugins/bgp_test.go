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

package cfgplugins

import "testing"

func TestEOSSupportsGlobalPrefixLimitReceived(t *testing.T) {
	tests := []struct {
		name          string
		version       string
		wantSupported bool
		wantOK        bool
	}{
		{
			name:          "4.36.0FX",
			version:       "4.36.0FX",
			wantSupported: false,
			wantOK:        true,
		},
		{
			name:          "4.36.2FX custom suffix",
			version:       "4.36.2FX-custom",
			wantSupported: false,
			wantOK:        true,
		},
		{
			name:          "4.37.0F boundary",
			version:       "4.37.0F",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "4.37.0FX custom suffix",
			version:       "4.37.0FX-custom",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "4.37.1F engineering build",
			version:       "4.37.1F-41234567.4371F (engineering build)",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "EOS prefix",
			version:       "EOS-4.37.0F",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "EOS prefix older",
			version:       "eos-4.35.1F",
			wantSupported: false,
			wantOK:        true,
		},
		{
			name:          "4.38.0F",
			version:       "4.38.0F",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "major 5",
			version:       "5.0.0F",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "major 3",
			version:       "3.99.0F",
			wantSupported: false,
			wantOK:        true,
		},
		{
			name:          "whitespace padded",
			version:       "  4.37.1F  ",
			wantSupported: true,
			wantOK:        true,
		},
		{
			name:          "kne non-numeric eos",
			version:       "eos",
			wantSupported: false,
			wantOK:        false,
		},
		{
			name:          "empty",
			version:       "",
			wantSupported: false,
			wantOK:        false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSupported, gotOK := eosSupportsGlobalPrefixLimitReceived(tc.version)
			if gotSupported != tc.wantSupported || gotOK != tc.wantOK {
				t.Errorf("eosSupportsGlobalPrefixLimitReceived(%q) = (%v, %v), want (%v, %v)",
					tc.version, gotSupported, gotOK, tc.wantSupported, tc.wantOK)
			}
		})
	}
}
