// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Adoption is one item handed to the new cluster's adopt command: the fact, the
// digest that identifies it in the export, and, for a kind with a secret, the
// boxes exactly as the bundle holds them (one per voter) with the import window
// they were sealed for. The importer never opens a box: each voter's adopt
// handler opens its own box with exportopen.Open and its own seal key, and seals the value
// again to the nodes that hold it. The new cluster records Digest with the
// adopted resource; that record is the only progress state of an import.
type Adoption struct {
	Kind        string
	OldID       string
	OldRevision uint64
	Digest      string
	BundleID    string
	// ImportCluster and ImportEpoch are the import window the boxes were sealed
	// for; a voter refuses boxes of another cluster or of a window that is
	// not open.
	ImportCluster [32]byte
	ImportEpoch   uint64
	Data          []byte
	Boxes         []Box
	// Tag is the item's content tag (Item.Tag): the digest covers it instead of
	// the boxes, and a box opens only under it (AAD).
	Tag string `json:",omitempty"`
	// Replaces is the digest of the earlier adoption of this item that this
	// request replaces, set when the item is adopted already under another
	// digest (a second export taken right before the old cluster stopped). An
	// empty Data with Replaces set asks the new cluster to remove what that
	// adoption made, for an item that is gone from the new bundle. The new
	// cluster takes either only when Replaces is the digest it recorded and the
	// thing has not been changed in the new cluster since; a replacement also
	// needs an OldRevision not lower than the recorded one. A removal has no
	// OldRevision (the item is not in the bundle), so none is compared.
	// Otherwise it refuses and says which.
	// Replaces is not part of the item's digest.
	Replaces string `json:",omitempty"`
}

// Target is the new cluster, as the importer sees it. The sfcli implementation
// calls the adopt-* commands; tests use a fake. Adopt never creates: a Target
// that cannot verify the resource (a volume's native directory, a certificate's
// live copy) refuses, and the importer stops there without falling back.
type Target interface {
	// Adopted returns what the new cluster has already adopted of a kind,
	// by old ID.
	Adopted(ctx context.Context, kind string) (map[string]Adopted, error)
	// Adopt registers one item and returns the ID the new cluster gave it. It
	// must be idempotent for the same Digest. An error must never contain a
	// secret value.
	Adopt(ctx context.Context, a Adoption) (newID string, err error)
}

// Replacer is what a Target implements when it can take a changed item
// (Adoption.Replaces) and a removal (empty Data) for a kind. A Target that does
// not implement it, or says no for a kind, makes Plan refuse a bundle whose
// export changed after it was adopted, naming the kind.
type Replacer interface {
	CanReplace(kind string) bool
}

// ItemReplacer is what a Target implements for single items it can replace
// and remove in a kind it cannot otherwise. Later kinds depend on these items,
// so a removal of one runs in its own kind's place, not at the end.
type ItemReplacer interface {
	CanReplaceItem(kind, oldID string) bool
}

// Remover is what a Target implements for a kind it can take back (an adopted
// item the new bundle does not carry) but cannot replace in place. A
// certificate is the case: its old ID is its chain's fingerprint, so a renewed
// one is a new item and the old one is gone, while a changed item under the same
// ID cannot be applied. Without it, CanReplace decides for both.
type Remover interface {
	CanRemove(kind string) bool
}

// Deferrer is what a Target implements for a replacement that must come after
// every other adoption, because it ends what the import itself runs on: the
// account that runs the import, replaced, loses its own session. Plan moves such
// a replacement behind the other adoptions (the removals stay last), and a run
// again continues from there.
type Deferrer interface {
	Defer(kind, oldID string) bool
}

// freedBefore names the kinds whose items hold something that another item may
// take over (a VPN address), with the first kind that needs it free. Their
// removals run before that kind's steps, not at the end, and a changed item is
// taken back there and adopted again: two keys may then exchange addresses, and
// a virtual app may change its pool, whatever the order of the items.
var freedBefore = map[string]string{"vpn-addresses": "virtual-apps"}

// Adopted is the new cluster's record of one adopted item: the export digest it
// was adopted from and the ID it has there (a certificate's 32-byte old ID
// becomes a 64-bit one).
type Adopted struct{ Digest, NewID string }

