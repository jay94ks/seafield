// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"

	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// SourceDescriptor names exact JavaScript source bytes before a provider has
// stored/signed them. It grants no execution rights. Modules (`sfc:<name>`
// imports pinned at put) are a reserved contract: no descriptor carries one.
type SourceDescriptor struct {
	Tenant string
	Digest [32]byte
	Length uint64
	SDK    uint8
}

func (d SourceDescriptor) Clone() SourceDescriptor { return d }

func (d SourceDescriptor) Validate() error {
	if !name(d.Tenant) || d.Digest == ([32]byte{}) || d.Length < 1 || d.Length > MaxScriptBytes || d.SDK != contract.Schema {
		return ErrContract
	}
	return nil
}

func (d SourceDescriptor) ContentDigest() [32]byte {
	raw, _ := json.Marshal(struct {
		Schema uint8
		SDK    uint8
		Digest [32]byte
		Length uint64
	}{2, d.SDK, d.Digest, d.Length})
	return sha256.Sum256(append([]byte("sfc-checker-content-2\x00"), raw...))
}

// SourceFact attests that this node durably staged these exact tenant bytes.
// It is not current availability, a permission grant or a valid program.
type SourceFact struct {
	Upload         *[32]byte `json:",omitempty"`
	Schema         uint8
	Cluster, Owner [32]byte
	Tenant         string
	Digest         [32]byte
	Length         uint64
	SDK            uint8
	Signature      []byte
}

func (f SourceFact) Descriptor() SourceDescriptor {
	return SourceDescriptor{Tenant: f.Tenant, Digest: f.Digest, Length: f.Length, SDK: f.SDK}
}

func SourceFactBytes(f SourceFact) []byte {
	f.Signature = nil
	raw, _ := json.Marshal(f)
	return append([]byte("sfc-checker-source-fact-1\x00"), raw...)
}

func (f SourceFact) Verify() error {
	if f.Schema != 1 || f.Cluster == ([32]byte{}) || f.Owner == ([32]byte{}) || f.Descriptor().Validate() != nil || f.Upload != nil && *f.Upload == ([32]byte{}) {
		return ErrContract
	}
	if len(SourceFactBytes(f)) > 16<<10 || !ed25519.Verify(f.Owner[:], SourceFactBytes(f), f.Signature) {
		return ErrContract
	}
	return nil
}

func (f SourceFact) Clone() SourceFact {
	if f.Upload != nil {
		id := *f.Upload
		f.Upload = &id
	}
	f.Signature = bytes.Clone(f.Signature)
	return f
}

// ContentDigest is independent of provider/replication but binds the SDK. Tenant remains a separate cache/authorization key.
func (f SourceFact) ContentDigest() [32]byte {
	return f.Descriptor().ContentDigest()
}

func inlineRootDigest(source string) [32]byte { return sha256.Sum256([]byte(source)) }

func inlineContentDigest(source string) [32]byte {
	return (SourceFact{SDK: contract.Schema, Digest: inlineRootDigest(source), Length: uint64(len(source))}).ContentDigest()
}
