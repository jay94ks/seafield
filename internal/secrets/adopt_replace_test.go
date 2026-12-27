// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"errors"
	"slices"
	"testing"
)

// adoptedFixture adopts an external-reference secret and a group under the
// fixture's common group, the way the first import leaves them.
func adoptedFixture(t *testing.T) fixture {
	t.Helper()
	f := writable(t)
	var err error
	g := Object{ID: "shop", Parent: "common", Kind: Group, ACL: ACL{Users: []string{"alice"}}}
	if f.t, err = f.t.Adopt(f.c, "alice", g, Adoption{ExportDigest: adoptDigest(1), OldID: "/shop", OldRevision: 3, Order: []string{"x", "y"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"x", "y"} {
		o := Object{ID: id, Parent: "shop", Kind: Secret, Reference: Reference{Profile: "vault", Object: "system/" + id, Revision: 4, Keys: []string{"KEY"}}}
		if f.t, err = f.t.Adopt(f.c, "alice", o, Adoption{ExportDigest: adoptDigest(2), OldID: "/" + id, OldRevision: 3}); err != nil {
			t.Fatal(id, err)
		}
	}
	return f
}

// A group whose access list is as the adoption left it takes the later export's
// list and order; one somebody changed here is refused, and the same item twice
// changes nothing.
func TestReplaceAdoptedGroupOnlyWhileUnchangedHere(t *testing.T) {
	f := adoptedFixture(t)
	later := Object{ID: "shop", Parent: "common", Kind: Group, ACL: ACL{Users: []string{"alice", "bob"}}}
	a := Adoption{ExportDigest: adoptDigest(3), OldID: "/shop", OldRevision: 5, Order: []string{"y", "x"}}
	got, err := f.t.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(1))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := got.Object("shop")
	if !slices.Equal(o.ACL.Users, []string{"alice", "bob"}) || !slices.Equal(o.Entries, []string{"y", "x"}) || o.Adopted.ExportDigest != adoptDigest(3) || !slices.Equal(o.Adopted.ACL.Users, []string{"alice", "bob"}) {
		t.Fatalf("a replaced group: %+v", o)
	}
	if _, err = got.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(1)); !errors.Is(err, ErrAdoptAlready) {
		t.Fatal("the same item again:", err)
	}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", later, Adoption{ExportDigest: adoptDigest(3), OldID: "/shop", OldRevision: 1}, adoptDigest(1)); !errors.Is(err, ErrAdoptOlder) {
		t.Fatal("an older export:", err)
	}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(9)); !errors.Is(err, ErrAdoptNotReplaced) {
		t.Fatal("another item than the adopted one:", err)
	}
	// Somebody widened the access list here: it is no longer as the adoption left it.
	changed, _ := f.t.Object("shop")
	changed = ownObject(changed)
	changed.ACL.Users = []string{"alice", "carol"}
	n, _ := f.t.clone()
	n.objects["shop"] = changed
	if _, err = n.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(1)); !errors.Is(err, ErrAdoptChangedHere) {
		t.Fatal("a group changed here:", err)
	}
	if _, err = n.RemoveAdopted(f.c, "alice", "shop", adoptDigest(1), 5, mustApprovals(t, f)); !errors.Is(err, ErrAdoptChangedHere) {
		t.Fatal("a group changed here, removed:", err)
	}
}

// An external reference secret takes its new reference without a value write;
// the revision it was adopted at is what "as the adoption left it" means.
func TestReplaceAdoptedExternalSecret(t *testing.T) {
	f := adoptedFixture(t)
	later := Object{ID: "x", Parent: "shop", Kind: Secret, Reference: Reference{Profile: "vault", Object: "system/x", Revision: 7, Keys: []string{"KEY"}}}
	a := Adoption{ExportDigest: adoptDigest(4), OldID: "/x", OldRevision: 6}
	got, err := f.t.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(2))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := got.Object("x")
	if o.Reference.Revision != 7 || o.Status != Active || o.Adopted.ExportDigest != adoptDigest(4) {
		t.Fatalf("a replaced reference: %+v", o)
	}
	if _, err = got.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(2)); !errors.Is(err, ErrAdoptAlready) {
		t.Fatal("the same item again:", err)
	}
	// The secret moved to another group in the later export.
	moved := later
	moved.Parent = "common"
	if _, err = f.t.ReplaceAdopted(f.c, "alice", moved, a, adoptDigest(2)); !errors.Is(err, ErrAdoptMoved) {
		t.Fatal("a moved secret:", err)
	}
}

