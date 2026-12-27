// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/userauth"
)

// A context ZIP arrives over the folder transfer into a temporary store under
// the context's storage root, is kept as a sealed archive and published by the
// sender. The plan is recorded before the bytes, and the archive's root pin is
// held from then until the archive or the abandoned send is collected.
// The image build gate is held only to judge and to record; the file work of a
// save runs outside it and is marked in zipSends, which collection skips.
const (
	zipSaveSeconds      = imagebuild.MaxUploadLifetime - 600
	zipPartialGraceTime = 3600
	// zipSendSeconds is how long one send may take; a recorded plan with less
	// life left is planned anew.
	zipSendSeconds = 3600
)

func zipSendKey(tenant, id string) string { return tenant + "\x00" + id }

// startZIPSend marks a send; false: the ID is already being sent.
func (r *Runtime) startZIPSend(tenant, id string) bool {
	r.imageBuild.zipMu.Lock()
	defer r.imageBuild.zipMu.Unlock()
	if _, busy := r.imageBuild.zipSends[zipSendKey(tenant, id)]; busy {
		return false
	}
	if r.imageBuild.zipSends == nil {
		r.imageBuild.zipSends = map[string]bool{}
	}
	r.imageBuild.zipSends[zipSendKey(tenant, id)] = false
	return true
}

func (r *Runtime) setZIPSendStored(tenant, id string, stored bool) {
	r.imageBuild.zipMu.Lock()
	defer r.imageBuild.zipMu.Unlock()
	r.imageBuild.zipSends[zipSendKey(tenant, id)] = stored
}

func (r *Runtime) endZIPSend(tenant, id string) {
	r.imageBuild.zipMu.Lock()
	defer r.imageBuild.zipMu.Unlock()
	delete(r.imageBuild.zipSends, zipSendKey(tenant, id))
}

func (r *Runtime) zipSending(tenant, id string) bool {
	r.imageBuild.zipMu.Lock()
	defer r.imageBuild.zipMu.Unlock()
	_, busy := r.imageBuild.zipSends[zipSendKey(tenant, id)]
	return busy
}

// zipStored reports a send whose bytes a folder store counts.
func (r *Runtime) zipStored(tenant, id string) bool {
	r.imageBuild.zipMu.Lock()
	defer r.imageBuild.zipMu.Unlock()
	return r.imageBuild.zipSends[zipSendKey(tenant, id)]
}

// zipStoreKey names the temporary store of one send; no repository name can
// collide with it.
func zipStoreKey(context, id string) string { return "\x00zip/" + context + "/" + id }

// folderStoreBase is where the folder stores of a pinned storage root live.
func folderStoreBase(pin nodestorage.RootPin) string {
	return fmt.Sprintf("/proc/self/fd/%d/folders", pin.Directory.FD())
}

func zipLog(tenant, context, id, reason string, err error) {
	slog.Warn("context ZIP refused", "tenant", tenant, "context", context, "upload", id, "reason", reason, "error", err)
}

// folderTarget is Service.FolderBuilds.
func (r *Runtime) folderTarget(_ context.Context, session access.Session, q userauth.FolderBuildBegin, place control.FolderBuildPlace) (userauth.FolderTarget, string) {
	if q.Context == "" {
		return r.folderBuildTarget(q, place)
	}
	if r.nodeRoots == nil || r.reports == nil || r.imageBuild.folders == nil {
		zipLog(q.Tenant, q.Context, q.ID, "this node does not keep build data", nil)
		return userauth.FolderTarget{}, "unavailable"
	}
	return userauth.FolderTarget{Limit: imagebuild.MaxZIPBytes, Open: func(ctx context.Context, list imagebuild.FolderList) (userauth.FolderSink, error) {
		sink, err := r.openZIPSink(ctx, session, q, place, list)
		if err != nil {
			zipLog(q.Tenant, q.Context, q.ID, "the send cannot start", err)
			return nil, err
		}
		return sink, nil
	}}, "ok"
}

