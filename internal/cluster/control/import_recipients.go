// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// ImportRecipient is one voter of the importing cluster: its identity key, the
// seal public key it published and the report it signed when it published it.
type ImportRecipient struct {
	Key, Seal [32]byte
	Report    NodeSealReport
}

// ImportRecipients is what an old cluster's export is sealed to: one box per
// voter, each to that voter's own seal key. It holds public keys only, and no
// key of the cluster exists that could open all of them. Epoch is the import
// window's counter (a key shown for an earlier opening never comes back).
type ImportRecipients struct {
	Schema  uint8
	Cluster [32]byte
	Epoch   uint64
	Voters  []ImportRecipient
}

// ErrImportRecipients is every refusal of a recipients document.
var ErrImportRecipients = errors.New("control: invalid import recipients")

// Fingerprint covers the cluster, the epoch and every voter's keys, so the
// operator who compares it between the new cluster's screen and the exporter
// pins the whole document. Entries are ordered by identity key.
func (r ImportRecipients) Fingerprint() string {
	h := sha256.New()
	h.Write([]byte("sfc-import-recipients-1\x00"))
	h.Write(r.Cluster[:])
	var epoch [8]byte
	for i := range epoch {
		epoch[i] = byte(r.Epoch >> (56 - 8*i))
	}
	h.Write(epoch[:])
	voters := slices.Clone(r.Voters)
	slices.SortFunc(voters, func(a, b ImportRecipient) int { return slices.Compare(a.Key[:], b.Key[:]) })
	for _, v := range voters {
		h.Write(v.Key[:])
		h.Write(v.Seal[:])
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// Verify checks what an exporter can check on its own: a non-empty document
// of one cluster whose voters are distinct, each seal key authorized by its
// node's signed report for this cluster. Whether those nodes are the new
// cluster's voters is what the fingerprint the operator compared says.
func (r ImportRecipients) Verify() error {
	if r.Schema != 1 || r.Cluster == ([32]byte{}) || r.Epoch == 0 || len(r.Voters) == 0 || len(r.Voters) > maxNodeSeals {
		return ErrImportRecipients
	}
	seen := map[[32]byte]bool{}
	seals := map[[32]byte]bool{}
	for _, v := range r.Voters {
		rep := v.Report
		if v.Key == ([32]byte{}) || v.Seal == ([32]byte{}) || seen[v.Key] || seals[v.Seal] || rep.Schema != 1 || rep.Cluster != r.Cluster || rep.Reporter != v.Key || rep.Seal != v.Seal || !ed25519.Verify(v.Key[:], NodeSealBytes(rep), rep.Signature) {
			return ErrImportRecipients
		}
		seen[v.Key], seals[v.Seal] = true, true
	}
	return nil
}

// MissingVoter names a current voter that has no valid signed seal key: by the
// node's name and its identity key, so an operator can find the node.
type MissingVoter struct {
	Key  [32]byte
	Name string
}

// Quorum is the fewest listed voters a recipients document may have out of
// total current voters: a majority, so an export can still be opened by enough
// of them to keep every item (the importing leader needs its own box).
func Quorum(total int) int { return total/2 + 1 }

// ImportRecipients reads the recipients of the open import window from the
// committed state alone: the current voters whose published seal key has its
// signed report for their current identity key. A voter that rotated its
// identity or seal key and has not published again, or never did, has no valid
// proof: it is returned in missing (named, never listed with an old key). It is
// not a book and writes nothing.
func (p Policy) ImportRecipients(s state.State) (out ImportRecipients, missing []MissingVoter, err error) {
	k, err := p.ImportKey(s)
	if err != nil {
		return ImportRecipients{}, nil, err
	}
	out = ImportRecipients{Schema: 1, Cluster: p.Cluster, Epoch: k.Epoch}
	if !k.Open {
		return out, nil, nil
	}
	current, err := p.Current(s)
	if err != nil {
		return out, nil, err
	}
	members, err := current.Members(s)
	if err != nil {
		return out, nil, err
	}
	var named []namedVoter
	for _, key := range members.SessionIssuers() {
		name := ""
		for _, e := range members.Entries {
			if k, perr := identity.ParseKey(e.CurrentPeer().Key); perr == nil && k == key {
				name = string(e.Peer.ID)
				if e.Peer.Name != "" {
					name = string(e.Peer.Name)
				}
			}
		}
		named = append(named, namedVoter{key, name})
	}
	out.Voters, missing = splitVoters(named, func(key [32]byte) (NodeSealReport, bool) { return p.NodeSealProof(s, key) })
	return out, missing, nil
}

type namedVoter struct {
	Key  [32]byte
	Name string
}

// splitVoters lists, in identity-key order, the voters with a valid proof and
// names the others.
func splitVoters(voters []namedVoter, proof func([32]byte) (NodeSealReport, bool)) (listed []ImportRecipient, missing []MissingVoter) {
	slices.SortFunc(voters, func(a, b namedVoter) int { return slices.Compare(a.Key[:], b.Key[:]) })
	for _, v := range voters {
		report, ok := proof(v.Key)
		if !ok {
			missing = append(missing, MissingVoter{Key: v.Key, Name: v.Name})
			continue
		}
		listed = append(listed, ImportRecipient{Key: v.Key, Seal: report.Seal, Report: report})
	}
	return listed, missing
}

// Enough says whether a document of listed voters out of total is one an
// export may be sealed to: a majority of the voters have a valid proof.
func Enough(listed, total int) bool { return listed > 0 && listed >= Quorum(total) }

// MarshalRecipients is the file `import-recipients show` writes and `cluster
// export` reads.
func MarshalRecipients(r ImportRecipients) ([]byte, error) { return json.Marshal(r) }
