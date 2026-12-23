// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

// vpnAnnouncer tells every anchor candidate which users this entrance holds
// live (sfvd saw their handshake), so a user that only listens is reachable at
// once after an anchor moved or restarted, without having to send a packet
// first, and so any candidate a packet reaches can deliver to it. Live data
// only: nothing is written to Raft, and a list is sent only when it changed.
//
// A list is a request on a stream (purpose 48) and counts as sent only when
// the candidate answers "taken". A candidate that is not ready, cannot be
// reached or refuses is asked again with a growing wait, with one log line when
// it starts failing and one when it works again; every candidate has its own
// call, so a slow one delays no other. A candidate whose session came back
// (it may have restarted) gets the list again, that candidate only.
type vpnAnnouncer struct {
	// what it reads and does, so a test can stand in for the node
	live    func() map[[32]byte][]vpnforward.Live
	targets func(app [32]byte) []sfcp.Identity
	send    func(ctx context.Context, to sfcp.Identity, app [32]byte, list []byte) (uint8, error)

	ctx                          context.Context
	retryBase, retryMax, timeout time.Duration
	wake                         chan struct{}
	closed                       atomic.Bool

	mu    sync.Mutex
	sent  map[announceKey][]vpnforward.Live // taken by the candidate
	epoch map[sfcp.Identity]uint64          // bumped when a session came back or ended
	busy  map[announceKey]bool              // a call is running
	fail  map[announceKey]*announceFail
}

type announceKey struct {
	app [32]byte
	to  sfcp.Identity
}

type announceFail struct {
	n     int
	until time.Time
	timer *time.Timer
}

func newVPNAnnouncer(n *vpnNode, ctx context.Context) *vpnAnnouncer {
	return &vpnAnnouncer{
		live:      n.occ.live,
		targets:   n.announceTargets,
		send:      n.sendLive,
		ctx:       ctx,
		retryBase: time.Second,
		retryMax:  30 * time.Second,
		timeout:   10 * time.Second,
		wake:      make(chan struct{}, 1),
		sent:      map[announceKey][]vpnforward.Live{},
		epoch:     map[sfcp.Identity]uint64{},
		busy:      map[announceKey]bool{},
		fail:      map[announceKey]*announceFail{},
	}
}

// announceTargets are the committed candidates of app: this node itself, and
// the others by the key they are known under. Whether a session to one works
// now is the call's business (it is retried), not a condition here.
func (n *vpnNode) announceTargets(app [32]byte) []sfcp.Identity {
	s := n.snap.Load()
	if s == nil {
		return nil
	}
	self, local := n.r.selfNodeID(), n.r.Mesh.LocalKey()
	var out []sfcp.Identity
	for _, node := range s.candidates[app] {
		if node == self {
			out = append(out, local)
		} else if k, ok := s.keyOf[node]; ok {
			out = append(out, k)
		}
	}
	return out
}

func (a *vpnAnnouncer) stop() {
	a.closed.Store(true)
	a.kick()
	a.mu.Lock()
	for _, f := range a.fail {
		if f.timer != nil {
			f.timer.Stop()
		}
	}
	a.mu.Unlock()
}

// kick asks for a look at what is live and who has it. Calls merge.
func (a *vpnAnnouncer) kick() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// peerBack: a session came back. What was announced to that node may be gone
// (it may have restarted), so it is announced again, to it.
func (a *vpnAnnouncer) peerBack(p sfcp.Peer) {
	if !a.closed.Load() {
		a.forget(sfcp.Identity(p.Key))
	}
}

// peerGone: a session ended; a call over it is void.
func (a *vpnAnnouncer) peerGone(p sfcp.Peer) { a.forget(sfcp.Identity(p.Key)) }

