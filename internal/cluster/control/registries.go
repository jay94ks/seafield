// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/jay94ks/seafield/internal/eventlog"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	registry "github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

const RegistriesKey = "control/registries"
const maxRegistries = 128

type RegistrySelection struct{ Tenant, ID string }
type RegistryPut struct{ Spec registry.Specification }
type RegistryObservation struct {
	At                int64
	Boot, Certificate [32]byte
}
type RegistryRun struct {
	Generation, SpecRevision uint64
	Spec                     registry.Specification
	Owner                    [32]byte
	Principal                string
	Definition, Origin       UserOperation
	Consumer                 volumes.Consumer
	Budget                   tenancy.Reservation
	Draining                 bool
	Ready                    *RegistryObservation `json:",omitempty"`
	// StartProblem is why the owner could not start this run yet; serving
	// clears it.
	StartProblem *RegistryStartProblem `json:",omitempty"`
}
type RegistryClosure struct {
	Run    RegistryRun
	Gone   volumes.Gone
	Budget tenancy.ReservationClosure
	// Abandoned: the node cleanup book revision that closed the run in place
	// of its owner's signatures (its server left the cluster for good).
	// Gone and Budget are empty then.
	Abandoned uint64 `json:",omitempty"`
}
type RegistryEntry struct {
	Spec                        registry.Specification
	Revision, Generation        uint64
	DataOwner                   [32]byte
	Initial, Definition, Origin UserOperation
	Deleted                     bool
	Active                      *RegistryRun     `json:",omitempty"`
	Closed                      *RegistryClosure `json:",omitempty"`
	// Adopted: the registry was registered from an export of an older
	// cluster (adopt-registry); its Initial is the signed adopt operation.
	Adopted *RegistryAdopted `json:",omitempty"`
}
type Registries struct {
	Revision uint64
	entries  map[string]RegistryEntry
}
type registryCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Entries  []RegistryEntry
}

func ownRegistry(r RegistryEntry) RegistryEntry {
	raw, _ := json.Marshal(r)
	var owned RegistryEntry
	_ = json.Unmarshal(raw, &owned)
	return owned
}
func (r Registries) Entry(tenant, id string) (RegistryEntry, bool) {
	e, ok := r.entries[tenant+"/"+id]
	return ownRegistry(e), ok
}
func (r Registries) Entries() []RegistryEntry {
	keys := make([]string, 0, len(r.entries))
	for k := range r.entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows := make([]RegistryEntry, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, ownRegistry(r.entries[key]))
	}
	return rows
}
func registryConsumer(cluster [32]byte, tenant, id string) string {
	raw, _ := json.Marshal(struct {
		Cluster    [32]byte
		Tenant, ID string
	}{cluster, tenant, id})
	hash := sha256.Sum256(append([]byte("sfc-registry-volume-consumer-1\x00"), raw...))
	return "registry-" + hex.EncodeToString(hash[:24])
}

