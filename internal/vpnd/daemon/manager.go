// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
)

// HandshakeLimit is how long a peer may go without a handshake before its
// address is given back (wireguard re-handshakes at least every 3 minutes
// while a client is connected).
const HandshakeLimit = 180 * time.Second

// PendingLimit is how long an admitted key may stay a pending peer: the key
// is public, so the hook's claim proves nothing, and only a handshake after
// the peer was added shows the sender owns it. A peer without one in this time
// is removed without a word to sfcd (it never held its address).
const PendingLimit = 15 * time.Second

// RekeyAfter is when WireGuard normally starts the next handshake of a session
// that is in use (120 s); one that comes sooner is a client that started over
// (another place, a restart), and one later than HandshakeLimit comes after
// the session expired. A handshake between the two is a normal rekey: the user
// stayed where it was, and nothing is reported for it.
const RekeyAfter = 120 * time.Second

// Manager keeps one device per seat sfcd says this node serves, admits the
// keys sfcd allows, and drops the keys it stops allowing. It only asks: the
// seats and the key sets come from long waits, every unknown key from one
// Allowed question.
type Manager struct {
	Client  vpnd.Client
	Open    OpenFunc
	Private [32]byte
	Guard   *vpnd.Guard
	Logf    func(format string, args ...any)
	Now     func() time.Time
	// Retry is the wait after a failed ask (default 1s).
	Retry time.Duration

	mu    sync.Mutex
	seats map[string]*seat
	// keyless is true after Drop (the server key was destroyed): no seat is
	// open and none opens until SetPrivate. want is the seat list sfcd last
	// gave, so a new key reopens them.
	keyless bool
	want    []vpnd.Seat
	ctx     context.Context

	// opening holds the seats sfcd named whose device did not open, with when
	// to try again. They are retried with a growing wait (up to
	// MaxOpenRetry) without waiting for sfcd's seat list to change.
	opening map[string]*openFail

	lmu  sync.Mutex
	last map[string]string
}

// MaxOpenRetry is the longest wait between two tries to open a seat's device.
const MaxOpenRetry = 30 * time.Second

type openFail struct {
	why   string
	tries int
	wait  time.Duration
	next  time.Time
}

// failed logs a failed ask once per distinct reason; ok logs the recovery.
func (m *Manager) failed(what string, err error) {
	m.lmu.Lock()
	defer m.lmu.Unlock()
	if m.last == nil {
		m.last = map[string]string{}
	}
	if m.last[what] == err.Error() {
		return
	}
	m.last[what] = err.Error()
	m.Logf("%s: sfcd did not answer (%v); asking again", what, err)
}

func (m *Manager) ok(what string) {
	m.lmu.Lock()
	defer m.lmu.Unlock()
	if _, bad := m.last[what]; bad {
		delete(m.last, what)
		m.Logf("%s: sfcd answers again", what)
	}
}

type seat struct {
	vpnd.Seat
	dev    Device
	cancel context.CancelFunc
	ctx    context.Context // ends when the seat goes
	// cache is this seat's: the Keys version is the app's, not the node's.
	cache *vpnd.AllowCache

	mu      sync.Mutex
	keys    map[string]bool
	peers   map[string]string // key -> address
	since   map[string]time.Time
	user    map[string]string
	live    map[string]bool      // peers whose handshake was seen (address held)
	shake   map[string]time.Time // the last handshake seen of a live peer
	pending map[string]bool
}

// SetPrivate makes key the server key: every open device takes it at once
// (its sessions made with the old key end) and devices opened later start with
// it. It returns the first device error, after trying them all.
func (m *Manager) SetPrivate(key [32]byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Private = key
	if m.keyless {
		m.keyless = false
		if m.ctx != nil {
			for _, w := range m.want {
				m.start(m.ctx, w)
			}
		}
		return nil
	}
	var first error
	for id, s := range m.seats {
		if err := s.dev.SetPrivate(key); err == nil {
			continue
		} else {
			m.Logf("seat %s: the new server key was not applied (%v); reopening the seat with it", id, err)
		}
		// A device that did not take the key is closed and opened again with
		// it: a seat never keeps serving with the old one.
		w := s.Seat
		s.cancel()
		s.dev.Close()
		delete(m.seats, id)
		if m.ctx != nil {
			m.start(m.ctx, w)
		}
		if _, ok := m.seats[id]; !ok && first == nil {
			first = fmt.Errorf("seat %s (%s/%s) is not using the new key", id, w.Tenant, w.App)
		}
	}
	return first
}

