// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func validAdoptCheck(q api.AdoptCheckQuery) bool {
	if q.SystemRange {
		return lifecycle.ValidID(q.Node) && q.Native == "" && q.Owner == "" && !q.Stop() && len(q.OldSockets) == 0 && !q.Fixed() && q.FixedRoot == "" && len(q.Images) == 0
	}
	if len(q.Images) != 0 {
		if !lifecycle.ValidID(q.Node) || !api.ImageQuestionFits(q.Images) || q.Native != "" || q.Owner != "" || q.Stop() || len(q.OldSockets) != 0 || q.Fixed() || q.FixedRoot != "" {
			return false
		}
		for _, w := range q.Images {
			if w.Ref == "" || len(w.Ref) > 512 || len(w.Task) > 512 || strings.ContainsAny(w.Ref+w.Task, "\x00\r\n ") {
				return false
			}
		}
		return true
	}
	if q.Fixed() {
		return lifecycle.ValidID(q.Node) && q.Native == "" && q.Owner == "" && !q.Stop() && len(q.OldSockets) == 0 && q.ExportDigest != [32]byte{} &&
			q.FixedRoot != "" && len(q.FixedRoot) <= 256 && len(q.FixedPath) <= 4096 && filepath.IsAbs(q.FixedPath) && filepath.Clean(q.FixedPath) == q.FixedPath && !strings.ContainsAny(q.FixedPath, "\x00\r\n")
	}
	if q.FixedRoot != "" {
		return false
	}
	if q.Stop() {
		return lifecycle.ValidID(q.Node) && q.Native == "" && q.Owner == "" && q.ExportDigest != [32]byte{} && validOldRoot(q.OldRoot, q.OldSockets)
	}
	return len(q.OldSockets) == 0 && lifecycle.ValidID(q.Node) && q.Native != "" && len(q.Native) <= 256 && q.Owner != "" && len(q.Owner) <= 256 && q.ExportDigest != [32]byte{}
}

// validOldRoot bounds a stop question: absolute, clean paths and a few sockets.
func validOldRoot(root string, sockets []string) bool {
	ok := func(p string, max int) bool {
		return p != "" && len(p) <= max && filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsAny(p, "\x00\r\n")
	}
	if !ok(root, 1024) || len(sockets) > api.MaxOldSockets {
		return false
	}
	for _, s := range sockets {
		if !ok(s, 107) {
			return false
		}
	}
	return true
}

// AdoptCheckMethod: a system administrator asks the node that holds an old
// cluster's volume for its signed check. The call is read only.
var _ = define(api.AdoptCheckMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q api.AdoptCheckQuery) (api.AdoptCheckReply, string) {
	if !validAdoptCheck(q) {
		logsub.Changed(logsub.Vault, "adopt-check/user-invalid", "adopt-check: the question is malformed (node, volume name, owner or export digest)")
		return api.AdoptCheckReply{}, "invalid"
	}
	owner, err := s.Policy.NodeDirsRead(view.State, session, time.Now().Unix(), q.Node)
	if err != nil {
		logsub.Changed(logsub.Vault, "adopt-check/user-denied", "adopt-check: denied: the session is not a system administrator or node %s is not a member", q.Node)
		return api.AdoptCheckReply{}, "denied"
	}
	if s.AdoptChecker == nil {
		logsub.Changed(logsub.Vault, "adopt-check/user-unavailable", "adopt-check: this server cannot ask nodes")
		return api.AdoptCheckReply{}, "unavailable"
	}
	out, err := s.AdoptChecker(ctx, q, owner)
	if err != nil {
		logsub.Changed(logsub.Vault, "adopt-check/user-unavailable", "adopt-check: node %s could not be asked: %v", q.Node, err)
		return api.AdoptCheckReply{}, "unavailable"
	}
	logsub.ClearChanged(logsub.Vault, "adopt-check/user-unavailable")
	return out, "ok"
})

// AdoptCheck asks a node for the signed check of an old cluster's volume.
func (c Client) AdoptCheck(ctx context.Context, peer sfcp.Peer, session access.Session, q api.AdoptCheckQuery) (api.AdoptCheckReply, error) {
	return call(ctx, c, peer, session, api.AdoptCheckMethod, q)
}
