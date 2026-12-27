// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/workload"
)

// NodeLimit is committed policy. Empty Tenant means the whole node; each
// nonempty tenant also needs its own limit. Zero capacity grants no capacity.
type NodeLimit struct {
	Tenant, Node          string
	Owner                 [32]byte
	Revision              uint64
	Capacity              workload.Resources
	Networks              uint64
	MaxConsumers          int `json:",omitempty"`
	PacketQueuePackets    int `json:",omitempty"`
	PacketQueueBytes      int `json:",omitempty"`
	MaxIngressInstances   int `json:",omitempty"`
	MaxIngressListeners   int `json:",omitempty"`
	MaxIngressRequests    int `json:",omitempty"`
	MaxIngressConnections int `json:",omitempty"`
	IngressBufferBytes    int `json:",omitempty"`
	// Default: no administrator set a node-wide limit for this server, so
	// it may use everything it has (Jay 2026-11-27): nothing sfcli counts
	// caps its CPU or memory (RAM and swap alike). It is not stored; every
	// server reads the same one from the membership (WithServerDefaults).
	// An administrator's `node quota set` replaces it.
	Default bool `json:",omitempty"`
	// Swap is the part of Capacity.Memory that is swap, not RAM: the
	// server lets workloads reserve RAM plus this much swap (Jay
	// 2026-11-27: a 16G swap partition, of which sfcli uses 8G). Only
	// node-wide limits have it.
	Swap uint64 `json:",omitempty"`
	// Adopted is where an adopted limit came from (an export of an older
	// cluster). Only the adopt command sets it; any other change of the limit
	// stores one without it, which is how a later import sees the limit was
	// changed here.
	Adopted *Adopted `json:",omitempty"`
}

// NewNodeLimit holds the values a new node-wide limit starts with for what
// is not given: the other limits of an administrator's first set, and those
// of a server's default limit.
//
// Jay 2026-11-29: networks and consumers have no default bound (the largest
// value a limit takes), the packet queue is 16 times the first one (256
// packets, 512KiB), and ingress is sized for a small public gateway such as
// a 1 vCPU VPS: 2048 requests at 64KiB of buffer each.
var NewNodeLimit = NodeLimit{
	Networks: maxNetworks, MaxConsumers: maxConsumers,
	PacketQueuePackets: 4096, PacketQueueBytes: 8 << 20,
	MaxIngressInstances: 16, MaxIngressListeners: 64, MaxIngressRequests: 2048,
	MaxIngressConnections: 16384, IngressBufferBytes: 128 << 20,
}

// The default ingress limits of a server once the cluster plans ingress with
// app-ingress-defaults (a request limit of 256 per ingress): twice the old
// request and buffer budget, the instance and connection limits unchanged.
const (
	RaisedMaxIngressRequests = 4096
	RaisedIngressBufferBytes = 256 << 20
)

// maxConsumers is the largest MaxConsumers a limit takes.
const maxConsumers = 65536

// DefaultCapacity is a default limit's capacity: more than any server has,
// so only the server itself bounds what runs on it. Sums of reservations
// stay far from overflow.
var DefaultCapacity = workload.Resources{CPU: 1 << 53, Memory: 1 << 62}

// DefaultNodeLimit is the node-wide limit of a server no administrator gave
// one: everything it has (DefaultCapacity), the rest is NewNodeLimit.
func DefaultNodeLimit(node string, owner [32]byte) NodeLimit {
	v := NewNodeLimit
	v.Node, v.Owner, v.Capacity, v.Default = node, owner, DefaultCapacity, true
	return v
}

// defaultLimit is DefaultNodeLimit with the raised ingress budget when the
// state says so (WithRaisedIngressDefaults).
func (q Quotas) defaultLimit(node string, owner [32]byte) NodeLimit {
	v := DefaultNodeLimit(node, owner)
	if q.raisedIngress {
		v.MaxIngressRequests, v.IngressBufferBytes = RaisedMaxIngressRequests, RaisedIngressBufferBytes
	}
	return v
}

// WithRaisedIngressDefaults gives the servers' default limits the raised
// ingress budget when on. Stored limits are never changed.
func (q Quotas) WithRaisedIngressDefaults(on bool) Quotas {
	q.raisedIngress = on
	return q
}

