// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/volumearchive"
)

// archiveKeyCode maps what the committed state says to a fixed refusal.
func archiveKeyCode(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, access.ErrDenied):
		return "denied"
	case errors.Is(err, control.ErrArchiveKeyEnded):
		return refuse("conflict", "ARCHIVE_KEY_ENDED")
	case errors.Is(err, control.ErrArchiveKeyNoSeal):
		return refuse("conflict", "ARCHIVE_KEY_NO_SEAL_KEY")
	}
	return "unavailable"
}

// archiveKeyRefusals are every code archiveKeyCode can return besides "ok".
var archiveKeyRefusals = []error{access.ErrDenied, control.ErrArchiveKeyEnded, control.ErrArchiveKeyNoSeal, errors.New("unavailable")}

// clearArchiveKeyUserLogs lets a refusal that came back be logged again: the
// handler passed, so every code it can log under is cleared.
func clearArchiveKeyUserLogs() {
	for _, err := range archiveKeyRefusals {
		logsub.ClearChanged(logsub.Vault, "archive-key/user-"+archiveKeyCode(err))
	}
}

func validArchiveKeySelection(scope control.VolumeArchiveSelection) bool {
	return volumearchive.ValidID(scope.ID) && scope.Scope.Tenant != ""
}

// VolumeArchiveKeyMethod: a system administrator asks for what it takes to give
// an archive's data key to its owner node again. Everything but the package
// header's boxes is read from the committed state; the boxes are the owner's
// answer, which the tool checks against that state.
var _ = define(api.VolumeArchiveKeyMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.VolumeArchiveKeyQuery) (api.VolumeArchiveKeyReply, string) {
	sel := control.VolumeArchiveSelection{Scope: q.Scope, ID: q.ID}
	if !validArchiveKeySelection(sel) {
		return api.VolumeArchiveKeyReply{}, "invalid"
	}
	row, err := s.Policy.VolumeArchiveKey(view.State, session, time.Now().Unix(), sel)
	if code := archiveKeyCode(err); code != "ok" {
		logsub.Changed(logsub.Vault, "archive-key/user-"+code, "volume archive key: refused: %s", code)
		return api.VolumeArchiveKeyReply{}, code
	}
	if s.ArchiveKeyReader == nil {
		return api.VolumeArchiveKeyReply{}, "unavailable"
	}
	read, refusal, err := s.ArchiveKeyReader(ctx, row)
	if refusal != "" {
		return api.VolumeArchiveKeyReply{}, refuse("conflict", refusal)
	}
	if err != nil {
		logsub.Changed(logsub.Vault, "archive-key/user-unavailable", "volume archive key: the owner node %s could not be asked: %v", row.Archive.Binding.Source.Owner.Node, err)
		return api.VolumeArchiveKeyReply{}, "unavailable"
	}
	clearArchiveKeyUserLogs()
	return api.VolumeArchiveKeyReply{Archive: row.Archive, Revision: row.Revision, SealKey: row.SealKey, OtherScopes: row.OtherScopes, Boxes: read.Boxes, Seal: read.Seal, Keys: row.Keys}, "ok"
})

// VolumeArchiveKeyPutMethod hands the sealed data key to the owner node. The
// owner opens it, proves it against the package and keeps it; nothing is
// written to the cluster's state.
var _ = define(api.VolumeArchiveKeyPutMethod, false, func(ctx context.Context, s Service, view cluster.View, session access.Session, p api.VolumeArchiveKeyPut) (api.VolumeArchiveKeyDone, string) {
	sel := control.VolumeArchiveSelection{Scope: p.Scope, ID: p.ID}
	if !validArchiveKeySelection(sel) || len(p.Box) == 0 || len(p.Box) > 4096 || p.SealKey == ([32]byte{}) {
		return api.VolumeArchiveKeyDone{}, "invalid"
	}
	row, err := s.Policy.VolumeArchiveKey(view.State, session, time.Now().Unix(), sel)
	if code := archiveKeyCode(err); code != "ok" {
		logsub.Changed(logsub.Vault, "archive-key/user-"+code, "volume archive key: refused: %s", code)
		return api.VolumeArchiveKeyDone{}, code
	}
	if row.SealKey != p.SealKey {
		return api.VolumeArchiveKeyDone{}, refuse("conflict", "ARCHIVE_KEY_SEAL_CHANGED")
	}
	if s.ArchiveKeyPutter == nil {
		return api.VolumeArchiveKeyDone{}, "unavailable"
	}
	done, refusal, err := s.ArchiveKeyPutter(ctx, row, p)
	if refusal != "" {
		return api.VolumeArchiveKeyDone{}, refuse("conflict", refusal)
	}
	if err != nil {
		logsub.Changed(logsub.Vault, "archive-key/user-unavailable", "volume archive key: the owner node %s could not be asked: %v", row.Archive.Binding.Source.Owner.Node, err)
		return api.VolumeArchiveKeyDone{}, "unavailable"
	}
	clearArchiveKeyUserLogs()
	return done, "ok"
})

// VolumeArchiveKey reads what a rekey needs.
func (c Client) VolumeArchiveKey(ctx context.Context, peer sfcp.Peer, session access.Session, q api.VolumeArchiveKeyQuery) (api.VolumeArchiveKeyReply, error) {
	return call(ctx, c, peer, session, api.VolumeArchiveKeyMethod, q)
}

// VolumeArchiveKeyPut gives the owner node the sealed data key.
func (c Client) VolumeArchiveKeyPut(ctx context.Context, peer sfcp.Peer, session access.Session, p api.VolumeArchiveKeyPut) (api.VolumeArchiveKeyDone, error) {
	return call(ctx, c, peer, session, api.VolumeArchiveKeyPutMethod, p)
}
