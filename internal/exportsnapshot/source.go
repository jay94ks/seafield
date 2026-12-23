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
	"sort"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportsource"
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
	"networks": func(s Snapshot) ([]exportbundle.Record, error) {
		r, err := s.Policy.Resources(s.State)
		if err != nil {
			return nil, err
		}
		return exportsource.Networks(r.Networks.AllNetworks())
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
		return exportsource.Storage(c.Roots(), names)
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
				mine = append(mine, exportsource.HostedRegistry{Spec: e.Spec, Revision: e.Revision})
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
		return append(external, hostedRecords...), nil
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
		f := exportsource.NodeFact{Name: name, Revision: e.Revision}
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
		facts = append(facts, exportsource.AppFact{Tenant: d.Tenant, App: d.App, Revision: d.Revision, Standalone: d.Standalone, Down: d.Down, Body: d.Body, Overlays: d.Overlays, LocalBody: d.LocalBody, DefaultNode: node})
	}
	return facts, notes
}

// Notes lists what the export drops or carries with a caveat, for the operator
// to read: nothing in it stops the export.
func (s *Source) Notes() []string {
	_, notes, _ := appRecords(s.snap)
	return notes
}
