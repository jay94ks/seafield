// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// A ledger full of refused receipts blocks its actor for good without
// buildinfo.AppInputsCarryV1; with it the oldest refused receipt makes room,
// an Applied receipt is never dropped, and a re-sent refused request is
// judged again under the current state without applying twice.
func TestFullLedgerOfRefusedReceiptsDropsTheOldestRefusedOnes(t *testing.T) {
	for _, feature := range []bool{false, true} {
		t.Run(fmt.Sprint(feature), func(t *testing.T) {
			s, _, admit := reportFixture()
			reduce := func(_ State, c Command) (map[string][]byte, Code) {
				if strings.HasPrefix(c.Value, "denied") {
					return nil, Forbidden
				}
				return map[string][]byte{c.Key: []byte(c.Value)}, Applied
			}
			var applied Command
			first := checkpoint(s, "control/reports", "kept")
			if feature {
				first.Features, _ = buildinfo.NewFeatures(buildinfo.AppInputsCarryV1)
				first.RequestID = ReportRequestID(first)
			}
			s, r, e := ApplyAdmitted(s, s.Index()+1, first, nil, reduce, admit)
			if e != nil || r.Code != Applied {
				t.Fatal(r, e)
			}
			applied = first
			var oldest Command
			for i := 1; i < LedgerLimit; i++ {
				c := checkpoint(s, "control/reports", fmt.Sprint("denied", i))
				if i == 1 {
					oldest = c
				}
				s, r, e = ApplyAdmitted(s, s.Index()+1, c, nil, reduce, admit)
				if e != nil || r.Code != Forbidden {
					t.Fatal(i, r, e)
				}
			}
			if s.ReceiptCount() != LedgerLimit {
				t.Fatal("ledger is not full", s.ReceiptCount())
			}
			c := checkpoint(s, "control/reports", "denied-next")
			n, r, e := ApplyAdmitted(s, s.Index()+1, c, nil, reduce, admit)
			if e != nil {
				t.Fatal(e)
			}
			if !feature {
				if r.Code != LedgerFull {
					t.Fatal("without the feature a full ledger refuses the report", r)
				}
				return
			}
			if r.Code != Forbidden || n.ReceiptCount() != LedgerLimit {
				t.Fatal("the refused report is judged and a refused receipt made room", r, n.ReceiptCount())
			}
			if _, ok := n.LookupResult(oldest); ok {
				t.Fatal("the oldest refused receipt stayed")
			}
			if got, ok := n.LookupResult(applied); !ok || got.Code != Applied {
				t.Fatal("an Applied receipt was dropped")
			}
			// The evicted request, sent again, is judged again and changes nothing.
			before := n.Object("control/reports")
			m, r, e := ApplyAdmitted(n, n.Index()+1, oldest, nil, reduce, admit)
			if e != nil || r.Code != Forbidden || m.Object("control/reports") != before || m.ReceiptCount() > LedgerLimit {
				t.Fatal("an evicted refused request applied or overflowed", r, e)
			}
		})
	}
}