// A secret is taken away while it is as adopted, and its group after it; a
// group that still holds something stays.
func TestRemoveAdoptedSecretsThenTheirGroup(t *testing.T) {
	f := adoptedFixture(t)
	ap := mustApprovals(t, f)
	if _, err := f.t.RemoveAdopted(f.c, "alice", "shop", adoptDigest(1), 5, ap); !errors.Is(err, ErrPolicy) {
		t.Fatal("a group that still holds secrets:", err)
	}
	if _, err := f.t.RemoveAdopted(f.c, "alice", "x", adoptDigest(2), 1, ap); !errors.Is(err, ErrAdoptOlder) {
		t.Fatal("an older export:", err)
	}
	tree := f.t
	var err error
	for _, id := range []string{"x", "y"} {
		if tree, err = tree.RemoveAdopted(f.c, "alice", id, adoptDigest(2), 5, ap); err != nil {
			t.Fatal(id, err)
		}
	}
	if tree, err = tree.RemoveAdopted(f.c, "alice", "shop", adoptDigest(1), 5, ap); err != nil {
		t.Fatal("the emptied group:", err)
	}
	if o, _ := tree.Object("shop"); o.Status != Retired {
		t.Fatalf("the group: %+v", o)
	}
	if c, _ := tree.Object("common"); slices.Contains(c.Entries, "shop") {
		t.Fatal("the group stayed in its parent")
	}
}

func mustApprovals(t *testing.T, f fixture) Approvals {
	t.Helper()
	a, err := NewApprovals(f.t.cluster)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// publishAdoptValue writes and publishes the value of an adopted builtin secret
// under the write the export item's digest names, as the importer does.
func publishAdoptValue(t *testing.T, f fixture, id, digest string) fixture {
	t.Helper()
	request := valueRequest(f, AdoptWriteID(digest), id)
	f = prepare(t, f, request)
	f = dispatch(t, f, request.ID)
	f = observe(t, f, builtinObservation(f, request.ID, f.na, f.na))
	o, _ := f.t.Object(id)
	n, err := f.t.PublishStored(f.c, "alice", request.ID, request.Epoch, o.Revision, f.t.Revision())
	f.t = mustTree(t, n, err)
	return f
}

// A builtin secret is replaced in two steps: its value is written by the write
// the new digest names, then the record moves. A value somebody else wrote in
// between makes it "changed here"; a break between the steps is resumed.
func TestReplaceAdoptedBuiltinSecretNeedsItsValueFirst(t *testing.T) {
	f := writable(t)
	first := Object{ID: "token", Parent: "common", Kind: Secret, Reference: Reference{Keys: []string{"TOKEN"}}}
	var err error
	if f.t, err = f.t.Adopt(f.c, "alice", first, Adoption{ExportDigest: adoptDigest(2), OldID: "/token", OldRevision: 3}); err != nil {
		t.Fatal(err)
	}
	f = publishAdoptValue(t, f, "token", adoptDigest(2))
	later := first
	a := Adoption{ExportDigest: adoptDigest(5), OldID: "/token", OldRevision: 6}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(2)); !errors.Is(err, ErrAdoptValueFirst) {
		t.Fatal("before the value is written:", err)
	}
	f = publishAdoptValue(t, f, "token", adoptDigest(5))
	got, err := f.t.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(2))
	if err != nil {
		t.Fatal(err)
	}
	if o, _ := got.Object("token"); o.Adopted.ExportDigest != adoptDigest(5) || o.Status != Active {
		t.Fatalf("a replaced builtin secret: %+v", o)
	}
	// Run again after the break between the steps: the value is written, the
	// record moves, and the item again changes nothing.
	if _, err = got.ReplaceAdopted(f.c, "alice", later, a, adoptDigest(2)); !errors.Is(err, ErrAdoptAlready) {
		t.Fatal("the same item again:", err)
	}
	// The tree is stored and read back by every voter: what a replacement leaves
	// has to pass the same checks as any other state.
	raw, err := got.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeTree(raw); err != nil {
		t.Fatal("the replaced tree does not read back:", err)
	}
	// A third export replaces it again from where the replacement left it.
	f.t = got
	f = publishAdoptValue(t, f, "token", adoptDigest(8))
	third := Adoption{ExportDigest: adoptDigest(8), OldID: "/token", OldRevision: 9}
	again, err := f.t.ReplaceAdopted(f.c, "alice", later, third, adoptDigest(5))
	if err != nil {
		t.Fatal("a third export after a replacement:", err)
	}
	if raw, err = again.Encode(); err != nil {
		t.Fatal(err)
	} else if _, err = DecodeTree(raw); err != nil {
		t.Fatal("the third replacement does not read back:", err)
	}
}

