// SPDX-License-Identifier: Apache-2.0

package certstore

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"slices"
	"testing"
)

// servingNode is the records Raft ordered and the bodies this node holds.
type servingNode struct {
	t       *testing.T
	records []CertRecord
	bodies  map[CertID]CertBody
}

func newServingNode(t *testing.T) *servingNode {
	return &servingNode{t: t, bodies: map[CertID]CertBody{}}
}

// add makes a record created at revision and, when load is set, its body.
func (n *servingNode) add(id CertID, revision uint64, names []string, notBefore, notAfter int64, load bool) CertRecord {
	n.t.Helper()
	r := CertRecord{ID: id, Names: names, Source: SourceUpload, Creator: "admin", Request: "req", CreatedRevision: revision}
	n.records = append(n.records, r)
	if load {
		m := certificateMaterial(n.t, names, notBefore, notAfter)
		defer m.Clear()
		c, err := Seal([32]byte{1}, "admin", "r"+id.String(), notBefore+1, m, bytes.Repeat([]byte{9}, 32), testSigner)
		if err != nil {
			n.t.Fatal(err)
		}
		b, err := SignBody(id, 1, c, testSigner)
		if err != nil {
			n.t.Fatal(err)
		}
		n.bodies[id] = b
	}
	return r
}

func (n *servingNode) plan(host string, at int64) Plan {
	return Serving(n.records, host, Loader(func(id CertID) (CertBody, bool) { b, ok := n.bodies[id]; return b, ok }, trustSigner(testSigner)), at)
}

func ids(p Plan) []CertID {
	var out []CertID
	for _, pick := range p.Picks {
		out = append(out, pick.Record.ID)
	}
	return out
}

// Raft's order decides: the most recently created record serves while it can.
func TestServingTakesTheNewestRecordInRaftOrder(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"shop.example"}, 10, 1000, true)
	n.add(2, 9, []string{"shop.example"}, 10, 1000, true)
	n.add(3, 7, []string{"shop.example"}, 10, 1000, true)
	p := n.plan("shop.example", 100)
	if !slices.Equal(ids(p), []CertID{2}) || len(p.Skipped) != 0 {
		t.Fatalf("picks %v skipped %v", ids(p), p.Skipped)
	}
}

// The newest record is not fetched yet: the next in Raft order serves, and
// the plan says the newest was passed over so the caller logs it once.
func TestServingFallsBackWhileTheNewestIsNotLoaded(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"shop.example"}, 10, 1000, true)
	n.add(2, 9, []string{"shop.example"}, 10, 1000, false)
	p := n.plan("shop.example", 100)
	if !slices.Equal(ids(p), []CertID{1}) {
		t.Fatalf("picks %v", ids(p))
	}
	if len(p.Skipped) != 1 || p.Skipped[0] != (Skip{ID: 2, Reason: SkipNotLoaded}) {
		t.Fatalf("skipped %v", p.Skipped)
	}
	// Once the body arrives the plan has no fallback and the newest serves.
	n.add(0, 0, nil, 0, 0, false) // no effect: an invalid record is ignored
	m := certificateMaterial(t, []string{"shop.example"}, 10, 1000)
	defer m.Clear()
	c, _ := Seal([32]byte{1}, "admin", "r2", 11, m, bytes.Repeat([]byte{9}, 32), testSigner)
	n.bodies[2], _ = SignBody(2, 1, c, testSigner)
	p = n.plan("shop.example", 100)
	if !slices.Equal(ids(p), []CertID{2}) || len(p.Skipped) != 0 {
		t.Fatalf("after load: picks %v skipped %v", ids(p), p.Skipped)
	}
}

// The newest record is past NotAfter: the older one that is still valid
// serves, and when nothing is left the host has no certificate at all.
func TestServingFallsBackWhenTheNewestIsExpired(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"shop.example"}, 10, 1000, true)
	n.add(2, 9, []string{"shop.example"}, 10, 300, true)
	p := n.plan("shop.example", 400)
	if !slices.Equal(ids(p), []CertID{1}) || len(p.Skipped) != 1 || p.Skipped[0] != (Skip{ID: 2, Reason: SkipExpired}) {
		t.Fatalf("picks %v skipped %v", ids(p), p.Skipped)
	}
	if p = n.plan("shop.example", 2000); len(p.Picks) != 0 || len(p.Skipped) != 0 {
		t.Fatalf("nothing is valid, yet picks %v skipped %v", ids(p), p.Skipped)
	}
	if p = n.plan("shop.example", 5); len(p.Picks) != 0 {
		t.Fatal("a certificate before its NotBefore served")
	}
}

