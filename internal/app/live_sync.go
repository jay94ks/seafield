// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// The answered channel of live ingress backend reports (SFCP backend-sync,
// feature backend-report-sync). An owner sends one backend or a page of its
// set and the gateway answers each item with what its pool did and says what
// it holds of that owner. Nothing here is written to Raft.

// maxBackendSync bounds one request on the wire (the purpose's frame is
// larger; this keeps a request from a member to what one page needs).
const maxBackendSync = 192 << 10

// syncRequest is the body of one backend-sync request. Owner and Epoch/Seq of
// the items are set by the sender; the gateway takes the owner from the
// session, never from the body.
type syncRequest struct {
	Schema int
	Items  []ingress.BackendReport
	// Probe asks only for what the gateway holds of the sender (no items).
	Probe bool `json:",omitempty"`
	// Need is the gateway asking the owner (the sender) to bring it up to
	// date: Held and Count say what the gateway holds of it. The owner sends
	// a snapshot only if that differs from what it means the gateway to hold.
	Need  bool     `json:",omitempty"`
	Held  [32]byte `json:",omitempty"`
	Count int      `json:",omitempty"`
	// Snapshot marks the items as one page of the sender's whole set: when
	// the last page has arrived the gateway makes its pool hold exactly that
	// set. Until then it keeps serving what it had.
	Snapshot *syncSnapshot `json:",omitempty"`
}

// syncSnapshot is one page of a snapshot: ID names the snapshot (a new ID
// starts over), Page counts from 0 and Pages is the total.
type syncSnapshot struct {
	ID    uint64
	Page  int
	Pages int
	// Digest is ingress.Digest of the whole set, taken once before the first
	// page; the gateway replaces its reports only if the assembled pages hash
	// to it.
	Digest [32]byte
	// BaseEpoch and BaseSeq are the owner's report counter when it took the
	// snapshot: a report the gateway accepted after that is newer and stays
	// even though the snapshot does not list it.
	BaseEpoch, BaseSeq uint64
}

const (
	// maxSnapshotPages bounds a snapshot (pages of BackendSyncPage items)
	// to the pool's own size.
	maxSnapshotPages = 32
	// snapshotStageLife is how long half-received pages are kept.
	snapshotStageLife = 30 * time.Second
	// probeEvery is how often an owner compares a gateway's held set with its
	// own; resyncEvery is the least time between two snapshots to one gateway.
	probeEvery  = 60 * time.Second
	resyncEvery = 5 * time.Second
)

// syncStaging keeps the pages of snapshots being received, one per owner.
type syncStaging struct {
	mu sync.Mutex
	m  map[[32]byte]*stagedSnapshot
}

type stagedSnapshot struct {
	id     uint64
	pages  int
	digest [32]byte
	got    map[int][]ingress.BackendReport
	at     time.Time
}

// add stores one page and returns the whole set once every page is in.
func (s *syncStaging) add(owner [32]byte, snap syncSnapshot, items []ingress.BackendReport, now time.Time) (all []ingress.BackendReport, complete bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[[32]byte]*stagedSnapshot{}
	}
	for o, st := range s.m {
		if now.Sub(st.at) > snapshotStageLife {
			delete(s.m, o)
		}
	}
	st := s.m[owner]
	if st == nil || st.id != snap.ID || st.pages != snap.Pages || st.digest != snap.Digest {
		st = &stagedSnapshot{id: snap.ID, pages: snap.Pages, digest: snap.Digest, got: map[int][]ingress.BackendReport{}}
		s.m[owner] = st
	}
	st.at = now
	st.got[snap.Page] = items
	if len(st.got) < st.pages {
		return nil, false
	}
	for n := 0; n < st.pages; n++ {
		page, ok := st.got[n]
		if !ok {
			return nil, false
		}
		all = append(all, page...)
	}
	delete(s.m, owner)
	return all, true
}

