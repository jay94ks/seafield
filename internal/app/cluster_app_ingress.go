// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// clusterAppIngressPrefix keys a cluster app's backend pool in the ingress
// manager. It follows the app's fixed address, not the app projection, so the
// app ingress loops leave these keys alone.
const clusterAppIngressPrefix = "cluster-app-ingress/"

func clusterAppIngressKey(key string) bool { return strings.HasPrefix(key, clusterAppIngressPrefix) }

// reconcileClusterAppIngress keeps each routable cluster app's backend pool
// on every ingress server: the ingress tree routes requests to it (a
// cluster-app target) and its Placement says which gateways serve it
// (devel/design/ingress-mappable-slots.md). The backend is the app's fixed
// address on the server that runs it (tenancy Networks.ClusterAppAddress);
// a moved app updates the pool in place.
func (r *Runtime) reconcileClusterAppIngress(ctx context.Context, v cluster.View) error {
	if r.ingress == nil || r.installation == nil {
		return nil
	}
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	networks := resources.Networks
	users := r.controlPolicy.SystemNetworkUsers(v.State, networks)
	var failed error
	for _, app := range deployment.ClusterAppRoutable {
		var backend *deployment.ClusterAppBackend
		if node, addr, found := networks.ClusterAppAddress(app, users); found {
			backend = &deployment.ClusterAppBackend{Node: node, Address: addr}
		}
		if err := r.reconcileClusterAppPool(ctx, app, backend, networks.Revision()); err != nil {
			failed = errors.Join(failed, fmt.Errorf("cluster app %s: %w", app, err))
		}
	}
	return failed
}

func (r *Runtime) reconcileClusterAppPool(ctx context.Context, app string, backend *deployment.ClusterAppBackend, binding uint64) error {
	key := clusterAppIngressPrefix + app
	// A pool of dynamic backends carries a binding revision of at least 1; the
	// networks revision is 0 on a cluster that has no network yet, and the
	// spec was refused every pass until one existed.
	binding = max(binding, 1)
	generation, revision := uint64(1), binding
	if old, err := r.ingress.Observe(key); err == nil {
		if old.Draining {
			return nil // Gone once its requests end
		}
		generation, revision = max(old.Generation, 1), max(revision, old.Revision)
		if old.Gone {
			generation, revision = old.Generation+1, max(revision, old.Revision+1)
		}
	}
	// A pool kept from before a node key rotation keeps its owner, and a
	// backend that left (its server left sfc-system, or the app stopped)
	// comes back under a new generation: the balancer takes a generation
	// once. A change of backends moves past the kept binding revision, which
	// a pending update may hold beyond the networks revision. A new instance
	// after a Gone one starts over.
	owner := r.owner
	pool, kept := r.ingress.Pool(key, app)
	kept = kept && generation == pool.Generation
	if kept {
		owner = pool.Owner
		binding = max(binding, pool.Binding)
		if backend != nil {
			backend.Generation = pool.NextBackendGeneration()
		}
	}
	spec, err := deployment.ClusterAppIngressSpec(owner, app, deployment.IngressDeclaration{Runtime: deployment.DefaultIngressRuntime}, backend, binding)
	if err == nil && kept && binding == pool.Binding && pool.Changes(spec) {
		binding++
		spec, err = deployment.ClusterAppIngressSpec(owner, app, deployment.IngressDeclaration{Runtime: deployment.DefaultIngressRuntime}, backend, binding)
	}
	if err != nil {
		return fmt.Errorf("build the pool spec: %w", err)
	}
	revision = max(revision, binding)
	if err = r.ingress.Reconcile(ctx, key, revision, generation, &spec); err != nil {
		return fmt.Errorf("reconcile the pool (revision %d, generation %d, backend %v): %w", revision, generation, backend != nil, err)
	}
	return nil
}

// clusterAppDependency is the network a cluster app backend needs on this server:
// the sfc-system Bridge when the app runs here, else this server's
// sfc-system TUN, which carries the packets to the app's server.
func (d ingressDependencies) clusterAppDependency(ctx context.Context, b ingress.BackendSpec) (string, uint64, bool, error) {
	if b.Network != tenancy.SystemNetwork || d.r.installation == nil {
		return "", 0, false, deployment.ErrInputs
	}
	v, err := d.r.Engine().Read(ctx, false)
	if err != nil {
		return "", 0, false, err
	}
	resources, err := d.r.controlPolicy.Resources(v.State)
	if err != nil {
		return "", 0, false, err
	}
	rows, err := resources.Networks.TUNSources("", tenancy.SystemNetwork)
	if err != nil {
		return "", 0, false, err
	}
	self := d.r.installation.record.Root.Self.ID
	for _, row := range rows {
		if row.Network.Node != self || row.Network.Draining {
			continue
		}
		key, local := row.TunnelKey, false
		if b.Node == self {
			key, local = row.BridgeKey, true
		}
		if o := v.State.Object(key); key != "" && o.Present {
			return key, o.Generation, local, nil
		}
	}
	return "", 0, false, deployment.ErrInputs
}
