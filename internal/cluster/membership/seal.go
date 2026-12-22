// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"encoding/hex"

	"github.com/jay94ks/seafield/internal/identity"
)

// SealRecord is the seal public key a node published for one of its identity
// keys (per-node sealing, devel next-version/per-node-sealing.md). The seal key
// is derived from the identity seed, so an identity rotation makes a new seal
// key: the record names the identity key it was published for, and only the
// one for the entry's current key counts.
type SealRecord struct {
	For, Key string
}

func (r SealRecord) valid() bool {
	f, e1 := identity.ParseKey(r.For)
	k, e2 := identity.ParseKey(r.Key)
	return e1 == nil && e2 == nil && r.For == hex.EncodeToString(f[:]) && r.Key == hex.EncodeToString(k[:])
}

// SetSeal records seal as the seal public key of node's current identity key.
// It refuses a key that is not the entry's current identity key, a zero key,
// and a record that changes nothing.
func (d Directory) SetSeal(node string, identityKey, seal [32]byte) (Directory, error) {
	e, ok := d.Entry(node)
	want := SealRecord{For: identityHex(identityKey), Key: identityHex(seal)}
	if !d.writable() || !ok || seal == ([32]byte{}) || e.CurrentPeer().Key != want.For || e.Seal != nil && *e.Seal == want || !want.valid() {
		return d, ErrMember
	}
	// The entry's own revision is the node lifecycle's CAS coordinate and the
	// genesis entry must keep revision 1, so only the directory's revision moves.
	n := clone(d)
	n.Revision++
	for i := range n.Entries {
		if n.Entries[i].Peer.ID == node {
			n.Entries[i].Seal = &want
		}
	}
	return n, nil
}

// SealKey is the seal public key node published for identityKey, or false
// while it has not (a joined node publishes it once, a rotated one again).
func (d Directory) SealKey(identityKey [32]byte) ([32]byte, bool) {
	for _, e := range d.Entries {
		if e.Seal == nil || e.Seal.For != identityHex(identityKey) || e.CurrentPeer().Key != e.Seal.For || d.gone(e.Peer.ID) {
			continue
		}
		k, err := identity.ParseKey(e.Seal.Key)
		return k, err == nil
	}
	return [32]byte{}, false
}
