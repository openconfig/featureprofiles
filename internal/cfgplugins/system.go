// Copyright 2025 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package cfgplugins is a collection of OpenConfig configuration libraries for system and network instance.
//
// Each plugin function has parameters for a gnmi Batch, values to use in the configuration
// and an ondatra.DUTDevice.  Each function returns OpenConfig values.
//
// The configuration function will modify the batch which is passed in by reference. The caller may
// pass nil as the configuration values to use in which case the function will provide a set of
// default values.  The ondatra.DUTDevice is used to determine any configuration deviations which
// may be necessary.
//
// The caller may choose to use the returned OC value to customize the values set by this
// function or for use in a non-batch use case.
package cfgplugins

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openconfig/featureprofiles/internal/deviations"
	"github.com/openconfig/functional-translators/registrar"
	gpb "github.com/openconfig/gnmi/proto/gnmi"
	"github.com/openconfig/ondatra"
	"github.com/openconfig/ondatra/gnmi"
	"github.com/openconfig/ondatra/gnmi/oc"
	"github.com/openconfig/ygnmi/ygnmi"
	"github.com/openconfig/ygot/ygot"
)

var (
	fibCacheMu                  sync.Mutex
	fibResourceCache            = make(map[string]string)
	icComponentCache            = make(map[string][]string)
	icUtilizationUnsupportedMap = make(map[string]bool)

	candidateFIBResourceNames = []string{
		"FIB",
		"Routing/Resource6",
		"ip-lpm-routes",
		"central_em_0",
	}
	chassisFIBResourceNames = []string{
		"Routing/Resource1", "Routing/Resource2", "Routing/Resource3",
		"Routing/Resource4", "Routing/Resource5", "Routing/Resource6",
		"Routing2/Resource1", "Routing2/Resource2", "Routing2/Resource3",
		"Routing2/Resource4", "Routing2/Resource5", "Routing2/Resource6",
	}
)

// ResourceUtilizationCfg holds parameters for configuring system hardware resource
// utilization thresholds under /system/utilization/resources/resource ([OC-Group-D]).
type ResourceUtilizationCfg struct {
	ResourceName            string
	UsedThresholdUpper      uint8
	UsedThresholdUpperClear uint8
}

// HardwareResourceUtilization holds a snapshot of INTEGRATED_CIRCUIT (or Chassis aggregate)
// hardware FIB resource utilization state leaves from [OC-Group-D].
type HardwareResourceUtilization struct {
	Name                       string
	Used                       uint64
	Free                       uint64
	MaxLimit                   uint64
	Committed                  uint64
	CommittedPresent           bool
	HighWatermark              uint64
	HighWatermarkPresent       bool
	UsedThresholdUpper         uint8
	UsedThresholdUpperClear    uint8
	UsedThresholdUpperExceeded bool
}

// CreateGNMIServer creates a gNMI server on the DUT on a given network-instance.
func CreateGNMIServer(t testing.TB, d *ondatra.DUTDevice, batch *gnmi.SetBatch, nip *NetworkInstanceParams, port uint16, transportSec bool) {
	var niName string
	var gnmiServerName string

	if nip.Default {
		// It is expected that network-instance name and gRPC server name are "DEFAULT" for default network instance.
		niName = nip.Name
		gnmiServerName = nip.Name
		// If not aligned with OC, then use deviation flags to set network-instance name and gRPC server name.
		// This validation to be removed when the deviation flags are removed.
		if deviations.DefaultNetworkInstance(d) != "" {
			niName = deviations.DefaultNetworkInstance(d)
		}
		if deviations.DefaultNiGnmiServerName(d) != "" {
			gnmiServerName = deviations.DefaultNiGnmiServerName(d)
		}
	} else {
		niName, gnmiServerName = nip.Name, "gnxi-"+nip.Name
	}
	t.Logf("Creating gNMI server %s on network instance: %s", gnmiServerName, niName)
	gnmiServerPath := gnmi.OC().System().GrpcServer(gnmiServerName)
	gnmiServer := &oc.System_GrpcServer{
		Name:            ygot.String(gnmiServerName),
		Port:            ygot.Uint16(port),
		Enable:          ygot.Bool(true),
		NetworkInstance: ygot.String(niName),
	}
	gnmiServer.TransportSecurity = ygot.Bool(transportSec || deviations.RequireTransportSecurity(d))
	if !deviations.GrpcServerServicesUnsupported(d) {
		gnmiServer.Services = []oc.E_SystemGrpc_GRPC_SERVICE{oc.SystemGrpc_GRPC_SERVICE_GNMI}
	}
	gnmi.BatchUpdate(batch, gnmiServerPath.Config(), gnmiServer)
}

