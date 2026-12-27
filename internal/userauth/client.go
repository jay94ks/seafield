// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"math"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
)

type Error struct {
	Code  string
	Phase sfcp.Phase
	Cause error
	// Refusal is the server's reason, when it sent one.
	Refusal *api.Refusal
	stage   string
}

func (e *Error) Error() string {
	if e.Code == "transport" && e.stage == "dial" && errors.Is(e.Cause, sfcp.ErrPeerKeyChanged) {
		// Only the key differs: say what to do instead of a bare "closed".
		return "user request: the node answered with another key than this context trusts; " +
			"if it rotated its key or was reinstalled, forget the old key with " +
			"'sfcli context trust NAME --forget NODE' and trust the new one with 'sfcli context trust NAME'"
	}
	if e.Code == "transport" && e.stage != "" {
		return fmt.Sprintf("user request: transport (stage=%s cause=%s phase=%d)", e.stage, transportCause(e.Cause), e.Phase)
	}
	var input *deployment.InputError
	if (e.Code == "invalid" || e.Code == "conflict") && errors.As(e.Cause, &input) && validInputCode(input.Code) {
		if e.Refusal != nil && e.Refusal.Code == input.Code {
			return "user request: " + e.Code + " (" + input.Code + ": " + e.Refusal.Reason + ")"
		}
		return "user request: " + e.Code + " (" + input.Code + ")"
	}
	if e.Code == "unavailable" && e.Refusal != nil && errors.As(e.Cause, &input) && validInputCode(input.Code) {
		return "user request: " + e.Code + " " + input.Code + " (" + e.Refusal.Text() + ")"
	}
	if e.Refusal != nil {
		return "user request: " + e.Code + " (" + e.Refusal.Text() + ")"
	}
	return "user request: " + e.Code
}
func (e *Error) Unwrap() error { return e.Cause }

// staleLocal reports a management stream that could not open because the
// shared Unix connection closed first: another call on it was cancelled
// mid-exchange (record framing cannot resume, so the whole connection
// closes), or its reuse window ended while the call waited its turn.
// Nothing was sent, so the call dials a fresh connection once.
func staleLocal(ctx context.Context, err error) bool {
	return ctx.Err() == nil && errors.Is(err, net.ErrClosed)
}

// openUser dials target and opens one management stream on it, dialing
// once more when the shared Unix connection closed under it (staleLocal).
func (c Client) openUser(ctx context.Context, target sfcp.Peer) (*sfcp.Session, sfcp.Stream, error) {
	for retried := false; ; retried = true {
		conn, err := c.Mesh.Dial(ctx, target)
		if err != nil {
			return nil, nil, &Error{Code: "transport", Phase: sfcp.NotSent, Cause: err, stage: "dial"}
		}
		stream, err := conn.OpenManagement(ctx)
		if err == nil {
			return conn, stream, nil
		}
		if retried || !staleLocal(ctx, err) {
			return nil, nil, &Error{Code: "transport", Phase: sfcp.NotSent, Cause: err, stage: "open"}
		}
	}
}

type Client struct {
	OperationReason *control.OperationReason
	checkerUpload   *[32]byte
	// Releases is set by a client without Home, so that a long login can
	// give back its settled requests too.
	Releases    *ReleaseMemory
	Mesh        *sfcp.Transport
	Self        *identity.Identity
	Cluster     [32]byte
	Peers       []sfcp.Peer
	Credentials *CredentialStore
	Username    string
	// TrustIssuer records a session issuer that a pinned node vouched for
	// when it relayed a login (see KeyLogin); nil refuses such a login.
	TrustIssuer func(sfcp.Peer) error
	// SessionLifetime is the session length in seconds a login asks for
	// (sfcli 300, sfc-web 1800; access.SessionLifetime cuts it). 0 asks
	// none and gets MaxSessionSeconds, as does a cluster without
	// account-session-renew-v1.
	SessionLifetime int64
	// Home is the sfcli home whose operation journal this client's operations
	// are staged in; with it, an operation names the settled ones to release
	// from the cluster's ledger when every voter can (state-ledger-release).
	// Empty for a client without a journal.
	Home string
}

func (c Client) exchange(ctx context.Context, target sfcp.Peer, makeEnvelope func(*sfcp.Session) (Envelope, error), redirect bool) (Reply, sfcp.Peer, error) {
	return c.exchangeKind(ctx, target, makeEnvelope, redirect, 1)
}

