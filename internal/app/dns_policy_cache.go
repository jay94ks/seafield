// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network/services"
)

const maxDNSPolicyCacheEntries = 16

// This key names the exact committed view read for a Current callback. It is
// neither a TTL nor an authority token. Even a hit requires a new Engine read.
type dnsPolicyView struct {
	engine                        *cluster.Engine
	cluster, owner                [32]byte
	index, epoch, raftIndex, term uint64
	local                         bool
}

type dnsPolicyName struct{ tenant, id string }

type dnsPolicyWorkKey struct {
	view dnsPolicyView
	name dnsPolicyName
}

type dnsPolicyWork struct {
	done   chan struct{}
	policy services.DNSOwnerPolicy
	err    error
}

type dnsPolicyCache struct {
	mu      sync.Mutex
	view    dnsPolicyView
	entries map[dnsPolicyName]services.DNSOwnerPolicy
	working map[dnsPolicyWorkKey]*dnsPolicyWork
	// resolving bounds how many full policy interpretations run at once.
	// Each one walks the whole committed catalog, so an unbounded number of
	// them (one per waiting DNS query) holds that much memory at once.
	resolving chan struct{}
	unavail   map[dnsPolicyName]unavailableEntry
	// avail is the Task evidence of each tenant in availView's state.
	availMu   sync.Mutex
	availView dnsPolicyView
	avail     map[string]*control.DNSAvailability
}

// availability returns the evidence of tenant in view's state, shared by every
// name of the tenant. It is built again once the state differs.
func (c *dnsPolicyCache) availability(view dnsPolicyView, tenant string, build func() (*control.DNSAvailability, error)) (*control.DNSAvailability, error) {
	c.availMu.Lock()
	defer c.availMu.Unlock()
	if c.availView.sameState(view) {
		if a, ok := c.avail[tenant]; ok {
			return a, nil
		}
	}
	a, err := build()
	if err != nil {
		return nil, err
	}
	// A query that read an older view is answered from its own state and
	// does not replace a newer one.
	if c.availView.engine == view.engine && view.raftIndex < c.availView.raftIndex && !c.availView.sameState(view) {
		return a, nil
	}
	if !c.availView.sameState(view) || c.avail == nil || len(c.avail) >= maxDNSPolicyCacheEntries {
		c.avail = map[string]*control.DNSAvailability{}
	}
	c.availView = view
	c.avail[tenant] = a
	return a, nil
}

// maxDNSPolicyResolves is the number of full policy interpretations a node
// runs at the same time; further queries wait for a slot or for a matching
// result instead of starting their own.
const maxDNSPolicyResolves = 4

// errDNSPolicyAbandoned tells waiters that the query resolving for them was
// cancelled before it started; they resolve again with their own context.
var errDNSPolicyAbandoned = errors.New("dns policy resolution abandoned")

// unavailableEntry is the serving-eligibility filter computed for one name
// from view during the wall-clock second at. It is reused only by queries
// whose own view is not newer and that ask within the same second.
type unavailableEntry struct {
	view dnsPolicyView
	at   uint64
	refs []services.DNSAddressReference
}

// unavailable returns AppDNSUnavailable for name, computed at most once per
// second per name from a view at least as new as the caller's.
func (c *dnsPolicyCache) unavailable(ctx context.Context, view dnsPolicyView, name dnsPolicyName, now uint64, compute func() ([]services.DNSAddressReference, error)) ([]services.DNSAddressReference, error) {
	c.mu.Lock()
	if e, ok := c.unavail[name]; ok && e.at == now && e.view.sameOrNewer(view) {
		c.mu.Unlock()
		return e.refs, nil
	}
	c.mu.Unlock()
	release, err := c.slot(ctx)
	if err != nil {
		return nil, err
	}
	// Another query may have filled it while this one waited for a slot.
	c.mu.Lock()
	if e, ok := c.unavail[name]; ok && e.at == now && e.view.sameOrNewer(view) {
		c.mu.Unlock()
		release()
		return e.refs, nil
	}
	c.mu.Unlock()
	refs, err := compute()
	release()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.unavail == nil || len(c.unavail) >= maxDNSUnavailableEntries {
		c.unavail = make(map[dnsPolicyName]unavailableEntry)
	}
	if e, ok := c.unavail[name]; !ok || e.at < now || e.at == now && view.sameOrNewer(e.view) {
		c.unavail[name] = unavailableEntry{view: view, at: now, refs: slices.Clone(refs)}
	}
	c.mu.Unlock()
	return refs, nil
}

const maxDNSUnavailableEntries = 1024

// sameOrNewer reports whether material read at have is at least as new as
// the view a caller read, from the same engine, cluster and owner.
func (have dnsPolicyView) sameOrNewer(want dnsPolicyView) bool {
	return have.engine == want.engine && have.cluster == want.cluster && have.owner == want.owner && have.local == want.local && have.term >= want.term && have.raftIndex >= want.raftIndex && have.index >= want.index && have.epoch >= want.epoch
}

// sameState reports whether both views read the same committed state. The
// Raft position also moves without it (no-op and barrier entries), and a
// policy is a function of the state alone.
func (have dnsPolicyView) sameState(want dnsPolicyView) bool {
	return have.engine == want.engine && have.cluster == want.cluster && have.owner == want.owner && have.local == want.local && have.index == want.index && have.epoch == want.epoch
}

