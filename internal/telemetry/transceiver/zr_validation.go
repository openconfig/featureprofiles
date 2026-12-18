// Package transceiver provides functions to validate the transceiver telemetry.
package transceiver

import (
	"sync"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/cfgplugins"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/featureprofiles/internal/samplestream"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
)

const (
	samplingInterval = 10 * time.Second
	errorTolerance   = 0.05
	timeout          = 10 * time.Minute
)

var (
	logicalChannelPath = "openconfig/terminal-device/logical-channels/channel[index=%v]"
	componentPath      = "openconfig/components/component[name=%v]"
	interfacePath      = "openconfig/interfaces/interface[name=%v]"
)

// TunableParamters contains the tunable parameters for the test.
// This includes the operational modes, optical frequencies, and target optical powers.
type TunableParamters struct {
	OperationalModeList    cfgplugins.OperationalModeList
	FrequencyList          cfgplugins.FrequencyList
	TargetOpticalPowerList cfgplugins.TargetOpticalPowerList
}

type TunableParams struct {
	OpMode      uint16
	Freq        uint64
	OutputPower float64
}

type testcase struct {
	desc           string
	path           string
	got            any
	want           any
	oneOf          []float64
	operStatus     oc.E_Interface_OperStatus
	minAllowed     float64
	maxAllowed     float64
	patternToMatch string
}

// TerminalDevicePathsTest tests the terminal device paths for the given operational modes, optical
// frequencies, and target optical powers.
func TerminalDevicePathsTest(t *testing.T, tp *TunableParamters) {
	t.Helper()

	dut := ondatra.DUT(t, "dut")

	fptest.ConfigureDefaultNetworkInstance(t, dut)

	setToDefaults(t, dut, tp)

	stateCleanup := newInterfaceStateCleanup(t, dut)

	for _, operationalMode := range tp.OperationalModeList {
		for _, frequency := range tp.FrequencyList {
			for _, targetOpticalPower := range tp.TargetOpticalPowerList {

				t.Logf("\n*** Configure interfaces with Operational Mode: %v, Optical Frequency: %v, Target Power: %v\n\n\n", operationalMode, frequency, targetOpticalPower)
				params := &cfgplugins.ConfigParameters{
					Enabled:            false, // Set to false to avoid the interface being enabled at startup.
					Frequency:          frequency,
					TargetOpticalPower: targetOpticalPower,
					OperationalMode:    operationalMode,
				}
				stateCleanup.configureAll(params)

				// Create sample steams for each port.
				ethStreams := make(map[string]*samplestream.SampleStream[*oc.TerminalDevice_Channel])
				otnStreams := make(map[string]*samplestream.SampleStream[*oc.TerminalDevice_Channel])
				interfaceStreams := make(map[string]*samplestream.SampleStream[*oc.Interface])
				for _, p := range dut.Ports() {
					interfaceName := cfgplugins.InterfaceName(dut, p, params)
					ethStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().TerminalDevice().Channel(params.ETHIndexes[p.Name()]).State(), samplingInterval)
					otnStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().TerminalDevice().Channel(params.OTNIndexes[p.Name()]).State(), samplingInterval)
					interfaceStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Interface(interfaceName).State(), samplingInterval)
					defer ethStreams[p.Name()].Close()
					defer otnStreams[p.Name()].Close()
					defer interfaceStreams[p.Name()].Close()
				}

				// Ensure all interfaces are DOWN after the config push.
				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, interfaceStreams[p.Name()])
					validateOTNChannelTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, otnStreams[p.Name()])
					validateEthernetChannelTelemetry(t, dut, p, params, ethStreams[p.Name()])
				}

				t.Logf("\n*** Bringing UP all interfaces\n\n\n")
				stateCleanup.toggle(params, true)

				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, interfaceStreams[p.Name()])
					validateOTNChannelTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, otnStreams[p.Name()])
					validateEthernetChannelTelemetry(t, dut, p, params, ethStreams[p.Name()])
				}

				t.Logf("\n*** Bringing DOWN all interfaces\n\n\n")
				stateCleanup.toggle(params, false)

				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, interfaceStreams[p.Name()])
					validateOTNChannelTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, otnStreams[p.Name()])
					validateEthernetChannelTelemetry(t, dut, p, params, ethStreams[p.Name()])
				}

				// Close all streams.
				for _, p := range dut.Ports() {
					ethStreams[p.Name()].Close()
					otnStreams[p.Name()].Close()
					interfaceStreams[p.Name()].Close()
				}
			}
		}
	}
}

