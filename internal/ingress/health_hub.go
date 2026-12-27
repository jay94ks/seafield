// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"strconv"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Health checks are triggered, not periodic (Jay 2026-12-01 18:12–18:19
// KST): a backend is checked once when it appears; afterwards only a
// request that cannot reach it takes it down (503 while nothing else can
// serve) and schedules a recheck one wait later; a first check that
// fails does the same. Healthy then, it serves
// again; still down, it is not checked until a request comes, and that
// request schedules the next recheck, or, with no request, one check
// five waits later. A target this node has not yet seen healthy is
// starting (a task coming up, or the mesh to it after this sfcd
// started): for one wait after its first check, a failed check or
// request retries at the check interval instead of holding it down a
// whole wait. A target (address, port, path) is
// checked once per node however many instances and services name it, with
// the shortest wait among them.

// healthRecheck is the default wait (3 minutes, tree.RecheckDefault). 0 keeps the periodic
// checks package tests that predate the rule expect: every interval,
// shared per target all the same.
var healthRecheck = tree.RecheckDefault * time.Second

// lateRecheck: a target whose recheck failed and that no request asks
// for is checked once after this many waits.
const lateRecheck = 5

// recheckOf is a Spec's recheck wait: the shortest Recheck of the tree
// slots that send to it, the default for a slot with none (Jay 2026-12-01
// 18:17 KST: set per slot; several slots, the shortest).
func (m *Manager) recheckOf(s Spec) time.Duration {
	if healthRecheck <= 0 {
		return healthRecheck
	}
	rt := m.tree.Load()
	if rt == nil || rt.appOf == nil {
		return healthRecheck
	}
	wait := time.Duration(0)
	for _, slot := range rt.view.Tree().Slots {
		for _, e := range slot.Entries {
			tenant, app, ok := rt.appOf(e.Target)
			if !ok || tenant != s.Tenant || app != s.App {
				continue
			}
			w := healthRecheck
			if slot.Recheck != 0 {
				w = time.Duration(slot.Recheck) * time.Second
			}
			if wait == 0 || w < wait {
				wait = w
			}
		}
	}
	if wait == 0 {
		return healthRecheck
	}
	return wait
}

// healthResult is one check's (or failed request's) verdict.
type healthResult struct {
	healthy bool
	at      time.Time
	seq     uint64
}

type healthTarget struct {
	inflight bool
	result   healthResult
	probed   bool
	// startUntil ends the first check's retries (a task still starting)
	// unless the target was seen healthy first; recheckAt is a scheduled
	// recheck; awaitSince waits for a request.
	startUntil, recheckAt, awaitSince time.Time
	seenHealthy                       bool
	users                             map[*instance]healthUse
}

type healthUse struct {
	wait     time.Duration
	interval time.Duration
	seen     time.Time
}

// healthHub is the node's shared check state, one row per target.
type healthHub struct {
	mu      sync.Mutex
	seq     uint64
	targets map[string]*healthTarget
	// settle is, per server node, until when its path is settling: the path
	// to it just opened or changed (this node or that one restarted), so a
	// request that cannot reach a target there says little about the target.
	settle map[string]time.Time
}

// unsettle marks node's path as settling until `until`. A node is a small,
// bounded set; the entries that ran out are dropped here.
func (h *healthHub) unsettle(node string, now, until time.Time) {
	if node == "" || !until.After(now) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for n, u := range h.settle {
		if !now.Before(u) {
			delete(h.settle, n)
		}
	}
	if h.settle == nil {
		h.settle = map[string]time.Time{}
	}
	h.settle[node] = until
}

func healthTargetKey(b BackendSpec) string {
	u := backendURL(b)
	key := u.Scheme + "://" + u.Host + b.HealthPath
	if b.TLS != nil {
		key += "\x00" + b.TLS.ServerName
	}
	return key
}

// shortest is the wait and interval this target is checked by: the
// shortest among the instances that named it in the last minute.
func (t *healthTarget) shortest(now time.Time) (wait, interval time.Duration) {
	for user, use := range t.users {
		if now.Sub(use.seen) > time.Minute {
			delete(t.users, user)
			continue
		}
		if wait == 0 || use.wait < wait {
			wait = use.wait
		}
		if interval == 0 || use.interval < interval {
			interval = use.interval
		}
	}
	return wait, interval
}

// round is one instance's look at a target: the newest result (to record
// if newer than what it has) and whether it is to check the target now.
func (h *healthHub) round(key string, user *instance, wait, interval time.Duration, lastRequest, now time.Time) (healthResult, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.targets == nil {
		h.targets = map[string]*healthTarget{}
	}
	t := h.targets[key]
	if t == nil {
		t = &healthTarget{users: map[*instance]healthUse{}}
		h.targets[key] = t
	}
	t.users[user] = healthUse{wait: wait, interval: interval, seen: now}
	wait, interval = t.shortest(now)
	if t.inflight {
		return t.result, false
	}
	if !t.probed {
		if t.startUntil.IsZero() && wait > 0 {
			t.startUntil = now.Add(wait)
		}
		return h.claim(t), true
	}
	if wait <= 0 {
		// Periodic (package tests).
		if now.Sub(t.result.at) >= interval {
			return h.claim(t), true
		}
		return t.result, false
	}
	if t.result.healthy {
		return t.result, false
	}
	if !t.awaitSince.IsZero() {
		switch {
		case lastRequest.After(t.awaitSince):
			t.awaitSince, t.recheckAt = time.Time{}, lastRequest.Add(wait)
		case !now.Before(t.awaitSince.Add(lateRecheck * wait)):
			// No request came: one check five waits after the failed one,
			// so a target is not held down for long on no evidence (Jay
			// 2026-12-01 18:23 KST).
			t.awaitSince, t.recheckAt = time.Time{}, now
		}
	}
	if !t.recheckAt.IsZero() && !now.Before(t.recheckAt) {
		return h.claim(t), true
	}
	return t.result, false
}

