// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// A file transfer refusal carries why only for the reasons
// VolumeFileExplain gives, only on a refusing reply, and sfcli's error line
// (Error.Error) shows it.
func TestVolumeFileReplyRefusal(t *testing.T) {
	if volumeFileRefusal(access.ErrDenied, "f") != nil || volumeFileRefusal(nil, "f") != nil {
		t.Fatal("reason without an explanation")
	}
	why := volumeFileRefusal(control.ErrVolumeOwnerNotReady, "file-1")
	if why == nil || why.Code != api.RefuseNotRunning {
		t.Fatal(why)
	}
	if r := volumeFileRefusal(control.ErrVolumeFileChanged, "file-1"); r == nil || r.Code != api.RefuseRecordChanged {
		t.Fatal(r)
	}
	if !(VolumeFileReply{Schema: 1, ID: "file-1", Code: "denied", Refusal: why}).refusalValid() {
		t.Fatal("refusal on denied")
	}
	for _, code := range []string{"ready", "ok"} {
		if (VolumeFileReply{Schema: 1, ID: "file-1", Code: code, Refusal: why}).refusalValid() {
			t.Fatal("refusal on", code)
		}
	}
	if (VolumeFileReply{Schema: 1, ID: "file-1", Code: "denied", Refusal: &api.Refusal{Code: "bad code"}}).refusalValid() {
		t.Fatal("malformed refusal")
	}
	e := &Error{Code: "denied", Phase: sfcp.Completed, Refusal: why}
	if !strings.Contains(e.Error(), "NOT_RUNNING") || !strings.Contains(e.Error(), "volume-file file-1") {
		t.Fatal(e.Error())
	}
}
