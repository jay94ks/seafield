// SPDX-License-Identifier: Apache-2.0

package netpolicy

import "slices"

// LevelRecord is one level's own setting in canonical text, as stored: the
// entries it allows (for DNS, the upstreams it adds after what it
// inherits, in order) and the entries it denies. Revision is kept by the
// owner of the record (control); nothing here changes it.
type LevelRecord struct {
	Revision uint64   `json:"revision,omitempty"`
	Allow    []string `json:"allow,omitempty"`
	Deny     []string `json:"deny,omitempty"`
}

// ListDelta is a change to one list: entries to remove, then entries to
// add at the end, then optionally the whole list's new order (Ordered
// grammars only). Entries may be written in any accepted form.
type ListDelta struct {
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
	Order  []string `json:"order,omitempty"`
}

func (d *ListDelta) empty() bool {
	return d == nil || len(d.Add)+len(d.Remove)+len(d.Order) == 0
}

// Change is a delta to one level's two lists (never the whole lists).
type Change struct {
	Allow *ListDelta `json:"allow,omitempty"`
	Deny  *ListDelta `json:"deny,omitempty"`
}

// Empty is a change that changes nothing.
func (c Change) Empty() bool { return c.Allow.empty() && c.Deny.empty() }

// Normalize parses a whole level written by a person (app.yaml) into its
// canonical record, refusing duplicates and lists over the limit. It does
// not look at denies: an app entry another level denies only drops out of
// the effective list (contract section 3.2).
func (g Grammar) Normalize(level Level, allow, deny []string) (LevelRecord, error) {
	a, err := g.normalizeList(level, Allow, allow)
	if err != nil {
		return LevelRecord{}, err
	}
	d, err := g.normalizeList(level, Deny, deny)
	if err != nil {
		return LevelRecord{}, err
	}
	return LevelRecord{Allow: a, Deny: d}, nil
}

func (g Grammar) normalizeList(level Level, list List, in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if n := g.limit(list); n > 0 && len(in) > n {
		return nil, fail(CodeLimit, "", list.String()+" list over the limit")
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		e, err := g.Parse(level, list, s)
		if err != nil {
			return nil, err
		}
		if slices.Contains(out, e.String()) {
			return nil, fail(CodeInvalid, s, "duplicate entry")
		}
		out = append(out, e.String())
	}
	if !g.Ordered && list == Allow {
		slices.Sort(out)
	}
	if list == Deny {
		slices.Sort(out)
	}
	return out, nil
}

// Apply returns rec after c for level. above is the deny set of the levels
// above level; an allowed entry it or rec's own (new) deny covers is
// refused with CodeDenied (contract section 3.1). Removing an entry rec
// does not hold, or adding one it holds, is refused so a stale delta never
// passes silently. Entries a newly added deny covers stay in the record
// and drop out of the effective list.
func (g Grammar) Apply(level Level, rec LevelRecord, c Change, above DenySet) (LevelRecord, error) {
	if c.Empty() {
		return rec, fail(CodeInvalid, "", "empty change")
	}
	if c.Allow != nil && len(c.Allow.Order) != 0 && !g.Ordered {
		return rec, fail(CodeInvalid, "", "this list has no order")
	}
	deny, err := g.applyList(level, Deny, rec.Deny, c.Deny)
	if err != nil {
		return rec, err
	}
	own := DenySet{}
	for _, s := range deny {
		if e, err := parseAny(s); err == nil {
			own = append(own, Denial{Entry: e, From: Origin{Level: level}})
		}
	}
	if c.Allow != nil {
		for _, s := range c.Allow.Add {
			e, err := g.Parse(level, Allow, s)
			if err != nil {
				return rec, err
			}
			for _, set := range []DenySet{above, own} {
				if d, ok := set.Covering(e); ok {
					from := d.From
					return rec, &Error{Code: CodeDenied, Entry: s, Reason: "denied at " + from.Level.String(), DeniedBy: &from}
				}
			}
		}
	}
	allow, err := g.applyList(level, Allow, rec.Allow, c.Allow)
	if err != nil {
		return rec, err
	}
	return LevelRecord{Revision: rec.Revision, Allow: allow, Deny: deny}, nil
}

func (g Grammar) applyList(level Level, list List, cur []string, d *ListDelta) ([]string, error) {
	next := slices.Clone(cur)
	if d.empty() {
		return next, nil
	}
	canon := func(s string) (string, error) {
		e, err := g.Parse(level, list, s)
		if err != nil {
			return "", err
		}
		return e.String(), nil
	}
	for _, s := range d.Remove {
		v, err := canon(s)
		if err != nil {
			// An entry stored before a range became reserved must still be
			// removable: fall back to its canonical text.
			e, perr := parseAny(s)
			if perr != nil {
				return nil, err
			}
			v = e.String()
		}
		i := slices.Index(next, v)
		if i < 0 {
			return nil, fail(CodeInvalid, s, "not in the list")
		}
		next = slices.Delete(next, i, i+1)
	}
	for _, s := range d.Add {
		v, err := canon(s)
		if err != nil {
			return nil, err
		}
		if slices.Contains(next, v) {
			return nil, fail(CodeInvalid, s, "already in the list")
		}
		next = append(next, v)
	}
	if len(d.Order) != 0 {
		order := make([]string, 0, len(d.Order))
		for _, s := range d.Order {
			v, err := canon(s)
			if err != nil {
				return nil, err
			}
			order = append(order, v)
		}
		a, b := slices.Clone(order), slices.Clone(next)
		slices.Sort(a)
		slices.Sort(b)
		if !slices.Equal(a, b) {
			return nil, fail(CodeInvalid, "", "order must list every entry once")
		}
		next = order
	}
	if n := g.limit(list); n > 0 && len(next) > n {
		return nil, fail(CodeLimit, "", list.String()+" list over the limit")
	}
	if !g.Ordered || list == Deny {
		slices.Sort(next)
	}
	return next, nil
}

// DefaultDNSCluster is the cluster DNS record before anyone changed it:
// the Server entry alone (Jay 23:27 KST).
func DefaultDNSCluster() LevelRecord { return LevelRecord{Allow: []string{ServerEntry}} }
