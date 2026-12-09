// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"testing"
)

// Lab 2026-12-08 (vps1, 2h+ "ingress applied report not applied"): an
// ingress-applied report carries no root CAS (Expected 0). Once the node's
// ledger filled and was collected, the root's report floor rose to the
// book's revision, and every later report fell below it as Expired.
func TestIngressAppliedReportOutlivesLedgerCollection(t *testing.T) {
	s, reduce, _ := reportFixture()
	admit := func(_ State, c Command) bool { return c.Actor == "node/reporter" && c.Kind == ModuleReport }
	report := func(i int) Command {
		c := Command{Kind: ModuleReport, Actor: "node/reporter", Epoch: 1, Key: "control/ingress-applied", Value: fmt.Sprint(i)}
		c.RequestID = ReportRequestID(c)
		return c
	}
	other := func(s State, i int) Command { return checkpoint(s, "control/reports", fmt.Sprint(i)) }
	for i := 0; i < LedgerLimit*3; i++ {
		c := report(i)
		if i%2 == 1 {
			c = other(s, i)
		}
		n, r, e := ApplyAdmitted(s, s.Index()+1, c, nil, reduce, admit)
		if e != nil || r.Code != Applied || n.ReceiptCount() > LedgerLimit {
			t.Fatal(i, c.Key, r.Code, e)
		}
		s = n
	}
}
