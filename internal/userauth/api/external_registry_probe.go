// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ExternalRegistryProbeQuery asks the source's bound server to log in to
// it, and optionally to read one image.
type ExternalRegistryProbeQuery struct {
	Tenant string
	Query  control.ExternalRegistryProbeQuery
}

func (q ExternalRegistryProbeQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && q.Query.Valid()
}

// RegistryLoginTestMethod runs the probe on the owner, then checks on a fresh
// view that the same server still owns the source and the result is recent.
var RegistryLoginTestMethod = Method[ExternalRegistryProbeQuery, control.ExternalRegistryProbeResult]{Name: "registry-login-test"}
