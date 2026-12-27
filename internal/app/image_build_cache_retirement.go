// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// collectTenantImageBuildCaches runs inside the existing tenant owner pass.
// No queue, new job, root borrow or user session is created. Ordinary policy,
// job and context deletion continues to retain reusable cache namespaces.
func (r *Runtime) collectTenantImageBuildCaches(ctx context.Context, s state.State, tenant string) error {
	native := r.imageBuild.native
	if native == nil {
		return nil // readonly stored census still protects a disabled adapter
	}
	activity, err := native.TenantActivity(tenant)
	if err != nil {
		return err
	}
	if activity.Resources != 0 || activity.Writers != 0 || activity.Flows != 0 {
		return nil // original finite workers must finish first
	}
	records, err := native.Records()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(records, func(n imagebuild.NativeRecord) bool { return n.Spec.Tenant == tenant && n.Spec.Folder != nil }) {
		roots, err := r.controlPolicy.NodeStorage(s)
		if err != nil {
			return err
		}
		if err := r.removeTenantFolderBuilds(ctx, roots, tenant, records); err != nil {
			return err
		}
	}
	seen := map[[32]byte]bool{}
	for _, record := range records {
		spec := record.Spec
		cache := imagebuild.CacheIdentity(spec)
		if spec.Tenant != tenant || spec.Folder != nil || seen[cache] {
			continue
		}
		seen[cache] = true
		grant, err := r.controlPolicy.ImageBuildCacheRetirementGrant(s, r.Identity.Public, spec)
		if err != nil {
			return fmt.Errorf("cache of build %s of tenant %s: %w", spec.ID, tenant, err)
		}
		if err := r.retireImageBuildCache(ctx, native, grant); err != nil {
			return fmt.Errorf("cache of build %s of tenant %s: %w", spec.ID, tenant, err)
		}
	}
	return nil
}

// removeTenantFolderBuilds removes what the folder builds of a tenant being
// deleted left on this server: caches, last sent folders, records and logs.
// The cluster keeps no record of a folder build, so no grant names one; the
// caller has checked that the deletion is in progress and nothing of the
// tenant is left in the cluster or runs here. What is still held stays for
// the next pass, and its borrow keeps the tenant open until then.
func (r *Runtime) removeTenantFolderBuilds(ctx context.Context, roots nodestorage.Catalog, tenant string, records []imagebuild.NativeRecord) error {
	native := r.imageBuild.native
	var builds []imagebuild.JobSpec
	for _, record := range records {
		if record.Spec.Tenant == tenant && record.Spec.Folder != nil {
			builds = append(builds, record.Spec)
		}
	}
	// Every cache goes before the first record: a record is how the cache of
	// its repository is found again.
	left := map[[32]byte]bool{}
	for _, spec := range builds {
		cache := imagebuild.CacheIdentity(spec)
		if _, done := left[cache]; done {
			continue
		}
		if err := r.removeFolderCache(ctx, roots, spec, "its tenant is deleted", true); err != nil {
			return fmt.Errorf("cache of folder build %s of tenant %s: %w", spec.ID, tenant, err)
		}
		state, err := native.FolderCacheOf(spec)
		if err != nil {
			return fmt.Errorf("cache of folder build %s of tenant %s: %w", spec.ID, tenant, err)
		}
		left[cache] = state.Exists
	}
	for _, spec := range builds {
		if left[imagebuild.CacheIdentity(spec)] {
			continue
		}
		if err := native.ForgetFolderBuild(spec); err != nil && !errors.Is(err, imagebuild.ErrUsed) {
			return fmt.Errorf("record of folder build %s of tenant %s: %w", spec.ID, tenant, err)
		}
	}
	return nil
}

// One original cache/root settlement, shared by the Runtime pass and actual
// RootManager adapter tests. No authority or replacement lease is manufactured.
func (r *Runtime) retireImageBuildCache(ctx context.Context, native *imagebuild.NativeJobs, grant imagebuild.NativeCacheRetirementGrant) error {
	spec := grant.Source
	hold, found, err := native.RootHold(spec, imagebuild.CacheRoot)
	if err != nil {
		return err
	}
	if !found {
		return nil // this source never planned or borrowed a cache root
	}
	if r.nodeRoots == nil {
		return imagebuild.ErrStorage
	}
	consumer, err := native.RootConsumer(spec, imagebuild.CacheRoot)
	if err != nil {
		return err
	}
	pin, held, err := r.nodeRoots.RecordedPin(spec.Root(), consumer)
	if err != nil {
		return err
	}
	if held && (hold.Returned || hold.Lease.Token != 0 && hold.Lease != pin.Lease) || !held && hold.Lease.Token != 0 && !hold.Returning {
		return imagebuild.ErrStorage
	}
	if hold.Returned {
		return nil
	}
	fd := -1
	if held && !hold.Returning {
		pin, err = r.nodeRoots.OpenRecordedPin(spec.Root(), consumer)
		if err != nil || pin.Directory == nil {
			if pin.Directory != nil {
				err = errors.Join(err, pin.Directory.Close())
			}
			return errors.Join(imagebuild.ErrStorage, err)
		}
		fd = pin.Directory.FD()
	}
	lease := hold.Lease
	if held {
		lease = pin.Lease
	}
	err = native.RetireTenantCache(ctx, grant, lease, fd)
	if pin.Directory != nil {
		err = errors.Join(err, pin.Directory.Close())
	}
	if err != nil {
		return err
	}
	if held {
		if err := r.nodeRoots.Return(pin); err != nil {
			return err
		}
	}
	if err := native.FinishCacheRetirement(grant); err != nil {
		return err
	}
	return nil
}
