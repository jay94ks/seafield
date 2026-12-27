// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/workload"
)

// What a waiting folder build waits for.
const (
	WaitLeftovers  = "leftover build containers"
	WaitTurn       = "an earlier build of this tenant"
	WaitTenant     = "tenant quota"
	WaitNode       = "node quota"
	WaitBuildCount = "build count"
	WaitState      = "cluster state"
)

var (
	// ErrBuildTooLarge: the build policy asks for more than the tenant or the
	// node may use at all, so waiting cannot help.
	ErrBuildTooLarge = errors.New("imagebuild: the build policy is larger than the quota")
	// ErrBuildWait: the build waited its whole limit.
	ErrBuildWait = errors.New("imagebuild: the build waited too long for room")
	// ErrBuildNoQuota: no limit is set for the tenant on this node.
	ErrBuildNoQuota = errors.New("imagebuild: the tenant has no quota on this node")
)

// FolderQuotaView is what the cluster state says at one moment: the limits of
// the builder node and of the tenant on it, what is reserved against them, and
// how many builds of the tenant may run beside the folder builds.
type FolderQuotaView struct {
	NodeLimit, TenantLimit workload.Resources
	NodeUsed, TenantUsed   workload.Resources
	// Slots is the policy's concurrency less the tenant's other running builds.
	Slots int
}

// FolderQuota admits the folder builds of one builder node. The reservations
// live in memory: a build is never resumed after a restart, and nothing is
// admitted until Ready reports that no earlier build container remains.
type FolderQuota struct {
	view func(tenant string) (FolderQuotaView, error)
	// claim takes one of the tenant's cluster wide build slots numbered below
	// n and returns its release. ok is false when all of them are taken.
	claim func(ctx context.Context, tenant string, n int) (release func(), ok bool, err error)
	poll  time.Duration

	mu      sync.Mutex
	ready   bool
	held    map[*folderReservation]bool
	queue   []*folderWaiter
	changed chan struct{}
}

type folderReservation struct {
	tenant string
	need   workload.Resources
}

type folderWaiter struct{ tenant string }

func NewFolderQuota(view func(string) (FolderQuotaView, error), claim func(context.Context, string, int) (func(), bool, error)) *FolderQuota {
	return &FolderQuota{view: view, claim: claim, poll: 2 * time.Second, held: map[*folderReservation]bool{}, changed: make(chan struct{})}
}

// Keep counts a leftover build container that could not be removed. The
// returned release is called once the container is gone.
func (q *FolderQuota) Keep(tenant string, need workload.Resources, cause error) func() {
	slog.Error("a leftover build container keeps its CPU and memory reserved", "tenant", tenant, "cpu", need.CPU, "memory", need.Memory, "error", cause)
	q.mu.Lock()
	defer q.mu.Unlock()
	r := &folderReservation{tenant, need}
	q.held[r] = true
	return func() { q.release(r) }
}

// Ready opens admission after the leftovers were removed or kept.
func (q *FolderQuota) Ready() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ready = true
	q.wake()
}

// wake lets every waiter look again. q.mu is held.
func (q *FolderQuota) wake() {
	close(q.changed)
	q.changed = make(chan struct{})
}

func (q *FolderQuota) release(r *folderReservation) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.held[r] {
		delete(q.held, r)
		q.wake()
	}
}

