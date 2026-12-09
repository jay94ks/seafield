// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Nft reads a table the test adds with nft(8) and finds its mark rule with
// Grep; the mark appears in hex as the kernel holds it.
func TestNftFindsAMarkRule(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	run := func(args ...string) error { return exec.Command("nft", args...).Run() }
	if err := run("add", "table", "inet", "sfcdiagt"); err != nil {
		t.Skip("nft:", err)
	}
	defer run("delete", "table", "inet", "sfcdiagt")
	if err := run("add", "chain", "inet", "sfcdiagt", "c", "{ type filter hook output priority 0; policy accept; }"); err != nil {
		t.Fatal(err)
	}
	if err := run("add", "rule", "inet", "sfcdiagt", "c", "meta", "mark", "0x5fc0e9e5", "counter", "accept"); err != nil {
		t.Fatal(err)
	}
	tables, err := Nft("sfcdiagt", "")
	if err != nil || len(tables) != 1 || len(tables[0].Chains) != 1 || len(tables[0].Chains[0].Rules) != 1 {
		t.Fatalf("tables = %+v, %v", tables, err)
	}
	c := tables[0].Chains[0]
	text := strings.Join(c.Rules[0].Exprs, "; ")
	if tables[0].Family != "inet" || c.Policy != "accept" || !strings.Contains(text, "verdict accept") || !strings.Contains(text, "counter") {
		t.Fatalf("chain = %+v (%s)", c, text)
	}
	if c.Hook != "output" || !strings.Contains(text, "meta mark") {
		t.Fatalf("chain = %+v (%s)", c, text)
	}
	// The mark is written as nft(8) writes it; the kernel holds its bytes
	// in host order, which Grep also tries.
	hit, err := Nft("", "0x5fc0e9e5")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tb := range hit {
		found = found || tb.Name == "sfcdiagt"
	}
	if !found {
		t.Fatalf("grep missed the mark rule: %s", text)
	}
	if none, err := Nft("sfcdiagt", "no-such-text"); err != nil || len(none) != 0 {
		t.Fatalf("grep kept %+v", none)
	}
}
