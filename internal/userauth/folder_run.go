// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// After the commit of a build the builder node keeps the stream: it answers
// "waiting", "log" and "running" until "done", and the client sends a
// "running" step while it reads. Either side ending the stream ends the build.

const (
	// FolderLogBytes bounds one "log" reply.
	FolderLogBytes = 64 << 10
	// folderLogBacklog is the log a slow reader may leave unread before the
	// oldest part is dropped.
	folderLogBacklog = 1 << 20
	folderBeat       = 30 * time.Second
)

// FolderRunner is a FolderSink that builds what it received.
type FolderRunner interface {
	FolderSink
	// Run builds the committed folder and returns the result. ctx ends when
	// the client is gone. report never blocks.
	Run(ctx context.Context, permit buildpermit.Signed, report func(FolderBuildReply)) imagebuild.JobResult
}

// folderDeadlines sets the deadline of one direction where the stream can.
func folderReadDeadline(stream sfcp.Stream) error {
	at := time.Now().Add(folderBuildIdle)
	if d, ok := stream.(sfcp.DuplexStream); ok {
		return d.SetReadDeadline(at)
	}
	return stream.SetDeadline(at)
}

func folderWriteDeadline(stream sfcp.Stream) error {
	at := time.Now().Add(folderBuildIdle)
	if d, ok := stream.(sfcp.DuplexStream); ok {
		return d.SetWriteDeadline(at)
	}
	return stream.SetDeadline(at)
}

// folderBacklog holds the replies a client has not read yet.
type folderBacklog struct {
	mu      sync.Mutex
	replies []FolderBuildReply
	logs    int
	dropped uint64
	ready   chan struct{}
}

func (b *folderBacklog) add(r FolderBuildReply) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(r.Data) > FolderLogBytes {
		head := r
		head.Data = slices.Clone(r.Data[:FolderLogBytes])
		b.push(head)
		r.Data = r.Data[FolderLogBytes:]
	}
	r.Data = slices.Clone(r.Data)
	b.push(r)
	select {
	case b.ready <- struct{}{}:
	default:
	}
}

func (b *folderBacklog) push(r FolderBuildReply) {
	b.replies = append(b.replies, r)
	b.logs += len(r.Data)
	for i := 0; b.logs > folderLogBacklog && i < len(b.replies); {
		if n := len(b.replies[i].Data); n != 0 {
			b.logs -= n
			b.dropped += uint64(n)
			b.replies = slices.Delete(b.replies, i, i+1)
			continue
		}
		i++
	}
}

// next takes the oldest reply; a log reply says how much was dropped before it.
func (b *folderBacklog) next() (FolderBuildReply, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.replies) == 0 {
		return FolderBuildReply{}, false
	}
	r := b.replies[0]
	b.replies = b.replies[1:]
	b.logs -= len(r.Data)
	if len(r.Data) != 0 || r.Code == "done" {
		r.Dropped, b.dropped = b.dropped, 0
	}
	return r, true
}

// runFolder follows the build of a committed folder on the builder node.
func runFolder(base context.Context, conn *sfcp.Session, stream sfcp.Stream, id uint64, begin, header [32]byte, runner FolderRunner, permit buildpermit.Signed) error {
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { stream.CancelRead(1) })
	defer stop()
	// The client's beats: their end is the client's.
	go func() {
		defer cancel()
		for {
			if folderReadDeadline(stream) != nil {
				return
			}
			f, err := sfcp.ReadFrame(stream, 256<<10)
			if err != nil || f.Purpose != sfcp.FolderBuild || f.Request != id || f.Kind != sfcp.KindRecord || conn.Admit(f, sfcp.FolderBuild, false) != nil {
				return
			}
		}
	}()
	backlog := &folderBacklog{ready: make(chan struct{}, 1)}
	result := make(chan imagebuild.JobResult, 1)
	go func() { result <- runner.Run(ctx, permit, backlog.add) }()
	beat := time.NewTicker(folderBeat)
	defer beat.Stop()
	write := func(r FolderBuildReply) error {
		if err := folderWriteDeadline(stream); err != nil {
			return err
		}
		return folderReply(stream, id, header, r)
	}
	var failed error
	send := func(r FolderBuildReply) {
		if failed == nil {
			if failed = write(r); failed != nil {
				cancel()
			}
		}
	}
	drain := func() {
		for r, ok := backlog.next(); ok; r, ok = backlog.next() {
			send(r)
		}
	}
	for {
		select {
		case <-backlog.ready:
			drain()
		case <-beat.C:
			send(FolderBuildReply{Code: "running"})
		case r := <-result:
			backlog.add(FolderBuildReply{Code: "done", Result: &r})
			drain()
			return failed
		}
	}
}

