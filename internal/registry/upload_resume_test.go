// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"context"
	"encoding/pem"
	"io"
	"log"
	"math/rand"
	"net"
	"net/http/httptest"
	"testing"

	oci "github.com/google/go-containerregistry/pkg/registry"
	"github.com/jay94ks/seafield/internal/registryclient"
)

// failAfter yields n bytes of r and then fails, as a link that drops.
type failAfter struct {
	r io.Reader
	n int
}

func (f *failAfter) Read(p []byte) (int, error) {
	if f.n <= 0 {
		return 0, io.ErrClosedPipe
	}
	n, err := f.r.Read(p[:min(len(p), f.n)])
	f.n -= n
	return n, err
}

// The client's resumable upload against the built-in upload store: an
// interrupted blob keeps its whole pieces and continues there, a finished
// one is the blob, and bytes that are not the digest's are dropped.
func TestResumableUploadThroughTheUploadStore(t *testing.T) {
	const piece = registryclient.UploadPiece
	f := newBlobFixture(t, BlobLimits{BlobBytes: 4 * piece, TotalBytes: 8 * piece, Records: 64})
	server := httptest.NewTLSServer(oci.New(oci.WithBlobHandler(f.b), oci.WithUploadStore(f.b), oci.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	a, err := registryclient.NewRenewingAt("example.com:"+port, server.Listener.Addr().String(), []byte("alice"), ca, func() ([]byte, error) { return []byte("grant"), nil })
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	blob := make([]byte, 2*piece+100)
	rand.New(rand.NewSource(1)).Read(blob)
	digest, size := blobDigest(blob), int64(len(blob))

	id, offset, err := a.OpenUpload(ctx, "team/app", "", size)
	if err != nil || offset != 0 {
		t.Fatal(offset, err)
	}
	if err = a.FinishUpload(ctx, "team/app", id, digest, 0, size, &failAfter{r: bytes.NewReader(blob), n: piece + 1000}); err == nil {
		t.Fatal("interrupted upload succeeded")
	}
	// The server may still be undoing the cut piece.
	var again string
	for range 100 {
		again, offset, err = a.OpenUpload(ctx, "team/app", id, size)
		if err == nil && offset == piece {
			break
		}
	}
	if err != nil || again != id || offset != piece {
		t.Fatal(again, offset, err)
	}
	// Asked for a blob shorter than what is there, the upload is of other
	// bytes: it is dropped and a new one starts.
	// It is left behind while a request still holds it.
	f.b.mu.Lock()
	f.b.busy[id] = true
	f.b.mu.Unlock()
	short, held, err := a.OpenUpload(ctx, "team/app", id, piece-1)
	if err != nil || short == id || held != 0 {
		t.Fatal(short, held, err)
	}
	f.b.mu.Lock()
	delete(f.b.busy, id)
	f.b.mu.Unlock()
	short, held, err = a.OpenUpload(ctx, "team/app", id, piece-1)
	if err != nil || short == id || held != 0 {
		t.Fatal(short, held, err)
	}
	if id, offset, err = a.OpenUpload(ctx, "team/app", "", size); err != nil {
		t.Fatal(err)
	}
	if err = a.FinishUpload(ctx, "team/app", id, digest, 0, size, &failAfter{r: bytes.NewReader(blob), n: piece + 1000}); err == nil {
		t.Fatal("interrupted upload succeeded")
	}
	for range 100 {
		if again, offset, err = a.OpenUpload(ctx, "team/app", id, size); err == nil && offset == piece {
			break
		}
	}
	if err != nil || again != id || offset != piece {
		t.Fatal(again, offset, err)
	}
	if err = a.FinishUpload(ctx, "team/app", id, digest, offset, size, bytes.NewReader(blob[offset:])); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := a.HaveBlob(ctx, "team/app", digest); err != nil || !ok || got != size {
		t.Fatal(got, ok, err)
	}

	// An upload the registry no longer has starts anew.
	gone, offset, err := a.OpenUpload(ctx, "team/app", "00000000000000000000000000000000", size)
	if err != nil || offset != 0 || gone == "00000000000000000000000000000000" {
		t.Fatal(gone, offset, err)
	}
	other := []byte("not these bytes")
	if err = a.FinishUpload(ctx, "team/app", gone, blobDigest([]byte("other bytes!!!!")), 0, int64(len(other)), bytes.NewReader(other)); err == nil {
		t.Fatal("wrong bytes committed")
	}
	if next, _, err := a.OpenUpload(ctx, "team/app", gone, size); err != nil || next == gone {
		t.Fatal("the refused upload is still there", next, err)
	}
}

// The record limit reaches the pushing client as its own result code.
func TestRecordLimitReachesTheClient(t *testing.T) {
	f := newBlobFixture(t, BlobLimits{BlobBytes: 1024, TotalBytes: 4096, Records: 1})
	server := httptest.NewTLSServer(oci.New(oci.WithBlobHandler(f.b), oci.WithUploadStore(f.b), oci.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	a, err := registryclient.NewRenewingAt("example.com:"+port, server.Listener.Addr().String(), []byte("alice"), ca, func() ([]byte, error) { return []byte("grant"), nil })
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	ctx := context.Background()
	if _, _, err = a.OpenUpload(ctx, "team/app", "", 10); err != nil {
		t.Fatal(err)
	}
	if _, _, err = a.OpenUpload(ctx, "team/app", "", 10); registryclient.ResultCode(err) != "RECORDS_FULL" {
		t.Fatal("resumable:", err)
	}
	blob := []byte("layer")
	if err = a.PutBlob(ctx, "team/app", blobDigest(blob), int64(len(blob)), bytes.NewReader(blob)); registryclient.ResultCode(err) != "RECORDS_FULL" {
		t.Fatal("whole:", err)
	}
}
