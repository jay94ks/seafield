// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/observability"
)

func TestAppWaitReasons(t *testing.T) {
	code := int64(137)
	server := "workload/task/shop/web/server"
	reports := []observability.Report{
		{Node: "n1", At: 1000, Host: &observability.Host{Unready: &observability.Unready{Causes: []observability.Cause{{Step: "managed", Code: observability.CodeDiskFull, Tenant: "shop", App: "web", Task: "shell"}}}}},
		{Node: "n1", At: 1000, Task: &observability.Task{Key: server, Generation: 1, Fact: containerops.TaskFact{State: "running"}}},
		{Node: "n1", At: 1000, Task: &observability.Task{Key: server, Generation: 2, ExitCode: &code, Fact: containerops.TaskFact{State: "exited", RestartCount: 5}}},
	}
	lines := []string{
		"workload/task/shop/web/shell on n1" + waitNotStarted,
		"the old containers stop after " + server + " on n1" + waitNotHealthy,
		"workload/task/shop/web/shell on n2" + waitNotStarted,
		"the old containers stop after workload/task/shop/web/shell on n1" + waitNotDone,
	}
	want := []string{
		"workload/task/shop/web/shell on n1 cannot start: no space left on device",
		"the old containers stop after " + server + " on n1: the new container exits right after start: code 137 (killed, usually out of memory), restarted 5 times",
		"workload/task/shop/web/shell on n2" + waitNotStarted,
		"the old containers stop after workload/task/shop/web/shell on n1: it cannot start: no space left on device",
	}
	if got := appWaitReasons(lines, reports, 1000, "shop", "web", nil); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestAppWaitReasonsSayWhatEndsAPausedOrDeadContainer(t *testing.T) {
	reports := []observability.Report{
		{Node: "n1", At: 1000, Host: &observability.Host{Unready: &observability.Unready{Causes: []observability.Cause{
			{Step: "managed", Code: observability.CodeContainerPaused, Tenant: "shop", App: "web", Task: "shell"},
			{Step: "managed", Code: observability.CodeContainerDead, Tenant: "shop", App: "web", Task: "worker"},
		}}}},
	}
	got := appWaitReasons([]string{
		"workload/task/shop/web/shell on n1" + waitNotStarted,
		"workload/task/shop/web/worker on n1" + waitNotStarted,
	}, reports, 1000, "shop", "web", nil)
	want := []string{
		"workload/task/shop/web/shell on n1 cannot start: the container is paused; resume it on the server",
		"workload/task/shop/web/worker on n1 cannot start: the container is dead (its removal failed); deploy again or take the app down",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestRestartWaitingSaysAVolumeCannotBeOpened(t *testing.T) {
	reports := []observability.Report{{Node: "n1", At: 1000, Host: &observability.Host{Unready: &observability.Unready{Causes: []observability.Cause{
		{Step: "managed", Code: observability.CodeVolumeUnavailable, Tenant: "shop", App: "web", Task: "shell"},
	}}}}}
	if got := restartWaiting(reports, 1000, "shop", "web", "workload/task/shop/web/shell"); got != volumeUnavailable {
		t.Fatal(got)
	}
	if got := restartWaiting(reports, 1000, "shop", "web", "workload/task/shop/web/other"); got != "" {
		t.Fatal(got)
	}
}
