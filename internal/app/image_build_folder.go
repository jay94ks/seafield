// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/workload"
)

// A folder build is a job input only this node holds: its run lives in memory
// and no Raft record is written. The job pipeline is the one of context
// builds; the permit its user signed stands where the Raft job's grant does.
// A build does not survive a restart: what is left of it is closed at start.

// folderQuotaWait is how long a folder build waits for CPU, memory and a
// build slot.
const folderQuotaWait = control.FolderPermitWait * time.Second

// folderRun is the run of one folder build on this node. permit is nil for a
// build an earlier process left, which may only be closed.
type folderRun struct {
	run    imagebuild.JobRun
	permit *buildpermit.Signed
}

func folderRunKey(tenant, id string) string { return tenant + "\x00" + id }

// addFolderRun registers run; false: the build ID is already running here.
func (r *Runtime) addFolderRun(run imagebuild.JobRun, permit *buildpermit.Signed) bool {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	key := folderRunKey(run.Spec.Tenant, run.Spec.ID)
	if _, busy := r.imageBuild.folderRuns[key]; busy {
		return false
	}
	if r.imageBuild.folderRuns == nil {
		r.imageBuild.folderRuns = map[string]*folderRun{}
	}
	r.imageBuild.folderRuns[key] = &folderRun{run: run, permit: permit}
	return true
}

func (r *Runtime) removeFolderRun(spec imagebuild.JobSpec) {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	delete(r.imageBuild.folderRuns, folderRunKey(spec.Tenant, spec.ID))
}

// folderRunOf returns a copy of the run of spec.
func (r *Runtime) folderRunOf(spec imagebuild.JobSpec) (folderRun, bool) {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	entry := r.imageBuild.folderRuns[folderRunKey(spec.Tenant, spec.ID)]
	if entry == nil || entry.run.Spec.Digest() != spec.Digest() {
		return folderRun{}, false
	}
	return *entry, true
}

// changeFolderRun replaces the run of spec with what change makes of it.
func (r *Runtime) changeFolderRun(spec imagebuild.JobSpec, change func(imagebuild.JobRun) (imagebuild.JobRun, error)) error {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	entry := r.imageBuild.folderRuns[folderRunKey(spec.Tenant, spec.ID)]
	if entry == nil || entry.run.Spec.Digest() != spec.Digest() {
		return imagebuild.ErrConflict
	}
	next, err := change(entry.run)
	if err != nil {
		return err
	}
	entry.run = next
	return nil
}

// folderJobWork is imageBuildJobWork for a folder build: the permit is judged
// on the current state each time.
func (r *Runtime) folderJobWork(ctx context.Context, spec imagebuild.JobSpec) (control.ImageBuildJobWork, error) {
	entry, found := r.folderRunOf(spec)
	if !found {
		return control.ImageBuildJobWork{}, imagebuild.ErrConflict
	}
	view, err := r.currentView(ctx)
	if err != nil {
		return control.ImageBuildJobWork{}, err
	}
	work := control.ImageBuildJobWork{Schema: 1, Run: entry.run, Index: view.State.Index(), Epoch: view.State.ModuleEpoch(), RootRevision: 1}
	if entry.permit == nil || entry.run.Cancel || entry.run.Terminal() {
		return work, nil
	}
	now := time.Now().Unix()
	_, judged := r.controlPolicy.FolderPermit(view.State, r.Identity.Public, now, *entry.permit)
	expired := uint64(now) >= spec.CreatedAt+spec.Policy.Seconds || now >= entry.permit.Permit.Until
	work.Blocked, work.Allowed, err = folderVerdict(expired, view.Local, judged)
	if err != nil {
		return control.ImageBuildJobWork{}, err
	}
	if judged != nil && !expired {
		slog.Warn("folder build stopped", "tenant", spec.Tenant, "build", spec.ID, "error", judged)
	}
	return work, nil
}