func (c Client) exchangeKind(ctx context.Context, target sfcp.Peer, makeEnvelope func(*sfcp.Session) (Envelope, error), redirect bool, kind uint8) (Reply, sfcp.Peer, error) {
	return c.exchangePurpose(ctx, target, makeEnvelope, redirect, kind, sfcp.User)
}
func (c Client) exchangePurpose(ctx context.Context, target sfcp.Peer, makeEnvelope func(*sfcp.Session) (Envelope, error), redirect bool, kind uint8, purpose sfcp.Purpose) (Reply, sfcp.Peer, error) {
	if c.Mesh == nil || c.Self == nil || c.Self.Public != [32]byte(c.Mesh.LocalKey()) {
		return Reply{}, target, sfcp.ErrAdmission
	}
	retried := false
	// tried: peers that answered not-leader, so a redirect never loops.
	tried := map[string]bool{}
	for attempt := 0; attempt < 2+len(c.Peers); attempt++ {
		conn, err := c.Mesh.Dial(ctx, target)
		if err != nil {
			return Reply{}, target, &Error{Code: "transport", Phase: sfcp.NotSent, Cause: err, stage: "dial"}
		}
		envelope, err := makeEnvelope(conn)
		if err != nil {
			return Reply{}, target, err
		}
		raw, err := json.Marshal(envelope)
		if err != nil {
			return Reply{}, target, err
		}
		defer clear(raw)
		digest := sha256.Sum256(raw)
		var reply Reply
		id := c.Mesh.NextRequest()
		lifetime, _ := sfcp.NewRequest(fmt.Sprint(id), digest)
		stage := "encode"
		err = func() error {
			frame := sfcp.Frame{Purpose: purpose, Kind: kind, Request: id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}}
			response, err := conn.Call(ctx, frame, sfcp.CallOptions{Echo: digest[:], Management: true, CloseWrite: true, ExpectEOF: true, Sent: func() { lifetime, _ = lifetime.BeginSend() }})
			if err != nil {
				var call *sfcp.CallError
				if errors.As(err, &call) {
					stage = call.Stage
					if stage == "validate" {
						return sfcp.ErrFrame
					}
					return call.Err
				}
				return err
			}
			defer clear(response.Fields[0].Value)
			stage = "validate"
			if lenient(response.Fields[0].Value, &reply) != nil || reply.Schema != 1 {
				return sfcp.ErrFrame
			}
			if reply.Code != "unknown" {
				lifetime, _ = lifetime.Reply(fmt.Sprint(id), digest)
			}
			return nil
		}()
		if err != nil {
			clear(reply.Data)
			phase := lifetime.Abandon().Phase()
			if stage == "open" && phase == sfcp.NotSent && !retried && staleLocal(ctx, err) {
				retried = true
				attempt-- // the same attempt again, on a fresh connection
				continue
			}
			return Reply{}, target, &Error{Code: "transport", Phase: phase, Cause: err, stage: stage}
		}
		if reply.Code == "ok" {
			return reply, target, nil
		}
		if reply.Code == "not-leader" && redirect {
			// Go to the named leader when the context pins it; otherwise to
			// another pinned node, which may serve the login itself (any
			// voter holding the record), so a leader the context does not
			// know does not end the login. Nothing secret is sent before a
			// ticket, so asking another pinned node is safe.
			tried[target.ID] = true
			if next, ok := c.redirectTarget(reply.Leader, tried); ok {
				target = next
				continue
			}
		}
		phase := lifetime.Abandon().Phase()
		var why *api.Refusal
		if reply.Refusal != nil && reply.Refusal.Valid() {
			why = reply.Refusal
		}
		return reply, target, &Error{Code: reply.Code, Phase: phase, Cause: appPlanInputCause(reply), Refusal: why}
	}
	return Reply{}, target, errors.New("user leader redirect exhausted")
}

// redirectTarget picks the next pinned node after a not-leader reply: the
// named leader when pinned and not yet tried, else the first untried pinned
// node.
func (c Client) redirectTarget(leader string, tried map[string]bool) (sfcp.Peer, bool) {
	if leader != "" && !tried[leader] {
		for _, peer := range c.Peers {
			if peer.ID == leader {
				return peer, true
			}
		}
	}
	for _, peer := range c.Peers {
		if !tried[peer.ID] {
			return peer, true
		}
	}
	return sfcp.Peer{}, false
}

