// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
	"slices"
	"time"
)

// Samples cannot indefinitely outrank expiration/restart. For periodic samples,
// the oldest accepted observation goes first, rather than the same sorted name.
// The report reducer still determines whether the selected action is allowed.
func sortStandalonePolicyWork(work []control.StandaloneWork, now int64) {
	priority := func(w control.StandaloneWork) int {
		m := w.Metadata
		if m.Lifetime == "temp" && (now >= m.ExpiresAt || w.Exited || m.Connections == 0 && m.DisconnectedAt > 0 && now-m.DisconnectedAt >= m.GraceSeconds) || m.Lifetime == "fixed" && m.Desired == "running" && w.Exited && w.Target != nil && (m.Restart == "always" || m.Restart == "on-failure" && w.ExitCode != 0) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(work, func(a, b control.StandaloneWork) int {
		if p := cmp.Compare(priority(a), priority(b)); p != 0 {
			return p
		}
		return cmp.Compare(a.Metadata.ConnectionAt, b.Metadata.ConnectionAt)
	})
}

func (r *Runtime) standaloneConnection(task string, delta int) {
	r.standaloneMu.Lock()
	defer r.standaloneMu.Unlock()
	if r.standaloneConnections == nil {
		r.standaloneConnections = map[string]int{}
	}
	n := r.standaloneConnections[task] + delta
	if r.standaloneDisconnected == nil {
		r.standaloneDisconnected = map[string]int64{}
	}
	if n <= 0 {
		r.standaloneDisconnected[task] = time.Now().Unix()
		delete(r.standaloneConnections, task)
	} else {
		r.standaloneConnections[task] = n
		delete(r.standaloneDisconnected, task)
	}
}
func (r *Runtime) standaloneConnectionCount(task string) int {
	r.standaloneMu.Lock()
	defer r.standaloneMu.Unlock()
	return r.standaloneConnections[task]
}

// standaloneConnectionsChanged reports whether the stored connection count
// or last disconnect differs from this node's. Only a change is reported:
// the earlier 10-second refresh of ConnectionAt while nothing changed was a
// Raft write every 10s per standalone container (lab 2026-11-30: every idle
// commit was control/apps connections), and nothing reads ConnectionAt but
// the reducer's own ordering check.
func standaloneConnectionsChanged(m control.StandaloneMetadata, count int, disconnectedAt int64) bool {
	return m.Connections != count || disconnectedAt > m.DisconnectedAt
}

// standaloneDisconnectedAt is when w's instance last lost its last
// connection here, or 0. Caller holds standaloneMu.
func (r *Runtime) standaloneDisconnectedAt(w control.StandaloneWork) int64 {
	if w.Target == nil {
		return 0
	}
	return r.standaloneDisconnected[w.Target.Instance]
}

func (r *Runtime) advanceStandalonePolicies(ctx context.Context, v cluster.View, apps control.Apps) (bool, error) {
	r.standaloneMu.Lock()
	defer r.standaloneMu.Unlock()
	now := time.Now().Unix()
	again := r.Engine().ClusterFeatures().Has(buildinfo.AppStandaloneAgainV1)
	work := apps.StandaloneWork(r.Identity.Public, again)
	sortStandalonePolicyWork(work, now)
	for _, w := range work {
		m := w.Metadata
		action, reason := "", ""
		count := 0
		if w.Target != nil {
			count = r.standaloneConnections[w.Target.Instance]
		}
		// A fixed one without a restart policy is tried three times after the
		// engine stopped it (start_tries.go); one with a policy keeps that.
		tryStart := false
		paused := w.Target != nil && r.pausedNative(w.Target.NativeID)
		if m.Lifetime == "fixed" && m.Desired == "running" && m.Restart == "no" && w.Target != nil && !(w.Exited && apps.TaskStarted(r.Identity.Public, *w.Target)) && !apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			tryStart = r.stepStartTry(r.startSeenOf(apps, *w.Target, w.Registration, w.Exited, w.ExitCode, w.ExitedAt))
		}
		if m.Lifetime == "temp" {
			if now >= m.ExpiresAt {
				action, reason = "expire", "ttl"
			} else if w.Exited {
				action, reason = "expire", "exited"
			} else if count == 0 && m.Connections == 0 && m.DisconnectedAt > 0 && now-m.DisconnectedAt >= m.GraceSeconds {
				action, reason = "expire", "disconnected"
			} else if standaloneConnectionsChanged(m, count, r.standaloneDisconnectedAt(w)) {
				action = "connections"
			}
		} else if m.Desired == "running" && w.Exited && !paused && (m.Restart == "always" || m.Restart == "on-failure" && w.ExitCode != 0) && w.Target != nil && !apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			// The reducer rechecks the original accepted grant and rejects duplicate
			// instance controls. Current root/Volume fences are checked before Start.
			action = "restart"
		} else if tryStart {
			action, reason = "restart", "engine-stopped"
		} else if m.Lifetime == "fixed" && m.Desired == "running" && m.Restart != "no" && w.Exited && w.Target != nil && r.stoppedByEngine(w.Target.NativeID) && !apps.TaskRestartPending(r.Identity.Public, w.Target.Instance) {
			// It was running when the engine stopped: start it again by its
			// last state, whatever its restart policy (engine_stopped.go).
			action, reason = "restart", "engine-stopped"
		} else if m.Lifetime == "fixed" && standaloneConnectionsChanged(m, count, r.standaloneDisconnectedAt(w)) {
			action = "connections"
		}
		if action == "" {
			continue
		}
		q := control.StandalonePolicyReport{Schema: 1, Kind: "standalone-policy", Action: action, Reason: reason, Tenant: w.Tenant, App: w.App, Cluster: r.controlPolicy.Cluster, Reporter: r.commandIdentity().Public, Registration: w.Registration, Authorization: w.Authorization, RootRevision: v.State.Object(control.AppsKey).Revision, Expected: m.Revision, Epoch: v.State.ModuleEpoch(), At: now}
		if action == "connections" {
			q.Connections = count
			if w.Target != nil {
				q.DisconnectedAt = r.standaloneDisconnected[w.Target.Instance]
			}
			if count == 0 && m.Connections > 0 && q.DisconnectedAt == 0 {
				q.DisconnectedAt = now
			}
		}
		if r.Identity.Public != q.Reporter {
			original := r.Identity.Public
			q.ResourceOwner = &original
		}
		q.Again = again
		q.Signature = r.sign(control.StandalonePolicyBytes(q))
		if !r.controlPolicy.CheckStandalonePolicy(v.State, q) {
			continue
		}
		raw, _ := json.Marshal(q)
		reply, err := r.appCall(ctx, "standalone-policy-report", raw)
		if err != nil {
			return false, err
		}
		if reply.Committed == nil {
			return false, reconcile.ErrPending
		}
		if reply.Committed.Result.Code == state.Applied {
			if tryStart {
				r.logStartTry(w.Target.Instance, w.Target.NativeID)
			}
			return true, nil
		}
	}
	return false, nil
}