// folderVerdict is what a running folder build may do. A state read without
// the leader may be old: then nothing new is allowed and the build is not
// judged revoked, whatever the judgement on that state says.
func folderVerdict(expired, local bool, judged error) (blocked string, allowed bool, err error) {
	switch {
	case expired:
		return "TIMEOUT", false, nil
	case local:
		return "", false, imagebuild.ErrStorage
	}
	return "", judged == nil, nil
}

// reportFolderJob is publishImageBuildJob for a folder build.
func (r *Runtime) reportFolderJob(work control.ImageBuildJobWork, report control.ImageBuildJobReport) error {
	return r.changeFolderRun(work.Run.Spec, func(run imagebuild.JobRun) (imagebuild.JobRun, error) {
		switch report.Action {
		case "begin":
			return run.Begin(work.Run.Revision, uint64(time.Now().Unix()), report.Inputs, report.Builder, report.BuilderLocal)
		case "uncertain":
			return run.Uncertain(work.Run.Revision)
		case "complete":
			// A cancel may have arrived since work was read.
			return run.Complete(run.Revision, *report.Closure)
		}
		return run, imagebuild.ErrInvalid
	})
}

// folderBaseQuery adds to q what stands for the Raft job of a folder build:
// the permit, and the digest the build froze for the source.
func (r *Runtime) folderBaseQuery(spec imagebuild.JobSpec, q control.ImageBuildBaseQuery) (control.ImageBuildBaseQuery, error) {
	if spec.Folder == nil {
		return q, nil
	}
	entry, found := r.folderRunOf(spec)
	if !found || entry.permit == nil {
		return q, imagebuild.ErrConflict
	}
	q.Permit = entry.permit
	for _, input := range entry.run.Inputs {
		if input.Source == q.Source {
			q.Pinned = input.Image
		}
	}
	if b := entry.run.Builder; b != nil && b.Source == q.Source {
		q.Pinned = b.Image
	}
	return q, nil
}

// folderSink receives one folder and builds it.
type folderSink struct {
	r        *Runtime
	q        userauth.FolderBuildBegin
	place    control.FolderBuildPlace
	transfer *imagebuild.FolderTransfer
	pin      nodestorage.RootPin
	busy     string
	closed   bool
}

func (s *folderSink) Needs() []imagebuild.FolderNeed { return s.transfer.Needs() }
func (s *folderSink) Piece(compressed []byte) error  { return s.transfer.Piece(compressed) }

func (s *folderSink) Commit() (*imagebuild.SavedZIP, error) {
	return nil, s.transfer.Commit()
}

// Close frees the store for the next send of the repository.
func (s *folderSink) Close() {
	if s.closed {
		return
	}
	s.closed = true
	if s.transfer != nil {
		s.transfer.Close()
	}
	s.r.returnFolderPin(s.pin, s.busy)
}

func (r *Runtime) returnFolderPin(pin nodestorage.RootPin, busy string) {
	if pin.Directory != nil {
		if err := pin.Directory.Close(); err != nil {
			slog.Warn("folder build store directory not closed", "error", err)
		}
		pin.Directory = nil
	}
	if pin.Lease.Token != 0 {
		if err := r.nodeRoots.Return(pin); err != nil {
			slog.Warn("folder build store root not returned; the next send of the repository takes it over", "error", err)
		}
	}
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	delete(r.imageBuild.folderBusy, busy)
}

