// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// Registry push (sfcp.RegistryPush): one signed Begin per stream, then
// unsigned steps bound to it, with bulk chunks and no per-chunk answer.
const (
	registryPushSeconds     = 12 * 3600
	registryPushIdle        = 60 * time.Second
	registryPushManifestMax = 4 << 20
	registryPushStepBudget  = 8 << 10
)

// RegistryPushBegin opens a push to one repository of one registry. The
// Actions of the login it needs are fixed to pull and push.
type RegistryPushBegin struct {
	Schema     uint8
	Tenant     string
	Registry   string
	Repository string
	ExpiresAt  int64
	Nonce      [32]byte
	// Resume asks for resumable blobs (the "upload" step). A node that does
	// not know it refuses the Begin, and the client asks again without it.
	Resume bool `json:",omitempty"`
}

func (q RegistryPushBegin) valid(now int64) bool {
	return q.Schema == 1 && (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && lifecycle.ValidID(q.Registry) && q.Repository != "" && len(q.Repository) <= 255 && q.Nonce != ([32]byte{}) && q.ExpiresAt > now && q.ExpiresAt-now <= registryPushSeconds
}

func (q RegistryPushBegin) credentialQuery() api.RegistryCredentialQuery {
	return api.RegistryCredentialQuery{Tenant: q.Tenant, ID: q.Registry, Repository: q.Repository, Actions: []string{"pull", "push"}}
}

// RegistryPushStep is one request after Begin. Ops: "have" (does the
// registry hold blob Digest), "blob" (Size bytes of chunks follow),
// "manifest" (Size bytes follow; stored under Ref, a tag or a digest) and
// "done". With Begin's Resume, "upload" opens blob Digest's upload (Upload
// names one an earlier push got) and answers how much of it is there, and
// "blob" may then name that upload: Size-Offset bytes follow.
type RegistryPushStep struct {
	Schema    uint8
	Op        string
	Digest    string `json:",omitempty"`
	Size      int64  `json:",omitempty"`
	Ref       string `json:",omitempty"`
	MediaType string `json:",omitempty"`
	Upload    string `json:",omitempty"`
	Offset    int64  `json:",omitempty"`
}

func (q RegistryPushStep) valid() bool {
	if q.Schema != 1 || q.Size < 0 || len(q.Ref) > 255 || len(q.MediaType) > 255 {
		return false
	}
	digest := len(q.Digest) == 71 && strings.HasPrefix(q.Digest, "sha256:")
	resumed := q.Op == "blob" && registryclient.ValidUploadID(q.Upload) && q.Offset >= 0 && q.Offset <= q.Size
	if (q.Upload != "" || q.Offset != 0) && !resumed && !(q.Op == "upload" && q.Offset == 0 && registryclient.ValidUploadID(q.Upload)) {
		return false
	}
	switch q.Op {
	case "upload":
		return digest && q.Size > 0 && q.Size <= registryclient.MaxImageBytes && q.Ref == "" && q.MediaType == ""
	case "have":
		return digest && q.Size == 0 && q.Ref == "" && q.MediaType == ""
	case "blob":
		return digest && q.Size > 0 && q.Size <= registryclient.MaxImageBytes && q.Ref == "" && q.MediaType == ""
	case "manifest":
		return q.Digest == "" && q.Size > 0 && q.Size <= registryPushManifestMax && q.Ref != "" && q.MediaType != ""
	case "done":
		return q.Digest == "" && q.Size == 0 && q.Ref == "" && q.MediaType == ""
	}
	return false
}

// RegistryPushReply answers Begin and every step. Codes: "ready" (Begin),
// "ok", "denied", "unavailable", "conflict", "invalid", "unsupported" and
// "failed" (the registry refused or broke; the stream ends).
type RegistryPushReply struct {
	Schema uint8
	Code   string
	Have   bool   `json:",omitempty"`
	Size   int64  `json:",omitempty"`
	Digest string `json:",omitempty"`
	// Reason is the registry client's result code of a "failed" answer
	// (registryclient.ResultCode), never free text.
	Reason  string       `json:",omitempty"`
	Refusal *api.Refusal `json:",omitempty"`
	// Resume, Upload and Offset are sent only to a client that asked for
	// resumable blobs.
	Resume bool   `json:",omitempty"`
	Upload string `json:",omitempty"`
	Offset int64  `json:",omitempty"`
}

// RegistryPushTarget names what one push writes to.
type RegistryPushTarget struct {
	Tenant, Registry, Repository string
}

// RegistryPusher writes to the registry's owner. Login returns a fresh
// credential for it, after the session's permission was checked again.
type RegistryPusher interface {
	// Have reports whether blob digest is stored, and its size.
	Have(ctx context.Context, digest string) (int64, bool, error)
	// PutBlob stores exactly size bytes read from body under digest; it
	// reads body to its end and fails when the bytes do not match.
	PutBlob(ctx context.Context, digest string, size int64, body io.Reader) error
	// OpenUpload continues upload id of a blob of size bytes, or starts one,
	// and reports how many bytes it holds, never more than size.
	OpenUpload(ctx context.Context, id string, size int64) (string, int64, error)
	// FinishUpload stores bytes offset to size, read from body to its end,
	// into upload id and commits blob digest.
	FinishUpload(ctx context.Context, id, digest string, offset, size int64, body io.Reader) error
	// PutManifest stores the manifest under ref and returns its digest.
	PutManifest(ctx context.Context, ref, mediaType string, body []byte) (string, error)
	Close() error
}

// RegistryPushOpener is Service.RegistryPush: it builds the pusher of one
// accepted Begin. It is set only on servers that run workloads.
type RegistryPushOpener func(ctx context.Context, session access.Session, target RegistryPushTarget, login func(context.Context) (api.RegistryCredential, error)) (RegistryPusher, error)

func registryPushReply(stream sfcp.Stream, id uint64, header [32]byte, r RegistryPushReply) error {
	r.Schema = 1
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.RegistryPush, Kind: sfcp.KindResponse, Request: id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: header[:]}}})
}