// Packet limits bound each owned TUN; the committed Networks limit bounds
// their node/tenant count. Zero grants no packet queue capacity.
func validPacketLimit(v NodeLimit) bool {
	return v.PacketQueuePackets >= 0 && v.PacketQueuePackets <= 65536 && v.PacketQueueBytes >= 0 && v.PacketQueueBytes <= 64<<20 && (v.PacketQueuePackets == 0) == (v.PacketQueueBytes == 0)
}

// Reservation owns desired budget, not a claim that a native task exists. Its
// generation identifies this budget slot. A native consumer must retain this
// original reference while binding its own goal/journal/pins, and return it only
// after their positive terminal proof. Native task generations are separate.
type Reservation struct {
	Key, Tenant, Node    string
	Owner                [32]byte
	Generation, Revision uint64
	Need                 workload.Resources
	Draining             bool
	ManagedRegistry      bool `json:",omitempty"`
}
type ReservationClosure struct {
	Schema                                     uint8
	Cluster                                    [32]byte
	Key, Node                                  string
	Owner                                      [32]byte
	Generation, DrainRevision                  uint64
	NativeGone                                 bool
	PendingNative, PendingRefs, PendingWriters uint64
	Signature                                  []byte
}

func ReservationClosureBytes(p ReservationClosure) []byte {
	p.Signature = nil
	raw, _ := json.Marshal(p)
	return append([]byte("sfc-resource-budget-closure-1\x00"), raw...)
}

type Quotas struct {
	// raisedIngress: the state used app-ingress-defaults, so a server's
	// default limit has the raised ingress budget (never stored).
	raisedIngress  bool
	ownerRotations []OwnerRotation
	ownerKeys      map[[32]byte]OwnerRotation
	cluster        [32]byte
	revision       uint64
	limits         map[string]NodeLimit
	reservations   map[string]Reservation
	// servers are the cluster's full members and their current keys
	// (WithServerDefaults): one with no node-wide limit has its default
	// one. They come from the membership, never from the stored record.
	servers map[string][32]byte
}

func NewQuotas(cluster [32]byte) (Quotas, error) {
	if cluster == ([32]byte{}) {
		return Quotas{}, ErrPolicy
	}
	return Quotas{ownerKeys: map[[32]byte]OwnerRotation{}, cluster: cluster, limits: map[string]NodeLimit{}, reservations: map[string]Reservation{}}, nil
}
func quotaKey(tenant, node string) string { return tenant + "/" + node }
func (q Quotas) Revision() uint64         { return q.revision }
func (q Quotas) Cluster() [32]byte        { return q.cluster }

// Limit is the limit of tenant ("" = node-wide) on node. A server with no
// node-wide limit has its default one (DefaultNodeLimit). A tenant with no
// limit of its own on a node shares the node-wide one with every other such
// tenant (Jay 2026-11-29): its limit is the node-wide one, marked Default
// with revision 0, so only the node-wide budget bounds it. Whether the
// tenant may use the node at all is the catalog's check (Authorize), never
// this one.
func (q Quotas) Limit(tenant, node string) (NodeLimit, bool) {
	v, ok := q.limits[quotaKey(tenant, node)]
	if ok {
		return v, true
	}
	if tenant == "" {
		if owner, member := q.servers[node]; member {
			return q.defaultLimit(node, owner), true
		}
		return v, false
	}
	shared, ok := q.Limit("", node)
	if !ok {
		return NodeLimit{}, false
	}
	shared.Tenant, shared.Default, shared.Revision, shared.Swap = tenant, true, 0, 0
	return shared, true
}

// WithServerDefaults gives every server in owners (node -> its current key)
// that has no node-wide limit its default one (DefaultNodeLimit).
func (q Quotas) WithServerDefaults(owners map[string][32]byte) Quotas {
	q.servers = maps.Clone(owners)
	return q
}

func (q Quotas) Reservation(id string) (Reservation, bool) { v, ok := q.reservations[id]; return v, ok }

// Limits are the stored limits and the servers' default ones.
func (q Quotas) Limits() []NodeLimit {
	out := q.storedLimits()
	for node, owner := range q.servers {
		if _, stored := q.limits[quotaKey("", node)]; !stored {
			out = append(out, q.defaultLimit(node, owner))
		}
	}
	slices.SortFunc(out, func(a, b NodeLimit) int {
		return strings.Compare(quotaKey(a.Tenant, a.Node), quotaKey(b.Tenant, b.Node))
	})
	return out
}

