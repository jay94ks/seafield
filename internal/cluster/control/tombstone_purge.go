// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// Every rewrite of a control book deletes the blob parts it no longer uses,
// and a delete leaves a row (Present=false) in the state. Parts are named by
// the digest of their content, so a book that changes every few seconds
// leaves a new row each time; a lab node held 520,000 of them (99.5% of its
// rows) in the radix tree and in the memoized maps built from it.
//
// Nothing reads a part tombstone but as an absent part: a part is never a CAS
// target (only the book root is), creating a part over a tombstone and over
// nothing gives the same row (Revision and Generation are the entry index),
// and readers of a book check Present. So the leader sends
// TombstonePurgeReport, a feature-gated (buildinfo.StateTombstonePurgeV1)
// node report whose reducer computes, from the committed state alone, the
// first TombstonePurgeBatch part tombstones in key order and deletes them
// with the state's purge rule (state.PartKey). Every node computes the same
// set. The command carries no key list.
const (
	TombstonePurgeKey   = "control/tombstone-purge"
	TombstonePurgeBatch = 4096
	// TombstonePurgeBetween is how many part tombstones must be present
	// before the leader sends a purge at all: a handful of leftovers (the
	// books leave a few per rewrite) are not worth a commit, and a small
	// cluster or test never purges. Only the leader decides when to send;
	// the reducer deletes whatever the committed state holds, so this does
	// not touch determinism.
	TombstonePurgeBetween = 1024
)

// TombstonePurgeReport is the leader's request for one batch.
type TombstonePurgeReport struct {
	Schema  uint8
	Cluster [32]byte
	// Node is the member name; Key its current peer key, which signs.
	Node         string
	Key          [32]byte
	RootRevision uint64
	Epoch, At    uint64
	Signature    []byte
}

// TombstonePurgeRecord is the root of the book: how much was purged.
type TombstonePurgeRecord struct {
	Schema        uint8
	Cluster       [32]byte
	Runs, Removed uint64
}

func TombstonePurgeReportBytes(r TombstonePurgeReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-tombstone-purge-report-1\x00"), raw...)
}

func (r TombstonePurgeReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Key[:]), Epoch: r.Epoch, Key: TombstonePurgeKey, Expected: r.RootRevision, Value: string(raw)}
	cmd.Features, _ = buildinfo.NewFeatures(buildinfo.StateTombstonePurgeV1)
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

func (p Policy) tombstonePurgeReport(s state.State, cmd state.Command) (TombstonePurgeReport, error) {
	var r TombstonePurgeReport
	if cmd.Kind != state.ModuleReport || cmd.Key != TombstonePurgeKey || !cmd.Uses(buildinfo.From(buildinfo.StateTombstonePurgeV1)) || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || !validID(r.Node) || r.At == 0 || !ed25519.Verify(r.Key[:], TombstonePurgeReportBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	want, err := r.Command()
	if err != nil || cmd != want {
		return r, ErrCatalog
	}
	d, err := p.Members(s)
	if err != nil {
		return r, err
	}
	entry, ok := d.Entry(r.Node)
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || err != nil || key != r.Key || !d.MemberKey(r.Key) {
		return r, access.ErrDenied
	}
	return r, nil
}

func (p Policy) reduceTombstonePurge(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if _, err := p.tombstonePurgeReport(s, cmd); err != nil {
		return nil, state.Forbidden
	}
	keys := PurgeablePartKeys(s, TombstonePurgeBatch)
	if len(keys) == 0 {
		return state.Refuse("no part tombstone is left")
	}
	record := TombstonePurgeRecord{Schema: 1, Cluster: p.Cluster}
	if o := s.Object(TombstonePurgeKey); o.Present && (json.Unmarshal([]byte(o.Value), &record) != nil || record.Schema != 1 || record.Cluster != p.Cluster) {
		return nil, state.Invalid
	}
	record.Runs++
	record.Removed += uint64(len(keys))
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, state.Invalid
	}
	writes := map[string][]byte{TombstonePurgeKey: raw}
	for _, k := range keys {
		writes[k] = nil
	}
	return writes, state.Applied
}

