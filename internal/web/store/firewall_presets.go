// SPDX-License-Identifier: Apache-2.0

package store

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/firewall"
	bolt "go.etcd.io/bbolt"
)

// bucketFirewallPresets holds one record per account (key: account ID):
// the account's own firewall presets (docs/reference/web-api/66-firewall-
// presets.md). They are web-only screen data: never in Raft, never sent to
// sfcd until a person applies one as an ordinary firewall change.
var bucketFirewallPresets = []byte("firewall-presets")

// Limits of one account's presets.
const (
	MaxFirewallPresets    = 32
	MaxFirewallPresetName = 64
)

// ErrPreset is a delta the presets refuse (name, rule or missing preset).
var ErrPreset = errors.New("invalid firewall preset change")

// FirewallPresets is one account's presets. Revision moves on every change;
// each preset keeps the revision it last changed at.
type FirewallPresets struct {
	Revision uint64           `json:"revision"`
	NextID   uint64           `json:"nextId"`
	Presets  []FirewallPreset `json:"presets"`
}

// FirewallPreset is a named bundle of firewall rules. Rules are kept as a
// cluster-scope firewall state so a preset's rules get the same checks
// (and the same rule IDs, c1, c2, …) as the firewall they are applied to.
type FirewallPreset struct {
	ID        string         `json:"id"` // p1, p2, …
	Name      string         `json:"name"`
	Rules     firewall.State `json:"rules"`
	UpdatedAt time.Time      `json:"updatedAt"`
	Revision  uint64         `json:"revision"`
}

// FirewallPresetAdd is a new preset.
type FirewallPresetAdd struct {
	Name  string
	Rules []firewall.Rule // without IDs
}

// FirewallPresetUpdate changes one preset: a new name (""= keep) and a
// rule delta (the policy field is not used).
type FirewallPresetUpdate struct {
	ID    string
	Name  string
	Rules firewall.Delta
}

// FirewallPresetDelta is one change to an account's presets.
type FirewallPresetDelta struct {
	Add    []FirewallPresetAdd
	Update []FirewallPresetUpdate
	Delete []string
}

func (d FirewallPresetDelta) empty() bool {
	return len(d.Add) == 0 && len(d.Update) == 0 && len(d.Delete) == 0
}

func newFirewallPresets() *FirewallPresets {
	return &FirewallPresets{NextID: 1, Presets: []FirewallPreset{}}
}

// FirewallPresets reads user's presets (none: revision 0, empty).
func (s *Store) FirewallPresets(user string) (*FirewallPresets, error) {
	out := newFirewallPresets()
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket(bucketFirewallPresets), []byte(user), out)
	})
	if errors.Is(err, ErrNotFound) {
		return newFirewallPresets(), nil
	}
	return out, err
}

// ChangeFirewallPresets applies d to user's presets at expected: ErrConflict
// when they moved on, ErrPreset (wrapped) when d is wrong. It returns the
// presets after the change and the IDs of the added presets.
func (s *Store) ChangeFirewallPresets(user string, expected uint64, d FirewallPresetDelta, now time.Time) (*FirewallPresets, []string, error) {
	var out *FirewallPresets
	var added []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketFirewallPresets)
		cur := newFirewallPresets()
		if err := getJSON(b, []byte(user), cur); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if expected != cur.Revision {
			return ErrConflict
		}
		next, ids, err := cur.change(d, now)
		if err != nil {
			return err
		}
		out, added = next, ids
		if len(next.Presets) == 0 {
			// Keep the record: its revision must not go back to 0.
			next.Presets = []FirewallPreset{}
		}
		return putJSON(b, []byte(user), next)
	})
	if err != nil {
		return nil, nil, err
	}
	return out, added, nil
}

func presetErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrPreset}, a...)...)
}

func presetName(name string) error {
	if name == "" || strings.TrimSpace(name) != name || !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxFirewallPresetName ||
		strings.ContainsFunc(name, func(c rune) bool { return c < 0x20 || c == 0x7f }) {
		return presetErr("name must be one line of 1–%d characters without leading or trailing spaces", MaxFirewallPresetName)
	}
	return nil
}

func (p *FirewallPresets) change(d FirewallPresetDelta, now time.Time) (*FirewallPresets, []string, error) {
	if d.empty() {
		return nil, nil, presetErr("nothing to change")
	}
	rev := p.Revision + 1
	next := &FirewallPresets{Revision: rev, NextID: p.NextID, Presets: append([]FirewallPreset{}, p.Presets...)}
	index := func(id string) int {
		for i, x := range next.Presets {
			if x.ID == id {
				return i
			}
		}
		return -1
	}
	touched := map[string]bool{}
	for _, id := range d.Delete {
		i := index(id)
		if i < 0 || touched[id] {
			return nil, nil, presetErr("no such preset %s", id)
		}
		touched[id] = true
		next.Presets = append(next.Presets[:i], next.Presets[i+1:]...)
	}
	for _, u := range d.Update {
		i := index(u.ID)
		if i < 0 || touched[u.ID] {
			return nil, nil, presetErr("no such preset %s", u.ID)
		}
		touched[u.ID] = true
		x := next.Presets[i]
		if u.Name != "" {
			if err := presetName(u.Name); err != nil {
				return nil, nil, err
			}
			x.Name = u.Name
		}
		if u.Rules.Policy != "" {
			return nil, nil, presetErr("a preset has no policy")
		}
		if !u.Rules.Empty() {
			st, _, err := x.Rules.Change(x.Rules.Revision, u.Rules)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %s: %w", ErrPreset, u.ID, err)
			}
			x.Rules = st
		} else if u.Name == "" {
			return nil, nil, presetErr("%s: nothing to change", u.ID)
		}
		x.UpdatedAt, x.Revision = now, rev
		next.Presets[i] = x
	}
	added := []string{}
	for _, a := range d.Add {
		if err := presetName(a.Name); err != nil {
			return nil, nil, err
		}
		st := firewall.NewCluster()
		if len(a.Rules) > 0 {
			var err error
			if st, _, err = st.Change(0, firewall.Delta{Add: a.Rules}); err != nil {
				return nil, nil, fmt.Errorf("%w: %s: %w", ErrPreset, a.Name, err)
			}
		}
		id := "p" + strconv.FormatUint(next.NextID, 10)
		next.NextID++
		next.Presets = append(next.Presets, FirewallPreset{ID: id, Name: a.Name, Rules: st, UpdatedAt: now, Revision: rev})
		added = append(added, id)
	}
	if len(next.Presets) > MaxFirewallPresets {
		return nil, nil, presetErr("at most %d presets", MaxFirewallPresets)
	}
	names := map[string]string{}
	for _, x := range next.Presets {
		if other, dup := names[x.Name]; dup {
			return nil, nil, presetErr("%s and %s have the same name", other, x.ID)
		}
		names[x.Name] = x.ID
	}
	return next, added, nil
}
