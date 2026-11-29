// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/registryclient"
)

// RegistryCatalogQuery selects one page of a registry's repositories or tags.
type RegistryCatalogQuery struct {
	Tenant string
	Query  control.RegistryCatalogueQuery
	After  string `json:",omitempty"`
}

func (q RegistryCatalogQuery) Valid() bool {
	_, _, err := registryclient.CatalogueCursor(q.After)
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid() && err == nil
}

// RegistryCatalogMethod reads the registry itself, then checks the session's
// authority again on a fresh view before it answers.
var RegistryCatalogMethod = Method[RegistryCatalogQuery, control.RegistryCatalogueResult]{Name: "registry-catalog"}
