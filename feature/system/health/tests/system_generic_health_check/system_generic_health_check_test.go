// Copyright 2023 Google LLC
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

package system_generic_health_check_test

import (
	"context"
	"flag"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/attrs"
	"github.com/openconfig/featureprofiles/internal/components"
	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/featureprofiles/internal/fptest"
	"github.com/openconfig/gnoigo"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
	"golang.org/x/exp/slices"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
	fpb "github.com/openconfig/gnoi/file"
	hpb "github.com/openconfig/gnoi/healthz"
	tpb "github.com/openconfig/gnoi/types"
)

func TestMain(m *testing.M) {
	fptest.RunTests(m)
}

var (
	cpuUtilizationThreshold = flag.Uint("cpu_utilization_threshold", 80, "CPU utilization threshold, in percent, for /components/component/cpu/utilization/state/avg and state/instant samples collected during the health check. No avg sample may exceed it; instant may exceed it for a single sample only.")

	vendorCoreFilePath = map[ondatra.Vendor]string{
		ondatra.JUNIPER: "/var/core/",
		ondatra.CISCO:   "/misc/disk1/",
		ondatra.NOKIA:   "/var/core/",
		ondatra.ARISTA:  "/var/core/",
	}
	vendorCoreFileNamePattern = map[ondatra.Vendor]*regexp.Regexp{
		ondatra.JUNIPER: regexp.MustCompile(".*.tar.gz"),
		ondatra.CISCO:   regexp.MustCompile("/misc/disk1/.*core.*"),
		ondatra.NOKIA:   regexp.MustCompile("/var/core/coredump-.*"),
		ondatra.ARISTA:  regexp.MustCompile("/var/core/core.*"),
	}
)

const (
	cpuType            = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CPU
	lineCardType       = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD
	fabricCardType     = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FABRIC
	controllerCardType = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CONTROLLER_CARD
	chassisCardType    = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_CHASSIS
	fanType            = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN
	fanTrayType        = oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_FAN_TRAY

	// cpuSampleWindow is how long CPU utilization is streamed to detect spikes.
	cpuSampleWindow = 30 * time.Second
	// instantSustainedSamples is the number of consecutive instant CPU
	// utilization samples above the threshold that counts as sustained high CPU.
	// A single instant spike above the threshold is tolerated.
	instantSustainedSamples = 2
	// fanSampleWindow is how long fan speed is streamed.
	fanSampleWindow = 30 * time.Second
)

var dutPorts = map[string]attrs.Attributes{
	"port1": {
		Desc:         "Health-1.1 dutPort1",
		Subinterface: 0,
		IPv4:         "198.51.100.1",
		IPv4Len:      30,
		IPv6:         "2001:db8:1::1",
		IPv6Len:      126,
	},
	"port2": {
		Desc:         "Health-1.1 dutPort2",
		Subinterface: 0,
		IPv4:         "198.51.100.5",
		IPv4Len:      30,
		IPv6:         "2001:db8:1::5",
		IPv6Len:      126,
	},
}

// coreFileCheck function is used to check if cores are found on the DUT.
func coreFileCheck(t *testing.T, dut *ondatra.DUTDevice, gnoiClient gnoigo.Clients, sysConfigTime uint64, retry bool) {
	t.Helper()
	t.Log("Checking for core files on DUT")

	dutVendor := dut.Vendor()
	// vendorCoreFilePath and vendorCoreProcName should be provided to fetch core file on dut.
	if _, ok := vendorCoreFilePath[dutVendor]; !ok {
		t.Fatalf("Please add support for vendor %v in var vendorCoreFilePath ", dutVendor)
	}
	if _, ok := vendorCoreFileNamePattern[dutVendor]; !ok {
		t.Fatalf("Please add support for vendor %v in var vendorCoreFileNamePattern.", dutVendor)
	}

	in := &fpb.StatRequest{
		Path: vendorCoreFilePath[dutVendor],
	}
	validResponse, err := gnoiClient.File().Stat(context.Background(), in)
	if err != nil {
		if retry {
			t.Logf("Retry GNOI request to check %v for core files on DUT", vendorCoreFilePath[dutVendor])
			validResponse, err = gnoiClient.File().Stat(context.Background(), in)
		}
		if err != nil {
			t.Fatalf("Unable to stat path %v for core files on DUT, %v", vendorCoreFilePath[dutVendor], err)
		}
	}

	// Check cores creation time is greater than test start time.
	for _, fileStatsInfo := range validResponse.GetStats() {
		if fileStatsInfo.GetLastModified() > sysConfigTime {
			coreFileName := fileStatsInfo.GetPath()
			r := vendorCoreFileNamePattern[dutVendor]
			if r.MatchString(coreFileName) {
				t.Logf("INFO: Found core %v on DUT.", coreFileName)
			}
		}
		in = &fpb.StatRequest{
			Path: fileStatsInfo.GetPath(),
		}
		validResponse, err := gnoiClient.File().Stat(context.Background(), in)
		if err != nil {
			t.Fatalf("Unable to stat path %v for core files on DUT, %v", vendorCoreFilePath[dutVendor], err)
		}
		for _, fileStatsInfo := range validResponse.GetStats() {
			coreFileName := fileStatsInfo.GetPath()
			r := vendorCoreFileNamePattern[dutVendor]
			if r.MatchString(coreFileName) {
				t.Logf("INFO: Found core %v on DUT.", coreFileName)
			}
		}
	}
}

func sortedInterfaces(ports []*ondatra.Port) []string {
	var interfaces []string
	for _, port := range ports {
		interfaces = append(interfaces, port.Name())
	}
	slices.Sort(interfaces)
	return interfaces
}

// configureSubinterfaces configures the untagged subinterface on every DUT port so that
// the subinterface health checks have something to verify.
func configureSubinterfaces(t *testing.T, dut *ondatra.DUTDevice) {
	t.Helper()

	for _, port := range dut.Ports() {
		a, ok := dutPorts[port.ID()]
		if !ok {
			t.Fatalf("ERROR: No attributes defined for testbed port %s, add an entry to dutPorts", port.ID())
		}

		intf := a.NewOCInterface(port.Name(), dut)
		intf.GetOrCreateSubinterface(a.Subinterface).Description = ygot.String(a.Desc)
		gnmi.Update(t, dut, gnmi.OC().Interface(port.Name()).Config(), intf)
		t.Cleanup(func() {
			gnmi.Delete(t, dut, gnmi.OC().Interface(port.Name()).Subinterface(a.Subinterface).Config())
		})
	}
}

func removeElement(list []string, element string) []string {
	for i := 0; i < len(list); i++ {
		if list[i] == element {
			list = append(list[:i], list[i+1:]...)
			i-- // Adjust index to account for removed element
		}
	}
	return list
}

