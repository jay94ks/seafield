// SPDX-License-Identifier: Apache-2.0

package registryarchive

import (
	"archive/tar"
	"bytes"
	stdgzip "compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"strings"
	"testing"
	"testing/iotest"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// sample is a fixed layer: runs that repeat and bytes that do not, over
// several compressor blocks.
func sample() []byte {
	r := rand.New(rand.NewSource(1))
	var b bytes.Buffer
	for b.Len() < 1<<20 {
		piece := make([]byte, 1+r.Intn(300))
		r.Read(piece)
		b.Write(piece)
		b.WriteString(strings.Repeat("/usr/lib/seafield ", r.Intn(20)))
	}
	return b.Bytes()[:1<<20]
}

func sum(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

// The bytes a layer compresses to must not change between sfcli builds: a
// changed compressor makes every push send every layer again.
func TestSaveCompressionIsFixed(t *testing.T) {
	const want = "sha256:1383484f6bdd79db30f56b7f26f3424667ddf98f483f5eda05775a9e074fdbf4"
	for _, r := range []io.Reader{bytes.NewReader(sample()), iotest.HalfReader(bytes.NewReader(sample())), iotest.DataErrReader(bytes.NewReader(sample()))} {
		digest, size, err := digestOf(compressed(r))
		if err != nil || digest != want {
			t.Fatal(digest, size, err)
		}
	}
}

type saveFile struct {
	name, link string
	body       []byte
}

func saveArchive(t *testing.T, files ...saveFile) *bytes.Reader {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, f := range files {
		h := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
		if f.link != "" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, f.link, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(f.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(b.Bytes())
}

func saveDocuments(diffIDs []string, layers []string) []saveFile {
	config, _ := json.Marshal(map[string]any{"os": "linux", "architecture": "arm64", "variant": "v8", "rootfs": map[string]any{"type": "layers", "diff_ids": diffIDs}})
	manifest, _ := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{"app:1"}, "Layers": layers}})
	return []saveFile{{name: "config.json", body: config}, {name: "manifest.json", body: manifest}}
}

func TestReadSave(t *testing.T) {
	plain := sample()
	var z bytes.Buffer
	w := stdgzip.NewWriter(&z)
	w.Write([]byte("already compressed by the engine"))
	w.Close()
	gz := z.Bytes()
	// A plain layer, the same layer again through a link, and a layer the
	// engine stored compressed.
	files := append(saveDocuments([]string{sum(plain), sum(plain), sum([]byte("already compressed by the engine"))}, []string{"a/layer.tar", "b/layer.tar", "blobs/sha256/x"}),
		saveFile{name: "a/layer.tar", body: plain}, saveFile{name: "b/layer.tar", link: "../a/layer.tar"}, saveFile{name: "blobs/sha256/x", body: gz})
	r := saveArchive(t, files...)
	image, err := ReadSave(r, r.Size())
	if err != nil {
		t.Fatal(err)
	}
	if image.Platform != "linux/arm64/v8" || image.MediaType != types.DockerManifestSchema2 || image.Digest != sum(image.Manifest) {
		t.Fatal(image.Platform, image.MediaType, image.Digest)
	}
	var m v1.Manifest
	if err = json.Unmarshal(image.Manifest, &m); err != nil || len(m.Layers) != 3 || len(image.Blobs) != 3 {
		t.Fatal(err, len(m.Layers), len(image.Blobs))
	}
	if m.Layers[0].Digest != m.Layers[1].Digest || m.Layers[2].Digest.String() != sum(gz) || m.Config.Digest.String() != image.Blobs[0].Digest {
		t.Fatal(string(image.Manifest))
	}
	for _, b := range image.Blobs {
		for range 2 { // every Open reads the blob from its start
			digest, size, err := digestOf(b.Open())
			if err != nil || digest != b.Digest || size != b.Size {
				t.Fatal(b.Digest, digest, size, err)
			}
		}
	}
	z2, err := stdgzip.NewReader(image.Blobs[1].Open())
	if err != nil {
		t.Fatal(err)
	}
	if back, err := io.ReadAll(z2); err != nil || !bytes.Equal(back, plain) {
		t.Fatal("layer does not decompress to the original", err)
	}
}

func TestReadSaveZstdLayerMakesOCIManifest(t *testing.T) {
	layer := []byte{0x28, 0xb5, 0x2f, 0xfd, 1, 2, 3}
	files := append(saveDocuments([]string{sum([]byte("x"))}, []string{"l"}), saveFile{name: "l", body: layer})
	r := saveArchive(t, files...)
	image, err := ReadSave(r, r.Size())
	if err != nil {
		t.Fatal(err)
	}
	var m v1.Manifest
	if err = json.Unmarshal(image.Manifest, &m); err != nil || image.MediaType != types.OCIManifestSchema1 || m.Layers[0].MediaType != types.OCILayerZStd || m.Config.MediaType != types.OCIConfigJSON {
		t.Fatal(err, string(image.Manifest))
	}
}

func TestReadSaveRefusals(t *testing.T) {
	two, _ := json.Marshal([]map[string]any{{"RepoTags": []string{"a:1"}}, {"RepoTags": []string{"a:2"}}})
	cut := saveArchive(t, append(saveDocuments([]string{sum([]byte("x"))}, []string{"l"}), saveFile{name: "l", body: make([]byte, 4096)})...)
	for name, c := range map[string]struct {
		r    *bytes.Reader
		size int64
		want string
	}{
		"other bytes":   {r: saveArchive(t, append(saveDocuments([]string{sum([]byte("x"))}, []string{"l"}), saveFile{name: "l", body: []byte("y")})...), want: "but the image says"},
		"missing layer": {r: saveArchive(t, saveDocuments([]string{sum([]byte("x"))}, []string{"l"})...), want: "has no file l"},
		"link loop":     {r: saveArchive(t, append(saveDocuments([]string{sum([]byte("x"))}, []string{"l"}), saveFile{name: "l", link: "l"})...), want: "has no file l"},
		"two images":    {r: saveArchive(t, saveFile{name: "manifest.json", body: two}), want: "2 images"},
		"cut off":       {r: cut, size: cut.Size() - 3000, want: "ends inside"},
	} {
		if c.size == 0 {
			c.size = c.r.Size()
		}
		if _, err := ReadSave(c.r, c.size); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Error(name, err)
		}
	}
}
