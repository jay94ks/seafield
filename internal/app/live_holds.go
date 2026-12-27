// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/live"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The live hold table (internal/live, devel: next-version/cluster-lock.md).
// Every voter keeps the same table. A grant goes through the leader, which
// confirms it after a majority of voters stored it over SFCP (KindHoldSync),
// not through Raft. A holder's holds end when it releases them or when the
// liveness verdict (30 seconds without contact) says its node is lost.

const (
	holdStoreTimeout = holdLostAfter / 10 // one slow voter must not stall a grant
	// holdLostAfter is the liveness verdict: SFCP closes a connection silent
	// for idleTimeout (sfcp/transport.go), which is the same 30 seconds.
	holdLostAfter = 30 * time.Second
)

// errHoldsInactive: the cluster does not have live-holds-v1 on every node yet.
var errHoldsInactive = errors.New("live holds are not active in this cluster")

func (r *Runtime) liveHoldsActive() bool {
	if !r.Engine().ClusterFeatures().Has(buildinfo.MemberLiveHoldsV1) {
		return false
	}
	// The promised term is kept in a node-local file (written and synced
	// before a Prepare is answered); Raft's stored term is its floor. If the
	// file cannot be used, this node takes no part in holds.
	r.holdInit.Do(func() {
		err := r.holds.PersistPromises(filepath.Join(r.nativeRoot, "live-hold-promise"), r.Engine().CurrentObservedTerm())
		if err == nil {
			// The web's writer must not wander when every voter restarts.
			err = r.holds.Keep(filepath.Join(r.nativeRoot, "live-hold-web"), "web/")
		}
		if err != nil {
			logsub.Warnf(logsub.Web, "live holds: this server takes no part, its files cannot be used: %v", err)
		}
		r.holdInitOK = err == nil
	})
	return r.holdInitOK
}

type holdAnswer struct {
	Hold live.Hold
	Err  string `json:",omitempty"`
}

type holdRequest struct {
	Resource string
	Revision uint64
}

// holdVoter is another voter by its member ID.
type holdVoter struct {
	id   string
	peer sfcp.Peer
}

// holdVoters lists the other voters this node can reach by key.
func (r *Runtime) holdVoters(ctx context.Context) ([]holdVoter, int, error) {
	v, err := r.Engine().Read(ctx, false)
	if err != nil {
		return nil, 0, err
	}
	members, err := r.controlPolicy.Members(v.State)
	if err != nil {
		return nil, 0, err
	}
	self := r.Engine().ObservedNodeID()
	ids := r.Engine().VoterIDs()
	var out []holdVoter
	for _, id := range ids {
		if id == self {
			continue
		}
		entry, ok := members.Entry(id)
		if !ok {
			continue
		}
		key, err := identity.ParseKey(entry.CurrentPeer().Key)
		if err != nil {
			continue
		}
		if peer, ok := r.Mesh.Peer(sfcp.Identity(key)); ok && peer.Member {
			out = append(out, holdVoter{id: id, peer: peer})
		}
	}
	return out, len(ids), nil
}

type liveVoters struct {
	r     *Runtime
	count int
	list  []holdVoter
}

func (v *liveVoters) Count() int { return v.count }

func (v *liveVoters) Store(ctx context.Context, h live.Hold) int {
	raw, _ := json.Marshal(h)
	var wg sync.WaitGroup
	var mu sync.Mutex
	acks := 0
	for _, voter := range v.list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, holdStoreTimeout)
			defer cancel()
			session, err := v.r.Mesh.Dial(c, voter.peer)
			if err == nil && session.Report(c, sfcp.KindHoldSync, raw) == nil {
				mu.Lock()
				acks++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return acks
}

