// SPDX-License-Identifier: Apache-2.0

package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func TestAuditAndNotificationRetention(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now()
	old, recent := now.Add(-48*time.Hour), now.Add(-time.Hour)
	s.AppendAudit(&AuditEntry{ID: "a", At: old, Area: "x"})
	s.AppendAudit(&AuditEntry{ID: "b", At: recent, Area: "x"})
	for _, u := range []string{"u1", "u2", "u10"} {
		s.PutNotification(&Notification{ID: "o", User: u, CreatedAt: old, ReadAt: old})
		s.PutNotification(&Notification{ID: "r", User: u, CreatedAt: recent, ReadAt: recent})
		s.PutNotification(&Notification{ID: "u", User: u, CreatedAt: old}) // unread: kept
	}
	if n, _ := s.PruneAudit(now.Add(-24 * time.Hour)); n != 1 {
		t.Fatalf("audit pruned %d", n)
	}
	if n, _ := s.PruneNotifications(now.Add(-24 * time.Hour)); n != 3 {
		t.Fatalf("notifications pruned %d", n)
	}
	// unread past the per-user bound: the oldest go
	for i := 0; i < MaxUnreadNotifications+2; i++ {
		s.PutNotification(&Notification{ID: fmt.Sprintf("x%04d", i), User: "u3", CreatedAt: old.Add(time.Duration(i) * time.Second)})
	}
	if n, _ := s.PruneNotifications(now.Add(-24 * time.Hour)); n != 2 {
		t.Fatalf("bounded %d", n)
	}
	if ns, unread, _ := s.ListNotifications("u3", false, 1); unread != MaxUnreadNotifications || ns[0].ID != fmt.Sprintf("x%04d", MaxUnreadNotifications+1) {
		t.Fatalf("u3: %d %+v", unread, ns)
	}
	es, _ := s.ListAudit(time.Time{}, 10, nil)
	if len(es) != 1 || es[0].ID != "b" {
		t.Fatalf("audit left: %+v", es)
	}
	for _, u := range []string{"u1", "u2", "u10"} {
		ns, unread, _ := s.ListNotifications(u, false, 10)
		if len(ns) != 2 || ns[0].ID != "r" || ns[1].ID != "u" || unread != 1 {
			t.Fatalf("%s left: %+v", u, ns)
		}
	}
	// paging: entries strictly older than before
	s.AppendAudit(&AuditEntry{ID: "c", At: now, Area: "x"})
	es, _ = s.ListAudit(now, 10, nil)
	if len(es) != 1 || es[0].ID != "b" {
		t.Fatalf("before page: %+v", es)
	}
}