// openFolderSink admits list into the folder store of the build's repository.
func (r *Runtime) openFolderSink(ctx context.Context, q userauth.FolderBuildBegin, place control.FolderBuildPlace, list imagebuild.FolderList) (_ userauth.FolderSink, failure error) {
	if _, err := imagebuild.CheckFolderControls(list, q.Dockerfile); err != nil {
		return nil, err
	}
	view, err := r.currentView(ctx)
	if err != nil {
		return nil, err
	}
	roots, err := r.controlPolicy.NodeStorage(view.State)
	if err != nil {
		return nil, err
	}
	ref := place.Root.Root
	root, found := roots.Root(ref.Node, ref.ID)
	if !found || root.Draining || root.Reference(r.controlPolicy.Cluster) != ref {
		return nil, fmt.Errorf("%w: the build policy's storage root %s of node %s is gone, changed or draining", imagebuild.ErrStorage, ref.ID, ref.Node)
	}
	busy := q.Tenant + "\x00" + q.Repository
	if !r.claimFolderRepository(busy) {
		return nil, userauth.ErrFolderBusy
	}
	sink := &folderSink{r: r, q: q, place: place, busy: busy}
	defer func() {
		if failure != nil {
			sink.Close()
		}
	}()
	sink.pin, err = r.retainBuildRoot(ctx, ref, root, folderStoreConsumer(busy))
	if err != nil || sink.pin.Directory == nil {
		return nil, errors.Join(imagebuild.ErrStorage, err)
	}
	sink.transfer, err = r.imageBuild.folders.Receive(ref.ID, folderStoreBase(sink.pin), q.Tenant, q.Repository, list, place.Policy.WorkspaceBytes, place.Policy.CacheBytes)
	if err != nil {
		return nil, err
	}
	return sink, nil
}

// claimFolderRepository marks a tenant's repository as in use by a send, a
// build or the cleanup; returnFolderPin frees it.
func (r *Runtime) claimFolderRepository(busy string) bool {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	if r.imageBuild.folderBusy[busy] {
		return false
	}
	if r.imageBuild.folderBusy == nil {
		r.imageBuild.folderBusy = map[string]bool{}
	}
	r.imageBuild.folderBusy[busy] = true
	return true
}

func folderStoreConsumer(busy string) string {
	return fmt.Sprintf("folder-build/%x", sha256.Sum256([]byte(busy)))
}

// enterFolderRun joins a folder build to the workers Close waits for.
func (r *Runtime) enterFolderRun() bool {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.ctx.Err() != nil || r.imageBuild.native == nil || r.imageBuild.quota == nil {
		return false
	}
	r.wg.Add(1)
	return true
}

// folderBuildTarget is folderTarget for a folder to build.
func (r *Runtime) folderBuildTarget(q userauth.FolderBuildBegin, place control.FolderBuildPlace) (userauth.FolderTarget, string) {
	if r.imageBuild.quota == nil || r.nodeRoots == nil || r.reports == nil {
		slog.Warn("folder build refused", "tenant", q.Tenant, "build", q.ID, "reason", "this node does not run builds")
		return userauth.FolderTarget{}, "unavailable"
	}
	return userauth.FolderTarget{Limit: place.Policy.WorkspaceBytes, Open: func(ctx context.Context, list imagebuild.FolderList) (userauth.FolderSink, error) {
		sink, err := r.openFolderSink(ctx, q, place, list)
		if err != nil {
			slog.Warn("folder build send cannot start", "tenant", q.Tenant, "build", q.ID, "error", err)
			return nil, err
		}
		return sink, nil
	}}, "ok"
}