type zipSink struct {
	r    *Runtime
	q    userauth.FolderBuildBegin
	plan imagebuild.ZIPSavePlan
	pin  nodestorage.RootPin
	// transfer is nil when the ZIP is already kept and no bytes are asked for.
	transfer *imagebuild.FolderTransfer
	closed   bool
}

func (s *zipSink) Needs() []imagebuild.FolderNeed {
	if s.transfer == nil {
		return nil
	}
	return s.transfer.Needs()
}

func (s *zipSink) Piece(compressed []byte) error {
	if s.transfer == nil {
		return imagebuild.ErrInvalid
	}
	return s.transfer.Piece(compressed)
}

func (s *zipSink) Close() {
	if !s.closed {
		s.closed = true
		defer s.r.endZIPSend(s.q.Tenant, s.q.ID)
	}
	if s.transfer != nil {
		s.transfer.Close()
	}
	if s.pin.Directory != nil {
		_ = s.pin.Directory.Close()
		s.pin.Directory = nil
	}
}

// lockImageBuildData holds the runtime open and the native build data gate.
func (r *Runtime) lockImageBuildData() (func(), error) {
	r.life.RLock()
	if r.closed || r.ctx.Err() != nil {
		r.life.RUnlock()
		return nil, imagebuild.ErrStorage
	}
	r.imageBuild.mu.Lock()
	return func() {
		r.imageBuild.mu.Unlock()
		r.life.RUnlock()
	}, nil
}

// zipCatalog is the current catalog of build contexts and storage roots.
func (r *Runtime) zipCatalog(ctx context.Context) (book control.ImageBuildCatalog, roots rootLookup, err error) {
	if r.imageBuild.zipJudge != nil {
		return r.imageBuild.zipJudge(ctx)
	}
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return book, roots, errors.Join(imagebuild.ErrStorage, err)
	}
	if book, err = r.controlPolicy.ImageBuilds(view.State); err != nil {
		return book, roots, err
	}
	catalog, err := r.controlPolicy.NodeStorage(view.State)
	return book, catalog.Root, err
}

// zipContext is the upload context on this node's storage and its policy.
func (r *Runtime) zipContext(book control.ImageBuildCatalog, tenant, id string) (control.ImageBuildContextRecord, control.ImageBuildPolicyRecord, error) {
	record, found := book.Context(tenant, id)
	policy, configured := book.Policy(tenant)
	if !found || !configured || record.Deleted || policy.Deleted || record.Spec.Kind != "upload" || !record.Spec.Under(policy.Spec) || record.Spec.Root.Key != r.Identity.Public {
		return record, policy, fmt.Errorf("%w: no upload context on this node's storage", userauth.ErrUploadContext)
	}
	return record, policy, nil
}

// zipOutdated reports that a ZIP saved under plan can no longer be published.
func zipOutdated(plan imagebuild.ZIPSavePlan, record control.ImageBuildContextRecord, policy control.ImageBuildPolicyRecord, now uint64) bool {
	return record.Revision != plan.ContextRevision || policy.Revision != plan.PolicyRevision || now >= plan.ExpiresAt
}

