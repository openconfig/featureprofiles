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

package zr_firmware_version_test

import (
	"flag"
	"reflect"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/samplestream"
	"github.com/openconfig/featureprofiles/internal/telemetry/transceiver"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygot/ygot"
)

const (
	targetOutputPower = -10
	frequency         = 193100000
	timeout           = 10 * time.Minute
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

var (
	operationalModeFlag = flag.Int("operational_mode", 0, "vendor-specific operational-mode for the channel.")
	operationalMode     uint16
)

// Topology: dut:port1 <--> port2:dut

func configInterface(t *testing.T, dut1 *ondatra.DUTDevice, dp *ondatra.Port, enable bool) {
	d := &oc.Root{}
	i := d.GetOrCreateInterface(dp.Name())
	i.Enabled = ygot.Bool(enable)
	i.Type = oc.IETFInterfaces_InterfaceType_ethernetCsmacd
	gnmi.Replace(t, dut1, gnmi.OC().Interface(dp.Name()).Config(), i)
	componentName := components.OpticalChannelComponentFromPort(t, dut1, dp)
	// Set config container leaf for optical channel
	cfgplugins.ConfigOpticalChannel(t, dut1, componentName, frequency, targetOutputPower, operationalMode)
}

func verifyFirmwareVersionValue(t *testing.T, dut1 *ondatra.DUTDevice, pStream *samplestream.SampleStream[string]) {
	firmwareVersionSample := pStream.Next()
	if firmwareVersionSample == nil {
		t.Fatalf("Firmware telemetry %v was not streamed in the most recent subscription interval", firmwareVersionSample)
	}
	firmwareVersionVal, ok := firmwareVersionSample.Val()
	if !ok {
		t.Fatalf("Firmware version %q telemetry is not present", firmwareVersionSample)
	}
	// Check firmware version return value of correct type
	if reflect.TypeOf(firmwareVersionVal).Kind() != reflect.String {
		t.Fatalf("Return value is not type string")
	}
}

func TestZRFirmwareVersionState(t *testing.T) {
	dut1 := ondatra.DUT(t, "dut")
	dp1 := dut1.Port(t, "port1")
	dp2 := dut1.Port(t, "port2")
	t.Logf("dut1: %v", dut1)
	t.Logf("dut1 dp1 name: %v", dp1.Name())
	operationalMode = uint16(*operationalModeFlag)
	operationalMode = cfgplugins.InterfaceInitialize(t, dut1, operationalMode)
	cfgplugins.InterfaceConfig(t, dut1, dp1)
	cfgplugins.InterfaceConfig(t, dut1, dp2)
	gnmi.Await(t, dut1, gnmi.OC().Interface(dp1.Name()).OperStatus().State(), timeout, oc.Interface_OperStatus_UP)
	transceiverName := gnmi.Get(t, dut1, gnmi.OC().Interface(dp1.Name()).Transceiver().State())
	// Check if TRANSCEIVER is of type 400ZR
	if dp1.PMD() != ondatra.PMD400GBASEZR {
		t.Fatalf("%s Transceiver is not 400ZR its of type: %v", transceiverName, dp1.PMD())
	}
	component1 := gnmi.OC().Component(transceiverName)

	p1Stream := samplestream.New(t, dut1, component1.FirmwareVersion().State(), 10*time.Second)

	verifyFirmwareVersionValue(t, dut1, p1Stream)

	p1Stream.Close()
}

func TestZRFirmwareVersionStateInterfaceFlap(t *testing.T) {
	dut1 := ondatra.DUT(t, "dut")
	dp1 := dut1.Port(t, "port1")
	dp2 := dut1.Port(t, "port2")
	t.Logf("dut1: %v", dut1)
	t.Logf("dut1 dp1 name: %v", dp1.Name())
	cfgplugins.InterfaceConfig(t, dut1, dp1)
	cfgplugins.InterfaceConfig(t, dut1, dp2)
	gnmi.Await(t, dut1, gnmi.OC().Interface(dp1.Name()).OperStatus().State(), timeout, oc.Interface_OperStatus_UP)
	transceiverName := gnmi.Get(t, dut1, gnmi.OC().Interface(dp1.Name()).Transceiver().State())
	// Check if TRANSCEIVER is of type 400ZR
	if dp1.PMD() != ondatra.PMD400GBASEZR {
		t.Fatalf("%s Transceiver is not 400ZR its of type: %v", transceiverName, dp1.PMD())
	}
	toggleInterface := transceiver.ToggleWithCleanup(t, func(enable bool) {
		configInterface(t, dut1, dp1, enable)
	})
	// Disable interface
	toggleInterface(false)
	component1 := gnmi.OC().Component(transceiverName)

	p1Stream := samplestream.New(t, dut1, component1.FirmwareVersion().State(), 10*time.Second)

	// Wait 60 sec cooling-off period
	gnmi.Await(t, dut1, gnmi.OC().Interface(dp1.Name()).OperStatus().State(), 2*time.Minute, oc.Interface_OperStatus_DOWN)
	verifyFirmwareVersionValue(t, dut1, p1Stream)

	// Enable interface
	toggleInterface(true)
	gnmi.Await(t, dut1, gnmi.OC().Interface(dp1.Name()).OperStatus().State(), timeout, oc.Interface_OperStatus_UP)
	verifyFirmwareVersionValue(t, dut1, p1Stream)
}
