// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	// The L4 kinds register themselves here: the FSM runs their Compile.
	_ "github.com/jay94ks/seafield/internal/ingress/l4route"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

// Routable kinds and X10 (devel/design/ingress-mappable-slots.md, Routable
// Kind와 X10; devel/design/upgrades.md 3-2):
//
//   - The writer (sfcli, sfc-web) resolves an untagged kind to its latest
//     with the cluster's feature intersection before signing
//     (ResolveIngressRoutables), so the record carries Resolved and no node
//     resolves latest by itself.
//   - sfcd writes the features the change uses into its Raft entry
//     (Policy.CommandFeatures → state.Command.Features); the leader refuses
//     to submit it while a member lacks them (cluster.ErrFeatureUnavailable),
//     an old build halts on it, and control/features-used then blocks old
//     joins, backups and rollback.
//   - The FSM refuses a change whose entry does not name what it uses
//     (reduceIngressTree), and a stored tree whose kinds this build lacks is
//     refused when read, which is the startup re-check (checkStoredRoutables).
//   - When the intersection widens, the leader moves untagged records to the
//     new latest (IngressRoutableAdvances, action ingress-routable-advance).
//
// The 0.1.0 kinds are the baseline: they use no feature, so today every
// change has an empty feature set and nothing advances.

// IngressRoutableAdvanceAction is the leader's command moving untagged
// Routables to a newer latest.
const IngressRoutableAdvanceAction = "ingress-routable-advance"

// ErrRoutableFeature means a Routable kind has no feature in this build's
// table: this build cannot write or run it.
var ErrRoutableFeature = errors.New("ingress routable kind is not in this build's feature table")

// RoutableFeature is the feature an entry writing exact kind k uses; ok is
// false for a baseline kind, which uses none.
func RoutableFeature(k tree.Kind) (f buildinfo.Feature, ok bool, err error) {
	if !k.Exact() {
		return buildinfo.Feature{}, false, fmt.Errorf("%w: %s has no tag", ErrRoutableFeature, k)
	}
	if tree.Baseline(k) {
		return buildinfo.Feature{}, false, nil
	}
	f, known := routableFeatureOf(k)
	if !known {
		return buildinfo.Feature{}, false, fmt.Errorf("%w: %s", ErrRoutableFeature, k)
	}
	return f, true, nil
}

// routableFeatureOf is the feature of an exact non-baseline kind in this
// build's table (`registry/forward:v2` is ingress-registry-forward-v2).
// Tests swap it, with ownFeatures, for a kind the table does not have.
var routableFeatureOf = func(k tree.Kind) (buildinfo.Feature, bool) {
	f, ok := buildinfo.ParseFeature(k.Feature())
	return f, ok && f.Group == buildinfo.GroupIngress && f.Stable() && f.Known()
}

// ownFeatures is this build's features (buildinfo.Own).
var ownFeatures = func() buildinfo.Features { return buildinfo.Own }

// LatestRoutable is the latest of k's family: the highest tag that is
// baseline or that cluster (the intersection every member announces:
// Engine.ClusterFeatures, server-version ClusterFeatures) has. It reads
// the feature names, not this process's Routable registry, so sfcli
// resolves the same as sfcd.
func LatestRoutable(k tree.Kind, cluster buildinfo.Features) (tree.Kind, bool) {
	var best uint16
	for t := uint16(1); t != 0 && tree.Baseline(k.With(t)); t++ {
		best = t
	}
	for _, f := range cluster.List() {
		if f.Group != buildinfo.GroupIngress || !f.Stable() || f.Version <= best {
			continue
		}
		if g, ok := routableFeatureOf(k.With(f.Version)); ok && g == f {
			best = f.Version
		}
	}
	return k.With(best), best != 0
}

