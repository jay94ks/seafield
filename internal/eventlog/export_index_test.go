// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"fmt"
	"testing"
)

// Export reads only the own rows it sends, through the seen index; it never
// walks (and verifies) every retained row. Before: every Export read and
// ed25519-checked the whole journal, once per peer per pass (vps1 lab
// profile 2026-12-08: 42% of sfcd during a deploy, 77% idle). A damaged row
// that Export does not send proves it is no longer read.
func TestExportReadsOnlyTheRowsItSends(t *testing.T) {
	a, db := fixture(t, "node-a")
	peer, _ := fixture(t, "node-b")
	now := uint64(1000)
	appendOwn := func(s *Store, n int, prefix string) {
		for i := range n {
			if _, err := s.Append(fmt.Sprintf("%s-%d", prefix, i), taskEvent(now, "tenant", "task-restarted"), now); err != nil {
				t.Fatal(err)
			}
		}
	}
	appendOwn(a, 3, "first") // rows 1-3
	appendOwn(peer, 8, "peer")
	batch, err := peer.Export(0, now)
	if err != nil || len(batch.Records) != 8 {
		t.Fatal("peer export", err, len(batch.Records))
	}
	if err = a.Receive(batch, now); err != nil { // rows 4-11
		t.Fatal(err)
	}
	appendOwn(a, 12, "second") // rows 12-23, own sequences 4-15
	if err = db.Write(map[string][]byte{rowKey(6): []byte(`{"damaged":true}`)}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ after, first, count uint64 }{{0, 1, 8}, {3, 4, 8}, {8, 9, 7}, {15, 0, 0}} {
		b, err := a.Export(c.after, now)
		if err != nil {
			t.Fatal(c.after, err)
		}
		if uint64(len(b.Records)) != c.count || b.Floor != 1 || b.Last != 15 || !b.Valid() {
			t.Fatal(c.after, len(b.Records), b.Floor, b.Last)
		}
		for i, r := range b.Records {
			if r.Sequence != c.first+uint64(i) || r.SourceKey != a.Source().Key {
				t.Fatal(c.after, i, r.Sequence)
			}
		}
	}
}
