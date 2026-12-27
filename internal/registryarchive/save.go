// SPDX-License-Identifier: Apache-2.0

package registryarchive

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/klauspost/compress/gzip"
)

// One image of a `docker save` stream, as blobs and a manifest ready to push.
//
// Condition to keep: the same layer content gives the same compressed bytes in
// every sfcli build, or a blob the registry already has is sent again. So the
// compressor is the module's pinned one (not the Go toolchain's), at a fixed
// level, with an empty gzip header, and a test holds its output to a fixed
// digest.

// pushCompression is that fixed level.
const pushCompression = gzip.BestSpeed

const (
	saveManifestBytes = 4 << 20
	saveEntries       = 100000
)

// SaveBlob is one blob of the image.
type SaveBlob struct {
	Digest string
	Size   int64
	open   func() io.ReadCloser
}

// Open returns the blob's Size bytes; every call reads them again.
func (b SaveBlob) Open() io.ReadCloser { return b.open() }

// SaveImage is what one push sends: the blobs (the config first, then the
// layers, each digest once), then the manifest.
type SaveImage struct {
	Platform  string
	Blobs     []SaveBlob
	Manifest  []byte
	MediaType types.MediaType
	Digest    string
}

type saveEntry struct {
	offset, size int64
	link         string
}

type saveTar struct {
	r       io.ReaderAt
	entries map[string]saveEntry
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// indexSave records where each file of the tar lies.
func indexSave(r io.ReaderAt, size int64) (saveTar, error) {
	t := saveTar{r: r, entries: map[string]saveEntry{}}
	// The tar reader reads nothing ahead, so the count after Next is where
	// that entry's bytes start.
	count := &countingReader{r: io.NewSectionReader(r, 0, size)}
	tr := tar.NewReader(count)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return t, nil
		}
		if err != nil {
			return t, fmt.Errorf("the engine's image archive is broken: %w", err)
		}
		if len(t.entries) >= saveEntries {
			return t, errors.New("the engine's image archive holds too many files")
		}
		name := path.Clean(h.Name)
		switch h.Typeflag {
		case tar.TypeReg:
			if h.Size < 0 || h.Size > size-count.n {
				return t, fmt.Errorf("the engine's image archive ends inside %s", name)
			}
			t.entries[name] = saveEntry{offset: count.n, size: h.Size}
		case tar.TypeSymlink:
			t.entries[name] = saveEntry{link: path.Join(path.Dir(name), h.Linkname)}
		case tar.TypeLink:
			t.entries[name] = saveEntry{link: path.Clean(h.Linkname)}
		}
	}
}

// file follows links to the bytes of name.
func (t saveTar) file(name string) (*io.SectionReader, error) {
	at := path.Clean(name)
	for range 16 {
		e, ok := t.entries[at]
		if !ok {
			break
		}
		if e.link == "" {
			return io.NewSectionReader(t.r, e.offset, e.size), nil
		}
		at = e.link
	}
	return nil, fmt.Errorf("the engine's image archive has no file %s", name)
}

func (t saveTar) read(name string) ([]byte, error) {
	f, err := t.file(name)
	if err != nil {
		return nil, err
	}
	if f.Size() > saveManifestBytes {
		return nil, fmt.Errorf("%s of the image archive is %d bytes; at most %d are read", name, f.Size(), saveManifestBytes)
	}
	return io.ReadAll(f)
}

// compressed reads r through the fixed compressor.
func compressed(r io.Reader) io.ReadCloser {
	pr, pw := io.Pipe()
	go func() {
		out := bufio.NewWriterSize(pw, 128<<10)
		z, err := gzip.NewWriterLevel(out, pushCompression)
		if err == nil {
			// Fixed pieces: the output does not depend on how r splits its reads.
			_, err = io.CopyBuffer(struct{ io.Writer }{z}, struct{ io.Reader }{r}, make([]byte, 64<<10))
			if err == nil {
				err = z.Close()
			}
			if err == nil {
				err = out.Flush()
			}
		}
		_ = pw.CloseWithError(err)
	}()
	return pr
}

func digestOf(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	return fmt.Sprintf("sha256:%x", h.Sum(nil)), n, err
}

