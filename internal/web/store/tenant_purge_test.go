// SPDX-License-Identifier: Apache-2.0

package store

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSyncTenantSinceRemovesTheEarlierTenantsRows(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old, since := time.Unix(100, 0).UTC(), int64(200)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.PutIncident(&Incident{ID: "old", Tenant: "gone", At: old}))
	must(s.PutIncident(&Incident{ID: "new", Tenant: "gone", At: time.Unix(300, 0)}))
	must(s.PutIncident(&Incident{ID: "other", Tenant: "other", At: old}))
	must(s.CreateWebhook(&Webhook{Name: "hook", Tenant: "gone", CreatedAt: old}))
	must(s.PutLayout("gone", "app", "d", []byte(`{}`)))
	must(s.PutLayout("other", "app", "d", []byte(`{}`)))
	must(s.CreateMCPServer(&MCPServer{Name: "tool", Users: MCPUsers{Tenants: []string{"gone", "other"}},
		Tools: []*MCPTool{{Name: "t", Tenants: []string{"gone"}}}}))
	must(s.PutNotifyPrefs("u", &NotifyPrefs{MutedTenants: []string{"gone", "other"}}))
	must(s.PutAutoBackup(&AutoBackup{Enabled: true, Tenant: "gone", Volume: "v"}))

	changed, err := s.SyncTenantSince(map[string]int64{"gone": since, "other": 0})
	must(err)
	if len(changed) != 1 || changed[0] != "gone" {
		t.Fatal(changed)
	}
	incidents, err := s.ListIncidents()
	must(err)
	left := map[string]bool{}
	for _, in := range incidents {
		left[in.ID] = true
	}
	if left["old"] || !left["new"] || !left["other"] {
		t.Fatal(left)
	}
	hooks, err := s.ListWebhooks()
	must(err)
	if len(hooks) != 0 {
		t.Fatal("the webhook stayed", hooks)
	}
	if raw, _ := s.GetLayout("gone", "app", "d"); raw != nil {
		t.Fatal("the layout stayed")
	}
	if raw, _ := s.GetLayout("other", "app", "d"); raw == nil {
		t.Fatal("another tenant's layout went")
	}
	m, err := s.GetMCPServer("tool")
	must(err)
	if len(m.Users.Tenants) != 1 || m.Users.Tenants[0] != "other" {
		t.Fatal(m.Users.Tenants)
	}
	if tool := m.Tools[0]; len(tool.Tenants) != 0 || tool.AllTenants {
		t.Fatal("the tool still names the tenant, or is open to all", tool.Tenants, tool.AllTenants)
	}
	prefs, err := s.GetNotifyPrefs("u")
	must(err)
	if len(prefs.MutedTenants) != 1 || prefs.MutedTenants[0] != "other" {
		t.Fatal(prefs.MutedTenants)
	}
	backup, err := s.GetAutoBackup()
	must(err)
	if backup.Enabled || backup.Tenant != "" {
		t.Fatal("the backup still writes to the old volume", backup)
	}
	// The same creation time removes nothing again.
	must(s.PutLayout("gone", "app", "d", []byte(`{}`)))
	changed, err = s.SyncTenantSince(map[string]int64{"gone": since})
	must(err)
	if len(changed) != 0 {
		t.Fatal(changed)
	}
	// An older answer, from a server that lags behind, changes nothing.
	changed, err = s.SyncTenantSince(map[string]int64{"gone": since - 1})
	must(err)
	if at, _ := s.TenantSince("gone"); at != since || len(changed) != 0 {
		t.Fatal(at, changed)
	}
}
