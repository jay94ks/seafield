// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// NoParams is the request of a method that takes nothing; it is exactly {}.
type NoParams struct{}

// WhoamiReply is the signed-in account and the CAS window a new operation
// starts from: the current module epoch and the root revision of each book.
// Now (unix milliseconds by the answering server's clock) and ClockSkew
// (the cluster's window in seconds, access.ClockPolicy) let a client refuse
// to sign when its own clock is off by more than the window
// (devel/design/clock-skew.md); old servers leave them 0. Access is the
// cluster's access token policy (access.AccessPolicy, revision 0 for the
// defaults); a server older than it leaves it out.
type WhoamiReply struct {
	User          UserView
	ModuleEpoch   uint64
	Roots         map[string]uint64
	Now           int64  `json:",omitempty"`
	ClockSkew     int64  `json:",omitempty"`
	ClockRevision uint64 `json:",omitempty"`
	// Exportable and ExportRevision: the cluster's exportable setting and the
	// revision it was read at (0 before the first change).
	Exportable     bool   `json:",omitempty"`
	ExportRevision uint64 `json:",omitempty"`
	// VPSCreateMinutes is the wait for a VPS create (the default when
	// VPSRevision is 0).
	VPSCreateMinutes uint32               `json:",omitempty"`
	VPSRevision      uint64               `json:",omitempty"`
	Access           *access.AccessPolicy `json:",omitempty"`
	// LedgerRelease: every voter has state-ledger-release, so an operation
	// may name settled requests to release from the actor's ledger.
	LedgerRelease bool `json:",omitempty"`
}

// Root is the root revision an operation on key's book compares against.
// A book without its own root uses the catalog's.
func (r WhoamiReply) Root(key string) uint64 {
	if v, ok := r.Roots[key]; ok {
		return v
	}
	return r.Roots[control.CatalogKey]
}

// TenantsReply lists the tenants the session may read.
type TenantsReply struct {
	User    UserView
	Tenants []TenantView
}

// TenantSummariesQuery pages tenant summaries by tenant ID.
type TenantSummariesQuery struct{ After string }

func (q TenantSummariesQuery) Valid() bool { return q.After == "" || lifecycle.ValidID(q.After) }

// TenantSummary is one row of the tenant list: what the session may see with
// `tenants`, and how many of each thing the tenant has.
type TenantSummary struct {
	ID                                      string
	Phase                                   access.TenantPhase
	Enabled                                 bool
	Members, Nodes, Apps, Networks, Volumes int
}

// TenantSummariesReply is one page of at most 64 tenants.
type TenantSummariesReply struct {
	Items []TenantSummary
	Next  string
}

// SelectTenantQuery names the tenant to work in.
type SelectTenantQuery struct{ Tenant string }

func (q SelectTenantQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) }

// SelectTenantReply is the selected tenant's revision and the servers in it
// the session may read.
type SelectTenantReply struct {
	User         UserView
	Tenant       string
	Revision     uint64
	AllowedNodes []string
}

var WhoamiMethod = Method[NoParams, WhoamiReply]{Name: "whoami"}

var TenantsMethod = Method[NoParams, TenantsReply]{Name: "tenants"}

var TenantSummariesMethod = Method[TenantSummariesQuery, TenantSummariesReply]{Name: "tenant-summaries"}

// TenantSinceReply holds, for the tenants the session may read that were made
// under a used name, the time (Unix seconds) each was made. Records of the
// name older than it are the earlier tenant's.
type TenantSinceReply struct {
	Since map[string]int64 `json:",omitempty"`
}

var TenantSinceMethod = Method[NoParams, TenantSinceReply]{Name: "tenant-since"}

var SelectTenantMethod = Method[SelectTenantQuery, SelectTenantReply]{Name: "select-tenant"}
