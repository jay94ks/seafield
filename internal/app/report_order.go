// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"slices"
	"sync"
)

// reportOrder orders the items of a list from which a pass sends one report,
// so that a refused report does not hold the ones after it: items whose
// report was not refused keep their place at the front, the refused ones
// follow, the longest waiting first. A refusal holds for its mark only (the
// revision the report was built from), and a refused item is still sent when
// nothing before it has a report to send.
type reportOrder struct {
	mu   sync.Mutex
	next uint64
	held map[string]refusedReport
}

type refusedReport struct {
	mark string
	at   uint64
}

// order returns the indices of the n items of id in the order to try them.
func (o *reportOrder) order(n int, id func(int) (key, mark string)) []int {
	o.mu.Lock()
	defer o.mu.Unlock()
	at := make([]uint64, n)
	out := make([]int, n)
	for i := range n {
		key, mark := id(i)
		out[i] = i
		if held, ok := o.held[key]; ok && held.mark == mark {
			at[i] = held.at
		}
	}
	slices.SortStableFunc(out, func(a, b int) int { return cmp.Compare(at[a], at[b]) })
	return out
}

// sent records how the report of key at mark ended.
func (o *reportOrder) sent(key, mark string, err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil {
		delete(o.held, key)
		return
	}
	if o.held == nil {
		o.held = map[string]refusedReport{}
	}
	o.next++
	o.held[key] = refusedReport{mark, o.next}
}
