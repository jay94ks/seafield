// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bufio"
	"bytes"
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

// refusalRecorder watches the status of an API answer and keeps the first
// bytes of an error body, so a refused request can be logged with the code
// and message the client received. The body of a refusal holds the check and
// its reason, never a secret or the request's own input; the request path is
// logged as its route pattern, not as written (invite and reset links carry
// tokens in the path).
type refusalRecorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

const refusalBodyMax = 512

func (r *refusalRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *refusalRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	if r.status >= 400 && r.body.Len() < refusalBodyMax {
		room := refusalBodyMax - r.body.Len()
		if len(b) < room {
			room = len(b)
		}
		r.body.Write(b[:room])
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the real writer (flush, hijack).
func (r *refusalRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *refusalRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack passes a connection takeover (a websocket upgrade) to the real
// writer, so the wrapper never hides it.
func (r *refusalRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	return h.Hijack()
}

// logRefusals serves next and, when debug logging is on, logs every API
// answer of status 400 or more: method, route pattern, status and the error
// body (code and message) the client got.
func (s *Server) logRefusals(w http.ResponseWriter, r *http.Request, next http.Handler) {
	if s.log == nil || !s.log.Enabled(context.Background(), slog.LevelDebug) || !strings.HasPrefix(r.URL.Path, "/api/") {
		next.ServeHTTP(w, r)
		return
	}
	rec := &refusalRecorder{ResponseWriter: w}
	next.ServeHTTP(rec, r)
	if rec.status >= 400 {
		route := r.Pattern
		if route == "" {
			route = "(no route)"
		}
		s.log.Debug("api request refused", "method", r.Method, "route", route, "status", rec.status, "answer", strings.TrimSpace(rec.body.String()))
	}
}
