// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"strconv"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/storage"
)

// ingressTreeRun is the tree router state of reconcileIngressTree (module
// loop only).
type ingressTreeRun struct {
	installed, stale bool
	// contact is the newest leader contact this node knows of, kept across
	// restarts (ingressContactKey); saved is when it was last written.
	contact, saved time.Time
	loaded         bool
	// seafieldWarned: the warning about records at /.seafield was logged.
	seafieldWarned bool
}

// seafieldMapped is the address of a tree record at or under /.seafield
// (only a development build before the reservation could write one), or "".
func seafieldMapped(t tree.Tree) string {
	for _, p := range t.Points {
		if tree.SeafieldReserved(p.Address.Path) {
			return p.Address.String()
		}
	}
	for _, s := range t.Slots {
		if tree.SeafieldReserved(s.Address.Path) {
			return s.Address.String()
		}
	}
	return ""
}

var errIngressApplied = errors.New("ingress applied report not applied")

// ingressTreeLost is how long without leader contact makes this node treat
// its tree as stale. A node keeps serving its last applied tree through
// elections, membership changes and its own restart (Jay 2026-12-03 04:01
// KST: while Raft changes are in progress, keep serving the settled
// configuration); only a node cut off for longer stops. Teardown waits this
// long for a silent ingress node (ingress_teardown.go), so nothing it
// routes to can be torn down while it may still serve.
const ingressTreeLost = 10 * time.Minute

// ingressContactKey keeps the newest leader contact in the local reports
// store, so a restarted node knows how long it was away.
const ingressContactKey = "ingress/leader-contact"

// ingressContactSave is how often the contact time is written.
const ingressContactSave = time.Minute

// reconcileIngressTree installs the committed ingress tree in this node's
// ingress and reports the revision it serves
// (handoff/ingress-tree/runtime-plan.md P1; tech lead decision 4). A node
// that lost the cluster for ingressTreeLost (or a new one) takes no tree
// traffic, once back, until its report of the latest revision is in, since
// teardown stops waiting for it and its tree may name Tasks that are gone.
// Otherwise, a restart included, it serves on: a newer revision is
// installed first and reported after, with the gate open.
func (r *Runtime) reconcileIngressTree(ctx context.Context, v cluster.View) error {
	if r.ingress == nil {
		return r.reportNoIngressTree(ctx, v)
	}
	// The L4 services follow whatever state the tree gate ends in.
	defer r.syncIngressL4(v)
	if r.ingressTreeContactLost(time.Now()) {
		r.ingressTree.stale = true
		return nil
	}
	book, err := r.controlPolicy.IngressTree(v.State)
	if err != nil {
		return err
	}
	// fresh: this node did not lose the cluster since it last served (a
	// restart within ingressTreeLost included), so it serves on.
	fresh := !r.ingressTree.stale
	if r.ingressTree.stale {
		r.ingress.CloseTree()
		r.ingressTree.stale = false
	}
	limits, err := r.controlPolicy.IngressRouteLimits(v.State)
	if err != nil {
		return err
	}
	r.ingress.SetAppLimits(limits)
	gateways, err := r.controlPolicy.IngressLineGateways(v.State)
	if err != nil {
		return err
	}
	r.ingress.SetAppGateways(gateways)
	r.ingress.SetDomainCert(r.Engine().ClusterFeatures().Has(buildinfo.MemberIngressDomainCertV1))
	if !r.ingressTree.installed || r.ingress.TreeRevision() != book.Revision {
		r.ingress.SetTree(book.Revision, book.Tree, ingressTreeTarget)
		r.ingressTree.installed = true
		if at := seafieldMapped(book.Tree); at != "" && !r.ingressTree.seafieldWarned {
			// Written before the reservation: ingress answers /.seafield
			// itself, so the record is only hidden.
			r.ingressTree.seafieldWarned = true
			logsub.Warnf(logsub.Ingress, "ingress tree record %s is under %s, Seafield's own path; ingress answers it itself and the record is not served (remove it)", at, tree.SeafieldPath)
		}
	}
	if book.Revision == 0 {
		r.ingress.OpenTree()
		return nil
	}
	self := r.Engine().ObservedNodeID()
	rows, err := r.controlPolicy.IngressAppliedNodes(v.State)
	if err != nil {
		return err
	}
	if rows[self].Tree >= book.Revision || fresh {
		// Serving: the newer tree is installed first and reported after.
		r.ingress.OpenTree()
		if rows[self].Tree >= book.Revision {
			return nil
		}
	}
	report := control.IngressAppliedReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: self, Key: r.Identity.Public, Tree: book.Revision, Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
	report.Signature = r.sign(control.IngressAppliedReportBytes(report))
	if _, err = r.report(ctx, "ingress-applied-report", report, errIngressApplied); err != nil {
		return err
	}
	r.ingress.OpenTree()
	return nil
}