func (p Policy) Registries(s state.State) (Registries, error) {
	result := Registries{entries: map[string]RegistryEntry{}}

	raw, revision, err := readCheckpoint(s, RegistriesKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return result, err
	}
	if raw == nil {
		return result, nil
	}
	var disk registryCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || revision == 0 || len(disk.Entries) > maxRegistries {
		return result, ErrCatalog
	}
	users, err := p.Catalog(s)
	if err != nil {
		return result, err
	}
	members, err := p.Members(s)
	if err != nil {
		return result, err
	}
	last := ""
	for _, entry := range disk.Entries {
		key := entry.Spec.Key()
		if key <= last || entry.Spec.Validate(p.Cluster) != nil || entry.Revision == 0 || entry.DataOwner == ([32]byte{}) || entry.Initial.VerifyOriginal(p.Cluster) != nil || !p.registryDefinition(entry.Spec, entry.Revision, entry.Definition, entry.Origin, entry.Adopted) {
			return result, ErrCatalog
		}
		initialSpec, initialOK := p.registrySpecOf(entry.Initial.Change)
		if entry.Adopted != nil && initialOK {
			initialSpec.Node = entry.Adopted.Node
		}
		if !initialOK || entry.Initial.Change.Action != "put-registry" && entry.Initial.Change.Action != AdoptRegistryAction || (entry.Initial.Change.Action == AdoptRegistryAction) != (entry.Adopted != nil) || entry.Initial.Change.Expected != 0 || initialSpec.Key() != key || initialSpec.Volume != entry.Spec.Volume {
			return result, ErrCatalog
		}
		historical, exists := members.Entry(initialSpec.Node)
		if !exists || !members.ResourceKeyForNode(historical.Peer.ID, entry.DataOwner) {
			return result, ErrCatalog
		}
		if _, ok := users.Tenant(entry.Spec.Tenant); !ok && entry.Spec.Tenant != "" {
			return result, ErrCatalog
		}
		if entry.Deleted && (entry.Spec.Enabled || entry.Active != nil) {
			return result, ErrCatalog
		}
		if run := entry.Active; run != nil {
			if run.Generation != entry.Generation || !p.validRegistryRun(*run, entry) {
				return result, ErrCatalog
			}
		}
		if closed := entry.Closed; closed != nil {
			run := closed.Run
			proof := closed.Budget
			if closed.Abandoned != 0 {
				if !p.validRegistryRun(run, entry) || run.Generation > entry.Generation || entry.Active != nil && run.Generation >= entry.Active.Generation || !run.Draining || closed.Gone.Signature != nil || closed.Budget.Signature != nil {
					return result, ErrCatalog
				}
			} else if !p.validRegistryRun(run, entry) || run.Generation > entry.Generation || entry.Active != nil && run.Generation >= entry.Active.Generation || !run.Draining || closed.Gone.Scope != run.Spec.Volume || closed.Gone.Consumer != run.Consumer || !closed.Gone.Stopped || !closed.Gone.MountsGone || !ed25519.Verify(run.Owner[:], volumes.GoneBytes(closed.Gone), closed.Gone.Signature) {
				return result, ErrCatalog
			}
			if closed.Abandoned == 0 && (proof.Schema != 1 || proof.Cluster != p.Cluster || proof.Owner != run.Owner || proof.Node != run.Spec.Node || proof.Key != run.Budget.Key || proof.Generation != run.Budget.Generation || proof.DrainRevision != run.Budget.Revision || !proof.NativeGone || proof.PendingNative != 0 || proof.PendingRefs != 0 || proof.PendingWriters != 0 || !ed25519.Verify(run.Owner[:], tenancy.ReservationClosureBytes(proof), proof.Signature)) {
				return result, ErrCatalog
			}
		}
		if entry.Active == nil && entry.Generation > 0 && (entry.Closed == nil || entry.Closed.Run.Generation != entry.Generation) {
			return result, ErrCatalog
		}
		result.entries[key] = entry
		last = key
	}
	result.Revision = revision
	if registryEndpoints(result) != nil {
		return result, ErrCatalog
	}
	return result, nil
}