// Prepare obtains a current root CAS, then signs ONE immutable intent. The
// caller must durably retain this value before Submit; no implicit resubmission
// or CAS/request-ID replacement is performed by the transport.
func (c Client) Prepare(ctx context.Context, target sfcp.Peer, session access.Session, id string, change control.Change) (control.UserOperation, error) {
	if c.OperationReason != nil && !c.OperationReason.Valid() {
		return control.UserOperation{}, access.ErrInvalid
	}
	if change.Action == "set-node-gateways" {
		var q control.NodeGatewaysChange
		if json.Unmarshal(change.Payload, &q) != nil || q.Evidence != nil {
			return control.UserOperation{}, access.ErrInvalid
		}
		page, err := c.Ingresses(ctx, target, session, control.IngressQuery{Node: q.Node, Part: "gateways", Check: &control.NodeGatewaysCheck{Node: q.Node, External: q.External, Local: q.Local, Expected: change.Expected, Request: id}})
		if err != nil {
			return control.UserOperation{}, err
		}
		if page.GatewayCheckError != "" {
			why := page.GatewayCheckError
			if len(why) > 400 {
				why = why[:400]
			}
			return control.UserOperation{}, fmt.Errorf("node %s refused the gateway settings: %s: %w", q.Node, why, &Error{Code: "invalid", Cause: access.ErrInvalid})
		}
		if page.GatewayEvidence == nil {
			return control.UserOperation{}, sfcp.ErrAdmission
		}
		q.Evidence = page.GatewayEvidence
		change.Payload, _ = json.Marshal(q)
	}
	// People name nodes; the signed change holds their ids (N3).
	change, err := c.resolveChangeNodes(ctx, target, session, change)
	if err != nil {
		return control.UserOperation{}, err
	}
	return c.prepareResolved(ctx, target, session, id, change)
}

func (c Client) prepareResolved(ctx context.Context, target sfcp.Peer, session access.Session, id string, change control.Change) (control.UserOperation, error) {
	key := control.CommandKey(change.Action)
	before := time.Now()
	view, err := c.Whoami(ctx, target, session)
	if err != nil {
		return control.UserOperation{}, err
	}
	if err := checkClock(view, before, time.Now()); err != nil {
		return control.UserOperation{}, err
	}
	var release []string
	if view.LedgerRelease && (c.Home != "" || c.Releases != nil) && change.Action != "rotate-ledger" {
		epoch := view.ModuleEpoch
		if epoch == 0 {
			epoch = 1
		}
		if c.Home != "" {
			release = ReleasableOperations(c.Home, c, session, epoch)
		} else {
			release = c.Releases.releasable(epoch)
		}
	}
	return c.prepareOperation(session, id, change, view.ModuleEpoch, view.Root(key), signingTime(change, session, time.Now().Unix()), release...)
}

// ClockSkewError: this computer's clock and the cluster's differ by more
// than the cluster's clock skew window (devel/design/clock-skew.md), so
// nothing is signed. Skew is the cluster's clock minus this computer's.
type ClockSkewError struct {
	Skew   time.Duration
	Window time.Duration
}

func (e *ClockSkewError) Error() string {
	d, dir := e.Skew, "behind"
	if d < 0 {
		d, dir = -d, "ahead of"
	}
	return fmt.Sprintf("clock skew: this computer's clock is %s %s the cluster's, and the cluster allows %s; fix this computer's clock (NTP) and try again", d.Round(time.Second), dir, e.Window)
}

// checkClock compares the server time a Whoami reply carries with this
// computer's clock read just before the request (sent) and just after the
// reply (received): the server's time lies between them, so only a
// difference beyond the window plus the round trip is reported. An old
// server sends no time and is not checked.
func checkClock(view api.WhoamiReply, sent, received time.Time) error {
	if view.Now <= 0 || !access.ValidClockSkew(view.ClockSkew) {
		return nil
	}
	access.SetProcessClockSkew(view.ClockSkew)
	server, window := time.UnixMilli(view.Now), time.Duration(view.ClockSkew)*time.Second
	switch {
	case server.Sub(received) > window:
		return &ClockSkewError{Skew: server.Sub(received), Window: window}
	case sent.Sub(server) > window:
		return &ClockSkewError{Skew: server.Sub(sent), Window: window}
	}
	return nil
}

// signingTime is the time Prepare signs an operation at: operationTime, but
// never before the session's IssuedAt, which the issuing server stamped with
// its own clock. An operation signed before its session is refused for good
// (control.UserOperation.VerifyOriginal), and right after a login a computer
// whose clock is a few seconds behind the servers would otherwise do that.
func signingTime(change control.Change, session access.Session, now int64) int64 {
	return max(operationTime(change, now), session.IssuedAt)
}

