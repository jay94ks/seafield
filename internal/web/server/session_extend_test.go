// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestSessionExtend(t *testing.T) {
	f := newFixture(t)
	// no login to extend
	if code, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true}); code != 401 || errCode(out) != "session-expired" {
		t.Fatalf("extend without login: %d %v", code, out)
	}
	f.login()
	cookie := func() string {
		for _, c := range f.hc.Jar.Cookies(mustURL(f.http.URL)) {
			if c.Name == cookieName {
				return c.Value
			}
		}
		return ""
	}
	before := cookie()
	var ws *webSession
	for _, v := range f.srv.sessions.live {
		ws = v
	}
	soon := time.Now().Add(4 * time.Minute).Truncate(time.Second)
	ws.cmu.Lock()
	ws.expiresAt = soon
	old := ws.conn
	ws.cmu.Unlock()

	if code, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "bob", "method": "password", "extend": true}); code != 400 {
		t.Fatalf("extend as another user: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true})
	if code != 200 {
		t.Fatalf("extend challenge: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "pw"})
	if code != 200 {
		t.Fatalf("extend login: %d %v", code, out)
	}
	if cookie() != before {
		t.Fatal("extend must keep the cookie")
	}
	if len(f.srv.sessions.live) != 1 {
		t.Fatalf("extend made another login: %d", len(f.srv.sessions.live))
	}
	exp, _ := time.Parse(time.RFC3339, out["expiresAt"].(string))
	if !exp.After(soon.Add(time.Minute)) || !ws.expiry().Equal(exp) {
		t.Fatalf("expiry %v (was %v, ws %v)", exp, soon, ws.expiry())
	}
	rows, _ := f.store.ListSessions("u-alice")
	if len(rows) != 1 || !rows[0].ExpiresAt.Equal(exp) {
		t.Fatalf("session row: %+v", rows)
	}
	var now sfc.Conn
	_ = ws.do(context.Background(), func(_ context.Context, c sfc.Conn) error { now = c; return nil })
	if now == old {
		t.Fatal("calls must use the new sfcd session")
	}
	if old.(*testConn).closed {
		t.Fatal("old connection must stay open until its session ends")
	}
	ws.closeRenewed(soon.Add(-time.Second))
	if old.(*testConn).closed {
		t.Fatal("closed before its expiry")
	}
	ws.closeRenewed(soon)
	if !old.(*testConn).closed || len(ws.renewed) != 0 {
		t.Fatal("old connection must close at its expiry")
	}

	// another browser's cookie cannot finish an extend begun by this one
	code, out = f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true})
	if code != 200 {
		t.Fatalf("extend challenge: %d %v", code, out)
	}
	jar, _ := cookiejar.New(nil)
	other := &fixture{t: t, client: f.client, store: f.store, srv: f.srv, http: f.http, hc: &http.Client{Jar: jar}}
	if code, out := other.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "pw"}); code != 401 || errCode(out) != "session-expired" {
		t.Fatalf("extend from another browser: %d %v", code, out)
	}
}

func TestSessionExtendCap(t *testing.T) {
	f := newFixture(t)
	f.srv.sessions.limits = func() (time.Duration, time.Duration) { return 10 * time.Minute, 0 }
	f.login()
	var ws *webSession
	for _, v := range f.srv.sessions.live {
		ws = v
	}
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true})
	code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "pw"})
	if code != 200 {
		t.Fatalf("extend: %d %v", code, out)
	}
	if got := ws.expiry(); got.After(ws.issuedAt.Add(10 * time.Minute)) {
		t.Fatalf("extend passed the login cap: %v (issued %v)", got, ws.issuedAt)
	}
}

func TestRenewLiveRestartsWatch(t *testing.T) {
	f := newFixture(t)
	f.login()
	var ws *webSession
	for _, v := range f.srv.sessions.live {
		ws = v
	}
	cancelled := false
	w := &liveWatch{ws: ws, sockets: map[*liveSocket]struct{}{}, inner: func() { cancelled = true }}
	f.srv.live.mu.Lock()
	if f.srv.live.watches == nil {
		f.srv.live.watches = map[*webSession]*liveWatch{}
	}
	f.srv.live.watches[ws] = w
	f.srv.live.mu.Unlock()
	f.srv.renewLive(ws)
	if !cancelled || !w.renew {
		t.Fatalf("renew must end the watch in flight to restart it (cancelled %v renew %v)", cancelled, w.renew)
	}
}

// The account contract's login refusals reach the screen as they are, on a
// login and on an extend.
func TestLoginRefusalCodes(t *testing.T) {
	f := newFixture(t)
	cases := map[string]int{"denied": 403, "user-disabled": 403, "credential-suspended": 403, "credential-expired": 403, "unavailable": 503}
	for code, status := range cases {
		_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "alice", "method": "password"})
		if got, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "refuse:" + code}); got != status || errCode(out) != code {
			t.Fatalf("%s: %d %v", code, got, out)
		}
	}
	f.login()
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true})
	if got, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "refuse:user-disabled"}); got != 403 || errCode(out) != "user-disabled" {
		t.Fatalf("extend refusal: %d %v", got, out)
	}
	// a refused extend leaves the login as it was
	if code, _ := f.do("GET", "/api/v1/auth/session", nil); code != 200 {
		t.Fatalf("session after refused extend: %d", code)
	}
}

// A new sfcd session that ends before the current one is not used.
func TestSessionExtendShorter(t *testing.T) {
	f := newFixture(t)
	f.login()
	var ws *webSession
	for _, v := range f.srv.sessions.live {
		ws = v
	}
	late := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	ws.cmu.Lock()
	ws.expiresAt = late
	cur := ws.conn
	ws.cmu.Unlock()
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "pw"}); code != 200 {
		t.Fatalf("extend: %d %v", code, out)
	}
	var now sfc.Conn
	_ = ws.do(context.Background(), func(_ context.Context, c sfc.Conn) error { now = c; return nil })
	if now != cur || !ws.expiry().Equal(late) || len(ws.renewed) != 0 {
		t.Fatalf("a shorter session must not replace the current one (expiry %v)", ws.expiry())
	}
	last := f.client.conns[len(f.client.conns)-1]
	if !last.closed {
		t.Fatal("the unused new connection must be closed")
	}
}
