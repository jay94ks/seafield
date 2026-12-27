// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"errors"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// A realtime connection (an event stream or an upgraded connection) stays open
// for as long as the client likes. Once its response shows what it is, it
// leaves the request slot, the backend's capacity and the connection limit, so
// it never keeps an ordinary request out, and takes a realtime slot instead.
// Those are bounded per node by memory, and per ingress and per route by the
// same numbers as requests, so one app cannot take the node's.

var errRealtimeFull = errors.New("ingress: no free realtime connection slot")

// maxRealtime is how many realtime connections the node holds at once.
func (m *Manager) maxRealtime() int64 {
	mib := m.nodeLimits().RealtimeMemoryMiB
	if mib == 0 {
		mib = DefaultRealtimeMemoryMiB
	}
	return int64(mib) * 1024 / realtimeConnectionKiB
}

// spoolConn is the disk share of one new realtime connection.
func (i *instance) spoolConn() *spoolConn {
	limits := i.manager.nodeLimits()
	node, conn := int64(limits.RealtimeDiskMiB), int64(limits.RealtimeConnectionDiskKiB)
	if node == 0 {
		node = DefaultRealtimeDiskMiB
	}
	if conn == 0 {
		conn = DefaultRealtimeConnectionDiskKiB
	}
	return newSpoolConn(i.manager.spool, i.key, conn<<10, node<<20)
}

// enterRealtime moves the request that holds pin from its request slot to a
// realtime slot. routeLimit is 0 on a route without limits. The request keeps
// its slot when no realtime slot is free.
func (i *instance) enterRealtime(counter string, routeLimit int, pin BackendLease) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	full := ""
	switch {
	case routeLimit > 0 && i.routeRealtime[counter] >= routeLimit:
		full = "the route's limit"
	case i.realtime >= i.manager.maxRequests(i.record.Spec):
		full = "the ingress's limit"
	case i.manager.realtime.Add(1) > i.manager.maxRealtime():
		i.manager.realtime.Add(-1)
		full = "the node's realtime memory"
	}
	if full != "" {
		i.realtimeFull = true
		logsub.WaitEnter(logsub.Ingress, "ingress-realtime-full/"+i.key, "ingress %s refuses long-lived connections: %s is reached", i.key, full)
		return errRealtimeFull
	}
	i.detachPin(pin)
	if i.routeRealtime == nil {
		i.routeRealtime = map[string]int{}
	}
	i.routeRealtime[counter]++
	i.realtime++
	if i.routeRequests[counter]--; i.routeRequests[counter] <= 0 {
		delete(i.routeRequests, counter)
	}
	if i.realtimeFull {
		i.realtimeFull = false
		logsub.WaitExit(logsub.Ingress, "ingress-realtime-full/"+i.key, "ingress %s accepts long-lived connections again", i.key)
	}
	i.queue.freed()
	return nil
}

// leaveRealtime gives the realtime slot back. Caller holds i.mu.
func (i *instance) leaveRealtime(counter string) {
	if i.routeRealtime[counter]--; i.routeRealtime[counter] <= 0 {
		delete(i.routeRealtime, counter)
	}
	i.realtime--
	i.manager.realtime.Add(-1)
}

// realtimeLeave is how long a realtime connection stays on a backend that is
// leaving before the gateway ends it. The connections end spread over another
// half of it, so their clients do not all connect again at once.
const realtimeLeave = 10 * time.Second

const realtimeLeaveParts = 10

// realtimeStop and realtimeStopSpread bound how long a realtime connection
// stays on a backend that drains with no other one serving: new requests are
// refused from that moment, so the connection only makes the outage longer.
const (
	realtimeStop       = 500 * time.Millisecond
	realtimeStopSpread = 2 * time.Second
)

// pinnedTo is a backend generation of a service.
type pinnedTo struct {
	service, backend string
	generation       uint64
}

// leaveLongest and stopLongest are how long an ordinary request may stay on a
// leaving backend: leaveLongest while another one serves, stopLongest when the
// backend is stopped with nothing to take over. A route's own limit still ends
// a request earlier.
const (
	leaveLongest = 5 * time.Minute
	stopLongest  = 30 * time.Second
)

var errLeaveLimit = errors.New("ingress: the backend is leaving and the request passed its limit")