// PlatformPathsTest tests the platform paths for the given operational modes, optical frequencies,
// and target optical powers.
func PlatformPathsTest(t *testing.T, tp *TunableParamters) {
	t.Helper()

	dut := ondatra.DUT(t, "dut")

	fptest.ConfigureDefaultNetworkInstance(t, dut)

	setToDefaults(t, dut, tp)

	stateCleanup := newInterfaceStateCleanup(t, dut)

	for _, operationalMode := range tp.OperationalModeList {
		for _, frequency := range tp.FrequencyList {
			for _, targetOpticalPower := range tp.TargetOpticalPowerList {

				t.Logf("\n*** Configure interfaces with Operational Mode: %v, Optical Frequency: %v, Target Power: %v\n\n\n", operationalMode, frequency, targetOpticalPower)
				params := &cfgplugins.ConfigParameters{
					Enabled:            false, // Set to false to avoid the interface being enabled at startup.
					Frequency:          frequency,
					TargetOpticalPower: targetOpticalPower,
					OperationalMode:    operationalMode,
				}
				stateCleanup.configureAll(params)

				// Create sample steams for each port.
				ochStreams := make(map[string]*samplestream.SampleStream[*oc.Component])
				trStreams := make(map[string]*samplestream.SampleStream[*oc.Component])
				tempSensorStreams := make(map[string]*samplestream.SampleStream[*oc.Component])
				hwPortStreams := make(map[string]*samplestream.SampleStream[*oc.Component])
				interfaceStreams := make(map[string]*samplestream.SampleStream[*oc.Interface])
				for _, p := range dut.Ports() {
					interfaceName := cfgplugins.InterfaceName(dut, p, params)
					ochStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Component(params.OpticalChannelNames[p.Name()]).State(), samplingInterval)
					trStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Component(params.TransceiverNames[p.Name()]).State(), samplingInterval)
					hwPortStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Component(params.HWPortNames[p.Name()]).State(), samplingInterval)
					interfaceStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Interface(interfaceName).State(), samplingInterval)
					tempSensorStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Component(params.TempSensorNames[p.Name()]).State(), samplingInterval)
					defer ochStreams[p.Name()].Close()
					defer trStreams[p.Name()].Close()
					defer hwPortStreams[p.Name()].Close()
					defer interfaceStreams[p.Name()].Close()
					defer tempSensorStreams[p.Name()].Close()
				}

				// Ensure all interfaces are DOWN after the config push.
				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, interfaceStreams[p.Name()])
					validateTranscieverTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, trStreams[p.Name()])
					validateTempSensorTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, tempSensorStreams[p.Name()])
					validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_DOWN, ochStreams[p.Name()])
					validateHWPortTelemetry(t, dut, p, params, hwPortStreams[p.Name()])
				}

				t.Logf("\n*** Bringing UP all interfaces\n\n\n")
				stateCleanup.toggle(params, true)

				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, interfaceStreams[p.Name()])
					validateTranscieverTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, trStreams[p.Name()])
					validateTempSensorTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, tempSensorStreams[p.Name()])
					validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_UP, ochStreams[p.Name()])
					validateHWPortTelemetry(t, dut, p, params, hwPortStreams[p.Name()])
				}

				t.Logf("\n*** Bringing DOWN all interfaces\n\n\n")
				stateCleanup.toggle(params, false)

				for _, p := range dut.Ports() {
					validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, interfaceStreams[p.Name()])
					validateTranscieverTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, trStreams[p.Name()])
					validateTempSensorTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, tempSensorStreams[p.Name()])
					validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_DOWN, ochStreams[p.Name()])
					validateHWPortTelemetry(t, dut, p, params, hwPortStreams[p.Name()])
				}

				// Close all streams.
				for _, p := range dut.Ports() {
					ochStreams[p.Name()].Close()
					trStreams[p.Name()].Close()
					hwPortStreams[p.Name()].Close()
					interfaceStreams[p.Name()].Close()
					tempSensorStreams[p.Name()].Close()
				}
			}
		}
	}
}