// getCPUType detects the CPU type based on the component name.
func getCPUType(t *testing.T, dut *ondatra.DUTDevice, cpuComponents []string) string {
	t.Helper()
	var targetCPU string
	for _, cpu := range cpuComponents {
		st := gnmi.Get(t, dut, gnmi.OC().Component(cpu).State())
		if st.GetLocation() == "0/RP0/CPU0" {
			targetCPU = cpu
			return targetCPU
		}
	}
	return "unknown"
}
func TestCheckForCoreFiles(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	timestamp := uint64(time.Now().UTC().Unix())
	gnoiClient := dut.RawAPIs().GNOI(t)
	coreFileCheck(t, dut, gnoiClient, timestamp, true)
}

func TestComponentStatus(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	controllerCards := components.FindComponentsByType(t, dut, controllerCardType)
	lineCards := components.FindComponentsByType(t, dut, lineCardType)
	fabricCards := components.FindComponentsByType(t, dut, fabricCardType)
	fabrics := make([]string, 0)
	for _, f := range fabricCards {
		compEmptyVal, _ := gnmi.Lookup(t, dut, gnmi.OC().Component(f).Empty().State()).Val()
		if !compEmptyVal {
			fabrics = append(fabrics, f)
		}
	}
	fabricCards = fabrics
	chassisLineCards := make([]string, 0)
	for _, lc := range lineCards {
		compEmptyVal, _ := gnmi.Lookup(t, dut, gnmi.OC().Component(lc).Empty().State()).Val()
		if !compEmptyVal {
			chassisLineCards = append(chassisLineCards, lc)
		}
	}
	lineCards = chassisLineCards
	checkComponents := append(controllerCards, lineCards...)
	checkComponents = append(checkComponents, fabricCards...)
	if len(checkComponents) == 0 {
		t.Errorf("ERROR: No component has been found.")
	}
	gnoiClient := dut.RawAPIs().GNOI(t)
	// check oper-status of the components is Active.
	for _, component := range checkComponents {
		t.Run(component, func(t *testing.T) {
			compEmptyVal, _ := gnmi.Lookup(t, dut, gnmi.OC().Component(component).Empty().State()).Val()
			if compEmptyVal {
				t.Skipf("INFO: Skip status check as %s is empty", component)
			}
			val, present := gnmi.Lookup(t, dut, gnmi.OC().Component(component).OperStatus().State()).Val()
			if !present {
				t.Errorf("ERROR: Get component %s oper-status failed", component)
			} else {
				t.Logf("INFO: Component %s oper-status: %s", component, val)
			}
			// use gNOI to check components health status is not "unhealthy".
			if deviations.ConsistentComponentNamesUnsupported(dut) {
				t.Skipf("Skipping test due to deviation consistent_component_names_unsupported")
			}

			componentName := map[string]string{"name": component}
			healthPath := &tpb.Path{
				Elem: []*tpb.PathElem{
					{Name: "components"},
					{
						Name: "component",
						Key:  componentName,
					},
				},
			}
			healthPath.Origin = "openconfig"

			checkReq := &hpb.CheckRequest{
				Path: healthPath,
			}
			checkResponse, err := gnoiClient.Healthz().Check(context.Background(), checkReq)
			if err != nil {
				t.Errorf("ERROR: %v", err)
			} else {
				t.Logf("INFO: Component %s Healthz Check Status: %s", component, checkResponse.GetStatus().GetStatus())
			}
			if checkResponse != nil && checkResponse.GetStatus() != nil {
				t.Cleanup(func() {
					acknowledgeHealthzEvent(t, dut, healthPath, checkResponse)
				})
			}

			getReq := &hpb.GetRequest{
				Path: healthPath,
			}
			getResponse, err := gnoiClient.Healthz().Get(context.Background(), getReq)
			if err != nil {
				t.Errorf("ERROR: %v", err)
			} else {
				t.Logf("INFO: Component %s Healthz Get Status: %s", component, getResponse.GetComponent().GetStatus())
			}
		})
	}
}

func TestControllerCardsNoHighCPUSpike(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()

	if deviations.ControllerCardCPUUtilizationUnsupported(dut) {
		t.Skipf("Skipping test due to deviation controller_card_cpu_utilization_unsupported")
	}

	controllerCards := components.FindComponentsByType(t, dut, controllerCardType)
	cpuCards := components.FindComponentsByType(t, dut, cpuType)
	chassisCards := components.FindComponentsByType(t, dut, chassisCardType)
	queryBaseControllerCards := deviations.CPUUtilizationQueryAgainstBaseControllerCardComponent(dut)
	if len(cpuCards) == 0 || (queryBaseControllerCards && len(controllerCards) == 0) {
		t.Errorf("ERROR: No controllerCard or cpuCard has been found.")
	}
	if queryBaseControllerCards {
		for _, cpu := range controllerCards {
			t.Run(cpu, func(t *testing.T) {
				ts := time.Now().Round(time.Second)
				ccState := gnmi.Get(t, dut, gnmi.OC().Component(cpu).State())
				util := ccState.GetCpu().GetUtilization()
				ccType := ccState.GetType()
				if util == nil || util.Avg == nil {
					t.Errorf("ERROR: %s %s %s Type %-20s - CPU utilization data not available",
						ts, deviceName, cpu, ccType)
				} else {
					t.Logf("INFO: %s %s Type %-20s %-10s - Utilization: %3d%%",
						ts, deviceName, cpu, ccType, util.GetAvg())
					validateNoHighCPUSpike(t, dut, cpu)
				}
			})
		}
		// prevent missing-CPU association check at the end of test since it's already handled above
		controllerCards = []string{}
	} else {
		// Fixed form factor devices have no controller cards; their CPUs are
		// parented by the chassis and must still be checked.
		fixedChassis := len(controllerCards) == 0
		fixedChassisCPUsChecked := 0
		for _, cpu := range cpuCards {
			t.Run(cpu, func(t *testing.T) {
				query := gnmi.OC().Component(cpu).State()
				timestamp := time.Now().Round(time.Second)
				component := gnmi.Get(t, dut, query)
				cpuParent := component.GetParent()
				if cpuParent == "" {
					t.Errorf("ERROR: can't find parent information for CPU card %v", component)
				}

				t.Logf("controller: %s, parent: %s, cpu: %s", controllerCards, cpuParent, cpu)
				checkCPU := false
				if slices.Contains(controllerCards, cpuParent) {
					// Remove parent from the list of check cards.
					controllerCards = removeElement(controllerCards, cpuParent)
					checkCPU = true
				} else if fixedChassis && slices.Contains(chassisCards, cpuParent) {
					t.Logf("INFO: Fixed form factor device, checking chassis CPU %s", cpu)
					checkCPU = true
					fixedChassisCPUsChecked++
				}
				if checkCPU {
					cpuUtilization := component.GetCpu().GetUtilization()
					if cpuUtilization == nil || cpuUtilization.Avg == nil {
						t.Errorf("ERROR: %s %s %s Type %-20s - CPU utilization data not available",
							timestamp, deviceName, cpu, cpuParent)
					} else {
						t.Logf("INFO: %s %s Type %-20s %-10s - Utilization: %3d%%", timestamp, deviceName, cpu, cpuParent, cpuUtilization.GetAvg())
						validateNoHighCPUSpike(t, dut, cpu)
					}
				}
			})
		}
		if fixedChassis && fixedChassisCPUsChecked == 0 {
			t.Errorf("ERROR: Fixed form factor device: no CPU parented by a chassis component (%v) was found among CPUs %v", chassisCards, cpuCards)
		}

		if deviations.SecondaryControllerCardCpuUtilizationUnsupported(dut) {
			var activeControllerCards []string
			for _, controllerCard := range controllerCards {
				if gnmi.Get(t, dut, gnmi.OC().Component(controllerCard).RedundantRole().State()) == oc.Platform_ComponentRedundantRole_SECONDARY {
					t.Logf("INFO: Ignoring controller card component %s due to deviation secondary_controller_card_cpu_utilization_unsupported.", controllerCard)
				} else {
					activeControllerCards = append(activeControllerCards, controllerCard)
				}
			}
			controllerCards = activeControllerCards
		}
	}

	if len(controllerCards) > 0 {
		t.Errorf("ERROR: Didn't find cpu card for controllerCards %s", controllerCards)
	}
}

