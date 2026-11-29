// SPDX-License-Identifier: Apache-2.0

package server

import (
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/web/store"
)

// The cluster's display name (canvas v2 top bar, 설정 > 일반): a label the
// web keeps in its own store; sfcd never sees it. Every login reads it with
// GET /auth/session; only a system administrator changes it.

const clusterNameMax = 40 // characters

// checkClusterName trims the name and refuses control characters and
// names longer than clusterNameMax. "" clears the name.
func checkClusterName(in string) (string, error) {
	name := strings.TrimSpace(in)
	if utf8.RuneCountInString(name) > clusterNameMax {
		return "", invalid("displayName: at most 40 characters")
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", invalid("displayName: no control characters or line breaks")
	}
	return name, nil
}

type clusterNameView struct {
	DisplayName string `json:"displayName,omitempty"`
	Revision    uint64 `json:"revision"`
	UpdatedBy   string `json:"updatedBy,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

func newClusterNameView(v store.ClusterName) clusterNameView {
	out := clusterNameView{DisplayName: v.DisplayName, Revision: v.Revision, UpdatedBy: v.UpdatedBy}
	if !v.UpdatedAt.IsZero() {
		out.UpdatedAt = rfc3339(v.UpdatedAt)
	}
	return out
}

// PUT /system/cluster-name {displayName, expected} → {displayName?,
// revision, updatedBy, updatedAt}. System administrators only; expected is
// the revision read (409 when it moved).
func (s *Server) handlePutClusterName(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		DisplayName *string `json:"displayName"`
		Expected    *uint64 `json:"expected"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.requireAdmin(w, r, ws) {
		return
	}
	if req.DisplayName == nil || req.Expected == nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "displayName and expected are required")
		return
	}
	name, err := checkClusterName(*req.DisplayName)
	if err != nil {
		s.writeBackendError(w, ws, err)
		return
	}
	before, err := s.opt.Store.GetClusterName()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	after, err := s.opt.Store.PutClusterName(name, *req.Expected, ws.user.Username, s.now())
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, "conflict", "the name changed since it was read")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(ws, "", "web-settings", "update", "cluster-name", map[string]string{"displayName": before.DisplayName}, map[string]string{"displayName": after.DisplayName})
	writeJSON(w, http.StatusOK, newClusterNameView(after))
}
