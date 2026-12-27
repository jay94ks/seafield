// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

const cookieName = "sfc_web_session"

// webSession is one browser login. It owns one sfc.Conn (session key,
// transport, userauth client). The Conn redials after sfcd closes an idle
// connection and serializes exchanges per connection itself, so calls of
// one login run concurrently (R03).
type webSession struct {
	hash     string
	method   string
	user     sessionUser
	issuedAt time.Time

	// conn and expiresAt are replaced together when the login is extended
	// (a new sfcd session from the same credential); cmu guards them on a
	// browser login.
	cmu       sync.Mutex
	expiresAt time.Time
	conn      sfc.Conn
	// renewed: the connections replaced by an extend. Each stays open
	// until its own sfcd session ends (streams opened on it keep running
	// that long), then sweep closes it (cmu).
	renewed []renewedConn

	seen atomic.Int64 // unix nanos of the last browser request (idle limit)

	// Open container streams (logs, top/stats, exec). They do not use conn
	// after opening, so end() must stop them itself: a logout or expiry
	// ends every stream of the login.
	smu     sync.Mutex
	streams map[heldStream]struct{} // guarded by smu
	ended   bool                    // guarded by smu
}

// hold registers an open stream with the session. release unregisters it.
// If the session has already ended, the stream is stopped at once and hold
// returns false.
func (ws *webSession) hold(st heldStream) (release func(), ok bool) {
	ws.smu.Lock()
	if ws.ended {
		ws.smu.Unlock()
		stopStream(st)
		return func() {}, false
	}
	if ws.streams == nil {
		ws.streams = make(map[heldStream]struct{})
	}
	ws.streams[st] = struct{}{}
	ws.smu.Unlock()
	return func() {
		ws.smu.Lock()
		delete(ws.streams, st)
		ws.smu.Unlock()
	}, true
}

// over reports whether the login has ended.
func (ws *webSession) over() bool {
	ws.smu.Lock()
	defer ws.smu.Unlock()
	return ws.ended
}

type renewedConn struct {
	conn  sfc.Conn
	until time.Time
}

// stopStreams stops every open stream and refuses new ones.
func (ws *webSession) stopStreams() {
	ws.smu.Lock()
	ws.ended = true
	all := ws.streams
	ws.streams = nil
	ws.smu.Unlock()
	for st := range all {
		stopStream(st)
	}
}

// stopStream ends a stream's I/O (Cancel is not a kill) and closes it.
// heldStream: an open stream of the session (a container stream, a
// server shell). Cancel, when it has one, ends the I/O before Close.
type heldStream interface{ Close() error }

func stopStream(st heldStream) {
	if c, ok := st.(interface{ Cancel(context.Context) error }); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.Cancel(ctx)
		cancel()
	}
	_ = st.Close()
}

// pendingLogin is a challenge issued on a fresh connection, waiting for the
// browser's secret or signature. Login must finish on the same connection.
type pendingLogin struct {
	id       string
	method   string // password, token, key
	username string
	ticket   sfc.Ticket
	proof    sfc.KeyProof // key login only: unsigned proof the browser signs
	// approve: a key login that sfcd accepted, waiting for the browser's
	// signature of approval (R02). session is the issued, unapproved session.
	approve  bool
	session  sfc.Session
	approval sfc.SessionApproval
	conn     sfc.Conn
	deadline time.Time
	// invite: an opened invitation's token session (invites.go): the
	// account and the revision its new key's proof binds.
	user            string
	accountRevision uint64
	// extend: the hash of the cookie login this challenge extends.
	extend string
	// recovery: the recovery question asked on conn (recovery.go).
	recovery *sfc.RecoveryTicket
	// card: the first recovery card sealed for an opened invitation's
	// account, put on with its key at finish (the catalog line only).
	card *sfc.Credential
}

// sessions tracks pending logins and live sessions in memory. Only hashes and
// display data go to the store.
type sessions struct {
	store   *store.Store
	now     func() time.Time
	ttl     time.Duration // pending login lifetime
	mu      sync.Mutex
	pending map[string]*pendingLogin
	live    map[string]*webSession // by cookie hash
	// limits returns the web settings' login cap and idle limit (0: off).
	limits func() (maxAge, idle time.Duration)
	// perUser returns the web settings' cap on one user's live logins
	// (0: none).
	perUser func() int
}

func newSessions(st *store.Store, now func() time.Time, ttl time.Duration) *sessions {
	return &sessions{store: st, now: now, ttl: ttl, pending: map[string]*pendingLogin{}, live: map[string]*webSession{}}
}