func TestLineCardsNoHighCPUSpike(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()

	if deviations.LinecardCPUUtilizationUnsupported(dut) {
		t.Skipf("Skipping test due to deviation linecard_cpu_ultilization_unsupported")
	}

	cpuCards := components.FindComponentsByType(t, dut, cpuType)
	// Check CPU type to determine if system has LineCards.
	if len(cpuCards) > 0 {
		cpuType := getCPUType(t, dut, cpuCards)
		if strings.Contains(strings.ToLower(cpuType), "amd ryzen") ||
			strings.Contains(strings.ToLower(cpuType), "intel") {
			t.Skipf("Skipping test: AMD RYZEN or Intel CPU systems do not have LineCards")
		}
	} else {
		t.Fatalf("ERROR: No cpuCard has been found")
	}

	lineCards := components.FindComponentsByType(t, dut, lineCardType)
	chassisLineCards := make([]string, 0)

	if deviations.CPUUtilizationQueryAgainstBaseLinecardComponent(dut) {
		// Cisco reports CPU utilization on the base linecard component (e.g. 0/0/CPU0)
		var baseLCs []string
		for _, cpu := range cpuCards {
			cpuState := gnmi.Get(t, dut, gnmi.OC().Component(cpu).State())
			// Derive base component from location so this works regardless of parent naming.
			base := cpuState.GetLocation()
			// Filter non-empty components.
			if empty, ok := gnmi.Lookup(t, dut, gnmi.OC().Component(base).Empty().State()).Val(); !ok || empty {
				continue
			}
			// Only include linecards in the base linecard flow.
			if compType, ok := gnmi.Lookup(t, dut, gnmi.OC().Component(base).Type().State()).Val(); ok && compType == lineCardType {
				baseLCs = append(baseLCs, base)
			}
		}
		if len(baseLCs) == 0 {
			t.Errorf("ERROR: No Cisco linecard CPU base components found")
		}
		// Skip non-removable linecards
		var removable []string
		for _, lc := range baseLCs {
			if gnmi.Get(t, dut, gnmi.OC().Component(lc).Removable().State()) {
				removable = append(removable, lc)
			} else {
				t.Skipf("Skip non-removable linecard %s", lc)
			}
		}
		for _, removableLC := range removable {
			t.Run(removableLC, func(t *testing.T) {
				timestamp := time.Now().Round(time.Second)
				removableLCState := gnmi.Get(t, dut, gnmi.OC().Component(removableLC).State())
				util := removableLCState.GetCpu().GetUtilization()
				if util == nil || util.Avg == nil {
					t.Errorf("ERROR: %s %s %s Type %-20s - CPU utilization data not available",
						timestamp, deviceName, removableLCState.GetType(), removableLC)
					return
				}
				t.Logf("INFO: %s %s Type %-20s %-10s - Utilization: %3d%%",
					timestamp, deviceName, removableLCState.GetType(), removableLC, util.GetAvg())
				validateNoHighCPUSpike(t, dut, removableLC)
			})
		}
		// prevent missing-CPU association check at the end of test since it's already handled above
		lineCards = []string{}
	} else {
		for _, lc := range lineCards {
			compEmptyVal, _ := gnmi.Lookup(t, dut, gnmi.OC().Component(lc).Empty().State()).Val()
			if !compEmptyVal {
				chassisLineCards = append(chassisLineCards, lc)
			}
		}

		for _, lc := range chassisLineCards {
			if !gnmi.Get(t, dut, gnmi.OC().Component(lc).Removable().State()) {
				t.Skipf("Skip the test on non-removable linecard.")
			}
		}
		lineCards = chassisLineCards
		if len(lineCards) == 0 || len(cpuCards) == 0 {
			t.Errorf("ERROR: No controllerCard or cpuCard has been found.")
		}
		for _, cpu := range cpuCards {
			t.Run(cpu, func(t *testing.T) {
				timestamp := time.Now().Round(time.Second)
				query := gnmi.OC().Component(cpu).State()
				component := gnmi.Get(t, dut, query)

				cpuParent := component.GetParent()
				if cpuParent == "" {
					t.Errorf("ERROR: can't find parent information for CPU card %v", component)
				}

				// If cpu card's parent is line card, check cpu ultilization.
				if slices.Contains(lineCards, cpuParent) {
					// Remove parent from the list of check cards.
					lineCards = removeElement(lineCards, cpuParent)
					// Fetch CPU utilization data.
					cpuUtilization := component.GetCpu().GetUtilization()
					if cpuUtilization == nil || cpuUtilization.Avg == nil {
						t.Errorf("ERROR: %s %s %s Type %-20s - CPU utilization data not available",
							timestamp, deviceName, cpu, cpuParent)
					} else {
						t.Logf("INFO: %s %s Type %-20s %-10s - Utilization: %3d%%", timestamp, deviceName, cpu, cpuParent, cpuUtilization.GetAvg())
						validateNoHighCPUSpike(t, dut, cpu)
					}
				}
			})
		}
	}

	if len(lineCards) > 0 {
		t.Errorf("ERROR: Didn't find cpu card for lineCards %s", lineCards)
	}
}

