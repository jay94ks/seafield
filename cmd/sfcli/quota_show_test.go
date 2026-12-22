// SPDX-License-Identifier: Apache-2.0

package main

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func quotaRowText(r cli.Rows) string {
	var b strings.Builder
	for _, row := range r.Rows {
		b.WriteString(strings.Join(row, " | "))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestQuotaShowSaysTheBudgetOrThatTheNodeHasNotReportedYet(t *testing.T) {
	const gib = 1 << 30
	got := quotaRowText(nodeLimitRows(tenancy.NodeLimit{Default: true}, &control.NodeMemoryView{Reported: true, RAM: 8 * gib, Swap: 4 * gib, Reserve: gib, RAMBudget: 7 * gib, SwapBudget: 2 * gib, Reserved: 3 * gib, SwapReserved: gib, ReserveSet: true}))
	for _, want := range []string{"system reserve", "(set by an administrator)", "workload RAM budget", "(derived)", "reserved RAM", "reserved swap"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q is missing from:\n%s", want, got)
		}
	}
	if strings.Contains(got, "all (RAM and swap)") {
		t.Fatalf("the old claim is back:\n%s", got)
	}
	for _, m := range []*control.NodeMemoryView{nil, {}} {
		if got := quotaRowText(nodeLimitRows(tenancy.NodeLimit{Default: true}, m)); !strings.Contains(got, "not reported yet") {
			t.Fatalf("an unreported node says:\n%s", got)
		}
	}
}
