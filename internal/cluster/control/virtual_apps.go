// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// VirtualAppsKey is the book of VPN virtual apps (next-version/network-vpn.md
// 2): an app with no task, no service and no image. A user who connects is one
// virtual container of it, which is live and not kept here. The book keeps
// only what the owner declared: the network it reaches, the address range its
// clients are given, who may connect, the entrances (gateway nodes), the nodes
// that may anchor its traffic, and its external-network allow list.
//
// It is its own book and not a row of the apps book: an app row carries a
// deployment inventory and operation that a virtual app has none of. The name
// is still one namespace with the apps (the same tenant/name is never both).
const VirtualAppsKey = "control/virtual-apps"

// Virtual app actions. Payloads VirtualAppPut and VirtualAppSelection;
// Change.Expected is the book revision.
const (
	PutVirtualAppAction    = "put-virtual-app"
	DeleteVirtualAppAction = "delete-virtual-app"
)

const (
	// MaxVirtualApps bounds the virtual apps of one cluster.
	MaxVirtualApps = 256
	// MaxVirtualAppUsers bounds who may connect to one virtual app.
	MaxVirtualAppUsers = 256
	// MaxVirtualAppNodes bounds the entrances and the anchor candidates.
	MaxVirtualAppNodes = 16
	// VirtualAppRefused is the reason code of a refused virtual app change.
	VirtualAppRefused = "VIRTUAL_APP_REFUSED"
)

// VirtualApp is one declared virtual app. Egress is the external-network
// allow list in netpolicy's canonical text; empty means the clients route only
// the network's own range. Users, Gateways, Anchors are sorted and unique.
type VirtualApp struct {
	Tenant, App string
	Network     string
	Pool        string
	Users       []string
	Gateways    []string
	Anchors     []string
	Egress      []string `json:",omitempty"`
	Revision    uint64
}

// VirtualAppPut creates a virtual app or replaces its declaration.
type VirtualAppPut struct {
	Tenant, App string
	Network     string
	Pool        string
	Users       []string
	Gateways    []string
	Anchors     []string
	Egress      []string `json:",omitempty"`
}

// VirtualAppSelection names one virtual app.
type VirtualAppSelection struct{ Tenant, App string }

// VirtualAppChange is the last committed change, kept for its record.
type VirtualAppChange struct {
	Origin   UserOperation
	From, To uint64
}

type virtualAppsCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Apps     []VirtualApp
	// Adopted are the virtual apps that came from an export.
	Adopted []settingProvenance `json:",omitempty"`
	Last    VirtualAppChange
}

// VirtualApps is the committed book, sorted by tenant and name.
type VirtualApps struct {
	Revision uint64
	Apps     []VirtualApp
	Adopted  []settingProvenance `json:",omitempty"`
}

func virtualAppKey(tenant, app string) string { return tenant + "\x00" + app }

// Lookup is one virtual app by tenant and name.
func (b VirtualApps) Lookup(tenant, app string) (VirtualApp, bool) {
	k := virtualAppKey(tenant, app)
	i, ok := slices.BinarySearchFunc(b.Apps, k, func(x VirtualApp, k string) int { return cmp.Compare(virtualAppKey(x.Tenant, x.App), k) })
	if !ok {
		return VirtualApp{}, false
	}
	return b.Apps[i], true
}

func sortedUnique(list []string, max int, valid func(string) bool) bool {
	if len(list) > max {
		return false
	}
	for i, v := range list {
		if !valid(v) || i > 0 && list[i-1] >= v {
			return false
		}
	}
	return true
}

func validVirtualApp(v VirtualApp, revision uint64) bool {
	if _, ok := ValidVPNPool(v.Pool); !ok || !validID(v.Tenant) || !validID(v.App) || !validID(v.Network) || v.Revision == 0 || v.Revision > revision {
		return false
	}
	if !sortedUnique(v.Users, MaxVirtualAppUsers, validID) || !sortedUnique(v.Gateways, MaxVirtualAppNodes, validID) || !sortedUnique(v.Anchors, MaxVirtualAppNodes, validID) || len(v.Gateways) == 0 {
		return false
	}
	if len(v.Egress) != 0 {
		rec, err := netpolicy.Egress.Normalize(netpolicy.App, v.Egress, nil)
		if err != nil || !slices.Equal(rec.Allow, v.Egress) || len(rec.Deny) != 0 {
			return false
		}
	}
	return true
}

