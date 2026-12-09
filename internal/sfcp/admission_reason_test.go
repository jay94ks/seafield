// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"errors"
	"testing"
)

func TestAdmitRefusalSaysWhichCheck(t *testing.T) {
	g, err := NewGate([32]byte{1}, [32]byte{2})
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error, want string) {
		t.Helper()
		if !errors.Is(err, ErrAdmission) || err.Error() != ErrAdmission.Error() || AdmissionReason(err) != want {
			t.Fatalf("got %v (%q), want %q", err, AdmissionReason(err), want)
		}
	}
	check(g.Admit(Frame{Purpose: 250, Kind: 1}, Policy{}, false, false), AdmitUnknownPurpose)
	check(g.Admit(Frame{Purpose: Raft, Kind: KindRequest}, Policy{}, true, false), AdmitWrongChannel)
	check(g.Admit(Frame{Purpose: Raft, Kind: KindRequest}, Policy{}, false, false), AdmitNotAuthed)
	check(g.AdmitOn(Snapshot, Frame{Purpose: Raft, Kind: KindRequest}, Policy{}, false, false), AdmitWrongChannel)
	check(g.Authenticate(Binding{}, true), AdmitBadProof)
	if AdmissionReason(ErrAdmission) != "" || AdmissionReason(nil) != "" {
		t.Fatal("a bare ErrAdmission has no reason")
	}
}
