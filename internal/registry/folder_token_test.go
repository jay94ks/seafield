// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"crypto/ed25519"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildpermit"
)

func TestFolderBuildLoginCoversItsPermitOnly(t *testing.T) {
	user := ed25519.NewKeyFromSeed([]byte(strings.Repeat("u", 32)))
	node := ed25519.NewKeyFromSeed([]byte(strings.Repeat("n", 32)))
	cluster := [32]byte{1}
	permit := buildpermit.Permit{Schema: 1, Cluster: cluster, Tenant: "tenant", ID: "web-1", Node: "node-a", Repository: "team/app", Tags: []string{"1"}, Dockerfile: "Dockerfile", Folder: [32]byte{1}, Images: []string{"registry.example/team/base:2"}, SignedAt: 1, Until: 1000}
	signed := buildpermit.Signed{Permit: permit, Signature: ed25519.Sign(user, buildpermit.Bytes(permit))}
	signed.Session.Key = [32]byte(user.Public().(ed25519.PublicKey))
	grant := Grant{Cluster: cluster, Tenant: "tenant", Registry: "main", Authority: "registry.example", Repository: "team/app", Actions: []string{"pull", "push"}, Subject: Subject{Folder: &signed}, IssuedAt: 100, ExpiresAt: 200}
	login, err := IssueLogin(grant, node)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseLogin(string(login.Bytes()), 150); err != nil {
		t.Fatal(err)
	}
	base := grant
	base.Repository, base.Actions = "team/base", []string{"pull"}
	if _, err := IssueLogin(base, node); err != nil {
		t.Fatal("the named base image", err)
	}
	for name, edit := range map[string]func(*Grant){
		"push of a base": func(g *Grant) { g.Repository = "team/base" },
		"another tenant": func(g *Grant) { g.Tenant = "other" },
		"a changed tag": func(g *Grant) {
			changed := signed
			changed.Permit.Tags = []string{"latest"}
			g.Subject.Folder = &changed
		},
	} {
		bad := grant
		edit(&bad)
		if _, err := IssueLogin(bad, node); err == nil {
			t.Fatal(name, "accepted")
		}
	}
	for path, want := range map[string]string{"/v2/team/app/manifests/latest": "latest", "/v2/team/app/manifests/sha256:" + strings.Repeat("a", 64): ""} {
		p, err := requestPermission(httptest.NewRequest("PUT", path, nil))
		if err != nil || p.Action != "push" || p.Tag != want {
			t.Fatal(path, p, err)
		}
	}
}
