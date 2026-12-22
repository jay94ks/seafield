// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
	"github.com/jay94ks/seafield/internal/vpnd/answer"
)

var errCrash = errors.New("crash")

// sfcd is a fake sfcd side: the ServerKey that answers over the contract.
type fakeSfcd struct {
	ring *answer.ServerKey
	// down makes every ask fail (sfcd is not there).
	mu   sync.Mutex
	down bool
	life context.Context
	end  context.CancelFunc
}

// restart is an sfcd restart: calls in flight are cut and the next run knows
// nothing of what sfvd reported or asked for.
func (c *fakeSfcd) restart() {
	c.mu.Lock()
	c.end()
	c.life, c.end = context.WithCancel(context.Background())
	c.ring = &answer.ServerKey{}
	c.mu.Unlock()
}

func (c *fakeSfcd) r() *answer.ServerKey { c.mu.Lock(); defer c.mu.Unlock(); return c.ring }
func (c *fakeSfcd) isDown() bool         { c.mu.Lock(); defer c.mu.Unlock(); return c.down }
func (c *fakeSfcd) setDown(v bool)       { c.mu.Lock(); c.down = v; c.mu.Unlock() }

func (c *fakeSfcd) Command(ctx context.Context, after uint64) (vpnd.CommandAnswer, error) {
	if c.isDown() {
		return vpnd.CommandAnswer{}, errors.New("sfcd is not there")
	}
	c.mu.Lock()
	life := c.life
	c.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-life.Done(); cancel() }()
	a, err := c.r().Command(ctx, after)
	if life.Err() != nil {
		return vpnd.CommandAnswer{}, errors.New("connection closed: sfcd restarted")
	}
	return a, err
}

func (c *fakeSfcd) Report(_ context.Context, r vpnd.Request) error {
	if c.isDown() {
		return errors.New("sfcd is not there")
	}
	return c.r().Report(r)
}

func newSfcd() *fakeSfcd {
	c := &fakeSfcd{ring: &answer.ServerKey{}}
	c.life, c.end = context.WithCancel(context.Background())
	return c
}

type applied struct {
	mu    sync.Mutex
	keys  [][32]byte
	drops int
}

func newKM(t *testing.T, dir string, c KeyClient) (*KeyManager, *applied) {
	t.Helper()
	a := &applied{}
	return &KeyManager{Dir: dir, Client: c, Retry: time.Millisecond, Version: "0.2.0",
		Apply: func(k [32]byte) error { a.mu.Lock(); a.keys = append(a.keys, k); a.mu.Unlock(); return nil },
		Drop:  func() error { a.mu.Lock(); a.drops++; a.mu.Unlock(); return nil }}, a
}

func heldKey(t *testing.T, c *fakeSfcd) (string, bool) {
	t.Helper()
	h, _ := c.r().Held()
	return h.KeyID, h.Has
}

func fileID(t *testing.T, km *KeyManager) (string, bool) {
	t.Helper()
	k, ok, err := km.read()
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		return "", false
	}
	return vpnd.KeyIDOf(publicOf(k)), true
}

func runKM(t *testing.T, km *KeyManager) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { km.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func waitCmd(t *testing.T, c *fakeSfcd, id, state string) answer.Command {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := c.r().Status(id)
		if st.State == state {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("command %s is %+v, want %s", id, st, state)
		}
		time.Sleep(time.Millisecond)
	}
}

// A first start makes the key itself (nothing asked), and sfcd learns the
// public half, the version and the protocols from the report: sfvd serves
// whether sfcd answers or not.
func TestFirstStartMakesTheKeyAndReportsIt(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, _ := newKM(t, dir, c)
	key, has, err := km.Load()
	if err != nil || !has {
		t.Fatal(has, err)
	}
	stop := runKM(t, km)
	defer stop()
	want := vpnd.KeyIDOf(publicOf(key))
	deadline := time.Now().Add(3 * time.Second)
	for {
		if id, ok := heldKey(t, c); ok && id == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sfcd never learned the key")
		}
		time.Sleep(time.Millisecond)
	}
	if h, _ := c.r().Held(); h.SFVD != "0.2.0" || !c.r().Supports("wireguard") {
		t.Fatalf("held %+v", h)
	}
	// A second start finds the same key.
	km2, _ := newKM(t, dir, c)
	if again, ok, err := km2.Load(); err != nil || !ok || again != key {
		t.Fatal("a second start made another key")
	}
}

