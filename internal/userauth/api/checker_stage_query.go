// SPDX-License-Identifier: Apache-2.0

package api

import (
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// CheckerStageQuery is the header of one lifecycle or checker script upload
// or recover: the script descriptor and the client's upload ID. Its body, when there is one, follows as input
// frames after "continue".
type CheckerStageQuery struct {
	Tenant string
	// Node is the provider server; lifecycle-* only, required to recover.
	Node   string `json:",omitempty"`
	Source checker.SourceDescriptor
	Upload [32]byte
}

func (q CheckerStageQuery) Valid() bool {
	return q.Tenant != "" && (q.Node == "" || safeID(q.Node)) && q.Source.Validate() == nil && q.Source.Tenant == q.Tenant && q.Upload != ([32]byte{})
}

// ValidFor adds what each method fixes: a provider node only for lifecycle
// methods and always to recover.
func (q CheckerStageQuery) ValidFor(method string) bool {
	if !q.Valid() {
		return false
	}
	switch method {
	case "lifecycle-source-stage":
		return true
	case "lifecycle-source-recover":
		return q.Node != ""
	case "checker-source-stage", "checker-source-recover":
		return q.Node == ""
	}
	return false
}

var LifecycleSourceStageMethod = Method[CheckerStageQuery, LifecycleStageResult]{Name: "lifecycle-source-stage"}

var LifecycleSourceRecoverMethod = Method[CheckerStageQuery, LifecycleStageResult]{Name: "lifecycle-source-recover"}

var CheckerSourceStageMethod = Method[CheckerStageQuery, checker.SourceFact]{Name: "checker-source-stage"}

var CheckerSourceRecoverMethod = Method[CheckerStageQuery, checker.SourceFact]{Name: "checker-source-recover"}
