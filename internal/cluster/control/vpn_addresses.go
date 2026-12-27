// SPDX-License-Identifier: Apache-2.0

package control

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// VPNAddressesKey is the book of the addresses reserved for VPN access keys
// (next-version/network-vpn.md 2, vpn-user-keys.md 2). A WireGuard client
// configuration names its own address, so the address is fixed state: it is
// reserved once per (virtual app, key) and kept until the key is revoked or
// the reservation is released. Who is connected right now is live and not
// kept here.
const VPNAddressesKey = "control/vpn-addresses"

// VPN address actions. Payloads VPNAddressReserve and VPNAddressRelease;
// Change.Expected is the book revision.
const (
	ReserveVPNAddressAction = "reserve-vpn-address"
	ReleaseVPNAddressAction = "release-vpn-address"
)

const (
	// MaxVPNAddresses bounds the reservations of one cluster.
	MaxVPNAddresses = 8192
	// MaxVPNPools bounds the virtual apps that hold reservations.
	MaxVPNPools = 256
	// VPNAddressRefused is the reason code of a refused reservation.
	VPNAddressRefused = "VPN_ADDRESS_REFUSED"
)

// VPNAddressReserve reserves one address for the VPN key Credential of User
// in the virtual app Tenant/App, out of Pool (the virtual app's address
// range, an IPv4 prefix). The first reservation of an app fixes its pool; a
// later one must name the same.
type VPNAddressReserve struct {
	Tenant, App string
	User        string
	Credential  string
	Pool        string
}

// VPNAddressRelease frees one reservation. It needs no pool and works after
// the key was revoked.
type VPNAddressRelease struct {
	Tenant, App string
	User        string
	Credential  string
}

// VPNAddress is one reservation. Address is the client's address inside Pool.
type VPNAddress struct {
	Tenant, App string
	User        string
	Credential  string
	Address     string
	// Revision is the book revision that made it.
	Revision uint64
}

// VPNPool is the address range a virtual app's reservations come from.
type VPNPool struct {
	Tenant, App string
	Prefix      string
}

// VPNAddresses is the committed book: pools sorted by app, reservations
// sorted by (tenant, app, user, credential).
type VPNAddresses struct {
	Revision  uint64
	Pools     []VPNPool
	Addresses []VPNAddress
	Adopted   []settingProvenance `json:",omitempty"`
}

type vpnAddressesCheckpoint struct {
	Schema    uint8
	Cluster   [32]byte
	Revision  uint64
	Pools     []VPNPool
	Addresses []VPNAddress
	// Adopted are the reservations that came from an export.
	Adopted []settingProvenance `json:",omitempty"`
	Last    VPNAddressChange
}

// VPNAddressChange is the last committed change, kept for its record.
type VPNAddressChange struct {
	Origin   UserOperation
	From, To uint64
}

func vpnAddressKey(a VPNAddress) string {
	return a.Tenant + "\x00" + a.App + "\x00" + a.User + "\x00" + a.Credential
}

func vpnPoolKey(x VPNPool) string { return x.Tenant + "\x00" + x.App }

// Lookup is the reservation of one key in one app.
func (b VPNAddresses) Lookup(tenant, app, user, credential string) (VPNAddress, bool) {
	k := vpnAddressKey(VPNAddress{Tenant: tenant, App: app, User: user, Credential: credential})
	i, ok := slices.BinarySearchFunc(b.Addresses, k, func(x VPNAddress, k string) int { return cmp.Compare(vpnAddressKey(x), k) })
	if !ok {
		return VPNAddress{}, false
	}
	return b.Addresses[i], true
}

// Pool is the range of one virtual app, when it holds reservations.
func (b VPNAddresses) Pool(tenant, app string) (VPNPool, bool) {
	k := tenant + "\x00" + app
	i, ok := slices.BinarySearchFunc(b.Pools, k, func(x VPNPool, k string) int { return cmp.Compare(vpnPoolKey(x), k) })
	if !ok {
		return VPNPool{}, false
	}
	return b.Pools[i], true
}

// ValidVPNPool reports whether p is an address range reservations may come
// from: an IPv4 prefix in canonical form (no host bits) of 16 to 29 bits, so
// it has a network address, a gateway address and at least a few hosts.
func ValidVPNPool(p string) (netip.Prefix, bool) {
	x, err := netip.ParsePrefix(p)
	if err != nil || !x.Addr().Is4() || x.Masked() != x || x.Bits() < 16 || x.Bits() > 29 || x.String() != p {
		return netip.Prefix{}, false
	}
	return x, true
}