func (q Quotas) storedLimits() []NodeLimit {
	var out []NodeLimit
	for _, v := range q.limits {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b NodeLimit) int {
		return strings.Compare(quotaKey(a.Tenant, a.Node), quotaKey(b.Tenant, b.Node))
	})
	return out
}
func (q Quotas) Reservations() []Reservation {
	var out []Reservation
	for _, v := range q.reservations {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b Reservation) int { return strings.Compare(a.Key, b.Key) })
	return out
}
func validReservation(r Reservation) bool {
	key := r.Key
	// A surged original keeps its need under its parked key while it runs
	// next to its new generation (deployment.Inventory.SupersededReservations).
	if task, generation, parked := workload.ParkedTask(key); parked {
		if !strings.HasPrefix(task, "workload/task/") || generation != r.Generation {
			return false
		}
		key = task
	}
	p := strings.Split(key, "/")
	if len(p) != 5 && len(p) != 7 || p[0] != "workload" || p[1] != "task" && p[1] != "registry" && p[1] != "imagebuild" && p[1] != "imagebuild-cache-prune" {
		return false
	}
	if len(p) == 7 {
		ordinal, err := strconv.ParseUint(strings.TrimPrefix(p[6], "r"), 10, 32)
		if p[1] != "task" || p[5] != r.Node || err != nil || ordinal == 0 || ordinal > 128 || p[6] != "r"+strconv.FormatUint(ordinal, 10) {
			return false
		}
	}
	if (p[1] == "imagebuild" || p[1] == "imagebuild-cache-prune") && (len(p) != 5 || p[4] != "builder" || r.ManagedRegistry) {
		return false
	}
	// A cluster built-in registry has no tenant: "@cluster" in its key, and
	// it counts only against the node's own (cluster) limit.
	cluster := r.Tenant == "" && r.ManagedRegistry && p[1] == "registry" && p[2] == "@cluster"
	return (!r.ManagedRegistry || p[1] == "registry" && p[4] == "server") && (cluster || p[2] == r.Tenant && validID(p[2])) && validID(p[3]) && validID(p[4]) && validID(r.Node) && r.Owner != ([32]byte{}) && r.Generation > 0 && r.Revision >= r.Generation && (r.Need.CPU > 0 || r.Need.Memory > 0)
}
func (q Quotas) clone() (Quotas, error) {
	if q.cluster == ([32]byte{}) || q.limits == nil || q.reservations == nil || q.revision == ^uint64(0) {
		return q, ErrPolicy
	}
	n, _ := NewQuotas(q.cluster)
	n.servers = q.servers
	n.revision = q.revision + 1
	n.ownerRotations = q.OwnerRotations()
	for key, row := range q.ownerKeys {
		n.ownerKeys[key] = row
	}
	for k, v := range q.limits {
		n.limits[k] = v
	}
	for k, v := range q.reservations {
		n.reservations[k] = v
	}
	return n, nil
}

// Usage counts desired reservations, including every Draining/unknown resource.
func (q Quotas) Usage(tenant, node string) (workload.Resources, error) {
	var total workload.Resources
	for _, v := range q.reservations {
		if v.Node != node || tenant != "" && v.Tenant != tenant {
			continue
		}
		if v.Need.CPU > ^uint64(0)-total.CPU || v.Need.Memory > ^uint64(0)-total.Memory {
			return total, ErrPolicy
		}
		total.CPU += v.Need.CPU
		total.Memory += v.Need.Memory
	}
	return total, nil
}
func (n Networks) ReservedCount(tenant, node string) uint64 {
	var count uint64
	for _, v := range n.networks {
		if v.Node == node && (tenant == "" || v.Tenant == tenant) {
			count++
		}
	}
	for _, v := range n.changes {
		if changeActive(v) && v.Target.Node == node && (tenant == "" || v.Target.Tenant == tenant) {
			count++
		}
	}
	return count
}
func (q Quotas) Set(c access.Catalog, actor string, expected uint64, v NodeLimit, networks Networks) (Quotas, error) {
	if !c.SystemAllowed(actor) {
		return q, access.ErrDenied
	}
	// An administrator's limit is never a default one, and carries no
	// adoption: only Adopt makes that claim.
	v.Default = false
	v.Adopted = nil
	return q.set(c, expected, v, networks)
}