func (v *liveVoters) Tables(ctx context.Context, term uint64) [][]live.Hold {
	input, _ := json.Marshal(holdTermRequest{Term: term})
	var wg sync.WaitGroup
	var mu sync.Mutex
	var out [][]live.Hold
	for _, voter := range v.list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, holdStoreTimeout)
			defer cancel()
			reply, err := cluster.CallManagement(c, v.r.Mesh, v.r.commandIdentity(), v.r.controlPolicy.Cluster, voter.peer, cluster.ManagementRequest{Method: "live-hold-table", Input: input})
			var table []live.Hold
			if err != nil || reply.Code != "ok" || json.Unmarshal(reply.Data, &table) != nil {
				return
			}
			mu.Lock()
			out = append(out, table)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// holdLeader returns this term's leader state, merged with a majority.
func (r *Runtime) holdLeader(ctx context.Context) (*live.Leader, error) {
	if !r.Engine().IsLeader() {
		return nil, sfcp.ErrAdmission
	}
	term := r.Engine().CurrentObservedTerm()
	r.holdMu.Lock()
	l := r.holdLead
	if l == nil || l.Term != term {
		list, count, err := r.holdVoters(ctx)
		if err != nil {
			r.holdMu.Unlock()
			return nil, err
		}
		l = &live.Leader{Table: &r.holds, Voters: &liveVoters{r: r, count: count, list: list}, Term: term, Lost: r.holdLost, Same: r.sameMember}
		r.holdLead = l
	}
	r.holdMu.Unlock()
	if !l.Ready() {
		if err := l.Prepare(ctx); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// holdLost says when a hold may be taken away. A web/ resource does not wander
// with a lost node: each server has its own web data, so it goes to another
// server only once it was released, or some time after its holder stopped
// being a member.
func (r *Runtime) holdLost(h live.Hold) bool {
	if strings.HasPrefix(h.Resource, "web/") {
		return r.webHolderLost(h)
	}
	return r.holdHolderLost(h.Holder)
}

// holdHolderLost is the liveness verdict for a holder key: not this node, and
// nothing received from its node for holdLostAfter, counted from when this
// node became leader at the earliest.
func (r *Runtime) holdHolderLost(holder [32]byte) bool {
	if holder == r.commandIdentity().Public {
		return false
	}
	if _, connected := r.Mesh.ConnectedSince(sfcp.Identity(holder)); connected {
		return false
	}
	r.renewMu.Lock()
	since := r.leaderSince
	r.renewMu.Unlock()
	if since != 0 && time.Since(time.Unix(int64(since), 0)) < holdLostAfter {
		return false
	}
	return true
}

// receiveHoldSync is the voter side: store the leader's entry, answering only
// when it is stored (a newer entry means the sender is behind).
func (r *Runtime) receiveHoldSync(_ context.Context, s *sfcp.Session, raw []byte) error {
	if !r.liveHoldsActive() {
		return sfcp.ErrAdmission
	}
	// The sender is the session's peer (its key authenticated by the handshake
	// and found in the Raft member directory, runtime.go peer lookup), never a
	// self-declared id.
	voter := false
	for _, id := range r.Engine().VoterIDs() {
		if s.Peer().Member && id == s.Peer().ID {
			voter = true
		}
	}
	var h live.Hold
	if !voter || json.Unmarshal(raw, &h) != nil || !r.holds.Accept(h) {
		return sfcp.ErrAdmission
	}
	return nil
}

type holdTermRequest struct{ Term uint64 }

func (r *Runtime) nodeReadLiveHoldTable(_ context.Context, _, _ string, input []byte, _ cluster.View) (json.RawMessage, error) {
	var q holdTermRequest
	if json.Unmarshal(input, &q) != nil || !r.liveHoldsActive() || !r.holds.Promise(q.Term) {
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(r.holds.Snapshot())
}

func holdError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, live.ErrHeld):
		return "held"
	case errors.Is(err, live.ErrNoQuorum):
		return "no-quorum"
	case errors.Is(err, live.ErrNotReady):
		return "not-ready"
	case errors.Is(err, live.ErrNotHolder):
		return "not-holder"
	}
	return "unavailable"
}

