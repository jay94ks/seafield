// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/registryclient"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// An image whose source cannot serve it is explained with the source
// named: SOURCE_OFF when turned off or removed, NOT_RUNNING when not ready; the reply carries it only when refusing, and sfcli's
// error line shows it.
func TestImageContentRefusal(t *testing.T) {
	for code, want := range map[string]string{"SOURCE_DISABLED": api.RefuseSourceOff, "SOURCE_REVOKED": api.RefuseSourceOff, "SOURCE_NOT_READY": api.RefuseNotRunning, "UNAVAILABLE": api.RefuseNotRunning} {
		r := imageContentRefusal("shop", control.ImageResolveTarget{Code: code, Source: "private", Normalized: "registry.example/shop/web:1"})
		if r == nil || r.Code != want || !r.Valid() || !strings.Contains(r.Reason, "private") {
			t.Fatal(code, r)
		}
	}
	if r := imageContentRefusal("shop", control.ImageResolveTarget{Code: "INVALID_IMAGE"}); r != nil {
		t.Fatal("reason for a request error", r)
	}
	why := imageContentRefusal("shop", control.ImageResolveTarget{Code: "UNAVAILABLE", Source: "private", Normalized: "registry.example/shop/web:1"})
	var q registryclient.ContentQuery
	if !(ImageContentReply{Schema: 1, Code: "denied", Refusal: why}).valid(q) {
		t.Fatal("refusal on denied")
	}
	if (ImageContentReply{Schema: 1, Code: "ok", Info: &registryclient.ContentInfo{}, Refusal: why}).valid(q) {
		t.Fatal("refusal on ok")
	}
	if (ImageContentReply{Schema: 1, Code: "denied", Refusal: &api.Refusal{Code: "bad code"}}).valid(q) {
		t.Fatal("malformed refusal")
	}
	e := &Error{Code: "denied", Phase: sfcp.Completed, Refusal: why}
	if !strings.Contains(e.Error(), "NOT_RUNNING") || !strings.Contains(e.Error(), "image registry.example/shop/web:1") {
		t.Fatal(e.Error())
	}
}