// operationTime is the time an operation is signed at. Some payloads carry
// a time a server stamped with its own clock (a sealed certificate's
// UploadedAt, a build plan's At, a frozen draft's or saved Git plan's
// CreatedAt, a node drain plan's At, gateway evidence's At), and sfcd refuses the operation when it is signed before that
// time. This computer's clock may be a few seconds behind the servers (an
// unsynced admin PC or WSL, see access.ClockSkew()), so such an
// operation is never signed before the stamped time.
func operationTime(change control.Change, now int64) int64 {
	var stamped uint64
	switch change.Action {
	case "put-certificate":
		var q control.CertificatePut
		if json.Unmarshal(change.Payload, &q) == nil && q.Certificate.Metadata.UploadedAt > 0 {
			stamped = uint64(q.Certificate.Metadata.UploadedAt)
		}
	case "begin-image-build":
		var q control.ImageBuildJobStart
		if json.Unmarshal(change.Payload, &q) == nil {
			stamped = q.At
		}
	case "publish-build-draft":
		var q control.ImageBuildDraftPublish
		if json.Unmarshal(change.Payload, &q) == nil {
			stamped = q.Frozen.Plan.CreatedAt
		}
	case "publish-build-zip":
		var q control.ImageBuildZIPPublish
		if json.Unmarshal(change.Payload, &q) == nil {
			stamped = q.Saved.Plan.CreatedAt
		}
	case "publish-build-git":
		var q control.ImageBuildGitPublish
		if json.Unmarshal(change.Payload, &q) == nil {
			stamped = q.Saved.Plan.CreatedAt
		}
	case "drain-node":
		var q control.NodeDrainChange
		if json.Unmarshal(change.Payload, &q) == nil && q.At > 0 {
			stamped = uint64(q.At)
		}
	case "set-node-gateways":
		var q control.NodeGatewaysChange
		if json.Unmarshal(change.Payload, &q) == nil && q.Evidence != nil && q.Evidence.At > 0 {
			stamped = uint64(q.Evidence.At)
		}
	}
	if stamped > uint64(now) && stamped <= math.MaxInt64 {
		return int64(stamped)
	}
	return now
}

// The query above owns current admission and the snapshot; this signing tail
// fixes one operation before StageOperation publishes it. Loading an original
// journal never calls this helper or changes its explicitly signed CAS mode.
func (c Client) prepareOperation(session access.Session, id string, change control.Change, epoch, root uint64, at int64, release ...string) (control.UserOperation, error) {
	if c.OperationReason != nil && !c.OperationReason.Valid() {
		return control.UserOperation{}, access.ErrInvalid
	}
	if epoch == 0 {
		epoch = 1
	}
	op := control.UserOperation{Schema: 1, Session: session, At: at, Epoch: epoch, RequestID: id, RootRevision: root, Change: change, Release: release}
	if c.OperationReason != nil {
		reason := *c.OperationReason
		op.Reason = &reason
	}
	if id == "" || change.Principal != session.User || change.Schema != 1 {
		return control.UserOperation{}, sfcp.ErrAdmission
	}
	op.Signature = ed25519.Sign(c.Self.Private, control.OperationBytes(op))
	_, err := op.SignedCommand()
	return op, err
}

func (c Client) Operation(ctx context.Context, target sfcp.Peer, op control.UserOperation, resultOnly bool) (api.OperationReply, error) {
	m := api.SubmitMethod
	if resultOnly {
		m = api.ResultMethod
	}
	return c.operationSession(ctx, target, op.Session, op, m)
}

// Result authenticates the current session while preserving the old operation.
// Re-login is permission to query one's own retained result, never to resubmit
// the old command as a new actor/session/CAS/request ID.
func (c Client) Result(ctx context.Context, target sfcp.Peer, current access.Session, op control.UserOperation) (api.OperationReply, error) {
	return c.operationSession(ctx, target, current, op, api.ResultMethod)
}

func (c Client) Resume(ctx context.Context, target sfcp.Peer, current access.Session, op control.UserOperation) (api.OperationReply, error) {
	return c.operationSession(ctx, target, current, op, api.ResumeMethod)
}

