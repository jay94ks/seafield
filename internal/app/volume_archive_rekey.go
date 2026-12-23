// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// Giving an archive's data key to its owner node again (volume archive rekey)
// is two questions over the archive-key purpose: the leader, for a system
// administrator it authorized from the committed state, asks the owner node for
// the package header's boxes (read) or hands it the data key sealed to its seal
// key by the administrator's tool (put). The data key and the administrator's
// key never reach a node in the clear; the owner opens the box, proves the key
// against the package and keeps it as its own sealed archive-key item.

const (
	archiveKeyRead = "read"
	archiveKeyPut  = "put"
	// maxArchiveKeyBox bounds a sealed data key.
	maxArchiveKeyBox = 4096
)

type archiveKeyRequest struct {
	Schema  uint8
	Cluster [32]byte
	Op      string
	Scope   volumes.Scope
	ID      string
	Binding [32]byte
	// Box and SealKey are a put's: the sealed data key and the owner's seal key
	// it was sealed to.
	SealKey [32]byte `json:",omitempty"`
	Box     []byte   `json:",omitempty"`
	User    string   `json:",omitempty"`
}

type archiveKeyReply struct {
	Schema uint8
	// Refusal is a fixed symbolic code (ARCHIVE_KEY_...); empty when the node did it.
	Refusal     string                        `json:",omitempty"`
	Boxes       []clusterbackup.SealedMaster  `json:",omitempty"`
	Seal        *control.ArchiveSealStatement `json:",omitempty"`
	Fingerprint string                        `json:",omitempty"`
}

// archiveKeyLogKeys are every repeated-refusal log key of this feature; a
// success clears all of them so a repeat after recovery is logged again.
var archiveKeyLogKeys = []string{"view", "ended", "owner", "package", "request", "seal", "box", "key", "node", "reply", "user-denied", "user-unavailable"}

func clearArchiveKeyLogs() {
	for _, k := range archiveKeyLogKeys {
		logsub.ClearChanged(logsub.Volume, "archive-key/"+k)
	}
}

func archiveKeyRefused(key, code, format string, args ...any) archiveKeyReply {
	logsub.Changed(logsub.Volume, "archive-key/"+key, "volume archive key refused ("+code+"): "+format, args...)
	return archiveKeyReply{Schema: 1, Refusal: code}
}

func archiveKeyFingerprint(key []byte) string {
	h := sha256.Sum256(append([]byte("sfc-archive-key-fingerprint\x00"), key...))
	return hex.EncodeToString(h[:8])
}

// localArchiveKey is this node answering for an archive it owns.
func (r *Runtime) localArchiveKey(ctx context.Context, q archiveKeyRequest) archiveKeyReply {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return archiveKeyRefused("view", "ARCHIVE_KEY_NOT_OWNER", "this node has no current committed view")
	}
	registry, err := r.controlPolicy.Volumes(view.State)
	if err != nil {
		return archiveKeyRefused("view", "ARCHIVE_KEY_NOT_OWNER", "the volume registry is unreadable")
	}
	j, ok := registry.Archive(q.Scope, q.ID)
	if !ok || (j.Phase != "Archived" && j.Phase != "Restoring") || j.Manifest == nil || j.Binding.Digest() != q.Binding {
		return archiveKeyRefused("ended", "ARCHIVE_KEY_ENDED", "the archive is not kept or being restored, or is not the one asked for")
	}
	b := j.Binding
	owner, ok := r.nativeOwner(b.Source.Owner.Key)
	if !ok || owner.reports == nil || owner.nodeRoots == nil {
		return archiveKeyRefused("owner", "ARCHIVE_KEY_NOT_OWNER", "this node does not own the archive")
	}
	store, found, err := owner.openArchiveStore(ctx, view, b, false)
	if err != nil || !found || store.dir == nil {
		if found && store != nil {
			_ = store.Close()
		}
		return archiveKeyRefused("package", "ARCHIVE_KEY_NO_PACKAGE", "the package is not on this node")
	}
	defer store.Close()
	switch q.Op {
	case archiveKeyRead:
		f, err := store.dir.Open(archiveDataName)
		if err != nil {
			return archiveKeyRefused("package", "ARCHIVE_KEY_NO_PACKAGE", "the package data file cannot be opened")
		}
		boxes, err := clusterbackup.SealedKeys(f)
		_ = f.Close()
		if err != nil {
			return archiveKeyRefused("package", "ARCHIVE_KEY_NO_PACKAGE", "the package header cannot be read")
		}
		// The seal key the tool must use, signed by this node's own identity key:
		// the leader only relays it.
		own, err := nodeseal.NewKey(r.Identity.Private.Seed())
		if err != nil {
			return archiveKeyRefused("seal", "ARCHIVE_KEY_SEAL_CHANGED", "this node's seal key cannot be derived")
		}
		st := control.ArchiveSealStatement{Schema: 1, Cluster: q.Cluster, Binding: q.Binding, Seal: own.Public(), Signer: r.Identity.Public}
		st.Signature = ed25519.Sign(r.Identity.Private, control.ArchiveSealStatementBytes(st))
		clearArchiveKeyLogs()
		return archiveKeyReply{Schema: 1, Boxes: boxes, Seal: &st}
	case archiveKeyPut:
		return r.storeArchiveKey(ctx, view, owner, store, j, q)
	}
	return archiveKeyRefused("request", "ARCHIVE_KEY_NOT_OWNER", "unknown question")
}

