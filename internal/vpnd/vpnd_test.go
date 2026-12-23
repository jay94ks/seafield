// SPDX-License-Identifier: Apache-2.0

package vpnd

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is the sfcd side of the contract: versions move when the test says.
type fake struct {
	mu      sync.Mutex
	seats   SeatsAnswer
	keys    KeysAnswer
	changed chan struct{}
	occ     []string
	silent  bool // stop answering Keys
	report  Request
}

func newFake() *fake { return &fake{changed: make(chan struct{})} }

func (f *fake) bump() { close(f.changed); f.changed = make(chan struct{}) }

func (f *fake) Seats(ctx context.Context, after uint64) (SeatsAnswer, error) {
	for {
		f.mu.Lock()
		a, ch := f.seats, f.changed
		f.mu.Unlock()
		if a.Version != after {
			return a, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return a, ctx.Err()
		}
	}
}

func (f *fake) Keys(ctx context.Context, tenant, app string, after uint64) (KeysAnswer, error) {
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

func (f *fake) Allowed(ctx context.Context, tenant, app, key, source string) (AllowedAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range f.keys.Keys {
		if k == key {
			return AllowedAnswer{Allowed: true, User: "ann", Address: "10.9.0.2", KeysVersion: f.keys.Version}, nil
		}
	}
	return AllowedAnswer{Reason: ReasonRevoked, KeysVersion: f.keys.Version}, nil
}

func (f *fake) Occupy(ctx context.Context, tenant, app, key, address string, up bool, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key == "" {
		return errors.New("a key is needed")
	}
	f.occ = append(f.occ, key+"@"+address)
	return nil
}

func pair(t *testing.T, f *fake) Client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l, err := net.Listen("unix", t.TempDir()+"/vpnd.sock")
	if err != nil {
		t.Fatal(err)
	}
	go Serve(ctx, l, f)
	return Client{Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", l.Addr().String())
	}}
}