// VirtualApps reads the committed book; before its first change it is empty.
func (p Policy) VirtualApps(s state.State) (VirtualApps, error) {
	b, _, err := p.virtualApps(s)
	return b, err
}

func (p Policy) virtualApps(s state.State) (VirtualApps, VirtualAppChange, error) {
	raw, revision, err := readCheckpoint(s, VirtualAppsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return VirtualApps{}, VirtualAppChange{}, err
	}
	if raw == nil {
		return VirtualApps{Apps: []VirtualApp{}}, VirtualAppChange{}, nil
	}
	var disk virtualAppsCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || len(disk.Apps) > MaxVirtualApps || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil {
		return VirtualApps{}, VirtualAppChange{}, ErrCatalog
	}
	if a := disk.Last.Origin.Change.Action; a == PutVirtualAppAction || a == DeleteVirtualAppAction {
		if disk.Last.Origin.Change.Expected != disk.Last.From {
			return VirtualApps{}, VirtualAppChange{}, ErrCatalog
		}
	} else if a != AdoptVirtualAppAction && !vpnRowsCleanup(a) {
		return VirtualApps{}, VirtualAppChange{}, ErrCatalog
	}
	for i, v := range disk.Apps {
		if !validVirtualApp(v, revision) || i > 0 && virtualAppKey(disk.Apps[i-1].Tenant, disk.Apps[i-1].App) >= virtualAppKey(v.Tenant, v.App) {
			return VirtualApps{}, VirtualAppChange{}, ErrCatalog
		}
	}
	if disk.Apps == nil {
		disk.Apps = []VirtualApp{}
	}
	return VirtualApps{Revision: disk.Revision, Apps: disk.Apps, Adopted: disk.Adopted}, disk.Last, nil
}

// authorizeVirtualApp: whoever manages the tenant's networks declares its
// virtual apps (the app is a way into the tenant's network).
func (p Policy) authorizeVirtualApp(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	var tenant string
	switch op.Change.Action {
	case PutVirtualAppAction:
		var q VirtualAppPut
		if canonical(op.Change.Payload, &q) != nil {
			return access.ErrInvalid
		}
		tenant = q.Tenant
	case DeleteVirtualAppAction:
		var q VirtualAppSelection
		if canonical(op.Change.Payload, &q) != nil {
			return access.ErrInvalid
		}
		tenant = q.Tenant
	default:
		return access.ErrInvalid
	}
	if !validID(tenant) {
		return access.ErrInvalid
	}
	return c.AuthorizeSession(op.Session, p.Cluster, p.Issuer(op.Session.Issuer), op.At, tenant, access.ManageNetwork, "")
}

// ExplainVirtualApp replays a virtual app change on the local view and names
// the check that refuses it, for the node's log. It decides nothing.
func (p Policy) ExplainVirtualApp(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceVirtualApps(s, cmd)
	switch {
	case code == state.Applied:
		return "the change applies on this server's view now"
	case why != "":
		return fmt.Sprintf("code=%d %s", code, why)
	case code == state.NotMet:
		return fmt.Sprintf("code=%d %s", code, string(writes[""]))
	}
	return fmt.Sprintf("code=%d (no reason from the reducer)", code)
}

func sortedCopy(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return slices.Compact(out)
}

