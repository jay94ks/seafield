// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// clusterImages is this node's cluster image store and its merge job
// (devel/design/cluster-images.md step 2b-2). With merging on, the node
// makes the store under its default storage root and reports it; once the
// volume book has it, the store is opened before the registries and every
// registry of this node reads its shared blobs through it. The merge pass
// runs beside the reconcile loop: it releases the references of registries
// that are gone, settles each registry's references once after the store
// opens, and moves blobs that two or more registries hold into the store.
// With merging off nothing new is merged, and what was merged is still
// served.
type clusterImages struct {
	mu         sync.Mutex
	shared     *registry.SharedBlobs
	scope      volumes.Scope
	busy       bool
	last       time.Time
	reconciled map[string]bool
	blocked    string
	// refused is the state a committed refusal of the "ready" report was
	// judged on. The reducer reads only these books, so the same report
	// would be refused again: it is not resent until one of them changes.
	// Each resend was a Raft entry, about one every 30 s on an idle lab
	// (2026-11-30).
	refused *clusterImagesGate
}

// clusterImagesGate is what the "ready" reducer depends on: the volume book,
// node storage roots, the image merge setting, members (work owner) and
// the module epoch.
type clusterImagesGate struct {
	volumes, storage, merge, members, epoch uint64
}

func clusterImagesGateOf(s state.State) clusterImagesGate {
	return clusterImagesGate{
		volumes: s.Object(control.VolumesKey).Revision,
		storage: s.Object(control.NodeStorageKey).Revision,
		merge:   s.Object(control.ImageMergeKey).Revision,
		members: s.Object(control.MembersKey).Revision,
		epoch:   s.ModuleEpoch(),
	}
}

// clusterImagesID is the store's Volume ID: one store per server.
const clusterImagesID = "blobs"

// clusterImagesStep rounds a store's reservation up, so a few new blobs do
// not each need a resize.
const clusterImagesStep = 256 << 20

// clusterImagesEvery is the shortest time between two merge passes.
const clusterImagesEvery = time.Minute

var clusterImagesLimits = registry.SharedLimits{Records: 1 << 18, Refs: 4096}

func clusterImagesConsumer(s volumes.Scope) string { return volumes.ClusterImagesNativeKey(s) }

// sharedImages is the open store, or nil.
func (r *Runtime) sharedImages() *registry.SharedBlobs {
	r.images.mu.Lock()
	defer r.images.mu.Unlock()
	return r.images.shared
}

func (r *Runtime) clusterImagesBlocked(reason string) {
	r.images.mu.Lock()
	same := r.images.blocked == reason
	r.images.blocked = reason
	r.images.mu.Unlock()
	if !same && reason != "" {
		logsub.Warnf(logsub.Registry, "cluster images: %s", reason)
	}
}

// selfDefaultRoot is this node's default storage root.
func (r *Runtime) selfDefaultRoot(view cluster.View) (nodestorage.Root, bool) {
	roots, err := r.controlPolicy.NodeStorage(view.State)
	if err != nil || r.commandIdentity() == nil {
		return nodestorage.Root{}, false
	}
	for _, root := range roots.Roots() {
		if root.Definition.Key == r.commandIdentity().Public && root.Definition.ID == nodestorage.DefaultRootID {
			return root, true
		}
	}
	return nodestorage.Root{}, false
}

// reconcileClusterImages runs before the registries step, so a registry
// opened in the same pass already has the store.
func (r *Runtime) reconcileClusterImages(ctx context.Context, view cluster.View) error {
	if r.nodeRoots == nil || r.commandIdentity() == nil || r.historicalOwner {
		return nil
	}
	root, ok := r.selfDefaultRoot(view)
	if !ok {
		return nil
	}
	node := root.Definition.Node
	vols, err := r.controlPolicy.Volumes(view.State)
	if err != nil {
		return err
	}
	on := r.controlPolicy.ImageMergeEnabled(view.State, node)
	store, has := vols.ClusterImages(node)
	if !has {
		if r.sharedImages() != nil {
			// The book no longer has it ("removed" was applied): stop serving it.
			return r.closeClusterImages()
		}
		if !on {
			return nil
		}
		return r.createClusterImages(ctx, view, root, node)
	}
	if err = r.openClusterImages(store); err != nil {
		r.clusterImagesBlocked("open " + store.Scope.Key() + ": " + err.Error())
		return err
	}
	r.attachClusterImages()
	// Off still releases and discards; only merging waits for on.
	r.startImageMerge(node, on)
	return nil
}

