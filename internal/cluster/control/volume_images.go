// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// VolumeImagesReport is a node's report about its own cluster image store
// (devel/design/cluster-images.md, "서버별 클러스터 저장소"). No person creates,
// grows or removes the store; the node with image merging on does:
//
//   - "ready": the node made the empty directory at
//     volumes.ClusterImagesPath under its default root and signed Ready.
//     CapacityBytes is the first reservation on that root.
//   - "resize": CapacityBytes is the new, larger reservation. The node moves
//     blobs in only after this is applied, and skips the blob on refusal.
//   - "removed": the node deleted the directory (merging turned off, or
//     "모두 되돌리기") and signed Gone. The record disappears.
type VolumeImagesReport struct {
	Type                string `json:",omitempty"` // reportType, stamped by the leader (R18 S8)
	Operation           string
	Schema              uint8
	Action              string
	Scope               volumes.Scope
	Epoch, RootRevision uint64
	At                  int64
	CapacityBytes       uint64                 `json:",omitempty"`
	Ready               *volumes.NativeReady   `json:",omitempty"`
	Gone                *volumes.NativeRemoved `json:",omitempty"`
	Signature           []byte
}

func (VolumeImagesReport) reportType() string { return "volume-images" }

const volumeImagesOperation = "cluster-images"

// maxImagesBytes bounds one store's reservation (1 PiB).
const maxImagesBytes = 1 << 50

func VolumeImagesReportBytes(r VolumeImagesReport) []byte {
	r.Type = r.reportType()
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-volume-images-report-1\x00"), raw...)
}

// imageMergeEnabled (image_merge.go) is the image merging setting of node.

// ResolveVolumeImagesReport authenticates the sending node as the store's
// server before the report is proposed.
func (p Policy) ResolveVolumeImagesReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	r, err := schema.Decode[VolumeImagesReport](raw)
	if err != nil {
		return state.Command{}, err
	}
	current, err := p.nodeOwner(s, r.Scope.Images)
	if err != nil || current != caller {
		return state.Command{}, access.ErrDenied
	}
	// The leader stamps the report type (R18 S8); the signature covers it.
	r.Type = r.reportType()
	if raw, err = json.Marshal(r); err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(caller[:]), Epoch: r.Epoch, Expected: r.RootRevision, Key: VolumesKey, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = p.volumeImagesReport(s, cmd)
	return cmd, err
}

func (p Policy) volumeImagesReport(s state.State, cmd state.Command) (VolumeImagesReport, error) {
	var r VolumeImagesReport
	if cmd.Kind != state.ModuleReport || cmd.Key != VolumesKey || canonical([]byte(cmd.Value), &r) != nil || r.Operation != volumeImagesOperation || r.Schema != 1 || r.Epoch != cmd.Epoch || r.RootRevision != cmd.Expected || r.At < 0 || cmd.RequestID != state.ReportRequestID(cmd) {
		return r, access.ErrDenied
	}
	if !r.Scope.ClusterImages() || r.Scope.Cluster != p.Cluster || volumes.ClusterImagesNativeKey(r.Scope) == "" {
		return r, access.ErrDenied
	}
	current, err := p.nodeOwner(s, r.Scope.Images)
	if r.Action != "removed" {
		// Only a node that may still take work grows its store.
		current, err = p.workNodeOwner(s, r.Scope.Images)
	}
	if err != nil || cmd.Actor != "node/"+hex.EncodeToString(current[:]) || !ed25519.Verify(current[:], VolumeImagesReportBytes(r), r.Signature) {
		return r, access.ErrDenied
	}
	switch r.Action {
	case "ready":
		if r.Ready == nil || r.Gone != nil || r.Ready.Verify() != nil || r.Ready.Spec != volumes.ClusterImagesSpec(r.Scope, current) || r.Ready.Fixed.Root.Root.ID != nodestorage.DefaultRootID || r.CapacityBytes > maxImagesBytes {
			return r, access.ErrDenied
		}
	case "resize":
		if r.Ready != nil || r.Gone != nil || r.CapacityBytes == 0 || r.CapacityBytes > maxImagesBytes {
			return r, access.ErrDenied
		}
	case "removed":
		if r.Ready != nil || r.Gone == nil || r.CapacityBytes != 0 || r.Gone.Verify() != nil || r.Gone.Scope != r.Scope || r.Gone.Key != volumes.ClusterImagesNativeKey(r.Scope) || r.Gone.Generation != r.Scope.Generation || r.Gone.DataRetained {
			return r, access.ErrDenied
		}
	default:
		return r, access.ErrDenied
	}
	return r, nil
}

func (p Policy) reduceVolumeImagesReport(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.volumeImagesReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	v, err := p.Volumes(s)
	if err != nil {
		return nil, state.Invalid
	}
	key := volumeKey(r.Scope)
	entry, exists := v.entries[key]
	switch r.Action {
	case "ready":
		if exists || p.imagesReadyRefusal(s, v, r.Scope, *r.Ready, r.CapacityBytes) != "" {
			return nil, state.ConditionFailed
		}
		core, err := volumes.NewClusterImages(*r.Ready)
		if err != nil {
			return nil, state.Forbidden
		}
		v.entries[key] = registeredVolume{Native: *r.Ready, State: core, CapacityBytes: r.CapacityBytes}
	case "resize":
		if !exists || r.CapacityBytes <= entry.CapacityBytes || !p.imageMergeEnabled(s, r.Scope.Images) || !p.imagesRootAdmits(s, v, entry.Native.Fixed.Root, r.CapacityBytes-entry.CapacityBytes) {
			return nil, state.ConditionFailed
		}
		entry.CapacityBytes = r.CapacityBytes
		v.entries[key] = entry
	case "removed":
		if !exists {
			return nil, state.ConditionFailed
		}
		owner, _ := entry.State.Owner()
		if r.Gone.Owner != owner || r.Gone.DeleteRevision != entry.State.Revision() {
			return nil, state.ConditionFailed
		}
		delete(v.entries, key)
	}
	return p.volumeCheckpoint(s, v)
}

