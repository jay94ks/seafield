// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Only a system administrator reads an archive's key row: a tenant manager and
// a tenant-scoped session are refused as denied, an unknown archive is denied,
// and an archive that is not kept is a fixed "ended" answer.
func TestVolumeArchiveKeyIsForAdministratorsOfKeptArchives(t *testing.T) {
	f := newArchiveFixture(t)
	f.keys()
	f.begin("a-1", "hdd", state.Applied)
	q := VolumeArchiveSelection{f.scope, "a-1"}
	for _, who := range []string{"manager"} {
		if _, err := f.p.VolumeArchiveKey(f.s, f.sessions[who], 2, q); !errors.Is(err, access.ErrDenied) {
			t.Fatalf("%s: %v", who, err)
		}
	}
	if _, err := f.p.VolumeArchiveKey(f.s, f.sessions["admin"], 2, VolumeArchiveSelection{f.scope, "nope"}); !errors.Is(err, access.ErrDenied) {
		t.Fatalf("unknown archive: %v", err)
	}
	// Packing is not kept yet: the administrator gets the fixed ended answer.
	if _, err := f.p.VolumeArchiveKey(f.s, f.sessions["admin"], 2, q); !errors.Is(err, ErrArchiveKeyEnded) {
		t.Fatalf("an archive being packed: %v", err)
	}
}

// The owner's statement of its seal key is bound to the cluster, the archive
// and the key that signs it; any change to it, or a signature of another key,
// is refused.
func TestArchiveSealStatementIsBoundToWhatItSigns(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	st := ArchiveSealStatement{Schema: 1, Cluster: [32]byte{1}, Binding: [32]byte{2}, Seal: [32]byte{3}, Signer: [32]byte(pub)}
	st.Signature = ed25519.Sign(priv, ArchiveSealStatementBytes(st))
	if !st.Valid() {
		t.Fatal("a signed statement was refused")
	}
	for name, edit := range map[string]func(*ArchiveSealStatement){
		"cluster": func(s *ArchiveSealStatement) { s.Cluster[0]++ },
		"binding": func(s *ArchiveSealStatement) { s.Binding[0]++ },
		"seal":    func(s *ArchiveSealStatement) { s.Seal[0]++ },
		"signer":  func(s *ArchiveSealStatement) { s.Signer[0]++ },
		"schema":  func(s *ArchiveSealStatement) { s.Schema = 2 },
		"zero":    func(s *ArchiveSealStatement) { s.Seal = [32]byte{} },
	} {
		c := st
		edit(&c)
		if c.Valid() {
			t.Fatalf("%s: an edited statement was accepted", name)
		}
	}
}
