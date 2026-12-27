// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

type sinceConn struct {
	sfc.Conn
	since map[string]int64
}

func (c sinceConn) TenantSince(context.Context) (map[string]int64, error) { return c.since, nil }

func TestSyncTenantSinceDropsEarlierRows(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{opt: Options{Store: db}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := db.PutIncident(&store.Incident{ID: "old", Tenant: "gone", At: time.Unix(100, 0)}); err != nil {
		t.Fatal(err)
	}
	if err := s.syncTenantSince(context.Background(), sinceConn{since: map[string]int64{"gone": 200}}); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.ListIncidents(); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

type flakySinceConn struct {
	sfc.Conn
	fail  []error
	since map[string]int64
}

func (c *flakySinceConn) TenantSince(context.Context) (map[string]int64, error) {
	if len(c.fail) != 0 {
		err := c.fail[0]
		c.fail = c.fail[1:]
		return nil, err
	}
	return c.since, nil
}

// A failed read fails the screen and is asked again, so a row of the earlier
// tenant is never shown.
func TestSyncTenantViewsAsksAgainAfterAFailure(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &Server{opt: Options{Store: db}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := db.PutIncident(&store.Incident{ID: "old", Tenant: "gone", At: time.Unix(100, 0)}); err != nil {
		t.Fatal(err)
	}
	c := &flakySinceConn{fail: []error{sfc.ErrUnavailable}, since: map[string]int64{"gone": 200}}
	tenants := []sfc.TenantView{{ID: "gone", Revision: 7}}
	if err := s.syncTenantViews(context.Background(), c, tenants); err == nil {
		t.Fatal("a screen was served without the creation times")
	}
	if err := s.syncTenantViews(context.Background(), c, tenants); err != nil {
		t.Fatal(err)
	}
	if rows, err := db.ListIncidents(); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}

// An sfcd without the read serves the screen, and is asked again.
func TestSyncTenantViewsWithoutTheRead(t *testing.T) {
	s := &Server{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	c := &flakySinceConn{fail: []error{sfc.ErrInvalid, sfc.ErrInvalid}}
	tenants := []sfc.TenantView{{ID: "a", Revision: 1}}
	for range 2 {
		if err := s.syncTenantViews(context.Background(), c, tenants); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.fail) != 0 {
		t.Fatal("not asked again")
	}
}
