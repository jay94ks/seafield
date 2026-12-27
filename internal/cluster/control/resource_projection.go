// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// ResourceProjection is an owned read-only view of the one committed state.
// Base management CAS stays in Resources; native goals are never copied into
// that checkpoint or given a second reservation/cleanup receipt.
type ResourceProjection struct {
	HostPorts     []deployment.HostPortUse `json:"-"`
	MoveHolds     []deployment.PlannedResource
	MoveConsumers []deployment.NetworkConsumerDemand
	// GrantDemand is the state's AppGatewayConsumerV1 verdict: an applied
	// entry used it, so every replay sees it from the same index on.
	GrantDemand bool `json:"-"`
	// AbsentDemand is the state's AppFollowedAbsentV1 verdict.
	AbsentDemand   bool `json:"-"`
	goalDemands    *goalDemandMemo
	Resources      Resources
	Goals          map[string]deployment.GoalResources
	Addresses      network.Book
	Compatible     bool
	AddressSources map[string]deployment.ObjectRef
	ManagedSources map[string]ManagedNetworkSource
	// Planned and original unclosed managed DNS instances share the existing
	// Bridge consumer budget. This is a derived view, not another reservation.
	ManagedDNSConsumers map[string]int
	RouteConsumers      []deployment.NetworkConsumerDemand
	// Owned read-only projection of the SAME stored Authority plus committed
	// static holds. It is not another checkpoint or a native permission.
	NetworkAuthority *services.Authority `json:"-"`
	// RunningOriginals are the committed objects of Task originals whose
	// native may still run next to the newer generation their Task object
	// now holds (a surge), by Task key. A derived view for the packet
	// plane, never a reservation.
	RunningOriginals map[string]state.Object `json:"-"`
}

