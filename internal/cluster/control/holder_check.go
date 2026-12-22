// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// A voter that leaves (removal, force removal, demotion) takes its copy of every
// per-node sealed secret with it. Raft keeps no list of who holds what, so the
// operation carries the remaining voters' signed holder receipts and the reducer
// counts them against what the committed state says each should hold
// (devel/next-version/per-node-sealing-removal.md).
const (
	// HolderFloor refuses a planned removal that would leave a secret under the
	// holder floor.
	HolderFloor = "HOLDER_FLOOR"
	// HolderLost refuses a removal that would leave a secret no live node holds,
	// unless the admin accepts the exact loss.
	HolderLost = "HOLDER_LOST"
)

// The kinds of per-node sealed items a voter holds, in the words receipts use.
const (
	HolderVault      = "vault-value"
	HolderCredential = "credential"
	HolderProvider   = "provider"
)

// HolderEvidence rides on a removal or demotion: the receipts the leader
// collected and, for a force removal that loses secrets, the exact counts the
// admin accepts losing.
type HolderEvidence struct {
	Receipts   []nodeseal.HolderReceipt `json:",omitempty"`
	AcceptLoss map[string]int           `json:",omitempty"`
	// Unchecked names the kinds of per-node secrets this check does not cover
	// yet, so that a removal reply says so (certificate keys until their
	// receipts exist). The reducer ignores it.
	Unchecked []string `json:",omitempty"`
}

// HolderUncheckedCertKeys is what every removal reply says until the
// certificate-key receipts exist.
const HolderUncheckedCertKeys = "cert-key"

// maxHolderReceipts bounds the evidence of one operation: a receipt for each
// kind from each of a generous number of voters.
const maxHolderReceipts = 64

func (e *HolderEvidence) valid() bool {
	if e == nil {
		return true
	}
	if len(e.Receipts) > maxHolderReceipts || len(e.AcceptLoss) > 8 || len(e.Unchecked) > 8 {
		return false
	}
	for kind, n := range e.AcceptLoss {
		if kind == "" || len(kind) > 32 || n <= 0 {
			return false
		}
	}
	return true
}

// holderCandidates are the voters other than target that published a seal key,
// in key order: the nodes that should hold every voter-held secret once target
// is gone.
func (p Policy) holderCandidates(s state.State, members membership.Directory, target string) [][32]byte {
	var candidates [][32]byte
	for _, e := range members.Entries {
		if e.Peer.ID == target {
			continue
		}
		k, err := identity.ParseKey(e.CurrentPeer().Key)
		if err != nil || !members.VoterKey(k) {
			continue
		}
		if _, has := p.NodeSealKey(s, k); has {
			candidates = append(candidates, k)
		}
	}
	slices.SortFunc(candidates, func(a, b [32]byte) int { return strings.Compare(string(a[:]), string(b[:])) })
	return candidates
}

// holderItems lists what every candidate should hold: the published vault
// values and verifiers, the user credential records and the provider accounts'
// keys, each with the digest of its payload.
func (p Policy) holderItems(s state.State, candidates [][32]byte) ([]nodeseal.Needed, error) {
	var out []nodeseal.Needed
	add := func(kind, id string, digest [32]byte) {
		out = append(out, nodeseal.Needed{Kind: kind, Entry: nodeseal.Entry{ID: id, Digest: digest}, Candidates: candidates})
	}
	v, err := p.Vault(s)
	if err != nil {
		return nil, err
	}
	for realm, tree := range v.Trees {
		for _, h := range tree.BuiltinHoldings() {
			add(HolderVault, realm+"/"+fmt.Sprintf("%s/%s/%d", h.Kind, h.Object, h.Revision), h.Digest)
		}
	}
	for key, o := range s.Objects(CredentialsKey + "/") {
		if !o.Present {
			continue
		}
		id := strings.TrimPrefix(key, CredentialsKey+"/")
		r, found, err := p.BuiltinCredential(s, id)
		if err != nil {
			return nil, err
		}
		if found {
			add(HolderCredential, id, r.Digest)
		}
	}
	accounts, err := p.ProviderAccounts(s)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts.Accounts {
		add(HolderProvider, hex.EncodeToString(a.Credential.KeyID[:]), a.Credential.Digest)
	}
	return out, nil
}

// HolderNeeds is what the remaining voters should hold once target is gone
// (the leader asks it to know which receipts to collect).
func (p Policy) HolderNeeds(s state.State, members membership.Directory, target string) ([]nodeseal.Needed, error) {
	return p.holderItems(s, p.holderCandidates(s, members, target))
}

// holderGate decides whether the voter target may leave. forced is a force
// removal (a dead node: below the floor is allowed while every secret still has
// a live holder, or the admin accepts exactly the loss). A target that is not a
// voter holds nothing of these kinds and always passes. The refusal words are
// fixed: a code, the kinds and counts.
func (p Policy) holderGate(s state.State, members membership.Directory, target string, forced bool, ev *HolderEvidence, at int64) (map[string][]byte, state.Code) {
	if !ev.valid() {
		return nil, state.Invalid
	}
	entry, found := members.Entry(target)
	if !found {
		return nil, state.Applied
	}
	if key, err := identity.ParseKey(entry.CurrentPeer().Key); err != nil || !members.VoterKey(key) {
		return nil, state.Applied
	}
	needs, err := p.HolderNeeds(s, members, target)
	if err != nil {
		return nil, state.Invalid
	}
	return p.holderDecide(needs, target, forced, ev, at)
}

// holderDecide counts the evidence against needs; see holderGate.
func (p Policy) holderDecide(needs []nodeseal.Needed, target string, forced bool, ev *HolderEvidence, at int64) (map[string][]byte, state.Code) {
	if !ev.valid() {
		return nil, state.Invalid
	}
	if len(needs) == 0 {
		return nil, state.Applied
	}
	var receipts []nodeseal.HolderReceipt
	var accept map[string]int
	if ev != nil {
		receipts, accept = ev.Receipts, ev.AcceptLoss
	}
	rep := nodeseal.Evaluate(p.Cluster, target, at, needs, receipts)
	describe := func(m map[string]int) string {
		kinds := make([]string, 0, len(m))
		for k := range m {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)
		parts := make([]string, len(kinds))
		for i, k := range kinds {
			parts[i] = fmt.Sprintf("%s=%d", k, m[k])
		}
		return strings.Join(parts, ", ")
	}
	if !forced {
		if len(rep.Lost) > 0 || len(rep.Under) > 0 {
			under := rep.Under
			if len(under) == 0 {
				under = rep.Lost
			}
			return state.RefuseCode(HolderFloor, "the node holds secrets that would fall under the holder floor: "+describe(under))
		}
		return nil, state.Applied
	}
	if len(rep.Lost) == 0 {
		return nil, state.Applied
	}
	if len(accept) != len(rep.Lost) {
		return state.RefuseCode(HolderLost, "secrets no live node holds: "+describe(rep.Lost))
	}
	for k, n := range rep.Lost {
		if accept[k] != n {
			return state.RefuseCode(HolderLost, "secrets no live node holds: "+describe(rep.Lost))
		}
	}
	return nil, state.Applied
}