// FindLineCardParent traverses up the component hierarchy starting from the given component name
// to find the nearest ancestor component of type LINECARD. It returns the name of the LINECARD
// component if found, or an error otherwise.
func FindLineCardParent(t *testing.T, dut *ondatra.DUTDevice, startComponentName string) string {
	t.Helper()

	currentComponentName := startComponentName
	depth := 0
	maxDepth := 10
	for {
		if depth >= maxDepth {
			t.Fatalf("Exceeded maximum search depth while searching for LINECARD parent for starting component %s.", startComponentName)
		}
		componentTypePath := gnmi.OC().Component(currentComponentName).Type().State()
		currentType, ok := gnmi.Lookup(t, dut, componentTypePath).Val()
		if !ok {
			t.Logf("Component %s not found or missing state data. Continuing to search for parent", currentComponentName)
		}

		t.Logf("Component %s has type: %v", currentComponentName, currentType)
		if currentType == oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_LINECARD {
			t.Logf("Successfully traced to parent line card: %s", currentComponentName)
			return currentComponentName
		}

		parentPath := gnmi.OC().Component(currentComponentName).Parent().State()
		parentName, ok := gnmi.Lookup(t, dut, parentPath).Val()

		if !ok || parentName == "" {
			t.Fatalf("Failed to find a parent component of type LINECARD for starting component %s.", startComponentName)
		}
		currentComponentName = parentName
		depth++
	}
}

func functionalTranslatorOpts(t *testing.T, ftName string) []ygnmi.Option {
	t.Helper()
	if ftName == "" {
		return nil
	}
	ft, ok := registrar.FunctionalTranslatorRegistry[ftName]
	if !ok {
		t.Fatalf("Functional translator %s is not registered", ftName)
	}
	return []ygnmi.Option{ygnmi.WithFT(ft)}
}

var npuRegex = regexp.MustCompile(`(NPU)(\d+)$`)

func ftCompatibleResourceAndComponent(resourceName, componentName string) (string, string) {
	ftResourceName := strings.ReplaceAll(resourceName, "_", "-")
	ftComponent := npuRegex.ReplaceAllString(componentName, "$1-$2")
	return ftResourceName, ftComponent
}

func findActiveICComponents(t *testing.T, dut *ondatra.DUTDevice) []string {
	t.Helper()
	dutName := dut.Name()
	fibCacheMu.Lock()
	if cached, ok := icComponentCache[dutName]; ok {
		fibCacheMu.Unlock()
		return cached
	}
	fibCacheMu.Unlock()

	typeVals := gnmi.LookupAll(t, dut, gnmi.OC().ComponentAny().Type().State())
	var ics []string
	for _, tv := range typeVals {
		gotType, ok := tv.Val()
		if !ok || gotType != oc.PlatformTypes_OPENCONFIG_HARDWARE_COMPONENT_INTEGRATED_CIRCUIT {
			continue
		}
		if elems := tv.Path.GetElem(); len(elems) > 1 {
			if name := elems[1].GetKey()["name"]; name != "" {
				if oper, ok := gnmi.Lookup(t, dut, gnmi.OC().Component(name).OperStatus().State()).Val(); !ok || oper == oc.PlatformTypes_COMPONENT_OPER_STATUS_ACTIVE {
					ics = append(ics, name)
				}
			}
		}
	}

	fibCacheMu.Lock()
	icComponentCache[dutName] = ics
	fibCacheMu.Unlock()
	return ics
}

// DiscoverFIBResourceName dynamically discovers the platform's FIB hardware resource name
// by inspecting deviations and active INTEGRATED_CIRCUIT components.
func DiscoverFIBResourceName(t *testing.T, dut *ondatra.DUTDevice) string {
	t.Helper()
	if deviations.UseChassisAggregateUtilization(dut) {
		return "Routing/Resource6"
	}
	if deviations.Ciscoxr8000IntegratedCircuitResourceFt(dut) != "" {
		return "central_em_0"
	}
	dutName := dut.Name()
	fibCacheMu.Lock()
	if cached, ok := fibResourceCache[dutName]; ok {
		fibCacheMu.Unlock()
		return cached
	}
	fibCacheMu.Unlock()

	nameVals := gnmi.LookupAll(t, dut, gnmi.OC().ComponentAny().IntegratedCircuit().Utilization().ResourceAny().Name().State())
	discovered := "FIB"
	if len(nameVals) == 0 {
		fibCacheMu.Lock()
		fibResourceCache[dutName] = discovered
		icUtilizationUnsupportedMap[dutName] = true
		fibCacheMu.Unlock()
		return discovered
	}

	seenNames := make(map[string]bool, len(nameVals))
	for _, nv := range nameVals {
		if n, ok := nv.Val(); ok && n != "" {
			trimmed := strings.TrimSuffix(n, "/-")
			seenNames[trimmed] = true
		}
	}
	foundCandidate := false
	for _, cand := range candidateFIBResourceNames {
		if seenNames[cand] {
			discovered = cand
			foundCandidate = true
			break
		}
	}

	fibCacheMu.Lock()
	fibResourceCache[dutName] = discovered
	if !foundCandidate {
		icUtilizationUnsupportedMap[dutName] = true
	}
	fibCacheMu.Unlock()
	return discovered
}