// storeArchiveKey opens the sealed data key with this node's current seal key,
// proves it against the package (the first authenticated chunk opens under it,
// and the data file has the size the committed manifest names) and keeps it as
// the owner's archive-key item.
func (r *Runtime) storeArchiveKey(ctx context.Context, view cluster.View, owner *Runtime, store *archiveStore, j control.VolumeArchive, q archiveKeyRequest) archiveKeyReply {
	b := j.Binding
	own, err := nodeseal.NewKey(r.Identity.Private.Seed())
	if err != nil {
		return archiveKeyRefused("seal", "ARCHIVE_KEY_SEAL_CHANGED", "this node's seal key cannot be derived")
	}
	if own.Public() != q.SealKey {
		return archiveKeyRefused("seal", "ARCHIVE_KEY_SEAL_CHANGED", "the box was sealed to another seal key than this node's current one")
	}
	if len(q.Box) == 0 || len(q.Box) > maxArchiveKeyBox {
		return archiveKeyRefused("box", "ARCHIVE_KEY_MISMATCH", "the box has no usable size")
	}
	key, err := own.OpenFrom(control.ArchiveKeyTransit(b), b.Admin, q.Box)
	if err != nil {
		return archiveKeyRefused("box", "ARCHIVE_KEY_MISMATCH", "the box does not open for this archive, sender and node")
	}
	defer clear(key)
	f, err := store.dir.Open(archiveDataName)
	if err != nil {
		return archiveKeyRefused("package", "ARCHIVE_KEY_NO_PACKAGE", "the package data file cannot be opened")
	}
	defer f.Close()
	if info, e := f.Stat(); e != nil || uint64(info.Size()) != j.Manifest.DataBytes {
		return archiveKeyRefused("package", "ARCHIVE_KEY_NO_PACKAGE", "the package data file is not the size its committed manifest names")
	}
	plain, err := clusterbackup.OpenSealed(f, key)
	if err != nil {
		return archiveKeyRefused("key", "ARCHIVE_KEY_MISMATCH", "the data key does not open the package")
	}
	probe := make([]byte, 16)
	if _, err = io.ReadFull(plain, probe); err != nil {
		return archiveKeyRefused("key", "ARCHIVE_KEY_MISMATCH", "the data key does not open the package")
	}
	clear(probe)
	ownerSeal, err := nodeseal.NewKey(owner.Identity.Private.Seed())
	if err != nil {
		return archiveKeyRefused("seal", "ARCHIVE_KEY_SEAL_CHANGED", "the owner's seal key cannot be derived")
	}
	db := nodeseal.BoltStore{DB: owner.reports}
	if err = keepArchiveKey(&nodeseal.Node{Self: owner.Identity.Public, Key: ownerSeal, Store: db}, db, b, view.State.Object(control.VolumesKey).Revision, key); err != nil {
		logsub.Warnf(logsub.Volume, "volume archive key: the data key of archive %s could not be kept: %v", b.ID, err)
		return archiveKeyReply{Schema: 1, Refusal: "ARCHIVE_KEY_NO_PACKAGE"}
	}
	fp := archiveKeyFingerprint(key)
	logsub.ClearChanged(logsub.Engine, "archive-key-missing/"+b.ID)
	clearArchiveKeyLogs()
	r.recordArchiveKeyEvent(b, fp, q.User)
	return archiveKeyReply{Schema: 1, Fingerprint: fp}
}

// recordArchiveKeyEvent leaves who gave an archive's data key back in the node's
// signed event log: names and a fingerprint, never the key.
func (r *Runtime) recordArchiveKeyEvent(b control.VolumeArchiveBinding, fp, user string) {
	if r.events == nil {
		return
	}
	if len(user) > 63 {
		user = user[:63]
	}
	now := uint64(time.Now().UnixMilli())
	e := eventlog.Event{Kind: "volume-archive-key-restored", Scope: "node", At: now, Target: eventlog.Target{Node: b.Source.Owner.Node, Tenant: b.Scope.Tenant}, Detail: eventlog.Detail{Actor: user, Code: fp, Reason: b.ID}}
	if _, err := r.events.Append("volume-archive-key/"+b.ID+"/"+hex.EncodeToString([]byte(fp)), e, now); err != nil {
		logsub.Warnf(logsub.Volume, "volume archive key event: error=%v", err)
	}
}