func (p Policy) ProjectResources(s state.State) (ResourceProjection, error) {
	projectionBuilds.Add(1)
	base, err := p.Resources(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	volumes, err := p.Volumes(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	return p.projectResources(s, base, apps, volumes)
}

// DNS validation preserves the same committed address Book, reference and
// generation floors instead of constructing an independent allocator.
func (p ResourceProjection) addressAuthority(cluster [32]byte) (services.Authority, error) {
	if p.NetworkAuthority == nil {
		return services.NewAuthority(cluster, p.Addresses)
	}
	if p.NetworkAuthority.Cluster() != cluster {
		return services.Authority{}, ErrCatalog
	}
	return *p.NetworkAuthority, nil
}

// Callers have already validated Apps from this same immutable state.
// Keep all resource/volume checks without decoding the full inventory again.
func (p Policy) projectResourcesFromApps(s state.State, apps Apps) (ResourceProjection, error) {
	base, err := p.Resources(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	volumes, err := p.Volumes(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	return p.projectResources(s, base, apps, volumes)
}

// The inputs are decoded from s by the caller and never retained. This also
// lets full candidate validation reuse its checked views for each invariant.
func (p Policy) projectResources(s state.State, base Resources, apps Apps, volumes Volumes) (ResourceProjection, error) {
	return p.projectResourcesWith(s, base, apps, volumes, false)
}

// projectResourcesShared is projectResources for a caller that only reads the
// result (the validation stages, the shared read projection): the decoded goals
// come from goalMemo, so what they reach is shared and must not be changed.
func (p Policy) projectResourcesShared(s state.State, base Resources, apps Apps, volumes Volumes) (ResourceProjection, error) {
	return p.projectResourcesWith(s, base, apps, volumes, true)
}

func (p Policy) projectResourcesWith(s state.State, base Resources, apps Apps, volumes Volumes, shared bool) (ResourceProjection, error) {
	result := ResourceProjection{GrantDemand: gatewayConsumersUsed(s), AbsentDemand: followedAbsentUsed(s), goalDemands: new(goalDemandMemo), Resources: base, Goals: map[string]deployment.GoalResources{}, Compatible: true, AddressSources: map[string]deployment.ObjectRef{}}
	var err error
	var retired []services.RetiredNetwork
	if apps.network != nil {
		retired = apps.network.Authority.RetiredNetworks()
	}
	result.ManagedSources, err = projectManagedNetworkSources(s, base.Networks, retired)
	if err != nil {
		return result, err
	}
	objects := s.SharedObjects()
	keys := make([]string, 0, len(objects))
	for k, o := range objects {
		if o.Present {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var networks []tenancy.Network
	var reservations []tenancy.Reservation
	for _, key := range keys {
		if !strings.HasPrefix(key, "network/") && !strings.HasPrefix(key, "workload/") && !strings.HasPrefix(key, "ingress/") {
			continue
		}
		var head struct{ Kind string }
		if json.Unmarshal([]byte(objects[key].Value), &head) != nil || head.Kind == "" {
			// Management-owned TUN/Bridge rows also use native specs. Their
			// exact authority was already checked against the typed catalog;
			// absence of an app Goal does not make them legacy/unmapped.
			if _, managed := result.ManagedSources[key]; managed {
				continue
			}
			// A native spec outside an app Goal or a managed source has no
			// owner in managed mode.
			result.Compatible = false
			continue
		}
		decode := deployment.DecodeGoalResources
		if shared {
			decode = decodeGoalMemo
		}
		g, err := decode(p.Cluster, key, objects[key])
		if err != nil {
			return result, err
		}
		result.Goals[key] = g
		if g.Network != nil {
			networks = append(networks, *g.Network)
		}
		if g.Reservation != nil && (apps.takeover[key] == 0 || apps.takeover[key] != objects[key].Generation) {
			reservations = append(reservations, *g.Reservation)
		}
	}
	if shared {
		pruneGoalMemo(p.Cluster, result.Goals)
	}
	result.Resources.Networks, err = base.Networks.WithCommittedNetworks(networks)
	if err != nil {
		return result, err
	}
	reservations = append(reservations, supersededReservations(objects, apps)...)
	builds, err := p.imageBuildReservations(s)
	if err != nil {
		return result, err
	}
	reservations = append(reservations, builds...)
	result.Resources.Quotas, err = base.Quotas.WithCommittedReservations(reservations)
	if err != nil {
		return result, err
	}
	if err = checkProjectedNetworkReferences(p.Cluster, s, result); err != nil {
		return result, err
	}

	if result.Resources.Quotas.ValidateNetworks(result.Resources.Networks) != nil {
		return result, ErrCatalog
	}
	addressCount := 0
	for key, o := range objects {
		if !o.Present {
			continue
		}
		if g, ok := result.Goals[key]; ok {
			if g.Goal.Kind == "task" {
				var service deployment.ComposeService
				if json.Unmarshal(g.Goal.Config, &service) != nil {
					return result, ErrCatalog
				}
				for _, a := range service.Networks {
					if a.IPv4 != "" {
						addressCount++
					}
					if a.IPv6 != "" {
						addressCount++
					}
				}
			}
		} else if strings.HasPrefix(key, "workload/task/") {
			addressCount += 2
		}
	}
	result.Addresses, err = result.Resources.Networks.AddressPlan(max(1, addressCount))
	if err != nil {
		return result, err
	}
	if apps.network != nil {
		authority, err := apps.network.Authority.SyncPools(result.Resources.Networks)
		if err != nil {
			return result, err
		}
		// This is a read-only view of already committed holds. Capacity here is
		// storage for that complete view; tenant/node admission stays in Quotas.
		authority, err = authority.ResizeAddresses(max(1, addressCount+authority.AddressBook().Count()))
		if err != nil {
			return result, err
		}
		result.NetworkAuthority = &authority
		result.RouteConsumers = routeConsumerDemand(authority)
		result.Addresses = authority.AddressBook()
	}
	// Shape matching reserves/conflict-checks old space; only an exact signed
	// system-admin mapping qualifies it as a registered native source.
	bridges := map[string]string{}
	nativeSources := map[string]string{}
	for key, row := range result.ManagedSources {
		if row.Bridge != nil {
			id := row.Network.Tenant + "/" + row.Network.ID
			bridges[key] = id
			nativeSources[id] = key
		}
	}
	for _, key := range keys {
		if !strings.HasPrefix(key, "network/bridge/") {
			continue
		}
		if _, managed := result.ManagedSources[key]; managed {
			continue
		}
		if g, ok := result.Goals[key]; ok {
			if g.Network == nil {
				return result, ErrCatalog
			}
			networkID := g.Network.Tenant + "/" + g.Network.ID
			if prior, exists := nativeSources[networkID]; exists && prior != key {
				return result, ErrCatalog
			}
			nativeSources[networkID] = key
			bridges[key] = networkID
			continue
		}
		result.Compatible = false // a raw Bridge without an app Goal or managed source
	}
	for _, key := range keys {
		o := objects[key]
		if g, ok := result.Goals[key]; ok {
			if g.Goal.Kind != "task" {
				continue
			}
			var service deployment.ComposeService
			if json.Unmarshal(g.Goal.Config, &service) != nil {
				return result, ErrCatalog
			}
			for alias, attachment := range service.Networks {
				packetOwner, ownerErr := p.taskPacketOwner(s, g.Goal, alias, objects)
				if ownerErr != nil {
					return result, ownerErr
				}
				source := deployment.ResourceKey("bridge", g.Goal.Tenant, g.Goal.App, alias+"/"+g.Goal.Node)
				if _, exists := result.Goals[source]; !exists {
					source = deployment.ResourceKey("network-ref", g.Goal.Tenant, g.Goal.App, alias+"/"+g.Goal.Node)
				}
				parent, exists := result.Goals[source]
				if !exists || !hasSource(g.Goal, source, objects[source]) {
					return result, ErrCatalog
				}
				networkID := ""
				switch parent.Goal.Kind {
				case "bridge":
					if parent.Goal.Owner != packetOwner || parent.Network == nil {
						return result, ErrCatalog
					}
					networkID = parent.Network.Tenant + "/" + parent.Network.ID
				case "network-ref":
					var ref deployment.NetworkReference
					if json.Unmarshal(parent.Goal.Config, &ref) != nil || ref.Tenant != g.Goal.Tenant || ref.Node != g.Goal.Node || ref.Owner != packetOwner || ref.Owner != parent.Goal.Owner || !ref.RetainSource {
						return result, ErrCatalog
					}
					original, ok := objects[ref.Source.Key]
					if !ok || !original.Present || original.Revision != ref.Source.Revision || original.Generation != ref.Source.Generation || sha256.Sum256([]byte(original.Value)) != ref.Spec || bridges[ref.Source.Key] != ref.Tenant+"/"+ref.Network {
						return result, ErrCatalog
					}
					networkID = ref.Tenant + "/" + ref.Network
				default:
					return result, ErrCatalog
				}
				for family, address := range []string{attachment.IPv4, attachment.IPv6} {
					if address == "" {
						continue
					}
					ip, err := netip.ParseAddr(address)
					if err != nil {
						return result, err
					}
					result.AddressSources[ip.String()] = deployment.ObjectRef{Key: key, Revision: o.Revision, Generation: o.Generation}
					endpoint := key + "/" + alias + "/" + strconv.Itoa(family)
					if result.Addresses, err = setAsideAbandoned(result.Addresses, result.NetworkAuthority, apps, g.Goal.Tenant, g.Goal.App, key, endpoint, o.Generation); err != nil {
						return result, err
					}
					result.Addresses, err = projectStaticAddress(result.Addresses, result.NetworkAuthority, endpoint, hex.EncodeToString(packetOwner[:]), networkID, o.Generation, ip)
					if err != nil {
						return result, err
					}
				}
			}
			continue
		}
		if !strings.HasPrefix(key, "workload/task/") {
			continue
		}
		result.Compatible = false // a raw Task without an app Goal
	}
	if !result.Compatible && len(result.Goals) > 0 {
		return result, ErrCatalog
	}
	tunnelAddresses := map[netip.Addr]string{}
	for _, n := range result.Resources.Networks.AllNetworks() {
		for _, address := range n.TunnelAddresses {
			tunnelAddresses[address.Addr()] = n.Tenant + "/" + n.ID
		}
	}
	for key, g := range result.Goals {
		if g.Goal.Kind != "tunnel" {
			continue
		}
		t, err := deployment.ResolveTunnel(p.Cluster, key, objects[key], objects)
		if err != nil {
			return result, err
		}
		g.Tunnel = &t
		result.Goals[key] = g
		if t.Lifecycle.Released() {
			continue
		}
		for _, a := range t.Addresses {
			if old, exists := tunnelAddresses[a.Addr()]; exists && old != key {
				return result, ErrCatalog
			}
			tunnelAddresses[a.Addr()] = key
			for _, n := range result.Resources.Networks.AllNetworks() {
				for _, pool := range n.Pools {
					if pool.Prefix.Contains(a.Addr()) {
						return result, ErrCatalog
					}
				}
			}
		}
	}
	if err = p.projectMoveResources(s, apps, volumes, &result); err != nil {
		return result, err
	}
	if err = p.projectIngress(s, &result, apps); err != nil {
		return result, err
	}
	if err = p.projectPublishedPorts(s, &result, apps); err != nil {
		return result, err
	}
	sources, err := p.ManagedDNS(s)
	if err != nil {
		return result, err
	}
	result.ManagedDNSConsumers = managedDNSConsumerDemand(result, apps, sources)
	result.RunningOriginals = runningOriginals(objects, apps)
	if takeoverUsed(s) || apps.takeover != nil {
		if err = holdOriginalAddresses(&result, apps, apps.takeoverInputs || takeoverInputsUsed(s)); err != nil {
			return result, err
		}
	}
	if err = admitMoveConsumers(result); err != nil {
		return result, err
	}
	for _, allocation := range result.Addresses.Checkpoint().Allocations {
		if _, current := result.AddressSources[allocation.Address.String()]; !current {
			// Revision zero explicitly denotes a retained reservation without
			// a current Goal. Compile must refuse borrowing it, never infer Gone.
			result.AddressSources[allocation.Address.String()] = deployment.ObjectRef{Key: allocation.Endpoint, Generation: allocation.Generation}
		}
	}
	return result, nil
}

// setAsideAbandoned makes room for generation of endpoint when a takeover's
// new generation needs a third address: the abandoned one keeps its address
// until it is released (network.Book.SetAside).
func setAsideAbandoned(book network.Book, authority *services.Authority, apps Apps, tenant, app, key, endpoint string, generation uint64) (network.Book, error) {
	e, ok := apps.Execution(tenant, app)
	if !ok {
		return book, nil
	}
	left, ok := e.AbandonedAside(key)
	if !ok || left == generation {
		return book, nil
	}
	if _, held := book.AllocationOf(endpoint, left); !held {
		return book, nil
	}
	if _, has := book.AllocationOf(endpoint, generation); has || book.Room(endpoint) {
		return book, nil
	}
	next, err := book.SetAside(endpoint, left)
	if err != nil {
		return book, err
	}
	if authority != nil {
		candidate, err := authority.SetAside(endpoint, left)
		if err != nil {
			return book, err
		}
		*authority = candidate
		return candidate.AddressBook(), nil
	}
	return next, nil
}

func projectStaticAddress(book network.Book, authority *services.Authority, endpoint, owner, networkID string, generation uint64, address netip.Addr) (network.Book, error) {
	next, err := book.WithCommittedAllocation(endpoint, owner, networkID, generation, address)
	if err != nil || authority == nil {
		return next, err
	}
	allocation, found := next.AllocationOf(endpoint, generation)
	if !found {
		return book, ErrCatalog
	}
	candidate, err := authority.WithCommittedStaticAllocation(allocation, networkID)
	if err != nil {
		return book, err
	}
	*authority = candidate
	return candidate.AddressBook(), nil
}
func hasSource(g deployment.GoalCommand, key string, o state.Object) bool {
	return o.Present && o.Generation > 0 && slices.Contains(g.Dependencies, deployment.ObjectRef{Key: key, Revision: o.Revision, Generation: o.Generation})
}

// runningOriginals are the originals of every app whose Task object already
// holds a newer generation (deployment.Inventory.RunningOriginals).
func runningOriginals(objects map[string]state.Object, apps Apps) map[string]state.Object {
	out := map[string]state.Object{}
	for _, k := range slices.Sorted(maps.Keys(apps.entries)) {
		for key, o := range apps.entries[k].Inventory.RunningOriginals() {
			if now := objects[key]; now.Present && now.Generation > o.Generation {
				out[key] = o
			}
		}
	}
	return out
}

// supersededReservations holds the need of each surged original that still
// runs once its Task object moved to the new generation, so the quota covers
// both generations until the original is gone.
func supersededReservations(objects map[string]state.Object, apps Apps) []tenancy.Reservation {
	var out []tenancy.Reservation
	keys := slices.Sorted(maps.Keys(apps.entries))
	for _, k := range keys {
		for _, r := range apps.entries[k].Inventory.SupersededReservations() {
			task, _, _ := workload.ParkedTask(r.Key)
			if o := objects[task]; o.Present && o.Generation > r.Generation {
				out = append(out, r)
			}
		}
	}
	return out
}

// takeoverUsed reports whether an applied entry of s used
// buildinfo.AppDeploymentTakeoverV1: from then on a plan keeps off the
// addresses of a running original whose Task object holds a newer generation.
// Entries before it keep the old verdict, on every node and on replay.
func takeoverUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppDeploymentTakeoverV1)
}

// takeoverInputsUsed reports whether an applied entry of s used
// buildinfo.AppTakeoverInputsV1. From the first entry that names it on
// (Apps.takeoverInputs for that one), an abandoned generation that is no Task,
// such as a private input, holds no address. Other entries keep the old
// verdict, which refuses such a candidate.
func takeoverInputsUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppTakeoverInputsV1)
}

// secretScopePinsUsed reports whether an applied entry of s used
// buildinfo.AppSecretScopePinsV1. From the first entry that names it on, every
// compile of a stored plan reads its pinned app-scope secrets.
func secretScopePinsUsed(s state.State) bool {
	used, ok := s.FeaturesUsed()
	return ok && used.Has(buildinfo.AppSecretScopePinsV1)
}

// holdOriginalAddresses lists the addresses of the running originals, and of
// abandoned generations not let go yet, as taken (revision zero: no plan may
// borrow them).
func holdOriginalAddresses(r *ResourceProjection, apps Apps, tasksOnly bool) error {
	for key, original := range r.RunningOriginals {
		if err := holdGoalAddresses(r, key, original.Generation, original.Value); err != nil {
			return err
		}
	}
	for _, k := range slices.Sorted(maps.Keys(apps.entries)) {
		open := apps.entries[k].Inventory.OpenAbandoned()
		for _, key := range slices.Sorted(maps.Keys(open)) {
			if tasksOnly && !strings.HasPrefix(key, "workload/task/") {
				continue
			}
			if err := holdGoalAddresses(r, key, open[key].Result.Generation, open[key].Command.Value); err != nil {
				return err
			}
		}
	}
	return nil
}

func holdGoalAddresses(r *ResourceProjection, key string, generation uint64, goal string) error {
	var g deployment.GoalCommand
	var service deployment.ComposeService
	if json.Unmarshal([]byte(goal), &g) != nil || json.Unmarshal(g.Config, &service) != nil {
		return ErrCatalog
	}
	for _, a := range service.Networks {
		for _, address := range []string{a.IPv4, a.IPv6} {
			ip, err := netip.ParseAddr(address)
			if err != nil {
				continue
			}
			if _, current := r.AddressSources[ip.String()]; !current {
				r.AddressSources[ip.String()] = deployment.ObjectRef{Key: key, Generation: generation}
			}
		}
	}
	return nil
}
