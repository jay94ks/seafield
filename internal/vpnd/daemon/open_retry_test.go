// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/vpnd"
)

type stubDevice struct{}

func (stubDevice) AddPeer(string, netip.Addr) error     { return nil }
func (stubDevice) RemovePeer(string) error              { return nil }
func (stubDevice) SetPrivate([32]byte) error            { return nil }
func (stubDevice) Peers() (map[string]time.Time, error) { return map[string]time.Time{}, nil }
func (stubDevice) Close() error                         { return nil }

// A seat whose device fails to open is tried again without sfcd's seat list
// changing, with one line when it first fails (again only if the reason
// changes) and one when it opens.
func TestASeatWhoseDeviceFailedToOpenIsRetriedWithOneLineEachWay(t *testing.T) {
	f := &sfcd{port: 4000, anchor: "node-a", changed: make(chan struct{}), keys: vpnd.KeysAnswer{Version: 1}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	l, err := net.Listen("unix", t.TempDir()+"/v.sock")
	if err != nil {
		t.Fatal(err)
	}
	go vpnd.Serve(ctx, l, f)
	logs := &logSink{}
	var tries atomic.Int32
	m := &Manager{
		Client: vpnd.Client{Dial: func(ctx context.Context) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", l.Addr().String())
		}},
		Open: func(uint16, [32]byte, func(string, string)) (Device, error) {
			switch n := tries.Add(1); {
			case n <= 2:
				return nil, errors.New("address already in use")
			case n == 3:
				return nil, errors.New("permission denied")
			}
			return stubDevice{}, nil
		},
		Guard: vpnd.NewGuard(time.Minute, time.Now, logs.add),
		Logf:  logs.add,
		Now:   time.Now,
		Retry: 20 * time.Millisecond,
	}
	go m.Run(ctx)

	waitFor(t, "the device to open on a later try", 10*time.Second, func() bool { return logs.has("opened after 3 failed tries") })
	if n := logs.count("the device did not open"); n != 1 {
		t.Fatalf("%d first-failure lines, want one", n)
	}
	if n := logs.count("still does not open, now because: permission denied"); n != 1 {
		t.Fatalf("%d changed-reason lines, want one", n)
	}
	if got := tries.Load(); got != 4 {
		t.Fatalf("%d tries, want 4 (three failures and the one that opened)", got)
	}
	time.Sleep(200 * time.Millisecond)
	if tries.Load() != 4 {
		t.Fatal("an open seat was tried again")
	}
}
