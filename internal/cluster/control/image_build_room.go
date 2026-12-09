// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"slices"
)

// The image build catalog holds at most maxImageBuildRecords records for
// the whole cluster, and every build adds an upload, a version and a job.
// Before 근본 수정 6 nothing ever left it, so once full every build was
// refused for good. Room is now made in two steps whenever a command
// writes the catalog root:
//
//  1. Collect: records that are fully done leave the catalog. A closed
//     user cache prune; a closed, reclaimed upload that never sealed a
//     version; and a deleted version whose upload the owner node has
//     reclaimed, together with that upload and its deleted jobs.
//  2. Retire: above imageBuildRetireAt records, the oldest finished build
//     that is not its context's newest live version is marked deleted
//     (Retired, with no user operation). Its owner node then reclaims the
//     archive as for a user delete, and step 1 collects it later.
//
// A record anything still points at stays: the newest version number of a
// context (it fences NextVersion), jobs a cache prune names, unfinished
// jobs, and the automatic job of the commit a context watches now (its
// record is what stops the same commit from being built again).

// imageBuildRetireAt is the record count above which finished builds
// retire, leaving room for the builds still running to finish. A var only
// so a test can lower it; nothing else changes it.
var imageBuildRetireAt = maxImageBuildRecords * 3 / 4

// maxImageBuildCollect bounds how many records one command collects, so
// one Raft entry stays small; later commands collect the rest.
const maxImageBuildCollect = 64

func (b ImageBuildCatalog) records() int {
	return len(b.Policies) + len(b.Contexts) + len(b.Uploads) + len(b.Versions) + len(b.Jobs) + len(b.CachePrunes)
}

// makeRoom collects and retires as above, recording every change in
// writes. It reports false when the catalog is still over its limit: every
// record left is running, in use, or newest of its context.
func (b *ImageBuildCatalog) makeRoom(writes map[string][]byte) bool {
	if b.records() <= imageBuildRetireAt {
		return true
	}
	b.collect(writes)
	if b.records() > imageBuildRetireAt {
		b.retireOldest(writes)
	}
	return b.records() <= maxImageBuildRecords
}

func (b *ImageBuildCatalog) collect(writes map[string][]byte) {
	left := maxImageBuildCollect
	drop := func(key string) {
		writes[key] = nil
		left--
	}
	// Closed user cache prunes, oldest first.
	prunes := slices.Clone(b.CachePrunes)
	slices.SortStableFunc(prunes, func(x, y ImageBuildCachePruneRecord) int { return cmp.Compare(x.At, y.At) })
	gone := map[string]bool{}
	for _, row := range prunes {
		if left <= 0 {
			break
		}
		if row.Automatic != nil || row.Pending() {
			continue
		}
		key, err := row.recordKey()
		if err != nil {
			continue
		}
		gone[key] = true
		drop(key)
	}
	b.CachePrunes = slices.DeleteFunc(slices.Clone(b.CachePrunes), func(row ImageBuildCachePruneRecord) bool {
		key, err := row.recordKey()
		return err == nil && gone[key]
	})
	// Keyed by job id alone: a prune of any tenant naming the id keeps it.
	named := map[string]bool{}
	for _, row := range b.CachePrunes {
		named[row.Source] = true
	}
	// Closed, reclaimed uploads that never sealed a version.
	uploads := map[string]bool{}
	for _, u := range b.Uploads {
		if left <= 0 {
			break
		}
		if u.Closed && u.Version == ([32]byte{}) && u.Reclaimed != nil && u.Automatic == nil {
			uploads[u.Scope.Tenant+"/"+u.Scope.Upload] = true
			drop(buildRecordKey("upload", u.Scope.Tenant, u.Scope.Upload))
		}
	}
	// Deleted versions whose archive is reclaimed, with their deleted jobs.
	versions := map[string]bool{}
	jobs := map[string]bool{}
	for _, v := range b.Versions {
		if left <= 0 {
			break
		}
		ctx, ok := b.Context(v.Tenant, v.Context)
		if !v.Deleted || !ok || v.Number == ctx.NextVersion {
			continue
		}
		u, ok := b.Upload(v.Tenant, v.Upload)
		if !ok || !u.Closed || u.Reclaimed == nil {
			continue
		}
		var mine []string
		keep := false
		for _, j := range b.Jobs {
			spec := j.Run.Spec
			if spec.Tenant != v.Tenant || spec.Version != v.ID {
				continue
			}
			if !j.Deleted || named[spec.ID] || b.watchedCommit(j) {
				keep = true
				break
			}
			mine = append(mine, spec.ID)
		}
		if keep || len(mine)+2 > left {
			continue
		}
		versions[v.Tenant+"/"+buildVersionName(v.ID)] = true
		uploads[v.Tenant+"/"+v.Upload] = true
		drop(buildRecordKey("version", v.Tenant, buildVersionName(v.ID)))
		drop(buildRecordKey("upload", v.Tenant, v.Upload))
		for _, id := range mine {
			jobs[v.Tenant+"/"+id] = true
			drop(buildRecordKey("job", v.Tenant, id))
		}
	}
	b.Uploads = slices.DeleteFunc(slices.Clone(b.Uploads), func(u ImageBuildUploadRecord) bool { return uploads[u.Scope.Tenant+"/"+u.Scope.Upload] })
	b.Versions = slices.DeleteFunc(slices.Clone(b.Versions), func(v ImageBuildVersionRecord) bool { return versions[v.Tenant+"/"+buildVersionName(v.ID)] })
	b.Jobs = slices.DeleteFunc(slices.Clone(b.Jobs), func(j ImageBuildJobRecord) bool { return jobs[j.Run.Spec.Tenant+"/"+j.Run.Spec.ID] })
}