// operationSession sends op under current. A refusal can carry Data too (the
// standalone extension code), so the reply is decoded whatever the code.
func (c Client) operationSession(ctx context.Context, target sfcp.Peer, current access.Session, op control.UserOperation, m api.Method[api.OperationParams, api.OperationReply]) (api.OperationReply, error) {
	if c.Self == nil || c.Self.Public != current.Key || current.User != op.Session.User || op.VerifyOriginal(c.Cluster) != nil || (m == api.SubmitMethod && !sameSession(current, op.Session)) {
		return api.OperationReply{}, sfcp.ErrAdmission
	}
	params, err := json.Marshal(api.OperationParams{Operation: op})
	if err != nil {
		return api.OperationReply{}, err
	}
	body, err := requestBody(Request{Method: m.Name, Params: params})
	if err != nil {
		return api.OperationReply{}, err
	}
	// A sent request holds a place in the ledger whatever comes back.
	if c.Releases != nil && m.Name != api.ResultMethod.Name {
		c.Releases.note(op, nil)
	}
	reply, _, err := c.exchange(ctx, target, func(conn *sfcp.Session) (Envelope, error) {
		return Envelope{Body: body, Session: &current, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(current, conn.PeerChallenge(), body))}, nil
	}, true)
	var out api.OperationReply
	if len(reply.Data) != 0 && lenient(reply.Data, &out) != nil {
		if err == nil {
			err = sfcp.ErrFrame
		}
		return api.OperationReply{}, err
	}
	out.Code, out.Node, out.RelayedBy = reply.Code, reply.Node, reply.RelayedBy
	if c.Releases != nil && out.Result != nil {
		c.Releases.note(op, out.Result)
	}
	return out, err
}

func requestBody(r Request) ([]byte, error) {
	r.Schema = 1
	if _, err := rand.Read(r.Nonce[:]); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

// A confirmed pre-ticket refusal may race a leader election. No credential
// proof has been sent here. Transport uncertainty and every other rejection
// remain terminal; this must not be used for proofs or management operations.
func retryLoginChallenge(ctx context.Context, target sfcp.Peer, exchange func(context.Context, sfcp.Peer) (Reply, sfcp.Peer, error)) (Reply, sfcp.Peer, error) {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return Reply{}, target, err
		}
		reply, selected, err := exchange(ctx, target)
		var rejected *Error
		if attempt == 4 || len(reply.Data) != 0 || reply.Code != "not-leader" || !errors.As(err, &rejected) || rejected.Code != "not-leader" || rejected.Phase != sfcp.Completed {
			return reply, selected, err
		}
		timer := time.NewTimer((100 * time.Millisecond) << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Reply{}, selected, ctx.Err()
		case <-timer.C:
		}
		target = selected
	}
}

func (c Client) loginChallenge(ctx context.Context, target sfcp.Peer, body []byte) (Reply, sfcp.Peer, error) {
	return retryLoginChallenge(ctx, target, func(ctx context.Context, peer sfcp.Peer) (Reply, sfcp.Peer, error) {
		return c.exchange(ctx, peer, func(*sfcp.Session) (Envelope, error) { return Envelope{Body: body}, nil }, true)
	})
}

// Login is a private-key login whose user key is held by this process. It is
// KeyLoginChallenge, KeyLoginProof signed with private, KeyLogin and
// access.ApproveSession in that order.
func (c Client) Login(ctx context.Context, target sfcp.Peer, username string, private ed25519.PrivateKey) (access.Session, error) {
	if len(private) != ed25519.PrivateKeySize {
		return access.Session{}, sfcp.ErrAdmission
	}
	ticket, selected, err := c.KeyLoginChallenge(ctx, target, username, [32]byte(private.Public().(ed25519.PublicKey)))
	if err != nil {
		return access.Session{}, err
	}
	proof := c.KeyLoginProof(ticket)
	proof.Signature = ed25519.Sign(private, access.KeyProofBytes(proof))
	session, err := c.KeyLogin(ctx, selected, ticket, proof)
	if err != nil {
		return access.Session{}, err
	}
	return access.ApproveSession(session, private)
}

func (c Client) Verify(session access.Session) error {
	return c.verifyAt(session, time.Now().Unix())
}

// expired reports a session that fails only because its time has passed.
func (c Client) expired(session access.Session) bool {
	return session.ExpiresAt <= time.Now().Unix() && c.verifyAt(session, session.ExpiresAt-1) == nil
}

// trustsIssuer reports whether this context still trusts the node that
// issued session.
func (c Client) trustsIssuer(session access.Session) bool {
	for _, peer := range c.Peers {
		if [32]byte(peer.Key) == session.Issuer {
			return true
		}
	}
	return false
}

