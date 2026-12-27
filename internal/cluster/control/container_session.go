// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
)

// These are transient quorum queries, not replicated terminal data or another
// operation log. Only the exact owner can ask for a live/status permit.
type ContainerSessionPlan struct {
	Session   access.Session
	Tenant    string
	Selection containerops.Selection
	Spec      containerops.SessionSpec
}

type ContainerSessionPermit struct {
	Session  access.Session
	Original access.Session
	Intent   containerops.SessionIntent
	Status   bool
}

func (p Policy) ContainerSessionTarget(s state.State, q ContainerSessionPlan, at int64) (containerops.Target, error) {
	if q.Spec.Validate() != nil || q.Spec.Query != nil && q.Spec.Query.Selection != q.Selection {
		return containerops.Target{}, access.ErrDenied
	}
	t, err := p.containerSelectionTarget(s, q.Session, at, q.Tenant, q.Selection, true)
	switch {
	case errors.Is(err, containerops.ErrTarget):
		return containerops.Target{}, err
	case err != nil:
		return containerops.Target{}, containerops.ErrTarget
	case t.NativeID == "" || t.StartedAt == "":
		return containerops.Target{}, containerops.ErrNotRunning
	}
	if q.Spec.Kind == "exec" || q.Spec.Kind == "attach" {
		if q.Spec.Kind == "attach" && t.Standalone == "" {
			return containerops.Target{}, access.ErrDenied
		}
		p, err = p.Current(s)
		if err != nil {
			return containerops.Target{}, err
		}
		apps, ae := p.readOnlyApps(s)
		if ae != nil {
			return containerops.Target{}, ae
		}
		entry := apps.entries[appKey(q.Tenant, t.App)]
		catalog, err := p.Catalog(s)
		if !standaloneActivationAllowed(entry, at) || !standaloneActor(catalog, entry, q.Session.User) {
			return containerops.Target{}, fmt.Errorf("%w: standalone activation or actor", access.ErrDenied)
		}
		if err != nil || catalog.OperationAllowed(q.Session, "container-exec") != nil || catalog.AuthorizeSession(q.Session, p.Cluster, p.Issuer(q.Session.Issuer), at, q.Tenant, access.Deploy, t.Node) != nil {
			return containerops.Target{}, fmt.Errorf("%w: container-exec or deploy right", access.ErrDenied)
		}
	}
	return t, nil
}

// ContainerSessionSelection keeps the signed native target's owner kind and
// exact Task. A standalone public rename changes neither its scope nor native.
func (p Policy) ContainerSessionSelection(s state.State, target containerops.Target) (containerops.Selection, error) {
	selection := containerops.Selection{App: target.App, Service: target.Service, Instance: target.Instance}
	if target.Standalone != "" {
		apps, err := p.readOnlyApps(s)
		if err != nil {
			return containerops.Selection{}, err
		}
		name, ok := apps.StandaloneName(target.Tenant, target.App)
		if !ok {
			return containerops.Selection{}, access.ErrDenied
		}
		selection.Standalone, selection.App = name, ""
	}
	if !selection.Valid() {
		return containerops.Selection{}, access.ErrDenied
	}
	return selection, nil
}

