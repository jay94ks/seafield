// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A voter that leaves takes its copy of every per-node sealed secret with it.
// The leader collects the remaining voters' signed holder receipts when it
// plans a removal or demotion; the signed operation carries them and the
// reducer counts them (control.holderGate, per-node-sealing-removal.md).

// holderAsk asks a voter for its receipts for the removal of Target.
type holderAsk struct{ Target string }

// holdsLocally reports whether this node holds the data key box and the sealed
// payload (or the value) of one needed item.
func (r *Runtime) holdsLocally(n nodeseal.Needed) bool {
	store := nodeseal.BoltStore{DB: r.reports}
	switch n.Kind {
	case control.HolderVault:
		if r.vault.builtin == nil {
			return false
		}
		if _, ok := r.vault.builtin.Box(n.Entry.Digest); !ok {
			return false
		}
		_, err := r.vault.builtin.Get(n.Entry.Digest)
		return err == nil
	case control.HolderCredential, control.HolderProvider:
		key := credentialKeyItem(n.Entry.ID)
		if n.Kind == control.HolderProvider {
			key = nodeseal.Item{Kind: providerKeyKind, ID: n.Entry.ID, Revision: 1}
		}
		if _, ok := store.Get(key); !ok {
			return false
		}
		payload, ok := store.Get(payloadItem(key, n.Entry.Digest))
		return ok && sha256.Sum256(payload) == n.Entry.Digest
	}
	return false
}

// holderReceipts are this node's signed receipts for the removal of target, one
// per kind it should hold something of. A kind it lacks too much of gets none.
func (r *Runtime) holderReceipts(view cluster.View, target string, at int64) ([]nodeseal.HolderReceipt, error) {
	if r.Identity == nil || r.reports == nil {
		return nil, nodeseal.ErrNotHolder
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return nil, err
	}
	needs, err := r.controlPolicy.HolderNeeds(view.State, members, target)
	if err != nil {
		return nil, err
	}
	self := r.Identity.Public
	missing := map[string][]string{}
	kinds := map[string]bool{}
	for _, n := range needs {
		if !slices.Contains(n.Candidates, self) {
			continue
		}
		kinds[n.Kind] = true
		if !r.holdsLocally(n) {
			missing[n.Kind] = append(missing[n.Kind], n.Entry.ID)
		}
	}
	var out []nodeseal.HolderReceipt
	for kind := range kinds {
		if len(missing[kind]) > nodeseal.MaxMissing {
			logsub.Changed(logsub.Engine, "holder-receipt-lacking-"+kind, "this node lacks %d %s secrets: no holder receipt for them", len(missing[kind]), kind)
			continue
		}
		logsub.ClearChanged(logsub.Engine, "holder-receipt-lacking-"+kind)
		set := nodeseal.Expected(needs, self, kind, missing[kind])
		out = append(out, nodeseal.SignReceipt(nodeseal.HolderReceipt{Cluster: r.controlPolicy.Cluster, Target: target, Kind: kind, Set: set, Missing: missing[kind], At: at}, r.Identity.Private))
	}
	return out, nil
}

// serveHolderAsk answers a voter of this node's committed view that collects
// receipts for a removal.
func (r *Runtime) serveHolderAsk(ctx context.Context, caller [32]byte, q holderAsk) ([]byte, error) {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local || q.Target == "" || len(q.Target) > 256 {
		return nil, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(caller) || r.Identity == nil || !members.VoterKey(r.Identity.Public) {
		return nil, sfcp.ErrAdmission
	}
	receipts, err := r.holderReceipts(view, q.Target, time.Now().Unix())
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(builtinValueReply{Schema: 1, Receipts: receipts})
}

// holderEvidence is what the leader attaches to the plan of removing target:
// its own receipts and the other voters' that answer in time. nil when the
// target holds nothing that needs evidence.
func (r *Runtime) holderEvidence(ctx context.Context, view cluster.View, target string) (*control.HolderEvidence, error) {
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return nil, err
	}
	if entry, found := members.Entry(target); !found {
		return nil, nil
	} else if key, err := identity.ParseKey(entry.CurrentPeer().Key); err != nil || !members.VoterKey(key) {
		return nil, nil // a node that is no voter holds none of these
	}
	needs, err := r.controlPolicy.HolderNeeds(view.State, members, target)
	if err != nil {
		return nil, err
	}
	ev := &control.HolderEvidence{Unchecked: []string{control.HolderUncheckedCertKeys}}
	if len(needs) == 0 {
		return ev, nil
	}
	at := time.Now().Unix()
	if own, err := r.holderReceipts(view, target, at); err == nil {
		ev.Receipts = append(ev.Receipts, own...)
	} else if !errors.Is(err, nodeseal.ErrNotHolder) {
		return nil, err
	}
	for _, peer := range r.voterPeers(members) {
		if r.Identity != nil && [32]byte(peer.Key) == r.Identity.Public {
			continue
		}
		body, err := json.Marshal(builtinValueRequest{Schema: 1, HolderAsk: &holderAsk{Target: target}})
		if err != nil {
			return nil, err
		}
		call, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := r.callVaultValue(call, peer, body)
		cancel()
		if err != nil {
			continue
		}
		reply, err := schema.Decode[builtinValueReply](raw)
		if err != nil || reply.Schema != 1 {
			continue
		}
		ev.Receipts = append(ev.Receipts, reply.Receipts...)
	}
	return ev, nil
}
