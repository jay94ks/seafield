// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// SIMULATED signed source fact. Real metadata validation only; quorum/Task
// grants and native readiness are not proved.
func TestCheckerSourceTransferMetadataKeepsOriginalProviderAndContent(t *testing.T) {
	provider := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{41}, 32))
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{42}, 32))
	text := []byte("export default async function check() { return { status: \"pass\" }; }\n")
	source := checker.SourceFact{Schema: 1, Cluster: [32]byte{91}, Owner: [32]byte(provider.Public().(ed25519.PublicKey)), Tenant: "tenant", Digest: sha256.Sum256(text), Length: uint64(len(text)), SDK: 1}
	source.Signature = ed25519.Sign(provider, checker.SourceFactBytes(source))
	if source.Verify() != nil {
		t.Fatal("invalid signed fixture")
	}
	q := control.CheckerArtifactRequest{Schema: 1, Tenant: "tenant", Content: source.ContentDigest()}
	p := control.CheckerArtifactPermit{Schema: 1, Tenant: "tenant", Source: source}
	raw, _ := json.Marshal(checkerArtifactMetadata{Schema: 1, Source: &source})
	if checkerArtifactMetadataAllowed(raw, q, p) != nil {
		t.Fatal("exact source metadata")
	}
	if digest, length := checkerArtifactBytes(p); digest != source.Digest || length != source.Length {
		t.Fatal("wire selected other bytes")
	}
	for label, mutate := range map[string]func(*checkerArtifactMetadata){
		"missing": func(m *checkerArtifactMetadata) { m.Source = nil },
		"schema":  func(m *checkerArtifactMetadata) { m.Schema = 2 },
		"different-provider": func(m *checkerArtifactMetadata) {
			m.Source.Owner = [32]byte(other.Public().(ed25519.PublicKey))
			m.Source.Signature = ed25519.Sign(other, checker.SourceFactBytes(*m.Source))
		},
		"different-content": func(m *checkerArtifactMetadata) {
			m.Source.Length++
			m.Source.Signature = ed25519.Sign(provider, checker.SourceFactBytes(*m.Source))
		},
		"unsigned": func(m *checkerArtifactMetadata) { m.Source.Signature = nil },
	} {
		t.Run(label, func(t *testing.T) {
			f := source.Clone()
			m := checkerArtifactMetadata{Schema: 1, Source: &f}
			mutate(&m)
			raw, _ := json.Marshal(m)
			if checkerArtifactMetadataAllowed(raw, q, p) == nil {
				t.Fatal("changed transfer metadata")
			}
		})
	}
	q.Tenant = "other"
	if checkerArtifactMetadataAllowed(raw, q, control.CheckerArtifactPermit{Schema: 1, Tenant: "other", Source: source}) == nil {
		t.Fatal("cross-tenant source transfer")
	}
}
