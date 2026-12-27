// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// With both ends on, a full direct path gets a second attachment through the
// relay, the bytes arrive whole, and new and old connections go on when the
// direct path closes. With one end off there is only the direct path.
func TestIngressConnectUsesARelayBesideTheDirectPath(t *testing.T) {
	for name, on := range map[string]bool{"both on": true, "one end off": false} {
		t.Run(name, func(t *testing.T) { runSecondPath(t, on) })
	}
}

func runSecondPath(t *testing.T, on bool) {
	n := newThreeNodes(t)
	for _, tr := range []*Transport{n.a, n.v, n.b} {
		tr.SetTransitPolicy(allowAll())
	}
	n.a.SetIngressMultiPath(true)
	n.b.SetIngressMultiPath(on)
	if err := n.b.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
		return pipeBackend(t), []byte(`{}`), nil
	}); err != nil {
		t.Fatal(err)
	}
	n.setEndpoint(n.pb.Key, n.b.Addr().String())
	n.pb.Endpoint = n.b.Addr().String()
	n.waitUsable(t, n.a)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	session, err := n.a.Dial(ctx, n.pb)
	if err != nil {
		t.Fatal(err)
	}
	// Several connections, so what is on the way fills the direct path.
	streams := make([]io.ReadWriteCloser, 8)
	for i := range streams {
		if streams[i], _, err = session.OpenIngressConnect(ctx, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		defer streams[i].Close()
	}
	want := make([]byte, 1<<20)
	for i := range want {
		want[i] = 'A' + byte(rand.IntN(26))
	}
	echo := func() {
		t.Helper()
		done := make(chan error, len(streams))
		for _, stream := range streams {
			go func() {
				sent := make(chan error, 1)
				go func() { _, err := stream.Write(want); sent <- err }()
				got := make([]byte, len(want))
				_, err := io.ReadFull(stream, got)
				if err == nil && !bytes.Equal(got, want) {
					err = errors.New("other bytes came back")
				}
				done <- errors.Join(err, <-sent)
			}()
		}
		for range streams {
			if err := <-done; err != nil {
				t.Fatalf("splice: %v", err)
			}
		}
	}
	path := session.dialedPath().path
	deadline := time.Now().Add(20 * time.Second)
	for len(path.Held()) < 2 && time.Now().Before(deadline) {
		echo()
		if !on {
			break
		}
	}
	if !on {
		for range 3 {
			echo()
		}
		if session.dialedPath().peerSeveral {
			t.Fatal("an end with the switch off says it takes a second attachment")
		}
		if held := path.Held(); len(held) != 1 {
			t.Fatalf("attachments %v with the other end off", held)
		}
		return
	}
	if held := path.Held(); len(held) != 2 {
		t.Fatalf("attachments %v", held)
	}
	for range 3 {
		echo()
	}
	if relayed, _ := n.v.TransitCounts(); relayed == 0 {
		t.Fatal("nothing went through the relay")
	}
	// The direct session goes: the connection stays on the relayed one.
	n.setEndpoint(n.pb.Key, "")
	_ = session.conn.CloseWithError(0, "test")
	for range 2 {
		echo()
	}
	// New connections go on over the relayed attachment too.
	more, _, err := session.OpenIngressConnect(ctx, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	streams = append(streams, more)
	defer more.Close()
	echo()
	// The direct path comes back: the path takes it again.
	n.setEndpoint(n.pb.Key, n.b.Addr().String())
	for len(path.Held()) < 2 && ctx.Err() == nil {
		echo()
	}
	echo()
}

// A relayed session beside the direct one gets a small share of the memory
// bound, and none where that share would be too small to be of use.
func TestAddedSessionWindowIsASmallShare(t *testing.T) {
	for bound, room := range map[uint64]bool{512 << 20: true, 16 << 30: true, 64 << 20: true, 8 << 20: false} {
		n := &Transport{}
		n.SetMemoryBound(bound)
		window, got := n.addedWindow()
		if got != room || room && (window == 0 || window > bound/addedShare) {
			t.Fatalf("bound %d: window %d, room %v", bound, window, got)
		}
	}
}

// sessionsKept counts the sessions remembered for a path's attachments.
func sessionsKept(a *attachmentSessions) (n int) {
	a.m.Range(func(any, any) bool { n++; return true })
	return n
}

// inboundOf is the one ingress path t serves.
func inboundOf(t *testing.T, tr *Transport) *inboundPath {
	t.Helper()
	tr.forwarding.mu.Lock()
	defer tr.forwarding.mu.Unlock()
	if len(tr.forwarding.inbound) != 1 {
		t.Fatalf("%d paths served", len(tr.forwarding.inbound))
	}
	for _, in := range tr.forwarding.inbound {
		return in
	}
	return nil
}

// However often a path is resumed, each end remembers only the session of the
// attachment it holds.
func TestResumedPathForgetsEndedSessions(t *testing.T) {
	session, server := checkerProbeWirePair(t, echoIngress)
	streams := openStreams(t, session, 1)
	path := session.dialedPath()
	for i := range 50 {
		before := path.path.Attaches()
		if err := path.current().conn.CloseWithError(0, "test"); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); path.path.Attaches() < before+3; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("not resumed after break", i)
			}
		}
		exchangeAll(t, streams, 1<<10, func() {})
	}
	if n := sessionsKept(&path.sessions); n != 1 {
		t.Fatal("sessions kept by the opening end:", n)
	}
	if n := sessionsKept(&inboundOf(t, server).sessions); n != 1 {
		t.Fatal("sessions kept by the serving end:", n)
	}
}

