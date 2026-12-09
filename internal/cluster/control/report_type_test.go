// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A report is dispatched by its Type alone (R18 S8): a value without a known
// Type is refused, never read as the key's fallback report.
func TestReportWithoutKnownTypeIsRefused(t *testing.T) {
	for _, value := range []string{`{}`, `{"Kind":"task-restart"}`, `{"Operation":"file"}`, `{"Type":"nope"}`, `not json`} {
		for _, table := range []map[string]reportHandler{appsReports, volumesReports} {
			cmd := state.Command{Kind: state.ModuleReport, Value: value}
			if _, code := reduceReport(table, Policy{}, state.State{}, cmd); code != state.Invalid {
				t.Fatal("reduced", value, code)
			}
			if err := admitReport(table, Policy{}, state.State{}, cmd); !errors.Is(err, ErrCatalog) {
				t.Fatal("admitted", value, err)
			}
		}
	}
}

// Each report's signature bytes carry its Type, so a signed report cannot be
// replayed as another type.
func TestReportSignatureBytesCarryType(t *testing.T) {
	for name, b := range map[string][]byte{
		"app-progress":       AppProgressBytes(AppProgress{}),
		"standalone-policy":  StandalonePolicyBytes(StandalonePolicyReport{}),
		"task-restart":       TaskRestartReportBytes(TaskRestartReport{}),
		"app-delivery":       AppDeliveryProgressBytes(AppDeliveryProgress{}),
		"route-retirement":   RouteRetirementReportBytes(RouteRetirementReport{}),
		"route-dispatch":     RouteDispatchReportBytes(RouteDispatchReport{}),
		"network-dns":        NetworkDNSProgressBytes(NetworkDNSProgress{}),
		"volume-file":        VolumeFileReportBytes(VolumeFileReport{}),
		"volume-move":        VolumeMoveReportBytes(VolumeMoveReport{}),
		"volume-create":      VolumeCreateReportBytes(VolumeCreateReport{}),
		"volume-images":      VolumeImagesReportBytes(VolumeImagesReport{}),
		"volume-restore":     VolumeRestoreReportBytes(VolumeRestoreReport{}),
		"volume-archive":     VolumeArchiveReportBytes(VolumeArchiveReport{}),
		"volume-archive-key": VolumeArchiveKeyReportBytes(VolumeArchiveKeyReport{}),
		"volume-backup":      VolumeBackupReportBytes(VolumeBackupReport{}),
	} {
		if !bytes.Contains(b, []byte(`"Type":"`+name+`"`)) {
			t.Fatal("signature bytes without Type", name)
		}
		if _, ok := appsReports[name]; !ok {
			if _, ok = volumesReports[name]; !ok {
				t.Fatal("no handler", name)
			}
		}
	}
}
