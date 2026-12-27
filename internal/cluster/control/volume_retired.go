// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"

	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A Volume's name is taken again by a later generation. The deleted row moves
// to the retired list while a backup names it; only the backup checks read
// that list. A retired row leaves with the last record that names it.

// backupRow is the row a backup of scope was made from: the current one, or
// the retired one of that generation.
func (v Volumes) backupRow(scope volumes.Scope) (registeredVolume, bool) {
	if e, ok := v.entries[volumeKey(scope)]; ok && e.State.Scope() == scope {
		return e, true
	}
	e, ok := v.retired[creationKey(scope)]
	return e, ok && e.State.Scope() == scope
}

// backupNames reports whether any backup record is of scope.
func (v Volumes) backupNames(scope volumes.Scope) bool {
	for _, j := range v.backups {
		if j.Binding.Scope == scope {
			return true
		}
	}
	return false
}

// replaceRefusal says why the deleted row old cannot make way for a later
// generation yet, or "".
func replaceRefusal(old registeredVolume) string {
	for _, m := range old.State.Moves() {
		if movePending(m) || m.SourceDeletion == nil || m.SourceDeletion.Gone == nil {
			return "the deleted volume still has copies left by moves; delete them first"
		}
	}
	return ""
}

// dropFinishedBackups removes the finished backup records of scope that no
// restore names.
func (v Volumes) dropFinishedBackups(scope volumes.Scope) {
	for key, j := range v.backups {
		if j.Binding.Scope != scope || j.Phase != "Deleted" && j.Phase != "Failed" && j.Phase != "Cancelled" {
			continue
		}
		named := false
		for _, r := range v.restores {
			named = named || r.Binding.Backup.Scope == scope && r.Binding.Backup.ID == j.Binding.ID
		}
		if !named {
			delete(v.backups, key)
		}
	}
}

// retire clears what names the deleted row at key before another row takes
// the key, and keeps the old row while a backup still names it.
func (v Volumes) retire(key string) {
	old, ok := v.entries[key]
	if !ok {
		return
	}
	scope := old.State.Scope()
	for k, j := range v.moves {
		if j.Binding.Scope == scope {
			delete(v.moves, k)
		}
	}
	for k, r := range v.restores {
		if r.Binding.Target.Scope == scope && !restorePending(r.Phase) {
			delete(v.restores, k)
		}
	}
	for k, j := range v.archives {
		if j.Binding.Scope == scope && archiveTerminal(j.Phase) {
			delete(v.archives, k)
		}
	}
	v.dropFinishedBackups(scope)
	if v.backupNames(scope) {
		old.Grants = nil
		v.retired[creationKey(scope)] = old
	}
}

// releaseRetired drops the retired row of scope once no backup names it.
func (v Volumes) releaseRetired(scope volumes.Scope) {
	if _, ok := v.retired[creationKey(scope)]; !ok {
		return
	}
	v.dropFinishedBackups(scope)
	if !v.backupNames(scope) {
		delete(v.retired, creationKey(scope))
	}
}

func (v Volumes) retiredRows() []registeredVolume {
	keys := make([]string, 0, len(v.retired))
	for k := range v.retired {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]registeredVolume, 0, len(keys))
	for _, k := range keys {
		out = append(out, v.retired[k])
	}
	return out
}

// loadRetired reads the retired list: deleted rows that a backup names and
// that a later generation replaced.
func (p Policy) loadRetired(v Volumes, rows []volumeRow) error {
	last := ""
	for _, row := range rows {
		core, err := volumes.Decode(row.State)
		if err != nil || row.Native.Verify() != nil || core.Scope() != row.Native.Spec.Scope || core.Scope().Cluster != p.Cluster || !core.Deleted() || len(row.Grants) != 0 || len(core.Consumers()) != 0 {
			return ErrCatalog
		}
		key := creationKey(core.Scope())
		current, ok := v.entries[volumeKey(core.Scope())]
		if key <= last || !ok || current.State.Scope().Generation <= core.Scope().Generation {
			return ErrCatalog
		}
		last = key
		v.retired[key] = registeredVolume{Native: row.Native, State: core, DeleteIntent: row.DeleteIntent, RetainedDeletes: row.RetainedDeletes, CapacityBytes: row.CapacityBytes}
	}
	return nil
}
