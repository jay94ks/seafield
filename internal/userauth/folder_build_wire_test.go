// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/sha256"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/sfcp"
)

const folderTestLimit = 64 << 20

type folderTestSink struct {
	*imagebuild.FolderReceive
	store   *imagebuild.FolderStore
	out     string
	failAt  int
	pieces  int
	commits *int
	atPiece func()
}

func (s *folderTestSink) Piece(p []byte) error {
	if s.atPiece != nil {
		s.atPiece()
	}
	if s.pieces++; s.failAt != 0 && s.pieces > s.failAt {
		return imagebuild.ErrStorage
	}
	return s.FolderReceive.Piece(p)
}

func (s *folderTestSink) Commit() (*imagebuild.SavedZIP, error) {
	if err := s.FolderReceive.Commit(); err != nil {
		return nil, err
	}
	*s.commits++
	return nil, s.Materialize(s.out)
}

// folderCluster is a client, the server it talks to over its Unix socket and a
// builder node that server reaches over QUIC, with the production handlers.
type folderCluster struct {
	client  Client
	session access.Session
	peer    sfcp.Peer
	out     string
	commits int
	failAt  int
	code    string
	// run, when set, makes the builder node build what it receives.
	run func(context.Context, buildpermit.Signed, func(FolderBuildReply)) imagebuild.JobResult
	// atPiece, when set, runs on the builder before each piece is stored.
	atPiece func()
}

func newFolderCluster(t *testing.T, relayed bool) *folderCluster {
	t.Helper()
	_, c, session, frontKey := journalFixture(t)
	builderKey, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "sfc-folder-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	f := &folderCluster{session: session, out: filepath.Join(root, "out"), code: "ok"}
	if err := os.Mkdir(f.out, 0o755); err != nil {
		t.Fatal(err)
	}
	var builderAddress string
	front := c.Peers[0]
	front.Endpoint = "unix://" + filepath.Join(root, "api.sock")
	lookup := func(key sfcp.Identity) (sfcp.Peer, bool) {
		switch key {
		case sfcp.Identity(c.Self.Public):
			return sfcp.Peer{ID: "user", Policy: sfcp.Policy{Key: key, UserAuth: true}}, true
		case front.Key:
			p := front
			p.Member, p.Respond = true, true
			return p, true
		case sfcp.Identity(builderKey.Public):
			return sfcp.Peer{ID: "builder", Endpoint: builderAddress, Policy: sfcp.Policy{Key: key, Member: true, Respond: true}}, true
		}
		return sfcp.Peer{}, false
	}
	transport := func(self *identity.Identity) *sfcp.Transport {
		x, err := sfcp.NewTransport(self, c.Cluster, lookup)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { x.Close() })
		return x
	}
	store := filepath.Join(root, "store")
	owner := [32]byte(frontKey.Public)
	if relayed {
		owner = builderKey.Public
	}
	judge := func(_ context.Context, _ access.Session, q FolderBuildBegin) (control.FolderBuildPlace, string) {
		if q.Tenant != "tenant" {
			return control.FolderBuildPlace{}, "denied"
		}
		return control.FolderBuildPlace{Owner: owner, Policy: imagebuild.Policy{WorkspaceBytes: folderTestLimit, Seconds: 600, Platforms: []string{"linux/amd64"}}}, f.code
	}
	open := func(context.Context, access.Session, FolderBuildBegin, control.FolderBuildPlace) (FolderTarget, string) {
		return FolderTarget{Limit: folderTestLimit, Open: func(_ context.Context, list imagebuild.FolderList) (FolderSink, error) {
			s, err := imagebuild.OpenFolderStore(store)
			if err != nil {
				return nil, err
			}
			t.Cleanup(func() { s.Close() })
			r, err := s.Receive(list, folderTestLimit)
			if err != nil {
				return nil, err
			}
			sink := &folderTestSink{FolderReceive: r, store: s, out: f.out, failAt: f.failAt, commits: &f.commits, atPiece: f.atPiece}
			if f.run != nil {
				if err := os.RemoveAll(f.out); err != nil || os.Mkdir(f.out, 0o755) != nil {
					return nil, imagebuild.ErrStorage
				}
				return folderTestRunner{sink, f.run}, nil
			}
			return sink, nil
		}}, "ok"
	}
	serve := func(x *sfcp.Transport, self *identity.Identity, builds FolderTargetOpener) {
		service := Service{Mesh: x, Self: self, Policy: control.Policy{Cluster: c.Cluster}, FolderBuilds: builds, folderJudge: judge}
		if err := x.OnManagement(sfcp.FolderBuild, service.handleFolderBuild); err != nil {
			t.Fatal(err)
		}
	}
	frontMesh := transport(frontKey)
	if relayed {
		builder := transport(builderKey)
		serve(builder, builderKey, open)
		if err := builder.Listen("127.0.0.1:0"); err != nil {
			t.Fatal(err)
		}
		builderAddress = builder.Addr().String()
		serve(frontMesh, frontKey, nil)
	} else {
		serve(frontMesh, frontKey, open)
	}
	if err := frontMesh.ListenUnix(filepath.Join(root, "api.sock")); err != nil {
		t.Fatal(err)
	}
	c.Mesh = transport(c.Self)
	f.client, f.peer = c, front
	return f
}