// ClusterImagesReadyRefusal says why a "ready" report for scope with ready
// would be refused on s (a condition-failed), or "" when it would apply.
// The node asks it before sending, so a store that cannot be added is
// named in its log and costs no Raft entry.
func (p Policy) ClusterImagesReadyRefusal(s state.State, scope volumes.Scope, ready volumes.NativeReady, capacity uint64) string {
	v, err := p.Volumes(s)
	if err != nil {
		return "the volume book cannot be read"
	}
	if _, exists := v.entries[volumeKey(scope)]; exists {
		return "the book already has " + scope.Key()
	}
	if ready.Fixed == nil {
		return "the report has no directory"
	}
	if why := p.imagesReadyRefusal(s, v, scope, ready, capacity); why != "" {
		return why
	}
	// The book with the store must still hold together (volumeCheckpoint).
	core, err := volumes.NewClusterImages(ready)
	if err != nil {
		return "the report is not a valid store"
	}
	v.entries[volumeKey(scope)] = registeredVolume{Native: ready, State: core, CapacityBytes: capacity}
	switch {
	case p.validateVolumeDeletions(v) != nil:
		return "the volume book's deletions would not hold"
	case v.validateOriginalStorage(s) != nil:
		return "the original-storage limit of " + scope.Images + " would not hold the store"
	case p.validateMoves(v) != nil:
		return "the volume book's moves would not hold"
	case !v.copyBudgetsOK():
		return "the volume copy budgets would not hold"
	case p.validateArchives(v) != nil:
		return "the volume book's archives would not hold"
	}
	return ""
}

// imagesReadyRefusal is the reducer's "ready" check, naming the first
// condition that fails.
func (p Policy) imagesReadyRefusal(s state.State, v Volumes, scope volumes.Scope, ready volumes.NativeReady, capacity uint64) string {
	if !p.imageMergeEnabled(s, scope.Images) {
		return "image merging is off for " + scope.Images
	}
	if v.volumeReservations() >= maxVolumes || v.volumeMetadataSlots() >= maxVolumes || len(v.entries) >= maxVolumes {
		return "the volume book is full"
	}
	for key, other := range v.entries {
		if o := other.State.Scope(); o.ClusterImages() && o.Images == scope.Images {
			// One store per server.
			return scope.Images + " already has the image store " + o.Key()
		}
		if other.Native.Fixed != nil && !other.State.Deleted() && other.Native.Spec.Node == ready.Spec.Node && other.Native.Fixed.Directory.Overlaps(ready.Fixed.Directory) {
			return "the store directory " + ready.Fixed.Path + " overlaps volume " + key + " at " + other.Native.Fixed.Path
		}
	}
	return p.imagesRootRefusal(s, v, ready.Fixed.Root, capacity)
}

// imagesRootAdmits checks that fact is the current open attestation of the
// node's default root and that the root's limit takes extra more bytes.
func (p Policy) imagesRootAdmits(s state.State, v Volumes, fact nodestorage.RootFact, extra uint64) bool {
	return p.imagesRootRefusal(s, v, fact, extra) == ""
}

func (p Policy) imagesRootRefusal(s state.State, v Volumes, fact nodestorage.RootFact, extra uint64) string {
	roots, err := p.NodeStorage(s)
	if err != nil {
		return "the storage roots cannot be read"
	}
	ref := fact.Root
	name := "the storage root " + ref.Node + "/" + ref.ID
	root, ok := roots.Root(ref.Node, ref.ID)
	switch {
	case !ok || root.Reference(p.Cluster) != ref:
		return name + " is not the one the report names"
	case root.Attestation == nil || root.Closed != nil || root.Draining:
		return name + " is not open"
	case !bytes.Equal(nodestorage.RootFactBytes(*root.Attestation), nodestorage.RootFactBytes(fact)):
		return "the report carries an old attestation of " + name
	}
	// A store starts with no reservation (the first merge asks for room), so
	// a zero reservation fits any open root, limited or not.
	if extra != 0 && !rootAdmits(root, v, ref, extra) {
		return name + " has no room left"
	}
	return ""
}

// ClusterImagesStore is one server's cluster image store as its node reads
// it from the volume book.
type ClusterImagesStore struct {
	Scope         volumes.Scope
	Native        volumes.NativeReady
	CapacityBytes uint64
	Revision      uint64
}

// ClusterImages is node's cluster image store, when it has one.
func (v Volumes) ClusterImages(node string) (ClusterImagesStore, bool) {
	for _, e := range v.entries {
		if scope := e.State.Scope(); scope.ClusterImages() && scope.Images == node {
			return ClusterImagesStore{Scope: scope, Native: e.Native, CapacityBytes: e.CapacityBytes, Revision: e.State.Revision()}, true
		}
	}
	return ClusterImagesStore{}, false
}

// ImageMergeEnabled is whether node merges; an unreadable book is off.
func (p Policy) ImageMergeEnabled(s state.State, node string) bool {
	return p.imageMergeEnabled(s, node)
}