// HardwareResourceUtilizationSupported reports whether hardware resource utilization telemetry
// was found on dut by DiscoverFIBResourceName (or QueryHardwareFIBUtilization). Callers use it to
// skip sending an empty batch from ConfigureResourceUtilizationThreshold.
func HardwareResourceUtilizationSupported(dut *ondatra.DUTDevice) bool {
	fibCacheMu.Lock()
	defer fibCacheMu.Unlock()
	return !icUtilizationUnsupportedMap[dut.Name()]
}

// ConfigureResourceUtilizationThreshold appends /system/utilization/resources/resource
// ([OC-Group-D]) threshold configuration to sb and returns sb. Nothing is appended when hardware
// resource utilization telemetry is not populated on the DUT.
func ConfigureResourceUtilizationThreshold(t *testing.T, dut *ondatra.DUTDevice, sb *gnmi.SetBatch, cfg ResourceUtilizationCfg) *gnmi.SetBatch {
	t.Helper()
	resName := cfg.ResourceName
	if resName == "" {
		resName = DiscoverFIBResourceName(t, dut)
	}
	res := &oc.System_Utilization_Resource{
		Name:                    ygot.String(resName),
		UsedThresholdUpper:      ygot.Uint8(cfg.UsedThresholdUpper),
		UsedThresholdUpperClear: ygot.Uint8(cfg.UsedThresholdUpperClear),
	}
	fibCacheMu.Lock()
	unsupported := icUtilizationUnsupportedMap[dut.Name()]
	fibCacheMu.Unlock()
	if unsupported {
		t.Logf("Note: hardware resource utilization telemetry is not populated on %s; skipping /system/utilization/resources/resource[name=%s]/config", dut.Name(), resName)
		return sb
	}
	gnmi.BatchReplace(sb, gnmi.OC().System().Utilization().Resource(resName).Config(), res)
	return sb
}