// registryPushLogin checks the session's right to push again on the current
// quorum view and issues a login for the registry. It is called at Begin and
// before every blob or manifest, so a revoked or changed grant stops the push.
func (s Service) registryPushLogin(base context.Context, session access.Session, q RegistryPushBegin) (api.RegistryCredential, string, *api.Refusal) {
	admit, done := context.WithTimeout(base, 5*time.Second)
	defer done()
	view, err := s.authenticationView(admit)
	if err != nil {
		logsub.Warnf(logsub.Vault, "image push to registry %s of tenant %s refused: the cluster state cannot be read: %v", q.Registry, q.Tenant, err)
		return api.RegistryCredential{}, "unavailable", nil
	}
	if s.Enabled != nil && !s.Enabled(view.State) {
		return api.RegistryCredential{}, "unavailable", nil
	}
	ctx, holder := withRefusals(admit)
	credential, code := s.registryCredential(ctx, cluster.View(view), session, q.credentialQuery())
	return credential, code, holder.r
}

func (s Service) handleRegistryPush(base context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame) error {
	if frame.Kind != sfcp.KindRequest || s.RegistryPush == nil {
		return sfcp.ErrFrame
	}
	header := sha256.Sum256(frame.Fields[0].Value)
	if !bytes.Equal(header[:], frame.Fields[1].Value) {
		return sfcp.ErrFrame
	}
	envelope, err := schema.Decode[Envelope](frame.Fields[0].Value)
	if err != nil {
		return sfcp.ErrFrame
	}
	defer clear(frame.Fields[0].Value)
	defer clear(envelope.Body)
	respond := func(code string, refusal *api.Refusal) error {
		return registryPushReply(stream, frame.Request, header, RegistryPushReply{Code: code, Refusal: refusal})
	}
	q, err := schema.Decode[RegistryPushBegin](envelope.Body)
	if err != nil || !q.valid(time.Now().Unix()) || envelope.Session == nil || envelope.Relay != nil || q.ExpiresAt > envelope.Session.ExpiresAt {
		return respond("denied", nil)
	}
	binding, err := s.streamBinding(conn, frame.Kind, envelope)
	if err != nil || binding.key != envelope.Session.Key {
		return respond("denied", nil)
	}
	session := *envelope.Session
	credential, code, refusal := s.registryPushLogin(base, session, q)
	clear(credential.Credential)
	if code != "ok" {
		return respond(code, refusal)
	}
	ctx, cancel := context.WithDeadline(base, time.Unix(q.ExpiresAt, 0))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { stream.CancelRead(1); stream.CancelWrite(1) })
	defer stop()
	login := func(call context.Context) (api.RegistryCredential, error) {
		credential, code, _ := s.registryPushLogin(call, session, q)
		if code != "ok" {
			clear(credential.Credential)
			return api.RegistryCredential{}, sfcp.ErrAdmission
		}
		return credential, nil
	}
	pusher, err := s.RegistryPush(ctx, session, RegistryPushTarget{Tenant: q.Tenant, Registry: q.Registry, Repository: q.Repository}, login)
	if err != nil || pusher == nil {
		logsub.Warnf(logsub.Registry, "image push to registry %s of tenant %s refused: the registry writer could not be made: %v", q.Registry, q.Tenant, err)
		return respond("unavailable", nil)
	}
	defer pusher.Close()
	if err = registryPushReply(stream, frame.Request, header, RegistryPushReply{Code: "ready", Resume: q.Resume}); err != nil {
		return err
	}
	target := RegistryPushTarget{Tenant: q.Tenant, Registry: q.Registry, Repository: q.Repository}
	if err = s.registryPushSteps(ctx, conn, stream, frame.Request, header, q.Resume, target, pusher); err != nil {
		logsub.Warnf(logsub.Registry, "image push to registry %s of tenant %s (repository %s) broke off: %v", target.Registry, target.Tenant, target.Repository, err)
	}
	return err
}

