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
	"github.com/jay94ks/seafield/internal/tenancy"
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
	relay := transitRulesOf(book, dir, "node-c", tenancy.Networks{})
	if !relay.Relay(a, b) || !relay.Relay(b, a) || relay.Relay(a, c) || relay.Relay(a, x) || relay.Relay(x, a) {
		t.Fatal("the relay forwards a pair its permit does not name")
	}
	// As an end (node-a): origin b through relay c, nothing else.
	end := transitRulesOf(book, dir, "node-a", tenancy.Networks{})
	if !end.Accept(b, c) || end.Accept(b, x) || end.Accept(c, b) || end.Accept(x, c) {
		t.Fatal("an end accepts a relay or origin the permit does not name")
	}
	// A node outside the permit accepts nothing through the relay.
	if transitRulesOf(book, dir, "node-z", tenancy.Networks{}).Accept(b, c) {
		t.Fatal("a node the permit does not name accepts a relay")
	}
	// The relay's own permit is its limit; a node with no permit carries nothing.
	if l := relay.Limits(); l.Rate != 5000 || l.Flows != 12 {
		t.Fatalf("limits %+v", l)
	}
	if l := transitRulesOf(book, dir, "node-a", tenancy.Networks{}).Limits(); l != (sfcp.TransitLimits{}) {
		t.Fatalf("a node without a permit has limits %+v", l)
	}
	// The relay sees only ciphertext: it relays a pair whose permit names
	// Control or any network. What the session may carry is for the ends.
	netOnly := control.TransitPermits{Schema: 1, Revision: 1, Permits: []control.TransitPermit{{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 5000, Networks: []string{"t/n"}}}}
	if !transitRulesOf(netOnly, dir, "node-c", tenancy.Networks{}).Relay(a, b) {
		t.Fatal("a permit for user packets does not relay the pair")
	}
	nothing := control.TransitPermits{Schema: 1, Revision: 1, Permits: []control.TransitPermit{{Relay: "node-c", Members: []string{"node-a", "node-b"}, Rate: 5000}}}
	if transitRulesOf(nothing, dir, "node-c", tenancy.Networks{}).Relay(a, b) {
		t.Fatal("a permit that carries nothing relays")
	}
	// A removed member stops counting without any change of the book.
	gone := transitDirectory("node-a", "node-c")
	if transitRulesOf(book, gone, "node-c", tenancy.Networks{}).Relay(a, b) || transitRulesOf(book, gone, "node-a", tenancy.Networks{}).Accept(b, c) {
		t.Fatal("a removed member still counts")
	}
}

// The ends judge every frame of a transit session: a permit for control
// traffic alone carries no user packets, one for user packets alone carries
// no other purpose (streams, replies and datagrams all go through the same
// judgement), and a Packet frame needs its own network in the permit.
func TestTransitEndsJudgeEveryFrameByClassAndNetwork(t *testing.T) {
	c, _ := transitKey(3)
	b, _ := transitKey(2)
	dir := transitDirectory("node-a", "node-b", "node-c")
	tag := [16]byte{7}
	other := [16]byte{8}
	members := []string{"node-a", "node-b"}
	rules := func(p control.TransitPermit) transitRules {
		r := transitRulesOf(control.TransitPermits{Schema: 1, Revision: 1, Permits: []control.TransitPermit{p}}, dir, "node-a", tenancy.Networks{})
		r.tags = map[[16]byte]string{tag: "t/n", other: "t/other"}
		return r
	}
	frame := func(p sfcp.Purpose) sfcp.TransitFrame { return sfcp.TransitFrame{Purpose: p} }
	packet := func(n [16]byte) sfcp.TransitFrame { return sfcp.TransitFrame{Purpose: sfcp.Packet, Network: &n} }

	control1 := rules(control.TransitPermit{Relay: "node-c", Members: members, Rate: 1, Control: true})
	for _, p := range []sfcp.Purpose{sfcp.Raft, sfcp.Management, sfcp.Observation, sfcp.Snapshot, sfcp.VolumeFS} {
		if control1.Carry(c, b, frame(p)) != sfcp.TransitUsable {
			t.Fatalf("a control permit refuses purpose %d", p)
		}
	}
	if control1.Carry(c, b, packet(tag)) == sfcp.TransitUsable {
		t.Fatal("a permit without networks carries user packets")
	}
	user := rules(control.TransitPermit{Relay: "node-c", Members: members, Rate: 1, Networks: []string{"t/n"}})
	if user.Carry(c, b, packet(tag)) != sfcp.TransitUsable {
		t.Fatal("a permit refuses the network it names")
	}
	if user.Carry(c, b, packet(other)) == sfcp.TransitUsable || user.Carry(c, b, packet([16]byte{9})) == sfcp.TransitUsable {
		t.Fatal("a permit carries a network it does not name, or an unknown tag")
	}
	for p := sfcp.Purpose(1); p <= sfcp.VolumeFS; p++ {
		if user.Carry(c, b, frame(p)) == sfcp.TransitUsable && p != sfcp.Packet {
			t.Fatalf("a user-packet permit carries purpose %d", p)
		}
	}
	// A network taken off the permit stops with the next frame.
	off := rules(control.TransitPermit{Relay: "node-c", Members: members, Rate: 1, Networks: []string{"t/other"}})
	if off.Carry(c, b, packet(tag)) == sfcp.TransitUsable {
		t.Fatal("a network no longer in the permit is still carried")
	}
	// A peer outside the permit's members, or no permit at all, carries nothing.
	if user.Carry(c, sfcp.Identity{9}, packet(tag)) == sfcp.TransitUsable {
		t.Fatal("a stranger is carried")
	}
}