// ResolveIngressRoutables fills Resolved of every routable-set op of v: an
// exact kind resolves to itself, an untagged one to LatestRoutable. A
// Resolved the writer already set is checked, not replaced.
func ResolveIngressRoutables(v *IngressTreeChange, cluster buildinfo.Features) error {
	for i, op := range v.Ops {
		if op.Op != tree.OpRoutableSet {
			continue
		}
		var rv tree.RoutableValue
		if err := json.Unmarshal(op.Value, &rv); err != nil {
			return err
		}
		if rv.Routable == nil {
			continue
		}
		k, ok := tree.ParseKind(rv.Routable.Kind)
		if !ok {
			return fmt.Errorf("%w: kind %q", ErrRoutableFeature, rv.Routable.Kind)
		}
		want := k
		if !k.Exact() {
			if want, ok = LatestRoutable(k, cluster); !ok {
				return fmt.Errorf("%w: no tag of %s is usable", ErrRoutableFeature, k.Family())
			}
		}
		if rv.Routable.Resolved != "" {
			if rv.Routable.Resolved != want.String() {
				return fmt.Errorf("%w: %s resolved to %s, latest is %s", ErrRoutableFeature, k, rv.Routable.Resolved, want)
			}
			continue
		}
		rv.Routable.Resolved = want.String()
		raw, err := json.Marshal(rv)
		if err != nil {
			return err
		}
		v.Ops[i].Value = raw
	}
	return nil
}

// IngressChangeFeatures is what change v uses: the feature of every
// non-baseline Resolved kind it writes.
func IngressChangeFeatures(v IngressTreeChange) (buildinfo.Features, error) {
	var list []buildinfo.Feature
	for _, op := range v.Ops {
		if op.Op != tree.OpRoutableSet {
			continue
		}
		var rv tree.RoutableValue
		if err := json.Unmarshal(op.Value, &rv); err != nil {
			return buildinfo.Features{}, err
		}
		if rv.Routable == nil {
			continue
		}
		r, ok := tree.ParseKind(rv.Routable.Resolved)
		if !ok {
			return buildinfo.Features{}, fmt.Errorf("%w: resolved %q", ErrRoutableFeature, rv.Routable.Resolved)
		}
		f, uses, err := RoutableFeature(r)
		if err != nil {
			return buildinfo.Features{}, err
		}
		if uses {
			list = append(list, f)
		}
	}
	out, ok := buildinfo.NewFeatures(dedupe(list)...)
	if !ok {
		return buildinfo.Features{}, fmt.Errorf("%w: too many kinds in one change", ErrRoutableFeature)
	}
	return out, nil
}