// Step is what an import does (or would do) with one item.
type Step struct {
	Kind, OldID string
	// Action is "adopt", "skip" (already adopted with the same digest),
	// "replace" (adopted under another digest: the export changed) or "remove"
	// (adopted, and not in this bundle any more).
	Action string
	// NewID is the ID in the new cluster: known for "skip", "replace" and
	// "remove" from the first read, and for "adopt" once Import has adopted it.
	// Plan leaves it empty for "adopt".
	NewID string
	// Replaces is the digest a "replace" or "remove" takes the place of.
	Replaces string
}

// ErrImport marks an import that stopped: the item that stopped it is named.
var ErrImport = errors.New("exportbundle: the import stopped")

// WayOut is what the importer tells when an item stops it that the new cluster
// does not carry over from one export to the next (a network, the volume of a
// hosted registry, a certificate under the same fingerprint, ...): before
// standby is turned off the standby cluster holds nothing of its own, so it is
// emptied and gets the whole new export as a first import. One node that was
// started without standby makes this impossible.
const WayOut = "; the way out, only while every node is still in standby: stop the standby sfcd on all nodes, empty each one (sfcd --config NEW.yaml standby reset --unit UNIT), initialise and join them again, and import the whole export as a first import"

// Plan compares the bundle with what the target has adopted, in
// re-registration order, and changes nothing. An item adopted under another
// digest is a "replace" step and an adopted ID that is not in the bundle a
// "remove" step, both only for a kind the target can replace (Replacer): the
// export was taken again after the first import, and the last one wins. The
// removals come last, the later kinds first, except the single items of
// ItemReplacer and the kinds of freedBefore. A target that cannot replace the
// kind makes the plan refuse, naming the item, as it always did.
func Plan(ctx context.Context, t Target, b Bundle) ([]Step, error) {
	steps, problems, err := plan(ctx, t, b, false)
	if err == nil && len(problems) > 0 {
		return nil, problems[0]
	}
	return steps, err
}

// PlanProblems is Plan that does not stop at the first item the import cannot
// take: it returns the steps of the items it can and every problem it found,
// each naming its item, so the dry run of a last export tells the operator all
// of them at once (one reset of the standby and not several). A problem is an
// ErrImport; an error from the target itself (it cannot be asked) still ends
// the plan and comes back as the error.
func PlanProblems(ctx context.Context, t Target, b Bundle) ([]Step, []error, error) {
	return plan(ctx, t, b, true)
}