func TestComponentsNoHighMemoryUtilization(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()
	description := "Component"

	controllerCards := components.FindComponentsByType(t, dut, controllerCardType)
	lineCards := components.FindComponentsByType(t, dut, lineCardType)
	chassisCards := components.FindComponentsByType(t, dut, chassisCardType)
	var memoryChassisCards []string
	for _, cc := range chassisCards {
		if val, present := gnmi.Lookup(t, dut, gnmi.OC().Component(cc).Memory().State()).Val(); present && val != nil {
			memoryChassisCards = append(memoryChassisCards, cc)
		}
	}
	chassisCards = memoryChassisCards
	chassisLineCards := make([]string, 0)
	for _, lc := range lineCards {
		compEmptyVal, _ := gnmi.Lookup(t, dut, gnmi.OC().Component(lc).Empty().State()).Val()
		if !compEmptyVal {
			chassisLineCards = append(chassisLineCards, lc)
		}
	}
	lineCards = chassisLineCards
	cardList := append(controllerCards, chassisCards...)
	cardList = append(cardList, lineCards...)
	if len(cardList) == 0 {
		t.Errorf("ERROR: No card has been found.")
	}

	for _, component := range cardList {
		t.Run(component, func(t *testing.T) {
			query := gnmi.OC().Component(component).State()
			timestamp := time.Now().Round(time.Second)
			componentState := gnmi.Get(t, dut, query)
			componentType := componentState.GetType()
			componentPath := gnmi.OC().Component(component)

			if componentType == lineCardType && deviations.LinecardMemoryUtilizationUnsupported(dut) {
				t.Skipf("INFO: Skipping test for linecard component %s due to deviation linecard_memory_utilization_unsupported", component)
			}

			if componentType == lineCardType && !gnmi.Get(t, dut, componentPath.Removable().State()) {
				t.Skipf("Skip the test on non-removable linecard.")
			}

			if deviations.SecondaryControllerCardMemoryUtilizationUnsupported(dut) {
				if componentType == controllerCardType && gnmi.Get(t, dut, componentPath.RedundantRole().State()) == oc.Platform_ComponentRedundantRole_SECONDARY {
					t.Skipf("INFO: Skipping test for secondary controller card component %s due to deviation secondary_controller_card_memory_utilization_unsupported", component)
				}
			}

			memoryState := componentState.GetMemory()
			if memoryState == nil {
				t.Errorf("ERROR: %s - Device: %s - %s: %-40s - Type: %-20s - Memory data not available",
					timestamp, deviceName, description, component, componentType)
			} else {
				memoryAvailable := memoryState.GetAvailable()
				memoryUtilized := memoryState.GetUtilized()
				memoryUtilization := uint8((memoryUtilized * 100) / (memoryAvailable + memoryUtilized))
				t.Logf("INFO: %s - Device: %s - %s: %-40s - Type: %-20s - Utilization: %3d%%", timestamp, deviceName, description, component, componentType, memoryUtilization)
			}
		})
	}
}

func TestSystemProcessNoHighCPUSpike(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()

	query := gnmi.OC().System().ProcessAny().State()
	const description = "System CPU Process"

	timestamp := time.Now().Round(time.Second)
	results := gnmi.GetAll(t, dut, query)
	for _, result := range results {
		processName := result.GetName()
		t.Run(processName, func(t *testing.T) {
			if result.CpuUtilization == nil {
				t.Errorf("%s %s ERROR: %s process %-40s utilization not available", timestamp, deviceName, description, processName)
			} else {
				t.Logf("%s %s INFO: %s process %-40s utilization: %3d%%", timestamp, deviceName, description, processName, result.GetCpuUtilization())
			}
		})
	}
}

func TestSystemProcessNoHighMemorySpike(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()

	query := gnmi.OC().System().ProcessAny().State()
	const description = "System Process Memory"

	currentTime := time.Now().Round(time.Second)
	processes := gnmi.GetAll(t, dut, query)
	for _, process := range processes {
		processName := process.GetName()
		t.Run(processName, func(t *testing.T) {
			if process.MemoryUtilization != nil {
				t.Logf("%s %s INFO:  %s - Process: %-40s - Utilization: %3d%%", currentTime, deviceName, description, processName, process.GetMemoryUtilization())
			} else {
				t.Errorf("%s %s ERROR:  %s - Process: %-40s - Utilization data not available", currentTime, deviceName, description, processName)
			}
		})
	}
}

func TestSystemProcessState(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	deviceName := dut.Name()
	const description = "System Process State"

	query := gnmi.OC().System().ProcessAny().State()
	timestamp := time.Now().Round(time.Second)
	processes := gnmi.GetAll(t, dut, query)
	if len(processes) == 0 {
		t.Fatalf("ERROR: No processes found on device %s", deviceName)
	}

	for i, process := range processes {
		processName := process.GetName()
		subtestName := processName
		if subtestName == "" {
			subtestName = "unnamed"
		}
		if process.Pid != nil {
			subtestName = fmt.Sprintf("%s-PID-%d", subtestName, process.GetPid())
		} else {
			subtestName = fmt.Sprintf("%s-Index-%d", subtestName, i)
		}

		t.Run(subtestName, func(t *testing.T) {
			if processName == "" {
				t.Skipf("%s %s INFO: Skipping subtest, %s process name is empty", timestamp, deviceName, description)
			}
			t.Logf("%s %s INFO: %s - Process Name: %s", timestamp, deviceName, description, processName)

			if process.Pid == nil {
				t.Errorf("%s %s ERROR: %s - Process %s PID is not available", timestamp, deviceName, description, processName)
			} else {
				t.Logf("%s %s INFO: %s - Process %s - PID: %d", timestamp, deviceName, description, processName, process.GetPid())
			}

			if process.StartTime == nil {
				t.Errorf("%s %s ERROR: %s - Process %s StartTime is not available", timestamp, deviceName, description, processName)
			} else {
				t.Logf("%s %s INFO: %s - Process %s - StartTime: %d", timestamp, deviceName, description, processName, process.GetStartTime())
			}
		})
	}
}

func TestNoQueueDrop(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	if deviations.NoQueueDropUnsupported(dut) {
		t.Skipf("Skip test when no-queue drop counters are unsupported")
	}

	type testCase struct {
		desc  string
		path  string
		query ygnmi.WildcardQuery[uint64]
	}

	interfaces := sortedInterfaces(dut.Ports())
	t.Logf("Interfaces: %s", interfaces)

	for _, intf := range interfaces {
		t.Run(intf, func(t *testing.T) {
			qosInterface := gnmi.OC().Qos().Interface(intf)

			cases := []testCase{
				{
					desc:  "Queue Input Dropped packets",
					path:  "/qos/interfaces/interface/input/queues/queue/state/dropped-pkts",
					query: qosInterface.Input().QueueAny().DroppedPkts().State(),
				},
				{
					desc:  "Queue Output Dropped packets",
					path:  "/qos/interfaces/interface/output/queues/queue/state/dropped-pkts",
					query: qosInterface.Output().QueueAny().DroppedPkts().State(),
				},
				{
					desc:  "Queue input voq-output-interface dropped packets",
					path:  "/qos/interfaces/interface/input/virtual-output-queues/voq-interface/queues/queue/state/dropped-pkts",
					query: qosInterface.Input().VoqInterfaceAny().QueueAny().DroppedPkts().State(),
				},
			}

			for _, c := range cases {
				t.Run(c.desc, func(t *testing.T) {
					// Check skips at the individual sub-test level
					if deviations.QOSInQueueDropCounterUnsupported(dut) && c.desc == "Queue Input Dropped packets" {
						t.Skipf("INFO: Skipping test due to %s does not support Queue Input Dropped packets", dut.Vendor())
					}
					if deviations.QOSVoqDropCounterUnsupported(dut) && c.desc == "Queue input voq-output-interface dropped packets" {
						t.Skipf("INFO: Skipping test due to deviation qos_voq_drop_counter_unsupported")
					}

					counters := gnmi.LookupAll(t, dut, c.query)

					if len(counters) == 0 {
						t.Errorf("%s Interface %s Telemetry Value is not present", c.desc, intf)
					}
					for queueID, dropPkt := range counters {
						dropCount, present := dropPkt.Val()
						if !present {
							t.Errorf("%s Interface %s %s Telemetry Value is not present", c.desc, intf, dropPkt.Path)
						} else {
							t.Logf("%s Interface %s, Queue %d has %d drop(s)", dropPkt.Path.GetOrigin(), intf, queueID, dropCount)
						}
					}
				})
			}
		})
	}
}