// folderSpec is the job of one committed folder.
func (r *Runtime) folderSpec(ctx context.Context, s *folderSink, permit buildpermit.Signed, at time.Time) (imagebuild.JobSpec, error) {
	view, err := r.currentView(ctx)
	if err != nil {
		return imagebuild.JobSpec{}, err
	}
	place, err := r.controlPolicy.FolderPermit(view.State, r.Identity.Public, at.Unix(), permit)
	if err != nil {
		return imagebuild.JobSpec{}, err
	}
	if place.Root != s.place.Root {
		return imagebuild.JobSpec{}, fmt.Errorf("%w: the build policy moved the builder's storage while the folder was sent", imagebuild.ErrConflict)
	}
	book, err := r.controlPolicy.ImageBuilds(view.State)
	if err != nil {
		return imagebuild.JobSpec{}, err
	}
	record, found := book.Policy(permit.Permit.Tenant)
	if !found || record.Deleted {
		return imagebuild.JobSpec{}, fmt.Errorf("%w: the tenant has no build policy", imagebuild.ErrInvalid)
	}
	registries, err := r.controlPolicy.Registries(view.State)
	if err != nil {
		return imagebuild.JobSpec{}, err
	}
	registry, found := registries.Entry(permit.Permit.Tenant, place.Policy.Registry)
	if !found || registry.Deleted {
		return imagebuild.JobSpec{}, fmt.Errorf("%w: the build policy's registry %s does not exist", imagebuild.ErrInvalid, place.Policy.Registry)
	}
	list := s.transfer.List()
	bytes, err := list.Check(place.Policy.WorkspaceBytes)
	if err != nil {
		return imagebuild.JobSpec{}, err
	}
	platforms := s.q.Platforms
	if len(platforms) == 0 {
		platforms = place.Policy.Platforms
	}
	root := place.Root.Root
	spec := imagebuild.JobSpec{
		Schema: 1, Cluster: r.controlPolicy.Cluster, Tenant: permit.Permit.Tenant, ID: permit.Permit.ID,
		Folder:  &imagebuild.FolderInput{Digest: list.Digest(), Entries: uint32(len(list)), Bytes: bytes, Root: root, Dockerfile: permit.Permit.Dockerfile, ExpandedLimit: place.Policy.WorkspaceBytes},
		Context: imagebuild.ContextSpec{Tenant: permit.Permit.Tenant, Kind: "upload", Root: root, Dockerfile: permit.Permit.Dockerfile, Repository: permit.Permit.Repository, Tags: permit.Permit.Tags, Platforms: platforms, Arguments: s.q.Arguments},
		Policy:  place.Policy, PolicyRevision: record.Revision,
		RegistryAuthority: registry.Spec.Authority, RegistryGeneration: registry.Generation, RegistrySpec: registry.Spec.Digest(),
		CreatedAt: uint64(at.Unix()),
	}
	if err := spec.Validate(); err != nil {
		return imagebuild.JobSpec{}, fmt.Errorf("%w: the build's inputs do not fit the tenant's build policy", err)
	}
	return spec, nil
}

// Run builds the committed folder. ctx ends when the client is gone, which
// cancels the build unless its image is already being published.
func (s *folderSink) Run(ctx context.Context, permit buildpermit.Signed, report func(userauth.FolderBuildReply)) imagebuild.JobResult {
	r := s.r
	tenant, id := permit.Permit.Tenant, permit.Permit.ID
	fail := func(code string, err error) imagebuild.JobResult {
		slog.Warn("folder build refused", "tenant", tenant, "build", id, "code", code, "error", err)
		return imagebuild.JobResult{Code: code, Reason: imageBuildReason(err)}
	}
	if !r.enterFolderRun() {
		return fail("STORAGE_UNAVAILABLE", errors.New("this server is not running builds"))
	}
	defer r.wg.Done()
	wait, stop := context.WithCancel(ctx)
	defer stop()
	defer context.AfterFunc(r.ctx, stop)()
	need := workload.Resources{CPU: uint64(s.place.Policy.CPUMillis) * 1_000_000, Memory: uint64(s.place.Policy.MemoryBytes)}
	release, err := r.imageBuild.quota.Acquire(wait, tenant, need, folderQuotaWait, func(reason string) {
		report(userauth.FolderBuildReply{Code: "waiting", Reason: reason, Limit: control.FolderPermitWait})
	})
	switch {
	case ctx.Err() != nil:
		if release != nil {
			release()
		}
		return fail("CANCELLED", ctx.Err())
	case errors.Is(err, imagebuild.ErrBuildWait):
		return fail("TIMEOUT", err)
	case err != nil:
		return fail("BUILD_FAILED", err)
	}
	defer release()
	spec, err := r.folderSpec(wait, s, permit, time.Now())
	if err != nil {
		if errors.Is(err, control.ErrBuildPermit) {
			return fail("PERMISSION_REVOKED", err)
		}
		return fail("BUILD_FAILED", err)
	}
	if _, err := r.imageBuild.native.Record(spec); !errors.Is(err, imagebuild.ErrNativeMissing) {
		return fail("CONFLICT", errors.Join(errors.New("this build was already run; send it again as a new one"), err))
	}
	run, err := imagebuild.NewJob(spec)
	if err != nil {
		return fail("BUILD_FAILED", err)
	}
	if !r.addFolderRun(run, &permit) {
		return fail("CONFLICT", errors.New("a build with this ID is running"))
	}
	r.setFolderSink(spec, s)
	defer r.setFolderSink(spec, nil)
	defer r.removeFolderRun(spec)
	return r.followFolderBuild(ctx, spec, report)
}