// DeleteResourceUtilizationThreshold deletes /system/utilization/resources/resource[name=resourceName]/config
// on the DUT, logging a non-fatal note if the platform does not support the path.
func DeleteResourceUtilizationThreshold(t *testing.T, dut *ondatra.DUTDevice, resourceName string) {
	t.Helper()
	if resourceName == "" {
		return
	}
	fibCacheMu.Lock()
	unsupported := icUtilizationUnsupportedMap[dut.Name()]
	fibCacheMu.Unlock()
	if unsupported {
		return
	}
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		t.Logf("Note: unable to create ygnmi client to delete resource threshold %s: %v", resourceName, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	b := &ygnmi.SetBatch{}
	ygnmi.BatchDelete(b, gnmi.OC().System().Utilization().Resource(resourceName).Config())
	if _, err := b.Set(ctx, c); err != nil {
		t.Logf("Note: deleting /system/utilization/resources/resource[name=%s]/config returned non-fatal error: %v", resourceName, err)
	}
}

// LookupResourceUtilizationThresholdState looks up /system/utilization/resources/resource[name=resourceName]/state
// non-fatally using ygnmi.Lookup so platforms that reject the subscription path with InvalidArgument do not abort the test.
func LookupResourceUtilizationThresholdState(t *testing.T, dut *ondatra.DUTDevice, resourceName string) (*oc.System_Utilization_Resource, bool) {
	t.Helper()
	if resourceName == "" {
		resourceName = DiscoverFIBResourceName(t, dut)
	}
	fibCacheMu.Lock()
	unsupported := icUtilizationUnsupportedMap[dut.Name()]
	fibCacheMu.Unlock()
	if unsupported {
		return nil, false
	}
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	val, err := ygnmi.Lookup(ctx, c, gnmi.OC().System().Utilization().Resource(resourceName).State())
	if err != nil || val == nil {
		return nil, false
	}
	resState, ok := val.Val()
	return resState, ok && resState != nil
}

// QueryHardwareFIBUtilization queries [OC-Group-D] hardware FIB utilization state leaves across all
// active INTEGRATED_CIRCUIT components (or Chassis aggregate when UseChassisAggregateUtilization is enabled).
func QueryHardwareFIBUtilization(t *testing.T, dut *ondatra.DUTDevice, resourceName string) map[string]*HardwareResourceUtilization {
	t.Helper()
	if resourceName == "" {
		resourceName = DiscoverFIBResourceName(t, dut)
	}
	results := make(map[string]*HardwareResourceUtilization)

	if deviations.UseChassisAggregateUtilization(dut) {
		var totalUsed, totalFree, totalMaxLimit uint64
		var found bool
		for _, resName := range chassisFIBResourceNames {
			resPath := gnmi.OC().Component("Chassis").Chassis().Utilization().Resource(resName)
			val, present := gnmi.Lookup(t, dut, resPath.State()).Val()
			if !present || val == nil {
				continue
			}
			found = true
			totalUsed += val.GetUsed()
			totalFree += val.GetFree()
			totalMaxLimit += val.GetMaxLimit()
		}
		if found {
			results["Chassis"] = &HardwareResourceUtilization{
				Name:     resourceName,
				Used:     totalUsed,
				Free:     totalFree,
				MaxLimit: totalMaxLimit,
			}
		}
		return results
	}

	ftOpts := functionalTranslatorOpts(t, deviations.Ciscoxr8000IntegratedCircuitResourceFt(dut))
	if len(ftOpts) == 0 {
		fibCacheMu.Lock()
		unsupported := icUtilizationUnsupportedMap[dut.Name()]
		fibCacheMu.Unlock()
		if unsupported {
			return results
		}
		allResources := gnmi.LookupAll(t, dut, gnmi.OC().ComponentAny().IntegratedCircuit().Utilization().ResourceAny().State())
		if len(allResources) == 0 {
			fibCacheMu.Lock()
			icUtilizationUnsupportedMap[dut.Name()] = true
			fibCacheMu.Unlock()
			return results
		}
		lookupName := resourceName
		if deviations.MismatchedHardwareResourceNameInComponent(dut) {
			lookupName += "/-"
		}
		byIC := make(map[string][]*oc.Component_IntegratedCircuit_Utilization_Resource)
		for _, rv := range allResources {
			val, present := rv.Val()
			if !present || val == nil {
				continue
			}
			elems := rv.Path.GetElem()
			if len(elems) < 2 {
				continue
			}
			icName := elems[1].GetKey()["name"]
			if icName != "" {
				byIC[icName] = append(byIC[icName], val)
			}
		}
		for ic, resList := range byIC {
			var matched *oc.Component_IntegratedCircuit_Utilization_Resource
			var totalUsed, totalFree, totalMax uint64
			// freeFromState records whether the DUT reported state/free (for every bank summed into
			// totalFree), in which case it is used as is.
			freeFromState := len(resList) > 0
			for _, r := range resList {
				totalUsed += r.GetUsed()
				totalFree += r.GetFree()
				totalMax += r.GetMaxLimit()
				if r.Free == nil {
					freeFromState = false
				}
				if r.GetName() == lookupName || r.GetName() == resourceName {
					matched = r
				}
			}
			u := &HardwareResourceUtilization{
				Name:     resourceName,
				Used:     totalUsed,
				Free:     totalFree,
				MaxLimit: totalMax,
			}
			if matched != nil && matched.GetUsed() > 0 {
				resPath := gnmi.OC().Component(ic).IntegratedCircuit().Utilization().Resource(matched.GetName())
				committed, committedOk := gnmi.Lookup(t, dut, resPath.Committed().State()).Val()
				hwm, hwmOk := gnmi.Lookup(t, dut, resPath.HighWatermark().State()).Val()
				u = &HardwareResourceUtilization{
					Name:                       matched.GetName(),
					Used:                       matched.GetUsed(),
					Free:                       matched.GetFree(),
					MaxLimit:                   matched.GetMaxLimit(),
					Committed:                  committed,
					CommittedPresent:           committedOk,
					HighWatermark:              hwm,
					HighWatermarkPresent:       hwmOk,
					UsedThresholdUpper:         matched.GetUsedThresholdUpper(),
					UsedThresholdUpperClear:    matched.GetUsedThresholdUpperClear(),
					UsedThresholdUpperExceeded: matched.GetUsedThresholdUpperExceeded(),
				}
				freeFromState = matched.Free != nil
			}
			// Derive free from max-limit and used only when the DUT does not report state/free.
			if !freeFromState && u.MaxLimit >= u.Used && u.MaxLimit > 0 {
				u.Free = u.MaxLimit - u.Used
			}
			if u.Used > 0 || u.Free > 0 || u.MaxLimit > 0 {
				results[ic] = u
			}
		}
		return results
	}

	if fast, ok := queryICUtilizationBatched(t, dut, resourceName, deviations.Ciscoxr8000IntegratedCircuitResourceFt(dut)); ok {
		return fast
	}

	// Fallback: query each INTEGRATED_CIRCUIT component one leaf at a time.
	ics := findActiveICComponents(t, dut)
	lookupName := resourceName
	if deviations.MismatchedHardwareResourceNameInComponent(dut) {
		lookupName += "/-"
	}

	for _, ic := range ics {
		resPath := gnmi.OC().Component(ic).IntegratedCircuit().Utilization().Resource(lookupName)
		resVal, ok := gnmi.Lookup(t, dut, resPath.State()).Val()
		u := &HardwareResourceUtilization{
			Name: resourceName,
		}
		if ok && resVal != nil {
			committed, committedOk := gnmi.Lookup(t, dut, resPath.Committed().State()).Val()
			hwm, hwmOk := gnmi.Lookup(t, dut, resPath.HighWatermark().State()).Val()

			u = &HardwareResourceUtilization{
				Name:                       resVal.GetName(),
				Used:                       resVal.GetUsed(),
				Free:                       resVal.GetFree(),
				MaxLimit:                   resVal.GetMaxLimit(),
				Committed:                  committed,
				CommittedPresent:           committedOk,
				HighWatermark:              hwm,
				HighWatermarkPresent:       hwmOk,
				UsedThresholdUpper:         resVal.GetUsedThresholdUpper(),
				UsedThresholdUpperClear:    resVal.GetUsedThresholdUpperClear(),
				UsedThresholdUpperExceeded: resVal.GetUsedThresholdUpperExceeded(),
			}
		}

		// freeFromState records whether the DUT reported state/free for the bank that used and
		// max-limit come from, in which case it is used as is.
		freeFromState := ok && resVal != nil && resVal.Free != nil

		if len(ftOpts) > 0 {
			ftRes, ftComp := ftCompatibleResourceAndComponent(lookupName, ic)
			ftPath := gnmi.OC().Component(ftComp).IntegratedCircuit().Utilization().Resource(ftRes)
			optDut := dut.GNMIOpts().WithYGNMIOpts(ftOpts...)
			if v, ok := gnmi.Lookup(t, optDut, ftPath.Used().State()).Val(); ok {
				u.Used = v
				freeFromState = false
			}
			if v, ok := gnmi.Lookup(t, optDut, ftPath.UsedThresholdUpperClear().State()).Val(); ok {
				u.UsedThresholdUpperClear = v
			}
			if v, ok := gnmi.Lookup(t, optDut, ftPath.UsedThresholdUpper().State()).Val(); ok {
				u.UsedThresholdUpper = v
			}
			if v, ok := gnmi.Lookup(t, optDut, ftPath.MaxLimit().State()).Val(); ok {
				u.MaxLimit = v
				freeFromState = false
			}
			if v, ok := gnmi.Lookup(t, optDut, ftPath.Name().State()).Val(); ok && v != "" {
				u.Name = strings.ReplaceAll(v, "-", "_")
			}

			// Aggregate across all hardware resource banks reported by the functional translator on this NPU
			// when the single bank (e.g. central_em_0) does not hold the LPM prefix entries.
			usedVals := gnmi.LookupAll(t, optDut, gnmi.OC().Component(ftComp).IntegratedCircuit().Utilization().ResourceAny().Used().State())
			maxVals := gnmi.LookupAll(t, optDut, gnmi.OC().Component(ftComp).IntegratedCircuit().Utilization().ResourceAny().MaxLimit().State())
			var totalFTUsed, totalFTMax uint64
			for _, uv := range usedVals {
				if val, present := uv.Val(); present {
					totalFTUsed += val
				}
			}
			for _, mv := range maxVals {
				if val, present := mv.Val(); present {
					totalFTMax += val
				}
			}
			if totalFTUsed > u.Used && totalFTMax > 0 {
				u.Used = totalFTUsed
				u.MaxLimit = totalFTMax
				freeFromState = false
			}
		}

		if (!ok || resVal == nil) && u.Used == 0 && u.Free == 0 && u.MaxLimit == 0 {
			continue
		}
		// Functional translator banks do not report free; derive it only when state/free is not populated.
		if !freeFromState && u.MaxLimit >= u.Used && u.MaxLimit > 0 {
			u.Free = u.MaxLimit - u.Used
		}
		results[ic] = u
	}
	return results
}

// fibQueryTimeout bounds each batched hardware resource utilization query. A query through a
// functional translator reads the vendor-native resource tree of every component, which can take
// tens of seconds on large platforms.
const fibQueryTimeout = 3 * time.Minute

var fibYGNMIClients = make(map[string]*ygnmi.Client)

// fibYGNMIClient returns a ygnmi client for dut that is created once per DUT and then reused, so
// repeated utilization queries do not open a new gNMI connection each time.
func fibYGNMIClient(t *testing.T, dut *ondatra.DUTDevice) (*ygnmi.Client, error) {
	t.Helper()
	fibCacheMu.Lock()
	c, ok := fibYGNMIClients[dut.Name()]
	fibCacheMu.Unlock()
	if ok {
		return c, nil
	}
	c, err := ygnmi.NewClient(dut.RawAPIs().GNMI(t), ygnmi.WithTarget(dut.Name()))
	if err != nil {
		return nil, err
	}
	fibCacheMu.Lock()
	fibYGNMIClients[dut.Name()] = c
	fibCacheMu.Unlock()
	return c, nil
}

// pathElemKey returns the "name" key of the first element of elems called elemName.
func pathElemKey(elems []*gpb.PathElem, elemName string) string {
	for _, e := range elems {
		if e.GetName() == elemName {
			return e.GetKey()["name"]
		}
	}
	return ""
}

// ftResourceBank holds the utilization leaves of one hardware resource bank reported for an
// INTEGRATED_CIRCUIT component.
type ftResourceBank struct {
	used, maxLimit, upper, upperClear                   uint64
	usedPresent, maxPresent, upperPresent, clearPresent bool
}

// recordingFT wraps a functional translator and records the resource banks of every notification
// it translates. ygnmi returns only the queried leaf to the caller, but the translator emits all
// the leaves of each resource bank it translates, so one subscription through recordingFT
// returns every leaf of every bank on every component.
type recordingFT struct {
	ygnmi.FunctionalTranslator
	mu    sync.Mutex
	banks map[string]map[string]*ftResourceBank // component name -> resource name -> bank
}

// Translate translates sr with the wrapped functional translator and records the result.
func (r *recordingFT) Translate(sr *gpb.SubscribeResponse) (*gpb.SubscribeResponse, error) {
	out, err := r.FunctionalTranslator.Translate(sr)
	if err == nil {
		r.record(out.GetUpdate())
	}
	return out, err
}

func (r *recordingFT) record(n *gpb.Notification) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range n.GetUpdate() {
		elems := append(append([]*gpb.PathElem{}, n.GetPrefix().GetElem()...), u.GetPath().GetElem()...)
		comp, res := pathElemKey(elems, "component"), pathElemKey(elems, "resource")
		if comp == "" || res == "" {
			continue
		}
		v, ok := u.GetVal().GetValue().(*gpb.TypedValue_UintVal)
		if !ok {
			continue
		}
		if r.banks[comp] == nil {
			r.banks[comp] = make(map[string]*ftResourceBank)
		}
		b := r.banks[comp][res]
		if b == nil {
			b = &ftResourceBank{}
			r.banks[comp][res] = b
		}
		switch elems[len(elems)-1].GetName() {
		case "used":
			b.used, b.usedPresent = v.UintVal, true
		case "max-limit":
			b.maxLimit, b.maxPresent = v.UintVal, true
		case "used-threshold-upper":
			b.upper, b.upperPresent = v.UintVal, true
		case "used-threshold-upper-clear":
			b.upperClear, b.clearPresent = v.UintVal, true
		}
	}
}

