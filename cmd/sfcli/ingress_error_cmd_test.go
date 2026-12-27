// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestIngressErrorCommands(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "ingress", "domain", "add", "example.com")
	f.run(0, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "cluster-app/web")
	page := filepath.Join(t.TempDir(), "page.html")
	if err := os.WriteFile(page, []byte("closed for maintenance"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() (rules []tree.ErrorRule, slots map[string]tree.Slot) {
		var view struct {
			Points map[string]tree.Point
			Slots  map[string]tree.Slot
		}
		f.json(&view, "ingress", "tree", "--cluster")
		return view.Points[tree.PointID(tree.PointHost, tree.Address{Host: "web.example.com"})].Errors, view.Slots
	}
	// Exactly one of --static and --to, and a match.
	f.run(2, "ingress", "error", "set", "web.example.com", "--cluster", "--match", "5xx")
	f.run(2, "ingress", "error", "set", "web.example.com", "--cluster", "--static", "503")
	f.run(0, "ingress", "error", "set", "web.example.com", "--cluster", "--match", "disabled,5xx", "--static", "503", "--body-file", page, "--content-type", "text/html")
	rules, slots := read()
	if len(rules) != 1 || slots[rules[0].To].Static == nil || slots[rules[0].To].Static.Status != 503 || string(slots[rules[0].To].Static.Body) != "closed for maintenance" || !slots[rules[0].To].Internal {
		t.Fatalf("static page: %+v %+v", rules, slots)
	}
	// Set again: the rule and its page are replaced, not added to.
	f.run(0, "ingress", "error", "set", "web.example.com", "--cluster", "--match", "disabled", "--to", "cluster-app/notice")
	rules, slots = read()
	if len(rules) != 1 || len(slots[rules[0].To].Entries) != 1 || slots[rules[0].To].Entries[0].Target.Name != "notice" || len(slots) != 2 {
		t.Fatalf("replaced: %+v %+v", rules, slots)
	}
	// @seafield needs no page: the slot goes with the change.
	f.run(0, "ingress", "error", "set", "web.example.com", "--cluster", "--match", "no-target", "--to", "@seafield")
	rules, slots = read()
	if len(rules) != 1 || rules[0].To != tree.ErrorTargetSeafield || len(slots) != 1 {
		t.Fatalf("seafield: %+v %+v", rules, slots)
	}
	f.run(0, "ingress", "error", "set", "web.example.com/api", "--cluster", "--match", "5xx", "--static", "502")
	out := f.run(0, "ingress", "error", "list", "--cluster", "web.example.com")
	for _, want := range []string{"no-target", "@seafield", "/api", "static 502"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list misses %q:\n%s", want, out)
		}
	}
	f.run(0, "ingress", "error", "clear", "web.example.com", "--cluster")
	f.run(0, "ingress", "error", "clear", "web.example.com/api", "--cluster")
	if rules, slots = read(); len(rules) != 0 || len(slots) != 1 {
		t.Fatalf("cleared: %+v %+v", rules, slots)
	}
	f.run(1, "ingress", "error", "clear", "web.example.com", "--cluster")
	f.run(0, "ingress", "error", "stopped", "web.example.com", "--cluster", "--voted", "503")
	f.run(0, "ingress", "error", "stopped", "web.example.com", "--cluster")
	f.run(0, "ingress", "error", "minimal", "web.example.com", "--cluster")
	f.run(0, "ingress", "error", "minimal", "web.example.com", "--cluster", "--off")
	f.run(2, "ingress", "error", "minimal", "web.example.com/api", "--cluster")
}