func (a *vpnAnnouncer) forget(to sfcp.Identity) {
	a.mu.Lock()
	a.epoch[to]++
	for k := range a.sent {
		if k.to == to {
			delete(a.sent, k)
		}
	}
	for k, f := range a.fail {
		if k.to == to {
			if f.timer != nil {
				f.timer.Stop()
			}
			delete(a.fail, k)
		}
	}
	a.mu.Unlock()
	a.kick()
}

func (a *vpnAnnouncer) run() {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-a.wake:
		}
		if a.closed.Load() {
			return
		}
		a.announce()
	}
}

type announceJob struct {
	key   announceKey
	list  []vpnforward.Live
	epoch uint64
}

// announce starts a call for every candidate that does not have the list it
// should: the live users of each app, or an empty list for an app whose last
// user left. It does not wait for them.
func (a *vpnAnnouncer) announce() {
	live := a.live()
	want := map[announceKey][]vpnforward.Live{}
	for app, list := range live {
		for _, to := range a.targets(app) {
			want[announceKey{app, to}] = list
		}
	}
	a.mu.Lock()
	for k := range a.sent {
		if _, still := live[k.app]; !still {
			want[k] = nil // the last user left: the candidate forgets this entrance's users
		}
	}
	now := time.Now()
	var jobs []announceJob
	for k, list := range want {
		prev, had := a.sent[k]
		switch {
		case a.busy[k]:
			continue // its end looks again
		case had && slices.Equal(prev, list), !had && len(list) == 0:
			continue
		case a.fail[k] != nil && now.Before(a.fail[k].until):
			continue // its timer looks again
		}
		a.busy[k] = true
		jobs = append(jobs, announceJob{k, list, a.epoch[k.to]})
	}
	a.mu.Unlock()
	for _, j := range jobs {
		go a.deliver(j)
	}
}

func (a *vpnAnnouncer) logKey(k announceKey) string {
	return fmt.Sprintf("vpn-live/%x/%x", k.to[:4], k.app[:4])
}

// deliver makes one call and records the outcome; nothing is held across it.
func (a *vpnAnnouncer) deliver(j announceJob) {
	list, cut := vpnforward.EncodeLive(j.list)
	if cut {
		logsub.Changed(logsub.SFCP, "vpn-live/cut", "vpn: more than %d users are live through this entrance for one app: the list sent to the anchors is cut", sfcp.MaxIngressVPNLive)
	}
	ctx, cancel := context.WithTimeout(a.ctx, a.timeout)
	answer, err := a.send(ctx, j.key.to, j.key.app, list)
	cancel()

	a.mu.Lock()
	delete(a.busy, j.key)
	if a.epoch[j.key.to] != j.epoch || a.closed.Load() {
		a.mu.Unlock() // the session came back or ended while it ran: it was void
		a.kick()
		return
	}
	if err == nil && answer == sfcp.LiveTaken {
		if len(j.list) == 0 {
			delete(a.sent, j.key)
		} else {
			a.sent[j.key] = j.list
		}
		f := a.fail[j.key]
		delete(a.fail, j.key)
		a.mu.Unlock()
		if f != nil {
			if f.timer != nil {
				f.timer.Stop()
			}
			logsub.ClearChanged(logsub.SFCP, a.logKey(j.key))
			logsub.Infof(logsub.SFCP, "vpn: anchor candidate %x takes the live users of an app again", j.key.to[:4])
		}
		a.kick() // the list may have changed during the call
		return
	}
	f := a.fail[j.key]
	if f == nil {
		f = &announceFail{}
		a.fail[j.key] = f
	}
	f.n++
	wait := min(a.retryBase<<min(f.n-1, 10), a.retryMax)
	f.until = time.Now().Add(wait)
	f.timer = time.AfterFunc(wait, a.kick)
	a.mu.Unlock()
	why := "it is not ready (it has not read the committed books)"
	if err != nil {
		why = err.Error()
	}
	logsub.Changed(logsub.SFCP, a.logKey(j.key), "vpn: anchor candidate %x did not take the live users of an app, asking again: %s", j.key.to[:4], why)
}
