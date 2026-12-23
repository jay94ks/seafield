// SPDX-License-Identifier: Apache-2.0

// Package answer is sfcd's side of the contract with sfvd (internal/vpnd): it
// answers Seats, Allowed, Keys and Occupy from the committed books (virtual
// apps, reserved addresses, the account catalog) and the seats the ingress
// manager serves. It holds no state of its own beyond a version counter: what
// it says is a function of the cluster's state, and sfvd only asks.
package answer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/vpnd"
)

// Source is what the answers read. Everything it gives is a view, never a
// copy that must be kept: it is asked again for every answer.
type Source interface {
	// Books are the committed books this node's view holds.
	Books(ctx context.Context) (Books, error)
	// Changed is closed at the next change of the state or of which nodes are
	// alive. Ask again for a new one after it fired.
	Changed() <-chan struct{}
	// Seats waits like ingress.Manager.WaitVPNSeats.
	Seats(ctx context.Context, after uint64) ([]ingress.VPNSeat, uint64, error)
	// Alive says whether a node is live now (liveness, not Raft state).
	Alive(node string) bool
	// Occupy records that a client key took or gave back its address.
	Occupy(tenant, app, user, credential, address string, up bool, at time.Time)
}

// ErrBooks is the answer when the committed books cannot be read. It is an
// error, never an empty answer: an empty key set would tell sfvd to drop every
// peer because of a read that failed for a moment.
var ErrBooks = errors.New("the committed books do not read")

// Books are the three committed books the answers are made of.
type Books struct {
	Apps      control.VirtualApps
	Addresses control.VPNAddresses
	Catalog   access.Catalog
}

// BooksOf reads the books out of a committed state.
func BooksOf(p control.Policy, s state.State) (Books, error) {
	apps, err := p.VirtualApps(s)
	if err != nil {
		return Books{}, err
	}
	addrs, err := p.VPNAddresses(s)
	if err != nil {
		return Books{}, err
	}
	cat, err := p.Catalog(s)
	if err != nil {
		return Books{}, err
	}
	return Books{apps, addrs, cat}, nil
}

// Answerer implements vpnd.Service.
type Answerer struct {
	Src Source
	Now func() time.Time
	// Ring answers the server key ops. Without it they are refused.
	Ring *ServerKey
	// Carrier carries the packet stream of a seat. Without it the packets op
	// is refused.
	Carrier Carrier

	mu      sync.Mutex
	base    uint64 // distinguishes this run from an earlier one: a counter alone could repeat
	count   uint64
	lastSig string
}

var _ vpnd.Service = (*Answerer)(nil)

// New starts an answerer. Its seat versions begin at the start time so that
// a restart of sfcd never repeats a version sfvd already holds.
func New(src Source, now func() time.Time) *Answerer {
	return &Answerer{Src: src, Now: now, base: uint64(now().UnixMilli()) << 20}
}

// Anchor is the node that injects the app's traffic now: the first of the
// declared candidates, in their order, that is alive. None alive, or none
// declared, gives "". It is live and never stored.
func Anchor(candidates []string, alive func(string) bool) string {
	for _, n := range candidates {
		if alive(n) {
			return n
		}
	}
	return ""
}