// virtualAppFits checks what a declaration names against the cluster. A
// non-empty fixed text is a refusal; detail has the values for the log.
func (p Policy) virtualAppFits(s state.State, users access.Catalog, v VirtualApp) (fixed, detail string, code state.Code) {
	if row, ok := users.Tenant(v.Tenant); !ok || row.Phase == access.TenantDeleted {
		return "virtual app: there is no such tenant", "tenant " + v.Tenant + " does not exist or is deleted", state.Applied
	}
	apps, err := p.Apps(s)
	if err != nil {
		p.note("the apps book does not read: " + err.Error())
		return "", "", state.Invalid
	}
	if _, taken := apps.lookup(appKey(v.Tenant, v.App)); taken {
		return "virtual app: an app of that name exists", "the tenant " + v.Tenant + " already has an app named " + v.App, state.Applied
	}
	res, err := p.Resources(s)
	if err != nil {
		p.note("the resources book does not read: " + err.Error())
		return "", "", state.Invalid
	}
	if !slices.ContainsFunc(res.Networks.AllNetworks(), func(n tenancy.Network) bool { return n.Tenant == v.Tenant && n.Logical == v.Network }) {
		return "virtual app: there is no such network", "the tenant " + v.Tenant + " has no network named " + v.Network, state.Applied
	}
	for _, u := range v.Users {
		if _, ok := users.User(u); !ok {
			return "virtual app: a listed user does not exist", "user " + u + " does not exist", state.Applied
		}
	}
	members, err := p.Members(s)
	if err != nil {
		p.note("the member directory does not read: " + err.Error())
		return "", "", state.Invalid
	}
	for _, n := range slices.Concat(v.Gateways, v.Anchors) {
		if e, ok := members.Entry(n); !ok || !membership.FullMember(e) {
			return "virtual app: a listed node is not a full member", "node " + n + " is not a full member", state.Applied
		}
	}
	return "", "", state.Applied
}

