// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/userauth/api"

	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func (r Request) lifecycleEditorRequest() bool {
	return r.Method == api.LifecycleSourceStageMethod.Name || r.Method == api.LifecycleSourceRecoverMethod.Name
}

// stageResult decodes a lifecycle editor reply's Data.
func stageResult(reply Reply) (api.LifecycleStageResult, bool) {
	var r api.LifecycleStageResult
	return r, len(reply.Data) != 0 && lenient(reply.Data, &r) == nil
}

func (c Client) stageLifecycle(ctx context.Context, peer sfcp.Peer, session access.Session, node, method string, d checker.SourceDescriptor, upload [32]byte, data []byte) (api.LifecycleStageResult, error) {
	q := api.CheckerStageQuery{Tenant: d.Tenant, Node: node, Source: d, Upload: upload}
	if c.Verify(session) != nil || !q.ValidFor(method) || c.Self == nil || session.Key != c.Self.Public {
		return api.LifecycleStageResult{}, sfcp.ErrAdmission
	}
	request, err := stageRequest(method, q)
	if err != nil {
		return api.LifecycleStageResult{}, err
	}
	recover := recoverMethod(method)
	if !recover && (uint64(len(data)) != d.Length || sha256.Sum256(data) != d.Digest) {
		return api.LifecycleStageResult{}, sfcp.ErrAdmission
	}
	var reply Reply
	if recover {
		body, e := requestBody(request)
		if e != nil {
			return api.LifecycleStageResult{}, e
		}
		reply, _, err = c.exchange(ctx, peer, func(conn *sfcp.Session) (Envelope, error) {
			return Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))}, nil
		}, false)
	} else {
		reply, err = c.stageCheckerArtifact(ctx, peer, session, request, data)
	}
	if err != nil {
		if meta, ok := stageResult(reply); ok && meta.MetadataValid() && meta.Upload == upload && meta.Descriptor.Tenant == d.Tenant && meta.Descriptor.ContentDigest() == d.ContentDigest() && (node == "" || meta.Node == node) {
			return meta, err
		}
		return api.LifecycleStageResult{}, err
	}
	result, ok := stageResult(reply)
	if !ok || !result.Valid() || result.Descriptor.ContentDigest() != d.ContentDigest() || result.Descriptor.Tenant != d.Tenant || result.Upload != upload || node != "" && result.Node != node || result.Source != nil && result.Source.Cluster != c.Cluster {
		return api.LifecycleStageResult{}, sfcp.ErrFrame
	}
	return result, nil
}
func (c Client) StageLifecycleSource(ctx context.Context, peer sfcp.Peer, session access.Session, node string, d checker.SourceDescriptor, upload [32]byte, data []byte) (api.LifecycleStageResult, error) {
	return c.stageLifecycle(ctx, peer, session, node, api.LifecycleSourceStageMethod.Name, d, upload, data)
}
func (c Client) RecoverLifecycleSource(ctx context.Context, peer sfcp.Peer, session access.Session, node string, d checker.SourceDescriptor, upload [32]byte) (api.LifecycleStageResult, error) {
	return c.stageLifecycle(ctx, peer, session, node, api.LifecycleSourceRecoverMethod.Name, d, upload, nil)
}

