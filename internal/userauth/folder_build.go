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
	"runtime"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Folder build transfer (sfcp.FolderBuild). The client signs a Begin that
// names the build, lists the folder, sends the contents the builder node asks
// for in pieces and signs the folder's digest once at the end. Pieces carry no
// signature of their own and nothing is written to the cluster state.
const (
	folderBuildSeconds = 3600
	folderBuildIdle    = 60 * time.Second
	folderPageBudget   = 96 << 10
	folderWireMax      = imagebuild.FolderPieceBytes + 1<<10
)

// FolderBuildBegin names what a folder is sent for: a build (Repository, Tags
// and Dockerfile), or a new version of the upload context Context, sent as the
// one entry imagebuild.ContextZIPName; never both. The final signature is bound
// to it through its digest.
type FolderBuildBegin struct {
	Schema     uint8
	Tenant, ID string
	Context    string            `json:",omitempty"`
	Repository string            `json:",omitempty"`
	Tags       []string          `json:",omitempty"`
	Platforms  []string          `json:",omitempty"`
	Dockerfile string            `json:",omitempty"`
	Arguments  map[string]string `json:",omitempty"`
	Node       string
	ExpiresAt  int64
	Nonce      [32]byte
}

func (q FolderBuildBegin) valid(now int64) bool {
	image := false
	if q.Context == "" {
		spec := imagebuild.ContextSpec{Arguments: q.Arguments, Repository: q.Repository, Tags: q.Tags, Platforms: q.Platforms, Dockerfile: q.Dockerfile}
		image = spec.ValidImage()
	} else {
		image = lifecycle.ValidID(q.Context) && q.Repository == "" && len(q.Tags) == 0 && len(q.Platforms) == 0 && q.Dockerfile == "" && len(q.Arguments) == 0
	}
	return q.Schema == 1 && lifecycle.ValidID(q.Tenant) && lifecycle.ValidID(q.ID) && q.Node != "" && len(q.Node) <= 128 && image && q.Nonce != ([32]byte{}) && q.ExpiresAt > now && q.ExpiresAt-now <= folderBuildSeconds
}

// FolderBuildStep is one step after Begin: "list" (a page of entries, More
// until the last), "piece" (Size compressed bytes of chunks follow) and
// "commit" (the folder digest, signed).
type FolderBuildStep struct {
	Schema    uint8
	Op        string
	Entries   imagebuild.FolderList `json:",omitempty"`
	More      bool                  `json:",omitempty"`
	Size      int                   `json:",omitempty"`
	Folder    [32]byte              `json:",omitzero"`
	Signature []byte                `json:",omitempty"`
	// Permit comes with the commit of a build.
	Permit *buildpermit.Signed `json:",omitempty"`
}

// FolderCommit is what the client signs at the end. Begin is the digest of the
// Begin body, so the one signature binds the build's name, tenant, image,
// tags, Dockerfile, arguments and builder node to the folder.
type FolderCommit struct {
	Begin, Folder [32]byte
}

// FolderBuildReply answers Begin and every step. Codes: "ready", "need" (a
// page of what to send, More until the last), "ok", "denied", "no-policy",
// "not-builder", "busy", "too-large", "no-dockerfile", "digest", "invalid",
// "unavailable", "no-state" (the server cannot read the cluster state now) and
// "storage"; for a context ZIP also "id-used",
// "context-changed", "stale-id" and "bad-zip". The "ok" that answers the commit of a context
// ZIP carries Saved, the evidence to publish.
type FolderBuildReply struct {
	Schema uint8
	Code   string
	Needs  []imagebuild.FolderNeed `json:",omitempty"`
	More   bool                    `json:",omitempty"`
	Saved  *imagebuild.SavedZIP    `json:",omitempty"`
	// "ready" for a build: how long the permit may last from its signing and
	// what the Dockerfile is read for.
	Seconds       int64    `json:",omitempty"`
	Platforms     []string `json:",omitempty"`
	BuildPlatform string   `json:",omitempty"`
	// "waiting": what for and at most how long; "log": the output and how
	// much before it was dropped; "done": the result.
	Reason  string                `json:",omitempty"`
	Limit   int64                 `json:",omitempty"`
	Data    []byte                `json:",omitempty"`
	Dropped uint64                `json:",omitempty"`
	Result  *imagebuild.JobResult `json:",omitempty"`
}