func holdAnswerErr(code string) error {
	switch code {
	case "":
		return nil
	case "held":
		return live.ErrHeld
	case "no-quorum":
		return live.ErrNoQuorum
	case "not-ready":
		return live.ErrNotReady
	case "not-holder":
		return live.ErrNotHolder
	}
	return errors.New("live: " + code)
}

// The caller of both leader reads is the holder: its member key, passed by the
// management handler, never taken from the request body.
func (r *Runtime) nodeReadLiveHoldAcquire(ctx context.Context, _, key string, input []byte, _ cluster.View) (json.RawMessage, error) {
	var q holdRequest
	holder, err := identity.ParseKey(key)
	if json.Unmarshal(input, &q) != nil || err != nil || !r.liveHoldsActive() || strings.HasPrefix(q.Resource, "web/") {
		return nil, sfcp.ErrAdmission
	}
	l, err := r.holdLeader(ctx)
	if err != nil {
		return nil, err
	}
	h, err := l.Grant(ctx, q.Resource, holder, q.Revision)
	return json.Marshal(holdAnswer{Hold: h, Err: holdError(err)})
}

func (r *Runtime) nodeReadLiveHoldRelease(ctx context.Context, _, key string, input []byte, _ cluster.View) (json.RawMessage, error) {
	var q holdRequest
	holder, err := identity.ParseKey(key)
	if json.Unmarshal(input, &q) != nil || err != nil || !r.liveHoldsActive() || strings.HasPrefix(q.Resource, "web/") {
		return nil, sfcp.ErrAdmission
	}
	l, err := r.holdLeader(ctx)
	if err != nil {
		return nil, err
	}
	return json.Marshal(holdAnswer{Err: holdError(l.Release(ctx, q.Resource, holder))})
}

func (r *Runtime) holdCall(ctx context.Context, method string, q holdRequest) (live.Hold, error) {
	if !r.liveHoldsActive() {
		return live.Hold{}, errHoldsInactive
	}
	raw, _ := json.Marshal(q)
	reply, err := r.appCall(ctx, method, raw)
	if err != nil {
		return live.Hold{}, err
	}
	var a holdAnswer
	if reply.Code != "ok" || json.Unmarshal(reply.Data, &a) != nil {
		return live.Hold{}, errNoAppLeader
	}
	return a.Hold, holdAnswerErr(a.Err)
}

// AcquireHold asks the leader for resource under the fence revision (the
// revision of the guarded Raft record the caller read). A caller that gets
// ErrNoQuorum or any non-answer must release before it asks again.
func (r *Runtime) AcquireHold(ctx context.Context, resource string, revision uint64) (live.Hold, error) {
	return r.holdCall(ctx, "live-hold-acquire", holdRequest{Resource: resource, Revision: revision})
}

// ReleaseHold gives the hold back (also clears an unconfirmed grant).
func (r *Runtime) ReleaseHold(ctx context.Context, resource string) error {
	_, err := r.holdCall(ctx, "live-hold-release", holdRequest{Resource: resource})
	return err
}

// liveHoldsLoop frees the holds of lost holders, on the leader.
func (r *Runtime) liveHoldsLoop() {
	r.goLoop("live-holds", 5*time.Second, nil, loopRunFirst, func() {
		if !r.liveHoldsActive() || !r.Engine().IsLeader() {
			return
		}
		ctx, cancel := context.WithTimeout(r.ctx, 20*time.Second)
		defer cancel()
		if l, err := r.holdLeader(ctx); err == nil {
			l.FreeLost(ctx)
		}
	})
}

func init() {
	defineNodeRead((*Runtime).nodeReadLiveHoldAcquire, false, "live-hold-acquire")
	defineNodeRead((*Runtime).nodeReadLiveHoldRelease, false, "live-hold-release")
	defineNodeRead((*Runtime).nodeReadLiveHoldTable, false, "live-hold-table")
}
