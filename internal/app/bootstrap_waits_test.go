// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The startup proof log names each kind of wait once, numbers dropped,
// with when it was first and last seen.
func TestStartupWaitsSummary(t *testing.T) {
	started := time.Now()
	var w startupWaits
	w.note(errors.New("FSM replay has not reached durable checkpoint: replay_ready=false checkpoint_position=10"))
	w.note(errors.New("FSM replay has not reached durable checkpoint: replay_ready=false checkpoint_position=11"))
	w.note(errors.New("leadership lost"))
	w.note(nil)
	got := w.summary(started)
	if strings.Count(got, "replay_ready=false") != 1 || !strings.Contains(got, "leadership lost") || strings.ContainsAny(got[:strings.Index(got, " from")], "0123456789") {
		t.Fatal(got)
	}
	if (&startupWaits{}).summary(started) == "" {
		t.Fatal("empty summary")
	}
}
