// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"slices"
	"strings"
)

// maxLostID is the longest id the list holds; an item with a longer id (or kind)
// is counted in its kind's entry, so no value can make Encode fail and a dead
// node can always be removed.
const maxLostID = 256

// MaxLostSecrets bounds the list of secrets a force removal accepted losing.
// Past it the directory keeps one LostKind per kind instead, so a dead node can
// always be removed.
const MaxLostSecrets = 1024

// LostSecret is one secret item that no live node held when a force removal
// accepted the loss: its kind (the words of a holder receipt), its id and the
// digest of the payload that is gone. It is valid only while the committed state
// still names that digest for the id: setting the value again gives a new digest
// and the mark stops counting.
type LostSecret struct {
	Kind   string
	ID     string
	Digest [32]byte
}

// LostKind stands for every item of Kind that was lost, once the list would pass
// MaxLostSecrets: a reader that failed to open an item of this kind says it may
// be lost. Count is how many items were lost.
type LostKind struct {
	Kind  string
	Count int
}

func (d Directory) lostIndex(kind, id string) int {
	return slices.IndexFunc(d.Lost, func(l LostSecret) bool { return l.Kind == kind && l.ID == id })
}

// IsLost reports whether the item with this digest was accepted as lost. A
// reader asks it only after opening the item failed.
func (d Directory) IsLost(kind, id string, digest [32]byte) bool {
	if i := d.lostIndex(kind, id); i >= 0 {
		return d.Lost[i].Digest == digest
	}
	return slices.ContainsFunc(d.LostKinds, func(k LostKind) bool { return k.Kind == kind })
}

// MarkLost adds items to the list in the removal's own entry (the caller
// advances the revision). Past MaxLostSecrets everything of a kind collapses
// into its LostKind.
func (d Directory) MarkLost(items []LostSecret) Directory {
	if len(items) == 0 {
		return d
	}
	n := clone(d)
	for _, it := range items {
		if len(it.ID) > maxLostID || it.ID == "" {
			// Too long to list: it stands in its kind's entry.
			if k := slices.IndexFunc(n.LostKinds, func(k LostKind) bool { return k.Kind == it.Kind }); k >= 0 {
				n.LostKinds[k].Count++
			} else {
				n.LostKinds = append(n.LostKinds, LostKind{Kind: it.Kind, Count: 1})
			}
			continue
		}
		if k := slices.IndexFunc(n.LostKinds, func(k LostKind) bool { return k.Kind == it.Kind }); k >= 0 {
			// The kind already stands as a whole: one more lost item of it.
			n.LostKinds[k].Count++
		} else if i := n.lostIndex(it.Kind, it.ID); i >= 0 {
			n.Lost[i] = it
		} else {
			n.Lost = append(n.Lost, it)
		}
	}
	if len(n.Lost) > MaxLostSecrets {
		counts := map[string]int{}
		for _, l := range n.Lost {
			counts[l.Kind]++
		}
		for _, k := range n.LostKinds {
			counts[k.Kind] += k.Count
		}
		n.Lost, n.LostKinds = nil, nil
		for kind, c := range counts {
			n.LostKinds = append(n.LostKinds, LostKind{Kind: kind, Count: c})
		}
	}
	// A kind that stands as a whole holds no listed item of its own.
	n.Lost = slices.DeleteFunc(n.Lost, func(l LostSecret) bool {
		return slices.ContainsFunc(n.LostKinds, func(k LostKind) bool { return k.Kind == l.Kind })
	})
	n.sortLost()
	return n
}

func (d *Directory) sortLost() {
	slices.SortFunc(d.Lost, func(a, b LostSecret) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	slices.SortFunc(d.LostKinds, func(a, b LostKind) int { return strings.Compare(a.Kind, b.Kind) })
}

// KeepLost drops the marks that no longer stand: an item whose id is gone or
// names another digest, and a kind with no item left. present answers for an
// item and exists for a kind. It does not advance the revision; the entry that
// calls it does.
func (d Directory) KeepLost(present func(kind, id string, digest [32]byte) bool, exists func(kind string) bool) Directory {
	n := d
	n.Lost = slices.DeleteFunc(slices.Clone(d.Lost), func(l LostSecret) bool { return !present(l.Kind, l.ID, l.Digest) })
	n.LostKinds = slices.DeleteFunc(slices.Clone(d.LostKinds), func(k LostKind) bool { return !exists(k.Kind) })
	if len(n.Lost) == 0 {
		n.Lost = nil
	}
	if len(n.LostKinds) == 0 {
		n.LostKinds = nil
	}
	return n
}

func (d Directory) validateLost() error {
	if len(d.Lost) > MaxLostSecrets || len(d.LostKinds) > 8 {
		return ErrMember
	}
	prev := LostSecret{}
	for _, l := range d.Lost {
		if l.Kind == "" || len(l.Kind) > 32 || l.ID == "" || len(l.ID) > maxLostID || strings.Compare(l.Kind+"\x00"+l.ID, prev.Kind+"\x00"+prev.ID) <= 0 {
			return ErrMember
		}
		prev = l
	}
	previous := ""
	for _, k := range d.LostKinds {
		if k.Kind == "" || len(k.Kind) > 32 || k.Count <= 0 || k.Kind <= previous {
			return ErrMember
		}
		previous = k.Kind
	}
	return nil
}