func (c *dnsPolicyCache) slot(ctx context.Context) (func(), error) {
	c.mu.Lock()
	if c.resolving == nil {
		c.resolving = make(chan struct{}, maxDNSPolicyResolves)
	}
	sem := c.resolving
	c.mu.Unlock()
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *dnsPolicyCache) current(ctx context.Context, view dnsPolicyView, name dnsPolicyName, resolve func() (services.DNSOwnerPolicy, error)) (services.DNSOwnerPolicy, error) {
	if err := ctx.Err(); err != nil {
		return services.DNSOwnerPolicy{}, err
	}
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return services.DNSOwnerPolicy{}, err
	}
	// A caller may have read an older view before waiting on this mutex.
	// Resolve its exact snapshot without evicting a newer committed cache.
	cacheable := c.view.engine != view.engine || c.view.cluster != view.cluster || c.view.owner != view.owner || view.raftIndex >= c.view.raftIndex
	if cacheable {
		if !c.view.sameState(view) {
			c.entries = nil
		}
		c.view = view
	}
	// A committed answer from a view at least as new answers this query too,
	// the same rule as for a resolution in flight: queries that read their
	// view before waiting here would otherwise each interpret the catalog
	// again, one after another, once a newer answer is cached.
	if cacheable || c.view.sameState(view) || c.view.sameOrNewer(view) {
		if p, ok := c.entries[name]; ok {
			c.mu.Unlock()
			return p, nil
		}
	}
	key := dnsPolicyWorkKey{view, name}
	work := c.working[key]
	if work == nil {
		// A resolution of the same name from a view at least as new answers
		// this query too; the views move with every Raft entry, so exact
		// matching alone would make each query interpret the catalog again.
		for k, w := range c.working {
			if k.name == name && (k.view.sameState(view) || k.view.sameOrNewer(view)) {
				work = w
				break
			}
		}
	}
	// A resolution of this name from an older view cannot answer this query,
	// but starting another one beside it would stack one interpretation per
	// view while the views advance: wait for it, then look again.
	var older *dnsPolicyWork
	if work == nil {
		for k, w := range c.working {
			if k.name == name {
				older = w
				break
			}
		}
	}
	if older != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return services.DNSOwnerPolicy{}, ctx.Err()
		case <-older.done:
		}
		return c.current(ctx, view, name, resolve)
	}
	if work != nil {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return services.DNSOwnerPolicy{}, ctx.Err()
		case <-work.done:
		}
		if err := ctx.Err(); err != nil {
			return services.DNSOwnerPolicy{}, err
		}
		if work.err == errDNSPolicyAbandoned {
			return c.current(ctx, view, name, resolve)
		}
		if work.err != nil {
			return services.DNSOwnerPolicy{}, work.err
		}
		return work.policy, nil
	}
	if len(c.working) < maxDNSPolicyCacheEntries {
		work = &dnsPolicyWork{done: make(chan struct{})}
		if c.working == nil {
			c.working = make(map[dnsPolicyWorkKey]*dnsPolicyWork)
		}
		c.working[key] = work
	}
	c.mu.Unlock()
	// Resolve only this immutable snapshot, outside the cache mutex, and
	// only while holding one of the few resolve slots.
	release, err := c.slot(ctx)
	if err != nil {
		if work != nil {
			c.mu.Lock()
			work.err = errDNSPolicyAbandoned
			delete(c.working, key)
			close(work.done)
			c.mu.Unlock()
		}
		return services.DNSOwnerPolicy{}, err
	}
	p, err := resolve()
	release()
	if err == nil {
		p = ownDNSPolicy(p)
	}
	contextErr := ctx.Err()
	c.mu.Lock()
	if work != nil {
		work.policy, work.err = p, err
		delete(c.working, key)
		close(work.done)
	}
	// Selection may have advanced while resolving; never republish an older
	// snapshot. A canceled owner does not publish a cache entry, but matching
	// waiters still consume their own snapshot and context, not its cancellation.
	if err == nil && contextErr == nil && cacheable && c.view.sameState(view) && len(c.entries) < maxDNSPolicyCacheEntries {
		if c.entries == nil {
			c.entries = make(map[dnsPolicyName]services.DNSOwnerPolicy)
		}
		c.entries[name] = p
	}
	c.mu.Unlock()
	if err != nil {
		return services.DNSOwnerPolicy{}, err
	}
	if contextErr != nil {
		return services.DNSOwnerPolicy{}, contextErr
	}
	return p, nil
}

// ownDNSPolicy makes the copy the cache keeps: one clone when a policy is
// resolved, never one per query. Every query of the same view then reads the
// same slices, so the owner treats a policy as read-only (its builders copy
// what they sort or extend; TestDNSConfigIsReadOnlyForTheOwner holds them to it).
func ownDNSPolicy(p services.DNSOwnerPolicy) services.DNSOwnerPolicy {
	p.Unavailable = slices.Clone(p.Unavailable)
	// Catalog, Networks and Authority expose immutable transitions. The
	// configuration's exported slices, however, belong to each caller.
	p.Config.Members = slices.Clone(p.Config.Members)
	p.Config.Names = slices.Clone(p.Config.Names)
	p.Config.Leases = slices.Clone(p.Config.Leases)
	p.Config.Records = slices.Clone(p.Config.Records)
	p.Config.Upstreams = slices.Clone(p.Config.Upstreams)
	p.ProtectedZones = slices.Clone(p.ProtectedZones)
	return p
}
