// Copyright 2022 Google LLC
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

package packet_link_qualification_test

import (
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/gnoi/plq"
	"github.com/openconfig/ondatra"
)

const (
	// numLinkPairs is the number of 100G link pairs qualified concurrently: port1 <-> port2 and
	// port3 <-> port4.
	numLinkPairs = 2
	// qualificationDuration is the active traffic duration of each qualification.
	qualificationDuration = 180 * time.Second
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

// TestPacketLinkQualification validates gNOI-2.4: Capabilities, error handling and List/Delete
// (gNOI-2.4.1), then concurrent qualification of both 100G link pairs on singleton interfaces
// (gNOI-2.4.2) and on static LAG member links (gNOI-2.4.3). Each interface's qualification is
// created with its own Create RPC, all issued concurrently, and qualification deletion is
// asserted with Delete and List.
func TestPacketLinkQualification(t *testing.T) {
	plq.Run(t, plq.Config{
		TargetSpeed:   ondatra.Speed100Gb,
		NumLinkPairs:  numLinkPairs,
		TestDuration:  qualificationDuration,
		RunLAGSubtest: true,
		PerPortCreate: true,
		StrictDelete:  true,
	})
}
