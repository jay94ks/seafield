// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"testing"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/jay94ks/seafield/internal/registryclient"
)

// Docker 29's default build pushes an index with a provenance attestation
// manifest (platform unknown/unknown). That manifest's config is the OCI
// empty descriptor with embedded data, and it is pushed before its subject.
func TestRegistryHandlerAcceptsDockerAttestationManifests(t *testing.T) {
	ctx := context.Background()
	s, err := OpenStore(ctx, privateRegistryRoot(t), metadataScope("alpha"), MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, smallBlobLimits())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	h, err := s.Handler(ctx, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	config := storeBlob(t, s, "team/app", []byte(`{"architecture":"amd64","os":"linux"}`))
	layer := storeBlob(t, s, "team/app", []byte("layer"))
	layer.MediaType = types.OCILayer
	image := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, Config: config, Layers: []v1.Descriptor{layer}}
	imageRaw, _ := json.Marshal(image)
	imageDigest, _ := v1.NewHash(blobDigest(imageRaw))
	subject := v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: imageDigest, Size: int64(len(imageRaw))}

	empty := storeBlob(t, s, "team/app", []byte("{}"))
	empty.MediaType, empty.Data = "application/vnd.oci.empty.v1+json", []byte("{}")
	statement := storeBlob(t, s, "team/app", []byte(`{"_type":"https://in-toto.io/Statement/v0.1"}`))
	statement.MediaType = "application/vnd.in-toto+json"
	attestation := v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, Config: empty, Layers: []v1.Descriptor{statement}, Subject: &subject}

	// Embedded data must be the bytes it names.
	wrong := attestation
	wrong.Config.Data = []byte("[]")
	putHandlerManifest(t, h, "team/app", "sha256:"+mustDigest(t, wrong), wrong, types.OCIManifestSchema1, 400)
	// A present subject must still match.
	mismatched := attestation
	bad := subject
	bad.Size++
	mismatched.Subject = &bad
	// The referrer comes first, as Docker pushes it.
	attRaw := putHandlerManifest(t, h, "team/app", "sha256:"+mustDigest(t, attestation), attestation, types.OCIManifestSchema1, 201)
	putHandlerManifest(t, h, "team/app", "sha256:"+mustDigest(t, image), image, types.OCIManifestSchema1, 201)
	putHandlerManifest(t, h, "team/app", "sha256:"+mustDigest(t, mismatched), mismatched, types.OCIManifestSchema1, 400)

	attDigest, _ := v1.NewHash(blobDigest(attRaw))
	index := v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: []v1.Descriptor{
		{MediaType: types.OCIManifestSchema1, Digest: imageDigest, Size: int64(len(imageRaw)), Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}},
		{MediaType: types.OCIManifestSchema1, Digest: attDigest, Size: int64(len(attRaw)), Platform: &v1.Platform{OS: "unknown", Architecture: "unknown"}, Annotations: map[string]string{"vnd.docker.reference.type": "attestation-manifest", "vnd.docker.reference.digest": imageDigest.String()}},
	}}
	putHandlerManifest(t, h, "team/app", "v1", index, types.OCIImageIndex, 201)
	if _, err = s.Metadata.GetManifest(ctx, "team/app", "v1"); err != nil {
		t.Fatal("index", err)
	}

	// A referrer whose subject never arrives does not break prune.
	orphan := attestation
	ghost := subject
	ghost.Digest, _ = v1.NewHash("sha256:" + mustDigest(t, "never pushed"))
	orphan.Subject = &ghost
	putHandlerManifest(t, h, "team/app", "orphan", orphan, types.OCIManifestSchema1, 201)
	if preview, err := s.PrunePreview(ctx, "registry.example", registryclient.PruneConditions{GC: true}, nil); err != nil || !preview.Valid() {
		t.Fatal("prune with a missing subject", preview, err)
	}
}

func mustDigest(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return blobDigest(raw)[len("sha256:"):]
}