// A person's own write between the two steps is not the export's: the secret is
// changed here and stays as it is.
func TestReplaceAdoptedBuiltinSecretRotatedHere(t *testing.T) {
	f := writable(t)
	first := Object{ID: "token", Parent: "common", Kind: Secret, Reference: Reference{Keys: []string{"TOKEN"}}}
	var err error
	if f.t, err = f.t.Adopt(f.c, "alice", first, Adoption{ExportDigest: adoptDigest(2), OldID: "/token", OldRevision: 3}); err != nil {
		t.Fatal(err)
	}
	f = publishAdoptValue(t, f, "token", adoptDigest(2))
	// A person rotates the value (their own write id), then the export's value lands.
	request := valueRequest(f, "rotate-by-hand", "token")
	f = prepare(t, f, request)
	f = dispatch(t, f, request.ID)
	f = observe(t, f, builtinObservation(f, request.ID, f.na, f.na))
	o, _ := f.t.Object("token")
	n, perr := f.t.PublishStored(f.c, "alice", request.ID, request.Epoch, o.Revision, f.t.Revision())
	f.t = mustTree(t, n, perr)
	// The export's value is not written over the person's: the write is refused.
	if _, err = f.t.PrepareWrite(f.c, "alice", f.t.Revision(), valueRequest(f, AdoptWriteID(adoptDigest(5)), "token")); !errors.Is(err, ErrAdoptChangedHere) {
		t.Fatal("the export's value over a rotated one:", err)
	}
	a := Adoption{ExportDigest: adoptDigest(5), OldID: "/token", OldRevision: 6}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", first, a, adoptDigest(2)); !errors.Is(err, ErrAdoptChangedHere) {
		t.Fatal("a value rotated here:", err)
	}
	if _, err = f.t.RemoveAdopted(f.c, "alice", "token", adoptDigest(2), 6, mustApprovals(t, f)); !errors.Is(err, ErrAdoptChangedHere) {
		t.Fatal("a value rotated here, removed:", err)
	}
}

// B's value is written and its record not moved; importing another export C
// then is not "changed here" (nobody did): it says to finish B first, and B
// itself continues.
func TestReplaceAdoptedAnotherExportAfterAnUnfinishedOne(t *testing.T) {
	f := writable(t)
	first := Object{ID: "token", Parent: "common", Kind: Secret, Reference: Reference{Keys: []string{"TOKEN"}}}
	var err error
	if f.t, err = f.t.Adopt(f.c, "alice", first, Adoption{ExportDigest: adoptDigest(2), OldID: "/token", OldRevision: 3}); err != nil {
		t.Fatal(err)
	}
	f = publishAdoptValue(t, f, "token", adoptDigest(2))
	f = publishAdoptValue(t, f, "token", adoptDigest(5)) // B: value written, record not moved
	if _, err = f.t.PrepareWrite(f.c, "alice", f.t.Revision(), valueRequest(f, AdoptWriteID(adoptDigest(7)), "token")); !errors.Is(err, ErrAdoptUnfinished) {
		t.Fatal("the value of C over an unfinished B:", err)
	}
	c := Adoption{ExportDigest: adoptDigest(7), OldID: "/token", OldRevision: 8}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", first, c, adoptDigest(2)); !errors.Is(err, ErrAdoptUnfinished) {
		t.Fatal("the record of C over an unfinished B:", err)
	}
	if _, err = f.t.RemoveAdopted(f.c, "alice", "token", adoptDigest(2), 8, mustApprovals(t, f)); !errors.Is(err, ErrAdoptUnfinished) {
		t.Fatal("a removal over an unfinished B:", err)
	}
	if _, err = f.t.ReplaceAdopted(f.c, "alice", first, Adoption{ExportDigest: adoptDigest(5), OldID: "/token", OldRevision: 6}, adoptDigest(2)); err != nil {
		t.Fatal("B itself could not be finished:", err)
	}
}
