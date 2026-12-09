// SPDX-License-Identifier: Apache-2.0

// Package logsub is sfcd's one log: log/slog records that carry a `sub`
// attribute naming the feature they come from, a per-feature level table
// that node.yaml diagnostics.debug and `sfcli node debug` change at run
// time, and an in-memory ring that `sfcli logs --sfcd` reads
// (devel/design/diagnostics.md C1). It imports nothing of sfcd so app,
// network and sfcp can all use it.
//
// Debug is switched on only by the server's own node.yaml (and a reload):
// there is no remote switch (Jay 2026-11-29 00:05 KST). Debug lines go only
// to the ring, never to stderr or disk, so even the server's root reads
// them only through an account allowed to read diagnostics.
package logsub

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
)

// Sub names the feature a log line comes from.
type Sub string

// The fixed feature names (diagnostics.md 3절). node.yaml diagnostics.debug
// accepts exactly these and All.
const (
	SFCP     Sub = "sfcp"
	Raft     Sub = "raft"
	Members  Sub = "members"
	Network  Sub = "network"
	DNS      Sub = "dns"
	Egress   Sub = "egress"
	Firewall Sub = "firewall"
	Engine   Sub = "engine"
	Ingress  Sub = "ingress"
	Vault    Sub = "vault"
	Volume   Sub = "volume"
	Registry Sub = "registry"
	Build    Sub = "build"
	CD       Sub = "cd"
	Cert     Sub = "cert"
	Diag     Sub = "diag"
	Web      Sub = "web"

	// All stands for every name in a debug list.
	All Sub = "all"
	// None marks lines not yet given a feature (std log output while the
	// callers move to slog). Its level is never debug.
	None Sub = ""
)

// Names is every feature name in a fixed order.
var Names = []Sub{SFCP, Raft, Members, Network, DNS, Egress, Firewall, Engine, Ingress, Vault, Volume, Registry, Build, CD, Cert, Diag, Web}

// Valid reports whether name is a feature name or All.
func Valid(name string) bool { return Sub(name) == All || slices.Contains(Names, Sub(name)) }

// Expand turns a debug list into feature names: All becomes every name,
// duplicates go. An unknown name is an error.
func Expand(names []string) ([]Sub, error) {
	var out []Sub
	for _, n := range names {
		if !Valid(n) {
			return nil, errors.New("unknown diagnostics feature " + quote(n))
		}
		if Sub(n) == All {
			out = slices.Clone(Names)
			continue
		}
		if !slices.Contains(out, Sub(n)) {
			out = append(out, Sub(n))
		}
	}
	slices.Sort(out)
	return out, nil
}

func quote(s string) string { return "\"" + s + "\"" }

// Levels is the per-feature level table, set from node.yaml
// diagnostics.debug at start and on reload. It lives only in this
// server's memory.
type Levels struct {
	debug [17]atomic.Bool
	// deep is node.yaml diagnostics.enabled: deep diagnostic reads (the
	// network, nftables, conntrack ... inspect topics) are allowed.
	deep atomic.Bool

	mu      sync.Mutex
	changed chan struct{}
}

// NewLevels returns a table with every feature at info.
func NewLevels() *Levels { return &Levels{} }

// Set makes exactly the given features debug, and wakes every Changed
// channel taken before it.
func (l *Levels) Set(debug []Sub) {
	for i := range Names {
		l.debug[i].Store(slices.Contains(debug, Names[i]))
	}
	l.mu.Lock()
	if l.changed != nil {
		close(l.changed)
		l.changed = nil
	}
	l.mu.Unlock()
}

// SetDeep records node.yaml diagnostics.enabled (start and reload).
func (l *Levels) SetDeep(on bool) { l.deep.Store(on) }

// Deep reports whether node.yaml diagnostics.enabled allows deep reads.
func (l *Levels) Deep() bool { return l.deep.Load() }

// Changed is closed by the next Set (a reload), for a watcher that passes
// a level on, such as sfcd sending the engine's level to sfed.
func (l *Levels) Changed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.changed == nil {
		l.changed = make(chan struct{})
	}
	return l.changed
}

// Debug reports whether sub logs at debug now.
func (l *Levels) Debug(sub Sub) bool {
	i := slices.Index(Names, sub)
	return i >= 0 && l.debug[i].Load()
}

// On lists the features that are debug now.
func (l *Levels) On() []Sub {
	var out []Sub
	for i, s := range Names {
		if l.debug[i].Load() {
			out = append(out, s)
		}
	}
	return out
}

// Log is one sfcd's log setup: the level table, the ring and the
// handler that writes to both.
type Log struct {
	Levels *Levels
	Ring   *Ring
	Logger *slog.Logger
	h      *handler
}

// For is the logger of one feature.
func (g *Log) For(sub Sub) *slog.Logger { return g.Logger.With("sub", string(sub)) }

var (
	defaultMu sync.Mutex
	defaultG  *Log
)

// SetDefault makes g the process log that Default and For return. nil
// forgets it (tests), leaving slog's default logger as it is.
func SetDefault(g *Log) {
	defaultMu.Lock()
	defaultG = g
	defaultMu.Unlock()
	if g != nil {
		slog.SetDefault(g.Logger)
	}
}

// For is the process log's logger for sub; before SetDefault it is
// slog's default logger with the sub attribute.
func For(sub Sub) *slog.Logger {
	defaultMu.Lock()
	g := defaultG
	defaultMu.Unlock()
	if g == nil {
		return slog.Default().With("sub", string(sub))
	}
	return g.For(sub)
}

// Default is the process log, nil before SetDefault.
func Default() *Log {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	return defaultG
}

// Infof logs one info line of sub, message formatted as fmt.Sprintf does
// (for callers moving from log.Printf; new code passes attributes to For).
func Infof(sub Sub, format string, args ...any) { For(sub).Info(fmt.Sprintf(format, args...)) }

// Warnf is Infof at warn: something failed or is stuck.
func Warnf(sub Sub, format string, args ...any) { For(sub).Warn(fmt.Sprintf(format, args...)) }

// DebugOn reports whether sub logs at debug now, so a caller can skip
// building a debug line's arguments. Before SetDefault it is false.
func DebugOn(sub Sub) bool {
	g := Default()
	return g != nil && g.Levels.Debug(sub)
}

// Debugf is Infof at debug, kept only when node.yaml diagnostics.debug
// names sub. Arguments are formatted only then.
func Debugf(sub Sub, format string, args ...any) {
	if g := Default(); g != nil && !g.Levels.Debug(sub) {
		return
	}
	For(sub).Debug(fmt.Sprintf(format, args...))
}