func (r *Runtime) openZIPSink(ctx context.Context, session access.Session, q userauth.FolderBuildBegin, place control.FolderBuildPlace, list imagebuild.FolderList) (_ *zipSink, failure error) {
	if !r.startZIPSend(q.Tenant, q.ID) {
		return nil, fmt.Errorf("%w: the upload ID is being sent", imagebuild.ErrFolderBusy)
	}
	sink := &zipSink{r: r, q: q}
	defer func() {
		if failure != nil {
			sink.Close()
		}
	}()
	unlock, err := r.lockImageBuildData()
	if err != nil {
		return nil, err
	}
	defer unlock()
	book, roots, err := r.zipCatalog(ctx)
	if err != nil {
		return nil, err
	}
	record, policy, err := r.zipContext(book, q.Tenant, q.Context)
	if err != nil {
		return nil, err
	}
	if record.Spec.Root != place.Root.Root {
		return nil, fmt.Errorf("%w: the context moved to another storage root", userauth.ErrUploadContext)
	}
	if _, used := book.Upload(q.Tenant, q.ID); used {
		return nil, fmt.Errorf("%w: the upload ID is already published", userauth.ErrUploadIDUsed)
	}
	ref, entry, now := record.Spec.Root, list[0], uint64(time.Now().Unix())
	plan := imagebuild.ZIPSavePlan{Schema: 1, Tenant: q.Tenant, Context: q.Context, ID: q.ID, Creator: session.User, Root: ref, ContextRevision: record.Revision, PolicyRevision: policy.Revision, Dockerfile: record.Spec.Dockerfile, ExpandedLimit: policy.Spec.WorkspaceBytes, Length: entry.Size, Digest: entry.Digest, CreatedAt: now, ExpiresAt: now + zipSaveSeconds}
	stored, recorded, kept, err := imagebuild.StoredZIPSave(r.reports, ref, q.Tenant, q.ID)
	if err != nil {
		return nil, err
	}
	if recorded && (stored.Creator != plan.Creator || stored.Context != plan.Context || stored.Length != plan.Length || stored.Digest != plan.Digest) {
		return nil, fmt.Errorf("%w: the upload ID was used for another file", userauth.ErrUploadIDUsed)
	}
	switch {
	case recorded && kept:
		if zipOutdated(stored, record, policy, now) {
			return nil, fmt.Errorf("%w: saved under context revision %d and policy revision %d until %d, now %d, %d and %d", userauth.ErrUploadStale, stored.ContextRevision, stored.PolicyRevision, stored.ExpiresAt, record.Revision, policy.Revision, now)
		}
		plan = stored
	case recorded && zipOutdated(stored, record, policy, now+zipSendSeconds):
		// The folder store keeps the bytes already received.
		slog.Info("planning an incomplete context ZIP save anew", "tenant", q.Tenant, "context", q.Context, "upload", q.ID, "context-revision", stored.ContextRevision, "policy-revision", stored.PolicyRevision, "expires", stored.ExpiresAt)
		if err := r.dropZIPRecord(ctx, stored); err != nil {
			return nil, err
		}
	case recorded:
		plan = stored
	}
	published := func(id string) bool { _, ok := book.Upload(q.Tenant, id); return ok || r.zipStored(q.Tenant, id) }
	other, err := imagebuild.UnpublishedZIPBytes(r.reports, ref, q.Tenant, q.ID, published)
	if err != nil {
		return nil, err
	}
	room := policy.Spec.CacheBytes - book.StoredBytes(q.Tenant) - other
	if !kept && plan.Length > room {
		return nil, fmt.Errorf("%w: %d bytes do not fit the %d left of the tenant's cache size", imagebuild.ErrTooLarge, plan.Length, max(room, 0))
	}
	root, exists := roots(ref.Node, ref.ID)
	if !exists || root.Draining || root.Reference(r.controlPolicy.Cluster) != ref {
		return nil, fmt.Errorf("%w: the storage root is not current", userauth.ErrUploadContext)
	}
	sink.plan = plan
	sink.pin, err = r.retainBuildRoot(ctx, ref, root, zipSaveConsumer(plan))
	if err != nil || sink.pin.Directory == nil {
		return nil, errors.Join(imagebuild.ErrStorage, err)
	}
	spool, err := imagebuild.OpenSpool(sink.pin.Directory.FD(), ref, r.reports)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(spool.PlanZIP(plan), spool.Close()); err != nil {
		return nil, err
	}
	if kept {
		return sink, nil
	}
	sink.transfer, err = r.imageBuild.folders.Receive(ref.ID, folderStoreBase(sink.pin), q.Tenant, zipStoreKey(q.Context, q.ID), list, imagebuild.MaxZIPBytes, room)
	if err != nil {
		return nil, err
	}
	r.setZIPSendStored(q.Tenant, q.ID, true)
	if sink.transfer.Removed != 0 {
		slog.Info("removed idle folder stores to fit the tenant's cache size", "tenant", q.Tenant, "removed", sink.transfer.Removed)
	}
	return sink, nil
}