// syncAnswer is the gateway's reply: one result per item in the order sent,
// and the digest and count of everything its pool holds of this owner.
type syncAnswer struct {
	Schema  int
	Results []syncResult
	Held    [32]byte
	Count   int
	// Applied is set on the answer to the last page of a snapshot: the
	// gateway now holds exactly that set (Dropped held reports were removed).
	Applied bool `json:",omitempty"`
	Dropped int  `json:",omitempty"`
}

type syncResult struct {
	Verdict ingress.Verdict
	Reason  string `json:",omitempty"`
}

// serveBackendSync answers SFCP purpose 43 for members.
func (r *Runtime) serveBackendSync() error {
	return r.Mesh.OnBackendSync(func(_ context.Context, s *sfcp.Session, body []byte) ([]byte, error) {
		return r.receiveBackendSync(r.currentPeer(s), body)
	})
}

// receiveBackendSync is the gateway side: each item goes to the pool as the
// peer's own, and the answer says what the pool did with it.
func (r *Runtime) receiveBackendSync(peer sfcp.Peer, body []byte) ([]byte, error) {
	if len(body) < maxNeedBody {
		var q syncRequest
		if json.Unmarshal(body, &q) == nil && q.Need {
			return r.answerNeedSync(peer, q)
		}
	}
	return answerBackendSync(&r.livePool, &r.liveBackends.staged, r.liveBackendsActive(), peer, body)
}

// maxNeedBody bounds a NeedSync request (it carries no items).
const maxNeedBody = 512

// needEvery is the least time between two NeedSync requests to one owner.
const needEvery = 5 * time.Second

// answerNeedSync is the owner side of NeedSync: a gateway tells what it holds
// of this node, and a snapshot goes out only if that is not what this node
// means it to hold. It answers at once; the snapshot runs on its own.
func (r *Runtime) answerNeedSync(peer sfcp.Peer, q syncRequest) ([]byte, error) {
	if !r.liveBackendsActive() || !peer.Member {
		logsub.Changed(logsub.Ingress, fmt.Sprintf("live-sync-in/%x", peer.Key[:8]), "backend sync request from %x refused: the cluster has not turned live backends on, or the sender is not a member", peer.Key[:4])
		return nil, sfcp.ErrAdmission
	}
	expected := r.expectedFor(peer.Key)
	// One snapshot in flight per gateway: a Need that arrives while it runs
	// is dropped (the snapshot already carries the whole set).
	if (ingress.Digest(expected) != q.Held || len(expected) != q.Count) && !r.snapshotInFlight(peer.Key) {
		go func() {
			session, err := r.syncSession(peer.Key)
			if err != nil {
				return // the report path logs a gateway that cannot be reached
			}
			r.sendSnapshot(session, peer.Key)
		}()
	}
	return json.Marshal(syncAnswer{Schema: 1})
}

// requestSyncs asks each owner whose reports the pool lost (evicted, dropped,
// or listed by a new order and not held) to send them again, at most once per
// needEvery per owner. It never blocks the pass.
func (r *Runtime) requestSyncs() {
	lost := r.livePool.TakeLost()
	if len(lost) == 0 {
		return
	}
	if !r.liveBackendsActive() {
		return
	}
	for _, owner := range r.planAsks(lost, time.Now()) {
		go r.askOwner(owner)
	}
}

// planAsks picks the owners to ask now: one asked less than needEvery ago
// stays lost, so the next pass (woken when the window ends) asks it.
func (r *Runtime) planAsks(lost [][32]byte, now time.Time) (ask [][32]byte) {
	self := r.commandIdentity().Public
	deferred := false
	r.liveBackends.mu.Lock()
	if r.liveBackends.asked == nil {
		r.liveBackends.asked = map[[32]byte]time.Time{}
	}
	for _, owner := range lost {
		if owner == self {
			continue
		}
		if now.Sub(r.liveBackends.asked[owner]) < needEvery {
			r.livePool.MarkLost(owner)
			deferred = true
			continue
		}
		r.liveBackends.asked[owner] = now
		ask = append(ask, owner)
	}
	r.liveBackends.mu.Unlock()
	if deferred {
		time.AfterFunc(needEvery, r.wakeModules)
	}
	return ask
}

