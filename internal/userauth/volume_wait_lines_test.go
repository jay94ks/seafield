// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/observability"
)

func TestVolumeWaitLines(t *testing.T) {
	report := observability.Report{Node: "n1", At: 1000, Host: &observability.Host{VolumeWaits: []observability.VolumeWait{
		{Tenant: "mnn", App: "ex", Task: "web/0", Volume: "v4", Code: observability.VolumeRemoved},
		{Tenant: "mnn", App: "ex", Task: "web/0", Volume: "v5", Code: observability.VolumeBack},
		{Tenant: "other", App: "ex", Task: "web/0", Volume: "v6", Code: observability.VolumeBack},
	}}}
	got := volumeWaitLines([]observability.Report{report}, 1000, "mnn", "ex")
	if len(got) != 2 || !strings.Contains(got[0], "its disk is not there") || !strings.Contains(got[1], "sfcli app restart ex web") {
		t.Fatalf("lines = %q", got)
	}
}

// A server that does not answer makes NodeObservations wait; the app list
// shows the stored rows without it.
func TestFillVolumeWaitsUsesStoredReports(t *testing.T) {
	report := observability.Report{Node: "n1", At: uint64(time.Now().UnixMilli()), Host: &observability.Host{VolumeWaits: []observability.VolumeWait{
		{Tenant: "mnn", App: "ex", Task: "web", Volume: "v4", Code: observability.VolumeRemoved},
	}}}
	s := Service{
		NodeObservations: func(context.Context, cluster.View) ([]observability.Report, []string, error) {
			t.Fatal("the app list waited for every server")
			return nil, nil, nil
		},
		StoredObservations: func(context.Context, cluster.View) ([]observability.Report, error) {
			return []observability.Report{report}, nil
		},
	}
	items := []control.AppView{{App: "ex"}}
	s.fillVolumeWaits(context.Background(), cluster.View{}, "mnn", items)
	if len(items[0].VolumeWaits) != 1 {
		t.Fatalf("lines = %q", items[0].VolumeWaits)
	}
}
