// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

// Every book that is not carried is named with its count, a dropped one says
// why, and the per-node files are listed; a book nobody classified is
// reported, so the export refuses instead of losing it.
func TestBooksNameWhatIsNotCarriedAndRefuseWhatIsNotClassified(t *testing.T) {
	notes, unclassified := bookLines(map[string]int{"control/transit-permits": 2, "control/features-used": 1, "control/members": 3, "control/access": 9, "control/brand-new-book": 1})
	joined := strings.Join(notes, "\n")
	for _, want := range []string{
		"not carried: control/transit-permits, 2 stored object(s)",
		"dropped by design: control/features-used, 1 stored object(s): feature flags: the new cluster starts with its own baseline",
		"per node, not carried: node.yaml",
		"not carried from control/access: the exportable setting",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes lack %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "control/access, 9") || strings.Contains(joined, "control/access: 9") {
		t.Errorf("a partly carried book prints its whole count as not carried:\n%s", joined)
	}
	if strings.Contains(joined, "control/members") {
		t.Errorf("a carried book is listed as not carried:\n%s", joined)
	}
	if len(unclassified) != 1 || !strings.Contains(unclassified[0], "control/brand-new-book") {
		t.Fatalf("unclassified = %v", unclassified)
	}
}

type booksSrc struct {
	*fakeSrc
	notes, unclassified []string
}

func (b booksSrc) Books() ([]string, []string) { return b.notes, b.unclassified }

// An unclassified book refuses the export, check or not, and writes nothing;
// the notes of the books come with the report.
func TestRunRefusesAnUnclassifiedBookAndReportsTheNotes(t *testing.T) {
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer priv.Destroy()
	out := filepath.Join(t.TempDir(), "bundle")
	src := booksSrc{fixture(), []string{"not carried: control/egress, 1 stored object(s): x"}, []string{"control/new: 1 stored object(s) and no disposition"}}
	rep, err := Run(context.Background(), src, fakeSeal{rev: 5}, Options{BundleID: "b", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(src.fakeSrc)})
	if err == nil || len(rep.Problems) != 1 || rep.Written {
		t.Fatalf("rep %+v err %v", rep, err)
	}
	if _, statErr := os.Stat(out); statErr == nil {
		t.Fatal("a bundle was written")
	}
	src.unclassified = nil
	rep, err = Run(context.Background(), src, fakeSeal{rev: 5}, Options{BundleID: "b", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(src.fakeSrc)})
	if err != nil || !rep.Written || len(rep.Notes) == 0 || !strings.Contains(strings.Join(rep.Notes, "\n"), "control/egress") {
		t.Fatalf("rep %+v err %v", rep, err)
	}
}
