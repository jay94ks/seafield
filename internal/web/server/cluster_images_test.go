// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func digestOf(c byte) string { return "sha256:" + strings.Repeat(string(c), 64) }

// The cluster page's 공유 이미지 tab on the fake: a node's blobs with the
// store totals, discard-now of the unreferenced ones, and who may do it.
func TestClusterImages(t *testing.T) {
	f, fake := newFakeFixture(t)
	fake.SetClusterImages(control.ClusterImagesPage{Schema: 1, Node: "node-a", Code: "ok", Merging: true, Count: 2, Unreferenced: 1, StoredBytes: 300, SavedBytes: 100, ReservedBytes: 1 << 20,
		Blobs: []control.ClusterImagesBlob{{Digest: digestOf('b'), Size: 200, Unreferenced: 1000, DiscardAt: 2000}, {Digest: digestOf('a'), Size: 100, Refs: 2}}})

	fakeLogin(t, f, "alice")
	if code, out := f.do("GET", "/api/v1/cluster/images?node=node-a", nil); code != 403 {
		t.Fatalf("alice: %d %v", code, out)
	}
	fakeLogin(t, f, "admin")
	code, out := f.do("GET", "/api/v1/cluster/images?node=node-a", nil)
	items, _ := out["items"].([]any)
	if code != 200 || out["code"] != "ok" || out["merging"] != true || out["count"] != float64(2) || out["storedBytes"] != float64(300) || len(items) != 2 {
		t.Fatalf("list: %d %v", code, out)
	}
	if first := items[0].(map[string]any); first["digest"] != digestOf('a') || first["refs"] != float64(2) || first["discardAt"] != nil {
		t.Fatalf("first: %v", first)
	}
	if second := items[1].(map[string]any); second["refs"] != float64(0) || second["discardAt"] != float64(2000) {
		t.Fatalf("second: %v", second)
	}
	if code, out := f.do("GET", "/api/v1/cluster/images?node=node-a&after="+digestOf('a'), nil); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("after: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/cluster/images?node=node-b", nil); code != 200 || out["code"] != "no-store" || len(out["items"].([]any)) != 0 {
		t.Fatalf("no store: %d %v", code, out)
	}
	for _, q := range []string{"", "?node=node-a&after=latest"} {
		if code, out := f.do("GET", "/api/v1/cluster/images"+q, nil); code != 422 {
			t.Fatalf("bad %q: %d %v", q, code, out)
		}
	}

	// discard-now: a referenced blob stays
	if code, out := f.do("POST", "/api/v1/cluster/images/discard", map[string]any{"node": "node-a", "digests": []string{digestOf('a')}}); code != 200 || out["blobs"] != float64(0) {
		t.Fatalf("referenced: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/cluster/images/discard", map[string]any{"node": "node-a"}); code != 200 || out["blobs"] != float64(1) || out["bytes"] != float64(200) {
		t.Fatalf("discard: %d %v", code, out)
	}
	if _, out := f.do("GET", "/api/v1/cluster/images?node=node-a", nil); out["count"] != float64(1) || out["unreferenced"] != float64(0) || len(out["items"].([]any)) != 1 {
		t.Fatalf("after discard: %v", out)
	}
	if code, out := f.do("POST", "/api/v1/cluster/images/discard", map[string]any{"node": "node-a", "digests": []string{"latest"}}); code != 422 {
		t.Fatalf("bad digest: %d %v", code, out)
	}
	fakeLogin(t, f, "alice")
	if code, out := f.do("POST", "/api/v1/cluster/images/discard", map[string]any{"node": "node-a"}); code != 403 {
		t.Fatalf("alice discard: %d %v", code, out)
	}
}

// On real sfcd a node that never merged has no store: the list says so
// and discard-now removes nothing.
func TestRealServerClusterImages(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	code, out := f.do("GET", "/api/v1/cluster/images?node=node-0", nil)
	if code != 200 || out["node"] != "node-0" || out["code"] != "no-store" || len(out["items"].([]any)) != 0 {
		t.Fatalf("list: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/cluster/images/discard", map[string]any{"node": "node-0"}); code != 200 || out["blobs"] != float64(0) {
		t.Fatalf("discard: %d %v", code, out)
	}
}
