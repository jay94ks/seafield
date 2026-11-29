// SPDX-License-Identifier: Apache-2.0

package registryclient

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// BuildKit adds an attestation manifest per platform to an image index. Its
// config is the OCI empty descriptor with the "{}" blob embedded as data.
func TestAttestationManifestInIndex(t *testing.T) {
	sum := func(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }
	layer := sum([]byte("layer"))
	config := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)
	image := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"%s","size":%d},"layers":[{"mediaType":"application/vnd.oci.image.layer.v1.tar+gzip","digest":"%s","size":5}]}`, sum(config), len(config), layer))
	attestation := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","artifactType":"application/vnd.docker.attestation.manifest.v1+json","config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"%s","size":2,"data":"e30="},"layers":[{"mediaType":"application/vnd.in-toto+json","digest":"%s","size":5}],"subject":{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":%d}}`, sum([]byte("{}")), layer, sum(image), len(image)))
	index := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":%d,"platform":{"architecture":"amd64","os":"linux"}},{"mediaType":"application/vnd.oci.image.manifest.v1+json","digest":"%s","size":%d,"annotations":{"vnd.docker.reference.type":"attestation-manifest"},"platform":{"architecture":"unknown","os":"unknown"}}]}`, sum(image), len(image), sum(attestation), len(attestation)))
	const media = "application/vnd.oci.image.manifest.v1+json"
	bodies := map[string][]byte{sum(image): image, sum(attestation): attestation}
	read := func(digest string) (string, []byte, error) { return media, bodies[digest], nil }
	if _, err := DescribeManifest("docker.io", "moby/buildkit", "v1", "application/vnd.oci.image.index.v1+json", index, read); err != nil {
		t.Fatalf("index with attestation: %v", ErrorDetail(err))
	}
	q := GraphContentQuery{Root: "docker.io/moby/buildkit@" + sum(index), Path: []string{sum(attestation)}, Kind: "manifest"}
	children, err := GraphContentChildren(q, media, attestation)
	if err != nil || len(children) != 2 || children[0].Info.MediaType != "application/vnd.oci.empty.v1+json" {
		t.Fatalf("attestation children %+v: %v", children, err)
	}
	// Embedded data must be exactly the described blob.
	forged := []byte(fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.empty.v1+json","digest":"%s","size":2,"data":"e30="},"layers":[]}`, layer))
	if _, err := DescribeManifest("docker.io", "moby/buildkit", sum(forged), media, forged, nil); err == nil {
		t.Fatal("embedded data that does not match its digest was accepted")
	}
}