// createClusterImages makes the empty store directory under the default
// root, holding a root pin for the store's life, and reports it ready with
// no reservation yet: the first merge asks for room.
func (r *Runtime) createClusterImages(ctx context.Context, view cluster.View, root nodestorage.Root, node string) error {
	if root.Attestation == nil || root.Draining || root.Closed != nil {
		r.clusterImagesBlocked("default storage root of " + node + " is not open")
		return nil
	}
	gate := clusterImagesGateOf(view.State)
	r.images.mu.Lock()
	refused := r.images.refused != nil && *r.images.refused == gate
	r.images.mu.Unlock()
	if refused {
		return nil
	}
	scope := volumes.Scope{Cluster: r.controlPolicy.Cluster, Images: node, ID: clusterImagesID, Generation: 1}
	ready, err := r.prepareClusterImages(ctx, root, scope)
	if err != nil {
		r.clusterImagesBlocked("prepare " + scope.Key() + ": " + err.Error())
		return err
	}
	// A store another cluster left at this path is not ours to record: the
	// book would then name that very directory.
	if err := registry.CheckSharedOwner(ready.Fixed.Path, registry.SharedScope{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: r.commandIdentity().Public}); err != nil {
		r.clusterImagesBlocked("prepare " + scope.Key() + ": " + err.Error())
		return nil
	}
	if why := r.controlPolicy.ClusterImagesReadyRefusal(view.State, scope, ready, 0); why != "" {
		// It would be refused: say why, and spend no Raft entry on it.
		r.clusterImagesBlocked("ready report for " + scope.Key() + " would be refused: " + why)
		return nil
	}
	report := control.VolumeImagesReport{Operation: "cluster-images", Schema: 1, Action: "ready", Scope: scope, Epoch: view.State.ModuleEpoch(), RootRevision: view.State.Object(control.VolumesKey).Revision, At: time.Now().Unix(), Ready: &ready}
	report.Signature = r.sign(control.VolumeImagesReportBytes(report))
	if reply, err := r.report(ctx, "volume-images-report", report, errClusterImagesRefused); err != nil {
		if errors.Is(err, errClusterImagesRefused) && reply.Committed != nil {
			err = fmt.Errorf("%w (%s)", err, reportCodeName(reply.Committed.Result.Code))
			r.images.mu.Lock()
			r.images.refused = &gate
			r.images.mu.Unlock()
		}
		r.clusterImagesBlocked("ready report for " + scope.Key() + ": " + err.Error())
		return err
	}
	r.images.mu.Lock()
	r.images.refused = nil
	r.images.mu.Unlock()
	r.clusterImagesBlocked("")
	return nil
}

var errClusterImagesRefused = errors.New("cluster images report refused")

// reportCodeName names a refusal in the node log.
func reportCodeName(c state.Code) string {
	switch c {
	case state.ConditionFailed:
		return "condition-failed"
	case state.Invalid:
		return "invalid"
	case state.RequestConflict:
		return "request-conflict"
	case state.Forbidden:
		return "forbidden"
	case state.Expired:
		return "expired"
	case state.LedgerFull:
		return "ledger-full"
	}
	return fmt.Sprint("code-", uint8(c))
}

