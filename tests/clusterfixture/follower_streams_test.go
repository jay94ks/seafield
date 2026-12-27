// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A folder and a context ZIP reach their builder node whichever of the two,
// the server the client talks to and the builder, leads the cluster.
func TestFolderSendsThroughAndToFollowers(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := New(t, ctx, 3)
	leader := -1
	for i, n := range c.Nodes {
		if n.Runtime.Engine().IsLeader() {
			leader = i
		}
	}
	if leader < 0 {
		t.Fatal("no leader")
	}
	followers := []int{(leader + 1) % 3, (leader + 2) % 3}

	c.Change(leader, "tenant", "create-tenant", 0, control.TenantID{ID: "shop"})
	revision := func() uint64 {
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		tenant, _ := catalog.Tenant("shop")
		return tenant.Revision
	}
	ids := []string{c.Nodes[0].ID, c.Nodes[1].ID, c.Nodes[2].ID}
	c.Change(leader, "nodes", "set-nodes", revision(), control.NodeChange{Tenant: "shop", Add: ids})
	c.Change(leader, "trust", "set-trust", revision(), control.TrustChange{Tenant: "shop", Add: []access.TrustRule{{Registry: "registry.example", Repository: "**"}}})
	var builders []imagebuild.NodeRoot
	for _, n := range c.Nodes {
		disk := t.TempDir()
		if err := os.Chmod(disk, 0o755); err != nil {
			t.Fatal(err)
		}
		c.Change(leader, "storage-"+n.ID, "add-node-storage", 0, nodestorage.Definition{Node: n.ID, ID: "data", Path: disk, Tenants: []string{"shop"}})
		var root nodestorage.Root
		c.Wait("storage root of "+n.ID, func() bool {
			roots, err := c.Policy.NodeStorage(c.State())
			if err != nil {
				return false
			}
			var ok bool
			root, ok = roots.Root(n.ID, "data")
			return ok
		})
		builders = append(builders, imagebuild.NodeRoot{Node: n.ID, Root: root.Reference(c.ID)})
	}
	applies := func(label, action string, payload any) {
		c.Wait(label, func() bool {
			code, err := c.Try(leader, label+time.Now().Format("150405.000000"), action, 0, payload)
			if err != nil || code != state.Applied {
				time.Sleep(200 * time.Millisecond)
			}
			return err == nil && code == state.Applied
		})
	}
	scope := volumes.Scope{Cluster: c.ID, Tenant: "shop", ID: "reg", Generation: 1}
	applies("volume", "register-fixed-volume", control.VolumeFixedRegister{Scope: scope, Node: builders[0].Node, Storage: "data", Path: "reg", RootGeneration: builders[0].Root.Generation, QuotaMode: "observe"})
	applies("registry", "put-registry", control.RegistryPut{Spec: registry.Specification{Schema: 1, Tenant: "shop", ID: "r1", Node: builders[0].Node, Volume: scope, Address: "127.0.0.1:5443", Authority: "reg.example.test:5443",
		Metadata: registry.MetadataLimits{ManifestBytes: 4 << 20, Records: 4096, TotalBytes: 64 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 30, TotalBytes: 1 << 30, Records: 16384},
		Budget: workload.Resources{CPU: 1000, Memory: 256 << 20}, MaxRequests: 64, MaxHeaderBytes: 16 << 10, RequestTimeoutMS: 60000, TokenSeconds: 300}})
	c.Change(leader, "policy", "set-image-build-policy", 0, control.ImageBuildPolicyPut{Spec: imagebuild.Policy{Schema: 1, Tenant: "shop", Nodes: builders, Concurrency: 3, Seconds: 600, CPUMillis: 1000, MemoryBytes: 1 << 30, WorkspaceBytes: 1 << 30, CacheBytes: 2 << 30, Registry: "r1", Platforms: []string{"linux/amd64"}, BuilderImage: "registry.example/moby/buildkit:v0.35", Cleanup: imagebuild.CleanupPolicy{HighWaterPercent: 80, UnusedDays: 14}}})
	for i, b := range builders {
		id := fmt.Sprintf("web%d", i)
		c.Change(leader, "context-"+id, "put-build-context", 0, control.ImageBuildContextPut{Spec: imagebuild.ContextSpec{Tenant: "shop", ID: id, Kind: "upload", Root: b.Root, Dockerfile: "Dockerfile", Repository: "shop/" + id, Tags: []string{"latest"}, Platforms: []string{"linux/amd64"}}})
	}

	var data bytes.Buffer
	w := zip.NewWriter(&data)
	f, err := w.Create("Dockerfile")
	if err == nil {
		_, err = f.Write([]byte("FROM scratch\n"))
	}
	if err = errors.Join(err, w.Close()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, way := range []struct {
		name           string
		entry, builder int
	}{
		{"through the leader to a follower", leader, followers[0]},
		{"through a follower to the leader", followers[0], leader},
		{"through a follower to another", followers[0], followers[1]},
		{"a follower itself", followers[1], followers[1]},
	} {
		node := c.Nodes[way.builder].ID
		begin := func(q userauth.FolderBuildBegin) userauth.FolderBuildBegin {
			q.Schema, q.Tenant, q.Node, q.ExpiresAt = 1, "shop", node, time.Now().Unix()+100
			_, _ = rand.Read(q.Nonce[:])
			return q
		}

		client, session := c.AdminSession()
		body := data.Bytes()
		sent, err := client.SendZIPRange(ctx, c.Peer(way.entry), session, begin(userauth.FolderBuildBegin{ID: fmt.Sprintf("zip-%d-%d", way.entry, way.builder), Context: fmt.Sprintf("web%d", way.builder)}),
			userauth.ZIPRange{Size: int64(len(body)), Digest: sha256.Sum256(body), Length: int64(len(body)), Data: bytes.NewReader(body), Commit: true})
		if err != nil || sent.Saved == nil {
			t.Error(way.name+": context ZIP:", err)
		}

		folder, err := imagebuild.ScanFolder(ctx, dir, "Dockerfile", 1<<30)
		if err != nil {
			t.Fatal(err)
		}
		client, session = c.AdminSession()
		_, result, err := client.BuildFolder(ctx, c.Peer(way.entry), session, begin(userauth.FolderBuildBegin{ID: fmt.Sprintf("folder-%d-%d", way.entry, way.builder), Repository: "shop/web", Tags: []string{"latest"}, Dockerfile: "Dockerfile"}), folder, nil, func(userauth.FolderBuildReply) {})
		folder.Close()
		if err != nil {
			t.Error(way.name+": folder:", err)
		} else {
			t.Log(way.name+": folder build ended:", result.Code, result.Reason)
		}
	}

	// Image push and image content judge on a follower too: what they answer
	// for a name that is not there is not "the state cannot be read".
	client, session := c.AdminSession()
	pusher, err := client.OpenRegistryPush(ctx, c.Peer(followers[0]), session, userauth.RegistryPushTarget{Tenant: "shop", Registry: "r1", Repository: "shop/web"})
	if err == nil {
		pusher.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "NOT_RUNNING") {
		t.Error("push through a follower did not judge on the current state:", err)
	}
	client, session = c.AdminSession()
	_, err = client.ReadImageContent(ctx, c.Peer(followers[0]), session, "shop", registryclient.ContentQuery{Ref: "reg.example.test:5443/shop/web@sha256:" + strings.Repeat("a", 64), Kind: "manifest"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Error("content through a follower did not judge on the current state:", err)
	}
}

// A builder reads a base image from the node that holds it over a member
// connection; a follower that holds it judges the request on the current
// state as the leader does.
func TestBaseImageReadFromAFollower(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c := New(t, ctx, 3)
	owner := -1
	for i, n := range c.Nodes {
		if !n.Runtime.Engine().IsLeader() {
			owner = i
			break
		}
	}
	builder := c.Nodes[(owner+1)%3]
	self := builder.Runtime.Identity
	mesh, err := sfcp.NewTransport(self, c.ID, c.lookup)
	if err != nil {
		t.Fatal(err)
	}
	defer mesh.Close()
	client := userauth.Client{Mesh: mesh, Self: self, Cluster: c.ID}
	root := "reg.example.test:5443/shop/base@sha256:" + strings.Repeat("a", 64)
	read := control.ImageBuildBaseContentRead{
		Read: control.ImageBuildBaseRead{Cluster: c.ID, Builder: self.Public,
			Query:  control.ImageBuildBaseQuery{Tenant: "shop", Job: "job1", Snapshot: [32]byte{1}, At: 1, Source: imagebuild.Source{Reference: "docker.io/library/alpine:latest", Platform: "linux/amd64", Kind: "from"}},
			Target: control.ImageResolveTarget{Owner: c.Nodes[owner].Key, Normalized: root}},
		Query: registryclient.GraphContentQuery{Root: root, Kind: "manifest"},
	}
	// The fixture's client knows nodes as servers to log in to, not as members.
	peer := c.Peer(owner)
	peer.Member = true
	_, err = client.ReadImageBuildBaseContent(ctx, peer, read, io.Discard)
	// No build asked for this, so the answer is a refusal, not "unavailable".
	if err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatal("a follower did not judge on the current state:", err)
	}
}