// serveArchiveKey answers the archive-key purpose for the voters of the cluster
// (the leader asks on behalf of an administrator it has already authorized).
func (r *Runtime) serveArchiveKey() error {
	return r.Mesh.OnArchiveKey(func(ctx context.Context, s *sfcp.Session, body []byte) ([]byte, error) {
		q, err := schema.Decode[archiveKeyRequest](body)
		switch {
		case err != nil || q.Schema != 1 || (q.Op != archiveKeyRead && q.Op != archiveKeyPut):
			return nil, adoptCheckRefused("request", "the archive-key request is not understood")
		case q.Cluster != r.controlPolicy.Cluster:
			return nil, adoptCheckRefused("cluster", "the archive-key question is for another cluster")
		}
		view, err := r.physicalOwners()[0].currentView(ctx)
		if err != nil || view.Local {
			return nil, adoptCheckRefused("view", "this node has no current committed view to judge the asker by")
		}
		if !archiveKeyAsker(r.controlPolicy, view, [32]byte(s.Peer().Key)) {
			return nil, adoptCheckRefused("asker", "the asking node is not a voter")
		}
		return json.Marshal(r.localArchiveKey(ctx, q))
	})
}

// archiveKeyAsker says whether key is a current voter of the cluster the view
// shows: only a voter (the leader, for an administrator it authorized) asks.
func archiveKeyAsker(policy control.Policy, view cluster.View, key [32]byte) bool {
	members, err := policy.Members(view.State)
	return err == nil && members.VoterKey(key)
}

// askArchiveKey is the leader's side: this node answers for itself, any other
// node is asked over SFCP.
func (r *Runtime) askArchiveKey(ctx context.Context, row control.VolumeArchiveKeyRow, q archiveKeyRequest) (archiveKeyReply, error) {
	q.Schema, q.Cluster = 1, r.controlPolicy.Cluster
	q.Scope, q.ID, q.Binding = row.Archive.Binding.Scope, row.Archive.Binding.ID, row.Archive.Binding.Digest()
	if row.Owner == r.commandIdentity().Public || row.Owner == r.Identity.Public {
		return r.localArchiveKey(ctx, q), nil
	}
	node := row.Archive.Binding.Source.Owner.Node
	peer, ok := r.Mesh.Peer(sfcp.Identity(row.Owner))
	if !ok || !peer.Member || peer.ID != node {
		logsub.Changed(logsub.Volume, "archive-key/node", "volume archive key: node %s is not a reachable member under the key the cluster knows it by", node)
		return archiveKeyReply{}, sfcp.ErrAdmission
	}
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return archiveKeyReply{}, err
	}
	raw, _ := json.Marshal(q)
	body, err := session.CallArchiveKey(ctx, raw)
	if err != nil {
		return archiveKeyReply{}, err
	}
	reply, err := schema.Decode[archiveKeyReply](body)
	if err != nil || reply.Schema != 1 {
		logsub.Changed(logsub.Volume, "archive-key/reply", "volume archive key: node %s sent an answer that is not understood", node)
		return archiveKeyReply{}, sfcp.ErrAdmission
	}
	logsub.ClearChanged(logsub.Volume, "archive-key/reply")
	return reply, nil
}

func (r *Runtime) readArchiveKey(ctx context.Context, row control.VolumeArchiveKeyRow) (api.VolumeArchiveKeyRead, string, error) {
	reply, err := r.askArchiveKey(ctx, row, archiveKeyRequest{Op: archiveKeyRead})
	if err != nil || reply.Refusal != "" {
		return api.VolumeArchiveKeyRead{}, reply.Refusal, err
	}
	if reply.Seal == nil {
		logsub.Changed(logsub.Volume, "archive-key/reply", "volume archive key: the owner node answered without its signed seal key")
		return api.VolumeArchiveKeyRead{}, "", sfcp.ErrAdmission
	}
	return api.VolumeArchiveKeyRead{Boxes: reply.Boxes, Seal: *reply.Seal}, "", nil
}

func (r *Runtime) putArchiveKey(ctx context.Context, row control.VolumeArchiveKeyRow, p api.VolumeArchiveKeyPut) (api.VolumeArchiveKeyDone, string, error) {
	reply, err := r.askArchiveKey(ctx, row, archiveKeyRequest{Op: archiveKeyPut, SealKey: p.SealKey, Box: p.Box})
	return api.VolumeArchiveKeyDone{Fingerprint: reply.Fingerprint}, reply.Refusal, err
}
