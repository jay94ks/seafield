// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cliprofile"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// Users, tenant members and account records (R09 batch 4). The CAS root
// an operation starts from is whoami's Roots, so these replies carry no
// root revisions of other books.

// PageQuery is a cursor; empty reads the first page.
type PageQuery struct {
	After string `json:",omitempty"`
}

func (q PageQuery) Valid() bool { return len(q.After) <= 512 }

// UsersReply is one page of public account records. Revision is the
// catalog's; a cursor from another revision is refused with "conflict".
type UsersReply struct {
	Users    []access.PublicUser
	Next     string `json:",omitempty"`
	Revision uint64
}

// TenantMembersReply is one page of a tenant's members, the servers in the
// tenant, the tenant's revision and the catalog's (Revision).
type TenantMembersReply struct {
	Tenant         string
	Members        []access.TenantMember
	AllowedNodes   []string
	Next           string `json:",omitempty"`
	TenantRevision uint64
	Revision       uint64
}

// UserCredentialsQuery names the account a system administrator reads.
type UserCredentialsQuery struct{ Username string }

func (q UserCredentialsQuery) Valid() bool { return cliprofile.ValidUsername(q.Username) }

var UsersMethod = Method[PageQuery, UsersReply]{Name: "users"}

var TenantMembersMethod = Method[TenantPageQuery, TenantMembersReply]{Name: "tenant-members"}

var MyCredentialsMethod = Method[NoParams, access.PublicUser]{Name: "my-credentials"}

var UserCredentialsMethod = Method[UserCredentialsQuery, access.User]{Name: "user-credentials"}

var NodeCLIPolicyMethod = Method[NoParams, access.NodeCLIPolicy]{Name: "node-cli-policy"}

var TenantRetirementMethod = Method[TenantPageQuery, control.TenantRetirementStatus]{Name: "tenant-retirement"}
