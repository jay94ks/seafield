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

const volumeImagesOperation = "cluster-images"

// maxImagesBytes bounds one store's reservation (1 PiB).
const maxImagesBytes = 1 << 50

func VolumeImagesReportBytes(r VolumeImagesReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-volume-images-report-1\x00"), raw...)
}

func volumeImagesReportValue(raw []byte) bool {
	var q struct{ Operation string }
	return json.Unmarshal(raw, &q) == nil && q.Operation == volumeImagesOperation
}

// imageMergeEnabled is the image merging setting of node. The image·build
// thread's merge-setting book fills it in; until then every node may merge.
func (p Policy) imageMergeEnabled(s state.State, node string) bool { return true }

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
		if exists || !p.imageMergeEnabled(s, r.Scope.Images) || v.volumeReservations() >= maxVolumes || v.volumeMetadataSlots() >= maxVolumes || len(v.entries) >= maxVolumes {
			return nil, state.ConditionFailed
		}
		for _, other := range v.entries {
			if scope := other.State.Scope(); scope.ClusterImages() && scope.Images == r.Scope.Images {
				// One store per server.
				return nil, state.ConditionFailed
			}
			if other.Native.Fixed != nil && !other.State.Deleted() && other.Native.Spec.Node == r.Ready.Spec.Node && other.Native.Fixed.Directory.Overlaps(r.Ready.Fixed.Directory) {
				return nil, state.ConditionFailed
			}
		}
		if !p.imagesRootAdmits(s, v, r.Ready.Fixed.Root, r.CapacityBytes) {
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

// imagesRootAdmits checks that fact is the current open attestation of the
// node's default root and that the root's limit takes extra more bytes.
func (p Policy) imagesRootAdmits(s state.State, v Volumes, fact nodestorage.RootFact, extra uint64) bool {
	roots, err := p.NodeStorage(s)
	if err != nil {
		return false
	}
	ref := fact.Root
	root, ok := roots.Root(ref.Node, ref.ID)
	if !ok || root.Reference(p.Cluster) != ref || root.Attestation == nil || root.Closed != nil || root.Draining || !bytes.Equal(nodestorage.RootFactBytes(*root.Attestation), nodestorage.RootFactBytes(fact)) {
		return false
	}
	return extra == 0 && root.Definition.CapacityBytes == 0 || extra > 0 && rootAdmits(root, v, ref, extra)
}
