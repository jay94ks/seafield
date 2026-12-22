// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/sfcp"
)

func transitKey(n byte) (sfcp.Identity, string) {
	var k sfcp.Identity
	copy(k[:], bytes.Repeat([]byte{n}, 32))
	return k, hex.EncodeToString(k[:])
}

func transitDirectory(nodes ...string) membership.Directory {
	var d membership.Directory
	for i, n := range nodes {
		_, hexKey := transitKey(byte(i + 1))
		d.Entries = append(d.Entries, membership.Entry{Peer: config.Peer{ID: n, Key: hexKey}, Phase: membership.Active})
	}
	return d
}

// The permit book is the policy: the relay forwards only the pairs its entry
// names, an end accepts only a relay whose entry names both it and the
// origin, a node that is not a current member counts for nothing, and a book
// with no permit gives the transport no policy at all.
func TestTransitRulesFollowTheCommittedPermitBook(t *testing.T) {
	a, _ := transitKey(1)
	b, _ := transitKey(2)
	c, _ := transitKey(3)
	x, _ := transitKey(9) // not a member
	book := control.TransitPermits{Schema: 1, Revision: 1, Permits: []control.TransitPermit{{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 5000, Flows: 12, Control: true}}}
	dir := transitDirectory("node-a", "node-b", "node-c")

	// As the relay (node-c): a <-> b only.
	relay := transitRulesOf(book, dir, "node-c")
	if !relay.Relay(a, b) || !relay.Relay(b, a) || relay.Relay(a, c) || relay.Relay(a, x) || relay.Relay(x, a) {
		t.Fatal("the relay forwards a pair its permit does not name")
	}
	// As an end (node-a): origin b through relay c, nothing else.
	end := transitRulesOf(book, dir, "node-a")
	if !end.Accept(b, c) || end.Accept(b, x) || end.Accept(c, b) || end.Accept(x, c) {
		t.Fatal("an end accepts a relay or origin the permit does not name")
	}
	// A node outside the permit accepts nothing through the relay.
	if transitRulesOf(book, dir, "node-z").Accept(b, c) {
		t.Fatal("a node the permit does not name accepts a relay")
	}
	// The relay's own permit is its limit; a node with no permit carries nothing.
	if l := relay.Limits(); l.Rate != 5000 || l.Flows != 12 {
		t.Fatalf("limits %+v", l)
	}
	if l := transitRulesOf(book, dir, "node-a").Limits(); l != (sfcp.TransitLimits{}) {
		t.Fatalf("a node without a permit has limits %+v", l)
	}
	// A permit for user packets only carries no control traffic.
	netOnly := control.TransitPermits{Schema: 1, Revision: 1, Permits: []control.TransitPermit{{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 5000, Networks: []string{"t/n"}}}}
	if transitRulesOf(netOnly, dir, "node-c").Relay(a, b) {
		t.Fatal("a permit without Control relays sessions")
	}
	// A removed member stops counting without any change of the book.
	gone := transitDirectory("node-a", "node-c")
	if transitRulesOf(book, gone, "node-c").Relay(a, b) || transitRulesOf(book, gone, "node-a").Accept(b, c) {
		t.Fatal("a removed member still counts")
	}
}