// FolderSink is the builder node's side of one accepted folder.
type FolderSink interface {
	Needs() []imagebuild.FolderNeed
	Piece(compressed []byte) error
	// Commit keeps the folder; it is called after the signature over its
	// digest verified. For a context ZIP it returns the saved evidence.
	Commit() (*imagebuild.SavedZIP, error)
	Close()
}

// ErrFolderBusy is what FolderTarget.Open returns to answer "busy".
var ErrFolderBusy = imagebuild.ErrFolderBusy

// Reasons a builder node refuses a context ZIP, returned by FolderTarget.Open
// or FolderSink.Commit and answered with the code of the same name.
var (
	ErrUploadIDUsed  = errors.New("the upload ID names another file or a published version")
	ErrUploadContext = errors.New("no upload build context that takes this ZIP on the builder node")
	ErrUploadStale   = errors.New("the ZIP kept under this upload ID can no longer be published")
	ErrContextZIP    = errors.New("not a context ZIP with the context's Dockerfile")
)

// FolderTarget is what the builder node does with an accepted Begin.
type FolderTarget struct {
	// Limit is the largest total file size of the folder.
	Limit int64
	Open  func(context.Context, imagebuild.FolderList) (FolderSink, error)
}

// FolderTargetOpener is Service.FolderBuilds: the builder node's handling of
// an accepted Begin. It is set only on servers that build.
type FolderTargetOpener func(context.Context, access.Session, FolderBuildBegin, control.FolderBuildPlace) (FolderTarget, string)

// folderPlace judges the Begin on the current quorum view.
func (s Service) folderPlace(base context.Context, session access.Session, q FolderBuildBegin) (control.FolderBuildPlace, string) {
	admit, done := context.WithTimeout(base, 5*time.Second)
	defer done()
	view, err := s.authenticationView(admit)
	if err != nil {
		logsub.Warnf(logsub.Vault, "folder build %s of tenant %s refused: the cluster state cannot be read: %v", q.ID, q.Tenant, err)
		return control.FolderBuildPlace{}, "no-state"
	}
	if s.Enabled != nil && !s.Enabled(view.State) {
		logsub.Warnf(logsub.Vault, "folder build %s of tenant %s refused: user access is not enabled on the state", q.ID, q.Tenant)
		return control.FolderBuildPlace{}, "unavailable"
	}
	if q.Context != "" {
		return s.Policy.FolderContextPlace(view.State, session, time.Now().Unix(), q.Tenant, q.Node)
	}
	return s.Policy.FolderBuildPlace(view.State, session, time.Now().Unix(), q.Tenant, q.Node)
}

func folderReply(stream sfcp.Stream, id uint64, header [32]byte, r FolderBuildReply) error {
	r.Schema = 1
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return sfcp.WriteFrame(stream, sfcp.Frame{Purpose: sfcp.FolderBuild, Kind: sfcp.KindResponse, Request: id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: header[:]}}})
}

func folderDeadline(ctx context.Context, stream sfcp.Stream) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	deadline := time.Now().Add(folderBuildIdle)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	return stream.SetDeadline(deadline)
}

func readFolderFrame(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64) (sfcp.Frame, error) {
	if err := folderDeadline(ctx, stream); err != nil {
		return sfcp.Frame{}, err
	}
	f, err := sfcp.ReadFrame(stream, 256<<10)
	if err != nil {
		return sfcp.Frame{}, err
	}
	if f.Purpose != sfcp.FolderBuild || f.Request != id || conn.Admit(f, sfcp.FolderBuild, false) != nil {
		return sfcp.Frame{}, sfcp.ErrFrame
	}
	return f, nil
}