// layerBlob reads one layer: a layer the engine already compressed is sent as
// it is, any other is compressed here. diffID is the digest of the
// uncompressed bytes that the image's config states.
func (t saveTar) layerBlob(name, diffID string) (SaveBlob, bool, error) {
	f, err := t.file(name)
	if err != nil {
		return SaveBlob{}, false, err
	}
	var magic [4]byte
	n, err := f.ReadAt(magic[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return SaveBlob{}, false, err
	}
	all := func() *io.SectionReader { return io.NewSectionReader(f, 0, f.Size()) }
	gz := n >= 2 && magic[0] == 0x1f && magic[1] == 0x8b
	zstd := n == 4 && bytes.Equal(magic[:], []byte{0x28, 0xb5, 0x2f, 0xfd})
	if gz || zstd {
		digest, size, err := digestOf(all())
		return SaveBlob{Digest: digest, Size: size, open: func() io.ReadCloser { return io.NopCloser(all()) }}, zstd, err
	}
	plain := sha256.New()
	stream := compressed(io.TeeReader(all(), plain))
	digest, size, err := digestOf(stream)
	_ = stream.Close()
	if err != nil {
		return SaveBlob{}, false, err
	}
	if got := fmt.Sprintf("sha256:%x", plain.Sum(nil)); got != diffID {
		return SaveBlob{}, false, fmt.Errorf("layer %s of the image archive is %s, but the image says %s", name, got, diffID)
	}
	return SaveBlob{Digest: digest, Size: size, open: func() io.ReadCloser { return compressed(all()) }}, false, nil
}

// ReadSave reads a `docker save` archive of exactly one image. r must stay
// open while the image's blobs are read. Every layer is read once here, to
// learn its digest and size.
func ReadSave(r io.ReaderAt, size int64) (*SaveImage, error) {
	t, err := indexSave(r, size)
	if err != nil {
		return nil, err
	}
	raw, err := t.read("manifest.json")
	if err != nil {
		return nil, err
	}
	var images []struct {
		Config   string
		RepoTags []string
		Layers   []string
	}
	if err = json.Unmarshal(raw, &images); err != nil {
		return nil, fmt.Errorf("manifest.json of the image archive: %w", err)
	}
	if len(images) != 1 {
		var tags []string
		for _, i := range images {
			tags = append(tags, strings.Join(i.RepoTags, " "))
		}
		return nil, fmt.Errorf("the engine gave %d images (%s); one push sends one", len(images), strings.Join(tags, ", "))
	}
	config, err := t.read(images[0].Config)
	if err != nil {
		return nil, err
	}
	var facts struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
		Variant      string `json:"variant"`
		RootFS       struct {
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
	}
	if err = json.Unmarshal(config, &facts); err != nil {
		return nil, fmt.Errorf("the image's config: %w", err)
	}
	if len(facts.RootFS.DiffIDs) != len(images[0].Layers) {
		return nil, fmt.Errorf("the image's config names %d layers and the archive holds %d", len(facts.RootFS.DiffIDs), len(images[0].Layers))
	}
	out := &SaveImage{Platform: facts.OS + "/" + facts.Architecture}
	if facts.Variant != "" {
		out.Platform += "/" + facts.Variant
	}
	var layers []SaveBlob
	anyZstd := false
	var zstds []bool
	for i, name := range images[0].Layers {
		blob, zstd, err := t.layerBlob(name, facts.RootFS.DiffIDs[i])
		if err != nil {
			return nil, err
		}
		layers, zstds, anyZstd = append(layers, blob), append(zstds, zstd), anyZstd || zstd
	}
	// A zstd layer has no Docker media type, so such an image gets an OCI manifest.
	manifestType, configType, layerType := types.DockerManifestSchema2, types.DockerConfigJSON, types.DockerLayer
	if anyZstd {
		manifestType, configType, layerType = types.OCIManifestSchema1, types.OCIConfigJSON, types.OCILayer
	}
	describe := func(b SaveBlob, mt types.MediaType) (v1.Descriptor, error) {
		hash, err := v1.NewHash(b.Digest)
		return v1.Descriptor{MediaType: mt, Size: b.Size, Digest: hash}, err
	}
	configDigest, configSize, err := digestOf(bytes.NewReader(config))
	if err != nil {
		return nil, err
	}
	configBlob := SaveBlob{Digest: configDigest, Size: configSize, open: func() io.ReadCloser { return io.NopCloser(bytes.NewReader(config)) }}
	manifest := v1.Manifest{SchemaVersion: 2, MediaType: manifestType}
	if manifest.Config, err = describe(configBlob, configType); err != nil {
		return nil, err
	}
	out.Blobs = []SaveBlob{configBlob}
	seen := map[string]bool{configDigest: true}
	for i, b := range layers {
		mt := layerType
		if zstds[i] {
			mt = types.OCILayerZStd
		}
		d, err := describe(b, mt)
		if err != nil {
			return nil, err
		}
		manifest.Layers = append(manifest.Layers, d)
		if !seen[b.Digest] {
			seen[b.Digest] = true
			out.Blobs = append(out.Blobs, b)
		}
	}
	if out.Manifest, err = json.Marshal(manifest); err != nil {
		return nil, err
	}
	out.MediaType = manifestType
	out.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256(out.Manifest))
	return out, nil
}
