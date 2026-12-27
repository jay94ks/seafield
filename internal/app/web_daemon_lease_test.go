// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/webd"
)

// A mark stands on the hand-over the row has now: an older one's time marks
// nothing, a repeat changes nothing, and a standalone goes by its name.
func TestMarkStartHandover(t *testing.T) {
	r := &Runtime{startTries: &startTries{Schema: 1, Rows: map[string]startTry{
		"a": {Native: "a", Tenant: "team", App: "shop", Task: "one", Tries: 3, HandedOver: 100},
		"b": {Native: "b", Tenant: "team", App: "scope", Standalone: "cache", Task: "two", Tries: 3, HandedOver: 100},
		"c": {Native: "c", Tenant: "team", App: "shop", Task: "three", Tries: 1},
	}}}
	taken := func() map[string]bool {
		out := map[string]bool{}
		for _, row := range startTryReport(r.startTryRows()).Rows {
			out[row.Task] = row.Taken
		}
		return out
	}
	q := api.WebHandover{Kind: api.WebHandoverStartGaveUp, Tenant: "team", App: "shop", Target: "one", At: 99_000}
	r.markStartHandover(q)
	if got := taken(); got["one"] {
		t.Fatal("an older hand-over marked the row", got)
	}
	q.At = 100_000
	r.markStartHandover(q)
	r.markStartHandover(q)
	r.markStartHandover(api.WebHandover{Tenant: "team", App: "cache", Target: "two"})
	r.markStartHandover(api.WebHandover{Tenant: "team", App: "shop", Target: "three"})
	if got := taken(); !got["one"] || !got["two"] || got["three"] {
		t.Fatal(got)
	}
}

// What a report says of sfwd does not move while it is there; the time it was
// last seen is there only once it is gone.
func TestWebDaemonReport(t *testing.T) {
	seen := time.Unix(500, 0)
	if got := webDaemonReport(webd.State{Up: true, Version: "v", Seen: seen}); !got.Up || got.Seen != 0 || got.Version != "v" {
		t.Fatal(got)
	}
	if got := webDaemonReport(webd.State{Seen: seen}); got.Up || got.Seen != 500 {
		t.Fatal(got)
	}
	if got := webDaemonReport(webd.State{}); got.Up || got.Seen != 0 {
		t.Fatal(got)
	}
}

// A lease socket that cannot be opened is tried again until it can.
func TestWebDaemonSocketIsTriedAgain(t *testing.T) {
	base := t.TempDir()
	blocked := filepath.Join(base, "run")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	r := &Runtime{ctx: ctx, webDaemonRetry: 10 * time.Millisecond}
	r.clusterApps.daemon.uid = func() (uint32, error) { return uint32(os.Getuid()), nil }
	defer func() { cancel(); r.wg.Wait() }()
	dir := filepath.Join(blocked, "web")
	r.listenWebDaemon(dir)
	r.listenWebDaemon(dir)
	time.Sleep(30 * time.Millisecond)
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c, err := net.Dial("unix", webDaemonLeaseSocket(dir))
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(end) {
			t.Fatal("never opened:", err)
		}
	}
}
