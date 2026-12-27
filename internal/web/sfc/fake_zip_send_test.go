// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"math/rand/v2"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/userauth"
)

func buildZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, k := range sortedKeys(files) {
		fw, err := zw.CreateHeader(&zip.FileHeader{Name: k, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(files[k])
	}
	zw.Close()
	return buf.Bytes()
}

func zipBeginFor(t *testing.T, c Conn, id string) userauth.FolderBuildBegin {
	t.Helper()
	p, err := c.ImageBuilds(ctx, "shop", control.ImageBuildQuery{Part: "contexts", ID: "worker"}, "")
	if err != nil || len(p.Contexts) != 1 {
		t.Fatal(p.Contexts, err)
	}
	return userauth.FolderBuildBegin{Tenant: "shop", ID: id, Context: "worker", Node: p.Contexts[0].Spec.Root.Node}
}

func sendZip(c Conn, q userauth.FolderBuildBegin, data []byte, offset, end int64, commit bool) (userauth.ZIPRangeSent, error) {
	r := userauth.ZIPRange{Size: int64(len(data)), Digest: sha256.Sum256(data), Offset: offset, Length: end - offset, Commit: commit}
	if end > offset {
		r.Data = bytes.NewReader(data[offset:end])
	}
	return c.SendZIPRange(ctx, q, r)
}

func uploadZip(t *testing.T, c Conn, id string, data []byte) [32]byte {
	t.Helper()
	sent, err := sendZip(c, zipBeginFor(t, c, id), data, 0, int64(len(data)), true)
	if err != nil || sent.Saved == nil {
		t.Fatal(sent.Held, err)
	}
	q := control.ImageBuildZIPPublish{Tenant: "shop", Context: "worker", Saved: *sent.Saved}
	if _, res := submit(t, c, ActionPublishBuildZip, sent.Saved.Plan.ContextRevision, q, rootFor(t, c, ActionPublishBuildZip)); res.Code != ResultApplied {
		t.Fatal("publish", res.Code)
	}
	return imagebuild.VersionID(sent.Saved.Fact)
}

func refusalCode(err error) string {
	var refused *userauth.FolderBuildError
	if errors.As(err, &refused) {
		return refused.Code
	}
	return ""
}

func TestContextZIPSendContinuesAndPublishesOnce(t *testing.T) {
	f, _ := newTestFake(t)
	f.SetIdleTimeout(0)
	alice := passwordLogin(t, f, "alice", "alice")
	const mib = imagebuild.FolderPieceBytes
	blob := make([]byte, 2*mib+100)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range blob {
		blob[i] = byte(r.Uint32())
	}
	data := buildZip(t, map[string][]byte{"Dockerfile": []byte("FROM docker.io/library/busybox:1.36\n"), "blob": blob})
	size := int64(len(data))
	q := zipBeginFor(t, alice, "web-one")
	for _, step := range []struct {
		offset, end, held int64
	}{{0, mib + 7, mib}, {0, 0, mib}, {2 * mib, size, mib}, {mib, size, size}} {
		if sent, err := sendZip(alice, q, data, step.offset, step.end, false); err != nil || sent.Held != step.held {
			t.Fatal(step, sent.Held, err)
		}
	}
	first, err := sendZip(alice, q, data, size, size, true)
	if err != nil || first.Saved == nil || !first.Saved.Valid() {
		t.Fatal(err)
	}
	again, err := sendZip(alice, q, data, size, size, true)
	if err != nil || again.Saved.Plan != first.Saved.Plan {
		t.Fatal("repeated commit", err)
	}
	publish := control.ImageBuildZIPPublish{Tenant: "shop", Context: "worker", Saved: *first.Saved}
	for i, want := range []ResultCode{ResultApplied, ResultConditionFailed} {
		if _, res := submit(t, alice, ActionPublishBuildZip, first.Saved.Plan.ContextRevision, publish, rootFor(t, alice, ActionPublishBuildZip)); res.Code != want {
			t.Fatal("publish", i, res.Code)
		}
	}
	other := buildZip(t, map[string][]byte{"Dockerfile": []byte("FROM scratch\n")})
	if _, err := sendZip(alice, q, other, 0, 0, false); refusalCode(err) != "id-used" {
		t.Fatal("another file", err)
	}
	junk := []byte("not a zip")
	if _, err := sendZip(alice, zipBeginFor(t, alice, "web-junk"), junk, 0, int64(len(junk)), true); refusalCode(err) != "bad-zip" {
		t.Fatal("junk", err)
	}
}