// readFolderStep reads the next step frame of the stream that opened with
// begin, and returns the digest its answer and chunks carry.
func readFolderStep(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64, begin [32]byte) (FolderBuildStep, [32]byte, error) {
	f, err := readFolderFrame(ctx, conn, stream, id)
	if err != nil {
		return FolderBuildStep{}, [32]byte{}, err
	}
	if f.Kind != sfcp.KindRecord || !bytes.Equal(f.Fields[1].Value, begin[:]) {
		return FolderBuildStep{}, [32]byte{}, sfcp.ErrFrame
	}
	step, err := schema.Decode[FolderBuildStep](f.Fields[0].Value)
	if err != nil || step.Schema != 1 {
		return FolderBuildStep{}, [32]byte{}, sfcp.ErrFrame
	}
	return step, sha256.Sum256(f.Fields[0].Value), nil
}

func (s Service) handleFolderBuild(base context.Context, conn *sfcp.Session, stream sfcp.Stream, frame sfcp.Frame) error {
	if frame.Kind != sfcp.KindRequest && frame.Kind != sfcp.KindRelay {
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
	respond := func(code string) error {
		return folderReply(stream, frame.Request, header, FolderBuildReply{Code: code})
	}
	q, err := schema.Decode[FolderBuildBegin](envelope.Body)
	if err != nil || envelope.Session == nil || !q.valid(time.Now().Unix()) || q.ExpiresAt > envelope.Session.ExpiresAt {
		return respond("denied")
	}
	binding, err := s.streamBinding(conn, frame.Kind, envelope)
	if err != nil || binding.key != envelope.Session.Key {
		return respond("denied")
	}
	session := *envelope.Session
	ctx, cancel := context.WithDeadline(base, time.Unix(q.ExpiresAt, 0))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { stream.CancelRead(1); stream.CancelWrite(1) })
	defer stop()
	judge := s.folderPlace
	if s.folderJudge != nil {
		judge = s.folderJudge
	} else if !s.Engine.ClusterFeatures().Has(buildinfo.AppFolderBuildV1) {
		logsub.Changed(logsub.Vault, "folder-build/unsupported", "folder build: refused: not every server of the cluster announces app-folder-build")
		return respond("unsupported")
	}
	logsub.ClearChanged(logsub.Vault, "folder-build/unsupported")
	place, code := judge(ctx, session, q)
	if code != "ok" {
		return respond(code)
	}
	if place.Owner != s.Self.Public {
		if frame.Kind == sfcp.KindRelay {
			return respond("not-builder") // relayed once, never onward
		}
		relay := ctx
		if q.Context == "" {
			// The builder node ends a send at its time; a build outlives it.
			stop()
			relay = base
		}
		return s.forwardFolderBuild(relay, conn, stream, frame.Request, header, envelope, binding, place.Owner, q.ID)
	}
	if s.FolderBuilds == nil {
		logsub.Warnf(logsub.Vault, "folder build %s of tenant %s refused: this server does not take folders", q.ID, q.Tenant)
		return respond("unavailable")
	}
	target, code := s.FolderBuilds(ctx, session, q, place)
	if code != "ok" {
		return respond(code)
	}
	ready := FolderBuildReply{Code: "ready"}
	if q.Context == "" {
		ready.Seconds = control.FolderPermitWait + int64(place.Policy.Seconds)
		ready.Platforms, ready.BuildPlatform = place.Policy.Platforms, runtime.GOOS+"/"+runtime.GOARCH
	}
	if err = folderReply(stream, frame.Request, header, ready); err != nil {
		return err
	}
	// A send can run for an hour: the permission and the policy are judged
	// again before the folder is kept.
	recheck := func(total int64) string {
		place, code := judge(ctx, session, q)
		switch {
		case code != "ok":
			return code
		case place.Owner != s.Self.Public:
			return "not-builder"
		case q.Context == "" && total > place.Policy.WorkspaceBytes:
			return "too-large"
		}
		return "ok"
	}
	// A build outlives the Begin it was sent with.
	follow := func(header [32]byte, runner FolderRunner, permit buildpermit.Signed) error {
		stop()
		return runFolder(base, conn, stream, frame.Request, sha256.Sum256(envelope.Body), header, runner, permit)
	}
	return serveFolder(ctx, conn, stream, frame.Request, header, sha256.Sum256(envelope.Body), q, session, binding, target, recheck, follow)
}