func (r *Runtime) askOwner(owner [32]byte) {
	key := fmt.Sprintf("live-sync-need/%x", owner[:8])
	session, err := r.syncSession(owner)
	if err != nil {
		logsub.Changed(logsub.Ingress, key, "cannot ask %x for its backends: %v", owner[:4], err)
		r.askAgain(owner)
		return
	}
	held, count := r.livePool.Held(owner)
	if _, err := r.callSync(session, syncRequest{Schema: 1, Need: true, Held: held, Count: count}); err != nil {
		logsub.Changed(logsub.Ingress, key, "asking %x for its backends failed: %v", owner[:4], err)
		r.askAgain(owner)
		return
	}
	logsub.ClearChanged(logsub.Ingress, key)
}

// askAgain keeps an owner whose ask failed on the lost list (while it is a
// member), so the pass
// after needEvery asks it again. Without it a refusal in the first seconds
// (the owner has not yet seen this gateway as a member) left the owner's
// backends unknown for good.
func (r *Runtime) askAgain(owner [32]byte) {
	if peer, ok := r.Mesh.Peer(sfcp.Identity(owner)); !ok || !peer.Member {
		// The owner left the membership: nothing of it is asked for again,
		// and its entry in the ask table goes.
		r.liveBackends.mu.Lock()
		delete(r.liveBackends.asked, owner)
		r.liveBackends.mu.Unlock()
		return
	}
	r.livePool.MarkLost(owner)
	time.AfterFunc(needEvery, r.wakeModules)
}

// answerBackendSync is receiveBackendSync on a pool and the node's switch.
func answerBackendSync(pool *ingress.LivePool, staged *syncStaging, active bool, peer sfcp.Peer, body []byte) ([]byte, error) {
	refuse := func(format string, args ...any) ([]byte, error) {
		logsub.Changed(logsub.Ingress, fmt.Sprintf("live-sync-in/%x", peer.Key[:8]), "backend sync from %x refused: "+format, append([]any{peer.Key[:4]}, args...)...)
		return nil, sfcp.ErrAdmission
	}
	switch {
	case !active:
		return refuse("the cluster has not turned live backends on")
	case !peer.Member:
		return refuse("the sender is not a member")
	case len(body) > maxBackendSync:
		return refuse("it is %d bytes, over %d", len(body), maxBackendSync)
	}
	var q syncRequest
	if err := json.Unmarshal(body, &q); err != nil || q.Schema != 1 {
		return refuse("it does not decode as schema 1: %v", err)
	}
	if len(q.Items) > sfcp.BackendSyncPage || len(q.Items) == 0 && !q.Probe && q.Snapshot == nil {
		return refuse("it holds %d items (1..%d)", len(q.Items), sfcp.BackendSyncPage)
	}
	if q.Snapshot != nil && (q.Snapshot.Pages < 1 || q.Snapshot.Pages > maxSnapshotPages || q.Snapshot.Page < 0 || q.Snapshot.Page >= q.Snapshot.Pages) {
		return refuse("snapshot page %d of %d is outside 1..%d pages", q.Snapshot.Page, q.Snapshot.Pages, maxSnapshotPages)
	}
	logsub.ClearChanged(logsub.Ingress, fmt.Sprintf("live-sync-in/%x", peer.Key[:8]))
	a := syncAnswer{Schema: 1, Results: make([]syncResult, len(q.Items))}
	if q.Snapshot != nil {
		// The pool keeps serving what it has until every page is in; then the
		// whole set replaces what it held of this owner at once.
		for n := range q.Items {
			q.Items[n].Owner = peer.Key
		}
		if all, complete := staged.add(peer.Key, *q.Snapshot, q.Items, time.Now()); complete {
			if ingress.Digest(all) != q.Snapshot.Digest {
				// The pages are not the set the owner described (pages of two
				// sets, or damage): keep what the pool holds.
				logsub.Changed(logsub.Ingress, fmt.Sprintf("live-sync-in/%x", peer.Key[:8]), "snapshot %d from %x did not hash to the set it announced: discarded, the pool is unchanged", q.Snapshot.ID, peer.Key[:4])
				a.Held, a.Count = pool.Held(peer.Key)
				return json.Marshal(a)
			}
			verdicts, dropped := pool.ReplaceOwner(peer.Key, q.Snapshot.BaseEpoch, q.Snapshot.BaseSeq, all)
			for _, v := range verdicts {
				if v == ingress.Refused {
					logsub.Changed(logsub.Ingress, fmt.Sprintf("live-report-in/%x", peer.Key[:8]), "a snapshot from %x had reports the pool refused", peer.Key[:4])
				}
			}
			a.Applied, a.Dropped = true, dropped
		}
		a.Held, a.Count = pool.Held(peer.Key)
		return json.Marshal(a)
	}
	for n, report := range q.Items {
		report.Owner = peer.Key
		v, why := pool.Offer(report)
		a.Results[n] = syncResult{Verdict: v, Reason: why}
		if v == ingress.Refused {
			noteRefusedReport(peer.Key, why, report)
		}
	}
	a.Held, a.Count = pool.Held(peer.Key)
	return json.Marshal(a)
}

