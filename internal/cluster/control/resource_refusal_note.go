// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
)

var refusalNotes struct {
	sync.Mutex
	last  time.Time
	count int
}

// noteResourceRefusal logs, on the node applying the entry, why validation
// turned a resource mutation into an Invalid result: the entry index, the
// object key, the failing stage and the error. Node-local only; the
// committed result is unchanged and the success path never reaches it. At
// most five lines a minute, so replaying a long log after a restart stays
// quiet.
func noteResourceRefusal(index uint64, cmd state.Command, stage string, err error) {
	if cmd.Kind != state.Mutate || cmd.Delete || !strings.HasPrefix(cmd.Key, "network/") && !strings.HasPrefix(cmd.Key, "workload/") && !strings.HasPrefix(cmd.Key, "ingress/") {
		return
	}
	now := time.Now()
	refusalNotes.Lock()
	if now.Sub(refusalNotes.last) >= time.Minute {
		refusalNotes.last, refusalNotes.count = now, 0
	}
	refusalNotes.count++
	skip := refusalNotes.count > 5
	refusalNotes.Unlock()
	if skip {
		return
	}
	logsub.Infof(logsub.Engine, "entry %d: validation refused the write of %s at stage %q: %v", index, cmd.Key, stage, err)
}