func TestRunRecreatesOnACommandAndSaysDoneOnlyAfterTheSwap(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, a := newKM(t, dir, c)
	old, _, _ := km.Load()
	stop := runKM(t, km)
	defer stop()
	time.Sleep(20 * time.Millisecond)
	if err := c.r().Request("r1", vpnd.CmdRecreate); err != nil {
		t.Fatal(err)
	}
	st := waitCmd(t, c, "r1", answer.CmdDone)
	cur, _ := fileID(t, km)
	if cur == vpnd.KeyIDOf(publicOf(old)) || st.KeyID != cur {
		t.Fatalf("done with %s, file holds %s, old %s", st.KeyID, cur, vpnd.KeyIDOf(publicOf(old)))
	}
	if id, _ := heldKey(t, c); id != cur {
		t.Fatalf("sfcd holds %s, the file %s", id, cur)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.keys) != 1 || vpnd.KeyIDOf(publicOf(a.keys[0])) != cur {
		t.Fatalf("the devices were told %d keys", len(a.keys))
	}
}

// Destroy removes the key and sfvd serves nothing; a restart does not make a
// new one; create makes one again.
func TestDestroyThenCreate(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, a := newKM(t, dir, c)
	if _, _, err := km.Load(); err != nil {
		t.Fatal(err)
	}
	stop := runKM(t, km)
	time.Sleep(20 * time.Millisecond)
	_ = c.r().Request("d1", vpnd.CmdDestroy)
	waitCmd(t, c, "d1", answer.CmdDone)
	if _, ok := fileID(t, km); ok {
		t.Fatal("the key file is still there")
	}
	if _, has := heldKey(t, c); has {
		t.Fatal("sfcd still holds a key after the destroy was reported")
	}
	a.mu.Lock()
	drops := a.drops
	a.mu.Unlock()
	if drops != 1 {
		t.Fatalf("devices dropped %d times", drops)
	}
	stop()
	km2, _ := newKM(t, dir, c)
	if _, has, err := km2.Load(); err != nil || has {
		t.Fatalf("a restart after a destroy made a key: has=%v err=%v", has, err)
	}
	stop2 := runKM(t, km2)
	defer stop2()
	time.Sleep(20 * time.Millisecond)
	_ = c.r().Request("c1", vpnd.CmdCreate)
	st := waitCmd(t, c, "c1", answer.CmdDone)
	if id, _ := fileID(t, km2); id == "" || id != st.KeyID {
		t.Fatalf("created %q, file %q", st.KeyID, id)
	}
	// Create over a key that exists changes nothing.
	_ = c.r().Request("c2", vpnd.CmdCreate)
	st2 := waitCmd(t, c, "c2", answer.CmdDone)
	if st2.KeyID != st.KeyID {
		t.Fatal("create over an existing key made another")
	}
}

// A command that cannot be done is reported failed with its reason and the
// key is as it was.
func TestAFailedCommandKeepsTheKey(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, _ := newKM(t, dir, c)
	old, _, _ := km.Load()
	stop := runKM(t, km)
	defer stop()
	time.Sleep(20 * time.Millisecond)
	if err := os.Chmod(dir, 0o500); err != nil { // the directory cannot take a new file
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere; the failure cannot be made here")
	}
	_ = c.r().Request("r1", vpnd.CmdRecreate)
	st := waitCmd(t, c, "r1", answer.CmdFailed)
	if st.Reason == "" {
		t.Fatal("a failure without a reason")
	}
	if cur, _ := fileID(t, km); cur != vpnd.KeyIDOf(publicOf(old)) {
		t.Fatal("the key changed although the command failed")
	}
}

