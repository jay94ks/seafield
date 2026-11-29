// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"slices"
)

// RegistryCredentialQuery asks for a derived, short-lived registry login. It
// is not a registry definition change, Raft command or raw SFCP session
// bearer.
// Tenant "" names a cluster built-in registry.
type RegistryCredentialQuery struct {
	Tenant, ID, Repository string
	Actions                []string
}

func (q RegistryCredentialQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && lifecycle.ValidID(q.ID) && len(q.Repository) <= 255 && len(q.Actions) > 0 && len(q.Actions) <= 8 && !slices.Contains(q.Actions, "login")
}

// RegistryCredential is the login a registry accepts as a password. It is a
// secret; callers clear it after use.
type RegistryCredential struct {
	Credential []byte
	Authority  string
	ExpiresAt  int64
}

// RegistryCredentialMethod issues a login for one registry. It is served only
// by servers that run workloads, since registries live there.
var RegistryCredentialMethod = Method[RegistryCredentialQuery, RegistryCredential]{Name: "registry-credential"}
