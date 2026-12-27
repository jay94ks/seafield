// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/webd"
)

// The web's writer is one entry of the live hold table: the sfwd of one server
// writes the web data and runs the automatic response, the others only show
// (devel/proposals/sfwd-split.md, 7.1). No Raft write is made for it.
const webWriterResource = "web/writer"

// webWriterDrop is sfcd's own ask: this server runs no web daemon, so release
// whatever it holds. sfwd's release names the number.
const webWriterDrop = "drop"

type webWriterRequest struct {
	Do        string
	Term, Seq uint64 `json:",omitempty"`
}

type webWriterReply struct {
	Term, Seq uint64 `json:",omitempty"`
	// Node is the server that holds the writer when another one asked.
	Node string `json:",omitempty"`
	Err  string `json:",omitempty"`
}

func init() {
	defineNodeRead((*Runtime).nodeReadWebWriter, false, "web-writer")
}

// memberByKey is the server that has, or had, the identity key: a server that
// changed its key is still the holder of what its old one took.
func memberByKey(d membership.Directory, key [32]byte) (string, bool) {
	is := func(text string) bool {
		k, err := identity.ParseKey(text)
		return err == nil && k == key
	}
	for _, e := range d.Entries {
		if is(e.Peer.Key) || is(e.CurrentPeer().Key) {
			return e.Peer.ID, true
		}
		for _, t := range e.Keys {
			if t.Proof.Old == key || t.Proof.New == key {
				return e.Peer.ID, true
			}
		}
	}
	return "", false
}

func (r *Runtime) memberOfKey(key [32]byte) (node string, ok bool, err error) {
	v, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return "", false, err
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return "", false, err
	}
	node, ok = memberByKey(members, key)
	return node, ok, nil
}

// webGoneWait is how long the writer of a server that is no member keeps its
// hold. Its renewals are refused from the start, so it has stopped by then
// (webd.WriterValid).
const webGoneWait = 30 * time.Second

// webGone is when this leader first saw that the writer's server is no member.
// A new leader counts anew, which only makes the wait longer.
type webGone struct {
	mu    sync.Mutex
	hold  live.Hold
	term  uint64 // the leader's
	since time.Time
}

// lost reports whether h may be taken away. member and known say what the
// directory shows of its holder; an unreadable directory leaves no mark.
func (g *webGone) lost(now time.Time, term uint64, h live.Hold, member, known bool) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !known || member {
		g.since = time.Time{}
		return false
	}
	if g.since.IsZero() || g.hold != h || g.term != term {
		g.hold, g.term, g.since = h, term, now
	}
	return now.Sub(g.since) >= webGoneWait
}

func (r *Runtime) webHolderLost(h live.Hold) bool {
	_, ok, err := r.memberOfKey(h.Holder)
	return r.webGone.lost(time.Now(), r.Engine().CurrentObservedTerm(), h, ok, err == nil)
}

// dropWebWriter gives up what this server holds, once it runs no web daemon
// any more. An orderly stop of sfwd does not: its web data stays here.
func (r *Runtime) dropWebWriter() {
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-time.After(webDaemonRetry):
			}
			if !r.liveHoldsActive() || !r.Engine().ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) {
				continue
			}
			ctx, cancel := context.WithTimeout(r.ctx, webd.WriterAskTimeout)
			a := r.askWebWriter(ctx, webWriterRequest{Do: webWriterDrop})
			cancel()
			if a.Reason == "" {
				return
			}
		}
	}()
}

func (r *Runtime) sameMember(a, b [32]byte) bool {
	x, ok, err := r.memberOfKey(a)
	if err != nil || !ok {
		return false
	}
	y, ok, err := r.memberOfKey(b)
	return err == nil && ok && x == y
}