// registryPushSteps serves the steps of one accepted Begin until "done", a
// failed step or the stream's end. Every step answers once; a bulk step answers
// after its last chunk.
func (s Service) registryPushSteps(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64, begin [32]byte, resume bool, target RegistryPushTarget, pusher RegistryPusher) error {
	for {
		f, err := readRegistryPushFrame(ctx, conn, stream, id)
		if err != nil {
			return err
		}
		if f.Kind != sfcp.KindRecord || len(f.Fields[0].Value) > registryPushStepBudget || !bytes.Equal(f.Fields[1].Value, begin[:]) {
			return sfcp.ErrFrame
		}
		step, err := schema.Decode[RegistryPushStep](f.Fields[0].Value)
		if err != nil || !step.valid() || !resume && (step.Op == "upload" || step.Op == "blob" && step.Upload != "") {
			return sfcp.ErrFrame
		}
		header := sha256.Sum256(f.Fields[0].Value)
		reply := func(r RegistryPushReply) error {
			// A client that did not ask for resumable blobs is older than
			// this reason and refuses an answer carrying one it does not know.
			if !resume && r.Reason == "RECORDS_FULL" {
				r.Reason = "METADATA_BUDGET"
			}
			return registryPushReply(stream, id, header, r)
		}
		switch step.Op {
		case "done":
			return reply(RegistryPushReply{Code: "ok"})
		case "have":
			size, ok, err := pusher.Have(ctx, step.Digest)
			if err != nil {
				return failRegistryPush(reply, target, step.Op, err)
			}
			if err = reply(RegistryPushReply{Code: "ok", Have: ok, Size: size}); err != nil {
				return err
			}
		case "upload":
			upload, offset, err := pusher.OpenUpload(ctx, step.Upload, step.Size)
			if err != nil {
				return failRegistryPush(reply, target, step.Op, err)
			}
			if err = reply(RegistryPushReply{Code: "ok", Upload: upload, Offset: offset}); err != nil {
				return err
			}
		case "blob":
			body := &registryPushBody{ctx: ctx, conn: conn, stream: stream, id: id, header: header, remaining: uint64(step.Size - step.Offset)}
			if step.Upload == "" {
				err = pusher.PutBlob(ctx, step.Digest, step.Size, body)
			} else {
				err = pusher.FinishUpload(ctx, step.Upload, step.Digest, step.Offset, step.Size, body)
			}
			if err != nil {
				return failRegistryPush(reply, target, step.Op, err)
			}
			if body.remaining != 0 || body.pending != 0 {
				return sfcp.ErrFrame
			}
			if err = reply(RegistryPushReply{Code: "ok", Digest: step.Digest, Size: step.Size}); err != nil {
				return err
			}
		case "manifest":
			body := &registryPushBody{ctx: ctx, conn: conn, stream: stream, id: id, header: header, remaining: uint64(step.Size)}
			raw, err := io.ReadAll(io.LimitReader(body, step.Size))
			if err != nil || int64(len(raw)) != step.Size {
				return sfcp.ErrFrame
			}
			digest, err := pusher.PutManifest(ctx, step.Ref, step.MediaType, raw)
			if err != nil {
				return failRegistryPush(reply, target, step.Op, err)
			}
			if err = reply(RegistryPushReply{Code: "ok", Digest: digest}); err != nil {
				return err
			}
		}
	}
}

