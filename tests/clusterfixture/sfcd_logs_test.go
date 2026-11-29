// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
)

// A server's sfcd log ring is read through another server, only with that
// server's diagnostics-read grant (devel/design/diagnostics.md C1).
func TestNodeSfcdLogsNeedGrant(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// Every node in this process shares one ring.
	g := logsub.New(os.Stderr, 0)
	logsub.SetDefault(g)
	g.Levels.Set([]logsub.Sub{logsub.Diag})
	c := New(t, ctx, 2)
	client, session := c.AdminSession()
	q := control.NodeSfcdLogsQuery{Node: "node-1", Level: "debug", Subs: []string{"diag"}}
	if _, err := client.NodeSfcdLogs(ctx, c.Peer(0), session, q); err == nil {
		t.Fatal("read without a grant")
	}
	c.Change(0, "diag-grant", control.DiagnosticsReadAction, 0, control.DiagnosticsReadDelta{Grant: []control.DiagnosticsReadGrant{{User: "u-admin", Nodes: []string{"node-1"}}}})
	logsub.For(logsub.Diag).Debug("sfcd-logs canary", "n", 1)
	page, err := client.NodeSfcdLogs(ctx, c.Peer(0), session, q)
	if err != nil || !page.Valid(q) {
		t.Fatalf("page = %+v, %v", page, err)
	}
	found := false
	for _, line := range page.Lines {
		found = found || strings.Contains(line.Line, "sfcd-logs canary")
	}
	if !found {
		t.Fatalf("canary missing from %d lines", len(page.Lines))
	}
	// The cursor continues after the last line.
	q.After = page.Next
	if next, err := client.NodeSfcdLogs(ctx, c.Peer(0), session, q); err != nil || len(next.Lines) != 0 && next.Lines[0].Seq <= page.Next {
		t.Fatalf("next = %+v, %v", next, err)
	}
	// node-0 is not granted.
	q = control.NodeSfcdLogsQuery{Node: "node-0"}
	if _, err := client.NodeSfcdLogs(ctx, c.Peer(1), session, q); err == nil {
		t.Fatal("read of an ungranted server")
	}
}

// node.yaml diagnostics.debug "engine" raises sfed's level over purpose 40
// when the engine connects; a reload without it sends the level back.
func TestEngineLevelFollowsDiagnostics(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	g := logsub.New(os.Stderr, 0)
	logsub.SetDefault(g)
	g.Levels.Set([]logsub.Sub{logsub.Engine})
	c := New(t, ctx, 1)
	engine := c.Nodes[0].Engine
	c.Wait("engine debug", func() bool { return engine.LogLevel() == "debug" })
	g.Levels.Set(nil) // a reload that drops engine
	c.Wait("engine back to its level", func() bool { return engine.LogLevel() == "info" })
}
