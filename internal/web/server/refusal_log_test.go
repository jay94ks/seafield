// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"bytes"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRefusedAPIRequestIsLoggedWithRouteAndReason(t *testing.T) {
	var buf bytes.Buffer
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/things/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "name must be a clean directory")
	})
	mux.HandleFunc("GET /api/v1/ok", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("fine")) })
	s := &Server{log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	rec := httptest.NewRecorder()
	s.logRefusals(rec, httptest.NewRequest("GET", "/api/v1/things/secret-token-in-path?q=secret", nil), mux)
	out := buf.String()
	if rec.Code != 422 || !strings.Contains(out, "GET") || !strings.Contains(out, "/api/v1/things/{id}") || !strings.Contains(out, "name must be a clean directory") || !strings.Contains(out, "status=422") {
		t.Fatalf("refusal not logged with its route and reason: %q", out)
	}
	if strings.Contains(out, "secret") {
		t.Fatalf("path value or query logged: %q", out)
	}
	buf.Reset()
	s.logRefusals(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/ok", nil), mux)
	if buf.Len() != 0 {
		t.Fatalf("an answered request logged: %q", buf.String())
	}
	// Off by default: info level logs nothing.
	s.log = slog.New(slog.NewTextHandler(&buf, nil))
	s.logRefusals(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/things/x", nil), mux)
	if buf.Len() != 0 {
		t.Fatalf("logged at info level: %q", buf.String())
	}
}

type hijackRecorder struct {
	*httptest.ResponseRecorder
	hijacked bool
}

func (h *hijackRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

// With debug on the wrapper must stay invisible to streams and upgrades:
// the event stream still flushes and a takeover still reaches the real
// connection. With debug off the handler gets the writer itself.
func TestRefusalRecorderKeepsFlushAndHijack(t *testing.T) {
	var buf bytes.Buffer
	var sawFlusher, sawHijacker, sameWriter bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, sawFlusher = w.(http.Flusher)
		_, sawHijacker = w.(http.Hijacker)
		w.(http.Flusher).Flush()
		_, _, _ = w.(http.Hijacker).Hijack()
		_, sameWriter = w.(*hijackRecorder)
	})
	s := &Server{log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	rec := &hijackRecorder{ResponseRecorder: httptest.NewRecorder()}
	s.logRefusals(rec, httptest.NewRequest("GET", "/api/v1/events", nil), next)
	if !sawFlusher || !sawHijacker || !rec.Flushed || !rec.hijacked || sameWriter {
		t.Fatalf("flusher=%v hijacker=%v flushed=%v hijacked=%v wrapped=%v", sawFlusher, sawHijacker, rec.Flushed, rec.hijacked, !sameWriter)
	}
	s.log = slog.New(slog.NewTextHandler(&buf, nil))
	rec = &hijackRecorder{ResponseRecorder: httptest.NewRecorder()}
	s.logRefusals(rec, httptest.NewRequest("GET", "/api/v1/events", nil), next)
	if !sameWriter {
		t.Fatal("with debug off the handler must get the original writer")
	}
}