// serveFolder takes the list, the pieces and the signed digest of one folder.
func serveFolder(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64, begin, signed [32]byte, q FolderBuildBegin, session access.Session, binding userBinding, target FolderTarget, recheck func(int64) string, follow func([32]byte, FolderRunner, buildpermit.Signed) error) error {
	dockerfile := q.Dockerfile
	var list imagebuild.FolderList
	var last [32]byte
	for {
		step, header, err := readFolderStep(ctx, conn, stream, id, begin)
		if err != nil {
			return err
		}
		if step.Op != "list" || len(step.Entries) == 0 || len(list)+len(step.Entries) > imagebuild.MaxFolderEntries {
			return sfcp.ErrFrame
		}
		list, last = append(list, step.Entries...), header
		if !step.More {
			break
		}
	}
	end := func(header [32]byte, code string) error {
		return folderReply(stream, id, header, FolderBuildReply{Code: code})
	}
	total, err := list.Check(target.Limit)
	if err != nil {
		return end(last, folderCode(err))
	}
	if dockerfile == "" {
		// A context ZIP: the Begin names no Dockerfile.
		if len(list) != 1 || list[0].Path != imagebuild.ContextZIPName || list[0].Kind != imagebuild.FolderFile {
			return end(last, "invalid")
		}
	} else if e, ok := list.Entry(dockerfile); !ok || e.Kind != imagebuild.FolderFile {
		return end(last, "no-dockerfile")
	}
	sink, err := target.Open(ctx, list)
	if errors.Is(err, ErrFolderBusy) {
		return end(last, "busy")
	}
	if err != nil {
		return end(last, folderCode(err))
	}
	defer sink.Close()
	for needs := sink.Needs(); ; {
		page := needs[:min(len(needs), 512)]
		needs = needs[len(page):]
		if err := folderReply(stream, id, last, FolderBuildReply{Code: "need", Needs: page, More: len(needs) != 0}); err != nil {
			return err
		}
		if len(needs) == 0 {
			break
		}
	}
	var wire []byte
	for {
		step, header, err := readFolderStep(ctx, conn, stream, id, begin)
		if err != nil {
			return err
		}
		switch step.Op {
		case "piece":
			if step.Size <= 0 || step.Size > folderWireMax {
				return sfcp.ErrFrame
			}
			wire = wire[:0]
			for len(wire) < step.Size {
				f, err := readFolderFrame(ctx, conn, stream, id)
				if err != nil {
					return err
				}
				data, err := sfcp.FolderChunk(f, header, uint64(len(wire)), uint64(step.Size-len(wire)))
				if err != nil {
					return err
				}
				wire = append(wire, data...)
			}
			if err := sink.Piece(wire); err != nil {
				return end(header, folderCode(err))
			}
			if err := end(header, "ok"); err != nil {
				return err
			}
		case "commit":
			body, _ := json.Marshal(FolderCommit{Begin: signed, Folder: step.Folder})
			if step.Folder != list.Digest() || access.VerifyRequest(session, binding.challenge, body, step.Signature) != nil {
				return end(header, "denied")
			}
			if code := recheck(total); code != "ok" {
				return end(header, code)
			}
			runner, builds := sink.(FolderRunner)
			if builds && q.Context == "" && !folderPermit(step.Permit, session, q, step.Folder) {
				return end(header, "denied")
			}
			saved, err := sink.Commit()
			if err != nil {
				return end(header, folderCode(err))
			}
			if err := folderReply(stream, id, header, FolderBuildReply{Code: "ok", Saved: saved}); err != nil {
				return err
			}
			if builds && q.Context == "" {
				return follow(header, runner, *step.Permit)
			}
			return nil
		default:
			return sfcp.ErrFrame
		}
	}
}

