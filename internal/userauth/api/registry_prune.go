// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/registryclient"
)

// RegistryPruneQuery selects one page of a prune preview or of a prune's
// results.
type RegistryPruneQuery struct {
	Tenant string
	Query  control.RegistryPruneQuery
	After  string `json:",omitempty"`
}

func (q RegistryPruneQuery) ValidFor(results bool) bool {
	_, _, err := registryclient.CatalogueCursor(q.After)
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid(results) && err == nil
}

// RegistryPrunePreviewQuery and RegistryPruneResultsQuery differ only in
// what Query must name.
type (
	RegistryPrunePreviewQuery struct{ RegistryPruneQuery }
	RegistryPruneResultsQuery struct{ RegistryPruneQuery }
)

func (q RegistryPrunePreviewQuery) Valid() bool { return q.ValidFor(false) }

func (q RegistryPruneResultsQuery) Valid() bool { return q.ValidFor(true) }

var RegistryPrunePreviewMethod = Method[RegistryPrunePreviewQuery, control.RegistryPruneView]{Name: "registry-prune-preview"}

var RegistryPruneResultsMethod = Method[RegistryPruneResultsQuery, control.RegistryPruneView]{Name: "registry-prune-results"}
