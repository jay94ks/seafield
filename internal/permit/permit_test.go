// SPDX-License-Identifier: Apache-2.0

package permit

import (
	"strings"
	"testing"
	"time"
)

// A holder is judged by the committed key under its node id, per scope, and
// each refusal says which condition failed without printing a key.
func TestHoldersCheck(t *testing.T) {
	type key [2]byte
	h := Holders[key]{}
	h.Add("shop\x00web", "vps-1", key{1})
	h.Add("shop\x00web", "vps-2", key{2})
	h.Add("lab\x00db", "vps-1", key{1})
	for _, c := range []struct {
		name        string
		kind        Kind
		scope, node string
		key         key
		want        string
	}{
		{"placed", BackendStream, "shop\x00web", "vps-1", key{1}, ""},
		{"placed elsewhere in the scope", BackendStream, "shop\x00web", "vps-2", key{2}, ""},
		{"another scope of the same node", BackendStream, "lab\x00db", "vps-1", key{1}, ""},
		{"unknown scope", BackendStream, "lab\x00web", "vps-1", key{1}, "not placed for the app lab"},
		{"unknown node", BackendStream, "shop\x00web", "jay3", key{1}, "not placed for the app shop"},
		{"another node's key", BackendStream, "shop\x00web", "vps-1", key{2}, "not the node's committed key"},
		{"relay names the network", Relay, "net-a", "vps-1", key{1}, "not placed for the network net-a"},
		{"vpn names the virtual network", VPNForward, "vn", "vps-1", key{1}, "not placed for the virtual network vn"},
	} {
		got := h.Check(c.kind, c.scope, c.node, c.key)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if strings.Contains(got, "[1 0]") || strings.Contains(got, "[2 0]") {
			t.Errorf("%s: the reason shows a key: %q", c.name, got)
		}
	}
	// A kind does not widen another: the same table judged as another kind
	// still needs the holder in that table; an empty table grants nothing.
	if Holders[key](nil).Check(Relay, "net-a", "vps-1", key{1}) == "" {
		t.Fatal("an empty table granted a permit")
	}
}

func TestFreshJudgesAge(t *testing.T) {
	at := time.Unix(1000, 0)
	if why := Fresh(at, at.Add(30*time.Second), 30*time.Second); why != "" {
		t.Fatal("a table exactly at its age limit is stale:", why)
	}
	if why := Fresh(at, at.Add(31*time.Second), 30*time.Second); !strings.Contains(why, "older than 30s") {
		t.Fatal("a stale table granted:", why)
	}
	// A clock that stepped back keeps the table in force (age is negative).
	if why := Fresh(at, at.Add(-time.Minute), 30*time.Second); why != "" {
		t.Fatal(why)
	}
}