// Both a live run and its closed receipt retain this same accepted identity.
func (p Policy) validRegistryRun(run RegistryRun, entry RegistryEntry) bool {
	if run.Generation == 0 || run.SpecRevision == 0 || run.SpecRevision > entry.Revision || run.Spec.Validate(p.Cluster) != nil || run.Spec.Key() != entry.Spec.Key() || run.Spec.Volume != entry.Spec.Volume || !run.Spec.Enabled || run.Owner == ([32]byte{}) {
		return false
	}
	if !p.registryDefinition(run.Spec, run.SpecRevision, run.Definition, run.Origin, entry.Adopted) || run.Principal != run.Origin.Session.User {
		return false
	}
	consumer := run.Consumer
	if consumer.ID != registryConsumer(p.Cluster, run.Spec.Tenant, run.Spec.ID) || consumer.Generation != run.Generation || !consumer.Writable || consumer.Owner.Key != run.Owner || consumer.Owner.Node != run.Spec.Node || consumer.Owner.Native == "" || consumer.OwnerRevision == 0 || consumer.Lease.Generation != run.Spec.Volume.Generation || consumer.Lease.Token == 0 {
		return false
	}
	budget := run.Budget
	if !budget.ManagedRegistry || budget.Key != run.Spec.BudgetKey() || budget.Need != run.Spec.Budget || budget.Tenant != run.Spec.Tenant || budget.Node != run.Spec.Node || budget.Owner != run.Owner || budget.Draining != run.Draining || budget.Generation == 0 || budget.Revision < budget.Generation {
		return false
	}
	return run.Ready == nil || run.Ready.At > 0 && run.Ready.Boot != ([32]byte{}) && run.Ready.Certificate != ([32]byte{})
}

// The last definition and the accepted start grant remain distinct. An enabled
// bit can change through start/stop; no other field can be rewritten without
// retaining the original signed put. Old runs keep their own accepted pair.
func (p Policy) registryDefinition(spec registry.Specification, revision uint64, definition, origin UserOperation, adopted *RegistryAdopted) bool {
	if revision == 0 || definition.VerifyOriginal(p.Cluster) != nil || origin.VerifyOriginal(p.Cluster) != nil || definition.Change.Action != "put-registry" && definition.Change.Action != AdoptRegistryAction || definition.Change.Expected >= revision || origin.Change.Expected >= revision {
		return false
	}
	defined, ok := p.registrySpecOf(definition.Change)
	if !ok {
		return false
	}
	if definition.Change.Action == AdoptRegistryAction {
		// The original names the node by the old cluster's id; the entry
		// keeps the id of the node adopted for it.
		if adopted == nil {
			return false
		}
		defined.Node = adopted.Node
	}
	defined.Enabled = spec.Enabled
	if defined != spec {
		return false
	}
	if origin.Change.Action == "put-registry" || origin.Change.Action == AdoptRegistryAction {
		a, aerr := EntryCommand(definition)
		b, berr := EntryCommand(origin)
		return aerr == nil && berr == nil && a == b
	}
	var start RegistrySelection
	return origin.Change.Action == "start-registry" && canonical(origin.Change.Payload, &start) == nil && start.Tenant == spec.Tenant && start.ID == spec.ID
}

var (
	errRegistryAuthorityInUse = errors.New("another registry serves that authority")
	errRegistryPortInUse      = errors.New("another registry uses that node port")
)

// registryEndpointCode is the result for a registry endpoint conflict: a
// deleted registry's still-running run keeps its endpoints until it closes.
func registryEndpointCode(err error) state.Code {
	switch {
	case errors.Is(err, errRegistryAuthorityInUse):
		return state.RegistryAuthorityInUse
	case errors.Is(err, errRegistryPortInUse):
		return state.RegistryPortInUse
	}
	return state.ConditionFailed
}

func registryEndpoints(book Registries) error {
	ports := map[string]string{}
	authorities := map[string]string{}
	for key, row := range book.entries {
		var specs []registry.Specification
		if !row.Deleted {
			specs = append(specs, row.Spec)
		}
		if row.Active != nil {
			specs = append(specs, row.Active.Spec)
		}
		for _, spec := range specs {
			// A dedicated TCP port per node avoids wildcard/dual-stack overlap.
			port := spec.Address[strings.LastIndex(spec.Address, ":")+1:]
			slot := spec.Node + "/" + port
			if old, ok := authorities[spec.Authority]; ok && old != key {
				return errRegistryAuthorityInUse
			}
			authorities[spec.Authority] = key
			if old, ok := ports[slot]; ok && old != key {
				return errRegistryPortInUse
			}
			ports[slot] = key
		}
	}
	return nil
}
func (p Policy) registryCheckpoint(s state.State, book Registries) (map[string][]byte, state.Code) {
	if book.Revision == ^uint64(0) {
		return nil, state.ConditionFailed
	}
	if err := registryEndpoints(book); err != nil {
		return nil, registryEndpointCode(err)
	}
	external, err := p.ExternalRegistries(s)
	if err != nil {
		return nil, state.Invalid
	}
	if externalRegistryScopes(external, book) != nil {
		return state.Refuse("the registry scopes overlap an external registry")
	}
	book.Revision++
	raw, err := json.Marshal(registryCheckpoint{1, p.Cluster, book.Revision, book.Entries()})
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, RegistriesKey, p.Cluster, p.TrustRoot, book.Revision, raw)
}

