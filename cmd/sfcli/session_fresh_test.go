// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/userauth"
)

// A follow, wait or registry transfer asks for the session before each
// request: a session with more than a minute left, or one that does not
// renew, goes out as it is with no request (the client has no transport, so
// a request would fail), and parallel transfer requests share it safely.
func TestLongCommandsKeepAFreshOrUnrenewableSession(t *testing.T) {
	now := time.Now().Unix()
	fresh := access.Session{ID: "fresh", AuthAt: now, IssuedAt: now, ExpiresAt: now + 300}
	approved := access.Session{ID: "approved", AuthAt: now, IssuedAt: now - 270, ExpiresAt: now + 30, Approval: &access.SessionApproval{}}
	for _, stored := range []userauth.Stored{{Session: fresh, Username: "alice"}, {Session: approved, Username: "alice"}} {
		s := &session{Stored: stored}
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if got := s.fresh(context.Background()); got.Session.ID != stored.Session.ID || got.Username != "alice" {
					t.Error("session replaced", got.Session.ID)
				}
			}()
		}
		wg.Wait()
	}
	// A renewal that fails (here: no transport) keeps the session; the next
	// request says whether it still works.
	ending := access.Session{ID: "ending", AuthAt: now, IssuedAt: now - 270, ExpiresAt: now + 30}
	s := &session{Stored: userauth.Stored{Session: ending}}
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatal("a failed renewal panicked", r)
			}
		}()
		if got := s.fresh(context.Background()); got.Session.ID != "ending" {
			t.Fatal("failed renewal lost the session")
		}
	}()
}
