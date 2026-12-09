// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"encoding/json"
	"maps"
	"sort"
	"strings"
	"time"
)

// SlotHold is a temporary stop of a tree slot (or one entry of it) on this
// node (devel/design/ingress-tree/operations.md, 켜기·끄기 두 가지). It is
// not in Raft: it applies at once, even without a quorum, and ends at
// Until (unix seconds, at most a day ahead) without a restart. It is kept
// in the node's ingress store, so a restart before Until keeps it.
type SlotHold struct {
	Slot  string
	Entry string `json:",omitempty"`
	Until uint64
	At    uint64
	// By is the user who set it; Reason is theirs.
	By     string
	Reason string `json:",omitempty"`
}

// SlotHoldMax is the longest hold.
const SlotHoldMax = 24 * 60 * 60

const slotHoldPrefix = "tree-hold/"

func slotHoldKey(slot, entry string) string { return slot + "\x00" + entry }

func (h SlotHold) valid(now uint64) bool {
	return validTreeID(h.Slot) && (h.Entry == "" || validTreeID(h.Entry)) && h.Until > now && h.Until <= now+SlotHoldMax && h.By != "" && len(h.By) <= 256 && len(h.Reason) <= 1024
}

func validTreeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if c != '-' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

func (m *Manager) loadSlotHolds() error {
	rows, err := m.db.Scan(slotHoldPrefix)
	if err != nil {
		return err
	}
	holds := map[string]SlotHold{}
	for _, raw := range rows {
		var h SlotHold
		if json.Unmarshal(raw, &h) != nil {
			continue // an unreadable hold is dropped, never kept as a stop
		}
		holds[slotHoldKey(h.Slot, h.Entry)] = h
	}
	m.slotHolds.Store(&holds)
	return nil
}

// HoldSlot stops slot (entry "" for the whole slot) on this node until
// h.Until. A second hold on the same place replaces the first.
func (m *Manager) HoldSlot(h SlotHold) error {
	now := uint64(time.Now().Unix())
	if !h.valid(now) {
		return ErrRoute
	}
	h.At = now
	raw, _ := json.Marshal(h)
	return m.writeSlotHold(h.Slot, h.Entry, raw, &h, now)
}

// ResumeSlot removes the hold on slot/entry (resume only lifts a hold, it
// never turns on what a vote turned off).
func (m *Manager) ResumeSlot(slot, entry string) error {
	if !validTreeID(slot) || entry != "" && !validTreeID(entry) {
		return ErrRoute
	}
	return m.writeSlotHold(slot, entry, nil, nil, uint64(time.Now().Unix()))
}

func (m *Manager) writeSlotHold(slot, entry string, raw []byte, h *SlotHold, now uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrRoute
	}
	next := map[string]SlotHold{}
	if old := m.slotHolds.Load(); old != nil {
		next = maps.Clone(*old)
	}
	write := map[string][]byte{slotHoldPrefix + slot + "/" + entry: raw}
	// Expired holds go with the next write.
	for k, old := range next {
		if old.Until <= now {
			delete(next, k)
			write[slotHoldPrefix+old.Slot+"/"+old.Entry] = nil
		}
	}
	if h != nil {
		next[slotHoldKey(slot, entry)] = *h
	} else {
		delete(next, slotHoldKey(slot, entry))
	}
	if err := m.db.Write(write); err != nil {
		return err
	}
	m.slotHolds.Store(&next)
	return nil
}

// slotHeld reports a live hold on slot/entry.
func (m *Manager) slotHeld(slot, entry string, now uint64) bool {
	holds := m.slotHolds.Load()
	if holds == nil {
		return false
	}
	h, ok := (*holds)[slotHoldKey(slot, entry)]
	return ok && h.Until > now
}

// SlotHolds lists the live holds, by slot then entry.
func (m *Manager) SlotHolds() []SlotHold {
	holds := m.slotHolds.Load()
	if holds == nil {
		return nil
	}
	now := uint64(time.Now().Unix())
	var out []SlotHold
	for _, h := range *holds {
		if h.Until > now {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.Compare(out[i].Slot+"\x00"+out[i].Entry, out[j].Slot+"\x00"+out[j].Entry) < 0
	})
	return out
}