func (p Policy) ContainerSessionPermit(s state.State, caller [32]byte, q ContainerSessionPermit, at int64) (uint64, error) {
	i := q.Intent
	if i.Verify(q.Original.Key) != nil || i.Session != access.ExactSessionDigest(q.Original) || i.User != q.Original.User || i.Target.Cluster != p.Cluster || q.Session.User != i.User {
		return 0, fmt.Errorf("%w: intent does not match its original session", access.ErrDenied)
	}
	if access.VerifyOriginalSession(q.Original, p.Cluster, i.At) != nil {
		return 0, fmt.Errorf("%w: original session at intent time %d (issued %d, expires %d)", access.ErrDenied, i.At, q.Original.IssuedAt, q.Original.ExpiresAt)
	}
	if !p.ownsResource(s, caller, i.Target.Owner) {
		return 0, fmt.Errorf("%w: caller does not own the target", access.ErrDenied)
	}
	var err error
	p, err = p.Current(s)
	if err != nil {
		return 0, err
	}
	members, err := p.Members(s)
	if err != nil || !members.MemberKey(caller) {
		return 0, access.ErrDenied
	}
	if q.Status {
		if i.Spec.Kind != "exec" {
			return 0, access.ErrDenied
		}
		catalog, err := p.Catalog(s)
		if err != nil || catalog.AuthorizeSessionCleanup(q.Session, p.Cluster, p.Issuer(q.Session.Issuer), at, i.Target.Tenant, access.Read) != nil || catalog.AuthorizeSessionCleanup(q.Session, p.Cluster, p.Issuer(q.Session.Issuer), at, i.Target.Tenant, access.Deploy) != nil {
			return 0, access.ErrDenied
		}
		return s.Index(), nil
	}
	if access.ExactSessionDigest(q.Session) != i.Session && !access.RenewalOf(q.Session, q.Original) {
		return 0, fmt.Errorf("%w: session is neither the original nor its renewal", access.ErrDenied)
	}
	selection, err := p.ContainerSessionSelection(s, i.Target)
	if err != nil {
		return 0, err
	}
	resolvedSpec := i.Spec
	if i.Spec.Query != nil {
		// Initial ambiguity is checked at resolve. A live session never
		// selects again when another instance appears: keep its exact Task.
		query := *i.Spec.Query
		query.Selection = selection
		resolvedSpec.Query = &query
	}
	t, err := p.ContainerSessionTarget(s, ContainerSessionPlan{Session: q.Session, Tenant: i.Target.Tenant, Selection: selection, Spec: resolvedSpec}, at)
	if err != nil {
		return 0, fmt.Errorf("%w: target now: %w", access.ErrDenied, err)
	}
	if !t.Matches(i.Target) {
		return 0, fmt.Errorf("%w: target changed since the plan (%s)", access.ErrDenied, targetDiff(i.Target, t))
	}
	return s.Index(), nil
}

// targetDiff names the fields of a session target that differ, for the
// leader's refusal log (lab 2026-12-07: exec refused as "current app read
// denied" with no reason).
func targetDiff(planned, now containerops.Target) string {
	var out []string
	add := func(name string, differs bool, a, b any) {
		if differs {
			out = append(out, fmt.Sprintf("%s %v→%v", name, a, b))
		}
	}
	add("owner", planned.Owner != now.Owner, shortKey(planned.Owner), shortKey(now.Owner))
	add("binding", planned.Binding != now.Binding, shortKey(planned.Binding), shortKey(now.Binding))
	add("node", planned.Node != now.Node, planned.Node, now.Node)
	add("instance", planned.Instance != now.Instance, planned.Instance, now.Instance)
	add("generation", planned.Generation != now.Generation, planned.Generation, now.Generation)
	add("revision", planned.Revision != now.Revision, planned.Revision, now.Revision)
	add("native", planned.NativeID != "" && planned.NativeID != now.NativeID, planned.NativeID, now.NativeID)
	add("started", planned.StartedAt != "" && planned.StartedAt != now.StartedAt, planned.StartedAt, now.StartedAt)
	add("standalone", (planned.Standalone == "") != (now.Standalone == ""), planned.Standalone, now.Standalone)
	add("scope", planned.Tenant != now.Tenant || planned.App != now.App || planned.Service != now.Service, planned.Tenant+"/"+planned.App+"/"+planned.Service, now.Tenant+"/"+now.App+"/"+now.Service)
	if len(out) == 0 {
		return "no field differs"
	}
	return strings.Join(out, ", ")
}

func shortKey(k [32]byte) string { return fmt.Sprintf("%x", k[:4]) }