// recheck judges the plan against the current catalog, holding the gate.
func (s *zipSink) recheck() error {
	r := s.r
	r.imageBuild.mu.Lock()
	defer r.imageBuild.mu.Unlock()
	book, _, err := r.zipCatalog(r.ctx)
	if err != nil {
		return err
	}
	record, policy, err := r.zipContext(book, s.plan.Tenant, s.plan.Context)
	if err != nil {
		return err
	}
	if zipOutdated(s.plan, record, policy, uint64(time.Now().Unix())) {
		return fmt.Errorf("%w: the context or policy changed during the send", userauth.ErrUploadContext)
	}
	return nil
}

// Commit keeps the received ZIP as a sealed archive and returns the evidence.
// A file that is not a context ZIP is dropped with everything sent for it.
func (s *zipSink) Commit() (_ *imagebuild.SavedZIP, failure error) {
	r := s.r
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.ctx.Err() != nil {
		return nil, imagebuild.ErrStorage
	}
	defer func() {
		if failure != nil {
			zipLog(s.q.Tenant, s.q.Context, s.q.ID, "the ZIP was not kept", failure)
		}
	}()
	if err := s.recheck(); err != nil {
		return nil, err
	}
	var reader io.Reader
	if s.transfer != nil {
		if err := s.transfer.Commit(); err != nil {
			return nil, err
		}
		src, err := s.transfer.Open(s.plan.Digest)
		if err != nil {
			return nil, err
		}
		defer src.Close()
		reader = src
	}
	spool, err := imagebuild.OpenSpool(s.pin.Directory.FD(), s.plan.Root, r.reports)
	if err != nil {
		return nil, err
	}
	defer spool.Close()
	if r.imageBuild.zipSaving != nil {
		r.imageBuild.zipSaving()
	}
	saved, err := spool.SaveZIP(r.ctx, s.plan, reader, r.Identity.Private)
	if errors.Is(err, imagebuild.ErrInvalid) || errors.Is(err, imagebuild.ErrTooLarge) {
		return nil, s.refuse(spool, err)
	}
	if err != nil {
		return nil, err
	}
	if err := s.discard(); err != nil {
		return nil, err
	}
	// Publication judges the evidence again; this answers the sender now.
	if err := s.recheck(); err != nil {
		return nil, fmt.Errorf("%w: %v", userauth.ErrUploadStale, err)
	}
	return &saved, nil
}

// refuse drops an incomplete save of a file that is not a context ZIP.
func (s *zipSink) refuse(spool *imagebuild.Spool, cause error) error {
	r := s.r
	r.imageBuild.mu.Lock()
	defer r.imageBuild.mu.Unlock()
	if !errors.Is(cause, imagebuild.ErrTooLarge) {
		cause = fmt.Errorf("%w: %v", userauth.ErrContextZIP, cause)
	}
	if _, _, kept, err := imagebuild.StoredZIPSave(r.reports, s.plan.Root, s.plan.Tenant, s.plan.ID); err != nil || kept {
		return errors.Join(cause, err)
	}
	return errors.Join(cause, spool.DropPartialZIP(s.plan), s.discard(), r.nodeRoots.Return(s.pin))
}

// discard removes the temporary store: the archive holds the only copy.
func (s *zipSink) discard() error {
	if s.transfer == nil {
		return nil
	}
	err := s.transfer.Discard()
	s.r.setZIPSendStored(s.q.Tenant, s.q.ID, false)
	return err
}

