// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jay94ks/seafield/internal/logsub"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// builtinFillsPerTick bounds how many missing values one tick fills in.
const builtinFillsPerTick = 8

// serveBuiltinFetch gives a current voter the sealed value of a published
// builtin revision this voter holds. The value stays sealed.
func (r *Runtime) serveBuiltinFetch(ctx context.Context, caller [32]byte, q builtinFetch) ([]byte, error) {
	r.life.RLock()
	defer r.life.RUnlock()
	if r.closed || r.reports == nil || r.vault.builtin == nil {
		return nil, sfcp.ErrAdmission
	}
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, sfcp.ErrAdmission
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil || !members.VoterKey(caller) || !members.VoterKey(r.commandIdentity().Public) {
		return nil, sfcp.ErrAdmission
	}
	vault, err := r.controlPolicy.Vault(view.State)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	tree, ok := vault.Trees[q.Realm]
	if !ok || !slices.ContainsFunc(tree.BuiltinHoldings(), func(h secrets.BuiltinHolding) bool { return h.Digest == q.Digest }) {
		return nil, sfcp.ErrAdmission
	}
	v, err := r.vault.builtin.Get(q.Digest)
	if err != nil || v.Realm != q.Realm {
		return nil, sfcp.ErrAdmission
	}
	// The holder answers only a voter of its own committed view, with the data
	// key sealed to that voter's published seal key.
	keys, err := r.vaultKeyView(view)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	node, _, err := r.vaultKeyNode(&keys)
	if err != nil {
		return nil, sfcp.ErrAdmission
	}
	box, err := node.Offer(caller, vaultKeyItem(q.Digest))
	if err != nil {
		logsub.Changed(logsub.Vault, "vault-value-fetch-refused", "a vault value request from %s was refused: %v", nodeseal.Fingerprint(caller), err)
		return nil, sfcp.ErrAdmission
	}
	return json.Marshal(builtinValueReply{Schema: 1, Value: &v, Box: box})
}

// advanceBuiltinVault keeps the builtin values on exactly the current voters:
// a voter fills in published revisions it lacks from a holder and reports
// itself as a holder; every voter deletes values nothing can read any more;
// a node that stopped being a voter deletes them all.
func (r *Runtime) advanceBuiltinVault(ctx context.Context) {
	if r.historicalOwner || r.reports == nil || r.vault.builtin == nil || time.Since(r.vault.upkeepAt) < 30*time.Second {
		return
	}
	r.vault.upkeepAt = time.Now()
	self := r.commandIdentity().Public
	// Taken before any state is read: a value stored after it (a write
	// replicated meanwhile, already receipted) is never deleted this tick.
	mark := r.vault.builtin.Mark()
	_, local, err := r.members(ctx, false)
	if err != nil {
		r.noteBuiltinUpkeep("local members: %v", err)
		return
	}
	if !local.VoterKey(self) {
		if certificateNonVoter(local, self) {
			if n, err := r.vault.builtin.Retain(nil, mark); err != nil {
				r.noteBuiltinUpkeep("not a voter; delete local values: %v", err)
			} else if n > 0 {
				logsub.Infof(logsub.Vault, "builtin vault: not a voter; deleted %d local values", n)
			}
		}
		return
	}
	// Deleting and reporting use the quorum view, never a lagging local one.
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil {
		r.noteBuiltinUpkeep("quorum view: %v", err)
		return
	}
	if view.Local {
		r.noteBuiltinUpkeep("quorum view unavailable (local view only)")
		return
	}
	members, err := r.controlPolicy.Members(view.State)
	if err != nil {
		r.noteBuiltinUpkeep("members: %v", err)
		return
	}
	if !members.VoterKey(self) {
		r.noteBuiltinUpkeep("not a voter in the quorum view yet")
		return
	}
	vault, err := r.controlPolicy.Vault(view.State)
	if err != nil {
		r.noteBuiltinUpkeep("vault: %v", err)
		return
	}
	keep := map[[32]byte]bool{}
	fills, missing := 0, 0
	for realm, tree := range vault.Trees {
		for _, h := range tree.BuiltinHoldings() {
			keep[h.Digest] = true
			_, boxed := r.vault.builtin.Box(h.Digest)
			if r.vault.builtin.Has(h.Digest) && boxed {
				continue
			}
			if fills >= builtinFillsPerTick {
				missing++
				continue
			}
			fills++
			if !r.fillBuiltin(ctx, view, members, realm, h) {
				missing++
			}
		}
		// A value of a write still on its way to Raft is kept too.
		for _, w := range tree.Writes() {
			if w.Writer.Builtin() && w.Status() == "StoredUnreferenced" && w.Observation != nil {
				keep[w.Observation.Digest] = true
			}
			if w.Writer.Builtin() && (w.Status() == "Dispatched" || w.Status() == "Unknown") {
				if v, err := r.vault.builtin.ForWrite(secrets.BuiltinWriteKey(r.controlPolicy.Cluster, realm, w)); err == nil {
					keep[v.Digest()] = true
				}
			}
		}
	}
	if missing > 0 {
		logsub.Changed(logsub.Vault, "vault-value-missing", "%d builtin value(s) this voter should hold could not be fetched from a holder yet", missing)
	} else {
		logsub.ClearChanged(logsub.Vault, "vault-value-missing")
	}
	n, err := r.vault.builtin.Retain(keep, mark)
	if err != nil {
		r.noteBuiltinUpkeep("delete unread values: %v", err)
		return
	}
	if n > 0 {
		logsub.Infof(logsub.Vault, "builtin vault: deleted %d local values nothing reads", n)
	}
	r.noteBuiltinUpkeep("")
	// The counts (never values) show from outside whether this voter holds
	// what the others hold; logged when they change.
	if count, err := r.vault.builtin.Count(); err == nil {
		counts := fmt.Sprintf("%d local values; %d revisions still readable", count, len(keep))
		if counts != r.vault.upkeepCounts {
			r.vault.upkeepCounts = counts
			logsub.Infof(logsub.Vault, "builtin vault: %s", counts)
		}
	}
}

