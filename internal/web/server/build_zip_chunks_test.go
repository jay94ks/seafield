// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Without app-folder-build the web asks, is told "chunks", and a zip over
// 8 MiB goes in web chunks of 128 parts of 32 KiB.
func TestBuildZipPartsUpload(t *testing.T) {
	f, fake := newFakeFixture(t)
	old := sfc.FixtureServerVersion
	old.ClusterFeatures = slices.DeleteFunc(slices.Clone(old.ClusterFeatures), func(n string) bool { return n == buildinfo.AppFolderBuildV1.String() })
	fake.SetServerVersion(old)
	op := opSeq("cd47aaaa")
	fakeLogin(t, f, "alice")
	zip := storedZip(t, map[string]string{"Dockerfile": "FROM docker.io/library/busybox:1.36\nCOPY big /big\n", "big": strings.Repeat("청크-올리기-시험-", 1<<18)})
	if len(zip) <= maxZipPartChunk {
		t.Fatalf("zip of %d bytes is one chunk", len(zip))
	}
	sum := sha256.Sum256(zip)
	if code, out := f.do("GET", "/api/v1/t/shop/build-contexts/worker/zip-uploads", nil); code != 200 || out["way"] != "chunks" {
		t.Fatalf("way: %d %v", code, out)
	}
	begin := op()
	if code, out := f.do("POST", "/api/v1/t/shop/build-contexts/worker/zip-uploads", map[string]any{"opId": begin, "length": len(zip), "digest": hex.EncodeToString(sum[:])}); opState(t, code, out) != "applied" {
		t.Fatalf("begin: %d %v", code, out)
	}
	base := "/api/v1/t/shop/build-contexts/worker/zip-uploads/web-" + begin
	code, view := f.do("GET", base, nil)
	chunks := int(view["chunks"].(float64))
	cb := int(view["chunkBytes"].(float64))
	if code != 200 || chunks < 2 || cb != 4<<20 || view["partBytes"] != float64(32<<10) || len(view["missingChunks"].([]any)) != chunks || view["complete"] != false {
		t.Fatalf("view: %d %v", code, view)
	}
	if code, out := f.do("POST", base+"/finish", map[string]any{"opId": op()}); code != 409 || errCode(out) != "incomplete" {
		t.Fatalf("finish early: %d %v", code, out)
	}
	put := func(n int, data []byte) (int, map[string]any) {
		return f.send("PUT", fmt.Sprintf("%s/chunks/%d", base, n), data, nil)
	}
	chunk := func(n int) []byte { return zip[n*cb : min(len(zip), (n+1)*cb)] }
	if code, out := put(0, chunk(0)[1:]); code != 422 {
		t.Fatalf("short chunk: %d %v", code, out)
	}
	// last chunk first, then the rest; chunk 0 twice (a lost answer)
	for _, n := range append([]int{chunks - 1}, func() []int {
		var o []int
		for i := 0; i < chunks-1; i++ {
			o = append(o, i)
		}
		return o
	}()...) {
		if code, out := put(n, chunk(n)); code != 200 {
			t.Fatalf("chunk %d: %d %v", n, code, out)
		}
	}
	if code, out := put(0, chunk(0)); code != 200 || out["complete"] != true {
		t.Fatalf("chunk again: %d %v", code, out)
	}
	if code, out := f.do("POST", base+"/finish", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("finish: %d %v", code, out)
	}
	if code, _ := f.do("GET", base, nil); code != 404 {
		t.Fatalf("upload kept after finish: %d", code)
	}
	assertNowhere(t, f, "청크-올리기-시험-청크-올리기-시험-")

	// abort; a wrong digest is refused at the last part
	bad := op()
	if code, out := f.do("POST", "/api/v1/t/shop/build-contexts/worker/zip-uploads", map[string]any{"opId": op(), "length": len(zip), "digest": strings.Repeat("00", 32)}); code != 422 {
		t.Fatalf("zero digest: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/t/shop/build-contexts/worker/zip-uploads", map[string]any{"opId": bad, "length": len(zip), "digest": strings.Repeat("ab", 32)}); opState(t, code, out) != "applied" {
		t.Fatalf("begin bad: %d %v", code, out)
	}
	badBase := "/api/v1/t/shop/build-contexts/worker/zip-uploads/web-" + bad
	for n := 0; n < chunks; n++ {
		code, out := f.send("PUT", fmt.Sprintf("%s/chunks/%d", badBase, n), chunk(n), nil)
		if n < chunks-1 && code != 200 || n == chunks-1 && (code != 422 || errCode(out) != "part-refused") {
			t.Fatalf("bad digest chunk %d: %d %v", n, code, out)
		}
	}
	if code, out := f.do("DELETE", badBase, map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("abort: %d %v", code, out)
	}
	// not a zip: every part is taken, the seal refuses it
	junk := []byte(strings.Repeat("not a zip ", 100))
	js := sha256.Sum256(junk)
	jop := op()
	if code, out := f.do("POST", "/api/v1/t/shop/build-contexts/worker/zip-uploads", map[string]any{"opId": jop, "length": len(junk), "digest": hex.EncodeToString(js[:])}); opState(t, code, out) != "applied" {
		t.Fatalf("begin junk: %d %v", code, out)
	}
	jBase := "/api/v1/t/shop/build-contexts/worker/zip-uploads/web-" + jop
	if code, out := f.send("PUT", jBase+"/chunks/0", junk, nil); code != 200 || out["complete"] != true {
		t.Fatalf("junk chunk: %d %v", code, out)
	}
	if code, out := f.do("POST", jBase+"/finish", map[string]any{"opId": op()}); code != 422 || errCode(out) != "part-refused" {
		t.Fatalf("junk finish: %d %v", code, out)
	}
	if code, _ := f.do("POST", "/api/v1/t/shop/build-contexts/cron/zip-uploads", map[string]any{"opId": op(), "length": 10, "digest": strings.Repeat("ab", 32)}); code != 409 {
		t.Fatalf("inline context: %d", code)
	}
}
