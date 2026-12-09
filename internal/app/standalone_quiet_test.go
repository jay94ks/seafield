// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// A standalone container whose connections did not change sends nothing,
// however old its stored ConnectionAt; a count change or a newer
// disconnect is reported.
func TestStandaloneConnectionsReportOnlyChanges(t *testing.T) {
	m := control.StandaloneMetadata{Connections: 1, ConnectionAt: 1, DisconnectedAt: 100}
	if standaloneConnectionsChanged(m, 1, 100) {
		t.Fatal("unchanged connections reported")
	}
	if standaloneConnectionsChanged(m, 1, 0) {
		t.Fatal("no local disconnect reported")
	}
	if !standaloneConnectionsChanged(m, 0, 100) || !standaloneConnectionsChanged(m, 2, 100) {
		t.Fatal("count change not reported")
	}
	if !standaloneConnectionsChanged(m, 1, 101) {
		t.Fatal("newer disconnect not reported")
	}
}
