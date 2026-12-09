// SPDX-License-Identifier: Apache-2.0

package nodeid

import "testing"

func TestIDTextRoundTrip(t *testing.T) {
	for _, v := range []ID{1, 1 << 53, 1<<53 + 1, ^ID(0)} {
		got, ok := Parse(v.String())
		if !ok || got != v || len(v.String()) != 16 {
			t.Fatal(v, got, ok)
		}
	}
	for _, s := range []string{"", "0000000000000000", "00000000000000001", "000000000000000G", "000000000000000A", "jay1"} {
		if _, ok := Parse(s); ok || Text(s) {
			t.Fatal("parsed", s)
		}
	}
}

func TestDeriveIsStablePerJoin(t *testing.T) {
	var c, d [32]byte
	d[0] = 1
	if Derive(c, "join-a") != Derive(c, "join-a") || Derive(c, "join-a") == Derive(c, "join-b") || Derive(c, "join-a") == Derive(d, "join-a") || Derive(c, "genesis") == 0 {
		t.Fatal("derive")
	}
}

func TestLabelNamesKnownIDs(t *testing.T) {
	id := ID(0xa1b2c3d4e5f60718).String()
	Remember(5, func() map[string]string { return map[string]string{id: "jay1"} })
	if got := Label(id); got != "jay1(a1b2c3d4)" {
		t.Fatal(got)
	}
	if Label("jay1") != "jay1" || Label(ID(7).String()) != ID(7).String() {
		t.Fatal("unknown or name-shaped references change")
	}
	Remember(5, func() map[string]string { t.Fatal("same revision read again"); return nil })
}
