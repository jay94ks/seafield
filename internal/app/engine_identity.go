// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/moby/moby/api/types/events"
)

// identityEvents drops the cached NetworkIdentity answers (workload
// identity_cache.go) when the engine reports that a container of this node
// changed or a network did. A container belongs to the workload manager of its
// owner label: the current identity or an earlier one of this node. Its own
// lane: it only clears memory, so it never waits behind a reconcile wake.
func (r *Runtime) identityEvents() engine.EventsHandler {
	return engine.EventsHandler{
		Name: "identity-cache",
		Wants: func(m events.Message) bool {
			return identityEventKey(m, r.identityOwned) != ""
		},
		Handle: func(_ context.Context, rec engine.EventsRecord) error {
			key := identityEventKey(rec.Event, r.identityOwned)
			if key == identityAllKey {
				r.identityChanged("", "")
				return nil
			}
			r.identityChanged(rec.Event.Actor.Attributes["org.sfc.owner"], key)
			return nil
		},
		Rescan: func(context.Context) error {
			r.identityChanged("", "")
			return nil
		},
	}
}

// identityAllKey stands for every task: a network event names no task.
const identityAllKey = "*"

// identityEventKey is the task key an engine event concerns, identityAllKey
// for a network event, or "" for an event that cannot change who a container
// is (an exec, a health status, a container of another owner, ...). owned says
// whether an owner label is one of this node's.
func identityEventKey(m events.Message, owned func(string) bool) string {
	switch m.Type {
	case events.NetworkEventType:
		return identityAllKey
	case events.ContainerEventType:
		if owner := m.Actor.Attributes["org.sfc.owner"]; owner == "" || !owned(owner) {
			return ""
		}
		switch m.Action {
		case events.ActionCreate, events.ActionStart, events.ActionStop, events.ActionDie, events.ActionKill, events.ActionOOM, events.ActionRestart, events.ActionDestroy, events.ActionRename, events.ActionUpdate, events.ActionPause, events.ActionUnPause:
			if key := m.Actor.Attributes["org.sfc.key"]; key != "" {
				return key
			}
			return identityAllKey
		}
	}
	return ""
}

// identityOwned says whether an owner label belongs to the current identity of
// this node or to an earlier one whose containers it still runs.
func (r *Runtime) identityOwned(owner string) bool {
	for _, o := range r.physicalOwners() {
		if o.owner != "" && o.owner == owner {
			return true
		}
	}
	return false
}

// identityChanged drops the cached answers of one task key in the workload
// manager of the given owner; owner "" drops every manager's (all keys when the
// key is "" too).
func (r *Runtime) identityChanged(owner, key string) {
	for _, o := range r.physicalOwners() {
		if o.workload != nil && (owner == "" || o.owner == owner) {
			o.workload.IdentityChanged(key)
		}
	}
}

// identityFeed says whether the engine's event feed is connected: the cache
// answers only while it is. A manager of an earlier identity that opens while
// the feed is connected is switched on by identityOpened.
func (r *Runtime) identityFeed(live bool) {
	r.identityMu.Lock()
	defer r.identityMu.Unlock()
	r.identityLive.Store(live)
	for _, m := range r.physicalWorkloads() {
		if m != nil {
			m.SetIdentityEvents(live)
		}
	}
}

// identityOpened gives a manager that opens after the feed connected the feed's
// state; without it the manager would stay off (safe, but uncached).
func (r *Runtime) identityOpened(m *workload.Manager) {
	// With the feed's own lock: a feed that drops right after the state is read
	// cannot leave this manager on.
	r.identityMu.Lock()
	defer r.identityMu.Unlock()
	if m != nil && r.identityLive.Load() {
		m.SetIdentityEvents(true)
	}
}