// watchedCommit reports an automatic job built from the commit its context
// watches now: its record keeps that commit from being built again.
func (b ImageBuildCatalog) watchedCommit(j ImageBuildJobRecord) bool {
	if j.Automatic == nil {
		return false
	}
	ctx, ok := b.Context(j.Run.Spec.Tenant, j.Run.Spec.Context.ID)
	return ok && ctx.GitObservation != nil && ctx.GitObservation.Report.Result.Commit == j.Automatic.Saved.Plan.Commit
}

// retireOldest marks the oldest finished build deleted (Retired): a live
// version that a newer live version of its context replaces, whose jobs
// have all finished and no pending cache prune names.
func (b *ImageBuildCatalog) retireOldest(writes map[string][]byte) {
	pending := map[string]bool{}
	for _, row := range b.CachePrunes {
		if row.Pending() {
			pending[row.Source] = true
		}
	}
	newest := map[string]uint64{}
	for _, v := range b.Versions {
		if !v.Deleted {
			key := v.Tenant + "/" + v.Context
			newest[key] = max(newest[key], v.Number)
		}
	}
	best := -1
	for i, v := range b.Versions {
		if v.Deleted || v.Number == newest[v.Tenant+"/"+v.Context] {
			continue
		}
		busy := false
		for _, j := range b.Jobs {
			spec := j.Run.Spec
			if spec.Tenant == v.Tenant && spec.Version == v.ID && (!j.Run.Terminal() || pending[spec.ID]) {
				busy = true
				break
			}
		}
		if busy {
			continue
		}
		if best < 0 || olderBuildVersion(v, b.Versions[best]) {
			best = i
		}
	}
	if best < 0 {
		return
	}
	versions, jobs := slices.Clone(b.Versions), slices.Clone(b.Jobs)
	staged := map[string][]byte{}
	v := &versions[best]
	v.Deleted, v.Retired = true, true
	if writeBuildRecord(staged, "version", v.Tenant, buildVersionName(v.ID), *v) != nil {
		return
	}
	for i := range jobs {
		j := &jobs[i]
		if j.Deleted || j.Run.Spec.Tenant != v.Tenant || j.Run.Spec.Version != v.ID {
			continue
		}
		j.Deleted, j.Retired = true, true
		if writeBuildRecord(staged, "job", j.Run.Spec.Tenant, j.Run.Spec.ID, *j) != nil {
			return
		}
	}
	b.Versions, b.Jobs = versions, jobs
	for key, raw := range staged {
		writes[key] = raw
	}
}

func olderBuildVersion(x, y ImageBuildVersionRecord) bool {
	if x.Origin.At != y.Origin.At {
		return x.Origin.At < y.Origin.At
	}
	if x.Tenant != y.Tenant {
		return x.Tenant < y.Tenant
	}
	if x.Context != y.Context {
		return x.Context < y.Context
	}
	return x.Number < y.Number
}
