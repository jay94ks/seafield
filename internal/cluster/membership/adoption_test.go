// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/config"
)

// An adoption is recorded once per node, with or without the old cordon, and
// leaves with the node; the record round-trips through the encoded directory.
func TestAdoptionRecordsOnceAndKeepsOriginal(t *testing.T) {
	seed := sha256.Sum256([]byte("adoption-genesis"))
	key := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	peer := config.Peer{ID: "node-a", Key: hex.EncodeToString(key), Endpoint: "127.0.0.1:44002", Voter: true}
	d, err := New([32]byte{1}, peer)
	if err != nil {
		t.Fatal(err)
	}
	row := NodeAdoption{ExportDigest: "ab", OldID: "node-a", OldRevision: 3, Origin: []byte(`{"request":"adopt"}`)}
	if _, err = d.SetAdoption("missing", row, false); err == nil {
		t.Fatal("an unknown node was adopted")
	}
	if _, err = d.SetAdoption(peer.ID, NodeAdoption{OldID: "node-a", Origin: row.Origin}, false); err == nil {
		t.Fatal("a record without its export digest was taken")
	}
	plain, err := d.SetAdoption(peer.ID, row, false)
	if err != nil || plain.Revision != d.Revision+1 || plain.Cordon(peer.ID).Enabled {
		t.Fatalf("adoption without cordon: %v", err)
	}
	if _, err = plain.SetAdoption(peer.ID, row, false); err == nil {
		t.Fatal("a node was adopted twice")
	}
	cordoned, err := d.SetAdoption(peer.ID, row, true)
	if err != nil || !cordoned.Cordon(peer.ID).Enabled || cordoned.Revision != d.Revision+1 || string(cordoned.Cordons[0].Origin) != string(row.Origin) {
		t.Fatalf("adoption with cordon: %v", err)
	}
	raw, err := cordoned.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := back.Adoption(peer.ID); !ok || got.OldRevision != 3 || got.ExportDigest != "ab" {
		t.Fatalf("the record after a round trip: %+v %v", got, ok)
	}
	before, err := d.SetCordon(peer.ID, 0, true, []byte(`{"request":"cordon"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = before.SetAdoption(peer.ID, row, true); err == nil {
		t.Fatal("a node cordoned before was adopted")
	}
}
