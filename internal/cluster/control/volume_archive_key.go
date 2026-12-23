// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// ErrArchiveKeyEnded: the archive is not one whose data key is wanted any more
// (or yet).
var ErrArchiveKeyEnded = errors.New("the volume archive is not kept or being restored")

// ErrArchiveKeyNoSeal: the owner node has published no seal key (or is no
// member).
var ErrArchiveKeyNoSeal = errors.New("the owner node has published no seal key")

// VolumeArchiveKeyRow is the committed picture an administrator's tool works
// from when it gives an archive's data key to its owner node again.
type VolumeArchiveKeyRow struct {
	Archive     VolumeArchive
	Revision    uint64   // the volumes root revision it was read at
	Owner       [32]byte // the owner node's current identity key
	SealKey     [32]byte // its published seal key
	OtherScopes bool     // another archive of the same ID in another scope
	// Keys are the node's identity transitions, so a client can follow the key
	// that packed the archive to the key that signs the owner's statement.
	Keys []lifecycle.IdentityTransition
}

// ArchiveSealStatement is the owner node's own signed statement of the seal key
// an administrator's tool should seal an archive's data key to. The leader
// relays it unchanged; the tool trusts the seal key only through the signature
// of the identity key that is the archive's owner key or follows it in the
// node's identity chain.
type ArchiveSealStatement struct {
	Schema           uint8
	Cluster, Binding [32]byte
	Seal, Signer     [32]byte
	Signature        []byte
}

// ArchiveSealStatementBytes is what the owner signs.
func ArchiveSealStatementBytes(s ArchiveSealStatement) []byte {
	s.Signature = nil
	raw, _ := json.Marshal(s)
	return append([]byte("sfc-archive-seal-statement-1\x00"), raw...)
}

// Valid checks shape and signature.
func (s ArchiveSealStatement) Valid() bool {
	return s.Schema == 1 && s.Seal != ([32]byte{}) && s.Signer != ([32]byte{}) && len(s.Signature) == ed25519.SignatureSize && ed25519.Verify(s.Signer[:], ArchiveSealStatementBytes(s), s.Signature)
}

// VolumeArchiveKey judges the question on the committed state alone: a system
// administrator, an archive that is kept or being restored, an owner that is a
// member with a published seal key.
func (p Policy) VolumeArchiveKey(s state.State, session access.Session, at int64, q VolumeArchiveSelection) (VolumeArchiveKeyRow, error) {
	current, err := p.Current(s)
	if err != nil {
		return VolumeArchiveKeyRow{}, err
	}
	p = current
	v, err := p.Volumes(s)
	if err != nil {
		return VolumeArchiveKeyRow{}, err
	}
	j, ok := v.Archive(q.Scope, q.ID)
	if !ok {
		return VolumeArchiveKeyRow{}, access.ErrDenied
	}
	owner, err := p.NodeDirsRead(s, session, at, j.Binding.Source.Owner.Node)
	if err != nil {
		return VolumeArchiveKeyRow{}, access.ErrDenied
	}
	if j.Phase != "Archived" && j.Phase != "Restoring" || j.Manifest == nil || !p.ownsResource(s, owner, j.Binding.Source.Owner.Key) {
		return VolumeArchiveKeyRow{}, ErrArchiveKeyEnded
	}
	seal, ok := p.NodeSealKey(s, owner)
	if !ok {
		return VolumeArchiveKeyRow{}, ErrArchiveKeyNoSeal
	}
	members, err := p.Members(s)
	if err != nil {
		return VolumeArchiveKeyRow{}, err
	}
	entry, _ := members.Entry(j.Binding.Source.Owner.Node)
	row := VolumeArchiveKeyRow{Archive: j, Keys: entry.Keys, Revision: s.Object(VolumesKey).Revision, Owner: owner, SealKey: seal}
	row.OtherScopes = slices.ContainsFunc(v.Archives(), func(o VolumeArchive) bool { return o.Binding.ID == q.ID && o.Binding.Scope != q.Scope })
	return row, nil
}

// ArchiveKeyTransit is the item the administrator's tool seals an archive's data
// key for when it gives it to the owner node again. The revision is fixed: the
// node keeps the key under the volumes root revision it stores it at.
func ArchiveKeyTransit(b VolumeArchiveBinding) nodeseal.Item {
	d := b.Digest()
	return nodeseal.Item{Kind: "archive-key", ID: hex.EncodeToString(d[:]), Revision: 1}
}