func plan(ctx context.Context, t Target, b Bundle, collect bool) ([]Step, []error, error) {
	var problems []error
	// stop records a problem and reports whether the plan ends here: it does
	// only when it is not collecting.
	stop := func(err error) bool {
		problems = append(problems, err)
		return !collect
	}
	m, err := b.Manifest()
	if err != nil {
		return nil, nil, err
	}
	can := func(kind string) bool {
		r, ok := t.(Replacer)
		return ok && r.CanReplace(kind)
	}
	canItem := func(kind, oldID string) bool {
		r, ok := t.(ItemReplacer)
		return ok && r.CanReplaceItem(kind, oldID)
	}
	canRemove := func(kind string) bool {
		if r, ok := t.(Remover); ok && r.CanRemove(kind) {
			return true
		}
		return can(kind)
	}
	// A record that belongs to a domain is refused when its domain is not in the
	// bundle, by name: the check never skips it, because the new cluster would
	// publish nothing for a domain it does not have.
	orphan := map[string]bool{}
	for _, it := range b.Items {
		if parent, ok := parentKinds[it.Kind]; ok && !b.has(parent, it.OldID) {
			orphan[it.Kind+"/"+it.OldID] = true
			if stop(fmt.Errorf("%w: %s/%s is for a %s that is not in this bundle (%s/%s)", ErrImport, it.Kind, it.OldID, parent[:len(parent)-1], parent, it.OldID)) {
				return nil, problems, nil
			}
			continue
		}
	}
	var steps, removals, early []Step
	order := ImportOrder()
	for _, kind := range order {
		have, err := t.Adopted(ctx, kind)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %s: %v", ErrImport, kind, err)
		}
		inBundle := map[string]bool{}
		digests := map[string]string{}
		for _, e := range m.Entries {
			if e.Kind == kind {
				digests[e.OldID] = e.Digest
			}
		}
		// Shallower items first, then by old ID: a parent is adopted before its
		// children, and the order never depends on the target.
		var own []Item
		for _, it := range b.Items {
			if it.Kind == kind {
				own = append(own, it)
			}
		}
		sort.SliceStable(own, func(i, j int) bool {
			return own[i].Depth < own[j].Depth || own[i].Depth == own[j].Depth && own[i].OldID < own[j].OldID
		})
		for _, it := range own {
			if orphan[kind+"/"+it.OldID] {
				inBundle[it.OldID] = true
				continue
			}
			e := Entry{Kind: kind, OldID: it.OldID, Digest: digests[it.OldID]}
			inBundle[e.OldID] = true
			switch d, ok := have[e.OldID]; {
			case !ok:
				steps = append(steps, Step{Kind: kind, OldID: e.OldID, Action: "adopt"})
			case d.Digest == e.Digest:
				steps = append(steps, Step{Kind: kind, OldID: e.OldID, Action: "skip", NewID: d.NewID})
			case len(it.Boxes) != 0 && it.Tag == "":
				// The same bundle run again is skipped above (same boxes, same
				// digest). Another export without tags carries new boxes, so a
				// changed value cannot be told from a new box: refuse.
				if stop(fmt.Errorf("%w: %s/%s was exported by a build without content tags and is adopted already from another export: export again with a build that makes them", ErrImport, kind, e.OldID)) {
					return nil, problems, nil
				}
				continue
			case freedBefore[kind] != "" && can(kind):
				early = append(early, Step{Kind: kind, OldID: e.OldID, Action: "remove", NewID: d.NewID, Replaces: d.Digest})
				steps = append(steps, Step{Kind: kind, OldID: e.OldID, Action: "adopt"})
			case can(kind) || canItem(kind, e.OldID):
				steps = append(steps, Step{Kind: kind, OldID: e.OldID, Action: "replace", NewID: d.NewID, Replaces: d.Digest})
			default:
				if stop(fmt.Errorf("%w: %s/%s was adopted from a different export, and the new cluster cannot yet take a changed %s%s", ErrImport, kind, e.OldID, kind, WayOut)) {
					return nil, problems, nil
				}
				continue
			}
		}
		var gone []string
		for id := range have {
			if !inBundle[id] {
				gone = append(gone, id)
			}
		}
		sort.Sort(sort.Reverse(sort.StringSlice(gone)))
		for _, id := range gone {
			remove := Step{Kind: kind, OldID: id, Action: "remove", NewID: have[id].NewID, Replaces: have[id].Digest}
			if canItem(kind, id) {
				steps = append(steps, remove)
				continue
			}
			if !canRemove(kind) {
				if stop(fmt.Errorf("%w: %s/%s is adopted but not in this bundle, and the new cluster cannot yet remove an adopted %s%s", ErrImport, kind, id, kind, WayOut)) {
					return nil, problems, nil
				}
				continue
			}
			if freedBefore[kind] != "" {
				early = append(early, remove)
				continue
			}
			removals = append(removals, remove)
		}
	}
	if d, ok := t.(Deferrer); ok {
		slices.SortStableFunc(steps, func(a, b Step) int {
			return deferred(d, a) - deferred(d, b)
		})
	}
	// Each early removal goes in front of the first step that may need it.
	for _, e := range slices.Backward(early) {
		from := slices.Index(order, freedBefore[e.Kind])
		i := slices.IndexFunc(steps, func(s Step) bool { return slices.Index(order, s.Kind) >= from })
		if i < 0 {
			i = len(steps)
		}
		steps = slices.Insert(steps, i, e)
	}
	// The later kinds first, so a child goes before its parent.
	sort.SliceStable(removals, func(i, j int) bool {
		return slices.Index(order, removals[i].Kind) > slices.Index(order, removals[j].Kind)
	})
	return append(steps, removals...), problems, nil
}

