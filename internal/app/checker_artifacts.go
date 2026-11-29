// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/storage"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

type checkerArtifactMetadata struct {
	Schema uint8
	Source *checker.SourceFact `json:",omitempty"`
}

func (r *Runtime) checkerArtifactPermit(ctx context.Context, q control.CheckerArtifactRequest) (control.CheckerArtifactPermit, error) {
	q.At = time.Now().Unix()
	raw, _ := json.Marshal(q)
	reply, err := r.appCall(ctx, "checker-artifact-permit", raw)
	if err != nil {
		return control.CheckerArtifactPermit{}, err
	}
	p, err := schema.Decode[control.CheckerArtifactPermit](reply.Data)
	if err != nil || p.Schema != 1 || p.Use != q.Use || p.UseID != q.UseID || p.Tenant != q.Tenant || p.Consumer != q.Consumer || p.Parent == ([32]byte{}) || p.Index < q.MinimumIndex || p.Source.Verify() != nil || p.Source.Cluster != r.controlPolicy.Cluster || p.Source.Tenant != q.Tenant || p.Source.ContentDigest() != q.Content || !p.Policy.AllowsSource(p.Source) {
		return control.CheckerArtifactPermit{}, sfcp.ErrAdmission
	}
	return p, nil
}

func checkerArtifactBytes(p control.CheckerArtifactPermit) ([32]byte, uint64) {
	return p.Source.Digest, p.Source.Length
}

func checkerArtifactMetadataAllowed(raw []byte, q control.CheckerArtifactRequest, permit control.CheckerArtifactPermit) error {
	meta, err := schema.Decode[checkerArtifactMetadata](raw)
	if err != nil || meta.Schema != 1 || meta.Source == nil || meta.Source.Verify() != nil || meta.Source.Owner != permit.Source.Owner || meta.Source.Cluster != permit.Source.Cluster || meta.Source.Tenant != permit.Tenant || meta.Source.ContentDigest() != q.Content {
		return sfcp.ErrAdmission
	}
	return nil
}

func (r *Runtime) serveCheckerArtifacts() error {
	return r.Mesh.OnCheckerArtifact(func(ctx context.Context, s *sfcp.Session, wire sfcp.CheckerArtifactRequest) (sfcp.CheckerArtifactSource, error) {
		q, err := schema.Decode[control.CheckerArtifactRequest](wire.Metadata)
		if err != nil || !r.resourceCaller(ctx, [32]byte(s.Peer().Key), q.Consumer) {
			return sfcp.CheckerArtifactSource{}, sfcp.ErrAdmission
		}
		source, err := r.checkerArtifactSource(ctx, q)
		if err != nil {
			return source, err
		}
		// Metadata is checked by both endpoints; wire identity is checked against
		// the original quorum permit before any bytes leave the owner.
		permit, err := r.checkerArtifactPermit(ctx, q)
		if err != nil {
			clear(source.Data)
			return sfcp.CheckerArtifactSource{}, err
		}
		digest, length := checkerArtifactBytes(permit)
		if wire.Digest != digest || wire.Bytes != length {
			clear(source.Data)
			return sfcp.CheckerArtifactSource{}, sfcp.ErrAdmission
		}
		return source, nil
	})
}

func (r *Runtime) checkerArtifactSource(ctx context.Context, q control.CheckerArtifactRequest) (sfcp.CheckerArtifactSource, error) {
	permit, err := r.checkerArtifactPermit(ctx, q)
	if err != nil || !r.acceptsResourceKey(ctx, permit.Provider()) {
		return sfcp.CheckerArtifactSource{}, sfcp.ErrAdmission
	}
	owner, ok := r.nativeOwner(permit.Provider())
	if !ok {
		return sfcp.CheckerArtifactSource{}, sfcp.ErrAdmission
	}
	d := permit.Source.Descriptor()
	owner.life.RLock()
	if owner.closed || owner.ctx.Err() != nil || owner.checkers.sources == nil {
		owner.life.RUnlock()
		return sfcp.CheckerArtifactSource{}, sfcp.ErrAdmission
	}
	metadata := checkerArtifactMetadata{Schema: 1}
	var data []byte
	var f checker.SourceFact
	f, data, err = owner.checkers.sources.SourceArtifact(ctx, d)
	metadata.Source = &f
	owner.life.RUnlock()
	if err != nil {
		clear(data)
		return sfcp.CheckerArtifactSource{}, err
	}
	raw, err := json.Marshal(metadata)
	if err == nil {
		err = checkerArtifactMetadataAllowed(raw, q, permit)
	}
	if err != nil {
		clear(data)
		return sfcp.CheckerArtifactSource{}, err
	}
	return sfcp.CheckerArtifactSource{Lifetime: owner.ctx, Metadata: raw, Data: data, Authorize: func(ctx context.Context) error {
		latest, err := r.checkerArtifactPermit(ctx, q)
		if err != nil || !permit.Equal(latest) {
			return sfcp.ErrAdmission
		}
		return nil
	}}, nil
}