// noteBuiltinUpkeep logs why upkeep stopped early, once per distinct reason,
// and once when it runs through again. Reasons never carry values.
func (r *Runtime) noteBuiltinUpkeep(format string, args ...any) {
	reason := ""
	if format != "" {
		reason = fmt.Sprintf(format, args...)
	}
	if reason == r.vault.upkeepWhy {
		return
	}
	previous := r.vault.upkeepWhy
	r.vault.upkeepWhy = reason
	if reason == "" {
		logsub.Infof(logsub.Vault, "builtin vault: upkeep runs again (was: %s)", previous)
		return
	}
	logsub.Infof(logsub.Vault, "builtin vault: upkeep stopped: %s", reason)
}

// fillBuiltin copies the sealed value of h from a holder voter, checking that
// it is exactly the published revision.
func (r *Runtime) fillBuiltin(ctx context.Context, view cluster.View, members membership.Directory, realm string, h secrets.BuiltinHolding) bool {
	body, _ := json.Marshal(builtinValueRequest{Schema: 1, Fetch: &builtinFetch{Realm: realm, Digest: h.Digest}})
	for _, peer := range r.voterPeers(members) {
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		raw, err := r.callVaultValue(call, peer, body)
		cancel()
		if err != nil {
			continue
		}
		reply, err := schema.Decode[builtinValueReply](raw)
		if err != nil || reply.Value == nil {
			continue
		}
		v := *reply.Value
		if v.Digest() != h.Digest || v.Cluster != r.controlPolicy.Cluster || v.Realm != realm || v.Kind != h.Kind || v.Object != h.Object || v.Revision != h.Revision {
			continue
		}
		keys, err := r.vaultKeyView(view)
		if err != nil {
			return false
		}
		node, box, err := r.vaultKeyNode(&keys)
		if err == nil {
			err = node.Accept([32]byte(peer.Key), vaultKeyItem(v.Digest()), reply.Box, builtinKeyCheck(v))
		}
		if err != nil {
			continue
		}
		if err = r.vault.builtin.PutWithBox("held/"+v.StoreKey(), v, *box); err != nil {
			logsub.Warnf(logsub.Vault, "builtin vault: cannot store %s %s/%d: %v", realm, h.Object, h.Revision, err)
			return false
		}
		return true
	}
	return false
}