// failRegistryPush answers a failed step and ends the stream: after a failed
// bulk step the chunk framing is out of step, so the client starts a new one.
// It returns nil once the answer is written: a handler error resets the
// stream, and a reset drops the part of the answer not yet delivered.
func failRegistryPush(reply func(RegistryPushReply) error, target RegistryPushTarget, step string, err error) error {
	code, reason := "failed", registryclient.ResultCode(err)
	if errors.Is(err, sfcp.ErrAdmission) {
		code, reason = "denied", ""
	}
	logsub.Warnf(logsub.Registry, "image push to registry %s of tenant %s (repository %s) stopped at %s: %v", target.Registry, target.Tenant, target.Repository, step, err)
	return reply(RegistryPushReply{Code: code, Reason: reason})
}

// readRegistryPushFrame reads one frame of the stream under the idle limit.
func readRegistryPushFrame(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64) (sfcp.Frame, error) {
	deadline := time.Now().Add(registryPushIdle)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := ctx.Err(); err != nil {
		return sfcp.Frame{}, err
	}
	if err := stream.SetDeadline(deadline); err != nil {
		return sfcp.Frame{}, err
	}
	f, err := sfcp.ReadFrame(stream, 128<<10)
	if err != nil {
		return sfcp.Frame{}, err
	}
	if f.Purpose != sfcp.RegistryPush || f.Request != id || conn.Admit(f, sfcp.RegistryPush, false) != nil {
		return sfcp.Frame{}, sfcp.ErrFrame
	}
	return f, nil
}

// registryPushBody is the byte stream of one bulk step: the chunks, in
// order, each checked against the step's header digest. A chunk is held only
// until it is read, so the memory of a push is a chunk, not a layer.
type registryPushBody struct {
	ctx       context.Context
	conn      *sfcp.Session
	stream    sfcp.Stream
	id        uint64
	header    [32]byte
	offset    uint64
	remaining uint64
	pending   int
	data      []byte
}

func (b *registryPushBody) Read(p []byte) (int, error) {
	if b.pending == 0 {
		if b.remaining == 0 {
			return 0, io.EOF
		}
		f, err := readRegistryPushFrame(b.ctx, b.conn, b.stream, b.id)
		if err != nil {
			return 0, err
		}
		data, err := sfcp.Chunk(f, b.header, b.offset, b.remaining)
		if err != nil {
			clear(f.Fields[1].Value)
			return 0, err
		}
		b.data, b.pending = data, len(data)
		b.offset += uint64(len(data))
		b.remaining -= uint64(len(data))
	}
	n := copy(p, b.data[len(b.data)-b.pending:])
	b.pending -= n
	if b.pending == 0 {
		clear(b.data)
		b.data = nil
	}
	return n, nil
}

// RegistryPushClient is the user side of one push stream. It does one thing
// at a time: a method sends its step (and chunks) and reads the answer.
type RegistryPushClient struct {
	ctx    context.Context
	cancel context.CancelFunc
	conn   *sfcp.Session
	stream sfcp.Stream
	id     uint64
	begin  [32]byte
	closed bool
	resume bool
}

// OpenRegistryPush signs and sends Begin to peer and waits for "ready". The
// refusal of a registry that cannot be pushed to comes back as *Error.
func (c Client) OpenRegistryPush(base context.Context, peer sfcp.Peer, session access.Session, target RegistryPushTarget) (*RegistryPushClient, error) {
	p, err := c.openRegistryPush(base, peer, session, target, true)
	// A node from before resumable blobs refuses the request itself, with
	// no reason: ask it for whole blobs.
	var refused *Error
	if errors.As(err, &refused) && refused.Code == "denied" && refused.Refusal == nil {
		return c.openRegistryPush(base, peer, session, target, false)
	}
	return p, err
}