// folderPermit checks that the permit of a commit names what was sent.
func folderPermit(p *buildpermit.Signed, session access.Session, q FolderBuildBegin, folder [32]byte) bool {
	if p == nil || !p.Valid() {
		return false
	}
	v := p.Permit
	a, errA := json.Marshal(p.Session)
	b, errB := json.Marshal(session)
	return errA == nil && errB == nil && sha256.Sum256(a) == sha256.Sum256(b) && v.Tenant == q.Tenant && v.ID == q.ID && v.Node == q.Node && v.Repository == q.Repository && slices.Equal(v.Tags, q.Tags) && v.Dockerfile == q.Dockerfile && v.Folder == folder
}

// buildPermit signs what the builder node may do for q with folder.
func (p *folderSender) buildPermit(q FolderBuildBegin, folder *imagebuild.Folder, ready FolderBuildReply) (*buildpermit.Signed, error) {
	body, err := folder.ReadFile(q.Dockerfile)
	if err != nil {
		return nil, err
	}
	platforms := q.Platforms
	if len(platforms) == 0 {
		platforms = ready.Platforms
	}
	var images []string
	for _, platform := range platforms {
		plan, err := imagebuild.AnalyzeDockerfile(body, imagebuild.DockerfileOptions{Platform: platform, BuildPlatform: ready.BuildPlatform, Arguments: q.Arguments})
		if err != nil {
			return nil, fmt.Errorf("%s cannot be built: %w", q.Dockerfile, err)
		}
		for _, source := range plan.Sources {
			if !slices.Contains(images, source.Reference) {
				images = append(images, source.Reference)
			}
		}
	}
	slices.Sort(images)
	now := time.Now().Unix()
	permit := buildpermit.Permit{Schema: 1, Cluster: p.session.Cluster, Tenant: q.Tenant, ID: q.ID, Node: q.Node, Repository: q.Repository, Tags: q.Tags, Dockerfile: q.Dockerfile, Folder: folder.List.Digest(), Images: images, SignedAt: now, Until: now + ready.Seconds}
	if !permit.Shape() {
		return nil, errors.New("the build names too many images, or the builder node's time limit is unusable")
	}
	return &buildpermit.Signed{Permit: permit, Session: p.session, Signature: ed25519.Sign(p.self.Private, buildpermit.Bytes(permit))}, nil
}

// BuildFolder sends folder and follows its build until the result. event gets
// each "waiting" and "log" reply.
func (c Client) BuildFolder(base context.Context, peer sfcp.Peer, session access.Session, q FolderBuildBegin, folder *imagebuild.Folder, progress func(FolderSent, int64), event func(FolderBuildReply)) (FolderSent, imagebuild.JobResult, error) {
	var none imagebuild.JobResult
	p, q, done, err := c.openFolderSend(base, peer, session, q)
	if err != nil {
		return FolderSent{}, none, err
	}
	defer done()
	p.build = folder
	sent, err := p.send(q, folder, progress)
	if err != nil {
		return sent, none, err
	}
	result, err := p.follow(base, event)
	return sent, result, err
}

// follow reads the build's replies, which outlive the Begin.
func (p *folderSender) follow(base context.Context, event func(FolderBuildReply)) (imagebuild.JobResult, error) {
	var none imagebuild.JobResult
	ctx, cancel := context.WithCancel(base)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { p.stream.CancelRead(1); p.stream.CancelWrite(1) })
	defer stop()
	go func() {
		beat := time.NewTicker(folderBeat)
		defer beat.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-beat.C:
				if folderWriteDeadline(p.stream) != nil {
					return
				}
				if _, err := p.write(FolderBuildStep{Op: "running"}); err != nil {
					return
				}
			}
		}
	}()
	for {
		if err := folderReadDeadline(p.stream); err != nil {
			return none, err
		}
		f, err := sfcp.ReadFrame(p.stream, 256<<10)
		if err != nil {
			return none, errors.Join(ctx.Err(), err)
		}
		r, err := p.decode(f, p.committed)
		if err != nil {
			return none, err
		}
		switch r.Code {
		case "waiting", "log":
			if event != nil {
				event(r)
			}
		case "running":
		case "done":
			if r.Result == nil {
				return none, sfcp.ErrFrame
			}
			if r.Dropped != 0 && event != nil {
				event(FolderBuildReply{Code: "log", Dropped: r.Dropped})
			}
			return *r.Result, nil
		default:
			return none, &FolderBuildError{Code: r.Code}
		}
	}
}
