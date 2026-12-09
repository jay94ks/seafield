// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// BackupStoresMethod reads the backup stores (control/backup-stores): every
// store for a system administrator, or with Tenant the stores that tenant's
// Volume managers may choose. Changes are the management changes
// add-backup-store, set-backup-store and remove-backup-store.
var BackupStoresMethod = Method[control.BackupStoresQuery, control.BackupStoresView]{Name: "backup-stores"}
