// SPDX-License-Identifier: Apache-2.0

package logsub

import (
	"bytes"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExpand(t *testing.T) {
	got, err := Expand([]string{"network", "sfcp", "network"})
	if err != nil || len(got) != 2 || got[0] != Network || got[1] != SFCP {
		t.Fatalf("Expand = %v, %v", got, err)
	}
	if all, err := Expand([]string{"all"}); err != nil || len(all) != len(Names) {
		t.Fatalf("all = %v, %v", all, err)
	}
	if _, err := Expand([]string{"nope"}); err == nil {
		t.Fatal("unknown name accepted")
	}
}

func TestDebugGoesOnlyToRing(t *testing.T) {
	var stderr bytes.Buffer
	g := New(&stderr, 1<<16)
	net := g.For(Network)
	net.Debug("hidden while info")
	g.Levels.Set([]Sub{Network})
	net.Debug("route read", "table", 254)
	g.For(SFCP).Debug("other feature stays quiet")
	net.Info("link up")
	if strings.Contains(stderr.String(), "route read") || !strings.Contains(stderr.String(), "link up") || !strings.Contains(stderr.String(), "sub=network") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	page := g.Ring.Read(Query{MinLevel: slog.LevelDebug})
	var lines []string
	for _, e := range page.Entries {
		lines = append(lines, string(e.Line))
	}
	all := strings.Join(lines, "\n")
	if len(page.Entries) != 2 || !strings.Contains(all, "route read") || strings.Contains(all, "hidden") || strings.Contains(all, "other feature") {
		t.Fatalf("ring = %s", all)
	}
	if page.Entries[0].Sub != Network || page.Entries[0].Level != slog.LevelDebug {
		t.Fatalf("entry = %+v", page.Entries[0])
	}
	if info := g.Ring.Read(Query{}); len(info.Entries) != 1 {
		t.Fatalf("info read = %d lines", len(info.Entries))
	}
}

func TestDebugRateLimit(t *testing.T) {
	g := New(&bytes.Buffer{}, 1<<22)
	g.Levels.Set([]Sub{DNS})
	l := g.For(DNS)
	for range DebugPerSecond + 50 {
		l.Debug("query")
	}
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 10*time.Millisecond)))
	l.Debug("after")
	page := g.Ring.Read(Query{MinLevel: slog.LevelDebug})
	text := ""
	for _, e := range page.Entries {
		text += string(e.Line) + "\n"
	}
	if !strings.Contains(text, "dropped") || !strings.Contains(text, "after") {
		t.Fatalf("no drop note: %d lines", len(page.Entries))
	}
}

func TestRingBudgetAndCursor(t *testing.T) {
	r := NewRing(200)
	for i := range 20 {
		r.Write([]byte(`{"level":"INFO","sub":"sfcp","msg":"line ` + string(rune('a'+i)) + `"}` + "\n"))
	}
	first := r.Read(Query{})
	if len(first.Entries) == 0 || len(first.Entries) == 20 {
		t.Fatalf("budget not applied: %d", len(first.Entries))
	}
	if gap := r.Read(Query{After: 1}); !gap.Gap {
		t.Fatal("dropped lines after cursor not reported")
	}
	if next := r.Read(Query{After: first.Next}); len(next.Entries) != 0 || next.Next != first.Next {
		t.Fatalf("cursor read = %+v", next)
	}
	if subs := r.Read(Query{Subs: []Sub{Network}}); len(subs.Entries) != 0 {
		t.Fatal("feature filter ignored")
	}
}

func TestBridgeAndLastFile(t *testing.T) {
	var stderr bytes.Buffer
	g := New(&stderr, 1<<16)
	g.Bridge()
	defer log.SetOutput(os.Stderr)
	log.Printf("legacy %d", 7)
	if !strings.Contains(stderr.String(), "legacy 7") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	dir := t.TempDir()
	if err := g.WriteLast(dir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, LastFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("last file = %v, %v", info, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, LastFile))
	if !strings.Contains(string(raw), "legacy 7") {
		t.Fatalf("last = %s", raw)
	}
}
