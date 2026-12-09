// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/moby/moby/api/types/events"
)

// restartEvents is the engine event handler for restarts (R18 E5): every
// container runs with restart policy "no", so a container of this node that
// stops (die, OOM kill) wakes a reconciliation pass at once, and that pass
// decides whether to start it again (Task, standalone and cluster app rules
// stay where they are). A new engine boot or a gap wakes one pass too, which
// finds containers that stopped while no events arrived.
func (r *Runtime) restartEvents() engine.EventsHandler {
	return engine.EventsHandler{
		Name:  "restart",
		Lane:  engineWakeLane,
		Wants: r.ownStoppedContainer,
		Handle: func(context.Context, engine.EventsRecord) error {
			r.wakeModules()
			return nil
		},
		Rescan: func(context.Context) error {
			r.wakeModules()
			return nil
		},
	}
}

func (r *Runtime) ownStoppedContainer(m events.Message) bool {
	if m.Type != events.ContainerEventType || r.owner == "" || m.Actor.Attributes["org.sfc.owner"] != r.owner {
		return false
	}
	switch m.Action {
	case events.ActionDie, events.ActionOOM:
		return true
	case "seafield.memory":
		return strings.Contains(","+m.Actor.Attributes["changed"]+",", ",oom_kill,")
	}
	return false
}

// engineWaitEvents turns this node's container events into Engine wakes
// (module-event-loop.md E2): a start, stop, death, OOM or health change of
// an own container wakes the steps that name wait.Engine. So does a network
// connect or disconnect of an own container: since engine patch 0037 (EN4)
// those carry the container's org.sfc labels, so they are told apart from
// the user's own containers without an inspect. A new engine boot or a gap
// wakes them all.
//
// The wake key names the app the container belongs to when its labels say
// ("app:TENANT/APP", "cluster-app:NAME"), else the event kind, so a step
// can tell from wait.Why which apps an engine wake concerns (E3).
func (r *Runtime) engineWaitEvents() engine.EventsHandler {
	return engine.EventsHandler{
		Name: "waits",
		Lane: engineWakeLane,
		Wants: func(m events.Message) bool {
			return r.owner != "" && m.Actor.Attributes["org.sfc.owner"] == r.owner && engineWakeKind(m) != ""
		},
		Handle: func(_ context.Context, rec engine.EventsRecord) error {
			r.waits.Notify(wait.Engine, engineWakeKey(rec.Event))
			return nil
		},
		Rescan: func(context.Context) error {
			r.waits.Notify(wait.Engine)
			return nil
		},
	}
}

// engineWakeKind is "container" for a container event that changes what
// runs, "network" for a network connect or disconnect, else "".
func engineWakeKind(m events.Message) string {
	switch {
	case engineContainerReason(m) != "":
		return "container"
	case m.Type == events.NetworkEventType && (m.Action == events.ActionConnect || m.Action == events.ActionDisconnect):
		return "network"
	}
	return ""
}

// engineWakeKey is the Engine wake key of an own event: the app its
// container belongs to, or its kind when the labels name none.
func engineWakeKey(m events.Message) string {
	if src, ok := dnsSource(m.Actor.Attributes); ok {
		if src.Tenant == "" {
			return "cluster-app:" + src.App
		}
		return "app:" + src.Tenant + "/" + src.App
	}
	return engineWakeKind(m)
}