// prepareClusterImages pins the default root for the store and signs its
// directory. Repeating it after a crash finds the recorded pin and the
// same directory.
func (r *Runtime) prepareClusterImages(ctx context.Context, root nodestorage.Root, scope volumes.Scope) (volumes.NativeReady, error) {
	ref := root.Reference(r.controlPolicy.Cluster)
	consumer := clusterImagesConsumer(scope)
	_, recorded, err := r.nodeRoots.RecordedPin(ref, consumer)
	if err != nil {
		return volumes.NativeReady{}, err
	}
	var pin nodestorage.RootPin
	if recorded {
		pin, err = r.nodeRoots.OpenRecordedPin(ref, consumer)
	} else if err = r.nodeRoots.Desired(root); err == nil {
		pin, err = r.nodeRoots.Pin(ctx, root, consumer)
	}
	if pin.Directory != nil {
		defer pin.Directory.Close()
	}
	if err != nil {
		return volumes.NativeReady{}, err
	}
	rootPath := root.Attestation.Root.Path
	full := volumes.ClusterImagesPath(rootPath, scope)
	rel := strings.TrimPrefix(full, rootPath+"/")
	if full == "" || rel == full {
		return volumes.NativeReady{}, volumes.ErrNativeVolume
	}
	base, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", pin.Directory.FD()))
	if err != nil {
		return volumes.NativeReady{}, err
	}
	err = base.MkdirAll(rel, 0700)
	_ = base.Close()
	if err != nil {
		return volumes.NativeReady{}, err
	}
	leaf, err := nodestorage.OpenWithin(pin.Directory, full)
	if err != nil {
		return volumes.NativeReady{}, err
	}
	defer leaf.Close()
	fixed := nodestorage.FixedDirectory{Root: *root.Attestation, RootDirectory: pin.Directory.Identity(), Path: full, Directory: leaf.Identity()}
	key := r.commandIdentity().Public
	ready := volumes.NativeReady{Schema: 1, Spec: volumes.ClusterImagesSpec(scope, key), Generation: scope.Generation, Owner: volumes.Owner{Node: scope.Images, Key: key, Native: volumes.ClusterImagesNativeName(scope)}, Fixed: &fixed}
	ready.Signature = r.sign(volumes.NativeReadyBytes(ready))
	if err = ready.Verify(); err != nil {
		return volumes.NativeReady{}, err
	}
	return ready, nil
}

// openClusterImages opens the store the book records, once, after checking
// that the directory is still the one the node signed.
func (r *Runtime) openClusterImages(store control.ClusterImagesStore) error {
	r.images.mu.Lock()
	defer r.images.mu.Unlock()
	if r.images.shared != nil {
		if r.images.scope != store.Scope {
			return volumes.ErrNativeVolume
		}
		return nil
	}
	fixed := store.Native.Fixed
	if fixed == nil || store.Native.Owner.Key != r.commandIdentity().Public {
		return volumes.ErrNativeVolume
	}
	dir, err := nodestorage.OpenDirectory(fixed.Path)
	if err != nil {
		return err
	}
	same := nodestorage.SameDisk(dir.Identity(), fixed.Directory) == nil
	_ = dir.Close()
	if !same {
		return volumes.ErrNativeVolume
	}
	shared, err := registry.OpenShared(r.ctx, fixed.Path, registry.SharedScope{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: r.commandIdentity().Public}, clusterImagesLimits)
	if err != nil {
		return err
	}
	r.images.shared, r.images.scope, r.images.reconciled, r.images.blocked = shared, store.Scope, map[string]bool{}, ""
	return nil
}

// attachClusterImages gives the store to registries that opened before it.
func (r *Runtime) attachClusterImages() {
	shared := r.sharedImages()
	if shared == nil {
		return
	}
	r.registry.mu.Lock()
	defer r.registry.mu.Unlock()
	for key, live := range r.registry.sessions {
		if live == nil || live.store == nil || live.store.Blobs == nil {
			continue
		}
		if err := live.store.Blobs.AttachShared(shared); err != nil && !errors.Is(err, registry.ErrStorage) {
			logsub.Warnf(logsub.Registry, "cluster images: attach %s: %v", key, err)
		}
	}
}

func (r *Runtime) closeClusterImages() error {
	r.images.mu.Lock()
	shared := r.images.shared
	r.images.shared, r.images.scope, r.images.reconciled = nil, volumes.Scope{}, nil
	r.images.mu.Unlock()
	return shared.Close()
}

