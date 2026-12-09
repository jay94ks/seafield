// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// BackupStoresMethod reads the backup stores (control.ReadBackupStores).
var _ = define(api.BackupStoresMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, q control.BackupStoresQuery) (control.BackupStoresView, string) {
	v, err := s.Policy.ReadBackupStores(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return control.BackupStoresView{}, "denied"
	}
	return v, "ok"
})

// BackupStores reads the backup stores through target.
func (c Client) BackupStores(ctx context.Context, target sfcp.Peer, session access.Session, q control.BackupStoresQuery) (control.BackupStoresView, error) {
	r, err := call(ctx, c, target, session, api.BackupStoresMethod, q)
	if err == nil && !r.Valid() {
		return control.BackupStoresView{}, sfcp.ErrFrame
	}
	return r, err
}