// admitTombstonePurgePatch admits the part keys of a purge command: each is a
// part tombstone of a control book.
func (p Policy) admitTombstonePurgePatch(s state.State, cmd state.Command, keys []string) bool {
	if _, err := p.tombstonePurgeReport(s, cmd); err != nil {
		return false
	}
	for _, k := range keys {
		if o := s.Object(k); o.Revision == 0 || o.Present || !isCheckpointPartKey(k) {
			return false
		}
	}
	return true
}

var tombstonePurgeBook = Book{
	Key:    TombstonePurgeKey,
	Reduce: Policy.reduceTombstonePurge,
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.tombstonePurgeReport(s, cmd)
		return err
	},
	ReportOnly: true,
}

// tombstonePurgeV1Roots is the set of book roots whose part tombstones
// state-tombstone-purge-v1 purges. It is a frozen literal, not the book
// registry of the running build: every node must compute the same set for the
// same committed command, so a book registered by a later build joins only
// through a new feature version.
var tombstonePurgeV1Roots = map[string]bool{
	"control/access":                  true,
	"control/apps":                    true,
	"control/backup-stores":           true,
	"control/certificates":            true,
	"control/checker-lifecycle":       true,
	"control/cluster-backups":         true,
	"control/credentials":             true,
	"control/diagnostics-read":        true,
	"control/dns-records":             true,
	"control/dns-upstreams":           true,
	"control/egress":                  true,
	"control/external-registries":     true,
	"control/firewall":                true,
	"control/image-builds":            true,
	"control/image-cache":             true,
	"control/image-merge":             true,
	"control/ingress-applied":         true,
	"control/ingress-management":      true,
	"control/ingress-tree":            true,
	"control/members":                 true,
	"control/node-cleanups":           true,
	"control/node-shell":              true,
	"control/node-storage":            true,
	"control/owned-vps":               true,
	"control/provider-accounts":       true,
	"control/raft-maintenance":        true,
	"control/registries":              true,
	"control/registry-maintenance":    true,
	"control/resources":               true,
	"control/root-grants":             true,
	"control/tenant-registry-sources": true,
	"control/tunnel-reconnects":       true,
	"control/vault":                   true,
	"control/volume-shares":           true,
	"control/volumes":                 true,
	"control/vps":                     true,
}

func init() { state.PartKey = isCheckpointPartKey }

// isCheckpointPartKey is a blob part key of a control book:
// <book root>/<64 lower-case hex digest>/<part number>, where the root is in
// tombstonePurgeV1Roots (checkpoint books, R17). A key of that shape under
// another prefix, or under a book a later build registers, is not one.
func isCheckpointPartKey(key string) bool {
	i := strings.LastIndexByte(key, '/')
	if i <= 0 {
		return false
	}
	j := strings.LastIndexByte(key[:i], '/')
	if j <= 0 {
		return false
	}
	if !tombstonePurgeV1Roots[key[:j]] {
		return false
	}
	digest, n := key[j+1:i], key[i+1:]
	if len(digest) != 64 || n == "" || len(n) > 9 {
		return false
	}
	for _, c := range digest {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	_, err := strconv.ParseUint(n, 10, 32)
	return err == nil && (n == "0" || n[0] != '0')
}

// PurgeablePartKeys is the first limit part tombstones of s in key order.
func PurgeablePartKeys(s state.State, limit int) []string {
	var out []string
	for _, root := range slices.Sorted(maps.Keys(tombstonePurgeV1Roots)) {
		n := 0
		for k, o := range s.RangeObjects(root + "/") {
			if o.Present || !isCheckpointPartKey(k) {
				continue
			}
			out = append(out, k)
			if n++; n >= limit {
				break
			}
		}
	}
	slices.Sort(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// TombstonePurgeRevision is the revision of the purge book's root, the CAS of
// the next report.
func TombstonePurgeRevision(s state.State) uint64 { return s.Object(TombstonePurgeKey).Revision }

// PurgeBatch is the keys the leader's next purge would delete, or none while
// fewer than TombstonePurgeBetween part tombstones are present.
func PurgeBatch(s state.State) []string { return purgeBatchAt(s, TombstonePurgeBetween) }

func purgeBatchAt(s state.State, between int) []string {
	keys := PurgeablePartKeys(s, TombstonePurgeBatch)
	if len(keys) < between {
		return nil
	}
	return keys
}
