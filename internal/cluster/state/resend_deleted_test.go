// SPDX-License-Identifier: Apache-2.0

package state

import "testing"

// A create sent again after its object was deleted does not bring it back: a
// deleted key keeps its revision, so Expected 0 no longer matches.
func TestResentCreateDoesNotRecreateADeletedObject(t *testing.T) {
	s := initial()
	create := command("create", "task", "spec", 0)
	made := mustApply(t, &s, create)
	remove := command("delete", "task", "", made.Revision)
	remove.Delete = true
	if got := mustApply(t, &s, remove); got.Code != Applied {
		t.Fatal("delete", got)
	}
	for _, id := range []string{"create", "create-again"} {
		again := create
		again.RequestID = id
		if got := mustApply(t, &s, again); s.Object(create.Key).Present {
			t.Fatal("the deleted object came back", id, got)
		}
	}
}
