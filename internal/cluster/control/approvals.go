// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// The approval/denial/waiting contract (devel/design/approvals.md). Items
// are computed from each feature's own record and never stored; a decision
// is the feature's own user operation the item names.

// Approval kinds sfcd computes (approvals.md §5).
const (
	ApprovalSecretGroup   = "secret-group"
	ApprovalCDCandidate   = "cd-candidate"
	ApprovalIngressHost   = "ingress-host"
	ApprovalNetworkRoute  = "network-route"
	ApprovalVirtualBridge = "virtual-bridge"
)

// ApprovalKinds lists the sfcd kinds in their order.
var ApprovalKinds = []string{ApprovalCDCandidate, ApprovalIngressHost, ApprovalNetworkRoute, ApprovalNodeKey, ApprovalSecretGroup, ApprovalVirtualBridge}

// Approval states (approvals.md §3). "Result unknown" is not a state.
const (
	ApprovalPending    = "pending"
	ApprovalApproved   = "approved"
	ApprovalDenied     = "denied"
	ApprovalExpired    = "expired"
	ApprovalWithdrawn  = "withdrawn"
	ApprovalRevoked    = "revoked"
	ApprovalSuperseded = "superseded"
)

// ApprovalStates lists every state word.
var ApprovalStates = []string{ApprovalPending, ApprovalApproved, ApprovalDenied, ApprovalExpired, ApprovalWithdrawn, ApprovalRevoked, ApprovalSuperseded}

type ApprovalScope struct {
	Level       string // cluster, tenant or app
	Tenant, App string `json:",omitempty"`
}
type ApprovalDecision struct {
	By     string `json:",omitempty"`
	At     int64  `json:",omitempty"`
	Reason string `json:",omitempty"`
}

// ApprovalDeciders says who decides: Role system-admin, tenant (with the
// tenant's routes or network permission), cd-approver or password.
type ApprovalDeciders struct {
	Role   string
	Tenant string `json:",omitempty"`
}

// ApprovalWait is a piece of work waiting on the approval.
type ApprovalWait struct {
	Kind string // deploy, build, cd, route, bridge, ingress
	Op   string `json:",omitempty"`
}

// ApprovalCommand is the user operation a decision sends, with the item's
// Revision as its Expected.
type ApprovalCommand struct {
	Action  string
	Payload json.RawMessage
}

// ApprovalGroup is one Secret Group approval a password item needs: the
// Vault approve flow runs once for each.
type ApprovalGroup struct {
	Realm, Group string
	Services     []string       `json:",omitempty"`
	Target       secrets.Target // the signed target the approval must match
}

type Approval struct {
	Kind, ID        string
	Scope           ApprovalScope
	Subject, Effect string
	RequestedBy     string `json:",omitempty"`
	RequestedAt     int64  `json:",omitempty"` // Unix ms
	ExpiresAt       int64  `json:",omitempty"` // 0: never
	State           string
	Decision        *ApprovalDecision `json:",omitempty"`
	Deciders        ApprovalDeciders
	Proof           string // none, password or signature
	CanDecide       bool
	Waiting         []ApprovalWait `json:",omitempty"`
	Revision        uint64
	Approve, Deny   *ApprovalCommand `json:",omitempty"`
	Groups          []ApprovalGroup  `json:",omitempty"`
	ConfirmName     string           `json:",omitempty"` // web kinds only
}

// Key is Kind/ID, the item's name in lists, events and paths.
func (a Approval) Key() string { return a.Kind + "/" + a.ID }

// ApprovalFilter selects items: Kinds and States empty mean every kind and
// pending only; Mine keeps the ones the reader can decide.
type ApprovalFilter struct {
	Kinds, States []string
	Mine          bool
}

func (f ApprovalFilter) keeps(a Approval) bool {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, a.Kind) {
		return false
	}
	states := f.States
	if len(states) == 0 {
		states = []string{ApprovalPending}
	}
	return slices.Contains(states, a.State) && (!f.Mine || a.CanDecide)
}

// Valid says every kind and state is known.
func (f ApprovalFilter) Valid() bool {
	if len(f.Kinds) > len(ApprovalKinds) || len(f.States) > len(ApprovalStates) {
		return false
	}
	for _, k := range f.Kinds {
		if !slices.Contains(ApprovalKinds, k) {
			return false
		}
	}
	for _, s := range f.States {
		if !slices.Contains(ApprovalStates, s) {
			return false
		}
	}
	return true
}

