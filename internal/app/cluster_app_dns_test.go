// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/enginedns"
	"github.com/jay94ks/seafield/internal/engineevents"
	"github.com/jay94ks/seafield/internal/engineops"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/pkg/sfcp/enginemux"
	"github.com/jay94ks/seafield/pkg/sfcp/wire"
)

// The list bookkeeping: a pass looks at running containers only after the
// list changed, the engine connected again or a send failed.
func TestClusterAppDNSRefreshesOnlyWhenStale(t *testing.T) {
	var d clusterAppDNS
	if _, known := d.want(); known || d.take() {
		t.Fatal("nothing computed yet")
	}
	d.update([]string{"1.1.1.1:53"})
	if !d.take() || d.take() {
		t.Fatal("a first list is due once")
	}
	d.update([]string{"1.1.1.1:53"})
	if d.take() {
		t.Fatal("the same list again is not due")
	}
	d.accepted("c1", []string{"1.1.1.1:53"})
	if !d.current("c1", []string{"1.1.1.1:53"}) || d.current("c1", nil) || d.current("c2", []string{"1.1.1.1:53"}) {
		t.Fatal("current")
	}
	d.update(nil)
	if !d.take() {
		t.Fatal("an emptied list is due")
	}
	// a transport failure is tried again, at most clusterAppDNSTries times
	for i := 1; i < clusterAppDNSTries; i++ {
		d.failed(errors.New("reset"))
		if !d.take() {
			t.Fatalf("failure %d is due again", i)
		}
	}
	d.failed(errors.New("reset"))
	if d.take() {
		t.Fatal("a list that used its tries waits")
	}
	d.update([]string{"9.9.9.9:53"})
	if !d.take() {
		t.Fatal("a new list has its tries again")
	}
	// a refusal (an engine before purpose 39) waits for a new engine session
	d.failed(fmt.Errorf("%w: unknown-op", errEngineRefused))
	if d.take() {
		t.Fatal("a refused list is not sent again")
	}
	d.forget()
	if !d.take() || d.current("c1", []string{"1.1.1.1:53"}) {
		t.Fatal("a new engine session forgets what containers had")
	}
}

// sfcd sends set-upstreams over the engine session: servers in order, an
// empty list as mode none (never mode default), and a refused answer is an
// error.
func TestSendEngineUpstreams(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the engine socket admits only uid 0")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	self, err := identity.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tr, err := sfcp.NewTransport(self, [32]byte{3}, func(sfcp.Identity) (sfcp.Peer, bool) { return sfcp.Peer{}, false })
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil || tr.AllowEnginePeer(exe) != nil {
		t.Fatal("allow test engine", err)
	}
	table, err := engineops.NewTable()
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Mesh: tr, ctx: ctx, owner: "node-a", moduleWake: make(chan struct{}, 1)}
	socket := filepath.Join(t.TempDir(), "sfcd.sock")
	if err = r.listenEngine(socket, table); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	engine := enginemux.Client(c)
	defer engine.Close()
	// sfcd opens the subscription; a log-level call may come first
	// (OnEngine sends it on its own goroutine), and is left unanswered.
	var st *enginemux.Stream
	var f wire.Frame
	for {
		if st, err = engine.Accept(); err != nil {
			t.Fatal(err)
		}
		if f, err = fakeEngineCodec.ReadFrame(st, 64<<10); err != nil {
			t.Fatalf("first frame %+v %v", f, err)
		}
		if f.Purpose == sfcp.EngineEvents {
			break
		}
	}
	var sub engineevents.Subscribe
	_ = json.Unmarshal(f.Fields[0].Value, &sub)
	if err = fakeEngineCodec.WriteFrame(st, fakeEngineFrame(t, st, sfcp.EngineEvents, 2, engineevents.Subscribed{Reply: engineops.Reply{Schema: 1, OpID: sub.OpID, Result: engineops.Applied}, Boot: "b1"})); err != nil {
		t.Fatal(err)
	}
	session, ok := tr.Engine()
	for deadline := time.Now().Add(5 * time.Second); !ok && time.Now().Before(deadline); session, ok = tr.Engine() {
		time.Sleep(10 * time.Millisecond)
	}
	if !ok {
		t.Fatal("no engine session")
	}
	// answer serves one set-upstreams with result and returns its request.
	answer := func(result string) <-chan enginedns.SetUpstreams {
		got := make(chan enginedns.SetUpstreams, 1)
		go func() {
			defer close(got)
			for {
				q, err := engine.Accept()
				if err != nil {
					return
				}
				f, err := fakeEngineCodec.ReadFrame(q, 64<<10)
				if err != nil || f.Purpose != sfcp.EngineDNS {
					continue // a log-level request or the like
				}
				var req enginedns.SetUpstreams
				_ = json.Unmarshal(f.Fields[0].Value, &req)
				a := enginedns.UpstreamsSet{Reply: engineops.Reply{Schema: 1, OpID: req.OpID, Result: result}, Mode: req.Mode, Servers: req.Servers}
				if result != engineops.Applied {
					a.Reason = engineops.NotFound
				}
				_ = fakeEngineCodec.WriteFrame(q, fakeEngineFrame(t, q, sfcp.EngineDNS, 2, a))
				got <- req
				return
			}
		}()
		return got
	}
	for _, tc := range []struct {
		servers []string
		mode    string
	}{{[]string{"9.9.9.9:53", "1.1.1.1:53"}, enginedns.Servers}, {nil, enginedns.None}} {
		got := answer(engineops.Applied)
		if err = r.sendEngineUpstreams(ctx, session, "c1", tc.servers); err != nil {
			t.Fatal(tc.mode, err)
		}
		q := <-got
		if q.Op != "set-upstreams" || q.Container != "c1" || q.Mode != tc.mode || q.Servers == nil || !slices.Equal(q.Servers, tc.servers) && len(tc.servers) != 0 {
			t.Fatalf("%s request %+v", tc.mode, q)
		}
	}
	got := answer(engineops.NotApplied)
	if err = r.sendEngineUpstreams(ctx, session, "gone", []string{"9.9.9.9:53"}); !errors.Is(err, errEngineRefused) {
		t.Fatal("a refused set-upstreams is errEngineRefused", err)
	}
	<-got
}