// startImageMerge starts one merge pass unless one runs or ran within
// clusterImagesEvery.
func (r *Runtime) startImageMerge(node string, on bool) {
	r.images.mu.Lock()
	if r.images.busy || r.images.shared == nil || time.Since(r.images.last) < clusterImagesEvery {
		r.images.mu.Unlock()
		return
	}
	r.images.busy, r.images.last = true, time.Now()
	shared := r.images.shared
	r.images.mu.Unlock()
	go func() {
		defer func() {
			r.images.mu.Lock()
			r.images.busy = false
			r.images.mu.Unlock()
		}()
		if err := r.imageMergePass(r.ctx, node, shared, on); err != nil && r.ctx.Err() == nil {
			logsub.Warnf(logsub.Registry, "cluster images: merge pass: %v", err)
		}
	}()
}

// imageMergePass is one pass of the merge job.
func (r *Runtime) imageMergePass(ctx context.Context, node string, shared *registry.SharedBlobs, on bool) error {
	var holders []registry.MergeHolder
	keep := map[string]bool{}
	r.registry.mu.Lock()
	loaded := r.registry.records != nil && !r.registry.failed.Load()
	for _, row := range r.registry.records {
		keep[registry.SharedOwner(registry.Scope{Tenant: row.Spec.Tenant, Registry: row.Spec.ID})] = true
	}
	for key, live := range r.registry.sessions {
		if live != nil && live.store != nil && live.store.Blobs != nil {
			holders = append(holders, registry.MergeHolder{Key: key, Blobs: live.store.Blobs})
		}
	}
	r.registry.mu.Unlock()
	slices.SortFunc(holders, func(a, b registry.MergeHolder) int { return strings.Compare(a.Key, b.Key) })

	// A deleted registry's data and markers are gone; only its references
	// are left to release.
	if loaded {
		if n, err := shared.ReleaseGone(ctx, func(owner string) bool { return keep[owner] }); err != nil {
			return err
		} else if n > 0 {
			logsub.Infof(logsub.Registry, "cluster images: released %d references of deleted registries", n)
		}
	}
	// Blobs no registry refers to go after their grace (cluster images
	// step 3); a digest pushed again before that only gets its references back.
	if got, err := shared.Discard(ctx, time.Now(), registry.DiscardGrace, nil); err != nil {
		return err
	} else if got.Blobs > 0 {
		logsub.Infof(logsub.Registry, "cluster images: discarded %d unreferenced blobs (%d bytes) after %s", got.Blobs, got.Bytes, registry.DiscardGrace)
	}
	if !on {
		return nil
	}

	// Each registry settles a Share or Unshare a crash cut short, once per
	// store open, before it shares anything.
	var ready []registry.MergeHolder
	for _, h := range holders {
		r.images.mu.Lock()
		done := r.images.reconciled[h.Key]
		r.images.mu.Unlock()
		if !done {
			if err := h.Blobs.ReconcileShared(ctx); err != nil {
				continue // closed or without the store: next pass
			}
			r.images.mu.Lock()
			if r.images.reconciled != nil {
				r.images.reconciled[h.Key] = true
			}
			r.images.mu.Unlock()
		}
		ready = append(ready, h)
	}

	plan := registry.PlanMerge(ctx, ready, shared)
	if len(plan) == 0 {
		return nil
	}
	plan, err := r.reserveImageMerge(ctx, node, shared, plan)
	if err != nil {
		return err
	}
	moved := 0
	for _, p := range plan {
		for _, h := range p.Holders {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !r.registryMergeable(h.Key) {
				continue // stopping: its Volume must stay whole
			}
			if err := h.Blobs.Share(ctx, p.Digest); err != nil {
				logsub.Warnf(logsub.Registry, "cluster images: share %s from %s: %v", p.Digest, h.Key, err)
				continue
			}
			moved++
		}
	}
	if moved > 0 {
		logsub.Infof(logsub.Registry, "cluster images: merged %d blob copies into %d shared blobs", moved, len(plan))
	}
	return nil
}