func approvalCommand(action string, payload any) *ApprovalCommand {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return &ApprovalCommand{Action: action, Payload: raw}
}

// ApprovalReader is who reads: the session and the time its permissions
// are judged at.
type ApprovalReader struct {
	Session access.Session
	At      int64 // Unix seconds
}

func (p Policy) allowed(c access.Catalog, r ApprovalReader, tenant string, action access.Action, node string) bool {
	return c.AuthorizeSession(r.Session, p.Cluster, p.Issuer(r.Session.Issuer), r.At, tenant, action, node) == nil
}

// ClusterApprovals are the cluster-level items for a system administrator:
// every tenant's route host requests and the node key requests. Others get
// none.
func (p Policy) ClusterApprovals(s state.State, r ApprovalReader, f ApprovalFilter) ([]Approval, error) {
	var out []Approval
	if p.CertificateAllowed(s, r.Session, r.At, IngressTreeChangeAction) == nil {
		hosts, err := p.hostApprovals(s, "", true, f)
		if err != nil {
			return nil, err
		}
		out = hosts
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	keys, err := p.nodeKeyApprovals(s, c, r, f)
	if err != nil {
		return nil, err
	}
	out = append(out, keys...)
	slices.SortFunc(out, func(a, b Approval) int { return strings.Compare(a.Key(), b.Key()) })
	return out, nil
}

// TenantApprovals are the items of one tenant the reader may read: its
// route hosts, its routes and bridges, and its apps' CD candidates and
// Secret Group approvals. The caller has checked the reader may read the
// tenant at all. Sorted by Key.
func (p Policy) TenantApprovals(s state.State, r ApprovalReader, tenant string, f ApprovalFilter) ([]Approval, error) {
	p, err := p.Current(s)
	if err != nil {
		return nil, err
	}
	c, err := p.Catalog(s)
	if err != nil {
		return nil, err
	}
	admin := p.CertificateAllowed(s, r.Session, r.At, IngressTreeChangeAction) == nil
	out, err := p.hostApprovals(s, tenant, admin, f)
	if err != nil {
		return nil, err
	}
	res, err := p.Resources(s)
	if err != nil {
		return nil, err
	}
	out = append(out, p.routeApprovals(c, r, res.Networks, tenant, f)...)
	out = append(out, p.bridgeApprovals(c, r, res.Networks, tenant, f)...)
	cd, err := p.cdApprovals(s, c, r, tenant, f)
	if err != nil {
		return nil, err
	}
	out = append(out, cd...)
	slices.SortFunc(out, func(a, b Approval) int { return strings.Compare(a.Key(), b.Key()) })
	return out, nil
}

func (p Policy) hostApprovals(s state.State, tenant string, admin bool, f ApprovalFilter) ([]Approval, error) {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ApprovalIngressHost) {
		return nil, nil
	}
	rows, revision, err := p.HostRequests(s, tenant)
	if err != nil {
		return nil, err
	}
	var out []Approval
	for _, h := range rows {
		a := Approval{Kind: ApprovalIngressHost, ID: h.Tenant + "/" + h.Host, Scope: ApprovalScope{Level: "tenant", Tenant: h.Tenant},
			Subject: "host " + h.Host, Effect: "Tenant " + h.Tenant + " may serve " + h.Host + " under a cluster domain.",
			Deciders: ApprovalDeciders{Role: "system-admin"}, Proof: "none", Revision: revision, CanDecide: admin}
		switch h.State {
		case HostPending:
			a.State = ApprovalPending
		case HostDenied:
			a.State = ApprovalDenied
		default:
			a.State = ApprovalApproved
		}
		if len(h.Apps) > 0 {
			a.Waiting = []ApprovalWait{{Kind: "ingress"}}
		}
		if !f.keeps(a) {
			continue
		}
		// A decision is an ingress tree change on the host point's scope,
		// at that scope's root revision (Revision, the Expected).
		a.Revision = h.Revision
		if admin && a.State == ApprovalPending {
			decide := func(op string) *ApprovalCommand {
				return approvalCommand(IngressTreeChangeAction, IngressTreeChange{Scope: h.Scope, Ops: []tree.Op{{Op: op, Address: h.Host}}})
			}
			a.Approve, a.Deny = decide(tree.OpDomainApprove), decide(tree.OpDomainReject)
		}
		out = append(out, a)
	}
	return out, nil
}

