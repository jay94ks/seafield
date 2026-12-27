// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/ingress/tree"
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
		if op.Op == tree.OpMaintenanceSet || op.Op == tree.OpMaintenanceClear {
			list = append(list, buildinfo.AppMaintenanceV1)
			continue
		}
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

func changeFeatures(op UserOperation) (buildinfo.Features, error) {
	if op.Change.Action == "abort-node-join" {
		// The leader sends it only when every server that holds the
		// directory knows the give-up of a learner behind other changes.
		f, _ := buildinfo.NewFeatures(buildinfo.MemberAbortJoinV1)
		return f, nil
	}
	if op.Change.Action == "pause-node" || op.Change.Action == "resume-node" {
		f, _ := buildinfo.NewFeatures(buildinfo.MemberNodePauseV1)
		return f, nil
	}
	if op.Change.Action == "register-fixed-volume" {
		// A path relative to the tenant's directory is new; an absolute one
		// keeps the old verdict and needs no feature.
		var q VolumeFixedRegister
		if canonical(op.Change.Payload, &q) == nil && nodestorage.RelativeRegisterPath(q.Path) {
			f, _ := buildinfo.NewFeatures(buildinfo.StorageVolumeRegisterPathsV1)
			return f, nil
		}
		return buildinfo.Features{}, nil
	}
	if op.Change.Action == "add-node-storage" {
		var d nodestorage.Definition
		if canonical(op.Change.Payload, &d) == nil && nodestorage.DiskPath(d.Path) {
			f, _ := buildinfo.NewFeatures(buildinfo.StorageDiskNamesV1)
			return f, nil
		}
		return buildinfo.Features{}, nil
	}
	if op.Change.Action == AddBackupStoreAction {
		var q BackupStoreAdd
		if canonical(op.Change.Payload, &q) == nil && nodestorage.DiskPath(q.Path) {
			f, _ := buildinfo.NewFeatures(buildinfo.StorageDiskNamesV1)
			return f, nil
		}
		return buildinfo.Features{}, nil
	}
	if op.Change.Action == "issue-initial-credential" {
		// A replacing or self password is the new rule; the plain first
		// credential keeps the old verdict and needs no feature.
		var fact credentials.InitialFact
		if canonical(op.Change.Payload, &fact) == nil && fact.Request.NewForm() {
			f, _ := buildinfo.NewFeatures(buildinfo.AccountSelfPasswordV1)
			return f, nil
		}
		return buildinfo.Features{}, nil
	}
	if op.Change.Action == GrantTransitPermitAction || op.Change.Action == RevokeTransitPermitAction {
		// The book is new: only a cluster whose members all read it takes a
		// change to it.
		f, _ := buildinfo.NewFeatures(buildinfo.NetworkTransitV1)
		return f, nil
	}
	if op.Change.Action == ExportableAction {
		// Only a cluster whose members all check the setting takes it.
		f, _ := buildinfo.NewFeatures(buildinfo.MemberExportableV1)
		return f, nil
	}
	if op.Change.Action == VPSCreateTimeoutAction {
		f, _ := buildinfo.NewFeatures(buildinfo.MemberVPSCreateTimeoutV1)
		return f, nil
	}
	if op.Change.Action == AddVPNKeyAction || op.Change.Action == DeleteVPNKeyAction {
		f, _ := buildinfo.NewFeatures(buildinfo.MemberVPNKeysV1)
		return f, nil
	}
	switch op.Change.Action {
	case PutVirtualAppAction, DeleteVirtualAppAction, ReserveVPNAddressAction, ReleaseVPNAddressAction:
		f, _ := buildinfo.NewFeatures(buildinfo.MemberVirtualAppsV1)
		return f, nil
	}
	if op.Change.Action == "delete-app" {
		// Only a cluster whose members all have it takes the action.
		f, _ := buildinfo.NewFeatures(buildinfo.AppDeleteV1)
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