// receiveCheckerArtifact makes one read attempt under the original use. The
// receiver's own signed cache fact is created only after exact bytes/sync; the
// shared original provider/source and accepted use are never rewritten.
func (r *Runtime) receiveCheckerArtifact(ctx context.Context, q control.CheckerArtifactRequest) error {
	if q.Consumer != r.Identity.Public || !r.acceptsResourceKey(ctx, q.Consumer) {
		return sfcp.ErrAdmission
	}
	permit, err := r.checkerArtifactPermit(ctx, q)
	if err != nil {
		return err
	}
	d := permit.Source.Descriptor()
	r.life.RLock()
	store := r.checkers.sources
	closed := r.closed
	r.life.RUnlock()
	if closed || store == nil || r.ctx.Err() != nil {
		return sfcp.ErrAdmission
	}
	if _, data, err := store.SourceArtifact(ctx, d); err == nil {
		clear(data)
		return nil
	} else if !errors.Is(err, storage.ErrMissing) || errors.Is(err, checker.ErrSourceStore) {
		return err
	}
	storeArtifact := func(ctx context.Context, data []byte) error {
		current, err := r.checkerArtifactPermit(ctx, q)
		if err != nil || !current.Equal(permit) {
			return sfcp.ErrAdmission
		}
		_, err = store.Stage(ctx, d, data, current.Policy)
		return err
	}
	if r.acceptsResourceKey(ctx, permit.Provider()) {
		source, err := r.checkerArtifactSource(ctx, q)
		if err != nil {
			return err
		}
		defer clear(source.Data)
		if err = checkerArtifactMetadataAllowed(source.Metadata, q, permit); err != nil {
			return err
		}
		if err = source.Authorize(ctx); err != nil {
			return err
		}
		return storeArtifact(ctx, source.Data)
	}
	peer, ok := r.resourcePeerForKey(ctx, permit.Provider())
	if !ok || !peer.Member {
		return sfcp.ErrAdmission
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return err
	}
	metadata, _ := json.Marshal(q)
	digest, length := checkerArtifactBytes(permit)
	expires := time.Now().Add(5 * time.Minute)
	if end, ok := ctx.Deadline(); ok && end.Before(expires) {
		expires = end
	}
	wire := sfcp.CheckerArtifactRequest{Schema: 1, Metadata: metadata, Digest: digest, Bytes: length, ExpiresAt: expires.Unix()}
	return session.PullCheckerArtifact(ctx, wire, sfcp.CheckerArtifactSink{Metadata: func(raw []byte) error {
		return checkerArtifactMetadataAllowed(raw, q, permit)
	}, Store: storeArtifact,
	})
}

func (r *Runtime) prepareCheckerInputs(ctx context.Context, b deployment.Binding, index uint64) error {
	u, has := control.CheckerBindingUse(b)
	if !has {
		return nil
	}
	if u.Owner != r.Identity.Public {
		return sfcp.ErrAdmission
	}
	view, err := r.Engine().Read(ctx, false)
	if err != nil || view.State.Index() < index {
		return sfcp.ErrAdmission
	}
	book, err := r.controlPolicy.Lifecycles(view.State)
	if err != nil {
		return err
	}
	facts := append([]checker.SourceFact(nil), u.Sources...)
	for _, ref := range u.Scripts {
		record, ok := book.Script(u.Tenant, ref.Name)
		if !ok {
			return sfcp.ErrAdmission
		}
		found := false
		for _, v := range record.Versions {
			if v.Revision == ref.Revision {
				facts = append(facts, v.Source)
				found = true
				break
			}
		}
		if !found {
			return sfcp.ErrAdmission
		}
	}
	seen := map[[32]byte]bool{}
	for _, fact := range facts {
		content := fact.ContentDigest()
		if seen[content] {
			continue
		}
		seen[content] = true
		if err := r.receiveCheckerSource(ctx, u, fact, index); err != nil {
			return err
		}
	}
	return nil
}

// App preparation consumes the current use, source transport and real
// receiver cache; no second staging path.
func (r *Runtime) receiveCheckerSource(ctx context.Context, u checker.Use, fact checker.SourceFact, index uint64) error {
	q := control.CheckerArtifactRequest{Schema: 1, Tenant: u.Tenant, UseID: u.ID, Use: u.Digest(), Content: fact.ContentDigest(), Consumer: u.Owner, MinimumIndex: index}
	return r.receiveCheckerArtifact(ctx, q)
}
