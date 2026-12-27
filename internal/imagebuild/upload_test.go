// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/ed25519"
	"slices"

	"github.com/jay94ks/seafield/internal/nodestorage"
)

func testScope(length int64, digest [32]byte) (UploadScope, ed25519.PrivateKey) {
	key := ed25519.NewKeyFromSeed(slices.Repeat([]byte{7}, ed25519.SeedSize))
	var owner [32]byte
	copy(owner[:], key.Public().(ed25519.PublicKey))
	cluster := [32]byte{2}
	return UploadScope{Schema: 1, Cluster: cluster, Tenant: "tenant-a", Context: "app-source", Upload: "upload-one", Creator: "alice", Root: nodestorage.Reference{Cluster: cluster, Node: "node-a", Key: owner, ID: "data", Generation: 1, Path: "/srv/sfc"}, ContextRevision: 1, PolicyRevision: 1, Length: length, Digest: digest, Dockerfile: "Dockerfile", ExpandedLimit: 1 << 30, ExpiresAt: 1000}, key
}