// noteRefusedReport logs why a gateway refused a report, once per change of
// reason: the owner sends a refused report again with backoff, and different
// reports refused for the same reason must not each write a line. Which
// report it was goes to the debug log only.
func noteRefusedReport(peer [32]byte, why string, report ingress.BackendReport) {
	logsub.Changed(logsub.Ingress, fmt.Sprintf("live-report-in/%x", peer[:8]), "backend reports from %x are refused: %s", peer[:4], why)
	logsub.Debugf(logsub.Ingress, "backend report from %x refused: %s (%s task %s generation %d)", peer[:4], why, report.Key, report.Task, report.Generation)
}

// syncBackend sends one report through backend-sync. It returns an error for
// anything the sender must send again (the gateway refused it, or the call
// failed), and nil for accepted, stale (the gateway already holds a newer one)
// and parked (held until Raft's order lists it).
func (r *Runtime) syncBackend(ctx context.Context, session *sfcp.Session, report ingress.BackendReport) error {
	raw, err := json.Marshal(syncRequest{Schema: 1, Items: []ingress.BackendReport{report}})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, backendReportTimeout)
	defer cancel()
	reply, err := session.CallBackendSync(callCtx, raw)
	if err != nil {
		return fmt.Errorf("the gateway did not answer the sync: %w", err)
	}
	var a syncAnswer
	if err = json.Unmarshal(reply, &a); err != nil || a.Schema != 1 || len(a.Results) != 1 {
		return errors.New("the gateway's answer to the sync is not understood")
	}
	return verdictError(a.Results[0])
}

// errReportParked is a report the gateway stored before Raft's order lists it.
// The owner does not count it as delivered: the gateway drops a parked report
// the order does not list, so it is offered again with the retry backoff until
// the gateway says accepted.
var errReportParked = errors.New("the gateway holds the report parked, until Raft's order lists it")

// verdictError is what the owner does with the gateway's verdict: accepted,
// stale (the gateway already holds a newer report) and superseded (Raft's
// order moved past the generation) are final, parked and
// refused are sent again.
func verdictError(res syncResult) error {
	switch res.Verdict {
	case ingress.Accepted, ingress.Stale, ingress.Superseded:
		return nil
	case ingress.Parked:
		return errReportParked
	case ingress.Refused:
		return fmt.Errorf("the gateway refused the report: %s", res.Reason)
	}
	return fmt.Errorf("the gateway's verdict %q is not understood", res.Verdict)
}

