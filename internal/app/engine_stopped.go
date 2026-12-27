// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/moby/moby/api/types/events"
)

// Containers the engine stopped (Jay 2026-11-29 16:19 KST): a fixed
// standalone container that was running when the engine stopped starts
// again by its last state, whatever its restart policy; one that had stopped
// on its own stays stopped. Every container runs with engine restart policy
// "no", so sfcd decides.
//
// The engine says it (Seafield patch 0033): a die event carries
// seafield.stopped-by "shutdown" (a normal engine stop stopped it) or
// "restore" (it was already gone when the engine came back: the engine, its
// shim or the server died while it ran). A container that ended on its own
// while the engine watched has no such attribute. The die events stay in the
// numbered event feed, so sfcd sees them after its own restart too.
//
// The log is node-local (reports DB), never Raft.
const engineStoppedKey = "engine-events/stopped"

const maxEngineStopped = 1024

const engineStoppedAttr = "seafield.stopped-by"

type engineStoppedLog struct {
	Schema int
	Native []string // container IDs, oldest first
}

func (r *Runtime) loadEngineStoppedLocked() engineStoppedLog {
	if r.engineStopped != nil {
		return *r.engineStopped
	}
	log := engineStoppedLog{Schema: 1}
	if r.reports != nil {
		raw, err := r.reports.GetBounded(engineStoppedKey, 64*maxEngineStopped)
		if err == nil {
			if got, err := schema.Decode[engineStoppedLog](raw); err == nil {
				log = got
			}
		} else if !errors.Is(err, storage.ErrMissing) {
			logsub.Warnf(logsub.Engine, "engine-stopped containers: read: %v", err)
		}
	}
	r.engineStopped = &log
	return log
}

// engineStoppedEvents keeps the log from this node's own containers' events.
// It shares engineWakeLane with restartEvents and engineWaitEvents and is
// listed before them, so the pass that event wakes sees the mark.
func (r *Runtime) engineStoppedEvents() engine.EventsHandler {
	return engine.EventsHandler{
		Name: "engine-stopped",
		Lane: engineWakeLane,
		Wants: func(m events.Message) bool {
			return m.Type == events.ContainerEventType && r.owner != "" && m.Actor.Attributes["org.sfc.owner"] == r.owner && (m.Action == events.ActionDie || m.Action == events.ActionStart || m.Action == events.ActionDestroy)
		},
		Handle: func(_ context.Context, e engine.EventsRecord) error {
			r.noteEngineStopped(e.Event)
			return nil
		},
	}
}

// noteEngineStopped adds a container on a die the engine marked stopped-by,
// and drops it when it starts again or is removed: a restart keeps the
// container ID, and its next exit is judged on its own. A die without the
// mark does not drop it: a listed container has not started since, so such a
// die is the replay of the stop that listed it (sfcd engine-stop stops
// through the API, and its list is merged before the feed is read).
func (r *Runtime) noteEngineStopped(m events.Message) {
	id := m.Actor.ID
	if m.Type != events.ContainerEventType || id == "" || len(id) > 128 {
		return
	}
	by := m.Actor.Attributes[engineStoppedAttr]
	stopped := m.Action == events.ActionDie && (by == "shutdown" || by == "restore")
	r.engineStoppedMu.Lock()
	defer r.engineStoppedMu.Unlock()
	log := r.loadEngineStoppedLocked()
	listed := slices.Contains(log.Native, id)
	switch {
	case stopped && !listed:
		log.Native = append(slices.Clone(log.Native), id)
		log.Native = boundStopped(log.Native)
	case listed && (m.Action == events.ActionStart || m.Action == events.ActionDestroy):
		log.Native = slices.DeleteFunc(slices.Clone(log.Native), func(n string) bool { return n == id })
	default:
		return
	}
	if err := r.saveEngineStoppedLocked(log); err != nil {
		logsub.Warnf(logsub.Engine, "engine-stopped containers: write: %v", err)
	}
}

func (r *Runtime) saveEngineStoppedLocked(log engineStoppedLog) error {
	r.engineStopped = &log
	if r.reports == nil {
		return nil
	}
	raw, err := json.Marshal(log)
	if err != nil {
		return err
	}
	return r.reports.Write(map[string][]byte{engineStoppedKey: raw})
}

// takeEngineStopList adds the containers sfcd engine-stop stopped through
// the engine API to the list, then removes its file so the next engine-stop
// starts a new one. The file stays when the list could not be saved.
func (r *Runtime) takeEngineStopList() {
	if r.engineStopListDir == "" {
		return
	}
	ids, err := engine.TakeStoppedList(r.engineStopListDir)
	if err != nil {
		logsub.Warnf(logsub.Engine, "engine-stopped containers: engine-stop list: %v", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	r.engineStoppedMu.Lock()
	log := r.loadEngineStoppedLocked()
	native := slices.Clone(log.Native)
	for _, id := range ids {
		if !slices.Contains(native, id) {
			native = append(native, id)
		}
	}
	native = boundStopped(native)
	log.Native = native
	err = r.saveEngineStoppedLocked(log)
	r.engineStoppedMu.Unlock()
	if err == nil {
		err = engine.DropStoppedList(r.engineStopListDir)
	}
	if err != nil {
		logsub.Warnf(logsub.Engine, "engine-stopped containers: engine-stop list: %v", err)
		return
	}
	logsub.Infof(logsub.Engine, "engine-stopped containers: %d stopped by engine-stop", len(ids))
	r.waits.Notify(wait.Engine, "container")
}

// markEngineStopped lists container native as one the engine stopped: the
// pause (node_pause.go) hands back what it stopped this way.
func (r *Runtime) markEngineStopped(native string) {
	r.engineStoppedMu.Lock()
	defer r.engineStoppedMu.Unlock()
	log := r.loadEngineStoppedLocked()
	if slices.Contains(log.Native, native) {
		return
	}
	log.Native = append(slices.Clone(log.Native), native)
	log.Native = boundStopped(log.Native)
	if err := r.saveEngineStoppedLocked(log); err != nil {
		logsub.Warnf(logsub.Engine, "engine-stopped containers: write: %v", err)
	}
}

// boundStopped keeps the newest maxEngineStopped of the list.
func boundStopped(native []string) []string {
	over := len(native) - maxEngineStopped
	if over <= 0 {
		return native
	}
	logsub.Warnf(logsub.Engine, "engine-stopped containers: the list is full; %d oldest are dropped and will not be started again", over)
	return native[over:]
}

// stoppedByEngine reports whether the engine said it stopped container
// native, and it has not started since.
func (r *Runtime) stoppedByEngine(native string) bool {
	if native == "" {
		return false
	}
	r.engineStoppedMu.Lock()
	defer r.engineStoppedMu.Unlock()
	return slices.Contains(r.loadEngineStoppedLocked().Native, native)
}