func folderCode(err error) string {
	switch {
	case errors.Is(err, ErrUploadIDUsed):
		return "id-used"
	case errors.Is(err, ErrUploadContext):
		return "context-changed"
	case errors.Is(err, ErrUploadStale):
		return "stale-id"
	case errors.Is(err, imagebuild.ErrTooLarge):
		return "too-large"
	case errors.Is(err, ErrContextZIP):
		return "bad-zip"
	case errors.Is(err, imagebuild.ErrDigest):
		return "digest"
	case errors.Is(err, imagebuild.ErrInvalid), errors.Is(err, imagebuild.ErrConflict):
		return "invalid"
	}
	return "storage"
}

// forwardFolderBuild relays one folder to the builder node: the Begin with
// this member's relay signature, then every frame as it is, both ways.
func (s Service) forwardFolderBuild(ctx context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64, header [32]byte, envelope Envelope, binding userBinding, owner [32]byte, build string) error {
	unavailable := func(format string, args ...any) error {
		logsub.Warnf(logsub.Vault, "folder build %s refused: builder %x: "+format, append([]any{build, owner[:8]}, args...)...)
		return folderReply(stream, id, header, FolderBuildReply{Code: "unavailable"})
	}
	peer, ok := s.Mesh.Peer(sfcp.Identity(owner))
	if !ok || !peer.Member {
		return unavailable("it is not a member this server knows")
	}
	setup, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	next, err := s.Mesh.Dial(setup, peer)
	if err != nil {
		return unavailable("cannot connect: %v", err)
	}
	remote, err := next.OpenFolderBuildStream(setup)
	if err != nil {
		return unavailable("cannot open a stream: %v", err)
	}
	defer func() {
		remote.CancelRead(0)
		remote.CancelWrite(0)
		_ = remote.Close()
	}()
	relayed := envelope
	relayed.Relay = &Relay{Node: s.Self.Public, Target: owner, Caller: binding.key, Challenge: binding.challenge, Connection: next.PeerChallenge()}
	relayed.Relay.Signature = ed25519.Sign(s.Self.Private, RelayBytes(s.Policy.Cluster, relayed))
	raw, err := json.Marshal(relayed)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	if err := folderDeadline(ctx, remote); err != nil {
		return err
	}
	if err := sfcp.WriteFrame(remote, sfcp.Frame{Purpose: sfcp.FolderBuild, Kind: sfcp.KindRelay, Request: id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: digest[:]}}}); err != nil {
		return unavailable("cannot send the request: %v", err)
	}
	// The builder node binds its steps to the relayed Begin, the client to the
	// one it sent: only that digest is rewritten, both ways.
	pipe := func(from *sfcp.Session, in, out sfcp.Stream, old, new [32]byte) error {
		for {
			if err := errors.Join(ctx.Err(), folderReadDeadline(in)); err != nil {
				return err
			}
			f, err := sfcp.ReadFrame(in, 256<<10)
			if err != nil {
				return err
			}
			if f.Purpose != sfcp.FolderBuild || f.Request != id || from.Admit(f, sfcp.FolderBuild, false) != nil {
				return sfcp.ErrFrame
			}
			if bound := len(f.Fields) - 1; bytes.Equal(f.Fields[bound].Value, old[:]) {
				f.Fields[bound].Value = new[:]
			}
			if err := errors.Join(ctx.Err(), folderWriteDeadline(out)); err != nil {
				return err
			}
			if err := sfcp.WriteFrame(out, f); err != nil {
				return err
			}
		}
	}
	back := make(chan error, 1)
	go func() {
		err := pipe(next, remote, stream, digest, header)
		stream.CancelRead(0)
		back <- err
	}()
	err = pipe(conn, stream, remote, header, digest)
	if err != nil && !errors.Is(err, io.EOF) {
		// A client that is gone ends the build, not only its beats.
		remote.CancelWrite(1)
	}
	_ = remote.Close()
	answered := <-back
	if errors.Is(answered, io.EOF) {
		return nil
	}
	return errors.Join(err, answered)
}

