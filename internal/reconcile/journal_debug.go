// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"errors"

	"github.com/jay94ks/seafield/internal/logsub"
)

// LogAs makes Step write a debug line of sub for every step when node.yaml
// diagnostics.debug names sub. The line carries the key, generations and
// the pending operation, never a Spec, checkpoint or error text.
func (j *Journal) LogAs(sub logsub.Sub) { j.sub.Store(sub) }

func (j *Journal) logSub() logsub.Sub {
	sub, _ := j.sub.Load().(logsub.Sub)
	return sub
}

func pendingText(r Record) string {
	p := r.State.Pending
	if p == nil {
		return "none"
	}
	return kindNames[p.Kind] + "/" + phaseNames[p.Phase]
}

func (j *Journal) debugStep(sub logsub.Sub, key string, before Record, err error) {
	after, _ := j.Read(key)
	logsub.Debugf(sub, "journal step: key=%s desired=%d applied=%d pending=%s->%s result=%s",
		key, after.State.Desired.Generation, after.State.Applied.Generation, pendingText(before), pendingText(after), stepResult(err))
}

func stepResult(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ErrJournalUncertain):
		return "uncertain"
	case errors.Is(err, ErrOperation):
		return "operation"
	default:
		return "failed"
	}
}
