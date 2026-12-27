// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

func TestAppCheckIsLocal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	file := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(file, appComposeDocument(2), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, e := sfcli(t, "app", "check", "-f", file); code != 0 || !strings.Contains(out, "app: 2 service(s)") {
		t.Fatal(code, out, e)
	}
	code, out, e := sfcli(t, "app", "check", "-f", file, "-o", "json")
	var v map[string]any
	if code != 0 || json.Unmarshal([]byte(out), &v) != nil {
		t.Fatal(code, out, e)
	}
	bad := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(bad, []byte("name: app\nservices: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := sfcli(t, "app", "check", "-f", bad); code == 0 {
		t.Fatal("invalid app.yaml accepted")
	}
}

func TestComposeCommandPointsToApp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, _, e := sfcli(t, "compose", "ps"); !strings.Contains(e, "sfcli app") {
		t.Fatal(e)
	}
}

func TestAppCommandsAgainstManagedNode(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	operator, err := identity.Create(filepath.Join(root, "operator"))
	if err != nil {
		t.Fatal(err)
	}
	defer clear(operator.Private)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	fixture := newManagedNode(t, ctx, root, "node-a", operator)
	fixture.EnrollAdmin(access.User{ID: "sys", Username: "operator", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: operator.Public, Enabled: true}}})
	must := func(r state.Result) {
		t.Helper()
		if r.Code != state.Applied {
			t.Fatal(r)
		}
	}
	must(fixture.Change("tenant", "create-tenant", 0, control.TenantID{ID: "tenant"}))
	tenant, _ := fixture.Catalog().Tenant("tenant")
	must(fixture.Change("nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("tenant", tenant.AllowedNodes, []string{"node-a"})))
	for i, scope := range []string{"", "tenant"} {
		must(fixture.Change("quota"+string(rune('0'+i)), "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: "node-a", Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 4, MaxConsumers: 64, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20}))
	}
	v, err := fixture.Runtime.Engine().Read(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := fixture.Policy.Resources(v.State)
	if err != nil {
		t.Fatal(err)
	}
	must(fixture.Change("shared-lan", "create-tun-network", resources.Networks.Revision(), composeFixtureNetwork()))

	secret := filepath.Join(root, "wallet-password")
	if err := os.WriteFile(secret, []byte("wallet secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SFC_WALLET_PASSWORD_FILE", secret)
	file := filepath.Join(root, "app.yaml")
	if err := os.WriteFile(file, appComposeDocument(1), 0o600); err != nil {
		t.Fatal(err)
	}
	ok := func(args ...string) string {
		t.Helper()
		code, out, e := sfcli(t, args...)
		if code != 0 {
			t.Fatal(args, code, out, e)
		}
		return out
	}
	ok("key", "import", "ops", filepath.Join(root, "operator", "key.pem"))
	ok("context", "add", "prod", "sfcp://"+fixture.Address, "--key", hex.EncodeToString(fixture.Node().Public[:]), "--user", "operator", "--tenant", "tenant", "--wallet-key", "ops")
	ok("login")

	if out := ok("app", "list"); !strings.Contains(out, "(none)") {
		t.Fatal(out)
	}
	// A plan refused for a limit names the server and what it allows.
	setTenantConnections := func(id string, consumers int) {
		current, err := fixture.Runtime.Engine().Read(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		quotas, err := fixture.Policy.Resources(current.State)
		if err != nil {
			t.Fatal(err)
		}
		old, _ := quotas.Quotas.Limit("tenant", "node-a")
		next := tenancy.NodeLimit{Tenant: "tenant", Node: "node-a", Capacity: old.Capacity, Networks: old.Networks, MaxConsumers: consumers, PacketQueuePackets: old.PacketQueuePackets, PacketQueueBytes: old.PacketQueueBytes}
		must(fixture.Change(id, "set-node-quota", old.Revision, next))
	}
	setTenantConnections("quota-none", 0)
	if code, _, e := sfcli(t, "app", "diff", "-f", file); code == 0 || !strings.Contains(e, "NODE_CONNECTIONS_NOT_ALLOWED: ") || !strings.Contains(e, "node-a") {
		t.Fatal("refused plan without its server", code, e)
	}
	setTenantConnections("quota-again", 64)
	var diff control.AppDiff
	plan := filepath.Join(root, "plan.json")
	if out := ok("app", "diff", "-f", file, "--save", plan, "-o", "json"); json.Unmarshal([]byte(out), &diff) != nil || diff.App != "app" || len(diff.Changes) == 0 {
		t.Fatal(out)
	}
	if _, err := os.Stat(plan); err != nil {
		t.Fatal("plan not saved", err)
	}
	var deployed struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	out := ok("app", "deploy", "--plan", plan, "--no-wait", "--id", "first-deploy", "-o", "json")
	if json.Unmarshal([]byte(out), &deployed) != nil || deployed.ID != "first-deploy" || deployed.State != "accepted" {
		t.Fatal(out)
	}
	if out := ok("op", "show", "first-deploy", "-o", "json"); !strings.Contains(out, `"kind": "app-deploy"`) || !strings.Contains(out, `"state": "accepted"`) {
		t.Fatal(out)
	}
	// Nothing here runs the network the app needs: the deploy stays planned and
	// 'op show' says what it waits for.
	for {
		out := ok("op", "show", "first-deploy")
		if strings.Contains(out, "app planned; waiting: ") && strings.Contains(out, "waits on network/reference/tenant/app/app/node-a") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("planned deploy without its reason", out)
		case <-time.After(time.Second):
		}
	}
	// Running the same ID again finishes the same deployment, never a new one.
	if out := ok("app", "deploy", "--plan", plan, "--no-wait", "--id", "first-deploy"); !strings.Contains(out, "first-deploy") {
		t.Fatal(out)
	}
	// A new deploy while that one is unfinished is refused at its accept step,
	// and the command says so instead of ending silently.
	if code, _, e := sfcli(t, "app", "deploy", "-f", file, "--no-wait", "--id", "second-deploy"); code != 3 || !strings.Contains(e, "the server refused the accept step") {
		t.Fatal("refused deploy without its step", code, e)
	}
	// The descriptor reaches the deploy flow, which checks it against the app.
	if code, _, e := sfcli(t, "app", "deploy", "-f", file, "--no-wait", "--id", "third-deploy", "--group-password-fd", "tenant/unused=9"); code != 2 || !strings.Contains(e, "unrequired Group tenant/unused") {
		t.Fatal("descriptor not passed on", code, e)
	}
	if code, _, e := sfcli(t, "app", "deploy", "-f", file, "--group-password-fd", "tenant/unused=1"); code != 2 || !strings.Contains(e, "REALM/GROUP=FD") {
		t.Fatal("bad descriptor accepted", code, e)
	}
	if out := ok("app", "list"); !strings.Contains(out, "app") || !strings.Contains(out, "planned") {
		t.Fatal(out)
	}
	if out := ok("app", "show", "app"); !strings.Contains(out, "first-deploy") {
		t.Fatal(out)
	}
	if code, _, e := sfcli(t, "app", "show", "missing"); code == 0 {
		t.Fatal("missing app shown", e)
	}
	if out := ok("app", "history", "app"); !strings.Contains(out, "REVISION") {
		t.Fatal(out)
	}
	if out := ok("app", "source", "app"); !strings.Contains(out, "name: app") {
		t.Fatal(out)
	}
	if code, _, _ := sfcli(t, "app", "logs", "app"); code != 2 {
		t.Fatal("logs without a service", code)
	}
	// sfcli logs picks one target; --container alone never picks an app's.
	for _, args := range [][]string{{"logs"}, {"logs", "--container", "web"}, {"logs", "--app", "app"}, {"logs", "--app", "app", "--container", "web", "--node", "node-a"}, {"logs", "--node", "node-a"}, {"logs", "--node", "node-a", "web", "--container", "x"}, {"logs", "--standalone", "s", "--container", "web"}, {"node", "logs", "node-a"}, {"logs", "--node", "node-a", "web", "--tail", "0"}, {"logs", "--node", "node-a", "web", "-f", "--until", "2026-11-28T00:00:00Z"}} {
		if code, _, e := sfcli(t, args...); code != 2 {
			t.Fatal("bad logs target accepted", args, code, e)
		}
	}
	// clear-logs is one request with each server's answer, no operation.
	if code, _, e := sfcli(t, "app", "clear-logs", "app", "web"); code == 0 || !strings.Contains(e, "-y") {
		t.Fatal("clear-logs without confirmation", code, e)
	}
	if code, _, e := sfcli(t, "app", "clear-logs", "app", "--instance", "workload/task/x"); code != 2 || !strings.Contains(e, "--instance goes with SERVICE") {
		t.Fatal("instance without service", code, e)
	}
	{
		code, out, e := sfcli(t, "app", "clear-logs", "app", "-y", "-o", "json")
		var cleared control.LogsClearReply
		if json.Unmarshal([]byte(out), &cleared) != nil || len(cleared.Nodes) != 1 || cleared.Nodes[0].Node != "node-a" {
			t.Fatal("clear-logs reply", code, out, e)
		}
		t.Log("clear-logs answer", cleared.Nodes[0].Code, code)
		if cleared.Nodes[0].Code == "ok" && code != 0 || cleared.Nodes[0].Code != "ok" && (code != 1 || !strings.Contains(e, "0 of 1 servers cleared")) {
			t.Fatal("clear-logs exit", code, out, e)
		}
	}
	// CD lives in app.yaml x-sfc.cd: there is no cd set or cd.yaml.
	if code, _, e := sfcli(t, "cd", "show", "app"); code == 0 || !strings.Contains(e, "add x-sfc.cd") {
		t.Fatal("app without CD shown as CD", code, e)
	}
	if code, _, _ := sfcli(t, "cd", "set", "app", "-f", "cd.yaml"); code != 2 {
		t.Fatal("cd set still exists", code)
	}
	// "up" leaves a running app alone and names an app that does not exist.
	if code, _, e := sfcli(t, "app", "up", "app", "missing"); code == 0 || !strings.Contains(e, "app is already") || !strings.Contains(e, "not started: missing") {
		t.Fatal(code, e)
	}
	// Down needs confirmation; without a terminal -y gives it.
	if code, _, e := sfcli(t, "app", "down", "app", "--no-wait"); code == 0 || !strings.Contains(e, "-y") {
		t.Fatal(code, e)
	}
	if out := ok("app", "down", "app", "-y", "--no-wait", "--id", "first-down"); !strings.Contains(out, "first-down") {
		t.Fatal(out)
	}
	if out := ok("op", "show", "first-down", "-o", "json"); !strings.Contains(out, `"kind": "app-down"`) {
		t.Fatal(out)
	}
	// The down was sent with --no-wait, so the app may still be going down
	// (under load it is): "up" says so and asks to run it again once it is
	// down, which is what this does, for as long as the app is going down.
	// Then "up" deploys the file the cluster keeps.
	var code int
	var o, e string
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		code, o, e = sfcli(t, "app", "up", "app", "--no-wait")
		if !strings.Contains(e, "it is going down") || time.Now().After(deadline) {
			break
		}
	}
	if code != 0 || !strings.Contains(e, "app: operation ") || !strings.Contains(o, "accepted") {
		t.Fatal(code, o, e)
	}
	if strings.Contains(out, "wallet secret") {
		t.Fatal("password printed")
	}
}
