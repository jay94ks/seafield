// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// reduceListenerLost records that listeners of one key were lost with their
// node. It accepts the report only for an owner whose server is no longer a
// member, so no one can sign for the listener any more. From this entry on no
// command of the lost step can take effect (none is pending for it).
func (p Policy) reduceListenerLost(s state.State, cmd state.Command, r AppProgress, a Apps, entry appEntry) (map[string][]byte, state.Code) {
	if !cmd.Uses(buildinfo.From(buildinfo.AppLostListenerV1)) {
		p.note("recording a lost listener needs the app-lost-listener feature")
		return p.noteAt(state.Invalid)
	}
	members, err := p.Members(s)
	if err != nil || !members.WorkKey(r.Reporter) {
		p.note("listener-lost of " + r.Key + ": the reporter is not a working server")
		return p.noteAt(state.Forbidden)
	}
	updated := entry.Inventory
	marked := false
	for _, l := range entry.Inventory.HeldListeners() {
		if l.Key != r.Key || members.PresentKey(l.Owner) {
			continue
		}
		// A command that already took effect is collected first: its result
		// decides what is left of the listener.
		if e, ok := updated.Execution(); ok {
			if stage, ok := e.StageCommand(l.Key); ok && stage.Command != nil && stage.Result == nil {
				if _, done := s.LookupResult(*stage.Command); done {
					return state.Refuse("the lost listener's command already has a result that is not collected yet")
				}
			}
		}
		if old, ok := updated.OpenAbandoned()[l.Key]; ok && old.Step.Owner == l.Owner {
			if updated, err = updated.AbandonedLost(updated.Revision(), l.Key, old.Result.Generation, s.Index()); err != nil {
				return appRefusal("the abandoned generation cannot be closed", err)
			}
			marked = true
		}
		if next, err := updated.LoseListeners(updated.Revision(), l.Key, l.Owner, s.Index()); err == nil {
			updated, marked = next, true
		}
	}
	if !marked {
		return state.Refuse("no listener of that key is held by a removed server")
	}
	entry.Inventory = updated
	a.entries[appKey(r.Tenant, r.App)] = entry
	return p.appsCheckpoint(s, a, r.At)
}

// DropCleanedLosses takes out of rows the lost listeners a node cleanup has
// already let go.
func (p Policy) DropCleanedLosses(s state.State, rows []AppView) {
	for n := range rows {
		rows[n].LostListeners = slices.DeleteFunc(rows[n].LostListeners, func(l deployment.ListenerLoss) bool {
			_, _, done := p.abandonedBy(s, l.Key, l.Generation)
			return done
		})
	}
}