func TestSeatsAndKeysWaitUntilTheVersionMoves(t *testing.T) {
	f := newFake()
	f.seats = SeatsAnswer{Version: 1, Seats: []Seat{{ID: "udp/1", Tenant: "lab", App: "vpn", Port: 51820}}}
	f.keys = KeysAnswer{Version: 1, Keys: []string{"k1", "k2"}}
	c := pair(t, f)
	ctx := context.Background()

	a, err := c.Seats(ctx, 0)
	if err != nil || a.Version != 1 || len(a.Seats) != 1 || a.Seats[0].Port != 51820 {
		t.Fatalf("seats = %+v, %v", a, err)
	}
	// With the current version the call waits; a change wakes it.
	got := make(chan KeysAnswer, 1)
	go func() { k, _ := c.Keys(ctx, "lab", "vpn", 1); got <- k }()
	select {
	case <-got:
		t.Fatal("Keys answered before the set changed")
	case <-time.After(150 * time.Millisecond):
	}
	f.mu.Lock()
	f.keys = KeysAnswer{Version: 2, Keys: []string{"k1"}}
	f.bump()
	f.mu.Unlock()
	select {
	case k := <-got:
		if k.Version != 2 || len(k.Keys) != 1 {
			t.Fatalf("keys = %+v", k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Keys did not wake on the change")
	}
}

func TestAllowedOccupyAndTheContractVersion(t *testing.T) {
	f := newFake()
	f.keys = KeysAnswer{Version: 3, Keys: []string{"k1"}}
	c := pair(t, f)
	ctx := context.Background()
	if a, err := c.Allowed(ctx, "lab", "vpn", "k1", "1.2.3.4:5"); err != nil || !a.Allowed || a.Address != "10.9.0.2" || a.KeysVersion != 3 {
		t.Fatalf("allowed = %+v, %v", a, err)
	}
	if a, err := c.Allowed(ctx, "lab", "vpn", "gone", "1.2.3.4:5"); err != nil || a.Allowed || a.Reason != ReasonRevoked {
		t.Fatalf("refused = %+v, %v", a, err)
	}
	if err := c.Occupy(ctx, "lab", "vpn", "k1", "10.9.0.2", true, time.Time{}); err != nil || len(f.occ) != 1 {
		t.Fatalf("occupy: %v %v", err, f.occ)
	}
	if err := c.Occupy(ctx, "lab", "vpn", "", "10.9.0.2", true, time.Time{}); err == nil {
		t.Fatal("a refused report comes back as an error")
	}
	// Another contract version is refused naming both.
	conn, _ := c.Dial(ctx)
	defer conn.Close()
	conn.Write([]byte(`{"version":9,"op":"seats"}` + "\n"))
	buf := make([]byte, 512)
	n, _ := conn.Read(buf)
	if s := string(buf[:n]); !strings.Contains(s, "9") || !strings.Contains(s, "speaks 1") {
		t.Fatalf("answer = %s", s)
	}
}

func TestGuardClosesWhenKeysWaitsStopAndLogsOncePerEdge(t *testing.T) {
	now := time.Unix(1000, 0)
	var logs []string
	g := NewGuard(60*time.Second, func() time.Time { return now }, func(f string, a ...any) { logs = append(logs, f) })
	if !g.Open() {
		t.Fatal("a new guard is open")
	}
	now = now.Add(61 * time.Second)
	if g.Open() || g.Open() || g.Open() {
		t.Fatal("past the lease the guard is closed")
	}
	if len(logs) != 1 {
		t.Fatalf("one reason on entry, got %v", logs)
	}
	g.Beat()
	if !g.Open() || len(logs) != 2 {
		t.Fatalf("one reason on exit, got %v", logs)
	}
}

// A sfcd that stops answering Keys makes the lease run out on the sfvd side.
func TestSilentSfcdFailsClosed(t *testing.T) {
	f := newFake()
	f.keys = KeysAnswer{Version: 1, Keys: []string{"k1"}}
	c := pair(t, f)
	now := time.Unix(0, 0)
	g := NewGuard(2*time.Second, func() time.Time { return now }, func(string, ...any) {})
	wait := func(after uint64) {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if _, err := c.Keys(ctx, "lab", "vpn", after); err == nil {
			g.Beat()
		}
	}
	wait(0)
	if !g.Open() {
		t.Fatal("a completed wait keeps it open")
	}
	f.mu.Lock()
	f.silent = true
	f.mu.Unlock()
	wait(1) // never completes
	now = now.Add(3 * time.Second)
	if g.Open() {
		t.Fatal("no completed wait within the lease must close it")
	}
}

func TestAllowCacheIsBoundToTheKeysVersion(t *testing.T) {
	now := time.Unix(0, 0)
	c := &AllowCache{Now: func() time.Time { return now }}
	c.Put("a", AllowedAnswer{Allowed: true, KeysVersion: 5})
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a fresh answer is kept")
	}
	now = now.Add(31 * time.Second)
	if _, ok := c.Get("a"); ok {
		t.Fatal("an allow answer lives 30s")
	}
	c.Put("b", AllowedAnswer{Allowed: true, KeysVersion: 5})
	c.Version(6) // the key set moved
	if _, ok := c.Get("b"); ok {
		t.Fatal("an answer is not kept past its Keys version")
	}
	c.Put("c", AllowedAnswer{Allowed: true, KeysVersion: 5})
	if _, ok := c.Get("c"); ok {
		t.Fatal("an answer of an older version is not kept")
	}
	c.Put("d", AllowedAnswer{KeysVersion: 6})
	now = now.Add(6 * time.Second)
	if _, ok := c.Get("d"); ok {
		t.Fatal("a deny answer lives 5s")
	}
	if got := Dropped([]string{"k1", "k2", "k3"}, []string{"k2"}); len(got) != 2 || got[0] != "k1" || got[1] != "k3" {
		t.Fatalf("dropped = %v", got)
	}
}

// A real error is an error even when the wait ended at the same moment: it
// is never turned into an (empty) answer.
type failing struct{ *fake }

func (failing) Keys(ctx context.Context, tenant, app string, after uint64) (KeysAnswer, error) {
	<-ctx.Done()                                                       // the wait is over ...
	return KeysAnswer{}, errors.New("the committed books do not read") // ... and the read failed
}

func TestARealErrorAtTheEndOfAWaitIsNotAnEmptyAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	rs := answer(ctx, failing{newFake()}, Request{Version: Version, Op: OpKeys, Tenant: "lab", App: "vpn"})
	if rs.Keys != nil || rs.Error == "" {
		t.Fatalf("an empty answer was made out of a failed read: %+v", rs)
	}
	// The plain end of a wait is still an answer with the current state.
	f := newFake()
	f.keys = KeysAnswer{Version: 4, Keys: []string{"k"}}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if rs = answer(ctx2, f, Request{Version: Version, Op: OpKeys, After: 4}); rs.Keys == nil || rs.Keys.Version != 4 || rs.Error != "" {
		t.Fatalf("the end of a wait: %+v", rs)
	}
}

