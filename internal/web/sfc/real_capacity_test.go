// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/userauth"
)

// The web UI shows the capacity sentence the CLI shows: the same formatter.
func TestRealErrorCarriesTheCapacitySentence(t *testing.T) {
	s := deployment.Shortage{Resource: deployment.CapacityMemory, Needed: 256 << 20, Free: 100 << 20}
	in := &deployment.InputError{Code: "NODE_CAPACITY", Resource: s.Resource, Needed: s.Needed, Free: s.Free}
	var out *Error
	if !errors.As(realError("app-plan", &userauth.Error{Code: "invalid", Cause: in}), &out) {
		t.Fatal("not an sfc error")
	}
	if out.InputCode != "NODE_CAPACITY" || out.Detail != s.Text() {
		t.Fatalf("code %q detail %q", out.InputCode, out.Detail)
	}
	if err := realError("app-plan", &userauth.Error{Code: "invalid", Cause: &deployment.InputError{Code: "NODE_CAPACITY"}}); err.(*Error).Detail != "" {
		t.Fatal("a refusal without numbers grew a sentence")
	}
}