// deferred is 1 for a replacement the target wants last, else 0.
func deferred(d Deferrer, s Step) int {
	if s.Action == "replace" && d.Defer(s.Kind, s.OldID) {
		return 1
	}
	return 0
}

// ErrLater is a target's answer for an item it can only adopt after the
// cutover's switch. Import goes on with the other kinds and marks what it left
// "later"; the same import after the switch does those.
var ErrLater = errors.New("exportbundle: adopted after the switch")

// Import adopts every item the plan marks "adopt", in order, and stops at the
// first refusal. Running it again continues where it stopped: the adopted
// records are the progress. No plaintext exists on this side: a sealed box goes
// to the target unchanged.
func Import(ctx context.Context, t Target, b Bundle) ([]Step, error) {
	steps, err := Plan(ctx, t, b)
	if err != nil {
		return nil, err
	}
	m, _ := b.Manifest()
	digest := map[[2]string]string{}
	for _, e := range m.Entries {
		digest[[2]string{e.Kind, e.OldID}] = e.Digest
	}
	index := make(map[[2]string]int, len(b.Items))
	for i, it := range b.Items {
		index[[2]string{it.Kind, it.OldID}] = i
	}
	waiting := false
	for i, s := range steps {
		if s.Action == "skip" {
			continue
		}
		// An app and a hosted registry stand on their volumes, so once one of
		// those waits for the switch every further volume, hosted registry and
		// app does. An external registry has no volume and is adopted now.
		if waiting && (s.Kind == "volumes" || s.Kind == "apps" || s.Kind == "registries" && strings.HasPrefix(s.OldID, "hosted/")) {
			steps[i].Action, steps[i].NewID = "later", ""
			continue
		}
		k := [2]string{s.Kind, s.OldID}
		var a Adoption
		if s.Action == "remove" {
			// Nothing of it is in the bundle: the request names only the item and
			// the digest it takes away.
			a = Adoption{Kind: s.Kind, OldID: s.OldID, BundleID: b.ID, ImportCluster: b.ImportCluster, ImportEpoch: b.ImportEpoch, Replaces: s.Replaces}
			// Every adopt command checks the digest, a removal's too.
			a.Digest = AdoptionDigest(a)
		} else {
			it := b.Items[index[k]]
			a = Adoption{Kind: it.Kind, OldID: it.OldID, OldRevision: it.OldRevision, Digest: digest[k], BundleID: b.ID, ImportCluster: b.ImportCluster, ImportEpoch: b.ImportEpoch, Data: compact(it.Data), Boxes: it.Boxes, Tag: it.Tag, Replaces: s.Replaces}
		}
		id, err := t.Adopt(ctx, a)
		if errors.Is(err, ErrLater) {
			waiting = true
			steps[i].Action, steps[i].NewID = "later", ""
			continue
		}
		if err != nil {
			return steps, fmt.Errorf("%w: %s/%s: %v", ErrImport, s.Kind, s.OldID, err)
		}
		if s.Action == "remove" {
			steps[i].NewID = ""
			continue
		}
		if id == "" {
			// A mapping report with a blank is not a mapping.
			return steps, fmt.Errorf("%w: %s/%s: the new cluster adopted it but returned no ID", ErrImport, s.Kind, s.OldID)
		}
		steps[i].NewID = id
	}
	return steps, nil
}

// AdoptionDigest recomputes the digest an Adoption carries from its own
// fields: the one function the new cluster uses to check a digest, so it never
// trusts the client's. It is the manifest entry digest of the same item.
func AdoptionDigest(a Adoption) string {
	return itemDigest(Item{Kind: a.Kind, OldID: a.OldID, OldRevision: a.OldRevision, Data: a.Data, Boxes: a.Boxes, Tag: a.Tag})
}

// parentKinds names, for a kind whose items belong to an item of another kind
// with the same old ID, that other kind. Plan refuses such an item when the
// bundle has no parent for it.
var parentKinds = map[string]string{"dns-records": "domains"}

func (b Bundle) has(kind, oldID string) bool {
	return slices.ContainsFunc(b.Items, func(it Item) bool { return it.Kind == kind && it.OldID == oldID })
}