// A crash at each step boundary leaves the file as the truth: the next start
// reports the key it holds, and the command that was never reported is handed
// again and ends.
func TestCrashAtEveryStepBoundary(t *testing.T) {
	for _, point := range []string{PointWritten, PointApplied} {
		t.Run(point, func(t *testing.T) {
			c := newSfcd()
			dir := filepath.Join(t.TempDir(), "vpn")
			km, _ := newKM(t, dir, c)
			old, _, _ := km.Load()
			km.Crash = func(p string) error {
				if p == point {
					return errCrash
				}
				return nil
			}
			_ = c.r().Request("r1", vpnd.CmdRecreate)
			if err := km.Do(context.Background(), "r1", vpnd.CmdRecreate); !errors.Is(err, errCrash) {
				t.Fatalf("the crash was not seen: %v", err)
			}
			if c.r().Status("r1").State != answer.CmdOpen {
				t.Fatal("a crashed command was reported")
			}
			// The file already holds the new key (it was made durable first).
			mid, _ := fileID(t, km)
			if mid == vpnd.KeyIDOf(publicOf(old)) {
				t.Fatal("the new key was not durable at the crash")
			}
			// The next start: reports what the file holds, then takes the command again.
			km2, _ := newKM(t, dir, c)
			if _, ok, err := km2.Load(); err != nil || !ok {
				t.Fatal(ok, err)
			}
			stop := runKM(t, km2)
			defer stop()
			st := waitCmd(t, c, "r1", answer.CmdDone)
			if cur, _ := fileID(t, km2); cur != st.KeyID {
				t.Fatalf("done with %s but the file holds %s", st.KeyID, cur)
			}
			if id, _ := heldKey(t, c); id != st.KeyID {
				t.Fatalf("sfcd holds %s, done said %s", id, st.KeyID)
			}
		})
	}
}

// A silent sfcd changes nothing: the key is made and kept, and the report goes
// through when sfcd is back.
func TestSilentSfcdKeepsServingAndReportsLater(t *testing.T) {
	c := newSfcd()
	c.setDown(true)
	dir := filepath.Join(t.TempDir(), "vpn")
	km, _ := newKM(t, dir, c)
	key, has, err := km.Load()
	if err != nil || !has {
		t.Fatal(has, err)
	}
	stop := runKM(t, km)
	defer stop()
	time.Sleep(30 * time.Millisecond)
	if _, ok := heldKey(t, c); ok {
		t.Fatal("sfcd learned a key while it was down")
	}
	c.setDown(false)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if id, ok := heldKey(t, c); ok && id == vpnd.KeyIDOf(publicOf(key)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the key was never reported after sfcd came back")
		}
		time.Sleep(time.Millisecond)
	}
}

// A real wireguard-go pair: after the operating key is swapped the old
// session is cut and a client that knows only the old key cannot return;
// one given the new key does. There is no overlap.
func TestSetPrivateCutsTheOldSessions(t *testing.T) {
	r, key := start(t, time.Minute, "node-a")
	waitFor(t, "the seat to open", 5*time.Second, func() bool { return len(r.dev) == 1 })
	r.kick()
	var first time.Time
	waitFor(t, "the first handshake", 25*time.Second, func() bool {
		hs, ok := r.peers(t)[key]
		if !ok {
			r.kick()
		}
		first = hs
		return ok && !hs.IsZero()
	})
	oldPub := publicOf(r.m.Private)
	newPriv, newPubB64 := newKey(t)
	if err := r.m.SetPrivate(newPriv); err != nil {
		t.Fatal(err)
	}
	// The client still knows the old key: its handshakes are not answered.
	for i := 0; i < 6; i++ {
		r.kick()
		time.Sleep(500 * time.Millisecond)
	}
	if hs := r.peers(t)[key]; hs.After(first) {
		t.Fatalf("a client with the old key handshook after the swap (%v after %v)", hs, first)
	}
	// Given the new key it comes back.
	newPub, _ := base64.StdEncoding.DecodeString(newPubB64)
	cfg := fmt.Sprintf("public_key=%s\nremove=true\npublic_key=%s\nendpoint=127.0.0.1:%d\nallowed_ip=0.0.0.0/0\n",
		hex.EncodeToString(oldPub[:]), hex.EncodeToString(newPub), r.f.port)
	if err := r.cdev.IpcSet(cfg); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a handshake with the new key", 25*time.Second, func() bool {
		r.kick()
		return r.peers(t)[key].After(first)
	})
}

// sfcd restarts under a running sfvd: the new run has no report and no command,
// and asks for one; sfvd answers with the key it holds, so the entrance is not
// keyless until sfvd restarts.
func TestAnSfcdRestartIsAnsweredWithAReport(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, _ := newKM(t, dir, c)
	key, _, _ := km.Load()
	stop := runKM(t, km)
	defer stop()
	want := vpnd.KeyIDOf(publicOf(key))
	waitHeld := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			if id, ok := heldKey(t, c); ok && id == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("sfcd never learned the key")
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitHeld()
	c.restart()
	if _, ok := heldKey(t, c); ok {
		t.Fatal("the restarted run still holds the key")
	}
	waitHeld()
}

