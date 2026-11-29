// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/deployment"
)

// AppPlanInput describes read-only bytes on this one authenticated stream.
// It is not an upload ID, a durable candidate, or a deployment operation.
type AppPlanInput struct {
	Length int
	Digest [32]byte
}

func (m AppPlanInput) ValidInput() bool {
	return m.ValidSources(false)
}

func (m AppPlanInput) ValidSources(envelope bool) bool {
	limit := deployment.ArtifactMaxBytes
	if envelope {
		limit = appSourceInputMaxBytes
	}
	return m.Length > 0 && m.Length <= limit && m.Digest != ([32]byte{})
}
