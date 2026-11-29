// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// DebugPerSecond caps debug lines per feature per second; the rest are
// counted and reported in one "dropped" line.
const DebugPerSecond = 200

// LastBytes is how much of the ring WriteLast keeps.
const LastBytes = 1 << 20

// LastFile is the last-lines file name inside the log directory.
const LastFile = "sfcd-last.jsonl"

// New sets up one sfcd log: info and above go to stderr as text and to the
// ring as JSON; debug goes to the ring only.
func New(stderr io.Writer, ringBytes int) *Log {
	if stderr == nil {
		stderr = os.Stderr
	}
	g := &Log{Levels: NewLevels(), Ring: NewRing(ringBytes)}
	shared := &shared{
		levels: g.Levels,
		text:   slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}),
		json:   slog.NewJSONHandler(g.Ring, &slog.HandlerOptions{Level: slog.LevelDebug}),
		limit:  map[Sub]*rate{},
	}
	g.h = &handler{shared: shared, text: shared.text, json: shared.json}
	g.Logger = slog.New(g.h)
	return g
}

// Bridge sends the standard library log package (log.Printf callers not
// yet moved to slog) into g at info with no feature.
func (g *Log) Bridge() {
	log.SetFlags(0)
	log.SetOutput(bridge{g.Logger})
}

type bridge struct{ l *slog.Logger }

func (b bridge) Write(p []byte) (int, error) {
	b.l.Info(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// WriteLast writes the newest LastBytes of the ring to dir/LastFile
// (0600), replacing an older one. sfcd calls it on exit when node.yaml
// diagnostics.last is true.
func (g *Log) WriteLast(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, LastFile+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err = tmp.Chmod(0o600); err == nil {
		_, err = tmp.Write(g.Ring.Tail(LastBytes))
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, LastFile))
}

type shared struct {
	levels *Levels
	text   slog.Handler
	json   slog.Handler
	mu     sync.Mutex
	limit  map[Sub]*rate
}

type rate struct {
	second  int64
	count   int
	dropped int
}

// allow counts one debug line of sub; it returns false over the cap and,
// on the first line of a new second after drops, the drop count to report.
func (s *shared) allow(sub Sub, now time.Time) (bool, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.limit[sub]
	if r == nil {
		r = &rate{}
		s.limit[sub] = r
	}
	sec, reported := now.Unix(), 0
	if sec != r.second {
		reported, r.second, r.count, r.dropped = r.dropped, sec, 0, 0
	}
	if r.count >= DebugPerSecond {
		r.dropped++
		return false, reported
	}
	r.count++
	return true, reported
}

type handler struct {
	*shared
	sub  Sub
	text slog.Handler
	json slog.Handler
}

func (h *handler) Enabled(_ context.Context, level slog.Level) bool {
	if level >= slog.LevelInfo {
		return true
	}
	if h.sub != None {
		return h.levels.Debug(h.sub)
	}
	return len(h.levels.On()) > 0 // the sub may come with the record
}

func (h *handler) Handle(ctx context.Context, r slog.Record) error {
	sub := h.sub
	if sub == None {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "sub" {
				sub = Sub(a.Value.String())
				return false
			}
			return true
		})
	}
	if r.Level < slog.LevelInfo {
		if !h.levels.Debug(sub) {
			return nil
		}
		ok, dropped := h.allow(sub, r.Time)
		if dropped > 0 {
			note := slog.NewRecord(r.Time, slog.LevelDebug, fmt.Sprintf("dropped %d debug lines over %d/s", dropped, DebugPerSecond), 0)
			_ = h.json.Handle(ctx, note)
		}
		if !ok {
			return nil
		}
		return h.json.Handle(ctx, r)
	}
	textErr := h.text.Handle(ctx, r.Clone())
	if err := h.json.Handle(ctx, r); err != nil {
		return err
	}
	return textErr
}

func (h *handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	n := *h
	for _, a := range attrs {
		if a.Key == "sub" {
			n.sub = Sub(a.Value.String())
		}
	}
	n.text, n.json = h.text.WithAttrs(attrs), h.json.WithAttrs(attrs)
	return &n
}

func (h *handler) WithGroup(name string) slog.Handler {
	n := *h
	n.text, n.json = h.text.WithGroup(name), h.json.WithGroup(name)
	return &n
}
