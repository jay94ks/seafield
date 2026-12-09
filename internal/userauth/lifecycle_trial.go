// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

var _ = defineRoute(api.LifecycleTrialMethod, false)

// LifecycleTrialRelay is the Task the leader picked for a trial run, carried
// to the node that runs it.
type LifecycleTrialRelay struct {
	Target containerops.Target
	Epoch  uint64
}

// trialResult decodes a lifecycle-trial reply's Data.
func trialResult(reply Reply) (api.LifecycleTrialResult, bool) {
	var r api.LifecycleTrialResult
	return r, len(reply.Data) != 0 && lenient(reply.Data, &r) == nil && r.Valid()
}

// TrialLifecycle runs source once as a lifecycle check of a running Task of
// the service and returns only its result (`lifecycle-trial`).
func (c Client) TrialLifecycle(ctx context.Context, peer sfcp.Peer, session access.Session, q api.LifecycleTrialQuery, source []byte) (api.LifecycleTrialResult, error) {
	q.Input = api.ServiceCallInput{Length: len(source), Digest: sha256.Sum256(source)}
	if c.Verify(session) != nil || !q.Valid() || c.Self == nil || c.Self.Public != session.Key {
		return api.LifecycleTrialResult{}, sfcp.ErrAdmission
	}
	params, err := json.Marshal(q)
	if err != nil {
		return api.LifecycleTrialResult{}, err
	}
	raw, err := requestBody(Request{Method: api.LifecycleTrialMethod.Name, Params: params})
	if err != nil {
		return api.LifecycleTrialResult{}, err
	}
	reply, err := c.bodyExchange(ctx, peer, source, 1, func(r Reply) bool { _, ok := trialResult(r); return ok }, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: raw, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), raw))}, nil
	})
	if err != nil {
		return api.LifecycleTrialResult{}, err
	}
	result, ok := trialResult(reply)
	if !ok {
		return api.LifecycleTrialResult{}, sfcp.ErrFrame
	}
	return result, nil
}

func (s Service) forwardLifecycleTrial(ctx context.Context, peer sfcp.Peer, body []byte, envelope Envelope, binding userBinding, target *LifecycleTrialRelay) Reply {
	c := Client{Mesh: s.Mesh, Self: s.Self, Cluster: s.Policy.Cluster}
	reply, err := c.bodyExchange(ctx, peer, body, 3, func(r Reply) bool { _, ok := trialResult(r); return ok }, func(conn *sfcp.Session) (Envelope, error) {
		copy := envelope
		copy.Relay = &Relay{Node: s.Self.Public, Target: [32]byte(peer.Key), Caller: binding.key, Challenge: binding.challenge, Connection: conn.PeerChallenge(), LifecycleTrial: target}
		copy.Relay.Signature = ed25519.Sign(s.Self.Private, RelayBytes(s.Policy.Cluster, copy))
		return copy, nil
	})
	if err != nil && reply.Code == "" {
		reply = Reply{Schema: 1, Code: "unknown"}
	}
	reply.RelayedBy = s.Self.Actor()
	return reply
}

func trialReply(reason string) Reply {
	return dataReply("ok", api.LifecycleTrialResult{Status: contract.Unknown, Reason: reason})
}

// streamLifecycleTrial is the service-call shape: any member takes the
// request and its source, the leader picks the Task, and the Task's node
// runs it after asking the leader again (LifecycleTrialPermit).
func (s Service) streamLifecycleTrial(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame, digest [32]byte, envelope Envelope, request Request, binding userBinding) error {
	q, ok := paramsOf(request, api.LifecycleTrialMethod)
	if envelope.Session == nil || !ok {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "invalid"})
	}
	var target *LifecycleTrialRelay
	if envelope.Relay != nil {
		target = envelope.Relay.LifecycleTrial
	}
	if target != nil && (!target.Target.Valid() || target.Target.Owner != s.Self.Public || target.Target.Tenant != q.Tenant || target.Target.App != q.App || target.Target.Service != q.Service || q.Instance != "" && target.Target.Instance != q.Instance || target.Epoch == 0) {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "denied"})
	}
	// The run itself is bounded by the tenant's TimeoutMS (at most ten
	// minutes); this bounds the relays and permits around it.
	ctx, cancel := context.WithTimeout(ctx, 11*time.Minute)
	defer cancel()
	current, view, allowed := s.planStreamView(ctx, binding, request, envelope, s.Engine.IsLeader())
	if allowed.Code != "ok" {
		return s.respond(stream, frame, digest, allowed)
	}
	if err := s.respond(stream, frame, digest, Reply{Schema: 1, Code: "continue"}); err != nil {
		return err
	}
	source, err := readUserInput(conn, stream, frame.Request, digest, q.Input.Length, q.Input.Digest, checker.MaxScriptBytes)
	if err != nil {
		return err
	}
	defer clear(source)
	if !s.Engine.IsLeader() && target == nil {
		peer, ok := s.Engine.LeaderPeer()
		if !ok {
			return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
		}
		return s.respond(stream, frame, digest, current.forwardLifecycleTrial(ctx, peer, source, envelope, binding, nil))
	}
	current, view, allowed = current.planStreamView(ctx, binding, request, envelope, s.Engine.IsLeader())
	if allowed.Code != "ok" {
		return s.respond(stream, frame, digest, allowed)
	}
	if target == nil {
		selected, _, err := current.Policy.LifecycleTrialTarget(view.State, *envelope.Session, time.Now().Unix(), q.Tenant, q.App, q.Service, q.Instance, s.Self.Public)
		switch {
		case errors.Is(err, control.ErrLifecycleTrialDisabled):
			return s.respond(stream, frame, digest, trialReply("lifecycle-disabled"))
		case errors.Is(err, control.ErrLifecycleTrialNoTask):
			return s.respond(stream, frame, digest, trialReply("no-running-task"))
		case err != nil:
			return s.respond(stream, frame, digest, imageBuildError(err))
		}
		target = &LifecycleTrialRelay{Target: selected, Epoch: view.State.ModuleEpoch()}
		if selected.Owner != s.Self.Public {
			peer, ok := s.Mesh.Peer(sfcp.Identity(selected.Owner))
			if !ok || !peer.Member || peer.ID != selected.Node {
				return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
			}
			return s.respond(stream, frame, digest, current.forwardLifecycleTrial(ctx, peer, source, envelope, binding, target))
		}
	}
	if current.LifecycleTrial == nil {
		return s.respond(stream, frame, digest, Reply{Schema: 1, Code: "unavailable"})
	}
	read := control.LifecycleTrialRead{Session: *envelope.Session, Tenant: q.Tenant, Phase: q.Phase, Parameters: q.Parameters, Target: target.Target, Epoch: target.Epoch}
	out, err := current.LifecycleTrial(ctx, read, source)
	if err != nil {
		return s.respond(stream, frame, digest, imageBuildError(err))
	}
	result := api.LifecycleTrialResult{Status: out.Result.Status, Reason: out.Result.Reason, Node: target.Target.Node, Instance: target.Target.Instance, DurationMS: out.DurationMS, Console: string(out.Console), ConsoleTruncated: out.ConsoleTruncated}
	if !result.Valid() {
		return sfcp.ErrFrame
	}
	return s.respond(stream, frame, digest, dataReply("ok", result))
}