// collectImageBuildZIPPartials drops the sends of an upload context that
// expired before their ZIP was complete, and the folder store left beside a
// kept ZIP. The caller holds life and the image build gate.
func (r *Runtime) collectImageBuildZIPPartials(ctx context.Context, record control.ImageBuildContextRecord) error {
	root, tenant := record.Spec.Root, record.Spec.Tenant
	plans, err := imagebuild.PartialZIPSaves(r.reports, root, tenant, record.Spec.ID, uint64(time.Now().Unix()-zipPartialGraceTime))
	if err != nil {
		return err
	}
	var failed error
	dropped := 0
	for _, plan := range plans {
		if dropped == 4 {
			break
		}
		if r.zipSending(plan.Tenant, plan.ID) {
			continue
		}
		dropped++
		err := r.dropImageBuildZIP(ctx, plan)
		if err == nil {
			slog.Info("removed a context ZIP send that expired before it completed", "tenant", plan.Tenant, "context", plan.Context, "upload", plan.ID, "expired", plan.ExpiresAt)
		}
		failed = errors.Join(failed, err)
	}
	kept, err := imagebuild.KeptZIPSaves(r.reports, root, tenant, record.Spec.ID)
	if err != nil {
		return errors.Join(failed, err)
	}
	for _, plan := range kept {
		if !r.zipSending(plan.Tenant, plan.ID) {
			failed = errors.Join(failed, r.dropKeptZIPStore(plan))
		}
	}
	return failed
}

// dropKeptZIPStore removes the folder store of a ZIP that is kept as an
// archive: the archive holds the only copy. It does nothing without a store or
// after the archive's root pin is returned. The caller holds life and the image
// build gate.
func (r *Runtime) dropKeptZIPStore(plan imagebuild.ZIPSavePlan) (failure error) {
	_, held, err := r.nodeRoots.RecordedPin(plan.Root, zipSaveConsumer(plan))
	if err != nil || !held {
		return err
	}
	opened, err := r.nodeRoots.OpenRecordedPin(plan.Root, zipSaveConsumer(plan))
	if err != nil || opened.Directory == nil {
		return errors.Join(imagebuild.ErrStorage, err)
	}
	defer func() { failure = errors.Join(failure, opened.Directory.Close()) }()
	base, key := folderStoreBase(opened), zipStoreKey(plan.Context, plan.ID)
	dir, err := imagebuild.FolderStoreDir(base, plan.Tenant, key)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := r.imageBuild.folders.RemoveStore(plan.Root.ID, base, plan.Tenant, key); err != nil {
		return err
	}
	slog.Info("removed the transfer store left beside a kept context ZIP", "tenant", plan.Tenant, "context", plan.Context, "upload", plan.ID)
	return nil
}

// dropImageBuildZIP removes an incomplete save: its folder store, its record
// and its root pin. The caller holds life and the image build gate.
func (r *Runtime) dropImageBuildZIP(ctx context.Context, plan imagebuild.ZIPSavePlan) (failure error) {
	opened, err := r.nodeRoots.OpenRecordedPin(plan.Root, zipSaveConsumer(plan))
	if err != nil || opened.Directory == nil {
		return errors.Join(imagebuild.ErrStorage, err)
	}
	err = r.imageBuild.folders.RemoveStore(plan.Root.ID, folderStoreBase(opened), plan.Tenant, zipStoreKey(plan.Context, plan.ID))
	if err = errors.Join(err, opened.Directory.Close()); err != nil {
		return err
	}
	return r.dropZIPRecord(ctx, plan)
}

// dropZIPRecord removes the record and root pin of an incomplete save and
// leaves its folder store. The caller holds life and the image build gate.
func (r *Runtime) dropZIPRecord(ctx context.Context, plan imagebuild.ZIPSavePlan) (failure error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	pin, held, err := r.nodeRoots.RecordedPin(plan.Root, zipSaveConsumer(plan))
	if err != nil || !held {
		return errors.Join(imagebuild.ErrStorage, err)
	}
	opened, err := r.nodeRoots.OpenRecordedPin(plan.Root, zipSaveConsumer(plan))
	if err != nil || opened.Directory == nil {
		return errors.Join(imagebuild.ErrStorage, err)
	}
	defer func() { failure = errors.Join(failure, opened.Directory.Close()) }()
	spool, err := imagebuild.OpenSpool(opened.Directory.FD(), plan.Root, r.reports)
	if err != nil {
		return err
	}
	if err = errors.Join(spool.DropPartialZIP(plan), spool.Close()); err != nil {
		return err
	}
	return r.nodeRoots.Return(pin)
}
