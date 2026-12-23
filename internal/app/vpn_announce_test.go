// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

type announceSent struct {
	to    sfcp.Identity
	users int
}

type announceFake struct {
	mu      sync.Mutex
	live    map[[32]byte][]vpnforward.Live
	targets []sfcp.Identity
	// answer decides what a call returns; nil: taken
	answer func(to sfcp.Identity, call int) (uint8, error)
	calls  map[sfcp.Identity]int
	sent   []announceSent
	block  map[sfcp.Identity]chan struct{}
}

func fakeAnnouncer(t *testing.T) (*vpnAnnouncer, *announceFake) {
	f := &announceFake{live: map[[32]byte][]vpnforward.Live{}, calls: map[sfcp.Identity]int{}, block: map[sfcp.Identity]chan struct{}{}}
	ctx, cancel := context.WithCancel(context.Background())
	a := &vpnAnnouncer{
		live: func() map[[32]byte][]vpnforward.Live {
			f.mu.Lock()
			defer f.mu.Unlock()
			out := map[[32]byte][]vpnforward.Live{}
			for k, v := range f.live {
				out[k] = v
			}
			return out
		},
		targets: func([32]byte) []sfcp.Identity {
			f.mu.Lock()
			defer f.mu.Unlock()
			return append([]sfcp.Identity(nil), f.targets...)
		},
		send: func(ctx context.Context, to sfcp.Identity, _ [32]byte, list []byte) (uint8, error) {
			f.mu.Lock()
			f.calls[to]++
			n, ch, answer := f.calls[to], f.block[to], f.answer
			f.mu.Unlock()
			if ch != nil {
				select {
				case <-ch:
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			}
			if answer != nil {
				if res, err := answer(to, n); err != nil || res != sfcp.LiveTaken {
					return res, err
				}
			}
			f.mu.Lock()
			f.sent = append(f.sent, announceSent{to, len(list) / sfcp.LiveEntrySize})
			f.mu.Unlock()
			return sfcp.LiveTaken, nil
		},
		ctx: ctx, retryBase: 5 * time.Millisecond, retryMax: 20 * time.Millisecond, timeout: 5 * time.Second,
		wake:  make(chan struct{}, 1),
		sent:  map[announceKey][]vpnforward.Live{},
		epoch: map[sfcp.Identity]uint64{},
		busy:  map[announceKey]bool{},
		fail:  map[announceKey]*announceFail{},
	}
	go a.run()
	t.Cleanup(func() { a.stop(); cancel() })
	return a, f
}

func (f *announceFake) sentTo(to sfcp.Identity) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.sent {
		if s.to == to {
			n++
		}
	}
	return
}

func (f *announceFake) set(app [32]byte, list []vpnforward.Live, targets ...sfcp.Identity) {
	f.mu.Lock()
	if list == nil {
		delete(f.live, app)
	} else {
		f.live[app] = list
	}
	if targets != nil {
		f.targets = targets
	}
	f.mu.Unlock()
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting for", what)
}

// still checks that nothing more happens.
func still(t *testing.T, what string, ok func() bool) {
	t.Helper()
	time.Sleep(60 * time.Millisecond)
	if !ok() {
		t.Fatal(what)
	}
}

var (
	annM1, annM2 = sfcp.Identity{1}, sfcp.Identity{2}
	annApp       = [32]byte{1}
	annU1        = vpnforward.Live{Addr: netip.MustParseAddr("10.9.0.2"), At: 100}
	annU2        = vpnforward.Live{Addr: netip.MustParseAddr("10.9.0.3"), At: 200}
)