// ToggleWithCleanup wraps toggleFn and registers a t.Cleanup handler once to
// restore the enabled state if the test ends while disabled.
func ToggleWithCleanup(t *testing.T, toggleFn func(enabled bool)) func(enabled bool) {
	t.Helper()
	var disabled bool
	t.Cleanup(func() {
		if disabled {
			toggleFn(true)
		}
	})
	return func(enabled bool) {
		t.Helper()
		if !enabled {
			disabled = true
			toggleFn(false)
			return
		}
		toggleFn(true)
		disabled = false
	}
}

// ToggleInterfacesWithCleanup returns a function that toggles the administrative
// state of the given ports via cfgplugins.ToggleInterface and registers a
// t.Cleanup handler to re-enable them if the test ends while they are disabled.
func ToggleInterfacesWithCleanup(t *testing.T, dut *ondatra.DUTDevice, ports ...*ondatra.Port) func(enabled bool) {
	t.Helper()
	return ToggleWithCleanup(t, func(enabled bool) {
		t.Helper()
		for _, p := range ports {
			cfgplugins.ToggleInterface(t, dut, p.Name(), enabled)
		}
	})
}

// ToggleInterfaceEnabledWithCleanup returns a function that replaces the
// interface enabled config leaf for the given ports and registers a t.Cleanup
// handler to re-enable them if the test ends while they are disabled.
func ToggleInterfaceEnabledWithCleanup(t *testing.T, dut *ondatra.DUTDevice, ports ...*ondatra.Port) func(enabled bool) {
	t.Helper()
	return ToggleWithCleanup(t, func(enabled bool) {
		t.Helper()
		for _, p := range ports {
			gnmi.Replace(t, dut, gnmi.OC().Interface(p.Name()).Enabled().Config(), enabled)
		}
	})
}

// ToggleTransceiverWithCleanup returns a function that updates the transceiver
// component enabled config leaf and registers a t.Cleanup handler to re-enable
// it if the test ends while it is disabled.
func ToggleTransceiverWithCleanup(t *testing.T, dut *ondatra.DUTDevice, transceiverName string) func(enabled bool) {
	t.Helper()
	return ToggleWithCleanup(t, func(enabled bool) {
		t.Helper()
		gnmi.Update(t, dut, gnmi.OC().Component(transceiverName).Transceiver().Enabled().Config(), enabled)
	})
}

type interfaceStateCleanup struct {
	t          *testing.T
	dut        *ondatra.DUTDevice
	lastParams *cfgplugins.ConfigParameters
	disabled   bool
}

func newInterfaceStateCleanup(t *testing.T, dut *ondatra.DUTDevice) *interfaceStateCleanup {
	t.Helper()
	c := &interfaceStateCleanup{
		t:   t,
		dut: dut,
	}
	t.Cleanup(func() {
		if c.disabled && c.lastParams != nil {
			c.lastParams.Enabled = true
			cfgplugins.ToggleInterfaceState(t, dut, c.lastParams)
		}
	})
	return c
}

func (c *interfaceStateCleanup) configureAll(params *cfgplugins.ConfigParameters) {
	c.t.Helper()
	batch := &gnmi.SetBatch{}
	cfgplugins.NewInterfaceConfigAll(c.t, c.dut, batch, params)
	batch.Set(c.t, c.dut)
	c.lastParams = params
	c.disabled = !params.Enabled
}