func (p Policy) registryVolume(v Volumes, spec registry.Specification) (registeredVolume, error) {
	e, ok := v.entries[volumeKey(spec.Volume)]
	owner, _ := e.State.Owner()
	if !ok || e.State.Scope() != spec.Volume || e.State.Deleting() || e.State.Deleted() || !e.State.RetainsData() || spec.Enabled && owner.Node != spec.Node || spec.Volume.TenantManaged() != e.State.Fixed() {
		return e, ErrCatalog
	}
	return e, nil
}
func (p Policy) validateRegistryRefs(book Registries, v Volumes, r Resources) error {
	for _, entry := range book.entries {
		if !entry.Deleted {
			if _, err := p.registryVolume(v, entry.Spec); err != nil {
				return err
			}
		}
		if run := entry.Active; run != nil {
			e, ok := v.entries[volumeKey(run.Spec.Volume)]
			if !ok || e.State.Scope() != run.Spec.Volume || !slices.Contains(e.State.Consumers(), run.Consumer) || !slices.Contains(e.Grants, volumeGrant{run.Consumer, run.Principal}) {
				return ErrCatalog
			}
			quota, ok := r.Quotas.Reservation(run.Spec.BudgetKey())
			if !ok || quota != run.Budget {
				return ErrCatalog
			}
			for _, tenant := range []string{"", run.Spec.Tenant} {
				limit, ok := r.Quotas.Limit(tenant, run.Spec.Node)
				if !ok || limit.Owner != run.Owner || limit.MaxConsumers < run.Spec.MaxRequests {
					return ErrCatalog
				}
			}
		}
	}
	// A registry's writer and budget cannot survive without their parent.
	for _, e := range v.entries {
		for _, consumer := range e.State.Consumers() {
			reserved := e.State.Scope().RegistryManaged()
			found := false
			for _, parent := range book.entries {
				reserved = reserved || consumer.ID == registryConsumer(p.Cluster, parent.Spec.Tenant, parent.Spec.ID)
				if parent.Active != nil && parent.Active.Consumer == consumer && parent.Active.Spec.Volume == e.State.Scope() {
					found = true
				}
			}
			if reserved && !found {
				return ErrCatalog
			}
		}
	}
	for _, q := range r.Quotas.Reservations() {
		if !q.ManagedRegistry {
			continue
		}
		found := false
		for _, parent := range book.entries {
			if parent.Active != nil && parent.Active.Budget == q {
				found = true
				break
			}
		}
		if !found {
			return ErrCatalog
		}
	}
	return nil
}

func (p Policy) authorizeRegistry(c access.Catalog, op UserOperation) error {
	return p.authorizeRegistryChange(c, op.Session, op.At, op.Change)
}

