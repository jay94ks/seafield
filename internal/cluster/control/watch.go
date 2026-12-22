// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// A change watch tells a reader WHICH records a committed change touched,
// never their content: the reader reads the record it may see through its
// usual query (devel/design/web-live-updates.md). Records are found by
// comparing two states book by book; a book whose root revision did not move
// is not decoded.

// WatchKey names one record a reader can query.
type WatchKey struct {
	// Kind is "app", "volume", "network", "node", "tenant", "registry",
	// "registry-maintenance" (a built-in registry's GC and prune jobs, named
	// by the registry ID), "ingress", "dns", "certificate", "provider-account",
	// "acme-responder", "port-permit" (a tenant's port grant, named <node>/<ports>), "tenant-limit" (a node limit, named <tenant>/<node>; Tenant ""
	// for the cluster-wide limit), "build" / "build-context" / "build-policy" /
	// "build-upload" (an image build job, context, policy or upload, named by its
	// ID), "build-cache" (a build cache cleaning, named by its operation or
	// cache), "route" (a cross-tenant route, named <source
	// tenant>/<id> for both tenants), "user" (an account, named by its ID;
	// Tenant ""), "own-account" (the same account's own credentials and session
	// revocations, named by its ID; only that login hears of it), "tenant-members" (a tenant's memberships with the accounts'
	// digest, named by the tenant), "raft-compact" (a Raft log compaction
	// job, named by its
	// operation), or "ingress-point" / "ingress-slot" (an ingress
	// tree record, named by its ID; Tenant is the owner's, "" for a
	// cluster record).
	Kind string
	// Tenant is the owning tenant, "" for a cluster record (a node, a
	// member of the system network).
	Tenant string `json:",omitempty"`
	// Name is the record's own name in that query: the app name, the
	// volume key, the network ID, the node ID, the tenant ID, the registry
	// ID, the network ID of a managed DNS, the certificate ID.
	// An ingress record is named by its part: "block/<id>",
	// "drain/<app>/<node>", "gateway/<node>" or "history". Domains and
	// host requests are ingress-point records.
	Name string
	// User is the owner of a per-user record (a node shell session): it
	// and cluster managers hear of it.
	User string `json:",omitempty"`
}

// WatchRef is one changed record. Deleted is true when the record no longer
// exists in the newer state.
type WatchRef struct {
	WatchKey
	Deleted bool `json:",omitempty"`
}

// WatchRecords is the record → content digest map of one book.
type WatchRecords map[WatchKey][32]byte

// WatchBooks is every book a change watch follows, by its root key. Managed
// DNS is one row per network under services.ManagedDNSPrefix.
var WatchBooks = []string{AppsKey, TransitPermitsKey, VolumesKey, ResourcesKey, MembersKey, CatalogKey, RegistriesKey, RegistryMaintenanceKey, IngressManagementKey, IngressTreeKey, DNSRecordsKey, CertRecordsKey, ACMEResponderKey, PortPermitsKey, ProviderAccountsKey, VPSKey, NodeShellKey, CompactKey, BookRevisionsKey, ImageBuildCachePrunePrefix, ImageBuildCacheAutomaticPrefix, ImageBuildJobPrefix, ImageBuildContextPrefix, ImageBuildPolicyPrefix, ImageBuildUploadPrefix, services.ManagedDNSPrefix}

// BookRevisionsKey is a pseudo-book: one row per policy book in
// WatchedBookRevisions, whose value is only that book's root revision. A
// screen that reads such a book re-reads when its revision moves; the watch
// never decodes the book. The rows say that a book moved, never what it holds.
const BookRevisionsKey = "control/@book-revisions"

// WatchedBookRevisions are the books the pseudo-book follows: cluster and
// tenant policy books whose screens had no record-level watch.
var WatchedBookRevisions = []string{EgressKey, DNSUpstreamsKey, ClusterFirewallKey, RootGrantsKey, LifecycleKey, ExternalRegistriesKey, TenantRegistrySourcesKey, ImageMergeKey, BackupStoresKey, VaultKey}