// A device that did not take the new key is not "done": the command is
// reported failed with what is true, and the key is saved.
func TestADeviceThatKeepsTheOldKeyIsNotDone(t *testing.T) {
	c := newSfcd()
	dir := filepath.Join(t.TempDir(), "vpn")
	km, _ := newKM(t, dir, c)
	if _, _, err := km.Load(); err != nil {
		t.Fatal(err)
	}
	km.Apply = func([32]byte) error { return errors.New("seat s1 (t/app) is not using the new key") }
	stop := runKM(t, km)
	defer stop()
	time.Sleep(20 * time.Millisecond)
	_ = c.r().Request("r1", vpnd.CmdRecreate)
	st := waitCmd(t, c, "r1", answer.CmdFailed)
	if !strings.Contains(st.Reason, "saved but not in use everywhere") || !strings.Contains(st.Reason, "seat s1") {
		t.Fatalf("reason %q", st.Reason)
	}
	// Same for a destroy whose seat did not close.
	km.Drop = func() error { return errors.New("seat s1 did not close") }
	_ = c.r().Request("r2", vpnd.CmdDestroy)
	st = waitCmd(t, c, "r2", answer.CmdFailed)
	if !strings.Contains(st.Reason, "not every seat is closed") {
		t.Fatalf("reason %q", st.Reason)
	}
}

// stubDev is a device that records its key and can refuse a new one.
type stubDev struct {
	mu     sync.Mutex
	key    [32]byte
	refuse bool
	closed bool
}

func (d *stubDev) AddPeer(string, netip.Addr) error     { return nil }
func (d *stubDev) RemovePeer(string) error              { return nil }
func (d *stubDev) Peers() (map[string]time.Time, error) { return map[string]time.Time{}, nil }
func (d *stubDev) Close() error                         { d.mu.Lock(); d.closed = true; d.mu.Unlock(); return nil }
func (d *stubDev) SetPrivate(k [32]byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refuse {
		return errors.New("the device refused the key")
	}
	d.key = k
	return nil
}

// A device that did not take the new key is closed and opened again with it:
// no seat keeps serving with the old key. One that cannot even reopen is an
// error that names the seat.
func TestSetPrivateReopensADeviceThatKeptTheOldKey(t *testing.T) {
	f := &sfcd{port: 1, anchor: "a", changed: make(chan struct{}), keys: vpnd.KeysAnswer{Version: 1}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := net.Listen("unix", t.TempDir()+"/v.sock")
	if err != nil {
		t.Fatal(err)
	}
	go vpnd.Serve(ctx, l, f)
	var mu sync.Mutex
	var devs []*stubDev
	refuseFirst, failOpen := true, false
	m := &Manager{
		Client: vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", l.Addr().String())
		}},
		Open: func(_ uint16, k [32]byte, _ func(string, string)) (Device, error) {
			mu.Lock()
			defer mu.Unlock()
			if failOpen {
				return nil, errors.New("the port is taken")
			}
			d := &stubDev{key: k, refuse: refuseFirst}
			refuseFirst = false
			devs = append(devs, d)
			return d, nil
		},
		Guard: vpnd.NewGuard(time.Minute, time.Now, func(string, ...any) {}),
		Logf:  func(string, ...any) {}, Now: time.Now, Retry: 10 * time.Millisecond,
	}
	go m.Run(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(devs)
		mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the seat never opened")
		}
		time.Sleep(time.Millisecond)
	}
	var next [32]byte
	next[0] = 9
	if err := m.SetPrivate(next); err != nil {
		t.Fatalf("a device that could be reopened is not an error: %v", err)
	}
	mu.Lock()
	if len(devs) != 2 || !devs[0].closed || devs[1].key != next {
		mu.Unlock()
		t.Fatalf("devices %d, first closed=%v", len(devs), devs[0].closed)
	}
	mu.Unlock()
	// Now the reopen fails too: the error names the seat.
	mu.Lock()
	devs[1].refuse, failOpen = true, true
	mu.Unlock()
	err = m.SetPrivate([32]byte{7})
	if err == nil || !strings.Contains(err.Error(), "is not using the new key") {
		t.Fatalf("err = %v", err)
	}
}
