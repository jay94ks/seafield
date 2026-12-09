// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"testing"
)

// The managed pass takes the source lock only for a row it may settle, so
// a move plan or backup source on the node is not refused as busy while
// nothing needs settling.
func TestVolumeFilesToSettle(t *testing.T) {
	row := func(phase string) []byte {
		raw, err := json.Marshal(volumeFileOwner{Schema: 1, ID: "f-1", Phase: phase})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, c := range []struct {
		rows map[string][]byte
		want bool
	}{
		{nil, false},
		{map[string][]byte{"a": row("applying")}, false},
		{map[string][]byte{"a": row("applying"), "b": row("completed")}, true},
		{map[string][]byte{"a": row("returned")}, true},
		{map[string][]byte{"a": []byte("{")}, true},
	} {
		if got := volumeFilesToSettle(c.rows); got != c.want {
			t.Fatalf("%v: got %v, want %v", c.rows, got, c.want)
		}
	}
}
