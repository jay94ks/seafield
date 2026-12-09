// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// A connected DNS domain leaves with its ingress tree domain point: the
// web's domain-remove drops the row and the use mark right away, and the
// watcher's round finds one the tree lost another way (a row whose domain
// was never in the tree here stands for a domain removed with sfcli), and
// keeps one the certificate store's domain list still names.
func TestDNSDomainLeavesWithTreeDomain(t *testing.T) {
	f, _, _ := dnsFixture(t)
	fakeLogin(t, f, "admin")
	connectDNSAccount(t, f, "hsdns", "fake-token-1234")
	add := map[string]any{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "cluster"}}}
	if code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": newOpID(), "ops": []any{add}}); opState(t, code, out) != "applied" {
		t.Fatalf("domain-add: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/dns/domains", map[string]any{"domain": "example.com", "provider": "hsdns"}); code != 201 {
		t.Fatalf("register with provider: %d %v", code, out)
	}
	marks := func() string {
		_, out := f.do("GET", "/api/v1/dns/providers", nil)
		return mustString(out)
	}
	if !strings.Contains(marks(), `"ref":"dns/example.com"`) {
		t.Fatalf("no use mark: %s", marks())
	}

	rm := map[string]any{"op": "domain-remove", "address": "example.com"}
	if code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": newOpID(), "ops": []any{rm}}); opState(t, code, out) != "applied" {
		t.Fatalf("domain-remove: %d %v", code, out)
	}
	if _, err := f.store.GetDNSDomain("example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row after domain-remove: %v", err)
	}
	if strings.Contains(marks(), `"ref":"dns/example.com"`) {
		t.Fatalf("use mark after domain-remove: %s", marks())
	}

	// A row (and mark) the tree does not name, and one it still does.
	if err := f.store.CreateDNSDomain(&store.DNSDomain{Domain: "gone.example.org", Provider: "hsdns", AddedBy: "admin", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if code, out := f.do("POST", "/api/v1/dns/domains", map[string]any{"domain": "example.net", "provider": "hsdns"}); code != 201 {
		t.Fatalf("register kept: %d %v", code, out)
	}
	var ws *webSession
	f.srv.sessions.mu.Lock()
	for _, s := range f.srv.sessions.live {
		if s.user.Username == "admin" {
			ws = s
		}
	}
	f.srv.sessions.mu.Unlock()
	if ws == nil {
		t.Fatal("no admin login")
	}
	if err := ws.do(context.Background(), func(ctx context.Context, c sfc.Conn) error {
		return f.srv.providerUse(ctx, c, ws, true, dnsUse("hsdns", "gone.example.org"))
	}); err != nil {
		t.Fatal(err)
	}
	f.srv.dnsTreePoll(context.Background(), ws)
	if _, err := f.store.GetDNSDomain("gone.example.org"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("row the tree does not name: %v", err)
	}
	if m := marks(); strings.Contains(m, `"ref":"dns/gone.example.org"`) || !strings.Contains(m, `"ref":"dns/example.net"`) {
		t.Fatalf("marks after the round: %s", m)
	}
	if _, err := f.store.GetDNSDomain("example.net"); err != nil {
		t.Fatalf("kept row: %v", err)
	}
}
