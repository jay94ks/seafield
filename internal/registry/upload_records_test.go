// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
)

// Canceled uploads and second uploads of a blob do not use up the record
// limit, and the refusal at the limit says what it is and what to do.
func TestUploadRecordsDoNotPileUp(t *testing.T) {
	f := newBlobFixture(t, BlobLimits{BlobBytes: 1024, TotalBytes: 4096, Records: 8})
	ctx := context.Background()
	data := []byte("layer")
	push := func(data []byte) {
		t.Helper()
		u := appendFixtureBlob(t, f, "team/app", data)
		if _, err := f.b.Commit(ctx, "team/app", u.ID, blobDigest(data)); err != nil {
			t.Fatal(err)
		}
	}
	for range 20 {
		u, err := f.b.Begin(ctx, "team/app")
		if err != nil {
			t.Fatal(err)
		}
		if err = f.b.Cancel(ctx, "team/app", u.ID); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.b.uploads) != 0 {
		t.Fatal("canceled records kept", len(f.b.uploads))
	}
	// A record an earlier build kept goes with the next cleaning.
	old := uploadRecord{Schema: 1, Repo: "team/app", ID: strings.Repeat("a", 32), Phase: "canceled"}
	if err := f.b.writeUpload(old); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		push(data)
	}
	if len(f.b.blobs) != 1 || len(f.b.uploads) >= 6 {
		t.Fatal("records piled up", len(f.b.uploads), len(f.b.blobs))
	}
	f.reopen(t)
	if _, err := f.b.Stat(ctx, "team/app", v1.Hash{Algorithm: "sha256", Hex: strings.TrimPrefix(blobDigest(data), "sha256:")}); err != nil {
		t.Fatal(err)
	}
	// Distinct blobs keep two records each until the limit refuses.
	var err error
	for i := 0; i < 8 && err == nil; i++ {
		var u = []byte{byte('0' + i)}
		upload, e := f.b.Begin(ctx, "team/app")
		if err = e; err != nil {
			break
		}
		if _, err = f.b.Append(ctx, "team/app", upload.ID, 0, 1, bytes.NewReader(u)); err == nil {
			_, err = f.b.Commit(ctx, "team/app", upload.ID, blobDigest(u))
		}
	}
	if !errors.Is(err, ErrStorage) || !strings.Contains(err.Error(), "its limit is 8") || !strings.Contains(err.Error(), "about 4 blobs") || !strings.Contains(err.Error(), "registry gc") {
		t.Fatal(err)
	}
}
