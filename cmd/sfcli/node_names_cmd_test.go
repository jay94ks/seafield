// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/cli"
)

// People name servers; the cluster keys them by id. Every command takes
// the name, and tables show it (lab 2026-12-03: "sfcli node show jay1" and
// "tenant set build --nodes jay4" failed after the re-init; Jay: "노드
// 이름을 알아들어야해").
func TestCommandsTakeNodeNames(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const id, name = "00000000000000a1", "jay1"
	m, sfcli := newNamedCLICluster(t, ctx, id, name)
	t.Cleanup(func() { cli.ShowNode = nil })

	out, _ := sfcli(0, "node", "show", name, "-o", "json")
	var detail struct {
		Member struct{ Peer struct{ ID, Name string } } `json:"member"`
	}
	if err := json.Unmarshal([]byte(out), &detail); err != nil || detail.Member.Peer.ID != id || detail.Member.Peer.Name != name {
		t.Fatal("node show by name", err, out)
	}
	// The id still works.
	sfcli(0, "node", "show", id, "-o", "json")
	if _, diag := sfcli(1, "node", "show", "nobody"); !strings.Contains(diag, "no node nobody") {
		t.Fatal("unknown name", diag)
	}
	if out, _ = sfcli(0, "node", "cordon", name, "disk swap"); !strings.Contains(out+name, name) {
		t.Fatal(out)
	}
	if out, _ = sfcli(0, "node", "cordon", name); !strings.Contains(out, name+" is already cordoned") {
		t.Fatal("message names the server", out)
	}
	sfcli(0, "node", "uncordon", name)
	// The first server is a voter: promoting it again says so (lab 2026-12-03).
	if out, _ = sfcli(0, "node", "promote", name); !strings.Contains(out, "node "+name+" is already a voter") {
		t.Fatal("promote a voter", out)
	}

	// An unknown node refuses before anything is written, and creating an
	// existing tenant says so (lab 2026-12-07: half-made tenant, then
	// RECORD_CHANGED on the rerun).
	if _, diag := sfcli(1, "tenant", "create", "shop", "--nodes", "jay9"); !strings.Contains(diag, "no node jay9") {
		t.Fatal("unknown node", diag)
	}
	if _, ok := m.Catalog().Tenant("shop"); ok {
		t.Fatal("tenant created although its node is unknown")
	}
	// A tenant's servers: the record holds the id, the table the name.
	sfcli(0, "tenant", "create", "shop", "--nodes", name)
	if _, diag := sfcli(1, "tenant", "create", "shop"); !strings.Contains(diag, "tenant shop already exists") {
		t.Fatal("create twice", diag)
	}
	if tenant, _ := m.Catalog().Tenant("shop"); !slices.Equal(tenant.AllowedNodes, []string{id}) {
		t.Fatal("create", tenant.AllowedNodes)
	}
	sfcli(0, "-y", "tenant", "set", "shop", "--nodes", "")
	sfcli(0, "-y", "tenant", "set", "shop", "--nodes", name)
	if tenant, _ := m.Catalog().Tenant("shop"); !slices.Equal(tenant.AllowedNodes, []string{id}) {
		t.Fatal("set", tenant.AllowedNodes)
	}
	if out, _ = sfcli(0, "tenant", "set", "shop", "--nodes", name); !strings.Contains(out, "already uses "+name) {
		t.Fatal("set again", out)
	}
	if out, _ = sfcli(0, "tenant", "list"); !strings.Contains(out, name) || strings.Contains(out, id) {
		t.Fatal("tenant list shows the name", out)
	}
	if out, _ = sfcli(0, "cluster", "status"); !strings.Contains(out, name) || strings.Contains(out, id) {
		t.Fatal("cluster status shows the name", out)
	}

	// network.yaml names its members (E4 install test 2026-12-07: create
	// stopped at "add node-a" with RECORD_CHANGED and left DNS out; show
	// gave only the id).
	sfcli(0, "-y", "node", "quota", "set", name, "--cpu", "4", "--memory", "8GiB", "--networks", "8", "--consumers", "16")
	sfcli(0, "-y", "tenant", "quota", "set", "shop", name, "--cpu", "1", "--memory", "1GiB")
	file := filepath.Join(t.TempDir(), "network.yaml")
	if err := os.WriteFile(file, []byte("version: 1\nname: shop-net\nmembers:\n  "+name+": {subnet: 10.240.10.0/24}\ndns:\n  zone: shop.sfc.test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sfcli(0, "--tenant", "shop", "network", "create", "-f", file)
	out, _ = sfcli(0, "--tenant", "shop", "network", "show", "shop-net", "-o", "json")
	var v networkView
	if err := json.Unmarshal([]byte(out), &v); err != nil || len(v.Members) != 1 || v.Members[0].Node != id || v.Members[0].NodeName != name || v.DNS == nil {
		t.Fatal("network by member name", err, out)
	}
	if out, _ = sfcli(0, "--tenant", "shop", "network", "update", "-f", file); !strings.Contains(out, "up to date") {
		t.Fatal("same file again", out)
	}

	// node inspect takes the name too (lab 2026-12-07: by name it was
	// refused as identity or purpose denied).
	sfcli(0, "-y", "diagnostics", "grant", "sys", "--node", name)
	if out, _ = sfcli(0, "diagnostics", "grants"); !strings.Contains(out, name) || strings.Contains(out, id) {
		t.Fatal("grants show the node by name", out)
	}
	// The log reads take the name too, and name the server by it.
	for _, ref := range []string{name, id} {
		sfcli(0, "logs", "--node", ref, "--sfcd")
	}
	if _, diag := sfcli(1, "logs", "--node", name, "web"); !strings.Contains(diag, "no stored log matches on "+name) {
		t.Fatal("container log by node name", diag)
	}
	if _, diag := sfcli(1, "logs", "--node", "nobody", "--sfcd"); !strings.Contains(diag, "no node nobody") {
		t.Fatal("log of an unknown node", diag)
	}
	byID, _ := sfcli(0, "node", "inspect", id, "status", "-o", "json")
	if byName, _ := sfcli(0, "node", "inspect", name, "status", "-o", "json"); byName == "" || byID == "" {
		t.Fatal("node inspect by name", byName)
	}
}

func TestTableShowsNodeNames(t *testing.T) {
	defer func() { cli.ShowNode = nil }()
	cli.ShowNode = func(id string) string {
		if id == "00000000000000a1" {
			return "jay1"
		}
		return id
	}
	var b strings.Builder
	err := cli.Print(&b, cli.Table, nil, func() cli.Rows {
		r := cli.Rows{Header: []string{"name", "nodes", "note"}}
		r.Add("shop", "00000000000000a1,00000000000000a2", "00000000000000a1")
		return r
	})
	if err != nil || !strings.Contains(b.String(), "jay1,00000000000000a2") || !strings.Contains(b.String(), "  00000000000000a1") {
		t.Fatal(err, b.String())
	}
}

func TestNodeDirectoryTakesNames(t *testing.T) {
	var d nodeDirectory
	if err := json.Unmarshal([]byte(`{"members":[{"Peer":{"ID":"00000000000000a1","Name":"jay1"},"Revision":3},{"Peer":{"ID":"00000000000000b2","Name":"jay2"},"Revision":5}]}`), &d); err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{"jay1": "00000000000000a1", "00000000000000b2": "00000000000000b2", "nobody": "nobody"} {
		if got := d.id(ref); got != want {
			t.Fatal(ref, got)
		}
	}
	if e, ok := d.entry("jay2"); !ok || e.Peer.ID != "00000000000000b2" {
		t.Fatal("entry by name", e, ok)
	}
}

// Node key requests are kept by server id. The approval is named by the
// server's name (as 'node key request' prints it) or its id (as 'approval
// list' shows it, which may start with a digit), and a second live request
// says which one is in the way (lab 2026-12-06: "approval node-key/jay3/ID
// not found", the listed key "is not an approval", REVISION_DIFFERS).
func TestNodeKeyApprovalByNameOrID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const id, name = "00000000000000a1", "jay1"
	_, sfcli := newNamedCLICluster(t, ctx, id, name)
	t.Cleanup(func() { cli.ShowNode = nil })

	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "id.pub")
	if err = os.WriteFile(file, ssh.MarshalAuthorizedKey(key), 0o600); err != nil {
		t.Fatal(err)
	}
	sfcli(0, "-y", "node", "shell", "policy", name, "--shell", "on")
	if _, diag := sfcli(0, "node", "key", "request", name, "--public-key", file, "--id", "k1"); !strings.Contains(diag, "node-key/"+name+"/k1") {
		t.Fatal("request prints the approval by name", diag)
	}
	if _, diag := sfcli(1, "node", "key", "request", name, "--public-key", file, "--id", "k2"); !strings.Contains(diag, "revoke it first with 'sfcli node key revoke "+name+" k1'") {
		t.Fatal("second request names the live one", diag)
	}
	if out, _ := sfcli(0, "approval", "list"); !strings.Contains(out, "node-key/"+id+"/k1") {
		t.Fatal("list shows the stored key", out)
	}
	for _, ref := range []string{name, id} {
		if out, _ := sfcli(0, "approval", "show", "node-key/"+ref+"/k1"); !strings.Contains(out, "pending") {
			t.Fatal("show by", ref, out)
		}
	}
	// A declined confirmation sends nothing, not even a retry.
	sfcli(1, "approval", "deny", "node-key/"+id+"/k1")
	if out, _ := sfcli(0, "approval", "show", "node-key/"+name+"/k1"); !strings.Contains(out, "pending") {
		t.Fatal("declined deny was sent", out)
	}
	sfcli(0, "-y", "approval", "deny", "node-key/"+id+"/k1")
	sfcli(0, "node", "key", "request", name, "--public-key", file, "--id", "k3")
	sfcli(0, "-y", "node", "key", "revoke", name, "k3")
	if out, _ := sfcli(0, "approval", "list", "--all", "--state", "revoked"); !strings.Contains(out, "node-key/"+id+"/k3") {
		t.Fatal("revoke by name", out)
	}
}

// Names given in one order are ids in another: the book wants ids sorted,
// once, and every id shown by name in a listing.
func TestDiagnosticsNodesCanonical(t *testing.T) {
	defer func() { cli.ShowNode = nil }()
	names := map[string]string{"00000000000000a1": "jay4", "00000000000000a2": "jay1", "00000000000000a3": "vps-1"}
	cli.ShowNode = func(id string) string {
		if n, ok := names[id]; ok {
			return n
		}
		return id
	}
	// By name: vps-1, jay1, jay4, jay1 resolves to a3, a2, a1, a2.
	got := canonicalDiagnosticsNodes([]string{"00000000000000a3", "00000000000000a2", "00000000000000a1", "00000000000000a2"})
	if !slices.Equal(got, []string{"00000000000000a1", "00000000000000a2", "00000000000000a3"}) {
		t.Fatal(got)
	}
	if text := diagnosticsNodesText(got); text != "jay4, jay1, vps-1" {
		t.Fatal(text)
	}
}