// FolderBuildError is a refusal of the builder node or the node in between.
type FolderBuildError struct{ Code string }

func (e *FolderBuildError) Error() string {
	switch e.Code {
	case "denied":
		return "not allowed: a folder build needs the tenant's registry permission"
	case "no-policy":
		return "the tenant has no build policy; set one first with 'sfcli build policy set -f build-policy.yaml'"
	case "not-builder":
		return "that node is not a builder node of the tenant's build policy"
	case "busy":
		return ErrFolderBusy.Error()
	case "too-large":
		return "the folder is larger than the build policy allows"
	case "no-dockerfile":
		return "the folder has no regular file at the Dockerfile path"
	case "invalid":
		return "the builder node refused the folder's list or bytes as invalid"
	case "id-used", "context-changed", "stale-id", "bad-zip":
		return "the builder node refused the ZIP (" + e.Code + ")"
	case "digest":
		return "a file did not arrive as it was listed; send the folder again"
	case "storage":
		return "the builder node could not store the folder"
	case "unavailable":
		return "the builder node cannot be reached"
	case "no-state":
		return "the server cannot read the cluster state now"
	}
	return "the builder node refused the folder (" + e.Code + ")"
}

// FolderSent is what one send moved.
type FolderSent struct {
	Files, Pieces int
	Bytes, Wire   int64
	// Saved is set for a context ZIP: the builder node's evidence to publish.
	Saved *imagebuild.SavedZIP
}

// SendFolder sends folder to the builder node named in q, through peer. A send
// that breaks is run again with the same folder: the node asks only for what
// it does not hold. progress, when set, is called after each piece is stored.
func (c Client) SendFolder(base context.Context, peer sfcp.Peer, session access.Session, q FolderBuildBegin, folder *imagebuild.Folder, progress func(FolderSent, int64)) (FolderSent, error) {
	p, q, done, err := c.openFolderSend(base, peer, session, q)
	if err != nil {
		return FolderSent{}, err
	}
	defer done()
	return p.send(q, folder, progress)
}

// openFolderSend completes q and opens the stream of one folder transfer;
// done releases it.
func (c Client) openFolderSend(base context.Context, peer sfcp.Peer, session access.Session, q FolderBuildBegin) (*folderSender, FolderBuildBegin, func(), error) {
	if c.Verify(session) != nil || c.Mesh == nil || c.Self == nil || c.Self.Public != [32]byte(c.Mesh.LocalKey()) {
		return nil, q, nil, sfcp.ErrAdmission
	}
	now := time.Now().Unix()
	q.Schema, q.ExpiresAt = 1, min(now+folderBuildSeconds, session.ExpiresAt)
	if _, err := rand.Read(q.Nonce[:]); err != nil {
		return nil, q, nil, err
	}
	if !q.valid(now) {
		return nil, q, nil, errors.New("invalid build name, repository, tag, platform, argument or Dockerfile path")
	}
	ctx, cancel := context.WithDeadline(base, time.Unix(q.ExpiresAt, 0))
	setup, done := context.WithTimeout(ctx, 5*time.Second)
	defer done()
	conn, err := c.Mesh.Dial(setup, peer)
	if err != nil {
		cancel()
		return nil, q, nil, &Error{Code: "transport", Phase: sfcp.NotSent, Cause: err}
	}
	stream, err := conn.OpenFolderBuildStream(setup)
	if err != nil {
		cancel()
		return nil, q, nil, err
	}
	p := &folderSender{ctx: ctx, conn: conn, stream: stream, id: c.Mesh.NextRequest(), self: c.Self, session: session}
	return p, q, func() {
		stream.CancelRead(0)
		stream.CancelWrite(0)
		_ = stream.Close()
		cancel()
	}, nil
}