func (s Service) streamLifecycleSource(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame, header [32]byte, envelope Envelope, request Request, binding userBinding) error {
	inputDone := false
	respond := func(reply Reply) error {
		err := s.respond(stream, frame, header, reply)
		if err == nil && !inputDone && reply.Code != "continue" {
			return streamEOF(stream)
		}
		return err
	}
	q, ok := request.checkerStage()
	if envelope.Session == nil || !ok || !request.lifecycleEditorRequest() {
		return respond(Reply{Schema: 1, Code: "denied"})
	}
	recover := recoverMethod(request.Method)
	current, view, allowed := s.planStreamView(ctx, binding, request, envelope, s.Engine.IsLeader())
	if allowed.Code != "ok" {
		return respond(allowed)
	}
	selected, err := current.Policy.LifecycleProviderFor(view.State, *envelope.Session, time.Now().Unix(), q.Source, q.Node, s.Self.Public, recover)
	if err != nil {
		return respond(Reply{Schema: 1, Code: checkerArtifactFailure(err)})
	}
	if envelope.Relay != nil && selected.Owner != s.Self.Public {
		return respond(Reply{Schema: 1, Code: "denied"})
	}
	publication := s.CheckerSources
	if selected.Owner == s.Self.Public {
		if publication == nil {
			return respond(Reply{Schema: 1, Code: "unavailable"})
		}
		finish, cause := publication.BeginPublication(ctx, *envelope.Session, q.Source, q.Upload, recover)
		if cause != nil {
			return respond(Reply{Schema: 1, Code: checkerArtifactFailure(cause)})
		}
		defer finish()
	}
	metadata := api.LifecycleStageResult{Node: selected.Node, Owner: selected.Owner, Descriptor: q.Source.Clone(), Upload: q.Upload}
	if !recover {
		if err = respond(dataReply("continue", metadata)); err != nil {
			return err
		}
	}
	var data []byte
	if recover {
		if err = streamEOF(stream); err != nil {
			return err
		}
	} else {
		data, err = readUserInput(conn, stream, frame.Request, header, int(q.Source.Length), q.Source.Digest, checker.MaxScriptBytes)
		if err != nil {
			return err
		}
		defer clear(data)
	}
	inputDone = true
	if selected.Owner != s.Self.Public {
		peer, ok := s.Mesh.Peer(sfcp.Identity(selected.Owner))
		if !ok || !peer.Member || peer.ID != selected.Node {
			return respond(Reply{Schema: 1, Code: "unavailable"})
		}
		client := Client{Mesh: s.Mesh, Self: s.Self, Cluster: s.Policy.Cluster}
		makeEnvelope := func(next *sfcp.Session) (Envelope, error) {
			copy := envelope
			copy.Relay = &Relay{Node: s.Self.Public, Target: selected.Owner, Caller: binding.key, Challenge: binding.challenge, Connection: next.PeerChallenge()}
			copy.Relay.Signature = ed25519.Sign(s.Self.Private, RelayBytes(s.Policy.Cluster, copy))
			return copy, nil
		}
		var reply Reply
		if recover {
			reply, _, err = client.exchangeKind(ctx, peer, makeEnvelope, false, 3)
		} else {
			reply, err = client.stageCheckerExchange(ctx, peer, data, 3, makeEnvelope)
		}
		if err != nil && reply.Code == "" {
			reply.Schema, reply.Code = 1, "unknown"
		}
		reply.RelayedBy = s.Self.Actor()
		return respond(reply)
	}
	result := api.LifecycleStageResult{Node: selected.Node, Owner: selected.Owner, Descriptor: q.Source.Clone(), Upload: q.Upload}
	if recover {
		var fact checker.SourceFact
		fact, err = publication.RecoverPublication(ctx, *envelope.Session, q.Source, q.Upload)
		result.Source = &fact
	} else {
		result.Source, result.Diagnostics, err = publication.ValidatePublication(ctx, *envelope.Session, q.Source, q.Upload, data)
	}
	if err != nil {
		return respond(Reply{Schema: 1, Code: checkerArtifactFailure(err)})
	}
	if recover {
		if result.Source != nil {
			result.Owner = result.Source.Owner
		}
		currentOwner, cause := current.resourceOwner(view.State, selected.Node, result.Owner)
		if cause != nil || currentOwner != selected.Owner {
			return respond(Reply{Schema: 1, Code: "denied"})
		}
	}
	if !result.Valid() {
		return sfcp.ErrFrame
	}
	return respond(dataReply("ok", result))
}

// LifecycleSourceMethod needs ManageServices in the tenant (cleanup sessions
// too) and the lifecycle-source operation.
var _ = define(api.LifecycleSourceMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.LifecycleSourceQuery) (checker.SourcePage, string) {
	c, err := s.Policy.Catalog(view.State)
	if err != nil {
		return checker.SourcePage{}, "unavailable"
	}
	now := time.Now().Unix()
	if c.AuthorizeSessionCleanup(session, s.Policy.Cluster, s.Policy.Issuer(session.Issuer), now, q.Tenant, access.ManageServices) != nil || c.OperationAllowed(session, "lifecycle-source") != nil {
		return checker.SourcePage{}, "denied"
	}
	if s.LifecycleSourceReader == nil {
		return checker.SourcePage{}, "unavailable"
	}
	read, err := s.Policy.LifecycleSourceVersion(view.State, session, now, q.Tenant, q.Source)
	if err != nil {
		return checker.SourcePage{}, checkerArtifactFailure(err)
	}
	page, err := s.LifecycleSourceReader(ctx, read)
	if err != nil {
		return checker.SourcePage{}, checkerArtifactFailure(err)
	}
	return page, "ok"
})

func (c Client) LifecycleSourcePage(ctx context.Context, peer sfcp.Peer, session access.Session, tenant string, q control.LifecycleSourceQuery) (checker.SourcePage, error) {
	page, err := call(ctx, c, peer, session, api.LifecycleSourceMethod, api.LifecycleSourceQuery{Tenant: tenant, Source: q})
	if err != nil {
		return checker.SourcePage{}, err
	}
	if !page.Valid() || page.Tenant != tenant || page.Name != q.Name || page.Revision != q.Revision || page.Offset != q.Offset {
		return checker.SourcePage{}, sfcp.ErrFrame
	}
	return page, nil
}

type LifecycleSourceText struct {
	Tenant, Name, Source string
	Revision             uint64
	Digest               [32]byte
}

func (c Client) LifecycleSource(ctx context.Context, peer sfcp.Peer, session access.Session, tenant, name string, revision uint64) (LifecycleSourceText, error) {
	var data []byte
	defer func() { clear(data) }()
	var first checker.SourcePage
	for offset := uint64(0); ; {
		page, err := c.LifecycleSourcePage(ctx, peer, session, tenant, control.LifecycleSourceQuery{Name: name, Revision: revision, Offset: offset})
		if err != nil {
			return LifecycleSourceText{}, err
		}
		if offset == 0 {
			first = page
		} else if page.Digest != first.Digest || page.Total != first.Total {
			return LifecycleSourceText{}, sfcp.ErrFrame
		}
		data = append(data, page.Data...)
		if page.Next == 0 {
			break
		}
		offset = page.Next
	}
	if uint64(len(data)) != first.Total || sha256.Sum256(data) != first.Digest || !utf8.Valid(data) {
		return LifecycleSourceText{}, sfcp.ErrFrame
	}
	return LifecycleSourceText{Tenant: tenant, Name: name, Revision: revision, Digest: first.Digest, Source: string(data)}, nil
}
