// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Both actions reach the node and say what it answered: a node that holds
// nothing down shows no rows, and what a check did goes to the diagnostic
// stream, never into the table.
func TestIngressHealthListAndCheckAskEachNode(t *testing.T) {
	n := newCLINode(t, "lab", "shop")
	t.Setenv("SFC_NONINTERACTIVE", "1")
	for _, action := range []string{"list", "check"} {
		var out, diag bytes.Buffer
		if code := run([]string{"-o", "json", "ingress", "health", action}, &out, &diag); code != 0 {
			t.Fatalf("%s: exit %d\n%s\n%s", action, code, out.String(), diag.String())
		}
		var got ingressHealthOutput
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Nodes) == 0 || len(got.Down) != 0 {
			t.Fatalf("%s: %v %s", action, err, out.String())
		}
		for _, node := range got.Nodes {
			if node.Down != 0 || node.Checked != 0 && action == "list" {
				t.Fatalf("%s: %+v", action, node)
			}
		}
		var table, tableDiag bytes.Buffer
		if code := run([]string{"ingress", "health", action}, &table, &tableDiag); code != 0 || strings.Contains(table.String(), "rescheduled") {
			t.Fatalf("%s table: exit %d\n%s\n%s", action, code, table.String(), tableDiag.String())
		}
		if action == "check" && !strings.Contains(tableDiag.String(), "rescheduled for an immediate check") && !strings.Contains(tableDiag.String(), "runs no ingress") {
			t.Fatal("the check says nothing about what it did:", tableDiag.String())
		}
	}
	n.run(2, "ingress", "health", "list", "extra")
	n.run(2, "ingress", "health", "check", "--node", "a b")
}

// When the backend is looked at again is written the way the ingress holds it.
func TestIngressHealthRecheckText(t *testing.T) {
	at := int64(1766635200000)
	for _, tc := range []struct {
		row  ingressHealthRow
		want string
	}{
		{ingressHealthRow{RecheckAt: at}, "2025-12-25T04:00:00Z"},
		{ingressHealthRow{LateAt: at}, "on the next request, else 2025-12-25T04:00:00Z"},
		{ingressHealthRow{}, "on the next request"},
	} {
		if got := healthRecheck(tc.row); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.row, got, tc.want)
		}
	}
	if healthTime(0) != "-" {
		t.Error("an unset time is not -")
	}
}

// One node that gave an error fails the command, after the others were
// printed; a node that runs no ingress is no error.
func TestIngressHealthFailsWhenAnAskedNodeDoesNotAnswer(t *testing.T) {
	for _, c := range []struct {
		failed, asked int
		want          string
	}{{0, 3, ""}, {1, 3, "1 of 3 nodes did not answer"}, {3, 3, "no node answered"}} {
		err := healthAnswered(c.failed, c.asked)
		if c.want == "" && err != nil || c.want != "" && (err == nil || err.Error() != c.want) {
			t.Fatalf("%+v: %v", c, err)
		}
	}
}
