// SPDX-License-Identifier: Apache-2.0

// Package volumearchive describes a Volume archive package: a taken-down
// app's Volume as one file, data.mdbk = tar (volumes.WriteArchive) →
// optional zstd → MDBK kdf 3 sealed to the cluster key and the
// administrator key, plus a signed manifest written last
// (devel/proposals/volume-archive-packages.md 4). This package holds the
// manifest and names, which the control state checks; package pack writes
// and reads the file.
package volumearchive

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// ErrPackage is every failure to read or check a package: wrong key,
// damaged or truncated data, a manifest that does not match, or a format
// this build does not know.
var ErrPackage = errors.New("invalid volume archive package")

// Compression is how the tar stream is stored inside the sealed file.
type Compression string

const (
	Zstd Compression = "zstd" // the default (Jay 2026-11-28 09:38 KST)
	None Compression = "none"
)

// Valid reports whether c is a known compression.
func (c Compression) Valid() bool { return c == Zstd || c == None }

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidID reports whether id can name an archive (and its directory).
func ValidID(id string) bool { return idPattern.MatchString(id) }

// AdminKeyLabel derives the administrator's recipient key from a key file
// (sfcli cluster backup keygen); set-volume-archive-admin-key sends its
// public half.
const AdminKeyLabel = "volume-archive-admin"

// Context is the sealing context of archive id: its data key opens only for
// this archive in this cluster.
//
// This is the form of schema 1 packages (0.1.2.x): the ID alone, which two
// volumes of one cluster can share. Schema 2 packages use BoundContext.
func Context(id string) string { return "volume-archive/" + id }

// BoundContext is the sealing context of a schema 2 package: it names the
// archive's committed binding (which includes its scope), so a box of another
// archive, or of the same ID in another scope, never opens as this one. A hex
// digest is longer than any ID, so the two forms cannot collide.
func BoundContext(binding [32]byte) string {
	return "volume-archive/" + hex.EncodeToString(binding[:])
}

// ContextOf is the sealing context m was written with.
func (m Manifest) ContextOf() string {
	if m.Schema >= 2 {
		return BoundContext(m.Binding)
	}
	return Context(m.ID)
}

// IDOnlyContext reports whether m's box is bound by the archive ID alone (a
// schema 1 package).
func (m Manifest) IDOnlyContext() bool { return m.Schema < 2 }

// Manifest describes one package. It holds no file names or data.
type Manifest struct {
	Schema      uint8
	ID          string
	Scope       volumes.Scope
	Compression Compression
	Tar         volumes.ArchiveReceipt
	DataBytes   uint64   // size of data.mdbk
	DataDigest  [32]byte // SHA-256 of data.mdbk
	// Binding is the digest of the committed archive binding the package was made
	// for (schema 2; zero in schema 1). The committed row checks it.
	Binding   [32]byte `json:",omitzero"`
	Node      [32]byte // the node that wrote it
	At        int64
	Signature []byte `json:",omitempty"`
}

// ManifestBytes is what the writing node signs.
func ManifestBytes(m Manifest) []byte {
	m.Signature = nil
	raw, _ := json.Marshal(m)
	return append([]byte("sfc-volume-archive-manifest-1\x00"), raw...)
}

// Sign signs m with the writing node's key.
func Sign(m Manifest, key ed25519.PrivateKey) Manifest {
	m.Signature = ed25519.Sign(key, ManifestBytes(m))
	return m
}

// Check validates m's shape and its signature by m.Node.
func (m Manifest) Check(o volumes.ArchiveOptions) error {
	if m.Schema != 1 && m.Schema != 2 || !ValidID(m.ID) || !m.Compression.Valid() || m.Tar.Validate(o) != nil || m.Schema == 2 && m.Binding == ([32]byte{}) || m.Schema == 1 && m.Binding != ([32]byte{}) || m.DataBytes == 0 || m.DataDigest == ([32]byte{}) || m.At <= 0 || len(m.Signature) != ed25519.SignatureSize {
		return ErrPackage
	}
	if !ed25519.Verify(ed25519.PublicKey(m.Node[:]), ManifestBytes(m), m.Signature) {
		return ErrPackage
	}
	return nil
}
