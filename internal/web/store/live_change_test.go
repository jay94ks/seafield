// SPDX-License-Identifier: Apache-2.0

package store

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// Committed writes of the records the live socket reports name the record,
// with the tenant that decides who hears of it; failed writes say nothing.
func TestStoreChangesNameRecords(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []Change
	s.OnChange(func(c Change) { got = append(got, c) })
	if err := s.CreateWebhook(&Webhook{Name: "hook", Tenant: "shop"}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWebhook(&Webhook{Name: "hook", Tenant: "shop"}); err != ErrConflict {
		t.Fatal(err)
	}
	if err := s.PutWebhookLink(&WebhookLink{ID: "l1", Webhook: "hook", CreatedAt: time.Now()}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveGuide(&Guide{Scope: "app/shop/web", Tenant: "shop"}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGuide("app/shop/web"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWebhook("hook"); err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{Kind: "webhook", Tenant: "shop", ID: "hook"},
		{Kind: "webhook-link", Tenant: "shop", ID: "l1"},
		{Kind: "guide", Tenant: "shop", ID: "app/shop/web"},
		{Kind: "guide", Tenant: "shop", ID: "app/shop/web", Deleted: true},
		{Kind: "webhook", Tenant: "shop", ID: "hook", Deleted: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

// A DNS domain's changes reach the tenants it is or was assigned to; an
// unchanged reach check says nothing.
func TestStoreDNSAndACMEChanges(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []Change
	s.OnChange(func(c Change) { got = append(got, c) })
	d := &DNSDomain{Domain: "shop.example", Provider: "p", Assignments: []DNSAssignment{{Tenant: "a", Names: []string{"shop"}}}}
	if err := s.CreateDNSDomain(d); err != nil {
		t.Fatal(err)
	}
	d.Assignments = []DNSAssignment{{Tenant: "b", Names: []string{"shop"}}}
	if err := s.PutDNSDomain(d); err != nil {
		t.Fatal(err)
	}
	if err := s.PutDNSHistory(&DNSHistory{Domain: "shop.example", ID: "h1", At: time.Unix(1, 0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateDNSServerLinks("shop.example", 0, func(l *DNSServerLinks) error {
		l.Rows["n1"] = &DNSServerLink{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reach := map[string]*DNSReach{"n1": {OK: true, At: time.Unix(2, 0)}}
	if err := s.SetDNSReach("shop.example", reach); err != nil {
		t.Fatal(err)
	}
	reach["n1"] = &DNSReach{OK: true, At: time.Unix(3, 0)}
	if err := s.SetDNSReach("shop.example", reach); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateACMECert(&ACMECert{Name: "c1"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDNSDomain("shop.example"); err != nil {
		t.Fatal(err)
	}
	if err := s.PutTrash(&TrashItem{ID: "t1", Tenant: "a", ExpiresAt: time.Unix(10, 0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TakeTrash("t1"); err != nil {
		t.Fatal(err)
	}
	key, err := s.PutArchived(&ArchivedApp{Tenant: "a", App: "web", DownAt: time.Unix(5, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteArchived(key); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendAudit(&AuditEntry{ID: "e1", Tenant: "a", At: time.Unix(6, 0)}); err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"a"}},
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"a", "b"}},
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"b"}},
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"b"}},
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"b"}},
		{Kind: "acme-cert", ID: "c1"},
		{Kind: "dns-domain", ID: "shop.example", Tenants: []string{"b"}, Deleted: true},
		{Kind: "trash", Tenant: "a", ID: "t1"},
		{Kind: "trash", Tenant: "a", ID: "t1", Deleted: true},
		{Kind: "archived-app", Tenant: "a", ID: "web"},
		{Kind: "archived-app", Tenant: "a", ID: "web"},
		{Kind: "audit", Tenant: "a", ID: "e1"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

// The web daemon's own records (notification settings, AI settings and usage,
// incident policy) are told as one "web-record" kind named by the record: a
// user's own prefs reach that user only, an app policy reaches its tenant,
// the rest the administrators. A failed update says nothing.
func TestStoreChangesWebRecords(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []Change
	s.OnChange(func(c Change) { got = append(got, c) })
	if err := s.PutNotifyPrefs("alice", &NotifyPrefs{}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutAICatalog("p", &AICatalog{Provider: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAIUsage(AIUsage{Day: "2026-01-01", Role: "r", Provider: "p", Model: "m", Requests: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendAIAudit(&AIAudit{ID: "a", At: time.Now(), Kind: "settings"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateIncidentPolicy(func(*IncidentPolicy) (*IncidentPolicy, error) { return &IncidentPolicy{}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAppIncidentPolicy("shop", "web", func(*AppIncidentPolicy) (*AppIncidentPolicy, error) { return &AppIncidentPolicy{}, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateAppIncidentPolicy("shop", "web", func(*AppIncidentPolicy) (*AppIncidentPolicy, error) { return nil, ErrConflict }); err == nil {
		t.Fatal("failed update succeeded")
	}
	want := []Change{
		{Kind: "web-record", User: "alice", ID: "notify-prefs"},
		{Kind: "web-record", ID: "ai-settings"},
		{Kind: "web-record", ID: "ai-usage"},
		{Kind: "web-record", ID: "ai-audit"},
		{Kind: "web-record", ID: "incident-policy"},
		{Kind: "web-record", Tenant: "shop", ID: "app-incident/web"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
