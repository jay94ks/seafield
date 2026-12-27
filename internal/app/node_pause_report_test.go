// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/observability"
)

func TestPauseProgressInTheHostReport(t *testing.T) {
	status := control.PauseStatus{Revision: 2, Stopped: 1, Total: 3}
	if pauseProgress(false, status) != nil || pauseProgress(true, control.PauseStatus{}) != nil {
		t.Fatal("reported without the feature or without a pause")
	}
	r := &Runtime{}
	now := time.Unix(1000, 0)
	due := func(s control.PauseStatus) bool {
		return r.observationEventDue("host", observability.Report{Host: &observability.Host{Pause: pauseProgress(true, s)}}, now)
	}
	if !due(status) || due(status) {
		t.Fatal("an unchanged count gave a second notice")
	}
	status.Stopped = 2
	if !due(status) {
		t.Fatal("a changed count gave no notice")
	}
}
