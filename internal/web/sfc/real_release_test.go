// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// One login signs more changes than the 256-entry ledger holds, a third of
// them refused: settled requests are given back and none ends in ledger-full.
func TestRealLoginReleasesSettledRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real sfcd")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	node := newRealNode(t, ctx)
	client, err := NewReal(node.Config)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := client.Dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := realKeyLogin(t, ctx, conn, "admin", node.Admin.Private)
	var first SignedOp
	var firstResult Result
	refused := 0
	for i := range 300 {
		// Every third one asks for a tenant that already exists.
		name := fmt.Sprintf("t%03d", i)
		if i%3 == 2 {
			name = "t000"
		}
		op, err := conn.Prepare(ctx, realChange(t, ActionCreateTenant, s.User, 0, control.TenantID{ID: name}), 0)
		if err != nil {
			t.Fatal(i, "prepare", err)
		}
		res, err := conn.Submit(ctx, op)
		if err != nil {
			t.Fatal(i, "submit", err)
		}
		if i%3 == 2 {
			refused++
			if res.Code == ResultApplied || res.Code == ResultLedgerFull {
				t.Fatal(i, "duplicate tenant", res.Code, res.Reason)
			}
		} else if res.Code != ResultApplied {
			t.Fatal(i, res.Code, res.Reason)
		}
		if i == 0 {
			first, firstResult = op, res
		}
	}
	if refused != 100 {
		t.Fatal("refused", refused)
	}
	// The first request's receipt was released: sent again, it is refused
	// and not run.
	again, err := conn.Submit(ctx, first)
	if err != nil || again.Code == ResultApplied || again.Revision == firstResult.Revision && again.Code == firstResult.Code {
		t.Fatal("a released request was answered or run again", again, err)
	}
}