// next is the lowest free host address of pool: not the network address, not
// the first host (the virtual app's own gateway address), not the broadcast
// address, and not held by another key.
func (b VPNAddresses) next(tenant, app string, pool netip.Prefix) (netip.Addr, bool) {
	used := map[netip.Addr]bool{}
	for _, a := range b.Addresses {
		if a.Tenant == tenant && a.App == app {
			if x, err := netip.ParseAddr(a.Address); err == nil {
				used[x] = true
			}
		}
	}
	first := pool.Addr().Next()
	for c := first.Next(); pool.Contains(c.Next()); c = c.Next() {
		if !used[c] {
			return c, true
		}
	}
	return netip.Addr{}, false
}

func (b VPNAddresses) valid(cluster [32]byte, revision uint64) bool {
	if len(b.Addresses) > MaxVPNAddresses || len(b.Pools) > MaxVPNPools {
		return false
	}
	pools := map[string]netip.Prefix{}
	for i, x := range b.Pools {
		pre, ok := ValidVPNPool(x.Prefix)
		if !ok || !validID(x.Tenant) || !validID(x.App) || i > 0 && vpnPoolKey(b.Pools[i-1]) >= vpnPoolKey(x) {
			return false
		}
		pools[vpnPoolKey(x)] = pre
	}
	// A reservation's address is unique within its app only (two apps may use
	// the same range). The rows are sorted by app, so one app's rows are
	// contiguous and remembering the last app per address is enough.
	seen := map[netip.Addr]string{}
	for i, a := range b.Addresses {
		pre, ok := pools[a.Tenant+"\x00"+a.App]
		addr, err := netip.ParseAddr(a.Address)
		if !ok || err != nil || !pre.Contains(addr) || addr == pre.Addr() || addr == pre.Addr().Next() || !validID(a.User) || a.Credential == "" || len(a.Credential) > 128 || a.Revision == 0 || a.Revision > revision || i > 0 && vpnAddressKey(b.Addresses[i-1]) >= vpnAddressKey(a) {
			return false
		}
		if other, dup := seen[addr]; dup && other == a.Tenant+"\x00"+a.App {
			return false
		}
		seen[addr] = a.Tenant + "\x00" + a.App
	}
	return true
}

// VPNAddresses reads the committed book; before its first change it is empty.
func (p Policy) VPNAddresses(s state.State) (VPNAddresses, error) {
	b, _, err := p.vpnAddresses(s)
	return b, err
}

func (p Policy) vpnAddresses(s state.State) (VPNAddresses, VPNAddressChange, error) {
	raw, revision, err := readCheckpoint(s, VPNAddressesKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return VPNAddresses{}, VPNAddressChange{}, err
	}
	if raw == nil {
		return VPNAddresses{Pools: []VPNPool{}, Addresses: []VPNAddress{}}, VPNAddressChange{}, nil
	}
	var disk vpnAddressesCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision || disk.Last.To != revision || disk.Last.From+1 != revision || disk.Last.Origin.VerifyOriginal(p.Cluster) != nil {
		return VPNAddresses{}, VPNAddressChange{}, ErrCatalog
	}
	if a := disk.Last.Origin.Change.Action; a == ReserveVPNAddressAction || a == ReleaseVPNAddressAction {
		if disk.Last.Origin.Change.Expected != disk.Last.From {
			return VPNAddresses{}, VPNAddressChange{}, ErrCatalog
		}
	} else if a != AdoptVPNAddressAction && !vpnRowsCleanup(a) {
		return VPNAddresses{}, VPNAddressChange{}, ErrCatalog
	}
	b := VPNAddresses{Revision: disk.Revision, Pools: disk.Pools, Addresses: disk.Addresses, Adopted: disk.Adopted}
	if !b.valid(p.Cluster, revision) {
		return VPNAddresses{}, VPNAddressChange{}, ErrCatalog
	}
	if b.Pools == nil {
		b.Pools = []VPNPool{}
	}
	if b.Addresses == nil {
		b.Addresses = []VPNAddress{}
	}
	return b, disk.Last, nil
}