func (c Client) openRegistryPush(base context.Context, peer sfcp.Peer, session access.Session, target RegistryPushTarget, resume bool) (*RegistryPushClient, error) {
	if c.Verify(session) != nil || c.Mesh == nil || c.Self == nil || c.Self.Public != [32]byte(c.Mesh.LocalKey()) {
		return nil, sfcp.ErrAdmission
	}
	now := time.Now().Unix()
	q := RegistryPushBegin{Schema: 1, Tenant: target.Tenant, Registry: target.Registry, Repository: target.Repository, ExpiresAt: min(now+registryPushSeconds, session.ExpiresAt), Resume: resume}
	if _, err := rand.Read(q.Nonce[:]); err != nil {
		return nil, err
	}
	if !q.valid(now) {
		return nil, sfcp.ErrAdmission
	}
	ctx, cancel := context.WithDeadline(base, time.Unix(q.ExpiresAt, 0))
	ok := false
	defer func() {
		if !ok {
			cancel()
		}
	}()
	setup, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	conn, err := c.Mesh.Dial(setup, peer)
	if err != nil {
		return nil, &Error{Code: "transport", Phase: sfcp.NotSent, Cause: err}
	}
	body, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	defer clear(body)
	raw, err := json.Marshal(Envelope{Body: body, Session: &session, Signature: ed25519.Sign(c.Self.Private, access.RequestBytes(session, conn.PeerChallenge(), body))})
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	begin := sha256.Sum256(raw)
	stream, err := conn.OpenRegistryPushStream(setup)
	if err != nil {
		return nil, err
	}
	p := &RegistryPushClient{ctx: ctx, cancel: cancel, conn: conn, stream: stream, id: c.Mesh.NextRequest(), begin: begin}
	if err = p.deadline(); err != nil {
		p.abort()
		return nil, err
	}
	if err = sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.RegistryPush, Kind: sfcp.KindRequest, Request: p.id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: begin[:]}}}); err != nil {
		p.abort()
		return nil, err
	}
	reply, err := p.reply(begin)
	if err != nil {
		p.abort()
		return nil, err
	}
	if reply.Code != "ready" {
		p.abort()
		return nil, pushError(reply)
	}
	ok = true
	p.resume = reply.Resume
	return p, nil
}

func (p *RegistryPushClient) deadline() error {
	deadline := time.Now().Add(registryPushIdle)
	if end, ok := p.ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := p.ctx.Err(); err != nil {
		return err
	}
	return p.stream.SetDeadline(deadline)
}

func (p *RegistryPushClient) abort() {
	p.closed = true
	p.stream.CancelRead(0)
	p.stream.CancelWrite(0)
	_ = p.stream.Close()
	p.cancel()
}

// reply reads the answer to the frame with digest header.
func (p *RegistryPushClient) reply(header [32]byte) (RegistryPushReply, error) {
	if err := p.deadline(); err != nil {
		return RegistryPushReply{}, err
	}
	f, err := sfcp.ReadFrame(p.stream, 128<<10)
	if err != nil {
		return RegistryPushReply{}, err
	}
	if f.Purpose != sfcp.RegistryPush || f.Kind != sfcp.KindResponse || f.Request != p.id || !bytes.Equal(f.Fields[1].Value, header[:]) || p.conn.Admit(f, sfcp.RegistryPush, false) != nil {
		return RegistryPushReply{}, sfcp.ErrFrame
	}
	r, err := schema.Decode[RegistryPushReply](f.Fields[0].Value)
	clear(f.Fields[0].Value)
	if err != nil || r.Schema != 1 || r.Refusal != nil && !r.Refusal.Valid() || r.Reason != "" && !registryclient.ValidResultCode(r.Reason) {
		return RegistryPushReply{}, sfcp.ErrFrame
	}
	return r, nil
}

// step sends one step and returns the digest its chunks and answer carry.
func (p *RegistryPushClient) step(s RegistryPushStep) ([32]byte, error) {
	s.Schema = 1
	if p.closed || !s.valid() {
		return [32]byte{}, sfcp.ErrAdmission
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return [32]byte{}, err
	}
	header := sha256.Sum256(raw)
	if err = p.deadline(); err != nil {
		return header, err
	}
	err = sfcp.WriteFrame(p.stream, sfcp.Frame{Purpose: sfcp.RegistryPush, Kind: sfcp.KindRecord, Request: p.id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: p.begin[:]}}})
	return header, err
}

func (p *RegistryPushClient) answer(header [32]byte) (RegistryPushReply, error) {
	r, err := p.reply(header)
	if err != nil {
		p.abort()
		return r, err
	}
	if r.Code != "ok" {
		p.abort()
		return r, pushError(r)
	}
	return r, nil
}

