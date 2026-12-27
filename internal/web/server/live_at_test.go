// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// liveStart opens a tab's socket and returns the number its watch starts it at.
func liveStart(t *testing.T, f *fixture) uint64 {
	t.Helper()
	cfg, err := websocket.NewConfig(strings.Replace(f.http.URL, "http", "ws", 1)+"/api/v1/live", f.http.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Header = http.Header{}
	for _, c := range f.hc.Jar.Cookies(mustURL(f.http.URL)) {
		cfg.Header.Add("Cookie", c.Name+"="+c.Value)
	}
	conn, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		var fr liveFrame
		if err := websocket.JSON.Receive(conn, &fr); err != nil {
			t.Fatal(err)
		}
		if fr.Type == "changes" {
			return fr.Index
		}
	}
}

// readAt reads uri and returns the number on the answer (0: none).
func readAt(t *testing.T, f *fixture, ctx context.Context, uri string) uint64 {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", f.http.URL+uri, nil)
	resp, err := f.hc.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != 200 {
		t.Error(uri, resp.StatusCode)
	}
	n, _ := strconv.ParseUint(resp.Header.Get(liveAtHeader), 10, 64)
	return n
}

func theWatch(t *testing.T, s *Server) *liveWatch {
	t.Helper()
	s.live.mu.Lock()
	defer s.live.mu.Unlock()
	for _, w := range s.live.watches {
		return w
	}
	t.Fatal("no watch")
	return nil
}

func TestReadsCarryTheLiveNumber(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	ctx := context.Background()
	const uri = "/api/v1/t/shop/apps"

	if n := readAt(t, f, ctx, uri); n != 0 {
		t.Fatal("a number without a watch", n)
	}
	start := liveStart(t, f)
	at := readAt(t, f, ctx, uri)
	if at != start || liveStart(t, f) != at {
		t.Fatal("nothing changed, yet the numbers differ", start, at)
	}

	// A change between the read and a tab's start point.
	w := theWatch(t, f.srv)
	w.receive(sfc.ChangeBatch{Index: 50, Refs: []control.WatchRef{appRef("web")}})
	if next := liveStart(t, f); next <= at {
		t.Fatal("change not numbered", next, at)
	}

	// While the sfcd watch is broken no number is given, and what was
	// read before the break is read again after it.
	at = readAt(t, f, ctx, uri)
	w.lost()
	if n := readAt(t, f, ctx, uri); n != 0 {
		t.Fatal("a number while the watch is broken", n)
	}
	w.receive(sfc.ChangeBatch{Index: 50, EventsLost: true})
	if next := liveStart(t, f); next <= at {
		t.Fatal("lost events not numbered", next, at)
	}

	// A restarted daemon starts past every number it gave before.
	at = readAt(t, f, ctx, uri)
	again, _ := newFakeFixture(t)
	fakeLogin(t, again, "alice")
	if next := liveStart(t, again); next <= at {
		t.Fatal("restart reused a number", next, at)
	}
}

func TestJoinedReadGetsTheFirstReadsNumber(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	p := newFlightProbe(f)
	start := liveStart(t, f)
	ctx := context.Background()
	const uri = "/api/v1/test/probe"

	got := make(chan uint64, 2)
	go func() { got <- readAt(t, f, ctx, uri) }()
	<-p.entered
	// The watch moves on while the read is in flight, without the change
	// reaching the flights: a request that joins holds the same values.
	w := theWatch(t, f.srv)
	w.mu.Lock()
	w.seq++
	w.mu.Unlock()
	go func() { got <- readAt(t, f, ctx, uri) }()
	waiting(t, f.srv, 2)
	p.release <- struct{}{}
	if a, b := <-got, <-got; a != start || b != start {
		t.Fatal(start, a, b)
	}
}