// reserveImageMerge grows the store's reservation to cover the plan's new
// bytes. On a refusal (root limit), the plan keeps only what fits the
// current reservation: blobs the store already has, then new ones in order.
func (r *Runtime) reserveImageMerge(ctx context.Context, node string, shared *registry.SharedBlobs, plan []registry.MergeItem) ([]registry.MergeItem, error) {
	view, err := r.Engine().Read(ctx, false)
	if err != nil {
		return nil, err
	}
	vols, err := r.controlPolicy.Volumes(view.State)
	if err != nil {
		return nil, err
	}
	store, ok := vols.ClusterImages(node)
	if !ok {
		return nil, nil
	}
	used := uint64(max(shared.Bytes(), 0))
	need := used
	for _, p := range plan {
		if !p.Held {
			need += uint64(p.Size)
		}
	}
	capacity := store.CapacityBytes
	if need > capacity && r.controlPolicy.ImageMergeEnabled(view.State, node) {
		want := (need + clusterImagesStep - 1) / clusterImagesStep * clusterImagesStep
		report := control.VolumeImagesReport{Operation: "cluster-images", Schema: 1, Action: "resize", Scope: store.Scope, Epoch: view.State.ModuleEpoch(), RootRevision: view.State.Object(control.VolumesKey).Revision, At: time.Now().Unix(), CapacityBytes: want}
		report.Signature = r.sign(control.VolumeImagesReportBytes(report))
		if _, err := r.report(ctx, "volume-images-report", report, errClusterImagesRefused); err == nil {
			capacity = want
			r.clusterImagesBlocked("")
		} else {
			r.clusterImagesBlocked(fmt.Sprintf("growing %s to %d bytes: %v; merging only what fits %d bytes", store.Scope.Key(), want, err, capacity))
		}
	}
	if need <= capacity {
		return plan, nil
	}
	var fits []registry.MergeItem
	for _, p := range plan {
		if p.Held {
			fits = append(fits, p)
		} else if used+uint64(p.Size) <= capacity {
			used += uint64(p.Size)
			fits = append(fits, p)
		}
	}
	return fits, nil
}

// fillSharedBlobs fills a stopping registry's shared blobs back into its own
// Volume while it still holds the writer (cluster images step 3c): once its
// consumer is released, the Volume may be moved, backed up or archived, and
// those copies take only the Volume. Shutting sfcd down releases no
// consumer and does not come here. A blob that does not fit stays shared;
// the cold-export check then holds the copy back with the reason.
func (r *Runtime) fillSharedBlobs(ctx context.Context, row registryOwnerRecord) {
	live := r.registry.sessions[row.Spec.Key()]
	if live == nil || live.store == nil || live.store.Blobs == nil {
		return
	}
	n, err := live.store.Blobs.UnshareAll(ctx)
	if err != nil {
		logsub.Warnf(logsub.Registry, "cluster images: registry %s/%s keeps shared blobs after filling %d: %v", row.Spec.Tenant, row.Spec.ID, n, err)
	} else if n > 0 {
		logsub.Infof(logsub.Registry, "cluster images: registry %s/%s filled %d shared blobs back before stopping", row.Spec.Tenant, row.Spec.ID, n)
	}
}

// registryMergeable is whether the registry under key is serving: one that
// is stopping fills its shared blobs back, so nothing new is shared into it.
func (r *Runtime) registryMergeable(key string) bool {
	r.registry.mu.Lock()
	defer r.registry.mu.Unlock()
	row, ok := r.registry.records[key]
	return ok && row.Phase == "serving"
}

// registrySharedCheck is the cold-export check of registry Volumes: their
// data root holds the registry's "registry" store directory.
func registrySharedCheck(_ volumes.Scope, root *os.Root) error {
	dir, err := root.OpenRoot("registry")
	if errors.Is(err, os.ErrNotExist) {
		return nil // never started: nothing to fill
	}
	if err != nil {
		return err
	}
	defer dir.Close()
	return registry.CheckNoSharedMarkers(dir)
}

func init() { volumes.SetSharedCheck(registrySharedCheck) }