// endLeaving ends the requests whose backend is leaving, so that it drains.
//
// A realtime connection has no end of its own. A backend that drains while its
// service has another one that serves, and every backend of an ingress that
// drains, keeps them for realtimeLeave, so the client that connects again
// reaches a backend that takes over. A backend that drains with no other one
// serving is being stopped and loses them after realtimeStop.
//
// An ordinary request may finish for leaveLongest, or for stopLongest once its
// backend is being stopped. A service that left the list and every backend of
// an ingress that drains give leaveLongest. Caller holds i.mu.
func (i *instance) endLeaving(now time.Time) {
	// Requests held for a restarting node end at once when their address is
	// turned off (restart_hold.go).
	i.restart.dropStopped()
	ended := map[pinnedTo]int{}
	// open counts the ordinary requests still on each leaving backend, and
	// over is the limit a backend's first request passed just now.
	open, over := map[pinnedTo]int{}, map[pinnedTo]time.Duration{}
	wait := i.manager.realtimeLeaveWait()
	long, short := i.manager.leaveLimits()
	halted := 0
	for id, flow := range i.flows {
		turned := routeStays
		if flow.turned != nil {
			turned = flow.turned()
		}
		// An address that stops serving its app ends every request on it
		// within seconds.
		if turned == routeStopped {
			if flow.halted.IsZero() {
				flow.halted = now
			} else if now.Sub(flow.halted) >= realtimeStop+realtimeStopSpread*time.Duration(id%realtimeLeaveParts)/realtimeLeaveParts {
				if flow.realtime || flow.cut == nil {
					flow.cancel()
				} else {
					flow.cut()
				}
				flow.turned, flow.cut = nil, nil
				halted++
			}
			i.flows[id] = flow
			continue
		}
		if !flow.halted.IsZero() && flow.turned != nil {
			flow.halted = time.Time{}
			i.flows[id] = flow
		}
		leaving, stopping := i.backendLeaving(flow.at, now)
		// An entry that another one takes over from drains like a backend.
		if turned == routeMoved && !leaving {
			leaving = true
		}
		if !leaving {
			if !flow.leaving.IsZero() {
				flow.leaving, flow.stopping = time.Time{}, time.Time{}
				i.flows[id] = flow
			}
			continue
		}
		if flow.leaving.IsZero() {
			flow.leaving = now
			i.flows[id] = flow
		}
		part := time.Duration(id % realtimeLeaveParts)
		if !flow.realtime {
			if _, dropped := i.record.Leaving[flow.at.service]; dropped || i.record.Spec.Lifecycle.Drain {
				stopping = false
			}
			if !stopping {
				flow.stopping = time.Time{}
			} else if flow.stopping.IsZero() {
				flow.stopping = now
			}
			i.flows[id] = flow
			open[flow.at]++
			// The cuts are spread over another tenth of the limit.
			limit := time.Duration(0)
			if now.Sub(flow.leaving) >= long+long*part/(10*realtimeLeaveParts) {
				limit = long
			}
			if stopping && now.Sub(flow.stopping) >= short+short*part/(10*realtimeLeaveParts) {
				limit = short
			}
			if limit != 0 && flow.cut != nil {
				flow.cut()
				flow.cut = nil
				i.flows[id] = flow
				over[flow.at] = limit
			}
			continue
		}
		from, spread := wait, wait/2
		if stopping {
			from, spread = min(wait, realtimeStop), min(wait/2, realtimeStopSpread)
		}
		if now.Sub(flow.leaving) < from+spread*part/realtimeLeaveParts {
			continue
		}
		flow.cancel()
		// Ended once; the request takes itself off the list.
		flow.leaving = now
		i.flows[id] = flow
		ended[flow.at]++
	}
	if halted != 0 {
		logsub.Infof(logsub.Ingress, "ingress %s ended %d request(s): their address was turned off", i.key, halted)
	}
	for at, n := range ended {
		logsub.Infof(logsub.Ingress, "ingress %s ended %d realtime connection(s) on backend %s generation %d: it is leaving", i.key, n, at.backend, at.generation)
	}
	for at := range i.cutNoted {
		if open[at] == 0 {
			delete(i.cutNoted, at)
		}
	}
	for at, limit := range over {
		if i.cutNoted[at] {
			continue
		}
		if i.cutNoted == nil {
			i.cutNoted = map[pinnedTo]bool{}
		}
		i.cutNoted[at] = true
		logsub.Infof(logsub.Ingress, "ingress %s cuts %d request(s) on backend %s generation %d: it is leaving and they passed %s", i.key, open[at], at.backend, at.generation, limit)
	}
}

