// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
)

// debugLog makes a fresh process log with SFCP at debug, restored after the
// test.
func debugLog(t *testing.T, subs ...logsub.Sub) *logsub.Log {
	t.Helper()
	previous, slogPrevious := logsub.Default(), slog.Default()
	g := logsub.New(io.Discard, 1<<20)
	g.Levels.Set(subs)
	logsub.SetDefault(g)
	t.Cleanup(func() { logsub.SetDefault(previous); slog.SetDefault(slogPrevious) })
	return g
}

func ringText(g *logsub.Log) string {
	var lines []string
	for _, e := range g.Ring.Read(logsub.Query{MinLevel: slog.LevelDebug}).Entries {
		lines = append(lines, string(e.Line))
	}
	return strings.Join(lines, "\n")
}

// Lab 2026-11-30: debug [sfcp] was on but the ring had no SFCP debug line,
// because nothing wrote one. Dial, session and served requests now do, and
// carry no frame field or error text.
func TestDebugLinesForServedRequests(t *testing.T) {
	for _, network := range []string{"unix", "quic"} {
		t.Run(network, func(t *testing.T) {
			g := debugLog(t, logsub.SFCP)
			server, client, peer, path := u0UnixPair(t)
			ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
			defer cancel()
			if err := server.OnManagement(User, func(_ context.Context, _ *Session, stream Stream, frame Frame) error {
				if _, err := io.Copy(io.Discard, stream); err != nil {
					return err
				}
				frame.Kind = 2
				return WriteFrame(stream, frame)
			}); err != nil {
				t.Fatal(err)
			}
			if network == "unix" {
				if err := server.ListenUnix(path); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := server.Listen("127.0.0.1:0"); err != nil {
					t.Fatal(err)
				}
				peer.Endpoint = server.Addr().String()
				lookup := client.lookup
				client.lookup = func(key Identity) (Peer, bool) {
					if key == peer.Key {
						return peer, true
					}
					return lookup(key)
				}
			}
			s, err := client.Dial(ctx, peer)
			if err != nil {
				t.Fatal(err)
			}
			stream, err := s.OpenManagement(ctx)
			if err != nil {
				t.Fatal(err)
			}
			frame := u0UserFrame(42, []byte(diagnosticPrivate))
			if err := WriteFrame(stream, frame); err != nil {
				t.Fatal(err)
			}
			_ = stream.Close()
			if _, err := ReadFrame(stream, MaxBody); err != nil {
				t.Fatal(err)
			}
			want := "SFCP served: transport=" + network
			for !strings.Contains(ringText(g), want) {
				select {
				case <-ctx.Done():
					t.Fatalf("missing %q; ring=%s", want, ringText(g))
				case <-time.After(10 * time.Millisecond):
				}
			}
			text := ringText(g)
			for _, w := range []string{"SFCP dial: peer=", "SFCP session started: transport=" + network, "result=ok", `"sub":"sfcp"`} {
				if !strings.Contains(text, w) {
					t.Fatalf("missing %q; ring=%s", w, text)
				}
			}
			if strings.Contains(text, "PRIVATE") || strings.Contains(text, peer.Endpoint) && network == "quic" {
				t.Fatalf("debug line leaks a field or endpoint: %s", text)
			}
		})
	}
}

func TestDebugLinesOffByDefault(t *testing.T) {
	g := debugLog(t)
	debugServed("quic", Identity{1}, Frame{Purpose: User}, time.Millisecond, nil)
	debugDial(Peer{ID: "n"}, time.Millisecond, nil)
	if text := ringText(g); text != "" {
		t.Fatalf("debug off but ring = %s", text)
	}
}
