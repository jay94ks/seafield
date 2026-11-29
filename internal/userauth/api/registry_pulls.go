// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// TenantPageQuery selects one page of a tenant's list.
type TenantPageQuery struct {
	Tenant string
	After  string `json:",omitempty"`
}

func (q TenantPageQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && len(q.After) <= 512 }

// RegistryPullsMethod pages the tenant's recent external image pulls as
// servers reported them. Reports can involve a node read, so the session's
// tenant authority is checked again on a fresh view after it.
var RegistryPullsMethod = Method[TenantPageQuery, control.RegistryPullPage]{Name: "external-registry-pulls"}
