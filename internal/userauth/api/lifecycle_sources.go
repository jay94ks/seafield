// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

type LifecycleStageResult struct {
	Node        string
	Owner       [32]byte
	Descriptor  checker.SourceDescriptor
	Upload      [32]byte
	Source      *checker.SourceFact        `json:",omitempty"`
	Diagnostics []checker.SourceDiagnostic `json:",omitempty"`
}

func (r LifecycleStageResult) MetadataValid() bool {
	return safeID(r.Node) && r.Owner != ([32]byte{}) && r.Descriptor.Validate() == nil && r.Upload != ([32]byte{})
}

func (r LifecycleStageResult) Valid() bool {
	if !safeID(r.Node) || r.Owner == ([32]byte{}) || r.Descriptor.Validate() != nil || r.Upload == ([32]byte{}) || len(r.Diagnostics) > checker.MaxSourceDiagnostics {
		return false
	}
	for _, d := range r.Diagnostics {
		if !d.Valid() {
			return false
		}
	}
	if len(r.Diagnostics) > 0 {
		return r.Source == nil
	}
	return r.Source != nil && r.Source.Verify() == nil && r.Source.Owner == r.Owner && r.Source.Tenant == r.Descriptor.Tenant && r.Source.ContentDigest() == r.Descriptor.ContentDigest() && r.Source.Upload != nil && *r.Source.Upload == r.Upload
}

// LifecycleSourceQuery reads one page of a lifecycle script's source.
type LifecycleSourceQuery struct {
	Tenant string
	Source control.LifecycleSourceQuery
}

func (q LifecycleSourceQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) && q.Source.Valid() }

// LifecycleSourceMethod needs ManageServices in the tenant (cleanup sessions
// too) and the lifecycle-source operation.
var LifecycleSourceMethod = Method[LifecycleSourceQuery, checker.SourcePage]{Name: "lifecycle-source"}