func (f *folderCluster) send(t *testing.T, dir, tenant string) (FolderSent, error) {
	t.Helper()
	folder, err := imagebuild.ScanFolder(context.Background(), dir, "Dockerfile", folderTestLimit)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	return f.client.SendFolder(ctx, f.peer, f.session, FolderBuildBegin{Tenant: tenant, ID: "web-1", Repository: "shop/web", Tags: []string{"1"}, Dockerfile: "Dockerfile", Node: "node-a"}, folder, nil)
}

func TestFolderBuildSendDirectAndRelayed(t *testing.T) {
	for name, relayed := range map[string]bool{"direct": false, "relayed": true} {
		t.Run(name, func(t *testing.T) {
			f := newFolderCluster(t, relayed)
			dir := t.TempDir()
			big := make([]byte, 3<<20+5)
			rand.New(rand.NewSource(3)).Read(big)
			// Enough entries that the list takes more than one page and the
			// needs more than one answer.
			for i := range 1500 {
				p := filepath.Join(dir, "src", string(rune('a'+i%26)), "file-with-a-reasonably-long-name-"+time.Duration(i).String())
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(p), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for n, body := range map[string][]byte{"Dockerfile": []byte("FROM scratch\n"), "big": big} {
				if err := os.WriteFile(filepath.Join(dir, n), body, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			sent, err := f.send(t, dir, "tenant")
			if err != nil {
				t.Fatal(err)
			}
			if sent.Files != 1502 || sent.Pieces < 4 || f.commits != 1 {
				t.Fatalf("sent %+v, commits %d", sent, f.commits)
			}
			got, err := os.ReadFile(filepath.Join(f.out, "big"))
			if err != nil || string(got) != string(big) {
				t.Fatal("content lost", err)
			}
			if err := os.RemoveAll(f.out); err != nil || os.Mkdir(f.out, 0o755) != nil {
				t.Fatal(err)
			}
			if sent, err = f.send(t, dir, "tenant"); err != nil || sent.Files != 0 || sent.Pieces != 0 || f.commits != 2 {
				t.Fatalf("unchanged folder: %+v %v", sent, err)
			}
		})
	}
}

func TestFolderBuildResumesAndRefuses(t *testing.T) {
	f := newFolderCluster(t, true)
	dir := t.TempDir()
	big := make([]byte, 4<<20)
	rand.New(rand.NewSource(4)).Read(big)
	for n, body := range map[string][]byte{"Dockerfile": []byte("FROM scratch\n"), "big": big} {
		if err := os.WriteFile(filepath.Join(dir, n), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code := func(err error) string {
		var e *FolderBuildError
		if errors.As(err, &e) {
			return e.Code
		}
		return ""
	}
	f.failAt = 2
	first, err := f.send(t, dir, "tenant")
	if code(err) != "storage" || first.Pieces != 2 || f.commits != 0 {
		t.Fatalf("cut send: %+v %v", first, err)
	}
	f.failAt = 0
	second, err := f.send(t, dir, "tenant")
	if err != nil || second.Pieces+first.Pieces != 5 || f.commits != 1 {
		t.Fatalf("resumed send: %+v %v", second, err)
	}
	if _, err := f.send(t, dir, "other"); code(err) != "denied" {
		t.Fatal("another tenant was accepted", err)
	}
	f.code = "no-policy"
	if _, err := f.send(t, dir, "tenant"); code(err) != "no-policy" {
		t.Fatal(err)
	}
}

func TestFolderBuildJudgesAgainAtCommit(t *testing.T) {
	for _, lost := range []string{"denied", "no-policy"} {
		f := newFolderCluster(t, true)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.atPiece = func() { f.code = lost }
		_, err := f.send(t, dir, "tenant")
		var e *FolderBuildError
		if !errors.As(err, &e) || e.Code != lost || f.commits != 0 {
			t.Fatalf("%s during the send: %v, commits %d", lost, err, f.commits)
		}
	}
}

func TestFolderBuildRefusesAListByItsReason(t *testing.T) {
	f := newFolderCluster(t, false)
	file := imagebuild.FolderEntry{Path: "a", Kind: imagebuild.FolderFile, Size: 1, Digest: sha256.Sum256([]byte("x"))}
	big := file
	big.Size = folderTestLimit + 1
	link := imagebuild.FolderEntry{Path: "Dockerfile", Kind: imagebuild.FolderLink, Target: "a"}
	for name, c := range map[string]struct {
		code string
		list imagebuild.FolderList
	}{
		"over the limit":       {"too-large", imagebuild.FolderList{big}},
		"same path twice":      {"invalid", imagebuild.FolderList{file, file}},
		"no Dockerfile":        {"no-dockerfile", imagebuild.FolderList{file}},
		"Dockerfile is a link": {"no-dockerfile", imagebuild.FolderList{link, file}},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		_, err := f.client.SendFolder(ctx, f.peer, f.session, FolderBuildBegin{Tenant: "tenant", ID: "web-1", Repository: "shop/web", Tags: []string{"1"}, Dockerfile: "Dockerfile", Node: "node-a"}, &imagebuild.Folder{List: c.list}, nil)
		cancel()
		var e *FolderBuildError
		if !errors.As(err, &e) || e.Code != c.code {
			t.Fatalf("%s: want %s, got %v", name, c.code, err)
		}
	}
}

func TestFolderBuildBeginNamesOneTarget(t *testing.T) {
	now := int64(1000)
	build := FolderBuildBegin{Schema: 1, Tenant: "tenant", ID: "one", Node: "node-a", Repository: "shop/web", Tags: []string{"1"}, Dockerfile: "Dockerfile", ExpiresAt: now + 60, Nonce: [32]byte{1}}
	zip := FolderBuildBegin{Schema: 1, Tenant: "tenant", ID: "one", Node: "node-a", Context: "uploads", ExpiresAt: now + 60, Nonce: [32]byte{1}}
	if !build.valid(now) || !zip.valid(now) {
		t.Fatal("a build or a context alone must be valid")
	}
	neither := build
	neither.Repository, neither.Tags, neither.Dockerfile = "", nil, ""
	both := build
	both.Context = "uploads"
	tagged := zip
	tagged.Tags = []string{"1"}
	for name, q := range map[string]FolderBuildBegin{"neither": neither, "both": both, "context with tags": tagged} {
		if q.valid(now) {
			t.Fatal(name, "accepted")
		}
	}
}

type folderTestRunner struct {
	*folderTestSink
	run func(context.Context, buildpermit.Signed, func(FolderBuildReply)) imagebuild.JobResult
}

func (r folderTestRunner) Run(ctx context.Context, p buildpermit.Signed, report func(FolderBuildReply)) imagebuild.JobResult {
	return r.run(ctx, p, report)
}

func TestFolderBuildFollowsTheBuild(t *testing.T) {
	for name, relayed := range map[string]bool{"direct": false, "relayed": true} {
		t.Run(name, func(t *testing.T) {
			f := newFolderCluster(t, relayed)
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine:3\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gone := make(chan error, 1)
			hold := false
			f.run = func(ctx context.Context, p buildpermit.Signed, report func(FolderBuildReply)) imagebuild.JobResult {
				if !p.Valid() || len(p.Permit.Images) != 1 {
					return imagebuild.JobResult{Code: "BUILD_FAILED"}
				}
				report(FolderBuildReply{Code: "waiting", Reason: "node quota", Limit: 600})
				report(FolderBuildReply{Code: "log", Data: make([]byte, FolderLogBytes+1)})
				if hold {
					<-ctx.Done()
					gone <- ctx.Err()
				}
				return imagebuild.JobResult{Code: "OK", Image: "registry/shop/web@sha256:x", Bytes: 1}
			}
			folder, err := imagebuild.ScanFolder(context.Background(), dir, "Dockerfile", folderTestLimit)
			if err != nil {
				t.Fatal(err)
			}
			defer folder.Close()
			q := FolderBuildBegin{Tenant: "tenant", ID: "web-1", Repository: "shop/web", Tags: []string{"1"}, Dockerfile: "Dockerfile", Node: "node-a"}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var reason string
			logged := 0
			_, result, err := f.client.BuildFolder(ctx, f.peer, f.session, q, folder, nil, func(r FolderBuildReply) {
				reason += r.Reason
				logged += len(r.Data)
			})
			if err != nil || result.Code != "OK" || reason != "node quota" || logged != FolderLogBytes+1 {
				t.Fatal(result, reason, logged, err)
			}
			hold = true
			leave, leaveNow := context.WithCancel(ctx)
			_, _, err = f.client.BuildFolder(leave, f.peer, f.session, q, folder, nil, func(FolderBuildReply) { leaveNow() })
			if err == nil {
				t.Fatal("a cancelled build answered")
			}
			select {
			case <-gone:
			case <-time.After(10 * time.Second):
				t.Fatal("the builder node did not see the client leave")
			}
		})
	}
}

func TestFolderBacklogDropsTheOldestLog(t *testing.T) {
	b := &folderBacklog{ready: make(chan struct{}, 1)}
	b.add(FolderBuildReply{Code: "waiting", Reason: "node quota"})
	for range folderLogBacklog/FolderLogBytes + 3 {
		b.add(FolderBuildReply{Code: "log", Data: make([]byte, FolderLogBytes)})
	}
	first, _ := b.next()
	second, _ := b.next()
	if first.Code != "waiting" || second.Dropped != 3*FolderLogBytes || b.logs > folderLogBacklog {
		t.Fatal(first.Code, second.Dropped, b.logs)
	}
}