// WatchBookRevision is the root row revision of book: it moves with every
// write to the book, so an unchanged revision means unchanged records. A
// book of many rows (a key prefix) folds every row's key and revision.
func WatchBookRevision(s state.State, book string) uint64 {
	if book == BookRevisionsKey {
		h := fnv.New64a()
		for _, k := range WatchedBookRevisions {
			var rev [8]byte
			binary.BigEndian.PutUint64(rev[:], s.Object(k).Revision)
			h.Write([]byte(k))
			h.Write([]byte{0})
			h.Write(rev[:])
		}
		return h.Sum64()
	}
	if !strings.HasSuffix(book, "/") {
		return s.Object(book).Revision
	}
	rows := s.Objects(book)
	keys := make([]string, 0, len(rows))
	for k := range rows {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := fnv.New64a()
	for _, k := range keys {
		var rev [8]byte
		binary.BigEndian.PutUint64(rev[:], rows[k].Revision)
		h.Write([]byte(k))
		h.Write([]byte{0})
		h.Write(rev[:])
	}
	return h.Sum64()
}

// WatchBookToken is what the watcher compares to know a book is unchanged
// since its last read: the root revision for a one-row book, and for a key
// prefix the subtree's object mark (a path-copy identity: a change under the
// prefix always changes it, a change elsewhere may, so it never misses). The
// mark costs one tree descent however many rows the prefix holds, where
// WatchBookRevision folds every row.
func WatchBookToken(s state.State, book string) any {
	if strings.HasSuffix(book, "/") {
		return s.ObjectsMark(book)
	}
	return WatchBookRevision(s, book)
}

func watchDigest(v any) ([32]byte, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(raw), true
}

// add folds one more value into key's digest. Several values under one key
// (a network's entries on each server) are folded in their sorted order by
// the caller.
func (r WatchRecords) add(k WatchKey, v any) bool {
	d, ok := watchDigest(v)
	if !ok {
		return false
	}
	if old, exists := r[k]; exists {
		d = sha256.Sum256(append(old[:], d[:]...))
	}
	r[k] = d
	return true
}

// WatchRecords reads the records of one book in s.
func (p Policy) WatchRecords(s state.State, book string) (WatchRecords, error) {
	out := WatchRecords{}
	switch book {
	case AppsKey:
		apps, err := p.ReadApps(s)
		if err != nil {
			return nil, err
		}
		for _, v := range apps.Records() {
			if !out.add(WatchKey{Kind: "app", Tenant: v.Tenant, Name: v.App}, v) {
				return nil, ErrCatalog
			}
		}
	case VolumesKey:
		v, err := p.Volumes(s)
		if err != nil {
			return nil, err
		}
		keys := make([]string, 0, len(v.entries))
		for k := range v.entries {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			e := v.entries[k]
			if !out.add(WatchKey{Kind: "volume", Tenant: e.State.Scope().Tenant, Name: k}, e) {
				return nil, ErrCatalog
			}
		}
	case ResourcesKey:
		r, err := p.Resources(s)
		if err != nil {
			return nil, err
		}
		for _, n := range r.Networks.AllNetworks() {
			tenant := n.Tenant
			if n.System {
				tenant = ""
			}
			if !out.add(WatchKey{Kind: "network", Tenant: tenant, Name: n.ID}, n) {
				return nil, ErrCatalog
			}
		}
		// A bridge shows on the networks of both ends (the tenants' network
		// screens read it), so it moves those networks' rows. No new kind.
		if !addBridgeDigests(out, r.Networks.AllNetworks(), r.Networks.AllBridges()) {
			return nil, ErrCatalog
		}
		// A cross-tenant route belongs to both ends: each tenant's screen
		// reads it, so the row is named once for the source tenant and once
		// for the destination tenant (same name, so a tab sees one route).
		for _, rt := range r.Networks.AllRoutes() {
			name := rt.Source.Tenant + "/" + rt.ID
			if !out.add(WatchKey{Kind: "route", Tenant: rt.Source.Tenant, Name: name}, rt) {
				return nil, ErrCatalog
			}
			if rt.Destination.Tenant != rt.Source.Tenant && !out.add(WatchKey{Kind: "route", Tenant: rt.Destination.Tenant, Name: name}, rt) {
				return nil, ErrCatalog
			}
		}
		// A node limit shows on its tenant's screens (the cluster-wide limit,
		// tenant "", on the cluster's): one row per limit.
		for _, l := range r.Quotas.Limits() {
			if !out.add(WatchKey{Kind: "tenant-limit", Tenant: l.Tenant, Name: l.Tenant + "/" + l.Node}, l) {
				return nil, ErrCatalog
			}
		}
	case MembersKey:
		d, err := p.Members(s)
		if err != nil {
			return nil, err
		}
		perNode := map[string][]any{}
		for _, e := range d.Entries {
			perNode[e.Peer.ID] = append(perNode[e.Peer.ID], e)
		}
		for _, x := range d.Drains {
			perNode[x.Node] = append(perNode[x.Node], x)
		}
		for _, x := range d.Cordons {
			perNode[x.Node] = append(perNode[x.Node], x)
		}
		for node, values := range perNode {
			for _, v := range values {
				if !out.add(WatchKey{Kind: "node", Tenant: "", Name: node}, v) {
					return nil, ErrCatalog
				}
			}
		}
	case CatalogKey:
		c, err := p.Catalog(s)
		if err != nil {
			return nil, err
		}
		tenants := c.Tenants()
		slices.SortFunc(tenants, func(a, b access.Tenant) int { return strings.Compare(a.ID, b.ID) })
		members := c.WatchMemberships()
		for _, t := range tenants {
			// The tenant list shows each login its own role there, so a
			// membership change also moves the tenant row every reader of the
			// tenant gets, not only the members page's row below.
			if !out.add(WatchKey{Kind: "tenant", Tenant: t.ID, Name: t.ID}, [2]any{t, members[t.ID]}) {
				return nil, ErrCatalog
			}
		}
		// The members page shows each member with the account's own flags,
		// and the users list shows every account: one row per user, and one
		// per tenant folding its memberships with the accounts' digest. Both
		// come from the catalog already decoded above.
		users := c.WatchUsers()
		for _, u := range users {
			if !out.add(WatchKey{Kind: "user", Name: u.ID}, u) {
				return nil, ErrCatalog
			}
		}
		// An account's own page (credentials, sessions) follows that account's
		// public record and its session revocations, so a revoke or a key
		// change refreshes "my sessions" and "my credentials" for that login.
		revocations := c.WatchRevocations()
		for _, u := range users {
			if !out.add(WatchKey{Kind: "own-account", Name: u.ID}, [2]any{u, revocations[u.ID]}) {
				return nil, ErrCatalog
			}
		}
		accounts, ok := watchDigest(users)
		if !ok {
			return nil, ErrCatalog
		}
		for _, t := range tenants {
			if !out.add(WatchKey{Kind: "tenant-members", Tenant: t.ID, Name: t.ID}, [2]any{members[t.ID], accounts}) {
				return nil, ErrCatalog
			}
		}
	case RegistriesKey:
		r, err := p.Registries(s)
		if err != nil {
			return nil, err
		}
		for _, e := range r.Entries() {
			if !out.add(WatchKey{Kind: "registry", Tenant: e.Spec.Tenant, Name: e.Spec.ID}, e) {
				return nil, ErrCatalog
			}
		}
	case RegistryMaintenanceKey:
		j, err := p.RegistryMaintenanceJobs(s)
		if err != nil {
			return nil, err
		}
		for _, row := range j.Records {
			if row.Change.External != nil {
				continue
			}
			if !out.add(WatchKey{Kind: "registry-maintenance", Tenant: row.Change.Tenant, Name: row.Change.RegistryID()}, row) {
				return nil, ErrCatalog
			}
		}
	case IngressManagementKey:
		b, err := p.IngressManagement(s)
		if err != nil {
			return nil, err
		}
		if !b.watchRecords(out) {
			return nil, ErrCatalog
		}
	case IngressTreeKey:
		b, err := p.IngressTree(s)
		if err != nil {
			return nil, err
		}
		for id, pt := range b.Tree.Points {
			if !out.add(WatchKey{Kind: "ingress-point", Tenant: pt.Owner.Tenant, Name: id}, pt) {
				return nil, ErrCatalog
			}
		}
		for id, sl := range b.Tree.Slots {
			if !out.add(WatchKey{Kind: "ingress-slot", Tenant: sl.Owner.Tenant, Name: id}, sl) {
				return nil, ErrCatalog
			}
		}
	case DNSRecordsKey:
		b, err := p.DNSRecords(s)
		if err != nil {
			return nil, err
		}
		for name, d := range b.Docs {
			if !out.add(WatchKey{Kind: "dns-records", Tenant: d.Owner.Tenant, Name: name}, d) {
				return nil, ErrCatalog
			}
		}
	case ACMEResponderKey:
		b, err := p.ACMEResponder(s)
		if err != nil {
			return nil, err
		}
		if b.Responder != nil && !out.add(WatchKey{Kind: "acme-responder", Tenant: "", Name: "acme-responder"}, b.Responder) {
			return nil, ErrCatalog
		}
	case PortPermitsKey:
		b, err := p.PortPermits(s)
		if err != nil {
			return nil, err
		}
		for _, r := range b.Permits {
			if !out.add(WatchKey{Kind: "port-permit", Tenant: r.Tenant, Name: r.Node + "/" + r.String()}, r) {
				return nil, ErrCatalog
			}
		}
	case TransitPermitsKey:
		b, err := p.TransitPermits(s)
		if err != nil {
			return nil, err
		}
		for _, r := range b.Permits {
			if !out.add(WatchKey{Kind: "transit-permit", Tenant: "", Name: r.Relay}, r) {
				return nil, ErrCatalog
			}
		}
	case CertRecordsKey:
		b, err := p.CertRecords(s)
		if err != nil {
			return nil, err
		}
		for _, r := range b.Records {
			if !out.add(WatchKey{Kind: "certificate", Tenant: "", Name: r.ID.String()}, r) {
				return nil, ErrCatalog
			}
		}
	case ProviderAccountsKey:
		c, err := p.ProviderAccounts(s)
		if err != nil {
			return nil, err
		}
		for _, a := range c.Accounts {
			if !out.add(WatchKey{Kind: "provider-account", Name: a.Name}, a.Public(c.Uses)) {
				return nil, ErrCatalog
			}
		}
	case VPSKey:
		v, err := p.VPS(s)
		if err != nil {
			return nil, err
		}
		for _, a := range v.Settings {
			if !out.add(WatchKey{Kind: "vps", Name: "account/" + a.Name}, a) {
				return nil, ErrCatalog
			}
		}
		for _, x := range v.Servers {
			if !out.add(WatchKey{Kind: "vps", Name: string("server/" + x.Name)}, x) {
				return nil, ErrCatalog
			}
		}
	case BookRevisionsKey:
		for _, k := range WatchedBookRevisions {
			if o := s.Object(k); o.Present && !out.add(WatchKey{Kind: "book", Name: k}, o.Revision) {
				return nil, ErrCatalog
			}
		}
	case CompactKey:
		c, err := p.Compactions(s)
		if err != nil {
			return nil, err
		}
		for _, r := range c.Records {
			if !out.add(WatchKey{Kind: "raft-compact", Name: r.Job.Operation}, r) {
				return nil, ErrCatalog
			}
		}
	case ImageBuildCachePrunePrefix, ImageBuildCacheAutomaticPrefix, ImageBuildJobPrefix, ImageBuildContextPrefix, ImageBuildPolicyPrefix, ImageBuildUploadPrefix:
		// Build records: one row per record, so only the rows of this prefix
		// are listed and none is decoded. A write to any other build record
		// leaves this prefix's mark alone.
		kind := buildWatchKinds[book]
		for key, obj := range s.Objects(book) {
			if !obj.Present {
				continue
			}
			tenant, id, ok := strings.Cut(strings.TrimPrefix(key, book), "/")
			if !ok || tenant == "" || id == "" || !out.add(WatchKey{Kind: kind, Tenant: tenant, Name: id}, obj.Value) {
				return nil, ErrCatalog
			}
		}
	case NodeShellKey:
		b, err := p.NodeShells(s)
		if err != nil {
			return nil, err
		}
		if !out.add(WatchKey{Kind: "node-shell", Name: "policy"}, b.Policy) {
			return nil, ErrCatalog
		}
		for _, r := range b.Readiness {
			if !out.add(WatchKey{Kind: "node-shell", Name: "node/" + r.Node}, r) {
				return nil, ErrCatalog
			}
		}
		for _, r := range b.Records {
			if !out.add(WatchKey{Kind: "node-shell-session", Name: r.Session.SessionID, User: r.Session.User}, r) {
				return nil, ErrCatalog
			}
		}
	case services.ManagedDNSPrefix:
		sources, err := p.ManagedDNS(s)
		if err != nil {
			return nil, err
		}
		for _, v := range sources {
			if !out.add(WatchKey{Kind: "dns", Tenant: v.Definition.Tenant, Name: v.Definition.Network}, v) {
				return nil, ErrCatalog
			}
		}
	default:
		return nil, ErrCatalog
	}
	return out, nil
}

// watchRecords names the ingress book's records. Mappings are not here:
// they follow from app goals, whose "app" records already move.
func (b IngressManagement) watchRecords(out WatchRecords) bool {
	ok := true
	add := func(tenant, name string, v any) {
		ok = out.add(WatchKey{Kind: "ingress", Tenant: tenant, Name: name}, v) && ok
	}
	for _, r := range b.Blocks {
		add(r.Block.Tenant, "block/"+r.Block.ID, r)
	}
	for _, r := range b.Drains {
		add(r.Tenant, "drain/"+r.App+"/"+r.Node, r)
	}
	for _, r := range b.NodeGatewaysRecords {
		add("", "gateway/"+r.Node, r)
	}
	for _, r := range b.History {
		add(r.Tenant, "history", r)
	}
	return ok
}

// WatchDiff is every record that differs between older and newer, in a
// stable order.
func WatchDiff(older, newer WatchRecords) []WatchRef {
	var out []WatchRef
	for k, d := range newer {
		if old, ok := older[k]; !ok || old != d {
			out = append(out, WatchRef{WatchKey: k})
		}
	}
	for k := range older {
		if _, ok := newer[k]; !ok {
			out = append(out, WatchRef{WatchKey: k, Deleted: true})
		}
	}
	slices.SortFunc(out, func(a, b WatchRef) int {
		return strings.Compare(a.Kind+"\x00"+a.Tenant+"\x00"+a.Name, b.Kind+"\x00"+b.Tenant+"\x00"+b.Name)
	})
	return out
}

// addBridgeDigests folds each bridge into the existing network rows of its two
// ends: a member network of the end's tenant whose logical name (or ID) is the
// end's network. A bridge whose end has no network row moves nothing.
func addBridgeDigests(out WatchRecords, networks []tenancy.Network, bridges []tenancy.VirtualBridge) bool {
	for _, b := range bridges {
		for _, e := range []tenancy.BridgeEnd{b.A, b.B} {
			for _, n := range networks {
				if n.System || n.Tenant != e.Tenant || (n.Logical != e.Network && n.ID != e.Network) {
					continue
				}
				if !out.add(WatchKey{Kind: "network", Tenant: n.Tenant, Name: n.ID}, b) {
					return false
				}
			}
		}
	}
	return true
}