func (c *interfaceStateCleanup) toggle(params *cfgplugins.ConfigParameters, enabled bool) {
	c.t.Helper()
	c.lastParams = params
	params.Enabled = enabled
	if !enabled {
		c.disabled = true
		cfgplugins.ToggleInterfaceState(c.t, c.dut, params)
		return
	}
	cfgplugins.ToggleInterfaceState(c.t, c.dut, params)
	c.disabled = false
}

func TunableParamsTest(t *testing.T, tp *TunableParams) {
	t.Helper()
	dut, params, ochStreams, interfaceStreams := setupTunableParams(t, tp)
	defer closeTunableParamsStreams(ochStreams, interfaceStreams)
	for _, p := range dut.Ports() {
		validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, interfaceStreams[p.Name()])
		validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_UP, ochStreams[p.Name()])
	}
}

// TunableParamsInterfaceFlapTest validates tunable parameter telemetry across an interface flap.
func TunableParamsInterfaceFlapTest(t *testing.T, tp *TunableParams) {
	t.Helper()
	dut, params, ochStreams, interfaceStreams := setupTunableParams(t, tp)
	defer closeTunableParamsStreams(ochStreams, interfaceStreams)

	for _, p := range dut.Ports() {
		validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, interfaceStreams[p.Name()])
		validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_UP, ochStreams[p.Name()])
	}

	t.Logf("\n*** Bringing DOWN all interfaces\n\n\n")
	params.Enabled = false
	cfgplugins.ToggleInterfaceState(t, dut, params)
	for _, p := range dut.Ports() {
		validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_DOWN, interfaceStreams[p.Name()])
		validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_DOWN, ochStreams[p.Name()])
	}

	t.Logf("\n*** Bringing UP all interfaces\n\n\n")
	params.Enabled = true
	cfgplugins.ToggleInterfaceState(t, dut, params)
	for _, p := range dut.Ports() {
		validateInterfaceTelemetry(t, dut, p, params, oc.Interface_OperStatus_UP, interfaceStreams[p.Name()])
		validateOpticalChannelTelemetry(t, p, params, oc.Interface_OperStatus_UP, ochStreams[p.Name()])
	}
}

func setupTunableParams(t *testing.T, tp *TunableParams) (*ondatra.DUTDevice, *cfgplugins.ConfigParameters, map[string]*samplestream.SampleStream[*oc.Component], map[string]*samplestream.SampleStream[*oc.Interface]) {
	t.Helper()
	dut := ondatra.DUT(t, "dut")
	fptest.ConfigureDefaultNetworkInstance(t, dut)

	t.Logf("\n*** Configure interfaces with Operational Mode: %v, Optical Frequency: %v, Target Power: %v\n\n\n", tp.OpMode, tp.Freq, tp.OutputPower)
	params := &cfgplugins.ConfigParameters{
		Enabled:            true,
		Frequency:          tp.Freq,
		TargetOpticalPower: tp.OutputPower,
		OperationalMode:    tp.OpMode,
	}
	batch := &gnmi.SetBatch{}
	cfgplugins.NewInterfaceConfigAll(t, dut, batch, params)

	// Restore the original configuration, captured before the first subtest
	// changed anything, when this (sub)test finishes.
	base := tunableParamsBaseline(t, dut, params)
	snap, ochSnap := base.interfaces, base.opticalChannels
	t.Cleanup(func() {
		restoreBatch := &gnmi.SetBatch{}
		cfgplugins.RestoreInterfacesConfig(t, dut, restoreBatch, snap)
		for _, p := range dut.Ports() {
			gnmi.BatchDelete(restoreBatch, gnmi.OC().TerminalDevice().Channel(params.OTNIndexes[p.Name()]).Config())
			gnmi.BatchDelete(restoreBatch, gnmi.OC().TerminalDevice().Channel(params.ETHIndexes[p.Name()]).Config())
			ochName := params.OpticalChannelNames[p.Name()]
			// With explicit DCO config, the optical channel cannot be deleted while
			// the transceiver exists, so keep the test config when there was no prior one.
			if och, ok := ochSnap[ochName]; ok {
				gnmi.BatchReplace(restoreBatch, gnmi.OC().Component(ochName).OpticalChannel().Config(), och)
			} else if !deviations.ExplicitDcoConfig(dut) {
				gnmi.BatchDelete(restoreBatch, gnmi.OC().Component(ochName).OpticalChannel().Config())
			} else {
				t.Logf("Cleanup: %s had no optical-channel config before the test and the device requires DCO config while the transceiver exists; leaving the test config in place", ochName)
			}
		}
		restoreBatch.Set(t, dut)
	})

	batch.Set(t, dut)

	ochStreams := make(map[string]*samplestream.SampleStream[*oc.Component])
	interfaceStreams := make(map[string]*samplestream.SampleStream[*oc.Interface])
	for _, p := range dut.Ports() {
		ochStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Component(params.OpticalChannelNames[p.Name()]).State(), samplingInterval)
		interfaceStreams[p.Name()] = samplestream.New(t, dut, gnmi.OC().Interface(p.Name()).State(), samplingInterval)
	}
	return dut, params, ochStreams, interfaceStreams
}