// Seats waits until the list of seats (with the anchors) differs from the
// version the caller holds.
func (a *Answerer) Seats(ctx context.Context, after uint64) (vpnd.SeatsAnswer, error) {
	a.touch()
	for {
		ch := a.Src.Changed()
		b, err := a.Src.Books(ctx)
		if err != nil {
			// Whatever the read failed with (a deadline at the end of the wait
			// too), it is a failed read, never "the wait ended": an empty seat
			// list would make sfvd take every seat down.
			return vpnd.SeatsAnswer{}, ErrBooks
		}
		apps := b.Apps
		list, _ := a.currentSeats()
		out := vpnd.SeatsAnswer{Seats: make([]vpnd.Seat, 0, len(list))}
		for _, s := range list {
			seat := vpnd.Seat{ID: s.ID, Tenant: s.Tenant, App: s.App, Port: s.Port}
			for _, p := range s.Sources {
				seat.Sources = append(seat.Sources, p.String())
			}
			if v, ok := apps.Lookup(s.Tenant, s.App); ok {
				seat.Anchor = Anchor(v.Anchors, a.Src.Alive)
			}
			out.Seats = append(out.Seats, seat)
		}
		sort.Slice(out.Seats, func(i, j int) bool { return out.Seats[i].ID < out.Seats[j].ID })
		out.Version = a.versionOf(out.Seats)
		if out.Version != after {
			return out, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
}

// versionOf moves the counter when the answer differs from the last one.
func (a *Answerer) versionOf(seats []vpnd.Seat) uint64 {
	raw, _ := json.Marshal(seats)
	a.mu.Lock()
	defer a.mu.Unlock()
	if sig := string(raw); sig != a.lastSig {
		a.lastSig = sig
		a.count++
	}
	return a.base + a.count
}

// keySet is who may enter an app now, with the version of that set.
type keySet struct {
	version uint64
	keys    []string
	next    time.Time // the next moment a key of the set expires; zero if none
	app     control.VirtualApp
	cat     access.Catalog
	addrs   control.VPNAddresses
}

// keysOf computes the allowed set of an app. Its version is the sum of the
// revisions of the three books it reads (each only grows, so the sum grows on
// any change) shifted to make room for the number of keys that have expired
// since: an expiry changes the set without a revision.
func (a *Answerer) keysOf(ctx context.Context, tenant, app string) (keySet, string) {
	b, err := a.Src.Books(ctx)
	if err != nil {
		return keySet{}, "state-unavailable"
	}
	apps, addrs, cat := b.Apps, b.Addresses, b.Catalog
	v, ok := apps.Lookup(tenant, app)
	if !ok {
		return keySet{version: (apps.Revision + addrs.Revision + cat.Revision()) << 10}, vpnd.ReasonNoApp
	}
	now := a.Now().Unix()
	k := keySet{app: v, cat: cat, addrs: addrs}
	expired := 0
	for _, uid := range v.Users {
		u, ok := cat.User(uid)
		if !ok || !u.Enabled {
			continue
		}
		for _, c := range u.Credentials {
			if c.Method != access.VPNKey || !c.Enabled {
				continue
			}
			if _, has := addrs.Lookup(tenant, app, u.ID, c.ID); !has {
				continue
			}
			if c.ExpiresAt != 0 {
				if c.ExpiresAt <= now {
					expired++
					continue
				}
				if t := time.Unix(c.ExpiresAt, 0); k.next.IsZero() || t.Before(k.next) {
					k.next = t
				}
			}
			k.keys = append(k.keys, base64.StdEncoding.EncodeToString(c.PublicKey[:]))
		}
	}
	slices.Sort(k.keys)
	k.version = (apps.Revision+addrs.Revision+cat.Revision())<<10 | uint64(min(expired, 1023))
	return k, ""
}

// Keys waits until the allowed set of the app differs from the version held.
// The wait ends early at the moment the next key expires.
func (a *Answerer) Keys(ctx context.Context, tenant, app string, after uint64) (vpnd.KeysAnswer, error) {
	a.touch()
	for {
		ch := a.Src.Changed()
		k, why := a.keysOf(ctx, tenant, app)
		if why == "state-unavailable" {
			return vpnd.KeysAnswer{}, ErrBooks
		}
		if k.version != after {
			return vpnd.KeysAnswer{Version: k.version, Keys: k.keys}, nil
		}
		var expiry <-chan time.Time
		var t *time.Timer
		if !k.next.IsZero() {
			t = time.NewTimer(max(time.Until(k.next), 0) + time.Second)
			expiry = t.C
		}
		select {
		case <-ch:
		case <-expiry:
		case <-ctx.Done():
			if t != nil {
				t.Stop()
			}
			return vpnd.KeysAnswer{Version: k.version, Keys: k.keys}, ctx.Err()
		}
		if t != nil {
			t.Stop()
		}
	}
}

// Allowed answers whether a client key may enter now, with the address it
// holds. A refusal names its reason; sfvd logs it and tells the client nothing.
func (a *Answerer) Allowed(ctx context.Context, tenant, app, key, source string) (vpnd.AllowedAnswer, error) {
	a.touch()
	k, why := a.keysOf(ctx, tenant, app)
	if why == "state-unavailable" {
		return vpnd.AllowedAnswer{}, ErrBooks
	}
	refuse := func(reason string) (vpnd.AllowedAnswer, error) {
		return vpnd.AllowedAnswer{Reason: reason, KeysVersion: k.version}, nil
	}
	if why != "" {
		return refuse(why)
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return refuse(vpnd.ReasonKeyUnknown)
	}
	var pk [32]byte
	copy(pk[:], raw)
	u, c, found := k.cat.VPNKeyOwner(pk)
	if !found {
		return refuse(vpnd.ReasonKeyUnknown)
	}
	if !c.Enabled || !u.Enabled || c.ExpiresAt != 0 && c.ExpiresAt <= a.Now().Unix() {
		return refuse(vpnd.ReasonRevoked)
	}
	if !slices.Contains(k.app.Users, u.ID) {
		return refuse(vpnd.ReasonNotAllowed)
	}
	addr, has := k.addrs.Lookup(tenant, app, u.ID, c.ID)
	if !has {
		return refuse(vpnd.ReasonNoAddress)
	}
	if Anchor(k.app.Anchors, a.Src.Alive) == "" {
		return refuse(vpnd.ReasonNoAnchor)
	}
	if !a.sourceAllowed(tenant, app, source) {
		return refuse(vpnd.ReasonSourceDenied)
	}
	out := vpnd.AllowedAnswer{Allowed: true, User: u.Username, Address: addr.Address, KeysVersion: k.version}
	if c.ExpiresAt != 0 {
		out.Expires = time.Unix(c.ExpiresAt, 0)
	}
	return out, nil
}

// sourceAllowed checks the client endpoint against the client ranges of the
// app's seats here; a seat without ranges takes any source.
func (a *Answerer) sourceAllowed(tenant, app, source string) bool {
	list, _ := a.currentSeats()
	ap, err := netip.ParseAddrPort(source)
	var any, matched bool
	for _, s := range list {
		if s.Tenant != tenant || s.App != app {
			continue
		}
		any = true
		if len(s.Sources) == 0 {
			return true
		}
		if err == nil {
			for _, p := range s.Sources {
				if p.Contains(ap.Addr()) {
					matched = true
				}
			}
		}
	}
	return !any || matched
}

// Occupy passes a use or release of a client address on to the live table.
func (a *Answerer) Occupy(ctx context.Context, tenant, app, key, address string, up bool, at time.Time) error {
	a.touch()
	k, why := a.keysOf(ctx, tenant, app)
	if why != "" {
		return errUnknown(why)
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return errUnknown(vpnd.ReasonKeyUnknown)
	}
	var pk [32]byte
	copy(pk[:], raw)
	u, c, found := k.cat.VPNKeyOwner(pk)
	if !found {
		return errUnknown(vpnd.ReasonKeyUnknown)
	}
	a.Src.Occupy(tenant, app, u.ID, c.ID, address, up, at)
	return nil
}

type errUnknown string

func (e errUnknown) Error() string { return "vpn: " + string(e) }

// currentSeats is the list the ingress manager serves now, without waiting.
func (a *Answerer) currentSeats() ([]ingress.VPNSeat, uint64) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // an ended context makes the wait return the current list at once
	list, v, _ := a.Src.Seats(ctx, ^uint64(0))
	return list, v
}

var errNoKeyring = errors.New("this node does not manage a server key")

// Command and Report answer the server key ops (serverkey.go).
func (a *Answerer) Command(ctx context.Context, after uint64) (vpnd.CommandAnswer, error) {
	if a.Ring == nil {
		return vpnd.CommandAnswer{}, errNoKeyring
	}
	return a.Ring.Command(ctx, after)
}

func (a *Answerer) Report(_ context.Context, r vpnd.Request) error {
	if a.Ring == nil {
		return errNoKeyring
	}
	return a.Ring.Report(r)
}

// touch notes that sfvd is asking: any ask proves it is there.
func (a *Answerer) touch() {
	if a.Ring != nil {
		a.Ring.Touch()
	}
}

// Carrier carries the packets of the seat on a port over a connection: it
// returns when the stream ends or ctx does.
type Carrier interface {
	Carry(ctx context.Context, port uint16, c net.Conn) error
}

var errNoCarrier = errors.New("this sfcd carries no packets for sfvd")

func (a *Answerer) Packets(ctx context.Context, port uint16, c net.Conn) error {
	if a.Carrier == nil {
		return errNoCarrier
	}
	return a.Carrier.Carry(ctx, port, c)
}