// lookupAllFTResourceBanks returns the resource banks reported through functional translator ft
// for all components, keyed by component name and then by resource name, using a single
// subscription. Banks received before a query error or timeout are still returned.
func lookupAllFTResourceBanks(c *ygnmi.Client, ft ygnmi.FunctionalTranslator) map[string]map[string]*ftResourceBank {
	rec := &recordingFT{FunctionalTranslator: ft, banks: make(map[string]map[string]*ftResourceBank)}
	ctx, cancel := context.WithTimeout(context.Background(), fibQueryTimeout)
	defer cancel()
	_, _ = ygnmi.LookupAll(ctx, c, gnmi.OC().ComponentAny().IntegratedCircuit().Utilization().ResourceAny().Used().State(), ygnmi.WithFT(rec))
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.banks
}

// queryICUtilizationBatched returns per-INTEGRATED_CIRCUIT hardware resource utilization using at
// most two wildcard queries for all components: one for the native resource state and, when
// ftName is set, one through that functional translator. It returns ok=false when neither query
// returns data, so the caller can fall back to per-leaf lookups.
func queryICUtilizationBatched(t *testing.T, dut *ondatra.DUTDevice, resourceName, ftName string) (map[string]*HardwareResourceUtilization, bool) {
	t.Helper()
	ics := findActiveICComponents(t, dut)
	if len(ics) == 0 {
		return nil, false
	}
	c, err := fibYGNMIClient(t, dut)
	if err != nil {
		return nil, false
	}
	lookupName := resourceName
	if deviations.MismatchedHardwareResourceNameInComponent(dut) {
		lookupName += "/-"
	}

	// One native wildcard query for all INTEGRATED_CIRCUIT components.
	native := make(map[string]map[string]*oc.Component_IntegratedCircuit_Utilization_Resource)
	ctx, cancel := context.WithTimeout(context.Background(), fibQueryTimeout)
	vals, err := ygnmi.LookupAll(ctx, c, gnmi.OC().ComponentAny().IntegratedCircuit().Utilization().ResourceAny().State())
	cancel()
	if err == nil {
		for _, v := range vals {
			r, ok := v.Val()
			if !ok || r == nil {
				continue
			}
			ic := pathElemKey(v.Path.GetElem(), "component")
			if ic == "" {
				continue
			}
			if native[ic] == nil {
				native[ic] = make(map[string]*oc.Component_IntegratedCircuit_Utilization_Resource)
			}
			native[ic][r.GetName()] = r
		}
	}

	// One functional translator query for all components.
	var ftBanks map[string]map[string]*ftResourceBank
	if ftName != "" {
		ft, ok := registrar.FunctionalTranslatorRegistry[ftName]
		if !ok {
			t.Fatalf("Functional translator %s is not registered", ftName)
		}
		start := time.Now()
		ftBanks = lookupAllFTResourceBanks(c, ft)
		t.Logf("Queried hardware resource utilization of %d components through functional translator %s in %v", len(ftBanks), ftName, time.Since(start).Round(time.Second))
	}
	if len(native) == 0 && len(ftBanks) == 0 {
		return nil, false
	}

	results := make(map[string]*HardwareResourceUtilization, len(ics))
	for _, ic := range ics {
		var banks map[string]*ftResourceBank
		ftRes := ""
		if ftName != "" {
			var ftComp string
			ftRes, ftComp = ftCompatibleResourceAndComponent(lookupName, ic)
			banks = ftBanks[ftComp]
		}
		if u := buildICUtilization(resourceName, lookupName, native[ic], ftRes, banks); u != nil {
			results[ic] = u
		}
	}
	return results, true
}

