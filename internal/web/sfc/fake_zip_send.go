// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/userauth"
)

// The builder node's side of a context ZIP send and publish-build-zip.
//
// Fake-only: the node keeps whole pieces in memory and signs the saved
// evidence with the root node's fixture key; expiry is the plan's ExpiresAt
// against the fake clock; no reclamation is modeled.

type zipSend struct {
	creator, context string
	size             int64
	digest           [32]byte
	data             []byte
	files            map[string][]byte
	saved            *imagebuild.SavedZIP
	published        bool
}

func zipRefused(code string) error { return &userauth.FolderBuildError{Code: code} }

func (c *fakeConn) SendZIPRange(ctx context.Context, q userauth.FolderBuildBegin, r userauth.ZIPRange) (userauth.ZIPRangeSent, error) {
	const m = "folder-build"
	var out userauth.ZIPRangeSent
	if err := c.appRead(ctx, m, q.Tenant); err != nil {
		return out, err
	}
	defer c.unlock()
	if c.key == nil {
		return out, fail(m, CodeNotLoggedIn, "")
	}
	w := c.f.w
	b := &w.build
	b.real.ready()
	now := uint64(c.f.now().Unix())
	if !w.canManage(c.session.User, q.Tenant) {
		return out, zipRefused("denied")
	}
	x := b.find(q.Tenant, q.Context)
	policy, revision, deleted, ok := w.imagePolicy(q.Tenant)
	if x == nil || x.row.Kind != BuildUpload || !ok || deleted {
		return out, zipRefused("context-changed")
	}
	spec := w.contextSpec(x)
	if spec.Root.Node != q.Node || !spec.Under(policy) {
		return out, zipRefused("context-changed")
	}
	key := q.Tenant + "/" + q.ID
	send := b.real.uploads[key]
	switch {
	case send == nil:
		if r.Size > policy.CacheBytes {
			return out, zipRefused("too-large")
		}
		send = &zipSend{creator: c.session.User, context: q.Context, size: r.Size, digest: r.Digest}
		b.real.uploads[key] = send
	case send.creator != c.session.User || send.context != q.Context || send.size != r.Size || send.digest != r.Digest || send.published:
		return out, zipRefused("id-used")
	case send.saved != nil:
		if p := send.saved.Plan; p.ContextRevision != x.row.Revision || p.PolicyRevision != revision || now >= p.ExpiresAt {
			return out, zipRefused("stale-id")
		}
	}
	if send.saved == nil && r.Data != nil && int64(len(send.data)) >= r.Offset && int64(len(send.data)) < r.Offset+r.Length {
		if _, err := io.CopyN(io.Discard, r.Data, int64(len(send.data))-r.Offset); err != nil {
			return out, err
		}
		for held, end := int64(len(send.data)), r.Offset+r.Length; held < end; held = int64(len(send.data)) {
			n := min(int64(imagebuild.FolderPieceBytes), r.Size-held)
			if held+n > end {
				break
			}
			piece := make([]byte, n)
			if _, err := io.ReadFull(r.Data, piece); err != nil {
				return out, err
			}
			send.data = append(send.data, piece...)
		}
	}
	out.Held = int64(len(send.data))
	if send.saved != nil {
		out.Held = send.size
	}
	if !r.Commit || out.Held != send.size {
		return out, nil
	}
	if send.saved == nil {
		if sha256.Sum256(send.data) != send.digest {
			delete(b.real.uploads, key)
			return out, zipRefused("digest")
		}
		files, err := unzipContext(send.data)
		var expanded int64
		for _, f := range files {
			expanded += int64(len(f))
		}
		if _, found := files[spec.Dockerfile]; err != nil || !found {
			delete(b.real.uploads, key)
			return out, zipRefused("bad-zip")
		}
		if expanded > policy.WorkspaceBytes {
			delete(b.real.uploads, key)
			return out, zipRefused("too-large")
		}
		plan := imagebuild.ZIPSavePlan{Schema: 1, Tenant: q.Tenant, Context: q.Context, ID: q.ID, Creator: c.session.User, Root: spec.Root,
			ContextRevision: x.row.Revision, PolicyRevision: revision, Dockerfile: spec.Dockerfile, ExpandedLimit: policy.WorkspaceBytes,
			Length: send.size, Digest: send.digest, CreatedAt: now, ExpiresAt: now + imagebuild.MaxUploadLifetime - 600}
		scope := plan.ArchiveScope()
		sign := FixtureKey(spec.Root.Node)
		entries := contentEntries(files)
		fact := imagebuild.SealReceipt{Schema: 1, Scope: scope.Hash(), ZIP: scope.Digest, Tree: treeDigest(entries), Entries: uint32(len(entries)), ExpandedBytes: expanded}
		fact.Signature = ed25519.Sign(sign, imagebuild.SealReceiptBytes(fact))
		saved := imagebuild.SavedZIP{Schema: 1, Plan: plan, Scope: scope, Fact: fact}
		saved.Signature = ed25519.Sign(sign, imagebuild.SavedZIPBytes(saved))
		send.saved, send.files, send.data = &saved, files, nil
	}
	saved := *send.saved
	out.Saved = &saved
	return out, nil
}

func (c *fakeConn) applyZipPublish(op UserOperation, actor string, next uint64) error {
	w := c.f.w
	b := &w.build
	b.real.ready()
	var q control.ImageBuildZIPPublish
	if json.Unmarshal(op.Change.Payload, &q) != nil || !q.Saved.Valid() {
		return errors.New("payload")
	}
	if !w.canManage(actor, q.Tenant) {
		return errForbidden
	}
	p := q.Saved.Plan
	send := b.real.uploads[q.Tenant+"/"+p.ID]
	x := b.find(q.Tenant, q.Context)
	_, revision, deleted, ok := w.imagePolicy(q.Tenant)
	if send == nil || send.saved == nil || send.published || p.Creator != actor || p.Context != q.Context || x == nil || !ok || deleted ||
		op.Change.Expected != p.ContextRevision || x.row.Revision != p.ContextRevision || revision != p.PolicyRevision || uint64(c.f.now().Unix()) >= p.ExpiresAt {
		return errCAS
	}
	n := slices.Max(append([]uint64{0}, x.row.Versions...)) + 1
	x.versions[n] = send.files
	x.row.Versions = append(x.row.Versions, n)
	x.row.Version = n
	b.real.seals[fmt.Sprintf("%s/%s/%d", q.Tenant, q.Context, n)] = realSeal{scope: q.Saved.Scope, seal: q.Saved.Fact}
	send.published, send.files = true, nil
	b.rev[q.Tenant] = next
	return nil
}
