// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestFolderBuildPermit(t *testing.T) {
	f, _ := imageBuildFixture(t)
	session, key := f.sessions["manager"], f.manager
	place, code := f.p.FolderBuildPlace(f.s, session, 2, "tenant", "node-a")
	if code != "ok" {
		t.Fatal(code)
	}
	sign := func(change func(*buildpermit.Permit)) buildpermit.Signed {
		permit := buildpermit.Permit{Schema: 1, Cluster: f.p.Cluster, Tenant: "tenant", ID: "web-1", Node: "node-a", Repository: "team/app", Tags: []string{"1"}, Dockerfile: "Dockerfile", Folder: [32]byte{1}, Images: []string{"docker.io/library/alpine:3"}, SignedAt: 2, Until: 1000}
		if change != nil {
			change(&permit)
		}
		return buildpermit.Signed{Permit: permit, Session: session, Signature: ed25519.Sign(key, buildpermit.Bytes(permit))}
	}
	index := f.s.Index()
	refused := func(name string, peer [32]byte, at int64, signed buildpermit.Signed, why string) {
		t.Helper()
		_, err := f.p.FolderPermit(f.s, peer, at, signed)
		if !errors.Is(err, ErrBuildPermit) || !strings.Contains(err.Error(), why) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.p.FolderPermit(f.s, place.Owner, 500, sign(nil)); err != nil {
		t.Fatal(err)
	}
	// Long after the session itself expired, the permit still holds to its end.
	late := sign(func(p *buildpermit.Permit) { p.Until = 1100 })
	if _, err := f.p.FolderPermit(f.s, place.Owner, 1099, late); err != nil {
		t.Fatal(err)
	}
	refused("another node", [32]byte{9}, 500, sign(nil), "another node presents")
	changed := sign(nil)
	changed.Permit.Tags = []string{"latest"}
	refused("a changed tag", place.Owner, 500, changed, "signature")
	refused("expired", place.Owner, 1000, sign(nil), "ended")
	refused("too long", place.Owner, 500, sign(func(p *buildpermit.Permit) { p.Until = 2 + FolderPermitWait + 601 }), "longer")
	if _, err := f.p.FolderPermitImage(f.s, place.Owner, 500, sign(nil), "docker.io/library/alpine:3"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.FolderPermitImage(f.s, place.Owner, 500, sign(nil), "docker.io/library/debian:13"); !errors.Is(err, ErrBuildPermit) {
		t.Fatal("an image the build does not name", err)
	}
	if f.s.Index() != index {
		t.Fatal("judging wrote state")
	}
}

func TestFolderBuildBaseReadByPermit(t *testing.T) {
	f, _ := imageBuildFixture(t)
	place, code := f.p.FolderBuildPlace(f.s, f.sessions["manager"], 2, "tenant", "node-a")
	if code != "ok" {
		t.Fatal(code)
	}
	image := "docker.io/library/alpine:3"
	permit := buildpermit.Permit{Schema: 1, Cluster: f.p.Cluster, Tenant: "tenant", ID: "web-1", Node: "node-a", Repository: "team/app", Tags: []string{"1"}, Dockerfile: "Dockerfile", Folder: [32]byte{1}, Images: []string{image}, SignedAt: 2, Until: 1000}
	signed := &buildpermit.Signed{Permit: permit, Session: f.sessions["manager"], Signature: ed25519.Sign(f.manager, buildpermit.Bytes(permit))}
	q := ImageBuildBaseQuery{Tenant: "tenant", Job: "web-1", Snapshot: [32]byte{2}, Source: imagebuild.Source{Kind: "from", Reference: image, Platform: "linux/amd64"}, At: 500, Permit: signed}
	if !q.Valid() {
		t.Fatal("query")
	}
	read, err := f.p.ImageBuildBaseRead(f.s, place.Owner, q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.CurrentImageBuildBaseRead(f.s, read, 600); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ImageBuildBaseQuery){
		"another build":      func(q *ImageBuildBaseQuery) { q.Job = "web-2" },
		"another repository": func(q *ImageBuildBaseQuery) { q.Pinned = "docker.io/library/debian@sha256:" + strings.Repeat("a", 64) },
		"an unnamed image":   func(q *ImageBuildBaseQuery) { q.Source.Reference = "docker.io/library/debian:13" },
		"expired":            func(q *ImageBuildBaseQuery) { q.At = 1000 },
	} {
		changed := q
		change(&changed)
		if _, err := f.p.ImageBuildBaseRead(f.s, place.Owner, changed); !errors.Is(err, ErrBuildPermit) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if _, err := f.p.ImageBuildBaseRead(f.s, [32]byte{9}, q); !errors.Is(err, ErrBuildPermit) {
		t.Fatal("another node", err)
	}
}

func TestFolderBuildPermitEndsWithTheAccount(t *testing.T) {
	f, _ := imageBuildFixture(t)
	session := f.sessions["manager"]
	place, code := f.p.FolderBuildPlace(f.s, session, 2, "tenant", "node-a")
	if code != "ok" {
		t.Fatal(code)
	}
	permit := buildpermit.Permit{Schema: 1, Cluster: f.p.Cluster, Tenant: "tenant", ID: "web-1", Node: "node-a", Repository: "team/app", Tags: []string{"1"}, Dockerfile: "Dockerfile", Folder: [32]byte{1}, SignedAt: 2, Until: 1000}
	signed := buildpermit.Signed{Permit: permit, Session: session, Signature: ed25519.Sign(f.manager, buildpermit.Bytes(permit))}
	if _, err := f.p.FolderPermit(f.s, place.Owner, 500, signed); err != nil {
		t.Fatal(err)
	}
	f.changeAccount("manager", func(u *access.User) { u.Enabled = false })
	if _, err := f.p.FolderPermit(f.s, place.Owner, 500, signed); !errors.Is(err, ErrBuildPermit) || !strings.Contains(err.Error(), "account") {
		t.Fatal("a turned off user still builds", err)
	}
}

// A folder build keeps no job record, so what lets it read an image's content
// is its permit: the tenant's, for the images it names, until its end. No
// permit reaches another tenant's image.
func TestFolderBuildReadsContentByItsPermitOnly(t *testing.T) {
	f, _ := imageBuildFixture(t)
	place, code := f.p.FolderBuildPlace(f.s, f.sessions["manager"], 2, "tenant", "node-a")
	if code != "ok" {
		t.Fatal(code)
	}
	book, err := f.p.Registries(f.s)
	if err != nil {
		t.Fatal(err)
	}
	own := book.Entries()[0].Spec
	admin := f.sessions["admin"]
	admin.Scopes[0].Actions = append(admin.Scopes[0].Actions, access.ManageMembers)
	admin.Signature = ed25519.Sign(f.node, access.SessionBytes(admin))
	f.sessions["admin"] = admin
	f.apply("admin", "create-tenant", 0, TenantID{ID: "other"}, state.Applied)
	f.apply("admin", "set-membership", 0, access.Membership{Tenant: "other", User: "manager", Role: access.Manager, Enabled: true}, state.Applied)
	catalog, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	added, _ := catalog.Tenant("other")
	f.apply("admin", "set-nodes", added.Revision, NodeChange{Tenant: "other", Add: []string{"node-a"}}, state.Applied)
	f.apply("admin", "set-node-quota", 0, tenancy.NodeLimit{Tenant: "other", Node: "node-a", Owner: place.Owner, Capacity: workload.Resources{CPU: 100, Memory: 1 << 30}, MaxConsumers: 8}, state.Applied)
	scope := volumes.Scope{Cluster: f.p.Cluster, Tenant: "other", ID: "data", Generation: 1, Registry: "theirs"}
	f.apply("manager", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	theirs := own
	theirs.Tenant, theirs.ID, theirs.Volume = "other", "theirs", scope
	theirs.Address, theirs.Authority = "0.0.0.0:5444", "registry.other.test:5444"
	f.apply("manager", "put-registry", 0, RegistryPut{theirs}, state.Applied)

	ask := func(image string) (ImageBuildBaseQuery, buildpermit.Signed) {
		permit := buildpermit.Permit{Schema: 1, Cluster: f.p.Cluster, Tenant: "tenant", ID: "web-1", Node: "node-a", Repository: "team/app", Tags: []string{"1"}, Dockerfile: "Dockerfile", Folder: [32]byte{1}, Images: []string{image}, SignedAt: 2, Until: 1000}
		signed := buildpermit.Signed{Permit: permit, Session: f.sessions["manager"], Signature: ed25519.Sign(f.manager, buildpermit.Bytes(permit))}
		return ImageBuildBaseQuery{Tenant: "tenant", Job: "web-1", Snapshot: [32]byte{2}, Source: imagebuild.Source{Kind: "from", Reference: image, Platform: "linux/amd64"}, At: 500, Permit: &signed}, signed
	}
	// Naming another tenant's image in one's own permit opens nothing.
	q, _ := ask(theirs.Authority + "/team/secret:1")
	if _, err := f.p.ImageBuildBaseRead(f.s, place.Owner, q); !errors.Is(err, access.ErrDenied) {
		t.Fatal("another tenant's image was resolved:", err)
	}

	// Content is read by digest only.
	q, _ = ask("docker.io/library/alpine:3")
	tagged, err := f.p.ImageBuildBaseRead(f.s, place.Owner, q)
	if err != nil || tagged.Target.Code != "" {
		t.Fatal(err, tagged.Target.Code)
	}
	if _, err := f.p.CurrentImageBuildBaseMaterial(f.s, tagged, 600); !errors.Is(err, access.ErrDenied) {
		t.Fatal("content was read by a tag:", err)
	}
	q.Pinned = "docker.io/library/alpine@sha256:" + strings.Repeat("a", 64)
	read, err := f.p.ImageBuildBaseRead(f.s, place.Owner, q)
	if err != nil || read.Target.Code != "" {
		t.Fatal(err, read.Target.Code)
	}
	// One token request holds the reads of one permit only.
	other, _ := ask("docker.io/library/alpine:3")
	second := other.Permit.Permit
	second.ID = "web-2"
	other.Permit = &buildpermit.Signed{Permit: second, Session: f.sessions["manager"], Signature: ed25519.Sign(f.manager, buildpermit.Bytes(second))}
	mixed := read
	mixed.Query.Permit = other.Permit
	if !sameBuildTokenOwner(read, read) || sameBuildTokenOwner(read, mixed) {
		t.Fatal("reads of two permits share a token")
	}
	if _, err := f.p.CurrentImageBuildBaseMaterial(f.s, read, 600); err != nil {
		t.Fatal("a folder build cannot read its base:", err)
	}
	if _, err := f.p.CurrentImageBuildBaseMaterial(f.s, read, 1000); !errors.Is(err, access.ErrDenied) {
		t.Fatal("read after the permit ended:", err)
	}
	// The read cannot be pointed at something the permit does not name.
	moved := read
	moved.Target.Normalized = theirs.Authority + "/team/secret:1"
	if _, err := f.p.CurrentImageBuildBaseMaterial(f.s, moved, 600); !errors.Is(err, access.ErrDenied) {
		t.Fatal("a changed target was accepted:", err)
	}
	f.changeAccount("manager", func(u *access.User) { u.Enabled = false })
	if _, err := f.p.CurrentImageBuildBaseMaterial(f.s, read, 600); !errors.Is(err, access.ErrDenied) {
		t.Fatal("a turned off user's build still reads:", err)
	}
}
