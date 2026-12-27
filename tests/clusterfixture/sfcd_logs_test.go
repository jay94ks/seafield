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
	"github.com/jay94ks/seafield/internal/userauth"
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
	c := NewIDs(t, ctx, ServerIDs(2))
	client, session := c.AdminSession()
	q := control.NodeSfcdLogsQuery{Node: ServerID(1), Level: "debug", Subs: []string{"diag"}}
	if _, err := client.NodeSfcdLogs(ctx, c.Peer(0), session, q); err == nil || !strings.Contains(err.Error(), "NO_GRANT") {
		t.Fatalf("read without a grant: %v", err)
	}
	// The refusal is kept in the ring of the server that refused it.
	if kept, _ := userauth.RecentRefusals().After(0); len(kept) == 0 || kept[len(kept)-1].Refusal == nil || kept[len(kept)-1].Refusal.Code != "NO_GRANT" || kept[len(kept)-1].Actor != "u-admin" {
		t.Fatalf("refusal ring = %+v", kept)
	}
	c.Change(0, "diag-grant", control.DiagnosticsReadAction, 0, control.DiagnosticsReadDelta{Grant: []control.DiagnosticsReadGrant{{User: "u-admin", Nodes: []string{ServerID(1)}}}})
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
	q = control.NodeSfcdLogsQuery{Node: ServerID(0)}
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
	c := NewIDs(t, ctx, ServerIDs(1))
	engine := c.Nodes[0].Engine
	c.Wait("engine debug", func() bool { return engine.LogLevel() == "debug" })
	g.Levels.Set(nil) // a reload that drops engine
	c.Wait("engine back to its level", func() bool { return engine.LogLevel() == "info" })
}

// A full page of the sfcd log ring, read through another server, fits the
// SFCP reply frame: lines full of quotes (escaped again in the reply's
// JSON) still travel, a page at a time.
func TestNodeSfcdLogsFullPageTravels(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	g := logsub.New(os.Stderr, 0)
	logsub.SetDefault(g)
	g.Levels.Set([]logsub.Sub{logsub.Diag})
	c := NewIDs(t, ctx, ServerIDs(2))
	client, session := c.AdminSession()
	c.Change(0, "diag-grant", control.DiagnosticsReadAction, 0, control.DiagnosticsReadDelta{Grant: []control.DiagnosticsReadGrant{{User: "u-admin", Nodes: []string{ServerID(1)}}}})
	quoted := strings.Repeat(`"\`, 2000)
	for i := 0; i < 200; i++ { // about 1.6 MiB in the ring, 4 KiB+ a line
		g.Ring.Write([]byte(`{"level":"INFO","sub":"diag","msg":"` + strings.ReplaceAll(strings.ReplaceAll(quoted, `\`, `\\`), `"`, `\"`) + `"}`))
	}
	q := control.NodeSfcdLogsQuery{Node: ServerID(1), Subs: []string{"diag"}}
	pages := 0
	for {
		page, err := client.NodeSfcdLogs(ctx, c.Peer(0), session, q)
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		pages++
		if !page.More {
			break
		}
		q.After = page.Next
	}
	if pages < 2 {
		t.Fatalf("read in %d pages", pages)
	}
}
