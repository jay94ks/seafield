// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

// fakeUploads keeps uploads as the cluster does. cut, when not 0, drops the
// connection from that change on.
type fakeUploads struct {
	cut, sent int
	rows      map[string]uint64 // upload ID -> revision
}

func (f *fakeUploads) change(_, action string, expected uint64, payload any) (string, string, error) {
	f.sent++
	if f.cut != 0 && f.sent >= f.cut {
		return "", "", errors.New("connection lost")
	}
	switch p := payload.(type) {
	case control.AppUploadBegin:
		if _, ok := f.rows[p.ID]; ok || expected != 0 {
			return "CONFLICT", "the upload exists", nil
		}
		f.rows[p.ID] = 1
	case control.AppUploadPart:
		if f.rows[p.ID] != expected {
			return "CONFLICT", "revision", nil
		}
		f.rows[p.ID]++
	case control.AppUploadSelection:
		if f.rows[p.ID] != expected {
			return "CONFLICT", "revision", nil
		}
		delete(f.rows, p.ID)
	case control.AppAdopt:
		if action != control.AdoptAppAction {
			return "BAD", action, nil
		}
		delete(f.rows, p.Upload)
	}
	return "", "", nil
}

func (f *fakeUploads) upload(_, id string) (uint64, bool, error) {
	if f.cut != 0 && f.sent >= f.cut {
		return 0, false, errors.New("connection lost")
	}
	r, ok := f.rows[id]
	return r, ok, nil
}

func (f *fakeUploads) warn(string, ...any) {}

func TestAdoptAppLeavesNoUpload(t *testing.T) {
	data, err := json.Marshal(control.AppAdoptionData{Tenant: "t", App: "web", Document: strings.Repeat("x", 2*deployment.ArtifactPartBytes)})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "apps", OldID: "t/web", Data: data, Digest: "d"}
	f := &fakeUploads{rows: map[string]uint64{}, cut: 3} // begin and one part arrive
	if _, _, err := adoptApp(f, a, "first"); err == nil || len(f.rows) != 1 {
		t.Fatal(err, f.rows)
	}
	f.cut = 0
	if code, why, err := adoptApp(f, a, "second"); err != nil || code != "" || len(f.rows) != 0 {
		t.Fatal(code, why, err, f.rows)
	}
	// A refused part is discarded in the same run.
	f.rows[appUploadID(a)] = 7
	f.sent, f.cut = 0, 0
	if _, _, err := adoptApp(&refusePart{f}, a, "third"); err == nil || len(f.rows) != 0 {
		t.Fatal(err, f.rows)
	}
}

type refusePart struct{ *fakeUploads }

func (r *refusePart) change(id, action string, expected uint64, payload any) (string, string, error) {
	if action == "put-app-part" {
		return "REFUSED", "no", nil
	}
	return r.fakeUploads.change(id, action, expected, payload)
}