// Acquire reserves need for one build of tenant and returns the release, which
// frees the reservation and the slot. Builds of one tenant are admitted in the
// order they asked. It waits until there is room, ctx ends or limit passes;
// waiting is called each time the reason changes.
func (q *FolderQuota) Acquire(ctx context.Context, tenant string, need workload.Resources, limit time.Duration, waiting func(reason string)) (func(), error) {
	me := &folderWaiter{tenant}
	q.mu.Lock()
	q.queue = append(q.queue, me)
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.queue = slices.DeleteFunc(q.queue, func(w *folderWaiter) bool { return w == me })
		q.wake()
	}()
	expired := time.NewTimer(limit)
	defer expired.Stop()
	said := ""
	for {
		release, reason, changed, err := q.try(ctx, me, need)
		if err != nil {
			slog.Warn("folder build refused", "tenant", tenant, "cpu", need.CPU, "memory", need.Memory, "error", err)
			return nil, err
		}
		if release != nil {
			if said != "" {
				slog.Info("folder build stopped waiting", "tenant", tenant, "waited_for", said)
			}
			return release, nil
		}
		if reason != said {
			said = reason
			slog.Info("folder build waits", "tenant", tenant, "for", reason, "cpu", need.CPU, "memory", need.Memory)
			if waiting != nil {
				waiting(reason)
			}
		}
		poll := time.NewTimer(q.poll)
		select {
		case <-ctx.Done():
			poll.Stop()
			slog.Info("folder build left the queue", "tenant", tenant, "waited_for", said, "error", ctx.Err())
			return nil, ctx.Err()
		case <-expired.C:
			poll.Stop()
			slog.Warn("folder build gave up waiting", "tenant", tenant, "waited_for", said, "limit", limit)
			return nil, ErrBuildWait
		case <-changed:
		case <-poll.C:
		}
		poll.Stop()
	}
}

// try admits me if it can. Otherwise it says what me waits for and returns a
// channel closed at the next change on this node.
func (q *FolderQuota) try(ctx context.Context, me *folderWaiter, need workload.Resources) (func(), string, <-chan struct{}, error) {
	q.mu.Lock()
	r, slots, reason, err := q.reserve(me, need)
	changed := q.changed
	q.mu.Unlock()
	if r == nil {
		return nil, reason, changed, err
	}
	// The slot is a call to the leader, so it is made outside q.mu; the
	// reservation already counts against whoever asks meanwhile.
	free, ok, err := q.claim(ctx, me.tenant, slots)
	if err != nil || !ok {
		q.mu.Lock()
		delete(q.held, r)
		changed = q.changed
		q.mu.Unlock()
		if err != nil {
			slog.Warn("the build slot of a folder build was not answered", "tenant", me.tenant, "error", err)
		}
		return nil, WaitBuildCount, changed, nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			free()
			q.release(r)
		})
	}, "", nil, nil
}

// reserve decides and reserves at once. q.mu is held.
func (q *FolderQuota) reserve(me *folderWaiter, need workload.Resources) (*folderReservation, int, string, error) {
	if !q.ready {
		return nil, 0, WaitLeftovers, nil
	}
	view, err := q.view(me.tenant)
	switch {
	case errors.Is(err, ErrInvalid):
		return nil, 0, "", err
	case err != nil:
		// Not readable now, as during a leader change: ask again.
		slog.Debug("the cluster state of a waiting folder build is not readable", "tenant", me.tenant, "error", err)
		return nil, 0, WaitState, nil
	}
	if view.TenantLimit == (workload.Resources{}) {
		return nil, 0, "", ErrBuildNoQuota
	}
	if !fits(workload.Resources{}, need, view.NodeLimit) || !fits(workload.Resources{}, need, view.TenantLimit) {
		return nil, 0, "", ErrBuildTooLarge
	}
	for _, w := range q.queue {
		if w == me {
			break
		}
		if w.tenant == me.tenant {
			return nil, 0, WaitTurn, nil
		}
	}
	node, tenant := view.NodeUsed, view.TenantUsed
	for r := range q.held {
		node.CPU, node.Memory = node.CPU+r.need.CPU, node.Memory+r.need.Memory
		if r.tenant == me.tenant {
			tenant.CPU, tenant.Memory = tenant.CPU+r.need.CPU, tenant.Memory+r.need.Memory
		}
	}
	switch {
	case view.Slots <= 0:
		return nil, 0, WaitBuildCount, nil
	case !fits(tenant, need, view.TenantLimit):
		return nil, 0, WaitTenant, nil
	case !fits(node, need, view.NodeLimit):
		return nil, 0, WaitNode, nil
	}
	r := &folderReservation{me.tenant, need}
	q.held[r] = true
	return r, view.Slots, "", nil
}

func fits(used, need, limit workload.Resources) bool {
	return used.CPU <= limit.CPU && used.Memory <= limit.Memory && need.CPU <= limit.CPU-used.CPU && need.Memory <= limit.Memory-used.Memory
}
