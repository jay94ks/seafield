// SPDX-License-Identifier: Apache-2.0

// Package buildpermit is what a user signs to let one builder node build one
// folder without a job in the cluster state. A node asked to serve that build
// judges it again from its own state.
package buildpermit

import (
	"crypto/ed25519"
	"encoding/json"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
)

// Permit names one folder build and ends at Until.
type Permit struct {
	Schema     uint8
	Cluster    [32]byte
	Tenant, ID string
	Node       string
	Repository string
	Tags       []string
	Dockerfile string
	Folder     [32]byte
	// Images are the references the Dockerfile reads; no other base image
	// may be asked for.
	Images          []string `json:",omitempty"`
	SignedAt, Until int64
}

// Signed carries the session whose key signed the permit. The session alone
// cannot be used without that key.
type Signed struct {
	Permit    Permit
	Session   access.Session
	Signature []byte
}

const (
	// MaxImages and MaxBytes bound a permit, which travels in registry
	// credentials.
	MaxImages = 32
	MaxBytes  = 3 << 10
)

// Bytes is what the session key signs.
func Bytes(p Permit) []byte {
	raw, _ := json.Marshal(p)
	return append([]byte("sfc-imagebuild-folder-permit-1\x00"), raw...)
}

// Shape reports whether the fields of the permit are usable.
func (p Permit) Shape() bool {
	return p.Schema == 1 && p.Cluster != ([32]byte{}) && p.Tenant != "" && p.ID != "" && p.Node != "" && p.Repository != "" && len(p.Tags) > 0 && p.Dockerfile != "" && p.Folder != ([32]byte{}) && len(p.Images) <= MaxImages && !slices.Contains(p.Images, "") && len(Bytes(p)) <= MaxBytes && p.SignedAt > 0 && p.Until > p.SignedAt
}

// Valid reports whether the session's key signed a usable permit.
func (s Signed) Valid() bool {
	return s.Permit.Shape() && s.Session.Key != ([32]byte{}) && ed25519.Verify(ed25519.PublicKey(s.Session.Key[:]), Bytes(s.Permit), s.Signature)
}
