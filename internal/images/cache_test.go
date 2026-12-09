// SPDX-License-Identifier: Apache-2.0

package images

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
)

func TestCachePlanBindsExplicitImmutableSelectionAndNativeUsage(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(key)
	id := "sha256:" + strings.Repeat("a", 64)
	p := CachePlan{Schema: 1, Cluster: [32]byte{1}, Owner: [32]byte(pub), Boot: [32]byte{2}, Node: "node-a", At: 2500, Index: 10, Selection: []string{id}, Images: []CacheImage{{ID: id, Bytes: 100, Aliases: []string{"docker.io/library/proof:latest"}}}}
	p.Signature = ed25519.Sign(key, CachePlanBytes(p))
	if !p.DeleteReady() || p.Digest() == ([32]byte{}) {
		t.Fatal("explicit unused plan rejected")
	}
	protected := p
	protected.Images = append([]CacheImage(nil), p.Images...)
	protected.Images[0].Containers = 1
	protected.Signature = ed25519.Sign(key, CachePlanBytes(protected))
	if !protected.Valid() || protected.DeleteReady() {
		t.Fatal("stopped/native user removed from protection")
	}
	protected.Images[0].Containers = 0
	protected.Images[0].References = 1
	protected.Signature = ed25519.Sign(key, CachePlanBytes(protected))
	if protected.DeleteReady() {
		t.Fatal("accepted but unmaterialized reference ignored")
	}
	changed := p
	changed.Node = "node-b"
	if changed.Valid() {
		t.Fatal("owner signature did not bind target node")
	}
	if ValidCacheSelection([]string{id, id}, true) || ValidCacheSelection([]string{"proof:latest"}, true) || ValidCacheID("sha256:"+strings.Repeat("A", 64)) {
		t.Fatal("ambiguous image selection accepted")
	}
	if !p.Images[0].Matches("proof:latest") {
		t.Fatal("Docker Hub alias normalization lost reference")
	}
	if (CachePart{ID: id, State: "removed", Code: "unknown", At: 1}).Valid() {
		t.Fatal("failed SDK call hidden as removed")
	}
}