func TestNoAsicDrop(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	query := gnmi.OC().ComponentAny().IntegratedCircuit().PipelineCounters().Drop().State()
	asicDrops := gnmi.LookupAll(t, dut, query)
	if len(asicDrops) == 0 {
		t.Fatalf("ERROR: No asic drop path exist")
	}

	for _, asicDrop := range asicDrops {
		component := asicDrop.Path.GetElem()[1].GetKey()["name"]
		t.Run("Component "+component, func(t *testing.T) {
			drop, _ := asicDrop.Val()
			if drop.InterfaceBlock != nil {
				if drop.InterfaceBlock.InDrops == nil {
					t.Errorf("ERROR: InDrops counter is not present")
				} else {
					t.Logf("INFO: InDrops counter: %d", drop.InterfaceBlock.GetInDrops())
				}
				if drop.InterfaceBlock.OutDrops == nil {
					t.Errorf("ERROR: OutDrops counter is not present")
				} else {
					t.Logf("INFO: OutDrops counter: %d", drop.InterfaceBlock.GetInDrops())
				}
				if drop.InterfaceBlock.Oversubscription == nil {
					t.Errorf("ERROR: Oversubscription counter is not present")
				} else {
					t.Logf("INFO: Oversubscription counter: %d", drop.InterfaceBlock.GetInDrops())
				}
			}
			if drop.LookupBlock != nil {
				if drop.LookupBlock.AclDrops == nil {
					t.Errorf("ERROR: AclDrops counter is not present")
				} else {
					t.Logf("INFO: AclDrops counter: %d", drop.LookupBlock.GetAclDrops())
				}
				if drop.LookupBlock.ForwardingPolicy == nil {
					t.Errorf("ERROR: ForwardingPolicy is not present")
				} else {
					t.Logf("INFO: GetForwardingPolicy counter: %d", drop.LookupBlock.GetForwardingPolicy())
				}
				if drop.LookupBlock.FragmentTotalDrops == nil {
					t.Errorf("ERROR: FragmentTotalDrops is not present")
				} else {
					t.Logf("INFO: FragmentTotalDrops: %d", drop.LookupBlock.GetFragmentTotalDrops())
				}
				if drop.LookupBlock.IncorrectSoftwareState == nil {
					t.Errorf("ERROR: IncorrectSoftwareState counter is not present")
				} else {
					t.Logf("INFO: IncorrectSoftwareState counter: %d", drop.LookupBlock.GetIncorrectSoftwareState())
				}
				if drop.LookupBlock.InvalidPacket == nil {
					t.Errorf("ERROR: InvalidPacket counter is not present")
				} else {
					t.Logf("INFO: InvalidPacket counter: %d", drop.LookupBlock.GetInvalidPacket())
				}
				if drop.LookupBlock.LookupAggregate == nil {
					t.Errorf("ERROR: LookupAggregate counter is not present")
				} else {
					t.Logf("INFO: LookupAggregate counter: %d", drop.LookupBlock.GetLookupAggregate())
				}
				if drop.LookupBlock.NoLabel == nil {
					t.Errorf("ERROR: NoLabel counter is not present")
				} else {
					t.Logf("INFO: NoLabel counter: %d", drop.LookupBlock.GetNoLabel())
				}
				if drop.LookupBlock.NoNexthop == nil {
					t.Errorf("ERROR: NoNexthop counter is not present")
				} else {
					t.Logf("INFO: NoNexthop counter: %d", drop.LookupBlock.GetNoNexthop())
				}
				if drop.LookupBlock.NoRoute == nil {
					t.Errorf("ERROR: NoRoute counter is not present")
				} else {
					t.Logf("INFO: NoRoute counter: %d", drop.LookupBlock.GetNoNexthop())
				}
				if drop.LookupBlock.RateLimit == nil {
					t.Errorf("ERROR: RateLimit counter is not present")
				} else {
					t.Logf("INFO: RateLimit counter: %d", drop.LookupBlock.GetRateLimit())
				}
				if !deviations.FabricDropCounterUnsupported(dut) {
					if drop.LookupBlock.Oversubscription == nil {
						t.Errorf("ERROR: LookupBlock Oversubscription counter is not present")
					} else {
						t.Logf("INFO: LookupBlock Oversubscription counter: %d", drop.LookupBlock.GetOversubscription())
					}
				}
			}
			if !deviations.FabricDropCounterUnsupported(dut) {
				if drop.CongestionAggregate == nil {
					t.Errorf("ERROR: CongestionAggregate counter is not present")
				} else {
					t.Logf("INFO: CongestionAggregate counter: %d", drop.GetCongestionAggregate())
				}
				if drop.HostInterfaceBlock == nil {
					t.Errorf("ERROR: HostInterfaceBlock is not present")
				} else if drop.HostInterfaceBlock.HostAggregate == nil {
					t.Errorf("ERROR: HostAggregate counter is not present")
				} else {
					t.Logf("INFO: HostAggregate counter: %d", drop.GetHostInterfaceBlock().GetHostAggregate())
				}
			}
		})
	}
}

