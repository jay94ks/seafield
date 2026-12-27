// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"strconv"
)

// TenantIngressRuntime is the listener-wide limit set of tenant's ingress on
// node: the ingress default lowered to the tenant's and the node's ingress
// quota there, as an app route's unset limits are (resource_view.go). It
// needs no actor: the serving node and the reducer both read it.
func (p Policy) TenantIngressRuntime(s state.State, tenant, node string) (deployment.IngressRuntime, error) {
	r, err := p.Resources(s)
	if err != nil {
		return deployment.IngressRuntime{}, err
	}
	global, ok := r.Quotas.Limit("", node)
	scoped, grant := r.Quotas.Limit(tenant, node)
	if !ok || !grant {
		return deployment.IngressRuntime{}, access.ErrDenied
	}
	return deployment.LowerIngressRuntime(deployment.DefaultIngressRuntime, min(scoped.MaxIngressRequests, global.MaxIngressRequests), min(scoped.MaxIngressConnections, global.MaxIngressConnections), min(scoped.IngressBufferBytes, global.IngressBufferBytes)), nil
}

// The reasons a registry's owner could not start a run.
const (
	// RegistryDataForeign: the Volume holds another registry's or another
	// cluster's registry data (kept from before a re-initialization, or a
	// directory registered over another registry).
	RegistryDataForeign = "REGISTRY_DATA_FOREIGN"
	// RegistryDataDamaged: the registry data is incomplete or inconsistent.
	RegistryDataDamaged = "REGISTRY_DATA_DAMAGED"
	// RegistryDataEarlier: the Volume holds an earlier registry of the same
	// name and none of this one's data (a restored backup of it).
	RegistryDataEarlier = "REGISTRY_DATA_EARLIER"
	// RegistryStartFailed: anything else (certificate, port, Volume access).
	RegistryStartFailed = "REGISTRY_START_FAILED"
)

// RegistryStartProblem is the owner's report that it could not start the
// active run; a report repeats only when the code changes.
type RegistryStartProblem struct {
	Code string
	At   int64
}

func (q RegistryStartProblem) valid(at int64) bool {
	return q.At == at && (q.Code == RegistryDataForeign || q.Code == RegistryDataDamaged || q.Code == RegistryDataEarlier || q.Code == RegistryStartFailed)
}

// RegistryDataDir is the directory on its Volume of one life of a registry:
// life is 0 for a name's first registry, else the revision of the deleted row
// the registry was created over. A later life never opens an earlier one's
// directory.
func RegistryDataDir(life uint64) string {
	if life == 0 {
		return "registry"
	}
	return "registry-" + strconv.FormatUint(life, 10)
}
