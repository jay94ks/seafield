// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"encoding/hex"
	"encoding/json"
	"testing"
)

// The AAD is built here and rebuilt by hand on the other side of the wire (the
// 0.1.2.44 export call checks it before it seals, and cannot import this
// package). This vector pins the bytes: the same inputs and the same hex are in
// the release branch's tests. Six length-prefixed (uint32, big endian) fields:
// "exportseal-item", kind, old ID, SHA-256 of the compact Data, bundle ID, the
// recipient public key.
func TestAADGoldenVector(t *testing.T) {
	var recipient [32]byte
	for i := range recipient {
		recipient[i] = byte(i)
	}
	item := Item{Kind: "secrets", OldID: "db-password", Data: json.RawMessage("{ \"group\": \"app\",\n \"name\": \"db-password\" }")}
	const want = "0000000f6578706f72747365616c2d6974656d00000007736563726574730000000b64622d70617373776f7264000000200ca36181f33deeb1b86a9ace14f59088a12353857e8325054fbbc0a91f3e22be0000000862756e646c652d3100000020000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	got := hex.EncodeToString(AAD(item, "bundle-1", recipient))
	if got != want {
		t.Fatalf("AAD changed:\n got %s\nwant %s", got, want)
	}
}

// BoundID carries the import window (cluster, epoch) in the bundle-ID field of
// the AAD, so the 0.1.2.x export call, which only knows six fields, binds a
// box to the window without a new build. The bytes are pinned.
func TestBoundIDGoldenVector(t *testing.T) {
	var cluster [32]byte
	for i := range cluster {
		cluster[i] = byte(i)
	}
	const want = "bundle-1\x00000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f\x007"
	if got := BoundID("bundle-1", cluster, 7); got != want {
		t.Fatalf("BoundID changed: %q", got)
	}
}
