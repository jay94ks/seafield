// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func TestRenewableAndAFreshSessionIsUsedAsItIs(t *testing.T) {
	now := time.Now().Unix()
	s := access.Session{ID: "s1", AuthAt: now, IssuedAt: now, ExpiresAt: now + 300}
	for _, c := range []struct {
		name string
		st   Stored
		want bool
	}{
		{"password", Stored{Session: s}, true},
		{"private key or before renewal", Stored{Session: access.Session{IssuedAt: now}}, false},
		{"approved", Stored{Session: func() access.Session { a := s; a.Approval = &access.SessionApproval{}; return a }()}, false},
		{"pending logout", Stored{Session: s, Pending: &control.UserOperation{}}, false},
	} {
		if Renewable(c.st) != c.want {
			t.Fatal(c.name)
		}
	}
	// Issued under a minute ago: no request goes out (the client has no
	// transport, so one would fail).
	if got, err := (Client{}).RenewStored(context.Background(), sfcp.Peer{}, Stored{Session: s}); err != nil || got.Session.ID != "s1" {
		t.Fatal("fresh session renewed", err)
	}
}