// canSync is whether session's peer takes backend-sync: this node knows it
// and the peer announced it.
func canSync(session *sfcp.Session) bool {
	return session.Supports(sfcp.BackendSync, sfcp.KindRequest)
}

// expectedFor is what this node means the gateway to hold of it: every backend
// it reported there and is not gone, also one that has not arrived (failed) or
// is parked: a snapshot is a retry too and must not drop what is still pending.
func (r *Runtime) expectedFor(gateway [32]byte) []ingress.BackendReport {
	var out []ingress.BackendReport
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	for k, e := range r.liveBackends.sent {
		if k.gateway == gateway && !e.gone {
			out = append(out, ingress.BackendReport{Key: k.key, Service: k.service, Task: k.task, Generation: k.generation, Backend: e.spec})
		}
	}
	return out
}

// verifyGateways compares, once a minute per gateway, what the gateway says it
// holds of this node with what this node meant to send, and sends a snapshot
// of its whole set when they differ: a report the gateway lost without a
// session change (evicted, dropped when the order was read) is found without
// restarting either node. It never blocks the pass: the call runs on its own.
func (r *Runtime) verifyGateways() {
	if !r.liveBackendsActive() {
		return
	}
	now := time.Now()
	self := r.commandIdentity().Public
	var due [][32]byte
	r.liveBackends.mu.Lock()
	seen := map[[32]byte]bool{}
	for k, e := range r.liveBackends.sent {
		if k.gateway == self || e.failed || seen[k.gateway] {
			continue
		}
		seen[k.gateway] = true
		if now.Sub(r.liveBackends.checked[k.gateway]) >= probeEvery {
			if r.liveBackends.checked == nil {
				r.liveBackends.checked = map[[32]byte]time.Time{}
			}
			r.liveBackends.checked[k.gateway] = now
			due = append(due, k.gateway)
		}
	}
	r.liveBackends.mu.Unlock()
	for _, g := range due {
		go r.verifyGateway(g)
	}
}

func (r *Runtime) verifyGateway(gateway [32]byte) {
	key := fmt.Sprintf("live-sync-out/%x", gateway[:8])
	session, err := r.syncSession(gateway)
	if err != nil {
		return // the report path logs a gateway that cannot be reached
	}
	expected := r.expectedFor(gateway)
	a, err := r.callSync(session, syncRequest{Schema: 1, Probe: true})
	if err != nil {
		logsub.Changed(logsub.Ingress, key, "the probe of gateway %x failed: %v", gateway[:4], err)
		return
	}
	if want := ingress.Digest(expected); a.Held == want && a.Count == len(expected) {
		logsub.ClearChanged(logsub.Ingress, key)
		return
	}
	logsub.Changed(logsub.Ingress, key, "gateway %x holds %d reports of this node, %d expected: sending a snapshot", gateway[:4], a.Count, len(expected))
	r.sendSnapshot(session, gateway)
}

// syncSession is a session to a gateway that takes backend-sync.
func (r *Runtime) syncSession(gateway [32]byte) (*sfcp.Session, error) {
	peer, ok := r.Mesh.Peer(sfcp.Identity(gateway))
	if !ok || !peer.Member {
		return nil, errors.New("the gateway is not a member")
	}
	ctx, cancel := context.WithTimeout(r.ctx, backendReportTimeout)
	defer cancel()
	session, err := r.Mesh.Dial(ctx, peer)
	if err != nil {
		return nil, err
	}
	if !canSync(session) {
		return nil, errors.New("the gateway does not take backend-sync")
	}
	return session, nil
}

func (r *Runtime) callSync(session *sfcp.Session, q syncRequest) (syncAnswer, error) {
	var a syncAnswer
	raw, err := json.Marshal(q)
	if err != nil {
		return a, err
	}
	ctx, cancel := context.WithTimeout(r.ctx, backendReportTimeout)
	defer cancel()
	reply, err := session.CallBackendSync(ctx, raw)
	if err != nil {
		return a, err
	}
	if err = json.Unmarshal(reply, &a); err != nil || a.Schema != 1 {
		return a, errors.New("the gateway's answer is not understood")
	}
	return a, nil
}

