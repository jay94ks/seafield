// SPDX-License-Identifier: Apache-2.0

package app

import "github.com/jay94ks/seafield/internal/engine"

// engineEventHandlers lists every feature that reads the engine's event feed
// (purpose 32): restart decisions, network leases, the event bus, log fetch,
// upstream DNS results, memory and pressure measurements. A feature adds one engine.EventsHandler
// value written in its own files; the consumer owns the cursor, gaps and
// engine reboots. Each handler runs in its own lane (goroutine and queue),
// so a slow one holds up only itself; the handlers that mark and then wake
// the reconcile passes share engineWakeLane to keep their order. See
// devel/refactor/18-sfcd-structure.md 5.3.
// engineWakeLane is the lane of the handlers whose order matters: the
// engine-stopped mark first, then the wakes that read it.
const engineWakeLane = "wake"

func (r *Runtime) engineEventHandlers() []engine.EventsHandler {
	bus := newEngineBus(r.publishEngine, func() string {
		if e := r.Engine(); e != nil {
			return e.ObservedNodeID()
		}
		return ""
	})
	return []engine.EventsHandler{r.engineStoppedEvents(), r.restartEvents(), r.engineWaitEvents(), r.diagnosticEvents(), r.engineLogHandler(), r.upstreamDNSEvents(), r.identityEvents(), r.oomEvents(), bus.handler()}
}
