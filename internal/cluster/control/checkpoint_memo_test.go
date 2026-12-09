// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A remembered book read is keyed by the book's mark and trust inputs,
// hands out owned bytes, and follows a changed book.
func TestReadCheckpointMemo(t *testing.T) {
	p := Policy{Cluster: [32]byte{81}, TrustRoot: [32]byte{83}}
	empty, _ := state.New("admin")
	seed := func(base state.State, index uint64, raw []byte) state.State {
		writes, code := writeCheckpoint(base, MembersKey, p.Cluster, p.TrustRoot, index, raw)
		if code != state.Applied {
			t.Fatal("write", code)
		}
		c := state.Command{Kind: state.Module, Actor: "admin", Epoch: 1, RequestID: fmt.Sprintf("members%d", index), Key: MembersKey, Value: "fixed-test-checkpoint"}
		s, result, err := state.ApplyReduced(base, index, c, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil || result.Code != state.Applied {
			t.Fatal("apply", result, err)
		}
		return s
	}
	record := func(c byte) string { return `{"V":"` + strings.Repeat(string(c), blobPartSize) + `"}` }
	first := []byte(`{"Rows":[` + record('a') + "," + record('b') + `],"Revision":1}`)
	s1 := seed(empty, 1, first)
	got, _, err := readCheckpoint(s1, MembersKey, p.Cluster, p.TrustRoot)
	if err != nil || !bytes.Equal(got, first) {
		t.Fatal("first read", err)
	}
	got[0] = 'X' // the caller owns what it received
	again, _, err := readCheckpoint(s1, MembersKey, p.Cluster, p.TrustRoot)
	if err != nil || !bytes.Equal(again, first) {
		t.Fatal("remembered read changed by a caller", err)
	}
	foreign := p
	foreign.TrustRoot = [32]byte{99}
	if _, _, err := readCheckpoint(s1, MembersKey, foreign.Cluster, foreign.TrustRoot); err == nil {
		t.Fatal("other trust root accepted from the memo")
	}
	second := []byte(`{"Rows":[` + record('a') + `],"Revision":1}`)
	s2 := seed(empty, 1, second)
	if s2.ObjectsID() == s1.ObjectsID() {
		t.Fatal("changed tree kept its identity")
	}
	if got, revision, err := readCheckpoint(s2, MembersKey, p.Cluster, p.TrustRoot); err != nil || revision != 1 || !bytes.Equal(got, second) {
		t.Fatal("changed tree read the old book", revision, err)
	}
	if got, _, err := readCheckpoint(s1, MembersKey, p.Cluster, p.TrustRoot); err != nil || !bytes.Equal(got, first) {
		t.Fatal("older tree lost its own book", err)
	}
}

// A write outside a book keeps the book's mark, so the remembered read and
// stored refs still serve it; a write to the book changes both.
func TestBookMemosFollowTheBookOnly(t *testing.T) {
	p := Policy{Cluster: [32]byte{81}, TrustRoot: [32]byte{83}}
	empty, _ := state.New("admin")
	apply := func(base state.State, index uint64, id, key string, writes map[string][]byte) state.State {
		c := state.Command{Kind: state.Module, Actor: "admin", Epoch: 1, RequestID: id, Key: key, Value: "fixed-test-checkpoint", Expected: base.Object(key).Revision}
		s, result, err := state.ApplyReduced(base, index, c, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil || result.Code != state.Applied {
			t.Fatal("apply", result, err)
		}
		return s
	}
	book := func(base state.State, index uint64, raw []byte) state.State {
		writes, code := writeCheckpoint(base, MembersKey, p.Cluster, p.TrustRoot, index, raw)
		if code != state.Applied {
			t.Fatal("write", code)
		}
		return apply(base, index, fmt.Sprintf("book%d", index), MembersKey, writes)
	}
	record := func(c byte) string { return `{"V":"` + strings.Repeat(string(c), blobPartSize) + `"}` }
	first := []byte(`{"Rows":[` + record('a') + "," + record('b') + `],"Revision":1}`)
	// control/other exists first: a new key there would split a shared tree
	// path, which may change the book's mark too (a miss, never a wrong hit).
	before := apply(empty, 1, "other0", "control/other", map[string][]byte{"control/other": []byte("w")})
	s1 := book(before, 2, first)
	refs1, err := storedRefs(s1, MembersKey)
	if err != nil || len(refs1) == 0 {
		t.Fatal("refs", err)
	}
	if _, revision, err := readCheckpoint(s1, MembersKey, p.Cluster, p.TrustRoot); err != nil || revision != 2 {
		t.Fatal(err)
	}
	// Another key, and one that shares the book key as a plain string
	// prefix, change the tree but not the book.
	other := apply(s1, 3, "other", "control/other", map[string][]byte{"control/other": []byte("x")})
	s2 := apply(other, 4, "sibling", MembersKey+"-sibling", map[string][]byte{MembersKey + "-sibling": []byte("y")})
	// A key elsewhere keeps the book's mark (a hit). A key that shares the
	// book key as a string prefix may change it (only a miss).
	if other.ObjectsID() == s1.ObjectsID() || other.ObjectsMark(MembersKey) != s1.ObjectsMark(MembersKey) {
		t.Fatal("outside write: tree kept its identity or the book lost its mark")
	}
	if got, revision, err := readCheckpoint(s2, MembersKey, p.Cluster, p.TrustRoot); err != nil || revision != 2 || !bytes.Equal(got, first) {
		t.Fatal("book read after an outside write", revision, err)
	}
	if refs, err := storedRefs(s2, MembersKey); err != nil || !maps.Equal(refs, refs1) {
		t.Fatal("refs after an outside write", err)
	}
	if s2.ObjectsMark("control/other") == s1.ObjectsMark("control/other") {
		t.Fatal("written prefix kept its mark")
	}
	// The remembered refs are the caller's own.
	refs1["@poison"] = true
	if refs, _ := storedRefs(s2, MembersKey); refs["@poison"] {
		t.Fatal("a caller changed the remembered refs")
	}
	second := []byte(`{"Rows":[` + record('a') + "," + record('c') + `],"Revision":5}`)
	s3 := book(s2, 5, second)
	if s3.ObjectsMark(MembersKey) == s2.ObjectsMark(MembersKey) {
		t.Fatal("rewritten book kept its mark")
	}
	if got, revision, err := readCheckpoint(s3, MembersKey, p.Cluster, p.TrustRoot); err != nil || revision != 5 || !bytes.Equal(got, second) {
		t.Fatal("rewritten book read", revision, err)
	}
	want, err := storedRefsUncached(s3, MembersKey)
	if got, err2 := storedRefs(s3, MembersKey); err != nil || err2 != nil || !maps.Equal(got, want) {
		t.Fatal("rewritten book refs", err, err2)
	}
	if got, _, err := readCheckpoint(s2, MembersKey, p.Cluster, p.TrustRoot); err != nil || !bytes.Equal(got, first) {
		t.Fatal("older tree lost its own book", err)
	}
}