// A gateway that is gone for good costs the owner nothing, whichever of its
// two attachments was lost first.
func TestOwnerEndsAPathThatHadASecondAttachment(t *testing.T) {
	for _, relayFirst := range []bool{true, false} {
		kept := pathKept
		pathKept = time.Second
		t.Cleanup(func() { pathKept = kept })
		n := newThreeNodes(t)
		for _, tr := range []*Transport{n.a, n.v, n.b} {
			tr.SetTransitPolicy(allowAll())
		}
		n.a.SetIngressMultiPath(true)
		n.b.SetIngressMultiPath(true)
		var open atomic.Int64
		if err := n.b.OnIngressConnect(func(context.Context, *Session, []byte) (io.ReadWriteCloser, []byte, error) {
			open.Add(1)
			return &trackedBackend{ReadWriteCloser: pipeBackend(t), open: &open}, []byte(`{}`), nil
		}); err != nil {
			t.Fatal(err)
		}
		n.setEndpoint(n.pb.Key, n.b.Addr().String())
		n.pb.Endpoint = n.b.Addr().String()
		n.waitUsable(t, n.a)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		session, err := n.a.Dial(ctx, n.pb)
		if err != nil {
			t.Fatal(err)
		}
		streams := openStreams(t, session, 8)
		path := session.dialedPath()
		for len(path.path.Held()) < 2 {
			if ctx.Err() != nil {
				t.Fatal("no second attachment")
			}
			exchangeAll(t, streams, 1<<20, func() {})
		}
		held := path.path.Held()
		lose := held[0]
		if relayFirst {
			lose = held[1]
		} else {
			n.setEndpoint(n.pb.Key, "")
		}
		if err := path.sessions.of(lose).conn.CloseWithError(0, "test"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * pathKept)
		if open.Load() != int64(len(streams)) {
			t.Fatalf("relayFirst=%v: %d backends left with an attachment still there", relayFirst, open.Load())
		}
		if err := n.a.Close(); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(90 * time.Second); open.Load() != 0; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("relayFirst=%v: %d backends left by a gateway that is gone", relayFirst, open.Load())
			}
		}
	}
}

// With the switch off, and with it on at this end only, the opening frames
// and answers of a path, a resume included, are those of one attachment at a
// time: four fields each.
func TestOpeningFramesOfOneAttachment(t *testing.T) {
	for _, on := range []bool{false, true} {
		var mu sync.Mutex
		var seen []string
		openingSeen = func(f Frame) {
			mu.Lock()
			defer mu.Unlock()
			text := fmt.Sprint(f.Kind)
			for _, field := range f.Fields {
				text += fmt.Sprintf(" %d:%d", field.Tag, len(field.Value))
			}
			seen = append(seen, text)
		}
		t.Cleanup(func() { openingSeen = nil })
		session, _ := checkerProbeWirePair(t, echoIngress)
		session.transport.SetIngressMultiPath(on)
		streams := openStreams(t, session, 1)
		path := session.dialedPath()
		before := path.path.Attaches()
		if err := path.current().conn.CloseWithError(0, "test"); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); path.path.Attaches() < before+3; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("not resumed")
			}
		}
		exchangeAll(t, streams, 1<<10, func() {})
		mu.Lock()
		slices.Sort(seen)
		got := strings.Join(seen, "; ")
		mu.Unlock()
		open := fmt.Sprintf("%d 1:1 2:8 3:8 4:16", KindIngressOpen)
		answer := fmt.Sprintf("%d 1:4 2:8 3:16 4:1", KindIngressOpened)
		var want []string
		for range 6 {
			want = append(want, open, answer)
		}
		slices.Sort(want)
		if got != strings.Join(want, "; ") {
			t.Fatalf("switch %v: %s", on, got)
		}
		openingSeen = nil
	}
}