// Adopt is Set for a limit that comes from an export: the stored limit
// remembers the item it was made from.
func (q Quotas) Adopt(c access.Catalog, actor string, expected uint64, v NodeLimit, networks Networks, a Adopted) (Quotas, error) {
	if !c.SystemAllowed(actor) {
		return q, access.ErrDenied
	}
	if !a.valid() {
		return q, ErrPolicy
	}
	v.Default = false
	v.Adopted = &Adopted{ExportDigest: a.ExportDigest, OldID: a.OldID, OldRevision: a.OldRevision}
	return q.set(c, expected, v, networks)
}

// Unadopt takes an adopted limit back: it deletes the stored limit (the server
// then has its default node-wide limit again, a tenant shares the node-wide one),
// only when nothing is reserved under it and no network is held on it. The
// caller names the revision it read; a limit that is not adopted is never
// deleted here.
func (q Quotas) Unadopt(c access.Catalog, actor, tenant, node string, expected uint64, networks Networks) (Quotas, error) {
	if !c.SystemAllowed(actor) {
		return q, access.ErrDenied
	}
	key := quotaKey(tenant, node)
	v, ok := q.limits[key]
	if !ok || v.Adopted == nil || v.Revision != expected {
		return q, access.ErrConflict
	}
	used, err := q.Usage(tenant, node)
	if err != nil || used != (workload.Resources{}) || networks.ReservedCount(tenant, node) != 0 {
		return q, ErrPolicy
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	delete(n.limits, key)
	return n, nil
}

func (q Quotas) set(c access.Catalog, expected uint64, v NodeLimit, networks Networks) (Quotas, error) {
	if v.Swap > v.Capacity.Memory || v.Tenant != "" && v.Swap != 0 {
		return q, ErrPolicy
	}
	if networks.cluster != q.cluster || !validID(v.Node) || v.Tenant != "" && !validID(v.Tenant) || v.Owner == ([32]byte{}) || v.Revision != 0 || v.Networks > maxNetworks || v.MaxConsumers < 0 || v.MaxConsumers > maxConsumers || !validPacketLimit(v) || !validIngressLimit(v) {
		return q, ErrPolicy
	}
	if v.Tenant != "" {
		t, ok := c.Tenant(v.Tenant)
		if !ok || t.Phase != access.TenantActive {
			return q, access.ErrDenied
		}
	}
	old, exists := q.Limit(v.Tenant, v.Node)
	_, stored := q.limits[quotaKey(v.Tenant, v.Node)]
	// A default limit has revision 0: the first administrator limit over it
	// says 0 ("none yet"), as for a server or a tenant with none.
	if old.Revision != expected || !stored && len(q.limits) >= 8192 {
		return q, access.ErrConflict
	}
	used, err := q.Usage(v.Tenant, v.Node)
	held := networks.ReservedCount(v.Tenant, v.Node)
	if err != nil || used.CPU > v.Capacity.CPU || used.Memory > v.Capacity.Memory || held > v.Networks || exists && old.Owner != v.Owner && (used != (workload.Resources{}) || held != 0) {
		return q, ErrPolicy
	}
	if v.Tenant != "" {
		global, ok := q.Limit("", v.Node)
		if !ok || global.Owner != v.Owner || v.Capacity.CPU > global.Capacity.CPU || v.Capacity.Memory > global.Capacity.Memory || v.Networks > global.Networks || v.MaxConsumers > global.MaxConsumers || v.PacketQueuePackets > global.PacketQueuePackets || v.PacketQueueBytes > global.PacketQueueBytes || v.MaxIngressInstances > global.MaxIngressInstances || v.MaxIngressListeners > global.MaxIngressListeners || v.MaxIngressRequests > global.MaxIngressRequests || v.MaxIngressConnections > global.MaxIngressConnections || v.IngressBufferBytes > global.IngressBufferBytes {
			return q, ErrPolicy
		}
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	v.Revision = n.revision
	n.limits[quotaKey(v.Tenant, v.Node)] = v
	return n, nil
}
func (q Quotas) AdmitNetwork(c access.Catalog, actor, tenant, node string, owner [32]byte, n Networks) error {
	if tenant == "" || c.Authorize(actor, tenant, access.ManageNetwork, node) != nil {
		return access.ErrDenied
	}
	return q.admitScopes(tenant, node, owner, n)
}

// quotaScopes: a tenant network counts against the server-wide limit and its
// tenant's; a system network (no tenant) against the server-wide one only.
func quotaScopes(tenant string) []string {
	if tenant == "" {
		return []string{""}
	}
	return []string{"", tenant}
}

func (q Quotas) admitScopes(tenant, node string, owner [32]byte, n Networks) error {
	if n.cluster != q.cluster {
		return ErrPolicy
	}
	for _, scope := range quotaScopes(tenant) {
		limit, ok := q.Limit(scope, node)
		switch {
		case !ok:
			return ErrNoQuota
		case limit.Owner != owner:
			return ErrPolicy
		case n.ReservedCount(scope, node) >= limit.Networks:
			return ErrNetworkLimit
		}
	}
	return nil
}
func (q Quotas) Reserve(c access.Catalog, actor string, expected uint64, r Reservation) (Quotas, error) {
	return q.reserve(c, actor, expected, r, access.Deploy, "workload/task/", false)
}

// ReserveRegistry shares the same node/tenant budget and immutable slot core.
// It is an internal server consumer, never a synthetic container Task.
func (q Quotas) ReserveRegistry(c access.Catalog, actor string, expected uint64, r Reservation) (Quotas, error) {
	return q.reserve(c, actor, expected, r, access.ManageRegistry, "workload/registry/", true)
}
func (q Quotas) reserve(c access.Catalog, actor string, expected uint64, r Reservation, action access.Action, prefix string, managedRegistry bool) (Quotas, error) {
	if r.Tenant == "" {
		// Only a cluster built-in registry reserves without a tenant, for
		// the system administrator.
		if !managedRegistry || !c.SystemAllowed(actor) {
			return q, access.ErrDenied
		}
	} else if c.Authorize(actor, r.Tenant, action, r.Node) != nil {
		return q, access.ErrDenied
	}
	if expected != q.revision {
		return q, access.ErrConflict
	}
	if !strings.HasPrefix(r.Key, prefix) || r.ManagedRegistry || r.Generation != 0 || r.Revision != 0 || r.Draining || len(q.reservations) >= 16384 {
		return q, ErrPolicy
	}
	if _, exists := q.reservations[r.Key]; exists {
		return q, access.ErrConflict
	}
	r.Generation, r.Revision = q.revision+1, q.revision+1
	r.ManagedRegistry = managedRegistry
	if !validReservation(r) {
		return q, ErrPolicy
	}
	for _, scope := range []string{"", r.Tenant} {
		limit, ok := q.Limit(scope, r.Node)
		used, err := q.Usage(scope, r.Node)
		if !ok || limit.Owner != r.Owner || err != nil || used.CPU > limit.Capacity.CPU || used.Memory > limit.Capacity.Memory || r.Need.CPU > limit.Capacity.CPU-used.CPU || r.Need.Memory > limit.Capacity.Memory-used.Memory {
			return q, ErrPolicy
		}
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	n.reservations[r.Key] = r
	return n, nil
}
func (q Quotas) Drain(c access.Catalog, actor, key string, expected uint64) (Quotas, error) {
	r, ok := q.reservations[key]
	if !ok || r.Revision != expected {
		return q, access.ErrConflict
	}
	action := access.Deploy
	if r.ManagedRegistry {
		action = access.ManageRegistry
	}
	if c.AuthorizeCleanup(actor, r.Tenant, action) != nil {
		return q, access.ErrDenied
	}
	return q.drainOriginal(r)
}

// DrainRegistryOwner is only called after the adapter authenticates the exact
// installed owner and accepted registry parent. Revocation cannot erase its pin.
func (q Quotas) DrainRegistryOwner(key string, owner [32]byte, generation uint64) (Quotas, error) {
	r, ok := q.reservations[key]
	if !ok || !r.ManagedRegistry || r.Owner != owner || r.Generation != generation {
		return q, ErrPolicy
	}
	return q.drainOriginal(r)
}
func (q Quotas) drainOriginal(r Reservation) (Quotas, error) {
	if r.Draining {
		return q, nil
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	r.Draining, r.Revision = true, n.revision
	n.reservations[r.Key] = r
	return n, nil
}
func (q Quotas) Release(c access.Catalog, actor string, p ReservationClosure) (Quotas, error) {
	r, ok := q.reservations[p.Key]
	if !ok {
		return q, access.ErrConflict
	}
	action := access.Deploy
	if r.ManagedRegistry {
		action = access.ManageRegistry
	}
	if c.AuthorizeCleanup(actor, r.Tenant, action) != nil {
		return q, access.ErrDenied
	}
	return q.releaseOriginal(p, r)
}

// ReleaseRegistryOwner still requires the exact signed native closure. It is
// not exposed as an unprivileged metadata release operation.
func (q Quotas) ReleaseRegistryOwner(p ReservationClosure) (Quotas, error) {
	r, ok := q.reservations[p.Key]
	if !ok || !r.ManagedRegistry {
		return q, ErrPolicy
	}
	return q.releaseOriginal(p, r)
}

// ReleaseRegistryAbandoned lets a managed registry's reservation go when its
// server left the cluster for good (a node cleanup let the run go): the
// owner can no longer sign the closure. Only the reservation of exactly
// this generation goes.
func (q Quotas) ReleaseRegistryAbandoned(key string, generation uint64) (Quotas, error) {
	r, ok := q.reservations[key]
	if !ok || !r.ManagedRegistry || r.Generation != generation {
		return q, ErrPolicy
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	delete(n.reservations, key)
	return n, nil
}

func (q Quotas) releaseOriginal(p ReservationClosure, r Reservation) (Quotas, error) {
	if err := ValidateReservationClosure(q.cluster, r, p); err != nil {
		return q, err
	}
	n, err := q.clone()
	if err != nil {
		return q, err
	}
	delete(n.reservations, p.Key)
	return n, nil
}

// ValidateReservationClosure is shared by current release and retained source
// history. Verification does not mutate a reservation or grant native absence.
func ValidateReservationClosure(cluster [32]byte, r Reservation, p ReservationClosure) error {
	if cluster == ([32]byte{}) || !validReservation(r) || !r.Draining || p.Schema != 1 || p.Cluster != cluster || p.Key != r.Key || p.Node != r.Node || p.Owner != r.Owner || p.Generation != r.Generation || p.DrainRevision != r.Revision || !p.NativeGone || p.PendingNative != 0 || p.PendingRefs != 0 || p.PendingWriters != 0 || !ed25519.Verify(ed25519.PublicKey(r.Owner[:]), ReservationClosureBytes(p), p.Signature) {
		return ErrPolicy
	}
	return nil
}

type quotaSnapshot struct {
	Schema         uint8
	Cluster        [32]byte
	Revision       uint64
	Limits         []NodeLimit
	Reservations   []Reservation
	OwnerRotations []OwnerRotation `json:",omitempty"`
}

func (q Quotas) Encode() ([]byte, error) { return q.encode(true) }

// encode checks every reservation against its node-wide and tenant limits.
// A server's default node-wide limit comes from the membership
// (WithServerDefaults), which a just-decoded record does not have yet. With
// complete false, a missing node-wide limit is left to the caller's Encode
// after WithServerDefaults; every other check still runs.
func (q Quotas) encode(complete bool) ([]byte, error) {
	if !q.validateOwnerRotations() || q.cluster == ([32]byte{}) || q.limits == nil || q.reservations == nil || len(q.limits) > 8192 || len(q.reservations) > 16384 {
		return nil, ErrPolicy
	}
	totals := map[string]workload.Resources{}
	for k, v := range q.reservations {
		if k != v.Key || !validReservation(v) || v.Revision > q.revision {
			return nil, ErrPolicy
		}
		for _, scope := range []string{"", v.Tenant} {
			key := quotaKey(scope, v.Node)
			limit, ok := q.Limit(scope, v.Node)
			sum := totals[key]
			if v.Need.CPU > ^uint64(0)-sum.CPU || v.Need.Memory > ^uint64(0)-sum.Memory {
				return nil, ErrPolicy
			}
			if !ok && !complete {
				// Checked by Encode once the servers are known (a tenant with
				// no limit shares the server's default one).
			} else if !ok || !q.SameOwner(v.Node, limit.Owner, v.Owner) {
				return nil, ErrPolicy
			}
			sum.CPU += v.Need.CPU
			sum.Memory += v.Need.Memory
			totals[key] = sum
		}
	}
	for k, v := range q.limits {
		if k != quotaKey(v.Tenant, v.Node) || v.Default || !validID(v.Node) || v.Tenant != "" && !validID(v.Tenant) || v.Owner == ([32]byte{}) || v.Revision == 0 || v.Revision > q.revision || v.Adopted != nil && !v.Adopted.valid() || v.Networks > maxNetworks || v.MaxConsumers < 0 || v.MaxConsumers > maxConsumers || !validPacketLimit(v) || !validIngressLimit(v) {
			return nil, ErrPolicy
		}
		used := totals[k]
		if used.CPU > v.Capacity.CPU || used.Memory > v.Capacity.Memory {
			return nil, ErrPolicy
		}
	}
	return json.Marshal(quotaSnapshot{1, q.cluster, q.revision, q.storedLimits(), q.Reservations(), q.OwnerRotations()})
}
func DecodeQuotas(raw []byte) (Quotas, error) {
	var s quotaSnapshot
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 32<<20 || d.Decode(&s) != nil || s.Schema != 1 || len(s.Limits) > 8192 || len(s.Reservations) > 16384 {
		return Quotas{}, ErrPolicy
	}
	q, err := NewQuotas(s.Cluster)
	if err != nil {
		return q, err
	}
	q.revision = s.Revision
	q.ownerRotations = s.OwnerRotations
	for _, row := range s.OwnerRotations {
		if _, exists := q.ownerKeys[row.Old]; exists {
			return q, ErrPolicy
		}
		q.ownerKeys[row.Old] = row
	}
	for _, v := range s.Limits {
		k := quotaKey(v.Tenant, v.Node)
		if _, dup := q.limits[k]; dup {
			return q, ErrPolicy
		}
		q.limits[k] = v
	}
	for _, v := range s.Reservations {
		if _, dup := q.reservations[v.Key]; dup {
			return q, ErrPolicy
		}
		q.reservations[v.Key] = v
	}
	expected, err := q.encode(false)
	if err != nil || !bytes.Equal(raw, expected) {
		return q, ErrPolicy
	}
	return q, nil
}
func (q Quotas) ValidateNetworks(n Networks) error {
	if n.cluster != q.cluster {
		return ErrPolicy
	}
	counts := map[string]uint64{}
	add := func(v Network) error {
		for _, scope := range quotaScopes(v.Tenant) {
			key := quotaKey(scope, v.Node)
			limit, ok := q.Limit(scope, v.Node)
			if !ok || !q.SameOwner(v.Node, limit.Owner, v.Owner) || counts[key] >= limit.Networks {
				return ErrPolicy
			}
			counts[key]++
		}
		return nil
	}
	for _, v := range n.networks {
		if err := add(v); err != nil {
			return err
		}
	}
	for _, v := range n.changes {
		if changeActive(v) {
			if err := add(v.Target); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidateTenants joins the complete shared network graph to its current tenant
// authority. Disabled/retiring tenants retain owned resources for settlement.
func (n Networks) ValidateTenants(c access.Catalog) error {
	for _, v := range n.networks {
		if v.System {
			continue // cluster-owned, no tenant
		}
		t, ok := c.Tenant(v.Tenant)
		if !ok || t.Phase == access.TenantDeleted {
			return ErrPolicy
		}
	}
	for _, v := range n.changes {
		if changeActive(v) && !v.Target.System {
			t, ok := c.Tenant(v.Target.Tenant)
			if !ok || t.Phase == access.TenantDeleted {
				return ErrPolicy
			}
		}
	}
	return nil
}

func validIngressLimit(v NodeLimit) bool {
	return v.MaxIngressInstances >= 0 && v.MaxIngressInstances <= 128 && v.MaxIngressListeners >= 0 && v.MaxIngressListeners <= 256 && v.MaxIngressRequests >= 0 && v.MaxIngressRequests <= 65536 && v.MaxIngressConnections >= 0 && v.MaxIngressConnections <= 65536 && v.IngressBufferBytes >= 0 && v.IngressBufferBytes <= 256<<20
}
