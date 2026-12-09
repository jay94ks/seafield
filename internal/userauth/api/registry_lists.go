// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// RegistriesPage is one page of a tenant's managed registries. A reader that
// joins pages, or that combines them with maintenance summaries, needs the
// same RootRevision, Revision and MaintenanceRootRevision on every page.
type RegistriesPage struct {
	RootRevision, Revision, MaintenanceRootRevision uint64
	Items                                           []control.RegistryView `json:",omitempty"`
	Next                                            string                 `json:",omitempty"`
	// SourcesRevision is as on ExternalRegistriesPage: a workspace page's
	// cluster registry switch record revision. Cluster built-in rows carry
	// Disabled.
	SourcesRevision uint64 `json:",omitempty"`
}

// ExternalRegistriesPage is one page of a tenant's external sources; joined
// pages need the same RootRevision.
type ExternalRegistriesPage struct {
	RootRevision uint64
	Items        []control.ExternalRegistryView `json:",omitempty"`
	Next         string                         `json:",omitempty"`
	// SourcesRevision is a workspace page's cluster registry switch record
	// revision: the Expected of set-tenant-registry-sources (0 before the
	// workspace turned any off). Items carry Disabled.
	SourcesRevision uint64 `json:",omitempty"`
}

// RegistryPageQuery is TenantPageQuery on the wire; Tenant "" pages the
// cluster built-in registries, for the system administrator only.
type RegistryPageQuery struct {
	Tenant string
	After  string `json:",omitempty"`
}

func (q RegistryPageQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && len(q.After) <= 512
}

var RegistriesMethod = Method[RegistryPageQuery, RegistriesPage]{Name: "registries"}

var ExternalRegistriesMethod = Method[RegistryPageQuery, ExternalRegistriesPage]{Name: "external-registries"}