// liveAdmins: the system administrators with a live login (who to tell
// when sfcd cannot be asked and no list was learned yet).
func (m *sessions) liveAdmins() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, ws := range m.live {
		if ws.user.SystemAdmin && !slices.Contains(out, ws.user.ID) {
			out = append(out, ws.user.ID)
		}
	}
	slices.Sort(out)
	return out
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashID(id string) string {
	h := sha256.Sum256([]byte("sfc-web-session-1\x00" + id))
	return hex.EncodeToString(h[:])
}

func (s *sessions) addPending(p *pendingLogin) {
	p.id = randomID(24)
	deadline := s.now().Add(s.ttl)
	if p.ticket.Deadline > 0 {
		if td := time.Unix(p.ticket.Deadline, 0); td.Before(deadline) {
			deadline = td
		}
	}
	p.deadline = deadline
	s.mu.Lock()
	s.pending[p.id] = p
	s.mu.Unlock()
}

// addPendingFor is addPending with its own lifetime (an opened invitation).
func (s *sessions) addPendingFor(p *pendingLogin, ttl time.Duration) {
	p.id = randomID(24)
	p.deadline = s.now().Add(ttl)
	s.mu.Lock()
	s.pending[p.id] = p
	s.mu.Unlock()
}

// takePending removes and returns a pending login. A ticket is single use:
// a failed attempt closes the connection and the browser starts over.
func (s *sessions) takePending(id string) *pendingLogin {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[id]
	if p == nil {
		return nil
	}
	delete(s.pending, id)
	if !s.now().Before(p.deadline) {
		p.conn.Close()
		return nil
	}
	return p
}

// start turns a successful login into a web session and returns the cookie
// value.
func (s *sessions) start(p *pendingLogin, u sessionUser, expiresAt time.Time) (string, *webSession, error) {
	id := randomID(32)
	if s.limits != nil {
		if maxAge, _ := s.limits(); maxAge > 0 {
			if c := s.now().Add(maxAge); c.Before(expiresAt) {
				expiresAt = c
			}
		}
	}
	now := s.now()
	ws := &webSession{hash: hashID(id), method: p.method, user: u, expiresAt: expiresAt, issuedAt: now, conn: p.conn}
	row := &store.SessionRow{Hash: ws.hash, User: u.ID, Username: u.Username, Method: p.method, IssuedAt: now, ExpiresAt: expiresAt, LastActive: now}
	if err := s.store.PutSession(row); err != nil {
		return "", nil, err
	}
	ws.seen.Store(now.UnixNano())
	s.mu.Lock()
	s.live[ws.hash] = ws
	s.mu.Unlock()
	if s.perUser != nil {
		if n := s.perUser(); n > 0 {
			s.capUser(u.ID, n)
		}
	}
	return id, ws, nil
}

// capUser ends a user's oldest live logins beyond n.
func (s *sessions) capUser(user string, n int) {
	s.mu.Lock()
	var mine []*webSession
	for _, ws := range s.live {
		if ws.user.ID == user {
			mine = append(mine, ws)
		}
	}
	s.mu.Unlock()
	if len(mine) <= n {
		return
	}
	sort.Slice(mine, func(i, j int) bool { return mine[i].issuedAt.After(mine[j].issuedAt) })
	for _, ws := range mine[n:] {
		s.end(ws, "session-limit")
	}
}

// capAll applies capUser to every user (after the cap is lowered).
func (s *sessions) capAll(n int) {
	s.mu.Lock()
	users := map[string]bool{}
	for _, ws := range s.live {
		users[ws.user.ID] = true
	}
	s.mu.Unlock()
	for u := range users {
		s.capUser(u, n)
	}
}

// lookup returns the live session of a cookie value, or nil when it is
// missing or expired. touch records browser activity for the idle limit.
func (s *sessions) lookup(cookie string, touch bool) *webSession {
	if cookie == "" {
		return nil
	}
	h := hashID(cookie)
	s.mu.Lock()
	ws := s.live[h]
	s.mu.Unlock()
	if ws == nil {
		return nil
	}
	now := s.now()
	if !now.Before(ws.expiry()) {
		s.end(ws, "expired")
		return nil
	}
	if s.idleOut(ws, now) {
		s.end(ws, "idle")
		return nil
	}
	if touch {
		ws.seen.Store(now.UnixNano())
	}
	return ws
}

func (s *sessions) idleOut(ws *webSession, now time.Time) bool {
	if s.limits == nil {
		return false
	}
	_, idle := s.limits()
	return idle > 0 && now.Sub(time.Unix(0, ws.seen.Load())) >= idle
}