func (p Policy) authorizeRegistryChange(c access.Catalog, session access.Session, at int64, change Change) error {
	if err := c.OperationAllowed(session, change.Action); err != nil {
		return err
	}
	var selection RegistrySelection
	node := ""
	cleanup := change.Action == "stop-registry" || change.Action == "delete-registry"
	if change.Action == "put-registry" || change.Action == AdoptRegistryAction {
		spec, ok := p.registrySpecOf(change)
		if !ok || spec.Validate(p.Cluster) != nil {
			return access.ErrInvalid
		}
		selection = RegistrySelection{spec.Tenant, spec.ID}
		node = spec.Node
		if change.Action == AdoptRegistryAction {
			// An adoption names the node by its old id: the permission here is
			// the tenant's; the reduction checks it again on the node adopted
			// for that id (reduceRegistryAdopt). Whoever may not do either is
			// refused before anything of the cluster is told.
			return p.authorizeRegistryOn(c, session, at, spec.Tenant, "")
		}
	} else {
		if canonical(change.Payload, &selection) != nil || !validRegistryOwner(selection.Tenant) || selection.ID == "" {
			return access.ErrInvalid
		}
	}
	if cleanup {
		return p.authorizeRegistryOwner(c, session, at, selection.Tenant, access.ManageRegistry, "", true)
	}
	return p.authorizeRegistryOn(c, session, at, selection.Tenant, node)
}

// authorizeRegistryOn is the permission to run a registry of tenant on node:
// managing registries and managing volumes there.
func (p Policy) authorizeRegistryOn(c access.Catalog, session access.Session, at int64, tenant, node string) error {
	if err := p.authorizeRegistryOwner(c, session, at, tenant, access.ManageRegistry, node, false); err != nil {
		return err
	}
	return p.authorizeRegistryOwner(c, session, at, tenant, access.ManageVolumes, node, false)
}

// validRegistryOwner is a workspace ID, or "" for a cluster built-in
// registry (devel/design/cluster-images.md 1d).
func validRegistryOwner(tenant string) bool { return tenant == "" || validID(tenant) }

// authorizeRegistryOwner is action on a registry's owner: the workspace's
// action (cleanup contract when cleanup), or ManageCluster for a cluster
// built-in registry, which no workspace may change.
func (p Policy) authorizeRegistryOwner(c access.Catalog, session access.Session, at int64, tenant string, action access.Action, node string, cleanup bool) error {
	if tenant == "" {
		return c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, "", access.ManageCluster, "")
	}
	if cleanup {
		return c.AuthorizeSessionCleanup(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, action)
	}
	return c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), at, tenant, action, node)
}

