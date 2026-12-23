// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/curve25519"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"

	"github.com/jay94ks/seafield/internal/vpnd"
)

// sfcd is a fake of the sfcd side: one seat, one app, one allowed key.
type sfcd struct {
	mu      sync.Mutex
	keys    vpnd.KeysAnswer
	silent  bool
	changed chan struct{}
	asked   int
	occ     []string
	port    uint16
	anchor  string
	// seatsVer moves with a change of the anchor, as sfcd's answer version does.
	seatsVer uint64
	seatsCh  chan struct{}
}

// setAnchor is sfcd's live anchor changing: a new Seats answer.
func (f *sfcd) setAnchor(a string) {
	f.mu.Lock()
	f.anchor = a
	f.seatsVer++
	if f.seatsCh != nil {
		close(f.seatsCh)
	}
	f.seatsCh = make(chan struct{})
	f.mu.Unlock()
}

func (f *sfcd) bump() { close(f.changed); f.changed = make(chan struct{}) }

func (f *sfcd) Seats(ctx context.Context, after uint64) (vpnd.SeatsAnswer, error) {
	for {
		f.mu.Lock()
		if f.seatsCh == nil {
			f.seatsCh = make(chan struct{})
		}
		ch := f.seatsCh
		a := vpnd.SeatsAnswer{Version: f.seatsVer + 1, Seats: []vpnd.Seat{{ID: "udp/1", Tenant: "lab", App: "vpn", Port: f.port, Anchor: f.anchor}}}
		f.mu.Unlock()
		if after != a.Version {
			return a, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return a, ctx.Err()
		}
	}
}

func (f *sfcd) Keys(ctx context.Context, tenant, app string, after uint64) (vpnd.KeysAnswer, error) {
	for {
		f.mu.Lock()
		a, ch, silent := f.keys, f.changed, f.silent
		f.mu.Unlock()
		if !silent && a.Version != after {
			return a, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return a, ctx.Err()
		}
	}
}

func (f *sfcd) Allowed(ctx context.Context, tenant, app, key, source string) (vpnd.AllowedAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	for _, k := range f.keys.Keys {
		if k == key {
			return vpnd.AllowedAnswer{Allowed: true, User: "ann", Address: "10.9.0.2", KeysVersion: f.keys.Version}, nil
		}
	}
	return vpnd.AllowedAnswer{Reason: vpnd.ReasonKeyUnknown, KeysVersion: f.keys.Version}, nil
}

func (f *sfcd) Occupy(ctx context.Context, tenant, app, key, address string, up bool, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.occ = append(f.occ, fmt.Sprintf("%s up=%v", address, up))
	return nil
}

func (f *sfcd) occupied() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.occ...)
}

func newKey(t *testing.T) (priv [32]byte, pubB64 string) {
	t.Helper()
	rand.Read(priv[:])
	pub, err := curve25519.X25519(priv[:], curve25519.Basepoint)
	if err != nil {
		t.Fatal(err)
	}
	return priv, base64.StdEncoding.EncodeToString(pub)
}

func freeUDP(t *testing.T) uint16 {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return uint16(c.LocalAddr().(*net.UDPAddr).Port)
}

type rig struct {
	f      *sfcd
	m      *Manager
	dev    chan Device
	client *tuntest.ChannelTUN
	cdev   *device.Device
	logs   *logSink
	claim  chan func(key, endpoint string)
	opened atomic.Int32 // devices opened: a moved anchor opens none
}

type logSink struct {
	mu sync.Mutex
	l  []string
}

func (s *logSink) add(f string, a ...any) {
	s.mu.Lock()
	s.l = append(s.l, fmt.Sprintf(f, a...))
	s.mu.Unlock()
}
func (s *logSink) has(sub string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.l {
		if len(sub) > 0 && contains(l, sub) {
			return true
		}
	}
	return false
}
func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}

// start runs the manager against the fake sfcd and a real wireguard-go
// client that knows the operating public key.
func start(t *testing.T, lease time.Duration, anchor string) (*rig, string) {
	t.Helper()
	port := freeUDP(t)
	clientPriv, clientPub := newKey(t)
	opPriv, opPub := newKey(t)
	f := &sfcd{port: port, anchor: anchor, changed: make(chan struct{}), keys: vpnd.KeysAnswer{Version: 1, Keys: []string{clientPub}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l, err := net.Listen("unix", t.TempDir()+"/v.sock")
	if err != nil {
		t.Fatal(err)
	}
	go vpnd.Serve(ctx, l, f)
	logs := &logSink{}
	r := &rig{f: f, logs: logs, dev: make(chan Device, 1), claim: make(chan func(string, string), 1)}
	serverTUN := tuntest.NewChannelTUN()
	drain(ctx, serverTUN)
	open := OpenWG(serverTUN.TUN(), conn.NewDefaultBind(), "test")
	r.m = &Manager{
		Client: vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", l.Addr().String())
		}},
		Open: func(p uint16, k [32]byte, on func(string, string)) (Device, error) {
			d, err := open(p, k, on)
			if err == nil {
				r.opened.Add(1)
				r.dev <- d
				r.claim <- on
			}
			return d, err
		},
		Private: opPriv,
		Guard:   vpnd.NewGuard(lease, time.Now, logs.add),
		Logf:    logs.add,
		Now:     time.Now,
		Retry:   100 * time.Millisecond,
	}
	go r.m.Run(ctx)

	r.client = tuntest.NewChannelTUN()
	drain(ctx, r.client)
	r.cdev = device.NewDevice(r.client.TUN(), conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "client: "))
	t.Cleanup(r.cdev.Close)
	pubRaw, _ := base64.StdEncoding.DecodeString(opPub)
	cfg := fmt.Sprintf("private_key=%s\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=0.0.0.0/0\n",
		hex.EncodeToString(clientPriv[:]), hex.EncodeToString(pubRaw), port)
	if err = r.cdev.IpcSet(cfg); err != nil {
		t.Fatal(err)
	}
	if err = r.cdev.Up(); err != nil {
		t.Fatal(err)
	}
	return r, clientPub
}