func TestServingNameMatchDisabledAndSigner(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"*.example"}, 10, 1000, true)
	n.add(2, 3, []string{"shop.example"}, 10, 1000, true)
	n.add(3, 9, []string{"other.example"}, 10, 1000, true)
	// An exact name beats a newer wildcard.
	if got := ids(n.plan("shop.example", 100)); !slices.Equal(got, []CertID{2}) {
		t.Fatalf("exact name: %v", got)
	}
	// Another host in the zone uses the wildcard; a deeper one has none.
	if got := ids(n.plan("blog.example", 100)); !slices.Equal(got, []CertID{1}) {
		t.Fatalf("wildcard: %v", got)
	}
	if got := ids(n.plan("a.b.example", 100)); len(got) != 0 {
		t.Fatalf("a wildcard served two levels: %v", got)
	}
	if got := ids(n.plan("*.shop.example", 100)); len(got) != 0 {
		t.Fatalf("a wildcard served a wildcard host of a deeper zone: %v", got)
	}
	// A disabled record never serves.
	n.records[1].DisabledAt = 1
	if got := ids(n.plan("shop.example", 100)); !slices.Equal(got, []CertID{1}) {
		t.Fatalf("disabled: %v", got)
	}
	// A body whose signer the view does not trust is not loaded for serving.
	p := Serving(n.records, "blog.example", Loader(func(id CertID) (CertBody, bool) { b, ok := n.bodies[id]; return b, ok }, trustSigner()), 100)
	if len(p.Picks) != 0 {
		t.Fatal("an untrusted signer served")
	}
}

// ECDSA and RSA records for one host serve side by side, ECDSA first; a
// newer record of one family does not hide the other's.
func TestServingOnePerFamily(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"shop.example"}, 10, 1000, true)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := materialWith(t, rsaKey, "shop.example", []string{"shop.example"}, 10, 1000)
	defer m.Clear()
	c, err := Seal([32]byte{1}, "admin", "rsa", 11, m, bytes.Repeat([]byte{9}, 32), testSigner)
	if err != nil {
		t.Fatal(err)
	}
	n.records = append(n.records, CertRecord{ID: 2, Names: []string{"shop.example"}, Source: SourceUpload, Creator: "admin", Request: "req", CreatedRevision: 9})
	n.bodies[2], _ = SignBody(2, 1, c, testSigner)
	p := n.plan("shop.example", 100)
	if !slices.Equal(ids(p), []CertID{1, 2}) || len(p.Skipped) != 0 {
		t.Fatalf("picks %v skipped %v", ids(p), p.Skipped)
	}
}

// A held body that does not verify is skipped with the reason it was refused
// for, not as "not loaded"; Until says when time alone changes the plan.
func TestServingSaysWhyABodyWasSkippedAndUntilWhen(t *testing.T) {
	n := newServingNode(t)
	n.add(1, 5, []string{"shop.example"}, 10, 1000, true)
	n.add(2, 9, []string{"shop.example"}, 10, 1000, true)
	// The record now names a host its held chain does not cover.
	n.records[1].Names = []string{"shop.example", "extra.example"}
	p := n.plan("shop.example", 100)
	if !slices.Equal(ids(p), []CertID{1}) || len(p.Skipped) != 1 || p.Skipped[0] != (Skip{ID: 2, Reason: RefuseNames}) {
		t.Fatalf("picks %v skipped %v", ids(p), p.Skipped)
	}
	if p.Until != 1000 {
		t.Fatalf("until %d, want the pick's NotAfter", p.Until)
	}
	// A body before its NotBefore serves nothing yet and the plan changes then.
	only := Serving(n.records[:1], "shop.example", Loader(func(id CertID) (CertBody, bool) { b, ok := n.bodies[id]; return b, ok }, trustSigner(testSigner)), 5)
	if len(only.Picks) != 0 || only.Until != 10 {
		t.Fatalf("a body before its NotBefore: picks %d until %d", len(only.Picks), only.Until)
	}
}