// The list goes once to each candidate, again only when it changed, and to a
// candidate whose session came back alone; a leaving last user sends an empty
// list. Nothing is sent because time passed.
func TestAnnouncerTellsEveryCandidateOnlyWhatChanged(t *testing.T) {
	a, f := fakeAnnouncer(t)
	f.set(annApp, []vpnforward.Live{annU1}, annM1, annM2)
	a.kick()
	until(t, "both candidates told", func() bool { return f.sentTo(annM1) == 1 && f.sentTo(annM2) == 1 })
	a.kick()
	still(t, "a resend with nothing changed", func() bool { return f.sentTo(annM1) == 1 && f.sentTo(annM2) == 1 })
	f.set(annApp, []vpnforward.Live{annU1, annU2})
	a.kick()
	until(t, "the change reaches both", func() bool { return f.sentTo(annM1) == 2 && f.sentTo(annM2) == 2 })
	a.peerBack(sfcp.Peer{Key: annM2})
	until(t, "the returning candidate is told again", func() bool { return f.sentTo(annM2) == 3 })
	still(t, "the other candidate was told again too", func() bool { return f.sentTo(annM1) == 2 })
	f.set(annApp, nil)
	a.kick()
	until(t, "an empty list reaches both", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		empty := 0
		for _, s := range f.sent {
			if s.users == 0 {
				empty++
			}
		}
		return empty == 2
	})
	still(t, "a resend with nothing live", func() bool { return f.sentTo(annM1) == 3 && f.sentTo(annM2) == 4 })
}

// A call that fails or finds the candidate not ready is asked again by itself
// until it is taken (an anchor that starts after the entrance), and is not
// marked sent before.
func TestAnnouncerAsksAgainUntilTaken(t *testing.T) {
	a, f := fakeAnnouncer(t)
	f.answer = func(_ sfcp.Identity, call int) (uint8, error) {
		switch call {
		case 1:
			return 0, errors.New("no session")
		case 2:
			return sfcp.LiveNotReady, nil
		}
		return sfcp.LiveTaken, nil
	}
	f.set(annApp, []vpnforward.Live{annU1}, annM1)
	a.kick()
	until(t, "the third call to be taken", func() bool { return f.sentTo(annM1) == 1 })
	f.mu.Lock()
	calls := f.calls[annM1]
	f.mu.Unlock()
	if calls != 3 {
		t.Fatalf("%d calls, want 3", calls)
	}
	still(t, "a call after it was taken", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.calls[annM1] == 3 })
}

// One slow candidate delays no other, and a list of 300 users goes whole.
func TestAnnouncerSlowCandidateDelaysNoOtherAndALongListGoesWhole(t *testing.T) {
	a, f := fakeAnnouncer(t)
	f.block[annM1] = make(chan struct{})
	users := make([]vpnforward.Live, 300)
	for i := range users {
		users[i] = vpnforward.Live{Addr: netip.AddrFrom4([4]byte{10, 9, byte(i >> 8), byte(i)}), At: uint64(i)}
	}
	f.set(annApp, users, annM1, annM2)
	a.kick()
	until(t, "M2 told while M1 is slow", func() bool { return f.sentTo(annM2) == 1 })
	f.mu.Lock()
	var got int
	for _, s := range f.sent {
		got = s.users
	}
	f.mu.Unlock()
	if got != 300 || f.sentTo(annM1) != 0 {
		t.Fatalf("M2 got %d users, M1 told %d times", got, f.sentTo(annM1))
	}
	close(f.block[annM1])
	until(t, "M1 told after it answers", func() bool { return f.sentTo(annM1) == 1 })
}

// The stamp is taken when the address is taken, from this node's clock, and a
// repeat of the same report keeps it.
func TestOccupancyStampsWhenTheAddressIsTaken(t *testing.T) {
	var o vpnOccupancy
	now := time.Unix(100, 0)
	o.clock = func() time.Time { return now }
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Time{})
	now = time.Unix(200, 0)
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Time{})
	got := o.live()[vpnforward.AppID("lab", "vpn")]
	if len(got) != 1 || got[0].At != uint64(100*time.Second) {
		t.Fatalf("live = %v", got)
	}
	// a handshake sfvd reports with its time (a user that came back after
	// another entrance held it) takes a newer stamp; an older one does not
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Unix(300, 0))
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Unix(250, 0))
	if got = o.live()[vpnforward.AppID("lab", "vpn")]; got[0].At != uint64(300*time.Second) {
		t.Fatalf("a newer handshake: %v", got)
	}
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", false, time.Time{})
	now = time.Unix(400, 0)
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Time{})
	if got = o.live()[vpnforward.AppID("lab", "vpn")]; got[0].At != uint64(400*time.Second) {
		t.Fatalf("taken again: %v", got)
	}
}