// Drop is the end of the server key: every device closes and no seat opens
// until SetPrivate gives a key. sfcd's seat list is kept to reopen them.
func (m *Manager) Drop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keyless = true
	m.Private = [32]byte{}
	var first error
	for id, s := range m.seats {
		s.cancel()
		if err := s.dev.Close(); err != nil {
			m.Logf("seat %s (%s/%s): the device did not close: %v", id, s.Tenant, s.App, err)
			if first == nil {
				first = fmt.Errorf("seat %s (%s/%s) did not close: %w", id, s.Tenant, s.App, err)
			}
		}
		delete(m.seats, id)
		m.Logf("seat %s (%s/%s) is closed: the server key was destroyed", id, s.Tenant, s.App)
	}
	return first
}

func (m *Manager) retry() time.Duration {
	if m.Retry > 0 {
		return m.Retry
	}
	return time.Second
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// Run serves until ctx ends.
func (m *Manager) Run(ctx context.Context) error {
	m.mu.Lock()
	m.seats, m.ctx, m.opening = map[string]*seat{}, ctx, map[string]*openFail{}
	m.mu.Unlock()
	go m.retryOpen(ctx)
	go m.watchLease(ctx)
	go m.watchHandshakes(ctx)
	var after uint64
	for ctx.Err() == nil {
		a, err := m.Client.Seats(ctx, after)
		if err != nil {
			if ctx.Err() == nil {
				m.failed("seats", err)
				sleep(ctx, m.retry())
			}
			continue
		}
		m.ok("seats")
		after = a.Version
		m.apply(ctx, a.Seats)
	}
	m.apply(context.Background(), nil)
	return nil
}

func (m *Manager) apply(ctx context.Context, want []vpnd.Seat) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.want = want
	if m.keyless {
		return // no key: no seat; SetPrivate reopens them
	}
	keep := map[string]bool{}
	for _, w := range want {
		keep[w.ID] = true
		if s, ok := m.seats[w.ID]; ok {
			s.mu.Lock()
			was := s.Anchor
			s.Seat = w // the anchor may have moved
			s.mu.Unlock()
			m.anchorMoved(s, was, w.Anchor)
			continue
		}
		m.start(ctx, w)
	}
	for id := range m.opening {
		if !keep[id] {
			delete(m.opening, id) // sfcd dropped it: nothing to retry
		}
	}
	for id, s := range m.seats {
		if !keep[id] {
			s.cancel()
			s.dev.Close()
			delete(m.seats, id)
			m.Logf("seat %s (%s/%s) is no longer served: sfcd dropped it", id, s.Tenant, s.App)
		}
	}
}

// anchorMoved says once, when it changes, who injects the seat's traffic now.
// A seat with no anchor refuses new clients without a line for each of them:
// this is the one line (and the one when an anchor is back).
func (m *Manager) anchorMoved(s *seat, was, now string) {
	switch {
	case was == now:
	case now == "":
		m.noAnchorLine(s)
	case was == "":
		m.Logf("seat %s (%s/%s): the anchor is %s again", s.ID, s.Tenant, s.App, now)
	default:
		m.Logf("seat %s (%s/%s): the anchor moved from %s to %s", s.ID, s.Tenant, s.App, was, now)
	}
}

func (m *Manager) noAnchorLine(s *seat) {
	m.Logf("seat %s (%s/%s): %s: every anchor candidate is down, so new clients are refused until one is back", s.ID, s.Tenant, s.App, vpnd.ReasonNoAnchor)
}

func (m *Manager) start(ctx context.Context, w vpnd.Seat) {
	s := &seat{Seat: w, cache: &vpnd.AllowCache{Now: m.Now}, keys: map[string]bool{}, peers: map[string]string{}, since: map[string]time.Time{}, live: map[string]bool{}, shake: map[string]time.Time{}, user: map[string]string{}, pending: map[string]bool{}}
	s.ctx, s.cancel = context.WithCancel(ctx)
	dev, err := m.Open(w.Port, m.Private, func(key, endpoint string) { m.unknown(s, key, endpoint) })
	if err != nil {
		s.cancel()
		m.openFailed(w, err)
		return
	}
	s.dev = dev
	m.seats[w.ID] = s
	if f := m.opening[w.ID]; f != nil {
		delete(m.opening, w.ID)
		m.Logf("seat %s (%s/%s) is served on udp %d: the device opened after %d failed tries", w.ID, w.Tenant, w.App, w.Port, f.tries)
	} else {
		m.Logf("seat %s (%s/%s) is served on udp %d", w.ID, w.Tenant, w.App, w.Port)
	}
	if w.Anchor == "" {
		m.noAnchorLine(s)
	}
	go m.keysLoop(s.ctx, s)
}