// The committed texts of a refused change are fixed in this file; the values
// go to the node's log through ExplainVirtualApp.
func (p Policy) reduceVirtualApps(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != VirtualAppsKey || cmd.Kind != state.Module {
		p.note("the command is not a module command of " + VirtualAppsKey)
		return nil, state.Forbidden
	}
	first := p
	p, err := p.Current(s)
	if err != nil {
		first.note("the cluster's current installation does not read: " + err.Error())
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		p.note("the account catalog does not read: " + err.Error())
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil {
		p.note("the signed operation does not verify: " + err.Error())
		return nil, state.Forbidden
	}
	if err := authorizeVirtualAppBook(p, s, users, op); err != nil {
		p.note("the session may not declare virtual apps of this tenant (needs the network right in the tenant and the action in its ceiling): " + err.Error())
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptVirtualAppAction {
		return p.adoptVirtualApp(s, users, op)
	}
	b, err := p.VirtualApps(s)
	if err != nil {
		p.note("the virtual app book does not read: " + err.Error())
		return nil, state.Invalid
	}
	if op.Change.Expected != b.Revision || b.Revision == ^uint64(0) {
		p.note(fmt.Sprintf("the book is at revision %d, the change expected %d", b.Revision, op.Change.Expected))
		return nil, state.ConditionFailed
	}
	refuse := func(fixed, detail string) (map[string][]byte, state.Code) {
		p.note(detail)
		return state.RefuseCode(VirtualAppRefused, fixed)
	}
	reserved, err := p.VPNAddresses(s)
	if err != nil {
		p.note("the VPN address book does not read: " + err.Error())
		return nil, state.Invalid
	}
	holds := func(tenant, app string) bool {
		return slices.ContainsFunc(reserved.Addresses, func(a VPNAddress) bool { return a.Tenant == tenant && a.App == app })
	}
	next := b.Revision + 1
	switch op.Change.Action {
	case PutVirtualAppAction:
		var q VirtualAppPut
		if canonical(op.Change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.App) || !validID(q.Network) {
			p.note(fmt.Sprintf("the payload is malformed: tenant=%q app=%q network=%q", q.Tenant, q.App, q.Network))
			return nil, state.Invalid
		}
		if _, ok := ValidVPNPool(q.Pool); !ok {
			p.note("the pool " + q.Pool + " is not a canonical IPv4 prefix of 16 to 29 bits")
			return nil, state.Invalid
		}
		v := VirtualApp{Tenant: q.Tenant, App: q.App, Network: q.Network, Pool: q.Pool, Users: sortedCopy(q.Users), Gateways: sortedCopy(q.Gateways), Anchors: sortedCopy(q.Anchors), Revision: next}
		if len(v.Users) != len(q.Users) || len(v.Gateways) != len(q.Gateways) || len(v.Anchors) != len(q.Anchors) {
			p.note("a user, gateway or anchor is listed twice")
			return nil, state.Invalid
		}
		if len(q.Egress) != 0 {
			rec, err := netpolicy.Egress.Normalize(netpolicy.App, q.Egress, nil)
			if err != nil || len(rec.Deny) != 0 {
				p.note(fmt.Sprintf("the egress list does not normalize: %v", err))
				return nil, state.Invalid
			}
			v.Egress = rec.Allow
		}
		if !validVirtualApp(v, next) {
			p.note("the declaration is out of bounds (users, gateways or anchors too many, or no gateway)")
			return nil, state.Invalid
		}
		if fixed, detail, code := p.virtualAppFits(s, users, v); code != state.Applied {
			return nil, code
		} else if fixed != "" {
			return refuse(fixed, detail)
		}
		old, exists := b.Lookup(q.Tenant, q.App)
		if exists && old.Pool != v.Pool && holds(q.Tenant, q.App) {
			return refuse("virtual app: its address range cannot change while keys hold addresses", "the app "+q.Tenant+"/"+q.App+" holds reservations in "+old.Pool+"; release them before moving to "+v.Pool)
		}
		if !exists && len(b.Apps) >= MaxVirtualApps {
			return refuse("virtual app: the book is full", fmt.Sprintf("the book already holds %d virtual apps", len(b.Apps)))
		}
		b.Apps = slices.DeleteFunc(slices.Clone(b.Apps), func(x VirtualApp) bool { return x.Tenant == q.Tenant && x.App == q.App })
		b.Apps = append(b.Apps, v)
		slices.SortFunc(b.Apps, func(x, y VirtualApp) int {
			return cmp.Compare(virtualAppKey(x.Tenant, x.App), virtualAppKey(y.Tenant, y.App))
		})
	case DeleteVirtualAppAction:
		var q VirtualAppSelection
		if canonical(op.Change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.App) {
			p.note(fmt.Sprintf("the payload is malformed: tenant=%q app=%q", q.Tenant, q.App))
			return nil, state.Invalid
		}
		if _, ok := b.Lookup(q.Tenant, q.App); !ok {
			return refuse("virtual app: there is no such virtual app", "the tenant "+q.Tenant+" has no virtual app "+q.App)
		}
		if holds(q.Tenant, q.App) {
			return refuse("virtual app: keys still hold addresses in it", "the app "+q.Tenant+"/"+q.App+" still holds reserved VPN addresses; release them first")
		}
		b.Apps = slices.DeleteFunc(slices.Clone(b.Apps), func(x VirtualApp) bool { return x.Tenant == q.Tenant && x.App == q.App })
	default:
		p.note("the action " + op.Change.Action + " is not a virtual app action")
		return nil, state.Invalid
	}
	return p.writeVirtualApps(s, next, b, VirtualAppChange{Origin: op, From: b.Revision, To: next})
}

// authorizeVirtualAppBook: an import's adoption is the system
// administrator's.
func authorizeVirtualAppBook(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	if op.Change.Action == AdoptVirtualAppAction {
		return authorizeSystemCluster(p, s, c, op)
	}
	return p.authorizeVirtualApp(c, op)
}

// virtualAppsBook is the VirtualAppsKey book (books.go).
var virtualAppsBook = Book{
	Key:       VirtualAppsKey,
	Actions:   []string{PutVirtualAppAction, DeleteVirtualAppAction, AdoptVirtualAppAction},
	Authorize: authorizeVirtualAppBook,
	Reduce:    Policy.reduceVirtualApps,
}