// buildICUtilization computes the utilization of resourceName on one INTEGRATED_CIRCUIT
// component from its native resource state and its resource banks reported through a functional
// translator (keyed by resource name; ftRes is the translator's name for resourceName). It
// matches the per-leaf fallback in QueryHardwareFIBUtilization and returns nil when the component
// reports no utilization.
func buildICUtilization(resourceName, lookupName string, nativeRes map[string]*oc.Component_IntegratedCircuit_Utilization_Resource, ftRes string, banks map[string]*ftResourceBank) *HardwareResourceUtilization {
	u := &HardwareResourceUtilization{Name: resourceName}
	r := nativeRes[lookupName]
	if r == nil {
		r = nativeRes[resourceName]
	}
	if r != nil {
		u = &HardwareResourceUtilization{
			Name:                       r.GetName(),
			Used:                       r.GetUsed(),
			Free:                       r.GetFree(),
			MaxLimit:                   r.GetMaxLimit(),
			Committed:                  r.GetCommitted(),
			CommittedPresent:           r.Committed != nil,
			HighWatermark:              r.GetHighWatermark(),
			HighWatermarkPresent:       r.HighWatermark != nil,
			UsedThresholdUpper:         r.GetUsedThresholdUpper(),
			UsedThresholdUpperClear:    r.GetUsedThresholdUpperClear(),
			UsedThresholdUpperExceeded: r.GetUsedThresholdUpperExceeded(),
		}
	}

	// freeFromState records whether the DUT reported state/free for the bank that used and
	// max-limit come from, in which case it is used as is.
	freeFromState := r != nil && r.Free != nil

	if len(banks) > 0 {
		var totalUsed, totalMax uint64
		for _, b := range banks {
			totalUsed += b.used
			totalMax += b.maxLimit
		}
		if b, ok := banks[ftRes]; ok {
			if b.usedPresent {
				u.Used = b.used
				freeFromState = false
			}
			if b.clearPresent {
				u.UsedThresholdUpperClear = uint8(b.upperClear)
			}
			if b.upperPresent {
				u.UsedThresholdUpper = uint8(b.upper)
			}
			if b.maxPresent {
				u.MaxLimit = b.maxLimit
				freeFromState = false
			}
			u.Name = strings.ReplaceAll(ftRes, "-", "_")
		}
		// Aggregate across all hardware resource banks on this component when the single bank does
		// not hold the prefix entries.
		if totalUsed > u.Used && totalMax > 0 {
			u.Used = totalUsed
			u.MaxLimit = totalMax
			freeFromState = false
		}
	}

	if r == nil && u.Used == 0 && u.Free == 0 && u.MaxLimit == 0 {
		return nil
	}
	// Functional translator banks do not report free; derive it only when state/free is not populated.
	if !freeFromState && u.MaxLimit >= u.Used && u.MaxLimit > 0 {
		u.Free = u.MaxLimit - u.Used
	}
	return u
}

