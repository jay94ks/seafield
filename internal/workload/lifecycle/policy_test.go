// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"testing"
)

func sourcePolicy() TenantPolicy {
	return TenantPolicy{Tenant: "tenant", Revision: 1, Enabled: true, SourceBytes: MaxScriptBytes,
		Execution: ExecutionPolicy{MaxConcurrent: 1, TimeoutMS: 5000, MemoryBytes: 32 << 20, OutputBytes: 4096, ProbeBytes: 4096, Capabilities: []string{"file"}}}
}

func signedSource(seed byte, text string) SourceFact {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32))
	fact := SourceFact{Schema: 1, Cluster: [32]byte{1}, Owner: [32]byte(key.Public().(ed25519.PublicKey)), Tenant: "tenant", SDK: 1, Digest: sha256.Sum256([]byte(text)), Length: uint64(len(text))}
	fact.Signature = ed25519.Sign(key, SourceFactBytes(fact))
	return fact
}

func TestCheckerSourceFactBindsSDKWithoutProviderSpecificCacheIdentity(t *testing.T) {
	const source = "export default async function check() {}\n"
	f := signedSource(11, source)
	otherProvider := signedSource(12, source)
	if f.Verify() != nil || otherProvider.Verify() != nil || f.ContentDigest() != otherProvider.ContentDigest() || f.ContentDigest() != inlineContentDigest(source) {
		t.Fatal("inline/named or provider-independent content identity diverged")
	}
	copy := f.Clone()
	copy.Signature[0] ^= 1
	if f.Verify() != nil || copy.Verify() == nil {
		t.Fatal("source copy aliases signature")
	}
	for _, corrupt := range []func(*SourceFact){
		func(f *SourceFact) { f.Tenant = "other" },
		func(f *SourceFact) { f.SDK = 2 },
		func(f *SourceFact) { f.Length++ },
		func(f *SourceFact) { f.Cluster[0]++ },
		func(f *SourceFact) { f.Digest[0]++ },
	} {
		copy := f.Clone()
		corrupt(&copy)
		if copy.Verify() == nil {
			t.Fatal("fact mutation kept original signature valid")
		}
	}
}

func TestCheckerPolicyBoundsSourceAndOwnsCapabilities(t *testing.T) {
	p := sourcePolicy()
	f := signedSource(11, "export default async function check() {}\n")
	if p.Validate() != nil || !p.AllowsSource(f) {
		t.Fatal("valid policy rejected")
	}
	p.SourceBytes = f.Length - 1
	if p.AllowsSource(f) {
		t.Fatal("source over the policy size admitted")
	}
	for _, bad := range []func(*TenantPolicy){
		func(p *TenantPolicy) { p.SourceBytes = 0 },
		func(p *TenantPolicy) { p.SourceBytes = MaxScriptBytes + 1 },
		func(p *TenantPolicy) { p.Execution.MemoryBytes = 1 << 20 },
		func(p *TenantPolicy) { p.Execution.TimeoutMS = 0 },
		func(p *TenantPolicy) { p.Execution.Capabilities = []string{"shell"} },
		func(p *TenantPolicy) { p.Execution.Capabilities = nil },
	} {
		q := sourcePolicy()
		bad(&q)
		if q.Validate() == nil {
			t.Fatal("invalid policy accepted", q)
		}
	}
	p = sourcePolicy()
	copy := p.Clone()
	copy.Execution.Capabilities[0] = "exec"
	if p.Execution.Capabilities[0] != "file" {
		t.Fatal("policy mutation reached original")
	}
	p.Enabled = false
	if p.AllowsSource(f) {
		t.Fatal("disabled policy admitted new source")
	}
}

func TestCheckerUploadFactIsOptionalSignedAndIndependentOfContentIdentity(t *testing.T) {
	original := signedSource(11, "package checker\n")
	raw, _ := json.Marshal(original)
	if bytes.Contains(raw, []byte(`"Upload"`)) {
		t.Fatal("legacy signed bytes acquired optional field")
	}
	token := [32]byte{51}
	tracked := original.Clone()
	tracked.Upload = &token
	if tracked.Verify() == nil {
		t.Fatal("unsigned publication token accepted")
	}
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{11}, 32))
	tracked.Signature = ed25519.Sign(private, SourceFactBytes(tracked))
	clear(private)
	if tracked.Verify() != nil || tracked.ContentDigest() != original.ContentDigest() {
		t.Fatal("upload identity changed immutable bytes")
	}
	copy := tracked.Clone()
	copy.Upload[0]++
	if tracked.Verify() != nil || copy.Verify() == nil {
		t.Fatal("clone aliased signed upload token")
	}
}