func (p Policy) reduceRegistries(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if strings.HasPrefix(cmd.Actor, "node/") {
		return p.reduceRegistryReport(s, cmd)
	}
	if cmd.Kind != state.Module || cmd.Key != RegistriesKey || !strings.HasPrefix(cmd.Actor, "user/") {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeRegistry(users, op) != nil {
		return nil, state.Forbidden
	}
	book, err := p.Registries(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Action == AdoptRegistryAction {
		return p.reduceRegistryAdopt(s, users, book, op)
	}
	var spec registry.Specification
	var selection RegistrySelection
	if op.Change.Action == "put-registry" {
		var q RegistryPut
		if canonical(op.Change.Payload, &q) != nil {
			return nil, state.Invalid
		}
		spec = q.Spec
		selection = RegistrySelection{spec.Tenant, spec.ID}
	} else {
		if canonical(op.Change.Payload, &selection) != nil {
			return nil, state.Invalid
		}
	}
	key := selection.Tenant + "/" + selection.ID
	if held, err := p.RegistryMaintenancePending(s, selection.Tenant, selection.ID); err != nil || held {
		return state.Refuse("registry maintenance is pending")
	}
	entry, exists := book.entries[key]
	if op.Change.Action == "put-registry" && !exists {
		if op.Change.Expected != 0 {
			return nil, state.ConditionFailed
		}
		if len(book.entries) >= maxRegistries {
			return state.Refuse("the registries are full")
		}
		owner, err := p.nodeOwner(s, spec.Node)
		if err != nil {
			return nil, state.Forbidden
		}
		entry = RegistryEntry{Spec: spec, Revision: 1, DataOwner: owner, Initial: op, Definition: op, Origin: op}
	} else {
		if !exists || entry.Deleted {
			return state.Refuse("no such registry")
		}
		if entry.Revision != op.Change.Expected {
			return nil, state.ConditionFailed
		}
		switch op.Change.Action {
		case "put-registry":
			if spec.Volume != entry.Spec.Volume {
				return nil, state.Invalid
			}
			entry.Spec = spec
			entry.Definition = op
			entry.Origin = op
		case "start-registry":
			entry.Spec.Enabled = true
			entry.Origin = op
		case "stop-registry":
			entry.Spec.Enabled = false
		case "delete-registry":
			if entry.Spec.Enabled || entry.Active != nil {
				return state.Refuse("the registry is enabled or still running")
			}
			entry.Deleted = true
		default:
			return nil, state.Invalid
		}
		if entry.Revision == ^uint64(0) {
			return nil, state.Invalid
		}
		entry.Revision++
	}
	if !entry.Deleted {
		v, err := p.Volumes(s)
		if err != nil {
			return nil, state.Invalid
		}
		row, volumeErr := p.registryVolume(v, entry.Spec)
		owner, _ := row.State.Owner()
		if volumeErr != nil && !exists && v.volumeCreating(entry.Spec.Volume) {
			return nil, state.RegistryVolumeNotReady
		}
		if volumeErr != nil || !exists && owner.Node != entry.Spec.Node {
			return state.Refuse("the registry volume is not usable on that node")
		}
		if entry.Spec.Enabled {
			if p.registryEnabledAllowed(s, users, op.Session, op.At, entry.Spec) != nil {
				return nil, state.Forbidden
			}
		}
	}
	book.entries[key] = entry
	return p.registryCheckpoint(s, book)
}

// RegistryPage is metadata-only: no login bearer, private key or native Ready
// is invented from an enabled desired definition.
type RegistryView struct {
	Spec                 registry.Specification
	Revision, Generation uint64
	Deleted, Draining    bool
	Active               bool                        `json:",omitempty"`
	Observation          *RegistryObservation        `json:",omitempty"`
	StartProblem         *RegistryStartProblem       `json:",omitempty"`
	Maintenance          *RegistryMaintenanceSummary `json:",omitempty"`
	// Disabled: on a workspace page, a cluster built-in registry that
	// workspace turned off (set-tenant-registry-sources "builtin/<id>").
	Disabled bool `json:",omitempty"`
	// TenantsOff: on the cluster page, how many workspaces turned this
	// cluster built-in registry off.
	TenantsOff int `json:",omitempty"`
}

func (p Policy) RegistryPage(s state.State, session access.Session, now int64, tenant, after string) ([]RegistryView, string, error) {
	p, err := p.Current(s)
	if err != nil {
		return nil, "", err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, "", err
	}
	if tenant == "" {
		if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, "", access.ManageCluster, "") != nil {
			return nil, "", access.ErrDenied
		}
	} else if c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, tenant, access.Read, "") != nil && c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, tenant, access.ManageRegistry, "") != nil {
		return nil, "", access.ErrDenied
	}
	book, err := p.Registries(s)
	if err != nil {
		return nil, "", err
	}
	jobs, err := p.RegistryMaintenanceJobs(s)
	if err != nil {
		return nil, "", err
	}
	off := TenantRegistrySources{}
	var counts map[string]int
	if tenant != "" {
		if off, err = p.TenantRegistrySources(s, tenant); err != nil {
			return nil, "", err
		}
	} else if counts, err = p.TenantsOff(s); err != nil {
		return nil, "", err
	}
	var rows []RegistryView
	for _, entry := range book.Entries() {
		// A workspace page also lists the cluster built-in registries (they
		// sort first, "/" + ID), read-only there; a deleted one is left out.
		cluster := tenant != "" && entry.Spec.Tenant == "" && !entry.Deleted
		if entry.Spec.Tenant != tenant && !cluster || entry.Spec.Key() <= after {
			continue
		}
		if len(rows) == 8 {
			return rows, rows[len(rows)-1].Spec.Key(), nil
		}
		view := registryPublicView(entry)
		view.Maintenance = RegistryMaintenanceSummaryOf(jobs, entry.Spec.Tenant, entry.Spec.ID)
		view.Disabled = cluster && off.Off(ClusterSourceBuiltin+entry.Spec.ID)
		view.TenantsOff = counts[ClusterSourceBuiltin+entry.Spec.ID]
		rows = append(rows, view)
	}
	return rows, "", nil
}

