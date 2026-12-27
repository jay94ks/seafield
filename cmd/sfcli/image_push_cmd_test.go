// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/registryarchive"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestImagePushNames(t *testing.T) {
	for image, want := range map[string][3]string{
		"app":                             {"app:latest", "app", "latest"},
		"team/app:v2":                     {"team/app:v2", "team/app", "v2"},
		"docker.io/library/nginx:1.27":    {"docker.io/library/nginx:1.27", "nginx", "1.27"},
		"ghcr.io/team/app":                {"ghcr.io/team/app:latest", "team/app", "latest"},
		"localhost:5000/team/app":         {"localhost:5000/team/app:latest", "team/app", "latest"},
		"reg.example.com:5443/shop/web:3": {"reg.example.com:5443/shop/web:3", "shop/web", "3"},
	} {
		ref, repository, tag, err := localImage(image)
		if err != nil || [3]string{ref, repository, tag} != want {
			t.Error(image, ref, repository, tag, err)
		}
	}
	for _, image := range []string{"", "app@sha256:00", "sha256:00", "app:", "app:-x"} {
		if _, _, _, err := localImage(image); err == nil {
			t.Error(image, "accepted")
		}
	}
}

func TestImagePushHelp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out, diagnostic bytes.Buffer
	if code := run([]string{"image", "push", "--help"}, &out, &diagnostic); code != 0 || !strings.Contains(out.String(), "--registry") {
		t.Fatal(code, out.String(), diagnostic.String())
	}
}

type brokenPusher struct{ imagePusher }

func (brokenPusher) Have(string) (bool, error) { return false, errors.New("link down") }

// heldPusher holds blobs as a registry does and records what was sent.
type heldPusher struct {
	held      map[string]bool
	sent      []string
	manifests []string
	asked     []string
	kept      int64
	cut       bool
}

func (p *heldPusher) Have(digest string) (bool, error) { return p.held[digest], nil }
func (p *heldPusher) PutBlob(digest string, size int64, body io.Reader) error {
	n, err := io.Copy(io.Discard, body)
	if err != nil || n != size {
		return fmt.Errorf("%d of %d bytes: %w", n, size, err)
	}
	p.held[digest], p.sent = true, append(p.sent, digest)
	return nil
}
func (p *heldPusher) PutManifest(ref, _ string, raw []byte) (string, error) {
	p.manifests = append(p.manifests, ref)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw)), nil
}
func (p *heldPusher) Close() error    { return nil }
func (p *heldPusher) Resumable() bool { return true }
func (p *heldPusher) OpenUpload(_ string, _ int64, id string) (string, int64, error) {
	p.asked = append(p.asked, id)
	return strings.Repeat("a", 32), p.kept, nil
}
func (p *heldPusher) FinishUpload(_, digest string, offset, size int64, body io.Reader) error {
	if p.cut {
		return errors.New("link down")
	}
	n, err := io.Copy(io.Discard, body)
	if err != nil || n != size-offset {
		return fmt.Errorf("%d of %d bytes: %w", n, size-offset, err)
	}
	p.held[digest], p.sent = true, append(p.sent, digest)
	return nil
}

func testImage(t *testing.T) *registryarchive.SaveImage { return layerImage(t, []byte("one layer")) }

func layerImage(t *testing.T, layer []byte) *registryarchive.SaveImage {
	t.Helper()
	config := fmt.Sprintf(`{"os":"linux","architecture":"amd64","rootfs":{"diff_ids":["sha256:%x"]}}`, sha256.Sum256(layer))
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for name, body := range map[string]string{"manifest.json": `[{"Config":"c","Layers":["l"]}]`, "c": config, "l": string(layer)} {
		if err := w.WriteHeader(&tar.Header{Name: name, Size: int64(len(body)), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := registryarchive.ReadSave(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return image
}

// A second run after an interruption sends only what is not there yet.
func TestSendImageSkipsStoredBlobs(t *testing.T) {
	image := testImage(t)
	p := &heldPusher{held: map[string]bool{image.Blobs[0].Digest: true}}
	var progress bytes.Buffer
	if err := sendImage(p, image, "v1", uploadNotes{dir: t.TempDir()}, &progress); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 1 || p.sent[0] != image.Blobs[1].Digest || len(p.manifests) != 1 || !strings.Contains(progress.String(), "already there") {
		t.Fatal(p.sent, p.manifests, progress.String())
	}
}

func TestSendImageStopsAtTheFirstFailure(t *testing.T) {
	image := testImage(t)
	if err := sendImage(brokenPusher{}, image, "v1", uploadNotes{dir: t.TempDir()}, io.Discard); err == nil || !strings.Contains(err.Error(), "link down") {
		t.Fatal(err)
	}
}

// An interrupted large blob is continued: its upload is noted before the
// bytes go, and the next run sends only what the registry lacks.
func TestSendBlobContinuesAnUpload(t *testing.T) {
	layer := make([]byte, registryclient.UploadPiece+100)
	rand.New(rand.NewSource(1)).Read(layer)
	image := layerImage(t, layer)
	blob := image.Blobs[1]
	notes := uploadNotes{dir: t.TempDir(), scope: "registry.test/shop/web"}
	p := &heldPusher{held: map[string]bool{}, cut: true}
	body := blob.Open()
	defer body.Close()
	if err := sendBlob(p, blob, body, notes, io.Discard); err == nil {
		t.Fatal("interrupted upload succeeded")
	}
	if notes.read(blob.Digest) != strings.Repeat("a", 32) {
		t.Fatal("upload not noted")
	}
	p.cut, p.kept = false, registryclient.UploadPiece
	again := blob.Open()
	defer again.Close()
	var progress bytes.Buffer
	if err := sendBlob(p, blob, again, notes, &progress); err != nil {
		t.Fatal(err)
	}
	if len(p.asked) != 2 || p.asked[1] != strings.Repeat("a", 32) || !strings.Contains(progress.String(), "from 32MiB") || notes.read(blob.Digest) != "" {
		t.Fatal(p.asked, progress.String())
	}
}

func TestImagePushSaysWhenTheRegistryIsFull(t *testing.T) {
	full := &userauth.Error{Code: "failed", Cause: errors.New("registry RECORDS_FULL")}
	if got := pushFailed(fmt.Errorf("blob x: %w", full), "main").Error(); !strings.Contains(got, "sfcli registry gc main") || strings.Contains(got, "run the same command again") {
		t.Fatal(got)
	}
	if got := pushFailed(errors.New("link down"), "main").Error(); !strings.Contains(got, "run the same command again") {
		t.Fatal(got)
	}
}
