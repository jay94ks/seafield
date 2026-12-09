// SPDX-License-Identifier: Apache-2.0

package sfc

import "github.com/jay94ks/seafield/internal/cluster/control"

// Backup store changes (control/backup-stores): payloads
// control.BackupStoreAdd, control.BackupStoreSet and
// control.BackupStoreSelection; Expected the book revision.
const (
	ActionAddBackupStore    = control.AddBackupStoreAction
	ActionSetBackupStore    = control.SetBackupStoreAction
	ActionRemoveBackupStore = control.RemoveBackupStoreAction
)