// authorizeVPNAddress: the account that owns the key reserves and releases
// its own addresses with its credential-management rights; anyone else needs
// the cluster's.
func (p Policy) authorizeVPNAddress(c access.Catalog, op UserOperation) error {
	if c.OperationAllowed(op.Session, op.Change.Action) != nil {
		return access.ErrDenied
	}
	var user, tenant string
	switch op.Change.Action {
	case ReserveVPNAddressAction:
		var q VPNAddressReserve
		if canonical(op.Change.Payload, &q) != nil {
			return access.ErrInvalid
		}
		user, tenant = q.User, q.Tenant
	case ReleaseVPNAddressAction:
		var q VPNAddressRelease
		if canonical(op.Change.Payload, &q) != nil {
			return access.ErrInvalid
		}
		user, tenant = q.User, q.Tenant
	default:
		return access.ErrInvalid
	}
	issuer := p.Issuer(op.Session.Issuer)
	if user == op.Session.User {
		if err := c.AuthorizeCredentialManagement(op.Session, p.Cluster, issuer, op.At, user); err != nil {
			return err
		}
		// The key's owner may take an address only in a tenant it may call
		// services of (the tenant's VPN use): a key does not give a name in
		// another tenant's virtual apps, nor a say in their pools. Freeing
		// one's own address needs no more than owning the key.
		if op.Change.Action == ReserveVPNAddressAction {
			return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, tenant, access.CallService, "")
		}
		return nil
	}
	return c.AuthorizeSession(op.Session, p.Cluster, issuer, op.At, "", access.ManageCluster, "")
}