// AwaitHardwareFIBUtilization watches [OC-Group-D] hardware FIB utilization state on each active
// INTEGRATED_CIRCUIT component (or Chassis aggregate) using gnmi.WatchAll until pred(compName, u)
// returns true or timeout expires.
func AwaitHardwareFIBUtilization(
	t *testing.T,
	dut *ondatra.DUTDevice,
	resourceName string,
	timeout time.Duration,
	pred func(compName string, u *HardwareResourceUtilization) bool,
) map[string]*HardwareResourceUtilization {
	t.Helper()
	if resourceName == "" || resourceName == "FIB" {
		resourceName = DiscoverFIBResourceName(t, dut)
	}

	checkAll := func() (map[string]*HardwareResourceUtilization, bool) {
		utzMap := QueryHardwareFIBUtilization(t, dut, resourceName)
		if len(utzMap) == 0 {
			return utzMap, false
		}
		for compName, u := range utzMap {
			if !pred(compName, u) {
				return utzMap, false
			}
		}
		return utzMap, true
	}

	if initialMap, ok := checkAll(); ok {
		return initialMap
	}

	// Re-evaluate on each new [OC-Group-D] SAMPLE update until pred holds or timeout expires. The
	// WatchAll predicate only signals that a fresh sample (at least one sample interval after the
	// subscription started) arrived; QueryHardwareFIBUtilization runs on the test goroutine, since
	// it uses t-based gNMI helpers that must not run inside the WatchAll goroutine.
	const fibSampleInterval = 5 * time.Second
	sampleOpts := dut.GNMIOpts().WithYGNMIOpts(
		ygnmi.WithSubscriptionMode(gpb.SubscriptionMode_SAMPLE),
		ygnmi.WithSampleInterval(fibSampleInterval),
	)
	awaitFreshSample := func(wait time.Duration) {
		start := time.Now()
		fresh := func(recv time.Time) bool { return recv.Sub(start) >= fibSampleInterval }
		if deviations.UseChassisAggregateUtilization(dut) {
			_, _ = gnmi.WatchAll(t, sampleOpts, gnmi.OC().Component("Chassis").Chassis().Utilization().ResourceAny().State(), wait, func(v *ygnmi.Value[*oc.Component_Chassis_Utilization_Resource]) bool {
				return fresh(v.RecvTimestamp)
			}).Await(t)
			return
		}
		_, _ = gnmi.WatchAll(t, sampleOpts, gnmi.OC().ComponentAny().IntegratedCircuit().Utilization().ResourceAny().State(), wait, func(v *ygnmi.Value[*oc.Component_IntegratedCircuit_Utilization_Resource]) bool {
			return fresh(v.RecvTimestamp)
		}).Await(t)
	}

	var lastMap map[string]*HardwareResourceUtilization
	deadline := time.Now().Add(timeout)
	for rem := time.Until(deadline); rem > 0; rem = time.Until(deadline) {
		awaitFreshSample(rem)
		m, ok := checkAll()
		lastMap = m
		if ok {
			return lastMap
		}
	}
	if len(lastMap) == 0 {
		lastMap = QueryHardwareFIBUtilization(t, dut, resourceName)
	}
	return lastMap
}
