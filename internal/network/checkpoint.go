// SPDX-License-Identifier: Apache-2.0

package network

import (
	"fmt"
	"sort"
)

type Generation struct {
	Endpoint string
	Value    uint64
}
type Journal struct {
	Schema      uint8
	Capacity    int
	Pools       []Pool
	Allocations []Allocation
	Floors      []Generation
	// Left names the allocations a takeover set aside (Book.SetAside).
	Left []Generation `json:",omitempty"`
}

func (b Book) Checkpoint() Journal {
	j := Journal{Schema: 1, Capacity: b.capacity}
	for _, p := range b.pools {
		j.Pools = append(j.Pools, p)
	}
	b.each(func(a Allocation) bool {
		j.Allocations = append(j.Allocations, a)
		return true
	})
	for id, g := range b.floors {
		j.Floors = append(j.Floors, Generation{id, g})
	}
	for id, a := range b.left {
		j.Left = append(j.Left, Generation{id, a.Generation})
	}
	sort.Slice(j.Left, func(i, k int) bool { return j.Left[i].Endpoint < j.Left[k].Endpoint })
	sort.Slice(j.Pools, func(i, k int) bool { return j.Pools[i].ID < j.Pools[k].ID })
	// An endpoint's older generation first, so Restore rebuilds it the
	// same way it was reserved.
	sort.Slice(j.Allocations, func(i, k int) bool {
		x, y := j.Allocations[i], j.Allocations[k]
		return x.Endpoint < y.Endpoint || x.Endpoint == y.Endpoint && x.Generation < y.Generation
	})
	sort.Slice(j.Floors, func(i, k int) bool { return j.Floors[i].Endpoint < j.Floors[k].Endpoint })
	return j
}
func Restore(j Journal) (Book, error) {
	b, _, err := restore(j)
	return b, err
}

// RestoreDetail names which pool, endpoint or floor j fails Restore on, or
// "" when it restores. For a person reading a log only: Restore's errors
// stay the bare ones, since a committed result may keep their text.
func RestoreDetail(j Journal) string {
	_, detail, _ := restore(j)
	return detail
}

func restore(j Journal) (Book, string, error) {
	b, err := NewBook(j.Capacity)
	if err != nil || j.Schema != 1 {
		return Book{}, fmt.Sprintf("schema %d capacity %d", j.Schema, j.Capacity), ErrPolicy
	}
	seen := map[string]bool{}
	for _, p := range j.Pools {
		if seen[p.ID] {
			return Book{}, "pool " + p.ID + " twice", ErrPolicy
		}
		seen[p.ID] = true
		p.Draining = false
		b, err = b.AddPool(p)
		if err != nil {
			return Book{}, fmt.Sprintf("pool %s: %v", p.ID, err), err
		}
	}
	left := map[Generation]bool{}
	for _, l := range j.Left {
		left[l] = true
	}
	var aside []Allocation
	held := map[string]uint64{}
	for _, a := range j.Allocations {
		if left[Generation{a.Endpoint, a.Generation}] {
			aside = append(aside, a)
			continue
		}
		if last, ok := held[a.Endpoint]; ok && last >= a.Generation {
			return Book{}, fmt.Sprintf("endpoint %s generation %d after %d", a.Endpoint, a.Generation, last), ErrPolicy
		}
		held[a.Endpoint] = a.Generation
		p, ok := b.pools[a.Pool]
		if !ok {
			return Book{}, fmt.Sprintf("endpoint %s holds %s in pool %s, which is gone", a.Endpoint, a.Address, a.Pool), ErrPolicy
		}
		var actual Allocation
		b, actual, err = b.reserve(a.Endpoint, a.Owner, p.Network, a.Pool, a.Generation, a.Address, true)
		if err != nil || actual != a {
			return Book{}, fmt.Sprintf("endpoint %s address %s in pool %s does not reserve again: %v", a.Endpoint, a.Address, a.Pool, err), ErrPolicy
		}
	}
	if len(aside) != len(j.Left) {
		return Book{}, "a set aside allocation is missing", ErrPolicy
	}
	for _, a := range aside {
		p, ok := b.pools[a.Pool]
		_, twice := b.left[a.Endpoint]
		_, used := b.AllocationAt(a.Address)
		_, held := b.AllocationOf(a.Endpoint, a.Generation)
		if !ok || twice || used || held || p.Owner != a.Owner || !usable(p, a.Address) || b.Count() >= b.capacity {
			return Book{}, fmt.Sprintf("set aside endpoint %s generation %d does not hold %s again", a.Endpoint, a.Generation, a.Address), ErrPolicy
		}
		b.left[a.Endpoint] = a
		b.floors[a.Endpoint] = max(b.floors[a.Endpoint], a.Generation)
	}
	seen = map[string]bool{}
	for _, f := range j.Floors {
		if f.Endpoint == "" || f.Value == 0 || seen[f.Endpoint] || b.floors[f.Endpoint] != 0 && b.floors[f.Endpoint] != f.Value {
			return Book{}, fmt.Sprintf("floor of endpoint %q", f.Endpoint), ErrPolicy
		}
		seen[f.Endpoint] = true
		b.floors[f.Endpoint] = f.Value
	}
	for _, held := range []map[string]Allocation{b.allocations, b.left} {
		for id := range held {
			if !seen[id] {
				return Book{}, "endpoint " + id + " has no floor", ErrPolicy
			}
		}
	}
	for _, p := range j.Pools {
		if p.Draining {
			b, err = b.DrainPool(p.ID, p.Owner)
			if err != nil {
				return Book{}, fmt.Sprintf("drain pool %s: %v", p.ID, err), err
			}
		}
	}
	return b, "", nil
}