func TestInterfaceStatus(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	interfaces := sortedInterfaces(dut.Ports())
	t.Logf("Interfaces: %s", interfaces)
	for _, intf := range interfaces {
		t.Run(intf, func(t *testing.T) {
			query := gnmi.OC().Interface(intf).State()
			root := gnmi.Get(t, dut, query)
			t.Logf("INFO: Interface %s: \n", intf)
			if root.OperStatus == oc.Interface_OperStatus_NOT_PRESENT {
				t.Errorf("ERROR: Oper status is not present")
			} else {
				t.Logf("INFO: Oper status: %s", root.GetOperStatus())
			}
			if root.AdminStatus == oc.Interface_AdminStatus_UNSET {
				t.Errorf("ERROR: Admin status is not set")
			} else {
				t.Logf("INFO: Admin status: %s", root.GetAdminStatus())
			}
			if root.Type == oc.IETFInterfaces_InterfaceType_UNSET {
				t.Errorf("ERROR: Type is not present")
			} else {
				t.Logf("INFO: Type: %s", root.GetType())
			}
			cfgDesc, cfgPresent := gnmi.Lookup(t, dut, gnmi.OC().Interface(intf).Description().Config()).Val()
			gotDesc := root.GetDescription()
			switch {
			case cfgPresent && root.Description == nil:
				t.Errorf("ERROR: Description is not present in state, but config is set to %q", cfgDesc)
			case cfgPresent && gotDesc != cfgDesc:
				t.Errorf("ERROR: Description mismatch, got %q, want %q", gotDesc, cfgDesc)
			case cfgPresent:
				t.Logf("INFO: Description: %s", gotDesc)
			case root.Description != nil:
				t.Logf("INFO: Description is present in state without config: %s", gotDesc)
			default:
				t.Logf("INFO: Description is not configured; skipping interface state description check")
			}
			if root.GetCounters().OutOctets == nil {
				t.Errorf("ERROR: Counter OutOctets is not present")
			} else {
				t.Logf("INFO: Counter OutOctets: %d", root.GetCounters().GetOutOctets())
			}
			if deviations.SubintfCountersInMulticastPktsUnsupported(dut) {
				t.Skip("INFO: Skipping test due to deviation subintf_counters_inmulticastpkts_unsupported")
			} else if root.GetCounters().InMulticastPkts == nil {
				t.Errorf("ERROR: Counter InMulticastPkts is not present")
			} else {
				t.Logf("INFO: Counter InMulticastPkts: %d", root.GetCounters().GetInMulticastPkts())
			}
			if root.GetCounters().InDiscards == nil {
				t.Errorf("ERROR: Counter InDiscards is not present")
			} else {
				t.Logf("INFO: Counter InDiscards: %d", root.GetCounters().GetInDiscards())
			}
			if root.GetCounters().InErrors == nil {
				t.Errorf("ERROR: Counter InErrors is not present")
			} else {
				t.Logf("INFO: Counter InErrors: %d", root.GetCounters().GetInErrors())
			}
			if deviations.InterfaceCountersInUnknownProtosUnsupported(dut) {
				t.Logf("Skipping InUnknownProtos check due to InterfaceCountersInUnknownProtosUnsupported deviation.")
			} else if root.GetCounters().InUnknownProtos == nil {
				t.Errorf("ERROR: Counter InUnknownProtos is not present")
			} else {
				t.Logf("INFO: Counter InUnknownProtos: %d", root.GetCounters().GetInUnknownProtos())
			}
			if root.GetCounters().OutDiscards == nil {
				t.Errorf("ERROR: Counter OutDiscards is not present")
			} else {
				t.Logf("INFO: Counter OutDiscards: %d", root.GetCounters().GetOutDiscards())
			}
			if root.GetCounters().OutErrors == nil {
				t.Errorf("ERROR: Counter OutErrors is not present")
			} else {
				t.Logf("INFO: Counter OutErrors: %d", root.GetCounters().GetOutErrors())
			}
			if deviations.InterfaceCountersInFcsErrorsUnsupported(dut) {
				t.Logf("Skipping InFcsErrors check due to InterfaceCountersInFcsErrorsUnsupported devaiation.")
			} else if root.GetCounters().InFcsErrors == nil {
				t.Errorf("ERROR: Counter InFcsErrors is not present")
			} else {
				t.Logf("INFO: Counter InFcsErrors: %d", root.GetCounters().GetInFcsErrors())
			}
		})
	}
}

func TestInterfacesubIntfs(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	configureSubinterfaces(t, dut)

	interfaces := sortedInterfaces(dut.Ports())
	t.Logf("Interfaces: %s", interfaces)
	for _, intf := range interfaces {
		t.Run(intf, func(t *testing.T) {
			subIntfIndexes := gnmi.LookupAll(t, dut, gnmi.OC().Interface(intf).SubinterfaceAny().Index().State())
			for _, index := range subIntfIndexes {
				subIntfIndex, present := index.Val()
				if !present {
					t.Fatalf("ERROR: subIntf index value doesn't exist")
				}

				subIntfPath := gnmi.OC().Interface(intf).Subinterface(subIntfIndex)
				intfPath := gnmi.OC().Interface(intf)
				subIntfState := gnmi.Get(t, dut, subIntfPath.State())
				subIntf := subIntfState.GetName()

				t.Run(subIntf, func(t *testing.T) {
					t.Run("OperStatus", func(t *testing.T) {
						if deviations.Subinterface0StateUnsupported(dut) && subIntfIndex == 0 {
							t.Skipf("Skipping test due to deviation subinterface_0_state_unsupported")
						} else {
							if subIntfState.OperStatus == oc.Interface_OperStatus_NOT_PRESENT {
								t.Errorf("ERROR: Oper status is not up")
							} else {
								t.Logf("INFO: Oper status: %s", subIntfState.GetOperStatus())
							}
						}
					})

					t.Run("AdminStatus", func(t *testing.T) {
						if deviations.Subinterface0StateUnsupported(dut) && subIntfIndex == 0 {
							t.Skipf("Skipping test due to deviation subinterface_0_state_unsupported")
						} else {
							if subIntfState.AdminStatus == oc.Interface_AdminStatus_UNSET {
								t.Errorf("ERROR: Admin status is not up")
							} else {
								t.Logf("INFO: Admin status: %s", subIntfState.GetAdminStatus())
							}
						}
					})

					t.Run("Description", func(t *testing.T) {
						if deviations.Subinterface0StateUnsupported(dut) && subIntfIndex == 0 {
							t.Skipf("Skipping test due to deviation subinterface_0_state_unsupported")
						} else {
							if subIntfState.Description == nil {
								t.Errorf("ERROR: Description is not present")
							} else {
								t.Logf("INFO: Description: %s", subIntfState.GetDescription())
							}
						}
					})

					subIntfCounterPath := subIntfPath.Counters()
					intfCounterPath := intfPath.Counters()
					cases := []struct {
						desc          string
						counter       ygnmi.SingletonQuery[uint64]
						parentCounter ygnmi.SingletonQuery[uint64]
					}{
						{
							desc:          "InDiscards",
							counter:       subIntfCounterPath.InDiscards().State(),
							parentCounter: intfCounterPath.InDiscards().State(),
						},
						{
							desc:          "InErrors",
							counter:       subIntfCounterPath.InErrors().State(),
							parentCounter: intfCounterPath.InErrors().State(),
						},
						{
							desc:          "InUnknownProtos",
							counter:       subIntfCounterPath.InUnknownProtos().State(),
							parentCounter: intfCounterPath.InUnknownProtos().State(),
						},
						{
							desc:          "InMulticastPkts",
							counter:       subIntfCounterPath.InMulticastPkts().State(),
							parentCounter: intfCounterPath.InMulticastPkts().State(),
						},
						{
							desc:          "OutDiscards",
							counter:       subIntfCounterPath.OutDiscards().State(),
							parentCounter: intfCounterPath.OutDiscards().State(),
						},
						{
							desc:          "OutErrors",
							counter:       subIntfCounterPath.OutErrors().State(),
							parentCounter: intfCounterPath.OutErrors().State(),
						},
						{
							desc:          "OutOctets",
							counter:       subIntfCounterPath.OutOctets().State(),
							parentCounter: intfCounterPath.OutOctets().State(),
						},
						{
							desc:          "InFcsErrors",
							counter:       subIntfCounterPath.InFcsErrors().State(),
							parentCounter: intfCounterPath.InFcsErrors().State(),
						},
					}
					t.Logf("Verifying counters for Interfaces: %s", interfaces)
					for _, c := range cases {
						t.Run(c.desc, func(t *testing.T) {
							if c.desc == "InUnknownProtos" && deviations.InterfaceCountersInUnknownProtosUnsupported(dut) {
								t.Skipf("INFO: Skipping test due to deviation interface_counters_in_unknown_protos_unsupported")
							} else if c.desc == "InFcsErrors" && deviations.SubinterfaceCountersInFcsErrorsUnsupported(dut) {
								t.Skipf("INFO: Skipping test due to deviation subinterface_counters_in_fcs_errors_unsupported")
							} else if c.desc == "InMulticastPkts" && deviations.SubintfCountersInMulticastPktsUnsupported(dut) {
								t.Skipf("INFO: Skipping test due to deviation subintf_counters_inmulticastpkts_unsupported")
							} else if c.desc == "InDiscards" && deviations.SubinterfaceCountersInDiscardsUnsupported(dut) {
								t.Skip("INFO: Skipping test due to deviation subinterface_counters_in_discards_unsupported")
							} else if c.desc == "InErrors" && deviations.SubinterfaceCountersInErrorsUnsupported(dut) {
								t.Skip("INFO: Skipping test due to deviation subinterface_counters_in_errors_unsupported")
							} else if c.desc == "OutDiscards" && deviations.SubinterfaceCountersOutDiscardsUnsupported(dut) {
								t.Skip("INFO: Skipping test due to deviation subinterface_counters_out_discards_unsupported")
							} else if c.desc == "OutErrors" && deviations.SubinterfaceCountersOutErrorsUnsupported(dut) {
								t.Skip("INFO: Skipping test due to deviation subinterface_counters_out_errors_unsupported")
							}
							if val, present := gnmi.Lookup(t, dut, c.counter).Val(); present {
								t.Logf("INFO: %s: %d", c.counter, val)
							} else if pVal, pPresent := gnmi.Lookup(t, dut, c.parentCounter).Val(); pPresent {
								t.Logf("INFO: %s: %d", c.parentCounter, pVal)
							} else {
								t.Errorf("ERROR: Neither %s nor %s is present", c.counter, c.parentCounter)
							}
						})
					}
				})
			}
		})
	}
}