func dedupe(list []buildinfo.Feature) []buildinfo.Feature {
	var out []buildinfo.Feature
	seen := map[buildinfo.Feature]bool{}
	for _, f := range list {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// commandFeatures is what the change of signed operation op itself uses;
// EntryCommand writes them, and Policy.CommandFeatures adds the ones that
// depend on the state and members at submission.
func commandFeatures(op UserOperation) (buildinfo.Features, error) {
	f, err := changeFeatures(op)
	if err != nil || len(op.Release) == 0 {
		return f, err
	}
	// A ledger release is its own feature, beside the change's.
	out, ok := buildinfo.NewFeatures(append(f.List(), buildinfo.StateLedgerReleaseV1)...)
	if !ok {
		return f, ErrRoutableFeature
	}
	return out, nil
}

// IsAdoptAction says whether action is one of the import's adopt-* commands.
func IsAdoptAction(action string) bool { return strings.HasPrefix(action, "adopt-") }

// featureRule says which feature an action's operation names: the one place
// that derives a change's feature from its payload (CommandFeatures,
// LookupOperationResult and the register-path check all read it). uses nil
// means every operation of the action needs the feature; otherwise it reports
// whether this payload does (an unreadable payload does not: the entry keeps
// the old verdict). Ingress tree changes derive theirs from their ops
// (IngressChangeFeatures) and are not in the table.
type featureRule struct {
	action  string
	feature buildinfo.Feature
	uses    func(op UserOperation) bool
}

var featureRules = []featureRule{
	// The leader sends it only when every server that holds the directory
	// knows the give-up of a learner behind other changes.
	{action: "abort-node-join", feature: buildinfo.MemberAbortJoinV1},
	// A path relative to the tenant's directory is new; an absolute one keeps
	// the old verdict and needs no feature.
	{action: "register-fixed-volume", feature: buildinfo.StorageVolumeRegisterPathsV1, uses: func(op UserOperation) bool {
		var q VolumeFixedRegister
		return canonical(op.Change.Payload, &q) == nil && nodestorage.RelativeRegisterPath(q.Path)
	}},
	// A "<disk>:/path" root or store; an absolute path needs none.
	{action: "add-node-storage", feature: buildinfo.StorageDiskNamesV1, uses: func(op UserOperation) bool {
		var d nodestorage.Definition
		return canonical(op.Change.Payload, &d) == nil && nodestorage.DiskPath(d.Path)
	}},
	{action: AddBackupStoreAction, feature: buildinfo.StorageDiskNamesV1, uses: func(op UserOperation) bool {
		var q BackupStoreAdd
		return canonical(op.Change.Payload, &q) == nil && nodestorage.DiskPath(q.Path)
	}},
	// A replacing or self password is the new rule; the plain first
	// credential keeps the old verdict and needs no feature.
	{action: "issue-initial-credential", feature: buildinfo.AccountSelfPasswordV1, uses: func(op UserOperation) bool {
		var fact credentials.InitialFact
		return canonical(op.Change.Payload, &fact) == nil && fact.Request.NewForm()
	}},
	// Only a cluster whose members all have it takes the action.
	{action: "delete-app", feature: buildinfo.AppDeleteV1},
}

func changeFeatures(op UserOperation) (buildinfo.Features, error) {
	if IsAdoptAction(op.Change.Action) {
		// Every adopt-* entry names state-refusal-codes. A new cluster in
		// standby never planned an app, so no other entry has named it, and the
		// codes of its refusals ("already has this content" is ADOPT_ALREADY,
		// which an import counts as done) would not reach sfcli.
		f, _ := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1)
		return f, nil
	}
	for _, r := range featureRules {
		if r.action != op.Change.Action {
			continue
		}
		if r.uses != nil && !r.uses(op) {
			return buildinfo.Features{}, nil
		}
		f, _ := buildinfo.NewFeatures(r.feature)
		return f, nil
	}
	if op.Change.Action != IngressTreeChangeAction {
		return buildinfo.Features{}, nil
	}
	var v IngressTreeChange
	if err := canonical(op.Change.Payload, &v); err != nil {
		return buildinfo.Features{}, err
	}
	return IngressChangeFeatures(v)
}

// checkStoredRoutables refuses a stored tree with a Routable this build
// cannot run: Resolved must be an exact kind of the written family (the
// written tag itself when one was written), and a non-baseline one must be
// a feature this build has.
func checkStoredRoutables(t tree.Tree) error {
	for _, p := range t.Points {
		if p.Routable == nil {
			continue
		}
		k, kok := tree.ParseKind(p.Routable.Kind)
		r, rok := tree.ParseKind(p.Routable.Resolved)
		if !kok || !rok || !r.Exact() || r.Family() != k.Family() || k.Exact() && r != k {
			return fmt.Errorf("%w: %s kind %q resolved %q", ErrRoutableFeature, p.Address, p.Routable.Kind, p.Routable.Resolved)
		}
		f, uses, err := RoutableFeature(r)
		if err != nil {
			return err
		}
		if uses && !ownFeatures().Has(f) {
			return fmt.Errorf("%w: %s uses %s, which this build does not have", ErrRoutableFeature, p.Address, f)
		}
	}
	return nil
}

// IngressRoutableAdvance moves one untagged Routable record to a newer
// latest.
type IngressRoutableAdvance struct {
	Point    string
	From, To string
}

// IngressRoutableAdvances lists the untagged records whose latest under
// cluster is newer than their Resolved, in point order. The sender still
// Compiles each with the new kind (exact false) and leaves out the ones
// that cannot follow it, reporting ‘latest로 못 옮김’ instead.
func IngressRoutableAdvances(t tree.Tree, cluster buildinfo.Features) []IngressRoutableAdvance {
	var out []IngressRoutableAdvance
	for _, id := range sortedPointIDs(t) {
		p := t.Points[id]
		if p.Routable == nil {
			continue
		}
		k, kok := tree.ParseKind(p.Routable.Kind)
		r, rok := tree.ParseKind(p.Routable.Resolved)
		if !kok || !rok || k.Exact() {
			continue
		}
		if next, ok := LatestRoutable(k, cluster); ok && next.Tag > r.Tag {
			out = append(out, IngressRoutableAdvance{Point: id, From: r.String(), To: next.String()})
		}
	}
	return out
}

func sortedPointIDs(t tree.Tree) []string {
	return slices.Sorted(maps.Keys(t.Points))
}
