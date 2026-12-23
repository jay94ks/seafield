// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// VolumeArchiveKeyQuery names the archive whose data key an administrator gives
// to its owner node again (volume archive rekey).
type VolumeArchiveKeyQuery struct {
	Scope volumes.Scope
	ID    string
}

// VolumeArchiveKeyReply is what the tool needs to open the data key with the
// administrator's key and seal it to the owner. Archive, SealKey and the other
// archives of the same ID come from the cluster's committed state, never from
// the owner node; only Boxes is the node's answer (the package header's boxes),
// and a box that is not this archive's cannot open under its binding.
type VolumeArchiveKeyReply struct {
	Archive control.VolumeArchive
	// Revision is the volumes root revision the row was read at.
	Revision uint64
	// SealKey is the seal public key the cluster's committed state lists for the
	// owner node (the put is refused when it moved). The tool does not trust it:
	// it seals to Seal, the owner's own signed statement.
	SealKey [32]byte
	// Seal is the owner node's signed statement of its seal key for this
	// archive, relayed unchanged; Keys are the node's identity transitions, to
	// follow the key that packed the archive to the key that signed.
	Seal control.ArchiveSealStatement
	Keys []lifecycle.IdentityTransition
	// OtherScopes is true when an archive of the same ID exists in another
	// scope: a schema 1 box (bound by ID only) could then be another's.
	OtherScopes bool
	Boxes       []clusterbackup.SealedMaster
}

// VolumeArchiveKeyRead is the owner's answer to a read.
type VolumeArchiveKeyRead struct {
	Boxes []clusterbackup.SealedMaster
	Seal  control.ArchiveSealStatement
}

// VolumeArchiveKeyPut hands the owner the data key sealed to its seal key.
type VolumeArchiveKeyPut struct {
	Scope volumes.Scope
	ID    string
	// SealKey is the owner's seal public key the box was sealed to; the owner
	// refuses it when it is no longer its key.
	SealKey [32]byte
	// Box is the data key sealed to SealKey with the administrator's key as the
	// sender (nodeseal.SealTo).
	Box []byte
}

// VolumeArchiveKeyDone is the owner's answer to a put.
type VolumeArchiveKeyDone struct {
	// Fingerprint names the key that was stored (a short hash of the data key,
	// which cannot be turned back into it).
	Fingerprint string
}

// VolumeArchiveKeyMethod reads what the rekey needs; VolumeArchiveKeyPutMethod
// gives the key to the owner. System administrators only.
var (
	VolumeArchiveKeyMethod    = Method[VolumeArchiveKeyQuery, VolumeArchiveKeyReply]{Name: "volume-archive-key"}
	VolumeArchiveKeyPutMethod = Method[VolumeArchiveKeyPut, VolumeArchiveKeyDone]{Name: "volume-archive-key-put"}
)
