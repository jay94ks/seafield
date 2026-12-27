// SPDX-License-Identifier: Apache-2.0

// Package exportsnapshot reads the old cluster for the export from one decoded
// state snapshot held in memory. It composes the per-kind converters of
// exportsource into an exportbundle.Source. It runs in the 0.1.2.44 sfcli. The
// snapshot never touches disk here; only the bundle is written.
package exportsnapshot

import (
	"context"
	"errors"
	"fmt"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportsource"
	"github.com/jay94ks/seafield/internal/imagebuild"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// ErrKindNotExportable is returned for a kind this build cannot read yet. It
// is loud on purpose: a missing kind would break the one-to-one check.
var ErrKindNotExportable = errors.New("exportsnapshot: this kind cannot be exported by this build")

// Snapshot is one moment of the old cluster: the decoded state, the policy
// that reads it, and when it was taken (Unix ms).
type Snapshot struct {
	Policy control.Policy
	State  state.State
	At     uint64
}

// Source reads records from a Snapshot. Reads are pure functions of the
// snapshot, so List and IDs of one kind always agree.
type Source struct {
	snap Snapshot
}

// New returns a Source over snap.
func New(snap Snapshot) *Source { return &Source{snap: snap} }

var _ exportbundle.Source = (*Source)(nil)

// Supported lists the kinds this build can read, in bundle order.
func Supported() []string {
	var out []string
	for _, k := range exportbundle.Kinds {
		if _, ok := readers[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

// Missing lists the kinds of the bundle this build cannot read.
func Missing() []string {
	var out []string
	for _, k := range exportbundle.Kinds {
		if _, ok := readers[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

type reader func(Snapshot) ([]exportbundle.Record, error)

var readers = map[string]reader{
	"virtual-apps": func(s Snapshot) ([]exportbundle.Record, error) {
		b, err := s.Policy.VirtualApps(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		return exportsource.VirtualApps(b, live)
	},
	"vpn-addresses": func(s Snapshot) ([]exportbundle.Record, error) {
		b, err := s.Policy.VPNAddresses(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		return exportsource.VPNAddresses(b, live)
	},
	"networks": func(s Snapshot) ([]exportbundle.Record, error) {
		r, err := s.Policy.Resources(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.Networks(r.Networks.AllNetworks())
	},
	"network-dns": func(s Snapshot) ([]exportbundle.Record, error) {
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		sources, err := s.Policy.ManagedDNS(s.State)
		if err != nil {
			return nil, err
		}
		var facts []exportsource.NetworkDNSFact
		for key, src := range sources {
			if d := src.Definition; live[d.Tenant] {
				facts = append(facts, exportsource.NetworkDNSFact{Tenant: d.Tenant, Network: d.Network, Revision: s.State.Object(key).Revision, Policy: d.Policy})
			}
		}
		return exportsource.NetworkDNS(facts)
	},
	"domains": func(s Snapshot) ([]exportbundle.Record, error) {
		t, err := s.Policy.IngressTree(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.Domains(t.Tree)
	},
	"nodes": func(s Snapshot) ([]exportbundle.Record, error) {
		facts, _, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		return exportsource.Nodes(facts)
	},
	"storage": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		c, err := s.Policy.NodeStorage(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		roots := c.Roots()
		for i := range roots {
			var keep []string
			for _, t := range roots[i].Definition.Tenants {
				if live[t] {
					keep = append(keep, t)
				}
			}
			roots[i].Definition.Tenants = keep
		}
		return exportsource.Storage(roots, names)
	},
	"registries": func(s Snapshot) ([]exportbundle.Record, error) {
		hosted, err := s.Policy.Registries(s.State)
		if err != nil {
			return nil, err
		}
		vols, err := volumeRecords(s)
		if err != nil {
			return nil, err
		}
		exported := map[string]bool{}
		for _, v := range vols {
			exported[v.OldID] = true
		}
		var mine []exportsource.HostedRegistry
		for _, e := range hosted.Entries() {
			if !e.Deleted {
				mine = append(mine, exportsource.HostedRegistry{Spec: e.Spec, Revision: e.Revision, Life: e.Initial.Change.Expected})
			}
		}
		hostedRecords, err := exportsource.HostedRegistries(mine, exported)
		if err != nil {
			return nil, err
		}
		ext, err := s.Policy.ExternalRegistries(s.State)
		if err != nil {
			return nil, err
		}
		var live []exportsource.ExternalRegistry
		for _, e := range ext {
			if !e.Deleted {
				live = append(live, exportsource.ExternalRegistry{Spec: e.Spec, Revision: e.Revision})
			}
		}
		external, err := exportsource.ExternalRegistries(live)
		if err != nil {
			return nil, err
		}
		cat, err := s.Policy.Catalog(s.State)
		if err != nil {
			return nil, err
		}
		off, rev := map[string][]string{}, map[string]uint64{}
		for _, t := range cat.Tenants() {
			if t.Phase == access.TenantDeleted {
				continue
			}
			ts, err := s.Policy.TenantRegistrySources(s.State, t.ID)
			if err != nil {
				return nil, err
			}
			off[t.ID], rev[t.ID] = ts.Disabled, ts.Revision
		}
		sources, err := exportsource.TenantSourcesOff(off, rev)
		if err != nil {
			return nil, err
		}
		return append(append(external, hostedRecords...), sources...), nil
	},
	"egress": func(s Snapshot) ([]exportbundle.Record, error) {
		b, err := s.Policy.Egress(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		all := []exportsource.PolicyRecord{{Scope: "cluster", Rec: b.Cluster}}
		for t, r := range b.Tenants {
			if live[t] {
				all = append(all, exportsource.PolicyRecord{Scope: "tenant/" + t, Rec: r})
			}
		}
		for a, r := range b.ClusterApps {
			all = append(all, exportsource.PolicyRecord{Scope: "clusterapp/" + a, Rec: r})
		}
		return exportsource.PolicyRecords(all, "")
	},
	"dns-upstreams": func(s Snapshot) ([]exportbundle.Record, error) {
		d, err := s.Policy.DNSUpstreams(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		all := []exportsource.PolicyRecord{{Scope: "cluster", Rec: d.Global}}
		for t, r := range d.Tenants {
			if live[t] {
				all = append(all, exportsource.PolicyRecord{Scope: "tenant/" + t, Rec: r})
			}
		}
		keep := d.FailureKeep
		if keep == control.DefaultDNSFailureKeep {
			keep = ""
		}
		return exportsource.PolicyRecords(all, keep)
	},
	"cluster-firewall": func(s Snapshot) ([]exportbundle.Record, error) {
		f, err := s.Policy.ClusterFirewall(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.ClusterFirewall(f)
	},
	"backup-stores": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		b, err := s.Policy.BackupStores(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		var all []exportsource.BackupStoreSource
		for _, x := range b.Stores {
			var tenants []string
			for _, t := range x.Tenants {
				if live[t] {
					tenants = append(tenants, t)
				}
			}
			all = append(all, exportsource.BackupStoreSource{Node: x.Node, Name: x.Name, Path: x.Path, AllTenants: x.AllTenants, Tenants: tenants, Keep: x.Keep, Revision: x.Revision})
		}
		return exportsource.BackupStores(all, names)
	},
	"quotas": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		r, err := s.Policy.Resources(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		var limits []tenancy.NodeLimit
		for _, l := range r.Quotas.Limits() {
			if l.Tenant == "" || live[l.Tenant] {
				limits = append(limits, l)
			}
		}
		return exportsource.Quotas(limits, names)
	},
	"diagnostics-read": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		b, err := s.Policy.DiagnosticsReads(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.DiagnosticsReads(b.Grants, names)
	},
	"dns-records": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		b, err := s.Policy.DNSRecords(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.DNSRecords(b.Docs, names)
	},
	"image-merge": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		m, err := s.Policy.ImageMerge(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.ImageMerge(m.On, names)
	},
	"node-shell": func(s Snapshot) ([]exportbundle.Record, error) {
		_, names, err := nodeFacts(s)
		if err != nil {
			return nil, err
		}
		b, err := s.Policy.NodeShells(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.NodeShell(b.Policy, names)
	},
	"checker-policies": func(s Snapshot) ([]exportbundle.Record, error) {
		c, err := s.Policy.Lifecycles(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		return exportsource.CheckerPolicies(c, live)
	},
	"access-settings": func(s Snapshot) ([]exportbundle.Record, error) {
		c, err := s.Policy.Catalog(s.State)
		if err != nil {
			return nil, err
		}
		live, err := liveTenants(s)
		if err != nil {
			return nil, err
		}
		var grants []access.VolumeFileFolderGrant
		for _, t := range c.Tenants() {
			if live[t.ID] {
				grants = append(grants, c.VolumeFileGrants(t.ID, "", "", "")...)
			}
		}
		return exportsource.AccessSettings(c.NodeCLI(), c.Clock(), c.Access(), grants)
	},
	"image-build-policies": func(s Snapshot) ([]exportbundle.Record, error) {
		b, names, live, err := buildInputs(s)
		if err != nil {
			return nil, err
		}
		var specs []imagebuild.Policy
		revs := map[string]uint64{}
		for _, r := range b.Policies {
			if !r.Deleted {
				specs = append(specs, r.Spec)
				revs[r.Spec.Tenant] = r.Revision
			}
		}
		return exportsource.BuildPolicies(specs, revs, names, live)
	},
	"image-build-contexts": func(s Snapshot) ([]exportbundle.Record, error) {
		b, names, live, err := buildInputs(s)
		if err != nil {
			return nil, err
		}
		var specs []imagebuild.ContextSpec
		revs := map[string]uint64{}
		for _, r := range b.Contexts {
			if !r.Deleted {
				specs = append(specs, r.Spec)
				revs[r.Spec.Tenant+"/"+r.Spec.ID] = r.Revision
			}
		}
		return exportsource.BuildContexts(specs, revs, names, live)
	},
	"users": func(s Snapshot) ([]exportbundle.Record, error) {
		u, _, err := userRecords(s)
		return u, err
	},
	"user-credentials": func(s Snapshot) ([]exportbundle.Record, error) {
		_, c, err := userRecords(s)
		return c, err
	},
	"volumes": volumeRecords,
	"apps": func(s Snapshot) ([]exportbundle.Record, error) {
		recs, _, err := appRecords(s)
		return recs, err
	},
	"tenants": func(s Snapshot) ([]exportbundle.Record, error) {
		c, err := s.Policy.Catalog(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.Tenants(c.Tenants())
	},
	"group": func(s Snapshot) ([]exportbundle.Record, error) {
		g, _, err := vaultRecords(s)
		return g, err
	},
	"secrets": func(s Snapshot) ([]exportbundle.Record, error) {
		_, r, err := vaultRecords(s)
		return r, err
	},
	"certs": func(s Snapshot) ([]exportbundle.Record, error) {
		c, err := s.Policy.Certificates(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.Certificates(c)
	},
}

// Missing lists the kinds this source cannot read; Run refuses while any.
func (s *Source) Missing() []string { return Missing() }

// nodeFacts reads the servers of the snapshot: what the export carries of each
// and the problem that stops it (a server that is leaving or not yet a full
// member), plus the map from a server's ID to its name for the storage roots.
func nodeFacts(s Snapshot) ([]exportsource.NodeFact, map[string]string, error) {
	d, err := s.Policy.Members(s.State)
	if err != nil {
		return nil, nil, err
	}
	draining := map[string]bool{}
	for _, dr := range d.Drains {
		draining[dr.Node] = true
	}
	var facts []exportsource.NodeFact
	names := map[string]string{}
	for _, e := range d.Entries {
		if d.Gone(e.Peer.ID) {
			continue
		}
		name := string(config.PeerName(e.Peer))
		names[e.Peer.ID] = name
		f := exportsource.NodeFact{Name: name, ID: e.Peer.ID, Revision: e.Revision, Owners: nodeOwners(d.Cluster, e)}
		view, ok := s.Policy.PublicNodeView(s.State, e.Peer.ID)
		switch {
		case !ok:
			f.Problem = "its state cannot be read"
		case !membership.FullMember(e) || view.Node.Phase != lifecycle.Active:
			f.Problem = "it is not an active member (" + string(view.Node.Phase) + ")"
		case draining[e.Peer.ID]:
			f.Problem = "it is being drained: finish that before the export"
		default:
			f.Cordoned, f.Reason = view.Scheduling.Enabled, view.Scheduling.Reason
		}
		facts = append(facts, f)
	}
	return facts, names, nil
}

func userRecords(s Snapshot) (users, creds []exportbundle.Record, err error) {
	c, err := s.Policy.Catalog(s.State)
	if err != nil {
		return nil, nil, err
	}
	consumed := func(ref string) (bool, error) {
		r, ok, err := s.Policy.BuiltinCredential(s.State, credentials.BuiltinID(ref))
		if err != nil {
			return false, err
		}
		return ok && r.Consumed, nil
	}
	return exportsource.Users(c.Users(), c.Memberships(), consumed)
}

func vaultRecords(s Snapshot) (groups, secretRecs []exportbundle.Record, err error) {
	v, err := s.Policy.Vault(s.State)
	if err != nil {
		return nil, nil, err
	}
	return exportsource.VaultRecords(v.Trees)
}

// Taken reports the applied index and the moment of the snapshot.
func (s *Source) Taken(context.Context) (uint64, uint64, error) {
	return s.snap.State.Index(), s.snap.At, nil
}

// List returns the records of one kind.
func (s *Source) List(ctx context.Context, kind string) ([]exportbundle.Record, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	read, ok := readers[kind]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrKindNotExportable, kind)
	}
	return read(s.snap)
}

// IDs returns the old IDs of one kind, sorted.
func (s *Source) IDs(ctx context.Context, kind string) ([]string, error) {
	recs, err := s.List(ctx, kind)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(recs))
	for _, r := range recs {
		ids = append(ids, r.OldID)
	}
	sort.Strings(ids)
	return ids, nil
}

// volumeRecords reads the volumes of the snapshot; the hosted registries read
// them too, to refuse one whose blob store is not exported.
func volumeRecords(s Snapshot) ([]exportbundle.Record, error) {
	_, names, err := nodeFacts(s)
	if err != nil {
		return nil, err
	}
	v, err := s.Policy.Volumes(s.State)
	if err != nil {
		return nil, err
	}
	shares, err := s.Policy.VolumeShares(s.State)
	if err != nil {
		return nil, err
	}
	var facts []exportsource.VolumeFact
	for _, r := range v.Registered() {
		owner, _ := r.State.Owner()
		f := exportsource.VolumeFact{Scope: r.State.Scope(), Revision: r.State.Revision(), Node: names[owner.Node], Native: owner.Native,
			Fixed: r.State.Fixed(), Retain: r.Native.Spec.Retain, CapacityBytes: r.CapacityBytes, Busy: r.Busy, Deleted: r.State.Deleted()}
		if sp := r.Native.Spec; !f.Fixed {
			f.Owner, f.UID, f.GID, f.Mode = engine.Owner(sp.Scope.Cluster, sp.NodeKey), sp.UID, sp.GID, sp.Mode
		}
		if fx := r.Native.Fixed; fx != nil {
			f.FixedRoot, f.FixedPath = fx.Root.Root.ID, fx.Path
		}
		if sh, ok := shares.Share(f.Scope); ok && sh.Mode != control.VolumeRemoteOff {
			f.Remote = sh.Mode
		}
		facts = append(facts, f)
	}
	return exportsource.Volumes(facts)
}

// appRecords reads the app declarations of the snapshot with the notes about
// what was dropped or carried with a caveat.
func appRecords(s Snapshot) ([]exportbundle.Record, []string, error) {
	a, err := s.Policy.Apps(s.State)
	if err != nil {
		return nil, nil, err
	}
	_, names, err := nodeFacts(s)
	if err != nil {
		return nil, nil, err
	}
	facts, notes := appFacts(a.Declarations(), names)
	records, more, err := exportsource.Apps(facts)
	return records, append(notes, more...), err
}

// appFacts turns the declarations into the facts the export reads. A default
// server is carried by name (names maps a server ID to its name); one that left
// the cluster is left out with a note.
func appFacts(declarations []control.AppDeclaration, names map[string]string) ([]exportsource.AppFact, []string) {
	var facts []exportsource.AppFact
	var notes []string
	for _, d := range declarations {
		node := names[d.DefaultNode]
		if node == "" && d.DefaultNode != "" {
			notes = append(notes, fmt.Sprintf("the app %s/%s was placed by default on a server that left the cluster; its default server is not exported", d.Tenant, d.App))
		}
		var cd *exportsource.AppCD
		if d.CD != nil {
			cd = &exportsource.AppCD{Policy: d.CD.Policy, Paused: d.CD.Paused, Approvers: d.CD.Approvers}
		}
		facts = append(facts, exportsource.AppFact{Deployment: d.Deployment, CD: cd, CDOff: d.CDOff, Images: d.Images, Tenant: d.Tenant, App: d.App, Revision: d.Revision, Standalone: d.Standalone, Down: d.Down, Body: d.Body, Overlays: d.Overlays, LocalBody: d.LocalBody, DefaultNode: node})
	}
	return facts, notes
}

// Notes lists what the export drops or carries with a caveat, for the operator
// to read: nothing in it stops the export.
func (s *Source) Notes() []string {
	_, notes, _ := appRecords(s.snap)
	return notes
}

// Books counts the stored objects of every control book of the snapshot and
// says, per book, what the export does with it (exportbundle.Books): the
// lines for the notes, and the books that no disposition names (a setting the
// export would lose without a word), which refuse the export.
func (s *Source) Books() (notes, unclassified []string) {
	counts := map[string]int{}
	for key, o := range s.snap.State.RangeObjects("control/") {
		if o.Present {
			counts[exportbundle.BookOf(key)]++
		}
	}
	return bookLines(counts)
}

// bookLines is Books over the counts of stored objects per book.
func bookLines(counts map[string]int) (notes, unclassified []string) {
	books := make([]string, 0, len(counts))
	for b := range counts {
		books = append(books, b)
	}
	sort.Strings(books)
	for _, b := range books {
		d, known := exportbundle.Books[b]
		switch {
		case !known:
			unclassified = append(unclassified, fmt.Sprintf("%s: %d stored object(s) and no disposition: the export would lose them without a word", b, counts[b]))
		case d.NotCarried != "" && d.Kind != "":
			// a part of the book: its whole count would say more than is left out
			notes = append(notes, fmt.Sprintf("not carried from %s: %s", b, d.NotCarried))
		case d.NotCarried != "":
			notes = append(notes, fmt.Sprintf("not carried: %s, %d stored object(s): %s", b, counts[b], d.NotCarried))
		case d.Dropped != "":
			notes = append(notes, fmt.Sprintf("dropped by design: %s, %d stored object(s): %s", b, counts[b], d.Dropped))
		}
	}
	for _, p := range exportbundle.PerNode {
		notes = append(notes, "per node, not carried: "+p)
	}
	return notes, unclassified
}

// liveTenants are the tenants that still exist (a deleted tenant is a
// tombstone): the new cluster has no such tenant and would refuse an item that
// names one, so every kind that names tenants keeps only these.
func liveTenants(s Snapshot) (map[string]bool, error) {
	c, err := s.Policy.Catalog(s.State)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, t := range c.Tenants() {
		if t.Phase != access.TenantDeleted {
			live[t.ID] = true
		}
	}
	return live, nil
}

// scopeLive tells whether a policy scope ("cluster", "tenant/<t>",
// "clusterapp/<name>") names a tenant that still exists.
func scopeLive(live map[string]bool, scope string) bool {
	t, ok := strings.CutPrefix(scope, "tenant/")
	return !ok || live[t]
}

// buildInputs reads the image build book with what its converters need.
func buildInputs(s Snapshot) (control.ImageBuildCatalog, map[string]string, map[string]bool, error) {
	_, names, err := nodeFacts(s)
	if err != nil {
		return control.ImageBuildCatalog{}, nil, nil, err
	}
	live, err := liveTenants(s)
	if err != nil {
		return control.ImageBuildCatalog{}, nil, nil, err
	}
	b, err := s.Policy.ImageBuilds(s.State)
	return b, names, live, err
}

// nodeOwners are the owner labels of the engine resources of one node: the
// cluster and every identity key the node has had (the current one and both
// sides of each rotation), written as the engine writes them.
func nodeOwners(cluster [32]byte, e membership.Entry) []string {
	var out []string
	if key, err := identity.ParseKey(e.Peer.Key); err == nil {
		out = append(out, engine.Owner(cluster, key))
	}
	for _, row := range e.Keys {
		out = append(out, engine.Owner(cluster, row.Proof.Old), engine.Owner(cluster, row.Proof.New))
	}
	sort.Strings(out)
	return slices.Compact(out)
}
