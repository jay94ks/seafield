// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"slices"
)

// Loss records that the node of a listener left the cluster by force. The
// listener's owner key is the one in its claim or plan step, so a server that
// later joins under the same name is not covered.
type Loss struct {
	// Revision is the cluster revision that recorded the loss.
	Revision uint64
}

// LostListener is a listener that was lost: the object, its node and the key
// the node held.
type LostListener struct {
	Key, Node string
	Owner     [32]byte
}

// HeldListeners are the listeners that still need their owner: unfinished
// steps of the active deploy, unremoved claims and generations a takeover
// left behind, none of them marked lost. Each key is named once.
func (a Inventory) HeldListeners() []LostListener {
	var out []LostListener
	seen := map[LostListener]bool{}
	add := func(s Step) {
		l := LostListener{Key: s.Key, Node: s.Node, Owner: s.Owner}
		if s.Kind == "ingress" && !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	for _, c := range a.d.Claims {
		if !c.Removed && c.Lost == nil {
			add(c.Step)
		}
	}
	if e, ok := a.Execution(); ok {
		for i, s := range e.d.Stages {
			if s.Lost == nil && e.d.CompletedAt == 0 && !e.d.Closed {
				add(e.d.Plan.Steps[i])
			}
		}
	}
	open := a.OpenAbandoned()
	for _, key := range slices.Sorted(maps.Keys(open)) {
		add(open[key].Step)
	}
	return out
}

// LoseListeners marks every listener of key that owner held as lost at
// revision: the claim, the active deploy's step (no command of it can be
// sent or take effect afterwards) and the retirement target that was made
// from the claim. A generation a takeover left behind is closed by the caller.
func (a Inventory) LoseListeners(expected uint64, key string, owner [32]byte, revision uint64) (Inventory, error) {
	if expected != a.d.Revision || owner == ([32]byte{}) || revision == 0 {
		return a, ErrInputs
	}
	n, err := a.clone()
	if err != nil {
		return a, err
	}
	marked := false
	mark := func(c *Claim) {
		if c.Step.Key == key && c.Step.Kind == "ingress" && c.Step.Owner == owner && !c.Removed && c.Lost == nil {
			c.Lost, marked = &Loss{Revision: revision}, true
		}
	}
	for i := range n.d.Claims {
		mark(&n.d.Claims[i])
	}
	if r := n.d.Retirement; r != nil {
		for i := range r.Targets {
			mark(&r.Targets[i].Original)
		}
	}
	if e := n.d.Active; e != nil && e.CompletedAt == 0 && !e.Closed {
		for i := range e.Stages {
			s, step := &e.Stages[i], e.Plan.Steps[i]
			if s.Key != key || step.Kind != "ingress" || step.Owner != owner || s.Lost != nil {
				continue
			}
			s.Lost, marked = &Loss{Revision: revision}, true
			s.Journal.Pending = nil
			s.Replay = nil
			// A kept listener's view is of the lost one.
			s.Kept, s.Observation = nil, nil
		}
		if marked {
			e.Revision++
		}
	}
	if !marked {
		return a, ErrInputs
	}
	n.d.Revision++
	return n, nil
}

// Lost reports whether key is a step of a listener whose node was removed.
func (e Execution) Lost(key string) bool {
	i := e.index(key)
	return i >= 0 && e.d.Stages[i].Lost != nil
}

// ListenerLoss is one listener the app lost with its server and still records.
type ListenerLoss struct {
	Key, Node string
	// Generation is the object generation the claim holds, zero for a step
	// that was never applied.
	Generation uint64 `json:",omitempty"`
}

// ListenerLosses are the lost listeners of the app: claims not yet retired
// and steps of the active deploy, each key once, in key order.
func (a Inventory) ListenerLosses() []ListenerLoss {
	found := map[string]ListenerLoss{}
	if e, ok := a.Execution(); ok {
		for i, s := range e.d.Stages {
			if s.Lost != nil {
				found[s.Key] = ListenerLoss{Key: s.Key, Node: e.d.Plan.Steps[i].Node}
			}
		}
	}
	for _, c := range a.d.Claims {
		if c.Lost != nil && !c.Removed {
			found[c.Step.Key] = ListenerLoss{Key: c.Step.Key, Node: c.Step.Node, Generation: c.Result.Generation}
		}
	}
	var out []ListenerLoss
	for _, key := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[key])
	}
	return out
}