// nodeReadWebWriter is the leader's side. The caller is the holder: its member
// key, passed by the management handler.
func (r *Runtime) nodeReadWebWriter(ctx context.Context, _, key string, input []byte, _ cluster.View) (json.RawMessage, error) {
	var q webWriterRequest
	holder, err := identity.ParseKey(key)
	if json.Unmarshal(input, &q) != nil || err != nil || !r.liveHoldsActive() || !r.Engine().ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) {
		return nil, sfcp.ErrAdmission
	}
	l, err := r.holdLeader(ctx)
	if err != nil {
		return nil, err
	}
	var out webWriterReply
	var h live.Hold
	// A server that is no member gets nothing and renews nothing.
	if _, member, err := r.memberOfKey(holder); err != nil || !member {
		return nil, sfcp.ErrAdmission
	}
	switch q.Do {
	case webd.WriterTake:
		h, err = l.Take(ctx, webWriterResource, holder)
		if errors.Is(err, live.ErrHeld) {
			out.Node, _, _ = r.memberOfKey(h.Holder)
		}
	case webd.WriterRenew:
		h, err = r.renewWebWriter(ctx, l, holder, q.Term, q.Seq)
	case webd.WriterRelease:
		err = l.ReleaseNumber(ctx, webWriterResource, holder, q.Term, q.Seq)
	case webWriterDrop:
		if old, ok := r.holds.Get(webWriterResource); ok && !old.Free() && (old.Holder == holder || r.sameMember(old.Holder, holder)) {
			err = l.ReleaseNumber(ctx, webWriterResource, holder, old.Term, old.Seq)
		}
	default:
		return nil, sfcp.ErrAdmission
	}
	out.Err = holdError(err)
	if err == nil && q.Do != webd.WriterRelease && q.Do != webWriterDrop {
		out.Term, out.Seq = h.Term, h.Seq
	}
	return json.Marshal(out)
}

// renewWebWriter answers that holder still has the writer under (term, seq).
// It never creates a hold. A leader that was cut off may not know it was
// replaced, so it answers only after a read that a majority confirmed.
func (r *Runtime) renewWebWriter(ctx context.Context, l *live.Leader, holder [32]byte, term, seq uint64) (live.Hold, error) {
	if _, err := r.Engine().Read(ctx, true); err != nil {
		return live.Hold{}, live.ErrNoQuorum
	}
	if !r.Engine().IsLeader() || r.Engine().CurrentObservedTerm() != l.Term {
		return live.Hold{}, live.ErrNoQuorum
	}
	h, ok := r.holds.Get(webWriterResource)
	if !ok || h.Holder != holder || h.Term != term || h.Seq != seq {
		return live.Hold{}, live.ErrNotHolder
	}
	return h, nil
}

// webWriter answers this server's sfwd (webd.Presence.Writer).
func (r *Runtime) webWriter(ctx context.Context, do string, term, seq uint64) webd.WriterAnswer {
	if !r.liveHoldsActive() || !r.Engine().ClusterFeatures().Has(buildinfo.MemberWebDaemonV1) {
		return webd.WriterAnswer{Off: true}
	}
	ctx, cancel := context.WithTimeout(ctx, webd.WriterAskTimeout)
	defer cancel()
	return r.askWebWriter(ctx, webWriterRequest{Do: do, Term: term, Seq: seq})
}

// askWebWriter asks the leader as this server.
func (r *Runtime) askWebWriter(ctx context.Context, q webWriterRequest) webd.WriterAnswer {
	raw, _ := json.Marshal(q)
	reply, err := r.appCall(ctx, "web-writer", raw)
	var a webWriterReply
	if err != nil || reply.Code != "ok" || json.Unmarshal(reply.Data, &a) != nil {
		return webd.WriterAnswer{Reason: "unavailable"}
	}
	return webd.WriterAnswer{Term: a.Term, Seq: a.Seq, Node: a.Node, Reason: a.Err}
}

// webWriterStatus is what this voter's table says of the writer.
func (r *Runtime) webWriterStatus() *api.WebWriter {
	if !r.liveHoldsActive() {
		return nil
	}
	h, ok := r.holds.Get(webWriterResource)
	if !ok || h.Free() {
		return nil
	}
	node, ok, err := r.memberOfKey(h.Holder)
	if err != nil || !ok {
		return nil
	}
	return &api.WebWriter{Node: node, Term: h.Term, Seq: h.Seq}
}
