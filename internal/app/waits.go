// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/wait"
)

// waitHub is this process's one wake hub (devel/design/event-wait.md W10).
// It exists from construction, so loops and Until callers can subscribe
// before the engine starts; a wake before then is simply not sent.
func (r *Runtime) waitHub() *wait.Hub { return r.waits }

// waitStatus is one loop topic waits shows: a wait.Loop, or a wait.Record
// of a loop not moved onto Loop yet.
type waitStatus struct {
	name string
	src  interface {
		Status() ([]wait.StepStatus, []wait.Missed)
	}
}

// addWaitLoop lists a Loop for topic waits (W8).
func (r *Runtime) addWaitLoop(l *wait.Loop) { r.addWaitStatus(l.Name, l) }

// addWaitStatus lists any step status source under name.
func (r *Runtime) addWaitStatus(name string, src interface {
	Status() ([]wait.StepStatus, []wait.Missed)
}) {
	r.waitLoopsMu.Lock()
	r.waitLoops = append(r.waitLoops, waitStatus{name, src})
	r.waitLoopsMu.Unlock()
}

// wakeRaftObjects is the Wake key sent when the committed object tree
// changed.
const wakeRaftObjects = "raft-objects"

// wakeRaftConfiguration is the Wake key sent when the published Raft
// configuration changed or replay reached its durable checkpoint. Neither
// applies a command, so the object tree does not show them; the member loop
// publishes the configuration into the member book once both allow it.
const wakeRaftConfiguration = "raft-configuration"

// bookWakeLoop turns Raft applies into Books wakes (W-a). It reads only the
// root revisions of the book keys some subscriber names, from the local
// committed view; it never decodes a book.
func (r *Runtime) bookWakeLoop() {
	defer r.wg.Done()
	var objects state.ObjectsID
	type published struct {
		index uint64
		ready bool
	}
	var configuration published
	seen := false
	r.waits.FollowBooks(r.ctx, r.engine.Changes, func(keys []string) (map[string]any, bool) {
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
		defer cancel()
		view, err := r.engine.Read(ctx, false)
		if err != nil {
			return nil, false
		}
		// Any committed object write (not a receipt alone) is the
		// raft-objects wake of the module loop (module-event-loop.md E2).
		var config published
		config.index, config.ready = r.engine.PublishedConfigurationMark()
		if id := view.State.ObjectsID(); !seen || id != objects || config != configuration {
			if seen && id != objects {
				r.waits.Notify(wait.Wake, wakeRaftObjects)
			}
			if seen && config != configuration {
				r.waits.Notify(wait.Wake, wakeRaftConfiguration)
			}
			objects, configuration, seen = id, config, true
		}
		if len(keys) == 0 {
			return nil, true
		}
		out := make(map[string]any, len(keys))
		for _, k := range keys {
			if strings.HasSuffix(k, "/") {
				out[k] = view.State.ObjectsMark(k)
			} else {
				out[k] = view.State.Object(k).Revision
			}
		}
		return out, true
	})
}

// inspectWaits is topic waits: every subscription and every Loop step, with
// why it last ran and the changes safety passes found unasked (W7, W8).
func (r *Runtime) inspectWaits(node string) api.InspectWaits {
	out := api.InspectWaits{Schema: 1, Node: node}
	for _, s := range r.waits.Status() {
		out.Subs = append(out.Subs, api.InspectWaitSub{Name: s.Name, On: s.On, Wakes: s.Wakes, LastAt: unixMilli(s.LastAt), Pending: s.Pending})
	}
	r.waitLoopsMu.Lock()
	loops := append([]waitStatus(nil), r.waitLoops...)
	r.waitLoopsMu.Unlock()
	for _, l := range loops {
		steps, missed := l.src.Status()
		loop := api.InspectWaitLoop{Name: l.name}
		for _, s := range steps {
			loop.Steps = append(loop.Steps, api.InspectWaitStep{Name: s.Name, LastRun: unixMilli(s.LastRun), Why: s.Why, Took: s.Took, Runs: s.Runs, Next: unixMilli(s.Next), Error: s.Error, Failures: s.Failures, Skipped: s.Skipped})
		}
		for _, m := range missed {
			loop.Missed = append(loop.Missed, api.InspectWaitMissed{Step: m.Step, At: unixMilli(m.At)})
		}
		out.Loops = append(out.Loops, loop)
	}
	return out
}

func unixMilli(t time.Time) uint64 {
	if t.IsZero() {
		return 0
	}
	return uint64(t.UnixMilli())
}
