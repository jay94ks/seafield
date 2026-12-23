// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/ed25519"
	"encoding/json"
	"math"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// ZIPSavePlan fixes what the builder node keeps when a context ZIP arrives:
// the sender, the upload context as it stood and the ZIP's size and hash.
type ZIPSavePlan struct {
	Schema                          uint8
	Tenant, Context, ID, Creator    string
	Root                            nodestorage.Reference
	ContextRevision, PolicyRevision uint64
	Dockerfile                      string
	ExpandedLimit                   int64
	Length                          int64
	Digest                          [32]byte
	CreatedAt, ExpiresAt            uint64
}

func (p ZIPSavePlan) Validate() error {
	if p.Schema != 1 || !lifecycle.ValidID(p.Tenant) || !lifecycle.ValidID(p.Context) || !lifecycle.ValidID(p.ID) || !lifecycle.ValidID(p.Creator) || p.Root.Validate() != nil || p.ContextRevision == 0 || p.PolicyRevision == 0 || !ContextPath(p.Dockerfile) || p.ExpandedLimit <= 0 || p.ExpandedLimit > MaxExpandedBytes || p.Length <= 0 || p.Length > MaxZIPBytes || p.Digest == ([32]byte{}) || p.CreatedAt == 0 || p.ExpiresAt <= p.CreatedAt || p.ExpiresAt > math.MaxInt64 || p.ExpiresAt-p.CreatedAt > MaxUploadLifetime {
		return ErrInvalid
	}
	return nil
}

func (p ZIPSavePlan) ArchiveScope() UploadScope {
	return UploadScope{Schema: 1, Cluster: p.Root.Cluster, Tenant: p.Tenant, Context: p.Context, Upload: p.ID, Creator: p.Creator, Root: p.Root, ContextRevision: p.ContextRevision, PolicyRevision: p.PolicyRevision, Length: p.Length, Digest: p.Digest, Dockerfile: p.Dockerfile, ExpandedLimit: p.ExpandedLimit, ExpiresAt: p.ExpiresAt}
}

// ArchiveDigest names the plan of a kept archive.
func (p ZIPSavePlan) ArchiveDigest() [32]byte { return digestJSON("sfc-imagebuild-zip-save-1", p) }

// SavedZIP is the builder node's signed statement that it keeps a checked
// context ZIP. It is evidence of retained bytes, not authority to publish a
// version.
type SavedZIP struct {
	Schema    uint8
	Plan      ZIPSavePlan
	Scope     UploadScope
	Fact      SealReceipt
	Signature []byte
}

func SavedZIPBytes(r SavedZIP) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-imagebuild-saved-zip-1\x00"), raw...)
}

func (r SavedZIP) Valid() bool {
	return r.Schema == 1 && r.Plan.Validate() == nil && r.Scope.Validate() == nil && r.Scope == r.Plan.ArchiveScope() && r.Fact.Valid(r.Scope) && len(r.Signature) == ed25519.SignatureSize && ed25519.Verify(r.Scope.Root.Key[:], SavedZIPBytes(r), r.Signature)
}
