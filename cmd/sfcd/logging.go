// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"io"
	"path/filepath"
	"slices"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
)

// openLog sets up sfcd's one log from node.yaml diagnostics
// (devel/design/diagnostics.md C1) and makes it the process log.
func openLog(c config.Node, stderr io.Writer) *logsub.Log {
	size, _ := c.Diagnostics.SizeBytes() // LoadNode validated it
	g := logsub.New(stderr, size)
	g.Bridge()
	logsub.SetDefault(g)
	applyDiagnostics(g, c)
	return g
}

// applyDiagnostics sets the debug table and ring size from c.
func applyDiagnostics(g *logsub.Log, c config.Node) {
	size, _ := c.Diagnostics.SizeBytes()
	g.Ring.Resize(size)
	subs := c.Diagnostics.DebugSubs()
	g.Levels.SetDeep(c.Diagnostics.Enabled)
	g.Levels.Set(subs)
	diag := g.For(logsub.Diag)
	if slices.Contains(subs, logsub.Web) && (c.ClusterApps.Web == nil || !c.ClusterApps.Web.Enabled) {
		diag.Warn("diagnostics: web debug has no effect here: cluster_apps.web is not enabled on this server")
	}
	names := make([]string, len(subs))
	for i, s := range subs {
		names[i] = string(s)
	}
	diag.Info("diagnostics: applied node.yaml diagnostics", "enabled", c.Diagnostics.Enabled, "debug", names, "size", size, "last", c.Diagnostics.Last)
}

// reloadDiagnostics reads node.yaml again on SIGHUP and applies only its
// diagnostics block. Any other change waits for a restart; it says so
// instead of applying part of it.
func reloadDiagnostics(g *logsub.Log, path string, running config.Node) config.Node {
	diag := g.For(logsub.Diag)
	next, err := config.LoadNode(path)
	if err != nil {
		diag.Warn("diagnostics: reload failed: node.yaml not applied", "err", err)
		return running
	}
	if !sameApartFromDiagnostics(running, next) {
		diag.Warn("diagnostics: node.yaml has changes outside diagnostics; they apply only after sfcd restarts")
	}
	running.Diagnostics = next.Diagnostics
	applyDiagnostics(g, running)
	return running
}

func sameApartFromDiagnostics(a, b config.Node) bool {
	a.Diagnostics, b.Diagnostics = config.Diagnostics{}, config.Diagnostics{}
	a.EngineAPI, a.EngineSocket, a.AnonymousImages = "", "", nil
	b.EngineAPI, b.EngineSocket, b.AnonymousImages = "", "", nil
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// closeLog writes sfcd-last.jsonl when node.yaml diagnostics.last is on.
func closeLog(g *logsub.Log, c config.Node) {
	if !c.Diagnostics.Enabled || !c.Diagnostics.Last {
		return
	}
	if err := g.WriteLast(filepath.Join(c.Node.StateDir, "logs")); err != nil {
		g.For(logsub.Diag).Warn("diagnostics: last log not written", "err", err)
	}
}
