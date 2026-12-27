// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/secrets"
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
	// HolderCertKey is the data key of a certificate: held by the voters and by
	// every ingress or registry node the committed state lets open it.
	HolderCertKey = "cert-key"
)

// HolderEvidence rides on a removal or demotion: the receipts the leader
// collected and, for a force removal that loses secrets, the exact counts the
// admin accepts losing.
type HolderEvidence struct {
	Receipts   []nodeseal.HolderReceipt `json:",omitempty"`
	AcceptLoss map[string]int           `json:",omitempty"`
}

// maxHolderReceipts bounds the evidence of one operation: a receipt for each of
// the four kinds from each of 128 nodes (voters, and the gateway and registry
// nodes that hold certificate keys). A receipt is a few hundred bytes.
const maxHolderReceipts = 4 * 128

func (e *HolderEvidence) valid() bool {
	if e == nil {
		return true
	}
	if len(e.Receipts) > maxHolderReceipts || len(e.AcceptLoss) > 8 {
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

// VaultHolderID is the id a builtin value revision has in a holder receipt and
// in a lost mark.
func VaultHolderID(realm string, kind secrets.WriteKind, object string, revision uint64) string {
	return realm + "/" + fmt.Sprintf("%s/%s/%d", kind, object, revision)
}

// holderItems lists what every candidate should hold: the published vault
// values and verifiers, the user credential records and the provider accounts'
// keys, each with the digest of its payload, and the data key of every
// certificate record, held by that record's own holders.
func (p Policy) holderItems(s state.State, members membership.Directory, target string, candidates [][32]byte) ([]nodeseal.Needed, error) {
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
			add(HolderVault, VaultHolderID(realm, h.Kind, h.Object, h.Revision), h.Digest)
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
	certs, err := p.certKeyNeeds(s, members, target)
	if err != nil {
		return nil, err
	}
	return append(out, certs...), nil
}

// certKeyNeeds lists one item per certificate record, held by the nodes of
// Policy.CertificateKeyHolder other than target that published a seal key
// (MemberIngressDomainCertV1 is baseline in 0.2). The entry names the record,
// not its body: the committed state does not carry the leaf fingerprint, and a
// holder that lacks the body lacks the key too.
func (p Policy) certKeyNeeds(s state.State, members membership.Directory, target string) ([]nodeseal.Needed, error) {
	book, err := p.CertRecords(s)
	if err != nil {
		return nil, err
	}
	var nodes [][32]byte
	for _, e := range members.Entries {
		if e.Peer.ID == target {
			continue
		}
		k, err := identity.ParseKey(e.CurrentPeer().Key)
		if err != nil {
			continue
		}
		if _, has := p.NodeSealKey(s, k); has {
			nodes = append(nodes, k)
		}
	}
	slices.SortFunc(nodes, func(a, b [32]byte) int { return strings.Compare(string(a[:]), string(b[:])) })
	var out []nodeseal.Needed
	for _, rec := range book.Records {
		var holders [][32]byte
		for _, k := range nodes {
			if p.CertificateKeyHolder(s, k, rec, true) {
				holders = append(holders, k)
			}
		}
		if len(holders) == 0 {
			continue
		}
		out = append(out, nodeseal.Needed{Kind: HolderCertKey, Entry: nodeseal.Entry{ID: rec.ID.String(), Digest: certKeyNeedDigest(rec.ID)}, Candidates: holders})
	}
	return out, nil
}

// CertKeyNeedDigest is certKeyNeedDigest for a reader that asks whether the key
// of a record was marked lost.
func CertKeyNeedDigest(id certstore.CertID) [32]byte { return certKeyNeedDigest(id) }

// certKeyNeedDigest is the value both sides compute for a record's entry.
func certKeyNeedDigest(id certstore.CertID) [32]byte {
	return sha256.Sum256([]byte("sfc/cert-key-need/v1\x00" + id.String()))
}

// HolderNeeds is what the remaining voters should hold once target is gone
// (the leader asks it to know which receipts to collect).
func (p Policy) HolderNeeds(s state.State, members membership.Directory, target string) ([]nodeseal.Needed, error) {
	return p.holderItems(s, members, target, p.holderCandidates(s, members, target))
}

// holderGate decides whether the voter target may leave. forced is a force
// removal (a dead node: below the floor is allowed while every secret still has
// a live holder, or the admin accepts exactly the loss). A target that is not a
// voter holds nothing of these kinds and always passes. The refusal words are
// fixed: a code, the kinds and counts.
func (p Policy) holderGate(s state.State, members membership.Directory, target string, forced bool, ev *HolderEvidence, at int64) (map[string][]byte, state.Code) {
	_, w, code := p.holderGateLost(s, members, target, forced, ev, at)
	return w, code
}

// holderGateLost is holderGate that also names the secrets a force removal
// accepted losing, for the removal's own entry to mark.
func (p Policy) holderGateLost(s state.State, members membership.Directory, target string, forced bool, ev *HolderEvidence, at int64) ([]membership.LostSecret, map[string][]byte, state.Code) {
	if !ev.valid() {
		return nil, nil, state.Invalid
	}
	entry, found := members.Entry(target)
	if !found {
		return nil, nil, state.Applied
	}
	if key, err := identity.ParseKey(entry.CurrentPeer().Key); err != nil || !members.VoterKey(key) {
		return nil, nil, state.Applied
	}
	needs, err := p.HolderNeeds(s, members, target)
	if err != nil {
		return nil, nil, state.Invalid
	}
	return p.holderJudge(needs, target, forced, ev, at)
}

// holderDecide counts the evidence against needs; see holderGate.
func (p Policy) holderDecide(needs []nodeseal.Needed, target string, forced bool, ev *HolderEvidence, at int64) (map[string][]byte, state.Code) {
	_, w, code := p.holderJudge(needs, target, forced, ev, at)
	return w, code
}

// holderJudge is holderDecide that also returns the items a force removal
// accepted losing: the same list the administrator's counts were checked
// against.
func (p Policy) holderJudge(needs []nodeseal.Needed, target string, forced bool, ev *HolderEvidence, at int64) ([]membership.LostSecret, map[string][]byte, state.Code) {
	if !ev.valid() {
		return nil, nil, state.Invalid
	}
	if len(needs) == 0 {
		return nil, nil, state.Applied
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
			w, code := state.RefuseCode(HolderFloor, "the node holds secrets that would fall under the holder floor: "+describe(under))
			return nil, w, code
		}
		return nil, nil, state.Applied
	}
	if len(rep.Lost) == 0 {
		return nil, nil, state.Applied
	}
	refuse := func() ([]membership.LostSecret, map[string][]byte, state.Code) {
		w, code := state.RefuseCode(HolderLost, "secrets no live node holds: "+describe(rep.Lost))
		return nil, w, code
	}
	if len(accept) != len(rep.Lost) {
		return refuse()
	}
	for k, n := range rep.Lost {
		if accept[k] != n {
			return refuse()
		}
	}
	lost := make([]membership.LostSecret, len(rep.LostItems))
	for i, it := range rep.LostItems {
		lost[i] = membership.LostSecret{Kind: it.Kind, ID: it.ID, Digest: it.Digest}
	}
	return lost, nil, state.Applied
}