// routeApprovals: a route waits on the side that has not approved yet.
// tenant is the reader's side; either side may withdraw.
func (p Policy) routeApprovals(c access.Catalog, r ApprovalReader, n tenancy.Networks, tenant string, f ApprovalFilter) []Approval {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ApprovalNetworkRoute) {
		return nil
	}
	var out []Approval
	for _, route := range n.AllRoutes() {
		if route.Source.Tenant != tenant && route.Destination.Tenant != tenant {
			continue
		}
		local, other := route.Source, route.Destination
		if tenant == route.Destination.Tenant {
			local, other = route.Destination, route.Source
		}
		approved := func(side string) bool {
			return slices.ContainsFunc(route.Approvals, func(a tenancy.Approval) bool { return a.Tenant == side })
		}
		waiting := other.Tenant
		if !approved(tenant) {
			waiting = tenant
		}
		a := Approval{Kind: ApprovalNetworkRoute, ID: route.Source.Tenant + "/" + route.ID, Scope: ApprovalScope{Level: "tenant", Tenant: tenant},
			Subject: "route " + route.ID + " " + route.Source.Tenant + "/" + route.Source.Network + " → " + route.Destination.Tenant + "/" + route.Destination.Network,
			Effect:  "Opens " + route.Source.Tenant + "/" + route.Source.Network + " to " + route.Destination.Tenant + "/" + route.Destination.Network + ".",
			Proof:   "none", Revision: route.Revision, Deciders: ApprovalDeciders{Role: "tenant", Tenant: waiting},
			Waiting: []ApprovalWait{{Kind: "route"}}}
		if len(route.Approvals) > 0 {
			a.RequestedBy = route.Approvals[0].User
		}
		switch route.Phase {
		case tenancy.Pending:
			a.State = ApprovalPending
		case tenancy.Active:
			a.State, a.Waiting = ApprovalApproved, nil
		default:
			a.State, a.Waiting = ApprovalWithdrawn, nil
		}
		a.CanDecide = a.State == ApprovalPending && waiting == tenant && p.allowed(c, r, tenant, access.ManageRoutes, local.Node)
		if !f.keeps(a) {
			continue
		}
		q := RouteSelection{Tenant: tenant, SourceTenant: route.Source.Tenant, ID: route.ID}
		if a.CanDecide {
			a.Approve, a.Deny = approvalCommand("approve-route", q), approvalCommand("withdraw-route", q)
		}
		out = append(out, a)
	}
	return out
}

// bridgeApprovals: a bridge between two tenants waits on side B.
func (p Policy) bridgeApprovals(c access.Catalog, r ApprovalReader, n tenancy.Networks, tenant string, f ApprovalFilter) []Approval {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ApprovalVirtualBridge) {
		return nil
	}
	var out []Approval
	for _, b := range n.AllBridges() {
		if b.SameTenant() || b.A.Tenant != tenant && b.B.Tenant != tenant {
			continue
		}
		a := Approval{Kind: ApprovalVirtualBridge, ID: b.A.Tenant + "/" + b.ID, Scope: ApprovalScope{Level: "tenant", Tenant: tenant},
			Subject: "bridge " + b.ID + " " + b.A.Tenant + "/" + b.A.Network + " ↔ " + b.B.Tenant + "/" + b.B.Network,
			Effect:  "Joins " + b.A.Tenant + "/" + b.A.Network + " and " + b.B.Tenant + "/" + b.B.Network + " (" + string(b.Direction) + ").",
			Proof:   "none", Revision: b.Revision, Deciders: ApprovalDeciders{Role: "tenant", Tenant: b.B.Tenant},
			Waiting: []ApprovalWait{{Kind: "bridge"}}}
		switch b.Phase {
		case tenancy.BridgePending:
			a.State = ApprovalPending
		case tenancy.BridgeOpen:
			a.State, a.Waiting = ApprovalApproved, nil
		default:
			a.State, a.Waiting = ApprovalWithdrawn, nil
		}
		for _, v := range b.Approvals {
			a.Decision = &ApprovalDecision{By: v.User}
		}
		a.CanDecide = a.State == ApprovalPending && tenant == b.B.Tenant && p.allowed(c, r, tenant, access.ManageNetwork, "")
		if !f.keeps(a) {
			continue
		}
		q := BridgeSelection{Tenant: tenant, Owner: b.A.Tenant, ID: b.ID}
		if a.CanDecide {
			a.Approve, a.Deny = approvalCommand("approve-virtual-bridge", q), approvalCommand("close-virtual-bridge", q)
		}
		out = append(out, a)
	}
	return out
}