// openFailed records a failed open and says so once: on the first failure,
// and again only when the reason changes. The retry itself is silent.
func (m *Manager) openFailed(w vpnd.Seat, err error) {
	f := m.opening[w.ID]
	if f == nil {
		f = &openFail{wait: m.retry()}
		m.opening[w.ID] = f
		m.Logf("seat %s (%s/%s): the device did not open: %v; trying again with a growing wait (up to %s)", w.ID, w.Tenant, w.App, err, MaxOpenRetry)
	} else {
		f.wait = min(f.wait*2, MaxOpenRetry)
		if f.why != err.Error() {
			m.Logf("seat %s (%s/%s): the device still does not open, now because: %v", w.ID, w.Tenant, w.App, err)
		}
	}
	f.tries++
	f.why = err.Error()
	f.next = m.Now().Add(f.wait)
}

// retryOpen opens again the seats sfcd named whose device failed to open (a
// port that was busy for a moment, say). Without it such a seat stayed closed
// until sfcd's seat list changed for some other reason.
func (m *Manager) retryOpen(ctx context.Context) {
	for ctx.Err() == nil {
		sleep(ctx, m.retry())
		m.mu.Lock()
		if !m.keyless && ctx.Err() == nil {
			for _, w := range m.want {
				f := m.opening[w.ID]
				if _, open := m.seats[w.ID]; open || f == nil || m.Now().Before(f.next) {
					continue
				}
				m.start(m.ctx, w)
			}
		}
		m.mu.Unlock()
	}
}

// keysLoop follows the allowed key set of the seat's app. An answer is the
// proof sfcd is there (it beats the lease); a key that left the set loses its
// peer and current session at once.
func (m *Manager) keysLoop(ctx context.Context, s *seat) {
	var after uint64
	for ctx.Err() == nil {
		a, err := m.Client.Keys(ctx, s.Tenant, s.App, after)
		if err != nil {
			if ctx.Err() == nil {
				m.failed("keys "+s.Tenant+"/"+s.App, err)
				sleep(ctx, m.retry())
			}
			continue
		}
		m.ok("keys " + s.Tenant + "/" + s.App)
		m.Guard.Beat()
		after = a.Version
		s.cache.Version(a.Version)
		s.mu.Lock()
		s.keys = map[string]bool{}
		for _, k := range a.Keys {
			s.keys[k] = true
		}
		var have []string
		for k := range s.peers {
			have = append(have, k)
		}
		s.mu.Unlock()
		for _, k := range vpnd.Dropped(have, a.Keys) {
			m.drop(ctx, s, k, "the key is no longer allowed")
		}
	}
}

func (m *Manager) drop(ctx context.Context, s *seat, key, why string) {
	s.mu.Lock()
	addr, ok := s.peers[key]
	was := s.live[key]
	delete(s.peers, key)
	delete(s.since, key)
	delete(s.live, key)
	delete(s.shake, key)
	delete(s.user, key)
	s.mu.Unlock()
	if !ok {
		return
	}
	if err := s.dev.RemovePeer(key); err != nil {
		m.Logf("seat %s: removing a peer failed: %v", s.ID, err)
	}
	if !was {
		return // never proved its key, never held the address: nothing to give back
	}
	m.Logf("seat %s (%s/%s): a peer left (%s)", s.ID, s.Tenant, s.App, why)
	rc, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := m.Client.Occupy(rc, s.Tenant, s.App, key, addr, false, time.Time{}); err != nil {
		m.Logf("seat %s: reporting the release of %s failed: %v", s.ID, addr, err)
	}
}

// unknown is the hook of a seat's device. It returns at once; the question
// to sfcd runs on its own, and the client's next initiation finds its peer.
func (m *Manager) unknown(s *seat, key, endpoint string) {
	s.mu.Lock()
	if s.pending[key] || len(s.pending) >= 64 {
		s.mu.Unlock()
		return
	}
	s.pending[key] = true
	s.mu.Unlock()
	go func() {
		defer func() { s.mu.Lock(); delete(s.pending, key); s.mu.Unlock() }()
		m.admit(s.ctx, s, key, endpoint)
	}()
}