func (m *Manager) leaveLimits() (long, short time.Duration) {
	long, short = leaveLongest, stopLongest
	if m.leaveLongest > 0 {
		long = m.leaveLongest
	}
	if m.stopLongest > 0 {
		short = m.stopLongest
	}
	return long, short
}

// backendLeaving reports whether the backend's requests are to end, and
// whether that is because it is being stopped with nothing to take
// over.
func (i *instance) backendLeaving(at pinnedTo, now time.Time) (leaving, stopping bool) {
	for _, b := range i.record.Balances[at.service].Backends {
		if b.Spec.ID == at.backend && b.Spec.Generation == at.generation && b.Spec.Draining {
			return true, !i.serviceUpLocked(at.service, uint64(now.UnixMilli()))
		}
	}
	return i.record.Spec.Lifecycle.Drain, false
}

// leavingNoteAfter is how long a draining backend may still have requests
// before the log says which.
const leavingNoteAfter = 30 * time.Second

type leavingNote struct {
	since  time.Time
	logged bool
}

// noteLeaving logs once, for each draining backend that still has requests
// after leavingNoteAfter, how many there are and the oldest one, and once more
// when they are gone. Caller holds i.mu.
func (i *instance) noteLeaving(now time.Time) {
	busy := map[pinnedTo]int{}
	for service, j := range i.record.Balances {
		for _, b := range j.Backends {
			if b.Spec.Draining && len(b.Pins.Active) != 0 {
				busy[pinnedTo{service, b.Spec.ID, b.Spec.Generation}] = len(b.Pins.Active)
			}
		}
	}
	for at, note := range i.leaving {
		if busy[at] == 0 {
			if note.logged {
				logsub.Infof(logsub.Ingress, "ingress %s: draining backend %s generation %d has no requests left after %s", i.key, at.backend, at.generation, now.Sub(note.since).Round(time.Second))
			}
			delete(i.leaving, at)
		}
	}
	for at, pins := range busy {
		note := i.leaving[at]
		if note == nil {
			if i.leaving == nil {
				i.leaving = map[pinnedTo]*leavingNote{}
			}
			note = &leavingNote{since: now}
			i.leaving[at] = note
		}
		if note.logged || now.Sub(note.since) < leavingNoteAfter {
			continue
		}
		note.logged = true
		var oldest activeFlow
		open := 0
		for _, flow := range i.flows {
			if flow.at != at {
				continue
			}
			if open++; open == 1 || flow.started.Before(oldest.started) {
				oldest = flow
			}
		}
		detail := "none of them is running here"
		if open != 0 {
			kind := "ordinary"
			if oldest.realtime {
				kind = "realtime"
			}
			detail = fmt.Sprintf("%d running, the oldest on route %s for %s (%s)", open, oldest.target.Route.ID, now.Sub(oldest.started).Round(time.Second), kind)
		}
		logsub.Infof(logsub.Ingress, "ingress %s: draining backend %s generation %d still has %d request(s): %s", i.key, at.backend, at.generation, pins, detail)
	}
}

func (m *Manager) realtimeLeaveWait() time.Duration {
	if m.realtimeLeave > 0 {
		return m.realtimeLeave
	}
	return realtimeLeave
}

// detachPin frees pin's share of the backend's capacity. Caller holds i.mu.
// It works on its own goroutine: copying the record grows a stack, and the
// request's goroutine would keep that for as long as the connection stays open.
func (i *instance) detachPin(pin BackendLease) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		candidate := i.copyRecord()
		for service, journal := range candidate.Balances {
			balancer, err := RestoreBalancer(journal)
			if err == nil && balancer.Detach(pin) == nil {
				candidate.Balances[service] = balancer.Checkpoint()
				i.keepLeases(candidate)
				return
			}
		}
	}()
	<-done
}
