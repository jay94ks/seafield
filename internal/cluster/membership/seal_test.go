// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"errors"
	"testing"
)

// A node publishes the seal key for its current identity key once; the same
// record again changes nothing; a key that is not the entry's current identity
// is refused; and the record survives the directory codec.
func TestSetSealPublishesTheSealKeyOfTheCurrentIdentity(t *testing.T) {
	d, _, ak, _ := fixture(t)
	a := memberKey(ak)
	if _, ok := d.SealKey(a); ok {
		t.Fatal("a node that published nothing has a seal key")
	}
	seal := [32]byte{9}
	d = checked(t, mustSeal(t, d, "a", a, seal), nil)
	if got, ok := d.SealKey(a); !ok || got != seal {
		t.Fatalf("SealKey %x %v", got, ok)
	}
	if _, err := d.SetSeal("a", a, seal); !errors.Is(err, ErrMember) {
		t.Fatal("publishing the same seal key again was accepted")
	}
	if _, err := d.SetSeal("a", a, [32]byte{}); !errors.Is(err, ErrMember) {
		t.Fatal("a zero seal key was accepted")
	}
	other := [32]byte{5}
	if _, err := d.SetSeal("a", other, seal); !errors.Is(err, ErrMember) {
		t.Fatal("a seal key for another identity key was accepted")
	}
	if _, err := d.SetSeal("ghost", a, seal); !errors.Is(err, ErrMember) {
		t.Fatal("a seal key for an unknown node was accepted")
	}
	// A new seal key (a re-key) replaces the old one.
	next := [32]byte{10}
	d = checked(t, mustSeal(t, d, "a", a, next), nil)
	if got, _ := d.SealKey(a); got != next {
		t.Fatal("the new seal key did not replace the old one")
	}
	if _, ok := d.SealKey([32]byte{1}); ok {
		t.Fatal("an unknown identity key has a seal key")
	}
}

// A seal key published for an identity key that has since been rotated away
// does not answer for the node's new key.
func TestSealKeyOfARotatedIdentityIsIgnored(t *testing.T) {
	d, _, ak, _ := fixture(t)
	a := memberKey(ak)
	d = mustSeal(t, d, "a", a, [32]byte{9})
	for i := range d.Entries {
		d.Entries[i].Seal.For = identityHex([32]byte{77}) // the entry's current key is not the one the seal was published for
	}
	if _, ok := d.SealKey(a); ok {
		t.Fatal("a stale seal record answered for the current key")
	}
	if _, ok := d.SealKey([32]byte{77}); ok {
		t.Fatal("a seal record answered for a key that is not the entry's")
	}
}

func mustSeal(t *testing.T, d Directory, node string, key, seal [32]byte) Directory {
	t.Helper()
	n, err := d.SetSeal(node, key, seal)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