func (f *fake) Command(ctx context.Context, after uint64) (CommandAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if after != 7 {
		return CommandAnswer{Seq: 7, Request: "r1", Command: CmdRecreate}, nil
	}
	return CommandAnswer{}, context.DeadlineExceeded
}

func (f *fake) Report(ctx context.Context, r Request) error {
	if r.Request == "bad" {
		return errors.New("not accepted")
	}
	f.mu.Lock()
	f.report = r
	f.mu.Unlock()
	return nil
}

func (f *fake) Packets(ctx context.Context, port uint16, c net.Conn) error {
	if port != 51820 {
		return errors.New("no seat on that port")
	}
	buf := make([]byte, 64)
	for {
		n, err := c.Read(buf) // echoes every byte until the stream ends
		if n > 0 {
			if _, werr := c.Write(buf[:n]); werr != nil {
				return nil
			}
		}
		if err != nil {
			return nil
		}
	}
}

func TestPacketsStreamEchoesAndTheAnswerComesFirst(t *testing.T) {
	c := pair(t, newFake())
	conn, err := c.Packets(context.Background(), 51820)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Frames written at once, before the answer is read, must not be lost to
	// the answer's decoder read-ahead.
	msg := strings.Repeat("0123456789", 5)
	if _, err := conn.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != msg {
		t.Fatalf("echo = %q, %v", got, err)
	}
	conn.Close()
}

func TestPacketsRefusalIsTheAnswerAndNothingElse(t *testing.T) {
	c := pair(t, newFake())
	conn, err := c.Packets(context.Background(), 1)
	if err == nil || !strings.Contains(err.Error(), "no seat on that port") || conn != nil {
		t.Fatalf("conn=%v err=%v", conn, err)
	}
}

func TestPacketsStreamEndsWhenTheClientCloses(t *testing.T) {
	f := newFake()
	c := pair(t, f)
	conn, err := c.Packets(context.Background(), 51820)
	if err != nil {
		t.Fatal(err)
	}
	conn.Write([]byte("x"))
	b := make([]byte, 1)
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(conn, b); err != nil {
		t.Fatal(err)
	}
	conn.Close()
	// A new stream still works: the end of one holds nothing of the service.
	conn2, err := c.Packets(context.Background(), 51820)
	if err != nil {
		t.Fatal(err)
	}
	conn2.Close()
}

func TestPacketsCancelDuringTheAnswerWaitReturnsTheContextError(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := Client{Dial: func(ctx context.Context) (net.Conn, error) { return a, nil }}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { io.Copy(io.Discard, b) }() // reads the request, never answers
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if _, err := c.Packets(ctx, 51820); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestServerKeyOpsRoundTrip(t *testing.T) {
	f := newFake()
	c := pair(t, f)
	ctx := context.Background()
	a, err := c.Command(ctx, 0)
	if err != nil || a.Seq != 7 || a.Request != "r1" || a.Command != CmdRecreate {
		t.Fatalf("command = %+v, %v", a, err)
	}
	// The end of a long wait is the current state, not an error.
	if a, err = c.Command(ctx, 7); err != nil || a.Seq != 0 {
		t.Fatalf("the end of a wait = %+v, %v", a, err)
	}
	if err := c.Report(ctx, Request{Request: "r1", KeyID: "0011223344556677", Key: "a2V5", SFVD: "0.2.0", Protocols: []string{"wireguard"}}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	got := f.report
	f.mu.Unlock()
	if got.Request != "r1" || got.KeyID != "0011223344556677" || got.Key != "a2V5" || got.SFVD != "0.2.0" || len(got.Protocols) != 1 || got.Protocols[0] != "wireguard" {
		t.Fatalf("sfcd got %+v", got)
	}
	if err := c.Report(ctx, Request{Request: "bad"}); err == nil {
		t.Fatal("a refusal of sfcd must come back")
	}
}