// tunableBaseline is the DUT configuration that setupTunableParams overwrites.
type tunableBaseline struct {
	interfaces      cfgplugins.InterfaceConfigSnapshot
	opticalChannels map[string]*oc.Component_OpticalChannel
}

var (
	tunableBaselineMu sync.Mutex
	tunableBaselines  = map[string]*tunableBaseline{}
)

// tunableParamsBaseline returns the DUT config captured on the first call, so
// later subtests restore the original rather than a previous subtest's config.
// params must already be resolved by NewInterfaceConfigAll.
func tunableParamsBaseline(t *testing.T, dut *ondatra.DUTDevice, params *cfgplugins.ConfigParameters) *tunableBaseline {
	t.Helper()
	tunableBaselineMu.Lock()
	defer tunableBaselineMu.Unlock()
	if b, ok := tunableBaselines[dut.ID()]; ok {
		return b
	}
	var names []string
	for _, p := range dut.Ports() {
		names = append(names, p.Name())
	}
	b := &tunableBaseline{
		interfaces:      cfgplugins.SnapshotInterfacesConfig(t, dut, names),
		opticalChannels: snapshotOpticalChannelConfigs(t, dut, params),
	}
	tunableBaselines[dut.ID()] = b
	return b
}

func snapshotOpticalChannelConfigs(t *testing.T, dut *ondatra.DUTDevice, params *cfgplugins.ConfigParameters) map[string]*oc.Component_OpticalChannel {
	t.Helper()
	snap := make(map[string]*oc.Component_OpticalChannel)
	for _, p := range dut.Ports() {
		ochName := params.OpticalChannelNames[p.Name()]
		// Lookup, not Get: the optical channel may have no config yet, which is not an error.
		if och, present := gnmi.Lookup(t, dut, gnmi.OC().Component(ochName).OpticalChannel().Config()).Val(); present {
			snap[ochName] = och
		}
	}
	return snap
}

func closeTunableParamsStreams(ochStreams map[string]*samplestream.SampleStream[*oc.Component], interfaceStreams map[string]*samplestream.SampleStream[*oc.Interface]) {
	for _, stream := range ochStreams {
		stream.Close()
	}
	for _, stream := range interfaceStreams {
		stream.Close()
	}
}

// setToDefaults sets the flags to their default values if the flags are not set.
func setToDefaults(t *testing.T, dut *ondatra.DUTDevice, tp *TunableParamters) {
	if len(tp.OperationalModeList) == 0 {
		tp.OperationalModeList = tp.OperationalModeList.Default(t, dut)
	}
	if len(tp.FrequencyList) == 0 {
		tp.FrequencyList = tp.FrequencyList.Default(t, dut)
	}
	if len(tp.TargetOpticalPowerList) == 0 {
		tp.TargetOpticalPowerList = tp.TargetOpticalPowerList.Default(t, dut)
	}
}
