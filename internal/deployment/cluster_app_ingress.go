// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/ingress"
)

// A cluster app's routes are ingress tree slots with a cluster-app target
// (the old cluster-app/NAME route file is gone). Each ingress node keeps one
// backend pool for the cluster app, on the system network at a fixed port
// and health path (devel/design/cluster-apps.md 3.2).
const (
	ClusterAppPrefix = "cluster-app/"
	// ClusterAppTenant stands for "no workspace" in ingress: never a tenant ID.
	ClusterAppTenant     = "@system"
	clusterAppNetwork    = "sfc-system"
	clusterAppPort       = 8080
	clusterAppHealthPath = "/healthz"
)

// ClusterAppRoutable lists the cluster apps that take routes.
var ClusterAppRoutable = []string{"web"}

// ClusterAppName is the cluster app an app name names ("cluster-app/web" → "web").
func ClusterAppName(name string) (string, bool) {
	app, ok := strings.CutPrefix(name, ClusterAppPrefix)
	for _, a := range ClusterAppRoutable {
		if ok && app == a {
			return app, true
		}
	}
	return "", false
}

// ClusterAppBackend is where the cluster app listens now (devel/design/cluster-apps.md
// 3.2: the one serving endpoint), on Node.
type ClusterAppBackend struct {
	Node    string
	Address netip.Addr
	// Generation is the backend's generation in this server's pool (0 is
	// 1): a backend that comes back after it left takes a new one
	// (ingress.PoolState.NextBackendGeneration).
	Generation uint64
}

// ClusterAppIngressSpec is the ingress spec for a cluster app's routes on their
// node. Backends follow the endpoint (dynamic), so a new address does not
// restart the listeners; binding is the system network revision it was
// read at. backend nil: no endpoint yet, so requests get 502.
func ClusterAppIngressSpec(owner, app string, i IngressDeclaration, backend *ClusterAppBackend, binding uint64) (ingress.Spec, error) {
	s := i.Runtime.spec()
	s.Schema, s.Owner, s.Tenant, s.App = 1, owner, ClusterAppTenant, ClusterAppPrefix+app
	s.DynamicBackends, s.BindingRevision = true, binding
	for n, l := range i.Listeners {
		s.Listeners = append(s.Listeners, ingress.Listener{ID: "listener-" + strconv.Itoa(n+1), Address: l.Address, TLS: l.TLS, HTTP3: l.HTTP3, Shared: l.Shared})
	}
	var backends []ingress.BackendSpec
	if backend != nil {
		backends = []ingress.BackendSpec{{ID: app, Task: ClusterAppPrefix + app, Network: clusterAppNetwork, Node: backend.Node, Generation: max(backend.Generation, 1), Revision: binding, Address: backend.Address, Port: clusterAppPort, Weight: 1, Capacity: s.MaxRequests, HealthPath: clusterAppHealthPath}}
	}
	s.Services = []ingress.Service{{ID: app, Backends: backends}}
	for _, r := range IngressRoutes(i) {
		s.Routes = append(s.Routes, ingress.Route{ID: r.ID, Host: r.Host, Prefix: r.Path, Service: app, Gateway: r.Gateway, Balance: r.Balance})
	}
	raw, _ := json.Marshal(s)
	return ingress.DecodeSpec(string(raw))
}