func (r *Runtime) snapshotInFlight(gateway [32]byte) bool {
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	return r.liveBackends.snapshotting[gateway]
}

// beginSnapshot marks a snapshot to gateway as running; false if one already is.
func (r *Runtime) beginSnapshot(gateway [32]byte) bool {
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	if r.liveBackends.snapshotting[gateway] {
		return false
	}
	if r.liveBackends.snapshotting == nil {
		r.liveBackends.snapshotting = map[[32]byte]bool{}
	}
	r.liveBackends.snapshotting[gateway] = true
	return true
}

func (r *Runtime) endSnapshot(gateway [32]byte) {
	r.liveBackends.mu.Lock()
	delete(r.liveBackends.snapshotting, gateway)
	r.liveBackends.mu.Unlock()
}

// sendSnapshot sends the whole expected set to the gateway in pages, at most
// once every resyncEvery. The gateway applies it when the last page is in.
func (r *Runtime) sendSnapshot(session *sfcp.Session, gateway [32]byte) {
	key := fmt.Sprintf("live-sync-out/%x", gateway[:8])
	if !r.beginSnapshot(gateway) {
		return
	}
	defer r.endSnapshot(gateway)
	r.liveBackends.mu.Lock()
	if r.liveBackends.resynced == nil {
		r.liveBackends.resynced = map[[32]byte]time.Time{}
	}
	if time.Since(r.liveBackends.resynced[gateway]) < resyncEvery {
		r.liveBackends.mu.Unlock()
		return
	}
	r.liveBackends.resynced[gateway] = time.Now()
	r.liveBackends.mu.Unlock()
	// No report is delivered to this gateway while the snapshot is read and
	// sent: one in flight is either in expected or waits for the last page.
	lock := r.liveBackends.gateway(gateway)
	lock.Lock()
	defer lock.Unlock()
	expected := r.expectedFor(gateway)
	self := r.commandIdentity().Public
	for n := range expected {
		expected[n].Owner = self
		expected[n].Epoch, expected[n].Seq = r.liveBackends.next()
	}
	pages := max(1, (len(expected)+sfcp.BackendSyncPage-1)/sfcp.BackendSyncPage)
	if pages > maxSnapshotPages {
		// A truncated snapshot would make the gateway drop live backends, so
		// none is sent; each report still goes through per-entry sync.
		logsub.Changed(logsub.Ingress, key, "this node has %d backends for gateway %x, over the %d a snapshot can carry: no snapshot is sent, reports go one by one", len(expected), gateway[:4], maxSnapshotPages*sfcp.BackendSyncPage)
		return
	}
	digest := ingress.Digest(expected)
	id, _ := r.liveBackends.next()
	baseEpoch, baseSeq := r.liveBackends.next()
	for page := 0; page < pages; page++ {
		items := expected[min(len(expected), page*sfcp.BackendSyncPage):min(len(expected), (page+1)*sfcp.BackendSyncPage)]
		a, err := r.callSync(session, syncRequest{Schema: 1, Items: items, Snapshot: &syncSnapshot{ID: id, Page: page, Pages: pages, Digest: digest, BaseEpoch: baseEpoch, BaseSeq: baseSeq}})
		if err != nil {
			logsub.Changed(logsub.Ingress, key, "the snapshot for gateway %x failed at page %d of %d: %v", gateway[:4], page+1, pages, err)
			r.liveBackends.mu.Lock()
			delete(r.liveBackends.checked, gateway) // look again at the next pass
			r.liveBackends.mu.Unlock()
			return
		}
		if a.Applied {
			logsub.Infof(logsub.Ingress, "gateway %x now holds the %d reports of this node (%d it held and this node does not have were dropped)", gateway[:4], len(expected), a.Dropped)
		}
	}
}