func (h *healthHub) claim(t *healthTarget) healthResult {
	t.inflight = true
	return t.result
}

// starting reports the retry a failed check or request of a starting
// target takes: the check interval (at least a second), never past the
// wait.
func (t *healthTarget) starting(now time.Time, wait, interval time.Duration) (time.Duration, bool) {
	if t.seenHealthy || wait <= 0 || !now.Before(t.startUntil) {
		return 0, false
	}
	return min(max(interval, time.Second), wait), true
}

// done records a check's verdict.
func (h *healthHub) done(key string, healthy bool, now time.Time) healthResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil {
		return healthResult{}
	}
	h.seq++
	t.inflight, t.probed = false, true
	t.result = healthResult{healthy: healthy, at: now, seq: h.seq}
	wait, interval := t.shortest(now)
	if healthy {
		t.seenHealthy = true
	}
	retry, starting := t.starting(now, wait, interval)
	switch {
	case healthy || wait <= 0:
		t.recheckAt, t.awaitSince = time.Time{}, time.Time{}
	case starting:
		t.recheckAt, t.awaitSince = now.Add(retry), time.Time{}
	case !t.recheckAt.IsZero():
		// The recheck failed: wait for a request.
		t.recheckAt, t.awaitSince = time.Time{}, now
	default:
		// The first check failed: like a failed request.
		t.recheckAt = now.Add(wait)
	}
	return t.result
}

// down records a request that could not reach the target: down now, and
// its recheck one wait later. A request that failed while the path to the
// target's node was still settling (it opened or changed within the last
// wait) does not take the target down for a whole wait: the target is
// starting once more, so it is retried at the check interval until the
// path has settled. The second result says so.
func (h *healthHub) down(key string, node string, now time.Time) (healthResult, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil {
		return healthResult{}, false
	}
	settling := false
	if until, ok := h.settle[node]; ok && now.Before(until) {
		settling = true
		t.seenHealthy = false
		if until.After(t.startUntil) {
			t.startUntil = until
		}
	}
	wait, interval := t.shortest(now)
	h.seq++
	t.probed = true
	t.result = healthResult{healthy: false, at: now, seq: h.seq}
	t.awaitSince = time.Time{}
	if retry, starting := t.starting(now, wait, interval); starting {
		t.recheckAt = now.Add(retry)
	} else if wait > 0 {
		t.recheckAt = now.Add(wait)
	}
	return t.result, settling && t.recheckAt.Before(now.Add(wait))
}

// stale drops a healthy verdict that predates the target's owner coming back:
// the next round checks the target again, as for a target never checked, and a
// failed check retries at the interval while the owner is starting. A check in
// flight is left to finish.
func (h *healthHub) stale(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil || t.inflight || !t.result.healthy {
		return
	}
	t.probed, t.seenHealthy, t.startUntil = false, false, time.Time{}
}

// forget drops what an instance named once it stops.
func (h *healthHub) forget(user *instance) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, t := range h.targets {
		delete(t.users, user)
		if len(t.users) == 0 && !t.inflight {
			delete(h.targets, key)
		}
	}
}

func backendKey(service string, b BackendSpec) string {
	return service + "\x00" + b.ID + "\x00" + strconv.FormatUint(b.Generation, 10)
}

// latest is the target's newest verdict, when it has been probed.
func (h *healthHub) latest(key string) (healthResult, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil || !t.probed {
		return healthResult{}, false
	}
	return t.result, true
}

// checkNow cancels a target's schedule and has it checked at the next
// round (Jay 2026-12-01 18:21–18:23 KST: the button or command). A failed
// check then counts as a failed recheck, unless restart: the target's
// server came back (its path opened again), so it is starting once more
// and a failed check retries at the interval for one wait (Jay
// 2026-12-03 15:38 KST), its task likely not up yet.
func (h *healthHub) checkNow(key string, now time.Time, restart bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil || t.result.healthy {
		return false
	}
	if restart {
		if wait, _ := t.shortest(now); wait > 0 {
			t.seenHealthy, t.startUntil = false, now.Add(wait)
		}
	}
	t.awaitSince, t.recheckAt = time.Time{}, now
	return true
}

// restarting counts a target as starting for one wait from now: a failure
// within it retries at the check interval.
func (h *healthHub) restarting(key string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil {
		return
	}
	if wait, _ := t.shortest(now); wait > 0 {
		t.seenHealthy, t.startUntil = false, now.Add(wait)
	}
}

// state is a target's schedule for reads: when it was last found down,
// its recheck (zero while it waits for a request) and the late recheck
// it falls back to.
func (h *healthHub) state(key string) (at, recheck, late time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.targets[key]
	if t == nil {
		return
	}
	at, recheck = t.result.at, t.recheckAt
	if !t.awaitSince.IsZero() {
		wait, _ := t.shortest(time.Now())
		late = t.awaitSince.Add(lateRecheck * wait)
	}
	return
}
