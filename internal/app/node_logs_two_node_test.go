// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"log"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logstore"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
)

// Both servers' sfcd rings and container logs read through one server, with
// lines that are long, escaped and larger than a page.
func TestTwoNodeLogReads(t *testing.T) {
	testRealManagedJoin(t, false, "node-logs")
}

func verifyTwoNodeLogs(t *testing.T, ctx context.Context, a, b *Runtime, client userauth.Client, admin access.Session, target sfcp.Peer, submit func(string, string, uint64, any)) {
	t.Helper()
	submit("logs-grant", control.DiagnosticsReadAction, 0, control.DiagnosticsReadDelta{Grant: []control.DiagnosticsReadGrant{{User: "admin", Nodes: []string{"node-a", "node-b"}}}})
	g := logsub.New(io.Discard, 0)
	// SetDefault also moves slog's and log's default output; put all back.
	previous, slogPrevious := logsub.Default(), slog.Default()
	writer, flags := log.Writer(), log.Flags()
	logsub.SetDefault(g)
	t.Cleanup(func() {
		logsub.SetDefault(previous)
		slog.SetDefault(slogPrevious)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	g.Logger.Info("plain line")
	g.Logger.Info("escaped <&> \"line\"\n\tsecond", "err", "\x00\x1b[31m\u2028한글")
	g.Logger.Info(strings.Repeat("long ", 40000))
	g.Logger.Info(strings.Repeat("\x01<", 40000))
	for i := 0; i < 400; i++ {
		g.Logger.Info("filler", "n", i, "pad", strings.Repeat("x", 600))
	}
	for _, r := range []*Runtime{a, b} {
		if r.logs == nil {
			store, err := logstore.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			r.logs = store
		}
		var recs []logstore.Record
		for i, line := range []string{"web started", strings.Repeat("y", 200<<10), "\x00\xff<>", ""} {
			recs = append(recs, logstore.Record{Seq: uint64(i + 1), Time: time.Now(), Data: []byte(line)})
		}
		if _, err := r.logs.Append(strings.Repeat("ab", 32), logstore.Meta{Name: "web-1", Key: "cluster-app/web"}, recs); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range []string{"node-a", "node-b"} {
		q := control.NodeSfcdLogsQuery{Node: node}
		for pages := 0; pages < 50; pages++ {
			page, err := client.NodeSfcdLogs(ctx, target, admin, q)
			if err != nil {
				t.Error("sfcd", node, pages, err)
				break
			}
			q.After = page.Next
			if !page.More {
				break
			}
		}
		lq := control.NodeLogsQuery{Node: node, App: "web", Stdout: true, Stderr: true, Tail: 200}
		page, err := client.NodeLogs(ctx, target, admin, lq)
		if err != nil || page.Code != "ok" || len(page.Lines) == 0 {
			t.Error("web", node, page.Code, len(page.Lines), err)
		}
	}
}
