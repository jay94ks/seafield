// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildpermit"
	"github.com/jay94ks/seafield/internal/imagebuild"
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