// registriesBook is the RegistriesKey book (books.go).
var registriesBook = Book{
	Key: RegistriesKey,
	Actions: []string{
		"put-registry", AdoptRegistryAction, "start-registry", "stop-registry", "delete-registry",
	},
	Authorize:   catalogScope(Policy.authorizeRegistry),
	AdmitReport: Policy.admitRegistriesReport,
	Events:      registriesEvents,
	Reduce:      byKind(map[state.CommandKind]reducer{state.Module: Policy.reduceRegistries, state.ModuleReport: Policy.reduceRegistries}),
}

// admitRegistriesReport admits a node report on RegistriesKey before it is proposed.
func (p Policy) admitRegistriesReport(s state.State, cmd state.Command) error {
	_, err := p.registryReport(s, cmd)
	return err
}

// registriesEvents emits registry-stopped when a ready registry stopped.
func registriesEvents(p Policy, e EventInput, emit eventEmitter) error {
	if !e.rootChanged() {
		return nil
	}
	old, err := p.Registries(e.Before)
	if err != nil {
		return err
	}
	next, err := p.Registries(e.After)
	if err != nil {
		return err
	}
	keys := []string{}
	for key := range next.entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		n := next.entries[key]
		o := old.entries[key]
		was := o.Active != nil && o.Active.Ready != nil
		stopped := n.Active == nil && o.Active != nil || n.Active != nil && n.Active.Ready == nil
		if was && stopped {
			d := e.Base
			d.Resource = n.Spec.ID
			d.State = "stopped"
			emit("registry-stopped", "tenant", eventlog.Target{Tenant: n.Spec.Tenant, Node: n.Spec.Node}, d)
		}
	}
	return nil
}

// ClusterRegistryAllowed is a person's action on a cluster built-in registry
// (devel/design/cluster-images.md 1d): the system administrator may do
// everything; pushing still needs the registry-push action. Nobody else
// pushes or lists. A workspace's deployer may log in and pull, as from that
// workspace's own registry; whether a workspace turned the registry off is
// enforced where its Tasks and deploys use it (RegistryImagePermit).
func (p Policy) ClusterRegistryAllowed(c access.Catalog, session access.Session, action string, now int64) error {
	admin := c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, "", access.ManageCluster, "") == nil
	switch action {
	case "login", "pull":
		if admin {
			return nil
		}
		for _, t := range c.Tenants() {
			if t.Phase == access.TenantActive && c.AuthorizeSession(session, p.Cluster, p.Issuer(session.Issuer), now, t.ID, access.Deploy, "") == nil {
				return nil
			}
		}
	case "push":
		if admin && c.OperationAllowed(session, "registry-push") == nil {
			return nil
		}
	case "catalog":
		if admin {
			return nil
		}
	}
	return access.ErrDenied
}

// registryHoldsAuthority is whether entry serves or will serve authority. A
// deleted registry keeps it only while its last run still runs, as in
// registryEndpoints, so a new registry on a deleted one's authority is the
// one selected (lab 2026-11-29: builds and pulls kept choosing the deleted
// registry and were refused).
func registryHoldsAuthority(entry RegistryEntry, authority string) bool {
	if entry.Active != nil && entry.Active.Spec.Authority == authority {
		return true
	}
	return !entry.Deleted && entry.Spec.Authority == authority
}