type folderSender struct {
	ctx     context.Context
	conn    *sfcp.Session
	stream  sfcp.Stream
	id      uint64
	begin   [32]byte
	self    *identity.Identity
	session access.Session
	// build is the folder of a send that is followed by its build.
	build     *imagebuild.Folder
	ready     FolderBuildReply
	committed [32]byte
}

func (p *folderSender) reply(header [32]byte) (FolderBuildReply, error) {
	f, err := readFolderFrame(p.ctx, p.conn, p.stream, p.id)
	if err != nil {
		return FolderBuildReply{}, err
	}
	r, err := p.decode(f, header)
	if err != nil {
		return r, err
	}
	if r.Code != "ready" && r.Code != "need" && r.Code != "ok" {
		return r, &FolderBuildError{Code: r.Code}
	}
	return r, nil
}

func (p *folderSender) decode(f sfcp.Frame, header [32]byte) (FolderBuildReply, error) {
	if f.Purpose != sfcp.FolderBuild || f.Request != p.id || p.conn.Admit(f, sfcp.FolderBuild, false) != nil || f.Kind != sfcp.KindResponse || !bytes.Equal(f.Fields[1].Value, header[:]) {
		return FolderBuildReply{}, sfcp.ErrFrame
	}
	r, err := schema.Decode[FolderBuildReply](f.Fields[0].Value)
	if err != nil || r.Schema != 1 {
		return FolderBuildReply{}, sfcp.ErrFrame
	}
	return r, nil
}

func (p *folderSender) step(s FolderBuildStep) ([32]byte, error) {
	s.Schema = 1
	raw, err := json.Marshal(s)
	if err != nil {
		return [32]byte{}, err
	}
	if err := folderDeadline(p.ctx, p.stream); err != nil {
		return sha256.Sum256(raw), err
	}
	return p.write(s)
}

// write sends one step frame without touching the deadlines.
func (p *folderSender) write(s FolderBuildStep) ([32]byte, error) {
	s.Schema = 1
	raw, err := json.Marshal(s)
	if err != nil {
		return [32]byte{}, err
	}
	header := sha256.Sum256(raw)
	return header, sfcp.WriteFrame(p.stream, sfcp.Frame{Purpose: sfcp.FolderBuild, Kind: sfcp.KindRecord, Request: p.id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: p.begin[:]}}})
}

// exchange sends the signed Begin and the list and returns what the builder node
// asks for.
func (p *folderSender) exchange(q FolderBuildBegin, list imagebuild.FolderList) ([]byte, []imagebuild.FolderNeed, error) {
	body, err := json.Marshal(q)
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(Envelope{Body: body, Session: &p.session, Signature: ed25519.Sign(p.self.Private, access.RequestBytes(p.session, p.conn.PeerChallenge(), body))})
	if err != nil {
		return nil, nil, err
	}
	p.begin = sha256.Sum256(raw)
	if err := folderDeadline(p.ctx, p.stream); err != nil {
		return nil, nil, err
	}
	if err := sfcp.WriteFrame(p.stream, sfcp.Frame{Purpose: sfcp.FolderBuild, Kind: sfcp.KindRequest, Request: p.id, Fields: []sfcp.Field{{Tag: 1, Required: true, Value: raw}, {Tag: 2, Required: true, Value: p.begin[:]}}}); err != nil {
		return nil, nil, err
	}
	ready, err := p.reply(p.begin)
	if err != nil {
		return nil, nil, err
	}
	p.ready = ready
	var last [32]byte
	for len(list) != 0 {
		n, size := 0, 0
		for n < len(list) && size < folderPageBudget-8<<10 {
			entry, err := json.Marshal(list[n])
			if err != nil {
				return nil, nil, err
			}
			size += len(entry) + 1
			n++
		}
		if last, err = p.step(FolderBuildStep{Op: "list", Entries: list[:n], More: n < len(list)}); err != nil {
			return nil, nil, err
		}
		list = list[n:]
	}
	var needs []imagebuild.FolderNeed
	for {
		r, err := p.reply(last)
		if err != nil {
			return nil, nil, err
		}
		if r.Code != "need" {
			return nil, nil, sfcp.ErrFrame
		}
		needs = append(needs, r.Needs...)
		if !r.More {
			return body, needs, nil
		}
	}
}

