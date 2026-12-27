// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/live"
)

// folderQuotaView reads what one folder build of tenant on node is judged
// against. A tenant without a limit there has a zero one.
func folderQuotaView(policy control.Policy, s state.State, node, tenant string) (imagebuild.FolderQuotaView, error) {
	var view imagebuild.FolderQuotaView
	resources, err := policy.Resources(s)
	if err != nil {
		return view, err
	}
	book, err := policy.ImageBuilds(s)
	if err != nil {
		return view, err
	}
	record, found := book.Policy(tenant)
	if !found || record.Deleted {
		return view, fmt.Errorf("%w: the tenant has no build policy", imagebuild.ErrInvalid)
	}
	if limit, ok := resources.Quotas.Limit("", node); ok {
		view.NodeLimit = limit.Capacity
	}
	if limit, ok := resources.Quotas.Limit(tenant, node); ok {
		view.TenantLimit = limit.Capacity
	}
	if view.NodeUsed, err = resources.Quotas.Usage("", node); err != nil {
		return view, err
	}
	if view.TenantUsed, err = resources.Quotas.Usage(tenant, node); err != nil {
		return view, err
	}
	view.Slots = int(record.Spec.Concurrency)
	for _, job := range book.Jobs {
		if job.Run.Spec.Tenant == tenant && !job.Run.Terminal() && job.Run.Phase != "queued" {
			view.Slots--
		}
	}
	return view, nil
}

// buildSlots takes a tenant's folder build slots, which are live holds, so
// that every builder node counts the same ones. A cluster without live holds
// has only this node's count.
type buildSlots struct {
	acquire func(ctx context.Context, resource string) error
	release func(ctx context.Context, resource string) error

	mu   sync.Mutex
	mine map[string]bool
}

func (r *Runtime) newBuildSlots() *buildSlots {
	return &buildSlots{
		acquire: func(ctx context.Context, resource string) error {
			_, err := r.AcquireHold(ctx, resource, 1)
			return err
		},
		release: r.ReleaseHold,
		mine:    map[string]bool{},
	}
}

func (s *buildSlots) take(resource string, take bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if take && s.mine[resource] {
		return false
	}
	if take {
		s.mine[resource] = true
	} else {
		delete(s.mine, resource)
	}
	return true
}

// maxBuildSlots is the largest concurrency a build policy may name.
const maxBuildSlots = 32

// releaseBuildSlots gives back every build slot this node may hold from an
// earlier process: a hold outlives a restart that is shorter than the leader
// takes to call the node lost. It asks again until every release is answered;
// false: ctx ended first. A slot another node holds is left alone.
func releaseBuildSlots(ctx context.Context, release func(context.Context, string) error, tenants func() ([]string, error), retry time.Duration) bool {
	said := ""
	for {
		err := func() error {
			names, err := tenants()
			if err != nil {
				return err
			}
			for _, tenant := range names {
				for i := range maxBuildSlots {
					call, cancel := context.WithTimeout(ctx, 10*time.Second)
					err := release(call, buildSlotResource(tenant, i))
					cancel()
					if errors.Is(err, errHoldsInactive) {
						return nil
					}
					if err != nil && !errors.Is(err, live.ErrNotHolder) {
						return err
					}
				}
			}
			return nil
		}()
		if err == nil {
			return ctx.Err() == nil
		}
		if err.Error() != said {
			said = err.Error()
			slog.Warn("folder builds wait: the build slots of the last run are not released yet", "error", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(retry):
		}
	}
}

func buildSlotResource(tenant string, i int) string {
	return fmt.Sprintf("build-slot/%s/%d", tenant, i)
}

// builderTenants are the tenants whose build slots this node may hold: those
// with more, and those whose build policy names it as a builder.
func (r *Runtime) builderTenants(more map[string]bool) ([]string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return nil, errors.Join(errors.New("the cluster state is not current"), err)
	}
	book, err := r.controlPolicy.ImageBuilds(view.State)
	if err != nil {
		return nil, err
	}
	names := maps.Clone(more)
	for _, record := range book.Policies {
		if slices.ContainsFunc(record.Spec.Nodes, func(n imagebuild.NodeRoot) bool { return n.Node == r.rootNode }) {
			names[record.Spec.Tenant] = true
		}
	}
	return slices.Sorted(maps.Keys(names)), nil
}

// claim takes a slot numbered below n. The leader grants a hold again to its
// holder, so the slots this node has are skipped here.
func (s *buildSlots) claim(ctx context.Context, tenant string, n int) (func(), bool, error) {
	for i := range n {
		resource := buildSlotResource(tenant, i)
		if !s.take(resource, true) {
			continue
		}
		err := s.acquire(ctx, resource)
		switch {
		case err == nil:
			return func() { s.free(resource) }, true, nil
		case errors.Is(err, errHoldsInactive):
			return func() { s.take(resource, false) }, true, nil
		case errors.Is(err, live.ErrHeld):
			s.take(resource, false)
			continue
		}
		// An unanswered grant may have been stored.
		s.free(resource)
		return nil, false, err
	}
	return nil, false, nil
}

// free releases the hold. A release that does not arrive is retried until it
// does; the slot stays taken on this node meanwhile.
func (s *buildSlots) free(resource string) {
	send := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return s.release(ctx, resource)
	}
	err := send()
	if err == nil || errors.Is(err, errHoldsInactive) {
		s.take(resource, false)
		return
	}
	slog.Warn("a build slot is not released yet", "resource", resource, "error", err)
	time.AfterFunc(10*time.Second, func() { s.free(resource) })
}
