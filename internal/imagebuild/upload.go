// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"crypto/ed25519"
	"encoding/json"
	"math"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// UploadScope is immutable. It names one archive kept by the builder node and
// the definition it was accepted against. It contains no credentials.
type UploadScope struct {
	Schema                           uint8
	Cluster                          [32]byte
	Tenant, Context, Upload, Creator string
	Root                             nodestorage.Reference
	ContextRevision, PolicyRevision  uint64
	Length                           int64
	Digest                           [32]byte
	Dockerfile                       string
	ExpandedLimit                    int64
	ExpiresAt                        uint64
}

func (s UploadScope) Validate() error {
	if s.Schema != 1 || s.Cluster == ([32]byte{}) || !lifecycle.ValidID(s.Tenant) || !lifecycle.ValidID(s.Context) || !lifecycle.ValidID(s.Upload) || !lifecycle.ValidID(s.Creator) || s.Root.Validate() != nil || s.Root.Cluster != s.Cluster || s.ContextRevision == 0 || s.PolicyRevision == 0 || s.Length <= 0 || s.Length > MaxZIPBytes || s.Digest == ([32]byte{}) || !ContextPath(s.Dockerfile) || s.ExpandedLimit <= 0 || s.ExpandedLimit > MaxExpandedBytes || s.ExpiresAt == 0 || s.ExpiresAt > math.MaxInt64 {
		return ErrInvalid
	}
	return nil
}
func (s UploadScope) Hash() [32]byte { return digestJSON("sfc-imagebuild-upload-1", s) }

type SealReceipt struct {
	Schema           uint8
	Scope, ZIP, Tree [32]byte
	Entries          uint32
	ExpandedBytes    int64
	Signature        []byte
}

func SealReceiptBytes(r SealReceipt) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-imagebuild-seal-1\x00"), raw...)
}
func (r SealReceipt) Valid(s UploadScope) bool {
	return s.Validate() == nil && r.Schema == 1 && r.Scope == s.Hash() && r.ZIP == s.Digest && r.Tree != ([32]byte{}) && r.Entries > 0 && r.Entries <= MaxTreeEntries && r.ExpandedBytes >= 0 && r.ExpandedBytes <= s.ExpandedLimit && len(r.Signature) == ed25519.SignatureSize && ed25519.Verify(s.Root.Key[:], SealReceiptBytes(r), r.Signature)
}
func VersionID(seal SealReceipt) [32]byte {
	return digestJSON("sfc-imagebuild-context-version-1", struct{ Scope, ZIP, Tree [32]byte }{seal.Scope, seal.ZIP, seal.Tree})
}