func (m *Manager) admit(ctx context.Context, s *seat, key, endpoint string) {
	if !m.Guard.Open() {
		return // the lease already logged why
	}
	s.mu.Lock()
	anchor := s.Anchor
	s.mu.Unlock()
	if anchor == "" {
		return // said once when the anchor went (anchorMoved), not for every attempt
	}
	id := s.Tenant + "/" + s.App + "/" + key
	a, ok := s.cache.Get(id)
	if !ok {
		qc, cancel := context.WithTimeout(ctx, 5*time.Second)
		var err error
		a, err = m.Client.Allowed(qc, s.Tenant, s.App, key, endpoint)
		cancel()
		if err != nil {
			m.Logf("seat %s (%s/%s): a client was refused: sfcd did not answer (%v)", s.ID, s.Tenant, s.App, err)
			return
		}
		s.cache.Put(id, a)
		if !a.Allowed {
			m.Logf("seat %s (%s/%s): a client was refused: %s", s.ID, s.Tenant, s.App, a.Reason)
		}
	}
	if !a.Allowed {
		return
	}
	addr, err := netip.ParseAddr(a.Address)
	if err != nil {
		m.Logf("seat %s (%s/%s): a client was refused: sfcd gave no usable address (%q)", s.ID, s.Tenant, s.App, a.Address)
		return
	}
	if err = s.dev.AddPeer(key, addr); err != nil {
		m.Logf("seat %s: adding a peer failed: %v", s.ID, err)
		return
	}
	s.mu.Lock()
	s.peers[key] = a.Address
	s.since[key] = m.Now()
	s.user[key] = a.User
	s.mu.Unlock()
	// A pending peer: watchHandshakes confirms it (and only then reports it).
}

// confirm reports a peer whose handshake has been seen: now the sender is
// proven to own the key, so its address is taken and said so.
func (m *Manager) confirm(s *seat, key string, at time.Time) {
	s.mu.Lock()
	addr, user := s.peers[key], s.user[key]
	if s.live[key] || addr == "" {
		s.mu.Unlock()
		return
	}
	s.live[key] = true
	s.shake[key] = at
	s.mu.Unlock()
	m.Logf("seat %s (%s/%s): %s joined at %s", s.ID, s.Tenant, s.App, user, addr)
	rc, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := m.Client.Occupy(rc, s.Tenant, s.App, key, addr, true, at); err != nil {
		m.Logf("seat %s: reporting the use of %s failed: %v", s.ID, addr, err)
	}
}

// normalRekey says whether a handshake at after one at prev is the rekey of a
// session in use: not sooner than RekeyAfter and before the session expired.
func normalRekey(prev, at time.Time) bool {
	gap := at.Sub(prev)
	return gap >= RekeyAfter && gap < HandshakeLimit
}

// rehandshake reports a live peer's new handshake when it is not a normal
// rekey: the entrance announces users by the time their handshake was seen, and
// a user that moved to another entrance and back must outrank the stale stamp
// this one still holds. A steady user sends nothing.
func (m *Manager) rehandshake(s *seat, key string, at time.Time) {
	s.mu.Lock()
	prev, addr := s.shake[key], s.peers[key]
	if !at.After(prev) || addr == "" {
		s.mu.Unlock()
		return
	}
	s.shake[key] = at
	s.mu.Unlock()
	if normalRekey(prev, at) {
		return
	}
	rc, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if err := m.Client.Occupy(rc, s.Tenant, s.App, key, addr, true, at); err != nil {
		m.Logf("seat %s: reporting a new handshake of %s failed: %v", s.ID, addr, err)
	}
}

// watchLease drops every peer while the lease is closed: without Keys
// answers a revoked key could not be learned of.
func (m *Manager) watchLease(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if m.Guard.Open() {
			continue
		}
		m.mu.Lock()
		list := make([]*seat, 0, len(m.seats))
		for _, s := range m.seats {
			list = append(list, s)
		}
		m.mu.Unlock()
		for _, s := range list {
			s.mu.Lock()
			var keys []string
			for k := range s.peers {
				keys = append(keys, k)
			}
			s.mu.Unlock()
			for _, k := range keys {
				m.drop(ctx, s, k, "the lease is closed")
			}
		}
	}
}

// watchHandshakes confirms the pending peers whose handshake appeared,
// removes the ones that stayed silent for PendingLimit, and gives back the
// address of a confirmed peer that stopped handshaking.
func (m *Manager) watchHandshakes(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		m.mu.Lock()
		list := make([]*seat, 0, len(m.seats))
		for _, s := range m.seats {
			list = append(list, s)
		}
		m.mu.Unlock()
		for _, s := range list {
			s.mu.Lock()
			n := len(s.peers)
			s.mu.Unlock()
			if n == 0 {
				continue
			}
			hs, err := s.dev.Peers()
			if err != nil {
				continue
			}
			for k, at := range hs {
				s.mu.Lock()
				_, mine := s.peers[k]
				joined, live := s.since[k], s.live[k]
				s.mu.Unlock()
				if !mine {
					continue
				}
				switch {
				case !live && !at.IsZero():
					m.confirm(s, k, at)
				case !live && m.Now().Sub(joined) > PendingLimit:
					m.drop(ctx, s, k, "no handshake proved the key")
				case live && !at.IsZero() && m.Now().Sub(at) > HandshakeLimit:
					m.drop(ctx, s, k, "no handshake for 3 minutes")
				case live && !at.IsZero():
					m.rehandshake(s, k, at)
				}
			}
		}
	}
}