// piece sends one compressed piece and waits until it is stored.
func (p *folderSender) piece(wire []byte) error {
	header, err := p.step(FolderBuildStep{Op: "piece", Size: len(wire)})
	if err != nil {
		return err
	}
	for offset := 0; offset < len(wire); offset += sfcp.FolderChunkSize {
		if err := folderDeadline(p.ctx, p.stream); err != nil {
			return err
		}
		if err := sfcp.WriteFolderChunk(p.stream, p.id, header, uint64(offset), wire[offset:min(offset+sfcp.FolderChunkSize, len(wire))]); err != nil {
			return err
		}
	}
	_, err = p.reply(header)
	return err
}

// commit signs the folder digest and returns the answer; for a context ZIP it
// checks that the evidence names what was sent.
func (p *folderSender) commit(q FolderBuildBegin, body []byte, list imagebuild.FolderList) (*imagebuild.SavedZIP, error) {
	digest := list.Digest()
	commit, err := json.Marshal(FolderCommit{Begin: sha256.Sum256(body), Folder: digest})
	if err != nil {
		return nil, err
	}
	step := FolderBuildStep{Op: "commit", Folder: digest, Signature: ed25519.Sign(p.self.Private, access.RequestBytes(p.session, p.conn.PeerChallenge(), commit))}
	if p.build != nil {
		if step.Permit, err = p.buildPermit(q, p.build, p.ready); err != nil {
			return nil, err
		}
	}
	header, err := p.step(step)
	p.committed = header
	if err != nil {
		return nil, err
	}
	r, err := p.reply(header)
	if err != nil || q.Context == "" {
		return nil, err
	}
	entry := list[0]
	if s := r.Saved; s == nil || !s.Valid() || s.Plan.Tenant != q.Tenant || s.Plan.Context != q.Context || s.Plan.ID != q.ID || s.Plan.Creator != p.session.User || s.Plan.Digest != entry.Digest || s.Plan.Length != entry.Size {
		return nil, sfcp.ErrFrame
	}
	return r.Saved, nil
}

func (p *folderSender) send(q FolderBuildBegin, folder *imagebuild.Folder, progress func(FolderSent, int64)) (FolderSent, error) {
	var sent FolderSent
	body, needs, err := p.exchange(q, folder.List)
	if err != nil {
		return sent, err
	}
	var total int64
	for _, n := range needs {
		total += n.Size - n.Offset
	}
	sent.Files = len(needs)
	err = folder.Pieces(needs, func(wire []byte) error {
		if err := p.piece(wire); err != nil {
			return err
		}
		sent.Pieces++
		sent.Bytes = min(total, int64(sent.Pieces)*imagebuild.FolderPieceBytes)
		sent.Wire += int64(len(wire))
		if progress != nil {
			progress(sent, total)
		}
		return nil
	})
	if err != nil {
		return sent, err
	}
	sent.Saved, err = p.commit(q, body, folder.List)
	return sent, err
}
