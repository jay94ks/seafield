// SPDX-License-Identifier: Apache-2.0

package images

import (
	"errors"

	"github.com/jay94ks/seafield/internal/access"
)

// Source contains public selectors only. Provider credentials are read
// at the native edge and must never be added to this replicated definition.
// An empty Tenant is a cluster-owned source: managed with ManageCluster,
// its references live in the cluster Vault realm, and every workspace may
// use it unless that workspace turned it off.
type Source struct {
	Tenant, ID, Authority, Repository string
	Enabled                           bool
	Auth                              string
	Credential                        *SourceCredential           `json:",omitempty"`
	CA                                *SourceCertificateAuthority `json:",omitempty"`
}

type SourceCredential struct{ Realm, ID, UsernameKey, PasswordKey string }
type SourceCertificateAuthority struct{ Realm, ID, Key string }

type SourceReference struct{ Realm, ID string }

// References is the ordered, deduplicated set approved for a Task or reader.
func (s Source) References() []SourceReference {
	var refs []SourceReference
	if c := s.Credential; c != nil {
		refs = append(refs, SourceReference{c.Realm, c.ID})
	}
	if c := s.CA; c != nil {
		r := SourceReference{c.Realm, c.ID}
		if len(refs) == 0 || refs[0] != r {
			refs = append(refs, r)
		}
	}
	return refs
}

// SourceDefinition includes retained revocation in the same source selection core
// used by management and the pure app planner. It contains no signed grants.
type SourceDefinition struct {
	Spec    Source
	Deleted bool
	// Disabled: a cluster-owned source the workspace turned off
	// (control.TenantRegistrySourcesKey). It still wins its match, so the
	// workspace never falls back to anonymous access for that authority.
	Disabled bool `json:",omitempty"`
}

func SelectSource(definitions []SourceDefinition, tenant string, image access.Image) (*Source, error) {
	e, err := LookupSource(definitions, tenant, image)
	if err != nil || e == nil {
		return nil, err
	}
	if e.Deleted || e.Disabled || !e.Spec.Enabled {
		return nil, ErrSource
	}
	spec := OwnSource(e.Spec)
	return &spec, nil
}

// LookupSource preserves the winning revoked definition for public classification.
// SelectSource applies the deny policy; callers cannot treat a revoked match as an
// absent credential and silently choose anonymous access.
//
// A workspace's own definitions win: cluster-owned definitions (empty Tenant)
// are consulted only when none of the workspace's own definitions match.
func LookupSource(definitions []SourceDefinition, tenant string, image access.Image) (*SourceDefinition, error) {
	for _, e := range definitions {
		if e.Spec.Validate() != nil {
			return nil, ErrSource
		}
	}
	e, err := lookupSourceOwner(definitions, tenant, image)
	if err != nil || e != nil || tenant == "" {
		return e, err
	}
	return lookupSourceOwner(definitions, "", image)
}

func lookupSourceOwner(definitions []SourceDefinition, owner string, image access.Image) (*SourceDefinition, error) {
	best, selected := 0, -1
	for i, e := range definitions {
		if e.Spec.Tenant != owner {
			continue
		}
		score, match := e.Spec.Match(image)
		if !match {
			continue
		}
		if score == best {
			return nil, ErrSource
		}
		if score > best {
			best, selected = score, i
		}
	}
	if selected < 0 {
		return nil, nil
	}
	e := definitions[selected]
	e.Spec = OwnSource(e.Spec)
	return &e, nil
}

var ErrSource = errors.New("invalid external registry source")

func externalSourceID(s string) bool {
	if len(s) == 0 || len(s) > 63 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
func externalSourceKey(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > 128 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// Cluster returns whether the source is cluster-owned. Its Key is "/" + ID,
// which no workspace key can equal because workspace IDs are non-empty.
func (s Source) Cluster() bool { return s.Tenant == "" }
func (s Source) Key() string   { return s.Tenant + "/" + s.ID }
func (s Source) Validate() error {
	if s.Tenant != "" && !externalSourceID(s.Tenant) || !externalSourceID(s.ID) {
		return ErrSource
	}
	if _, err := access.CanonicalTrust([]access.TrustRule{{Registry: s.Authority, Repository: "**"}}); err != nil || !access.ValidRepositoryPattern(s.Authority, s.Repository) {
		return ErrSource
	}
	validRealm := func(realm string) bool { return realm == "" || realm == s.Tenant }
	switch s.Auth {
	case "none":
		if s.Credential != nil {
			return ErrSource
		}
	case "password", "token":
		c := s.Credential
		if c == nil || !validRealm(c.Realm) || !externalSourceID(c.ID) || !externalSourceKey(c.UsernameKey) || !externalSourceKey(c.PasswordKey) || c.UsernameKey == c.PasswordKey {
			return ErrSource
		}
	default:
		return ErrSource
	}
	if c := s.CA; c != nil && (!validRealm(c.Realm) || !externalSourceID(c.ID) || !externalSourceKey(c.Key)) {
		return ErrSource
	}
	return nil
}

// Match returns specificity; an exact repository beats a subtree and **. A
// disabled/deleted definition still participates so it cannot fall back to a
// broader credential or anonymous access. Authority aliases are not accepted.
func (s Source) Match(image access.Image) (int, bool) {
	if s.Validate() != nil || image.Registry != s.Authority {
		return 0, false
	}
	return access.MatchRepository(s.Repository, image.Repository)
}

func OwnSource(s Source) Source {
	if s.Credential != nil {
		c := *s.Credential
		s.Credential = &c
	}
	if s.CA != nil {
		c := *s.CA
		s.CA = &c
	}
	return s
}

func EqualSource(a, b Source) bool {
	if (a.Credential == nil) != (b.Credential == nil) || (a.CA == nil) != (b.CA == nil) {
		return false
	}
	if a.Credential != nil && *a.Credential != *b.Credential || a.CA != nil && *a.CA != *b.CA {
		return false
	}
	a.Credential, b.Credential, a.CA, b.CA = nil, nil, nil, nil
	return a == b
}
