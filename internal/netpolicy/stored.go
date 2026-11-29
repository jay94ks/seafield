// SPDX-License-Identifier: Apache-2.0

package netpolicy

import (
	"slices"
)

// Stored checks a record read back from storage: every entry is canonical
// for level (Canonical, no class check), no list repeats an entry, and a
// sorted list is still sorted. Limits and address classes are not checked
// here: they may change within a major and apply to edits only.
func (g Grammar) Stored(level Level, rec LevelRecord) error {
	for _, l := range []struct {
		list List
		in   []string
	}{{Allow, rec.Allow}, {Deny, rec.Deny}} {
		seen := make([]string, 0, len(l.in))
		for _, s := range l.in {
			if !g.Canonical(level, l.list, s) || slices.Contains(seen, s) {
				return fail(CodeInvalid, s, "entry is not stored canonically")
			}
			seen = append(seen, s)
		}
		if (l.list == Deny || !g.Ordered) && !slices.IsSorted(l.in) {
			return fail(CodeInvalid, "", l.list.String()+" list is not sorted")
		}
	}
	return nil
}

// Lenient reads a record from a document (app.yaml) that passed Normalize
// when it was accepted. Each entry is judged alone, so a deny is never lost
// because an entry beside it no longer passes: an allowed entry must still
// Parse (an entry whose range became reserved or private drops out), a
// deny only needs its shape (Parse, then Canonical for what Parse would
// now refuse).
func (g Grammar) Lenient(level Level, allow, deny []string) LevelRecord {
	var rec LevelRecord
	for _, s := range allow {
		if e, err := g.Parse(level, Allow, s); err == nil && !slices.Contains(rec.Allow, e.String()) {
			rec.Allow = append(rec.Allow, e.String())
		}
	}
	for _, s := range deny {
		v := s
		if e, err := g.Parse(level, Deny, s); err == nil {
			v = e.String()
		} else if !g.Canonical(level, Deny, s) {
			continue
		}
		if !slices.Contains(rec.Deny, v) {
			rec.Deny = append(rec.Deny, v)
		}
	}
	if !g.Ordered {
		slices.Sort(rec.Allow)
	}
	slices.Sort(rec.Deny)
	return rec
}
