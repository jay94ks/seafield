// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestPrintInspect(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	q := control.NodeInspectQuery{Node: "jay2", Topic: control.InspectStatus}
	data, _ := json.Marshal(map[string]any{"Schema": 1, "Node": "jay2", "Version": "0.1.0-b9", "NowMillis": now.Add(3 * time.Second).UnixMilli(), "Leader": "jay3", "Index": 42, "FromNewerBuild": true})
	reply := control.NodeInspectReplyOf(q, 1, data)
	var out, errOut bytes.Buffer
	c := &cli.Context{Out: &out, Err: &errOut}
	if err := printInspect(c, cli.Table, reply, now); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "3s ahead of this computer") || !strings.Contains(text, "jay3") || !strings.Contains(text, "0.1.0-b9") {
		t.Fatal(text)
	}
	// -o json keeps fields this build does not know.
	out.Reset()
	if err := printInspect(c, cli.JSON, reply, now); err != nil || !strings.Contains(out.String(), "FromNewerBuild") {
		t.Fatalf("%s %v", out.String(), err)
	}
	// Topic container prints the cluster app container's settings, and
	// says why when there is none.
	cq := control.NodeInspectQuery{Node: "jay2", Topic: control.InspectContainer, Container: "web"}
	data, _ = json.Marshal(api.InspectContainer{Schema: 1, Node: "jay2", App: "web", Detail: &containerops.ContainerDetail{Name: "sfc-cluster-app-web", Entrypoint: []string{"/sfc-web"}, Command: []string{"serve", "--listen", ":8080"}, Running: true, Environment: []containerops.DetailEnvironment{{Name: "SFC_KEY", Source: "native-only", Present: true}}}})
	out.Reset()
	if err := printInspect(c, cli.Table, control.NodeInspectReplyOf(cq, 1, data), now); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, `"/sfc-web"`) || !strings.Contains(text, `"serve" "--listen" ":8080"`) || !strings.Contains(text, "running") || !strings.Contains(text, "SFC_KEY") {
		t.Fatal(text)
	}
	data, _ = json.Marshal(api.InspectContainer{Schema: 1, Node: "jay2", App: "shop", Error: "\"shop\" is not a cluster app"})
	if err := printInspect(c, cli.Table, control.NodeInspectReplyOf(cq, 1, data), now); err == nil || !strings.Contains(err.Error(), "not a cluster app") {
		t.Fatalf("no detail: %v", err)
	}
	for _, args := range [][]string{{"node", "inspect", "jay2", "container"}, {"node", "inspect", "jay2", "status", "--name", "web"}, {"node", "inspect", "jay2", "container", "--name", "web", "--container", "x"}} {
		var o, e bytes.Buffer
		if code := cli.Execute(newRoot(&globals{}), args, cli.Env{Out: &o, Err: &e, In: strings.NewReader("")}); code != 2 {
			t.Fatalf("%v: exit %d %s", args, code, e.String())
		}
	}
	// A deep topic on a node with diagnostics off says what to change.
	off := control.NodeInspectReplyOf(control.NodeInspectQuery{Node: "jay2", Topic: control.InspectNet}, 1, []byte("{}"))
	off.Off = true
	if err := printInspect(c, cli.Table, off, now); err == nil || !strings.Contains(err.Error(), "diagnostics.enabled: true") {
		t.Fatalf("off: %v", err)
	}
	// Refusals show their reason in words.
	ref, _ := json.Marshal(api.InspectRefusals{Schema: 1, Node: "jay2", Entries: []api.RefusalEntry{{Seq: 7, Method: "node-inspect", Code: "denied", Refusal: &api.Refusal{Code: api.RefuseNoGrant, Reason: "no grant"}}}, Next: 7})
	out.Reset()
	if err := printInspect(c, cli.Table, control.NodeInspectReplyOf(control.NodeInspectQuery{Node: "jay2", Topic: control.InspectRefusals}, 1, ref), now); err != nil || !strings.Contains(out.String(), "NO_GRANT: no grant") {
		t.Fatalf("%s %v", out.String(), err)
	}
}

// Topic problems prints one row per failing step, and a refusal from an
// older sfcd says that it may not know the topic.
func TestPrintInspectProblems(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	q := control.NodeInspectQuery{Node: "jay2", Topic: control.InspectProblems}
	data, _ := json.Marshal(api.InspectProblems{Schema: 1, Node: "jay2", Problems: []api.InspectProblem{{Loop: "modules", Step: "managed", Error: "pending", First: uint64(now.Add(-time.Hour).UnixMilli()), Last: uint64(now.UnixMilli()), Count: 7}}})
	var out, errOut bytes.Buffer
	c := &cli.Context{Out: &out, Err: &errOut}
	if err := printInspect(c, cli.Table, control.NodeInspectReplyOf(q, 1, data), now); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "modules/managed") || !strings.Contains(text, "pending") || !strings.Contains(text, "7") {
		t.Fatal(text)
	}
	out.Reset()
	data, _ = json.Marshal(api.InspectProblems{Schema: 1, Node: "jay2"})
	if err := printInspect(c, cli.Table, control.NodeInspectReplyOf(q, 1, data), now); err != nil || !strings.Contains(errOut.String(), "no failing step") {
		t.Fatalf("%s %v", errOut.String(), err)
	}
	refused := &userauth.Error{Code: "invalid"}
	if err := olderInspectTopic(q, refused); !errors.Is(err, refused) || !strings.Contains(err.Error(), "older than this sfcli") {
		t.Fatal(err)
	}
	if err := olderInspectTopic(control.NodeInspectQuery{Node: "jay2", Topic: control.InspectWaits}, refused); err != refused {
		t.Fatal("hint on a topic every sfcd knows", err)
	}
	if err := olderInspectTopic(q, &userauth.Error{Code: "denied"}); strings.Contains(err.Error(), "older") {
		t.Fatal("hint on a denial", err)
	}
}
