// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strconv"

	"github.com/jay94ks/seafield/internal/reconcile"
)

// ClusterImagesKind is the NativeSpec kind of one server's cluster image
// store (devel/design/cluster-images.md, "서버별 클러스터 저장소"). The
// directory sits at ClusterImagesPath under that server's default storage
// root and only that server's sfcd opens it. It is never an Engine volume,
// has no container consumers and never moves.
const ClusterImagesKind = "cluster-images"

// ClusterImagesDirectory is the directory under a storage root that holds
// every cluster image store generation of that root.
const ClusterImagesDirectory = ".sfc-cluster-images"

func ClusterImagesNativeKey(s Scope) string {
	if !validScope(s) || !s.ClusterImages() {
		return ""
	}
	return "cluster-images/" + s.Images + "/" + s.ID + "/" + strconv.FormatUint(s.Generation, 10)
}

// ClusterImagesPath is the only directory a store of scope may use under a
// root at rootPath, so a retry after a lost report names the same place.
func ClusterImagesPath(rootPath string, s Scope) string {
	if ClusterImagesNativeKey(s) == "" || rootPath == "" {
		return ""
	}
	return path.Join(rootPath, ClusterImagesDirectory, s.ID+"-"+strconv.FormatUint(s.Generation, 10))
}

func ClusterImagesNativeName(s Scope) string {
	if ClusterImagesNativeKey(s) == "" {
		return ""
	}
	raw, _ := json.Marshal(s)
	digest := sha256.Sum256(append([]byte("sfc-cluster-images-native-name-1\x00"), raw...))
	return "sfc-images-" + hex.EncodeToString(digest[:])
}

// ClusterImagesSpec is the native spec a node signs for its own store.
func ClusterImagesSpec(s Scope, nodeKey [32]byte) NativeSpec {
	return NativeSpec{Schema: 1, Scope: s, Node: s.Images, NodeKey: nodeKey, Retain: true, Kind: ClusterImagesKind}
}

func validClusterImagesSpec(s NativeSpec) error {
	if s.Schema != 1 || !validScope(s.Scope) || !s.Scope.ClusterImages() || s.Node != s.Scope.Images || s.NodeKey == ([32]byte{}) || s.Materialization != "" || s.UID != 0 || s.GID != 0 || s.Mode != 0 || !s.Retain || s.FixedDigest != "" {
		return ErrNativeVolume
	}
	return nil
}

func (r NativeReady) verifyClusterImages() error {
	s := r.Spec
	if validClusterImagesSpec(s) != nil || r.Fixed == nil || r.Fixed.Validate() != nil || r.Generation != s.Scope.Generation {
		return ErrNativeVolume
	}
	root := r.Fixed.Root.Root
	if root.Cluster != s.Scope.Cluster || root.Node != s.Node || root.Key != s.NodeKey || r.Fixed.Path != ClusterImagesPath(root.Path, s.Scope) {
		return ErrNativeVolume
	}
	if r.Owner != (Owner{Node: s.Node, Key: s.NodeKey, Native: ClusterImagesNativeName(s.Scope)}) || !verify(s.NodeKey, NativeReadyBytes(r), r.Signature) {
		return ErrNativeVolume
	}
	return nil
}

// NewClusterImages records a store a node reported ready. Its authority is
// the control policy's node-report check, not a catalog actor.
func NewClusterImages(r NativeReady) (State, error) {
	if r.Spec.Kind != ClusterImagesKind || r.Verify() != nil {
		return State{}, ErrVolume
	}
	p, err := reconcile.NewLeases(r.Spec.Scope.Generation, 1)
	if err != nil {
		return State{}, err
	}
	return State{snapshot{Schema: 1, Scope: r.Spec.Scope, Revision: 1, OwnerRevision: 1, Owner: r.Owner, Retain: true, Pins: p.Checkpoint(), Used: []Owner{r.Owner}}}, nil
}