// setFolderSink holds the received folder of a running build; nil drops it.
func (r *Runtime) setFolderSink(spec imagebuild.JobSpec, s *folderSink) {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	key := folderRunKey(spec.Tenant, spec.ID)
	if s == nil {
		delete(r.imageBuild.folderSinks, key)
		return
	}
	if r.imageBuild.folderSinks == nil {
		r.imageBuild.folderSinks = map[string]*folderSink{}
	}
	r.imageBuild.folderSinks[key] = s
}

// followFolderBuild runs the job until it is closed or this server stops,
// reporting its log.
func (r *Runtime) followFolderBuild(ctx context.Context, spec imagebuild.JobSpec, report func(userauth.FolderBuildReply)) imagebuild.JobResult {
	done := make(chan struct{})
	go func() {
		defer close(done)
		last := ""
		for r.ctx.Err() == nil {
			err := r.consumeImageBuildJob(r.ctx, spec)
			if record, cause := r.imageBuild.native.Record(spec); cause == nil && record.Completion != nil {
				return
			}
			if err != nil && err.Error() != last {
				last = err.Error()
				slog.Info("folder build goes on", "tenant", spec.Tenant, "build", spec.ID, "waiting", last)
			}
			select {
			case <-r.ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}()
	var offset uint32
	logs := func() {
		for {
			page, err := imagebuild.ReadNativeLogs(r.reports, spec, offset, imagebuild.MaxLogPageBytes)
			if err != nil || len(page.Data) == 0 {
				return
			}
			report(userauth.FolderBuildReply{Code: "log", Data: page.Data})
			offset = page.Next
		}
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	gone := ctx.Done()
	for {
		select {
		case <-tick.C:
			logs()
		case <-gone:
			gone = nil
			r.cancelFolderRun(spec)
		case <-done:
			logs()
			record, err := r.imageBuild.native.Record(spec)
			if err != nil || record.Completion == nil {
				return imagebuild.JobResult{Code: "BUILD_FAILED", Reason: "the builder server stopped"}
			}
			return record.Completion.Result
		}
	}
}

// cancelFolderRun stops a build whose client is gone. A publication that
// started is left to finish.
func (r *Runtime) cancelFolderRun(spec imagebuild.JobSpec) {
	if record, err := r.imageBuild.native.Record(spec); err == nil && record.Publication != nil {
		slog.Info("folder build's client is gone while the image is published; publishing goes on", "tenant", spec.Tenant, "build", spec.ID)
		return
	}
	err := r.changeFolderRun(spec, func(run imagebuild.JobRun) (imagebuild.JobRun, error) {
		return run.RequestCancel(run.Revision)
	})
	if err != nil {
		slog.Info("folder build not cancelled: it is closed already", "tenant", spec.Tenant, "build", spec.ID, "error", err)
	}
}

// folderSinkOf is the received folder of a running build.
func (r *Runtime) folderSinkOf(spec imagebuild.JobSpec) (*folderSink, error) {
	r.imageBuild.folderMu.Lock()
	defer r.imageBuild.folderMu.Unlock()
	s := r.imageBuild.folderSinks[folderRunKey(spec.Tenant, spec.ID)]
	if s == nil {
		return nil, imagebuild.ErrStorage
	}
	return s, nil
}

// openFolderQuota starts the admission of this node's folder builds.
func (r *Runtime) openFolderQuota() {
	r.imageBuild.slots = r.newBuildSlots()
	r.imageBuild.quota = imagebuild.NewFolderQuota(func(tenant string) (imagebuild.FolderQuotaView, error) {
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
		defer cancel()
		view, err := r.currentView(ctx)
		if err != nil || view.Local {
			return imagebuild.FolderQuotaView{}, errors.Join(errors.New("the cluster state is not current"), err)
		}
		return folderQuotaView(r.controlPolicy, view.State, r.rootNode, tenant)
	}, r.imageBuild.slots.claim)
}

// closeFolderLeftovers closes the folder builds an earlier process left,
// releases the build slots it held, then opens the admission of new builds.
// One that cannot be closed is tried again each minute; while its container
// exists its CPU, memory and a build slot stay counted.
func (r *Runtime) closeFolderLeftovers(records []imagebuild.NativeRecord) {
	type kept struct {
		spec imagebuild.JobSpec
		slot chan func()
	}
	var keeps []kept
	tenants := map[string]bool{}
	defer func() {
		if !releaseBuildSlots(r.ctx, r.imageBuild.slots.release, func() ([]string, error) { return r.builderTenants(tenants) }, 2*time.Second) {
			return
		}
		for _, k := range keeps {
			free, ok, err := r.imageBuild.slots.claim(r.ctx, k.spec.Tenant, int(k.spec.Policy.Concurrency))
			if !ok {
				slog.Warn("a leftover build container has no build slot", "tenant", k.spec.Tenant, "build", k.spec.ID, "error", err)
				free = func() {}
			}
			k.slot <- free
		}
		r.imageBuild.quota.Ready()
	}()
	for _, record := range records {
		spec := record.Spec
		if spec.Folder == nil {
			continue
		}
		tenants[spec.Tenant] = true
		if record.Completion != nil {
			continue
		}
		run := imagebuild.JobRun{Spec: spec, Revision: max(record.Revision, 1), Phase: "unknown", Cancel: true}
		if !r.addFolderRun(run, nil) {
			continue
		}
		err := r.closeFolderLeftover(record)
		if err == nil {
			r.removeFolderRun(spec)
			continue
		}
		release := func() {}
		var slot chan func()
		if latest, cause := r.imageBuild.native.Record(spec); cause != nil || latest.NativeID != "" && !latest.Removed {
			need := workload.Resources{CPU: uint64(spec.Policy.CPUMillis) * 1_000_000, Memory: uint64(spec.Policy.MemoryBytes)}
			release = r.imageBuild.quota.Keep(spec.Tenant, need, err)
			slot = make(chan func(), 1)
			keeps = append(keeps, kept{spec: spec, slot: slot})
		} else {
			slog.Warn("leftover folder build not closed yet", "tenant", spec.Tenant, "build", spec.ID, "error", err)
		}
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			for {
				select {
				case <-r.ctx.Done():
					return
				case <-time.After(time.Minute):
				}
				if err := r.closeFolderLeftover(record); err == nil {
					r.removeFolderRun(spec)
					release()
					if slot != nil {
						select {
						case free := <-slot:
							free()
						case <-r.ctx.Done():
						}
					}
					return
				}
			}
		}()
	}
}

func (r *Runtime) closeFolderLeftover(record imagebuild.NativeRecord) error {
	ctx, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	spec := record.Spec
	latest, err := r.imageBuild.native.Record(spec)
	if err != nil {
		return err
	}
	if latest.Completion != nil {
		return r.completeImageBuild(ctx, r.imageBuild.native, spec, latest.Completion.Result)
	}
	if latest.Publication != nil {
		if published, err := r.imageBuild.native.PublicationResult(spec); err == nil {
			return r.finishImageBuild(ctx, spec, published)
		} else if !errors.Is(err, reconcile.ErrPending) {
			return err
		}
		return r.closeImageBuildNative(spec)
	}
	result := imagebuild.JobResult{Code: "BUILD_FAILED", Reason: "the builder server restarted"}
	if latest.Outcome != nil {
		result = *latest.Outcome
	}
	return r.finishImageBuild(ctx, spec, result)
}