// ExplainVPNAddress replays a VPN address change on the local view and names
// the check that refuses it, for the node's log. It decides nothing.
func (p Policy) ExplainVPNAddress(s state.State, cmd state.Command) string {
	var why string
	q := p
	q.why = &why
	writes, code := q.reduceVPNAddresses(s, cmd)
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

// The committed texts of a refused change are fixed in this file; the values
// (the key, the pool) go to the node's log through ExplainVPNAddress.
func (p Policy) reduceVPNAddresses(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != VPNAddressesKey || cmd.Kind != state.Module {
		p.note("the command is not a module command of " + VPNAddressesKey)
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
	if err := authorizeVPNAddressBook(p, s, users, op); err != nil {
		p.note("the session may not reserve or release this VPN address (the key's account needs credential management and, to reserve, call-service in the tenant; anyone else needs the cluster's): " + err.Error())
		return nil, state.Forbidden
	}
	if op.Change.Action == AdoptVPNAddressAction {
		return p.adoptVPNAddress(s, users, op)
	}
	b, err := p.VPNAddresses(s)
	if err != nil {
		p.note("the VPN address book does not read: " + err.Error())
		return nil, state.Invalid
	}
	if op.Change.Expected != b.Revision || b.Revision == ^uint64(0) {
		p.note(fmt.Sprintf("the book is at revision %d, the change expected %d", b.Revision, op.Change.Expected))
		return nil, state.ConditionFailed
	}
	refuse := func(fixed, detail string) (map[string][]byte, state.Code) {
		p.note(detail)
		return state.RefuseCode(VPNAddressRefused, fixed)
	}
	next := b.Revision + 1
	switch op.Change.Action {
	case ReserveVPNAddressAction:
		var q VPNAddressReserve
		if canonical(op.Change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.App) || !validID(q.User) || q.Credential == "" || len(q.Credential) > 128 {
			p.note(fmt.Sprintf("the payload is malformed: tenant=%q app=%q user=%q credential=%q", q.Tenant, q.App, q.User, q.Credential))
			return nil, state.Invalid
		}
		pool, ok := ValidVPNPool(q.Pool)
		if !ok {
			p.note("the pool " + q.Pool + " is not a canonical IPv4 prefix of 16 to 29 bits")
			return nil, state.Invalid
		}
		u, found := users.User(q.User)
		if !found || !u.Enabled || !slices.ContainsFunc(u.Credentials, func(c access.Credential) bool {
			return c.ID == q.Credential && c.Method == access.VPNKey && c.Enabled
		}) {
			return refuse("vpn address: the account holds no such enabled VPN key", "user "+q.User+" holds no enabled VPN key "+q.Credential)
		}
		if row, ok := users.Tenant(q.Tenant); !ok || row.Phase == access.TenantDeleted {
			return refuse("vpn address: there is no such tenant", "tenant "+q.Tenant+" does not exist or is deleted")
		}
		virtual, err := p.VirtualApps(s)
		if err != nil {
			p.note("the virtual app book does not read: " + err.Error())
			return nil, state.Invalid
		}
		app, declared := virtual.Lookup(q.Tenant, q.App)
		switch {
		case !declared:
			return refuse("vpn address: there is no such virtual app", "the tenant "+q.Tenant+" has no virtual app "+q.App)
		case app.Pool != q.Pool:
			return refuse("vpn address: the pool is not the app's pool", "the virtual app "+q.Tenant+"/"+q.App+" draws from "+app.Pool+", not "+q.Pool)
		case !slices.Contains(app.Users, q.User):
			return refuse("vpn address: the user may not connect to this app", "the user "+q.User+" is not in the users of the virtual app "+q.Tenant+"/"+q.App)
		}
		if _, held := b.Lookup(q.Tenant, q.App, q.User, q.Credential); held {
			return refuse("vpn address: the key already has an address in this app", "the key "+q.Credential+" of "+q.User+" already holds an address in "+q.Tenant+"/"+q.App)
		}
		if have, ok := b.Pool(q.Tenant, q.App); ok {
			if have.Prefix != q.Pool {
				return refuse("vpn address: the pool is not the app's pool", "the app "+q.Tenant+"/"+q.App+" draws from "+have.Prefix+", not "+q.Pool)
			}
		} else {
			if len(b.Pools) >= MaxVPNPools {
				return refuse("vpn address: too many apps hold reservations", fmt.Sprintf("the book already holds %d pools", len(b.Pools)))
			}
			b.Pools = append(slices.Clone(b.Pools), VPNPool{Tenant: q.Tenant, App: q.App, Prefix: q.Pool})
			slices.SortFunc(b.Pools, func(x, y VPNPool) int { return cmp.Compare(vpnPoolKey(x), vpnPoolKey(y)) })
		}
		if len(b.Addresses) >= MaxVPNAddresses {
			return refuse("vpn address: the book is full", fmt.Sprintf("the book already holds %d reservations", len(b.Addresses)))
		}
		addr, ok := b.next(q.Tenant, q.App, pool)
		if !ok {
			return refuse("vpn address: the pool has no free address", "the pool "+q.Pool+" of "+q.Tenant+"/"+q.App+" has no free host address")
		}
		b.Addresses = append(slices.Clone(b.Addresses), VPNAddress{Tenant: q.Tenant, App: q.App, User: q.User, Credential: q.Credential, Address: addr.String(), Revision: next})
		slices.SortFunc(b.Addresses, func(x, y VPNAddress) int { return cmp.Compare(vpnAddressKey(x), vpnAddressKey(y)) })
	case ReleaseVPNAddressAction:
		var q VPNAddressRelease
		if canonical(op.Change.Payload, &q) != nil || !validID(q.Tenant) || !validID(q.App) || !validID(q.User) || q.Credential == "" || len(q.Credential) > 128 {
			p.note(fmt.Sprintf("the payload is malformed: tenant=%q app=%q user=%q credential=%q", q.Tenant, q.App, q.User, q.Credential))
			return nil, state.Invalid
		}
		if _, held := b.Lookup(q.Tenant, q.App, q.User, q.Credential); !held {
			return refuse("vpn address: there is no such reservation", "the key "+q.Credential+" of "+q.User+" holds no address in "+q.Tenant+"/"+q.App)
		}
		k := vpnAddressKey(VPNAddress{Tenant: q.Tenant, App: q.App, User: q.User, Credential: q.Credential})
		b.Addresses = slices.DeleteFunc(slices.Clone(b.Addresses), func(a VPNAddress) bool { return vpnAddressKey(a) == k })
		// An app with no reservation left forgets its pool, so a later one
		// may start from another range (the app was redeclared).
		if !slices.ContainsFunc(b.Addresses, func(a VPNAddress) bool { return a.Tenant == q.Tenant && a.App == q.App }) {
			b.Pools = slices.DeleteFunc(slices.Clone(b.Pools), func(x VPNPool) bool { return x.Tenant == q.Tenant && x.App == q.App })
		}
	default:
		p.note("the action " + op.Change.Action + " is not a VPN address action")
		return nil, state.Invalid
	}
	return p.writeVPNAddresses(s, next, b, VPNAddressChange{Origin: op, From: b.Revision, To: next})
}

// authorizeVPNAddressBook: an import's adoption is the system
// administrator's.
func authorizeVPNAddressBook(p Policy, s state.State, c access.Catalog, op UserOperation) error {
	if op.Change.Action == AdoptVPNAddressAction {
		return authorizeSystemCluster(p, s, c, op)
	}
	return p.authorizeVPNAddress(c, op)
}

// vpnAddressesBook is the VPNAddressesKey book (books.go).
var vpnAddressesBook = Book{
	Key:       VPNAddressesKey,
	Actions:   []string{ReserveVPNAddressAction, ReleaseVPNAddressAction, AdoptVPNAddressAction},
	Authorize: authorizeVPNAddressBook,
	Reduce:    Policy.reduceVPNAddresses,
}