// end closes a session's connection, stops its open streams and marks its
// row ended.
func (s *sessions) end(ws *webSession, reason string) {
	s.mu.Lock()
	_, ok := s.live[ws.hash]
	delete(s.live, ws.hash)
	s.mu.Unlock()
	if !ok {
		return
	}
	ws.cmu.Lock()
	conns := []sfc.Conn{ws.conn}
	for _, r := range ws.renewed {
		conns = append(conns, r.conn)
	}
	ws.renewed = nil
	ws.cmu.Unlock()
	for _, c := range conns {
		c.Close()
	}
	ws.stopStreams()
	_ = s.store.EndSession(ws.hash, reason, s.now())
}

// sweep expires pending logins and sessions.
func (s *sessions) sweep() {
	now := s.now()
	var deadPending []*pendingLogin
	var deadLive []*webSession
	s.mu.Lock()
	for id, p := range s.pending {
		if !now.Before(p.deadline) {
			delete(s.pending, id)
			deadPending = append(deadPending, p)
		}
	}
	var idleLive, live []*webSession
	for _, ws := range s.live {
		live = append(live, ws)
		if !now.Before(ws.expiry()) {
			deadLive = append(deadLive, ws)
		} else if s.idleOut(ws, now) {
			idleLive = append(idleLive, ws)
		}
	}
	s.mu.Unlock()
	for _, p := range deadPending {
		p.conn.Close()
	}
	for _, ws := range deadLive {
		s.end(ws, "expired")
	}
	for _, ws := range idleLive {
		s.end(ws, "idle")
	}
	for _, ws := range live {
		ws.closeRenewed(now)
	}
}

// extend moves a login onto a new sfcd session of the same user (conn,
// which the login challenge just finished): calls from now on use it, and
// the login ends at its expiry, capped by the login cap from the first
// login. The old connection stays open until its own session ends.
//
// A new session that would not outlive the current one gains nothing:
// conn is closed and the login stays as it is.
func (s *sessions) extend(ws *webSession, conn sfc.Conn, expiresAt time.Time) (time.Time, error) {
	if cur := ws.expiry(); !expiresAt.After(cur) {
		conn.Close()
		return cur, nil
	}
	if s.limits != nil {
		if maxAge, _ := s.limits(); maxAge > 0 {
			if c := ws.issuedAt.Add(maxAge); c.Before(expiresAt) {
				expiresAt = c
			}
		}
	}
	ws.cmu.Lock()
	old, oldUntil := ws.conn, ws.expiresAt
	if expiresAt.Before(oldUntil) {
		expiresAt = oldUntil
	}
	ws.conn, ws.expiresAt = conn, expiresAt
	ws.renewed = append(ws.renewed, renewedConn{conn: old, until: oldUntil})
	ws.cmu.Unlock()
	return expiresAt, s.store.ExtendSession(ws.hash, expiresAt)
}

// closeRenewed closes the replaced connections whose session has ended.
func (ws *webSession) closeRenewed(now time.Time) {
	ws.cmu.Lock()
	var done []sfc.Conn
	keep := ws.renewed[:0]
	for _, r := range ws.renewed {
		if now.Before(r.until) {
			keep = append(keep, r)
		} else {
			done = append(done, r.conn)
		}
	}
	ws.renewed = keep
	ws.cmu.Unlock()
	for _, c := range done {
		c.Close()
	}
}

// closeAll ends every session (shutdown).
func (s *sessions) closeAll() {
	s.mu.Lock()
	var all []*webSession
	for _, ws := range s.live {
		all = append(all, ws)
	}
	for id, p := range s.pending {
		delete(s.pending, id)
		p.conn.Close()
	}
	s.mu.Unlock()
	for _, ws := range all {
		s.end(ws, "shutdown")
	}
}

// do runs fn with the session's connection (the newest after an extend).
func (ws *webSession) do(ctx context.Context, fn func(context.Context, sfc.Conn) error) error {
	ws.cmu.Lock()
	c := ws.conn
	ws.cmu.Unlock()
	return fn(ctx, c)
}

// expiry is when the login's current sfcd session (and so the login) ends.
func (ws *webSession) expiry() time.Time {
	ws.cmu.Lock()
	defer ws.cmu.Unlock()
	return ws.expiresAt
}

// sessionUser is the logged-in account as reported by whoami at login.
type sessionUser struct {
	ID          string
	Username    string
	SystemAdmin bool
}