// reportNoIngressTree is for a member whose ingress module is off: it serves
// no tree, so a removal does not wait for it. It reports the current revision
// as applied, only while the member has a row from a time it served.
func (r *Runtime) reportNoIngressTree(ctx context.Context, v cluster.View) error {
	book, err := r.controlPolicy.IngressTree(v.State)
	if err != nil {
		return err
	}
	rows, err := r.controlPolicy.IngressAppliedNodes(v.State)
	if err != nil {
		return err
	}
	self := r.Engine().ObservedNodeID()
	if row, served := rows[self]; !served || row.Tree >= book.Revision {
		return nil
	}
	report := control.IngressAppliedReport{Schema: 1, Cluster: r.controlPolicy.Cluster, Node: self, Key: r.Identity.Public, Tree: book.Revision, Epoch: v.State.ModuleEpoch(), At: uint64(time.Now().Unix())}
	report.Signature = r.sign(control.IngressAppliedReportBytes(report))
	_, err = r.report(ctx, "ingress-applied-report", report, errIngressApplied)
	return err
}

// ingressTreeContactLost reports a node that has not heard from a leader
// for ingressTreeLost, counting time before a restart. A node with no
// contact on record (a new one) is lost until its first contact.
func (r *Runtime) ingressTreeContactLost(now time.Time) bool {
	e := r.Engine()
	at := time.Time{}
	if e.IsLeader() {
		at = now
	} else if ms := e.LeaderContact(); ms != 0 {
		at = time.UnixMilli(int64(ms))
	}
	return r.ingressTree.lost(r.reports, at, now)
}

// lost records leader contact at (zero: none now) and reports whether the
// newest contact, kept in store across restarts, is ingressTreeLost old.
func (t *ingressTreeRun) lost(store *storage.DB, at, now time.Time) bool {
	if !t.loaded && store != nil {
		t.loaded = true
		if raw, err := store.GetBounded(ingressContactKey, 32); err == nil {
			if ms, err := strconv.ParseInt(string(raw), 10, 64); err == nil && ms > 0 {
				t.contact, t.saved = time.UnixMilli(ms), time.UnixMilli(ms)
			}
		}
	}
	if at.After(t.contact) {
		t.contact = at
		if store != nil && t.contact.Sub(t.saved) >= ingressContactSave {
			if store.Write(map[string][]byte{ingressContactKey: []byte(strconv.FormatInt(t.contact.UnixMilli(), 10))}) == nil {
				t.saved = t.contact
			}
		}
	}
	return t.contact.IsZero() || now.Sub(t.contact) > ingressTreeLost
}

// ingressTreeTarget names the ingress Spec that serves a tree target.
func ingressTreeTarget(t tree.Target) (string, string, bool) {
	switch t.Kind {
	case tree.TargetApp:
		return t.Tenant, t.Name, t.Tenant != "" && t.Name != ""
	case tree.TargetStandalone:
		scope := deployment.StandaloneScopeName(t.Tenant, t.Name)
		return t.Tenant, scope, scope != ""
	case tree.TargetClusterApp:
		return deployment.ClusterAppTenant, deployment.ClusterAppPrefix + t.Name, t.Name != ""
	}
	return "", "", false
}

// vpnEntrancesOrNone reads the VPN entrances. A virtual apps book that cannot be
// read takes down the VPN seats only (no entrance is known, so none is served),
// says so once, and leaves the tcp, udp and passthrough seats to their own books.
func vpnEntrancesOrNone(read func() (tree.VPNEntrances, error)) tree.VPNEntrances {
	e, err := read()
	if err != nil {
		logsub.Changed(logsub.Ingress, "l4/vpn-apps", "ingress vpn seats are taken down: the virtual apps book does not read")
		return nil
	}
	logsub.ClearChanged(logsub.Ingress, "l4/vpn-apps")
	return e
}

// syncIngressL4 makes this node's tcp services the tree's seats placed on
// it that the administrator's port grants cover. A grant book that cannot be
// read leaves the running services as they are and says so once.
func (r *Runtime) syncIngressL4(v cluster.View) {
	book, err := r.controlPolicy.PortPermits(v.State)
	if err != nil {
		logsub.Changed(logsub.Ingress, "l4/permits", "ingress tcp seats are left as they are: the port permit book does not read")
		return
	}
	logsub.ClearChanged(logsub.Ingress, "l4/permits")
	r.ingress.SetVPNEntrances(vpnEntrancesOrNone(func() (tree.VPNEntrances, error) { return r.controlPolicy.VPNEntrances(v.State) }))
	if err = r.ingress.SyncL4(r.Engine().ObservedNodeID(), book); err != nil {
		logsub.Changed(logsub.Ingress, "l4/sync", "ingress tcp seats: %v", err)
		return
	}
	logsub.ClearChanged(logsub.Ingress, "l4/sync")
}