// Have reports whether the registry holds blob digest.
func (p *RegistryPushClient) Have(digest string) (bool, error) {
	header, err := p.step(RegistryPushStep{Op: "have", Digest: digest})
	if err != nil {
		p.abort()
		return false, err
	}
	r, err := p.answer(header)
	return r.Have, err
}

// send writes size bytes of body as chunks bound to header.
func (p *RegistryPushClient) send(header [32]byte, size int64, body io.Reader) error {
	w := &sfcp.ChunkWriter{Stream: p.stream, Purpose: sfcp.RegistryPush, Request: p.id, Header: header, Check: p.deadline}
	n, err := io.Copy(w, io.LimitReader(body, size))
	if err != nil {
		return err
	}
	if n != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// Resumable reports whether the node keeps parts of a blob for a later push.
func (p *RegistryPushClient) Resumable() bool { return p.resume }

// OpenUpload continues upload id ("" for none) of blob digest, or starts
// one. It returns the upload's ID and how many bytes it holds already.
func (p *RegistryPushClient) OpenUpload(digest string, size int64, id string) (string, int64, error) {
	if !p.resume {
		return "", 0, sfcp.ErrAdmission
	}
	header, err := p.step(RegistryPushStep{Op: "upload", Digest: digest, Size: size, Upload: id})
	if err != nil {
		p.abort()
		return "", 0, err
	}
	r, err := p.answer(header)
	if err == nil && (!registryclient.ValidUploadID(r.Upload) || r.Offset < 0 || r.Offset > size) {
		p.abort()
		err = sfcp.ErrFrame
	}
	return r.Upload, r.Offset, err
}

// FinishUpload sends the rest of blob digest, from offset, into upload id.
// body holds the size-offset bytes that remain.
func (p *RegistryPushClient) FinishUpload(id, digest string, offset, size int64, body io.Reader) error {
	header, err := p.step(RegistryPushStep{Op: "blob", Digest: digest, Size: size, Upload: id, Offset: offset})
	if err == nil {
		err = p.send(header, size-offset, body)
	}
	if err != nil {
		err = p.sendFailed(header, err)
		p.abort()
		return err
	}
	_, err = p.answer(header)
	return err
}

// PutBlob uploads size bytes under digest. The registry checks the digest;
// a mismatch or any failure ends the stream.
func (p *RegistryPushClient) PutBlob(digest string, size int64, body io.Reader) error {
	header, err := p.step(RegistryPushStep{Op: "blob", Digest: digest, Size: size})
	if err == nil {
		err = p.send(header, size, body)
	}
	if err != nil {
		err = p.sendFailed(header, err)
		p.abort()
		return err
	}
	_, err = p.answer(header)
	return err
}

// sendFailed prefers the node's own answer to a failed send: a registry that
// refuses a blob early closes the stream while chunks are still being sent.
func (p *RegistryPushClient) sendFailed(header [32]byte, err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return err // the caller's own body ended early; the node waits for more
	}
	if r, e := p.reply(header); e == nil && r.Code != "ok" {
		return pushError(r)
	}
	return err
}

// PutManifest stores a manifest under ref (a tag or a digest) and returns
// the digest the registry computed.
func (p *RegistryPushClient) PutManifest(ref, mediaType string, raw []byte) (string, error) {
	header, err := p.step(RegistryPushStep{Op: "manifest", Ref: ref, MediaType: mediaType, Size: int64(len(raw))})
	if err == nil {
		err = p.send(header, int64(len(raw)), bytes.NewReader(raw))
	}
	if err != nil {
		err = p.sendFailed(header, err)
		p.abort()
		return "", err
	}
	r, err := p.answer(header)
	return r.Digest, err
}

// Close ends the push cleanly: it sends "done" and waits for the answer.
func (p *RegistryPushClient) Close() error {
	if p.closed {
		return nil
	}
	header, err := p.step(RegistryPushStep{Op: "done"})
	if err == nil {
		_, err = p.answer(header)
	}
	if err != nil {
		return err
	}
	p.abort()
	return nil
}

// pushError is the client error of a refusing answer; a registry failure's
// reason code is its Cause.
func pushError(r RegistryPushReply) error {
	e := &Error{Code: r.Code, Phase: sfcp.Completed, Refusal: r.Refusal}
	if r.Reason != "" {
		e.Cause = errors.New("registry " + r.Reason)
	}
	return e
}
