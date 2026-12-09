// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Node reports on one key (AppsKey, VolumesKey) are told apart by their Type
// (R18 S8), never by which other fields they carry. The leader stamps Type
// when it makes the command from a node's report, and each report's
// signature bytes include it, so a report cannot be read as another type.
// A value without a known Type is refused.

// reportTypeOf is the Type of a report value, or "" when there is none.
func reportTypeOf(raw []byte) string {
	var head struct{ Type string }
	if json.Unmarshal(raw, &head) != nil {
		return ""
	}
	return head.Type
}

// reportHandler reduces and admits one report type on its key.
type reportHandler struct {
	reduce reducer
	admit  func(Policy, state.State, state.Command) error
}

// handle is the handler of one report type: its reducer and its validator,
// which admission runs alone.
func handle[R any](reduce reducer, validate func(Policy, state.State, state.Command) (R, error)) reportHandler {
	return reportHandler{reduce: reduce, admit: func(p Policy, s state.State, cmd state.Command) error {
		_, err := validate(p, s, cmd)
		return err
	}}
}

var appsReports = map[string]reportHandler{
	AppProgress{}.reportType():            handle(Policy.reduceAppProgress, Policy.appProgress),
	StandalonePolicyReport{}.reportType(): handle(Policy.reduceStandalonePolicy, Policy.standalonePolicyReport),
	AppTaskPolicyReport{}.reportType():    handle(Policy.reduceAppTaskPolicy, Policy.appTaskPolicyReport),
	TaskRestartReport{}.reportType():      handle(Policy.reduceTaskRestart, Policy.taskRestartReport),
	AppDeliveryProgress{}.reportType():    handle(Policy.reduceAppDelivery, Policy.appDeliveryProgress),
	RouteRetirementReport{}.reportType():  handle(Policy.reduceRouteRetirement, Policy.routeRetirementReport),
	RouteDispatchReport{}.reportType():    handle(Policy.reduceRouteDispatch, Policy.routeDispatchReport),
	NetworkDNSProgress{}.reportType():     handle(Policy.reduceNetworkDNSProgress, Policy.networkDNSProgress),
}

var volumesReports = map[string]reportHandler{
	VolumeFileReport{}.reportType():        handle(Policy.reduceVolumeFileReport, Policy.volumeFileReport),
	VolumeMoveReport{}.reportType():        handle(Policy.reduceVolumeMoveReport, Policy.volumeMoveReport),
	VolumeCreateReport{}.reportType():      handle(Policy.reduceVolumeCreateReport, Policy.volumeCreateReport),
	VolumeImagesReport{}.reportType():      handle(Policy.reduceVolumeImagesReport, Policy.volumeImagesReport),
	VolumeDeleteReport{}.reportType():      handle(Policy.reduceVolumeDeleteReport, Policy.volumeDeleteReport),
	VolumeRemoteFenceReport{}.reportType(): handle(Policy.reduceVolumeRemoteFenceReport, Policy.volumeRemoteFenceReport),
	VolumeRestoreReport{}.reportType():     handle(Policy.reduceRestoreReport, Policy.restoreReport),
	VolumeArchiveReport{}.reportType():     handle(Policy.reduceArchiveReport, Policy.archiveReport),
	VolumeArchiveKeyReport{}.reportType():  handle(Policy.reduceArchiveKeyReport, Policy.archiveKeyReport),
	VolumeBackupReport{}.reportType():      handle(Policy.reduceBackupReport, Policy.backupReport),
}

func reduceReport(table map[string]reportHandler, p Policy, s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	h, ok := table[reportTypeOf([]byte(cmd.Value))]
	if !ok {
		return nil, state.Invalid
	}
	return h.reduce(p, s, cmd)
}

func admitReport(table map[string]reportHandler, p Policy, s state.State, cmd state.Command) error {
	h, ok := table[reportTypeOf([]byte(cmd.Value))]
	if !ok {
		return ErrCatalog
	}
	return h.admit(p, s, cmd)
}