// cdApprovals: an app's CD candidate waiting on an explicit approval
// (sync: manual), or on the Secret Group approvals its deployment needs.
func (p Policy) cdApprovals(s state.State, c access.Catalog, r ApprovalReader, tenant string, f ApprovalFilter) ([]Approval, error) {
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ApprovalCDCandidate) && !slices.Contains(f.Kinds, ApprovalSecretGroup) {
		return nil, nil
	}
	if !p.allowed(c, r, tenant, access.Read, "") || r.At <= 0 {
		return nil, nil
	}
	apps, err := p.Apps(s)
	if err != nil {
		return nil, err
	}
	now := uint64(r.At)
	var out []Approval
	for after := ""; ; {
		rows, next, err := apps.ObservedPage(c, r.Session.User, tenant, after, now)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			row := &rows[i]
			if row.CD == nil || row.Retirement != nil {
				continue
			}
			p.ObserveAppCD(s, apps, c, row, now)
			a, ok := p.cdApproval(s, c, r, apps, *row)
			if ok && f.keeps(a) {
				out = append(out, a)
			}
		}
		if next == "" || next == after {
			return out, nil
		}
		after = next
	}
}

func (p Policy) cdApproval(s state.State, c access.Catalog, r ApprovalReader, apps Apps, row AppView) (Approval, bool) {
	v := row.CD
	if v.Candidate == nil || v.Status == nil || v.Status.Operation != "AwaitingApproval" {
		return Approval{}, false
	}
	entry, exists := apps.entries[appKey(row.Tenant, row.App)]
	if !exists || entry.Delivery == nil {
		return Approval{}, false
	}
	commit := v.Candidate.Commit
	if commit == "" {
		commit = hex.EncodeToString(v.Candidate.Candidate[:6])
	}
	if len(commit) > 12 {
		commit = commit[:12]
	}
	a := Approval{ID: row.Tenant + "/" + row.App + "/" + hex.EncodeToString(v.Candidate.Candidate[:]), Scope: ApprovalScope{Level: "app", Tenant: row.Tenant, App: row.App},
		RequestedBy: "cd", State: ApprovalPending, Revision: v.Revision, Waiting: []ApprovalWait{{Kind: "cd", Op: v.Candidate.Operation}}}
	if v.Blocked == "group-approval" {
		a.Kind, a.Proof, a.Deciders, a.CanDecide = ApprovalSecretGroup, "password", ApprovalDeciders{Role: "password"}, true
		a.Subject = "Secret Groups for commit " + commit + " of app " + row.App
		a.Effect = "Lets the CD deployment of commit " + commit + " of app " + row.App + " read its secrets."
		if b, ok := entry.Delivery.CandidateBlueprint(); ok {
			targets, err := p.cdMissingGroups(s, c, entry, b, r.At)
			if err != nil {
				return Approval{}, false
			}
			for _, t := range targets {
				a.Groups = append(a.Groups, ApprovalGroup{Realm: t.Realm, Group: t.Group, Services: slices.Clone(t.Services), Target: t})
			}
		}
		return a, true
	}
	a.Kind, a.Proof, a.Deciders = ApprovalCDCandidate, "none", ApprovalDeciders{Role: "cd-approver", Tenant: row.Tenant}
	a.Subject = "commit " + commit + " of app " + row.App
	a.Effect = "Deploys commit " + commit + " of app " + row.App + "."
	// The decision is checked against the user (ManageCD or a per-app
	// approver) and against this session's own scope.
	a.CanDecide = entry.Delivery.MayDecide(c, r.Session.User) && p.allowed(c, r, row.Tenant, access.Read, "") &&
		(p.allowed(c, r, row.Tenant, access.ManageCD, "") || slices.Contains(v.Approvers, r.Session.User))
	if a.CanDecide {
		q := AppCDDecisionChange{Tenant: row.Tenant, App: row.App, Candidate: v.Candidate.Candidate, Target: v.Target}
		a.Approve, a.Deny = approvalCommand("cd-approve", q), approvalCommand("cd-reject", q)
	}
	return a, true
}
