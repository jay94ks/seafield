// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
)

type emptyService struct{}

func (emptyService) Seats(ctx context.Context, after uint64) (vpnd.SeatsAnswer, error) {
	return vpnd.SeatsAnswer{Version: 7}, nil
}
func (emptyService) Allowed(context.Context, string, string, string, string) (vpnd.AllowedAnswer, error) {
	return vpnd.AllowedAnswer{}, nil
}
func (emptyService) Keys(context.Context, string, string, uint64) (vpnd.KeysAnswer, error) {
	return vpnd.KeysAnswer{}, nil
}
func (emptyService) Occupy(context.Context, string, string, string, string, bool, time.Time) error {
	return nil
}

func TestVPNDSocketReplacesAStaleOneAndAnswersItsOwnUser(t *testing.T) {
	if got := vpndSocket("/run/sfcdp.sock"); got != "/run/sfc/vpnd.sock" {
		t.Fatalf("socket path = %s", got)
	}
	path := filepath.Join(t.TempDir(), "sfc", "vpnd.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil || os.WriteFile(path, []byte("stale"), 0o600) != nil {
		t.Fatal("setup")
	}
	l, err := listenVPND(path) // a stale file from a crash is replaced
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o666 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("the socket mode lets the sfvd user connect; the peer check admits: %v %v", fi, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go vpnd.Serve(ctx, l, emptyService{})
	c := vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}}
	a, err := c.Seats(ctx, 0)
	if err != nil || a.Version != 7 {
		t.Fatalf("a process of this user is answered: %+v %v", a, err)
	}
}

func TestChangeHubWakesEveryReaderOnceAndStartsANewChannel(t *testing.T) {
	h := newChangeHub()
	a, b := h.Changed(), h.Changed()
	h.Fire()
	for _, ch := range []<-chan struct{}{a, b} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("a reader was not woken")
		}
	}
	select {
	case <-h.Changed():
		t.Fatal("the next channel is already closed")
	default:
	}
}

func TestOccupancyTracksUseAndRelease(t *testing.T) {
	var o vpnOccupancy
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Time{})
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", true, time.Time{}) // a repeat changes nothing
	if len(o.used) != 1 {
		t.Fatalf("used = %v", o.used)
	}
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", false, time.Time{})
	o.set("lab", "vpn", "ann", "phone", "10.9.0.2", false, time.Time{})
	if len(o.used) != 0 {
		t.Fatalf("used = %v", o.used)
	}
}

// A socket that cannot be opened is an error of listenVPND (the caller logs it
// once and the node goes on without VPN answers; it never stops the modules).
func TestVPNDSocketThatCannotBeOpenedIsReported(t *testing.T) {
	file := filepath.Join(t.TempDir(), "occupied")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := listenVPND(filepath.Join(file, "sfc", "vpnd.sock")); err == nil {
		l.Close()
		t.Fatal("a socket under a file was opened")
	}
}

func (emptyService) Command(context.Context, uint64) (vpnd.CommandAnswer, error) {
	return vpnd.CommandAnswer{}, nil
}
func (emptyService) Report(context.Context, vpnd.Request) error { return nil }

func (emptyService) Packets(context.Context, uint16, net.Conn) error {
	return errors.New("no packets in this fake")
}

// Root, this daemon's user and the sfvd user are served; any other user is
// not, and a missing sfvd user serves nobody else. The sfvd user is looked up
// each time: sfc-vpn may be installed after sfcd started.
func TestVPNDPeerIsRootTheOwnUserOrTheSfvdUser(t *testing.T) {
	has := func(name string) (*user.User, error) {
		if name != "sfvd" {
			t.Fatalf("looked up %q", name)
		}
		return &user.User{Uid: "998"}, nil
	}
	none := func(string) (*user.User, error) { return nil, user.UnknownUserError("sfvd") }
	for _, c := range []struct {
		uid    uint32
		lookup func(string) (*user.User, error)
		want   bool
	}{
		{0, none, true}, {1000, none, true}, {998, has, true},
		{998, none, false}, {1001, has, false}, {1001, none, false},
	} {
		if got := vpndPeerOK(c.uid, 1000, c.lookup); got != c.want {
			t.Errorf("uid %d: %v, want %v", c.uid, got, c.want)
		}
	}
}