func TestInterfaceEthernetNoDrop(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	interfaces := sortedInterfaces(dut.Ports())
	t.Logf("Interfaces: %s", interfaces)
	for _, intf := range interfaces {
		t.Run(intf, func(t *testing.T) {
			counters := gnmi.OC().Interface(intf).Ethernet().Counters()
			cases := []struct {
				desc    string
				counter ygnmi.SingletonQuery[uint64]
			}{
				{
					desc:    "InCrcErrors",
					counter: counters.InCrcErrors().State(),
				},
				{
					desc:    "InMacPauseFrames",
					counter: counters.InMacPauseFrames().State(),
				},
				{
					desc:    "OutMacPauseFrames",
					counter: counters.OutMacPauseFrames().State(),
				},
				{
					desc:    "InBlockErrors",
					counter: counters.InBlockErrors().State(),
				},
			}

			for _, c := range cases {
				t.Run(c.desc, func(t *testing.T) {
					if c.desc == "InBlockErrors" && deviations.InterfaceEthernetInblockErrorsUnsupported(dut) {
						t.Skipf("skip testcase as in-block errors counters are not supported")
					}
					if val, present := gnmi.Lookup(t, dut, c.counter).Val(); present {
						t.Logf("INFO: %s: %d", c.counter, val)
					} else {
						t.Errorf("ERROR: %s is not present", c.counter)
					}
				})
			}
		})
	}
}

func TestSystemAlarms(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	query := gnmi.OC().System().AlarmAny().State()
	alarms := gnmi.LookupAll(t, dut, query)
	if len(alarms) > 0 {
		for _, a := range alarms {
			val, _ := a.Val()
			alarmSeverity := val.GetSeverity()
			// Checking for major system alarms.
			if alarmSeverity == oc.AlarmTypes_OPENCONFIG_ALARM_SEVERITY_MAJOR {
				t.Logf("INFO: System Alarm with severity %s seen: %s", alarmSeverity, val.GetText())
			}
		}
	}
}

func TestFabricDrop(t *testing.T) {
	dut := ondatra.DUT(t, "dut")
	t.Logf("INFO: Check no fabric drop")
	if deviations.FabricDropCounterUnsupported(dut) {
		t.Skipf("INFO: Skipping test due to deviation fabric_drop_counter_unsupported")
	}
	query := gnmi.OC().ComponentAny().IntegratedCircuit().PipelineCounters().Drop().FabricBlock().State()
	t.Logf("query %s", query)
	fabricBlocks := gnmi.GetAll(t, dut, query)
	if len(fabricBlocks) == 0 {
		t.Fatalf("ERROR: %s is not present", query)
	}
	for _, fabricBlock := range fabricBlocks {
		if fabricBlock.LostPackets == nil {
			t.Errorf("ERROR: Fabric LostPackets counter is not present")
		} else {
			t.Logf("INFO: Fabric LostPackets: %d", fabricBlock.GetLostPackets())
		}
		if fabricBlock.FabricAggregate == nil {
			t.Errorf("ERROR: FabricAggregate counter is not present")
		} else {
			t.Logf("INFO: FabricAggregate: %d", fabricBlock.GetFabricAggregate())
		}
		if fabricBlock.InHighPriority == nil {
			t.Errorf("ERROR: Fabric InHighPriority counter is not present")
		} else {
			t.Logf("INFO: Fabric InHighPriority: %d", fabricBlock.GetInHighPriority())
		}
		if fabricBlock.InLowPriority == nil {
			t.Errorf("ERROR: Fabric InLowPriority counter is not present")
		} else {
			t.Logf("INFO: Fabric InLowPriority: %d", fabricBlock.GetInLowPriority())
		}
		if fabricBlock.OutHighPriority == nil {
			t.Errorf("ERROR: Fabric OutHighPriority counter is not present")
		} else {
			t.Logf("INFO: Fabric OutHighPriority: %d", fabricBlock.GetOutHighPriority())
		}
		if fabricBlock.OutLowPriority == nil {
			t.Errorf("ERROR: Fabric OutLowPriority counter is not present")
		} else {
			t.Logf("INFO: Fabric OutLowPriority: %d", fabricBlock.GetOutLowPriority())
		}
	}
}