// issuedBySelf is c also trusting the node that issued session: it checks
// only that a stored session is intact and was signed by its own issuer.
// It never authorizes a request; Verify still needs a trusted issuer.
func (c Client) issuedBySelf(session access.Session) Client {
	if c.trustsIssuer(session) {
		return c
	}
	c.Peers = append(slices.Clone(c.Peers), sfcp.Peer{Policy: sfcp.Policy{Key: sfcp.Identity(session.Issuer)}})
	return c
}

// stale reports a stored session that can no longer be used but is not
// damaged: its time passed, or this context no longer trusts the node
// that issued it (the node rotated its key or was reinstalled and was
// trusted again, or was forgotten). Login replaces it; logout only
// closes it locally.
func (c Client) stale(session access.Session) bool {
	if c.expired(session) {
		return true
	}
	if c.trustsIssuer(session) {
		return false
	}
	own := c.issuedBySelf(session)
	return own.Verify(session) == nil || own.expired(session)
}

func (c Client) verifyAt(session access.Session, now int64) error {
	if c.Self == nil || c.Cluster == ([32]byte{}) {
		return sfcp.ErrAdmission
	}
	trusted := c.trustsIssuer(session)
	// This computer does not know the cluster's window before it asks
	// (Prepare checks it), so it takes the widest one a cluster may set.
	if !trusted || session.Schema != 1 || session.Cluster != c.Cluster || session.Key != c.Self.Public || session.IssuerEpoch != 1 || session.IssuedAt > now+access.ClockSkewMaxSeconds || session.ExpiresAt <= now || session.ExpiresAt-session.IssuedAt > access.MaxSessionSeconds || session.ExpiresAt <= session.IssuedAt || !ed25519.Verify(ed25519.PublicKey(session.Issuer[:]), access.SessionBytes(session), session.Signature) {
		return sfcp.ErrAdmission
	}
	if session.Approval != nil && session.Approval.VerifyBinding(session) != nil {
		return sfcp.ErrAdmission
	}
	return nil
}

// UntrustedSourceError: a node invitation is signed by a node this context
// does not trust, and the pinned node's member list does not vouch for it
// as a current voting member with that key and address.
type UntrustedSourceError struct {
	Node, Key string
}

func (e *UntrustedSourceError) Error() string {
	key := e.Key
	if len(key) > 16 {
		key = key[:16]
	}
	return fmt.Sprintf("node invitation: signed by node %s (key %s...), which this context does not trust and the cluster member list does not show as a voting member with that key and address; check the node, then run 'sfcli context trust CONTEXT ENDPOINT --key KEY' for it", e.Node, key)
}

func (e *UntrustedSourceError) Is(target error) bool { return target == sfcp.ErrAdmission }

// verifyNodeInvitation accepts an invitation for node signed by its Source:
// a pinned node (its pinned address, or a pinned local management socket),
// or else a member that members (the pinned node's member list) shows as a
// full voting member with the same key and address.
func (c Client) verifyNodeInvitation(inv membership.Invitation, node string, members []membership.Entry) error {
	if inv.Target.ID != node && string(config.PeerName(inv.Target)) != node {
		return sfcp.ErrAdmission
	}
	var source [32]byte
	trusted := false
	for _, peer := range c.Peers {
		if peer.ID == inv.Source.ID {
			source = [32]byte(peer.Key)
			// A pinned Unix management address is local to the CLI host and
			// cannot be the source's routable join address. The same pinned
			// identity signs that address; network pins retain exact matching.
			local := strings.HasPrefix(peer.Endpoint, "unix:///") && sfcp.ValidateManagementSocket(strings.TrimPrefix(peer.Endpoint, "unix://")) == nil
			trusted = local || peer.Endpoint == inv.Source.Endpoint
		}
	}
	if !trusted {
		for _, e := range members {
			current := e.CurrentPeer()
			key, err := identity.ParseKey(current.Key)
			if err == nil && e.Peer.ID == inv.Source.ID && membership.FullMember(e) && e.Peer.Voter && current.Key == inv.Source.Key && current.Endpoint == inv.Source.Endpoint {
				source, trusted = [32]byte(key), true
			}
		}
	}
	if !trusted {
		return &UntrustedSourceError{Node: inv.Source.ID, Key: inv.Source.Key}
	}
	if inv.Verify(c.Cluster, source) != nil {
		return sfcp.ErrAdmission
	}
	return nil
}