// drain reads what the device writes to its TUN, as the kernel would; an
// unread channel TUN blocks the device's receive routine.
func drain(ctx context.Context, c *tuntest.ChannelTUN) {
	go func() {
		for {
			select {
			case <-c.Inbound:
			case <-ctx.Done():
				return
			}
		}
	}()
}

// kick makes the client send a packet, which starts its handshake.
func (r *rig) kick() {
	p := make([]byte, 20)
	p[0] = 0x45
	p[3] = 20
	p[8] = 64
	copy(p[12:16], netip.MustParseAddr("10.9.0.2").AsSlice())
	copy(p[16:20], netip.MustParseAddr("10.9.0.1").AsSlice())
	r.client.Outbound <- p
}

func waitFor(t *testing.T, what string, within time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(within)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

func (r *rig) peers(t *testing.T) map[string]time.Time {
	t.Helper()
	d := <-r.dev
	r.dev <- d
	p, err := d.Peers()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A real handshake from an unknown key reaches sfcd, is admitted, is
// reported, and the peer goes away when the key leaves the allowed set.
func TestUnknownKeyIsAskedAdmittedAndRevoked(t *testing.T) {
	r, key := start(t, time.Minute, "node-a")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	// The first initiation is dropped (the hook only notes the key); the
	// client retries and finds its peer.
	r.kick()
	waitFor(t, "the peer to be admitted and handshake", 25*time.Second, func() bool {
		hs, ok := r.peers(t)[key]
		if !ok {
			r.kick()
		}
		return ok && !hs.IsZero()
	})
	waitFor(t, "the use to be reported after the handshake", 10*time.Second, func() bool { return len(r.f.occupied()) == 1 })
	if got := r.f.occupied(); len(got) != 1 || got[0] != "10.9.0.2 up=true" {
		t.Fatalf("occupy = %v", got)
	}
	// Revoke: the key leaves the set; the peer and its session go at once.
	r.f.mu.Lock()
	r.f.keys = vpnd.KeysAnswer{Version: 2}
	r.f.bump()
	r.f.mu.Unlock()
	waitFor(t, "the revoked peer to be removed", 5*time.Second, func() bool { _, ok := r.peers(t)[key]; return !ok })
	waitFor(t, "the release to be reported", 5*time.Second, func() bool { return len(r.f.occupied()) == 2 })
	if got := r.f.occupied(); got[1] != "10.9.0.2 up=false" {
		t.Fatalf("occupy = %v", got)
	}
}

// The key is public, so a claim of it proves nothing: a peer that never
// handshakes is removed quietly, its address is never taken and no "joined"
// is logged.
func TestClaimedKeyWithoutAHandshakeNeverHoldsTheAddress(t *testing.T) {
	r, key := start(t, time.Minute, "node-a")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	on := <-r.claim
	on(key, "203.0.113.9:4000") // someone names the user's key; no client sends a handshake
	waitFor(t, "the claim to be admitted as pending", 5*time.Second, func() bool { _, ok := r.peers(t)[key]; return ok })
	if len(r.f.occupied()) != 0 || r.logs.has("joined") {
		t.Fatal("a claim without a handshake took the address")
	}
	waitFor(t, "the silent pending peer to be removed", PendingLimit+10*time.Second, func() bool { _, ok := r.peers(t)[key]; return !ok })
	if len(r.f.occupied()) != 0 || r.logs.has("joined") || r.logs.has("left") {
		t.Fatalf("a never-proven peer left a trace: %v", r.f.occupied())
	}
}

// Without an anchor nobody is admitted, and the reason is logged.
func TestNoAnchorAdmitsNobody(t *testing.T) {
	r, key := start(t, time.Minute, "")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	r.kick()
	waitFor(t, "the refusal to be logged", 10*time.Second, func() bool { return r.logs.has(vpnd.ReasonNoAnchor) })
	if _, ok := r.peers(t)[key]; ok {
		t.Fatal("a client entered an app that has no anchor")
	}
}

// When sfcd stops answering Keys the lease runs out: the peer is dropped
// and the closed state is logged once.
func TestSilentSfcdDropsPeersWhenTheLeaseRunsOut(t *testing.T) {
	r, key := start(t, 3*time.Second, "node-a")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	r.kick()
	waitFor(t, "the peer to be admitted", 25*time.Second, func() bool {
		_, ok := r.peers(t)[key]
		if !ok {
			r.kick()
		}
		return ok
	})
	r.f.mu.Lock()
	r.f.silent = true
	r.f.bump()
	r.f.mu.Unlock()
	// The running Keys wait is answered once more by the bump? No: silent
	// makes every wait hang, so no answer beats the lease any more.
	waitFor(t, "the peer to be dropped by the closed lease", 15*time.Second, func() bool { _, ok := r.peers(t)[key]; return !ok })
	if !r.logs.has("lease expired") {
		t.Fatal("the closed lease is logged")
	}
}

func (f *sfcd) Command(ctx context.Context, after uint64) (vpnd.CommandAnswer, error) {
	<-ctx.Done()
	return vpnd.CommandAnswer{}, ctx.Err()
}
func (f *sfcd) Report(context.Context, vpnd.Request) error { return nil }

func (s *logSink) count(sub string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.l {
		if contains(l, sub) {
			n++
		}
	}
	return n
}

// The anchor is live: when it dies the next candidate takes over in the seat's
// next answer without the device or its peers being touched, a seat with no
// anchor says so with one line however many clients try, and one line says the
// anchor is back.
func TestAnchorMovesToTheNextCandidateWithoutARestart(t *testing.T) {
	r, key := start(t, time.Minute, "node-a")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	r.kick()
	waitFor(t, "the peer to handshake", 25*time.Second, func() bool {
		hs, ok := r.peers(t)[key]
		if !ok {
			r.kick()
		}
		return ok && !hs.IsZero()
	})

	// node-a dies, node-b is next: one line, same device, same peer.
	r.f.setAnchor("node-b")
	waitFor(t, "the move to be said", 5*time.Second, func() bool { return r.logs.has("moved from node-a to node-b") })
	if r.opened.Load() != 1 {
		t.Fatalf("the anchor move reopened the device (%d opens)", r.opened.Load())
	}
	if _, ok := r.peers(t)[key]; !ok {
		t.Fatal("the anchor move dropped a peer")
	}

	// every candidate down: one line, however many clients try.
	r.f.setAnchor("")
	waitFor(t, "the missing anchor to be said", 5*time.Second, func() bool { return r.logs.has(vpnd.ReasonNoAnchor) })
	on := <-r.claim
	for i := 0; i < 5; i++ {
		on(base64.StdEncoding.EncodeToString(bytesOf(byte(i+1))), "203.0.113.9:4000")
	}
	time.Sleep(300 * time.Millisecond)
	if n := r.logs.count(vpnd.ReasonNoAnchor); n != 1 {
		t.Fatalf("%d lines for a seat with no anchor, want one", n)
	}

	// a candidate is back: one line, and the same device still serves.
	r.f.setAnchor("node-b")
	waitFor(t, "the return to be said", 5*time.Second, func() bool { return r.logs.has("the anchor is node-b again") })
	if r.opened.Load() != 1 || r.logs.count(vpnd.ReasonNoAnchor) != 1 {
		t.Fatalf("opens %d, no-anchor lines %d", r.opened.Load(), r.logs.count(vpnd.ReasonNoAnchor))
	}
}

func bytesOf(b byte) []byte {
	k := make([]byte, 32)
	k[0] = b
	return k
}
func (f *sfcd) Packets(context.Context, uint16, net.Conn) error {
	return errors.New("no packets in this fake")
}

// An sfcd that speaks another contract version refuses every ask with a reason
// naming both versions. sfvd serves no seat from it, says so once, keeps asking
// and keeps running: nothing else of the node is touched.
func TestAnSfcdOfAnotherContractVersionIsRefusedOnceAndSfvdKeepsRunning(t *testing.T) {
	l, err := net.Listen("unix", t.TempDir()+"/v.sock")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			var rq vpnd.Request
			_ = json.NewDecoder(c).Decode(&rq)
			_ = json.NewEncoder(c).Encode(vpnd.Response{Error: "contract version 1 is not supported (this side speaks 2)"})
			c.Close()
		}
	}()
	logs := &logSink{}
	m := &Manager{
		Client: vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", l.Addr().String())
		}},
		Open: func(uint16, [32]byte, func(string, string)) (Device, error) {
			t.Error("a seat was opened for an sfcd of another contract version")
			return nil, errors.New("no")
		},
		Guard: vpnd.NewGuard(time.Minute, time.Now, logs.add),
		Logf:  logs.add,
		Now:   time.Now,
		Retry: 10 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = m.Run(ctx); close(done) }()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sfvd did not stop when asked: it must keep running and stop cleanly")
	}
	logs.mu.Lock()
	defer logs.mu.Unlock()
	n := 0
	for _, line := range logs.l {
		if contains(line, "contract version 1 is not supported") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the refusal was logged %d times, want once: %v", n, logs.l)
	}
}