// TestFanSpeed verifies that the DUT streams /components/component/fan/state/speed
// for its fans and that the fans are spinning. Fans are the installed components
// of type FAN. Devices that do not model fans as FAN components (for example,
// fan speed reported on sensor components under each FAN_TRAY) are validated on
// the components that stream fan speed, and every installed FAN_TRAY must have
// at least one such component.
func TestFanSpeed(t *testing.T) {
	dut := ondatra.DUT(t, "dut")

	empty := make(map[string]bool)
	for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().ComponentAny().Empty().State()) {
		if e, ok := v.Val(); ok {
			empty[componentNameFromPath(v.Path)] = e
		}
	}
	installed := func(compType oc.E_PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT) []string {
		var names []string
		for _, c := range components.FindComponentsByType(t, dut, compType) {
			if empty[c] {
				t.Logf("INFO: Skipping empty slot %s", c)
				continue
			}
			names = append(names, c)
		}
		return names
	}
	fans := installed(fanType)
	fanTrays := installed(fanTrayType)

	// Read the current fan speed of every component, then stream fan speed over a
	// single sampling window. Some devices only stream fan speed when it changes
	// (or on a slow interval), so the initial read is included in the samples.
	query := gnmi.OC().ComponentAny().Fan().Speed().State()
	samples := make(map[string][]uint32)
	for _, v := range gnmi.LookupAll(t, dut, query) {
		if speed, ok := v.Val(); ok {
			name := componentNameFromPath(v.Path)
			samples[name] = append(samples[name], speed)
		}
	}
	t.Logf("INFO: Collecting %s for %v", query, fanSampleWindow)
	for _, s := range gnmi.CollectAll(t, dut, query, fanSampleWindow).Await(t) {
		if speed, ok := s.Val(); ok {
			name := componentNameFromPath(s.Path)
			samples[name] = append(samples[name], speed)
		}
	}

	if len(fans) == 0 {
		t.Logf("INFO: No installed FAN components; validating fan speed on the %d components that stream fan/state/speed (FAN_TRAY components: %v)", len(samples), fanTrays)
		if len(samples) == 0 {
			t.Fatalf("ERROR: No installed FAN component found and no component streams fan/state/speed (FAN_TRAY components: %v)", fanTrays)
		}
		for name := range samples {
			fans = append(fans, name)
		}
		slices.Sort(fans)

		// Every installed fan tray must have at least one child component that
		// streams fan speed.
		parents := make(map[string]string)
		for _, v := range gnmi.LookupAll(t, dut, gnmi.OC().ComponentAny().Parent().State()) {
			if parent, ok := v.Val(); ok {
				parents[componentNameFromPath(v.Path)] = parent
			}
		}
		for _, tray := range fanTrays {
			t.Run(tray, func(t *testing.T) {
				var children []string
				for _, name := range fans {
					if parents[name] == tray {
						children = append(children, name)
					}
				}
				if len(children) == 0 {
					t.Errorf("ERROR: No component under fan tray %s streams fan/state/speed", tray)
					return
				}
				t.Logf("INFO: Fan tray %s components streaming fan speed: %v", tray, children)
			})
		}
	}

	for _, fan := range fans {
		t.Run(fan, func(t *testing.T) {
			speeds := samples[fan]
			if len(speeds) == 0 {
				t.Fatalf("ERROR: %s fan/state/speed was not streamed during %v", fan, fanSampleWindow)
			}
			t.Logf("INFO: %s fan speed samples over %v: %v rpm", fan, fanSampleWindow, speeds)
			for _, speed := range speeds {
				if speed == 0 {
					t.Errorf("ERROR: %s fan is not spinning: speed sample %d rpm", fan, speed)
					break
				}
			}
		})
	}
}

// componentNameFromPath returns the component name key of the given gNMI path.
func componentNameFromPath(p *gpb.Path) string {
	for _, e := range p.GetElem() {
		if e.GetName() == "component" {
			return e.GetKey()["name"]
		}
	}
	return ""
}

// validateNoHighCPUSpike streams /components/component/cpu/utilization/state/avg
// and /components/component/cpu/utilization/state/instant for the given
// component over cpuSampleWindow, and verifies that both leaves are streamed.
// No avg sample may exceed *cpuUtilizationThreshold. Instant samples may spike
// above the threshold for a single sample, but must not exceed it for
// instantSustainedSamples or more consecutive samples.
func validateNoHighCPUSpike(t *testing.T, dut *ondatra.DUTDevice, component string) {
	t.Helper()
	utilization := gnmi.OC().Component(component).Cpu().Utilization()
	// Both collectors stream concurrently over the same sampling window.
	collectors := []struct {
		name string
		// maxConsecutive is the number of consecutive samples above the
		// threshold that is tolerated.
		maxConsecutive int
		collector      *gnmi.Collector[uint8]
	}{
		{name: "avg", maxConsecutive: 0, collector: gnmi.Collect(t, dut, utilization.Avg().State(), cpuSampleWindow)},
		{name: "instant", maxConsecutive: instantSustainedSamples - 1, collector: gnmi.Collect(t, dut, utilization.Instant().State(), cpuSampleWindow)},
	}
	for _, c := range collectors {
		var samples []uint8
		for _, s := range c.collector.Await(t) {
			if v, ok := s.Val(); ok {
				samples = append(samples, v)
			}
		}
		if len(samples) == 0 {
			t.Errorf("ERROR: %s cpu/utilization/state/%s was not streamed during %v", component, c.name, cpuSampleWindow)
			continue
		}
		peak := samples[0]
		consecutive, longest := 0, 0
		for _, v := range samples {
			peak = max(peak, v)
			if uint(v) > *cpuUtilizationThreshold {
				consecutive++
				longest = max(longest, consecutive)
			} else {
				consecutive = 0
			}
		}
		t.Logf("INFO: %s CPU utilization %s samples over %v: %v (peak %d%%, threshold %d%%, longest run above threshold: %d samples)", component, c.name, cpuSampleWindow, samples, peak, *cpuUtilizationThreshold, longest)
		if longest > c.maxConsecutive {
			t.Errorf("ERROR: %s high CPU utilization: %s exceeded threshold %d%% for %d consecutive samples (peak %d%%), want at most %d", component, c.name, *cpuUtilizationThreshold, longest, peak, c.maxConsecutive)
		}
	}
}

func acknowledgeHealthzEvent(t *testing.T, dut *ondatra.DUTDevice, healthPath *tpb.Path, chkRes *hpb.CheckResponse) {
	t.Helper()
	if chkRes == nil || chkRes.GetStatus() == nil {
		return
	}
	eventID := strings.TrimSpace(chkRes.GetStatus().GetId())
	if eventID == "" {
		t.Logf("Healthz Check response has empty event ID; skipping Acknowledge RPC")
		return
	}
	t.Logf("Acknowledging Healthz event %v to release generated artifacts", eventID)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ackReq := &hpb.AcknowledgeRequest{
		Path: healthPath,
		Id:   eventID,
	}
	if _, err := dut.RawAPIs().GNOI(t).Healthz().Acknowledge(ctx, ackReq); err != nil {
		t.Logf("Warning: Failed to acknowledge Healthz event %v: %v", eventID, err)
	}
}
